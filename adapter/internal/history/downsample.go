// Package history 查询并压缩单台设备的历史曲线。
package history

import (
	"slices"
	"time"
)

// Point 是一个采样点。Gap 为 true 时表示曲线在此处断开，Value 无意义。
type Point struct {
	T     int64 // Unix 毫秒
	Value float64
	Gap   bool
}

// Downsample 把按时间升序的采样压缩到不超过 limit 个点（含断点标记）。
//
// 间隔超过 gap 视为断点。全局最大值、最小值必定保留；每个连续段的首尾点保留，
// 使断点位置准确；段内按桶保留各桶的极值。断点过多时先合并最短的断点。
func Downsample(points []Point, gap time.Duration, limit int) []Point {
	if len(points) == 0 || limit < 8 {
		return nil
	}
	segments := split(points, gap.Milliseconds())
	segments = mergeShortestGaps(segments, limit/4)
	markers := len(segments) - 1

	alloc := make([]int, len(segments))
	if len(points)+markers <= limit {
		for i, s := range segments {
			alloc[i] = len(s)
		}
	} else {
		budget := limit - markers - 2 // 预留全局最大、最小值
		spare, demand := budget, 0
		for i, s := range segments {
			alloc[i] = min(len(s), 2)
			spare -= alloc[i]
			demand += len(s) - alloc[i]
		}
		if demand > 0 {
			for i, s := range segments {
				alloc[i] += (len(s) - alloc[i]) * spare / demand
			}
		}
	}

	lo, hi := extremes(points)
	out := make([]Point, 0, limit)
	for i, s := range segments {
		if i > 0 {
			prev := segments[i-1]
			out = append(out, Point{T: (prev[len(prev)-1].T + s[0].T) / 2, Gap: true})
		}
		out = append(out, compress(s, alloc[i], lo, hi)...)
	}
	return out
}

func split(points []Point, gapMS int64) [][]Point {
	var segments [][]Point
	start := 0
	for i := 1; i < len(points); i++ {
		if points[i].T-points[i-1].T > gapMS {
			segments = append(segments, points[start:i])
			start = i
		}
	}
	return append(segments, points[start:])
}

// mergeShortestGaps 合并最短的断点，使段数不超过 limit。
func mergeShortestGaps(segments [][]Point, limit int) [][]Point {
	excess := len(segments) - limit
	if excess <= 0 {
		return segments
	}
	widths := make([]int64, 0, len(segments)-1)
	for i := 1; i < len(segments); i++ {
		widths = append(widths, gapBefore(segments, i))
	}
	slices.Sort(widths)
	threshold := widths[excess-1]
	out := [][]Point{slices.Clone(segments[0])}
	for i := 1; i < len(segments); i++ {
		if excess > 0 && gapBefore(segments, i) <= threshold {
			out[len(out)-1] = append(out[len(out)-1], segments[i]...)
			excess--
			continue
		}
		out = append(out, slices.Clone(segments[i]))
	}
	return out
}

func gapBefore(segments [][]Point, i int) int64 {
	prev := segments[i-1]
	return segments[i][0].T - prev[len(prev)-1].T
}

func extremes(points []Point) (lo, hi Point) {
	lo, hi = points[0], points[0]
	for _, p := range points {
		if p.Value < lo.Value {
			lo = p
		}
		if p.Value > hi.Value {
			hi = p
		}
	}
	return lo, hi
}

// compress 保留首尾点、各桶极值，以及落在本段内的全局极值。
func compress(s []Point, n int, lo, hi Point) []Point {
	if n >= len(s) {
		return s
	}
	keep := []Point{s[0], s[len(s)-1]}
	if buckets := (n - 2) / 2; buckets > 0 {
		inner := s[1 : len(s)-1]
		for b := range buckets {
			from, to := b*len(inner)/buckets, (b+1)*len(inner)/buckets
			if from < to {
				bl, bh := extremes(inner[from:to])
				keep = append(keep, bl, bh)
			}
		}
	}
	for _, p := range []Point{lo, hi} {
		if p.T >= s[0].T && p.T <= s[len(s)-1].T {
			keep = append(keep, p)
		}
	}
	slices.SortFunc(keep, func(a, b Point) int { return int(a.T - b.T) })
	return slices.CompactFunc(keep, func(a, b Point) bool { return a.T == b.T })
}
