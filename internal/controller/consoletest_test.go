package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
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
	if err := r.publishMode(t.Context(), "enforce", "v1", true, true); err != nil {
		t.Fatal(err)
	}
	var got corev1.ConfigMap
	_ = r.Live.Get(t.Context(), client.ObjectKey{Namespace: "ambit-system", Name: AccessModeConfigMap}, &got)
	if got.Data[ConsoleTestMCPKey] != "v1" || got.Data["rulesVersion"] != "v1" {
		t.Fatalf("data %v", got.Data)
	}
	if err := r.publishMode(t.Context(), "enforce", "v2", true, true); err != nil {
		t.Fatal(err)
	}
	_ = r.Live.Get(t.Context(), client.ObjectKey{Namespace: "ambit-system", Name: AccessModeConfigMap}, &got)
	if got.Data[ConsoleTestMCPKey] != "v2" {
		t.Errorf("mark %q, want the new version", got.Data[ConsoleTestMCPKey])
	}
	if err := r.publishMode(t.Context(), "enforce", "v3", false, false); err != nil {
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

// --- the model side (step 2) ---

// A test key for one Model reaches the objects made for that Model (its endpoints too) and no other: a fallback copy and a
// router line refuse it. The clause is added last, so audit-only relaxing cannot remove it.
func TestConsoleTestLLMClauseOnModelsEndpointsFallbackCopiesAndRouters(t *testing.T) {
	a, b := withEndpoints(model("a", "model-a"), "http://second.svc:8000/v1"), model("b", "model-b")
	a = withFallback(a, "b")
	rules := []v1.AccessRule{{ObjectMeta: metav1.ObjectMeta{Name: "all"}, Spec: v1.AccessRuleSpec{AllSignedIn: true, Models: []string{"a", "b", "auto"}}}}
	res, _ := compileWithRouters([]v1.Model{a, b}, rules, router("auto", "Rules", "b", v1.RouterRoute{Model: "a", Keywords: []string{"x"}}))
	if m := ConsoleTestLLMMissing(res.Objects); len(m) == 0 {
		t.Fatal("before the clause is added, the inventory must find every model object and router line")
	}
	for name, final := range map[string][]*unstructured.Unstructured{
		"enforce": res.Objects,
		"audit": RelaxForAudit(res, nil, func(r *Result) {
			CompileRouters([]v1.ModelRouter{router("auto", "Rules", "b", v1.RouterRoute{Model: "a", Keywords: []string{"x"}})}, []v1.Model{a, b}, r, route, nil, ClassifierInput{})
		}),
	} {
		AddConsoleTestLLMClause(final)
		AddConsoleTestLLMClause(final) // twice changes nothing
		if m := ConsoleTestLLMMissing(final); len(m) != 0 {
			t.Fatalf("%s: still missing %v", name, m)
		}
		objs := byName(final)
		for obj, want := range map[string]string{
			"a": `"model:a"`, "a-ep1": `"model:a"`, "b": `"model:b"`,
			"a-fb1": identity.NoConsoleTest, // a copy of b made for a: it must not accept a test key for b
		} {
			o := objs[obj]
			if o == nil {
				t.Fatalf("%s: no object %s in %v", name, obj, keys(objs))
			}
			e := expr(t, o)
			if !strings.HasSuffix(e, " && ("+modelClause(o)+")") || !strings.Contains(modelClause(o), want) {
				t.Errorf("%s: %s: %s, want the clause for %s", name, obj, e, want)
			}
		}
		if strings.Contains(expr(t, objs["a-fb1"]), `"model:b"`) {
			t.Errorf("%s: a fallback copy must not use modelOf()", name)
		}
		routers := 0
		for _, o := range final {
			if o.GetLabels()[RouterLabel] == "" {
				continue
			}
			routers++
			for _, l := range targets(t, o) {
				if !strings.HasSuffix(l[0], " && ("+identity.NoConsoleTest+")") {
					t.Errorf("%s: router line %q lacks the refusal", name, l[0])
				}
			}
		}
		if routers != 1 {
			t.Errorf("%s: %d router objects", name, routers)
		}
	}
}

func TestConsoleTestLLMMarkIsWrittenAndRemovedByItself(t *testing.T) {
	r := &Reconciler{Client: fake.NewClientBuilder().Build(), Namespace: "ns", Now: func() time.Time { return time.Unix(0, 0) }}
	r.Live = r.Client
	for _, tc := range []struct{ mcp, llm bool }{{true, true}, {true, false}, {false, true}} {
		if err := r.publishMode(t.Context(), "enforce", "v1", tc.mcp, tc.llm); err != nil {
			t.Fatal(err)
		}
		var cm corev1.ConfigMap
		if err := r.Live.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: AccessModeConfigMap}, &cm); err != nil {
			t.Fatal(err)
		}
		if (cm.Data[ConsoleTestMCPKey] == "v1") != tc.mcp || (cm.Data[ConsoleTestLLMKey] == "v1") != tc.llm {
			t.Errorf("%+v: data %v", tc, cm.Data)
		}
	}
}

func TestLiveLLMClauseNeedsObjectsAmbitOwns(t *testing.T) {
	desired := agentgatewayModel(model("a", "model-a"), Access{AllSignedIn: true}, route)
	AddConsoleTestLLMClause([]*unstructured.Unstructured{desired})
	llmAuth := func(expr string) *unstructured.Unstructured {
		o := policyWith(LLMAuthPolicy, "traffic", expr)
		o.SetNamespace("ns")
		return o
	}
	goodAuth := llmAuth(identity.NoConsoleTest + ` || request.path == "/v1/chat/completions"`)
	mk := func(managed bool, e string, auth *unstructured.Unstructured) client.Reader {
		o := desired.DeepCopy()
		o.SetNamespace("ns")
		if e == "" { // the authorization block is gone
			unstructured.RemoveNestedField(o.Object, "spec", "policies", "authorization")
		} else {
			_ = unstructured.SetNestedStringSlice(o.Object, []string{e}, modelAuthPath...)
		}
		o.SetLabels(map[string]string{})
		o.SetOwnerReferences(nil)
		if managed {
			o.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
		}
		b := fake.NewClientBuilder().WithObjects(o)
		if auth != nil {
			b = b.WithObjects(auth)
		}
		return b.Build()
	}
	with := expr(t, desired)
	for name, tc := range map[string]struct {
		r    client.Reader
		miss bool
	}{
		"own with clause":                    {mk(true, with, goodAuth), false},
		"own without the clause":             {mk(true, "true", goodAuth), true},
		"foreign with a copy":                {mk(false, with, goodAuth), true},
		"absent":                             {fake.NewClientBuilder().WithObjects(goodAuth).Build(), true},
		"the authorization block is gone":    {mk(true, "", goodAuth), true},
		"the LLM auth policy is the old one": {mk(true, with, llmAuth(`request.path in ["/v1/chat/completions", "/v1/embeddings"]`)), true},
		"no LLM auth policy":                 {mk(true, with, nil), true},
	} {
		if got := ConsoleTestLLMLiveMissing(t.Context(), tc.r, "ns", []*unstructured.Unstructured{desired}); (len(got) > 0) != tc.miss {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The live check reads the models of the namespace with one List, not one Get per model, and a failed List proves nothing.
func TestLiveLLMClauseReadsModelsWithOneList(t *testing.T) {
	var objs []*unstructured.Unstructured
	var live []client.Object
	for _, n := range []string{"a", "b", "c"} {
		o := agentgatewayModel(model(n, "model-"+n), Access{AllSignedIn: true}, route)
		AddConsoleTestLLMClause([]*unstructured.Unstructured{o})
		objs = append(objs, o)
		c := o.DeepCopy()
		c.SetNamespace("ns")
		c.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
		c.SetOwnerReferences(nil)
		live = append(live, c)
	}
	var gets, lists int
	var listErr error
	r := fake.NewClientBuilder().WithObjects(live...).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*unstructured.Unstructured); ok && obj.GetObjectKind().GroupVersionKind().Kind == "AgentgatewayModel" {
				gets++
			}
			return cl.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, cl client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
			lists++
			if listErr != nil {
				return listErr
			}
			return cl.List(ctx, l, opts...)
		},
	}).Build()
	missing := func() []string { // the chart's LLM auth policy is not part of this test
		return slices.DeleteFunc(ConsoleTestLLMLiveMissing(t.Context(), r, "ns", objs), func(n string) bool { return n == LLMAuthPolicy })
	}
	missing()
	if gets != 0 || lists != 1 {
		t.Errorf("%d Gets and %d Lists of models: want one List", gets, lists)
	}
	stale := objs[0].DeepCopy()
	stale.SetName("old-name")
	stale.SetNamespace("ns")
	stale.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
	_ = unstructured.SetNestedStringSlice(stale.Object, []string{"true"}, modelAuthPath...)
	if err := r.Create(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if m := missing(); len(m) != 1 || m[0] != "old-name" {
		t.Errorf("an Ambit model object without the clause that the controller no longer wants must be found: %v", m)
	}
	bare := stale.DeepCopy() // an Ambit object with no authorization block and no router label would serve a test key
	bare.SetName("old-bare")
	bare.SetResourceVersion("")
	unstructured.RemoveNestedField(bare.Object, "spec", "policies", "authorization")
	if err := r.Create(t.Context(), bare); err != nil {
		t.Fatal(err)
	}
	if m := missing(); len(m) != 2 {
		t.Errorf("a stale Ambit object with no authorization block must be found too: %v", m)
	}
	listErr = context.DeadlineExceeded
	if m := ConsoleTestLLMLiveMissing(t.Context(), r, "ns", nil); !slices.Contains(m, "AgentgatewayModel list") {
		t.Errorf("a failed List with no model object wanted must prove nothing: %v", m)
	}
	m := missing()
	for _, o := range objs {
		if !slices.Contains(m, o.GetName()) {
			t.Errorf("a failed List must leave %s unproven: %v", o.GetName(), m)
		}
	}
}

// A stale Ambit object (one the controller no longer wants) blocks the model button only when it lacks its clause: a router
// line without the refusal and a model object without its clause block it; the same objects with the clause do not.
func TestLiveLLMClauseStaleModelAndRouterObjects(t *testing.T) {
	a, b := withEndpoints(model("a", "model-a"), "http://second.svc:8000/v1"), model("b", "model-b")
	rules := []v1.AccessRule{{ObjectMeta: metav1.ObjectMeta{Name: "all"}, Spec: v1.AccessRuleSpec{AllSignedIn: true, Models: []string{"a", "b", "auto"}}}}
	res, _ := compileWithRouters([]v1.Model{a, b}, rules, router("auto", "Rules", "b", v1.RouterRoute{Model: "a", Keywords: []string{"x"}}))
	AddConsoleTestLLMClause(res.Objects)
	var routerObj, modelObj *unstructured.Unstructured
	for _, o := range res.Objects {
		switch {
		case o.GetKind() == "AgentgatewayModel" && o.GetLabels()[RouterLabel] != "" && routerObj == nil:
			routerObj = o
		case llmModelObject(o) && modelObj == nil:
			modelObj = o
		}
	}
	if routerObj == nil || modelObj == nil {
		t.Fatal("the compiled objects hold no router and no model object")
	}
	stale := func(o *unstructured.Unstructured, edit func(*unstructured.Unstructured)) []string {
		c := o.DeepCopy()
		c.SetName("old-" + o.GetName())
		c.SetNamespace("ns")
		labels := o.GetLabels()
		labels["app.kubernetes.io/managed-by"] = "ambit"
		c.SetLabels(labels)
		c.SetOwnerReferences(nil)
		edit(c)
		r := fake.NewClientBuilder().WithObjects(c).Build()
		return slices.DeleteFunc(ConsoleTestLLMLiveMissing(t.Context(), r, "ns", nil), func(n string) bool { return n == LLMAuthPolicy })
	}
	noEdit := func(*unstructured.Unstructured) {}
	if m := stale(routerObj, noEdit); len(m) != 0 {
		t.Errorf("a stale router with the refusal on its lines must not block: %v", m)
	}
	if m := stale(modelObj, noEdit); len(m) != 0 {
		t.Errorf("a stale model object with its clause must not block: %v", m)
	}
	if m := stale(routerObj, func(c *unstructured.Unstructured) {
		lines := routerLines(c)
		for _, l := range lines {
			m := l.(map[string]any)
			m["when"] = strings.TrimSuffix(m["when"].(string), suffixOf(identity.NoConsoleTest))
		}
		_ = unstructured.SetNestedSlice(c.Object, lines, "spec", "virtualModel", "conditional", "targets")
	}); len(m) != 1 {
		t.Errorf("a stale router without the refusal must block: %v", m)
	}
}
