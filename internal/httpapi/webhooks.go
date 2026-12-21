// 第 7 期：跨系统联动（Webhook）。轮询指定邮箱收件箱的新邮件，按 HMAC-SHA256 签名推送给外部系统。
package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

type webhookReq struct {
	Name            string `json:"name"`
	Address         string `json:"address"`
	URL             string `json:"url"`
	MailboxPassword string `json:"mailbox_password"`
	SigningSecret   string `json:"signing_secret"`
	Enabled         *bool  `json:"enabled"`
}

type webhookUpdateReq struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	MailboxPassword string `json:"mailbox_password"`
	SigningSecret   string `json:"signing_secret"`
	Enabled         bool   `json:"enabled"`
}

func validateWebhookURL(raw string) (string, error) {
	if len(strings.TrimSpace(raw)) > 500 {
		return "", errors.New("Webhook 地址过长")
	}
	v, err := validateOutboundURL(raw, false)
	if err != nil {
		return "", errors.New("Webhook 地址不合法：" + err.Error())
	}
	return v, nil
}

// resolveEnginePasswordForWebhook 允许普通账号用户填写网页主密码创建/更新 Webhook：
// 若账号由网关托管密码且匹配，则转换为引擎当前凭据（含客户端专用密码）后再做连接校验。
func (s *Server) resolveEnginePasswordForWebhook(addr, input string) string {
	sec, ok := s.registry.GetAccountSecurity(addr)
	if !ok || sec.PasswordHash == "" || sec.EngineSecret == "" {
		return input
	}
	if !verifyPasswordHash(sec.PasswordHash, input) {
		return input
	}
	if dec, err := s.decryptSecret(sec.EngineSecret); err == nil && dec != "" {
		return dec
	}
	return input
}

// resolveWebhookMailbox 返回用于轮询的邮箱地址与密码；共享邮箱复用共享凭据，普通账号用 Webhook.MailboxSecret。
func (s *Server) webhookMailboxPassword(w store.Webhook) (string, string, error) {
	addr := strings.ToLower(strings.TrimSpace(w.Address))
	if smb, ok := s.registry.GetSharedMailbox(addr); ok {
		if strings.TrimSpace(smb.Secret) == "" {
			return "", "", errors.New("共享邮箱凭据缺失")
		}
		pwd, err := s.decryptSecret(smb.Secret)
		if err != nil {
			return "", "", errors.New("共享邮箱凭据无法解密")
		}
		return addr, pwd, nil
	}
	if _, ok := s.registry.GetAccount(addr); !ok {
		return "", "", errors.New("被监听的邮箱账号不存在")
	}
	if strings.TrimSpace(w.MailboxSecret) == "" {
		return "", "", errors.New("缺少被监听邮箱的密码，请编辑 Webhook 补充")
	}
	pwd, err := s.decryptSecret(w.MailboxSecret)
	if err != nil {
		return "", "", errors.New("被监听邮箱密码无法解密，请重新填写")
	}
	return addr, pwd, nil
}

func webhookView(w store.Webhook, s *Server, includeSecret bool) map[string]any {
	_, isShared := s.registry.GetSharedMailbox(w.Address)
	out := map[string]any{
		"id": w.ID, "name": w.Name, "address": w.Address, "url": w.URL,
		"has_signing_secret": w.SigningSecret != "", "has_mailbox_password": w.MailboxSecret != "",
		"mailbox_kind": map[bool]string{true: "shared", false: "account"}[isShared],
		"enabled":      w.Enabled, "last_seen_at": w.LastSeenAt, "last_poll_at": w.LastPollAt,
		"last_result": w.LastResult, "deliveries": w.Deliveries,
		"created_at": w.CreatedAt, "updated_at": w.UpdatedAt,
	}
	if includeSecret {
		out["signing_secret"] = w.SigningSecret
	}
	return out
}

func (s *Server) handleWebhookList(w http.ResponseWriter, r *http.Request, actor string) {
	list := s.registry.ListWebhooks()
	out := make([]map[string]any, 0, len(list))
	for _, wh := range list {
		if !s.webhookInScope(actor, wh) {
			continue
		}
		out = append(out, webhookView(wh, s, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": out})
}

func (s *Server) handleWebhookCreate(w http.ResponseWriter, r *http.Request, actor string) {
	var in webhookReq
	if !decodeJSON(w, r, &in) {
		return
	}
	addr, err := validate.Address(in.Address)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "被监听的邮箱地址不合法")
		return
	}
	_, isShared := s.registry.GetSharedMailbox(addr)
	_, isAcct := s.registry.GetAccount(addr)
	if !isShared && !isAcct {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "被监听的邮箱必须是已存在的账号或共享邮箱")
		return
	}
	if !s.canManageAddress(actor, addr) {
		s.denyTenant(w)
		return
	}
	tid := s.registry.TenantOfAddress(addr)
	rawURL, err := validateWebhookURL(in.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = addr
	}
	if len([]rune(name)) > 80 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "名称不能超过 80 个字符")
		return
	}
	secret := strings.TrimSpace(in.SigningSecret)
	if secret == "" {
		secret = "whsec_" + randomHex(24)
	}
	if len(secret) > 200 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "签名密钥过长")
		return
	}
	wh := store.Webhook{
		ID: randomHex(8), TenantID: tid, Name: name, Address: addr, URL: rawURL, SigningSecret: secret,
		Enabled: true, LastSeenAt: time.Now().UTC(),
	}
	if in.Enabled != nil {
		wh.Enabled = *in.Enabled
	}
	if !isShared {
		pwd := in.MailboxPassword
		if strings.TrimSpace(pwd) == "" {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "普通账号 Webhook 需要填写邮箱密码（用于轮询收件箱，加密保存，不会回显）")
			return
		}
		pwd = s.resolveEnginePasswordForWebhook(addr, pwd)
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		_, terr := jmap.NewMailService(ctx, s.cfg.EngineURL, addr, pwd)
		cancel()
		if terr != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_CREDENTIALS", "邮箱地址或密码校验失败，无法建立轮询连接")
			return
		}
		enc, err := s.encryptSecret(pwd)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存邮箱密码失败")
			return
		}
		wh.MailboxSecret = enc
	} else {
		// 共享邮箱：确认现有密文可用
		if _, _, err := s.webhookMailboxPassword(store.Webhook{Address: addr}); err != nil {
			log.Printf("[webhook] 共享邮箱凭据不可用: %v", err)
			writeErr(w, http.StatusBadRequest, "SHARED_SECRET_INVALID", "共享邮箱凭据不可用，请先重新保存共享邮箱密码")
			return
		}
	}
	wh = s.registry.PutWebhook(wh)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "webhook.create", Target: wh.Address, Result: "ok", Detail: wh.Name + " → " + wh.URL})
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "webhook": webhookView(wh, s, true)})
}

func (s *Server) handleWebhookUpdate(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	old, ok := s.registry.GetWebhook(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "Webhook 不存在")
		return
	}
	if !s.webhookInScope(actor, old) {
		s.denyTenant(w)
		return
	}
	var in webhookUpdateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	rawURL, err := validateWebhookURL(in.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = old.Address
	}
	if len([]rune(name)) > 80 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "名称不能超过 80 个字符")
		return
	}
	old.Name, old.URL = name, rawURL
	if sec := strings.TrimSpace(in.SigningSecret); sec != "" {
		if len(sec) > 200 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "签名密钥过长")
			return
		}
		old.SigningSecret = sec
	}
	_, isShared := s.registry.GetSharedMailbox(old.Address)
	if !isShared && strings.TrimSpace(in.MailboxPassword) != "" {
		pwd := s.resolveEnginePasswordForWebhook(old.Address, in.MailboxPassword)
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		_, terr := jmap.NewMailService(ctx, s.cfg.EngineURL, old.Address, pwd)
		cancel()
		if terr != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_CREDENTIALS", "邮箱密码校验失败，无法建立轮询连接")
			return
		}
		enc, err := s.encryptSecret(pwd)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "ENCRYPT_FAILED", "保存邮箱密码失败")
			return
		}
		old.MailboxSecret = enc
	}
	wasEnabled := old.Enabled
	old.Enabled = in.Enabled
	if !wasEnabled && old.Enabled {
		old.LastSeenAt = time.Now().UTC()
	}
	old = s.registry.PutWebhook(old)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "webhook.update", Target: old.Address, Result: "ok", Detail: old.Name + " → " + old.URL})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "webhook": webhookView(old, s, true)})
}

func (s *Server) handleWebhookDelete(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	old, ok := s.registry.GetWebhook(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "Webhook 不存在")
		return
	}
	if !s.webhookInScope(actor, old) {
		s.denyTenant(w)
		return
	}
	s.registry.DeleteWebhook(id)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "webhook.delete", Target: old.Address, Result: "ok", Detail: old.Name})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func webhookSignature(secret, ts string, body []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(ts))
	h.Write([]byte("."))
	h.Write(body)
	return "sha256=" + hex.EncodeToString(h.Sum(nil))
}

// deliverWebhook 执行一次带签名的 JSON POST；网络错误/5xx/429 自动重试一次。
func (s *Server) deliverWebhook(ctx context.Context, wh store.Webhook, event, messageID, subject string, payload map[string]any) store.WebhookDelivery {
	deliveryID := randomHex(8)
	payload["event"] = event
	payload["delivery_id"] = deliveryID
	payload["webhook_id"] = wh.ID
	payload["mailbox"] = wh.Address
	payload["created_at"] = time.Now().UTC().Format(time.RFC3339)
	body, _ := json.Marshal(payload)
	ts := fmt.Sprintf("%d", time.Now().Unix())
	sig := webhookSignature(wh.SigningSecret, ts, body)
	out := store.WebhookDelivery{
		ID: deliveryID, Event: event, MessageID: messageID, Subject: subject, At: time.Now().UTC(),
	}
	client := newSafeHTTPClient(12 * time.Second)
	if s.cfg.DevMode {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	var lastErr error
	var lastCode int
	for attempt := 1; attempt <= 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(body))
		if err != nil {
			out.Status, out.Error = "failed", err.Error()
			return out
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Immutera-Webhook/1.0")
		req.Header.Set("X-Immutera-Event", event)
		req.Header.Set("X-Immutera-Delivery", deliveryID)
		req.Header.Set("X-Immutera-Timestamp", ts)
		req.Header.Set("X-Immutera-Signature", sig)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			lastCode = 0
		} else {
			rb, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			resp.Body.Close()
			lastCode = resp.StatusCode
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				out.Status, out.Code, out.Error = "ok", resp.StatusCode, ""
				return out
			}
			lastErr = fmt.Errorf("HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(rb)))
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				break // 4xx 参数类错误重试无意义
			}
		}
		if attempt == 1 {
			select {
			case <-ctx.Done():
			case <-time.After(600 * time.Millisecond):
			}
		}
	}
	out.Status, out.Code = "failed", lastCode
	if lastErr != nil {
		msg := lastErr.Error()
		if len([]rune(msg)) > 400 {
			msg = string([]rune(msg)[:400]) + "…"
		}
		out.Error = msg
	}
	return out
}

func (s *Server) handleWebhookTest(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	wh, ok := s.registry.GetWebhook(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "Webhook 不存在")
		return
	}
	if !s.webhookInScope(actor, wh) {
		s.denyTenant(w)
		return
	}
	payload := map[string]any{
		"test": true,
		"message": map[string]any{
			"id": "test-" + randomHex(6), "subject": "Immutera Webhook 测试通知",
			"preview": "这是一条测试推送，用于验证外部系统接收地址与签名校验是否正常。",
			"from":    []map[string]any{{"name": "Immutera Mail", "email": "noreply@mail.ysdv.cn"}},
		},
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	d := s.deliverWebhook(ctx, wh, "webhook.test", "", "Immutera Webhook 测试通知", payload)
	s.registry.MutateWebhook(id, func(w *store.Webhook) {
		w.Deliveries = append(w.Deliveries, d)
		if len(w.Deliveries) > 30 {
			w.Deliveries = w.Deliveries[len(w.Deliveries)-30:]
		}
		w.LastResult = fmt.Sprintf("测试推送：%s（HTTP %d）", map[bool]string{true: "成功", false: "失败"}[d.Status == "ok"], d.Code)
	})
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "webhook.test", Target: wh.Address, Result: d.Status, Detail: wh.URL + " " + d.Error})
	writeJSON(w, http.StatusOK, map[string]any{"ok": d.Status == "ok", "delivery": d})
}

// ---------- 后台轮询器 ----------

func (s *Server) startWebhookPoller() {
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for range t.C {
			s.pollWebhooks()
		}
	}()
}

func (s *Server) pollWebhooks() {
	for _, wh := range s.registry.ListWebhooks() {
		if !wh.Enabled {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		s.pollOneWebhook(ctx, wh)
		cancel()
	}
}

func parseJMAPTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999Z0700"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (s *Server) pollOneWebhook(ctx context.Context, wh store.Webhook) {
	now := time.Now().UTC()
	fail := func(msg string) {
		if len([]rune(msg)) > 300 {
			msg = string([]rune(msg)[:300]) + "…"
		}
		s.registry.MutateWebhook(wh.ID, func(w *store.Webhook) {
			w.LastPollAt = now
			w.LastResult = "轮询失败：" + msg
		})
	}
	addr, pwd, err := s.webhookMailboxPassword(wh)
	if err != nil {
		fail(err.Error())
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
	ids, _, err := svc.QueryEmails(ctx, inbox.ID, "", 30, 0, false)
	if err != nil {
		fail(err.Error())
		return
	}
	summaries, err := svc.GetSummaries(ctx, ids)
	if err != nil {
		fail(err.Error())
		return
	}
	cursor := wh.LastSeenAt
	var fresh []jmap.MessageSummary
	for _, sm := range summaries {
		rt := parseJMAPTime(sm.ReceivedAt)
		if rt.IsZero() || !rt.After(cursor) {
			continue
		}
		fresh = append(fresh, sm)
	}
	sort.Slice(fresh, func(i, j int) bool {
		return parseJMAPTime(fresh[i].ReceivedAt).Before(parseJMAPTime(fresh[j].ReceivedAt))
	})
	if len(fresh) == 0 {
		s.registry.MutateWebhook(wh.ID, func(w *store.Webhook) {
			w.LastPollAt = time.Now().UTC()
			w.LastResult = "运行中 · 暂无新邮件"
		})
		return
	}
	okCount, failCount := 0, 0
	for _, sm := range fresh {
		detail, derr := svc.GetDetail(ctx, sm.ID)
		msg := map[string]any{
			"id": sm.ID, "thread_id": sm.ThreadID, "subject": sm.Subject, "from": sm.From, "to": sm.To,
			"received_at": sm.ReceivedAt, "preview": sm.Preview, "has_attachment": sm.HasAttachment, "size": sm.Size,
		}
		if derr == nil && detail != nil {
			msg["cc"] = detail.Cc
			bodyText := detail.TextBody
			if len([]rune(bodyText)) > 20000 {
				bodyText = string([]rune(bodyText)[:20000]) + "…"
			}
			msg["text_body"] = bodyText
			atts := make([]map[string]any, 0, len(detail.Attachments))
			for _, a := range detail.Attachments {
				atts = append(atts, map[string]any{"name": a.Name, "type": a.Type, "size": a.Size})
			}
			msg["attachments"] = atts
		}
		d := s.deliverWebhook(ctx, wh, "message.received", sm.ID, sm.Subject, map[string]any{"message": msg})
		if d.Status == "ok" {
			okCount++
		} else {
			failCount++
		}
		rt := parseJMAPTime(sm.ReceivedAt)
		s.registry.MutateWebhook(wh.ID, func(w *store.Webhook) {
			if rt.After(w.LastSeenAt) {
				w.LastSeenAt = rt
			}
			w.LastPollAt = time.Now().UTC()
			w.LastResult = fmt.Sprintf("新邮件 %d 封，成功 %d，失败 %d", okCount+failCount, okCount, failCount)
			w.Deliveries = append(w.Deliveries, d)
			if len(w.Deliveries) > 30 {
				w.Deliveries = w.Deliveries[len(w.Deliveries)-30:]
			}
		})
	}
	log.Printf("[webhook] %s 本轮处理 %d 封新邮件（成功 %d，失败 %d）", wh.Address, len(fresh), okCount, failCount)
}

func (s *Server) webhookInScope(actor string, wh store.Webhook) bool {
	sc := s.adminScope(actor)
	if sc.Super {
		return true
	}
	tid := s.registry.TenantOfAddress(wh.Address)
	if wh.TenantID != "" {
		tid = wh.TenantID
	}
	return sc.TenantID != "" && tid == sc.TenantID
}
