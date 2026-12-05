package controller

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
)

// Which limit refused a request (#564). The ratelimit service answers a 429 with the number of the limit that refused (the
// x-ratelimit-limit header, in the service's own units: requests per window, one less than the Budget for a daily request
// limit, and dollars in units of $0.00001). The gateway removes that header before the client sees it, so the chart's
// response policy first copies it into metadata.ambitLimit (charts/ambit/templates/llm.yaml). These two attributes
// map the number back to the Budget that has it:
//
//	ambit.limit        what kind of limit: "<group|user>:<requests|dollars>:<minute|day>", several joined by "," when
//	                   more than one limit of the person's groups has that number
//	ambit.limit_group  the Budget groups the person is in whose limit has that number, joined by ","
//
// Neither holds a number, a price or anything of the request. Empty for a record that is not a Budget refusal.
const (
	LimitAttr      = "ambit.limit"
	LimitGroupAttr = "ambit.limit_group"
)

type limitEntry struct{ group, label string }

// budgetLimits lists every limit of the effective Budgets by the number the ratelimit service reports for it.
func budgetLimits(budgets []v1.Budget) map[string][]limitEntry {
	out := map[string][]limitEntry{}
	add := func(n int64, group, scope, unit, window string) {
		key := strconv.FormatInt(n, 10)
		out[key] = append(out[key], limitEntry{group, scope + ":" + unit + ":" + window})
	}
	for _, b := range EffectiveBudgets(budgets) {
		g, s := b.Spec.Group, b.Spec
		if s.GroupRequestsPerDay != nil {
			add(*s.GroupRequestsPerDay-1, g, "group", "requests", "day") // counted after the answer: the service's limit is one less
		}
		if s.UserRequestsPerDay != nil {
			add(*s.UserRequestsPerDay-1, g, "user", "requests", "day")
		}
		if s.GroupRequestsPerMinute != nil {
			add(*s.GroupRequestsPerMinute, g, "group", "requests", "minute")
		}
		if s.UserRequestsPerMinute != nil {
			add(*s.UserRequestsPerMinute, g, "user", "requests", "minute")
		}
		if u, err := pricing.Units(s.GroupDollarsPerDay); s.GroupDollarsPerDay != "" && err == nil {
			add(int64(u), g, "group", "dollars", "day")
		}
		if u, err := pricing.Units(s.UserDollarsPerDay); s.UserDollarsPerDay != "" && err == nil {
			add(int64(u), g, "user", "dollars", "day")
		}
	}
	return out
}

// LimitFields are ambit.limit and ambit.limit_group, or none without a limit.
func LimitFields(budgets []v1.Budget) []any {
	limits := budgetLimits(budgets)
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
