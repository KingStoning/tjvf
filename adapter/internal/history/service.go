package history

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// MaxPoints 是每条曲线的点数上限，含断点标记。
const MaxPoints = 600

const maxCacheEntries = 256

// Range 是固定时间范围。
type Range struct {
	Name     string
	Duration time.Duration
	cacheFor time.Duration
	hourly   bool // 超出原始历史的保留期，使用监控中心每小时汇总的平均值
}

// Ranges 是允许查询的全部时间范围。
var Ranges = []Range{
	{"1h", time.Hour, 10 * time.Second, false},
	{"24h", 24 * time.Hour, time.Minute, false},
	{"7d", 7 * 24 * time.Hour, 5 * time.Minute, false},
	{"30d", 30 * 24 * time.Hour, 10 * time.Minute, true},
}

type metricInfo struct {
	metric  node.Metric
	unit    string
	integer bool
}

// Metrics 是允许查询的指标白名单，键与 Node 的 JSON 字段一致。
var Metrics = map[string]metricInfo{
	"cpuPct":  {node.CPUPct, "%", false},
	"memPct":  {node.MemPct, "%", false},
	"diskPct": {node.DiskPct, "%", false},
	"rxBps":   {node.NetRx, "bit/s", true},
	"txBps":   {node.NetTx, "bit/s", true},

	"load1":        {node.Load1, "", false},
	"load5":        {node.Load5, "", false},
	"load15":       {node.Load15, "", false},
	"swapPct":      {node.SwapPct, "%", false},
	"processCount": {node.Procs, "", true},
	"tcpConns":     {node.TCPConns, "", true},
	"udpConns":     {node.UDPConns, "", true},
	"tempC":        {node.Temp, "°C", false},
}

// Names 是全部指标，也是返回曲线的顺序。前 defaultMetrics 项在没有指定指标时返回，其余须点名，已有的调用方不受影响。
var Names = []string{"cpuPct", "memPct", "diskPct", "rxBps", "txBps", "load1", "load5", "load15", "swapPct", "processCount", "tcpConns", "udpConns", "tempC"}

const defaultMetrics = 5

// ErrBadRequest 表示指标或时间范围不在白名单内。
var ErrBadRequest = errors.New("unsupported metric or range")

// Series 是单个指标的曲线。Points 每项为 [毫秒时间戳, 值]，值为 null 表示断点。
type Series struct {
	Metric      string   `json:"metric"`
	Unit        string   `json:"unit"`
	IntervalSec int      `json:"intervalSec"`
	Downsampled bool     `json:"downsampled"`
	Points      []Sample `json:"points"`
}

// Sample 序列化为 [t, value|null]。
type Sample struct {
	T     int64
	Value *float64
}

// MarshalJSON 实现 json.Marshaler。
func (s Sample) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 32)
	b = append(b, '[')
	b = strconv.AppendInt(b, s.T, 10)
	b = append(b, ',')
	if s.Value == nil {
		b = append(b, "null"...)
	} else {
		b = strconv.AppendFloat(b, *s.Value, 'f', -1, 64)
	}
	return append(b, ']'), nil
}

// UnmarshalJSON 实现 json.Unmarshaler，供测试与压测工具使用。
func (s *Sample) UnmarshalJSON(raw []byte) error {
	var pair [2]*float64
	if err := json.Unmarshal(raw, &pair); err != nil || pair[0] == nil {
		return errors.New("invalid sample")
	}
	s.T, s.Value = int64(*pair[0]), pair[1]
	return nil
}

// Result 是一次历史查询的结果。
type Result struct {
	ID     string    `json:"id"`
	Range  string    `json:"range"`
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	AsOf   time.Time `json:"asOf"`
	Series []Series  `json:"series"`
}

// API 是本包需要的 Zabbix 调用能力。
type API interface {
	Batch(ctx context.Context, token string, calls ...zabbix.Call) error
}

// Service 查询历史并缓存压缩后的曲线。
type Service struct {
	api   API
	token func() (string, error)
	now   func() time.Time
	slots chan struct{}

	mu    sync.Mutex
	cache map[string]entry
}

type entry struct {
	result  *Result
	expires time.Time
}

// NewService 创建服务。concurrency 限制同时发往 Zabbix 的历史查询数。
func NewService(api API, token func() (string, error), concurrency int) *Service {
	return &Service{api: api, token: token, now: time.Now, slots: make(chan struct{}, concurrency), cache: map[string]entry{}}
}

// ParseQuery 校验时间范围与指标。metrics 为空时返回设备具备的基本指标：CPU、内存、磁盘与流量。
func ParseQuery(h *node.Host, rangeName, metrics string) (Range, []string, error) {
	var r Range
	for _, candidate := range Ranges {
		if candidate.Name == rangeName {
			r = candidate
		}
	}
	if r.Name == "" {
		return r, nil, ErrBadRequest
	}
	requested := map[string]bool{}
	if metrics == "" {
		for _, m := range Names[:defaultMetrics] {
			requested[m] = true
		}
	} else {
		for m := range strings.SplitSeq(metrics, ",") {
			if _, ok := Metrics[m]; !ok {
				return r, nil, ErrBadRequest
			}
			requested[m] = true
		}
	}
	var names []string
	for _, m := range Names {
		if _, ok := h.Items[Metrics[m].metric]; ok && requested[m] {
			names = append(names, m)
		}
	}
	return r, names, nil
}

// Query 返回曲线。scope 是调用者的权限范围指纹，参与缓存键，撤权后旧缓存不会命中。
func (s *Service) Query(ctx context.Context, scope string, h *node.Host, r Range, names []string) (*Result, error) {
	key := strings.Join([]string{scope, h.HostID, r.Name, strings.Join(names, ",")}, "|")
	now := s.now()
	s.mu.Lock()
	if e, ok := s.cache[key]; ok && now.Before(e.expires) {
		s.mu.Unlock()
		return e.result, nil
	}
	s.mu.Unlock()

	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	result, err := s.fetch(ctx, h, r, names, now)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) >= maxCacheEntries {
		for k, e := range s.cache {
			if now.After(e.expires) {
				delete(s.cache, k)
			}
		}
		if len(s.cache) >= maxCacheEntries {
			clear(s.cache)
		}
	}
	s.cache[key] = entry{result, now.Add(r.cacheFor)}
	return result, nil
}

type row struct {
	ItemID string `json:"itemid"`
	Clock  string `json:"clock"`
	Value  string `json:"value"`
}

func (s *Service) fetch(ctx context.Context, h *node.Host, r Range, names []string, now time.Time) (*Result, error) {
	from := now.Add(-r.Duration)
	res := &Result{ID: h.ID, Range: r.Name, From: from.UTC(), To: now.UTC(), AsOf: now.UTC(), Series: []Series{}}
	if len(names) == 0 {
		return res, nil
	}
	token, err := s.token()
	if err != nil {
		return nil, err
	}
	points := map[string][]Point{}
	historyFrom := from
	if r.hourly {
		if historyFrom, err = s.trends(ctx, token, h, names, from, now, points); err != nil {
			return nil, err
		}
	}
	// history.get 一次只能查一种值类型：浮点为 0，无符号整数为 3。
	byType := map[int][]string{}
	for _, name := range names {
		it := h.Items[Metrics[name].metric]
		byType[it.ValueType] = append(byType[it.ValueType], it.ID)
	}
	var calls []zabbix.Call
	var results []*[]row
	for _, valueType := range []int{0, 3} {
		ids := byType[valueType]
		if len(ids) == 0 {
			continue
		}
		rows := new([]row)
		results = append(results, rows)
		calls = append(calls, zabbix.Call{Method: "history.get", Out: rows, Params: map[string]any{
			"output": []string{"itemid", "clock", "value"}, "history": valueType, "itemids": ids,
			"time_from": historyFrom.Unix(), "time_till": now.Unix(), "sortfield": "clock", "sortorder": "ASC",
		}})
	}
	if err := s.api.Batch(ctx, token, calls...); err != nil {
		return nil, err
	}
	samples := points
	if r.hourly {
		samples = map[string][]Point{}
	}
	for _, rows := range results {
		for _, x := range *rows {
			clock, err1 := strconv.ParseInt(x.Clock, 10, 64)
			value, err2 := strconv.ParseFloat(x.Value, 64)
			if err1 != nil || err2 != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			samples[x.ItemID] = append(samples[x.ItemID], Point{T: clock * 1000, Value: value})
		}
	}
	if r.hourly {
		appendHours(points, samples)
	}
	for _, name := range names {
		info := Metrics[name]
		it := h.Items[info.metric]
		period := h.MetricPeriod(it)
		if r.hourly {
			period = time.Hour
		}
		raw := points[it.ID]
		reduced := Downsample(raw, period*5/2, MaxPoints)
		series := Series{Metric: name, Unit: info.unit, IntervalSec: int(period / time.Second),
			Downsampled: len(reduced) < len(raw), Points: make([]Sample, len(reduced))}
		for i, p := range reduced {
			series.Points[i] = Sample{T: p.T}
			if !p.Gap {
				v := p.Value
				if info.integer {
					v = math.Round(v)
				} else {
					v = math.Round(v*100) / 100
				}
				series.Points[i].Value = &v
			}
		}
		res.Series = append(res.Series, series)
	}
	return res, nil
}
