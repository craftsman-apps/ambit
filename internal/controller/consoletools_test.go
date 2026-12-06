package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestConsoleToolsForPerUserServer(t *testing.T) {
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/tools/jira-mcp":
			w.Write([]byte(`{"tools":[{"name":"get_issue","fingerprint":"f1"}],"reader":"admin@example.com"}`))
		case "/v1/tools/unbound":
			w.WriteHeader(409)
			w.Write([]byte(`{"reason":"server is not bound to its connection"}`))
		case "/v1/tools/broken":
			w.WriteHeader(502)
			w.Write([]byte(`{"reason":"vendor read failed"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"reason":"no reader"}`))
		}
	}))
	defer console.Close()
	list := WithConsoleTools(func(context.Context, v1.Server) ([]v1.Tool, error) { t.Fatal("base lister used"); return nil, nil },
		ConsoleTools{URL: console.URL})
	tools, err := list(t.Context(), perUser("jira-mcp", "https://mcp.jira.test/mcp", "jira"))
	if err != nil || len(tools) != 1 || tools[0].Name != "get_issue" {
		t.Fatalf("tools %v err %v", tools, err)
	}
	for _, name := range []string{"other", "unbound"} { // 404 and 409 both mean: no reader
		if _, err := list(t.Context(), perUser(name, "https://x.test/mcp", "jira")); !errors.Is(err, ErrNoReader) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
	if _, err := list(t.Context(), perUser("broken", "https://x.test/mcp", "jira")); err == nil || errors.Is(err, ErrNoReader) {
		t.Fatalf("502 must be a normal error, got %v", err)
	}
}

func TestConsoleToolsLeavesOtherServersToBase(t *testing.T) {
	called := false
	list := WithConsoleTools(func(context.Context, v1.Server) ([]v1.Tool, error) { called = true; return nil, nil }, ConsoleTools{URL: "http://unused.invalid"})
	if _, err := list(t.Context(), perUser("plain", "https://x.test/mcp", "")); err != nil || !called {
		t.Fatalf("called %v err %v", called, err)
	}
}

func perUserEnv(ns string) *v1.Server {
	return &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "jira-mcp", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.jira.test/mcp", Connection: "jira", Transport: "streamable-http"}}
}

func TestPerUserToolChangeIsCaughtByPinning(t *testing.T) {
	needEnv(t)
	ns := "ambit-reader-pin"
	namespace(t, ns)
	ctx := t.Context()
	s := perUserEnv(ns)
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	fp := "f1"
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			return []v1.Tool{{Name: "get_issue", Fingerprint: fp}}, nil
		}}
	_, _ = r.Reconcile(ctx, reconcile.Request{})
	fp = "f2-changed-description"
	_, _ = r.Reconcile(ctx, reconcile.Request{})
	_ = envClient.Get(ctx, client.ObjectKeyFromObject(s), s)
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason != "ToolsChanged" {
		t.Fatalf("cond %+v", c)
	}
}

func TestReaderUnavailableKeepsLastList(t *testing.T) {
	needEnv(t)
	ns := "ambit-reader"
	namespace(t, ns)
	ctx := t.Context()
	s := perUserEnv(ns)
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			calls++
			if calls == 1 {
				return []v1.Tool{{Name: "get_issue", Fingerprint: "f1"}}, nil
			}
			return nil, ErrNoReader
		}}
	for i := 0; i < 2; i++ {
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	_ = envClient.Get(ctx, client.ObjectKeyFromObject(s), s)
	c := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead")
	if len(s.Status.Tools) != 1 || c == nil || c.Reason != "ReaderUnavailable" {
		t.Fatalf("tools %v cond %+v", s.Status.Tools, c)
	}
}

func toolsReadOf(t *testing.T, s *v1.Server) *metav1.Condition {
	t.Helper()
	if err := envClient.Get(t.Context(), client.ObjectKeyFromObject(s), s); err != nil {
		t.Fatal(err)
	}
	return meta.FindStatusCondition(s.Status.Conditions, "ToolsRead")
}

func TestToolsReadFailedThenCleared(t *testing.T) {
	needEnv(t)
	ns := "ambit-reader-fail"
	namespace(t, ns)
	ctx := t.Context()
	s := perUserEnv(ns)
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	var next error = ErrNoReader
	now := time.Now()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
		Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			if next != nil {
				return nil, next
			}
			return []v1.Tool{{Name: "get_issue", Fingerprint: "f1"}}, nil
		}}
	reconcileOnce := func() *metav1.Condition {
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		return toolsReadOf(t, s)
	}
	if c := reconcileOnce(); c == nil || c.Reason != "ReaderUnavailable" {
		t.Fatalf("cond %+v", c)
	}
	next = errors.New("console tools: status 502")
	if c := reconcileOnce(); c == nil || c.Status != metav1.ConditionFalse || c.Reason != "ReadFailed" {
		t.Fatalf("cond %+v", c)
	}
	next = nil
	now = now.Add(toolsRetry) // a failed read is tried again after toolsRetry
	if c := reconcileOnce(); c == nil || c.Reason != "Read" {
		t.Fatalf("cond %+v", c)
	}
	// the Server becomes a plain one: no stale ToolsRead
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
		t.Fatal(err)
	}
	s.Spec.Connection = ""
	if err := envClient.Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	if c := reconcileOnce(); c != nil {
		t.Fatalf("stale %+v", c)
	}
}

func TestNoConsoleURLSetsNoToolsRead(t *testing.T) {
	needEnv(t)
	ns := "ambit-reader-nourl"
	namespace(t, ns)
	ctx := t.Context()
	s := perUserEnv(ns)
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond, ListTools: ListTools}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := toolsReadOf(t, s); c != nil {
		t.Fatalf("cond %+v", c)
	}
}

// A per-person server that a reader has read once stays pinned: an empty read, a failed read and a changed reason hide its tools
// (they never turn pinning off), and the status keeps the fact. A server that no reader has read stays unpinned.
func TestPerPersonServerReadOnceStaysPinned(t *testing.T) {
	needEnv(t)
	ns := "ambit-reader-once"
	namespace(t, ns)
	ctx := t.Context()
	s := perUserEnv(ns)
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	var tools []v1.Tool
	var next error = ErrNoReader
	now := time.Now()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
		Now:       func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) { return tools, next }}
	pass := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(toolsRetry)
		if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
			t.Fatal(err)
		}
	}
	pass() // no reader was ever set: nothing was read, so pinning stays off
	if s.Status.ToolPinningRequired {
		t.Fatal("toolPinningRequired set without a read")
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason != "NotPinned" {
		t.Fatalf("cond %+v", c)
	}
	next = errors.New("console tools: status 502") // a failed first read is not a read
	pass()
	if s.Status.ToolPinningRequired {
		t.Fatal("toolPinningRequired set by a failed read")
	}
	next, tools = nil, []v1.Tool{{Name: "get_issue", Fingerprint: "f1"}}
	pass()
	if !s.Status.ToolPinningRequired || len(s.Status.ApprovedTools) != 1 {
		t.Fatalf("after the first read: %+v", s.Status)
	}
	// the approvals go away (an admin edit, or a status written by an older version): the fact keeps the server pinned
	s.Status.ApprovedTools = nil
	if err := envClient.Status().Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	next, tools = nil, nil // an empty read
	pass()
	if !s.Status.ToolPinningRequired {
		t.Fatal("an empty read cleared toolPinningRequired")
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason != "NotRead" || strings.Contains(c.Message, "pinning is off") {
		t.Fatalf("after an empty read: %+v", c)
	}
	next = errors.New("console tools: status 502") // a failed read
	pass()
	next = ErrNoReader // the reader was taken away: the reason changes
	pass()
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); c == nil || c.Reason != "ReaderUnavailable" || !s.Status.ToolPinningRequired {
		t.Fatalf("after the reader went: %+v once=%v", c, s.Status.ToolPinningRequired)
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason == "NotPinned" {
		t.Fatalf("ToolsPinned %+v", c)
	}
}

// A per-person server that was approved before toolPinningRequired existed gets the fact on the first pass.
func TestPerPersonServerWithApprovalsGetsReadOnce(t *testing.T) {
	needEnv(t)
	ns := "ambit-reader-once-old"
	namespace(t, ns)
	ctx := t.Context()
	s := perUserEnv(ns)
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Status.ApprovedTools = []v1.ToolPin{{Name: "get_issue", Fingerprint: "f1"}}
	if err := envClient.Status().Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) { return nil, ErrNoReader }}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	_ = envClient.Get(ctx, client.ObjectKeyFromObject(s), s)
	if !s.Status.ToolPinningRequired {
		t.Fatalf("status %+v", s.Status)
	}
}

// The console says when an admin chose a reader: the controller gets a ReaderChosenError, and plain 404 and 409 stay "no reader".
func TestConsoleToolsReportsAChosenReader(t *testing.T) {
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chosen := func(status int, body string) {
			w.Header().Set("X-Ambit-Reader-Chosen", "true")
			w.WriteHeader(status)
			w.Write([]byte(body))
		}
		switch r.URL.Path {
		case "/v1/tools/cannot-use":
			chosen(503, `{"reason":"the account chosen to read this server's tools cannot be used now; choose another reader on the Servers page"}`)
		case "/v1/tools/vendor-fails":
			chosen(502, `{"reason":"list tools: status 500"}`)
		case "/v1/tools/long-text": // the vendor's text is long: more than the 4 KiB that are read, so the body is not JSON
			chosen(502, `{"reason":"`+strings.Repeat("x", 5000)+`"}`)
		case "/v1/tools/angle-text": // 700 "<" are 4.2 KB as the console writes them
			chosen(502, `{"reason":"`+strings.Repeat(`\u003c`, 700)+`"}`)
		case "/v1/tools/header-then-silence": // the header is sent and the body never comes
			w.Header().Set("X-Ambit-Reader-Chosen", "true")
			w.WriteHeader(502)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/v1/tools/vendor-fails-no-reader":
			w.WriteHeader(502)
			w.Write([]byte(`{"reason":"list tools: status 500"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"reason":"no reader"}`))
		}
	}))
	defer console.Close()
	list := ConsoleTools{URL: console.URL, HTTP: &http.Client{Timeout: 3 * time.Second}}.List
	var chosen *ReaderChosenError
	if _, err := list(t.Context(), perUser("cannot-use", "https://x.test/mcp", "jira")); !errors.As(err, &chosen) || !chosen.CannotUse() || !strings.Contains(chosen.Reason, "choose another reader") {
		t.Fatalf("503: %v", err)
	}
	if _, err := list(t.Context(), perUser("vendor-fails", "https://x.test/mcp", "jira")); !errors.As(err, &chosen) || chosen.CannotUse() {
		t.Fatalf("502 with a chosen reader: %v", err)
	}
	for _, name := range []string{"long-text", "angle-text", "header-then-silence"} { // a vendor cannot push the fact out of the answer
		if _, err := list(t.Context(), perUser(name, "https://x.test/mcp", "jira")); !errors.As(err, &chosen) || chosen.CannotUse() {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := list(t.Context(), perUser("vendor-fails-no-reader", "https://x.test/mcp", "jira")); err == nil || errors.As(err, &chosen) || errors.Is(err, ErrNoReader) {
		t.Fatalf("502 without a chosen reader: %v", err)
	}
	if _, err := list(t.Context(), perUser("nobody", "https://x.test/mcp", "jira")); !errors.Is(err, ErrNoReader) {
		t.Fatalf("404: %v", err)
	}
}

// Approval is on from the moment a reader is chosen: a read that fails from the first request (the chosen reader cannot be used, or the
// vendor fails) hides the tools, and the condition says why. A server with no chosen reader stays unpinned.
func TestChosenReaderTurnsApprovalOnBeforeTheFirstRead(t *testing.T) {
	needEnv(t)
	for _, c := range []struct {
		name       string
		err        error
		wantOnce   bool
		wantReason string
	}{
		{"no reader chosen", ErrNoReader, false, "ReaderUnavailable"},
		{"the chosen reader cannot be used", &ReaderChosenError{Status: 503, Reason: "the account chosen to read this server's tools cannot be used now; choose another reader on the Servers page"}, true, "ReaderCannotRead"},
		{"the vendor fails the chosen reader", &ReaderChosenError{Status: 502, Reason: "list tools: status 500"}, true, "ReadFailed"},
		{"a failure of the console itself", errors.New("console tools: status 502"), false, "ReadFailed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ns := "ambit-chosen-" + strings.NewReplacer(" ", "-").Replace(c.name)
			namespace(t, ns)
			ctx := t.Context()
			s := perUserEnv(ns)
			if err := envClient.Create(ctx, s); err != nil {
				t.Fatal(err)
			}
			var next error = c.err
			now := time.Now()
			r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
				Now: func() time.Time { return now },
				ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
					if next != nil {
						return nil, next
					}
					return []v1.Tool{{Name: "get_issue", Fingerprint: "f1"}}, nil
				}}
			pass := func() {
				t.Helper()
				if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
					t.Fatal(err)
				}
				now = now.Add(toolsRetry)
				if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
					t.Fatal(err)
				}
			}
			pass()
			cond := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead")
			pinned := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned")
			if s.Status.ToolPinningRequired != c.wantOnce || cond == nil || cond.Reason != c.wantReason || pinned == nil {
				t.Fatalf("once %v cond %+v pinned %+v", s.Status.ToolPinningRequired, cond, pinned)
			}
			if c.wantOnce {
				if pinned.Reason == "NotPinned" || !strings.Contains(pinned.Message, "cannot read it") {
					t.Fatalf("ToolsPinned %+v", pinned)
				}
				if c.wantReason == "ReaderCannotRead" && !strings.Contains(cond.Message, "choose another reader") {
					t.Fatalf("message %q", cond.Message)
				}
			} else if pinned.Reason != "NotPinned" {
				t.Fatalf("ToolsPinned %+v", pinned)
			}
			// the reader works later: the tools are pinned as they are first read, and the fact stays
			next = nil
			pass()
			if !s.Status.ToolPinningRequired || len(s.Status.ApprovedTools) != 1 {
				t.Fatalf("after the first read: %+v", s.Status)
			}
		})
	}
}

// The answer of the console for a server with many tools of quote-heavy descriptions (and definitions) is above 4 MiB and is still read.
func TestConsoleToolsReadsALargeAnswer(t *testing.T) {
	var tools []v1.Tool
	for i := 0; i < 400; i++ {
		tools = append(tools, v1.Tool{Name: fmt.Sprintf("tool%03d", i), Description: strings.Repeat(`"`, 2048), Definition: `{"description":"` + strings.Repeat(`\"`, 3000) + `"}`})
	}
	body, err := json.Marshal(map[string]any{"tools": tools, "reader": "admin@example.com"})
	if err != nil || len(body) < 5<<20 {
		t.Fatalf("%v %d", err, len(body))
	}
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer console.Close()
	got, err := ConsoleTools{URL: console.URL}.List(t.Context(), perUser("jira-mcp", "https://mcp.jira.test/mcp", "jira"))
	if err != nil || len(got) != 400 {
		t.Fatalf("%d tools, err %v (the answer is %d bytes)", len(got), err, len(body))
	}
}
