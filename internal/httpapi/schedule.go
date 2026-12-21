// 第 7 期：定时发送/延迟发送的提交状态查询与窗口内撤回。
package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

func (s *Server) handleSubmissionGet(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !validMailID(id) {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "提交标识不合法")
		return
	}
	info, err := acc.svc.GetSubmission(r.Context(), id)
	if err != nil {
		if errors.Is(err, jmap.ErrNotFoundOnEngine) {
			writeErr(w, http.StatusNotFound, "NOT_FOUND", "提交不存在或已释放")
			return
		}
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handleSubmissionCancel 撤回仍处于 pending 的延迟提交，并退回当日外发额度。
func (s *Server) handleSubmissionCancel(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	if !acc.requireCompose(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !validMailID(id) {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "提交标识不合法")
		return
	}
	info, err := acc.svc.GetSubmission(r.Context(), id)
	if err != nil {
		if errors.Is(err, jmap.ErrNotFoundOnEngine) {
			writeErr(w, http.StatusNotFound, "NOT_FOUND", "提交不存在或已被释放，无法撤回")
			return
		}
		apiError(w, err)
		return
	}
	if info.UndoStatus == "canceled" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "canceled": true, "already": true, "submission_id": id})
		return
	}
	if info.UndoStatus != "pending" && info.UndoStatus != "" {
		writeErr(w, http.StatusConflict, "SEND_RELEASED", "邮件已进入投递队列或已发出，无法撤回")
		return
	}
	if err := acc.svc.CancelSubmission(r.Context(), id); err != nil {
		if errors.Is(err, jmap.ErrConflict) || errors.Is(err, jmap.ErrRejected) {
			writeErr(w, http.StatusConflict, "SEND_RELEASED", "撤回失败：邮件可能已释放发出")
			return
		}
		apiError(w, err)
		return
	}
	// 退回当日外发额度（与发信时计数口径保持一致）。
	quotaKey := ""
	if acc.shared {
		quotaKey = "shared:" + acc.mailbox
	} else if _, hasAcct := s.registry.GetAccount(actor); hasAcct {
		quotaKey = actor
	}
	if quotaKey != "" {
		s.registry.RefundSendQuota(quotaKey, todayCST())
	}
	action := "mail.recall"
	target := id
	if acc.shared {
		action = "shared_mail.recall"
		target = acc.mailbox
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: action, Target: target, Result: "ok", Detail: "撤回延迟发送，提交=" + id + "，原邮件=" + info.EmailID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "canceled": true, "submission_id": id, "email_id": info.EmailID})
}
