package console

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Journey A3 from the console: an admin sets, changes and removes a group's daily budget.
func TestBudgetWrites(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	if r := do(t, h, "POST", "/api/budgets", as(auth, RoleViewer), BudgetInput{Name: "eng", Group: "eng", UserRequestsPerDay: ptr.To[int64](10)}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "POST", "/api/budgets", admin, BudgetInput{Name: "eng", Group: "eng", UserRequestsPerDay: ptr.To[int64](10)}); r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	var b v1.Budget
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil || *b.Spec.UserRequestsPerDay != 10 ||
		b.Spec.GroupRequestsPerDay != nil || b.Annotations[createdByKey] != "admin@example.com" {
		t.Fatalf("created: %+v %v", b, err)
	}
	for name, in := range map[string]BudgetInput{
		"second budget for a group": {Name: "eng-2", Group: "eng", GroupRequestsPerDay: ptr.To[int64](5)},
		"no limit":                  {Name: "ops", Group: "ops"},
		"zero limit":                {Name: "ops", Group: "ops", UserRequestsPerDay: ptr.To[int64](0)},
		"bad group":                 {Name: "ops", Group: "ops team", UserRequestsPerDay: ptr.To[int64](5)},
		"bad name":                  {Name: "Ops!", Group: "ops", UserRequestsPerDay: ptr.To[int64](5)},
	} {
		if r := do(t, h, "POST", "/api/budgets", admin, in); r.Code != http.StatusBadRequest && r.Code != http.StatusConflict {
			t.Errorf("%s accepted: %d %s", name, r.Code, r.Body)
		}
	}
	if r := do(t, h, "PUT", "/api/budgets/eng", admin, BudgetInput{Version: budgetV(t, c, "eng"), Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}); r.Code != http.StatusOK {
		t.Fatalf("update: %d %s", r.Code, r.Body)
	}
	b = v1.Budget{}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil || *b.Spec.GroupRequestsPerDay != 100 || b.Spec.UserRequestsPerDay != nil {
		t.Fatalf("updated: %+v %v", b.Spec, err)
	}
	if r := do(t, h, "DELETE", "/api/budgets/eng", admin, nil); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.Code, r.Body)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err == nil {
		t.Fatal("budget still there")
	}
	// A budget kept in Git is read-only in Direct mode, like access rules.
	git := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ml", Namespace: testNS, Annotations: map[string]string{"argocd.argoproj.io/tracking-id": "x"}},
		Spec: v1.BudgetSpec{Group: "ml-research", UserRequestsPerDay: ptr.To[int64](5)}}
	if err := c.Create(t.Context(), git); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h, "PUT", "/api/budgets/ml", admin, BudgetInput{Version: budgetV(t, c, "ml"), Group: "ml-research", UserRequestsPerDay: ptr.To[int64](9)}); r.Code != http.StatusConflict {
		t.Fatalf("git-managed: %d %s", r.Code, r.Body)
	}
}

// Review finding (Codex): in GitOps mode a "create" must not replace an existing budget of that name.
func TestGitOpsBudgetCreateRefusesExistingName(t *testing.T) {
	h, c, a, repo := gitopsFixture(t)
	if err := c.Create(t.Context(), &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng-a", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng-a", UserRequestsPerDay: ptr.To[int64](5)}}); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "POST", "/api/budgets", user(a, "user10@example.com", RoleAdmin), BudgetInput{Name: "eng-a", Group: "eng.a", UserRequestsPerDay: ptr.To[int64](9)})
	if r.Code != http.StatusConflict || len(repo.files) != 0 {
		t.Fatalf("%d %s, %d files proposed", r.Code, r.Body, len(repo.files))
	}
}

// Dollar limits in the form: exact decimals, at most 42949.67, greater than 0.
func TestBudgetDollarLimits(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	for _, tc := range []struct {
		in   BudgetInput
		want string
	}{
		{BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerDay: "0"}, "greater than 0"},
		{BudgetInput{Name: "ml", Group: "ml", UserDollarsPerDay: "42949.68"}, "at most 42949.67"},
		{BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerDay: "1.000001"}, "5 decimals"},
	} {
		if r := do(t, h, "POST", "/api/budgets", admin, tc.in); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Errorf("%+v: %d %s", tc.in, r.Code, r.Body)
		}
	}
	if r := do(t, h, "POST", "/api/budgets", admin, BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerDay: "50", UserDollarsPerDay: "5"}); r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	var b v1.Budget
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "ml"}, &b); err != nil || b.Spec.GroupDollarsPerDay != "50" || b.Spec.UserDollarsPerDay != "5" {
		t.Fatalf("created: %+v %v", b.Spec, err)
	}
	if r := do(t, h, "PUT", "/api/budgets/ml", admin, BudgetInput{Version: budgetV(t, c, "ml"), Group: "ml", GroupDollarsPerDay: "20"}); r.Code != http.StatusOK {
		t.Fatalf("update: %d %s", r.Code, r.Body)
	}
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "ml"}, &b)
	if b.Spec.GroupDollarsPerDay != "20" || b.Spec.UserDollarsPerDay != "" {
		t.Fatalf("updated: %+v", b.Spec)
	}
}

// Issue #85: the per-minute limits are set, changed and refused like the daily ones.
func TestBudgetPerMinuteLimits(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	if r := do(t, h, "POST", "/api/budgets", admin, BudgetInput{Name: "eng", Group: "eng", UserRequestsPerMinute: ptr.To[int64](30)}); r.Code != http.StatusCreated {
		t.Fatalf("create with a minute limit only: %d %s", r.Code, r.Body)
	}
	var b v1.Budget
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil || *b.Spec.UserRequestsPerMinute != 30 || b.Spec.GroupRequestsPerMinute != nil {
		t.Fatalf("created: %+v %v", b.Spec, err)
	}
	if r := do(t, h, "PUT", "/api/budgets/eng", admin, BudgetInput{Version: budgetV(t, c, "eng"), Group: "eng", GroupRequestsPerMinute: ptr.To[int64](300), UserRequestsPerDay: ptr.To[int64](9)}); r.Code != http.StatusOK {
		t.Fatalf("update: %d %s", r.Code, r.Body)
	}
	b = v1.Budget{}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil || *b.Spec.GroupRequestsPerMinute != 300 || b.Spec.UserRequestsPerMinute != nil || *b.Spec.UserRequestsPerDay != 9 {
		t.Fatalf("updated: %+v %v", b.Spec, err)
	}
	for name, in := range map[string]BudgetInput{
		"zero per minute":        {Name: "ops", Group: "ops", UserRequestsPerMinute: ptr.To[int64](0)},
		"over a million per min": {Name: "ops", Group: "ops", GroupRequestsPerMinute: ptr.To[int64](1000001)},
	} {
		if r := do(t, h, "POST", "/api/budgets", admin, in); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "per minute") {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
}

// An input without week or month fields (a page loaded before the upgrade) keeps the ones the Budget has.
func TestBudgetFormKeepsWeekAndMonthLimits(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	long := v1.BudgetSpec{Group: "eng", GroupDollarsPerWeek: "20", UserDollarsPerWeek: "8", GroupDollarsPerMonth: "50", UserDollarsPerMonth: "30"}
	if err := c.Create(t.Context(), &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS}, Spec: long}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []BudgetInput{{Group: "eng"}, {Group: "eng", UserRequestsPerDay: ptr.To[int64](9)}} { // the Budget still has a limit
		in.Version = budgetV(t, c, "eng")
		if r := do(t, h, "PUT", "/api/budgets/eng", admin, in); r.Code != http.StatusOK {
			t.Fatalf("update %+v: %d %s", in, r.Code, r.Body)
		}
		var b v1.Budget
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil {
			t.Fatal(err)
		}
		want := long
		want.UserRequestsPerDay = in.UserRequestsPerDay
		if !reflect.DeepEqual(b.Spec, want) {
			t.Fatalf("updated: %+v", b.Spec)
		}
	}
	if r := do(t, h, "POST", "/api/budgets", admin, BudgetInput{Name: "ops", Group: "ops"}); r.Code != http.StatusBadRequest {
		t.Fatalf("a budget with no limit: %d %s", r.Code, r.Body)
	}
}

// Week and month limits are set, checked and removed like the daily ones.
func TestBudgetWeekAndMonthWrites(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	for _, tc := range []struct {
		in   BudgetInput
		want string
	}{
		{BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerWeek: ptr.To("42949.68")}, "at most 42949.67"},
		{BudgetInput{Name: "ml", Group: "ml", UserDollarsPerWeek: ptr.To("0")}, "greater than 0"},
		{BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerMonth: ptr.To("429496.73")}, "a dollar limit per month must be at most 429496.72"},
		{BudgetInput{Name: "ml", Group: "ml", UserDollarsPerMonth: ptr.To("1.00001")}, "a dollar limit per month has at most 4 decimals"},
		{BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerWeek: ptr.To("")}, "set at least one limit"},
	} {
		if r := do(t, h, "POST", "/api/budgets", admin, tc.in); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.want, r.Code, r.Body)
		}
	}
	in := BudgetInput{Name: "ml", Group: "ml", GroupDollarsPerWeek: ptr.To("100"), UserDollarsPerWeek: ptr.To("10"),
		GroupDollarsPerMonth: ptr.To("429496.72"), UserDollarsPerMonth: ptr.To("30")}
	if r := do(t, h, "POST", "/api/budgets", admin, in); r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	var b v1.Budget
	want := v1.BudgetSpec{Group: "ml", GroupDollarsPerWeek: "100", UserDollarsPerWeek: "10", GroupDollarsPerMonth: "429496.72", UserDollarsPerMonth: "30"}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "ml"}, &b); err != nil || !reflect.DeepEqual(b.Spec, want) {
		t.Fatalf("created: %+v %v", b.Spec, err)
	}
	up := BudgetInput{Version: budgetV(t, c, "ml"), Group: "ml", GroupDollarsPerWeek: ptr.To(""), UserDollarsPerWeek: ptr.To("12")}
	if r := do(t, h, "PUT", "/api/budgets/ml", admin, up); r.Code != http.StatusOK {
		t.Fatalf("update: %d %s", r.Code, r.Body)
	}
	b = v1.Budget{}
	want.GroupDollarsPerWeek, want.UserDollarsPerWeek = "", "12"
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "ml"}, &b); err != nil || !reflect.DeepEqual(b.Spec, want) {
		t.Fatalf("updated: %+v %v", b.Spec, err)
	}
}

// six uses six of the gateway's places.
var six = v1.BudgetSpec{GroupDollarsPerDay: "5", UserDollarsPerDay: "1", GroupDollarsPerWeek: "20", UserDollarsPerWeek: "4",
	GroupDollarsPerMonth: "80", UserDollarsPerMonth: "16"}

func budgetWith(name string, spec v1.BudgetSpec) *v1.Budget {
	spec.Group = name
	return &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS}, Spec: spec}
}

// The gateway takes 16 limits in all: a save that raises the number above 16 is refused, one that does not raise it is not.
func TestBudgetGatewayPlaces(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	for _, b := range []*v1.Budget{budgetWith("a", six), budgetWith("b", six), budgetWith("c", v1.BudgetSpec{UserRequestsPerDay: ptr.To[int64](1)})} {
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	four := BudgetInput{Name: "d", Group: "d", GroupDollarsPerDay: "5", UserDollarsPerDay: "1", GroupRequestsPerDay: ptr.To[int64](5), UserRequestsPerDay: ptr.To[int64](5)}
	r := do(t, h, "POST", "/api/budgets", admin, four) // 13 used, 4 more
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "The gateway takes 16 limits in all. This change needs 17. Remove 1 limit first.") {
		t.Fatalf("17 places: %d %s", r.Code, r.Body)
	}
	three := four
	three.UserRequestsPerDay = nil
	if r := do(t, h, "POST", "/api/budgets", admin, three); r.Code != http.StatusCreated {
		t.Fatalf("16 places: %d %s", r.Code, r.Body)
	}
	// Above 16 already (set with kubectl): the same number or a lower one is saved, a higher one is not.
	if err := c.Create(t.Context(), budgetWith("e", six)); err != nil {
		t.Fatal(err)
	}
	put := func(in BudgetInput) int {
		in.Group, in.Version = "c", budgetV(t, c, "c")
		return do(t, h, "PUT", "/api/budgets/c", admin, in).Code
	}
	if code := put(BudgetInput{UserRequestsPerDay: ptr.To[int64](2)}); code != http.StatusOK {
		t.Fatal("same number above 16:", code)
	}
	if code := put(BudgetInput{UserRequestsPerDay: ptr.To[int64](2), GroupRequestsPerDay: ptr.To[int64](2)}); code != http.StatusBadRequest {
		t.Fatal("a higher number above 16:", code)
	}
}

// A second Budget of a group takes no place until it is the only one of its group, so both ways out of the pair count.
func TestBudgetGatewayPlacesOfADuplicate(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	four := v1.BudgetSpec{GroupDollarsPerDay: "5", UserDollarsPerDay: "1", GroupDollarsPerWeek: "20", UserDollarsPerWeek: "4"}
	second := budgetWith("c", four)
	second.Name = "c-2"
	for _, b := range []*v1.Budget{budgetWith("a", six), budgetWith("b", six), budgetWith("c", four), second} {
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"c-2", "c"} { // the second one moves; the first one moves and the second one takes over
		r := do(t, h, "PUT", "/api/budgets/"+name, admin, BudgetInput{Version: budgetV(t, c, name), Group: "d",
			GroupDollarsPerDay: "5", UserDollarsPerDay: "1", GroupDollarsPerWeek: ptr.To("20"), UserDollarsPerWeek: ptr.To("4")})
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "This change needs 20. Remove 4 limits first.") {
			t.Errorf("moving %s: %d %s", name, r.Code, r.Body)
		}
	}
}

// The budgets are for admins.
func TestBudgetReadIsForAdmins(t *testing.T) {
	_, c, auth := catalogFixture(t)
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS,
		Budgets: budgetsOf(t, fakeValkey(t, nil), time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC))})
	for _, role := range []string{RoleViewer, RoleApprover} {
		if r := do(t, h, "GET", "/api/budgets", as(auth, role), nil); r.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", role, r.Code, r.Body)
		}
	}
	if r := do(t, h, "GET", "/api/budgets", as(auth, RoleAdmin), nil); r.Code != http.StatusOK {
		t.Fatalf("admin: %d %s", r.Code, r.Body)
	}
}

// In GitOps mode too, an edit keeps a week or month limit that it does not send, and removes one that it sends empty.
func TestGitOpsBudgetEditOfLongWindows(t *testing.T) {
	long := []string{"groupDollarsPerWeek: \"20\"", "userDollarsPerWeek: \"4\"", "groupDollarsPerMonth: \"80\"", "userDollarsPerMonth: \"16\""}
	for name, tc := range map[string]struct {
		sent *string
		kept bool
	}{"omitted": {nil, true}, "empty": {ptr.To(""), false}} {
		t.Run(name, func(t *testing.T) {
			h, c, a, repo := gitopsFixture(t)
			budget := budgetWith("a", six)
			if err := c.Create(t.Context(), budget); err != nil {
				t.Fatal(err)
			}
			synced, err := Manifest("Budget", "a", nil, nil, budget.Spec) // the file that Git has
			if err != nil {
				t.Fatal(err)
			}
			repo.existing = map[string]string{"ambit/budgets/a.yaml": string(synced)}
			r := do(t, h, "PUT", "/api/budgets/a", user(a, "user10@example.com", RoleAdmin), BudgetInput{Version: budgetV(t, c, "a"), Group: "a",
				GroupDollarsPerDay: "6", UserDollarsPerDay: "1", GroupDollarsPerWeek: tc.sent, UserDollarsPerWeek: tc.sent,
				GroupDollarsPerMonth: tc.sent, UserDollarsPerMonth: tc.sent})
			if r.Code >= 300 || len(repo.files) != 1 {
				t.Fatalf("%d %s, %d files proposed", r.Code, r.Body, len(repo.files))
			}
			content := string(repo.files[0].Content)
			if !strings.Contains(content, "groupDollarsPerDay: \"6\"") {
				t.Fatalf("proposed:\n%s", content)
			}
			for _, line := range long {
				if strings.Contains(content, line) != tc.kept {
					t.Errorf("%s in the file = %v, want %v:\n%s", line, !tc.kept, tc.kept, content)
				}
			}
		})
	}
}

// GitOps mode checks the 16 places before it opens a pull request.
func TestGitOpsBudgetPlacesAndLongWindows(t *testing.T) {
	h, c, a, repo := gitopsFixture(t)
	admin := user(a, "user10@example.com", RoleAdmin)
	for _, b := range []*v1.Budget{budgetWith("a", six), budgetWith("b", six)} {
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	in := BudgetInput{Name: "d", Group: "d", GroupDollarsPerDay: "5", UserDollarsPerDay: "1", GroupRequestsPerDay: ptr.To[int64](5),
		UserRequestsPerDay: ptr.To[int64](5), GroupDollarsPerMonth: ptr.To("90")}
	r := do(t, h, "POST", "/api/budgets", admin, in)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "This change needs 17.") || len(repo.files) != 0 {
		t.Fatalf("%d %s, %d files proposed", r.Code, r.Body, len(repo.files))
	}
	in.GroupRequestsPerDay = nil
	if r := do(t, h, "POST", "/api/budgets", admin, in); r.Code >= 300 || len(repo.files) != 1 {
		t.Fatalf("%d %s, %d files proposed", r.Code, r.Body, len(repo.files))
	}
	if content := string(repo.files[0].Content); !strings.Contains(content, "groupDollarsPerMonth: \"90\"") {
		t.Fatalf("proposed:\n%s", content)
	}
}

// alertAtPercent of the Budgets form: 1 to 3 different whole numbers from 1 to 100; stored on the Budget and returned in the list.
func TestBudgetAlertAtPercentWriteAndView(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	in := BudgetInput{Name: "eng", Group: "eng", GroupRequestsPerDay: ptr.To[int64](10), AlertAtPercent: []int32{50, 90}}
	if r := do(t, h, "POST", "/api/budgets", admin, in); r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	var b v1.Budget
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil || !reflect.DeepEqual(b.Spec.AlertAtPercent, []int32{50, 90}) {
		t.Fatalf("created: %+v %v", b.Spec, err)
	}
	bv := &Budgets{Client: c, Namespace: testNS, Valkey: Valkey{Addr: fakeValkey(t, map[string]string{})}}
	if views, err := bv.views(t.Context()); err != nil || len(views) != 1 || !reflect.DeepEqual(views[0].AlertAtPercent, []int32{50, 90}) {
		t.Fatalf("view: %+v %v", views, err)
	}
	if r := do(t, h, "PUT", "/api/budgets/eng", admin, BudgetInput{Version: budgetV(t, c, "eng"), Group: "eng", GroupRequestsPerDay: ptr.To[int64](10)}); r.Code != http.StatusOK {
		t.Fatalf("update clearing thresholds: %d %s", r.Code, r.Body)
	}
	b = v1.Budget{}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng"}, &b); err != nil || b.Spec.AlertAtPercent != nil {
		t.Fatalf("cleared thresholds: %+v %v", b.Spec.AlertAtPercent, err)
	}
}
