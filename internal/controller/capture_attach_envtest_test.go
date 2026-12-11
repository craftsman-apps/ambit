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
	_ = unstructured.SetNestedSlice(o.Object, []any{map[string]any{"controllerName": agentgatewayController,
		"ancestorRef": map[string]any{"group": "agentgateway.dev", "kind": "Gateway", "name": "StatusSummary"},
		"conditions":  []any{cond("Accepted", "True", "Valid"), cond("Attached", attached, reason)}}}, "status", "ancestors")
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

// pass runs one pass after d and says whether both policies have the block, and when the next pass is asked for.
func (g *attachRig) pass(d time.Duration) (block bool, next time.Duration) {
	g.t.Helper()
	g.clock = g.clock.Add(d)
	res := reconcileCapture(g.t, g.r)
	a, b := len(tracingOf(g.t.Context(), g.t, g.ns, AccessLogPolicy)) != 0, len(tracingOf(g.t.Context(), g.t, g.ns, PublicAccessLogPolicy)) != 0
	if a != b {
		g.t.Fatalf("the two policies differ: %v %v", a, b)
	}
	return a, res.RequeueAfter
}

// The deadlock of a fresh install: agentgateway attaches the policy on the Service only once the tracing block refers to the Service, so
// a policy that is Accepted and not Attached must get the block. Attached within 30 s keeps it, and the check is then done.
func TestCaptureBlockIsWrittenWhenAcceptedAndNotYetAttached(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-attach-ok")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, next := g.pass(0); !block || next <= 0 || next > captureAttachWait+time.Second {
		t.Fatalf("Accepted and not Attached: block %v, next pass in %v; the block must be written, and the next pass asked for within %v", block, next, captureAttachWait)
	}
	if testutil.ToFloat64(captureTLSReady) != 1 {
		t.Error("the gauge says the TLS policy is not ready while the block is written")
	}
	if block, next := g.pass(10 * time.Second); !block || next <= 0 || next > 20*time.Second+time.Second {
		t.Fatalf("10 s later: block %v, next %v: the block stays, and the pass at 30 s is asked for", block, next)
	}
	setCaptureTLSStatus(t, g.ns, "True") // agentgateway attached the policy: it saw the Service in the tracing block
	if block, _ := g.pass(10 * time.Second); !block {
		t.Fatal("the block was removed after the policy was attached")
	}
	// The deadline of the check is gone: a long time later the block is still there, and nothing is held back.
	if block, _ := g.pass(10 * time.Minute); !block {
		t.Fatal("the block was removed 10 minutes after the policy was attached")
	}
	if st := publishedState(t, g.ns); len(st.Capturing) != 1 || st.Capturing[0] != "cw-attach-a1" || len(st.NotCapturing) != 0 {
		t.Errorf("the published state is %+v: the window is capturing", st)
	}
}

// Not Attached after 30 s: the block is removed (fail closed), the reason is published, and the controller tries again after 30 s,
// then 1 min, 2 min, 4 min and 5 min at most. It does not flip at every pass, and it does not give up.
func TestCaptureBlockIsRemovedAndRetriedWhenNeverAttached(t *testing.T) {
	g := newAttachRig(t, "ambit-capture-attach-backoff")
	setCaptureTLSStatus(t, g.ns, "False")
	if block, _ := g.pass(0); !block {
		t.Fatal("no block with an accepted policy")
	}
	if block, next := g.pass(captureAttachWait + time.Second); block || next < captureAttachBackoff(1) || next > captureAttachBackoff(1)+time.Second {
		t.Fatalf("31 s without Attached: block %v, next pass in %v; the block must be gone and the next pass in %v", block, next, captureAttachBackoff(1))
	}
	if testutil.ToFloat64(captureTLSReady) != 0 {
		t.Error("the gauge says the TLS policy is ready while the block is held back")
	}
	st := publishedState(t, g.ns)
	if why := st.NotCapturing["cw-attach-a1"]; why == "" || len(st.Capturing) != 0 {
		t.Fatalf("the published state is %+v: the window is not capturing, and the reason is given", st)
	}
	// Passes inside the wait do not write the block again.
	if block, _ := g.pass(10 * time.Second); block {
		t.Fatal("the block came back before its time")
	}
	if block, _ := g.pass(10 * time.Second); block {
		t.Fatal("the block came back before its time")
	}
	// After 30 s (1st wait) it is written again, for another 30 s.
	if block, _ := g.pass(11 * time.Second); !block {
		t.Fatal("no new try after the first wait")
	}
	if block, next := g.pass(captureAttachWait + time.Second); block || next < captureAttachBackoff(2) || next > captureAttachBackoff(2)+time.Second {
		t.Fatalf("second failure: block %v, next %v; want the block gone and %v", block, next, captureAttachBackoff(2))
	}
	// The waits: 30 s, 1 min, 2 min, 4 min, 5 min, 5 min.
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	for i, w := range want {
		if got := captureAttachBackoff(i + 1); got != w {
			t.Errorf("wait after failure %d is %v, want %v", i+1, got, w)
		}
	}
	// Agentgateway attaches the policy at last, while the block is away: the next try keeps it.
	setCaptureTLSStatus(t, g.ns, "True")
	if block, _ := g.pass(0); !block {
		t.Fatal("an attached policy did not bring the block back at once")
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
	if block, _ := g.pass(captureAttachWait + time.Second); block {
		t.Fatal("the block stayed after 31 s")
	}
	if block, _ := g.pass(5 * time.Second); block {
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
	if block, _ := g.pass(time.Second); !block {
		t.Fatal("a new generation, accepted and not attached, did not get the block: the wait of the old generation still holds it back")
	}
	if block, _ := g.pass(captureAttachWait + time.Second); block {
		t.Fatal("the new generation was never attached and kept the block past its 30 s")
	}
}
