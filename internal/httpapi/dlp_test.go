package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

type dlpMockEngine struct {
	mu           sync.Mutex
	srv          *httptest.Server
	emailCreates []map[string]any
	submissions  []map[string]any
	seq          int
}

func newDLPMockEngine(t *testing.T) *dlpMockEngine {
	t.Helper()
	m := &dlpMockEngine{}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *dlpMockEngine) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/.well-known/jmap" {
		writeJSON(w, http.StatusOK, map[string]any{
			"apiUrl":      m.srv.URL + "/jmap/",
			"downloadUrl": m.srv.URL + "/jmap/download/{accountId}/{blobId}/{name}?type={type}",
			"state":       "dlp-test",
			"primaryAccounts": map[string]any{
				"urn:ietf:params:jmap:mail":       "acc-1",
				"urn:ietf:params:jmap:submission": "acc-1",
			},
			"accounts": map[string]any{"acc-1": map[string]any{}},
		})
		return
	}
	if r.URL.Path != "/jmap/" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	user, _, _ := r.BasicAuth()
	var body struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	responses := make([]any, 0, len(body.MethodCalls))
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, call := range body.MethodCalls {
		var name string
		var args map[string]any
		_ = json.Unmarshal(call[0], &name)
		_ = json.Unmarshal(call[1], &args)
		result := map[string]any{}
		switch name {
		case "Mailbox/get":
			result["list"] = []map[string]any{
				{"id": "mb-inbox", "name": "Inbox", "role": "inbox"},
				{"id": "mb-drafts", "name": "Drafts", "role": "drafts"},
				{"id": "mb-sent", "name": "Sent", "role": "sent"},
			}
		case "Identity/get":
			result["list"] = []map[string]any{{"id": "id-1", "email": user, "name": user}}
		case "Email/set":
			if create, ok := args["create"].(map[string]any); ok {
				m.seq++
				out := map[string]any{}
				for k, v := range create {
					if em, ok := v.(map[string]any); ok {
						m.emailCreates = append(m.emailCreates, em)
					}
					out[k] = map[string]any{"id": fmt.Sprintf("draft-%d", m.seq)}
				}
				result["created"] = out
			}
			result["updated"] = map[string]any{}
		case "Email/get":
			result["list"] = []any{}
		case "EmailSubmission/set":
			m.seq++
			subID := fmt.Sprintf("sub-%d", m.seq)
			if create, ok := args["create"].(map[string]any); ok {
				for _, v := range create {
					if sub, ok := v.(map[string]any); ok {
						m.submissions = append(m.submissions, sub)
					}
				}
			}
			result["created"] = map[string]any{"sub": map[string]any{
				"id": subID, "sendAt": time.Now().UTC().Format(time.RFC3339), "undoStatus": "final",
			}}
		default:
			result["list"] = []any{}
			result["ids"] = []string{}
		}
		responses = append(responses, []any{name, result, fmt.Sprintf("c%d", i)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"methodResponses": responses})
}

func newDLPServer(t *testing.T, eng *dlpMockEngine) *Server {
	t.Helper()
	cfg := config.Config{
		Secret:        "dlp-test-secret",
		Version:       "1.7.0",
		StateFile:     filepath.Join(t.TempDir(), "registry.json"),
		ArchiveDir:    filepath.Join(t.TempDir(), "archive"),
		EngineUser:    "root@example.test",
		EngineURL:     eng.srv.URL,
		EngineAccount: "acc-1",
	}
	return New(cfg, "")
}

func dlpSeedUser(t *testing.T, s *Server, addr, pwd, dept, role string) {
	t.Helper()
	if _, ok := s.registry.GetDomain("example.test"); !ok {
		if _, err := s.registry.UpsertDomain(store.Domain{Name: "example.test", Status: "active", State: store.StateSynced}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.registry.UpsertAccount(store.Account{
		Address: addr, Domain: "example.test", DisplayName: addr, Department: dept, Role: role, State: store.StateSynced,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.storeGatewayCredentials(addr, pwd); err != nil {
		t.Fatal(err)
	}
	s.creds.Put(addr, pwd, time.Hour)
}

func dlpSavePolicy(t *testing.T, s *Server, actor string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, s.handleDLPPolicySave, actor, http.MethodPut, "/api/v1/dlp/policy", body, nil)
}

func TestDLPBlockRedactApproveFlow(t *testing.T) {
	eng := newDLPMockEngine(t)
	s := newDLPServer(t, eng)
	const user = "user@example.test"
	const root = "root@example.test"
	dlpSeedUser(t, s, user, "MainPass-123!", "Sales", "")

	// 普通用户不能管理 DLP，也不能审批
	rec := doJSON(t, s.handleDLPOverview, user, http.MethodGet, "/api/v1/dlp", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("user overview = %d, want 403", rec.Code)
	}
	rec = dlpSavePolicy(t, s, user, map[string]any{"enabled": true})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("user save policy = %d, want 403", rec.Code)
	}

	// 保存策略：敏感词拦截 + 关键词脱敏 + 身份证号转审批
	rec = dlpSavePolicy(t, s, root, map[string]any{
		"enabled": true,
		"rules": []map[string]any{
			{"name": "绝密拦截", "type": "keyword", "enabled": true, "action": "block", "severity": "high", "keywords": []string{"绝密", "TopSecret"}},
			{"name": "内部价脱敏", "type": "keyword", "enabled": true, "action": "redact", "severity": "medium", "keywords": []string{"内部价"}, "mask": "***"},
			{"name": "身份证审批", "type": "regex", "enabled": true, "action": "approve", "severity": "high",
				"pattern": `[1-9]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[0-9Xx]`},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save policy = %d %s", rec.Code, rec.Body.String())
	}

	// 1) 拦截：返回 422，不产生草稿/提交
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "绝密报价", "text": "绝密内容",
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "DLP_BLOCKED") || !strings.Contains(rec.Body.String(), "绝密拦截") {
		t.Fatalf("blocked send = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.emailCreates) != 0 || len(eng.submissions) != 0 {
		t.Fatalf("blocked mail should not reach engine, creates=%d subs=%d", len(eng.emailCreates), len(eng.submissions))
	}

	// 2) 脱敏：放行，但正文里的“内部价”被替换为 ***
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "报价单", "text": "内部价 999 元，欢迎联系",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("redact send = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.emailCreates) != 1 || len(eng.submissions) != 1 {
		t.Fatalf("redacted mail should be sent, creates=%d subs=%d", len(eng.emailCreates), len(eng.submissions))
	}
	bodyValues, _ := eng.emailCreates[0]["bodyValues"].(map[string]any)
	bodyPart, _ := bodyValues["body"].(map[string]any)
	sentText, _ := bodyPart["value"].(string)
	if strings.Contains(sentText, "内部价") || !strings.Contains(sentText, "***") {
		t.Fatalf("sent text not redacted: %q", sentText)
	}

	// 3) 审批：命中身份证号后返回待审批，不直接发信
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "身份证复印件", "text": "身份证号 110105199001011234 请查收",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending_approval":true`) {
		t.Fatalf("approve request send = %d %s", rec.Code, rec.Body.String())
	}
	var pend struct {
		ApprovalID string `json:"approval_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pend)
	if pend.ApprovalID == "" {
		t.Fatal("missing approval_id")
	}
	if len(eng.submissions) != 1 {
		t.Fatalf("pending approval should not send, subs=%d", len(eng.submissions))
	}
	// 普通用户不能审批
	rec = doJSON(t, s.handleDLPApprovalDecide, user, http.MethodPost, "/api/v1/dlp/approvals/"+pend.ApprovalID+"/decide",
		map[string]any{"decision": "approve"}, map[string]string{"id": pend.ApprovalID})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("user decide = %d, want 403", rec.Code)
	}
	// 管理员驳回
	rec = doJSON(t, s.handleDLPApprovalDecide, root, http.MethodPost, "/api/v1/dlp/approvals/"+pend.ApprovalID+"/decide",
		map[string]any{"decision": "reject", "note": "收件方不应收到身份证"}, map[string]string{"id": pend.ApprovalID})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"rejected"`) {
		t.Fatalf("reject = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.submissions) != 1 {
		t.Fatalf("rejected approval should not send, subs=%d", len(eng.submissions))
	}

	// 4) 再提交一次并撤回
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "再次提交", "text": "身份证号 110105199001011234",
	}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &pend)
	rec = doJSON(t, s.handleDLPApprovalCancel, user, http.MethodPost, "/api/v1/dlp/approvals/"+pend.ApprovalID+"/cancel", nil, map[string]string{"id": pend.ApprovalID})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"canceled"`) {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}

	// 5) 再提交一次，管理员通过：即使会话凭据已清除，也应使用托管凭据重放发送
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "身份证审批通过", "text": "身份证号 110105199001011234",
	}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &pend)
	s.creds.Delete(user)
	rec = doJSON(t, s.handleDLPApprovalDecide, root, http.MethodPost, "/api/v1/dlp/approvals/"+pend.ApprovalID+"/decide",
		map[string]any{"decision": "approve", "note": "已核验"}, map[string]string{"id": pend.ApprovalID})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"sent"`) || !strings.Contains(rec.Body.String(), `"submission_id":"sub-`) {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.submissions) != 2 {
		t.Fatalf("approved mail should be sent, subs=%d", len(eng.submissions))
	}
	// 重复审批被拒绝
	rec = doJSON(t, s.handleDLPApprovalDecide, root, http.MethodPost, "/api/v1/dlp/approvals/"+pend.ApprovalID+"/decide",
		map[string]any{"decision": "approve"}, map[string]string{"id": pend.ApprovalID})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate decide = %d, want 409", rec.Code)
	}
	// 我的审批记录
	rec = doJSON(t, s.handleDLPMyApprovals, user, http.MethodGet, "/api/v1/dlp/approvals/mine", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), pend.ApprovalID) {
		t.Fatalf("my approvals = %d %s", rec.Code, rec.Body.String())
	}
	// 审批概览与审计
	rec = doJSON(t, s.handleDLPOverview, root, http.MethodGet, "/api/v1/dlp", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending_approvals":0`) || !strings.Contains(rec.Body.String(), "身份证审批") {
		t.Fatalf("overview = %d %s", rec.Code, rec.Body.String())
	}
	audit := s.registry.ListAudit(200)
	joined := ""
	for _, a := range audit {
		joined += a.Action + ";"
	}
	for _, want := range []string{"dlp.policy_update", "dlp.block", "dlp.redact", "dlp.approve_request", "dlp.approval_reject", "dlp.approval_cancel", "dlp.approval_sent"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("audit missing %s: %s", want, joined)
		}
	}
}

func TestDLPAttachmentRuleAndDepartmentInternalOnly(t *testing.T) {
	eng := newDLPMockEngine(t)
	s := newDLPServer(t, eng)
	const user = "user@example.test"
	const root = "root@example.test"
	dlpSeedUser(t, s, user, "MainPass-123!", "Sales", "")

	// 附件规则不支持脱敏
	rec := dlpSavePolicy(t, s, root, map[string]any{
		"enabled": true,
		"rules": []map[string]any{
			{"name": "压缩包", "type": "attachment", "enabled": true, "action": "redact", "extensions": []string{"zip"}},
		},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("attachment redact policy = %d, want 400", rec.Code)
	}
	// 无效正则被拒绝
	rec = dlpSavePolicy(t, s, root, map[string]any{
		"enabled": true,
		"rules": []map[string]any{
			{"name": "坏正则", "type": "regex", "enabled": true, "action": "block", "pattern": "(unclosed"},
		},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad regex policy = %d, want 400", rec.Code)
	}
	// 保存：zip 拦截 + Sales 部门仅限内部
	rec = dlpSavePolicy(t, s, root, map[string]any{
		"enabled":                   true,
		"internal_only_departments": []string{"Sales"},
		"rules": []map[string]any{
			{"name": "压缩包拦截", "type": "attachment", "enabled": true, "action": "block", "severity": "medium", "extensions": []string{"ZIP", ".rar"}, "mime_types": []string{"application/x-7z-compressed"}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save attachment policy = %d %s", rec.Code, rec.Body.String())
	}
	// 外域收件人：部门限制拦截
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "报价", "text": "正文",
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "部门仅限内部收发") {
		t.Fatalf("dept restriction = %d %s", rec.Code, rec.Body.String())
	}
	// 内域收件人：放行
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"colleague@example.test"}, "subject": "内部通知", "text": "正文",
	}, nil)
	if rec.Code != http.StatusOK || len(eng.submissions) != 1 {
		t.Fatalf("internal send = %d %s subs=%d", rec.Code, rec.Body.String(), len(eng.submissions))
	}
	// 附件类型命中：即便收件人是内部也拦截
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"colleague@example.test"}, "subject": "资料", "text": "见附件",
		"attachments": []map[string]any{{"blob_id": "blob-1", "name": "secret.ZIP", "type": "application/zip", "size": 123}},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "压缩包拦截") {
		t.Fatalf("attachment block = %d %s", rec.Code, rec.Body.String())
	}
	// MIME 规则命中（无扩展名）
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"colleague@example.test"}, "subject": "资料", "text": "见附件",
		"attachments": []map[string]any{{"blob_id": "blob-2", "name": "archive.bin", "type": "application/x-7z-compressed", "size": 123}},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mime block = %d %s", rec.Code, rec.Body.String())
	}
	// 关闭 DLP 后不受部门限制
	rec = dlpSavePolicy(t, s, root, map[string]any{"enabled": false, "internal_only_departments": []string{"Sales"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("disable policy = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleMailSend, user, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"buyer@client.test"}, "subject": "恢复外发", "text": "正文",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disabled dlp send = %d %s", rec.Code, rec.Body.String())
	}
}

func TestDLPPresetsCompileAndTenantAdminScope(t *testing.T) {
	for _, p := range dlpPresetList {
		if p.Type == dlpTypeRegex {
			rule := store.DLPRule{ID: p.ID, Name: p.Name, Type: p.Type, Enabled: true, Action: p.Action, Severity: p.Severity, Pattern: p.Pattern}
			if _, err := validateDLPPolicy(store.DLPPolicy{Enabled: true, Rules: []store.DLPRule{rule}}); err != nil {
				t.Fatalf("preset %s invalid: %v", p.ID, err)
			}
		}
	}
	eng := newDLPMockEngine(t)
	s := newDLPServer(t, eng)
	dlpSeedUser(t, s, "admin@example.test", "AdminPass-123!", "", "admin")
	dlpSeedUser(t, s, "user@example.test", "UserPass-123!", "", "")
	// 租户管理员可查看并保存本租户策略
	rec := doJSON(t, s.handleDLPOverview, "admin@example.test", http.MethodGet, "/api/v1/dlp", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tenant admin overview = %d %s", rec.Code, rec.Body.String())
	}
	rec = dlpSavePolicy(t, s, "admin@example.test", map[string]any{"enabled": true, "rules": []map[string]any{{"name": "禁词", "type": "keyword", "enabled": true, "action": "block", "keywords": []string{"x"}}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("tenant admin save = %d %s", rec.Code, rec.Body.String())
	}
	// 普通用户仍无权查看
	rec = doJSON(t, s.handleDLPOverview, "user@example.test", http.MethodGet, "/api/v1/dlp", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("normal user overview = %d, want 403", rec.Code)
	}
}
