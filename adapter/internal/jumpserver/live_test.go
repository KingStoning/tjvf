package jumpserver

import (
	"errors"
	"os"
	"testing"
	"time"
)

// 对着真实的堡垒机核对接口。需要环境变量 JUMPSERVER_URL、JUMPSERVER_CREDENTIAL、JUMPSERVER_USER、JUMPSERVER_ASSET，
// 自签名证书另设 JUMPSERVER_CA。只读，不终止会话。
func TestLive(t *testing.T) {
	base := os.Getenv("JUMPSERVER_URL")
	if base == "" {
		t.Skip("没有设置 JUMPSERVER_URL")
	}
	ca, _ := os.ReadFile(os.Getenv("JUMPSERVER_CA"))
	c, err := New(base, os.Getenv("JUMPSERVER_CREDENTIAL"), ca, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := c.Asset(ctx, os.Getenv("JUMPSERVER_ASSET"))
	if err != nil || a.SSH() == 0 || !a.Active || a.Address == "" || len(a.Accounts) == 0 {
		t.Fatalf("%+v %v", a, err)
	}
	found, err := c.SearchAssets(ctx, a.Name, 5)
	if err != nil || len(found) == 0 || found[0].Fingerprint() != a.Fingerprint() {
		t.Errorf("%+v %v", found, err)
	}
	u, err := c.User(ctx, os.Getenv("JUMPSERVER_USER"))
	if err != nil || !u.Active || !u.Valid {
		t.Fatalf("%+v %v", u, err)
	}
	accounts, err := c.Accounts(ctx, u.ID, a.ID)
	t.Logf("资产 %s，SSH 端口 %d；用户 MFA=%v；可用账号 %+v %v", a.Name, a.SSH(), u.MFA, accounts, err)
	if err != nil {
		t.Error(err)
	}
	sessions, err := c.Sessions(ctx, u.ID, a.ID, time.Now().Add(-24*time.Hour))
	t.Logf("24 小时内会话 %d 个 %+v", len(sessions), sessions)
	if err != nil {
		t.Error(err)
	}
	if _, err := c.User(ctx, "no-such-user"); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的用户: %v", err)
	}
	if _, err := c.Asset(ctx, "00000000-0000-0000-0000-000000000001"); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的资产: %v", err)
	}
	bad, _ := New(base, "x:y", ca, 10*time.Second)
	if err := bad.Check(ctx); err == nil {
		t.Error("接受了无效凭据")
	} else {
		t.Log("无效凭据:", err)
	}
	if untrusted, _ := New(base, os.Getenv("JUMPSERVER_CREDENTIAL"), nil, 10*time.Second); len(ca) > 0 && !errors.Is(untrusted.Check(ctx), ErrUnavailable) {
		t.Error("接受了不受信任的证书")
	}
}
