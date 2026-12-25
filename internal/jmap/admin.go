// Package jmap 的管理侧封装：通过 JMAP（而非私有 REST）驱动引擎的域名与账号对象。
//
// 邮件引擎把配置与管理统一为 JMAP 对象，因此"管服务器"与"读邮件"
// 共用同一个 /jmap 端点、同一套鉴权与同一份错误语义。本文件只封装管理侧需要的最小集合。
package jmap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 管理侧可能出现的语义错误，供接口层映射状态码。
var (
	ErrConflict   = errors.New("jmap: object conflict")
	ErrRejected   = errors.New("jmap: engine rejected the request")
	ErrNoEngine   = errors.New("jmap: admin api not configured")
	ErrBadPayload = errors.New("jmap: unexpected payload")
)

// Admin 绑定引擎的 JMAP 端点与管理账号。
type Admin struct {
	Base      string
	AccountID string   // 管理对象所属的 accountId，由引擎会话给出
	Using     []string // 能力集：core + 引擎的管理能力
	User      string   // 引擎管理员账号（Basic 认证），为空时兼容旧的无认证调用
	Pass      string
	HTTP      *http.Client
}

// NewAdmin 构造管理客户端；base 为空表示未配置引擎，所有调用返回 ErrNoEngine。
// 可选传入 user/pass 作为引擎管理员凭据，用于访问需要鉴权的 x:* 管理对象。
func NewAdmin(base, accountID string, cred ...string) *Admin {
	a := &Admin{
		Base:      strings.TrimRight(base, "/"),
		AccountID: accountID,
		Using:     []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail", "urn:stalwart:jmap"},
		HTTP:      newHTTPClient(10 * time.Second),
	}
	if len(cred) >= 2 {
		a.User, a.Pass = cred[0], cred[1]
	}
	return a
}

type methodCall struct {
	name string
	args map[string]any
}

type response struct {
	MethodResponses []json.RawMessage `json:"methodResponses"`
}

// call 发送一次 JMAP 方法调用，返回方法名与结果体。
// 只接受"单方法单响应"的调用形态，避免把批量语义泄漏到上层。
func (a *Admin) call(ctx context.Context, m methodCall) (string, map[string]any, error) {
	if a.Base == "" {
		return "", nil, ErrNoEngine
	}
	body := map[string]any{
		"using":       a.Using,
		"methodCalls": [][]any{{m.name, m.args, "c0"}},
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Base+"/jmap/", bytes.NewReader(buf))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if a.User != "" {
		req.SetBasicAuth(a.User, a.Pass)
	}

	resp, err := a.HTTP.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return "", nil, fmt.Errorf("%w: admin credentials rejected", ErrRejected)
	case resp.StatusCode >= 500:
		return "", nil, fmt.Errorf("%w: engine returned %d", ErrUnreachable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return "", nil, fmt.Errorf("%w: engine returned %d", ErrRejected, resp.StatusCode)
	}

	var out response
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrBadPayload, err)
	}
	if len(out.MethodResponses) == 0 {
		return "", nil, fmt.Errorf("%w: empty methodResponses", ErrBadPayload)
	}
	var tuple []json.RawMessage
	if err := json.Unmarshal(out.MethodResponses[0], &tuple); err != nil || len(tuple) < 2 {
		return "", nil, fmt.Errorf("%w: malformed response tuple", ErrBadPayload)
	}
	var name string
	if err := json.Unmarshal(tuple[0], &name); err != nil {
		return "", nil, fmt.Errorf("%w: missing method name", ErrBadPayload)
	}
	var result map[string]any
	if err := json.Unmarshal(tuple[1], &result); err != nil {
		return "", nil, fmt.Errorf("%w: missing method result", ErrBadPayload)
	}
	if name == "error" || strings.HasSuffix(name, "/error") {
		return name, result, fmt.Errorf("%w: %v", ErrRejected, result["type"])
	}
	return name, result, nil
}

// setResult 从 /set 响应里取出失败原因；成功时返回空串。
func setResult(methodName string, result map[string]any) string {
	for _, key := range []string{"notCreated", "notUpdated", "notDestroyed"} {
		if v, ok := result[key].(map[string]any); ok && len(v) > 0 {
			for _, detail := range v {
				if d, ok := detail.(map[string]any); ok {
					if desc, ok := d["description"].(string); ok && desc != "" {
						return desc
					}
					if t, ok := d["type"].(string); ok && t != "" {
						return t
					}
				}
			}
			return "引擎拒绝了该操作"
		}
	}
	return ""
}

// ErrNotFoundOnEngine 表示引擎侧不存在该对象，与本地登记簿不一致。
var ErrNotFoundOnEngine = errors.New("jmap: object not found on engine")

// ---------- 域名 ----------

// CreateDomain 在引擎侧创建域名对象；若引擎里已存在同名域名则视为成功，
// 便于登记簿丢失后重新登记或同步重试时保持幂等。
func (a *Admin) CreateDomain(ctx context.Context, name string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:Domain/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"create":    map[string]any{"d0": map[string]any{"name": name}},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Domain/set", res); msg != "" {
		if _, qerr := a.domainID(ctx, name); qerr == nil {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// DestroyDomain 在引擎侧删除域名对象。
func (a *Admin) DestroyDomain(ctx context.Context, name string) error {
	id, err := a.domainID(ctx, name)
	if err != nil {
		return err
	}
	// 引擎创建域名时会自动生成两条 DkimSignature 并链接到 Domain；
	// 在 Stalwart 中这些对象会阻止 Domain 销毁（objectIsLinked），需先解除。
	_, sigRes, err := a.call(ctx, methodCall{
		name: "x:DkimSignature/get",
		args: map[string]any{"accountId": a.AccountID, "ids": nil},
	})
	if err != nil {
		return err
	}
	var sigIDs []string
	if list, ok := sigRes["list"].([]any); ok {
		for _, raw := range list {
			item, _ := raw.(map[string]any)
			if item == nil {
				continue
			}
			if did, _ := item["domainId"].(string); did == id {
				if sid, _ := item["id"].(string); sid != "" {
					sigIDs = append(sigIDs, sid)
				}
			}
		}
	}
	if len(sigIDs) > 0 {
		_, sigDel, err := a.call(ctx, methodCall{
			name: "x:DkimSignature/set",
			args: map[string]any{"accountId": a.AccountID, "destroy": sigIDs},
		})
		if err != nil {
			return err
		}
		if msg := setResult("x:DkimSignature/set", sigDel); msg != "" {
			return fmt.Errorf("%w: %s", ErrConflict, msg)
		}
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Domain/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"destroy":   []string{id},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Domain/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// UpdateDomain 修改域名对象（说明、全收地址、域名别名等）。
func (a *Admin) UpdateDomain(ctx context.Context, name string, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	id, err := a.domainID(ctx, name)
	if err != nil {
		return err
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Domain/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"update":    map[string]any{id: patch},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Domain/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// domainID 按名称解析引擎侧的域名对象 id。
func (a *Admin) domainID(ctx context.Context, name string) (string, error) {
	_, res, err := a.call(ctx, methodCall{
		name: "x:Domain/query",
		args: map[string]any{
			"accountId": a.AccountID,
			"filter":    map[string]any{"name": name},
		},
	})
	if err != nil {
		return "", err
	}
	ids, _ := res["ids"].([]any)
	if len(ids) == 0 {
		return "", fmt.Errorf("%w: domain %s not found on engine", ErrNotFoundOnEngine, name)
	}
	id, _ := ids[0].(string)
	if id == "" {
		return "", fmt.Errorf("%w: domain id is empty", ErrBadPayload)
	}
	return id, nil
}

// DKIMRecord 是引擎为域名生成的一条 DKIM DNS 记录。
type DKIMRecord struct {
	Selector  string
	PublicKey string
	KeyType   string // rsa | ed25519
}

// TXTValue 返回可直接填入 DNS 服务商的 TXT 记录值。
func (r DKIMRecord) TXTValue() string {
	return fmt.Sprintf("v=DKIM1; k=%s; h=sha256; p=%s", r.KeyType, r.PublicKey)
}

// DKIMRecords 从引擎读取指定域名当前生效的 DKIM 公钥（可能是 RSA、Ed25519 或多条轮换记录）。
func (a *Admin) DKIMRecords(ctx context.Context, domainName string) ([]DKIMRecord, error) {
	id, err := a.domainID(ctx, domainName)
	if err != nil {
		return nil, err
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:DkimSignature/get",
		args: map[string]any{"accountId": a.AccountID, "ids": nil},
	})
	if err != nil {
		return nil, err
	}
	list, _ := res["list"].([]any)
	out := make([]DKIMRecord, 0, 2)
	for _, raw := range list {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		did, _ := item["domainId"].(string)
		if did != id {
			continue
		}
		if item["selector"] == nil || item["publicKey"] == nil {
			continue
		}
		selector := strings.TrimSpace(fmt.Sprint(item["selector"]))
		pub := strings.TrimSpace(fmt.Sprint(item["publicKey"]))
		if selector == "" || selector == "<nil>" || pub == "" || pub == "<nil>" {
			continue
		}
		keyType := "ed25519"
		if strings.HasPrefix(pub, "MII") {
			keyType = "rsa"
		}
		out = append(out, DKIMRecord{Selector: selector, PublicKey: pub, KeyType: keyType})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Selector < out[j].Selector })
	return out, nil
}

// ---------- 账号 ----------

// FindAccountID 按完整邮箱地址解析引擎账号 id。
// 优先使用服务端过滤查询，避免账号规模增大后全量拉取超过 4MB 响应上限；引擎不支持时回退全量扫描。
func (a *Admin) FindAccountID(ctx context.Context, addr string) (string, map[string]any, error) {
	want := strings.ToLower(strings.TrimSpace(addr))
	_, qres, qerr := a.call(ctx, methodCall{
		name: "x:Account/query",
		args: map[string]any{
			"accountId": a.AccountID,
			"filter":    map[string]any{"emailAddress": want},
			"limit":     5,
		},
	})
	if qerr == nil {
		if rawIDs, ok := qres["ids"].([]any); ok && len(rawIDs) > 0 {
			ids := make([]string, 0, len(rawIDs))
			for _, v := range rawIDs {
				if id, ok := v.(string); ok && id != "" {
					ids = append(ids, id)
				}
			}
			if len(ids) > 0 {
				_, gres, gerr := a.call(ctx, methodCall{
					name: "x:Account/get",
					args: map[string]any{"accountId": a.AccountID, "ids": ids},
				})
				if gerr == nil {
					if id, obj, ok := matchAccount(gres, want); ok {
						return id, obj, nil
					}
				}
			}
		}
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Account/get",
		args: map[string]any{"accountId": a.AccountID, "ids": nil},
	})
	if err != nil {
		return "", nil, err
	}
	if id, obj, ok := matchAccount(res, want); ok {
		return id, obj, nil
	}
	return "", nil, fmt.Errorf("%w: account %s not found on engine", ErrNotFoundOnEngine, addr)
}

func matchAccount(res map[string]any, want string) (string, map[string]any, bool) {
	list, _ := res["list"].([]any)
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(str(o["emailAddress"]), want) {
			id := str(o["id"])
			if id == "" {
				return "", nil, false
			}
			return id, o, true
		}
	}
	return "", nil, false
}

// CreateAccount 在当前引擎版本（Stalwart 1.3）创建 User 类型邮箱账号。
// 账号的 name 只放 local part，域名通过 domainId 关联；列表字段按引擎的对象编码写入。
func (a *Admin) CreateAccount(ctx context.Context, addr, displayName, password string, quotaBytes int64) error {
	at := strings.LastIndex(addr, "@")
	if at <= 0 || at == len(addr)-1 {
		return fmt.Errorf("%w: invalid address", ErrBadPayload)
	}
	local, domain := strings.ToLower(addr[:at]), strings.ToLower(addr[at+1:])
	did, err := a.domainID(ctx, domain)
	if err != nil {
		return err
	}
	obj := map[string]any{
		"@type":       "User",
		"name":        local,
		"domainId":    did,
		"roles":       map[string]any{"@type": "User"},
		"permissions": map[string]any{"@type": "Inherit"},
		"credentials": map[string]any{
			"0": map[string]any{"@type": "Password", "secret": password},
		},
	}
	if displayName != "" {
		obj["description"] = displayName
	}
	if quotaBytes > 0 {
		obj["quotas"] = map[string]any{"maxDiskQuota": quotaBytes}
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Account/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"create":    map[string]any{"a0": obj},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Account/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// DestroyAccount 在引擎侧删除邮箱账号。
func (a *Admin) DestroyAccount(ctx context.Context, addr string) error {
	id, _, err := a.FindAccountID(ctx, addr)
	if err != nil {
		return err
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Account/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"destroy":   []string{id},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Account/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// UpdateAccount 以 JMAP patch 修改账号字段。
func (a *Admin) UpdateAccount(ctx context.Context, addr string, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	id, _, err := a.FindAccountID(ctx, addr)
	if err != nil {
		return err
	}
	_, res, err := a.call(ctx, methodCall{
		name: "x:Account/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"update":    map[string]any{id: patch},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:Account/set", res); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// SetAccountPassword 更新引擎账号的登录密码（credentials 下的 Password 凭据）。
// 共享邮箱客户端密码重置与管理员重置普通账号密码共用该方法。
func (a *Admin) SetAccountPassword(ctx context.Context, addr, password string) error {
	if strings.TrimSpace(password) == "" {
		return fmt.Errorf("%w: empty password", ErrBadPayload)
	}
	return a.UpdateAccount(ctx, addr, map[string]any{
		"credentials": map[string]any{
			"0": map[string]any{"@type": "Password", "secret": password},
		},
	})
}

// SetAccountAliases 整体替换账号别名列表；aliases 必须是完整的新列表（可为空）。
func (a *Admin) SetAccountAliases(ctx context.Context, addr string, aliases []string) error {
	obj := make(map[string]any, len(aliases))
	idx := 0
	for _, raw := range aliases {
		alias := strings.ToLower(strings.TrimSpace(raw))
		at := strings.LastIndex(alias, "@")
		if at <= 0 || at == len(alias)-1 {
			return fmt.Errorf("%w: invalid alias %q", ErrBadPayload, raw)
		}
		local, domain := alias[:at], alias[at+1:]
		did, err := a.domainID(ctx, domain)
		if err != nil {
			return err
		}
		obj[fmt.Sprintf("%d", idx)] = map[string]any{
			"name":     local,
			"domainId": did,
			"enable":   true,
		}
		idx++
	}
	return a.UpdateAccount(ctx, addr, map[string]any{"aliases": obj})
}
