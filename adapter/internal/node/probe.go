package node

import (
	"cmp"
	"strings"
	"time"
)

// 描述采集程序与设备身份的项目，变化很少，不参与读数。
const (
	BootID       Metric = "boot_id"
	ProbeInfo    Metric = "probe"         // 采集器：版本 构建目标 内核 机器类型
	ProbeVersion Metric = "probe_version" // 以下四项来自官方 Agent
	ProbeVariant Metric = "probe_variant"
	ProbeOS      Metric = "probe_os"
	ProbeArch    Metric = "probe_arch"
	SrcIP        Metric = "srcip" // 实时来源地址：采集器由网关记录，Agent 由面板入口告知
)

// 采集程序的类型。
const (
	TypeCollector = "collector"
	TypeAgent     = "agent"
	TypeAgent2    = "agent2"
	TypeSNMP      = "snmpv3"
	TypePing      = "reachability"
)

// Probe 是设备上的采集程序。空字段表示未知。
type Probe struct {
	Type    string
	Version string
	ABI     string // 采集器的构建目标
	Kernel  string
	Machine string
	OS      string
	SeenAt  time.Time // 版本的观测时间
}

// Local 表示设备上装有采集程序。SNMP 与可达性检查由中心端发起，设备上没有程序。
func (p Probe) Local() bool {
	return p.Type == TypeCollector || p.Type == TypeAgent || p.Type == TypeAgent2
}

// describe 取出仍然有效的描述项。设备一直在上报而该项不再更新，说明采集程序已换成不提供该项的版本，
// 此时保留旧值会误导升级判断。
func (h *Host) describe(m Metric) (string, time.Time) {
	it, ok := h.Items[m]
	if !ok || !it.Supported || it.LastClock == 0 || h.LastSeen()-it.LastClock > int64(slowRefresh/time.Second) {
		return "", time.Time{}
	}
	return strings.TrimSpace(it.LastValue), time.Unix(it.LastClock, 0).UTC()
}

// Probe 返回采集程序的已知信息。
func (h *Host) Probe() Probe {
	p := Probe{Type: h.Source}
	switch h.Source {
	case TypeCollector:
		v, at := h.describe(ProbeInfo)
		if f := strings.Fields(v); len(f) == 4 {
			p.Version, p.ABI, p.Kernel, p.Machine, p.SeenAt = f[0], known(f[1]), known(f[2]), known(f[3]), at
		}
	case TypeAgent:
		p.Version, p.SeenAt = h.describe(ProbeVersion)
		p.OS, _ = h.describe(ProbeOS)
		p.Machine, _ = h.describe(ProbeArch)
		if v, _ := h.describe(ProbeVariant); v == "2" {
			p.Type = TypeAgent2
		}
	}
	return p
}

func known(v string) string {
	if v == "-" {
		return ""
	}
	return v
}

// Boot 返回设备当前的开机标识，32 位十六进制。没有或不是最近上报的返回空。
func (h *Host) Boot() string {
	v, _ := h.describe(BootID)
	return NormalizeBoot(v)
}

// NormalizeBoot 去掉连字符并核对格式。
func NormalizeBoot(v string) string {
	v = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(v), "-", ""))
	if len(v) != 32 || strings.Trim(v, "0123456789abcdef") != "" {
		return ""
	}
	return v
}

// Address 返回设备的显示地址及其是否为手动填写。
// 优先级：手动 > 实时来源地址 > 失联前最后的来源地址 > 自动记录的地址。
func (h *Host) Address() (string, bool) {
	if h.ManualIP != "" {
		return h.ManualIP, true
	}
	if it, ok := h.Items[SrcIP]; ok && it.Supported && strings.TrimSpace(it.LastValue) != "" {
		return strings.TrimSpace(it.LastValue), false
	}
	return cmp.Or(h.ArchivedIP, h.ObservedIP), false
}
