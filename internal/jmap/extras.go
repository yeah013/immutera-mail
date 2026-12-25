package jmap

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	capSieve    = "urn:ietf:params:jmap:sieve"
	capVacation = "urn:ietf:params:jmap:vacationresponse"
)

// SieveScript 是引擎里的 Sieve 脚本元数据（脚本内容保存在 blob 里）。
type SieveScript struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BlobID   string `json:"blob_id"`
	IsActive bool   `json:"is_active"`
}

func setErrorDetail(args map[string]any, keys ...string) string {
	for _, key := range keys {
		m, _ := args[key].(map[string]any)
		for _, raw := range m {
			if o, ok := raw.(map[string]any); ok {
				if d := str(o["description"]); d != "" {
					return d
				}
				if t := str(o["type"]); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

// SyncSieveScript 上传脚本 blob 并按名称创建/更新，再按 active 决定是否启用。
// Stalwart 的 SieveScript/set 不接受内联 script 字符串，必须使用 blobId；更新已启用脚本前需先停用。
func (m *MailService) SyncSieveScript(ctx context.Context, name, script string, active bool) error {
	blob, err := m.UploadBlob(ctx, "immutera-rules.sieve", "application/sieve", []byte(script))
	if err != nil {
		return err
	}
	using := []string{capCore, capSieve}
	res, err := m.User.do(ctx, using, [][]any{{"SieveScript/get", map[string]any{"accountId": m.AccountID}, "g"}})
	if err != nil {
		return err
	}
	if len(res) == 0 {
		return fmt.Errorf("%w: empty sieve response", ErrBadPayload)
	}
	list, _ := res[0].Args["list"].([]any)
	var existing *SieveScript
	for _, raw := range list {
		o, ok := raw.(map[string]any)
		if !ok || str(o["name"]) != name {
			continue
		}
		existing = &SieveScript{ID: str(o["id"]), Name: str(o["name"]), BlobID: str(o["blobId"]), IsActive: boolVal(o["isActive"])}
		break
	}
	if existing != nil {
		if existing.IsActive {
			deact, err := m.User.do(ctx, using, [][]any{{"SieveScript/set", map[string]any{
				"accountId": m.AccountID, "update": map[string]any{existing.ID: map[string]any{"isActive": false}},
			}, "d"}})
			if err != nil {
				return err
			}
			if len(deact) > 0 {
				if msg := setErrorDetail(deact[0].Args, "notUpdated"); msg != "" {
					return fmt.Errorf("%w: %s", ErrRejected, msg)
				}
			}
		}
		upd, err := m.User.do(ctx, using, [][]any{{"SieveScript/set", map[string]any{
			"accountId": m.AccountID,
			"update":    map[string]any{existing.ID: map[string]any{"blobId": blob.BlobID, "isActive": active}},
		}, "u"}})
		if err != nil {
			return err
		}
		if len(upd) == 0 {
			return fmt.Errorf("%w: empty sieve update", ErrBadPayload)
		}
		if msg := setErrorDetail(upd[0].Args, "notUpdated"); msg != "" {
			return fmt.Errorf("%w: %s", ErrRejected, msg)
		}
		return nil
	}
	created, err := m.User.do(ctx, using, [][]any{{"SieveScript/set", map[string]any{
		"accountId": m.AccountID,
		"create": map[string]any{"s": map[string]any{
			"name": name, "blobId": blob.BlobID, "isActive": active,
		}},
	}, "c"}})
	if err != nil {
		return err
	}
	if len(created) == 0 {
		return fmt.Errorf("%w: empty sieve create", ErrBadPayload)
	}
	if msg := setErrorDetail(created[0].Args, "notCreated"); msg != "" {
		return fmt.Errorf("%w: %s", ErrRejected, msg)
	}
	return nil
}

// VacationState 是休假自动回复的当前引擎状态。
type VacationState struct {
	Enabled  bool   `json:"enabled"`
	Subject  string `json:"subject"`
	TextBody string `json:"text_body"`
	FromDate string `json:"from_date"`
	ToDate   string `json:"to_date"`
}

func nullableDate(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return strings.TrimSpace(v)
}

// GetVacation 读取引擎 VacationResponse singleton。
func (m *MailService) GetVacation(ctx context.Context) (VacationState, error) {
	using := []string{capCore, capVacation}
	res, err := m.User.do(ctx, using, [][]any{{"VacationResponse/get", map[string]any{"accountId": m.AccountID}, "g"}})
	if err != nil {
		return VacationState{}, err
	}
	if len(res) == 0 {
		return VacationState{}, fmt.Errorf("%w: empty vacation response", ErrBadPayload)
	}
	list, _ := res[0].Args["list"].([]any)
	if len(list) == 0 {
		return VacationState{}, nil
	}
	o, _ := list[0].(map[string]any)
	return VacationState{
		Enabled:  boolVal(o["isEnabled"]),
		Subject:  str(o["subject"]),
		TextBody: str(o["textBody"]),
		FromDate: str(o["fromDate"]),
		ToDate:   str(o["toDate"]),
	}, nil
}

// SetVacation 更新引擎 VacationResponse singleton；空日期写 null 表示不限。
func (m *MailService) SetVacation(ctx context.Context, in VacationState) error {
	using := []string{capCore, capVacation}
	upd := map[string]any{
		"isEnabled": in.Enabled,
		"subject":   nullableDate(in.Subject),
		"textBody":  nullableDate(in.TextBody),
		"fromDate":  nullableDate(in.FromDate),
		"toDate":    nullableDate(in.ToDate),
	}
	res, err := m.User.do(ctx, using, [][]any{{"VacationResponse/set", map[string]any{
		"accountId": m.AccountID,
		"update":    map[string]any{"singleton": upd},
	}, "u"}})
	if err != nil {
		return err
	}
	if len(res) == 0 {
		return fmt.Errorf("%w: empty vacation response", ErrBadPayload)
	}
	if msg := setErrorDetail(res[0].Args, "notUpdated"); msg != "" {
		return fmt.Errorf("%w: %s", ErrRejected, msg)
	}
	return nil
}

// CancelSubmission 撤回仍处于 pending（FUTURERELEASE 尚未释放）的提交。
// 成功后把已移入已发送的邮件副本删除，避免撤回后仍显示为已发送。
func (m *MailService) CancelSubmission(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrBadPayload
	}
	using := []string{capCore, capMail, capSubmission}
	res, err := m.User.do(ctx, using, [][]any{{"EmailSubmission/get", map[string]any{"accountId": m.AccountID, "ids": []string{id}}, "g"}})
	if err != nil {
		return err
	}
	if len(res) == 0 {
		return fmt.Errorf("%w: empty submission response", ErrBadPayload)
	}
	list, _ := res[0].Args["list"].([]any)
	if len(list) == 0 {
		return ErrNotFoundOnEngine
	}
	o, _ := list[0].(map[string]any)
	status := str(o["undoStatus"])
	emailID := str(o["emailId"])
	if status == "canceled" {
		return nil
	}
	if status != "pending" && status != "" {
		return fmt.Errorf("%w: 邮件已发出，无法撤回（状态 %s）", ErrConflict, status)
	}
	upd, err := m.User.do(ctx, using, [][]any{{"EmailSubmission/set", map[string]any{
		"accountId": m.AccountID,
		"update":    map[string]any{id: map[string]any{"undoStatus": "canceled"}},
	}, "u"}})
	if err != nil {
		return err
	}
	if len(upd) == 0 {
		return fmt.Errorf("%w: empty cancel response", ErrBadPayload)
	}
	if msg := setErrorDetail(upd[0].Args, "notUpdated"); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	// 提交已取消，删除引擎中的已发送副本，避免撤回后邮件仍显示在已发送箱。
	if emailID != "" {
		if err := m.DestroyEmail(ctx, emailID); err != nil && !errors.Is(err, ErrNotFoundOnEngine) {
			return fmt.Errorf("提交已撤回，但删除已发送副本失败: %w", err)
		}
	}
	return nil
}

// SubmissionInfo 是用于展示与撤回的提交摘要。
type SubmissionInfo struct {
	ID         string `json:"id"`
	EmailID    string `json:"email_id"`
	SendAt     string `json:"send_at"`
	UndoStatus string `json:"undo_status"`
}

// GetSubmission 读取单个提交状态（供撤回前确认或展示）。
func (m *MailService) GetSubmission(ctx context.Context, id string) (SubmissionInfo, error) {
	using := []string{capCore, capMail, capSubmission}
	res, err := m.User.do(ctx, using, [][]any{{"EmailSubmission/get", map[string]any{"accountId": m.AccountID, "ids": []string{id}}, "g"}})
	if err != nil {
		return SubmissionInfo{}, err
	}
	if len(res) == 0 {
		return SubmissionInfo{}, fmt.Errorf("%w: empty submission response", ErrBadPayload)
	}
	list, _ := res[0].Args["list"].([]any)
	if len(list) == 0 {
		return SubmissionInfo{}, ErrNotFoundOnEngine
	}
	o, _ := list[0].(map[string]any)
	return SubmissionInfo{ID: str(o["id"]), EmailID: str(o["emailId"]), SendAt: str(o["sendAt"]), UndoStatus: str(o["undoStatus"])}, nil
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}
