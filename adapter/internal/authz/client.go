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
	cookie, bearer := header.Get("Cookie"), header.Get("Authorization")
	if cookie == "" && bearer == "" {
		return nil, ErrUnauthenticated
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", bearer)
	} else {
		req.Header.Set("Cookie", cookie)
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
	default:
		return nil, fmt.Errorf("%w: http %d", ErrIdentityUnavailable, resp.StatusCode)
	}
}
