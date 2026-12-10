package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// captureBlock is what the access-log policies get while a window is in force.
type captureBlock struct {
	tracing map[string]any
	mark    map[string]any // the access-log attribute ambit.capture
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
	if !r.captureNext.IsZero() {
		if d := max(r.captureNext.Sub(r.now()), 0) + time.Second; res.RequeueAfter == 0 || d < res.RequeueAfter {
			res.RequeueAfter = d
		}
	}
	return res, err
}
