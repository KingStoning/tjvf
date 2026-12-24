package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

func policy() *Policy {
	return &Policy{PortalURL: "https://bastion.example.com/connect?asset={nodeId}&audit={auditId}", Grants: []Grant{
		{User: "zhang", Nodes: []string{"demo-01"}, ExpiresAt: now.Add(time.Hour)},
		{User: "zhang", Groups: []string{"VPS"}, ExpiresAt: now.Add(-time.Second)},
		{User: "li", Groups: []string{"旧固件"}, ExpiresAt: now.Add(time.Hour)},
	}}
}

func TestCheck(t *testing.T) {
	old := func(id string, v bool) Target { return Target{NodeID: id, Groups: []string{"旧固件"}, Verified: v} }
	cases := []struct {
		name, user string
		target     Target
		want       Denial
	}{
		{"设备级授权", "zhang", old("demo-01", true), Allowed},
		{"未核验旧机", "zhang", old("demo-01", false), NotVerified},
		{"其他设备", "zhang", old("demo-02", true), NoGrant},
		{"授权到期", "zhang", Target{"vps-01", []string{"VPS"}, true}, Expired},
		{"分组授权", "li", old("demo-02", true), Allowed},
		{"跨组", "li", Target{"vps-01", []string{"VPS"}, true}, NoGrant},
		{"不在名单", "wang", old("demo-01", true), NoGrant},
		{"只读用户", "zhang", old("demo-01", true), ReadOnly},
	}
	for _, tc := range cases {
		if got := policy().Check(tc.user, tc.name == "只读用户", tc.target, now); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	if got := (&Policy{}).Check("zhang", false, old("demo-01", true), now); got != NotConfigured {
		t.Errorf("no portal: %q", got)
	}
}

func TestURLCarriesNoSecretsAndEscapes(t *testing.T) {
	u, err := policy().URL("a&b=c/../", "id1")
	if err != nil || strings.Contains(u, "b=c") || u != "https://bastion.example.com/connect?asset=a%26b%3Dc%2F..%2F&audit=id1" {
		t.Fatalf("%s %v", u, err)
	}
	for _, bad := range []string{"http://x/{nodeId}", "https://user:pw@x/", "javascript:alert(1)", "https://x/{token}", "//x"} {
		if _, err := (&Policy{PortalURL: bad}).URL("a", "b"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestLoad(t *testing.T) {
	if p, err := Load(filepath.Join(t.TempDir(), "none.json")); err != nil || p.PortalURL != "" {
		t.Fatal("missing file must disable the entry")
	}
	f := filepath.Join(t.TempDir(), "p.json")
	for _, bad := range []string{`{`, `{"portalUrl":"http://x"}`, `{"portalUrl":"https://x","token":"y"}`} {
		_ = os.WriteFile(f, []byte(bad), 0o600)
		if _, err := Load(f); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
