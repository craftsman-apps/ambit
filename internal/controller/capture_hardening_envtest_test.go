package controller

// Hardening of the capture attach check (0.8.2, package 1: #786, #857, #858, #859, #861, #869). The cases are against a real API server
// (envtest); plain `go test` skips them.

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// tlsAncestor is one entry of status.ancestors of ambit-capture-tls as agentgateway writes it. attached is "True", "False", or "" (the
// condition is missing); notAccepted makes Accepted False.
type tlsAncestor struct {
	gateway       string // "StatusSummary": the entry for a target that is not attached (no kind, group agentgateway.dev)
	namespace     string // "": the namespace of the policy
	attached      string
	notAccepted   bool
	staleAttached bool // the Attached condition is for an older generation
}

// setAncestors writes the entries of agentgateway for the policy's current generation.
func setAncestors(t *testing.T, ns string, ancs ...tlsAncestor) {
	t.Helper()
	o, err := genGet(t.Context(), ns, "AgentgatewayPolicy", capture.TLSPolicy)
	if err != nil {
		t.Fatal(err)
	}
	cond := func(typ, status, reason string) any {
		return map[string]any{"type": typ, "status": status, "reason": reason, "message": "m", "observedGeneration": o.GetGeneration(),
			"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}
	}
	var entries []any
	for _, a := range ancs {
		conds := []any{cond("Accepted", map[bool]string{true: "False", false: "True"}[a.notAccepted], map[bool]string{true: "Invalid", false: "Valid"}[a.notAccepted])}
		if a.attached != "" {
			att := cond("Attached", a.attached, map[string]string{"True": "Attached", "False": "Pending"}[a.attached]).(map[string]any)
			if a.staleAttached {
				att["observedGeneration"] = o.GetGeneration() - 1
			}
			conds = append(conds, att)
		}
		ref := map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": a.gateway, "namespace": ns}
		if a.namespace != "" {
			ref["namespace"] = a.namespace
		}
		if a.gateway == "StatusSummary" {
			ref = map[string]any{"group": "agentgateway.dev", "name": a.gateway}
		}
		entries = append(entries, map[string]any{"controllerName": agentgatewayController, "ancestorRef": ref, "conditions": conds})
	}
	_ = unstructured.SetNestedSlice(o.Object, entries, "status", "ancestors")
	if err := envClient.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// restart is what a restart of the controller leaves: a new Reconciler with the same settings and no memory.
func (g *attachRig) restart() {
	g.t.Helper()
	g.r = &Reconciler{Client: envClient, Live: envClient, Namespace: g.ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return g.clock },
		PublicGateway: "ambit-public", Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
}

// #858: the real block needs Accepted=Valid and Attached=True at the current generation from every ancestor of the policy; a missing
// Attached condition is not attached.
func TestCaptureRealBlockNeedsEveryAncestorAttached(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ancs  []tlsAncestor
		block string
		ready float64
	}{
		{"both attached", []tlsAncestor{{gateway: "ambit", attached: "True"}, {gateway: "ambit-public", attached: "True"}}, "real", 1},
		{"one of two attached", []tlsAncestor{{gateway: "ambit", attached: "True"}, {gateway: "ambit-public", attached: "False"}}, "probe", 0},
		{"one of two attached, the other way", []tlsAncestor{{gateway: "ambit", attached: "False"}, {gateway: "ambit-public", attached: "True"}}, "probe", 0},
		{"the public Gateway is not listed", []tlsAncestor{{gateway: "ambit", attached: "True"}}, "probe", 0},
		{"the private Gateway is not listed", []tlsAncestor{{gateway: "ambit-public", attached: "True"}}, "probe", 0},
		{"a Gateway of another namespace", []tlsAncestor{{gateway: "ambit", attached: "True"}, {gateway: "ambit-public", attached: "True", namespace: "other"}}, "probe", 0},
		{"both attached, a target is not", []tlsAncestor{{gateway: "ambit", attached: "True"}, {gateway: "ambit-public", attached: "True"}, {gateway: "StatusSummary", attached: "False"}}, "probe", 0},
		{"only the summary, not attached", []tlsAncestor{{gateway: "StatusSummary", attached: "False"}}, "probe", 0},
		{"no Attached condition", []tlsAncestor{{gateway: "ambit"}}, "probe", 0},
		{"no Attached condition on one of two", []tlsAncestor{{gateway: "ambit", attached: "True"}, {gateway: "ambit-public"}}, "probe", 0},
		{"one of two not accepted", []tlsAncestor{{gateway: "ambit", attached: "True"}, {gateway: "ambit-public", attached: "True", notAccepted: true}}, "", 0},
		{"Attached is for an older generation", []tlsAncestor{{gateway: "ambit", attached: "True", staleAttached: true}, {gateway: "ambit-public", attached: "True"}}, "probe", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newAttachRig(t, "ambit-capture-anc-"+strings.NewReplacer(" ", "-", ",", "").Replace(strings.ToLower(tc.name)))
			setAncestors(t, g.ns, tc.ancs...)
			block, _ := g.pass(0)
			if block != tc.block {
				t.Fatalf("block %q, want %q", block, tc.block)
			}
			if got := testutil.ToFloat64(captureTLSReady); got != tc.ready {
				t.Errorf("gauge %v, want %v", got, tc.ready)
			}
			if st := publishedState(t, g.ns); (len(st.Capturing) == 1) != (tc.block == "real") {
				t.Errorf("published state %+v with block %q", st, tc.block)
			}
			if tc.block == "probe" { // not attached by every ancestor: the wait ends in 30 s, the block is gone
				if block, _ := g.pass(captureAttachWait + time.Second); block != "" {
					t.Errorf("block %q 31 s after the probe: the deadline did not end the wait", block)
				}
			}
		})
	}
}

// failModels makes a list of Models fail: the pass stops at its first step, before the capture step.
type failModels struct {
	client.Reader
	fail *bool
}

func (f failModels) List(ctx context.Context, l client.ObjectList, o ...client.ListOption) error {
	if _, ok := l.(*v1.ModelList); ok && *f.fail {
		return errors.New("list failed")
	}
	return f.Reader.List(ctx, l, o...)
}

// #857: the 30 s end at the start of the pass. A pass that stops before the capture step does not leave the probe in the gateway, and the
// wait that follows is the one the failed check earned (30 s), not a new check.
func TestCaptureAttachDeadlineIsCheckedWhenAPassStopsEarly(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-deadline-early")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, _ := g.pass(0); block != "probe" {
		t.Fatalf("block %q, want the probe", block)
	}
	fail := true
	g.r.Live = failModels{Reader: envClient, fail: &fail}
	g.clock = g.clock.Add(captureAttachWait + time.Second)
	if _, err := g.r.Reconcile(t.Context(), reconcile.Request{}); err == nil {
		t.Fatal("the pass did not stop before the capture step")
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a != "" || b != "" {
		t.Fatalf("the probe %q %q stayed 31 s after it was written, because the pass failed before the capture step", a, b)
	}
	fail = false
	if block, _ := g.pass(10 * time.Second); block != "" {
		t.Fatalf("block %q 10 s after the deadline: the wait started again", block)
	}
	if block, _ := g.pass(21 * time.Second); block != "probe" {
		t.Fatalf("block %q 31 s after the deadline, want the probe (the first wait is 30 s)", block)
	}
}

// #857: a restart does not restart the wait. The state of the check is in ambit-capture-state, and the live policy says whether it is
// still the same generation and still not attached.
func TestCaptureAttachDeadlineSurvivesARestart(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-deadline-restart")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, _ := g.pass(0); block != "probe" {
		t.Fatalf("block %q, want the probe", block)
	}
	g.restart()
	if block, _ := g.pass(20 * time.Second); block != "probe" {
		t.Fatalf("block %q 20 s after the probe: the wait is not over yet", block)
	}
	g.restart()
	if block, _ := g.pass(11 * time.Second); block != "" {
		t.Fatalf("block %q 31 s after the probe, two restarts later: the restarts started the wait again", block)
	}
	g.restart()
	if block, _ := g.pass(10 * time.Second); block != "" {
		t.Fatalf("block %q 10 s after the deadline and a restart: the retry time was lost", block)
	}
	g.restart()
	if block, _ := g.pass(21 * time.Second); block != "probe" {
		t.Fatalf("block %q 31 s after the deadline, want the probe again", block)
	}
	// The second failure waits 1 minute: the count of failures is kept too.
	g.restart()
	if block, next := g.pass(captureAttachWait + time.Second); block != "" || next < captureAttachBackoff(2) || next > captureAttachBackoff(2)+time.Second {
		t.Fatalf("second failure after a restart: block %q, next pass in %v; want none and %v", block, next, captureAttachBackoff(2))
	}
}

// A restart while the probe is in the gateway, and the policy was attached while the controller was down: the real block comes at once.
func TestCaptureRestartAfterTheAttachGivesTheRealBlock(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-restart-attached")
	setCaptureTLSStatus(t, g.ns, "False")
	g.pass(0)
	setCaptureTLSStatus(t, g.ns, "True")
	g.restart()
	if block, _ := g.pass(time.Minute); block != "real" {
		t.Fatalf("block %q after the policy was attached and the controller restarted, want the real block", block)
	}
}

// A restart after the policy changed (another generation) starts the check again: the old wait does not count for it.
func TestCaptureRestartWithAnotherGenerationStartsTheCheckAgain(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-restart-gen")
	setCaptureTLSStatus(t, g.ns, "False")
	g.pass(0)
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedField(cur.Object, "other.example", "spec", "backend", "tls", "sni")
	if err := envClient.Update(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	cur, _ = genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedField(cur.Object, capture.ReceiverHost("ambit-capture", g.ns), "spec", "backend", "tls", "sni")
	if err := envClient.Update(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	setCaptureTLSStatus(t, g.ns, "False")
	g.restart()
	if block, _ := g.pass(time.Minute); block != "probe" {
		t.Fatalf("block %q for a new generation after a restart, want the probe: the wait of the old generation does not count", block)
	}
}

// The state of the check is read from a ConfigMap that other writers could change (the admission policy of the chart stops them): a time
// in the future or a retry far away must not hold the capture off longer than the controller's own limits.
func TestCaptureAttachStateFromTheConfigMapIsBounded(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-state-bounded")
	setCaptureTLSStatus(t, g.ns, "False")
	g.pass(0)
	var cm corev1.ConfigMap
	if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: g.ns, Name: capture.StateConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	st, err := capture.DecodeState(cm.Data[capture.StateKey])
	if err != nil || st.Attach == nil {
		t.Fatalf("the check is not in the state: %v %+v", err, st)
	}
	far := g.clock.Add(1000 * time.Hour)
	st.Attach.Since, st.Attach.RetryAt, st.Attach.Failures = far, far, 1000
	text, _ := st.Encode()
	cm.Data[capture.StateKey] = text
	if err := envClient.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}
	g.restart()
	if block, _ := g.pass(time.Second); block == "real" {
		t.Fatal("the real block was written for a policy that is not attached")
	}
	// Whatever the ConfigMap said, the longest hold is the controller's own 5 minutes.
	if block, _ := g.pass(captureAttachWait + 5*time.Minute + 2*time.Second); block != "probe" {
		t.Fatalf("block %q 5.5 minutes after a ConfigMap that asked for 1000 hours, want the probe", block)
	}
}

// #861: restored after a restart (lists not known, audit mode, rules waiting at the gate). A probe is taken away and nothing else is
// written, on every pass: the fields of the policy in force stay as they are.
func TestCaptureRestoredStateKeepsTheGuardWhenAProbeIsDropped(t *testing.T) {
	for _, attached := range []string{"False", "True"} {
		t.Run("Attached="+attached, func(t *testing.T) {
			g := newAttachRig(t, "ambit-capture-guard-"+strings.ToLower(attached))
			setCaptureTLSStatus(t, g.ns, attached)
			ctx := t.Context()
			// The policies in force: audit mode, the rules of before, a would-refuse field, and a block of the controller that ran before.
			fields := []any{map[string]any{"name": "ambit.wouldRefuse", "expression": `"rule-before"`}}
			if _, err := g.r.writeAccessLog(ctx, "audit", "rules-before", fields); err != nil {
				t.Fatal(err)
			}
			before, _ := genGet(ctx, g.ns, "AgentgatewayPolicy", AccessLogPolicy)
			want := attributes(before)
			if want["ambit.wouldRefuse"] == "" || want["ambit.rulesVersion"] == "" {
				t.Fatalf("the policy in force has no would-refuse field or rules version: %v", want)
			}
			g.restart()
			g.r.accessLog = &logState{mode: "audit", rulesVersion: "rules-after", listsKnown: false, captureFP: captureFPUnknown}
			for pass := 1; pass <= 2; pass++ {
				if err := g.r.urgent(ctx); err != nil {
					t.Fatal(err)
				}
				for _, pol := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
					p, err := genGet(ctx, g.ns, "AgentgatewayPolicy", pol)
					if err != nil {
						t.Fatal(err)
					}
					if pol == AccessLogPolicy {
						got := attributes(p)
						for _, k := range []string{"ambit.wouldRefuse", "ambit.rulesVersion", "ambit.accessMode"} {
							if got[k] != want[k] {
								t.Errorf("pass %d: %s was %q and is %q: the policy was written with the restored values", pass, k, want[k], got[k])
							}
						}
					}
				}
				if testutil.ToFloat64(captureTLSReady) != 0 {
					t.Errorf("pass %d: the gauge says the window is captured while nothing is written", pass)
				}
				if st := publishedState(t, g.ns); len(st.Capturing) != 0 || st.NotCapturing["cw-attach-a1"] == "" {
					t.Errorf("pass %d: the published state is %+v: the window is not capturing yet, and the reason is given", pass, st)
				}
				if attached == "False" && !g.r.captureAttach.since.IsZero() {
					t.Errorf("pass %d: the wait for the attachment runs while no probe is written", pass)
				}
				// A probe is taken away; a real block of the controller that ran before may stay (it is the one that is allowed).
				if tr := tracingOf(ctx, t, g.ns, AccessLogPolicy); attached == "False" && len(tr) != 0 {
					t.Errorf("pass %d: a tracing block is in the policy after the restart: %v", pass, tr)
				}
			}
		})
	}
}

// #859: the controller compares the ConfigMap as it is, not what it wrote last. A change by another writer is repaired at the next pass.
func TestCaptureStateIsWrittenAgainWhenAnotherWriterChangedIt(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-state-tamper")
	setCaptureTLSStatus(t, g.ns, "True")
	g.pass(0)
	want := publishedState(t, g.ns)
	if len(want.Capturing) != 1 {
		t.Fatalf("the state is %+v", want)
	}
	var cm corev1.ConfigMap
	if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: g.ns, Name: capture.StateConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data[capture.StateKey] = `{"at":"2026-12-07T09:00:00Z","capturing":["cw-not-there"],"notCapturing":{}}`
	if err := envClient.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}
	g.pass(time.Second)
	if got := publishedState(t, g.ns); len(got.Capturing) != 1 || got.Capturing[0] != "cw-attach-a1" {
		t.Fatalf("the state after another writer changed it: %+v", got)
	}
	// An unchanged state is not written again (no new resource version).
	var a, b corev1.ConfigMap
	_ = envClient.Get(t.Context(), client.ObjectKey{Namespace: g.ns, Name: capture.StateConfigMap}, &a)
	g.pass(time.Second)
	_ = envClient.Get(t.Context(), client.ObjectKey{Namespace: g.ns, Name: capture.StateConfigMap}, &b)
	if a.ResourceVersion != b.ResourceVersion {
		t.Error("the state was written again with no change")
	}
}

// #786: the check names exactly the receiver's host name and CA; the block is dropped for any other. (The policy edits are accepted by
// agentgateway in these cases: only the values differ.)
func TestCaptureBlockIsDroppedForAnotherSNIOrCA(t *testing.T) {
	for name, edit := range map[string]func(ns string) (sni, ca string){
		"sni of another namespace": func(ns string) (string, string) {
			return capture.ReceiverHost("ambit-capture", "other-ns"), capture.CAConfigMap
		},
		"sni of another Service": func(ns string) (string, string) {
			return capture.ReceiverHost("ambit-collector", ns), capture.CAConfigMap
		},
		"sni with a suffix": func(ns string) (string, string) {
			return capture.ReceiverHost("ambit-capture", ns) + ".evil.example", capture.CAConfigMap
		},
		"another CA": func(ns string) (string, string) {
			return capture.ReceiverHost("ambit-capture", ns), "ambit-capture-ca-other"
		},
		"a CA with a suffix": func(ns string) (string, string) {
			return capture.ReceiverHost("ambit-capture", ns), capture.CAConfigMap + "-2"
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newAttachRig(t, "ambit-capture-sni-"+strings.NewReplacer(" ", "-").Replace(strings.ToLower(name)))
			setCaptureTLSStatus(t, g.ns, "True")
			if block, _ := g.pass(0); block != "real" {
				t.Fatalf("block %q for the chart's policy, want the real block", block)
			}
			sni, ca := edit(g.ns)
			cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
			_ = unstructured.SetNestedField(cur.Object, sni, "spec", "backend", "tls", "sni")
			_ = unstructured.SetNestedSlice(cur.Object, []any{map[string]any{"kind": "ConfigMap", "name": ca, "key": "ca.crt"}}, "spec", "backend", "tls", "caCertificateRefs")
			if err := envClient.Update(t.Context(), cur); err != nil {
				t.Fatal(err)
			}
			setCaptureTLSStatus(t, g.ns, "True") // agentgateway accepts and attaches the new text
			if block, _ := g.pass(time.Second); block != "" {
				t.Fatalf("block %q for a policy with sni %q and CA %q, want none", block, sni, ca)
			}
			if testutil.ToFloat64(captureTLSReady) != 0 {
				t.Error("the gauge says the TLS policy is ready")
			}
		})
	}
}

// #869: a window that is not in the filter (its Models are gone) is logged once per change, not once per pass; the state says why.
func TestCaptureSkippedWindowIsLoggedOncePerChange(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-skipped-log")
	setCaptureTLSStatus(t, g.ns, "True")
	// A second window whose scope is a Model that does not exist: the filter cannot name it.
	startWindow(t, g.ns, "cw-gone-model", v1.CaptureScope{Models: []string{"deleted-model"}}, g.clock.Add(-time.Minute), g.clock.Add(time.Hour))
	var out bytes.Buffer
	ctx := log.IntoContext(t.Context(), zap.New(zap.WriteTo(&out)))
	lines := func() int { return strings.Count(out.String(), "a capture window is not in the gateway's filter") }
	for i := 0; i < 50; i++ {
		g.clock = g.clock.Add(time.Second)
		if _, err := g.r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := lines(); n != 1 {
		t.Fatalf("the line was written %d times in 50 passes, want once\n%s", n, out.String())
	}
	if st := publishedState(t, g.ns); st.NotCapturing["cw-gone-model"] == "" || len(st.Capturing) != 1 {
		t.Errorf("the published state is %+v: the window with no Model is not capturing, and says why", st)
	}
	// A restart is a new process: it says it once more, and only once.
	g.restart()
	for i := 0; i < 20; i++ {
		g.clock = g.clock.Add(time.Second)
		if _, err := g.r.Reconcile(ctx, reconcile.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := lines(); n != 2 {
		t.Fatalf("after a restart the line was written %d times in total, want 2", n)
	}
}

// The line that says the block is held back because of the TLS policy is written once per change, not at every pass.
func TestCaptureHeldBackLineIsLoggedOncePerChange(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-held-log")
	setCaptureTLSStatus(t, g.ns, "True")
	var out bytes.Buffer
	ctx := log.IntoContext(t.Context(), zap.New(zap.WriteTo(&out)))
	lines := func() int {
		return strings.Count(out.String(), "capture windows are in force but no tracing block is written")
	}
	passes := func(n int) {
		for i := 0; i < n; i++ {
			g.clock = g.clock.Add(time.Second)
			if _, err := g.r.Reconcile(ctx, reconcile.Request{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	passes(5)
	if n := lines(); n != 0 {
		t.Fatalf("the line was written %d times while the policy is fine", n)
	}
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	if err := envClient.Delete(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	passes(50)
	if n := lines(); n != 1 {
		t.Fatalf("the line was written %d times in 50 passes, want once\n%s", n, out.String())
	}
	// The policy comes back and is lost again: that is a new change, so the line is written once more.
	createCaptureTLS(t, g.ns, capture.ReceiverHost("ambit-capture", g.ns), false)
	setCaptureTLSStatus(t, g.ns, "True")
	passes(5)
	cur, _ = genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	if err := envClient.Delete(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	passes(50)
	if n := lines(); n != 2 {
		t.Fatalf("the line was written %d times in total, want 2\n%s", n, out.String())
	}
}

// A policy of the receiver that is deleted, and a pass that fails before the capture step: the block does not stay until a pass reaches
// the capture step (#786, #857).
func TestCaptureBlockIsRemovedAtTheStartOfAPassWhenTheTLSPolicyIsGone(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-gone-early")
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); block != "real" {
		t.Fatalf("block %q, want the real block", block)
	}
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	if err := envClient.Delete(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	fail := true
	g.r.Live = failModels{Reader: envClient, fail: &fail}
	if _, err := g.r.Reconcile(t.Context(), reconcile.Request{}); err == nil {
		t.Fatal("the pass did not stop before the capture step")
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a != "" || b != "" {
		t.Fatalf("the block %q %q stayed after the TLS policy was deleted and the pass failed early", a, b)
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 0 || st.NotCapturing["cw-attach-a1"] == "" {
		t.Errorf("the published state is %+v: the block is gone, so the window is not capturing", st)
	}
	if testutil.ToFloat64(captureTLSReady) != 0 {
		t.Error("the gauge says the TLS policy is ready")
	}
}

// A Gateway that loses its attachment while the policy is still accepted: the real block does not stay, also when the pass fails early.
func TestCaptureRealBlockIsRemovedAtTheStartWhenAnAttachmentIsLost(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-lost-attach")
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); block != "real" {
		t.Fatalf("block %q, want the real block", block)
	}
	setAncestors(t, g.ns, tlsAncestor{gateway: "ambit", attached: "True"}) // the public Gateway is gone from the list
	fail := true
	g.r.Live = failModels{Reader: envClient, fail: &fail}
	if _, err := g.r.Reconcile(t.Context(), reconcile.Request{}); err == nil {
		t.Fatal("the pass did not stop before the capture step")
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a == "real" || b == "real" {
		t.Fatalf("the real block %q %q stayed after an attachment was lost and the pass failed early", a, b)
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 0 {
		t.Errorf("the published state is %+v: the window is not capturing", st)
	}
}

// A policy with another target next to the Service would put the Gateways of that target in its status: only the Service counts.
func TestCaptureBlockNeedsTheTLSPolicyToTargetOnlyTheService(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-two-targets")
	setCaptureTLSStatus(t, g.ns, "True")
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	refs, _, _ := unstructured.NestedSlice(cur.Object, "spec", "targetRefs")
	refs = append(refs, map[string]any{"group": "", "kind": "Service", "name": "some-other-service"})
	_ = unstructured.SetNestedSlice(cur.Object, refs, "spec", "targetRefs")
	if err := envClient.Update(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(time.Second); block != "" {
		t.Fatalf("block %q for a policy with two targets, want none", block)
	}
}

// A removal that fails at the deadline (a conflict, an API error) is tried again at the start of the next pass, also when that pass
// fails early and also after a restart: the check is over, but the probe must still go.
func TestCaptureProbeRemovalIsTriedAgainWhenItFailedAtTheDeadline(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-removal-retry")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, _ := g.pass(0); block != "probe" {
		t.Fatalf("block %q, want the probe", block)
	}
	g.r.Client = patchFails{Client: envClient, kind: "AgentgatewayPolicy"}
	g.clock = g.clock.Add(captureAttachWait + time.Second)
	_, _ = g.r.Reconcile(t.Context(), reconcile.Request{}) // the removal fails
	if g.blockOf(AccessLogPolicy) != "probe" {
		t.Fatal("the removal was expected to fail")
	}
	g.restart() // the check is over in the stored state; nothing in memory
	fail := true
	g.r.Live = failModels{Reader: envClient, fail: &fail}
	g.clock = g.clock.Add(5 * time.Second)
	if _, err := g.r.Reconcile(t.Context(), reconcile.Request{}); err == nil {
		t.Fatal("the pass did not stop before the capture step")
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a != "" || b != "" {
		t.Fatalf("the probe %q %q stayed: the failed removal was not tried again", a, b)
	}
}

// A policy of the access log that cannot be written must not leave "capturing" in the state.
func TestCaptureStateIsCorrectedWhenThePolicyCannotBeWritten(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-write-fails")
	setCaptureTLSStatus(t, g.ns, "True")
	g.r.Client = patchFails{Client: envClient, kind: "AgentgatewayPolicy"}
	_, _ = g.r.Reconcile(t.Context(), reconcile.Request{})
	if st := publishedState(t, g.ns); len(st.Capturing) != 0 || st.NotCapturing["cw-attach-a1"] == "" {
		t.Fatalf("the published state is %+v: the policy was not written, so the window is not capturing", st)
	}
	if testutil.ToFloat64(captureTLSReady) != 0 {
		t.Error("the gauge says the window is captured")
	}
	// A write that keeps failing does not write the state again and again: each write of the ConfigMap wakes the controller (it is
	// watched), which would skip the backoff of the failed pass.
	var a, b corev1.ConfigMap
	_ = envClient.Get(t.Context(), client.ObjectKey{Namespace: g.ns, Name: capture.StateConfigMap}, &a)
	_, _ = g.r.Reconcile(t.Context(), reconcile.Request{})
	_ = envClient.Get(t.Context(), client.ObjectKey{Namespace: g.ns, Name: capture.StateConfigMap}, &b)
	if a.ResourceVersion != b.ResourceVersion {
		t.Error("the state was written again by a second failed pass")
	}
}

// Without the front door the private Gateway is the only one that gets the block, and its entry is enough.
func TestCaptureRealBlockWithoutTheFrontDoorNeedsThePrivateGateway(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-anc-private")
	g.r.PublicGateway = ""
	setAncestors(t, g.ns, tlsAncestor{gateway: "ambit", attached: "True"})
	reconcileCapture(t, g.r)
	if g.blockOf(AccessLogPolicy) != "real" {
		t.Fatal("no real block for a policy that is attached to the only Gateway")
	}
	setAncestors(t, g.ns, tlsAncestor{gateway: "ambit-public", attached: "True"})
	reconcileCapture(t, g.r)
	if g.blockOf(AccessLogPolicy) == "real" {
		t.Fatal("a real block for a policy that is attached to another Gateway only")
	}
}

// A probe clock that runs does not make a real block harmless: when the real block is in the gateway and the policy is not attached (a write
// of the probe failed), the block goes at the start of the next pass.
func TestCaptureRealBlockIsRemovedWhileAProbeClockRuns(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-clock-real")
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); block != "real" {
		t.Fatalf("block %q, want the real block", block)
	}
	setCaptureTLSStatus(t, g.ns, "False") // the attachment is lost
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	g.r.captureAttach = captureAttachState{gen: cur.GetGeneration(), since: g.clock} // the clock of a probe that was never written
	fail := true
	g.r.Live = failModels{Reader: envClient, fail: &fail}
	g.clock = g.clock.Add(5 * time.Second)
	if _, err := g.r.Reconcile(t.Context(), reconcile.Request{}); err == nil {
		t.Fatal("the pass did not stop before the capture step")
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a == "real" || b == "real" {
		t.Fatalf("the real block %q %q stayed while the probe clock ran", a, b)
	}
}

// failWindows makes a list of capture windows fail.
type failWindows struct{ client.Reader }

func (f failWindows) List(ctx context.Context, l client.ObjectList, o ...client.ListOption) error {
	if _, ok := l.(*v1.CaptureWindowList); ok {
		return errors.New("list failed")
	}
	return f.Reader.List(ctx, l, o...)
}

// The windows cannot be read: the block is removed (it may no longer be allowed), and the state does not keep saying "capturing".
func TestCaptureStateSaysNotCapturingWhenTheWindowsCannotBeRead(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-unreadable")
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); block != "real" {
		t.Fatalf("block %q, want the real block", block)
	}
	g.r.Live = failWindows{Reader: envClient}
	if err := g.r.urgent(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a != "" || b != "" {
		t.Fatalf("the block %q %q stayed although the windows cannot be read", a, b)
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 0 {
		t.Errorf("the published state is %+v: the block is gone", st)
	}
}

// A hold that is over, with no pass that reaches the check (no window in the filter), must not ask for a pass every 50 ms.
func TestCaptureExpiredHoldDoesNotLoop(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-hold-over")
	setCaptureTLSStatus(t, g.ns, "False")
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	g.r.captureAttach = captureAttachState{gen: cur.GetGeneration(), failures: 2, retryAt: g.clock.Add(-time.Minute)}
	g.r.captureAttachRestored = true
	g.r.captureNext = time.Time{}
	g.r.captureDeadline(t.Context())
	if !g.r.captureNext.IsZero() {
		t.Fatalf("a wake-up for %v was asked for although the hold ended a minute ago", g.r.captureNext)
	}
}

// failsPatchOf fails the apply and the patch of one named object.
type failsPatchOf struct {
	client.Client
	name string
}

func (p failsPatchOf) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if obj.GetName() == p.name {
		return errors.New("injected patch failure")
	}
	return p.Client.Patch(ctx, obj, patch, opts...)
}

// Only one of the two policies can be cleaned: the controller does not believe the block is gone, and writes both again at the next sync.
func TestCaptureHalfRemovedBlockIsWrittenAgain(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-half-removed")
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); block != "real" {
		t.Fatalf("block %q, want the real block", block)
	}
	good := g.r.Live
	g.r.Live = failWindows{Reader: envClient}
	g.r.Client = failsPatchOf{Client: envClient, name: PublicAccessLogPolicy}
	if err := g.r.urgent(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.blockOf(AccessLogPolicy) != "" || g.blockOf(PublicAccessLogPolicy) != "real" {
		t.Fatal("the test expected only the private policy to be cleaned")
	}
	g.r.Live, g.r.Client = good, envClient
	if err := g.r.urgent(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy); a != "real" || b != "real" {
		t.Fatalf("after the windows can be read again the blocks are %q and %q, want both real", a, b)
	}
}
