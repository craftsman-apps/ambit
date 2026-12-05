package controller

import (
	"fmt"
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
