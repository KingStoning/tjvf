// Package limit 限制同时打开的连接数。网关可以直接面向公网，少数来源不能占满全部连接。
package limit

import (
	"net"
	"net/netip"
	"sync"
)

// Listener 超出限额的连接会被直接关闭，设备会按退避时间自行重试。
type Listener struct {
	net.Listener
	total, perSource int

	mu     sync.Mutex
	open   int
	source map[netip.Prefix]int
}

// New 包装 l。total 是总连接数，perSource 是单个来源的连接数。
func New(l net.Listener, total, perSource int) *Listener {
	return &Listener{Listener: l, total: total, perSource: perSource, source: map[netip.Prefix]int{}}
}

// Accept 返回下一条在限额内的连接。
func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from := sourceOf(c.RemoteAddr())
		if !l.take(from) {
			_ = c.Close()
			continue
		}
		return &conn{Conn: c, release: sync.OnceFunc(func() { l.give(from) })}, nil
	}
}

func (l *Listener) take(from netip.Prefix) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open >= l.total || l.source[from] >= l.perSource {
		return false
	}
	l.open++
	l.source[from]++
	return true
}

func (l *Listener) give(from netip.Prefix) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	if l.source[from]--; l.source[from] <= 0 {
		delete(l.source, from)
	}
}

// sourceOf 以 IPv4 地址或 IPv6 的 /64 网段作为一个来源。同一用户通常拥有整个 /64。
func sourceOf(a net.Addr) netip.Prefix {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Prefix{}
	}
	addr, bits := ap.Addr().Unmap().WithZone(""), 32
	if addr.Is6() {
		bits = 64
	}
	p, _ := addr.Prefix(bits)
	return p
}

type conn struct {
	net.Conn
	release func()
}

func (c *conn) Close() error {
	defer c.release()
	return c.Conn.Close()
}
