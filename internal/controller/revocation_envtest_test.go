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

// #446: a switch from enforce to audit waits for the access log; meanwhile a rule edit (here a grant: many more groups)
// makes the audit fields too large. The authorization of audit mode (every signed-in request allowed) must not be
// written: the waiting pass ends, and the next one decides AuditTooLarge and keeps enforcing.
func TestRuleEditThatMakesAuditTooLargeEndsTheSwitchToAudit(t *testing.T) {
	needEnv(t)
	ns := "ambit-revoke-audit-too-large"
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
	for _, o := range []client.Object{
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gemma", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/gemma", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: ns}, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "google/other", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}},
		&v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns}, Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma", "other"}}},
	} {
		if err := envClient.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	models := []string{"gemma", "other"}
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, AccessMode: "enforce",
		Activation: &Activation{Timeout: 20 * time.Second, Poll: 50 * time.Millisecond}}
	if room, err := r.auditRoom(ctx); room != 1 {
		t.Fatalf("room %d, want 1: %v", room, err)
	}
	done := reconcileAsync(r)
	for _, m := range models {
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
	var eng v1.AccessRule
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "eng"}, &eng); err != nil {
		t.Fatal(err)
	}
	for i := range 300 { // each model's branch about 11000 characters: ambit.wouldRefuse needs two attributes
		eng.Spec.Groups = append(eng.Spec.Groups, fmt.Sprintf("team-with-a-long-group-name-%04d", i))
	}
	if err := envClient.Update(ctx, &eng); err != nil {
		t.Fatal(err)
	}
	relaxed := func() error {
		for _, m := range models {
			e, err := modelExpr(ctx, ns, m)
			if err != nil {
				return err
			}
			if !strings.Contains(e, `"eng"`) {
				return fmt.Errorf("authorization of %s relaxed while audit mode is too large: %s", m, e)
			}
		}
		return nil
	}
	stays(t, "the authorization stays enforcing", relaxed)
	wait(t, done) // ended by the edit while it waited for the access log (no verdict is given), not by the timeout of 20 s
	next := reconcileAsync(r)
	for _, m := range models {
		eventually(t, "the edited rule is enforced", func() error {
			if e, err := modelExpr(ctx, ns, m); err != nil || !strings.Contains(e, "team-with-a-long-group-name-0299") {
				return fmt.Errorf("expression of %s %.200s: %v", m, e, err)
			}
			return nil
		})
	}
	if err := relaxed(); err != nil {
		t.Fatal(err)
	}
	for _, m := range models {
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
