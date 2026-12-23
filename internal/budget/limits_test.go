package budget

import (
	"fmt"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/utils/ptr"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// The windows of the ratelimit service (envoyproxy/ratelimit 1a27121a, src/limiter/cache_key.go and src/utils/time.go) with
// WEEK_RATE_LIMIT_RESET_DAY=Monday and USE_CALENDAR_MONTH_RATE_LIMIT=true: a week from Monday, a calendar month, both UTC.
func TestWindowStart(t *testing.T) {
	for _, c := range []struct{ name, now, minute, day, week, month string }{
		{"a Monday at midnight", "2026-12-28T00:00:00Z", "2026-12-28T00:00:00Z", "2026-12-28T00:00:00Z", "2026-12-28T00:00:00Z", "2026-12-01T00:00:00Z"},
		{"a Sunday, last second", "2027-01-03T23:59:59Z", "2027-01-03T23:59:00Z", "2027-01-03T00:00:00Z", "2026-12-28T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"31 December", "2026-12-31T12:30:15Z", "2026-12-31T12:30:00Z", "2026-12-31T00:00:00Z", "2026-12-28T00:00:00Z", "2026-12-01T00:00:00Z"},
		{"1 January", "2027-01-01T00:00:00Z", "2027-01-01T00:00:00Z", "2027-01-01T00:00:00Z", "2026-12-28T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"29 February", "2028-02-29T08:00:00Z", "2028-02-29T08:00:00Z", "2028-02-29T00:00:00Z", "2028-02-28T00:00:00Z", "2028-02-01T00:00:00Z"},
		{"another time zone is read as UTC", "2027-01-04T02:00:00+09:00", "2027-01-03T17:00:00Z", "2027-01-03T00:00:00Z", "2026-12-28T00:00:00Z", "2027-01-01T00:00:00Z"},
	} {
		for window, want := range map[string]string{"minute": c.minute, "day": c.day, "week": c.week, "month": c.month} {
			if got := WindowStart(window, at(c.now)); !got.Equal(at(want)) {
				t.Errorf("%s: %s starts %s, want %s", c.name, window, got.UTC().Format(time.RFC3339), want)
			}
		}
	}
}

func full() v1.Budget {
	return v1.Budget{Spec: v1.BudgetSpec{Group: "eng",
		GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](11),
		GroupRequestsPerMinute: ptr.To[int64](60), UserRequestsPerMinute: ptr.To[int64](6),
		GroupDollarsPerDay: "5", UserDollarsPerDay: "0.5",
		GroupDollarsPerWeek: "20", UserDollarsPerWeek: "2",
		GroupDollarsPerMonth: "80", UserDollarsPerMonth: "8"}}
}

// The key the service counts under: <domain>_<key>_<value>_..._<window start>.
func TestKeyOfEachLimit(t *testing.T) {
	now := at("2026-12-23T12:34:56Z")
	month, week, day, minute := "1796083200", "1797811200", "1797984000", "1798029240"
	want := map[string]string{
		"group:dollars:month":   "ambit-llm_spend_month_group_eng_" + month,
		"user:dollars:month":    "ambit-llm_spend_month_group_eng_spend_month_user_a@example.com_" + month,
		"group:dollars:week":    "ambit-llm_spend_week_group_eng_" + week,
		"user:dollars:week":     "ambit-llm_spend_week_group_eng_spend_week_user_a@example.com_" + week,
		"group:requests:day":    "ambit-llm_group_eng_" + day,
		"user:requests:day":     "ambit-llm_group_eng_user_a@example.com_" + day,
		"group:requests:minute": "ambit-llm_rpm_group_eng_" + minute,
		"user:requests:minute":  "ambit-llm_rpm_group_eng_rpm_user_a@example.com_" + minute,
		"group:dollars:day":     "ambit-llm_spend_group_eng_" + day,
		"user:dollars:day":      "ambit-llm_spend_group_eng_spend_user_a@example.com_" + day,
	}
	got := map[string]string{}
	var order []string
	for _, l := range Compile([]v1.Budget{full()})["eng"] {
		got[l.Label()] = l.Key("ambit-llm", "eng", "a@example.com", now)
		order = append(order, l.Label())
	}
	for label, key := range want {
		if got[label] != key {
			t.Errorf("%s: key %q, want %q", label, got[label], key)
		}
	}
	// Month, then week, then the rest: with several limits reached the gateway names the first and Retry-After is the longest.
	wantOrder := []string{"group:dollars:month", "user:dollars:month", "group:dollars:week", "user:dollars:week",
		"group:requests:day", "user:requests:day", "group:requests:minute", "user:requests:minute", "group:dollars:day", "user:dollars:day"}
	if len(order) != len(wantOrder) {
		t.Fatalf("limits %v", order)
	}
	for i := range order {
		if order[i] != wantOrder[i] {
			t.Fatalf("order %v, want %v", order, wantOrder)
		}
	}
}

func numbers(budgets ...v1.Budget) map[string]uint32 {
	out := map[string]uint32{}
	for group, ls := range Compile(budgets) {
		for _, l := range ls {
			out[group+":"+l.Label()] = l.Number
		}
	}
	return out
}

func budgetOf(group string, spec v1.BudgetSpec) v1.Budget {
	spec.Group = group
	return v1.Budget{Spec: spec}
}

func TestNumbers(t *testing.T) {
	// The numbers of today do not change: a daily request limit is one less than the Budget's, dollars are $0.00001.
	n := numbers(full())
	for k, want := range map[string]uint32{"eng:group:requests:day": 99, "eng:user:requests:minute": 6, "eng:group:dollars:day": 500000,
		"eng:group:dollars:week": 2000000, "eng:group:dollars:month": 800000, "eng:user:dollars:month": 80000} {
		if n[k] != want {
			t.Errorf("%s: %d, want %d", k, n[k], want)
		}
	}
	// A week or month limit whose number another limit has gets the next free one: Audit finds the limit by its number.
	n = numbers(budgetOf("eng", v1.BudgetSpec{GroupDollarsPerDay: "5", GroupDollarsPerWeek: "5", GroupDollarsPerMonth: "50"}))
	if n["eng:group:dollars:day"] != 500000 || n["eng:group:dollars:month"] != 500001 || n["eng:group:dollars:week"] != 500002 {
		t.Errorf("same numbers: %v", n)
	}
	// Also against a limit of another group, and against request limits.
	n = numbers(budgetOf("a", v1.BudgetSpec{GroupDollarsPerMonth: "1"}), budgetOf("b", v1.BudgetSpec{GroupDollarsPerMonth: "1"}),
		budgetOf("c", v1.BudgetSpec{UserRequestsPerDay: ptr.To[int64](10002)}))
	if n["a:group:dollars:month"] != 10000 || n["b:group:dollars:month"] != 10002 || n["c:user:requests:day"] != 10001 {
		// a takes 10000, b cannot take 10000 (a) or 10001 (c): 10002.
		t.Errorf("across groups: %v", n)
	}
	// The largest month limits stay inside 32 bits.
	n = numbers(budgetOf("eng", v1.BudgetSpec{GroupDollarsPerMonth: "429496.72", UserDollarsPerMonth: "429496.72"}))
	if n["eng:group:dollars:month"] != 4294967200 || n["eng:user:dollars:month"] != 4294967201 {
		t.Errorf("largest: %v", n)
	}
}

// The rate limit service's numbers have 32 bits and a daily request limit has no maximum: a larger one must not come out
// as a small number.
func TestHugeRequestLimitIsNotCutShort(t *testing.T) {
	n := int64(10_000_000_000)
	got := Compile([]v1.Budget{{Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: &n}}})["eng"]
	if len(got) != 1 || got[0].Number != 4294967295 {
		t.Fatalf("%+v", got)
	}
}

// The largest month cap leaves 95 numbers above it. With more Budgets than that, the next ones step down: the number
// never wraps to a small one, and no two week or month limits share it.
func TestNumbersStopAtTheLargest(t *testing.T) {
	var budgets []v1.Budget
	for i := range 100 {
		budgets = append(budgets, v1.Budget{Spec: v1.BudgetSpec{Group: fmt.Sprintf("g%03d", i), GroupDollarsPerMonth: "429496.72"}})
	}
	seen := map[uint32]bool{}
	for g, limits := range Compile(budgets) {
		n := limits[0].Number
		if n < 4294967196 || seen[n] {
			t.Errorf("%s: number %d (used before: %v)", g, n, seen[n])
		}
		seen[n] = true
	}
	if len(seen) != 100 || !seen[4294967295] || !seen[4294967196] {
		t.Fatalf("%d numbers", len(seen))
	}
}
