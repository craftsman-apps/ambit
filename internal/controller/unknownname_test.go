package controller

import (
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/common/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func refuseExprs(t *testing.T, o *unstructured.Unstructured) []string {
	t.Helper()
	action, _, _ := unstructured.NestedString(o.Object, "spec", "backend", "mcp", "authorization", "action")
	if action != "Require" {
		t.Fatalf("%s: action %q, want Require", o.GetName(), action)
	}
	e, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if len(e) != 2 || e[0] != unknownToolClause || e[1] != taskMethodClause {
		t.Fatalf("%s: expressions %v", o.GetName(), e)
	}
	return e
}

// Issue 949: every MCP backend gets a separate Require policy with the unknown-tool and task-method clauses. The
// Allow access policy keeps its own expression unchanged; agentgateway merges both policies, and Require rules are
// cumulative (all must match), Allow rules are OR'd. Keeping the clauses out of the Allow expression matters because
// the CRD caps each matchExpressions[] item at 16,384 characters.
func TestMCPRefusePolicyIsGeneratedForBothBackends(t *testing.T) {
	r := Compile(nil, []v1.Server{server("time", "stdio"), onDoor(server("wiki", "stdio"))},
		[]v1.AccessRule{toolRule("eng-time", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"now"}})}, route)
	for _, backend := range []string{MCPBackendName, PublicMCPBackendName} {
		refuse := find(t, r.Objects, "AgentgatewayPolicy", refusePolicyName(backend))
		refuseExprs(t, refuse)
		ts, _, _ := unstructured.NestedSlice(refuse.Object, "spec", "targetRefs")
		if len(ts) != 1 {
			t.Fatalf("%s targetRefs %v", backend, ts)
		}
		tr := ts[0].(map[string]any)
		if tr["kind"] != "AgentgatewayBackend" || tr["name"] != backend {
			t.Errorf("%s targets %v", backend, tr)
		}
		access := find(t, r.Objects, "AgentgatewayPolicy", backend+"-access")
		if e := policyExpr(t, access); strings.Contains(e, unknownToolClause) || strings.Contains(e, taskMethodClause) {
			t.Errorf("%s access expression carries the mandatory clauses: %s", backend, e)
		}
	}
	// The private refuse policy is owned by the Servers like the access policy and backend; the public one has no
	// owner refs, as deleting it before the backend could leave the backend without authorization.
	if refs := find(t, r.Objects, "AgentgatewayPolicy", refusePolicyName(MCPBackendName)).GetOwnerReferences(); len(refs) != 2 {
		t.Errorf("private refuse owners %v", refs)
	}
	if refs := find(t, r.Objects, "AgentgatewayPolicy", refusePolicyName(PublicMCPBackendName)).GetOwnerReferences(); len(refs) != 0 {
		t.Errorf("public refuse owners %v", refs)
	}
}

// Audit-only mode relaxes only the Allow access policy; the Require policy survives unchanged, and the console test
// clause is added only to the Allow policy.
func TestMCPRefusePolicySurvivesAuditMode(t *testing.T) {
	res := Compile(nil, []v1.Server{server("time", "stdio")},
		[]v1.AccessRule{toolRule("eng-time", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"now"}})}, route)
	refuseBefore := refuseExprs(t, find(t, res.Objects, "AgentgatewayPolicy", refusePolicyName(MCPBackendName)))
	relaxed := RelaxForAudit(res, nil, func(*Result) {})
	if e := policyExpr(t, find(t, relaxed, "AgentgatewayPolicy", MCPBackendName+"-access")); !strings.HasPrefix(e, "(true) && (") {
		t.Errorf("relaxed access %q", e)
	}
	AddConsoleTestClause(relaxed)
	if e := policyExpr(t, find(t, relaxed, "AgentgatewayPolicy", MCPBackendName+"-access")); !strings.HasSuffix(e, consoleTestMCPSuffix) {
		t.Errorf("relaxed access lacks the console test clause %q", e)
	}
	refuse := find(t, relaxed, "AgentgatewayPolicy", refusePolicyName(MCPBackendName))
	for i, e := range refuseExprs(t, refuse) {
		if e != refuseBefore[i] {
			t.Errorf("audit mode changed refuse expression %d: %s", i, e)
		}
	}
	if strings.Contains(anyExpr(t, refuse), "consoleTest") {
		t.Errorf("console test clause got into the Require policy: %v", anyExpr(t, refuse))
	}
}

func anyExpr(t *testing.T, o *unstructured.Unstructured) string {
	t.Helper()
	e, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	return strings.Join(e, " && ")
}

// A compiled access policy does not carry the mandatory clauses, also when its own expression is the deny-all false;
// the Require policy carries them.
func TestCompiledAccessPolicyKeepsItsOwnExpression(t *testing.T) {
	res := Compile(nil, []v1.Server{server("time", "stdio")}, nil, route)
	p := find(t, res.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")
	if got := policyExpr(t, p); got != "false" {
		t.Errorf("deny-all expression %q", got)
	}
	refuseExprs(t, find(t, res.Objects, "AgentgatewayPolicy", refusePolicyName(MCPBackendName)))
}

// A valid access expression at the CRD's 16,384-byte limit stays at that limit after the controller's final steps:
// the two mandatory clauses live in the separate Require policy, so the Allow expression (its own rules plus the
// console-test clause added last) gains no characters and the Kubernetes API server accepts the policy after an
// upgrade. (Before the split, AddMCPFinalClauses appended ~147 characters and pushed such a policy over the limit.)
func TestAccessExpressionAtCRDLimitIsNotExtended(t *testing.T) {
	// The old final expression was the compiled one wrapped with the console-test suffix. Set the compiled
	// expression to the length that makes that final expression exactly 16,384 bytes.
	baseLimit := 16384 - 2 - len(consoleTestMCPSuffix)
	toolsAtLimit, n := toolsForAccessExpressionLength(t, baseLimit)
	r := Compile(nil, []v1.Server{server("time", "stdio")},
		[]v1.AccessRule{toolRule("eng-many", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: toolsAtLimit})}, route)
	got := accessExpr(t, r, MCPBackendName+"-access")
	if len(got) != n {
		t.Fatalf("access expression is %d characters, want the old limit minus the console-test suffix %d", len(got), n)
	}
	if strings.Contains(got, unknownToolClause) || strings.Contains(got, taskMethodClause) {
		t.Fatalf("the access expression was extended with the mandatory clauses")
	}
	// The reconciler's last step adds the console-test clause: the final Allow expression is exactly at the CRD cap.
	AddConsoleTestClause(r.Objects)
	if final := accessExpr(t, r, MCPBackendName+"-access"); len(final) != 16384 {
		t.Fatalf("final access expression is %d characters, want 16384", len(final))
	}
	refuseExprs(t, find(t, r.Objects, "AgentgatewayPolicy", refusePolicyName(MCPBackendName)))
}

// Upgrade path against the real API server: the controller applies an Allow policy whose final expression is at the
// old 16,384-byte limit together with the separate Require policy, and agentgateway's CRD accepts both. Before the
// split the clauses were appended to this expression and the API server refused the policy, leaving the old one active.
func TestMCPPolicyAtCRDLimitIsAcceptedWithSeparateRequirePolicy(t *testing.T) {
	needEnv(t)
	ns := "ambit-mcp-limit"
	namespace(t, ns)
	ctx := t.Context()
	baseLimit := 16384 - 2 - len(consoleTestMCPSuffix)
	toolsAtLimit, n := toolsForAccessExpressionLength(t, baseLimit)
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns},
		Spec: v1.ServerSpec{URL: "https://time.example.test/mcp"}}
	rule := &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng-many", Namespace: ns},
		Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: toolsAtLimit}}}}
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := envClient.Create(ctx, rule); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	p, err := genGet(ctx, ns, "AgentgatewayPolicy", MCPBackendName+"-access")
	if err != nil {
		t.Fatal(err)
	}
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if len(e) != 1 || len(e[0]) != 16384 {
		t.Fatalf("final access expression length %d, want 16384 (base %d)", len(strings.Join(e, "")), n)
	}
	if strings.Contains(e[0], unknownToolClause) || strings.Contains(e[0], taskMethodClause) {
		t.Fatalf("final access expression carries the mandatory clauses")
	}
	refuse, err := genGet(ctx, ns, "AgentgatewayPolicy", refusePolicyName(MCPBackendName))
	if err != nil {
		t.Fatal(err)
	}
	refuseExprs(t, refuse)
}

// toolsForAccessExpressionLength returns a tool list whose single AccessRule compiles to an access expression of
// exactly want characters, using valid CRD tool names (up to 128 characters of A-Za-z0-9_.-).
func toolsForAccessExpressionLength(t *testing.T, want int) ([]string, int) {
	t.Helper()
	exprOf := func(tools []string) int {
		r := Compile(nil, []v1.Server{server("time", "stdio")},
			[]v1.AccessRule{toolRule("eng-many", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: tools})}, route)
		return len(accessExpr(t, r, MCPBackendName+"-access"))
	}
	var tools []string
	for i := 0; ; i++ {
		name := fmt.Sprintf("a%05d", i)
		trial := append(append([]string(nil), tools...), name)
		n := exprOf(trial)
		if n > want {
			if len(tools) == 0 {
				t.Fatalf("the empty access expression is longer than %d", want)
			}
			// Grow the last tool name so the current expression reaches want exactly.
			diff := want - exprOf(tools)
			if diff <= 0 || diff > 120 {
				t.Fatalf("cannot tune the access expression to %d (current %d, diff %d)", want, exprOf(tools), diff)
			}
			tools[len(tools)-1] += strings.Repeat("x", diff)
			break
		}
		tools = trial
		if n == want {
			break
		}
	}
	n := exprOf(tools)
	if n != want {
		t.Fatalf("tuned access expression is %d characters, want %d", n, want)
	}
	return tools, n
}

// evalMCPPolicy evaluates a generated MCP policy expression for a JWT caller (group eng, no agent scope), with
// optional mcpGuardrails metadata.
func evalMCPPolicy(t *testing.T, expr string, mcp, guardrails any) string {
	t.Helper()
	ast, iss := refusalEnv.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("does not compile: %v\n%s", iss.Err(), expr)
	}
	prg, err := refusalEnv.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := prg.Eval(map[string]any{
		"request":  map[string]any{"host": "mcp.example.com", "headers": map[string]any{}, "startTime": types.Timestamp{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}},
		"response": map[string]any{"code": 200}, "jwt": map[string]any{"sub": "s", "email": "a@example.com", "groups": []any{"eng"}},
		"apiKey": map[string]any{}, "mcp": mcp, "llm": nil, "guardrails": nil, "metadata": map[string]any{},
		"mcpGuardrails": guardrails, "proxy": nil, "source": map[string]any{"address": "10.1.2.3"},
	})
	if err != nil {
		t.Fatalf("eval failed: %v\n%s", err, expr)
	}
	return fmt.Sprint(v.Value())
}

// evalMCPPolicies combines one backend's Allow access policy and its Require policy the way agentgateway's
// RuleSets::merge does: all Require expressions must hold, and the Allow expression must match.
func evalMCPPolicies(t *testing.T, access string, refuse []string, mcp, guardrails any) bool {
	t.Helper()
	if evalMCPPolicy(t, access, mcp, guardrails) != "true" {
		return false
	}
	for _, e := range refuse {
		if evalMCPPolicy(t, e, mcp, guardrails) != "true" {
			return false
		}
	}
	return true
}

// Finding 3: a task-aware request with task fields is refused for every task method in enforcing mode and after the
// audit-only rewrite, while a normal tool call still passes. A request marked by the guard's unknownTool metadata is
// refused too (both values). The gateway never forwards tasks/get, tasks/result, tasks/cancel, tasks/list or
// tasks/update.
func TestTaskMethodsAreRefusedInBothModes(t *testing.T) {
	res := Compile(nil, []v1.Server{server("time", "stdio")},
		[]v1.AccessRule{toolRule("all", []string{"eng"}, false, v1.ServerAccess{Name: "time"})}, route)
	enforced := res.Objects
	relaxed := RelaxForAudit(res, nil, func(*Result) {})
	AddConsoleTestClause(relaxed)

	accessOf := func(objs []*unstructured.Unstructured) string {
		return policyExpr(t, find(t, objs, "AgentgatewayPolicy", MCPBackendName+"-access"))
	}
	refuseOf := func(objs []*unstructured.Unstructured) []string {
		return refuseExprs(t, find(t, objs, "AgentgatewayPolicy", refusePolicyName(MCPBackendName)))
	}
	normal := map[string]any{"methodName": "tools/call", "tool": map[string]any{"target": "time", "name": "now"}}
	degenerate := map[string]any{"methodName": "", "tools": map[string]any{}}
	for _, tc := range []struct {
		name string
		objs []*unstructured.Unstructured
	}{
		{"enforce normal tool call", enforced},
		{"audit normal tool call", relaxed},
	} {
		if !evalMCPPolicies(t, accessOf(tc.objs), refuseOf(tc.objs), normal, nil) {
			t.Errorf("%s: policy refused, want allow", tc.name)
		}
	}
	// Each mandatory clause is null-safe: no MCP, no methodName or a non-tool MCP method leaves it true.
	for _, expr := range []string{unknownToolClause, taskMethodClause} {
		for _, tc := range []struct {
			name string
			mcp  any
		}{
			{"normal", normal},
			{"prompts/get", map[string]any{"methodName": "prompts/get"}},
			{"null MCP", nil},
			{"no methodName", map[string]any{}},
			{"degenerate", degenerate},
		} {
			if got := evalMCPPolicy(t, expr, tc.mcp, nil); got != "true" {
				t.Errorf("clause %q on %s: eval %q, want true", expr, tc.name, got)
			}
		}
	}
	for _, method := range []string{"tasks/get", "tasks/result", "tasks/cancel", "tasks/list", "tasks/update"} {
		for _, tc := range []struct {
			name string
			objs []*unstructured.Unstructured
		}{{"enforce", enforced}, {"audit", relaxed}} {
			// Include a resolved tool too: even a request the rule would allow is refused by the task-method clause.
			m := map[string]any{"methodName": method, "task": map[string]any{"target": "time", "name": "t"}, "tool": map[string]any{"target": "time", "name": "now"}}
			if evalMCPPolicies(t, accessOf(tc.objs), refuseOf(tc.objs), m, nil) {
				t.Errorf("%s %s: policy allows, want false", tc.name, method)
			}
		}
	}
	// The guard's unknownTool marker (unknown name "1" or deferred pin failure "rule") is refused in both modes;
	// without guard metadata (protection off) the clauses leave the policy as it was.
	for _, marker := range []string{"1", "rule"} {
		for _, tc := range []struct {
			name string
			objs []*unstructured.Unstructured
		}{{"enforce", enforced}, {"audit", relaxed}} {
			if evalMCPPolicies(t, accessOf(tc.objs), refuseOf(tc.objs), normal, map[string]any{"unknownTool": marker}) {
				t.Errorf("%s unknownTool=%s: policy allows, want false", tc.name, marker)
			}
		}
	}
	if !evalMCPPolicies(t, accessOf(enforced), refuseOf(enforced), normal, nil) {
		t.Error("normal call without guard metadata refused")
	}
}
