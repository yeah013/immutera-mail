// Webmail 接口：三栏视图与写信所需的读、改、发。
//
// 网关以当前登录用户自己的凭据调用引擎（凭据来自 vault，仅驻留内存），
// 不把口令下发给浏览器，也不在网关侧复制引擎的邮件存储。

package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

// openMailbox 取出当前会话的邮箱口令并构造用户侧 JMAP 客户端。
// 口令缺失说明会话来自重启前或已过期，要求重新登录。
func (s *Server) openMailbox(w http.ResponseWriter, r *http.Request, actor string) (*jmap.MailService, bool) {
	pwd, ok := s.creds.Get(actor)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "SESSION_STALE", "会话凭据已失效，请重新登录")
		return nil, false
	}
	svc, err := jmap.NewMailService(r.Context(), s.cfg.EngineURL, actor, pwd)
	if err != nil {
		apiError(w, err)
		return nil, false
	}
	return svc, true
}

// resolveMailbox 把角色（inbox/sent/...）或 id 解析为邮箱对象。
// "all" 返回 nil，表示不限定邮箱。
func resolveMailbox(boxes []jmap.Mailbox, ref string) *jmap.Mailbox {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.EqualFold(ref, "all") {
		return nil
	}
	for i := range boxes {
		if boxes[i].Role != "" && strings.EqualFold(boxes[i].Role, ref) {
			return &boxes[i]
		}
	}
	for i := range boxes {
		if boxes[i].ID == ref {
			return &boxes[i]
		}
	}
	for i := range boxes {
		if strings.EqualFold(boxes[i].Name, ref) {
			return &boxes[i]
		}
	}
	return nil
}

// handleMailMailboxes 返回当前用户的邮箱文件夹列表。
func (s *Server) handleMailMailboxes(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	boxes, err := svc.Mailboxes(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": boxes, "account": actor})
}

// handleMailList 返回指定邮箱的邮件摘要列表，支持关键词过滤与分页。
func (s *Server) handleMailList(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	q := r.URL.Query()
	ref := strings.TrimSpace(q.Get("mailbox"))
	if ref == "" {
		ref = "inbox"
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	pos, _ := strconv.Atoi(q.Get("position"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	boxes, err := svc.Mailboxes(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	box := resolveMailbox(boxes, ref)
	if box == nil && !strings.EqualFold(ref, "all") {
		writeErr(w, http.StatusNotFound, "MAILBOX_NOT_FOUND", "邮箱文件夹不存在")
		return
	}
	mailboxID := ""
	if box != nil {
		mailboxID = box.ID
	}

	ids, total, err := svc.QueryEmails(r.Context(), mailboxID, q.Get("q"), limit, pos)
	if err != nil {
		apiError(w, err)
		return
	}
	items, err := svc.GetSummaries(r.Context(), ids)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"total":      total,
		"position":   pos,
		"limit":      limit,
		"mailbox":    ref,
		"mailbox_id": mailboxID,
	})
}

// handleMailDetail 返回单封邮件的正文与附件清单。
func (s *Server) handleMailDetail(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少邮件标识")
		return
	}
	d, err := svc.GetDetail(r.Context(), id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

type mailPatchReq struct {
	Seen    *bool  `json:"seen"`
	Flagged *bool  `json:"flagged"`
	MoveTo  string `json:"move_to"`
}

// handleMailPatch 修改单封邮件的已读、星标或所在邮箱。
func (s *Server) handleMailPatch(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in mailPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	patch := map[string]any{}
	if in.Seen != nil {
		if *in.Seen {
			patch["keywords/$seen"] = true
		} else {
			patch["keywords/$seen"] = nil
		}
	}
	if in.Flagged != nil {
		if *in.Flagged {
			patch["keywords/$flagged"] = true
		} else {
			patch["keywords/$flagged"] = nil
		}
	}
	if mv := strings.TrimSpace(in.MoveTo); mv != "" {
		boxes, err := svc.Mailboxes(r.Context())
		if err != nil {
			apiError(w, err)
			return
		}
		box := resolveMailbox(boxes, mv)
		if box == nil {
			writeErr(w, http.StatusNotFound, "MAILBOX_NOT_FOUND", "目标邮箱不存在")
			return
		}
		patch["mailboxIds"] = map[string]any{box.ID: true}
	}
	if len(patch) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": false})
		return
	}
	if err := svc.UpdateEmail(r.Context(), id, patch); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": true, "id": id})
}

// handleMailDelete 把邮件移入回收站；没有回收站时彻底删除。
func (s *Server) handleMailDelete(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少邮件标识")
		return
	}
	boxes, err := svc.Mailboxes(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	if trash := resolveMailbox(boxes, "trash"); trash != nil {
		if err := svc.UpdateEmail(r.Context(), id, map[string]any{
			"mailboxIds":      map[string]any{trash.ID: true},
			"keywords/$seen":  true,
			"keywords/$draft": nil,
		}); err != nil {
			apiError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "action": "moved_to_trash"})
		return
	}
	if err := svc.DestroyEmail(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "action": "destroyed"})
}

// handleMailAttachment 代理下载邮件附件。
// 浏览器凭会话 Cookie 访问，网关以当前用户凭据向引擎取回内容后转发；
// 响应头由网关重写（固定附件下载与防嗅探头），不原样透传引擎头部。
func (s *Server) handleMailAttachment(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	blobID := strings.TrimSpace(r.PathValue("blobId"))
	if blobID == "" || strings.ContainsAny(blobID, "/\r\n") {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少附件标识")
		return
	}
	q := r.URL.Query()
	name := attachmentName(q.Get("name"))
	typ := strings.TrimSpace(q.Get("type"))
	resp, err := svc.DownloadBlob(r.Context(), blobID, name, typ)
	if err != nil {
		apiError(w, err)
		return
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		writeErr(w, http.StatusUnauthorized, "MAIL_AUTH_FAILED", "邮箱凭据已失效，请重新登录")
		return
	case resp.StatusCode == http.StatusNotFound:
		writeErr(w, http.StatusNotFound, "ATTACHMENT_NOT_FOUND", "附件不存在或已被清理")
		return
	case resp.StatusCode != http.StatusOK:
		writeErr(w, http.StatusBadGateway, "ENGINE_REJECTED", "邮件引擎未能返回附件")
		return
	}
	if ct := safeContentType(typ); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 25<<20))
}

// attachmentName 把引擎给出的附件名收敛成安全的下载文件名：只取最后一段，去掉控制字符。
func attachmentName(raw string) string {
	name := strings.TrimSpace(raw)
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == ';' {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "attachment.bin"
	}
	if len(name) > 120 {
		name = name[:120]
	}
	return name
}

// safeContentType 只接受常见的文档与图片类型，其余一律按二进制流下发，避免浏览器把附件当页面执行。
func safeContentType(t string) string {
	base, _, err := mime.ParseMediaType(t)
	if err != nil {
		return ""
	}
	switch base {
	case "application/pdf", "application/zip", "application/json",
		"text/plain", "text/csv",
		"image/png", "image/jpeg", "image/gif", "image/webp":
		return base
	}
	if strings.HasPrefix(base, "application/vnd.") || strings.HasPrefix(base, "application/msword") {
		return base
	}
	return ""
}

type mailBatchReq struct {
	IDs    []string `json:"ids"`
	Action string   `json:"action"`
}

// handleMailBatch 对多封邮件执行同一动作：一次请求、一次引擎调用，避免逐封往返。
// 支持 mark_read / mark_unread / flag / unflag / trash。
func (s *Server) handleMailBatch(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	var in mailBatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	ids := make([]string, 0, len(in.IDs))
	seen := make(map[string]bool, len(in.IDs))
	for _, raw := range in.IDs {
		id := strings.TrimSpace(raw)
		if id == "" || len(id) > 128 || strings.ContainsAny(id, " \t\r\n") {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "邮件标识不合法")
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "请至少选择一封邮件")
		return
	}
	if len(ids) > 200 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "单次最多处理两百封邮件")
		return
	}
	patch := map[string]any{}
	destroy := false
	switch in.Action {
	case "mark_read":
		patch["keywords/$seen"] = true
	case "mark_unread":
		patch["keywords/$seen"] = nil
	case "flag":
		patch["keywords/$flagged"] = true
	case "unflag":
		patch["keywords/$flagged"] = nil
	case "trash":
		boxes, err := svc.Mailboxes(r.Context())
		if err != nil {
			apiError(w, err)
			return
		}
		if trash := resolveMailbox(boxes, "trash"); trash != nil {
			patch["mailboxIds"] = map[string]any{trash.ID: true}
			patch["keywords/$seen"] = true
		} else {
			destroy = true
		}
	default:
		writeErr(w, http.StatusBadRequest, "UNSUPPORTED_ACTION", "不支持的批量动作")
		return
	}
	var err error
	if destroy {
		err = svc.DestroyEmails(r.Context(), ids)
	} else {
		err = svc.BatchUpdate(r.Context(), ids, patch)
	}
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(ids), "action": in.Action})
}

type mailSendReq struct {
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

// splitAddrs 允许调用方把多个收件人写在同一个字符串里（逗号、分号或换行分隔）。
func splitAddrs(list []string) []string {
	var out []string
	for _, raw := range list {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n' || r == '，' || r == '；'
		}) {
			if v := strings.TrimSpace(part); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

// handleMailSend 以当前用户身份发信。
func (s *Server) handleMailSend(w http.ResponseWriter, r *http.Request, actor string) {
	svc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	var in mailSendReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}

	out := jmap.Outgoing{Subject: strings.TrimSpace(in.Subject), Text: in.Text}
	for _, field := range []struct {
		name string
		src  []string
		dst  *[]string
	}{{"to", in.To, &out.To}, {"cc", in.Cc, &out.Cc}, {"bcc", in.Bcc, &out.Bcc}} {
		for _, a := range splitAddrs(field.src) {
			norm, err := validate.Address(a)
			if err != nil {
				var fe *validate.FieldError
				if errors.As(err, &fe) {
					fe.Field = field.name
				}
				apiError(w, err)
				return
			}
			*field.dst = append(*field.dst, norm)
		}
	}
	if len(out.To) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "至少填写一位收件人", "code": "INVALID_FIELD", "field": "to",
		})
		return
	}
	if len([]rune(out.Subject)) > 400 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "主题不能超过 400 个字符", "code": "INVALID_FIELD", "field": "subject",
		})
		return
	}
	if strings.TrimSpace(out.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "正文不能为空", "code": "INVALID_FIELD", "field": "text",
		})
		return
	}

	draftID, err := svc.Send(r.Context(), out)
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "mail.send", Target: strings.Join(out.To, ","),
		Result: "ok", Detail: out.Subject,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": draftID})
}
