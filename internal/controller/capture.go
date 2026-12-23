package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// CaptureConfig is capture.* of the chart. Enabled false (the default): no window is read, and no tracing block is written.
// The controller only reads windows (the console writes them and their status) and writes the access-log policies.
type CaptureConfig struct {
	Enabled bool
	// Service is ambit-capture's Service (the tracing block's backendRef); Port its OTLP port.
	Service string
	Port    int64
	// MaxActive is capture.maxActiveWindows; MaxItemBytes is capture.maxItemBytes.
	MaxActive, MaxItemBytes int
}

var (
	captureInForce = promauto.With(metrics.Registry).NewGauge(prometheus.GaugeOpts{Name: "ambit_capture_windows_in_force",
		Help: "Capture windows in the gateway's tracing filter now."})
	captureSkipped = promauto.With(metrics.Registry).NewGauge(prometheus.GaugeOpts{Name: "ambit_capture_windows_not_applied",
		Help: "Active capture windows that are not in the gateway's tracing filter (too many, too long, or a scope that cannot be written). Their calls are not captured."})
)

// captureTLSReady starts at 1 (init below): 0 means a window is in force and the block was held back, never "not computed yet".
var captureTLSReady = promauto.With(metrics.Registry).NewGauge(prometheus.GaugeOpts{Name: "ambit_capture_tls_policy_ready",
	Help: "1 when the AgentgatewayPolicy that gives the hop to ambit-capture its TLS check exists and agentgateway accepted it, or no window needs it; 0 when a window is in force and the tracing block is NOT written because it is not (nothing is captured)."})

func init() { captureTLSReady.Set(1) }

var captureErrors = promauto.With(metrics.Registry).NewCounter(prometheus.CounterOpts{Name: "ambit_capture_policy_errors_total",
	Help: "Times the capture windows could not be read when the access-log policy was written. The policy is then written without the tracing block (nothing is captured), and the next pass tries again."})

// captureFPUnknown is the fingerprint of a restored state: no block is known to be the one in force, so no fingerprint equals it.
const captureFPUnknown = "?"

// captureAttachWait is how long agentgateway has, after the probe block is written, to report the TLS policy of ambit-capture as attached.
// agentgateway attaches a policy that targets a Service only when something refers to the Service, and the tracing block is that
// reference: the policy is Accepted before the block exists and Attached only after it. So a probe block (filter false: no span, no
// content) is written on Accepted, the real block only on Attached, and the probe is taken away again when Attached does not follow.
// Without the TLS policy the gateway would send an export in clear text, and the request leaves before the receiver refuses it.
const captureAttachWait = 30 * time.Second

// captureAttachBackoff is how long the block stays away after an attach check failed for the failures-th time in a row: 30 s, 1 min,
// 2 min, 4 min, then 5 min at most. The controller tries again after it, so it does not give up for ever and does not flip the block
// on and off at every pass.
func captureAttachBackoff(failures int) time.Duration {
	return min(captureAttachWait<<min(max(failures-1, 0), 4), 5*time.Minute) // the shift is capped: a long run of failures must not overflow it
}

// captureAttachState is the check of one generation of the TLS policy.
type captureAttachState struct {
	gen      int64     // the generation of the policy the state is about; another generation starts the check again
	since    time.Time // when the block was written for this check (zero: not running)
	failures int       // checks in a row that ended without Attached
	retryAt  time.Time // until then the block is held back after a failed check (zero: not held back)
}

// check is the state as ambit-capture-state keeps it (nil: no check is running and none is held back).
func (s captureAttachState) check() *capture.AttachCheck {
	if s.since.IsZero() && s.retryAt.IsZero() && s.failures == 0 {
		return nil
	}
	return &capture.AttachCheck{Generation: s.gen, Since: s.since, Failures: s.failures, RetryAt: s.retryAt}
}

// captureAttachLimit is the longest hold the controller accepts from a stored state: its own backoff never goes beyond it.
const captureAttachLimit = 5 * time.Minute

// captureWaiting is the reason the state gives while the probe block is in the gateway and agentgateway has not attached the policy yet.
const captureWaiting = "Waiting for agentgateway to attach the TLS policy of ambit-capture; nothing is captured until it has."

// captureApplying is the reason while the controller does not write the policies yet (it restarted while a change of rules waits at the
// gate): nothing is written, so nothing is captured.
const captureApplying = "The controller has restarted and a change of rules is still being applied; the window captures when that is done."

// captureUnreadable is the reason when the windows or the TLS policy cannot be read.
const captureUnreadable = "The capture windows or the TLS policy of ambit-capture could not be read; the block is removed until they can."

// captureAttachLate is the reason after the check failed.
func captureAttachLate(retryAt time.Time) string {
	return "agentgateway did not attach the TLS policy of ambit-capture in time; the controller tries again at " + retryAt.UTC().Format(time.RFC3339) + "."
}

// captureBlock is what the access-log policies get while a window is in force.
type captureBlock struct {
	tracing map[string]any
	mark    map[string]any // the access-log attribute ambit.capture (nil for a probe)
	probe   bool           // only refers to the Service, exports nothing: written until agentgateway has attached the TLS policy
}

// fingerprint identifies what a block says; "" for no block.
func (b *captureBlock) fingerprint() string {
	if b == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprint(b.tracing["filter"], b.mark["expression"], b.tracing["attributes"])))
	return hex.EncodeToString(sum[:8])
}

// captureSync rewrites the access-log policies when the windows in force are not the ones they were written with. It runs in urgent():
// a stop of a window, the end of one, or capture turned off must never wait behind an unrelated change that agentgateway
// has not accepted yet (the step "access log" comes after the authorization step of such a change).
//
// It runs also with capture off: a controller that restarted does not know what the policies were written with (captureFPUnknown), so
// its first sync writes them again, and a tracing block written before the restart (or before capture.enabled went false) is removed
// at once, not at the next pass of the steps.
func (r *Reconciler) captureSync(ctx context.Context) {
	if r.accessLog == nil {
		return
	}
	cb, ok, err := r.captureBlockNow(ctx, r.accessLog.listsKnown)
	if !ok {
		return
	}
	if err != nil {
		// The windows or the TLS policy cannot be read: a block that may no longer be allowed does not stay (the next pass writes it
		// again when it is).
		log.FromContext(ctx).Error(err, "capture: the tracing block is removed until the windows and the TLS policy can be read")
		r.removeCaptureBlock(ctx)
		r.publishBlockRemoved(ctx, captureUnreadable)
		r.captureRetry()
		return
	}
	if cb.fingerprint() == r.accessLog.captureFP {
		r.publishCaptureState(ctx)
		return
	}
	if !r.accessLog.listsKnown {
		// Restored while other rules wait at the gate: writing the whole policy now would pair the rules in force with the fields of the
		// new ones. Only what must not stay is removed; the steps of that change write the rest. The guard depends on this state, not on
		// the fingerprint: a dropped block sets the fingerprint to "", and the next pass must not write the policy then (#861).
		if cb == nil || cb.probe { // a probe is not the block that may stay
			r.removeCaptureBlock(ctx)
		}
		r.publishCaptureState(ctx)
		return
	}
	if err := r.rewriteAccessLog(ctx); err != nil {
		log.FromContext(ctx).Error(err, "the capture windows changed and the access-log policy could not be written; the next pass tries again")
		r.captureRetry()
	}
}

// captureBlockNow is captureBlockFor with the base access-log policy read first. ok is false when the base cannot be read (nothing to
// compare with: no answer). writes says whether this pass writes the policy: see captureBlockFor.
func (r *Reconciler) captureBlockNow(ctx context.Context, writes bool) (cb *captureBlock, ok bool, err error) {
	var base corev1.ConfigMap
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: AccessLogBase}, &base); err != nil {
		return nil, false, nil
	}
	p, err := accessLogPolicy(&base, "", "", nil)
	if err != nil {
		return nil, false, nil
	}
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	cb, err = r.captureBlockFor(ctx, add, writes)
	return cb, true, err
}

// dropCaptureBlock removes the tracing block and the mark from the live access-log policies and says whether none is left.
func (r *Reconciler) dropCaptureBlock(ctx context.Context) bool {
	names := []string{AccessLogPolicy}
	if r.PublicGateway != "" {
		names = append(names, PublicAccessLogPolicy)
	}
	clean := true
	for _, name := range names {
		cur := &unstructured.Unstructured{}
		cur.SetGroupVersionKind(AgentgatewayPolicyGVK)
		if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, cur); err != nil {
			clean = clean && apierrors.IsNotFound(err)
			continue
		}
		orig := cur.DeepCopy()
		unstructured.RemoveNestedField(cur.Object, "spec", "frontend", "tracing")
		add, _, _ := unstructured.NestedSlice(cur.Object, "spec", "frontend", "accessLog", "attributes", "add")
		kept := slices.DeleteFunc(slices.Clone(add), func(a any) bool { m, _ := a.(map[string]any); return m["name"] == capture.MarkAttr })
		if len(kept) != len(add) {
			_ = unstructured.SetNestedSlice(cur.Object, kept, "spec", "frontend", "accessLog", "attributes", "add")
		}
		if reflect.DeepEqual(orig.Object, cur.Object) {
			continue
		}
		if err := r.Patch(ctx, cur, client.MergeFromWithOptions(orig, client.MergeFromWithOptimisticLock{})); err != nil {
			log.FromContext(ctx).Error(err, "the capture tracing block could not be removed from the access-log policy; the next pass tries again", "policy", name)
			clean = false
		}
	}
	return clean
}

// captureBlockFor reads the windows and returns the tracing block for the policies (nil: none in force, or capture off). The next
// time the set changes by itself (a start or an end) is kept in r.captureNext. add is the access-log attributes of a policy: the
// identity expressions are the ones the audit record uses. writes says whether the caller writes the policy now: a caller that does not
// (a restored state with rules waiting at the gate) gets the block it would write, and the state and the gauge say that nothing is
// captured yet.
func (r *Reconciler) captureBlockFor(ctx context.Context, add []any, writes bool) (*captureBlock, error) {
	if !r.Capture.Enabled {
		return nil, nil
	}
	r.captureReport = nil // set again by every path that knows the windows; a failed read publishes nothing. The caller publishes it
	// after the policies are written, so the state never says "capturing" for a block that is not in the gateway.
	var list v1.CaptureWindowList
	if err := r.Live.List(ctx, &list, client.InNamespace(r.Namespace)); err != nil {
		return nil, fmt.Errorf("read capture windows: %w", err)
	}
	now := r.now()
	if next, ok := capture.Next(list.Items, now); ok && (r.captureNext.IsZero() || next.Before(r.captureNext)) {
		r.captureNext = next
	}
	var active []v1.CaptureWindow
	for i := range list.Items {
		if capture.InForce(&list.Items[i], now) {
			active = append(active, list.Items[i])
		}
	}
	if len(active) == 0 {
		captureInForce.Set(0)
		captureSkipped.Set(0)
		captureTLSReady.Set(1)
		r.captureAttach = captureAttachState{}
		r.captureLogged = nil
		r.captureHeldLogged = ""
		r.captureReport = &capture.State{}
		return nil, nil
	}
	id, err := capture.IdentityFromAccessLog(add)
	if err != nil {
		return nil, err
	}
	var models v1.ModelList
	if err := r.Live.List(ctx, &models, client.InNamespace(r.Namespace)); err != nil {
		return nil, fmt.Errorf("read models for capture scopes: %w", err)
	}
	wire := map[string]string{}
	for _, m := range models.Items {
		wire[m.Name] = m.Spec.Model
	}
	rendered := capture.Render(active, id, wire, r.Capture.MaxActive)
	captureInForce.Set(float64(len(rendered.Included)))
	captureSkipped.Set(float64(len(rendered.Skipped)))
	r.logSkippedWindows(ctx, rendered.Skipped)
	report := &capture.State{NotCapturing: map[string]string{}}
	for name, why := range rendered.Skipped {
		report.NotCapturing[name] = "The window is not in the gateway's filter: " + why
	}
	held := func(why string) {
		for _, name := range rendered.Included {
			report.NotCapturing[name] = why
		}
		report.Attach = r.captureAttach.check()
		r.captureReport = report
	}
	if len(rendered.Included) == 0 {
		r.captureAttach = captureAttachState{} // nothing to attach for: no check, no hold
		r.captureHeldLogged = ""
		r.captureReport = report
		return nil, nil
	}
	// Fail closed: the content is unmasked on this hop. Without the TLS policy the gateway sends an export in clear text (the receiver takes
	// TLS only and refuses it, but the request is on the network by then). So the policy must exist, say what the chart's policy says and
	// be Accepted, and the real block is written only when it is also Attached. Attached comes only after something refers to the
	// Service: until then a probe block does that and exports nothing.
	why, attached, gen, err := r.captureTLSProblem(ctx)
	if err != nil {
		return nil, err
	}
	if why != "" {
		captureTLSReady.Set(0)
		r.captureAttach = captureAttachState{}
		if r.captureHeldLogged != why { // once per change, like the skipped windows
			log.FromContext(ctx).Info("capture windows are in force but no tracing block is written, so nothing is captured: "+why, "policy", capture.TLSPolicy)
			r.captureHeldLogged = why
		}
		held("The hop to the receiver of the content is not protected yet: " + why + ".")
		return nil, nil
	}
	r.captureHeldLogged = ""
	if attached {
		r.captureAttach = captureAttachState{gen: gen}
	} else {
		captureTLSReady.Set(0) // nothing is captured until the policy is attached, so this is "not ready" and the alert can fire
		if !writes {           // no probe is written now, so the wait for its attachment does not run either
			held(captureApplying)
			return &captureBlock{tracing: capture.ProbeTracing(r.Capture.Service, r.Capture.Port), probe: true}, nil
		}
		if why := r.captureAttachWait(ctx, gen); why != "" {
			held(why)
			return nil, nil
		}
		held(captureWaiting)
		return &captureBlock{tracing: capture.ProbeTracing(r.Capture.Service, r.Capture.Port), probe: true}, nil
	}
	block := &captureBlock{
		tracing: capture.Tracing(rendered, id, r.Capture.Service, r.Capture.Port, r.Capture.MaxItemBytes),
		mark:    map[string]any{"name": capture.MarkAttr, "expression": rendered.Window},
	}
	if !writes {
		// Conservative: a block from before the restart may still be in the gateway and capture, but this process has not written the policy
		// and cannot say that it is the block of these windows. The state says "not capturing" until the steps of the change have run (#861).
		captureTLSReady.Set(0)
		held(captureApplying)
		return block, nil
	}
	captureTLSReady.Set(1)
	report.Capturing = rendered.Included
	report.Attach = r.captureAttach.check()
	r.captureReport = report
	return block, nil
}

// logSkippedWindows says, once per change, which windows in force are not in the gateway's filter (never silent: their calls are not
// captured). The same window with the same reason is not said again on every pass (#869); a window that is in the filter again, or a new
// reason, is a change.
func (r *Reconciler) logSkippedWindows(ctx context.Context, skipped map[string]string) {
	for name, why := range skipped {
		if r.captureLogged[name] == why {
			continue
		}
		log.FromContext(ctx).Info("a capture window is not in the gateway's filter; its calls are not captured", "window", name, "why", why)
	}
	r.captureLogged = maps.Clone(skipped)
}

// captureNotWritten corrects the state when the real block was computed but a policy could not be written: the state said "capturing"
// before the write, and a failed write leaves a gateway without the block (or with only one of the two).
func (r *Reconciler) captureNotWritten(ctx context.Context, cb *captureBlock) {
	rep := r.captureReport
	if cb != nil && cb.probe {
		r.publishCaptureState(ctx) // the wait for the attachment runs for the Gateway that has the probe: it is kept
		return
	}
	if cb == nil || rep == nil || len(rep.Capturing) == 0 {
		return
	}
	captureTLSReady.Set(0)
	next := *rep
	next.NotCapturing = maps.Clone(rep.NotCapturing)
	if next.NotCapturing == nil {
		next.NotCapturing = map[string]string{}
	}
	for _, name := range rep.Capturing {
		next.NotCapturing[name] = "The access-log policy of the gateway could not be written; the controller tries again."
	}
	next.Capturing = nil
	r.captureReport = &next
	r.publishCaptureState(ctx)
}

// applyCapture puts the tracing block and the in-scope mark into one access-log policy. The block exists only while a window is in
// force: it also makes the gateway send its own traceparent header to every model provider and MCP server of that Gateway.
func applyCapture(p *unstructured.Unstructured, cb *captureBlock) error {
	if cb == nil {
		return nil
	}
	if err := unstructured.SetNestedField(p.Object, cb.tracing, "spec", "frontend", "tracing"); err != nil {
		return err
	}
	if cb.mark == nil {
		return nil
	}
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	return unstructured.SetNestedSlice(p.Object, append(slices.Clone(add), cb.mark), "spec", "frontend", "accessLog", "attributes", "add")
}

// Reconcile runs a pass and then asks to be called again when the next capture window starts or ends: the gateway applies the
// times itself, so this only adds the tracing block at the start of a window and removes it after the end.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	r.captureNext = time.Time{}
	r.captureDeadline(ctx) // before anything that can fail: a pass that stops early must not leave the probe in the gateway
	res, err := r.reconcileAll(ctx, req)
	if err == nil && !res.Requeue { // a pass that ran to its end applied every object that still exists
		r.forgetApplied()
	}
	return r.withCaptureRequeue(res), err
}

// withCaptureRequeue adds the wait for the next capture start or end to a result. A result that asks for an immediate pass (Requeue,
// the restart of #430: "a removal must not wait") is left alone: controller-runtime ignores Requeue when RequeueAfter is set, and the
// immediate pass finds the next capture time again.
func (r *Reconciler) withCaptureRequeue(res reconcile.Result) reconcile.Result {
	if res.Requeue || r.captureNext.IsZero() {
		return res
	}
	if d := max(r.captureNext.Sub(r.now()), 0) + 50*time.Millisecond; res.RequeueAfter == 0 || d < res.RequeueAfter {
		res.RequeueAfter = d
	}
	return res
}

// captureTLSProblem says why the hop to ambit-capture is not protected ("" when it is): the chart's AgentgatewayPolicy on the Service must
// exist, name the CA and the TLS host name, and be accepted by agentgateway at its current generation. A policy that was deleted or
// edited makes the controller remove the block on its next pass (the policies are watched). An error is a failed read, not an answer.
// agentgateway reports the policy on a Service with one entry in status.ancestors for each Gateway that refers to the Service (here: through the
// tracing block of its access-log policy), and with an entry "StatusSummary" (no kind) when a target is not attached. So the policy is
// attached only when it is Accepted=Valid in every entry at the current generation, and each Gateway that gets the block has its own entry
// with Attached=True at that generation: a Gateway that is not in the list has not attached it yet. A missing Attached condition is not
// attached (#858). attached is that answer; gen is the generation it is about.
func (r *Reconciler) captureTLSProblem(ctx context.Context) (why string, attached bool, gen int64, err error) {
	p := &unstructured.Unstructured{}
	p.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"})
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: capture.TLSPolicy}, p); err != nil {
		if apierrors.IsNotFound(err) {
			return "the policy " + capture.TLSPolicy + " is missing", false, 0, nil
		}
		return "", false, 0, fmt.Errorf("read the TLS policy of ambit-capture: %w", err)
	}
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	_, hasSelectors, _ := unstructured.NestedFieldNoCopy(p.Object, "spec", "targetSelectors")
	onService := len(refs) == 1 && !hasSelectors // another target would put its Gateways in the status of this policy
	for _, ref := range refs {
		// A sectionName would limit the policy to one port of the Service.
		if m, _ := ref.(map[string]any); !(m["kind"] == "Service" && m["name"] == r.Capture.Service && m["sectionName"] == nil) {
			onService = false
		}
	}
	sni, _, _ := unstructured.NestedString(p.Object, "spec", "backend", "tls", "sni")
	cas, _, _ := unstructured.NestedSlice(p.Object, "spec", "backend", "tls", "caCertificateRefs")
	mtls, _, _ := unstructured.NestedSlice(p.Object, "spec", "backend", "tls", "mtlsCertificateRef")
	_, skipsVerify, _ := unstructured.NestedFieldNoCopy(p.Object, "spec", "backend", "tls", "insecureSkipVerify")
	switch {
	case skipsVerify:
		return "the policy " + capture.TLSPolicy + " sets insecureSkipVerify, so the certificate would not be checked", false, 0, nil
	case !onService:
		return "the policy " + capture.TLSPolicy + " does not target the Service " + r.Capture.Service + " alone", false, 0, nil
	case sni != capture.ReceiverHost(r.Capture.Service, r.Namespace):
		return "the policy " + capture.TLSPolicy + " does not name the host name of ambit-capture as sni (the certificate would not be checked against it)", false, 0, nil
	case !onlyCA(cas):
		return "the policy " + capture.TLSPolicy + " does not name the CA of ambit-capture (the ConfigMap " + capture.CAConfigMap + ") alone", false, 0, nil
	case !onlyClientCert(mtls):
		return "the policy " + capture.TLSPolicy + " does not name the client certificate of the gateway (backend.tls.mtlsCertificateRef: the Secret " + capture.ClientSecret + ") alone, so ambit-capture would refuse every connection", false, 0, nil
	}
	gen = p.GetGeneration()
	entries, _, _ := unstructured.NestedSlice(p.Object, "status", "ancestors")
	seen, attached := false, true
	gateways := map[string]bool{} // each Gateway that gets the block: has an attached entry
	for _, name := range r.captureGateways() {
		gateways[name] = false
	}
	for _, e := range entries {
		em, _ := e.(map[string]any)
		if em["controllerName"] != agentgatewayController {
			continue
		}
		seen = true
		conds, _ := em["conditions"].([]any)
		if c := findCond(conds, "Accepted"); c == nil || c["status"] != "True" || c["reason"] != "Valid" || observed(c) != gen {
			return "agentgateway has not accepted the policy " + capture.TLSPolicy + " at its current generation", false, gen, nil
		}
		att := findCond(conds, "Attached")
		if att == nil || att["status"] != "True" || observed(att) != gen {
			attached = false
			continue
		}
		if ref, _ := em["ancestorRef"].(map[string]any); isGateway(ref, r.Namespace) {
			name, _ := ref["name"].(string)
			if _, ok := gateways[name]; ok {
				gateways[name] = true
			}
		}
	}
	if !seen {
		return "agentgateway has not accepted the policy " + capture.TLSPolicy + " at its current generation", false, gen, nil
	}
	for _, ok := range gateways {
		attached = attached && ok
	}
	return "", attached, gen, nil
}

// captureGateways are the Gateways whose access-log policies get the block: the private one, and the public one when the front door is on.
func (r *Reconciler) captureGateways() []string {
	gw := "ambit"
	if r.Activation != nil && r.Activation.Gateway != "" {
		gw = r.Activation.Gateway
	}
	if r.PublicGateway != "" {
		return []string{gw, r.PublicGateway}
	}
	return []string{gw}
}

// isGateway says whether an ancestor reference names a Gateway of the namespace (group and kind default to the Gateway API's, the
// namespace to the policy's).
func isGateway(ref map[string]any, namespace string) bool {
	group, _ := ref["group"].(string)
	kind, hasKind := ref["kind"].(string)
	ns, hasNs := ref["namespace"].(string)
	return (group == "" || group == "gateway.networking.k8s.io") && (!hasKind || kind == "Gateway") && (!hasNs || ns == namespace)
}

// captureAttachWait decides, for a policy that is Accepted but not yet Attached, whether the probe block may be written now. It returns
// "" to write the probe, or the reason to hold it back. The probe is written, and agentgateway has captureAttachWait to attach the
// policy; when it does not, the probe is removed and held back for captureAttachBackoff, and the check starts again after that. Another
// generation of the policy starts the check from the beginning. Every pass of the controller asks again; the next time that matters is
// put in captureNext, so no event is needed to see the end of the wait.
func (r *Reconciler) captureAttachWait(ctx context.Context, gen int64) string {
	now := r.now()
	s := &r.captureAttach
	if s.gen != gen {
		*s = captureAttachState{gen: gen}
	}
	r.captureWake(s.retryAt)
	if now.Before(s.retryAt) {
		return captureAttachLate(s.retryAt)
	}
	if s.since.IsZero() {
		s.since, s.retryAt = now, time.Time{}
	}
	if now.Sub(s.since) < captureAttachWait {
		r.captureWake(s.since.Add(captureAttachWait))
		return ""
	}
	s.failures++
	s.retryAt, s.since = now.Add(captureAttachBackoff(s.failures)), time.Time{}
	r.captureWake(s.retryAt)
	log.FromContext(ctx).Info("agentgateway did not attach the policy "+capture.TLSPolicy+" within "+captureAttachWait.String()+" of the tracing block: the block is removed, so nothing is captured, and the controller tries again later",
		"failures", s.failures, "retryAt", s.retryAt.UTC().Format(time.RFC3339))
	return captureAttachLate(s.retryAt)
}

// captureDeadline runs at the start of a pass, before anything that can fail, and keeps a block that must not be there away from the
// gateway when a pass that stops early would leave it (#857, #786): the policy of the receiver is missing, changed or not accepted; or it
// is not attached (for every Gateway) and no probe is running for it, so that only a probe may be in the gateway; or the 30 seconds for
// the attachment are over. A restart does not start the wait again: the check is kept in ambit-capture-state and read back after a restart,
// and the live policy says whether it is still the same generation and still not attached. When the wait is over, the failure is
// counted, the block is removed and the state says so.
func (r *Reconciler) captureDeadline(ctx context.Context) {
	if !r.Capture.Enabled {
		return
	}
	r.restoreCaptureAttach(ctx)
	why, attached, gen, err := r.captureTLSProblem(ctx)
	s := &r.captureAttach
	now := r.now()
	running := gen == s.gen && !s.since.IsZero()
	var reason string
	switch {
	case err != nil:
		reason = captureUnreadable
	case why != "":
		reason = "The hop to the receiver of the content is not protected yet: " + why + "."
	case attached:
		return
	case running && now.Sub(s.since) < captureAttachWait:
		r.captureWake(s.since.Add(captureAttachWait))
		if !r.captureContentBlockLive(ctx) {
			return // only a probe is in the gateway: it exports nothing and may stay
		}
		reason = captureWaiting // a write of the probe failed after the real block was there: the clock does not make it harmless
	case running:
		r.captureAttachWait(ctx, gen) // counts the failure, sets the retry time and the wake-up
		reason = captureAttachLate(r.captureAttach.retryAt)
	default: // not attached, and no probe is running for this generation: a hold, or a real block that lost its attachment
		reason = captureWaiting
		if gen == s.gen && now.Before(s.retryAt) { // a hold that is over is the pass's to end: a wake-up for a past time would loop
			r.captureWake(s.retryAt)
			reason = captureAttachLate(s.retryAt)
		}
	}
	r.removeCaptureBlock(ctx)
	r.publishBlockRemoved(ctx, reason)
}

// removeCaptureBlock takes the block out of the live policies and remembers what is there: no block ("" fingerprint), or, when only one
// policy could be cleaned, a state that no block equals, so that the next sync writes both again.
func (r *Reconciler) removeCaptureBlock(ctx context.Context) bool {
	clean := r.dropCaptureBlock(ctx)
	if r.accessLog != nil {
		r.accessLog.captureFP = map[bool]string{true: "", false: captureFPUnknown}[clean]
	}
	return clean
}

// captureContentBlockLive says whether an access-log policy has a tracing block that can export content (anything but the probe, whose
// filter is false) or the in-scope mark. A read that fails says yes: the block does not stay on a guess.
func (r *Reconciler) captureContentBlockLive(ctx context.Context) bool {
	names := []string{AccessLogPolicy}
	if r.PublicGateway != "" {
		names = append(names, PublicAccessLogPolicy)
	}
	for _, name := range names {
		cur := &unstructured.Unstructured{}
		cur.SetGroupVersionKind(AgentgatewayPolicyGVK)
		if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, cur); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return true
		}
		if tr, _, _ := unstructured.NestedMap(cur.Object, "spec", "frontend", "tracing"); len(tr) != 0 && tr["filter"] != "false" {
			return true
		}
		add, _, _ := unstructured.NestedSlice(cur.Object, "spec", "frontend", "accessLog", "attributes", "add")
		if slices.ContainsFunc(add, func(a any) bool { m, _ := a.(map[string]any); return m["name"] == capture.MarkAttr }) {
			return true
		}
	}
	return false
}

// restoreCaptureAttach reads the check back from ambit-capture-state once per process. The stored state is not trusted beyond the
// controller's own limits: another writer (the chart's admission policy stops it) can not make the wait longer than a check of the
// controller itself would be.
func (r *Reconciler) restoreCaptureAttach(ctx context.Context) {
	if r.captureAttachRestored {
		return
	}
	var cm corev1.ConfigMap
	err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: capture.StateConfigMap}, &cm)
	if err != nil && !apierrors.IsNotFound(err) {
		log.FromContext(ctx).Error(err, "the state of the capture windows could not be read; the next pass tries again")
		r.captureRetry()
		return
	}
	r.captureAttachRestored = true
	if err != nil || !r.captureAttach.since.IsZero() {
		return
	}
	st, err := capture.DecodeState(cm.Data[capture.StateKey])
	if err != nil || st.Attach == nil {
		return
	}
	now, a := r.now(), st.Attach
	r.captureAttach = captureAttachState{gen: a.Generation, failures: min(max(a.Failures, 0), 16)}
	if !a.Since.IsZero() {
		r.captureAttach.since = a.Since
		if a.Since.After(now) {
			r.captureAttach.since = now
		}
	}
	if !a.RetryAt.IsZero() { // a check that runs and a hold are never both: the hold wins
		r.captureAttach.retryAt, r.captureAttach.since = a.RetryAt, time.Time{}
		if limit := now.Add(captureAttachLimit); a.RetryAt.After(limit) {
			r.captureAttach.retryAt = limit
		}
	}
}

// publishBlockRemoved says in ambit-capture-state, without reading the windows (the pass that failed may be the one that cannot), that the
// block was removed: the windows that were capturing, or waiting for the attachment, are not capturing, with the reason, and the check is
// as it is now. The next full pass writes the rest. Nothing is written when the state already says so.
func (r *Reconciler) publishBlockRemoved(ctx context.Context, reason string) {
	var cm corev1.ConfigMap
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: capture.StateConfigMap}, &cm); err != nil {
		return // nothing was published yet: the pass writes it
	}
	st, err := capture.DecodeState(cm.Data[capture.StateKey])
	if err != nil {
		return
	}
	if len(st.Capturing) > 0 || len(st.NotCapturing) > 0 {
		captureTLSReady.Set(0) // a window is in force and its block is not
	}
	before := st
	before.At = time.Time{}
	was, _ := before.Encode()
	st.Attach = r.captureAttach.check()
	if st.NotCapturing == nil {
		st.NotCapturing = map[string]string{}
	}
	for _, name := range st.Capturing {
		st.NotCapturing[name] = reason
	}
	st.Capturing = nil
	for name, why := range st.NotCapturing {
		if why == captureWaiting || strings.HasPrefix(why, "agentgateway did not attach the TLS policy") {
			st.NotCapturing[name] = reason
		}
	}
	now := st
	now.At = time.Time{}
	if is, _ := now.Encode(); is == was {
		return
	}
	st.At = r.now()
	text, err := st.Encode()
	if err != nil {
		return
	}
	cm.Data = map[string]string{capture.StateKey: text}
	if err := r.Update(ctx, &cm); err != nil {
		log.FromContext(ctx).Error(err, "the state of the capture windows could not be written; the next pass tries again")
		r.captureRetry()
	}
}

// captureRetry asks for a pass soon, after a read or write of capture that failed: no event may follow it.
func (r *Reconciler) captureRetry() { r.captureWake(r.now().Add(10 * time.Second)) }

// captureWake asks for a pass at t (zero: none).
func (r *Reconciler) captureWake(t time.Time) {
	if !t.IsZero() && (r.captureNext.IsZero() || t.Before(r.captureNext)) {
		r.captureNext = t
	}
}

// onlyCA says whether the references are exactly the CA of ambit-capture.
func onlyCA(refs []any) bool {
	if len(refs) != 1 {
		return false
	}
	m, _ := refs[0].(map[string]any)
	return (m["kind"] == "ConfigMap" || m["kind"] == nil) && m["name"] == capture.CAConfigMap // kind defaults to ConfigMap
}

// onlyClientCert says that mtlsCertificateRef is the one Secret of the client certificate (kind defaults to Secret).
func onlyClientCert(refs []any) bool {
	if len(refs) != 1 {
		return false
	}
	m, _ := refs[0].(map[string]any)
	// group and kind default to the core group and Secret; a reference of another group is another object
	return (m["kind"] == "Secret" || m["kind"] == "" || m["kind"] == nil) && (m["group"] == "" || m["group"] == nil) && m["name"] == capture.ClientSecret
}

// publishCaptureState writes ambit-capture-state, which says to the console which windows in force are in the gateway's filter and why the
// others are not (an admin sees "not capturing" and the reason on the window, never an Active window that stores nothing). It writes
// only when the content differs from what the ConfigMap holds now, not from what this process wrote last: another writer's change is
// repaired at the next pass (#859). A failed write is logged; the next pass tries again.
func (r *Reconciler) publishCaptureState(ctx context.Context) {
	rep := r.captureReport
	if !r.Capture.Enabled || rep == nil {
		return
	}
	want := *rep
	want.At = time.Time{} // without a time: the same state is the same text
	key, err := want.Encode()
	if err != nil {
		return
	}
	var cm corev1.ConfigMap
	err = r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: capture.StateConfigMap}, &cm)
	if err != nil && !apierrors.IsNotFound(err) {
		log.FromContext(ctx).Error(err, "the state of the capture windows could not be read; the next pass tries again")
		r.captureRetry()
		return
	}
	missing := apierrors.IsNotFound(err)
	if err == nil && len(cm.Data) == 1 {
		if live, derr := capture.DecodeState(cm.Data[capture.StateKey]); derr == nil {
			live.At = time.Time{}
			if liveKey, _ := live.Encode(); liveKey == key {
				return
			}
		}
	}
	next := *rep
	next.At = r.now()
	text, err := next.Encode()
	if err != nil {
		return
	}
	cm.Data = map[string]string{capture.StateKey: text}
	if missing {
		cm.Name, cm.Namespace = capture.StateConfigMap, r.Namespace
		cm.Labels = map[string]string{"app.kubernetes.io/managed-by": accessLogManager}
		err = r.Create(ctx, &cm)
	} else {
		err = r.Update(ctx, &cm)
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "the state of the capture windows could not be written; the next pass tries again")
		r.captureRetry()
	}
}
