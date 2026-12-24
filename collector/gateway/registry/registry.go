// Package registry 读取授权设备清单。清单由管理员维护，修改后自动生效。
package registry

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Device 是一台获准上报的设备。
type Device struct {
	ID       string
	Key      []byte
	Enabled  bool
	Interval time.Duration
	Networks []netip.Prefix // 为空表示不限制来源网段
}

type entry struct {
	ID       string   `json:"id"`
	Key      string   `json:"key"`
	Enabled  *bool    `json:"enabled"`
	Interval int      `json:"interval"`
	Networks []string `json:"networks"`
	Note     string   `json:"note"`
}

type file struct {
	Devices []entry `json:"devices"`
}

// Registry 可并发读取。
type Registry struct {
	paths   []string // 第一个由管理员维护；其余由面板的一键安装写入，可以不存在
	devices atomic.Pointer[map[string]*Device]
	seen    string
}

// Open 读取清单，内容无效时返回错误。多个文件合并使用，编号与密钥不得重复。
func Open(path string, optional ...string) (*Registry, error) {
	r := &Registry{paths: append([]string{path}, optional...)}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// Lookup 返回设备，不存在时返回 nil。
func (r *Registry) Lookup(id string) *Device { return (*r.devices.Load())[id] }

// Len 返回启用的设备数。
func (r *Registry) Len() int {
	n := 0
	for _, d := range *r.devices.Load() {
		if d.Enabled {
			n++
		}
	}
	return n
}

// Watch 定期检查文件变化。新内容无效时保留旧清单，避免一次误改让全部设备失联。
func (r *Registry) Watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if r.version() == r.seen {
				continue
			}
			if err := r.reload(); err != nil {
				slog.Error("设备清单无效，继续使用旧清单", "error", err)
				continue
			}
			slog.Info("设备清单已更新", "enabled", r.Len())
		}
	}
}

// version 概括各文件的修改时间与大小，用于判断是否需要重新读取。
func (r *Registry) version() string {
	var out strings.Builder
	for _, path := range r.paths {
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(&out, "%d/%d;", info.ModTime().UnixNano(), info.Size())
		} else {
			out.WriteString("-;")
		}
	}
	return out.String()
}

func (r *Registry) reload() error {
	// 无论是否有效都记录版本，避免对同一份错误内容反复告警。
	r.seen = r.version()
	var all file
	for i, path := range r.paths {
		raw, err := os.ReadFile(path)
		if i > 0 && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var f file
		if err := json.Unmarshal(raw, &f); err != nil {
			return fmt.Errorf("设备清单不是有效的 JSON: %w", err)
		}
		all.Devices = append(all.Devices, f.Devices...)
	}
	devices, err := parse(all)
	if err != nil {
		return err
	}
	r.devices.Store(&devices)
	return nil
}

func parse(f file) (map[string]*Device, error) {
	devices := make(map[string]*Device, len(f.Devices))
	keys := map[string]string{}
	for i, e := range f.Devices {
		if !idPattern.MatchString(e.ID) {
			return nil, fmt.Errorf("第 %d 项的 id 无效", i+1)
		}
		if _, dup := devices[e.ID]; dup {
			return nil, fmt.Errorf("设备 %s 重复登记", e.ID)
		}
		key, err := hex.DecodeString(e.Key)
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("设备 %s 的 key 应为 64 位十六进制", e.ID)
		}
		if other, dup := keys[string(key)]; dup {
			return nil, fmt.Errorf("设备 %s 与 %s 使用了相同的 key", e.ID, other)
		}
		keys[string(key)] = e.ID
		d := &Device{ID: e.ID, Key: key, Enabled: e.Enabled == nil || *e.Enabled, Interval: time.Minute}
		if e.Interval != 0 {
			if e.Interval < 10 || e.Interval > 3600 {
				return nil, fmt.Errorf("设备 %s 的 interval 应为 10 到 3600", e.ID)
			}
			d.Interval = time.Duration(e.Interval) * time.Second
		}
		for _, n := range e.Networks {
			p, err := netip.ParsePrefix(n)
			if err != nil {
				return nil, fmt.Errorf("设备 %s 的来源网段无效: %s", e.ID, n)
			}
			d.Networks = append(d.Networks, p.Masked())
		}
		devices[e.ID] = d
	}
	return devices, nil
}

// Allows 判断来源地址是否获准。
func (d *Device) Allows(addr netip.Addr) bool {
	if len(d.Networks) == 0 {
		return true
	}
	addr = addr.Unmap()
	for _, p := range d.Networks {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
