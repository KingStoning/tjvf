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
	Reasons []string `json:"reasons"`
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
		one(v.cfg.Updates.Enabled, func() error { return nil }),
	}
}

// explain 给出可以展示的原因，不含内部地址。
func explain(err error) string {
	if errors.Is(err, jumpserver.ErrUnavailable) {
		return jumpserver.ErrUnavailable.Error()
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

func (v *view) device(h *node.Host, rec Record, sessions []Session) deviceView {
	p := h.Probe()
	d := deviceView{ID: h.ID, Name: h.Name, State: v.monitored(h).State, Groups: v.Visible(h),
		Probe:    probeView{Type: p.Type, Platform: strings.Join(slices.DeleteFunc([]string{p.OS, p.ABI, p.Kernel, p.Machine}, func(s string) bool { return s == "" }), " · ")},
		Terminal: terminalView{State: terminalState(rec, p), Service: ServiceUnknown},
		Update:   updateView{State: UpdateNeedMigration, Reasons: []string{"no_updater"}}}
	if p.Version != "" {
		d.Probe.Version, d.Probe.ObservedAt = &p.Version, &p.SeenAt
	}
	if t := rec.Terminal; t != nil {
		d.Terminal.Service = t.Service
		if a := t.Asset; a != nil {
			d.Terminal.Asset = &assetView{ID: a.ID, Name: a.Name, VerifiedBy: a.VerifiedBy, VerifiedAt: a.VerifiedAt, Method: a.Method, Issue: a.Issue}
		}
	}
	_, d.Terminal.Access = v.cfg.Grant(ActTerminal, v.Username, h, v.now)
	for _, x := range sessions {
		if x.NodeID == h.ID && x.State == SessionConnected {
			d.Terminal.Active++
		}
	}
	if !p.Local() {
		d.Update = updateView{State: UpdateNotApplicable, Reasons: []string{}}
	}
	return d
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request, v *view) {
	records, sessions, items := s.Store.Records(), s.Store.Sessions(), []deviceView{}
	for _, h := range v.snap.Hosts {
		if len(v.Visible(h)) > 0 {
			items = append(items, v.device(h, records[h.ID], sessions))
		}
	}
	slices.SortFunc(items, func(a, b deviceView) int { return strings.Compare(a.ID, b.ID) })
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "features": s.features(r.Context(), v), "asOf": v.snap.FetchedAt.UTC().Truncate(time.Second)})
}

func (s *Server) getDevice(w http.ResponseWriter, r *http.Request, v *view) {
	h, ok := v.host(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	if v.KeyID != "" {
		// 会话与人员的授权情况不提供给 AI。
		httpx.JSON(w, http.StatusOK, map[string]any{"device": v.device(h, s.Store.Records()[h.ID], nil), "features": s.features(r.Context(), v)})
		return
	}
	checks, _, err := s.checkTerminal(r.Context(), v, h)
	if err != nil {
		slog.Warn("终端条件没有全部核对", "error", err)
	}
	sessions, recent := s.Store.Sessions(), []sessionView{}
	for _, x := range sessions {
		if x.NodeID == h.ID && len(recent) < 10 {
			recent = append(recent, sessionView{x.ID, x.User, x.State, x.Ticket, x.Reason, x.RequestedAt, x.ConnectedAt, x.EndedAt, len(x.Remote), x.Unconfirmed, x.User == v.Username})
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"device": v.device(h, s.Store.Records()[h.ID], sessions), "features": s.features(r.Context(), v),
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
