package vault

import (
	"testing"
	"time"
)

func TestPutGetDelete(t *testing.T) {
	v := New()
	v.Put("alice@example.com", "pw-1", time.Minute)
	got, ok := v.Get("alice@example.com")
	if !ok || got != "pw-1" {
		t.Fatalf("Get = %q, %v; want pw-1, true", got, ok)
	}
	v.Delete("alice@example.com")
	if _, ok := v.Get("alice@example.com"); ok {
		t.Fatal("entry should be gone after Delete")
	}
}

func TestExpireAndSweep(t *testing.T) {
	v := New()
	cur := time.Unix(1000, 0)
	v.now = func() time.Time { return cur }
	v.Put("short@example.com", "1", time.Second)
	v.Put("long@example.com", "2", time.Hour)
	cur = cur.Add(2 * time.Second)
	if _, ok := v.Get("short@example.com"); ok {
		t.Fatal("expired entry should not be returned")
	}
	if got, ok := v.Get("long@example.com"); !ok || got != "2" {
		t.Fatalf("long entry = %q, %v; want 2, true", got, ok)
	}
	v.Sweep()
	if len(v.legacy) != 1 || len(v.session) != 0 {
		t.Fatalf("items after sweep = legacy:%d session:%d; want 1/0", len(v.legacy), len(v.session))
	}
}

func TestSessionsAreIndependentPerToken(t *testing.T) {
	v := New()
	v.PutSession("dev-a", "alice@example.com", "secret-a", time.Hour)
	v.PutSession("dev-b", "alice@example.com", "secret-b", time.Hour)
	v.DeleteSession("dev-a")
	if _, ok := v.GetSession("dev-a"); ok {
		t.Fatal("dev-a session should be gone")
	}
	if got, ok := v.GetSession("dev-b"); !ok || got != "secret-b" {
		t.Fatalf("dev-b session = %q, %v; want secret-b, true", got, ok)
	}
	if got, ok := v.Get("alice@example.com"); !ok || got != "secret-b" {
		t.Fatalf("address lookup = %q, %v; want secret-b, true", got, ok)
	}
	v.Delete("alice@example.com")
	if _, ok := v.GetSession("dev-b"); ok {
		t.Fatal("Delete(address) should clear all sessions for the address")
	}
}
