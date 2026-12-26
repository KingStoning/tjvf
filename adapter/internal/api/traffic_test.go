package api

import (
	"fmt"
	"testing"
	"time"
)

func TestTrafficReportAndListTotals(t *testing.T) {
	e := setup(t)
	hour := e.now.Truncate(time.Hour).Unix()
	// 一小时前：平均 8 Mbit/s，采样满一小时，即 3.6 GB。上行没有数据。
	e.zbx.trends = []obj{{"itemid": "1-3", "clock": fmt.Sprint(hour - 3600), "num": "60", "value_avg": "8000000"}}
	code, _, body := e.get("old", "/api/v1/nodes/demo-01/traffic")
	days := body["days"].([]any)
	if code != 200 || len(days) != 30 || body["timeZone"] != "UTC" {
		t.Fatalf("%d %v", code, body)
	}
	month := body["month"].(obj)
	sameMonth := time.Unix(hour-3600, 0).UTC().Month() == e.now.UTC().Month()
	if sameMonth && month["rxBytes"] != 3.6e9 || month["txBytes"] != nil {
		t.Errorf("month: %v", month)
	}
	if first := days[0].(obj); first["rxBytes"] != nil {
		t.Errorf("没有数据的日期应为空：%v", first)
	}
	_, _, list := e.get("old", "/api/v1/nodes")
	n := list["items"].([]any)[0].(obj)
	if sameMonth && n["monthRxBytes"] != 3.6e9 || n["monthTxBytes"] != nil {
		t.Errorf("列表应带有已统计的本月流量：%v %v", n["monthRxBytes"], n["monthTxBytes"])
	}
}

// 列表只读取已有的统计，不为流量查询监控中心。
func TestListDoesNotWaitForTraffic(t *testing.T) {
	e := setup(t)
	if code, _, _ := e.get("admin", "/api/v1/nodes"); code != 200 {
		t.Fatal(code)
	}
	for _, c := range e.zbx.calls {
		if c.Method == "trend.get" || c.Method == "history.get" {
			t.Errorf("unexpected %s", c.Method)
		}
	}
}

func TestMonthlyHistoryUsesHourlyAverages(t *testing.T) {
	e := setup(t)
	hour := e.now.Truncate(time.Hour).Unix()
	for i := int64(3); i < 720; i++ { // 从新到旧，服务端须自行排序
		if i > 100 && i < 110 {
			continue
		}
		e.zbx.trends = append(e.zbx.trends, obj{"itemid": "1-1", "clock": fmt.Sprint(hour - i*3600), "value_avg": "20"})
	}
	for i := int64(0); i < 100; i++ { // 趋势尚未写入的部分由原始数据按小时平均
		e.zbx.history["1-1"] = append(e.zbx.history["1-1"], obj{"itemid": "1-1", "clock": fmt.Sprint(hour - 6000 + i*60), "value": fmt.Sprint(40 + i%2*20)})
	}
	code, _, body := e.get("old", "/api/v1/nodes/demo-01/history?range=30d&metrics=cpuPct")
	if code != 200 {
		t.Fatal(code)
	}
	series := body["series"].([]any)[0].(obj)
	points := series["points"].([]any)
	gaps, last := 0, int64(0)
	for _, p := range points {
		at := int64(p.([]any)[0].(float64))
		if at <= last {
			t.Fatalf("时间没有递增：%d 在 %d 之后", at, last)
		}
		last = at
		if p.([]any)[1] == nil {
			gaps++
		}
	}
	if len(points) > 600 || gaps != 1 || series["intervalSec"] != 3600.0 {
		t.Errorf("points=%d gaps=%d interval=%v", len(points), gaps, series["intervalSec"])
	}
	if v := points[len(points)-1].([]any)[1]; v != 50.0 {
		t.Errorf("最近一小时应为原始数据的平均值，得到 %v", v)
	}
}

// 不点名时只返回原有的五项，已有的调用方不受影响。
func TestExtraMetricsMustBeNamed(t *testing.T) {
	e := setup(t)
	e.zbx.items = append(e.zbx.items, obj{"itemid": "1-9", "hostid": "1", "value_type": "0", "lastclock": fmt.Sprint(e.now.Unix()), "lastvalue": "0.42", "state": "0",
		"tags": []obj{{"tag": "metric", "value": "load1"}}})
	metrics := func(q string) (out []string) {
		_, _, body := e.get("old", "/api/v1/nodes/demo-01/history?range=1h"+q)
		for _, s := range body["series"].([]any) {
			out = append(out, s.(obj)["metric"].(string))
		}
		return out
	}
	if got := fmt.Sprint(metrics("")); got != "[cpuPct memPct rxBps txBps]" {
		t.Errorf("default: %s", got)
	}
	if got := fmt.Sprint(metrics("&metrics=load1,tempC")); got != "[load1]" {
		t.Errorf("named: %s", got)
	}
	_, _, n := e.get("old", "/api/v1/nodes/demo-01")
	if n["load1"] != 0.42 || n["tempC"] != nil || n["cpuCores"] != nil {
		t.Errorf("%v %v %v", n["load1"], n["tempC"], n["cpuCores"])
	}
}
