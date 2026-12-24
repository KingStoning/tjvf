// gateway 是旧机采集器的授权网关，部署在与设备隔离的同一内网段。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/KingStoning/tjvf/collector/gateway/ingest"
	"github.com/KingStoning/tjvf/collector/gateway/limit"
	"github.com/KingStoning/tjvf/collector/gateway/registry"
	"github.com/KingStoning/tjvf/collector/gateway/trapper"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if err := run(); err != nil {
		slog.Error("网关退出", "error", err)
		os.Exit(1)
	}
}

// 每次上报使用一条短连接。单个来源的限额须容纳同一出口地址后面的多台设备。
const maxConns, maxConnsPerSource = 512, 64

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func listenAddr() string { return env("GATEWAY_LISTEN", ":8460") }

func healthcheck() int {
	_, port, err := net.SplitHostPort(listenAddr())
	if err != nil {
		return 1
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func run() error {
	id, upstream := os.Getenv("GATEWAY_ID"), os.Getenv("ZABBIX_ADDR")
	if id == "" || upstream == "" {
		return errors.New("缺少环境变量 GATEWAY_ID 或 ZABBIX_ADDR")
	}
	reg, err := registry.Open(env("REGISTRY_FILE", "/run/secrets/device_registry"), env("ENROLLED_REGISTRY_FILE", "/run/enrolled/registry.json"))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	g := ingest.New(id, reg, trapper.New(upstream, 10*time.Second))
	go reg.Watch(ctx, 10*time.Second)
	go g.Run(ctx, 15*time.Second)

	srv := &http.Server{
		Addr: listenAddr(), Handler: g.Handler(), MaxHeaderBytes: 4 << 10,
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second,
		ErrorLog: slog.NewLogLogger(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}), slog.LevelDebug),
	}
	listener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("监听失败: %w", err)
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(limit.New(listener, maxConns, maxConnsPerSource)) }()
	slog.Info("网关已启动", "addr", srv.Addr, "gateway", id, "devices", reg.Len())
	select {
	case err := <-failed:
		return fmt.Errorf("监听失败: %w", err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
