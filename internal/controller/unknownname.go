package controller

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// unknownToolClause is appended to every MCP access policy. The guard sets mcpGuardrails.unknownTool on a call whose
// tool name does not exist on a pinned server; the access check then refuses it like any tool no rule grants, so the
// caller gets the same answer as a denied tool (issue 949). A missing guard (protection off) leaves it true.
const unknownToolClause = "mcpGuardrails == null || !has(mcpGuardrails.unknownTool)"

var unknownToolSuffix = " && (" + unknownToolClause + ")"

// AddUnknownToolClause adds the unknown-tool refusal clause to both MCP access policies of the final object list.
// Like AddConsoleTestClause it runs last, after audit-only mode has rewritten the expressions, so no mode removes it;
// it runs before AddConsoleTestClause so that clause stays the outer suffix of the expression. Calling it twice
// changes nothing.
func AddUnknownToolClause(objs []*unstructured.Unstructured) {
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		path := []string{"spec", "backend", "mcp", "authorization", "policy", "matchExpressions"}
		e, _, _ := unstructured.NestedStringSlice(o.Object, path...)
		if len(e) != 1 || strings.Contains(e[0], unknownToolClause) {
			continue
		}
		_ = unstructured.SetNestedStringSlice(o.Object, []string{"(" + e[0] + ")" + unknownToolSuffix}, path...)
	}
}
