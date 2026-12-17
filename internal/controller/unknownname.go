package controller

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The mandatory MCP authorization checks live in their own backend Require policy, not in the access expression:
// agentgateway's CRD caps each matchExpressions[] item at 16,384 characters, and appending them to the Allow
// expression would push a policy already near that limit over it. Require rules are cumulative and merge with the
// Allow policy (RuleSets::merge: all Require must hold, Allow rules are OR'd), so both policies always apply.

// unknownToolClause refuses a call the guard marked with mcpGuardrails.unknownTool: an unknown tool name or a pin
// failure deferred for a caller without a grant (#949, #1088). A missing guard (protection off) leaves it true.
const unknownToolClause = "mcpGuardrails == null || !has(mcpGuardrails.unknownTool)"

// taskMethodClause refuses every task method (tasks/get, tasks/result, tasks/cancel, tasks/list, tasks/update) in
// every mode, including audit-only mode: a forwarded task result would skip result masking (#941, #949).
const taskMethodClause = `mcp == null || !has(mcp.methodName) || !(mcp.methodName.startsWith("tasks/"))`

// refusePolicyName is the AgentgatewayPolicy that holds the mandatory MCP checks for backend (ambit-mcp-refuse and
// ambit-mcp-public-refuse).
func refusePolicyName(backend string) string { return backend + "-refuse" }

// mcpRefusePolicy builds the Require policy attached to an MCP backend. RelaxForAudit rewrites only the Allow
// access policy (`<backend>-access`), so these clauses survive audit-only mode.
func mcpRefusePolicy(backend, namespace string) *unstructured.Unstructured {
	return generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", refusePolicyName(backend), namespace, map[string]any{
		"targetRefs": []any{map[string]any{"group": "agentgateway.dev", "kind": "AgentgatewayBackend", "name": backend}},
		"backend": map[string]any{
			"mcp": map[string]any{"authorization": map[string]any{
				"action": "Require",
				"policy": map[string]any{"matchExpressions": []any{unknownToolClause, taskMethodClause}},
			}},
		},
	})
}
