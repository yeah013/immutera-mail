package httpapi

import (
	"context"
	"encoding/json"
	"io"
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

type archiveMockMessage struct {
	ID            string
	MailboxID     string
	BlobID        string
	Raw           string
	ReceivedAt    string
	Subject       string
	From          string
	To            string
	Body          string
	Sent          bool
	HasAttachment bool
}

type archiveMockEngine struct {
	mu       sync.Mutex
	accounts map[string]map[string]any // email -> {id,password,mailboxes,messages}
	srv      *httptest.Server
}

func newArchiveMockEngine(t *testing.T, accounts map[string]map[string]any) *archiveMockEngine {
	t.Helper()
	m := &archiveMockEngine{accounts: accounts}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *archiveMockEngine) findMsg(blob string) *archiveMockMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		msgs, _ := a["messages"].([]archiveMockMessage)
		for i := range msgs {
			if msgs[i].BlobID == blob {
				return &msgs[i]
			}
		}
	}
	return nil
}

func (m *archiveMockEngine) auth(r *http.Request) (map[string]any, bool) {
	user, pass, ok := r.BasicAuth()
	if !ok {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for email, a := range m.accounts {
		if strings.EqualFold(email, user) && a["password"] == pass {
			return a, true
		}
	}
	return nil, false
}

func (m *archiveMockEngine) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/.well-known/jmap" {
		a, ok := m.auth(r)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		acctID, _ := a["id"].(string)
		writeJSON(w, http.StatusOK, map[string]any{
			"apiUrl":          m.srv.URL + "/jmap/",
			"downloadUrl":     m.srv.URL + "/jmap/download/{accountId}/{blobId}/{name}?type={type}",
			"state":           "archive-test",
			"primaryAccounts": map[string]any{"urn:ietf:params:jmap:mail": acctID},
			"accounts":        map[string]any{acctID: map[string]any{}},
		})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/jmap/download/") {
		a, ok := m.auth(r)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/jmap/download/"), "/")
		if len(parts) < 3 || parts[0] != a["id"] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		m.mu.Lock()
		var raw string
		for _, acc := range m.accounts {
			msgs, _ := acc["messages"].([]archiveMockMessage)
			for _, msg := range msgs {
				if msg.BlobID == parts[1] {
					raw = msg.Raw
				}
			}
		}
		m.mu.Unlock()
		if raw == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte(raw))
		return
	}
	if r.URL.Path != "/jmap/" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	a, ok := m.auth(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	responses := make([]any, 0, len(body.MethodCalls))
	for i, call := range body.MethodCalls {
		var name string
		var args map[string]any
		_ = json.Unmarshal(call[0], &name)
		_ = json.Unmarshal(call[1], &args)
		result := map[string]any{}
		switch name {
		case "Mailbox/get":
			boxes, _ := a["mailboxes"].([]map[string]any)
			result["list"] = boxes
		case "Email/query":
			filter, _ := args["filter"].(map[string]any)
			boxID, _ := filter["inMailbox"].(string)
			limit := 50
			if v, ok := args["limit"].(float64); ok {
				limit = int(v)
			}
			position := 0
			if v, ok := args["position"].(float64); ok {
				position = int(v)
			}
			msgs, _ := a["messages"].([]archiveMockMessage)
			ids := make([]string, 0)
			for _, msg := range msgs {
				if boxID == "" || msg.MailboxID == boxID {
					ids = append(ids, msg.ID)
				}
			}
			total := len(ids)
			start := position
			if start > total {
				start = total
			}
			end := start + limit
			if end > total {
				end = total
			}
			result["ids"] = ids[start:end]
			result["total"] = total
		case "Email/get":
			msgs, _ := a["messages"].([]archiveMockMessage)
			idSet := map[string]bool{}
			if rawIDs, ok := args["ids"].([]any); ok {
				for _, v := range rawIDs {
					if s, ok := v.(string); ok {
						idSet[s] = true
					}
				}
			}
			list := make([]any, 0)
			for _, msg := range msgs {
				if !idSet[msg.ID] {
					continue
				}
				kw := map[string]any{"$seen": true}
				if msg.Sent {
					kw["$sent"] = true
				}
				list = append(list, map[string]any{
					"id": msg.ID, "threadId": "thr-" + msg.ID, "blobId": msg.BlobID,
					"messageId":  []string{"<" + msg.ID + "@example.test>"},
					"subject":    msg.Subject,
					"from":       []any{map[string]any{"name": "", "email": msg.From}},
					"to":         []any{map[string]any{"name": "", "email": msg.To}},
					"cc":         []any{},
					"receivedAt": msg.ReceivedAt, "sentAt": msg.ReceivedAt,
					"size": len(msg.Raw), "hasAttachment": msg.HasAttachment,
					"keywords": kw, "mailboxIds": map[string]any{msg.MailboxID: true},
					"textBody": []any{map[string]any{"partId": "t1"}},
					"htmlBody": []any{}, "bodyValues": map[string]any{"t1": map[string]any{"value": msg.Body}},
					"attachments": []any{},
				})
			}
			result["list"] = list
		default:
			result["ids"] = []string{}
			result["list"] = []any{}
		}
		responses = append(responses, []any{name, result, "c" + string(rune('0'+i))})
	}
	writeJSON(w, http.StatusOK, map[string]any{"methodResponses": responses})
}

func newArchiveServer(t *testing.T, eng *archiveMockEngine) *Server {
	t.Helper()
	cfg := config.Config{
		Secret:                 "archive-test-secret",
		Version:                "1.6.0",
		StateFile:              filepath.Join(t.TempDir(), "registry.json"),
		ArchiveDir:             filepath.Join(t.TempDir(), "archive"),
		ArchiveEnabled:         false, // 测试里手动触发同步，避免后台轮询竞态
		ArchiveRetentionYears:  5,
		ArchiveMaxMessageBytes: 1 << 20,
		EngineUser:             "root@example.test",
	}
	if eng != nil {
		cfg.EngineURL = eng.srv.URL
		cfg.EngineAccount = "acc-user"
	}
	return New(cfg, "")
}

func archiveSeedAccount(t *testing.T, s *Server, addr, pwd string) {
	t.Helper()
	if _, ok := s.registry.GetDomain("example.test"); !ok {
		if _, err := s.registry.UpsertDomain(store.Domain{Name: "example.test", Status: "active", State: store.StateSynced}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.registry.UpsertAccount(store.Account{Address: addr, Domain: "example.test", DisplayName: "User", State: store.StateSynced}); err != nil {
		t.Fatal(err)
	}
	if err := s.storeGatewayCredentials(addr, pwd); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveSyncSearchExportAndSettings(t *testing.T) {
	now := time.Now().UTC()
	recent := now.Add(-2 * time.Hour).Format(time.RFC3339)
	eng := newArchiveMockEngine(t, map[string]map[string]any{
		"user@example.test": {
			"id": "acc-user", "password": "MainPass-123!",
			"mailboxes": []map[string]any{
				{"id": "mb-in", "name": "Inbox", "role": "inbox", "totalEmails": 1},
				{"id": "mb-sent", "name": "Sent", "role": "sent", "totalEmails": 1},
				{"id": "mb-draft", "name": "Drafts", "role": "drafts", "totalEmails": 1},
			},
			"messages": []archiveMockMessage{
				{ID: "m1", MailboxID: "mb-in", BlobID: "blob1", Raw: "From: boss@client.test\r\nTo: user@example.test\r\nSubject: 合同发票\r\n\r\n请查收 50000 元合同发票",
					ReceivedAt: recent, Subject: "合同发票", From: "boss@client.test", To: "user@example.test", Body: "请查收 50000 元合同发票 发票编号 INV-2026"},
				{ID: "m2", MailboxID: "mb-sent", BlobID: "blob2", Raw: "From: user@example.test\r\nTo: buyer@client.test\r\nSubject: 报价单\r\n\r\n报价明细见附件",
					ReceivedAt: recent, Subject: "报价单", From: "user@example.test", To: "buyer@client.test", Body: "报价明细见附件", Sent: true},
				{ID: "m3", MailboxID: "mb-draft", BlobID: "blob3", Raw: "draft", ReceivedAt: recent, Subject: "草稿", From: "user@example.test", To: "x@client.test", Body: "draft"},
			},
		},
	})
	s := newArchiveServer(t, eng)
	archiveSeedAccount(t, s, "user@example.test", "MainPass-123!")
	// 共享邮箱同样纳入归档
	pwdEnc, _ := s.encryptSecret("SharedPass-123!")
	if _, err := s.registry.UpsertSharedMailbox(store.SharedMailbox{
		Address: "sales@example.test", DisplayName: "Sales", TenantID: "default", Secret: pwdEnc,
	}); err != nil {
		t.Fatal(err)
	}
	eng.accounts["sales@example.test"] = map[string]any{
		"id": "acc-sales", "password": "SharedPass-123!",
		"mailboxes": []map[string]any{{"id": "s-in", "name": "Inbox", "role": "inbox", "totalEmails": 1}},
		"messages": []archiveMockMessage{
			{ID: "s1", MailboxID: "s-in", BlobID: "sblob1", Raw: "From: lead@client.test\r\nTo: sales@example.test\r\nSubject: 询价\r\n\r\n采购 200 台",
				ReceivedAt: recent, Subject: "询价", From: "lead@client.test", To: "sales@example.test", Body: "采购 200 台"},
		},
	}

	// 手动同步
	rec := doJSON(t, s.handleArchiveSync, "root@example.test", http.MethodPost, "/api/v1/archive/sync", map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync = %d %s", rec.Code, rec.Body.String())
	}
	var sum archiveSyncSummary
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	if sum.Archived != 3 || sum.Errors != 0 {
		t.Fatalf("sync summary = %+v, want archived=3 errors=0", sum)
	}
	// 再次同步不重复入库
	rec = doJSON(t, s.handleArchiveSync, "root@example.test", http.MethodPost, "/api/v1/archive/sync", map[string]any{}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	if sum.Archived != 0 {
		t.Fatalf("second sync archived = %d, want 0", sum.Archived)
	}

	// 检索：中文全文命中主题与正文
	rec = doJSON(t, s.handleArchiveSearch, "root@example.test", http.MethodGet, "/api/v1/archive/search?q=发票", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search = %d %s", rec.Code, rec.Body.String())
	}
	var sr struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if sr.Total != 1 || len(sr.Items) != 1 || sr.Items[0]["subject"] != "合同发票" || sr.Items[0]["direction"] != "inbound" {
		t.Fatalf("search result = %+v", sr)
	}
	if _, hasBody := sr.Items[0]["body_text"]; hasBody {
		t.Fatal("search result should not include body_text")
	}
	id := sr.Items[0]["id"].(string)

	// 方向过滤：外发
	rec = doJSON(t, s.handleArchiveSearch, "root@example.test", http.MethodGet, "/api/v1/archive/search?direction=outbound", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if sr.Total != 1 || sr.Items[0]["subject"] != "报价单" {
		t.Fatalf("outbound search = %+v", sr)
	}
	// 账户过滤：共享邮箱
	rec = doJSON(t, s.handleArchiveSearch, "root@example.test", http.MethodGet, "/api/v1/archive/search?account=sales@example.test", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if sr.Total != 1 || sr.Items[0]["subject"] != "询价" {
		t.Fatalf("shared mailbox search = %+v", sr)
	}

	// 详情包含正文
	rec = doJSON(t, s.handleArchiveDetail, "root@example.test", http.MethodGet, "/api/v1/archive/messages/"+id, nil, map[string]string{"id": id})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "INV-2026") {
		t.Fatalf("detail = %d %s", rec.Code, rec.Body.String())
	}
	// 原始邮件下载
	rec = doJSON(t, s.handleArchiveRaw, "root@example.test", http.MethodGet, "/api/v1/archive/messages/"+id+"/raw", nil, map[string]string{"id": id})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Subject: 合同发票") {
		t.Fatalf("raw = %d %q", rec.Code, rec.Body.String())
	}

	// 导出 CSV 与 MBOX
	rec = doJSON(t, s.handleArchiveExport, "root@example.test", http.MethodGet, "/api/v1/archive/export?format=csv&q=发票", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "合同发票") || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv export = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleArchiveExport, "root@example.test", http.MethodGet, "/api/v1/archive/export?format=mbox", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "From MAILER-DAEMON") || !strings.Contains(rec.Body.String(), "Subject: 报价单") {
		t.Fatalf("mbox export = %d %s", rec.Code, rec.Body.String()[:minInt(200, rec.Body.Len())])
	}

	// 法务保留开关
	rec = doJSON(t, s.handleArchiveHold, "root@example.test", http.MethodPost, "/api/v1/archive/messages/"+id+"/hold", map[string]any{"hold": true}, map[string]string{"id": id})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"legal_hold":true`) {
		t.Fatalf("hold = %d %s", rec.Code, rec.Body.String())
	}
	// 留存设置校验与保存
	rec = doJSON(t, s.handleArchiveSettingsSave, "root@example.test", http.MethodPut, "/api/v1/archive/settings", map[string]any{"retention_years": 11}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid retention = %d, want 400", rec.Code)
	}
	rec = doJSON(t, s.handleArchiveSettingsSave, "root@example.test", http.MethodPut, "/api/v1/archive/settings", map[string]any{"retention_years": 7, "legal_hold": false}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"retention_years":7`) {
		t.Fatalf("save settings = %d %s", rec.Code, rec.Body.String())
	}

	// 状态接口
	rec = doJSON(t, s.handleArchiveStatus, "root@example.test", http.MethodGet, "/api/v1/archive/status", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"messages":3`) || !strings.Contains(rec.Body.String(), `"covered_accounts":2`) {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}

	// 审计记录应包含下载/导出/法务保留
	var auditHit int
	for _, a := range s.registry.ListAudit(5000) {
		if strings.HasPrefix(a.Action, "archive.") {
			auditHit++
		}
	}
	if auditHit < 3 {
		t.Fatalf("archive audits = %d, want >= 3", auditHit)
	}
}

func TestArchiveRetentionRespectsLegalHold(t *testing.T) {
	now := time.Now().UTC()
	old := now.AddDate(-6, 0, 0).Format(time.RFC3339)
	eng := newArchiveMockEngine(t, map[string]map[string]any{
		"user@example.test": {
			"id": "acc-user", "password": "MainPass-123!",
			"mailboxes": []map[string]any{{"id": "mb-in", "name": "Inbox", "role": "inbox", "totalEmails": 2}},
			"messages": []archiveMockMessage{
				{ID: "old1", MailboxID: "mb-in", BlobID: "oldb1", Raw: "Subject: 六年前邮件一\r\n\r\n旧内容", ReceivedAt: old, Subject: "六年前邮件一", From: "a@client.test", To: "user@example.test", Body: "旧内容"},
				{ID: "old2", MailboxID: "mb-in", BlobID: "oldb2", Raw: "Subject: 六年前邮件二\r\n\r\n需保留", ReceivedAt: old, Subject: "六年前邮件二", From: "b@client.test", To: "user@example.test", Body: "需保留"},
				{ID: "new1", MailboxID: "mb-in", BlobID: "newb1", Raw: "Subject: 最近邮件\r\n\r\n新内容", ReceivedAt: now.Add(-time.Hour).Format(time.RFC3339), Subject: "最近邮件", From: "c@client.test", To: "user@example.test", Body: "新内容"},
			},
		},
	})
	s := newArchiveServer(t, eng)
	archiveSeedAccount(t, s, "user@example.test", "MainPass-123!")
	rec := doJSON(t, s.handleArchiveSync, "root@example.test", http.MethodPost, "/api/v1/archive/sync", map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync = %d %s", rec.Code, rec.Body.String())
	}
	// 给其中一封旧邮件设置法务保留
	rec = doJSON(t, s.handleArchiveSearch, "root@example.test", http.MethodGet, "/api/v1/archive/search?q=六年前邮件二", nil, nil)
	var sr struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if len(sr.Items) != 1 {
		t.Fatalf("expected hold target, got %+v", sr)
	}
	holdID := sr.Items[0]["id"].(string)
	doJSON(t, s.handleArchiveHold, "root@example.test", http.MethodPost, "/api/v1/archive/messages/"+holdID+"/hold", map[string]any{"hold": true}, map[string]string{"id": holdID})

	s.runArchiveRetention(context.Background())

	rec = doJSON(t, s.handleArchiveSearch, "root@example.test", http.MethodGet, "/api/v1/archive/search", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if len(sr.Items) != 2 {
		t.Fatalf("after retention expected 2 records (held old + new), got %d: %v", len(sr.Items), sr.Items)
	}
	titles := map[string]bool{}
	for _, it := range sr.Items {
		titles[it["subject"].(string)] = true
	}
	if titles["六年前邮件一"] || !titles["六年前邮件二"] || !titles["最近邮件"] {
		t.Fatalf("unexpected records after retention: %v", titles)
	}

	// 全局法务保留开启后，即使未单封保留也不清理
	doJSON(t, s.handleArchiveSettingsSave, "root@example.test", http.MethodPut, "/api/v1/archive/settings", map[string]any{"retention_years": 1, "legal_hold": true}, nil)
	// 构造一封两年前的邮件并使其不被单封保留
	eng.accounts["user@example.test"]["messages"] = append(eng.accounts["user@example.test"]["messages"].([]archiveMockMessage), archiveMockMessage{
		ID: "old3", MailboxID: "mb-in", BlobID: "oldb3", Raw: "Subject: 两年前邮件\r\n\r\n内容", ReceivedAt: now.AddDate(-2, 0, 0).Format(time.RFC3339),
		Subject: "两年前邮件", From: "d@client.test", To: "user@example.test", Body: "内容",
	})
	doJSON(t, s.handleArchiveSync, "root@example.test", http.MethodPost, "/api/v1/archive/sync", map[string]any{}, nil)
	s.runArchiveRetention(context.Background())
	rec = doJSON(t, s.handleArchiveSearch, "root@example.test", http.MethodGet, "/api/v1/archive/search?q=两年前邮件", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if len(sr.Items) != 1 {
		t.Fatalf("global legal hold should keep old message, got %d", len(sr.Items))
	}
}

func TestArchivePermissionsTenantScopeAndPendingCredentials(t *testing.T) {
	eng := newArchiveMockEngine(t, map[string]map[string]any{})
	s := newArchiveServer(t, eng)
	if _, err := s.registry.UpsertTenant(store.Tenant{ID: "acme", Name: "Acme", Slug: "acme", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.registry.UpsertDomain(store.Domain{Name: "acme.test", Status: "active", TenantID: "acme", State: store.StateSynced}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.registry.UpsertAccount(store.Account{Address: "auditor@acme.test", Domain: "acme.test", DisplayName: "Auditor", Role: "auditor", State: store.StateSynced}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.registry.UpsertAccount(store.Account{Address: "member@acme.test", Domain: "acme.test", DisplayName: "Member", State: store.StateSynced}); err != nil {
		t.Fatal(err)
	}
	info := s.sessionInfo("auditor@acme.test")
	if info["is_auditor"] != true || info["is_admin"] != false {
		t.Fatalf("auditor sessionInfo = %+v", info)
	}
	// 审计员可以检索，但不能同步/改设置/改法务保留
	rec := doJSON(t, s.handleArchiveSearch, "auditor@acme.test", http.MethodGet, "/api/v1/archive/search", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("auditor search = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleArchiveSync, "auditor@acme.test", http.MethodPost, "/api/v1/archive/sync", map[string]any{}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("auditor sync = %d, want 403", rec.Code)
	}
	rec = doJSON(t, s.handleArchiveSettingsSave, "auditor@acme.test", http.MethodPut, "/api/v1/archive/settings", map[string]any{"retention_years": 5}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("auditor settings = %d, want 403", rec.Code)
	}
	// 普通成员无归档权限
	rec = doJSON(t, s.handleArchiveStatus, "member@acme.test", http.MethodGet, "/api/v1/archive/status", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member status = %d, want 403", rec.Code)
	}

	// 默认租户中的归档记录对 acme 审计员不可见
	archiveSeedAccount(t, s, "user@example.test", "MainPass-123!")
	rec = doJSON(t, s.handleArchiveSearch, "auditor@acme.test", http.MethodGet, "/api/v1/archive/search", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":0`) {
		t.Fatalf("tenant isolation search = %d %s", rec.Code, rec.Body.String())
	}

	// 没有网关托管密码的老账号：状态标为待激活，不导致同步失败
	rec = doJSON(t, s.handleArchiveStatus, "root@example.test", http.MethodGet, "/api/v1/archive/status", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pending_credentials") {
		t.Fatalf("status pending credentials = %d %s", rec.Code, rec.Body.String())
	}

	// 账号列表接口不应泄露审计员之外的东西；创建账号支持 auditor 角色
	rec = doJSON(t, s.handleAccountCreate, "root@example.test", http.MethodPost, "/api/v1/accounts", map[string]any{
		"address": "aud2@example.test", "display_name": "Aud2", "password": "StrongPass-123!", "role": "auditor", "skip_engine": true,
	}, nil)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"role":"auditor"`) {
		t.Fatalf("create auditor = %d %s", rec.Code, rec.Body.String())
	}
}

func TestArchiveParseFilter(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/archive/search?q=合同+发票&direction=inbound&since=2026-01-01&until=2026-12-31&legal_hold=true&has_attachment=1&limit=999", nil)
	f, err := parseArchiveFilter(req)
	if err != nil {
		t.Fatal(err)
	}
	if f.Query != "合同 发票" || f.Direction != "inbound" || f.LegalHold == nil || !*f.LegalHold || f.HasAttachment == nil || !*f.HasAttachment {
		t.Fatalf("filter = %+v", f)
	}
	if f.Limit != 500 || f.Since == nil || f.Until == nil || !f.Until.After(*f.Since) {
		t.Fatalf("filter paging/time = %+v", f)
	}
	bad := httptest.NewRequest(http.MethodGet, "/api/v1/archive/search?direction=sideways", nil)
	if _, err := parseArchiveFilter(bad); err == nil {
		t.Fatal("expected invalid direction error")
	}
	badDate := httptest.NewRequest(http.MethodGet, "/api/v1/archive/search?since=not-a-date", nil)
	if _, err := parseArchiveFilter(badDate); err == nil {
		t.Fatal("expected invalid date error")
	}
}

var _ = io.EOF
