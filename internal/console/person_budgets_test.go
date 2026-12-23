package console

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

const colleague = "colleague@example.com" // another person of the same Budgets; nothing of theirs may be in an answer

var pageNow = time.Date(2026, 12, 23, 13, 0, 30, 0, time.UTC) // a Wednesday

var allWindows = v1.BudgetSpec{Group: "eng", UserRequestsPerMinute: ptr.To[int64](10), GroupRequestsPerDay: ptr.To[int64](500),
	UserDollarsPerWeek: "50", GroupDollarsPerMonth: "5000"}

// budgetPage gives the page the Budgets and a store in which each limit holds: own for the viewer, 37 units for the
// colleague, and total for the whole group. A dollar limit counts in units of $0.00001.
func budgetPage(t *testing.T, f *viewsFixture, own, total int64, budgets ...*v1.Budget) {
	t.Helper()
	f.oauthSignIn(t, viewerEmail, "eng")
	data := map[string]string{"ambit:counters-since": "1"}
	for _, b := range budgets {
		if err := f.c.Create(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		for _, l := range limitlist.Compile([]v1.Budget{*b})[b.Spec.Group] {
			unit := int64(1)
			if l.What == limitlist.Dollars {
				unit = int64(l.UnitsPerDollar)
			}
			if l.Scope == "group" {
				data[l.Key(budgetDomain, b.Spec.Group, "", pageNow)] = strconv.FormatInt(total*unit, 10)
				continue
			}
			if own > 0 {
				data[l.Key(budgetDomain, b.Spec.Group, viewerEmail, pageNow)] = strconv.FormatInt(own*unit, 10)
			}
			data[l.Key(budgetDomain, b.Spec.Group, colleague, pageNow)] = strconv.FormatInt(37*unit, 10)
		}
	}
	f.cat.Budgets = &Budgets{Client: f.c, Namespace: testNS, Valkey: Valkey{Addr: fakeValkey(t, data)}, Now: func() time.Time { return pageNow }}
}

// useLines writes each limit of the answer as one line.
func useLines(limits []BudgetLimit) string {
	var out []string
	for _, l := range limits {
		used := "not known"
		if l.Used != nil {
			used = fmt.Sprintf("%v (%d%%)", *l.Used, *l.Percent)
		}
		out = append(out, fmt.Sprintf("%s %s %s of %v: %s, resets %s", l.Window, l.Kind, l.Per, l.Limit, used, l.ResetsAt.Format("01-02 15:04")))
	}
	return strings.Join(out, "\n")
}

// The page has every limit of a Budget: the person's own use of a limit for each person, the group's use of a group limit,
// and nothing of anybody else.
func TestPersonPageShowsEveryWindowOfABudget(t *testing.T) {
	f := newViewsFixture(t)
	budgetPage(t, f, 4, 120, aBudget("eng", allWindows))
	code, p, body := f.personPage(t, f.person[viewerEmail])
	if code != http.StatusOK || len(p.Budgets) != 1 {
		t.Fatalf("%d %s", code, body)
	}
	want := "month dollars group of 5000: 120 (2%), resets 01-01 00:00\n" +
		"week dollars person of 50: 4 (8%), resets 12-28 00:00\n" +
		"day requests group of 500: 120 (24%), resets 12-24 00:00\n" +
		"minute requests person of 10: 4 (40%), resets 12-23 13:01"
	if got := useLines(p.Budgets[0].Limits); got != want {
		t.Errorf("limits:\n%s", got)
	}
	for _, other := range []string{colleague, `"users"`, ":37,"} {
		if strings.Contains(body, other) {
			t.Errorf("the answer holds %q: %s", other, body)
		}
	}
}

// Nothing counted is a count of 0; a store that does not answer is "not known".
func TestPersonPageUseWithAndWithoutTheStore(t *testing.T) {
	f := newViewsFixture(t)
	budgetPage(t, f, 0, 120, aBudget("eng", v1.BudgetSpec{Group: "eng", UserDollarsPerWeek: "50"}))
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || useLines(p.Budgets[0].Limits) != "week dollars person of 50: 0 (0%), resets 12-28 00:00" || p.Budgets[0].CountsMissing {
		t.Fatalf("nothing counted: %s", body)
	}
	f.cat.Budgets.Valkey.Addr = "127.0.0.1:1"
	_, p, body = f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || useLines(p.Budgets[0].Limits) != "week dollars person of 50: not known, resets 12-28 00:00" || !p.Budgets[0].CountsMissing {
		t.Fatalf("no store: %s", body)
	}
}

// The counters are kept by address. In a window in which the address moved, the person's own count is not shown.
func TestPersonPageHidesOwnUseOfAWindowWithAnEarlierHolder(t *testing.T) {
	f := newViewsFixture(t)
	budgetPage(t, f, 4, 120, aBudget("eng", allWindows))
	f.move(t, viewerEmail, time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)) // yesterday: in this week and month
	_, p, body := f.personPage(t, nextPerson)
	want := "month dollars group of 5000: 120 (2%), resets 01-01 00:00\n" +
		"week dollars person of 50: not known, resets 12-28 00:00\n" +
		"day requests group of 500: 120 (24%), resets 12-24 00:00\n" +
		"minute requests person of 10: 4 (40%), resets 12-23 13:01"
	if len(p.Budgets) != 1 || useLines(p.Budgets[0].Limits) != want {
		t.Fatalf("%s", body)
	}
}

// A Budget that the gateway does not take is listed with its state; one that another Budget of the group covers is not.
func TestPersonPageBudgetStates(t *testing.T) {
	f := newViewsFixture(t)
	full := aBudget("eng", v1.BudgetSpec{Group: "eng", UserDollarsPerWeek: "50"})
	full.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "TooManyLimits", Message: "not enforced: no room", LastTransitionTime: metav1.Now()}}
	budgetPage(t, f, 4, 0, full, aBudget("eng-2", v1.BudgetSpec{Group: "eng", UserDollarsPerWeek: "9"}))
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || p.Budgets[0].Name != "eng" || p.Budgets[0].Ready != "False" || p.Budgets[0].Message != "not enforced: no room" {
		t.Fatalf("%s", body)
	}
}

// A Budget of a group that the person is not in is listed when it counted their use in any window, not only today.
func TestPersonPageListsABudgetThatCountedThePersonThisWeek(t *testing.T) {
	f := newViewsFixture(t)
	budgetPage(t, f, 4, 0, aBudget("sales", v1.BudgetSpec{Group: "sales", UserDollarsPerWeek: "50"}), aBudget("ops", v1.BudgetSpec{Group: "ops", GroupDollarsPerWeek: "50"}))
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || p.Budgets[0].Name != "sales" {
		t.Fatalf("%s", body)
	}
}

// The time of the page is taken before the counters are read. A page that is opened while a window ends then says "not
// known" once too often, and never shows what an earlier holder used.
func TestPersonPageOpenedWhileAWindowEnds(t *testing.T) {
	f := newViewsFixture(t)
	budgetPage(t, f, 4, 120, aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](500)}))
	f.move(t, viewerEmail, time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC))
	calls := 0
	f.cat.Budgets.Now = func() time.Time { // before midnight at the first call, after it at every later one
		if calls++; calls == 1 {
			return time.Date(2026, 12, 23, 23, 59, 59, 0, time.UTC)
		}
		return time.Date(2026, 12, 24, 0, 0, 1, 0, time.UTC)
	}
	_, p, body := f.personPage(t, nextPerson)
	if len(p.Budgets) != 1 || p.Budgets[0].Limits[0].Used != nil {
		t.Fatalf("%s", body)
	}
}

// Without the store a Budget of a group that the person is not in cannot be found by its counts: the answer says so.
func TestPersonPageSaysThatBudgetCountsAreMissing(t *testing.T) {
	f := newViewsFixture(t)
	budgetPage(t, f, 4, 120, aBudget("sales", v1.BudgetSpec{Group: "sales", UserDollarsPerWeek: "50"}))
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || p.BudgetCountsMissing {
		t.Fatalf("with the store: %s", body)
	}
	f.cat.Budgets.Valkey.Addr = "127.0.0.1:1"
	_, p, body = f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 0 || !p.BudgetCountsMissing || strings.Contains(body, "sales") {
		t.Fatalf("without the store: %s", body)
	}
}
