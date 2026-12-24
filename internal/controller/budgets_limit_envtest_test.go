package controller

import (
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// Ten Budgets with two limits each are more than the gateway's policy takes. The policy is written with what fits, and each
// Budget that does not fit says so in its status (it is not enforced).
func TestBudgetsThatDoNotFitAreShownOnTheBudget(t *testing.T) {
	needEnv(t)
	ns := "ambit-budget-over"
	namespace(t, ns)
	ctx := t.Context()
	for i := range 10 {
		b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("b%02d", i), Namespace: ns},
			Spec: v1.BudgetSpec{Group: fmt.Sprintf("group-%02d", i), GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)}}
		if err := envClient.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		RateLimit: RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatalf("the Budgets that fit were not written: %v", err)
	}
	p := &unstructured.Unstructured{}
	p.SetGroupVersionKind(AgentgatewayPolicyGVK)
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: BudgetPolicyName}, p); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := unstructured.NestedSlice(p.Object, "spec", "traffic", "rateLimit", "global", "descriptors"); len(d) != maxGatewayDescriptors {
		t.Fatalf("%d descriptors, want %d", len(d), maxGatewayDescriptors)
	}
	for i := range 10 {
		var b v1.Budget
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: fmt.Sprintf("b%02d", i)}, &b); err != nil {
			t.Fatal(err)
		}
		c := meta.FindStatusCondition(b.Status.Conditions, "Ready")
		if c == nil {
			t.Fatalf("b%02d has no Ready condition", i)
		}
		wantReady := i < 8
		if (c.Status == metav1.ConditionTrue) != wantReady || (!wantReady && c.Reason != "TooManyLimits") {
			t.Errorf("b%02d: Ready=%s reason %s", i, c.Status, c.Reason)
		}
	}
}

// Each week and month limit has its own number, so the Audit fields of many Budgets would pass the size the API server
// takes for an expression. They list the enforced Budgets only, and the pass writes its policies and every status.
func TestAuditFieldsOfManyBudgetsFit(t *testing.T) {
	needEnv(t)
	for _, mode := range []string{"", "audit"} {
		t.Run("mode "+mode, func(t *testing.T) {
			ns := "ambit-budget-many" + mode
			namespace(t, ns)
			ctx := t.Context()
			createBase(t, ns)
			for i := range 45 {
				b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("b%02d", i), Namespace: ns},
					Spec: v1.BudgetSpec{Group: fmt.Sprintf("group-%02d", i), GroupDollarsPerMonth: "5000", UserDollarsPerMonth: "100"}}
				if err := envClient.Create(ctx, b); err != nil {
					t.Fatal(err)
				}
			}
			r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: mode,
				RateLimit: RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"}}
			if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{BudgetPolicyName, AccessLogPolicy} {
				if _, err := genGet(ctx, ns, "AgentgatewayPolicy", name); err != nil {
					t.Fatalf("policy %s: %v", name, err)
				}
			}
			var l v1.BudgetList
			if err := envClient.List(ctx, &l, client.InNamespace(ns)); err != nil {
				t.Fatal(err)
			}
			reasons := map[string]int{}
			for _, b := range l.Items {
				if c := meta.FindStatusCondition(b.Status.Conditions, "Ready"); c != nil {
					reasons[c.Reason]++
				}
			}
			if reasons["Enforced"] != 8 || reasons["TooManyLimits"] != 37 {
				t.Fatalf("%v", reasons)
			}
		})
	}
}
