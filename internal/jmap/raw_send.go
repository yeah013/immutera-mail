package jmap

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SendRawWithHold 将完整 RFC822 原文（可含 S/MIME 或 PGP 签名/加密）上传为 blob，
// 通过 JMAP Email/import 落成草稿，再按普通发信链路提交；hold>0 时沿用 FUTURERELEASE。
// 这条路径仅用于需要网关自行组装 MIME 的加密/签名邮件，普通邮件继续走结构化 SendWithHold。
func (m *MailService) SendRawWithHold(ctx context.Context, raw []byte, out Outgoing, hold time.Duration) (SendResult, error) {
	if len(raw) == 0 {
		return SendResult{}, fmt.Errorf("%w: empty raw message", ErrBadPayload)
	}
	if len(out.To)+len(out.Cc)+len(out.Bcc) == 0 {
		return SendResult{}, fmt.Errorf("%w: no recipients", ErrRejected)
	}
	draftsID, sentID, err := m.mailboxPair(ctx)
	if err != nil {
		return SendResult{}, err
	}
	identity, err := m.senderIdentity(ctx)
	if err != nil {
		return SendResult{}, err
	}
	blob, err := m.UploadBlob(ctx, "message.eml", "message/rfc822", raw)
	if err != nil {
		return SendResult{}, err
	}
	importArgs := map[string]any{
		"accountId": m.AccountID,
		"emails": map[string]any{
			"raw": map[string]any{
				"blobId":     blob.BlobID,
				"mailboxIds": map[string]any{draftsID: true},
				"keywords":   map[string]any{"$draft": true},
			},
		},
	}
	res, err := m.User.do(ctx, []string{capCore, capMail}, [][]any{{"Email/import", importArgs, "imp0"}})
	if err != nil {
		return SendResult{}, err
	}
	if len(res) == 0 {
		return SendResult{}, fmt.Errorf("%w: empty import response", ErrBadPayload)
	}
	// Email/import 失败时 notCreated 里给出原因
	if nc, ok := res[0].Args["notCreated"].(map[string]any); ok && len(nc) > 0 {
		if item, ok := nc["raw"].(map[string]any); ok {
			if desc := str(item["description"]); desc != "" {
				return SendResult{}, fmt.Errorf("%w: %s", ErrRejected, desc)
			}
		}
		return SendResult{}, fmt.Errorf("%w: import rejected", ErrRejected)
	}
	created, _ := res[0].Args["created"].(map[string]any)
	rawObj, _ := created["raw"].(map[string]any)
	draftID := str(rawObj["id"])
	if draftID == "" {
		return SendResult{}, fmt.Errorf("%w: import did not return email id", ErrBadPayload)
	}
	// 旧草稿（若有）在原文成功导入后清理，避免草稿箱残留两份。
	if old := strings.TrimSpace(out.DraftID); old != "" && old != draftID {
		_ = m.DestroyEmail(ctx, old)
	}

	var rcpt []any
	for _, a := range append(append(append([]string{}, out.To...), out.Cc...), out.Bcc...) {
		rcpt = append(rcpt, map[string]any{"email": a})
	}
	mailFrom := map[string]any{"email": m.User.Address}
	if hold > 0 {
		mailFrom["parameters"] = map[string]any{"HOLDFOR": strconv.Itoa(int(hold.Seconds()))}
	}
	sub := map[string]any{
		"emailId":    draftID,
		"identityId": identity.ID,
		"envelope": map[string]any{
			"mailFrom": mailFrom,
			"rcptTo":   rcpt,
		},
	}
	subArgs := map[string]any{"create": map[string]any{"sub": sub}}
	if sentID != "" {
		subArgs["onSuccessUpdateEmail"] = map[string]any{
			"#sub": map[string]any{
				"keywords/$draft": nil,
				"keywords/$sent":  true,
				"mailboxIds":      map[string]any{sentID: true},
			},
		}
	}
	callArgs := map[string]any{"accountId": m.AccountID}
	for k, v := range subArgs {
		callArgs[k] = v
	}
	using := []string{capCore, capMail, capSubmission}
	sres, err := m.User.do(ctx, using, [][]any{{"EmailSubmission/set", callArgs, "s0"}})
	if err != nil {
		return SendResult{}, err
	}
	if len(sres) == 0 {
		return SendResult{}, fmt.Errorf("%w: empty submission response", ErrBadPayload)
	}
	if msg := setResult("EmailSubmission/set", sres[0].Args); msg != "" {
		return SendResult{}, fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	createdSub, _ := sres[0].Args["created"].(map[string]any)
	subObj, _ := createdSub["sub"].(map[string]any)
	return SendResult{
		DraftID:      draftID,
		SubmissionID: str(subObj["id"]),
		SendAt:       str(subObj["sendAt"]),
		UndoStatus:   str(subObj["undoStatus"]),
	}, nil
}
