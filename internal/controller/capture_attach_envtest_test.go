package controller

import (
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// setCaptureTLSStatus writes what the real agentgateway writes for the policy on the Service: Accepted at the current generation, and
// Attached with the given status ("True" or "False": a Service policy is "Pending" until something refers to the Service).
func setCaptureTLSStatus(t *testing.T, ns, attached string) {
	t.Helper()
	o, err := genGet(t.Context(), ns, "AgentgatewayPolicy", capture.TLSPolicy)
	if err != nil {
		t.Fatal(err)
	}
	cond := func(typ, status, reason string) any {
		return map[string]any{"type": typ, "status": status, "reason": reason, "message": "m", "observedGeneration": o.GetGeneration(),
			"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}
	}
	reason := map[string]string{"True": "Attached", "False": "Pending"}[attached]
	// As agentgateway writes it: an attached policy has one entry for each Gateway that refers to the Service; one that is not attached
	// has the entry "StatusSummary" (no kind) and the reason.
	entry := func(ref map[string]any) any {
		return map[string]any{"controllerName": agentgatewayController, "ancestorRef": ref,
			"conditions": []any{cond("Accepted", "True", "Valid"), cond("Attached", attached, reason)}}
	}
	entries := []any{entry(map[string]any{"group": "agentgateway.dev", "name": "StatusSummary"})}
	if attached == "True" {
		entries = nil
		for _, gw := range []string{"ambit", "ambit-public"} {
			entries = append(entries, entry(map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": gw, "namespace": ns}))
		}
	}
	_ = unstructured.SetNestedSlice(o.Object, entries, "status", "ancestors")
	if err := envClient.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// publishedState is the ConfigMap that the console reads.
func publishedState(t *testing.T, ns string) capture.State {
	t.Helper()
	var cm corev1.ConfigMap
	if err := envClient.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: capture.StateConfigMap}, &cm); err != nil {
		t.Fatalf("the state of the windows was not published: %v", err)
	}
	st, err := capture.DecodeState(cm.Data[capture.StateKey])
	if err != nil {
		t.Fatal(err)
	}
	return st
}

type attachRig struct {
	t     *testing.T
	ns    string
	r     *Reconciler
	clock time.Time
}

func newAttachRig(t *testing.T, ns string) *attachRig {
	t.Helper()
	needEnv(t)
	namespace(t, ns)
	base := baseConfigMap(captureBase)
	base.Namespace, base.UID = ns, ""
	if err := envClient.Create(t.Context(), base); err != nil {
		t.Fatal(err)
	}
	createCaptureTLS(t, ns, capture.ReceiverHost("ambit-capture", ns), false)
	g := &attachRig{t: t, ns: ns, clock: time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)}
	g.r = &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return g.clock },
		PublicGateway: "ambit-public", Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	startWindow(t, ns, "cw-attach-a1", v1.CaptureScope{People: []string{"dev.042@corp.example"}}, g.clock.Add(-30*time.Minute), g.clock.Add(time.Hour))
	return g
}

// blockOf says what an access-log policy carries: "" (no tracing block), "probe" (only the Service and filter false: nothing can be
// exported) or "real". It fails the test when a probe carries what could export content: sampling, attributes, or the in-scope mark.
func (g *attachRig) blockOf(policy string) string {
	g.t.Helper()
	tr := tracingOf(g.t.Context(), g.t, g.ns, policy)
	if len(tr) == 0 {
		return ""
	}
	p, _ := genGet(g.t.Context(), g.ns, "AgentgatewayPolicy", policy)
	if tr["filter"] == "false" {
		if len(tr) != 2 || tr["backendRef"] == nil {
			g.t.Fatalf("%s: the probe says more than the Service and filter false: %v", policy, tr)
		}
		if m, ok := attributes(p)[capture.MarkAttr]; ok {
			g.t.Fatalf("%s: the probe has the in-scope mark %q", policy, m)
		}
		return "probe"
	}
	if tr["attributes"] == nil {
		g.t.Fatalf("%s: a tracing block that is not a probe has no attributes: %v", policy, tr)
	}
	return "real"
}

// pass runs one pass after d and says what both policies carry ("", "probe" or "real"), and when the next pass is asked for.
func (g *attachRig) pass(d time.Duration) (block string, next time.Duration) {
	g.t.Helper()
	g.clock = g.clock.Add(d)
	res := reconcileCapture(g.t, g.r)
	a, b := g.blockOf(AccessLogPolicy), g.blockOf(PublicAccessLogPolicy)
	if a != b {
		g.t.Fatalf("the two policies differ: %q %q", a, b)
	}
	return a, res.RequeueAfter
}

// The deadlock of a fresh install: agentgateway attaches the policy on the Service only once the tracing block refers to the Service, so
// a policy that is Accepted and not Attached gets a probe block: it refers to the Service and exports nothing. The real block comes only
// when the policy is Attached (until then an export would leave in clear text), and the check is then done.
func TestCaptureBlockIsWrittenWhenAcceptedAndNotYetAttached(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-attach-ok")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, next := g.pass(0); block != "probe" || next <= 0 || next > captureAttachWait+time.Second {
		t.Fatalf("Accepted and not Attached: block %q, next pass in %v; a probe must be written, and the next pass asked for within %v", block, next, captureAttachWait)
	}
	// F3: until the real block is in force nothing is captured, and the gauge, the state and the console say so.
	if testutil.ToFloat64(captureTLSReady) != 0 {
		t.Error("the gauge says the TLS policy is ready while only the probe is written")
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 0 || st.NotCapturing["cw-attach-a1"] == "" {
		t.Errorf("the published state is %+v: the window is not capturing yet, and the reason is given", st)
	}
	if block, next := g.pass(10 * time.Second); block != "probe" || next <= 0 || next > 20*time.Second+time.Second {
		t.Fatalf("10 s later: block %q, next %v: the probe stays, and the pass at 30 s is asked for", block, next)
	}
	setCaptureTLSStatus(t, g.ns, "True") // agentgateway attached the policy: it saw the Service in the probe
	if block, _ := g.pass(10 * time.Second); block != "real" {
		t.Fatalf("the policy is attached and the block is %q: the real block must be written", block)
	}
	if testutil.ToFloat64(captureTLSReady) != 1 {
		t.Error("the gauge says the TLS policy is not ready after it was attached")
	}
	// The deadline of the check is gone: a long time later the block is still there, and nothing is held back.
	if block, _ := g.pass(10 * time.Minute); block != "real" {
		t.Fatalf("the block is %q 10 minutes after the policy was attached", block)
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 1 || st.Capturing[0] != "cw-attach-a1" || len(st.NotCapturing) != 0 {
		t.Errorf("the published state is %+v: the window is capturing", st)
	}
}

// F1: a policy that is Accepted and not Attached never gets a block that can export content, not at any time of the wait, not in any
// retry. The real filter and the content attributes are not in the policies before Attached=True.
func TestCaptureNoContentBlockBeforeTheTLSPolicyIsAttached(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-attach-noleak")
	setCaptureTLSStatus(t, g.ns, "False")
	at := time.Duration(0)
	for _, step := range []time.Duration{0, 5 * time.Second, 20 * time.Second, 6 * time.Second, 40 * time.Second, 30 * time.Second, time.Minute} {
		at += step
		if block, _ := g.pass(step); block == "real" { // blockOf also fails a probe that carries sampling, attributes or the mark
			t.Fatalf("%v after the start: the real block was written while the policy is not attached", at)
		}
	}
	// Not Accepted at the current generation: no block at all, not even the probe.
	cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedField(cur.Object, "other.example", "spec", "backend", "tls", "sni")
	if err := envClient.Update(t.Context(), cur); err != nil {
		t.Fatal(err)
	}
	if block, _ := g.pass(time.Second); block != "" {
		t.Fatalf("a policy that does not say what the chart says got the block %q", block)
	}
}

// Not Attached after 30 s: the block is removed (fail closed), the reason is published, and the controller tries again after 30 s,
// then 1 min, 2 min, 4 min and 5 min at most. It does not flip at every pass, and it does not give up.
func TestCaptureBlockIsRemovedAndRetriedWhenNeverAttached(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-attach-backoff")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, _ := g.pass(0); block != "probe" {
		t.Fatalf("an accepted policy: block %q, want the probe", block)
	}
	if block, next := g.pass(captureAttachWait + time.Second); block != "" || next < captureAttachBackoff(1) || next > captureAttachBackoff(1)+time.Second {
		t.Fatalf("31 s without Attached: block %q, next pass in %v; the probe must be gone and the next pass in %v", block, next, captureAttachBackoff(1))
	}
	if testutil.ToFloat64(captureTLSReady) != 0 {
		t.Error("the gauge says the TLS policy is ready while the block is held back")
	}
	st := publishedState(t, g.ns)
	if why := st.NotCapturing["cw-attach-a1"]; why == "" || len(st.Capturing) != 0 {
		t.Fatalf("the published state is %+v: the window is not capturing, and the reason is given", st)
	}
	// Passes inside the wait do not write the block again.
	if block, _ := g.pass(10 * time.Second); block != "" {
		t.Fatal("the block came back before its time")
	}
	if block, _ := g.pass(10 * time.Second); block != "" {
		t.Fatal("the block came back before its time")
	}
	// After 30 s (1st wait) the probe is written again, for another 30 s.
	if block, _ := g.pass(11 * time.Second); block != "probe" {
		t.Fatalf("after the first wait the block is %q, want the probe", block)
	}
	if block, next := g.pass(captureAttachWait + time.Second); block != "" || next < captureAttachBackoff(2) || next > captureAttachBackoff(2)+time.Second {
		t.Fatalf("second failure: block %q, next %v; want the block gone and %v", block, next, captureAttachBackoff(2))
	}
	// The waits: 30 s, 1 min, 2 min, 4 min, 5 min, 5 min.
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	for i, w := range want {
		if got := captureAttachBackoff(i + 1); got != w {
			t.Errorf("wait after failure %d is %v, want %v", i+1, got, w)
		}
	}
	// Agentgateway attaches the policy at last, while the block is away: the real block comes back at once.
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); block != "real" {
		t.Fatalf("an attached policy brought the block %q, want the real block at once", block)
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 1 {
		t.Errorf("the published state is %+v after the policy was attached", st)
	}
}

// A new generation of the policy starts the check again: the wait that the old generation earned does not hold the block back.
func TestCaptureAttachCheckStartsAgainWithTheGeneration(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-attach-gen")
	setCaptureTLSStatus(t, g.ns, "False")
	g.pass(0)
	if block, _ := g.pass(captureAttachWait + time.Second); block != "" {
		t.Fatal("the block stayed after 31 s")
	}
	if block, _ := g.pass(5 * time.Second); block != "" {
		t.Fatal("the block came back inside the wait")
	}
	// Two edits with no pass between them: the generation moves by two and the text is the same as before.
	good := capture.ReceiverHost("ambit-capture", g.ns)
	for _, sni := range []string{"other.example", good} {
		cur, _ := genGet(t.Context(), g.ns, "AgentgatewayPolicy", capture.TLSPolicy)
		_ = unstructured.SetNestedField(cur.Object, sni, "spec", "backend", "tls", "sni")
		if err := envClient.Update(t.Context(), cur); err != nil {
			t.Fatal(err)
		}
	}
	setCaptureTLSStatus(t, g.ns, "False") // agentgateway has the new generation: accepted, not attached
	if block, _ := g.pass(time.Second); block != "probe" {
		t.Fatalf("a new generation, accepted and not attached, got %q, want the probe: the wait of the old generation still holds it back", block)
	}
	if block, _ := g.pass(captureAttachWait + time.Second); block != "" {
		t.Fatal("the new generation was never attached and kept the block past its 30 s")
	}
}
