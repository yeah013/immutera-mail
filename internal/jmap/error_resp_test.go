package jmap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserDoSurfacesJMAPErrorResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"methodResponses":[["error",{"type":"forbidden"},"c0"]]}`))
	}))
	defer srv.Close()

	u := NewUser(srv.URL, "alice@example.com", "secret")
	_, err := u.do(context.Background(), []string{"urn:ietf:params:jmap:core"}, [][]any{{"User/do", map[string]any{}, "c0"}})
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v, want ErrRejected", err)
	}
}

func TestUserDoAcceptsNormalResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"methodResponses":[["User/get",{"accountId":"acc-1"},"c0"]]}`))
	}))
	defer srv.Close()

	u := NewUser(srv.URL, "alice@example.com", "secret")
	res, err := u.do(context.Background(), []string{"urn:ietf:params:jmap:core"}, [][]any{{"User/get", map[string]any{}, "c0"}})
	if err != nil {
		t.Fatalf("normal response should not error: %v", err)
	}
	if len(res) != 1 || res[0].Name != "User/get" {
		t.Fatalf("unexpected response: %+v", res)
	}
}

func TestAdminCallSurfacesJMAPErrorResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"methodResponses":[["error",{"type":"forbidden"},"c0"]]}`))
	}))
	defer srv.Close()

	a := NewAdmin(srv.URL, "acc-1")
	_, _, err := a.call(context.Background(), methodCall{name: "x:Domain/query", args: map[string]any{}})
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v, want ErrRejected", err)
	}
}

func TestAdminDKIMRecordsSkipsNilSelectorAndPublicKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var method string
		_ = json.Unmarshal(req.MethodCalls[0][0], &method)
		if method == "x:Domain/query" {
			_, _ = w.Write([]byte(`{"methodResponses":[["x:Domain/query",{"ids":["c1"]},"c0"]]}`))
			return
		}
		_, _ = w.Write([]byte(`{"methodResponses":[["x:DkimSignature/get",{"list":[
			{"id":"s1","domainId":"c1","selector":null,"publicKey":"MIIBIjANBg"},
			{"id":"s2","domainId":"c1","selector":"v1","publicKey":null},
			{"id":"s3","domainId":"c1","selector":"sel-ok","publicKey":"MIIBIjANBg"}
		]},"c0"]]}`))
	}))
	defer srv.Close()

	a := NewAdmin(srv.URL, "acc-1")
	got, err := a.DKIMRecords(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Selector != "sel-ok" {
		t.Fatalf("unexpected records: %+v", got)
	}
}
