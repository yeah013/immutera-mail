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
	if len(v.items) != 1 {
		t.Fatalf("items after sweep = %d; want 1", len(v.items))
	}
}
