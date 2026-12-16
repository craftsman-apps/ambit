package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// The identity attributes of the chart's access-log base that capture scopes copy.
const captureBase = `targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: ambit }]
frontend:
  accessLog:
    attributes:
      remove: [mcp.error.message]
      add:
        - { name: jwt.email, expression: "has(jwt.email) ? jwt.email : ''" }
        - { name: jwt.groups, expression: "has(jwt.groups) ? jwt.groups : []" }
        - { name: ambit.agent, expression: "has(apiKey.agent) ? apiKey.agent : ''" }
        - { name: ambit.call_id, expression: "has(mcpGuardrails.callId) ? mcpGuardrails.callId : ''" }
        - { name: ambit.router, expression: "metadata.ambit_requested_model" }
    otlp:
      protocol: GRPC
      backendRef: { name: ambit-otel-collector, port: 4317 }
`

// createCaptureBase makes the chart's access-log base and the TLS policy of ambit-capture, accepted by agentgateway.
func createCaptureBase(t *testing.T, ns string) {
	t.Helper()
	base := baseConfigMap(captureBase)
	base.Namespace, base.UID = ns, ""
	if err := envClient.Create(t.Context(), base); err != nil {
		t.Fatal(err)
	}
	createCaptureTLS(t, ns, capture.ReceiverHost("ambit-capture", ns), true)
}

// createCaptureTLS makes the policy of the chart (CA and sni on the Service ambit-capture); accepted says whether agentgateway accepted it.
func createCaptureTLS(t *testing.T, ns, sni string, accepted bool) *unstructured.Unstructured {
	t.Helper()
	spec := map[string]any{"targetRefs": []any{map[string]any{"group": "", "kind": "Service", "name": "ambit-capture"}},
		"backend": map[string]any{"tls": map[string]any{"caCertificateRefs": []any{map[string]any{"kind": "ConfigMap", "name": capture.CAConfigMap, "key": "ca.crt"}},
			"mtlsCertificateRef": []any{map[string]any{"name": capture.ClientSecret}}}}}
	if sni != "" {
		spec["backend"].(map[string]any)["tls"].(map[string]any)["sni"] = sni
	}
	p := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "agentgateway.dev/v1alpha1", "kind": "AgentgatewayPolicy",
		"metadata": map[string]any{"name": capture.TLSPolicy, "namespace": ns}, "spec": spec}}
	if err := envClient.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if accepted {
		acceptCaptureTLS(t, ns)
	}
	return p
}

// acceptCaptureTLS writes agentgateway's verdict on the policy's current generation: accepted and attached.
func acceptCaptureTLS(t *testing.T, ns string) {
	t.Helper()
	o, err := genGet(t.Context(), ns, "AgentgatewayPolicy", capture.TLSPolicy)
	if err != nil {
		t.Fatal(err)
	}
	c := map[string]any{"type": "Accepted", "status": "True", "reason": "Valid", "message": "ok", "observedGeneration": o.GetGeneration(),
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}
	a := map[string]any{"type": "Attached", "status": "True", "reason": "Attached", "message": "ok", "observedGeneration": o.GetGeneration(),
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}
	// What agentgateway writes for a policy on a Service: one entry for each Gateway that refers to the Service.
	var entries []any
	for _, gw := range []string{"ambit", "ambit-public"} {
		entries = append(entries, map[string]any{"controllerName": agentgatewayController,
			"ancestorRef": map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": gw, "namespace": ns}, "conditions": []any{c, a}})
	}
	_ = unstructured.SetNestedSlice(o.Object, entries, "status", "ancestors")
	if err := envClient.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// startWindow stores a window the way the console does: created, then Active by its status.
func startWindow(t *testing.T, ns, name string, scope v1.CaptureScope, start, end time.Time) *v1.CaptureWindow {
	t.Helper()
	spec := captureSpec(scope)
	spec.Start, spec.End = metav1.NewTime(start), metav1.NewTime(end)
	w := &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: spec}
	if err := envClient.Create(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	w.Status.State = v1.CaptureActive
	if err := envClient.Status().Update(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	return w
}

func tracingOf(ctx context.Context, t *testing.T, ns, policy string) map[string]any {
	t.Helper()
	p, err := genGet(ctx, ns, "AgentgatewayPolicy", policy)
	if err != nil {
		t.Fatalf("%s: %v", policy, err)
	}
	tr, _, _ := unstructured.NestedMap(p.Object, "spec", "frontend", "tracing")
	return tr
}

func reconcileCapture(t *testing.T, r *Reconciler) reconcile.Result {
	t.Helper()
	res, err := r.Reconcile(t.Context(), reconcile.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// While a window is in force, both Gateways' access-log policies export its calls to ambit-capture; when it ends, or capture is
// turned off, or the window is stopped, the block is gone from both.
func TestCaptureTracingBlockOnBothPolicies(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-policy"
	namespace(t, ns)
	ctx := t.Context()
	createCaptureBase(t, ns)
	clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		PublicGateway: "ambit-public", Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)

	// No window: no block, no mark.
	reconcileCapture(t, r)
	for _, name := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
		if tr := tracingOf(ctx, t, ns, name); len(tr) != 0 {
			t.Fatalf("%s has a tracing block without a window: %v", name, tr)
		}
	}

	w := startWindow(t, ns, "cw-4411-a7k2", v1.CaptureScope{People: []string{"dev.042@corp.example"}}, start, end)
	res := reconcileCapture(t, r)
	if res.RequeueAfter <= 0 || res.RequeueAfter > 90*time.Minute+2*time.Second {
		t.Errorf("requeue %v: the end of the window is 90 minutes away", res.RequeueAfter)
	}
	for _, name := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
		tr := tracingOf(ctx, t, ns, name)
		if tr["randomSampling"] != "true" || tr["parentNotSampled"] != "true" {
			t.Errorf("%s: sampling %v", name, tr)
		}
		if f, _ := tr["filter"].(string); !strings.Contains(f, `"dev.042@corp.example"`) || !strings.Contains(f, `timestamp("2026-12-07T11:00:00Z")`) {
			t.Errorf("%s: filter %v", name, tr["filter"])
		}
		if b, _ := tr["backendRef"].(map[string]any); b["name"] != "ambit-capture" || b["port"] != int64(4317) {
			t.Errorf("%s: backendRef %v", name, tr["backendRef"])
		}
		p, _ := genGet(ctx, ns, "AgentgatewayPolicy", name)
		if m := attributes(p)[capture.MarkAttr]; !strings.Contains(m, `"cw-4411-a7k2"`) {
			t.Errorf("%s: the in-scope mark is %q", name, m)
		}
	}
	pub, _ := genGet(ctx, ns, "AgentgatewayPolicy", PublicAccessLogPolicy)
	if attributes(pub)["ambit.ingress"] != `"public"` {
		t.Errorf("the public policy lost its own fields: %v", attributes(pub))
	}

	// A second window with another scope joins the filter.
	startWindow(t, ns, "cw-4412-b9z1", v1.CaptureScope{Servers: []string{"github"}}, start, end)
	reconcileCapture(t, r)
	if f, _ := tracingOf(ctx, t, ns, AccessLogPolicy)["filter"].(string); !strings.Contains(f, `mcp.tool.target in ["github"]`) || !strings.Contains(f, ") || (") {
		t.Errorf("two windows: filter %v", f)
	}

	// An admin stops one: only the other stays.
	w.Status.State = v1.CaptureStopped
	if err := envClient.Status().Update(ctx, w); err != nil {
		t.Fatal(err)
	}
	reconcileCapture(t, r)
	if f, _ := tracingOf(ctx, t, ns, PublicAccessLogPolicy)["filter"].(string); strings.Contains(f, "dev.042") || !strings.Contains(f, `"github"`) {
		t.Errorf("after the stop: filter %v", f)
	}

	// The end passes: the block and the mark are gone from both policies.
	clock = end.Add(time.Second)
	res = reconcileCapture(t, r)
	if res.RequeueAfter != 0 && res.RequeueAfter < time.Minute {
		t.Errorf("requeue %v with no window left", res.RequeueAfter)
	}
	for _, name := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
		if tr := tracingOf(ctx, t, ns, name); len(tr) != 0 {
			t.Errorf("%s: the block stayed after the end: %v", name, tr)
		}
		p, _ := genGet(ctx, ns, "AgentgatewayPolicy", name)
		if _, ok := attributes(p)[capture.MarkAttr]; ok {
			t.Errorf("%s: the mark stayed after the end", name)
		}
	}
}

// capture.enabled false: windows are never read, and a block written before is removed at once.
func TestCaptureOffRemovesTheBlock(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-off"
	namespace(t, ns)
	ctx := t.Context()
	createCaptureBase(t, ns)
	clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	startWindow(t, ns, "cw-1", v1.CaptureScope{Groups: []string{"contractors"}}, clock.Add(-time.Hour), clock.Add(time.Hour))
	reconcileCapture(t, r)
	if tr := tracingOf(ctx, t, ns, AccessLogPolicy); tr["filter"] == nil {
		t.Fatal("no block with a window in force")
	}
	r.Capture.Enabled = false // helm upgrade with capture.enabled=false restarts the controller without the flag
	if res := reconcileCapture(t, r); res.RequeueAfter != 0 && res.RequeueAfter < time.Minute {
		t.Errorf("requeue %v with capture off", res.RequeueAfter)
	}
	if tr := tracingOf(ctx, t, ns, AccessLogPolicy); len(tr) != 0 {
		t.Fatalf("the block stayed with capture off: %v", tr)
	}
	p, _ := genGet(ctx, ns, "AgentgatewayPolicy", AccessLogPolicy)
	if _, ok := attributes(p)[capture.MarkAttr]; ok {
		t.Error("the mark stayed with capture off")
	}
}

// A window that has not started has no block yet; the pass asks to run again at its start. A window nobody started (no startedBy)
// and a window with no state are never exported.
func TestCaptureWaitsForStartAndOwner(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-start"
	namespace(t, ns)
	ctx := t.Context()
	createCaptureBase(t, ns)
	clock := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	startWindow(t, ns, "cw-later", v1.CaptureScope{Agents: []string{"release-bot"}}, clock.Add(30*time.Minute), clock.Add(3*time.Hour))
	noOwner := captureSpec(v1.CaptureScope{Agents: []string{"release-bot"}})
	noOwner.StartedBy, noOwner.Start, noOwner.End = "", metav1.NewTime(clock.Add(-time.Hour)), metav1.NewTime(clock.Add(time.Hour))
	nw := &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: "cw-nobody", Namespace: ns}, Spec: noOwner}
	if err := envClient.Create(ctx, nw); err != nil {
		t.Fatal(err)
	}
	nw.Status.State = v1.CaptureActive
	if err := envClient.Status().Update(ctx, nw); err != nil {
		t.Fatal(err)
	}
	stateless := captureSpec(v1.CaptureScope{Agents: []string{"release-bot"}})
	stateless.Start, stateless.End = metav1.NewTime(clock.Add(-time.Hour)), metav1.NewTime(clock.Add(time.Hour))
	if err := envClient.Create(ctx, &v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: "cw-nostate", Namespace: ns}, Spec: stateless}); err != nil {
		t.Fatal(err)
	}
	res := reconcileCapture(t, r)
	if tr := tracingOf(ctx, t, ns, AccessLogPolicy); len(tr) != 0 {
		t.Fatalf("a block before the start, or for a window nobody started: %v", tr)
	}
	if res.RequeueAfter < 29*time.Minute || res.RequeueAfter > 31*time.Minute {
		t.Errorf("requeue %v, want the start in 30 minutes", res.RequeueAfter)
	}
	clock = clock.Add(31 * time.Minute)
	reconcileCapture(t, r)
	if f, _ := tracingOf(ctx, t, ns, AccessLogPolicy)["filter"].(string); !strings.Contains(f, `"release-bot"`) {
		t.Fatalf("no block at the start: %v", f)
	}
}

// A scope that names a model is written with the name clients send; the filter never has the object name.
func TestCaptureModelScopeUsesTheWireName(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-model"
	namespace(t, ns)
	ctx := t.Context()
	createCaptureBase(t, ns)
	if err := envClient.Create(ctx, &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt-mini", Namespace: ns},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1-mini", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}}); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	startWindow(t, ns, "cw-m", v1.CaptureScope{Models: []string{"gpt-mini"}}, clock.Add(-time.Hour), clock.Add(time.Hour))
	reconcileCapture(t, r)
	if f, _ := tracingOf(ctx, t, ns, AccessLogPolicy)["filter"].(string); !strings.Contains(f, `llm.requestModel in ["gpt-4.1-mini"]`) {
		t.Fatalf("filter %v", f)
	}
	_ = corev1.ConfigMap{}
}

// A stop, an end or capture turned off must reach the gateway even while an unrelated change waits (urgent() runs before the steps of a
// change and on every poll of the gate); it must not wait for the step "access log".
func TestCaptureStopDoesNotWaitForTheRules(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-urgent"
	namespace(t, ns)
	ctx := t.Context()
	createCaptureBase(t, ns)
	clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	w := startWindow(t, ns, "cw-u", v1.CaptureScope{People: []string{"a@corp.example"}}, clock.Add(-time.Hour), clock.Add(time.Hour))
	reconcileCapture(t, r)
	if tracingOf(ctx, t, ns, AccessLogPolicy)["filter"] == nil {
		t.Fatal("no block with a window in force")
	}
	w.Status.State = v1.CaptureStopped
	if err := envClient.Status().Update(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := r.urgent(ctx); err != nil {
		t.Fatal(err)
	}
	if tr := tracingOf(ctx, t, ns, AccessLogPolicy); len(tr) != 0 {
		t.Fatalf("the stop waited for the next pass: %v", tr)
	}
	// And a window started meanwhile is added by the same route.
	startWindow(t, ns, "cw-v", v1.CaptureScope{Groups: []string{"eng"}}, clock.Add(-time.Hour), clock.Add(time.Hour))
	if err := r.urgent(ctx); err != nil {
		t.Fatal(err)
	}
	if tracingOf(ctx, t, ns, AccessLogPolicy)["filter"] == nil {
		t.Fatal("a new window was not added by urgent")
	}
	// Capture turned off while the controller runs is a restart; its first pass has no block. Reading failures never hold the policy back.
	r.Capture.Enabled = false
	reconcileCapture(t, r)
	if tr := tracingOf(ctx, t, ns, AccessLogPolicy); len(tr) != 0 {
		t.Fatalf("block with capture off: %v", tr)
	}
}

// F4 of the security review: the capture wait must not replace an immediate restart. controller-runtime ignores Requeue when RequeueAfter
// is set, so the restart of #430 ("a removal must not wait") would wait for the next capture event.
func TestCaptureRequeueKeepsTheImmediateRestart(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	r := &Reconciler{Now: func() time.Time { return now }}
	r.captureNext = now.Add(time.Hour)
	if got := r.withCaptureRequeue(reconcile.Result{Requeue: true}); !got.Requeue || got.RequeueAfter != 0 {
		t.Fatalf("an immediate restart was changed: %+v", got)
	}
	got := r.withCaptureRequeue(reconcile.Result{})
	if got.Requeue || got.RequeueAfter != time.Hour+50*time.Millisecond {
		t.Fatalf("the wait for the next capture event is missing: %+v", got)
	}
	// A shorter wait that the pass asked for stays.
	if got := r.withCaptureRequeue(reconcile.Result{RequeueAfter: time.Minute}); got.RequeueAfter != time.Minute {
		t.Fatalf("%+v", got)
	}
	r.captureNext = time.Time{}
	if got := r.withCaptureRequeue(reconcile.Result{}); got != (reconcile.Result{}) {
		t.Fatalf("%+v", got)
	}
}

// Review F1: the content is unmasked on the hop to ambit-capture. The tracing block is written only while the TLS policy exists, names the
// CA and the host name, and agentgateway accepted its current generation; otherwise no block is written (so nothing leaves the gateway) and
// the gauge says why capture is not working. Deleting or editing the policy removes the block again.
func TestCaptureTracingBlockNeedsTheTLSPolicy(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-tls"
	namespace(t, ns)
	ctx := t.Context()
	base := baseConfigMap(captureBase)
	base.Namespace, base.UID = ns, ""
	if err := envClient.Create(ctx, base); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		PublicGateway: "ambit-public", Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	startWindow(t, ns, "cw-tls-a1", v1.CaptureScope{People: []string{"dev.042@corp.example"}}, clock.Add(-30*time.Minute), clock.Add(time.Hour))
	hasBlock := func() bool {
		t.Helper()
		reconcileCapture(t, r)
		a, b := len(tracingOf(ctx, t, ns, AccessLogPolicy)) != 0, len(tracingOf(ctx, t, ns, PublicAccessLogPolicy)) != 0
		if a != b {
			t.Fatalf("the two policies differ: %v %v", a, b)
		}
		return a
	}
	gauge := func() float64 { return testutil.ToFloat64(captureTLSReady) }

	if hasBlock() || gauge() != 0 {
		t.Fatal("a block was written with no TLS policy")
	}
	p := createCaptureTLS(t, ns, capture.ReceiverHost("ambit-capture", ns), false)
	if hasBlock() || gauge() != 0 {
		t.Fatal("a block was written for a policy agentgateway has not accepted")
	}
	acceptCaptureTLS(t, ns)
	if !hasBlock() || gauge() != 1 {
		t.Fatal("no block with an accepted policy")
	}
	// An edit raises the generation: the old verdict does not count for the new text.
	cur, _ := genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedField(cur.Object, "other.example", "spec", "backend", "tls", "sni")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	if hasBlock() {
		t.Fatal("the block stayed after the policy was edited and not accepted again")
	}
	acceptCaptureTLS(t, ns)
	if hasBlock() {
		t.Fatal("a block with another host name as sni, although agentgateway accepted the policy")
	}
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedField(cur.Object, capture.ReceiverHost("ambit-capture", ns), "spec", "backend", "tls", "sni")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	if hasBlock() {
		t.Fatal("the block came back before agentgateway accepted the repaired policy")
	}
	acceptCaptureTLS(t, ns)
	if !hasBlock() {
		t.Fatal("no block after the repaired policy was accepted")
	}
	// A policy that skips the check, or that covers one port only, is not the chart's policy.
	for _, tc := range []struct {
		path []string
		set  any
	}{{[]string{"spec", "backend", "tls", "insecureSkipVerify"}, "Hostname"}} {
		cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
		_ = unstructured.SetNestedField(cur.Object, tc.set, tc.path...)
		if err := envClient.Update(ctx, cur); err != nil {
			t.Fatal(err)
		}
		acceptCaptureTLS(t, ns)
		if hasBlock() {
			t.Fatalf("a block with %v set", tc.path)
		}
		cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
		unstructured.RemoveNestedField(cur.Object, tc.path...)
		if err := envClient.Update(ctx, cur); err != nil {
			t.Fatal(err)
		}
		acceptCaptureTLS(t, ns)
	}
	// Another CA than the one the console made for ambit-capture.
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	good, _, _ := unstructured.NestedSlice(cur.Object, "spec", "backend", "tls", "caCertificateRefs")
	_ = unstructured.SetNestedSlice(cur.Object, []any{map[string]any{"kind": "ConfigMap", "name": "some-other-ca", "key": "ca.crt"}}, "spec", "backend", "tls", "caCertificateRefs")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	acceptCaptureTLS(t, ns)
	if hasBlock() {
		t.Fatal("a block with another CA")
	}
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedSlice(cur.Object, good, "spec", "backend", "tls", "caCertificateRefs")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	acceptCaptureTLS(t, ns)
	// A policy without the client certificate (#905): the receiver would refuse every connection, so the window is not "capturing" and the
	// reason names the Secret. The Secret of another name is no better.
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	goodMTLS, _, _ := unstructured.NestedSlice(cur.Object, "spec", "backend", "tls", "mtlsCertificateRef")
	for name, set := range map[string][]any{"none": nil, "another Secret": {map[string]any{"name": "some-other-client"}}} { // the CRD allows one item
		cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
		if set == nil {
			unstructured.RemoveNestedField(cur.Object, "spec", "backend", "tls", "mtlsCertificateRef")
		} else {
			_ = unstructured.SetNestedSlice(cur.Object, set, "spec", "backend", "tls", "mtlsCertificateRef")
		}
		if err := envClient.Update(ctx, cur); err != nil {
			t.Fatal(err)
		}
		acceptCaptureTLS(t, ns)
		if hasBlock() || gauge() != 0 {
			t.Fatalf("a block with a policy whose client certificate is: %s", name)
		}
		if why := r.captureReport.NotCapturing["cw-tls-a1"]; !strings.Contains(why, capture.ClientSecret) {
			t.Errorf("%s: the reason does not name the Secret: %q", name, why)
		}
	}
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedSlice(cur.Object, goodMTLS, "spec", "backend", "tls", "mtlsCertificateRef")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	acceptCaptureTLS(t, ns)
	if !hasBlock() {
		t.Fatal("no block after the client certificate was named again")
	}
	// A policy without sni would check the certificate against the pod address.
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	unstructured.RemoveNestedField(cur.Object, "spec", "backend", "tls", "sni")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	acceptCaptureTLS(t, ns)
	if hasBlock() {
		t.Fatal("a block with a policy that has no sni")
	}
	// Repaired, then deleted: the block is removed.
	cur, _ = genGet(ctx, ns, "AgentgatewayPolicy", capture.TLSPolicy)
	_ = unstructured.SetNestedField(cur.Object, capture.ReceiverHost("ambit-capture", ns), "spec", "backend", "tls", "sni")
	if err := envClient.Update(ctx, cur); err != nil {
		t.Fatal(err)
	}
	acceptCaptureTLS(t, ns)
	if !hasBlock() {
		t.Fatal("no block with a repaired policy")
	}
	if err := envClient.Delete(ctx, p); err != nil {
		t.Fatal(err)
	}
	if hasBlock() || gauge() != 0 {
		t.Fatal("the block stayed after the policy was deleted")
	}
}

// Review F3: a controller that restarted (or restarts with capture.enabled false) does not know what the policies were written with. The
// urgent path removes a block written before the restart at once, also while another change waits at the gate (the rules in force are
// then not the ones the controller would write, so only the block and the mark go).
func TestCaptureRestartRemovesTheOldBlock(t *testing.T) {
	needEnv(t)
	for name, known := range map[string]bool{"same rules": true, "other rules wait at the gate": false} {
		t.Run(name, func(t *testing.T) {
			ns := "ambit-capture-restart-" + strings.ReplaceAll(name, " ", "-")
			namespace(t, ns)
			ctx := t.Context()
			createCaptureBase(t, ns)
			clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
			cfg := CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}
			r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, PublicGateway: "ambit-public",
				Now: func() time.Time { return clock }, Capture: cfg}
			startWindow(t, ns, "cw-1", v1.CaptureScope{Groups: []string{"contractors"}}, clock.Add(-time.Hour), clock.Add(time.Hour))
			reconcileCapture(t, r)
			if len(tracingOf(ctx, t, ns, AccessLogPolicy)) == 0 {
				t.Fatal("no block before the restart")
			}
			restarted := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, PublicGateway: "ambit-public",
				Now: func() time.Time { return clock }, Capture: CaptureConfig{Enabled: false}}
			restarted.accessLog = &logState{mode: "enforce", rulesVersion: "old", listsKnown: known, captureFP: captureFPUnknown}
			if err := restarted.urgent(ctx); err != nil {
				t.Fatal(err)
			}
			for _, pol := range []string{AccessLogPolicy, PublicAccessLogPolicy} {
				if tr := tracingOf(ctx, t, ns, pol); len(tr) != 0 {
					t.Errorf("%s: the block stayed after the restart: %v", pol, tr)
				}
				p, _ := genGet(ctx, ns, "AgentgatewayPolicy", pol)
				if _, ok := attributes(p)[capture.MarkAttr]; ok {
					t.Errorf("%s: the mark stayed after the restart", pol)
				}
				if _, ok := attributes(p)["ambit.accessMode"]; !ok {
					t.Errorf("%s: the rest of the policy was lost", pol)
				}
			}
		})
	}
}

// #928 (1): when another Model gets the wire name of a Model in a window, the narrower filter (without that window) is written before the step that
// writes the gateway's Models, also in a pass that is not a change of the rules (a Model whose name is edited keeps its access rules).
func TestCaptureFilterIsNarrowedBeforeTheModelsAreWritten(t *testing.T) {
	needEnv(t)
	ns := "ambit-capture-order"
	namespace(t, ns)
	ctx := t.Context()
	createCaptureBase(t, ns)
	mk := func(name, wire string) {
		t.Helper()
		if err := envClient.Create(ctx, &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec: v1.ModelSpec{Provider: "OpenAI", Model: wire, CredentialsRef: &v1.SecretRef{Name: "ambit-llm-k"}}}); err != nil {
			t.Fatal(err)
		}
	}
	mk("gpt-mini", "gpt-4.1-mini")
	mk("gpt-copy", "gpt-4.1-copy")
	clock := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return clock },
		Capture: CaptureConfig{Enabled: true, Service: "ambit-capture", Port: 4317, MaxActive: 10, MaxItemBytes: 262144}}
	startWindow(t, ns, "cw-o", v1.CaptureScope{Models: []string{"gpt-mini"}}, clock.Add(-time.Hour), clock.Add(time.Hour))
	reconcileCapture(t, r)
	if f, _ := tracingOf(ctx, t, ns, AccessLogPolicy)["filter"].(string); !strings.Contains(f, `"gpt-4.1-mini"`) {
		t.Fatalf("the window is not in the filter: %v", f)
	}
	// An admin edits the wire name of the other Model to the same name: the next pass would write that Model to the gateway.
	var m v1.Model
	if err := envClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "gpt-copy"}, &m); err != nil {
		t.Fatal(err)
	}
	m.Spec.Model = "gpt-4.1-mini"
	if err := envClient.Update(ctx, &m); err != nil {
		t.Fatal(err)
	}
	var atTheModelsStep map[string]any
	steps := []step{{"authorization", func() ([]gated, error) {
		atTheModelsStep = tracingOf(ctx, t, ns, AccessLogPolicy) // what the gateway is told at the moment the Models would be written
		return nil, nil
	}}}
	if _, _, err := r.runSteps(ctx, steps, false, pending{}); err != nil {
		t.Fatal(err)
	}
	if len(atTheModelsStep) != 0 {
		t.Fatalf("the Models are written while the filter still has the window: %v", atTheModelsStep)
	}
}
