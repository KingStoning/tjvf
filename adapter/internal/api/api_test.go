package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/geoip"
	"github.com/KingStoning/tjvf/adapter/internal/history"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/source"
	"github.com/KingStoning/tjvf/adapter/internal/traffic"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

type obj = map[string]any

// fakeZabbix 以真实接口的字段形态返回数据。
type fakeZabbix struct {
	mu       sync.Mutex
	hosts    []obj
	items    []obj
	problems []obj
	history  map[string][]obj
	trends   []obj
	err      error
	calls    []zabbix.Call
	fetches  atomic.Int32
}

func (f *fakeZabbix) Batch(_ context.Context, token string, calls ...zabbix.Call) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if token != "service-token" {
		return fmt.Errorf("unexpected token")
	}
	if f.err != nil {
		return f.err
	}
	for _, c := range calls {
		f.calls = append(f.calls, c)
		p := c.Params.(map[string]any)
		var out any
		switch c.Method {
		case "host.get":
			f.fetches.Add(1)
			out = f.hosts
		case "item.get":
			out = f.items
		case "problem.get":
			out = f.problems
		case "trend.get":
			out = append([]obj{}, f.trends...)
		case "history.get":
			rows := []obj{}
			switch ids := p["itemids"].(type) {
			case []string:
				for _, id := range ids {
					rows = append(rows, f.history[id]...)
				}
			case string:
				if h := f.history[ids]; len(h) > 0 {
					rows = append(rows, h[len(h)-1])
				}
			}
			out = rows
		default:
			return fmt.Errorf("method %s must not be used", c.Method)
		}
		raw, _ := json.Marshal(out)
		if err := json.Unmarshal(raw, c.Out); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeZabbix) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func (f *fakeZabbix) addHost(hostid, id, name, groupID, group string, seen int64, tags ...obj) {
	f.hosts = append(f.hosts, obj{"hostid": hostid, "host": id, "name": name, "maintenance_status": "0",
		"hostgroups": []obj{{"groupid": groupID, "name": group}}, "tags": tags,
		"inheritedTags": []obj{{"tag": "interval", "value": "60"}}})
	for i, m := range []struct{ metric, vt, value string }{
		{"heartbeat", "3", "1"}, {"cpu_pct", "0", "11.2"}, {"mem_pct", "0", "56.8"}, {"net_rx", "3", "82400"}, {"net_tx", "3", "9600"}, {"uptime", "3", "86400"},
	} {
		f.items = append(f.items, obj{"itemid": fmt.Sprintf("%s-%d", hostid, i), "hostid": hostid, "value_type": m.vt,
			"lastclock": fmt.Sprint(seen), "lastvalue": m.value, "state": "0", "tags": []obj{{"tag": "metric", "value": m.metric}}})
	}
}

type fakeAuth struct {
	mu sync.Mutex
	by map[string]*authz.Principal
}

func (a *fakeAuth) Resolve(_ context.Context, header http.Header) (*authz.Principal, error) {
	cookie := header.Get("Cookie")
	a.mu.Lock()
	defer a.mu.Unlock()
	if cookie == "identity-down" {
		return nil, authz.ErrIdentityUnavailable
	}
	if p, ok := a.by[cookie]; ok {
		c := *p
		return &c, nil
	}
	return nil, authz.ErrUnauthenticated
}

type env struct {
	*testing.T
	zbx  *fakeZabbix
	auth *fakeAuth
	h    http.Handler
	now  time.Time
}

var (
	oldFW = node.Group{ID: "22", Name: "旧固件"}
	vps   = node.Group{ID: "24", Name: "VPS"}
)

func setup(t *testing.T) *env {
	now := time.Now()
	z := &fakeZabbix{history: map[string][]obj{}}
	z.addHost("1", "demo-01", "旧机 01", "22", "旧固件", now.Unix(), obj{"tag": "gateway", "value": "gw-01"})
	z.addHost("2", "vps-01", "VPS 01", "24", "VPS", now.Unix())
	z.addHost("3", "secret-db", "内部数据库", "99", "内部", now.Unix())
	z.addHost("9", "gw-01", "网关 A", "90", "采集网关", now.Unix(), obj{"tag": "role", "value": "gateway"})
	a := &fakeAuth{by: map[string]*authz.Principal{
		"old":   {UserID: "1", Role: authz.Viewer, Groups: []node.Group{oldFW}, Nodes: map[string]bool{"demo-01": true}},
		"vps":   {UserID: "2", Role: authz.Viewer, Groups: []node.Group{vps}, Nodes: map[string]bool{"vps-01": true}},
		"admin": {UserID: "3", Role: authz.Admin, Groups: []node.Group{oldFW, vps}, Nodes: map[string]bool{"demo-01": true, "vps-01": true, "gw-01": true}},
		"none":  {UserID: "4", Role: authz.Viewer},
	}}
	token := func() (string, error) { return "service-token", nil }
	groups := []string{"旧固件", "新固件", "VPS"}
	s := &Server{Source: source.New(z, token, groups, 10*time.Second), History: history.NewService(z, token, 2),
		Traffic: traffic.New(z, token, time.UTC), Auth: a,
		General: ratelimit.New(6000, 6000), HistoryLimit: ratelimit.New(60, 5), DisplayGroups: groups, Now: time.Now}
	return &env{t, z, a, s.Handler(), now}
}

func (e *env) get(cookie, path string) (int, string, obj) {
	e.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Cookie", cookie)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var body obj
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, w.Body.String(), body
}

func ids(body obj) string {
	var out []string
	for _, it := range body["items"].([]any) {
		m := it.(obj)
		if id, ok := m["nodeId"]; ok {
			out = append(out, id.(string)+":"+m["event"].(string)+":"+m["status"].(string))
		} else {
			out = append(out, m["id"].(string))
		}
	}
	return strings.Join(out, ",")
}

func TestLoginRequired(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/api/v1/nodes", "/api/v1/nodes/demo-01", "/api/v1/nodes/demo-01/history?range=1h", "/api/v1/nodes/demo-01/traffic", "/api/v1/alerts"} {
		if code, _, _ := e.get("", p); code != 401 {
			t.Errorf("%s anonymous: %d", p, code)
		}
		if code, _, _ := e.get("identity-down", p); code != 503 {
			t.Errorf("%s identity down must fail closed: %d", p, code)
		}
	}
	if n := e.zbx.fetches.Load(); n != 0 {
		t.Errorf("unauthenticated requests reached zabbix %d times", n)
	}
}

func TestScopeFiltering(t *testing.T) {
	e := setup(t)
	for cookie, want := range map[string]string{"old": "demo-01", "vps": "vps-01", "admin": "demo-01,vps-01", "none": ""} {
		code, raw, body := e.get(cookie, "/api/v1/nodes")
		if code != 200 || ids(body) != want {
			t.Errorf("%s: %d %s", cookie, code, raw)
		}
		if strings.Contains(raw, "secret-db") || strings.Contains(raw, "内部") || strings.Contains(raw, "gw-01") {
			t.Errorf("%s: leaked infrastructure hosts: %s", cookie, raw)
		}
	}
	if _, _, body := e.get("old", "/api/v1/nodes?group=VPS"); ids(body) != "" {
		t.Error("unauthorised group filter must return an empty list")
	}
}

func TestForbiddenAndMissingAreIndistinguishable(t *testing.T) {
	e := setup(t)
	_, missing, _ := e.get("old", "/api/v1/nodes/no-such-device")
	for _, path := range []string{"vps-01", "secret-db", "gw-01", "vps-01/history?range=1h", "no-such/history?range=1h", "vps-01/traffic", "secret-db/traffic", "no-such/traffic"} {
		code, raw, _ := e.get("old", "/api/v1/nodes/"+path)
		if code != 404 || raw != missing {
			t.Errorf("%s: %d %s", path, code, raw)
		}
	}
}

func TestRevocationAppliesToNextRequest(t *testing.T) {
	e := setup(t)
	e.zbx.history["1-1"] = []obj{{"itemid": "1-1", "clock": fmt.Sprint(e.now.Unix() - 60), "value": "42"}}
	path := "/api/v1/nodes/demo-01/history?range=1h&metrics=cpuPct"
	if code, raw, _ := e.get("old", path); code != 200 || !strings.Contains(raw, "42") {
		t.Fatalf("before: %d %s", code, raw)
	}
	e.auth.mu.Lock()
	e.auth.by["old"].Groups = nil
	e.auth.mu.Unlock()
	for _, p := range []string{path, "/api/v1/nodes/demo-01"} {
		if code, raw, _ := e.get("old", p); code != 404 {
			t.Errorf("after revocation %s: %d %s", p, code, raw)
		}
	}
	if _, _, body := e.get("old", "/api/v1/nodes"); ids(body) != "" {
		t.Error("list still shows revoked devices")
	}
	e.auth.mu.Lock()
	delete(e.auth.by, "old")
	e.auth.mu.Unlock()
	if code, _, _ := e.get("old", path); code != 401 {
		t.Error("terminated session must be rejected")
	}
}

// 设备改组或撤销后，共用快照仍含旧分组，但逐请求核验的可见设备已不包含它。
func TestDeviceRevocationDoesNotWaitForCache(t *testing.T) {
	e := setup(t)
	if _, _, body := e.get("admin", "/api/v1/nodes"); ids(body) != "demo-01,vps-01" {
		t.Fatal("precondition")
	}
	e.zbx.set(func() {
		e.zbx.problems = []obj{{"eventid": "1", "clock": "1", "severity": "4", "r_clock": "0", "suppressed": "0",
			"tags": []obj{{"tag": "event", "value": "device_lost"}, {"tag": "node", "value": "demo-01"}}}}
	})
	e.auth.mu.Lock()
	delete(e.auth.by["admin"].Nodes, "demo-01")
	e.auth.mu.Unlock()
	if _, raw, body := e.get("admin", "/api/v1/nodes"); ids(body) != "vps-01" {
		t.Errorf("list: %s", raw)
	}
	for _, p := range []string{"/api/v1/nodes/demo-01", "/api/v1/nodes/demo-01/history?range=1h"} {
		if code, _, _ := e.get("admin", p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if _, raw, _ := e.get("admin", "/api/v1/alerts"); strings.Contains(raw, "demo-01") {
		t.Errorf("alerts: %s", raw)
	}
	if n := e.zbx.fetches.Load(); n != 1 {
		t.Errorf("snapshot refetched: %d", n)
	}
}

func TestConcurrentRequestsShareOneUpstreamFetch(t *testing.T) {
	e := setup(t)
	var wg sync.WaitGroup
	for range 60 {
		wg.Go(func() {
			if code, _, _ := e.get("admin", "/api/v1/nodes"); code != 200 {
				t.Errorf("got %d", code)
			}
		})
	}
	wg.Wait()
	if n := e.zbx.fetches.Load(); n != 1 {
		t.Fatalf("expected one upstream fetch, got %d", n)
	}
}

func TestUpstreamFailureKeepsStampedValues(t *testing.T) {
	e := setup(t)
	e.zbx.set(func() { e.zbx.err = zabbix.ErrUnavailable })
	if code, _, _ := e.get("old", "/api/v1/nodes"); code != 503 {
		t.Fatalf("without a snapshot: %d", code)
	}

	e = setup(t)
	token := func() (string, error) { return "service-token", nil }
	src := source.New(e.zbx, token, []string{"旧固件", "VPS"}, 0) // ttl 为 0，每次请求都尝试刷新
	s := &Server{Source: src, History: history.NewService(e.zbx, token, 1), Traffic: traffic.New(e.zbx, token, time.UTC), Auth: e.auth, General: ratelimit.New(600, 600),
		HistoryLimit: ratelimit.New(60, 60), DisplayGroups: []string{"旧固件", "VPS"}, Now: time.Now}
	e.h = s.Handler()
	_, _, fresh := e.get("old", "/api/v1/nodes")
	e.zbx.set(func() { e.zbx.err = zabbix.ErrUnavailable })
	code, raw, body := e.get("old", "/api/v1/nodes")
	n := body["items"].([]any)[0].(obj)
	health := body["sourceHealth"].(obj)
	if code != 200 || n["state"] != "source_error" || n["stale"] != true || n["cpuPct"] != 11.2 || health["status"] != "down" || health["lastSuccessAt"] == nil {
		t.Fatalf("stale response: %d %s", code, raw)
	}
	if n["asOf"] != fresh["items"].([]any)[0].(obj)["asOf"] {
		t.Error("old values must keep their original timestamp")
	}
	if code, _, _ := e.get("old", "/api/v1/nodes/demo-01/history?range=1h"); code != 504 {
		t.Errorf("history during outage: %d", code)
	}
}

func TestUnverifiedPrincipalOnlySeesStaleData(t *testing.T) {
	e := setup(t)
	e.auth.by["old"].Unverified = true
	_, _, body := e.get("old", "/api/v1/nodes")
	if n := body["items"].([]any)[0].(obj); n["state"] != "source_error" || body["sourceHealth"].(obj)["status"] != "down" {
		t.Fatalf("got %v", body)
	}
	if code, _, _ := e.get("old", "/api/v1/nodes/demo-01/history?range=1h"); code != 503 {
		t.Errorf("history: %d", code)
	}
}

func TestGatewayFailureMarksOnlyItsDevices(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-10 * time.Minute).Unix()
	for _, it := range e.zbx.items {
		it["lastclock"] = fmt.Sprint(old)
	}
	_, _, body := e.get("admin", "/api/v1/nodes")
	states := map[string]any{}
	for _, it := range body["items"].([]any) {
		states[it.(obj)["id"].(string)] = it.(obj)["state"]
	}
	if states["demo-01"] != "source_error" || states["vps-01"] != "offline" {
		t.Fatalf("states: %v", states)
	}
	health := body["sourceHealth"].(obj)
	if health["status"] != "degraded" || fmt.Sprint(health["affected"]) != "[网关 A]" {
		t.Errorf("health: %v", health)
	}
	if _, _, b := e.get("vps", "/api/v1/nodes"); b["sourceHealth"].(obj)["status"] != "ok" {
		t.Error("gateway failure leaked to a user without its devices")
	}
}

func TestGatewayRecoveryWindowKeepsSuppressing(t *testing.T) {
	e := setup(t)
	for _, it := range e.zbx.items {
		if it["hostid"] == "1" {
			it["lastclock"] = fmt.Sprint(e.now.Add(-10 * time.Minute).Unix())
		}
	}
	e.zbx.problems = []obj{{"eventid": "5", "clock": "1", "severity": "4", "r_clock": "0", "suppressed": "0",
		"tags": []obj{{"tag": "event", "value": "gateway_lost"}, {"tag": "node", "value": "gw-01"}}}}
	if _, _, b := e.get("old", "/api/v1/nodes/demo-01"); b["state"] != "source_error" {
		t.Fatalf("网关心跳已恢复但设备仍在退避期，应保持采集异常: %v", b["state"])
	}
}

func TestPagination(t *testing.T) {
	e := setup(t)
	for i := range 130 {
		id := fmt.Sprintf("n-%03d", i)
		e.zbx.addHost(fmt.Sprint(100+i), id, fmt.Sprintf("旧机 %d", i), "22", "旧固件", e.now.Unix())
		e.auth.by["old"].Nodes[id] = true
	}
	_, _, body := e.get("old", "/api/v1/nodes")
	if n := len(body["items"].([]any)); n != 50 {
		t.Errorf("default limit: %d", n)
	}
	seen, cursor := map[string]bool{}, ""
	for {
		_, _, body := e.get("old", "/api/v1/nodes?limit=999&cursor="+cursor)
		items := body["items"].([]any)
		if len(items) > 100 {
			t.Fatalf("limit not capped: %d", len(items))
		}
		for _, it := range items {
			seen[it.(obj)["id"].(string)] = true
		}
		if body["nextCursor"] == nil {
			break
		}
		cursor = body["nextCursor"].(string)
	}
	if len(seen) != 131 {
		t.Errorf("saw %d", len(seen))
	}
	for _, q := range []string{"limit=0", "limit=x", "cursor=%25", "state=broken"} {
		if code, _, _ := e.get("old", "/api/v1/nodes?"+q); code != 400 {
			t.Errorf("%s: %d", q, code)
		}
	}
}

func TestHistoryGroupsByValueTypeAndLimits(t *testing.T) {
	e := setup(t)
	for i := range 10_000 {
		clock := fmt.Sprint(e.now.Unix() - int64(10_000-i)*60)
		e.zbx.history["1-1"] = append(e.zbx.history["1-1"], obj{"itemid": "1-1", "clock": clock, "value": fmt.Sprint(i % 90)})
		e.zbx.history["1-3"] = append(e.zbx.history["1-3"], obj{"itemid": "1-3", "clock": clock, "value": fmt.Sprint(i)})
	}
	code, raw, _ := e.get("old", "/api/v1/nodes/demo-01/history?range=7d&metrics=rxBps,cpuPct")
	var res history.Result
	if err := json.Unmarshal([]byte(raw), &res); code != 200 || err != nil || len(res.Series) != 2 {
		t.Fatalf("%d %v", code, err)
	}
	for _, s := range res.Series {
		if len(s.Points) > history.MaxPoints || !s.Downsampled {
			t.Errorf("%s: %d points", s.Metric, len(s.Points))
		}
	}
	types := map[int]string{}
	for _, c := range e.zbx.calls {
		if c.Method == "history.get" {
			p := c.Params.(map[string]any)
			types[p["history"].(int)] = fmt.Sprint(p["itemids"])
		}
	}
	if types[0] != "[1-1]" || types[3] != "[1-3]" {
		t.Errorf("value types not grouped: %v", types)
	}
	for _, q := range []string{"", "range=90d", "range=1h&metrics=passwd", "range=1h&metrics=cpuPct,"} {
		if code, _, _ := e.get("old", "/api/v1/nodes/demo-01/history?"+q); code != 400 {
			t.Errorf("%q: %d", q, code)
		}
	}
	limited := false
	for range 10 {
		code, _, _ := e.get("old", "/api/v1/nodes/demo-01/history?range=1h")
		limited = limited || code == 429
	}
	if !limited {
		t.Error("excess history queries must return 429")
	}
}

func TestAlertsAreMergedScopedAndRedacted(t *testing.T) {
	e := setup(t)
	mk := func(id, nodeID, event string, start, resolved int64) obj {
		return obj{"eventid": id, "clock": fmt.Sprint(start), "severity": "4", "r_clock": fmt.Sprint(resolved), "suppressed": "0",
			"name": "Agent 10.1.2.3 unreachable", "tags": []obj{{"tag": "event", "value": event}, {"tag": "node", "value": nodeID}}}
	}
	now := e.now.Unix()
	e.zbx.problems = []obj{
		mk("4", "demo-01", "device_lost", now-60, 0), mk("3", "demo-01", "device_lost", now-3600, 0), mk("2", "demo-01", "device_lost", now-9000, now-8000),
		mk("5", "demo-01", "disk_full", now-500, now-100), mk("6", "vps-01", "disk_full", now-50, 0), mk("7", "secret-db", "disk_full", now-50, 0),
		mk("8", "gw-01", "gateway_lost", now-50, 0),
	}
	_, raw, body := e.get("old", "/api/v1/alerts")
	if got := ids(body); got != "demo-01:device_lost:active,demo-01:disk_full:resolved" {
		t.Errorf("got %s", got)
	}
	first := body["items"].([]any)[0].(obj)
	if first["id"] != "3" || first["durationSec"].(float64) < 3590 {
		t.Errorf("merge must keep the earliest active start: %v", first)
	}
	if strings.Contains(raw, "10.1.2.3") || strings.Contains(raw, "Agent") {
		t.Errorf("raw problem name leaked: %s", raw)
	}
	if _, _, b := e.get("admin", "/api/v1/alerts?severity=high"); !strings.Contains(ids(b), "gw-01:gateway_lost") {
		t.Error("admin should see gateway alerts")
	}
	if code, _, _ := e.get("old", "/api/v1/alerts?severity=nope"); code != 400 {
		t.Error("invalid severity accepted")
	}
}

func TestLongLostDeviceIsOfflineNotPending(t *testing.T) {
	e := setup(t)
	for _, it := range e.zbx.items {
		if it["hostid"] == "1" {
			it["lastclock"], it["lastvalue"] = "0", ""
		}
	}
	seen := e.now.Add(-40 * time.Hour).Unix()
	e.zbx.history["1-0"] = []obj{{"clock": fmt.Sprint(seen)}}
	_, _, b := e.get("old", "/api/v1/nodes/demo-01")
	if b["state"] != "offline" || b["asOf"] != time.Unix(seen, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("got state=%v asOf=%v", b["state"], b["asOf"])
	}
}

func TestCountryFromGeo(t *testing.T) {
	now := time.Now()
	z := &fakeZabbix{history: map[string][]obj{}}
	z.addHost("1", "demo-01", "旧机 01", "22", "旧固件", now.Unix())
	z.addHost("2", "vps-01", "VPS 01", "24", "VPS", now.Unix())
	// 给两台设备自动地址（inventory oob_ip），一台落在 JP 段，一台是内网。
	z.hosts[0]["inventory"] = obj{"oob_ip": "203.0.113.9"}
	z.hosts[1]["inventory"] = obj{"oob_ip": "10.0.0.5"}
	a := &fakeAuth{by: map[string]*authz.Principal{
		"admin": {UserID: "3", Role: authz.Admin, Groups: []node.Group{oldFW, vps},
			Nodes: map[string]bool{"demo-01": true, "vps-01": true}},
	}}
	token := func() (string, error) { return "service-token", nil }
	groups := []string{"旧固件", "新固件", "VPS"}
	geo, err := geoip.Load("../geoip/testdata/country-lite.csv")
	if err != nil {
		t.Fatalf("加载国家库: %v", err)
	}
	s := &Server{Source: source.New(z, token, groups, 10*time.Second), History: history.NewService(z, token, 2),
		Auth: a, General: ratelimit.New(6000, 6000), HistoryLimit: ratelimit.New(60, 5), DisplayGroups: groups,
		Now: time.Now, Geo: geo}
	e := &env{t, z, a, s.Handler(), now}

	_, _, body := e.get("admin", "/api/v1/nodes")
	got := map[string]string{}
	for _, it := range body["items"].([]any) {
		m := it.(obj)
		cc, _ := m["country"].(string)
		got[m["id"].(string)] = cc
	}
	if got["demo-01"] != "JP" {
		t.Errorf("demo-01 country = %q，想要 JP（203.0.113.9）", got["demo-01"])
	}
	if got["vps-01"] != "" {
		t.Errorf("vps-01 内网地址不应有国家，得到 %q", got["vps-01"])
	}
}

func TestNoGeoNoCountry(t *testing.T) {
	// 未配置国家库时不应报错，也不输出 country。
	e := setup(t)
	e.zbx.hosts[0]["inventory"] = obj{"oob_ip": "203.0.113.9"}
	_, raw, _ := e.get("admin", "/api/v1/nodes")
	if strings.Contains(raw, "\"country\"") {
		t.Errorf("未配置国家库却出现 country 字段：%s", raw)
	}
}
