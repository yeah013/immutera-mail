package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegistryPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "registry.json")
	r := New(10, path)
	if _, err := r.UpsertDomain(Domain{Name: "example.com", DKIMSelector: "im", State: StateSynced}); err != nil {
		t.Fatalf("upsert domain: %v", err)
	}
	if _, err := r.UpsertAccount(Account{Address: "alice@example.com", DisplayName: "Alice", QuotaBytes: 1024, State: StateSynced}); err != nil {
		t.Fatalf("upsert account: %v", err)
	}
	r.AppendAudit(Audit{Actor: "admin", Action: "domain.register", Target: "example.com", Result: "ok"})
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file missing: %v", err)
	}

	r2 := New(10, path)
	d, ok := r2.GetDomain("example.com")
	if !ok || d.DKIMSelector != "im" || d.State != StateSynced {
		t.Fatalf("domain not restored: %+v ok=%v", d, ok)
	}
	a, ok := r2.GetAccount("alice@example.com")
	if !ok || a.DisplayName != "Alice" || a.QuotaBytes != 1024 {
		t.Fatalf("account not restored: %+v ok=%v", a, ok)
	}
	if got := r2.ListAudit(10); len(got) != 1 || got[0].Action != "domain.register" {
		t.Fatalf("audit not restored: %+v", got)
	}

	if err := r2.DeleteAccount("alice@example.com"); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	if _, err := r2.UpsertAccount(Account{Address: "bob@example.com", State: StatePending}); err != nil {
		t.Fatalf("upsert bob: %v", err)
	}
	r3 := New(10, path)
	if _, ok := r3.GetAccount("alice@example.com"); ok {
		t.Fatal("deleted account should not return after restart")
	}
	if _, ok := r3.GetAccount("bob@example.com"); !ok {
		t.Fatal("new account should persist")
	}
}

func TestRegistryPhase4StatePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := New(10, path)
	if _, err := r.UpsertDomain(Domain{Name: "example.com", State: StateSynced}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetDomainMeta("example.com", "主域", "catch@example.com", []string{"alias.example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertAccount(Account{Address: "alice@example.com", DisplayName: "Alice", QuotaBytes: 1024, State: StateSynced}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.GetAccount("alice@example.com")
	cur.Aliases = []string{"sales@example.com"}
	cur.DailySendLimit = 50
	cur.MaxRecipients = 20
	if _, err := r.UpsertAccount(cur); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.ConsumeSendQuota("alice@example.com", "2026-12-21", 1); !ok {
		t.Fatal("first send should be allowed")
	}
	if _, ok := r.ConsumeSendQuota("alice@example.com", "2026-12-21", 1); ok {
		t.Fatal("second send should hit daily limit")
	}
	r.RefundSendQuota("alice@example.com", "2026-12-21")
	if got := r.SentToday("alice@example.com", "2026-12-21"); got != 0 {
		t.Fatalf("refund left count=%d, want 0", got)
	}
	r.RevokeSessions("alice@example.com")

	r2 := New(10, path)
	d, ok := r2.GetDomain("example.com")
	if !ok || d.Description != "主域" || d.CatchAll != "catch@example.com" || len(d.Aliases) != 1 {
		t.Fatalf("domain meta not restored: %+v ok=%v", d, ok)
	}
	a, ok := r2.GetAccount("alice@example.com")
	if !ok || len(a.Aliases) != 1 || a.DailySendLimit != 50 || a.MaxRecipients != 20 {
		t.Fatalf("account phase4 fields not restored: %+v ok=%v", a, ok)
	}
	if r2.SessionAllowed("alice@example.com", 1) {
		t.Fatal("old session should remain revoked after restart")
	}
}

func TestSetAccountRoleAcceptsAuditor(t *testing.T) {
	r := New(100)
	if _, err := r.UpsertDomain(Domain{Name: "example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertAccount(Account{Address: "auditor@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetAccountRole("auditor@example.com", "auditor"); err != nil {
		t.Fatalf("auditor role should be accepted: %v", err)
	}
	got, _ := r.GetAccount("auditor@example.com")
	if got.Role != "auditor" {
		t.Fatalf("role = %q, want auditor", got.Role)
	}
	if _, err := r.SetAccountRole("auditor@example.com", "superuser"); err == nil {
		t.Fatal("invalid role should be rejected")
	}
}
