// Package ratelimit 提供按键计数的令牌桶。
package ratelimit

import (
	"math"
	"sync"
	"time"
)

const maxKeys = 10_000

// Limiter 可并发使用。
type Limiter struct {
	rate  float64 // 每秒补充的令牌
	burst float64
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

// New 创建限流器：每分钟 perMinute 次，允许 burst 次突发。
func New(perMinute, burst int) *Limiter {
	return &Limiter{rate: float64(perMinute) / 60, burst: float64(burst), now: time.Now, buckets: map[string]bucket{}}
}

// Allow 消耗一个令牌。被拒绝时返回建议的等待时间。
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxKeys {
			l.evict(now)
		}
		b = bucket{tokens: l.burst, at: now}
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < 1 {
		l.buckets[key] = b
		return false, time.Duration(math.Ceil((1-b.tokens)/l.rate)) * time.Second
	}
	b.tokens--
	l.buckets[key] = b
	return true, 0
}

// evict 清理已回满的桶；仍然过多时全部清空，避免内存无限增长。
func (l *Limiter) evict(now time.Time) {
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.at).Seconds()*l.rate >= l.burst {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= maxKeys {
		clear(l.buckets)
	}
}
