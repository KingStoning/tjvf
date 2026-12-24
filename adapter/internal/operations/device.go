package operations

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/jumpserver"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/updater"
)

// 设备的终端服务状态。只描述设备本身，与当前用户有没有权限无关。
const (
	TerminalReady       = "ready"        // 已绑定资产并确认身份
	TerminalUnverified  = "unverified"   // 已绑定，尚未确认资产就是这台设备
	TerminalUnbound     = "unbound"      // 有 SSH 服务，尚未绑定
	TerminalNone        = "no_service"   // 确认没有终端服务
	TerminalMonitorOnly = "monitor_only" // SNMP 或可达性监控，没有绑定
	TerminalUnknown     = "unknown"      // 没有登记，不推断
)

// 设备的升级条件。
const (
	UpdateReady         = "ready"
	UpdateNeedMigration = "needs_migration" // 没有受信更新组件，须由设备管理员完成首次接入
	UpdateBlocked       = "blocked"
	UpdateNotApplicable = "not_applicable" // 设备上没有采集程序
	UpdateUnknown       = "unknown"        // 更新服务不可用，无法判断
)

// 功能的状态。
const (
	FeatureOK      = "ok"
	FeatureOff     = "off"
	FeatureInvalid = "invalid"     // 配置文件有误
	FeatureDown    = "unavailable" // 外部系统不可用
)

// Feature 说明一项功能能否使用。关闭时设备状态仍可查看。
type Feature struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type probeView struct {
	Type       string     `json:"type"`
	Version    *string    `json:"version"` // 为空表示采集程序没有报告版本
	Platform   string     `json:"platform"`
	ObservedAt *time.Time `json:"observedAt"`
}

type terminalView struct {
	State   string     `json:"state"`
	Service string     `json:"service"`
	Access  string     `json:"access"` // 当前账号的授权情况
	Asset   *assetView `json:"asset"`
	Active  int        `json:"active"` // 正在进行的会话数
}

type assetView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	VerifiedBy string     `json:"verifiedBy"`
	VerifiedAt *time.Time `json:"verifiedAt"`
	Method     string     `json:"method"`
	Issue      string     `json:"issue"`
}

type updateView struct {
	State   string   `json:"state"`
	Reasons []reason `json:"reasons"`
	Version *string  `json:"version"` // 更新服务确认的版本
	Task    string   `json:"task"`    // 进行中的升级任务
	Request string   `json:"request"` // 当前账号申请变更的授权情况
	Approve string   `json:"approve"`
}

type deviceView struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	State    node.State   `json:"state"`
	Groups   []node.Group `json:"groups"`
	Probe    probeView    `json:"probe"`
	Terminal terminalView `json:"terminal"`
	Update   updateView   `json:"update"`
}

type features struct {
	Terminal Feature `json:"terminal"`
	Updates  Feature `json:"updates"`
}

func (s *Server) features(ctx context.Context, v *view) features {
	one := func(enabled bool, check func() error) Feature {
		switch {
		case v.cfgErr != nil:
			return Feature{FeatureInvalid, v.cfgErr.Error()}
		case !enabled:
			return Feature{Status: FeatureOff}
		}
		if err := check(); err != nil {
			slog.Warn("外部系统不可用", "error", err)
			return Feature{FeatureDown, explain(err)}
		}
		return Feature{Status: FeatureOK}
	}
	return features{
		one(v.cfg.Terminal.Enabled, func() error { return s.bastionHealth(ctx, v.cfg, v.cfgErr) }),
		one(v.cfg.Updates.Enabled, func() error { return s.fleet(ctx, v.cfg, v.cfgErr, false).err }),
	}
}

// explain 给出可以展示的原因，不含内部地址。
func explain(err error) string {
	for _, known := range []error{jumpserver.ErrUnavailable, updater.ErrUnavailable, jumpserver.ErrCredential, updater.ErrCredential} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return err.Error()
}

// terminalState 只依据登记内容判断，没有登记时保留未知。
func terminalState(rec Record, p node.Probe) string {
	t := rec.Terminal
	switch {
	case t != nil && t.Asset != nil && t.Asset.VerifiedAt != nil:
		return TerminalReady
	case t != nil && t.Asset != nil:
		return TerminalUnverified
	case t != nil && t.Service == ServiceNone:
		return TerminalNone
	case t != nil && t.Service != ServiceUnknown:
		return TerminalUnbound
	case !p.Local():
		return TerminalMonitorOnly
	default:
		return TerminalUnknown
	}
}

// catalog 是生成设备列表所需的本地与外部数据。
type catalog struct {
	records  map[string]Record
	sessions []Session
	fleet    *fleet
	busy     map[string]string // 设备 -> 进行中的升级任务
}

func (s *Server) catalog(ctx context.Context, v *view) *catalog {
	c := &catalog{records: s.Store.Records(), sessions: s.Store.Sessions(), fleet: s.fleet(ctx, v.cfg, v.cfgErr, false), busy: map[string]string{}}
	for _, t := range s.Store.Tasks() {
		for _, i := range t.Items {
			if t.Kind == KindUpgrade && !i.Status.final() {
				c.busy[i.DeviceID] = t.ID
			}
		}
	}
	return c
}

func (v *view) device(h *node.Host, c *catalog) deviceView {
	rec, sessions := c.records[h.ID], c.sessions
	p := h.Probe()
	d := deviceView{ID: h.ID, Name: h.Name, State: v.monitored(h).State, Groups: v.Visible(h),
		Probe:    probeView{Type: p.Type, Platform: strings.Join(slices.DeleteFunc([]string{p.OS, p.ABI, p.Kernel, p.Machine}, func(s string) bool { return s == "" }), " · ")},
		Terminal: terminalView{State: terminalState(rec, p), Service: ServiceUnknown},
		Update:   updateView{Reasons: []reason{}, Task: c.busy[h.ID]}}
	state, reasons := v.readiness(h, c.fleet)
	if d.Update.State = state; reasons != nil {
		d.Update.Reasons = reasons
	}
	if known := c.fleet.devices[h.ID]; known != nil {
		d.Update.Version = known.Version
	}
	_, d.Update.Request = v.cfg.Grant(ActRequest, v.Username, h, v.now)
	_, d.Update.Approve = v.cfg.Grant(ActApprove, v.Username, h, v.now)
	if p.Version != "" {
		d.Probe.Version, d.Probe.ObservedAt = &p.Version, &p.SeenAt
	}
	if t := rec.Terminal; t != nil {
		d.Terminal.Service = t.Service
		if a := t.Asset; a != nil && v.KeyID == "" {
			d.Terminal.Asset = &assetView{ID: a.ID, Name: a.Name, VerifiedBy: a.VerifiedBy, VerifiedAt: a.VerifiedAt, Method: a.Method, Issue: a.Issue}
		}
	}
	_, d.Terminal.Access = v.cfg.Grant(ActTerminal, v.Username, h, v.now)
	for _, x := range sessions {
		if x.NodeID == h.ID && x.State == SessionConnected {
			d.Terminal.Active++
		}
	}
	return d
}

// visible 返回调用者有权查看的设备，按编号排序。
func (v *view) visible() []*node.Host {
	hosts := slices.DeleteFunc(slices.Clone(v.snap.Hosts), func(h *node.Host) bool { return len(v.Visible(h)) == 0 })
	slices.SortFunc(hosts, func(a, b *node.Host) int { return strings.Compare(a.ID, b.ID) })
	return hosts
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request, v *view) {
	c, items := s.catalog(r.Context(), v), []deviceView{}
	for _, h := range v.visible() {
		items = append(items, v.device(h, c))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "features": s.features(r.Context(), v), "asOf": v.snap.FetchedAt.UTC().Truncate(time.Second)})
}

func (s *Server) getDevice(w http.ResponseWriter, r *http.Request, v *view) {
	h, ok := v.host(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	c := s.catalog(r.Context(), v)
	if v.KeyID != "" {
		// 会话与人员的授权情况不提供给 AI。
		httpx.JSON(w, http.StatusOK, map[string]any{"device": v.device(h, c), "features": s.features(r.Context(), v)})
		return
	}
	checks, _, err := s.checkTerminal(r.Context(), v, h)
	if err != nil {
		slog.Warn("终端条件没有全部核对", "error", err)
	}
	recent := []sessionView{}
	for _, x := range c.sessions {
		if x.NodeID == h.ID && len(recent) < 10 {
			recent = append(recent, sessionView{x.ID, x.User, x.State, x.Ticket, x.Reason, x.RequestedAt, x.ConnectedAt, x.EndedAt, len(x.Remote), x.Unconfirmed, x.User == v.Username})
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"device": v.device(h, c), "features": s.features(r.Context(), v),
		"checks": checks, "sessions": recent, "bootId": h.Boot() != "", "bastion": v.cfg.Terminal.Bastion})
}

type sessionView struct {
	ID          string     `json:"id"`
	User        string     `json:"user"`
	State       string     `json:"state"`
	Ticket      string     `json:"ticket"`
	Reason      string     `json:"reason"`
	RequestedAt time.Time  `json:"requestedAt"`
	ConnectedAt *time.Time `json:"connectedAt"`
	EndedAt     *time.Time `json:"endedAt"`
	Count       int        `json:"count"` // 同一次申请打开的窗口数
	Unconfirmed bool       `json:"unconfirmed"`
	Mine        bool       `json:"mine"`
}
