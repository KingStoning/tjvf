package updater_test

import (
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/updater"
	"github.com/KingStoning/tjvf/adapter/internal/updater/updatertest"
)

func TestClient(t *testing.T) {
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	p := updatertest.New(func() time.Time { return now })
	s := httptest.NewTLSServer(p)
	defer s.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	c, err := updater.New(s.URL, updatertest.Token, ca, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	v := "1.1.0"
	p.Devices["a"] = &updater.Device{NodeID: "a", Component: updater.Collector, Version: &v, Online: true}
	p.Releases["r"] = &updater.Release{ID: "r", Version: "1.2.0"}
	ctx := t.Context()
	if info, err := c.Info(ctx); err != nil || info.Name == "" || !info.CancelQueued {
		t.Errorf("%+v %v", info, err)
	}
	if all, err := c.Devices(ctx); err != nil || len(all) != 1 || *all["a"].Version != "1.1.0" {
		t.Errorf("%v %v", all, err)
	}
	if _, err := c.Device(ctx, "b"); !errors.Is(err, updater.ErrNotFound) {
		t.Error(err)
	}
	end := now.Add(time.Hour)
	req := updater.Request{Key: "k-1", Kind: "upgrade", NodeID: "a", ReleaseID: "r", NotAfter: &end}
	// 平台已受理而应答丢失：客户端只知道结果不明，查询后得知任务存在，再次提交不会重复执行。
	p.Mute = 1
	if _, err := c.Submit(ctx, req); !errors.Is(err, updater.ErrUnavailable) {
		t.Errorf("应答丢失: %v", err)
	}
	if j, err := c.Job(ctx, "k-1"); err != nil || j.State != updater.Queued {
		t.Errorf("%+v %v", j, err)
	}
	if _, err := c.Submit(ctx, req); err != nil || len(p.Jobs) != 1 {
		t.Errorf("%v %d", err, len(p.Jobs))
	}
	if j, err := c.Cancel(ctx, "k-1"); err != nil || j.State != updater.Canceled {
		t.Errorf("%+v %v", j, err)
	}
	var no *updater.Rejected
	if _, err := c.Submit(ctx, updater.Request{Key: "k-2", Kind: "upgrade", NodeID: "none", ReleaseID: "r"}); !errors.As(err, &no) || no.Code != "unknown_device" {
		t.Errorf("%v", err)
	}
	bad, _ := updater.New(s.URL, "wrong", ca, time.Second)
	if _, err := bad.Info(ctx); !errors.Is(err, updater.ErrCredential) {
		t.Error(err)
	}
	if u, _ := updater.New(s.URL, updatertest.Token, nil, time.Second); u != nil {
		if _, err := u.Info(ctx); !errors.Is(err, updater.ErrUnavailable) {
			t.Errorf("不受信任的证书: %v", err)
		}
	}
	p.Down = true
	if _, err := c.Info(ctx); !errors.Is(err, updater.ErrUnavailable) {
		t.Error(err)
	}
	if _, err := updater.New(s.URL, " ", nil, time.Second); err == nil {
		t.Error("接受了空令牌")
	}
}

func TestClientRejectsAnotherDevice(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/devices" {
			_, _ = w.Write([]byte(`{"items":[{"nodeId":"a"},{"nodeId":"a"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"nodeId":"b","version":"9"}`))
	}))
	defer s.Close()
	c, _ := updater.New(s.URL, "x", nil, time.Second)
	if _, err := c.Device(t.Context(), "a"); !errors.Is(err, updater.ErrUnavailable) {
		t.Errorf("使用了其他设备的内容: %v", err)
	}
	if _, err := c.Devices(t.Context()); !errors.Is(err, updater.ErrUnavailable) {
		t.Errorf("接受了重复的编号: %v", err)
	}
}
