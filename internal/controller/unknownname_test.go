package controller

import (
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/common/types"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Issue 949: every MCP access policy gets the unknown-tool and task-method clauses last. The guard sets
// mcpGuardrails.unknownTool for a tool name that does not exist; the clause then refuses the call like a tool no rule
// allows. Task methods are refused in every mode (a forwarded task result would skip result masking). Without guard
// metadata (protection off) the unknown-tool clause is true and leaves the policy as it was.
func TestMCPFinalClausesAreAddedToEveryMCPPolicy(t *testing.T) {
	private := policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)
	public := policyWith(PublicMCPBackendName+"-access", "mcp", `mcp.tool.target == "wiki"`)
	other := policyWith("ambit-offboarded", "traffic", `!(jwt.email in ["a@b"])`)
	objs := []*unstructured.Unstructured{private, public, other, modelWith("gpt", "true")}
	AddMCPFinalClauses(objs)
	want := ` && (` + unknownToolClause + `) && (` + taskMethodClause + `)`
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
	// adding twice does not stack the clauses
	AddMCPFinalClauses(objs)
	if strings.Count(policyExpr(t, private), unknownToolClause) != 1 || strings.Count(policyExpr(t, private), taskMethodClause) != 1 {
		t.Error("a clause was added twice")
	}
	// Clause text quoted inside an AccessRule value does not count as an added clause (N1): the suffix check appends it.
	quoted := policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "`+unknownToolClause+`"`)
	AddMCPFinalClauses([]*unstructured.Unstructured{quoted})
	if e := policyExpr(t, quoted); !strings.HasSuffix(e, finalClausesSuffix) {
		t.Errorf("clause text in a quoted string skipped the suffix: %s", e)
	}
	AddMCPFinalClauses([]*unstructured.Unstructured{quoted})
	if e := policyExpr(t, quoted); strings.Count(e, finalClausesSuffix) != 1 {
		t.Errorf("quoted-string policy got the suffix twice: %s", e)
	}
}

// The clauses are present after audit-only mode rewrites the expression, and the console test clause stays the
// outer suffix because AddConsoleTestClause runs after it.
func TestMCPFinalClausesSurviveRelaxForAuditAndComeBeforeConsoleTest(t *testing.T) {
	res := Result{Objects: []*unstructured.Unstructured{policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)}}
	relaxed := RelaxForAudit(res, nil, func(*Result) {})
	AddMCPFinalClauses(relaxed)
	AddConsoleTestClause(relaxed)
	e := policyExpr(t, relaxed[0])
	if !strings.Contains(e, "("+unknownToolClause+")") || !strings.Contains(e, "("+taskMethodClause+")") {
		t.Errorf("final clauses missing after RelaxForAudit: %s", e)
	}
	if !strings.HasSuffix(e, consoleTestMCPSuffix) {
		t.Errorf("console test clause is not the outer suffix: %s", e)
	}
}

// A compiled access policy carries the clauses after AddMCPFinalClauses runs (the reconciler's last step), also when
// its own expression is the deny-all false.
func TestCompiledAccessPolicyGetsMCPFinalClauses(t *testing.T) {
	res := Compile(nil, []v1.Server{server("time", "stdio")}, nil, route)
	p := find(t, res.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")
	AddMCPFinalClauses(res.Objects)
	if got := policyExpr(t, p); got != `(false)`+unknownToolSuffix+taskMethodSuffix {
		t.Errorf("deny-all expression %q", got)
	}
}

// evalMCPPolicy evaluates a generated MCP access expression for a JWT caller (group eng, no agent scope).
func evalMCPPolicy(t *testing.T, expr string, mcp any) string {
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
		"mcpGuardrails": nil, "proxy": nil, "source": map[string]any{"address": "10.1.2.3"},
	})
	if err != nil {
		t.Fatalf("eval failed: %v\n%s", err, expr)
	}
	return fmt.Sprint(v.Value())
}

// Finding 3: a task-aware fixture (a policy that allows everything, and an MCP request with the task fields) is
// refused for every task method in enforcing mode and after the audit-only rewrite, while a normal tool call still
// passes. The gateway never forwards tasks/get, tasks/result, tasks/cancel, tasks/list or tasks/update.
func TestTaskMethodsAreRefusedInBothModes(t *testing.T) {
	allow := func() []*unstructured.Unstructured {
		return []*unstructured.Unstructured{policyWith(MCPBackendName+"-access", "mcp", "true")}
	}
	enforced := allow()
	AddMCPFinalClauses(enforced)
	AddConsoleTestClause(enforced)

	relaxed := RelaxForAudit(Result{Objects: allow()}, nil, func(*Result) {})
	AddMCPFinalClauses(relaxed)
	AddConsoleTestClause(relaxed)

	toolCall := map[string]any{"tool": map[string]any{"target": "time", "name": "now"}}
	normal := map[string]any{"methodName": "tools/call", "tool": toolCall["tool"]}
	degenerate := map[string]any{"methodName": "", "tools": map[string]any{}}
	for _, tc := range []struct {
		name  string
		objs  []*unstructured.Unstructured
		mcp   any
		allow bool
	}{
		{"enforce normal tool call", enforced, normal, true},
		{"audit normal tool call", relaxed, normal, true},
		{"enforce non-task MCP method", enforced, map[string]any{"methodName": "prompts/get"}, true},
		{"enforce null MCP", enforced, nil, true},
	} {
		if got := evalMCPPolicy(t, policyExpr(t, tc.objs[0]), tc.mcp); (got == "true") != tc.allow {
			t.Errorf("%s: policy eval %q, want allow=%v", tc.name, got, tc.allow)
		}
	}
	for _, method := range []string{"tasks/get", "tasks/result", "tasks/cancel", "tasks/list", "tasks/update"} {
		for _, tc := range []struct {
			name string
			objs []*unstructured.Unstructured
		}{{"enforce", enforced}, {"audit", relaxed}} {
			// Include a resolved tool too: even a request the rule would allow is refused by the task-method clause.
			m := map[string]any{"methodName": method, "task": map[string]any{"target": "time", "name": "t"}, "tool": map[string]any{"target": "time", "name": "now"}}
			if got := evalMCPPolicy(t, policyExpr(t, tc.objs[0]), m); got != "false" {
				t.Errorf("%s %s: policy eval %q, want false", tc.name, method, got)
			}
		}
	}
	// A policy with no methodName or no mcp stays allowed (the clause is null-safe).
	for _, tc := range []struct {
		name string
		objs []*unstructured.Unstructured
		mcp  any
	}{{"enforce no methodName", enforced, map[string]any{}}, {"audit no mcp", relaxed, nil}, {"audit degenerate", relaxed, degenerate}} {
		if got := evalMCPPolicy(t, policyExpr(t, tc.objs[0]), tc.mcp); got != "true" {
			t.Errorf("%s: policy eval %q, want true", tc.name, got)
		}
	}
}
