// Package otlplog sends Ambit's own records (the guard's compression records, the controller's access snapshots) to
// the OpenTelemetry collector over OTLP/gRPC, the endpoint the gateway uses, so they reach the same otel_logs table
// with the same retention. Sending is best effort: a slow or absent collector costs records, never the caller's work.
package otlplog

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// TokenFileEnv names the variable that holds the path of the file with the collector's bearer token (the chart mounts the Secret
// ambit-otel-collector-token and sets it on every sender). With it unset, calls carry no token (a local run or a test).
const TokenFileEnv = "AMBIT_OTEL_TOKEN_FILE"

const (
	Queue   = 1000            // records waiting to be sent; a full queue drops the new record
	Batch   = 100             // records in one export call
	Flush   = time.Second     // longest wait before a partly filled batch is sent
	Timeout = 5 * time.Second // one export call
	Retries = 2               // a periodic or full-batch export that fails is tried again this many times
)

// RetryWait is the wait before the first retry; each retry waits twice as long as the one before. A variable so that
// tests can shorten it.
var RetryWait = time.Second

// TokenWait is how long an export waits before it looks again for a token file that is missing or empty. A variable so that tests
// can shorten it.
var TokenWait = time.Second

// Drop reasons. The caller's counter has a "reason" label.
const (
	DropQueueFull  = "queue_full"
	DropSendFailed = "send_failed"
	DropClosed     = "closed" // Send after Close
)

// Exporter queues records and sends them in batches. Send never blocks and never fails: a record that cannot be
// kept is dropped and counted in Dropped. A batch whose export fails is sent again up to Retries times (#415: the first
// connection of a new pod, or a collector that restarts, must not lose a record); Flush and Close do not retry.
type Exporter struct {
	conn    *grpc.ClientConn
	logs    collogs.LogsServiceClient
	service string
	token   string // path of the file with the collector's bearer token; empty: send no token
	dropped *prometheus.CounterVec
	queue   chan *logspb.LogRecord
	done    chan struct{}
	stop    chan struct{}      // closed by Close; the queue itself is never closed, so a late Send cannot panic
	flush   chan chan struct{} // Flush requests
	once    sync.Once
	mu      sync.RWMutex // Send holds it shared while it queues; Close holds it to refuse later records
	closed  bool
	warn    time.Time // last logged send failure
}

// New starts an exporter for the collector at endpoint (host:port, no TLS, as the gateway's own export). service is
// the record's service.name. It does not connect until the first batch, so a collector that starts later is no problem.
//
// The collector accepts only calls with its bearer token. The token is read from the file that AMBIT_OTEL_TOKEN_FILE names, at
// every batch, because the kubelet replaces the file when the Secret changes. While the file is missing or empty nothing is
// sent and the batch is kept (the console makes the Secret a few seconds after a fresh install): records queue up behind it, and
// a full queue drops new ones as usual. A call that the collector refuses for its token (Unauthenticated) is not retried.
func New(endpoint, service string, dropped *prometheus.CounterVec) (*Exporter, error) {
	return newWithTokenFile(endpoint, service, dropped, os.Getenv(TokenFileEnv))
}

func newWithTokenFile(endpoint, service string, dropped *prometheus.CounterVec, tokenFile string) (*Exporter, error) {
	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	e := newExporter(service, dropped, Queue)
	e.conn, e.logs, e.token = conn, collogs.NewLogsServiceClient(conn), tokenFile
	go e.run()
	return e, nil
}

func newExporter(service string, dropped *prometheus.CounterVec, queue int) *Exporter {
	// Create every series at 0 now: a series that first appears at its first loss has no earlier sample, so
	// increase() would not see that loss and an alert on it would stay silent.
	for _, r := range []string{DropQueueFull, DropSendFailed, DropClosed} {
		dropped.WithLabelValues(r)
	}
	return &Exporter{service: service, dropped: dropped, queue: make(chan *logspb.LogRecord, queue), done: make(chan struct{}), stop: make(chan struct{}), flush: make(chan chan struct{})}
}

// Send queues rec. It returns at once.
func (e *Exporter) Send(rec *logspb.LogRecord) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed { // the worker has stopped or is about to; nothing would send this record
		e.dropped.WithLabelValues(DropClosed).Inc()
		return
	}
	select {
	case e.queue <- rec:
	default:
		e.dropped.WithLabelValues(DropQueueFull).Inc()
	}
}

// Flush sends what is queued now and returns when that is done (for tests and for a shutdown that must not lose records).
// It does nothing after Close.
func (e *Exporter) Flush() {
	ack := make(chan struct{})
	select {
	case e.flush <- ack:
		<-ack
	case <-e.done:
	}
}

// Close sends what is queued and stops. It waits at most Timeout: with the collector down every batch would take
// that long, and the process must still exit. Records not sent by then are lost, as when the collector is down.
func (e *Exporter) Close() {
	e.once.Do(func() {
		e.mu.Lock() // waits for Sends that are queuing now; the worker drains them after stop
		e.closed = true
		e.mu.Unlock()
		close(e.stop)
	})
	select {
	case <-e.done:
	case <-time.After(Timeout):
	}
	_ = e.conn.Close()
}

// batcher collects the queued records into batches of Batch and exports each full one.
type batcher struct {
	e     *Exporter
	batch []*logspb.LogRecord
}

// send exports what is collected, with retries when retry is true.
func (b *batcher) send(retry bool) {
	if len(b.batch) > 0 {
		b.e.export(b.batch, retry)
		b.batch = b.batch[:0]
	}
}

// add collects rec and exports the batch when it is full.
func (b *batcher) add(rec *logspb.LogRecord, retry bool) {
	if b.batch = append(b.batch, rec); len(b.batch) >= Batch {
		b.send(retry)
	}
}

// drain collects everything queued now; Flush and Close drain without retries.
func (b *batcher) drain(retry bool) {
	for {
		select {
		case rec := <-b.e.queue:
			b.add(rec, retry)
		default:
			return
		}
	}
}

func (e *Exporter) run() {
	defer close(e.done)
	tick := time.NewTicker(Flush)
	defer tick.Stop()
	b := &batcher{e: e}
	for {
		select {
		case rec := <-e.queue:
			b.add(rec, true)
		case <-tick.C:
			b.send(true)
		case ack := <-e.flush:
			b.drain(false)
			b.send(false)
			close(ack)
		case <-e.stop:
			b.drain(false)
			b.send(false)
			return
		}
	}
}

// retryable says whether a failed export can succeed when sent again: the collector is not reachable or not ready (the
// OTLP specification's list). A rejected batch (InvalidArgument and the like) would fail the same way again.
// ResourceExhausted is not on the list: the specification retries it only when the collector sends RetryInfo, and an
// oversized batch would fail again.
func retryable(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.Aborted, codes.Canceled, codes.OutOfRange, codes.DataLoss:
		return true
	}
	return false
}

// export sends batch. With retry, a failed export is tried again after RetryWait, then twice as long, up to Retries
// times; a stop during the wait ends the retries. The batch is dropped, and counted once, when the last try failed.
func (e *Exporter) export(batch []*logspb.LogRecord, retry bool) {
	req := &collogs.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		Resource:  &resourcepb.Resource{Attributes: []*commonpb.KeyValue{Str("service.name", e.service)}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: batch}},
	}}}
	var err error
	for try, wait := 0, RetryWait; ; try, wait = try+1, wait*2 {
		auth, ok := e.authorization(retry)
		if !ok { // no token, and none to wait for (Flush and Close do not wait): the batch cannot be sent
			err = status.Error(codes.Unauthenticated, "no collector token")
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), Timeout)
		if auth != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", auth)
		}
		_, err = e.logs.Export(ctx, req)
		cancel()
		if err == nil {
			return
		}
		if !retry || try >= Retries || !retryable(err) {
			break
		}
		select {
		case <-time.After(wait):
			select {
			case <-e.stop: // the timer and the stop were ready together: the stop wins
			default:
				continue
			}
		case <-e.stop: // Close must end within Timeout: no more tries
		}
		break
	}
	e.dropped.WithLabelValues(DropSendFailed).Add(float64(len(batch)))
	if time.Since(e.warn) > time.Minute { // one line a minute, not one per batch
		e.warn = time.Now()
		slog.Warn("records not delivered to the collector", "service", e.service, "dropped", len(batch), "err", err)
	}
}

// authorization is the header value of the next call: "" when no token file is configured, "Bearer <token>" otherwise. With a
// file that is missing or empty it waits for a token while wait is true (and returns false when Close comes first), and
// returns false at once when wait is false.
func (e *Exporter) authorization(wait bool) (string, bool) {
	if e.token == "" {
		return "", true
	}
	for {
		if b, err := os.ReadFile(e.token); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return "Bearer " + t, true
			}
		}
		if !wait {
			return "", false
		}
		select {
		case <-time.After(TokenWait):
		case <-e.stop:
			return "", false
		}
	}
}

// Str is a string attribute.
func Str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

// Record is an INFO log record at t with a string body.
func Record(t time.Time, body string, attrs ...*commonpb.KeyValue) *logspb.LogRecord {
	return &logspb.LogRecord{
		TimeUnixNano: uint64(t.UnixNano()), ObservedTimeUnixNano: uint64(t.UnixNano()),
		SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_INFO, SeverityText: "INFO",
		Body:       &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: body}},
		Attributes: attrs,
	}
}
