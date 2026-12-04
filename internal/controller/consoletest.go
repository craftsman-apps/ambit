package controller

import (
	"strings"

	"github.com/craftsman-apps/ambit/internal/identity"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The console test key (docs/maintainers/console-test-key.md). A test key may reach only the targets in its own list,
// and the console makes one only while the gateway is proven to enforce that.
const (
	// ConsoleTestContract is part of the rules version: adding or removing the clause changes the version, so the change
	// passes the activation gate, and a controller that does not know the clause publishes a version that no mark matches.
	ConsoleTestContract = "consoleTestClause:1"
	// ConsoleTestMCPKey is the data key of AccessModeConfigMap that holds the rules version for which every MCP access
	// policy carries the test-key clause. It is written only by publishMode, after agentgateway accepted the change, and
	// the console trusts it only while it equals the rules version published in the same ConfigMap.
	ConsoleTestMCPKey = "consoleTestMCP"
)

func isMCPAccessPolicy(o *unstructured.Unstructured) bool {
	return o.GetKind() == "AgentgatewayPolicy" && (o.GetName() == MCPBackendName+"-access" || o.GetName() == PublicMCPBackendName+"-access")
}

var consoleTestMCPSuffix = " && (" + identity.ConsoleTestMCPScope + ")"

// AddConsoleTestClause adds the test-key clause to every MCP access policy of the final object list. It runs last,
// after audit-only mode has rewritten the expressions, so that no mode removes it. Calling it twice changes nothing.
func AddConsoleTestClause(objs []*unstructured.Unstructured) {
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		path := []string{"spec", "backend", "mcp", "authorization", "policy", "matchExpressions"}
		e, _, _ := unstructured.NestedStringSlice(o.Object, path...)
		if len(e) != 1 || strings.HasSuffix(e[0], consoleTestMCPSuffix) {
			continue
		}
		_ = unstructured.SetNestedStringSlice(o.Object, []string{"(" + e[0] + ")" + consoleTestMCPSuffix}, path...)
	}
}

// ConsoleTestMCPMissing returns the MCP access policies of the list that do not carry the clause (the inventory check).
func ConsoleTestMCPMissing(objs []*unstructured.Unstructured) []string {
	var missing []string
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		e, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
		if len(e) != 1 || !strings.HasSuffix(e[0], consoleTestMCPSuffix) {
			missing = append(missing, o.GetName())
		}
	}
	return missing
}
