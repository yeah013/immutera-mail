package jmap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminDKIMRecordsFromEngine(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var name string
		_ = json.Unmarshal(req.MethodCalls[0][0], &name)
		w.Header().Set("Content-Type", "application/json")
		switch name {
		case "x:Domain/query":
			_, _ = w.Write([]byte(`{"methodResponses":[["x:Domain/query",{"ids":["c1"]},"c0"]]}`))
		case "x:DkimSignature/get":
			_, _ = w.Write([]byte(`{"methodResponses":[["x:DkimSignature/get",{"list":[
				{"id":"s1","domainId":"c1","selector":"v1-rsa-20261220","publicKey":"MIIBIjANBg"},
				{"id":"s2","domainId":"other","selector":"im","publicKey":"OTHERKEY"},
				{"id":"s3","domainId":"c1","selector":"v1-ed25519-20261220","publicKey":"QNi2YjI9zrz89n9aVWLI8fJuJ9wY/NwKmmGylj4y8CM="}
			]},"c1"]]}`))
		default:
			t.Errorf("unexpected JMAP method %q", name)
		}
	}))
	defer srv.Close()

	a := NewAdmin(srv.URL, "b")
	got, err := a.DKIMRecords(context.Background(), "ysdv.cn")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d records, want 2: %+v", len(got), got)
	}
	if calls != 2 {
		t.Fatalf("calls=%d, want 2", calls)
	}
	if got[0].Selector != "v1-ed25519-20261220" || got[0].KeyType != "ed25519" {
		t.Fatalf("unexpected first record: %+v", got[0])
	}
	if got[1].Selector != "v1-rsa-20261220" || got[1].KeyType != "rsa" {
		t.Fatalf("unexpected second record: %+v", got[1])
	}
	if !strings.Contains(got[0].TXTValue(), "v=DKIM1; k=ed25519; h=sha256; p=") {
		t.Fatalf("unexpected TXT value: %s", got[0].TXTValue())
	}
	if !strings.Contains(got[1].TXTValue(), "v=DKIM1; k=rsa; h=sha256; p=MIIBIjANBg") {
		t.Fatalf("unexpected TXT value: %s", got[1].TXTValue())
	}
}
