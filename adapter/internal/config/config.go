// Package config 从环境变量和密钥文件读取配置。
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Loader 累积读取错误，便于一次性报告全部配置问题。
type Loader struct{ errs []error }

// String 读取字符串，def 为空且未设置时报错。
func (l *Loader) String(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	if def == "" {
		l.errs = append(l.errs, fmt.Errorf("缺少环境变量 %s", name))
	}
	return def
}

// Optional 读取可为空的字符串。
func (l *Loader) Optional(name string) string { return strings.TrimSpace(os.Getenv(name)) }

// Int 读取限定范围内的整数。
func (l *Loader) Int(name string, def, lo, hi int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < lo || v > hi {
		l.errs = append(l.errs, fmt.Errorf("%s 应为 %d 到 %d 的整数", name, lo, hi))
		return def
	}
	return v
}

// Duration 读取时长。
func (l *Loader) Duration(name string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := time.ParseDuration(raw)
	if err != nil || v < 0 {
		l.errs = append(l.errs, fmt.Errorf("%s 不是有效时长", name))
		return def
	}
	return v
}

// List 读取逗号分隔的列表。
func (l *Loader) List(name, def string) []string {
	raw := os.Getenv(name)
	if strings.TrimSpace(raw) == "" {
		raw = def
	}
	var out []string
	for v := range strings.SplitSeq(raw, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Secret 读取 <name>_FILE 指向的密钥文件。密钥不接受直接写在环境变量里。
func (l *Loader) Secret(name string) string {
	path := l.String(name+"_FILE", "")
	if path == "" {
		return ""
	}
	v, err := ReadSecret(path)
	if err != nil {
		l.errs = append(l.errs, err)
	}
	return v
}

// Err 返回累积的全部错误。
func (l *Loader) Err() error { return errors.Join(l.errs...) }

// ReadSecret 读取密钥文件并去掉首尾空白，错误信息不含内容。
func ReadSecret(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取密钥文件失败: %w", err)
	}
	v := strings.TrimSpace(string(raw))
	if v == "" {
		return "", fmt.Errorf("密钥文件为空: %s", path)
	}
	return v, nil
}
