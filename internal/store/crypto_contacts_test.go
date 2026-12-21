package store

import "testing"

func TestCryptoContactsAreTenantScoped(t *testing.T) {
	r := New(10)
	r.SaveCryptoContact(CryptoContact{TenantID: "default", Email: "bob@example.com", Protocol: "pgp", Material: "default-key"})
	r.SaveCryptoContact(CryptoContact{TenantID: "tenant-b", Email: "bob@example.com", Protocol: "pgp", Material: "tenant-b-key"})

	a, ok := r.GetCryptoContact("default", "bob@example.com")
	if !ok || a.Material != "default-key" {
		t.Fatalf("default tenant contact = %+v, %v", a, ok)
	}
	b, ok := r.GetCryptoContact("tenant-b", "bob@example.com")
	if !ok || b.Material != "tenant-b-key" {
		t.Fatalf("tenant-b contact = %+v, %v", b, ok)
	}
	if got := r.ListCryptoContacts("tenant-b"); len(got) != 1 || got[0].Material != "tenant-b-key" {
		t.Fatalf("tenant-b list = %+v", got)
	}
	r.DeleteCryptoContact("tenant-b", "bob@example.com")
	if _, ok := r.GetCryptoContact("tenant-b", "bob@example.com"); ok {
		t.Fatal("tenant-b contact should be deleted")
	}
	if _, ok := r.GetCryptoContact("default", "bob@example.com"); !ok {
		t.Fatal("deleting one tenant contact must not affect another tenant")
	}
}
