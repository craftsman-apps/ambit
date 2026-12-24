package console

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
	"github.com/craftsman-apps/ambit/internal/capture"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
)

var myBudgetNow = time.Date(2026, 12, 23, 13, 0, 30, 0, time.UTC) // a Wednesday

// myBudgetLimit returns the compiled limit of a Budget of one kind, window and scope.
func myBudgetLimit(t *testing.T, b *v1.Budget, scope, what, window string) limitlist.Limit {
	t.Helper()
	for _, l := range limitlist.Compile([]v1.Budget{*b})[b.Spec.Group] {
		if l.Scope == scope && l.What == what && l.Window == window {
			return l
		}
	}
	t.Fatalf("no %s %s %s limit in %+v", scope, what, window, b.Spec)
	return limitlist.Limit{}
}

func myBudgetUnits(l limitlist.Limit, n float64) string {
	if l.What == limitlist.Dollars {
		return strconv.FormatInt(int64(math.Round(n*float64(l.UnitsPerDollar))), 10)
	}
	return strconv.FormatInt(int64(n), 10)
}

// setMyBudgets creates the Budgets and puts the given counters in the store at myBudgetNow.
func (f *viewsFixture) setMyBudgets(t *testing.T, data map[string]string, budgets ...*v1.Budget) {
	t.Helper()
	for _, b := range budgets {
		if err := f.c.Create(context.Background(), b); err != nil {
			t.Fatal(err)
		}
	}
	if data == nil {
		data = map[string]string{}
	}
	// The /api/budgets route holds the *Budgets pointer from when the server was made: change it in place.
	b := f.cat.Budgets
	b.Client, b.Namespace, b.Valkey = f.c, testNS, Valkey{Addr: fakeValkey(t, data)}
	b.Now = func() time.Time { return myBudgetNow }
}

func myBudgetOf(t *testing.T, f *viewsFixture, who *http.Cookie) (MyBudget, string) {
	t.Helper()
	r := do(t, f.h, "GET", "/api/me/budget", who, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("GET /api/me/budget: %d %s", r.Code, r.Body)
	}
	var out MyBudget
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatalf("answer is not JSON: %v: %s", err, r.Body)
	}
	return out, r.Body.String()
}

func limitAt(t *testing.T, b MyBudgetView, per, window, kind string) MyBudgetLimit {
	t.Helper()
	for _, l := range b.Limits {
		if l.Per == per && l.Window == window && l.Kind == kind {
			return l
		}
	}
	t.Fatalf("no %s %s %s limit in %+v", per, window, kind, b.Limits)
	return MyBudgetLimit{}
}

// myBudgetSession adds a session for an address and returns its cookie. The person ID is the fixture's when it knows one.
func (f *viewsFixture) myBudgetSession(t *testing.T, email, person, role string, groups ...string) *http.Cookie {
	t.Helper()
	s := Session{ID: randomString(), Sub: "sub-" + email, Email: email, Name: role, Role: role, Groups: groups, Person: person,
		Exp: time.Now().Add(time.Hour).Unix(), SignedIn: t0.Unix()}
	f.auth.Sessions.AddSession(s)
	return &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
}

// Every signed-in role reads their own Budgets of the groups in the session; the person and the groups come from the
// session only. No answer names another person or another group's use.
func TestMyBudgetRolesAndSessionOnly(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)})
	sales := aBudget("sales", v1.BudgetSpec{Group: "sales", GroupRequestsPerDay: ptr.To[int64](100)})
	data := map[string]string{
		myBudgetLimit(t, eng, "group", "requests", "day").Key(budgetDomain, "eng", "", myBudgetNow):         "5",
		myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "2",
		myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", ownerEmail, myBudgetNow):  "3",
		myBudgetLimit(t, sales, "group", "requests", "day").Key(budgetDomain, "sales", "", myBudgetNow):     "7",
	}
	f.setMyBudgets(t, data, eng, sales)
	// The owner is the agent owner (it owns f.agent). An agent has no budget count of its own.
	for _, tc := range []struct {
		name   string
		who    *http.Cookie
		want   int
		ownUse float64
	}{
		{"normal user", f.cookies["viewer"], 1, 2},
		{"agent owner", f.cookies["owner"], 1, 3},
		{"approver", f.cookies["approver"], 0, 0},
		{"admin", f.cookies["admin"], 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, body := myBudgetOf(t, f, tc.who)
			if len(got.Budgets) != tc.want || got.CountsMissing {
				t.Fatalf("budgets: %+v (%s)", got, body)
			}
			if tc.want == 1 {
				b := got.Budgets[0]
				if b.Group != "eng" || !b.Enforced {
					t.Fatalf("budget: %+v", b)
				}
				own := limitAt(t, b, "person", "day", "requests")
				if own.Used == nil || *own.Used != tc.ownUse || own.Percent == nil || *own.Percent != int(tc.ownUse*10) {
					t.Fatalf("own use: %+v", own)
				}
				grp := limitAt(t, b, "group", "day", "requests")
				if grp.State != "available" || grp.Limit != nil || grp.Used != nil || grp.Percent != nil {
					t.Fatalf("group limit leaks a value: %+v", grp)
				}
			}
			for _, other := range []string{viewerEmail, ownerEmail, "sales", "colleague", `"used":3`} {
				if tc.name == "normal user" && other == `"used":3` {
					continue
				}
				if tc.name == "agent owner" && other == `"used":3` {
					continue
				}
				if strings.Contains(body, other) {
					t.Errorf("answer holds %q: %s", other, body)
				}
			}
		})
	}
	for _, who := range []string{"viewer", "admin"} {
		body := do(t, f.h, "GET", "/api/me/budget", f.cookies[who], nil).Body.String()
		if strings.Contains(body, sales.Spec.Group) {
			t.Errorf("%s sees the sales budget: %s", who, body)
		}
	}
	// No session: 401.
	if r := do(t, f.h, "GET", "/api/me/budget", nil, nil); r.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d %s", r.Code, r.Body)
	}
	// A key instead of a session: 401.
	for _, hdr := range []http.Header{
		{"Authorization": {"Bearer ambit_aaaaaaaaaaaa_bbbbbbbbbbbbbbbbbbbbbbbb"}},
		{"X-Api-Key": {"ambit_aaaaaaaaaaaa_bbbbbbbbbbbbbbbbbbbbbbbb"}},
	} {
		req := httptest.NewRequest("GET", "/api/me/budget", nil)
		for k, v := range hdr {
			req.Header[k] = v
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%v: %d %s", hdr, w.Code, w.Body)
		}
	}
	// A parameter, header or body cannot ask for another person or group.
	req := httptest.NewRequest("GET", "/api/me/budget?groups=sales&email="+ownerEmail, strings.NewReader(`{"groups":["sales"],"email":"`+ownerEmail+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Groups", "sales")
	req.Header.Set("X-Email", ownerEmail)
	req.AddCookie(f.cookies["viewer"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	var got MyBudget
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || len(got.Budgets) != 1 || got.Budgets[0].Group != "eng" {
		t.Fatalf("request input changed the answer: %d %s", w.Code, w.Body)
	}
	own := limitAt(t, got.Budgets[0], "person", "day", "requests")
	if own.Used == nil || *own.Used != 2 {
		t.Fatalf("request input changed the own use: %+v %s", own, w.Body)
	}
}

// Every window and both kinds are listed in the order of the Budgets page; a group limit has a state only, and never its
// limit, use or percent. The person's own use is theirs only.
func TestMyBudgetFieldsAndLimits(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", allWindows)
	week := myBudgetLimit(t, eng, "user", "dollars", "week")
	month := myBudgetLimit(t, eng, "group", "dollars", "month")
	day := myBudgetLimit(t, eng, "group", "requests", "day")
	minute := myBudgetLimit(t, eng, "user", "requests", "minute")
	data := map[string]string{
		week.Key(budgetDomain, "eng", viewerEmail, myBudgetNow):   myBudgetUnits(week, 4),
		week.Key(budgetDomain, "eng", colleague, myBudgetNow):     myBudgetUnits(week, 37),
		month.Key(budgetDomain, "eng", "", myBudgetNow):           myBudgetUnits(month, 1200),
		day.Key(budgetDomain, "eng", "", myBudgetNow):             "120",
		minute.Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "4",
		minute.Key(budgetDomain, "eng", colleague, myBudgetNow):   "37",
	}
	f.setMyBudgets(t, data, eng)
	got, body := myBudgetOf(t, f, f.cookies["viewer"])
	if len(got.Budgets) != 1 {
		t.Fatalf("%s", body)
	}
	b := got.Budgets[0]
	if len(b.Limits) != 4 {
		t.Fatalf("limits: %+v", b.Limits)
	}
	wantOrder := [][3]string{{"group", "month", "dollars"}, {"person", "week", "dollars"}, {"group", "day", "requests"}, {"person", "minute", "requests"}}
	for i, w := range wantOrder {
		l := b.Limits[i]
		if l.Per != w[0] || l.Window != w[1] || l.Kind != w[2] {
			t.Errorf("limit %d = %s %s %s, want %v", i, l.Per, l.Window, l.Kind, w)
		}
	}
	if l := limitAt(t, b, "person", "week", "dollars"); l.Limit == nil || *l.Limit != 50 || l.Used == nil || *l.Used != 4 || l.Percent == nil || *l.Percent != 8 ||
		!l.ResetsAt.Equal(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)) || l.State != "" {
		t.Errorf("week person limit: %+v", l)
	}
	if l := limitAt(t, b, "person", "minute", "requests"); l.Limit == nil || *l.Limit != 10 || l.Used == nil || *l.Used != 4 || l.Percent == nil || *l.Percent != 40 ||
		!l.ResetsAt.Equal(time.Date(2026, 12, 23, 13, 1, 0, 0, time.UTC)) {
		t.Errorf("minute person limit: %+v", l)
	}
	if l := limitAt(t, b, "group", "month", "dollars"); l.State != "available" || l.Limit != nil || l.Used != nil || l.Percent != nil ||
		!l.ResetsAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("month group limit: %+v", l)
	}
	if l := limitAt(t, b, "group", "day", "requests"); l.State != "available" || l.Limit != nil || l.Used != nil || l.Percent != nil ||
		!l.ResetsAt.Equal(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("day group limit: %+v", l)
	}
	// The raw JSON of a group limit has no amount, percent or limit value at all.
	var raw struct {
		Budgets []struct {
			Limits []map[string]any `json:"limits"`
		} `json:"budgets"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	for _, l := range raw.Budgets[0].Limits {
		if l["per"] != "group" {
			continue
		}
		for _, forbidden := range []string{"limit", "used", "percent"} {
			if _, ok := l[forbidden]; ok {
				t.Errorf("group limit has %q: %v", forbidden, l)
			}
		}
	}
	for _, other := range []string{colleague, `"users"`, ":37,"} {
		if strings.Contains(body, other) {
			t.Errorf("answer holds %q: %s", other, body)
		}
	}
}

func TestMyBudgetGroupStates(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), GroupDollarsPerDay: "50"})
	req := myBudgetLimit(t, eng, "group", "requests", "day")
	dollars := myBudgetLimit(t, eng, "group", "dollars", "day")
	f.setMyBudgets(t, map[string]string{}, eng)
	for _, tc := range []struct {
		used, dollarsUsed int64
		want              string
	}{
		{79, 39, "available"},
		{80, 40, "almost used"},
		{99, 40, "almost used"},
		{100, 50, "reached"},
		{150, 60, "reached"},
	} {
		data := map[string]string{
			req.Key(budgetDomain, "eng", "", myBudgetNow):     strconv.FormatInt(tc.used, 10),
			dollars.Key(budgetDomain, "eng", "", myBudgetNow): myBudgetUnits(dollars, float64(tc.dollarsUsed)),
		}
		f.cat.Budgets.Valkey = Valkey{Addr: fakeValkey(t, data)}
		got, body := myBudgetOf(t, f, f.cookies["viewer"])
		if l := limitAt(t, got.Budgets[0], "group", "day", "requests"); l.State != tc.want {
			t.Errorf("requests used %d: state %q, want %q (%s)", tc.used, l.State, tc.want, body)
		}
		if l := limitAt(t, got.Budgets[0], "group", "day", "dollars"); l.State != tc.want {
			t.Errorf("dollars used %d: state %q, want %q", tc.dollarsUsed, l.State, tc.want)
		}
	}
}

// A store that does not answer says the use is unknown: no state, no used and no percent, never 0.
func TestMyBudgetStoreUnreachable(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)})
	f.setMyBudgets(t, map[string]string{}, eng)
	f.cat.Budgets.Valkey = Valkey{Addr: "127.0.0.1:1"}
	got, body := myBudgetOf(t, f, f.cookies["viewer"])
	if len(got.Budgets) != 1 || !got.CountsMissing {
		t.Fatalf("answer: %+v (%s)", got, body)
	}
	b := got.Budgets[0]
	if l := limitAt(t, b, "person", "day", "requests"); l.Used != nil || l.Percent != nil || l.Limit == nil {
		t.Errorf("person limit shows a use: %+v", l)
	}
	if l := limitAt(t, b, "group", "day", "requests"); l.State != "" || l.Used != nil || l.Percent != nil {
		t.Errorf("group limit shows a state: %+v", l)
	}
	for _, forbidden := range []string{`"used":0`, `"percent":0`, `"state":`, `"available"`, `"reached"`} {
		if strings.Contains(body, forbidden) {
			t.Errorf("answer holds %q: %s", forbidden, body)
		}
	}
}

// A Budget whose limits the gateway does not take is not enforced, and its admin-only reason is not sent. Its counters
// are not read: the limits have no used, percent or state (never 0 or available).
func TestMyBudgetNotEnforcedWithoutReason(t *testing.T) {
	f := newViewsFixture(t)
	ten := v1.BudgetSpec{Group: "ops", GroupRequestsPerDay: ptr.To[int64](10), UserRequestsPerDay: ptr.To[int64](5),
		GroupDollarsPerDay: "10", UserDollarsPerDay: "5", GroupDollarsPerWeek: "50", UserDollarsPerWeek: "20",
		GroupDollarsPerMonth: "100", UserDollarsPerMonth: "50", GroupRequestsPerMinute: ptr.To[int64](50), UserRequestsPerMinute: ptr.To[int64](10)}
	first := aBudget("aaa", ten)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10),
		GroupDollarsPerDay: "10", UserDollarsPerDay: "5", GroupDollarsPerWeek: "50", UserDollarsPerWeek: "20",
		GroupDollarsPerMonth: "100", UserDollarsPerMonth: "50"})
	eng.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "TooManyLimits", Message: "not enforced: admin-only reason"}}
	f.setMyBudgets(t, map[string]string{}, first, eng)
	store, addr := newFakeStore(t, nil)
	f.cat.Budgets.Valkey = Valkey{Addr: addr}
	got, body := myBudgetOf(t, f, f.cookies["viewer"])
	if len(got.Budgets) != 1 || got.Budgets[0].Group != "eng" || got.Budgets[0].Enforced || len(got.Budgets[0].Limits) != 8 {
		t.Fatalf("answer: %+v (%s)", got, body)
	}
	for _, l := range got.Budgets[0].Limits {
		if l.Used != nil || l.Percent != nil || l.State != "" || l.CountedSince != nil {
			t.Errorf("not-enforced limit has a count: %+v", l)
		}
	}
	if mgets := store.named("MGET"); len(mgets) != 0 {
		t.Errorf("the counters of a not-enforced Budget were read: %v", mgets)
	}
	for _, forbidden := range []string{"admin-only", "TooManyLimits", "not enforced:", "message", "reason", `"used":0`, `"percent":0`, `"state":`, `"available"`} {
		if strings.Contains(body, forbidden) {
			t.Errorf("answer holds %q: %s", forbidden, body)
		}
	}
}

// Two people in one group and a person in several groups: each reads their own use only, and the effective Budget of each
// group of the session is listed once.
func TestMyBudgetSeveralGroupsAndTwoPeopleOneGroup(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	engDup := aBudget("eng-2", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](99)})
	sales := aBudget("sales", v1.BudgetSpec{Group: "sales", UserRequestsPerDay: ptr.To[int64](10)})
	ops := aBudget("ops", v1.BudgetSpec{Group: "ops", UserRequestsPerDay: ptr.To[int64](10)})
	engUser := myBudgetLimit(t, eng, "user", "requests", "day")
	salesUser := myBudgetLimit(t, sales, "user", "requests", "day")
	opsUser := myBudgetLimit(t, ops, "user", "requests", "day")
	data := map[string]string{
		engUser.Key(budgetDomain, "eng", "both@example.com", myBudgetNow):     "4",
		engUser.Key(budgetDomain, "eng", viewerEmail, myBudgetNow):            "2",
		engUser.Key(budgetDomain, "eng", ownerEmail, myBudgetNow):             "3",
		salesUser.Key(budgetDomain, "sales", "both@example.com", myBudgetNow): "6",
		opsUser.Key(budgetDomain, "ops", "both@example.com", myBudgetNow):     "8",
	}
	f.setMyBudgets(t, data, eng, engDup, sales, ops)
	both := f.myBudgetSession(t, "both@example.com", "", RoleViewer, "sales", "eng")
	got, body := myBudgetOf(t, f, both)
	if len(got.Budgets) != 2 || got.Budgets[0].Group != "eng" || got.Budgets[1].Group != "sales" {
		t.Fatalf("several groups: %+v (%s)", got, body)
	}
	if l := limitAt(t, got.Budgets[0], "person", "day", "requests"); l.Limit == nil || *l.Limit != 10 || l.Used == nil || *l.Used != 4 {
		t.Errorf("eng budget is not the effective one or has the wrong use: %+v", l)
	}
	if l := limitAt(t, got.Budgets[1], "person", "day", "requests"); l.Used == nil || *l.Used != 6 {
		t.Errorf("sales use: %+v", l)
	}
	if strings.Contains(body, "ops") || strings.Contains(body, `"used":8`) {
		t.Errorf("ops budget leaked: %s", body)
	}
	// The viewer and owner are in the same group; neither reads the other's use.
	if l := limitAt(t, mustMyBudget(t, f, f.cookies["viewer"]), "person", "day", "requests"); *l.Used != 2 {
		t.Errorf("viewer use: %+v", l)
	}
	if l := limitAt(t, mustMyBudget(t, f, f.cookies["owner"]), "person", "day", "requests"); *l.Used != 3 {
		t.Errorf("owner use: %+v", l)
	}
}

func mustMyBudget(t *testing.T, f *viewsFixture, who *http.Cookie) MyBudgetView {
	t.Helper()
	got, body := myBudgetOf(t, f, who)
	if len(got.Budgets) != 1 {
		t.Fatalf("budgets: %+v (%s)", got, body)
	}
	return got.Budgets[0]
}

// The groups come from the session from sign-in: a group removed at the identity provider still applies until the next
// sign-in, and after a sign-in without it the Budget is gone.
func TestMyBudgetGroupRemovedSinceLastSignIn(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)})
	f.setMyBudgets(t, map[string]string{}, eng)
	before := f.myBudgetSession(t, "moved@example.com", "", RoleViewer, "eng")
	if got, body := myBudgetOf(t, f, before); len(got.Budgets) != 1 || got.Budgets[0].Group != "eng" {
		t.Fatalf("session before the next sign-in: %+v (%s)", got, body)
	}
	after := f.myBudgetSession(t, "moved@example.com", "", RoleViewer)
	if got, body := myBudgetOf(t, f, after); len(got.Budgets) != 0 {
		t.Fatalf("session after the group was removed: %+v (%s)", got, body)
	}
}

// A window in which an earlier holder of the address used the counter is not this person's use. Windows that began after
// the move are.
func TestMyBudgetEarlierHolderOfTheAddress(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", allWindows)
	week := myBudgetLimit(t, eng, "user", "dollars", "week")
	minute := myBudgetLimit(t, eng, "user", "requests", "minute")
	data := map[string]string{
		week.Key(budgetDomain, "eng", viewerEmail, myBudgetNow):   myBudgetUnits(week, 4),
		minute.Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "4",
	}
	f.setMyBudgets(t, data, eng)
	f.move(t, viewerEmail, time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)) // yesterday: in this week, before this minute
	next := f.myBudgetSession(t, viewerEmail, nextPerson, RoleViewer, "eng")
	got, body := myBudgetOf(t, f, next)
	if len(got.Budgets) != 1 {
		t.Fatalf("%s", body)
	}
	if l := limitAt(t, got.Budgets[0], "person", "week", "dollars"); l.Used != nil || l.Percent != nil {
		t.Errorf("week use of an earlier holder shown: %+v (%s)", l, body)
	}
	if l := limitAt(t, got.Budgets[0], "person", "minute", "requests"); l.Used == nil || *l.Used != 4 {
		t.Errorf("minute use after the move hidden: %+v", l)
	}
}

// #1259: a hostile group name or email cannot reach another person's count or show a person on another group's card.
func TestMyBudgetHostileGroupNameAndEmail(t *testing.T) {
	t.Run("group named like another group's person key", func(t *testing.T) {
		f := newViewsFixture(t)
		eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)})
		hostile := aBudget("hostile", v1.BudgetSpec{Group: "eng_user_alice@example.com", GroupRequestsPerDay: ptr.To[int64](100)})
		alice := "alice@example.com"
		key := myBudgetLimit(t, hostile, "group", "requests", "day").Key(budgetDomain, hostile.Spec.Group, "", myBudgetNow)
		if key != myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", alice, myBudgetNow) {
			t.Fatal("the test setup did not collide the keys")
		}
		f.setMyBudgets(t, map[string]string{key: "77"}, eng, hostile)
		// Alice's own person limit must not read the hostile group's total.
		aliceCookie := f.myBudgetSession(t, alice, "", RoleViewer, "eng")
		got, body := myBudgetOf(t, f, aliceCookie)
		if l := limitAt(t, got.Budgets[0], "person", "day", "requests"); l.Used != nil || l.Percent != nil {
			t.Errorf("Alice's own limit read another group's count: %+v (%s)", l, body)
		}
		if strings.Contains(body, "77") {
			t.Errorf("Alice's answer holds the hostile group's count: %s", body)
		}
		// The hostile group's state is also unknown: its key can be Alice's user key.
		hostileCookie := f.myBudgetSession(t, "bob@example.com", "", RoleViewer, hostile.Spec.Group)
		got, body = myBudgetOf(t, f, hostileCookie)
		if l := limitAt(t, got.Budgets[0], "group", "day", "requests"); l.State != "" {
			t.Errorf("hostile group's state was read from a colliding key: %+v (%s)", l, body)
		}
		if strings.Contains(body, "77") {
			t.Errorf("hostile group's answer holds a personal count: %s", body)
		}
		// On the admin page both enforced limits that can write the key show the use as not known, not 0 or 77.
		views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
		for _, v := range views {
			switch v.Group {
			case "eng":
				l := limitAtBudget(t, v, "person", "day", "requests")
				if !l.Unknown || l.Used != nil || len(l.Users) != 0 {
					t.Errorf("eng limit shows a count instead of unknown: %+v", l)
				}
			case hostile.Spec.Group:
				l := limitAtBudget(t, v, "group", "day", "requests")
				if !l.Unknown || l.Used != nil || l.Percent != nil {
					t.Errorf("hostile group's limit shows a count instead of unknown: %+v", l)
				}
			}
		}
	})
	t.Run("group eng_spend_week_user_ops next to eng", func(t *testing.T) {
		f := newViewsFixture(t)
		eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupDollarsPerWeek: "50", UserDollarsPerWeek: "50"})
		hostile := aBudget("hostile", v1.BudgetSpec{Group: "eng_spend_week_user_ops", GroupDollarsPerWeek: "100"})
		l := myBudgetLimit(t, hostile, "group", "dollars", "week")
		key := l.Key(budgetDomain, hostile.Spec.Group, "", myBudgetNow)
		if key != myBudgetLimit(t, eng, "user", "dollars", "week").Key(budgetDomain, "eng", "ops", myBudgetNow) {
			t.Fatal("the test setup did not collide the keys")
		}
		f.setMyBudgets(t, map[string]string{key: myBudgetUnits(l, 10)}, eng, hostile)
		views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
		for _, v := range views {
			switch v.Group {
			case "eng":
				lim := limitAtBudget(t, v, "person", "week", "dollars")
				if !lim.Unknown || len(lim.Users) != 0 {
					t.Errorf("eng shows a count instead of unknown for the shared key: %+v", lim)
				}
			case hostile.Spec.Group:
				lim := limitAtBudget(t, v, "group", "week", "dollars")
				if !lim.Unknown || lim.Used != nil || lim.Percent != nil {
					t.Errorf("hostile group's limit shows a count instead of unknown: %+v", lim)
				}
			}
		}
	})
	t.Run("hostile email of one person matches the user key of another", func(t *testing.T) {
		f := newViewsFixture(t)
		alice := "alice_user_bob@example.com"
		bob := "bob@example.com"
		eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
		other := aBudget("other", v1.BudgetSpec{Group: "eng_user_alice", UserRequestsPerDay: ptr.To[int64](10)})
		key := myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", alice, myBudgetNow)
		if key != myBudgetLimit(t, other, "user", "requests", "day").Key(budgetDomain, other.Spec.Group, bob, myBudgetNow) {
			t.Fatal("the test setup did not collide the keys")
		}
		f.setMyBudgets(t, map[string]string{key: "42"}, eng, other)
		for _, tc := range []struct{ email, group string }{{alice, "eng"}, {bob, other.Spec.Group}} {
			cookie := f.myBudgetSession(t, tc.email, "", RoleViewer, tc.group)
			got, body := myBudgetOf(t, f, cookie)
			if l := limitAt(t, got.Budgets[0], "person", "day", "requests"); l.Used != nil || l.Percent != nil {
				t.Errorf("%s (%s) read the shared key: %+v", tc.email, tc.group, l)
			}
			if strings.Contains(body, "42") {
				t.Errorf("%s (%s) answer holds the shared count: %s", tc.email, tc.group, body)
			}
		}
		views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
		for _, v := range views {
			if v.Group != "eng" {
				continue
			}
			for _, lim := range v.Limits {
				for _, u := range lim.Users {
					if u.Email == alice && u.Used == 42 {
						t.Errorf("eng shows Alice with the shared key's count: %+v", u)
					}
				}
			}
		}
	})
}

// limits.enabled=false: the route is still there and answers an empty list, so the Overview shows the "no Budget applies"
// line instead of an error.
func TestMyBudgetWithoutLimits(t *testing.T) {
	f := newViewsFixture(t)
	h := NewServer(f.auth, testSPA, LoginOptions{}, &Catalog{Client: f.c, Namespace: testNS})
	r := do(t, h, "GET", "/api/me/budget", f.cookies["viewer"], nil)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"budgets":[]`) || !strings.Contains(r.Body.String(), `"countsMissing":false`) {
		t.Fatalf("without limits: %d %s", r.Code, r.Body)
	}
	var got MyBudget
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil || len(got.Budgets) != 0 || got.CountsMissing {
		t.Fatalf("without limits: %+v %v", got, err)
	}
}

// A longer group name with only a person limit must not take a real limit's key through one of the four daily display
// patterns: the admin Budgets page still shows the person in the shorter group, and the person's own use is known.
func TestMyBudgetLongerGroupWithOnlyPersonLimit(t *testing.T) {
	f := newViewsFixture(t)
	alice := "alice@example.com"
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	longer := aBudget("longer", v1.BudgetSpec{Group: "eng_user_alice@example.com", UserDollarsPerMonth: "5"})
	key := myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", alice, myBudgetNow)
	display := limitlist.Limit{Scope: "group", What: limitlist.Requests, Window: limitlist.Day, GroupKey: "group"}.Key(budgetDomain, longer.Spec.Group, "", myBudgetNow)
	if key != display {
		t.Fatal("the test setup did not collide the key with the longer group's display pattern")
	}
	f.setMyBudgets(t, map[string]string{key: "4"}, eng, longer)
	views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
	foundEng := false
	for _, v := range views {
		switch v.Group {
		case "eng":
			l := limitAtBudget(t, v, "person", "day", "requests")
			if len(l.Users) != 1 || l.Users[0].Email != alice || l.Users[0].Used != 4 {
				t.Errorf("eng does not show Alice: %+v", l.Users)
			}
			foundEng = true
		case longer.Spec.Group:
			for _, l := range v.Limits {
				for _, u := range l.Users {
					if u.Email == alice {
						t.Errorf("the longer group took Alice's key: %+v", u)
					}
				}
			}
		}
	}
	if !foundEng {
		t.Fatalf("no eng budget in %+v", views)
	}
	cookie := f.myBudgetSession(t, alice, "", RoleViewer, "eng")
	got, body := myBudgetOf(t, f, cookie)
	if l := limitAt(t, got.Budgets[0], "person", "day", "requests"); l.Used == nil || *l.Used != 4 {
		t.Errorf("Alice's own use was hidden or wrong: %+v (%s)", l, body)
	}
}

// When the present holder of an address was erased, the owner record and the erasure marks are read directly: windows in
// which an earlier or erased holder used the address are unknown, and only windows after the erasure can show use.
func TestMyBudgetErasedHolderOfTheAddress(t *testing.T) {
	ctx := context.Background()
	newMarks := func(t *testing.T) *CaptureKeys {
		t.Helper()
		marks := &CaptureKeys{Kube: kubefake.NewClientset(), Namespace: testNS}
		if _, err := marks.EnsureSalt(ctx); err != nil {
			t.Fatal(err)
		}
		return marks
	}
	mark := func(t *testing.T, marks *CaptureKeys, email string, from, to time.Time) {
		t.Helper()
		h, err := marks.SubjectHash(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		if err := marks.MarkErasedPeriod(ctx, h, from, to); err != nil {
			t.Fatal(err)
		}
	}
	moved := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	t.Run("present holder erased", func(t *testing.T) {
		f := newViewsFixture(t)
		marks := newMarks(t)
		f.cat.Erased = marks
		eng := aBudget("eng", allWindows)
		week := myBudgetLimit(t, eng, "user", "dollars", "week")
		minute := myBudgetLimit(t, eng, "user", "requests", "minute")
		data := map[string]string{
			week.Key(budgetDomain, "eng", viewerEmail, myBudgetNow):   myBudgetUnits(week, 4),
			minute.Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "4",
		}
		f.setMyBudgets(t, data, eng)
		f.move(t, viewerEmail, moved)
		mark(t, marks, viewerEmail, moved, myBudgetNow)
		current := f.myBudgetSession(t, viewerEmail, nextPerson, RoleViewer, "eng")
		got, body := myBudgetOf(t, f, current)
		if len(got.Budgets) != 1 {
			t.Fatalf("%s", body)
		}
		if l := limitAt(t, got.Budgets[0], "person", "week", "dollars"); l.Used != nil || l.Percent != nil {
			t.Errorf("week use with an erased holder shown: %+v (%s)", l, body)
		}
		if l := limitAt(t, got.Budgets[0], "person", "minute", "requests"); l.Used != nil || l.Percent != nil {
			t.Errorf("minute use inside the erased holder's period shown: %+v (%s)", l, body)
		}
	})
	t.Run("earlier holder erased", func(t *testing.T) {
		f := newViewsFixture(t)
		marks := newMarks(t)
		f.cat.Erased = marks
		eng := aBudget("eng", allWindows)
		week := myBudgetLimit(t, eng, "user", "dollars", "week")
		minute := myBudgetLimit(t, eng, "user", "requests", "minute")
		data := map[string]string{
			week.Key(budgetDomain, "eng", viewerEmail, myBudgetNow):   myBudgetUnits(week, 4),
			minute.Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "4",
		}
		f.setMyBudgets(t, data, eng)
		f.move(t, viewerEmail, moved)
		mark(t, marks, viewerEmail, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), moved)
		current := f.myBudgetSession(t, viewerEmail, nextPerson, RoleViewer, "eng")
		got, body := myBudgetOf(t, f, current)
		if l := limitAt(t, got.Budgets[0], "person", "week", "dollars"); l.Used != nil || l.Percent != nil {
			t.Errorf("week use with an erased earlier holder shown: %+v (%s)", l, body)
		}
		if l := limitAt(t, got.Budgets[0], "person", "minute", "requests"); l.Used == nil || *l.Used != 4 {
			t.Errorf("minute use after the earlier holder hidden: %+v (%s)", l, body)
		}
	})
}

func limitAtBudget(t *testing.T, v BudgetView, per, window, kind string) BudgetLimit {
	t.Helper()
	for _, l := range v.Limits {
		if l.Per == per && l.Window == window && l.Kind == kind {
			return l
		}
	}
	t.Fatalf("no %s %s %s limit in %+v", per, window, kind, v.Limits)
	return BudgetLimit{}
}

// The new endpoint reads the exact key of this person and window with MGET, never with SCAN.
func TestMyBudgetReadsExactKeysWithoutScan(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)})
	if err := f.c.Create(context.Background(), eng); err != nil {
		t.Fatal(err)
	}
	store, addr := newFakeStore(t, map[string]string{
		myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "3",
	})
	f.cat.Budgets.Valkey, f.cat.Budgets.Now = Valkey{Addr: addr}, func() time.Time { return myBudgetNow }
	if _, body := myBudgetOf(t, f, f.cookies["viewer"]); !strings.Contains(body, `"used":3`) {
		t.Fatalf("own use not read: %s", body)
	}
	if scans := store.named("SCAN"); len(scans) != 0 {
		t.Errorf("the endpoint scanned the store: %v", scans)
	}
	if sets := store.named("SET"); len(sets) != 0 {
		t.Errorf("the endpoint wrote to the store: %v", sets)
	}
	mgets := store.named("MGET")
	if len(mgets) != 1 || !strings.Contains(mgets[0], "ambit-llm_group_eng_") || !strings.Contains(mgets[0], "ambit-llm_group_eng_user_"+viewerEmail+"_") ||
		!strings.Contains(mgets[0], countersSinceKey) {
		t.Errorf("MGET of exact keys: %v", mgets)
	}
}

// A store that was emptied inside a window: each limit carries countedSince after the window began, and the page shows
// the same Counted since sentence as the Budgets page. The minute began after the store was emptied, so it has none.
func TestMyBudgetCountedSince(t *testing.T) {
	f := newViewsFixture(t)
	eng := aBudget("eng", allWindows)
	week := myBudgetLimit(t, eng, "user", "dollars", "week")
	month := myBudgetLimit(t, eng, "group", "dollars", "month")
	day := myBudgetLimit(t, eng, "group", "requests", "day")
	minute := myBudgetLimit(t, eng, "user", "requests", "minute")
	since := time.Date(2026, 12, 23, 12, 0, 30, 0, time.UTC) // after month, week and day began, before this minute
	data := map[string]string{
		countersSinceKey: strconv.FormatInt(since.Unix(), 10),
		week.Key(budgetDomain, "eng", viewerEmail, myBudgetNow):   myBudgetUnits(week, 4),
		month.Key(budgetDomain, "eng", "", myBudgetNow):           myBudgetUnits(month, 1200),
		day.Key(budgetDomain, "eng", "", myBudgetNow):             "120",
		minute.Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "0",
	}
	f.setMyBudgets(t, data, eng)
	got, body := myBudgetOf(t, f, f.cookies["viewer"])
	if len(got.Budgets) != 1 || got.CountsMissing {
		t.Fatalf("%s", body)
	}
	for _, key := range [][3]string{{"group", "month", "dollars"}, {"person", "week", "dollars"}, {"group", "day", "requests"}} {
		l := limitAt(t, got.Budgets[0], key[0], key[1], key[2])
		if l.CountedSince == nil || !l.CountedSince.Equal(since) {
			t.Errorf("%v countedSince = %v, want %v", key, l.CountedSince, since)
		}
	}
	if l := limitAt(t, got.Budgets[0], "person", "minute", "requests"); l.CountedSince != nil {
		t.Errorf("minute countedSince = %v, want none", l.CountedSince)
	}
	if !strings.Contains(body, `"countedSince":"2026-12-23T12:00:30Z"`) {
		t.Errorf("answer has no countedSince: %s", body)
	}
}

// Finding 1: the own-budget route reads the pubkeys ConfigMap only when an enforced Budget with a person limit applies to
// the session's groups, once for 40 calls at the same time, and never for a person without a Budget.
func TestMyBudgetErasureReadIsConditionalAndCached(t *testing.T) {
	ctx := context.Background()
	kube := kubefake.NewClientset()
	var reads atomic.Int32
	kube.PrependReactor("get", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetName() == capture.PubKeysConfigMap {
			reads.Add(1)
		}
		return false, nil, nil
	})
	marks := &CaptureKeys{Kube: kube, Namespace: testNS}
	if _, err := marks.EnsureSalt(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := marks.SubjectHash(ctx, viewerEmail)
	if err != nil {
		t.Fatal(err)
	}
	if err := marks.MarkErasedPeriod(ctx, h, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	f := newViewsFixture(t)
	f.cat.Erased = &CaptureKeys{Kube: kube, Namespace: testNS}
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	f.setMyBudgets(t, map[string]string{}, eng)
	f.oauthSignIn(t, viewerEmail, "eng")
	reads.Store(0)
	var wg sync.WaitGroup
	codes := make(chan int, 40)
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/api/me/budget", nil)
			req.AddCookie(f.cookies["viewer"])
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Errorf("call answered %d", code)
		}
	}
	if got := reads.Load(); got != 1 {
		t.Errorf("40 calls at the same time read the pubkeys ConfigMap %d times, want 1", got)
	}
	// A person with no Budget reads it not at all.
	noBudget := newViewsFixture(t)
	noBudget.cat.Erased = &CaptureKeys{Kube: kube, Namespace: testNS}
	reads.Store(0)
	for range 40 {
		if got, body := myBudgetOf(t, noBudget, noBudget.cookies["viewer"]); len(got.Budgets) != 0 {
			t.Fatalf("without a Budget: %s", body)
		}
	}
	if got := reads.Load(); got != 0 {
		t.Errorf("a person without a Budget read the pubkeys ConfigMap %d times, want 0", got)
	}
	// A Budget with only a group limit, or one that is not enforced, reads it not at all either.
	groupOnly := newViewsFixture(t)
	groupOnly.cat.Erased = &CaptureKeys{Kube: kube, Namespace: testNS}
	b := aBudget("eng", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](10)})
	groupOnly.setMyBudgets(t, map[string]string{}, b)
	reads.Store(0)
	if got, body := myBudgetOf(t, groupOnly, groupOnly.cookies["viewer"]); len(got.Budgets) != 1 {
		t.Fatalf("group only: %s", body)
	}
	if got := reads.Load(); got != 0 {
		t.Errorf("a group-only Budget read the pubkeys ConfigMap %d times, want 0", got)
	}
	ten := v1.BudgetSpec{Group: "ops", GroupRequestsPerDay: ptr.To[int64](10), UserRequestsPerDay: ptr.To[int64](5),
		GroupDollarsPerDay: "10", UserDollarsPerDay: "5", GroupDollarsPerWeek: "50", UserDollarsPerWeek: "20",
		GroupDollarsPerMonth: "100", UserDollarsPerMonth: "50", GroupRequestsPerMinute: ptr.To[int64](50), UserRequestsPerMinute: ptr.To[int64](10)}
	notEnforced := newViewsFixture(t)
	notEnforced.cat.Erased = &CaptureKeys{Kube: kube, Namespace: testNS}
	off := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10), GroupDollarsPerDay: "1", UserDollarsPerDay: "1",
		GroupDollarsPerWeek: "1", UserDollarsPerWeek: "1", GroupDollarsPerMonth: "1", UserDollarsPerMonth: "1"})
	notEnforced.setMyBudgets(t, map[string]string{}, aBudget("aaa", ten), off)
	reads.Store(0)
	if got, body := myBudgetOf(t, notEnforced, notEnforced.cookies["viewer"]); len(got.Budgets) != 1 || got.Budgets[0].Enforced {
		t.Fatalf("not enforced: %s", body)
	}
	if got := reads.Load(); got != 0 {
		t.Errorf("a not-enforced Budget read the pubkeys ConfigMap %d times, want 0", got)
	}
}

// A failed read of the pubkeys ConfigMap is remembered for about 5 seconds too: 60 calls at once make one read, and
// after 5 seconds the next call reads again.
func TestMyBudgetErasureFailureIsCached(t *testing.T) {
	f := newViewsFixture(t)
	kube := kubefake.NewClientset()
	var reads atomic.Int32
	kube.PrependReactor("get", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetName() == capture.PubKeysConfigMap {
			reads.Add(1)
			return true, nil, errors.New("the pubkeys ConfigMap is not readable")
		}
		return false, nil, nil
	})
	f.cat.Erased = &CaptureKeys{Kube: kube, Namespace: testNS}
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	f.setMyBudgets(t, map[string]string{}, eng)
	f.oauthSignIn(t, viewerEmail, "eng")
	reads.Store(0)
	var wg sync.WaitGroup
	codes := make(chan int, 60)
	for range 60 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/api/me/budget", nil)
			req.AddCookie(f.cookies["viewer"])
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Errorf("call answered %d", code)
		}
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("60 calls with a failing reader read the pubkeys ConfigMap %d times, want 1", got)
	}
	time.Sleep(5*time.Second + 100*time.Millisecond)
	if got, body := myBudgetOf(t, f, f.cookies["viewer"]); len(got.Budgets) != 1 {
		t.Fatalf("after the failure expires: %s", body)
	}
	if got := reads.Load(); got != 2 {
		t.Errorf("after 5 seconds the next call read the pubkeys ConfigMap %d times, want 2", got)
	}
}

// Finding 2: two enforced limits that can write the same key show the use as not known on both Budgets cards and on the
// person page, not 0; when the other Budget is not enforced, the enforced limit shows the person's use.
func TestBudgetViewTwoEnforcedLimitsOneKey(t *testing.T) {
	f := newViewsFixture(t)
	f.oauthSignIn(t, viewerEmail, "eng")
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	other := aBudget("other", v1.BudgetSpec{Group: "eng_user_viewer@example.com", GroupRequestsPerDay: ptr.To[int64](100)})
	key := myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", viewerEmail, myBudgetNow)
	if key != myBudgetLimit(t, other, "group", "requests", "day").Key(budgetDomain, other.Spec.Group, "", myBudgetNow) {
		t.Fatal("the test setup did not collide the keys")
	}
	f.setMyBudgets(t, map[string]string{key: "50"}, eng, other)
	views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
	for _, v := range views {
		var l BudgetLimit
		switch v.Group {
		case "eng":
			l = limitAtBudget(t, v, "person", "day", "requests")
		case other.Spec.Group:
			l = limitAtBudget(t, v, "group", "day", "requests")
		default:
			continue
		}
		if !l.Unknown || l.Used != nil || l.Percent != nil || len(l.Users) != 0 {
			t.Errorf("%s limit shows a count instead of unknown: %+v", v.Group, l)
		}
		if v.CountsMissing {
			t.Errorf("%s says the store is unreachable", v.Group)
		}
	}
	// The person page of the viewer shows the use as not known, not 0.
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || p.Budgets[0].Limits[0].Used != nil || !p.Budgets[0].Limits[0].Unknown ||
		useLines(p.Budgets[0].Limits) != "day requests person of 10: not known, resets 12-24 00:00" {
		t.Fatalf("person page: %s", body)
	}
}

// Two enforced Budgets whose names can collide (eng and eng_user with a person limit, or eng and eng_user_x with a group
// limit) must not mark a limit unknown when no shared key is in the store: the Budgets page and the person pages show 4
// and 9.
func TestBudgetViewNoFalseUnknownWithoutSharedKey(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other *v1.Budget
	}{
		{"each person", aBudget("eng-user", v1.BudgetSpec{Group: "eng_user", UserRequestsPerDay: ptr.To[int64](10)})},
		{"whole group", aBudget("eng-user-x", v1.BudgetSpec{Group: "eng_user_x", GroupRequestsPerDay: ptr.To[int64](100)})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newViewsFixture(t)
			f.oauthSignIn(t, viewerEmail, "eng")
			f.oauthSignIn(t, ownerEmail, "eng")
			eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
			user := myBudgetLimit(t, eng, "user", "requests", "day")
			data := map[string]string{
				user.Key(budgetDomain, "eng", viewerEmail, myBudgetNow): "4",
				user.Key(budgetDomain, "eng", ownerEmail, myBudgetNow):  "9",
			}
			f.setMyBudgets(t, data, eng, tc.other)
			views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
			found := false
			for _, v := range views {
				if v.Group != "eng" {
					continue
				}
				found = true
				l := limitAtBudget(t, v, "person", "day", "requests")
				if l.Unknown {
					t.Errorf("eng marked unknown without a shared key: %+v", l)
				}
				got := map[string]int64{}
				for _, u := range l.Users {
					got[u.Email] = int64(u.Used)
				}
				if len(got) != 2 || got[viewerEmail] != 4 || got[ownerEmail] != 9 {
					t.Errorf("eng users = %v, want 4 and 9: %+v", got, l.Users)
				}
			}
			if !found {
				t.Fatalf("no eng budget in %+v", views)
			}
			for email, want := range map[string]string{
				viewerEmail: "day requests person of 10: 4 (40%), resets 12-24 00:00",
				ownerEmail:  "day requests person of 10: 9 (90%), resets 12-24 00:00",
			} {
				_, p, body := f.personPage(t, f.person[email])
				if len(p.Budgets) != 1 || useLines(p.Budgets[0].Limits) != want {
					t.Errorf("person page %s: %s", email, body)
				}
			}
		})
	}
}

// A shared key in the store marks its limit unknown, but the other people of a person limit stay in the list and on
// their own person page; only this person, who is not in the list, is not known.
func TestBudgetViewSharedKeyKeepsOtherPeople(t *testing.T) {
	f := newViewsFixture(t)
	f.oauthSignIn(t, viewerEmail, "eng")
	f.oauthSignIn(t, ownerEmail, "eng")
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	other := aBudget("other", v1.BudgetSpec{Group: "eng_user_viewer@example.com", GroupRequestsPerDay: ptr.To[int64](100)})
	user := myBudgetLimit(t, eng, "user", "requests", "day")
	shared := user.Key(budgetDomain, "eng", viewerEmail, myBudgetNow)
	if shared != myBudgetLimit(t, other, "group", "requests", "day").Key(budgetDomain, other.Spec.Group, "", myBudgetNow) {
		t.Fatal("the test setup did not collide the keys")
	}
	data := map[string]string{
		shared: "50",
		user.Key(budgetDomain, "eng", ownerEmail, myBudgetNow): "9",
	}
	f.setMyBudgets(t, data, eng, other)
	views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
	for _, v := range views {
		if v.Group != "eng" {
			continue
		}
		l := limitAtBudget(t, v, "person", "day", "requests")
		if !l.Unknown || len(l.Users) != 1 || l.Users[0].Email != ownerEmail || l.Users[0].Used != 9 {
			t.Errorf("eng person limit: %+v", l)
		}
	}
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || p.Budgets[0].Limits[0].Used != nil || useLines(p.Budgets[0].Limits) != "day requests person of 10: not known, resets 12-24 00:00" {
		t.Errorf("viewer person page: %s", body)
	}
	_, p, body = f.personPage(t, f.person[ownerEmail])
	if len(p.Budgets) != 1 || useLines(p.Budgets[0].Limits) != "day requests person of 10: 9 (90%), resets 12-24 00:00" {
		t.Errorf("owner person page: %s", body)
	}
}

// Finding 2, second case: only the enforced Budget writes the key, so a longer name of a Budget the gateway does not take
// cannot hide the person from the Budgets page or the person page.
func TestBudgetViewNotEnforcedLongerGroupDoesNotTakeKey(t *testing.T) {
	f := newViewsFixture(t)
	f.oauthSignIn(t, viewerEmail, "eng")
	ten := v1.BudgetSpec{Group: "ops", GroupRequestsPerDay: ptr.To[int64](10), UserRequestsPerDay: ptr.To[int64](5),
		GroupDollarsPerDay: "10", UserDollarsPerDay: "5", GroupDollarsPerWeek: "50", UserDollarsPerWeek: "20",
		GroupDollarsPerMonth: "100", UserDollarsPerMonth: "50", GroupRequestsPerMinute: ptr.To[int64](50), UserRequestsPerMinute: ptr.To[int64](10)}
	first := aBudget("aaa", ten)
	eng := aBudget("eng", v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)})
	other := aBudget("other", v1.BudgetSpec{Group: "eng_user_viewer@example.com", GroupRequestsPerDay: ptr.To[int64](100),
		GroupDollarsPerDay: "1", UserDollarsPerDay: "1", GroupDollarsPerWeek: "1", UserDollarsPerWeek: "1", GroupDollarsPerMonth: "1", UserDollarsPerMonth: "1"})
	key := myBudgetLimit(t, eng, "user", "requests", "day").Key(budgetDomain, "eng", viewerEmail, myBudgetNow)
	if key != myBudgetLimit(t, aBudget("tmp", v1.BudgetSpec{Group: other.Spec.Group, GroupRequestsPerDay: other.Spec.GroupRequestsPerDay}), "group", "requests", "day").Key(budgetDomain, other.Spec.Group, "", myBudgetNow) {
		t.Fatal("the test setup did not collide the keys")
	}
	f.setMyBudgets(t, map[string]string{key: "50"}, first, eng, other)
	views := decodeAs[[]BudgetView](t, do(t, f.h, "GET", "/api/budgets", f.cookies["admin"], nil).Body.String())
	for _, v := range views {
		if v.Group != "eng" {
			continue
		}
		l := limitAtBudget(t, v, "person", "day", "requests")
		if l.Unknown || len(l.Users) != 1 || l.Users[0].Email != viewerEmail || l.Users[0].Used != 50 {
			t.Errorf("eng card does not show the viewer: %+v", l)
		}
	}
	_, p, body := f.personPage(t, f.person[viewerEmail])
	if len(p.Budgets) != 1 || useLines(p.Budgets[0].Limits) != "day requests person of 10: 50 (500%), resets 12-24 00:00" {
		t.Fatalf("person page: %s", body)
	}
}
