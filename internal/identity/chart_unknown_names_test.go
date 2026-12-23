package identity

import (
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
)

// agentgateway runs a response rule on every answer of a selected request, also on its own refusals, and a body expression that
// fails turns the answer into a 503. proxy is null, or has no error, when nothing failed.
func TestUnknownNamesRuleLeavesOtherAnswers(t *testing.T) {
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("metadata", cel.DynType), cel.Variable("proxy", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	failed := func(m string) any { return map[string]any{"error": map[string]any{"reason": "MCP", "message": m}} }
	p := find(t, render(t), "AgentgatewayPolicy", "ambit-mcp-unknown-names")
	for i, c := range get(t, p, "spec", "traffic", "transformation", "conditional").([]any) {
		body := get(t, c, "policy", "response", "body").(string)
		ast, iss := env.Parse(body)
		if iss.Err() != nil {
			t.Fatal(iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range []struct {
			name    string
			proxy   any
			rewrite bool
		}{
			{"served, or answered by a rule of the chart", nil, false},
			{"served, with a proxy context", map[string]any{}, false},
			{"the server answered an HTTP error", failed("mcp: upstream error: 500 Internal Server Error"), false},
			{"the guard refused", failed("mcp: mcpGuardrails rejected: tool now on time changed since it was approved; an admin must approve it again"), false},
			{"the server is away", failed("mcp: failed to send message: http upstream error: connection refused"), false},
			{"the name does not resolve", failed("mcp: failed to send message: invalid request: unknown service nosuchserver"), true},
		} {
			v, _, err := prg.Eval(map[string]any{"metadata": map[string]any{"ambit_unknown_id": int64(4)}, "proxy": x.proxy})
			if err != nil {
				t.Errorf("entry %d, %s: %v", i, x.name, err)
			} else if (v != types.NullValue) != x.rewrite {
				t.Errorf("entry %d, %s: %v, rewritten should be %v", i, x.name, v, x.rewrite)
			}
		}
	}
}
