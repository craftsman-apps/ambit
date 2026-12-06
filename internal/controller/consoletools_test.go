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
	if s.Status.ToolsReadOnce {
		t.Fatal("toolsReadOnce set without a read")
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason != "NotPinned" {
		t.Fatalf("cond %+v", c)
	}
	next = errors.New("console tools: status 502") // a failed first read is not a read
	pass()
	if s.Status.ToolsReadOnce {
		t.Fatal("toolsReadOnce set by a failed read")
	}
	next, tools = nil, []v1.Tool{{Name: "get_issue", Fingerprint: "f1"}}
	pass()
	if !s.Status.ToolsReadOnce || len(s.Status.ApprovedTools) != 1 {
		t.Fatalf("after the first read: %+v", s.Status)
	}
	// the approvals go away (an admin edit, or a status written by an older version): the fact keeps the server pinned
	s.Status.ApprovedTools = nil
	if err := envClient.Status().Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	next, tools = nil, nil // an empty read
	pass()
	if !s.Status.ToolsReadOnce {
		t.Fatal("an empty read cleared toolsReadOnce")
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason != "NotRead" || strings.Contains(c.Message, "pinning is off") {
		t.Fatalf("after an empty read: %+v", c)
	}
	next = errors.New("console tools: status 502") // a failed read
	pass()
	next = ErrNoReader // the reader was taken away: the reason changes
	pass()
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); c == nil || c.Reason != "ReaderUnavailable" || !s.Status.ToolsReadOnce {
		t.Fatalf("after the reader went: %+v once=%v", c, s.Status.ToolsReadOnce)
	}
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason == "NotPinned" {
		t.Fatalf("ToolsPinned %+v", c)
	}
}

// A per-person server that was approved before toolsReadOnce existed gets the fact on the first pass.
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
	if !s.Status.ToolsReadOnce {
		t.Fatalf("status %+v", s.Status)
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
