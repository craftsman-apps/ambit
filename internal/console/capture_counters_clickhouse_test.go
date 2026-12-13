package console

import (
	"context"
	"fmt"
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
	// MCP: a request of a method that stores nothing has the mark and no content, so it is not lost; a tool call that never arrived is, and
	// so is a record with another method name or with none (only the methods that store nothing are left out).
	n := 0
	mcp := func(method string) map[string]string {
		n++
		return map[string]string{"protocol": "mcp", "mcp.method.name": method, "ambit.capture": "cw-1", "span.id": fmt.Sprintf("%016x", 0x100+n)}
	}
	for _, m := range []string{"initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "resources/list",
		"resources/templates/list", "resources/read", "prompts/list", "prompts/get", "completion/complete", "logging/setLevel"} {
		insertLog(t, a, t0.Add(5*time.Minute), mcp(m)) // not lost: no content to store
	}
	insertLog(t, a, t0.Add(6*time.Minute), mcp("tools/call")) // lost: never arrived
	insertLog(t, a, t0.Add(6*time.Minute), mcp(""))           // lost: no method name
	insertLog(t, a, t0.Add(6*time.Minute), mcp("tasks/get"))  // lost: a method that is not known to store nothing
	// An erased person: their rows were deleted and nothing of them is stored again, so their calls are not lost. Another person's call is.
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-1"); err != nil {
		t.Fatal(err)
	}
	gone, err := keys.SubjectHash(ctx, "gone@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.MarkErased(ctx, gone); err != nil {
		t.Fatal(err)
	}
	for i, email := range []string{"Gone@Corp.example", "gone@corp.example", "other@corp.example"} {
		m := mark(fmt.Sprintf("%016x", 0x900+i))
		m["jwt.email"] = email
		insertLog(t, a, t0.Add(7*time.Minute), m) // the two of the erased person are not lost; the third is
	}
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, 'cw-1', unhex('0102030405060708090a0b0c0d0e0f10'), 'aaaaaaaaaaaaaaaa', 'answer', ?, now() + 3600)", t0.Add(time.Minute), "0123456789"); err != nil {
		t.Fatal(err)
	}

	// A row with no sealed bytes (a reference, "no key") counts its fixed cost too.
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, note, sealed, expires_at) VALUES (?, 'cw-1', unhex('0102030405060708090a0b0c0d0e0f10'), 'aaaaaaaaaaaaaaaa', 'prompt', 'no key', '', now() + 3600)", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	cc := &CaptureCounters{DB: a.DB, Windows: wins, Keys: keys, MaxBytes: 1000, Grace: 2 * time.Minute}
	if err := cc.Once(ctx); err != nil {
		t.Fatal(err)
	}
	var got v1.CaptureWindow
	_ = c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "cw-1"}, &got)
	if got.Status.Captured.Calls != 1 || got.Status.Captured.Bytes != 10+2*capture.RowCost || got.Status.Captured.People != 1 {
		t.Fatalf("counts = %+v", got.Status.Captured)
	}
	if lost := gaugeValue(t, mCaptureLost, "cw-1"); lost != 6 {
		t.Fatalf("lost = %v, want 6 (an LLM call, a tool call, an MCP record with no method name and one with another method that never arrived, one record with no span ID, and a call of a person who was not erased; no MCP request that stores nothing, no call of an erased person)", lost)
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
