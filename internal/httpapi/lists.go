// 邮件列表管理接口：直接驱动引擎 x:MailingList 对象。
package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

type mailingListReq struct {
	Address     string   `json:"address"`
	Description string   `json:"description"`
	Recipients  []string `json:"recipients"`
}

func (s *Server) normalizeListRecipients(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, part := range splitAddrs(raw) {
		addr, err := validate.Address(part)
		if err != nil {
			return nil, err
		}
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	if len(out) > 500 {
		return nil, &validate.FieldError{Field: "recipients", Message: "单个邮件列表最多 500 位成员"}
	}
	return out, nil
}

func (s *Server) handleMailingListList(w http.ResponseWriter, r *http.Request, actor string) {
	items, err := s.admin.ListMailingLists(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleMailingListCreate(w http.ResponseWriter, r *http.Request, actor string) {
	var in mailingListReq
	if !decodeJSON(w, r, &in) {
		return
	}
	addr, err := validate.Address(in.Address)
	if err != nil {
		apiError(w, err)
		return
	}
	at := strings.LastIndex(addr, "@")
	domain := addr[at+1:]
	if _, ok := s.registry.GetDomain(domain); !ok {
		apiError(w, store.ErrDomainMissing)
		return
	}
	desc := strings.TrimSpace(in.Description)
	if len([]rune(desc)) > 200 {
		apiError(w, &validate.FieldError{Field: "description", Message: "列表说明不能超过 200 个字符"})
		return
	}
	recipients, err := s.normalizeListRecipients(in.Recipients)
	if err != nil {
		apiError(w, err)
		return
	}
	item, err := s.admin.CreateMailingList(r.Context(), addr, desc, recipients)
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "mailing_list.create", Target: addr, Result: "ok",
		Detail: "成员 " + strconv.Itoa(len(recipients)) + " 人",
	})
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleMailingListUpdate(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少邮件列表标识")
		return
	}
	var in mailingListReq
	if !decodeJSON(w, r, &in) {
		return
	}
	desc := strings.TrimSpace(in.Description)
	if len([]rune(desc)) > 200 {
		apiError(w, &validate.FieldError{Field: "description", Message: "列表说明不能超过 200 个字符"})
		return
	}
	recipients, err := s.normalizeListRecipients(in.Recipients)
	if err != nil {
		apiError(w, err)
		return
	}
	if err := s.admin.UpdateMailingList(r.Context(), id, desc, recipients); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "mailing_list.update", Target: id, Result: "ok",
		Detail: "成员 " + strconv.Itoa(len(recipients)) + " 人",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleMailingListDelete(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少邮件列表标识")
		return
	}
	if err := s.admin.DestroyMailingList(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "mailing_list.delete", Target: id, Result: "ok",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}
