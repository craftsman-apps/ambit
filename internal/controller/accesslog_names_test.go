package controller

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// The collector reads the first entry when an attribute name is listed twice (transform/session hashes that one), so the access-log policy must
// list every name once. This builds the policies of every Gateway from the chart's own base, with every conditional attribute on (public Gateway,
// prompt guard, guard call IDs) and audit-only fields of many chunks, and checks each name is in `add` once and not also in `remove`.
func TestAccessLogAttributeNamesAreUnique(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	out, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", "ambit-system", "-f", "../../deploy/quickstart.yaml",
		"-f", "../../test/frontdoor/values.yaml", "--set", "evidence.enabled=true", "--set", "llm.promptGuard.enabled=true",
		"--set", "protection.enabled=true").CombinedOutput()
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
	for _, name := range []string{"ambit.ingress", "ambit.promptGuard", "ambit.call_id"} { // the conditional attributes are in this render
		if !strings.Contains(base.Data["spec.yaml"], "name: "+name) {
			t.Fatalf("the rendered base lacks %s: the test does not check what it says", name)
		}
	}
	var fields []any
	for i := 1; i <= 8; i++ {
		fields = append(fields, map[string]any{"name": fmt.Sprintf("ambit.wouldRefuse.%d", i), "expression": `"n/a"`})
	}
	fields = append(fields, map[string]any{"name": "ambit.wouldRefuseTool", "expression": `"n/a"`})
	policies, err := accessLogPolicies(base, "audit", "x", fields, fields[len(fields)-1:], "ambit-public")
	if err != nil {
		t.Fatal(err)
	}
	if len(policies) != 2 {
		t.Fatalf("%d policies, want the private and the public one", len(policies))
	}
	for _, p := range policies {
		assertUniqueAttributeNames(t, p)
	}
}

func assertUniqueAttributeNames(t *testing.T, p *unstructured.Unstructured) {
	t.Helper()
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	remove, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "remove")
	if len(add) < 20 {
		t.Fatalf("%s lists only %d attributes: the test does not check what it says", p.GetName(), len(add))
	}
	seen := map[string]bool{}
	for _, a := range add {
		n, _ := a.(map[string]any)["name"].(string)
		if n == "" {
			t.Errorf("%s: an attribute without a name: %v", p.GetName(), a)
		}
		if seen[n] {
			t.Errorf("%s: the attribute name %q is listed twice", p.GetName(), n)
		}
		seen[n] = true
	}
	for _, r := range remove {
		if seen[r] {
			t.Errorf("%s: %q is both added and removed", p.GetName(), r)
		}
	}
}
