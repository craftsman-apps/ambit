package identity

import (
	"strings"
	"testing"
)

// The console test key (docs/maintainers/console-test-key.md): the chart's attribute equals the Go fragment, the public front
// door refuses a key with the mark, the console gets the in-cluster gateway address, and only the controller may write the
// ConfigMap that holds the readiness mark.
func TestChartConsoleTestKey(t *testing.T) {
	docs := render(t)
	if got := attr(t, docs, "ambit.console_test"); got != ConsoleTestAttr {
		t.Errorf("ambit.console_test = %s, want %s", got, ConsoleTestAttr)
	}

	if got := attr(t, docs, "ambit.key_prefix"); got != KeyPrefix {
		t.Errorf("ambit.key_prefix = %s, want %s", got, KeyPrefix)
	}

	front := render(t, "--set", "frontDoor.enabled=true", "--set", "frontDoor.host=mcp-public.example.com", "--set", "frontDoor.tls.certificateSecret=tls",
		"--set", "evidence.enabled=true", "--set", "limits.enabled=true", "--set", "protection.enabled=true")
	var refused bool
	for _, d := range front {
		if d["kind"] != "AgentgatewayPolicy" {
			continue
		}
		var cur any = d
		for _, k := range []string{"spec", "traffic", "authorization", "policy", "matchExpressions"} {
			m, _ := cur.(map[string]any)
			cur = m[k]
		}
		exprs, _ := cur.([]any)
		for _, e := range exprs {
			if e == NoConsoleTest && strings.Contains(get(t, d, "metadata", "name").(string), "public") {
				refused = true
			}
		}
	}
	if !refused {
		t.Error("the public front door does not refuse a console test key")
	}

	policy := find(t, docs, "ValidatingAdmissionPolicy", "ambit-access-mode-writer")
	if !strings.Contains(get(t, policy, "spec", "validations").([]any)[0].(map[string]any)["expression"].(string), "system:serviceaccount:ambit-system:ambit-controller") {
		t.Error("ambit-access-mode may be written by someone other than the controller")
	}
	if ops := get(t, policy, "spec", "matchConstraints", "resourceRules").([]any)[0].(map[string]any)["operations"]; contains(ops, "DELETE") {
		t.Error("a delete of ambit-access-mode is refused: a deleted mark must be allowed (it makes the console refuse)")
	}
	find(t, docs, "ValidatingAdmissionPolicyBinding", "ambit-access-mode-writer")

	env := func(docs []doc) map[string]string {
		out := map[string]string{}
		c := get(t, find(t, docs, "Deployment", "ambit-console"), "spec", "template", "spec", "containers").([]any)[0]
		for _, e := range get(t, c, "env").([]any) {
			m := e.(map[string]any)
			out[m["name"].(string)], _ = m["value"].(string)
		}
		return out
	}
	e := env(docs)
	if e["AMBIT_TEST_CALLS"] != "true" || !strings.HasPrefix(e["AMBIT_GATEWAY_URL"], "http://ambit.ambit-system.svc.cluster.local:") {
		t.Errorf("console env %v", e)
	}
	if off := env(render(t, "--set", "console.testCalls.enabled=false")); off["AMBIT_TEST_CALLS"] != "" {
		t.Error("console.testCalls.enabled=false does not switch the buttons off")
	}
	tls := env(render(t, "--set", "gateway.tls.enabled=true", "--set", "gateway.tls.certificateSecret=tls"))
	if !strings.HasPrefix(tls["AMBIT_GATEWAY_URL"], "https://ambit.ambit-system.svc.cluster.local:") {
		t.Errorf("with TLS on the console must use https: %q", tls["AMBIT_GATEWAY_URL"])
	}
}
