package httpapi

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/mailcrypto"
)

type cryptoMockEngine struct {
	mu          sync.Mutex
	srv         *httptest.Server
	seq         int
	uploads     [][]byte
	submissions []map[string]any
	emailList   []any
	blobs       map[string][]byte
}

func newCryptoMockEngine(t *testing.T) *cryptoMockEngine {
	t.Helper()
	m := &cryptoMockEngine{blobs: map[string][]byte{}}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *cryptoMockEngine) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/.well-known/jmap":
		writeJSON(w, http.StatusOK, map[string]any{
			"apiUrl":      m.srv.URL + "/jmap/",
			"uploadUrl":   m.srv.URL + "/jmap/upload/{accountId}/",
			"downloadUrl": m.srv.URL + "/jmap/download/{accountId}/{blobId}/{name}?type={type}",
			"state":       "crypto-test",
			"primaryAccounts": map[string]any{
				"urn:ietf:params:jmap:mail":       "acc-1",
				"urn:ietf:params:jmap:submission": "acc-1",
			},
			"accounts": map[string]any{"acc-1": map[string]any{}},
		})
		return
	case strings.HasPrefix(r.URL.Path, "/jmap/upload/") && r.Method == http.MethodPost:
		data, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.seq++
		id := fmt.Sprintf("blob-%d", m.seq)
		m.uploads = append(m.uploads, append([]byte(nil), data...))
		m.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"blobId": id, "type": r.Header.Get("Content-Type"), "size": len(data)})
		return
	case strings.HasPrefix(r.URL.Path, "/jmap/download/"):
		rest := strings.TrimPrefix(r.URL.Path, "/jmap/download/")
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) < 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		m.mu.Lock()
		raw, ok := m.blobs[parts[1]]
		m.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "message/rfc822")
		_, _ = w.Write(raw)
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
		case "Email/get":
			result["list"] = m.emailList
		case "Email/import":
			m.seq++
			result["created"] = map[string]any{"raw": map[string]any{"id": fmt.Sprintf("imp-%d", m.seq)}}
		case "Email/set":
			result["updated"] = map[string]any{}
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
		}
		responses = append(responses, []any{name, result, fmt.Sprintf("c%d", i)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"methodResponses": responses})
}

func newCryptoServer(t *testing.T, eng *cryptoMockEngine) *Server {
	t.Helper()
	cfg := config.Config{
		Secret:        "crypto-test-secret",
		Version:       "1.8.0",
		StateFile:     filepath.Join(t.TempDir(), "registry.json"),
		ArchiveDir:    filepath.Join(t.TempDir(), "archive"),
		EngineUser:    "root@example.test",
		EngineURL:     eng.srv.URL,
		EngineAccount: "acc-1",
		ForceHTTPS:    true,
		MTASTSMode:    "testing",
	}
	return New(cfg, "")
}

func TestCryptoKeyLifecycleAndSending(t *testing.T) {
	eng := newCryptoMockEngine(t)
	s := newCryptoServer(t, eng)
	const alice = "alice@example.test"
	const bob = "bob@example.test"
	const root = "root@example.test"
	dlpSeedUser(t, s, alice, "MainPass-123!", "Sales", "")
	dlpSeedUser(t, s, bob, "MainPass-123!", "Sales", "")

	// 普通用户不能查看全局加密配置，也不能管理他人密钥
	rec := doJSON(t, s.handleCryptoOverview, alice, http.MethodGet, "/api/v1/crypto", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("user overview = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleCryptoPGPGenerate, alice, http.MethodPost, "/api/v1/crypto/accounts/"+bob+"/pgp/generate",
		map[string]any{"name": "Bob"}, map[string]string{"address": bob})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("user manage other = %d %s", rec.Code, rec.Body.String())
	}

	// 管理员为 Alice / Bob 生成 S/MIME 与 PGP 密钥
	for _, addr := range []string{alice, bob} {
		rec = doJSON(t, s.handleCryptoSMIMEGenerate, root, http.MethodPost, "/api/v1/crypto/accounts/"+addr+"/smime/generate",
			map[string]any{"common_name": addr, "valid_days": 365}, map[string]string{"address": addr})
		if rec.Code != http.StatusOK {
			t.Fatalf("generate smime %s = %d %s", addr, rec.Code, rec.Body.String())
		}
		rec = doJSON(t, s.handleCryptoPGPGenerate, root, http.MethodPost, "/api/v1/crypto/accounts/"+addr+"/pgp/generate",
			map[string]any{"name": addr}, map[string]string{"address": addr})
		if rec.Code != http.StatusOK {
			t.Fatalf("generate pgp %s = %d %s", addr, rec.Code, rec.Body.String())
		}
	}
	rec = doJSON(t, s.handleCryptoOverview, root, http.MethodGet, "/api/v1/crypto", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"smime_ready":2`) || !strings.Contains(rec.Body.String(), `"pgp_ready":2`) {
		t.Fatalf("overview root = %d %s", rec.Code, rec.Body.String())
	}

	// 本人设置默认发送方式；管理员不能越权替普通用户之外的情况由 canManage 控制
	rec = doJSON(t, s.handleCryptoPreferencesPut, alice, http.MethodPut, "/api/v1/crypto/accounts/"+alice+"/preferences",
		map[string]any{"default_mode": "pgp_sign_encrypt"}, map[string]string{"address": alice})
	if rec.Code != http.StatusOK {
		t.Fatalf("set preference = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleCryptoPreferencesPut, alice, http.MethodPut, "/api/v1/crypto/accounts/"+bob+"/preferences",
		map[string]any{"default_mode": "off"}, map[string]string{"address": bob})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("set other preference = %d %s", rec.Code, rec.Body.String())
	}

	// 未登记 Bob 公钥时向 Bob 加密发送应失败
	rec = doJSON(t, s.handleMailSend, alice, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{"stranger@client.test"}, "subject": "无公钥", "text": "secret", "crypto": "pgp_sign_encrypt",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "CRYPTO_FAILED") {
		t.Fatalf("send without key = %d %s", rec.Code, rec.Body.String())
	}

	// 登记外部联系人 PGP 公钥（此处用 Bob 的已托管公钥）
	bobID, _ := s.registry.GetCryptoIdentity(bob)
	if bobID.PGP == nil || bobID.PGP.PublicArmor == "" {
		t.Fatal("bob pgp public armor missing")
	}
	rec = doJSON(t, s.handleCryptoContactPut, root, http.MethodPut, "/api/v1/crypto/contacts", map[string]any{
		"email": bob, "protocol": "pgp", "material": bobID.PGP.PublicArmor,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("add pgp contact = %d %s", rec.Code, rec.Body.String())
	}

	// 显式 PGP 签名加密发送
	before := len(eng.uploads)
	rec = doJSON(t, s.handleMailSend, alice, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{bob}, "subject": "PGP 密件", "text": "hello pgp", "crypto": "pgp_sign_encrypt",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"crypto":"pgp_sign_encrypt"`) {
		t.Fatalf("send pgp = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.uploads) != before+1 || !strings.Contains(string(eng.uploads[len(eng.uploads)-1]), "multipart/encrypted") {
		t.Fatalf("pgp raw not uploaded correctly: uploads=%d", len(eng.uploads))
	}

	// 默认加密方式：不传 crypto 时沿用账号默认 pgp_sign_encrypt
	before = len(eng.uploads)
	rec = doJSON(t, s.handleMailSend, alice, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{bob}, "subject": "默认 PGP", "text": "default mode",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"crypto":"pgp_sign_encrypt"`) {
		t.Fatalf("send default crypto = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.uploads) != before+1 {
		t.Fatalf("default crypto should upload raw")
	}

	// S/MIME 签名加密发送（收件人 Bob 的证书来自其加密身份）
	before = len(eng.uploads)
	rec = doJSON(t, s.handleMailSend, alice, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{bob}, "subject": "S/MIME 密件", "text": "hello smime", "crypto": "smime_sign_encrypt",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"crypto":"smime_sign_encrypt"`) {
		t.Fatalf("send smime = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.uploads) != before+1 || !strings.Contains(string(eng.uploads[len(eng.uploads)-1]), "application/pkcs7-mime") {
		t.Fatalf("smime raw not uploaded correctly")
	}

	// DLP 审批重放保留加密语义：命中“转交审批”规则后，管理员通过时重新组装 S/MIME 密文再发送
	rec = dlpSavePolicy(t, s, root, map[string]any{
		"enabled": true,
		"rules": []map[string]any{
			{"name": "敏感加密外发审批", "type": "keyword", "enabled": true, "action": "approve", "severity": "high", "keywords": []string{"审批加密"}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save dlp policy = %d %s", rec.Code, rec.Body.String())
	}
	subsBefore := len(eng.submissions)
	uploadsBefore := len(eng.uploads)
	rec = doJSON(t, s.handleMailSend, alice, http.MethodPost, "/api/v1/mail/send", map[string]any{
		"to": []string{bob}, "subject": "审批加密文件", "text": "审批加密正文", "crypto": "smime_sign_encrypt",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending_approval":true`) {
		t.Fatalf("pending crypto send = %d %s", rec.Code, rec.Body.String())
	}
	var pend2 struct {
		ApprovalID string `json:"approval_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pend2)
	if pend2.ApprovalID == "" {
		t.Fatal("missing approval id for crypto send")
	}
	if len(eng.submissions) != subsBefore || len(eng.uploads) != uploadsBefore {
		t.Fatal("pending approval should not send encrypted mail yet")
	}
	rec = doJSON(t, s.handleDLPApprovalDecide, root, http.MethodPost, "/api/v1/dlp/approvals/"+pend2.ApprovalID+"/decide",
		map[string]any{"decision": "approve", "note": "同意加密外发"}, map[string]string{"id": pend2.ApprovalID})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"sent"`) {
		t.Fatalf("approve crypto send = %d %s", rec.Code, rec.Body.String())
	}
	if len(eng.uploads) != uploadsBefore+1 || !strings.Contains(string(eng.uploads[len(eng.uploads)-1]), "application/pkcs7-mime") {
		t.Fatalf("approved replay should send smime raw, uploads=%d", len(eng.uploads))
	}

	// 收信解密验签：Bob 签名并加密给 Alice 的 S/MIME 邮件
	bobIdent, err := s.loadSMIMEIdentity(bob)
	if err != nil {
		t.Fatalf("load bob identity: %v", err)
	}
	aliceIdent, err := s.loadSMIMEIdentity(alice)
	if err != nil {
		t.Fatalf("load alice identity: %v", err)
	}
	raw, err := mailcrypto.Compose(mailcrypto.Message{
		From: bob, To: []string{alice}, Subject: "解密测试", Text: "机密正文内容", Date: time.Now(), MessageID: "<decrypt@example.test>",
	}, mailcrypto.Options{Protocol: "smime", Sign: true, Encrypt: true, SMIMESigner: bobIdent, SMIMERecipients: []*x509.Certificate{aliceIdent.Cert}})
	if err != nil {
		t.Fatalf("compose decrypt fixture: %v", err)
	}
	eng.mu.Lock()
	eng.blobs = map[string][]byte{"blob-enc": raw}
	eng.emailList = []any{map[string]any{"id": "msg-enc", "blobId": "blob-enc"}}
	eng.mu.Unlock()
	rec = doJSON(t, s.handleMailDecrypt, alice, http.MethodPost, "/api/v1/mail/messages/msg-enc/decrypt", map[string]any{}, map[string]string{"id": "msg-enc"})
	if rec.Code != http.StatusOK {
		t.Fatalf("decrypt = %d %s", rec.Code, rec.Body.String())
	}
	var out mailcrypto.DecryptResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decrypt json: %v", err)
	}
	if !out.Encrypted || !out.Signed || out.SignatureStatus != "valid_untrusted" || !strings.Contains(out.Text, "机密正文内容") {
		t.Fatalf("decrypt unexpected: %+v", out)
	}
	// 审计留痕
	found := false
	for _, a := range s.registry.ListAudit(1000) {
		if a.Action == "crypto.decrypt" && a.Target == "msg-enc" {
			found = true
		}
	}
	if !found {
		t.Fatal("crypto.decrypt audit missing")
	}
}
