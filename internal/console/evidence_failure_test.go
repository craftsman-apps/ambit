package console

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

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
	kube := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if cm, ok := obj.(*corev1.ConfigMap); ok && cm.Labels[keyEventLabel] == "true" {
				creates++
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
	if creates != 2 {
		t.Errorf("history writes %d, want 2 (one retry)", creates)
	}
	if h := e.history(t); len(h) != 1 || h[0].Result != "started" {
		t.Fatalf("history after retry %+v", h)
	}
	creates, fails = 0, 2
	ev.Result = "failed"
	if err := e.cat.recordExport(t.Context(), "admin@example.com", ev); err == nil {
		t.Fatal("two failed writes returned no error")
	}
	if creates != 2 {
		t.Errorf("history writes %d, want 2", creates)
	}
	if h := e.history(t); len(h) != 1 || h[0].Result != "started" {
		t.Fatalf("history changed after failed writes: %+v", h)
	}
}
