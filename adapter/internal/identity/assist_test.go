package identity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
)

const nodesBody = `{"items":[
 {"id":"old-01","name":"旧机 01","state":"offline","asOf":"2026-01-01T00:00:00Z","groups":[{"id":"22","name":"旧固件"}]},
 {"id":"vps-01","name":"云主机 01","state":"online","diskPct":95.5,"diskState":"ok","groups":[{"id":"24","name":"VPS"}]}],
 "nextCursor":null,"asOf":"2026-01-01T00:05:00Z","sourceHealth":{"status":"ok"}}`

func setupAssist(t *testing.T) (*env, *client) {
	e := setup(t)
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer lmk_") {
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/history"):
			fmt.Fprint(w, `{"series":[{"metric":"cpuPct","unit":"%","points":[[1000,10],[2000,null],[3000,30]]}]}`)
		case r.URL.Path == "/api/v1/alerts":
			fmt.Fprint(w, `{"items":[{"id":"1"}]}`)
		default:
			fmt.Fprint(w, nodesBody)
		}
	}))
	t.Cleanup(adapter.Close)
	store, err := assist.Open(filepath.Join(t.TempDir(), "assist.json"), func() time.Time { return e.now })
	if err != nil {
		t.Fatal(err)
	}
	registry, err := assist.OpenRegistry(filepath.Join(t.TempDir(), "registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	// 接入助手账号有自己的令牌，权限范围与管理员相同。
	e.zbx.users["assist"] = &fakeUser{"9", "", "2", []string{"22", "24", "25", "26"}}
	e.zbx.sessions["assist-token"] = "assist"
	e.srv.Assist = &Assist{Store: store, Registry: registry, Token: func() (string, error) { return "assist-token", nil },
		PublicURL: "https://panel.example", AgentServer: "panel.example:10051", GatewayID: "gw-01", GatewayAddr: "192.168.1.10:8460",
		AdapterURL: adapter.URL, HTTP: adapter.Client(), KeyLimit: ratelimit.New(6000, 1000), EnrollLimit: ratelimit.New(6000, 1000)}
	e.h = e.srv.Handler()
	return e, e.login("admin", "Right-Pass-1")
}

func newKey(t *testing.T, a *client, groups []string, scopes ...string) string {
	t.Helper()
	code, body := a.do("POST", "/api/v1/admin/assist/keys", obj{"name": "助手", "scopes": scopes, "groupIds": groups, "days": 30})
	key, _ := body["key"].(string)
	if code != 201 || !strings.HasPrefix(key, "lmk_") {
		t.Fatalf("%d %v", code, body)
	}
	return key
}

func (e *env) rpc(key, method string, params any, edit ...func(*http.Request)) (int, obj) {
	e.Helper()
	raw, _ := json.Marshal(obj{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	r := httptest.NewRequest("POST", "https://panel.example/mcp", strings.NewReader(string(raw)))
	r.Header.Set("Authorization", "Bearer "+key)
	for _, f := range edit {
		f(r)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var body obj
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

// tool 调用工具，返回结构化结果与错误说明。
func (e *env) tool(key, name string, args obj) (obj, string) {
	e.Helper()
	code, body := e.rpc(key, "tools/call", obj{"name": name, "arguments": args})
	if failure, ok := body["error"].(obj); ok {
		return nil, fmt.Sprint(failure["message"])
	}
	result, ok := body["result"].(obj)
	if code != 200 || !ok {
		e.Fatalf("%s: %d %v", name, code, body)
	}
	if result["isError"] == true {
		return nil, result["content"].([]any)[0].(obj)["text"].(string)
	}
	return result["structuredContent"].(obj), ""
}

func (e *env) enroll(command, hostname, machine string) (int, map[string]string) {
	e.Helper()
	code := regexp.MustCompile(`lmi_[0-9a-f]+`).FindString(command)
	raw, _ := json.Marshal(obj{"code": code, "interface": "ens3", "hostname": hostname, "machine": machine})
	r := httptest.NewRequest("POST", "https://panel.example/api/v1/enroll", strings.NewReader(string(raw)))
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	out := map[string]string{}
	for line := range strings.Lines(w.Body.String()) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return w.Code, out
}

func TestMCPHandshakeAndScopes(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"22", "24"}, "read")
	code, body := e.rpc(key, "initialize", obj{"protocolVersion": "2025-03-26"})
	if code != 200 || body["result"].(obj)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("%d %v", code, body)
	}
	_, body = e.rpc(key, "initialize", obj{"protocolVersion": "1999-01-01"})
	if body["result"].(obj)["protocolVersion"] != "2025-06-18" {
		t.Error("未知版本应返回服务端支持的版本")
	}
	_, body = e.rpc(key, "tools/list", nil)
	for _, tool := range body["result"].(obj)["tools"].([]any) {
		if tool.(obj)["annotations"].(obj)["readOnlyHint"] != true {
			t.Errorf("只读密钥看到了 %v", tool.(obj)["name"])
		}
	}
	for _, name := range []string{"create_install_command", "update_devices", "approve_device", "no_such_tool"} {
		if _, msg := e.tool(key, name, obj{}); !strings.Contains(msg, "没有相应权限") {
			t.Errorf("%s: %q", name, msg)
		}
	}
	if _, msg := e.tool(key, "list_devices", obj{"grop": "VPS"}); !strings.Contains(msg, "参数无效") {
		t.Errorf("未知参数: %q", msg)
	}
	if code, _ := e.rpc(key, "ping", nil, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != 403 {
		t.Errorf("跨站来源: %d", code)
	}
	if code, _ := e.rpc(key, "ping", nil, func(r *http.Request) { r.Method = "GET" }); code != 405 {
		t.Errorf("GET: %d", code)
	}
	if code, _ := e.rpc("lmk_bad", "ping", nil); code != 401 {
		t.Errorf("无效密钥: %d", code)
	}
}

func TestMCPReadTools(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"22", "24"}, "read")
	out, _ := e.tool(key, "get_overview", obj{})
	if out["total"] != 2.0 || len(out["needsAttention"].([]any)) != 2 {
		t.Errorf("%v", out)
	}
	out, _ = e.tool(key, "list_devices", obj{"group": "VPS"})
	if first := out["devices"].([]any)[0].(obj); out["count"] != 1.0 || first["cpuPct"] != nil || first["group"] != "VPS" {
		t.Errorf("%v", out)
	}
	out, _ = e.tool(key, "get_history", obj{"deviceId": "old-01"})
	series := out["series"].([]any)[0].(obj)
	if series["min"] != 10.0 || series["avg"] != 20.0 || series["latest"] != 30.0 || series["gaps"] != 1.0 {
		t.Errorf("%v", series)
	}
	if _, msg := e.tool(key, "get_history", obj{"deviceId": "../session"}); msg != "设备编号无效" {
		t.Error(msg)
	}
	if out, _ := e.tool(key, "list_alerts", obj{}); out["count"] != 1.0 {
		t.Errorf("%v", out)
	}
}

func TestKeyCannotReachAdministration(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"22", "24"}, "read", "install", "organize")
	for _, path := range []string{"GET /api/v1/session", "GET /api/v1/admin/devices", "GET /api/v1/admin/assist", "GET /api/v1/admin/audit",
		"POST /api/v1/admin/assist/keys", "POST /api/v1/admin/devices/old-01/revoke", "POST /api/v1/admin/maintenance",
		"GET /api/v1/ops/nodes/old-01", "POST /api/v1/ops/nodes/old-01/sessions"} {
		method, target, _ := strings.Cut(path, " ")
		r := httptest.NewRequest(method, target, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	// 访客不能管理密钥。
	v := e.login("viewer", "Right-Pass-2")
	if code, _ := v.do("POST", "/api/v1/admin/assist/keys", obj{"name": "x", "scopes": []string{"read"}, "groupIds": []string{"22"}, "days": 1}); code != 404 {
		t.Errorf("访客创建密钥: %d", code)
	}
}

func TestInstallAgent(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"24"}, "install")
	if _, msg := e.tool(key, "create_install_command", obj{"kind": "agent", "group": "旧固件"}); !strings.Contains(msg, "可用分组：VPS") {
		t.Errorf("越权分组: %q", msg)
	}
	out, msg := e.tool(key, "create_install_command", obj{"kind": "agent", "group": "VPS", "name": "香港", "count": 2, "mount": "/"})
	if msg != "" {
		t.Fatal(msg)
	}
	command := out["command"].(string)
	if !strings.HasPrefix(command, "curl -fsSL https://panel.example/install.sh | LITEMON_CODE=lmi_") {
		t.Error(command)
	}
	code, got := e.enroll(command, "HK Node\n1", "machine-1")
	if code != 200 || got["name"] != "香港 01" || got["group"] != "VPS" || got["server"] != "panel.example:10051" || len(got["key"]) != 64 {
		t.Fatalf("%d %v", code, got)
	}
	if !strings.HasPrefix(got["node_id"], "hk-node-1-") || got["psk_identity"] != "litemon-"+got["node_id"] {
		t.Errorf("%v", got)
	}
	created := e.zbx.params["host.create"]
	if macros, _ := json.Marshal(created["macros"]); !strings.Contains(string(macros), `"value":"ens3"`) {
		t.Errorf("没有采用识别到的网卡: %s", macros)
	}
	if created["tls_psk"] != got["key"] || created["tls_accept"] != 2.0 {
		t.Errorf("%v", created)
	}
	// 接入时记录来源地址（httptest 默认 RemoteAddr 为 192.0.2.1）。
	if inv, _ := created["inventory"].(map[string]any); inv["oob_ip"] != "192.0.2.1" {
		t.Errorf("没有记录来源地址: %v", created["inventory"])
	}
	// 同一台机器重试：编号不变，密钥更换，不多占台数。
	_, again := e.enroll(command, "HK Node 1", "machine-1")
	if again["node_id"] != got["node_id"] || again["key"] == got["key"] {
		t.Errorf("%v", again)
	}
	if code, second := e.enroll(command, "b", "machine-2"); code != 200 || second["name"] != "香港 02" {
		t.Errorf("%d %v", code, second)
	}
	if code, _ := e.enroll(command, "c", "machine-3"); code != 410 {
		t.Errorf("超出台数: %d", code)
	}
	list, _ := e.tool(key, "list_installs", obj{})
	if devices := list["installs"].([]any)[0].(obj)["devices"].([]any); len(devices) != 2 {
		t.Errorf("%v", list)
	}
	// 撤销后的设备不能用原命令恢复。
	a.do("POST", "/api/v1/admin/devices/"+got["node_id"]+"/revoke", obj{"reason": "x"})
	if code, _ := e.enroll(command, "a", "machine-1"); code != 409 {
		t.Errorf("已撤销设备重新登记: %d", code)
	}
	log := e.audits()
	for _, want := range []string{"assist.key.create:admin:", "assist.install.create:AI:助手:", "device.enroll:AI:助手:" + got["node_id"]} {
		if !strings.Contains(log, want) {
			t.Errorf("审计缺少 %q\n%s", want, log)
		}
	}
	if strings.Contains(log, "lmi_") || strings.Contains(log, "lmk_") || strings.Contains(log, got["key"]) {
		t.Error("审计中出现凭据")
	}
}

// 旧设备经公网上报须由管理员明确允许。没有允许时说明原因，不影响面板的其他功能。
func TestCollectorGatewayAddress(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"22"}, "install")
	args := obj{"kind": "collector", "group": "旧固件", "arch": "armv5te-soft"}
	for _, c := range []struct {
		addr   string
		public bool
		issue  string // 空表示可以安装
		allow  string
	}{
		{"192.168.1.10:8460", false, "", ""},
		{"192.168.1.10:8460", true, "", ""},
		{"gw.example.com:8460", false, "LOCAL_GATEWAY_PUBLIC=yes", ""},
		{"203.0.113.10:8460", false, "LOCAL_GATEWAY_PUBLIC=yes", ""},
		{"gw.example.com:8460", true, "", "yes"},
		{"203.0.113.10:8460", true, "", "yes"},
		{"https://gw.example.com:8460", true, "不带 http", ""},
		{"gateway:8460", true, "域名:端口", ""},
		{"gw.example.com", true, "域名:端口", ""},
	} {
		e.srv.Assist.GatewayAddr, e.srv.Assist.GatewayPublic = c.addr, c.public
		_, view := a.do("GET", "/api/v1/admin/assist", nil)
		if issue, _ := view["collectorIssue"].(string); view["collector"] != (c.issue == "") || !strings.Contains(issue, c.issue) || (issue == "") != (c.issue == "") {
			t.Errorf("%+v: %v %q", c, view["collector"], issue)
		}
		out, msg := e.tool(key, "create_install_command", args)
		if c.issue != "" {
			if !strings.Contains(msg, c.issue) {
				t.Errorf("%+v: %q", c, msg)
			}
			continue
		}
		if msg != "" {
			t.Fatalf("%+v: %s", c, msg)
		}
		code, got := e.enroll(out["command"].(string), "", "pack")
		if code != 200 || got["gateway"] != c.addr || got["allow_public"] != c.allow {
			t.Errorf("%+v: %d %v", c, code, got)
		}
	}
	// 没有打算接入旧固件时不提示。
	e.srv.Assist.GatewayAddr = ""
	if _, view := a.do("GET", "/api/v1/admin/assist", nil); view["collector"] != false || view["collectorIssue"] != "" {
		t.Errorf("%v", view)
	}
}

func TestInstallCollectorUpdatesGatewayRegistry(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"22"}, "install")
	if _, msg := e.tool(key, "create_install_command", obj{"kind": "collector", "group": "旧固件"}); !strings.Contains(msg, "需要指定架构") {
		t.Error(msg)
	}
	out, msg := e.tool(key, "create_install_command", obj{"kind": "collector", "group": "旧固件", "arch": "armv5te-soft", "mount": "/data"})
	if msg != "" {
		t.Fatal(msg)
	}
	code, got := e.enroll(out["command"].(string), "", "pack")
	if code != 200 || got["gateway"] != "192.168.1.10:8460" || got["mount"] != "/data" || got["name"] != "未命名设备" {
		t.Fatalf("%d %v", code, got)
	}
	if out, _ := e.tool(key, "cancel_install", obj{"installId": out["installId"]}); out["canceled"] != true {
		t.Errorf("%v", out)
	}
	if code, _ := e.enroll(out["command"].(string), "", "pack"); code != 410 {
		t.Errorf("作废后: %d", code)
	}
}

func TestDuplicateNameDoesNotInterruptInstall(t *testing.T) {
	e, a := setupAssist(t)
	_, body := a.do("POST", "/api/v1/admin/assist/installs", obj{"kind": "agent", "groupId": "24", "name": "云主机 01"})
	code, got := e.enroll(body["command"].(string), "h", "m")
	if code != 200 || !strings.HasPrefix(got["name"], "云主机 01 ") {
		t.Errorf("%d %v", code, got)
	}
}

func TestOrganizeStaysInsideKeyGroups(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"24"}, "organize", "install")
	out, msg := e.tool(key, "update_devices", obj{"devices": []obj{
		{"deviceId": "vps-01", "name": "东京入口"}, {"deviceId": "old-01", "name": "不该改到"}, {"deviceId": "vps-01", "group": "旧固件"}, {"deviceId": "gw-01", "name": "网关"}}})
	if msg != "" || out["changed"] != 1.0 || out["failed"] != 3.0 {
		t.Fatalf("%v %s", out, msg)
	}
	if e.zbx.hosts[1].name != "东京入口" || e.zbx.hosts[0].name != "旧机 01" || e.zbx.hosts[3].name != "网关 A" {
		t.Error("修改范围不正确")
	}
	if out, msg := e.tool(key, "list_pending_devices", obj{}); msg != "" || len(out["pending"].([]any)) != 1 {
		t.Errorf("%v %s", out, msg)
	}
	if _, msg := e.tool(key, "approve_device", obj{"deviceId": "new-01", "name": "新主机", "group": "VPS"}); msg != "" {
		t.Error(msg)
	}
	if h := e.zbx.hosts[2]; h.status != "0" || h.name != "新主机" {
		t.Errorf("%+v", h)
	}
	for _, tag := range e.zbx.hosts[2].tags {
		if tag["tag"] == "verified" {
			t.Error("AI 审核不能标记实机核验")
		}
	}
}

func TestKeyRevocationIsImmediateAndOutageIsReadOnly(t *testing.T) {
	e, a := setupAssist(t)
	key := newKey(t, a, []string{"24"}, "read", "organize")
	if _, msg := e.tool(key, "list_groups", obj{}); msg != "" {
		t.Fatal(msg)
	}
	e.zbx.down = true
	if _, msg := e.tool(key, "list_groups", obj{}); msg != "" {
		t.Errorf("上游故障时应沿用上次核验结果: %s", msg)
	}
	if _, msg := e.tool(key, "update_devices", obj{"devices": []obj{{"deviceId": "vps-01", "name": "x"}}}); !strings.Contains(msg, "暂时不可用") {
		t.Errorf("未核验时不能修改: %q", msg)
	}
	e.zbx.down = false
	_, body := a.do("GET", "/api/v1/admin/assist", nil)
	id := body["keys"].([]any)[0].(obj)["id"].(string)
	if raw := fmt.Sprint(body); strings.Contains(raw, "lmk_") {
		t.Error("列表中出现密钥")
	}
	if code, _ := a.do("POST", "/api/v1/admin/assist/keys/"+id+"/revoke", obj{}); code != 200 {
		t.Fatal(code)
	}
	if code, _ := e.rpc(key, "ping", nil); code != 401 {
		t.Errorf("撤销后: %d", code)
	}
}

func TestAssistDisabledByDefault(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	if code, body := a.do("GET", "/api/v1/admin/assist", nil); code != 200 || body["enabled"] != false {
		t.Errorf("%d %v", code, body)
	}
	if code, _ := e.rpc("lmk_x", "ping", nil); code != 404 {
		t.Errorf("未启用时: %d", code)
	}
}

// 撤销时网关停用设备的密钥，重新审核接入后设备不需要改动就能继续上报。
func TestReapprovedCollectorIsAcceptedByGatewayAgain(t *testing.T) {
	e, a := setupAssist(t)
	path := filepath.Join(t.TempDir(), "registry.json")
	registry, err := assist.OpenRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.Assist.Registry = registry
	if err := registry.Put("old-01", "the-key"); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		raw, _ := os.ReadFile(path)
		return strings.Join(strings.Fields(string(raw)), "")
	}
	if code, body := a.do("POST", "/api/v1/admin/devices/old-01/revoke", obj{"reason": "退役"}); code != 200 || !strings.Contains(state(), `"key":"the-key","enabled":false`) {
		t.Fatalf("撤销: %d %v %s", code, body, state())
	}
	if code, body := a.do("POST", "/api/v1/admin/devices/old-01/approve", obj{"name": "旧机 01", "groupId": "22", "gateway": "", "verified": false}); code != 200 || !strings.Contains(state(), `"key":"the-key","enabled":true`) {
		t.Errorf("重新接入: %d %v %s", code, body, state())
	}
}
