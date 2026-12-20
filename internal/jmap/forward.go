package jmap

import (
	"context"
	"fmt"
)

// OffboardRuleName 是网关在目标账号下创建的离职转发规则名称，便于恢复时精确清理。
const OffboardRuleName = "Immutera Mail 离职转发"

// EnableForwardRule 在账号下创建“保留副本 + 转发给接手人”的收信规则。
// 若此前已有同名规则，会先清理，保证一个账号只有一条有效的交接转发规则。
func (a *Admin) EnableForwardRule(ctx context.Context, addr, target string, keepCopy bool) (string, error) {
	acctID, _, err := a.FindAccountID(ctx, addr)
	if err != nil {
		return "", err
	}
	if err := a.destroyOffboardRules(ctx, acctID); err != nil {
		return "", err
	}
	rule := map[string]any{
		"name":       OffboardRuleName,
		"isEnabled":  true,
		"position":   0,
		"conditions": map[string]any{"matchAll": map[string]any{}, "matchAny": map[string]any{}, "matchNone": map[string]any{}},
		"actions": map[string]any{
			"redirect": map[string]any{
				"addresses": map[string]any{target: true},
				"keepCopy":  keepCopy,
			},
		},
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:MailRule/set",
		args: map[string]any{
			"accountId": acctID,
			"create":    map[string]any{"r0": rule},
		},
	})
	if err != nil {
		return "", err
	}
	if msg := setResult("x:MailRule/set", res); msg != "" {
		return "", fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	id := ""
	if created, ok := res["created"].(map[string]any); ok {
		if r, ok := created["r0"].(map[string]any); ok {
			id = str(r["id"])
		}
	}
	if id == "" {
		return "", fmt.Errorf("%w: engine did not return rule id", ErrBadPayload)
	}
	return id, nil
}

// DeleteForwardRules 删除账号下由网关创建的离职转发规则。
func (a *Admin) DeleteForwardRules(ctx context.Context, addr string) error {
	acctID, _, err := a.FindAccountID(ctx, addr)
	if err != nil {
		return err
	}
	return a.destroyOffboardRules(ctx, acctID)
}

func (a *Admin) destroyOffboardRules(ctx context.Context, acctID string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MailRule/get",
		args: map[string]any{"accountId": acctID, "ids": nil},
	})
	if err != nil {
		return err
	}
	list, _ := res["list"].([]any)
	ids := make([]string, 0, 2)
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok || str(o["name"]) != OffboardRuleName {
			continue
		}
		if id := str(o["id"]); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, res2, err := a.call(ctx, methodCall{
		name: "x:MailRule/set",
		args: map[string]any{
			"accountId": acctID,
			"destroy":   ids,
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:MailRule/set", res2); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}
