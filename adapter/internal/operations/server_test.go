package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/source"
)

type obj = map[string]any

const bootOld = "0123456789abcdef0123456789abcdef"

// env 用假的身份服务与监控数据搭起完整的服务。
type env struct {
	*testing.T
	srv     *Server
	h       http.Handler
	now     time.Time
	users   map[string]*authz.Principal // Cookie 或密钥 -> 调用者
	hosts   []*node.Host
	status  source.Status
	down    bool
	config  string // 配置目录
	secrets string // 凭据目录
	state   string // 数据目录
}

func (e *env) Resolve(_ context.Context, h http.Header) (*authz.Principal, error) {
	p, ok := e.users[h.Get("Cookie")+h.Get("Authorization")]
	if !ok {
		return nil, authz.ErrUnauthenticated
	}
	return p, nil
}

func (e *env) Confirm(ctx context.Context, h http.Header) (*authz.Principal, error) {
	p, err := e.Resolve(ctx, h)
	switch {
	case err != nil:
		return nil, err
	case p.KeyID == "" && h.Get("X-CSRF-Token") != "csrf":
		return nil, authz.ErrForbidden
	case p.Unverified:
		return nil, authz.ErrIdentityUnavailable
	}
	return p, nil
}

func (e *env) Current(context.Context) (*source.Snapshot, source.Status, error) {
	if e.down {
		return nil, source.Status{APIDown: true}, source.ErrNoData
	}
	snap := &source.Snapshot{FetchedAt: e.now, Hosts: e.hosts, ByID: map[string]*node.Host{}}
	for _, h := range e.hosts {
		snap.ByID[h.ID] = h
	}
	return snap, e.status, nil
}

var (
	oldGroup = node.Group{ID: "22", Name: "旧固件"}
	vpsGroup = node.Group{ID: "24", Name: "VPS"}
)

// device 生成一台刚刚上报过的设备。
func (e *env) device(id, kind string, g node.Group, items map[node.Metric]string) *node.Host {
	h := &node.Host{HostID: id, ID: id, Name: "设备 " + id, Groups: []node.Group{g}, Interval: 60, Source: kind, Items: map[node.Metric]node.Item{}}
	set := func(m node.Metric, v string) {
		h.Items[m] = node.Item{LastClock: e.now.Unix() - 10, LastValue: v, Supported: true}
	}
	if kind == node.TypePing {
		set(node.ReachableM, "1")
	} else {
		set(node.Heartbeat, "1")
		set(node.DiskPct, "42")
		set(node.DiskAvail, "900000000")
		set(node.DiskStateM, "0")
	}
	for m, v := range items {
		set(m, v)
	}
	return h
}

func setup(t *testing.T) *env {
	e := &env{T: t, now: time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC), config: t.TempDir(), secrets: t.TempDir(), state: t.TempDir()}
	all := map[string]bool{"old-01": true, "old-02": true, "vps-01": true, "vps-02": true, "snmp-01": true, "ping-01": true}
	e.users = map[string]*authz.Principal{
		"admin":    {UserID: "3", Username: "panel-admin", Role: authz.Admin, Groups: []node.Group{oldGroup, vpsGroup}, Nodes: all},
		"approver": {UserID: "4", Username: "approver", Role: authz.Admin, Groups: []node.Group{oldGroup, vpsGroup}, Nodes: all},
		"viewer":   {UserID: "7", Username: "viewer", Role: authz.Viewer, Groups: []node.Group{oldGroup, vpsGroup}, Nodes: all},
		"Bearer read": {UserID: "key-r", Username: "AI:查看", Role: authz.Viewer, Groups: []node.Group{vpsGroup}, Nodes: map[string]bool{"vps-01": true, "vps-02": true},
			KeyID: "r", Scopes: []string{"read"}},
		"Bearer install": {UserID: "key-i", Username: "AI:安装", Role: authz.Viewer, Groups: []node.Group{vpsGroup}, Nodes: map[string]bool{"vps-01": true}, KeyID: "i", Scopes: []string{"install"}},
	}
	e.hosts = []*node.Host{
		e.device("old-01", node.TypeCollector, oldGroup, map[node.Metric]string{node.BootID: bootOld}),
		e.device("old-02", node.TypeCollector, oldGroup, map[node.Metric]string{node.BootID: strings.Repeat("a", 32), node.ProbeInfo: "1.2.0 armv5te-soft 2.6.39 armv5tejl"}),
		e.device("vps-01", node.TypeAgent, vpsGroup, map[node.Metric]string{node.BootID: "11111111-1111-1111-1111-111111111111", node.ProbeVersion: "7.0.33", node.ProbeOS: "Ubuntu 24.04 LTS", node.ProbeArch: "x86_64"}),
		e.device("vps-02", node.TypeAgent, vpsGroup, map[node.Metric]string{node.ProbeVersion: "7.0.33", node.ProbeVariant: "2"}),
		e.device("snmp-01", node.TypeSNMP, oldGroup, nil),
		e.device("ping-01", node.TypePing, oldGroup, nil),
	}
	e.start()
	return e
}

// start 打开数据目录并建立服务，再次调用相当于重启。
func (e *env) start() {
	e.Helper()
	clock := func() time.Time { return e.now }
	store, err := OpenStore(e.state, clock)
	if err != nil {
		e.Fatal(err)
	}
	dir := filepath.Join(e.state, "audit")
	_ = os.Mkdir(dir, 0o700)
	log, err := audit.Open(dir, []byte("k"))
	if err != nil {
		e.Fatal(err)
	}
	e.srv = &Server{Auth: e, Monitor: e, Store: store, Audit: log, Limit: ratelimit.New(60000, 10000), ConfigDir: e.config, CredentialsDir: e.secrets, Now: clock}
	e.h = e.srv.Handler()
}

func (e *env) configure(v any) {
	e.Helper()
	raw, _ := json.Marshal(v)
	if s, ok := v.(string); ok {
		raw = []byte(s)
	}
	if err := os.WriteFile(filepath.Join(e.config, configName), raw, 0o600); err != nil {
		e.Fatal(err)
	}
}

// call 以 who 的身份访问接口。who 是 Cookie 名称，或以 Bearer 开头的密钥。
func (e *env) call(who, method, path string, body any, edit ...func(*http.Request)) (int, obj) {
	e.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, "/api/v1/operations"+path, strings.NewReader(string(raw)))
	if strings.HasPrefix(who, "Bearer") {
		r.Header.Set("Authorization", who)
	} else {
		r.Header.Set("Cookie", who)
		r.Header.Set("X-CSRF-Token", "csrf")
	}
	for _, f := range edit {
		f(r)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var out obj
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *env) items(who string) map[string]obj {
	e.Helper()
	code, body := e.call(who, "GET", "/devices", nil)
	if code != 200 {
		e.Fatalf("%d %v", code, body)
	}
	out := map[string]obj{}
	for _, d := range body["items"].([]any) {
		out[d.(obj)["id"].(string)] = d.(obj)
	}
	return out
}

func (e *env) audits() string {
	e.Helper()
	recs, err := e.srv.Audit.Recent(200)
	if err != nil {
		e.Fatal(err)
	}
	var out []string
	for _, r := range slices.Backward(recs) {
		out = append(out, strings.Join([]string{r.Event, r.Actor, r.Target, r.Ticket, r.Result, r.Detail}, "|"))
	}
	return strings.Join(out, "\n")
}

// 升级面板后，没有任何登记的旧设备：监控保留，未知就是未知，不推断有终端或能升级。
func TestExistingDevicesAfterPanelUpgrade(t *testing.T) {
	e := setup(t)
	items := e.items("admin")
	if len(items) != 6 {
		t.Fatalf("%v", items)
	}
	for id, want := range map[string][4]any{ // 终端、升级、探针类型、版本
		"old-01": {"unknown", "needs_migration", "collector", nil}, "old-02": {"unknown", "needs_migration", "collector", "1.2.0"},
		"vps-01": {"unknown", "needs_migration", "agent", "7.0.33"}, "vps-02": {"unknown", "needs_migration", "agent2", "7.0.33"},
		"snmp-01": {"monitor_only", "not_applicable", "snmpv3", nil}, "ping-01": {"monitor_only", "not_applicable", "reachability", nil},
	} {
		d := items[id]
		got := [4]any{d["terminal"].(obj)["state"], d["update"].(obj)["state"], d["probe"].(obj)["type"], d["probe"].(obj)["version"]}
		if got != want || d["terminal"].(obj)["access"] != "no_grant" {
			t.Errorf("%s: %v %v", id, got, d["terminal"])
		}
	}
	if p := items["vps-01"]["probe"].(obj)["platform"]; p != "Ubuntu 24.04 LTS · x86_64" {
		t.Error(p)
	}
	_, body := e.call("admin", "GET", "/devices/old-01", nil)
	if f := body["features"].(obj); f["terminal"].(obj)["status"] != "off" || f["updates"].(obj)["status"] != "off" {
		t.Errorf("两项功能应默认关闭: %v", f)
	}
}

func TestWhoCanSeeOperations(t *testing.T) {
	e := setup(t)
	for who, want := range map[string]int{"admin": 200, "viewer": 404, "nobody": 401, "Bearer read": 200, "Bearer install": 404, "Bearer x": 401} {
		if code, _ := e.call(who, "GET", "/devices", nil); code != want {
			t.Errorf("%s: %d，应为 %d", who, code, want)
		}
	}
	// 密钥只能看到自己分组内的设备，越权与不存在返回相同的结果。
	if items := e.items("Bearer read"); len(items) != 2 || items["old-01"] != nil {
		t.Errorf("%v", items)
	}
	code, denied := e.call("Bearer read", "GET", "/devices/old-01", nil)
	_, missing := e.call("Bearer read", "GET", "/devices/none", nil)
	if code != 404 || fmt.Sprint(denied) != fmt.Sprint(missing) {
		t.Errorf("%d %v %v", code, denied, missing)
	}
	// 设备被撤销后立即不可见，不等快照刷新。
	e.users["admin"].Nodes = map[string]bool{"vps-01": true}
	if items := e.items("admin"); len(items) != 1 {
		t.Errorf("%v", items)
	}
}

func TestInvalidConfigurationOnlyDisablesFeatures(t *testing.T) {
	e := setup(t)
	good := obj{"id": "OPS-1", "user": "panel-admin", "actions": []string{"terminal"}, "groups": []string{"VPS"}, "expiresAt": "2027-01-01T00:00:00Z"}
	with := func(k string, v any) obj {
		g := obj{}
		for a, b := range good {
			g[a] = b
		}
		g[k] = v
		return obj{"grants": []obj{g}}
	}
	for name, c := range map[string]any{
		"不是 JSON": "{", "未知字段": obj{"token": "x"}, "明文地址": obj{"terminal": obj{"enabled": true, "bastion": "http://b.example.com"}},
		"地址带路径": obj{"terminal": obj{"enabled": true, "bastion": "https://b.example.com/x?token=1"}}, "更新服务无地址": obj{"updates": obj{"enabled": true}},
		"证书路径": obj{"terminal": obj{"ca": "../x.pem"}}, "未知操作": with("actions", []string{"root"}), "没有期限": with("expiresAt", "0001-01-01T00:00:00Z"),
		"没有范围": with("groups", []string{}), "没有编号": with("id", ""), "重复编号": obj{"grants": []obj{good, good}},
	} {
		e.configure(c)
		code, body := e.call("admin", "GET", "/devices", nil)
		if code != 200 || body["features"].(obj)["terminal"].(obj)["status"] != "invalid" || body["features"].(obj)["terminal"].(obj)["message"] == "" {
			t.Errorf("%s: %d %v", name, code, body["features"])
		}
	}
	e.configure(obj{"grants": []obj{good}})
	items := e.items("admin")
	if items["vps-01"]["terminal"].(obj)["access"] != "allowed" || items["old-01"]["terminal"].(obj)["access"] != "no_grant" {
		t.Errorf("%v", items)
	}
	e.now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if a := e.items("admin")["vps-01"]["terminal"].(obj)["access"]; a != "grant_expired" {
		t.Error(a)
	}
}

func TestMonitoringOutage(t *testing.T) {
	e := setup(t)
	e.down = true
	if code, body := e.call("admin", "GET", "/devices", nil); code != 503 || body["error"].(obj)["code"] != "source_unavailable" {
		t.Errorf("%d %v", code, body)
	}
}

func TestMigrationRunsOnce(t *testing.T) {
	e := setup(t)
	if err := e.srv.Store.UpdateRecord("old-01", func(r *Record) error { r.Terminal = &Terminal{Service: ServiceSSH}; return nil }); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(filepath.Join(e.state, "devices.json"))
	for range 2 {
		e.now = e.now.Add(time.Hour)
		e.start()
	}
	again, _ := os.ReadFile(filepath.Join(e.state, "devices.json"))
	if string(first) != string(again) {
		t.Errorf("重复迁移改变了数据:\n%s\n%s", first, again)
	}
	var s deviceState
	if err := json.Unmarshal(again, &s); err != nil || s.Schema != len(migrations) || len(s.Migrations) != len(migrations) || len(s.Devices) != 1 {
		t.Errorf("%+v %v", s, err)
	}
	if e.items("admin")["old-01"]["terminal"].(obj)["state"] != "unbound" {
		t.Error("登记内容丢失")
	}
	// 数据由更新的版本写入时拒绝启动，不破坏数据。
	s.Schema = len(migrations) + 1
	raw, _ := json.Marshal(s)
	_ = os.WriteFile(filepath.Join(e.state, "devices.json"), raw, 0o600)
	if _, err := OpenStore(e.state, time.Now); err == nil || !strings.Contains(err.Error(), "更新的版本") {
		t.Errorf("%v", err)
	}
	_ = os.WriteFile(filepath.Join(e.state, "devices.json"), []byte("{"), 0o600)
	if _, err := OpenStore(e.state, time.Now); err == nil {
		t.Error("接受了损坏的数据")
	}
}

func TestFailedSaveKeepsPreviousState(t *testing.T) {
	e := setup(t)
	if err := os.RemoveAll(e.state); err != nil {
		t.Fatal(err)
	}
	err := e.srv.Store.UpdateRecord("old-01", func(r *Record) error { r.Terminal = &Terminal{Service: ServiceSSH}; return nil })
	if err == nil || len(e.srv.Store.Records()) != 0 {
		t.Errorf("%v %v", err, e.srv.Store.Records())
	}
}
