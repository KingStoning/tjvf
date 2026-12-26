package traffic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

type obj = map[string]any

// center 按条件返回趋势与原始数据，并记录每次查询的起点。
type center struct {
	trends, raws []obj
	from         []int64
	err          error
}

func (c *center) Batch(_ context.Context, _ string, calls ...zabbix.Call) error {
	if c.err != nil {
		return c.err
	}
	for _, call := range calls {
		p := call.Params.(map[string]any)
		rows, ids := c.raws, p["itemids"].([]string)
		if call.Method == "trend.get" {
			rows, c.from = c.trends, append(c.from, p["time_from"].(int64))
		}
		out := []obj{}
		for _, r := range rows {
			clock, _ := strconv.ParseInt(r["clock"].(string), 10, 64)
			if slices.Contains(ids, r["itemid"].(string)) && clock >= p["time_from"].(int64) && clock <= p["time_till"].(int64) {
				out = append(out, r)
			}
		}
		raw, _ := json.Marshal(out)
		if err := json.Unmarshal(raw, call.Out); err != nil {
			return err
		}
	}
	return nil
}

func trend(item string, at time.Time, num int, avg float64) obj {
	return obj{"itemid": item, "clock": fmt.Sprint(at.Unix()), "num": fmt.Sprint(num), "value_avg": fmt.Sprint(avg)}
}

func vps(id string) *node.Host {
	return &node.Host{HostID: id, ID: "vps-" + id, Interval: 60, Items: map[node.Metric]node.Item{
		node.NetRx: {ID: id + "rx", ValueType: 3}, node.NetTx: {ID: id + "tx", ValueType: 3}}}
}

var shanghai = time.FixedZone("Asia/Shanghai", 8*3600)

func setup(at time.Time) (*Service, *center) {
	c := &center{}
	s := New(c, func() (string, error) { return "t", nil }, shanghai)
	s.now = func() time.Time { return at }
	return s, c
}

func value(v *int64) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(*v)
}

func TestReportByLocalDayAndMonth(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 30, 0, 0, shanghai)
	s, c := setup(at)
	day := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, shanghai) }
	c.trends = []obj{
		trend("1rx", time.Date(2026, 11, 30, 23, 0, 0, 0, shanghai), 60, 8000), // 上月最后一小时
		trend("1rx", day(1, 0), 60, 8000),                                      // 每小时 1000 B/s × 3600 s
		trend("1rx", day(1, 5), 15, 8000),                                      // 只有 15 分钟有采样，其余失联
		trend("1rx", day(1, 6), 63, 8000),                                      // 采样抖动，不超过一小时
		trend("1rx", day(2, 9), 60, 800),
		trend("1tx", day(1, 0), 60, 0), // 有采样但没有流量，是 0 而不是未知
	}
	for m := range 30 { // 当前小时尚无趋势；上一小时已有趋势，原始数据不能重复计入
		c.raws = append(c.raws, obj{"itemid": "1rx", "clock": fmt.Sprint(day(2, 10).Add(time.Duration(m) * time.Minute).Unix()), "value": "8000"},
			obj{"itemid": "1rx", "clock": fmt.Sprint(day(2, 9).Add(time.Duration(m) * time.Minute).Unix()), "value": "999999"})
	}
	r, err := s.Of(context.Background(), vps("1"))
	if err != nil {
		t.Fatal(err)
	}
	const hour = 3_600_000
	if got := value(r.Month.RxBytes); got != fmt.Sprint(hour+hour/4+hour+hour/10+1_800_000) || r.Month.From != "2026-12-01" || value(r.Month.TxBytes) != "0" {
		t.Errorf("month: %s %s from %s", got, value(r.Month.TxBytes), r.Month.From)
	}
	byDate := map[string]Day{}
	for _, d := range r.Days {
		byDate[d.Date] = d
	}
	if len(r.Days) != Days || r.Days[Days-1].Date != "2026-12-02" || r.Days[0].Date != "2026-11-03" {
		t.Errorf("days: %d %s–%s", len(r.Days), r.Days[0].Date, r.Days[Days-1].Date)
	}
	for date, want := range map[string]string{"2026-11-30": "3600000", "2026-12-01": "8100000", "2026-12-02": "2160000", "2026-11-20": "null"} {
		if got := value(byDate[date].RxBytes); got != want {
			t.Errorf("%s: %s, want %s", date, got, want)
		}
	}
}

func TestRefreshOnlyReadsNewHours(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 5, 0, 0, shanghai)
	s, c := setup(at)
	for h := range 400 {
		c.trends = append(c.trends, trend("1rx", at.Truncate(time.Hour).Add(-time.Duration(h+1)*time.Hour), 60, 8000))
	}
	h := vps("1")
	s.Watch([]*node.Host{h, {HostID: "2", Items: map[node.Metric]node.Item{}}}) // 只检查可达性的设备没有流量
	s.refresh(context.Background())
	first, _ := s.MonthOf("1")
	want := int64(19*24+12) * 3_600_000
	if want > 400*3_600_000 {
		want = 400 * 3_600_000
	}
	if value(first) != fmt.Sprint(want) {
		t.Fatalf("month: %s, want %d", value(first), want)
	}
	s.refresh(context.Background())
	if len(c.from) != 1 {
		t.Errorf("统计仍然有效时不应再次查询：%d 次", len(c.from))
	}
	later := at.Add(time.Hour)
	c.trends = append(c.trends, trend("1rx", at.Truncate(time.Hour), 60, 8000))
	s.now = func() time.Time { return later }
	s.Watch([]*node.Host{h})
	s.refresh(context.Background())
	second, _ := s.MonthOf("1")
	if value(second) != fmt.Sprint(want+3_600_000) {
		t.Errorf("month: %s, want %d", value(second), want+3_600_000)
	}
	if len(c.from) != 2 || later.Unix()-c.from[1] > int64(5*3600) {
		t.Errorf("第二次应只查询最近几个小时：%v", c.from)
	}
	// 换日后重新统计，补上迟到的数据。
	next := time.Date(2026, 12, 21, 0, 30, 0, 0, shanghai)
	s.now = func() time.Time { return next }
	if _, err := s.Of(context.Background(), h); err != nil || next.Unix()-c.from[2] < int64(19*24*3600) {
		t.Errorf("%v %v", err, c.from)
	}
	// 设备不在列表中后不再保留。
	s.Watch(nil)
	s.refresh(context.Background())
	if rx, _ := s.MonthOf("1"); rx != nil {
		t.Error("已移除的设备仍有统计")
	}
}

func TestIdleAndFailure(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 5, 0, 0, shanghai)
	s, c := setup(at)
	s.refresh(context.Background())
	if len(c.from) != 0 {
		t.Error("没有人查看时不应查询")
	}
	c.err = errors.New("down")
	s.Watch([]*node.Host{vps("1")})
	s.refresh(context.Background())
	c.err = nil
	s.refresh(context.Background())
	if len(c.from) != 0 {
		t.Error("失败后应等待一段时间再试")
	}
	if rx, tx := s.MonthOf("1"); rx != nil || tx != nil {
		t.Error("失败时应为空")
	}
	s.now = func() time.Time { return at.Add(2 * time.Minute) }
	s.refresh(context.Background())
	if rx, _ := s.MonthOf("1"); len(c.from) != 1 || rx != nil {
		t.Errorf("恢复后应重新查询，没有数据仍为空：%v %v", c.from, value(rx))
	}
}
