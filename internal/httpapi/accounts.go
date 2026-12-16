// 账号管理接口：在已登记的域名下开设邮箱、调整容量与状态、删除账号。
// 与域名一致：本地先登记，再推送引擎；推送失败留下待同步标记。

package httpapi

import (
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
	SkipEngine  bool   `json:"skip_engine"`
}

type accountPatchReq struct {
	DisplayName *string `json:"display_name"`
	QuotaBytes  *int64  `json:"quota_bytes"`
	Disabled    *bool   `json:"disabled"`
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
	items := s.registry.ListAccounts(domain)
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

	item, err := s.registry.UpsertAccount(store.Account{
		Address:     addr,
		DisplayName: name,
		QuotaBytes:  quota,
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
			Address: addr, DisplayName: name, QuotaBytes: quota,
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
		Address: addr, DisplayName: name, QuotaBytes: quota,
		State: store.StateSynced, LastError: "",
	})
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.create", Target: addr, Result: "synced",
	})
	writeJSON(w, http.StatusCreated, item)
}

// handleAccountPatch 调整显示名、容量或启用状态；口令不通过该接口修改。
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
	var in accountPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}

	patch := map[string]any{}
	if in.DisplayName != nil {
		name, err := validate.DisplayName(*in.DisplayName)
		if err != nil {
			apiError(w, err)
			return
		}
		cur.DisplayName = name
		patch["description"] = name
	}
	if in.QuotaBytes != nil {
		if err := validate.QuotaBytes(*in.QuotaBytes); err != nil {
			apiError(w, err)
			return
		}
		cur.QuotaBytes = *in.QuotaBytes
		patch["quotas"] = map[string]any{"maxSize": *in.QuotaBytes}
	}
	if in.Disabled != nil {
		cur.Disabled = *in.Disabled
		roles := []string{"user"}
		if *in.Disabled {
			roles = []string{}
		}
		patch["roles"] = roles
	}
	if len(patch) == 0 {
		writeJSON(w, http.StatusOK, cur)
		return
	}

	if err := s.admin.UpdateAccount(r.Context(), addr, patch); err != nil && err != jmap.ErrNoEngine {
		cur.State = store.StateFailed
		cur.LastError = describe(err)
		s.registry.UpsertAccount(cur)
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "account.update", Target: addr, Result: "failed",
			Detail: describe(err),
		})
		apiError(w, err)
		return
	}

	cur.State = store.StateSynced
	cur.LastError = ""
	out, _ := s.registry.UpsertAccount(cur)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.update", Target: addr, Result: "synced",
	})
	writeJSON(w, http.StatusOK, out)
}

// handleAccountDelete 删除账号：引擎侧先删，再清本地登记。
func (s *Server) handleAccountDelete(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, err := validate.Address(addr); err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetAccount(addr); !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if err := s.admin.DestroyAccount(r.Context(), addr); err != nil {
		if err != jmap.ErrNoEngine {
			apiError(w, err)
			return
		}
	}
	if err := s.registry.DeleteAccount(addr); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.delete", Target: addr, Result: "ok",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr})
}
