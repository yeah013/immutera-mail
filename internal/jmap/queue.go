// 队列投递管理：通过 Stalwart 的 x:QueuedMessage 与 x:Action 对象查看、
// 重排、取消排队邮件，以及暂停/恢复 MTA 投递。
// 队列只在引擎内存/存储中由 MTA 自己维护，本文件只做只读查询与有限控制。

package jmap

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// QueueRecipient 是队列里单个收件人的投递状态。
type QueueRecipient struct {
	Address          string   `json:"address"`
	QueueName        string   `json:"queue_name,omitempty"`
	Status           string   `json:"status"` // scheduled / temporary_failure / permanent_failure / completed
	RetryCount       int      `json:"retry_count"`
	RetryDue         string   `json:"retry_due,omitempty"`
	Flags            []string `json:"flags,omitempty"`
	Error            string   `json:"error,omitempty"`
	ErrorType        string   `json:"error_type,omitempty"`
	ErrorCommand     string   `json:"error_command,omitempty"`
	ResponseCode     int      `json:"response_code,omitempty"`
	ResponseMessage  string   `json:"response_message,omitempty"`
	ResponseHostname string   `json:"response_hostname,omitempty"`
	ResponseEnhanced string   `json:"response_enhanced,omitempty"`
}

// QueuedMessage 是一封仍在队列中等待投递的邮件。
type QueuedMessage struct {
	ID         string           `json:"id"`
	ReturnPath string           `json:"return_path"`
	CreatedAt  string           `json:"created_at"`
	NextRetry  string           `json:"next_retry,omitempty"`
	Size       int64            `json:"size"`
	Priority   int              `json:"priority"`
	Flags      []string         `json:"flags,omitempty"`
	Recipients []QueueRecipient `json:"recipients"`
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

func stringSet(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func statusType(v any) string {
	m := asMap(v)
	if m == nil {
		return "scheduled"
	}
	switch t := asString(m["@type"]); t {
	case "Scheduled":
		return "scheduled"
	case "Completed":
		return "completed"
	case "TemporaryFailure":
		return "temporary_failure"
	case "PermanentFailure":
		return "permanent_failure"
	default:
		return strings.ToLower(t)
	}
}

func parseQueuedRecipient(addr string, raw any) QueueRecipient {
	m := asMap(raw)
	// RecipientStatus 是带 @type 的联合类型，TemporaryFailure / PermanentFailure
	// 的 responseCode、errorMessage 等字段与 @type 同层放在 status 对象里。
	st := asMap(m["status"])
	field := func(key string) any {
		if v, ok := st[key]; ok {
			return v
		}
		return m[key]
	}
	r := QueueRecipient{
		Address:          addr,
		QueueName:        asString(m["queueName"]),
		Status:           statusType(m["status"]),
		RetryCount:       asInt(m["retryCount"]),
		RetryDue:         asString(m["retryDue"]),
		Flags:            stringSet(m["flags"]),
		ErrorType:        asString(field("errorType")),
		ErrorCommand:     asString(field("errorCommand")),
		ResponseHostname: asString(field("responseHostname")),
		ResponseCode:     asInt(field("responseCode")),
		ResponseMessage:  asString(field("responseMessage")),
		ResponseEnhanced: asString(field("responseEnhanced")),
	}
	errMsg := asString(field("errorMessage"))
	if errMsg == "" {
		errMsg = asString(field("error"))
	}
	if errMsg == "" {
		errMsg = r.ResponseMessage
	}
	if errMsg != "" && r.ResponseCode > 0 && !strings.Contains(errMsg, fmt.Sprintf("%d", r.ResponseCode)) {
		errMsg = fmt.Sprintf("%d %s", r.ResponseCode, errMsg)
	}
	r.Error = errMsg
	return r
}

func parseQueuedMessage(m map[string]any) QueuedMessage {
	q := QueuedMessage{
		ID:         asString(m["id"]),
		ReturnPath: asString(m["returnPath"]),
		CreatedAt:  asString(m["createdAt"]),
		NextRetry:  asString(m["nextRetry"]),
		Size:       asInt64(m["size"]),
		Priority:   asInt(m["priority"]),
		Flags:      stringSet(m["flags"]),
		Recipients: make([]QueueRecipient, 0),
	}
	if recips := asMap(m["recipients"]); recips != nil {
		addrs := make([]string, 0, len(recips))
		for addr := range recips {
			addrs = append(addrs, addr)
		}
		sort.Strings(addrs)
		for _, addr := range addrs {
			q.Recipients = append(q.Recipients, parseQueuedRecipient(addr, recips[addr]))
		}
	}
	return q
}

// ListQueued 查询队列中的邮件，filter 非空时按引擎支持的 text 条件检索
// （匹配发件人、收件人与主题/消息文本）。
func (a *Admin) ListQueued(ctx context.Context, filter string) ([]QueuedMessage, error) {
	args := map[string]any{"accountId": a.AccountID}
	if f := strings.TrimSpace(filter); f != "" {
		args["filter"] = map[string]any{"text": f}
	}
	_, res, err := a.call(ctx, methodCall{name: "x:QueuedMessage/query", args: args})
	if err != nil {
		return nil, err
	}
	rawIDs, _ := res["ids"].([]any)
	ids := make([]string, 0, len(rawIDs))
	for _, v := range rawIDs {
		if s, ok := v.(string); ok && s != "" {
			ids = append(ids, s)
		}
	}
	out := make([]QueuedMessage, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	_, res, err = a.call(ctx, methodCall{
		name: "x:QueuedMessage/get",
		args: map[string]any{"accountId": a.AccountID, "ids": ids},
	})
	if err != nil {
		return nil, err
	}
	list, _ := res["list"].([]any)
	for _, item := range list {
		if m := asMap(item); m != nil {
			out = append(out, parseQueuedMessage(m))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}

func (a *Admin) getQueued(ctx context.Context, id string) (*QueuedMessage, error) {
	_, res, err := a.call(ctx, methodCall{
		name: "x:QueuedMessage/get",
		args: map[string]any{"accountId": a.AccountID, "ids": []string{id}},
	})
	if err != nil {
		return nil, err
	}
	list, _ := res["list"].([]any)
	if len(list) == 0 {
		return nil, fmt.Errorf("%w: queued message %s", ErrNotFoundOnEngine, id)
	}
	m := asMap(list[0])
	if m == nil {
		return nil, fmt.Errorf("%w: malformed queued message", ErrBadPayload)
	}
	q := parseQueuedMessage(m)
	return &q, nil
}

// RetryQueued 立即重试收件人。永久失败的收件人按引擎要求分两步：
// 先把状态恢复为 Scheduled，再单独把 nextRetry 设为当前时间。
func (a *Admin) RetryQueued(ctx context.Context, id string) error {
	q, err := a.getQueued(ctx, id)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	reset := map[string]any{}
	for _, r := range q.Recipients {
		if r.Status == "permanent_failure" && r.Address != "" {
			reset["recipients/"+r.Address+"/status"] = map[string]any{"@type": "Scheduled"}
		}
	}
	if len(reset) > 0 {
		_, res, err := a.call(ctx, methodCall{
			name: "x:QueuedMessage/set",
			args: map[string]any{"accountId": a.AccountID, "update": map[string]any{id: reset}},
		})
		if err != nil {
			return err
		}
		if msg := setResult("x:QueuedMessage/set", res); msg != "" {
			return fmt.Errorf("%w: %s", ErrConflict, msg)
		}
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:QueuedMessage/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"update":    map[string]any{id: map[string]any{"nextRetry": now}},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:QueuedMessage/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// DestroyQueued 取消整封排队邮件（所有收件人）。
func (a *Admin) DestroyQueued(ctx context.Context, id string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:QueuedMessage/set",
		args: map[string]any{"accountId": a.AccountID, "destroy": []string{id}},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:QueuedMessage/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// QueueAction 触发 MTA 队列动作：PauseMtaQueue 或 ResumeMtaQueue。
// 该动作作用于集群全部节点；暂停状态只保存在节点内存中，节点重启后恢复投递。
func (a *Admin) QueueAction(ctx context.Context, action string) error {
	if action != "PauseMtaQueue" && action != "ResumeMtaQueue" {
		return fmt.Errorf("%w: unsupported action %s", ErrRejected, action)
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Action/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"create":    map[string]any{"a0": map[string]any{"@type": action}},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Action/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}
