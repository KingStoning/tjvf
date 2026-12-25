package geoip

import (
	"os"
	"path/filepath"
	"testing"
)

func load(t *testing.T) *DB {
	t.Helper()
	db, err := Load("testdata/country-lite.csv")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return db
}

func TestCountryLookup(t *testing.T) {
	db := load(t)
	if v4, v6 := db.Size(); v4 != 4 || v6 != 2 {
		t.Fatalf("Size = %d,%d，想要 4,2（表头应被跳过）", v4, v6)
	}
	cases := map[string]string{
		"203.0.113.9":        "JP",
		"203.0.113.0":        "JP", // 下边界
		"203.0.113.255":      "JP", // 上边界
		"198.51.100.10":      "US",
		"198.51.100.127":     "US",
		"198.51.100.128":     "DE", // 相邻区间切换
		"198.51.100.200":     "DE",
		"192.0.2.1":          "SG",
		"::ffff:203.0.113.9": "JP", // IPv4-mapped 应归一
		"2001:db8::9":        "FR",
		"2001:db8:1::5":      "BR",
		"203.0.114.0":        "", // 区间之间的空隙
		"192.168.1.1":        "", // 内网
		"10.9.9.9":           "", // 内网
		"100.64.0.1":         "", // 未收录
		"127.0.0.1":          "", // 回环
		"::1":                "", // 回环
		"fe80::1":            "", // 链路本地
		"fc00::1":            "", // ULA（私有）
		"":                   "", // 空
		"not-an-ip":          "", // 无效
		"999.1.1.1":          "", // 无效
		"2001:db9::1":        "", // IPv6 空隙
	}
	for ip, want := range cases {
		if got := db.Country(ip); got != want {
			t.Errorf("Country(%q) = %q，想要 %q", ip, got, want)
		}
	}
}

func TestNilAndEmpty(t *testing.T) {
	var d *DB
	if got := d.Country("203.0.113.9"); got != "" {
		t.Errorf("nil 库应返回空，得到 %q", got)
	}
	if v4, v6 := d.Size(); v4 != 0 || v6 != 0 {
		t.Errorf("nil 库 Size 应为 0,0，得到 %d,%d", v4, v6)
	}
	if _, err := Load(""); err == nil {
		t.Error("空路径应报错")
	}
	if _, err := Load("testdata/does-not-exist.csv"); err == nil {
		t.Error("缺失文件应报错")
	}
}

func TestGzip(t *testing.T) {
	src, err := os.ReadFile("testdata/country-lite.csv")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	gzPath := filepath.Join(dir, "country.csv.gz")
	writeGz(t, gzPath, src)
	db, err := Load(gzPath)
	if err != nil {
		t.Fatalf("Load gz: %v", err)
	}
	if got := db.Country("203.0.113.9"); got != "JP" {
		t.Errorf("gz 库查询 = %q，想要 JP", got)
	}
}
