package controller

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
	"k8s.io/apiserver/pkg/cel/library"
)

// refusalCatalog: gpt for eng; gemma for everyone signed in, with no price while eng has a dollar limit; secret with no rule;
// the MCP server "time" whole for ml and its tool "now" for eng.
func refusalCatalog(t *testing.T, enforce bool) RefusalInput {
	t.Helper()
	models := []v1.Model{model("gpt", "openai/gpt"), model("gemma", "google/gemma"), model("secret", "x/secret")}
	rules := []v1.AccessRule{rule("eng-gpt", []string{"eng"}, false, "gpt"), rule("all-gemma", nil, true, "gemma"),
		toolRule("ml-time", []string{"ml"}, false, v1.ServerAccess{Name: "time"}),
		toolRule("eng-now", []string{"eng"}, false, v1.ServerAccess{Name: "time", Tools: []string{"now"}})}
	res := Compile(models, []v1.Server{server("time", "stdio")}, rules, route)
	prices := map[string]v1.ModelPrice{"openai/gpt": {InputPerMillionTokens: "1", OutputPerMillionTokens: "2"}}
	refused := RefuseUnpriced(&res, models, prices, []string{"eng"})
	hosts := RefusalHosts{LLM: "llm.example.com", MCP: "mcp.example.com", Public: "mcp-public.example.com"}
	in := RefusalInputOf(res, refused, hosts, false, enforce)
	in.Offboarded = []string{"gone@example.com"}
	in.Stopped = Stopped{Agents: []string{"stopped-bot"}, Grants: []string{"grant-1"}}
	return in
}

var refusalEnv = func() *cel.Env {
	env, err := cel.NewEnv(ext.Strings(), library.CIDR(), cel.Variable("request", cel.DynType), cel.Variable("response", cel.DynType),
		cel.Variable("jwt", cel.DynType), cel.Variable("apiKey", cel.DynType), cel.Variable("mcp", cel.DynType), cel.Variable("llm", cel.DynType),
		cel.Variable("source", cel.DynType), cel.Variable("guardrails", cel.DynType), cel.Variable("metadata", cel.DynType), cel.Variable("destination", cel.DynType),
		cel.Variable("mcpGuardrails", cel.DynType), cel.Variable("proxy", cel.DynType))
	if err != nil {
		panic(err)
	}
	return env
}()

// req is one gateway record's activation, as agentgateway gives it to an access-log attribute (cel-go here: the e2e
// step test/steprefusal.sh checks the same on a real gateway).
type req struct {
	host            string // the Host header as the caller wrote it; destination.hostname is made from it (normalizedHost)
	noHostname      bool   // agentgateway did not set destination.hostname
	code            int64
	headers         map[string]any
	key, jwt        map[string]any
	tool            []string // target, name; nil: no tool (tools/list, an LLM request)
	model           string
	sourceAddr      string
	isLLMRequest    bool // the request reached the model router: the model is in the request metadata
	provider        bool // the model provider answered (a 401 or 403 of its own): the gateway bound llm; else a 401 or 403 left it null
	guardRejects    bool // the prompt guard rejected the request
	unknownTool     bool // the guard marked a tool name that does not exist (mcpGuardrails.unknownTool = "1")
	deferredPinFail bool // the guard marked a pin failure deferred for a caller without a grant (unknownTool = "rule")
	unknownID       any  // request metadata ambit_unknown_id (the chart's transformation)
	proxyError      string
	nilMetadata     bool
	answerHeaders   map[string]any // headers of the answer (the chart's policy ambit-mcp-version marks its answers)
}

func (r req) eval(t *testing.T, expr string) string {
	t.Helper()
	ast, iss := refusalEnv.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("does not compile: %v\n%s", iss.Err(), expr)
	}
	prg, err := refusalEnv.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	// As the gateway binds them: llm and guardrails are null (not empty) when the request did not get that far or no guard ran.
	var llm, guardrails, mcpGuardrails, proxy any
	var mcp any // null when the request did not reach the MCP stage
	if r.tool != nil {
		mcp = map[string]any{"tool": map[string]any{"target": r.tool[0], "name": r.tool[1]}}
	}
	if r.unknownTool {
		mcpGuardrails = map[string]any{"unknownTool": "1"}
	}
	if r.deferredPinFail {
		mcpGuardrails = map[string]any{"unknownTool": "rule"}
	}
	if r.proxyError != "" {
		proxy = map[string]any{"error": map[string]any{"reason": "MCP", "message": r.proxyError}}
	}
	metadata := map[string]any{}
	if r.isLLMRequest && r.model != "" {
		metadata["ambit_requested_model"] = r.model // set from the request body, also on a request refused before the model router
		if r.code < 400 || r.provider {
			llm = map[string]any{"requestModel": r.model}
		}
	}
	if r.unknownID != nil {
		metadata["ambit_unknown_id"] = r.unknownID
	}
	if r.guardRejects {
		guardrails = []any{map[string]any{"phase": "request", "guard": "regex", "action": "reject"}}
	}
	jwt, key, headers := r.jwt, r.key, r.headers
	if jwt == nil {
		jwt = map[string]any{}
	}
	if key == nil {
		key = map[string]any{}
	}
	if headers == nil {
		headers = map[string]any{}
	}
	destination := map[string]any{"hostname": normalizedHost(r.host)}
	if r.noHostname {
		destination = map[string]any{}
	}
	answer := r.answerHeaders
	if answer == nil {
		answer = map[string]any{}
	}
	var metadataValue any = metadata
	if r.nilMetadata {
		metadataValue = nil
	}
	v, _, err := prg.Eval(map[string]any{
		"destination": destination,
		"request":     map[string]any{"host": r.host, "headers": headers, "startTime": types.Timestamp{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}},
		"response":    map[string]any{"code": r.code, "headers": answer}, "jwt": jwt, "apiKey": key, "mcp": mcp, "llm": llm, "guardrails": guardrails,
		"metadata": metadataValue, "mcpGuardrails": mcpGuardrails, "proxy": proxy,
		"source": map[string]any{"address": cmpDefault(r.sourceAddr, "10.1.2.3")}})
	if err != nil {
		return "ERROR: " + err.Error() // agentgateway leaves an attribute out when its expression fails
	}
	return fmt.Sprint(v.Value())
}

func cmpDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

var (
	validUntil = "2027-01-01T00:00:00Z"
	personKey  = func(email string, groups ...any) map[string]any {
		return map[string]any{"keyId": "k1", "until": validUntil, "email": email, "groups": groups}
	}
	secretKey = map[string]any{"x-api-key": "ambit_Ab12CdEfGhIjKlMnOpQrStUvWxYz0123456789ABCDEF"}
)

func TestRefusalReasonsOfModelRequests(t *testing.T) {
	expr, left := RefusalExpr(refusalCatalog(t, true))
	if len(left) != 0 {
		t.Fatalf("left out: %v", left)
	}
	llm := func(code int64, model string, key map[string]any) req {
		return req{host: "llm.example.com", code: code, key: key, headers: secretKey, model: model, isLLMRequest: true}
	}
	withKey := func(email string, groups ...any) map[string]any { return personKey(email, groups...) }
	for _, c := range []struct {
		name string
		r    req
		want string
	}{
		{"a model request that was served", llm(200, "openai/gpt", withKey("a@example.com", "eng")), ""},
		{"a key that is not known", req{host: "llm.example.com", code: 403, headers: secretKey, model: "openai/gpt"}, "invalid-key"},
		{"no key and no token", req{host: "llm.example.com", code: 403, model: "openai/gpt"}, "no-credentials"},
		{"a token with no email", req{host: "llm.example.com", code: 403, jwt: map[string]any{"sub": "s"}}, "no-credentials"},
		{"a person with no rule for the model", llm(403, "x/secret", withKey("a@example.com", "eng")), "no-rule"},
		{"a model the person's group may not use", llm(403, "openai/gpt", withKey("a@example.com", "sales")), "no-rule"},
		{"an offboarded person (rules would allow)", llm(403, "openai/gpt", withKey("gone@example.com", "eng")), "offboarded"},
		{"an offboarded person with a token", req{host: "llm.example.com", code: 403, jwt: map[string]any{"sub": "s", "email": "Gone@Example.com", "groups": []any{"eng"}}, model: "openai/gpt", isLLMRequest: true}, "offboarded"},
		{"a stopped agent's key", llm(403, "openai/gpt", map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"eng"}, "agent": "stopped-bot"}), "agent-stopped"},
		{"a stopped agent's OAuth grant", req{host: "llm.example.com", code: 403, jwt: map[string]any{"sub": "s", "email": "a@example.com", "iss": "https://auth.example.com", "ambit_grant": "grant-1"}, model: "openai/gpt"}, "no-rule"}, // no issuer in this catalog: tokens do not name agents
		{"an unpriced model under a dollar limit", llm(403, "google/gemma", withKey("a@example.com", "eng")), "unpriced-model"},
		{"an unpriced model for a group with no dollar limit", llm(200, "google/gemma", withKey("a@example.com", "sales")), ""},
		{"a console test key on the model route", llm(403, "openai/gpt", map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"eng"}, "consoleTest": true}), "console-test"},
		{"the console answers 401 itself", req{host: "console.example.com", code: 401}, ""},
		{"the console answers 403 itself", req{host: "console.example.com", code: 403, headers: secretKey}, ""},
		// The LLM route removes the key headers after authentication: a refusal after that still has the verified key.
		{"a verified key whose headers were removed", req{host: "llm.example.com", code: 403, key: personKey("a@example.com", "sales"), model: "openai/gpt", isLLMRequest: true}, "no-rule"},
		{"a request the prompt guard rejected", req{host: "llm.example.com", code: 403, key: personKey("a@example.com", "eng"), model: "openai/gpt", isLLMRequest: true, guardRejects: true}, ""},
		{"a 429 is a limit, not a refusal reason", llm(429, "openai/gpt", withKey("a@example.com", "eng")), ""},
		{"a model provider's 500", llm(500, "openai/gpt", withKey("a@example.com", "eng")), ""},
		// The provider's own 401 or 403 (an expired provider key, a region refusal): llm is bound, so it is no AccessRule decision.
		{"a console test key whose model's provider answered 401", req{host: "llm.example.com", code: 401, key: map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"eng"}, "consoleTest": true}, model: "openai/gpt", isLLMRequest: true, provider: true}, ""},
		{"a model provider's 401", req{host: "llm.example.com", code: 401, key: personKey("a@example.com", "eng"), model: "openai/gpt", isLLMRequest: true, provider: true}, ""},
		{"a model provider's 403", req{host: "llm.example.com", code: 403, key: personKey("a@example.com", "eng"), model: "openai/gpt", isLLMRequest: true, provider: true}, ""},
		{"a gateway 401 that no reason explains", req{host: "llm.example.com", code: 401, key: personKey("a@example.com", "eng"), model: "openai/gpt", isLLMRequest: true}, "denied"},
		{"a host that only starts like the LLM host", req{host: "llm.example.com.internal", code: 403, key: personKey("a@example.com", "sales"), model: "x/secret", isLLMRequest: true}, ""},
		{"the LLM host with a port", req{host: "llm.example.com:8080", code: 403, key: personKey("a@example.com", "sales"), model: "x/secret", isLLMRequest: true}, "no-rule"},
	} {
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// With serviceAccounts.enabled false the gateways refuse a valid service account key: a refusal that is no AccessRule decision.
func TestRefusalOfAServiceAccountKeyWhenServicesAreOff(t *testing.T) {
	in := refusalCatalog(t, true)
	in.Hosts.ServicesOff = true
	expr, _ := RefusalExpr(in)
	svc := map[string]any{"keyId": "k1", "until": validUntil, "email": "nightly@svc.ambit.internal", "groups": []any{"eng"}}
	for _, c := range []struct {
		name string
		r    req
		want string
	}{
		{"a service account's model request", req{host: "llm.example.com", code: 403, key: svc, model: "openai/gpt", isLLMRequest: true}, "denied"},
		{"a service account's tool call", req{host: "mcp.example.com", code: 403, key: svc}, "denied"},
		{"a person's key is still told by the rules", req{host: "llm.example.com", code: 403, key: personKey("a@example.com", "sales"), model: "openai/gpt", isLLMRequest: true}, "no-rule"},
	} {
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// With service accounts on (the default), the same refusal of a service account is told by the rules.
	on, _ := RefusalExpr(refusalCatalog(t, true))
	if got := (req{host: "llm.example.com", code: 403, key: svc, model: "x/secret", isLLMRequest: true}).eval(t, on); got != "no-rule" {
		t.Errorf("services on: %q", got)
	}
}

func TestRefusalReasonsOfToolCalls(t *testing.T) {
	expr, _ := RefusalExpr(refusalCatalog(t, true))
	call := func(code int64, key map[string]any, tool ...string) req {
		return req{host: "mcp.example.com", code: code, key: key, tool: tool, headers: secretKey}
	}
	agent := func(scope ...any) map[string]any {
		return map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "agent": "bot-x", "agentScope": scope}
	}
	for _, c := range []struct {
		name string
		r    req
		want string
	}{
		{"an allowed call", call(200, personKey("a@example.com", "ml"), "time", "now"), ""},
		{"tools/list", call(200, personKey("a@example.com", "ml")), ""},
		{"a tool no rule grants (a JSON-RPC error, status 200)", call(200, personKey("a@example.com", "sales"), "time", "now"), "no-rule"},
		{"a changed tool's pin failure deferred for a caller without a rule", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}, deferredPinFail: true}, "no-rule"},
		{"a deferred pin failure outside the agent's scope stays agent-scope", req{host: "mcp.example.com", code: 400, key: agent("time/zone"), tool: []string{"time", "now"}, deferredPinFail: true}, "agent-scope"},
		{"a tool the guard marked unknown (before no-rule)", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}, unknownTool: true}, "unknown-name"},
		{"an unknown tool of an allowed server", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "ml"), tool: []string{"time", "nosuch"}, unknownTool: true}, "unknown-name"},
		{"an unknown server, legacy error text", req{host: "mcp.example.com", code: 500, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: failed to send message: invalid request: unknown service nosuchserver"}, "unknown-name"},
		{"an unknown server, modern error text", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: invalid request parameters: unknown service nosuchserver"}, "unknown-name"},
		{"a name without a delimiter", req{host: "mcp.example.com", code: 500, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: failed to send message: invalid request: invalid resource name"}, "unknown-name"},
		{"a modern name without a delimiter", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: invalid request parameters: invalid resource name"}, "unknown-name"},
		{"an unsupported protocol version echoing unknown service is no reason", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: unsupported MCP protocol version: unknown service nosuchserver"}, ""},
		{"an unsupported protocol version echoing invalid resource name is no reason", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: unsupported MCP protocol version: invalid resource name"}, ""},
		{"a method-not-found error echoing unknown service is no reason", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: method not found: unknown service nosuchserver"}, ""},
		{"a response-policy failure wrapping the name error is no reason", req{host: "mcp.example.com", code: 500, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "response policy failed: x; original request failed: mcp: failed to send message: invalid request: unknown service nosuchserver"}, ""},
		{"an unknown-name marker with another proxy error is no reason", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), tool: []string{"time", "now"}, unknownID: "4", proxyError: "mcp: session not found"}, ""},
		{"metadata without proxy.error is null-safe", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}, unknownID: "4"}, "no-rule"},
		{"proxy.error without metadata is null-safe", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}, proxyError: "mcp: failed to send message: invalid request: unknown service nosuchserver"}, "no-rule"},
		{"no metadata variable is null-safe", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}, nilMetadata: true}, "no-rule"},
		{"the other tool of a per-tool grant", call(200, personKey("a@example.com", "eng"), "time", "zone"), "no-rule"},
		{"a tool outside the agent's scope", call(200, agent("time/zone"), "time", "now"), "agent-scope"},
		{"a tool inside the agent's scope", call(200, agent("time"), "time", "now"), ""},
		{"a console test key for another tool", call(200, map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "consoleTest": true, "consoleTestTargets": []any{"tool:time/zone"}}, "time", "now"), "console-test"},
		{"a console test key for its tool", call(200, map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "consoleTest": true, "consoleTestTargets": []any{"tool:time/now"}}, "time", "now"), ""},
		{"an agent key from outside its source ranges", call(403, map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "agent": "bot-x", "agentScope": []any{"time"}, "sourceRanges": []any{"192.0.2.0/24"}}), "source-range"},
		{"an agent key inside its source ranges", call(200, map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "agent": "bot-x", "agentScope": []any{"time"}, "sourceRanges": []any{"10.1.0.0/16"}}, "time", "now"), ""},
		{"a stopped agent, before its keys were deleted", call(403, map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "agent": "stopped-bot", "agentScope": []any{"time"}}, "time", "now"), "agent-stopped"},
		{"a key that a stop deleted", call(403, nil, "time", "now"), "invalid-key"},
		{"an offboarded person calling a tool they may use", call(403, personKey("gone@example.com", "ml"), "time", "now"), "offboarded"},
		{"a refusal no reason explains", call(403, personKey("a@example.com", "ml")), "denied"},
	} {
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// In audit-only mode no AccessRule refuses, so no-rule is never told; the agent's scope and the lists still are.
func TestRefusalInAuditOnlyMode(t *testing.T) {
	expr, _ := RefusalExpr(refusalCatalog(t, false))
	for _, c := range []struct {
		name string
		r    req
		want string
	}{
		{"a tool no rule grants is served", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}}, ""},
		{"a pin failure deferred for a caller without a grant is refused as no-rule", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "sales"), tool: []string{"time", "now"}, deferredPinFail: true}, "no-rule"},
		{"an unknown tool is refused in audit-only mode", req{host: "mcp.example.com", code: 200, key: personKey("a@example.com", "ml"), tool: []string{"time", "nosuch"}, unknownTool: true}, "unknown-name"},
		{"an unknown server is refused in audit-only mode", req{host: "mcp.example.com", code: 400, key: personKey("a@example.com", "ml"), unknownID: "4", proxyError: "mcp: invalid request parameters: unknown service nosuchserver"}, "unknown-name"},
		{"a model no rule grants is served", req{host: "llm.example.com", code: 200, key: personKey("a@example.com", "sales"), isLLMRequest: true, model: "x/secret"}, ""},
		{"a refusal with no other reason", req{host: "llm.example.com", code: 403, headers: secretKey, key: personKey("a@example.com", "sales"), isLLMRequest: true, model: "x/secret"}, "denied"},
		{"the agent's scope is still enforced", req{host: "mcp.example.com", code: 200, tool: []string{"time", "now"},
			key: map[string]any{"keyId": "k1", "until": validUntil, "email": "a@example.com", "groups": []any{"ml"}, "agent": "bot-x", "agentScope": []any{"time/zone"}}}, "agent-scope"},
		{"an offboarded person is still refused", req{host: "llm.example.com", code: 403, headers: secretKey, key: personKey("gone@example.com", "eng"), isLLMRequest: true, model: "openai/gpt"}, "offboarded"},
	} {
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The front door's Gateway speaks only for its own host and uses the public scope clause: a token without the agent
// issuer is refused there.
func TestRefusalOnTheFrontDoor(t *testing.T) {
	in := refusalCatalog(t, true)
	pub := in
	pub.Public = true
	expr, _ := RefusalExpr(pub)
	key := personKey("a@example.com", "ml")
	for _, c := range []struct {
		name string
		r    req
		want string
	}{
		{"an allowed call", req{host: "mcp-public.example.com", code: 200, key: key, tool: []string{"time", "now"}}, ""},
		{"an unknown server on the front door", req{host: "mcp-public.example.com", code: 400, key: key, unknownID: "4", proxyError: "mcp: invalid request parameters: unknown service nosuchserver"}, "unknown-name"},
		{"a wrong key", req{host: "mcp-public.example.com", code: 403, headers: secretKey}, "invalid-key"},
		{"the private MCP host is not this Gateway's", req{host: "mcp.example.com", code: 403, headers: secretKey}, ""},
		{"a sign-in host request", req{host: "auth.example.com", code: 403}, ""},
	} {
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The answers of the chart's policy ambit-mcp-version (charts/ambit/templates/mcp.yaml) are no 401 or 403: the reason is
// read from the mark on the answer, on both MCP hosts, and in audit-only mode too.
func TestRefusalOfAVersionOrAnEventStream(t *testing.T) {
	in := refusalCatalog(t, true)
	pub := in
	pub.Public = true
	audit := refusalCatalog(t, false)
	key := personKey("a@example.com", "ml")
	mark := func(v string) map[string]any { return map[string]any{"x-ambit-refusal": v} }
	for _, c := range []struct {
		name string
		in   RefusalInput
		r    req
		want string
	}{
		{"a GET on the MCP path", in, req{host: "mcp.example.com", code: 405, key: key, answerHeaders: mark("event-stream")}, "event-stream"},
		{"subscriptions/listen", in, req{host: "mcp.example.com", code: 400, key: key, answerHeaders: mark("event-stream")}, "event-stream"},
		{"a newer version", in, req{host: "mcp.example.com", code: 400, key: key, answerHeaders: mark("mcp-version")}, "mcp-version"},
		{"a newer version on the front door", pub, req{host: "mcp-public.example.com", code: 400, key: key, answerHeaders: mark("mcp-version")}, "mcp-version"},
		{"a GET on the front door", pub, req{host: "mcp-public.example.com", code: 405, key: key, answerHeaders: mark("event-stream")}, "event-stream"},
		{"audit-only mode refuses these too", audit, req{host: "mcp.example.com", code: 400, key: key, answerHeaders: mark("mcp-version")}, "mcp-version"},
		{"a 400 without the mark is not one of them", in, req{host: "mcp.example.com", code: 400, key: key}, ""},
		{"a model provider cannot set the reason", in, req{host: "llm.example.com", code: 400, key: key, answerHeaders: mark("mcp-version")}, ""},
		{"another value of the mark is no reason", in, req{host: "mcp.example.com", code: 400, key: key, answerHeaders: mark("no-rule")}, ""},
		{"the mark on a served answer is no reason", in, req{host: "mcp.example.com", code: 200, key: key, answerHeaders: mark("mcp-version")}, ""},
		{"an MCP server cannot set the reason", in, req{host: "mcp.example.com", code: 400, key: key, tool: []string{"time", "now"}, proxyError: "mcp: upstream error: 400 Bad Request", answerHeaders: mark("mcp-version")}, ""},
		{"an MCP server cannot set the reason with 405", in, req{host: "mcp.example.com", code: 405, key: key, tool: []string{"time", "now"}, proxyError: "mcp: upstream error: 405 Method Not Allowed", answerHeaders: mark("event-stream")}, ""},
	} {
		expr, _ := RefusalExpr(c.in)
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	for _, code := range []string{"event-stream", "mcp-version"} {
		if !slices.Contains(RefusalCodes, code) {
			t.Errorf("RefusalCodes has no %q: the Audit filter refuses it", code)
		}
	}
}

// A list that does not fit one field is left out, with its reason; what stays is never wrong: a request the left-out list
// would explain is "denied", not "no-rule".
func TestRefusalWhenTheListsDoNotFit(t *testing.T) {
	in := refusalCatalog(t, true)
	for i := 0; i < 600; i++ {
		in.Offboarded = append(in.Offboarded, fmt.Sprintf("person-with-a-long-name-%04d@example.com", i))
	}
	expr, left := RefusalExpr(in)
	if len(expr) > refusalMaxChars {
		t.Errorf("%d characters, at most %d", len(expr), refusalMaxChars)
	}
	if !strings.Contains(strings.Join(left, " "), "offboarded") {
		t.Errorf("left out: %v", left)
	}
	r := req{host: "llm.example.com", code: 403, headers: secretKey, key: personKey("person-with-a-long-name-0001@example.com", "sales"), isLLMRequest: true, model: "x/secret"}
	if got := r.eval(t, expr); got != "denied" {
		t.Errorf("a refusal the left-out list would explain: %q, want denied", got)
	}
	// still told: the credentials and the agent's scope
	r = req{host: "llm.example.com", code: 403, headers: secretKey}
	if got := r.eval(t, expr); got != "invalid-key" {
		t.Errorf("invalid key: %q", got)
	}
}

// Unpriced models are the last thing left out: many of them must not push the expression over the field's limit.
func TestRefusalWithManyUnpricedModels(t *testing.T) {
	in := refusalCatalog(t, true)
	for i := 0; i < 400; i++ {
		in.Unpriced = append(in.Unpriced, UnpricedModel{Spec: fmt.Sprintf("provider/a-model-with-a-long-name-%04d", i), Access: `has(apiKey.keyId) && apiKey.groups.exists(g, g in ["eng", "ml", "sales"])`, Groups: []string{"eng", "ml"}})
	}
	expr, left := RefusalExpr(in)
	if len(expr) > refusalMaxChars {
		t.Fatalf("%d characters, at most %d", len(expr), refusalMaxChars)
	}
	if !strings.Contains(strings.Join(left, " "), "unpriced-model") {
		t.Errorf("left out: %v", left)
	}
	// what is left out is "denied", never a no-rule that could be the unpriced model
	r := req{host: "llm.example.com", code: 403, key: personKey("a@example.com", "sales"), model: "provider/a-model-with-a-long-name-0001", isLLMRequest: true}
	if got := r.eval(t, expr); got != "denied" {
		t.Errorf("%q, want denied", got)
	}
}

// The expression holds codes and the names the operator wrote into the cluster, never a value of the request.
func TestRefusalRecordsNoRequestContent(t *testing.T) {
	expr, _ := RefusalExpr(refusalCatalog(t, true))
	// The only header the expression reads is the presence of a key (identity.PresentedKey); never a header's value.
	rest := strings.ReplaceAll(expr, identity.PresentedKey, "")
	for _, bad := range []string{"request.body", "llmRequest", "mcp.params", "mcp.result", "request.headers[", "request.headers.get", "x-api-key"} {
		if strings.Contains(rest, bad) {
			t.Errorf("the expression reads %s", bad)
		}
	}
	for _, r := range []req{
		{host: "llm.example.com", code: 403, headers: secretKey},
		{host: "mcp.example.com", code: 403, headers: secretKey, key: personKey("a@example.com", "ml"), tool: []string{"time", "now"}},
	} {
		got := r.eval(t, expr)
		if strings.Contains(got, "ambit_") || strings.Contains(got, "@") || len(got) > 20 {
			t.Errorf("the value %q is not a code", got)
		}
	}
}

// agentgateway v1.8 routes a host written in capital letters to the same route as the lower case name, and sets destination.hostname to the
// normalized name: the host test must be true for every spelling of the configured host (and of a configured name in capital letters),
// and false for another name.
func TestHostIsIgnoresCase(t *testing.T) {
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("destination", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		configured, host string
		want             bool
	}{
		{"llm.example.com", "llm.example.com", true},
		{"llm.example.com", "LLM.Example.COM", true},
		{"llm.example.com", "LLM.example.com:8080", true},
		{"LLM.example.com", "llm.example.com", true},
		{"llm.example.com", "llm.example.com.internal", false},
		{"llm.example.com", "mcp.example.com", false},
	} {
		ast, iss := env.Compile(hostIs(tc.configured))
		if iss.Err() != nil {
			t.Fatalf("%s: %v", tc.configured, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := prg.Eval(map[string]any{"destination": map[string]any{"hostname": normalizedHost(tc.host)}})
		if err != nil {
			t.Fatalf("%s vs %s: %v", tc.configured, tc.host, err)
		}
		if out.Value() != tc.want {
			t.Errorf("hostIs(%q) for host %q = %v, want %v", tc.configured, tc.host, out.Value(), tc.want)
		}
	}
}

// #940: a refusal reason depends on the host name that agentgateway looked the route up with (destination.hostname), not on the spelling of the
// Host header: every spelling of the LLM host and of the MCP host gives the same reason, a longer host name or a user name before the host does not
// change what the host is, and a request without that name gets no reason of these two hosts (no error).
func TestRefusalReasonIsTheSameForEverySpellingOfAHost(t *testing.T) {
	expr, left := RefusalExpr(refusalCatalog(t, true))
	if len(left) != 0 {
		t.Fatalf("left out: %v", left)
	}
	if strings.Contains(expr, "request.host") {
		t.Fatalf("the expression still reads the Host header: %s", expr)
	}
	svc := personKey("a@example.com", "sales")
	for _, spelling := range []string{"llm.example.com", "LLM.example.com", "Llm.Example.COM", "llm.example.com:8080", "LLM.EXAMPLE.COM:443", "llm.example.com.", "LLM.example.com.:8443", "someone@llm.example.com", "u:p@LLM.example.com:80"} {
		got := req{host: spelling, code: 403, key: svc, model: "x/secret", isLLMRequest: true}.eval(t, expr)
		if got != "no-rule" {
			t.Errorf("the LLM host written %q: reason %q, want no-rule", spelling, got)
		}
	}
	for _, spelling := range []string{"mcp.example.com", "MCP.example.com", "mcp.example.com:443", "mcp.example.com."} {
		if got := (req{host: spelling, code: 403, headers: secretKey}).eval(t, expr); got != "invalid-key" {
			t.Errorf("the MCP host written %q: reason %q, want invalid-key", spelling, got)
		}
	}
	for _, other := range []string{"llm.example.com.internal", "xllm.example.com", "llm.example.org", "console.example.com", ""} {
		if got := (req{host: other, code: 403, key: svc, model: "x/secret", isLLMRequest: true}).eval(t, expr); got != "" {
			t.Errorf("the host %q: reason %q, want none (another host)", other, got)
		}
	}
	if got := (req{host: "llm.example.com", noHostname: true, code: 403, key: svc, model: "x/secret", isLLMRequest: true}).eval(t, expr); got != "" {
		t.Errorf("no destination.hostname: %q, want no reason and no error", got)
	}
}

// A held address (key held of ambit-offboarded) is refused like an offboarded one, with its own reason; a person on both
// lists is told as offboarded.
func TestRefusalReasonOfAHeldAddress(t *testing.T) {
	in := refusalCatalog(t, true)
	in.Held = []string{"held@example.com", "gone@example.com"}
	expr, left := RefusalExpr(in)
	if len(left) != 0 {
		t.Fatalf("left out: %v", left)
	}
	llm := func(email string) req {
		return req{host: "llm.example.com", code: 403, headers: secretKey, key: personKey(email, "eng"), isLLMRequest: true, model: "openai/gpt"}
	}
	for _, c := range []struct {
		name string
		r    req
		want string
	}{
		{"a held address with a key", llm("held@example.com"), "address-held"},
		{"a held address with a token", req{host: "llm.example.com", code: 403, jwt: map[string]any{"sub": "s", "email": "Held@Example.com", "groups": []any{"eng"}}, model: "openai/gpt", isLLMRequest: true}, "address-held"},
		{"an address on both lists", llm("gone@example.com"), "offboarded"},
		{"another address", llm("a@example.com"), ""},
	} {
		if c.want == "" {
			c.r.code = 200
		}
		if got := c.r.eval(t, expr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if !slices.Contains(RefusalCodes, "address-held") {
		t.Error("address-held is not a refusal code")
	}
}

// A list that does not fit names address-held among what was left out.
func TestRefusalWhenTheHeldListDoesNotFit(t *testing.T) {
	in := refusalCatalog(t, true)
	for i := range 600 {
		in.Held = append(in.Held, fmt.Sprintf("person-with-a-long-name-%04d@example.com", i))
	}
	expr, left := RefusalExpr(in)
	if len(expr) > refusalMaxChars || !strings.Contains(strings.Join(left, " "), "address-held") {
		t.Errorf("%d characters, left out: %v", len(expr), left)
	}
}
