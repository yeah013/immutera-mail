package httpapi

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

type mockEngineAccount struct {
	ID       string
	Email    string
	Password string
}

type mockEngine struct {
	t        *testing.T
	mu       sync.Mutex
	accounts map[string]*mockEngineAccount
	updates  []string
	srv      *httptest.Server
}

func newMockEngine(t *testing.T, addr, password string) *mockEngine {
	t.Helper()
	m := &mockEngine{t: t, accounts: map[string]*mockEngineAccount{
		"a1": {ID: "a1", Email: addr, Password: password},
	}}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockEngine) setPassword(addr, pwd string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		if strings.EqualFold(a.Email, addr) {
			a.Password = pwd
		}
	}
}

func (m *mockEngine) password(addr string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		if strings.EqualFold(a.Email, addr) {
			return a.Password
		}
	}
	return ""
}

func (m *mockEngine) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/.well-known/jmap" || r.URL.Path == "/jmap/session" {
		user, pass, ok := r.BasicAuth()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		valid := false
		for _, a := range m.accounts {
			if strings.EqualFold(a.Email, user) && a.Password == pass {
				valid = true
			}
		}
		m.mu.Unlock()
		if !valid {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"apiUrl": m.srv.URL + "/jmap/", "state": "test-state", "accounts": map[string]any{},
		})
		return
	}
	if r.URL.Path != "/jmap/" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var body struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.MethodCalls) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"methodResponses": []any{}})
		return
	}
	var name string
	var args map[string]any
	_ = json.Unmarshal(body.MethodCalls[0][0], &name)
	_ = json.Unmarshal(body.MethodCalls[0][1], &args)
	result := map[string]any{}
	switch name {
	case "x:Account/get":
		m.mu.Lock()
		list := make([]any, 0, len(m.accounts))
		for _, a := range m.accounts {
			list = append(list, map[string]any{"id": a.ID, "emailAddress": a.Email})
		}
		m.mu.Unlock()
		result["list"] = list
	case "x:Account/set":
		m.mu.Lock()
		if update, ok := args["update"].(map[string]any); ok {
			for id, raw := range update {
				patch, _ := raw.(map[string]any)
				creds, _ := patch["credentials"].(map[string]any)
				zero, _ := creds["0"].(map[string]any)
				pwd, _ := zero["secret"].(string)
				if a, ok := m.accounts[id]; ok && pwd != "" {
					a.Password = pwd
					m.updates = append(m.updates, pwd)
				}
			}
		}
		m.mu.Unlock()
		result["updated"] = map[string]any{}
	case "x:Domain/query", "x:Domain/get", "x:Account/query":
		result["ids"] = []string{}
		result["list"] = []any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"methodResponses": []any{[]any{name, result, "c0"}},
	})
}

func newSecurityServer(t *testing.T, eng *mockEngine, mutate func(*config.Config)) *Server {
	t.Helper()
	cfg := config.Config{
		Secret:     "security-test-secret",
		Version:    "1.5.0",
		StateFile:  filepath.Join(t.TempDir(), "registry.json"),
		PublicURL:  "https://mail.example.test",
		EngineUser: "admin@example.test",
	}
	if eng != nil {
		cfg.EngineURL = eng.srv.URL
		cfg.EngineAccount = "a0"
		cfg.EnginePass = "admin-pass"
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return New(cfg, "")
}

func seedAccount(t *testing.T, s *Server, eng *mockEngine, addr, password string) {
	t.Helper()
	if _, err := s.registry.UpsertDomain(store.Domain{Name: "example.test", Status: "active", State: store.StateSynced}); err != nil {
		t.Fatalf("seed domain: %v", err)
	}
	if _, err := s.registry.UpsertAccount(store.Account{Address: addr, Domain: "example.test", DisplayName: "User", State: store.StateSynced}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if err := s.storeGatewayCredentials(addr, password); err != nil {
		t.Fatalf("seed credentials: %v", err)
	}
	if eng != nil {
		eng.setPassword(addr, password)
	}
}

func jsonBody(t *testing.T, v any) *bytes.Buffer {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewBuffer(raw)
}

func TestSecurityMFAFlowAndLoginAlert(t *testing.T) {
	const addr = "user@example.test"
	const mainPwd = "MainPass-123!"
	eng := newMockEngine(t, addr, mainPwd)
	s := newSecurityServer(t, eng, nil)
	seedAccount(t, s, eng, addr, mainPwd)

	// 请求开启 MFA，获取密钥
	rec := doJSON(t, s.handleMFASetup, addr, http.MethodPost, "/api/v1/security/mfa/setup", map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mfa setup = %d %s", rec.Code, rec.Body.String())
	}
	var setup struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setup)
	if len(setup.Secret) < 16 {
		t.Fatalf("bad secret: %q", setup.Secret)
	}
	code, err := totpStep(setup.Secret, time.Now().Unix()/30)
	if err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, s.handleMFAEnable, addr, http.MethodPost, "/api/v1/security/mfa/enable", map[string]any{"code": code}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mfa enable = %d %s", rec.Code, rec.Body.String())
	}
	var enabled struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &enabled)
	if len(enabled.RecoveryCodes) != mfaRecoveryCodeCount {
		t.Fatalf("recovery codes = %d", len(enabled.RecoveryCodes))
	}

	// 密码登录不直接发会话，而是返回 MFA 挑战
	rec = doJSON(t, func(w http.ResponseWriter, r *http.Request, _ string) { s.handleLogin(w, r) }, "", http.MethodPost, "/api/v1/session",
		map[string]any{"address": addr, "password": mainPwd}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mfa_required":true`) {
		t.Fatalf("password login mfa = %d %s", rec.Code, rec.Body.String())
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("mfa pending must not set session cookie: %v", rec.Result().Cookies())
	}
	var ch struct {
		ChallengeID string `json:"challenge_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ch)
	if ch.ChallengeID == "" {
		t.Fatal("missing challenge_id")
	}
	// 错误验证码被拒绝
	rec = doJSON(t, func(w http.ResponseWriter, r *http.Request, _ string) { s.handleMFAVerify(w, r) }, "", http.MethodPost,
		"/api/v1/session/mfa", map[string]any{"challenge_id": ch.ChallengeID, "code": "000000"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad mfa code = %d %s", rec.Code, rec.Body.String())
	}
	// 正确验证码签发会话
	rec = doJSON(t, func(w http.ResponseWriter, r *http.Request, _ string) { s.handleMFAVerify(w, r) }, "", http.MethodPost,
		"/api/v1/session/mfa", map[string]any{"challenge_id": ch.ChallengeID, "code": code}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mfa verify = %d %s", rec.Code, rec.Body.String())
	}
	var sessCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("mfa verify missing session cookie")
	}
	if got, _, ok := s.verify(sessCookie.Value); !ok || got != addr {
		t.Fatalf("session verify = %q %v", got, ok)
	}

	// 首次登录事件不是异常；换 IP 再登录后产生异常告警
	events := s.registry.ListLoginEvents(addr, 10)
	if len(events) != 1 || events[0].Anomaly {
		t.Fatalf("first login events = %+v", events)
	}
	// 第二个挑战 + 新 IP 验证
	req := httptest.NewRequest(http.MethodPost, "/api/v1/session", jsonBody(t, map[string]any{"address": addr, "password": mainPwd}))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.55")
	req.Header.Set("User-Agent", "TestBrowser/1.0")
	rr := httptest.NewRecorder()
	s.handleLogin(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("second login = %d %s", rr.Code, rr.Body.String())
	}
	var ch2 struct {
		ChallengeID string `json:"challenge_id"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &ch2)
	code2, _ := totpStep(setup.Secret, time.Now().Unix()/30)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/session/mfa", jsonBody(t, map[string]any{"challenge_id": ch2.ChallengeID, "code": code2}))
	req2.RemoteAddr = "127.0.0.1:1234"
	req2.Header.Set("X-Forwarded-For", "203.0.113.55")
	req2.Header.Set("User-Agent", "TestBrowser/1.0")
	rr2 := httptest.NewRecorder()
	s.handleMFAVerify(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("second mfa verify = %d %s", rr2.Code, rr2.Body.String())
	}
	events = s.registry.ListLoginEvents(addr, 10)
	if len(events) != 2 || !events[0].Anomaly || !strings.Contains(events[0].Reason, "203.0.113.55") {
		t.Fatalf("anomaly events = %+v", events)
	}
	// 管理员安全中心可见异常告警
	rec = doJSON(t, s.handleSecurityOverview, addr, http.MethodGet, "/api/v1/security/overview", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mfa_enabled":true`) || !strings.Contains(rec.Body.String(), "203.0.113.55") {
		t.Fatalf("security overview = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSecurityClientPasswordLifecycle(t *testing.T) {
	const addr = "user@example.test"
	const mainPwd = "MainPass-123!"
	eng := newMockEngine(t, addr, mainPwd)
	s := newSecurityServer(t, eng, nil)
	seedAccount(t, s, eng, addr, mainPwd)

	rec := doJSON(t, s.handleClientPasswordEnable, addr, http.MethodPost, "/api/v1/security/client-password/enable",
		map[string]any{"password": mainPwd}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable client pwd = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ClientPassword string `json:"client_password"`
		Host           string `json:"host"`
		IMAPPort       int    `json:"imap_port"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.HasPrefix(out.ClientPassword, "Imc-") || out.Host != "mail.example.test" || out.IMAPPort != 993 {
		t.Fatalf("client pwd payload = %+v", out)
	}
	if eng.password(addr) != out.ClientPassword {
		t.Fatalf("engine password not rotated: got %q want %q", eng.password(addr), out.ClientPassword)
	}
	// 网页主密码仍可登录
	rec = doJSON(t, func(w http.ResponseWriter, r *http.Request, _ string) { s.handleLogin(w, r) }, "", http.MethodPost,
		"/api/v1/session", map[string]any{"address": addr, "password": mainPwd}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("main password login after enable = %d %s", rec.Code, rec.Body.String())
	}
	// 专用密码不能用于网页登录
	rec = doJSON(t, func(w http.ResponseWriter, r *http.Request, _ string) { s.handleLogin(w, r) }, "", http.MethodPost,
		"/api/v1/session", map[string]any{"address": addr, "password": out.ClientPassword}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("client password web login should fail = %d %s", rec.Code, rec.Body.String())
	}
	// 重置专用密码
	rec = doJSON(t, s.handleClientPasswordRotate, addr, http.MethodPost, "/api/v1/security/client-password/rotate",
		map[string]any{"password": mainPwd}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate client pwd = %d %s", rec.Code, rec.Body.String())
	}
	var rotated struct {
		ClientPassword string `json:"client_password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &rotated)
	if rotated.ClientPassword == out.ClientPassword || eng.password(addr) != rotated.ClientPassword {
		t.Fatalf("rotate failed: old=%q new=%q engine=%q", out.ClientPassword, rotated.ClientPassword, eng.password(addr))
	}
	// 停用后引擎密码恢复为主密码
	rec = doJSON(t, s.handleClientPasswordDisable, addr, http.MethodPost, "/api/v1/security/client-password/disable",
		map[string]any{"password": mainPwd}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable client pwd = %d %s", rec.Code, rec.Body.String())
	}
	if eng.password(addr) != mainPwd {
		t.Fatalf("engine password not restored: %q", eng.password(addr))
	}
	sec, _ := s.registry.GetAccountSecurity(addr)
	if sec.ClientPasswordEnabled || sec.ClientPasswordHint != "" {
		t.Fatalf("security state after disable = %+v", sec)
	}
}

func TestSecurityOIDCSSO(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var provURL string
	var nonceMu sync.Mutex
	nonce := ""
	setNonce := func(v string) { nonceMu.Lock(); nonce = v; nonceMu.Unlock() }
	getNonce := func() string { nonceMu.Lock(); defer nonceMu.Unlock(); return nonce }

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			writeJSON(w, http.StatusOK, map[string]any{
				"issuer": provURL, "authorization_endpoint": provURL + "/authorize",
				"token_endpoint": provURL + "/token", "jwks_uri": provURL + "/jwks",
			})
		case "/jwks":
			eBytes := big.NewInt(int64(priv.PublicKey.E)).Bytes()
			writeJSON(w, http.StatusOK, map[string]any{"keys": []any{map[string]any{
				"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(eBytes),
			}}})
		case "/token":
			if err := r.ParseForm(); err != nil || (r.Form.Get("code") != "good-code" && r.Form.Get("code") != "other-code") || r.Form.Get("client_secret") != "client-secret" || r.Form.Get("code_verifier") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			now := time.Now().Unix()
			email := "user@example.test"
			if r.Form.Get("code") == "other-code" {
				email = "other@example.test"
			}
			header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "k1"})
			claims, _ := json.Marshal(map[string]any{
				"iss": provURL, "aud": "client-1", "sub": "u-1", "email": email,
				"exp": now + 300, "iat": now, "nonce": getNonce(),
			})
			signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
			digest := sha256.Sum256([]byte(signing))
			sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id_token": signing + "." + base64.RawURLEncoding.EncodeToString(sig), "access_token": "at"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer provider.Close()
	provURL = provider.URL

	const addr = "user@example.test"
	const mainPwd = "MainPass-123!"
	eng := newMockEngine(t, addr, mainPwd)
	s := newSecurityServer(t, eng, func(c *config.Config) {
		c.OIDCIssuer = provURL
		c.OIDCClientID = "client-1"
		c.OIDCClientSecret = "client-secret"
		c.OIDCScopes = "openid email profile"
	})
	seedAccount(t, s, eng, addr, mainPwd)

	// 开始登录：设置状态 Cookie 并跳转到授权端点
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/start?redirect="+url.QueryEscape("/#/mail"), nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rr := httptest.NewRecorder()
	s.handleOIDCStart(rr, req)
	if rr.Code != http.StatusFound {
		t.Fatalf("oidc start = %d %s", rr.Code, rr.Body.String())
	}
	loc, err := url.Parse(rr.Header().Get("Location"))
	if err != nil || !strings.HasPrefix(loc.String(), provider.URL+"/authorize?") {
		t.Fatalf("oidc redirect = %q", rr.Header().Get("Location"))
	}
	q := loc.Query()
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("oidc auth query = %v", q)
	}
	var stateCookie *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == oidcStateCookie {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing oidc state cookie")
	}
	var st oidcLoginState
	if err := s.openSealedJSON(stateCookie.Value, &st); err != nil {
		t.Fatalf("open state: %v", err)
	}
	if st.State != q.Get("state") || st.Nonce != q.Get("nonce") {
		t.Fatalf("state cookie mismatch: %+v vs %v", st, q)
	}
	setNonce(st.Nonce)

	// 回调：换取 token、验签并签发会话
	cb := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback?code=good-code&state="+url.QueryEscape(st.State), nil)
	cb.RemoteAddr = "127.0.0.1:1234"
	cb.AddCookie(stateCookie)
	cr := httptest.NewRecorder()
	s.handleOIDCCallback(cr, cb)
	if cr.Code != http.StatusFound {
		t.Fatalf("oidc callback = %d %s", cr.Code, cr.Body.String())
	}
	if got := cr.Header().Get("Location"); got != "/#/mail" {
		t.Fatalf("oidc callback redirect = %q", got)
	}
	var session *http.Cookie
	for _, c := range cr.Result().Cookies() {
		if c.Name == sessionCookie {
			session = c
		}
	}
	if session == nil {
		t.Fatal("oidc callback missing session cookie")
	}
	if got, _, ok := s.verify(session.Value); !ok || got != addr {
		t.Fatalf("oidc session = %q %v", got, ok)
	}
	events := s.registry.ListLoginEvents(addr, 5)
	if len(events) != 1 || events[0].Method != "oidc" {
		t.Fatalf("oidc login events = %+v", events)
	}

	// 未初始化网关凭据的账号应被引导联系管理员
	if _, err := s.registry.UpsertAccount(store.Account{Address: "other@example.test", Domain: "example.test", State: store.StateSynced}); err != nil {
		t.Fatal(err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/start", nil)
	req2.RemoteAddr = "127.0.0.1:1234"
	rr2 := httptest.NewRecorder()
	s.handleOIDCStart(rr2, req2)
	var cookie2 *http.Cookie
	for _, c := range rr2.Result().Cookies() {
		if c.Name == oidcStateCookie {
			cookie2 = c
		}
	}
	var st2 oidcLoginState
	_ = s.openSealedJSON(cookie2.Value, &st2)
	setNonce(st2.Nonce)
	cb2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback?code=other-code&state="+url.QueryEscape(st2.State), nil)
	cb2.RemoteAddr = "127.0.0.1:1234"
	cb2.AddCookie(cookie2)
	cr2 := httptest.NewRecorder()
	s.handleOIDCCallback(cr2, cb2)
	if cr2.Code != http.StatusFound || !strings.Contains(cr2.Header().Get("Location"), "sso_error=") {
		t.Fatalf("unprovisioned oidc callback = %d %q", cr2.Code, cr2.Header().Get("Location"))
	}
}

func TestSecurityRemoteWipeRevokesSessionsAndDevices(t *testing.T) {
	const addr = "user@example.test"
	const admin = "admin@example.test"
	eng := newMockEngine(t, addr, "MainPass-123!")
	var mu sync.Mutex
	pushHits := 0
	pushSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pushHits++
		mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushSrv.Close()
	s := newSecurityServer(t, eng, func(c *config.Config) { c.PushAllowInsecure = true; c.DevMode = true })
	seedAccount(t, s, eng, addr, "MainPass-123!")

	// 生成合法的 Web Push 订阅密钥材料
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authRaw := make([]byte, 16)
	_, _ = rand.Read(authRaw)
	_, _, err = s.registry.UpsertPushSubscription(store.PushSubscription{
		ID: "dev-1", Address: addr, Endpoint: pushSrv.URL + "/push",
		P256dh: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(authRaw), DeviceName: "Test Phone",
	}, 10)
	if err != nil {
		t.Fatalf("seed push sub: %v", err)
	}
	token := s.sign(addr, time.Hour)
	if _, _, ok := s.verify(token); !ok {
		t.Fatal("session token should be valid before wipe")
	}
	rec := doJSON(t, s.handleAccountWipe, admin, http.MethodPost, "/api/v1/accounts/"+addr+"/wipe",
		map[string]any{}, map[string]string{"address": addr})
	if rec.Code != http.StatusOK {
		t.Fatalf("wipe = %d %s", rec.Code, rec.Body.String())
	}
	if s.registry.CountPushSubscriptions(addr) != 0 {
		t.Fatal("push subscriptions not cleared after wipe")
	}
	if _, _, ok := s.verify(token); ok {
		t.Fatal("session token should be revoked after wipe")
	}
	mu.Lock()
	hits := pushHits
	mu.Unlock()
	if hits != 1 {
		t.Fatalf("wipe push hits = %d, want 1", hits)
	}
	found := false
	for _, a := range s.registry.ListAudit(200) {
		if a.Action == "account.wipe" && a.Target == addr {
			found = true
		}
	}
	if !found {
		t.Fatal("wipe audit not recorded")
	}
}

func TestSecurityMTASTSPolicyAndHosts443(t *testing.T) {
	s := newSecurityServer(t, nil, func(c *config.Config) {
		c.ForceHTTPS = true
		c.MTASTSMode = "enforce"
		c.MTASTSMX = "mail.example.test"
		c.MTASTSMaxAge = 86400
	})
	h := s.Handler()

	// 非 HTTPS 请求应 308 跳转到 HTTPS
	req := httptest.NewRequest(http.MethodGet, "http://mail.example.test/.well-known/mta-sts.txt", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusPermanentRedirect {
		t.Fatalf("http request status = %d", rr.Code)
	}
	if got := rr.Header().Get("Location"); got != "https://mail.example.test/.well-known/mta-sts.txt" {
		t.Fatalf("https redirect = %q", got)
	}

	// 经反向代理标记为 HTTPS 后返回策略正文并带 HSTS
	req = httptest.NewRequest(http.MethodGet, "http://mail.example.test/.well-known/mta-sts.txt", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("mta-sts status = %d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{"version: STSv1", "mode: enforce", "mx: mail.example.test", "max_age: 86400"} {
		if !strings.Contains(body, want) {
			t.Fatalf("mta-sts body missing %q: %s", want, body)
		}
	}
	if !strings.Contains(rr.Header().Get("Strict-Transport-Security"), "max-age=31536000") {
		t.Fatalf("missing HSTS header: %v", rr.Header())
	}
}

func TestSecurityGatewayCredentialsSurviveRestart(t *testing.T) {
	const addr = "user@example.test"
	dir := t.TempDir()
	statePath := filepath.Join(dir, "registry.json")
	eng := newMockEngine(t, addr, "MainPass-123!")
	mk := func() *Server {
		return New(config.Config{
			Secret: "restart-secret", Version: "1.5.0", StateFile: statePath,
			PublicURL: "https://mail.example.test", EngineURL: eng.srv.URL, EngineAccount: "a0", EnginePass: "admin-pass",
		}, "")
	}
	s := mk()
	seedAccount(t, s, eng, addr, "MainPass-123!")
	if err := s.storeGatewayCredentials(addr, "MainPass-123!"); err != nil {
		t.Fatal(err)
	}
	// 重新加载登记簿后仍可用密码摘要校验主密码并解密引擎密钥
	s2 := mk()
	secret, _, ok, err := s2.verifyMainPassword(context.Background(), addr, "MainPass-123!")
	if err != nil || !ok || secret != "MainPass-123!" {
		t.Fatalf("verify after reload = %q ok=%v err=%v", secret, ok, err)
	}
	sec, ok := s2.registry.GetAccountSecurity(addr)
	if !ok || !strings.HasPrefix(sec.PasswordHash, "pbkdf2-sha256$") || sec.EngineSecret == "" {
		t.Fatalf("security state after reload = %+v", sec)
	}
	// 主密码错误必须失败
	if _, _, ok, _ := s2.verifyMainPassword(context.Background(), addr, "WrongPass-123!"); ok {
		t.Fatal("wrong password should not verify")
	}
}
