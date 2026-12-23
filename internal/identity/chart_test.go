package identity

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type doc = map[string]any

func render(t *testing.T, args ...string) []doc {
	t.Helper()
	docs, err := renderErr(args...)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// renderErr is render that returns the error of helm (with its output) instead of stopping the test.
func renderErr(args ...string) ([]doc, error) {
	a := append([]string{"template", "ambit", "../../charts/ambit", "-n", "ambit-system", "-f", "../../deploy/quickstart.yaml"}, args...)
	out, err := exec.Command("helm", a...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("helm template: %v\n%s", err, out)
	}
	var docs []doc
	for _, part := range strings.Split("\n"+string(out), "\n---\n") {
		var d doc
		if err := yaml.Unmarshal([]byte(part), &d); err != nil {
			return nil, fmt.Errorf("decode: %v\n%s", err, part)
		}
		if len(d) > 0 {
			docs = append(docs, d)
		}
	}
	return docs, nil
}

// get walks maps by key.
func get(t *testing.T, v any, path ...string) any {
	t.Helper()
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("no map at %q (path %v)", k, path)
		}
		v = m[k]
	}
	return v
}

func find(t *testing.T, docs []doc, kind, name string) doc {
	t.Helper()
	for _, d := range docs {
		if d["kind"] == kind && get(t, d, "metadata", "name") == name {
			return d
		}
	}
	t.Fatalf("%s %s not rendered", kind, name)
	return nil
}

func contains(list any, want string) bool {
	l, _ := list.([]any)
	for _, x := range l {
		if x == want {
			return true
		}
	}
	return false
}

func attr(t *testing.T, docs []doc, name string) string {
	t.Helper()
	// The chart renders the access log's static part; ambit-controller writes the policy from it.
	var spec doc
	if err := yaml.Unmarshal([]byte(get(t, find(t, docs, "ConfigMap", "ambit-access-log-base"), "data", "spec.yaml").(string)), &spec); err != nil {
		t.Fatal(err)
	}
	for _, a := range get(t, spec, "frontend", "accessLog", "attributes", "add").([]any) {
		if get(t, a, "name") == name {
			return get(t, a, "expression").(string)
		}
	}
	t.Fatalf("attribute %s missing", name)
	return ""
}

// The chart's policies must decode to exactly the fragments the controller uses.
func TestChartUsesTheSameFragments(t *testing.T) {
	// All four combinations of apiKeys.enabled and requireEmail, and serviceAccounts.enabled: the JWT branch always
	// refuses the service account domain (guard 1); with keys on, the key branch refuses service account keys only
	// when serviceAccounts.enabled is false.
	for _, keys := range []bool{true, false} {
		for _, re := range []bool{true, false} {
			for _, svc := range []bool{true, false} {
				docs := render(t, "--set", "apiKeys.enabled="+strconv.FormatBool(keys), "--set", "serviceAccounts.enabled="+strconv.FormatBool(svc),
					"--set", "llm.jwt.requireEmail="+strconv.FormatBool(re), "--set", "mcp.jwt.requireEmail="+strconv.FormatBool(re))
				want := JWTGate(re)
				if keys {
					want = Gate(re, svc)
				}
				for _, n := range []string{"ambit-llm-auth", "ambit-mcp-auth"} {
					m := get(t, find(t, docs, "AgentgatewayPolicy", n), "spec", "traffic", "authorization", "policy", "matchExpressions")
					if !contains(m, want) {
						t.Errorf("%s (apiKeys=%v requireEmail=%v serviceAccounts=%v): matchExpressions lack %s: %v", n, keys, re, svc, want, m)
					}
				}
			}
		}
	}
	docs := render(t)
	if got := attr(t, docs, "ambit.identity"); got != Kind {
		t.Errorf("ambit.identity = %s, want Kind", got)
	}
	for _, n := range []string{"jwt.email", "jwt.groups", "jwt.sub", "ambit.person", "ambit.key_id", "ambit.identity"} {
		e := attr(t, docs, n)
		if n == "jwt.email" || n == "jwt.sub" || n == "ambit.person" || n == "ambit.identity" {
			if !strings.Contains(e, ValidKey) || !strings.Contains(e, PresentedKey) {
				t.Errorf("attribute %s lacks ValidKey or PresentedKey: %s", n, e)
			}
		}
	}
	var spec doc
	if err := yaml.Unmarshal([]byte(get(t, find(t, docs, "ConfigMap", "ambit-access-log-base"), "data", "spec.yaml").(string)), &spec); err != nil {
		t.Fatal(err)
	}
	if got := len(get(t, spec, "frontend", "accessLog", "attributes", "add").([]any)); got > 64 {
		t.Errorf("access log has %d attributes, want at most 64", got)
	}
	for _, verified := range []bool{true, false} {
		d := render(t, "--set", "protection.enabled=true", "--set", "accessRules.usersRequireVerifiedEmail="+strconv.FormatBool(verified))
		g := find(t, d, "AgentgatewayPolicy", "ambit-mcp-guard")
		var groups, email any
		for _, p := range get(t, g, "spec", "backend", "mcp", "guardrails", "processors").([]any) {
			groups, email = get(t, p, "remote", "metadata", "groups"), get(t, p, "remote", "metadata", "email")
		}
		if groups != PrincipalGroups {
			t.Errorf("guard groups = %v, want %q", groups, PrincipalGroups)
		}
		if email != PrincipalEmail(verified) {
			t.Errorf("verified=%v: guard email = %v, want %q", verified, email, PrincipalEmail(verified))
		}
		// The router's ambit.email comes from the controller, which gets the same value as a flag.
		if !contains(get(t, find(t, d, "Deployment", "ambit-controller"), "spec", "template", "spec", "containers").([]any)[0].(doc)["command"],
			"--users-require-verified-email="+strconv.FormatBool(verified)) {
			t.Errorf("verified=%v: controller flag missing", verified)
		}
	}
}

// The guard keeps what a tool list showed by the person the token broker is told (identity.PersonAttr).
func TestGuardPersonIsTheBrokersPerson(t *testing.T) {
	for issuer, args := range map[string][]string{"": nil, "https://auth.example.com": {"--set", "agents.tokenIssuer=https://auth.example.com"}} {
		d := render(t, append([]string{"--set", "protection.enabled=true"}, args...)...)
		p := get(t, find(t, d, "AgentgatewayPolicy", "ambit-mcp-guard"), "spec", "backend", "mcp", "guardrails", "processors").([]any)[0]
		if got := get(t, p, "remote", "metadata", "person"); got != PersonAttr(issuer) {
			t.Errorf("issuer %q: person = %v, want %s", issuer, got, PersonAttr(issuer))
		}
		if got := get(t, p, "remote", "metadata", "subject"); got != Principal(false) {
			t.Errorf("issuer %q: subject = %v, want %s", issuer, got, Principal(false))
		}
	}
}

// #203: the guard's compression records name the caller with the access log's own expressions, and carry the call
// ID the access log writes, so the two records of one call agree. compressionAudit.caller false drops the caller only.
func TestGuardRecordsUseTheAccessLogExpressions(t *testing.T) {
	meta := func(d []doc) map[string]any {
		g := find(t, d, "AgentgatewayPolicy", "ambit-mcp-guard")
		ps := get(t, g, "spec", "backend", "mcp", "guardrails", "processors").([]any)
		if len(ps) != 1 {
			t.Fatalf("%d guard processors", len(ps))
		}
		return get(t, ps[0], "remote", "metadata").(map[string]any)
	}
	d := render(t, "--set", "protection.enabled=true")
	m := meta(d)
	for key, attribute := range map[string]string{"recordEmail": "jwt.email", "keyId": "ambit.key_id", "callId": "ambit.call_id"} {
		if want := attr(t, d, attribute); m[key] != want {
			t.Errorf("guard %s = %v, want the access log's %s: %s", key, m[key], attribute, want)
		}
	}
	if m["tool"] != `has(mcpGuardrails.tool) ? mcpGuardrails.tool : ""` {
		t.Errorf("guard tool = %v", m["tool"])
	}
	m = meta(render(t, "--set", "protection.enabled=true", "--set", "protection.compressionAudit.caller=false"))
	if _, ok := m["recordEmail"]; ok || m["keyId"] != nil || m["callId"] == nil || m["email"] == nil {
		t.Errorf("caller false: %v", m)
	}
}

// A model route and the MCP backend belong to their own route only.
func TestRoutesAreExclusive(t *testing.T) {
	for _, d := range render(t) {
		if d["kind"] != "HTTPRoute" {
			continue
		}
		name := get(t, d, "metadata", "name")
		for _, r := range get(t, d, "spec", "rules").([]any) {
			refs, _ := get(t, r, "backendRefs").([]any)
			for _, b := range refs {
				bm := b.(map[string]any)
				if bm["kind"] == "AgentgatewayModel" && name != "ambit-llm" {
					t.Errorf("route %v references AgentgatewayModel", name)
				}
				if bm["name"] == "ambit-mcp" && name != "ambit-mcp" {
					t.Errorf("route %v references ambit-mcp", name)
				}
			}
		}
	}
}

// With TLS on, plain HTTP on every enabled Ambit host redirects to HTTPS.
func TestHTTPSRedirectListsEnabledHosts(t *testing.T) {
	hosts := func(args ...string) []any {
		d := find(t, render(t, append([]string{"--set", "gateway.tls.enabled=true", "--set", "gateway.tls.certificateSecret=tls"}, args...)...), "HTTPRoute", "ambit-https-redirect")
		return get(t, d, "spec", "hostnames").([]any)
	}
	if h := hosts("--set", "mcp.enabled=true", "--set", "mcp.host=mcp.example.com"); !contains(h, "mcp.example.com") {
		t.Errorf("mcp on: redirect hosts %v lack the MCP host", h)
	}
	if h := hosts("--set", "mcp.enabled=false", "--set", "mcp.host=mcp.example.com"); contains(h, "mcp.example.com") {
		t.Errorf("mcp off: redirect hosts %v list the MCP host", h)
	}
}

// The console may create Models only in Direct mode; in GitOps mode a Model changes only through a pull request.
func TestConsoleCreatesModelsOnlyInDirectMode(t *testing.T) {
	creates := func(docs []doc) bool {
		for _, r := range get(t, find(t, docs, "Role", "ambit-console"), "rules").([]any) {
			if contains(get(t, r, "resources"), "models") && contains(get(t, r, "verbs"), "create") {
				return true
			}
		}
		return false
	}
	if !creates(render(t, "--set", "gitops.enabled=false")) {
		t.Error("Direct mode: the console cannot create Models")
	}
	gitops := render(t, "--set", "gitops.enabled=true", "--set", "gitops.repository=acme/cfg", "--set", "gitops.github.appID=1")
	if creates(gitops) {
		t.Error("GitOps mode: the console can create Models")
	}
}

// Agents (docs/agents.md): the audit attributes and the source-range rule are the Go fragments, with and without an
// agent token issuer; only the MCP route has the source-range rule, and only with keys on.
func TestChartAgentFragments(t *testing.T) {
	for _, issuer := range []string{"", "https://auth.example.com"} {
		docs := render(t, "--set", "agents.tokenIssuer="+issuer)
		for name, want := range map[string]string{
			"ambit.agent":                AgentAttr("agent", "ambit_agent", issuer),
			"ambit.agent_mode":           AgentAttr("agentMode", "ambit_agent_mode", issuer),
			"ambit.agent_owner_at_issue": AgentAttr("agentOwnerAtIssue", "ambit_agent_owner_at_issue", issuer),
			"ambit.platform_declared":    AgentAttr("platformDeclared", "ambit_platform_declared", issuer),
			"ambit.grant_id":             AgentAttr("", "ambit_grant", issuer),
			"ambit.token_issuer":         TokenIssuer,
			"ambit.person":               AccessLogPersonAttr(issuer),
		} {
			if got := attr(t, docs, name); got != want {
				t.Errorf("issuer %q: %s = %s, want %s", issuer, name, got, want)
			}
		}
		// ambit.ingress is written only with the public front door (frontDoor.enabled): the private Gateway then says "private"
		for _, n := range []string{"ambit.ingress"} {
			var spec doc
			_ = yaml.Unmarshal([]byte(get(t, find(t, docs, "ConfigMap", "ambit-access-log-base"), "data", "spec.yaml").(string)), &spec)
			for _, a := range get(t, spec, "frontend", "accessLog", "attributes", "add").([]any) {
				if get(t, a, "name") == n {
					t.Errorf("%s is written without the front door", n)
				}
			}
		}
		// the MCP policy must carry the same issuer in its scope clause only through the controller flag
		args := get(t, find(t, docs, "Deployment", "ambit-controller"), "spec", "template", "spec", "containers").([]any)[0].(doc)["command"]
		if has := contains(args, "--agent-token-issuer="+issuer); has != (issuer != "") {
			t.Errorf("issuer %q: controller flag present = %v", issuer, has)
		}
	}
	for _, keys := range []bool{true, false} {
		docs := render(t, "--set", "apiKeys.enabled="+strconv.FormatBool(keys))
		mcp := get(t, find(t, docs, "AgentgatewayPolicy", "ambit-mcp-auth"), "spec", "traffic", "authorization", "policy", "matchExpressions")
		llm := get(t, find(t, docs, "AgentgatewayPolicy", "ambit-llm-auth"), "spec", "traffic", "authorization", "policy", "matchExpressions")
		if contains(mcp, SourceRanges) != keys {
			t.Errorf("apiKeys=%v: MCP matchExpressions %v", keys, mcp)
		}
		if contains(llm, SourceRanges) {
			t.Errorf("apiKeys=%v: the LLM policy has the source-range rule: %v", keys, llm)
		}
	}
}
