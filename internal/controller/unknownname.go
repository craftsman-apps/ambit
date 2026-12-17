package controller

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// unknownToolClause is appended to every MCP access policy. The guard sets mcpGuardrails.unknownTool on a call whose
// tool name does not exist on a pinned server; the access check then refuses it like any tool no rule grants, so the
// caller gets the same answer as a denied tool (issue 949). A missing guard (protection off) leaves it true.
const unknownToolClause = "mcpGuardrails == null || !has(mcpGuardrails.unknownTool)"

// taskMethodClause refuses every task method (tasks/get, tasks/result, tasks/cancel, tasks/list, tasks/update) in
// every mode, including audit-only mode: a forwarded task result would skip result masking (#941, #949). It is
// appended with the unknown-tool clause, after the audit-only rewrite, so that rewrite cannot drop it.
const taskMethodClause = `mcp == null || !has(mcp.methodName) || !(mcp.methodName.startsWith("tasks/"))`

var (
	unknownToolSuffix = " && (" + unknownToolClause + ")"
	taskMethodSuffix  = " && (" + taskMethodClause + ")"
	// finalClausesSuffix is the suffix AddMCPFinalClauses adds, in order.
	finalClausesSuffix = unknownToolSuffix + taskMethodSuffix
)

// AddMCPFinalClauses adds the unknown-tool and task-method clauses to both MCP access policies of the final object
// list. Like AddConsoleTestClause it runs last, after audit-only mode has rewritten the expressions, so no mode removes
// them; it runs before AddConsoleTestClause so that clause stays the outer suffix of the expression. Calling it twice
// changes nothing. A suffix check (not a substring check) avoids matching clause text quoted in an AccessRule value.
func AddMCPFinalClauses(objs []*unstructured.Unstructured) {
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		path := []string{"spec", "backend", "mcp", "authorization", "policy", "matchExpressions"}
		e, _, _ := unstructured.NestedStringSlice(o.Object, path...)
		if len(e) != 1 {
			continue
		}
		expr := e[0]
		if strings.HasSuffix(expr, finalClausesSuffix) || strings.HasSuffix(expr, finalClausesSuffix+")"+consoleTestMCPSuffix) {
			continue
		}
		_ = unstructured.SetNestedStringSlice(o.Object, []string{"(" + expr + ")" + finalClausesSuffix}, path...)
	}
}
