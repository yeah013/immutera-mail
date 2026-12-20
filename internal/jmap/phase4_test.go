package jmap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type recordedCall struct {
	method string
	args   map[string]any
}

func TestPhase4AdminPayloads(t *testing.T) {
	var mu sync.Mutex
	var calls []recordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var method string
		_ = json.Unmarshal(body.MethodCalls[0][0], &method)
		var args map[string]any
		_ = json.Unmarshal(body.MethodCalls[0][1], &args)
		mu.Lock()
		calls = append(calls, recordedCall{method: method, args: args})
		mu.Unlock()
		var result string
		switch method {
		case "x:Domain/query":
			result = `{"accountId":"b","ids":["d1"],"queryState":"q"}`
		case "x:Account/get":
			result = `{"accountId":"b","list":[{"id":"a1","emailAddress":"alice@example.com"}],"notFound":[]}`
		case "x:MailRule/get":
			result = `{"accountId":"a1","list":[],"notFound":[]}`
		case "x:MailRule/set":
			result = `{"accountId":"a1","created":{"r0":{"id":"r1"}}}`
		case "x:MtaOutboundThrottle/get":
			result = `{"accountId":"b","list":[],"notFound":[]}`
		case "x:MtaOutboundThrottle/set":
			result = `{"accountId":"b","created":{"t0":{"id":"t1"}}}`
		case "x:MailingList/set":
			result = `{"accountId":"b","created":{"m0":{"id":"m1"}}}`
		case "x:Account/set", "x:Domain/set":
			result = `{"accountId":"b","updated":{"ok":null}}`
		default:
			result = `{}`
		}
		_, _ = w.Write([]byte(`{"methodResponses":[["` + method + `",` + result + `,"c0"]]}`))
	}))
	defer srv.Close()

	a := NewAdmin(srv.URL, "b", "admin@example.com", "secret")
	ctx := context.Background()
	if err := a.CreateAccount(ctx, "alice@example.com", "Alice", "Passw0rd!123", 2048); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := a.SetAccountAliases(ctx, "alice@example.com", []string{"sales@example.com"}); err != nil {
		t.Fatalf("SetAccountAliases: %v", err)
	}
	if _, err := a.CreateMailingList(ctx, "all@example.com", "全员", []string{"alice@example.com"}); err != nil {
		t.Fatalf("CreateMailingList: %v", err)
	}
	if _, err := a.EnableForwardRule(ctx, "alice@example.com", "bob@example.com", true); err != nil {
		t.Fatalf("EnableForwardRule: %v", err)
	}
	if err := a.SyncAccountThrottle(ctx, "alice@example.com", 200); err != nil {
		t.Fatalf("SyncAccountThrottle: %v", err)
	}

	find := func(method string) map[string]any {
		for _, c := range calls {
			if c.method == method {
				return c.args
			}
		}
		t.Fatalf("no call to %s", method)
		return nil
	}
	// 账号创建：local part + domainId + credentials map + @type User
	accCreate := find("x:Account/set")
	create := accCreate["create"].(map[string]any)["a0"].(map[string]any)
	if create["@type"] != "User" || create["name"] != "alice" || create["domainId"] != "d1" {
		t.Fatalf("create account payload = %#v", create)
	}
	creds := create["credentials"].(map[string]any)["0"].(map[string]any)
	if creds["@type"] != "Password" || creds["secret"] != "Passw0rd!123" {
		t.Fatalf("credentials payload = %#v", creds)
	}
	// 邮件列表 recipients 使用集合对象编码
	var listCreate map[string]any
	for _, c := range calls {
		if c.method == "x:MailingList/set" {
			listCreate = c.args
		}
	}
	ml := listCreate["create"].(map[string]any)["m0"].(map[string]any)
	if ml["recipients"].(map[string]any)["alice@example.com"] != true {
		t.Fatalf("mailing list recipients = %#v", ml["recipients"])
	}
	// 转发规则：收件人集合对象编码 + 保留副本
	var ruleSet map[string]any
	for _, c := range calls {
		if c.method == "x:MailRule/set" {
			ruleSet = c.args
		}
	}
	rule := ruleSet["create"].(map[string]any)["r0"].(map[string]any)
	redirect := rule["actions"].(map[string]any)["redirect"].(map[string]any)
	if redirect["keepCopy"] != true || redirect["addresses"].(map[string]any)["bob@example.com"] != true {
		t.Fatalf("forward rule payload = %#v", rule)
	}
	// 外发限速：key=sender，match 限定发件人，24h 毫秒
	var thrSet map[string]any
	for _, c := range calls {
		if c.method == "x:MtaOutboundThrottle/set" {
			thrSet = c.args
		}
	}
	thr := thrSet["create"].(map[string]any)["t0"].(map[string]any)
	if thr["key"].(map[string]any)["sender"] != true || !strings.Contains(thr["match"].(map[string]any)["else"].(string), "alice@example.com") {
		t.Fatalf("throttle payload = %#v", thr)
	}
	rate := thr["rate"].(map[string]any)
	if rate["count"].(float64) != 200 || rate["period"].(float64) != 86400000 {
		t.Fatalf("throttle rate = %#v", rate)
	}
}
