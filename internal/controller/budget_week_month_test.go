package controller

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// gatewayLimits are the policy's descriptors as "<descriptor key>:<cost divisor>", in the policy's order.
func gatewayLimits(t *testing.T, p *unstructured.Unstructured) []map[string]any {
	t.Helper()
	d, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors")
	out := make([]map[string]any, len(d))
	for i := range d {
		out[i] = d[i].(map[string]any)
	}
	return out
}

// key is the descriptor's last entry: what it counts.
func key(d map[string]any) string {
	e := d["entries"].([]any)
	return e[len(e)-1].(map[string]any)["name"].(string)
}

func TestWeekAndMonthLimitsCompile(t *testing.T) {
	cfg, p, _ := compileBudgets([]v1.Budget{{ObjectMeta: metav1.ObjectMeta{Name: "eng"}, Spec: v1.BudgetSpec{Group: "eng",
		GroupDollarsPerDay: "5", UserDollarsPerDay: "2",
		GroupDollarsPerWeek: "20", UserDollarsPerWeek: "8",
		GroupDollarsPerMonth: "50", UserDollarsPerMonth: "30"}}}, testPrices, "ambit-system", rl, "ambit-llm")
	// $50 a month and $5 a day are both 500000 in their units: the month's number gets 1 added.
	want := `descriptors:
- descriptors:
  - key: spend_month_user
    rate_limit:
      requests_per_unit: 300000
      unit: month
  key: spend_month_group
  rate_limit:
    requests_per_unit: 500001
    unit: month
  value: eng
- descriptors:
  - key: spend_week_user
    rate_limit:
      requests_per_unit: 800000
      unit: week
  key: spend_week_group
  rate_limit:
    requests_per_unit: 2000000
    unit: week
  value: eng
- descriptors:
  - key: spend_user
    rate_limit:
      requests_per_unit: 200000
      unit: day
  key: spend_group
  rate_limit:
    requests_per_unit: 500000
    unit: day
  value: eng
domain: ambit-llm
`
	if cfg != want {
		t.Fatalf("config:\n%s\nwant\n%s", cfg, want)
	}
	ds := gatewayLimits(t, p)
	var keys []string
	for _, d := range ds {
		keys = append(keys, key(d))
	}
	if got := []string{"spend_month_group", "spend_month_user", "spend_week_group", "spend_week_user", "spend_group", "spend_user"}; !slices.Equal(keys, got) {
		t.Fatalf("order %v", keys)
	}
	for i, d := range ds {
		cost := costCEL(testPrices)
		if i < 2 {
			cost = costIn(testPrices, 10000)
		}
		if d["unit"] != "Tokens" || d["cost"] != cost {
			t.Errorf("%s: %v %v", keys[i], d["unit"], d["cost"])
		}
		if i%2 == 1 && d["entries"].([]any)[1].(map[string]any)["expression"] != spendUser() {
			t.Errorf("%s: %v", keys[i], d["entries"])
		}
	}
}

// The month counts in units of $0.0001. An answer is rounded up to the next unit, so it never costs nothing.
func TestMonthCostRoundsUp(t *testing.T) {
	month := costIn(streamPrices, 10000) // m: $10 and $100 a million tokens
	for _, c := range []struct{ in, out, want uint64 }{
		{1, 0, 1},  // $0.00001
		{10, 0, 1}, // exactly $0.0001
		{11, 0, 2}, // just over
		{10, 1, 2}, // $0.0002
		{0, 100, 100},
	} {
		got, err := evalExpression(t, month, map[string]any{"inputTokens": c.in, "outputTokens": c.out, "requestModel": "m", "streaming": false},
			map[string]any{"code": 200}, map[string]any{})
		if err != nil || got != c.want {
			t.Errorf("in=%d out=%d: %d %v, want %d", c.in, c.out, got, err, c.want)
		}
	}
	// The smallest and the largest price a Model can have.
	ends := costIn(map[string]v1.ModelPrice{"tiny": {InputPerMillionTokens: "0.000001", OutputPerMillionTokens: "0"},
		"big": {InputPerMillionTokens: "999999.999999", OutputPerMillionTokens: "999999.999999"}}, 10000)
	for _, c := range []struct {
		model         string
		in, out, want uint64
	}{
		{"tiny", 1, 0, 1},
		{"tiny", 100_000_000, 0, 1},
		{"tiny", 100_000_001, 0, 2},
		{"big", 1_000_000, 0, 10_000_000_000}, // $999,999.999999, rounded up
		{"big", 1_048_576, 131_072, 11_796_480_000},
	} {
		got, err := evalExpression(t, ends, map[string]any{"inputTokens": c.in, "outputTokens": c.out, "requestModel": c.model, "streaming": false},
			map[string]any{"code": 200}, map[string]any{})
		if err != nil || got != c.want {
			t.Errorf("%s in=%d out=%d: %d %v, want %d", c.model, c.in, c.out, got, err, c.want)
		}
	}
	if !strings.Contains(month, "+ 99999999u) / 100000000u)[0]") {
		t.Errorf("month formula %s", month)
	}
}

// When several limits refuse, the gateway names the first one and takes the longest Retry-After: so every month limit of
// the policy comes before every week limit, and those before the rest.
func TestLongWindowsComeFirstInThePolicy(t *testing.T) {
	_, p, _ := compileBudgets([]v1.Budget{
		dollars("a", "a", "1", ""),
		{ObjectMeta: metav1.ObjectMeta{Name: "b"}, Spec: v1.BudgetSpec{Group: "b", GroupDollarsPerWeek: "2"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "c"}, Spec: v1.BudgetSpec{Group: "c", GroupDollarsPerMonth: "3"}},
	}, testPrices, "ambit-system", rl, "ambit-llm")
	var keys []string
	for _, d := range gatewayLimits(t, p) {
		keys = append(keys, key(d))
	}
	if !slices.Equal(keys, []string{"spend_month_group", "spend_week_group", "spend_group"}) {
		t.Fatalf("order %v", keys)
	}
}

// The most serious mistake: a group with only a week or month limit that is not in DollarGroups would be served models
// without a price, and nothing would be counted.
func TestEveryDollarFieldMakesADollarGroup(t *testing.T) {
	var budgets []v1.Budget
	for name, spec := range map[string]v1.BudgetSpec{
		"a": {GroupDollarsPerDay: "1"}, "b": {UserDollarsPerDay: "1"},
		"c": {GroupDollarsPerWeek: "1"}, "d": {UserDollarsPerWeek: "1"},
		"e": {GroupDollarsPerMonth: "1"}, "f": {UserDollarsPerMonth: "1"},
	} {
		spec.Group = name
		budgets = append(budgets, v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec})
	}
	if got := DollarGroups(budgets); !slices.Equal(got, []string{"a", "b", "c", "d", "e", "f"}) {
		t.Fatalf("%v", got)
	}
}
