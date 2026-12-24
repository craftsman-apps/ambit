package otlplog

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// flakyCollector refuses its first `fail` Export calls with Unavailable (a collector that is restarting, or a
// connection that is not up yet) and then keeps what it gets.
type flakyCollector struct {
	collogs.UnimplementedLogsServiceServer
	mu      sync.Mutex
	code    codes.Code // the status of a refused call; Unavailable when unset
	fail    int        // the first fail calls are refused
	until   time.Time  // calls before until are refused (a collector that comes back)
	partial int64      // rejected records reported in PartialSuccess
	calls   int
	got     int
}

func (f *flakyCollector) Export(_ context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.fail || (!f.until.IsZero() && time.Now().Before(f.until)) {
		c := f.code
		if c == codes.OK {
			c = codes.Unavailable
		}
		return nil, status.Error(c, "collector refuses")
	}
	for _, rl := range r.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			f.got += len(sl.LogRecords)
		}
	}
	resp := &collogs.ExportLogsServiceResponse{}
	if f.partial > 0 {
		resp.PartialSuccess = &collogs.ExportLogsPartialSuccess{RejectedLogRecords: f.partial, ErrorMessage: "rejected"}
	}
	return resp, nil
}

func (f *flakyCollector) setCode(c codes.Code) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.code = c
}

func (f *flakyCollector) setPartial(n int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partial = n
}

func (f *flakyCollector) setUntil(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.until = t
}

// blockedCollector accepts a call and never answers until release is closed or the call's context ends.
type blockedCollector struct {
	collogs.UnimplementedLogsServiceServer
	release chan struct{}
	started chan struct{} // when set, one value is sent as a call starts
}

func (b *blockedCollector) Export(ctx context.Context, _ *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	if b.started != nil {
		select {
		case b.started <- struct{}{}:
		default:
		}
	}
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return &collogs.ExportLogsServiceResponse{}, nil
}

// slowCollector records the calls it receives and answers after delay; a call that Close cancels still records its
// batch once, like a healthy collector that already took the records.
type slowCollector struct {
	collogs.UnimplementedLogsServiceServer
	delay   time.Duration
	started chan struct{}
	mu      sync.Mutex
	calls   int
	got     int
}

func (c *slowCollector) Export(ctx context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	c.mu.Lock()
	c.calls++
	for _, rl := range r.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			c.got += len(sl.LogRecords)
		}
	}
	c.mu.Unlock()
	if c.started != nil {
		select {
		case c.started <- struct{}{}:
		default:
		}
	}
	select {
	case <-time.After(c.delay):
		return &collogs.ExportLogsServiceResponse{}, nil
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

func (c *slowCollector) state() (calls, got int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls, c.got
}

// gatedCollector blocks every call until release is closed (or the call ends) and counts the records it got.
type gatedCollector struct {
	collogs.UnimplementedLogsServiceServer
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
	got     int
}

func (g *gatedCollector) Export(ctx context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	g.mu.Lock()
	g.calls++
	for _, rl := range r.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			g.got += len(sl.LogRecords)
		}
	}
	g.mu.Unlock()
	select {
	case g.started <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
		return &collogs.ExportLogsServiceResponse{}, nil
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

func (g *gatedCollector) state() (calls, got int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls, g.got
}

func waitCalls(t *testing.T, f *flakyCollector, n int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		calls, _ := f.state()
		if calls >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("collector got %d calls, want %d", calls, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitGroup(t *testing.T, wg *sync.WaitGroup, timeout time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("goroutines did not finish")
	}
}

func (f *flakyCollector) state() (calls, got int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.got
}

func startFlaky(t *testing.T, fail int) (*flakyCollector, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &flakyCollector{fail: fail}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, f)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	return f, lis.Addr().String()
}

// #415: a batch whose export fails is sent again, so one failed export (the first connection after a pod start, a
// collector restart) does not lose the record. Here the first two exports fail and the third succeeds.
func TestFailedExportIsRetried(t *testing.T) {
	old := RetryWait
	RetryWait = 10 * time.Millisecond
	t.Cleanup(func() { RetryWait = old })
	f, addr := startFlaky(t, 2)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_retry_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Send(Record(time.Now(), "injection"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, got := f.state(); got == 1 {
			break
		}
		if time.Now().After(deadline) {
			calls, got := f.state()
			t.Fatalf("record not delivered after %d export calls (got %d); send_failed=%v", calls, got, testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures counted %v, want 0: the record was delivered", d)
	}
}

// A batch is tried again until RetryWindow is over, then dropped once and counted once per record, not once per try.
func TestExportGivesUpAfterRetryWindow(t *testing.T) {
	oldWait, oldWindow := RetryWait, RetryWindow
	RetryWait, RetryWindow = 10*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { RetryWait, RetryWindow = oldWait, oldWindow })
	f, addr := startFlaky(t, 1000)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_giveup_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	start := time.Now()
	e.Send(Record(time.Now(), "a"))
	e.Send(Record(time.Now(), "b"))
	deadline := time.Now().Add(3 * time.Second)
	for testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the batch was not dropped")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if took := time.Since(start); took < RetryWindow {
		t.Errorf("the batch was dropped after %v, before the %v retry window", took, RetryWindow)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 2 {
		t.Errorf("send failures counted %v, want 2 (two records, one batch)", d)
	}
	// Waits 10, 20, 40, 80 ms (capped to the window): calls at 0, 10, 30, 70, 150 ms, then the window ends.
	calls, _ := f.state()
	if calls < 4 {
		t.Errorf("%d export calls, want at least 4 in the retry window", calls)
	}
}

// Flush is not retried: it sends once and returns; tests with a dead collector count at once.
func TestFlushIsNotRetried(t *testing.T) {
	f, addr := startFlaky(t, 1000)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_flushnoretry_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "x"))
	start := time.Now()
	e.Flush()
	if calls, _ := f.state(); calls != 1 {
		t.Errorf("Flush made %d export calls, want 1", calls)
	}
	if time.Since(start) > 900*time.Millisecond {
		t.Errorf("Flush took %v; it must not wait to retry", time.Since(start))
	}
	e.Close()
}

// A full queue drops and counts; Send never blocks.
func TestFullQueueDrops(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_dropped_total"}, []string{"reason"})
	e := newExporter("test", dropped, 2) // nobody reads the queue
	done := make(chan struct{})
	go func() {
		for range 5 {
			e.Send(Record(time.Now(), "x"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Send blocked")
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 3 {
		t.Errorf("dropped %v, want 3", d)
	}
}

// Flush sends what is queued before it returns, also when the collector is down (then the records are counted).
func TestFlushSendsQueued(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_flush_dropped_total"}, []string{"reason"})
	e, err := New("127.0.0.1:1", "test", dropped) // nothing listens here
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "x"))
	e.Send(Record(time.Now(), "y"))
	e.Flush()
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 2 {
		t.Errorf("send failures %v, want 2", d)
	}
}

// A record sent while or after Close must not panic (a request may still be recording when the process stops).
func TestSendAfterCloseDoesNotPanic(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_close_dropped_total"}, []string{"reason"})
	e, err := New("127.0.0.1:1", "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
	e.Send(Record(time.Now(), "late"))
	e.Flush() // returns: the worker has stopped
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropClosed)); d != 1 {
		t.Errorf("late record counted %v times as closed, want 1", d)
	}
}

// Every reason is exposed at 0 from the start, so increase() sees the first loss.
func TestReasonsExposedAtZero(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_zero_dropped_total"}, []string{"reason"})
	newExporter("test", dropped, 1)
	if n := testutil.CollectAndCount(dropped); n != 3 {
		t.Errorf("%d series exposed before any loss, want 3 (queue_full, send_failed, closed)", n)
	}
}

// A record queued before Close is sent (and counted here, the collector being down); none is lost silently.
func TestCloseSendsRecordsQueuedBefore(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_close_sends_total"}, []string{"reason"})
	e, err := New("127.0.0.1:1", "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "before"))
	e.Close()
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 1 {
		t.Errorf("record queued before Close: send failures %v, want 1", d)
	}
}

// Draining (Flush and Close) sends a queue of more than one batch without retries (Codex review of #429): 150 records
// are two batches, so a dead collector sees two export calls, not six. The batcher is driven directly: no worker runs.
func TestDrainOfSeveralBatchesIsNotRetried(t *testing.T) {
	f, addr := startFlaky(t, 1000)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_drainbatches_dropped_total"}, []string{"reason"})
	e := newExporter("test", dropped, 1000)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	e.conn, e.logs = conn, collogs.NewLogsServiceClient(conn)
	for range 150 {
		if !e.enqueue(Record(time.Now(), "x")) {
			t.Fatal("enqueue failed with 1000 queue slots and 150 small records")
		}
	}
	b := &batcher{e: e}
	b.drain(false)
	b.send(false)
	if calls, _ := f.state(); calls != 2 {
		t.Errorf("%d export calls for 150 records, want 2 (two batches, no retries)", calls)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 150 {
		t.Errorf("send failures %v, want 150", d)
	}
}

// A batch the collector rejects (InvalidArgument) would be rejected again: it is dropped after the first try.
func TestRejectedBatchIsNotRetried(t *testing.T) {
	old := RetryWait
	RetryWait = 10 * time.Millisecond
	t.Cleanup(func() { RetryWait = old })
	f, addr := startFlaky(t, 1000)
	f.setCode(codes.InvalidArgument)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_rejected_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Send(Record(time.Now(), "x"))
	deadline := time.Now().Add(5 * time.Second)
	for testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the batch was not dropped")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // a wrong retry would show here
	if calls, _ := f.state(); calls != 1 {
		t.Errorf("%d export calls, want 1: a rejected batch is not sent again", calls)
	}
}

// Close tries again at once when it finds a normal retry waiting, and keeps trying until Timeout is over (never longer).
func TestCloseTriesAgainUntilTimeout(t *testing.T) {
	old := RetryWait
	RetryWait = time.Hour
	t.Cleanup(func() { RetryWait = old })
	f, addr := startFlaky(t, 1000)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closeretry_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close) // runs before the RetryWait restore above, also after a t.Fatal
	e.Send(Record(time.Now(), "x"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if calls, _ := f.state(); calls == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no export call")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	e.Close()
	took := time.Since(start)
	if took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if took < Timeout-2*closeMargin {
		t.Errorf("Close returned after %v; it must keep trying until its %v are over", took, Timeout)
	}
	if calls, _ := f.state(); calls < 2 {
		t.Errorf("%d export calls, want at least 2: Close must try again, not end the retries at once", calls)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 1 {
		t.Errorf("send failures %v, want 1", d)
	}
}

// A collector that is away for 30 seconds loses nothing: the listener is really closed, records keep coming, and the
// listener is opened again on the same address; every accepted record arrives.
func TestCollectorAwayForThirtySecondsLosesNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("30 s outage test")
	}
	// Pick a free address, then close the listener so the first calls are connection refused.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	probe.Close()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_away30_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	// First record at once starts the connection and the batch retry; then records keep coming for 30 s.
	e.Send(Record(time.Now(), "outage"))
	var mu sync.Mutex
	accepted := 1
	stopSending := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopSending:
				return
			case <-tick.C:
				e.Send(Record(time.Now(), "outage"))
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		}
	}()
	time.Sleep(30 * time.Second)
	close(stopSending)
	wg.Wait()
	// Open the listener on the same address and count records.
	c := &countingCollector{}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("cannot open the collector listener again on %s: %v", addr, err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, c)
	go func() { _ = s.Serve(lis) }()
	defer s.Stop()
	deadline := time.Now().Add(35 * time.Second)
	for {
		mu.Lock()
		want := accepted
		mu.Unlock()
		if _, got := c.state(); got == want {
			break
		}
		if time.Now().After(deadline) {
			_, got := c.state()
			t.Fatalf("only %d of %d records reached the collector after the 30 s outage (send_failed=%v)", got, want, testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 0 {
		t.Errorf("queue_full %v, want 0", d)
	}
}

type countingCollector struct {
	collogs.UnimplementedLogsServiceServer
	mu  sync.Mutex
	got int
}

func (c *countingCollector) Export(_ context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rl := range r.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			c.got += len(sl.LogRecords)
		}
	}
	return &collogs.ExportLogsServiceResponse{}, nil
}

func (c *countingCollector) state() (calls, got int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return 0, c.got
}

// Close tries again while its 5 seconds run: a collector that is back after 2 seconds gets the queued records.
func TestCloseSendsWhenCollectorComesBackAfterTwoSeconds(t *testing.T) {
	f, addr := startFlaky(t, 0)
	f.setUntil(time.Now().Add(2 * time.Second))
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closeback_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "x"))
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if _, got := f.state(); got != 1 {
		t.Errorf("got %d records, want 1: Close must try again until the collector is back", got)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// Close never takes longer than Timeout, even with a collector that never answers and a call already in progress; the
// record is then counted once, before Close returns (a Close that misses the call must not leave the batch uncounted).
func TestCloseNeverLongerThanTimeout(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, &blockedCollector{release: release, started: started})
	go func() { _ = s.Serve(lis) }()
	defer func() { close(release); s.Stop() }()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_close5_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "x"))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the export call did not start")
	}
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v with a collector that never answers, want at most %v", took, Timeout)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 1 {
		t.Errorf("send failures %v, want 1", d)
	}
}

// Close with a collector that never answers and several batches queued: Close returns within Timeout and every
// queued record is counted as dropped before it returns; nothing is left held.
func TestCloseCountsSeveralQueuedBatchesBeforeReturn(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, &blockedCollector{release: release, started: started})
	go func() { _ = s.Serve(lis) }()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closehangmulti_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { close(release); s.Stop() }()
	const total = 350
	for range total {
		e.Send(Record(time.Now(), "x"))
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first batch call did not start")
	}
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != total {
		t.Errorf("send failures %v before Close returned, want %d", d, total)
	}
	if rec, bytes := e.heldRecords.Load(), e.heldBytes.Load(); rec != 0 || bytes != 0 {
		t.Errorf("records/bytes still held after Close: %d/%d", rec, bytes)
	}
}

// A port that stayed closed long enough for gRPC's reconnect wait to pass 5 s: Close starts, the port opens 2 s later,
// and all records arrive. Without the connect parameters and ResetConnectBackoff, gRPC's next dial is more than Close's
// 4.9 s window away and the records are dropped.
func TestCloseAfterLongClosedPortDeliversWhenPortOpens(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	probe.Close()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closelong_dropped_total"}, []string{"reason"})
	attempts := make(chan struct{}, 64)
	dialer := &net.Dialer{}
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			select {
			case attempts <- struct{}{}:
			default:
			}
		}
		return conn, err
	}
	e, err := newWithTokenFileOptions(addr, "test", dropped, "", grpc.WithContextDialer(dial))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	for range Batch {
		e.Send(Record(time.Now(), "x"))
	}
	// Five failed dials: with gRPC's default backoff the wait after the fifth is at least 5.2 s (longer than Close's
	// window); the fix keeps it at 2 s and resets it before each export call.
	timeout := time.After(20 * time.Second)
	for range 5 {
		select {
		case <-attempts:
		case <-timeout:
			t.Fatal("gRPC did not make five failed connection attempts")
		}
	}
	done := make(chan struct{})
	start := time.Now()
	go func() { e.Close(); close(done) }()
	time.Sleep(2 * time.Second)
	c := &countingCollector{}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("cannot open the collector listener again on %s: %v", addr, err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, c)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	select {
	case <-done:
	case <-time.After(Timeout + 2*time.Second):
		s.Stop()
		t.Fatal("Close did not return")
	}
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if _, got := c.state(); got != Batch {
		t.Errorf("collector got %d records, want %d (gRPC reconnect wait was not reset)", got, Batch)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// newClosedPortExporter starts an exporter for a port that is closed; its dialer reports every failed dial on
// attempts when not nil.
func newClosedPortExporter(t *testing.T, name string, attempts chan<- struct{}) (*Exporter, string, *prometheus.CounterVec) {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	probe.Close()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name}, []string{"reason"})
	dialer := &net.Dialer{}
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil && attempts != nil {
			select {
			case attempts <- struct{}{}:
			default:
			}
		}
		return conn, err
	}
	e, err := newWithTokenFileOptions(addr, "test", dropped, "", grpc.WithContextDialer(dial))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e, addr, dropped
}

// A collector that opens at any moment of Close's 5 s window gets all queued records: the closing call waits for
// the connection and keeps resetting gRPC's reconnect wait while it waits.
func TestCloseDeliversWhenPortOpensAtDifferentTimes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
	}{{"1s", time.Second}, {"2s", 2 * time.Second}, {"3s", 3 * time.Second}, {"4s", 4 * time.Second}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			attempts := make(chan struct{}, 64)
			e, addr, dropped := newClosedPortExporter(t, "test_closeopens_"+tc.name+"_dropped_total", attempts)
			for range Batch {
				e.Send(Record(time.Now(), "x"))
			}
			timeout := time.After(20 * time.Second)
			for range 5 {
				select {
				case <-attempts:
				case <-timeout:
					t.Fatal("gRPC did not make five failed connection attempts")
				}
			}
			done := make(chan struct{})
			start := time.Now()
			go func() { e.Close(); close(done) }()
			time.Sleep(tc.delay)
			c := &countingCollector{}
			lis, err := net.Listen("tcp", addr)
			if err != nil {
				t.Fatalf("cannot open the collector listener again on %s: %v", addr, err)
			}
			s := grpc.NewServer()
			collogs.RegisterLogsServiceServer(s, c)
			go func() { _ = s.Serve(lis) }()
			t.Cleanup(s.Stop)
			select {
			case <-done:
			case <-time.After(Timeout + 2*time.Second):
				s.Stop()
				t.Fatal("Close did not return")
			}
			if took := time.Since(start); took > Timeout {
				t.Errorf("Close took %v, want at most %v", took, Timeout)
			}
			if _, got := c.state(); got != Batch {
				t.Errorf("collector got %d records, want %d", got, Batch)
			}
			if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
				t.Errorf("send failures %v, want 0", d)
			}
		})
	}
}

// Close returns within Timeout when the port never opens, and counts every queued record as a send failure.
func TestCloseClosedPortNeverOpensCountsLost(t *testing.T) {
	e, _, dropped := newClosedPortExporter(t, "test_closeneverseen_dropped_total", nil)
	for range Batch {
		e.Send(Record(time.Now(), "x"))
	}
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != Batch {
		t.Errorf("send failures %v, want %d", d, Batch)
	}
	if rec, bytes := e.heldRecords.Load(), e.heldBytes.Load(); rec != 0 || bytes != 0 {
		t.Errorf("records/bytes still held after Close: %d/%d", rec, bytes)
	}
}

// An export that failed and waits in its retry pause when Close starts stops that pause at once; a collector that
// refuses the first call and accepts 500 ms later gets the records while Close's window is still open.
func TestCloseInRetryPauseDeliversWhenServerAccepts(t *testing.T) {
	old := RetryWait
	RetryWait = time.Hour
	t.Cleanup(func() { RetryWait = old })
	f, addr := startFlaky(t, 1)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closepause_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	e.Send(Record(time.Now(), "x"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if calls, _ := f.state(); calls == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no export call")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // the worker is in its hour-long retry pause
	f.setUntil(time.Now().Add(500 * time.Millisecond))
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if _, got := f.state(); got != 1 {
		t.Errorf("collector got %d records, want 1 (a closing call that returns Unavailable must be tried again while time is left)", got)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// Close does not cancel an export call in progress: a collector that answers after 500 ms gets the batch once and
// no retry sends it again.
func TestCloseLetsACallInProgressFinishOnce(t *testing.T) {
	started := make(chan struct{}, 1)
	c := &slowCollector{delay: 500 * time.Millisecond, started: started}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, c)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closecall_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "x"))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the export call did not start")
	}
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if calls, got := c.state(); calls != 1 || got != 1 {
		t.Errorf("collector got %d calls and %d records, want 1 call and 1 record (the batch must not be sent again)", calls, got)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// Close in the 8 s wait: Close gives the batch one new 5 s window and resets the wait to RetryWait; a collector back
// 2 s after Close still gets the records (an older 60 s deadline or an uncut 8 s wait would drop them).
func TestCloseInMaxRetryWaitStillDelivers(t *testing.T) {
	oldWait := RetryWait
	RetryWait = 700 * time.Millisecond
	t.Cleanup(func() { RetryWait = oldWait })
	// With RetryWait 700 ms the fourth failed call happens at 0 + 0.7 + 1.4 + 2.8 = 4.9 s, and the sender then waits
	// 8*RetryWait = 5.6 s (longer than Close's 4.9 s shared deadline).
	f, addr := startFlaky(t, 1000)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closewait8_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	for range Batch {
		e.Send(Record(time.Now(), "x"))
	}
	waitCalls(t, f, 4)
	// We are at the start of the 8*RetryWait wait (5.6 s): let the worker enter it, then make the collector available
	// 2 s from now and Close.
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	f.fail = 0
	f.until = time.Now().Add(2 * time.Second)
	f.mu.Unlock()
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if _, got := f.state(); got != Batch {
		t.Errorf("collector got %d records, want %d (a collector back 2 s after Close must still get them)", got, Batch)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// Several batches queued behind a blocked call: Close starts while the call is in progress, delivers that batch and
// all the queued ones from the live collector, within Timeout, and every accepted record is sent or counted dropped.
func TestCloseDrainsSeveralQueuedBatches(t *testing.T) {
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	c := &gatedCollector{started: started, release: release}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, c)
	go func() { _ = s.Serve(lis) }()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closemulti_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	const total = 350
	for range total {
		e.Send(Record(time.Now(), "x"))
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first batch call did not start")
	}
	done := make(chan struct{})
	start := time.Now()
	go func() { e.Close(); close(done) }()
	<-e.stop
	close(release)
	select {
	case <-done:
	case <-time.After(Timeout + 2*time.Second):
		t.Fatal("Close did not return")
	}
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if calls, got := c.state(); got != total {
		t.Errorf("collector got %d records in %d calls, want %d", got, calls, total)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// Send from many goroutines while Close runs: no panic, Close within Timeout, and every call is delivered or counted
// as dropped (sent + dropped = accepted).
func TestSendFromSeveralGoroutinesDuringClose(t *testing.T) {
	f, addr := startFlaky(t, 0)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_sendclose_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	const senders, perSender = 8, 250
	var first sync.WaitGroup
	first.Add(senders)
	startFirst := make(chan struct{})
	startRest := make(chan struct{})
	var rest sync.WaitGroup
	rest.Add(senders)
	for range senders {
		go func() {
			defer rest.Done()
			<-startFirst
			e.Send(Record(time.Now(), "first"))
			e.Flush()
			first.Done()
			<-startRest
			for range perSender {
				e.Send(Record(time.Now(), "more"))
			}
		}()
	}
	close(startFirst)
	waitGroup(t, &first, 5*time.Second)
	sentBefore := senders
	done := make(chan struct{})
	start := time.Now()
	go func() { e.Close(); close(done) }()
	<-e.stop
	close(startRest)
	waitGroup(t, &rest, 5*time.Second)
	select {
	case <-done:
	case <-time.After(Timeout + 2*time.Second):
		t.Fatal("Close did not return")
	}
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	_, got := f.state()
	queueFull := float64(0)
	closed := testutil.ToFloat64(dropped.WithLabelValues(DropClosed))
	sendFailed := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed))
	queueFull = testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull))
	total := float64(sentBefore + senders*perSender)
	accepted := total - closed - queueFull
	if float64(got)+sendFailed != accepted {
		t.Errorf("sent %d + dropped %v != accepted %v (total %v, closed %v, queue_full %v)", got, sendFailed, accepted, total, closed, queueFull)
	}
}

// The token wait has the same deadline as a call: with a missing token and RetryWindow over, the records are counted
// as dropped instead of waiting forever, and nothing is sent without a token.
func TestTokenWaitEndsAtRetryDeadline(t *testing.T) {
	oldWait, oldWindow, oldToken := RetryWait, RetryWindow, TokenWait
	RetryWait, RetryWindow, TokenWait = 10*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { RetryWait, RetryWindow, TokenWait = oldWait, oldWindow, oldToken })
	a, addr := startAuth(t, codes.OK)
	missing := filepath.Join(t.TempDir(), "token")
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_tokendeadline_dropped_total"}, []string{"reason"})
	e, err := newWithTokenFile(addr, "test", dropped, missing)
	if err != nil {
		t.Fatal(err)
	}
	for range Batch {
		e.Send(Record(time.Now(), "x"))
	}
	deadline := time.Now().Add(2 * time.Second)
	for testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the batch waited for a token past RetryWindow and was not counted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != Batch {
		t.Errorf("send failures %v, want %d", d, Batch)
	}
	if headers, got := a.state(); len(headers) != 0 || got != 0 {
		t.Errorf("%d calls and %d records were sent without a token", len(headers), got)
	}
	e.Close()
}

// A Close while the token file is still missing does not give the batch up at once: it keeps waiting until Close's
// deadline, and sends the batch when the token appears.
func TestCloseWaitsForTokenFile(t *testing.T) {
	oldToken := TokenWait
	TokenWait = 200 * time.Millisecond
	t.Cleanup(func() { TokenWait = oldToken })
	a, addr := startAuth(t, codes.OK)
	file := filepath.Join(t.TempDir(), "token")
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_closetoken_dropped_total"}, []string{"reason"})
	e, err := newWithTokenFile(addr, "test", dropped, file)
	if err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "x"))
	done := make(chan struct{})
	start := time.Now()
	go func() { e.Close(); close(done) }()
	<-e.stop
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(file, []byte("late-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(Timeout + 2*time.Second):
		t.Fatal("Close did not return")
	}
	if took := time.Since(start); took > Timeout {
		t.Errorf("Close took %v, want at most %v", took, Timeout)
	}
	if _, got := a.state(); got != 1 {
		t.Errorf("collector got %d records, want 1 (Close must wait for the token)", got)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// PartialSuccess.RejectedLogRecords are counted as dropped (only the rejected ones) and the batch is not sent again.
func TestPartialSuccessRejectionsAreCounted(t *testing.T) {
	f, addr := startFlaky(t, 0)
	f.setPartial(2)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_partial_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for range 3 {
		e.Send(Record(time.Now(), "x"))
	}
	e.Flush()
	time.Sleep(200 * time.Millisecond)
	calls, got := f.state()
	if calls != 1 || got != 3 {
		t.Errorf("collector got %d calls and %d records, want 1 call and 3 records", calls, got)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 2 {
		t.Errorf("send failures %v, want 2 (the rejected records, not the whole batch)", d)
	}
}

// The queue is limited by bytes as well as by record count: about 1 MiB access snapshot records fill it at 16 MiB and
// are dropped as queue_full, so a sender's queue fits its memory limit.
func TestQueueBytesLimitDrops(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_queuebytes_dropped_total"}, []string{"reason"})
	e := newExporter("test", dropped, Queue)
	rec := Record(time.Now(), strings.Repeat("x", 1<<20))
	size := proto.Size(rec)
	fit := QueueBytes / size
	if fit < 10 {
		t.Fatalf("a record of %d bytes fills the queue in %d records; the test expects about sixteen 1 MiB records", size, fit)
	}
	for range fit {
		e.Send(rec)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 0 {
		t.Errorf("queue_full %v for %d records of %d bytes (limit %d), want 0", d, fit, size, QueueBytes)
	}
	e.Send(rec)
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 1 {
		t.Errorf("queue_full %v after one record over the byte limit, want 1", d)
	}
	// Fill the rest of the budget and then some: the next record is dropped by its bytes, not by the record count.
	for e.enqueue(Record(time.Now(), strings.Repeat("x", 1<<16))) {
	}
	e.Send(rec)
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 2 {
		t.Errorf("queue_full %v after another record over the byte limit, want 2", d)
	}
	if got := e.heldBytes.Load(); got > QueueBytes {
		t.Errorf("queued bytes %d over the limit %d", got, QueueBytes)
	}
}

// The public Hydra front's container has 64 MiB, so its queue budget is 8 MiB instead of 16 MiB.
func TestHydraPublicQueueIsEightMiB(t *testing.T) {
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_hydraqueue_dropped_total"}, []string{"reason"})
	e := newExporter(HydraPublicService, dropped, Queue)
	if e.queueBytes != HydraQueueBytes {
		t.Fatalf("Hydra public queue budget %d, want %d", e.queueBytes, HydraQueueBytes)
	}
	rec := Record(time.Now(), strings.Repeat("x", 1<<20))
	size := proto.Size(rec)
	fit := int(HydraQueueBytes) / size
	if fit >= int(QueueBytes)/size {
		t.Fatalf("test sizes do not tell 8 MiB from 16 MiB: fit %d", fit)
	}
	for range fit {
		e.Send(rec)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 0 {
		t.Errorf("queue_full %v for %d records in 8 MiB, want 0", d, fit)
	}
	e.Send(rec)
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 1 {
		t.Errorf("queue_full %v for a record over the 8 MiB budget, want 1", d)
	}
}

// A record too large for any batch is dropped (counted as queue_full) and the records after it still go out.
func TestOversizedRecordIsDroppedAndOthersGoOut(t *testing.T) {
	f, addr := startFlaky(t, 0)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_oversize_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Send(Record(time.Now(), strings.Repeat("x", BatchBytes+1)))
	e.Send(Record(time.Now(), "small"))
	e.Flush()
	if _, got := f.state(); got != 1 {
		t.Errorf("collector got %d records, want 1 (the small record)", got)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 1 {
		t.Errorf("queue_full %v for the oversized record, want 1", d)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send_failed %v, want 0", d)
	}
}

// The batch being sent counts in the queue budget too (both bytes and records): while a 3 MiB batch is blocked in a
// call, further 1 MiB records are accepted only up to the 16 MiB total.
func TestBatchBeingSentCountsInQueueBudget(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, &blockedCollector{release: release, started: started})
	go func() { _ = s.Serve(lis) }()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_batchheld_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(release); e.Close(); s.Stop() })
	rec := Record(time.Now(), strings.Repeat("x", 1<<20))
	size := proto.Size(rec)
	fit := int(QueueBytes) / size
	batchN := BatchBytes/size + 1 // the record that reaches BatchBytes starts the call
	if batchN >= fit {
		t.Fatalf("test sizes: batch %d, fit %d", batchN, fit)
	}
	for range batchN {
		e.Send(rec)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the batch call did not start")
	}
	for i := batchN; i < fit+3; i++ {
		e.Send(rec)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 3 {
		t.Errorf("queue_full %v for %d records of %d bytes (batch %d in flight), want 3", d, fit+3, size, batchN)
	}
	if held := e.heldBytes.Load(); held > QueueBytes {
		t.Errorf("held bytes %d over %d", held, QueueBytes)
	}
}

// The record count of the 5,000-record limit includes the batch being sent, not only the channel.
func TestBatchBeingSentCountsAgainstRecordLimit(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, &blockedCollector{release: release, started: started})
	go func() { _ = s.Serve(lis) }()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_batchrecords_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(release); e.Close(); s.Stop() })
	for range Batch {
		e.Send(Record(time.Now(), "x"))
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first batch call did not start")
	}
	for range Queue - Batch {
		e.Send(Record(time.Now(), "x"))
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 0 {
		t.Errorf("queue_full %v for the 5,000 records (batch of %d in flight + %d queued), want 0", d, Batch, Queue-Batch)
	}
	e.Send(Record(time.Now(), "x"))
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d != 1 {
		t.Errorf("queue_full %v for record 5,001 (batch counted), want 1", d)
	}
	if held := e.heldRecords.Load(); held > Queue {
		t.Errorf("held records %d over %d", held, Queue)
	}
}

// A batch ends before it would pass BatchBytes: four 1 MiB records go out in two export calls, each under the gRPC
// receive limit, instead of one call the collector refuses with ResourceExhausted.
func TestLargeRecordsSplitTheBatch(t *testing.T) {
	f, addr := startFlaky(t, 0)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_batchbytes_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rec := Record(time.Now(), strings.Repeat("x", 1<<20))
	if s := proto.Size(rec); s > BatchBytes {
		t.Fatalf("test record is %d bytes, over BatchBytes %d", s, BatchBytes)
	}
	for range 4 {
		e.Send(rec)
	}
	e.Flush()
	calls, got := f.state()
	if got != 4 {
		t.Fatalf("collector got %d records, want 4 (calls %d, send_failed %v)", got, calls, testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)))
	}
	if calls != 2 {
		t.Errorf("%d export calls for four 1 MiB records, want 2 (batches under %d bytes)", calls, BatchBytes)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
		t.Errorf("send failures %v, want 0", d)
	}
}

// Send never blocks, also when the collector hangs and the queue is full: extra records are dropped and counted.
func TestSendDoesNotBlockWithHangingCollector(t *testing.T) {
	release := make(chan struct{})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, &blockedCollector{release: release})
	go func() { _ = s.Serve(lis) }()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_sendhang_dropped_total"}, []string{"reason"})
	e, err := New(lis.Addr().String(), "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(release); e.Close(); s.Stop() })
	start := time.Now()
	for range 2 * Queue {
		e.Send(Record(time.Now(), "x"))
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("%d Send calls took %v with a hanging collector", 2*Queue, d)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropQueueFull)); d == 0 {
		t.Error("a full queue dropped nothing")
	}
}

// The OTLP specification's retryable statuses (without RetryInfo, ResourceExhausted is not one).
func TestRetryableStatuses(t *testing.T) {
	for c, want := range map[codes.Code]bool{codes.Unavailable: true, codes.DeadlineExceeded: true, codes.Aborted: true,
		codes.Canceled: true, codes.OutOfRange: true, codes.DataLoss: true,
		codes.ResourceExhausted: false, codes.InvalidArgument: false, codes.PermissionDenied: false, codes.Unauthenticated: false} {
		if got := retryable(status.Error(c, "x")); got != want {
			t.Errorf("retryable(%v) = %v, want %v", c, got, want)
		}
	}
}

// authCollector keeps the authorization header of every Export call and the records it got.
type authCollector struct {
	collogs.UnimplementedLogsServiceServer
	mu      sync.Mutex
	headers []string
	got     int
	refuse  codes.Code // when set, every call is refused with this status
}

func (a *authCollector) Export(ctx context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	md, _ := metadata.FromIncomingContext(ctx)
	h := ""
	if v := md.Get("authorization"); len(v) > 0 {
		h = v[0]
	}
	a.headers = append(a.headers, h)
	if a.refuse != codes.OK {
		return nil, status.Error(a.refuse, "refused")
	}
	for _, rl := range r.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			a.got += len(sl.LogRecords)
		}
	}
	return &collogs.ExportLogsServiceResponse{}, nil
}

func (a *authCollector) state() (headers []string, got int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.headers...), a.got
}

func startAuth(t *testing.T, refuse codes.Code) (*authCollector, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := &authCollector{refuse: refuse}
	s := grpc.NewServer()
	collogs.RegisterLogsServiceServer(s, a)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	return a, lis.Addr().String()
}

func tokenFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newTokenExporter(t *testing.T, addr, file, metric string) (*Exporter, *prometheus.CounterVec) {
	t.Helper()
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: metric}, []string{"reason"})
	e, err := newWithTokenFile(addr, "test", dropped, file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e, dropped
}

// FX14-b (2.10): the token is sent as "authorization: Bearer <token>"; a newline at the end of the file is not part of it.
func TestTokenIsSentAsBearer(t *testing.T) {
	a, addr := startAuth(t, codes.OK)
	e, _ := newTokenExporter(t, addr, tokenFile(t, "s3cret-token\n"), "test_bearer_dropped_total")
	e.Send(Record(time.Now(), "x"))
	e.Flush()
	headers, got := a.state()
	if got != 1 || len(headers) != 1 || headers[0] != "Bearer s3cret-token" {
		t.Errorf("got %d records with headers %q, want 1 record with %q", got, headers, "Bearer s3cret-token")
	}
}

// FX14-b (2.10): a changed file is read at the next batch (the kubelet replaces the Secret's file while the pod runs).
func TestChangedTokenFileIsReadAtTheNextBatch(t *testing.T) {
	a, addr := startAuth(t, codes.OK)
	file := tokenFile(t, "first")
	e, _ := newTokenExporter(t, addr, file, "test_change_dropped_total")
	e.Send(Record(time.Now(), "a"))
	e.Flush()
	if err := os.WriteFile(file, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.Send(Record(time.Now(), "b"))
	e.Flush()
	headers, _ := a.state()
	if len(headers) != 2 || headers[0] != "Bearer first" || headers[1] != "Bearer second" {
		t.Errorf("headers %q, want the old token and then the new one", headers)
	}
}

// FX14-b (2.10): while the file is missing or empty, nothing is sent (not even without a token) and the batch is kept; it goes out
// with the token as soon as the file has one. The fresh install case: the console makes the Secret a few seconds after the pod starts.
func TestMissingOrEmptyTokenKeepsTheBatch(t *testing.T) {
	old := TokenWait
	TokenWait = 10 * time.Millisecond
	t.Cleanup(func() { TokenWait = old })
	for name, initial := range map[string]*string{"missing": nil, "empty": ptr("\n")} {
		t.Run(name, func(t *testing.T) {
			a, addr := startAuth(t, codes.OK)
			file := filepath.Join(t.TempDir(), "token")
			if initial != nil {
				if err := os.WriteFile(file, []byte(*initial), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			e, dropped := newTokenExporter(t, addr, file, "test_missing_"+name+"_dropped_total")
			e.Send(Record(time.Now(), "x"))
			time.Sleep(2*Flush + 100*time.Millisecond) // two flush ticks: a wrong send would have happened
			if headers, got := a.state(); len(headers) != 0 || got != 0 {
				t.Fatalf("%d calls and %d records reached the collector without a token", len(headers), got)
			}
			if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 0 {
				t.Errorf("send failures %v while the batch waits for the token, want 0", d)
			}
			if err := os.WriteFile(file, []byte("late-token"), 0o600); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				headers, got := a.state()
				if got == 1 && len(headers) == 1 && headers[0] == "Bearer late-token" {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("the batch did not arrive with the late token: %d records, headers %q", got, headers)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func ptr(s string) *string { return &s }

// FX14-b (2.10): a refusal for the token (Unauthenticated) is not retried (the same token would be refused again) and the
// records are counted as send_failed.
func TestUnauthenticatedIsNotRetriedAndIsCounted(t *testing.T) {
	old := RetryWait
	RetryWait = 10 * time.Millisecond
	t.Cleanup(func() { RetryWait = old })
	a, addr := startAuth(t, codes.Unauthenticated)
	e, dropped := newTokenExporter(t, addr, tokenFile(t, "wrong"), "test_unauth_dropped_total")
	e.Send(Record(time.Now(), "x"))
	e.Send(Record(time.Now(), "y"))
	deadline := time.Now().Add(5 * time.Second)
	for testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the batch was not counted as dropped")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if headers, _ := a.state(); len(headers) != 1 {
		t.Errorf("%d export calls, want 1: an Unauthenticated call is not sent again", len(headers))
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 2 {
		t.Errorf("send failures %v, want 2", d)
	}
}

// With no token file configured (AMBIT_OTEL_TOKEN_FILE unset: a local run or a test) the exporter sends as before, with no header.
func TestNoTokenFileConfiguredSendsNoHeader(t *testing.T) {
	a, addr := startAuth(t, codes.OK)
	e, _ := newTokenExporter(t, addr, "", "test_notoken_dropped_total")
	e.Send(Record(time.Now(), "x"))
	e.Flush()
	if headers, got := a.state(); got != 1 || headers[0] != "" {
		t.Errorf("got %d records with headers %q, want 1 record and no authorization header", got, headers)
	}
}

// New reads the file name from AMBIT_OTEL_TOKEN_FILE (the chart sets it on every sender).
func TestNewTakesTheTokenFileFromTheEnvironment(t *testing.T) {
	a, addr := startAuth(t, codes.OK)
	t.Setenv(TokenFileEnv, tokenFile(t, "from-env"))
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_env_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	e.Send(Record(time.Now(), "x"))
	e.Flush()
	if headers, _ := a.state(); len(headers) != 1 || headers[0] != "Bearer from-env" {
		t.Errorf("headers %q, want %q", headers, "Bearer from-env")
	}
}
