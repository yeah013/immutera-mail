package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

func TestParseImportCSVChineseHeader(t *testing.T) {
	csvText := "\ufeff邮箱地址,姓名,部门,停用,别名,单日外发上限,单封收件人上限,密码\n" +
		"alice@example.com,爱丽丝,研发部,正常,sales@example.com|support@example.com,50,20,StrongPass-123!\n" +
		"bob,,市场部,停用,,,\n" +
		",空行地址,研发部,,,,\n"
	items, err := parseImportCSV(csvText, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("rows = %d; want 3", len(items))
	}
	a := items[0]
	if a.Address != "alice@example.com" || a.DisplayName == nil || *a.DisplayName != "爱丽丝" ||
		a.Department == nil || *a.Department != "研发部" || a.Disabled == nil || *a.Disabled ||
		a.DailySendLimit == nil || *a.DailySendLimit != 50 || a.MaxRecipients == nil || *a.MaxRecipients != 20 {
		t.Fatalf("first row mismatch: %+v", a)
	}
	if a.Aliases == nil || len(*a.Aliases) != 2 {
		t.Fatalf("aliases mismatch: %+v", a.Aliases)
	}
	b := items[1]
	if b.Disabled == nil || !*b.Disabled {
		t.Fatalf("bob disabled parse mismatch: %+v", b.Disabled)
	}
	if b.Password != "" {
		t.Fatalf("bob password should be empty")
	}
}

func TestParseImportCSVDefaultDomainAndErrors(t *testing.T) {
	items, err := parseImportCSV("address,display_name,department\ncharlie,Charlie,产品部\n", "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Address != "charlie@example.com" {
		t.Fatalf("default domain append failed: %+v", items)
	}
	if _, err := parseImportCSV("display_name\nfoo\n", ""); err == nil {
		t.Fatal("missing address column should error")
	}
	if _, err := parseImportCSV("email,disabled\na@example.com,maybe\n", ""); err == nil {
		t.Fatal("invalid bool should error")
	}
}

func TestSCIMUserDataAndPatch(t *testing.T) {
	reg := store.New(100)
	reg.SetDirectorySync(store.DirectorySync{DefaultDomain: "example.com"})
	s := &Server{registry: reg}
	m := map[string]any{
		"userName":    "alice",
		"displayName": "Alice Zhang",
		"externalId":  "ext-1",
		"active":      false,
		"emails":      []any{map[string]any{"value": "alice@example.com"}},
		"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User": map[string]any{"department": "研发部"},
	}
	in, err := s.scimUserDataFromAttrs(m, true)
	if err != nil {
		t.Fatal(err)
	}
	if in.Address != "alice@example.com" || in.DisplayName == nil || *in.DisplayName != "Alice Zhang" ||
		in.Department == nil || *in.Department != "研发部" || in.Disabled == nil || !*in.Disabled ||
		in.ExternalID == nil || *in.ExternalID != "ext-1" {
		t.Fatalf("scim user parse mismatch: %+v", in)
	}
	var patch dirUserData
	patch.Address = "alice@example.com"
	err = s.scimApplyUserPatch(&patch, []scimPatchOp{
		{Op: "replace", Path: "active", Value: true},
		{Op: "replace", Path: "displayName", Value: "Alice New"},
		{Op: "replace", Path: "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department", Value: ""},
		{Op: "replace", Path: "phoneNumbers", Value: []any{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if patch.Disabled == nil || *patch.Disabled || patch.DisplayName == nil || *patch.DisplayName != "Alice New" ||
		patch.Department == nil || *patch.Department != "" {
		t.Fatalf("scim patch mismatch: %+v", patch)
	}
}

func TestSCIMEqFilterAndSameOriginExemption(t *testing.T) {
	rec := httptest.NewRecorder()
	attr, val, has, ok := parseSCIMEqFilter(rec, `userName eq "alice@example.com"`)
	if !ok || !has || attr != "userName" || val != "alice@example.com" {
		t.Fatalf("eq filter mismatch: %q %q %v %v code=%d", attr, val, has, ok, rec.Code)
	}
	rec = httptest.NewRecorder()
	if _, _, _, ok := parseSCIMEqFilter(rec, `userName co "ali"`); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("co filter should be rejected, code=%d", rec.Code)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := sameOriginWrites(next)
	escaped := url.PathEscape("alice@example.com")
	req := httptest.NewRequest(http.MethodPost, "http://gw.local/scim/v2/Users/"+escaped, strings.NewReader("{}"))
	req.Header.Set("Origin", "https://idp.example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SCIM cross-origin POST should be exempt, got %d", rec.Code)
	}
}

func TestApplyDirectoryUserDryRun(t *testing.T) {
	reg := store.New(100)
	_, _ = reg.UpsertDomain(store.Domain{Name: "example.com", State: store.StateSynced})
	s := &Server{registry: reg}
	name := "测试用户"
	dept := "新部门"
	res := s.applyDirectoryUser(nil, "admin@example.com", "test", dirUserData{
		Address: "u@example.com", DisplayName: &name, Department: &dept,
	}, true)
	if res.failed() || res.Action != "create" || res.Status != "would_ok" {
		t.Fatalf("dry-run create mismatch: %+v", res)
	}
	if _, ok := reg.GetAccount("u@example.com"); ok {
		t.Fatal("dry-run must not create account")
	}
	if _, ok := reg.GetDepartment("新部门"); ok {
		t.Fatal("dry-run must not create department")
	}
	bad := s.applyDirectoryUser(nil, "admin@example.com", "test", dirUserData{
		Address: "u2@other.com",
	}, true)
	if !bad.failed() {
		t.Fatalf("unregistered domain should fail: %+v", bad)
	}
}
