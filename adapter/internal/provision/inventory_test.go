package provision

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleInventory() *Inventory {
	now := time.Unix(1_800_000_000, 0).UTC()
	return &Inventory{TakenAt: now,
		Devices: map[string]DeviceEntry{
			"old-01": {HostID: "1", Name: "旧机", Status: "0", Groups: []string{"旧固件"}, Templates: []string{"采集器"}, Tags: []string{"gateway=gw-01"}, LastReport: now.Unix() - 30, Interval: 60},
			"off-01": {HostID: "2", Name: "失联", Status: "0", Groups: []string{"VPS"}, LastReport: now.Unix() - 86400, Interval: 60},
		},
		Rules:   map[string]string{"触发器 采集器 / 设备失联": "aa"},
		Rights:  map[string][]string{"角色 面板 访客": {"允许 host.get", "类型 1"}},
		Keys:    map[string][]string{"密钥 k1": {"分组 24", "权限 read"}},
		Gateway: map[string]string{"old-01": "bb"},
		History: []Sample{{"10", 0, 100, "1.5"}},
	}
}

func TestCompare(t *testing.T) {
	copyOf := func(edit func(*Inventory)) *Inventory {
		raw, _ := json.Marshal(sampleInventory())
		var c Inventory
		_ = json.Unmarshal(raw, &c)
		d := c.Devices["old-01"]
		d.LastReport += 300 // 升级后继续上报
		c.Devices["old-01"] = d
		if edit != nil {
			edit(&c)
		}
		return &c
	}
	device := func(c *Inventory, id string, edit func(*DeviceEntry)) {
		d := c.Devices[id]
		edit(&d)
		c.Devices[id] = d
	}
	for _, c := range []struct {
		name, want string
		edit       func(*Inventory)
	}{
		{"没有变化", "", nil},
		{"只新增设备与规则", "", func(c *Inventory) {
			c.Devices["new-01"] = DeviceEntry{HostID: "9"}
			c.Rules["触发器 新"] = "x"
			c.Gateway["new-01"] = "y"
		}},
		{"丢失", "设备丢失：off-01", func(c *Inventory) { delete(c.Devices, "off-01") }},
		{"重建", "设备被重建", func(c *Inventory) { device(c, "off-01", func(d *DeviceEntry) { d.HostID = "7" }) }},
		{"改名", "设备信息变化：off-01", func(c *Inventory) { device(c, "off-01", func(d *DeviceEntry) { d.Name = "x" }) }},
		{"换组", "设备信息变化：off-01", func(c *Inventory) { device(c, "off-01", func(d *DeviceEntry) { d.Groups = []string{"旧固件"} }) }},
		{"时间倒退", "最近上报时间倒退", func(c *Inventory) { device(c, "off-01", func(d *DeviceEntry) { d.LastReport = 1 }) }},
		{"停止上报", "还没有收到新上报的设备：1 台", func(c *Inventory) { device(c, "old-01", func(d *DeviceEntry) { d.LastReport -= 300 }) }},
		{"规则变化", "告警规则变化", func(c *Inventory) { c.Rules["触发器 采集器 / 设备失联"] = "zz" }},
		{"规则丢失", "告警规则丢失", func(c *Inventory) { c.Rules = nil }},
		{"权限扩大", "权限扩大或变化：角色 面板 访客，新增 允许 host.update", func(c *Inventory) {
			c.Rights["角色 面板 访客"] = append(c.Rights["角色 面板 访客"], "允许 host.update")
		}},
		{"新增账号", "权限扩大：新增了 账号 x", func(c *Inventory) { c.Rights["账号 x"] = nil }},
		{"密钥扩大", "密钥扩大或变化：密钥 k1，新增 权限 upgrade", func(c *Inventory) { c.Keys["密钥 k1"] = append(c.Keys["密钥 k1"], "权限 upgrade") }},
		{"密钥丢失", "密钥丢失：密钥 k1", func(c *Inventory) { delete(c.Keys, "密钥 k1") }},
		{"登记丢失", "网关登记丢失", func(c *Inventory) { c.Gateway = nil }},
		{"历史丢失", "历史抽样有 1 点", func(c *Inventory) { c.History = nil }},
		{"历史数值不同", "历史抽样有 1 点", func(c *Inventory) { c.History[0].Value = "2" }},
	} {
		got := strings.Join(Compare(sampleInventory(), copyOf(c.edit)), "\n")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

func TestSummaryHasNoDeviceNames(t *testing.T) {
	if s := sampleInventory().Summary(); strings.Contains(s, "old-01") || strings.Contains(s, "旧机") || !strings.Contains(s, "主机 2 台") {
		t.Error(s)
	}
}
