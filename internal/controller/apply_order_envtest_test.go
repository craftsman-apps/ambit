package controller

import (
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// A shared object that the API server refuses (here the Budget policy: agentgateway allows at most 16 descriptors, and 40
// group limits make 40) must not stop the objects after it, the offboarding policy among them.
func TestRefusedSharedObjectDoesNotHoldBackOffboarding(t *testing.T) {
	needEnv(t)
	ns := "ambit-apply-order"
	namespace(t, ns)
	ctx := t.Context()
	for i := range 40 {
		b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("b%02d", i), Namespace: ns},
			Spec: v1.BudgetSpec{Group: fmt.Sprintf("group-%02d", i), GroupRequestsPerDay: ptr.To[int64](100)}}
		if err := envClient.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: ns}, Data: map[string]string{"emails": `["gone@example.com"]`}}
	if err := envClient.Create(ctx, cm); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		RateLimit: RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err == nil {
		t.Fatal("the refused Budget policy was not reported")
	}
	p := &unstructured.Unstructured{}
	p.SetGroupVersionKind(AgentgatewayPolicyGVK)
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "ambit-offboarded"}, p); err != nil {
		t.Fatalf("the offboarding policy was not applied after the Budget policy was refused: %v", err)
	}
}

// The access log is evidence: when its base cannot be read or its policy cannot be written, a person who was offboarded is still
// refused. Three places: the room check of audit-only mode, the first step of an audit-only pass (the access log), and the access
// log written again by urgent().
func TestOffboardingDoesNotDependOnTheAccessLogBase(t *testing.T) {
	needEnv(t)
	ns := "ambit-offboard-no-base"
	namespace(t, ns)
	ctx := t.Context()
	base := createBase(t, ns)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit"}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	base.Data["spec.yaml"] = "targetRefs: [unclosed" // every read of the base's policy fails
	if err := envClient.Update(ctx, base); err != nil {
		t.Fatal(err)
	}
	offboard(t, ns, `["leaver@example.com"]`)
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err == nil {
		t.Fatal("the pass did not report that the access log base is unusable")
	}
	if e := offboardedExpr(ctx, ns); !strings.Contains(e, "leaver@example.com") {
		t.Fatalf("the room check of audit-only mode held back the offboarding: %q", e)
	}

	// The first step of an audit-only pass is the access log; its failure stops the steps after it, not the offboarding.
	offboard(t, ns, `["leaver@example.com","second@example.com"]`)
	steps := []step{
		{"access log", func() ([]gated, error) { return nil, fmt.Errorf("the access log cannot be written") }},
		{"authorization", func() ([]gated, error) { t.Error("a step after the failed one ran"); return nil, nil }},
	}
	if _, _, err := r.runSteps(ctx, steps, false, pending{}); err == nil {
		t.Fatal("the failed step was not reported")
	}
	if e := offboardedExpr(ctx, ns); !strings.Contains(e, "second@example.com") {
		t.Fatalf("the failed access log step held back the offboarding: %q", e)
	}

	// urgent(): the policy was deleted and cannot be written again. Offboarding and the rules that follow go on.
	r.accessLog = &logState{mode: "audit", rulesVersion: "v1"}
	if err := envClient.Delete(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "agentgateway.dev/v1alpha1",
		"kind": "AgentgatewayPolicy", "metadata": map[string]any{"name": AccessLogPolicy, "namespace": ns}}}); err != nil {
		t.Fatal(err)
	}
	offboard(t, ns, `["leaver@example.com","second@example.com","third@example.com"]`)
	if err := r.urgent(ctx); err != nil {
		t.Fatalf("a failed write of the access log stopped urgent(): %v", err)
	}
	if e := offboardedExpr(ctx, ns); !strings.Contains(e, "third@example.com") {
		t.Fatalf("urgent() did not apply the offboarding: %q", e)
	}
}
