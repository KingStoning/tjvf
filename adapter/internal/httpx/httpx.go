// Package httpx 提供各服务共用的 HTTP 辅助函数与中间件。
package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os/signal"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"
)

const maxBody = 16 << 10

// JSON 写出响应。所有接口默认禁止缓存。
func JSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		slog.Error("编码响应失败", "error", err)
		http.Error(w, `{"error":{"code":"internal","message":"服务内部错误"}}`, http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// Error 写出统一错误结构。message 面向用户，不得包含内部细节。
func Error(w http.ResponseWriter, status int, code, message string) {
	JSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// TooMany 返回 429 并给出重试时间。
func TooMany(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(wait/time.Second))))
	Error(w, http.StatusTooManyRequests, "rate_limited", "查询过于频繁，请稍后再试")
}

// Decode 读取 JSON 请求体，拒绝未知字段、超长内容与多余数据。
func Decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

type recorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *recorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Wrap 加上请求编号、访问日志和崩溃保护。
// 日志只记录路由模板与状态，不记录查询串、Cookie、用户名或设备标识。
func Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := requestID()
		w.Header().Set("X-Request-Id", id)
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if p := recover(); p != nil {
				slog.Error("请求处理崩溃", "requestId", id, "panic", p, "stack", string(debug.Stack()))
				Error(rec, http.StatusInternalServerError, "internal", "服务内部错误")
			}
			if r.Pattern == "GET /healthz" && rec.status == http.StatusOK {
				return
			}
			slog.Info("request", "requestId", id, "route", r.Pattern, "method", r.Method,
				"status", rec.status, "bytes", rec.bytes, "durationMs", time.Since(start).Milliseconds())
		}()
		next.ServeHTTP(rec, r)
	})
}

func requestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Serve 运行服务直到收到终止信号，再等待在途请求结束。
func Serve(addr string, handler http.Handler, background ...func(context.Context)) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	for _, f := range background {
		go f(ctx)
	}
	srv := &http.Server{
		Addr: addr, Handler: Wrap(handler),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 40 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("服务已启动", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

// Healthcheck 供容器健康检查使用：镜像内没有 shell 和 curl。
func Healthcheck(url string) error {
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return nil
}
