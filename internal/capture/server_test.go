package capture

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

type memSink struct {
	mu   sync.Mutex
	rows []Row
	err  error
}

func (m *memSink) Insert(_ context.Context, rows []Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.rows = append(m.rows, rows...)
	return nil
}
func (m *memSink) got() []Row { m.mu.Lock(); defer m.mu.Unlock(); return append([]Row(nil), m.rows...) }

func str(k, v string) *commonv1.KeyValue {
	return &commonv1.KeyValue{Key: k, Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: v}}}
}

func span(id byte, start time.Time, attrs ...*commonv1.KeyValue) *tracev1.Span {
	sid, _ := hex.DecodeString("00000000000000" + string("0123456789abcdef"[id>>4]) + string("0123456789abcdef"[id&15]))
	return &tracev1.Span{SpanId: sid, StartTimeUnixNano: uint64(start.UnixNano()), Attributes: attrs}
}

func export(spans ...*tracev1.Span) *collectortrace.ExportTraceServiceRequest {
	return &collectortrace.ExportTraceServiceRequest{ResourceSpans: []*tracev1.ResourceSpans{{ScopeSpans: []*tracev1.ScopeSpans{{Spans: spans}}}}}
}

type rig struct {
	srv    *Server
	sink   *memSink
	client collectortrace.TraceServiceClient
	addr   string
	keys   fakeKeys
	cancel context.CancelFunc
}

func newRig(t *testing.T, ws ...v1.CaptureWindow) *rig { return newRigLimits(t, Limits{}, ws...) }

// newRigLimits starts the receiver with the given limits (the zero value: the default of the chart).
func newRigLimits(t *testing.T, limits Limits, ws ...v1.CaptureWindow) *rig {
	t.Helper()
	p, keys := newProc(t, "w1")
	sink := &memSink{}
	if limits == (Limits{}) { // the budgets of the default, with room for the many exports that tests send one after the other
		limits = LimitsFor(DefaultMemoryLimitMiB)
		limits.MaxExports = 16
	}
	srv := &Server{Windows: fakeWindows{ws: ws}, Processor: p, Sink: sink, Metrics: NewMetrics(prometheus.NewRegistry()), Now: func() time.Time { return t0 }, Limits: limits}
	ctx, cancel := context.WithCancel(context.Background())
	srv.Start(ctx)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := srv.GRPC(nil)
	go g.Serve(lis)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(128<<20)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); g.Stop(); srv.Close(); cancel() })
	return &rig{srv, sink, collectortrace.NewTraceServiceClient(conn), lis.Addr().String(), keys, cancel}
}

func (r *rig) waitRows(t *testing.T, n int) []Row {
	t.Helper()
	for i := 0; i < 300; i++ {
		if got := r.sink.got(); len(got) >= n {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("rows = %d, want %d", len(r.sink.got()), n)
	return nil
}

func (r *rig) dropped(reason string) float64 {
	return testutil.ToFloat64(r.srv.Metrics.Dropped.WithLabelValues(reason))
}

var inScope = []*commonv1.KeyValue{str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, `"hello user01@acme.com"`)}

func TestServerStoresInScopeAndDropsTheRest(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	in := t0.Add(time.Second)
	_, err := r.client.Export(context.Background(), export(
		span(1, in, inScope...),
		span(2, in, str(WindowAttr, "w1"), str(AttrEmail, "user02@acme.com"), str(AttrCompletion, `"not theirs"`)),
		span(3, in, str(WindowAttr, "w9"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, `"unknown window"`)),
		span(4, t0.Add(time.Minute), inScope...),
		span(5, in, str(AttrEmail, "user01@acme.com")),
	))
	if err != nil {
		t.Fatal(err)
	}
	rows := r.waitRows(t, 1)
	if len(rows) != 1 || rows[0].StepID != "0000000000000001" || rows[0].Window != "w1" {
		t.Fatalf("rows = %+v", rows)
	}
	if got := open(t, r.keys, rows[0]); got != `"hello <EMAIL>"` {
		t.Fatalf("stored %q", got)
	}
	if r.dropped(OutsideWindow) != 2 || r.dropped(UnknownWindow) != 2 {
		t.Fatalf("dropped: outside %v, unknown %v", r.dropped(OutsideWindow), r.dropped(UnknownWindow))
	}
}

func TestServerWritesFailWithoutSlowingTheGateway(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	r.sink.err = errors.New("clickhouse: connection refused")
	start := time.Now()
	if _, err := r.client.Export(context.Background(), export(span(1, t0.Add(time.Second), inScope...))); err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("the export waited for ClickHouse")
	}
	for i := 0; i < 300 && testutil.ToFloat64(r.srv.Metrics.WriteErrors.WithLabelValues()) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if testutil.ToFloat64(r.srv.Metrics.WriteErrors.WithLabelValues()) == 0 {
		t.Fatal("the failed write was not counted")
	}
}

func TestServerStopsAtTheByteLimit(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	r.srv.MaxBytesPerWindow = 1000
	r.srv.Stored = func(string) int64 { return 1000 }
	r.client.Export(context.Background(), export(span(1, t0.Add(time.Second), inScope...)))
	for i := 0; i < 100 && testutil.ToFloat64(r.srv.Metrics.NotStored.WithLabelValues("size limit")) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if testutil.ToFloat64(r.srv.Metrics.NotStored.WithLabelValues("size limit")) != 1 || len(r.sink.got()) != 0 {
		t.Fatal("a full window kept writing")
	}
}

// #839: a row counts its sealed bytes and RowCost. With a limit of one row and a byte over, the second call is stored (the window holds
// L + RowCost) and the third is not (it holds twice that). The console counts the same way (TestRowCostIsOneConstantOf32).
func TestServerCountsARowAtItsSealedBytesAndRowCost(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	written := func(n int64) {
		t.Helper()
		for i := 0; i < 300; i++ {
			r.srv.mu.Lock()
			got := r.srv.written["w1"]
			r.srv.mu.Unlock()
			if got == n {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("the receiver counts %d bytes, want %d", r.srv.written["w1"], n)
	}
	send := func(id byte) {
		t.Helper()
		if _, err := r.client.Export(context.Background(), export(span(id, t0.Add(time.Second), inScope...))); err != nil {
			t.Fatal(err)
		}
	}
	send(1)
	l := int64(len(r.waitRows(t, 1)[0].Sealed))
	written(l + RowCost)
	r.srv.MaxBytesPerWindow = l + RowCost + 1
	send(2)
	r.waitRows(t, 2)
	written(2 * (l + RowCost))
	send(3)
	for i := 0; i < 100 && testutil.ToFloat64(r.srv.Metrics.NotStored.WithLabelValues("size limit")) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if testutil.ToFloat64(r.srv.Metrics.NotStored.WithLabelValues("size limit")) != 1 || len(r.sink.got()) != 2 {
		t.Fatalf("the window did not stop after two rows: %d rows", len(r.sink.got()))
	}
}

func TestServerAccepts64MiBAndRefusesMore(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	big := `"` + strings.Repeat("x", 200*1024) + `"`
	var spans []*tracev1.Span
	for i := 0; i < 300; i++ { // about 60 MiB in one export
		spans = append(spans, span(byte(i%250+1), t0.Add(time.Second), str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, big)))
	}
	if _, err := r.client.Export(context.Background(), export(spans...)); err != nil {
		t.Fatalf("a 60 MiB export was refused: %v", err)
	}
	for i := 0; i < 600 && r.srv.inflight.Load() != 0; i++ { // the first export is done with: a receiver that is still busy refuses before it reads
		time.Sleep(50 * time.Millisecond)
	}
	for i := 0; i < 300; i++ {
		spans = append(spans, span(1, t0, str(AttrCompletion, big)))
	}
	if _, err := r.client.Export(context.Background(), export(spans...)); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("a 120 MiB export: %v", err)
	}
}

// Close takes what was accepted to the end: no export is lost at a shutdown.
func TestServerCloseWritesWhatWasAccepted(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	for i := 1; i <= 20; i++ {
		if _, err := r.client.Export(context.Background(), export(span(byte(i), t0.Add(time.Second), inScope...))); err != nil {
			t.Fatal(err)
		}
	}
	r.srv.Close()
	if got := len(r.sink.got()); got != 20 {
		t.Fatalf("rows after Close = %d, want 20", got)
	}
	if _, err := r.client.Export(context.Background(), export(span(1, t0.Add(time.Second), inScope...))); status.Code(err) != codes.Unavailable {
		t.Fatalf("an export after Close: %v", err)
	}
}

// Rows wait up to a second in the writer's batch. Before the insert the receiver asks again: a window that ended, was stopped or was
// deleted since, and a person who was erased since, store nothing (a late write after expiry is refused; erasure sticks).
func TestWriteFenceDropsRowsOfClosedWindowsAndErasedPeople(t *testing.T) {
	_, keys := newProc(t, "w1", "w2", "w3")
	erased := SubjectHash(keys.salt, "gone@acme.com")
	keys.erased = map[string]bool{erased: true} // the erasure came after the rows were made
	p := &Processor{Keys: keys}
	srv := &Server{Windows: fakeWindows{ws: []v1.CaptureWindow{mwindow("w1", v1.CaptureScope{}), mwindow("w3", v1.CaptureScope{})}}, Processor: p,
		Metrics: NewMetrics(prometheus.NewRegistry())}
	batch := []Row{
		{Window: "w1", SubjectHash: SubjectHash(keys.salt, "user01@acme.com"), StepID: "a"}, // kept
		{Window: "w2", SubjectHash: SubjectHash(keys.salt, "user01@acme.com"), StepID: "b"}, // the window is not Active any more
		{Window: "w1", SubjectHash: erased, StepID: "c"},                                    // the person was erased
		{Window: "w3", SubjectHash: SubjectHash(keys.salt, "user02@acme.com"), StepID: "d"}, // kept
	}
	got := srv.fence(batch)
	if len(got) != 2 || got[0].StepID != "a" || got[1].StepID != "d" {
		t.Fatalf("kept %+v", got)
	}
	if srv.dropped(UnknownWindow) != 1 || srv.dropped(Erased) != 1 {
		t.Fatalf("unknown %v, erased %v", srv.dropped(UnknownWindow), srv.dropped(Erased))
	}
}

func (s *Server) dropped(reason string) float64 {
	return testutil.ToFloat64(s.Metrics.Dropped.WithLabelValues(reason))
}

// Review requirement 2: the receiver finds the gateway's content span by its own attributes. A client that sends `traceparent ... -01`
// gives the span a parent, and an unsampled-looking or parentless rule would lose or wrongly keep it.
func TestServerDoesNotLookAtTheParentSpan(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	withParent := span(1, t0.Add(time.Second), inScope...)
	withParent.ParentSpanId = []byte{1, 2, 3, 4, 5, 6, 7, 8}
	withParent.TraceId = []byte{9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9}
	// A span with no window attribute is not a capture span, whatever its parent says.
	noMark := span(2, t0.Add(time.Second), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, `"not marked"`))
	if _, err := r.client.Export(context.Background(), export(withParent, noMark)); err != nil {
		t.Fatal(err)
	}
	rows := r.waitRows(t, 1)
	if len(rows) != 1 || rows[0].StepID != "0000000000000001" {
		t.Fatalf("rows = %+v", rows)
	}
}
