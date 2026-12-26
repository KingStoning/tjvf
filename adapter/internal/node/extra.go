package node

import (
	"math"
	"strconv"
)

// 系统信息与补充指标。旧版采集程序没有这些项目，对应字段为空。
const (
	Load1     Metric = "load1"
	Load5     Metric = "load5"
	Load15    Metric = "load15"
	SwapPct   Metric = "swap_pct"
	Procs     Metric = "procs"
	TCPConns  Metric = "tcp_conns"
	UDPConns  Metric = "udp_conns"
	Temp      Metric = "temp"
	CPUCores  Metric = "cpu_cores"
	MemTotal  Metric = "mem_total"
	DiskTotal Metric = "disk_total"
)

// Extra 是补充字段，并入 Node 输出。
type Extra struct {
	Load1          *float64 `json:"load1"`
	Load5          *float64 `json:"load5"`
	Load15         *float64 `json:"load15"`
	SwapPct        *float64 `json:"swapPct"`
	ProcessCount   *int64   `json:"processCount"`
	TCPConns       *int64   `json:"tcpConns"`
	UDPConns       *int64   `json:"udpConns"`
	TempC          *float64 `json:"tempC"`
	CPUCores       *int64   `json:"cpuCores"`
	MemTotalBytes  *int64   `json:"memTotalBytes"`
	DiskTotalBytes *int64   `json:"diskTotalBytes"`
	// 本月流量由适配服务定期统计，不来自最新读数，失联时仍然保留。为空表示尚未统计或没有数据。
	MonthRxBytes *int64 `json:"monthRxBytes"`
	MonthTxBytes *int64 `json:"monthTxBytes"`
}

func extra(ok func(Metric) (Item, bool)) Extra {
	return Extra{
		Load1: decimal(0, 1e6)(ok(Load1)), Load5: decimal(0, 1e6)(ok(Load5)), Load15: decimal(0, 1e6)(ok(Load15)),
		SwapPct:      percent(ok(SwapPct)),
		ProcessCount: integer(ok(Procs)), TCPConns: integer(ok(TCPConns)), UDPConns: integer(ok(UDPConns)),
		TempC:    decimal(-60, 250)(ok(Temp)),
		CPUCores: positive(ok(CPUCores)), MemTotalBytes: positive(ok(MemTotal)), DiskTotalBytes: positive(ok(DiskTotal)),
	}
}

// extraCapabilities 只列出实际有数据的项目：模板总是带有这些监控项，设备未必提供。
func (h *Host) extraCapabilities() []string {
	var caps []string
	for _, c := range []struct {
		m    Metric
		name string
	}{{Load1, "load"}, {SwapPct, "swap"}, {Procs, "procs"}, {TCPConns, "conns"}, {Temp, "temp"}} {
		if it, ok := h.Items[c.m]; ok && it.LastClock > 0 {
			caps = append(caps, c.name)
		}
	}
	return caps
}

// decimal 保留两位小数，超出合理范围视为未知。
func decimal(lo, hi float64) func(Item, bool) *float64 {
	return func(it Item, ok bool) *float64 {
		if !ok {
			return nil
		}
		v, err := strconv.ParseFloat(it.LastValue, 64)
		if err != nil || math.IsNaN(v) || v < lo || v > hi {
			return nil
		}
		v = math.Round(v*100) / 100
		return &v
	}
}

// positive 用于核数与容量，0 说明没有读到。
func positive(it Item, ok bool) *int64 {
	v := integer(it, ok)
	if v != nil && *v == 0 {
		return nil
	}
	return v
}
