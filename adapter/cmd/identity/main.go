// identity 是身份服务：登录、逐请求权限核验、管理操作和运维入口。
package main

import (
	"fmt"
	"log/slog"
	"os"
	"time"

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
		OpsPolicyPath: policy, StaleFor: staleFor, VerifyTimeout: timeout / 2, Now: time.Now,
		LoginIP: ratelimit.New(20, 20), LoginUser: ratelimit.New(6, 6),
	}
	return httpx.Serve(listen, srv.Handler())
}
