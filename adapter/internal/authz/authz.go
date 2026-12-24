// Package authz 定义登录主体及其设备组权限范围。
package authz

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/KingStoning/tjvf/adapter/internal/node"
)

// Role 是面板角色。
type Role string

const (
	Viewer Role = "viewer"
	Admin  Role = "admin"
)

// Principal 是一次请求的调用者，由身份服务逐请求向 Zabbix 核验后给出。
type Principal struct {
	UserID   string       `json:"userId"`
	Username string       `json:"username"`
	Role     Role         `json:"role"`
	Groups   []node.Group `json:"groups"`
	// Nodes 是调用者此刻在 Zabbix 中可见且启用的设备。设备分组来自共用快照，最多滞后一个缓存周期，
	// 以本字段为准才能让设备改组与撤销立即生效。
	Nodes map[string]bool `json:"nodes"`
	// Unverified 表示身份服务暂时联系不上 Zabbix，权限沿用故障前最近一次核验的结果。
	Unverified bool `json:"unverified"`
	// KeyID 与 Scopes 只在使用 AI 接入密钥时非空。密钥没有管理员角色，能做什么只看 Scopes。
	KeyID  string   `json:"keyId,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
}

// Visible 返回设备中调用者有权查看的分组；为空表示无权查看该设备。
func (p *Principal) Visible(h *node.Host) []node.Group {
	if !p.Nodes[h.ID] {
		return nil
	}
	var out []node.Group
	for _, g := range h.Groups {
		if slices.ContainsFunc(p.Groups, func(x node.Group) bool { return x.ID == g.ID }) {
			out = append(out, g)
		}
	}
	return out
}

// ScopeKey 是权限范围指纹，用作派生缓存键的一部分。
func (p *Principal) ScopeKey() string {
	ids := make([]string, len(p.Groups))
	for i, g := range p.Groups {
		ids[i] = g.ID
	}
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return hex.EncodeToString(sum[:8])
}
