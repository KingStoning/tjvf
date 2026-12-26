package geoip

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileFollowsChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "country.csv")
	f := Open(path)
	expect := func(step, want string) {
		t.Helper()
		if got := f.Country("203.0.113.9"); got != want {
			t.Errorf("%s: %q，想要 %q", step, got, want)
		}
	}
	at := time.Now()
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		f.refresh()
	}
	expect("文件还不存在", "")
	write("203.0.113.0,203.0.113.255,JP\n")
	expect("首次下载后不需要重启", "JP")
	write("203.0.113.0,203.0.113.255,US\n")
	expect("更新后", "US")
	write("<html>404</html>")
	expect("内容无效时沿用旧库", "US")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.refresh()
	expect("文件被删除时沿用旧库", "US")
}
