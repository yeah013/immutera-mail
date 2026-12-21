package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"
)

// DLPRule 是租户级外发数据防泄漏规则。三种类型：
// keyword（敏感词）、regex（正则，如身份证号/合同金额/源码特征）、attachment（附件扩展名/MIME）。
type DLPRule struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"` // keyword | regex | attachment
	Enabled     bool     `json:"enabled"`
	Severity    string   `json:"severity,omitempty"` // low | medium | high
	Action      string   `json:"action"`             // block | redact | approve
	Keywords    []string `json:"keywords,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
	MimeTypes   []string `json:"mime_types,omitempty"`
	Mask        string   `json:"mask,omitempty"`
}

// DLPPolicy 是租户级 DLP 策略；InternalOnlyDepartments 中的部门只能向本租户域名内地址发信。
type DLPPolicy struct {
	TenantID                string    `json:"tenant_id,omitempty"`
	Enabled                 bool      `json:"enabled"`
	Rules                   []DLPRule `json:"rules,omitempty"`
	InternalOnlyDepartments []string  `json:"internal_only_departments,omitempty"`
	UpdatedAt               time.Time `json:"updated_at,omitempty"`
}

// DLPApprovalHit 记录一次外发命中的规则摘要，供审批人与审计查看。
type DLPApprovalHit struct {
	RuleID   string `json:"rule_id,omitempty"`
	RuleName string `json:"rule_name"`
	RuleType string `json:"rule_type"`
	Action   string `json:"action"`
	Severity string `json:"severity,omitempty"`
	Field    string `json:"field,omitempty"` // subject | body | attachment | recipient
	Count    int    `json:"count,omitempty"`
}

// DLPApprovalAttachment 保存审批通过后重新发信所需的附件描述（blob 已上传到引擎）。
type DLPApprovalAttachment struct {
	BlobID string `json:"blob_id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
}

// DLPApproval 是一次因 DLP 规则被转交审批的外发请求；审批通过后由网关用原发件人凭据重放发送。
type DLPApproval struct {
	ID           string                  `json:"id"`
	TenantID     string                  `json:"tenant_id"`
	Requester    string                  `json:"requester"`
	Mailbox      string                  `json:"mailbox"`
	Shared       bool                    `json:"shared,omitempty"`
	SharedRole   string                  `json:"shared_role,omitempty"`
	ReplyTo      string                  `json:"reply_to,omitempty"`
	DraftID      string                  `json:"draft_id,omitempty"`
	Subject      string                  `json:"subject"`
	Text         string                  `json:"text"`
	To           []string                `json:"to"`
	Cc           []string                `json:"cc,omitempty"`
	Bcc          []string                `json:"bcc,omitempty"`
	Attachments  []DLPApprovalAttachment `json:"attachments,omitempty"`
	UndoSeconds  int                     `json:"undo_seconds,omitempty"`
	ScheduledAt  string                  `json:"scheduled_at,omitempty"`
	CryptoMode   string                  `json:"crypto_mode,omitempty"`
	Hits         []DLPApprovalHit        `json:"hits,omitempty"`
	Status       string                  `json:"status"` // pending | rejected | sent | failed | canceled
	CreatedAt    time.Time               `json:"created_at"`
	DecidedAt    time.Time               `json:"decided_at,omitempty"`
	DecidedBy    string                  `json:"decided_by,omitempty"`
	DecisionNote string                  `json:"decision_note,omitempty"`
	SubmissionID string                  `json:"submission_id,omitempty"`
	SendError    string                  `json:"send_error,omitempty"`
}

func cloneDLPPolicy(p DLPPolicy) DLPPolicy {
	out := p
	out.Rules = make([]DLPRule, len(p.Rules))
	for i, r := range p.Rules {
		out.Rules[i] = r
		out.Rules[i].Keywords = append([]string(nil), r.Keywords...)
		out.Rules[i].Extensions = append([]string(nil), r.Extensions...)
		out.Rules[i].MimeTypes = append([]string(nil), r.MimeTypes...)
	}
	out.InternalOnlyDepartments = append([]string(nil), p.InternalOnlyDepartments...)
	return out
}

func cloneDLPApproval(a DLPApproval) DLPApproval {
	out := a
	out.To = append([]string(nil), a.To...)
	out.Cc = append([]string(nil), a.Cc...)
	out.Bcc = append([]string(nil), a.Bcc...)
	out.Attachments = append([]DLPApprovalAttachment(nil), a.Attachments...)
	out.Hits = append([]DLPApprovalHit(nil), a.Hits...)
	return out
}

// GetDLPPolicy 返回租户 DLP 策略副本；未配置时返回关闭状态的空策略。
func (r *Registry) GetDLPPolicy(tenantID string) DLPPolicy {
	tid := normalizeTenantID(tenantID)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if p, ok := r.dlpPolicies[tid]; ok && p != nil {
		return cloneDLPPolicy(*p)
	}
	return DLPPolicy{TenantID: tid}
}

// SaveDLPPolicy 保存租户 DLP 策略并写回持久化存储。
func (r *Registry) SaveDLPPolicy(policy DLPPolicy) DLPPolicy {
	policy.TenantID = normalizeTenantID(policy.TenantID)
	policy.Rules = append([]DLPRule(nil), policy.Rules...)
	policy.InternalOnlyDepartments = append([]string(nil), policy.InternalOnlyDepartments...)
	policy.UpdatedAt = time.Now().UTC()
	cp := cloneDLPPolicy(policy)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dlpPolicies[cp.TenantID] = &cp
	r.saveLocked()
	return cloneDLPPolicy(cp)
}

func newDLPApprovalID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "apr_" + hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405")))
	}
	return "apr_" + hex.EncodeToString(b[:])
}

// AddDLPApproval 新增一条待审批外发请求，返回带编号的副本。
func (r *Registry) AddDLPApproval(a DLPApproval) DLPApproval {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.TrimSpace(a.ID) == "" {
		a.ID = newDLPApprovalID()
	}
	a.TenantID = normalizeTenantID(a.TenantID)
	a.Requester = strings.ToLower(strings.TrimSpace(a.Requester))
	a.Mailbox = strings.ToLower(strings.TrimSpace(a.Mailbox))
	if a.Status == "" {
		a.Status = "pending"
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	cp := cloneDLPApproval(a)
	r.dlpApprovals = append(r.dlpApprovals, &cp)
	if len(r.dlpApprovals) > 500 {
		r.dlpApprovals = r.dlpApprovals[len(r.dlpApprovals)-500:]
	}
	r.saveLocked()
	return cloneDLPApproval(cp)
}

// GetDLPApproval 按编号读取审批单副本。
func (r *Registry) GetDLPApproval(id string) (DLPApproval, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, a := range r.dlpApprovals {
		if a.ID == id {
			return cloneDLPApproval(*a), true
		}
	}
	return DLPApproval{}, false
}

// ListDLPApprovals 列出审批单（新→旧）。tenantID 非空按租户过滤，requester 非空按申请人过滤。
func (r *Registry) ListDLPApprovals(tenantID, requester string) []DLPApproval {
	tid := strings.TrimSpace(tenantID)
	if tid != "" {
		tid = normalizeTenantID(tid)
	}
	req := strings.ToLower(strings.TrimSpace(requester))
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]DLPApproval, 0, len(r.dlpApprovals))
	for _, a := range r.dlpApprovals {
		if tid != "" && normalizeTenantID(a.TenantID) != tid {
			continue
		}
		if req != "" && strings.ToLower(a.Requester) != req {
			continue
		}
		out = append(out, cloneDLPApproval(*a))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// MutateDLPApproval 在写锁内原子更新审批单；fn 返回错误时不修改、不落盘。
func (r *Registry) MutateDLPApproval(id string, fn func(*DLPApproval) error) (DLPApproval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.dlpApprovals {
		if a.ID != id {
			continue
		}
		next := cloneDLPApproval(*a)
		if err := fn(&next); err != nil {
			return DLPApproval{}, err
		}
		*a = next
		r.saveLocked()
		return cloneDLPApproval(*a), nil
	}
	return DLPApproval{}, errors.New("审批单不存在")
}
