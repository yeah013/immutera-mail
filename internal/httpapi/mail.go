// Webmail 接口：三栏视图与写信所需的读、改、发。
//
// 网关以当前登录用户自己的凭据调用引擎（凭据来自 vault，仅驻留内存），
// 不把口令下发给浏览器，也不在网关侧复制引擎的邮件存储。

package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

// mailAccess 是一次邮件请求的访问上下文：可能是自己的邮箱，也可能是被委派的共享邮箱。
type mailAccess struct {
	svc     *jmap.MailService
	shared  bool
	role    string // owner / readonly / reply / send
	mailbox string // 实际访问的邮箱地址
}

func (a *mailAccess) canWrite() bool {
	return !a.shared || a.role == "send"
}

func (a *mailAccess) canCompose() bool {
	return !a.shared || a.role == "reply" || a.role == "send"
}

func (a *mailAccess) requireWrite(w http.ResponseWriter) bool {
	if a.canWrite() {
		return true
	}
	writeErr(w, http.StatusForbidden, "SHARED_READONLY", "当前共享邮箱为只读/可回复权限，不能修改邮件或删除邮件")
	return false
}

func (a *mailAccess) requireCompose(w http.ResponseWriter) bool {
	if a.canCompose() {
		return true
	}
	writeErr(w, http.StatusForbidden, "SHARED_READONLY", "当前共享邮箱为只读权限，不能写信、回复或上传附件")
	return false
}

// openMailbox 取出当前会话的邮箱口令并构造用户侧 JMAP 客户端。
// 带查询参数 mb=<共享邮箱地址> 时，改为以共享账号凭据访问引擎，并校验当前用户的委派角色。
func (s *Server) openMailbox(w http.ResponseWriter, r *http.Request, actor string) (*mailAccess, bool) {
	mb := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mb")))
	if mb == "" || mb == strings.ToLower(strings.TrimSpace(actor)) {
		pwd, ok := s.vaultSecret(r, actor)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "SESSION_STALE", "会话凭据已失效，请重新登录")
			return nil, false
		}
		svc, err := jmap.NewMailService(r.Context(), s.cfg.EngineURL, actor, pwd)
		if err != nil {
			apiError(w, err)
			return nil, false
		}
		return &mailAccess{svc: svc, shared: false, role: "owner", mailbox: strings.ToLower(strings.TrimSpace(actor))}, true
	}
	smb, ok := s.registry.GetSharedMailbox(mb)
	if !ok {
		writeErr(w, http.StatusNotFound, "SHARED_NOT_FOUND", "共享邮箱不存在")
		return nil, false
	}
	role, ok := s.registry.SharedRole(mb, actor)
	if !ok {
		writeErr(w, http.StatusForbidden, "SHARED_FORBIDDEN", "你未被委派访问该共享邮箱")
		return nil, false
	}
	if strings.TrimSpace(smb.Secret) == "" {
		writeErr(w, http.StatusInternalServerError, "SHARED_SECRET_MISSING", "共享邮箱凭据缺失，请联系管理员重建")
		return nil, false
	}
	pwd, err := s.decryptSecret(smb.Secret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "SHARED_SECRET_INVALID", "共享邮箱凭据无法解密，请联系管理员重置")
		return nil, false
	}
	svc, err := jmap.NewMailService(r.Context(), s.cfg.EngineURL, mb, pwd)
	if err != nil {
		apiError(w, err)
		return nil, false
	}
	return &mailAccess{svc: svc, shared: true, role: role, mailbox: mb}, true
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
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	boxes, err := svc.Mailboxes(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": boxes, "account": acc.mailbox, "shared": acc.shared, "role": acc.role,
	})
}

// handleMailList 返回指定邮箱的邮件摘要列表，支持关键词过滤与分页。
func (s *Server) handleMailList(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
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

	collapse := q.Get("collapse") == "1" || strings.EqualFold(q.Get("collapse"), "true")
	ids, total, err := svc.QueryEmails(r.Context(), mailboxID, q.Get("q"), limit, pos, collapse)
	if err != nil {
		apiError(w, err)
		return
	}
	items, err := svc.GetSummaries(r.Context(), ids)
	if err != nil {
		apiError(w, err)
		return
	}
	if collapse && len(items) > 0 {
		tids := make([]string, 0, len(items))
		for i := range items {
			tids = append(tids, items[i].ThreadID)
		}
		if counts, err := svc.ThreadCounts(r.Context(), tids); err == nil {
			for i := range items {
				items[i].ThreadCount = counts[items[i].ThreadID]
			}
		}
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
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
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

// handleMailThread 返回同一会话线程下的全部邮件摘要。
func (s *Server) handleMailThread(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少会话标识")
		return
	}
	items, err := svc.ThreadEmails(r.Context(), id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

type mailPatchReq struct {
	Seen    *bool  `json:"seen"`
	Flagged *bool  `json:"flagged"`
	MoveTo  string `json:"move_to"`
}

// handleMailPatch 修改单封邮件的已读、星标或所在邮箱。
func (s *Server) handleMailPatch(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireWrite(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !validMailID(id) {
		writeErr(w, http.StatusBadRequest, "BAD_MAIL_ID", "邮件标识不合法")
		return
	}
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
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireWrite(w) {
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
		where, err := svc.MailboxIDsOf(r.Context(), []string{id})
		if err != nil {
			apiError(w, err)
			return
		}
		if where[id][trash.ID] {
			// 已在回收站再次删除：彻底销毁，避免只重复 move 而用户误以为已删除。
			if err := svc.DestroyEmail(r.Context(), id); err != nil {
				apiError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "action": "destroyed"})
			return
		}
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
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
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
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("[mail] 附件流式下载中断: %v", err)
	}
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

// maxUploadBytes 是单个附件的上限；超过时返回 413。
const maxUploadBytes = 10 << 20

// mailAttachmentIn 是浏览器回传的已上传附件描述。
type mailAttachmentIn struct {
	BlobID string `json:"blob_id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
}

// toJMAPAttachments 把请求里的附件描述收敛为引擎可接受的集合：数量上限、blob 标识字符集、文件名与类型白名单。
func toJMAPAttachments(in []mailAttachmentIn) ([]jmap.Attachment, error) {
	if len(in) > 10 {
		return nil, errors.New("附件最多 10 个")
	}
	out := make([]jmap.Attachment, 0, len(in))
	for _, a := range in {
		id := strings.TrimSpace(a.BlobID)
		if id == "" || len(id) > 256 || strings.ContainsAny(id, " \t\r\n/\\") {
			return nil, errors.New("附件标识不合法")
		}
		typ := safeContentType(a.Type)
		if typ == "" {
			typ = "application/octet-stream"
		}
		out = append(out, jmap.Attachment{BlobID: id, Name: attachmentName(a.Name), Type: typ, Size: a.Size})
	}
	return out, nil
}

// handleMailUpload 接收浏览器选中的附件并转存到引擎临时区，返回可被发信引用的 blob 描述。
// 表单字段名固定为 file；单文件上限 10 MB。
func (s *Server) handleMailUpload(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireCompose(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "单个附件不能超过 10 MB")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "请使用表单上传附件")
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "缺少附件内容")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "附件读取失败")
		return
	}
	if len(data) == 0 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "附件内容为空")
		return
	}
	if len(data) > maxUploadBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "单个附件不能超过 10 MB")
		return
	}
	name := attachmentName(hdr.Filename)
	ctype := safeContentType(hdr.Header.Get("Content-Type"))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	att, err := svc.UploadBlob(r.Context(), name, ctype, data)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "blob_id": att.BlobID, "name": att.Name, "type": att.Type, "size": att.Size,
	})
}

// mailDraftReq 是草稿自动保存与发信共用的字段集合。
type mailDraftReq struct {
	To          []string           `json:"to"`
	Cc          []string           `json:"cc"`
	Bcc         []string           `json:"bcc"`
	Subject     string             `json:"subject"`
	Text        string             `json:"text"`
	Attachments []mailAttachmentIn `json:"attachments"`
}

// toOutgoing 把草稿请求收敛为引擎字段；草稿阶段放宽地址格式校验（允许输入到一半），只限制长度与数量。
func (in *mailDraftReq) toOutgoing() (jmap.Outgoing, error) {
	out := jmap.Outgoing{Subject: strings.TrimSpace(in.Subject), Text: in.Text}
	if len([]rune(out.Subject)) > 400 {
		return out, errors.New("主题不能超过 400 个字符")
	}
	if len(out.Text) > 512<<10 {
		return out, errors.New("正文过长")
	}
	total := 0
	for _, field := range []struct {
		src []string
		dst *[]string
	}{{in.To, &out.To}, {in.Cc, &out.Cc}, {in.Bcc, &out.Bcc}} {
		for _, a := range splitAddrs(field.src) {
			if len(a) > 254 || strings.ContainsAny(a, "\r\n") {
				return out, errors.New("收件人地址过长或含有非法字符")
			}
			total++
			*field.dst = append(*field.dst, a)
		}
	}
	if total > 100 {
		return out, errors.New("收件人总数不能超过 100 个")
	}
	atts, err := toJMAPAttachments(in.Attachments)
	if err != nil {
		return out, err
	}
	out.Attachments = atts
	return out, nil
}

func decodeDraft(w http.ResponseWriter, r *http.Request, in *mailDraftReq) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 768<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return false
	}
	return true
}

func validMailID(id string) bool {
	return id != "" && len(id) <= 128 && !strings.ContainsAny(id, " \t\r\n/\\")
}

// handleDraftCreate 新建草稿，返回草稿标识供后续自动保存与发信复用。
func (s *Server) handleDraftCreate(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireCompose(w) {
		return
	}
	var in mailDraftReq
	if !decodeDraft(w, r, &in) {
		return
	}
	out, err := in.toOutgoing()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	id, err := svc.CreateDraft(r.Context(), out)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "saved_at": time.Now().Unix()})
}

// handleDraftUpdate 覆盖已有草稿的内容，供自动保存反复调用。
func (s *Server) handleDraftUpdate(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireCompose(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !validMailID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少草稿标识")
		return
	}
	var in mailDraftReq
	if !decodeDraft(w, r, &in) {
		return
	}
	out, err := in.toOutgoing()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	newID, err := svc.UpdateDraft(r.Context(), id, out)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": newID, "saved_at": time.Now().Unix()})
}

// handleDraftDelete 丢弃草稿。
func (s *Server) handleDraftDelete(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireCompose(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !validMailID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少草稿标识")
		return
	}
	if err := svc.DestroyEmail(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

type mailBatchReq struct {
	IDs    []string `json:"ids"`
	Action string   `json:"action"`
}

// handleMailBatch 对多封邮件执行同一动作：一次请求、一次引擎调用，避免逐封往返。
// 支持 mark_read / mark_unread / flag / unflag / trash。
func (s *Server) handleMailBatch(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	if !acc.requireWrite(w) {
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
	destroyIDs := []string{}
	moveIDs := ids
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
			where, err := svc.MailboxIDsOf(r.Context(), ids)
			if err != nil {
				apiError(w, err)
				return
			}
			moveIDs = make([]string, 0, len(ids))
			for _, id := range ids {
				if where[id][trash.ID] {
					destroyIDs = append(destroyIDs, id)
				} else {
					moveIDs = append(moveIDs, id)
				}
			}
			patch["mailboxIds"] = map[string]any{trash.ID: true}
			patch["keywords/$seen"] = true
			patch["keywords/$draft"] = nil
		} else {
			destroy = true
			destroyIDs = ids
			moveIDs = nil
		}
	default:
		writeErr(w, http.StatusBadRequest, "UNSUPPORTED_ACTION", "不支持的批量动作")
		return
	}
	var err error
	if destroy {
		err = svc.DestroyEmails(r.Context(), ids)
	} else {
		if len(moveIDs) > 0 {
			if err = svc.BatchUpdate(r.Context(), moveIDs, patch); err != nil {
				apiError(w, err)
				return
			}
		}
		if len(destroyIDs) > 0 {
			if err = svc.DestroyEmails(r.Context(), destroyIDs); err != nil {
				apiError(w, err)
				return
			}
		}
	}
	if err != nil {
		apiError(w, err)
		return
	}
	resp := map[string]any{"ok": true, "count": len(ids), "action": in.Action}
	if in.Action == "trash" {
		resp["destroyed"] = len(destroyIDs)
		resp["moved_to_trash"] = len(moveIDs)
	}
	writeJSON(w, http.StatusOK, resp)
}

type mailSendReq struct {
	To               []string           `json:"to"`
	Cc               []string           `json:"cc"`
	Bcc              []string           `json:"bcc"`
	Subject          string             `json:"subject"`
	Text             string             `json:"text"`
	DraftID          string             `json:"draft_id"`
	ReplyTo          string             `json:"reply_to"`
	Attachments      []mailAttachmentIn `json:"attachments"`
	CloudAttachments []mailCloudRef     `json:"cloud_attachments"`
	UndoSeconds      int                `json:"undo_seconds"`
	ScheduledAt      string             `json:"scheduled_at"`
	Crypto           string             `json:"crypto,omitempty"`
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
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	var in mailSendReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}

	replyTo := strings.TrimSpace(in.ReplyTo)
	if acc.shared {
		switch acc.role {
		case "readonly":
			writeErr(w, http.StatusForbidden, "SHARED_READONLY", "当前共享邮箱为只读权限，不能发信")
			return
		case "reply":
			if replyTo == "" {
				writeErr(w, http.StatusForbidden, "SHARED_REPLY_ONLY", "当前共享邮箱仅支持回复/转发已有邮件，不能新建邮件")
				return
			}
		}
		if replyTo != "" {
			if !validMailID(replyTo) {
				writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "原邮件标识不合法")
				return
			}
			if _, err := svc.GetDetail(r.Context(), replyTo); err != nil {
				if errors.Is(err, jmap.ErrNotFoundOnEngine) {
					writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "回复的原邮件不在该共享邮箱中")
					return
				}
				apiError(w, err)
				return
			}
		}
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

	// 第 4 阶段：解析加密/签名方式；未显式指定时沿用账号默认策略。
	cryptoMode := strings.ToLower(strings.TrimSpace(in.Crypto))
	if cryptoMode == "" {
		if cid, ok := s.registry.GetCryptoIdentity(acc.mailbox); ok && strings.TrimSpace(cid.DefaultMode) != "" {
			cryptoMode = strings.ToLower(strings.TrimSpace(cid.DefaultMode))
		} else {
			cryptoMode = "off"
		}
	}
	if _, _, _, cerr := parseCryptoMode(cryptoMode); cerr != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", cerr.Error())
		return
	}

	if did := strings.TrimSpace(in.DraftID); did != "" {
		if !validMailID(did) {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "草稿标识不合法")
			return
		}
		out.DraftID = did
	}
	atts, err := toJMAPAttachments(in.Attachments)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	out.Attachments = atts

	// 第 7 期：超大附件下载链接块（校验归属/提取码/有效期）
	if len(in.CloudAttachments) > 0 {
		text, cerr := s.appendCloudLinks(r, actor, out.Text, in.CloudAttachments)
		if cerr != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", cerr.Error())
			return
		}
		out.Text = text
	}
	// 第 7 期：管理员强制统一企业签名档（仅 Webmail/网关外发生效，直连 SMTP 不经过此处）
	if sig := s.registry.SignatureFor(s.registry.TenantOfActor(actor)); sig.Enabled && strings.TrimSpace(sig.Text) != "" {
		st := strings.TrimSpace(sig.Text)
		if !strings.HasSuffix(strings.TrimSpace(out.Text), st) {
			out.Text = strings.TrimRight(out.Text, "\n") + "\n\n" + sig.Text
		}
	}
	if len(out.Text) > 768<<10 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "正文（含签名与超大附件链接）过长")
		return
	}

	// 第 3 阶段：DLP 外发扫描与审批。扫描最终主题/正文/附件名；拦截不消耗配额，审批通过后重放发送。
	policyTenant := s.registry.TenantOfAddress(acc.mailbox)
	policy := s.registry.GetDLPPolicy(policyTenant)
	if policy.Enabled {
		var dlpHits []store.DLPApprovalHit
		if hit := s.departmentRestrictionHit(policy, policyTenant, actor, &out); hit != nil {
			dlpHits = append(dlpHits, *hit)
		}
		redSubject, redText, ruleHits := evaluateDLPRules(policy, out.Subject, out.Text, in.Attachments)
		out.Subject, out.Text = redSubject, redText
		dlpHits = append(dlpHits, ruleHits...)
		if hasDLPAction(dlpHits, dlpActionBlock) {
			s.registry.AppendAudit(store.Audit{
				Actor: actor, Action: "dlp.block", Target: strings.Join(out.To, ","), Result: "blocked",
				Detail: "主题=" + out.Subject + "；命中=" + dlpHitDetail(dlpHits),
			})
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error": "邮件被 DLP 策略拦截：命中「" + dlpHitNames(dlpHits) + "」，请修改后重试",
				"code":  "DLP_BLOCKED", "hits": dlpHits,
			})
			return
		}
		if hasDLPAction(dlpHits, dlpActionApprove) {
			apprAtts := make([]store.DLPApprovalAttachment, 0, len(in.Attachments))
			for _, att := range in.Attachments {
				apprAtts = append(apprAtts, store.DLPApprovalAttachment{BlobID: att.BlobID, Name: att.Name, Type: att.Type, Size: att.Size})
			}
			saved := s.registry.AddDLPApproval(store.DLPApproval{
				TenantID: policyTenant, Requester: actor, Mailbox: acc.mailbox,
				Shared: acc.shared, SharedRole: acc.role, ReplyTo: replyTo, DraftID: out.DraftID,
				Subject: out.Subject, Text: out.Text,
				To: append([]string(nil), out.To...), Cc: append([]string(nil), out.Cc...), Bcc: append([]string(nil), out.Bcc...),
				Attachments: apprAtts, UndoSeconds: in.UndoSeconds, ScheduledAt: strings.TrimSpace(in.ScheduledAt),
				CryptoMode: cryptoMode, Hits: dlpHits, Status: "pending",
			})
			s.registry.AppendAudit(store.Audit{
				Actor: actor, Action: "dlp.approve_request", Target: saved.ID, Result: "pending",
				Detail: "主题=" + out.Subject + "；收件人=" + strings.Join(out.To, ",") + "；命中=" + dlpHitDetail(dlpHits),
			})
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "pending_approval": true, "approval_id": saved.ID,
				"message": "邮件命中 DLP 规则，已转交管理员审批，通过后才会发出", "hits": dlpHits,
			})
			return
		}
		if hasDLPAction(dlpHits, dlpActionRedact) {
			s.registry.AppendAudit(store.Audit{
				Actor: actor, Action: "dlp.redact", Target: strings.Join(out.To, ","), Result: "redacted",
				Detail: "主题=" + out.Subject + "；命中=" + dlpHitDetail(dlpHits),
			})
		}
	}

	// 第 7 期：定时发送 / 延迟发送撤回窗口。优先用引擎 FUTURERELEASE（HOLDFOR 秒数）实现，
	// 网关无需维护定时队列：到点由引擎自动释放，窗口内可撤回（undoStatus=canceled）。
	var hold time.Duration
	schedLabel := ""
	if strings.TrimSpace(in.ScheduledAt) != "" {
		if in.UndoSeconds != 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "定时发送与发送后撤回窗口不能同时指定")
			return
		}
		t, perr := time.Parse(time.RFC3339, strings.TrimSpace(in.ScheduledAt))
		if perr != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "定时发送时间格式不正确（需 ISO 8601）")
			return
		}
		now := time.Now()
		if !t.After(now.Add(2 * time.Second)) {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "定时发送时间必须晚于当前时间")
			return
		}
		if t.After(now.Add(30 * 24 * time.Hour)) {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "定时发送最多支持 30 天内")
			return
		}
		secs := int64(t.Sub(now) / time.Second)
		if t.Sub(now)%time.Second != 0 {
			secs++
		}
		hold = time.Duration(secs) * time.Second
		schedLabel = "；定时发送=" + t.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04")
	} else if in.UndoSeconds != 0 {
		if in.UndoSeconds < 0 || in.UndoSeconds > 300 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "撤回等待时间需在 1～300 秒之间")
			return
		}
		hold = time.Duration(in.UndoSeconds) * time.Second
		schedLabel = "；延迟发送撤回窗口=" + strconv.Itoa(in.UndoSeconds) + "秒"
	}

	// 外发风控：单封收件人上限 + 当日外发封数上限（按北京时间自然日）。
	// 普通账号按登录账号计数；共享邮箱按共享地址独立计数，沿用共享邮箱自己的限额。
	totalRecipients := len(out.To) + len(out.Cc) + len(out.Bcc)
	maxRecipients := 100
	dailyLimit := 0
	quotaKey := actor
	reserveQuota := false
	acct, hasAcct := s.registry.GetAccount(actor)
	if hasAcct {
		if acct.Disabled {
			writeErr(w, http.StatusForbidden, "ACCOUNT_DISABLED", "账号已停用或处于离职交接状态，无法发信")
			return
		}
		if acct.MaxRecipients > 0 {
			maxRecipients = acct.MaxRecipients
		}
		dailyLimit = acct.DailySendLimit
		reserveQuota = true
	}
	if acc.shared {
		quotaKey = "shared:" + acc.mailbox
		reserveQuota = true
		if sh, ok := s.registry.GetSharedMailbox(acc.mailbox); ok {
			if sh.MaxRecipients > 0 {
				maxRecipients = sh.MaxRecipients
			}
			dailyLimit = sh.DailySendLimit
		}
	}
	if totalRecipients > maxRecipients {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "单封邮件收件人总数不能超过 " + strconv.Itoa(maxRecipients) + " 个",
			"code":  "INVALID_FIELD", "field": "to",
		})
		return
	}
	day := todayCST()
	reserved := false
	if reserveQuota {
		used, allowed := s.registry.ConsumeSendQuota(quotaKey, day, dailyLimit)
		if !allowed {
			writeErr(w, http.StatusTooManyRequests, "DAILY_SEND_LIMIT",
				"今日外发已达上限（"+strconv.Itoa(dailyLimit)+" 封，已用 "+strconv.Itoa(used)+" 封），请明日再试或联系管理员调整")
			return
		}
		reserved = true
	}

	// 共享邮箱代发：From 保持共享邮箱地址，Sender 与自定义头记录实际操作人。
	if acc.shared {
		out.Sender = actor
		out.SharedActor = actor
	}
	var res jmap.SendResult
	if cryptoMode != "" && cryptoMode != "off" {
		raw, berr := s.buildCryptoRaw(r.Context(), svc, acc.mailbox, actor, out, cryptoMode)
		if berr != nil {
			if reserved {
				s.registry.RefundSendQuota(quotaKey, day)
			}
			writeErr(w, http.StatusBadRequest, "CRYPTO_FAILED", "加密/签名失败："+berr.Error())
			return
		}
		res, err = svc.SendRawWithHold(r.Context(), raw, out, hold)
	} else {
		res, err = svc.SendWithHold(r.Context(), out, hold)
	}
	if err != nil {
		if reserved {
			s.registry.RefundSendQuota(quotaKey, day)
		}
		apiError(w, err)
		return
	}
	cryptoLabel := ""
	if cryptoMode != "" && cryptoMode != "off" {
		cryptoLabel = "；加密=" + cryptoMode
	}
	if acc.shared {
		detail := "发件人=" + acc.mailbox + "；主题=" + out.Subject + "；收件人=" + strings.Join(out.To, ",")
		if replyTo != "" {
			detail += "；回复原邮件=" + replyTo
		}
		detail += schedLabel
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "shared_mail.send", Target: acc.mailbox,
			Result: "ok", Detail: detail,
		})
	} else {
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "mail.send", Target: strings.Join(out.To, ","),
			Result: "ok", Detail: out.Subject + schedLabel + cryptoLabel,
		})
	}
	resp := map[string]any{
		"ok": true, "id": res.DraftID, "submission_id": res.SubmissionID,
		"send_at": res.SendAt, "undo_seconds": in.UndoSeconds, "crypto": cryptoMode,
	}
	if in.UndoSeconds > 0 {
		resp["undo_until"] = time.Now().Add(hold).UTC().Format(time.RFC3339)
		resp["undo_until_ts"] = time.Now().Add(hold).Unix()
	}
	writeJSON(w, http.StatusOK, resp)
}

// todayCST 返回北京时间自然日字符串，用于外发日限额计数。
func todayCST() string {
	return time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
}
