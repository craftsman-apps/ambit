package controller

import (
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
