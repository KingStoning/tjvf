// Package trapper 实现 Zabbix sender 协议的最小客户端。
package trapper

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"syscall"
	"time"
)

const maxReply = 64 << 10

// ErrPublicAddress 表示目标不是内网地址。trapper 协议不加密，不允许跨公网传输。
var ErrPublicAddress = errors.New("监控中心地址不是内网地址，跨站点请使用 VPN 或本地 Zabbix Proxy")

// Value 是一个监控项取值。
type Value struct {
	Host  string `json:"host"`
	Key   string `json:"key"`
	Value string `json:"value"`
	Clock int64  `json:"clock"`
	NS    int    `json:"ns"`
}

// Client 向 Zabbix Server 或 Proxy 写入 trapper 数据。
type Client struct {
	addr    string
	timeout time.Duration
	dialer  net.Dialer
}

// New 创建客户端。
func New(addr string, timeout time.Duration) *Client {
	c := &Client{addr: addr, timeout: timeout}
	c.dialer.Control = func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if a := ap.Addr().Unmap(); !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() {
			return ErrPublicAddress
		}
		return nil
	}
	return c
}

// Send 写入一批数据，返回 Zabbix 拒绝的条数。
func (c *Client) Send(ctx context.Context, values []Value) (failed int, err error) {
	var reply struct {
		Response string `json:"response"`
		Info     string `json:"info"`
	}
	if err := c.roundTrip(ctx, map[string]any{"request": "sender data", "data": values}, &reply); err != nil {
		return 0, err
	}
	var processed int
	if _, err := fmt.Sscanf(reply.Info, "processed: %d; failed: %d", &processed, &failed); err != nil || reply.Response != "success" {
		return 0, fmt.Errorf("unexpected trapper reply: %q", reply.Info)
	}
	return failed, nil
}

// Register 触发自动注册，让未知设备以待审核状态出现在监控中心。
func (c *Client) Register(ctx context.Context, host, metadata string) error {
	var reply struct{}
	return c.roundTrip(ctx, map[string]any{"request": "active checks", "host": host, "host_metadata": metadata}, &reply)
}

func (c *Client) roundTrip(ctx context.Context, request, reply any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	conn, err := c.dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	frame := append([]byte("ZBXD\x01"), 0, 0, 0, 0, 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(frame[5:], uint32(len(body)))
	if _, err := conn.Write(append(frame, body...)); err != nil {
		return err
	}
	head := make([]byte, 13)
	if _, err := io.ReadFull(conn, head); err != nil {
		return err
	}
	size := binary.LittleEndian.Uint32(head[5:])
	if string(head[:4]) != "ZBXD" || head[4] != 1 || size > maxReply {
		return errors.New("invalid trapper reply header")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(conn, raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, reply)
}
