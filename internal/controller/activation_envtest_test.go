package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// playAgentgateway writes agentgateway's verdict on the object's current generation, as its controller would.
func playAgentgateway(t *testing.T, ns, kind, name string) {
	t.Helper()
	o, err := genGet(t.Context(), ns, kind, name)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	c := func(typ string) any {
		return map[string]any{"type": typ, "status": "True", "reason": typ, "message": "ok", "observedGeneration": o.GetGeneration(), "lastTransitionTime": now}
	}
	if kind == "AgentgatewayModel" {
		_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"controllerName": agentgatewayController,
			"parentRef": map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"}, "conditions": []any{c("Accepted")}}}, "status", "parents")
	} else {
		_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"controllerName": agentgatewayController,
			"ancestorRef": map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "ambit"}, "conditions": []any{c("Accepted"), c("Attached")}}}, "status", "ancestors")
	}
	if err := envClient.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

func pendingOf(t *testing.T, ns string) map[string]string {
	t.Helper()
	d, _ := accessMode(t.Context(), ns)
	if d["pending"] == "" {
		return nil
	}
	var p map[string]string
	if err := json.Unmarshal([]byte(d["pending"]), &p); err != nil {
		t.Fatalf("pending %q: %v", d["pending"], err)
	}
	return p
}

// pendingStep waits until the change is pending at the step. A step writes its objects first and records itself in the pending
// record after that, so a test that has seen the objects may still read the record of the step before (or none).
func pendingStep(t *testing.T, ns, step string) {
	t.Helper()
	eventually(t, "the change is pending at the step "+step, func() error {
		if p := pendingOf(t, ns); p["step"] != step {
			return fmt.Errorf("pending %v", p)
		}
		return nil
	})
}

// stays checks for a while that a condition keeps holding: the next step must not move before the status.
func stays(t *testing.T, what string, f func() error) {
	t.Helper()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if err := f(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
}

func reconcileAsync(r *Reconciler) chan error {
	done := make(chan error, 1)
	go func() { _, err := r.Reconcile(context.Background(), reconcile.Request{}); done <- err }()
	return done
}

func wait(t *testing.T, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("reconcile did not finish")
	}
}

func ruleReady(t *testing.T, ns, name string) metav1.Condition {
	t.Helper()
	var ar v1.AccessRule
	if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, &ar); err != nil {
		t.Fatal(err)
	}
	if c := meta.FindStatusCondition(ar.Status.Conditions, "Ready"); c != nil {
		return *c
	}
	return metav1.Condition{}
}

// Enforce mode: authorization first, then the access log; each waits for agentgateway's status, and the rules
// version is published only after the last one. A step that never becomes active stops the change there.
func TestRulesChangeStepsWaitForAgentgateway(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-enforce"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	pendingStep(t, ns, "authorization")
	stays(t, "access log waits for authorization", func() error {
		if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
			return fmt.Errorf("access log written: %v", err)
		}
		if d, _ := accessMode(ctx, ns); d["mode"] != "" || d["rulesVersion"] != "" {
			return fmt.Errorf("published early: %v", d)
		}
		if p := pendingOf(t, ns); p["step"] != "authorization" || p["mode"] != "enforce" || p["error"] != "" {
			return fmt.Errorf("pending %v", p)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	pendingStep(t, ns, "access log")
	stays(t, "published only after the access log is active", func() error {
		if d, _ := accessMode(ctx, ns); d["rulesVersion"] != "" {
			return fmt.Errorf("published early: %v", d)
		}
		if p := pendingOf(t, ns); p["step"] != "access log" {
			return fmt.Errorf("pending %v", p)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
	first, _ := accessMode(ctx, ns)
	if first["mode"] != "enforce" || len(first["rulesVersion"]) != 12 || first["pending"] != "" {
		t.Fatalf("published %v", first)
	}

	// A rules change whose authorization agentgateway never applies: stopped at that step, old values kept.
	r.Activation.Timeout = 300 * time.Millisecond
	var ar v1.AccessRule
	_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "eng"}, &ar)
	ar.Spec.Groups = []string{"eng", "ops"}
	if err := envClient.Update(ctx, &ar); err != nil {
		t.Fatal(err)
	}
	res, err := r.Reconcile(ctx, reconcile.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter <= 0 {
		t.Errorf("a stalled change is not retried: %v", res)
	}
	c := ruleReady(t, ns, "eng")
	if c.Status != metav1.ConditionFalse || c.Reason != "RulesNotActive" ||
		c.Message != "waiting for agentgateway to apply AgentgatewayModel/gemma generation 2: Accepted is True (Accepted: ok) for generation 1" {
		t.Errorf("rule condition %+v", c)
	}
	if d, _ := accessMode(ctx, ns); d["rulesVersion"] != first["rulesVersion"] || d["rulesSince"] != first["rulesSince"] {
		t.Errorf("published %v, want the old %v", d, first)
	}
	if p := pendingOf(t, ns); p["step"] != "authorization" || !strings.Contains(p["error"], "AgentgatewayModel/gemma generation 2") || p["rulesVersion"] == first["rulesVersion"] {
		t.Errorf("pending %v", p)
	}
	if p, _ := accessLogOf(ctx, ns); attributes(p)["ambit.rulesVersion"] != `"`+first["rulesVersion"]+`"` {
		t.Errorf("the access log moved past the stopped step: %v", attributes(p))
	}

	// agentgateway catches up: the retry resumes from the stopped step (the model is not written again).
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	r.Activation.Timeout = 10 * time.Second
	done = reconcileAsync(r)
	eventually(t, "access log with the new version", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && attributes(p)["ambit.rulesVersion"] == `"`+first["rulesVersion"]+`"` {
			return fmt.Errorf("old version")
		}
		return err
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
	if d, _ := accessMode(ctx, ns); d["rulesVersion"] == first["rulesVersion"] || d["pending"] != "" {
		t.Errorf("published %v", d)
	}
	if c := ruleReady(t, ns, "eng"); c.Status != metav1.ConditionTrue {
		t.Errorf("rule condition after the change became active: %+v", c)
	}

	// A mode switch that stops: ModeSwitchStalled, the old mode kept.
	r.AccessMode, r.Activation.Timeout = "audit", 300*time.Millisecond
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := ruleReady(t, ns, "eng"); c.Reason != "ModeSwitchStalled" || !strings.HasPrefix(c.Message, "waiting for agentgateway to apply AgentgatewayPolicy/ambit-access-log generation 3: ") {
		t.Errorf("rule condition %+v", c)
	}
	if d, _ := accessMode(ctx, ns); d["mode"] != "enforce" {
		t.Errorf("published %v", d)
	}
	if p := pendingOf(t, ns); p["mode"] != "audit" || p["step"] != "access log" {
		t.Errorf("pending %v", p)
	}
}

// Audit mode: the access log first, then authorization; nothing is written before the access log is active.
func TestAuditOrderWritesTheAccessLogFirst(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-audit"
	namespace(t, ns)
	ctx := t.Context()
	createBase(t, ns)
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	stays(t, "authorization waits for the access log", func() error {
		if _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); !apierrors.IsNotFound(err) {
			return fmt.Errorf("authorization written: %v", err)
		}
		return nil
	})
	if p, _ := accessLogOf(ctx, ns); attributes(p)["ambit.accessMode"] != `"audit"` || attributes(p)["ambit.wouldRefuse"] == "" {
		t.Fatalf("attributes %v: the audit fields must be there before authorization is relaxed", attributes(p))
	}
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	wait(t, done)
	if d, _ := accessMode(ctx, ns); d["mode"] != "audit" || d["pending"] != "" {
		t.Fatalf("published %v", d)
	}
}

func gateFixture(t *testing.T, ns string) {
	t.Helper()
	namespace(t, ns)
	createBase(t, ns)
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma"}}},
	} {
		if err := envClient.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
}

func offboard(t *testing.T, ns string, emails string) {
	t.Helper()
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: OffboardedConfigMap, Namespace: ns}}
	_, err := controllerutil.CreateOrUpdate(t.Context(), envClient, cm, func() error {
		cm.Data = map[string]string{"emails": emails}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func offboardedExpr(ctx context.Context, ns string) string {
	p, err := genGet(ctx, ns, "AgentgatewayPolicy", "ambit-offboarded")
	if err != nil {
		return ""
	}
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	return strings.Join(e, " ")
}

// A change that waits for agentgateway never holds back what must apply at once: offboarding, deletions, and the
// access-log policy written again after a delete. Audit order: the access log is the first step, authorization
// (where offboarding lives) waits behind it.
func TestWaitingChangeStillOffboardsAndKeepsTheAccessLog(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-urgent"
	gateFixture(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	// While the access-log step waits: a leaver is offboarded, and someone deletes the access-log policy.
	offboard(t, ns, `["leaver@example.com"]`)
	eventually(t, "offboarding applied while the change waits", func() error {
		if e := offboardedExpr(ctx, ns); !strings.Contains(e, `"leaver@example.com"`) {
			return fmt.Errorf("offboarding policy %q", e)
		}
		return nil
	})
	if err := envClient.Delete(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "agentgateway.dev/v1alpha1",
		"kind": "AgentgatewayPolicy", "metadata": map[string]any{"name": AccessLogPolicy, "namespace": ns}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "access log written again while the change waits", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && p.GetDeletionTimestamp() != nil {
			return fmt.Errorf("still being deleted")
		}
		return err
	})
	if _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); !apierrors.IsNotFound(err) {
		t.Fatalf("authorization written before the access log was active: %v", err)
	}
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	wait(t, done)
}

// deleteAccessLogOnce deletes the access-log policy the first time the gate lists Events while the policy exists. The
// gate lists Events at the start of each check, after it has applied what must not wait: this is the delete landing
// between those two moments.
type deleteAccessLogOnce struct {
	client.Reader
	t    *testing.T
	ns   string
	done bool
}

func (d *deleteAccessLogOnce) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.EventList); ok && !d.done {
		if _, err := accessLogOf(ctx, d.ns); err == nil {
			d.done = true
			p := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "agentgateway.dev/v1alpha1",
				"kind": "AgentgatewayPolicy", "metadata": map[string]any{"name": AccessLogPolicy, "namespace": d.ns}}}
			if err := envClient.Delete(ctx, p); err != nil {
				d.t.Error(err)
			}
		}
	}
	return d.Reader.List(ctx, list, opts...)
}

// The access-log policy is deleted just after the gate applied what must not wait and just before it checks the step
// (the first poll, forced here). The gone policy is not "nothing left to apply": the step must wait until the policy
// is written again and agentgateway has accepted it. Regression for #361.
func TestAccessLogDeletedBetweenApplyAndCheckStillWaits(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-race"
	gateFixture(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: &deleteAccessLogOnce{Reader: envClient, t: t, ns: ns}, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "access log written again", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && p.GetDeletionTimestamp() != nil {
			return fmt.Errorf("still being deleted")
		}
		return err
	})
	stays(t, "authorization waits for the access log", func() error {
		if _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); !apierrors.IsNotFound(err) {
			return fmt.Errorf("authorization written before the access log was active: %v", err)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	wait(t, done)
}

// Offboarding written while a step waits its settle time applies at once, not when the settle time ends.
func TestOffboardingAppliesDuringTheSettleWait(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-settle"
	gateFixture(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond, Settle: 3 * time.Second}}
	done := reconcileAsync(r)
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	time.Sleep(300 * time.Millisecond) // the gate has seen the step active and is in the settle wait
	start := time.Now()
	offboard(t, ns, `["leaver@example.com"]`)
	for !strings.Contains(offboardedExpr(ctx, ns), `"leaver@example.com"`) {
		if time.Since(start) > 8*time.Second {
			t.Fatal("offboarding never applied")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("offboarding applied %v after the write; want within 500ms (settle time 3s)", d)
	}
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	wait(t, done)
}

// A deletion never waits for the gate: an object no longer generated, created while a mode switch waits for
// agentgateway, is gone before the gate times out.
func TestWaitingChangeStillDeletes(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-deletes"
	gateFixture(t, ns)
	ctx := t.Context()
	// The timeout is longer than eventually waits (15 s): a deletion after the stall does not pass.
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 30 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	// While the access-log step waits: a budget policy shows up that no budget generates (budgets turned off).
	stale := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", BudgetPolicyName, ns, map[string]any{
		"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"}},
		"traffic":    map[string]any{"authorization": map[string]any{"action": "Require", "policy": map[string]any{"matchExpressions": []any{"true"}}}}})
	if err := envClient.Create(ctx, stale); err != nil {
		t.Fatal(err)
	}
	eventually(t, "budget policy deleted while the change waits", func() error {
		if _, err := genGet(ctx, ns, "AgentgatewayPolicy", BudgetPolicyName); !apierrors.IsNotFound(err) {
			return fmt.Errorf("still there: %v", err)
		}
		return nil
	})
	select {
	case err := <-done:
		t.Fatalf("the pass ended (%v) before the deletion was checked: the gate did not wait", err)
	default:
	}
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	wait(t, done)
}

// Audit order, the access-log step stalled: authorization does not move, but offboarding and the deletion of
// objects no longer generated still happen in the same pass.
func TestStalledAuditChangeStillOffboardsAndDeletes(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-stalled-audit"
	gateFixture(t, ns)
	ctx := t.Context()
	stale := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", BudgetPolicyName, ns, map[string]any{
		"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": "ambit-llm"}},
		"traffic":    map[string]any{"authorization": map[string]any{"action": "Require", "policy": map[string]any{"matchExpressions": []any{"true"}}}}})
	if err := envClient.Create(ctx, stale); err != nil {
		t.Fatal(err)
	}
	offboard(t, ns, `["leaver@example.com"]`)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Activation: &Activation{Timeout: 300 * time.Millisecond, Poll: 50 * time.Millisecond}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := ruleReady(t, ns, "eng"); c.Reason != "RulesNotActive" {
		t.Fatalf("rule condition %+v, want the change stalled", c)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); !apierrors.IsNotFound(err) {
		t.Fatalf("authorization written before the access log was active: %v", err)
	}
	if e := offboardedExpr(ctx, ns); !strings.Contains(e, `"leaver@example.com"`) {
		t.Errorf("offboarding policy %q", e)
	}
	if _, err := genGet(ctx, ns, "AgentgatewayPolicy", BudgetPolicyName); !apierrors.IsNotFound(err) {
		t.Errorf("the budget policy no longer generated is still there: %v", err)
	}
	// The next pass, still stalled, offboards a second leaver at once: the retry does not wait the timeout again.
	offboard(t, ns, `["leaver@example.com","second@example.com"]`)
	r.Activation.Timeout = time.Minute
	start := time.Now()
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("a retry of the stalled step waited %v", d)
	}
	if e := offboardedExpr(ctx, ns); !strings.Contains(e, `"second@example.com"`) {
		t.Errorf("offboarding policy %q", e)
	}
}

// Enforce order, the authorization step stalled: the access-log policy deleted meanwhile is written again with the
// published (in force) mode and rules version.
func TestStalledEnforceChangeWritesTheDeletedAccessLogAgain(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-stalled-enforce"
	gateFixture(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
	first, _ := accessMode(ctx, ns)

	r.Activation.Timeout = 300 * time.Millisecond
	var ar v1.AccessRule
	_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "eng"}, &ar)
	ar.Spec.Groups = []string{"eng", "ops"}
	if err := envClient.Update(ctx, &ar); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := ruleReady(t, ns, "eng"); c.Reason != "RulesNotActive" {
		t.Fatalf("rule condition %+v, want the change stalled", c)
	}
	p, _ := accessLogOf(ctx, ns)
	if err := envClient.Delete(ctx, p); err != nil {
		t.Fatal(err)
	}
	eventually(t, "access log deleted", func() error {
		if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
			return fmt.Errorf("still there: %v", err)
		}
		return nil
	})
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	p, err := accessLogOf(ctx, ns)
	if err != nil {
		t.Fatalf("the access log was not written again during the stall: %v", err)
	}
	if a := attributes(p); a["ambit.rulesVersion"] != `"`+first["rulesVersion"]+`"` || a["ambit.accessMode"] != `"enforce"` {
		t.Errorf("attributes %v, want the published version %s", a, first["rulesVersion"])
	}
}

// A rules change where one generated object is refused by the API server (e.g. a CEL above the CRD's limit) is not
// active: the change stops at that step, the old rules version stays published, and the access log keeps it.
func TestRulesChangeWithAFailedApplyIsNotPublished(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-applyfailed"
	gateFixture(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
	first, _ := accessMode(ctx, ns)

	r.Client = refusingModels{envClient}
	var ar v1.AccessRule
	_ = envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "eng"}, &ar)
	ar.Spec.Groups = []string{"eng", "ops"}
	if err := envClient.Update(ctx, &ar); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if d, _ := accessMode(ctx, ns); d["rulesVersion"] != first["rulesVersion"] {
		t.Errorf("published %v although the model was not applied; want the old %s", d, first["rulesVersion"])
	}
	if p := pendingOf(t, ns); p["step"] != "authorization" || !strings.Contains(p["error"], "Model/gemma was not applied: spec.policies.authorization: Too long") {
		t.Errorf("pending %v", p)
	}
	if c := ruleReady(t, ns, "eng"); c.Status != metav1.ConditionFalse || c.Reason != "RulesNotActive" {
		t.Errorf("rule condition %+v", c)
	}
	if p, _ := accessLogOf(ctx, ns); attributes(p)["ambit.rulesVersion"] != `"`+first["rulesVersion"]+`"` {
		t.Errorf("the access log has the new version: %v", attributes(p))
	}
}

// refusingModels is the API server refusing every AgentgatewayModel write.
type refusingModels struct{ client.Client }

func (c refusingModels) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if obj.GetObjectKind().GroupVersionKind().Kind == "AgentgatewayModel" {
		return fmt.Errorf("spec.policies.authorization: Too long: may not be more than 16384 bytes")
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}

// Audit mode end to end in the controller: the Model's and the MCP policy's authorization is `true`, every
// AccessRule says the rules are recorded, not enforced (reason still Compiled), and enforce mode has no suffix.
func TestAuditModeWritesTrueAndTheRuleSuffix(t *testing.T) {
	needEnv(t)
	ns := "ambit-audit-true"
	gateFixture(t, ns)
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := ruleReady(t, ns, "eng"); c.Reason != "Compiled" || c.Message != "applied to every listed model and server" {
		t.Fatalf("enforce mode rule condition %+v", c)
	}
	m, _ := genGet(ctx, ns, "AgentgatewayModel", "gemma")
	enforceExpr, _, _ := unstructured.NestedStringSlice(m.Object, "spec", "policies", "authorization", "policy", "matchExpressions")
	if len(enforceExpr) != 1 || enforceExpr[0] == "true" {
		t.Fatalf("enforce mode expression %q", enforceExpr)
	}
	if p, _ := accessLogOf(ctx, ns); attributes(p)["ambit.wouldRefuse"] != "" || attributes(p)["ambit.wouldRefuseTool"] != "" {
		t.Errorf("enforce mode access log has audit fields: %v", attributes(p))
	}
	r.AccessMode = "audit"
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	m, _ = genGet(ctx, ns, "AgentgatewayModel", "gemma")
	if e, _, _ := unstructured.NestedStringSlice(m.Object, "spec", "policies", "authorization", "policy", "matchExpressions"); len(e) != 1 || !strings.HasPrefix(e[0], "(true) && (") || !strings.Contains(e[0], `"model:gemma"`) {
		t.Errorf("audit mode expression %q, want true with only the test-key clause", e)
	}
	c := ruleReady(t, ns, "eng")
	if c.Status != metav1.ConditionTrue || c.Reason != "Compiled" || c.Message != "applied to every listed model and server; audit-only mode: recorded, not enforced" {
		t.Errorf("audit mode rule condition %+v", c)
	}
	a := attributes(func() *unstructured.Unstructured { p, _ := accessLogOf(ctx, ns); return p }())
	// The would-refuse text holds the rule only; the enforce expression also ends with the test-key clause (added last).
	rule := enforceExpr[0]
	if i := strings.LastIndex(rule, " && (!has(apiKey.consoleTest)"); i >= 0 {
		rule = rule[:i]
	}
	if a["ambit.accessMode"] != `"audit"` || !strings.Contains(a["ambit.wouldRefuse"], "("+rule+")") || !strings.HasPrefix(a["ambit.wouldRefuseTool"], "has(mcp.tool)") {
		t.Errorf("audit mode access log %v", a)
	}
}

// The audit fields do not fit the access-log policy: the AccessRules say so (AuditTooLarge) and the rules stay
// enforced, with no audit fields.
func TestAuditTooLargeKeepsEnforcing(t *testing.T) {
	needEnv(t)
	ns := "ambit-audit-too-large"
	namespace(t, ns)
	ctx := t.Context()
	var attrs strings.Builder
	for i := range maxLogFields - fixedLogFields { // no room left for ambit.wouldRefuse
		fmt.Fprintf(&attrs, "        - { name: a%d, expression: \"jwt.email\" }\n", i)
	}
	base := baseConfigMap(strings.Replace(testBase, "      add:\n", "      add:\n"+attrs.String(), 1))
	base.Namespace, base.UID = ns, ""
	if err := envClient.Create(ctx, base); err != nil {
		t.Fatal(err)
	}
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit"}
	if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
		t.Fatal(err)
	}
	if c := ruleReady(t, ns, "eng"); c.Status != metav1.ConditionFalse || c.Reason != "AuditTooLarge" || !strings.Contains(c.Message, "the rules stay enforced") {
		t.Errorf("rule condition %+v", c)
	}
	m, _ := genGet(ctx, ns, "AgentgatewayModel", "gemma")
	if e, _, _ := unstructured.NestedStringSlice(m.Object, "spec", "policies", "authorization", "policy", "matchExpressions"); len(e) != 1 || e[0] == "true" {
		t.Errorf("expression %q, want the enforcing one", e)
	}
	if p, _ := accessLogOf(ctx, ns); attributes(p)["ambit.accessMode"] != `"enforce"` {
		t.Errorf("access log %v", attributes(p))
	}
}

// agentgateway rejects an object of the change (a NACK Event on the Gateway): the stop names the object, the
// gateway's reason and the next step, in the AccessRule condition and in the pending entry of ambit-access-mode.
func TestRejectedModelsAreNamedInTheStalledChange(t *testing.T) {
	needEnv(t)
	for _, c := range []struct {
		name    string
		models  []string // Models the NACK is about
		objects []string
		message string
	}{
		{"one", []string{"mistral-x"}, []string{"Model/mistral-x"},
			"agentgateway rejected Model/mistral-x: backend/ambit-gate-nack-one/mistral-x: GCP credential JSON missing `type` field. Check the provider secret of Model/mistral-x, or remove the Model."},
		{"two", []string{"mistral-x", "gemma"}, []string{"Model/gemma", "Model/mistral-x"},
			"agentgateway rejected Model/gemma and Model/mistral-x: backend/ambit-gate-nack-two/mistral-x: GCP credential JSON missing `type` field; backend/ambit-gate-nack-two/gemma: GCP credential JSON missing `type` field. Check the provider secret of each rejected Model, or remove the Model."},
	} {
		t.Run(c.name, func(t *testing.T) {
			ns := "ambit-gate-nack-" + c.name
			gateFixture(t, ns)
			ctx := t.Context()
			second := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "mistral-x", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "mistral/x", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}}
			if err := envClient.Create(ctx, second); err != nil {
				t.Fatal(err)
			}
			r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
				Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond}}
			done := reconcileAsync(r)
			eventually(t, "authorization written", func() error {
				for _, m := range []string{"gemma", "mistral-x"} {
					if _, err := genGet(ctx, ns, "AgentgatewayModel", m); err != nil {
						return err
					}
				}
				return nil
			})
			var entries []map[string]string
			for _, m := range c.models {
				entries = append(entries, map[string]string{"key": "backend/" + ns + "/" + m, "error": "GCP credential JSON missing `type` field"})
			}
			nackJSON, _ := json.Marshal(entries)
			nackText := string(nackJSON)
			nack := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "nack-1", Namespace: ns},
				InvolvedObject: corev1.ObjectReference{Kind: "Gateway", Name: "ambit", Namespace: ns},
				Type:           corev1.EventTypeWarning, Reason: nackReason,
				Message: nackText}
			if err := envClient.Create(ctx, nack); err != nil {
				t.Fatal(err)
			}
			wait(t, done)
			rc := ruleReady(t, ns, "eng")
			if rc.Status != metav1.ConditionFalse || rc.Reason != "RulesNotActive" || rc.Message != c.message {
				t.Errorf("rule condition %+v\nwant message %q", rc, c.message)
			}
			var p struct {
				Error   string   `json:"error"`
				Objects []string `json:"objects"`
			}
			d, _ := accessMode(ctx, ns)
			if err := json.Unmarshal([]byte(d["pending"]), &p); err != nil {
				t.Fatalf("pending %q: %v", d["pending"], err)
			}
			if p.Error != c.message || strings.Join(p.Objects, ",") != strings.Join(c.objects, ",") {
				t.Errorf("pending %+v, want error %q objects %v", p, c.message, c.objects)
			}
		})
	}
}

// #431: the first image server of a cluster is not in the shared MCP backend until it answers, which the reconciler
// finds out after the step; its policy cannot attach before that. The step must not wait for the attachment (it ran
// into activationTimeout), but still waits for agentgateway to accept the policy.
func TestFirstImageServerDoesNotStallTheAuthorizationStep(t *testing.T) {
	needEnv(t)
	ns := "ambit-gate-mcp-first"
	namespace(t, ns)
	createBase(t, ns)
	ctx := t.Context()
	if err := envClient.Create(ctx, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns},
		Spec: v1.ServerSpec{Image: timeImage, Transport: "stdio"}}); err != nil {
		t.Fatal(err)
	}
	answers, skew := false, time.Duration(0)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Now:        func() time.Time { return time.Now().Add(skew) },
		Activation: &Activation{Timeout: 10 * time.Second, Poll: 50 * time.Millisecond},
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			if !answers {
				return nil, errors.New("connection refused")
			}
			return []v1.Tool{{Name: "get_current_time"}}, nil
		}}
	done := reconcileAsync(r)
	eventually(t, "the access and refuse policies are written", func() error {
		for _, name := range []string{MCPBackendName + "-access", refusePolicyName(MCPBackendName)} {
			if _, err := genGet(ctx, ns, "AgentgatewayPolicy", name); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := genGet(ctx, ns, "AgentgatewayBackend", MCPBackendName); !apierrors.IsNotFound(err) {
		t.Fatalf("the backend exists before a server answers: %v", err)
	}
	// agentgateway accepts both policies; it cannot attach them, because the backend is not there.
	for _, name := range []string{MCPBackendName + "-access", refusePolicyName(MCPBackendName)} {
		o, err := genGet(ctx, ns, "AgentgatewayPolicy", name)
		if err != nil {
			t.Fatal(err)
		}
		cond := func(typ, status, reason string) any {
			return map[string]any{"type": typ, "status": status, "reason": reason, "message": "m", "observedGeneration": o.GetGeneration(),
				"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}
		}
		_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"controllerName": agentgatewayController,
			"ancestorRef": map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "ambit"},
			"conditions":  []any{cond("Accepted", "True", "Valid"), cond("Attached", "False", "Pending")}}}, "status", "ancestors")
		if name == MCPBackendName+"-access" {
			// Accepted is still waited for: the access log step does not start before the verdict.
			stays(t, "the access log step waits for the verdict on the policy", func() error {
				if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
					return fmt.Errorf("access log written before the verdict: %v", err)
				}
				return nil
			})
		}
		if err := envClient.Status().Update(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	// Waiting for the attachment would hold the access log step for the 10 s timeout and stop the change.
	eventually(t, "the access log step starts (the authorization step did not wait for the attachment)", func() error {
		_, err := accessLogOf(ctx, ns)
		return err
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
	if d, _ := accessMode(ctx, ns); d["mode"] != "enforce" || d["pending"] != "" {
		t.Errorf("not published: %v", d)
	}

	// The server answers: its backend appears. The rules version does not change, but the first attachment of the
	// policy is waited for (a NACK or an unattached policy must not stay unnoticed).
	setMCPServerReady(t, ns, "time", true)
	answers = true
	skew = admissionRetry + time.Second
	second := reconcileAsync(r)
	eventually(t, "the backend is written", func() error { _, err := genGet(ctx, ns, "AgentgatewayBackend", MCPBackendName); return err })
	eventually(t, "the change is pending at the authorization step", func() error {
		if p := pendingOf(t, ns); p["step"] != "authorization" {
			return fmt.Errorf("pending %v", p)
		}
		return nil
	})
	stays(t, "the change waits for the attachment of the policy", func() error {
		select {
		case err := <-second:
			return fmt.Errorf("the pass ended without the attachment: %v", err)
		default:
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", MCPBackendName+"-access")         // Accepted and Attached
	playAgentgateway(t, ns, "AgentgatewayPolicy", refusePolicyName(MCPBackendName)) // Accepted and Attached
	wait(t, second)
	if d, _ := accessMode(ctx, ns); d["pending"] != "" {
		t.Errorf("not published: %v", d)
	}
}
