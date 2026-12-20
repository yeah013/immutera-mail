package jmap

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// MailingList 是引擎侧邮件列表的最小视图（用于管理台展示与编辑）。
type MailingList struct {
	ID          string   `json:"id"`
	Address     string   `json:"address"`
	Description string   `json:"description,omitempty"`
	Recipients  []string `json:"recipients"`
	Dynamic     bool     `json:"dynamic,omitempty"`    // 由部门动态组托管时由接口层标注
	Department  string   `json:"department,omitempty"` // 托管该动态组的部门名
}

func parseMailingList(o map[string]any) MailingList {
	ml := MailingList{
		ID:          str(o["id"]),
		Address:     strings.ToLower(str(o["emailAddress"])),
		Description: str(o["description"]),
	}
	if m, ok := o["recipients"].(map[string]any); ok {
		for addr, v := range m {
			if b, ok := v.(bool); ok && b {
				ml.Recipients = append(ml.Recipients, strings.ToLower(addr))
			}
		}
	}
	sort.Strings(ml.Recipients)
	if ml.Recipients == nil {
		ml.Recipients = []string{}
	}
	return ml
}

func recipientsSet(list []string) map[string]any {
	out := make(map[string]any, len(list))
	for _, a := range list {
		out[strings.ToLower(strings.TrimSpace(a))] = true
	}
	return out
}

// ListMailingLists 读取全部邮件列表（引擎 x:MailingList/get）。
func (a *Admin) ListMailingLists(ctx context.Context) ([]MailingList, error) {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MailingList/get",
		args: map[string]any{"accountId": a.AccountID, "ids": nil},
	})
	if err != nil {
		return nil, err
	}
	raw, _ := res["list"].([]any)
	out := make([]MailingList, 0, len(raw))
	for _, item := range raw {
		if o, ok := item.(map[string]any); ok {
			out = append(out, parseMailingList(o))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

// CreateMailingList 在指定域名下创建邮件列表。
func (a *Admin) CreateMailingList(ctx context.Context, address, description string, recipients []string) (MailingList, error) {
	at := strings.LastIndex(address, "@")
	if at <= 0 || at == len(address)-1 {
		return MailingList{}, fmt.Errorf("%w: invalid list address", ErrBadPayload)
	}
	local, domain := strings.ToLower(address[:at]), strings.ToLower(address[at+1:])
	did, err := a.domainID(ctx, domain)
	if err != nil {
		return MailingList{}, err
	}
	obj := map[string]any{
		"name":        local,
		"domainId":    did,
		"description": description,
		"aliases":     map[string]any{},
		"recipients":  recipientsSet(recipients),
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:MailingList/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"create":    map[string]any{"m0": obj},
		},
	})
	if err != nil {
		return MailingList{}, err
	}
	if msg := setResult("x:MailingList/set", res); msg != "" {
		return MailingList{}, fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	id := ""
	if created, ok := res["created"].(map[string]any); ok {
		if m, ok := created["m0"].(map[string]any); ok {
			id = str(m["id"])
		}
	}
	if id == "" {
		return MailingList{}, fmt.Errorf("%w: engine did not return mailing list id", ErrBadPayload)
	}
	return MailingList{ID: id, Address: strings.ToLower(address), Description: description, Recipients: recipients}, nil
}

// UpdateMailingList 修改列表说明与成员集合（成员以整体替换方式提交）。
func (a *Admin) UpdateMailingList(ctx context.Context, id, description string, recipients []string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MailingList/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"update": map[string]any{id: map[string]any{
				"description": description,
				"recipients":  recipientsSet(recipients),
			}},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:MailingList/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// DestroyMailingList 删除邮件列表。
func (a *Admin) DestroyMailingList(ctx context.Context, id string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MailingList/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"destroy":   []string{id},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:MailingList/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}
