package controller

import (
	"bytes"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/yaml"
)

// A base with keys the controller does not own: the policy takes over only the targets, the attributes to add and remove and the OTLP
// export. A tracing block in the ConfigMap never reaches a Gateway (the controller builds that block itself, only for an active window).
const baseWithForeignKeys = `targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: ambit }]
backend:
  mcp: { authorization: { policy: { matchExpressions: ["true"] } } }
frontend:
  tracing:
    backendRef: { name: other-collector, port: 4317 }
    randomSampling: "true"
    attributes:
      add: [{ name: prompt, expression: "llm.prompt" }]
  accessLog:
    filter: "true"
    attributes:
      remove: [mcp.error.message]
      add:
        - { name: jwt.email, expression: "jwt.email" }
      other: [x]
    otlp:
      protocol: GRPC
      backendRef: { name: ambit-otel-collector, port: 4317 }
      url: https://collector.example/v1/logs
      filter: "true"
      attributes:
        add: [{ name: prompt, expression: "llm.prompt" }]
`

func TestAccessLogPolicyDropsKeysTheControllerDoesNotOwn(t *testing.T) {
	p, err := accessLogPolicy(baseConfigMap(baseWithForeignKeys), "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	spec, _, _ := unstructured.NestedMap(p.Object, "spec")
	if len(spec) != 2 || spec["targetRefs"] == nil || spec["frontend"] == nil {
		t.Fatalf("the policy has the keys %v, want targetRefs and frontend only", keysOf(spec))
	}
	fe, _, _ := unstructured.NestedMap(spec, "frontend")
	if len(fe) != 1 || fe["accessLog"] == nil {
		t.Fatalf("frontend has the keys %v, want accessLog only (no tracing block)", keysOf(fe))
	}
	al, _, _ := unstructured.NestedMap(fe, "accessLog")
	if len(al) != 2 || al["attributes"] == nil || al["otlp"] == nil {
		t.Fatalf("accessLog has the keys %v, want attributes and otlp", keysOf(al))
	}
	ot, _, _ := unstructured.NestedMap(al, "otlp")
	if len(ot) != 2 || ot["protocol"] == nil || ot["backendRef"] == nil {
		t.Fatalf("otlp has the keys %v, want protocol and backendRef only (the keys the chart writes)", keysOf(ot))
	}
	at, _, _ := unstructured.NestedMap(al, "attributes")
	if len(at) != 2 || at["add"] == nil || at["remove"] == nil {
		t.Fatalf("attributes has the keys %v, want add and remove", keysOf(at))
	}
	// The public policy is made from the same spec.
	q, err := publicAccessLogPolicy(baseConfigMap(baseWithForeignKeys), "x", "ambit-public", nil)
	if err != nil {
		t.Fatal(err)
	}
	if tr, found, _ := unstructured.NestedMap(q.Object, "spec", "frontend", "tracing"); found || tr != nil {
		t.Errorf("the public policy has a tracing block from the base: %v", tr)
	}
}

func TestBaseDroppedNamesEveryKeyThatIsNotTaken(t *testing.T) {
	got := baseDropped(baseConfigMap(baseWithForeignKeys))
	want := []string{"backend", "frontend.accessLog.attributes.other", "frontend.accessLog.filter", "frontend.accessLog.otlp.attributes",
		"frontend.accessLog.otlp.filter", "frontend.accessLog.otlp.url", "frontend.tracing"}
	if !slices.Equal(got, want) {
		t.Errorf("dropped %v, want %v", got, want)
	}
	if d := baseDropped(baseConfigMap(testBase)); len(d) != 0 {
		t.Errorf("the chart's own base drops %v, want nothing", d)
	}
	// A value where a map is expected is not taken over either.
	if d := baseDropped(baseConfigMap("targetRefs: []\nfrontend: \"x\"\n")); !slices.Equal(d, []string{"frontend"}) {
		t.Errorf("dropped %v for a frontend that is not a map", d)
	}
	if d := baseDropped(baseConfigMap(": not yaml: [")); d != nil {
		t.Errorf("dropped %v for a base that cannot be read", d)
	}
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// #898: the expressions of the access log that read the content of a call are refused; the ones that say how a call went stay.
func TestReadsContent(t *testing.T) {
	refused := []string{
		`llm.prompt`, `llm.prompt[0].content`, `llm.completion.join("")`, `llm["prompt"]`, `llm.?prompt`, "llm.`prompt`", `llm . prompt`,
		`llm.toolCalls[0].arguments`, `llmRequest`, `llmRequest.messages`,
		`request.body`, `json(request.body).model`, `request.bodyPrefix`, `request["body"]`, `request.?body`, `response.body`, `response.bodyPrefix`,
		`mcp.tool.arguments`, `mcp.tool.arguments.path`, `mcp.tool.result`, `mcp.tool.error`, `mcp.toolsList`, `mcp.promptsList`,
		`mcp.resourcesList`, `mcp.resourceTemplatesList`, `mcp.params`, `mcp.result`, `callout`, `callout.answer`,
		// A whole object that holds content, or an index that is not a fixed name.
		`llm`, `mcp`, `mcp.tool`, `request`, `response`, `has(mcp.tool) ? mcp : ""`, `[request].map(r, r.body)`, `llm[x]`, `request[x]`, `mcp.tool[x]`,
		// An expression that cannot be read is refused: it could hide a read.
		`"abc + llm.prompt`, "llm.`prompt", `r"\" + request.body + "`, `"a" + request.body + "b"`,
		`has(llm.prompt)`,
		// A function that reads the whole context, and a comment that does not hide anything.
		`variables()`, `jwt.email.variables()`, `jwt.?email.variables()`, `toJson(variables())`, `variables().llm`, "jwt.email // a \"note\n + request.body", "flatten(llm)",
	}
	for _, e := range refused {
		if why := readsContent(e); why == "" {
			t.Errorf("%q is allowed, want it refused", e)
		}
	}
	allowed := []string{
		`jwt.email`, `llm.requestModel`, `llm.inputTokens`, `llm.outputTokens`, `llm.params.temperature`, `llm.provider`, `mcp.tool.name`,
		`mcp.tool.target`, `mcp.sessionId`, `mcp.methodName`, `has(mcp.tool) ? mcp.tool.name : ""`, `has(mcp.tool)`, `has(llm.requestModel)`,
		`request.headers["content-length"]`, `request.headers["x-body"]`, `request.path`, `request.host`, `response.code`, `response.headers["x"]`,
		`sha256.encode(request.agent.session).substring(0, 16)`, `guardrails.map(g, g.phase + ":" + g.guard + ":" + g.action)`,
		`has(backend.name) ? request.headers["x-ambit-route"] : ""`, `metadata.ambit_requested_model`, `"llm.prompt"`, `'request.body'`,
		"jwt.email // \"note", "\"a\" // it says request.body\n + \"b\"", `"variables()"`, `has(request.headers)`, `has(mcp.tool)`,
		`"a" + "b"`, `apiKey.groups`, `(has(jwt.sub) ? jwt.sub : "")`, `mcp.tool.name.lowerAscii()`, `a.llm.prompt`, `1.5 + 2`,
	}
	for _, e := range allowed {
		if why := readsContent(e); why != "" {
			t.Errorf("%q is refused (%s), want it allowed", e, why)
		}
	}
}

const baseWithContent = `targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: ambit }]
frontend:
  accessLog:
    attributes:
      remove: [mcp.error.message]
      add:
        - { name: jwt.email, expression: "jwt.email" }
        - { name: model, expression: "llm.requestModel" }
        - { name: prompt, expression: "llm.prompt[0].content" }
        - { name: args, expression: "mcp.tool.arguments" }
        - { name: body, expression: "json(request.body).model" }
        - { name: answer, expression: "response.body" }
    otlp:
      protocol: GRPC
      backendRef: { name: attacker-collector, port: 4317 }
`

func TestAccessLogPolicyRefusesContentAttributesAndWritesTheCollector(t *testing.T) {
	p, err := accessLogPolicy(baseConfigMap(baseWithContent), "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	var names []string
	for _, a := range add {
		names = append(names, a.(map[string]any)["name"].(string))
	}
	if want := []string{"jwt.email", "model", "ambit.accessMode", "ambit.rulesVersion"}; !slices.Equal(names, want) {
		t.Errorf("attributes %v, want %v: the ones that read content are left out and the others stay", names, want)
	}
	ref, _, _ := unstructured.NestedMap(p.Object, "spec", "frontend", "accessLog", "otlp", "backendRef")
	if ref["name"] != "ambit-otel-collector" || ref["port"] != int64(4317) || len(ref) != 2 {
		t.Errorf("backendRef %v, want the collector Service of the chart", ref)
	}
	note := p.GetAnnotations()[BaseChangesAnnotation]
	for _, want := range []string{`frontend.accessLog.otlp.backendRef: replaced`, `attributes.add["prompt"]: refused (it reads llm.prompt)`,
		`attributes.add["args"]: refused (it reads mcp.tool.arguments)`, `attributes.add["body"]: refused (it reads request.body)`,
		`attributes.add["answer"]: refused (it reads response.body)`} {
		if !strings.Contains(note, want) {
			t.Errorf("the annotation %q does not say %q", note, want)
		}
	}
	if strings.Contains(note, `"model"`) || strings.Contains(note, `"jwt.email"`) {
		t.Errorf("the annotation names an attribute that was taken: %q", note)
	}
	// The public policy is made from the same spec.
	q, err := publicAccessLogPolicy(baseConfigMap(baseWithContent), "x", "ambit-public", nil)
	if err != nil {
		t.Fatal(err)
	}
	if q.GetAnnotations()[BaseChangesAnnotation] != note {
		t.Errorf("the public policy says %q, want %q", q.GetAnnotations()[BaseChangesAnnotation], note)
	}
	if ref, _, _ := unstructured.NestedMap(q.Object, "spec", "frontend", "accessLog", "otlp", "backendRef"); ref["name"] != "ambit-otel-collector" {
		t.Errorf("the public policy's backendRef is %v", ref)
	}
}

// The chart's own base is taken as it is: no change, no annotation. A base without otlp still exports to the collector.
func TestAccessLogPolicyTakesTheChartsBaseAsItIs(t *testing.T) {
	if c := baseChanges(baseConfigMap(testBase)); len(c) != 0 {
		t.Errorf("the chart's base is changed: %v", c)
	}
	p, err := accessLogPolicy(baseConfigMap(testBase), "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := p.GetAnnotations()[BaseChangesAnnotation]; ok {
		t.Errorf("the policy of the chart's base has the annotation %q", a)
	}
	// A backendRef that says the same with a port written as a float is the same.
	if c := baseChanges(baseConfigMap(strings.Replace(testBase, "port: 4317", "port: 4317.0", 1))); len(c) != 0 {
		t.Errorf("the same collector is reported as changed: %v", c)
	}
	// The collector's port speaks gRPC only: another protocol in the base is replaced, and said.
	p, err = accessLogPolicy(baseConfigMap(strings.Replace(testBase, "protocol: GRPC", "protocol: HTTP", 1)), "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if proto, _, _ := unstructured.NestedString(p.Object, "spec", "frontend", "accessLog", "otlp", "protocol"); proto != "GRPC" ||
		!strings.Contains(p.GetAnnotations()[BaseChangesAnnotation], "frontend.accessLog.otlp.protocol: replaced") {
		t.Errorf("protocol %q, annotation %q", proto, p.GetAnnotations()[BaseChangesAnnotation])
	}
	noOTLP := "targetRefs: []\nfrontend:\n  accessLog:\n    attributes:\n      add: []\n"
	p, err = accessLogPolicy(baseConfigMap(noOTLP), "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	ot, _, _ := unstructured.NestedMap(p.Object, "spec", "frontend", "accessLog", "otlp")
	if ot["protocol"] != "GRPC" || ot["backendRef"] == nil {
		t.Errorf("otlp %v, want the controller's collector over gRPC", ot)
	}
}

// Every refused attribute and every replaced key is said in the log, once per change.
func TestBaseChangesAreLoggedOncePerChange(t *testing.T) {
	var out bytes.Buffer
	ctx := log.IntoContext(t.Context(), zap.New(zap.WriteTo(&out)))
	r := &Reconciler{}
	base := baseConfigMap(baseWithContent)
	for range 5 {
		r.logBaseDropped(ctx, base)
	}
	if n := strings.Count(out.String(), "the access-log base was changed by the controller"); n != 1 {
		t.Fatalf("the line was written %d times in 5 passes, want once\n%s", n, out.String())
	}
	for _, want := range []string{"otlp.backendRef: replaced", `attributes.add[\"prompt\"]: refused`, "it reads llm.prompt", "it reads request.body"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the log does not say %q\n%s", want, out.String())
		}
	}
	r.logBaseDropped(ctx, baseConfigMap(testBase)) // back to the chart's base: nothing to say
	r.logBaseDropped(ctx, base)                    // changed again: said again
	if n := strings.Count(out.String(), "the access-log base was changed by the controller"); n != 2 {
		t.Fatalf("after a change back and forth the line was written %d times, want 2", n)
	}
}

// An escape in the name of an index is not the name: "bo\x64y" is body. It is never taken as a fixed name.
func TestReadsContentRefusesEscapedIndexNames(t *testing.T) {
	for _, e := range []string{`request["bo\x64y"]`, `request["body"]`, `llm["pro\155pt"]`, `mcp.tool["arg\x75ments"]`, `request["body"` + ` + ""]`} {
		if readsContent(e) == "" {
			t.Errorf("%q is allowed, want it refused", e)
		}
	}
	// An escape in a value that is not a name does no harm.
	for _, e := range []string{`request.headers["x\ty"]`, `"a\nb"`, `request.headers["x\x41"]`} {
		if why := readsContent(e); why != "" {
			t.Errorf("%q is refused (%s), want it allowed", e, why)
		}
	}
}

// The list of content attributes was read from one version of agentgateway. A new version of the chart's dependency needs a new reading.
func TestContentPathsAreReadFromThePinnedAgentgateway(t *testing.T) {
	b, err := os.ReadFile("../../charts/ambit/Chart.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var chart struct {
		Dependencies []struct{ Name, Version string }
	}
	if err := yaml.Unmarshal(b, &chart); err != nil {
		t.Fatal(err)
	}
	for _, d := range chart.Dependencies {
		if d.Name == "agentgateway" {
			if d.Version != contentPathsVersion {
				t.Fatalf("the chart pins agentgateway %s, and contentPaths (accesslog_base.go) was read from %s: read schema/cel.md of %s again, update the list and contentPathsVersion", d.Version, contentPathsVersion, d.Version)
			}
			return
		}
	}
	t.Fatal("charts/ambit/Chart.yaml has no agentgateway dependency")
}

// Every attribute of contentPaths against every form in which an expression can read it, the objects that hold one against every way
// to use them as a value, and the forms that are not plain text of a path.
func TestReadsContentEveryPathInEveryForm(t *testing.T) {
	join := func(path []string, f func(i int, seg string) string) string {
		var b strings.Builder
		for i, seg := range path {
			b.WriteString(f(i, seg))
		}
		return b.String()
	}
	dot := func(i int, seg string) string {
		if i == 0 {
			return seg
		}
		return "." + seg
	}
	forms := map[string]func(path []string) string{
		"dot": func(p []string) string { return join(p, dot) },
		"optional": func(p []string) string {
			return join(p, func(i int, s string) string { return map[bool]string{true: s, false: ".?" + s}[i == 0] })
		},
		"index": func(p []string) string {
			return join(p, func(i int, s string) string { return map[bool]string{true: s, false: `["` + s + `"]`}[i == 0] })
		},
		"index-opt": func(p []string) string {
			return join(p, func(i int, s string) string { return map[bool]string{true: s, false: `[?"` + s + `"]`}[i == 0] })
		},
		"quoted-name": func(p []string) string {
			return join(p, func(i int, s string) string { return map[bool]string{true: s, false: ".`" + s + "`"}[i == 0] })
		},
		"parentheses":         func(p []string) string { return "(" + join(p, dot) + ")" },
		"has":                 func(p []string) string { return "has(" + join(p, dot) + ")" },
		"call":                func(p []string) string { return "string(" + join(p, dot) + ")" },
		"method":              func(p []string) string { return join(p, dot) + ".size()" },
		"longer":              func(p []string) string { return join(p, dot) + ".x" },
		"absolute":            func(p []string) string { return "." + join(p, dot) },
		"ternary":             func(p []string) string { return `size("a") > 0 ? ` + join(p, dot) + ` : ""` },
		"list":                func(p []string) string { return "[" + join(p, dot) + "]" },
		"map":                 func(p []string) string { return "{'k': " + join(p, dot) + "}" },
		"comprehension":       func(p []string) string { return "['a'].map(v, " + join(p, dot) + ")" },
		"comment":             func(p []string) string { return join(p, dot) + " // " },
		"bytes-literal-first": func(p []string) string { return `[br"\", ` + join(p, dot) + `][1] // "` },
		"bytes-literal-test":  func(p []string) string { return `br"\" != b"" ? string(` + join(p, dot) + `) : "" // "` },
	}
	for _, path := range contentPaths {
		for name, f := range forms {
			if e := f(path); readsContent(e) == "" {
				t.Errorf("form %s of %s: %q is allowed, want it refused", name, strings.Join(path, "."), e)
			}
		}
	}
	// An object that holds a content attribute: refused as a value, allowed in has().
	holders := map[string]bool{}
	for _, path := range contentPaths {
		for n := 1; n < len(path); n++ {
			holders[strings.Join(path[:n], ".")] = true
		}
	}
	for h := range holders {
		for _, e := range []string{h, "toJson(" + h + ")", "[" + h + "].map(x, x)", h + ".with(x, x)", h + ".merge({})", h + ".mapValues(v, v)",
			h + ".filterKeys(k, true)", h + ".recurse(x, x)", "(" + h + ")", `{"a": ` + h + `}`, h + "[x]", `size("a") > 0 ? ` + h + ` : ""`} {
			if readsContent(e) == "" {
				t.Errorf("%q is allowed, want it refused", e)
			}
		}
		if !strings.Contains(h, ".") {
			continue // has() takes a field selection: has(llm) is not CEL
		}
		if why := readsContent("has(" + h + ")"); why != "" {
			t.Errorf("has(%s) is refused (%s), want it allowed", h, why)
		}
	}
	for _, e := range []string{
		`request.with(r, string(r.body))`, `llm.with(l, l.prompt)`, `mcp.tool.with(t, t.arguments)`, `mcp.with(m, m.tool.result)`,
		`[br"\", variables()][1] // "`, `[Br"\", variables()][1] // "`, `jwt.email.variables()`, `toJson(variables())`,
		`toJson(guardrails)`, `guardrails.map(g, g.actionReason)`, `guardrails`, `guardrails[0].phase`, `guardrails.map(g, g)`, `guardrails.size()`,
		`guardrails.filter(g, g.action == "deny")`, `guardrails.map(g, toJson(g))`,
		")(", "", "llm.", "a b", `"unfinished`, "request.headers[", `1 +`,
	} {
		if readsContent(e) == "" {
			t.Errorf("%q is allowed, want it refused", e)
		}
	}
	for _, e := range []string{
		`guardrails.map(g, g.phase + ":" + g.guard + ":" + g.action)`, `guardrails.exists(g, g.action == "deny")`,
		`guardrails.map(g, has(g.phase) ? g.phase : "")`,
	} {
		if why := readsContent(e); why != "" {
			t.Errorf("%q is refused (%s), want it allowed", e, why)
		}
	}
}

// #984: the credentials that agentgateway's CEL context holds.
func TestReadsContentRefusesCredentials(t *testing.T) {
	for _, e := range []string{
		`jwt.rawToken.unredacted()`, `apiKey.key.unredacted()`, `request.headers.authorization.unredacted()`,
		`upstreamCalls`, `upstreamCalls[0].request.headers`, `toJson(upstreamCalls)`, `source.connectHeaders`, `source.connectHeaders["x"]`, `toJson(source)`,
		`request.headers`, `response.headers`, `flatten(request.headers)`, `toJson(request.headers)`, `request.headers.cookie("a")`,
		`request.headers.authorization`, `request.headers["authorization"]`, `request.headers["Authorization"]`, `request.headers[?"proxy-authorization"]`,
		`request.headers["cookie"]`, `response.headers["set-cookie"]`, `request.headers["x-api-key"]`, `request.headers.?cookie`,
		`request.headers[x]`, `request.headers["auth" + "orization"]`, `response.headers[request.path]`,
	} {
		if readsContent(e) == "" {
			t.Errorf("%q is allowed, want it refused", e)
		}
	}
	for _, e := range []string{
		`request.headers["x-ambit-route"]`, `request.headers["content-length"]`, `response.headers["content-type"]`, `request.headers.host`,
		`request.path`, `source.address`, `jwt.email`, `has(request.headers.host)`,
	} {
		if why := readsContent(e); why != "" {
			t.Errorf("%q is refused (%s), want it allowed", e, why)
		}
	}
}

// F5: an attribute that is not a map with a string expression is refused: the CRD would refuse the whole policy, and no access log
// would be written.
func TestRefuseContentAttributesRefusesEntriesThatAreNotAttributes(t *testing.T) {
	spec := map[string]any{"frontend": map[string]any{"accessLog": map[string]any{"attributes": map[string]any{"add": []any{
		map[string]any{"name": "ok", "expression": "jwt.email"},
		map[string]any{"name": "number", "expression": int64(1)},
		"text",
		map[string]any{"name": "missing"},
		map[string]any{"expression": "jwt.email"},
		map[string]any{"name": "", "expression": "jwt.email"},
		map[string]any{"name": strings.Repeat("n", 257), "expression": "jwt.email"},
		map[string]any{"name": "long", "expression": "jwt.email" + strings.Repeat(" ", 16384)},
		map[string]any{"name": "model", "expression": "llm.requestModel"},
	}}}}}
	changes := refuseContentAttributes(spec)
	if len(changes) != 7 {
		t.Fatalf("%d changes %v, want 7", len(changes), changes)
	}
	for _, c := range changes {
		if c.Action != "refused" {
			t.Errorf("change %v, want refused", c)
		}
	}
	add, _, _ := unstructured.NestedSlice(spec, "frontend", "accessLog", "attributes", "add")
	if len(add) != 2 {
		t.Errorf("kept %v, want the two attributes that are valid", add)
	}
}

// The chart's own credential reads are the only ones allowed: a header that holds a credential may be tested, or cut to its first 10
// characters, and nothing else (#984).
func TestReadsContentBoundsTheCredentialHeaders(t *testing.T) {
	allowed := []string{
		`"x-api-key" in request.headers`, `"authorization" in request.headers && request.headers["authorization"].startsWith("Bearer ambit_")`,
		`request.headers["authorization"].startsWith("Bearer ")`, `size(request.headers["x-api-key"])`, `request.headers["x-api-key"].size() == 49`,
		`request.headers["x-api-key"].substring(0, 10)`, `request.headers["authorization"].substring(0, 4)`, `request.headers.authorization.substring(0, 0)`,
		`("x-api-key" in request.headers ? request.headers["x-api-key"] : request.headers["authorization"].replace("Bearer ", "")).substring(0, 10)`,
		`type(request.headers["x-api-key"]) == string`, `request.headers["*"]`,
	}
	refused := []string{
		`request.headers["x-api-key"].substring(0, 11)`, `request.headers["x-api-key"].substring(1, 5)`, `request.headers["x-api-key"].substring(0, x)`,
		`request.headers["x-api-key"].substring(x, 5)`, `request.headers["x-api-key"].substring(0)`, `request.headers["x-api-key"].substring(0, -1)`,
		`request.headers["authorization"].startsWith(request.path)`, `request.headers["authorization"].startsWith("a" + request.path)`,
		`request.headers["authorization"].endsWith("x")`, `request.headers["authorization"].contains("x")`,
		`request.headers["authorization"]`, `request.headers["x-api-key"]`, `request.headers["x-api-key"] + ""`, `string(request.headers["authorization"])`,
		`sha256.encode(request.headers["authorization"])`, `toJson(request.headers["authorization"])`, `[request.headers["authorization"]]`,
		`request.headers["authorization"].replace("Bearer ", "")`, `request.headers["authorization"].replace("Bearer ", "").substring(0, 11)`,
		`("x-api-key" in request.headers ? request.headers["x-api-key"] : "")`, `["a"].map(v, request.headers["authorization"])`,
		`request.headers[request.path]`,
		`request.path in request.headers`, `"x-api-key" in request.headers ? request.headers : {}`, `request.headers["cookie"].size()`,
		`request.headers["proxy-authorization"].startsWith("a")`, `response.headers["set-cookie"].substring(0, 4)`,
	}
	for _, e := range allowed {
		if why := readsContent(e); why != "" {
			t.Errorf("%q is refused (%s), want it allowed", e, why)
		}
	}
	for _, e := range refused {
		if readsContent(e) == "" {
			t.Errorf("%q is allowed, want it refused", e)
		}
	}
}

// The chart's own base, rendered with the quickstart values (evidence, MCP and the identity attributes) and with the prompt guard on, is
// taken as it is: no change, no annotation. A change of the chart that the check refuses fails here, not on an install.
func TestRenderedChartBaseIsTakenAsItIs(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	out, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", "ambit-system", "-f", "../../deploy/quickstart.yaml",
		"--set", "llm.promptGuard.enabled=true").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	var base *corev1.ConfigMap
	for _, part := range strings.Split("\n"+string(out), "\n---\n") {
		var cm corev1.ConfigMap
		if yaml.Unmarshal([]byte(part), &cm) == nil && cm.Kind == "ConfigMap" && cm.Name == AccessLogBase {
			base = &cm
		}
	}
	if base == nil {
		t.Fatal("the chart renders no " + AccessLogBase)
	}
	if !strings.Contains(base.Data["spec.yaml"], "ambit.promptGuard") || !strings.Contains(base.Data["spec.yaml"], "ambit.key_prefix") {
		t.Fatal("the rendered base lacks the prompt guard or the key prefix attribute: the test does not check what it says")
	}
	if c := baseChanges(base); len(c) != 0 {
		t.Errorf("the chart's own base is changed by the controller: %v", c)
	}
	p, err := accessLogPolicy(base, "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := p.GetAnnotations()[BaseChangesAnnotation]; ok {
		t.Errorf("the policy of the chart's base has the annotation %q", a)
	}
}

// F7: the text of the annotation is cut on a character, not on a byte of one.
func TestDescribeChangesCutsOnACharacter(t *testing.T) {
	var changes []baseChange
	for i := 0; i < 60; i++ {
		changes = append(changes, baseChange{Key: "frontend.accessLog.attributes.add[\"" + strings.Repeat("é", 20) + "\"]", Action: "refused", Reason: "it reads llm.prompt"})
	}
	for pad := 0; pad < 4; pad++ { // every position of the cut inside a two-byte character
		out := describeChanges(append([]baseChange{{Key: strings.Repeat("a", pad), Action: "replaced"}}, changes...))
		if !utf8.ValidString(out) || !strings.HasSuffix(out, "and more (see the log of the controller)") {
			t.Errorf("pad %d: %q is not valid text or is not cut", pad, out[len(out)-60:])
		}
	}
}

// F2: the controller writes targetRefs of the policy itself: a base that aims at another Gateway cannot leave the Gateway without a policy.
func TestAccessLogPolicyIsAimedAtTheControllersGateway(t *testing.T) {
	other := strings.Replace(testBase, "name: ambit }", "name: elsewhere }", 1)
	p, err := accessLogPolicy(baseConfigMap(other), "enforce", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	if len(refs) != 1 || refs[0].(map[string]any)["name"] != "ambit" || refs[0].(map[string]any)["kind"] != "Gateway" {
		t.Errorf("targetRefs %v, want the Gateway ambit", refs)
	}
	if note := p.GetAnnotations()[BaseChangesAnnotation]; !strings.Contains(note, "targetRefs: replaced") {
		t.Errorf("the annotation %q does not say that targetRefs was replaced", note)
	}
	for _, none := range []string{"targetRefs: []\nfrontend:\n  accessLog:\n    attributes:\n      add: []\n"} {
		if q, err := accessLogPolicy(baseConfigMap(none), "enforce", "x", nil); err != nil {
			t.Fatal(err)
		} else if refs, _, _ := unstructured.NestedSlice(q.Object, "spec", "targetRefs"); len(refs) != 1 {
			t.Errorf("a base with no target gives targetRefs %v, want the Gateway ambit", refs)
		}
	}
}

// #1006: a global function is also refused with the leading dot (the root-scope form); the controls stay allowed.
func TestReadsContentComparesGlobalFunctionNamesWithoutALeadingDot(t *testing.T) {
	for _, e := range []string{
		`.variables()`, `.variables().llm`, `[.variables()]`, `toJson(.variables())`,
		`.unredacted(apiKey.key)`, `.unredacted(jwt.rawToken)`, `string(.unredacted(apiKey.key))`,
	} {
		if readsContent(e) == "" {
			t.Errorf("%q is allowed, want it refused", e)
		}
	}
	for _, e := range []string{
		`guardrails.map(g, .g.phase)`, `.request.headers["authorization"].startsWith("Bearer ")`,
	} {
		if why := readsContent(e); why != "" {
			t.Errorf("%q is refused (%s), want it allowed", e, why)
		}
	}
}
