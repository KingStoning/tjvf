package assist

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) (*Store, *time.Time, string) {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	path := filepath.Join(t.TempDir(), "assist.json")
	s, err := Open(path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return s, &now, path
}

func TestKeyLifecycle(t *testing.T) {
	s, now, path := open(t)
	k, plain, err := s.AddKey(Key{Name: "助手", Scopes: []string{ScopeRead}, Groups: []string{"1"}}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), plain) {
		t.Error("文件中不应有密钥明文")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("权限 %v", info.Mode())
	}
	if got, err := s.Authenticate(plain); err != nil || got.ID != k.ID || !got.Can(ScopeRead) || got.Can(ScopeInstall) {
		t.Errorf("%+v %v", got, err)
	}
	for _, bad := range []string{"", "lmk_", plain + "0", "lmi_" + plain[4:]} {
		if _, err := s.Authenticate(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("接受了 %q", bad)
		}
	}
	// 重新打开后仍然有效，列表不含摘要。
	again, err := Open(path, func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Authenticate(plain); err != nil {
		t.Error(err)
	}
	if keys, _ := again.List(); len(keys) != 1 || keys[0].Hash != "" || keys[0].LastUsedAt == nil {
		t.Errorf("%+v", keys)
	}
	*now = now.Add(24 * time.Hour)
	if _, err := s.Authenticate(plain); !errors.Is(err, ErrInvalid) {
		t.Error("到期后应失效")
	}
}

func TestRevokingKeyCancelsItsInstalls(t *testing.T) {
	s, _, _ := open(t)
	k, plain, _ := s.AddKey(Key{Name: "a"}, time.Hour)
	mine, code, _ := s.AddInstall(Install{KeyID: k.ID, MaxUses: 1}, time.Hour)
	_, other, _ := s.AddInstall(Install{MaxUses: 1}, time.Hour)
	if err := s.RevokeInstall(mine.ID, "someone-else"); !errors.Is(err, ErrInvalid) {
		t.Error("不能撤销其他密钥的安装命令")
	}
	if err := s.RevokeKey(k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(plain); !errors.Is(err, ErrInvalid) {
		t.Error("撤销后密钥仍可用")
	}
	ok := func(Install, int, *Use) (Use, error) { return Use{}, nil }
	if _, err := s.Redeem(code, "m", ok); !errors.Is(err, ErrInvalid) {
		t.Error("撤销密钥后其安装命令仍可用")
	}
	if _, err := s.Redeem(other, "m", ok); err != nil {
		t.Error("不相关的安装命令受到影响")
	}
}

func TestRedeemCountsMachinesNotAttempts(t *testing.T) {
	s, now, _ := open(t)
	_, code, _ := s.AddInstall(Install{MaxUses: 2}, time.Hour)
	seen := []int{}
	create := func(_ Install, n int, previous *Use) (Use, error) {
		seen = append(seen, n)
		if previous != nil {
			return *previous, nil
		}
		return Use{NodeID: "node"}, nil
	}
	if _, err := s.Redeem(code, "m1", func(Install, int, *Use) (Use, error) { return Use{}, errors.New("x") }); err == nil {
		t.Error("应返回登记失败")
	}
	for _, machine := range []string{"m1", "m1", "m2", "m1"} {
		if u, err := s.Redeem(code, machine, create); err != nil || u.NodeID != "node" {
			t.Errorf("%s: %+v %v", machine, u, err)
		}
	}
	if _, err := s.Redeem(code, "m3", create); !errors.Is(err, ErrInvalid) {
		t.Error("超出台数后应失效")
	}
	if seen[0] != 1 || seen[2] != 2 {
		t.Errorf("序号 %v", seen)
	}
	*now = now.Add(time.Hour)
	if _, err := s.Redeem(code, "m1", create); !errors.Is(err, ErrInvalid) {
		t.Error("到期后重试也应失效")
	}
}

func TestConcurrentRedeemNeverExceedsLimit(t *testing.T) {
	s, _, _ := open(t)
	_, code, _ := s.AddInstall(Install{MaxUses: 3}, time.Hour)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for i := range 20 {
		wg.Go(func() {
			_, err := s.Redeem(code, strings.Repeat("m", i+1), func(Install, int, *Use) (Use, error) {
				time.Sleep(5 * time.Millisecond)
				return Use{}, nil
			})
			if err == nil {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if granted != 3 {
		t.Errorf("登记了 %d 台", granted)
	}
}

func TestStorageFailureGrantsNothing(t *testing.T) {
	s, _, path := open(t)
	s.path = filepath.Join(path, "missing", "x")
	if _, _, err := s.AddKey(Key{Name: "a"}, time.Hour); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	if keys, _ := s.List(); len(keys) != 0 {
		t.Error("保存失败的密钥不应生效")
	}
}

func TestRegistry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r, err := OpenRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []error{r.Put("a", "k1"), r.Put("b", "k2"), r.Put("a", "k3"), r.SetEnabled("b", false), r.SetEnabled("none", true)} {
		if step != nil {
			t.Fatal(step)
		}
	}
	if err := r.SetEnabled("b", true); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); strings.Count(string(raw), "true") != 2 {
		t.Errorf("没有恢复：%s", raw)
	}
	if err := r.SetEnabled("b", false); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if got := strings.Join(strings.Fields(string(raw)), ""); got != `{"devices":[{"id":"b","key":"k2","enabled":false},{"id":"a","key":"k3","enabled":true}]}` {
		t.Error(got)
	}
}
