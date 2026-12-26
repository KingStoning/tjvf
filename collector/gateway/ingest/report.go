package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"time"

	"github.com/KingStoning/tjvf/collector/gateway/trapper"
)

var (
	bootPattern  = regexp.MustCompile(`^([0-9a-f]{32})?$`)
	mountPattern = regexp.MustCompile(`^/[!#-\[\]-~]{0,127}$`)
)

const (
	maxUptime = 20 * 366 * 86400
	maxRate   = 400_000_000_000 // 400 Gbit/s
	maxBytes  = 1 << 60
	maxAge    = 600
)

// Report 是设备上报的一条记录。指针为空表示设备端判定为未知。
type Report struct {
	Version      int      `json:"v"`
	Boot         string   `json:"boot"`
	Age          int64    `json:"age"`
	Uptime       *int64   `json:"uptime"`
	CPU          *float64 `json:"cpu"`
	Mem          *float64 `json:"mem"`
	MemEstimated bool     `json:"memEstimated"`
	Rx           *int64   `json:"rx"`
	Tx           *int64   `json:"tx"`
	Disk         *Disk    `json:"disk"`
}

// Disk 是一次磁盘采样。N 每次采样递增，用于识别重发。
type Disk struct {
	N     uint32   `json:"n"`
	Mount string   `json:"mount"`
	State int      `json:"state"`
	Pct   *float64 `json:"pct"`
	Avail *int64   `json:"avail"`
}

func decode(raw []byte) (*Report, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Report
	if err := dec.Decode(&r); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data")
	}
	return &r, r.validate()
}

func (r *Report) validate() error {
	pct := func(name string, v *float64) error {
		if v != nil && (math.IsNaN(*v) || *v < 0 || *v > 100) {
			return fmt.Errorf("%s out of range", name)
		}
		return nil
	}
	num := func(name string, v *int64, limit int64) error {
		if v != nil && (*v < 0 || *v > limit) {
			return fmt.Errorf("%s out of range", name)
		}
		return nil
	}
	errs := []error{
		pct("cpu", r.CPU), pct("mem", r.Mem), num("uptime", r.Uptime, maxUptime),
		num("rx", r.Rx, maxRate), num("tx", r.Tx, maxRate), num("age", &r.Age, maxAge),
	}
	if r.Version != 1 {
		errs = append(errs, errors.New("unsupported version"))
	}
	if !bootPattern.MatchString(r.Boot) {
		errs = append(errs, errors.New("boot invalid"))
	}
	if d := r.Disk; d != nil {
		errs = append(errs, pct("disk.pct", d.Pct), num("disk.avail", d.Avail, maxBytes))
		if d.State < 0 || d.State > 3 || !mountPattern.MatchString(d.Mount) {
			errs = append(errs, errors.New("disk invalid"))
		}
	}
	return errors.Join(errs...)
}

// bootAt 按接收时刻推算设备的开机时间，运行时间未知时返回零值。
func (r *Report) bootAt(received time.Time) time.Time {
	if r.Uptime == nil {
		return time.Time{}
	}
	return received.Add(-time.Duration(*r.Uptime+r.Age) * time.Second)
}

// sampledAt 是这条记录的采样时刻。
func (r *Report) sampledAt(received time.Time) time.Time {
	return received.Add(-time.Duration(r.Age) * time.Second)
}

// values 把记录转为 trapper 取值。未知字段不写入，由面板显示为 —。
// 心跳按网关收到的时间记录，指标按采样时间记录。
func (r *Report) values(host string, received time.Time, withDisk bool, probe, srcip string) []trapper.Value {
	sampled := r.sampledAt(received)
	out := []trapper.Value{{Host: host, Key: "lm.heartbeat", Value: "1", Clock: received.Unix(), NS: received.Nanosecond()}}
	add := func(key, value string) {
		out = append(out, trapper.Value{Host: host, Key: key, Value: value, Clock: sampled.Unix(), NS: sampled.Nanosecond()})
	}
	f := func(key string, v *float64) {
		if v != nil {
			add(key, strconv.FormatFloat(*v, 'f', 2, 64))
		}
	}
	i := func(key string, v *int64) {
		if v != nil {
			add(key, strconv.FormatInt(*v, 10))
		}
	}
	f("lm.cpu.pct", r.CPU)
	if r.Mem != nil {
		f("lm.mem.pct", r.Mem)
		add("lm.mem.estimated", map[bool]string{true: "1", false: "0"}[r.MemEstimated])
	}
	i("lm.net.rx", r.Rx)
	i("lm.net.tx", r.Tx)
	i("lm.uptime", r.Uptime)
	if r.Boot != "" {
		add("lm.boot", r.Boot)
	}
	if probe != "" {
		add("lm.probe", probe)
	}
	if srcip != "" {
		// 网关看到的来源地址。走公网的设备是公网 IP,内网设备是内网 IP。模板按小时去重,只在变化时留痕。
		add("lm.srcip", srcip)
	}
	if r.Disk != nil && withDisk {
		f("lm.disk.pct", r.Disk.Pct)
		i("lm.disk.avail", r.Disk.Avail)
		add("lm.disk.state", strconv.Itoa(r.Disk.State))
		add("lm.disk.mount", r.Disk.Mount)
	}
	return out
}
