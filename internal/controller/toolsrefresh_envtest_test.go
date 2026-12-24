package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestToolReadPlanAndFailure(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-tools-refresh-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.crm.test/mcp", Transport: "streamable-http"}}
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	now, reads := time.Now().Truncate(time.Microsecond), 0
	var fail error
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			reads++
			return []v1.Tool{{Name: "get_customer", Fingerprint: "f1"}}, fail
		}}
	pass := func() reconcile.Result {
		res, err := r.Reconcile(ctx, reconcile.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := pass(); res.RequeueAfter != 10*time.Minute {
		t.Fatalf("first pass: RequeueAfter %v", res.RequeueAfter)
	}
	now = now.Add(9 * time.Minute) // a pass for another reason
	if res := pass(); res.RequeueAfter != time.Minute || reads != 1 {
		t.Fatalf("at minute 9: RequeueAfter %v, %d reads", res.RequeueAfter, reads)
	}

	now = now.Add(time.Minute)
	fail = errors.New("connection refused")
	if res := pass(); res.RequeueAfter != toolsRetry {
		t.Fatalf("after a failed read: RequeueAfter %v", res.RequeueAfter)
	}
	failed := func() {
		t.Helper()
		c := toolsReadOf(t, s)
		if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "ReadFailed" || c.Message != "the server answered before and the last attempt to read its tools failed, so calls to its tools can fail until it answers; the list shown is from an earlier read" {
			t.Fatalf("ToolsRead %+v", c)
		}
		if len(s.Status.Tools) != 1 || !meta.IsStatusConditionTrue(s.Status.Conditions, "ToolsPinned") {
			t.Fatalf("the old list is gone: %+v", s.Status)
		}
	}
	failed()
	pass() // before the retry: the condition stays
	failed()
	now = now.Add(toolsRetry)
	fail = nil
	pass()
	if c := toolsReadOf(t, s); c != nil {
		t.Fatalf("after a good read: %+v", c)
	}
}

// Several servers and slow reads: the wait ends when the oldest list is due, counted from when its read began.
func TestToolReadPlanWithSlowReads(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-tools-slow-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	for _, name := range []string{"a", "b"} {
		if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp." + name + ".test/mcp", Transport: "streamable-http"}}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	now := start
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			now = now.Add(time.Minute)
			return []v1.Tool{{Name: "search", Fingerprint: "f1"}}, nil
		}}
	res, err := r.Reconcile(ctx, reconcile.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter != 8*time.Minute {
		t.Fatalf("RequeueAfter %v, want 8m", res.RequeueAfter)
	}
	for name, began := range map[string]time.Time{"a": start, "b": start.Add(time.Minute)} {
		s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
		if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
			t.Fatal(err)
		}
		if s.Status.ToolsReadAt == nil || !s.Status.ToolsReadAt.Time.Equal(began) {
			t.Errorf("%s: toolsReadAt %v, want %v", name, s.Status.ToolsReadAt, began)
		}
	}
	// A list that is due by the end of the pass is read at once.
	r.ToolsRefresh = 90 * time.Second
	now = start.Add(time.Hour)
	if res, err = r.Reconcile(ctx, reconcile.Request{}); err != nil || res.RequeueAfter != time.Millisecond {
		t.Fatalf("RequeueAfter %v, %v", res.RequeueAfter, err)
	}
}

// Each read writes the time once into the Server's status, with whatever else changed. The write starts no pass and
// no write of anything else.
func TestToolReadTimeIsOneWritePerRead(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-tools-writes-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var reads atomic.Int64
	c, live := startCounted(ctx, t, ns, &Reconciler{ToolsRefresh: 3 * time.Second, ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
		reads.Add(1)
		return []v1.Tool{{Name: "search", Fingerprint: "f1"}}, nil
	}})
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "docs", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http"}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second read", func() error {
		if n := reads.Load(); n < 2 {
			return fmt.Errorf("%d reads", n)
		}
		return nil
	})
	time.Sleep(time.Second) // between two reads
	passes, writes, before := live.passes.Load(), c.writes.Load(), reads.Load()
	time.Sleep(9 * time.Second)
	p, w, n := live.passes.Load()-passes, c.writes.Load()-writes, reads.Load()-before
	if n < 2 || n > 4 || w != n || p != n {
		t.Fatalf("in 9 s: %d reads, %d passes, %d writes: %v", n, p, w, c.written)
	}
}

// A server that refuses the version Ambit asks in is not Ready, and says why without a write on every pass.
func TestNewestVersionOnlyServer(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-newest-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	f := &fakeServer{speaks: []string{"2026-07-28"}}
	hs := httptest.NewServer(f)
	defer hs.Close()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "new", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.new.test/mcp", Transport: "streamable-http"}}
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Microsecond)
	c := &counting{Client: envClient}
	r := &Reconciler{Client: c, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return now },
		ListTools: func(ctx context.Context, sv v1.Server) ([]v1.Tool, error) {
			sv.Spec.URL = hs.URL
			return ListTools(ctx, sv)
		}}
	pass := func() *metav1.Condition {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
			t.Fatal(err)
		}
		return meta.FindStatusCondition(s.Status.Conditions, "Ready")
	}
	want := func() {
		t.Helper()
		if ready := pass(); ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "NewestVersionOnly" || ready.Message != newestVersionOnlyMessage {
			t.Fatalf("Ready %+v", ready)
		}
	}
	want()
	writes := c.writes.Load()
	want()
	if c.writes.Load() != writes {
		t.Fatalf("a pass with nothing new wrote: %v", c.written)
	}
	f.mu.Lock()
	f.speaks = []string{"2025-11-25"}
	f.mu.Unlock()
	now = now.Add(toolsRetry)
	if ready := pass(); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("Ready after the server answers: %+v", ready)
	}
}

// A failed read of an address leaves no retry behind once the Server runs from an image and answers.
func TestNoRetryLeftAfterAdmission(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-tools-admit-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.time.test/mcp", Transport: "streamable-http"}}
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Microsecond)
	fail := errors.New("connection refused")
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			return []v1.Tool{{Name: "get_current_time", Fingerprint: "f1"}}, fail
		}}
	pass := func() reconcile.Result {
		t.Helper()
		res, err := r.Reconcile(ctx, reconcile.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	pass()
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
		t.Fatal(err)
	}
	s.Spec.URL, s.Spec.Image, s.Spec.Transport = "", digestImage, ""
	if err := envClient.Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	pass() // creates the MCPServer
	setMCPServerReady(t, ns, "time", true)
	now = now.Add(2 * time.Minute)
	fail = nil
	if res := pass(); res.RequeueAfter != toolsRefresh {
		t.Fatalf("RequeueAfter %v, want %v", res.RequeueAfter, toolsRefresh)
	}
}
