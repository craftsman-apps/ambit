package controller

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// A name that a read lists twice is counted once when the definitions are the same, and left out whole when they differ (#675).
func TestDropDuplicateTools(t *testing.T) {
	tools := []v1.Tool{
		{Name: "get_issue", Fingerprint: "a"}, {Name: "get_issue", Fingerprint: "a"}, // identical: once
		{Name: "create_issue", Fingerprint: "b"}, {Name: "create_issue", Fingerprint: "c"}, // different: hidden, whichever comes first
		{Name: "delete_issue", Fingerprint: "e"}, {Name: "delete_issue", Fingerprint: "f"}, {Name: "delete_issue", Fingerprint: "e"},
		{Name: "list_issues", Fingerprint: "d"},
	}
	kept, clashing := dropDuplicateTools(tools)
	var names []string
	for _, k := range kept {
		names = append(names, k.Name)
	}
	if !slices.Equal(names, []string{"get_issue", "list_issues"}) || !slices.Equal(clashing, []string{"create_issue", "delete_issue"}) {
		t.Errorf("kept %v, clashing %v", names, clashing)
	}
	if kept, clashing := dropDuplicateTools(nil); len(kept) != 0 || len(clashing) != 0 {
		t.Errorf("empty list: %v %v", kept, clashing)
	}
}

// The reason on the Server names the tools, quoted and cut, and not more than five of them.
func TestDuplicateToolsMessageIsBounded(t *testing.T) {
	m := duplicateToolsMessage([]string{"a\nb", strings.Repeat("x", 500), "c", "d", "e", "f", "g"})
	if strings.Contains(m, "\n") || !strings.Contains(m, `"a\nb"`) || strings.Contains(m, strings.Repeat("x", 61)) || !strings.Contains(m, "and 2 more") || strings.Contains(m, `"f"`) {
		t.Errorf("%q", m)
	}
}

// A shared server whose read lists a name twice with different definitions: the name is not in the status (so it is not pinned or shown for
// approval), the Server says why, and the reason goes when the server lists it once again (#675). Runs with envtest.
func TestDuplicateToolNameIsHiddenWithAReason(t *testing.T) {
	needEnv(t)
	ns := "ambit-duplicate-tools"
	namespace(t, ns)
	ctx := t.Context()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "issues-mcp", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.issues.test/mcp", Transport: "streamable-http"}}
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	list := []v1.Tool{{Name: "create_issue", Fingerprint: "c1"}, {Name: "get_issue", Fingerprint: "g1"}}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ToolsRefresh: time.Nanosecond,
		Now:       func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) { return list, nil }}
	read := func() *metav1.Condition {
		now = now.Add(time.Minute)
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		return toolsReadOf(t, s)
	}
	if c := read(); c != nil || len(s.Status.Tools) != 2 {
		t.Fatalf("a clean read has no reason: %+v %v", c, s.Status.Tools)
	}
	list = []v1.Tool{{Name: "create_issue", Fingerprint: "c1"}, {Name: "create_issue", Fingerprint: "c2"}, {Name: "get_issue", Fingerprint: "g1"}, {Name: "get_issue", Fingerprint: "g1"}}
	c := read()
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "DuplicateToolName" || !strings.Contains(c.Message, `"create_issue"`) {
		t.Fatalf("cond %+v", c)
	}
	if len(s.Status.Tools) != 1 || s.Status.Tools[0].Name != "get_issue" {
		t.Fatalf("only the tool that is listed once (or twice, the same) stays: %v", s.Status.Tools)
	}
	// still there on the next pass that does not read again
	r.ToolsRefresh = time.Hour
	if c := read(); c == nil || c.Reason != "DuplicateToolName" {
		t.Fatalf("the reason must stay while the list is not read again: %+v", c)
	}
	r.ToolsRefresh = time.Nanosecond
	list = []v1.Tool{{Name: "create_issue", Fingerprint: "c1"}, {Name: "get_issue", Fingerprint: "g1"}}
	if c := read(); c != nil || len(s.Status.Tools) != 2 {
		t.Fatalf("the reason must go with the duplicate: %+v %v", c, s.Status.Tools)
	}
}

// A status that already has a name twice (written by an older version, or the first answer of an image server) is cleaned before anything is
// pinned: the first-use copy of the pins must not approve two definitions of one name.
func TestPinTools_NameTwiceIsNotPinned(t *testing.T) {
	s := &v1.Server{Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "export", Fingerprint: "e1"}, {Name: "export", Fingerprint: "e2"}, {Name: "get", Fingerprint: "g"}, {Name: "get", Fingerprint: "g"}}}}
	pinTools(s)
	if len(s.Status.Tools) != 1 || s.Status.Tools[0].Name != "get" || len(s.Status.ApprovedTools) != 1 || s.Status.ApprovedTools[0].Name != "get" {
		t.Errorf("tools %v pins %v", s.Status.Tools, s.Status.ApprovedTools)
	}
}
