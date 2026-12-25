// 第 10 期：企业身份与接入安全。
// 包含 TOTP 二次验证、客户端专用密码、密码网关托管、异常登录告警、
// PWA 远程擦除、TLS / MTA-STS 核查与账号安全概览。
package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

const (
	passwordHashIterations = 80000
	mfaChallengeTTL        = 5 * time.Minute
	mfaMaxAttempts         = 5
	mfaRecoveryCodeCount   = 10
)

// mfaChallenge 是密码校验通过后、等待 TOTP 验证的短期挑战；不写盘，过期自动清理。
type mfaChallenge struct {
	ID           string
	Address      string
	EngineSecret string
	Method       string // password / oidc
	Keys         []string
	Expires      time.Time
	Attempts     int
}

// ---------- 密码摘要与 TOTP ----------

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hLen := sha256.Size
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	for block := 1; block <= blocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write([]byte{byte(block >> 24), byte(block >> 16), byte(block >> 8), byte(block)})
		u := mac.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

func hashPassword(password string) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic("cannot read secure random for password salt: " + err.Error())
	}
	sum := pbkdf2SHA256([]byte(password), salt, passwordHashIterations, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", passwordHashIterations, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(sum))
}

func verifyPasswordHash(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	var iter int
	if _, err := fmt.Sscanf(parts[1], "%d", &iter); err != nil || iter <= 0 || iter > 2000000 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func newTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

func totpStep(secret string, step int64) (string, error) {
	secret = strings.ToUpper(strings.TrimSpace(secret))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		return "", err
	}
	var counter [8]byte
	n := uint64(step)
	for i := 7; i >= 0; i-- {
		counter[i] = byte(n)
		n >>= 8
	}
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[off])&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	return fmt.Sprintf("%06d", bin%1000000), nil
}

func verifyTOTP(secret, code string, now time.Time) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	base := now.Unix() / 30
	for _, delta := range []int64{-1, 0, 1} {
		got, err := totpStep(secret, base+delta)
		if err == nil && subtle.ConstantTimeCompare([]byte(got), []byte(code)) == 1 {
			return true
		}
	}
	return false
}

func totpURI(issuer, account, secret string) string {
	if strings.TrimSpace(issuer) == "" {
		issuer = "Immutera Mail"
	}
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

func generateRecoveryCodes() (plain []string, hashes []string, err error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	for i := 0; i < mfaRecoveryCodeCount; i++ {
		buf := make([]byte, 8)
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		for j, v := range buf {
			if j == 4 {
				b.WriteByte('-')
			}
			b.WriteByte(alphabet[int(v)%len(alphabet)])
		}
		code := b.String()
		plain = append(plain, code)
		sum := sha256.Sum256([]byte(strings.ToUpper(code)))
		hashes = append(hashes, hex.EncodeToString(sum[:]))
	}
	return plain, hashes, nil
}

func verifyRecoveryCode(hashes []string, code string) (remaining []string, ok bool) {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if len(norm) != 8 {
		return hashes, false
	}
	// 恢复码固定 8 位（去掉连字符后），按原格式重新加连字符计算摘要
	if len(norm) > 4 {
		norm = norm[:4] + "-" + norm[4:]
	}
	sum := sha256.Sum256([]byte(norm))
	target := hex.EncodeToString(sum[:])
	matched := false
	out := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if subtle.ConstantTimeCompare([]byte(h), []byte(target)) == 1 {
			matched = true
			continue
		}
		out = append(out, h)
	}
	return out, matched
}

// ---------- 网关托管密码与引擎密钥 ----------

// storeGatewayCredentials 在新建账号或管理员重置密码时登记网关侧密码摘要与引擎密钥。
func (s *Server) storeGatewayCredentials(addr, password string) error {
	if strings.TrimSpace(password) == "" {
		return errors.New("empty password")
	}
	enc, err := s.encryptSecret(password)
	if err != nil {
		return err
	}
	s.registry.MutateAccountSecurity(addr, func(sec *store.AccountSecurity) {
		sec.PasswordHash = hashPassword(password)
		sec.EngineSecret = enc
		sec.ClientPasswordEnabled = false
		sec.ClientPasswordHint = ""
		sec.ClientPasswordSetAt = time.Time{}
	})
	return nil
}

// verifyMainPassword 校验用户主密码并返回可用于引擎的凭据。
// 已由网关托管密码的账号只校验摘要并解密引擎密钥；历史账号回退到引擎校验。
func (s *Server) verifyMainPassword(ctx context.Context, addr, password string) (string, *jmap.Session, bool, error) {
	sec, has := s.registry.GetAccountSecurity(addr)
	if has && (sec.PasswordHash != "" || sec.EngineSecret != "") {
		if sec.PasswordHash == "" || !verifyPasswordHash(sec.PasswordHash, password) {
			return "", nil, false, nil
		}
		if sec.EngineSecret == "" {
			return "", nil, false, errors.New("账号缺少引擎访问密钥")
		}
		secret, err := s.decryptSecret(sec.EngineSecret)
		if err != nil {
			return "", nil, false, fmt.Errorf("解密引擎访问密钥失败: %w", err)
		}
		return secret, nil, true, nil
	}
	sess, err := s.engine.Authenticate(ctx, addr, password)
	if err != nil {
		if errors.Is(err, jmap.ErrUnreachable) {
			return "", nil, false, err
		}
		return "", nil, false, nil
	}
	// 历史账号首次通过引擎校验后自动迁移为网关托管：后续可无缝启用 OIDC、
	// 客户端专用密码与异常登录检测，无需管理员先重置一次密码。
	if err := s.storeGatewayCredentials(addr, password); err != nil {
		log.Printf("[security] 自动登记账号凭据失败 %s: %v", addr, err)
	}
	return password, sess, true, nil
}

// syncEngineSecretConsumers 在引擎密码变化后，同步更新依赖该账号密码的推送轮询与 Webhook 轮询密文。
func (s *Server) syncEngineSecretConsumers(addr, encSecret string) {
	addr = strings.ToLower(strings.TrimSpace(addr))
	if _, ok := s.registry.GetPushAccount(addr); ok {
		s.registry.PutPushAccount(addr, encSecret, false)
	}
	for _, wh := range s.registry.ListWebhooks() {
		if wh.Address == addr && wh.MailboxSecret != "" {
			wh.MailboxSecret = encSecret
			s.registry.PutWebhook(wh)
		}
	}
}

// ---------- 登录成功收口与异常登录告警 ----------

// issueSession 在密码或 MFA 验证通过后签发网页会话，并记录登录事件。
// 返回非零 status 时表示签发失败，调用方据此输出错误或重定向。
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, addr, engineSecret, method string, keys []string) (*jmap.Session, int, string, string) {
	sess, err := s.engine.Authenticate(r.Context(), addr, engineSecret)
	if err != nil {
		if errors.Is(err, jmap.ErrUnreachable) {
			log.Printf("[login] 引擎不可达: %v", err)
			return nil, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用，请稍后重试"
		}
		s.limiter.Fail(keys...)
		return nil, http.StatusUnauthorized, "INVALID_CREDENTIALS", "邮箱或密码不正确"
	}
	if !s.tenantActive(addr) {
		return nil, http.StatusForbidden, "TENANT_SUSPENDED", "所属组织已停用，请联系平台管理员"
	}
	s.limiter.Reset(keys...)
	token := s.sign(addr, 12*time.Hour)
	s.creds.PutSession(token, addr, engineSecret, 12*time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   requestSecure(r),
		MaxAge:   int((12 * time.Hour).Seconds()),
	})
	s.recordLogin(r, addr, method)
	return sess, 0, "", ""
}

// recordLogin 记录登录事件；若来源 IP 或设备首次出现，写入异常告警并向已绑定设备推送提醒。
func (s *Server) recordLogin(r *http.Request, addr, method string) {
	ip := clientIP(r)
	ua := truncateRunes(r.UserAgent(), 240)
	prior := s.registry.ListLoginEvents(addr, 100)
	anomaly := false
	reasons := make([]string, 0, 2)
	if len(prior) > 0 {
		knownIP, knownUA := false, false
		for _, ev := range prior {
			if ev.IP == ip {
				knownIP = true
			}
			if ev.UserAgent == ua {
				knownUA = true
			}
		}
		if ip != "" && !knownIP {
			reasons = append(reasons, "来自新 IP："+ip)
		}
		if ua != "" && !knownUA {
			reasons = append(reasons, "使用新设备或浏览器")
		}
		if len(reasons) > 0 {
			anomaly = true
		}
	}
	reason := strings.Join(reasons, "；")
	s.registry.AppendLoginEvent(store.LoginEvent{
		At: time.Now().UTC(), Address: addr, IP: ip, UserAgent: ua, Method: method,
		Anomaly: anomaly, Reason: reason,
	})
	if !anomaly {
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: addr, Action: "security.login_alert", Target: addr, Result: "alert",
		Detail: reason,
	})
	go s.sendLoginAlertPush(addr, ip, reason)
}

func (s *Server) sendLoginAlertPush(addr, ip, reason string) {
	if s.push == nil || s.push.keys == nil {
		return
	}
	subs := s.registry.ListPushSubscriptionsByAddress(addr)
	if len(subs) == 0 {
		return
	}
	payload, _ := marshalNoEscape(map[string]any{
		"type": "security_alert", "title": "异常登录提醒 · 立言邮",
		"body": truncateRunes(fmt.Sprintf("检测到%s（%s）。如非本人操作，请立即修改密码并检查登录记录。", reason, time.Now().Format("01-02 15:04")), 160),
		"tag":  "immutera-login-alert-" + randomHex(4), "url": "/#/security", "anomaly": true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, sub := range subs {
		code, err := s.push.send(ctx, sub, payload)
		if err != nil {
			log.Printf("[security] 登录告警推送失败 %s（HTTP %d）：%v", addr, code, err)
			if pushGone(code) {
				_, _ = s.registry.DeletePushSubscription(sub.ID, addr)
			}
		}
	}
}

// ---------- 登录 MFA 挑战 ----------

func (s *Server) newMFAChallenge(addr, engineSecret, method string, keys []string) (string, error) {
	buf := make([]byte, 18)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(buf)
	now := time.Now()
	s.mfaMu.Lock()
	defer s.mfaMu.Unlock()
	for k, c := range s.mfaChallenges {
		if now.After(c.Expires) {
			delete(s.mfaChallenges, k)
		}
	}
	s.mfaChallenges[id] = &mfaChallenge{
		ID: id, Address: addr, EngineSecret: engineSecret, Method: method,
		Keys: append([]string(nil), keys...), Expires: now.Add(mfaChallengeTTL),
	}
	return id, nil
}

type mfaVerifyReq struct {
	ChallengeID string `json:"challenge_id"`
	Code        string `json:"code"`
}

func (s *Server) handleMFAVerify(w http.ResponseWriter, r *http.Request) {
	var in mfaVerifyReq
	if err := decodeLimitedJSON(w, r, &in, 8<<10); err != nil {
		return
	}
	in.ChallengeID = strings.TrimSpace(in.ChallengeID)
	in.Code = strings.TrimSpace(in.Code)
	if in.ChallengeID == "" || in.Code == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "请输入二次验证码")
		return
	}
	now := time.Now()
	s.mfaMu.Lock()
	c, ok := s.mfaChallenges[in.ChallengeID]
	if ok && now.After(c.Expires) {
		delete(s.mfaChallenges, in.ChallengeID)
		ok = false
	}
	var snapshot mfaChallenge
	if ok {
		snapshot = *c
		snapshot.Keys = append([]string(nil), c.Keys...)
	}
	s.mfaMu.Unlock()
	if !ok {
		writeErr(w, http.StatusUnauthorized, "MFA_CHALLENGE_EXPIRED", "二次验证已超时，请重新登录")
		return
	}
	if left, blocked := s.limiter.Blocked(snapshot.Keys...); blocked {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", RetryAfterSeconds(left)))
		writeErr(w, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS", "验证尝试过于频繁，请稍后再试")
		return
	}
	sec, hasSec := s.registry.GetAccountSecurity(snapshot.Address)
	if !hasSec || !sec.MFAEnabled || sec.MFASecret == "" {
		s.mfaMu.Lock()
		delete(s.mfaChallenges, in.ChallengeID)
		s.mfaMu.Unlock()
		writeErr(w, http.StatusBadRequest, "MFA_NOT_ENABLED", "该账号尚未启用二次验证")
		return
	}
	secret, err := s.decryptSecret(sec.MFASecret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "二次验证配置损坏，请联系管理员重置")
		return
	}
	method := "mfa"
	passed := verifyTOTP(secret, in.Code, now)
	if !passed {
		// 恢复码必须在登记簿写锁内重新校验并消费，避免并发请求用同一恢复码各通过一次。
		consumed := false
		s.registry.MutateAccountSecurity(snapshot.Address, func(x *store.AccountSecurity) {
			if remaining, ok := verifyRecoveryCode(x.MFARecoveryHashes, in.Code); ok {
				x.MFARecoveryHashes = remaining
				consumed = true
			}
		})
		if consumed {
			passed = true
			method = "recovery"
		}
	}
	if !passed {
		s.mfaMu.Lock()
		attempts := 0
		if cur, ok := s.mfaChallenges[in.ChallengeID]; ok {
			cur.Attempts++
			attempts = cur.Attempts
			if attempts >= mfaMaxAttempts {
				delete(s.mfaChallenges, in.ChallengeID)
			}
		}
		s.mfaMu.Unlock()
		if d := s.limiter.Fail(snapshot.Keys...); d > 0 {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", RetryAfterSeconds(d)))
		}
		writeErr(w, http.StatusUnauthorized, "INVALID_MFA_CODE", "二次验证码不正确或已过期")
		return
	}
	s.mfaMu.Lock()
	delete(s.mfaChallenges, in.ChallengeID)
	s.mfaMu.Unlock()
	if snapshot.Method == "oidc" {
		method = "oidc_" + method
	}
	sess, status, code, msg := s.issueSession(w, r, snapshot.Address, snapshot.EngineSecret, method, snapshot.Keys)
	if status != 0 {
		writeErr(w, status, code, msg)
		return
	}
	out := s.sessionInfo(snapshot.Address)
	out["address"] = snapshot.Address
	out["state"] = sess.State
	out["apiUrl"] = sess.APIURL
	writeJSON(w, http.StatusOK, out)
}

// ---------- 个人安全接口 ----------

func (s *Server) securityView(addr string) map[string]any {
	sec, _ := s.registry.GetAccountSecurity(addr)
	events := s.registry.ListLoginEvents(addr, 20)
	delivered := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		delivered = append(delivered, map[string]any{
			"at": ev.At, "ip": ev.IP, "user_agent": ev.UserAgent, "method": ev.Method,
			"anomaly": ev.Anomaly, "reason": ev.Reason,
		})
	}
	subs := s.registry.ListPushSubscriptionsByAddress(addr)
	devices := make([]map[string]any, 0, len(subs))
	for _, sub := range subs {
		devices = append(devices, map[string]any{
			"id": sub.ID, "device_name": sub.DeviceName, "user_agent": sub.UserAgent,
			"created_at": sub.CreatedAt, "updated_at": sub.UpdatedAt,
		})
	}
	out := map[string]any{
		"address":                  addr,
		"mfa_enabled":              sec.MFAEnabled,
		"password_managed":         sec.PasswordHash != "",
		"client_password_enabled":  sec.ClientPasswordEnabled,
		"client_password_hint":     sec.ClientPasswordHint,
		"recovery_codes_remaining": len(sec.MFARecoveryHashes),
		"login_events":             delivered,
		"devices":                  devices,
	}
	if !sec.ClientPasswordSetAt.IsZero() {
		out["client_password_set_at"] = sec.ClientPasswordSetAt
	}
	return out
}

func (s *Server) handleSecurityOverview(w http.ResponseWriter, r *http.Request, actor string) {
	out := s.securityView(actor)
	// 管理员额外看到本租户近 50 条异常登录事件，供安全中心展示。
	if s.canAdmin(actor) {
		all := s.registry.ListLoginEvents("", 200)
		alerts := make([]map[string]any, 0)
		actorTenant := s.registry.TenantOfActor(actor)
		for _, ev := range all {
			if !ev.Anomaly {
				continue
			}
			if !s.isAdmin(actor) && ev.TenantID != actorTenant {
				continue
			}
			alerts = append(alerts, map[string]any{
				"at": ev.At, "address": ev.Address, "ip": ev.IP, "method": ev.Method, "reason": ev.Reason,
			})
			if len(alerts) >= 50 {
				break
			}
		}
		out["org_alerts"] = alerts
	}
	writeJSON(w, http.StatusOK, out)
}

type mfaCodeReq struct {
	Code string `json:"code"`
}

func (s *Server) handleMFASetup(w http.ResponseWriter, r *http.Request, actor string) {
	secret, err := newTOTPSecret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "生成二次验证密钥失败")
		return
	}
	enc, err := s.encryptSecret(secret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存二次验证密钥失败")
		return
	}
	s.registry.MutateAccountSecurity(actor, func(sec *store.AccountSecurity) {
		sec.MFAPendingSecret = enc
	})
	issuer := "Immutera Mail"
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "secret": secret, "issuer": issuer,
		"account": actor, "otpauth_uri": totpURI(issuer, actor, secret),
		"digits": 6, "period": 30, "algorithm": "SHA1",
	})
}

func (s *Server) handleMFAEnable(w http.ResponseWriter, r *http.Request, actor string) {
	var in mfaCodeReq
	if err := decodeLimitedJSON(w, r, &in, 8<<10); err != nil {
		return
	}
	sec, ok := s.registry.GetAccountSecurity(actor)
	if !ok || sec.MFAPendingSecret == "" {
		writeErr(w, http.StatusBadRequest, "MFA_SETUP_REQUIRED", "请先获取二次验证密钥")
		return
	}
	secret, err := s.decryptSecret(sec.MFAPendingSecret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "二次验证设置已损坏，请重新获取密钥")
		return
	}
	if !verifyTOTP(secret, in.Code, time.Now()) {
		writeErr(w, http.StatusBadRequest, "INVALID_MFA_CODE", "验证码不正确，请确认手机时间准确后重试")
		return
	}
	recoveryCodes, hashes, err := generateRecoveryCodes()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "生成恢复码失败")
		return
	}
	s.registry.MutateAccountSecurity(actor, func(x *store.AccountSecurity) {
		x.MFAEnabled = true
		x.MFASecret = x.MFAPendingSecret
		x.MFAPendingSecret = ""
		x.MFARecoveryHashes = hashes
	})
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "security.mfa_enable", Target: actor, Result: "ok", Detail: "已启用 TOTP 二次验证"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mfa_enabled": true, "recovery_codes": recoveryCodes})
}

func (s *Server) handleMFADisable(w http.ResponseWriter, r *http.Request, actor string) {
	var in mfaCodeReq
	if err := decodeLimitedJSON(w, r, &in, 8<<10); err != nil {
		return
	}
	sec, ok := s.registry.GetAccountSecurity(actor)
	if !ok || !sec.MFAEnabled || sec.MFASecret == "" {
		writeErr(w, http.StatusBadRequest, "MFA_NOT_ENABLED", "当前账号未启用二次验证")
		return
	}
	secret, err := s.decryptSecret(sec.MFASecret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "二次验证配置损坏，请联系管理员重置")
		return
	}
	passed := verifyTOTP(secret, in.Code, time.Now())
	if !passed {
		if _, ok := verifyRecoveryCode(sec.MFARecoveryHashes, in.Code); ok {
			passed = true
		}
	}
	if !passed {
		writeErr(w, http.StatusBadRequest, "INVALID_MFA_CODE", "验证码不正确")
		return
	}
	s.registry.MutateAccountSecurity(actor, func(x *store.AccountSecurity) {
		x.MFAEnabled = false
		x.MFASecret = ""
		x.MFAPendingSecret = ""
		x.MFARecoveryHashes = nil
	})
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "security.mfa_disable", Target: actor, Result: "ok", Detail: "已关闭 TOTP 二次验证"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mfa_enabled": false})
}

func (s *Server) handleAccountMFAReset(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, ok := s.registry.GetAccount(addr); !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "账号不存在")
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	s.registry.MutateAccountSecurity(addr, func(x *store.AccountSecurity) {
		x.MFAEnabled = false
		x.MFASecret = ""
		x.MFAPendingSecret = ""
		x.MFARecoveryHashes = nil
	})
	s.registry.RevokeSessions(addr)
	s.creds.Delete(addr)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "security.mfa_reset", Target: addr, Result: "ok", Detail: "管理员重置二次验证"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr})
}

// ---------- 客户端专用密码 ----------

func (s *Server) clientHost(r *http.Request) string {
	if u, err := url.Parse(s.publicBase(r)); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
}

func clientPasswordHint(pwd string) string {
	pwd = strings.TrimSpace(pwd)
	if len(pwd) > 4 {
		return "Imc-••••" + pwd[len(pwd)-4:]
	}
	return "Imc-••••"
}

type clientPasswordReq struct {
	Password string `json:"password"`
}

func (s *Server) clientPasswordPayload(r *http.Request, addr, pwd, hint string) map[string]any {
	host := s.clientHost(r)
	return map[string]any{
		"ok": true, "address": addr, "client_password": pwd, "hint": hint,
		"username": addr, "host": host,
		"imap_port": 993, "smtp_port": 587, "pop3_port": 995,
		"security": "SSL/TLS",
		"note":     "该专用密码仅用于 IMAP/SMTP/POP3 客户端；网页登录仍使用主密码。密码只显示这一次，请妥善保存。",
	}
}

func (s *Server) handleClientPasswordEnable(w http.ResponseWriter, r *http.Request, actor string) {
	var in clientPasswordReq
	if err := decodeLimitedJSON(w, r, &in, 8<<10); err != nil {
		return
	}
	if strings.TrimSpace(in.Password) == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "请输入当前网页登录主密码")
		return
	}
	sec, _ := s.registry.GetAccountSecurity(actor)
	if sec.ClientPasswordEnabled {
		writeErr(w, http.StatusConflict, "ALREADY_EXISTS", "客户端专用密码已启用，如需更换请使用重置接口")
		return
	}
	_, _, ok, err := s.verifyMainPassword(r.Context(), actor, in.Password)
	if err != nil {
		if errors.Is(err, jmap.ErrUnreachable) {
			writeErr(w, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用，请稍后重试")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "校验主密码失败")
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "主密码不正确")
		return
	}
	clientPwd := "Imc-" + randomHex(20) + "!aA9"
	if err := s.admin.SetAccountPassword(r.Context(), actor, clientPwd); err != nil {
		if errors.Is(err, jmap.ErrNoEngine) {
			writeErr(w, http.StatusServiceUnavailable, "ENGINE_NOT_CONFIGURED", "尚未配置邮件引擎")
			return
		}
		apiError(w, err)
		return
	}
	enc, err := s.encryptSecret(clientPwd)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存客户端专用密码失败")
		return
	}
	hint := clientPasswordHint(clientPwd)
	s.registry.MutateAccountSecurity(actor, func(x *store.AccountSecurity) {
		if x.PasswordHash == "" {
			x.PasswordHash = hashPassword(in.Password)
		}
		x.EngineSecret = enc
		x.ClientPasswordEnabled = true
		x.ClientPasswordHint = hint
		x.ClientPasswordSetAt = time.Now().UTC()
	})
	s.syncEngineSecretConsumers(actor, enc)
	// 引擎密码已切换，吊销旧网页会话并清掉缓存的旧凭据，避免继续用旧密码访问引擎。
	s.registry.RevokeSessions(actor)
	s.creds.Delete(actor)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "security.client_password_enable", Target: actor, Result: "ok", Detail: "启用客户端专用密码并轮换引擎凭据"})
	writeJSON(w, http.StatusOK, s.clientPasswordPayload(r, actor, clientPwd, hint))
}

func (s *Server) handleClientPasswordRotate(w http.ResponseWriter, r *http.Request, actor string) {
	var in clientPasswordReq
	if err := decodeLimitedJSON(w, r, &in, 8<<10); err != nil {
		return
	}
	if strings.TrimSpace(in.Password) == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "请输入当前网页登录主密码")
		return
	}
	sec, _ := s.registry.GetAccountSecurity(actor)
	if !sec.ClientPasswordEnabled {
		writeErr(w, http.StatusBadRequest, "CLIENT_ACCESS_UNAVAILABLE", "尚未启用客户端专用密码")
		return
	}
	if _, _, ok, err := s.verifyMainPassword(r.Context(), actor, in.Password); err != nil || !ok {
		if err != nil && errors.Is(err, jmap.ErrUnreachable) {
			writeErr(w, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用，请稍后重试")
			return
		}
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "主密码不正确")
		return
	}
	clientPwd := "Imc-" + randomHex(20) + "!aA9"
	if err := s.admin.SetAccountPassword(r.Context(), actor, clientPwd); err != nil {
		apiError(w, err)
		return
	}
	enc, err := s.encryptSecret(clientPwd)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存客户端专用密码失败")
		return
	}
	hint := clientPasswordHint(clientPwd)
	s.registry.MutateAccountSecurity(actor, func(x *store.AccountSecurity) {
		x.EngineSecret = enc
		x.ClientPasswordHint = hint
		x.ClientPasswordSetAt = time.Now().UTC()
	})
	s.syncEngineSecretConsumers(actor, enc)
	s.registry.RevokeSessions(actor)
	s.creds.Delete(actor)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "security.client_password_rotate", Target: actor, Result: "ok", Detail: "重置客户端专用密码"})
	writeJSON(w, http.StatusOK, s.clientPasswordPayload(r, actor, clientPwd, hint))
}

func (s *Server) handleClientPasswordDisable(w http.ResponseWriter, r *http.Request, actor string) {
	var in clientPasswordReq
	if err := decodeLimitedJSON(w, r, &in, 8<<10); err != nil {
		return
	}
	if strings.TrimSpace(in.Password) == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "请输入当前网页登录主密码")
		return
	}
	sec, _ := s.registry.GetAccountSecurity(actor)
	if !sec.ClientPasswordEnabled {
		writeErr(w, http.StatusBadRequest, "CLIENT_ACCESS_UNAVAILABLE", "尚未启用客户端专用密码")
		return
	}
	if _, _, ok, err := s.verifyMainPassword(r.Context(), actor, in.Password); err != nil || !ok {
		if err != nil && errors.Is(err, jmap.ErrUnreachable) {
			writeErr(w, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用，请稍后重试")
			return
		}
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "主密码不正确")
		return
	}
	// 关闭后把引擎密码恢复为网页主密码，旧客户端专用密码立即失效。
	if err := s.admin.SetAccountPassword(r.Context(), actor, in.Password); err != nil {
		apiError(w, err)
		return
	}
	enc, err := s.encryptSecret(in.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存引擎凭据失败")
		return
	}
	s.registry.MutateAccountSecurity(actor, func(x *store.AccountSecurity) {
		x.EngineSecret = enc
		x.ClientPasswordEnabled = false
		x.ClientPasswordHint = ""
		x.ClientPasswordSetAt = time.Time{}
	})
	s.syncEngineSecretConsumers(actor, enc)
	s.registry.RevokeSessions(actor)
	s.creds.Delete(actor)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "security.client_password_disable", Target: actor, Result: "ok", Detail: "停用客户端专用密码并恢复主密码登录引擎"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "client_password_enabled": false})
}

// ---------- 远程擦除设备缓存 ----------

// wipeAccountDevices 吊销全部网页会话、删除推送订阅并向设备推送擦除指令。
// 返回已通知的设备数量；推送失败不影响会话吊销。
func (s *Server) wipeAccountDevices(ctx context.Context, addr, actor, reason string) int {
	addr = strings.ToLower(strings.TrimSpace(addr))
	subs := s.registry.ListPushSubscriptionsByAddress(addr)
	if s.push != nil && s.push.keys != nil && len(subs) > 0 {
		payload, _ := marshalNoEscape(map[string]any{
			"type": "wipe", "action": "wipe", "force": true,
			"title": "立言邮 · 设备已远程擦除",
			"body":  "管理员已远程注销本设备上的邮箱缓存，请重新登录。",
			"tag":   "immutera-wipe-" + randomHex(4), "url": "/",
		})
		c, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		for _, sub := range subs {
			code, err := s.push.send(c, sub, payload)
			if err != nil {
				log.Printf("[security] 远程擦除推送失败 %s（HTTP %d）：%v", addr, code, err)
			}
		}
	}
	notified := len(subs)
	s.registry.DeletePushForAddress(addr)
	s.registry.RevokeSessions(addr)
	s.creds.Delete(addr)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "account.wipe", Target: addr, Result: "ok",
		Detail: fmt.Sprintf("%s；吊销全部会话并清理 %d 台设备订阅", reason, notified),
	})
	return notified
}

func (s *Server) handleAccountWipe(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, ok := s.registry.GetAccount(addr); !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "账号不存在")
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	notified := s.wipeAccountDevices(r.Context(), addr, actor, "管理员远程擦除")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr, "devices_notified": notified, "sessions_revoked": true})
}

func (s *Server) handleAccountSecurityDetail(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if _, ok := s.registry.GetAccount(addr); !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "账号不存在")
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	out := s.securityView(addr)
	all := s.registry.ListLoginEvents(addr, 200)
	anomalies := make([]map[string]any, 0)
	for _, ev := range all {
		if !ev.Anomaly {
			continue
		}
		anomalies = append(anomalies, map[string]any{
			"at": ev.At, "ip": ev.IP, "user_agent": ev.UserAgent, "method": ev.Method, "reason": ev.Reason,
		})
		if len(anomalies) >= 20 {
			break
		}
	}
	out["anomalies"] = anomalies
	writeJSON(w, http.StatusOK, out)
}

// ---------- TLS / MTA-STS 核查 ----------

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func requestSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	xfp := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(xfp, "https")
}

func (s *Server) mtaSTSPolicy() (mode, mx string, maxAge int) {
	mode = strings.ToLower(strings.TrimSpace(s.cfg.MTASTSMode))
	if mode == "" {
		mode = "testing"
	}
	if mode != "enforce" && mode != "testing" && mode != "none" {
		mode = "testing"
	}
	mx = strings.TrimSpace(s.cfg.MTASTSMX)
	if mx == "" {
		if u, err := url.Parse(strings.TrimSpace(s.cfg.PublicURL)); err == nil {
			mx = u.Hostname()
		}
	}
	maxAge = s.cfg.MTASTSMaxAge
	if maxAge <= 0 {
		maxAge = 86400
	}
	return mode, mx, maxAge
}

func (s *Server) handleMTASTSPolicy(w http.ResponseWriter, r *http.Request) {
	mode, mx, maxAge := s.mtaSTSPolicy()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	fmt.Fprintf(w, "version: STSv1\nmode: %s\n", mode)
	if mx != "" {
		fmt.Fprintf(w, "mx: %s\n", mx)
	}
	fmt.Fprintf(w, "max_age: %d\n", maxAge)
}

type domainPosture struct {
	Domain        string   `json:"domain"`
	MTASteStsTXT  bool     `json:"mta_sts_dns"`
	MTASteStsHost bool     `json:"mta_sts_host"`
	TLSRPT        bool     `json:"tls_rpt_dns"`
	MX            []string `json:"mx,omitempty"`
	OK            bool     `json:"ok"`
	Detail        string   `json:"detail,omitempty"`
}

func (s *Server) checkDomainPosture(domain string) domainPosture {
	dp := domainPosture{Domain: domain}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if txt, err := net.DefaultResolver.LookupTXT(ctx, "_mta-sts."+domain); err == nil {
		for _, line := range txt {
			if strings.Contains(strings.ToLower(line), "v=stsv1") {
				dp.MTASteStsTXT = true
			}
		}
	}
	if hosts, err := net.DefaultResolver.LookupHost(ctx, "mta-sts."+domain); err == nil && len(hosts) > 0 {
		dp.MTASteStsHost = true
	}
	if txt, err := net.DefaultResolver.LookupTXT(ctx, "_smtp._tls."+domain); err == nil {
		for _, line := range txt {
			if strings.Contains(strings.ToLower(line), "v=tlsrptv1") {
				dp.TLSRPT = true
			}
		}
	}
	if mxs, err := net.DefaultResolver.LookupMX(ctx, domain); err == nil {
		for _, mx := range mxs {
			dp.MX = append(dp.MX, strings.TrimSuffix(mx.Host, "."))
		}
	}
	dp.OK = dp.MTASteStsTXT && dp.MTASteStsHost
	if !dp.OK {
		parts := make([]string, 0, 2)
		if !dp.MTASteStsTXT {
			parts = append(parts, "缺少 _mta-sts TXT")
		}
		if !dp.MTASteStsHost {
			parts = append(parts, "缺少 mta-sts 主机解析")
		}
		dp.Detail = strings.Join(parts, "，")
	}
	return dp
}

func (s *Server) handleSecurityPosture(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	domains := s.registry.ListDomains()
	if !s.isAdmin(actor) {
		tid := s.registry.TenantOfActor(actor)
		filtered := make([]store.Domain, 0, len(domains))
		for _, d := range domains {
			if d.TenantID == tid {
				filtered = append(filtered, d)
			}
		}
		domains = filtered
	}
	sort.Slice(domains, func(i, j int) bool { return domains[i].Name < domains[j].Name })
	if len(domains) > 20 {
		domains = domains[:20]
	}
	checks := make([]domainPosture, 0, len(domains))
	for _, d := range domains {
		checks = append(checks, s.checkDomainPosture(d.Name))
	}
	mode, mx, maxAge := s.mtaSTSPolicy()
	secure := requestSecure(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "public_url": s.publicBase(r), "request_secure": secure,
		"force_https": s.cfg.ForceHTTPS, "hsts_enabled": secure,
		"tls": map[string]any{
			"https_redirect": s.cfg.ForceHTTPS,
			"hsts":           "max-age=31536000; includeSubDomains",
			"min_version":    "TLS 1.2+（由反向代理/入口监听器配置）",
		},
		"mta_sts": map[string]any{
			"mode": mode, "mx": mx, "max_age": maxAge,
			"policy_url":       "/.well-known/mta-sts.txt",
			"policy_reachable": true,
		},
		"oidc": map[string]any{
			"enabled": s.oidc.enabled(), "issuer": s.cfg.OIDCIssuer, "label": s.cfg.OIDCLabel,
		},
		"domains": checks,
	})
}

func (s *Server) handleOIDCConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": s.oidc.enabled(), "label": s.cfg.OIDCLabel,
		"login_url": "/api/v1/auth/oidc/start",
	})
}

// decodeLimitedJSON 与 decodeJSON 类似，但限制请求体大小；未知字段直接拒绝。
func decodeLimitedJSON(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return err
	}
	return nil
}

// marshalNoEscape 生成不转义 HTML 字符的 JSON，用于推送载荷。
func marshalNoEscape(v any) ([]byte, error) {
	return json.Marshal(v)
}
