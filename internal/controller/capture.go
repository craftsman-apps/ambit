package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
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

// captureBlock is what the access-log policies get while a window is in force.
type captureBlock struct {
	tracing map[string]any
	mark    map[string]any // the access-log attribute ambit.capture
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
	var base corev1.ConfigMap
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: AccessLogBase}, &base); err != nil {
		return
	}
	p, err := accessLogPolicy(&base, "", "", nil)
	if err != nil {
		return
	}
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	cb, err := r.captureBlockFor(ctx, add)
	if err != nil {
		// The windows or the TLS policy cannot be read: a block that may no longer be allowed does not stay (the next pass writes it
		// again when it is).
		log.FromContext(ctx).Error(err, "capture: the tracing block is removed until the windows and the TLS policy can be read")
		if r.dropCaptureBlock(ctx) {
			r.accessLog.captureFP = ""
		}
		return
	}
	if cb.fingerprint() == r.accessLog.captureFP {
		return
	}
	if r.accessLog.captureFP == captureFPUnknown && !r.accessLog.listsKnown {
		// Restored while other rules wait at the gate: writing the whole policy now would pair the rules in force with the fields of the
		// new ones. Only what must not stay is removed; the steps of that change write the rest.
		if cb == nil && r.dropCaptureBlock(ctx) {
			r.accessLog.captureFP = ""
		}
		return
	}
	if _, err := r.writeAccessLog(ctx, r.accessLog.mode, r.accessLog.rulesVersion, r.accessLog.fields); err != nil {
		log.FromContext(ctx).Error(err, "the capture windows changed and the access-log policy could not be written; the next pass tries again")
	}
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
// identity expressions are the ones the audit record uses.
func (r *Reconciler) captureBlockFor(ctx context.Context, add []any) (*captureBlock, error) {
	if !r.Capture.Enabled {
		return nil, nil
	}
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
	for name, why := range rendered.Skipped { // never silent: the calls of this window are not captured
		log.FromContext(ctx).Info("a capture window is not in the gateway's filter; its calls are not captured", "window", name, "why", why)
	}
	if len(rendered.Included) == 0 {
		return nil, nil
	}
	// Fail closed: the content is unmasked on this hop. Without the TLS policy the gateway would send it in clear text.
	why, err := r.captureTLSProblem(ctx)
	if err != nil {
		return nil, err
	}
	if why != "" {
		captureTLSReady.Set(0)
		log.FromContext(ctx).Info("capture windows are in force but no tracing block is written, so nothing is captured: "+why, "policy", capture.TLSPolicy)
		return nil, nil
	}
	captureTLSReady.Set(1)
	return &captureBlock{
		tracing: capture.Tracing(rendered, id, r.Capture.Service, r.Capture.Port, r.Capture.MaxItemBytes),
		mark:    map[string]any{"name": capture.MarkAttr, "expression": rendered.Window},
	}, nil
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
	add, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	return unstructured.SetNestedSlice(p.Object, append(slices.Clone(add), cb.mark), "spec", "frontend", "accessLog", "attributes", "add")
}

// Reconcile runs a pass and then asks to be called again when the next capture window starts or ends: the gateway applies the
// times itself, so this only adds the tracing block at the start of a window and removes it after the end.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	r.captureNext = time.Time{}
	res, err := r.reconcileAll(ctx, req)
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
func (r *Reconciler) captureTLSProblem(ctx context.Context) (string, error) {
	p := &unstructured.Unstructured{}
	p.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"})
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: capture.TLSPolicy}, p); err != nil {
		if apierrors.IsNotFound(err) {
			return "the policy " + capture.TLSPolicy + " is missing", nil
		}
		return "", fmt.Errorf("read the TLS policy of ambit-capture: %w", err)
	}
	refs, _, _ := unstructured.NestedSlice(p.Object, "spec", "targetRefs")
	onService := false
	for _, ref := range refs {
		// A sectionName would limit the policy to one port of the Service.
		if m, _ := ref.(map[string]any); m["kind"] == "Service" && m["name"] == r.Capture.Service && m["sectionName"] == nil {
			onService = true
		}
	}
	sni, _, _ := unstructured.NestedString(p.Object, "spec", "backend", "tls", "sni")
	cas, _, _ := unstructured.NestedSlice(p.Object, "spec", "backend", "tls", "caCertificateRefs")
	_, skipsVerify, _ := unstructured.NestedFieldNoCopy(p.Object, "spec", "backend", "tls", "insecureSkipVerify")
	switch {
	case skipsVerify:
		return "the policy " + capture.TLSPolicy + " sets insecureSkipVerify, so the certificate would not be checked", nil
	case !onService:
		return "the policy " + capture.TLSPolicy + " does not target the Service " + r.Capture.Service, nil
	case sni != capture.ReceiverHost(r.Capture.Service, r.Namespace):
		return "the policy " + capture.TLSPolicy + " does not name the host name of ambit-capture as sni (the certificate would not be checked against it)", nil
	case !onlyCA(cas):
		return "the policy " + capture.TLSPolicy + " does not name the CA of ambit-capture (the ConfigMap " + capture.CAConfigMap + ") alone", nil
	}
	entries, _, _ := unstructured.NestedSlice(p.Object, "status", "ancestors")
	for _, e := range entries {
		em, _ := e.(map[string]any)
		if em["controllerName"] != agentgatewayController {
			continue
		}
		conds, _ := em["conditions"].([]any)
		if att := findCond(conds, "Attached"); att != nil && att["status"] == "False" { // accepted, but it applies to nothing
			continue
		}
		if c := findCond(conds, "Accepted"); c != nil && c["status"] == "True" && c["reason"] == "Valid" && observed(c) >= p.GetGeneration() {
			return "", nil
		}
	}
	return "agentgateway has not accepted the policy " + capture.TLSPolicy + " at its current generation", nil
}

// onlyCA says whether the references are exactly the CA of ambit-capture.
func onlyCA(refs []any) bool {
	if len(refs) != 1 {
		return false
	}
	m, _ := refs[0].(map[string]any)
	return (m["kind"] == "ConfigMap" || m["kind"] == nil) && m["name"] == capture.CAConfigMap // kind defaults to ConfigMap
}
