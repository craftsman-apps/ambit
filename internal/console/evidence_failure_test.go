package console

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// failingWriter answers every write over failAfter with an error, as a response connection that the client closed.
type failingWriter struct {
	*httptest.ResponseRecorder
	written   int
	failAfter int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.written+len(p) > w.failAfter {
		return 0, errors.New("write: broken pipe")
	}
	w.written += len(p)
	return w.ResponseRecorder.Write(p)
}

// A failure while writing the ZIP (the client went away) ends the history row as failed, with its reason, not started.
func TestAuditExportWriteFailureRecordsFailed(t *testing.T) {
	e := newEvidenceFixture(t, goodCH(100))
	q, _ := url.ParseQuery("from=2026-10-01&to=2026-10-01")
	job, err := e.cat.prepareAuditExport(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	fw := &failingWriter{ResponseRecorder: httptest.NewRecorder(), failAfter: 512}
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler {
				t.Errorf("streamExport panicked with %v, want http.ErrAbortHandler to close the connection", r)
			}
		}()
		e.cat.streamExport(t.Context(), fw, Session{Email: "admin@example.com"}, job)
	}()
	h := e.history(t)
	if len(h) != 2 || h[0].Result != "started" || h[1].Result != "failed" || !strings.Contains(h[1].Reason, "broken pipe") {
		t.Fatalf("history %+v", h)
	}
}

// flushErrorWriter accepts every write and fails the final flush, as a connection that broke after the bytes were
// buffered. Wrapped in the console's statusWriter middleware, the error must reach streamExport.
type flushErrorWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (w *flushErrorWriter) FlushError() error { return w.err }

func TestAuditExportFlushFailureRecordsFailed(t *testing.T) {
	e := newEvidenceFixture(t, goodCH(5))
	q, _ := url.ParseQuery("from=2026-10-01&to=2026-10-01")
	job, err := e.cat.prepareAuditExport(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	sw := &statusWriter{ResponseWriter: &flushErrorWriter{ResponseRecorder: httptest.NewRecorder(), err: errors.New("flush: connection reset")}}
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler {
				t.Errorf("streamExport panicked with %v, want http.ErrAbortHandler", r)
			}
		}()
		e.cat.streamExport(t.Context(), sw, Session{Email: "admin@example.com"}, job)
	}()
	h := e.history(t)
	if len(h) != 2 || h[0].Result != "started" || h[1].Result != "failed" || !strings.Contains(h[1].Reason, "flush: connection reset") {
		t.Fatalf("history %+v", h)
	}
}

// A context that ends after the ZIP was written is checked before the history says complete.
func TestAuditExportCanceledAtTheEndRecordsFailed(t *testing.T) {
	e := newEvidenceFixture(t, goodCH(0))
	// No files: the export only writes the manifest, so no query sees the cancelled context before the final check.
	job := &exportJob{export: "audit", parameters: map[string]string{}, sources: map[string]any{}, queries: map[string]string{},
		filename: "ambit-audit-x.zip", period: "2026-10-01"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler {
				t.Errorf("streamExport panicked with %v, want http.ErrAbortHandler", r)
			}
		}()
		e.cat.streamExport(ctx, httptest.NewRecorder(), Session{Email: "admin@example.com"}, job)
	}()
	h := e.history(t)
	if len(h) != 2 || h[0].Result != "started" || h[1].Result != "failed" || h[1].Reason != "the client closed the connection" {
		t.Fatalf("history %+v", h)
	}
}

// recordExport retries a failed history write once; when both writes fail it returns the error (and logs it), so a
// caller knows the history may still show the export as started.
func TestRecordExportRetriesOnceAndReturnsError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	_ = clientgoscheme.AddToScheme(scheme)
	fails, creates := 0, 0
	var names []string
	kube := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Labels[keyEventLabel] == "true" {
				creates++
				names = append(names, cm.Name)
				if fails > 0 {
					fails--
					return errors.New("apiserver unavailable")
				}
			}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	e := newEvidenceFixture(t, nil)
	e.kube, e.cat.Keys.Client = kube, kube
	ev := exportEvent{ID: "abc", Export: "audit", Period: "2026-10-01", Result: "started"}
	fails = 1
	if err := e.cat.recordExport(t.Context(), "admin@example.com", ev); err != nil {
		t.Fatalf("one failed write, then a success: %v", err)
	}
	if creates != 2 || names[0] != names[1] {
		t.Errorf("history writes %d, names %v; want 2 writes with the same name", creates, names)
	}
	if h := e.history(t); len(h) != 1 || h[0].Result != "started" {
		t.Fatalf("history after retry %+v", h)
	}
	creates, fails = 0, 2
	names = nil
	ev.Result = "failed"
	if err := e.cat.recordExport(t.Context(), "admin@example.com", ev); err == nil {
		t.Fatal("two failed writes returned no error")
	}
	if creates != 2 || len(names) != 2 || names[0] != names[1] {
		t.Errorf("history writes %d, names %v; want 2 writes with the same name", creates, names)
	}
	if h := e.history(t); len(h) != 1 || h[0].Result != "started" {
		t.Fatalf("history changed after failed writes: %+v", h)
	}
}

// A retry after a lost reply uses the same event name: AlreadyExists counts as success, so the history has one row.
func TestRecordExportRetryIsIdempotentAfterLostReply(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	_ = clientgoscheme.AddToScheme(scheme)
	var names []string
	first := true
	kube := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Labels[keyEventLabel] == "true" {
				names = append(names, cm.Name)
				if first {
					first = false
					if err := c.Create(ctx, obj, opts...); err != nil {
						return err
					}
					return errors.New("connection reset after commit")
				}
			}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	e := newEvidenceFixture(t, nil)
	e.kube, e.cat.Keys.Client = kube, kube
	ev := exportEvent{ID: "abc", Export: "audit", Period: "2026-10-01", Result: "failed", Reason: "client closed the connection"}
	if err := e.cat.recordExport(t.Context(), "admin@example.com", ev); err != nil {
		t.Fatalf("a retry after a committed write must count as success: %v", err)
	}
	if len(names) != 2 || names[0] != names[1] {
		t.Errorf("writes %v, want the same event name twice", names)
	}
	if h := e.history(t); len(h) != 1 || h[0].Result != "failed" || h[0].Reason != "client closed the connection" {
		t.Fatalf("history %+v, want one failed row", h)
	}
}

// A stalled Kubernetes API is bounded by the per-attempt deadline: the export finishes and releases its slot.
func TestExportSlotReleasedWhenHistoryWriteStalls(t *testing.T) {
	old := exportHistoryWriteTimeout
	exportHistoryWriteTimeout = 20 * time.Millisecond
	t.Cleanup(func() { exportHistoryWriteTimeout = old })
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	_ = clientgoscheme.AddToScheme(scheme)
	stalled := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Labels[keyEventLabel] == "true" {
				<-ctx.Done()
				return ctx.Err()
			}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	e := newEvidenceFixture(t, goodCH(1))
	e.cat.Keys.Client = stalled
	e.cat.Evidence.MaxRows = 1000
	t0 := time.Now()
	resp, body, err := e.get(t, t.Context(), "/api/evidence/audit.zip?from=2026-10-01&to=2026-10-01", e.admin)
	took := time.Since(t0)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte("PK")) {
		t.Fatalf("export with stalled history writes: %v %v (%d bytes)", resp.StatusCode, err, len(body))
	}
	if took > 3*time.Second {
		t.Errorf("export took %v with a stalled history write; the deadline did not bound it", took)
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if !e.cat.Evidence.running.Load() {
			break
		}
	}
	if e.cat.Evidence.running.Load() {
		t.Error("the export slot stayed held after the history write timed out")
	}
	if h := e.history(t); len(h) != 0 {
		t.Errorf("history has %d events after stalled writes, want none: %+v", len(h), h)
	}
}
