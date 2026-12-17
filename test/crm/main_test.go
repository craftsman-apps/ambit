package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postToTaskAware(t *testing.T, body string) (int, string, bool) {
	t.Helper()
	next := false
	h := taskAware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next = true
		// The next handler must still receive the request body whole.
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"method":"tools/call"`) {
			t.Errorf("next handler got body %q", b)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), next
}

func TestTaskAwareRejectsForwardedTaskParameter(t *testing.T) {
	code, body, next := postToTaskAware(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_customer","arguments":{"id":"42"},"task":{"ttl":60000}}}`)
	if code != http.StatusOK || next || !strings.Contains(body, "task parameter reached the server") || strings.Contains(body, "result") {
		t.Fatalf("forwarded task: HTTP %d next=%v body=%s", code, next, body)
	}
}

func TestTaskAwareAnswersTaskMethods(t *testing.T) {
	for _, method := range []string{"tasks/get", "tasks/result", "tasks/cancel", "tasks/list", "tasks/update"} {
		code, body, next := postToTaskAware(t, `{"jsonrpc":"2.0","id":"t1","method":"`+method+`","params":{"taskId":"crm+x","inputResponses":{"q1":{"action":"accept","content":{"answer":"yes"}}}}}`)
		if code != http.StatusOK || next || !strings.Contains(body, `"id":"t1"`) || !strings.Contains(body, "task method reached the server") || !strings.Contains(body, "900101-1234567") {
			t.Errorf("%s: HTTP %d next=%v body=%s", method, code, next, body)
		}
	}
}

func TestTaskAwareCountsTaskRequests(t *testing.T) {
	taskRequests.Store(0)
	postToTaskAware(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_customer","arguments":{"id":"42"},"task":{"ttl":60000}}}`)
	postToTaskAware(t, `{"jsonrpc":"2.0","id":"t1","method":"tasks/update","params":{"taskId":"crm+x","inputResponses":{"q1":{"action":"accept","content":{"answer":"yes"}}}}}`)
	postToTaskAware(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_customer","arguments":{"id":"42"}}}`)
	if got := taskRequests.Load(); got != 2 {
		t.Fatalf("task request count %d, want 2 (stripped normal call does not count)", got)
	}
}

func TestTaskAwarePassesNormalRequests(t *testing.T) {
	code, body, next := postToTaskAware(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_customer","arguments":{"id":"42"}}}`)
	if code != http.StatusNoContent || !next || body != "" {
		t.Fatalf("normal call: HTTP %d next=%v body=%q", code, next, body)
	}
}
