package controller

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// The reason of a refusal (#564). One generic 403 covers a dozen causes; ambit.refusal names the first that applies. The
// gateway evaluates it for each record, from the same expressions the policies use, so there is no second copy of the rules
// to drift. It is empty for a request nobody refused, and never holds more than the code: no key, token, name or text of
// the request.
//
// Codes, in the order they are told (a request that breaks several rules gets the first):
//
//	invalid-key      a key was presented that is unknown, deleted, revoked or expired
//	no-credentials   no key, and no valid token (a token without a usable email counts as none)
//	offboarded       the person was deactivated (ambit-offboarded)
//	address-held     the address waits for an admin's decision (ambit-offboarded, key held)
//	agent-stopped    the agent or grant is on the stop list
//	source-range     the agent key may not be used from this address
//	mcp-version      the request declares an MCP version the gateway does not speak (charts/ambit/templates/mcp.yaml)
//	event-stream     the request asks for an open event stream (GET, or subscriptions/listen), which the gateway does not offer
//	unknown-name     the server or tool name does not resolve, and the call is refused like a denied tool
//	agent-scope      the agent's credential does not list the server or tool
//	console-test     a console test key outside its one target
//	no-rule          no AccessRule lets the person use the model, server or tool
//	unpriced-model   the model has no price and the person's group has a dollar limit
//	denied           the gateway refused it (401 or 403) and none of the above explains it
const (
	RefusalAttr = "ambit.refusal"
	// refusalMaxChars is how long the expression may be: agentgateway's CRD allows 16384 characters.
	refusalMaxChars = 15000
)

// RefusalCodes are the codes of ambit.refusal: the Audit filter takes one of them.
var RefusalCodes = []string{"invalid-key", "no-credentials", "offboarded", "address-held", "agent-stopped", "source-range", "mcp-version", "event-stream", "unknown-name", "agent-scope", "console-test", "no-rule", "unpriced-model", "denied"}

// RefusalHosts are the host names whose 401 and 403 answers are the gateway's own refusals: the LLM host, the MCP host and
// the front door's. The console, its sign-in and the test identity provider share the Gateway and answer 401 and 403 too;
// those are not gateway refusals. The chart writes them into ambit-access-log-base (keys llmHost, mcpHost, publicHost).
type RefusalHosts struct {
	LLM, MCP, Public string
	// ServicesOff: serviceAccounts.enabled is false, so the gateways refuse the key of a service account although it is valid.
	ServicesOff bool
}

// ReadRefusalHosts reads the hosts from the base ConfigMap of the access log.
func ReadRefusalHosts(base *corev1.ConfigMap) RefusalHosts {
	return RefusalHosts{LLM: base.Data["llmHost"], MCP: base.Data["mcpHost"], Public: base.Data["publicHost"], ServicesOff: base.Data["serviceAccountsOff"] == "true"}
}

// Stopped is the stop list as names: the agents and OAuth grants that are stopped.
type Stopped struct{ Agents, Grants []string }

// StoppedOf reads the stop list's names.
func StoppedOf(l StopList) Stopped {
	var s Stopped
	for _, e := range l.Entries {
		switch e.Kind {
		case "agent":
			s.Agents = append(s.Agents, e.Name)
		case "grant":
			s.Grants = append(s.Grants, e.Name)
		}
	}
	sort.Strings(s.Agents)
	sort.Strings(s.Grants)
	s.Agents, s.Grants = slices.Compact(s.Agents), slices.Compact(s.Grants)
	return s
}

// RefusalInput is everything the refusal expression is made of.
type RefusalInput struct {
	Hosts RefusalHosts
	// Public: the front door's Gateway (the public MCP backend, no LLM route, never audit-only mode).
	Public bool
	// Enforce is false in audit-only mode: no AccessRule refuses then, so no-rule is not told (ambit.wouldRefuse says it).
	Enforce bool
	// Issuer is the issuer whose tokens may carry agent claims (the stop list reads it).
	Issuer string
	// MCP: the access policy's expression as the controller wrote it (clauses && scope), and its scope clause.
	MCPExpr, MCPScope string
	// Unpriced: the models a dollar limit refuses (their spec.model, their access expression, the groups of the limit).
	Unpriced []UnpricedModel
	// Offboarded (canonical emails) and Stopped are read when the expression is made: they change without a rules change.
	Offboarded []string
	Held       []string // addresses on hold: refused like the offboarded ones, with their own reason
	Stopped    Stopped
}

// UnpricedModel is one model that RefuseUnpriced refuses to members of Groups.
type UnpricedModel struct {
	Spec   string // spec.model, as the gateway matches llm.requestModel
	Access string // who may use the model (CEL): a person without access gets no-rule, not unpriced-model
	Groups []string
}

// RefusalInputOf is the part of the input that comes from the compiled objects (res is the enforce compile, after
// RefuseUnpriced and before audit-only mode relaxes the rules). The lists that change on their own are added by the caller.
func RefusalInputOf(res Result, refused map[string][]string, hosts RefusalHosts, public, enforce bool) RefusalInput {
	in := RefusalInput{Hosts: hosts, Public: public, Enforce: enforce, Issuer: AgentTokenIssuer, MCPScope: agentScope()}
	name := MCPBackendName + "-access"
	if public {
		name, in.MCPScope = PublicMCPBackendName+"-access", publicAgentScope()
	}
	seen := map[string]bool{}
	for _, o := range res.Objects {
		switch {
		case o.GetKind() == "AgentgatewayPolicy" && o.GetName() == name:
			if e, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions"); len(e) == 1 {
				in.MCPExpr = e[0]
			}
		case !public && o.GetKind() == "AgentgatewayModel" && o.GetLabels()[RouterLabel] == "" && len(refused[modelOf(o)]) > 0:
			spec, _, _ := unstructured.NestedString(o.Object, "spec", "match", "model")
			if spec == "" || seen[spec] {
				continue
			}
			seen[spec] = true
			in.Unpriced = append(in.Unpriced, UnpricedModel{Spec: spec, Access: CEL(res.Access[modelOf(o)]), Groups: refused[modelOf(o)]})
		}
	}
	slices.SortFunc(in.Unpriced, func(a, b UnpricedModel) int { return strings.Compare(a.Spec, b.Spec) })
	return in
}

func hostIs(h string) string {
	if h == "" {
		return "false"
	}
	// destination.hostname is the host name that agentgateway looked the route up with: lower case, no port, no trailing dot, no user
	// information. So "LLM.example.com", "llm.example.com:8080" and "llm.example.com." are one host here, and "llm.example.com.internal"
	// is another. Without the name (has() is false) nothing matches.
	return "(has(destination.hostname) && destination.hostname == " + strconv.Quote(strings.ToLower(h)) + ")"
}

// mcpClauses is the rules part of an MCP access expression, "(<clauses>) && (<scope>)": the clauses alone.
func mcpClauses(expr, scope string) (string, bool) {
	tail := ") && (" + scope + ")"
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, tail) {
		return strings.TrimSuffix(strings.TrimPrefix(expr, "("), tail), true
	}
	if expr == "false" {
		return "false", true
	}
	return "", false
}

// unknownNameError matches agentgateway v1.8.1's name-resolution errors only: the exact message prefix (the
// MCP error wrapping UpstreamError::InvalidRequest from parse_resource_name, through Error::SendError on older
// protocol versions and Error::InvalidParams on 2026-07-28). Anchored at the start of the message because other
// errors echo caller text (an unsupported MCP protocol version, for example), and must neither be rewritten nor
// audited as unknown-name.
const unknownNameError = `(proxy.error.message == "mcp: failed to send message: invalid request: invalid resource name" || ` +
	`proxy.error.message.startsWith("mcp: failed to send message: invalid request: unknown service ") || ` +
	`proxy.error.message == "mcp: invalid request parameters: invalid resource name" || ` +
	`proxy.error.message.startsWith("mcp: invalid request parameters: unknown service "))`

type refusalTerm struct{ cond, code string }

// RefusalExpr is the expression of ambit.refusal, or "" when this Gateway has no host to speak for. left names what was left
// out because the expression would not fit one field.
func RefusalExpr(in RefusalInput) (expr string, left []string) {
	for level := 0; level <= 3; level++ {
		expr, left = refusalExpr(in, level)
		if len(expr) <= refusalMaxChars {
			return expr, left
		}
	}
	return expr, left
}

// refusalExpr: level 1 leaves out the MCP rules (no-rule for a tool), level 2 also the lists of offboarded people and stopped
// agents, level 3 also the unpriced models. What is left out is named in left; the residual is then "denied" for it, never a
// wrong reason.
func refusalExpr(in RefusalInput, level int) (string, []string) {
	var left []string
	listsLeft := false // a list of people or agents, or the unpriced models, is not in the expression, so "no-rule" could be one of them
	llm, mcp := hostIs(in.Hosts.LLM), hostIs(in.Hosts.MCP)
	if in.Public {
		llm, mcp = "false", hostIs(in.Hosts.Public)
	}
	if llm == "false" && mcp == "false" {
		return "", nil
	}
	gw := "(" + llm + " || " + mcp + ")"
	refused := "response.code in [401, 403]"
	hot := refused + " && " + gw
	var terms []refusalTerm
	add := func(cond, code string) { terms = append(terms, refusalTerm{cond, code}) }

	add(hot+" && ("+identity.PresentedKey+") && !("+identity.ValidKey+")", "invalid-key")
	// The LLM route removes the key headers after authentication, so a verified key counts as credentials whatever the headers say.
	add(hot+" && !("+identity.PresentedKey+") && !has(apiKey.keyId) && !("+identity.JWTGate(RequireEmail)+")", "no-credentials")
	if len(in.Offboarded) > 0 {
		if level < 2 {
			add(hot+" && "+principal()+" in ["+quoted(in.Offboarded)+"]", "offboarded")
		} else {
			left, listsLeft = append(left, "offboarded"), true
		}
	}
	if len(in.Held) > 0 {
		if level < 2 {
			add(hot+" && "+principal()+" in ["+quoted(in.Held)+"]", "address-held")
		} else {
			left, listsLeft = append(left, "address-held"), true
		}
	}
	if st := identity.StopList(in.Stopped.Agents, in.Stopped.Grants, in.Issuer); st != "true" {
		if level < 2 {
			add(hot+" && !("+st+")", "agent-stopped")
		} else {
			left, listsLeft = append(left, "agent-stopped"), true
		}
	}
	add(refused+" && "+mcp+" && !("+identity.SourceRanges+")", "source-range")
	// The chart's policy ambit-mcp-version answers these itself and names the reason in a header of its answer. Only an answer
	// of the chart's policy counts: it has no proxy.error, and an error answer of an MCP server has one.
	for _, code := range []string{"mcp-version", "event-stream"} {
		add("response.code in [400, 405] && "+mcp+` && !(proxy != null && has(proxy.error) && proxy.error != null) && "x-ambit-refusal" in response.headers && response.headers["x-ambit-refusal"] == `+strconv.Quote(code), code)
	}
	if in.Hosts.ServicesOff {
		// A valid key of a service account is refused because service accounts are off: not an AccessRule decision.
		add(hot+" && ("+identity.ValidKey+") && apiKey.email.endsWith("+strconv.Quote(identity.ServiceDomain)+")", "denied")
	}
	// An MCP call the access policy refuses is a JSON-RPC error with no 401 or 403: the expression decides, not the status.
	// Unknown names are refused in every mode (also audit-only): the guard marks an unknown tool, and the gateway's error
	// for a name that does not resolve is rewritten by the chart's response transformation to the denied-tool answer.
	add(mcp+" && mcp != null && has(mcp.tool) && mcpGuardrails != null && has(mcpGuardrails.unknownTool) && mcpGuardrails.unknownTool != \"rule\"", "unknown-name")
	add(mcp+" && metadata != null && has(metadata.ambit_unknown_id) && proxy != null && has(proxy.error) && proxy.error != null && "+
		unknownNameError, "unknown-name")
	add(mcp+" && mcp != null && has(mcp.tool) && !("+in.MCPScope+")", "agent-scope")
	add(mcp+" && mcp != null && has(mcp.tool) && !("+identity.ConsoleTestMCPScope+")", "console-test")
	// A pin failure deferred for a caller whom no AccessRule allows is a real tool refused with no-rule, also in
	// audit-only mode (the guard's deferral and the mandatory Require clause refuse it there too).
	add(mcp+" && mcp != null && has(mcp.tool) && mcpGuardrails != null && has(mcpGuardrails.unknownTool) && mcpGuardrails.unknownTool == \"rule\"", "no-rule")
	if in.Enforce {
		if clauses, ok := mcpClauses(in.MCPExpr, in.MCPScope); ok && level < 1 {
			add(mcp+" && mcp != null && has(mcp.tool) && !("+clauses+")", "no-rule")
		} else if in.MCPExpr != "" {
			left = append(left, "no-rule (tool)")
		}
	}
	if llm != "false" {
		// Only the gateway's own refusal (llm has no requestModel): a provider's 401 or 403 on a test call is the provider's.
		add(refused+" && "+llm+" && !has(llm.requestModel) && ("+identity.ValidKey+") && has(apiKey.consoleTest)", "console-test")
		if level >= 3 {
			if len(in.Unpriced) > 0 {
				left, listsLeft = append(left, "unpriced-model"), true
			}
		} else {
			for _, m := range in.Unpriced {
				groups := principalGroups + ".exists(g, g in [" + quoted(m.Groups) + "])"
				add(refused+" && "+llm+" && has(metadata.ambit_requested_model) && metadata.ambit_requested_model == "+strconv.Quote(m.Spec)+" && ("+m.Access+") && "+groups, "unpriced-model")
			}
		}
	}
	residual := `"denied"`
	if llm != "false" {
		// After every other reason, a model request the gateway refused before the model is bound (llm has no requestModel: the
		// gateway answered itself, with a 403) is one no AccessRule allows. No reason for a request the prompt guard rejected (a 403
		// of its own, after authorization: Audit shows it by its own mark) nor for an answer of the model provider (a 401 or 403 of
		// its own, with the model bound): it stays a provider error.
		inner := `"denied"`
		if in.Enforce && !listsLeft {
			inner = `(response.code == 403 ? "no-rule" : "denied")` // the gateway's own answer to a model no rule grants is a 403
		}
		residual = `(` + llm + ` ? ((guardrails != null && guardrails.exists(g, g.action == "reject")) || has(llm.requestModel) ? "" : ` + inner + `) : "denied")`
	}
	out := `(` + refused + ` && ` + gw + `) ? ` + residual + ` : ""`
	if len(terms) > 0 {
		// A cheap shell first: most records are no refusal and skip every term.
		var b strings.Builder
		for _, t := range terms {
			fmt.Fprintf(&b, "(%s) ? %s : ", t.cond, strconv.Quote(t.code))
		}
		out = b.String() + out
	}
	return out, left
}

// RefusalFields is the access-log field of the refusal reason, or none when the Gateway has no host to speak for.
func RefusalFields(in RefusalInput) []any {
	expr, _ := RefusalExpr(in)
	if expr == "" {
		return nil
	}
	return []any{map[string]any{"name": RefusalAttr, "expression": expr}}
}

// refusalLists are the two lists that change on their own, without a rules change.
type refusalLists struct {
	offboarded []string
	held       []string
	stopped    Stopped
}

func (a refusalLists) equal(b refusalLists) bool {
	return slices.Equal(a.offboarded, b.offboarded) && slices.Equal(a.held, b.held) && slices.Equal(a.stopped.Agents, b.stopped.Agents) && slices.Equal(a.stopped.Grants, b.stopped.Grants)
}

// refusalStatic is what the refusal fields are made of besides the lists: set by every pass, from the rules of that pass.
type refusalStatic struct {
	private, public RefusalInput
	limits          []any
}

// refusalLists reads the offboarded people and the stopped agents as they are now. A list that is not there is an empty list.
func (r *Reconciler) refusalLists(ctx context.Context) (refusalLists, error) {
	var l refusalLists
	var off corev1.ConfigMap
	switch err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: OffboardedConfigMap}, &off); {
	case err == nil:
		l.offboarded, _ = OffboardedEmails(&off)
		l.held, _ = HeldEmails(&off)
	case !apierrors.IsNotFound(err):
		return l, err
	}
	var stops corev1.ConfigMap
	switch err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: StopsConfigMap}, &stops); {
	case err == nil:
		list, perr := ParseStopList(&stops)
		if perr != nil { // the stop policies stay in force (StopReconciler); the reason cannot name the agent
			log.FromContext(ctx).Error(perr, "the stop list is unreadable: refusals of a stopped agent are recorded as denied")
		}
		l.stopped = StoppedOf(list)
	case !apierrors.IsNotFound(err):
		return l, err
	}
	return l, nil
}

// refusalFields are the access-log fields of the refusal reasons for the private Gateway and for the front door's: the
// refusal attribute of each, and with Budgets the two attributes of the limit that refused (private only).
func (r *Reconciler) refusalFields(base *corev1.ConfigMap, l refusalLists) (private, public []any) {
	s := r.refusal
	if s == nil {
		return nil, nil
	}
	hosts := ReadRefusalHosts(base)
	in, pub := s.private, s.public
	in.Hosts, pub.Hosts = hosts, hosts
	in.Offboarded, pub.Offboarded = l.offboarded, l.offboarded
	in.Held, pub.Held = l.held, l.held
	in.Stopped, pub.Stopped = l.stopped, l.stopped
	private = append(RefusalFields(in), s.limits...)
	public = RefusalFields(pub)
	return private, public
}
