// Package assist 保存 AI 接入密钥与一次性安装码。
//
// 密钥与安装码只在创建时返回一次，文件中只有 SHA-256 摘要。两者都是 160 位随机数，无需加盐或慢哈希。
package assist

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/atomicfile"
)

// 接入密钥的权限。都不包含撤销设备、维护期、终端、审批升级和密钥管理。
const (
	ScopeRead     = "read"     // 查看设备、告警与历史
	ScopeInstall  = "install"  // 生成安装命令，审核待接入设备
	ScopeOrganize = "organize" // 改名与调整分组
	ScopeDiagnose = "diagnose" // 提交只读诊断
	ScopeUpgrade  = "upgrade"  // 生成待审批的升级申请，不能审批
	ScopeAudit    = "audit"    // 查看审计摘要
)

// Scopes 是全部可选权限。已有密钥只保留创建时选择的权限，不会随升级增加。
var Scopes = []string{ScopeRead, ScopeInstall, ScopeOrganize, ScopeDiagnose, ScopeUpgrade, ScopeAudit}

// Allows 判断权限列表是否满足要求。want 中用竖线分隔的几项具备其一即可，空值不能由任何密钥满足。
func Allows(scopes []string, want string) bool {
	return want != "" && slices.ContainsFunc(strings.Split(want, "|"), func(x string) bool { return slices.Contains(scopes, x) })
}

const (
	keyPrefix     = "lmk_"
	installPrefix = "lmi_"
	maxKeys       = 50
	maxInstalls   = 500
	keepFor       = 30 * 24 * time.Hour // 失效后保留的时间，供管理员查看
)

var (
	// ErrInvalid 表示密钥或安装码不存在、已失效或已用完。
	ErrInvalid = errors.New("密钥或安装码无效")
	// ErrLimit 表示有效数量达到上限。
	ErrLimit = errors.New("有效的密钥或安装命令过多，请先撤销不用的")
	// ErrStorage 表示状态无法保存，操作不生效。
	ErrStorage = errors.New("无法保存接入状态")
)

// Key 是一个 AI 接入密钥。
type Key struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Hash       string     `json:"hash,omitempty"`
	Scopes     []string   `json:"scopes"`
	Groups     []string   `json:"groups"` // 可见的展示分组 ID
	CreatedBy  string     `json:"createdBy"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// Can 判断密钥是否有某项权限。
func (k *Key) Can(scope string) bool { return Allows(k.Scopes, scope) }

func (k *Key) active(now time.Time) bool { return k.RevokedAt == nil && now.Before(k.ExpiresAt) }

// Use 是安装码的一次使用。
type Use struct {
	Machine string    `json:"machine,omitempty"` // 机器标识摘要，用于识别同一台机器重试
	NodeID  string    `json:"nodeId"`
	Name    string    `json:"name"`
	At      time.Time `json:"at"`
}

// Install 是一条安装命令对应的一次性授权。
type Install struct {
	ID        string     `json:"id"`
	Hash      string     `json:"hash,omitempty"`
	KeyID     string     `json:"keyId"` // 由哪个密钥创建，管理员创建时为空
	CreatedBy string     `json:"createdBy"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"` // 可含 {hostname} 与 {n}
	GroupID   string     `json:"groupId"`
	GroupName string     `json:"groupName"`
	Mount     string     `json:"mount"`
	Interface string     `json:"interface"`
	MaxUses   int        `json:"maxUses"`
	Uses      []Use      `json:"uses"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	RevokedAt *time.Time `json:"revokedAt"`
}

type state struct {
	Keys     []*Key     `json:"keys"`
	Installs []*Install `json:"installs"`
}

// Store 可并发使用。
type Store struct {
	path string
	now  func() time.Time

	mu       sync.Mutex
	state    state
	reserved map[string]int // 正在登记、尚未写入结果的次数
}

// Open 读取状态文件，不存在时从空状态开始。
func Open(path string, now func() time.Time) (*Store, error) {
	s := &Store{path: path, now: now, reserved: map[string]int{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.save()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.state); err != nil {
		return nil, fmt.Errorf("接入状态文件损坏: %w", err)
	}
	return s, nil
}

// save 先写临时文件再替换。调用者须持有锁。
func (s *Store) save() error {
	raw, err := json.MarshalIndent(s.state, "", "\t")
	if err == nil {
		err = atomicfile.Write(s.path, raw, 0o600)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStorage, err)
	}
	return nil
}

// update 修改状态并保存。保存失败时恢复原状，不留下只存在于内存的授权。
func (s *Store) update(change func() error) error {
	before, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	s.prune()
	if err = change(); err == nil {
		err = s.save()
	}
	if err != nil {
		s.state = state{}
		_ = json.Unmarshal(before, &s.state)
	}
	return err
}

func (s *Store) prune() {
	limit := s.now().Add(-keepFor)
	old := func(expires time.Time, revoked *time.Time) bool {
		return expires.Before(limit) || revoked != nil && revoked.Before(limit)
	}
	s.state.Keys = slices.DeleteFunc(s.state.Keys, func(k *Key) bool { return old(k.ExpiresAt, k.RevokedAt) })
	s.state.Installs = slices.DeleteFunc(s.state.Installs, func(i *Install) bool { return old(i.ExpiresAt, i.RevokedAt) })
}

func newSecret(prefix string) (plain, hash string) {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	plain = prefix + hex.EncodeToString(b)
	return plain, digest(plain)
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// AddKey 创建密钥并返回明文。
func (s *Store) AddKey(k Key, validFor time.Duration) (*Key, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plain, hash := newSecret(keyPrefix)
	k.ID, k.Hash, k.CreatedAt, k.LastUsedAt, k.RevokedAt = newID(), hash, s.now().UTC(), nil, nil
	k.ExpiresAt = k.CreatedAt.Add(validFor)
	err := s.update(func() error {
		active := 0
		for _, x := range s.state.Keys {
			if x.active(k.CreatedAt) {
				active++
			}
		}
		if active >= maxKeys {
			return ErrLimit
		}
		s.state.Keys = append(s.state.Keys, &k)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	out := k
	return &out, plain, nil
}

// Authenticate 核验密钥。撤销与到期立即生效。
func (s *Store) Authenticate(plain string) (*Key, error) {
	if !strings.HasPrefix(plain, keyPrefix) {
		return nil, ErrInvalid
	}
	hash := digest(plain)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	for _, k := range s.state.Keys {
		if k.Hash != hash {
			continue
		}
		if !k.active(now) {
			return nil, ErrInvalid
		}
		// 最近使用时间只供查看，每分钟至多写一次，保存失败不影响使用。
		if k.LastUsedAt == nil || now.Sub(*k.LastUsedAt) >= time.Minute {
			k.LastUsedAt = &now
			_ = s.save()
		}
		out := *k
		return &out, nil
	}
	return nil, ErrInvalid
}

// RevokeKey 撤销密钥，由它创建且尚未用完的安装命令同时失效。
func (s *Store) RevokeKey(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	return s.update(func() error {
		i := slices.IndexFunc(s.state.Keys, func(k *Key) bool { return k.ID == id && k.RevokedAt == nil })
		if i < 0 {
			return ErrInvalid
		}
		s.state.Keys[i].RevokedAt = &now
		for _, in := range s.state.Installs {
			if in.KeyID == id && in.RevokedAt == nil {
				in.RevokedAt = &now
			}
		}
		return nil
	})
}

// AddInstall 创建安装码并返回明文。
func (s *Store) AddInstall(in Install, validFor time.Duration) (*Install, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plain, hash := newSecret(installPrefix)
	in.ID, in.Hash, in.CreatedAt, in.Uses, in.RevokedAt = newID(), hash, s.now().UTC(), []Use{}, nil
	in.ExpiresAt = in.CreatedAt.Add(validFor)
	err := s.update(func() error {
		active := 0
		for _, x := range s.state.Installs {
			if x.usable(in.CreatedAt) == nil {
				active++
			}
		}
		if active >= maxInstalls {
			return ErrLimit
		}
		s.state.Installs = append(s.state.Installs, &in)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	out := in
	return &out, plain, nil
}

func (i *Install) usable(now time.Time) error {
	if i.RevokedAt != nil || !now.Before(i.ExpiresAt) || len(i.Uses) >= i.MaxUses {
		return ErrInvalid
	}
	return nil
}

// RevokeInstall 撤销安装命令。keyID 非空时只能撤销该密钥自己创建的。
func (s *Store) RevokeInstall(id, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	return s.update(func() error {
		i := slices.IndexFunc(s.state.Installs, func(x *Install) bool {
			return x.ID == id && x.RevokedAt == nil && (keyID == "" || x.KeyID == keyID)
		})
		if i < 0 {
			return ErrInvalid
		}
		s.state.Installs[i].RevokedAt = &now
		return nil
	})
}

// Redeem 使用安装码登记一台机器。
//
// create 收到安装码、第几台，以及同一台机器此前的登记（没有则为 nil）。同一台机器重试不占用次数，
// 因此安装中断后可以重新执行同一条命令。create 失败时不占用次数。
func (s *Store) Redeem(plain, machine string, create func(in Install, n int, previous *Use) (Use, error)) (Use, error) {
	if !strings.HasPrefix(plain, installPrefix) {
		return Use{}, ErrInvalid
	}
	hash, machine := digest(plain), digest(machine)
	s.mu.Lock()
	now := s.now().UTC()
	i := slices.IndexFunc(s.state.Installs, func(x *Install) bool { return x.Hash == hash })
	if i < 0 {
		s.mu.Unlock()
		return Use{}, ErrInvalid
	}
	in := s.state.Installs[i]
	var previous *Use
	for _, u := range in.Uses {
		if u.Machine == machine {
			previous = &u
		}
	}
	expired := in.RevokedAt != nil || !now.Before(in.ExpiresAt)
	n := len(in.Uses) + s.reserved[in.ID] + 1
	if expired || previous == nil && n > in.MaxUses {
		s.mu.Unlock()
		return Use{}, ErrInvalid
	}
	if previous == nil {
		s.reserved[in.ID]++
	}
	id, snapshot := in.ID, *in
	s.mu.Unlock()

	use, err := create(snapshot, n, previous)

	s.mu.Lock()
	defer s.mu.Unlock()
	if previous == nil {
		if s.reserved[id]--; s.reserved[id] == 0 {
			delete(s.reserved, id)
		}
	}
	if err != nil || previous != nil {
		return use, err
	}
	use.Machine, use.At = machine, now
	err = s.update(func() error {
		// 登记期间列表可能变化，按编号重新定位。
		if i := slices.IndexFunc(s.state.Installs, func(x *Install) bool { return x.ID == id }); i >= 0 {
			s.state.Installs[i].Uses = append(s.state.Installs[i].Uses, use)
		}
		return nil
	})
	return use, err
}

// List 返回全部密钥与安装命令，新的在前，不含摘要。
func (s *Store) List() ([]Key, []Install) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys, installs := []Key{}, []Install{}
	for _, k := range slices.Backward(s.state.Keys) {
		c := *k
		c.Hash = ""
		keys = append(keys, c)
	}
	for _, i := range slices.Backward(s.state.Installs) {
		c := *i
		c.Hash, c.Uses = "", slices.Clone(i.Uses)
		for n := range c.Uses {
			c.Uses[n].Machine = ""
		}
		installs = append(installs, c)
	}
	return keys, installs
}
