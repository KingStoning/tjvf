// Package source 定期把 Zabbix 数据合并为一份内存快照，供所有请求共用。
package source

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

const (
	idleAfter      = time.Minute      // 无人访问超过该时间后停止主动刷新
	retryAfter     = 5 * time.Second  // 上游失败后的最短重试间隔
	staleGrace     = 2 * time.Second  // 已有旧快照时，单个请求等待刷新的最长时间
	archiveRecheck = 10 * time.Minute // 长期失联设备的最后上报时间复查间隔
	problemLimit   = 1000
)

// ErrNoData 表示上游不可用且没有可用的旧快照。
var ErrNoData = errors.New("no snapshot available")

// API 是本包需要的 Zabbix 调用能力。
type API interface {
	Batch(ctx context.Context, token string, calls ...zabbix.Call) error
}

// Problem 是 Zabbix 当前或刚恢复的问题，已去掉原始名称。
type Problem struct {
	EventID    string
	NodeID     string
	Event      string
	Severity   int
	StartedAt  int64
	ResolvedAt int64
	Suppressed bool
}

// Snapshot 是一次成功刷新的结果，创建后只读。
type Snapshot struct {
	FetchedAt time.Time
	Hosts     []*node.Host
	ByID      map[string]*node.Host
	Problems  []Problem
	gateways  map[string]*node.Host
	centers   []*node.Host
}

// Status 描述快照的上游健康情况。
type Status struct {
	APIDown       bool
	LastSuccessAt time.Time
}

// Source 可并发使用。
type Source struct {
	api    API
	token  func() (string, error)
	groups map[string]int
	ttl    time.Duration
	now    func() time.Time

	lastAccess atomic.Int64
	refreshing chan struct{} // 容量 1，保证同一时间只有一次刷新

	mu          sync.RWMutex
	snap        *Snapshot
	failing     bool
	lastAttempt time.Time
	archive     map[string]archived
}

type archived struct {
	clock     int64
	ip        string
	checkedAt time.Time
}

// New 创建数据源。displayGroups 为展示分组名称，顺序即界面顺序。
func New(api API, token func() (string, error), displayGroups []string, ttl time.Duration) *Source {
	groups := make(map[string]int, len(displayGroups))
	for i, g := range displayGroups {
		groups[g] = i
	}
	return &Source{
		api: api, token: token, groups: groups, ttl: ttl, now: time.Now,
		refreshing: make(chan struct{}, 1), archive: map[string]archived{},
	}
}

// Run 在有人访问期间提前刷新，使请求始终命中缓存。
func (s *Source) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			active := s.now().Unix()-s.lastAccess.Load() < int64(idleAfter/time.Second)
			if active && s.due(s.ttl*7/10) {
				_ = s.refresh(ctx)
			}
		}
	}
}

func (s *Source) due(maxAge time.Duration) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.now()
	if s.failing && now.Sub(s.lastAttempt) < retryAfter {
		return false
	}
	return s.snap == nil || now.Sub(s.snap.FetchedAt) >= maxAge
}

// Current 返回不超过 ttl 的快照。上游故障时返回最近一次成功的旧快照并标记 APIDown。
// 已有旧快照时最多等待 staleGrace，上游卡住不会拖慢页面；刷新在后台继续。
func (s *Source) Current(ctx context.Context) (*Snapshot, Status, error) {
	s.lastAccess.Store(s.now().Unix())
	late := false
	if s.due(s.ttl) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.refresh(context.WithoutCancel(ctx))
		}()
		var grace <-chan time.Time
		if s.hasSnapshot() {
			grace = time.After(staleGrace)
		}
		select {
		case <-done:
		case <-grace:
			late = true
		case <-ctx.Done():
			return nil, Status{}, ctx.Err()
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.snap == nil {
		return nil, Status{APIDown: true}, ErrNoData
	}
	return s.snap, Status{APIDown: s.failing || late, LastSuccessAt: s.snap.FetchedAt}, nil
}

func (s *Source) hasSnapshot() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap != nil
}

func (s *Source) refresh(ctx context.Context) error {
	select {
	case s.refreshing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.refreshing }()
	if !s.due(s.ttl * 7 / 10) {
		return nil // 等待期间已被其他请求刷新
	}
	// 刷新结果供所有人共用，不随单个请求取消。
	snap, err := s.fetch(context.WithoutCancel(ctx))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAttempt = s.now()
	if err != nil {
		if !s.failing {
			slog.Error("上游刷新失败，继续提供旧快照", "error", err)
		}
		s.failing = true
		return err
	}
	if s.failing {
		slog.Info("上游已恢复")
	}
	s.failing, s.snap = false, snap
	return nil
}

type tag struct {
	Tag   string `json:"tag"`
	Value string `json:"value"`
}

type hostRow struct {
	HostID      string `json:"hostid"`
	Host        string `json:"host"`
	Name        string `json:"name"`
	Maintenance string `json:"maintenance_status"`
	Groups      []struct {
		ID   string `json:"groupid"`
		Name string `json:"name"`
	} `json:"hostgroups"`
	Tags          []tag           `json:"tags"`
	InheritedTags []tag           `json:"inheritedTags"`
	Inventory     json.RawMessage `json:"inventory"`
}

type itemRow struct {
	ItemID    string `json:"itemid"`
	HostID    string `json:"hostid"`
	ValueType string `json:"value_type"`
	LastClock string `json:"lastclock"`
	LastValue string `json:"lastvalue"`
	State     string `json:"state"`
	Tags      []tag  `json:"tags"`
}

type problemRow struct {
	EventID    string `json:"eventid"`
	Clock      string `json:"clock"`
	Severity   string `json:"severity"`
	RClock     string `json:"r_clock"`
	Suppressed string `json:"suppressed"`
	Tags       []tag  `json:"tags"`
}

func (s *Source) fetch(ctx context.Context) (*Snapshot, error) {
	token, err := s.token()
	if err != nil {
		return nil, err
	}
	var hosts []hostRow
	err = s.api.Batch(ctx, token, zabbix.Call{Method: "host.get", Out: &hosts, Params: map[string]any{
		"output":              []string{"hostid", "host", "name", "maintenance_status"},
		"filter":              map[string]any{"status": 0},
		"selectHostGroups":    []string{"groupid", "name"},
		"selectTags":          []string{"tag", "value"},
		"selectInheritedTags": []string{"tag", "value"},
		"selectInventory":     []string{"oob_ip", "host_networks"},
	}})
	if err != nil {
		return nil, err
	}
	byHostID := make(map[string]*node.Host, len(hosts))
	ids := make([]string, 0, len(hosts))
	for _, row := range hosts {
		h := s.newHost(row)
		if len(h.Groups) == 0 && h.Role == "" {
			continue // 不属于任何展示分组，也不是网关或中心端
		}
		byHostID[row.HostID] = h
		ids = append(ids, row.HostID)
	}
	var items []itemRow
	var problems []problemRow
	if len(ids) > 0 {
		exists := func(name string) []map[string]any { return []map[string]any{{"tag": name, "operator": 4}} }
		err = s.api.Batch(ctx, token,
			zabbix.Call{Method: "item.get", Out: &items, Params: map[string]any{
				"output":  []string{"itemid", "hostid", "value_type", "lastclock", "lastvalue", "state"},
				"hostids": ids, "filter": map[string]any{"status": 0},
				"tags": exists("metric"), "selectTags": []string{"tag", "value"},
			}},
			zabbix.Call{Method: "problem.get", Out: &problems, Params: map[string]any{
				"output":  []string{"eventid", "clock", "severity", "r_clock", "suppressed"},
				"hostids": ids, "recent": true, "tags": exists("event"), "selectTags": []string{"tag", "value"},
				"sortfield": "eventid", "sortorder": "DESC", "limit": problemLimit,
			}})
		if err != nil {
			return nil, err
		}
	}
	for _, row := range items {
		addItem(byHostID[row.HostID], row)
	}
	if err := s.resolveArchived(ctx, token, byHostID); err != nil {
		return nil, err
	}

	snap := &Snapshot{FetchedAt: s.now(), ByID: map[string]*node.Host{}, gateways: map[string]*node.Host{}}
	for _, h := range byHostID {
		switch {
		case h.Role == "gateway":
			snap.gateways[h.ID] = h
		case h.Role == "center":
			snap.centers = append(snap.centers, h)
		default:
			snap.Hosts = append(snap.Hosts, h)
			snap.ByID[h.ID] = h
		}
	}
	for _, p := range problems {
		if prob, ok := newProblem(p); ok {
			snap.Problems = append(snap.Problems, prob)
		}
	}
	return snap, nil
}

func (s *Source) newHost(row hostRow) *node.Host {
	h := &node.Host{HostID: row.HostID, ID: row.Host, Name: row.Name, Maintenance: row.Maintenance == "1", Items: map[node.Metric]node.Item{}}
	for _, g := range row.Groups {
		if _, ok := s.groups[g.Name]; ok {
			h.Groups = append(h.Groups, node.Group{ID: g.ID, Name: g.Name})
		}
	}
	slices.SortFunc(h.Groups, func(a, b node.Group) int { return s.groups[a.Name] - s.groups[b.Name] })
	// inventory 关闭时 Zabbix 返回空数组而非对象，宽松解析。
	var inv struct {
		OOBIP        string `json:"oob_ip"`
		HostNetworks string `json:"host_networks"`
	}
	_ = json.Unmarshal(row.Inventory, &inv)
	h.ObservedIP, h.ManualIP = inv.OOBIP, inv.HostNetworks
	// 先读模板标签，再用主机标签覆盖。
	for _, t := range append(slices.Clone(row.InheritedTags), row.Tags...) {
		switch t.Tag {
		case "interval":
			if v, err := strconv.Atoi(t.Value); err == nil && v >= 5 && v <= 86400 {
				h.Interval = v
			}
		case "source":
			h.Source = t.Value
		case "role":
			h.Role = t.Value
		case "gateway":
			h.Gateway = t.Value
		case "verified":
			h.Verified = t.Value == "yes"
		}
	}
	return h
}

func addItem(h *node.Host, row itemRow) {
	if h == nil {
		return
	}
	var metric string
	it := node.Item{ID: row.ItemID, LastValue: row.LastValue, Supported: row.State != "1"}
	it.ValueType, _ = strconv.Atoi(row.ValueType)
	it.LastClock, _ = strconv.ParseInt(row.LastClock, 10, 64)
	for _, t := range row.Tags {
		switch t.Tag {
		case "metric":
			metric = t.Value
		case "interval":
			it.Interval, _ = strconv.Atoi(t.Value)
		}
	}
	if metric != "" {
		h.Items[node.Metric(metric)] = it
	}
}

func newProblem(p problemRow) (Problem, bool) {
	out := Problem{EventID: p.EventID, Suppressed: p.Suppressed == "1"}
	out.Severity, _ = strconv.Atoi(p.Severity)
	out.StartedAt, _ = strconv.ParseInt(p.Clock, 10, 64)
	out.ResolvedAt, _ = strconv.ParseInt(p.RClock, 10, 64)
	for _, t := range p.Tags {
		switch t.Tag {
		case "event":
			out.Event = t.Value
		case "node":
			out.NodeID = t.Value
		}
	}
	return out, out.Event != "" && out.NodeID != "" && !strings.Contains(out.NodeID, "{")
}

// resolveArchived 为没有最新值的设备查找历史中的最后一次上报与来源地址，区分“从未上报”和“失联很久”。
func (s *Source) resolveArchived(ctx context.Context, token string, hosts map[string]*node.Host) error {
	now := s.now()
	type lookup struct {
		host *node.Host
		rows [3][]struct {
			Clock string `json:"clock"`
			Value string `json:"value"`
		}
	}
	var lookups []*lookup
	var calls []zabbix.Call
	for id, h := range hosts {
		hb, ok := h.Items[node.Heartbeat]
		if !ok || hb.LastClock > 0 {
			delete(s.archive, id)
			continue
		}
		if a, ok := s.archive[id]; ok && now.Sub(a.checkedAt) < archiveRecheck {
			h.ArchivedReport, h.ArchivedIP = a.clock, a.ip
			continue
		}
		l := &lookup{host: h}
		for i, m := range []node.Metric{node.Heartbeat, node.LastReport, node.SrcIP} {
			if it, ok := h.Items[m]; ok {
				calls = append(calls, zabbix.Call{Method: "history.get", Out: &l.rows[i], Params: map[string]any{
					"output": []string{"clock", "value"}, "history": it.ValueType, "itemids": it.ID,
					"sortfield": "clock", "sortorder": "DESC", "limit": 1,
				}})
			}
		}
		lookups = append(lookups, l)
	}
	if len(calls) == 0 {
		return nil
	}
	if err := s.api.Batch(ctx, token, calls...); err != nil {
		return err
	}
	for _, l := range lookups {
		for _, rows := range l.rows[:2] {
			if len(rows) > 0 {
				c, _ := strconv.ParseInt(rows[0].Clock, 10, 64)
				l.host.ArchivedReport = max(l.host.ArchivedReport, c)
			}
		}
		if ip := l.rows[2]; len(ip) > 0 {
			l.host.ArchivedIP = ip[0].Value
		}
		s.archive[l.host.HostID] = archived{clock: l.host.ArchivedReport, ip: l.host.ArchivedIP, checkedAt: now}
	}
	return nil
}

// CenterDown 表示 Zabbix Server 自身心跳已停止。
func (s *Snapshot) CenterDown(now time.Time) bool {
	for _, c := range s.centers {
		if stopped(c, now) {
			return true
		}
	}
	return false
}

// GatewayDown 表示网关失联，或刚恢复但仍处于抑制窗口内。
func (s *Snapshot) GatewayDown(id string, now time.Time) bool {
	g, ok := s.gateways[id]
	if !ok {
		return false
	}
	if stopped(g, now) {
		return true
	}
	return slices.ContainsFunc(s.Problems, func(p Problem) bool {
		return p.NodeID == id && p.Event == "gateway_lost" && p.ResolvedAt == 0
	})
}

func stopped(h *node.Host, now time.Time) bool {
	seen := h.LastSeen()
	return seen > 0 && now.Sub(time.Unix(seen, 0)) > 3*h.Period()
}

// GatewayName 返回网关展示名。
func (s *Snapshot) GatewayName(id string) string {
	if g, ok := s.gateways[id]; ok {
		return g.Name
	}
	return id
}

// Upstream 汇总某设备采集链路的状态。
func (s *Snapshot) Upstream(h *node.Host, st Status, now time.Time) node.Upstream {
	return node.Upstream{
		APIDown:     st.APIDown,
		CenterDown:  s.CenterDown(now),
		GatewayDown: h.Gateway != "" && s.GatewayDown(h.Gateway, now),
	}
}
