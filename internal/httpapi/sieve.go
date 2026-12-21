// 第 7 期：可视化 Sieve 过滤规则与休假自动回复（Out of Office）。
package httpapi

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

const sieveScriptName = "immutera-rules"

func sieveQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func normalizeSieveRules(in []store.SieveRule) ([]store.SieveRule, error) {
	if len(in) > 50 {
		return nil, errors.New("过滤规则最多 50 条")
	}
	out := make([]store.SieveRule, 0, len(in))
	forwards := 0
	for i, r := range in {
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" {
			r.Name = fmt.Sprintf("规则 %d", i+1)
		}
		if len([]rune(r.Name)) > 80 {
			return nil, fmt.Errorf("规则名称过长：%s", r.Name)
		}
		r.Field = strings.ToLower(strings.TrimSpace(r.Field))
		switch r.Field {
		case "from", "to", "subject", "body", "any":
		default:
			return nil, fmt.Errorf("规则「%s」的匹配字段不支持：%s", r.Name, r.Field)
		}
		r.Contains = strings.TrimSpace(r.Contains)
		if r.Contains == "" || len([]rune(r.Contains)) > 200 {
			return nil, fmt.Errorf("规则「%s」的匹配内容不能为空且不超过 200 字符", r.Name)
		}
		if strings.ContainsAny(r.Contains, "\r\n") || strings.ContainsAny(r.Contains, "\\") {
			return nil, fmt.Errorf("规则「%s」的匹配内容含有不支持的控制字符", r.Name)
		}
		r.MoveTo = strings.TrimSpace(r.MoveTo)
		if len([]rune(r.MoveTo)) > 100 || strings.ContainsAny(r.MoveTo, "\r\n") {
			return nil, fmt.Errorf("规则「%s」的目标文件夹不合法", r.Name)
		}
		r.Label = strings.TrimSpace(r.Label)
		if len([]rune(r.Label)) > 30 || strings.ContainsAny(r.Label, "\r\n") {
			return nil, fmt.Errorf("规则「%s」的标签不合法（最多 30 字符）", r.Name)
		}
		r.ForwardTo = strings.TrimSpace(r.ForwardTo)
		if r.ForwardTo != "" {
			addr, err := validate.Address(r.ForwardTo)
			if err != nil {
				return nil, fmt.Errorf("规则「%s」的转发地址不合法", r.Name)
			}
			r.ForwardTo = addr
			forwards++
		}
		if r.MoveTo == "" && r.Label == "" && !r.Star && !r.MarkRead && r.ForwardTo == "" {
			return nil, fmt.Errorf("规则「%s」至少需要一个动作（移动文件夹/打标签/星标/标已读/转发）", r.Name)
		}
		r.ID = strings.TrimSpace(r.ID)
		if r.ID == "" {
			r.ID = randomHex(6)
		}
		if len(r.ID) > 32 || strings.ContainsAny(r.ID, " \t\r\n/\\\"") {
			r.ID = randomHex(6)
		}
		out = append(out, r)
	}
	if forwards > 1 {
		return nil, errors.New("最多只能配置 1 条自动转发规则（邮件引擎限制单脚本 1 个 redirect）")
	}
	return out, nil
}

// buildSieveScript 把可视化规则编译为 Sieve 脚本；只包含启用规则。
func buildSieveScript(rules []store.SieveRule) (string, int) {
	var body strings.Builder
	var needFileinto, needFlags, needMailbox, needBody, needCopy bool
	enabled := 0
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		enabled++
		var cond string
		switch r.Field {
		case "from":
			cond = `header :contains "From" ` + sieveQuote(r.Contains)
		case "to":
			cond = `header :contains ["To","Cc"] ` + sieveQuote(r.Contains)
		case "subject":
			cond = `header :contains "Subject" ` + sieveQuote(r.Contains)
		case "body":
			cond = `body :contains ` + sieveQuote(r.Contains)
			needBody = true
		default: // any
			cond = `anyof(header :contains ["From","To","Cc","Subject"] ` + sieveQuote(r.Contains) +
				`, body :contains ` + sieveQuote(r.Contains) + `)`
			needBody = true
		}
		fmt.Fprintf(&body, "# %s\nif %s {\n", strings.ReplaceAll(r.Name, "\n", " "), cond)
		// Stalwart v1.0.0 按顺序执行动作：先 addflag（标签/星标/已读）再 fileinto 移动，
		// 否则移动后再 addflag 会作用在已移走的原副本上导致标记丢失。
		if r.Label != "" {
			needFlags = true
			fmt.Fprintf(&body, "  addflag %s;\n", sieveQuote("label-"+hex.EncodeToString([]byte(r.Label))))
		}
		if r.Star {
			needFlags = true
			fmt.Fprintf(&body, "  addflag \"\\\\Flagged\";\n")
		}
		if r.MarkRead {
			needFlags = true
			fmt.Fprintf(&body, "  addflag \"\\\\Seen\";\n")
		}
		if r.MoveTo != "" {
			needFileinto, needMailbox = true, true
			fmt.Fprintf(&body, "  fileinto :create %s;\n", sieveQuote(r.MoveTo))
		}
		if r.ForwardTo != "" {
			needCopy = true
			fmt.Fprintf(&body, "  redirect :copy %s;\n", sieveQuote(r.ForwardTo))
		}
		body.WriteString("}\n")
	}
	var reqs []string
	if needFileinto {
		reqs = append(reqs, `"fileinto"`)
	}
	if needFlags {
		reqs = append(reqs, `"imap4flags"`)
	}
	if needMailbox {
		reqs = append(reqs, `"mailbox"`)
	}
	if needBody {
		reqs = append(reqs, `"body"`)
	}
	if needCopy {
		// 注意：Stalwart v1.0.0 的 redirect 动作无需也不能 require "redirect"（会被判定不支持的能力），
		// 但 `redirect :copy` 的 :copy 修饰符需要 require "copy"。
		reqs = append(reqs, `"copy"`)
	}
	var out strings.Builder
	out.WriteString("# Immutera Mail 自动生成的可视化过滤规则\n")
	if len(reqs) > 0 {
		out.WriteString("require [" + strings.Join(reqs, ",") + "];\n\n")
	}
	out.WriteString(body.String())
	return out.String(), enabled
}

type filtersReq struct {
	Rules []store.SieveRule `json:"rules"`
}

func (s *Server) handleFiltersGet(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	if acc.shared {
		writeErr(w, http.StatusBadRequest, "SHARED_UNSUPPORTED", "共享邮箱暂不支持个人过滤规则，请在个人邮箱中配置")
		return
	}
	a := strings.ToLower(strings.TrimSpace(actor))
	rules := s.registry.GetSieveRules(a)
	if rules == nil {
		rules = []store.SieveRule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "script_name": sieveScriptName})
}

func (s *Server) handleFiltersSave(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	if acc.shared {
		writeErr(w, http.StatusBadRequest, "SHARED_UNSUPPORTED", "共享邮箱暂不支持个人过滤规则，请在个人邮箱中配置")
		return
	}
	var in filtersReq
	if !decodeJSON(w, r, &in) {
		return
	}
	rules, err := normalizeSieveRules(in.Rules)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	script, enabled := buildSieveScript(rules)
	active := enabled > 0
	if err := acc.svc.SyncSieveScript(r.Context(), sieveScriptName, script, active); err != nil {
		var fe *validate.FieldError
		if errors.As(err, &fe) {
			apiError(w, err)
			return
		}
		if errors.Is(err, jmap.ErrUnreachable) {
			apiError(w, err)
			return
		}
		log.Printf("[sieve] 写入过滤规则失败: %v", err)
		writeErr(w, http.StatusBadGateway, "SIEVE_REJECTED", "过滤规则未能写入邮件引擎，请检查规则内容或稍后重试")
		return
	}
	a := strings.ToLower(strings.TrimSpace(actor))
	s.registry.SetSieveRules(a, rules)
	saved := s.registry.GetSieveRules(a)
	if saved == nil {
		saved = []store.SieveRule{}
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "mail.filters_update", Target: "Sieve 过滤规则",
		Result: "ok", Detail: fmt.Sprintf("启用 %d 条 / 共 %d 条", enabled, len(rules)),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": saved, "enabled_count": enabled})
}

func validSieveDate(v string) bool {
	if v == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339, v)
	return err == nil
}

type vacationReq struct {
	Enabled  bool   `json:"enabled"`
	Subject  string `json:"subject"`
	TextBody string `json:"text_body"`
	FromDate string `json:"from_date"`
	ToDate   string `json:"to_date"`
}

func (s *Server) handleVacationGet(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	if acc.shared {
		writeErr(w, http.StatusBadRequest, "SHARED_UNSUPPORTED", "共享邮箱暂不支持休假自动回复，请在个人邮箱中配置")
		return
	}
	out := map[string]any{"enabled": false, "subject": "", "text_body": "", "from_date": "", "to_date": ""}
	st, err := acc.svc.GetVacation(r.Context())
	if err == nil {
		out["enabled"], out["subject"], out["text_body"], out["from_date"], out["to_date"] =
			st.Enabled, st.Subject, st.TextBody, st.FromDate, st.ToDate
	} else if !errors.Is(err, jmap.ErrUnreachable) && !errors.Is(err, jmap.ErrRejected) {
		apiError(w, err)
		return
	} else if saved, ok := s.registry.GetVacation(strings.ToLower(strings.TrimSpace(actor))); ok {
		out["enabled"], out["subject"], out["text_body"], out["from_date"], out["to_date"] =
			saved.Enabled, saved.Subject, saved.TextBody, saved.FromDate, saved.ToDate
	}
	if saved, ok := s.registry.GetVacation(strings.ToLower(strings.TrimSpace(actor))); ok && !saved.UpdatedAt.IsZero() {
		out["updated_at"] = saved.UpdatedAt
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleVacationSave(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	if acc.shared {
		writeErr(w, http.StatusBadRequest, "SHARED_UNSUPPORTED", "共享邮箱暂不支持休假自动回复，请在个人邮箱中配置")
		return
	}
	var in vacationReq
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Subject = strings.TrimSpace(in.Subject)
	in.TextBody = strings.TrimSpace(in.TextBody)
	in.FromDate = strings.TrimSpace(in.FromDate)
	in.ToDate = strings.TrimSpace(in.ToDate)
	if len([]rune(in.Subject)) > 200 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "自动回复主题不能超过 200 个字符")
		return
	}
	if len([]rune(in.TextBody)) > 4000 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "自动回复正文不能超过 4000 个字符")
		return
	}
	if in.Enabled && in.TextBody == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "启用休假自动回复时，回复正文不能为空")
		return
	}
	if !validSieveDate(in.FromDate) || !validSieveDate(in.ToDate) {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "起止日期格式不正确（需 ISO 8601，如 2026-12-21T00:00:00Z）")
		return
	}
	if in.FromDate != "" && in.ToDate != "" {
		ft, _ := time.Parse(time.RFC3339, in.FromDate)
		tt, _ := time.Parse(time.RFC3339, in.ToDate)
		if !tt.After(ft) {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "结束时间必须晚于开始时间")
			return
		}
	}
	st := jmap.VacationState{Enabled: in.Enabled, Subject: in.Subject, TextBody: in.TextBody, FromDate: in.FromDate, ToDate: in.ToDate}
	if err := acc.svc.SetVacation(r.Context(), st); err != nil {
		if errors.Is(err, jmap.ErrUnreachable) {
			apiError(w, err)
			return
		}
		log.Printf("[sieve] 写入休假设置失败: %v", err)
		writeErr(w, http.StatusBadGateway, "VACATION_REJECTED", "休假自动回复未能写入邮件引擎，请稍后重试")
		return
	}
	cfg := s.registry.SetVacation(strings.ToLower(strings.TrimSpace(actor)), store.VacationConfig{
		Enabled: in.Enabled, Subject: in.Subject, TextBody: in.TextBody, FromDate: in.FromDate, ToDate: in.ToDate,
		UpdatedAt: time.Now().UTC(),
	})
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "mail.vacation_update", Target: "休假自动回复",
		Result: "ok", Detail: map[bool]string{true: "启用", false: "关闭"}[in.Enabled],
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "vacation": cfg})
}
