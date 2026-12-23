package console

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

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

// The form has no week or month fields yet: a save keeps the ones the Budget has (set with kubectl or in Git).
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
