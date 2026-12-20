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
	for i := range items {
		if dept, ok := s.departmentByGroupAddress(items[i].Address); ok {
			items[i].Dynamic = true
			items[i].Department = dept.Name
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

// rejectDepartmentManagedList 阻止通过邮件列表接口手工修改/删除部门动态组。
func (s *Server) rejectDepartmentManagedList(w http.ResponseWriter, address string) bool {
	if dept, ok := s.departmentByGroupAddress(address); ok {
		writeErr(w, http.StatusConflict, "DEPARTMENT_MANAGED",
			"该邮件列表由部门「"+dept.Name+"」的动态组自动托管，请在部门管理中调整成员或动态组地址")
		return true
	}
	return false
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
	if _, ok := s.departmentByGroupAddress(addr); ok {
		writeErr(w, http.StatusConflict, "DEPARTMENT_MANAGED", "该地址已被部门动态组占用，请先在部门管理中调整")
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
	if lists, err := s.admin.ListMailingLists(r.Context()); err == nil {
		for _, l := range lists {
			if l.ID == id {
				if s.rejectDepartmentManagedList(w, l.Address) {
					return
				}
				break
			}
		}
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
	if lists, err := s.admin.ListMailingLists(r.Context()); err == nil {
		for _, l := range lists {
			if l.ID == id {
				if s.rejectDepartmentManagedList(w, l.Address) {
					return
				}
				break
			}
		}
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
