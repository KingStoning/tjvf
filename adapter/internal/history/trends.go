package history

import (
	"context"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

const hourMS = int64(time.Hour / time.Millisecond)

// recentHours 是趋势可能还没有写入的小时数，这一段改用原始数据。
const recentHours = 2

// trends 读取每小时的平均值，放在该小时的中点。返回需要用原始数据补齐的起点。
func (s *Service) trends(ctx context.Context, token string, h *node.Host, names []string, from, now time.Time, points map[string][]Point) (time.Time, error) {
	ids := make([]string, len(names))
	for i, name := range names {
		ids[i] = h.Items[Metrics[name].metric].ID
	}
	var rows []struct {
		ItemID string `json:"itemid"`
		Clock  string `json:"clock"`
		Avg    string `json:"value_avg"`
	}
	err := s.api.Batch(ctx, token, zabbix.Call{Method: "trend.get", Out: &rows, Params: map[string]any{
		"output": []string{"itemid", "clock", "value_avg"}, "itemids": ids, "time_from": from.Unix(), "time_till": now.Unix(),
	}})
	if err != nil {
		return from, err
	}
	for _, x := range rows {
		clock, err1 := strconv.ParseInt(x.Clock, 10, 64)
		value, err2 := strconv.ParseFloat(x.Avg, 64)
		if err1 == nil && err2 == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
			points[x.ItemID] = append(points[x.ItemID], Point{T: clock*1000 + hourMS/2, Value: value})
		}
	}
	for _, list := range points { // trend.get 不保证顺序
		slices.SortFunc(list, func(a, b Point) int { return int(a.T - b.T) })
	}
	return now.Truncate(time.Hour).Add(-recentHours * time.Hour), nil
}

// appendHours 把最近的原始数据按小时平均，接在趋势之后。趋势已有的小时以趋势为准。
func appendHours(points, samples map[string][]Point) {
	for id, list := range samples {
		last := int64(math.MinInt64)
		if have := points[id]; len(have) > 0 {
			last = have[len(have)-1].T / hourMS
		}
		for start := 0; start < len(list); {
			hour, end, sum := list[start].T/hourMS, start, 0.0
			for ; end < len(list) && list[end].T/hourMS == hour; end++ {
				sum += list[end].Value
			}
			if hour > last {
				// 当前小时还没有结束，取已有数据的中点。
				points[id] = append(points[id], Point{T: (list[start].T + list[end-1].T) / 2, Value: sum / float64(end-start)})
			}
			start = end
		}
	}
}
