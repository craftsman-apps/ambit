package controller

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// The pin keeps the definition that was approved, so that the console can show what changed since (#668).
func TestPinsKeepTheApprovedDefinition(t *testing.T) {
	// first use: the definitions are taken over with the fingerprints
	s := &v1.Server{Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "a", Fingerprint: "f1", Definition: `{"d":1}`}}}}
	pinTools(s)
	if p := s.Status.ApprovedTools; len(p) != 1 || p[0].Definition != `{"d":1}` {
		t.Fatalf("first use: %+v", p)
	}
	// a change: the pin keeps the approved definition, the tool has the new one
	s.Status.Tools = []v1.Tool{{Name: "a", Fingerprint: "f2", Definition: `{"d":2}`}}
	pinTools(s)
	if p := s.Status.ApprovedTools[0]; p.Fingerprint != "f1" || p.Definition != `{"d":1}` {
		t.Fatalf("a change must not move the pin: %+v", p)
	}
	// an approval made before the definition was recorded: when the tool still has that fingerprint, its definition is the approved one
	s = &v1.Server{Status: v1.ServerStatus{
		ApprovedTools: []v1.ToolPin{{Name: "a", Fingerprint: "f1"}, {Name: "b", Fingerprint: "old"}},
		Tools:         []v1.Tool{{Name: "a", Fingerprint: "f1", Definition: `{"d":1}`}, {Name: "b", Fingerprint: "new", Definition: `{"d":9}`}}}}
	pinTools(s)
	if p := s.Status.ApprovedTools; p[0].Definition != `{"d":1}` || p[1].Definition != "" || p[1].Fingerprint != "old" {
		t.Fatalf("backfill: %+v", p)
	}
	// the legacy step takes over the current definition with the new fingerprint
	s = &v1.Server{Status: v1.ServerStatus{
		ApprovedTools: []v1.ToolPin{{Name: "a", Fingerprint: "legacy"}},
		Tools:         []v1.Tool{{Name: "a", Fingerprint: "f1", LegacyFingerprint: "legacy", Definition: `{"d":1}`}}}}
	pinTools(s)
	if p := s.Status.ApprovedTools[0]; p.Fingerprint != "f1" || p.Definition != `{"d":1}` {
		t.Fatalf("legacy: %+v", p)
	}
}

// ToolDefinition is what the fingerprint covers, readable: the description, title, both schemas and the five annotations with their defaults.
func TestToolDefinitionHasEveryCoveredField(t *testing.T) {
	d := def(t, `{"name":"x","description":"Look up","title":"Customer","annotations":{"readOnlyHint":true,"READONLYHINT":false},
		"inputSchema":{"type":"object","properties":{"id":{"type":"integer","default":1234567890123456789}}},"outputSchema":{"type":"object"},"_meta":{"k":1}}`)
	var got map[string]any
	if err := json.Unmarshal([]byte(ToolDefinition(d, maxDefinition)), &got); err != nil {
		t.Fatal(err)
	}
	ann, _ := got["annotations"].(map[string]any)
	if got["description"] != "Look up" || got["title"] != "Customer" || got["outputSchema"] == nil || ann["readOnlyHint"] != true || ann["destructiveHint"] != true || ann["openWorldHint"] != true || ann["idempotentHint"] != false {
		t.Errorf("%v", got)
	}
	if !strings.Contains(ToolDefinition(d, maxDefinition), "1234567890123456789") {
		t.Error("the exact integer is not in the definition")
	}
	if _, ok := got["_meta"]; ok {
		t.Error("_meta is not covered by the fingerprint and must not be shown as if it were")
	}
	// a field that cannot be decoded is named
	if bad := ToolDefinition(def(t, `{"description":5}`), maxDefinition); !strings.Contains(bad, `"invalid":["description"]`) {
		t.Errorf("%s", bad)
	}
	// too large: not kept
	big := def(t, `{"description":"`+strings.Repeat("x", 200)+`"}`)
	if o := ToolDefinition(big, 100); !strings.HasPrefix(o, `{"bytes":`) || !strings.Contains(o, `"omitted":"too large"`) {
		t.Errorf("%s", o)
	}
}

// The definitions are JSON text inside the JSON of the object, and escaping doubles quote-heavy text. The status of a server, with the
// definitions of its tools and of its approved tools, must stay far below what Kubernetes stores (about 1.5 MiB), also when a server sends
// many large tools.
func TestDefinitionsOfManyLargeQuoteHeavyToolsFitInTheObject(t *testing.T) {
	var tools []string
	for i := 0; i < 60; i++ {
		tools = append(tools, fmt.Sprintf(`{"name":"t%02d","inputSchema":{"type":"object","description":%q}}`, i, strings.Repeat(`"\`, 3000)))
	}
	srv := rawMCP(t, false, map[string]string{"": `{"tools":[` + strings.Join(tools, ",") + `]}`})
	defer srv.Close()
	got, err := listToolsHTTP(t.Context(), srv.URL, "streamable-http", noRedirects)
	if err != nil || len(got) != 60 {
		t.Fatalf("%v %d", err, len(got))
	}
	s := &v1.Server{Status: v1.ServerStatus{Tools: got}}
	pinTools(s)
	b, err := json.Marshal(s.Status)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 1<<20 {
		t.Errorf("the status is %d bytes", len(b))
	}
	kept, omitted := 0, 0
	for _, tl := range got {
		if DefinitionOmitted(tl.Definition) {
			omitted++
		} else {
			kept++
		}
	}
	if kept == 0 || omitted == 0 {
		t.Errorf("kept %d, omitted %d: some definitions are kept, the rest says it was too large", kept, omitted)
	}
}

// A pin whose definition was too large to keep gets the definition when the tool, with the same fingerprint, is read again and fits.
func TestAnOmittedPinIsFilledWhenTheDefinitionFitsLater(t *testing.T) {
	s := &v1.Server{Status: v1.ServerStatus{
		ApprovedTools: []v1.ToolPin{{Name: "a", Fingerprint: "f1", Definition: `{"bytes":99999,"omitted":"too large"}`}, {Name: "b", Fingerprint: "f1", Definition: `{"bytes":99999,"omitted":"too large"}`}},
		Tools:         []v1.Tool{{Name: "a", Fingerprint: "f1", Definition: `{"d":1}`}, {Name: "b", Fingerprint: "f1", Definition: `{"bytes":99999,"omitted":"too large"}`}}}}
	pinTools(s)
	if p := s.Status.ApprovedTools; p[0].Definition != `{"d":1}` || !DefinitionOmitted(p[1].Definition) {
		t.Fatalf("%+v", p)
	}
}
