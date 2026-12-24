package operations

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/updater"
	"github.com/KingStoning/tjvf/adapter/internal/updater/updatertest"
)

const (
	collectorRelease = "collector-1.2.0-armv5te-soft"
	agentRelease     = "agent-7.0.34"
)

var (
	sumA, sumB = strings.Repeat("a", 64), strings.Repeat("b", 64)
	legacy     = updater.Profile{CPU: "ARMv5TE", Bits: 32, Endian: "little", FloatABI: "soft", Kernel: "2.6.39", BusyBox: "1.18.5", Firmware: "DEMO-1.0"}
	ubuntu     = updater.Profile{CPU: "x86_64", Bits: 64, Endian: "little", OS: "ubuntu 24.04"}
)

// depot 是接好模拟更新平台的环境。
type depot struct {
	*env
	p     *updatertest.Platform
	extra obj // 附加到 updates 配置
	diag  []string
}

func setupUpgrade(t *testing.T) *depot {
	d := &depot{env: setup(t)}
	d.p = updatertest.New(func() time.Time { return d.now })
	s := httptest.NewTLSServer(d.p)
	t.Cleanup(s.Close)
	write := func(path, content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(d.config, "updater-ca.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
	write(filepath.Join(d.secrets, updaterSecret), updatertest.Token+"\n")
	d.extra = obj{"enabled": true, "api": s.URL, "ca": "updater-ca.pem"}
	d.p.Releases[collectorRelease] = &updater.Release{ID: collectorRelease, Component: updater.Collector, Version: "1.2.0", SHA256: sumA, Signature: "valid", RequiredBytes: 1 << 20}
	d.p.Releases[agentRelease] = &updater.Release{ID: agentRelease, Component: updater.Agent, Version: "7.0.34", SHA256: sumB, Signature: "valid"}
	d.approve(collectorOf(legacy), agentOf(ubuntu))
	d.manage("old-01", updater.Collector, "1.1.0", legacy)
	d.manage("vps-01", updater.Agent, "7.0.33", ubuntu)
	d.reconfigure()
	d.users["Bearer upgrade"] = &authz.Principal{UserID: "key-u", Username: "AI:升级助手", Role: authz.Viewer, Groups: []node.Group{oldGroup}, Nodes: map[string]bool{"old-01": true, "old-02": true},
		KeyID: "u", Scopes: []string{"read", "upgrade"}}
	d.users["Bearer diagnose"] = &authz.Principal{UserID: "key-d", Username: "AI:诊断", Role: authz.Viewer, Groups: []node.Group{vpsGroup}, Nodes: map[string]bool{"vps-01": true},
		KeyID: "d", Scopes: []string{"read", "diagnose"}}
	return d
}

func collectorOf(p updater.Profile) Release {
	return Release{ID: collectorRelease, Component: updater.Collector, Version: "1.2.0", SHA256: sumA, Verified: []Evidence{{LevelDevice, "验收记录 A-01", p}}}
}

func agentOf(p updater.Profile) Release {
	return Release{ID: agentRelease, Component: updater.Agent, Version: "7.0.34", SHA256: sumB, Verified: []Evidence{{LevelContainer, "容器测试 E-ubuntu-24.04", p}}}
}

func (d *depot) approve(list ...Release) {
	d.Helper()
	raw, _ := json.Marshal(obj{"releases": list})
	if err := os.WriteFile(filepath.Join(d.config, releasesName), raw, 0o600); err != nil {
		d.Fatal(err)
	}
}

func (d *depot) reconfigure() {
	give := func(id, user string, action ...string) obj {
		return obj{"id": id, "user": user, "actions": action, "groups": []string{"旧固件", "VPS"}, "expiresAt": "2027-01-01T00:00:00Z"}
	}
	d.configure(obj{"updates": d.extra, "diagnostics": d.diag, "grants": []obj{give("CHG-1", "panel-admin", "request"), give("CHG-2", "approver", "approve")}})
}

// manage 在更新平台登记一台受管设备。
func (d *depot) manage(id, component, version string, p updater.Profile) {
	free, back := int64(50<<20), true
	d.p.Change(func(x *updatertest.Platform) {
		x.Devices[id] = &updater.Device{NodeID: id, Component: component, Version: &version, Online: true, FreeBytes: &free, Power: "ok", Rollback: &back, Profile: p}
	})
}

// run 让时间前进，每 5 秒对账一次。设备按各自的周期继续上报，silent 中的设备除外。
func (d *depot) run(t time.Duration, silent ...string) {
	for end := d.now.Add(t); d.now.Before(end); {
		d.now = d.now.Add(tickEvery)
		if d.now.Unix()%60 == 0 {
			d.report(silent...)
		}
		d.srv.reconcileTasks(d.Context())
	}
}

func (d *depot) report(silent ...string) {
	for _, h := range d.hosts {
		if slices.Contains(silent, h.ID) {
			continue
		}
		for m, it := range h.Items {
			it.LastClock = d.now.Unix()
			h.Items[m] = it
		}
	}
}

func (d *depot) offline(id string) {
	for _, h := range d.hosts {
		if h.ID == id {
			for m, it := range h.Items {
				it.LastClock = d.now.Unix() - 3600
				h.Items[m] = it
			}
		}
	}
	d.p.Change(func(p *updatertest.Platform) {
		if x := p.Devices[id]; x != nil {
			x.Online = false
		}
	})
}

func (d *depot) preview(who, release string, more obj, ids ...string) (int, obj) {
	body := obj{"releaseId": release, "deviceIds": ids}
	for k, v := range more {
		body[k] = v
	}
	return d.call(who, "POST", "/preflight", body)
}

// request 先预检再提交，与页面和 MCP 的流程相同。
func (d *depot) request(who, release string, more obj, ids ...string) (int, obj) {
	d.Helper()
	code, seen := d.preview(who, release, more, ids...)
	if code != 200 {
		return code, seen
	}
	body := obj{"releaseId": release, "deviceIds": ids, "startsAt": seen["startsAt"], "endsAt": seen["endsAt"], "batchSize": seen["batchSize"], "digest": seen["digest"], "reason": "修复上报问题"}
	for k, v := range more {
		body[k] = v
	}
	return d.call(who, "POST", "/upgrades", body)
}

func (d *depot) must(code int, body obj) obj {
	d.Helper()
	if code != 200 && code != 201 {
		d.Fatalf("%d %v", code, body)
	}
	return body
}

func (d *depot) task(id string) obj {
	d.Helper()
	return d.must(d.call("admin", "GET", "/tasks/"+id, nil))
}

func (d *depot) allow(t obj, wave int) (int, obj) {
	return d.call("approver", "POST", "/tasks/"+t["id"].(string)+"/approve", obj{"digest": t["digest"], "wave": wave})
}

// one 返回任务中一台设备的结果。
func (d *depot) one(id, device string) obj {
	d.Helper()
	for _, x := range d.task(id)["items"].([]any) {
		if x.(obj)["device_id"] == device {
			return x.(obj)
		}
	}
	d.Fatalf("任务中没有 %s", device)
	return nil
}

func (d *depot) status(id, device string) string {
	x := d.one(id, device)
	return fmt.Sprintf("%v/%v", x["status"], x["error_code"])
}

func (d *depot) executed(id string) (n int) {
	d.p.Change(func(p *updatertest.Platform) { n = p.Executed[id] })
	return n
}

// 任务书中的例子：选择 10 台，报告必须覆盖全部 10 台，受理数不能当成成功数。
func TestTenDeviceExample(t *testing.T) {
	d := setupUpgrade(t)
	d.hosts = nil
	var ids []string
	nodes := map[string]bool{}
	for n := 1; n <= 10; n++ {
		id := fmt.Sprintf("demo-%02d", n)
		ids, nodes[id] = append(ids, id), true
		d.hosts = append(d.hosts, d.device(id, node.TypeCollector, oldGroup, nil))
		if n <= 8 {
			d.manage(id, updater.Collector, "1.1.0", legacy) // 09、10 没有受信更新组件
		}
	}
	d.users["admin"].Nodes, d.users["approver"].Nodes = nodes, nodes
	d.offline("demo-07")
	d.offline("demo-08")
	d.p.Behavior["demo-05"], d.p.Behavior["demo-06"] = updatertest.Fail, updatertest.UnknownVersion

	made := d.must(d.request("admin", collectorRelease, nil, ids...))
	id := made["id"].(string)
	if s := made["summary"].(obj); made["total"] != 10.0 || s["awaiting_approval"] != 6.0 || s["blocked"] != 2.0 || s["needs_migration"] != 2.0 || len(made["items"].([]any)) != 10 {
		t.Fatalf("%v", made["summary"])
	}
	// 第一批只有一台，通过后再放行第二批。
	d.must(d.allow(made, 1))
	d.run(5 * time.Minute)
	if s := d.status(id, "demo-01"); s != "succeeded/<nil>" || d.executed("demo-02") != 0 {
		t.Fatalf("第一批: %s，第二批已执行 %d", s, d.executed("demo-02"))
	}
	d.must(d.allow(made, 2))
	d.run(6 * time.Minute)
	got := d.task(id)
	want := obj{"succeeded": 4.0, "needs_migration": 2.0, "blocked": 2.0, "failed": 1.0, "verifying": 1.0}
	if fmt.Sprint(got["summary"]) != fmt.Sprint(want) || got["total"] != 10.0 || len(got["items"].([]any)) != 10 {
		t.Errorf("%v，应为 %v", got["summary"], want)
	}
	ok := d.one(id, "demo-02")
	if ok["previous_version"] != "1.1.0" || ok["target_version"] != "1.2.0" || ok["observed_version"] != "1.2.0" || ok["duration_ms"] == nil || ok["audit_id"] == nil ||
		ok["started_at"] == nil || ok["finished_at"] == nil || ok["stdout"] != nil || ok["exit_code"] != nil {
		t.Errorf("%v", ok)
	}
	if x := d.one(id, "demo-06"); x["observed_version"] != nil || x["error_code"] != "version_unknown" {
		t.Errorf("版本不明不能算成功: %v", x)
	}
	// 按状态筛选只影响明细，数量仍覆盖全部设备。
	part := d.must(d.call("admin", "GET", "/tasks/"+id+"?status=blocked&limit=1", nil))
	if part["total"] != 10.0 || part["matched"] != 2.0 || len(part["items"].([]any)) != 1 || part["nextOffset"] != 1.0 {
		t.Errorf("%v", part)
	}
	for _, dev := range []string{"demo-07", "demo-08", "demo-09", "demo-10"} {
		if d.executed(dev) != 0 {
			t.Errorf("%s 不应执行", dev)
		}
	}
}

// 逐项缺失或未知都会暂停，并给出原因。
func TestPreflightReasons(t *testing.T) {
	device := func(edit func(*updater.Device)) func(*depot) {
		return func(d *depot) { d.p.Change(func(p *updatertest.Platform) { edit(p.Devices["old-01"]) }) }
	}
	offered := func(edit func(*updater.Release)) func(*depot) {
		return func(d *depot) { d.p.Change(func(p *updatertest.Platform) { edit(p.Releases[collectorRelease]) }) }
	}
	item := func(m node.Metric, v string) func(*depot) {
		return func(d *depot) {
			it := d.hosts[0].Items[m]
			it.LastValue = v
			d.hosts[0].Items[m] = it
		}
	}
	other := func(edit func(*updater.Profile)) func(*depot) {
		return device(func(x *updater.Device) { edit(&x.Profile) })
	}
	for _, c := range []struct {
		name, want string
		change     func(*depot)
	}{
		{"全部满足", "awaiting_approval/<nil>", nil},
		{"没有受管", "needs_migration/no_updater", func(d *depot) { d.p.Change(func(p *updatertest.Platform) { delete(p.Devices, "old-01") }) }},
		{"监控显示离线", "blocked/offline", func(d *depot) { d.offline("old-01") }},
		{"平台联系不上", "blocked/updater_offline", device(func(x *updater.Device) { x.Online = false })},
		{"满盘", "blocked/disk_full", item(node.DiskPct, "95")},
		{"只读分区", "blocked/disk_readonly", item(node.DiskStateM, "1")},
		{"分区缺失", "blocked/disk_missing", item(node.DiskStateM, "2")},
		{"空间不足", "blocked/space_low", device(func(x *updater.Device) { n := int64(1000); x.FreeBytes = &n })},
		{"空间未知", "blocked/space_unknown", device(func(x *updater.Device) { x.FreeBytes = nil })},
		{"电量低", "blocked/power_low", device(func(x *updater.Device) { x.Power = "low" })},
		{"供电未知", "blocked/power_unknown", device(func(x *updater.Device) { x.Power = "unknown" })},
		{"供电没有填写", "blocked/power_unknown", device(func(x *updater.Device) { x.Power = "" })},
		{"没有恢复手段", "blocked/no_rollback", device(func(x *updater.Device) { no := false; x.Rollback = &no })},
		{"恢复手段未知", "blocked/rollback_unknown", device(func(x *updater.Device) { x.Rollback = nil })},
		{"版本未知", "blocked/version_unknown", device(func(x *updater.Device) { x.Version = nil })},
		{"已是目标版本", "blocked/already_current", device(func(x *updater.Device) { v := "1.2.0"; x.Version = &v })},
		{"登记为其他程序", "blocked/wrong_component", device(func(x *updater.Device) { x.Component = updater.Agent })},
		{"平台没有该版本", "blocked/release_missing", func(d *depot) { d.p.Change(func(p *updatertest.Platform) { delete(p.Releases, collectorRelease) }) }},
		{"摘要不一致", "blocked/digest_mismatch", offered(func(x *updater.Release) { x.SHA256 = sumB })},
		{"签名无效", "blocked/signature_invalid", offered(func(x *updater.Release) { x.Signature = "invalid" })},
		{"签名未核验", "blocked/signature_unknown", offered(func(x *updater.Release) { x.Signature = "" })},
		{"4.1.0 不能沿用 2.6.39 的结论", "blocked/not_verified_here", other(func(p *updater.Profile) { p.Kernel = "4.1.0" })},
		{"同为 ARM 但指令集不同", "blocked/not_verified_here", other(func(p *updater.Profile) { p.CPU = "ARMv7-A" })},
		{"浮点 ABI 不同", "blocked/not_verified_here", other(func(p *updater.Profile) { p.FloatABI = "hard" })},
		{"BusyBox 不同", "blocked/not_verified_here", other(func(p *updater.Profile) { p.BusyBox = "1.24.2" })},
		{"固件型号不同", "blocked/not_verified_here", other(func(p *updater.Profile) { p.Firmware = "DEMO-2.0" })},
		{"位宽不同", "blocked/not_verified_here", other(func(p *updater.Profile) { p.Bits = 64 })},
		{"端序不同", "blocked/not_verified_here", other(func(p *updater.Profile) { p.Endian = "big" })},
		{"固件型号未知", "blocked/profile_unknown", other(func(p *updater.Profile) { p.Firmware = "" })},
		{"厂商内核后缀", "awaiting_approval/<nil>", other(func(p *updater.Profile) { p.Kernel = "2.6.39-vendor" })},
	} {
		d := setupUpgrade(t)
		if c.change != nil {
			c.change(d)
		}
		body := d.must(d.preview("admin", collectorRelease, nil, "old-01"))
		x := body["items"].([]any)[0].(obj)
		if got := fmt.Sprintf("%v/%v", x["status"], x["error_code"]); got != c.want {
			t.Errorf("%s: %s，应为 %s", c.name, got, c.want)
		}
		if x["error_code"] != nil && (x["error_message"] == nil || len(x["reasons"].([]any)) == 0) {
			t.Errorf("%s: 没有说明原因", c.name)
		}
		if len(d.srv.Store.Tasks()) != 0 || len(d.p.Jobs) != 0 {
			t.Errorf("%s: 预检产生了任务", c.name)
		}
	}
}

func TestAgentEvidence(t *testing.T) {
	for name, c := range map[string]struct {
		want string
		edit func(*updater.Profile)
	}{
		"相同": {"awaiting_approval/<nil>", func(*updater.Profile) {}}, "系统不同": {"blocked/not_verified_here", func(p *updater.Profile) { p.OS = "debian 12" }},
		"架构不同": {"blocked/not_verified_here", func(p *updater.Profile) { p.CPU = "aarch64" }}, "系统未知": {"blocked/profile_unknown", func(p *updater.Profile) { p.OS = "" }},
	} {
		d := setupUpgrade(t)
		d.p.Change(func(p *updatertest.Platform) { c.edit(&p.Devices["vps-01"].Profile) })
		x := d.must(d.preview("admin", agentRelease, nil, "vps-01"))["items"].([]any)[0].(obj)
		if got := fmt.Sprintf("%v/%v", x["status"], x["error_code"]); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestDeviceListShowsUpgradeCondition(t *testing.T) {
	d := setupUpgrade(t)
	d.manage("vps-02", updater.Agent, "7.0.33", ubuntu) // 监控看到的是 Agent 2
	d.p.Change(func(p *updatertest.Platform) { p.Devices["vps-01"].Power = "low" })
	want := map[string]string{"old-01": "ready []", "old-02": "needs_migration [no_updater]", "vps-01": "blocked [power_low]", "vps-02": "blocked [component_mismatch]",
		"snmp-01": "not_applicable []", "ping-01": "not_applicable []"}
	check := func(who string, want map[string]string) {
		t.Helper()
		for id, x := range d.items(who) {
			u, codes := x["update"].(obj), []string{}
			for _, r := range u["reasons"].([]any) {
				codes = append(codes, r.(obj)["code"].(string))
			}
			if got := fmt.Sprint(u["state"], " ", codes); got != want[id] {
				t.Errorf("%s: %s，应为 %s", id, got, want[id])
			}
		}
	}
	check("admin", want)
	d.p.Change(func(p *updatertest.Platform) { p.Down = true })
	d.now = d.now.Add(fleetFor)
	d.report()
	unknown := "unknown [service_unavailable]"
	check("admin", map[string]string{"old-01": unknown, "old-02": unknown, "vps-01": unknown, "vps-02": unknown, "snmp-01": "not_applicable []", "ping-01": "not_applicable []"})
	if f := d.must(d.call("admin", "GET", "/devices", nil))["features"].(obj)["updates"].(obj); f["status"] != "unavailable" {
		t.Errorf("%v", f)
	}
}

func TestSeparateAuthorityForRequestAndApproval(t *testing.T) {
	d := setupUpgrade(t)
	if code, body := d.request("approver", collectorRelease, nil, "old-01"); code != 403 || body["error"].(obj)["code"] != "no_grant" {
		t.Errorf("没有变更授权: %d %v", code, body)
	}
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	path := "/tasks/" + made["id"].(string) + "/approve"
	body := obj{"digest": made["digest"], "wave": 1}
	for who, want := range map[string]int{"admin": 403, "viewer": 404, "Bearer upgrade": 404, "Bearer read": 404} {
		if code, _ := d.call(who, "POST", path, body); code != want {
			t.Errorf("%s 审批: %d", who, code)
		}
	}
	if code, out := d.call("approver", "POST", path, obj{"digest": strings.Repeat("0", 64), "wave": 1}); code != 409 || !strings.Contains(message(out), "与你看到的不同") {
		t.Errorf("%d %v", code, out)
	}
	if code, _ := d.call("approver", "POST", path, obj{"digest": made["digest"], "wave": 2}); code != 409 {
		t.Errorf("不存在的批次: %d", code)
	}
	d.run(time.Minute)
	if d.executed("old-01") != 0 {
		t.Fatal("没有审批就执行")
	}
	d.must(d.allow(made, 1))
	if code, _ := d.allow(made, 1); code != 409 {
		t.Errorf("重复审批: %d", code)
	}
	log := d.audits()
	for _, want := range []string{"update.request|panel-admin|" + made["id"].(string), "update.approve|panel-admin|" + made["id"].(string) + "||failed", "update.approve|approver|" + made["id"].(string) + "||success"} {
		if !strings.Contains(log, want) {
			t.Errorf("审计缺少 %s\n%s", want, log)
		}
	}
	// 只有一个人管理时，可以在配置中明确允许自己审批。
	d = setupUpgrade(t)
	both := []obj{{"id": "CHG-1", "user": "panel-admin", "actions": []string{"request", "approve"}, "groups": []string{"旧固件"}, "expiresAt": "2027-01-01T00:00:00Z"}}
	d.configure(obj{"updates": d.extra, "grants": both})
	made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
	path = "/tasks/" + made["id"].(string) + "/approve"
	if code, out := d.call("admin", "POST", path, body2(made)); code != 403 || !strings.Contains(message(out), "不能审批自己") {
		t.Errorf("两种授权都有时仍不能审批自己的申请: %d %v", code, out)
	}
	d.extra["selfApproval"] = true
	d.configure(obj{"updates": d.extra, "grants": both})
	if code, out := d.call("admin", "POST", path, body2(made)); code != 200 {
		t.Errorf("%d %v", code, out)
	}
}

func body2(t obj) obj { return obj{"digest": t["digest"], "wave": 1} }

func TestApprovalOrderAndIntegrity(t *testing.T) {
	d := setupUpgrade(t)
	d.manage("old-02", updater.Collector, "1.1.0", legacy)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01", "old-02"))
	id := made["id"].(string)
	if code, out := d.allow(made, 2); code != 409 || !strings.Contains(message(out), "前面的批次") {
		t.Errorf("跳过前一批: %d %v", code, out)
	}
	// 磁盘上的任务内容被改动后不能审批。
	file := filepath.Join(d.state, "tasks", id+".json")
	raw, _ := os.ReadFile(file)
	_ = os.WriteFile(file, []byte(strings.Replace(string(raw), `"old-01"`, `"vps-01"`, 1)), 0o600)
	if raw2, _ := os.ReadFile(file); string(raw) == string(raw2) {
		t.Fatal("没有改到任务内容")
	}
	d.start()
	if code, _ := d.allow(made, 1); code != 409 {
		t.Errorf("内容被改动后仍可审批: %d", code)
	}
	_ = os.WriteFile(file, raw, 0o600)
	d.start()
	// 到期的瞬间，即使后台还没有处理也不能审批。
	d.now = d.now.Add(3 * time.Hour)
	if code, out := d.allow(made, 1); code != 409 || !strings.Contains(message(out), "维护窗口已过") {
		t.Errorf("%d %v", code, out)
	}
}

// 只能看到部分设备的管理员不能审批、暂停或取消整个任务。
func TestTaskControlNeedsAllDevices(t *testing.T) {
	d := setupUpgrade(t)
	d.manage("old-02", updater.Collector, "1.1.0", legacy)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01", "old-02"))
	id := made["id"].(string)
	d.users["part"] = &authz.Principal{UserID: "9", Username: "approver", Role: authz.Admin, Groups: []node.Group{oldGroup}, Nodes: map[string]bool{"old-01": true}}
	if part := d.must(d.call("part", "GET", "/tasks/"+id, nil)); part["total"] != 1.0 {
		t.Errorf("看到了无权查看的设备: %v", part["items"])
	}
	for _, action := range []string{"approve", "reject", "pause", "cancel"} {
		body := obj{"reason": "x"}
		if action == "approve" {
			body = body2(made)
		} else if action == "cancel" {
			body = obj{}
		}
		if code, _ := d.call("part", "POST", "/tasks/"+id+"/"+action, body); code != 403 {
			t.Errorf("%s: %d", action, code)
		}
	}
	// 没有审批授权、也不是申请人的管理员。
	d.users["other"] = &authz.Principal{UserID: "10", Username: "other", Role: authz.Admin, Groups: d.users["admin"].Groups, Nodes: d.users["admin"].Nodes}
	for action, body := range map[string]obj{"approve": body2(made), "reject": {"reason": "x"}, "pause": {"reason": "x"}, "cancel": {}} {
		if code, _ := d.call("other", "POST", "/tasks/"+id+"/"+action, body); code != 403 {
			t.Errorf("%s: %d", action, code)
		}
	}
	// 设备撤销后，只有申请人还能看到它的结果。
	d.hosts = slices.DeleteFunc(d.hosts, func(h *node.Host) bool { return h.ID == "old-02" })
	if a, b := d.task(id)["total"], d.must(d.call("part", "GET", "/tasks/"+id, nil))["total"]; a != 2.0 || b != 1.0 {
		t.Errorf("撤销后申请人看到 %v 台，他人看到 %v 台", a, b)
	}
}

func TestSubmissionMustMatchPreview(t *testing.T) {
	d := setupUpgrade(t)
	d.manage("old-02", updater.Collector, "1.1.0", legacy)
	seen := d.must(d.preview("admin", collectorRelease, nil, "old-01"))
	base := obj{"releaseId": collectorRelease, "deviceIds": []string{"old-01"}, "startsAt": seen["startsAt"], "endsAt": seen["endsAt"], "batchSize": seen["batchSize"], "digest": seen["digest"], "reason": "x"}
	for name, c := range map[string]struct {
		change obj
		code   int
	}{
		"换设备": {obj{"deviceIds": []string{"old-02"}}, 409}, "加设备": {obj{"deviceIds": []string{"old-01", "old-02"}}, 409},
		"换版本": {obj{"releaseId": agentRelease}, 409}, "改时间": {obj{"endsAt": d.now.Add(3 * time.Hour)}, 409}, "没有预检": {obj{"digest": ""}, 409},
		"未批准的版本": {obj{"releaseId": "collector-9.9.9"}, 400}, "没有原因": {obj{"reason": " "}, 400}, "窗口太长": {obj{"endsAt": d.now.Add(30 * time.Hour)}, 400}, "窗口已过": {obj{"startsAt": d.now.Add(-3 * time.Hour), "endsAt": d.now.Add(-time.Hour)}, 400}, "窗口太短": {obj{"endsAt": d.now.Add(time.Minute)}, 400},
		"窗口太远": {obj{"startsAt": d.now.Add(240 * time.Hour), "endsAt": d.now.Add(242 * time.Hour)}, 400}, "没有设备": {obj{"deviceIds": []string{}}, 400},
		"夹带命令": {obj{"command": "reboot"}, 400}, "夹带地址": {obj{"url": "https://x.example/p"}, 400},
	} {
		body := obj{}
		for k, v := range base {
			body[k] = v
		}
		for k, v := range c.change {
			body[k] = v
		}
		if code, out := d.call("admin", "POST", "/upgrades", body); code != c.code {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if len(d.srv.Store.Tasks()) != 0 {
		t.Error("被拒绝的申请留下了任务")
	}
}

func TestRepeatedRequests(t *testing.T) {
	d := setupUpgrade(t)
	d.manage("old-02", updater.Collector, "1.1.0", legacy)
	first := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	code, again := d.request("admin", collectorRelease, nil, "old-01", "old-01")
	if code != 200 || again["id"] != first["id"] || again["repeated"] != true {
		t.Errorf("%d %v", code, again["id"])
	}
	// 另一份申请包含同一台设备时，该设备单独标为已有任务，其余照常。
	other := d.must(d.request("admin", collectorRelease, nil, "old-01", "old-02"))
	if other["id"] == first["id"] || d.status(other["id"].(string), "old-01") != "blocked/another_task" || d.status(other["id"].(string), "old-02") != "awaiting_approval/<nil>" {
		t.Errorf("%v", other["items"])
	}
	d.must(d.allow(first, 1))
	d.must(d.allow(other, 1))
	d.run(6 * time.Minute)
	if d.executed("old-01") != 1 || d.executed("old-02") != 1 {
		t.Errorf("执行次数 %d %d", d.executed("old-01"), d.executed("old-02"))
	}
	// 同一 requestId 重试时，即使原任务已结束也返回原任务。
	a := d.must(d.request("Bearer upgrade", collectorRelease, obj{"requestId": "req-1"}, "old-02"))
	b := d.must(d.request("Bearer upgrade", collectorRelease, obj{"requestId": "req-1"}, "old-02"))
	if a["id"] != b["id"] || b["repeated"] != true {
		t.Errorf("%v %v", a["id"], b["id"])
	}
}

// 过期的任务不执行；设备在过期后恢复在线，也不会补执行。
func TestExpiredTasksNeverRunLater(t *testing.T) {
	short := func(d *depot) obj { return obj{"startsAt": d.now, "endsAt": d.now.Add(15 * time.Minute)} }
	t.Run("到期没有审批", func(t *testing.T) {
		d := setupUpgrade(t)
		made := d.must(d.request("admin", collectorRelease, short(d), "old-01"))
		d.run(16 * time.Minute)
		if s := d.status(made["id"].(string), "old-01"); s != "canceled/approval_expired" {
			t.Error(s)
		}
		if code, _ := d.allow(made, 1); code != 409 {
			t.Errorf("过期后审批: %d", code)
		}
		d.run(5 * time.Minute)
		if d.executed("old-01") != 0 {
			t.Error("过期后执行")
		}
	})
	t.Run("受理后设备离线", func(t *testing.T) {
		d := setupUpgrade(t)
		made := d.must(d.request("admin", collectorRelease, short(d), "old-01"))
		id := made["id"].(string)
		d.p.Change(func(p *updatertest.Platform) { p.QueueFor = time.Minute })
		d.must(d.allow(made, 1))
		d.run(10 * time.Second)
		if s := d.status(id, "old-01"); s != "accepted/<nil>" {
			t.Fatal(s)
		}
		d.offline("old-01")
		d.run(16*time.Minute, "old-01")
		if s := d.status(id, "old-01"); s != "canceled/window_expired" {
			t.Error(s)
		}
		d.p.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Online = true })
		d.run(10 * time.Minute)
		if s := d.status(id, "old-01"); s != "canceled/window_expired" || d.executed("old-01") != 0 {
			t.Errorf("恢复在线后补执行: %s %d", s, d.executed("old-01"))
		}
	})
	t.Run("批准后暂停直到过期", func(t *testing.T) {
		d := setupUpgrade(t)
		made := d.must(d.request("admin", collectorRelease, short(d), "old-01"))
		id := made["id"].(string)
		d.must(d.allow(made, 1))
		d.must(d.call("approver", "POST", "/tasks/"+id+"/pause", obj{"reason": "x"}))
		d.run(16 * time.Minute)
		if s := d.status(id, "old-01"); s != "canceled/window_expired" || len(d.p.Jobs) != 0 {
			t.Error(s)
		}
	})
	t.Run("更新服务一直不可用", func(t *testing.T) {
		d := setupUpgrade(t)
		d.p.Change(func(p *updatertest.Platform) { p.Down = true })
		made := d.must(d.request("admin", collectorRelease, short(d), "old-01"))
		d.run(16 * time.Minute)
		d.p.Change(func(p *updatertest.Platform) { p.Down = false })
		d.run(2 * time.Minute)
		if s := d.status(made["id"].(string), "old-01"); s != "canceled/window_expired" {
			t.Error(s)
		}
	})
	t.Run("更新服务自己不处理过期", func(t *testing.T) {
		d := setupUpgrade(t)
		d.p.Change(func(p *updatertest.Platform) { p.Lax, p.Behavior["old-01"] = true, updatertest.GoesOffline })
		made := d.must(d.request("admin", collectorRelease, short(d), "old-01"))
		d.must(d.allow(made, 1))
		d.run(16 * time.Minute)
		d.p.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Online = true })
		d.run(2 * time.Minute)
		if s := d.status(made["id"].(string), "old-01"); s != "canceled/canceled" || d.executed("old-01") != 0 {
			t.Errorf("%s 执行 %d 次", s, d.executed("old-01"))
		}
	})
	t.Run("应答丢失后窗口结束，不再重发", func(t *testing.T) {
		d := setupUpgrade(t)
		made := d.must(d.request("admin", collectorRelease, obj{"startsAt": d.now.Add(-14 * time.Minute), "endsAt": d.now.Add(time.Minute)}, "old-01"))
		d.must(d.allow(made, 1))
		d.now = d.now.Add(50 * time.Second)
		d.p.Change(func(p *updatertest.Platform) { p.Lose = 1 })
		d.run(5 * time.Second)
		d.p.Change(func(p *updatertest.Platform) { p.Down = true })
		d.run(time.Minute)
		d.p.Change(func(p *updatertest.Platform) { p.Down = false })
		d.run(time.Minute)
		if s := d.status(made["id"].(string), "old-01"); s != "failed/submit_failed" || d.executed("old-01") != 0 {
			t.Errorf("%s 执行 %d 次", s, d.executed("old-01"))
		}
	})
	t.Run("审批后、窗口开始前离线", func(t *testing.T) {
		d := setupUpgrade(t)
		made := d.must(d.request("admin", collectorRelease, obj{"startsAt": d.now.Add(10 * time.Minute), "endsAt": d.now.Add(40 * time.Minute)}, "old-01"))
		id := made["id"].(string)
		d.must(d.allow(made, 1))
		d.run(5 * time.Minute)
		if s := d.status(id, "old-01"); s != "approved/<nil>" || len(d.p.Jobs) != 0 {
			t.Fatalf("窗口开始前提交: %s", s)
		}
		d.offline("old-01")
		d.run(6*time.Minute, "old-01")
		if s := d.status(id, "old-01"); s != "blocked/offline" || len(d.p.Jobs) != 0 {
			t.Errorf("执行前没有重新预检: %s", s)
		}
		d.p.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Online = true })
		d.run(5 * time.Minute)
		if d.executed("old-01") != 0 {
			t.Error("暂缓的设备被自动补执行")
		}
	})
}

// 提交时连接中断：先对账，确认没有收到才重发；已收到的不会执行第二次。
func TestAmbiguousSubmissionIsReconciled(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.p.Change(func(p *updatertest.Platform) { p.Mute = 1 })
	d.must(d.allow(made, 1))
	d.run(5 * time.Second)
	if s := d.status(id, "old-01"); s != "verifying/submit_unknown" {
		t.Errorf("结果不明时应为待核验: %s", s)
	}
	d.run(5 * time.Minute)
	if s := d.status(id, "old-01"); s != "succeeded/<nil>" || d.executed("old-01") != 1 || len(d.p.Jobs) != 1 {
		t.Errorf("%s 执行 %d 次", s, d.executed("old-01"))
	}

	d = setupUpgrade(t)
	made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.p.Change(func(p *updatertest.Platform) { p.Lose = 2 })
	d.must(d.allow(made, 1))
	d.run(6 * time.Minute)
	if s := d.status(made["id"].(string), "old-01"); s != "succeeded/<nil>" || d.executed("old-01") != 1 {
		t.Errorf("没有收到时应重发: %s 执行 %d 次", s, d.executed("old-01"))
	}

	d = setupUpgrade(t)
	made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.p.Change(func(p *updatertest.Platform) { p.Lose = 100 })
	d.must(d.allow(made, 1))
	d.run(3 * time.Minute)
	if s := d.status(made["id"].(string), "old-01"); s != "failed/submit_failed" || d.p.Lose != 100-maxAttempts {
		t.Errorf("应在 %d 次后停止: %s，剩余 %d", maxAttempts, s, d.p.Lose)
	}
}

// 平台丢了已经受理的任务：不能当作没有收到而重发。
func TestMissingJobIsNotResubmitted(t *testing.T) {
	d := setupUpgrade(t)
	d.p.Behavior["old-01"] = updatertest.Stuck
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.must(d.allow(made, 1))
	d.run(time.Minute)
	d.p.Change(func(p *updatertest.Platform) { clear(p.Jobs) })
	d.run(5 * time.Minute)
	if s := d.status(made["id"].(string), "old-01"); s != "verifying/job_missing" || d.executed("old-01") != 1 || len(d.p.Jobs) != 0 {
		t.Errorf("%s 执行 %d 次", s, d.executed("old-01"))
	}
}

// 服务在提交前后重启：任务继续，且不重复执行。
func TestRestartDuringUpgrade(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.must(d.allow(made, 1))
	d.start()
	d.run(10 * time.Second)
	d.start()
	d.run(5 * time.Minute)
	if s := d.status(made["id"].(string), "old-01"); s != "succeeded/<nil>" || d.executed("old-01") != 1 {
		t.Errorf("%s 执行 %d 次", s, d.executed("old-01"))
	}
}

func TestOutcomes(t *testing.T) {
	for behavior, want := range map[string]string{
		updatertest.Fail: "failed/install_failed", updatertest.Rollback: "rolled_back/health_check_failed", updatertest.WrongVersion: "failed/version_mismatch",
		updatertest.UnknownVersion: "verifying/version_unknown", updatertest.Reject: "failed/device_busy", updatertest.Stuck: "running/<nil>",
	} {
		d := setupUpgrade(t)
		d.manage("old-02", updater.Collector, "1.1.0", legacy)
		d.p.Behavior["old-01"] = behavior
		made := d.must(d.request("admin", collectorRelease, nil, "old-01", "old-02"))
		id := made["id"].(string)
		d.must(d.allow(made, 1))
		d.must(d.allow(made, 2))
		d.run(7 * time.Minute)
		if s := d.status(id, "old-01"); s != want {
			t.Errorf("%s: %s，应为 %s", behavior, s, want)
		}
		bad := behavior != updatertest.UnknownVersion && behavior != updatertest.Stuck
		// 失败或回退后暂停后续批次；结果不明时后续批次继续等待。两种情况都不执行。
		if paused := d.task(id)["paused"] != nil; paused != bad || d.executed("old-02") != 0 {
			t.Errorf("%s: 暂停=%v，后续批次执行 %d 次", behavior, paused, d.executed("old-02"))
		}
		if !bad {
			continue
		}
		if code, _ := d.call("admin", "POST", "/tasks/"+id+"/resume", obj{"reason": "x"}); code != 403 {
			t.Errorf("申请人不能恢复: %d", code)
		}
		if code, out := d.call("approver", "POST", "/tasks/"+id+"/resume", obj{"reason": "已确认只影响一台"}); code != 200 {
			t.Fatalf("%d %v", code, out)
		}
		d.run(6 * time.Minute)
		if s := d.status(id, "old-02"); s != "succeeded/<nil>" {
			t.Errorf("%s: 恢复后 %s", behavior, s)
		}
		x := d.one(id, "old-01")
		if behavior == updatertest.Rollback && (x["rolled_back_at"] == nil || x["observed_version"] != "1.1.0") {
			t.Errorf("回退结果没有单独记录: %v", x)
		}
		if d.executed("old-01") > 1 {
			t.Errorf("%s: 自动重试了失败的升级", behavior)
		}
	}
}

// 更新服务报告完成还不够，设备须以原编号连续两个周期正常上报。
func TestSuccessNeedsTwoConsecutiveSamples(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.must(d.allow(made, 1))
	d.run(5*time.Minute, "old-01") // 升级后没有上报
	if s := d.status(id, "old-01"); s != "verifying/no_samples" || d.one(id, "old-01")["observed_version"] != "1.2.0" {
		t.Fatalf("%s", s)
	}
	d.report()
	d.run(20 * time.Second)
	if s := d.status(id, "old-01"); s != "verifying/no_samples" {
		t.Errorf("只有一个采样: %s", s)
	}
	d.run(3*time.Minute, "old-01") // 又中断
	d.report()
	d.run(15*time.Second, "old-01")
	if s := d.status(id, "old-01"); s != "verifying/no_samples" {
		t.Errorf("不连续的两个采样不能算: %s", s)
	}
	d.run(2 * time.Minute)
	if s := d.status(id, "old-01"); s != "succeeded/<nil>" {
		t.Errorf("%s", s)
	}
	if log := d.audits(); !strings.Contains(log, "update.dispatch|panel-admin|old-01|"+id+"|requested|") || !strings.Contains(log, "update.result|系统|old-01|"+id+"|success|succeeded，实际版本 1.2.0") {
		t.Error(log)
	}
}

func TestVerificationRejectsStaleEvidence(t *testing.T) {
	// 安装之前的采样不能当作升级后的采样。
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.must(d.allow(made, 1))
	d.run(40*time.Second, "old-01")
	at := d.srv.Store.Task(id).Items[0].InstalledAt
	for m, it := range d.hosts[0].Items {
		it.LastClock = at.Unix() - 1
		d.hosts[0].Items[m] = it
	}
	d.run(20*time.Second, "old-01")
	if n := d.srv.Store.Task(id).Items[0].Samples; n != 0 {
		t.Errorf("安装前的采样被计入: %d", n)
	}
	// 监控中心中断期间的旧数据不计入。
	d.report()
	d.env.status.APIDown = true
	d.srv.reconcileTasks(t.Context())
	d.now = d.now.Add(pollEvery)
	d.srv.reconcileTasks(t.Context())
	if n := d.srv.Store.Task(id).Items[0].Samples; n != 0 {
		t.Errorf("监控中断时计入了采样: %d", n)
	}
	d.env.status.APIDown = false
	d.run(3 * time.Minute)
	if s := d.status(id, "old-01"); s != "succeeded/<nil>" {
		t.Error(s)
	}

	// 已经延迟的采样不算正常；运维服务停过一段时间时，前后的采样不能算连续。
	d = setupUpgrade(t)
	made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id = made["id"].(string)
	d.must(d.allow(made, 1))
	d.run(40*time.Second, "old-01")
	count := func(after time.Duration, report bool) int {
		if d.now = d.now.Add(after); report {
			d.report()
		}
		d.srv.reconcileTasks(t.Context())
		return d.srv.Store.Task(id).Items[0].Samples
	}
	d.report()
	if n := count(150*time.Second, false); n != 0 {
		t.Errorf("延迟状态下计入了采样: %d", n)
	}
	if a, b := count(10*time.Second, true), count(10*time.Minute, true); a != 1 || b != 1 {
		t.Errorf("中断前后的采样被算作连续: %d %d", a, b)
	}

	// 版本暂时没有刷新时先等待；登记的程序变成另一种时不算成功。
	d = setupUpgrade(t)
	d.p.Behavior["old-01"] = updatertest.WrongVersion
	made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.must(d.allow(made, 1))
	d.run(2 * time.Minute)
	if s := d.status(made["id"].(string), "old-01"); s != "verifying/version_pending" {
		t.Error(s)
	}
	d = setupUpgrade(t)
	made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.must(d.allow(made, 1))
	d.run(15*time.Second, "old-01")
	d.p.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Component = updater.Agent2 })
	d.run(3 * time.Minute)
	if s := d.status(made["id"].(string), "old-01"); s != "failed/version_mismatch" {
		t.Error(s)
	}
}

// 设备隔了很久才恢复：仍能完成核验，但中断前后的采样不能拼成“连续”。
func TestLateRecoveryStillCompletes(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.must(d.allow(made, 1))
	d.run(3*time.Hour, "old-01")
	if s := d.status(id, "old-01"); s != "verifying/verify_timeout" {
		t.Fatal(s)
	}
	d.run(15 * time.Minute)
	if s := d.status(id, "old-01"); s != "succeeded/<nil>" || d.executed("old-01") != 1 {
		t.Errorf("恢复正常后应完成核验: %s", s)
	}
}

func TestVerificationTimeoutIsNotSuccess(t *testing.T) {
	d := setupUpgrade(t)
	d.p.Behavior["old-01"] = updatertest.UnknownVersion
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.must(d.allow(made, 1))
	d.run(40 * time.Minute)
	if s := d.status(id, "old-01"); s != "verifying/verify_timeout" {
		t.Fatal(s)
	}
	// 平台后来给出版本，自动完成核验，不重新安装。
	v := "1.2.0"
	d.p.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Version = &v })
	d.run(15 * time.Minute)
	if s := d.status(id, "old-01"); s != "succeeded/<nil>" || d.executed("old-01") != 1 {
		t.Errorf("%s %d", s, d.executed("old-01"))
	}
}

// 批准之后条件有变化时，执行前的复查会拦下。
func TestConditionsAreCheckedAgainBeforeDispatch(t *testing.T) {
	for name, c := range map[string]struct {
		want   string
		change func(d *depot)
	}{
		"版本撤下": {"blocked/release_withdrawn", func(d *depot) { d.approve(agentOf(ubuntu)) }},
		"证据撤下": {"blocked/not_verified_here", func(d *depot) { p := legacy; p.Kernel = "4.1.0"; d.approve(collectorOf(p)) }},
		"安装包被换": {"blocked/digest_mismatch", func(d *depot) {
			d.p.Change(func(p *updatertest.Platform) { p.Releases[collectorRelease].SHA256 = sumB })
		}},
		"磁盘写满": {"blocked/disk_full", func(d *depot) {
			d.hosts[0].Items[node.DiskPct] = node.Item{LastClock: d.now.Unix(), LastValue: "99", Supported: true}
		}},
		"设备撤销": {"blocked/device_revoked", func(d *depot) { d.hosts = d.hosts[1:] }},
		"退出受管": {"needs_migration/no_updater", func(d *depot) { d.p.Change(func(p *updatertest.Platform) { delete(p.Devices, "old-01") }) }},
	} {
		d := setupUpgrade(t)
		made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
		id := made["id"].(string)
		d.must(d.allow(made, 1))
		c.change(d)
		d.srv.reconcileTasks(t.Context())
		x := d.srv.Store.Task(id).Items[0]
		if got := string(x.Status) + "/" + x.ErrorCode; got != c.want || len(d.p.Jobs) != 0 {
			t.Errorf("%s: %s，提交 %d 个任务", name, got, len(d.p.Jobs))
		}
	}
}

func TestAuditFailureBlocksDispatch(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.must(d.allow(made, 1))
	_ = d.srv.Audit.Close()
	_ = os.RemoveAll(filepath.Join(d.state, "audit"))
	d.run(time.Minute)
	if len(d.p.Jobs) != 0 || d.srv.Store.Task(made["id"].(string)).Items[0].Status != StatusApproved {
		t.Error("审计不可用时仍提交了任务")
	}
	if code, _ := d.request("admin", collectorRelease, obj{"requestId": "x"}, "old-01"); code != 503 {
		t.Errorf("%d", code)
	}
}

// 更新服务停止时停留在待预检，不影响监控；恢复后自动补做预检。
func TestServiceOutage(t *testing.T) {
	d := setupUpgrade(t)
	d.p.Change(func(p *updatertest.Platform) { p.Down = true })
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	if s := d.status(id, "old-01"); s != "pending_check/service_unavailable" {
		t.Fatal(s)
	}
	if code, _ := d.allow(made, 1); code != 409 {
		t.Errorf("待预检时不能审批: %d", code)
	}
	if items := d.items("admin"); len(items) != 6 {
		t.Error("监控受到影响")
	}
	d.run(time.Minute)
	d.p.Change(func(p *updatertest.Platform) { p.Down = false })
	d.run(time.Minute)
	if s := d.status(id, "old-01"); s != "awaiting_approval/<nil>" || d.one(id, "old-01")["previous_version"] != "1.1.0" {
		t.Fatal(s)
	}
	// 执行途中停止：保持原状态，恢复后继续。
	d.must(d.allow(d.task(id), 1))
	d.run(10 * time.Second)
	d.p.Change(func(p *updatertest.Platform) { p.Down = true })
	d.run(2 * time.Minute)
	if s := d.status(id, "old-01"); s != "accepted/<nil>" && s != "running/<nil>" {
		t.Error(s)
	}
	d.p.Change(func(p *updatertest.Platform) { p.Down = false })
	d.run(5 * time.Minute)
	if s := d.status(id, "old-01"); s != "succeeded/<nil>" || d.executed("old-01") != 1 {
		t.Error(s)
	}
}

// 更新服务没有应答时，每轮只尝试一次，不逐台等待超时。
func TestOutageDoesNotWaitForEveryDevice(t *testing.T) {
	d := setupUpgrade(t)
	d.hosts = nil
	var ids []string
	nodes := map[string]bool{}
	for n := range 12 {
		id := fmt.Sprintf("demo-%02d", n)
		ids, nodes[id] = append(ids, id), true
		d.hosts = append(d.hosts, d.device(id, node.TypeCollector, oldGroup, nil))
		d.manage(id, updater.Collector, "1.1.0", legacy)
	}
	d.users["admin"].Nodes, d.users["approver"].Nodes = nodes, nodes
	d.p.RunFor = time.Hour
	made := d.must(d.request("admin", collectorRelease, obj{"batchSize": 20}, ids...))
	id := made["id"].(string)
	d.p.Behavior["demo-00"] = updatertest.Fail
	d.must(d.allow(made, 1))
	d.must(d.allow(made, 2))
	d.p.Change(func(p *updatertest.Platform) { p.RunFor = 0 })
	d.run(30 * time.Second)
	d.p.Change(func(p *updatertest.Platform) { p.RunFor = time.Hour })
	d.must(d.call("approver", "POST", "/tasks/"+id+"/resume", obj{"reason": "x"}))
	d.run(20 * time.Second)
	if n := d.task(id)["summary"].(obj)["running"]; n != 11.0 {
		t.Fatalf("%v", d.task(id)["summary"])
	}
	d.p.Change(func(p *updatertest.Platform) { p.Down, p.Requests = true, 0 })
	d.now = d.now.Add(pollEvery)
	d.srv.reconcileTasks(t.Context())
	if d.p.Requests != 1 {
		t.Errorf("一轮尝试了 %d 次", d.p.Requests)
	}
	d.p.Requests = 0
	out := d.must(d.call("approver", "POST", "/tasks/"+id+"/cancel", obj{}))
	if d.p.Requests != 1 || len(out["refused"].([]any)) != 11 || out["canceled"] != 0.0 {
		t.Errorf("取消时尝试了 %d 次: %v", d.p.Requests, out)
	}
}

func TestInvalidCredentialPausesInsteadOfFailing(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.must(d.allow(made, 1))
	if err := os.WriteFile(filepath.Join(d.secrets, updaterSecret), []byte("wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.run(time.Minute)
	if s := d.status(id, "old-01"); s != "approved/<nil>" {
		t.Error(s)
	}
}

func TestSwitchingOffStopsNewChangesButFollowsRunningOnes(t *testing.T) {
	d := setupUpgrade(t)
	d.manage("old-02", updater.Collector, "1.1.0", legacy)
	d.hosts = append(d.hosts, d.device("old-03", node.TypeCollector, oldGroup, nil))
	d.users["admin"].Nodes["old-03"] = true
	d.manage("old-03", updater.Collector, "1.1.0", legacy)
	made := d.must(d.request("admin", collectorRelease, obj{"batchSize": 1}, "old-01", "old-02", "old-03"))
	id := made["id"].(string)
	d.must(d.allow(made, 1))
	d.must(d.allow(made, 2))
	d.run(10 * time.Second)
	d.extra["enabled"] = false
	d.reconfigure()
	d.run(6 * time.Minute)
	if a, b := d.status(id, "old-01"), d.status(id, "old-02"); a != "succeeded/<nil>" || b != "approved/<nil>" || d.executed("old-02") != 0 {
		t.Errorf("%s %s", a, b)
	}
	if code, body := d.request("admin", collectorRelease, nil, "old-02"); code != 503 {
		t.Errorf("%d %v", code, body)
	}
	if code, out := d.allow(made, 3); code == 200 || d.status(id, "old-03") != "awaiting_approval/<nil>" {
		t.Errorf("关闭后仍可审批: %d %v", code, out)
	}
}

func TestCancelFollowsPlatformAbility(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	if code, _ := d.call("Bearer upgrade", "POST", "/tasks/"+id+"/cancel", obj{}); code != 403 {
		t.Errorf("AI 不能取消别人的任务: %d", code)
	}
	if out := d.must(d.call("admin", "POST", "/tasks/"+id+"/cancel", obj{})); out["canceled"] != 1.0 || d.status(id, "old-01") != "canceled/canceled" {
		t.Errorf("%v", out)
	}
	if code, _ := d.call("admin", "POST", "/tasks/"+id+"/cancel", obj{}); code != 409 {
		t.Errorf("重复取消: %d", code)
	}
	for _, c := range []struct {
		wait     time.Duration
		canceled float64
		want     string
	}{{5 * time.Second, 1, "canceled/canceled"}, {20 * time.Second, 0, "running/<nil>"}} {
		made = d.must(d.request("admin", collectorRelease, nil, "old-01"))
		id = made["id"].(string)
		d.p.Change(func(p *updatertest.Platform) { p.QueueFor, p.RunFor = 15*time.Second, 10*time.Minute })
		d.must(d.allow(made, 1))
		d.run(c.wait)
		out := d.must(d.call("approver", "POST", "/tasks/"+id+"/cancel", obj{}))
		if out["canceled"] != c.canceled || d.status(id, "old-01") != c.want {
			t.Errorf("%v %s %v", c.wait, d.status(id, "old-01"), out)
		}
		if refused := out["refused"].([]any); c.canceled == 0 && (len(refused) != 1 || !strings.Contains(refused[0].(obj)["message"].(string), "不支持中途取消")) {
			t.Errorf("没有说明不能取消的原因: %v", refused)
		}
	}
}

func TestRejectAndPause(t *testing.T) {
	d := setupUpgrade(t)
	made := d.must(d.request("admin", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	if code, _ := d.call("admin", "POST", "/tasks/"+id+"/reject", obj{"reason": "x"}); code != 403 {
		t.Errorf("%d", code)
	}
	d.must(d.call("admin", "POST", "/tasks/"+id+"/pause", obj{"reason": "先等等"}))
	d.must(d.allow(made, 1))
	d.run(time.Minute)
	if d.status(id, "old-01") != "approved/<nil>" || len(d.p.Jobs) != 0 {
		t.Error("暂停期间提交了任务")
	}
	d.must(d.call("approver", "POST", "/tasks/"+id+"/reject", obj{"reason": "时间不合适"}))
	if x := d.one(id, "old-01"); x["status"] != "canceled" || x["error_code"] != "rejected" || !strings.Contains(x["error_message"].(string), "时间不合适") {
		t.Errorf("%v", x)
	}
}

// AI 只能为自己分组内的设备生成待审批的申请。
func TestAIRequestsAreScopedAndNeedApproval(t *testing.T) {
	d := setupUpgrade(t)
	code, out := d.request("Bearer upgrade", collectorRelease, nil, "old-01", "vps-01")
	if code != 404 || strings.Contains(fmt.Sprint(out), "vps-01") {
		t.Errorf("跨组: %d %v", code, out)
	}
	for _, who := range []string{"Bearer read", "Bearer diagnose"} {
		if code, _ := d.call(who, "POST", "/upgrades", obj{}); code != 404 {
			t.Errorf("%s: %d", who, code)
		}
	}
	made := d.must(d.request("Bearer upgrade", collectorRelease, nil, "old-01"))
	id := made["id"].(string)
	d.run(2 * time.Minute)
	if made["createdBy"] != "AI:升级助手" || d.status(id, "old-01") != "awaiting_approval/<nil>" || d.executed("old-01") != 0 {
		t.Errorf("%v", made)
	}
	if code, _ := d.call("Bearer diagnose", "GET", "/tasks/"+id, nil); code != 404 {
		t.Errorf("其他分组的密钥看到了任务: %d", code)
	}
	if list := d.must(d.call("Bearer diagnose", "GET", "/tasks", nil)); len(list["items"].([]any)) != 0 {
		t.Errorf("%v", list)
	}
	// 升级前创建的密钥只有原来的权限，看不到任何任务、诊断与审计。
	d.users["Bearer old"] = &authz.Principal{UserID: "key-o", Username: "AI:旧密钥", Role: authz.Viewer, Groups: []node.Group{oldGroup}, Nodes: map[string]bool{"old-01": true},
		KeyID: "o", Scopes: []string{"read", "install", "organize"}}
	for _, path := range []string{"GET /tasks", "GET /tasks/" + id, "GET /diagnostics", "GET /audit", "POST /diagnostics", "POST /upgrades", "POST /tasks/" + id + "/cancel", "POST /tasks/" + id + "/approve"} {
		method, target, _ := strings.Cut(path, " ")
		if code, _ := d.call("Bearer old", method, target, obj{}); code != 404 {
			t.Errorf("旧密钥 %s: %d", path, code)
		}
	}
	// 审批、驳回、暂停与恢复只接受人员账号。
	for _, action := range []string{"approve", "reject", "pause", "resume"} {
		if code, _ := d.call("Bearer upgrade", "POST", "/tasks/"+id+"/"+action, obj{"reason": "x"}); code != 404 {
			t.Errorf("AI %s: %d", action, code)
		}
	}
	v := &view{Principal: d.users["Bearer upgrade"], cfg: &Config{}}
	if v.may(ActApprove, nil) {
		t.Error("密钥可以审批")
	}
	// 同名的另一把密钥不能操作它的任务。
	twin := *d.users["Bearer upgrade"]
	twin.KeyID = "other"
	d.users["Bearer twin"] = &twin
	if code, _ := d.call("Bearer twin", "POST", "/tasks/"+id+"/cancel", obj{}); code != 403 {
		t.Errorf("同名密钥取消: %d", code)
	}
	d.must(d.call("Bearer upgrade", "POST", "/tasks/"+id+"/cancel", obj{}))
	// 状态已经变化时，后台的过时结果不能覆盖。
	key := id + "-1"
	if ok, _ := d.srv.Store.changeItem(id, key, StatusAwaiting, func(i *Item) { i.Status = StatusApproved }); ok || d.status(id, "old-01") != "canceled/canceled" {
		t.Error("已取消的任务被改回")
	}
}

func TestReleaseCatalogue(t *testing.T) {
	d := setupUpgrade(t)
	out := d.must(d.call("admin", "GET", "/releases", nil))
	first := out["items"].([]any)[0].(obj)
	if len(out["items"].([]any)) != 2 || first["issue"] != "" || !strings.Contains(fmt.Sprint(first["verified"]), "2.6.39 1.18.5 DEMO-1.0") || out["service"].(obj)["cancelRunning"] != false {
		t.Errorf("%v", out)
	}
	d.p.Change(func(p *updatertest.Platform) { p.Releases[collectorRelease].Signature = "invalid" })
	d.now = d.now.Add(fleetFor)
	if x := d.must(d.call("admin", "GET", "/releases", nil))["items"].([]any)[0].(obj); x["issue"] != "signature_invalid" {
		t.Errorf("%v", x)
	}
	partial, container := legacy, collectorOf(legacy)
	partial.Firmware = ""
	container.Verified[0].Level = LevelContainer
	twice := agentOf(ubuntu)
	short := agentOf(ubuntu)
	short.SHA256 = "abc"
	for name, list := range map[string][]Release{"证据不完整": {collectorOf(partial)}, "采集器只有容器证据": {container}, "编号重复": {twice, twice}, "摘要格式": {short}, "未知组件": {{ID: "x", Version: "1", Component: "shell", SHA256: sumA}}} {
		d.approve(list...)
		if code, body := d.call("admin", "GET", "/releases", nil); code != 503 || !strings.Contains(message(body), releasesName) {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	_ = os.Remove(filepath.Join(d.config, releasesName))
	if out := d.must(d.call("admin", "GET", "/releases", nil)); len(out["items"].([]any)) != 0 {
		t.Errorf("%v", out)
	}
}

func TestDiagnostics(t *testing.T) {
	d := setupUpgrade(t)
	d.diag = []string{"disk-detail"}
	d.reconfigure()
	var ids []string
	for _, x := range d.must(d.call("Bearer diagnose", "GET", "/diagnostics", nil))["items"].([]any) {
		ids = append(ids, x.(obj)["id"].(string))
	}
	if fmt.Sprint(ids) != "[disk memory uptime load disk-detail]" {
		t.Errorf("只应列出已批准的诊断: %v", ids)
	}
	// 取自监控数据的诊断立即得到结果，没有的数据为空，不补零。
	d.offline("vps-02")
	batch := obj{"operation": "disk", "deviceIds": []string{"vps-01", "vps-02", "ping-01"}}
	if code, out := d.call("admin", "POST", "/diagnostics", batch); code != 409 || !strings.Contains(message(out), "先预览") {
		t.Errorf("多台设备没有预览: %d %v", code, out)
	}
	batch["preview"] = true
	seen := d.must(d.call("admin", "POST", "/diagnostics", batch))
	if first := seen["items"].([]any)[1].(obj); seen["count"] != 3.0 || first["device_id"] != "vps-01" || first["version"] != "7.0.33" || seen["effect"] == "" || len(d.srv.Store.Tasks()) != 0 {
		t.Errorf("%v", seen)
	}
	delete(batch, "preview")
	batch["digest"] = seen["digest"]
	batch["deviceIds"] = []string{"vps-01", "vps-02", "snmp-01"}
	if code, _ := d.call("admin", "POST", "/diagnostics", batch); code != 409 {
		t.Errorf("预览后换了设备: %d", code)
	}
	batch["deviceIds"] = []string{"ping-01", "vps-02", "vps-01"} // 顺序不影响
	out := d.must(d.call("admin", "POST", "/diagnostics", batch))
	id := out["id"].(string)
	x := d.one(id, "vps-01")
	if x["status"] != "succeeded" || x["result"].(obj)["disk_pct"] != 42.0 || x["result"].(obj)["sampled_at"] == nil || x["stdout"] != nil || x["exit_code"] != nil || x["target_version"] != nil {
		t.Errorf("%v", x)
	}
	if a, b := d.status(id, "vps-02"), d.status(id, "ping-01"); a != "blocked/offline" || b != "blocked/no_data" {
		t.Errorf("%s %s", a, b)
	}
	if x := d.must(d.call("admin", "POST", "/diagnostics", obj{"operation": "memory", "deviceIds": []string{"vps-01"}}))["items"].([]any)[0].(obj); x["result"].(obj)["memory_pct"] != nil || x["error_code"] != "partial" {
		t.Errorf("%v", x)
	}
	// 由更新服务执行的诊断：结果脱敏，设备输出只作为数据。
	made := d.must(d.call("Bearer diagnose", "POST", "/diagnostics", obj{"operation": "disk-detail", "deviceIds": []string{"vps-01"}, "requestId": "d-1"}))
	again := d.must(d.call("Bearer diagnose", "POST", "/diagnostics", obj{"operation": "disk-detail", "deviceIds": []string{"vps-01"}, "requestId": "d-1"}))
	if again["id"] != made["id"] || again["repeated"] != true {
		t.Error("重复提交产生了新任务")
	}
	d.run(time.Minute)
	x = d.one(made["id"].(string), "vps-01")
	text := fmt.Sprint(x["stdout"])
	if x["status"] != "succeeded" || x["exit_code"] != 0.0 || !strings.Contains(text, "/dev/sda1  40%") || strings.Contains(text, "hunter2") || strings.Contains(text, "abcdef123456") || strings.Contains(text, "\x1b") {
		t.Errorf("%v", x)
	}
	if d.executed("vps-01") != 1 || len(d.p.Jobs) != 1 {
		t.Errorf("执行 %d 次", d.executed("vps-01"))
	}
	for name, c := range map[string]struct {
		who  string
		body obj
		code int
	}{
		"未批准的项目": {"admin", obj{"operation": "unapproved", "deviceIds": []string{"vps-01"}}, 400}, "任意命令": {"admin", obj{"operation": "sh -c id", "deviceIds": []string{"vps-01"}}, 400},
		"夹带参数": {"admin", obj{"operation": "disk", "deviceIds": []string{"vps-01"}, "args": "/"}, 400}, "跨组": {"Bearer diagnose", obj{"operation": "disk", "deviceIds": []string{"old-01"}}, 404},
		"没有权限": {"Bearer upgrade", obj{"operation": "disk", "deviceIds": []string{"old-01"}}, 404},
	} {
		if code, out := d.call(c.who, "POST", "/diagnostics", c.body); code != c.code {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
}

func TestExport(t *testing.T) {
	d := setupUpgrade(t)
	d.hosts[0].Name = "=HYPERLINK(\"http://x\")"
	made := d.must(d.request("admin", collectorRelease, nil, "old-01", "old-02"))
	get := func(path string) []string {
		r := httptest.NewRequest("GET", "/api/v1/operations"+path, nil)
		r.Header.Set("Cookie", "admin")
		w := httptest.NewRecorder()
		d.h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") {
			t.Errorf("%s: %d", path, w.Code)
		}
		return strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	}
	if lines := get("/tasks/" + made["id"].(string) + "/report"); len(lines) != 3 || !strings.HasPrefix(lines[0], "\ufefftask_id,device_id") || !strings.Contains(lines[1], `"'=HYPERLINK`) || !strings.Contains(lines[2], "需首次迁移") {
		t.Errorf("%v", lines)
	}
	// 迁移清单覆盖全部设备，包括不适用的。
	if lines := get("/readiness/report"); len(lines) != 7 || !strings.Contains(strings.Join(lines, "\n"), "old-02,设备 old-02,旧固件,needs_migration,需首次迁移,collector,1.2.0") {
		t.Errorf("%v", lines)
	}
	if code, _ := d.call("Bearer upgrade", "GET", "/tasks/"+made["id"].(string)+"/report", nil); code != 404 {
		t.Errorf("%d", code)
	}
}

func TestAuditSummaryIsScoped(t *testing.T) {
	d := setupUpgrade(t)
	d.users["Bearer audit"] = &authz.Principal{UserID: "key-a", Username: "AI:审计", Role: authz.Viewer, Groups: []node.Group{vpsGroup}, Nodes: map[string]bool{"vps-01": true}, KeyID: "a", Scopes: []string{"read", "audit"}}
	d.must(d.request("admin", collectorRelease, nil, "old-01"))
	d.must(d.call("Bearer diagnose", "POST", "/diagnostics", obj{"operation": "disk", "deviceIds": []string{"vps-01"}}))
	d.call("admin", "POST", "/devices/vps-01/sessions", obj{})
	d.call("admin", "POST", "/devices/old-01/sessions", obj{})
	events := func(who string) (out []string) {
		for _, x := range d.must(d.call(who, "GET", "/audit", nil))["items"].([]any) {
			out = append(out, x.(obj)["event"].(string))
		}
		return out
	}
	if got := events("Bearer audit"); fmt.Sprint(got) != "[diagnostic.run]" {
		t.Errorf("AI 看到了其他分组或终端会话的记录: %v", got)
	}
	if got := events("admin"); len(got) != 4 {
		t.Errorf("%v", got)
	}
	if code, _ := d.call("Bearer read", "GET", "/audit", nil); code != 404 {
		t.Errorf("%d", code)
	}
}

func TestRedact(t *testing.T) {
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\ndef\n-----END OPENSSH PRIVATE KEY-----"
	for in, bad := range map[string]string{
		"password=hunter2": "hunter2", "DB_PASSWORD: s3cret!": "s3cret", `{"api_key": "k-123"}`: "k-123", "Authorization: Bearer abc.def": "abc", "mysql -pSecret1 -u x": "Secret1",
		"https://user:pw123@host/x": "pw123", key: "abc", "lmk_0123456789abcdef": "0123456789", "root:$6$salt$hash:1": "$6$", "psk=" + sumA: sumA, sumB: sumB, "community public2": "\x00",
		"AKIAIOSFODNN7EXAMPLE": "AKIAIOSFODNN7", "eyJhbGciOi.eyJzdWIi.sig": "eyJzdWIi", "Set-Cookie: sid=1": "sid=1",
	} {
		if got := redact(in); strings.Contains(got, bad) {
			t.Errorf("%q 没有隐藏: %q", in, got)
		}
	}
	for _, keep := range []string{"/dev/sda1 40% /data", "uptime 86400", "内核 2.6.39 正常", "a\tb\nc"} {
		if got := redact(keep); got != keep {
			t.Errorf("%q 被改动: %q", keep, got)
		}
	}
	if got := redact("\x1b[31m红\x1b[0m\x00\x07" + strings.Repeat("字", 3000)); len(got) > maxOutput+64 || strings.ContainsAny(got, "\x1b\x00\x07") || !strings.HasSuffix(got, "已截断]") {
		t.Errorf("%d", len(got))
	}
}
