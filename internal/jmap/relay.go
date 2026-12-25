// 外发中继管理：读写 Stalwart 的 MtaRoute（Relay 变体）与 MtaOutboundStrategy，
// 让管理员在控制面里配置自有域名发件人的 SMTP 中继，而不必手动改引擎配置。

package jmap

import (
	"context"
	"fmt"
	"strings"
)

// RelayConfig 是返回给前端的脱敏中继配置，绝不包含明文密码。
type RelayConfig struct {
	RouteID     string `json:"route_id,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Encryption  string `json:"encryption"` // ssl（implicitTls=true）或 starttls（implicitTls=false）
	Username    string `json:"username"`
	PasswordSet bool   `json:"password_set"`
	IsDefault   bool   `json:"is_default"`
}

// RelayInput 是保存中继配置的入参；Password 为空表示保持引擎中已有密码不变。
type RelayInput struct {
	RouteID     string
	Host        string
	Port        int
	Encryption  string
	Username    string
	Password    string
	Description string
	MakeDefault bool
}

const strategySingletonID = "singleton"

func trimQuotes(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "'")
	s = strings.Trim(s, `"`)
	return s
}

func relayNameFromRoute(m map[string]any) string {
	if name := asString(m["name"]); name != "" {
		return name
	}
	return asString(m["id"])
}

// listRelayRoutes 返回引擎里的全部 Relay 类型路由。
func (a *Admin) listRelayRoutes(ctx context.Context) ([]map[string]any, error) {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MtaRoute/get",
		args: map[string]any{"accountId": a.AccountID, "ids": nil},
	})
	if err != nil {
		return nil, err
	}
	list, _ := res["list"].([]any)
	out := make([]map[string]any, 0)
	for _, item := range list {
		m := asMap(item)
		if m == nil || asString(m["@type"]) != "Relay" {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// defaultRelayName 读取外发策略 route.else，得到当前默认中继路由名（无则空串）。
func (a *Admin) defaultRelayName(ctx context.Context) (string, error) {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MtaOutboundStrategy/get",
		args: map[string]any{"accountId": a.AccountID, "ids": []string{strategySingletonID}},
	})
	if err != nil {
		return "", err
	}
	list, _ := res["list"].([]any)
	if len(list) == 0 {
		return "", nil
	}
	m := asMap(list[0])
	route := asMap(m["route"])
	return trimQuotes(asString(route["else"])), nil
}

func findRelay(routes []map[string]any, byID, byName string) map[string]any {
	for _, r := range routes {
		if byID != "" && asString(r["id"]) == byID {
			return r
		}
	}
	for _, r := range routes {
		if byName != "" && relayNameFromRoute(r) == byName {
			return r
		}
	}
	return nil
}

// GetRelay 读取当前默认中继配置；没有 Relay 路由时返回带默认端口的空配置。
func (a *Admin) GetRelay(ctx context.Context) (*RelayConfig, error) {
	routes, err := a.listRelayRoutes(ctx)
	if err != nil {
		return nil, err
	}
	defaultName, err := a.defaultRelayName(ctx)
	if err != nil {
		return nil, err
	}
	target := findRelay(routes, "", defaultName)
	if target == nil && len(routes) > 0 {
		target = routes[0]
	}
	if target == nil {
		return &RelayConfig{Port: 465, Encryption: "ssl"}, nil
	}
	cfg := &RelayConfig{
		RouteID:     asString(target["id"]),
		Name:        relayNameFromRoute(target),
		Description: asString(target["description"]),
		Host:        asString(target["host"]),
		Port:        asInt(target["port"]),
		Encryption:  "starttls",
		IsDefault:   defaultName != "" && relayNameFromRoute(target) == defaultName,
	}
	if implicit, _ := target["implicitTls"].(bool); implicit {
		cfg.Encryption = "ssl"
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if auth := asMap(target["auth"]); auth != nil {
		cfg.Username = asString(auth["username"])
		if secret := asMap(auth["secret"]); secret != nil {
			cfg.PasswordSet = asString(secret["secret"]) != "" || asString(secret["variableName"]) != "" || asString(secret["filePath"]) != ""
		}
	}
	return cfg, nil
}

// SaveRelay 新建或更新 Relay 路由；MakeDefault 为 true 时同时把默认外发策略指向它。
func (a *Admin) SaveRelay(ctx context.Context, in RelayInput) (*RelayConfig, error) {
	host := strings.TrimSpace(in.Host)
	user := strings.TrimSpace(in.Username)
	if host == "" || in.Port < 1 || in.Port > 65535 || user == "" {
		return nil, fmt.Errorf("%w: invalid relay host/port/username", ErrRejected)
	}
	if in.Encryption != "ssl" && in.Encryption != "starttls" {
		return nil, fmt.Errorf("%w: unsupported relay encryption", ErrRejected)
	}

	routes, err := a.listRelayRoutes(ctx)
	if err != nil {
		return nil, err
	}
	defaultName, err := a.defaultRelayName(ctx)
	if err != nil {
		return nil, err
	}
	existing := findRelay(routes, strings.TrimSpace(in.RouteID), defaultName)
	if existing == nil && in.RouteID == "" && len(routes) > 0 {
		existing = routes[0]
	}
	existingID := ""
	if existing != nil {
		existingID = asString(existing["id"])
	}

	buildObj := func(forCreate bool) map[string]any {
		obj := map[string]any{
			"host":              host,
			"port":              in.Port,
			"protocol":          "smtp",
			"allowInvalidCerts": false,
			"implicitTls":       in.Encryption == "ssl",
			"tlsSettings":       map[string]any{"@type": "Default"},
		}
		if forCreate {
			obj["@type"] = "Relay"
			// name 在引擎侧是只读字段；新建时尝试带一个默认名，失败时由引擎自行命名。
		}
		if d := strings.TrimSpace(in.Description); d != "" {
			obj["description"] = d
		} else if !forCreate {
			obj["description"] = nil
		}
		if in.Password != "" {
			obj["auth"] = map[string]any{
				"@type":    "Basic",
				"username": user,
				"secret":   map[string]any{"@type": "Value", "secret": in.Password},
			}
		}
		return obj
	}

	var relayID, relayName string
	if existingID != "" {
		relayID = existingID
		upd := buildObj(false)
		if in.Password == "" {
			// 仅改用户名、不重填密码：用补丁路径更新 auth.username，保留引擎里的既有 secret。
			upd["auth/username"] = user
		}
		_, res, err := a.call(ctx, methodCall{
			name: "x:MtaRoute/set",
			args: map[string]any{
				"accountId": a.AccountID,
				"update":    map[string]any{existingID: upd},
			},
		})
		if err != nil {
			return nil, err
		}
		if msg := setResult("x:MtaRoute/set", res); msg != "" {
			return nil, fmt.Errorf("%w: %s", ErrConflict, msg)
		}
		relayName = relayNameFromRoute(existing)
	} else {
		create := buildObj(true)
		_, res, err := a.call(ctx, methodCall{
			name: "x:MtaRoute/set",
			args: map[string]any{
				"accountId": a.AccountID,
				"create":    map[string]any{"r0": create},
			},
		})
		if err != nil {
			return nil, err
		}
		if msg := setResult("x:MtaRoute/set", res); msg != "" {
			return nil, fmt.Errorf("%w: %s", ErrConflict, msg)
		}
		if created := asMap(res["created"]); created != nil {
			relayID = asString(asMap(created["r0"])["id"])
		}
		// 回读分配到的路由名（引擎可能为新建路由生成名称）。
		routes, err = a.listRelayRoutes(ctx)
		if err != nil {
			return nil, err
		}
		if found := findRelay(routes, relayID, ""); found != nil {
			relayName = relayNameFromRoute(found)
		}
		if relayName == "" {
			return nil, fmt.Errorf("%w: relay route created but name not found", ErrBadPayload)
		}
	}

	if in.MakeDefault {
		if relayName == "" {
			relayName = relayNameFromRoute(existing)
		}
		if err := a.setDefaultRelay(ctx, relayName); err != nil {
			return nil, err
		}
	}
	return a.GetRelay(ctx)
}

// setDefaultRelay 把 MtaOutboundStrategy.route.else 指向指定中继路由。
// 其余字段（连接、调度、TLS 策略等）保持引擎当前值不变。
func (a *Admin) setDefaultRelay(ctx context.Context, name string) error {
	_, res, err := a.call(ctx, methodCall{
		name: "x:MtaOutboundStrategy/get",
		args: map[string]any{"accountId": a.AccountID, "ids": []string{strategySingletonID}},
	})
	if err != nil {
		return err
	}
	list, _ := res["list"].([]any)
	if len(list) == 0 {
		return fmt.Errorf("%w: outbound strategy singleton missing", ErrBadPayload)
	}
	m := asMap(list[0])
	route := asMap(m["route"])
	if route == nil {
		return fmt.Errorf("%w: outbound strategy route missing", ErrBadPayload)
	}
	patch := map[string]any{"route/else": "'" + name + "'"}
	_, res, err = a.call(ctx, methodCall{
		name: "x:MtaOutboundStrategy/set",
		args: map[string]any{
			"accountId": a.AccountID,
			"update":    map[string]any{strategySingletonID: patch},
		},
	})
	if err != nil {
		return err
	}
	if msg := setResult("x:MtaOutboundStrategy/set", res); msg != "" {
		// 退回到整体替换 route 对象的方式，兼容不支持嵌套指针补丁的引擎版本。
		routeCopy := map[string]any{}
		for k, v := range route {
			routeCopy[k] = v
		}
		routeCopy["else"] = "'" + name + "'"
		_, res2, err := a.call(ctx, methodCall{
			name: "x:MtaOutboundStrategy/set",
			args: map[string]any{
				"accountId": a.AccountID,
				"update":    map[string]any{strategySingletonID: map[string]any{"route": routeCopy}},
			},
		})
		if err != nil {
			return err
		}
		if msg2 := setResult("x:MtaOutboundStrategy/set", res2); msg2 != "" {
			return fmt.Errorf("%w: %s", ErrConflict, msg2)
		}
	}
	return nil
}
