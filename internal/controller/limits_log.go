package controller

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
)

// Which limit refused a request (#564). The ratelimit service answers a 429 with the number of the limit that refused (the
// x-ratelimit-limit header, in the service's own units: requests per window, one less than the Budget for a daily request
// limit, and dollars in units of $0.00001 for a day or week and $0.0001 for a month). The gateway removes that header before the client sees it, so the chart's
// response policy first copies it into metadata.ambitLimit (charts/ambit/templates/llm.yaml). These two attributes
// map the number back to the Budget that has it:
//
//	ambit.limit        what kind of limit: "<group|user>:<requests|dollars>:<minute|day|week|month>", several joined by "," when
//	                   more than one limit of the person's groups has that number
//	ambit.limit_group  the Budget groups the person is in whose limit has that number, joined by ","
//
// Neither holds a number, a price or anything of the request. Empty for a record that is not a Budget refusal.
const (
	LimitAttr      = "ambit.limit"
	LimitGroupAttr = "ambit.limit_group"
)

type limitEntry struct{ group, label string }

// budgetLimits lists every limit of the enforced Budgets by the number the ratelimit service reports for it: the effective
// Budgets without notEnforced (they do not fit in the gateway's policy). The numbers are compiled from all effective
// Budgets, as in the policy.
func budgetLimits(budgets []v1.Budget, notEnforced []string) map[string][]limitEntry {
	out := map[string][]limitEntry{}
	eff := EffectiveBudgets(budgets)
	limits := limitlist.Compile(eff)
	for _, b := range eff {
		if slices.Contains(notEnforced, b.Name) {
			continue
		}
		for _, l := range limits[b.Spec.Group] {
			key := strconv.FormatUint(uint64(l.Number), 10)
			out[key] = append(out[key], limitEntry{b.Spec.Group, l.Label()})
		}
	}
	return out
}

// LimitFields are ambit.limit and ambit.limit_group, or none without a limit.
func LimitFields(budgets []v1.Budget, notEnforced []string) []any {
	limits := budgetLimits(budgets, notEnforced)
	if len(limits) == 0 {
		return nil
	}
	numbers := make([]string, 0, len(limits))
	for n := range limits {
		numbers = append(numbers, n)
	}
	sort.Strings(numbers)
	var kind, groups strings.Builder
	for _, n := range numbers {
		// The limits with this number that apply to the person: a Budget applies to the people of its group only.
		byLabel := map[string][]string{} // label -> the groups whose Budget has it
		var gs []string
		for _, e := range limits[n] {
			if !slices.Contains(byLabel[e.label], e.group) {
				byLabel[e.label] = append(byLabel[e.label], e.group)
			}
			if !slices.Contains(gs, e.group) {
				gs = append(gs, e.group)
			}
		}
		labels := make([]string, 0, len(byLabel))
		for l := range byLabel {
			labels = append(labels, l)
		}
		sort.Strings(labels)
		sort.Strings(gs)
		terms := make([]string, len(labels))
		for i, l := range labels {
			terms[i] = fmt.Sprintf("(%s.exists(g, g in [%s]) ? %s : \"\")", principalGroups, quoted(byLabel[l]), strconv.Quote(l))
		}
		in := make([]string, len(gs))
		for i, g := range gs {
			in[i] = fmt.Sprintf("(%s.exists(g, g == %s) ? %s : \"\")", principalGroups, strconv.Quote(g), strconv.Quote(g))
		}
		fmt.Fprintf(&kind, "metadata.ambitLimit == %q ? [%s].filter(x, x != \"\").join(\",\") : ", n, strings.Join(terms, ", "))
		fmt.Fprintf(&groups, "metadata.ambitLimit == %q ? [%s].filter(x, x != \"\").join(\",\") : ", n, strings.Join(in, ", "))
	}
	guard := `has(metadata.ambitLimit) ? (`
	return []any{
		map[string]any{"name": LimitAttr, "expression": guard + kind.String() + `"") : ""`},
		map[string]any{"name": LimitGroupAttr, "expression": guard + groups.String() + `"") : ""`},
	}
}
