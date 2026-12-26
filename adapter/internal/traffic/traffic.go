// Package traffic 由监控中心的趋势数据统计每台设备的流量。
//
// 监控中心保存的是速率：每小时的平均速率与采样次数。一小时的流量 = 平均速率 × 有采样的时长，
// 有采样的时长 = 采样次数 × 采样周期，最多一小时。设备失联期间没有采样，不计入也不推算，
// 因此结果可能略少于运营商的计量，后者还包含链路层开销。
package traffic

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

const (
	// Days 是逐日统计的天数，含当天。
	Days = 30

	refreshEvery = 10 * time.Minute // 有人查看时，后台重新统计的间隔
	reuseFor     = time.Minute      // 查看单台设备时，可直接使用的统计的最长时间
	retryAfter   = time.Minute
	idleAfter    = 5 * time.Minute
	chunkSize    = 25            // 后台每次向监控中心查询的设备数
	settleAfter  = 3 * time.Hour // 早于此的小时不再变化，之后只查询更近的部分
	rawHours     = 2             // 趋势在整点后才写入，最近几个小时由原始数据补齐
	dayFormat    = "2006-01-02"
)

// API 是本包需要的 Zabbix 调用能力。
type API interface {
	Batch(ctx context.Context, token string, calls ...zabbix.Call) error
}

// Day 是一天的流量，为空表示当天没有数据。
type Day struct {
	Date    string `json:"date"`
	RxBytes *int64 `json:"rxBytes"`
	TxBytes *int64 `json:"txBytes"`
}

// Month 是本月从 1 日零点至今的流量。
type Month struct {
	From    string `json:"from"`
	RxBytes *int64 `json:"rxBytes"`
	TxBytes *int64 `json:"txBytes"`
}

// Report 是单台设备的流量统计。
type Report struct {
	ID       string    `json:"id"`
	TimeZone string    `json:"timeZone"`
	AsOf     time.Time `json:"asOf"`
	Month    Month     `json:"month"`
	Days     []Day     `json:"days"`
}

// Service 可并发使用。为 nil 时 Watch 与 MonthOf 不做任何事。
type Service struct {
	api   API
	token func() (string, error)
	loc   *time.Location
	now   func() time.Time
	slots chan struct{} // 限制同时发往监控中心的查询

	mu       sync.Mutex
	usage    map[string]*usage // 键为 Zabbix 主机编号
	hosts    []*node.Host
	accessed time.Time
	failedAt time.Time
}

// usage 是一台设备的统计，创建后只读。
type usage struct {
	at     time.Time
	rx, tx counter
}

// counter 按日期累计一个方向的字节数。
type counter struct {
	item    string
	since   int64 // 统计的起点
	settled int64 // 早于此的小时已计入 fixed
	fixed   map[string]float64
	recent  map[string]float64
}

// New 创建服务。loc 决定每天与每月从何时开始。
func New(api API, token func() (string, error), loc *time.Location) *Service {
	return &Service{api: api, token: token, loc: loc, now: time.Now, slots: make(chan struct{}, 2), usage: map[string]*usage{}}
}

// Watch 登记当前的全部设备，供后台统计。由列表接口调用，不等待统计。
func (s *Service) Watch(hosts []*node.Host) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hosts, s.accessed = hosts, s.now()
}

// MonthOf 返回已统计好的本月流量，没有时为空，不触发查询。
func (s *Service) MonthOf(hostID string) (rx, tx *int64) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	u := s.usage[hostID]
	s.mu.Unlock()
	if u == nil {
		return nil, nil
	}
	month := s.now().In(s.loc).Format("2006-01")
	return u.rx.month(month), u.tx.month(month)
}

// Of 返回单台设备的统计。
func (s *Service) Of(ctx context.Context, h *node.Host) (*Report, error) {
	s.mu.Lock()
	u := s.usage[h.HostID]
	s.mu.Unlock()
	if u == nil || s.now().Sub(u.at) >= reuseFor {
		if err := s.load(ctx, []*node.Host{h}); err != nil {
			return nil, err
		}
		s.mu.Lock()
		u = s.usage[h.HostID]
		s.mu.Unlock()
		if u == nil { // 设备恰好在统计期间被移出列表
			return nil, zabbix.ErrUnavailable
		}
	}
	today := s.now().In(s.loc)
	r := &Report{ID: h.ID, TimeZone: s.loc.String(), AsOf: u.at.UTC().Truncate(time.Second), Days: make([]Day, 0, Days)}
	month := today.Format("2006-01")
	r.Month = Month{From: month + "-01", RxBytes: u.rx.month(month), TxBytes: u.tx.month(month)}
	for i := Days - 1; i >= 0; i-- {
		date := today.AddDate(0, 0, -i).Format(dayFormat)
		r.Days = append(r.Days, Day{Date: date, RxBytes: u.rx.day(date), TxBytes: u.tx.day(date)})
	}
	return r, nil
}

// Run 在有人查看期间定期统计全部设备。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.refresh(ctx)
		}
	}
}

func (s *Service) refresh(ctx context.Context) {
	now := s.now()
	s.mu.Lock()
	if now.Sub(s.accessed) > idleAfter || now.Sub(s.failedAt) < retryAfter {
		s.mu.Unlock()
		return
	}
	known := make(map[string]bool, len(s.hosts))
	var due []*node.Host
	for _, h := range s.hosts {
		known[h.HostID] = true
		if u := s.usage[h.HostID]; measured(h) && (u == nil || now.Sub(u.at) >= refreshEvery) {
			due = append(due, h)
		}
	}
	maps.DeleteFunc(s.usage, func(id string, _ *usage) bool { return !known[id] })
	s.mu.Unlock()
	for part := range slices.Chunk(due, chunkSize) {
		if err := s.load(ctx, part); err != nil {
			if !errors.Is(err, context.Canceled) {
				slog.Warn("流量统计失败，稍后重试", "error", err)
			}
			s.mu.Lock()
			s.failedAt = s.now()
			s.mu.Unlock()
			return
		}
	}
}

func measured(h *node.Host) bool {
	_, rx := h.Items[node.NetRx]
	_, tx := h.Items[node.NetTx]
	return rx || tx
}

type trendRow struct {
	ItemID string `json:"itemid"`
	Clock  string `json:"clock"`
	Num    string `json:"num"`
	Avg    string `json:"value_avg"`
}

type rawRow struct {
	ItemID string `json:"itemid"`
	Clock  string `json:"clock"`
	Value  string `json:"value"`
}

// load 统计一组设备。已经固定的部分沿用上次的结果，只查询之后的小时。
func (s *Service) load(ctx context.Context, hosts []*node.Host) error {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	now := s.now()
	local := now.In(s.loc)
	since := time.Date(local.Year(), local.Month(), local.Day()-(Days-1), 0, 0, 0, 0, s.loc)
	if first := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, s.loc); first.Before(since) {
		since = first
	}
	boundary := now.Add(-settleAfter).Truncate(time.Hour).Unix()

	next := make(map[string]*usage, len(hosts))
	byItem := map[string]*counter{}
	period := map[string]float64{}
	byType := map[int][]string{}
	from := now.Unix()
	s.mu.Lock()
	for _, h := range hosts {
		u, old := &usage{at: now}, s.usage[h.HostID]
		next[h.HostID] = u
		for _, side := range []struct {
			metric node.Metric
			to     *counter
			last   func(*usage) *counter
		}{{node.NetRx, &u.rx, func(u *usage) *counter { return &u.rx }}, {node.NetTx, &u.tx, func(u *usage) *counter { return &u.tx }}} {
			it, ok := h.Items[side.metric]
			if !ok {
				continue
			}
			*side.to = counter{item: it.ID, since: since.Unix(), settled: since.Unix(), fixed: map[string]float64{}, recent: map[string]float64{}}
			// 起点每天变化一次，届时重新统计，补上迟到的数据。
			if old != nil && side.last(old).item == it.ID && side.last(old).since == since.Unix() {
				side.to.settled, side.to.fixed = side.last(old).settled, maps.Clone(side.last(old).fixed)
			}
			byItem[it.ID], period[it.ID] = side.to, h.MetricPeriod(it).Seconds()
			byType[it.ValueType] = append(byType[it.ValueType], it.ID)
			from = min(from, side.to.settled)
		}
	}
	s.mu.Unlock()

	if len(byItem) > 0 {
		token, err := s.token()
		if err != nil {
			return err
		}
		var trends []trendRow
		calls := []zabbix.Call{{Method: "trend.get", Out: &trends, Params: map[string]any{
			"output": []string{"itemid", "clock", "num", "value_avg"}, "itemids": slices.Sorted(maps.Keys(byItem)),
			"time_from": from, "time_till": now.Unix()}}}
		rawFrom := now.Truncate(time.Hour).Add(-rawHours * time.Hour).Unix()
		raws := make([][]rawRow, 0, len(byType))
		for _, valueType := range slices.Sorted(maps.Keys(byType)) {
			raws = append(raws, nil)
			calls = append(calls, zabbix.Call{Method: "history.get", Params: map[string]any{
				"output": []string{"itemid", "clock", "value"}, "history": valueType, "itemids": byType[valueType],
				"time_from": max(rawFrom, since.Unix()), "time_till": now.Unix()}})
		}
		for i := range raws {
			calls[i+1].Out = &raws[i]
		}
		if err := s.api.Batch(ctx, token, calls...); err != nil {
			return err
		}
		covered := map[string]map[int64]bool{} // 已有趋势的小时，不再用原始数据
		add := func(item string, hour int64, avg, samples float64) {
			c := byItem[item]
			if c == nil || hour < c.settled {
				return
			}
			bytes := avg / 8 * min(samples*period[item], 3600)
			if math.IsNaN(bytes) || math.IsInf(bytes, 0) || bytes < 0 {
				return
			}
			date, into := time.Unix(hour, 0).In(s.loc).Format(dayFormat), c.recent
			if hour < boundary {
				into = c.fixed
			}
			into[date] += bytes
		}
		for _, r := range trends {
			hour, err1 := strconv.ParseInt(r.Clock, 10, 64)
			num, err2 := strconv.ParseFloat(r.Num, 64)
			avg, err3 := strconv.ParseFloat(r.Avg, 64)
			if err1 != nil || err2 != nil || err3 != nil {
				continue
			}
			if hour >= rawFrom {
				if covered[r.ItemID] == nil {
					covered[r.ItemID] = map[int64]bool{}
				}
				covered[r.ItemID][hour] = true
			}
			add(r.ItemID, hour, avg, num)
		}
		type bucket struct {
			item string
			hour int64
		}
		sums, counts := map[bucket]float64{}, map[bucket]float64{}
		for _, rows := range raws {
			for _, r := range rows {
				clock, err1 := strconv.ParseInt(r.Clock, 10, 64)
				value, err2 := strconv.ParseFloat(r.Value, 64)
				if b := (bucket{r.ItemID, clock - clock%3600}); err1 == nil && err2 == nil && !covered[r.ItemID][b.hour] {
					sums[b] += value
					counts[b]++
				}
			}
		}
		for b, n := range counts {
			add(b.item, b.hour, sums[b]/n, n)
		}
		for _, c := range byItem {
			c.settled = max(c.settled, boundary)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.usage, next)
	return nil
}

func (c *counter) day(date string) *int64 {
	fixed, ok1 := c.fixed[date]
	recent, ok2 := c.recent[date]
	if !ok1 && !ok2 {
		return nil
	}
	v := int64(math.Round(fixed + recent))
	return &v
}

func (c *counter) month(prefix string) *int64 {
	var sum int64
	found := false
	for _, days := range []map[string]float64{c.fixed, c.recent} {
		for date, v := range days {
			if date[:7] == prefix {
				sum, found = sum+int64(math.Round(v)), true
			}
		}
	}
	if !found {
		return nil
	}
	return &sum
}
