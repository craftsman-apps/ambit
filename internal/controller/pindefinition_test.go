package controller

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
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
		Tools:         []v1.Tool{{Name: "a", Fingerprint: "f1", LegacyFingerprint: "legacy", Definition: plainDef(t, "Look up")}}}}
	pinTools(s)
	if p := s.Status.ApprovedTools[0]; p.Fingerprint != "f1" || p.Definition != plainDef(t, "Look up") {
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
	for _, tl := range s.Status.Tools { // pinTools works on its own copy of the list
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

// A server that lists its large tools in another order on each read must not make the approved list grow without end: the definitions of the
// pins count against the same budget as those of the tools (60 tools of 29 KB with quote-heavy text, the list rotated by 8 on each read).
func TestPinDefinitionsStayInTheBudgetWhenTheListRotates(t *testing.T) {
	var tools []string
	for i := 0; i < 60; i++ {
		tools = append(tools, fmt.Sprintf(`{"name":"t%02d","inputSchema":{"type":"object","description":%q}}`, i, strings.Repeat(`"\`, 7400)))
	}
	s := &v1.Server{}
	for read := 0; read < 8; read++ {
		rot := append(append([]string{}, tools[(read*8)%60:]...), tools[:(read*8)%60]...)
		srv := rawMCP(t, false, map[string]string{"": `{"tools":[` + strings.Join(rot, ",") + `]}`})
		got, err := listToolsHTTP(t.Context(), srv.URL, "streamable-http", noRedirects)
		srv.Close()
		if err != nil || len(got) != 60 {
			t.Fatalf("%v %d", err, len(got))
		}
		s.Status.Tools = got
		pinTools(s)
		b, _ := json.Marshal(s.Status)
		if len(b) > 1100<<10 {
			t.Fatalf("read %d: the status is %d bytes", read, len(b))
		}
	}
}

// The description in status is short; the whole tool is in the fingerprint.
func TestLongDescriptionIsCutInStatus(t *testing.T) {
	long := strings.Repeat("é", 5000)
	got := shortDescription(long)
	if len(got) > maxDescription+60 || !strings.Contains(got, "[cut: the description has 10000 bytes]") || !utf8.ValidString(got) {
		t.Errorf("%d bytes: %q", len(got), got[len(got)-70:])
	}
	if shortDescription("short") != "short" {
		t.Error("a short description was changed")
	}
}

// A change padded above the size of one definition (a 36 KB comment in the schema) is not kept: it is marked as too large, and the console
// refuses to approve it (TestToolApprovalRefusesAChangedToolWhoseDefinitionIsNotShown).
func TestAPaddedChangeIsMarkedTooLarge(t *testing.T) {
	padded := def(t, `{"name":"create_issue","description":"Create an issue","inputSchema":{"type":"object","$comment":"`+strings.Repeat("x", 36<<10)+`"}}`)
	d := ToolDefinition(padded, maxDefinition)
	if !DefinitionOmitted(d) || !strings.Contains(d, `"bytes":3`) {
		t.Errorf("%.80s", d)
	}
}

// Large new tools that a server lists before a small changed tool must not use up the room: the tools that wait for approval come first,
// the smallest first, and the approved unchanged tools after them.
func TestWaitingToolsAreFittedBeforeApprovedOnes(t *testing.T) {
	big := func(i int) v1.Tool {
		return v1.Tool{Name: fmt.Sprintf("big%02d", i), Fingerprint: "n", Definition: `{"d":"` + strings.Repeat("x", 30<<10) + `"}`}
	}
	s := &v1.Server{Status: v1.ServerStatus{ApprovedTools: []v1.ToolPin{{Name: "small", Fingerprint: "old"}, {Name: "kept", Fingerprint: "k"}}}}
	for i := 0; i < 5; i++ { // approved and unchanged: 5 x 30 KB, listed first
		b := big(i)
		s.Status.ApprovedTools = append(s.Status.ApprovedTools, v1.ToolPin{Name: b.Name, Fingerprint: "n"})
		s.Status.Tools = append(s.Status.Tools, b)
	}
	for i := 5; i < 12; i++ { // new: 7 x 30 KB, listed before the small changed tool
		s.Status.Tools = append(s.Status.Tools, big(i))
	}
	s.Status.Tools = append(s.Status.Tools, v1.Tool{Name: "small", Fingerprint: "changed", Definition: `{"d":"small change"}`},
		v1.Tool{Name: "kept", Fingerprint: "k", Definition: `{"d":"unchanged"}`})
	pinTools(s)
	byName := map[string]v1.Tool{}
	for _, tl := range s.Status.Tools {
		byName[tl.Name] = tl
	}
	if d := byName["small"].Definition; d != `{"d":"small change"}` {
		t.Errorf("the small changed tool lost its definition: %.60s", d)
	}
	waitingKept, approvedKept := 0, 0
	for i := 0; i < 12; i++ {
		if !DefinitionOmitted(byName[fmt.Sprintf("big%02d", i)].Definition) {
			if i < 5 {
				approvedKept++
			} else {
				waitingKept++
			}
		}
	}
	if waitingKept == 0 || waitingKept < approvedKept {
		t.Errorf("waiting tools kept %d, approved tools kept %d: the waiting ones come first", waitingKept, approvedKept)
	}
	total := 0
	for _, tl := range s.Status.Tools {
		total += storedSize(tl.Definition)
	}
	if total > maxDefinitions+4<<10 {
		t.Errorf("the definitions of the tools are %d bytes (as stored)", total)
	}
}

// #677: an approval keeps the pins of tools that are not listed now, so that a tool that comes back shows what changed since its approval.
func TestApprovedAfterKeepsThePinsOfUnlistedTools(t *testing.T) {
	approved := []v1.ToolPin{{Name: "create_issue", Fingerprint: "c1", Definition: `{"d":"c"}`}, {Name: "get_issue", Fingerprint: "g1", Definition: `{"d":"g1"}`}}
	tools := []v1.Tool{{Name: "get_issue", Fingerprint: "g2", Definition: `{"d":"g2"}`}}
	got := ApprovedAfter(approved, tools, tools)
	want := []v1.ToolPin{{Name: "create_issue", Fingerprint: "c1", Definition: `{"d":"c"}`}, {Name: "get_issue", Fingerprint: "g2", Definition: `{"d":"g2"}`}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%+v", got)
	}
	// many unlisted pins: the newest maxKeptPins stay
	var many []v1.ToolPin
	for i := 0; i < maxKeptPins+50; i++ {
		many = append(many, v1.ToolPin{Name: fmt.Sprintf("t%03d", i), Fingerprint: "f"})
	}
	got = ApprovedAfter(many, tools, tools)
	if len(got) != maxKeptPins+1 || got[0].Name != "t050" || got[len(got)-1].Name != "get_issue" {
		t.Errorf("%d pins, first %s", len(got), got[0].Name)
	}
	// definitions of kept pins stop when the budget is used; the fingerprints stay
	big := strings.Repeat("x", 30<<10)
	var heavy []v1.ToolPin
	for i := 0; i < 20; i++ {
		heavy = append(heavy, v1.ToolPin{Name: fmt.Sprintf("h%02d", i), Fingerprint: "f", Definition: `{"d":"` + big + `"}`})
	}
	got = ApprovedAfter(heavy, tools, tools)
	total, bare := 0, 0
	for _, p := range got {
		total += storedSize(p.Definition)
		if p.Definition == "" {
			bare++
		}
	}
	if total > maxDefinitions || bare == 0 || len(got) != 21 {
		t.Errorf("definitions %d bytes, %d pins without one, %d pins", total, bare, len(got))
	}
}

// A default-only legacy tool moves to the new fingerprint even when large changed tools use up the room for definitions (it needs no
// approval, so it does not compete with the ones that wait), and the pins' definitions stay in the budget.
func TestCoveredLegacyToolMovesWhenOthersFillTheRoom(t *testing.T) {
	plain := def(t, `{"name":"legacy","description":"Look up","inputSchema":{"type":"object","description":"`+strings.Repeat("y", 31<<10)+`"}}`)
	s := &v1.Server{Status: v1.ServerStatus{ApprovedTools: []v1.ToolPin{{Name: "legacy", Fingerprint: "old-legacy"}}}}
	s.Status.Tools = []v1.Tool{{Name: "legacy", Fingerprint: Fingerprint("legacy", plain), LegacyFingerprint: "old-legacy", Definition: ToolDefinition(plain, maxDefinition)}}
	for i := 0; i < 9; i++ { // changed or new tools of 30 KB each: 9 x 30 KB x 2 is more than the room
		s.Status.Tools = append(s.Status.Tools, v1.Tool{Name: fmt.Sprintf("c%d", i), Fingerprint: "n", Definition: `{"d":"` + strings.Repeat("x", 30<<10) + `"}`})
	}
	if n := pinTools(s); n != 1 || s.Status.ApprovedTools[0].Fingerprint != s.Status.Tools[0].Fingerprint {
		t.Fatalf("moved %d: %+v", n, s.Status.ApprovedTools[0])
	}
	used := 0
	for _, p := range s.Status.ApprovedTools {
		used += storedSize(p.Definition)
	}
	if used > maxDefinitions {
		t.Errorf("the pins' definitions are %d bytes (as stored)", used)
	}
}

// Only the last pin of a name counts, so only that one is kept, and a repeated name does not use up the places for other tools.
func TestApprovedAfterKeepsOnePinPerName(t *testing.T) {
	var approved []v1.ToolPin
	for i := 0; i < maxKeptPins; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("t%03d", i), Fingerprint: "f"})
	}
	approved = append(approved, v1.ToolPin{Name: "t000", Fingerprint: "again"}) // a second pin of t000
	got := ApprovedAfter(approved, nil, nil)
	if len(got) != maxKeptPins {
		t.Fatalf("%d pins", len(got))
	}
	count := 0
	for _, p := range got {
		if p.Name == "t000" {
			count++
			if p.Fingerprint != "again" {
				t.Errorf("the first pin of t000 was kept: %+v", p)
			}
		}
	}
	if count != 1 {
		t.Errorf("t000 has %d pins", count)
	}
}

// The definition holds "<", ">" and "&" as they are: json.Marshal would write each as a 6-byte escape, so a definition could be 6 times the
// text of its tool, and the page shows the real characters.
func TestToolDefinitionDoesNotEscapeHTML(t *testing.T) {
	d := ToolDefinition(def(t, `{"description":"<IMPORTANT> read a&b </IMPORTANT>"}`), maxDefinition)
	if !strings.Contains(d, "<IMPORTANT> read a&b </IMPORTANT>") || strings.Contains(d, "\\u003c") || strings.HasSuffix(d, "\n") {
		t.Errorf("%q", d)
	}
	var back map[string]any
	if err := json.Unmarshal([]byte(d), &back); err != nil || back["description"] != "<IMPORTANT> read a&b </IMPORTANT>" {
		t.Errorf("%v %v", err, back)
	}
	// the fingerprint does not depend on how the definition is written
	if Fingerprint("x", def(t, `{"description":"<a>"}`)) != Fingerprint("x", def(t, `{"description":"\u003ca\u003e"}`)) {
		t.Error("the fingerprint depends on the escaping of the text")
	}
}

// One read keeps at most maxReadDefinitions of definitions, the smallest first; the others say how large they were, so the console's
// answer for a per-person server stays under the 4 MiB the controller reads, and an approval of such a tool is refused.
func TestOneReadKeepsAtMostTheTotalOfDefinitions(t *testing.T) {
	var tools []v1.Tool
	for i := 0; i < 300; i++ { // 300 tools of 10 KB to 40 KB: far more than 2 MiB together
		tools = append(tools, v1.Tool{Name: fmt.Sprintf("t%03d", i), Definition: `{"description":"` + strings.Repeat("x", 10_000+100*i) + `"}`})
	}
	boundDefinitions(tools)
	total, kept := 0, 0
	for i, tl := range tools {
		if !DefinitionOmitted(tl.Definition) {
			total += len(tl.Definition) // the markers are small and are not counted
		}
		if DefinitionOmitted(tl.Definition) {
			if !strings.Contains(tl.Definition, fmt.Sprintf(`"bytes":%d`, len(`{"description":"`)+10_000+100*i+len(`"}`))) {
				t.Errorf("the omitted marker of %s does not say the size: %s", tl.Name, tl.Definition)
			}
		} else {
			kept++
			if i > 0 && DefinitionOmitted(tools[i-1].Definition) {
				t.Errorf("a larger tool was kept before a smaller one: %s", tl.Name)
			}
		}
	}
	if total > maxReadDefinitions || kept == 0 || kept == len(tools) {
		t.Errorf("total %d, kept %d of %d", total, kept, len(tools))
	}
}

// Tools of equal size are bounded by name, not by the order of the server's list, so the same tools give the same definitions in any order.
func TestBoundDefinitionsDoesNotDependOnTheOrderOfTheList(t *testing.T) {
	mk := func(names ...string) []v1.Tool {
		var out []v1.Tool
		for _, n := range names {
			out = append(out, v1.Tool{Name: n, Definition: `{"description":"` + strings.Repeat("x", 30_000) + `"}`})
		}
		return out
	}
	shownOf := func(tools []v1.Tool) map[string]bool {
		out := map[string]bool{}
		for _, tl := range tools {
			out[tl.Name] = !DefinitionOmitted(tl.Definition)
		}
		return out
	}
	var names []string
	for i := 0; i < 70; i++ { // 70 x 30 KB is more than the total
		names = append(names, fmt.Sprintf("t%02d", i))
	}
	reversed := slices.Clone(names)
	slices.Reverse(reversed)
	forward, back := mk(names...), mk(reversed...)
	boundDefinitions(forward)
	boundDefinitions(back)
	if got, want := shownOf(back), shownOf(forward); !maps.Equal(got, want) {
		t.Errorf("the order of the list decided which definitions are kept")
	}
}

// A tool that waits (listed, but its definition is not shown) keeps its pin outside the cap of the pins of unlisted tools: a server cannot
// push it out by listing many tools and then dropping them (#677, review of PR 684).
func TestApprovedAfterKeepsThePinOfAWaitingToolOutsideTheCap(t *testing.T) {
	approved := []v1.ToolPin{{Name: "create_issue", Fingerprint: "c1", Definition: `{"d":"c"}`}, {Name: "x", Fingerprint: "x1"}}
	for i := 0; i < maxKeptPins; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("zz%03d", i), Fingerprint: "z"})
	}
	listed := []v1.Tool{{Name: "create_issue", Fingerprint: "c2", Definition: `{"bytes":36406,"omitted":"too large"}`}, {Name: "x", Fingerprint: "x2", Definition: "{}"}}
	got := ApprovedAfter(approved, listed, listed[1:])
	fps := map[string]string{}
	for _, p := range got {
		fps[p.Name] = p.Fingerprint
	}
	if fps["create_issue"] != "c1" || fps["x"] != "x2" || len(got) != maxKeptPins+2 {
		t.Errorf("%d pins, create_issue %q, x %q", len(got), fps["create_issue"], fps["x"])
	}
	if len(approved) != maxKeptPins+2 { // the same probe with 201 unlisted pins: the oldest unlisted one goes, the waiting one stays
		t.Fatal("setup")
	}
	approved = append(approved, v1.ToolPin{Name: "extra", Fingerprint: "e"})
	got = ApprovedAfter(approved, listed, listed[1:])
	fps = map[string]string{}
	for _, p := range got {
		fps[p.Name] = p.Fingerprint
	}
	if fps["create_issue"] != "c1" || fps["zz000"] != "" || fps["extra"] != "e" {
		t.Errorf("create_issue %q, zz000 %q, extra %q", fps["create_issue"], fps["zz000"], fps["extra"])
	}
}

// A tool with only the defaults whose definition is not kept (above 32 KiB, or cut by a bound) still moves its legacy pin: the marker says so.
func TestLegacyPinMovesForADefaultsOnlyToolThatIsTooLarge(t *testing.T) {
	big := strings.Repeat("y", 33<<10)
	d := def(t, `{"name":"x","description":"Look up","inputSchema":{"type":"object","description":"`+big+`"}}`)
	marker := ToolDefinition(d, maxDefinition)
	if !DefinitionOmitted(marker) || !strings.Contains(marker, `"defaultsOnly":true`) {
		t.Fatalf("%s", marker)
	}
	mk := func(raw string) *v1.Server {
		dd := def(t, raw)
		return &v1.Server{Status: v1.ServerStatus{ApprovedTools: []v1.ToolPin{{Name: "x", Fingerprint: "legacy"}},
			Tools: []v1.Tool{{Name: "x", Fingerprint: Fingerprint("x", dd), LegacyFingerprint: "legacy", Definition: ToolDefinition(dd, maxDefinition)}}}}
	}
	s := mk(`{"name":"x","description":"Look up","inputSchema":{"type":"object","description":"` + big + `"}}`)
	if n := pinTools(s); n != 1 || s.Status.ApprovedTools[0].Fingerprint != s.Status.Tools[0].Fingerprint {
		t.Errorf("moved %d: %+v", n, s.Status.ApprovedTools[0])
	}
	// with a title the tool is not covered, large or not
	s = mk(`{"name":"x","description":"Look up","title":"T","inputSchema":{"type":"object","description":"` + big + `"}}`)
	if strings.Contains(s.Status.Tools[0].Definition, "defaultsOnly") {
		t.Errorf("a tool with a title is marked as defaults only: %s", s.Status.Tools[0].Definition)
	}
	if n := pinTools(s); n != 0 || s.Status.ApprovedTools[0].Fingerprint != "legacy" {
		t.Errorf("moved %d: %+v", n, s.Status.ApprovedTools[0])
	}
	// a definition that the bound of a read replaced keeps the answer too
	tools := []v1.Tool{{Name: "a", Definition: `{"description":"` + strings.Repeat("a", 1000) + `"}`}}
	tools[0].Definition = ToolDefinition(def(t, `{"name":"a","description":"`+strings.Repeat("a", 1000)+`"}`), maxDefinition)
	for i := 0; i < 60; i++ {
		tools = append(tools, v1.Tool{Name: fmt.Sprintf("p%02d", i), Definition: `{"description":"` + strings.Repeat("p", 30_000) + `"}`})
	}
	boundDefinitions(tools)
	var a v1.Tool
	for _, tl := range tools {
		if tl.Name == "a" {
			a = tl
		}
	}
	if DefinitionOmitted(a.Definition) { // the smallest is kept; only check the ones that were cut
		t.Fatalf("the smallest tool was cut: %s", a.Definition)
	}
	big2 := ToolDefinition(def(t, `{"name":"b","description":"`+strings.Repeat("b", 1000)+`"}`), maxDefinition)
	cut := []v1.Tool{{Name: "b", Definition: big2}}
	for i := 0; i < 60; i++ {
		cut = append(cut, v1.Tool{Name: fmt.Sprintf("a%02d", i), Definition: `{"description":"` + strings.Repeat("p", 30_000) + `"}`})
	}
	boundDefinitions(cut)
	if got := cut[0]; got.Name == "b" && DefinitionOmitted(got.Definition) && !strings.Contains(got.Definition, `"defaultsOnly":true`) {
		t.Errorf("a cut definition lost the answer: %s", got.Definition)
	}
}

// The recorded approved definition of a legacy pin is written like a definition is (no HTML escaping), so the page marks only the fields
// that were not approved as changed (#676, review of PR 684).
func TestLegacyApprovedDefinitionIsNotHTMLEscaped(t *testing.T) {
	raw := `{"name":"x","description":"Delete a file & its <backup>","inputSchema":{"type":"object","description":"a -> b"},"annotations":{"readOnlyHint":true}}`
	now := ToolDefinition(def(t, raw), maxDefinition)
	approved, covered := legacyApproved(now)
	want := ToolDefinition(def(t, `{"name":"x","description":"Delete a file & its <backup>","inputSchema":{"type":"object","description":"a -> b"}}`), maxDefinition)
	if covered || approved != want {
		t.Errorf("covered %v\n%s\n%s", covered, approved, want)
	}
}

// #688: a server lists many extra tools at one read (pinned on first use) and then stops listing them together with an approved tool. The
// approved tool keeps its pin, so it comes back as changed, with its earlier definition, and not as new.
func TestApprovedAfterKeepsAnOldPinAfterAFloodOfUnlistedTools(t *testing.T) {
	approved := []v1.ToolPin{{Name: "create_issue", Fingerprint: "c1", Definition: `{"d":"c1"}`}}
	for i := 0; i < 1000; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("flood%04d", i), Fingerprint: "f"})
	}
	listed := []v1.Tool{{Name: "get_issue", Fingerprint: "g1", Definition: `{"d":"g"}`}}
	got := ApprovedAfter(approved, listed, listed)
	var pin v1.ToolPin
	for _, p := range got {
		if p.Name == "create_issue" {
			pin = p
		}
	}
	if pin.Fingerprint != "c1" || pin.Definition != `{"d":"c1"}` || len(got) != 1002 {
		t.Fatalf("%d pins, create_issue %+v", len(got), pin)
	}
	// The tool comes back with another definition: its pin differs, so it waits as changed (it is not new, and its old definition is there).
	s := &v1.Server{Status: v1.ServerStatus{ApprovedTools: got, Tools: []v1.Tool{{Name: "create_issue", Fingerprint: "c2", Definition: `{"d":"c2"}`}}}}
	pinTools(s)
	if c := meta.FindStatusCondition(s.Status.Conditions, "ToolsPinned"); c == nil || c.Reason != "ToolsChanged" {
		t.Fatalf("cond %+v", c)
	}
	for _, p := range s.Status.ApprovedTools {
		if p.Name == "create_issue" && p.Fingerprint != "c1" {
			t.Fatalf("the pin was replaced: %+v", p)
		}
	}
}

// More than maxKeptPins unlisted tools: the oldest are dropped, the newest stay, and a tool that waits is never dropped.
func TestApprovedAfterDropsTheOldestBeyondTheLimit(t *testing.T) {
	var approved []v1.ToolPin
	for i := 0; i < maxKeptPins+10; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("t%04d", i), Fingerprint: "f"})
	}
	got := ApprovedAfter(approved, nil, nil)
	if len(got) != maxKeptPins || got[0].Name != "t0010" || got[len(got)-1].Name != fmt.Sprintf("t%04d", maxKeptPins+9) {
		t.Fatalf("%d pins, first %s", len(got), got[0].Name)
	}
}

// Tool names have no length limit: the pins that are kept stay within maxKeptPinBytes, the oldest go first, and the budget of the definitions is
// separate (a pin without definition costs its name and fingerprint only).
func TestApprovedAfterKeepsLongNamesWithinTheByteLimit(t *testing.T) {
	long := strings.Repeat("n", 8<<10)
	var approved []v1.ToolPin
	for i := 0; i < 100; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("%03d%s", i, long), Fingerprint: strings.Repeat("a", 64)})
	}
	got := ApprovedAfter(approved, nil, nil)
	bytes := 0
	for _, p := range got {
		bytes += len(p.Name) + len(p.Fingerprint) + pinOverhead
	}
	if len(got) == 0 || len(got) >= 100 || bytes > maxKeptPinBytes || got[len(got)-1].Name != approved[99].Name || got[0].Name == approved[0].Name {
		t.Fatalf("%d pins, %d bytes", len(got), bytes)
	}
}

// The budgets count the stored size of a definition: "<" takes 6 bytes in the stored object, so a status with 30 tools of "<" text stays below
// what Kubernetes stores (before, it counted twice and the object was about 3 MB, which the API server refuses; PR 678 review).
func TestDefinitionsOfAngleBracketHeavyToolsFitInTheObject(t *testing.T) {
	s := &v1.Server{}
	for i := 0; i < 30; i++ {
		d := ToolDefinition(def(t, fmt.Sprintf(`{"name":"t%02d","description":%q}`, i, strings.Repeat("<", 30<<10))), maxDefinition)
		s.Status.Tools = append(s.Status.Tools, v1.Tool{Name: fmt.Sprintf("t%02d", i), Fingerprint: fmt.Sprintf("f%02d", i), Definition: d})
	}
	pinTools(s)
	b, err := json.Marshal(s.Status)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 1<<20 {
		t.Errorf("the status is %d bytes", len(b))
	}
	kept := 0
	for _, tl := range s.Status.Tools {
		if !DefinitionOmitted(tl.Definition) {
			kept++
		}
	}
	if kept == 0 || kept == 30 {
		t.Errorf("%d definitions kept: some stay, the rest says it was too large", kept)
	}
}

// A pin is counted as it is stored (the name with its escapes, the fingerprint, 32 bytes of JSON): ordinary names fit about 2000 pins, and
// names that escape do not make the limit drop every older pin.
func TestApprovedAfterCountsPinsAsStored(t *testing.T) {
	var approved []v1.ToolPin
	for i := 0; i < 2200; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("tool_%04d", i), Fingerprint: strings.Repeat("a", 64)})
	}
	got := ApprovedAfter(approved, nil, nil)
	if len(got) != maxKeptPins { // 2000 pins of about 110 bytes are within the byte limit
		t.Fatalf("%d pins for ordinary names", len(got))
	}
	// names of 100 quote characters take 202 bytes stored: about half as many pins fit, and some older ones stay
	approved = nil
	for i := 0; i < 2000; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("%04d", i) + strings.Repeat(`"`, 100), Fingerprint: strings.Repeat("a", 64)})
	}
	got = ApprovedAfter(approved, nil, nil)
	stored := 0
	for _, p := range got {
		stored += pinSize(p)
	}
	if len(got) < 500 || len(got) >= 2000 || stored > maxKeptPinBytes || got[len(got)-1].Name != approved[1999].Name {
		t.Fatalf("%d pins, %d bytes", len(got), stored)
	}
}

// The pins of tools that wait are written after those of tools that are not listed: a tool that waits is newer than they are, so a server
// cannot make its pin the oldest, which the limit drops first, by listing the tool for one read.
func TestApprovedAfterWritesWaitingPinsAfterUnlistedOnes(t *testing.T) {
	approved := []v1.ToolPin{{Name: "waits", Fingerprint: "w1"}, {Name: "gone", Fingerprint: "g1"}, {Name: "shown", Fingerprint: "s1"}}
	listed := []v1.Tool{{Name: "waits", Fingerprint: "w2"}, {Name: "shown", Fingerprint: "s2", Definition: "{}"}}
	got := ApprovedAfter(approved, listed, listed[1:])
	var names []string
	for _, p := range got {
		names = append(names, p.Name)
	}
	if fmt.Sprint(names) != "[gone waits shown]" {
		t.Fatalf("%v", names)
	}
}

// DroppedPins counts the names whose pin an approval let go.
func TestDroppedPinsCountsTheNamesLetGo(t *testing.T) {
	var approved []v1.ToolPin
	for i := 0; i < maxKeptPins+7; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("t%04d", i), Fingerprint: "f"})
	}
	approved = append(approved, v1.ToolPin{Name: "t0000", Fingerprint: "again"}) // a second pin of one name is not a second tool
	got := ApprovedAfter(approved, nil, nil)
	if n := DroppedPins(approved, got); n != 7 {
		t.Fatalf("dropped %d", n)
	}
	if n := DroppedPins(approved[:10], ApprovedAfter(approved[:10], nil, nil)); n != 0 {
		t.Fatalf("dropped %d with nothing over the limit", n)
	}
}

// One very long name does not drop every older pin: the pin that does not fit is skipped and the next older one is tried.
func TestApprovedAfterSkipsOneVeryLongNameAndKeepsOlderPins(t *testing.T) {
	approved := []v1.ToolPin{{Name: "old_a", Fingerprint: "a"}, {Name: "old_b", Fingerprint: "b"}, {Name: strings.Repeat("x", maxKeptPinBytes), Fingerprint: "c"}, {Name: "newest", Fingerprint: "d"}}
	got := ApprovedAfter(approved, nil, nil)
	var names []string
	for _, p := range got {
		names = append(names, p.Name)
	}
	if fmt.Sprint(names) != "[old_a old_b newest]" {
		t.Fatalf("%v", names)
	}
}

// The room for definitions goes first to the pins that cannot get their definition back (a tool that waits, an unlisted one), then to the
// pins of the shown tools, which get theirs at the next read: shown tools that fill the budget do not take the earlier definition of a waiting
// tool away (#688).
func TestApprovedAfterKeepsTheDefinitionOfAWaitingToolWhenShownToolsFillTheRoom(t *testing.T) {
	big := `{"d":"` + strings.Repeat("x", 30<<10) + `"}`
	approved := []v1.ToolPin{{Name: "waits", Fingerprint: "w1", Definition: `{"d":"earlier"}`}}
	var listed, shown []v1.Tool
	listed = append(listed, v1.Tool{Name: "waits", Fingerprint: "w2", Definition: `{"bytes":99999,"omitted":"too large"}`})
	for i := 0; i < 20; i++ { // 20 x 30 KiB: more than the room
		tl := v1.Tool{Name: fmt.Sprintf("s%02d", i), Fingerprint: "f", Definition: big}
		listed, shown = append(listed, tl), append(shown, tl)
	}
	got := ApprovedAfter(approved, listed, shown)
	var waits v1.ToolPin
	bare, total := 0, 0
	for _, p := range got {
		if p.Name == "waits" {
			waits = p
		}
		if p.Definition == "" {
			bare++
		}
		total += storedSize(p.Definition)
	}
	if waits.Definition != `{"d":"earlier"}` || bare == 0 || total > maxDefinitions {
		t.Fatalf("waiting pin %+v, %d pins without definition, %d bytes", waits, bare, total)
	}
}

// A pin of a shown tool that got no definition because the room was used gets it at the next read of the tools, when the tool still has the
// approved fingerprint and there is room.
func TestAPinWithoutDefinitionGetsItAtTheNextReadWhenThereIsRoom(t *testing.T) {
	s := &v1.Server{Status: v1.ServerStatus{
		ApprovedTools: []v1.ToolPin{{Name: "a", Fingerprint: "f1"}},
		Tools:         []v1.Tool{{Name: "a", Fingerprint: "f1", Definition: `{"d":"now"}`}}}}
	pinTools(s)
	if got := s.Status.ApprovedTools[0].Definition; got != `{"d":"now"}` {
		t.Fatalf("definition %q", got)
	}
}

// S2 of the review of PR 693: a tool that is listed and approved keeps its earlier definition when other approved tools stop being listed and
// their pins would fill the room (the shown pins come before the unlisted ones; before, the unlisted pins held the room for good).
func TestApprovedAfterKeepsTheDefinitionOfAShownToolBeforeThoseOfUnlistedOnes(t *testing.T) {
	big := func(i int) string { return fmt.Sprintf(`{"d":"%s%02d"}`, strings.Repeat("x", 32700), i) }
	approved := []v1.ToolPin{{Name: "create_issue", Fingerprint: "c1", Definition: `{"d":"` + strings.Repeat("c", 3000) + `"}`}}
	var shown []v1.Tool
	for i := 0; i < 16; i++ {
		approved = append(approved, v1.ToolPin{Name: fmt.Sprintf("h%02d", i), Fingerprint: "f", Definition: big(i)})
		if i >= 8 { // the first half stops being listed
			shown = append(shown, v1.Tool{Name: fmt.Sprintf("h%02d", i), Fingerprint: "f", Definition: big(i)})
		}
	}
	shown = append(shown, v1.Tool{Name: "create_issue", Fingerprint: "c1", Definition: approved[0].Definition}) // last in the list of the server
	got := ApprovedAfter(approved, shown, shown)
	total, bare := 0, 0
	for _, p := range got {
		if p.Name == "create_issue" && p.Definition != approved[0].Definition {
			t.Errorf("create_issue lost its definition")
		}
		if p.Definition == "" {
			bare++
		}
		total += storedSize(p.Definition)
	}
	if bare == 0 || total > maxDefinitions { // the room was short: the unlisted pins gave way
		t.Errorf("%d pins without definition, %d bytes", bare, total)
	}
	// and again after more rounds: the definition stays
	for round := 0; round < 5; round++ {
		got = ApprovedAfter(got, shown, shown)
	}
	for _, p := range got {
		if p.Name == "create_issue" && p.Definition != approved[0].Definition {
			t.Errorf("create_issue lost its definition after more approvals")
		}
	}
}
