package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// isBlockedOutboundIP 拒绝内网、环回、链路本地、组播及 CGNAT 地址，防止 SSRF。
func isBlockedOutboundIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) {
			return true
		}
	}
	return false
}

// validateOutboundURL 校验外部回调/推送地址。默认要求 HTTPS，并拒绝内网/本机地址；
// allowLoopbackHTTP 仅用于开发模式下的本机 HTTP 推送调试。
func validateOutboundURL(raw string, allowLoopbackHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("地址不能为空")
	}
	if len(raw) > 1000 {
		return "", errors.New("地址过长")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("地址必须是 http:// 或 https:// 开头的完整 URL")
	}
	if u.User != nil {
		return "", errors.New("地址不能包含用户信息")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("地址缺少主机名")
	}
	loopback := host == "localhost" || strings.HasSuffix(host, ".localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		loopback = true
	}
	if loopback {
		if u.Scheme == "http" && allowLoopbackHTTP {
			return raw, nil
		}
		return "", errors.New("不允许访问本机或回环地址")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedOutboundIP(ip) {
			return "", errors.New("不允许访问内网或保留地址")
		}
	} else if strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", errors.New("不允许访问内网域名")
	}
	if u.Scheme != "https" {
		return "", errors.New("地址必须使用 https://")
	}
	return raw, nil
}

func safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("无法解析目标地址")
	}
	for _, ip := range ips {
		if isBlockedOutboundIP(ip.IP) {
			return nil, errors.New("目标地址解析到内网或保留地址，已拒绝连接")
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("连接目标地址失败")
	}
	return nil, lastErr
}

func newSafeHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{Timeout: timeout, Transport: tr}
}
