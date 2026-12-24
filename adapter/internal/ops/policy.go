// Package ops 判定能否从面板跳转到独立运维系统。
//
// 面板不持有 SSH 密钥、不转发终端流，也不在跳转地址中放令牌。
// 独立运维系统仍须自行完成身份验证、MFA、设备级授权和限时审批。
package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Grant 是一条限时授权。
type Grant struct {
	User      string    `json:"user"`
	Nodes     []string  `json:"nodes"`
	Groups    []string  `json:"groups"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Policy 由受控配置文件提供，每次判定都重新读取，撤销授权立即生效。
type Policy struct {
	PortalURL string  `json:"portalUrl"`
	Grants    []Grant `json:"grants"`
}

// Denial 是拒绝原因代码。
type Denial string

const (
	Allowed       Denial = ""
	NotConfigured Denial = "not_configured"
	ReadOnly      Denial = "read_only_user"
	NotVerified   Denial = "device_not_verified"
	NoGrant       Denial = "no_grant"
	Expired       Denial = "grant_expired"
)

// Target 是待访问的设备。
type Target struct {
	NodeID   string
	Groups   []string
	Verified bool
}

// Load 读取策略。文件不存在表示没有独立运维系统，入口保持禁用。
func Load(path string) (*Policy, error) {
	if path == "" {
		return &Policy{}, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Policy{}, nil
	}
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var p Policy
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("运维入口策略格式错误: %w", err)
	}
	if p.PortalURL != "" {
		if _, err := p.URL("probe", "probe"); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

// Check 判定用户能否打开设备的运维入口。只读用户一律拒绝，即使出现在授权名单中。
func (p *Policy) Check(user string, readOnly bool, t Target, now time.Time) Denial {
	if p.PortalURL == "" {
		return NotConfigured
	}
	if readOnly {
		return ReadOnly
	}
	result := NoGrant
	for _, g := range p.Grants {
		if g.User != user || !(slices.Contains(g.Nodes, t.NodeID) || slices.ContainsFunc(g.Groups, func(x string) bool { return slices.Contains(t.Groups, x) })) {
			continue
		}
		if now.Before(g.ExpiresAt) {
			result = Allowed
			break
		}
		result = Expired
	}
	if result == Allowed && !t.Verified {
		return NotVerified
	}
	return result
}

// URL 生成跳转地址，只允许代入设备 ID 与审计编号。
func (p *Policy) URL(nodeID, auditID string) (string, error) {
	raw := strings.NewReplacer("{nodeId}", url.QueryEscape(nodeID), "{auditId}", url.QueryEscape(auditID)).Replace(p.PortalURL)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(raw, "{}") {
		return "", errors.New("portalUrl 应为 https 地址，且只能使用 {nodeId} 与 {auditId}")
	}
	return u.String(), nil
}
