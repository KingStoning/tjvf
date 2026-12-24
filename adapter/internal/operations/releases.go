package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/updater"
)

const releasesName = "releases.json"

// 兼容证据的等级。
const (
	LevelDevice    = "device"    // 实机验证
	LevelContainer = "container" // 容器或虚拟机，只适用于官方 Agent
)

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Release 是一个已批准的版本。由负责发布的管理员写入 deploy/config/releases.json。
type Release struct {
	ID        string     `json:"id"` // 更新服务中的版本编号
	Component string     `json:"component"`
	Version   string     `json:"version"`
	SHA256    string     `json:"sha256"`
	Note      string     `json:"note"`
	Verified  []Evidence `json:"verified"`
}

// Evidence 是一条兼容证据：该版本在某个具体组合上验证过。
type Evidence struct {
	Level   string          `json:"level"`
	Source  string          `json:"source"` // 验收记录的位置
	Profile updater.Profile `json:"profile"`
}

// LoadReleases 读取已批准的版本。文件不存在表示还没有批准任何版本。
func LoadReleases(dir string) ([]Release, error) {
	raw, err := os.ReadFile(filepath.Join(dir, releasesName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("无法读取 %s", releasesName)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f struct {
		Releases []Release `json:"releases"`
	}
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s 格式错误：%v", releasesName, err)
	}
	seen := map[string]bool{}
	for i := range f.Releases {
		if err := f.Releases[i].validate(); err != nil {
			return nil, fmt.Errorf("%s 第 %d 个版本：%v", releasesName, i+1, err)
		}
		if seen[f.Releases[i].ID] {
			return nil, fmt.Errorf("%s 中的版本编号 %s 重复", releasesName, f.Releases[i].ID)
		}
		seen[f.Releases[i].ID] = true
	}
	return f.Releases, nil
}

func (r *Release) validate() error {
	switch {
	case !idPattern.MatchString(r.ID) || r.Version == "":
		return errors.New("缺少 id 或 version")
	case !slices.Contains([]string{updater.Collector, updater.Agent, updater.Agent2}, r.Component):
		return errors.New("component 应为 litemon-collector、zabbix-agent 或 zabbix-agent2")
	case !digestPattern.MatchString(r.SHA256):
		return errors.New("sha256 应为 64 位十六进制")
	}
	for _, e := range r.Verified {
		if e.Level != LevelDevice && e.Level != LevelContainer || e.Source == "" {
			return errors.New("每条证据须写明 level（device 或 container）与 source")
		}
		if r.Component == updater.Collector && e.Level != LevelDevice {
			return errors.New("采集器的证据须来自实机")
		}
		if missing := missingFields(r.Component, e.Profile); len(missing) > 0 {
			return errors.New("证据缺少 " + strings.Join(missing, "、"))
		}
	}
	return nil
}

// missingFields 列出判断兼容性所需而缺少的字段。嵌入式设备须逐项一致，不能以“同为 ARM”代替。
func missingFields(component string, p updater.Profile) []string {
	fields := []struct {
		name  string
		known bool
	}{{"cpu", p.CPU != ""}, {"os", p.OS != ""}}
	if component == updater.Collector {
		fields = []struct {
			name  string
			known bool
		}{{"cpu", p.CPU != ""}, {"bits", p.Bits != 0}, {"endian", p.Endian != ""}, {"floatAbi", p.FloatABI != ""},
			{"kernel", p.Kernel != ""}, {"busybox", p.BusyBox != ""}, {"firmware", p.Firmware != ""}}
	}
	out := []string{}
	for _, f := range fields {
		if !f.known {
			out = append(out, f.name)
		}
	}
	return out
}

// evidenceFor 查找与设备组合一致的证据。
func (r *Release) evidenceFor(p updater.Profile) *Evidence {
	for i, e := range r.Verified {
		v := e.Profile
		if r.Component == updater.Collector {
			if v.CPU == p.CPU && v.Bits == p.Bits && v.Endian == p.Endian && v.FloatABI == p.FloatABI && v.BusyBox == p.BusyBox && v.Firmware == p.Firmware && sameKernel(v.Kernel, p.Kernel) {
				return &r.Verified[i]
			}
		} else if v.CPU == p.CPU && strings.EqualFold(v.OS, p.OS) {
			return &r.Verified[i]
		}
	}
	return nil
}

// sameKernel 允许厂商后缀，例如 2.6.39 与 2.6.39-vendor；2.6.39 与 2.6.39.4、4.1.0 是不同的组合。
func sameKernel(verified, actual string) bool {
	return actual == verified || strings.HasPrefix(actual, verified+"-")
}

// checkUpdater 在后台更新设备与版本快照。
func (s *Server) checkUpdater(ctx context.Context) {
	if cfg, err := LoadConfig(s.ConfigDir); err == nil && cfg.Updates.Enabled {
		s.fleet(ctx, cfg, nil, true)
	}
}

// listReleases 列出已批准的版本，以及更新服务是否提供、摘要与签名是否相符。
func (s *Server) listReleases(w http.ResponseWriter, r *http.Request, v *view) {
	releases, err := s.approvedReleases(v)
	if err != nil {
		fail(w, err)
		return
	}
	f := s.fleet(r.Context(), v.cfg, v.cfgErr, false)
	items := []map[string]any{}
	for _, x := range releases {
		issue := ""
		switch o := f.releases[x.ID]; {
		case !f.enabled || f.err != nil:
			issue = codeService
		case o == nil || o.Version != x.Version || o.Component != x.Component:
			issue = codeReleaseMissing
		case o.SHA256 != x.SHA256:
			issue = codeDigest
		case o.Signature == "invalid":
			issue = codeSignature
		case o.Signature != "valid":
			issue = codeSignatureUnk
		}
		verified := []map[string]string{}
		for _, e := range x.Verified {
			verified = append(verified, map[string]string{"level": e.Level, "source": e.Source, "profile": describeProfile(e.Profile)})
		}
		items = append(items, map[string]any{"id": x.ID, "component": x.Component, "version": x.Version, "sha256": x.SHA256, "note": x.Note, "verified": verified, "issue": issue})
	}
	out := map[string]any{"items": items, "selfApproval": v.cfg.Updates.SelfApproval, "service": nil}
	if f.info != nil {
		out["service"] = map[string]any{"name": clean(f.info.Name, 64), "cancelQueued": f.info.CancelQueued, "cancelRunning": f.info.CancelRunning}
	}
	httpx.JSON(w, http.StatusOK, out)
}
