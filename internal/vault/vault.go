// Package vault 是网关进程内的会话凭据保管箱。
//
// 登录成功后，网关把该会话的邮箱口令暂存在内存里，用于此后以该用户身份
// 调用引擎的 JMAP 接口（读邮件、改标记、发信）。凭据不落盘、不写日志，
// 进程退出或会话过期即消失；退出登录时立即删除。
package vault

import (
	"sync"
	"time"
)

type entry struct {
	secret string
	exp    time.Time
}

// Vault 是并发安全的「地址 → 口令」临时表。
type Vault struct {
	mu    sync.RWMutex
	items map[string]entry
	now   func() time.Time
}

// New 构造空保管箱。
func New() *Vault {
	return &Vault{items: make(map[string]entry), now: time.Now}
}

// Put 记录某个地址的口令，有效期与登录会话一致。
func (v *Vault) Put(address, secret string, ttl time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.items[address] = entry{secret: secret, exp: v.now().Add(ttl)}
}

// Get 取出有效口令；已过期或不存在时返回 false。
func (v *Vault) Get(address string) (string, bool) {
	v.mu.RLock()
	e, ok := v.items[address]
	v.mu.RUnlock()
	if !ok || v.now().After(e.exp) {
		if ok {
			v.Delete(address)
		}
		return "", false
	}
	return e.secret, true
}

// Delete 在退出登录或口令失效时清除凭据。
func (v *Vault) Delete(address string) {
	v.mu.Lock()
	delete(v.items, address)
	v.mu.Unlock()
}

// Sweep 清理已过期的条目，由后台定时调用，避免长期运行时表无限增长。
func (v *Vault) Sweep() {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for k, e := range v.items {
		if now.After(e.exp) {
			delete(v.items, k)
		}
	}
}
