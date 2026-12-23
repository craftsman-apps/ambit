package controller

import (
	"reflect"
	"slices"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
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
// by neither, and for the rule for everyone; also where the reconciler takes something away before or after it compiles.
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
	models := []v1.Model{model("gemma"), model("nemotron"), model("secretive"), model("unused"),
		// No price, and group ops has a dollar budget: refused to its members.
		{ObjectMeta: om("unpriced"), Spec: v1.ModelSpec{Provider: "OpenAI", Model: "no-such-model"}}}
	router := func(name, def string, targets ...string) v1.ModelRouter {
		r := v1.ModelRouter{ObjectMeta: om(name), Spec: v1.ModelRouterSpec{Default: def, Classifier: v1.RouterClassifier{Type: "Rules"}}}
		for _, m := range targets {
			r.Spec.Routes = append(r.Spec.Routes, v1.RouterRoute{Model: m, Keywords: []string{"x"}})
		}
		return r
	}
	routers := []v1.ModelRouter{router("auto", "nemotron"), router("locked", "secretive", "unused"), router("partly", "secretive", "nemotron")}
	// Each of these has a route to a model that eng may use, and the gateway does not take it: the classifier type is None, a
	// category route has no classifier, ambit-router is not installed, or the router is not served at all.
	ignored, noClassifier, notInstalled, notServed := router("ignored", "secretive", "nemotron"), router("no-classifier", "secretive"),
		router("not-installed", "secretive"), router("not-served", "no-such-model", "nemotron")
	ignored.Spec.Classifier.Type = ""
	category := v1.RouterRoute{Model: "nemotron", Category: "code"}
	noClassifier.Spec.Routes = []v1.RouterRoute{category}
	notInstalled.Spec.Routes, notInstalled.Spec.Classifier = []v1.RouterRoute{category}, v1.RouterClassifier{Type: "LLM",
		Categories: []v1.RouterCategory{{Name: "code", Description: "programs"}}}
	routers = append(routers, ignored, noClassifier, notInstalled, notServed)
	servers := []v1.Server{server("crm", "https://crm.example/mcp", ""), server("wiki", "https://wiki.example/mcp", ""),
		// Refused: the app is bound to another address, so nobody reaches it, whatever a rule says.
		server("moved", "https://elsewhere.example/mcp", "jira"),
		// Refused: a value from a Secret of Ambit's own. It has answered before, so nothing else keeps it out.
		{ObjectMeta: om("thief"), Spec: v1.ServerSpec{Image: "x", Env: []v1.ServerEnv{{Name: "K", SecretKeyRef: &v1.SecretKeyRef{Name: "ambit-own", Key: "k"}}}},
			Status: v1.ServerStatus{Conditions: []metav1.Condition{{Type: "Serving", Status: metav1.ConditionTrue}}}},
		// Refused: on the front door without the acknowledgment.
		{ObjectMeta: om("front"), Spec: v1.ServerSpec{URL: "https://front.example/mcp", FrontDoor: &v1.ServerFrontDoor{Enabled: true}}},
		// An image server that has never answered is no target of the gateway yet; one that has is.
		{ObjectMeta: om("booting"), Spec: v1.ServerSpec{Image: "x"}},
		{ObjectMeta: om("serving"), Spec: v1.ServerSpec{Image: "x"}, Status: v1.ServerStatus{Conditions: []metav1.Condition{{Type: "Serving", Status: metav1.ConditionTrue}}}}}
	conns := []v1.Connection{{ObjectMeta: om("jira"), Spec: v1.ConnectionSpec{ServerURL: "https://jira.example/mcp"}}}
	rules := []v1.AccessRule{
		rule("all", v1.AccessRuleSpec{AllSignedIn: true, Models: []string{"gemma"}}),
		rule("eng", v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"nemotron", "auto", "locked", "partly", "ignored", "no-classifier", "not-installed", "not-served"},
			Servers: []v1.ServerAccess{{Name: "crm", Tools: []string{"get"}}, {Name: "moved"}, {Name: "thief"}, {Name: "front"}, {Name: "booting"}, {Name: "serving"}}}),
		// Argument limits that are enforced: the grant of that tool says so, the other one does not.
		rule("args", v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{
			{Name: "crm", Tools: []string{"delete"}, Arguments: []v1.ArgumentRule{{Name: "id", OneOf: []string{"1"}}}}, {Name: "crm", Tools: []string{"search"}}}}),
		// The controller dropped the limited grant: protection is off.
		{ObjectMeta: om("limited"), Spec: v1.AccessRuleSpec{Groups: []string{"ops"}, Models: []string{"unpriced"},
			Servers: []v1.ServerAccess{{Name: "wiki", Tools: []string{"delete"}, Arguments: []v1.ArgumentRule{{Name: "id", OneOf: []string{"1"}}}}}},
			Status: v1.AccessRuleStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "ArgumentLimitsNeedProtection"}}}},
		rule("ops", v1.AccessRuleSpec{Groups: []string{"ops", "eng"}, Servers: []v1.ServerAccess{{Name: "crm"}}}),
		rule("bo", v1.AccessRuleSpec{Users: []string{"bo@x.com"}, Models: []string{"secretive"},
			Servers: []v1.ServerAccess{{Name: "wiki", Tools: []string{"search"}}, {Name: "gone"}}}),
	}
	own, dollar := []string{"ambit-own"}, []string{"ops"}
	kept, _ := BindServers(servers, conns)
	kept, _ = RefuseOwnSecrets(kept, own)
	kept, _ = GateFrontDoor(kept)
	compiled, dropped := slices.Clone(rules), map[string][]string{}
	for i, r := range compiled {
		if r.Name == "limited" {
			without, d := WithoutArgumentLimits(compiled[i : i+1])
			compiled[i], dropped = without[0], d
		}
	}
	var routerNames []string
	for _, r := range routers {
		routerNames = append(routerNames, r.Name)
	}
	res := Compile(models, kept, compiled, RouteRef{Name: "llm"}, routerNames...)
	ApplyDropped(&res, dropped)
	refused := RefuseUnpriced(&res, models, pricing.ByModel(models), dollar)
	conds, _ := CompileRouters(routers, models, &res, RouteRef{Name: "llm"}, refused, ClassifierInput{})
	for i := range routers {
		routers[i].Status.Conditions = []metav1.Condition{conds[routers[i].Name]}
	}
	lines := map[string][]string{} // the targets of each router that the gateway has
	for _, o := range res.Objects {
		if name := o.GetLabels()[RouterLabel]; name != "" {
			for _, l := range targets(t, o) {
				lines[name] = append(lines[name], l[1])
			}
		}
	}
	access := func(email string, groups ...string) PersonAccess {
		return PersonAccessOf(PersonAccessInput{Models: models, Routers: routers, Servers: servers, Conns: conns, Rules: rules,
			OwnSecrets: own, DollarGroups: dollar, Email: email, Groups: groups})
	}
	var mcpExpr string
	modelExpr := map[string]string{}
	for _, o := range res.Objects {
		es := expressions(o.Object)
		switch {
		case o.GetKind() == "AgentgatewayPolicy" && o.GetName() == MCPBackendName+"-access":
			mcpExpr = es[0]
		case o.GetKind() == "AgentgatewayModel" && o.GetLabels()[RouterLabel] == "" && len(es) == 1:
			modelExpr[o.GetName()] = es[0]
		}
	}
	if mcpExpr == "" || len(modelExpr) != len(models) {
		t.Fatalf("expressions not found: mcp %q, models %v", mcpExpr, modelExpr)
	}
	for _, name := range routerNames { // a router's policy is compiled from the same entry (routers.go)
		modelExpr[name] = CEL(res.Access[name])
	}
	for _, p := range []struct {
		email  string
		groups []string
	}{{"ann@x.com", []string{"eng"}}, {"bo@x.com", nil}, {"cy@x.com", []string{"ops"}}, {"nobody@x.com", nil}} {
		got := access(p.email, p.groups...)
		may := func(name string) bool { return allows(t, modelExpr[name], p.email, p.groups, "", "") }
		for name := range modelExpr {
			want := may(name)
			// A router answers only through a model: with none that the person may use, every request is refused.
			if slices.Contains(routerNames, name) {
				want = want && slices.ContainsFunc(lines[name], may)
			}
			if (len(got.Models[name]) > 0) != want {
				t.Errorf("%s, model %s: page %v, gateway %v", p.email, name, got.Models[name], want)
			}
		}
		for _, s := range []string{"crm", "wiki", "moved", "gone", "thief", "front", "serving"} {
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
	ann := access("ann@x.com", "eng")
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
	if want := []PersonGrant{{Rule: "args", Via: "group", Group: "eng", Limited: true}}; !reflect.DeepEqual(ann.Servers["crm"].Tools["delete"], want) {
		t.Errorf("crm delete: %+v", ann.Servers["crm"].Tools["delete"])
	}
	if want := []PersonGrant{{Rule: "args", Via: "group", Group: "eng"}}; !reflect.DeepEqual(ann.Servers["crm"].Tools["search"], want) {
		t.Errorf("crm search: %+v", ann.Servers["crm"].Tools["search"])
	}
	bo := access("bo@x.com")
	if want := []PersonGrant{{Rule: "bo", Via: "address"}}; !reflect.DeepEqual(bo.Models["secretive"], want) {
		t.Errorf("secretive: %+v", bo.Models["secretive"])
	}
	for name, got := range map[string]PersonAccess{"ann": ann, "bo": bo} {
		for _, server := range []string{"moved", "gone", "thief", "front", "booting"} { // refused, not there or not yet a target
			if _, ok := got.Servers[server]; ok {
				t.Errorf("%s: %s is listed: %+v", name, server, got.Servers[server])
			}
		}
	}
}

// PersonAccessOf reads rules field by field. A new field must be read there too, or be listed here as one that lets nobody in.
func TestPersonAccessKnowsEveryAccessField(t *testing.T) {
	for typ, known := range map[reflect.Type][]string{
		reflect.TypeFor[Access]():            {"AllSignedIn", "Groups", "Users"},
		reflect.TypeFor[v1.AccessRuleSpec](): {"DisplayName", "Groups", "Users", "AllSignedIn", "Models", "Servers"},
		reflect.TypeFor[v1.ServerAccess]():   {"Name", "Tools", "Arguments"},
	} {
		for i := range typ.NumField() {
			if f := typ.Field(i).Name; !slices.Contains(known, f) {
				t.Errorf("%s.%s: does PersonAccessOf have to read it?", typ.Name(), f)
			}
		}
	}
}
