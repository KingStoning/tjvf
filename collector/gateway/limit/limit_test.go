package limit

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

type addr string

func (addr) Network() string  { return "tcp" }
func (a addr) String() string { return string(a) }

func TestSource(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7:1000":            "203.0.113.7/32",
		"[::ffff:203.0.113.7]:1000":   "203.0.113.7/32",
		"[2001:db8:1:2:3:4:5:6]:1000": "2001:db8:1:2::/64",
		"[fe80::1%eth0]:1000":         "fe80::/64",
	} {
		if got := sourceOf(addr(in)); got != netip.MustParsePrefix(want) {
			t.Errorf("%s: %v", in, got)
		}
	}
	if sourceOf(addr("x")).IsValid() {
		t.Error("无法识别的地址应归为同一个来源")
	}
}

// 真实连接：超出单个来源限额的连接被关闭，释放后可以再次接入。
func TestPerSourceLimit(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := New(inner, 10, 2)
	defer l.Close()
	accepted := make(chan net.Conn, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				close(accepted)
				return
			}
			accepted <- c
		}
	}()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	next := func() net.Conn {
		select {
		case c := <-accepted:
			return c
		case <-time.After(5 * time.Second):
			t.Fatal("连接没有被接受")
			return nil
		}
	}
	dial()
	first := next()
	dial()
	next()
	refused := dial()
	_ = refused.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := refused.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !isReset(err) {
		t.Fatalf("第三条连接应被关闭: %v", err)
	}
	first.Close()
	first.Close() // 重复关闭只释放一次
	dial()
	next()
	if l.open != 2 || len(l.source) != 1 {
		t.Errorf("计数错误: %d %v", l.open, l.source)
	}
}

func isReset(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && !op.Timeout()
}

func TestTotalLimit(t *testing.T) {
	l := New(nil, 2, 2)
	a, b, c := sourceOf(addr("192.0.2.1:1")), sourceOf(addr("192.0.2.2:1")), sourceOf(addr("192.0.2.3:1"))
	if !l.take(a) || !l.take(b) || l.take(c) {
		t.Error("总数限额未生效")
	}
	l.give(a)
	if !l.take(c) || len(l.source) != 2 {
		t.Error("释放后应可再次接入")
	}
}
