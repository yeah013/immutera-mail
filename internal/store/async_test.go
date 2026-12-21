package store

import (
	"path/filepath"
	"testing"
)

func TestAsyncPersistenceFlushAndCoalesce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := newRegistry(100, path, "", true)
	if _, err := r.UpsertDomain(Domain{Name: "async.example"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if _, err := r.UpsertAccount(Account{Address: "a@async.example"}); err != nil {
			t.Fatal(err)
		}
	}
	r.Flush()
	reopened := New(100, path)
	if _, ok := reopened.GetDomain("async.example"); !ok {
		t.Fatal("domain not persisted after Flush")
	}
	if _, ok := reopened.GetAccount("a@async.example"); !ok {
		t.Fatal("account not persisted after Flush")
	}
}
