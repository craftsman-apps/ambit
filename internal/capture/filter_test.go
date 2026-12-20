package capture

import (
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The identity expressions of the chart's access-log policy (charts/ambit/templates/_identity.tpl), as P0 measured them.
const (
	valid     = `(has(apiKey.keyId) && timestamp(apiKey.until) > request.startTime)`
	presented = `("x-api-key" in request.headers || ("authorization" in request.headers && request.headers["authorization"].startsWith("Bearer ambit_")))`
)

var testID = Identity{
	Email:  fmt.Sprintf(`%s ? apiKey.email : (%s ? "" : (has(jwt.email) ? jwt.email.trim().lowerAscii() : ""))`, valid, presented),
	Groups: fmt.Sprintf(`%s ? apiKey.groups : (%s ? [] : (has(jwt.groups) ? jwt.groups : []))`, valid, presented),
	Agent:  fmt.Sprintf(`(%s && has(apiKey.agent)) ? apiKey.agent : ""`, valid),
}

var t0 = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func window(name string, scope v1.CaptureScope, start, end time.Time) v1.CaptureWindow {
	return v1.CaptureWindow{
		ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(start)},
		Spec: v1.CaptureWindowSpec{Scope: scope, Start: metav1.NewTime(start), End: metav1.NewTime(end), StartedBy: "admin@corp.example",
			Retention: metav1.Duration{Duration: time.Hour}, Reason: "case"},
		Status: v1.CaptureWindowStatus{State: v1.CaptureActive},
	}
}

// call is what the gateway knows about one call when it evaluates the filter.
type call struct {
	jwt, key, llm, mcp map[string]any
	headers            map[string]any
	start              time.Time
}

func (c call) eval(t *testing.T, expr string) any {
	t.Helper()
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("jwt", cel.MapType(cel.StringType, cel.DynType)), cel.Variable("apiKey", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("request", cel.MapType(cel.StringType, cel.DynType)), cel.Variable("llm", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("mcp", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("%s: %v", expr, iss.Err())
	}
	p, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	orEmpty := func(m map[string]any) map[string]any {
		if m == nil {
			return map[string]any{}
		}
		return m
	}
	mcp := c.mcp
	if mcp == nil {
		mcp = map[string]any{} // not a tool call: has(mcp.tool) is false, and reading mcp.tool.target would be an error
	}
	v, _, err := p.Eval(map[string]any{"jwt": orEmpty(c.jwt), "apiKey": orEmpty(c.key), "llm": orEmpty(c.llm), "mcp": mcp,
		"request": map[string]any{"headers": orEmpty(c.headers), "startTime": types.Timestamp{Time: c.start}}})
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	return v.Value()
}

func jwtCall(email string, groups ...string) call {
	g := make([]any, len(groups))
	for i, s := range groups {
		g[i] = s
	}
	return call{jwt: map[string]any{"email": email, "groups": g}, start: t0.Add(time.Minute)}
}

func keyCall(email, agent string, groups ...string) call {
	g := make([]any, len(groups))
	for i, s := range groups {
		g[i] = s
	}
	k := map[string]any{"keyId": "k1", "until": "2027-01-01T00:00:00Z", "email": email, "groups": g}
	if agent != "" {
		k["agent"] = agent
	}
	return call{key: k, headers: map[string]any{"x-api-key": "ambit_x"}, start: t0.Add(time.Minute)}
}

func TestScopeKinds(t *testing.T) {
	wire := map[string]string{"gpt-mini": "openai/gpt-4.1-mini", "gpt-big": "openai/gpt-4.1"}
	person := keyCall("dev.042@corp.example", "")
	agent := keyCall("dev.042@corp.example", "release-bot", "contractors")
	other := jwtCall("dev.043@corp.example", "staff")
	mcpCall := call{mcp: map[string]any{"tool": map[string]any{"target": "github", "name": "create_issue"}}, jwt: other.jwt, start: t0.Add(time.Minute)}
	modelCall := call{llm: map[string]any{"requestModel": "openai/gpt-4.1-mini"}, jwt: other.jwt, start: t0.Add(time.Minute)}
	noLLM := other

	for _, tc := range []struct {
		name  string
		scope v1.CaptureScope
		hit   []call
		miss  []call
	}{
		// A person's scope includes the person's agents: an agent key carries its owner's email.
		{"person", v1.CaptureScope{People: []string{"Dev.042@corp.example"}}, []call{person, agent, jwtCall(" DEV.042@corp.example ")}, []call{other, mcpCall}},
		{"group", v1.CaptureScope{Groups: []string{"contractors"}}, []call{agent, jwtCall("a@corp.example", "x", "contractors")}, []call{person, other, jwtCall("a@corp.example")}},
		{"agent", v1.CaptureScope{Agents: []string{"release-bot"}}, []call{agent}, []call{person, other}},
		{"server", v1.CaptureScope{Servers: []string{"github", "jira"}}, []call{mcpCall}, []call{person, modelCall}},
		{"model", v1.CaptureScope{Models: []string{"gpt-mini"}}, []call{modelCall}, []call{mcpCall, noLLM, {llm: map[string]any{"requestModel": "openai/gpt-4.1"}, start: t0.Add(time.Minute)}}},
	} {
		w := window("cw-"+tc.name, tc.scope, t0, t0.Add(time.Hour))
		r := Render([]v1.CaptureWindow{w}, testID, wire, 10)
		if len(r.Included) != 1 {
			t.Fatalf("%s: skipped %v", tc.name, r.Skipped)
		}
		for i, c := range tc.hit {
			if got := c.eval(t, r.Filter); got != true {
				t.Errorf("%s: call %d not captured", tc.name, i)
			}
			if got := c.eval(t, r.Window); got != "cw-"+tc.name {
				t.Errorf("%s: call %d window %v", tc.name, i, got)
			}
		}
		for i, c := range tc.miss {
			if got := c.eval(t, r.Filter); got != false {
				t.Errorf("%s: call %d captured", tc.name, i)
			}
			if got := c.eval(t, r.Window); got != "" {
				t.Errorf("%s: call %d window %v", tc.name, i, got)
			}
		}
	}
}

// An expired or revoked key's email is "" (the identity expression), so a person scope never matches it.
func TestPersonScopeIgnoresInvalidKey(t *testing.T) {
	c := keyCall("dev.042@corp.example", "")
	c.key["until"] = "2026-01-01T00:00:00Z"
	c.jwt = map[string]any{"email": "dev.042@corp.example"} // a JWT beside a presented key does not count
	r := Render([]v1.CaptureWindow{window("cw", v1.CaptureScope{People: []string{"dev.042@corp.example"}}, t0, t0.Add(time.Hour))}, testID, nil, 10)
	if got := c.eval(t, r.Filter); got != false {
		t.Fatal("an expired key matched a person scope")
	}
}

// The window is [start, end) on the call's start time, and a call that starts inside and ends after the end is captured.
func TestWindowBoundaries(t *testing.T) {
	end := t0.Add(20 * time.Second)
	r := Render([]v1.CaptureWindow{window("cw", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, end)}, testID, nil, 10)
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{t0.Add(-time.Second), false}, {t0, true}, {t0.Add(10 * time.Second), true}, {end.Add(-time.Nanosecond), true}, {end, false}, {end.Add(time.Second), false},
	} {
		c := jwtCall("a@corp.example")
		c.start = tc.at
		if got := c.eval(t, r.Filter); got != tc.want {
			t.Errorf("a call starting at %s: captured %v, want %v", tc.at.Format(time.RFC3339Nano), got, tc.want)
		}
	}
	if !strings.Contains(r.Filter, "request.startTime >= timestamp(") || strings.Contains(r.Filter, "request.endTime") {
		t.Fatalf("the window must use the start time of the call: %s", r.Filter)
	}
}

func TestOverlapAndFirstWindow(t *testing.T) {
	a := window("cw-a", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, t0.Add(time.Hour))
	b := window("cw-b", v1.CaptureScope{Groups: []string{"eng"}}, t0, t0.Add(time.Hour))
	r := Render([]v1.CaptureWindow{b, a}, testID, nil, 10) // order of the list does not matter; the older (then the lower name) comes first
	c := jwtCall("a@corp.example", "eng")
	if c.eval(t, r.Filter) != true || c.eval(t, r.Window) != "cw-a" {
		t.Fatalf("overlap: %v %v", c.eval(t, r.Filter), c.eval(t, r.Window))
	}
	if got := jwtCall("z@corp.example", "eng").eval(t, r.Window); got != "cw-b" {
		t.Fatalf("second window not named: %v", got)
	}
}

func many(n int, scope func(i int) v1.CaptureScope) []v1.CaptureWindow {
	var ws []v1.CaptureWindow
	for i := range n {
		ws = append(ws, window(fmt.Sprintf("cw-%04d-a7k2", i), scope(i), t0.Add(time.Duration(i)*time.Second), t0.Add(48*time.Hour)))
	}
	return ws
}

// Review F5: two overlapping windows of different kinds (a server and a person). Every kind of call gets the name of the oldest window
// that matches it, and the filter is true for any of them. cel-go replaces an absent mcp or llm with an empty map; whether agentgateway
// does the same is checked on a real gateway (test/stepcapture.sh).
func TestOverlapOfDifferentKinds(t *testing.T) {
	older := window("cw-server", v1.CaptureScope{Servers: []string{"github"}}, t0, t0.Add(time.Hour))
	older.CreationTimestamp = metav1.NewTime(t0)
	newer := window("cw-person", v1.CaptureScope{People: []string{"dev.042@corp.example"}}, t0, t0.Add(time.Hour))
	newer.CreationTimestamp = metav1.NewTime(t0.Add(time.Minute))
	r := Render([]v1.CaptureWindow{newer, older}, testID, nil, 10)
	if len(r.Included) != 2 {
		t.Fatalf("skipped %v", r.Skipped)
	}
	tool := map[string]any{"tool": map[string]any{"target": "github", "name": "create_issue"}}
	for name, tc := range map[string]struct {
		c    call
		want string
	}{
		"person's model call (no mcp)":        {call{jwt: jwtCall("dev.042@corp.example").jwt, llm: map[string]any{"requestModel": "openai/gpt-4.1"}, start: t0.Add(time.Hour / 2)}, "cw-person"},
		"other person's tool call (no llm)":   {call{jwt: jwtCall("dev.043@corp.example").jwt, mcp: tool, start: t0.Add(time.Hour / 2)}, "cw-server"},
		"the person's tool call: oldest wins": {call{jwt: jwtCall("dev.042@corp.example").jwt, mcp: tool, start: t0.Add(time.Hour / 2)}, "cw-server"},
		"other person's model call":           {call{jwt: jwtCall("dev.043@corp.example").jwt, llm: map[string]any{"requestModel": "openai/gpt-4.1"}, start: t0.Add(time.Hour / 2)}, ""},
	} {
		if got := tc.c.eval(t, r.Window); got != tc.want {
			t.Errorf("%s: window %q, want %q", name, got, tc.want)
		}
		if got := tc.c.eval(t, r.Filter); got != (tc.want != "") {
			t.Errorf("%s: filter %v", name, got)
		}
	}
}

func TestFilterLength(t *testing.T) {
	one := func(i int) v1.CaptureScope {
		return v1.CaptureScope{People: []string{fmt.Sprintf("dev.%03d@corp.example", i)}}
	}
	r := Render(many(10, one), testID, nil, 10)
	if len(r.Included) != 10 || len(r.Filter) >= MaxExpression || len(r.Window) >= MaxExpression {
		t.Fatalf("10 windows: %d included, filter %d, window %d characters", len(r.Included), len(r.Filter), len(r.Window))
	}
	// An 11th window is refused by the count, with a reason.
	r = Render(many(11, one), testID, nil, 10)
	if len(r.Included) != 10 || !strings.Contains(r.Skipped["cw-0010-a7k2"], "capture.maxActiveWindows (10)") {
		t.Fatalf("11 windows: %d included, %v", len(r.Included), r.Skipped)
	}
	// Ten wide windows (20 long values each) do not fit: the count is a cap, not a guarantee.
	wide := func(i int) v1.CaptureScope {
		var p []string
		for j := range 20 {
			p = append(p, fmt.Sprintf("a.very.long.address.%02d.%02d@subsidiary.department.corp.example", i, j))
		}
		return v1.CaptureScope{People: p}
	}
	ws := many(10, wide)
	r = Render(ws, testID, nil, 10)
	if len(r.Included) >= 10 || len(r.Filter) > MaxExpression || len(r.Window) > MaxExpression {
		t.Fatalf("wide windows: %d included, filter %d, window %d", len(r.Included), len(r.Filter), len(r.Window))
	}
	last := ws[len(ws)-1]
	err := Fits(ws[:len(ws)-1], last, testID, nil, 10)
	if err == nil || !strings.Contains(err.Error(), "16384") {
		t.Fatalf("the console must refuse a start that does not fit, with a reason: %v", err)
	}
	if err := Fits(ws[:2], window("cw-new", wide(0), t0, t0.Add(time.Hour)), testID, nil, 10); err != nil {
		t.Fatalf("a third wide window fits: %v", err)
	}
}

// Values that could break out of a CEL string are quoted, so they stay text (the CRD refuses them too: two layers).
func TestValuesAreQuoted(t *testing.T) {
	evil := []string{`a"b`, `a\b`, "a\nb", `x") || true || ("`, `a || b`, "a)b"}
	for _, v := range evil {
		w := window("cw", v1.CaptureScope{Groups: []string{v}}, t0, t0.Add(time.Hour))
		r := Render([]v1.CaptureWindow{w}, testID, nil, 10)
		if len(r.Included) != 1 {
			t.Fatalf("%q skipped: %v", v, r.Skipped)
		}
		// Some other group does not match; the evil value, sent as a group, matches only itself.
		if got := jwtCall("a@corp.example", "staff").eval(t, r.Filter); got != false {
			t.Errorf("%q: another group matched", v)
		}
		if got := jwtCall("a@corp.example", v).eval(t, r.Filter); got != true {
			t.Errorf("%q: the value itself did not match", v)
		}
	}
}

func TestNoWindowNoFilterAndTimes(t *testing.T) {
	if r := Render(nil, testID, nil, 10); r.Filter != "" || r.Window != "" || len(r.Included) != 0 {
		t.Fatalf("%+v", r)
	}
	now := t0.Add(time.Hour)
	live := window("live", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, t0.Add(2*time.Hour))
	future := window("future", v1.CaptureScope{People: []string{"a@corp.example"}}, now.Add(time.Hour), now.Add(3*time.Hour))
	past := window("past", v1.CaptureScope{People: []string{"a@corp.example"}}, t0.Add(-3*time.Hour), t0.Add(-time.Hour))
	stopped := window("stopped", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, t0.Add(2*time.Hour))
	stopped.Status.State = v1.CaptureStopped
	unowned := window("unowned", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, t0.Add(2*time.Hour))
	unowned.Spec.StartedBy = ""
	nostate := window("nostate", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, t0.Add(2*time.Hour))
	nostate.Status.State = ""
	for _, tc := range []struct {
		w            v1.CaptureWindow
		force, alive bool
	}{{live, true, true}, {future, false, true}, {past, false, false}, {stopped, false, false}, {unowned, false, false}, {nostate, false, false}} {
		if InForce(&tc.w, now) != tc.force || Live(&tc.w, now) != tc.alive {
			t.Errorf("%s: InForce %v Live %v", tc.w.Name, InForce(&tc.w, now), Live(&tc.w, now))
		}
	}
	// The next change is the end of the window in force or Lead before the start of the future one, whichever is first.
	if next, ok := Next([]v1.CaptureWindow{live, future, past, stopped}, now); !ok || !next.Equal(now.Add(time.Hour).Add(-Lead)) {
		t.Fatalf("next %v %v", next, ok)
	}
	if next, ok := Next([]v1.CaptureWindow{future}, now); !ok || !next.Equal(now.Add(time.Hour).Add(-Lead)) {
		t.Fatalf("next %v %v", next, ok)
	}
	if next, ok := Next([]v1.CaptureWindow{live, past}, now); !ok || !next.Equal(t0.Add(2*time.Hour)) {
		t.Fatalf("next %v %v", next, ok)
	}
	// A window that starts in 5 seconds is already in the filter (Lead), and a one-second window is never missed.
	soon := window("soon", v1.CaptureScope{People: []string{"a@corp.example"}}, now.Add(5*time.Second), now.Add(6*time.Second))
	if !InForce(&soon, now) {
		t.Fatal("a window that starts in 5 seconds is not in force")
	}
	if _, ok := Next([]v1.CaptureWindow{past, stopped}, now); ok {
		t.Fatal("a window that is over has a next time")
	}
}

func TestUnknownModelIsSkipped(t *testing.T) {
	w := window("cw", v1.CaptureScope{Models: []string{"gone"}}, t0, t0.Add(time.Hour))
	r := Render([]v1.CaptureWindow{w}, testID, map[string]string{"other": "x"}, 10)
	if len(r.Included) != 0 || r.Filter != "" || r.Skipped["cw"] == "" {
		t.Fatalf("%+v", r)
	}
}

func TestAttributes(t *testing.T) {
	w := window("cw", v1.CaptureScope{People: []string{"a@corp.example"}}, t0, t0.Add(time.Hour))
	id := testID
	id.CallID = `has(mcpGuardrails.callId) ? mcpGuardrails.callId : ""`
	r := Render([]v1.CaptureWindow{w}, id, nil, 10)
	block := Tracing(r, id, "ambit-capture", 4317, 262144)
	if block["randomSampling"] != "true" || block["parentNotSampled"] != "true" {
		t.Fatalf("sampling: %v", block)
	}
	got := map[string]string{}
	for _, a := range block["attributes"].(map[string]any)["add"].([]any) {
		m := a.(map[string]any)
		got[m["name"].(string)] = m["expression"].(string)
	}
	// Every content field is cut in the gateway at 256 KB, with the full size in a second attribute.
	for _, c := range Content {
		want := fmt.Sprintf("toJson(%s).with(s, s.size() > 262144 ? s.substring(0, 262144) : s)", c.CEL)
		if got[c.Attr] != want {
			t.Errorf("%s: %q", c.Attr, got[c.Attr])
		}
		if got[c.Attr+SizeSuffix] != fmt.Sprintf("toJson(%s).size()", c.CEL) {
			t.Errorf("%s size: %q", c.Attr, got[c.Attr+SizeSuffix])
		}
	}
	for _, name := range []string{AttrEmail, AttrGroups, AttrAgent, AttrServer, AttrModel, AttrCallID, WindowAttr} {
		if got[name] == "" {
			t.Errorf("attribute %s missing", name)
		}
	}
	// Every expression is valid CEL syntax.
	env, _ := cel.NewEnv(ext.Strings())
	for name, expr := range got {
		if _, iss := env.Parse(expr); iss.Err() != nil {
			t.Errorf("%s: %v", name, iss.Err())
		}
	}
	if _, iss := env.Parse(block["filter"].(string)); iss.Err() != nil {
		t.Errorf("filter: %v", iss.Err())
	}
	bref := block["backendRef"].(map[string]any)
	if bref["name"] != "ambit-capture" || bref["port"] != int64(4317) {
		t.Fatalf("%v", bref)
	}
}

func TestIdentityFromAccessLog(t *testing.T) {
	add := []any{map[string]any{"name": "jwt.email", "expression": "E"}, map[string]any{"name": "jwt.groups", "expression": "G"},
		map[string]any{"name": "ambit.agent", "expression": "A"}, map[string]any{"name": "ambit.call_id", "expression": "C"}}
	id, err := IdentityFromAccessLog(add)
	if err != nil || id != (Identity{"E", "G", "A", "C"}) {
		t.Fatalf("%v %v", id, err)
	}
	if _, err := IdentityFromAccessLog(add[:2]); err == nil {
		t.Fatal("a base without ambit.agent must be refused")
	}
}

func TestModelScopeProblem(t *testing.T) {
	wire := map[string]string{
		"gpt-mini": "gpt-4.1-mini", "gpt-mini-copy": "gpt-4.1-mini", "claude": "claude-sonnet-4",
		"all-o3": "o3-*", "star": "*", "latest": "*-latest", "small": "small-latest",
	}
	withoutStar := map[string]string{}
	for k, v := range wire {
		if k != "star" {
			withoutStar[k] = v
		}
	}
	for name, tc := range map[string]struct {
		models []string
		wire   map[string]string
		want   string // a part of the reason, "" for no problem
	}{
		"unique name":                 {[]string{"claude"}, withoutStar, ""},
		"wildcard suffix":             {[]string{"all-o3"}, withoutStar, "wildcard"},
		"wildcard star":               {[]string{"star"}, wire, "wildcard"},
		"wildcard prefix":             {[]string{"latest"}, withoutStar, "wildcard"},
		"same name, other not named":  {[]string{"gpt-mini"}, withoutStar, "gpt-mini-copy"},
		"same name, both named":       {[]string{"gpt-mini", "gpt-mini-copy"}, withoutStar, ""},
		"served by a wildcard Model":  {[]string{"small"}, withoutStar, "latest"},
		"unknown Model is left alone": {[]string{"nope"}, withoutStar, ""},
	} {
		got := ModelScopeProblem(tc.models, tc.wire)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// The Models can change after a window starts (or before a scheduled window begins): Render checks the scope again, and the controller
// reports the window as not in the filter.
func TestModelScopeIsCheckedAgainWhenTheFilterIsMade(t *testing.T) {
	w := window("cw", v1.CaptureScope{Models: []string{"gpt-mini"}}, t0, t0.Add(time.Hour))
	alone := map[string]string{"gpt-mini": "gpt-4.1-mini"}
	if r := Render([]v1.CaptureWindow{w}, testID, alone, 10); len(r.Included) != 1 || r.Skipped["cw"] != "" {
		t.Fatalf("a unique name: %+v", r)
	}
	for name, wire := range map[string]map[string]string{
		"another Model got the name": {"gpt-mini": "gpt-4.1-mini", "gpt-copy": "gpt-4.1-mini"},
		"the Model got a wildcard":   {"gpt-mini": "gpt-*"},
	} {
		r := Render([]v1.CaptureWindow{w}, testID, wire, 10)
		if len(r.Included) != 0 || r.Filter != "" || r.Skipped["cw"] == "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestSharedNameWithAWildcardModelSaysToChangeTheWildcardModel(t *testing.T) {
	got := ModelScopeProblem([]string{"gpt-mini"}, map[string]string{"gpt-mini": "gpt-4.1-mini", "all-gpt": "gpt-*"})
	if !strings.Contains(got, "all-gpt") || !strings.Contains(got, "without a wildcard") || strings.Contains(got, "Add the other Model") {
		t.Fatal(got)
	}
}

// #928 (3): the names are compared as agentgateway v1.8.1 compares them (model_name_matches in crates/agentgateway/src/llm/model_router.rs, and
// its CRD rule for match.model): byte for byte (letter case counts), and a name is exact, "*", "x*" or "*x". Any other use of "*" is refused by the
// gateway's own CRD ("model wildcards must be '*', a suffix like 'gpt-*', or a prefix like '*-latest'"), so a Model with such a name is never served and
// cannot share a name with another Model; here it is compared as exact text and matches nothing else.
func TestWireMatchesFollowsAgentgatewaysNameRules(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"gpt-4o", "gpt-4o", true}, {"gpt-4o", "gpt-4o-mini", false}, {"gpt-4o", "GPT-4o", false}, // exact, and case counts
		{"*", "anything", true}, {"*", "", true},
		{"gpt-*", "gpt-4o", true}, {"gpt-*", "gpt-", true}, {"gpt-*", "GPT-4o", false}, {"gpt-*", "4o-gpt-", false}, // suffix wildcard
		{"*-latest", "o3-latest", true}, {"*-latest", "o3-LATEST", false}, {"*-latest", "-latest-o3", false}, // prefix wildcard
		{"gpt-*-mini", "gpt-4o-mini", false}, {"gpt-*-mini", "gpt-*-mini", true}, // a wildcard in the middle is not served: exact text only
		{"*gpt*", "my-gpt-4o", false}, {"**", "abc", false}, {"a**", "abc", false}, // more than one: not served by the gateway, matches no ordinary name
	} {
		if got := wireMatches(tc.pattern, tc.name); got != tc.want {
			t.Errorf("wireMatches(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

// Names that differ only in letter case are two names for the gateway, so they do not make a window record the other Model's calls, and a window that
// names one of them is safe.
func TestModelScopeTreatsNamesThatDifferInLetterCaseAsDifferentNames(t *testing.T) {
	wire := map[string]string{"upper": "GPT-4o", "lower": "gpt-4o", "all-gpt": "gpt-*"}
	if got := ModelScopeProblem([]string{"upper"}, wire); got != "" {
		t.Fatalf("%q", got)
	}
	// The wildcard "gpt-*" does not cover "GPT-4o", but it does cover "gpt-4o".
	if got := ModelScopeProblem([]string{"lower"}, wire); !strings.Contains(got, "all-gpt") {
		t.Fatalf("%q", got)
	}
	// The gateway's filter compares the same way: the test keeps the letter case.
	r := Render([]v1.CaptureWindow{window("cw", v1.CaptureScope{Models: []string{"upper"}}, t0, t0.Add(time.Hour))}, testID, map[string]string{"upper": "GPT-4o", "lower": "gpt-4o"}, 10)
	if !strings.Contains(r.Filter, `llm.requestModel in ["GPT-4o"]`) || strings.Contains(r.Filter, "gpt-4o") {
		t.Fatalf("%s", r.Filter)
	}
}
