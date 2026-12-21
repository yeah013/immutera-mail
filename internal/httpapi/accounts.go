// 账号管理接口：在已登记的域名下开设邮箱、调整容量、别名、状态与外发限额。
// 与域名一致：本地先登记，再推送引擎；推送失败留下待同步标记。

package httpapi

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

// defaultQuota 是未指定容量时的默认值：5 GiB。
const defaultQuota = int64(5) << 30

type accountCreateReq struct {
	Address     string `json:"address"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
	QuotaBytes  int64  `json:"quota_bytes"`
	Department  string `json:"department"`
	Role        string `json:"role"`
	SkipEngine  bool   `json:"skip_engine"`
}

type accountPatchReq struct {
	DisplayName    *string   `json:"display_name"`
	QuotaBytes     *int64    `json:"quota_bytes"`
	Disabled       *bool     `json:"disabled"`
	Aliases        *[]string `json:"aliases"`
	DailySendLimit *int      `json:"daily_send_limit"`
	MaxRecipients  *int      `json:"max_recipients"`
	Department     *string   `json:"department"`
	Role           *string   `json:"role"`
}

// handleAccountList 返回账号列表，可按 domain 查询参数过滤。
func (s *Server) handleAccountList(w http.ResponseWriter, r *http.Request, actor string) {
	domain := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("domain")))
	if domain != "" {
		if _, err := validate.Domain(domain); err != nil {
			apiError(w, err)
			return
		}
	}
	sc := s.adminScope(actor)
	all := s.registry.ListAccounts(domain)
	items := make([]store.Account, 0, len(all))
	for _, a := range all {
		if sc.Super || s.registry.TenantOfDomain(a.Domain) == sc.TenantID {
			items = append(items, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleAccountCreate 开设账号：校验域名归属、口令强度与容量边界。
func (s *Server) handleAccountCreate(w http.ResponseWriter, r *http.Request, actor string) {
	var in accountCreateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	addr, err := validate.Address(in.Address)
	if err != nil {
		apiError(w, err)
		return
	}
	if err := validate.Password(in.Password); err != nil {
		apiError(w, err)
		return
	}
	name, err := validate.DisplayName(in.DisplayName)
	if err != nil {
		apiError(w, err)
		return
	}
	quota := in.QuotaBytes
	if quota == 0 {
		quota = defaultQuota
	}
	if err := validate.QuotaBytes(quota); err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetAccount(addr); ok {
		apiError(w, store.ErrExists)
		return
	}
	if _, ok := s.registry.GetSharedMailbox(addr); ok {
		apiError(w, store.ErrExists)
		return
	}
	at := strings.LastIndex(addr, "@")
	dom, ok := s.registry.GetDomain(addr[at+1:])
	if !ok {
		apiError(w, store.ErrDomainMissing)
		return
	}
	if !s.canManageDomain(actor, dom.Name) {
		s.denyTenant(w)
		return
	}
	tid := s.registry.TenantOfDomain(dom.Name)
	if !s.checkTenantAccountQuota(w, tid, quota) {
		return
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	if role != "" && role != "admin" && role != "user" && role != "auditor" {
		apiError(w, &validate.FieldError{Field: "role", Message: "角色仅支持 admin、auditor 或 user"})
		return
	}
	if role == "user" {
		role = ""
	}
	department := ""
	if strings.TrimSpace(in.Department) != "" {
		d, ok := s.registry.GetDepartment(in.Department)
		if !ok {
			apiError(w, &validate.FieldError{Field: "department", Message: "所属部门不存在，请先在部门管理中创建"})
			return
		}
		department = d.Name
	}

	item, err := s.registry.UpsertAccount(store.Account{
		Address:     addr,
		DisplayName: name,
		QuotaBytes:  quota,
		Role:        role,
		Department:  department,
		State:       store.StatePending,
	})
	if err != nil {
		apiError(w, err)
		return
	}

	if in.SkipEngine {
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "account.create", Target: addr, Result: "pending",
			Detail: "跳过了引擎推送",
		})
		writeJSON(w, http.StatusCreated, item)
		return
	}

	if err := s.admin.CreateAccount(r.Context(), addr, name, in.Password, quota); err != nil {
		item, _ = s.registry.UpsertAccount(store.Account{
			Address: addr, DisplayName: name, QuotaBytes: quota, Role: role, Department: department,
			State: store.StateFailed, LastError: describe(err),
		})
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "account.create", Target: addr, Result: "failed",
			Detail: describe(err),
		})
		writeJSON(w, http.StatusAccepted, item)
		return
	}

	item, _ = s.registry.UpsertAccount(store.Account{
		Address: addr, DisplayName: name, QuotaBytes: quota, Role: role, Department: department,
		State: store.StateSynced, LastError: "",
	})
	_ = s.storeGatewayCredentials(addr, in.Password)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.create", Target: addr, Result: "synced",
	})
	s.syncDepartmentBestEffort(r.Context(), department)
	writeJSON(w, http.StatusCreated, item)
}

// handleAccountPatch 调整显示名、容量、停用状态、别名与外发风控限额。
func (s *Server) handleAccountPatch(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, err := validate.Address(addr); err != nil {
		apiError(w, err)
		return
	}
	cur, ok := s.registry.GetAccount(addr)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	var in accountPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}

	patch := map[string]any{}
	changed := false
	wasForwarded := cur.ForwardTo != ""
	oldDepartment := cur.Department
	if in.DisplayName != nil {
		name, err := validate.DisplayName(*in.DisplayName)
		if err != nil {
			apiError(w, err)
			return
		}
		cur.DisplayName = name
		patch["description"] = name
		changed = true
	}
	if in.QuotaBytes != nil {
		if err := validate.QuotaBytes(*in.QuotaBytes); err != nil {
			apiError(w, err)
			return
		}
		if *in.QuotaBytes > cur.QuotaBytes {
			if !s.checkTenantStorageQuota(w, s.registry.TenantOfActor(addr), *in.QuotaBytes-cur.QuotaBytes) {
				return
			}
		}
		cur.QuotaBytes = *in.QuotaBytes
		patch["quotas"] = map[string]any{"maxDiskQuota": *in.QuotaBytes}
		changed = true
	}
	if in.Disabled != nil {
		cur.Disabled = *in.Disabled
		if *in.Disabled {
			patch["permissions"] = map[string]any{
				"@type":              "Merge",
				"enabledPermissions": map[string]any{},
				"disabledPermissions": map[string]any{
					"authenticate":          true,
					"authenticateWithAlias": true,
					"emailSend":             true,
					"emailReceive":          true,
				},
			}
		} else {
			// 重新启用时清掉离职交接遗留的转发标记，避免界面状态不一致。
			cur.ForwardTo = ""
			cur.ForwardRuleID = ""
			patch["permissions"] = map[string]any{"@type": "Inherit"}
		}
		changed = true
	}
	aliasesChanged := false
	if in.Aliases != nil {
		clean, err := s.normalizeAliases(addr, *in.Aliases)
		if err != nil {
			apiError(w, err)
			return
		}
		cur.Aliases = clean
		aliasesChanged = true
		changed = true
	}
	throttleChanged := false
	if in.DailySendLimit != nil {
		n := *in.DailySendLimit
		if n < 0 || n > 100000 {
			apiError(w, &validate.FieldError{Field: "daily_send_limit", Message: "单日外发上限需在 0–100000 之间（0 表示不限）"})
			return
		}
		cur.DailySendLimit = n
		throttleChanged = true
		changed = true
	}
	if in.MaxRecipients != nil {
		n := *in.MaxRecipients
		if n < 0 || n > 1000 {
			apiError(w, &validate.FieldError{Field: "max_recipients", Message: "单封收件人上限需在 0–1000 之间（0 表示默认 100）"})
			return
		}
		cur.MaxRecipients = n
		changed = true
	}
	if in.Department != nil {
		dept := strings.TrimSpace(*in.Department)
		if dept == "" {
			cur.Department = ""
		} else {
			d, ok := s.registry.GetDepartment(dept)
			if !ok {
				apiError(w, &validate.FieldError{Field: "department", Message: "所属部门不存在，请先在部门管理中创建"})
				return
			}
			cur.Department = d.Name
		}
		changed = true
	}
	roleChanged := false
	newRole := cur.Role
	if in.Role != nil {
		r := strings.ToLower(strings.TrimSpace(*in.Role))
		if r != "" && r != "admin" && r != "user" && r != "auditor" {
			apiError(w, &validate.FieldError{Field: "role", Message: "角色仅支持 admin、auditor 或 user"})
			return
		}
		if r == "user" {
			r = ""
		}
		if r != cur.Role {
			if cur.Role == "admin" && r != "admin" && s.registry.CountTenantAdmins(s.registry.TenantOfActor(addr)) <= 1 {
				writeErr(w, http.StatusBadRequest, "LAST_TENANT_ADMIN", "租户至少需要保留一名管理员")
				return
			}
			newRole = r
			roleChanged = true
			changed = true
		}
	}
	if !changed {
		writeJSON(w, http.StatusOK, cur)
		return
	}

	// 引擎侧先落地：基础字段、别名列表、外发限速规则。
	if in.Disabled != nil && !*in.Disabled && wasForwarded {
		// 直接启用交接中的账号时，顺手清掉引擎里的离职转发规则，避免"已启用却仍在转发"。
		if err := s.admin.DeleteForwardRules(r.Context(), addr); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			s.accountPatchFailed(w, actor, addr, err)
			return
		}
	}
	if len(patch) > 0 {
		if err := s.admin.UpdateAccount(r.Context(), addr, patch); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			s.accountPatchFailed(w, actor, addr, err)
			return
		}
	}
	if aliasesChanged {
		if err := s.admin.SetAccountAliases(r.Context(), addr, cur.Aliases); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			s.accountPatchFailed(w, actor, addr, err)
			return
		}
	}
	if throttleChanged {
		if err := s.admin.SyncAccountThrottle(r.Context(), addr, cur.DailySendLimit); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			s.accountPatchFailed(w, actor, addr, err)
			return
		}
	}

	if in.Disabled != nil && *in.Disabled {
		// 停用即刻让网关网页会话失效，避免旧 Cookie 继续访问。
		s.registry.RevokeSessions(addr)
		s.creds.Delete(addr)
	}
	cur.State = store.StateSynced
	cur.LastError = ""
	out, err := s.registry.UpsertAccount(cur)
	if err != nil {
		apiError(w, err)
		return
	}
	if roleChanged {
		if out, err = s.registry.SetAccountRole(addr, newRole); err != nil {
			apiError(w, err)
			return
		}
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.update", Target: addr, Result: "synced",
	})
	if out.Department != "" {
		s.syncDepartmentBestEffort(r.Context(), out.Department)
	}
	if oldDepartment != "" && !strings.EqualFold(oldDepartment, out.Department) {
		s.syncDepartmentBestEffort(r.Context(), oldDepartment)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) accountPatchFailed(w http.ResponseWriter, actor, addr string, err error) {
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.update", Target: addr, Result: "failed",
		Detail: describe(err),
	})
	apiError(w, err)
}

// normalizeAliases 校验并去重账号别名，确保别名属于已登记域名且不等于主地址。
func (s *Server) normalizeAliases(primary string, raw []string) ([]string, error) {
	if len(raw) > 20 {
		return nil, &validate.FieldError{Field: "aliases", Message: "单个账号最多设置 20 个别名"}
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		addr, err := validate.Address(item)
		if err != nil {
			return nil, err
		}
		if addr == primary {
			return nil, &validate.FieldError{Field: "aliases", Message: "别名不能与主邮箱地址相同"}
		}
		at := strings.LastIndex(addr, "@")
		domain := addr[at+1:]
		if _, ok := s.registry.GetDomain(domain); !ok {
			return nil, &validate.FieldError{Field: "aliases", Message: "别名所属域名尚未登记：" + domain}
		}
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out, nil
}

type accountOffboardReq struct {
	Successor string `json:"successor"`
	KeepCopy  *bool  `json:"keep_copy"`
}

// handleAccountOffboard 离职交接：冻结登录与外发、保留收信、创建转发规则并踢掉网页会话。
func (s *Server) handleAccountOffboard(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, err := validate.Address(addr); err != nil {
		apiError(w, err)
		return
	}
	if addr == strings.ToLower(strings.TrimSpace(actor)) {
		writeErr(w, http.StatusBadRequest, "SELF_OFFBOARD", "不能将当前登录账号办理离职交接")
		return
	}
	cur, ok := s.registry.GetAccount(addr)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	if cur.ForwardTo != "" {
		writeErr(w, http.StatusConflict, "ALREADY_OFFBOARDED", "该账号已设置转发交接，请先恢复")
		return
	}
	if cur.Disabled {
		writeErr(w, http.StatusConflict, "ACCOUNT_DISABLED", "账号已停用，请先启用后再办理离职交接")
		return
	}
	var in accountOffboardReq
	if !decodeJSON(w, r, &in) {
		return
	}
	successor, err := validate.Address(in.Successor)
	if err != nil {
		apiError(w, err)
		return
	}
	if successor == addr {
		apiError(w, &validate.FieldError{Field: "successor", Message: "接手人不能是账号本人"})
		return
	}
	if s.registry.TenantOfActor(successor) != s.registry.TenantOfActor(addr) {
		apiError(w, &validate.FieldError{Field: "successor", Message: "接手人必须属于同一租户"})
		return
	}
	next, ok := s.registry.GetAccount(successor)
	if !ok {
		apiError(w, &validate.FieldError{Field: "successor", Message: "接手人必须是本系统已开设的正常账号"})
		return
	}
	if next.Disabled || next.ForwardTo != "" {
		apiError(w, &validate.FieldError{Field: "successor", Message: "接手人账号不可用或同样处于离职交接状态"})
		return
	}
	keepCopy := true
	if in.KeepCopy != nil {
		keepCopy = *in.KeepCopy
	}

	// 保持 emailReceive 开启，否则转发规则收不到新邮件；只冻结登录与外发。
	perm := map[string]any{
		"@type":              "Merge",
		"enabledPermissions": map[string]any{},
		"disabledPermissions": map[string]any{
			"authenticate":          true,
			"authenticateWithAlias": true,
			"emailSend":             true,
		},
	}
	if err := s.admin.UpdateAccount(r.Context(), addr, map[string]any{"permissions": perm}); err != nil {
		if errors.Is(err, jmap.ErrNoEngine) {
			// 本地演示模式：无引擎时仅更新登记簿。
		} else {
			s.accountPatchFailed(w, actor, addr, err)
			return
		}
	}
	ruleID, err := s.admin.EnableForwardRule(r.Context(), addr, successor, keepCopy)
	if err != nil && !errors.Is(err, jmap.ErrNoEngine) {
		// 转发规则失败时尽量回滚权限，避免出现"不能登录又没转发"的半成品状态。
		_ = s.admin.UpdateAccount(r.Context(), addr, map[string]any{"permissions": map[string]any{"@type": "Inherit"}})
		s.accountPatchFailed(w, actor, addr, err)
		return
	}
	cur.Disabled = true
	cur.ForwardTo = successor
	cur.ForwardRuleID = ruleID
	cur.State = store.StateSynced
	cur.LastError = ""
	out, err := s.registry.UpsertAccount(cur)
	if err != nil {
		apiError(w, err)
		return
	}
	s.wipeAccountDevices(r.Context(), addr, actor, "离职交接")
	detail := "接手人=" + successor
	if keepCopy {
		detail += "，原邮箱保留副本"
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.offboard", Target: addr, Result: "ok", Detail: detail,
	})
	s.syncDepartmentBestEffort(r.Context(), cur.Department)
	writeJSON(w, http.StatusOK, out)
}

// handleAccountRestore 恢复被停用或离职交接的账号：删除转发规则并恢复引擎权限。
func (s *Server) handleAccountRestore(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, err := validate.Address(addr); err != nil {
		apiError(w, err)
		return
	}
	cur, ok := s.registry.GetAccount(addr)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	if err := s.admin.DeleteForwardRules(r.Context(), addr); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
		s.accountPatchFailed(w, actor, addr, err)
		return
	}
	if err := s.admin.UpdateAccount(r.Context(), addr, map[string]any{"permissions": map[string]any{"@type": "Inherit"}}); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
		s.accountPatchFailed(w, actor, addr, err)
		return
	}
	cur.Disabled = false
	cur.ForwardTo = ""
	cur.ForwardRuleID = ""
	cur.State = store.StateSynced
	cur.LastError = ""
	out, err := s.registry.UpsertAccount(cur)
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.restore", Target: addr, Result: "ok", Detail: "已解除冻结并清除离职转发规则",
	})
	s.syncDepartmentBestEffort(r.Context(), cur.Department)
	writeJSON(w, http.StatusOK, out)
}

type accountPasswordReq struct {
	Password string `json:"password"`
}

// handleAccountPasswordReset 管理员重置账号登录密码；重置后旧网页会话立即失效。
func (s *Server) handleAccountPasswordReset(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, err := validate.Address(addr); err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetAccount(addr); !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	var in accountPasswordReq
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := validate.Password(in.Password); err != nil {
		apiError(w, err)
		return
	}
	if err := s.admin.SetAccountPassword(r.Context(), addr, in.Password); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
		apiError(w, err)
		return
	}
	if err := s.storeGatewayCredentials(addr, in.Password); err != nil {
		log.Printf("[security] 登记网关凭据失败 %s: %v", addr, err)
	}
	if sec, ok := s.registry.GetAccountSecurity(addr); ok && sec.EngineSecret != "" {
		s.syncEngineSecretConsumers(addr, sec.EngineSecret)
	}
	s.registry.RevokeSessions(addr)
	s.creds.Delete(addr)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.password_reset", Target: addr, Result: "ok",
		Detail: "管理员重置登录密码并吊销网页会话",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr})
}

// handleAccountDelete 删除账号：引擎侧先删，再清本地登记。
func (s *Server) handleAccountDelete(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, err := validate.Address(addr); err != nil {
		apiError(w, err)
		return
	}
	cur, ok := s.registry.GetAccount(addr)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	// 清掉可能残留的账号级限速规则，避免引擎里留下无主配置。
	if cur.DailySendLimit > 0 {
		_ = s.admin.SyncAccountThrottle(r.Context(), addr, 0)
	}
	if err := s.admin.DestroyAccount(r.Context(), addr); err != nil {
		if !errors.Is(err, jmap.ErrNoEngine) {
			apiError(w, err)
			return
		}
	}
	s.wipeAccountDevices(r.Context(), addr, actor, "删除账号前回收设备")
	if err := s.registry.DeleteAccount(addr); err != nil {
		apiError(w, err)
		return
	}
	s.registry.DeleteAccountSecurity(addr)
	s.registry.RemoveSharedMember(addr)
	s.registry.DeletePushForAddress(addr)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.delete", Target: addr, Result: "ok",
	})
	if cur.Department != "" {
		s.syncDepartmentBestEffort(r.Context(), cur.Department)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr})
}
