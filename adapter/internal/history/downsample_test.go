package history

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

const minute = int64(60_000)

func series(n int, step int64, f func(i int) float64, drop func(i int) bool) []Point {
	var out []Point
	for i := range n {
		if drop == nil || !drop(i) {
			out = append(out, Point{T: int64(i) * step, Value: f(i)})
		}
	}
	return out
}

func check(t *testing.T, in, out []Point, limit int) (gaps int) {
	t.Helper()
	if len(out) > limit {
		t.Fatalf("got %d points, limit %d", len(out), limit)
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	valid := map[int64]float64{}
	for _, p := range in {
		valid[p.T] = p.Value
	}
	for i, p := range out {
		if i > 0 && p.T <= out[i-1].T {
			t.Fatalf("not ascending at %d", i)
		}
		if p.Gap {
			gaps++
			if i == 0 || i == len(out)-1 || out[i-1].Gap {
				t.Fatalf("dangling gap marker at %d", i)
			}
			continue
		}
		if v, ok := valid[p.T]; !ok || v != p.Value {
			t.Fatalf("fabricated point %+v", p)
		}
		lo, hi = min(lo, p.Value), max(hi, p.Value)
	}
	inLo, inHi := extremes(in)
	if lo != inLo.Value || hi != inHi.Value {
		t.Fatalf("extremes lost: got %v..%v want %v..%v", lo, hi, inLo.Value, inHi.Value)
	}
	return gaps
}

func TestSmallSeriesIsUntouched(t *testing.T) {
	in := series(60, minute, func(i int) float64 { return float64(i % 7) }, nil)
	out := Downsample(in, 150*time.Second, 600)
	if len(out) != 60 || check(t, in, out, 600) != 0 {
		t.Fatalf("got %d", len(out))
	}
}

func TestSevenDaysKeepsSpikeAndShortGap(t *testing.T) {
	in := series(7*1440, minute, func(i int) float64 {
		if i == 5003 {
			return 99.5
		}
		return 10 + math.Sin(float64(i)/200)
	}, func(i int) bool { return i >= 3000 && i < 3005 })
	out := Downsample(in, 150*time.Second, 600)
	if gaps := check(t, in, out, 600); gaps != 1 {
		t.Fatalf("5 分钟断点丢失: gaps=%d", gaps)
	}
	if len(out) < 500 {
		t.Fatalf("分辨率过低: %d", len(out))
	}
	for i, p := range out {
		if p.Gap && (out[i-1].T != 2999*minute || out[i+1].T != 3005*minute) {
			t.Fatalf("断点边界漂移: %d..%d", out[i-1].T/minute, out[i+1].T/minute)
		}
	}
}

func TestSingleMissedSampleIsNotAGap(t *testing.T) {
	in := series(30, minute, func(int) float64 { return 1 }, func(i int) bool { return i == 10 })
	if gaps := check(t, in, Downsample(in, 150*time.Second, 600), 600); gaps != 0 {
		t.Fatal("漏一个样本不应视为断点")
	}
}

func TestFlappingDeviceStaysWithinLimit(t *testing.T) {
	in := series(7*1440, minute, func(i int) float64 { return float64(i % 97) }, func(i int) bool { return i%8 < 4 })
	if gaps := check(t, in, Downsample(in, 150*time.Second, 600), 600); gaps < 100 {
		t.Fatalf("断点保留过少: %d", gaps)
	}
}

func TestRandomised(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		n, p := 1+r.IntN(4000), r.Float64()*0.6
		in := series(n, minute, func(int) float64 { return r.Float64() * 100 }, func(i int) bool { return i > 0 && r.Float64() < p })
		limit := 8 + r.IntN(600)
		check(t, in, Downsample(in, 150*time.Second, limit), limit)
	}
}

func TestEmpty(t *testing.T) {
	if Downsample(nil, time.Minute, 600) != nil {
		t.Fatal("empty input must stay empty")
	}
}
