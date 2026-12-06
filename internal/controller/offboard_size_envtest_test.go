package controller

import (
	"fmt"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// The offboarding policy holds any number of people: with 1,000 the API server accepts it, and the last person of the list is
// refused like the first.
func TestOffboardingPolicyHoldsAThousandPeople(t *testing.T) {
	needEnv(t)
	ns := "ambit-offboard-thousand"
	namespace(t, ns)
	ctx := t.Context()
	var emails []string
	for i := range 1000 {
		emails = append(emails, fmt.Sprintf(`"leaver-%04d@a-company-domain.example.com"`, i))
	}
	offboard(t, ns, "["+strings.Join(emails, ",")+"]")
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	e := offboardedExpr(ctx, ns)
	for _, want := range []string{"leaver-0000@", "leaver-0499@", "leaver-0999@"} {
		if !strings.Contains(e, want) {
			t.Errorf("%s is not refused by the offboarding policy", want)
		}
	}
	// A person added later is refused in the next pass.
	offboard(t, ns, "["+strings.Join(emails, ",")+`,"late@example.com"]`)
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if e := offboardedExpr(ctx, ns); !strings.Contains(e, "late@example.com") {
		t.Error("a person added to a long list is not refused")
	}
}
