package operations

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/atomicfile"
)

// ErrStorage 表示状态无法保存，操作不生效。
var ErrStorage = errors.New("无法保存状态")

// Record 是一台设备的能力记录，以稳定设备编号为键。各字段为空表示没有登记，不代表设备没有该能力。
type Record struct {
	Terminal *Terminal `json:"terminal"`
}

// 终端服务的登记值。
const (
	ServiceSSH      = "ssh"
	ServiceDropbear = "dropbear"
	ServiceNone     = "none"
	ServiceUnknown  = "unknown"
)

// Terminal 是管理员登记的终端服务与堡垒机资产。
type Terminal struct {
	Service string `json:"service"`
	Asset   *Asset `json:"asset"`
}

// Asset 引用堡垒机中的一项资产。只保存编号、名称与特征摘要，不保存地址。
type Asset struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Fingerprint string     `json:"fingerprint"` // 地址与端口的摘要，用来发现资产被改动
	BoundBy     string     `json:"boundBy"`
	BoundAt     time.Time  `json:"boundAt"`
	VerifiedBy  string     `json:"verifiedBy"`
	VerifiedAt  *time.Time `json:"verifiedAt"` // 为空表示还没有确认资产就是这台设备
	Method      string     `json:"method"`     // boot_id 或 manual
	Issue       string     `json:"issue"`      // 核验失效的原因
}

// Migration 记录一次已完成的数据迁移。
type Migration struct {
	Schema int       `json:"schema"`
	Name   string    `json:"name"`
	At     time.Time `json:"at"`
}

type deviceState struct {
	Schema     int                `json:"schema"`
	Migrations []Migration        `json:"migrations"`
	Devices    map[string]*Record `json:"devices"`
}

// migrations 按顺序执行，每一步只执行一次。只增加内容，不改动设备编号、名称与分组，它们始终以 Zabbix 为准。
var migrations = []struct {
	name  string
	apply func(*deviceState)
}{
	{"建立设备能力记录", func(s *deviceState) {
		if s.Devices == nil {
			s.Devices = map[string]*Record{}
		}
	}},
}

// Store 保存本服务的全部状态，可并发使用。
type Store struct {
	dir string
	now func() time.Time

	mu       sync.Mutex
	devices  deviceState
	sessions []Session
	tasks    map[string]*Task
}

// OpenStore 读取状态并完成迁移。可重复执行：已完成的迁移不会再次执行。
func OpenStore(dir string, now func() time.Time) (*Store, error) {
	s := &Store{dir: dir, now: now}
	if err := s.load("devices.json", &s.devices); err != nil {
		return nil, err
	}
	if s.devices.Schema > len(migrations) {
		return nil, fmt.Errorf("数据由更新的版本写入（%d），当前版本只支持到 %d", s.devices.Schema, len(migrations))
	}
	if err := s.load("sessions.json", &s.sessions); err != nil {
		return nil, err
	}
	if err := s.loadTasks(); err != nil {
		return nil, err
	}
	pending := migrations[s.devices.Schema:]
	for _, m := range pending {
		m.apply(&s.devices)
		s.devices.Schema++
		s.devices.Migrations = append(s.devices.Migrations, Migration{s.devices.Schema, m.name, now().UTC()})
		slog.Info("数据迁移完成", "schema", s.devices.Schema, "name", m.name)
	}
	if len(pending) > 0 {
		return s, s.saveDevices()
	}
	return s, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

func (s *Store) load(name string, v any) error {
	raw, err := os.ReadFile(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		return fmt.Errorf("无法读取 %s: %w", name, err)
	}
	return nil
}

func (s *Store) save(name string, v any) error {
	raw, err := json.MarshalIndent(v, "", "\t")
	if err == nil {
		err = atomicfile.Write(s.path(name), raw, 0o600)
	}
	if err != nil {
		slog.Error("状态保存失败", "file", name, "error", err)
		return fmt.Errorf("%w: %v", ErrStorage, err)
	}
	return nil
}

func (s *Store) saveDevices() error { return s.save("devices.json", s.devices) }

// Records 返回全部能力记录的副本。
func (s *Store) Records() map[string]Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Record, len(s.devices.Devices))
	for id, r := range s.devices.Devices {
		out[id] = r.clone()
	}
	return out
}

// boundTo 返回绑定了某项资产的设备编号。
func (s *Store) boundTo(assetID string) map[string]bool {
	out := map[string]bool{}
	for id, r := range s.Records() {
		if r.Terminal != nil && r.Terminal.Asset != nil && r.Terminal.Asset.ID == assetID {
			out[id] = true
		}
	}
	return out
}

func (r *Record) clone() Record {
	out := *r
	if r.Terminal != nil {
		t := *r.Terminal
		if t.Asset != nil {
			a := *t.Asset
			t.Asset = &a
		}
		out.Terminal = &t
	}
	return out
}

// UpdateRecord 修改一台设备的记录。change 返回错误或保存失败时，内存与文件都保持原样。
func (s *Store) UpdateRecord(id string, change func(*Record) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := Record{}
	if old := s.devices.Devices[id]; old != nil {
		next = old.clone()
	}
	if err := change(&next); err != nil {
		return err
	}
	before := s.devices.Devices
	s.devices.Devices = maps.Clone(before)
	s.devices.Devices[id] = &next
	if err := s.saveDevices(); err != nil {
		s.devices.Devices = before
		return err
	}
	return nil
}
