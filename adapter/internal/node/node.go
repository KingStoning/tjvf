// Package node 把 Zabbix 主机与监控项归一为面板使用的设备模型。
package node

import (
	"math"
	"strconv"
	"time"
)

// State 是设备对外展示的状态。
type State string

const (
	Online      State = "online"       // 正常：最近心跳不超过 2T
	Delayed     State = "delayed"      // 延迟：超过 2T，不超过 3T
	Offline     State = "offline"      // 失联：超过 3T
	Pending     State = "pending"      // 待接入：从未收到数据
	SourceError State = "source_error" // 采集异常：网关、中心端或上游 API 故障
	Reachable   State = "reachable"    // 可达：只检查网络可达性
)

// States 列出全部合法状态，用于校验查询参数。
var States = []State{Online, Delayed, Offline, Pending, SourceError, Reachable}

// Metric 是模板用标签 metric 声明的逻辑指标名。
type Metric string

const (
	Heartbeat    Metric = "heartbeat"
	LastReport   Metric = "last_report"
	CPUPct       Metric = "cpu_pct"
	MemPct       Metric = "mem_pct"
	MemEstimated Metric = "mem_estimated"
	DiskPct      Metric = "disk_pct"
	DiskAvail    Metric = "disk_avail"
	DiskStateM   Metric = "disk_state"
	DiskMount    Metric = "disk_mount"
	NetRx        Metric = "net_rx"
	NetTx        Metric = "net_tx"
	Uptime       Metric = "uptime"
	ReachableM   Metric = "reachable"
)

const (
	defaultInterval = 60
	// slowRefresh 是“丢弃未变化值”监控项的最长静默时间：模板每小时强制留一个值，另留余量。
	slowRefresh = 2 * time.Hour
)

// Group 是设备所属的展示分组。
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Item 是逻辑指标对应的 Zabbix 监控项及其最新值。
type Item struct {
	ID        string
	ValueType int
	LastClock int64
	LastValue string
	Supported bool
	Interval  int // 秒，0 表示沿用设备采样周期
}

// Host 是一次快照中的单台主机。
type Host struct {
	HostID      string
	ID          string // 技术名称，稳定设备 ID
	Name        string
	Groups      []Group
	Interval    int
	Source      string
	Role        string
	Gateway     string
	Verified    bool
	Maintenance bool
	Items       map[Metric]Item
	// ArchivedReport 是最新值窗口之外查到的最后上报时间，0 表示没有。
	ArchivedReport int64
	// ArchivedIP 是最新值窗口之外查到的最后来源地址，长期失联的设备据此显示最后一次的地址。
	ArchivedIP string
	// ObservedIP 是自动记录的地址（SNMP/可达性的登记地址，或 Agent 接入时的来源地址）。
	ObservedIP string
	// ManualIP 是管理员手动填写的地址，优先于自动地址。
	ManualIP string
}

// Node 是对外返回的设备。字段为空表示未知，绝不以 0 代替。
type Node struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	State          State      `json:"state"`
	IntervalSec    int        `json:"intervalSec"`
	AsOf           *time.Time `json:"asOf"`
	CPUPct         *float64   `json:"cpuPct"`
	MemPct         *float64   `json:"memPct"`
	MemEstimated   bool       `json:"memEstimated"`
	DiskPct        *float64   `json:"diskPct"`
	DiskState      string     `json:"diskState"`
	DiskMount      string     `json:"diskMount"`
	DiskAvailBytes *int64     `json:"diskAvailBytes"`
	RxBps          *int64     `json:"rxBps"`
	TxBps          *int64     `json:"txBps"`
	UptimeSec      *int64     `json:"uptimeSec"`
	Groups         []Group    `json:"groups"`
	Capabilities   []string   `json:"capabilities"`
	Maintenance    bool       `json:"maintenance"`
	Stale          bool       `json:"stale"`
	Probe          string     `json:"probe,omitempty"`
	ProbeVersion   *string    `json:"probeVersion"` // 为空表示采集程序没有报告版本
	IP             *string    `json:"ip"`           // 显示地址，为空表示未知
	IPManual       bool       `json:"ipManual,omitempty"`
	Country        string     `json:"country,omitempty"` // ISO 3166-1 alpha-2，离线库解析，为空表示未知/内网
	Extra
}

// Upstream 描述计算状态时采集链路的健康情况。
type Upstream struct {
	APIDown     bool // Zabbix API 最近一次刷新失败
	CenterDown  bool // Zabbix Server 自身心跳停止
	GatewayDown bool // 该设备所属网关失联或仍在恢复窗口内
}

// Period 返回采样周期。
func (h *Host) Period() time.Duration {
	if h.Interval <= 0 {
		return defaultInterval * time.Second
	}
	return time.Duration(h.Interval) * time.Second
}

// ReachabilityOnly 表示设备没有心跳项，仅能检查网络可达性。
func (h *Host) ReachabilityOnly() bool {
	_, hb := h.Items[Heartbeat]
	_, ping := h.Items[ReachableM]
	return !hb && ping
}

// LastSeen 返回中心端最近一次收到有效心跳的 Unix 时间，0 表示从未收到。
func (h *Host) LastSeen() int64 {
	if h.ReachabilityOnly() {
		it := h.Items[ReachableM]
		if it.LastValue == "1" {
			return it.LastClock
		}
		return 0
	}
	if c := h.Items[Heartbeat].LastClock; c > 0 {
		return c
	}
	return h.ArchivedReport
}

// StateAt 计算设备状态。边界取“不超过”：恰好 2T 仍为正常，恰好 3T 仍为延迟。
func (h *Host) StateAt(now time.Time, up Upstream) State {
	period := h.Period()
	if h.ReachabilityOnly() {
		it := h.Items[ReachableM]
		switch {
		case it.LastClock == 0:
			return Pending
		case up.APIDown || up.CenterDown || age(now, it.LastClock) > 3*period:
			// 可达性由中心端主动检查，结果过期说明检查本身停了。
			return SourceError
		case it.LastValue == "1":
			return Reachable
		default:
			return Offline
		}
	}
	seen := h.LastSeen()
	if seen == 0 {
		return Pending
	}
	if up.APIDown {
		return SourceError
	}
	a := age(now, seen)
	if a <= 2*period {
		return Online
	}
	if up.CenterDown || up.GatewayDown {
		return SourceError
	}
	if a <= 3*period {
		return Delayed
	}
	return Offline
}

func age(now time.Time, clock int64) time.Duration {
	d := now.Sub(time.Unix(clock, 0))
	if d < 0 {
		return 0
	}
	return d
}

// View 生成对外模型。失联与待接入时指标置空；采集异常时保留旧值并标记 stale。
func (h *Host) View(now time.Time, up Upstream) Node {
	state := h.StateAt(now, up)
	n := Node{
		ID:           h.ID,
		Name:         h.Name,
		State:        state,
		IntervalSec:  int(h.Period() / time.Second),
		Groups:       h.Groups,
		Capabilities: h.capabilities(),
		Maintenance:  h.Maintenance,
		Stale:        state == SourceError,
		DiskState:    "unknown",
	}
	if seen := h.LastSeen(); seen > 0 {
		t := time.Unix(seen, 0).UTC()
		n.AsOf = &t
	}
	p := h.Probe()
	if n.Probe = p.Type; p.Version != "" {
		n.ProbeVersion = &p.Version
	}
	if ip, manual := h.Address(); ip != "" {
		n.IP, n.IPManual = &ip, manual
	}
	if state == Offline || state == Pending || state == Reachable {
		return n
	}
	// 采集异常时不判断新鲜度：值连同时间戳原样保留，由 stale 提示。
	ok := func(m Metric) (Item, bool) {
		it, found := h.Items[m]
		if !found || !it.Supported || it.LastClock == 0 {
			return it, false
		}
		return it, n.Stale || age(now, it.LastClock) <= h.maxAge(m, it)
	}
	n.CPUPct = percent(ok(CPUPct))
	n.MemPct = percent(ok(MemPct))
	if it, valid := ok(MemEstimated); valid && n.MemPct != nil {
		n.MemEstimated = it.LastValue == "1"
	}
	n.RxBps = integer(ok(NetRx))
	n.TxBps = integer(ok(NetTx))
	n.UptimeSec = integer(ok(Uptime))
	n.Extra = extra(ok)
	n.DiskPct = percent(ok(DiskPct))
	n.DiskAvailBytes = integer(ok(DiskAvail))
	if it, valid := ok(DiskMount); valid {
		n.DiskMount = it.LastValue
	}
	if it, valid := ok(DiskStateM); valid {
		n.DiskState = diskStateName(it.LastValue)
	} else if n.DiskPct != nil {
		n.DiskState = "ok"
	}
	if n.DiskState == "missing" || n.DiskState == "error" {
		n.DiskPct, n.DiskAvailBytes = nil, nil
	}
	return n
}

func (h *Host) maxAge(m Metric, it Item) time.Duration {
	switch m {
	case MemEstimated, DiskStateM, DiskMount, CPUCores, MemTotal, DiskTotal:
		return slowRefresh
	}
	return 3 * h.MetricPeriod(it)
}

// MetricPeriod 返回指标自身的采样周期，数据盘通常比其他指标慢。
func (h *Host) MetricPeriod(it Item) time.Duration {
	if it.Interval > 0 {
		return time.Duration(it.Interval) * time.Second
	}
	return h.Period()
}

func (h *Host) capabilities() []string {
	if h.ReachabilityOnly() {
		return []string{"reachability"}
	}
	caps := []string{}
	for _, c := range []struct {
		m    Metric
		name string
	}{{CPUPct, "cpu"}, {MemPct, "mem"}, {DiskPct, "disk"}, {NetRx, "net"}, {Uptime, "uptime"}} {
		if _, ok := h.Items[c.m]; ok {
			caps = append(caps, c.name)
		}
	}
	return append(caps, h.extraCapabilities()...)
}

func diskStateName(v string) string {
	switch v {
	case "0":
		return "ok"
	case "1":
		return "readonly"
	case "2":
		return "missing"
	default:
		return "error"
	}
}

func percent(it Item, ok bool) *float64 {
	if !ok {
		return nil
	}
	v, err := strconv.ParseFloat(it.LastValue, 64)
	if err != nil || math.IsNaN(v) || v < 0 || v > 100 {
		return nil
	}
	v = math.Round(v*100) / 100
	return &v
}

func integer(it Item, ok bool) *int64 {
	if !ok {
		return nil
	}
	v, err := strconv.ParseFloat(it.LastValue, 64)
	if err != nil || math.IsNaN(v) || v < 0 || v > math.MaxInt64/2 {
		return nil
	}
	i := int64(math.Round(v))
	return &i
}
