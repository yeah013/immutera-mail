package jmap

import (
	"context"
	"fmt"
	"strings"
)

const accountThrottlePrefix = "Immutera 账号日限额 · "
const dayMillis = 24 * 60 * 60 * 1000

// SyncAccountThrottle 按账号同步引擎的外发限速规则（MtaOutboundThrottle）。
// 规则 key=sender、match 限定为指定发件人，因此每个账号独立计数；
// dailyLimit<=0 时删除该账号的规则。引擎超限时会把投递延迟到下一周期，不会丢信。
func (a *Admin) SyncAccountThrottle(ctx context.Context, addr string, dailyLimit int) error {
	addr = strings.ToLower(strings.TrimSpace(addr))
	if strings.Contains(addr, "'") {
		return fmt.Errorf("%w: 账号地址包含不支持的字符", ErrBadPayload)
	}
	desc := accountThrottlePrefix + addr
	_, res, err := a.call(ctx, methodCall{
		name: "x:MtaOutboundThrottle/get",
		args: map[string]any{"accountId": a.AccountID, "ids": nil},
	})
	if err != nil {
		return err
	}
	list, _ := res["list"].([]any)
	ids := make([]string, 0, 2)
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if str(o["description"]) == desc {
			if id := str(o["id"]); id != "" {
				ids = append(ids, id)
			}
		}
	}
	if dailyLimit <= 0 {
		if len(ids) == 0 {
			return nil
		}
		return a.destroyThrottles(ctx, ids)
	}
	rule := map[string]any{
		"enable":      true,
		"description": desc,
		"key":         map[string]any{"sender": true},
		"match":       map[string]any{"else": fmt.Sprintf("sender == '%s'", addr)},
		"rate":        map[string]any{"count": dailyLimit, "period": dayMillis},
	}
	if len(ids) > 0 {
		_, res2, err := a.call(ctx, methodCall{
			name: "x:MtaOutboundThrottle/set",
			args: map[string]any{
				"accountId": a.AccountID,
				"update":    map[string]any{ids[0]: rule},
			},
		})
		if err != nil {
			return err
		}
		if msg := setResult("x:MtaOutboundThrottle/set", res2); msg != "" {
			return fmt.Errorf("%w: %s", ErrConflict, msg)
		}
		if len(ids) > 1 {
			return a.destroyThrottles(ctx, ids[1:])
		}
		return nil
	}
	_, res2, err := a.call(ctx, methodCall{
		name: "x:MtaOutboundThrottle/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"create":    map[string]any{"t0": rule},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:MtaOutboundThrottle/set", res2); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

func (a *Admin) destroyThrottles(ctx context.Context, ids []string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MtaOutboundThrottle/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"destroy":   ids,
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:MtaOutboundThrottle/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}
