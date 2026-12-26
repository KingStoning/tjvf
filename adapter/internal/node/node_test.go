package node

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)

func ago(d time.Duration) int64 { return now.Add(-d).Unix() }

func host(seen int64) *Host {
	item := func(v string) Item { return Item{LastClock: seen, LastValue: v, Supported: true} }
	return &Host{ID: "demo-01", Name: "旧机 01", Interval: 60, Groups: []Group{{"1", "旧固件"}}, Items: map[Metric]Item{
		Heartbeat: item("1"), CPUPct: item("11.2"), MemPct: item("56.8"), MemEstimated: item("1"),
		NetRx: item("82400"), NetTx: item("9600"), Uptime: item("86400"), DiskPct: {}, DiskStateM: {},
	}}
}

func TestStateBoundaries(t *testing.T) {
	cases := []struct {
		age  time.Duration
		up   Upstream
		want State
	}{
		{0, Upstream{}, Online},
		{120 * time.Second, Upstream{}, Online},
		{121 * time.Second, Upstream{}, Delayed},
		{180 * time.Second, Upstream{}, Delayed},
		{181 * time.Second, Upstream{}, Offline},
		{72 * time.Hour, Upstream{}, Offline},
		{30 * time.Second, Upstream{GatewayDown: true}, Online}, // 网关刚断，设备数据仍新鲜
		{150 * time.Second, Upstream{GatewayDown: true}, SourceError},
		{10 * time.Minute, Upstream{GatewayDown: true}, SourceError},
		{10 * time.Minute, Upstream{CenterDown: true}, SourceError},
		{0, Upstream{APIDown: true}, SourceError},
	}
	for _, tc := range cases {
		if got := host(ago(tc.age)).StateAt(now, tc.up); got != tc.want {
			t.Errorf("age=%v up=%+v: got %s, want %s", tc.age, tc.up, got, tc.want)
		}
	}
}

func TestNeverReportedIsPendingEvenWhenUpstreamFails(t *testing.T) {
	for _, up := range []Upstream{{}, {GatewayDown: true}, {CenterDown: true}, {APIDown: true}} {
		if got := host(0).StateAt(now, up); got != Pending {
			t.Errorf("%+v: got %s", up, got)
		}
	}
}

func TestLongLostHostUsesArchivedReport(t *testing.T) {
	h := host(0)
	h.ArchivedReport = ago(30 * 24 * time.Hour)
	n := h.View(now, Upstream{})
	if n.State != Offline || n.AsOf == nil || n.AsOf.Unix() != h.ArchivedReport {
		t.Fatalf("got %s asOf=%v", n.State, n.AsOf)
	}
}

func TestCustomInterval(t *testing.T) {
	h := host(ago(9 * time.Minute))
	h.Interval = 300
	if got := h.StateAt(now, Upstream{}); got != Online {
		t.Fatalf("got %s", got)
	}
}

func TestMatchesSpecMockShape(t *testing.T) {
	n := host(now.Unix()).View(now, Upstream{})
	raw, _ := json.Marshal(n)
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	want := map[string]any{"id": "demo-01", "name": "旧机 01", "state": "online", "intervalSec": 60.0,
		"asOf": "2026-12-24T01:00:00Z", "cpuPct": 11.2, "memPct": 56.8, "memEstimated": true, "diskPct": nil,
		"rxBps": 82400.0, "txBps": 9600.0, "uptimeSec": 86400.0}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("%s: got %v, want %v", k, g, v)
		}
	}
}

func TestOfflineHidesMetricsAndSourceErrorKeepsThem(t *testing.T) {
	off := host(ago(time.Hour)).View(now, Upstream{})
	if off.CPUPct != nil || off.MemPct != nil || off.RxBps != nil || off.UptimeSec != nil || off.Stale {
		t.Errorf("offline must not show old values: %+v", off)
	}
	src := host(ago(time.Hour)).View(now, Upstream{APIDown: true})
	if src.CPUPct == nil || *src.CPUPct != 11.2 || !src.Stale || src.AsOf == nil {
		t.Errorf("source error must keep stamped old values: %+v", src)
	}
}

func TestExpiredUnsupportedAndInvalidValuesAreUnknown(t *testing.T) {
	h := host(now.Unix())
	h.Items[CPUPct] = Item{LastClock: ago(4 * time.Minute), LastValue: "50", Supported: true}
	h.Items[MemPct] = Item{LastClock: now.Unix(), LastValue: "50", Supported: false}
	h.Items[NetRx] = Item{LastClock: now.Unix(), LastValue: "-1", Supported: true}
	h.Items[NetTx] = Item{LastClock: now.Unix(), LastValue: "NaN", Supported: true}
	n := h.View(now, Upstream{})
	if n.CPUPct != nil || n.MemPct != nil || n.RxBps != nil || n.TxBps != nil || n.MemEstimated {
		t.Fatalf("got %+v", n)
	}
}

func TestDiskStates(t *testing.T) {
	disk := func(state string, stateAge time.Duration) Node {
		h := host(now.Unix())
		h.Items[DiskPct] = Item{LastClock: ago(10 * time.Minute), LastValue: "97.1", Supported: true, Interval: 300}
		h.Items[DiskStateM] = Item{LastClock: ago(stateAge), LastValue: state, Supported: true}
		return h.View(now, Upstream{})
	}
	if n := disk("0", 50*time.Minute); n.DiskState != "ok" || n.DiskPct == nil {
		t.Errorf("slow disk metrics must stay valid between samples: %+v", n)
	}
	if n := disk("1", time.Minute); n.DiskState != "readonly" || n.DiskPct == nil {
		t.Errorf("read-only keeps usage: %+v", n)
	}
	if n := disk("2", time.Minute); n.DiskState != "missing" || n.DiskPct != nil {
		t.Errorf("missing mount must not show usage: %+v", n)
	}
}

func TestReachabilityOnly(t *testing.T) {
	h := func(v string, age time.Duration) *Host {
		return &Host{ID: "p", Interval: 60, Items: map[Metric]Item{ReachableM: {LastClock: ago(age), LastValue: v, Supported: true}}}
	}
	if n := h("1", 0).View(now, Upstream{}); n.State != Reachable || n.CPUPct != nil || n.Capabilities[0] != "reachability" {
		t.Errorf("got %+v", n)
	}
	if s := h("0", 0).StateAt(now, Upstream{}); s != Offline {
		t.Errorf("unreachable: %s", s)
	}
	if s := h("1", time.Hour).StateAt(now, Upstream{}); s != SourceError {
		t.Errorf("stale check: %s", s)
	}
}

func TestPagingIsStableAndComplete(t *testing.T) {
	rank := map[string]int{"1": 0, "2": 1}
	var nodes []Node
	for i := range 100 {
		g := Group{"1", "旧固件"}
		if i%3 == 0 {
			g = Group{"2", "VPS"}
		}
		nodes = append(nodes, Node{ID: fmt.Sprintf("n%03d", i), Name: fmt.Sprintf("旧机 %d", i%50), Groups: []Group{g}})
	}
	Sort(nodes, rank)
	seen, cursor := map[string]bool{}, ""
	for pages := 0; ; pages++ {
		page, next, err := Page(nodes, rank, cursor, 7)
		if err != nil || pages > 20 {
			t.Fatal(err, pages)
		}
		for _, n := range page {
			if seen[n.ID] {
				t.Fatalf("duplicate %s", n.ID)
			}
			seen[n.ID] = true
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != 100 {
		t.Fatalf("saw %d nodes", len(seen))
	}
	if naturalCompare("旧机 2", "旧机 10") >= 0 || naturalCompare("旧机 02", "旧机 2") != 0 {
		t.Error("natural order broken")
	}
	for _, bad := range []string{"%%%", "e30", "bm90LWpzb24"} {
		if _, _, err := Page(nodes, rank, bad, 7); err != ErrBadCursor {
			t.Errorf("cursor %q: %v", bad, err)
		}
	}
}

// 名称只有大小写不同时也要有一致的先后，否则翻页会遗漏或重复。
func TestNaturalCompareIsConsistentAcrossCase(t *testing.T) {
	names := []string{"HK-1", "hk-2", "Hk-10", "ab", "aC", "Ab", "Az", "B1"}
	for _, a := range names {
		for _, b := range names {
			if naturalCompare(a, b) != -naturalCompare(b, a) {
				t.Errorf("%q %q 正反不一致", a, b)
			}
			for _, c := range names {
				if naturalCompare(a, b) <= 0 && naturalCompare(b, c) <= 0 && naturalCompare(a, c) > 0 {
					t.Errorf("%q %q %q 不满足传递性", a, b, c)
				}
			}
		}
	}
	if naturalCompare("HK-2", "hk-1") <= 0 || naturalCompare("Ab", "aC") >= 0 {
		t.Error("大小写不同时没有比较后面的内容")
	}
}
