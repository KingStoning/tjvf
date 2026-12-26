// Package zabbix 实现 Zabbix 7.0 JSON-RPC API 的最小客户端。
package zabbix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ReadOnlyMethods 是服务账号允许调用的全部方法，与 Zabbix 角色白名单一致。
var ReadOnlyMethods = []string{"host.get", "item.get", "history.get", "trend.get", "problem.get"}

const maxResponseBytes = 64 << 20

// ErrUnavailable 表示上游不可用：网络错误、超时、HTTP 异常或 Zabbix 内部错误。
var ErrUnavailable = errors.New("zabbix api unavailable")

// ErrMethodDenied 表示方法不在客户端白名单内，请求没有发出。
var ErrMethodDenied = errors.New("method not in client allowlist")

// APIError 是 Zabbix 返回的业务错误。
type APIError struct {
	Method  string
	Code    int
	Message string
	Data    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: %s %s", e.Method, e.Message, e.Data)
}

// IsSessionInvalid 判断错误是否表示会话或令牌失效，应要求重新登录。
func IsSessionInvalid(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return strings.Contains(apiErr.Data, "re-login") || apiErr.Data == "Not authorized."
}

// Client 可并发使用。
type Client struct {
	url   string
	http  *http.Client
	allow map[string]struct{}
}

// New 创建客户端。allow 非空时只允许列出的方法，作为 Zabbix 角色之外的第二道限制。
func New(url string, timeout time.Duration, allow ...string) *Client {
	c := &Client{
		url: url,
		http: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				MaxIdleConnsPerHost:   16,
				IdleConnTimeout:       60 * time.Second,
				ResponseHeaderTimeout: timeout,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("unexpected redirect from zabbix api")
			},
		},
	}
	if len(allow) > 0 {
		c.allow = make(map[string]struct{}, len(allow))
		for _, m := range allow {
			c.allow[m] = struct{}{}
		}
	}
	return c
}

// Call 描述批量请求中的一次调用，Out 可为 nil。
type Call struct {
	Method string
	Params any
	Out    any
}

type rpcRequest struct {
	Version string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
	ID      int    `json:"id"`
}

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"`
	} `json:"error"`
	ID int `json:"id"`
}

// Do 发出单次调用。token 为空时不带 Authorization 头。
func (c *Client) Do(ctx context.Context, token, method string, params, out any) error {
	return c.Batch(ctx, token, Call{Method: method, Params: params, Out: out})
}

// Batch 在一次 HTTP 请求中按顺序执行多次调用，返回遇到的第一个错误。
func (c *Client) Batch(ctx context.Context, token string, calls ...Call) error {
	if len(calls) == 0 {
		return nil
	}
	reqs := make([]rpcRequest, len(calls))
	for i, call := range calls {
		if c.allow != nil {
			if _, ok := c.allow[call.Method]; !ok {
				return fmt.Errorf("%w: %s", ErrMethodDenied, call.Method)
			}
		}
		params := call.Params
		if params == nil {
			params = struct{}{}
		}
		reqs[i] = rpcRequest{Version: "2.0", Method: call.Method, Params: params, ID: i + 1}
	}
	var payload any = reqs
	if len(reqs) == 1 {
		payload = reqs[0]
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	raw, err := c.post(ctx, token, body)
	if err != nil {
		return err
	}

	var responses []rpcResponse
	if len(reqs) == 1 {
		responses = make([]rpcResponse, 1)
		err = json.Unmarshal(raw, &responses[0])
	} else {
		err = json.Unmarshal(raw, &responses)
	}
	if err != nil {
		// 批量请求整体失败时 Zabbix 可能只返回一个错误对象。
		var single rpcResponse
		if json.Unmarshal(raw, &single) != nil || single.Error == nil {
			return fmt.Errorf("%w: invalid json response", ErrUnavailable)
		}
		responses = []rpcResponse{single}
	}
	byID := make(map[int]rpcResponse, len(responses))
	for _, r := range responses {
		if r.Error != nil {
			method := "batch"
			if r.ID >= 1 && r.ID <= len(calls) {
				method = calls[r.ID-1].Method
			}
			// -32603 是 Zabbix 内部错误，例如数据库不可用，不能当作会话失效。
			if r.Error.Code == -32603 {
				return fmt.Errorf("%w: %s: %s", ErrUnavailable, method, r.Error.Data)
			}
			return &APIError{Method: method, Code: r.Error.Code, Message: r.Error.Message, Data: r.Error.Data}
		}
		byID[r.ID] = r
	}
	for i, call := range calls {
		r, ok := byID[i+1]
		if !ok {
			return fmt.Errorf("%w: missing response for %s", ErrUnavailable, call.Method)
		}
		if call.Out == nil {
			continue
		}
		if err := json.Unmarshal(r.Result, call.Out); err != nil {
			return fmt.Errorf("%w: decode %s: %v", ErrUnavailable, call.Method, err)
		}
	}
	return nil
}

func (c *Client) post(ctx context.Context, token string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json-rpc")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); errors.Is(ctxErr, context.Canceled) {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	if len(raw) > maxResponseBytes {
		return nil, fmt.Errorf("%w: response too large", ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: http %d", ErrUnavailable, resp.StatusCode)
	}
	return raw, nil
}
