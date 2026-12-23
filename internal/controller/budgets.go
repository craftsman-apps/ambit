package controller

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// Budgets become one shared rate limit on the LLM route: the gateway sends each request's group
// and user to envoy's ratelimit service, which counts in Valkey, so every replica sees the same count.
// Requests and estimated dollars both use `unit: Tokens` descriptors whose cost is added after the
// answer (agentgateway v1.5.0): 1 per request, and dollars in units of $0.00001 (pricing.UnitsPerDollar).

const (
	RateLimitDomain    = "ambit-llm"
	RateLimitConfigMap = "ambit-ratelimit-config"
	BudgetPolicyName   = "ambit-llm-budgets"
)

// RateLimit is where the ratelimit service runs and what happens when it is down.
type RateLimit struct {
	Service     string // e.g. ambit-ratelimit; empty turns budgets off
	Port        int64
	FailureMode string // FailOpen or FailClosed
}

// member is the group's name for members and "" for everyone else; "" matches no limit, so
// non-members are not counted against this group.
func member(group string) string {
	q := strconv.Quote(group)
	return principalGroups + ".exists(g, g == " + q + ") ? " + q + ` : ""`
}

// spendUser names the person a dollar cap charges: the request's principal (a key's owner, or the JWT's email,
// or its subject when emails are not required). It must not fail: a failing expression would make agentgateway
// skip both the check and the charge.
func spendUser() string { return principal() }

// afterAnswer is a request-limit descriptor: checked after the model's authorization and counted after the answer.
func afterAnswer(entries []any) map[string]any {
	return map[string]any{"unit": "Tokens", "cost": "1", "entries": entries}
}

// minutePaths are the LLM requests a per-minute limit counts: the ones the gateway parses, not /v1/models.
const minutePaths = `request.path in ["/v1/chat/completions", "/v1/messages", "/v1/responses", "/v1/embeddings"]`

// perMinute compiles a Budget's per-minute limits (issue #85): the ratelimit service's descriptor tree (keys rpm_group
// and rpm_user, so the counters are not the daily ones) and the gateway's descriptors. Unlike the daily request
// limits they count a request when it arrives (unit Requests, checked and counted with the route policies), refused
// ones included, so requests sent at once cannot all pass before any is counted. The limit is the Budget's number:
// the ratelimit service refuses when the count would exceed it. A non-member or another path gets the value "",
// which no config descriptor matches: neither counted against the group nor refused. No expression may fail: a
// failing entry drops the whole descriptor, and the limit with it.
func perMinute(b v1.Budget) (map[string]any, []any) {
	g := b.Spec.Group
	d := map[string]any{"key": "rpm_group", "value": g}
	group := map[string]any{"name": "rpm_group", "expression": minutePaths + " ? (" + member(g) + `) : ""`}
	var gw []any
	if n := b.Spec.GroupRequestsPerMinute; n != nil {
		d["rate_limit"] = map[string]any{"unit": "minute", "requests_per_unit": *n}
		gw = append(gw, map[string]any{"unit": "Requests", "entries": []any{group}})
	}
	if n := b.Spec.UserRequestsPerMinute; n != nil {
		d["descriptors"] = []any{map[string]any{"key": "rpm_user", "rate_limit": map[string]any{"unit": "minute", "requests_per_unit": *n}}}
		gw = append(gw, map[string]any{"unit": "Requests", "entries": []any{group, map[string]any{"name": "rpm_user", "expression": principal()}}})
	}
	return d, gw
}

// EffectiveBudgets returns the Budget that governs each group: the first by name. The reconciler reports
// the others as DuplicateGroup.
func EffectiveBudgets(budgets []v1.Budget) []v1.Budget {
	sorted := append([]v1.Budget(nil), budgets...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Spec.Group < sorted[j].Spec.Group })
	var out []v1.Budget
	seen := map[string]bool{}
	for _, b := range sorted {
		if !seen[b.Spec.Group] {
			seen[b.Spec.Group] = true
			out = append(out, b)
		}
	}
	return out
}

// DollarGroups lists the groups whose effective Budget has a dollar limit, sorted.
func DollarGroups(budgets []v1.Budget) []string {
	var out []string
	for _, b := range EffectiveBudgets(budgets) {
		if b.Spec.GroupDollarsPerDay != "" || b.Spec.UserDollarsPerDay != "" {
			out = append(out, b.Spec.Group)
		}
	}
	return out
}

// costCEL is the cost of one answer in units: the input tokens at their price (cache reads and cache writes at their
// own prices, when the Model has them) plus the output tokens at theirs, rounded up. Integer arithmetic keeps it exact
// (in floating point, 2 x 0.1 + 7 x 0.4 rounded up to 4 units, not 3): prices are in micros (pricing.Micros), and
// units = (tokens x micros) / 10^7, rounded up. A model missing from the map makes the expression fail, and agentgateway
// then skips the charge; refusing unpriced models (unpriced.go) keeps that from happening for capped groups.
//
// The policy's cost field takes at most 16384 characters, so each model appears once, as [input, output], with [cache read,
// cache write] added only when it has a cache price. CEL has no "let": [x].map(v, ...)[0] names a value.
//
// A streamed answer is charged from its counts when the gateway has both and a finish reason. Without one of them (c) it is
// charged an estimate: the input from the request's length, the output from the request's maximum. The gateway makes that
// charge on the stream path, which has no response.code; a refused or failed request has one and is not charged.
func costCEL(prices map[string]v1.ModelPrice) string {
	names := make([]string, 0, len(prices))
	for n := range prices {
		names = append(names, n)
	}
	sort.Strings(names)
	entries := make([]string, 0, len(names))
	for _, n := range names {
		p := prices[n]
		in, _ := pricing.Micros(p.InputPerMillionTokens) // CRD pattern guarantees at most 6 decimals
		out, _ := pricing.Micros(p.OutputPerMillionTokens)
		if p.CachedInputPerMillionTokens == "" && p.CacheWriteInputPerMillionTokens == "" {
			entries = append(entries, fmt.Sprintf("%s: [%du, %du]", strconv.Quote(n), in, out))
			continue
		}
		read, write := in, in
		if p.CachedInputPerMillionTokens != "" {
			read, _ = pricing.Micros(p.CachedInputPerMillionTokens)
		}
		if p.CacheWriteInputPerMillionTokens != "" {
			write, _ = pricing.Micros(p.CacheWriteInputPerMillionTokens)
		}
		entries = append(entries, fmt.Sprintf("%s: [%du, %du, %du, %du]", strconv.Quote(n), in, out, read, write))
	}
	// Reads and writes are parts of llm.inputTokens (for every provider); neither is cut below zero.
	return let("p", "{"+strings.Join(entries, ", ")+"}[llm.requestModel]", let("c", cutAnswer,
		let("i", "c && !("+hasInput+") ? "+inputEstimate+" : uint(llm.inputTokens)",
			let("r", "has(llm.cachedInputTokens) ? math.least(uint(llm.cachedInputTokens), i) : 0u",
				let("w", "has(llm.cacheCreationInputTokens) ? math.least(uint(llm.cacheCreationInputTokens), i - r) : 0u",
					let("o", "c ? math.greatest(has(llm.outputTokens) ? uint(llm.outputTokens) : 0u, "+outputEstimate+") : uint(llm.outputTokens)",
						"((i - r - w) * p[0] + r * p[size(p) > 2 ? 2 : 0] + w * p[size(p) > 2 ? 3 : 0] + o * p[1] + 9999999u) / 10000000u"))))))
}

// ContentLengthKey is the request metadata in which the chart's PreRouting transformation (llm.yaml) keeps the client's
// Content-Length, empty when the request has a Content-Encoding. The model router rewrites bodies and drops the header, so
// it is read before that. A client cannot set metadata.
const ContentLengthKey = "ambit_content_length"

// The parts of the estimate. None of them may fail: a failing cost expression charges nothing. No part reads the request
// body: the gateway would keep it for the whole answer and show it in its debug trace. What they need from the body, the
// LLM route keeps as request metadata (llm.yaml).
const (
	// hasInput: a provider sent an input count. 0 is not one (a usage object without counts reads as 0): every call has input.
	hasInput  = "has(llm.inputTokens) && uint(llm.inputTokens) > 0u"
	cutAnswer = "llm.streaming && !has(response.code) && !(" + hasInput + " && has(llm.outputTokens) && has(llm.finishReasons))"

	// Four bytes a token. Without a usable length, 131072 tokens; also at least that for a request that refers to stored
	// input, a file or an address. At most 1048576, about the largest context of a model, which keeps tokens x price inside
	// 64 bits.
	inputEstimate = "math.greatest((has(metadata." + ContentLengthKey + ") && string(metadata." + ContentLengthKey +
		`).matches("^[0-9]{1,18}$") ? math.least(uint(metadata.` + ContentLengthKey + `) / 4u, 1048576u) : 131072u), ` +
		`has(metadata.ambit_stored_input) && string(metadata.ambit_stored_input) == "1" ? 131072u : 0u)`
)

// wholeNumber is CEL for: the value of x when it is a positive whole number, at most 131072; else fallback.
func wholeNumber(x, fallback string) string {
	return "(has(" + x + ") && string(" + x + `).matches("^[1-9][0-9]{0,17}$") ? math.least(uint(` + x + `), 131072u) : ` + fallback + ")"
}

// outputEstimate is n times the larger of the request's two maximum fields (llm.params has one of them; 8192 when there is
// none), at most 8192. An answer that reached its maximum has that length, though the gateway may have no counts for it
// (a Responses stream that ends with response.incomplete): then at most 131072.
var outputEstimate = "[math.greatest(" + wholeNumber("llm.params.max_tokens", "0u") + ", " + wholeNumber("metadata.ambit_max_tokens", "0u") + ")]" +
	".map(g, math.least((g > 0u ? g : 8192u) * " + wholeNumber("metadata.ambit_n", "1u") + ", " +
	`(has(llm.finishReasons) && llm.finishReasons.exists(f, f in ["length", "max_output_tokens"]) ? 131072u : 8192u)))[0]`

// let is CEL for: expr, with name standing for value.
func let(name, value, expr string) string {
	return "[" + value + "].map(" + name + ", " + expr + ")[0]"
}

// maxGatewayDescriptors is the most descriptors one AgentgatewayPolicy's rate limit takes (agentgateway CRD, maxItems).
const maxGatewayDescriptors = 16

// UsagePolicyName is the policy 0.3.x generated to turn usage reporting on in streams of dollar-capped groups.
// agentgateway v1.7.0 does that for every stream, so the reconciler deletes it (issue #261).
const UsagePolicyName = "ambit-llm-usage"

// compileBudgets returns the ratelimit service's config (YAML) and the gateway policy, or a nil
// policy when there are no budgets.
//
// One AgentgatewayPolicy takes at most maxGatewayDescriptors rate-limit descriptors. The Budgets are taken in the order they were
// created (oldest first, then by name), each whole or not at all, so that a new Budget never takes the limit of an older one. A
// Budget that does not fit is not enforced: its name is in the third result (the reconciler shows it on the Budget, and the
// console in its list of what needs attention). The Budgets after it that still fit are enforced.
func compileBudgets(budgets []v1.Budget, prices map[string]v1.ModelPrice, ns string, rl RateLimit, llmRoute string) (string, *unstructured.Unstructured, []string) {
	cost := costCEL(prices)
	type parts struct{ cfg, gw []any }
	eff := EffectiveBudgets(budgets)
	byName := map[string]parts{}
	for _, b := range eff {
		c, g := budgetDescriptors(b, cost)
		byName[b.Name] = parts{c, g}
	}
	oldestFirst := append([]v1.Budget(nil), eff...)
	sort.SliceStable(oldestFirst, func(i, j int) bool {
		a, b := oldestFirst[i], oldestFirst[j]
		if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return a.CreationTimestamp.Before(&b.CreationTimestamp)
		}
		return a.Name < b.Name
	})
	left, used := map[string]bool{}, 0
	for _, b := range oldestFirst {
		if used+len(byName[b.Name].gw) > maxGatewayDescriptors {
			left[b.Name] = true
		} else {
			used += len(byName[b.Name].gw)
		}
	}
	var cfgDescriptors, gwDescriptors []any
	var notEnforced []string
	for _, b := range eff { // in the order of the groups, as the policy has always been written
		if left[b.Name] {
			notEnforced = append(notEnforced, b.Name)
			continue
		}
		cfgDescriptors = append(cfgDescriptors, byName[b.Name].cfg...)
		gwDescriptors = append(gwDescriptors, byName[b.Name].gw...)
	}
	cfg := map[string]any{"domain": RateLimitDomain, "descriptors": cfgDescriptors}
	if cfgDescriptors == nil {
		cfg["descriptors"] = []any{}
	}
	out, _ := yaml.Marshal(cfg)
	if len(gwDescriptors) == 0 {
		return string(out), nil, notEnforced
	}
	traffic := map[string]any{"rateLimit": map[string]any{"global": map[string]any{
		"domain":      RateLimitDomain,
		"backendRef":  map[string]any{"name": rl.Service, "port": rl.Port},
		"failureMode": rl.FailureMode,
		"descriptors": gwDescriptors,
	}}}
	p := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", BudgetPolicyName, ns, map[string]any{
		"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": llmRoute}},
		"traffic":    traffic,
	})
	return string(out), p, notEnforced
}

// budgetDescriptors compiles one Budget into the ratelimit service's descriptors and the gateway's.
func budgetDescriptors(b v1.Budget, cost string) (cfgDescriptors, gwDescriptors []any) {
	g := b.Spec.Group
	// Request limits are counted like dollars (unit Tokens, cost 1): checked after the model's authorization and
	// charged after the answer, so refused requests do not count. A "Requests" descriptor would be checked and
	// counted with the route policies, before the model's authorization (found 2026-10-13). The check adds
	// nothing and refuses only above the configured number, so that number is the Budget's minus one.
	// Embeddings too, since agentgateway v1.7.0 (issue #261).
	if b.Spec.GroupRequestsPerDay != nil || b.Spec.UserRequestsPerDay != nil {
		d := map[string]any{"key": "group", "value": g}
		if n := b.Spec.GroupRequestsPerDay; n != nil {
			d["rate_limit"] = map[string]any{"unit": "day", "requests_per_unit": *n - 1}
			entries := []any{map[string]any{"name": "group", "expression": member(g)}}
			gwDescriptors = append(gwDescriptors, afterAnswer(entries))
		}
		if n := b.Spec.UserRequestsPerDay; n != nil {
			d["descriptors"] = []any{map[string]any{"key": "user", "rate_limit": map[string]any{"unit": "day", "requests_per_unit": *n - 1}}}
			entries := []any{map[string]any{"name": "group", "expression": member(g)}, map[string]any{"name": "user", "expression": principal()}}
			gwDescriptors = append(gwDescriptors, afterAnswer(entries))
		}
		cfgDescriptors = append(cfgDescriptors, d)
	}
	if b.Spec.GroupRequestsPerMinute != nil || b.Spec.UserRequestsPerMinute != nil {
		cd, gd := perMinute(b)
		cfgDescriptors = append(cfgDescriptors, cd)
		gwDescriptors = append(gwDescriptors, gd...)
	}
	if b.Spec.GroupDollarsPerDay != "" || b.Spec.UserDollarsPerDay != "" {
		d := map[string]any{"key": "spend_group", "value": g}
		if u, err := pricing.Units(b.Spec.GroupDollarsPerDay); err == nil {
			d["rate_limit"] = map[string]any{"unit": "day", "requests_per_unit": u}
			gwDescriptors = append(gwDescriptors, map[string]any{"unit": "Tokens", "cost": cost,
				"entries": []any{map[string]any{"name": "spend_group", "expression": member(g)}}})
		}
		if u, err := pricing.Units(b.Spec.UserDollarsPerDay); err == nil {
			d["descriptors"] = []any{map[string]any{"key": "spend_user", "rate_limit": map[string]any{"unit": "day", "requests_per_unit": u}}}
			gwDescriptors = append(gwDescriptors, map[string]any{"unit": "Tokens", "cost": cost, "entries": []any{
				map[string]any{"name": "spend_group", "expression": member(g)},
				map[string]any{"name": "spend_user", "expression": spendUser()}}})
		}
		cfgDescriptors = append(cfgDescriptors, d)
	}
	return cfgDescriptors, gwDescriptors
}

func rateLimitConfigMap(ns, config string) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{"data": map[string]any{"config.yaml": config}}}
	o.SetAPIVersion("v1")
	o.SetKind("ConfigMap")
	o.SetName(RateLimitConfigMap)
	o.SetNamespace(ns)
	o.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
	return o
}
