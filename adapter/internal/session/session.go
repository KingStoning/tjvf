// Package session 把 Zabbix 会话密封进 Cookie，服务端不保存会话表。
package session

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// CookieName 使用 __Host- 前缀：浏览器强制要求 Secure、Path=/ 且不带 Domain。
const CookieName = "__Host-litemon"

// ErrInvalid 表示 Cookie 缺失、被篡改或已过期。
var ErrInvalid = errors.New("invalid session")

// Session 是密封内容。
type Session struct {
	ZabbixSession string `json:"s"`
	UserID        string `json:"u"`
	IssuedAt      int64  `json:"t"`
}

// Sealer 可并发使用。
type Sealer struct {
	aead    cipher.AEAD
	csrfKey []byte
	ttl     time.Duration
	now     func() time.Time
}

// DeriveKey 从主密钥派生用途独立的子密钥。
func DeriveKey(master, purpose string) ([]byte, error) {
	if len(master) < 32 {
		return nil, errors.New("主密钥至少需要 32 个字符")
	}
	return hkdf.Key(sha256.New, []byte(master), nil, "litemon/v1/"+purpose, 32)
}

// NewSealer 创建密封器。
func NewSealer(master string, ttl time.Duration) (*Sealer, error) {
	key, err := DeriveKey(master, "cookie")
	if err != nil {
		return nil, err
	}
	csrf, err := DeriveKey(master, "csrf")
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead, csrfKey: csrf, ttl: ttl, now: time.Now}, nil
}

// Cookie 生成会话 Cookie。
func (s *Sealer) Cookie(v Session) (*http.Cookie, error) {
	v.IssuedAt = s.now().Unix()
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	sealed := s.aead.Seal(nil, nil, raw, []byte(CookieName))
	return s.cookie(base64.RawURLEncoding.EncodeToString(sealed), int(s.ttl/time.Second)), nil
}

// Clear 返回用于清除会话的 Cookie。
func (s *Sealer) Clear() *http.Cookie { return s.cookie("", -1) }

func (s *Sealer) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: CookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
}

// Open 读取并校验请求中的会话。
func (s *Sealer) Open(r *http.Request) (Session, error) {
	var v Session
	c, err := r.Cookie(CookieName)
	if err != nil {
		return v, ErrInvalid
	}
	sealed, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return v, ErrInvalid
	}
	raw, err := s.aead.Open(nil, nil, sealed, []byte(CookieName))
	if err != nil || json.Unmarshal(raw, &v) != nil || v.ZabbixSession == "" {
		return Session{}, ErrInvalid
	}
	if s.now().Sub(time.Unix(v.IssuedAt, 0)) > s.ttl {
		return Session{}, ErrInvalid
	}
	return v, nil
}

// CSRF 返回与会话绑定的防跨站令牌。
func (s *Sealer) CSRF(v Session) string {
	mac := hmac.New(sha256.New, s.csrfKey)
	mac.Write([]byte(v.ZabbixSession))
	return hex.EncodeToString(mac.Sum(nil))
}

// CheckCSRF 以固定时间比较令牌。
func (s *Sealer) CheckCSRF(v Session, token string) bool {
	return hmac.Equal([]byte(s.CSRF(v)), []byte(token))
}
