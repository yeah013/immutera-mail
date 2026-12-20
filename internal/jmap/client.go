// Package jmap 是邮件引擎的最小客户端：只做会话探测与鉴权校验。
// 设计原则：
//  1. 只走标准 JMAP（RFC 8620）与会话发现端点，不做私有接口；
//  2. 不缓存密码，每次校验都向引擎求证，避免网关成为"影子认证源"；
//  3. 引擎不可达时返回可区分的错误（ErrUnreachable），让上层回 503 而不是 401。
package jmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrUnreachable 表示引擎网络层不可达（区别于凭据错误）。
var ErrUnreachable = errors.New("jmap: engine unreachable")

// Session 是会话发现端点返回的最小信息集。
type Session struct {
	APIURL   string                     `json:"apiUrl"`
	State    string                     `json:"state"`
	Accounts map[string]json.RawMessage `json:"accounts"`
}

// Client 绑定一个引擎根地址。
type Client struct {
	Base string
	HTTP *http.Client
}

// sharedTransport 在所有 JMAP 客户端之间复用连接池：引擎同源，长连接与 TLS 会话只建立一次。
var sharedTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          100,
	MaxIdleConnsPerHost:   16,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: 1 * time.Second,
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: sharedTransport}
}

func New(base string) *Client {
	return &Client{
		Base: base,
		HTTP: newHTTPClient(6 * time.Second),
	}
}

// Authenticate 用 Basic 凭据访问 /.well-known/jmap：
//   - 200：凭据有效，返回会话信息；
//   - 401/403：凭据无效；
//   - 其他/网络错误：返回 ErrUnreachable 包装错误。
func (c *Client) Authenticate(ctx context.Context, address, password string) (*Session, error) {
	if c.Base == "" {
		return nil, fmt.Errorf("%w: engine url not configured", ErrUnreachable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/.well-known/jmap", nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(address, password)
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
		var s Session
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err := json.Unmarshal(body, &s); err != nil {
			return nil, fmt.Errorf("jmap: bad session payload: %w", err)
		}
		return &s, nil
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("jmap: invalid credentials")
	default:
		return nil, fmt.Errorf("%w: engine returned %d", ErrUnreachable, resp.StatusCode)
	}
}

// Reachable 用于健康检查：不鉴权，只确认会话端点有响应。
func (c *Client) Reachable(ctx context.Context) (bool, time.Duration) {
	if c.Base == "" {
		return false, 0
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/.well-known/jmap", nil)
	if err != nil {
		return false, 0
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, time.Since(start)
	}
	defer resp.Body.Close()
	return resp.StatusCode > 0, time.Since(start)
}
