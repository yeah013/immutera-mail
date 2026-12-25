package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
)

func TestDemoTokenIsBoundToDemoFlag(t *testing.T) {
	s := &Server{secret: []byte("test-secret")}
	demo := s.signDemo("admin@mail.ysdv.cn", time.Hour)
	if !s.isDemoToken(demo) {
		t.Fatal("fresh demo token should be recognized as demo")
	}
	if got := s.sign("admin@mail.ysdv.cn", time.Hour); s.isDemoToken(got) {
		t.Fatal("normal session token must never be treated as demo")
	}
	if s.isDemoToken(demo + "x") {
		t.Fatal("tampered demo token must be rejected")
	}
	if addr, _, ok := s.verify(demo); !ok || addr != "admin@mail.ysdv.cn" {
		t.Fatalf("verify(demo) = %q, %v; want address and ok", addr, ok)
	}
}

func TestDemoReadOnlyGate(t *testing.T) {
	s := &Server{
		secret: []byte("test-secret"),
		cfg:    config.Config{DemoMode: true, DemoUser: "admin@mail.ysdv.cn", DemoPass: "admin"},
	}
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("passed"))
	})
	h := s.demoReadOnly(okHandler)
	demo := s.signDemo("admin@mail.ysdv.cn", time.Hour)

	do := func(method, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		if token != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/accounts"},
		{http.MethodPut, "/api/v1/domains"},
		{http.MethodPatch, "/api/v1/settings"},
		{http.MethodPost, "/jmap"},
		{http.MethodPost, "/.well-known/jmap"},
	} {
		rec := do(c.method, c.path, demo)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "DEMO_READONLY") {
			t.Fatalf("%s %s with demo cookie = %d %s; want 403 DEMO_READONLY", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if rec := do(http.MethodGet, "/api/v1/accounts", demo); rec.Code != http.StatusOK {
		t.Fatalf("GET with demo cookie = %d; want 200", rec.Code)
	}
	if rec := do(http.MethodDelete, "/api/v1/session", demo); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/session with demo cookie = %d; want 200", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/v1/session", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/session without demo cookie = %d; want 200 (login path unaffected)", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/v1/accounts", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST without demo cookie = %d; want 200 (normal auth path unaffected)", rec.Code)
	}
}
