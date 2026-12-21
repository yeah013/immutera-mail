package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

func TestBuildSieveScript(t *testing.T) {
	rules := []store.SieveRule{
		{ID: "1", Name: "客户询价", Enabled: true, Field: "subject", Contains: `询价 "VIP"`, MoveTo: "客户询价", Label: "重要", Star: true, MarkRead: true},
		{ID: "2", Name: "停用规则", Enabled: false, Field: "from", Contains: "noreply@example.com", MoveTo: "通知"},
		{ID: "3", Name: "转发", Enabled: true, Field: "to", Contains: "service@", ForwardTo: "ticket@example.com"},
	}
	script, enabled := buildSieveScript(rules)
	if enabled != 2 {
		t.Fatalf("enabled = %d, want 2", enabled)
	}
	for _, want := range []string{
		`require ["fileinto","imap4flags","mailbox","copy"];`,
		`header :contains "Subject" "询价 \"VIP\""`,
		`fileinto :create "客户询价";`,
		`addflag "label-` + hex.EncodeToString([]byte("重要")) + `";`,
		`addflag "\\Flagged";`,
		`addflag "\\Seen";`,
		`redirect :copy "ticket@example.com";`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q\n%s", want, script)
		}
	}
	if strings.Contains(script, "noreply@example.com") {
		t.Error("disabled rule must not compile into script")
	}
	if strings.Contains(script, "通知") {
		t.Error("disabled rule action leaked into script")
	}
}

func TestBuildSieveEmptyAndBody(t *testing.T) {
	script, enabled := buildSieveScript(nil)
	if enabled != 0 || strings.Contains(script, "require") {
		t.Fatalf("empty rules should not require capabilities: %q", script)
	}
	script, _ = buildSieveScript([]store.SieveRule{{Name: "b", Enabled: true, Field: "any", Contains: "发票", Label: "财务"}})
	if !strings.Contains(script, `require ["imap4flags","body"];`) || !strings.Contains(script, "anyof(") {
		t.Fatalf("unexpected any/body script: %s", script)
	}
}

func TestNormalizeSieveRules(t *testing.T) {
	if _, err := normalizeSieveRules([]store.SieveRule{{Name: "空动作", Field: "subject", Contains: "x", Enabled: true}}); err == nil {
		t.Fatal("expected action required error")
	}
	if _, err := normalizeSieveRules([]store.SieveRule{{Field: "bad", Contains: "x", MoveTo: "a"}}); err == nil {
		t.Fatal("expected field error")
	}
	if _, err := normalizeSieveRules([]store.SieveRule{
		{Field: "subject", Contains: "a", ForwardTo: "a@example.com"},
		{Field: "subject", Contains: "b", ForwardTo: "b@example.com"},
	}); err == nil {
		t.Fatal("expected one-redirect limit error")
	}
	got, err := normalizeSieveRules([]store.SieveRule{{Field: "from", Contains: "x", Star: true}})
	if err != nil || got[0].Name == "" || got[0].ID == "" {
		t.Fatalf("expected defaults filled: %+v err=%v", got, err)
	}
	if _, err := normalizeSieveRules([]store.SieveRule{{Field: "subject", Contains: "line\nbreak", Star: true}}); err == nil {
		t.Fatal("expected newline rejection")
	}
}

func TestWebhookSignature(t *testing.T) {
	secret, ts, body := "whsec_test", "1766300000", []byte(`{"event":"message.received"}`)
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(ts + "."))
	h.Write(body)
	want := "sha256=" + hex.EncodeToString(h.Sum(nil))
	if got := webhookSignature(secret, ts, body); got != want {
		t.Fatalf("signature = %s, want %s", got, want)
	}
}

func TestValidateWebhookURL(t *testing.T) {
	if _, err := validateWebhookURL("https://hooks.example.com/a?x=1"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "ftp://x", "javascript:alert(1)", "https://", "https://127.0.0.1/hook", "https://169.254.169.254/latest", "https://10.0.0.8/hook", "http://hooks.example.com/a"} {
		if _, err := validateWebhookURL(bad); err == nil {
			t.Errorf("expected invalid url: %q", bad)
		}
	}
}

func TestValidateTemplate(t *testing.T) {
	in := templateReq{Name: "  报价  ", Subject: " 主题 ", Body: "正文"}
	if msg := validateTemplate(&in); msg != "" || in.Name != "报价" || in.Subject != "主题" {
		t.Fatalf("unexpected: %q %+v", msg, in)
	}
	bad := templateReq{Name: "", Body: "x"}
	if msg := validateTemplate(&bad); msg == "" {
		t.Fatal("expected name required")
	}
}
