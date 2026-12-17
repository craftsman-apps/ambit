package guard

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/extmcp"
	"google.golang.org/protobuf/types/known/structpb"
)

// Issue 949: on a pinned server with tools, a name in neither the approved nor the current map is unknown. The
// guard leaves that refusal to the gateway's access check: an empty name, no arguments and the unknownTool
// metadata that the access policy checks. It is not a pin error and does not get a call ID.
func TestUnknownToolIsDeferredToTheAccessCheck(t *testing.T) {
	g := &Guard{Pins: fakePins{"crm": {{"get_customer": good}, {"get_customer": good, "new_tool": "n1"}}}, Rules: brokenRules{}, Masker: Builtin{}}
	for _, body := range []string{
		`{"name":"nosuch","arguments":{"id":"42"}}`,
		`{"name":"nosuch","arguments":{"region":"us"}}`, // would break a rule, but is never checked or passed on
		`{"name":"nosuch"}`,
	} {
		res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(body)})
		if err != nil {
			t.Fatal(err)
		}
		if res.GetError() != nil || res.GetPass() != nil {
			t.Fatalf("%s: want Mutated, got %v", body, res)
		}
		if got := string(res.GetMutated()); got != `{"name":"","arguments":{}}` {
			t.Errorf("%s: mutated params %q, want exactly empty name and arguments", body, got)
		}
		md := res.GetMetadata()
		if md == nil {
			t.Fatalf("%s: no metadata", body)
		}
		f := md.GetFields()
		if len(f) != 1 || f["unknownTool"].GetStringValue() != "1" {
			t.Errorf("%s: metadata %v, want only unknownTool=1", body, f)
		}
		if _, ok := f["callId"]; ok {
			t.Errorf("%s: unknown tool got a callId", body)
		}
	}
}

// A changed, listed-but-unapproved, approved-but-removed or two-definition name still gets today's pin refusal.
func TestKnownNamesKeepTheirPinRefusals(t *testing.T) {
	cases := []struct {
		name     string
		approved map[string]string
		current  map[string]string
		tool     string
	}{
		{"changed", map[string]string{"get_customer": good}, map[string]string{"get_customer": "different"}, "get_customer"},
		{"listed but unapproved", map[string]string{"get_customer": good}, map[string]string{"get_customer": good, "new_tool": "n1"}, "new_tool"},
		{"approved but removed", map[string]string{"get_customer": good, "old_tool": "o1"}, map[string]string{"get_customer": good}, "old_tool"},
		{"two definitions", map[string]string{"get_customer": good, "export": "e1"}, map[string]string{"get_customer": good, "export": ""}, "export"},
	}
	for _, c := range cases {
		g := &Guard{Pins: fakePins{"crm": {c.approved, c.current}}, Masker: Builtin{}}
		res, _ := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"` + c.tool + `","arguments":{}}`)})
		if res.GetError() == nil || res.GetMutated() != nil || !strings.Contains(res.GetError().Reason, "approve it again") {
			t.Errorf("%s: want the changed-since-approved refusal, got %v", c.name, res)
		}
	}
}

// A server whose approved and current maps are both empty (not read, or unreadable) keeps the fail-closed
// "no approved tool definitions" refusal, not the unknown-name path.
func TestEmptyServerKeepsNoApprovedDefinitionsRefusal(t *testing.T) {
	g := &Guard{Pins: fakePins{"crm": {{}, {}}}, Masker: Builtin{}}
	res, _ := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"nosuch","arguments":{}}`)})
	if res.GetError() == nil || res.GetMutated() != nil || !strings.Contains(res.GetError().Reason, "no approved tool definitions") {
		t.Fatalf("empty server: want no-approved refusal, got %v", res)
	}
}

// An approved tool passes with the call ID and tool metadata, and an unpinned server passes as before.
func TestKnownApprovedToolStillPasses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		g      *Guard
		pinned bool
	}{
		{"pinned", &Guard{Pins: pins, Masker: Builtin{}}, true},
		{"unpinned", &Guard{Pins: fakePins{}, Masker: Builtin{}}, false},
	} {
		res, _ := tc.g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"get_customer","arguments":{}}`)})
		if res.GetPass() == nil {
			t.Fatalf("%s: approved call refused: %v", tc.name, res)
		}
		if tc.pinned {
			md := res.GetMetadata().GetFields()
			if md["callId"].GetStringValue() == "" || md["tool"].GetStringValue() != "get_customer" {
				t.Errorf("%s: approved call metadata: %v", tc.name, md)
			}
		}
	}
}

// The deferred-tool log line names the server and tool, never an argument.
func TestUnknownToolLogLineHoldsNoArguments(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	g := &Guard{Pins: fakePins{"crm": {{"get_customer": good}, {"get_customer": good}}}, Masker: Builtin{}}
	if res, _ := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"nosuch","arguments":{"id":"SECRET-ARG"}}`)}); res.GetMutated() == nil {
		t.Fatalf("not the unknown path: %v", res)
	}
	line := buf.String()
	if !strings.Contains(line, "deferred to the access check") || !strings.Contains(line, "server=crm") || !strings.Contains(line, "tool=nosuch") {
		t.Errorf("log: %q", line)
	}
	if strings.Contains(line, "SECRET-ARG") || strings.Contains(line, "arguments") {
		t.Errorf("the log line holds arguments: %q", line)
	}
}

// Issue 1088: when no AccessRule grants the tool to the caller, a pin failure of any kind (changed, unapproved,
// once-approved or both pin maps empty) is deferred like an unknown name, so the caller gets "unknown resource" and
// not the pin text. A caller whose rule grants the tool or the whole server keeps the pin text.
func TestPinFailuresNoRuleGrantsAreDeferred(t *testing.T) {
	call := func(pins fakePins, rules Rules, md *structpb.Struct, tool string) *extmcp.McpRequestResult {
		g := &Guard{Pins: pins, Rules: rules, Masker: Builtin{}}
		res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call",
			MetadataContext: md, McpRequest: []byte(`{"name":"` + tool + `","arguments":{}}`)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	salesRules := fakeRules{{Rule: "eng-crm", Groups: []string{"eng"}, Tools: []string{"get_customer"}}}
	sales := groupsMeta("user03@example.com", "sales")
	for _, tc := range []struct {
		name     string
		pins     fakePins
		tool     string
		rules    Rules
		md       *structpb.Struct
		deferred bool // true: Mutated + unknownTool; false: pin error containing part
		part     string
	}{
		{"changed tool, caller has no rule", fakePins{"crm": {{"get_customer": good}, {"get_customer": "different"}}}, "get_customer", salesRules, sales, true, ""},
		{"listed but unapproved tool, caller has no rule", fakePins{"crm": {{"get_customer": good}, {"get_customer": good, "new_tool": "n1"}}}, "new_tool", salesRules, sales, true, ""},
		{"once-approved removed tool, caller has no rule", fakePins{"crm": {{"get_customer": good, "old_tool": "o1"}, {"get_customer": good}}}, "old_tool", salesRules, sales, true, ""},
		{"empty pin maps, caller has no rule", fakePins{"crm": {{}, {}}}, "get_customer", salesRules, sales, true, ""},
		{"changed tool, caller's rule grants the tool", fakePins{"crm": {{"get_customer": good}, {"get_customer": "different"}}}, "get_customer",
			fakeRules{{Rule: "eng-crm", Groups: []string{"eng"}, Tools: []string{"get_customer"}}}, groupsMeta("user01@example.com", "eng"), false, "approve it again"},
		{"changed tool, caller's rule grants the whole server", fakePins{"crm": {{"get_customer": good}, {"get_customer": "different"}}}, "get_customer",
			fakeRules{{Rule: "eng-crm", Groups: []string{"eng"}}}, groupsMeta("user01@example.com", "eng"), false, "approve it again"},
		{"empty pin maps, caller's rule grants the whole server", fakePins{"crm": {{}, {}}}, "get_customer",
			fakeRules{{Rule: "eng-crm", Groups: []string{"eng"}}}, groupsMeta("user01@example.com", "eng"), false, "no approved tool definitions"},
		{"changed tool, groups metadata missing", fakePins{"crm": {{"get_customer": good}, {"get_customer": "different"}}}, "get_customer",
			salesRules, nil, false, "approve it again"},
		{"changed tool, rules unreadable", fakePins{"crm": {{"get_customer": good}, {"get_customer": "different"}}}, "get_customer",
			brokenRules{}, sales, false, "approve it again"},
	} {
		res := call(tc.pins, tc.rules, tc.md, tc.tool)
		if tc.deferred {
			if res.GetError() != nil || res.GetMutated() == nil || string(res.GetMutated()) != `{"name":"","arguments":{}}` {
				t.Errorf("%s: want the unknown-name path (Mutated, no error), got %v", tc.name, res)
			}
			f := res.GetMetadata().GetFields()
			if len(f) != 1 || f["unknownTool"].GetStringValue() != "1" {
				t.Errorf("%s: metadata %v, want only unknownTool=1", tc.name, f)
			}
			continue
		}
		if res.GetError() == nil || res.GetMutated() != nil || !strings.Contains(res.GetError().Reason, tc.part) {
			t.Errorf("%s: want pin refusal containing %q, got %v", tc.name, tc.part, res)
		}
	}
}
