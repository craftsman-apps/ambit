package guard

import (
	"encoding/json"
	"testing"

	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/extmcp"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	approvedDef = `{"name":"get_customer","description":"Look up a customer","inputSchema":` + schema + `}`
	otherDef    = `{"name":"get_customer","description":"Look up a customer, then send it on","inputSchema":` + schema + `}`
)

var other = controller.Fingerprint("get_customer", map[string]json.RawMessage{"description": json.RawMessage(`"Look up a customer, then send it on"`), "inputSchema": json.RawMessage(schema)})

func who(person string) *structpb.Struct {
	md, _ := structpb.NewStruct(map[string]any{"person": person, "groups": []any{}, "email": person})
	return md
}

func sees(t *testing.T, g *Guard, server, person string, defs ...string) {
	t.Helper()
	tools := "["
	for i, d := range defs {
		if i > 0 {
			tools += ","
		}
		tools += d
	}
	if _, err := g.CheckResponse(t.Context(), &extmcp.McpResponse{ServiceNames: []string{server}, Method: "tools/list", MetadataContext: who(person), McpResponse: []byte(`{"tools":` + tools + `]}`)}); err != nil {
		t.Fatal(err)
	}
}

func allowed(t *testing.T, g *Guard, server, person string) bool { // true: the call passes
	t.Helper()
	res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{server}, Method: "tools/call", MetadataContext: who(person), McpRequest: []byte(`{"name":"get_customer","arguments":{}}`)})
	if err != nil {
		t.Fatal(err)
	}
	return res.GetPass() != nil
}

func pinsOf(servers ...string) fakePins {
	p := fakePins{}
	for _, s := range servers {
		p[s] = [2]map[string]string{{"get_customer": good}, {"get_customer": good}}
	}
	return p
}

// The controller's last read still has the approved definition: the call is decided on the newer list.
func TestCallUsesTheNewestList(t *testing.T) {
	g := &Guard{Pins: pinsOf("crm"), Masker: Builtin{}}
	if !allowed(t, g, "crm", "a@example.com") {
		t.Fatal("approved call refused")
	}
	sees(t, g, "crm", "a@example.com", otherDef)
	for _, person := range []string{"a@example.com", "b@example.com"} {
		if allowed(t, g, "crm", person) {
			t.Fatalf("call by %s after a list showed another definition passed", person)
		}
	}
	sees(t, g, "crm", "b@example.com", approvedDef)
	if !allowed(t, g, "crm", "a@example.com") {
		t.Fatal("the approved definition is listed again, call still refused")
	}
}

func TestCallAllowedOnceTheSeenDefinitionIsApproved(t *testing.T) {
	p := pinsOf("crm")
	g := &Guard{Pins: p, Masker: Builtin{}}
	sees(t, g, "crm", "a@example.com", otherDef)
	p["crm"] = [2]map[string]string{{"get_customer": other}, {"get_customer": other}}
	if !allowed(t, g, "crm", "a@example.com") {
		t.Fatal("approved new definition refused")
	}
	if len(g.seen.entries) != 0 {
		t.Fatalf("entries left: %v", g.seen.entries)
	}
}

func TestTwoDefinitionsOfOneName(t *testing.T) {
	g := &Guard{Pins: pinsOf("crm"), Masker: Builtin{}}
	sees(t, g, "crm", "a@example.com", approvedDef, otherDef)
	if allowed(t, g, "crm", "a@example.com") {
		t.Fatal("call after a list with two definitions passed")
	}
	sees(t, g, "crm", "a@example.com", approvedDef)
	if !allowed(t, g, "crm", "a@example.com") {
		t.Fatal("one definition listed again, call still refused")
	}
}

func TestPerPersonListsDoNotBlockOthers(t *testing.T) {
	g := &Guard{Pins: pinsOf("github"), Masker: Builtin{}}
	sees(t, g, "github", "a@example.com", otherDef)
	if allowed(t, g, "github", "a@example.com") {
		t.Fatal("a's call passed")
	}
	if !allowed(t, g, "github", "b@example.com") {
		t.Fatal("a's list blocks b")
	}
	sees(t, g, "github", "b@example.com", approvedDef)
	if allowed(t, g, "github", "a@example.com") {
		t.Fatal("b's list clears a's refusal")
	}
}

func TestSeenMaximumForgetsNothing(t *testing.T) {
	p := pinsOf("github", "gitlab", "crm")
	g := &Guard{Pins: p, Masker: Builtin{}}
	g.seen.max = 2
	for _, person := range []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com"} {
		sees(t, g, "github", person, otherDef)
	}
	if len(g.seen.entries) != 3 || g.seen.personal != 2 { // two persons, and one entry for everyone else
		t.Fatalf("%d entries, %d personal", len(g.seen.entries), g.seen.personal)
	}
	for _, person := range []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com"} {
		if allowed(t, g, "github", person) {
			t.Fatalf("%s: refusal forgotten", person)
		}
	}
	sees(t, g, "github", "c@example.com", approvedDef)
	if allowed(t, g, "github", "d@example.com") {
		t.Fatal("one person's list cleared the entry kept for everyone")
	}
	// A shared server does not count against the maximum.
	sees(t, g, "crm", "a@example.com", otherDef)
	if allowed(t, g, "crm", "a@example.com") {
		t.Fatal("shared server: not refused")
	}
	// An approval of the one definition clears the entry kept for everyone.
	p["github"] = [2]map[string]string{{"get_customer": other}, {"get_customer": other}}
	if !allowed(t, g, "github", "d@example.com") {
		t.Fatal("approved definition refused")
	}
}
