package capture

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// The budgets follow capture.memoryLimitMiB: 20 percent of it for texts, 20 percent for rows, a message of at most a sixteenth of it.
func TestLimitsFollowTheMemoryLimit(t *testing.T) {
	for mib, want := range map[int]Limits{
		256:  {Texts: 53687091, Rows: 53687091, MaxMessage: 16 << 20, MaxExports: 2},
		1024: {Texts: 214748364, Rows: 214748364, MaxMessage: 64 << 20, MaxExports: 2},
		2048: {Texts: 429496729, Rows: 429496729, MaxMessage: 64 << 20, MaxExports: 3},
		4096: {Texts: 858993459, Rows: 858993459, MaxMessage: 64 << 20, MaxExports: 6},
		// the schema allows up to 65536: the number of exports read at once stops at 16
		65536: {Texts: 13743895347, Rows: 13743895347, MaxMessage: 64 << 20, MaxExports: 16},
	} {
		if got := LimitsFor(mib); got != want {
			t.Errorf("LimitsFor(%d) = %+v, want %+v", mib, got, want)
		}
	}
	if LimitsFor(0) != LimitsFor(DefaultMemoryLimitMiB) {
		t.Error("no memory limit must give the default of the chart")
	}
	// What the limits may hold at the same time stays inside the limit: texts, rows and the exports that are read (the wire bytes and the decoded copy).
	for _, mib := range []int{256, 512, 1024, 2048, 4096, 65536} {
		l, limit := LimitsFor(mib), int64(mib)<<20
		if held := l.Texts + l.Rows + int64(l.MaxExports)*2*int64(l.MaxMessage); held > limit*8/10 {
			t.Errorf("%d MiB: the budgets add up to %d bytes, more than 80 percent of the limit", mib, held)
		}
	}
}

// The cost of a text counts its decoded tree: an array of numbers is the worst case.
func TestTextCostCountsTheDecodedTree(t *testing.T) {
	numbers := "[" + strings.Repeat("1,", 999) + "1]" // 2001 bytes
	plain := strings.Repeat("x", len(numbers))
	if textCost("") != 0 {
		t.Error("an empty text costs nothing")
	}
	if got := textCost(plain); got != 4*int64(len(plain)) {
		t.Errorf("a plain text costs %d, want 4 times its size", got)
	}
	if got := textCost(numbers); got < 40*int64(len(numbers)) {
		t.Errorf("an array of numbers costs %d bytes for %d, which is too little for the tree it makes", got, len(numbers))
	}
}

// A text whose decoded tree is over the budget is refused before it is masked, also when its bytes are far under the budget. A text of
// exactly the budget is taken, and one byte more is not.
func TestExportRefusesATextThatTheBudgetCannotHold(t *testing.T) {
	masked := atomic.Int64{}
	const strs = 16 + 15 + 2 // the span ID, the email and the window of the calls below count in the cost of a call (#904)
	r := newRigLimits(t, Limits{Texts: callOverhead + strs + 4096, Rows: 1 << 20, MaxMessage: 1 << 20, MaxExports: 4}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	r.srv.Processor.Masker = Both{Personal: masker(func(s string) (string, int, error) { masked.Add(1); return s, 0, nil })}
	in := t0.Add(time.Second)
	send := func(id byte, text string) {
		t.Helper()
		if _, err := r.client.Export(context.Background(), export(span(id, in, str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, text)))); err != nil {
			t.Fatal(err)
		}
	}
	send(1, `"`+strings.Repeat("a", 1022)+`"`) // 1024 bytes: 4096 and the call, exactly the budget
	r.waitRows(t, 1)
	send(2, `"`+strings.Repeat("a", 1023)+`"`)        // one byte more
	numbers := "[" + strings.Repeat("1,", 100) + "1]" // 203 bytes: far under the budget, over it as a tree
	send(3, numbers)
	if r.dropped(TooLarge) != 2 {
		t.Fatalf("too large = %v, want 2", r.dropped(TooLarge))
	}
	time.Sleep(100 * time.Millisecond)
	if n := masked.Load(); n != 1 {
		t.Errorf("the masker ran %d times; a refused text must not be decoded", n)
	}
	if got := len(r.sink.got()); got != 1 {
		t.Errorf("rows = %d, want 1", got)
	}
	if r.dropped("overloaded") != 0 {
		t.Error("a text that is too large is not an overload")
	}
}

// The email, agent, server, model and window strings of a call are held while it waits, so they count in its cost (#904).
func TestCallCostCountsTheIdentityStrings(t *testing.T) {
	short := Call{SpanID: "0000000000000001", Email: "user01@acme.com", Agent: "a", Server: "s", Model: "m", Window: "w1"}
	long := short
	long.Email, long.Agent, long.Server = strings.Repeat("e", 3000)+"@acme.com", strings.Repeat("a", 2000), strings.Repeat("s", 1000)
	long.Model, long.Window = strings.Repeat("m", 500), strings.Repeat("w", 250)
	extra := int64(len(long.Email) + len(long.Agent) + len(long.Server) + len(long.Model) + len(long.Window) - len(short.Email) - len(short.Agent) - len(short.Server) - len(short.Model) - len(short.Window))
	if got := callCost(long) - callCost(short); got < extra {
		t.Errorf("long strings add %d to the cost, want at least %d (their extra length)", got, extra)
	}
}

// A call whose strings alone push it over the budget is refused as too large, before it is masked; the same call with a short email is taken.
func TestExportRefusesACallWhoseStringsAreOverTheBudget(t *testing.T) {
	long := strings.Repeat("e", 4096) + "@acme.com"
	r := newRigLimits(t, Limits{Texts: callOverhead + 2048, Rows: 1 << 20, MaxMessage: 1 << 20, MaxExports: 4},
		mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com", long}}))
	in := t0.Add(time.Second)
	send := func(id byte, email string) {
		t.Helper()
		if _, err := r.client.Export(context.Background(), export(span(id, in, str(WindowAttr, "w1"), str(AttrEmail, email), str(AttrCompletion, `"hi"`)))); err != nil {
			t.Fatal(err)
		}
	}
	send(1, "user01@acme.com")
	r.waitRows(t, 1)
	send(2, long) // the text is 4 bytes: only the email is over the budget
	time.Sleep(100 * time.Millisecond)
	if r.dropped(TooLarge) != 1 || len(r.sink.got()) != 1 {
		t.Errorf("too large = %v, rows = %d, want 1 and 1", r.dropped(TooLarge), len(r.sink.got()))
	}
}

// Nothing to store is not an error and costs nothing: an empty text, and a span with no content.
func TestExportEmptyTextCostsNothing(t *testing.T) {
	r := newRigLimits(t, Limits{Texts: 4096, Rows: 1 << 20, MaxMessage: 1 << 20, MaxExports: 4}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	in := t0.Add(time.Second)
	if _, err := r.client.Export(context.Background(), export(
		span(1, in, str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, "")),
		span(2, in, str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com")),
	)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if r.dropped(TooLarge) != 0 || r.dropped("overloaded") != 0 || r.srv.inflight.Load() != 0 {
		t.Errorf("too large %v, overloaded %v, inflight %d", r.dropped(TooLarge), r.dropped("overloaded"), r.srv.inflight.Load())
	}
}

// Texts that do not fit next to the ones that wait are dropped as overloaded (they could fit later), and the bytes are given back.
func TestExportOverloadGivesTheBytesBack(t *testing.T) {
	r := newRigLimits(t, Limits{Texts: 14000, Rows: 1 << 20, MaxMessage: 1 << 20, MaxExports: 4}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	gate := make(chan struct{}) // the workers wait here until the whole export is admitted
	r.srv.Processor.Masker = Both{Personal: masker(func(s string) (string, int, error) { <-gate; return s, 0, nil })}
	in := t0.Add(time.Second)
	var spans []*tracev1.Span
	for i := 1; i <= 6; i++ { // 6 calls of 2400 + 1024: 4 fit
		spans = append(spans, span(byte(i), in, str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, `"`+strings.Repeat("a", 598)+`"`)))
	}
	if _, err := r.client.Export(context.Background(), export(spans...)); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if r.dropped("overloaded") != 2 {
		t.Fatalf("overloaded = %v, want 2", r.dropped("overloaded"))
	}
	r.waitRows(t, 4)
	time.Sleep(100 * time.Millisecond)
	if r.srv.inflight.Load() != 0 {
		t.Errorf("inflight = %d after all work", r.srv.inflight.Load())
	}
}

// A busy receiver refuses an export before it reads the message: no span is counted as received, and the code is one the gateway retries.
func TestBusyReceiverRefusesBeforeReadingTheMessage(t *testing.T) {
	r := newRigLimits(t, Limits{Texts: 4000, Rows: 4000, MaxMessage: 1 << 20, MaxExports: 4}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	for name, set := range map[string]func(){
		"texts": func() { r.srv.inflight.Store(3001) },
		"rows":  func() { r.srv.pending.Store(3001) },
	} {
		set()
		_, err := r.client.Export(context.Background(), export(span(1, t0.Add(time.Second), inScope...)))
		if status.Code(err) != codes.Unavailable {
			t.Errorf("%s: a busy receiver answered %v", name, err)
		}
		if got := testutil.ToFloat64(r.srv.Metrics.Received.WithLabelValues()); got != 0 {
			t.Errorf("%s: %v spans were read by a busy receiver", name, got)
		}
		r.srv.inflight.Store(0)
		r.srv.pending.Store(0)
	}
	if got := testutil.ToFloat64(r.srv.Metrics.Refused.WithLabelValues("busy")); got != 2 {
		t.Errorf("refused (busy) = %v, want 2", got)
	}
	if _, err := r.client.Export(context.Background(), export(span(1, t0.Add(time.Second), inScope...))); err != nil {
		t.Fatalf("after the queue was empty: %v", err)
	}
}

// Two connections of 8 streams each are 16 exports at once: only as many are read as the memory allows, the rest are refused and
// counted, and a finished export gives its place back.
func TestReceiverReadsOnlyAsManyExportsAsItsMemoryAllows(t *testing.T) {
	srv := &Server{Limits: Limits{Texts: 1 << 20, Rows: 1 << 20, MaxMessage: 1 << 20, MaxExports: 4}, Metrics: NewMetrics(prometheus.NewRegistry())}
	var cancels []context.CancelFunc
	admitted, refused := 0, 0
	for conn := 0; conn < 2; conn++ {
		for stream := 0; stream < 8; stream++ {
			ctx, cancel := context.WithCancel(context.Background())
			cancels = append(cancels, cancel)
			if _, err := srv.tap(ctx, &tap.Info{FullMethodName: collectortrace.TraceService_Export_FullMethodName}); err != nil {
				if status.Code(err) != codes.Unavailable {
					t.Fatalf("refused with %v", err)
				}
				refused++
			} else {
				admitted++
			}
		}
	}
	if admitted != 4 || refused != 12 {
		t.Fatalf("admitted %d, refused %d; want 4 and 12", admitted, refused)
	}
	if got := testutil.ToFloat64(srv.Metrics.Refused.WithLabelValues("too many exports")); got != 12 {
		t.Errorf("refused (too many exports) = %v, want 12", got)
	}
	for _, c := range cancels { // every stream ends
		c()
	}
	for i := 0; i < 100 && srv.exports.Load() != 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := srv.exports.Load(); n != 0 {
		t.Fatalf("%d exports still counted after all streams ended", n)
	}
	if _, err := srv.tap(context.Background(), &tap.Info{FullMethodName: collectortrace.TraceService_Export_FullMethodName}); err != nil {
		t.Errorf("a place was not given back: %v", err)
	}
}

// The same with real connections: 16 small exports at once all pass when the memory allows 16.
func TestSixteenSmallExportsAtOnce(t *testing.T) {
	r := newRigLimits(t, Limits{Texts: 1 << 24, Rows: 1 << 24, MaxMessage: 1 << 20, MaxExports: 16}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 1; i <= 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.client.Export(context.Background(), export(span(byte(i), t0.Add(time.Second), inScope...)))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("export: %v", err)
		}
	}
	r.waitRows(t, 16)
}

// A message over the limit of the receiver is refused by gRPC, before it is decoded.
func TestMessageLimitFollowsTheMemoryLimit(t *testing.T) {
	r := newRigLimits(t, Limits{Texts: 1 << 26, Rows: 1 << 26, MaxMessage: 1 << 20, MaxExports: 4}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	big := `"` + strings.Repeat("x", 2<<20) + `"`
	if _, err := r.client.Export(context.Background(), export(span(1, t0.Add(time.Second), str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, big)))); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("a 2 MiB export with a 1 MiB limit: %v", err)
	}
	if got := testutil.ToFloat64(r.srv.Metrics.Received.WithLabelValues()); got != 0 {
		t.Errorf("received = %v", got)
	}
}

// keysFlag is a key store whose freshness the test sets.
type keysFlag struct {
	fakeKeys
	fresh *atomic.Bool
}

func (k keysFlag) Fresh() bool { return k.fresh.Load() }

// When the last successful read of the public keys is old, nothing is stored and every write is counted; the first read makes it work again.
func TestStaleKeysStoreNothingAndCountEveryWrite(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	fresh := &atomic.Bool{}
	r.srv.Processor.Keys = keysFlag{r.keys, fresh}
	in := t0.Add(time.Second)
	for i := byte(1); i <= 3; i++ {
		if _, err := r.client.Export(context.Background(), export(span(i, in, inScope...))); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 100 && r.dropped(KeysStale) < 3; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if r.dropped(KeysStale) != 3 || len(r.sink.got()) != 0 {
		t.Fatalf("stale keys: dropped %v, rows %d; want 3 and 0", r.dropped(KeysStale), len(r.sink.got()))
	}
	fresh.Store(true)
	if _, err := r.client.Export(context.Background(), export(span(4, in, inScope...))); err != nil {
		t.Fatal(err)
	}
	r.waitRows(t, 1)
}

// Rows that waited in the batch are checked again: the keys may have gone stale since the rows were made.
func TestWriteFenceDropsTheBatchWhenTheKeysAreStale(t *testing.T) {
	fresh := &atomic.Bool{}
	_, keys := newProc(t, "w1")
	srv := &Server{Windows: fakeWindows{ws: []v1.CaptureWindow{mwindow("w1", v1.CaptureScope{})}}, Processor: &Processor{Keys: keysFlag{keys, fresh}},
		Metrics: NewMetrics(prometheus.NewRegistry())}
	batch := []Row{{Window: "w1", StepID: "a"}, {Window: "w1", StepID: "b"}}
	if got := srv.fence(batch); len(got) != 0 || srv.dropped(KeysStale) != 2 {
		t.Fatalf("kept %d, counted %v; want 0 and 2", len(got), srv.dropped(KeysStale))
	}
	fresh.Store(true)
	if got := srv.fence(batch); len(got) != 2 {
		t.Fatalf("kept %d with fresh keys", len(got))
	}
}

// The place of an export is kept until its RPC has ended (after the handler), also when the client resets the stream after it sent the whole
// message; a stream that ends before gRPC has started the RPC gives the place back at once.
func TestExportSlotIsGivenBackWhenTheRPCEnds(t *testing.T) {
	srv := &Server{Limits: Limits{Texts: 1 << 20, Rows: 1 << 20, MaxMessage: 1 << 20, MaxExports: 2}, Metrics: NewMetrics(prometheus.NewRegistry())}
	var st slotStats
	streamCtx, reset := context.WithCancel(context.Background())
	ctx, err := srv.tap(streamCtx, &tap.Info{FullMethodName: collectortrace.TraceService_Export_FullMethodName})
	if err != nil {
		t.Fatal(err)
	}
	ctx = st.TagRPC(ctx, &stats.RPCTagInfo{}) // gRPC starts the RPC: the handler runs from here
	reset()                                   // the client resets the stream while Export still holds the message
	time.Sleep(50 * time.Millisecond)
	if n := srv.exports.Load(); n != 1 {
		t.Fatalf("exports = %d after a reset during the RPC, want 1", n)
	}
	st.HandleRPC(ctx, &stats.End{})
	if n := srv.exports.Load(); n != 0 {
		t.Fatalf("exports = %d after the RPC ended, want 0", n)
	}
	st.HandleRPC(ctx, &stats.End{}) // an RPC ends once; a second end changes nothing
	if n := srv.exports.Load(); n != 0 {
		t.Fatalf("exports = %d after a second end", n)
	}

	// A stream that ends before its RPC starts.
	early, cancel := context.WithCancel(context.Background())
	if _, err := srv.tap(early, &tap.Info{FullMethodName: collectortrace.TraceService_Export_FullMethodName}); err != nil {
		t.Fatal(err)
	}
	cancel()
	for i := 0; i < 100 && srv.exports.Load() != 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := srv.exports.Load(); n != 0 {
		t.Fatalf("exports = %d after a stream ended before its RPC, want 0", n)
	}
}

// Calls to a method that the receiver does not have take no place: after many of them, a normal export is still accepted.
func TestCallsToAnUnknownMethodTakeNoPlace(t *testing.T) {
	r := newRigLimits(t, Limits{Texts: 1 << 24, Rows: 1 << 24, MaxMessage: 1 << 20, MaxExports: 2}, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	conn, err := grpc.NewClient(r.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for i := 0; i < 10; i++ { // more than MaxExports
		err := conn.Invoke(context.Background(), "/opentelemetry.proto.collector.logs.v1.LogsService/Export", &collectortrace.ExportTraceServiceRequest{}, &collectortrace.ExportTraceServiceResponse{})
		if status.Code(err) != codes.Unimplemented {
			t.Fatalf("call %d to an unknown method: %v", i, err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := r.srv.exports.Load(); n != 0 {
		t.Fatalf("exports = %d after calls to an unknown method, want 0", n)
	}
	for i := 1; i <= 3; i++ {
		if _, err := r.client.Export(context.Background(), export(span(byte(i), t0.Add(time.Second), inScope...))); err != nil {
			t.Fatalf("a normal export after the unknown calls: %v", err)
		}
	}
	r.waitRows(t, 3)
}

// A span ID that is not 8 bytes is refused: it would stay in every row of the call, and the row budget counts sealed bytes only.
func TestExportRefusesASpanIDOfTheWrongSize(t *testing.T) {
	r := newRig(t, mwindow("w1", v1.CaptureScope{People: []string{"user01@acme.com"}}))
	long := span(1, t0.Add(time.Second), str(WindowAttr, "w1"), str(AttrEmail, "user01@acme.com"), str(AttrCompletion, `"hi"`))
	long.SpanId = make([]byte, 4096)
	long.SpanId[0] = 1
	if _, err := r.client.Export(context.Background(), export(long)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if r.dropped(NoSpanID) != 1 || len(r.sink.got()) != 0 {
		t.Errorf("no span ID = %v, rows = %d, want 1 and 0", r.dropped(NoSpanID), len(r.sink.got()))
	}
}
