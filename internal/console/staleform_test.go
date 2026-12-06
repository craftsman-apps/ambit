package console

import (
	"context"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// Issue #652: a form that was opened before the object changed is refused with 409 and a message to reload, in Direct mode and
// in GitOps mode. The form sends the generation that it was opened on (the view's "generation").

type staleEnv struct {
	h    http.Handler
	cl   client.Client
	a    *Auth
	repo *recordingRepo // nil in Direct mode
	sink *otlpSink
}

// staleFixture has the rule eng-time and, when withBudget, the budget eng-a. In GitOps mode the repository holds a file for each.
func staleFixture(t *testing.T, gitops bool) *staleEnv {
	t.Helper()
	_, cl, a := serversFixture(t)
	if err := cl.Create(t.Context(), &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng-a", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "eng.a", UserRequestsPerDay: ptr.To[int64](5)}}); err != nil {
		t.Fatal(err)
	}
	e := &staleEnv{cl: cl, a: a}
	cat := &Catalog{Client: cl, Namespace: testNS}
	if gitops {
		e.repo = &recordingRepo{existing: map[string]string{}}
		cat.GitOps = &GitOps{Repo: e.repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}
	}
	e.h = NewServer(a, testSPA, LoginOptions{}, cat)
	e.sink = sinkFor(t, cat)
	return e
}

func (e *staleEnv) admin() *http.Cookie { return user(e.a, "user10@example.com", RoleAdmin) }

// changeRule is what the controller or another person does: the spec changes and the API server counts a new generation. In
// GitOps mode the same change is the file in the repository (merged and synced).
func (e *staleEnv) changeRule(t *testing.T, spec v1.AccessRuleSpec) {
	t.Helper()
	var ar v1.AccessRule
	if err := e.cl.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-time"}, &ar); err != nil {
		t.Fatal(err)
	}
	ar.Spec, ar.Generation = spec, ar.Generation+1
	if err := e.cl.Update(t.Context(), &ar); err != nil {
		t.Fatal(err)
	}
	e.gitFile(t, "AccessRule", "accessrules", "eng-time", spec)
}

func (e *staleEnv) changeBudget(t *testing.T, spec v1.BudgetSpec) {
	t.Helper()
	var b v1.Budget
	if err := e.cl.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-a"}, &b); err != nil {
		t.Fatal(err)
	}
	b.Spec, b.Generation = spec, b.Generation+1
	if err := e.cl.Update(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	e.gitFile(t, "Budget", "budgets", "eng-a", spec)
}

func (e *staleEnv) gitFile(t *testing.T, kind, plural, name string, spec any) {
	t.Helper()
	if e.repo == nil {
		return
	}
	m, err := Manifest(kind, name, nil, nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	e.repo.existing["ambit/"+plural+"/"+name+".yaml"] = string(m)
}

func (e *staleEnv) wantStale(t *testing.T, code int, body string) {
	t.Helper()
	if code != http.StatusConflict || !strings.Contains(body, "Reload the page") {
		t.Fatalf("%d %s", code, body)
	}
	wantRefusal(t, e.sink, map[string]string{"ambit.refusal.area": "console-api", "ambit.refusal": "stale-form", "ambit.refusal.status": "409"})
}

func TestStaleRuleFormIsRefused(t *testing.T) {
	for _, mode := range []string{"direct", "gitops"} {
		t.Run(mode, func(t *testing.T) {
			e := staleFixture(t, mode == "gitops")
			wide := v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{"convert_time", "get_current_time"}}}}
			narrow := v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{"get_current_time"}}}}
			e.changeRule(t, wide)
			opened := decodeAs[RuleView](t, do(t, e.h, "GET", "/api/access-rules/eng-time", e.admin(), nil).Body.String()) // the form opens here
			// convert_time is removed and the change is synced (generation + 1) while the form is open.
			e.changeRule(t, narrow)
			stale := RuleInput{Groups: []string{"eng", "ops"}, Models: []string{}, Servers: opened.Servers, Generation: &opened.Generation}
			r := do(t, e.h, "PUT", "/api/access-rules/eng-time", e.admin(), stale)
			e.wantStale(t, r.Code, r.Body.String())
			var live v1.AccessRule
			_ = e.cl.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-time"}, &live)
			if len(live.Spec.Servers[0].Tools) != 1 || len(live.Spec.Groups) != 1 || (e.repo != nil && len(e.repo.files) != 0) {
				t.Fatalf("a stale form changed something: %+v, %d files", live.Spec, len(e.repo.filesOrNil()))
			}
			// The form that is opened again carries the new generation and is saved; no generation sent is not checked.
			fresh := decodeAs[RuleView](t, do(t, e.h, "GET", "/api/access-rules/eng-time", e.admin(), nil).Body.String())
			if fresh.Generation != opened.Generation+1 {
				t.Fatalf("generation %d, opened on %d", fresh.Generation, opened.Generation)
			}
			ok := RuleInput{Groups: []string{"eng", "ops"}, Models: []string{}, Servers: fresh.Servers, Generation: &fresh.Generation}
			want := http.StatusOK
			if e.repo != nil {
				want = http.StatusAccepted
			}
			if r := do(t, e.h, "PUT", "/api/access-rules/eng-time", e.admin(), ok); r.Code != want {
				t.Fatalf("a form on the current generation: %d %s", r.Code, r.Body)
			}
			if e.repo != nil {
				got := string(e.repo.files[0].Content)
				if strings.Contains(got, "convert_time") || !strings.Contains(got, "ops") {
					t.Fatalf("proposed:\n%s", got)
				}
			}
		})
	}
}

func (r *recordingRepo) filesOrNil() []FileChange {
	if r == nil {
		return nil
	}
	return r.files
}

func TestStaleBudgetFormIsRefused(t *testing.T) {
	for _, mode := range []string{"direct", "gitops"} {
		t.Run(mode, func(t *testing.T) {
			e := staleFixture(t, mode == "gitops")
			e.changeBudget(t, v1.BudgetSpec{Group: "eng.a", UserRequestsPerDay: ptr.To[int64](5)})
			var b v1.Budget
			_ = e.cl.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-a"}, &b)
			opened := BudgetView{Name: b.Name, Generation: b.Generation, UserLimit: b.Spec.UserRequestsPerDay} // what the list shows (TestBudgetViewHasTheGeneration)
			e.changeBudget(t, v1.BudgetSpec{Group: "eng.a", UserRequestsPerDay: ptr.To[int64](3)})             // lowered and synced
			r := do(t, e.h, "PUT", "/api/budgets/eng-a", e.admin(), BudgetInput{Group: "eng.a", UserRequestsPerDay: opened.UserLimit, GroupRequestsPerDay: ptr.To[int64](100), Generation: &opened.Generation})
			e.wantStale(t, r.Code, r.Body.String())
			var live v1.Budget
			_ = e.cl.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-a"}, &live)
			if *live.Spec.UserRequestsPerDay != 3 || live.Spec.GroupRequestsPerDay != nil || len(e.repo.filesOrNil()) != 0 {
				t.Fatalf("a stale form changed something: %+v", live.Spec)
			}
			now := opened.Generation + 1
			want := http.StatusOK
			if e.repo != nil {
				want = http.StatusAccepted
			}
			if r := do(t, e.h, "PUT", "/api/budgets/eng-a", e.admin(), BudgetInput{Group: "eng.a", UserRequestsPerDay: ptr.To[int64](3), GroupRequestsPerDay: ptr.To[int64](100), Generation: &now}); r.Code != want {
				t.Fatalf("a form on the current generation: %d %s", r.Code, r.Body)
			}
		})
	}
}

// A client that sends no generation is not checked (a script that sends the whole object decides for itself).
func TestUpdateWithoutAGenerationIsNotChecked(t *testing.T) {
	e := staleFixture(t, false)
	e.changeRule(t, v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{"get_current_time"}}}})
	if r := do(t, e.h, "PUT", "/api/access-rules/eng-time", e.admin(), RuleInput{Groups: []string{"eng", "ops"}, Models: []string{}}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// The version changes between the read and the write (Kubernetes answers Conflict): the same refusal, not a 500.
func TestRuleWriteConflictIsTheStaleRefusal(t *testing.T) {
	_, cl, a := serversFixture(t)
	conflicting := interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		return apierrors.NewConflict(schema.GroupResource{Group: "ambitproject.dev", Resource: "accessrules"}, obj.GetName(), nil)
	}})
	cat := &Catalog{Client: conflicting, Namespace: testNS}
	h := NewServer(a, testSPA, LoginOptions{}, cat)
	sink := sinkFor(t, cat)
	r := do(t, h, "PUT", "/api/access-rules/eng-time", user(a, "user10@example.com", RoleAdmin), RuleInput{Groups: []string{"eng", "ops"}, Models: []string{}})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Reload the page") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	wantRefusal(t, sink, map[string]string{"ambit.refusal": "stale-form"})
}

// The list that the budget form is opened from carries the generation that the form sends back.
func TestBudgetViewHasTheGeneration(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: testNS, Generation: 4},
		Spec: v1.BudgetSpec{Group: "eng", UserRequestsPerDay: ptr.To[int64](10)}}).Build()
	b := &Budgets{Client: c, Namespace: testNS, Valkey: Valkey{Addr: "127.0.0.1:1"}}
	got, err := b.views(t.Context())
	if err != nil || len(got) != 1 || got[0].Generation != 4 {
		t.Fatalf("%+v %v", got, err)
	}
}
