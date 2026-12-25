package node

import (
	"testing"
	"time"
)

func TestProbe(t *testing.T) {
	const boot = "0123456789abcdef0123456789abcdef"
	at := func(d time.Duration, v string) Item {
		return Item{LastClock: ago(d), LastValue: v, Supported: true}
	}
	h := host(ago(10 * time.Second))
	h.Source = TypeCollector
	if p := h.Probe(); p != (Probe{Type: "collector"}) || !p.Local() || h.Boot() != "" || h.View(now, Upstream{}).ProbeVersion != nil {
		t.Errorf("旧采集器的版本应为未知: %+v", p)
	}
	h.Items[ProbeInfo], h.Items[BootID] = at(time.Minute, "1.2.0 armv5te-soft 2.6.39 armv5tejl"), at(time.Minute, boot)
	if p := h.Probe(); p.Version != "1.2.0" || p.ABI != "armv5te-soft" || p.Kernel != "2.6.39" || p.Machine != "armv5tejl" || p.SeenAt.Unix() != ago(time.Minute) || h.Boot() != boot {
		t.Errorf("%+v", p)
	}
	if n := h.View(now, Upstream{}); n.Probe != "collector" || *n.ProbeVersion != "1.2.0" {
		t.Errorf("%+v", n)
	}
	// 设备仍在上报，但版本三小时没有更新：已换回旧采集器，不能继续显示原来的版本。
	h.Items[ProbeInfo] = at(3*time.Hour, "1.2.0 armv5te-soft 2.6.39 armv5tejl")
	if p := h.Probe(); p.Version != "" {
		t.Errorf("过时的版本: %+v", p)
	}
	// 设备失联后保留最后已知的版本。
	lost := host(ago(72 * time.Hour))
	lost.Source, lost.Items[ProbeInfo] = TypeCollector, at(72*time.Hour+time.Minute, "1.2.0 aarch64 - aarch64")
	if p := lost.Probe(); p.Version != "1.2.0" || p.Kernel != "" {
		t.Errorf("%+v", p)
	}
	h.Items[ProbeInfo] = at(0, "1.2.0")
	if p := h.Probe(); p.Version != "" {
		t.Errorf("格式不符: %+v", p)
	}

	a := host(ago(10 * time.Second))
	a.Source = TypeAgent
	a.Items[ProbeVersion], a.Items[ProbeOS], a.Items[ProbeArch] = at(time.Minute, "7.0.33"), at(time.Hour, "Ubuntu 24.04 LTS"), at(time.Hour, "x86_64")
	if p := a.Probe(); p.Type != "agent" || p.Version != "7.0.33" || p.OS != "Ubuntu 24.04 LTS" || p.Machine != "x86_64" {
		t.Errorf("%+v", p)
	}
	a.Items[ProbeVariant] = at(time.Hour, "2")
	if p := a.Probe(); p.Type != "agent2" {
		t.Errorf("%+v", p)
	}
	for _, s := range []string{TypeSNMP, TypePing, ""} {
		if (Probe{Type: s}).Local() {
			t.Errorf("%q 不应视为本地探针", s)
		}
	}
}

func TestNormalizeBoot(t *testing.T) {
	for in, want := range map[string]string{
		" CD4D2DF9-d8de-47cb-b10c-48a668c9827c\n": "cd4d2df9d8de47cbb10c48a668c9827c", "": "", "cd4d2df9": "", "zz4d2df9-d8de-47cb-b10c-48a668c9827c": "",
	} {
		if got := NormalizeBoot(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestAddress(t *testing.T) {
	item := func(v string, supported bool) map[Metric]Item {
		return map[Metric]Item{SrcIP: {LastValue: v, Supported: supported, LastClock: 1}}
	}
	for name, c := range map[string]struct {
		h        *Host
		wantIP   string
		wantHand bool
	}{
		"手动优先":     {&Host{ManualIP: "203.0.113.9", ObservedIP: "198.51.100.7", Items: item("192.0.2.1", true)}, "203.0.113.9", true},
		"实时来源地址":   {&Host{ObservedIP: "198.51.100.7", Items: item("192.0.2.1", true)}, "192.0.2.1", false},
		"来源项不受支持":  {&Host{ObservedIP: "198.51.100.7", Items: item("192.0.2.1", false)}, "198.51.100.7", false},
		"仅自动记录":    {&Host{ObservedIP: "198.51.100.7", Items: map[Metric]Item{}}, "198.51.100.7", false},
		"失联前的来源地址": {&Host{ArchivedIP: "192.0.2.7", ObservedIP: "198.51.100.7", Items: item("", true)}, "192.0.2.7", false},
		"全部未知":     {&Host{Items: map[Metric]Item{}}, "", false},
		"来源项为空":    {&Host{ObservedIP: "198.51.100.7", Items: item("  ", true)}, "198.51.100.7", false},
	} {
		ip, manual := c.h.Address()
		if ip != c.wantIP || manual != c.wantHand {
			t.Errorf("%s: %q,%v want %q,%v", name, ip, manual, c.wantIP, c.wantHand)
		}
	}
}
