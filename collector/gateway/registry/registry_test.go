package registry

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var keyA, keyB = strings.Repeat("0a", 32), strings.Repeat("0b", 32)

func TestParseRejectsAmbiguousEntries(t *testing.T) {
	one := func(extra string) string { return fmt.Sprintf(`{"devices":[{"id":"a","key":"%s"%s}]}`, keyA, extra) }
	for name, raw := range map[string]string{
		"syntax":       `{`,
		"bad id":       fmt.Sprintf(`{"devices":[{"id":"a/b","key":"%s"}]}`, keyA),
		"short key":    `{"devices":[{"id":"a","key":"00"}]}`,
		"duplicate id": fmt.Sprintf(`{"devices":[{"id":"a","key":"%s"},{"id":"a","key":"%s"}]}`, keyA, keyB),
		"shared key":   fmt.Sprintf(`{"devices":[{"id":"a","key":"%s"},{"id":"b","key":"%s"}]}`, keyA, keyA),
		"interval":     one(`,"interval":5`),
		"network":      one(`,"networks":["10.0.0.0"]`),
	} {
		if _, err := parseText((raw)); err == nil {
			t.Errorf("%s accepted", name)
		} else if strings.Contains(err.Error(), keyA) {
			t.Errorf("%s: key leaked in error", name)
		}
	}
	d, err := parseText((one(`,"enabled":false,"interval":120,"networks":["10.1.2.3/8"]`)))
	if err != nil || d["a"].Enabled || d["a"].Interval != 2*time.Minute {
		t.Fatalf("%+v %v", d["a"], err)
	}
	if !d["a"].Allows(netip.MustParseAddr("::ffff:10.9.9.9")) || d["a"].Allows(netip.MustParseAddr("192.168.0.1")) {
		t.Error("network check")
	}
}

func TestReloadKeepsLastGoodVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(fmt.Sprintf(`{"devices":[{"id":"a","key":"%s"}]}`, keyA))
	r, err := Open(path)
	if err != nil || r.Len() != 1 {
		t.Fatal(err)
	}
	go r.Watch(t.Context(), 5*time.Millisecond)
	until := func(name string, ok func() bool) {
		t.Helper()
		for range 400 {
			if ok() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal(name)
	}
	write(`{"devices":[`)
	time.Sleep(50 * time.Millisecond)
	if r.Lookup("a") == nil {
		t.Fatal("invalid file dropped all devices")
	}
	write(fmt.Sprintf(`{"devices":[{"id":"a","key":"%s","enabled":false},{"id":"b","key":"%s"}]}`, keyA, keyB))
	until("revocation not applied", func() bool { return !r.Lookup("a").Enabled && r.Lookup("b") != nil })
}

func parseText(raw string) (map[string]*Device, error) {
	var f file
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return nil, err
	}
	return parse(f)
}

func TestMergesEnrolledDevices(t *testing.T) {
	dir := t.TempDir()
	manual, enrolled := filepath.Join(dir, "manual.json"), filepath.Join(dir, "enrolled.json")
	write := func(path, id, digit string) {
		t.Helper()
		raw := `{"devices":[{"id":"` + id + `","key":"` + strings.Repeat(digit, 64) + `"}]}`
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(manual, "a", "1")
	r, err := Open(manual, enrolled)
	if err != nil || r.Len() != 1 {
		t.Fatalf("登记表不存在时应只用管理员清单: %v", err)
	}
	before := r.version()
	write(enrolled, "b", "2")
	if r.version() == before {
		t.Error("新增文件应触发重新读取")
	}
	if err := r.reload(); err != nil || r.Lookup("b") == nil || r.Lookup("a") == nil {
		t.Errorf("合并失败: %v", err)
	}
	write(enrolled, "a", "3")
	if err := r.reload(); err == nil {
		t.Error("编号重复应报错")
	}
	if r.Len() != 2 {
		t.Error("无效内容应保留旧清单")
	}
}
