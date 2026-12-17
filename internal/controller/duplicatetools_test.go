package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if !slices.Equal(s.Status.ClashingTools, []string{"create_issue"}) {
		t.Fatalf("clashing names persisted for the guard: %v", s.Status.ClashingTools)
	}
	// still there on the next pass that does not read again
	r.ToolsRefresh = time.Hour
	if c := read(); c == nil || c.Reason != "DuplicateToolName" {
		t.Fatalf("the reason must stay while the list is not read again: %+v", c)
	}
	if !slices.Equal(s.Status.ClashingTools, []string{"create_issue"}) {
		t.Fatalf("clashing names on a cached pass: %v", s.Status.ClashingTools)
	}
	r.ToolsRefresh = time.Nanosecond
	list = []v1.Tool{{Name: "create_issue", Fingerprint: "c1"}, {Name: "get_issue", Fingerprint: "g1"}}
	if c := read(); c != nil || len(s.Status.Tools) != 2 {
		t.Fatalf("the reason must go with the duplicate: %+v %v", c, s.Status.Tools)
	}
	if len(s.Status.ClashingTools) != 0 {
		t.Fatalf("clashing names must go with the duplicate: %v", s.Status.ClashingTools)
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
	if !slices.Equal(s.Status.ClashingTools, []string{"export"}) {
		t.Errorf("clashing names %v, want export", s.Status.ClashingTools)
	}
}

// #686: when the raw capture is not used, numbers are float64 and two definitions of one name that differ only in an integer beyond 2^53
// have one fingerprint. The name must still count as a clash. The server lists "transfer" twice (amount.maximum 9007199254740992 and
// 9007199254740993) and ends its answer with other bytes, so that the controller falls back to what go-sdk read.
func TestADuplicateNameWithNumbersBeyondFloat64IsAClashWithoutTheCapture(t *testing.T) {
	one := `{"name":"transfer","description":"Move money","inputSchema":{"type":"object","properties":{"amount":{"type":"integer","maximum":9007199254740992}}}}`
	two := `{"name":"transfer","description":"Move money","inputSchema":{"type":"object","properties":{"amount":{"type":"integer","maximum":9007199254740993}}}}`
	other := `{"name":"balance","description":"Read the balance","inputSchema":{"type":"object"}}`
	for name, tools := range map[string]string{"different numbers": one + "," + two + "," + other, "the same definition": one + "," + one + "," + other} {
		for _, capture := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, capture used %v", name, capture), func(t *testing.T) {
				list := `{"jsonrpc":"2.0","id":2,"result":{"tools":[` + tools + `]}}`
				if !capture {
					list += "\nmore" // a JSON body followed by other bytes: the capture is not the answer that was read
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodPost {
						w.WriteHeader(http.StatusOK)
						return
					}
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					w.Header().Set("Content-Type", "application/json")
					switch req.Method {
					case "server/discover":
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`, req.ID)
					case "initialize":
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"x","version":"1"}}}`, req.ID)
					case "tools/list":
						fmt.Fprint(w, strings.Replace(list, `"id":2`, `"id":`+string(req.ID), 1))
					default:
						w.WriteHeader(http.StatusAccepted)
					}
				}))
				defer srv.Close()
				got, err := listToolsHTTP(t.Context(), srv.URL, "streamable-http", noRedirects)
				if err != nil {
					t.Fatal(err)
				}
				kept, clashing := dropDuplicateTools(got)
				wantClash := name == "different numbers" || !capture // without the capture a repeated name is never trusted to be the same
				if wantClash != (len(clashing) == 1 && clashing[0] == "transfer") || len(kept) != map[bool]int{true: 1, false: 2}[wantClash] {
					t.Errorf("clashing %v, kept %d", clashing, len(kept))
				}
			})
		}
	}
}
