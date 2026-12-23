package controller

import (
	"fmt"
	"github.com/craftsman-apps/ambit/internal/identity"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
)

var rl = RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"}

func budget(name, group string, groupN, userN *int64) v1.Budget {
	return v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.BudgetSpec{Group: group, GroupRequestsPerDay: groupN, UserRequestsPerDay: userN}}
}

func TestBudgetsCompileToSharedLimits(t *testing.T) {
	cfg, p, _ := compileBudgets([]v1.Budget{
		budget("ml", "ml-research", ptr.To[int64](1000), nil),
		budget("eng", "eng", ptr.To[int64](500), ptr.To[int64](50)),
	}, nil, "ambit-system", rl, "ambit-llm")
	want := `descriptors:
- descriptors:
  - key: user
    rate_limit:
      requests_per_unit: 49
      unit: day
  key: group
  rate_limit:
    requests_per_unit: 499
    unit: day
  value: eng
- key: group
  rate_limit:
    requests_per_unit: 999
    unit: day
  value: ml-research
domain: ambit-llm
`
	if cfg != want {
		t.Fatalf("ratelimit config:\n%s\nwant\n%s", cfg, want)
	}
	d, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(d) != 3 { // one per limit, counted after the answer
		t.Fatalf("gateway descriptors %v", d)
	}
	first := d[1].(map[string]any)["entries"].([]any)[0].(map[string]any)["expression"]
	if first != identity.PrincipalGroups+`.exists(g, g == "eng") ? "eng" : ""` {
		t.Fatalf("member expression %v", first)
	}
	if fm, _, _ := unstructured.NestedString(p.Object, "spec", "traffic", "rateLimit", "global", "failureMode"); fm != "FailOpen" {
		t.Fatalf("failureMode %s", fm)
	}
}

// Only requests the gateway let through count against a request limit. agentgateway checks a "Requests"
// descriptor (and adds 1) with the route policies, before the model's own authorization, so a request refused
// with 403 counted too (found 2026-10-13: 3 answers and 1 refusal showed "used 4"). A "Tokens" descriptor is
// checked after the model is chosen and authorized, and charged its cost (here 1) after the answer.
func TestRequestLimitsCountOnlyAnsweredRequests(t *testing.T) {
	cfg, p, _ := compileBudgets([]v1.Budget{budget("eng", "eng", ptr.To[int64](5), ptr.To[int64](3))}, nil, "ambit-system", rl, "ambit-llm")
	ds, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(ds) != 2 {
		t.Fatalf("descriptors %v", ds)
	}
	for _, d := range ds {
		if m := d.(map[string]any); m["unit"] != "Tokens" || m["cost"] != "1" || m["limitOverride"] != nil {
			t.Fatalf("descriptor %v: want unit Tokens, cost 1", m)
		}
	}
	// The check before a request adds nothing and refuses only when the count is above the configured number,
	// so the configured number is one less than the Budget's: 5 a day allows answers 1 to 5 and refuses the 6th.
	if !strings.Contains(cfg, "requests_per_unit: 4\n") || !strings.Contains(cfg, "requests_per_unit: 2\n") {
		t.Fatalf("config:\n%s", cfg)
	}
}

func TestNoBudgetsMeansNoRateLimitCalls(t *testing.T) {
	cfg, p, _ := compileBudgets(nil, nil, "ambit-system", rl, "ambit-llm")
	if p != nil || !strings.Contains(cfg, "descriptors: []") {
		t.Fatalf("policy %v cfg %s", p, cfg)
	}
}

func dollars(name, group, groupD, userD string) v1.Budget {
	return v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.BudgetSpec{Group: group, GroupDollarsPerDay: groupD, UserDollarsPerDay: userD}}
}

var testPrices = map[string]v1.ModelPrice{
	"mock/echo": {InputPerMillionTokens: "1.00", OutputPerMillionTokens: "4.00"},
	"gpt-4.1":   {InputPerMillionTokens: "0.15", OutputPerMillionTokens: "0.6"},
}

func TestCostCEL(t *testing.T) {
	want := `[{"gpt-4.1": [150000u, 600000u], "mock/echo": [1000000u, 4000000u]}[llm.requestModel]].map(p, ` +
		`[llm.streaming && !has(response.code) && !(has(llm.inputTokens) && uint(llm.inputTokens) > 0u && has(llm.outputTokens) && has(llm.finishReasons))].map(c, ` +
		`[c && !(has(llm.inputTokens) && uint(llm.inputTokens) > 0u) ? math.greatest((has(metadata.ambit_content_length) && string(metadata.ambit_content_length).matches("^[0-9]{1,18}$") ? math.least(uint(metadata.ambit_content_length) / 4u, 1048576u) : 131072u), has(metadata.ambit_stored_input) && string(metadata.ambit_stored_input) == "1" ? 131072u : 0u) : uint(llm.inputTokens)].map(i, ` +
		`[has(llm.cachedInputTokens) ? math.least(uint(llm.cachedInputTokens), i) : 0u].map(r, ` +
		`[has(llm.cacheCreationInputTokens) ? math.least(uint(llm.cacheCreationInputTokens), i - r) : 0u].map(w, ` +
		`[c ? math.greatest(has(llm.outputTokens) ? uint(llm.outputTokens) : 0u, [math.greatest((has(llm.params.max_tokens) && string(llm.params.max_tokens).matches("^[1-9][0-9]{0,17}$") ? math.least(uint(llm.params.max_tokens), 131072u) : 0u), (has(metadata.ambit_max_tokens) && string(metadata.ambit_max_tokens).matches("^[1-9][0-9]{0,17}$") ? math.least(uint(metadata.ambit_max_tokens), 131072u) : 0u))].map(g, math.least((g > 0u ? g : 8192u) * (has(metadata.ambit_n) && string(metadata.ambit_n).matches("^[1-9][0-9]{0,17}$") ? math.least(uint(metadata.ambit_n), 131072u) : 1u), (has(llm.finishReasons) && llm.finishReasons.exists(f, f in ["length", "max_output_tokens"]) ? 131072u : 8192u)))[0]) : uint(llm.outputTokens)].map(o, ` +
		`((i - r - w) * p[0] + r * p[size(p) > 2 ? 2 : 0] + w * p[size(p) > 2 ? 3 : 0] + o * p[1] + 9999999u) / 10000000u)[0])[0])[0])[0])[0])[0]`
	if got := costCEL(testPrices); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestDollarOnlyBudget(t *testing.T) {
	cfg, p, _ := compileBudgets([]v1.Budget{dollars("ml", "ml-research", "0.00005", "5")}, testPrices, "ambit-system", rl, "ambit-llm")
	want := `descriptors:
- descriptors:
  - key: spend_user
    rate_limit:
      requests_per_unit: 500000
      unit: day
  key: spend_group
  rate_limit:
    requests_per_unit: 5
    unit: day
  value: ml-research
domain: ambit-llm
`
	if cfg != want {
		t.Fatalf("config:\n%s", cfg)
	}
	if p == nil {
		t.Fatal("no policy for a dollar-only budget")
	}
	ds, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(ds) != 2 {
		t.Fatalf("descriptors %v", ds)
	}
	for _, d := range ds {
		m := d.(map[string]any)
		if m["unit"] != "Tokens" || m["cost"] != costCEL(testPrices) {
			t.Fatalf("descriptor %v", m)
		}
	}
	user := ds[1].(map[string]any)["entries"].([]any)
	if user[0].(map[string]any)["name"] != "spend_group" || user[1].(map[string]any)["name"] != "spend_user" || user[1].(map[string]any)["expression"] != spendUser() {
		t.Fatalf("user entries %v", user)
	}
}

func TestRequestAndDollarLimitsInOneBudget(t *testing.T) {
	cfg, p, _ := compileBudgets([]v1.Budget{{ObjectMeta: metav1.ObjectMeta{Name: "eng"}, Spec: v1.BudgetSpec{Group: "eng",
		UserRequestsPerDay: ptr.To[int64](2), GroupDollarsPerDay: "50"}}}, testPrices, "ambit-system", rl, "ambit-llm")
	if !strings.Contains(cfg, "key: group") || !strings.Contains(cfg, "key: spend_group") || !strings.Contains(cfg, "requests_per_unit: 5000000") {
		t.Fatalf("config:\n%s", cfg)
	}
	ds, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	units := []string{}
	for _, d := range ds {
		units = append(units, d.(map[string]any)["unit"].(string))
	}
	if strings.Join(units, ",") != "Tokens,Tokens" {
		t.Fatalf("units %v", units)
	}
}

// A person in two capped groups matches both group descriptors (each by membership), so both are charged.
func TestTwoCappedGroupsAreChargedSeparately(t *testing.T) {
	_, p, _ := compileBudgets([]v1.Budget{dollars("a", "eng", "10", ""), dollars("b", "ml-research", "10", "")}, testPrices, "ambit-system", rl, "ambit-llm")
	ds, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(ds) != 2 {
		t.Fatalf("%v", ds)
	}
	for i, g := range []string{"eng", "ml-research"} {
		e := ds[i].(map[string]any)["entries"].([]any)[0].(map[string]any)
		if e["expression"] != member(g) {
			t.Fatalf("%d: %v", i, e)
		}
	}
}

func TestEffectiveBudgetsFirstByName(t *testing.T) {
	got := EffectiveBudgets([]v1.Budget{dollars("z", "eng", "1", ""), dollars("a", "eng", "2", ""), dollars("m", "ml", "3", "")})
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "m" {
		t.Fatalf("%v", got)
	}
	if g := DollarGroups([]v1.Budget{dollars("a", "eng", "2", ""), budget("r", "ops", ptr.To[int64](5), nil)}); strings.Join(g, ",") != "eng" {
		t.Fatalf("dollar groups %v", g)
	}
}

// A token without an email claim is still charged per person (by its subject); a failing expression would
// make agentgateway skip both the check and the charge.
func TestSpendUserFallsBackToSubject(t *testing.T) {
	old := RequireEmail
	defer func() { RequireEmail = old }()
	RequireEmail = false
	if spendUser() != identity.Principal(false) || !strings.Contains(spendUser(), "jwt.sub") {
		t.Fatal(spendUser())
	}
}

// agentgateway v1.7.0 turns usage reporting on for every streamed chat request, so a dollar limit no longer needs
// its own rewrite (issue #261): no Budget generates a policy besides the rate limit one.
func TestDollarBudgetNeedsNoUsageRewrite(t *testing.T) {
	budgets := []v1.Budget{
		{ObjectMeta: metav1.ObjectMeta{Name: "ml"}, Spec: v1.BudgetSpec{Group: "ml-research", GroupDollarsPerDay: "50", UserDollarsPerDay: "5"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "eng"}, Spec: v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](2)}},
	}
	_, p, _ := compileBudgets(budgets, testPrices, "ambit-system", rl, "ambit-llm")
	if p.GetName() != BudgetPolicyName {
		t.Fatalf("policy %s", p.GetName())
	}
	spec, _, _ := unstructured.NestedMap(p.Object, "spec")
	if _, found := spec["backend"]; found {
		t.Fatal("the budget policy rewrites requests")
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(p.Object, "spec", "traffic", "transformation"); found {
		t.Fatal("the budget policy rewrites requests")
	}
}

// A Budget of N admits exactly N answers a day, the smallest Budget (1) included: the first request passes, the
// second is refused. envoy ratelimit (base_limiter.go) refuses when count + hits > limit; the check before a request
// sends 0 hits, and each answer adds 1 afterwards.
func TestRequestLimitAdmitsExactlyTheBudget(t *testing.T) {
	for _, n := range []int64{1, 2, 5} {
		cfg, _, _ := compileBudgets([]v1.Budget{budget("eng", "eng", nil, ptr.To(n))}, nil, "ambit-system", rl, "ambit-llm")
		var limit int64 = -1
		for _, line := range strings.Split(cfg, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "requests_per_unit: "); ok {
				limit, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		if limit < 0 {
			t.Fatalf("Budget %d: no limit in config:\n%s", n, cfg)
		}
		count, answered := int64(0), int64(0)
		for range n + 3 {
			if count+0 > limit { // the check before the request
				continue
			}
			answered++
			count++ // the charge after the answer
		}
		if answered != n {
			t.Fatalf("Budget %d (configured %d): %d answers, want %d", n, limit, answered, n)
		}
	}
}

// Embeddings count against daily request limits after the answer, like every other request (issue #261):
// agentgateway v1.7.0 runs the after-answer step for embeddings too (upstream PR #4029). So one descriptor per limit,
// and it applies to /v1/embeddings: a refused embeddings request (403 or 429) is not counted.
func TestEmbeddingsCountAfterTheAnswer(t *testing.T) {
	_, p, _ := compileBudgets([]v1.Budget{budget("eng", "eng", ptr.To[int64](10), ptr.To[int64](3))}, nil, "ambit-system", rl, "ambit-llm")
	ds, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("request", cel.DynType), cel.Variable("jwt", cel.DynType), cel.Variable("apiKey", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	// applies: every entry evaluates (agentgateway skips the descriptor otherwise); it returns the entries' values.
	applies := func(d map[string]any, path string, groups []any) []string {
		t.Helper()
		var vals []string
		for _, e := range d["entries"].([]any) {
			expr := e.(map[string]any)["expression"].(string)
			ast, iss := env.Parse(expr) // agentgateway's CEL does not type-check
			if iss.Err() != nil {
				t.Fatalf("does not parse: %v\n%s", iss.Err(), expr)
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatal(err)
			}
			v, _, err := prg.Eval(map[string]any{"request": map[string]any{"path": path},
				"jwt": map[string]any{"sub": "s1", "email": "user01@example.com", "groups": groups}, "apiKey": map[string]any{}})
			if err != nil {
				return nil
			}
			vals = append(vals, fmt.Sprint(v.Value()))
		}
		return vals
	}
	if len(ds) != 2 {
		t.Fatalf("want one descriptor per limit: %v", ds)
	}
	for _, d := range ds {
		m := d.(map[string]any)
		if m["unit"] != "Tokens" || m["cost"] != "1" || m["limitOverride"] != nil {
			t.Fatalf("descriptor %v: want unit Tokens, cost 1, no limit override", m)
		}
		for _, path := range []string{"/v1/embeddings", "/v1/chat/completions"} {
			if v := applies(m, path, []any{"eng"}); len(v) == 0 || v[0] != "eng" {
				t.Fatalf("%s by a member: entries %v, want counted for eng", path, v)
			}
			if v := applies(m, path, []any{"sales"}); len(v) == 0 || v[0] != "" {
				t.Fatalf("%s by a non-member: entries %v, want the empty value (not counted)", path, v)
			}
		}
	}
}

// Issue #85: per-minute limits are counted when a request arrives (unit Requests), in their own counters (keys
// rpm_group, rpm_user), with the Budget's own number: a request is refused when it would make the count exceed it.
func TestPerMinuteLimits(t *testing.T) {
	b := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ml"}, Spec: v1.BudgetSpec{Group: "ml-research",
		GroupRequestsPerMinute: ptr.To[int64](300), UserRequestsPerMinute: ptr.To[int64](30)}}
	cfg, p, _ := compileBudgets([]v1.Budget{b}, nil, "ambit-system", rl, "ambit-llm")
	want := `descriptors:
- descriptors:
  - key: rpm_user
    rate_limit:
      requests_per_unit: 30
      unit: minute
  key: rpm_group
  rate_limit:
    requests_per_unit: 300
    unit: minute
  value: ml-research
domain: ambit-llm
`
	if cfg != want {
		t.Fatalf("ratelimit config:\n%s\nwant\n%s", cfg, want)
	}
	d, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(d) != 2 {
		t.Fatalf("gateway descriptors %v", d)
	}
	paths := `request.path in ["/v1/chat/completions", "/v1/messages", "/v1/responses", "/v1/embeddings"]`
	group := paths + " ? (" + member("ml-research") + `) : ""`
	for i, names := range [][]string{{"rpm_group"}, {"rpm_group", "rpm_user"}} {
		dd := d[i].(map[string]any)
		if dd["unit"] != "Requests" || dd["limitOverride"] != nil || dd["cost"] != nil {
			t.Fatalf("descriptor %d: %v", i, dd)
		}
		entries := dd["entries"].([]any)
		if len(entries) != len(names) {
			t.Fatalf("descriptor %d entries %v", i, entries)
		}
		for j, n := range names {
			e := entries[j].(map[string]any)
			if e["name"] != n {
				t.Fatalf("descriptor %d entry %d: %v", i, j, e)
			}
		}
		if entries[0].(map[string]any)["expression"] != group {
			t.Fatalf("group entry %v", entries[0])
		}
		if len(names) == 2 && entries[1].(map[string]any)["expression"] != principal() {
			t.Fatalf("user entry %v", entries[1])
		}
	}
}

// A per-minute limit and a daily limit in one Budget: both trees in the config, the day descriptors unchanged.
func TestPerMinuteNextToDailyLimits(t *testing.T) {
	b := budget("eng", "eng", nil, ptr.To[int64](50))
	b.Spec.UserRequestsPerMinute = ptr.To[int64](5)
	cfg, p, _ := compileBudgets([]v1.Budget{b}, nil, "ambit-system", rl, "ambit-llm")
	if !strings.Contains(cfg, "key: rpm_group") || !strings.Contains(cfg, "key: group") || strings.Contains(cfg, "requests_per_unit: 5\n      unit: day") {
		t.Fatalf("config:\n%s", cfg)
	}
	d, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(d) != 2 { // day: after the answer; minute: one
		t.Fatalf("gateway descriptors %v", d)
	}
}

// More limits than the gateway's policy takes (16 descriptors): the Budgets that fit are enforced, the others are named and
// left out of both the policy and the ratelimit service's config, so that the two agree.
func TestBudgetsBeyondTheGatewayLimitAreNamedNotDropped(t *testing.T) {
	var budgets []v1.Budget
	for i := range 10 { // a group limit and a user limit each: two descriptors
		budgets = append(budgets, budget(fmt.Sprintf("b%02d", i), fmt.Sprintf("group-%02d", i), ptr.To[int64](100), ptr.To[int64](10)))
	}
	cfg, p, over := compileBudgets(budgets, nil, "ambit-system", rl, "ambit-llm")
	if !slices.Equal(over, []string{"b08", "b09"}) {
		t.Fatalf("not enforced: %v, want b08 and b09", over)
	}
	d, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	if len(d) != maxGatewayDescriptors {
		t.Fatalf("%d descriptors in the policy, want %d", len(d), maxGatewayDescriptors)
	}
	if !strings.Contains(cfg, "group-07") || strings.Contains(cfg, "group-08") || strings.Contains(cfg, "group-09") {
		t.Fatalf("the ratelimit config does not match the policy:\n%s", cfg)
	}
	// Exactly 16 fit.
	_, _, over = compileBudgets(budgets[:8], nil, "ambit-system", rl, "ambit-llm")
	if len(over) != 0 {
		t.Fatalf("not enforced with 16 descriptors: %v", over)
	}
	// A Budget with more descriptors than what is left is named, and a later one that fits is enforced.
	big := v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "big"}, Spec: v1.BudgetSpec{Group: "group-08", GroupRequestsPerDay: ptr.To[int64](9), UserRequestsPerDay: ptr.To[int64](9),
		GroupRequestsPerMinute: ptr.To[int64](9), UserRequestsPerMinute: ptr.To[int64](9)}}
	small := budget("small", "group-09", ptr.To[int64](5), nil)
	_, _, over = compileBudgets(append(append([]v1.Budget(nil), budgets[:7]...), big, small), nil, "ambit-system", rl, "ambit-llm")
	if !slices.Equal(over, []string{"big"}) {
		t.Fatalf("not enforced: %v, want only big", over)
	}
}

// A new Budget never takes the limit of an older one: the Budget left out is the newest, whatever its group name is.
func TestTheNewestBudgetIsTheOneLeftOut(t *testing.T) {
	var budgets []v1.Budget
	for i := range 8 { // 16 descriptors, the oldest first; the group names sort after "aaa"
		b := budget(fmt.Sprintf("old%d", i), fmt.Sprintf("zz-group-%d", i), ptr.To[int64](100), ptr.To[int64](10))
		b.CreationTimestamp = metav1.NewTime(time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC))
		budgets = append(budgets, b)
	}
	newest := budget("newest", "aaa-group", ptr.To[int64](5), nil) // sorts before every other group
	newest.CreationTimestamp = metav1.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	cfg, _, over := compileBudgets(append(budgets, newest), nil, "ambit-system", rl, "ambit-llm")
	if !slices.Equal(over, []string{"newest"}) {
		t.Fatalf("not enforced: %v, want only newest", over)
	}
	for i := range 8 {
		if !strings.Contains(cfg, fmt.Sprintf("zz-group-%d", i)) {
			t.Errorf("the limit of zz-group-%d was taken by a newer Budget", i)
		}
	}
}
