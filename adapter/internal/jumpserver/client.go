// Package jumpserver 是 JumpServer 堡垒机接口的最小客户端。
//
// 只读取资产、用户、授权与会话，并能终止会话。不读取设备账号的密码，也不创建连接令牌：
// 用户在自己的浏览器里登录堡垒机，由堡垒机完成身份验证、MFA 与授权。
package jumpserver

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrNotFound 表示对象不存在，或接口账号、用户无权访问。
	ErrNotFound = errors.New("堡垒机中没有这项内容")
	// ErrCredential 表示接口凭据无效或缺少权限。
	ErrCredential = errors.New("堡垒机拒绝了接口凭据，请检查 AccessKey 与角色权限")
	// ErrUnavailable 表示堡垒机无法访问或工作异常。
	ErrUnavailable = errors.New("堡垒机暂时不可用")
)

const (
	rootOrg    = "00000000-0000-0000-0000-000000000000" // 查看全部组织
	timeLayout = "2006/01/02 15:04:05 -0700"
	maxReply   = 4 << 20
)

// Client 可并发使用。
type Client struct {
	base, keyID, secret string
	http                *http.Client
}

// New 创建客户端。credential 为“AccessKeyID:Secret”。ca 非空时在系统证书之外另外信任它。
func New(base, credential string, ca []byte, timeout time.Duration) (*Client, error) {
	id, secret, ok := strings.Cut(strings.TrimSpace(credential), ":")
	if !ok || id == "" || secret == "" {
		return nil, errors.New("堡垒机凭据应为“AccessKeyID:Secret”")
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if len(ca) > 0 && !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("CA 证书无效")
	}
	return &Client{base: strings.TrimRight(base, "/"), keyID: id, secret: secret, http: &http.Client{Timeout: timeout,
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
	date := time.Now().UTC().Format(http.TimeFormat)
	m := hmac.New(sha256.New, []byte(c.secret))
	fmt.Fprintf(m, "(request-target): %s %s\naccept: application/json\ndate: %s", strings.ToLower(method), path, date)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Date", date)
	req.Header.Set("X-JMS-ORG", rootOrg)
	req.Header.Set("Authorization", fmt.Sprintf(`Signature keyId="%s",algorithm="hmac-sha256",headers="(request-target) accept date",signature="%s"`,
		c.keyID, base64.StdEncoding.EncodeToString(m.Sum(nil))))
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	switch {
	case err != nil:
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrCredential
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	case out == nil:
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: 应答格式不符", ErrUnavailable)
	}
	return nil
}

// Check 确认堡垒机可以访问且凭据有效。
func (c *Client) Check(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/api/v1/users/profile/", nil, nil)
}

// Asset 是一项资产。
type Asset struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Active    bool   `json:"is_active"`
	Protocols []struct {
		Name string `json:"name"`
		Port int    `json:"port"`
	} `json:"protocols"`
	Platform struct {
		Name string `json:"name"`
	} `json:"platform"`
	Accounts []struct {
		ID         string `json:"id"`
		Privileged bool   `json:"privileged"`
	} `json:"accounts"`
}

// SSH 返回 SSH 端口，没有时为 0。Dropbear 在堡垒机中同样登记为 SSH 协议。
func (a *Asset) SSH() int {
	for _, p := range a.Protocols {
		if p.Name == "ssh" {
			return p.Port
		}
	}
	return 0
}

// Fingerprint 是地址与端口的摘要。面板只保存摘要，用来发现资产被改为指向别的机器。
func (a *Asset) Fingerprint() string {
	sum := sha256.Sum256([]byte(a.ID + "\n" + a.Address + "\n" + strconv.Itoa(a.SSH())))
	return hex.EncodeToString(sum[:16])
}

// Asset 读取一项资产。
func (c *Client) Asset(ctx context.Context, id string) (*Asset, error) {
	var a Asset
	return &a, c.do(ctx, http.MethodGet, "/api/v1/assets/assets/"+url.PathEscape(id)+"/", nil, &a)
}

// SearchAssets 按名称等关键字查找资产。
func (c *Client) SearchAssets(ctx context.Context, query string, limit int) ([]Asset, error) {
	var page struct {
		Results []Asset `json:"results"`
	}
	return page.Results, c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/assets/assets/?limit=%d&search=%s", limit, url.QueryEscape(query)), nil, &page)
}

// User 是堡垒机用户。
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Active   bool   `json:"is_active"`
	Valid    bool   `json:"is_valid"` // 已启用且没有过期
	Blocked  bool   `json:"login_blocked"`
	MFA      bool   `json:"mfa_enabled"` // 登录时要求多因素验证，含全局强制
}

// User 按用户名精确查找。
func (c *Client) User(ctx context.Context, username string) (*User, error) {
	var rows []User
	if err := c.do(ctx, http.MethodGet, "/api/v1/users/users/?username="+url.QueryEscape(username), nil, &rows); err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].Username == username {
			return &rows[i], nil
		}
	}
	return nil, ErrNotFound
}

// Account 是用户在一项资产上可以使用的登录账号。
type Account struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// Accounts 返回用户在资产上获准使用 SSH 登录的账号。没有授权时返回 ErrNotFound。
func (c *Client) Accounts(ctx context.Context, userID, assetID string) ([]Account, error) {
	var out struct {
		Active    bool      `json:"is_active"`
		Accounts  []Account `json:"permed_accounts"`
		Protocols []struct {
			Name string `json:"name"`
		} `json:"permed_protocols"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/perms/users/"+url.PathEscape(userID)+"/assets/"+url.PathEscape(assetID)+"/", nil, &out); err != nil {
		return nil, err
	}
	for _, p := range out.Protocols {
		if p.Name == "ssh" && out.Active && len(out.Accounts) > 0 {
			return out.Accounts, nil
		}
	}
	return nil, ErrNotFound
}

// Session 是一次终端会话。
type Session struct {
	ID       string
	Finished bool
	Start    time.Time
	End      time.Time // 未结束时为零值
}

// Sessions 返回用户在资产上自 since 起的会话，旧的在前。
func (c *Client) Sessions(ctx context.Context, userID, assetID string, since time.Time) ([]Session, error) {
	q := url.Values{"user_id": {userID}, "asset_id": {assetID}, "order": {"date_start"}, "limit": {"100"},
		"date_from": {since.UTC().Format(time.RFC3339)}, "date_to": {since.UTC().AddDate(1, 0, 0).Format(time.RFC3339)}}
	var page struct {
		Results []struct {
			ID       string `json:"id"`
			Finished bool   `json:"is_finished"`
			Start    string `json:"date_start"`
			End      string `json:"date_end"`
		} `json:"results"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/terminal/sessions/?"+q.Encode(), nil, &page); err != nil {
		return nil, err
	}
	out := []Session{}
	for _, r := range page.Results {
		start, err := time.Parse(timeLayout, r.Start)
		if err != nil {
			return nil, fmt.Errorf("%w: 会话时间格式不符", ErrUnavailable)
		}
		end, _ := time.Parse(timeLayout, r.End)
		if !start.Before(since.Truncate(time.Second)) {
			out = append(out, Session{r.ID, r.Finished, start.UTC(), end.UTC()})
		}
	}
	return out, nil
}

// Terminate 终止会话。堡垒机受理后由终端组件断开连接，是否已断开须再次查询会话确认。
func (c *Client) Terminate(ctx context.Context, ids ...string) error {
	return c.do(ctx, http.MethodPost, "/api/v1/terminal/tasks/kill-session/", ids, nil)
}

// ConnectURL 是浏览器打开的地址，只含资产编号，不含任何凭据。用户须先在堡垒机登录。
func ConnectURL(bastion, assetID string) string {
	return strings.TrimRight(bastion, "/") + "/luna/connect?login_to=" + url.QueryEscape(assetID)
}
