// Package store 维护网关自己的登记簿：域名、账号及其在邮件引擎侧的同步状态。
//
// 引擎是权威数据源，但它是独立进程，可能随时不可达。控制面因此保留一份登记簿，
// 记录"本地已创建、引擎侧是否已落地"的差异，供重试与界面展示使用。
package store

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// SyncState 表示本地登记项在引擎侧的落地状态。
type SyncState string

const (
	StatePending SyncState = "pending" // 已登记，待同步
	StateSynced  SyncState = "synced"  // 引擎侧已确认
	StateFailed  SyncState = "failed"  // 同步失败，等待重试
)

// 登记簿的语义错误，接口层据此映射状态码。
var (
	ErrNotFound      = errors.New("登记项不存在")
	ErrExists        = errors.New("登记项已存在")
	ErrHasAccounts   = errors.New("域名下仍有账号，不能删除")
	ErrDomainMissing = errors.New("账号所属域名不存在")
)

// Domain 是域名登记项。
type Domain struct {
	Name         string    `json:"name"`
	Status       string    `json:"status"`        // active / disabled
	DKIMSelector string    `json:"dkim_selector"` // 引擎侧使用的选择器，便于展示 DNS 记录
	MXVerified   bool      `json:"mx_verified"`
	State        SyncState `json:"sync_state"`
	LastError    string    `json:"last_error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Account 是邮箱账号登记项。Address 为唯一键，小写。
type Account struct {
	Address     string    `json:"address"`
	Domain      string    `json:"domain"`
	DisplayName string    `json:"display_name"`
	QuotaBytes  int64     `json:"quota_bytes"`
	Disabled    bool      `json:"disabled"`
	State       SyncState `json:"sync_state"`
	LastError   string    `json:"last_error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Audit 是一条操作留痕，用于界面展示与事后追责。
type Audit struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	Result string    `json:"result"`
	Detail string    `json:"detail,omitempty"`
}

// Registry 是并发安全的登记簿；配置了状态文件时，域名、账号与留痕会
// 原子写入磁盘并在重启后恢复，避免每次重启控制面都丢失登记信息。
type Registry struct {
	mu       sync.RWMutex
	domains  map[string]*Domain
	accounts map[string]*Account
	audit    []Audit
	auditMax int
	path     string
}

type persistedState struct {
	Domains  []Domain  `json:"domains"`
	Accounts []Account `json:"accounts"`
	Audit    []Audit   `json:"audit"`
}

// New 构造登记簿，auditMax 为留痕保留条数；可选传入状态文件路径以启用持久化。
func New(auditMax int, statePath ...string) *Registry {
	if auditMax <= 0 {
		auditMax = 500
	}
	r := &Registry{
		domains:  make(map[string]*Domain),
		accounts: make(map[string]*Account),
		auditMax: auditMax,
	}
	if len(statePath) > 0 {
		r.path = strings.TrimSpace(statePath[0])
	}
	if r.path != "" {
		r.load()
	}
	return r
}

// load 读取状态文件；文件不存在或损坏时从空登记簿启动，不让控制面无法启动。
func (r *Registry) load() {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[store] 读取状态文件失败: %v", err)
		}
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		log.Printf("[store] 状态文件损坏，已忽略: %v", err)
		return
	}
	for i := range st.Domains {
		d := st.Domains[i]
		if d.Name == "" {
			continue
		}
		d.Name = strings.ToLower(strings.TrimSpace(d.Name))
		if d.State == "" {
			d.State = StatePending
		}
		r.domains[d.Name] = &d
	}
	for i := range st.Accounts {
		a := st.Accounts[i]
		if a.Address == "" {
			continue
		}
		a.Address = strings.ToLower(strings.TrimSpace(a.Address))
		if a.State == "" {
			a.State = StatePending
		}
		r.accounts[a.Address] = &a
	}
	r.audit = st.Audit
	if len(r.audit) > r.auditMax {
		r.audit = r.audit[len(r.audit)-r.auditMax:]
	}
}

// saveLocked 原子写入状态文件；调用方必须已持有写锁。
func (r *Registry) saveLocked() {
	if r.path == "" {
		return
	}
	st := persistedState{
		Domains:  make([]Domain, 0, len(r.domains)),
		Accounts: make([]Account, 0, len(r.accounts)),
		Audit:    r.audit,
	}
	for _, d := range r.domains {
		st.Domains = append(st.Domains, *d)
	}
	for _, a := range r.accounts {
		st.Accounts = append(st.Accounts, *a)
	}
	sort.Slice(st.Domains, func(i, j int) bool { return st.Domains[i].Name < st.Domains[j].Name })
	sort.Slice(st.Accounts, func(i, j int) bool { return st.Accounts[i].Address < st.Accounts[j].Address })
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		log.Printf("[store] 序列化状态失败: %v", err)
		return
	}
	if dir := filepath.Dir(r.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			log.Printf("[store] 创建状态目录失败: %v", err)
			return
		}
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		log.Printf("[store] 写入状态文件失败: %v", err)
		return
	}
	if err := os.Rename(tmp, r.path); err != nil {
		log.Printf("[store] 替换状态文件失败: %v", err)
	}
}

// ---------- 域名 ----------

// UpsertDomain 写入或更新域名登记项。已存在时只更新可变字段。
func (r *Registry) UpsertDomain(d Domain) (Domain, error) {
	name := strings.ToLower(strings.TrimSpace(d.Name))
	if name == "" {
		return Domain{}, ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	if cur, ok := r.domains[name]; ok {
		cur.Status = orDefault(d.Status, cur.Status)
		if d.DKIMSelector != "" {
			cur.DKIMSelector = d.DKIMSelector
		}
		if d.State != "" {
			cur.State = d.State
		}
		cur.MXVerified = d.MXVerified || cur.MXVerified
		cur.LastError = d.LastError
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	item := &Domain{
		Name:         name,
		Status:       orDefault(d.Status, "active"),
		DKIMSelector: d.DKIMSelector,
		MXVerified:   d.MXVerified,
		State:        orDefaultState(d.State, StatePending),
		LastError:    d.LastError,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	r.domains[name] = item
	out := *item
	r.saveLocked()
	return out, nil
}

// GetDomain 读取单个域名。
func (r *Registry) GetDomain(name string) (Domain, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.domains[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return Domain{}, false
	}
	return *item, true
}

// ListDomains 按名称排序返回全部域名，保证界面顺序稳定。
func (r *Registry) ListDomains() []Domain {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Domain, 0, len(r.domains))
	for _, d := range r.domains {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DeleteDomain 删除域名；域名下仍有账号时拒绝，避免产生孤立账号。
func (r *Registry) DeleteDomain(name string) error {
	key := strings.ToLower(strings.TrimSpace(name))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.domains[key]; !ok {
		return ErrNotFound
	}
	for _, a := range r.accounts {
		if a.Domain == key {
			return ErrHasAccounts
		}
	}
	delete(r.domains, key)
	r.saveLocked()
	return nil
}

// ---------- 账号 ----------

// UpsertAccount 写入或更新账号登记项；域名必须已登记。
func (r *Registry) UpsertAccount(a Account) (Account, error) {
	addr := strings.ToLower(strings.TrimSpace(a.Address))
	at := strings.LastIndex(addr, "@")
	if at <= 0 {
		return Account{}, ErrNotFound
	}
	domain := addr[at+1:]
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.domains[domain]; !ok {
		return Account{}, ErrDomainMissing
	}
	now := time.Now().UTC()
	if cur, ok := r.accounts[addr]; ok {
		cur.DisplayName = a.DisplayName
		if a.QuotaBytes > 0 {
			cur.QuotaBytes = a.QuotaBytes
		}
		cur.Disabled = a.Disabled
		if a.State != "" {
			cur.State = a.State
		}
		cur.LastError = a.LastError
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	item := &Account{
		Address:     addr,
		Domain:      domain,
		DisplayName: a.DisplayName,
		QuotaBytes:  a.QuotaBytes,
		Disabled:    a.Disabled,
		State:       orDefaultState(a.State, StatePending),
		LastError:   a.LastError,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	r.accounts[addr] = item
	out := *item
	r.saveLocked()
	return out, nil
}

// GetAccount 读取单个账号。
func (r *Registry) GetAccount(addr string) (Account, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.accounts[strings.ToLower(strings.TrimSpace(addr))]
	if !ok {
		return Account{}, false
	}
	return *item, true
}

// ListAccounts 返回账号列表；domain 为空时返回全部，否则按域名过滤。
func (r *Registry) ListAccounts(domain string) []Account {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := strings.ToLower(strings.TrimSpace(domain))
	out := make([]Account, 0, len(r.accounts))
	for _, a := range r.accounts {
		if key != "" && a.Domain != key {
			continue
		}
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// DeleteAccount 删除账号登记项。
func (r *Registry) DeleteAccount(addr string) error {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.accounts[key]; !ok {
		return ErrNotFound
	}
	delete(r.accounts, key)
	r.saveLocked()
	return nil
}

// ---------- 留痕与统计 ----------

// AppendAudit 追加一条操作留痕，超出上限时丢弃最旧记录。
func (r *Registry) AppendAudit(e Audit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	r.audit = append(r.audit, e)
	if len(r.audit) > r.auditMax {
		r.audit = r.audit[len(r.audit)-r.auditMax:]
	}
	r.saveLocked()
}

// ListAudit 返回最近的留痕，最新在前。
func (r *Registry) ListAudit(limit int) []Audit {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if limit <= 0 || limit > len(r.audit) {
		limit = len(r.audit)
	}
	out := make([]Audit, 0, limit)
	for i := len(r.audit) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, r.audit[i])
	}
	return out
}

// Stats 汇总登记簿规模，供健康检查与元信息接口展示。
func (r *Registry) Stats() (domains int, accounts int, pending int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.domains {
		if d.State != StateSynced {
			pending++
		}
	}
	for _, a := range r.accounts {
		if a.State != StateSynced {
			pending++
		}
	}
	return len(r.domains), len(r.accounts), pending
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func orDefaultState(v, def SyncState) SyncState {
	if v == "" {
		return def
	}
	return v
}
