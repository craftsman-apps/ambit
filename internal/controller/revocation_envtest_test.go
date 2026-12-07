package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func modelExpr(ctx context.Context, ns, name string) (string, error) {
	o, err := genGet(ctx, ns, "AgentgatewayModel", name)
	if err != nil {
		return "", err
	}
	s, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "policies", "authorization", "policy", "matchExpressions")
	if len(s) == 0 {
		return "", fmt.Errorf("no expression")
	}
	return s[0], nil
}

func revokeFixture(t *testing.T, ns, mode string) (*Reconciler, chan error) {
	t.Helper()
	gateFixture(t, ns)
	ctx := t.Context()
	ops := &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "ops", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"ops"}, Models: []string{"gemma"}}}
	if err := envClient.Create(ctx, ops); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: mode,
		Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	return r, reconcileAsync(r)
}

// #430: a rule that is deleted while a change waits for agentgateway is removed from the authorization at once: the
// waiting pass ends, and the next one writes the new expression first, without any verdict on the old one.
func TestRemovedRuleIsWrittenWithoutWaitingForTheChangeInProgress(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-enforce"
	r, done := revokeFixture(t, ns, "enforce")
	ctx := t.Context()
	eventually(t, "authorization written", func() error {
		e, err := modelExpr(ctx, ns, "gemma")
		if err == nil && !(strings.Contains(e, `"eng"`) && strings.Contains(e, `"ops"`)) {
			return fmt.Errorf("expression %s", e)
		}
		return err
	})
	// The change waits for the verdict on the authorization (never played here). Remove the eng rule.
	start := time.Now()
	if err := envClient.Delete(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	wait(t, done) // the waiting pass ended with a restart, not with the timeout of 20 s
	r2 := reconcileAsync(r)
	eventually(t, "the removal is written", func() error {
		e, err := modelExpr(ctx, ns, "gemma")
		if err == nil && strings.Contains(e, `"eng"`) {
			return fmt.Errorf("expression still has eng: %s", e)
		}
		return err
	})
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the removal was written after %v, want well under the settle times of the change in progress", took)
	}
	if d, _ := accessMode(ctx, ns); d["rulesVersion"] != "" {
		t.Errorf("published without a verdict: %v", d)
	}
	// It is a normal change from here: the access log waits for the verdict on the authorization.
	stays(t, "the access log still waits for the authorization verdict", func() error {
		if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
			return fmt.Errorf("access log written: %v", err)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, r2)
	if d, _ := accessMode(ctx, ns); len(d["rulesVersion"]) != 12 || d["pending"] != "" {
		t.Errorf("published %v", d)
	}
}

// A restart keeps what the ended wait still waited for: a Model that the first pass wrote and that agentgateway has not
// reported on yet is waited for in the next pass too (its spec is unchanged there), so the rules version is not
// published without a verdict on it.
func TestRestartedChangeStillWaitsForWhatTheEndedWaitWaitedFor(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-carried"
	gateFixture(t, ns) // model gemma, rule eng
	ctx := t.Context()
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/other", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "ops-a", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"ops"}, Models: []string{"other"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "ops-b", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"ops"}, Models: []string{"other"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"},
		Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "both models written", func() error {
		for _, m := range []string{"gemma", "other"} {
			if _, err := genGet(ctx, ns, "AgentgatewayModel", m); err != nil {
				return err
			}
		}
		return nil
	})
	// ops-b is removed: ops-a still grants the same people, so no expression changes in the next pass.
	if err := envClient.Delete(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "ops-b", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	wait(t, done)
	next := reconcileAsync(r)
	stays(t, "the access log still waits for the verdicts on both models", func() error {
		if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
			return fmt.Errorf("access log written before the verdicts: %v", err)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	playAgentgateway(t, ns, "AgentgatewayModel", "other")
	eventually(t, "access log written after the verdicts", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, next)
}

// A grant (a new rule) does not restart the change in progress: the order and the waits stay.
func TestAddedRuleDoesNotRestartTheChangeInProgress(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-grant"
	_, done := revokeFixture(t, ns, "enforce")
	ctx := t.Context()
	eventually(t, "authorization written", func() error { _, err := modelExpr(ctx, ns, "gemma"); return err })
	if err := envClient.Create(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "ml", Namespace: ns},
		Spec: v1.AccessRuleSpec{Groups: []string{"ml"}, Models: []string{"gemma"}}}); err != nil {
		t.Fatal(err)
	}
	stays(t, "the change keeps waiting at authorization, and nothing after it moves", func() error {
		select {
		case err := <-done:
			return fmt.Errorf("the pass ended: %v", err)
		default:
		}
		if _, err := accessLogOf(ctx, ns); !apierrors.IsNotFound(err) {
			return fmt.Errorf("access log written before the verdict: %v", err)
		}
		if e, _ := modelExpr(ctx, ns, "gemma"); strings.Contains(e, `"ml"`) {
			return fmt.Errorf("the grant was written by the pass in progress: %s", e)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written after the verdict", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
}

// Audit mode: the public MCP policy is not relaxed there, so a removal ends the wait here too. The restarted pass keeps the
// order of audit mode: authorization is not written before the access log (carried from the ended wait) is active.
func TestRemovedRuleInAuditModeRestartsButKeepsTheOrder(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit"
	r, done := revokeFixture(t, ns, "audit")
	ctx := t.Context()
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	if err := envClient.Delete(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	wait(t, done) // restarted, not timed out
	next := reconcileAsync(r)
	stays(t, "authorization is not written before the access log is active", func() error {
		select {
		case err := <-next:
			return fmt.Errorf("the pass ended without the verdict on the access log: %v", err)
		default:
		}
		if _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); !apierrors.IsNotFound(err) {
			return fmt.Errorf("authorization written before the access log was active: %v", err)
		}
		return nil
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	eventually(t, "authorization written", func() error { _, err := genGet(ctx, ns, "AgentgatewayModel", "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	wait(t, next)
	if d, _ := accessMode(ctx, ns); d["mode"] != "audit" || d["pending"] != "" {
		t.Errorf("published %v", d)
	}
}

// longGroups are enough groups for one model's branch of ambit.wouldRefuse to take about 11000 characters: with two
// models it needs two attributes.
func longGroups() []string {
	var gs []string
	for i := range 300 {
		gs = append(gs, fmt.Sprintf("team-with-a-long-group-name-%04d", i))
	}
	return gs
}

// auditTooLargeDuringSwitch: enforce is active; the switch to audit waits for the access log; change makes the audit
// fields too large (the access log has room for one attribute of ambit.wouldRefuse). With verdict, agentgateway then
// accepts the access log, so only the look before the authorization step can stop the relaxing. The relaxed
// authorization (every signed-in request allowed) must never be written: the waiting pass ends, and the next one
// decides AuditTooLarge and keeps enforcing (its expressions contain marker). Rule eng grants the models gemma and other
// with groups; start: the Models that exist at the start.
func auditTooLargeDuringSwitch(t *testing.T, ns string, groups, start []string, verdict bool, marker string, change func(ctx context.Context) error) {
	t.Helper()
	namespace(t, ns)
	ctx := t.Context()
	var attrs strings.Builder
	for i := range maxLogFields - fixedLogFields - 3 { // testBase adds two of its own: room for one attribute of ambit.wouldRefuse
		fmt.Fprintf(&attrs, "        - { name: a%d, expression: \"jwt.email\" }\n", i)
	}
	base := baseConfigMap(strings.Replace(testBase, "      add:\n", "      add:\n"+attrs.String(), 1))
	base.Namespace, base.UID = ns, ""
	if err := envClient.Create(ctx, base); err != nil {
		t.Fatal(err)
	}
	for _, m := range start {
		if err := envClient.Create(ctx, gemmaLike(ns, m)); err != nil {
			t.Fatal(err)
		}
	}
	if err := envClient.Create(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns},
		Spec: v1.AccessRuleSpec{Groups: groups, Models: []string{"gemma", "other"}}}); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "enforce",
		Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	if room, _, err := r.auditRoom(ctx); room != 1 {
		t.Fatalf("room %d, want 1: %v", room, err)
	}
	done := reconcileAsync(r)
	for _, m := range start {
		eventually(t, "authorization written", func() error { _, err := modelExpr(ctx, ns, m); return err })
		playAgentgateway(t, ns, "AgentgatewayModel", m)
	}
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)
	if d, _ := accessMode(ctx, ns); d["mode"] != "enforce" {
		t.Fatalf("published %v", d)
	}

	r.AccessMode = "audit"
	done = reconcileAsync(r)
	eventually(t, "the access log of audit mode is written", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && attributes(p)["ambit.accessMode"] != `"audit"` {
			return fmt.Errorf("access log %v", attributes(p))
		}
		return err
	})
	if err := change(ctx); err != nil {
		t.Fatal(err)
	}
	if verdict {
		playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	}
	relaxed := func() error {
		for _, m := range start {
			e, err := modelExpr(ctx, ns, m)
			if err != nil {
				return err
			}
			if !strings.Contains(e, "team-with-a-long-group-name-") && !strings.Contains(e, `"eng"`) {
				return fmt.Errorf("authorization of %s relaxed while audit mode is too large: %s", m, e)
			}
		}
		return nil
	}
	stays(t, "the authorization stays enforcing", relaxed)
	wait(t, done) // ended by the change, not by the timeout of 20 s
	next := reconcileAsync(r)
	for _, m := range []string{"gemma", "other"} {
		eventually(t, "the current rules are enforced", func() error {
			if e, err := modelExpr(ctx, ns, m); err != nil || !strings.Contains(e, marker) {
				return fmt.Errorf("expression of %s %.200s: %v", m, e, err)
			}
			return nil
		})
	}
	if err := relaxed(); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"gemma", "other"} {
		playAgentgateway(t, ns, "AgentgatewayModel", m)
	}
	eventually(t, "the access log of enforce mode is written", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && attributes(p)["ambit.accessMode"] != `"enforce"` {
			return fmt.Errorf("access log %v", attributes(p))
		}
		return err
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, next)
	if c := ruleReady(t, ns, "eng"); c.Reason != "AuditTooLarge" {
		t.Errorf("rule condition %+v", c)
	}
	if d, _ := accessMode(ctx, ns); d["mode"] != "enforce" || d["pending"] != "" {
		t.Errorf("published %v", d)
	}
}

func gemmaLike(ns, name string) *v1.Model {
	return &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/" + name, CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}}
}

// #446: a rule edit (a grant: many more groups) during the wait ends it (no verdict is given).
func TestRuleEditThatMakesAuditTooLargeEndsTheSwitchToAudit(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-too-large"
	auditTooLargeDuringSwitch(t, ns, []string{"eng"}, []string{"gemma", "other"}, false, "team-with-a-long-group-name-0299", func(ctx context.Context) error {
		var eng v1.AccessRule
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "eng"}, &eng); err != nil {
			return err
		}
		eng.Spec.Groups = append(eng.Spec.Groups, longGroups()...)
		return envClient.Update(ctx, &eng)
	})
}

// A new rule is a grant too: in audit mode it ends the wait as well (no verdict is given).
func TestNewRuleThatMakesAuditTooLargeEndsTheSwitchToAudit(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-new-rule"
	auditTooLargeDuringSwitch(t, ns, []string{"eng"}, []string{"gemma", "other"}, false, "team-with-a-long-group-name-0299", func(ctx context.Context) error {
		return envClient.Create(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "big", Namespace: ns},
			Spec: v1.AccessRuleSpec{Groups: longGroups(), Models: []string{"gemma", "other"}}})
	})
}

// A new Model adds a branch to the audit fields: agentgateway accepts the access log right after it, and the look
// before the authorization step ends the pass.
func TestNewModelThatMakesAuditTooLargeStopsTheRelaxing(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-new-model"
	auditTooLargeDuringSwitch(t, ns, append([]string{"eng"}, longGroups()...), []string{"gemma"}, true, "team-with-a-long-group-name-0299", func(ctx context.Context) error {
		return envClient.Create(ctx, gemmaLike(ns, "other"))
	})
}

// An edit of the access-log base adds an attribute: no room is left for ambit.wouldRefuse. agentgateway accepts the
// access log right after it (envtest has no garbage collector: the policy stays), and the look before the
// authorization step ends the pass.
func TestAccessLogBaseEditThatMakesAuditTooLargeStopsTheRelaxing(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-base"
	auditTooLargeDuringSwitch(t, ns, []string{"eng"}, []string{"gemma", "other"}, true, `"eng"`, func(ctx context.Context) error {
		var base corev1.ConfigMap
		if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: AccessLogBase}, &base); err != nil {
			return err
		}
		for k, v := range base.Data {
			base.Data[k] = strings.Replace(v, "      add:\n", "      add:\n        - { name: one-more, expression: \"jwt.email\" }\n", 1)
		}
		return envClient.Update(ctx, &base)
	})
}

// The key of a type-LLM router's classifier appears during the wait: the router is compiled from now on, and adds a
// branch to the audit fields. agentgateway accepts the access log right after it, and the look before the
// authorization step ends the pass before anything is relaxed.
func TestClassifierKeyDuringTheAuditWaitStopsTheRelaxing(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-classifier"
	namespace(t, ns)
	createBase(t, ns)
	ctx := t.Context()
	for _, o := range []client.Object{routerDeployment(ns), gemmaLike(ns, "gemma"),
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "local", Namespace: ns}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "qwen", BaseURL: "http://vllm:8000/v1", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-local"}}},
		&v1.ModelRouter{ObjectMeta: metav1.ObjectMeta{Name: "auto", Namespace: ns}, Spec: llmSpec("gemma", "local", "coding")},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma", "auto"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "audit",
		Classifier: Classifier{Deployment: "ambit-router", Replicas: 2}, Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "the access log of audit mode is written", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && attributes(p)["ambit.accessMode"] != `"audit"` {
			return fmt.Errorf("access log %v", attributes(p))
		}
		return err
	})
	if err := envClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-local", Namespace: ns},
		Data: map[string][]byte{"Authorization": []byte("sk-local")}}); err != nil {
		t.Fatal(err)
	}
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	stays(t, "nothing is relaxed", func() error {
		if e, err := modelExpr(ctx, ns, "gemma"); !apierrors.IsNotFound(err) {
			return fmt.Errorf("authorization written (%s): %v", e, err)
		}
		return nil
	})
	wait(t, done) // ended to start again, not by the timeout of 20 s
}

// rulesUnreadable is the API server failing every read of the AccessRules after the first one (the read at the start of
// the pass).
type rulesUnreadable struct {
	client.Reader
	reads atomic.Int32
}

func (f *rulesUnreadable) List(ctx context.Context, l client.ObjectList, opts ...client.ListOption) error {
	if _, ok := l.(*v1.AccessRuleList); ok && f.reads.Add(1) > 1 {
		return errors.New("the API server did not answer")
	}
	return f.Reader.List(ctx, l, opts...)
}

// #446: the authorization of audit mode is written only after a last read of the AccessRules (an edit can come after
// the last look of the access-log wait). When that read fails, nothing is relaxed: the pass ends with the error.
func TestAuditAuthorizationWaitsForALastReadOfTheRules(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-unread"
	gateFixture(t, ns) // model gemma, rule eng
	ctx := t.Context()
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "enforce",
		Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	done := reconcileAsync(r)
	eventually(t, "authorization written", func() error { _, err := modelExpr(ctx, ns, "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)

	r.AccessMode, r.Live = "audit", &rulesUnreadable{Reader: envClient}
	done = reconcileAsync(r)
	eventually(t, "the access log of audit mode is written", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && attributes(p)["ambit.accessMode"] != `"audit"` {
			return fmt.Errorf("access log %v", attributes(p))
		}
		return err
	})
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy) // the wait ends; its failed reads are only retried
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "did not answer") {
			t.Fatalf("pass ended with %v, want the failed read", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("reconcile did not finish")
	}
	if e, err := modelExpr(ctx, ns, "gemma"); err != nil || !strings.Contains(e, `"eng"`) {
		t.Errorf("authorization %s (%v), want the enforcing one", e, err)
	}
}

// rejectAccessLog is agentgateway rejecting the access-log policy at its current generation.
func rejectAccessLog(t *testing.T, ns string) {
	t.Helper()
	o, err := accessLogOf(t.Context(), ns)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	c := func(typ, status, reason string) any {
		return map[string]any{"type": typ, "status": status, "reason": reason, "message": "rejected", "observedGeneration": o.GetGeneration(), "lastTransitionTime": now}
	}
	_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"controllerName": agentgatewayController,
		"ancestorRef": map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "ambit"},
		"conditions":  []any{c("Accepted", "False", "Invalid"), c("Attached", "False", "Pending")}}}, "status", "ancestors")
	if err := envClient.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// #723: agentgateway rejects the access log of a switch to audit, and the controller restarts. The new process has
// nothing to wait for (the policy it writes is unchanged), so only the look before the authorization step sees that
// the access log is not active: the authorization is not relaxed, and the change stays stopped with the reason.
func TestRestartAfterARejectedAccessLogDoesNotRelax(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-rejected"
	gateFixture(t, ns) // model gemma, rule eng
	ctx := t.Context()
	newReconciler := func(mode string) *Reconciler {
		return &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: mode,
			Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	}
	done := reconcileAsync(newReconciler("enforce"))
	eventually(t, "authorization written", func() error { _, err := modelExpr(ctx, ns, "gemma"); return err })
	playAgentgateway(t, ns, "AgentgatewayModel", "gemma")
	eventually(t, "access log written", func() error { _, err := accessLogOf(ctx, ns); return err })
	playAgentgateway(t, ns, "AgentgatewayPolicy", AccessLogPolicy)
	wait(t, done)

	done = reconcileAsync(newReconciler("audit"))
	eventually(t, "the access log of audit mode is written", func() error {
		p, err := accessLogOf(ctx, ns)
		if err == nil && attributes(p)["ambit.accessMode"] != `"audit"` {
			return fmt.Errorf("access log %v", attributes(p))
		}
		return err
	})
	rejectAccessLog(t, ns)
	wait(t, done) // stopped at the access log
	enforcing := func() error {
		if e, err := modelExpr(ctx, ns, "gemma"); err != nil || !strings.Contains(e, `"eng"`) {
			return fmt.Errorf("authorization %s (%v), want the enforcing one", e, err)
		}
		return nil
	}
	if err := enforcing(); err != nil {
		t.Fatal(err)
	}

	next := reconcileAsync(newReconciler("audit")) // a new process
	stays(t, "the authorization is not relaxed", enforcing)
	wait(t, next)
	if p := pendingOf(t, ns); p["mode"] != "audit" || !strings.Contains(p["error"], "Invalid") {
		t.Errorf("pending %v, want the stop with agentgateway's reason", p)
	}
	if c := ruleReady(t, ns, "eng"); c.Reason != "ModeSwitchStalled" || !strings.Contains(c.Message, "Invalid") {
		t.Errorf("rule condition %+v", c)
	}
}
