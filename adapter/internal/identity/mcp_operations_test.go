package identity

import (
	"context"
	"encoding/json"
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

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/operations"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/source"
	"github.com/KingStoning/tjvf/adapter/internal/updater"
	"github.com/KingStoning/tjvf/adapter/internal/updater/updatertest"
)

const demoRelease = "collector-1.2.0-demo"

// desk 把身份服务、真实的运维服务与模拟更新平台接在一起。
type desk struct {
	*env
	admin    *client
	service  *httptest.Server
	platform *updatertest.Platform
	hosts    []*node.Host
}

func (d *desk) Current(context.Context) (*source.Snapshot, source.Status, error) {
	snap := &source.Snapshot{FetchedAt: d.now, Hosts: d.hosts, ByID: map[string]*node.Host{}}
	for _, h := range d.hosts {
		snap.ByID[h.ID] = h
	}
	return snap, source.Status{}, nil
}

func setupDesk(t *testing.T) *desk {
	e, a := setupAssist(t)
	d := &desk{env: e, admin: a, platform: updatertest.New(func() time.Time { return e.now })}
	host := func(id, name, kind string, g node.Group) *node.Host {
		items := map[node.Metric]node.Item{}
		for m, v := range map[node.Metric]string{node.Heartbeat: "1", node.DiskPct: "42", node.DiskStateM: "0"} {
			items[m] = node.Item{LastClock: e.now.Unix() - 10, LastValue: v, Supported: true}
		}
		return &node.Host{HostID: id, ID: id, Name: name, Groups: []node.Group{g}, Interval: 60, Source: kind, Items: items}
	}
	d.hosts = []*node.Host{host("old-01", "旧机 01", node.TypeCollector, node.Group{ID: "22", Name: "旧固件"}), host("vps-01", "云主机 01", node.TypeAgent, node.Group{ID: "24", Name: "VPS"})}

	platform := httptest.NewTLSServer(d.platform)
	t.Cleanup(platform.Close)
	config, secrets, state := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(path string, v any) {
		raw, ok := v.([]byte)
		if !ok {
			raw, _ = json.Marshal(v)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profile := updater.Profile{CPU: "ARMv5TE", Bits: 32, Endian: "little", FloatABI: "soft", Kernel: "2.6.39", BusyBox: "1.18.5", Firmware: "DEMO-1.0"}
	sum := strings.Repeat("a", 64)
	write(filepath.Join(config, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: platform.Certificate().Raw}))
	write(filepath.Join(secrets, "updater"), []byte(updatertest.Token))
	write(filepath.Join(config, "operations.json"), obj{"updates": obj{"enabled": true, "api": platform.URL, "ca": "ca.pem"}, "diagnostics": []string{"disk-detail"}})
	write(filepath.Join(config, "releases.json"), obj{"releases": []obj{{"id": demoRelease, "component": updater.Collector, "version": "1.2.0", "sha256": sum, "note": "演示",
		"verified": []obj{{"level": "device", "source": "A-01", "profile": profile}}}}})
	free, yes, old := int64(50<<20), true, "1.1.0"
	d.platform.Devices["old-01"] = &updater.Device{NodeID: "old-01", Component: updater.Collector, Version: &old, Online: true, FreeBytes: &free, Power: "ok", Rollback: &yes, Profile: profile}
	d.platform.Releases[demoRelease] = &updater.Release{ID: demoRelease, Component: updater.Collector, Version: "1.2.0", SHA256: sum, Signature: "valid"}

	store, err := operations.OpenStore(state, func() time.Time { return e.now })
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Mkdir(filepath.Join(state, "audit"), 0o700)
	log, err := audit.Open(filepath.Join(state, "audit"), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	// 运维服务通过网络向身份服务核验每个请求，与部署时相同。
	self := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.h.ServeHTTP(w, r) }))
	t.Cleanup(self.Close)
	srv := &operations.Server{Auth: authz.NewClient(self.URL, 5*time.Second), Monitor: d, Store: store, Audit: log, Limit: ratelimit.New(60000, 10000),
		ConfigDir: config, CredentialsDir: secrets, Now: func() time.Time { return e.now }}
	d.service = httptest.NewServer(srv.Handler())
	t.Cleanup(d.service.Close)
	e.srv.Assist.OperationsURL = d.service.URL
	return d
}

// must 调用工具并要求成功。
func (d *desk) must(key, name string, args obj) obj {
	d.Helper()
	out, failure := d.tool(key, name, args)
	if failure != "" {
		d.Fatalf("%s: %s", name, failure)
	}
	return out
}

func (d *desk) names(key string) []string {
	_, body := d.rpc(key, "tools/list", nil)
	out := []string{}
	for _, x := range body["result"].(obj)["tools"].([]any) {
		out = append(out, x.(obj)["name"].(string))
	}
	return out
}

func TestToolsFollowScopes(t *testing.T) {
	d := setupDesk(t)
	groups := []string{"22", "24"}
	// 升级前的密钥：原有工具都在，新增的只有两个只读工具。
	before := []string{"get_overview", "list_devices", "get_history", "list_alerts", "list_groups", "create_install_command", "list_installs", "cancel_install", "list_pending_devices", "approve_device", "update_devices"}
	if got := d.names(newKey(t, d.admin, groups, "read", "install", "organize")); !slices.Equal(got, append(before, "get_device_status", "check_upgrade_readiness")) {
		t.Errorf("%v", got)
	}
	for scope, want := range map[string][]string{
		"diagnose": {"list_operations", "submit_operation", "submit_batch_operation", "get_task_status", "get_task_result", "cancel_task"},
		"upgrade":  {"check_upgrade_readiness", "request_upgrade", "get_task_status", "get_task_result", "cancel_task"},
		"audit":    {"get_audit_logs"},
	} {
		if got := d.names(newKey(t, d.admin, groups, scope)); !slices.Equal(got, want) {
			t.Errorf("%s: %v", scope, got)
		}
	}
	// 没有权限的工具不能靠直接调用绕过。
	read := newKey(t, d.admin, groups, "read")
	for _, name := range []string{"request_upgrade", "submit_operation", "submit_batch_operation", "cancel_task", "get_task_result", "get_audit_logs", "list_operations"} {
		if _, failure := d.tool(read, name, obj{}); !strings.Contains(failure, "没有相应权限") {
			t.Errorf("%s: %q", name, failure)
		}
	}
	// 任何密钥都没有审批与终端工具。
	all := d.names(newKey(t, d.admin, groups, "read", "install", "organize", "diagnose", "upgrade", "audit"))
	if len(all) != 21 || slices.ContainsFunc(all, func(n string) bool {
		return strings.Contains(n, "terminal") || strings.Contains(n, "shell") || strings.Contains(n, "exec") || n == "approve_upgrade" || n == "approve_task"
	}) {
		t.Errorf("%d %v", len(all), all)
	}
}

func TestDeviceStatusTools(t *testing.T) {
	d := setupDesk(t)
	key := newKey(t, d.admin, []string{"22", "24"}, "read")
	devices := d.must(key, "list_devices", obj{})["devices"].([]any)
	first, second := devices[0].(obj), devices[1].(obj)
	if first["terminal"] != "unknown" || first["upgrade"] != "ready" || first["probeVersion"] != nil || second["upgrade"] != "needs_migration" || first["deviceId"] != "old-01" || first["state"] != "offline" {
		t.Errorf("%v", devices)
	}
	d.platform.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Power = "low" })
	d.now = d.now.Add(time.Minute)
	for _, h := range d.hosts {
		for m, it := range h.Items {
			it.LastClock = d.now.Unix()
			h.Items[m] = it
		}
	}
	out := d.must(key, "check_upgrade_readiness", obj{})
	if fmt.Sprint(out["summary"]) != "map[blocked:1 needs_migration:1]" || out["total"] != 2.0 {
		t.Errorf("%v", out)
	}
	if row := out["devices"].([]any)[0].(obj); row["current_version"] != "1.1.0" || row["reasons"].([]any)[0].(obj)["code"] != "power_low" {
		t.Errorf("%v", row)
	}
	if rel := out["releases"].([]any)[0].(obj); rel["releaseId"] != demoRelease || rel["usable"] != true {
		t.Errorf("%v", rel)
	}
	d.platform.Change(func(p *updatertest.Platform) { p.Devices["old-01"].Power = "ok" })
	out = d.must(key, "check_upgrade_readiness", obj{"releaseId": demoRelease, "status": "ready", "limit": 1})
	if out["total"] != 2.0 || out["matched"] != 1.0 || out["summary"].(obj)["ready"] != 1.0 || out["devices"].([]any)[0].(obj)["device_id"] != "old-01" {
		t.Errorf("%v", out)
	}
	if out := d.must(key, "check_upgrade_readiness", obj{"group": "VPS"}); out["total"] != 1.0 {
		t.Errorf("%v", out)
	}
	if out := d.must(key, "check_upgrade_readiness", obj{"limit": 1}); out["nextOffset"] != 1.0 || d.must(key, "check_upgrade_readiness", obj{"limit": 1, "offset": 1})["nextOffset"] != nil {
		t.Errorf("分页: %v", out["nextOffset"])
	}
	// 更新平台停止时无法判断，不能说成可以升级。
	d.platform.Change(func(p *updatertest.Platform) { p.Down = true })
	if out := d.must(key, "check_upgrade_readiness", obj{"releaseId": demoRelease, "deviceIds": []string{"old-01"}}); fmt.Sprint(out["summary"]) != "map[unknown:1]" {
		t.Errorf("%v", out)
	}
	d.platform.Change(func(p *updatertest.Platform) { p.Down = false })
	if _, failure := d.tool(key, "get_device_status", obj{"deviceId": "../session"}); failure != "设备编号无效" {
		t.Errorf("%q", failure)
	}
	d.now = d.now.Add(time.Minute)
	one := d.must(key, "get_device_status", obj{"deviceId": "old-01"})
	if one["upgrade"].(obj)["confirmedVersion"] != "1.1.0" || one["terminal"].(obj)["state"] != "unknown" {
		t.Errorf("%v", one)
	}
	// 只授权了一个分组的密钥看不到其他设备。
	vps := newKey(t, d.admin, []string{"24"}, "read")
	if out := d.must(vps, "check_upgrade_readiness", obj{}); out["total"] != 1.0 || strings.Contains(fmt.Sprint(out["devices"]), "old-01") {
		t.Errorf("%v", out)
	}
	if _, failure := d.tool(vps, "check_upgrade_readiness", obj{"deviceIds": []string{"old-01"}}); !strings.Contains(failure, "不存在或无权访问") {
		t.Errorf("%q", failure)
	}
}

func TestUpgradeRequestNeedsPreviewAndApproval(t *testing.T) {
	d := setupDesk(t)
	key := newKey(t, d.admin, []string{"22", "24"}, "read", "upgrade")
	args := func(more obj) obj {
		out := obj{"releaseId": demoRelease, "deviceIds": []string{"old-01", "vps-01"}, "reason": "修复上报问题"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	seen := d.must(key, "request_upgrade", args(obj{"hours": 3, "batchSize": 2}))
	token, _ := seen["confirm"].(string)
	if seen["submitted"] != false || seen["count"] != 2.0 || fmt.Sprint(seen["summary"]) != "map[awaiting_approval:1 needs_migration:1]" || seen["impact"] == "" || token == "" || len(seen["devices"].([]any)) != 2 {
		t.Fatalf("%v", seen)
	}
	if none := d.must(key, "request_upgrade", obj{"releaseId": demoRelease, "deviceIds": []string{"vps-01"}}); none["confirm"] != nil || !strings.Contains(fmt.Sprint(none["next"]), "没有可以升级的设备") {
		t.Errorf("没有可升级的设备时不应引导提交: %v", none)
	}
	for _, name := range []string{"get_task_status", "get_task_result"} {
		if _, failure := d.tool(key, name, obj{"taskId": "../releases"}); failure != "任务编号无效" {
			t.Errorf("%s: %q", name, failure)
		}
	}
	if list := d.must(key, "get_task_status", obj{}); list["matched"] != 0.0 {
		t.Errorf("预览产生了任务: %v", list)
	}
	for name, c := range map[string]struct {
		args obj
		want string
	}{
		"换设备": {args(obj{"confirm": token, "deviceIds": []string{"old-01"}}), "与预检时不同"}, "没有原因": {args(obj{"confirm": token, "reason": ""}), "升级原因"},
		"改时间": {args(obj{"confirm": token, "hours": 5}), "重新预检"}, "伪造": {args(obj{"confirm": "e30"}), "预检时不同"}, "乱填": {args(obj{"confirm": "确认"}), "confirm 无效"},
		"夹带命令": {args(obj{"command": "reboot"}), "参数无效"}, "时间没有时区": {args(obj{"startsAt": "2027-01-15 02:00"}), "RFC 3339"}, "未批准的版本": {args(obj{"releaseId": "x"}), "已批准的版本"},
	} {
		if _, failure := d.tool(key, "request_upgrade", c.args); !strings.Contains(failure, c.want) {
			t.Errorf("%s: %q", name, failure)
		}
	}
	made := d.must(key, "request_upgrade", args(obj{"confirm": token}))
	id, _ := made["task_id"].(string)
	if made["submitted"] != true || made["finished"] != false || made["total"] != 2.0 || !strings.Contains(fmt.Sprint(made["next"]), "审批") || len(d.platform.Jobs) != 0 {
		t.Fatalf("%v", made)
	}
	if again := d.must(key, "request_upgrade", args(obj{"confirm": token})); again["task_id"] != id || again["repeated"] != true {
		t.Errorf("重复提交: %v", again)
	}
	result := d.must(key, "get_task_result", obj{"taskId": id})
	row := result["results"].([]any)[0].(obj)
	for _, field := range []string{"task_id", "device_id", "device_name", "operation", "status", "previous_version", "target_version", "observed_version", "started_at", "finished_at",
		"duration_ms", "error_code", "error_message", "audit_id", "stdout", "stderr", "exit_code"} {
		if _, ok := row[field]; !ok {
			t.Errorf("缺少字段 %s", field)
		}
	}
	if row["status"] != "awaiting_approval" || row["stdout"] != nil || row["exit_code"] != nil || result["total"] != 2.0 {
		t.Errorf("%v", row)
	}
	if out := d.must(key, "get_task_result", obj{"taskId": id, "status": "needs_migration"}); out["matched"] != 1.0 || out["total"] != 2.0 {
		t.Errorf("筛选后仍须说明全部设备: %v", out)
	}
	// 其他分组的密钥看不到，也不能取消；同一密钥可以取消。
	other := newKey(t, d.admin, []string{"24"}, "upgrade")
	if _, failure := d.tool(newKey(t, d.admin, []string{"24"}, "diagnose"), "get_task_result", obj{"taskId": "t20270115-00000000"}); !strings.Contains(failure, "不存在") {
		t.Errorf("%q", failure)
	}
	if out := d.must(other, "get_task_result", obj{"taskId": id}); out["total"] != 1.0 || strings.Contains(fmt.Sprint(out), "old-01") {
		t.Errorf("看到了其他分组的设备: %v", out)
	}
	if _, failure := d.tool(other, "cancel_task", obj{"taskId": id}); failure == "" {
		t.Error("其他密钥取消了任务")
	}
	if _, failure := d.tool(key, "cancel_task", obj{"taskId": "../devices"}); failure != "任务编号无效" {
		t.Errorf("%q", failure)
	}
	if out := d.must(key, "cancel_task", obj{"taskId": id}); out["canceled"] != 1.0 {
		t.Errorf("%v", out)
	}
	if out := d.must(key, "get_task_status", obj{"taskId": id}); out["finished"] != true || fmt.Sprint(out["summary"]) != "map[canceled:1 needs_migration:1]" {
		t.Errorf("%v", out)
	}
}

func TestDiagnosticTools(t *testing.T) {
	d := setupDesk(t)
	key := newKey(t, d.admin, []string{"22", "24"}, "diagnose")
	list := d.must(key, "list_operations", obj{})["operations"].([]any)
	if len(list) != 5 || list[4].(obj)["id"] != "disk-detail" {
		t.Errorf("%v", list)
	}
	out := d.must(key, "submit_operation", obj{"operation": "disk", "deviceId": "old-01"})
	row := out["results"].([]any)[0].(obj)
	if out["total"] != 1.0 || row["status"] != "succeeded" || row["result"].(obj)["disk_pct"] != 42.0 || row["stdout"] != nil {
		t.Errorf("%v", out)
	}
	batch := obj{"operation": "disk", "deviceIds": []string{"old-01", "vps-01"}}
	seen := d.must(key, "submit_batch_operation", batch)
	if seen["submitted"] != false || seen["count"] != 2.0 || seen["impact"] == "" || len(seen["devices"].([]any)) != 2 {
		t.Fatalf("%v", seen)
	}
	batch["confirm"] = "0000"
	if _, failure := d.tool(key, "submit_batch_operation", batch); !strings.Contains(failure, "先预览") {
		t.Errorf("%q", failure)
	}
	batch["confirm"], batch["requestId"] = seen["confirm"], "r-1"
	made := d.must(key, "submit_batch_operation", batch)
	if made["submitted"] != true || made["total"] != 2.0 || d.must(key, "submit_batch_operation", batch)["task_id"] != made["task_id"] {
		t.Errorf("%v", made)
	}
	for name, args := range map[string]obj{"命令": {"operation": "id; reboot", "deviceId": "old-01"}, "未批准": {"operation": "unapproved", "deviceId": "old-01"}, "参数": {"operation": "disk", "deviceId": "old-01", "path": "/"}} {
		if out, failure := d.tool(key, "submit_operation", args); failure == "" {
			t.Errorf("%s: %v", name, out)
		}
	}
	if _, failure := d.tool(newKey(t, d.admin, []string{"24"}, "diagnose"), "submit_operation", obj{"operation": "disk", "deviceId": "old-01"}); !strings.Contains(failure, "无权访问") {
		t.Errorf("跨组: %q", failure)
	}
	// 审计摘要只含所选分组，操作者写明密钥名称。
	logs := d.must(newKey(t, d.admin, []string{"22", "24"}, "audit"), "get_audit_logs", obj{"limit": 5})
	if first := logs["items"].([]any)[0].(obj); first["event"] != "diagnostic.run" || first["actor"] != "AI:助手" || first["auditId"] == "" {
		t.Errorf("%v", logs)
	}
	if logs := d.must(newKey(t, d.admin, []string{"24"}, "audit"), "get_audit_logs", obj{}); strings.Contains(fmt.Sprint(logs), "old-01") {
		t.Errorf("%v", logs)
	}
}

// 运维服务停止或没有响应时，监控工具照常使用。
func TestMonitoringToolsSurviveOutage(t *testing.T) {
	d := setupDesk(t)
	key := newKey(t, d.admin, []string{"22", "24"}, "read", "diagnose", "upgrade")
	check := func(reason string) {
		t.Helper()
		if out := d.must(key, "list_devices", obj{}); out["count"] != 2.0 || out["devices"].([]any)[0].(obj)["upgrade"] != "unknown" {
			t.Errorf("%s: %v", reason, out)
		}
		if out := d.must(key, "get_device_status", obj{"deviceId": "old-01"}); out["state"] != "offline" && out["upgrade"].(obj)["state"] != "unknown" {
			t.Errorf("%s: %v", reason, out)
		}
		d.must(key, "get_overview", obj{})
	}
	hang := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer slow.Close()
	defer close(hang)
	defer func(v time.Duration) { extraTimeout = v }(extraTimeout)
	extraTimeout = 50 * time.Millisecond
	d.srv.Assist.OperationsURL = slow.URL
	started := time.Now()
	check("没有响应")
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("拖慢了监控工具: %s", took)
	}
	d.srv.Assist.OperationsURL = d.service.URL
	d.service.Close()
	check("已停止")
	for name, args := range map[string]obj{"check_upgrade_readiness": {}, "submit_operation": {"operation": "disk", "deviceId": "old-01"}, "get_task_status": {}} {
		if _, failure := d.tool(key, name, args); !strings.Contains(failure, "监控不受影响") {
			t.Errorf("%s: %q", name, failure)
		}
	}
	d.srv.Assist.OperationsURL = ""
	check("没有启用")
	if _, failure := d.tool(key, "list_operations", obj{}); failure != "没有启用运维服务" {
		t.Errorf("%q", failure)
	}
}
