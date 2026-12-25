package store

import (
	"sort"
	"strings"
	"time"
)

const defaultTenantID = "default"

// ErrTenantInUse 表示租户下仍有资源，不能直接删除。
var ErrTenantInUse = ErrTenantInUseError("租户下仍有域名或账号，不能删除")

type ErrTenantInUseError string

func (e ErrTenantInUseError) Error() string { return string(e) }

func normalizeTenantID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func tenantOrDefault(id string) string {
	id = normalizeTenantID(id)
	if id == "" {
		return defaultTenantID
	}
	return id
}

// TenantUsage 汇总某租户的资源用量，供配额校验与管理台展示。
type TenantUsage struct {
	Domains         int   `json:"domains"`
	Accounts        int   `json:"accounts"`
	SharedMailboxes int   `json:"shared_mailboxes"`
	Templates       int   `json:"templates"`
	Webhooks        int   `json:"webhooks"`
	StorageBytes    int64 `json:"storage_bytes"`
}

func (r *Registry) ListTenants() []Tenant {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tenant, 0, len(r.tenants))
	for _, t := range r.tenants {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *Registry) GetTenant(id string) (Tenant, bool) {
	id = tenantOrDefault(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tenants[id]
	if !ok {
		return Tenant{}, false
	}
	return *t, true
}

// UpsertTenant 新建或更新租户；ID 由调用方传入且不可更改。
func (r *Registry) UpsertTenant(in Tenant) (Tenant, error) {
	in.ID = normalizeTenantID(in.ID)
	if in.ID == "" {
		return Tenant{}, ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	if cur, ok := r.tenants[in.ID]; ok {
		cur.Name = strings.TrimSpace(in.Name)
		cur.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
		if cur.Slug == "" {
			cur.Slug = cur.ID
		}
		if in.Status != "" {
			cur.Status = in.Status
		}
		if in.Plan != "" {
			cur.Plan = in.Plan
		}
		if in.OwnerEmail != "" {
			cur.OwnerEmail = strings.ToLower(strings.TrimSpace(in.OwnerEmail))
		}
		cur.MaxDomains = in.MaxDomains
		cur.MaxAccounts = in.MaxAccounts
		cur.MaxStorageBytes = in.MaxStorageBytes
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if in.Slug == "" {
		in.Slug = in.ID
	}
	if in.Status == "" {
		in.Status = "active"
	}
	if in.Plan == "" {
		in.Plan = "starter"
	}
	in.OwnerEmail = strings.ToLower(strings.TrimSpace(in.OwnerEmail))
	in.CreatedAt = now
	in.UpdatedAt = now
	cp := in
	r.tenants[in.ID] = &cp
	r.saveLocked()
	return cp, nil
}

// DeleteTenant 删除空租户；仍有域名或其它资源时返回 ErrTenantInUse。
func (r *Registry) DeleteTenant(id string) error {
	id = normalizeTenantID(id)
	if id == defaultTenantID || id == "" {
		return ErrTenantInUse
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tenants[id]; !ok {
		return ErrNotFound
	}
	if u := r.tenantUsageLocked(id); u.Domains > 0 || u.Accounts > 0 || u.SharedMailboxes > 0 {
		return ErrTenantInUse
	}
	for _, t := range r.templates {
		if tenantOrDefault(t.TenantID) == id {
			return ErrTenantInUse
		}
	}
	for _, w := range r.webhooks {
		if tenantOrDefault(w.TenantID) == id {
			return ErrTenantInUse
		}
	}
	delete(r.tenants, id)
	delete(r.signatures, id)
	delete(r.dlpPolicies, id)
	for k, c := range r.cryptoContacts {
		if tenantOrDefault(c.TenantID) == id {
			delete(r.cryptoContacts, k)
		}
	}
	for k, c := range r.cryptoIdentities {
		if tenantOrDefault(c.TenantID) == id {
			delete(r.cryptoIdentities, k)
		}
	}
	r.saveLocked()
	return nil
}

func (r *Registry) tenantOfAddressLocked(addr string) string {
	addr = strings.ToLower(strings.TrimSpace(addr))
	at := strings.LastIndex(addr, "@")
	if at < 0 {
		return defaultTenantID
	}
	if d, ok := r.domains[addr[at+1:]]; ok {
		return tenantOrDefault(d.TenantID)
	}
	if m, ok := r.sharedMailboxes[addr]; ok {
		return tenantOrDefault(m.TenantID)
	}
	return defaultTenantID
}

// TenantOfDomain 返回域名所属租户；未登记域名返回 default。
func (r *Registry) TenantOfDomain(domain string) string {
	domain = strings.ToLower(strings.TrimSpace(domain))
	r.mu.RLock()
	defer r.mu.RUnlock()
	if d, ok := r.domains[domain]; ok {
		return tenantOrDefault(d.TenantID)
	}
	return defaultTenantID
}

// TenantOfAddress 返回地址（账号/共享邮箱）所属租户，未登记时返回 default。
func (r *Registry) TenantOfAddress(addr string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tenantOfAddressLocked(addr)
}

// TenantOfActor 返回登录主体所属租户：以登记账号的域名归属为准，查不到时按地址域名推断。
func (r *Registry) TenantOfActor(addr string) string {
	addr = strings.ToLower(strings.TrimSpace(addr))
	r.mu.RLock()
	defer r.mu.RUnlock()
	if a, ok := r.accounts[addr]; ok {
		if d, ok := r.domains[a.Domain]; ok {
			return tenantOrDefault(d.TenantID)
		}
	}
	return r.tenantOfAddressLocked(addr)
}

func (r *Registry) tenantUsageLocked(id string) TenantUsage {
	id = tenantOrDefault(id)
	var u TenantUsage
	for _, d := range r.domains {
		if tenantOrDefault(d.TenantID) == id {
			u.Domains++
		}
	}
	for _, a := range r.accounts {
		if r.tenantOfAddressLocked(a.Address) == id {
			u.Accounts++
			u.StorageBytes += a.QuotaBytes
		}
	}
	for _, m := range r.sharedMailboxes {
		if r.tenantOfAddressLocked(m.Address) == id {
			u.SharedMailboxes++
			u.StorageBytes += m.QuotaBytes
		}
	}
	for _, t := range r.templates {
		if tenantOrDefault(t.TenantID) == id {
			u.Templates++
		}
	}
	for _, w := range r.webhooks {
		if tenantOrDefault(w.TenantID) == id {
			u.Webhooks++
		}
	}
	return u
}

func (r *Registry) TenantUsage(id string) TenantUsage {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tenantUsageLocked(id)
}

// StatsForTenant 返回某租户的域名数、账号数（含共享邮箱）与待同步项。
func (r *Registry) StatsForTenant(id string) (domains int, accounts int, pending int) {
	id = tenantOrDefault(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.domains {
		if tenantOrDefault(d.TenantID) != id {
			continue
		}
		domains++
		if d.State != StateSynced {
			pending++
		}
	}
	for _, a := range r.accounts {
		if r.tenantOfAddressLocked(a.Address) != id {
			continue
		}
		accounts++
		if a.State != StateSynced {
			pending++
		}
	}
	for _, m := range r.sharedMailboxes {
		if r.tenantOfAddressLocked(m.Address) != id {
			continue
		}
		accounts++
	}
	return
}

func (r *Registry) ListDomainsByTenant(id string) []Domain {
	id = tenantOrDefault(id)
	all := r.ListDomains()
	out := make([]Domain, 0)
	for _, d := range all {
		if tenantOrDefault(d.TenantID) == id {
			out = append(out, d)
		}
	}
	return out
}

func (r *Registry) ListAccountsByTenant(id string) []Account {
	id = tenantOrDefault(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Account, 0)
	for _, a := range r.accounts {
		if r.tenantOfAddressLocked(a.Address) == id {
			out = append(out, *a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

func (r *Registry) ListSharedByTenant(id string) []SharedMailbox {
	id = tenantOrDefault(id)
	all := r.ListSharedMailboxes()
	out := make([]SharedMailbox, 0)
	for _, m := range all {
		if r.TenantOfAddress(m.Address) == id {
			out = append(out, m)
		}
	}
	return out
}

func (r *Registry) ListTemplatesByTenant(id string) []MailTemplate {
	id = tenantOrDefault(id)
	all := r.ListTemplates()
	out := make([]MailTemplate, 0)
	for _, t := range all {
		if tenantOrDefault(t.TenantID) == id {
			out = append(out, t)
		}
	}
	return out
}

func (r *Registry) ListWebhooksByTenant(id string) []Webhook {
	id = tenantOrDefault(id)
	all := r.ListWebhooks()
	out := make([]Webhook, 0)
	for _, w := range all {
		if tenantOrDefault(w.TenantID) == id {
			out = append(out, w)
		}
	}
	return out
}

// ListAuditForTenant 返回某租户的留痕，最新在前。
func (r *Registry) ListAuditForTenant(id string, limit int) []Audit {
	id = tenantOrDefault(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Audit, 0)
	for i := len(r.audit) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if tenantOrDefault(r.audit[i].TenantID) == id {
			out = append(out, r.audit[i])
		}
	}
	return out
}

// SetAccountRole 设置账号角色（admin 为租户管理员，空为普通成员）。
func (r *Registry) SetAccountRole(addr, role string) (Account, error) {
	addr = normalizeAccountKey(addr)
	role = strings.ToLower(strings.TrimSpace(role))
	if role != "" && role != "admin" && role != "user" && role != "auditor" {
		return Account{}, ErrNotFound
	}
	if role == "user" {
		role = ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[addr]
	if !ok {
		return Account{}, ErrNotFound
	}
	a.Role = role
	a.UpdatedAt = time.Now().UTC()
	out := *a
	r.saveLocked()
	return out, nil
}

func (r *Registry) CountTenantAdmins(id string) int {
	id = tenantOrDefault(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, a := range r.accounts {
		if a.Role == "admin" && r.tenantOfAddressLocked(a.Address) == id {
			n++
		}
	}
	return n
}

// SignatureFor 返回指定租户的统一签名档。
func (r *Registry) SignatureFor(tenantID string) SignatureConfig {
	tenantID = tenantOrDefault(tenantID)
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.signatures[tenantID]
}

// SetSignatureFor 保存指定租户的统一签名档。
func (r *Registry) SetSignatureFor(tenantID string, in SignatureConfig) SignatureConfig {
	tenantID = tenantOrDefault(tenantID)
	r.mu.Lock()
	defer r.mu.Unlock()
	in.UpdatedAt = time.Now().UTC()
	r.signatures[tenantID] = in
	r.saveLocked()
	return in
}

func (r *Registry) tenantForAuditLocked(e Audit) string {
	target := strings.ToLower(strings.TrimSpace(e.Target))
	if d, ok := r.domains[target]; ok {
		return tenantOrDefault(d.TenantID)
	}
	if strings.Contains(target, "@") {
		if a, ok := r.accounts[target]; ok {
			if d, ok := r.domains[a.Domain]; ok {
				return tenantOrDefault(d.TenantID)
			}
		}
		if m, ok := r.sharedMailboxes[target]; ok {
			return tenantOrDefault(m.TenantID)
		}
		if at := strings.LastIndex(target, "@"); at >= 0 {
			if d, ok := r.domains[target[at+1:]]; ok {
				return tenantOrDefault(d.TenantID)
			}
		}
	}
	if a, ok := r.accounts[normalizeAccountKey(e.Actor)]; ok {
		if d, ok := r.domains[a.Domain]; ok {
			return tenantOrDefault(d.TenantID)
		}
	}
	return defaultTenantID
}
