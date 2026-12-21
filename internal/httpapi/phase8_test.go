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
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func TestVAPIDAuthorizationVerify(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := vapidKeyFromPrivate(priv, "mailto:admin@ysdv.cn", "", false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	auth, err := k.authorization("https://fcm.googleapis.com/fcm/send/abc123", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(auth, "vapid t=") || !strings.Contains(auth, ", k="+k.publicB64) {
		t.Fatalf("unexpected authorization header: %s", auth)
	}
	jwt := strings.TrimPrefix(auth, "vapid t=")
	jwt = jwt[:strings.Index(jwt, ", k=")]
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts=%d", len(parts))
	}
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var hdr map[string]string
	var claims vapidClaims
	if json.Unmarshal(hb, &hdr) != nil || hdr["alg"] != "ES256" || hdr["typ"] != "JWT" {
		t.Fatalf("bad header %s", hb)
	}
	if json.Unmarshal(cb, &claims) != nil || claims.Aud != "https://fcm.googleapis.com" || claims.Sub != "mailto:admin@ysdv.cn" || claims.Exp != now.Add(12*time.Hour).Unix() {
		t.Fatalf("bad claims %+v", claims)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if len(sig) != 64 {
		t.Fatalf("sig len=%d", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(&k.priv.PublicKey, digest[:], r, s) {
		t.Fatal("ES256 signature verify failed")
	}
}

// decryptWebPushRecord 是测试侧按 RFC 8291 反向解密单条 aes128gcm 记录，用来验证加密结果可被浏览器解出。
func decryptWebPushRecord(t *testing.T, uaPriv *ecdh.PrivateKey, authSecret, body []byte) []byte {
	t.Helper()
	if len(body) < 16+4+1+65+16 {
		t.Fatalf("body too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != pushRecordSize {
		t.Fatalf("rs=%d", rs)
	}
	idLen := int(body[20])
	if idLen != 65 || body[21] != 0x04 {
		t.Fatalf("idLen=%d", idLen)
	}
	asPubRaw := body[21 : 21+idLen]
	ct := body[21+idLen:]
	asPub, err := ecdh.P256().NewPublicKey(asPubRaw)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := uaPriv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	uaPub := uaPriv.PublicKey().Bytes()
	prkKey := hkdfExtract(authSecret, shared)
	info := append([]byte("WebPush: info\x00"), append(append([]byte{}, uaPub...), asPubRaw...)...)
	ikm := hkdfExpand(prkKey, info, 32)
	prk := hkdfExtract(salt, ikm)
	cek := hkdfExpand(prk, []byte("Content-Encoding: aes128gcm\x00"), 16)
	nonce := hkdfExpand(prk, []byte("Content-Encoding: nonce\x00"), 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("gcm open: %v", err)
	}
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing final delimiter: %x", plain)
	}
	return plain[:len(plain)-1]
}

func TestWebPushEncryptAndSend(t *testing.T) {
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	uaPub := uaPriv.PublicKey().Bytes()
	payload := []byte(`{"title":"测试发件人 · 新邮件","body":"季度对账单","tag":"t1"}`)
	gotBody := []byte(nil)
	gotAuth := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") == "" {
			t.Errorf("missing push headers: %v", r.Header)
		}
		gotBody, _ = io.ReadAll(r.Body)
		if r.URL.Path == "/gone" {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfg := config.Config{
		VAPIDSubject: "mailto:test@ysdv.cn",
		VAPIDKeyFile: filepath.Join(tmp, "vapid.json"),
		EngineURL:    "http://127.0.0.1:8080",
		DevMode:      true,
	}
	ps := newPushService(cfg)
	if ps.keys == nil {
		t.Fatal("vapid key generation failed")
	}
	if _, err := os.Stat(cfg.VAPIDKeyFile); err != nil {
		t.Fatalf("vapid key file not persisted: %v", err)
	}
	sub := store.PushSubscription{Endpoint: srv.URL + "/push", P256dh: b64u(uaPub), Auth: b64u(auth)}
	code, err := ps.send(context.Background(), sub, payload)
	if err != nil || code != http.StatusCreated {
		t.Fatalf("send code=%d err=%v", code, err)
	}
	if !strings.HasPrefix(gotAuth, "vapid t=") || !strings.Contains(gotAuth, ", k="+ps.keys.publicB64) {
		t.Fatalf("bad Authorization: %s", gotAuth)
	}
	plain := decryptWebPushRecord(t, uaPriv, auth, gotBody)
	if string(plain) != string(payload) {
		t.Fatalf("decrypted mismatch: %q", plain)
	}
	// 410 Gone 必须返回可识别的状态码，供轮询器清理失效订阅
	gone := sub
	gone.Endpoint = srv.URL + "/gone"
	code, err = ps.send(context.Background(), gone, payload)
	if err == nil || code != http.StatusGone || !pushGone(code) {
		t.Fatalf("gone code=%d err=%v", code, err)
	}
	// 同一密钥文件重启后应恢复同一公钥
	ps2 := newPushService(cfg)
	if ps2.keys == nil || ps2.keys.publicB64 != ps.keys.publicB64 {
		t.Fatal("vapid key not reused after reload")
	}
	// 损坏的订阅密钥必须在发送前被拒绝
	if _, err := ps.send(context.Background(), store.PushSubscription{Endpoint: srv.URL + "/push", P256dh: "bad", Auth: "bad"}, payload); err == nil {
		t.Fatal("expected invalid key error")
	}
}

func TestValidatePushEndpointAndKeys(t *testing.T) {
	if _, err := validatePushEndpoint("https://fcm.googleapis.com/fcm/send/x", false); err != nil {
		t.Fatalf("valid https rejected: %v", err)
	}
	for _, bad := range []string{"", "http://fcm.googleapis.com/x", "ftp://x/y", "https:///nohost", "javascript:alert(1)"} {
		if _, err := validatePushEndpoint(bad, false); err == nil {
			t.Errorf("expected rejection for %q", bad)
		}
	}
	if _, err := validatePushEndpoint("http://127.0.0.1:19091/push", true); err != nil {
		t.Fatalf("loopback dev endpoint rejected: %v", err)
	}
	if _, err := validatePushEndpoint("http://127.0.0.1:19091/push", false); err == nil {
		t.Fatal("insecure loopback should be rejected in production mode")
	}
	if _, err := validatePushEndpoint("http://192.168.1.10/push", true); err == nil {
		t.Fatal("non-loopback http should always be rejected")
	}
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	if err := validatePushKeys(b64u(priv.PublicKey().Bytes()), b64u(auth)); err != nil {
		t.Fatalf("valid keys rejected: %v", err)
	}
	if err := validatePushKeys("AAAA", b64u(auth)); err == nil {
		t.Fatal("bad p256dh accepted")
	}
	if err := validatePushKeys(b64u(priv.PublicKey().Bytes()), "AAAA"); err == nil {
		t.Fatal("bad auth accepted")
	}
}

func TestPushSubscriptionStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := store.New(100, path)
	addr := "alice@ysdv.cn"
	sub1 := store.PushSubscription{ID: "sub1", Address: addr, Endpoint: "https://push.example/1", P256dh: "p", Auth: "a", DeviceName: "iPhone"}
	if _, count, err := r.UpsertPushSubscription(sub1, 1); err != nil || count != 1 {
		t.Fatalf("upsert1 count=%d err=%v", count, err)
	}
	if _, _, err := r.UpsertPushSubscription(store.PushSubscription{ID: "sub2", Address: addr, Endpoint: "https://push.example/2"}, 1); !errors.Is(err, store.ErrPushLimit) {
		t.Fatalf("expected ErrPushLimit, got %v", err)
	}
	// 其他账号不共享设备上限，同一端点也不允许改挂其他账号
	if _, _, err := r.UpsertPushSubscription(store.PushSubscription{ID: "sub1", Address: "bob@ysdv.cn", Endpoint: "https://push.example/1"}, 1); !errors.Is(err, store.ErrExists) {
		t.Fatalf("expected ErrExists for cross-account endpoint, got %v", err)
	}
	pa := r.PutPushAccount(addr, "enc-secret", true)
	if pa.LastSeenAt.IsZero() || pa.Secret != "enc-secret" {
		t.Fatalf("bad push account: %+v", pa)
	}
	// 模拟重启：订阅与账号都应从磁盘恢复
	r2 := store.New(100, path)
	if got := r2.ListPushSubscriptionsByAddress(addr); len(got) != 1 || got[0].DeviceName != "iPhone" {
		t.Fatalf("reload subscriptions=%+v", got)
	}
	if got, ok := r2.GetPushAccount(addr); !ok || got.Secret != "enc-secret" || got.LastSeenAt.IsZero() {
		t.Fatalf("reload account=%+v ok=%v", got, ok)
	}
	// 删除最后一台设备后，凭据与游标一并清理
	if left, ok := r2.DeletePushSubscription("sub1", addr); !ok || left != 0 {
		t.Fatalf("delete left=%d ok=%v", left, ok)
	}
	if _, ok := r2.GetPushAccount(addr); ok {
		t.Fatal("push account should be removed when last device unsubscribes")
	}
	if left, ok := r2.DeletePushSubscription("sub1", addr); ok || left != 0 {
		t.Fatal("second delete should be idempotent false")
	}
	// 删除账号时清理该账号全部推送状态
	_, _, _ = r2.UpsertPushSubscription(sub1, 5)
	r2.PutPushAccount(addr, "x", true)
	r2.DeletePushForAddress(addr)
	if len(r2.ListPushSubscriptionsByAddress(addr)) != 0 {
		t.Fatal("subscriptions not purged")
	}
	if _, ok := r2.GetPushAccount(addr); ok {
		t.Fatal("account not purged")
	}
}

func TestPushPayloadForMessage(t *testing.T) {
	sm := jmap.MessageSummary{
		ID: "m1", ThreadID: "t1", Subject: "季度对账单", Preview: "机密正文预览不应进入通知",
		From: []jmap.Address{{Name: "财务部", Email: "finance@ysdv.cn"}},
	}
	raw := pushPayloadForMessage(sm)
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p["title"] != "财务部 · 新邮件" || p["body"] != "季度对账单" || p["tag"] != "t1" || p["url"] != "/#/mail" {
		t.Fatalf("unexpected payload: %v", p)
	}
	if strings.Contains(string(raw), "机密正文预览") {
		t.Fatal("preview must not leak into push payload")
	}
	sm2 := jmap.MessageSummary{ID: "m2", Subject: ""}
	raw2 := pushPayloadForMessage(sm2)
	var p2 map[string]any
	_ = json.Unmarshal(raw2, &p2)
	if p2["title"] != "新邮件 · 立言邮" || p2["body"] != "（无主题）" || p2["tag"] != "m2" {
		t.Fatalf("fallback payload wrong: %v", p2)
	}
}

// 防止测试文件缺少 bytes/hmac/hex 等辅助引用时被误删：顺带验证摘要函数可用。
func TestPushSubscriptionIDStable(t *testing.T) {
	a := pushSubscriptionID("https://push.example/abc")
	b := pushSubscriptionID("https://push.example/abc")
	if a != b || len(a) != 32 {
		t.Fatalf("unstable id: %s %s", a, b)
	}
	if bytes.Equal([]byte(a), []byte(pushSubscriptionID("https://push.example/abd"))) {
		t.Fatal("different endpoints collided")
	}
	mac := hmac.New(sha256.New, []byte("k"))
	mac.Write([]byte("x"))
	if len(hex.EncodeToString(mac.Sum(nil))) != 64 {
		t.Fatal("hmac helper unexpected")
	}
}
