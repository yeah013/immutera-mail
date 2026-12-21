// Package vault 是网关进程内的会话凭据保管箱。
//
// 登录成功后，网关把该会话的邮箱口令暂存在内存里，用于此后以该用户身份
// 调用引擎的 JMAP 接口（读邮件、改标记、发信）。凭据不落盘、不写日志，
// 进程退出或会话过期即消失；退出登录时仅删除对应会话的凭据，不影响同账号其他设备。
package vault

import (
	"sync"
	"time"
)

type entry struct {
	address string
	secret  string
	exp     time.Time
}

// Vault 是并发安全的「会话票据 → 口令」临时表，同时保留按地址汇总的兼容查询。
type Vault struct {
	mu      sync.RWMutex
	session map[string]entry               // session token -> entry
	byAddr  map[string]map[string]struct{} // address -> set of session tokens
	legacy  map[string]entry               // address -> entry（测试/后台任务兼容）
	now     func() time.Time
}

// New 构造空保管箱。
func New() *Vault {
	return &Vault{
		session: make(map[string]entry),
		byAddr:  make(map[string]map[string]struct{}),
		legacy:  make(map[string]entry),
		now:     time.Now,
	}
}

// Put 记录某个地址的兼容凭据；仅用于后台任务或测试。
func (v *Vault) Put(address, secret string, ttl time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.legacy[address] = entry{address: address, secret: secret, exp: v.now().Add(ttl)}
}

// PutSession 把凭据绑定到具体会话票据，同一账号多设备互不覆盖。
func (v *Vault) PutSession(token, address, secret string, ttl time.Duration) {
	if token == "" {
		v.Put(address, secret, ttl)
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.session[token] = entry{address: address, secret: secret, exp: v.now().Add(ttl)}
	if v.byAddr[address] == nil {
		v.byAddr[address] = make(map[string]struct{})
	}
	v.byAddr[address][token] = struct{}{}
}

// GetSession 取出指定会话票据的有效口令。
func (v *Vault) GetSession(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	v.mu.RLock()
	e, ok := v.session[token]
	now := v.now()
	v.mu.RUnlock()
	if !ok || now.After(e.exp) {
		if ok {
			v.DeleteSession(token)
		}
		return "", false
	}
	return e.secret, true
}

// Get 取出该地址当前仍有效的任一会话口令（优先最新过期时间），兼容后台任务与测试。
func (v *Vault) Get(address string) (string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	var best entry
	found := false
	for token := range v.byAddr[address] {
		e, ok := v.session[token]
		if !ok || now.After(e.exp) {
			delete(v.session, token)
			delete(v.byAddr[address], token)
			continue
		}
		if !found || e.exp.After(best.exp) {
			best = e
			found = true
		}
	}
	if len(v.byAddr[address]) == 0 {
		delete(v.byAddr, address)
	}
	if e, ok := v.legacy[address]; ok {
		if now.After(e.exp) {
			delete(v.legacy, address)
		} else if !found || e.exp.After(best.exp) {
			best = e
			found = true
		}
	}
	if !found {
		return "", false
	}
	return best.secret, true
}

// Delete 清除该地址的全部会话与兼容凭据（停用、改密、擦除等全端失效场景）。
func (v *Vault) Delete(address string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for token := range v.byAddr[address] {
		delete(v.session, token)
	}
	delete(v.byAddr, address)
	delete(v.legacy, address)
}

// DeleteSession 仅清除指定会话票据的凭据，不影响同账号其他设备。
func (v *Vault) DeleteSession(token string) {
	if token == "" {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	e, ok := v.session[token]
	if !ok {
		return
	}
	delete(v.session, token)
	if set := v.byAddr[e.address]; set != nil {
		delete(set, token)
		if len(set) == 0 {
			delete(v.byAddr, e.address)
		}
	}
}

// Sweep 清理已过期的条目，由后台定时调用，避免长期运行时表无限增长。
func (v *Vault) Sweep() {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for token, e := range v.session {
		if now.After(e.exp) {
			delete(v.session, token)
			if set := v.byAddr[e.address]; set != nil {
				delete(set, token)
				if len(set) == 0 {
					delete(v.byAddr, e.address)
				}
			}
		}
	}
	for addr, e := range v.legacy {
		if now.After(e.exp) {
			delete(v.legacy, addr)
		}
	}
}
