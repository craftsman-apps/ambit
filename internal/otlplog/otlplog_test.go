package otlplog

import (
	"context"
	"net"
	"os"
	"path/filepath"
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
)

// flakyCollector refuses its first `fail` Export calls with Unavailable (a collector that is restarting, or a
// connection that is not up yet) and then keeps what it gets.
type flakyCollector struct {
	collogs.UnimplementedLogsServiceServer
	mu    sync.Mutex
	code  codes.Code // the status of a refused call; Unavailable when unset
	fail  int
	calls int
	got   int
}

func (f *flakyCollector) Export(_ context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.fail {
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
	return &collogs.ExportLogsServiceResponse{}, nil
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

// When every try fails the batch is dropped once and counted once per record, not once per try, and after Retries
// retries (so a collector that stays down costs no more than that).
func TestExportGivesUpAfterRetries(t *testing.T) {
	old := RetryWait
	RetryWait = 10 * time.Millisecond
	t.Cleanup(func() { RetryWait = old })
	f, addr := startFlaky(t, 1000)
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_giveup_dropped_total"}, []string{"reason"})
	e, err := New(addr, "test", dropped)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Send(Record(time.Now(), "a"))
	e.Send(Record(time.Now(), "b"))
	deadline := time.Now().Add(5 * time.Second)
	for testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the batch was not dropped")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 2 {
		t.Errorf("send failures counted %v, want 2 (two records, one batch)", d)
	}
	if calls, _ := f.state(); calls != 1+Retries {
		t.Errorf("%d export calls, want %d (one try and %d retries)", calls, 1+Retries, Retries)
	}
}

// Flush and Close are not retried: a shutdown must finish within Timeout, and tests with a dead collector count at once.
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
		e.queue <- Record(time.Now(), "x")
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
	f.code = codes.InvalidArgument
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

// Close during the wait before a retry ends the retries at once: the batch is dropped and counted, no further call is made.
func TestCloseEndsRetries(t *testing.T) {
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
	if time.Since(start) > 2*time.Second {
		t.Errorf("Close took %v while a retry was waiting", time.Since(start))
	}
	if calls, _ := f.state(); calls != 1 {
		t.Errorf("%d export calls, want 1: Close must not try again", calls)
	}
	if d := testutil.ToFloat64(dropped.WithLabelValues(DropSendFailed)); d != 1 {
		t.Errorf("send failures %v, want 1", d)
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
