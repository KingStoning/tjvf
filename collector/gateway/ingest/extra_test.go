package ingest

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

const (
	runA = "run=00000000000000aa"
	runB = "run=00000000000000bb"
)

// pending 返回尚未写入的附加指标。
func (e *env) pending() map[string]string {
	known, got := map[string]bool{}, map[string]string{}
	for _, item := range extraItems {
		known[item.key] = true
	}
	for _, v := range e.g.devices["old-01"].pending {
		if known[v.Key] {
			got[v.Key] = v.Value
		}
	}
	return got
}

func TestExtraMetrics(t *testing.T) {
	const all = runA + " load1=0.20 load5=1.05 load15=12.34 swap=25.00 temp=45.6 procs=303 tcp=7 udp=0 cores=2 mem=2097152 disk=8796093022208"
	full := map[string]string{"lm.load1": "0.20", "lm.load5": "1.05", "lm.load15": "12.34", "lm.swap.pct": "25.00", "lm.temp": "45.6",
		"lm.procs": "303", "lm.tcp": "7", "lm.udp": "0", "lm.cpu.cores": "2", "lm.mem.total": "2097152", "lm.disk.total": "8796093022208"}
	none := map[string]string{}
	for _, c := range []struct {
		name string
		m    sent
		want map[string]string
	}{
		{"旧采集器没有这个请求头", sent{}, none},
		{"全部指标", sent{extra: all}, full},
		{"读不到的项不出现", sent{extra: runA + " tcp=3"}, map[string]string{"lm.tcp": "3"}},
		{"不认识的名称忽略", sent{extra: "gpu=3.5 procs=9"}, map[string]string{"lm.procs": "9"}},
		{"单项超出范围只丢弃该项", sent{extra: "swap=100.01 temp=0.0 load1=999999.0 cores=0 mem=0 disk=99999999999999999999 procs=9"}, map[string]string{"lm.procs": "9"}},
		{"单项格式不符只丢弃该项", sent{extra: "swap=25 procs=1.5 tcp=1e3 udp=0x1 load1=nan mem=inf temp=45.6"}, map[string]string{"lm.temp": "45.6"}},
		{"签名不符", sent{extra: all, extraSig: strings.Repeat("0", 64)}, none},
		{"套用版本请求头的签名", sent{extra: all, nonce: "00000000000000f1", extraSig: sign([]byte(strings.Repeat("a", 32)), "litemon-probe-v1", "old-01", "00000000000000f1", all)}, none},
		{"名称重复", sent{extra: "procs=1 procs=2"}, none},
		{"含换行、引号等字符", sent{extra: "procs=1 tcp=\"}"}, none},
		{"过长", sent{extra: strings.TrimSpace(strings.Repeat("aaaaaaaaaaaaaaaa=1 ", 30))}, none},
	} {
		e := setup(t)
		c.m.body = body(bootA, 100, "")
		if code, _ := e.post(c.m); code != 200 {
			t.Fatalf("%s: %d", c.name, code)
		}
		if got := e.pending(); !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// 附加指标按采样时间记录；数据盘总量不能让尚未送达的磁盘采样被误认为已经更新。
func TestExtraDoesNotDisplacePendingDiskSample(t *testing.T) {
	e := setup(t)
	e.z.down = true
	e.post(sent{body: body(bootA, 100, disk(1, "96.00")), extra: runA + " disk=1000"})
	e.g.flush(t.Context())
	e.now = e.now.Add(time.Minute)
	b := strings.Replace(body(bootA, 160, ""), `"age":0`, `"age":30`, 1)
	if code, _ := e.post(sent{body: b, extra: runA + " disk=1000 tcp=1"}); code != 200 {
		t.Fatal(code)
	}
	e.z.down = false
	e.g.flush(t.Context())
	if e.z.count("lm.disk.pct") != 1 || e.z.count("lm.disk.total") != 1 {
		t.Errorf("%+v", e.z.sent)
	}
	for _, v := range e.z.sent[0] {
		if v.Key == "lm.tcp" && v.Clock != e.now.Unix()-30 {
			t.Errorf("sample time not honoured: %+v", v)
		}
	}
}

func (e *env) expect(name string, want int, uptime int64, extra string) {
	e.Helper()
	if code, _ := e.post(sent{body: body("", uptime, ""), extra: extra}); code != want {
		e.Errorf("%s: %d, want %d", name, code, want)
	}
}

// 同一台设备上运行了两份：后启动的接替，先启动的被拒绝；后启动的停止后，先启动的恢复。
func TestSecondInstanceTakesOver(t *testing.T) {
	e := setup(t)
	e.expect("first", 200, 1000, runA)
	e.now = e.now.Add(30 * time.Second)
	e.expect("second starts", 200, 1030, runB)
	for i := range 5 {
		e.now = e.now.Add(30 * time.Second)
		e.expect("first keeps running", 412, int64(1060+60*i), runA)
		e.now = e.now.Add(30 * time.Second)
		e.expect("second keeps running", 200, int64(1090+60*i), runB)
	}
	e.now = e.now.Add(4 * time.Minute)
	e.expect("second is gone", 200, 1600, runA)
	e.now = e.now.Add(time.Minute)
	e.expect("first continues", 200, 1660, runA)
	e.expect("restart", 200, 1661, "run=00000000000000cc")
	e.expect("downgrade to a collector without run id", 200, 1662, "")
	for i := range 3 * maxFormerRuns {
		e.now = e.now.Add(time.Minute)
		e.expect("many restarts", 200, int64(1722+60*i), fmt.Sprintf("run=%016x", 0x1000+i))
	}
	if n := len(e.g.devices["old-01"].former); n > maxFormerRuns {
		t.Errorf("former runs kept: %d", n)
	}
}

// PS5 休眠时运行时间不增加。同一个程序醒来后不是另一台设备。
func TestResumeAfterSleepIsNotAClone(t *testing.T) {
	e := setup(t)
	e.expect("before sleep", 200, 5000, runA)
	e.now = e.now.Add(150 * time.Second)
	e.expect("awake, uptime stood still", 200, 5010, runA)
	e.now = e.now.Add(time.Minute)
	e.expect("clone of the configuration", 412, 90000, runB)
	e.expect("still accepted", 200, 5070, runA)
	// 没有运行标识的旧采集器仍按运行时间判断。
	e.now = e.now.Add(150 * time.Second)
	e.expect("old collector", 412, 5080, "")
}

func TestRepeatedProblemsAreNotLoggedEveryMinute(t *testing.T) {
	e := setup(t)
	e.expect("original", 200, 5000, "")
	e.now = e.now.Add(time.Minute)
	e.expect("clone", 412, 90000, "")
	first := e.g.devices["old-01"].notedAt
	for i := range 10 {
		e.now = e.now.Add(time.Minute)
		e.expect("original", 200, int64(5120+60*i), "")
		e.expect("clone", 412, 90000, "")
	}
	if at := e.g.devices["old-01"].notedAt; !at.Equal(first) {
		t.Errorf("logged again after %s", at.Sub(first))
	}
	e.now = e.now.Add(noteEvery)
	e.expect("original", 200, 9360, "")
	e.expect("clone", 412, 90000, "")
	if at := e.g.devices["old-01"].notedAt; !at.Equal(e.now) {
		t.Error("a persistent problem must be logged again eventually")
	}
}
