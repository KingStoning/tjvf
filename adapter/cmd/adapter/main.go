// adapter 是只读数据适配服务：把 Zabbix 数据转换为面板接口，不持有任何写权限。
package main

import (
	"fmt"
	"log/slog"
	"os"
	"time"
	_ "time/tzdata" // 镜像中没有时区数据

	"github.com/KingStoning/tjvf/adapter/internal/api"
	"github.com/KingStoning/tjvf/adapter/internal/authz"
	"github.com/KingStoning/tjvf/adapter/internal/config"
	"github.com/KingStoning/tjvf/adapter/internal/geoip"
	"github.com/KingStoning/tjvf/adapter/internal/history"
	"github.com/KingStoning/tjvf/adapter/internal/httpx"
	"github.com/KingStoning/tjvf/adapter/internal/ratelimit"
	"github.com/KingStoning/tjvf/adapter/internal/source"
	"github.com/KingStoning/tjvf/adapter/internal/traffic"
	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := httpx.Healthcheck("http://127.0.0.1:8080/readyz"); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("服务退出", "error", err)
		os.Exit(1)
	}
}

func run() error {
	var c config.Loader
	var (
		listen    = c.String("ADAPTER_LISTEN", ":8080")
		zabbixURL = c.String("ZABBIX_API_URL", "")
		tokenFile = c.String("ZABBIX_TOKEN_FILE", "")
		identity  = c.String("IDENTITY_URL", "")
		groups    = c.List("DISPLAY_GROUPS", "旧固件,新固件,VPS")
		ttl       = c.Duration("CACHE_TTL", 10*time.Second)
		timeout   = c.Duration("UPSTREAM_TIMEOUT", 8*time.Second)
		perMinute = c.Int("HISTORY_RATE_PER_MIN", 120, 1, 6000)
		burst     = c.Int("HISTORY_BURST", 30, 1, 1000)
		general   = c.Int("GENERAL_RATE_PER_MIN", 600, 10, 60000)
		parallel  = c.Int("HISTORY_CONCURRENCY", 4, 1, 64)
		geoPath   = c.String("GEOIP_DB", "")
		zone      = c.String("TZ", "Asia/Shanghai") // 每日与每月流量从这个时区的零点开始
	)
	if err := c.Err(); err != nil {
		return err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return fmt.Errorf("TZ 无效: %w", err)
	}
	// 每次读取令牌文件，令牌轮换后无需重启。
	token := func() (string, error) { return config.ReadSecret(tokenFile) }
	live := zabbix.New(zabbixURL, timeout, zabbix.ReadOnlyMethods...)
	archive := zabbix.New(zabbixURL, 3*timeout, zabbix.ReadOnlyMethods...)
	src := source.New(live, token, groups, ttl)
	var geo *geoip.DB
	if geoPath != "" {
		loaded, err := geoip.Load(geoPath)
		if err != nil {
			slog.Warn("国家库加载失败，暂不显示国旗与地图", "path", geoPath, "error", err)
		} else {
			v4, v6 := loaded.Size()
			slog.Info("国家库已加载", "ipv4", v4, "ipv6", v6)
			geo = loaded
		}
	}
	usage := traffic.New(archive, token, loc)
	srv := &api.Server{
		Source:        src,
		History:       history.NewService(archive, token, parallel),
		Traffic:       usage,
		Auth:          authz.NewClient(identity, timeout),
		General:       ratelimit.New(general, max(60, general/10)),
		HistoryLimit:  ratelimit.New(perMinute, burst),
		DisplayGroups: groups,
		Now:           time.Now,
		Geo:           geo,
	}
	return httpx.Serve(listen, srv.Handler(), src.Run, usage.Run)
}
