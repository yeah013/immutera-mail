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
