package audit

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var key = []byte("0123456789abcdef0123456789abcdef")

func newLog(t *testing.T) (*Log, string) {
	t.Helper()
	dir := t.TempDir()
	l, err := Open(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, filepath.Join(dir, currentName)
}

func add(t *testing.T, l *Log, n int) {
	t.Helper()
	for range n {
		if _, err := l.Append(Record{Event: "ops.request", Actor: "zhang", Target: "demo-01", Ticket: "OPS-1", Result: "success"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChainSurvivesRestartAndRotation(t *testing.T) {
	l, path := newLog(t)
	add(t, l, 3)
	l.Close()
	l, err := Open(filepath.Dir(path), key)
	if err != nil {
		t.Fatal(err)
	}
	add(t, l, 2)
	l.size = rotateBytes
	add(t, l, 2)
	if n, err := l.Verify(); err != nil || n != 7 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	recent, err := l.Recent(4)
	if err != nil || len(recent) != 4 || recent[0].Seq != 7 || recent[3].Seq != 4 {
		t.Fatalf("recent: %v %v", recent, err)
	}
}

func TestTamperingIsDetected(t *testing.T) {
	edits := map[string]func([]string) []string{
		"修改": func(l []string) []string { l[1] = strings.Replace(l[1], "zhang", "li", 1); return l },
		"删除": func(l []string) []string { return append(l[:1], l[2:]...) },
		"调换": func(l []string) []string { l[1], l[2] = l[2], l[1]; return l },
		"插入": func(l []string) []string { return append(l[:2], append([]string{l[1]}, l[2:]...)...) },
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			l, path := newLog(t)
			add(t, l, 5)
			raw, _ := os.ReadFile(path)
			lines := edit(strings.Split(strings.TrimSpace(string(raw)), "\n"))
			_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
			if _, err := l.Verify(); err == nil {
				t.Fatal("tampering not detected")
			}
		})
	}
}

func TestWrongKeyIsRejected(t *testing.T) {
	l, path := newLog(t)
	add(t, l, 1)
	if _, err := Open(filepath.Dir(path), []byte("another-key")); err == nil {
		t.Fatal("log opened with the wrong key")
	}
}

func TestAppendFailsClosedAndRecovers(t *testing.T) {
	l, _ := newLog(t)
	add(t, l, 1)
	l.file.Close() // 模拟磁盘故障
	if _, err := l.Append(Record{Event: "x", Actor: "a", Result: "success"}); err == nil {
		t.Fatal("append must report failure")
	}
	add(t, l, 1)
	if n, err := l.Verify(); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestConcurrentAppend(t *testing.T) {
	l, _ := newLog(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { add(t, l, 5) })
	}
	wg.Wait()
	if n, err := l.Verify(); err != nil || n != 100 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestReadRecentFromAnotherService(t *testing.T) {
	dir := t.TempDir()
	if got, err := ReadRecent(filepath.Join(dir, "none"), 10); err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
	l, err := Open(dir, []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"a", "b", "c"} {
		if _, err := l.Append(Record{Event: e}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadRecent(dir, 2)
	if err != nil || len(got) != 2 || got[0].Event != "c" || got[1].Event != "b" {
		t.Errorf("%v %v", got, err)
	}
	// 半行不会被当作有效记录，核验也必须报错。
	f, _ := os.OpenFile(filepath.Join(dir, currentName), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"seq":4,"ev`)
	f.Close()
	if _, err := ReadRecent(dir, 2); err == nil {
		t.Error("接受了不完整的记录")
	}
	if _, err := l.Verify(); err == nil {
		t.Error("核验没有发现不完整的记录")
	}
}

func TestPartialRecordAfterPowerLossDoesNotBlockStartup(t *testing.T) {
	l, path := newLog(t)
	add(t, l, 3)
	l.Close()
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(raw, []byte(`{"seq":4,"event":"lo`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Open(filepath.Dir(path), key)
	if err != nil {
		t.Fatal(err)
	}
	add(t, l, 1)
	if n, err := l.Verify(); err != nil || n != 4 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if saved, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "partial-*.txt")); len(saved) != 1 {
		t.Errorf("半行没有留存：%v", saved)
	}
}
