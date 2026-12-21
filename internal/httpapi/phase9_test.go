package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
)

func newPhase9Server(t *testing.T) *Server {
	t.Helper()
	cfg := config.Config{
		Secret:     "phase9-test-secret",
		EngineUser: "root@platform.test",
		StateFile:  filepath.Join(t.TempDir(), "registry.json"),
		Version:    "1.4.0",
	}
	return New(cfg, "")
}

func doJSON(t *testing.T, fn func(http.ResponseWriter, *http.Request, string), actor, method, target string, body any, pathVals map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	for k, v := range pathVals {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	fn(rec, req, actor)
	return rec
}

func TestPhase9TenantLifecycleAndSessionInfo(t *testing.T) {
	s := newPhase9Server(t)
	const root = "root@platform.test"

	rec := doJSON(t, s.handleTenantCreate, root, http.MethodPost, "/api/v1/tenants", map[string]any{
		"name": "Acme 集团", "slug": "acme", "plan": "starter", "owner_email": "admin@acme.test",
		"primary_domain": "acme.test", "admin_email": "admin@acme.test", "admin_password": "StrongPass-123!",
		"admin_display_name": "Acme 管理员", "skip_engine": true,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tenant = %d %s", rec.Code, rec.Body.String())
	}
	tid := ""
	if v, ok := s.registry.GetTenant("acme"); ok {
		tid = v.ID
	} else {
		t.Fatalf("tenant not stored: %s", rec.Body.String())
	}
	if tid != "acme" {
		t.Fatalf("tenant id = %q", tid)
	}
	// 默认租户必须存在，遗留数据自动归入 default
	if _, ok := s.registry.GetTenant("default"); !ok {
		t.Fatal("default tenant missing")
	}
	acct, ok := s.registry.GetAccount("admin@acme.test")
	if !ok || acct.Role != "admin" || s.registry.TenantOfActor("admin@acme.test") != "acme" {
		t.Fatalf("tenant admin account mismatch: %+v", acct)
	}
	info := s.sessionInfo("admin@acme.test")
	if info["is_admin"] != true || info["is_super_admin"] != false || info["is_tenant_admin"] != true || info["tenant_id"] != "acme" {
		t.Fatalf("sessionInfo tenant admin = %+v", info)
	}
	superInfo := s.sessionInfo(root)
	if superInfo["is_super_admin"] != true || superInfo["is_admin"] != true {
		t.Fatalf("sessionInfo super = %+v", superInfo)
	}

	// 停用租户后：管理身份失效、租户状态为 suspended
	rec = doJSON(t, s.handleTenantPatch, root, http.MethodPatch, "/api/v1/tenants/acme", map[string]any{"status": "suspended"}, map[string]string{"id": "acme"})
	if rec.Code != http.StatusOK {
		t.Fatalf("suspend tenant = %d %s", rec.Code, rec.Body.String())
	}
	if s.canAdmin("admin@acme.test") || s.tenantActive("admin@acme.test") {
		t.Fatal("suspended tenant admin should lose admin scope and be inactive")
	}
	// 平台管理员不受租户停用影响
	if !s.canAdmin(root) || !s.tenantActive(root) {
		t.Fatal("platform admin must not be affected by tenant suspension")
	}
	rec = doJSON(t, s.handleTenantPatch, root, http.MethodPatch, "/api/v1/tenants/acme", map[string]any{"status": "active"}, map[string]string{"id": "acme"})
	if rec.Code != http.StatusOK {
		t.Fatalf("resume tenant = %d %s", rec.Code, rec.Body.String())
	}
	// 仍有域名/账号，禁止删除
	rec = doJSON(t, s.handleTenantDelete, root, http.MethodDelete, "/api/v1/tenants/acme", nil, map[string]string{"id": "acme"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "TENANT_IN_USE") {
		t.Fatalf("delete non-empty tenant = %d %s", rec.Code, rec.Body.String())
	}
	// 租户管理员不能调用平台级 API
	rec = doJSON(t, s.handleTenantList, "admin@acme.test", http.MethodGet, "/api/v1/tenants", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant admin list tenants = %d", rec.Code)
	}
}

func TestPhase9QuotaAndIsolation(t *testing.T) {
	s := newPhase9Server(t)
	const root = "root@platform.test"

	// starter 套餐：1 域名 / 5 账号 / 10 GiB
	rec := doJSON(t, s.handleTenantCreate, root, http.MethodPost, "/api/v1/tenants", map[string]any{
		"name": "Beta", "slug": "beta", "plan": "starter",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create beta = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := s.registerTenantDomain(httptest.NewRequest(http.MethodPost, "/", nil), root, "beta", "beta.test", "im", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.registerTenantDomain(httptest.NewRequest(http.MethodPost, "/", nil), root, "beta", "beta2.test", "im", true); err == nil {
		t.Fatal("second domain should exceed starter quota")
	}
	for i := 0; i < 5; i++ {
		in := accountCreateReq{Address: "u" + string(rune('a'+i)) + "@beta.test", Password: "StrongPass-123!", DisplayName: "U", QuotaBytes: 1 << 30}
		if _, err := s.registerTenantAccount(httptest.NewRequest(http.MethodPost, "/", nil), root, "beta", in, "", true); err != nil {
			t.Fatalf("account %d: %v", i, err)
		}
	}
	over := accountCreateReq{Address: "overflow@beta.test", Password: "StrongPass-123!", DisplayName: "Over", QuotaBytes: 1 << 30}
	if _, err := s.registerTenantAccount(httptest.NewRequest(http.MethodPost, "/", nil), root, "beta", over, "", true); err == nil {
		t.Fatal("sixth account should exceed starter quota")
	}

	// 第二个租户 + 跨租户访问隔离
	rec = doJSON(t, s.handleTenantCreate, root, http.MethodPost, "/api/v1/tenants", map[string]any{
		"name": "Gamma", "slug": "gamma", "plan": "business",
		"primary_domain": "gamma.test", "admin_email": "admin@gamma.test", "admin_password": "StrongPass-123!", "skip_engine": true,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create gamma = %d %s", rec.Code, rec.Body.String())
	}
	// 让 beta 也有一名管理员
	if _, err := s.registry.SetAccountRole("ua@beta.test", "admin"); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, s.handleDomainList, "ua@beta.test", http.MethodGet, "/api/v1/domains", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("beta domain list = %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Items) != 1 || list.Items[0]["name"] != "beta.test" {
		t.Fatalf("beta admin saw domains: %+v", list.Items)
	}
	// 修改 gamma 域名应被拒绝
	rec = doJSON(t, s.handleDomainPatch, "ua@beta.test", http.MethodPatch, "/api/v1/domains/gamma.test",
		map[string]any{"description": "hack"}, map[string]string{"name": "gamma.test"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant domain patch = %d %s", rec.Code, rec.Body.String())
	}
	// 普通成员（非管理员）不能管理共享邮箱
	if !s.canManageAddress("ua@beta.test", "ua@beta.test") {
		t.Fatal("tenant admin should manage own address")
	}
	if s.canManageAddress("ua@beta.test", "admin@gamma.test") {
		t.Fatal("tenant admin must not manage other tenant address")
	}
	// 平台管理员可见全部域名
	rec = doJSON(t, s.handleDomainList, root, http.MethodGet, "/api/v1/domains", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Items) != 2 {
		t.Fatalf("platform admin should see 2 domains, got %+v", list.Items)
	}
}

func TestPhase9TemplateSignaturePerTenant(t *testing.T) {
	s := newPhase9Server(t)
	const root = "root@platform.test"
	for _, slug := range []string{"t-one", "t-two"} {
		rec := doJSON(t, s.handleTenantCreate, root, http.MethodPost, "/api/v1/tenants", map[string]any{
			"name": slug, "slug": slug, "plan": "starter",
			"primary_domain": slug + ".test", "admin_email": "admin@" + slug + ".test",
			"admin_password": "StrongPass-123!", "skip_engine": true,
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s = %d %s", slug, rec.Code, rec.Body.String())
		}
	}
	rec := doJSON(t, s.handleTemplateCreate, "admin@t-one.test", http.MethodPost, "/api/v1/templates",
		map[string]any{"name": "报价单", "subject": "报价", "body": "正文"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("template create = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleTemplateList, "admin@t-two.test", http.MethodGet, "/api/v1/templates", nil, nil)
	if strings.Contains(rec.Body.String(), "报价单") {
		t.Fatalf("t-two should not see t-one template: %s", rec.Body.String())
	}
	rec = doJSON(t, s.handleSignatureSave, "admin@t-one.test", http.MethodPut, "/api/v1/signature",
		map[string]any{"enabled": true, "text": "T-ONE 签名"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("signature save = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, s.handleSignatureGet, "admin@t-two.test", http.MethodGet, "/api/v1/signature", nil, nil)
	if strings.Contains(rec.Body.String(), "T-ONE") {
		t.Fatalf("t-two saw t-one signature: %s", rec.Body.String())
	}
	rec = doJSON(t, s.handleSignatureGet, "admin@t-one.test", http.MethodGet, "/api/v1/signature", nil, nil)
	if !strings.Contains(rec.Body.String(), "T-ONE 签名") {
		t.Fatalf("t-one signature missing: %s", rec.Body.String())
	}
}
