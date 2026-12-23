package controller

import (
	"reflect"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/cel"
	celtypes "github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// expressions are the matchExpressions of a compiled object, wherever they are.
func expressions(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if k == "matchExpressions" {
				if list, ok := child.([]any); ok {
					for _, e := range list {
						if s, ok := e.(string); ok {
							out = append(out, s)
						}
					}
					continue
				}
			}
			out = append(out, expressions(child)...)
		}
	case []any:
		for _, child := range x {
			out = append(out, expressions(child)...)
		}
	}
	return out
}

func allows(t *testing.T, expr, email string, groups []string, server, tool string) bool {
	t.Helper()
	m := cel.MapType(cel.StringType, cel.DynType)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("jwt", m), cel.Variable("apiKey", m), cel.Variable("request", m), cel.Variable("mcp", m))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("%s: %v", expr, iss.Err())
	}
	prog, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	list := []any{}
	for _, g := range groups {
		list = append(list, g)
	}
	v, _, err := prog.Eval(map[string]any{
		"jwt":     map[string]any{},
		"apiKey":  map[string]any{"keyId": "k", "until": "2027-01-01T00:00:00Z", "email": email, "groups": list},
		"request": map[string]any{"startTime": celtypes.Timestamp{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, "headers": map[string]any{}},
		"mcp":     map[string]any{"tool": map[string]any{"target": server, "name": tool}},
	})
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	return v.Value() == true
}

// What the person page lists is what the compiled gateway policy allows, for people whom rules name by address, by group,
// by neither, and for the rule for everyone.
func TestPersonAccessIsWhatTheGatewayPolicyAllows(t *testing.T) {
	om := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "ns"} }
	model := func(name string) v1.Model {
		return v1.Model{ObjectMeta: om(name), Spec: v1.ModelSpec{Provider: "OpenAI", Model: name}}
	}
	server := func(name, url, conn string) v1.Server {
		return v1.Server{ObjectMeta: om(name), Spec: v1.ServerSpec{URL: url, Connection: conn}}
	}
	rule := func(name string, spec v1.AccessRuleSpec) v1.AccessRule {
		return v1.AccessRule{ObjectMeta: om(name), Spec: spec}
	}
	models := []v1.Model{model("gemma"), model("nemotron"), model("secretive"), model("unused")}
	routers := []string{"auto"}
	servers := []v1.Server{server("crm", "https://crm.example/mcp", ""), server("wiki", "https://wiki.example/mcp", ""),
		// Refused: the app is bound to another address, so nobody reaches it, whatever a rule says.
		server("moved", "https://elsewhere.example/mcp", "jira")}
	conns := []v1.Connection{{ObjectMeta: om("jira"), Spec: v1.ConnectionSpec{ServerURL: "https://jira.example/mcp"}}}
	rules := []v1.AccessRule{
		rule("all", v1.AccessRuleSpec{AllSignedIn: true, Models: []string{"gemma"}}),
		rule("eng", v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"nemotron", "auto"},
			Servers: []v1.ServerAccess{{Name: "crm", Tools: []string{"get"}}, {Name: "moved"}}}),
		rule("ops", v1.AccessRuleSpec{Groups: []string{"ops", "eng"}, Servers: []v1.ServerAccess{{Name: "crm"}}}),
		rule("bo", v1.AccessRuleSpec{Users: []string{"bo@x.com"}, Models: []string{"secretive"},
			Servers: []v1.ServerAccess{{Name: "wiki", Tools: []string{"search"}}, {Name: "gone"}}}),
	}
	res := Compile(models, keptFor(servers, conns), rules, RouteRef{Name: "llm"}, routers...)
	var mcpExpr string
	modelExpr := map[string]string{}
	for _, o := range res.Objects {
		es := expressions(o.Object)
		switch {
		case o.GetKind() == "AgentgatewayPolicy" && o.GetName() == MCPBackendName+"-access":
			mcpExpr = es[0]
		case o.GetKind() == "AgentgatewayModel" && len(es) == 1:
			modelExpr[o.GetName()] = es[0]
		}
	}
	if mcpExpr == "" || len(modelExpr) != len(models) {
		t.Fatalf("expressions not found: mcp %q, models %v", mcpExpr, modelExpr)
	}
	modelExpr["auto"] = CEL(res.Access["auto"]) // a router's policy is compiled from the same entry (routers.go)
	for _, p := range []struct {
		email  string
		groups []string
	}{{"ann@x.com", []string{"eng"}}, {"bo@x.com", nil}, {"cy@x.com", []string{"ops"}}, {"nobody@x.com", nil}} {
		got := PersonAccessOf(models, routers, servers, conns, rules, p.email, p.groups)
		for name, expr := range modelExpr {
			if want := allows(t, expr, p.email, p.groups, "", ""); (len(got.Models[name]) > 0) != want {
				t.Errorf("%s, model %s: page %v, gateway %v", p.email, name, got.Models[name], want)
			}
		}
		for _, s := range []string{"crm", "wiki", "moved", "gone"} {
			for _, tool := range []string{"get", "search", "delete"} {
				want := allows(t, mcpExpr, p.email, p.groups, s, tool)
				listed := len(got.Servers[s].All) > 0 || len(got.Servers[s].Tools[tool]) > 0
				if listed != want {
					t.Errorf("%s, %s/%s: page %v, gateway %v", p.email, s, tool, got.Servers[s], want)
				}
			}
		}
	}
	// Each entry names the rule and how it lets the person in.
	ann := PersonAccessOf(models, routers, servers, conns, rules, "ann@x.com", []string{"eng"})
	if want := []PersonGrant{{Rule: "eng", Via: "group", Group: "eng"}}; !reflect.DeepEqual(ann.Models["nemotron"], want) {
		t.Errorf("nemotron: %+v", ann.Models["nemotron"])
	}
	if want := []PersonGrant{{Rule: "all", Via: "everyone"}}; !reflect.DeepEqual(ann.Models["gemma"], want) {
		t.Errorf("gemma: %+v", ann.Models["gemma"])
	}
	if want := []PersonGrant{{Rule: "ops", Via: "group", Group: "eng"}}; !reflect.DeepEqual(ann.Servers["crm"].All, want) {
		t.Errorf("crm, all tools: %+v", ann.Servers["crm"].All)
	}
	if want := []PersonGrant{{Rule: "eng", Via: "group", Group: "eng"}}; !reflect.DeepEqual(ann.Servers["crm"].Tools["get"], want) {
		t.Errorf("crm get: %+v", ann.Servers["crm"].Tools["get"])
	}
	bo := PersonAccessOf(models, routers, servers, conns, rules, "bo@x.com", nil)
	if want := []PersonGrant{{Rule: "bo", Via: "address"}}; !reflect.DeepEqual(bo.Models["secretive"], want) {
		t.Errorf("secretive: %+v", bo.Models["secretive"])
	}
	for name, got := range map[string]PersonAccess{"ann": ann, "bo": bo} {
		for _, server := range []string{"moved", "gone"} { // refused, and not there
			if _, ok := got.Servers[server]; ok {
				t.Errorf("%s: %s is listed: %+v", name, server, got.Servers[server])
			}
		}
	}
}

func keptFor(servers []v1.Server, conns []v1.Connection) []v1.Server {
	kept, _ := BindServers(servers, conns)
	return kept
}
