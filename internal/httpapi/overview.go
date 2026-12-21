// 概览、留痕与同步重试：管理台首屏需要的数据，以及失败项的补偿入口。

package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

// handleOverview 汇总登记规模与引擎状态，供首屏卡片展示。
func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, actor string) {
	sc := s.adminScope(actor)
	var domains, accounts, pending int
	if sc.Super {
		domains, accounts, pending = s.registry.Stats()
	} else {
		domains, accounts, pending = s.registry.StatsForTenant(sc.TenantID)
	}
	reachable, latency := s.engine.Reachable(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"domains":      domains,
		"accounts":     accounts,
		"pending_sync": pending,
		"tenant_id":    sc.TenantID,
		"is_super":     sc.Super,
		"engine": map[string]any{
			"configured": s.cfg.EngineURL != "",
			"reachable":  reachable,
			"latency_ms": latency.Milliseconds(),
		},
		"version": s.cfg.Version,
		"actor":   actor,
	})
}

// handleAudit 返回操作留痕，默认 50 条。
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, actor string) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	sc := s.adminScope(actor)
	var items []store.Audit
	if sc.Super {
		items = s.registry.ListAudit(limit)
	} else {
		items = s.registry.ListAuditForTenant(sc.TenantID, limit)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// handleResync 重试所有未同步的登记项。串行执行并限制总时长，
// 避免引擎故障时把重试请求堆积成雪崩。
// contextWithTimeout 从请求上下文派生带超时的上下文，便于统一控制重试窗口。
func contextWithTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}

func (s *Server) handleResync(w http.ResponseWriter, r *http.Request, actor string) {
	ctx, cancel := contextWithTimeout(r, 15*time.Second)
	defer cancel()

	var mu sync.Mutex
	repaired, failed := 0, 0
	failures := make([]map[string]string, 0, 8)

	sc := s.adminScope(actor)
	domainList := s.registry.ListDomains()
	if !sc.Super {
		domainList = s.registry.ListDomainsByTenant(sc.TenantID)
	}
	var wg sync.WaitGroup
	for _, d := range domainList {
		if d.State == store.StateSynced {
			continue
		}
		wg.Add(1)
		go func(item store.Domain) {
			defer wg.Done()
			name := item.Name
			err := s.admin.CreateDomain(ctx, name)
			if err == nil {
				patch := map[string]any{}
				if item.Description != "" {
					patch["description"] = item.Description
				}
				if item.CatchAll != "" {
					patch["catchAllAddress"] = item.CatchAll
				}
				if len(item.Aliases) > 0 {
					m := make(map[string]any, len(item.Aliases))
					for _, a := range item.Aliases {
						m[a] = true
					}
					patch["aliases"] = m
				}
				err = s.admin.UpdateDomain(ctx, name, patch)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				if len(failures) < 8 {
					failures = append(failures, map[string]string{"target": name, "reason": describe(err)})
				}
				item.State, item.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertDomain(item)
				return
			}
			repaired++
			item.State, item.LastError = store.StateSynced, ""
			_, _ = s.registry.UpsertDomain(item)
		}(d)
	}
	wg.Wait()

	// 账号依赖域名先落地，故域名重试结束后再处理账号
	accountList := s.registry.ListAccounts("")
	if !sc.Super {
		accountList = s.registry.ListAccountsByTenant(sc.TenantID)
	}
	for _, a := range accountList {
		if a.State == store.StateSynced {
			continue
		}
		cur, ok := s.registry.GetAccount(a.Address)
		if !ok {
			continue
		}
		patch := map[string]any{
			"description": cur.DisplayName,
			"quotas":      map[string]any{"maxDiskQuota": cur.QuotaBytes},
		}
		err := s.admin.UpdateAccount(ctx, cur.Address, patch)
		if err == nil && len(cur.Aliases) > 0 {
			err = s.admin.SetAccountAliases(ctx, cur.Address, cur.Aliases)
		}
		if err == nil && cur.DailySendLimit > 0 {
			err = s.admin.SyncAccountThrottle(ctx, cur.Address, cur.DailySendLimit)
		}
		if err != nil {
			failed++
			if len(failures) < 8 {
				failures = append(failures, map[string]string{"target": cur.Address, "reason": describe(err)})
			}
			cur.State, cur.LastError = store.StateFailed, describe(err)
			_, _ = s.registry.UpsertAccount(cur)
			continue
		}
		repaired++
		cur.State, cur.LastError = store.StateSynced, ""
		_, _ = s.registry.UpsertAccount(cur)
	}

	// 账号状态修复后再刷新部门动态组，确保新同步的账号及时进组（仅平台管理员）。
	if sc.Super {
		for _, d := range s.registry.ListDepartments() {
			if d.GroupAddress != "" {
				s.syncDepartmentBestEffort(ctx, d.Name)
			}
		}
	}

	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "sync.retry", Target: "all", Result: "ok",
		Detail: "repaired=" + strconv.Itoa(repaired) + " failed=" + strconv.Itoa(failed),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"repaired": repaired,
		"failed":   failed,
		"failures": failures,
	})
}
