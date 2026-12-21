package cloudstore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPutOpenDelete(t *testing.T) {
	dir := t.TempDir()
	st, err := NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "big.bin")
	payload := strings.Repeat("abcdef0123456789", 1024)
	if err := os.WriteFile(src, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.PutFile(ctx, "objects/ab/abcdef", src, strings.Repeat("0", 64), "application/octet-stream", int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("expected temp file to be moved, stat err=%v", err)
	}
	rc, err := st.Open(ctx, "objects/ab/abcdef")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != payload {
		t.Fatal("stored payload mismatch")
	}
	if err := st.Delete(ctx, "objects/ab/abcdef"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Open(ctx, "objects/ab/abcdef"); err == nil {
		t.Fatal("expected open to fail after delete")
	}
	if err := st.Delete(ctx, "objects/ab/abcdef"); err != nil {
		t.Fatalf("delete should be idempotent: %v", err)
	}
	if _, err := st.Open(ctx, "../escape"); err == nil {
		t.Fatal("path traversal should be rejected")
	}
}

func TestS3PutGetDeleteWithPathStyle(t *testing.T) {
	var paths []string
	var sawAuth, sawSHA bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=ak/") && strings.Contains(auth, "/test/s3/aws4_request") &&
			strings.Contains(auth, "SignedHeaders=content-type;host;x-amz-content-sha256;x-amz-date") && strings.Contains(auth, "Signature=") {
			sawAuth = true
		}
		if len(r.Header.Get("x-amz-content-sha256")) == 64 {
			sawSHA = true
		}
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			if string(body) != "hello-s3" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			_, _ = w.Write([]byte("hello-s3"))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	st, err := NewS3(S3Options{Endpoint: srv.URL, Region: "test", Bucket: "mail-cloud", AccessKey: "ak", SecretKey: "sk", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(tmp, []byte("hello-s3"), 0o600)
	ctx := context.Background()
	if err := st.PutFile(ctx, "objects/aa/x y.bin", tmp, strings.Repeat("a", 64), "application/octet-stream", 8); err != nil {
		t.Fatal(err)
	}
	rc, err := st.Open(ctx, "objects/aa/x y.bin")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != "hello-s3" {
		t.Fatalf("got %q", got)
	}
	if err := st.Delete(ctx, "objects/aa/x y.bin"); err != nil {
		t.Fatal(err)
	}
	if !sawAuth || !sawSHA {
		t.Fatalf("missing sigv4 headers: auth=%v sha=%v", sawAuth, sawSHA)
	}
	want := []string{"PUT /mail-cloud/objects/aa/x%20y.bin", "GET /mail-cloud/objects/aa/x%20y.bin", "DELETE /mail-cloud/objects/aa/x%20y.bin"}
	if strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestAWSEEncode(t *testing.T) {
	if got := awsEncode("/a b/中文~-_.", false); got != "/a%20b/%E4%B8%AD%E6%96%87~-_." {
		t.Fatalf("unexpected encoding: %s", got)
	}
}
