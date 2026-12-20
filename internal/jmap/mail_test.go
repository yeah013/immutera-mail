package jmap

import (
	"testing"
	"time"
)

func TestExpandTemplate(t *testing.T) {
	tmpl := "http://engine.local/jmap/download/{blobId}/{name}?type={type}&account={missing}"
	got, err := expandTemplate(tmpl, map[string]string{
		"accountId": "acc-1",
		"blobId":    "blob-1",
		"name":      "季度 清单.xlsx",
		"type":      "application/pdf",
	})
	if err != nil {
		t.Fatalf("expandTemplate: %v", err)
	}
	want := "http://engine.local/jmap/download/blob-1/%E5%AD%A3%E5%BA%A6%20%E6%B8%85%E5%8D%95.xlsx?type=application%2Fpdf"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestExpandTemplateRejectsResidualPathVar(t *testing.T) {
	if _, err := expandTemplate("http://e/{unknown}/x", map[string]string{"blobId": "b"}); err == nil {
		t.Fatal("residual placeholder in path should fail")
	}
}

func TestClientsShareTransport(t *testing.T) {
	c := New("http://e")
	u := NewUser("http://e", "a@b.c", "pw")
	a := NewAdmin("http://e", "acc")
	if c.HTTP.Transport != sharedTransport || u.HTTP.Transport != sharedTransport || a.HTTP.Transport != sharedTransport {
		t.Fatal("all JMAP clients should reuse sharedTransport")
	}
	if c.HTTP.Timeout != 6*time.Second || u.HTTP.Timeout != 12*time.Second || a.HTTP.Timeout != 10*time.Second {
		t.Fatal("client timeouts changed unexpectedly")
	}
}
