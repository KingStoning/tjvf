package node

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExtraReadings(t *testing.T) {
	h := host(ago(30 * time.Second))
	set := func(m Metric, v string, age time.Duration) {
		h.Items[m] = Item{LastClock: ago(age), LastValue: v, Supported: true}
	}
	set(Load1, "0.426", 30*time.Second)
	set(SwapPct, "0", 30*time.Second)
	set(Procs, "143", 30*time.Second)
	set(TCPConns, "0", 30*time.Second)
	set(Temp, "300", 30*time.Second) // 传感器读数不合理
	set(CPUCores, "4", 90*time.Minute)
	set(MemTotal, "0", 90*time.Minute)
	set(Load5, "0.3", 10*time.Minute) // 已不再更新
	h.Items[UDPConns] = Item{Supported: true}
	n := h.View(now, Upstream{})
	if *n.Load1 != 0.43 || *n.SwapPct != 0 || *n.ProcessCount != 143 || *n.TCPConns != 0 || *n.CPUCores != 4 {
		t.Errorf("%+v", n.Extra)
	}
	if n.TempC != nil || n.MemTotalBytes != nil || n.Load5 != nil || n.UDPConns != nil || n.DiskTotalBytes != nil {
		t.Errorf("无效、过期或没有的数据应为空：%+v", n.Extra)
	}
	for _, c := range []string{"load", "swap", "procs", "conns", "temp"} {
		if !slices.Contains(n.Capabilities, c) {
			t.Errorf("缺少能力 %s", c)
		}
	}
}

// 旧版采集程序没有这些项目：字段存在且为 null，不是 0，也不出现在能力中。
func TestOldProbesReportNullExtras(t *testing.T) {
	h := host(ago(30 * time.Second))
	h.Items[Load1] = Item{Supported: true} // 模板已有监控项，但设备从未提供
	raw, _ := json.Marshal(h.View(now, Upstream{}))
	for _, field := range []string{"load1", "swapPct", "processCount", "tcpConns", "udpConns", "tempC", "cpuCores", "memTotalBytes", "diskTotalBytes", "monthRxBytes"} {
		if !strings.Contains(string(raw), `"`+field+`":null`) {
			t.Errorf("%s 应为 null", field)
		}
	}
	if strings.Contains(string(raw), `"load"`) {
		t.Error("没有数据的项目不应列为能力")
	}
}
