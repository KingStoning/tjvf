// Package api 实现只读数据接口。每个请求都先核验会话与设备组权限，再读取共用快照。
package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/history"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/source"
	"github.com/KingStoning/tjvf/adapter/internal/traffic"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

const (
	defaultLimit = 50
	maxLimit     = 100
)

// Resolver 核验请求携带的会话。
type Resolver interface {
	Resolve(ctx context.Context, header http.Header) (*authz.Principal, error)
}

// Server 持有接口依赖。
type Server struct {
	Source        *source.Source
	History       *history.Service
	Traffic       *traffic.Service
	Auth          Resolver
	General       *ratelimit.Limiter
	HistoryLimit  *ratelimit.Limiter
	DisplayGroups []string
	Now           func() time.Time
	Geo           Countries // 离线国家库，可为 nil（未配置时不显示国旗/地图）
}

// SourceHealth 描述数据来源状态。
type SourceHealth struct {
	Status        string     `json:"status"` // ok、degraded、down
	LastSuccessAt *time.Time `json:"lastSuccessAt"`
	Affected      []string   `json:"affected"`
	Message       string     `json:"message"`
}

type nodesResponse struct {
	Items        []node.Node  `json:"items"`
	NextCursor   *string      `json:"nextCursor"`
	AsOf         time.Time    `json:"asOf"`
	SourceHealth SourceHealth `json:"sourceHealth"`
}

type nodeResponse struct {
	node.Node
	Verified     bool         `json:"verified"`
	SourceHealth SourceHealth `json:"sourceHealth"`
}

// Alert 是脱敏后的告警，不含 Zabbix 原始问题名、内部地址或触发器表达式。
type Alert struct {
	ID          string       `json:"id"`
	NodeID      string       `json:"nodeId"`
	NodeName    string       `json:"nodeName"`
	Groups      []node.Group `json:"groups"`
	Event       string       `json:"event"`
	Severity    string       `json:"severity"`
	Status      string       `json:"status"` // active、resolved
	StartedAt   time.Time    `json:"startedAt"`
	ResolvedAt  *time.Time   `json:"resolvedAt"`
	DurationSec int64        `json:"durationSec"`
	Suppressed  bool         `json:"suppressed"`
	Summary     string       `json:"summary"`
}

type alertsResponse struct {
	Items        []Alert      `json:"items"`
	AsOf         time.Time    `json:"asOf"`
	SourceHealth SourceHealth `json:"sourceHealth"`
}

// Handler 返回路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if _, _, err := s.Source.Current(r.Context()); err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "source_unavailable", "尚未取得首份数据")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("GET /api/v1/nodes", s.guard(s.nodes))
	mux.HandleFunc("GET /api/v1/nodes/{id}", s.guard(s.node))
	mux.HandleFunc("GET /api/v1/nodes/{id}/history", s.guard(s.history))
	mux.HandleFunc("GET /api/v1/nodes/{id}/traffic", s.guard(s.traffic))
	mux.HandleFunc("GET /api/v1/alerts", s.guard(s.alerts))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	return mux
}

// Countries 把地址解析为国家代码，查不到时返回空字符串。
type Countries interface{ Country(ip string) string }

// view 是一次请求可见的数据。
type view struct {
	principal *authz.Principal
	snap      *source.Snapshot
	status    source.Status
	now       time.Time
	geo       Countries
	traffic   *traffic.Service
}

func (s *Server) guard(next func(http.ResponseWriter, *http.Request, view)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Auth.Resolve(r.Context(), r.Header)
		switch {
		case errors.Is(err, authz.ErrUnauthenticated):
			httpx.Error(w, http.StatusUnauthorized, "unauthenticated", "请先登录")
			return
		case err != nil:
			httpx.Error(w, http.StatusServiceUnavailable, "identity_unavailable", "暂时无法核验登录状态")
			return
		}
		if ok, wait := s.General.Allow(p.UserID); !ok {
			httpx.TooMany(w, wait)
			return
		}
		snap, status, err := s.Source.Current(r.Context())
		if err != nil {
			httpx.Error(w, http.StatusServiceUnavailable, "source_unavailable", "采集服务暂时不可用")
			return
		}
		if p.Unverified {
			// 权限无法重新核验时，只提供标记为旧值的数据。
			status.APIDown = true
		}
		next(w, r, view{principal: p, snap: snap, status: status, now: s.Now(), geo: s.Geo, traffic: s.Traffic})
	}
}

func notFound(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "not_found", "设备不存在或无权访问")
}

func badRequest(w http.ResponseWriter, message string) {
	httpx.Error(w, http.StatusBadRequest, "bad_request", message)
}

// visible 返回调用者有权查看的设备。
func (v view) visible() []node.Node {
	nodes := make([]node.Node, 0, len(v.snap.Hosts))
	for _, h := range v.snap.Hosts {
		if n, ok := v.render(h); ok {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

func (v view) render(h *node.Host) (node.Node, bool) {
	groups := v.principal.Visible(h)
	if len(groups) == 0 {
		return node.Node{}, false
	}
	n := h.View(v.now, v.snap.Upstream(h, v.status, v.now))
	n.Groups = groups
	n.MonthRxBytes, n.MonthTxBytes = v.traffic.MonthOf(h.HostID)
	if n.IP != nil && v.geo != nil {
		if cc := v.geo.Country(*n.IP); cc != "" {
			n.Country = cc
		}
	}
	return n, true
}

func (v view) health() SourceHealth {
	out := SourceHealth{Status: "ok", Affected: []string{}}
	if !v.status.LastSuccessAt.IsZero() {
		t := v.status.LastSuccessAt.UTC().Truncate(time.Second)
		out.LastSuccessAt = &t
	}
	if v.status.APIDown {
		out.Status, out.Message = "down", "上游接口暂时不可用，显示的是最近一次成功读取的数据"
		return out
	}
	if v.snap.CenterDown(v.now) {
		out.Status, out.Message = "down", "中心端采集服务已停止更新"
		return out
	}
	for _, h := range v.snap.Hosts {
		if h.Gateway == "" || len(v.principal.Visible(h)) == 0 || !v.snap.GatewayDown(h.Gateway, v.now) {
			continue
		}
		if name := v.snap.GatewayName(h.Gateway); !slices.Contains(out.Affected, name) {
			out.Affected = append(out.Affected, name)
		}
	}
	if len(out.Affected) > 0 {
		slices.Sort(out.Affected)
		out.Status, out.Message = "degraded", "部分采集网关异常，相关设备状态暂不可信"
	}
	return out
}

func (s *Server) rank(p *authz.Principal) map[string]int {
	rank := map[string]int{}
	for _, g := range p.Groups {
		if i := slices.Index(s.DisplayGroups, g.Name); i >= 0 {
			rank[g.ID] = i
		}
	}
	return rank
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request, v view) {
	q := r.URL.Query()
	limit := defaultLimit
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			badRequest(w, "limit 应为正整数")
			return
		}
		limit = min(n, maxLimit)
	}
	var states []node.State
	if raw := q.Get("state"); raw != "" {
		for name := range strings.SplitSeq(raw, ",") {
			if !slices.Contains(node.States, node.State(name)) {
				badRequest(w, "state 不受支持")
				return
			}
			states = append(states, node.State(name))
		}
	}
	nodes := slices.DeleteFunc(v.visible(), func(n node.Node) bool {
		return !inGroup(n.Groups, q.Get("group")) || (len(states) > 0 && !slices.Contains(states, n.State))
	})
	v.traffic.Watch(v.snap.Hosts)
	rank := s.rank(v.principal)
	node.Sort(nodes, rank)
	page, next, err := node.Page(nodes, rank, q.Get("cursor"), limit)
	if err != nil {
		badRequest(w, "cursor 无效")
		return
	}
	resp := nodesResponse{Items: page, AsOf: v.snap.FetchedAt.UTC().Truncate(time.Second), SourceHealth: v.health()}
	if next != "" {
		resp.NextCursor = &next
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// inGroup 按 ID 或名称匹配。未授权或不存在的分组得到空列表，不透露其是否存在。
func inGroup(groups []node.Group, want string) bool {
	return want == "" || slices.ContainsFunc(groups, func(g node.Group) bool { return g.ID == want || g.Name == want })
}

func (s *Server) node(w http.ResponseWriter, r *http.Request, v view) {
	h, ok := v.snap.ByID[r.PathValue("id")]
	if !ok {
		notFound(w)
		return
	}
	n, ok := v.render(h)
	if !ok {
		notFound(w)
		return
	}
	httpx.JSON(w, http.StatusOK, nodeResponse{Node: n, Verified: h.Verified, SourceHealth: v.health()})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, v view) {
	h, ok := v.snap.ByID[r.PathValue("id")]
	if !ok || len(v.principal.Visible(h)) == 0 {
		notFound(w)
		return
	}
	q := r.URL.Query()
	rng, names, err := history.ParseQuery(h, q.Get("range"), q.Get("metrics"))
	if err != nil {
		badRequest(w, "range 应为 1h、24h、7d 或 30d，metrics 应在白名单内")
		return
	}
	if ok, wait := s.HistoryLimit.Allow(v.principal.UserID); !ok {
		httpx.TooMany(w, wait)
		return
	}
	if v.principal.Unverified {
		httpx.Error(w, http.StatusServiceUnavailable, "source_unavailable", "历史数据暂时不可用")
		return
	}
	res, err := s.History.Query(r.Context(), v.principal.ScopeKey(), h, rng, names)
	if err != nil {
		historyFailed(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

func historyFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	status := http.StatusServiceUnavailable
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, zabbix.ErrUnavailable) {
		status = http.StatusGatewayTimeout
	}
	httpx.Error(w, status, "source_unavailable", "历史数据暂时不可用")
}

// traffic 返回本月与最近 30 天的流量。限流与历史查询合并计算。
func (s *Server) traffic(w http.ResponseWriter, r *http.Request, v view) {
	h, ok := v.snap.ByID[r.PathValue("id")]
	if !ok || len(v.principal.Visible(h)) == 0 {
		notFound(w)
		return
	}
	if ok, wait := s.HistoryLimit.Allow(v.principal.UserID); !ok {
		httpx.TooMany(w, wait)
		return
	}
	if v.principal.Unverified {
		httpx.Error(w, http.StatusServiceUnavailable, "source_unavailable", "历史数据暂时不可用")
		return
	}
	report, err := s.Traffic.Of(r.Context(), h)
	if err != nil {
		historyFailed(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, report)
}

var severityNames = []string{"unclassified", "info", "warning", "average", "high", "disaster"}

var eventSummaries = map[string]string{
	"device_lost":  "设备失联",
	"disk_full":    "数据盘空间不足",
	"gateway_lost": "采集网关失联",
}

func (s *Server) alerts(w http.ResponseWriter, r *http.Request, v view) {
	q := r.URL.Query()
	var severities []string
	if raw := q.Get("severity"); raw != "" {
		for name := range strings.SplitSeq(raw, ",") {
			if !slices.Contains(severityNames, name) {
				badRequest(w, "severity 不受支持")
				return
			}
			severities = append(severities, name)
		}
	}
	type key struct{ node, event string }
	merged := map[key]*Alert{}
	for _, p := range v.snap.Problems {
		a, ok := v.alert(p)
		if !ok || !inGroup(a.Groups, q.Get("group")) || (q.Get("node") != "" && a.NodeID != q.Get("node")) {
			continue
		}
		if len(severities) > 0 && !slices.Contains(severities, a.Severity) {
			continue
		}
		// 相同设备与事件合并：优先保留未恢复的，其次保留最近的。
		k := key{a.NodeID, a.Event}
		old, exists := merged[k]
		switch {
		case !exists, old.Status == "resolved" && a.Status == "active":
			merged[k] = &a
		case old.Status == a.Status && a.Status == "active":
			if a.StartedAt.Before(old.StartedAt) {
				merged[k] = &a
			}
		case old.Status == a.Status && a.StartedAt.After(old.StartedAt):
			merged[k] = &a
		}
	}
	items := make([]Alert, 0, len(merged))
	for _, a := range merged {
		items = append(items, *a)
	}
	slices.SortFunc(items, func(a, b Alert) int {
		if a.Status != b.Status {
			return strings.Compare(a.Status, b.Status) // active 在前
		}
		if c := slices.Index(severityNames, b.Severity) - slices.Index(severityNames, a.Severity); c != 0 {
			return c
		}
		if c := b.StartedAt.Compare(a.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	httpx.JSON(w, http.StatusOK, alertsResponse{Items: items, AsOf: v.snap.FetchedAt.UTC().Truncate(time.Second), SourceHealth: v.health()})
}

func (v view) alert(p source.Problem) (Alert, bool) {
	a := Alert{
		ID: p.EventID, NodeID: p.NodeID, Event: p.Event, Groups: []node.Group{}, Suppressed: p.Suppressed,
		Status: "active", StartedAt: time.Unix(p.StartedAt, 0).UTC(), Summary: "监控告警",
		Severity: severityNames[min(max(p.Severity, 0), len(severityNames)-1)],
	}
	if h, ok := v.snap.ByID[p.NodeID]; ok {
		a.Groups, a.NodeName = v.principal.Visible(h), h.Name
		if len(a.Groups) == 0 {
			return a, false
		}
	} else if p.Event == "gateway_lost" && v.principal.Role == authz.Admin {
		a.NodeName = v.snap.GatewayName(p.NodeID)
	} else {
		return a, false
	}
	if text, ok := eventSummaries[p.Event]; ok {
		a.Summary = text
	}
	end := v.now
	if p.ResolvedAt > 0 {
		t := time.Unix(p.ResolvedAt, 0).UTC()
		a.Status, a.ResolvedAt, end = "resolved", &t, t
	}
	a.DurationSec = max(0, int64(end.Sub(a.StartedAt)/time.Second))
	return a, true
}
