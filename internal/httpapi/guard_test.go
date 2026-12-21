package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

func TestLoginLimiterBackoff(t *testing.T) {
	l := newLoginLimiter()
	cur := time.Unix(1000, 0)
	l.now = func() time.Time { return cur }
	keys := []string{"ip:1.2.3.4", "addr:a@example.com"}
	for i := 0; i < loginFailThreshold-1; i++ {
		if d := l.Fail(keys...); d != 0 {
			t.Fatalf("fail #%d locked for %v; want no lock", i+1, d)
		}
	}
	if d := l.Fail(keys...); d != loginBaseBackoff {
		t.Fatalf("5th fail lock = %v; want %v", d, loginBaseBackoff)
	}
	if d := l.Fail(keys...); d != 2*loginBaseBackoff {
		t.Fatalf("6th fail lock = %v; want %v", d, 2*loginBaseBackoff)
	}
	cur = cur.Add(10 * time.Second)
	left, blocked := l.Blocked(keys[0])
	if !blocked || left != 2*loginBaseBackoff-10*time.Second {
		t.Fatalf("Blocked = %v, %v", left, blocked)
	}
	l.Reset(keys[1])
	if _, blocked := l.Blocked(keys[1]); blocked {
		t.Fatal("account key should be cleared by Reset")
	}
	if _, blocked := l.Blocked(keys[0]); !blocked {
		t.Fatal("ip key should remain blocked")
	}
	if got := RetryAfterSeconds(1500 * time.Millisecond); got != 2 {
		t.Fatalf("RetryAfterSeconds = %d; want 2", got)
	}
}

func TestVerifyAndRevocation(t *testing.T) {
	s := &Server{secret: []byte("test-secret"), revoked: newRevokeSet()}
	tok := s.sign("alice@example.com", time.Hour)
	addr, exp, ok := s.verify(tok)
	if !ok || addr != "alice@example.com" || time.Until(exp) < 59*time.Minute {
		t.Fatalf("verify fresh token = %q, %v, %v", addr, exp, ok)
	}
	if tok2 := s.sign("alice@example.com", time.Hour); tok2 == tok {
		t.Fatal("two logins in the same second should still yield distinct tokens")
	}
	s.revoked.Revoke(tok, exp)
	if _, _, ok := s.verify(tok); ok {
		t.Fatal("revoked token must be rejected")
	}
	if _, _, ok := s.verifyRaw(tok); !ok {
		t.Fatal("verifyRaw should ignore the revocation list")
	}
	dot := strings.IndexByte(tok, '.')
	if dot < 0 || dot+1 >= len(tok) {
		t.Fatalf("malformed token: %q", tok)
	}
	repl := byte('A')
	if tok[dot+1] == 'A' {
		repl = 'B'
	}
	tampered := tok[:dot+1] + string(repl) + tok[dot+2:]
	if _, _, ok := s.verify(tampered); ok {
		t.Fatal("tampered token must be rejected")
	}
}

func TestSameOriginWrites(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := sameOriginWrites(next)

	req := httptest.NewRequest(http.MethodPost, "http://gw.local/api/v1/session", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d; want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "http://gw.local/api/v1/session", nil)
	req.Header.Set("Origin", "http://gw.local")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin POST = %d; want 200", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://gw.local/api/v1/session", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cross-origin GET = %d; want 200", rec.Code)
	}
}

func TestAttachmentNameAndType(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd": "passwd",
		"a/b/c\\d.pdf":     "d.pdf",
		"":                 "attachment.bin",
		"..":               "attachment.bin",
		"报告 \"终版\";.docx":  "报告 终版.docx",
	}
	for in, want := range cases {
		if got := attachmentName(in); got != want {
			t.Errorf("attachmentName(%q) = %q; want %q", in, got, want)
		}
	}
	if safeContentType("text/html") != "" {
		t.Error("text/html must not be whitelisted")
	}
	if safeContentType("application/pdf; charset=binary") != "application/pdf" {
		t.Error("application/pdf should be allowed")
	}
	if safeContentType("application/vnd.openxmlformats-officedocument.spreadsheetml.sheet") == "" {
		t.Error("vnd document types should be allowed")
	}
	if safeContentType("application/x-msdownload") != "" {
		t.Error("executables must be rejected")
	}
}

func TestSessionRevocationByAddress(t *testing.T) {
	reg := store.New(10)
	s := &Server{secret: []byte("test-secret"), revoked: newRevokeSet(), registry: reg}
	tok := s.sign("alice@example.com", time.Hour)
	if _, _, ok := s.verify(tok); !ok {
		t.Fatal("fresh session should verify")
	}
	reg.RevokeSessions("alice@example.com")
	if _, _, ok := s.verify(tok); ok {
		t.Fatal("session issued before revoke must be rejected")
	}
	time.Sleep(1100 * time.Millisecond)
	if _, _, ok := s.verify(s.sign("alice@example.com", time.Hour)); !ok {
		t.Fatal("new session issued after revoke should verify")
	}
}
