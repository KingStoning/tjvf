package assist

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/KingStoning/tjvf/adapter/internal/atomicfile"
)

// Registry 是写给本机采集网关的设备密钥登记表。网关每隔几秒重新读取。
type Registry struct {
	path string
	mu   sync.Mutex
}

type registryEntry struct {
	ID      string `json:"id"`
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

type registryFile struct {
	Devices []registryEntry `json:"devices"`
}

// OpenRegistry 确认登记表可写，不存在时创建空表。
func OpenRegistry(path string) (*Registry, error) {
	r := &Registry{path: path}
	return r, r.change(func(f *registryFile) {})
}

func (r *Registry) change(edit func(*registryFile)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := registryFile{Devices: []registryEntry{}}
	raw, err := os.ReadFile(r.path)
	if err == nil {
		err = json.Unmarshal(raw, &f)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	edit(&f)
	raw, err = json.MarshalIndent(f, "", "\t")
	if err != nil {
		return err
	}
	return atomicfile.Write(r.path, raw, 0o600)
}

// Put 登记设备或更换其密钥。
func (r *Registry) Put(id, key string) error {
	return r.change(func(f *registryFile) {
		f.Devices = slices.DeleteFunc(f.Devices, func(e registryEntry) bool { return e.ID == id })
		f.Devices = append(f.Devices, registryEntry{id, key, true})
	})
}

// Remove 删除设备，网关随后拒绝其上报。
func (r *Registry) Remove(id string) error {
	return r.change(func(f *registryFile) {
		f.Devices = slices.DeleteFunc(f.Devices, func(e registryEntry) bool { return e.ID == id })
	})
}
