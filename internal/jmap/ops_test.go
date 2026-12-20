package jmap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseQueuedMessage(t *testing.T) {
	raw := map[string]any{
		"id":         "q1",
		"returnPath": "alice@example.com",
		"createdAt":  "2026-12-20T10:00:00Z",
		"size":       float64(2048),
		"recipients": map[string]any{
			"bob@example.org": map[string]any{
				"queueName":  "remote",
				"retryCount": float64(2),
				"retryDue":   "2026-12-20T10:05:00Z",
				"status": map[string]any{
					"@type":           "TemporaryFailure",
					"responseCode":    float64(451),
					"responseMessage": "temporary failure",
				},
			},
			"carol@example.org": map[string]any{
				"status": map[string]any{"@type": "PermanentFailure", "errorMessage": "501 denied"},
			},
		},
	}
	q := parseQueuedMessage(raw)
	if q.ID != "q1" || q.ReturnPath != "alice@example.com" || q.Size != 2048 || len(q.Recipients) != 2 {
		t.Fatalf("unexpected queue message: %+v", q)
	}
	// 收件人按地址排序
	if q.Recipients[0].Address != "bob@example.org" || q.Recipients[0].Status != "temporary_failure" {
		t.Fatalf("bob recipient = %+v", q.Recipients[0])
	}
	if q.Recipients[0].RetryCount != 2 || q.Recipients[0].ResponseCode != 451 || !strings.Contains(q.Recipients[0].Error, "451") {
		t.Fatalf("bob error fields = %+v", q.Recipients[0])
	}
	if q.Recipients[1].Status != "permanent_failure" || q.Recipients[1].Error != "501 denied" {
		t.Fatalf("carol recipient = %+v", q.Recipients[1])
	}
}

func TestTrimQuotes(t *testing.T) {
	for in, want := range map[string]string{"'qq-relay'": "qq-relay", `"relay"`: "relay", " local ": "local"} {
		if got := trimQuotes(in); got != want {
			t.Fatalf("trimQuotes(%q)=%q want %q", in, got, want)
		}
	}
}

func TestAdminUsesBasicAuth(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Using       []string `json:"using"`
			MethodCalls []any    `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		hasStalwart := false
		for _, c := range body.Using {
			if c == "urn:stalwart:jmap" {
				hasStalwart = true
			}
		}
		if !hasStalwart {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"methodResponses":[["x:Action/set",{"accountId":"b","created":{"a0":{"id":"act1"}}},"c0"]]}`))
	}))
	defer srv.Close()

	a := NewAdmin(srv.URL, "b", "admin@example.com", "secret")
	if err := a.QueueAction(context.Background(), "PauseMtaQueue"); err != nil {
		t.Fatalf("QueueAction: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Fatalf("Authorization header missing Basic auth: %q", gotAuth)
	}
	if err := a.QueueAction(context.Background(), "UnknownAction"); err == nil {
		t.Fatal("unsupported action should fail")
	}
}
