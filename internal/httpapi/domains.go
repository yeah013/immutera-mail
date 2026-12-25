// 域名管理接口：登记、查询、删除与 DNS 记录核对。
// 控制面先写本地登记簿，再尝试推送到引擎；引擎不可达时登记项保留为待同步，
// 由重试接口补齐，避免"引擎抖动即丢失管理员操作"。

package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

// authed 包一层会话校验，并把登录主体传给处理函数用于留痕。
func (s *Server) authed(fn func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := s.actor(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "NO_SESSION", "未登录或会话已过期")
			return
		}
		fn(w, r, actor)
	})
}

// authedAdmin 在会话校验之上要求管理员身份；所有管理接口统一走这里，避免普通账号越权。
func (s *Server) authedAdmin(fn func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, actor string) {
		if !s.requireAdmin(w, actor) {
			return
		}
		fn(w, r, actor)
	})
}

// actor 从 Cookie 中解出登录主体，供留痕与管理接口使用。
func (s *Server) actor(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false
	}
	addr, exp, ok := s.verify(c.Value)
	if !ok || time.Now().After(exp) {
		return "", false
	}
	return addr, true
}

// vaultSecret 优先按当前会话票据取凭据，避免同账号多设备互相覆盖；兼容测试的按地址注入。
func (s *Server) vaultSecret(r *http.Request, address string) (string, bool) {
	// 演示会话不落任何用户凭据，统一使用实例自身的引擎凭据做只读查询。
	if s.isDemoCookie(r) {
		return s.cfg.EnginePass, s.cfg.EnginePass != ""
	}
	if r != nil {
		if c, err := r.Cookie(sessionCookie); err == nil {
			if pwd, ok := s.creds.GetSession(c.Value); ok {
				return pwd, true
			}
		}
	}
	return s.creds.Get(address)
}

// apiError 把内部错误映射为稳定的状态码与错误码，前端据此展示。
func apiError(w http.ResponseWriter, err error) {
	var fe *validate.FieldError
	switch {
	case errors.As(err, &fe):
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": fe.Message,
			"code":  "INVALID_FIELD",
			"field": fe.Field,
		})
	case errors.Is(err, store.ErrExists):
		writeErr(w, http.StatusConflict, "ALREADY_EXISTS", "该记录已存在")
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "记录不存在")
	case errors.Is(err, store.ErrHasAccounts):
		writeErr(w, http.StatusConflict, "DOMAIN_IN_USE", "该域名下仍有账号，请先删除账号")
	case errors.Is(err, store.ErrTenantInUse):
		writeErr(w, http.StatusConflict, "TENANT_IN_USE", "租户下仍有资源，不能删除")
	case errors.Is(err, store.ErrDomainMissing):
		writeErr(w, http.StatusBadRequest, "DOMAIN_MISSING", "所属域名尚未登记")
	case errors.Is(err, jmap.ErrNoEngine):
		writeErr(w, http.StatusServiceUnavailable, "ENGINE_NOT_CONFIGURED", "尚未配置邮件引擎地址")
	case errors.Is(err, jmap.ErrUnreachable):
		writeErr(w, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用")
	case errors.Is(err, jmap.ErrConflict):
		writeErr(w, http.StatusConflict, "ENGINE_REJECTED", "引擎侧已存在同名对象或参数不被接受")
	case errors.Is(err, jmap.ErrRejected):
		writeErr(w, http.StatusBadGateway, "ENGINE_REJECTED", "引擎拒绝该请求，请检查管理员凭据")
	case errors.Is(err, jmap.ErrMailAuth):
		writeErr(w, http.StatusUnauthorized, "MAIL_AUTH_FAILED", "邮箱凭据已失效，请重新登录")
	case errors.Is(err, jmap.ErrNotFoundOnEngine):
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "引擎侧对象不存在或已被删除")
	case errors.Is(err, jmap.ErrNoIdentity):
		writeErr(w, http.StatusBadRequest, "NO_SENDER_IDENTITY", "引擎侧未配置发件身份")
	default:
		log.Printf("[api] %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "服务内部错误")
	}
}

// decodeJSON 读取并解析请求体，限制体积避免拖垮进程。
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return false
	}
	return true
}

// ---------- 域名 ----------

type domainCreateReq struct {
	Name         string `json:"name"`
	TenantID     string `json:"tenant_id"`
	DKIMSelector string `json:"dkim_selector"`
	SkipEngine   bool   `json:"skip_engine"`
}

// handleDomainList 返回全部域名及其同步状态。
func (s *Server) handleDomainList(w http.ResponseWriter, r *http.Request, actor string) {
	sc := s.adminScope(actor)
	all := s.registry.ListDomains()
	items := make([]store.Domain, 0, len(all))
	for _, d := range all {
		if sc.Super || s.registry.TenantOfDomain(d.Name) == sc.TenantID {
			items = append(items, d)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleDomainCreate 登记新域名：先落本地，再尝试推送引擎。
func (s *Server) handleDomainCreate(w http.ResponseWriter, r *http.Request, actor string) {
	var in domainCreateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	name, err := validate.Domain(in.Name)
	if err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetDomain(name); ok {
		apiError(w, store.ErrExists)
		return
	}
	sc := s.adminScope(actor)
	tid := sc.TenantID
	if sc.Super && strings.TrimSpace(in.TenantID) != "" {
		tid = strings.ToLower(strings.TrimSpace(in.TenantID))
	}
	if tid == "" {
		tid = tenantDefaultID
	}
	if !s.checkTenantDomainQuota(w, tid) {
		return
	}
	selector := strings.TrimSpace(in.DKIMSelector)
	if selector == "" {
		selector = "im"
	}

	item, err := s.registry.UpsertDomain(store.Domain{
		Name:         name,
		TenantID:     tid,
		DKIMSelector: selector,
		State:        store.StatePending,
	})
	if err != nil {
		apiError(w, err)
		return
	}

	if in.SkipEngine {
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "domain.register", Target: name, Result: "pending",
			Detail: "跳过了引擎推送",
		})
		writeJSON(w, http.StatusCreated, item)
		return
	}

	if err := s.admin.CreateDomain(r.Context(), name); err != nil {
		item, _ = s.registry.UpsertDomain(store.Domain{
			Name: name, State: store.StateFailed, LastError: describe(err),
		})
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "domain.register", Target: name, Result: "failed",
			Detail: describe(err),
		})
		writeJSON(w, http.StatusAccepted, item)
		return
	}

	item, _ = s.registry.UpsertDomain(store.Domain{
		Name: name, State: store.StateSynced, LastError: "",
	})
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "domain.register", Target: name, Result: "synced",
	})
	writeJSON(w, http.StatusCreated, item)
}

type domainPatchReq struct {
	Description *string   `json:"description"`
	CatchAll    *string   `json:"catch_all"`
	Aliases     *[]string `json:"aliases"`
}

// handleDomainPatch 修改域名说明、全收地址与域名别名，并同步到引擎。
func (s *Server) handleDomainPatch(w http.ResponseWriter, r *http.Request, actor string) {
	name := strings.ToLower(strings.TrimSpace(r.PathValue("name")))
	if _, err := validate.Domain(name); err != nil {
		apiError(w, err)
		return
	}
	cur, ok := s.registry.GetDomain(name)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageDomain(actor, name) {
		s.denyTenant(w)
		return
	}
	var in domainPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	desc, catchAll, aliases := cur.Description, cur.CatchAll, append([]string{}, cur.Aliases...)
	patch := map[string]any{}
	if in.Description != nil {
		desc = strings.TrimSpace(*in.Description)
		if len([]rune(desc)) > 200 {
			apiError(w, &validate.FieldError{Field: "description", Message: "域名说明不能超过 200 个字符"})
			return
		}
		if desc == "" {
			// 引擎的 Text 字段不接受空字符串，清空需提交 null。
			patch["description"] = nil
		} else {
			patch["description"] = desc
		}
	}
	if in.CatchAll != nil {
		raw := strings.ToLower(strings.TrimSpace(*in.CatchAll))
		if raw == "" {
			catchAll = ""
			patch["catchAllAddress"] = nil
		} else {
			addr, err := validate.Address(raw)
			if err != nil {
				apiError(w, err)
				return
			}
			if !strings.HasSuffix(addr, "@"+name) {
				apiError(w, &validate.FieldError{Field: "catch_all", Message: "全收地址必须属于当前域名"})
				return
			}
			catchAll = addr
			patch["catchAllAddress"] = addr
		}
	}
	if in.Aliases != nil {
		clean := make([]string, 0, len(*in.Aliases))
		seen := make(map[string]bool)
		for _, raw := range *in.Aliases {
			a, err := validate.Domain(raw)
			if err != nil {
				apiError(w, err)
				return
			}
			if a == name {
				apiError(w, &validate.FieldError{Field: "aliases", Message: "域名别名不能与主域名相同"})
				return
			}
			if !seen[a] {
				seen[a] = true
				clean = append(clean, a)
			}
		}
		if len(clean) > 50 {
			apiError(w, &validate.FieldError{Field: "aliases", Message: "域名别名最多 50 个"})
			return
		}
		aliases = clean
		m := make(map[string]any, len(clean))
		for _, a := range clean {
			m[a] = true
		}
		patch["aliases"] = m
	}
	if len(patch) > 0 {
		if err := s.admin.UpdateDomain(r.Context(), name, patch); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			apiError(w, err)
			return
		}
	}
	out, err := s.registry.SetDomainMeta(name, desc, catchAll, aliases)
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "domain.update", Target: name, Result: "ok"})
	writeJSON(w, http.StatusOK, out)
}

// handleDomainDelete 删除域名：引擎删除成功后才移除本地登记。
func (s *Server) handleDomainDelete(w http.ResponseWriter, r *http.Request, actor string) {
	name := strings.ToLower(strings.TrimSpace(r.PathValue("name")))
	if _, err := validate.Domain(name); err != nil {
		apiError(w, err)
		return
	}
	item, ok := s.registry.GetDomain(name)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageDomain(actor, name) {
		s.denyTenant(w)
		return
	}
	if err := s.admin.DestroyDomain(r.Context(), name); err != nil {
		if !errors.Is(err, jmap.ErrNoEngine) {
			apiError(w, err)
			return
		}
	}
	if err := s.registry.DeleteDomain(name); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "domain.delete", Target: item.Name, Result: "ok",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name})
}

// handleDomainVerify 返回该域名应配置的 DNS 记录，供管理员核对。
// DKIM 公钥实时从邮件引擎读取，避免让管理员手工“导出后填入”。
func (s *Server) handleDomainVerify(w http.ResponseWriter, r *http.Request, actor string) {
	name := strings.ToLower(strings.TrimSpace(r.PathValue("name")))
	item, ok := s.registry.GetDomain(name)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if !s.canManageDomain(actor, name) {
		s.denyTenant(w)
		return
	}
	records := []map[string]string{
		{
			"type": "MX", "host": "@",
			"priority": "10", "target": "mail." + name, "value": "10 mail." + name,
			"note": "Cloudflare 等域名服务商需分开填写：优先级填 10，邮件服务器只填 mail." + name + "（不要带 10 和空格）",
		},
		{"type": "TXT", "host": "@", "value": "v=spf1 mx ~all", "note": "声明允许代发的主机"},
	}
	dkimErrMsg := ""
	dkimSelectors := []string{}
	dkims, err := s.admin.DKIMRecords(r.Context(), name)
	if err != nil {
		dkimErrMsg = describe(err)
	} else {
		for _, dk := range dkims {
			dkimSelectors = append(dkimSelectors, dk.Selector)
			records = append(records, map[string]string{
				"type":  "TXT",
				"host":  dk.Selector + "._domainkey",
				"value": dk.TXTValue(),
				"note":  "DKIM 公钥（已从邮件引擎自动读取，" + strings.ToUpper(dk.KeyType) + "），整条复制到 DNS 即可",
			})
		}
		if len(dkims) == 0 {
			dkimErrMsg = "引擎中尚未生成 DKIM 密钥，请先同步域名后重试"
		}
	}
	if dkimErrMsg != "" {
		selector := item.DKIMSelector
		if selector == "" {
			selector = "im"
		}
		records = append(records, map[string]string{
			"type":  "TXT",
			"host":  selector + "._domainkey",
			"value": "<暂未读取到 DKIM 公钥，请稍后重试>",
			"note":  "无法从邮件引擎读取 DKIM 公钥：" + dkimErrMsg,
		})
	}
	records = append(records, map[string]string{
		"type": "TXT", "host": "_dmarc", "value": "v=DMARC1; p=quarantine; rua=mailto:postmaster@" + name, "note": "聚合报告投递地址",
	})
	resp := map[string]any{
		"name":          name,
		"dkim_selector": item.DKIMSelector,
		"records":       records,
	}
	if len(dkimSelectors) > 0 {
		resp["dkim_selectors"] = dkimSelectors
	}
	if dkimErrMsg != "" {
		resp["dkim_error"] = dkimErrMsg
	}
	writeJSON(w, http.StatusOK, resp)
}

// describe 把错误压成一句可展示的说明，避免把栈信息透给前端。
func describe(err error) string {
	switch {
	case errors.Is(err, jmap.ErrNoEngine):
		return "未配置引擎地址"
	case errors.Is(err, jmap.ErrUnreachable):
		return "引擎不可达"
	case errors.Is(err, jmap.ErrConflict):
		return "引擎侧已存在同名对象"
	case errors.Is(err, jmap.ErrRejected):
		return "引擎拒绝了该操作"
	default:
		return "同步失败"
	}
}
