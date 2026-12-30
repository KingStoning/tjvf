// Package ingest 校验设备上报的身份、时间与字段，再写入 Zabbix trapper 项。
package ingest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KingStoning/tjvf/collector/gateway/registry"
	"github.com/KingStoning/tjvf/collector/gateway/trapper"
)

const (
	maxBody        = 2 << 10
	clockWindow    = 90 * time.Second
	registerEvery  = 150 * time.Second // Zabbix 对同名设备的重复注册有 120 秒冷却
	retryEvery     = 5 * time.Second
	uptimeSlack    = 30 * time.Second
	noteEvery      = time.Hour // 同一问题反复出现时的最短记录间隔
	metadata       = "litemon-collector"
	maxNonces      = 64
	statusClone    = http.StatusPreconditionFailed
	statusBadClock = http.StatusConflict
)

var (
	noncePattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
	probePattern = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,32}( [A-Za-z0-9._+-]{1,32}){3}$`)
)

// Sender 是写入监控中心的能力。
type Sender interface {
	Send(ctx context.Context, values []trapper.Value) (failed int, err error)
	Register(ctx context.Context, host, metadata string) error
}

// Gateway 持有各设备的最近状态。每台设备只保留最新一条未送达记录。
type Gateway struct {
	id       string
	registry *registry.Registry
	sender   Sender
	started  time.Time
	now      func() time.Time
	wake     chan struct{}

	accepted, rejected atomic.Int64
	upstreamDown       atomic.Bool

	mu      sync.Mutex
	devices map[string]*state
}

type state struct {
	nonces     map[string]time.Time
	lastAt     time.Time
	boot       string
	bootAt     time.Time // 按网关时钟推算的设备开机时刻，零值表示未知
	diskN      uint32
	hasDisk    bool
	pending    []trapper.Value
	failed     int  // 上次写入时监控中心拒绝的条数
	unknown    bool // 监控中心尚不认识或已停用该设备
	registerAt time.Time
	run        string               // 当前代表这台设备的采集程序的运行标识，旧采集器为空
	former     map[string]time.Time // 已被接替的运行标识
	lastError  string
	notedAt    time.Time
}

// New 创建网关。id 是网关自身在 Zabbix 中的主机名。
func New(id string, reg *registry.Registry, sender Sender) *Gateway {
	return &Gateway{id: id, registry: reg, sender: sender, started: time.Now(), now: time.Now,
		wake: make(chan struct{}, 1), devices: map[string]*state{}}
}

// Handler 返回设备侧路由。
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/report", g.report)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		// 只供容器自身检查，不对外显示。
		if from, err := netip.ParseAddrPort(r.RemoteAddr); err != nil || !from.Addr().Unmap().IsLoopback() {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func sign(key []byte, parts ...string) string {
	m := hmac.New(sha256.New, key)
	for i, p := range parts {
		if i > 0 {
			m.Write([]byte{'\n'})
		}
		m.Write([]byte(p))
	}
	return hex.EncodeToString(m.Sum(nil))
}

// reply 对应答签名并附带网关时间，设备据此确认送达并校正自己的时间偏移。
func (g *Gateway) reply(w http.ResponseWriter, key []byte, nonce string, status int) {
	when := strconv.FormatInt(g.now().Unix(), 10)
	w.Header().Set("X-Litemon-Time", when)
	w.Header().Set("X-Litemon-Signature", sign(key, "litemon-reply-v1", strconv.Itoa(status), nonce, when))
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(status)
}

func (g *Gateway) report(w http.ResponseWriter, r *http.Request) {
	id, when, nonce := r.Header.Get("X-Litemon-Device"), r.Header.Get("X-Litemon-Time"), r.Header.Get("X-Litemon-Nonce")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		g.rejected.Add(1)
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	dev := g.registry.Lookup(id)
	key := make([]byte, 32) // 未登记的设备也完整计算一次签名，不暴露编号是否存在
	if dev != nil {
		key = dev.Key
	}
	want := sign(key, "litemon-report-v1", id, when, nonce, string(body))
	if !hmac.Equal([]byte(want), []byte(r.Header.Get("X-Litemon-Signature"))) || dev == nil {
		g.rejected.Add(1)
		if dev != nil {
			g.note(id, "签名无效")
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	status := g.accept(dev, r.RemoteAddr, when, nonce, body, probe(dev.Key, id, nonce, r.Header), readExtra(dev.Key, id, nonce, r.Header))
	if status == http.StatusOK {
		g.accepted.Add(1)
	} else {
		g.rejected.Add(1)
	}
	g.reply(w, dev.Key, nonce, status)
}

// probe 读取采集器的“版本 构建目标 内核 机器类型”。1.1.0 及更早的采集器没有这个请求头；
// 签名不符时按没有处理，不影响读数。
func probe(key []byte, id, nonce string, h http.Header) string {
	v := h.Get("X-Litemon-Probe")
	if !probePattern.MatchString(v) || !hmac.Equal([]byte(sign(key, "litemon-probe-v1", id, nonce, v)), []byte(h.Get("X-Litemon-Probe-Signature"))) {
		return ""
	}
	return v
}

func (g *Gateway) accept(dev *registry.Device, remote, when, nonce string, body []byte, probe string, ext extra) int {
	addr, err := netip.ParseAddrPort(remote)
	if !dev.Enabled || err != nil || !dev.Allows(addr.Addr()) {
		g.note(dev.ID, "设备已停用或来源网段未授权")
		return http.StatusForbidden
	}
	sec, err := strconv.ParseInt(when, 10, 64)
	if err != nil || !noncePattern.MatchString(nonce) {
		return http.StatusUnprocessableEntity
	}
	now := g.now()
	sent := time.Unix(sec, 0)
	// 早于网关启动的报文一律要求重新校时，重启前被截获的报文因此无法重放。
	if now.Sub(sent) > clockWindow || sent.Sub(now) > clockWindow || sent.Before(g.started.Truncate(time.Second)) {
		return statusBadClock
	}
	rep, err := decode(body)
	if err != nil {
		g.note(dev.ID, "字段无效: "+err.Error())
		return http.StatusUnprocessableEntity
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.state(dev.ID)
	for n, at := range st.nonces {
		if now.Sub(at) > 2*clockWindow+time.Second {
			delete(st.nonces, n)
		}
	}
	if _, replay := st.nonces[nonce]; replay {
		return statusBadClock
	}
	if len(st.nonces) >= maxNonces {
		return http.StatusTooManyRequests
	}
	st.nonces[nonce] = now
	if run := ext.run(); (run == "" || run != st.run) && !st.sameDevice(rep, now, dev.Interval) {
		// 运行标识相同说明是同一个程序，不必再比较运行时间：PS5 休眠期间运行时间不增加。
		g.noteLocked(st, dev.ID, "存在相同编号的另一台设备，已拒绝后来者")
		return statusClone
	}
	if !st.claim(ext.run(), now, dev.Interval) {
		g.noteLocked(st, dev.ID, "同一台设备上运行了两份采集程序，只接受后启动的一份")
		return statusClone
	}
	withDisk := rep.Disk != nil && !(st.hasDisk && st.diskN == rep.Disk.N)
	if rep.Disk != nil {
		st.diskN, st.hasDisk = rep.Disk.N, true
	}
	st.lastAt, st.boot, st.bootAt = now, rep.Boot, rep.bootAt(now)
	values := rep.values(dev.ID, now, withDisk, probe, addr.Addr().Unmap().String())
	st.pending = merge(append(values, ext.values(dev.ID, rep.sampledAt(now))...), st.pending)
	select {
	case g.wake <- struct{}{}:
	default:
	}
	return http.StatusOK
}

// merge 以新记录为准。旧记录中尚未送达的磁盘采样不能被不含磁盘的新记录冲掉。
func merge(newer, older []trapper.Value) []trapper.Value {
	// 总量随每条记录上报，不属于某一次磁盘采样。
	isDisk := func(v trapper.Value) bool { return strings.HasPrefix(v.Key, "lm.disk.") && v.Key != "lm.disk.total" }
	if len(newer) == 0 {
		return older
	}
	if slices.ContainsFunc(newer, isDisk) {
		return newer
	}
	for _, v := range older {
		if isDisk(v) {
			newer = append(newer, v)
		}
	}
	return newer
}

// sameDevice 判断本次上报与当前在线的设备是否为同一台：要么开机时刻一致，
// 要么是在上次上报之后才开机。两者都不满足，说明另一台早已在运行的设备使用了相同编号与密钥。
func (st *state) sameDevice(rep *Report, now time.Time, interval time.Duration) bool {
	bootAt := rep.bootAt(now)
	if st.lastAt.IsZero() || st.bootAt.IsZero() || bootAt.IsZero() {
		return true
	}
	if now.Sub(st.lastAt) > 3*interval {
		return true // 原设备已失联，允许更换硬件
	}
	if st.boot == rep.Boot && bootAt.Sub(st.bootAt).Abs() <= uptimeSlack {
		return true
	}
	return !bootAt.Before(st.lastAt.Add(-uptimeSlack))
}

func (g *Gateway) state(id string) *state {
	st, ok := g.devices[id]
	if !ok {
		st = &state{nonces: map[string]time.Time{}}
		g.devices[id] = st
	}
	return st
}

// note 只在同一设备的问题变化或隔了较长时间后记录。原设备与克隆交替上报时，问题会反复出现，不能因此持续刷屏。
func (g *Gateway) note(id, message string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.noteLocked(g.state(id), id, message)
}

func (g *Gateway) noteLocked(st *state, id, message string) {
	if now := g.now(); st.lastError != message || now.Sub(st.notedAt) >= noteEvery {
		st.lastError, st.notedAt = message, now
		slog.Warn("拒绝上报", "device", id, "reason", message)
	}
}

// Run 把已接受的记录写入监控中心，并按 heartbeat 周期上报网关自身状态。
func (g *Gateway) Run(ctx context.Context, heartbeat time.Duration) {
	beat, retry := time.NewTicker(heartbeat), time.NewTicker(retryEvery)
	defer beat.Stop()
	defer retry.Stop()
	g.beat(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			g.beat(ctx)
		case <-retry.C:
			g.flush(ctx)
		case <-g.wake:
			if !g.upstreamDown.Load() {
				g.flush(ctx)
			}
		}
	}
}

func (g *Gateway) upstream(err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if down := err != nil; g.upstreamDown.Swap(down) != down {
		if down {
			slog.Error("无法写入监控中心，保留每台设备的最新记录", "error", err)
		} else {
			slog.Info("监控中心已恢复")
		}
	}
}

func (g *Gateway) beat(ctx context.Context) {
	now := g.now()
	active := 0
	g.mu.Lock()
	for id, st := range g.devices {
		if d := g.registry.Lookup(id); d != nil && !st.lastAt.IsZero() && now.Sub(st.lastAt) <= 3*d.Interval {
			active++
		}
	}
	g.mu.Unlock()
	var values []trapper.Value
	for key, v := range map[string]int64{"lm.gw.heartbeat": 1, "lm.gw.accepted": g.accepted.Load(), "lm.gw.rejected": g.rejected.Load(), "lm.gw.devices": int64(active)} {
		values = append(values, trapper.Value{Host: g.id, Key: key, Value: strconv.FormatInt(v, 10), Clock: now.Unix(), NS: now.Nanosecond()})
	}
	failed, err := g.sender.Send(ctx, values)
	g.upstream(err)
	if err == nil && failed > 0 {
		slog.Warn("监控中心不接受网关心跳，请确认已登记该网关", "gateway", g.id)
	}
}

// flush 逐台写入，便于区分是哪台设备未被监控中心接受。
func (g *Gateway) flush(ctx context.Context) {
	g.mu.Lock()
	ids := slices.Sorted(maps.Keys(g.devices))
	g.mu.Unlock()
	for _, id := range ids {
		g.mu.Lock()
		st := g.devices[id]
		values := st.pending
		st.pending = nil
		g.mu.Unlock()
		if len(values) == 0 {
			continue
		}
		failed, err := g.sender.Send(ctx, values)
		g.upstream(err)
		if err != nil {
			g.mu.Lock()
			st.pending = merge(st.pending, values)
			g.mu.Unlock()
			return
		}
		if g.settle(st, id, failed, len(values)) {
			if err := g.sender.Register(ctx, id, metadata); err != nil {
				g.upstream(err)
				return
			}
		}
	}
}

// settle 记录写入结果，返回是否需要提交待审核。
func (g *Gateway) settle(st *state, id string, failed, total int) (register bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	unknown := failed == total
	switch {
	case unknown && !st.unknown:
		slog.Warn("监控中心尚未接入该设备，已提交待审核", "device", id)
	case !unknown && st.unknown:
		slog.Info("设备数据已写入监控中心", "device", id)
	case failed > 0 && st.failed == 0:
		slog.Warn("部分监控项未被监控中心接受，请检查模板版本", "device", id, "failed", failed)
	}
	st.unknown, st.failed = unknown, failed
	if now := g.now(); unknown && !now.Before(st.registerAt) {
		st.registerAt = now.Add(registerEvery)
		return true
	}
	return false
}
