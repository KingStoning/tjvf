// Package identity 实现登录、会话核验、管理操作与运维入口。
//
// Zabbix 是唯一的账号与权限来源。管理写操作使用管理员本人的 Zabbix 会话执行，
// 本服务不持有任何具备写权限的服务账号。
package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/session"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// Methods 是本服务会调用的全部 Zabbix 方法，不含脚本执行类接口。
var Methods = []string{
	"user.login", "user.logout", "user.get", "hostgroup.get", "host.get", "host.update",
	"trigger.get", "trigger.update", "maintenance.get", "maintenance.create", "maintenance.update",
	"host.create", "template.get", // 仅接入助手账号有权调用
}

const maxRemembered = 2000

// retryAfter 是上游故障后重新核验的最短间隔。
const retryAfter = 5 * time.Second

// API 是本包需要的 Zabbix 调用能力。
type API interface {
	Do(ctx context.Context, token, method string, params, out any) error
	Batch(ctx context.Context, token string, calls ...zabbix.Call) error
}

// Site 是登录前可见的站点信息。
type Site struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Server 持有身份服务依赖。
type Server struct {
	Zabbix        API
	Sealer        *session.Sealer
	Audit         *audit.Log
	Site          Site
	DisplayGroups []string
	OpsPolicyPath string
	// OperationsAudit 是运维服务的审计目录，只读，与本服务的记录合并展示。
	OperationsAudit string
	// StaleFor 是 Zabbix 不可用时沿用上次核验结果的最长时间，0 表示不沿用。
	StaleFor time.Duration
	// VerifyTimeout 须短于适配服务等待本服务的时间，否则适配服务会先放弃，沿用结果不起作用。
	VerifyTimeout time.Duration
	LoginIP       *ratelimit.Limiter
	LoginUser     *ratelimit.Limiter
	Now           func() time.Time
	Assist        *Assist      // 为空表示未启用 AI 接入与一键安装
	remembered    sync.Map     // 会话指纹 -> remembered
	downUntil     atomic.Int64 // 上游故障后短时间内直接沿用，避免每个请求都等到超时
}

type remembered struct {
	principal authz.Principal
	at        time.Time
}

// Handler 返回路由。/internal/ 仅供容器内网调用，入口代理不得转发。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /internal/v1/principal", s.internalPrincipal)
	mux.HandleFunc("POST /internal/v1/principal", s.confirmPrincipal)
	mux.HandleFunc("GET /api/v1/site", func(w http.ResponseWriter, _ *http.Request) { httpx.JSON(w, http.StatusOK, s.Site) })
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.write(s.logout))
	mux.HandleFunc("GET /api/v1/session", s.read(s.session))
	mux.HandleFunc("GET /api/v1/ops/nodes/{id}", s.read(s.opsStatus))
	mux.HandleFunc("POST /api/v1/ops/nodes/{id}/sessions", s.write(s.opsOpen))
	mux.HandleFunc("GET /api/v1/admin/devices", s.read(s.admin(s.listDevices)))
	mux.HandleFunc("POST /api/v1/admin/devices/{id}/approve", s.write(s.admin(s.approve)))
	mux.HandleFunc("POST /api/v1/admin/devices/{id}/group", s.write(s.admin(s.changeGroup)))
	mux.HandleFunc("POST /api/v1/admin/devices/{id}/revoke", s.write(s.admin(s.revoke)))
	mux.HandleFunc("GET /api/v1/admin/maintenance", s.read(s.admin(s.listMaintenance)))
	mux.HandleFunc("POST /api/v1/admin/maintenance", s.write(s.admin(s.createMaintenance)))
	mux.HandleFunc("POST /api/v1/admin/maintenance/{id}/end", s.write(s.admin(s.endMaintenance)))
	mux.HandleFunc("GET /api/v1/admin/audit", s.read(s.admin(s.listAudit)))
	s.assistRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	return mux
}

// caller 是一次已核验的请求。
type caller struct {
	sess      session.Session
	principal *authz.Principal
	key       *assist.Key // 使用 AI 接入密钥时非空
}

type handler func(http.ResponseWriter, *http.Request, caller)

func notFound(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "not_found", "内容不存在或无权访问")
}

func unavailable(w http.ResponseWriter) {
	httpx.Error(w, http.StatusServiceUnavailable, "source_unavailable", "监控中心暂时不可用，请稍后再试")
}

func (s *Server) read(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, ok := s.authenticate(w, r); ok {
			next(w, r, c)
		}
	}
}

// write 在会话核验之外要求同源、JSON 请求体与 CSRF 令牌，且不接受未能重新核验的权限。
func (s *Server) write(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			httpx.Error(w, http.StatusForbidden, "forbidden", "请求来源无效")
			return
		}
		c, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		if !s.Sealer.CheckCSRF(c.sess, r.Header.Get("X-CSRF-Token")) {
			httpx.Error(w, http.StatusForbidden, "forbidden", "页面已过期，请刷新后重试")
			return
		}
		if c.principal.Unverified {
			unavailable(w)
			return
		}
		next(w, r, c)
	}
}

func (s *Server) admin(next handler) handler {
	return func(w http.ResponseWriter, r *http.Request, c caller) {
		if c.principal.Role != authz.Admin {
			notFound(w)
			return
		}
		next(w, r, c)
	}
}

// sameOrigin 拒绝跨站请求，并要求 JSON 类型以排除普通表单提交。
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	return strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (caller, bool) {
	sess, err := s.Sealer.Open(r)
	if err == nil {
		var p *authz.Principal
		if p, err = s.resolve(r.Context(), sess); err == nil {
			return caller{sess: sess, principal: p}, true
		}
	}
	if errors.Is(err, session.ErrInvalid) {
		http.SetCookie(w, s.Sealer.Clear())
		httpx.Error(w, http.StatusUnauthorized, "unauthenticated", "请先登录")
	} else {
		unavailable(w)
	}
	return caller{}, false
}

// resolve 逐请求用调用者自己的会话向 Zabbix 核验角色、设备组与可见设备，不做正向缓存。
func (s *Server) resolve(ctx context.Context, sess session.Session) (*authz.Principal, error) {
	fingerprint := sha256.Sum256([]byte(sess.ZabbixSession))
	var users []struct {
		UserID   string `json:"userid"`
		Username string `json:"username"`
		Role     struct {
			Type string `json:"type"`
		} `json:"role"`
	}
	var groups []groupRef
	var hosts []hostRef
	if s.Now().UnixNano() < s.downUntil.Load() {
		if p := s.recall(fingerprint); p != nil {
			return p, nil
		}
	}
	if s.VerifyTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.VerifyTimeout)
		defer cancel()
	}
	err := s.Zabbix.Batch(ctx, sess.ZabbixSession,
		zabbix.Call{Method: "user.get", Out: &users, Params: map[string]any{
			"output": []string{"userid", "username"}, "userids": sess.UserID, "selectRole": []string{"type"}}},
		zabbix.Call{Method: "hostgroup.get", Out: &groups, Params: map[string]any{
			"output": []string{"groupid", "name"}, "filter": map[string]any{"name": s.DisplayGroups}}},
		zabbix.Call{Method: "host.get", Out: &hosts, Params: map[string]any{
			"output": []string{"host"}, "filter": map[string]any{"status": 0}}},
	)
	switch {
	case errors.Is(err, zabbix.ErrUnavailable):
		s.downUntil.Store(s.Now().Add(retryAfter).UnixNano())
		if p := s.recall(fingerprint); p != nil {
			return p, nil
		}
		return nil, err
	case err != nil:
		s.remembered.Delete(fingerprint)
		if zabbix.IsSessionInvalid(err) {
			return nil, session.ErrInvalid
		}
		return nil, err
	case len(users) != 1 || users[0].UserID != sess.UserID:
		s.remembered.Delete(fingerprint)
		return nil, session.ErrInvalid
	}
	p := authz.Principal{UserID: users[0].UserID, Username: users[0].Username, Role: authz.Viewer, Groups: []node.Group{}, Nodes: make(map[string]bool, len(hosts))}
	if t := users[0].Role.Type; t == "2" || t == "3" {
		p.Role = authz.Admin
	}
	s.fillAccess(&p, groups, hosts)
	s.downUntil.Store(0)
	s.remember(fingerprint, p)
	return &p, nil
}

type groupRef struct {
	ID   string `json:"groupid"`
	Name string `json:"name"`
}

type hostRef struct {
	Host string `json:"host"`
}

func (s *Server) fillAccess(p *authz.Principal, groups []groupRef, hosts []hostRef) {
	for _, g := range groups {
		p.Groups = append(p.Groups, node.Group{ID: g.ID, Name: g.Name})
	}
	for _, h := range hosts {
		p.Nodes[h.Host] = true
	}
	slices.SortFunc(p.Groups, func(a, b node.Group) int {
		return slices.Index(s.DisplayGroups, a.Name) - slices.Index(s.DisplayGroups, b.Name)
	})
}

// recall 返回故障前最近一次核验的结果，并标记为未经实时核验。
func (s *Server) recall(key [32]byte) *authz.Principal {
	v, ok := s.remembered.Load(key)
	if !ok || s.Now().Sub(v.(remembered).at) >= s.StaleFor {
		return nil
	}
	p := v.(remembered).principal
	p.Unverified = true
	return &p
}

func (s *Server) remember(key [32]byte, p authz.Principal) {
	now := s.Now()
	s.remembered.Store(key, remembered{p, now})
	count := 0
	s.remembered.Range(func(_, _ any) bool { count++; return count <= maxRemembered })
	if count <= maxRemembered {
		return
	}
	s.remembered.Range(func(k, v any) bool {
		if now.Sub(v.(remembered).at) > s.StaleFor {
			s.remembered.Delete(k)
		}
		return true
	})
}

func (s *Server) internalPrincipal(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		if c, ok := s.authenticateKey(w, r); ok {
			httpx.JSON(w, http.StatusOK, c.principal)
		}
		return
	}
	if c, ok := s.authenticate(w, r); ok {
		httpx.JSON(w, http.StatusOK, c.principal)
	}
}

// confirmPrincipal 供其他服务在执行写操作前核验。检查与本服务自己的写操作相同。
func (s *Server) confirmPrincipal(w http.ResponseWriter, r *http.Request) {
	answer := func(w http.ResponseWriter, _ *http.Request, c caller) { httpx.JSON(w, http.StatusOK, c.principal) }
	if r.Header.Get("Authorization") == "" {
		s.write(answer)(w, r)
		return
	}
	c, ok := s.authenticateKey(w, r)
	if ok && c.principal.Unverified {
		unavailable(w)
	} else if ok {
		answer(w, r, c)
	}
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		httpx.Error(w, http.StatusForbidden, "forbidden", "请求来源无效")
		return
	}
	var in loginRequest
	if err := httpx.Decode(w, r, &in); err != nil || in.Username == "" || in.Password == "" || len(in.Username) > 100 || len(in.Password) > 255 {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请输入用户名和密码")
		return
	}
	for _, l := range []struct {
		limiter *ratelimit.Limiter
		key     string
	}{{s.LoginIP, clientIP(r)}, {s.LoginUser, strings.ToLower(in.Username)}} {
		if ok, wait := l.limiter.Allow(l.key); !ok {
			httpx.TooMany(w, wait)
			return
		}
	}
	var out struct {
		SessionID string `json:"sessionid"`
		UserID    string `json:"userid"`
	}
	err := s.Zabbix.Do(r.Context(), "", "user.login", map[string]any{"username": in.Username, "password": in.Password, "userData": true}, &out)
	var apiErr *zabbix.APIError
	switch {
	case errors.As(err, &apiErr):
		s.record(audit.Record{Event: "login", Actor: clean(in.Username, 64), Result: "denied"})
		httpx.Error(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误，或账号暂时锁定")
		return
	case err != nil:
		unavailable(w)
		return
	}
	sess := session.Session{ZabbixSession: out.SessionID, UserID: out.UserID}
	p, err := s.resolve(r.Context(), sess)
	if err != nil {
		unavailable(w)
		return
	}
	cookie, err := s.Sealer.Cookie(sess)
	if err != nil {
		unavailable(w)
		return
	}
	s.record(audit.Record{Event: "login", Actor: p.Username, Result: "success"})
	http.SetCookie(w, cookie)
	httpx.JSON(w, http.StatusOK, s.sessionBody(caller{sess: sess, principal: p}))
}

// record 写入不阻断主流程的审计记录。管理与运维操作不使用本函数，它们在审计失败时拒绝执行。
func (s *Server) record(rec audit.Record) {
	if _, err := s.Audit.Append(rec); err != nil {
		slog.Error("审计写入失败", "event", rec.Event, "error", err)
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, c caller) {
	if err := s.Zabbix.Do(r.Context(), c.sess.ZabbixSession, "user.logout", []string{}, nil); err != nil && !zabbix.IsSessionInvalid(err) {
		// 上游会话未能注销时不能宣称已退出。
		unavailable(w)
		return
	}
	s.remembered.Delete(sha256.Sum256([]byte(c.sess.ZabbixSession)))
	s.record(audit.Record{Event: "logout", Actor: c.principal.Username, Result: "success"})
	http.SetCookie(w, s.Sealer.Clear())
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) session(w http.ResponseWriter, _ *http.Request, c caller) {
	httpx.JSON(w, http.StatusOK, s.sessionBody(c))
}

func (s *Server) sessionBody(c caller) map[string]any {
	return map[string]any{
		"user":      map[string]any{"id": c.principal.UserID, "username": c.principal.Username, "role": c.principal.Role},
		"groups":    c.principal.Groups,
		"csrfToken": s.Sealer.CSRF(c.sess),
		"site":      s.Site,
	}
}

func clientIP(r *http.Request) string {
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return ip
	}
	return r.RemoteAddr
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
