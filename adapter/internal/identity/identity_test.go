package identity

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/session"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

type fakeUser struct {
	id, password, role string
	groups             []string // 可见主机组
}

type fakeHost struct {
	id, host, name, status string
	groups                 []string
	tags                   []obj
}

// fakeZabbix 按会话过滤可见对象，错误措辞取自真实的 Zabbix 7.0.33。
type fakeZabbix struct {
	mu       sync.Mutex
	users    map[string]*fakeUser
	sessions map[string]string // 会话 -> 用户名
	hosts    []*fakeHost
	groups   map[string]string // ID -> 名称
	down     bool
	hang     bool
	writes   []string
	params   map[string]map[string]any
	n        int
}

func (f *fakeZabbix) Do(ctx context.Context, token, method string, params, out any) error {
	return f.Batch(ctx, token, zabbix.Call{Method: method, Params: params, Out: out})
}

func (f *fakeZabbix) Batch(ctx context.Context, token string, calls ...zabbix.Call) error {
	if f.hang {
		<-ctx.Done()
		return zabbix.ErrUnavailable
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return zabbix.ErrUnavailable
	}
	for _, c := range calls {
		if !slices.Contains(Methods, c.Method) {
			return fmt.Errorf("undeclared method %s", c.Method)
		}
		res, err := f.call(token, c)
		if err != nil {
			return err
		}
		if c.Out != nil {
			raw, _ := json.Marshal(res)
			if err := json.Unmarshal(raw, c.Out); err != nil {
				return err
			}
		}
	}
	return nil
}

func denied(method, data string) error {
	return &zabbix.APIError{Method: method, Code: -32500, Message: "Application error.", Data: data}
}

func (f *fakeZabbix) call(token string, c zabbix.Call) (any, error) {
	raw, _ := json.Marshal(c.Params)
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	if c.Method == "user.login" {
		u, ok := f.users[p["username"].(string)]
		if !ok || u.password != p["password"] {
			return nil, denied(c.Method, "Incorrect user name or password or account is temporarily blocked.")
		}
		f.n++
		sid := fmt.Sprintf("session-%d", f.n)
		f.sessions[sid] = p["username"].(string)
		return obj{"sessionid": sid, "userid": u.id}, nil
	}
	name, ok := f.sessions[token]
	if !ok {
		return nil, denied(c.Method, "Session terminated, re-login, please.")
	}
	u := f.users[name]
	switch c.Method {
	case "user.logout":
		delete(f.sessions, token)
		return true, nil
	case "user.get":
		return []obj{{"userid": u.id, "username": name, "role": obj{"type": u.role}}}, nil
	case "hostgroup.get":
		rows := []obj{}
		for _, id := range u.groups {
			if ids, ok := p["groupids"].([]any); ok && !slices.Contains(ids, any(id)) {
				continue
			}
			if want := p["filter"].(map[string]any)["name"].([]any); slices.Contains(want, any(f.groups[id])) {
				rows = append(rows, obj{"groupid": id, "name": f.groups[id]})
			}
		}
		return rows, nil
	case "host.get":
		rows := []obj{}
		filter, _ := p["filter"].(map[string]any)
		for _, h := range f.hosts {
			if !slices.ContainsFunc(h.groups, func(g string) bool { return slices.Contains(u.groups, g) }) {
				continue
			}
			if ids, ok := p["groupids"].([]any); ok && !slices.ContainsFunc(h.groups, func(g string) bool { return slices.Contains(ids, any(g)) }) {
				continue
			}
			if want, ok := filter["host"].([]any); ok && !slices.Contains(want, any(h.host)) {
				continue
			}
			if want, ok := filter["status"]; ok && fmt.Sprint(want) != h.status {
				continue
			}
			gs := []obj{}
			for _, g := range h.groups {
				gs = append(gs, obj{"groupid": g, "name": f.groups[g]})
			}
			rows = append(rows, obj{"hostid": h.id, "host": h.host, "name": h.name, "status": h.status, "hostgroups": gs, "tags": h.tags, "inheritedTags": []obj{{"tag": "source", "value": "collector"}}})
		}
		return rows, nil
	case "trigger.get":
		return []obj{{"triggerid": "500"}}, nil
	case "maintenance.get":
		return []obj{{"maintenanceid": "9", "name": "n", "description": "更换电源", "active_since": "1000", "active_till": "99999999999", "hosts": []obj{{"name": "旧机 01"}}}}, nil
	case "template.get":
		return []obj{{"templateid": "700"}}, nil
	case "host.create":
		if slices.ContainsFunc(f.hosts, func(o *fakeHost) bool { return o.name == p["name"] }) {
			return nil, denied(c.Method, fmt.Sprintf(`Host with the same visible name "%s" already exists.`, p["name"]))
		}
		h := &fakeHost{id: fmt.Sprint(100 + len(f.hosts)), host: p["host"].(string), name: p["name"].(string), status: "0"}
		for _, g := range p["groups"].([]any) {
			h.groups = append(h.groups, g.(map[string]any)["groupid"].(string))
		}
		for _, t := range p["tags"].([]any) {
			h.tags = append(h.tags, t.(map[string]any))
		}
		f.hosts, f.params[c.Method] = append(f.hosts, h), p
		f.writes = append(f.writes, c.Method)
		return obj{"hostids": []string{h.id}}, nil
	case "host.update":
		for _, h := range f.hosts {
			if h.id != p["hostid"] {
				continue
			}
			if v, ok := p["status"]; ok {
				h.status = fmt.Sprint(v)
			}
			if v, ok := p["name"]; ok {
				if slices.ContainsFunc(f.hosts, func(o *fakeHost) bool { return o != h && o.name == v }) {
					return nil, denied(c.Method, fmt.Sprintf(`Host with the same visible name "%s" already exists.`, v))
				}
				h.name = v.(string)
			}
			if v, ok := p["groups"].([]any); ok {
				h.groups = nil
				for _, g := range v {
					h.groups = append(h.groups, g.(map[string]any)["groupid"].(string))
				}
			}
			if v, ok := p["tags"].([]any); ok {
				h.tags = nil
				for _, t := range v {
					h.tags = append(h.tags, t.(map[string]any))
				}
			}
		}
	}
	f.writes = append(f.writes, c.Method)
	f.params[c.Method] = p
	return obj{}, nil
}

type env struct {
	*testing.T
	zbx    *fakeZabbix
	srv    *Server
	h      http.Handler
	now    time.Time
	policy string
	dir    string
}

type client struct {
	*env
	cookie, csrf string
}

func setup(t *testing.T) *env {
	e := &env{T: t, now: time.Unix(1_800_000_000, 0), dir: t.TempDir()}
	e.policy = filepath.Join(t.TempDir(), "ops.json")
	e.zbx = &fakeZabbix{
		users: map[string]*fakeUser{
			"admin":  {"3", "Right-Pass-1", "2", []string{"5", "22", "24", "25", "26"}},
			"viewer": {"7", "Right-Pass-2", "1", []string{"22"}},
			"vps":    {"8", "Right-Pass-3", "1", []string{"24"}},
		},
		sessions: map[string]string{}, params: map[string]map[string]any{},
		groups: map[string]string{"5": "Discovered hosts", "22": "旧固件", "24": "VPS", "25": "待审核", "26": "采集网关", "99": "内部"},
		hosts: []*fakeHost{
			{"1", "old-01", "旧机 01", "0", []string{"22"}, []obj{{"tag": "verified", "value": "yes"}}},
			{"2", "vps-01", "云主机 01", "0", []string{"24"}, nil},
			{"3", "new-01", "new-01", "1", []string{"25", "5"}, nil},
			{"4", "gw-01", "网关 A", "0", []string{"26"}, []obj{{"tag": "role", "value": "gateway"}}},
		},
	}
	sealer, err := session.NewSealer(strings.Repeat("k", 32), 12*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	log, err := audit.Open(e.dir, []byte(strings.Repeat("a", 32)))
	if err != nil {
		t.Fatal(err)
	}
	e.srv = &Server{Zabbix: e.zbx, Sealer: sealer, Audit: log, Site: Site{Name: "测试站点"}, DisplayGroups: []string{"旧固件", "新固件", "VPS"},
		OpsPolicyPath: e.policy, StaleFor: 10 * time.Minute, Now: func() time.Time { return e.now },
		LoginIP: ratelimit.New(600, 100), LoginUser: ratelimit.New(600, 100)}
	e.h = e.srv.Handler()
	return e
}

func (c *client) do(method, path string, body any, edit ...func(*http.Request)) (int, obj) {
	c.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = strings.NewReader(string(raw))
	}
	r := httptest.NewRequest(method, path, rd)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.cookie != "" {
		r.Header.Set("Cookie", c.cookie)
	}
	for _, f := range edit {
		f(r)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if sc := w.Header().Get("Set-Cookie"); sc != "" {
		c.cookie, _, _ = strings.Cut(sc, ";")
	}
	var out obj
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *env) login(user, password string) *client {
	e.Helper()
	c := &client{env: e}
	code, body := c.do("POST", "/api/v1/auth/login", obj{"username": user, "password": password})
	if code != 200 {
		e.Fatalf("login %s: %d %v", user, code, body)
	}
	c.csrf = body["csrfToken"].(string)
	return c
}

func (e *env) audits() string {
	e.Helper()
	recs, err := e.srv.Audit.Recent(100)
	if err != nil {
		e.Fatal(err)
	}
	var out []string
	for _, r := range slices.Backward(recs) {
		out = append(out, r.Event+":"+r.Actor+":"+r.Target+":"+r.Result+":"+r.Detail)
	}
	return strings.Join(out, "\n")
}

// breakAudit 让审计目录消失，之后的写入必然失败。
func (e *env) breakAudit() {
	e.Helper()
	if err := e.srv.Audit.Close(); err != nil {
		e.Fatal(err)
	}
	if err := os.RemoveAll(e.dir); err != nil {
		e.Fatal(err)
	}
}

func TestLogin(t *testing.T) {
	e := setup(t)
	c := &client{env: e}
	unknown, a := c.do("POST", "/api/v1/auth/login", obj{"username": "nobody", "password": "x"})
	wrong, b := c.do("POST", "/api/v1/auth/login", obj{"username": "viewer", "password": "x"})
	if unknown != 401 || wrong != 401 || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("user enumeration possible: %d %v / %d %v", unknown, a, wrong, b)
	}
	if code, _ := c.do("GET", "/api/v1/session", nil); code != 401 {
		t.Errorf("anonymous session: %d", code)
	}
	v := e.login("viewer", "Right-Pass-2")
	_, body := v.do("GET", "/api/v1/session", nil)
	if u := body["user"].(obj); u["role"] != "viewer" || len(body["groups"].([]any)) != 1 {
		t.Errorf("%v", body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "session-") {
		t.Error("zabbix session leaked to the browser")
	}
	if log := e.audits(); strings.Contains(log, "Right-Pass") || !strings.Contains(log, "login:viewer::denied") || !strings.Contains(log, "login:viewer::success") {
		t.Errorf("audit: %s", log)
	}
}

func TestLoginRejectsCrossSiteAndForms(t *testing.T) {
	e := setup(t)
	c := &client{env: e}
	body := obj{"username": "viewer", "password": "Right-Pass-2"}
	for name, edit := range map[string]func(*http.Request){
		"cross-site": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"same-site":  func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"form":       func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") },
	} {
		if code, _ := c.do("POST", "/api/v1/auth/login", body, edit); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := setup(t)
	e.srv.LoginUser = ratelimit.New(1, 3)
	c := &client{env: e}
	codes := []int{}
	for range 5 {
		code, _ := c.do("POST", "/api/v1/auth/login", obj{"username": "Viewer", "password": "x"})
		codes = append(codes, code)
	}
	if codes[2] != 401 || codes[3] != 429 {
		t.Errorf("%v", codes)
	}
	if code, _ := c.do("POST", "/api/v1/auth/login", obj{"username": "vps", "password": "Right-Pass-3"}); code != 200 {
		t.Errorf("other users must not be blocked: %d", code)
	}
}

func TestWritesNeedCSRFAndSameOrigin(t *testing.T) {
	e := setup(t)
	c := e.login("admin", "Right-Pass-1")
	other := e.login("admin", "Right-Pass-1")
	path, body := "/api/v1/admin/devices/old-01/revoke", obj{"reason": "退役"}
	for name, edit := range map[string]func(*http.Request){
		"missing token":  func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
		"other session":  func(r *http.Request) { r.Header.Set("X-CSRF-Token", other.csrf) },
		"cross site":     func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"plain textbody": func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
	} {
		if code, _ := c.do("POST", path, body, edit); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if len(e.zbx.writes) != 0 {
		t.Errorf("writes happened: %v", e.zbx.writes)
	}
}

func TestViewerCannotDiscoverAdminAPI(t *testing.T) {
	e := setup(t)
	v := e.login("viewer", "Right-Pass-2")
	_, missing := v.do("GET", "/api/v1/no-such-path", nil)
	for _, p := range []string{"devices", "maintenance", "audit"} {
		if code, body := v.do("GET", "/api/v1/admin/"+p, nil); code != 404 || fmt.Sprint(body) != fmt.Sprint(missing) {
			t.Errorf("%s: %d %v", p, code, body)
		}
	}
	for _, p := range []string{"devices/old-01/approve", "devices/old-01/group", "devices/old-01/revoke", "maintenance", "maintenance/9/end"} {
		if code, _ := v.do("POST", "/api/v1/admin/"+p, obj{}); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if len(e.zbx.writes) != 0 {
		t.Errorf("writes happened: %v", e.zbx.writes)
	}
}

func TestPrincipalReflectsRevocationImmediately(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	nodes := func() string {
		_, body := a.do("GET", "/internal/v1/principal", nil)
		m, _ := body["nodes"].(obj)
		out := []string{}
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return strings.Join(out, ",")
	}
	if got := nodes(); got != "gw-01,old-01,vps-01" {
		t.Fatalf("pending devices must not be visible: %s", got)
	}
	e.zbx.hosts[0].status = "1"
	if got := nodes(); got != "gw-01,vps-01" {
		t.Errorf("disabled device still visible: %s", got)
	}
	e.zbx.users["admin"].groups = []string{"22"}
	if got := nodes(); got != "" {
		t.Errorf("group removal not applied: %s", got)
	}
	clear(e.zbx.sessions)
	if code, _ := a.do("GET", "/internal/v1/principal", nil); code != 401 {
		t.Errorf("terminated session: %d", code)
	}
}

func TestStaleFallbackIsReadOnlyAndBounded(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	fresh := *a
	e.zbx.down = true
	code, body := a.do("GET", "/internal/v1/principal", nil)
	if code != 200 || body["unverified"] != true {
		t.Fatalf("fallback: %d %v", code, body)
	}
	if code, _ := a.do("POST", "/api/v1/admin/devices/old-01/revoke", obj{"reason": "x"}); code != 503 {
		t.Errorf("write on unverified session: %d", code)
	}
	if code, _ := fresh.do("POST", "/api/v1/auth/login", obj{"username": "viewer", "password": "Right-Pass-2"}); code != 503 {
		t.Errorf("login while upstream down: %d", code)
	}
	e.now = e.now.Add(11 * time.Minute)
	if code, _ := a.do("GET", "/internal/v1/principal", nil); code != 503 {
		t.Errorf("fallback must expire: %d", code)
	}
}

func TestHangingUpstreamFallsBackBeforeCallerGivesUp(t *testing.T) {
	e := setup(t)
	e.srv.VerifyTimeout = 50 * time.Millisecond
	a := e.login("admin", "Right-Pass-1")
	e.zbx.hang = true
	for i, limit := range []time.Duration{time.Second, 40 * time.Millisecond} {
		started := time.Now()
		code, body := a.do("GET", "/internal/v1/principal", nil)
		if took := time.Since(started); code != 200 || body["unverified"] != true || took > limit {
			t.Errorf("request %d: %d %v after %s", i, code, body["unverified"], took)
		}
	}
	e.zbx.hang = false
	e.now = e.now.Add(retryAfter)
	if code, body := a.do("GET", "/internal/v1/principal", nil); code != 200 || body["unverified"] == true {
		t.Errorf("recovery must verify again: %d %v", code, body)
	}
}

func TestLogoutRevokesUpstreamSession(t *testing.T) {
	e := setup(t)
	c := e.login("viewer", "Right-Pass-2")
	old := c.cookie
	if code, _ := c.do("POST", "/api/v1/auth/logout", obj{}); code != 200 {
		t.Fatalf("logout: %d", code)
	}
	if len(e.zbx.sessions) != 0 {
		t.Error("zabbix session survived logout")
	}
	replay := &client{env: e, cookie: old}
	if code, _ := replay.do("GET", "/api/v1/session", nil); code != 401 {
		t.Errorf("replayed cookie: %d", code)
	}
}

func TestApprove(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	path := "/api/v1/admin/devices/new-01/approve"
	ok := obj{"name": " 旧机 02\u202e ", "groupId": "22", "gateway": "gw-01", "verified": true}
	for name, body := range map[string]obj{
		"empty name":    {"name": " ", "groupId": "22"},
		"long name":     {"name": strings.Repeat("长", 65), "groupId": "22"},
		"unknown group": {"name": "x", "groupId": "99"},
		"bad gateway":   {"name": "x", "groupId": "22", "gateway": "../x"},
		"unknown field": {"name": "x", "groupId": "22", "command": "id"},
	} {
		if code, _ := a.do("POST", path, body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if len(e.zbx.writes) != 0 {
		t.Fatalf("writes happened: %v", e.zbx.writes)
	}
	if code, body := a.do("POST", path, ok); code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	if got := strings.Join(e.zbx.writes, ","); got != "trigger.update,host.update" {
		t.Errorf("dependency must exist before the device is enabled: %s", got)
	}
	h := e.zbx.hosts[2]
	if h.name != "旧机 02" || h.status != "0" || strings.Join(h.groups, ",") != "22" || len(h.tags) != 2 {
		t.Errorf("%+v", h)
	}
	if code, _ := a.do("POST", path, ok); code != 409 {
		t.Errorf("second approval: %d", code)
	}
	if code, _ := a.do("POST", "/api/v1/admin/devices/missing/approve", ok); code != 404 {
		t.Errorf("missing device: %d", code)
	}
}

func TestDuplicateAliasIsRejected(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	code, body := a.do("POST", "/api/v1/admin/devices/new-01/approve", obj{"name": "旧机 01", "groupId": "22", "gateway": "", "verified": false})
	if code != 409 || !strings.Contains(fmt.Sprint(body), "已被其他设备占用") {
		t.Errorf("%d %v", code, body)
	}
	if !strings.Contains(e.audits(), "device.approve:admin:new-01:failed") {
		t.Errorf("failure not audited: %s", e.audits())
	}
}

func TestAdminWritesFailClosedWithoutAudit(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	e.breakAudit()
	for path, body := range map[string]obj{
		"devices/new-01/approve": {"name": "x", "groupId": "22", "gateway": "", "verified": false},
		"devices/old-01/group":   {"groupId": "24"},
		"devices/old-01/revoke":  {"reason": "x"},
		"maintenance":            {"nodeIds": []string{"old-01"}, "durationMin": 30, "reason": "x"},
		"maintenance/9/end":      {},
	} {
		if code, _ := a.do("POST", "/api/v1/admin/"+path, body); code != 503 {
			t.Errorf("%s: %d", path, code)
		}
	}
	if len(e.zbx.writes) != 0 {
		t.Errorf("writes happened without audit: %v", e.zbx.writes)
	}
}

func TestMaintenance(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	for name, body := range map[string]obj{
		"none":      {"nodeIds": []string{}, "durationMin": 30, "reason": "x"},
		"too short": {"nodeIds": []string{"old-01"}, "durationMin": 1, "reason": "x"},
		"too long":  {"nodeIds": []string{"old-01"}, "durationMin": 60 * 24 * 8, "reason": "x"},
		"no reason": {"nodeIds": []string{"old-01"}, "durationMin": 30, "reason": " "},
	} {
		if code, _ := a.do("POST", "/api/v1/admin/maintenance", body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _ := a.do("POST", "/api/v1/admin/maintenance", obj{"nodeIds": []string{"old-01", "ghost"}, "durationMin": 30, "reason": "x"}); code != 404 {
		t.Errorf("unknown device: %d", code)
	}
	if code, body := a.do("POST", "/api/v1/admin/maintenance", obj{"nodeIds": []string{"old-01"}, "durationMin": 30, "reason": "换电源"}); code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	p := e.zbx.params["maintenance.create"]
	if p["active_till"].(float64)-p["active_since"].(float64) != 1800 || p["maintenance_type"].(float64) != 0 {
		t.Errorf("%v", p)
	}
	if code, _ := a.do("POST", "/api/v1/admin/maintenance/abc/end", obj{}); code != 404 {
		t.Errorf("bad id: %d", code)
	}
}

func (e *env) writePolicy(body string) {
	e.Helper()
	if err := os.WriteFile(e.policy, []byte(body), 0o600); err != nil {
		e.Fatal(err)
	}
}

func TestOpsEntry(t *testing.T) {
	e := setup(t)
	v := e.login("admin", "Right-Pass-1")
	readOnly := e.login("viewer", "Right-Pass-2")
	other := e.login("vps", "Right-Pass-3")
	available := func(c *client, id string) string {
		code, body := c.do("GET", "/api/v1/ops/nodes/"+id, nil)
		return fmt.Sprint(code, body["available"])
	}
	open := func(c *client, id, ticket string) (int, obj) {
		return c.do("POST", "/api/v1/ops/nodes/"+id+"/sessions", obj{"ticket": ticket})
	}
	grant := func(until time.Time) string {
		return fmt.Sprintf(`{"portalUrl":"https://bastion.example/connect?asset={nodeId}&ref={auditId}","grants":[{"user":"admin","nodes":["old-01"],"expiresAt":%[1]q},{"user":"viewer","nodes":["old-01"],"expiresAt":%[1]q}]}`, until.Format(time.RFC3339))
	}
	if got := available(v, "old-01"); got != "200 false" {
		t.Errorf("no ops system configured: %s", got)
	}
	e.writePolicy(grant(e.now.Add(time.Hour)))
	if got := available(v, "old-01"); got != "200 true" {
		t.Errorf("granted: %s", got)
	}
	// 只读用户即使在授权名单中也不能使用。
	if code, _ := open(readOnly, "old-01", "OPS-1000"); code != 403 || available(readOnly, "old-01") != "200 false" {
		t.Errorf("read-only user: %d", code)
	}
	// 跨组访问与不存在的设备不可区分。
	if a, b := available(other, "old-01"), available(other, "ghost"); a != b || !strings.HasPrefix(a, "404") {
		t.Errorf("cross group %s, missing %s", a, b)
	}
	code, body := open(v, "old-01", "OPS-1001")
	link, _ := body["url"].(string)
	if code != 201 || !strings.HasPrefix(link, "https://bastion.example/connect?asset=old-01&ref=") {
		t.Fatalf("%d %v", code, body)
	}
	if strings.Contains(link, "session-") || strings.Contains(link, v.csrf) {
		t.Error("credential in url")
	}
	if code, _ := open(v, "old-01", "bad ticket\n"); code != 400 {
		t.Errorf("ticket format: %d", code)
	}
	if code, _ := open(other, "old-01", "OPS-1002"); code != 404 {
		t.Errorf("cross group open: %d", code)
	}
	e.zbx.hosts[0].tags = nil
	if code, _ := open(v, "old-01", "OPS-1003"); code != 403 || available(v, "old-01") != "200 false" {
		t.Errorf("unverified device: %d", code)
	}
	e.zbx.hosts[0].tags = []obj{{"tag": "verified", "value": "yes"}}
	e.writePolicy(grant(e.now.Add(-time.Second)))
	if code, _ := open(v, "old-01", "OPS-1004"); code != 403 {
		t.Errorf("expired grant: %d", code)
	}
	e.writePolicy(grant(e.now.Add(time.Hour)))
	e.breakAudit()
	if code, body := open(v, "old-01", "OPS-1005"); code != 503 || body["url"] != nil {
		t.Errorf("audit failure must refuse: %d %v", code, body)
	}
}

func TestOpsAuditTrail(t *testing.T) {
	e := setup(t)
	e.writePolicy(`{"portalUrl":"https://bastion.example/{nodeId}/{auditId}","grants":[{"user":"admin","groups":["VPS"],"expiresAt":"2100-01-01T00:00:00Z"}]}`)
	a := e.login("admin", "Right-Pass-1")
	a.do("POST", "/api/v1/ops/nodes/old-01/sessions", obj{"ticket": "OPS-1"})
	a.do("POST", "/api/v1/ops/nodes/vps-01/sessions", obj{"ticket": "OPS-2"})
	log := e.audits()
	for _, want := range []string{"ops.open:admin:old-01:denied:no_grant", "ops.open:admin:vps-01:denied:device_not_verified"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in\n%s", want, log)
		}
	}
}

// 其他服务执行写操作前的核验，与本服务自己的写操作同样严格。
func TestConfirmPrincipal(t *testing.T) {
	e, a := setupAssist(t)
	const path = "/internal/v1/principal"
	if code, body := a.do("POST", path, obj{}); code != 200 || body["username"] != "admin" || body["role"] != "admin" || body["keyId"] != nil {
		t.Fatalf("%d %v", code, body)
	}
	for name, edit := range map[string]func(*http.Request){
		"缺少令牌": func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
		"跨站":   func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"普通表单": func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
	} {
		if code, _ := a.do("POST", path, obj{}, edit); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _ := (&client{env: e}).do("POST", path, obj{}); code != 401 {
		t.Errorf("未登录: %d", code)
	}
	key := newKey(t, a, []string{"24"}, "read")
	asKey := func(r *http.Request) { r.Header.Del("Cookie"); r.Header.Set("Authorization", "Bearer "+key) }
	code, body := a.do("POST", path, obj{}, asKey)
	if code != 200 || body["role"] != "viewer" || body["keyId"] == nil || fmt.Sprint(body["scopes"]) != "[read]" {
		t.Errorf("%d %v", code, body)
	}
	// 监控中心不可用时，读取可沿用上次结果，写入一律拒绝。
	e.zbx.down = true
	for name, edit := range map[string]func(*http.Request){"人员": func(*http.Request) {}, "密钥": asKey} {
		if code, _ := a.do("GET", path, nil, edit); code != 200 {
			t.Errorf("%s读取: %d", name, code)
		}
		if code, _ := a.do("POST", path, obj{}, edit); code != 503 {
			t.Errorf("%s写入: %d", name, code)
		}
	}
}

func TestManualIPEdit(t *testing.T) {
	e := setup(t)
	a := e.login("admin", "Right-Pass-1")
	path := "/api/v1/admin/devices/old-01/group"
	// 手动填写，支持多个 IPv4/IPv6。
	if code, body := a.do("POST", path, obj{"ip": "203.0.113.9, 2001:db8::1"}); code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	up := e.zbx.params["host.update"]
	inv, _ := up["inventory"].(map[string]any)
	if fmt.Sprint(up["inventory_mode"]) != "0" || inv["host_networks"] != "203.0.113.9, 2001:db8::1" {
		t.Errorf("%v", up)
	}
	// 清除。
	if code, _ := a.do("POST", path, obj{"ip": ""}); code != 200 {
		t.Error(code)
	}
	if inv, _ := e.zbx.params["host.update"]["inventory"].(map[string]any); inv["host_networks"] != "" {
		t.Errorf("清除失败: %v", inv)
	}
	for _, bad := range []string{"not-an-ip", "203.0.113.9 reboot", "203.0.113.0/24"} {
		if code, _ := a.do("POST", path, obj{"ip": bad}); code != 400 {
			t.Errorf("%q: %d", bad, code)
		}
	}
	// 不带 ip 字段时不改动地址。
	e.zbx.params["host.update"] = nil
	if code, _ := a.do("POST", path, obj{"name": "改名"}); code != 200 {
		t.Error(code)
	}
	if _, ok := e.zbx.params["host.update"]["inventory"]; ok {
		t.Error("未填地址却改了 inventory")
	}
}
