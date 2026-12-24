package operations

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/jumpserver/jmstest"
	"github.com/KingStoning/tjvf/adapter/internal/node"
)

// desk 是接好模拟堡垒机的环境。
type desk struct {
	*env
	jms    *jmstest.Server
	grants []obj
}

func grant(id, user string, more obj) obj {
	g := obj{"id": id, "user": user, "actions": []string{"terminal"}, "nodes": []string{"old-01"}, "groups": []string{}, "expiresAt": "2027-01-01T00:00:00Z"}
	for k, v := range more {
		g[k] = v
	}
	return g
}

func setupTerminal(t *testing.T) *desk {
	d := &desk{env: setup(t)}
	d.jms = jmstest.New(func() time.Time { return d.now })
	t.Cleanup(d.jms.Close)
	d.write(filepath.Join(d.config, "ca.pem"), string(d.jms.CA()))
	d.write(filepath.Join(d.secrets, bastionSecret), jmstest.Credential)
	d.allow(grant("OPS-1", "panel-admin", nil))
	return d
}

func (d *desk) write(path, content string) {
	d.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		d.Fatal(err)
	}
}

// allow 写入授权。终端功能保持开启。
func (d *desk) allow(grants ...obj) {
	d.configure(obj{"terminal": obj{"enabled": true, "bastion": "https://bastion.example.com", "api": d.jms.URL, "ca": "ca.pem"}, "grants": grants})
}

// bind 绑定资产并核验身份。
func (d *desk) bind() {
	d.Helper()
	if code, body := d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "dropbear", "assetId": jmstest.AssetA}); code != 200 {
		d.Fatalf("绑定: %d %v", code, body)
	}
	if code, body := d.call("admin", "POST", "/devices/old-01/terminal/verify", obj{"bootId": "01234567-89ab-cdef-0123-456789abcdef\n"}); code != 200 {
		d.Fatalf("核验: %d %v", code, body)
	}
}

func (d *desk) open() (int, obj) {
	return d.call("admin", "POST", "/devices/old-01/sessions", obj{"ticket": "OPS-2026-1"})
}

func (d *desk) detail() obj {
	d.Helper()
	code, body := d.call("admin", "GET", "/devices/old-01", nil)
	if code != 200 {
		d.Fatalf("%d %v", code, body)
	}
	return body
}

func (d *desk) state() string { return d.detail()["device"].(obj)["terminal"].(obj)["state"].(string) }

func (d *desk) session() obj {
	d.Helper()
	list := d.detail()["sessions"].([]any)
	if len(list) == 0 {
		d.Fatal("没有会话")
	}
	return list[0].(obj)
}

func (d *desk) after(t time.Duration) {
	d.now = d.now.Add(t)
	for _, h := range d.hosts { // 设备继续按时上报
		for m, it := range h.Items {
			it.LastClock = d.now.Unix() - 10
			h.Items[m] = it
		}
	}
	d.srv.reconcileSessions(d.Context(), true)
}

func message(body obj) string {
	e, _ := body["error"].(obj)
	s, _ := e["message"].(string)
	return s
}

// 旧采集器没有升级，也没有重新注册，绑定并核验后即可打开终端。
func TestOldDeviceOpensTerminalWithoutReinstall(t *testing.T) {
	d := setupTerminal(t)
	if s := d.state(); s != "unknown" {
		t.Error(s)
	}
	d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh"})
	if s := d.state(); s != "unbound" {
		t.Error(s)
	}
	if code, body := d.call("admin", "GET", "/assets?q=demo", nil); code != 200 || len(body["items"].([]any)) != 2 || strings.Contains(fmt.Sprint(body), "device-a") {
		t.Errorf("%d %v", code, body)
	}
	d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh", "assetId": jmstest.AssetA})
	if s := d.state(); s != "unverified" {
		t.Error(s)
	}
	d.bind()
	body := d.detail()
	for _, c := range body["checks"].([]any) {
		if c.(obj)["ok"] != true {
			t.Errorf("%v", c)
		}
	}
	if dev := body["device"].(obj); dev["terminal"].(obj)["state"] != "ready" || dev["probe"].(obj)["version"] != nil {
		t.Errorf("%v", dev)
	}
	code, out := d.open()
	if code != 201 || out["url"] != "https://bastion.example.com/luna/connect?login_to="+jmstest.AssetA {
		t.Fatalf("%d %v", code, out)
	}
	log := d.audits()
	for _, want := range []string{"terminal.register|panel-admin|old-01||success|dropbear 资产 " + jmstest.AssetA, "terminal.verify|panel-admin|old-01||success|boot_id",
		"terminal.open|panel-admin|old-01|OPS-2026-1|success|授权 OPS-1"} {
		if !strings.Contains(log, want) {
			t.Errorf("审计缺少 %q\n%s", want, log)
		}
	}
	// 凭据不出现在应答、审计与状态文件中。
	files, _ := filepath.Glob(filepath.Join(d.state0(), "*.json"))
	text := fmt.Sprint(out, d.detail(), d.items("admin")) + log
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		text += string(raw)
	}
	if strings.Contains(text, "demo-secret") || strings.Contains(text, "device-a") || len(files) != 2 {
		t.Errorf("泄漏凭据或资产地址，文件 %d 个", len(files))
	}
}

func (d *desk) state0() string { return d.env.state }

func TestVerificationNeedsTheSameMachine(t *testing.T) {
	d := setupTerminal(t)
	verify := func(body obj) (int, string) {
		code, out := d.call("admin", "POST", "/devices/old-01/terminal/verify", body)
		return code, message(out)
	}
	if code, m := verify(obj{"bootId": bootOld}); code != 409 || !strings.Contains(m, "还没有绑定") {
		t.Errorf("%d %s", code, m)
	}
	d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh", "assetId": jmstest.AssetA})
	for name, c := range map[string]struct {
		body obj
		code int
		want string
	}{
		"另一台机器": {obj{"bootId": strings.Repeat("f", 32)}, 409, "不一致"}, "格式错误": {obj{"bootId": "abc"}, 409, "32 位"},
		"什么都不填": {obj{}, 400, "请填写"}, "依据太短": {obj{"note": "ok"}, 400, "请填写"}, "两项都填": {obj{"bootId": bootOld, "note": "核对序列号"}, 400, "请填写"},
	} {
		if code, m := verify(c.body); code != c.code || !strings.Contains(m, c.want) || d.state() != "unverified" {
			t.Errorf("%s: %d %s", name, code, m)
		}
	}
	// 同一宿主机上的容器报告相同的开机标识，不能据此区分。
	d.hosts[1].Items[node.BootID] = d.hosts[0].Items[node.BootID]
	if code, m := verify(obj{"bootId": bootOld}); code != 409 || !strings.Contains(m, "多台设备") {
		t.Errorf("%d %s", code, m)
	}
	// 设备失联后，旧的开机标识不能作为依据。
	delete(d.hosts[1].Items, node.BootID)
	d.hosts[0].Items[node.Heartbeat] = node.Item{LastClock: d.now.Unix() - 600, LastValue: "1", Supported: true}
	if code, m := verify(obj{"bootId": bootOld}); code != 409 || !strings.Contains(m, "没有上报") {
		t.Errorf("%d %s", code, m)
	}
	if code, m := verify(obj{"note": "机房现场核对序列号"}); code != 200 || d.state() != "ready" {
		t.Errorf("%d %s", code, m)
	}
	if log := d.audits(); !strings.Contains(log, "terminal.verify|panel-admin|old-01||failed|boot_id") || !strings.Contains(log, "success|manual 机房现场核对序列号") {
		t.Error(log)
	}
	// 同一资产不能绑定两台设备。
	if code, body := d.call("admin", "POST", "/devices/old-02/terminal", obj{"service": "ssh", "assetId": jmstest.AssetA}); code != 409 || !strings.Contains(message(body), "已绑定到其他设备") {
		t.Errorf("%d %v", code, body)
	}
	// 设备撤销后不再占用资产；它重新接入时须重新绑定。监控中断时不能断定设备已撤销。
	revoked := d.hosts[0]
	d.hosts = d.hosts[1:]
	d.env.status.APIDown = true
	if code, body := d.call("admin", "POST", "/devices/old-02/terminal", obj{"service": "ssh", "assetId": jmstest.AssetA}); code == 200 {
		t.Errorf("监控中断时让出了资产: %v", body)
	}
	d.env.status.APIDown = false
	if code, body := d.call("admin", "POST", "/devices/old-02/terminal", obj{"service": "ssh", "assetId": jmstest.AssetA}); code != 200 {
		t.Errorf("%d %v", code, body)
	}
	d.hosts = append(d.hosts, revoked)
	if s := d.state(); s != "unbound" {
		t.Errorf("重新接入的设备沿用了旧绑定: %s", s)
	}
	for _, body := range []obj{{"service": "telnet"}, {"service": "none", "assetId": jmstest.AssetA}, {"service": "ssh", "assetId": "../x"}} {
		if code, _ := d.call("admin", "POST", "/devices/old-01/terminal", body); code != 400 {
			t.Errorf("%v: %d", body, code)
		}
	}
	if code, body := d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh", "assetId": "00000000-0000-0000-0000-000000000001"}); code != 409 {
		t.Errorf("不存在的资产: %d %v", code, body)
	}
}

// 每一项条件单独缺失时都拒绝，并指出缺少的是哪一项。
func TestTerminalIsRefusedWhenAnyConditionFails(t *testing.T) {
	perm := jmstest.UserID + "/" + jmstest.AssetA
	for _, c := range []struct {
		name, failing string
		code          int
		change        func(d *desk)
	}{
		{"没有配置", CheckFeature, 403, func(d *desk) { d.configure(obj{"grants": []obj{grant("OPS-1", "panel-admin", nil)}}) }},
		{"功能关闭", CheckFeature, 403, func(d *desk) {
			d.configure(obj{"terminal": obj{"enabled": false, "bastion": "https://bastion.example.com", "api": d.jms.URL, "ca": "ca.pem"}, "grants": []obj{grant("OPS-1", "panel-admin", nil)}})
			if code, _ := d.call("admin", "GET", "/assets?q=demo", nil); code != 503 {
				d.Errorf("功能关闭时仍可查询资产: %d", code)
			}
			if code, _ := d.call("admin", "POST", "/devices/old-02/terminal", obj{"service": "ssh", "assetId": jmstest.AssetB}); code != 503 {
				d.Errorf("功能关闭时仍可绑定资产: %d", code)
			}
		}},
		{"配置有误", CheckFeature, 403, func(d *desk) { d.configure("{") }},
		{"堡垒机停止", CheckBastion, 503, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Down = true }) }},
		{"凭据无效", CheckBastion, 503, func(d *desk) { d.write(filepath.Join(d.secrets, bastionSecret), "x:y") }},
		{"缺少凭据", CheckBastion, 503, func(d *desk) { _ = os.Remove(filepath.Join(d.secrets, bastionSecret)) }},
		{"解除绑定", CheckBound, 403, func(d *desk) { d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh"}) }},
		{"换绑资产", CheckVerified, 403, func(d *desk) {
			d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh", "assetId": jmstest.AssetB})
		}},
		{"资产改了地址", CheckVerified, 403, func(d *desk) {
			d.jms.Change(func(s *jmstest.Server) { s.Assets[jmstest.AssetA]["address"] = "other-machine" })
		}},
		{"资产停用", CheckVerified, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Assets[jmstest.AssetA]["is_active"] = false }) }},
		{"资产删除", CheckVerified, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { delete(s.Assets, jmstest.AssetA) }) }},
		{"没有授权", CheckGrant, 403, func(d *desk) { d.allow() }},
		{"授权给别人", CheckGrant, 403, func(d *desk) { d.allow(grant("OPS-1", "someone", nil)) }},
		{"授权别的设备", CheckGrant, 403, func(d *desk) { d.allow(grant("OPS-1", "panel-admin", obj{"nodes": []string{"old-02"}})) }},
		{"只授权升级", CheckGrant, 403, func(d *desk) { d.allow(grant("OPS-1", "panel-admin", obj{"actions": []string{"request", "approve"}})) }},
		{"授权到期", CheckGrant, 403, func(d *desk) { d.allow(grant("OPS-1", "panel-admin", obj{"expiresAt": "2026-12-25T07:59:59Z"})) }},
		{"堡垒机没有该用户", CheckUser, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Users = nil }) }},
		{"堡垒机用户未激活", CheckUser, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Users[0]["is_active"] = false }) }},
		{"堡垒机用户被锁定", CheckUser, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Users[0]["login_blocked"] = true }) }},
		{"堡垒机用户停用", CheckUser, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Users[0]["is_valid"] = false }) }},
		{"没有启用 MFA", CheckMFA, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { s.Users[0]["mfa_enabled"] = false }) }},
		{"堡垒机没有授权", CheckPermission, 403, func(d *desk) { d.jms.Change(func(s *jmstest.Server) { delete(s.Perms, perm) }) }},
		{"直接使用 root", CheckAccount, 403, func(d *desk) {
			d.jms.Change(func(s *jmstest.Server) { s.Perms[perm] = []map[string]any{jmstest.Ops, jmstest.Root} })
		}},
		{"没有标为特权的 root", CheckAccount, 403, func(d *desk) {
			d.jms.Change(func(s *jmstest.Server) { s.Perms[perm] = []map[string]any{jmstest.PlainRoot} })
		}},
		{"其他特权账号", CheckAccount, 403, func(d *desk) {
			d.jms.Change(func(s *jmstest.Server) { s.Perms[perm] = []map[string]any{jmstest.Wheel} })
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := setupTerminal(t)
			d.bind()
			c.change(d)
			d.now = d.now.Add(healthFor) // 健康状况重新检查
			failing := ""
			for _, x := range d.detail()["checks"].([]any) {
				if x.(obj)["ok"] == false && failing == "" {
					failing = x.(obj)["code"].(string)
				}
			}
			code, body := d.open()
			if failing != c.failing || code != c.code || body["url"] != nil {
				t.Errorf("%s: 缺少 %q，%d %v", c.name, failing, code, body)
			}
			if !strings.Contains(d.audits(), "terminal.open|panel-admin|old-01|OPS-2026-1|denied|"+c.failing) {
				t.Errorf("没有记录拒绝\n%s", d.audits())
			}
			if len(d.srv.Store.Sessions()) != 0 {
				t.Error("拒绝后留下会话记录")
			}
			// 监控不受影响。
			if items := d.items("admin"); len(items) != 6 {
				t.Errorf("%v", items)
			}
		})
	}
}

func TestRootNeedsExplicitApproval(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.jms.Change(func(s *jmstest.Server) {
		s.Perms[jmstest.UserID+"/"+jmstest.AssetA] = []map[string]any{jmstest.Root}
	})
	d.allow(grant("OPS-1", "panel-admin", obj{"root": true}))
	if code, body := d.open(); code != 201 {
		t.Errorf("%d %v", code, body)
	}
}

func TestOnlyAuthorizedPeopleReachTerminal(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.users["Bearer all"] = &authz.Principal{UserID: "key-a", Username: "panel-admin", Role: authz.Viewer, Groups: []node.Group{oldGroup}, Nodes: map[string]bool{"old-01": true},
		KeyID: "a", Scopes: []string{"read", "install", "organize", "diagnose", "upgrade", "audit"}}
	id := ""
	if _, out := d.open(); out["sessionId"] != nil {
		id = out["sessionId"].(string)
	}
	for _, path := range []string{"POST /devices/old-01/terminal", "POST /devices/old-01/terminal/verify", "POST /devices/old-01/sessions", "POST /sessions/" + id + "/end", "GET /assets"} {
		method, target, _ := strings.Cut(path, " ")
		// 只读用户和任何 AI 密钥都不能登记、打开或接管终端。
		for _, who := range []string{"viewer", "Bearer all"} {
			if code, _ := d.call(who, method, target, obj{"service": "ssh"}); code != 404 {
				t.Errorf("%s %s: %d", who, path, code)
			}
		}
		if method == "POST" {
			if code, _ := d.call("admin", method, target, obj{}, func(r *http.Request) { r.Header.Del("X-CSRF-Token") }); code != 403 {
				t.Errorf("缺少防跨站令牌 %s: %d", path, code)
			}
		}
	}
	// AI 能看到设备有没有终端，看不到会话与人员授权的细节。
	_, body := d.call("Bearer all", "GET", "/devices/old-01", nil)
	if body["device"].(obj)["terminal"].(obj)["state"] != "ready" || body["sessions"] != nil || body["checks"] != nil {
		t.Errorf("%v", body)
	}
	if code, _ := d.call("admin", "POST", "/devices/none/sessions", obj{}); code != 404 || !strings.Contains(d.audits(), "terminal.open|panel-admin|none||denied|not_visible") {
		t.Errorf("%d", code)
	}
	if code, _ := d.call("admin", "POST", "/devices/old-01/sessions", obj{"ticket": "a b\n"}); code != 400 {
		t.Errorf("%d", code)
	}
}

func TestAuditFailureBlocksTerminal(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	if err := d.srv.Audit.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(d.env.state, "audit")); err != nil {
		t.Fatal(err)
	}
	code, body := d.open()
	if code != 503 || body["url"] != nil || !strings.Contains(message(body), "审计服务异常") || len(d.srv.Store.Sessions()) != 0 {
		t.Errorf("%d %v", code, body)
	}
	if code, body := d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "none"}); code != 503 || d.state() != "ready" {
		t.Errorf("%d %v", code, body)
	}
}

// 会话状态以堡垒机为准：面板给出地址不等于已经连接。
func TestSessionLifecycle(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.open()
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "requested" || x["connectedAt"] != nil {
		t.Errorf("%v", x)
	}
	one := d.jms.Connect(jmstest.AssetA)
	d.after(5 * time.Second)
	two := d.jms.Connect(jmstest.AssetA) // 第二个标签页
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "connected" || x["count"] != 2.0 || d.items("admin")["old-01"]["terminal"].(obj)["active"] != 1.0 {
		t.Errorf("%v", x)
	}
	d.jms.Disconnect(one)
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "connected" {
		t.Errorf("还有一个窗口没有关闭: %v", x)
	}
	d.jms.Disconnect(two)
	closed := d.now.UTC().Format(time.RFC3339)
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "ended" || x["reason"] != "closed" || x["endedAt"] != closed {
		t.Errorf("%v", x)
	}
	// 同一地址再次连接时恢复跟踪。
	three := d.jms.Connect(jmstest.AssetA)
	d.after(time.Minute)
	if x := d.session(); x["state"] != "connected" || x["reason"] != "" || x["endedAt"] != nil {
		t.Errorf("%v", x)
	}
	d.jms.Disconnect(three)
	d.after(time.Second)

	d.open()
	d.after(connectWindow)
	if x := d.session(); x["state"] != "ended" || x["reason"] != "never_connected" {
		t.Errorf("%v", x)
	}
	log := d.audits()
	if strings.Count(log, "terminal.connect|panel-admin|old-01|OPS-2026-1|success|授权 OPS-1，堡垒机会话 ") != 3 || strings.Count(log, "|success|closed") != 2 || !strings.Contains(log, "|success|never_connected") {
		t.Error(log)
	}
	if len(d.jms.Killed) != 0 {
		t.Errorf("不应终止正常的会话: %v", d.jms.Killed)
	}
}

// 更新服务卡住不应答时，撤权后仍能及时终止终端会话。
func TestHangingUpdaterDoesNotDelayRevocation(t *testing.T) {
	defer func(v time.Duration) { tickEvery = v }(tickEvery)
	tickEvery = 10 * time.Millisecond
	d := setupTerminal(t)
	d.bind()
	d.open()
	id := d.jms.Connect(jmstest.AssetA)
	hang := make(chan struct{})
	stuck := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer stuck.Close()
	defer close(hang)
	d.write(filepath.Join(d.config, "stuck.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: stuck.Certificate().Raw})))
	d.write(filepath.Join(d.secrets, updaterSecret), "x")
	d.configure(obj{"terminal": obj{"enabled": true, "bastion": "https://bastion.example.com", "api": d.jms.URL, "ca": "ca.pem"}, "updates": obj{"enabled": true, "api": stuck.URL, "ca": "stuck.pem"}})
	ctx, stop := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() { d.srv.Run(ctx); close(finished) }()
	var killed []string
	for started := time.Now(); len(killed) == 0 && time.Since(started) < 3*time.Second; time.Sleep(10 * time.Millisecond) {
		d.jms.Change(func(s *jmstest.Server) { killed = slices.Clone(s.Killed) })
	}
	if len(killed) == 0 || killed[0] != id {
		t.Errorf("没有及时终止: %v", killed)
	}
	stop()
	<-finished
}

// 用户直接在堡垒机中打开的会话不归面板管理，撤权时也不终止。
func TestSessionsOpenedInBastionAreLeftAlone(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.jms.Change(func(s *jmstest.Server) { s.AllDates = true })
	d.jms.Connect(jmstest.AssetA)
	d.now = d.now.Add(10 * time.Minute)
	d.open()
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "requested" || x["count"] != 0.0 {
		t.Errorf("%v", x)
	}
	d.allow()
	d.after(5 * time.Second)
	if len(d.jms.Killed) != 0 {
		t.Errorf("终止了不是从面板打开的会话: %v", d.jms.Killed)
	}
}

func TestTwoRequestsAreTrackedSeparately(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.open()
	d.now = d.now.Add(10 * time.Second)
	first := d.jms.Connect(jmstest.AssetA)
	d.now = d.now.Add(20 * time.Second)
	d.open()
	d.now = d.now.Add(10 * time.Second)
	second := d.jms.Connect(jmstest.AssetA)
	d.after(time.Second)
	list := d.srv.Store.Sessions()
	if len(list) != 2 || fmt.Sprint(list[0].Remote) != "["+second+"]" || fmt.Sprint(list[1].Remote) != "["+first+"]" {
		t.Errorf("%+v", list)
	}
}

// 撤销授权后，已经建立的会话在下一次核对时终止。
func TestRevocationTerminatesLiveSessions(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		change       func(d *desk)
	}{
		{"撤销授权", "grant_revoked", func(d *desk) { d.allow() }},
		{"授权到期", "grant_expired", func(d *desk) { d.allow(grant("OPS-1", "panel-admin", obj{"expiresAt": "2026-12-25T08:00:07Z"})) }},
		{"关闭功能", "feature_off", func(d *desk) {
			d.configure(obj{"terminal": obj{"enabled": false, "bastion": "https://bastion.example.com", "api": d.jms.URL, "ca": "ca.pem"}, "grants": []obj{grant("OPS-1", "panel-admin", nil)}})
		}},
		{"撤销设备", "device_revoked", func(d *desk) { d.hosts = d.hosts[1:] }},
		{"解除绑定", "binding_changed", func(d *desk) { d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh"}) }},
		{"改绑并立即核验", "binding_changed", func(d *desk) {
			d.call("admin", "POST", "/devices/old-01/terminal", obj{"service": "ssh", "assetId": jmstest.AssetB})
			d.call("admin", "POST", "/devices/old-01/terminal/verify", obj{"note": "机房现场核对序列号"})
			if d.state() != "ready" {
				t.Fatal("没有完成改绑")
			}
		}},
		{"资产指向别的机器", "binding_changed", func(d *desk) {
			d.jms.Change(func(s *jmstest.Server) { s.Assets[jmstest.AssetA]["address"] = "other-machine" })
			d.srv.refreshAssets(t.Context())
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := setupTerminal(t)
			d.bind()
			d.open()
			id := d.jms.Connect(jmstest.AssetA)
			d.after(5 * time.Second)
			c.change(d)
			d.after(5 * time.Second)
			if len(d.jms.Killed) != 1 || d.jms.Killed[0] != id {
				t.Fatalf("没有终止: %v", d.jms.Killed)
			}
			d.after(5 * time.Second)
			x := d.srv.Store.Sessions()[0]
			if x.State != SessionEnded || x.Reason != c.reason {
				t.Errorf("%+v", x)
			}
			if log := d.audits(); !strings.Contains(log, "terminal.terminate|系统|old-01|OPS-2026-1|requested|"+x.Reason) || !strings.Contains(log, "terminal.end|系统|old-01|OPS-2026-1|success|"+x.Reason) {
				t.Error(log)
			}
		})
	}
}

// 地址给出之后、连接之前撤销授权：随后出现的会话须立即终止。
func TestConnectionAfterRevocationIsTerminated(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.open()
	d.allow()
	d.after(5 * time.Second)
	id := d.jms.Connect(jmstest.AssetA)
	d.after(5 * time.Second)
	if len(d.jms.Killed) != 1 || d.jms.Killed[0] != id {
		t.Errorf("%v", d.jms.Killed)
	}
	// 会话结束后从同一地址再次连接，同样终止。
	d.after(5 * time.Second)
	d.jms.Connect(jmstest.AssetA)
	d.after(time.Minute)
	if len(d.jms.Killed) != 2 {
		t.Errorf("%v", d.jms.Killed)
	}
}

// 误改配置、监控中心故障时不能断定授权已撤销，不中断正在进行的维护。
func TestUncertainStateDoesNotKillSessions(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.open()
	d.jms.Connect(jmstest.AssetA)
	d.after(5 * time.Second)
	good, _ := os.ReadFile(filepath.Join(d.config, configName))
	d.configure("{")
	d.after(5 * time.Second)
	d.write(filepath.Join(d.config, configName), string(good))
	d.down = true
	d.after(5 * time.Second)
	d.down, d.status.APIDown = false, true
	d.hosts = d.hosts[1:]
	d.after(5 * time.Second)
	if len(d.jms.Killed) != 0 {
		t.Fatalf("误终止: %v", d.jms.Killed)
	}
	d.status.APIDown = false
	d.after(5 * time.Second)
	if len(d.jms.Killed) != 1 {
		t.Errorf("恢复后应终止已撤销设备的会话: %v", d.jms.Killed)
	}
}

func TestBastionOutageLeavesSessionUnconfirmed(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.open()
	d.jms.Connect(jmstest.AssetA)
	d.after(5 * time.Second)
	d.jms.Change(func(s *jmstest.Server) { s.Down = true })
	d.after(healthFor)
	if x := d.session(); x["state"] != "connected" || x["unconfirmed"] != true {
		t.Errorf("%v", x)
	}
	if f := d.detail()["features"].(obj)["terminal"].(obj); f["status"] != "unavailable" || strings.Contains(f["message"].(string), "127.0.0.1") {
		t.Errorf("%v", f)
	}
	d.allow() // 故障期间撤权，恢复后补上终止
	d.jms.Change(func(s *jmstest.Server) { s.Down, s.Keep = false, true })
	d.after(5 * time.Second)
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "connected" || x["unconfirmed"] != false || len(d.jms.Killed) < 2 {
		t.Errorf("堡垒机没有断开时应继续重试，且不谎报已结束: %v %v", x, d.jms.Killed)
	}
	d.jms.Change(func(s *jmstest.Server) { s.Keep = false })
	d.after(5 * time.Second)
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "ended" || x["reason"] != "grant_revoked" {
		t.Errorf("%v", x)
	}
}

func TestEndFromPanel(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	_, out := d.open()
	id := out["sessionId"].(string)
	d.jms.Connect(jmstest.AssetA)
	d.after(5 * time.Second)
	if code, _ := d.call("approver", "POST", "/sessions/"+id+"/end", obj{}); code != 404 {
		t.Errorf("没有终端授权的管理员: %d", code)
	}
	if code, body := d.call("admin", "POST", "/sessions/"+id+"/end", obj{}); code != 200 || len(d.jms.Killed) != 1 {
		t.Fatalf("%d %v %v", code, body, d.jms.Killed)
	}
	d.after(5 * time.Second)
	if x := d.session(); x["state"] != "ended" || x["reason"] != "ended_in_panel" {
		t.Errorf("%v", x)
	}
	if code, _ := d.call("admin", "POST", "/sessions/"+id+"/end", obj{}); code != 409 {
		t.Errorf("重复结束: %d", code)
	}
	if code, _ := d.call("admin", "POST", "/sessions/none/end", obj{}); code != 404 {
		t.Errorf("%d", code)
	}
	if log := d.audits(); !strings.Contains(log, "terminal.end|panel-admin|old-01|OPS-2026-1|success|ended_in_panel") {
		t.Error(log)
	}
	// 重启服务后会话记录仍在。
	d.start()
	if len(d.srv.Store.Sessions()) != 1 {
		t.Error("重启后会话记录丢失")
	}
}

func TestPeriodicAssetCheckWithdrawsVerification(t *testing.T) {
	d := setupTerminal(t)
	d.bind()
	d.srv.refreshAssets(t.Context())
	if d.state() != "ready" {
		t.Error("没有变化时不应撤销核验")
	}
	d.jms.Change(func(s *jmstest.Server) { s.Assets[jmstest.AssetA]["address"] = "other-machine" })
	d.srv.refreshAssets(t.Context())
	d.srv.refreshAssets(t.Context())
	asset := d.items("admin")["old-01"]["terminal"].(obj)["asset"].(obj)
	if d.state() != "unverified" || asset["issue"] != "asset_changed" || strings.Count(d.audits(), "terminal.invalidate|系统|old-01||success|asset_changed") != 1 {
		t.Errorf("%v\n%s", asset, d.audits())
	}
}
