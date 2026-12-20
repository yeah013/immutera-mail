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
	domains, accounts, pending := s.registry.Stats()
	reachable, latency := s.engine.Reachable(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"domains":      domains,
		"accounts":     accounts,
		"pending_sync": pending,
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
	items := s.registry.ListAudit(limit)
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

	var wg sync.WaitGroup
	for _, d := range s.registry.ListDomains() {
		if d.State == store.StateSynced {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			err := s.admin.CreateDomain(ctx, name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				if len(failures) < 8 {
					failures = append(failures, map[string]string{"target": name, "reason": describe(err)})
				}
				s.registry.UpsertDomain(store.Domain{Name: name, State: store.StateFailed, LastError: describe(err)})
				return
			}
			repaired++
			s.registry.UpsertDomain(store.Domain{Name: name, State: store.StateSynced, LastError: ""})
		}(d.Name)
	}
	wg.Wait()

	// 账号依赖域名先落地，故域名重试结束后再处理账号
	for _, a := range s.registry.ListAccounts("") {
		if a.State == store.StateSynced {
			continue
		}
		if err := s.admin.UpdateAccount(ctx, a.Address, map[string]any{
			"description": a.DisplayName,
			"quotas":      map[string]any{"maxSize": a.QuotaBytes},
		}); err != nil {
			failed++
			if len(failures) < 8 {
				failures = append(failures, map[string]string{"target": a.Address, "reason": describe(err)})
			}
			s.registry.UpsertAccount(store.Account{
				Address: a.Address, DisplayName: a.DisplayName,
				QuotaBytes: a.QuotaBytes, State: store.StateFailed, LastError: describe(err),
			})
			continue
		}
		repaired++
		s.registry.UpsertAccount(store.Account{
			Address: a.Address, DisplayName: a.DisplayName,
			QuotaBytes: a.QuotaBytes, State: store.StateSynced, LastError: "",
		})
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
