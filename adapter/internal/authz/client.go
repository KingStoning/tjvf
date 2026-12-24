package authz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

var (
	// ErrUnauthenticated 表示没有有效会话。
	ErrUnauthenticated = errors.New("unauthenticated")
	// ErrIdentityUnavailable 表示身份服务无法给出结论，应拒绝访问。
	ErrIdentityUnavailable = errors.New("identity service unavailable")
	// ErrForbidden 表示写操作没有通过来源或防跨站令牌检查。
	ErrForbidden = errors.New("request rejected by identity service")
)

// Client 向身份服务逐请求核验会话，不缓存结果，撤权在下一次请求即生效。
type Client struct {
	url  string
	http *http.Client
}

// NewClient 创建身份服务客户端。
func NewClient(baseURL string, timeout time.Duration) *Client {
	return &Client{
		url:  baseURL + "/internal/v1/principal",
		http: &http.Client{Timeout: timeout, Transport: &http.Transport{MaxIdleConnsPerHost: 32, IdleConnTimeout: time.Minute}},
	}
}

// Resolve 核验请求携带的 Cookie 或接入密钥。
func (c *Client) Resolve(ctx context.Context, header http.Header) (*Principal, error) {
	return c.ask(ctx, http.MethodGet, header)
}

// Confirm 用于写操作：另外核对来源与防跨站令牌，且不接受未能重新核验的权限。
func (c *Client) Confirm(ctx context.Context, header http.Header) (*Principal, error) {
	return c.ask(ctx, http.MethodPost, header, "Content-Type", "Sec-Fetch-Site", "X-CSRF-Token")
}

func (c *Client) ask(ctx context.Context, method string, header http.Header, forward ...string) (*Principal, error) {
	cookie, bearer := header.Get("Cookie"), header.Get("Authorization")
	if cookie == "" && bearer == "" {
		return nil, ErrUnauthenticated
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url, nil)
	if err != nil {
		return nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", bearer)
	} else {
		req.Header.Set("Cookie", cookie)
	}
	for _, name := range forward {
		if v := header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIdentityUnavailable, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		var p Principal
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&p); err != nil || p.UserID == "" {
			return nil, fmt.Errorf("%w: invalid response", ErrIdentityUnavailable)
		}
		return &p, nil
	case http.StatusUnauthorized:
		return nil, ErrUnauthenticated
	case http.StatusForbidden:
		return nil, ErrForbidden
	default:
		return nil, fmt.Errorf("%w: http %d", ErrIdentityUnavailable, resp.StatusCode)
	}
}
