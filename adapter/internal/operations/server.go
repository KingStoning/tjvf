package operations

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/source"
)

// tickEvery 是后台核对的间隔，决定撤销授权后多久终止会话。
var tickEvery = 5 * time.Second

// Identity 核验请求的调用者。Confirm 用于写操作，另外检查来源与防跨站令牌。
type Identity interface {
	Resolve(ctx context.Context, header http.Header) (*authz.Principal, error)
	Confirm(ctx context.Context, header http.Header) (*authz.Principal, error)
}

// Monitor 提供设备与最近读数。
type Monitor interface {
	Current(ctx context.Context) (*source.Snapshot, source.Status, error)
}

// Server 持有服务依赖。
type Server struct {
	Auth           Identity
	Monitor        Monitor
	Store          *Store
	Audit          *audit.Log
	Limit          *ratelimit.Limiter
	ConfigDir      string
	CredentialsDir string // 访问堡垒机与更新服务的凭据
	Now            func() time.Time
	conn           connections
	upd            service
}

// Handler 返回路由。地址都以 /api/v1/operations/ 开头，入口代理据此转发。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/v1/operations/devices", s.read(scopeRead, s.listDevices))
	mux.HandleFunc("GET /api/v1/operations/devices/{id}", s.read(scopeRead, s.getDevice))
	mux.HandleFunc("GET /api/v1/operations/assets", s.read(humanOnly, s.searchAssets))
	mux.HandleFunc("POST /api/v1/operations/devices/{id}/terminal", s.write(humanOnly, s.registerTerminal))
	mux.HandleFunc("POST /api/v1/operations/devices/{id}/terminal/verify", s.write(humanOnly, s.verifyTerminal))
	mux.HandleFunc("POST /api/v1/operations/devices/{id}/sessions", s.write(humanOnly, s.openTerminal))
	mux.HandleFunc("POST /api/v1/operations/sessions/{id}/end", s.write(humanOnly, s.endTerminal))
	mux.HandleFunc("GET /api/v1/operations/releases", s.read(scopeCheck, s.listReleases))
	mux.HandleFunc("GET /api/v1/operations/readiness/report", s.read(humanOnly, s.exportReadiness))
	mux.HandleFunc("GET /api/v1/operations/diagnostics", s.read(scopeDiagnose, s.listOperations))
	mux.HandleFunc("GET /api/v1/operations/tasks", s.read(scopeTasks, s.listTasks))
	mux.HandleFunc("GET /api/v1/operations/tasks/{id}", s.read(scopeTasks, s.getTask))
	mux.HandleFunc("GET /api/v1/operations/tasks/{id}/report", s.read(humanOnly, s.exportTask))
	mux.HandleFunc("POST /api/v1/operations/preflight", s.write(scopeCheck, s.previewUpgrade))
	mux.HandleFunc("POST /api/v1/operations/upgrades", s.write(scopeUpgrade, s.requestUpgrade))
	mux.HandleFunc("POST /api/v1/operations/diagnostics", s.write(scopeDiagnose, s.runDiagnostic))
	// 审批、暂停与恢复只接受人员账号，AI 密钥无论有什么权限都不能使用。
	mux.HandleFunc("POST /api/v1/operations/tasks/{id}/approve", s.write(humanOnly, s.approveTask))
	mux.HandleFunc("POST /api/v1/operations/tasks/{id}/reject", s.write(humanOnly, s.rejectTask))
	mux.HandleFunc("POST /api/v1/operations/tasks/{id}/pause", s.write(humanOnly, s.pauseTask))
	mux.HandleFunc("POST /api/v1/operations/tasks/{id}/resume", s.write(humanOnly, s.resumeTask))
	mux.HandleFunc("POST /api/v1/operations/tasks/{id}/cancel", s.write(scopeTasks, s.cancelTask))
	mux.HandleFunc("GET /api/v1/operations/audit", s.read(scopeAudit, s.listAudit))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	return mux
}

// Run 在后台核对会话与任务。两者各自循环：更新服务没有应答时，不能耽误撤权后终止终端会话，反之亦然。
func (s *Server) Run(ctx context.Context) {
	var both sync.WaitGroup
	both.Go(func() {
		every(ctx, func(n int) {
			if n%4 == 0 {
				safely("堡垒机健康检查", func() { s.checkBastion(ctx) })
			}
			safely("会话核对", func() { s.reconcileSessions(ctx, n%12 == 0) })
			if n%60 == 0 {
				safely("资产核对", func() { s.refreshAssets(ctx) })
			}
		})
	})
	both.Go(func() {
		every(ctx, func(n int) {
			if n%4 == 0 {
				safely("更新服务检查", func() { s.checkUpdater(ctx) })
			}
			safely("任务对账", func() { s.reconcileTasks(ctx) })
		})
	})
	both.Wait()
}

func every(ctx context.Context, f func(n int)) {
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			f(n)
		}
	}
}

// safely 使单次异常不影响后续执行。
func safely(what string, f func()) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("后台任务崩溃", "task", what, "panic", p)
		}
	}()
	f()
}

// AI 接入密钥的权限名称，与 assist 包一致。
const (
	scopeRead     = assist.ScopeRead
	scopeDiagnose = assist.ScopeDiagnose
	scopeUpgrade  = assist.ScopeUpgrade // 只能申请，不能审批
	scopeAudit    = assist.ScopeAudit
	scopeCheck    = scopeRead + "|" + scopeUpgrade     // 具备其一即可
	scopeTasks    = scopeDiagnose + "|" + scopeUpgrade // 只有查看权限的密钥看不到任务
	humanOnly     = ""                                 // 只接受人员账号
)

// view 是一次请求看到的内容：调用者、配置与监控快照。
type view struct {
	*authz.Principal
	cfg    *Config
	cfgErr error
	snap   *source.Snapshot
	status source.Status
	now    time.Time
}

type handler func(http.ResponseWriter, *http.Request, *view)

func (s *Server) read(scope string, next handler) http.HandlerFunc {
	return s.guard(scope, s.Auth.Resolve, next)
}

func (s *Server) write(scope string, next handler) http.HandlerFunc {
	return s.guard(scope, s.Auth.Confirm, next)
}

// guard 逐请求核验调用者。人员须为管理员角色；密钥须有对应权限。
// 其余一律返回与不存在相同的结果，不提示这些功能的存在。
func (s *Server) guard(scope string, verify func(context.Context, http.Header) (*authz.Principal, error), next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := verify(r.Context(), r.Header)
		switch {
		case errors.Is(err, authz.ErrUnauthenticated):
			httpx.Error(w, http.StatusUnauthorized, "unauthenticated", "请先登录")
			return
		case errors.Is(err, authz.ErrForbidden):
			httpx.Error(w, http.StatusForbidden, "forbidden", "页面已过期，请刷新后重试")
			return
		case err != nil:
			httpx.Error(w, http.StatusServiceUnavailable, "identity_unavailable", "暂时无法核验登录状态")
			return
		}
		if p.KeyID == "" && p.Role != authz.Admin || p.KeyID != "" && !assist.Allows(p.Scopes, scope) {
			notFound(w)
			return
		}
		if ok, wait := s.Limit.Allow(p.UserID); !ok {
			httpx.TooMany(w, wait)
			return
		}
		v, err := s.look(r.Context(), p)
		if err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "source_unavailable", "监控中心暂时不可用，请稍后再试")
			return
		}
		next(w, r, v)
	}
}

func (s *Server) look(ctx context.Context, p *authz.Principal) (*view, error) {
	snap, status, err := s.Monitor.Current(ctx)
	if err != nil {
		return nil, err
	}
	v := &view{Principal: p, snap: snap, status: status, now: s.Now()}
	v.cfg, v.cfgErr = LoadConfig(s.ConfigDir)
	if v.cfgErr != nil {
		slog.Error("运维配置无效，相关功能已停用", "error", v.cfgErr)
		v.cfg = &Config{}
	}
	return v, nil
}

func notFound(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "not_found", "内容不存在或无权访问")
}

// host 返回调用者有权查看的设备。
func (v *view) host(id string) (*node.Host, bool) {
	h, ok := v.snap.ByID[id]
	return h, ok && len(v.Visible(h)) > 0
}

// monitored 是设备当前的监控读数。
func (v *view) monitored(h *node.Host) node.Node {
	return h.View(v.now, v.snap.Upstream(h, v.status, v.now))
}
