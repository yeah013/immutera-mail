// 第 9 期：多租户 SaaS 化。租户是域名、账号与租户级配置的隔离边界；
// 平台管理员（部署配置的引擎管理员）可管理全部租户，租户管理员只能操作本租户资源。
package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

const tenantDefaultID = "default"

// adminScope 表示当前操作人的管理范围：Super 为平台管理员，TenantID 非空为租户管理员。
type adminScope struct {
	Actor    string
	Super    bool
	TenantID string
}

func (s *Server) adminScope(actor string) adminScope {
	actor = strings.ToLower(strings.TrimSpace(actor))
	if s.isAdmin(actor) {
		return adminScope{Actor: actor, Super: true, TenantID: tenantDefaultID}
	}
	acct, ok := s.registry.GetAccount(actor)
	if !ok || acct.Disabled || acct.Role != "admin" {
		return adminScope{Actor: actor}
	}
	tid := s.registry.TenantOfActor(actor)
	if t, ok := s.registry.GetTenant(tid); !ok || t.Status != "active" {
		return adminScope{Actor: actor}
	}
	return adminScope{Actor: actor, TenantID: tid}
}

func (s *Server) canAdmin(actor string) bool {
	sc := s.adminScope(actor)
	return sc.Super || sc.TenantID != ""
}

// requireSuperAdmin 仅允许平台管理员执行（跨租户或引擎级操作）。
func (s *Server) requireSuperAdmin(w http.ResponseWriter, actor string) bool {
	if s.isAdmin(actor) {
		return true
	}
	writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅平台管理员可以执行该操作")
	return false
}

func (s *Server) authedSuperAdmin(fn func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, actor string) {
		if !s.requireSuperAdmin(w, actor) {
			return
		}
		fn(w, r, actor)
	})
}

// canManageDomain / canManageAddress 用于资源级租户隔离校验。
func (s *Server) canManageDomain(actor, domain string) bool {
	sc := s.adminScope(actor)
	if sc.Super {
		return true
	}
	return sc.TenantID != "" && s.registry.TenantOfDomain(domain) == sc.TenantID
}

func (s *Server) canManageAddress(actor, addr string) bool {
	sc := s.adminScope(actor)
	if sc.Super {
		return true
	}
	return sc.TenantID != "" && s.registry.TenantOfAddress(addr) == sc.TenantID
}

func (s *Server) denyTenant(w http.ResponseWriter) {
	writeErr(w, http.StatusForbidden, "TENANT_FORBIDDEN", "无权访问其他租户的资源")
}

// tenantActive 判断账号所属租户是否处于启用状态；平台管理员不受租户状态限制。
func (s *Server) tenantActive(addr string) bool {
	if s.isAdmin(addr) {
		return true
	}
	tid := s.registry.TenantOfActor(addr)
	t, ok := s.registry.GetTenant(tid)
	return !ok || t.Status == "active"
}

// sessionInfo 生成登录/会话接口返回的租户上下文。
func (s *Server) sessionInfo(addr string) map[string]any {
	addr = strings.ToLower(strings.TrimSpace(addr))
	super := s.isAdmin(addr)
	out := map[string]any{
		"is_admin":        false,
		"is_super_admin":  super,
		"is_tenant_admin": false,
		"is_auditor":      false,
		"tenant_id":       "platform",
		"tenant_name":     "平台管理",
	}
	if super {
		out["is_admin"] = true
		return out
	}
	tid := s.registry.TenantOfActor(addr)
	name := tid
	if t, ok := s.registry.GetTenant(tid); ok {
		name = t.Name
	}
	acct, _ := s.registry.GetAccount(addr)
	ta := acct.Role == "admin"
	out["tenant_id"] = tid
	out["tenant_name"] = name
	out["is_tenant_admin"] = ta
	out["is_admin"] = ta
	out["is_auditor"] = !ta && acct.Role == "auditor"
	return out
}

func planDefaults(plan string) (maxDomains, maxAccounts int, maxStorage int64) {
	switch strings.ToLower(strings.TrimSpace(plan)) {
	case "business":
		return 5, 50, 100 << 30
	case "enterprise":
		return 0, 0, 0
	default: // starter
		return 1, 5, 10 << 30
	}
}

func (s *Server) checkTenantDomainQuota(w http.ResponseWriter, tid string) bool {
	t, ok := s.registry.GetTenant(tid)
	if !ok {
		writeErr(w, http.StatusBadRequest, "TENANT_NOT_FOUND", "所属租户不存在")
		return false
	}
	if t.Status != "active" {
		writeErr(w, http.StatusForbidden, "TENANT_SUSPENDED", "租户已被停用，无法新增资源")
		return false
	}
	if t.MaxDomains > 0 {
		u := s.registry.TenantUsage(tid)
		if u.Domains >= t.MaxDomains {
			writeErr(w, http.StatusConflict, "TENANT_QUOTA", "已达到租户域名数量上限，请在租户设置中升级配额")
			return false
		}
	}
	return true
}

func (s *Server) checkTenantAccountQuota(w http.ResponseWriter, tid string, addStorage int64) bool {
	t, ok := s.registry.GetTenant(tid)
	if !ok {
		writeErr(w, http.StatusBadRequest, "TENANT_NOT_FOUND", "所属租户不存在")
		return false
	}
	if t.Status != "active" {
		writeErr(w, http.StatusForbidden, "TENANT_SUSPENDED", "租户已被停用，无法新增资源")
		return false
	}
	u := s.registry.TenantUsage(tid)
	if t.MaxAccounts > 0 && u.Accounts+u.SharedMailboxes >= t.MaxAccounts {
		writeErr(w, http.StatusConflict, "TENANT_QUOTA", "已达到租户账号数量上限，请在租户设置中升级配额")
		return false
	}
	if t.MaxStorageBytes > 0 && addStorage > 0 && u.StorageBytes+addStorage > t.MaxStorageBytes {
		writeErr(w, http.StatusConflict, "TENANT_QUOTA", "已达到租户总存储配额上限，请在租户设置中升级配额")
		return false
	}
	return true
}

func (s *Server) checkTenantStorageQuota(w http.ResponseWriter, tid string, extra int64) bool {
	t, ok := s.registry.GetTenant(tid)
	if !ok {
		return true
	}
	if t.MaxStorageBytes > 0 && extra > 0 {
		u := s.registry.TenantUsage(tid)
		if u.StorageBytes+extra > t.MaxStorageBytes {
			writeErr(w, http.StatusConflict, "TENANT_QUOTA", "已达到租户总存储配额上限，请在租户设置中升级配额")
			return false
		}
	}
	return true
}

// ---------- 平台管理员：租户管理 API ----------

type tenantCreateReq struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Slug             string `json:"slug"`
	Plan             string `json:"plan"`
	OwnerEmail       string `json:"owner_email"`
	PrimaryDomain    string `json:"primary_domain"`
	DKIMSelector     string `json:"dkim_selector"`
	AdminEmail       string `json:"admin_email"`
	AdminPassword    string `json:"admin_password"`
	AdminDisplayName string `json:"admin_display_name"`
	MaxDomains       int    `json:"max_domains"`
	MaxAccounts      int    `json:"max_accounts"`
	MaxStorageBytes  int64  `json:"max_storage_bytes"`
	SkipEngine       bool   `json:"skip_engine"`
}

type tenantPatchReq struct {
	Name            *string `json:"name"`
	Status          *string `json:"status"`
	Plan            *string `json:"plan"`
	OwnerEmail      *string `json:"owner_email"`
	MaxDomains      *int    `json:"max_domains"`
	MaxAccounts     *int    `json:"max_accounts"`
	MaxStorageBytes *int64  `json:"max_storage_bytes"`
}

var tenantSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$`)

func tenantView(s *Server, t store.Tenant, withUsage bool) map[string]any {
	out := map[string]any{
		"id": t.ID, "name": t.Name, "slug": t.Slug, "status": t.Status, "plan": t.Plan,
		"owner_email": t.OwnerEmail, "max_domains": t.MaxDomains, "max_accounts": t.MaxAccounts,
		"max_storage_bytes": t.MaxStorageBytes, "created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
	}
	if withUsage {
		u := s.registry.TenantUsage(t.ID)
		out["usage"] = u
		out["admin_count"] = s.registry.CountTenantAdmins(t.ID)
	}
	return out
}

func (s *Server) handleTenantList(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireSuperAdmin(w, actor) {
		return
	}
	list := s.registry.ListTenants()
	items := make([]map[string]any, 0, len(list))
	for _, t := range list {
		items = append(items, tenantView(s, t, true))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleTenantGet(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireSuperAdmin(w, actor) {
		return
	}
	t, ok := s.registry.GetTenant(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "租户不存在")
		return
	}
	writeJSON(w, http.StatusOK, tenantView(s, t, true))
}

// registerTenantDomain 在租户下登记域名：写本地登记簿并尽力同步到引擎。
func (s *Server) registerTenantDomain(r *http.Request, actor, tid, rawName, selector string, skipEngine bool) (store.Domain, error) {
	name, err := validate.Domain(rawName)
	if err != nil {
		return store.Domain{}, err
	}
	if _, ok := s.registry.GetDomain(name); ok {
		return store.Domain{}, store.ErrExists
	}
	if t, ok := s.registry.GetTenant(tid); !ok || t.Status != "active" {
		return store.Domain{}, errors.New("租户不存在或已停用")
	} else if t.MaxDomains > 0 && s.registry.TenantUsage(tid).Domains >= t.MaxDomains {
		return store.Domain{}, errors.New("已达到租户域名数量上限")
	}
	if strings.TrimSpace(selector) == "" {
		selector = "im"
	}
	item, err := s.registry.UpsertDomain(store.Domain{
		Name: name, TenantID: tid, DKIMSelector: selector, State: store.StatePending,
	})
	if err != nil {
		return store.Domain{}, err
	}
	if skipEngine {
		s.registry.AppendAudit(store.Audit{
			TenantID: tid, Actor: actor, Action: "domain.register", Target: name, Result: "pending",
			Detail: "租户开通：跳过引擎推送",
		})
		return item, nil
	}
	if err := s.admin.CreateDomain(r.Context(), name); err != nil {
		item, _ = s.registry.UpsertDomain(store.Domain{Name: name, TenantID: tid, State: store.StateFailed, LastError: describe(err)})
		s.registry.AppendAudit(store.Audit{
			TenantID: tid, Actor: actor, Action: "domain.register", Target: name, Result: "failed", Detail: describe(err),
		})
		return item, nil
	}
	item, _ = s.registry.UpsertDomain(store.Domain{Name: name, TenantID: tid, State: store.StateSynced, LastError: ""})
	s.registry.AppendAudit(store.Audit{
		TenantID: tid, Actor: actor, Action: "domain.register", Target: name, Result: "synced",
	})
	return item, nil
}

// registerTenantAccount 在租户下创建账号；Role=admin 时成为租户管理员。
func (s *Server) registerTenantAccount(r *http.Request, actor, tid string, in accountCreateReq, role string, skipEngine bool) (store.Account, error) {
	addr, err := validate.Address(in.Address)
	if err != nil {
		return store.Account{}, err
	}
	if err := validate.Password(in.Password); err != nil {
		return store.Account{}, err
	}
	name, err := validate.DisplayName(in.DisplayName)
	if err != nil {
		return store.Account{}, err
	}
	at := strings.LastIndex(addr, "@")
	if at < 0 || s.registry.TenantOfDomain(addr[at+1:]) != tid {
		return store.Account{}, errors.New("邮箱地址必须属于当前租户的域名")
	}
	quota := in.QuotaBytes
	if quota == 0 {
		quota = defaultQuota
	}
	if err := validate.QuotaBytes(quota); err != nil {
		return store.Account{}, err
	}
	if _, ok := s.registry.GetAccount(addr); ok {
		return store.Account{}, store.ErrExists
	}
	if _, ok := s.registry.GetSharedMailbox(addr); ok {
		return store.Account{}, store.ErrExists
	}
	t, _ := s.registry.GetTenant(tid)
	u := s.registry.TenantUsage(tid)
	if t.MaxAccounts > 0 && u.Accounts+u.SharedMailboxes >= t.MaxAccounts {
		return store.Account{}, errors.New("已达到租户账号数量上限")
	}
	if t.MaxStorageBytes > 0 && u.StorageBytes+quota > t.MaxStorageBytes {
		return store.Account{}, errors.New("已达到租户总存储配额上限")
	}
	item, err := s.registry.UpsertAccount(store.Account{
		Address: addr, DisplayName: name, QuotaBytes: quota, Role: role, State: store.StatePending,
	})
	if err != nil {
		return store.Account{}, err
	}
	if skipEngine {
		s.registry.AppendAudit(store.Audit{
			TenantID: tid, Actor: actor, Action: "account.create", Target: addr, Result: "pending",
			Detail: "租户开通：跳过引擎推送",
		})
		return item, nil
	}
	if err := s.admin.CreateAccount(r.Context(), addr, name, in.Password, quota); err != nil {
		item, _ = s.registry.UpsertAccount(store.Account{
			Address: addr, DisplayName: name, QuotaBytes: quota, Role: role,
			State: store.StateFailed, LastError: describe(err),
		})
		s.registry.AppendAudit(store.Audit{
			TenantID: tid, Actor: actor, Action: "account.create", Target: addr, Result: "failed", Detail: describe(err),
		})
		return item, nil
	}
	item, _ = s.registry.UpsertAccount(store.Account{
		Address: addr, DisplayName: name, QuotaBytes: quota, Role: role,
		State: store.StateSynced, LastError: "",
	})
	_ = s.storeGatewayCredentials(addr, in.Password)
	s.registry.AppendAudit(store.Audit{
		TenantID: tid, Actor: actor, Action: "account.create", Target: addr, Result: "synced",
	})
	return item, nil
}

func (s *Server) handleTenantCreate(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireSuperAdmin(w, actor) {
		return
	}
	var in tenantCreateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 80 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "租户名称不能为空且不超过 80 个字符")
		return
	}
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug == "" {
		slug = strings.ToLower(strings.TrimSpace(in.ID))
	}
	if !tenantSlugRe.MatchString(slug) {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "租户标识需为 3–32 位小写字母、数字或连字符，且以字母数字开头结尾")
		return
	}
	if _, ok := s.registry.GetTenant(slug); ok {
		writeErr(w, http.StatusConflict, "ALREADY_EXISTS", "租户标识已存在")
		return
	}
	plan := strings.ToLower(strings.TrimSpace(in.Plan))
	if plan == "" {
		plan = "starter"
	}
	if plan != "starter" && plan != "business" && plan != "enterprise" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "套餐仅支持 starter / business / enterprise")
		return
	}
	defDomains, defAccounts, defStorage := planDefaults(plan)
	if in.MaxDomains < 0 || in.MaxAccounts < 0 || in.MaxStorageBytes < 0 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "配额不能为负数")
		return
	}
	if in.MaxDomains == 0 && plan != "enterprise" {
		in.MaxDomains = defDomains
	}
	if in.MaxAccounts == 0 && plan != "enterprise" {
		in.MaxAccounts = defAccounts
	}
	if in.MaxStorageBytes == 0 && plan != "enterprise" {
		in.MaxStorageBytes = defStorage
	}
	ownerEmail := strings.ToLower(strings.TrimSpace(in.OwnerEmail))
	if ownerEmail == "" {
		ownerEmail = strings.ToLower(strings.TrimSpace(in.AdminEmail))
	}
	if ownerEmail != "" {
		if _, err := validate.Address(ownerEmail); err != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "租户负责人邮箱格式不正确")
			return
		}
	}

	providingDomain := strings.TrimSpace(in.PrimaryDomain) != ""
	providingAdmin := strings.TrimSpace(in.AdminEmail) != ""
	if providingDomain != providingAdmin {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "同时开通域名与管理员账号时，需要同时填写主域名与管理员邮箱")
		return
	}
	if providingAdmin {
		adminAddr, err := validate.Address(in.AdminEmail)
		if err != nil {
			apiError(w, err)
			return
		}
		if err := validate.Password(in.AdminPassword); err != nil {
			apiError(w, err)
			return
		}
		domainName, err := validate.Domain(in.PrimaryDomain)
		if err != nil {
			apiError(w, err)
			return
		}
		if !strings.HasSuffix(adminAddr, "@"+domainName) {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "管理员邮箱必须属于主域名")
			return
		}
		if _, ok := s.registry.GetDomain(domainName); ok {
			writeErr(w, http.StatusConflict, "ALREADY_EXISTS", "主域名已被其他租户登记")
			return
		}
		if _, ok := s.registry.GetAccount(adminAddr); ok {
			writeErr(w, http.StatusConflict, "ALREADY_EXISTS", "管理员邮箱已存在")
			return
		}
	}

	saved, err := s.registry.UpsertTenant(store.Tenant{
		ID: slug, Name: in.Name, Slug: slug, Status: "active", Plan: plan, OwnerEmail: ownerEmail,
		MaxDomains: in.MaxDomains, MaxAccounts: in.MaxAccounts, MaxStorageBytes: in.MaxStorageBytes,
	})
	if err != nil {
		apiError(w, err)
		return
	}
	resp := map[string]any{"tenant": tenantView(s, saved, true)}
	s.registry.AppendAudit(store.Audit{
		TenantID: saved.ID, Actor: actor, Action: "tenant.create", Target: saved.ID, Result: "ok",
		Detail: saved.Name + " · " + saved.Plan,
	})
	if providingAdmin {
		dom, err := s.registerTenantDomain(r, actor, saved.ID, in.PrimaryDomain, in.DKIMSelector, in.SkipEngine)
		if err != nil {
			writeJSON(w, http.StatusCreated, map[string]any{
				"tenant": tenantView(s, saved, true), "domain_error": err.Error(),
			})
			return
		}
		resp["domain"] = dom
		name := strings.TrimSpace(in.AdminDisplayName)
		if name == "" {
			name = adminLocalPart(in.AdminEmail)
		}
		acct, err := s.registerTenantAccount(r, actor, saved.ID, accountCreateReq{
			Address: in.AdminEmail, DisplayName: name, Password: in.AdminPassword, SkipEngine: in.SkipEngine,
		}, "admin", in.SkipEngine)
		if err != nil {
			resp["admin_error"] = err.Error()
		} else {
			resp["admin"] = acct
		}
		resp["tenant"] = tenantView(s, saved, true)
	}
	writeJSON(w, http.StatusCreated, resp)
}

func adminLocalPart(addr string) string {
	addr = strings.TrimSpace(addr)
	if at := strings.Index(addr, "@"); at > 0 {
		return addr[:at]
	}
	return addr
}

func (s *Server) handleTenantPatch(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireSuperAdmin(w, actor) {
		return
	}
	cur, ok := s.registry.GetTenant(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "租户不存在")
		return
	}
	var in tenantPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	next := cur
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || len([]rune(name)) > 80 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "租户名称不能为空且不超过 80 个字符")
			return
		}
		next.Name = name
	}
	if in.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*in.Status))
		if st != "active" && st != "suspended" {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "租户状态仅支持 active / suspended")
			return
		}
		next.Status = st
	}
	if in.Plan != nil {
		p := strings.ToLower(strings.TrimSpace(*in.Plan))
		if p != "starter" && p != "business" && p != "enterprise" {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "套餐仅支持 starter / business / enterprise")
			return
		}
		next.Plan = p
	}
	if in.OwnerEmail != nil {
		email := strings.ToLower(strings.TrimSpace(*in.OwnerEmail))
		if email != "" {
			if _, err := validate.Address(email); err != nil {
				writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "负责人邮箱格式不正确")
				return
			}
		}
		next.OwnerEmail = email
	}
	if in.MaxDomains != nil {
		if *in.MaxDomains < 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "域名配额不能为负数")
			return
		}
		next.MaxDomains = *in.MaxDomains
	}
	if in.MaxAccounts != nil {
		if *in.MaxAccounts < 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "账号配额不能为负数")
			return
		}
		next.MaxAccounts = *in.MaxAccounts
	}
	if in.MaxStorageBytes != nil {
		if *in.MaxStorageBytes < 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "存储配额不能为负数")
			return
		}
		next.MaxStorageBytes = *in.MaxStorageBytes
	}
	saved, err := s.registry.UpsertTenant(next)
	if err != nil {
		apiError(w, err)
		return
	}
	detail := "更新租户配置"
	if cur.Status != saved.Status {
		detail = "状态 " + cur.Status + " → " + saved.Status
		if saved.Status == "suspended" {
			for _, a := range s.registry.ListAccountsByTenant(saved.ID) {
				s.registry.RevokeSessions(a.Address)
			}
		}
	}
	s.registry.AppendAudit(store.Audit{
		TenantID: saved.ID, Actor: actor, Action: "tenant.update", Target: saved.ID, Result: "ok", Detail: detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tenant": tenantView(s, saved, true)})
}

func (s *Server) handleTenantDelete(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireSuperAdmin(w, actor) {
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	cur, ok := s.registry.GetTenant(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "租户不存在")
		return
	}
	if err := s.registry.DeleteTenant(id); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		TenantID: id, Actor: actor, Action: "tenant.delete", Target: id, Result: "ok", Detail: cur.Name,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// cleanupContext 供租户资源清理辅助函数使用。
func cleanupContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 15*time.Second)
}

var _ = jmap.ErrNoEngine
