// 登录防爆破与本轮会话注销名单。
//
// 两者都是纯内存结构、按 TTL 自行清理，不引第三方依赖，也不写盘：
// 限速按「账号」与「来源地址」两个维度分别计数，退出登录的票据在过期前进入注销名单。
package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	loginFailThreshold = 5                // 连续失败达到该次数开始锁定
	loginBaseBackoff   = 30 * time.Second // 首次锁定 30 秒，之后逐次翻倍
	loginMaxBackoff    = 15 * time.Minute // 单次锁定上限
	loginStateTTL      = 30 * time.Minute // 超过该时长无失败记录则视为过期
)

type failState struct {
	count int
	last  time.Time
	until time.Time
}

// loginLimiter 记录每个维度的连续登录失败次数并计算退避时长。
type loginLimiter struct {
	mu    sync.Mutex
	items map[string]*failState
	now   func() time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{items: make(map[string]*failState), now: time.Now}
}

// Blocked 返回仍有锁定时长；任意一个维度处于锁定期即拒绝本次登录尝试。
func (l *loginLimiter) Blocked(keys ...string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var left time.Duration
	for _, k := range keys {
		st := l.items[k]
		if st == nil || !now.Before(st.until) {
			continue
		}
		if d := st.until.Sub(now); d > left {
			left = d
		}
	}
	return left, left > 0
}

// Fail 记录一次失败；达到阈值后按 2 的幂次退避，返回本次锁定剩余时长。
func (l *loginLimiter) Fail(keys ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var backoff time.Duration
	for _, k := range keys {
		st := l.items[k]
		if st == nil || now.Sub(st.last) > loginStateTTL {
			st = &failState{}
			l.items[k] = st
		}
		st.count++
		st.last = now
		if st.count >= loginFailThreshold {
			exp := st.count - loginFailThreshold
			if exp > 6 {
				exp = 6
			}
			d := loginBaseBackoff << exp
			if d > loginMaxBackoff {
				d = loginMaxBackoff
			}
			st.until = now.Add(d)
			if d > backoff {
				backoff = d
			}
		}
	}
	return backoff
}

// Reset 在登录成功后清空该账号的失败记录。
func (l *loginLimiter) Reset(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.items, k)
	}
}

// Sweep 清理长期无失败记录的条目，避免表无限增长。
func (l *loginLimiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, st := range l.items {
		if now.Sub(st.last) > loginStateTTL && !now.Before(st.until) {
			delete(l.items, k)
		}
	}
}

// RetryAfterSeconds 把剩余锁定时长换算成 Retry-After 头的秒数（向上取整，至少 1 秒）。
func RetryAfterSeconds(d time.Duration) int {
	s := int(math.Ceil(d.Seconds()))
	if s < 1 {
		s = 1
	}
	return s
}

// clientIP 取来源地址：直连时用 RemoteAddr；经本机反代时取 X-Forwarded-For 的最末项。
// 本机 Nginx 使用 $proxy_add_x_forwarded_for 追加真实来源，客户端伪造的前置项不可信。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
				return last
			}
		}
	}
	return host
}

// revokeSet 记录已退出登录的票据摘要，过期时间到达后随清理移除。
type revokeSet struct {
	mu    sync.Mutex
	items map[string]int64 // 摘要 → 过期时间戳（Unix 秒）
	now   func() time.Time
}

func newRevokeSet() *revokeSet {
	return &revokeSet{items: make(map[string]int64), now: time.Now}
}

func tokenDigest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:16])
}

// Revoke 把票据加入注销名单直至其自然过期。
func (s *revokeSet) Revoke(v string, exp time.Time) {
	if v == "" || exp.IsZero() {
		return
	}
	s.mu.Lock()
	s.items[tokenDigest(v)] = exp.Unix()
	s.mu.Unlock()
}

// Allowed 判断票据是否仍在注销名单内。
func (s *revokeSet) Allowed(v string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.items[tokenDigest(v)]
	if !ok {
		return true
	}
	if s.now().Unix() >= exp {
		delete(s.items, tokenDigest(v))
		return true
	}
	return false
}

// Sweep 清理已自然过期的注销记录。
func (s *revokeSet) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Unix()
	for k, exp := range s.items {
		if now >= exp {
			delete(s.items, k)
		}
	}
}
