// 第 8 期：移动端 PWA 新邮件 Web Push。
// 使用标准库实现 VAPID（RFC 8292，ES256）+ aes128gcm 载荷加密（RFC 8291），不引第三方依赖。
package httpapi

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

const (
	pushMaxSubscriptions = 10
	pushRecordSize       = 4096
	pushDefaultTTL       = 86400
)

type vapidKeys struct {
	priv      *ecdsa.PrivateKey
	publicRaw []byte // 65 字节未压缩 P-256 公钥（以 0x04 开头）
	publicB64 string // base64url（无填充），作为 applicationServerKey 返回给浏览器
	subject   string
	keyFile   string
	persisted bool
}

type vapidKeyFileJSON struct {
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
}

type pushService struct {
	cfg    configPush
	keys   *vapidKeys
	client *http.Client
}

// configPush 只保留推送所需配置，避免 pushService 直接依赖整个 config.Config。
type configPush struct {
	EngineURL string
}

func newPushService(cfg config.Config) *pushService {
	keys, err := loadOrCreateVAPID(cfg)
	if err != nil {
		log.Printf("[push] VAPID 密钥初始化失败，PWA 推送将不可用: %v", err)
		keys = nil
	}
	return &pushService{cfg: configPush{EngineURL: cfg.EngineURL}, keys: keys, client: &http.Client{Timeout: 12 * time.Second}}
}

func defaultVAPIDKeyFile(cfg config.Config) string {
	if strings.TrimSpace(cfg.VAPIDKeyFile) != "" {
		return strings.TrimSpace(cfg.VAPIDKeyFile)
	}
	if strings.TrimSpace(cfg.StateFile) != "" {
		return strings.TrimSpace(cfg.StateFile) + ".vapid.json"
	}
	return "vapid-keys.json"
}

func decodeB64URL(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, "=")
	if raw == "" {
		return nil, errors.New("空的 base64url 值")
	}
	return base64.RawURLEncoding.DecodeString(raw)
}

func ecdsaPrivateFromScalar(raw []byte) (*ecdsa.PrivateKey, error) {
	if len(raw) != 32 {
		return nil, fmt.Errorf("VAPID 私钥长度应为 32 字节，实际 %d", len(raw))
	}
	d := new(big.Int).SetBytes(raw)
	if d.Sign() <= 0 || d.Cmp(elliptic.P256().Params().N) >= 0 {
		return nil, errors.New("VAPID 私钥数值超出 P-256 范围")
	}
	x, y := elliptic.P256().ScalarBaseMult(raw)
	return &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, D: d}, nil
}

func vapidKeyFromPrivate(priv *ecdsa.PrivateKey, subject, keyFile string, persisted bool) (*vapidKeys, error) {
	if priv == nil || priv.D == nil || priv.Curve != elliptic.P256() {
		return nil, errors.New("无效的 P-256 私钥")
	}
	pub := elliptic.Marshal(elliptic.P256(), priv.X, priv.Y)
	subject = strings.TrimSpace(subject)
	if !(strings.HasPrefix(subject, "mailto:") && strings.Contains(subject, "@")) &&
		!(strings.HasPrefix(subject, "https://") && strings.Contains(strings.TrimPrefix(subject, "https://"), ".")) {
		subject = "mailto:noreply@ysdv.cn"
	}
	return &vapidKeys{
		priv: priv, publicRaw: pub, publicB64: base64.RawURLEncoding.EncodeToString(pub),
		subject: subject, keyFile: keyFile, persisted: persisted,
	}, nil
}

// loadOrCreateVAPID 优先使用环境变量私钥；未配置时从磁盘密钥文件恢复；都没有则生成并持久化，
// 保证网关重启后同一批浏览器推送订阅仍然可用。
func loadOrCreateVAPID(cfg config.Config) (*vapidKeys, error) {
	keyFile := defaultVAPIDKeyFile(cfg)
	if cfg.VAPIDPrivateKey != "" {
		raw, err := decodeB64URL(cfg.VAPIDPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("解析 IM_VAPID_PRIVATE_KEY 失败: %w", err)
		}
		if len(raw) == 65 && raw[0] == 0x04 {
			raw = raw[1:33] // 兼容误填含前缀的 65 字节私钥块
		}
		priv, err := ecdsaPrivateFromScalar(raw)
		if err != nil {
			return nil, err
		}
		k, err := vapidKeyFromPrivate(priv, cfg.VAPIDSubject, keyFile, false)
		if err != nil {
			return nil, err
		}
		if cfg.VAPIDPublicKey != "" {
			if want, derr := decodeB64URL(cfg.VAPIDPublicKey); derr == nil && subtle.ConstantTimeCompare(want, k.publicRaw) != 1 {
				log.Printf("[push] 警告：IM_VAPID_PUBLIC_KEY 与私钥推导公钥不一致，已按私钥推导值启用")
			}
		}
		return k, nil
	}
	if raw, err := os.ReadFile(keyFile); err == nil {
		var jf vapidKeyFileJSON
		if json.Unmarshal(raw, &jf) == nil && jf.PrivateKey != "" {
			if b, derr := decodeB64URL(jf.PrivateKey); derr == nil {
				if priv, perr := ecdsaPrivateFromScalar(b); perr == nil {
					return vapidKeyFromPrivate(priv, cfg.VAPIDSubject, keyFile, true)
				}
			}
		}
		log.Printf("[push] VAPID 密钥文件 %s 损坏，重新生成", keyFile)
	}
	// 生成新 P-256 密钥
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	k, err := vapidKeyFromPrivate(priv, cfg.VAPIDSubject, keyFile, false)
	if err != nil {
		return nil, err
	}
	jf := vapidKeyFileJSON{
		PublicKey:  k.publicB64,
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv.D.FillBytes(make([]byte, 32))),
	}
	body, _ := json.MarshalIndent(jf, "", "  ")
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o750); err == nil {
		if err := os.WriteFile(keyFile, body, 0o600); err == nil {
			k.persisted = true
			log.Printf("[push] 已生成并保存 VAPID 密钥：%s", keyFile)
		} else {
			log.Printf("[push] 警告：VAPID 密钥无法写入 %s（%v），重启后订阅将失效", keyFile, err)
		}
	} else {
		log.Printf("[push] 警告：无法创建 VAPID 密钥目录 %s（%v），重启后订阅将失效", filepath.Dir(keyFile), err)
	}
	return k, nil
}

// ---------- VAPID JWT ----------

type vapidHeader struct {
	Typ string `json:"typ"`
	Alg string `json:"alg"`
}

type vapidClaims struct {
	Aud string `json:"aud"`
	Exp int64  `json:"exp"`
	Sub string `json:"sub"`
}

// authorization 生成 RFC 8292 的 Authorization: vapid t=<jwt>, k=<publicKey>。
func (k *vapidKeys) authorization(endpoint string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("推送端点格式不正确")
	}
	aud := u.Scheme + "://" + u.Host
	h, _ := json.Marshal(vapidHeader{Typ: "JWT", Alg: "ES256"})
	c, _ := json.Marshal(vapidClaims{Aud: aud, Exp: now.Add(12 * time.Hour).Unix(), Sub: k.subject})
	unsigned := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	jwt := unsigned + "." + base64.RawURLEncoding.EncodeToString(sig)
	return "vapid t=" + jwt + ", k=" + k.publicB64, nil
}

// ---------- HKDF / aes128gcm 加密（RFC 8291） ----------

func hkdfExtract(salt, ikm []byte) []byte {
	if len(salt) == 0 {
		salt = make([]byte, sha256.Size)
	}
	mac := hmac.New(sha256.New, salt)
	mac.Write(ikm)
	return mac.Sum(nil)
}

func hkdfExpand(prk, info []byte, length int) []byte {
	out := make([]byte, 0, length)
	var prev []byte
	for counter := byte(1); len(out) < length; counter++ {
		mac := hmac.New(sha256.New, prk)
		mac.Write(prev)
		mac.Write(info)
		mac.Write([]byte{counter})
		prev = mac.Sum(nil)
		out = append(out, prev...)
	}
	return out[:length]
}

// buildWebPushBody 按 RFC 8291 将任意≤~3.8KB 的明文加密为 aes128gcm 请求体。
func buildWebPushBody(payload []byte, p256dhB64, authB64 string) ([]byte, error) {
	uaRaw, err := decodeB64URL(p256dhB64)
	if err != nil {
		return nil, fmt.Errorf("p256dh 格式错误: %w", err)
	}
	authSecret, err := decodeB64URL(authB64)
	if err != nil {
		return nil, fmt.Errorf("auth 格式错误: %w", err)
	}
	return encryptWebPush(payload, uaRaw, authSecret)
}

func encryptWebPush(payload, uaPublicRaw, authSecret []byte) ([]byte, error) {
	curve := ecdh.P256()
	uaPub, err := curve.NewPublicKey(uaPublicRaw)
	if err != nil {
		return nil, fmt.Errorf("推送公钥无效: %w", err)
	}
	if len(authSecret) != 16 {
		return nil, fmt.Errorf("auth secret 长度应为 16 字节，实际 %d", len(authSecret))
	}
	if len(payload) > 3800 {
		return nil, errors.New("推送载荷过大")
	}
	eph, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	asPub := eph.PublicKey().Bytes() // 65 字节未压缩
	prkKey := hkdfExtract(authSecret, shared)
	info := make([]byte, 0, 144)
	info = append(info, []byte("WebPush: info\x00")...)
	info = append(info, uaPublicRaw...)
	info = append(info, asPub...)
	ikm := hkdfExpand(prkKey, info, 32)
	prk := hkdfExtract(salt, ikm)
	cek := hkdfExpand(prk, []byte("Content-Encoding: aes128gcm\x00"), 16)
	nonce := hkdfExpand(prk, []byte("Content-Encoding: nonce\x00"), 12)
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext := make([]byte, 0, len(payload)+1)
	plaintext = append(plaintext, payload...)
	plaintext = append(plaintext, 0x02) // 单记录最后一条分隔符
	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)

	var buf bytes.Buffer
	buf.Write(salt)
	_ = binary.Write(&buf, binary.BigEndian, uint32(pushRecordSize))
	buf.WriteByte(byte(len(asPub)))
	buf.Write(asPub)
	buf.Write(ciphertext)
	return buf.Bytes(), nil
}

// ---------- 发送 ----------

func pushSubscriptionID(endpoint string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(endpoint)))
	return hex.EncodeToString(sum[:16])
}

func (p *pushService) send(ctx context.Context, sub store.PushSubscription, payload []byte) (int, error) {
	if p == nil || p.keys == nil {
		return 0, errors.New("VAPID 未配置")
	}
	body, err := buildWebPushBody(payload, sub.P256dh, sub.Auth)
	if err != nil {
		return 0, err
	}
	auth, err := p.keys.authorization(sub.Endpoint, time.Now())
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", fmt.Sprintf("%d", pushDefaultTTL))
	req.Header.Set("Urgency", "normal")
	req.Header.Set("User-Agent", "Immutera-Push/1.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, nil
	}
	msg := strings.TrimSpace(string(rb))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	if len([]rune(msg)) > 200 {
		msg = string([]rune(msg)[:200]) + "…"
	}
	return resp.StatusCode, fmt.Errorf("HTTP %d：%s", resp.StatusCode, msg)
}

func pushGone(code int) bool {
	return code == http.StatusNotFound || code == http.StatusGone
}

// ---------- 接口 ----------

func (s *Server) handlePushConfig(w http.ResponseWriter, r *http.Request, actor string) {
	if s.push == nil || s.push.keys == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "reason": "服务端未启用 Web Push"})
		return
	}
	addr := strings.ToLower(strings.TrimSpace(actor))
	pa, _ := s.registry.GetPushAccount(addr)
	out := map[string]any{
		"enabled": true, "public_key": s.push.keys.publicB64, "subject": s.push.keys.subject,
		"subscription_count": s.registry.CountPushSubscriptions(addr),
		"account_configured": pa.Secret != "",
		"last_poll_at":       pa.LastPollAt,
		"last_result":        pa.LastResult,
		"last_push_at":       pa.LastPushAt,
	}
	writeJSON(w, http.StatusOK, out)
}

type pushSubscriptionKeys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

type pushSubscribeReq struct {
	Endpoint   string               `json:"endpoint"`
	Keys       pushSubscriptionKeys `json:"keys"`
	DeviceName string               `json:"device_name"`
}

func validatePushEndpoint(endpoint string, allowInsecure bool) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return "", errors.New("推送端点不能为空")
	}
	if len(endpoint) > 1000 {
		return "", errors.New("推送端点过长")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("推送端点必须是 https:// 开头的完整 URL")
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		ip := net.ParseIP(host)
		loopback := strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
		if !allowInsecure || !loopback {
			return "", errors.New("推送端点必须是 https:// 开头的完整 URL")
		}
	}
	return endpoint, nil
}

func validatePushKeys(p256dh, auth string) error {
	uaRaw, err := decodeB64URL(p256dh)
	if err != nil {
		return errors.New("p256dh 公钥格式不正确")
	}
	if len(uaRaw) != 65 || uaRaw[0] != 0x04 {
		return errors.New("p256dh 公钥必须是 65 字节未压缩 P-256 公钥")
	}
	if _, err := ecdh.P256().NewPublicKey(uaRaw); err != nil {
		return errors.New("p256dh 公钥不是合法的 P-256 公钥")
	}
	authRaw, err := decodeB64URL(auth)
	if err != nil || len(authRaw) != 16 {
		return errors.New("auth 密钥必须是 16 字节 base64url 值")
	}
	return nil
}

func truncateRunes(v string, max int) string {
	r := []rune(v)
	if len(r) <= max {
		return v
	}
	return string(r[:max]) + "…"
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request, actor string) {
	if s.push == nil || s.push.keys == nil {
		writeErr(w, http.StatusServiceUnavailable, "PUSH_DISABLED", "服务端未启用 Web Push")
		return
	}
	var in pushSubscribeReq
	if !decodeJSON(w, r, &in) {
		return
	}
	endpoint, err := validatePushEndpoint(in.Endpoint, s.cfg.PushAllowInsecure)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	if err := validatePushKeys(in.Keys.P256dh, in.Keys.Auth); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	addr := strings.ToLower(strings.TrimSpace(actor))
	pwd, ok := s.creds.Get(addr)
	if !ok || strings.TrimSpace(pwd) == "" {
		writeErr(w, http.StatusUnauthorized, "RELOGIN_REQUIRED", "登录凭据已过期，请重新登录后再开启通知")
		return
	}
	enc, err := s.encryptSecret(pwd)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存推送轮询凭据失败")
		return
	}
	device := strings.TrimSpace(in.DeviceName)
	if device == "" {
		device = deviceNameFromUA(r.UserAgent())
	}
	if len([]rune(device)) > 80 {
		device = string([]rune(device)[:80])
	}
	ua := truncateRunes(r.UserAgent(), 240)
	_, hadAccount := s.registry.GetPushAccount(addr)
	sub, count, err := s.registry.UpsertPushSubscription(store.PushSubscription{
		ID: pushSubscriptionID(endpoint), Address: addr, Endpoint: endpoint,
		P256dh: in.Keys.P256dh, Auth: in.Keys.Auth, DeviceName: device, UserAgent: ua,
	}, pushMaxSubscriptions)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrPushLimit):
			writeErr(w, http.StatusBadRequest, "TOO_MANY_DEVICES", fmt.Sprintf("每个账号最多绑定 %d 台推送设备，请先在旧设备关闭通知", pushMaxSubscriptions))
		case errors.Is(err, store.ErrExists):
			writeErr(w, http.StatusConflict, "ENDPOINT_IN_USE", "该推送端点已绑定到其他账号")
		default:
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "订阅信息不完整")
		}
		return
	}
	pa := s.registry.PutPushAccount(addr, enc, !hadAccount)
	out := map[string]any{
		"ok": true, "subscription": map[string]any{
			"id": sub.ID, "device_name": sub.DeviceName, "created_at": sub.CreatedAt, "updated_at": sub.UpdatedAt,
		},
		"subscription_count": count, "last_seen_at": pa.LastSeenAt,
	}
	writeJSON(w, http.StatusOK, out)
}

func deviceNameFromUA(ua string) string {
	low := strings.ToLower(ua)
	osName := ""
	switch {
	case strings.Contains(low, "iphone"):
		osName = "iPhone"
	case strings.Contains(low, "ipad"):
		osName = "iPad"
	case strings.Contains(low, "android"):
		osName = "Android"
	case strings.Contains(low, "windows"):
		osName = "Windows"
	case strings.Contains(low, "mac os") || strings.Contains(low, "macintosh"):
		osName = "macOS"
	case strings.Contains(low, "linux"):
		osName = "Linux"
	}
	browser := "浏览器"
	switch {
	case strings.Contains(low, "edg/"):
		browser = "Edge"
	case strings.Contains(low, "chrome/") || strings.Contains(low, "crios/"):
		browser = "Chrome"
	case strings.Contains(low, "firefox/"):
		browser = "Firefox"
	case strings.Contains(low, "safari/"):
		browser = "Safari"
	}
	if osName != "" {
		return osName + " · " + browser
	}
	return browser + " 设备"
}

type pushUnsubscribeReq struct {
	Endpoint string `json:"endpoint"`
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request, actor string) {
	var in pushUnsubscribeReq
	if !decodeJSON(w, r, &in) {
		return
	}
	id := pushSubscriptionID(in.Endpoint)
	addr := strings.ToLower(strings.TrimSpace(actor))
	remaining, _ := s.registry.DeletePushSubscription(id, addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remaining": remaining})
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request, actor string) {
	if s.push == nil || s.push.keys == nil {
		writeErr(w, http.StatusServiceUnavailable, "PUSH_DISABLED", "服务端未启用 Web Push")
		return
	}
	addr := strings.ToLower(strings.TrimSpace(actor))
	subs := s.registry.ListPushSubscriptionsByAddress(addr)
	if len(subs) == 0 {
		writeErr(w, http.StatusBadRequest, "NO_SUBSCRIPTION", "当前账号尚未开启本设备的新邮件通知")
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"title": "立言邮 · 测试通知",
		"body":  "推送通道正常，新邮件到达时会在这里提醒你。",
		"tag":   "immutera-test",
		"url":   "/#/mail",
		"test":  true,
	})
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	okCount, failCount := 0, 0
	results := make([]map[string]any, 0, len(subs))
	for _, sub := range subs {
		code, err := s.push.send(ctx, sub, payload)
		item := map[string]any{"id": sub.ID, "device_name": sub.DeviceName, "code": code, "status": "ok"}
		if err != nil {
			item["status"], item["error"] = "failed", err.Error()
			failCount++
			if pushGone(code) {
				_, _ = s.registry.DeletePushSubscription(sub.ID, addr)
			}
		} else {
			okCount++
		}
		results = append(results, item)
	}
	if okCount > 0 {
		s.registry.MutatePushAccount(addr, func(pa *store.PushAccount) { pa.LastPushAt = time.Now().UTC() })
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": okCount > 0, "sent": len(subs), "delivered": okCount, "failed": failCount, "results": results,
	})
}

// ---------- 新邮件轮询与推送 ----------

func (s *Server) startPushPoller() {
	if s.push == nil || s.push.keys == nil {
		return
	}
	sec := s.cfg.PushPollSeconds
	if sec <= 0 {
		sec = 8
	}
	go func() {
		t := time.NewTicker(time.Duration(sec) * time.Second)
		defer t.Stop()
		for range t.C {
			s.pollPushAccounts()
		}
	}()
}

func (s *Server) pollPushAccounts() {
	for _, acct := range s.registry.ListPushAccounts() {
		if s.registry.CountPushSubscriptions(acct.Address) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		s.pollOnePushAccount(ctx, acct)
		cancel()
	}
}

func pushPayloadForMessage(sm jmap.MessageSummary) []byte {
	title := "新邮件 · 立言邮"
	if len(sm.From) > 0 {
		f := sm.From[0]
		who := strings.TrimSpace(f.Name)
		if who == "" {
			who = strings.TrimSpace(f.Email)
		}
		if who != "" {
			title = truncateRunes(who, 40) + " · 新邮件"
		}
	}
	body := strings.TrimSpace(sm.Subject)
	if body == "" {
		body = "（无主题）"
	}
	body = truncateRunes(body, 120)
	tag := strings.TrimSpace(sm.ThreadID)
	if tag == "" {
		tag = sm.ID
	}
	payload, _ := json.Marshal(map[string]any{
		"title": title, "body": body, "tag": tag, "url": "/#/mail",
		"message_id": sm.ID, "icon": "/icons/icon-192.png", "badge": "/icons/badge-72.png",
	})
	return payload
}

func (s *Server) pollOnePushAccount(ctx context.Context, acct store.PushAccount) {
	now := time.Now().UTC()
	addr := strings.ToLower(strings.TrimSpace(acct.Address))
	fail := func(msg string) {
		msg = truncateRunes(msg, 260)
		s.registry.MutatePushAccount(addr, func(pa *store.PushAccount) {
			pa.LastPollAt = now
			pa.LastResult = "轮询失败：" + msg
		})
	}
	if a, ok := s.registry.GetAccount(addr); ok && a.Disabled {
		s.registry.MutatePushAccount(addr, func(pa *store.PushAccount) {
			pa.LastPollAt = now
			pa.LastResult = "账号已禁用，暂停推送"
		})
		return
	}
	if strings.TrimSpace(acct.Secret) == "" {
		fail("缺少推送轮询凭据，请重新开启通知")
		return
	}
	pwd, err := s.decryptSecret(acct.Secret)
	if err != nil {
		fail("推送轮询凭据无法解密，请重新开启通知")
		return
	}
	svc, err := jmap.NewMailService(ctx, s.cfg.EngineURL, addr, pwd)
	if err != nil {
		fail(err.Error())
		return
	}
	boxes, err := svc.Mailboxes(ctx)
	if err != nil {
		fail(err.Error())
		return
	}
	inbox := resolveMailbox(boxes, "inbox")
	if inbox == nil {
		fail("收件箱不存在")
		return
	}
	ids, _, err := svc.QueryEmails(ctx, inbox.ID, "", 10, 0, false)
	if err != nil {
		fail(err.Error())
		return
	}
	summaries, err := svc.GetSummaries(ctx, ids)
	if err != nil {
		fail(err.Error())
		return
	}
	cursor := acct.LastSeenAt
	fresh := make([]jmap.MessageSummary, 0, len(summaries))
	for _, sm := range summaries {
		rt := parseJMAPTime(sm.ReceivedAt)
		if rt.IsZero() || !rt.After(cursor) {
			continue
		}
		// 过滤明显来自未来的异常时间戳，避免游标被推到未来而漏推后续邮件
		if rt.After(now.Add(10 * time.Minute)) {
			continue
		}
		fresh = append(fresh, sm)
	}
	sort.Slice(fresh, func(i, j int) bool {
		return parseJMAPTime(fresh[i].ReceivedAt).Before(parseJMAPTime(fresh[j].ReceivedAt))
	})
	if len(fresh) == 0 {
		s.registry.MutatePushAccount(addr, func(pa *store.PushAccount) {
			pa.LastPollAt = time.Now().UTC()
			pa.LastResult = "运行中 · 暂无新邮件"
		})
		return
	}
	okCount, failCount := 0, 0
	var lastPush time.Time
	for _, sm := range fresh {
		subs := s.registry.ListPushSubscriptionsByAddress(addr)
		if len(subs) == 0 {
			break
		}
		payload := pushPayloadForMessage(sm)
		anyOK := false
		for _, sub := range subs {
			code, perr := s.push.send(ctx, sub, payload)
			if perr != nil {
				failCount++
				log.Printf("[push] %s 设备 %s 推送失败（HTTP %d）：%v", addr, sub.ID, code, perr)
				if pushGone(code) {
					if left, _ := s.registry.DeletePushSubscription(sub.ID, addr); left == 0 {
						break
					}
				}
				continue
			}
			okCount++
			anyOK = true
		}
		if anyOK {
			lastPush = time.Now().UTC()
		}
		rt := parseJMAPTime(sm.ReceivedAt)
		s.registry.MutatePushAccount(addr, func(pa *store.PushAccount) {
			if rt.After(pa.LastSeenAt) {
				pa.LastSeenAt = rt
			}
		})
	}
	msg := fmt.Sprintf("新邮件 %d 封，已推送 %d 台设备", len(fresh), okCount)
	if failCount > 0 {
		msg += fmt.Sprintf("，失败 %d 次", failCount)
	}
	if okCount == 0 && failCount > 0 {
		msg = fmt.Sprintf("新邮件 %d 封，推送失败（%d 次）", len(fresh), failCount)
	}
	s.registry.MutatePushAccount(addr, func(pa *store.PushAccount) {
		pa.LastPollAt = time.Now().UTC()
		pa.LastResult = msg
		if !lastPush.IsZero() {
			pa.LastPushAt = lastPush
		}
	})
	log.Printf("[push] %s 本轮处理 %d 封新邮件（成功 %d 次，失败 %d 次）", addr, len(fresh), okCount, failCount)
}
