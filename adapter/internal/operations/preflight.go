package operations

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/updater"
)

// 预检的原因代码。以 _unknown 结尾的表示关键条件未知，同样暂停。
const (
	codeNotApplicable   = "not_applicable"
	codeNoUpdater       = "no_updater"
	codeService         = "service_unavailable"
	codeOffline         = "offline"
	codeMonitoring      = "monitoring_unknown"
	codeUpdaterOffline  = "updater_offline"
	codeMismatch        = "component_mismatch"
	codeWrongComponent  = "wrong_component"
	codeVersionUnknown  = "version_unknown"
	codeCurrent         = "already_current"
	codeReleaseMissing  = "release_missing"
	codeDigest          = "digest_mismatch"
	codeSignature       = "signature_invalid"
	codeSignatureUnk    = "signature_unknown"
	codeProfile         = "profile_unknown"
	codeEvidence        = "not_verified_here"
	codeDiskFull        = "disk_full"
	codeDiskReadonly    = "disk_readonly"
	codeDiskMissing     = "disk_missing"
	codeSpace           = "space_low"
	codeSpaceUnknown    = "space_unknown"
	codePower           = "power_low"
	codePowerUnknown    = "power_unknown"
	codeRollback        = "no_rollback"
	codeRollbackUnknown = "rollback_unknown"
	codeBusy            = "another_task"
)

const fullDisk = 95 // 与告警阈值、采集器安装检查一致

// reason 是一条暂缓的原因。
type reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var reasonText = map[string]string{
	codeNotApplicable: "设备上没有采集程序", codeNoUpdater: "设备没有接入更新服务，需由设备管理员完成首次接入",
	codeService: "更新服务暂时不可用，无法判断", codeOffline: "设备离线", codeMonitoring: "监控数据暂不可信，无法确认设备是否在线",
	codeUpdaterOffline: "更新服务联系不上这台设备", codeMismatch: "更新服务登记的程序与监控看到的不同，请先核对设备身份",
	codeWrongComponent: "所选版本不适用于设备上的程序，传统 Agent 与 Agent 2 不互相替换", codeVersionUnknown: "当前版本未知",
	codeCurrent: "已经是目标版本", codeReleaseMissing: "更新服务中没有这个版本", codeDigest: "更新服务中的安装包与已批准的摘要不一致",
	codeSignature: "安装包签名无效", codeSignatureUnk: "安装包签名没有核验", codeProfile: "设备的软硬件信息不完整",
	codeEvidence: "目标版本没有在这个软硬件组合上验证过", codeDiskFull: "磁盘已满或将满，不会自动清理", codeDiskReadonly: "数据分区只读",
	codeDiskMissing: "数据分区没有挂载", codeSpace: "剩余空间不足", codeSpaceUnknown: "剩余空间未知", codePower: "供电不满足升级条件",
	codePowerUnknown: "供电情况未知", codeRollback: "没有恢复手段", codeRollbackUnknown: "不确定能否恢复", codeBusy: "设备已有进行中的升级任务",
}

func because(code, extra string) reason {
	text := reasonText[code]
	if extra != "" {
		text += "：" + extra
	}
	return reason{code, text}
}

// fleet 是更新服务的一次快照。err 非空时设备的升级条件一律为无法判断。
type fleet struct {
	enabled  bool
	info     *updater.Info
	devices  map[string]*updater.Device
	releases map[string]*updater.Release
	err      error
}

// readiness 判断设备能否升级，不涉及具体版本。只认更新服务中按设备编号登记的记录。
func (v *view) readiness(h *node.Host, f *fleet) (string, []reason) {
	p := h.Probe()
	switch {
	case !p.Local():
		return UpdateNotApplicable, nil
	case f.err != nil:
		return UpdateUnknown, []reason{because(codeService, "")}
	}
	d := f.devices[h.ID]
	if d == nil {
		return UpdateNeedMigration, []reason{because(codeNoUpdater, "")}
	}
	if found := v.conditions(h, d); len(found) > 0 {
		return UpdateBlocked, found
	}
	return UpdateReady, nil
}

// conditions 列出设备自身不满足或未知的条件。
func (v *view) conditions(h *node.Host, d *updater.Device) []reason {
	var out []reason
	add := func(bad bool, code string) {
		if bad {
			out = append(out, because(code, ""))
		}
	}
	n := v.monitored(h)
	switch n.State {
	case node.Online, node.Delayed:
	case node.SourceError:
		add(true, codeMonitoring)
	default:
		add(true, codeOffline)
	}
	add(!d.Online, codeUpdaterOffline)
	want := map[string]string{node.TypeCollector: updater.Collector, node.TypeAgent: updater.Agent, node.TypeAgent2: updater.Agent2}[h.Probe().Type]
	add(d.Component != want, codeMismatch)
	add(d.Version == nil || *d.Version == "", codeVersionUnknown)
	add(n.DiskPct != nil && *n.DiskPct >= fullDisk, codeDiskFull)
	add(n.DiskState == "readonly", codeDiskReadonly)
	add(n.DiskState == "missing" || n.DiskState == "error", codeDiskMissing)
	add(d.FreeBytes == nil, codeSpaceUnknown)
	switch d.Power {
	case "ok":
	case "low":
		add(true, codePower)
	default:
		add(true, codePowerUnknown)
	}
	add(d.Rollback == nil, codeRollbackUnknown)
	add(d.Rollback != nil && !*d.Rollback, codeRollback)
	return out
}

// against 列出设备与目标版本之间不满足或未知的条件。
func against(d *updater.Device, rel *Release, offered map[string]*updater.Release) []reason {
	var out []reason
	add := func(bad bool, code, extra string) {
		if bad {
			out = append(out, because(code, extra))
		}
	}
	if d.Component != rel.Component {
		return []reason{because(codeWrongComponent, "")}
	}
	add(d.Version != nil && *d.Version == rel.Version, codeCurrent, "")
	o := offered[rel.ID]
	if o == nil || o.Component != rel.Component || o.Version != rel.Version {
		add(true, codeReleaseMissing, "")
	} else {
		add(o.SHA256 != rel.SHA256, codeDigest, "")
		switch o.Signature {
		case "valid":
		case "invalid":
			add(true, codeSignature, "")
		default:
			add(true, codeSignatureUnk, "")
		}
		add(d.FreeBytes != nil && *d.FreeBytes < o.RequiredBytes, codeSpace, "")
	}
	if missing := missingFields(rel.Component, d.Profile); len(missing) > 0 {
		add(true, codeProfile, "缺少 "+strings.Join(missing, "、"))
	} else {
		add(rel.evidenceFor(d.Profile) == nil, codeEvidence, describeProfile(d.Profile))
	}
	return out
}

func describeProfile(p updater.Profile) string {
	parts := []string{p.CPU}
	if p.Bits != 0 {
		parts = append(parts, fmt.Sprintf("%d 位", p.Bits))
	}
	for _, v := range []string{p.Endian, p.FloatABI, p.Kernel, p.BusyBox, p.Firmware, p.OS} {
		if v != "" {
			parts = append(parts, v)
		}
	}
	return clean(strings.Join(parts, " "), 160)
}

// preflight 对一台设备做完整预检，返回任务状态与全部原因。err 表示更新服务没有给出结论。
func (v *view) preflight(h *node.Host, d *updater.Device, err error, rel *Release, offered map[string]*updater.Release) (Status, []reason) {
	if !h.Probe().Local() {
		return StatusBlocked, []reason{because(codeNotApplicable, "")}
	}
	if errors.Is(err, updater.ErrNotFound) || err == nil && d == nil {
		return StatusNeedMigration, []reason{because(codeNoUpdater, "")}
	}
	if err != nil {
		return StatusPending, []reason{because(codeService, "")}
	}
	reasons := append(against(d, rel, offered), v.conditions(h, d)...)
	// 不适用的版本与已是目标版本最先说明，其余按发现顺序。
	slices.SortStableFunc(reasons, func(a, b reason) int { return rank(a.Code) - rank(b.Code) })
	if len(reasons) > 0 {
		return StatusBlocked, reasons
	}
	return StatusAwaiting, nil
}

func rank(code string) int {
	switch code {
	case codeWrongComponent, codeMismatch:
		return 0
	case codeCurrent:
		return 1
	case codeOffline, codeMonitoring:
		return 2
	}
	return 3
}
