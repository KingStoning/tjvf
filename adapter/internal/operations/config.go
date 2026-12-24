// Package operations 管理设备能力、终端入口与升级任务。
//
// 本服务不保存设备密码，不经手终端内容，也不向采集程序下发任何内容：终端由独立堡垒机提供，
// 安装由更新服务完成。这里只判断条件、登记授权与审批、对账结果。
package operations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/node"
)

const configName = "operations.json"

// 可以授予人员的操作。三者互相独立，面板管理员没有默认授权。
const (
	ActTerminal = "terminal" // 打开终端
	ActRequest  = "request"  // 申请版本变更
	ActApprove  = "approve"  // 审批版本变更
)

var (
	actions   = []string{ActTerminal, ActRequest, ActApprove}
	idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// Config 是 deploy/config/operations.json。每次使用都重新读取，修改后立即生效。
type Config struct {
	Terminal TerminalConfig `json:"terminal"`
	Updates  UpdateConfig   `json:"updates"`
	// Diagnostics 是批准由更新服务执行的只读诊断编号。取自监控数据的诊断始终可用。
	Diagnostics []string `json:"diagnostics"`
	Grants      []Grant  `json:"grants"`
}

// TerminalConfig 是堡垒机的接入参数。凭据放在单独的密钥文件中。
type TerminalConfig struct {
	Enabled bool   `json:"enabled"`
	Bastion string `json:"bastion"` // 浏览器打开的堡垒机地址
	API     string `json:"api"`     // 本服务访问堡垒机接口的地址，留空时同上
	CA      string `json:"ca"`      // 私有 CA 证书的文件名，与配置同目录
}

// UpdateConfig 是更新服务的接入参数。
type UpdateConfig struct {
	Enabled bool   `json:"enabled"`
	API     string `json:"api"`
	CA      string `json:"ca"`
	// SelfApproval 允许同一账号审批自己的申请，只适合一个人管理的场合。
	SelfApproval bool `json:"selfApproval"`
}

// Grant 是一条限时授权。
type Grant struct {
	ID        string    `json:"id"` // 授权依据，例如工单编号，写入审计
	User      string    `json:"user"`
	Actions   []string  `json:"actions"`
	Nodes     []string  `json:"nodes"`
	Groups    []string  `json:"groups"`
	ExpiresAt time.Time `json:"expiresAt"`
	// BastionUser 是堡垒机中的用户名，与面板用户名不同时填写。
	BastionUser string `json:"bastionUser"`
	// Root 表示已另行批准使用 root 等特权账号登录。默认拒绝。
	Root bool `json:"root"`
}

func (g *Grant) bastionUser() string {
	if g.BastionUser != "" {
		return g.BastionUser
	}
	return g.User
}

func (g *Grant) covers(h *node.Host) bool {
	return slices.Contains(g.Nodes, h.ID) || slices.ContainsFunc(h.Groups, func(x node.Group) bool { return slices.Contains(g.Groups, x.Name) })
}

// LoadConfig 读取配置。文件不存在表示全部功能关闭。
func LoadConfig(dir string) (*Config, error) {
	raw, err := os.ReadFile(filepath.Join(dir, configName))
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("无法读取 %s", configName)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s 格式错误：%v", configName, err)
	}
	return &c, c.validate()
}

func (c *Config) validate() error {
	bad := func(format string, a ...any) error { return fmt.Errorf(configName+"："+format, a...) }
	if t := c.Terminal; (t.Enabled || t.Bastion != "") && (!origin(t.Bastion) || t.API != "" && !origin(t.API)) {
		return bad("terminal.bastion 应为 https 地址，不带路径")
	}
	if u := c.Updates; (u.Enabled || u.API != "") && !origin(u.API) {
		return bad("updates.api 应为 https 地址，不带路径")
	}
	for _, name := range []string{c.Terminal.CA, c.Updates.CA} {
		if name != "" && name != filepath.Base(name) {
			return bad("ca 只写文件名，证书与本文件放在同一目录")
		}
	}
	for _, id := range c.Diagnostics {
		if !idPattern.MatchString(id) {
			return bad("diagnostics 应为诊断编号的列表")
		}
	}
	seen := map[string]bool{}
	for i, g := range c.Grants {
		switch {
		case !idPattern.MatchString(g.ID) || seen[g.ID]:
			return bad("第 %d 条授权的 id 为空、重复或含有特殊字符", i+1)
		case g.User == "" || len(g.Nodes)+len(g.Groups) == 0 || g.ExpiresAt.IsZero():
			return bad("授权 %s 须写明 user、nodes 或 groups、expiresAt", g.ID)
		case len(g.Actions) == 0 || slices.ContainsFunc(g.Actions, func(a string) bool { return !slices.Contains(actions, a) }):
			return bad("授权 %s 的 actions 只能是 terminal、request、approve", g.ID)
		}
		seen[g.ID] = true
	}
	return nil
}

// origin 判断是否为不带路径、参数与账号的 https 地址。
func origin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

// 授权判断的结果。
const (
	AccessAllowed = "allowed"
	AccessNone    = "no_grant"
	AccessExpired = "grant_expired"
)

// Grant 查找用户对设备的有效授权。
func (c *Config) Grant(action, user string, h *node.Host, now time.Time) (*Grant, string) {
	result := AccessNone
	for i := range c.Grants {
		g := &c.Grants[i]
		if g.User != user || !slices.Contains(g.Actions, action) || !g.covers(h) {
			continue
		}
		if now.Before(g.ExpiresAt) {
			return g, AccessAllowed
		}
		result = AccessExpired
	}
	return nil, result
}
