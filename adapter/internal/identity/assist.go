package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/node"
	"github.com/KingStoning/tjvf/adapter/internal/onboard"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/session"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// Assist 是 AI 接入与一键安装的配置。
type Assist struct {
	Store *assist.Store
	// Token 返回接入助手账号的 Zabbix 令牌。
	Token func() (string, error)
	// Registry 是本机采集网关的登记表。
	Registry *assist.Registry

	PublicURL   string // 用户访问面板的地址，留空时取请求的域名
	AgentServer string // Agent 上报地址，如 monitor.example.com:10051
	GatewayID   string
	GatewayAddr string // 旧设备访问本机采集网关的地址，留空时不能一键安装旧机采集器
	// GatewayPublic 表示管理员确认旧设备可以经公网上报。内容有签名，但不加密。
	GatewayPublic bool
	AdapterURL    string
	OperationsURL string // 运维服务，留空时诊断与升级工具不可用
	HTTP          *http.Client
	KeyLimit      *ratelimit.Limiter
	EnrollLimit   *ratelimit.Limiter
}

const (
	maxKeyDays        = 365
	maxInstallMinutes = 24 * 60
	maxInstallUses    = 100
)

var (
	mountPattern     = regexp.MustCompile(`^(/[A-Za-z0-9._/-]{0,127})?$`)
	interfacePattern = regexp.MustCompile(`^[A-Za-z0-9._:@-]{0,15}$`)
	gatewayPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,126}:[0-9]{1,5}$`)
	hostnameJunk     = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	// Architectures 是旧机采集器提供的架构。
	Architectures = []string{"armv5te-soft", "armv7a-hard", "aarch64", "x86_64", "sh4", "sh4eb"}
)

// collectorIssue 说明不能一键安装旧机采集器的原因，可以安装时返回空。
func (a *Assist) collectorIssue() string {
	host, _, _ := strings.Cut(a.GatewayAddr, ":")
	switch {
	case a.GatewayAddr == "" || a.Registry == nil:
		return "尚未配置 LOCAL_GATEWAY_ADDR，无法一键安装旧机采集器"
	case !gatewayPattern.MatchString(a.GatewayAddr) || !strings.Contains(host, "."):
		return "LOCAL_GATEWAY_ADDR 应为 IP:端口 或 域名:端口，不带 http://"
	case !a.GatewayPublic && !a.gatewayPrivate():
		return "LOCAL_GATEWAY_ADDR 是域名或公网地址。旧设备上报的内容有签名但不加密，确认可以经公网传输后设置 LOCAL_GATEWAY_PUBLIC=yes"
	}
	return ""
}

// gatewayPrivate 判断网关是否为内网 IP。域名可能指向公网，一律视为公网。范围与采集器一致。
func (a *Assist) gatewayPrivate() bool {
	ap, err := netip.ParseAddrPort(a.GatewayAddr)
	return err == nil && (ap.Addr().IsPrivate() || ap.Addr().IsLoopback() || ap.Addr().IsLinkLocalUnicast())
}

func (s *Server) assistRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/assist", s.read(s.admin(s.assistOverview)))
	if s.Assist == nil {
		return
	}
	mux.HandleFunc("POST /api/v1/admin/assist/keys", s.write(s.admin(s.createKey)))
	mux.HandleFunc("POST /api/v1/admin/assist/keys/{id}/revoke", s.write(s.admin(s.revokeKey)))
	mux.HandleFunc("POST /api/v1/admin/assist/installs", s.write(s.admin(s.createInstall)))
	mux.HandleFunc("POST /api/v1/admin/assist/installs/{id}/revoke", s.write(s.admin(s.revokeInstall)))
	mux.HandleFunc("POST /api/v1/enroll", s.enroll)
	mux.HandleFunc("/mcp", s.mcp)
}

// authenticateKey 核验 AI 接入密钥，并逐请求取得其分组内的设备。
func (s *Server) authenticateKey(w http.ResponseWriter, r *http.Request) (caller, bool) {
	reject := func() (caller, bool) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="litemon"`)
		httpx.Error(w, http.StatusUnauthorized, "unauthenticated", "接入密钥无效、已到期或已撤销")
		return caller{}, false
	}
	plain, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if s.Assist == nil || !ok {
		return reject()
	}
	key, err := s.Assist.Store.Authenticate(plain)
	if err != nil {
		return reject()
	}
	c, err := s.keyCaller(r.Context(), key)
	if err != nil {
		s.fail(w, err)
		return caller{}, false
	}
	return c, true
}

func (s *Server) keyCaller(ctx context.Context, key *assist.Key) (caller, error) {
	token, err := s.Assist.Token()
	if err != nil {
		slog.Error("接入助手令牌无法读取", "error", err)
		return caller{}, zabbix.ErrUnavailable
	}
	fingerprint := sha256.Sum256([]byte("key:" + key.ID))
	c := caller{sess: session.Session{ZabbixSession: token}, key: key}
	if s.VerifyTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.VerifyTimeout)
		defer cancel()
	}
	var groups []groupRef
	var hosts []hostRef
	err = s.Zabbix.Batch(ctx, token,
		zabbix.Call{Method: "hostgroup.get", Out: &groups, Params: map[string]any{
			"output": []string{"groupid", "name"}, "groupids": key.Groups, "filter": map[string]any{"name": s.DisplayGroups}}},
		zabbix.Call{Method: "host.get", Out: &hosts, Params: map[string]any{
			"output": []string{"host"}, "groupids": key.Groups, "filter": map[string]any{"status": 0}}},
	)
	if errors.Is(err, zabbix.ErrUnavailable) {
		if c.principal = s.recall(fingerprint); c.principal != nil {
			return c, nil
		}
	}
	if err != nil {
		return caller{}, err
	}
	p := authz.Principal{UserID: "key-" + key.ID, Username: keyActor(key), Role: authz.Viewer, Groups: []node.Group{}, Nodes: make(map[string]bool, len(hosts)),
		KeyID: key.ID, Scopes: key.Scopes}
	s.fillAccess(&p, groups, hosts)
	s.remember(fingerprint, p)
	c.principal = &p
	return c, nil
}

// keyActor 是审计中的操作者名称，与人员账号可明确区分。
func keyActor(key *assist.Key) string { return "AI:" + key.Name }

func (s *Server) publicURL(r *http.Request) string {
	if s.Assist.PublicURL != "" {
		return s.Assist.PublicURL
	}
	// 入口代理原样转发浏览器使用的域名与端口。
	u := url.URL{Scheme: "https", Host: r.Host}
	return u.String()
}

func (s *Server) assistOverview(w http.ResponseWriter, r *http.Request, c caller) {
	if s.Assist == nil {
		httpx.JSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	keys, installs := s.Assist.Store.List()
	issue := s.Assist.collectorIssue()
	collector := issue == ""
	if s.Assist.GatewayAddr == "" {
		issue = "" // 没有打算接入旧固件，不需要提示
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"enabled": true, "keys": keys, "installs": installs, "groups": c.principal.Groups,
		"agent": s.Assist.AgentServer != "", "collector": collector, "collectorIssue": issue, "architectures": Architectures,
		"mcpUrl": s.publicURL(r) + "/mcp",
	})
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request, c caller) {
	var in struct {
		Name     string   `json:"name"`
		Scopes   []string `json:"scopes"`
		GroupIDs []string `json:"groupIds"`
		Days     int      `json:"days"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	key := assist.Key{Name: clean(in.Name, 128), Scopes: []string{}, Groups: []string{}, CreatedBy: c.principal.Username}
	for _, scope := range assist.Scopes {
		if slices.Contains(in.Scopes, scope) {
			key.Scopes = append(key.Scopes, scope)
		}
	}
	for _, g := range c.principal.Groups {
		if slices.Contains(in.GroupIDs, g.ID) {
			key.Groups = append(key.Groups, g.ID)
		}
	}
	if key.Name == "" || utf8.RuneCountInString(key.Name) > 32 || len(key.Scopes) == 0 || len(key.Groups) == 0 || in.Days < 1 || in.Days > maxKeyDays {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请填写名称，选择权限与分组，有效期为 1 到 365 天")
		return
	}
	var plain string
	detail := fmt.Sprintf("%s %s %d 天", key.Name, strings.Join(key.Scopes, "+"), in.Days)
	_, err := s.perform(audit.Record{Event: "assist.key.create", Actor: c.principal.Username, Detail: detail}, func() (err error) {
		_, plain, err = s.Assist.Store.AddKey(key, time.Duration(in.Days)*24*time.Hour)
		return err
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"key": plain, "mcpUrl": s.publicURL(r) + "/mcp"})
}

func (s *Server) revokeKey(w http.ResponseWriter, r *http.Request, c caller) {
	id := r.PathValue("id")
	s.audited(w, audit.Record{Event: "assist.key.revoke", Actor: c.principal.Username, Target: clean(id, 64)}, func() error {
		return missing(s.Assist.Store.RevokeKey(id))
	})
}

func (s *Server) revokeInstall(w http.ResponseWriter, r *http.Request, c caller) {
	id := r.PathValue("id")
	s.audited(w, audit.Record{Event: "assist.install.revoke", Actor: c.principal.Username, Target: clean(id, 64)}, func() error {
		return missing(s.Assist.Store.RevokeInstall(id, ""))
	})
}

func missing(err error) error {
	if errors.Is(err, assist.ErrInvalid) {
		return userError{http.StatusNotFound, "内容不存在或已撤销"}
	}
	return err
}

type installRequest struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	GroupID   string `json:"groupId"`
	Uses      int    `json:"uses"`
	Minutes   int    `json:"minutes"`
	Mount     string `json:"mount"`
	Interface string `json:"interface"`
	Arch      string `json:"arch"`
}

type installResult struct {
	ID        string    `json:"id"`
	Command   string    `json:"command"`
	ExpiresAt time.Time `json:"expiresAt"`
	Uses      int       `json:"uses"`
}

func (s *Server) createInstall(w http.ResponseWriter, r *http.Request, c caller) {
	var in installRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	out, err := s.newInstall(r, c, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, out)
}

// newInstall 生成一条安装命令。安装码只放在环境变量中，不进入地址，避免被访问日志记录。
func (s *Server) newInstall(r *http.Request, c caller, in installRequest) (*installResult, error) {
	bad := func(message string) error { return userError{http.StatusBadRequest, message} }
	if in.Uses == 0 {
		in.Uses = 1
	}
	if in.Minutes == 0 {
		in.Minutes = 60
	}
	i := slices.IndexFunc(c.principal.Groups, func(g node.Group) bool { return g.ID == in.GroupID })
	name := clean(in.Name, 256)
	switch {
	case in.Kind != onboard.KindAgent && in.Kind != onboard.KindCollector:
		return nil, bad("安装类型应为 agent 或 collector")
	case in.Kind == onboard.KindAgent && s.Assist.AgentServer == "":
		return nil, bad("尚未配置 AGENT_SERVER，无法一键安装 Agent")
	case in.Kind == onboard.KindCollector && s.Assist.collectorIssue() != "":
		return nil, bad(s.Assist.collectorIssue())
	case in.Kind == onboard.KindCollector && !slices.Contains(Architectures, in.Arch):
		return nil, bad("旧机采集器需要指定架构：" + strings.Join(Architectures, "、"))
	case i < 0:
		return nil, bad("请选择有权限的设备分组")
	case utf8.RuneCountInString(name) > 48:
		return nil, bad("名称不能超过 48 个字符")
	case in.Uses < 1 || in.Uses > maxInstallUses:
		return nil, bad("可安装台数应为 1 到 100")
	case in.Minutes < 5 || in.Minutes > maxInstallMinutes:
		return nil, bad("有效时间应为 5 分钟到 24 小时")
	case !mountPattern.MatchString(in.Mount) || !interfacePattern.MatchString(in.Interface):
		return nil, bad("挂载点或网卡名称无效")
	}
	// 多台共用一条命令时，名称必须能区分每一台。
	if in.Uses > 1 && name != "" && !strings.Contains(name, "{hostname}") && !strings.Contains(name, "{n}") {
		name += " {n}"
	}
	record := assist.Install{CreatedBy: c.principal.Username, Kind: in.Kind, Name: name, GroupID: in.GroupID, GroupName: c.principal.Groups[i].Name,
		Mount: in.Mount, Interface: in.Interface, MaxUses: in.Uses}
	if c.key != nil {
		record.KeyID = c.key.ID
	}
	var made *assist.Install
	var code string
	detail := fmt.Sprintf("%s %s %d 台 %d 分钟 %s", in.Kind, record.GroupName, in.Uses, in.Minutes, name)
	_, err := s.perform(audit.Record{Event: "assist.install.create", Actor: c.principal.Username, Detail: strings.TrimSpace(detail)}, func() (err error) {
		made, code, err = s.Assist.Store.AddInstall(record, time.Duration(in.Minutes)*time.Minute)
		return err
	})
	if err != nil {
		return nil, err
	}
	base := s.publicURL(r)
	command := fmt.Sprintf("curl -fsSL %s/install.sh | LITEMON_CODE=%s sh -s -- --server %s", base, code, base)
	if in.Kind == onboard.KindCollector {
		command += " --pack litemon-pack --arch " + in.Arch
	}
	return &installResult{ID: made.ID, Command: command, ExpiresAt: made.ExpiresAt, Uses: in.Uses}, nil
}

// enroll 用一次性安装码换取本机的独立凭据。名称与分组以生成安装码时的设定为准，请求方不能更改。
// 返回逐行的 key=value，目标机上不需要 JSON 工具。
func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.Assist.EnrollLimit.Allow(clientIP(r)); !ok {
		httpx.TooMany(w, wait)
		return
	}
	var in struct {
		Code      string `json:"code"`
		Hostname  string `json:"hostname"`
		Machine   string `json:"machine"`
		Interface string `json:"interface"`
	}
	if err := httpx.Decode(w, r, &in); err != nil || in.Machine == "" || len(in.Machine) > 256 {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	hostname := strings.Trim(hostnameJunk.ReplaceAllString(in.Hostname, "-"), "-._")
	hostname = strings.TrimRight(hostname[:min(len(hostname), 40)], "-._")

	var lines string
	use, err := s.Assist.Store.Redeem(in.Code, in.Machine, func(code assist.Install, n int, previous *assist.Use) (assist.Use, error) {
		token, err := s.Assist.Token()
		if err != nil {
			return assist.Use{}, zabbix.ErrUnavailable
		}
		if code.Interface == "" && code.Kind == onboard.KindAgent && interfacePattern.MatchString(in.Interface) {
			// Agent 需要确切的网卡名，未指定时采用安装脚本识别的默认路由网卡。
			code.Interface = in.Interface
		}
		use := assist.Use{NodeID: newNodeID(hostname), Name: installName(code.Name, hostname, n)}
		if previous != nil {
			use = *previous
		}
		ctx := context.WithoutCancel(r.Context())
		source := onboard.ObservedIP(clientIP(r))
		var key string
		_, err = s.perform(audit.Record{Event: "device.enroll", Actor: code.CreatedBy, Target: use.NodeID, Detail: code.ID + " " + use.Name}, func() (err error) {
			key, err = s.enrollDevice(ctx, token, code, &use, previous != nil, source)
			return err
		})
		if err == nil {
			lines = s.credentials(code, use, key)
		}
		return use, err
	})
	if errors.Is(err, assist.ErrInvalid) {
		httpx.Error(w, http.StatusGone, "rejected", "安装码无效、已过期或已用完，请重新生成")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	slog.Info("设备已登记", "target", use.NodeID)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(lines))
}

func newNodeID(hostname string) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	if hostname == "" {
		hostname = "node"
	}
	return strings.ToLower(hostname) + "-" + hex.EncodeToString(b)
}

func installName(pattern, hostname string, n int) string {
	if hostname == "" {
		hostname = "未命名设备"
	}
	if pattern == "" {
		return hostname
	}
	name := []rune(strings.NewReplacer("{hostname}", hostname, "{n}", fmt.Sprintf("%02d", n)).Replace(pattern))
	return string(name[:min(len(name), 58)])
}

// enrollDevice 登记设备并返回其密钥。同一台机器重试时只更换密钥，不重复登记。
func (s *Server) enrollDevice(ctx context.Context, token string, code assist.Install, use *assist.Use, again bool, source string) (string, error) {
	gateway := ""
	if code.Kind == onboard.KindCollector {
		gateway = s.Assist.GatewayID
	}
	if again {
		h, err := s.findHost(ctx, caller{sess: session.Session{ZabbixSession: token}, principal: &authz.Principal{}}, use.NodeID)
		if err != nil {
			return "", err
		}
		if h.status() != "active" {
			return "", userError{http.StatusConflict, "设备已被撤销，请重新生成安装命令"}
		}
		key := onboard.NewKey()
		if code.Kind == onboard.KindCollector {
			return key, s.Assist.Registry.Put(use.NodeID, key)
		}
		update := map[string]any{"hostid": h.HostID,
			"tls_connect": 2, "tls_accept": 2, "tls_psk_identity": onboard.PSKIdentity(use.NodeID), "tls_psk": key}
		if source != "" {
			update["inventory_mode"], update["inventory"] = 0, map[string]any{"oob_ip": source}
		}
		return key, s.Zabbix.Do(ctx, token, "host.update", update, nil)
	}
	agentIP := ""
	if code.Kind == onboard.KindAgent {
		agentIP = source // Agent 没有网关中转,接入时记录来源地址
	}
	device := onboard.Device{ID: use.NodeID, Name: use.Name, Group: code.GroupName, Kind: code.Kind, Gateway: gateway, Interval: 60,
		Mount: code.Mount, Interface: code.Interface, Address: agentIP, Source: "install"}
	creds, err := onboard.Create(ctx, s.Zabbix, token, device)
	if nameTaken(err) {
		// 名称冲突时加上编号后缀，安装不中断，事后可以改名。
		use.Name += " " + use.NodeID[strings.LastIndexByte(use.NodeID, '-')+1:]
		device.Name = use.Name
		creds, err = onboard.Create(ctx, s.Zabbix, token, device)
	}
	if err != nil {
		return "", err
	}
	if code.Kind == onboard.KindCollector {
		if err := s.Assist.Registry.Put(use.NodeID, creds.Key); err != nil {
			slog.Error("网关登记表写入失败", "error", err)
			_ = s.Zabbix.Do(ctx, token, "host.update", map[string]any{"hostid": creds.HostID, "status": 1}, nil)
			return "", assist.ErrStorage
		}
	}
	return creds.Key, nil
}

func (s *Server) credentials(code assist.Install, use assist.Use, key string) string {
	rows := [][2]string{{"kind", code.Kind}, {"node_id", use.NodeID}, {"name", use.Name}, {"group", code.GroupName}, {"key", key},
		{"mount", code.Mount}, {"interface", code.Interface}}
	if code.Kind == onboard.KindAgent {
		rows = append(rows, [2]string{"server", s.Assist.AgentServer}, [2]string{"psk_identity", onboard.PSKIdentity(use.NodeID)})
	} else {
		rows = append(rows, [2]string{"gateway", s.Assist.GatewayAddr})
		if !s.Assist.gatewayPrivate() {
			rows = append(rows, [2]string{"allow_public", "yes"})
		}
	}
	var out strings.Builder
	for _, row := range rows {
		// 名称等内容已去除控制字符，不会混入额外的行。
		fmt.Fprintf(&out, "%s=%s\n", row[0], row[1])
	}
	return out.String()
}
