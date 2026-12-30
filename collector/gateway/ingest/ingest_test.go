package ingest

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/collector/gateway/registry"
	"github.com/KingStoning/tjvf/collector/gateway/trapper"
)

type fakeSender struct {
	sent       [][]trapper.Value
	registered []string
	down       bool
	unknown    map[string]bool
	during     func() // 发送期间触发的动作
}

func (f *fakeSender) Send(_ context.Context, v []trapper.Value) (int, error) {
	if f.down {
		return 0, errors.New("connection refused")
	}
	if f.during != nil {
		f.during()
		f.during = nil
	}
	if f.unknown[v[0].Host] {
		return len(v), nil
	}
	f.sent = append(f.sent, v)
	return 0, nil
}

func (f *fakeSender) Register(_ context.Context, host, _ string) error {
	f.registered = append(f.registered, host)
	return nil
}

func (f *fakeSender) count(key string) (n int) {
	for _, batch := range f.sent {
		for _, v := range batch {
			if v.Key == key {
				n++
			}
		}
	}
	return n
}

type env struct {
	*testing.T
	g    *Gateway
	z    *fakeSender
	now  time.Time
	n    int
	keyA []byte
}

const (
	bootA = "0123456789abcdef0123456789abcdef"
	bootB = "ffffffffffffffffffffffffffffffff"
)

func setup(t *testing.T) *env {
	e := &env{T: t, z: &fakeSender{unknown: map[string]bool{}}, now: time.Unix(1_800_000_000, 0), keyA: []byte(strings.Repeat("a", 32))}
	path := filepath.Join(t.TempDir(), "registry.json")
	body := fmt.Sprintf(`{"devices":[
		{"id":"old-01","key":"%s","networks":["192.0.2.0/24"]},
		{"id":"old-02","key":"%s","enabled":false}]}`, hex.EncodeToString(e.keyA), strings.Repeat("bb", 32))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := registry.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	e.g = New("gw-01", reg, e.z)
	e.g.now = func() time.Time { return e.now }
	e.g.started = e.now.Add(-time.Hour)
	return e
}

type sent struct {
	id, body, nonce, from string
	key                   []byte
	at                    time.Time
	sig                   string
	probe, probeSig       string
	extra, extraSig       string
}

func (e *env) post(m sent) (int, http.Header) {
	e.Helper()
	if m.id == "" {
		m.id = "old-01"
	}
	if m.key == nil {
		m.key = e.keyA
	}
	if m.nonce == "" {
		e.n++
		m.nonce = fmt.Sprintf("%016x", e.n)
	}
	if m.at.IsZero() {
		m.at = e.now
	}
	if m.from == "" {
		m.from = "192.0.2.7:40000"
	}
	when := strconv.FormatInt(m.at.Unix(), 10)
	if m.sig == "" {
		m.sig = sign(m.key, "litemon-report-v1", m.id, when, m.nonce, m.body)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/report", strings.NewReader(m.body))
	r.RemoteAddr = m.from
	r.Header.Set("X-Litemon-Device", m.id)
	r.Header.Set("X-Litemon-Time", when)
	r.Header.Set("X-Litemon-Nonce", m.nonce)
	r.Header.Set("X-Litemon-Signature", m.sig)
	if m.probe != "" {
		if m.probeSig == "" {
			m.probeSig = sign(m.key, "litemon-probe-v1", m.id, m.nonce, m.probe)
		}
		r.Header.Set("X-Litemon-Probe", m.probe)
		r.Header.Set("X-Litemon-Probe-Signature", m.probeSig)
	}
	if m.extra != "" {
		if m.extraSig == "" {
			m.extraSig = sign(m.key, "litemon-extra-v1", m.id, m.nonce, m.extra)
		}
		r.Header.Set("X-Litemon-Extra", m.extra)
		r.Header.Set("X-Litemon-Extra-Signature", m.extraSig)
	}
	w := httptest.NewRecorder()
	e.g.Handler().ServeHTTP(w, r)
	return w.Code, w.Header()
}

func body(boot string, uptime int64, extra string) string {
	return fmt.Sprintf(`{"v":1,"boot":%q,"age":0,"uptime":%d,"cpu":11.20,"mem":56.80,"memEstimated":true,"rx":82400,"tx":9600%s}`, boot, uptime, extra)
}

func disk(n int, pct string) string {
	return fmt.Sprintf(`,"disk":{"n":%d,"mount":"/data","state":0,"pct":%s,"avail":1024}`, n, pct)
}

func TestAcceptedReportReachesZabbix(t *testing.T) {
	e := setup(t)
	code, h := e.post(sent{body: body(bootA, 100, disk(1, "42.10")), nonce: "00000000000000aa"})
	if code != 200 {
		t.Fatal(code)
	}
	when := h.Get("X-Litemon-Time")
	if want := sign(e.keyA, "litemon-reply-v1", "200", "00000000000000aa", when); h.Get("X-Litemon-Signature") != want {
		t.Error("reply signature")
	}
	e.g.flush(t.Context())
	got := map[string]string{}
	for _, v := range e.z.sent[0] {
		if v.Host != "old-01" || v.Clock != e.now.Unix() {
			t.Errorf("%+v", v)
		}
		got[v.Key] = v.Value
	}
	for k, want := range map[string]string{"lm.heartbeat": "1", "lm.cpu.pct": "11.20", "lm.mem.pct": "56.80", "lm.mem.estimated": "1",
		"lm.net.rx": "82400", "lm.net.tx": "9600", "lm.uptime": "100", "lm.disk.pct": "42.10", "lm.disk.avail": "1024", "lm.disk.state": "0", "lm.disk.mount": "/data", "lm.srcip": "192.0.2.7"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
}

// 旧采集器没有版本请求头，照常接受；请求头被改动时只丢弃版本，不丢弃读数。
func TestProbeVersionIsOptional(t *testing.T) {
	e := setup(t)
	const info = "1.2.0 armv5te-soft 2.6.39 armv5tejl"
	for _, c := range []struct {
		name string
		m    sent
		want string
	}{
		{"旧采集器", sent{}, ""},
		{"新采集器", sent{probe: info}, info},
		{"签名不符", sent{probe: info, probeSig: strings.Repeat("0", 64)}, ""},
		{"套用其他请求的签名", sent{probe: info, probeSig: sign(e.keyA, "litemon-probe-v1", "old-01", "00000000000000ff", info)}, ""},
		{"字段数不符", sent{probe: "1.2.0 armv5te-soft"}, ""},
		{"含换行等字符", sent{probe: "1.2.0 a b c\"}{"}, ""},
	} {
		c.m.body = body(bootA, 100, "")
		if code, _ := e.post(c.m); code != 200 {
			t.Fatalf("%s: %d", c.name, code)
		}
		got := map[string]string{}
		for _, v := range e.g.devices["old-01"].pending {
			got[v.Key] = v.Value
		}
		if got["lm.probe"] != c.want || got["lm.boot"] != bootA || got["lm.cpu.pct"] != "11.20" {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestUnknownFieldsAreOmittedNotZeroed(t *testing.T) {
	e := setup(t)
	if code, _ := e.post(sent{body: `{"v":1,"boot":"","age":30,"uptime":null,"cpu":null,"mem":null,"rx":null,"tx":null,"disk":{"n":1,"mount":"/data","state":2,"pct":null,"avail":null}}`}); code != 200 {
		t.Fatal(code)
	}
	e.g.flush(t.Context())
	keys := []string{}
	for _, v := range e.z.sent[0] {
		keys = append(keys, v.Key)
		if v.Key != "lm.heartbeat" && v.Clock != e.now.Unix()-30 {
			t.Errorf("sample time not honoured: %+v", v)
		}
	}
	if got := strings.Join(keys, ","); got != "lm.heartbeat,lm.srcip,lm.disk.state,lm.disk.mount" {
		t.Error(got)
	}
}

func TestIdentityChecks(t *testing.T) {
	e := setup(t)
	b := body(bootA, 100, "")
	for name, c := range map[string]struct {
		m    sent
		want int
	}{
		"unknown device": {sent{id: "ghost", body: b}, 401},
		"wrong key":      {sent{body: b, key: []byte(strings.Repeat("x", 32))}, 401},
		"zero key ghost": {sent{id: "ghost", body: b, key: make([]byte, 32)}, 401},
		"disabled":       {sent{id: "old-02", body: b, key: []byte(strings.Repeat("\xbb", 32))}, 403},
		"wrong network":  {sent{body: b, from: "198.51.100.1:1"}, 403},
		"body swapped":   {sent{body: b, sig: sign(e.keyA, "litemon-report-v1", "old-01", strconv.FormatInt(e.now.Unix(), 10), "00000000000000ff", "{}")}, 401},
	} {
		code, h := e.post(c.m)
		if code != c.want {
			t.Errorf("%s: %d", name, code)
		}
		if code == 401 && h.Get("X-Litemon-Signature") != "" {
			t.Errorf("%s: unauthenticated replies must not be signed", name)
		}
	}
	e.g.flush(t.Context())
	if len(e.z.sent) != 0 {
		t.Errorf("rejected data forwarded: %v", e.z.sent)
	}
}

func TestClockAndReplay(t *testing.T) {
	e := setup(t)
	for _, skew := range []time.Duration{-10 * 365 * 24 * time.Hour, -2 * time.Minute, 2 * time.Minute} {
		code, h := e.post(sent{body: body(bootA, 100, ""), at: e.now.Add(skew)})
		if code != 409 || h.Get("X-Litemon-Time") != strconv.FormatInt(e.now.Unix(), 10) {
			t.Errorf("skew %v: %d", skew, code)
		}
	}
	m := sent{body: body(bootA, 100, ""), nonce: "00000000000000cc"}
	if code, _ := e.post(m); code != 200 {
		t.Fatal(code)
	}
	if code, _ := e.post(m); code != 409 {
		t.Errorf("replay accepted: %d", code)
	}
	// 网关重启后内存中的随机数丢失，启动之前的报文仍不能重放。
	e.g.devices = map[string]*state{}
	m.at = e.now
	e.now = e.now.Add(5 * time.Second)
	e.g.started = e.now
	if code, _ := e.post(m); code != 409 {
		t.Errorf("replay across restart accepted: %d", code)
	}
}

func TestInvalidFieldsAreRejected(t *testing.T) {
	e := setup(t)
	for name, b := range map[string]string{
		"not json":      `{`,
		"trailing":      body(bootA, 1, "") + "{}",
		"unknown field": body(bootA, 1, `,"cmd":"id"`),
		"cpu range":     `{"v":1,"boot":"","age":0,"cpu":100.01}`,
		"negative rate": `{"v":1,"boot":"","age":0,"rx":-1}`,
		"huge uptime":   body(bootA, 1<<40, ""),
		"version":       `{"v":2,"boot":"","age":0}`,
		"boot":          `{"v":1,"boot":"zz","age":0}`,
		"stale":         `{"v":1,"boot":"","age":601}`,
		"mount":         body(bootA, 1, `,"disk":{"n":1,"mount":"data","state":0}`),
		"disk state":    body(bootA, 1, `,"disk":{"n":1,"mount":"/data","state":9}`),
	} {
		if code, _ := e.post(sent{body: b}); code != 422 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _ := e.post(sent{body: strings.Repeat("x", maxBody+1)}); code != 413 {
		t.Errorf("oversized: %d", code)
	}
}

func TestCloneIsRejectedButRebootAndReplacementAreNot(t *testing.T) {
	e := setup(t)
	ok := func(name string, want int, b string) {
		t.Helper()
		if code, _ := e.post(sent{body: b}); code != want {
			t.Errorf("%s: %d, want %d", name, code, want)
		}
	}
	ok("first", 200, body(bootA, 5000, ""))
	e.now = e.now.Add(time.Minute)
	ok("next", 200, body(bootA, 5060, ""))
	ok("clone running for longer", 412, body(bootB, 90000, ""))
	ok("clone powered on at the same time", 412, body(bootB, 5061, ""))
	ok("copied boot id", 412, body(bootA, 90000, ""))
	e.now = e.now.Add(time.Minute)
	ok("original still accepted", 200, body(bootA, 5120, ""))
	e.now = e.now.Add(time.Minute)
	ok("reboot", 200, body(bootB, 20, ""))
	e.now = e.now.Add(4 * time.Minute)
	ok("replacement after the original is lost", 200, body(bootA, 700000, ""))
}

// PS5 没有开机标识，只能凭运行时间区分。
func TestDeviceWithoutBootIDIsIdentifiedByUptime(t *testing.T) {
	e := setup(t)
	for _, c := range []struct {
		name   string
		uptime int64
		want   int
	}{{"first", 5000, 200}, {"next", 5060, 200}, {"clone running for longer", 90000, 412}, {"original still accepted", 5120, 200}, {"reboot", 20, 200}} {
		if code, _ := e.post(sent{body: body("", c.uptime, "")}); code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
		if c.want == 200 {
			e.now = e.now.Add(time.Minute)
		}
	}
}

func TestDiskSampleIsWrittenOnce(t *testing.T) {
	e := setup(t)
	step := func(up int64, extra string) {
		t.Helper()
		if code, _ := e.post(sent{body: body(bootA, up, extra)}); code != 200 {
			t.Fatal(code)
		}
		e.g.flush(t.Context())
		e.now = e.now.Add(time.Minute)
	}
	step(100, disk(7, "97.00"))
	step(160, disk(7, "97.00")) // 设备没收到确认，重发同一次采样
	if n := e.z.count("lm.disk.pct"); n != 1 {
		t.Errorf("disk sample written %d times", n)
	}
	step(220, disk(8, "97.00"))
	if n := e.z.count("lm.disk.pct"); n != 2 {
		t.Errorf("second sample missing: %d", n)
	}
	// 写入过程中又来了一条不含磁盘的记录，磁盘采样不能因此重复。
	if code, _ := e.post(sent{body: body(bootA, 280, disk(9, "50.00"))}); code != 200 {
		t.Fatal(code)
	}
	e.z.during = func() { e.post(sent{body: body(bootA, 281, "")}) }
	e.g.flush(t.Context())
	e.g.flush(t.Context())
	if n := e.z.count("lm.disk.pct"); n != 3 {
		t.Errorf("disk sample duplicated during send: %d", n)
	}
}

func TestOutageKeepsOnlyLatestRecord(t *testing.T) {
	e := setup(t)
	e.z.down = true
	e.post(sent{body: body(bootA, 100, disk(1, "96.00"))})
	e.g.flush(t.Context())
	for i := range 3 {
		e.now = e.now.Add(time.Minute)
		if code, _ := e.post(sent{body: body(bootA, int64(160+60*i), "")}); code != 200 {
			t.Fatalf("devices must not be blamed for the outage: %d", code)
		}
		e.g.flush(t.Context())
	}
	last := e.now
	e.now = e.now.Add(10 * time.Second)
	e.z.down = false
	e.g.flush(t.Context())
	e.g.flush(t.Context())
	if len(e.z.sent) != 1 || e.z.count("lm.heartbeat") != 1 || e.z.count("lm.disk.pct") != 1 {
		t.Fatalf("history must not be invented: %v", e.z.sent)
	}
	if e.z.sent[0][0].Clock != last.Unix() {
		t.Error("heartbeat must keep its original receive time")
	}
}

func TestUnknownDeviceIsSubmittedForReview(t *testing.T) {
	e := setup(t)
	e.z.unknown["old-01"] = true
	for i := range 4 { // 每分钟一次，共 3 分钟
		e.post(sent{body: body(bootA, int64(100+60*i), "")})
		e.g.flush(t.Context())
		e.now = e.now.Add(time.Minute)
	}
	if len(e.z.registered) != 2 {
		t.Errorf("registrations: %v", e.z.registered)
	}
	e.z.unknown["old-01"] = false // 管理员审核通过
	e.post(sent{body: body(bootA, 340, "")})
	e.g.flush(t.Context())
	if len(e.z.sent) != 1 {
		t.Error("data must flow with the first report after approval")
	}
}

func TestGatewayHeartbeat(t *testing.T) {
	e := setup(t)
	e.post(sent{body: body(bootA, 100, "")})
	e.post(sent{id: "ghost", body: "{}"})
	e.g.beat(t.Context())
	got := map[string]string{}
	for _, v := range e.z.sent[0] {
		if v.Host != "gw-01" {
			t.Errorf("%+v", v)
		}
		got[v.Key] = v.Value
	}
	if got["lm.gw.heartbeat"] != "1" || got["lm.gw.accepted"] != "1" || got["lm.gw.rejected"] != "1" || got["lm.gw.devices"] != "1" {
		t.Errorf("%v", got)
	}
}

func TestFloodFromOneDeviceIsBounded(t *testing.T) {
	e := setup(t)
	last := 0
	for i := range maxNonces + 5 {
		last, _ = e.post(sent{body: body(bootA, int64(100+i/10), "")})
	}
	if last != 429 {
		t.Errorf("got %d", last)
	}
	e.now = e.now.Add(4 * time.Minute)
	if code, _ := e.post(sent{body: body(bootA, 340, "")}); code != 200 {
		t.Errorf("must recover: %d", code)
	}
}
