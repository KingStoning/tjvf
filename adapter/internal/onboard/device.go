package onboard

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

// AssistMethods 是接入助手账号允许调用的方法，与其 Zabbix 角色白名单一致。
var AssistMethods = []string{"hostgroup.get", "host.get", "host.create", "host.update", "template.get", "trigger.get", "trigger.update"}

// 接入方式。
const (
	KindCollector = "collector"
	KindAgent     = "agent"
	KindSNMP      = "snmpv3"
	KindPing      = "ping"
)

var templates = map[string]string{
	KindCollector: "LiteMon Legacy Collector",
	KindAgent:     "LiteMon Linux Agent",
	KindSNMP:      "LiteMon SNMPv3",
	KindPing:      "LiteMon Reachability",
}

// minGatewayInterval 保证网关故障时先判定网关中断，不会逐台误报失联。
// 网关心跳超过 45 秒判定中断，Zabbix 每 30 秒检查一次，最迟在停止后 75 秒触发。
// 设备最早在停止后 2 个周期触发，因此 2 个周期须超过 75 秒。
const minGatewayInterval = 40

var (
	// ErrInvalid 表示参数无效，说明可直接展示。
	ErrInvalid = errors.New("参数无效")
	// ErrExists 表示设备编号已存在。
	ErrExists = errors.New("设备编号已存在，拒绝覆盖")
)

// Device 是一次接入的参数。
type Device struct {
	ID, Name, Group, Kind, Gateway, GatewayAddr string
	Interval                                    int
	Mount, Interface, Address                   string
	Verified                                    bool
	Source                                      string // 登记来源，写入标签
}

// Credentials 是接入后交付给设备的内容，只输出一次。
type Credentials struct {
	Registry json.RawMessage `json:"registry,omitempty"`
	Config   string          `json:"config,omitempty"`
	Key      string          `json:"-"`
	HostID   string          `json:"-"`
}

// NewKey 生成设备的独立密钥。
func NewKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}

// PSKIdentity 是 Agent 的预共享密钥标识。
func PSKIdentity(id string) string { return "litemon-" + id }

func lookup(ctx context.Context, api API, token, method, idField, nameField, name string) (string, error) {
	var rows []map[string]any
	err := api.Do(ctx, token, method, map[string]any{"output": []string{idField}, "filter": map[string]any{nameField: []string{name}}}, &rows)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	id, _ := rows[0][idField].(string)
	return id, nil
}

// Create 登记一台设备并生成其独立密钥。重复编号直接拒绝，不覆盖。
func Create(ctx context.Context, api API, token string, d Device) (*Credentials, error) {
	template, ok := templates[d.Kind]
	switch {
	case !ok:
		return nil, fmt.Errorf("%w：type 应为 collector、agent、snmpv3 或 ping", ErrInvalid)
	case !IDPattern.MatchString(d.ID):
		return nil, fmt.Errorf("%w：设备编号只能使用字母、数字、点、下划线和连字符", ErrInvalid)
	case d.Interval < 10 || d.Interval > 3600:
		return nil, fmt.Errorf("%w：采样周期应为 10 到 3600 秒", ErrInvalid)
	case d.Gateway != "" && d.Interval < minGatewayInterval:
		return nil, fmt.Errorf("%w：经网关采集时采样周期不能小于 %d 秒", ErrInvalid, minGatewayInterval)
	case (d.Kind == KindSNMP || d.Kind == KindPing) && d.Address == "":
		return nil, fmt.Errorf("%w：%s 类型需要设备地址", ErrInvalid, d.Kind)
	}
	if id, err := lookup(ctx, api, token, "host.get", "hostid", "host", d.ID); err != nil {
		return nil, err
	} else if id != "" {
		return nil, fmt.Errorf("%w：%s", ErrExists, d.ID)
	}
	group, err := lookup(ctx, api, token, "hostgroup.get", "groupid", "name", d.Group)
	if err != nil {
		return nil, err
	}
	tid, err := lookup(ctx, api, token, "template.get", "templateid", "host", template)
	if err != nil {
		return nil, err
	}
	if group == "" || tid == "" {
		return nil, fmt.Errorf("%w：分组或模板不存在，请先执行初始化", ErrInvalid)
	}
	if d.Gateway != "" {
		// 先确认网关存在，避免登记后才发现无法建立抑制依赖。
		if gw, err := eventTrigger(ctx, api, token, map[string]any{"host": d.Gateway}, "gateway_lost"); err != nil {
			return nil, err
		} else if gw == "" {
			return nil, ErrNoGateway
		}
	}
	key := NewKey()

	macros := []map[string]string{}
	macro := func(name, value string) {
		if value != "" {
			macros = append(macros, map[string]string{"macro": name, "value": value})
		}
	}
	tags := []map[string]string{}
	tag := func(name, value string) {
		if value != "" {
			tags = append(tags, map[string]string{"tag": name, "value": value})
		}
	}
	if d.Interval != 60 {
		t := time.Duration(d.Interval) * time.Second
		seconds := func(t time.Duration) string { return fmt.Sprintf("%ds", int(t/time.Second)) }
		macro("{$LOST.AFTER}", seconds(3*t))
		macro("{$RECOVER.WINDOW}", seconds(5*t/2))
		if d.Kind != KindCollector {
			macro("{$INTERVAL}", seconds(t))
		}
		switch d.Kind {
		case KindAgent:
			macro("{$CPU.WINDOW}", seconds(3*t/2))
		case KindSNMP:
			macro("{$CPU.WINDOW}", seconds(5*t/2))
		}
		tag("interval", fmt.Sprint(d.Interval))
	}
	if d.Verified {
		tag("verified", "yes")
	}
	tag("gateway", d.Gateway)
	tag("enrolled", d.Source)
	host := map[string]any{"host": d.ID, "name": d.Name, "groups": []map[string]string{{"groupid": group}},
		"templates": []map[string]string{{"templateid": tid}}}
	creds := &Credentials{Key: key}
	switch d.Kind {
	case KindCollector:
		macro("{$GATEWAY.ADDR}", d.GatewayAddr)
		creds.Registry, _ = json.Marshal(map[string]any{"id": d.ID, "key": key, "enabled": true})
		creds.Config = fmt.Sprintf("device_id=%s\nkey=%s\ngateway=<网关地址>:8460\n# 网关为域名或公网 IP 时再加上一行：allow_public=yes（内容有签名、不加密）\ninterval=%d\ndisk_mount=%s\ninterface=%s\n", d.ID, key, d.Interval, d.Mount, d.Interface)
	case KindAgent:
		macro("{$DISK.MOUNT}", d.Mount)
		macro("{$NET.IF}", d.Interface)
		host["tls_connect"], host["tls_accept"], host["tls_psk_identity"], host["tls_psk"] = 2, 2, PSKIdentity(d.ID), key
		creds.Config = fmt.Sprintf("Hostname=%s\nTLSConnect=psk\nTLSAccept=psk\nTLSPSKIdentity=%s\nTLSPSKFile=/etc/zabbix/litemon.psk\n# 写入 /etc/zabbix/litemon.psk：\n# %s\n", d.ID, PSKIdentity(d.ID), key)
	case KindSNMP, KindPing:
		iface := map[string]any{"type": 1, "main": 1, "useip": 1, "ip": d.Address, "dns": "", "port": "10050"}
		if d.Kind == KindSNMP {
			iface["type"], iface["port"] = 2, "161"
			iface["details"] = map[string]any{"version": 3, "bulk": 0, "securitylevel": 2, "securityname": "{$SNMP.USER}",
				"authprotocol": 1, "authpassphrase": "{$SNMP.AUTH}", "privprotocol": 1, "privpassphrase": "{$SNMP.PRIV}", "contextname": ""}
			creds.Config = "请在 Zabbix 管理页为该主机填写密文宏 {$SNMP.USER}、{$SNMP.AUTH}、{$SNMP.PRIV}\n"
		}
		host["interfaces"] = []map[string]any{iface}
	}
	host["macros"], host["tags"] = macros, tags
	if ip := ObservedIP(d.Address); ip != "" {
		// 自动记录的来源地址：SNMP/可达性的登记地址，或 Agent 接入时看到的来源地址。采集器的来源地址由网关实时上报。
		host["inventory_mode"], host["inventory"] = 0, map[string]any{"oob_ip": ip}
	}
	var out struct {
		IDs []string `json:"hostids"`
	}
	if err := api.Do(ctx, token, "host.create", host, &out); err != nil {
		return nil, err
	}
	if len(out.IDs) != 1 {
		return nil, zabbix.ErrUnavailable
	}
	creds.HostID = out.IDs[0]
	if d.Gateway != "" {
		if err := LinkGateway(ctx, api, token, creds.HostID, d.Gateway); err != nil {
			// 缺少抑制依赖的设备不能启用。
			_ = api.Do(context.WithoutCancel(ctx), token, "host.update", map[string]any{"hostid": creds.HostID, "status": 1}, nil)
			return nil, err
		}
	}
	return creds, nil
}

// ObservedIP 规范化自动记录的地址,不是合法 IP 时返回空。
func ObservedIP(v string) string {
	if ap, err := netip.ParseAddrPort(v); err == nil {
		v = ap.Addr().String()
	}
	a, err := netip.ParseAddr(v)
	if err != nil {
		return ""
	}
	return a.Unmap().String()
}
