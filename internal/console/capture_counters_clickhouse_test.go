package console

import (
	"context"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Loss counting and window counters on a real ClickHouse (skipped unless AMBIT_TEST_CLICKHOUSE_ADDR is set): an audit record with the
// in-scope mark and no span in the capture table is lost; one with a span is not; a call out of scope (no mark) is not counted; a call
// younger than the grace time is not counted yet. A window at its byte limit is stopped.
func TestCaptureCountersOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "capture_counters_test")
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{capture.CaptureTable, capture.AuditTable} {
		a.DB.ExecContext(ctx, "TRUNCATE TABLE "+tbl)
	}
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	w := v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: "cw-1", Namespace: "ns"}, Spec: v1.CaptureWindowSpec{Scope: v1.CaptureScope{People: []string{"a@b.co"}},
		Start: metav1.NewTime(t0), End: metav1.NewTime(t0.Add(time.Hour)), Retention: metav1.Duration{Duration: 168 * time.Hour}, StartedBy: "admin@x.co"}, Status: v1.CaptureWindowStatus{State: v1.CaptureActive}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&w).WithStatusSubresource(&w).Build()
	now := t0.Add(30 * time.Minute)
	wins := &CaptureWindows{Client: c, Namespace: "ns", Now: func() time.Time { return now }}

	mark := func(span string) map[string]string {
		m := map[string]string{"protocol": "llm", "ambit.capture": "cw-1"}
		if span != "" {
			m["span.id"] = span
		}
		return m
	}
	insertLog(t, a, t0.Add(time.Minute), mark("aaaaaaaaaaaaaaaa"))                           // arrived
	insertLog(t, a, t0.Add(2*time.Minute), mark("bbbbbbbbbbbbbbbb"))                         // lost: never arrived
	insertLog(t, a, t0.Add(3*time.Minute), mark(""))                                         // lost: no span ID at all
	insertLog(t, a, t0.Add(4*time.Minute), map[string]string{"span.id": "cccccccccccccccc"}) // out of scope: no mark
	insertLog(t, a, now.Add(-30*time.Second), mark("dddddddddddddddd"))                      // younger than the grace time
	// MCP: the requests that set up a session have the mark and no content, so they are not lost; a tool call that never arrived is.
	mcp := func(method, span string) map[string]string {
		return map[string]string{"protocol": "mcp", "mcp.method.name": method, "ambit.capture": "cw-1", "span.id": span}
	}
	insertLog(t, a, t0.Add(5*time.Minute), mcp("initialize", "eeeeeeeeeeeeeeee"))                // not lost: no content to store
	insertLog(t, a, t0.Add(5*time.Minute), mcp("notifications/initialized", "ffffffffffffffff")) // not lost
	insertLog(t, a, t0.Add(5*time.Minute), mcp("tools/list", "0000000000000001"))                // not lost
	insertLog(t, a, t0.Add(6*time.Minute), mcp("tools/call", "0000000000000002"))                // lost: never arrived
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, 'cw-1', unhex('0102030405060708090a0b0c0d0e0f10'), 'aaaaaaaaaaaaaaaa', 'answer', ?, now() + 3600)", t0.Add(time.Minute), "0123456789"); err != nil {
		t.Fatal(err)
	}

	// A row with no sealed bytes (a reference, "no key") counts its fixed cost too.
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, note, sealed, expires_at) VALUES (?, 'cw-1', unhex('0102030405060708090a0b0c0d0e0f10'), 'aaaaaaaaaaaaaaaa', 'prompt', 'no key', '', now() + 3600)", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	cc := &CaptureCounters{DB: a.DB, Windows: wins, MaxBytes: 1000, Grace: 2 * time.Minute}
	if err := cc.Once(ctx); err != nil {
		t.Fatal(err)
	}
	var got v1.CaptureWindow
	_ = c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "cw-1"}, &got)
	if got.Status.Captured.Calls != 1 || got.Status.Captured.Bytes != 10+2*capture.RowCost || got.Status.Captured.People != 1 {
		t.Fatalf("counts = %+v", got.Status.Captured)
	}
	if lost := gaugeValue(t, mCaptureLost, "cw-1"); lost != 3 {
		t.Fatalf("lost = %v, want 3 (an LLM call and a tool call that never arrived, one record with no span ID; no MCP setup request)", lost)
	}
	if got.Status.State != v1.CaptureActive {
		t.Fatalf("state = %s", got.Status.State)
	}

	// At the byte limit the window is stopped, with the reason.
	cc.MaxBytes = 10
	if err := cc.Once(ctx); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "cw-1"}, &got)
	if got.Status.State != v1.CaptureStopped || got.Status.Stopped.By != "ambit-console" || got.Status.Stopped.Why == "" {
		t.Fatalf("status = %+v", got.Status)
	}
}

func gaugeValue(t *testing.T, g *prometheus.GaugeVec, label string) float64 {
	t.Helper()
	m := &dto.Metric{}
	if err := g.WithLabelValues(label).Write(m); err != nil {
		t.Fatal(err)
	}
	return m.GetGauge().GetValue()
}
