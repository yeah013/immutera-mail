package store

import (
	"path/filepath"
	"testing"
)

func TestSharedMailboxLimitsAndDirectoryPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := New(100, path)
	_, _ = r.UpsertDomain(Domain{Name: "example.com", State: StateSynced})
	if _, err := r.UpsertSharedMailbox(SharedMailbox{
		Address: "sales@example.com", DisplayName: "销售", Secret: "enc1",
		QuotaBytes: 10 << 30, DailySendLimit: 300, MaxRecipients: 20,
	}); err != nil {
		t.Fatal(err)
	}
	// 更新配额与限额
	got, err := r.UpsertSharedMailbox(SharedMailbox{
		Address: "sales@example.com", DisplayName: "销售二组", Secret: "",
		QuotaBytes: 20 << 30, DailySendLimit: 0, MaxRecipients: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Secret != "enc1" {
		t.Fatalf("未传 Secret 时不应清空密文: %+v", got)
	}
	if got.QuotaBytes != 20<<30 || got.DailySendLimit != 0 || got.MaxRecipients != 50 {
		t.Fatalf("共享邮箱配额/限额更新未生效: %+v", got)
	}
	// SCIM 配置持久化
	cfg := r.SetDirectorySync(DirectorySync{Enabled: true, TokenHash: "abc123", TokenHint: "abc123", DefaultDomain: "example.com"})
	if !cfg.Enabled || cfg.TokenHash != "abc123" || cfg.DefaultDomain != "example.com" {
		t.Fatalf("SCIM 配置未保存: %+v", cfg)
	}
	r.RecordDirectorySync("scim:user.create", "alice@example.com")
	// 外部标识与部门持久化
	_, _ = r.UpsertDepartment(Department{Name: "研发部", GroupAddress: "dev@example.com", ExternalID: "ext-dept-1"})
	_, _ = r.UpsertAccount(Account{Address: "alice@example.com", Department: "研发部", ExternalID: "ext-user-1", State: StateSynced})

	r2 := New(100, path)
	m, ok := r2.GetSharedMailbox("sales@example.com")
	if !ok || m.QuotaBytes != 20<<30 || m.DailySendLimit != 0 || m.MaxRecipients != 50 || m.Secret != "enc1" {
		t.Fatalf("共享邮箱限额未持久化: %+v", m)
	}
	c := r2.GetDirectorySync()
	if !c.Enabled || c.TokenHash != "abc123" || c.DefaultDomain != "example.com" || c.LastSyncTarget == "" {
		t.Fatalf("SCIM 配置未持久化: %+v", c)
	}
	d, ok := r2.GetDepartment("研发部")
	if !ok || d.ExternalID != "ext-dept-1" {
		t.Fatalf("部门外部标识未持久化: %+v", d)
	}
	a, ok := r2.GetAccount("alice@example.com")
	if !ok || a.ExternalID != "ext-user-1" || a.Department != "研发部" {
		t.Fatalf("账号外部标识未持久化: %+v", a)
	}
}
