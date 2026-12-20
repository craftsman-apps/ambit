package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func createBase(t *testing.T, ns string) *corev1.ConfigMap {
	t.Helper()
	base := baseConfigMap(testBase)
	base.Namespace, base.UID = ns, ""
	if err := envClient.Create(t.Context(), base); err != nil {
		t.Fatal(err)
	}
	return base
}

func accessLogOf(ctx context.Context, ns string) (*unstructured.Unstructured, error) {
	return genGet(ctx, ns, "AgentgatewayPolicy", AccessLogPolicy)
}

// attributes returns the access-log attributes by name.
func attributes(p *unstructured.Unstructured) map[string]string {
	out := map[string]string{}
	attrs, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	for _, a := range attrs {
		m := a.(map[string]any)
		out[m["name"].(string)] = m["expression"].(string)
	}
	return out
}

func accessMode(ctx context.Context, ns string) (map[string]string, error) {
	var cm corev1.ConfigMap
	err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: AccessModeConfigMap}, &cm)
	return cm.Data, err
}

// The controller writes ambit-access-log (the chart's old name) from the base ConfigMap, in enforce mode too, and
// writes it again when it is deleted. ambit-access-mode publishes the mode and the rules version with their times.
func TestAccessLogPolicyFromTheBase(t *testing.T) {
	needEnv(t)
	ns := "ambit-accesslog"
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	base := createBase(t, ns)
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}}, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}}) // TestReconcilerAgainstAPIServer runs one too
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	r := &Reconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: now}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()

	var p *unstructured.Unstructured
	eventually(t, "access-log policy", func() error {
		p, err = accessLogOf(ctx, ns)
		return err
	})
	if p.GetLabels()["app.kubernetes.io/managed-by"] != "ambit-controller" {
		t.Errorf("labels %v", p.GetLabels())
	}
	if refs := p.GetOwnerReferences(); len(refs) != 1 || refs[0].Kind != "ConfigMap" || refs[0].UID != base.UID {
		t.Errorf("owner %v", refs)
	}
	a := attributes(p)
	if a["jwt.email"] != "jwt.email" || a["ambit.router"] != "metadata.ambit_requested_model" || a["ambit.accessMode"] != `"enforce"` {
		t.Errorf("attributes %v", a)
	}
	var first map[string]string
	eventually(t, "ambit-access-mode", func() error {
		first, err = accessMode(ctx, ns)
		if err == nil && `"`+first["rulesVersion"]+`"` != attributes(p)["ambit.rulesVersion"] {
			p, _ = accessLogOf(ctx, ns)
			return fmt.Errorf("published %v, policy %v", first, attributes(p))
		}
		return err
	})
	if first["mode"] != "enforce" || first["modeSince"] != "2026-10-15T10:00:00Z" || first["rulesSince"] != "2026-10-15T10:00:00Z" || len(first["rulesVersion"]) != 12 {
		t.Errorf("published %v", first)
	}

	// Deleted by hand (or by Helm, upgrading from a chart that rendered it): written again.
	if err := envClient.Delete(ctx, p); err != nil {
		t.Fatal(err)
	}
	eventually(t, "access-log policy recreated", func() error {
		q, err := accessLogOf(ctx, ns)
		if err == nil && q.GetUID() == p.GetUID() {
			return fmt.Errorf("still the deleted object")
		}
		return err
	})

	// A rules change: a new rules version since the new time; the mode keeps its time.
	clock = clock.Add(time.Hour)
	var ar v1.AccessRule
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "eng"}, &ar); err != nil {
		t.Fatal(err)
	}
	ar.Spec.Groups = []string{"eng", "ops"}
	if err := envClient.Update(ctx, &ar); err != nil {
		t.Fatal(err)
	}
	eventually(t, "new rules version", func() error {
		d, err := accessMode(ctx, ns)
		if err != nil {
			return err
		}
		if d["rulesVersion"] == first["rulesVersion"] {
			return fmt.Errorf("still %v", d)
		}
		if d["rulesSince"] != "2026-10-15T11:00:00Z" || d["modeSince"] != first["modeSince"] || d["mode"] != "enforce" {
			return fmt.Errorf("published %v", d)
		}
		q, err := accessLogOf(ctx, ns)
		if err != nil || attributes(q)["ambit.rulesVersion"] != `"`+d["rulesVersion"]+`"` {
			return fmt.Errorf("policy %v (%v)", q, err)
		}
		return nil
	})
}

// A mode change sets modeSince; the policy's ambit.accessMode follows the mode.
func TestAccessModeChangeIsPublished(t *testing.T) {
	needEnv(t)
	ns := "ambit-accessmode"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	clock := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock }}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	before, _ := accessMode(ctx, ns)
	clock = clock.Add(time.Hour)
	r.AccessMode = "audit"
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	after, _ := accessMode(ctx, ns)
	if after["mode"] != "audit" || after["modeSince"] != "2026-10-15T11:00:00Z" || after["rulesSince"] != before["rulesSince"] || after["rulesVersion"] != before["rulesVersion"] {
		t.Errorf("before %v, after %v", before, after)
	}
	p, err := accessLogOf(ctx, ns)
	if err != nil || attributes(p)["ambit.accessMode"] != `"audit"` {
		t.Fatalf("policy %v (%v)", p, err)
	}
	// A pass with no change writes nothing new.
	clock = clock.Add(time.Hour)
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if again, _ := accessMode(ctx, ns); again["modeSince"] != after["modeSince"] || again["rulesSince"] != after["rulesSince"] {
		t.Errorf("idle pass changed %v to %v", after, again)
	}
}

// Evidence off (no base ConfigMap): no access-log policy, as before; the mode is still published.
func TestNoAccessLogWithoutTheBase(t *testing.T) {
	needEnv(t)
	ns := "ambit-accesslog-off"
	namespace(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
		t.Fatalf("access-log policy without a base: %v", err)
	}
	if d, err := accessMode(ctx, ns); err != nil || d["mode"] != "enforce" {
		t.Fatalf("mode %v (%v)", d, err)
	}
	if err := (&AccessLogStartup{Client: envClient, Namespace: ns}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
		t.Fatalf("startup wrote a policy without a base: %v", err)
	}
}

// At start, before it reports ready, the controller writes the policy when it is missing or still the chart's
// (an upgrade from a chart that rendered it). It does not touch a policy the controller already wrote: during a
// rolling update the leader (in the old mode) owns it.
func TestAccessLogWrittenBeforeReady(t *testing.T) {
	needEnv(t)
	ns := "ambit-accesslog-start"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	gemma := modelWith("gemma", `jwt.groups.exists(g, g in ["eng"])`)
	gemma.SetNamespace(ns)
	gemma.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
	_ = unstructured.SetNestedField(gemma.Object, []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"}}, "spec", "parentRefs")
	_ = unstructured.SetNestedField(gemma.Object, map[string]any{"model": "google/gemma"}, "spec", "match")
	if err := envClient.Create(ctx, gemma); err != nil {
		t.Fatal(err)
	}
	// The chart's policy, as Helm left it.
	helmOwned := policyWith(AccessLogPolicy, "traffic", "true")
	helmOwned.SetNamespace(ns)
	helmOwned.SetAnnotations(map[string]string{"meta.helm.sh/release-name": "ambit"})
	helmOwned.Object["spec"] = map[string]any{"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "ambit"}},
		"frontend": map[string]any{"accessLog": map[string]any{"attributes": map[string]any{"add": []any{map[string]any{"name": "jwt.email", "expression": "jwt.email"}}}}}}
	if err := envClient.Create(ctx, helmOwned); err != nil {
		t.Fatal(err)
	}
	s := &AccessLogStartup{Client: envClient, Namespace: ns}
	if s.Ready(nil) == nil {
		t.Fatal("ready before the policy was written")
	}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(nil); err != nil {
		t.Fatalf("not ready after start: %v", err)
	}
	p, err := accessLogOf(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	a := attributes(p)
	// The rules in force are the live generated objects' expressions.
	want := RulesVersion([]*unstructured.Unstructured{gemma})
	if p.GetLabels()["app.kubernetes.io/managed-by"] != "ambit-controller" || a["ambit.accessMode"] != `"enforce"` || a["ambit.rulesVersion"] != `"`+want+`"` || a["ambit.router"] == "" {
		t.Fatalf("policy %v %v", p.GetLabels(), a)
	}

	// Already the controller's: left as the leader wrote it.
	_ = unstructured.SetNestedSlice(p.Object, []any{map[string]any{"name": "ambit.accessMode", "expression": `"audit"`}}, "spec", "frontend", "accessLog", "attributes", "add")
	if err := envClient.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := (&AccessLogStartup{Client: envClient, Namespace: ns}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	q, _ := accessLogOf(ctx, ns)
	if a := attributes(q); len(a) != 1 || a["ambit.accessMode"] != `"audit"` {
		t.Fatalf("startup rewrote the leader's policy: %v", a)
	}
}

// F3: a controller that starts while the policy is missing writes it with the mode and rules version that are published (an
// audit-only install: "audit" and the version of its rules in force), not with "enforce" and the version of the relaxed objects that are
// in the cluster; and without the audit and refusal fields, which the steps of the controller write.
func TestStartupWritesTheMissingPolicyWithThePublishedMode(t *testing.T) {
	needEnv(t)
	ns := "ambit-accesslog-start-published"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	published := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: AccessModeConfigMap, Namespace: ns},
		Data: map[string]string{"mode": "audit", "rulesVersion": "fee46f782b1e"}}
	if err := envClient.Create(ctx, published); err != nil {
		t.Fatal(err)
	}
	// A relaxed object of audit-only mode: its hash is not the published version.
	relaxed := modelWith("gemma", `true`)
	relaxed.SetNamespace(ns)
	relaxed.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
	_ = unstructured.SetNestedField(relaxed.Object, []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"}}, "spec", "parentRefs")
	_ = unstructured.SetNestedField(relaxed.Object, map[string]any{"model": "google/gemma"}, "spec", "match")
	if err := envClient.Create(ctx, relaxed); err != nil {
		t.Fatal(err)
	}
	if err := (&AccessLogStartup{Client: envClient, Namespace: ns}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := accessLogOf(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	a := attributes(p)
	if a["ambit.accessMode"] != `"audit"` || a["ambit.rulesVersion"] != `"fee46f782b1e"` {
		t.Errorf("mode %s, version %s, want the published audit and fee46f782b1e", a["ambit.accessMode"], a["ambit.rulesVersion"])
	}
	for name := range a {
		if strings.HasPrefix(name, "ambit.wouldRefuse") || name == "ambit.refusal" {
			t.Errorf("the restored policy has the field %s", name)
		}
	}
}

// Access snapshots (evidence exports): one at the first active pass, none while nothing changes, one when only an
// argument limit changes (the rules version stays), one on a mode change.
func TestAccessSnapshotsFollowTheRulesInForce(t *testing.T) {
	needEnv(t)
	ns := "ambit-snapshots"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	ar := &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"},
		Servers: []v1.ServerAccess{{Name: "github", Tools: []string{"list_issues"}, Arguments: []v1.ArgumentRule{{Name: "per_page", Max: "10"}}}}}}
	if err := envClient.Create(ctx, ar); err != nil {
		t.Fatal(err)
	}
	c := &captured{}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, ArgumentLimits: true,
		Snapshots: &Snapshots{Send: c.send}}
	pass := func() map[string]string {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
		d, err := accessMode(ctx, ns)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := pass()
	if c.n() != 1 || attrsOf(c.recs[0])["ambit.rulesVersion"] != first["rulesVersion"] || attrsOf(c.recs[0])["ambit.snapshot.accessMode"] != "enforce" {
		t.Fatalf("first pass: %d records (published %v)", c.n(), first)
	}
	pass()
	if c.n() != 1 {
		t.Errorf("no change: %d records, want 1", c.n())
	}
	if err := envClient.Get(ctx, client.ObjectKeyFromObject(ar), ar); err != nil {
		t.Fatal(err)
	}
	ar.Spec.Servers[0].Arguments[0].Max = "20"
	if err := envClient.Update(ctx, ar); err != nil {
		t.Fatal(err)
	}
	if d := pass(); d["rulesVersion"] != first["rulesVersion"] {
		t.Fatalf("an argument limit changed the rules version (%s → %s): the test no longer shows the hash trigger", first["rulesVersion"], d["rulesVersion"])
	}
	if c.n() != 2 || !strings.Contains(c.recs[1].Body.GetStringValue(), `"max":"20"`) {
		t.Errorf("argument limit change: %d records", c.n())
	}
	r.AccessMode = "audit"
	pass()
	if c.n() != 3 || attrsOf(c.recs[2])["ambit.snapshot.accessMode"] != "audit" {
		t.Errorf("mode change: %d records", c.n())
	}
}

// With a public Gateway (frontDoor.enabled) the controller writes one access-log policy for each Gateway, the second
// one saying ambit.ingress "public"; the startup writes both before it is ready; with the front door turned off the
// public policy is removed again (its Gateway is gone) and the private one is left alone.
func TestPublicAccessLogPolicyIsWrittenAndRemoved(t *testing.T) {
	needEnv(t)
	ns := "ambit-accesslog-public"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	s := &AccessLogStartup{Client: envClient, Namespace: ns, PublicGateway: "ambit-public"}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
		if _, err := genGet(ctx, ns, "AgentgatewayPolicy", name); err != nil {
			t.Fatalf("startup did not write %s: %v", name, err)
		}
	}
	// A restart with only the private policy left (an upgrade that turns the front door on) writes the public one only.
	if err := envClient.Delete(ctx, mustGen(t, ctx, ns, PublicAccessLogPolicy)); err != nil {
		t.Fatal(err)
	}
	before, _ := genGet(ctx, ns, "AgentgatewayPolicy", AccessLogPolicy)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	pub, err := genGet(ctx, ns, "AgentgatewayPolicy", PublicAccessLogPolicy)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := genGet(ctx, ns, "AgentgatewayPolicy", AccessLogPolicy)
	if before.GetResourceVersion() != after.GetResourceVersion() {
		t.Error("startup rewrote the private policy")
	}
	refs, _, _ := unstructured.NestedSlice(pub.Object, "spec", "targetRefs")
	if len(refs) != 1 || refs[0].(map[string]any)["name"] != "ambit-public" || attributes(pub)["ambit.ingress"] != `"public"` {
		t.Fatalf("public policy: %v %v", refs, attributes(pub))
	}

	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.writeAccessLog(ctx, "enforce", "abc", nil); err != nil { // front door off
		t.Fatal(err)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayPolicy", PublicAccessLogPolicy); !apierrors.IsNotFound(err) {
		t.Fatalf("the public policy stays with the front door off: %v", err)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayPolicy", AccessLogPolicy); err != nil {
		t.Fatalf("the private policy is gone: %v", err)
	}
	r.PublicGateway = "ambit-public"
	gs, err := r.writeAccessLog(ctx, "enforce", "abc", nil)
	if err != nil || len(gs) != 2 {
		t.Fatalf("written for the gate: %d (%v)", len(gs), err)
	}
}

func mustGen(t *testing.T, ctx context.Context, ns, name string) *unstructured.Unstructured {
	t.Helper()
	p, err := genGet(ctx, ns, "AgentgatewayPolicy", name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// #564: the access log's refusal reason names the people who are offboarded and the agents that are stopped, and follows
// both lists as they change, with no change of the rules.
func TestAccessLogRefusalFollowsTheLists(t *testing.T) {
	needEnv(t)
	ns := "ambit-accesslog-refusal"
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	base := createBase(t, ns)
	base.Data["llmHost"], base.Data["mcpHost"] = "llm.example.com", "mcp.example.com"
	if err := envClient.Update(ctx, base); err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}}, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	refusal := func(want ...string) func() error {
		return func() error {
			p, err := accessLogOf(ctx, ns)
			if err != nil {
				return err
			}
			e, ok := attributes(p)[RefusalAttr]
			if !ok {
				return fmt.Errorf("no %s attribute", RefusalAttr)
			}
			for _, w := range want {
				if !strings.Contains(e, w) {
					return fmt.Errorf("%s lacks %s", RefusalAttr, w)
				}
			}
			return nil
		}
	}
	eventually(t, "the refusal reason is written", refusal(`"invalid-key"`))
	if p, _ := accessLogOf(ctx, ns); strings.Contains(attributes(p)[RefusalAttr], "leaver@example.com") {
		t.Fatal("a person who is not offboarded is in the expression")
	}
	offboard(t, ns, `["leaver@example.com"]`)
	eventually(t, "an offboarded person is named", refusal(`"leaver@example.com"`, `"offboarded"`))
	b, _ := json.Marshal(StopList{Gen: 1, Entries: []StopEntry{{Kind: "agent", Name: "stopped-bot", Gen: 1, Slot: 0, RequestedAt: time.Now()}}})
	if err := envClient.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: StopsConfigMap, Namespace: ns}, Data: map[string]string{"list.json": string(b)}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a stopped agent is named", refusal(`"stopped-bot"`, `"agent-stopped"`, `"leaver@example.com"`))
	offboard(t, ns, `[]`)
	eventually(t, "an offboarded person who is back is not named", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && strings.Contains(attributes(p)[RefusalAttr], "leaver@example.com") {
			return fmt.Errorf("still named")
		}
		return err
	})
}

// The access log is evidence: an offboarding is applied although the access-log policy cannot be written (security review of
// #570, M1). Before this was fixed, the refusal reasons were rewritten first and their error held back the offboarding policy.
func TestOffboardingDoesNotWaitForTheAccessLog(t *testing.T) {
	needEnv(t)
	ns := "ambit-offboard-before-log"
	namespace(t, ns)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	base := createBase(t, ns)
	mgr, err := ctrl.NewManager(envCfg.Config, ctrl.Options{Scheme: envScheme,
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}}, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	eventually(t, "the access log is written", func() error { _, err := accessLogOf(ctx, ns); return err })
	base.Data["spec.yaml"] = "targetRefs: [unclosed" // any failure of the access-log write
	if err := envClient.Update(ctx, base); err != nil {
		t.Fatal(err)
	}
	offboard(t, ns, `["leaver@example.com"]`)
	eventually(t, "the person is offboarded although the access log cannot be written", func() error {
		if !strings.Contains(offboardedExpr(ctx, ns), "leaver@example.com") {
			return fmt.Errorf("not offboarded")
		}
		return nil
	})
}
