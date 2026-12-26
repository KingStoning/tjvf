package geoip

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"
	"time"
)

// File 是随文件变化自动更新的国家库。文件缺失或无效时沿用上一份，从未载入时查询返回空字符串。
type File struct {
	path string
	db   atomic.Pointer[DB]
	seen string
}

// Open 载入 path。文件暂时不存在也可以，之后由 Watch 载入。
func Open(path string) *File {
	f := &File{path: path}
	f.refresh()
	return f
}

// Country 返回地址所属国家代码。
func (f *File) Country(ip string) string { return f.db.Load().Country(ip) }

// Watch 定期检查文件，更新国家库后不需要重启服务。
func (f *File) Watch(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.refresh()
		}
	}
}

func (f *File) refresh() {
	version := "-"
	if info, err := os.Stat(f.path); err == nil {
		version = fmt.Sprintf("%d/%d", info.ModTime().UnixNano(), info.Size())
	}
	if version == f.seen {
		return
	}
	// 无论是否有效都记录版本，避免对同一份内容反复报错。
	f.seen = version
	db, err := Load(f.path)
	if err != nil {
		slog.Warn("国家库无法载入，沿用已载入的内容；从未载入时不显示国旗与地图", "path", f.path, "error", err)
		return
	}
	f.db.Store(db)
	v4, v6 := db.Size()
	slog.Info("国家库已加载", "ipv4", v4, "ipv6", v6)
}
