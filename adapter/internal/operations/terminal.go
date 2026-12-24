package operations

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/config"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/jumpserver"
	"github.com/KingStoning/tjvf/adapter/internal/node"
)

const (
	bastionTimeout = 5 * time.Second
	healthFor      = 30 * time.Second // 健康状况的沿用时间
	bastionSecret  = "bastion"        // 凭据文件名
)

var (
	errBastionOff = errors.New("终端功能未开启")
	assetPattern  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	ticketPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/#-]{1,63}$`)
)

// userError 是可直接展示给用户的失败原因。
type userError struct {
	status        int
	code, message string
}

func (e userError) Error() string { return e.message }

func refuse(message string) error {
	return userError{http.StatusConflict, "rejected", message}
}

func fail(w http.ResponseWriter, err error) {
	var ue userError
	switch {
	case errors.As(err, &ue):
		httpx.Error(w, ue.status, ue.code, ue.message)
	case errors.Is(err, audit.ErrUnavailable):
		httpx.Error(w, http.StatusServiceUnavailable, "audit_unavailable", "审计服务异常，操作未执行")
	case errors.Is(err, ErrStorage):
		httpx.Error(w, http.StatusServiceUnavailable, "rejected", "状态无法保存，操作未执行")
	case errors.Is(err, jumpserver.ErrCredential), errors.Is(err, errBastionOff):
		httpx.Error(w, http.StatusServiceUnavailable, "bastion_unavailable", err.Error())
	default:
		slog.Error("外部系统异常", "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, "bastion_unavailable", "堡垒机暂时不可用，监控不受影响")
	}
}

// connections 缓存对外连接。配置或凭据变化时重建。
type connections struct {
	mu        sync.Mutex
	key       string
	client    *jumpserver.Client
	checkedAt time.Time
	health    error
}

// bastion 返回堡垒机客户端。功能关闭时不能使用。
func (s *Server) bastion(cfg *Config, cfgErr error) (*jumpserver.Client, error) {
	if cfgErr == nil && !cfg.Terminal.Enabled {
		return nil, errBastionOff
	}
	return s.connectBastion(cfg, cfgErr)
}

// connectBastion 不论功能是否开启都返回客户端，用来核对和终止已有的会话。
func (s *Server) connectBastion(cfg *Config, cfgErr error) (*jumpserver.Client, error) {
	if cfgErr != nil {
		return nil, cfgErr
	}
	if cfg.Terminal.Bastion == "" {
		return nil, errBastionOff
	}
	credential, err := config.ReadSecret(filepath.Join(s.CredentialsDir, bastionSecret))
	if err != nil {
		return nil, fmt.Errorf("缺少堡垒机凭据，请写入 secrets/operations/%s", bastionSecret)
	}
	var ca []byte
	if cfg.Terminal.CA != "" {
		if ca, err = os.ReadFile(filepath.Join(s.ConfigDir, cfg.Terminal.CA)); err != nil {
			return nil, fmt.Errorf("无法读取 CA 证书 %s", cfg.Terminal.CA)
		}
	}
	base := cfg.Terminal.API
	if base == "" {
		base = cfg.Terminal.Bastion
	}
	c := &s.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	if key := base + "\n" + credential + "\n" + string(ca); key != c.key {
		client, err := jumpserver.New(base, credential, ca, bastionTimeout)
		if err != nil {
			return nil, err
		}
		c.key, c.client, c.checkedAt = key, client, time.Time{}
	}
	return c.client, nil
}

// bastionHealth 返回堡垒机的健康状况。后台定期更新，请求只在没有近期结果时才自行检查。
func (s *Server) bastionHealth(ctx context.Context, cfg *Config, cfgErr error) error {
	client, err := s.bastion(cfg, cfgErr)
	if err != nil {
		return err
	}
	c := &s.conn
	c.mu.Lock()
	health, fresh := c.health, s.Now().Sub(c.checkedAt) < healthFor
	c.mu.Unlock()
	if fresh {
		return health
	}
	health = client.Check(ctx)
	c.mu.Lock()
	if c.client == client {
		c.health, c.checkedAt = health, s.Now()
	}
	c.mu.Unlock()
	return health
}

// checkBastion 在后台更新健康状况。
func (s *Server) checkBastion(ctx context.Context) {
	cfg, err := LoadConfig(s.ConfigDir)
	if err != nil || !cfg.Terminal.Enabled {
		return
	}
	s.conn.mu.Lock()
	s.conn.checkedAt = time.Time{}
	s.conn.mu.Unlock()
	if err := s.bastionHealth(ctx, cfg, nil); err != nil {
		slog.Warn("堡垒机不可用", "error", err)
	}
}

// 打开终端前逐项核对的条件，顺序即依赖关系。
const (
	CheckFeature    = "feature"    // 功能已开启且配置有效
	CheckBastion    = "bastion"    // 堡垒机可用
	CheckBound      = "bound"      // 设备已绑定资产
	CheckVerified   = "verified"   // 已确认资产就是这台设备，且之后没有被改动
	CheckGrant      = "grant"      // 面板中有有效授权
	CheckUser       = "user"       // 堡垒机中有对应的可用账号
	CheckMFA        = "mfa"        // 该账号须经多因素验证
	CheckPermission = "permission" // 堡垒机授权该账号访问这项资产
	CheckAccount    = "account"    // 没有未经批准的 root 等特权账号
)

var checkMessages = map[string]string{
	CheckFeature: "终端功能未开启或配置有误", CheckBastion: "堡垒机暂时不可用，监控不受影响", CheckBound: "设备还没有绑定堡垒机资产",
	CheckVerified: "还没有确认堡垒机资产就是这台设备", CheckGrant: "当前账号没有这台设备的有效终端授权", CheckUser: "堡垒机中没有对应的可用账号",
	CheckMFA: "堡垒机账号没有启用多因素验证", CheckPermission: "堡垒机没有授权你访问这项资产",
	CheckAccount: "堡垒机允许你直接使用 root 等特权账号。请改为普通账号，需要时使用 sudo，或在授权中写明已批准",
}

// Check 是一项条件的结果。OK 为空表示前面的条件不满足，无法判断。
type Check struct {
	Code string `json:"code"`
	OK   *bool  `json:"ok"`
}

// opening 是核对过程中得到的内容。
type opening struct {
	client *jumpserver.Client
	grant  *Grant
	user   *jumpserver.User
	asset  *Asset // 核对时的绑定关系。打开时用它，不重新读取，避免期间被改绑
}

// checkTerminal 逐项核对当前用户能否打开设备的终端。err 只在外部系统异常时非空，此时后续条件未知。
func (s *Server) checkTerminal(ctx context.Context, v *view, h *node.Host) ([]Check, *opening, error) {
	order := []string{CheckFeature, CheckBastion, CheckBound, CheckVerified, CheckGrant, CheckUser, CheckMFA, CheckPermission, CheckAccount}
	result := map[string]*bool{}
	set := func(code string, ok bool) bool { result[code] = &ok; return ok }
	done := func(o *opening, err error) ([]Check, *opening, error) {
		out := []Check{}
		for _, c := range order {
			out = append(out, Check{c, result[c]})
		}
		return out, o, err
	}
	o := &opening{}
	var asset *Asset
	if rec := s.Store.Records()[h.ID]; rec.Terminal != nil {
		asset = rec.Terminal.Asset
	}
	// 与外部系统无关的条件先行给出，堡垒机不可用时管理员仍能看到还缺什么。
	set(CheckBound, asset != nil)
	if asset != nil {
		set(CheckVerified, asset.VerifiedAt != nil)
	}
	o.grant, _ = v.cfg.Grant(ActTerminal, v.Username, h, v.now)
	set(CheckGrant, o.grant != nil)
	if !set(CheckFeature, v.cfgErr == nil && v.cfg.Terminal.Enabled) {
		return done(o, nil)
	}
	err := s.bastionHealth(ctx, v.cfg, v.cfgErr)
	if !set(CheckBastion, err == nil) {
		return done(o, err)
	}
	if o.client, err = s.bastion(v.cfg, v.cfgErr); err != nil {
		return done(o, err)
	}
	if asset != nil {
		current, err := s.currentAsset(ctx, o.client, h.ID, asset)
		if err != nil {
			return done(o, err)
		}
		set(CheckVerified, current.VerifiedAt != nil)
		o.asset = current
	}
	if o.grant == nil {
		return done(o, nil)
	}
	user, err := o.client.User(ctx, o.grant.bastionUser())
	if err != nil && !errors.Is(err, jumpserver.ErrNotFound) {
		return done(o, err)
	}
	if !set(CheckUser, err == nil && user.Active && user.Valid && !user.Blocked) {
		return done(o, nil)
	}
	o.user = user
	set(CheckMFA, user.MFA)
	if asset == nil {
		return done(o, nil)
	}
	accounts, err := o.client.Accounts(ctx, user.ID, asset.ID)
	if err != nil && !errors.Is(err, jumpserver.ErrNotFound) {
		return done(o, err)
	}
	if !set(CheckPermission, err == nil) {
		return done(o, nil)
	}
	full, err := o.client.Asset(ctx, asset.ID)
	if err != nil {
		return done(o, err)
	}
	set(CheckAccount, o.grant.Root || !slices.ContainsFunc(accounts, func(a jumpserver.Account) bool {
		return a.Username == "root" || slices.ContainsFunc(full.Accounts, func(x struct {
			ID         string `json:"id"`
			Privileged bool   `json:"privileged"`
		}) bool {
			return x.ID == a.ID && x.Privileged
		})
	}))
	return done(o, nil)
}

// currentAsset 核对资产有没有被删除、停用或改为指向别的地址。有变化时撤销核验，须重新确认。
func (s *Server) currentAsset(ctx context.Context, client *jumpserver.Client, nodeID string, known *Asset) (*Asset, error) {
	a, err := client.Asset(ctx, known.ID)
	issue := ""
	switch {
	case errors.Is(err, jumpserver.ErrNotFound):
		issue = "asset_missing"
	case err != nil:
		return nil, err
	case !a.Active:
		issue = "asset_disabled"
	case a.Fingerprint() != known.Fingerprint:
		issue = "asset_changed"
	}
	if issue == "" || known.VerifiedAt == nil && known.Issue == issue {
		return known, nil
	}
	next := *known
	next.VerifiedAt, next.VerifiedBy, next.Method, next.Issue = nil, "", "", issue
	err = s.Store.UpdateRecord(nodeID, func(r *Record) error {
		if r.Terminal != nil && r.Terminal.Asset != nil && r.Terminal.Asset.ID == known.ID {
			r.Terminal.Asset = &next
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if known.VerifiedAt != nil {
		if _, err := s.Audit.Append(audit.Record{Event: "terminal.invalidate", Actor: "系统", Target: nodeID, Result: "success", Detail: issue}); err != nil {
			slog.Error("审计写入失败", "error", err)
		}
	}
	return &next, nil
}

// refreshAssets 定期核对全部已绑定的资产。
func (s *Server) refreshAssets(ctx context.Context) {
	cfg, err := LoadConfig(s.ConfigDir)
	if err != nil || !cfg.Terminal.Enabled || s.bastionHealth(ctx, cfg, err) != nil {
		return
	}
	client, err := s.bastion(cfg, nil)
	if err != nil {
		return
	}
	for id, rec := range s.Store.Records() {
		if rec.Terminal == nil || rec.Terminal.Asset == nil {
			continue
		}
		if _, err := s.currentAsset(ctx, client, id, rec.Terminal.Asset); err != nil {
			slog.Warn("无法核对堡垒机资产", "error", err)
			return
		}
	}
}

// 以下为接口。

func (s *Server) searchAssets(w http.ResponseWriter, r *http.Request, v *view) {
	client, err := s.bastion(v.cfg, v.cfgErr)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "bastion_unavailable", err.Error())
		return
	}
	assets, err := client.SearchAssets(r.Context(), clean(r.URL.Query().Get("q"), 64), 20)
	if err != nil {
		fail(w, err)
		return
	}
	items := []map[string]any{}
	for _, a := range assets {
		items = append(items, map[string]any{"id": a.ID, "name": clean(a.Name, 128), "platform": clean(a.Platform.Name, 64), "ssh": a.SSH() > 0 && a.Active})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

// registerTerminal 登记设备有没有 SSH 服务，以及对应的堡垒机资产。只登记，不授予任何权限。
func (s *Server) registerTerminal(w http.ResponseWriter, r *http.Request, v *view) {
	var in struct {
		Service string `json:"service"`
		AssetID string `json:"assetId"`
	}
	h, ok := v.host(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	if err := httpx.Decode(w, r, &in); err != nil || !slices.Contains([]string{ServiceSSH, ServiceDropbear, ServiceNone, ServiceUnknown}, in.Service) || in.AssetID != "" && !assetPattern.MatchString(in.AssetID) {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请选择终端服务与堡垒机资产")
		return
	}
	if in.AssetID != "" && in.Service != ServiceSSH && in.Service != ServiceDropbear {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "设备提供 SSH 或 Dropbear 时才能绑定资产")
		return
	}
	detail := in.Service
	var asset *Asset
	if in.AssetID != "" {
		a, err := s.pickAsset(r.Context(), v, h.ID, in.AssetID)
		if err != nil {
			fail(w, err)
			return
		}
		asset = &Asset{ID: a.ID, Name: clean(a.Name, 128), Fingerprint: a.Fingerprint(), BoundBy: v.Username, BoundAt: v.now.UTC()}
		detail += " 资产 " + a.ID
	}
	s.perform(w, audit.Record{Event: "terminal.register", Actor: v.Username, Target: h.ID, Detail: detail}, func() error {
		if asset != nil {
			// 已撤销的设备不再占用资产。日后重新接入时须重新绑定与核验。
			for id := range s.Store.boundTo(asset.ID) {
				if id == h.ID {
					continue
				}
				if err := s.Store.UpdateRecord(id, func(rec *Record) error { rec.Terminal.Asset = nil; return nil }); err != nil {
					return err
				}
			}
		}
		return s.Store.UpdateRecord(h.ID, func(rec *Record) error {
			// 重复登记同一资产时保留原来的核验结果。
			if old := rec.Terminal; asset != nil && old != nil && old.Asset != nil && old.Asset.ID == asset.ID && old.Asset.Fingerprint == asset.Fingerprint {
				asset = old.Asset
			}
			rec.Terminal = &Terminal{Service: in.Service, Asset: asset}
			return nil
		})
	})
}

// pickAsset 读取待绑定的资产，并确认它没有绑定到别的设备。
func (s *Server) pickAsset(ctx context.Context, v *view, nodeID, assetID string) (*jumpserver.Asset, error) {
	client, err := s.bastion(v.cfg, v.cfgErr)
	if err != nil {
		return nil, userError{http.StatusServiceUnavailable, "bastion_unavailable", err.Error()}
	}
	for id := range s.Store.boundTo(assetID) {
		if _, exists := v.snap.ByID[id]; id != nodeID && (exists || v.status.APIDown) {
			return nil, refuse("这项资产已绑定到其他设备，请先解除")
		}
	}
	a, err := client.Asset(ctx, assetID)
	switch {
	case errors.Is(err, jumpserver.ErrNotFound):
		return nil, refuse("堡垒机中没有这项资产")
	case err != nil:
		return nil, err
	case !a.Active || a.SSH() == 0:
		return nil, refuse("这项资产已停用，或没有启用 SSH 协议")
	}
	return a, nil
}

// verifyTerminal 确认资产就是这台设备。优先比对开机标识：管理员经堡垒机登录资产，读出后填回。
// 设备没有上报开机标识时，由管理员依据其他证据人工确认。
func (s *Server) verifyTerminal(w http.ResponseWriter, r *http.Request, v *view) {
	var in struct {
		BootID string `json:"bootId"`
		Note   string `json:"note"`
	}
	h, ok := v.host(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	note := clean(in.Note, 200)
	if (in.BootID == "") == (note == "") || note != "" && utf8.RuneCountInString(note) < 4 {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请填写开机标识，或写明人工确认的依据")
		return
	}
	method := "boot_id"
	if note != "" {
		method = "manual"
	}
	rec := audit.Record{Event: "terminal.verify", Actor: v.Username, Target: h.ID, Detail: strings.TrimSpace(method + " " + note)}
	s.perform(w, rec, func() error {
		record := s.Store.Records()[h.ID]
		if record.Terminal == nil || record.Terminal.Asset == nil {
			return refuse("设备还没有绑定堡垒机资产")
		}
		if method == "boot_id" {
			if err := v.matchBoot(h, in.BootID); err != nil {
				return err
			}
		}
		a, err := s.pickAsset(r.Context(), v, h.ID, record.Terminal.Asset.ID)
		if err != nil {
			return err
		}
		return s.Store.UpdateRecord(h.ID, func(rec *Record) error {
			if rec.Terminal == nil || rec.Terminal.Asset == nil || rec.Terminal.Asset.ID != a.ID {
				return refuse("绑定关系刚刚被修改，请重新核验")
			}
			x := rec.Terminal.Asset
			at := v.now.UTC()
			x.Name, x.Fingerprint, x.VerifiedAt, x.VerifiedBy, x.Method, x.Issue = clean(a.Name, 128), a.Fingerprint(), &at, v.Username, method, ""
			return nil
		})
	})
}

// matchBoot 比对从资产上读到的开机标识与设备上报的是否一致。
func (v *view) matchBoot(h *node.Host, got string) error {
	want := h.Boot()
	switch state := v.monitored(h).State; {
	case want == "" || state != node.Online && state != node.Delayed:
		return refuse("设备当前没有上报开机标识，请等设备恢复上报，或改用人工确认")
	case node.NormalizeBoot(got) == "":
		return refuse("开机标识应为 32 位十六进制，请完整复制命令的输出")
	case node.NormalizeBoot(got) != want:
		return refuse("开机标识不一致：这项资产不是这台设备，或设备刚刚重启。确认是同一台时，请等待一个采样周期后重试")
	}
	for _, other := range v.snap.Hosts {
		if other.ID != h.ID && other.Boot() == want {
			return refuse("有多台设备报告相同的开机标识（常见于同一宿主机上的容器），无法据此区分，请改用人工确认")
		}
	}
	return nil
}

// openTerminal 在全部条件满足时登记会话并返回堡垒机地址。地址只含资产编号。
func (s *Server) openTerminal(w http.ResponseWriter, r *http.Request, v *view) {
	var in struct {
		Ticket string `json:"ticket"`
	}
	h, ok := v.host(r.PathValue("id"))
	if !ok {
		s.note(audit.Record{Event: "terminal.open", Actor: v.Username, Target: clean(r.PathValue("id"), 64), Result: "denied", Detail: "not_visible"})
		notFound(w)
		return
	}
	if err := httpx.Decode(w, r, &in); err != nil || in.Ticket != "" && !ticketPattern.MatchString(in.Ticket) {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "工单编号只能使用字母、数字与 . _ / # -")
		return
	}
	rec := audit.Record{AuditID: audit.NewID(), Event: "terminal.open", Actor: v.Username, Target: h.ID, Ticket: in.Ticket}
	checks, o, err := s.checkTerminal(r.Context(), v, h)
	for _, c := range checks {
		if c.OK != nil && *c.OK {
			continue
		}
		rec.Result, rec.Detail = "denied", c.Code
		s.note(rec)
		if err != nil {
			fail(w, err)
			return
		}
		httpx.Error(w, http.StatusForbidden, "terminal_denied", checkMessages[c.Code])
		return
	}
	rec.Result, rec.Detail = "success", "授权 "+o.grant.ID
	if _, err := s.Audit.Append(rec); err != nil {
		slog.Error("审计写入失败，拒绝打开终端", "error", err)
		fail(w, audit.ErrUnavailable)
		return
	}
	err = s.Store.addSession(Session{ID: rec.AuditID, NodeID: h.ID, User: v.Username, Grant: o.grant.ID, Ticket: in.Ticket, AssetID: o.asset.ID,
		BastionUser: o.user.ID, State: SessionRequested, RequestedAt: v.now.UTC(), Remote: []string{}})
	if err != nil {
		fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]string{"url": jumpserver.ConnectURL(v.cfg.Terminal.Bastion, o.asset.ID), "sessionId": rec.AuditID})
}

// endTerminal 主动结束会话。发起者本人，或对该设备有终端授权的管理员可以操作。
func (s *Server) endTerminal(w http.ResponseWriter, r *http.Request, v *view) {
	list := s.Store.Sessions()
	i := slices.IndexFunc(list, func(x Session) bool { return x.ID == r.PathValue("id") })
	if i < 0 {
		notFound(w)
		return
	}
	x := list[i]
	h, visible := v.host(x.NodeID)
	allowed := x.User == v.Username
	if visible && !allowed {
		_, access := v.cfg.Grant(ActTerminal, v.Username, h, v.now)
		allowed = access == AccessAllowed
	}
	if !allowed {
		notFound(w)
		return
	}
	s.perform(w, audit.Record{Event: "terminal.close", Actor: v.Username, Target: x.NodeID, Ticket: x.Ticket, Detail: "会话 " + x.ID}, func() error {
		if x.State == SessionEnded {
			return refuse("会话已经结束")
		}
		err := s.Store.changeSession(x.ID, func(cur *Session) {
			cur.Reason, cur.EndedBy = EndByPanel, v.Username
			if cur.State == SessionRequested {
				at := v.now.UTC()
				cur.State, cur.EndedAt = SessionEnded, &at
			}
		})
		if err != nil {
			return err
		}
		s.reconcileSessions(r.Context(), false)
		return nil
	})
}

// perform 记录操作意图后执行，再写出结果。
func (s *Server) perform(w http.ResponseWriter, rec audit.Record, action func() error) {
	id, err := s.Audit.Perform(rec, action)
	if err != nil {
		fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "auditId": id})
}

// note 写入不阻断主流程的审计记录，用于已经拒绝的操作。
func (s *Server) note(rec audit.Record) {
	if _, err := s.Audit.Append(rec); err != nil {
		slog.Error("审计写入失败", "event", rec.Event, "error", err)
	}
}

// clean 去除控制字符并限制长度。
func clean(v string, limit int) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, strings.TrimSpace(v))
	if runes := []rune(v); len(runes) > limit {
		return string(runes[:limit])
	}
	return v
}
