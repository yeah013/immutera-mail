// 第 7 期：邮件模板与管理员强制统一企业签名档。
package httpapi

import (
	"net/http"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

type templateReq struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

func validateTemplate(in *templateReq) string {
	in.Name = strings.TrimSpace(in.Name)
	in.Subject = strings.TrimSpace(in.Subject)
	if in.Name == "" {
		return "模板名称不能为空"
	}
	if len([]rune(in.Name)) > 80 {
		return "模板名称不能超过 80 个字符"
	}
	if len([]rune(in.Subject)) > 400 {
		return "模板主题不能超过 400 个字符"
	}
	if len([]rune(in.Body)) > 100000 {
		return "模板正文过长（最多 10 万字符）"
	}
	return ""
}

// handleTemplateList 列出模板：管理员看到全部，普通用户只看到全局模板与自己名下模板。
func (s *Server) handleTemplateList(w http.ResponseWriter, r *http.Request, actor string) {
	all := s.registry.ListTemplates()
	out := make([]store.MailTemplate, 0, len(all))
	sc := s.adminScope(actor)
	tid := s.registry.TenantOfActor(actor)
	for _, t := range all {
		tt := t.TenantID
		if tt == "" {
			tt = tenantDefaultID
		}
		if !sc.Super && tt != tid {
			continue
		}
		if s.canAdmin(actor) || t.Owner == "" || t.Owner == actor {
			out = append(out, t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}

func (s *Server) handleTemplateCreate(w http.ResponseWriter, r *http.Request, actor string) {
	var in templateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	if msg := validateTemplate(&in); msg != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", msg)
		return
	}
	now := time.Now().UTC()
	t := store.MailTemplate{
		ID: randomHex(8), TenantID: s.registry.TenantOfActor(actor), Name: in.Name, Subject: in.Subject, Body: in.Body,
		Owner: "", CreatedAt: now, UpdatedAt: now,
	}
	t = s.registry.PutTemplate(t)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "template.create", Target: t.Name, Result: "ok", Detail: t.ID})
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "template": t})
}

func (s *Server) handleTemplateUpdate(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	old, ok := s.registry.GetTemplate(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "模板不存在")
		return
	}
	if !s.canAdmin(actor) || !s.templateInScope(actor, old) {
		s.denyTenant(w)
		return
	}
	var in templateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	if msg := validateTemplate(&in); msg != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", msg)
		return
	}
	old.Name, old.Subject, old.Body, old.UpdatedAt = in.Name, in.Subject, in.Body, time.Now().UTC()
	old = s.registry.PutTemplate(old)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "template.update", Target: old.Name, Result: "ok", Detail: old.ID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": old})
}

func (s *Server) handleTemplateDelete(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	old, ok := s.registry.GetTemplate(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "模板不存在")
		return
	}
	if !s.canAdmin(actor) || !s.templateInScope(actor, old) {
		s.denyTenant(w)
		return
	}
	s.registry.DeleteTemplate(id)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "template.delete", Target: old.Name, Result: "ok", Detail: old.ID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSignatureGet 返回当前统一签名档配置（普通用户也可读取用于写信页提示）。
func (s *Server) handleSignatureGet(w http.ResponseWriter, r *http.Request, actor string) {
	writeJSON(w, http.StatusOK, s.registry.SignatureFor(s.registry.TenantOfActor(actor)))
}

type signatureReq struct {
	Enabled bool   `json:"enabled"`
	Text    string `json:"text"`
}

func (s *Server) handleSignatureSave(w http.ResponseWriter, r *http.Request, actor string) {
	var in signatureReq
	if !decodeJSON(w, r, &in) {
		return
	}
	if len([]rune(in.Text)) > 4000 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "签名档不能超过 4000 个字符")
		return
	}
	if in.Enabled && strings.TrimSpace(in.Text) == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "启用统一签名档时签名内容不能为空")
		return
	}
	tid := s.registry.TenantOfActor(actor)
	cfg := s.registry.SetSignatureFor(tid, store.SignatureConfig{Enabled: in.Enabled, Text: in.Text, UpdatedAt: time.Now().UTC()})
	s.registry.AppendAudit(store.Audit{
		TenantID: tid, Actor: actor, Action: "signature.update", Target: "企业签名档",
		Result: "ok", Detail: map[bool]string{true: "启用", false: "停用"}[in.Enabled],
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signature": cfg})
}

func (s *Server) templateInScope(actor string, t store.MailTemplate) bool {
	sc := s.adminScope(actor)
	if sc.Super {
		return true
	}
	tt := t.TenantID
	if tt == "" {
		tt = tenantDefaultID
	}
	return tt == sc.TenantID
}
