package jumpserver_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/jumpserver"
	"github.com/KingStoning/tjvf/adapter/internal/jumpserver/jmstest"
)

func TestClient(t *testing.T) {
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	s := jmstest.New(func() time.Time { return now })
	defer s.Close()
	c, err := jumpserver.New(s.URL, jmstest.Credential+"\n", s.CA(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := c.Asset(ctx, jmstest.AssetA)
	if err != nil || a.SSH() != 22 || !a.Active || len(a.Fingerprint()) != 32 || strings.Contains(a.Fingerprint(), "device") {
		t.Fatalf("%+v %v", a, err)
	}
	before := a.Fingerprint()
	s.Change(func(s *jmstest.Server) { s.Assets[jmstest.AssetA]["address"] = "elsewhere" })
	if a, _ = c.Asset(ctx, jmstest.AssetA); a.Fingerprint() == before {
		t.Error("地址变化后摘要不变")
	}
	if u, err := c.User(ctx, "panel-admin"); err != nil || !u.MFA || !u.Valid {
		t.Errorf("%+v %v", u, err)
	}
	if _, err := c.User(ctx, "x&username=panel-admin"); !errors.Is(err, jumpserver.ErrNotFound) {
		t.Errorf("参数注入: %v", err)
	}
	if rows, err := c.Accounts(ctx, jmstest.UserID, jmstest.AssetA); err != nil || len(rows) != 1 || rows[0].Username != "ops" {
		t.Errorf("%v %v", rows, err)
	}
	if _, err := c.Accounts(ctx, "other", jmstest.AssetA); !errors.Is(err, jumpserver.ErrNotFound) {
		t.Errorf("无授权: %v", err)
	}
	id := s.Connect(jmstest.AssetA)
	rows, err := c.Sessions(ctx, jmstest.UserID, jmstest.AssetA, now)
	if err != nil || len(rows) != 1 || rows[0].Finished || !rows[0].Start.Equal(now) || !rows[0].End.IsZero() {
		t.Fatalf("%+v %v", rows, err)
	}
	if err := c.Terminate(ctx, id); err != nil {
		t.Fatal(err)
	}
	if rows, _ = c.Sessions(ctx, jmstest.UserID, jmstest.AssetA, now); !rows[0].Finished {
		t.Error("没有终止")
	}

	other, _ := jumpserver.New(s.URL, "a:b", s.CA(), time.Second)
	if err := other.Check(ctx); !errors.Is(err, jumpserver.ErrCredential) {
		t.Errorf("无效凭据: %v", err)
	}
	untrusted, _ := jumpserver.New(s.URL, jmstest.Credential, nil, time.Second)
	if err := untrusted.Check(ctx); !errors.Is(err, jumpserver.ErrUnavailable) {
		t.Errorf("不受信任的证书: %v", err)
	}
	s.Change(func(s *jmstest.Server) { s.Down = true })
	if err := c.Check(ctx); !errors.Is(err, jumpserver.ErrUnavailable) {
		t.Errorf("停止服务: %v", err)
	}
	for _, bad := range []string{"", "x", ":y", "x:"} {
		if _, err := jumpserver.New(s.URL, bad, nil, time.Second); err == nil {
			t.Errorf("接受了凭据 %q", bad)
		}
	}
	if u := jumpserver.ConnectURL("https://b.example.com/", "a&token=1"); u != "https://b.example.com/luna/connect?login_to=a%26token%3D1" {
		t.Error(u)
	}
}
