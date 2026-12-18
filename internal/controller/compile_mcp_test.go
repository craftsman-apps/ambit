package controller

import (
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/google/cel-go/cel"
	celtypes "github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const timeImage = "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:0000000000000000000000000000000000000000000000000000000000000001"

func server(name, transport string) v1.Server {
	return v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ambit-system", UID: types.UID("uid-" + name),
		Annotations: map[string]string{"argocd.argoproj.io/tracking-id": "ambit-config:ambitproject.dev/Server:ambit-system/" + name}},
		Spec: v1.ServerSpec{Image: timeImage, Transport: transport},
		// Running in ToolHive: only running image servers are targets of the shared backend.
		Status: v1.ServerStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Running"},
			{Type: "Serving", Status: metav1.ConditionTrue, Reason: "Answered"}}}}
}

func toolRule(name string, groups []string, all bool, servers ...v1.ServerAccess) v1.AccessRule {
	return v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ambit-system"},
		Spec: v1.AccessRuleSpec{Groups: groups, AllSignedIn: all, Servers: servers}}
}

func find(t *testing.T, objs []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	t.Helper()
	for _, o := range objs {
		if o.GetKind() == kind && o.GetName() == name {
			return o
		}
	}
	t.Fatalf("no %s %s in output", kind, name)
	return nil
}

func mcpExpr(t *testing.T, r Result) string {
	t.Helper()
	p := find(t, r.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if len(e) != 1 {
		t.Fatalf("want exactly one match expression, got %v", e)
	}
	return e[0]
}

func TestNoServersGeneratesNoMCPObjects(t *testing.T) {
	r := Compile([]v1.Model{model("gemma", "google/gemma:free")}, nil, nil, route)
	for _, o := range r.Objects {
		if o.GetKind() != "AgentgatewayModel" {
			t.Fatalf("unexpected %s %s", o.GetKind(), o.GetName())
		}
	}
}

func TestServerWithoutRulesIsDeniedToEveryone(t *testing.T) {
	r := Compile(nil, []v1.Server{server("time", "stdio")}, nil, route)
	if got := mcpExpr(t, r); got != "false" {
		t.Fatalf("got %q, want deny-all", got)
	}
}

func TestToolRulesCompileToOneExpression(t *testing.T) {
	r := Compile(nil, []v1.Server{server("time", "stdio"), server("everything", "stdio")}, []v1.AccessRule{
		toolRule("eng-time", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"get_current_time"}}),
		toolRule("ml-time", []string{"ml-research"}, false, v1.ServerAccess{Name: "time", Tools: []string{"get_current_time", "convert_time"}}),
		toolRule("ml-all", []string{"ml-research"}, false, v1.ServerAccess{Name: "everything"}),
	}, route)
	want := `mcp.tool.target == "everything" && ` + identity.PrincipalGroups + `.exists(g, g in ["ml-research"])` +
		` || mcp.tool.target == "time" && mcp.tool.name == "convert_time" && ` + identity.PrincipalGroups + `.exists(g, g in ["ml-research"])` +
		` || mcp.tool.target == "time" && mcp.tool.name == "get_current_time" && ` + identity.PrincipalGroups + `.exists(g, g in ["eng", "ml-research"])`
	if got := mcpExpr(t, r); got != "("+want+") && ("+identity.AgentScope("")+")" {
		t.Fatalf("got\n%s\nwant\n(%s) && (%s)", got, want, identity.AgentScope(""))
	}
}

// The agent-scope clause is one constant text: the expression is as long with 2,000 agents as with none, because
// an agent's scope travels in its credential, not in the policy (docs/agents.md, "Size").
func TestAgentScopeClauseIsConstant(t *testing.T) {
	rules := []v1.AccessRule{toolRule("eng-time", []string{"eng"}, false, v1.ServerAccess{Name: "time"})}
	servers := []v1.Server{server("time", "stdio")}
	plain := mcpExpr(t, Compile(nil, servers, rules, route))
	AgentTokenIssuer = "https://auth.example.com"
	defer func() { AgentTokenIssuer = "" }()
	withToken := mcpExpr(t, Compile(nil, servers, rules, route))
	if !strings.Contains(plain, identity.AgentScope("")) || !strings.Contains(withToken, identity.AgentScope("https://auth.example.com")) {
		t.Fatalf("the agent-scope clause is missing:\n%s\n%s", plain, withToken)
	}
	if strings.Contains(plain, "ambit_scope") || !strings.Contains(withToken, "ambit_scope") {
		t.Errorf("the token form must appear only with an issuer:\n%s\n%s", plain, withToken)
	}
	if len(plain) > 2000 { // the CRD's limit is 16,384 characters (compile_mcp.go)
		t.Errorf("one server and one rule give %d characters", len(plain))
	}
}

func TestAllSignedInOnAllToolsIsEveryPerson(t *testing.T) {
	r := Compile(nil, []v1.Server{server("time", "stdio")},
		[]v1.AccessRule{toolRule("everyone", nil, true, v1.ServerAccess{Name: "time"})}, route)
	if got := mcpExpr(t, r); got != `(mcp.tool.target == "time" && `+identity.Person+`) && (`+identity.AgentScope("")+`)` {
		t.Fatalf("got %s", got)
	}
}

func TestUnknownServerMakesRuleDegraded(t *testing.T) {
	r := Compile([]v1.Model{model("gemma", "google/gemma:free")}, []v1.Server{server("time", "stdio")},
		[]v1.AccessRule{{ObjectMeta: metav1.ObjectMeta{Name: "typo"}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"},
			Models: []string{"gemmaa"}, Servers: []v1.ServerAccess{{Name: "time"}, {Name: "tiem"}}}}}, route)
	c := r.RuleConditions["typo"]
	if c.Status != metav1.ConditionFalse || !strings.Contains(c.Message, "gemmaa") || !strings.Contains(c.Message, "tiem") {
		t.Fatalf("condition: %+v", c)
	}
	if got := mcpExpr(t, r); !strings.Contains(got, `"time"`) || strings.Contains(got, "tiem") {
		t.Fatalf("valid part should still apply: %s", got)
	}
}

func TestGeneratedMCPObjects(t *testing.T) {
	r := Compile(nil, []v1.Server{server("time", "stdio"), server("legacy", "sse")}, nil, route)
	ms := find(t, r.Objects, "MCPServer", "time")
	if ms.GetAPIVersion() != "toolhive.stacklok.dev/v1beta1" {
		t.Fatalf("apiVersion %s", ms.GetAPIVersion())
	}
	if img, _, _ := unstructured.NestedString(ms.Object, "spec", "image"); img != timeImage {
		t.Fatalf("image %s", img)
	}
	if refs := ms.GetOwnerReferences(); len(refs) != 1 || refs[0].Kind != "Server" || refs[0].UID != "uid-time" || !*refs[0].Controller {
		t.Fatalf("ownerReferences %+v", refs)
	}
	for _, o := range r.Objects {
		for k := range o.GetAnnotations() {
			if strings.HasPrefix(k, "argocd.argoproj.io/") {
				t.Fatalf("%s %s copied %s", o.GetKind(), o.GetName(), k)
			}
		}
	}

	b := find(t, r.Objects, "AgentgatewayBackend", MCPBackendName)
	if fm, _, _ := unstructured.NestedString(b.Object, "spec", "mcp", "failureMode"); fm != "FailOpen" {
		t.Fatalf("failureMode %s", fm)
	}
	targets, _, _ := unstructured.NestedSlice(b.Object, "spec", "mcp", "targets")
	if len(targets) != 2 {
		t.Fatalf("targets %v", targets)
	}
	legacy, timeT := targets[0].(map[string]any), targets[1].(map[string]any) // sorted by name
	if legacy["name"] != "legacy" || legacy["static"].(map[string]any)["protocol"] != "SSE" || legacy["static"].(map[string]any)["path"] != "/sse" {
		t.Fatalf("sse target %v", legacy)
	}
	st := timeT["static"].(map[string]any)
	// A DNS host, not a Service backendRef: agentgateway rejects the whole shared backend while any referenced
	// Service is missing, which ToolHive's proxy Service is around every create and delete (risk 16).
	if st["protocol"] != "StreamableHTTP" || st["path"] != "/mcp" || st["port"] != int64(8080) ||
		st["host"] != "mcp-time-proxy.ambit-system.svc" || st["backendRef"] != nil {
		t.Fatalf("stdio target %v", timeT)
	}
	// Shared objects belong to every Server, so they are removed with the last one and never before.
	for _, o := range []*unstructured.Unstructured{b, find(t, r.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")} {
		refs := o.GetOwnerReferences()
		if len(refs) != 2 || refs[0].Name != "legacy" || refs[1].Name != "time" || (refs[0].Controller != nil && *refs[0].Controller) {
			t.Fatalf("%s ownerReferences %+v", o.GetKind(), refs)
		}
	}
}

func TestServerCELIsThePartForOneServer(t *testing.T) {
	servers := []v1.Server{server("time", "stdio"), server("everything", "stdio")}
	rules := []v1.AccessRule{
		toolRule("eng-time", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"get_current_time"}}),
		toolRule("ml-all", []string{"ml-research"}, false, v1.ServerAccess{Name: "everything"}),
	}
	if got := ServerCEL(servers, rules, "time"); got != `mcp.tool.target == "time" && mcp.tool.name == "get_current_time" && `+identity.PrincipalGroups+`.exists(g, g in ["eng"])` {
		t.Fatalf("time: %s", got)
	}
	if got := ServerCEL(servers, nil, "time"); got != "false" {
		t.Fatalf("no rules: %s", got)
	}
	if got := ServerCEL(servers, rules, "missing"); got != "false" {
		t.Fatalf("unknown server: %s", got)
	}
}

func TestRemoteServersAndPerUserTokens(t *testing.T) {
	gh := v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "github", Namespace: "ambit-system", UID: "uid-github"},
		Spec: v1.ServerSpec{URL: "https://api.githubcopilot.com/mcp/", Connection: "github"}}
	who := v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "whoami", Namespace: "ambit-system", UID: "uid-whoami"},
		Spec: v1.ServerSpec{URL: "http://whoami.ambit-test.svc:8080/mcp"}}
	r := Compile(nil, []v1.Server{gh, who}, nil, route)
	for _, o := range r.Objects {
		if o.GetKind() == "MCPServer" {
			t.Fatalf("remote servers need no ToolHive MCPServer, got %s", o.GetName())
		}
	}
	targets, _, _ := unstructured.NestedSlice(find(t, r.Objects, "AgentgatewayBackend", MCPBackendName).Object, "spec", "mcp", "targets")
	ghT, whoT := targets[0].(map[string]any)["static"].(map[string]any), targets[1].(map[string]any)["static"].(map[string]any)
	if ghT["host"] != "api.githubcopilot.com" || ghT["port"] != int64(443) || ghT["path"] != "/mcp/" || ghT["policies"] == nil {
		t.Fatalf("https target %v", ghT)
	}
	if whoT["host"] != "whoami.ambit-test.svc" || whoT["port"] != int64(8080) || whoT["path"] != "/mcp" || whoT["policies"] != nil {
		t.Fatalf("http target %v", whoT)
	}
	p := find(t, r.Objects, "AgentgatewayPolicy", "ambit-conn-github")
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	if refs[0].(map[string]any)["sectionName"] != "github" {
		t.Fatalf("policy must target only the github server: %v", refs)
	}
	ea, _, _ := unstructured.NestedMap(p.Object, "spec", "backend", "extAuth")
	h := ea["http"].(map[string]any)
	if h["path"] != `"/v1/connection/github"` || h["addRequestHeaders"].(map[string]any)["x-ambit-user"] != identity.Principal(true) ||
		ea["failureMode"] != "FailOpen" || ea["backendRef"].(map[string]any)["port"] != int64(BrokerPort) {
		t.Fatalf("extAuth %v", ea)
	}
	for _, o := range r.Objects {
		if o.GetName() == "ambit-conn-whoami" {
			t.Fatal("a server without a connection gets no token policy")
		}
	}
}

// Review finding (Codex): a URL that passes the CRD pattern but does not parse ("host:bad") must not
// crash the controller; the server is left out of the gateway's targets.
func TestMalformedRemoteURLIsSkipped(t *testing.T) {
	bad := server("bad", "streamable-http")
	bad.Spec.Image, bad.Spec.URL = "", "https://example.com:bad/mcp"
	good := server("time", "stdio")
	r := Compile(nil, []v1.Server{bad, good}, nil, route)
	b := find(t, r.Objects, "AgentgatewayBackend", MCPBackendName)
	targets, _, _ := unstructured.NestedSlice(b.Object, "spec", "mcp", "targets")
	if len(targets) != 1 || targets[0].(map[string]any)["name"] != "time" {
		t.Fatalf("targets %v", targets)
	}
}

// Argument limits are enforced by ambit-guard. Without it (protection off), a grant with limits must not
// become an unlimited grant: it grants nothing, and the rule says why.
func TestArgumentLimitsWithoutTheGuardGrantNothing(t *testing.T) {
	limited := toolRule("eng-limited", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"convert_time"},
		Arguments: []v1.ArgumentRule{{Name: "time", OneOf: []string{"12:00"}}}})
	plain := toolRule("eng-plain", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"get_current_time"}})
	servers := []v1.Server{server("time", "stdio")}
	rules, dropped := WithoutArgumentLimits([]v1.AccessRule{limited, plain})
	r := Compile(nil, servers, rules, route)
	ApplyDropped(&r, dropped)
	e := mcpExpr(t, r)
	if strings.Contains(e, "convert_time") || !strings.Contains(e, "get_current_time") {
		t.Fatalf("limited grant leaked or plain grant lost: %s", e)
	}
	c := r.RuleConditions["eng-limited"]
	if c.Status != "False" || c.Reason != "ArgumentLimitsNeedProtection" || !strings.Contains(c.Message, "time") {
		t.Fatalf("condition %+v", c)
	}
	if r.RuleConditions["eng-plain"].Status != "True" {
		t.Fatalf("plain rule %+v", r.RuleConditions["eng-plain"])
	}
	// With the guard, the limited grant compiles like any grant (the guard checks the arguments).
	r = Compile(nil, servers, []v1.AccessRule{limited, plain}, route)
	if e := mcpExpr(t, r); !strings.Contains(e, "convert_time") {
		t.Fatalf("with the guard: %s", e)
	}
}

func TestBoundConnectionGetsDestinationPath(t *testing.T) {
	servers := []v1.Server{perUser("github", "https://api.githubcopilot.com/mcp/", "gh"), perUser("legacy", "https://x.test/mcp", "old")}
	conns := []v1.Connection{
		{ObjectMeta: metav1.ObjectMeta{Name: "gh"}, Spec: v1.ConnectionSpec{ServerURL: "https://api.githubcopilot.com/mcp/"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "old"}},
	}
	res := Compile(nil, servers, nil, RouteRef{Name: "ambit-llm"})
	SetBrokerPaths(res.Objects, servers, conns)
	paths := map[string]string{}
	for _, o := range res.Objects {
		if p, ok, _ := unstructured.NestedString(o.Object, "spec", "backend", "extAuth", "http", "path"); ok {
			paths[o.GetName()] = p
		}
	}
	want := strconv.Quote("/v1/connection/gh/server/github/" + DestinationHash("https://api.githubcopilot.com/mcp/"))
	if paths["ambit-conn-github"] != want || paths["ambit-conn-legacy"] != `"/v1/connection/old"` {
		t.Fatalf("paths %v", paths)
	}
}

func TestServerAccessSummary(t *testing.T) {
	servers := []v1.Server{perUser("crm", "https://mcp.crm.test/mcp", "crm")}
	rules := []v1.AccessRule{
		{Spec: v1.AccessRuleSpec{AllSignedIn: true, Servers: []v1.ServerAccess{{Name: "crm", Tools: []string{"get_record"}}}}},
		{Spec: v1.AccessRuleSpec{Groups: []string{"sales"}, Servers: []v1.ServerAccess{{Name: "crm"}}}},
	}
	a := ServerAccess(servers, nil, rules, "crm")
	if !a.AllTools || !a.AllSignedIn || len(a.Groups) != 1 || a.Groups[0] != "sales" || len(a.Tools["get_record"]) != 0 {
		t.Fatalf("%+v", a)
	}
	if _, ok := a.Tools["get_record"]; !ok {
		t.Fatalf("tool missing: %+v", a)
	}
	if b := ServerAccess(servers, nil, rules, "nope"); b.AllTools || b.AllSignedIn || len(b.Tools) != 0 {
		t.Fatalf("unknown server: %+v", b)
	}
}

func TestServerAccessEmptyWhenReconcilerLeavesServerOut(t *testing.T) {
	rules := []v1.AccessRule{{Spec: v1.AccessRuleSpec{AllSignedIn: true, Servers: []v1.ServerAccess{{Name: "crm"}}}}}
	conns := []v1.Connection{{ObjectMeta: metav1.ObjectMeta{Name: "crm"}, Spec: v1.ConnectionSpec{ServerURL: "https://other.test/mcp"}}}
	refused := []v1.Server{perUser("crm", "https://mcp.crm.test/mcp", "crm")}
	if a := ServerAccess(refused, conns, rules, "crm"); a.AllTools || a.AllSignedIn {
		t.Fatalf("bound elsewhere: %+v", a)
	}
	bad := []v1.Server{perUser("crm", "https://mcp.crm.test:bad/mcp", "crm")}
	if a := ServerAccess(bad, nil, rules, "crm"); a.AllTools || a.AllSignedIn {
		t.Fatalf("bad url: %+v", a)
	}
}

func backendTargets(t *testing.T, objs []*unstructured.Unstructured) []string {
	t.Helper()
	targets, _, _ := unstructured.NestedSlice(find(t, objs, "AgentgatewayBackend", MCPBackendName).Object, "spec", "mcp", "targets")
	var names []string
	for _, x := range targets {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

// Only running image servers are targets: agentgateway opens each session by contacting every target, so a
// server that is still starting (or still stopping, when recreated at once) slowed every user's new session
// for 1-5 s (risk 16, measured on kind). Its MCPServer is still generated, so ToolHive starts it.
func TestOnlyRunningImageServersAreTargets(t *testing.T) {
	starting := server("everything", "stdio")
	starting.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionUnknown, Reason: "Pending"}}
	remote := server("remote", "stdio")
	remote.Spec.Image, remote.Spec.URL, remote.Status.Conditions = "", "https://mcp.example.com/mcp", nil
	r := Compile(nil, []v1.Server{server("time", "stdio"), starting, remote}, nil, route)
	find(t, r.Objects, "MCPServer", "everything")
	if got := strings.Join(backendTargets(t, r.Objects), ","); got != "remote,time" {
		t.Fatalf("targets %s, want remote,time (a URL server needs no ToolHive pod)", got)
	}
}

// agentgateway refuses an MCP backend without targets: while no server runs yet there is no shared backend. The
// access policy stays: were it deleted too, the backend could come back before its policy, open to every user.
func TestNoRunningServerGeneratesNoSharedBackend(t *testing.T) {
	starting := server("time", "stdio")
	starting.Status.Conditions = nil
	r := Compile(nil, []v1.Server{starting}, nil, route)
	find(t, r.Objects, "MCPServer", "time")
	find(t, r.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")
	for _, o := range r.Objects {
		if o.GetKind() == "AgentgatewayBackend" {
			t.Fatalf("generated %s %s with no running server", o.GetKind(), o.GetName())
		}
	}
}

// A down or unreachable server fails within 2 s instead of ~10 s when a session opens (agentgateway contacts every
// target first). Only connection setup is limited: long tool calls and streams are not.
func TestAccessPolicyLimitsConnectTime(t *testing.T) {
	r := Compile(nil, []v1.Server{server("time", "stdio")}, nil, route)
	p := find(t, r.Objects, "AgentgatewayPolicy", MCPBackendName+"-access")
	if got, _, _ := unstructured.NestedString(p.Object, "spec", "backend", "tcp", "connectTimeout"); got != "2s" {
		t.Fatalf("connectTimeout %q", got)
	}
}

func TestConnectionPolicyNamesTheRequestIdentity(t *testing.T) {
	o := connectionPolicy(v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "gh", Namespace: "ambit-system"}, Spec: v1.ServerSpec{Connection: "github"}})
	h, _, _ := unstructured.NestedString(o.Object, "spec", "backend", "extAuth", "http", "addRequestHeaders", "x-ambit-user")
	if h != identity.Principal(true) {
		t.Fatalf("x-ambit-user = %s", h)
	}
}

func TestImageServerEnvSecretsAndArgs(t *testing.T) {
	s := server("gws", "streamable-http")
	s.Spec.Env = []v1.ServerEnv{
		{Name: "MODE", Value: "read-only"},
		{Name: "CLIENT_SECRET", SecretKeyRef: &v1.SecretKeyRef{Name: "gws-oauth", Key: "secret"}},
	}
	s.Spec.Args = []string{"--tool-tier", "core"}
	ms := find(t, Compile(nil, []v1.Server{s}, nil, route).Objects, "MCPServer", "gws")
	env, _, _ := unstructured.NestedSlice(ms.Object, "spec", "env")
	secrets, _, _ := unstructured.NestedSlice(ms.Object, "spec", "secrets")
	args, _, _ := unstructured.NestedStringSlice(ms.Object, "spec", "args")
	if len(env) != 1 || env[0].(map[string]any)["name"] != "MODE" || env[0].(map[string]any)["value"] != "read-only" {
		t.Fatalf("env %v", env)
	}
	// The secret value is never in the MCPServer: ToolHive reads the Secret and sets the variable named targetEnvName.
	if len(secrets) != 1 || secrets[0].(map[string]any)["name"] != "gws-oauth" || secrets[0].(map[string]any)["key"] != "secret" || secrets[0].(map[string]any)["targetEnvName"] != "CLIENT_SECRET" {
		t.Fatalf("secrets %v", secrets)
	}
	if len(args) != 2 || args[0] != "--tool-tier" {
		t.Fatalf("args %v", args)
	}
	plain := find(t, Compile(nil, []v1.Server{server("time", "stdio")}, nil, route).Objects, "MCPServer", "time")
	for _, k := range []string{"env", "secrets", "args"} {
		if _, found, _ := unstructured.NestedFieldNoCopy(plain.Object, "spec", k); found {
			t.Fatalf("%s set on a server without any", k)
		}
	}
}

func TestEndpointOfImageServerIsItsProxy(t *testing.T) {
	s := server("gws", "streamable-http")
	s.Namespace = "ambit-system"
	if got := Endpoint(s); got != "http://mcp-gws-proxy.ambit-system.svc:8080/mcp" {
		t.Fatal(got)
	}
	s.Spec.Transport = "sse"
	if got := Endpoint(s); got != "http://mcp-gws-proxy.ambit-system.svc:8080/sse" {
		t.Fatal(got)
	}
	r := server("remote", "streamable-http")
	r.Spec.Image, r.Spec.URL = "", "https://mcp.example.com/mcp"
	if Endpoint(r) != "https://mcp.example.com/mcp" {
		t.Fatal(Endpoint(r))
	}
}

// The connection policy tells the broker which agent calls, from the verified credential only; "-" is a person's own key
// or token. A header of the client is never copied (allowedRequestHeaders is empty).
func TestConnectionPolicyNamesTheAgentFromTheCredential(t *testing.T) {
	r := Compile(nil, []v1.Server{{ObjectMeta: metav1.ObjectMeta{Name: "gh", Namespace: "ns"}, Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Connection: "github"}}}, nil, route)
	var p *unstructured.Unstructured
	for _, o := range r.Objects {
		if o.GetName() == "ambit-conn-gh" {
			p = o
		}
	}
	if p == nil {
		t.Fatal("no connection policy")
	}
	h, _, _ := unstructured.NestedMap(p.Object, "spec", "backend", "extAuth", "http", "addRequestHeaders")
	if h["x-ambit-agent"] != agentHeader() {
		t.Errorf("headers %v", h)
	}
	if h["x-ambit-person"] != personHeader() || personHeader() != identity.PersonAttr(AgentTokenIssuer) {
		t.Errorf("x-ambit-person header %v, want %v", h["x-ambit-person"], personHeader())
	}
	if allowed, _, _ := unstructured.NestedSlice(p.Object, "spec", "backend", "extAuth", "http", "allowedRequestHeaders"); len(allowed) != 0 {
		t.Errorf("a client's headers reach the broker: %v", allowed)
	}
	m := cel.MapType(cel.StringType, cel.DynType)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("jwt", m), cel.Variable("apiKey", m), cel.Variable("request", m))
	if err != nil {
		t.Fatal(err)
	}
	future := "2027-01-01T00:00:00Z"
	const issuer = "https://auth.example.com"
	type credential struct {
		key, jwt map[string]any
		want     string
	}
	cases := map[string]credential{
		"agent key":                         {map[string]any{"keyId": "k", "until": future, "agent": "grok-y"}, map[string]any{}, "grok-y"},
		"a person's key":                    {map[string]any{"keyId": "k", "until": future}, map[string]any{}, "-"},
		"a person's token":                  {map[string]any{}, map[string]any{"iss": "https://dex", "email": "a@b.co"}, "-"},
		"an expired agent key":              {map[string]any{"keyId": "k", "until": "2020-01-01T00:00:00Z", "agent": "grok-y"}, map[string]any{}, "-"},
		"an agent key with an odd name":     {map[string]any{"keyId": "k", "until": future, "agent": "-"}, map[string]any{}, "?"},
		"an agent key with a name too long": {map[string]any{"keyId": "k", "until": future, "agent": "a" + strings.Repeat("b", 60)}, map[string]any{}, "?"},
	}
	run := func(issuer string, cases map[string]credential) {
		AgentTokenIssuer = issuer
		defer func() { AgentTokenIssuer = "" }()
		ast, iss := env.Compile(agentHeader())
		if iss.Err() != nil {
			t.Fatal(iss.Err())
		}
		prog, _ := env.Program(ast)
		for name, c := range cases {
			v, _, err := prog.Eval(map[string]any{"jwt": c.jwt, "apiKey": c.key, "request": map[string]any{"startTime": celtypes.Timestamp{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}})
			if err != nil || v.Value() != c.want {
				t.Errorf("issuer %q, %s: %v %v, want %q", issuer, name, v, err, c.want)
			}
		}
	}
	run("", cases)
	// With an agent issuer: a token of that issuer is an agent's, and a doubtful claim is never the person's marker.
	cases["an agent token"] = credential{map[string]any{}, map[string]any{"iss": issuer, "ambit_agent": "chatgpt-y"}, "chatgpt-y"}
	cases["an agent token without the claim"] = credential{map[string]any{}, map[string]any{"iss": issuer}, "?"}
	cases["an agent token with an empty claim"] = credential{map[string]any{}, map[string]any{"iss": issuer, "ambit_agent": ""}, "?"}
	cases["an agent token whose claim is the marker"] = credential{map[string]any{}, map[string]any{"iss": issuer, "ambit_agent": "-"}, "?"}
	cases["an agent token whose claim is not a string"] = credential{map[string]any{}, map[string]any{"iss": issuer, "ambit_agent": 7}, "?"}
	cases["a token of another issuer naming an agent"] = credential{map[string]any{}, map[string]any{"iss": "https://dex", "ambit_agent": "chatgpt-y"}, "-"}
	cases["a valid key and an agent token: the key decides"] = credential{map[string]any{"keyId": "k", "until": future}, map[string]any{"iss": issuer, "ambit_agent": "chatgpt-y"}, "-"}
	run(issuer, cases)
}

// U12b: the controller's x-ambit-person expression evaluates for a key, an Ambit token and another issuer's token ("external").
func TestPersonHeaderExpression(t *testing.T) {
	was := AgentTokenIssuer
	defer func() { AgentTokenIssuer = was }()
	const issuer = "https://auth.example.com"
	AgentTokenIssuer = issuer
	m := cel.MapType(cel.StringType, cel.DynType)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("jwt", m), cel.Variable("apiKey", m), cel.Variable("request", m))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(personHeader())
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prog, _ := env.Program(ast)
	now := celtypes.Timestamp{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	for name, c := range map[string]struct {
		key, jwt map[string]any
		want     string
	}{
		"key":                {map[string]any{"keyId": "k", "until": "2027-01-01T00:00:00Z", "person": "p-key"}, map[string]any{}, "p-key"},
		"legacy key":         {map[string]any{"keyId": "k", "until": "2027-01-01T00:00:00Z"}, map[string]any{}, ""},
		"Ambit token":        {map[string]any{}, map[string]any{"iss": issuer, "sub": "a@x.com", "ambit_person": "p-tok"}, "p-tok"},
		"legacy Ambit token": {map[string]any{}, map[string]any{"iss": issuer, "sub": "a@x.com"}, ""},
		"other issuer":       {map[string]any{}, map[string]any{"iss": "https://dex.example.com", "sub": "a@x.com"}, "external"},
	} {
		v, _, err := prog.Eval(map[string]any{"jwt": c.jwt, "apiKey": c.key, "request": map[string]any{"startTime": now}})
		if err != nil || v.Value() != c.want {
			t.Errorf("%s: %v %v, want %q", name, v, err, c.want)
		}
	}
}

func onDoor(s v1.Server) v1.Server {
	s.Spec.FrontDoor = &v1.ServerFrontDoor{Enabled: true, AcceptUnmaskedServerMessages: true}
	return s
}

func backendTargetNames(t *testing.T, b *unstructured.Unstructured) []string {
	t.Helper()
	ts, _, _ := unstructured.NestedSlice(b.Object, "spec", "mcp", "targets")
	var out []string
	for _, x := range ts {
		out = append(out, x.(map[string]any)["name"].(string))
	}
	return out
}

func accessExpr(t *testing.T, r Result, policy string) string {
	t.Helper()
	e, _, _ := unstructured.NestedStringSlice(find(t, r.Objects, "AgentgatewayPolicy", policy).Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if len(e) != 1 {
		t.Fatalf("%s: want exactly one match expression, got %v", policy, e)
	}
	return e[0]
}

// A controller that runs without the token issuer fails closed on the public backend only: a token there is always an OAuth token, so it may use
// nothing; the private backend does not limit tokens without an issuer.
func TestPublicBackendRefusesTokensWithoutTheIssuer(t *testing.T) {
	was := AgentTokenIssuer
	defer func() { AgentTokenIssuer = was }()
	both := []v1.AccessRule{toolRule("all", nil, true, v1.ServerAccess{Name: "crm"})}
	for _, issuer := range []string{"", "https://auth.example.com"} {
		AgentTokenIssuer = issuer
		r := Compile(nil, []v1.Server{onDoor(server("crm", "stdio"))}, both, route)
		pub, priv := accessExpr(t, r, PublicMCPBackendName+"-access"), accessExpr(t, r, MCPBackendName+"-access")
		if issuer == "" {
			if !strings.Contains(pub, "!has(jwt.iss)") {
				t.Errorf("public access without the issuer must refuse a token: %q", pub)
			}
			if strings.Contains(priv, "!has(jwt.iss)") || !strings.HasSuffix(priv, ": true)") {
				t.Errorf("private access without the issuer is not limited: %q", priv)
			}
		} else if !strings.Contains(pub, `jwt.ambit_scope`) || !strings.Contains(priv, `jwt.ambit_scope`) {
			t.Errorf("with the issuer both backends check the token's scope: %q / %q", pub, priv)
		}
	}
}

// Public/private separation (design v2, "Public and private separation"): the public backend has only the servers an
// admin put on the front door, and its access policy has only their clauses, although a rule grants both servers.
func TestPublicBackendHasOnlyFrontDoorServers(t *testing.T) {
	both := []v1.AccessRule{toolRule("all", nil, true, v1.ServerAccess{Name: "crm"}, v1.ServerAccess{Name: "wiki", Tools: []string{"search"}})}
	r := Compile(nil, []v1.Server{onDoor(server("crm", "stdio")), server("wiki", "stdio")}, both, route)
	if got := backendTargetNames(t, find(t, r.Objects, "AgentgatewayBackend", MCPBackendName)); strings.Join(got, ",") != "crm,wiki" {
		t.Errorf("private targets %v", got)
	}
	pub := find(t, r.Objects, "AgentgatewayBackend", PublicMCPBackendName)
	if got := backendTargetNames(t, pub); strings.Join(got, ",") != "crm" {
		t.Errorf("public targets %v", got)
	}
	if e := accessExpr(t, r, PublicMCPBackendName+"-access"); !strings.Contains(e, `mcp.tool.target == "crm"`) || strings.Contains(e, "wiki") {
		t.Errorf("public access %q", e)
	}
	if e := accessExpr(t, r, MCPBackendName+"-access"); !strings.Contains(e, `"crm"`) || !strings.Contains(e, `"wiki"`) {
		t.Errorf("private access %q", e)
	}
	// Each policy names its own backend.
	for name, backend := range map[string]string{MCPBackendName + "-access": MCPBackendName, PublicMCPBackendName + "-access": PublicMCPBackendName} {
		refs, _, _ := unstructured.NestedSlice(find(t, r.Objects, "AgentgatewayPolicy", name).Object, "spec", "targetRefs")
		if len(refs) != 1 || refs[0].(map[string]any)["name"] != backend {
			t.Errorf("%s targets %v", name, refs)
		}
	}
	// The public backend is owned by the public servers only, so it goes with the last one.
	if refs := pub.GetOwnerReferences(); len(refs) != 1 || refs[0].Name != "crm" {
		t.Errorf("public owners %v", refs)
	}
	// Its policy has no owner: garbage collection could delete it before the backend, and a backend without an
	// authorization rule allows every call. The reconciler deletes the backend first.
	if refs := find(t, r.Objects, "AgentgatewayPolicy", PublicMCPBackendName+"-access").GetOwnerReferences(); len(refs) != 0 {
		t.Errorf("the public policy has owners %v", refs)
	}
}

func TestNoFrontDoorServerGeneratesNoPublicObjects(t *testing.T) {
	r := Compile(nil, []v1.Server{server("crm", "stdio")}, []v1.AccessRule{toolRule("all", nil, true, v1.ServerAccess{Name: "crm"})}, route)
	for _, o := range r.Objects {
		if strings.Contains(o.GetName(), "public") {
			t.Errorf("unexpected %s %s", o.GetKind(), o.GetName())
		}
	}
	// A server that is on the door but not acknowledged is never a public target, even when it reaches compile.
	s := server("crm", "stdio")
	s.Spec.FrontDoor = &v1.ServerFrontDoor{Enabled: true}
	for _, o := range Compile(nil, []v1.Server{s}, nil, route).Objects {
		if strings.Contains(o.GetName(), "public") {
			t.Errorf("an unacknowledged server got %s %s", o.GetKind(), o.GetName())
		}
	}
	// A server with a Connection is not either: a person's own app token is not handed to a hosted agent.
	c := onDoor(server("crm", "stdio"))
	c.Spec.Connection = "gh"
	for _, o := range Compile(nil, []v1.Server{c}, nil, route).Objects {
		if strings.Contains(o.GetName(), "public") {
			t.Errorf("a server with a connection got %s %s", o.GetKind(), o.GetName())
		}
	}
}

// A public backend without a running target is not written (agentgateway refuses a backend without targets), but its
// policy is, so the backend never exists before its authorization.
func TestPublicBackendWaitsForAServingServer(t *testing.T) {
	s := onDoor(server("crm", "stdio"))
	s.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Running"}} // not Serving yet
	r := Compile(nil, []v1.Server{s}, nil, route)
	find(t, r.Objects, "AgentgatewayPolicy", PublicMCPBackendName+"-access")
	for _, o := range r.Objects {
		if o.GetKind() == "AgentgatewayBackend" {
			t.Errorf("a backend without targets: %s", o.GetName())
		}
	}
}

// The ToolHive proxy pod of a front-door image server carries the label the network policy admits the public Gateway by.
func TestFrontDoorImageServerPodsAreLabelled(t *testing.T) {
	r := Compile(nil, []v1.Server{onDoor(server("crm", "stdio")), server("wiki", "stdio")}, nil, route)
	label := func(name string) any {
		v, _, _ := unstructured.NestedFieldNoCopy(find(t, r.Objects, "MCPServer", name).Object, "spec", "resourceOverrides", "proxyDeployment", "podTemplateMetadataOverrides", "labels", FrontDoorLabel)
		return v
	}
	if label("crm") != "true" || label("wiki") != nil {
		t.Errorf("labels: crm %v, wiki %v", label("crm"), label("wiki"))
	}
}

func TestGateFrontDoor(t *testing.T) {
	plain := server("plain", "stdio")
	open := onDoor(server("open", "stdio"))
	unack := server("unack", "stdio")
	unack.Spec.FrontDoor = &v1.ServerFrontDoor{Enabled: true}
	conn := onDoor(server("conn", "stdio"))
	conn.Spec.Connection = "gh"
	ackOnly := server("ackonly", "stdio") // the acknowledgment without enabled changes nothing
	ackOnly.Spec.FrontDoor = &v1.ServerFrontDoor{AcceptUnmaskedServerMessages: true}
	kept, refused := GateFrontDoor([]v1.Server{plain, open, unack, conn, ackOnly})
	var names []string
	for _, s := range kept {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "plain,open,ackonly" {
		t.Errorf("kept %v", names)
	}
	if c := refused["unack"]; c.Status != metav1.ConditionFalse || c.Reason != "FrontDoorNotAcknowledged" || !strings.Contains(c.Message, "acceptUnmaskedServerMessages") || !strings.Contains(c.Message, "issue 333") {
		t.Errorf("unack %+v", c)
	}
	if c := refused["conn"]; c.Status != metav1.ConditionFalse || c.Reason != "FrontDoorConnection" || !strings.Contains(c.Message, "gh") {
		t.Errorf("conn %+v", c)
	}
	if len(refused) != 2 {
		t.Errorf("refused %v", refused)
	}
}

// The rules version covers the public policy: a change to it is a change of the rules in force.
func TestRulesVersionCoversThePublicPolicy(t *testing.T) {
	rule := []v1.AccessRule{toolRule("all", nil, true, v1.ServerAccess{Name: "crm"})}
	with := RulesVersion(Compile(nil, []v1.Server{onDoor(server("crm", "stdio"))}, rule, route).Objects)
	without := RulesVersion(Compile(nil, []v1.Server{server("crm", "stdio")}, rule, route).Objects)
	if with == without {
		t.Error("putting a server on the front door did not change the rules version")
	}
}

// Audit-only mode relaxes the private rules only: nothing on the public Gateway is ever relaxed.
func TestAuditModeNeverRelaxesThePublicPolicy(t *testing.T) {
	r := Compile(nil, []v1.Server{onDoor(server("crm", "stdio"))}, []v1.AccessRule{toolRule("eng", []string{"eng"}, false, v1.ServerAccess{Name: "crm"})}, route)
	before := accessExpr(t, r, PublicMCPBackendName+"-access")
	relaxed := Result{Objects: RelaxForAudit(r, nil, func(*Result) {})}
	if e := accessExpr(t, relaxed, MCPBackendName+"-access"); !strings.HasPrefix(e, "(true)") || strings.Contains(e, `"eng"`) {
		t.Errorf("private policy not relaxed: %q", e)
	}
	if e := accessExpr(t, relaxed, PublicMCPBackendName+"-access"); e != before || !strings.Contains(e, `"eng"`) {
		t.Errorf("public policy relaxed: %q (was %q)", e, before)
	}
}

// A Server's network policy cannot take the name of a chart policy, however the Server is named, and a Server that
// points at a remote url (no pods of ours) gets none.
func TestServerNetworkPolicyNames(t *testing.T) {
	chart := map[string]bool{"ambit-mcp-servers": true, "ambit-mcp-servers-backends": true, "ambit-mcp-servers-front-door": true}
	for _, name := range []string{"servers", "servers-backends", "servers-front-door", "crm"} {
		got := serverNetworkPolicy(server(name, "sse")).GetName()
		if chart[got] || got != "ambit-mcp-server-"+name {
			t.Errorf("Server %q: policy named %q", name, got)
		}
	}
	remote := server("remote", "")
	remote.Spec.Image, remote.Spec.URL = "", "https://mcp.example.com/mcp"
	for _, o := range compileServers([]v1.Server{remote}, nil) {
		if o.GetKind() == "NetworkPolicy" {
			t.Errorf("a remote Server has the policy %s", o.GetName())
		}
	}
}

// The policy of a Server selects only the pods that run its image: ToolHive's proxy pods are labeled app=mcpserver, so a
// Server named "mcpserver" must not select them (they have app.kubernetes.io/name).
func TestServerNetworkPolicyNeverSelectsProxyPods(t *testing.T) {
	o := serverNetworkPolicy(server("mcpserver", "streamable-http"))
	sel, _, _ := unstructured.NestedMap(o.Object, "spec", "podSelector")
	exprs, _ := sel["matchExpressions"].([]any)
	if len(exprs) != 1 || exprs[0].(map[string]any)["key"] != "app.kubernetes.io/name" || exprs[0].(map[string]any)["operator"] != "DoesNotExist" {
		t.Fatalf("the policy can select a proxy pod: %v", sel)
	}
	if ports, _, _ := unstructured.NestedSlice(o.Object, "spec", "ingress"); len(ports) != 1 {
		t.Fatalf("ingress %v", ports)
	} else if p, _, _ := unstructured.NestedSlice(ports[0].(map[string]any), "ports"); len(p) != 1 || p[0].(map[string]any)["port"] != int64(8080) {
		t.Fatalf("with no mcpPort the rule admits ToolHive's default port 8080: %v", p)
	}
}
