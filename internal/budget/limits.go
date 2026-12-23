// Package budget is the one list of the limits of a Budget: who, what, the window, the number as compiled for envoy
// ratelimit and the key it counts under. The controller, Audit and the console read it, so they agree.
package budget

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
)

// GatewayLimits is the most limits the gateway takes in all: the rate limit descriptors of one AgentgatewayPolicy
// (agentgateway CRD, maxItems). Each field that a Budget sets is one.
const GatewayLimits = 16

const (
	Requests = "requests"
	Dollars  = "dollars"

	Minute = "minute"
	Day    = "day"
	Week   = "week"
	Month  = "month"
)

// Limit is one limit of a Budget. Number is requests_per_unit of the ratelimit service: it refuses when the count would be
// above it. A daily request limit is counted after the answer, so its number is the Budget's minus one.
type Limit struct {
	Scope          string // "group" or "user"
	What           string // Requests or Dollars
	Window         string // Minute, Day, Week or Month
	Cap            string // as the Budget has it
	Number         uint32
	UnitsPerDollar uint64 // dollar limits only
	GroupKey       string // the ratelimit service's descriptor key of the group
	UserKey        string // of the person, for a "user" limit
}

// Label is the value of ambit.limit in Audit.
func (l Limit) Label() string { return l.Scope + ":" + l.What + ":" + l.Window }

// Key is the key the ratelimit service counts under at time t: <domain>_<key>_<value>_..._<window start>.
func (l Limit) Key(domain, group, user string, t time.Time) string {
	k := domain + "_" + l.GroupKey + "_" + group
	if l.Scope == "user" {
		k += "_" + l.UserKey + "_" + user
	}
	return k + "_" + strconv.FormatInt(WindowStart(l.Window, t).Unix(), 10)
}

// WindowStart is when the window of t began, in UTC. A week begins on Monday and a month on its first day: the chart sets
// WEEK_RATE_LIMIT_RESET_DAY and USE_CALENDAR_MONTH_RATE_LIMIT on the ratelimit service (limits.yaml).
func WindowStart(window string, t time.Time) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	switch window {
	case Minute:
		return t.Truncate(time.Minute)
	case Week:
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	case Month:
		return day.AddDate(0, 0, 1-day.Day())
	}
	return day
}

// of lists the limits of one Budget with their plain numbers, in the order of the gateway policy: month, week, then the
// daily and per-minute ones. When several limits refuse, the gateway names the first and Retry-After is the longest.
func of(s v1.BudgetSpec) []Limit {
	var out []Limit
	requests := func(scope, window, key, userKey string, n *int64, less int64) {
		if n != nil {
			out = append(out, Limit{Scope: scope, What: Requests, Window: window, Cap: strconv.FormatInt(*n, 10),
				Number: uint32(min(*n-less, math.MaxUint32)), GroupKey: key, UserKey: userKey})
		}
	}
	dollars := func(scope, window, key, userKey, usd string) {
		if usd == "" {
			return
		}
		units, convert := uint64(pricing.UnitsPerDollar), pricing.Units
		if window == Month {
			units, convert = pricing.MonthUnitsPerDollar, pricing.MonthUnits
		}
		if n, err := convert(usd); err == nil {
			out = append(out, Limit{Scope: scope, What: Dollars, Window: window, Cap: usd, Number: n, UnitsPerDollar: units,
				GroupKey: key, UserKey: userKey})
		}
	}
	dollars("group", Month, "spend_month_group", "", s.GroupDollarsPerMonth)
	dollars("user", Month, "spend_month_group", "spend_month_user", s.UserDollarsPerMonth)
	dollars("group", Week, "spend_week_group", "", s.GroupDollarsPerWeek)
	dollars("user", Week, "spend_week_group", "spend_week_user", s.UserDollarsPerWeek)
	requests("group", Day, "group", "", s.GroupRequestsPerDay, 1)
	requests("user", Day, "group", "user", s.UserRequestsPerDay, 1)
	requests("group", Minute, "rpm_group", "", s.GroupRequestsPerMinute, 0)
	requests("user", Minute, "rpm_group", "rpm_user", s.UserRequestsPerMinute, 0)
	dollars("group", Day, "spend_group", "", s.GroupDollarsPerDay)
	dollars("user", Day, "spend_group", "spend_user", s.UserDollarsPerDay)
	return out
}

// EffectiveBudgets returns the Budget that governs each group: the first by name, in group order. Other Budgets for
// the same group are reported as DuplicateGroup by the controller.
func EffectiveBudgets(budgets []v1.Budget) []v1.Budget {
	sorted := append([]v1.Budget(nil), budgets...)
	slices.SortStableFunc(sorted, func(a, b v1.Budget) int { return strings.Compare(a.Name, b.Name) })
	slices.SortStableFunc(sorted, func(a, b v1.Budget) int { return strings.Compare(a.Spec.Group, b.Spec.Group) })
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

// EnforcedBudgets returns the names of the effective Budgets that the gateway enforces. It takes them oldest first
// (creation time, then name), each whole or not at all, while the limits it takes (the compiled limits of its group)
// fit GatewayLimits. A Budget that does not fit is left out; later ones that still fit are enforced. limits is
// Compile(effective).
func EnforcedBudgets(effective []v1.Budget, limits map[string][]Limit) map[string]bool {
	order := append([]v1.Budget(nil), effective...)
	slices.SortStableFunc(order, func(a, b v1.Budget) int {
		if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			if a.CreationTimestamp.Before(&b.CreationTimestamp) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	enforced := map[string]bool{}
	used := 0
	for _, b := range order {
		n := len(limits[b.Spec.Group])
		if used+n > GatewayLimits {
			continue
		}
		used += n
		enforced[b.Name] = true
	}
	return enforced
}

// Compile lists the limits of the effective Budgets (one for each group) by group. Audit finds the limit that refused by
// its number, so a week or month limit gets 1 added until no other limit has its number, and past the largest number 1
// taken away. The number is not part of the counter's key: a change of it restarts nothing.
func Compile(effective []v1.Budget) map[string][]Limit {
	sorted := slices.Clone(effective)
	slices.SortFunc(sorted, func(a, b v1.Budget) int { return strings.Compare(a.Spec.Group, b.Spec.Group) })
	out := map[string][]Limit{}
	taken := map[uint32]bool{}
	long := func(l Limit) bool { return l.Window == Week || l.Window == Month }
	for _, b := range sorted {
		out[b.Spec.Group] = of(b.Spec)
		for _, l := range out[b.Spec.Group] {
			if !long(l) {
				taken[l.Number] = true
			}
		}
	}
	for _, b := range sorted {
		for i, l := range out[b.Spec.Group] {
			if !long(l) {
				continue
			}
			for taken[l.Number] && l.Number < math.MaxUint32 {
				l.Number++
			}
			for taken[l.Number] {
				l.Number--
			}
			taken[l.Number] = true
			out[b.Spec.Group][i] = l
		}
	}
	return out
}
