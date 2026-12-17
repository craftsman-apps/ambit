package controller

import (
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Issue 949: every MCP access policy gets the unknown-tool clause last. The guard sets mcpGuardrails.unknownTool
// for a tool name that does not exist; the clause then refuses the call like a tool no rule allows. Without guard
// metadata (protection off) the clause is true and leaves the policy as it was.
func TestUnknownToolClauseIsAddedToEveryMCPPolicy(t *testing.T) {
	private := policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)
	public := policyWith(PublicMCPBackendName+"-access", "mcp", `mcp.tool.target == "wiki"`)
	other := policyWith("ambit-offboarded", "traffic", `!(jwt.email in ["a@b"])`)
	objs := []*unstructured.Unstructured{private, public, other, modelWith("gpt", "true")}
	AddUnknownToolClause(objs)
	want := ` && (` + unknownToolClause + `)`
	for _, o := range []*unstructured.Unstructured{private, public} {
		e := policyExpr(t, o)
		if !strings.HasPrefix(e, "(") || !strings.HasSuffix(e, want) {
			t.Errorf("%s: %s", o.GetName(), e)
		}
	}
	if got := policyExpr(t, private); got != `(mcp.tool.target == "time")`+want {
		t.Errorf("private expression %q", got)
	}
	if got := policyExpr(t, public); got != `(mcp.tool.target == "wiki")`+want {
		t.Errorf("public expression %q", got)
	}
	// other policies and model objects are not changed
	if e, _, _ := unstructured.NestedStringSlice(other.Object, "spec", "traffic", "authorization", "policy", "matchExpressions"); len(e) != 1 || e[0] != `!(jwt.email in ["a@b"])` {
		t.Errorf("other policy changed: %v", e)
	}
	if e, _, _ := unstructured.NestedStringSlice(objs[3].Object, "spec", "policies", "authorization", "policy", "matchExpressions"); e[0] != "true" {
		t.Errorf("model changed: %v", e)
	}
	// adding twice does not stack the clause
	AddUnknownToolClause(objs)
	if strings.Count(policyExpr(t, private), unknownToolClause) != 1 {
		t.Error("the clause was added twice")
	}
}

// The clause is present after audit-only mode rewrites the expression, and the console test clause stays the
// outer suffix because AddConsoleTestClause runs after it.
func TestUnknownToolClauseSurvivesRelaxForAuditAndComesBeforeConsoleTest(t *testing.T) {
	res := Result{Objects: []*unstructured.Unstructured{policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)}}
	relaxed := RelaxForAudit(res, nil, func(*Result) {})
	AddUnknownToolClause(relaxed)
	AddConsoleTestClause(relaxed)
	e := policyExpr(t, relaxed[0])
	if !strings.Contains(e, "("+unknownToolClause+")") {
		t.Errorf("unknown-tool clause missing after RelaxForAudit: %s", e)
	}
	if !strings.HasSuffix(e, consoleTestMCPSuffix) {
		t.Errorf("console test clause is not the outer suffix: %s", e)
	}
}

// A compiled access policy carries the clause after AddUnknownToolClause runs (the reconciler's last step), also
// when its own expression is the deny-all false.
func TestCompiledAccessPolicyGetsUnknownToolClause(t *testing.T) {
	res := Compile(nil, []v1.Server{server("time", "stdio")}, nil, route)
	p := find(t, res.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")
	AddUnknownToolClause(res.Objects)
	if got := policyExpr(t, p); got != `(false)`+unknownToolSuffix {
		t.Errorf("deny-all expression %q", got)
	}
}
