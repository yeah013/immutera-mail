// 第 10 期：企业 OIDC SSO 登录（授权码 + PKCE + id_token 签名校验）。
// 不引第三方依赖，使用标准库完成 discovery、JWKS、RS256/ES256 验签与状态签名。
package httpapi

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

const oidcStateCookie = "im_oidc"

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

type oidcPublicKey struct {
	Kid string
	Alg string
	Key any
}

type oidcProvider struct {
	cfg config.Config
	mu  sync.Mutex

	discovery   *oidcDiscovery
	discoveryAt time.Time
	jwksURI     string
	keys        []oidcPublicKey
	keysAt      time.Time
	client      *http.Client
}

type oidcLoginState struct {
	State       string `json:"s"`
	Nonce       string `json:"n"`
	Verifier    string `json:"v"`
	Next        string `json:"r,omitempty"`
	RedirectURI string `json:"u"`
}

func newOIDCProvider(cfg config.Config) *oidcProvider {
	return &oidcProvider{cfg: cfg, client: &http.Client{Timeout: 12 * time.Second}}
}

func (p *oidcProvider) enabled() bool {
	return strings.TrimSpace(p.cfg.OIDCIssuer) != "" && strings.TrimSpace(p.cfg.OIDCClientID) != ""
}

func (p *oidcProvider) issuer() string {
	return strings.TrimRight(strings.TrimSpace(p.cfg.OIDCIssuer), "/")
}

func (p *oidcProvider) scopes() string {
	if strings.TrimSpace(p.cfg.OIDCScopes) != "" {
		return strings.TrimSpace(p.cfg.OIDCScopes)
	}
	return "openid email profile"
}

// getDiscovery 获取并缓存 OIDC 发现文档（1 小时）。
func (p *oidcProvider) getDiscovery(ctx context.Context) (*oidcDiscovery, error) {
	if !p.enabled() {
		return nil, errors.New("oidc disabled")
	}
	p.mu.Lock()
	if p.discovery != nil && time.Since(p.discoveryAt) < time.Hour {
		d := *p.discovery
		p.mu.Unlock()
		return &d, nil
	}
	p.mu.Unlock()

	iss := p.issuer()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iss+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oidc discovery HTTP %d", resp.StatusCode)
	}
	var d oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil {
		return nil, fmt.Errorf("oidc discovery bad payload: %w", err)
	}
	if strings.TrimRight(d.Issuer, "/") != iss {
		return nil, errors.New("oidc discovery issuer mismatch")
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, errors.New("oidc discovery missing endpoints")
	}
	p.mu.Lock()
	p.discovery = &d
	p.discoveryAt = time.Now()
	p.mu.Unlock()
	cp := d
	return &cp, nil
}

// getKeys 获取并缓存 JWKS 公钥；force=true 时强制刷新（kid 轮换场景）。
func (p *oidcProvider) getKeys(ctx context.Context, jwksURI string, force bool) ([]oidcPublicKey, error) {
	p.mu.Lock()
	if !force && p.jwksURI == jwksURI && len(p.keys) > 0 && time.Since(p.keysAt) < time.Hour {
		keys := append([]oidcPublicKey(nil), p.keys...)
		p.mu.Unlock()
		return keys, nil
	}
	p.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc jwks unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oidc jwks HTTP %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kty, Kid, Alg, Use, N, E, Crv, X, Y string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("oidc jwks bad payload: %w", err)
	}
	keys := make([]oidcPublicKey, 0, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		var pub any
		switch k.Kty {
		case "RSA":
			nRaw, err1 := decodeB64URL(k.N)
			eRaw, err2 := decodeB64URL(k.E)
			if err1 != nil || err2 != nil || len(nRaw) == 0 || len(eRaw) == 0 {
				continue
			}
			e := 0
			for _, b := range eRaw {
				e = e<<8 | int(b)
			}
			if e < 3 {
				continue
			}
			pub = &rsa.PublicKey{N: new(big.Int).SetBytes(nRaw), E: e}
		case "EC":
			if k.Crv != "P-256" {
				continue
			}
			xRaw, err1 := decodeB64URL(k.X)
			yRaw, err2 := decodeB64URL(k.Y)
			if err1 != nil || err2 != nil || len(xRaw) == 0 || len(yRaw) == 0 {
				continue
			}
			x, y := new(big.Int).SetBytes(xRaw), new(big.Int).SetBytes(yRaw)
			if !elliptic.P256().IsOnCurve(x, y) {
				continue
			}
			pub = &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
		default:
			continue
		}
		keys = append(keys, oidcPublicKey{Kid: k.Kid, Alg: k.Alg, Key: pub})
	}
	if len(keys) == 0 {
		return nil, errors.New("oidc jwks has no usable signing key")
	}
	p.mu.Lock()
	p.jwksURI = jwksURI
	p.keys = keys
	p.keysAt = time.Now()
	p.mu.Unlock()
	return keys, nil
}

// verifyIDToken 校验 JWT 签名、签发者、受众、有效期与 nonce，返回 claims。
func (p *oidcProvider) verifyIDToken(ctx context.Context, d *oidcDiscovery, raw, nonce string) (map[string]any, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("id_token 格式错误")
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("id_token 头部编码错误")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerRaw, &header); err != nil {
		return nil, errors.New("id_token 头部解析失败")
	}
	alg, kid := strings.ToUpper(strings.TrimSpace(header.Alg)), strings.TrimSpace(header.Kid)
	if alg != "RS256" && alg != "ES256" {
		return nil, fmt.Errorf("不支持的 id_token 签名算法: %s", alg)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("id_token 签名编码错误")
	}
	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))

	verifyWith := func(keys []oidcPublicKey) bool {
		for _, k := range keys {
			if k.Kid != "" && kid != "" && k.Kid != kid {
				continue
			}
			if k.Alg != "" && !strings.EqualFold(k.Alg, alg) {
				continue
			}
			switch pub := k.Key.(type) {
			case *rsa.PublicKey:
				if alg == "RS256" && rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig) == nil {
					return true
				}
			case *ecdsa.PublicKey:
				if alg == "ES256" && len(sig) == 64 {
					r := new(big.Int).SetBytes(sig[:32])
					s := new(big.Int).SetBytes(sig[32:])
					if ecdsa.Verify(pub, digest[:], r, s) {
						return true
					}
				}
			}
		}
		return false
	}

	keys, err := p.getKeys(ctx, d.JWKSURI, false)
	if err != nil {
		return nil, err
	}
	if !verifyWith(keys) {
		// 可能是密钥轮换，强制刷新一次 JWKS 再验
		if fresh, ferr := p.getKeys(ctx, d.JWKSURI, true); ferr == nil && verifyWith(fresh) {
			keys = fresh
		} else {
			return nil, errors.New("id_token 签名校验失败")
		}
	}
	_ = keys

	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("id_token 载荷编码错误")
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		return nil, errors.New("id_token 载荷解析失败")
	}
	if iss, _ := claims["iss"].(string); strings.TrimRight(iss, "/") != p.issuer() {
		return nil, errors.New("id_token 签发者不匹配")
	}
	if !claimAudienceContains(claims["aud"], p.cfg.OIDCClientID) {
		return nil, errors.New("id_token 受众不匹配")
	}
	now := time.Now().Unix()
	exp := claimInt64(claims["exp"])
	if exp <= 0 || now > exp+60 {
		return nil, errors.New("id_token 已过期")
	}
	if nbf := claimInt64(claims["nbf"]); nbf > 0 && now+60 < nbf {
		return nil, errors.New("id_token 尚未生效")
	}
	claimNonce, _ := claims["nonce"].(string)
	if nonce != "" && subtle.ConstantTimeCompare([]byte(claimNonce), []byte(nonce)) != 1 {
		return nil, errors.New("id_token nonce 不匹配")
	}
	return claims, nil
}

func claimAudienceContains(aud any, want string) bool {
	switch v := aud.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

func claimInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	}
	return 0
}

// ---------- 状态 Cookie 签名 ----------

func (s *Server) sealJSON(v any, ttl time.Duration) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	data := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(data + "|" + exp))
	return data + "." + exp + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Server) openSealedJSON(v string, dst any) error {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return errors.New("invalid sealed token")
	}
	data, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return errors.New("sealed token expired")
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(data + "|" + expStr))
	want, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(want, mac.Sum(nil)) {
		return errors.New("bad sealed signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// ---------- OIDC 处理器 ----------

func (p *oidcProvider) redirectURI(s *Server, r *http.Request) string {
	if strings.TrimSpace(p.cfg.OIDCRedirectURL) != "" {
		return strings.TrimRight(strings.TrimSpace(p.cfg.OIDCRedirectURL), "/")
	}
	return s.publicBase(r) + "/api/v1/auth/oidc/callback"
}

func sanitizeNextRedirect(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\r\n\\") {
		return "/#/mail"
	}
	return raw
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if !s.oidc.enabled() {
		writeErr(w, http.StatusServiceUnavailable, "OIDC_DISABLED", "企业 SSO 登录尚未配置")
		return
	}
	d, err := s.oidc.getDiscovery(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "OIDC_UNAVAILABLE", "企业身份提供商暂不可用，请稍后重试")
		return
	}
	state := randomHex(16)
	nonce := randomHex(16)
	verifierRaw := make([]byte, 32)
	if _, err := rand.Read(verifierRaw); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "生成登录状态失败")
		return
	}
	verifier := base64.RawURLEncoding.EncodeToString(verifierRaw)
	challengeSum := sha256.Sum256([]byte(verifier))
	st := oidcLoginState{
		State: state, Nonce: nonce, Verifier: verifier,
		Next:        sanitizeNextRedirect(r.URL.Query().Get("redirect")),
		RedirectURI: s.oidc.redirectURI(s, r),
	}
	sealed, err := s.sealJSON(st, 10*time.Minute)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "生成登录状态失败")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: oidcStateCookie, Value: sealed, Path: "/api/v1/auth/oidc",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: requestSecure(r), MaxAge: 600,
	})
	q := url.Values{}
	q.Set("client_id", s.cfg.OIDCClientID)
	q.Set("redirect_uri", st.RedirectURI)
	q.Set("response_type", "code")
	q.Set("scope", s.oidc.scopes())
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challengeSum[:]))
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(d.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	http.Redirect(w, r, d.AuthorizationEndpoint+sep+q.Encode(), http.StatusFound)
}

func (s *Server) redirectSSOError(w http.ResponseWriter, r *http.Request, code string, detail error) {
	log.Printf("[oidc] 登录失败 %s: %v", code, detail)
	msg := "企业登录失败，请稍后重试或联系管理员"
	if code == "OIDC_NOT_PROVISIONED" {
		msg = "该邮箱尚未初始化企业登录凭据，请管理员在账号管理中重置一次密码后再试"
	} else if code == "ACCOUNT_DISABLED" {
		msg = "邮箱账号已停用，请联系管理员"
	} else if code == "TENANT_SUSPENDED" {
		msg = "所属组织已停用，请联系平台管理员"
	} else if code == "OIDC_ACCOUNT_NOT_FOUND" {
		msg = "企业身份对应的邮箱账号尚未开通，请联系管理员"
	}
	http.Redirect(w, r, "/?sso_error="+url.QueryEscape(msg), http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if !s.oidc.enabled() {
		writeErr(w, http.StatusServiceUnavailable, "OIDC_DISABLED", "企业 SSO 登录尚未配置")
		return
	}
	// 状态 Cookie 无论成功失败都清理，防止重放
	var sealed string
	if c, err := r.Cookie(oidcStateCookie); err == nil {
		sealed = c.Value
	}
	http.SetCookie(w, &http.Cookie{
		Name: oidcStateCookie, Value: "", Path: "/api/v1/auth/oidc",
		MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: requestSecure(r),
	})
	if e := r.URL.Query().Get("error"); e != "" {
		s.redirectSSOError(w, r, "OIDC_PROVIDER_ERROR", fmt.Errorf("provider error %s: %s", e, r.URL.Query().Get("error_description")))
		return
	}
	if sealed == "" {
		s.redirectSSOError(w, r, "OIDC_STATE_MISSING", errors.New("missing oidc state cookie"))
		return
	}
	var st oidcLoginState
	if err := s.openSealedJSON(sealed, &st); err != nil {
		s.redirectSSOError(w, r, "OIDC_STATE_INVALID", err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(st.State), []byte(r.URL.Query().Get("state"))) != 1 {
		s.redirectSSOError(w, r, "OIDC_STATE_MISMATCH", errors.New("state mismatch"))
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		s.redirectSSOError(w, r, "OIDC_NO_CODE", errors.New("empty authorization code"))
		return
	}
	d, err := s.oidc.getDiscovery(r.Context())
	if err != nil {
		s.redirectSSOError(w, r, "OIDC_DISCOVERY", err)
		return
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", st.RedirectURI)
	form.Set("client_id", s.cfg.OIDCClientID)
	if st.Verifier != "" {
		form.Set("code_verifier", st.Verifier)
	}
	if s.cfg.OIDCClientSecret != "" {
		form.Set("client_secret", s.cfg.OIDCClientSecret)
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		s.redirectSSOError(w, r, "OIDC_TOKEN_REQUEST", err)
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.oidc.client.Do(req)
	if err != nil {
		s.redirectSSOError(w, r, "OIDC_TOKEN_UNREACHABLE", err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		s.redirectSSOError(w, r, "OIDC_TOKEN_FAILED", fmt.Errorf("token endpoint HTTP %d: %s", resp.StatusCode, truncateRunes(string(body), 200)))
		return
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || strings.TrimSpace(tok.IDToken) == "" {
		s.redirectSSOError(w, r, "OIDC_NO_ID_TOKEN", errors.New("token response missing id_token"))
		return
	}
	claims, err := s.oidc.verifyIDToken(r.Context(), d, tok.IDToken, st.Nonce)
	if err != nil {
		s.redirectSSOError(w, r, "OIDC_ID_TOKEN_INVALID", err)
		return
	}
	email := ""
	if v, ok := claims["email"].(string); ok {
		email = strings.TrimSpace(strings.ToLower(v))
	}
	if !strings.Contains(email, "@") {
		if v, ok := claims["preferred_username"].(string); ok && strings.Contains(v, "@") {
			email = strings.TrimSpace(strings.ToLower(v))
		}
	}
	if !strings.Contains(email, "@") {
		s.redirectSSOError(w, r, "OIDC_NO_EMAIL", errors.New("id_token has no email claim"))
		return
	}
	acct, ok := s.registry.GetAccount(email)
	if !ok {
		s.redirectSSOError(w, r, "OIDC_ACCOUNT_NOT_FOUND", errors.New("mailbox not found: "+email))
		return
	}
	if acct.Disabled {
		s.redirectSSOError(w, r, "ACCOUNT_DISABLED", errors.New("account disabled"))
		return
	}
	if !s.tenantActive(email) {
		s.redirectSSOError(w, r, "TENANT_SUSPENDED", errors.New("tenant suspended"))
		return
	}
	sec, hasSec := s.registry.GetAccountSecurity(email)
	if !hasSec || sec.EngineSecret == "" {
		s.redirectSSOError(w, r, "OIDC_NOT_PROVISIONED", errors.New("account has no gateway-managed engine credential"))
		return
	}
	engineSecret, err := s.decryptSecret(sec.EngineSecret)
	if err != nil {
		s.redirectSSOError(w, r, "OIDC_ENGINE_SECRET", err)
		return
	}
	keys := []string{"ip:" + clientIP(r), "addr:" + email}
	if sec.MFAEnabled {
		id, err := s.newMFAChallenge(email, engineSecret, "oidc", keys)
		if err != nil {
			s.redirectSSOError(w, r, "OIDC_MFA", err)
			return
		}
		// 保留登录后的目标页面，MFA 完成后默认进入邮件
		http.Redirect(w, r, "/?mfa="+url.QueryEscape(id), http.StatusFound)
		return
	}
	if _, status, codeName, msg := s.issueSession(w, r, email, engineSecret, "oidc", keys); status != 0 {
		s.redirectSSOError(w, r, codeName, errors.New(msg))
		return
	}
	http.Redirect(w, r, sanitizeNextRedirect(st.Next), http.StatusFound)
}

// 让 store 导入在仅使用类型时也不被误删；这里显式引用用于文档与编译检查。
var _ = store.AccountSecurity{}
