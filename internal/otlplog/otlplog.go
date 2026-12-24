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
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// TokenFileEnv names the variable that holds the path of the file with the collector's bearer token (the chart mounts the Secret
// ambit-otel-collector-token and sets it on every sender). With it unset, calls carry no token (a local run or a test).
const TokenFileEnv = "AMBIT_OTEL_TOKEN_FILE"

const (
	Queue = 5000 // records held (queued or in the batch being sent); a full queue drops the new record
	// QueueBytes limits the bytes held (queued or in the batch being sent, proto.Size): an access snapshot can be 1 MiB,
	// so a queue limited by record count alone would not fit in a sender's memory. A drop for this limit counts as queue_full.
	QueueBytes = 16 << 20
	// HydraQueueBytes is QueueBytes for the public Hydra front, whose container has a 64 MiB memory limit.
	HydraQueueBytes = 8 << 20
	// HydraPublicService is the service name of the public Hydra front's sender (it selects HydraQueueBytes).
	HydraPublicService = "ambit-hydra-public"
	Batch              = 100 // records in one export call
	// BatchBytes ends a batch before it reaches the gRPC receive limit of 4 MiB (the request wrapper adds a little).
	// A record larger than this cannot go out alone and is dropped as queue_full when it is queued.
	BatchBytes = 3 << 20
	Flush      = time.Second     // longest wait before a partly filled batch is sent
	Timeout    = 5 * time.Second // one export call, and the longest Close

	// closeMargin leaves the last part of Timeout to count the records a Close cannot send before it returns.
	closeMargin = 100 * time.Millisecond
	// closeResetInterval is how often Close resets gRPC's reconnect wait while a closing export waits for a
	// collector that comes back.
	closeResetInterval = 500 * time.Millisecond
)

// queuedRecord is a record in the queue with its serialized size, counted against QueueBytes while it waits.
type queuedRecord struct {
	rec  *logspb.LogRecord
	size int
}

// RetryWait is the wait before the first retry; each retry waits twice as long as the one before, up to 8 times
// RetryWait, then every 8 times RetryWait. A variable so that tests can shorten it.
var RetryWait = time.Second

// RetryWindow is how long a periodic or full-batch export is tried again. A variable so that tests can shorten it.
var RetryWindow = 60 * time.Second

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
// kept is dropped and counted in Dropped. A batch whose export fails is tried again for RetryWindow (waits 1, 2, 4, 8 s,
// then every 8 s), so a collector that restarts or is briefly away does not lose a record. Flush sends once; Close tries
// again until its Timeout is over.
type Exporter struct {
	conn         *grpc.ClientConn
	logs         collogs.LogsServiceClient
	service      string
	token        string // path of the file with the collector's bearer token; empty: send no token
	dropped      *prometheus.CounterVec
	queue        chan queuedRecord
	heldBytes    atomic.Int64 // bytes held: queued plus the batch being sent
	heldRecords  atomic.Int64 // records held: queued plus the batch being sent
	queueBytes   int64        // 16 MiB, or 8 MiB for the public Hydra front
	queueRecords int64        // Queue (or the queue size of a test)
	done         chan struct{}
	stop         chan struct{}      // closed by Close; the queue itself is never closed, so a late Send cannot panic
	flush        chan chan struct{} // Flush requests
	once         sync.Once
	mu           sync.RWMutex // Send holds it shared while it queues; Close holds it to refuse later records
	closed       bool
	closeAt      time.Time // Close returns by then; closeDeadline is when retries stop
	// closeDeadline is written before stop is closed and read only after the channel says it is closed.
	closeDeadline time.Time
	// callCtx is the parent of every export call; Close cancels it at closeDeadline, so a call that is in progress
	// gets its full timeout (and is not sent again while the collector may have it) but never outlives Close's retry window.
	callCtx       context.Context
	cancelExports context.CancelFunc
	warn          time.Time // last logged send failure
}

// New starts an exporter for the collector at endpoint (host:port, no TLS, as the gateway's own export). service is
// the record's service.name. It does not connect until the first batch, so a collector that starts later is no problem.
//
// The collector accepts only calls with its bearer token. The token is read from the file that AMBIT_OTEL_TOKEN_FILE names, at
// every batch, because the kubelet replaces the file when the Secret changes. While the file is missing or empty nothing is
// sent; a batch waits for the token until its retry window is over (RetryWindow, or Close's deadline on a stop), then is
// dropped and counted, and records queue up behind it (a full queue drops new ones as usual). A call that the collector
// refuses for its token (Unauthenticated) is not retried.
func New(endpoint, service string, dropped *prometheus.CounterVec) (*Exporter, error) {
	return newWithTokenFile(endpoint, service, dropped, os.Getenv(TokenFileEnv))
}

func newWithTokenFile(endpoint, service string, dropped *prometheus.CounterVec, tokenFile string) (*Exporter, error) {
	return newWithTokenFileOptions(endpoint, service, dropped, tokenFile)
}

// newWithTokenFileOptions is newWithTokenFile with extra gRPC options (a test observes connection attempts with a
// dialer). The production options are always first.
func newWithTokenFileOptions(endpoint, service string, dropped *prometheus.CounterVec, tokenFile string, extra ...grpc.DialOption) (*Exporter, error) {
	// gRPC's own reconnect wait grows to 120 s and is not reset by a failed call. Keep it at 2 s, and reset it before
	// every export attempt below, so a batch still reaches a collector that comes back during Close's 5 s window.
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: time.Second, Multiplier: 1.6, Jitter: 0.2, MaxDelay: 2 * time.Second},
			MinConnectTimeout: 20 * time.Second,
		}),
	}
	opts = append(opts, extra...)
	conn, err := grpc.NewClient(endpoint, opts...)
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
	callCtx, cancelExports := context.WithCancel(context.Background())
	limitBytes := int64(QueueBytes)
	if service == HydraPublicService {
		limitBytes = HydraQueueBytes
	}
	return &Exporter{service: service, dropped: dropped, queue: make(chan queuedRecord, queue), queueRecords: int64(queue),
		queueBytes: limitBytes, done: make(chan struct{}), stop: make(chan struct{}), flush: make(chan chan struct{}),
		callCtx: callCtx, cancelExports: cancelExports}
}

// Send queues rec. It returns at once.
func (e *Exporter) Send(rec *logspb.LogRecord) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed { // the worker has stopped or is about to; nothing would send this record
		e.dropped.WithLabelValues(DropClosed).Inc()
		return
	}
	if !e.enqueue(rec) {
		e.dropped.WithLabelValues(DropQueueFull).Inc()
	}
}

// enqueue puts rec in the queue if both its record count and its bytes have room. Records already in the batch being
// sent count too. It returns false when the queue is full or rec cannot fit in a batch; the caller counts the drop as
// queue_full.
func (e *Exporter) enqueue(rec *logspb.LogRecord) bool {
	size := proto.Size(rec)
	if int64(size) > e.queueBytes || size > BatchBytes {
		return false
	}
	if e.heldBytes.Add(int64(size)) > e.queueBytes {
		e.heldBytes.Add(-int64(size))
		return false
	}
	if e.heldRecords.Add(1) > e.queueRecords {
		e.heldRecords.Add(-1)
		e.heldBytes.Add(-int64(size))
		return false
	}
	select {
	case e.queue <- queuedRecord{rec: rec, size: size}:
		return true
	default:
		e.heldRecords.Add(-1)
		e.heldBytes.Add(-int64(size))
		return false
	}
}

// release removes records that have been sent or dropped from the held totals.
func (e *Exporter) release(records, bytes int) {
	e.heldRecords.Add(-int64(records))
	e.heldBytes.Add(-int64(bytes))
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

// Close sends what is queued and stops. It tries a failed batch again until Timeout is over and returns within Timeout:
// with the collector down the process must still exit. Records not sent by then are lost, and counted as send_failed.
func (e *Exporter) Close() {
	e.once.Do(func() {
		e.mu.Lock() // waits for Sends that are queuing now; the worker drains them after stop
		e.closed = true
		now := time.Now()
		e.closeAt = now.Add(Timeout)
		e.closeDeadline = e.closeAt.Add(-closeMargin)
		e.mu.Unlock()
		close(e.stop)
		// A call in progress is not cancelled now: the collector may already have the batch. It may finish within
		// its own timeout; this cancels it at closeDeadline, so it never outlives the Close retry window.
		deadline := e.closeDeadline
		time.AfterFunc(time.Until(deadline), e.cancelExports)
	})
	e.mu.RLock()
	closeAt := e.closeAt
	e.mu.RUnlock()
	ticker := time.NewTicker(closeResetInterval)
	defer ticker.Stop()
	deadline := time.NewTimer(time.Until(closeAt))
	defer deadline.Stop()
wait:
	for {
		select {
		case <-e.done:
			break wait
		case <-deadline.C:
			break wait
		case <-ticker.C:
			if e.conn != nil {
				e.conn.ResetConnectBackoff()
			}
		}
	}
	e.cancelExports()
	_ = e.conn.Close()
}

// batcher collects the queued records into batches of up to Batch records and BatchBytes bytes and exports each full one.
type batcher struct {
	e             *Exporter
	batch         []*logspb.LogRecord
	batchBytes    int
	retryDeadline time.Time // zero: each export gets a fresh RetryWindow; Close sets one deadline for all its batches
}

// send exports what is collected, with retries when retry is true, and returns its records to the queue budget.
func (b *batcher) send(retry bool) {
	if len(b.batch) > 0 {
		records, bytes := len(b.batch), b.batchBytes
		b.e.export(b.batch, retry, b.retryDeadline)
		clear(b.batch)
		b.batch = b.batch[:0]
		b.batchBytes = 0
		b.e.release(records, bytes)
	}
}

// add collects item and exports the batch when it is full by count or bytes. A batch ends before adding a record that
// would make it larger than BatchBytes, so a batch of 1 MiB access snapshots stays under the gRPC receive limit.
func (b *batcher) add(item queuedRecord, retry bool) {
	if item.size > BatchBytes { // enqueue refuses such a record; keep the held totals right if it ever gets here
		b.e.release(1, item.size)
		b.e.dropped.WithLabelValues(DropQueueFull).Inc()
		return
	}
	if len(b.batch) > 0 && b.batchBytes+item.size > BatchBytes {
		b.send(retry)
	}
	b.batch = append(b.batch, item.rec)
	b.batchBytes += item.size
	if len(b.batch) >= Batch || b.batchBytes >= BatchBytes {
		b.send(retry)
	}
}

// drain collects everything queued now. Flush sends the queue without retries; Close tries it again until its deadline.
func (b *batcher) drain(retry bool) {
	for !b.e.isClosing() {
		select {
		case item := <-b.e.queue:
			b.add(item, retry)
		default:
			return
		}
	}
}

// stop drains the batch and the rest of the queue until Close's deadline; a batch that cannot be sent by then is
// dropped and counted.
func (b *batcher) stop() {
	b.retryDeadline = b.e.closeDeadline // written before stop was closed
	if len(b.batch) > 0 {
		b.send(true)
	}
	for {
		select {
		case item := <-b.e.queue:
			b.add(item, true)
		default:
			b.send(true)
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
		case item := <-e.queue:
			b.add(item, true)
		case <-tick.C:
			b.send(true)
		case ack := <-e.flush:
			b.drain(false)
			if e.isClosing() {
				// Close started during the Flush: let stop send the batch and the rest with retries until its deadline.
				b.stop()
				close(ack)
				return
			}
			b.send(false)
			close(ack)
		case <-e.stop:
			b.stop()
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

// export sends batch. With retry, a failed export is tried again for RetryWindow (or deadline when set): after the
// waits RetryWait, 2*RetryWait, 4*RetryWait and 8*RetryWait, every 8*RetryWait. When Close starts, the batch and the
// queue get one shared deadline (Close's Timeout, minus closeMargin) and the waits start again at RetryWait; a normal
// 60 s deadline of the batch no longer applies. Waiting for the token file has the same deadline. The batch is dropped,
// and counted once, when the last try failed or the collector rejected records in PartialSuccess (see result).
func (e *Exporter) export(batch []*logspb.LogRecord, retry bool, deadline time.Time) {
	req := &collogs.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		Resource:  &resourcepb.Resource{Attributes: []*commonpb.KeyValue{Str("service.name", e.service)}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: batch}},
	}}}
	var err error
	if retry && deadline.IsZero() {
		deadline = time.Now().Add(RetryWindow)
	}
	wait, maxWait := RetryWait, 8*RetryWait
	closing := false
	for {
		if retry {
			e.applyClose(&closing, &wait, &deadline)
			if !time.Now().Before(deadline) {
				err = status.Error(codes.DeadlineExceeded, "the retry window is over")
				break
			}
		}
		auth, ok := e.authorization(retry, deadline)
		if !ok {
			err = status.Error(codes.Unauthenticated, "no collector token")
			break
		}
		if retry {
			// The token wait may have seen Close start; use its deadline for the call as well.
			e.applyClose(&closing, &wait, &deadline)
			if !time.Now().Before(deadline) {
				err = status.Error(codes.DeadlineExceeded, "the retry window is over")
				break
			}
		}
		waitReady := false
		if _, closeDeadline := e.closingState(); !closeDeadline.IsZero() {
			// While closing, wait for the connection until Close's deadline instead of failing fast; a collector
			// that opens during Close's window must get the batch.
			waitReady = true
			deadline = closeDeadline
		}
		timeout := Timeout
		if retry && !deadline.IsZero() {
			if left := time.Until(deadline); left < timeout {
				timeout = left
			}
		}
		if waitReady {
			if left := time.Until(deadline); left < timeout {
				timeout = left
			}
		}
		if timeout <= 0 {
			err = status.Error(codes.DeadlineExceeded, "the retry window is over")
			break
		}
		ctx, cancel := context.WithTimeout(e.callCtx, timeout)
		if auth != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", auth)
		}
		if e.conn != nil {
			// gRPC may be waiting in a long reconnect backoff after an outage; make this try dial now.
			e.conn.ResetConnectBackoff()
		}
		var resp *collogs.ExportLogsServiceResponse
		var callErr error
		if waitReady {
			resp, callErr = e.logs.Export(ctx, req, grpc.WaitForReady(true))
		} else {
			resp, callErr = e.logs.Export(ctx, req)
		}
		cancel()
		if callErr == nil {
			if resp != nil {
				if ps := resp.GetPartialSuccess(); ps != nil && ps.GetRejectedLogRecords() > 0 {
					rejected := ps.GetRejectedLogRecords()
					e.dropped.WithLabelValues(DropSendFailed).Add(float64(rejected))
					if time.Since(e.warn) > time.Minute {
						e.warn = time.Now()
						slog.Warn("records rejected by the collector", "service", e.service, "rejected", rejected, "err", ps.GetErrorMessage())
					}
				}
			}
			return
		}
		err = callErr
		if !retry || !retryable(err) {
			break
		}
		// Decide closing state once here too, and calculate the deadline and wait again from it; a Close that starts
		// after this check closes stop, which wakes the select below (or the loop top applies it after the timer).
		closingNow := e.applyClose(&closing, &wait, &deadline)
		now := time.Now()
		if !now.Before(deadline) {
			break
		}
		left := deadline.Sub(now)
		if closingNow && wait >= left {
			// Keep time for another try before Close's deadline instead of waiting the rest of the window away.
			if left < 2*time.Millisecond {
				break
			}
			wait = left / 2
		}
		d := wait
		if d > left {
			d = left
		}
		if d <= 0 {
			break
		}
		timer := time.NewTimer(d)
		if closingNow {
			<-timer.C // e.stop is closed: wait until the shared deadline (d is capped to it), not past it
		} else {
			select {
			case <-timer.C:
			case <-e.stop:
				timer.Stop()
				continue // loop top sets Close's deadline and resets the wait
			}
		}
		if wait < maxWait {
			wait *= 2
			if wait > maxWait {
				wait = maxWait
			}
		}
	}
	e.dropped.WithLabelValues(DropSendFailed).Add(float64(len(batch)))
	if time.Since(e.warn) > time.Minute { // one line a minute, not one per batch
		e.warn = time.Now()
		slog.Warn("records not delivered to the collector", "service", e.service, "dropped", len(batch), "err", err)
	}
}

// applyClose is the one place that decides the connection is closing. When Close has started it switches the batch to
// Close's shared deadline (even if the batch's own 60 s deadline is earlier) and resets the wait to RetryWait. It
// returns whether Close has started.
func (e *Exporter) applyClose(closing *bool, wait *time.Duration, deadline *time.Time) bool {
	c, cd := e.closingState()
	if !c {
		return false
	}
	if !*closing {
		*closing = true
		*wait = RetryWait
	}
	*deadline = cd
	return true
}

func (e *Exporter) closingState() (bool, time.Time) {
	select {
	case <-e.stop:
		return true, e.closeDeadline // written before stop was closed
	default:
		return false, time.Time{}
	}
}

func (e *Exporter) isClosing() bool {
	c, _ := e.closingState()
	return c
}

// authorization is the header value of the next call: "" when no token file is configured, "Bearer <token>" otherwise.
// With a token file it never returns a header without a token. With wait (a retried batch), it looks again for a
// missing or empty file until deadline, and keeps waiting at Close until Close's shared deadline; a Close does not give
// the batch up at once. With wait false (Flush) it returns false at once when there is no token.
func (e *Exporter) authorization(wait bool, deadline time.Time) (string, bool) {
	if e.token == "" {
		return "", true
	}
	read := func() string {
		if b, err := os.ReadFile(e.token); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return "Bearer " + t
			}
		}
		return ""
	}
	closing := false
	for {
		if c, cd := e.closingState(); c {
			closing = true
			deadline = cd
		}
		if auth := read(); auth != "" {
			return auth, true
		}
		if !wait {
			return "", false
		}
		now := time.Now()
		if !deadline.IsZero() && !now.Before(deadline) {
			return "", false
		}
		d := TokenWait
		if !deadline.IsZero() {
			if left := deadline.Sub(now); d > left {
				d = left
			}
		}
		if d <= 0 {
			return "", false
		}
		timer := time.NewTimer(d)
		if closing {
			<-timer.C
		} else {
			select {
			case <-timer.C:
			case <-e.stop:
				timer.Stop()
				// loop top switches to Close's deadline and keeps waiting for the token until then
			}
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
