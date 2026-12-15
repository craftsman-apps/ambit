package controller

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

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
		"jwt.email // \"note", "\"a\" // it says request.body\n + \"b\"", `has(variables)`, `"variables()"`,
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
	for _, e := range []string{`request.headers["x\ty"]`, `"a\nb"`, `has(request.headers["x\x41"]) ? "yes" : "no"`} {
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
