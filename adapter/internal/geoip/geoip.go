// Package geoip 用离线的 IP→国家区间库，把地址解析为 ISO 3166-1 alpha-2 国家代码。
// 查询全部在本机完成，设备地址不会发送给任何外部服务；库缺失或损坏时查询返回空字符串。
package geoip

import (
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"errors"
	"io"
	"net/netip"
	"os"
	"sort"
	"strings"
)

type entry struct {
	lo, hi netip.Addr
	cc     string
}

// DB 是一份只读的 IP→国家区间库。nil 可安全查询，返回空字符串。
type DB struct {
	v4 []entry
	v6 []entry
}

// Load 从 CSV 读取区间库，文件名以 .gz 结尾时按 gzip 解压。
// 每行为 起始地址,结束地址,国家代码；可带表头与引号，多余列忽略，坏行跳过。
func Load(path string) (*DB, error) {
	if path == "" {
		return nil, errors.New("geoip: 未配置数据库路径")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = bufio.NewReaderSize(f, 1<<16)
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}
	return parse(r)
}

func parse(r io.Reader) (*DB, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	db := &DB{}
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				continue // 跳过个别坏行，不让整库失败
			}
			return nil, err
		}
		if len(rec) < 3 {
			continue
		}
		lo, err1 := netip.ParseAddr(strings.TrimSpace(rec[0]))
		hi, err2 := netip.ParseAddr(strings.TrimSpace(rec[1]))
		if err1 != nil || err2 != nil {
			continue // 表头或坏行
		}
		cc := strings.ToUpper(strings.TrimSpace(rec[2]))
		if !validCC(cc) || cc == "ZZ" || lo.Is4() != hi.Is4() || lo.Compare(hi) > 0 {
			continue
		}
		e := entry{lo: lo, hi: hi, cc: cc}
		if lo.Is4() {
			db.v4 = append(db.v4, e)
		} else {
			db.v6 = append(db.v6, e)
		}
	}
	sort.Slice(db.v4, func(i, j int) bool { return db.v4[i].lo.Less(db.v4[j].lo) })
	sort.Slice(db.v6, func(i, j int) bool { return db.v6[i].lo.Less(db.v6[j].lo) })
	return db, nil
}

func validCC(cc string) bool {
	return len(cc) == 2 && cc[0] >= 'A' && cc[0] <= 'Z' && cc[1] >= 'A' && cc[1] <= 'Z'
}

// Country 返回地址所属国家代码；地址无效、属于内网/保留段、或库中查不到时返回空字符串。
func (d *DB) Country(ip string) string {
	if d == nil {
		return ""
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsPrivate() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return ""
	}
	list := d.v6
	if addr.Is4() {
		list = d.v4
	}
	// 第一个 lo 严格大于 addr 的区间，候选是它的前一个。
	i := sort.Search(len(list), func(i int) bool { return list[i].lo.Compare(addr) > 0 })
	if i == 0 {
		return ""
	}
	if e := list[i-1]; addr.Compare(e.hi) <= 0 {
		return e.cc
	}
	return ""
}

// Size 返回载入的 IPv4 与 IPv6 区间数量，用于日志。
func (d *DB) Size() (v4, v6 int) {
	if d == nil {
		return 0, 0
	}
	return len(d.v4), len(d.v6)
}
