package identity

import (
	"encoding/json"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
)

// A rollback to 0.8.x applies its ambit-mcp-public HTTPRoute while the 0.9.0 policy ambit-public-routes is still present,
// so the policy admits the 0.8.x remove list as well as the 4-header list this chart writes; a list without X-Ambit-User
// is still refused.
func TestChartPublicRoutePolicyAdmitsThePreviousReleaseRemoveList(t *testing.T) {
	docs := render(t, "--set", "frontDoor.enabled=true", "--set", "frontDoor.host=mcp-public.example.com",
		"--set", "frontDoor.tls.certificateSecret=tls", "--set", "evidence.enabled=true",
		"--set", "limits.enabled=true", "--set", "protection.enabled=true")
	policy := find(t, docs, "ValidatingAdmissionPolicy", "ambit-public-routes")
	route := find(t, docs, "HTTPRoute", "ambit-mcp-public")

	env, err := cel.NewEnv(ext.Strings(), cel.Variable("object", cel.DynType), cel.Variable("variables", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	eval := func(expr string, in map[string]any) bool {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("compile: %v\n%s", iss.Err(), expr)
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		v, _, err := prg.Eval(in)
		if err != nil {
			t.Fatalf("eval: %v\n%s", err, expr)
		}
		b, ok := v.Value().(bool)
		if !ok {
			t.Fatalf("result %v is not a bool", v.Value())
		}
		return b
	}

	vars := get(t, policy, "spec", "variables").([]any)
	onPublicExpr := get(t, vars[0], "expression").(string)
	validations := get(t, policy, "spec", "validations").([]any)
	validationExpr := get(t, validations[0], "expression").(string)

	check := func(name string, remove []any, want bool) {
		t.Helper()
		b, err := json.Marshal(route)
		if err != nil {
			t.Fatal(err)
		}
		var r map[string]any
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		rule := get(t, r, "spec", "rules").([]any)[0].(map[string]any)
		filter := rule["filters"].([]any)[0].(map[string]any)
		filter["requestHeaderModifier"].(map[string]any)["remove"] = remove
		in := map[string]any{"object": r, "variables": map[string]any{"onPublic": eval(onPublicExpr, map[string]any{"object": r})}}
		if got := eval(validationExpr, in); got != want {
			t.Errorf("%s: admitted %v, want %v", name, got, want)
		}
	}
	check("the 4-header list (with X-Ambit-Person)", []any{"X-Ambit-User", "X-Ambit-Person", "x-api-key", "authorization"}, true)
	check("the 0.8.x list (the public route in 0.9.0)", []any{"X-Ambit-User", "x-api-key", "authorization"}, true)
	check("a list without X-Ambit-User", []any{"X-Ambit-Person", "x-api-key", "authorization"}, false)
}
