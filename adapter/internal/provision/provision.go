// Package provision 初始化 Zabbix：更换默认凭据、建立分组与最小权限角色、导入模板。
// 全部步骤可重复执行，已存在的对象会被校正为期望状态。
package provision

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/onboard"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

const (
	superUser       = "Admin"
	defaultPassword = "zabbix"

	roleService = "面板 适配服务只读"
	roleViewer  = "面板 访客"
	roleAdmin   = "面板 管理员"

	groupService = "面板 服务账号"
	groupAdmins  = "面板 管理员"
	groupAlerts  = "面板 告警接收"

	serviceUser = "svc-litemon-adapter"
	tokenName   = "litemon-adapter"

	permRead, permWrite = 2, 3
	frontendDisabled    = 3 // 仅可经 API 登录，不能打开 Zabbix 管理页
)

// 各角色允许调用的方法。服务账号只有四个只读方法。
var (
	viewerMethods = []string{"user.get", "user.logout", "hostgroup.get", "host.get"}
	adminMethods  = []string{
		"user.get", "user.logout", "hostgroup.get", "host.get", "host.update", "trigger.get", "trigger.update",
		"maintenance.get", "maintenance.create", "maintenance.update",
	}
)

// Config 是初始化参数。
type Config struct {
	SuperPassword string
	PanelAdmin    string
	PanelPassword string
	DisplayGroups []string
	TemplateDir   string
	TokenOut      string
	Gateways      map[string]string // 技术名称 -> 展示名
	EnrollPSK     string            // Agent 首次注册使用的预共享密钥，可为空
}

// Runner 执行初始化与接入操作。
type Runner struct {
	api   *zabbix.Client
	token string
}

// NewRunner 创建执行器。
func NewRunner(url string, timeout time.Duration) *Runner {
	return &Runner{api: zabbix.New(url, timeout)}
}

func (r *Runner) call(ctx context.Context, method string, params, out any) error {
	return r.api.Do(ctx, r.token, method, params, out)
}

// Login 等待 API 就绪并以超级管理员登录。仍在使用默认密码时立即更换。
func (r *Runner) Login(ctx context.Context, password string) error {
	login := func(pw string) error {
		return r.api.Do(ctx, "", "user.login", map[string]string{"username": superUser, "password": pw}, &r.token)
	}
	for {
		err := login(password)
		var apiErr *zabbix.APIError
		switch {
		case err == nil:
			return nil
		case errors.As(err, &apiErr):
			if err := login(defaultPassword); err != nil {
				return errors.New("超级管理员登录失败：密钥文件中的密码与 Zabbix 不一致")
			}
			var me []struct {
				ID string `json:"userid"`
			}
			if err := r.call(ctx, "user.get", map[string]any{"filter": map[string]string{"username": superUser}, "output": []string{"userid"}}, &me); err != nil {
				return err
			}
			if err := r.call(ctx, "user.update", map[string]any{"userid": me[0].ID, "passwd": password, "current_passwd": defaultPassword}, nil); err != nil {
				return fmt.Errorf("更换默认密码失败: %w", err)
			}
			slog.Info("已更换超级管理员默认密码")
			return login(password) // 修改密码会使原会话失效
		}
		slog.Info("等待 Zabbix API 就绪")
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待 Zabbix API 超时: %w", err)
		case <-time.After(3 * time.Second):
		}
	}
}

// Logout 结束会话。
func (r *Runner) Logout(ctx context.Context) {
	_ = r.call(ctx, "user.logout", []string{}, nil)
}

// lookup 按名称查找对象，返回 ID 或空串。
func (r *Runner) lookup(ctx context.Context, method, idField, nameField, name string) (string, error) {
	var rows []map[string]any
	err := r.call(ctx, method, map[string]any{"output": []string{idField}, "filter": map[string]any{nameField: []string{name}}}, &rows)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	id, _ := rows[0][idField].(string)
	return id, nil
}

// ensure 创建或更新对象并返回 ID。
func (r *Runner) ensure(ctx context.Context, object, idField, nameField, name string, params map[string]any) (string, error) {
	id, err := r.lookup(ctx, object+".get", idField, nameField, name)
	if err != nil {
		return "", err
	}
	body := map[string]any{nameField: name}
	for k, v := range params {
		body[k] = v
	}
	if id != "" {
		body[idField] = id
		return id, r.call(ctx, object+".update", body, nil)
	}
	var out map[string][]string
	if err := r.call(ctx, object+".create", body, &out); err != nil {
		return "", err
	}
	return out[idField+"s"][0], nil
}

// Init 执行全部初始化步骤。
func (r *Runner) Init(ctx context.Context, c Config) error {
	if err := r.Login(ctx, c.SuperPassword); err != nil {
		return err
	}
	defer r.Logout(context.WithoutCancel(ctx))

	groups := map[string]string{}
	for _, name := range append(slices.Clone(c.DisplayGroups), onboard.GroupPending, onboard.GroupGateway, onboard.GroupCenter) {
		id, err := r.lookup(ctx, "hostgroup.get", "groupid", "name", name)
		if err != nil {
			return err
		}
		if id == "" {
			if id, err = r.ensure(ctx, "hostgroup", "groupid", "name", name, nil); err != nil {
				return err
			}
		}
		groups[name] = id
	}
	discovered, err := r.lookup(ctx, "hostgroup.get", "groupid", "name", onboard.GroupDiscovered)
	if err != nil {
		return err
	}

	if err := r.importTemplates(ctx, c.TemplateDir); err != nil {
		return err
	}
	if err := r.accounts(ctx, c, groups, discovered); err != nil {
		return err
	}
	if err := r.registration(ctx, c, groups[onboard.GroupPending]); err != nil {
		return err
	}
	if err := r.infrastructure(ctx, c, groups); err != nil {
		return err
	}
	// 最新值窗口默认 24 小时，放宽到 7 天，使失联数日的设备仍有准确的最后上报时间。
	if err := r.call(ctx, "settings.update", map[string]string{"history_period": "1w"}, nil); err != nil {
		return err
	}
	slog.Info("初始化完成")
	return nil
}

func (r *Runner) importTemplates(ctx context.Context, dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("模板目录为空: %s", dir)
	}
	upsert := map[string]bool{"createMissing": true, "updateExisting": true}
	full := map[string]bool{"createMissing": true, "updateExisting": true, "deleteMissing": true}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		err = r.call(ctx, "configuration.import", map[string]any{"format": "yaml", "source": string(raw), "rules": map[string]any{
			"template_groups": upsert, "templates": upsert, "items": full, "triggers": full, "valueMaps": full,
		}}, nil)
		if err != nil {
			return fmt.Errorf("导入 %s: %w", filepath.Base(f), err)
		}
	}
	slog.Info("模板已导入", "count", len(files))
	return nil
}

func (r *Runner) role(ctx context.Context, name string, kind int, methods []string) (string, error) {
	return r.ensure(ctx, "role", "roleid", "name", name, map[string]any{"type": kind, "rules": map[string]any{
		"ui.default_access": 0, "modules.default_access": 0, "actions.default_access": 0,
		"services.read.mode": 0, "services.write.mode": 0,
		"api.access": 1, "api.mode": 1, "api": methods,
	}})
}

type right struct {
	ID         string `json:"id"`
	Permission int    `json:"permission"`
}

func (r *Runner) userGroup(ctx context.Context, name string, frontend int, rights []right) (string, error) {
	return r.ensure(ctx, "usergroup", "usrgrpid", "name", name, map[string]any{"gui_access": frontend, "users_status": 0, "hostgroup_rights": rights})
}

func (r *Runner) accounts(ctx context.Context, c Config, groups map[string]string, discovered string) error {
	service, err := r.role(ctx, roleService, 1, zabbix.ReadOnlyMethods)
	if err != nil {
		return err
	}
	if _, err = r.role(ctx, roleViewer, 1, viewerMethods); err != nil {
		return err
	}
	admin, err := r.role(ctx, roleAdmin, 2, adminMethods)
	if err != nil {
		return err
	}

	var read, write []right
	for _, name := range c.DisplayGroups {
		read = append(read, right{groups[name], permRead})
		write = append(write, right{groups[name], permWrite})
		// 每个展示分组对应一个访客组，把用户加入多个组即可组合权限。
		if _, err := r.userGroup(ctx, "面板 访客 "+name, frontendDisabled, []right{{groups[name], permRead}}); err != nil {
			return err
		}
	}
	infra := []right{{groups[onboard.GroupGateway], permRead}, {groups[onboard.GroupCenter], permRead}}
	serviceGroup, err := r.userGroup(ctx, groupService, frontendDisabled, append(read, infra...))
	if err != nil {
		return err
	}
	write = append(write, right{groups[onboard.GroupPending], permWrite}, right{groups[onboard.GroupGateway], permRead})
	if discovered != "" {
		write = append(write, right{discovered, permWrite})
	}
	adminGroup, err := r.userGroup(ctx, groupAdmins, frontendDisabled, write)
	if err != nil {
		return err
	}

	serviceID, err := r.user(ctx, serviceUser, rand.Text()+"aA1!", service, serviceGroup, false)
	if err != nil {
		return err
	}
	if _, err := r.user(ctx, c.PanelAdmin, c.PanelPassword, admin, adminGroup, true); err != nil {
		return err
	}
	return r.serviceToken(ctx, serviceID, c.TokenOut)
}

// user 创建账号。已存在时校正角色与分组；syncPassword 为真时以密钥文件为准更新密码。
func (r *Runner) user(ctx context.Context, name, password, roleID, groupID string, syncPassword bool) (string, error) {
	params := map[string]any{"roleid": roleID, "usrgrps": []map[string]string{{"usrgrpid": groupID}}}
	id, err := r.lookup(ctx, "user.get", "userid", "username", name)
	if err != nil {
		return "", err
	}
	if id == "" {
		params["username"], params["passwd"] = name, password
		var out struct {
			IDs []string `json:"userids"`
		}
		if err := r.call(ctx, "user.create", params, &out); err != nil {
			return "", fmt.Errorf("创建账号 %s: %w", name, err)
		}
		return out.IDs[0], nil
	}
	params["userid"] = id
	if syncPassword {
		// 只在密码确实不同时更新，避免每次初始化都让管理员掉线。
		var session string
		if err := r.api.Do(ctx, "", "user.login", map[string]string{"username": name, "password": password}, &session); err != nil {
			params["passwd"] = password
		} else {
			_ = r.api.Do(ctx, session, "user.logout", []string{}, nil)
		}
	}
	return id, r.call(ctx, "user.update", params, nil)
}

// serviceToken 确保令牌文件可用。令牌明文只在生成时出现一次，直接写入受控文件。
func (r *Runner) serviceToken(ctx context.Context, userID, path string) error {
	if raw, err := os.ReadFile(path); err == nil {
		if r.api.Do(ctx, strings.TrimSpace(string(raw)), "host.get", map[string]any{"limit": 1, "output": []string{"hostid"}}, nil) == nil {
			return nil
		}
	}
	id, err := r.ensure(ctx, "token", "tokenid", "name", tokenName, map[string]any{"userid": userID, "status": 0, "expires_at": 0})
	if err != nil {
		return err
	}
	var out []struct {
		Token string `json:"token"`
	}
	if err := r.call(ctx, "token.generate", []string{id}, &out); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out[0].Token+"\n"), 0o440); err != nil {
		return err
	}
	slog.Info("已签发适配服务只读令牌")
	return os.Rename(tmp, path)
}

// registration 让首次出现的设备以停用状态进入待审核分组。
func (r *Runner) registration(ctx context.Context, c Config, pending string) error {
	const (
		eventAutoRegistration = 2
		conditionMetadata     = 24
		opAddHost             = 2
		opAddToGroup          = 4
		opLinkTemplate        = 6
		opDisableHost         = 9
	)
	for _, a := range []struct{ name, metadata, template string }{
		{"待审核 旧机采集器", "litemon-collector", "LiteMon Legacy Collector"},
		{"待审核 Linux Agent", "litemon-agent", "LiteMon Linux Agent"},
	} {
		template, err := r.lookup(ctx, "template.get", "templateid", "host", a.template)
		if err != nil {
			return err
		}
		if template == "" {
			return fmt.Errorf("缺少模板 %s", a.template)
		}
		params := map[string]any{
			"status": 0,
			"filter": map[string]any{"evaltype": 0, "conditions": []map[string]any{{"conditiontype": conditionMetadata, "operator": 2, "value": a.metadata}}},
			"operations": []map[string]any{
				{"operationtype": opAddHost},
				{"operationtype": opAddToGroup, "opgroup": []map[string]string{{"groupid": pending}}},
				{"operationtype": opLinkTemplate, "optemplate": []map[string]string{{"templateid": template}}},
				{"operationtype": opDisableHost},
			},
		}
		id, err := r.lookup(ctx, "action.get", "actionid", "name", a.name)
		if err != nil {
			return err
		}
		if id == "" {
			params["eventsource"] = eventAutoRegistration
		}
		if _, err := r.ensure(ctx, "action", "actionid", "name", a.name, params); err != nil {
			return err
		}
	}
	if c.EnrollPSK == "" {
		return nil
	}
	return r.call(ctx, "autoregistration.update", map[string]any{"tls_accept": 3, "tls_psk_identity": "litemon-enroll", "tls_psk": c.EnrollPSK}, nil)
}

func (r *Runner) infrastructure(ctx context.Context, c Config, groups map[string]string) error {
	// 官方镜像自带的示例主机只会产生无意义告警。
	if id, err := r.lookup(ctx, "host.get", "hostid", "host", "Zabbix server"); err != nil {
		return err
	} else if id != "" {
		if err := r.call(ctx, "host.update", map[string]any{"hostid": id, "status": 1}, nil); err != nil {
			return err
		}
	}
	if err := r.host(ctx, "litemon-center", "中心端", groups[onboard.GroupCenter], "LiteMon Center"); err != nil {
		return err
	}
	for id, name := range c.Gateways {
		if err := r.host(ctx, id, name, groups[onboard.GroupGateway], "LiteMon Gateway"); err != nil {
			return err
		}
	}
	// Zabbix 只向对设备组有读权限的用户发送通知。
	rights := []right{{groups[onboard.GroupGateway], permRead}, {groups[onboard.GroupCenter], permRead}}
	for _, name := range c.DisplayGroups {
		rights = append(rights, right{groups[name], permRead})
	}
	alerts, err := r.userGroup(ctx, groupAlerts, frontendDisabled, rights)
	if err != nil {
		return err
	}
	// 通知动作默认停用：媒介由管理员按环境配置后再启用。维护期内暂停通知。
	id, err := r.lookup(ctx, "action.get", "actionid", "name", "面板 告警通知")
	if err != nil || id != "" {
		return err
	}
	return r.call(ctx, "action.create", map[string]any{
		"name": "面板 告警通知", "eventsource": 0, "status": 1, "esc_period": "1h", "pause_suppressed": 1, "notify_if_canceled": 1,
		"filter":              map[string]any{"evaltype": 0, "conditions": []map[string]any{{"conditiontype": 25, "operator": 0, "value": "event"}}},
		"operations":          []map[string]any{{"operationtype": 0, "opmessage": map[string]any{"default_msg": 1, "mediatypeid": 0}, "opmessage_grp": []map[string]string{{"usrgrpid": alerts}}}},
		"recovery_operations": []map[string]any{{"operationtype": 11, "opmessage": map[string]any{"default_msg": 1}}},
	}, nil)
}

func (r *Runner) host(ctx context.Context, id, name, group, template string) error {
	if !onboard.IDPattern.MatchString(id) {
		return fmt.Errorf("设备 ID 无效: %q", id)
	}
	existing, err := r.lookup(ctx, "host.get", "hostid", "host", id)
	if err != nil || existing != "" {
		return err
	}
	tid, err := r.lookup(ctx, "template.get", "templateid", "host", template)
	if err != nil {
		return err
	}
	return r.call(ctx, "host.create", map[string]any{"host": id, "name": name,
		"groups": []map[string]string{{"groupid": group}}, "templates": []map[string]string{{"templateid": tid}}}, nil)
}

// ParseGateways 解析 "gw-01=网关 A,gw-02=网关 B"。
func ParseGateways(list []string) (map[string]string, error) {
	out := map[string]string{}
	for _, entry := range list {
		id, name, ok := strings.Cut(entry, "=")
		if !ok {
			name = id
		}
		if !onboard.IDPattern.MatchString(id) || name == "" {
			return nil, fmt.Errorf("网关定义无效: %q", entry)
		}
		out[id] = name
	}
	return out, nil
}

// Device 是一次接入的参数。
type Device struct {
	ID, Name, Group, Kind, Gateway, GatewayAddr string
	Interval                                    int
	Mount, Interface, Address                   string
	Verified                                    bool
}

// Credentials 是接入后交付给设备的内容，只输出一次。
type Credentials struct {
	Registry json.RawMessage `json:"registry,omitempty"`
	Config   string          `json:"config,omitempty"`
}

var kinds = map[string]string{
	"collector": "LiteMon Legacy Collector",
	"agent":     "LiteMon Linux Agent",
	"snmpv3":    "LiteMon SNMPv3",
	"ping":      "LiteMon Reachability",
}

// AddDevice 按授权清单登记一台设备并生成其独立密钥。重复 ID 直接拒绝，不覆盖。
func (r *Runner) AddDevice(ctx context.Context, d Device) (*Credentials, error) {
	template, ok := kinds[d.Kind]
	if !ok {
		return nil, fmt.Errorf("type 应为 collector、agent、snmpv3 或 ping")
	}
	if !onboard.IDPattern.MatchString(d.ID) {
		return nil, fmt.Errorf("设备 ID 只能使用字母、数字、点、下划线和连字符")
	}
	if d.Interval < 10 || d.Interval > 3600 {
		return nil, fmt.Errorf("采样周期应为 10 到 3600 秒")
	}
	// 网关心跳 45 秒判定中断。设备的 3 个周期须更长，否则网关故障时会先逐台误报失联。
	if d.Gateway != "" && d.Interval < 20 {
		return nil, fmt.Errorf("经网关采集时采样周期不能小于 20 秒")
	}
	if id, err := r.lookup(ctx, "host.get", "hostid", "host", d.ID); err != nil {
		return nil, err
	} else if id != "" {
		return nil, fmt.Errorf("设备 ID 已存在，拒绝覆盖: %s", d.ID)
	}
	group, err := r.lookup(ctx, "hostgroup.get", "groupid", "name", d.Group)
	if err != nil {
		return nil, err
	}
	tid, err := r.lookup(ctx, "template.get", "templateid", "host", template)
	if err != nil {
		return nil, err
	}
	if group == "" || tid == "" {
		return nil, fmt.Errorf("分组或模板不存在，请先执行 init")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%x", secret)

	macros := []map[string]string{}
	macro := func(name, value string) {
		if value != "" {
			macros = append(macros, map[string]string{"macro": name, "value": value})
		}
	}
	tags := []map[string]string{}
	if d.Interval != 60 {
		t := time.Duration(d.Interval) * time.Second
		macro("{$LOST.AFTER}", fmt.Sprintf("%ds", int(3*t/time.Second)))
		macro("{$RECOVER.WINDOW}", fmt.Sprintf("%ds", int(5*t/2/time.Second)))
		if d.Kind != "collector" {
			macro("{$INTERVAL}", fmt.Sprintf("%ds", d.Interval))
		}
		if d.Kind == "agent" {
			macro("{$CPU.WINDOW}", fmt.Sprintf("%ds", int(3*t/2/time.Second)))
		}
		if d.Kind == "snmpv3" {
			macro("{$CPU.WINDOW}", fmt.Sprintf("%ds", int(5*t/2/time.Second)))
		}
		tags = append(tags, map[string]string{"tag": "interval", "value": fmt.Sprint(d.Interval)})
	}
	if d.Verified {
		tags = append(tags, map[string]string{"tag": "verified", "value": "yes"})
	}
	if d.Gateway != "" {
		tags = append(tags, map[string]string{"tag": "gateway", "value": d.Gateway})
	}
	host := map[string]any{"host": d.ID, "name": d.Name, "groups": []map[string]string{{"groupid": group}},
		"templates": []map[string]string{{"templateid": tid}}}
	creds := &Credentials{}
	switch d.Kind {
	case "collector":
		macro("{$GATEWAY.ADDR}", d.GatewayAddr)
		creds.Registry, _ = json.Marshal(map[string]any{"id": d.ID, "key": key, "enabled": true})
		creds.Config = fmt.Sprintf("device_id=%s\nkey=%s\ngateway=<网关内网地址>:8460\ninterval=%d\ndisk_mount=%s\ninterface=%s\n", d.ID, key, d.Interval, d.Mount, d.Interface)
	case "agent":
		macro("{$DISK.MOUNT}", d.Mount)
		macro("{$NET.IF}", d.Interface)
		host["tls_connect"], host["tls_accept"], host["tls_psk_identity"], host["tls_psk"] = 2, 2, "litemon-"+d.ID, key
		creds.Config = fmt.Sprintf("Hostname=%s\nTLSConnect=psk\nTLSAccept=psk\nTLSPSKIdentity=litemon-%s\nTLSPSKFile=/etc/zabbix/litemon.psk\n# 写入 /etc/zabbix/litemon.psk：\n# %s\n", d.ID, d.ID, key)
	case "snmpv3", "ping":
		if d.Address == "" {
			return nil, fmt.Errorf("%s 类型需要 --address", d.Kind)
		}
		iface := map[string]any{"type": 1, "main": 1, "useip": 1, "ip": d.Address, "dns": "", "port": "10050"}
		if d.Kind == "snmpv3" {
			iface["type"], iface["port"] = 2, "161"
			iface["details"] = map[string]any{"version": 3, "bulk": 0, "securitylevel": 2, "securityname": "{$SNMP.USER}",
				"authprotocol": 1, "authpassphrase": "{$SNMP.AUTH}", "privprotocol": 1, "privpassphrase": "{$SNMP.PRIV}", "contextname": ""}
			creds.Config = "请在 Zabbix 管理页为该主机填写密文宏 {$SNMP.USER}、{$SNMP.AUTH}、{$SNMP.PRIV}\n"
		}
		host["interfaces"] = []map[string]any{iface}
	}
	host["macros"], host["tags"] = macros, tags
	var out struct {
		IDs []string `json:"hostids"`
	}
	if err := r.call(ctx, "host.create", host, &out); err != nil {
		return nil, err
	}
	if d.Gateway != "" {
		if err := onboard.LinkGateway(ctx, r.api, r.token, out.IDs[0], d.Gateway); err != nil {
			// 不留下缺少抑制依赖的半成品。
			_ = r.call(context.WithoutCancel(ctx), "host.delete", out.IDs, nil)
			return nil, err
		}
	}
	return creds, nil
}

// AddViewer 创建只读访客，权限由所选展示分组组合而成。
func (r *Runner) AddViewer(ctx context.Context, name, password string, displayGroups []string) error {
	role, err := r.lookup(ctx, "role.get", "roleid", "name", roleViewer)
	if err != nil {
		return err
	}
	var groups []map[string]string
	for _, g := range displayGroups {
		id, err := r.lookup(ctx, "usergroup.get", "usrgrpid", "name", "面板 访客 "+g)
		if err != nil {
			return err
		}
		if id == "" {
			return fmt.Errorf("展示分组不存在: %s", g)
		}
		groups = append(groups, map[string]string{"usrgrpid": id})
	}
	if role == "" || len(groups) == 0 {
		return errors.New("请至少选择一个展示分组，并先执行 init")
	}
	return r.call(ctx, "user.create", map[string]any{"username": name, "passwd": password, "roleid": role, "usrgrps": groups}, nil)
}
