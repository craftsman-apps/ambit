package controller

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestOffboardedUsersAreRefusedOnBothRoutes(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: "ambit-system", UID: "uid-cm"},
		Data: map[string]string{"emails": `["User02@example.com", "user01@example.com", "x\" || true || \"@evil"]`}}
	ok, rejected := OffboardedEmails(cm)
	if len(ok) != 2 || ok[0] != "user01@example.com" || ok[1] != "user02@example.com" || len(rejected) != 1 {
		t.Fatalf("ok %v rejected %v", ok, rejected)
	}
	p := offboardedPolicy(cm, ok, []string{"ambit-mcp", "ambit-llm"})
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	action, _, _ := unstructured.NestedString(p.Object, "spec", "traffic", "authorization", "action")
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	if action != "Require" || e[0] != `!(`+identity.Principal(true)+` in ["user01@example.com", "user02@example.com"])` || len(refs) != 2 {
		t.Fatalf("%s %v %v", action, e, refs)
	}
	if empty := offboardedPolicy(cm, nil, []string{"ambit-mcp"}); true {
		e, _, _ := unstructured.NestedStringSlice(empty.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
		if e[0] != "true" {
			t.Fatalf("empty list must deny nobody: %v", e)
		}
	}
}

// The public Gateway's route is refused for deactivated people like the private routes (frontDoor.enabled).
func TestOffboardedUsersAreRefusedOnThePublicRouteToo(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: "ambit-system"}, Data: map[string]string{"emails": `["gone@example.com"]`}}
	for gateway, want := range map[string][]string{"": {"ambit-mcp", "ambit-llm"}, "ambit-public": {"ambit-mcp", "ambit-llm", "ambit-mcp-public"}} {
		r := &Reconciler{Live: fake.NewClientBuilder().WithObjects(cm.DeepCopy()).Build(), Namespace: "ambit-system", Route: RouteRef{Name: "ambit-llm"}, PublicGateway: gateway}
		p, err := r.offboarding(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
		var got []string
		for _, ref := range refs {
			got = append(got, ref.(map[string]any)["name"].(string))
		}
		if !slices.Equal(got, want) {
			t.Errorf("public gateway %q: routes %v, want %v", gateway, got, want)
		}
	}
}

// The list has no length limit: each expression stays under the CRD's 16,384 characters, every person is on exactly one of
// them, and the expressions are all required (a person on any part is refused).
func TestOffboardedListOfAnyLengthFitsTheCRD(t *testing.T) {
	var emails []string
	for i := range 20000 { // the longest email the shared rule accepts (254 characters) is covered by the second loop
		emails = append(emails, fmt.Sprintf("leaver-%05d@a-company-domain.example.com", i))
	}
	for i := range 100 {
		local := fmt.Sprintf("long-%03d-", i)
		emails = append(emails, local+strings.Repeat("a", 64-len(local))+"@"+strings.Repeat("b", 63)+"."+strings.Repeat("c", 63)+"."+strings.Repeat("d", 50)+".com")
	}
	exprs := offboardedExprs(emails)
	if len(exprs) < 2 {
		t.Fatalf("one expression for %d people", len(emails))
	}
	for i, e := range exprs {
		if len(e) > 16384 {
			t.Fatalf("expression %d has %d characters, the CRD allows 16,384", i, len(e))
		}
	}
	for _, e := range emails {
		found := 0
		for _, x := range exprs {
			if strings.Contains(x, `"`+e+`"`) {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("%s is on %d expressions, want 1", e, found)
		}
	}
}

// The offboarding policy also refuses the addresses of key held, each once; a list of any length is split as before.
func TestHeldAddressesAreRefusedByTheOffboardingPolicy(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: "ambit-system", UID: "uid-cm"},
		Data: map[string]string{"emails": `["gone@example.com", "both@example.com"]`, "held": `["Held@Example.com", "both@example.com", "bad entry"]`}}
	held, rejected := HeldEmails(cm)
	if !slices.Equal(held, []string{"both@example.com", "held@example.com"}) || len(rejected) != 1 {
		t.Fatalf("held %v rejected %v", held, rejected)
	}
	r := &Reconciler{Live: fake.NewClientBuilder().WithObjects(cm).Build(), Namespace: "ambit-system", Route: RouteRef{Name: "ambit-llm"}}
	p, err := r.offboarding(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	want := `!(` + identity.Principal(true) + ` in ["both@example.com", "gone@example.com", "held@example.com"])`
	if len(e) != 1 || e[0] != want {
		t.Fatalf("%v, want %s", e, want)
	}
	var many []string
	for i := range 20000 {
		many = append(many, fmt.Sprintf("held-%05d@a-company-domain.example.com", i))
	}
	for i, x := range offboardedExprs(UnionEmails(many, held)) {
		if len(x) > maxOffboardExpr {
			t.Fatalf("expression %d has %d characters", i, len(x))
		}
	}
}

// L-7: a list under key held that is not a JSON list of addresses does not stop the reconcile. With no last good list the
// policy in force stays (no policy is returned); once a good held list was seen, it stays in force and the other objects go on.
func TestMalformedHeldListKeepsThePolicyInForce(t *testing.T) {
	for name, held := range map[string]string{"malformed": `["held@example.com"`, "null": `null`} {
		t.Run(name, func(t *testing.T) {
			cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: "ambit-system", UID: "uid-cm"},
				Data: map[string]string{"emails": `["gone@example.com"]`, "held": held}}
			r := &Reconciler{Live: fake.NewClientBuilder().WithObjects(cm).Build(), Namespace: "ambit-system", Route: RouteRef{Name: "ambit-llm"}}
			if p, err := r.offboarding(t.Context()); err != nil || p != nil {
				t.Fatalf("no last good list: policy %v, err %v (the policy in force must stay and the reconcile go on)", p, err)
			}
		})
	}
}

// L-7: with a last good held list, a broken one keeps that list on the policy and does not fail the reconcile.
func TestMalformedHeldListKeepsTheLastGoodList(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: "ambit-system", UID: "uid-cm"},
		Data: map[string]string{"emails": `["gone@example.com"]`, "held": `["held@example.com"]`}}
	c := fake.NewClientBuilder().WithObjects(cm).Build()
	r := &Reconciler{Live: c, Namespace: "ambit-system", Route: RouteRef{Name: "ambit-llm"}}
	if p, err := r.offboarding(t.Context()); err != nil || p == nil {
		t.Fatalf("first good list: policy %v, err %v", p, err)
	}
	cm.Data["held"] = `["held@example.com"` // broken after the good list
	if err := c.Update(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
	p, err := r.offboarding(t.Context())
	if err != nil || p == nil {
		t.Fatalf("after the list broke: policy %v, err %v", p, err)
	}
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	want := `!(` + identity.Principal(true) + ` in ["gone@example.com", "held@example.com"])`
	if len(e) == 0 || e[0] != want {
		t.Fatalf("expressions %v, want %q", e, want)
	}
}
