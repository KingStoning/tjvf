package trapper

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func serve(t *testing.T, reply string) (string, <-chan map[string]any) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan map[string]any, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		head := make([]byte, 13)
		_, _ = io.ReadFull(conn, head)
		raw := make([]byte, binary.LittleEndian.Uint32(head[5:]))
		_, _ = io.ReadFull(conn, raw)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		got <- m
		out := append([]byte("ZBXD\x01"), make([]byte, 8)...)
		binary.LittleEndian.PutUint32(out[5:], uint32(len(reply)))
		_, _ = conn.Write(append(out, reply...))
	}()
	return ln.Addr().String(), got
}

func TestSend(t *testing.T) {
	addr, got := serve(t, `{"response":"success","info":"processed: 1; failed: 2; total: 3; seconds spent: 0.000123"}`)
	failed, err := New(addr, time.Second).Send(t.Context(), []Value{{Host: "a", Key: "k", Value: "1", Clock: 5}})
	if err != nil || failed != 2 {
		t.Fatalf("%d %v", failed, err)
	}
	if m := <-got; m["request"] != "sender data" {
		t.Errorf("%v", m)
	}
}

func TestRegister(t *testing.T) {
	addr, got := serve(t, `{"response":"failed","info":"host [a] not found"}`)
	if err := New(addr, time.Second).Register(t.Context(), "a", "litemon-collector"); err != nil {
		t.Fatal(err)
	}
	if m := <-got; m["request"] != "active checks" || m["host"] != "a" || m["host_metadata"] != "litemon-collector" {
		t.Errorf("%v", m)
	}
}

func TestFailures(t *testing.T) {
	if _, err := New("127.0.0.1:1", time.Second).Send(t.Context(), nil); err == nil {
		t.Error("refused connection reported as success")
	}
	addr, _ := serve(t, `{"response":"failed"}`)
	if _, err := New(addr, time.Second).Send(t.Context(), nil); err == nil {
		t.Error("failed response reported as success")
	}
	addr, _ = serve(t, strings.Repeat("x", 100))
	if _, err := New(addr, time.Second).Send(t.Context(), nil); err == nil {
		t.Error("garbage accepted")
	}
}

func TestPublicUpstreamIsRefused(t *testing.T) {
	_, err := New("203.0.113.10:10051", time.Second).Send(t.Context(), nil)
	if !errors.Is(err, ErrPublicAddress) {
		t.Errorf("got %v", err)
	}
}
