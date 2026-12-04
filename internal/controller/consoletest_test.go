package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func policyExpr(t *testing.T, o *unstructured.Unstructured) string {
	t.Helper()
	e, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
	if len(e) != 1 {
		t.Fatalf("%s: %d expressions", o.GetName(), len(e))
	}
	return e[0]
}

// The clause goes into both MCP access policies, keeps the expression it had, and the inventory finds a policy without it.
func TestConsoleTestClauseIsAddedToEveryMCPPolicy(t *testing.T) {
	private := policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)
	public := policyWith(PublicMCPBackendName+"-access", "mcp", `mcp.tool.target == "wiki"`)
	other := policyWith("ambit-offboarded", "traffic", `!(jwt.email in ["a@b"])`)
	objs := []*unstructured.Unstructured{private, public, other, modelWith("gpt", "true")}
	if m := ConsoleTestMCPMissing(objs); len(m) != 2 {
		t.Fatalf("before: missing %v, want both MCP policies", m)
	}
	AddConsoleTestClause(objs)
	for _, o := range []*unstructured.Unstructured{private, public} {
		e := policyExpr(t, o)
		if !strings.HasPrefix(e, "(") || !strings.HasSuffix(e, "&& ("+identity.ConsoleTestMCPScope+")") {
			t.Errorf("%s: %s", o.GetName(), e)
		}
	}
	if !strings.Contains(policyExpr(t, private), `mcp.tool.target == "time"`) {
		t.Error("the policy lost its own expression")
	}
	if m := ConsoleTestMCPMissing(objs); len(m) != 0 {
		t.Errorf("after: missing %v", m)
	}
	// the model and the other policy are not changed in step 1
	if e, _, _ := unstructured.NestedStringSlice(objs[3].Object, "spec", "policies", "authorization", "policy", "matchExpressions"); e[0] != "true" {
		t.Errorf("model changed: %v", e)
	}
	// adding twice does not stack the clause
	AddConsoleTestClause(objs)
	if strings.Count(policyExpr(t, private), identity.ConsoleTestMCPScope) != 1 {
		t.Error("the clause was added twice")
	}
}

// Audit-only mode: RelaxForAudit rewrites the MCP expression, and the clause added after it is still there.
func TestConsoleTestClauseSurvivesRelaxForAudit(t *testing.T) {
	res := Result{Objects: []*unstructured.Unstructured{policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)}}
	relaxed := RelaxForAudit(res, nil, func(*Result) {})
	AddConsoleTestClause(relaxed)
	if m := ConsoleTestMCPMissing(relaxed); len(m) != 0 {
		t.Errorf("missing %v", m)
	}
}

// The rules version names the clause: it differs from the version of the same objects without the contract tag, so an older
// controller (which has no tag) never publishes a version that a newer controller's mark can match.
func TestRulesVersionNamesTheConsoleTestContract(t *testing.T) {
	sum := sha256.Sum256([]byte("{}"))
	if RulesVersion(nil) == hex.EncodeToString(sum[:])[:12] {
		t.Error("the version does not name the console test contract")
	}
}

func testModeReconciler(cm *corev1.ConfigMap) *Reconciler {
	c := fake.NewClientBuilder().WithObjects(cm).Build()
	return &Reconciler{Client: c, Live: c, Namespace: "ambit-system"}
}

// The readiness mark is written only by publishMode, with the version it covers, and removed when the clause is missing.
func TestPublishModeWritesTheConsoleTestMark(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: AccessModeConfigMap, Namespace: "ambit-system"}, Data: map[string]string{"mode": "enforce"}}
	r := testModeReconciler(cm)
	if err := r.publishMode(t.Context(), "enforce", "v1", true); err != nil {
		t.Fatal(err)
	}
	var got corev1.ConfigMap
	_ = r.Live.Get(t.Context(), client.ObjectKey{Namespace: "ambit-system", Name: AccessModeConfigMap}, &got)
	if got.Data[ConsoleTestMCPKey] != "v1" || got.Data["rulesVersion"] != "v1" {
		t.Fatalf("data %v", got.Data)
	}
	if err := r.publishMode(t.Context(), "enforce", "v2", true); err != nil {
		t.Fatal(err)
	}
	_ = r.Live.Get(t.Context(), client.ObjectKey{Namespace: "ambit-system", Name: AccessModeConfigMap}, &got)
	if got.Data[ConsoleTestMCPKey] != "v2" {
		t.Errorf("mark %q, want the new version", got.Data[ConsoleTestMCPKey])
	}
	if err := r.publishMode(t.Context(), "enforce", "v3", false); err != nil {
		t.Fatal(err)
	}
	_ = r.Live.Get(t.Context(), client.ObjectKey{Namespace: "ambit-system", Name: AccessModeConfigMap}, &got)
	if _, ok := got.Data[ConsoleTestMCPKey]; ok {
		t.Errorf("the mark stays although the clause is missing: %v", got.Data)
	}
}

// The clause counts as in force only when the live object is Ambit's own and carries it. A policy by the same name that
// Ambit did not create is left alone by the apply, so it must keep the mark away.
func TestLiveConsoleTestClauseNeedsAnObjectAmbitOwnsWithTheClause(t *testing.T) {
	desired := policyWith(MCPBackendName+"-access", "mcp", `mcp.tool.target == "time"`)
	AddConsoleTestClause([]*unstructured.Unstructured{desired})
	live := func(managed bool, expr string) client.Reader {
		o := policyWith(MCPBackendName+"-access", "mcp", expr)
		o.SetNamespace("ns")
		if managed {
			o.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
		}
		return fake.NewClientBuilder().WithObjects(o).Build()
	}
	objs := []*unstructured.Unstructured{desired}
	with := policyExpr(t, desired)
	for name, tc := range map[string]struct {
		r    client.Reader
		miss bool
	}{
		"Ambit's own, with the clause":                 {live(true, with), false},
		"Ambit's own, without the clause":              {live(true, `mcp.tool.target == "time"`), true},
		"not made by Ambit, with a copy of the clause": {live(false, with), true},
		"absent": {fake.NewClientBuilder().Build(), true},
	} {
		if got := ConsoleTestLiveMissing(t.Context(), tc.r, "ns", objs); (len(got) > 0) != tc.miss {
			t.Errorf("%s: missing %v", name, got)
		}
	}
}
