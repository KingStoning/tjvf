// identity 是身份服务：登录、逐请求权限核验、管理操作和运维入口。
package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/assist"
	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/config"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/identity"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/session"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "healthcheck":
		err = httpx.Healthcheck("http://127.0.0.1:8081/healthz")
	case len(os.Args) > 1 && os.Args[1] == "audit-verify":
		err = verify()
	default:
		err = run()
	}
	if err != nil {
		slog.Error("执行失败", "error", err)
		os.Exit(1)
	}
}

func openAudit(c *config.Loader) (*audit.Log, string, error) {
	dir, master := c.String("AUDIT_DIR", ""), c.Secret("SESSION_KEY")
	if err := c.Err(); err != nil {
		return nil, "", err
	}
	key, err := session.DeriveKey(master, "audit")
	if err != nil {
		return nil, "", err
	}
	log, err := audit.Open(dir, key)
	return log, master, err
}

func verify() error {
	var c config.Loader
	log, _, err := openAudit(&c)
	if err != nil {
		return err
	}
	defer log.Close()
	n, err := log.Verify()
	if err != nil {
		return err
	}
	fmt.Printf("审计日志完整，共 %d 条记录\n", n)
	return nil
}

func run() error {
	var c config.Loader
	var (
		listen    = c.String("IDENTITY_LISTEN", ":8081")
		zabbixURL = c.String("ZABBIX_API_URL", "")
		groups    = c.List("DISPLAY_GROUPS", "旧固件,新固件,VPS")
		timeout   = c.Duration("UPSTREAM_TIMEOUT", 8*time.Second)
		ttl       = c.Duration("SESSION_TTL", 12*time.Hour)
		staleFor  = c.Duration("AUTH_STALE_MAX", 10*time.Minute)
		siteName  = c.String("SITE_NAME", "设备监控")
		siteDesc  = c.String("SITE_DESCRIPTION", "轻量设备监控平台")
		policy    = c.Optional("OPS_POLICY_FILE")
		opsAudit  = c.Optional("OPERATIONS_AUDIT_DIR")
	)
	log, master, err := openAudit(&c)
	if err != nil {
		return err
	}
	defer log.Close()
	sealer, err := session.NewSealer(master, ttl)
	if err != nil {
		return err
	}
	srv := &identity.Server{
		Zabbix: zabbix.New(zabbixURL, timeout, identity.Methods...), Sealer: sealer, Audit: log,
		Site: identity.Site{Name: siteName, Description: siteDesc}, DisplayGroups: groups,
		OpsPolicyPath: policy, OperationsAudit: opsAudit, StaleFor: staleFor, VerifyTimeout: timeout / 2, Now: time.Now,
		LoginIP: ratelimit.New(20, 20), LoginUser: ratelimit.New(6, 6),
	}
	if srv.Assist, err = openAssist(timeout); err != nil {
		return err
	}
	return httpx.Serve(listen, srv.Handler())
}

// openAssist 读取 AI 接入与一键安装的配置。没有接入助手令牌时整个功能不启用。
func openAssist(timeout time.Duration) (*identity.Assist, error) {
	var c config.Loader
	tokenFile := c.Optional("ZABBIX_ASSIST_TOKEN_FILE")
	if tokenFile == "" {
		return nil, nil
	}
	dir, adapterURL := c.String("ASSIST_DIR", ""), c.String("ADAPTER_URL", "")
	operationsURL := c.Optional("OPERATIONS_URL")
	if err := c.Err(); err != nil {
		return nil, err
	}
	store, err := assist.Open(filepath.Join(dir, "assist.json"), time.Now)
	if err != nil {
		return nil, err
	}
	a := &identity.Assist{
		Store: store, Token: func() (string, error) { return config.ReadSecret(tokenFile) },
		PublicURL: strings.TrimRight(c.Optional("PUBLIC_URL"), "/"), AgentServer: c.Optional("AGENT_SERVER"),
		GatewayID: c.Optional("LOCAL_GATEWAY_ID"), GatewayAddr: c.Optional("LOCAL_GATEWAY_ADDR"),
		GatewayPublic: strings.EqualFold(c.Optional("LOCAL_GATEWAY_PUBLIC"), "yes"),
		OperationsURL: operationsURL,
		AdapterURL:    adapterURL, HTTP: &http.Client{Timeout: 3 * timeout},
		KeyLimit: ratelimit.New(240, 60), EnrollLimit: ratelimit.New(30, 100),
	}
	if a.PublicURL != "" {
		if u, err := url.Parse(a.PublicURL); err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" {
			return nil, errors.New("PUBLIC_URL 应为 https 地址，不带路径")
		}
	}
	if a.AgentServer != "" && !serverPattern.MatchString(a.AgentServer) {
		return nil, errors.New("AGENT_SERVER 应为 域名或地址:端口")
	}
	// 登记表始终打开：停用一键安装后，撤销设备时仍要从中删除密钥。
	if path := c.Optional("ENROLLED_REGISTRY_FILE"); path != "" && a.GatewayID != "" {
		if a.Registry, err = assist.OpenRegistry(path); err != nil {
			return nil, fmt.Errorf("网关登记表不可写: %w", err)
		}
	}
	return a, nil
}

var serverPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}:[0-9]{1,5}$`)
