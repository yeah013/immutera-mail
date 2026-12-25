// 第 3 阶段：DLP（数据防泄漏）与外发审批。
//
// 网关在 Webmail/API 外发链路中对最终正文、主题与附件名做敏感内容扫描：
//   - block   直接拦截，不消耗当日外发配额
//   - redact  对主题/正文命中片段脱敏后放行
//   - approve 转交租户管理员/平台管理员审批，审批通过后由网关以原发件人凭据重放发送
//
// 另支持按部门限制仅允许向本租户已登记域名内的地址发信。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

const (
	dlpTypeKeyword    = "keyword"
	dlpTypeRegex      = "regex"
	dlpTypeAttachment = "attachment"
	dlpActionBlock    = "block"
	dlpActionRedact   = "redact"
	dlpActionApprove  = "approve"
	dlpMaskDefault    = "***"
)

// dlpPreset 是界面可一键套用的内置规则模板。
type dlpPreset struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Type        string   `json:"type"`
	Pattern     string   `json:"pattern,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
	Action      string   `json:"action"`
	Severity    string   `json:"severity"`
}

var dlpPresetList = []dlpPreset{
	{
		ID: "id_card", Name: "身份证号", Description: "18 位中国居民身份证号",
		Type: dlpTypeRegex, Pattern: `[1-9]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[0-9Xx]`,
		Action: dlpActionApprove, Severity: "high",
	},
	{
		ID: "bank_card", Name: "银行卡号", Description: "常见 16～19 位银联/信用卡号",
		Type: dlpTypeRegex, Pattern: `\b(?:62\d{14,17}|4\d{15}|5[1-5]\d{14})\b`,
		Action: dlpActionApprove, Severity: "high",
	},
	{
		ID: "contract_amount", Name: "合同金额", Description: "合同金额/报价/价款等金额描述",
		Type: dlpTypeRegex, Pattern: `(?:合同金额|合同总额|合同价款|总金额|总价款|报价|总价|价款)[：:\s]{0,6}[¥￥$]?\d[\d,，]*(?:\.\d+)?\s*(?:万元|元|万|亿)?`,
		Action: dlpActionApprove, Severity: "medium",
	},
	{
		ID: "source_code", Name: "源代码片段", Description: "常见语言源码特征（包声明、函数、SQL、PHP 等）",
		Type: dlpTypeRegex, Pattern: `(?m)(?:^package\s+\w+|^func\s+\w+\s*\(|^#include\s*<|^import\s+[\w".]+|^class\s+\w+|^def\s+\w+\s*\(|SELECT\s+.+\s+FROM\s+|<\?php|api[_-]?key\s*[:=])`,
		Action: dlpActionBlock, Severity: "high",
	},
	{
		ID: "secret_credential", Name: "密钥与凭据", Description: "API Key / Secret / Password / Token 赋值串",
		Type: dlpTypeRegex, Pattern: `(?i)(?:api[_-]?key|access[_-]?key|secret[_-]?key|client[_-]?secret|password|passwd|auth[_-]?token)\s*[:=]\s*["']?[A-Za-z0-9_\-./+]{12,}`,
		Action: dlpActionBlock, Severity: "high",
	},
	{
		ID: "archive_attach", Name: "压缩包附件", Description: "禁止外发 zip/rar/7z/tar 等压缩包",
		Type: dlpTypeAttachment, Extensions: []string{"zip", "rar", "7z", "tar", "gz", "tgz"},
		Action: dlpActionApprove, Severity: "medium",
	},
}

var dlpExtensionRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

func normalizeDLPTenant(tid string) string {
	tid = strings.ToLower(strings.TrimSpace(tid))
	if tid == "" {
		return tenantDefaultID
	}
	return tid
}

// dlpTenantFor 解析当前管理员的 DLP 操作租户：平台管理员可通过 ?tenant_id= 指定，租户管理员固定本租户。
func (s *Server) dlpTenantFor(w http.ResponseWriter, r *http.Request, sc adminScope) (string, bool) {
	if !sc.Super {
		if sc.TenantID == "" {
			writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以管理 DLP 策略")
			return "", false
		}
		return sc.TenantID, true
	}
	tid := normalizeDLPTenant(r.URL.Query().Get("tenant_id"))
	if tid != tenantDefaultID {
		if _, ok := s.registry.GetTenant(tid); !ok {
			writeErr(w, http.StatusNotFound, "TENANT_NOT_FOUND", "租户不存在")
			return "", false
		}
	}
	return tid, true
}

func newDLPRuleID() string {
	return fmt.Sprintf("rule_%d", time.Now().UnixNano())
}

func validateDLPPolicy(in store.DLPPolicy) (store.DLPPolicy, error) {
	out := store.DLPPolicy{
		TenantID: normalizeDLPTenant(in.TenantID),
		Enabled:  in.Enabled,
	}
	if len(in.Rules) > 50 {
		return out, errors.New("DLP 规则最多 50 条")
	}
	seenNames := map[string]bool{}
	for i, r := range in.Rules {
		rule := store.DLPRule{
			ID:          strings.TrimSpace(r.ID),
			Name:        strings.TrimSpace(r.Name),
			Description: strings.TrimSpace(r.Description),
			Type:        strings.ToLower(strings.TrimSpace(r.Type)),
			Enabled:     r.Enabled,
			Severity:    strings.ToLower(strings.TrimSpace(r.Severity)),
			Action:      strings.ToLower(strings.TrimSpace(r.Action)),
			Pattern:     strings.TrimSpace(r.Pattern),
			Mask:        strings.TrimSpace(r.Mask),
		}
		if rule.ID == "" || len(rule.ID) > 80 {
			rule.ID = newDLPRuleID() + "_" + fmt.Sprint(i)
		}
		if rule.Name == "" {
			return out, fmt.Errorf("第 %d 条规则缺少名称", i+1)
		}
		if len([]rune(rule.Name)) > 80 {
			return out, fmt.Errorf("规则「%s」名称过长", rule.Name)
		}
		key := strings.ToLower(rule.Name)
		if seenNames[key] {
			return out, fmt.Errorf("规则名称重复：%s", rule.Name)
		}
		seenNames[key] = true
		if rule.Severity == "" {
			rule.Severity = "medium"
		}
		if rule.Severity != "low" && rule.Severity != "medium" && rule.Severity != "high" {
			return out, fmt.Errorf("规则「%s」严重级别不合法", rule.Name)
		}
		if rule.Action != dlpActionBlock && rule.Action != dlpActionRedact && rule.Action != dlpActionApprove {
			return out, fmt.Errorf("规则「%s」处置动作不合法", rule.Name)
		}
		switch rule.Type {
		case dlpTypeKeyword:
			if len(r.Keywords) == 0 {
				return out, fmt.Errorf("关键词规则「%s」至少填写一个关键词", rule.Name)
			}
			if len(r.Keywords) > 200 {
				return out, fmt.Errorf("关键词规则「%s」最多 200 个关键词", rule.Name)
			}
			seenKw := map[string]bool{}
			for _, kw := range r.Keywords {
				kw = strings.TrimSpace(kw)
				if kw == "" || len([]rune(kw)) > 100 {
					continue
				}
				low := strings.ToLower(kw)
				if seenKw[low] {
					continue
				}
				seenKw[low] = true
				rule.Keywords = append(rule.Keywords, kw)
			}
			if len(rule.Keywords) == 0 {
				return out, fmt.Errorf("关键词规则「%s」至少填写一个有效关键词", rule.Name)
			}
			if rule.Mask == "" {
				rule.Mask = dlpMaskDefault
			}
		case dlpTypeRegex:
			if rule.Pattern == "" {
				return out, fmt.Errorf("正则规则「%s」缺少匹配表达式", rule.Name)
			}
			if len(rule.Pattern) > 500 {
				return out, fmt.Errorf("正则规则「%s」表达式过长（最多 500 字符）", rule.Name)
			}
			if _, err := regexp.Compile(rule.Pattern); err != nil {
				return out, fmt.Errorf("正则规则「%s」表达式无效：%v", rule.Name, err)
			}
			if rule.Mask == "" {
				rule.Mask = dlpMaskDefault
			}
		case dlpTypeAttachment:
			if rule.Action == dlpActionRedact {
				return out, fmt.Errorf("附件类型规则「%s」不支持脱敏，请选择拦截或审批", rule.Name)
			}
			seenExt := map[string]bool{}
			for _, ext := range r.Extensions {
				ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
				if ext == "" || seenExt[ext] {
					continue
				}
				if !dlpExtensionRe.MatchString(ext) {
					return out, fmt.Errorf("规则「%s」附件扩展名不合法：%s", rule.Name, ext)
				}
				seenExt[ext] = true
				rule.Extensions = append(rule.Extensions, ext)
			}
			seenMime := map[string]bool{}
			for _, mt := range r.MimeTypes {
				mt = strings.ToLower(strings.TrimSpace(mt))
				if mt == "" || seenMime[mt] {
					continue
				}
				if len(mt) > 80 || !strings.Contains(mt, "/") {
					return out, fmt.Errorf("规则「%s」MIME 类型不合法：%s", rule.Name, mt)
				}
				seenMime[mt] = true
				rule.MimeTypes = append(rule.MimeTypes, mt)
			}
			if len(rule.Extensions) == 0 && len(rule.MimeTypes) == 0 {
				return out, fmt.Errorf("附件规则「%s」至少填写一个扩展名或 MIME 类型", rule.Name)
			}
		default:
			return out, fmt.Errorf("规则「%s」类型不合法", rule.Name)
		}
		out.Rules = append(out.Rules, rule)
	}
	seenDept := map[string]bool{}
	for _, d := range in.InternalOnlyDepartments {
		d = strings.TrimSpace(d)
		if d == "" || seenDept[strings.ToLower(d)] {
			continue
		}
		seenDept[strings.ToLower(d)] = true
		out.InternalOnlyDepartments = append(out.InternalOnlyDepartments, d)
	}
	if len(out.InternalOnlyDepartments) > 100 {
		return out, errors.New("仅限内部收发的部门最多 100 个")
	}
	return out, nil
}

// evaluateDLPRules 扫描主题、正文与附件，返回脱敏后的主题/正文与全部命中项。
// 脱敏仅对 action=redact 的规则生效；block/approve 命中不改写原文，由调用方决定拦截或转审批。
func evaluateDLPRules(policy store.DLPPolicy, subject, text string, atts []mailAttachmentIn) (string, string, []store.DLPApprovalHit) {
	newSubject, newText := subject, text
	var hits []store.DLPApprovalHit
	for _, rule := range policy.Rules {
		if !rule.Enabled {
			continue
		}
		mask := rule.Mask
		if mask == "" {
			mask = dlpMaskDefault
		}
		switch rule.Type {
		case dlpTypeKeyword:
			subjCount, bodyCount := 0, 0
			lowSubj, lowText := strings.ToLower(newSubject), strings.ToLower(newText)
			for _, kw := range rule.Keywords {
				lowKw := strings.ToLower(strings.TrimSpace(kw))
				if lowKw == "" {
					continue
				}
				subjCount += strings.Count(lowSubj, lowKw)
				bodyCount += strings.Count(lowText, lowKw)
			}
			if subjCount+bodyCount == 0 {
				continue
			}
			if rule.Action == dlpActionRedact {
				for _, kw := range rule.Keywords {
					kw = strings.TrimSpace(kw)
					if kw == "" {
						continue
					}
					re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(kw))
					newSubject = re.ReplaceAllStringFunc(newSubject, func(string) string { return mask })
					newText = re.ReplaceAllStringFunc(newText, func(string) string { return mask })
				}
			}
			hits = append(hits, store.DLPApprovalHit{
				RuleID: rule.ID, RuleName: rule.Name, RuleType: rule.Type,
				Action: rule.Action, Severity: rule.Severity, Field: fieldNames(subjCount, bodyCount), Count: subjCount + bodyCount,
			})
		case dlpTypeRegex:
			re, err := regexp.Compile(rule.Pattern)
			if err != nil {
				continue
			}
			subjCount := len(re.FindAllStringIndex(newSubject, -1))
			bodyCount := len(re.FindAllStringIndex(newText, -1))
			if subjCount+bodyCount == 0 {
				continue
			}
			if rule.Action == dlpActionRedact {
				newSubject = re.ReplaceAllStringFunc(newSubject, func(string) string { return mask })
				newText = re.ReplaceAllStringFunc(newText, func(string) string { return mask })
			}
			hits = append(hits, store.DLPApprovalHit{
				RuleID: rule.ID, RuleName: rule.Name, RuleType: rule.Type,
				Action: rule.Action, Severity: rule.Severity, Field: fieldNames(subjCount, bodyCount), Count: subjCount + bodyCount,
			})
		case dlpTypeAttachment:
			count := 0
			for _, att := range atts {
				if attachmentMatchesRule(att, rule) {
					count++
				}
			}
			if count > 0 {
				hits = append(hits, store.DLPApprovalHit{
					RuleID: rule.ID, RuleName: rule.Name, RuleType: rule.Type,
					Action: rule.Action, Severity: rule.Severity, Field: "attachment", Count: count,
				})
			}
		}
	}
	return newSubject, newText, hits
}

func fieldNames(subjCount, bodyCount int) string {
	switch {
	case subjCount > 0 && bodyCount > 0:
		return "subject+body"
	case subjCount > 0:
		return "subject"
	default:
		return "body"
	}
}

func attachmentMatchesRule(att mailAttachmentIn, rule store.DLPRule) bool {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(strings.TrimSpace(att.Name)), "."))
	for _, want := range rule.Extensions {
		if ext != "" && ext == strings.ToLower(want) {
			return true
		}
	}
	mime := strings.ToLower(strings.TrimSpace(att.Type))
	for _, want := range rule.MimeTypes {
		want = strings.ToLower(want)
		if strings.HasSuffix(want, "/*") {
			if strings.HasPrefix(mime, strings.TrimSuffix(want, "*")) {
				return true
			}
		} else if mime == want || strings.HasPrefix(mime, want+";") {
			return true
		}
	}
	return false
}

// isInternalRecipient 判断收件人是否属于本租户已登记的域名。
func (s *Server) isInternalRecipient(tenantID, addr string) bool {
	at := strings.LastIndex(strings.TrimSpace(addr), "@")
	if at < 0 || at == len(addr)-1 {
		return false
	}
	domain := strings.ToLower(strings.TrimSpace(addr[at+1:]))
	d, ok := s.registry.GetDomain(domain)
	if !ok {
		return false
	}
	dtid := d.TenantID
	if dtid == "" {
		dtid = tenantDefaultID
	}
	return dtid == tenantID
}

// departmentRestrictionHit 检查发件人所属部门是否被限制仅限内部收发。
func (s *Server) departmentRestrictionHit(policy store.DLPPolicy, tenantID, actor string, out *jmap.Outgoing) *store.DLPApprovalHit {
	if len(policy.InternalOnlyDepartments) == 0 {
		return nil
	}
	acct, ok := s.registry.GetAccount(actor)
	if !ok || strings.TrimSpace(acct.Department) == "" {
		return nil
	}
	restricted := false
	for _, d := range policy.InternalOnlyDepartments {
		if strings.EqualFold(strings.TrimSpace(d), strings.TrimSpace(acct.Department)) {
			restricted = true
			break
		}
	}
	if !restricted {
		return nil
	}
	external := 0
	recipients := append(append(append([]string{}, out.To...), out.Cc...), out.Bcc...)
	for _, rcpt := range recipients {
		if !s.isInternalRecipient(tenantID, rcpt) {
			external++
		}
	}
	if external == 0 {
		return nil
	}
	return &store.DLPApprovalHit{
		RuleID: "dept_internal_only", RuleName: "部门仅限内部收发", RuleType: "department",
		Action: dlpActionBlock, Severity: "high", Field: "recipient", Count: external,
	}
}

func dlpHitNames(hits []store.DLPApprovalHit) string {
	seen := map[string]bool{}
	var names []string
	for _, h := range hits {
		if h.RuleName == "" || seen[h.RuleName] {
			continue
		}
		seen[h.RuleName] = true
		names = append(names, h.RuleName)
	}
	return strings.Join(names, "、")
}

func dlpHitDetail(hits []store.DLPApprovalHit) string {
	parts := make([]string, 0, len(hits))
	for _, h := range hits {
		parts = append(parts, fmt.Sprintf("%s(%s/%s×%d)", h.RuleName, h.Action, h.Field, h.Count))
	}
	return strings.Join(parts, "；")
}

func hasDLPAction(hits []store.DLPApprovalHit, action string) bool {
	for _, h := range hits {
		if h.Action == action {
			return true
		}
	}
	return false
}

func (s *Server) dlpDepartments(tenantID string, policy store.DLPPolicy) []string {
	seen := map[string]bool{}
	var out []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || seen[strings.ToLower(d)] {
			return
		}
		seen[strings.ToLower(d)] = true
		out = append(out, d)
	}
	for _, a := range s.registry.ListAccountsByTenant(tenantID) {
		add(a.Department)
	}
	for _, d := range policy.InternalOnlyDepartments {
		add(d)
	}
	sort.Strings(out)
	return out
}

// handleDLPOverview 返回租户 DLP 策略、部门列表、审批单与内置模板。
func (s *Server) handleDLPOverview(w http.ResponseWriter, r *http.Request, actor string) {
	sc := s.adminScope(actor)
	if sc.Super || sc.TenantID != "" {
		// 允许
	} else {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以查看 DLP 策略与审批")
		return
	}
	tid, ok := s.dlpTenantFor(w, r, sc)
	if !ok {
		return
	}
	policy := s.registry.GetDLPPolicy(tid)
	allApprovals := s.registry.ListDLPApprovals(tid, "")
	pending := 0
	pendingList := make([]store.DLPApproval, 0)
	for _, a := range allApprovals {
		if a.Status == "pending" {
			pending++
			pendingList = append(pendingList, a)
		}
	}
	// 所有待审批单始终返回，已处理记录仅保留最近 100 条。
	approvals := make([]store.DLPApproval, 0, len(pendingList)+100)
	approvals = append(approvals, pendingList...)
	shownDecided := 0
	for _, a := range allApprovals {
		if a.Status == "pending" {
			continue
		}
		if shownDecided >= 100 {
			break
		}
		approvals = append(approvals, a)
		shownDecided++
	}
	resp := map[string]any{
		"tenant_id":                 tid,
		"enabled":                   policy.Enabled,
		"rules":                     policy.Rules,
		"internal_only_departments": policy.InternalOnlyDepartments,
		"updated_at":                policy.UpdatedAt,
		"departments":               s.dlpDepartments(tid, policy),
		"approvals":                 approvals,
		"presets":                   dlpPresetList,
		"stats": map[string]any{
			"total_approvals":   len(allApprovals),
			"pending_approvals": pending,
			"rules":             len(policy.Rules),
		},
	}
	if sc.Super {
		var tenants []map[string]string
		for _, t := range s.registry.ListTenants() {
			tenants = append(tenants, map[string]string{"id": t.ID, "name": t.Name})
		}
		sort.Slice(tenants, func(i, j int) bool { return tenants[i]["id"] < tenants[j]["id"] })
		resp["tenants"] = tenants
		resp["scope_super"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleDLPPolicySave 保存租户 DLP 策略（规则与仅限内部收发的部门）。
func (s *Server) handleDLPPolicySave(w http.ResponseWriter, r *http.Request, actor string) {
	sc := s.adminScope(actor)
	if !sc.Super && sc.TenantID == "" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以修改 DLP 策略")
		return
	}
	tid, ok := s.dlpTenantFor(w, r, sc)
	if !ok {
		return
	}
	var in store.DLPPolicy
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}
	in.TenantID = tid
	policy, err := validateDLPPolicy(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	saved := s.registry.SaveDLPPolicy(policy)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "dlp.policy_update", Target: tid, Result: "ok",
		Detail: fmt.Sprintf("启用=%v；规则=%d 条；仅限内部收发部门=%d 个", saved.Enabled, len(saved.Rules), len(saved.InternalOnlyDepartments)),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "tenant_id": saved.TenantID, "enabled": saved.Enabled, "rules": saved.Rules,
		"internal_only_departments": saved.InternalOnlyDepartments, "updated_at": saved.UpdatedAt,
	})
}

// handleDLPApprovalDecide 管理员审批（通过后立即以原发件人身份重放发信，或驳回）。
func (s *Server) handleDLPApprovalDecide(w http.ResponseWriter, r *http.Request, actor string) {
	sc := s.adminScope(actor)
	if !sc.Super && sc.TenantID == "" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以审批外发邮件")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "审批单编号缺失")
		return
	}
	var in struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}
	decision := strings.ToLower(strings.TrimSpace(in.Decision))
	if decision != "approve" && decision != "reject" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "decision 仅支持 approve 或 reject")
		return
	}
	note := strings.TrimSpace(in.Note)
	if len([]rune(note)) > 500 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "审批意见最多 500 个字符")
		return
	}
	cur, ok := s.registry.GetDLPApproval(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "APPROVAL_NOT_FOUND", "审批单不存在")
		return
	}
	if !sc.Super && cur.TenantID != sc.TenantID {
		s.denyTenant(w)
		return
	}
	if cur.Status != "pending" {
		writeErr(w, http.StatusConflict, "APPROVAL_DECIDED", "该审批单已处理（当前状态："+cur.Status+"）")
		return
	}
	if decision == "reject" {
		updated, err := s.registry.MutateDLPApproval(id, func(a *store.DLPApproval) error {
			if a.Status != "pending" {
				return errors.New("该审批单已处理")
			}
			a.Status = "rejected"
			a.DecidedBy = actor
			a.DecidedAt = time.Now().UTC()
			a.DecisionNote = note
			return nil
		})
		if err != nil {
			writeErr(w, http.StatusConflict, "APPROVAL_DECIDED", err.Error())
			return
		}
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "dlp.approval_reject", Target: updated.Requester, Result: "rejected",
			Detail: "主题=" + updated.Subject + "；" + note,
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "approval": updated})
		return
	}

	// 先原子占用审批单，避免并发点击造成重复发信。
	claimed, err := s.registry.MutateDLPApproval(id, func(a *store.DLPApproval) error {
		if a.Status != "pending" {
			return errors.New("该审批单已处理")
		}
		a.Status = "sending"
		a.DecidedBy = actor
		a.DecidedAt = time.Now().UTC()
		a.DecisionNote = note
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "APPROVAL_DECIDED", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	subID, _, sendErr := s.sendApprovedApproval(ctx, claimed)
	if sendErr != nil {
		failed, _ := s.registry.MutateDLPApproval(id, func(a *store.DLPApproval) error {
			a.Status = "failed"
			a.SendError = sendErr.Error()
			return nil
		})
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "dlp.approval_failed", Target: claimed.Requester, Result: "failed",
			Detail: "主题=" + claimed.Subject + "；" + sendErr.Error(),
		})
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": "审批已通过，但邮件重放发送失败：" + sendErr.Error(), "code": "DLP_SEND_FAILED", "approval": failed,
		})
		return
	}
	sent, err := s.registry.MutateDLPApproval(id, func(a *store.DLPApproval) error {
		a.Status = "sent"
		a.SubmissionID = subID
		a.SendError = ""
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "STORE_ERROR", "发送成功但更新审批单失败："+err.Error())
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "dlp.approval_sent", Target: claimed.Mailbox, Result: "ok",
		Detail: "申请人=" + claimed.Requester + "；主题=" + claimed.Subject + "；收件人=" + strings.Join(claimed.To, ","),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "approval": sent})
}

// handleDLPApprovalCancel 申请人可撤回自己的待审批请求。
func (s *Server) handleDLPApprovalCancel(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	cur, ok := s.registry.GetDLPApproval(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "APPROVAL_NOT_FOUND", "审批单不存在")
		return
	}
	if !strings.EqualFold(cur.Requester, actor) &&
		!s.canManageAddress(actor, cur.Requester) &&
		!s.canManageAddress(actor, cur.Mailbox) {
		s.denyTenant(w)
		return
	}
	if cur.Status != "pending" {
		writeErr(w, http.StatusConflict, "APPROVAL_DECIDED", "该审批单已处理，不能撤回")
		return
	}
	updated, err := s.registry.MutateDLPApproval(id, func(a *store.DLPApproval) error {
		if a.Status != "pending" {
			return errors.New("该审批单已处理")
		}
		a.Status = "canceled"
		a.DecidedBy = actor
		a.DecidedAt = time.Now().UTC()
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "APPROVAL_DECIDED", err.Error())
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "dlp.approval_cancel", Target: updated.Mailbox, Result: "canceled", Detail: "主题=" + updated.Subject})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "approval": updated})
}

// handleDLPMyApprovals 返回当前登录人自己的最近 50 条外发审批记录。
func (s *Server) handleDLPMyApprovals(w http.ResponseWriter, r *http.Request, actor string) {
	list := s.registry.ListDLPApprovals("", actor)
	if len(list) > 50 {
		list = list[:50]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

// sendApprovedApproval 以原发件人/共享邮箱凭据重放发送已批准的邮件，并沿用外发风控限额。
func (s *Server) sendApprovedApproval(ctx context.Context, a store.DLPApproval) (string, string, error) {
	acct, hasAcct := s.registry.GetAccount(a.Requester)
	if hasAcct && acct.Disabled {
		return "", "", errors.New("原发件人账号已停用")
	}
	var svc *jmap.MailService
	if a.Shared {
		sh, ok := s.registry.GetSharedMailbox(a.Mailbox)
		if !ok {
			return "", "", errors.New("共享邮箱已不存在")
		}
		if strings.TrimSpace(sh.Secret) == "" {
			return "", "", errors.New("共享邮箱凭据缺失")
		}
		if a.SharedRole != "reply" && a.SharedRole != "send" {
			return "", "", errors.New("当前共享邮箱委派角色已无权发信")
		}
		if a.SharedRole == "reply" && strings.TrimSpace(a.ReplyTo) == "" {
			return "", "", errors.New("共享邮箱仅可回复已有邮件，不能新建邮件")
		}
		pwd, err := s.decryptSecret(sh.Secret)
		if err != nil {
			return "", "", fmt.Errorf("共享邮箱凭据无法解密：%v", err)
		}
		svc, err = jmap.NewMailService(ctx, s.cfg.EngineURL, a.Mailbox, pwd)
		if err != nil {
			return "", "", err
		}
	} else {
		pwd, ok := s.creds.Get(a.Requester)
		if !ok || strings.TrimSpace(pwd) == "" {
			sec, have := s.registry.GetAccountSecurity(a.Requester)
			if !have || strings.TrimSpace(sec.EngineSecret) == "" {
				return "", "", errors.New("原发件人会话已失效且未托管密码，请重新登录后再提交审批")
			}
			var err error
			pwd, err = s.decryptSecret(sec.EngineSecret)
			if err != nil {
				return "", "", fmt.Errorf("原发件人凭据无法解密：%v", err)
			}
		}
		var err error
		svc, err = jmap.NewMailService(ctx, s.cfg.EngineURL, a.Requester, pwd)
		if err != nil {
			return "", "", err
		}
	}

	// 重新套用单封收件人上限与当日外发限额。
	maxRecipients := 100
	dailyLimit := 0
	quotaKey := a.Requester
	if hasAcct {
		if acct.MaxRecipients > 0 {
			maxRecipients = acct.MaxRecipients
		}
		dailyLimit = acct.DailySendLimit
	}
	if a.Shared {
		quotaKey = "shared:" + a.Mailbox
		if sh, ok := s.registry.GetSharedMailbox(a.Mailbox); ok {
			if sh.MaxRecipients > 0 {
				maxRecipients = sh.MaxRecipients
			}
			dailyLimit = sh.DailySendLimit
		}
	}
	totalRecipients := len(a.To) + len(a.Cc) + len(a.Bcc)
	if totalRecipients > maxRecipients {
		return "", "", fmt.Errorf("收件人总数超过单封上限 %d", maxRecipients)
	}
	day := todayCST()
	used, allowed := s.registry.ConsumeSendQuota(quotaKey, day, dailyLimit)
	if !allowed {
		return "", "", fmt.Errorf("今日外发已达上限（%d 封，已用 %d 封）", dailyLimit, used)
	}
	refund := func() { s.registry.RefundSendQuota(quotaKey, day) }

	out := jmap.Outgoing{
		To: append([]string(nil), a.To...), Cc: append([]string(nil), a.Cc...), Bcc: append([]string(nil), a.Bcc...),
		Subject: a.Subject, Text: a.Text, DraftID: a.DraftID,
	}
	for _, att := range a.Attachments {
		out.Attachments = append(out.Attachments, jmap.Attachment{BlobID: att.BlobID, Name: att.Name, Type: att.Type, Size: att.Size})
	}
	if a.Shared {
		out.Sender = a.Requester
		out.SharedActor = a.Requester
	}
	var hold time.Duration
	if strings.TrimSpace(a.ScheduledAt) != "" {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(a.ScheduledAt)); err == nil && t.After(time.Now().Add(2*time.Second)) {
			hold = time.Until(t)
			if hold > 30*24*time.Hour {
				hold = 30 * 24 * time.Hour
			}
		}
	} else if a.UndoSeconds > 0 {
		sec := a.UndoSeconds
		if sec > 300 {
			sec = 300
		}
		hold = time.Duration(sec) * time.Second
	}
	var res jmap.SendResult
	var sendErr error
	if a.CryptoMode != "" && a.CryptoMode != "off" {
		raw, berr := s.buildCryptoRaw(ctx, svc, a.Mailbox, a.Requester, out, a.CryptoMode)
		if berr != nil {
			refund()
			return "", "", berr
		}
		res, sendErr = svc.SendRawWithHold(ctx, raw, out, hold)
	} else {
		res, sendErr = svc.SendWithHold(ctx, out, hold)
	}
	if sendErr != nil {
		refund()
		return "", "", sendErr
	}
	return res.SubmissionID, res.SendAt, nil
}
