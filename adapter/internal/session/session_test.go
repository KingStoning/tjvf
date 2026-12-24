package session

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const master = "0123456789abcdef0123456789abcdef"

func request(c *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(c)
	return r
}

func TestRoundTripAndExpiry(t *testing.T) {
	s, err := NewSealer(master, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	c, err := s.Cookie(Session{ZabbixSession: "zbx-secret-session", UserID: "7"})
	if err != nil {
		t.Fatal(err)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("cookie attributes: %+v", c)
	}
	if strings.Contains(c.Value, "zbx-secret") {
		t.Error("session leaked in cookie")
	}
	got, err := s.Open(request(c))
	if err != nil || got.ZabbixSession != "zbx-secret-session" || got.UserID != "7" {
		t.Fatalf("%+v %v", got, err)
	}
	now = now.Add(time.Hour + time.Second)
	if _, err := s.Open(request(c)); !errors.Is(err, ErrInvalid) {
		t.Error("expired cookie accepted")
	}
}

func TestTamperedOrForeignCookiesAreRejected(t *testing.T) {
	s, _ := NewSealer(master, time.Hour)
	other, _ := NewSealer(strings.Repeat("x", 32), time.Hour)
	c, _ := s.Cookie(Session{ZabbixSession: "a", UserID: "1"})
	foreign, _ := other.Cookie(Session{ZabbixSession: "a", UserID: "1"})
	for i := range c.Value {
		flipped := *c
		b := []byte(c.Value)
		b[i] = map[bool]byte{true: 'B', false: 'A'}[b[i] == 'A']
		flipped.Value = string(b)
		if got, err := s.Open(request(&flipped)); err == nil && got.UserID != "1" {
			t.Fatalf("tampered at %d accepted: %+v", i, got)
		}
	}
	for _, v := range []string{"", "x", "%%%", foreign.Value, c.Value[:len(c.Value)-4]} {
		bad := *c
		bad.Value = v
		if _, err := s.Open(request(&bad)); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %q", v)
		}
	}
	if _, err := s.Open(httptest.NewRequest(http.MethodGet, "/", nil)); !errors.Is(err, ErrInvalid) {
		t.Error("missing cookie accepted")
	}
}

func TestCSRFIsBoundToSession(t *testing.T) {
	s, _ := NewSealer(master, time.Hour)
	a, b := Session{ZabbixSession: "a"}, Session{ZabbixSession: "b"}
	if !s.CheckCSRF(a, s.CSRF(a)) || s.CheckCSRF(b, s.CSRF(a)) || s.CheckCSRF(a, "") {
		t.Error("csrf token not bound to its session")
	}
}

func TestShortMasterKeyIsRefused(t *testing.T) {
	if _, err := NewSealer("short", time.Hour); err == nil {
		t.Error("weak key accepted")
	}
	a, _ := DeriveKey(master, "cookie")
	b, _ := DeriveKey(master, "csrf")
	if string(a) == string(b) {
		t.Error("purposes share a key")
	}
}
