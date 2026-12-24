// Package jmstest 模拟 JumpServer 接口，供测试使用。应答的字段与格式取自 v4.10.22 的真实返回。
package jmstest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"
)

// Credential 是模拟服务接受的 AccessKey。
const Credential = "11111111-2222-3333-4444-555555555555:demo-secret"

// 测试资产与用户的编号。
const (
	AssetA = "27389abe-d6c7-41a8-8940-4bde92040aaa"
	AssetB = "1ba24790-4b30-4ffe-8110-23e63fa1fe98"
	UserID = "d45fa835-2590-4568-8d6e-707d786470b0"
)

type obj = map[string]any

// Session 是一条会话记录。
type Session struct {
	ID         string
	User       string
	Asset      string
	Start, End time.Time
}

// Server 是模拟的堡垒机。字段可在持有锁时修改。
type Server struct {
	*httptest.Server
	mu       sync.Mutex
	Down     bool
	Keep     bool // 受理终止请求但不断开，模拟终端组件没有响应
	AllDates bool // 忽略查询的起始时间
	Assets   map[string]obj
	Users    []obj
	Perms    map[string][]obj // 用户/资产 -> 可用账号
	Sessions []*Session
	Killed   []string
	Now      func() time.Time
}

func account(id, name string, privileged bool) obj {
	return obj{"id": id, "alias": id, "name": name, "username": name, "privileged": privileged, "has_secret": true, "actions": []obj{{"value": "connect"}}}
}

// 可授权的账号。
var (
	Ops  = account("fe7117df-0000-0000-0000-000000000001", "ops", false)
	Root = account("c7a46f96-0000-0000-0000-000000000002", "root", true)
	// Wheel 的名称看不出特权，只有资产详情中标明。
	Wheel = account("c7a46f96-0000-0000-0000-000000000003", "deploy", true)
	// PlainRoot 没有标为特权，但名称就是 root。
	PlainRoot = account("c7a46f96-0000-0000-0000-000000000004", "root", false)
)

func asset(id, name, address string) obj {
	return obj{"id": id, "name": name, "address": address, "is_active": true, "platform": obj{"id": 1, "name": "Linux"},
		"protocols": []obj{{"name": "ssh", "port": 22}, {"name": "sftp", "port": 22}}, "accounts": []obj{Ops, Root, Wheel, PlainRoot}}
}

// New 启动模拟服务，内有两项资产和一个已启用 MFA 的用户 panel-admin，授权使用普通账号 ops。
func New(now func() time.Time) *Server {
	s := &Server{Now: now, Assets: map[string]obj{AssetA: asset(AssetA, "demo-a", "device-a"), AssetB: asset(AssetB, "demo-b", "device-b")},
		Users: []obj{{"id": UserID, "username": "panel-admin", "is_active": true, "is_valid": true, "login_blocked": false, "mfa_enabled": true}},
		Perms: map[string][]obj{UserID + "/" + AssetA: {Ops}, UserID + "/" + AssetB: {Ops}}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	return s
}

// CA 返回服务证书，供客户端信任。
func (s *Server) CA() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
}

// Change 在持有锁时修改状态。
func (s *Server) Change(f func(*Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// Connect 模拟用户在堡垒机中打开终端，返回会话编号。
func (s *Server) Connect(assetID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprintf("59d63e13-0000-0000-0000-%012d", len(s.Sessions)+1)
	s.Sessions = append(s.Sessions, &Session{ID: id, User: UserID, Asset: assetID, Start: s.Now()})
	return id
}

// Disconnect 模拟用户退出或空闲超时。
func (s *Server) Disconnect(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finish(id)
}

func (s *Server) finish(id string) {
	for _, x := range s.Sessions {
		if x.ID == id && x.End.IsZero() {
			x.End = s.Now()
		}
	}
}

func (s *Server) signed(r *http.Request) bool {
	id, secret, _ := strings.Cut(Credential, ":")
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "(request-target): %s %s\naccept: application/json\ndate: %s", strings.ToLower(r.Method), r.URL.RequestURI(), r.Header.Get("Date"))
	return r.Header.Get("Authorization") == fmt.Sprintf(`Signature keyId="%s",algorithm="hmac-sha256",headers="(request-target) accept date",signature="%s"`,
		id, base64.StdEncoding.EncodeToString(m.Sum(nil)))
}

func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.In(time.FixedZone("CST", 8*3600)).Format("2006/01/02 15:04:05 -0700")
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	write := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	missing := func() {
		write(http.StatusNotFound, obj{"detail": "Object object does not exist", "code": "object_does_not_exist"})
	}
	if s.Down {
		write(http.StatusBadGateway, obj{})
		return
	}
	if !s.signed(r) || r.Header.Get("X-JMS-ORG") == "" {
		write(http.StatusUnauthorized, obj{"code": "not_authenticated"})
		return
	}
	q, path := r.URL.Query(), strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/"), "/")
	switch route := r.Method + " " + strings.Join(path[:min(2, len(path))], "/"); {
	case route == "GET users/profile":
		write(200, obj{"username": "litemon-api"})
	case route == "GET users/users":
		write(200, slices.DeleteFunc(slices.Clone(s.Users), func(u obj) bool { return u["username"] != q.Get("username") }))
	case route == "GET assets/assets" && len(path) == 3:
		if a, ok := s.Assets[path[2]]; ok {
			write(200, a)
		} else {
			missing()
		}
	case route == "GET assets/assets":
		rows := []obj{}
		for _, id := range []string{AssetA, AssetB} {
			if a, ok := s.Assets[id]; ok && strings.Contains(a["name"].(string), q.Get("search")) {
				rows = append(rows, a)
			}
		}
		write(200, obj{"count": len(rows), "results": rows})
	case route == "GET perms/users" && len(path) == 5:
		a, ok := s.Assets[path[4]]
		accounts := s.Perms[path[2]+"/"+path[4]]
		if !ok || accounts == nil {
			missing()
			return
		}
		write(200, obj{"id": path[4], "is_active": a["is_active"], "permed_protocols": a["protocols"], "permed_accounts": accounts})
	case route == "GET terminal/sessions":
		from, err := time.Parse(time.RFC3339, q.Get("date_from"))
		if err != nil || q.Get("date_to") == "" {
			write(http.StatusBadRequest, obj{})
			return
		}
		rows := []obj{}
		for _, x := range s.Sessions {
			if x.User == q.Get("user_id") && x.Asset == q.Get("asset_id") && (s.AllDates || !x.Start.Before(from)) {
				rows = append(rows, obj{"id": x.ID, "is_finished": !x.End.IsZero(), "date_start": stamp(x.Start), "date_end": stamp(x.End)})
			}
		}
		write(200, obj{"count": len(rows), "results": rows})
	case route == "POST terminal/tasks" && path[2] == "kill-session":
		var ids []string
		_ = json.NewDecoder(r.Body).Decode(&ids)
		for _, id := range ids {
			s.Killed = append(s.Killed, id)
			if !s.Keep {
				s.finish(id)
			}
		}
		write(200, obj{"ok": ids})
	default:
		missing()
	}
}
