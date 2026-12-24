// Package updater 是更新服务接口的客户端。接口说明见 docs/update-service.md。
//
// 只提交已批准版本的编号与诊断项目的编号，不传送安装包、下载地址、脚本或命令。
package updater

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrNotFound 表示更新服务没有这台设备或这项任务。
	ErrNotFound = errors.New("更新服务中没有这项内容")
	// ErrCredential 表示凭据无效。
	ErrCredential = errors.New("更新服务拒绝了访问凭据")
	// ErrUnavailable 表示没有得到明确的答复。提交任务时遇到它，须先对账再决定是否重试。
	ErrUnavailable = errors.New("更新服务暂时不可用")
)

// Rejected 表示更新服务明确拒绝了请求，操作没有执行。
type Rejected struct{ Code, Message string }

func (e *Rejected) Error() string { return e.Message }

const maxReply = 4 << 20

// 采集程序的名称。传统 Agent 与 Agent 2 是两个组件，不互相替换。
const (
	Collector = "litemon-collector"
	Agent     = "zabbix-agent"
	Agent2    = "zabbix-agent2"
)

// Info 说明更新服务的能力。
type Info struct {
	Name          string       `json:"name"`
	CancelQueued  bool         `json:"cancelQueued"`
	CancelRunning bool         `json:"cancelRunning"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
}

// Diagnostic 是更新服务登记的一项只读诊断。
type Diagnostic struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Profile 描述设备的软硬件组合。空值表示未知。
type Profile struct {
	CPU      string `json:"cpu"`
	Bits     int    `json:"bits"`
	Endian   string `json:"endian"`
	FloatABI string `json:"floatAbi"`
	Kernel   string `json:"kernel"`
	BusyBox  string `json:"busybox"`
	Firmware string `json:"firmware"`
	OS       string `json:"os"`
}

// Device 是一台受管设备。NodeID 是面板中的设备编号，在首次受管接入时登记，是唯一的对应依据。
type Device struct {
	NodeID    string  `json:"nodeId"`
	Component string  `json:"component"`
	Version   *string `json:"version"`
	Online    bool    `json:"online"`
	FreeBytes *int64  `json:"freeBytes"`
	Power     string  `json:"power"` // ok、low、unknown
	Rollback  *bool   `json:"rollback"`
	Profile   Profile `json:"profile"`
}

// Release 是更新服务中可以安装的版本。
type Release struct {
	ID            string `json:"id"`
	Component     string `json:"component"`
	Version       string `json:"version"`
	SHA256        string `json:"sha256"`
	Signature     string `json:"signature"` // valid、invalid、unknown，由更新服务核验
	RequiredBytes int64  `json:"requiredBytes"`
}

// 任务状态。
const (
	Queued     = "queued"
	Running    = "running"
	Succeeded  = "succeeded"
	Failed     = "failed"
	RolledBack = "rolled_back"
	Canceled   = "canceled"
	Expired    = "expired"
)

// Request 是一次提交。Key 是幂等键：同一 Key 重复提交只执行一次。
type Request struct {
	Key       string     `json:"key"`
	Kind      string     `json:"kind"` // upgrade 或 diagnostic
	NodeID    string     `json:"nodeId"`
	ReleaseID string     `json:"releaseId,omitempty"`
	Operation string     `json:"operation,omitempty"`
	NotAfter  *time.Time `json:"notAfter"` // 过期后更新服务不得再开始执行
}

// Job 是任务的当前情况。
type Job struct {
	Key          string     `json:"key"`
	State        string     `json:"state"`
	StartedAt    *time.Time `json:"startedAt"`
	FinishedAt   *time.Time `json:"finishedAt"`
	Version      *string    `json:"version"` // 更新服务确认的实际版本
	ErrorCode    string     `json:"errorCode"`
	ErrorMessage string     `json:"errorMessage"`
	Stdout       *string    `json:"stdout"`
	Stderr       *string    `json:"stderr"`
	ExitCode     *int       `json:"exitCode"`
}

// Client 可并发使用。
type Client struct {
	base, token string
	http        *http.Client
}

// New 创建客户端。ca 非空时在系统证书之外另外信任它。
func New(base, token string, ca []byte, timeout time.Duration) (*Client, error) {
	if token = strings.TrimSpace(token); token == "" {
		return nil, errors.New("更新服务的访问令牌为空")
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if len(ca) > 0 && !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("CA 证书无效")
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: timeout,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		if json.Unmarshal(raw, out) != nil {
			return fmt.Errorf("%w: 应答格式不符", ErrUnavailable)
		}
		return nil
	case code == http.StatusNotFound:
		return ErrNotFound
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrCredential
	case code == http.StatusConflict || code == http.StatusUnprocessableEntity || code == http.StatusBadRequest:
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Code == "" {
			e.Code = "rejected"
		}
		return &Rejected{e.Code, e.Message}
	default:
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, code)
	}
}

// Info 读取更新服务的能力，也用来检查连接与凭据。
func (c *Client) Info(ctx context.Context) (*Info, error) {
	var out Info
	return &out, c.do(ctx, http.MethodGet, "/v1/info", nil, &out)
}

// Devices 列出全部受管设备。
func (c *Client) Devices(ctx context.Context) (map[string]*Device, error) {
	out := map[string]*Device{}
	for cursor, page := "", 0; page < 100; page++ {
		var rows struct {
			Items []*Device `json:"items"`
			Next  *string   `json:"next"`
		}
		if err := c.do(ctx, http.MethodGet, "/v1/devices?cursor="+url.QueryEscape(cursor), nil, &rows); err != nil {
			return nil, err
		}
		for _, d := range rows.Items {
			if out[d.NodeID] != nil {
				return nil, fmt.Errorf("%w: 设备编号 %q 重复", ErrUnavailable, d.NodeID)
			}
			out[d.NodeID] = d
		}
		if rows.Next == nil || *rows.Next == "" {
			break
		}
		cursor = *rows.Next
	}
	return out, nil
}

// Device 读取一台设备。返回的编号与请求不一致时视为异常，不使用其内容。
func (c *Client) Device(ctx context.Context, nodeID string) (*Device, error) {
	var out Device
	if err := c.do(ctx, http.MethodGet, "/v1/devices/"+url.PathEscape(nodeID), nil, &out); err != nil {
		return nil, err
	}
	if out.NodeID != nodeID {
		return nil, fmt.Errorf("%w: 返回了其他设备", ErrUnavailable)
	}
	return &out, nil
}

// Releases 列出可安装的版本。
func (c *Client) Releases(ctx context.Context) (map[string]*Release, error) {
	var rows struct {
		Items []*Release `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/releases", nil, &rows); err != nil {
		return nil, err
	}
	out := map[string]*Release{}
	for _, r := range rows.Items {
		out[r.ID] = r
	}
	return out, nil
}

// Submit 提交任务。返回 ErrUnavailable 时结果不明，须用 Job 对账。
func (c *Client) Submit(ctx context.Context, r Request) (*Job, error) {
	var out Job
	return &out, c.do(ctx, http.MethodPost, "/v1/jobs", r, &out)
}

// Job 按幂等键查询任务。
func (c *Client) Job(ctx context.Context, key string) (*Job, error) {
	var out Job
	return &out, c.do(ctx, http.MethodGet, "/v1/jobs/"+url.PathEscape(key), nil, &out)
}

// Cancel 请求取消任务。更新服务不能取消时返回 Rejected。
func (c *Client) Cancel(ctx context.Context, key string) (*Job, error) {
	var out Job
	return &out, c.do(ctx, http.MethodPost, "/v1/jobs/"+url.PathEscape(key)+"/cancel", struct{}{}, &out)
}
