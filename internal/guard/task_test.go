package guard

import (
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/extmcp"
)

// Issue 941: before any default server supports MCP tasks, a tools/call that carries the task parameter is refused
// with PERMISSION_DENIED and a fixed reason, before the pin and access-rule checks. The other tests prove that a
// call without the task parameter still reaches those checks.
func TestTaskAugmentedCallIsRefusedFirst(t *testing.T) {
	// An empty pinned server and broken rules would each refuse a normal call with their own reason: the task
	// refusal must come first, so it proves the check is the first thing the guard does with a tool call.
	g := &Guard{Pins: fakePins{"crm": {{}, {}}}, Rules: brokenRules{}, Masker: Builtin{}}
	for _, body := range []string{
		`{"name":"get_customer","arguments":{},"task":{"ttl":60000}}`,
		`{"name":"get_customer","arguments":{},"task":null}`,
		`{"name":"get_customer","task":{}}`,
	} {
		res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(body)})
		if err != nil || res.GetError() == nil {
			t.Fatalf("%s: want a refusal, got %v (%v)", body, res, err)
		}
		e := res.GetError()
		if e.Code != extmcp.AuthorizationError_PERMISSION_DENIED || e.Reason != taskRefusal {
			t.Errorf("%s: got code %v reason %q, want PERMISSION_DENIED %q", body, e.Code, e.Reason, taskRefusal)
		}
	}
	// Without the task parameter the same pinned server refuses for its own reason, not the task text.
	res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"get_customer","arguments":{}}`)})
	if err != nil || res.GetError() == nil || !strings.Contains(res.GetError().Reason, "has no approved tool definitions") {
		t.Fatalf("call without task: got %v (%v)", res, err)
	}
	// A normal approved call still passes.
	ok := &Guard{Pins: pins, Masker: Builtin{}}
	res, err = ok.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"get_customer","arguments":{}}`)})
	if err != nil || res.GetPass() == nil {
		t.Fatalf("approved call without task refused: %v (%v)", res, err)
	}
}
