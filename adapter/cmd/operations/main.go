// operations 管理设备能力、终端入口与升级任务。停止本服务不影响监控与登录。
package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/audit"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/config"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/operations"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/session"
	"github.com/KingStoning/tjvf/adapter/internal/source"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "healthcheck":
		err = httpx.Healthcheck("http://127.0.0.1:8082/healthz")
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

func openAudit(c *config.Loader) (*audit.Log, error) {
	state, key := c.String("STATE_DIR", ""), c.Secret("AUDIT_KEY")
	if err := c.Err(); err != nil {
		return nil, err
	}
	dir := filepath.Join(state, "audit")
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	derived, err := session.DeriveKey(key, "operations-audit")
	if err != nil {
		return nil, err
	}
	return audit.Open(dir, derived)
}

func verify() error {
	var c config.Loader
	log, err := openAudit(&c)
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
		listen    = c.String("OPERATIONS_LISTEN", ":8082")
		zabbixURL = c.String("ZABBIX_API_URL", "")
		tokenFile = c.String("ZABBIX_TOKEN_FILE", "")
		identity  = c.String("IDENTITY_URL", "")
		groups    = c.List("DISPLAY_GROUPS", "旧固件,新固件,VPS")
		timeout   = c.Duration("UPSTREAM_TIMEOUT", 8*time.Second)
		state     = c.String("STATE_DIR", "")
		configDir = c.String("CONFIG_DIR", "")
		secrets   = c.String("CREDENTIALS_DIR", "")
	)
	log, err := openAudit(&c)
	if err != nil {
		return err
	}
	defer log.Close()
	store, err := operations.OpenStore(state, time.Now)
	if err != nil {
		return err
	}
	token := func() (string, error) { return config.ReadSecret(tokenFile) }
	src := source.New(zabbix.New(zabbixURL, timeout, zabbix.ReadOnlyMethods...), token, groups, 10*time.Second)
	srv := &operations.Server{
		Auth: authz.NewClient(identity, timeout), Monitor: src, Store: store, Audit: log,
		Limit: ratelimit.New(300, 60), ConfigDir: configDir, CredentialsDir: secrets, Now: time.Now,
	}
	return httpx.Serve(listen, srv.Handler(), src.Run, srv.Run)
}
