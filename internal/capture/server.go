package capture

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"
)

// MaxMessage is the largest OTLP message the receiver accepts. The gateway cuts each text itself (first layer); a message over this
// limit makes the receiver refuse the whole batch of up to 512 spans, with no count (second layer, measured in P0).
const MaxMessage = 64 << 20

// DefaultMemoryLimitMiB is the memory limit of the pod when none is set (the chart's default of capture.memoryLimitMiB).
const DefaultMemoryLimitMiB = 1024

// Reasons for a span or a write that is refused here and not in the window checks.
const (
	TooLarge  = "too large"      // the decoded size of the call is more than the whole text budget: no wait can help
	KeysStale = "keys not fresh" // the last successful read of the public keys is older than KeysMaxAge
)

// Limits are the memory the receiver may hold, derived from the memory limit of its pod. The rest of the limit is for the Go runtime,
// the cache of windows, the compressor and the masker; GOMEMLIMIT is 80 percent of it.
type Limits struct {
	Texts      int64 // decoded size (see textCost) of the texts that wait to be processed or are processed now: 20 percent
	Rows       int64 // sealed rows that wait to be written: 20 percent
	MaxMessage int   // the largest export read: the memory limit divided by 16, at most MaxMessage
	MaxExports int   // exports read at the same time: 20 percent of the memory limit divided by twice MaxMessage (the wire bytes and the decoded copy), from 2 to 16
}

// LimitsFor derives the limits from capture.memoryLimitMiB.
func LimitsFor(memoryLimitMiB int) Limits {
	if memoryLimitMiB <= 0 {
		memoryLimitMiB = DefaultMemoryLimitMiB
	}
	l := int64(memoryLimitMiB) << 20
	msg := min(int64(MaxMessage), l/16)
	return Limits{Texts: l / 5, Rows: l / 5, MaxMessage: int(msg), MaxExports: int(min(16, max(2, l/5/(2*msg))))}
}

// textCost is what a text costs while it waits and while it is masked. The masker decodes it into a tree (maskJSON): a string is held
// about 3 times (the tree, the list of texts, the masked copy), and every element of an array or object, most of all a number, about 160
// bytes more (the value, its box, the closure that puts a masked text back, and the entries of two lists). So an array of one-digit
// numbers costs about 85 times its size. A comma, a [ and a { are counted wherever they are, also in a string (a deep array of one
// element has no comma): the estimate may be too high, not too low.
func textCost(s string) int64 {
	return 4*int64(len(s)) + 160*int64(strings.Count(s, ",")+strings.Count(s, "[")+strings.Count(s, "{"))
}

// callOverhead is what a call costs besides its texts: the span, its attributes and the list of windows. A span with no text still
// waits in the queue, so it is counted.
const callOverhead = 1024

// callCost counts every string a waiting call holds. The email, agent, server, model and window strings are counted here and not cut in
// FromSpan: the email and the agent are the identity of the person (a cut one would give another subject and miss the erasure list), and
// the window and the server are matched against the windows before the cost is known. Each is held once in the call, so its length is added
// (the span ID and the call ID too: they are short, but they are strings of the call).
func callCost(c Call) int64 {
	n := int64(callOverhead) + int64(len(c.SpanID)+len(c.CallID)+len(c.Email)+len(c.Agent)+len(c.Server)+len(c.Model)+len(c.Window))
	for _, g := range c.Groups {
		n += int64(len(g)) + 16
	}
	for _, f := range c.Fields {
		n += textCost(f.Text)
	}
	return n
}

// RefusalLogEvery is the time between two log lines for the same reason of a refused connection.
const RefusalLogEvery = 10 * time.Second

// InsertTimeout is how long one write to ClickHouse may take. The write starts after the last check of the keys (fence), which accepts keys
// that are up to KeysMaxAge old: the two together stay under the 45 seconds that the console waits after an erasure.
const InsertTimeout = 20 * time.Second

// Server is the OTLP trace receiver. It answers an export at once and does the work behind it, so a slow masker or a ClickHouse that is
// down never holds the gateway; what it cannot keep up with it drops and counts.
type Server struct {
	collectortrace.UnimplementedTraceServiceServer
	Windows   Windows
	Processor *Processor
	Sink      Sink
	// MaxBytesPerWindow stops writing for a window that holds this much (compressed and sealed). Stored returns what each window holds
	// already (the console counts it from ClickHouse); the receiver adds what it wrote itself since.
	MaxBytesPerWindow int64
	Stored            func(window string) int64
	// Limits are the memory budgets; the zero value means LimitsFor(DefaultMemoryLimitMiB).
	Limits  Limits
	Workers int
	Metrics *Metrics
	Now     func() time.Time
	Log     *slog.Logger // for the refused connections; nil: the default logger

	inflight atomic.Int64 // bytes of text that wait to be processed
	pending  atomic.Int64 // bytes of sealed rows that wait to be written
	exports  atomic.Int64 // exports that are being read
	closed   atomic.Bool
	work     chan work
	rows     chan []Row
	mu       sync.Mutex
	written  map[string]int64
	wg       sync.WaitGroup
	done     chan struct{}
}

type work struct {
	call    Call
	windows []string
	size    int64
}

// Metrics are the counters the alerts and the loss check use.
type Metrics struct {
	Received, Dropped, NotStored, Rows, Bytes, Calls, WriteErrors, Refused *prometheus.CounterVec
	QueueBytes                                                             prometheus.Gauge

	ConnectionsRefused *prometheus.CounterVec // handshakes that failed, by reason (refused.go)
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	c := func(name, help string, labels ...string) *prometheus.CounterVec {
		v := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
		reg.MustRegister(v)
		return v
	}
	m := &Metrics{
		Received:    c("ambit_capture_spans_received_total", "Spans the receiver read."),
		Dropped:     c("ambit_capture_spans_dropped_total", "Spans that were dropped and not stored, by reason.", "reason"),
		NotStored:   c("ambit_capture_texts_not_stored_total", "Texts that were not stored, by reason (masking failed, no key, size limit).", "reason"),
		Rows:        c("ambit_capture_rows_written_total", "Rows written to ClickHouse."),
		Bytes:       c("ambit_capture_bytes_written_total", "Bytes of sealed content written, by window.", "window"),
		Calls:       c("ambit_capture_calls_stored_total", "Calls stored, by window.", "window"),
		WriteErrors: c("ambit_capture_write_errors_total", "Writes to ClickHouse that failed; the rows of the write are lost."),
		Refused:     c("ambit_capture_exports_refused_total", "Exports refused before they were read because the receiver was busy, by reason; the sender may send them again.", "reason"),
		QueueBytes:  prometheus.NewGauge(prometheus.GaugeOpts{Name: "ambit_capture_queue_bytes", Help: "Text waiting to be processed or written."}),
	}
	reg.MustRegister(m.QueueBytes)
	m.ConnectionsRefused = c("ambit_capture_connections_refused_total", "Connections refused at the TLS handshake, by reason (no certificate, unknown CA, expired, other).", "reason")
	return m
}

// GRPC returns the gRPC server of the receiver (TLS when creds is not nil).
func (s *Server) GRPC(creds credentials.TransportCredentials) *grpc.Server {
	// A few streams at a time: each export can be MaxMessage, and the text of all of them is held in memory. tap refuses an export
	// before its message is read when the receiver is busy.
	s.defaults()
	opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(s.Limits.MaxMessage), grpc.MaxConcurrentStreams(8), grpc.InTapHandle(s.tap), grpc.StatsHandler(slotStats{}),
		// A connection lives about 10 minutes (jitter and grace: up to 11.5): a new one is checked against the CA as it is then (a client certificate is checked at the handshake only).
		grpc.KeepaliveParams(keepalive.ServerParameters{MaxConnectionAge: 10 * time.Minute, MaxConnectionAgeGrace: 30 * time.Second})}
	if creds != nil {
		// Each failed handshake is counted and logged (rate limited): the receiver refuses a client without the right certificate, and an
		// operator must be able to see it (#911).
		opts = append(opts, grpc.Creds(refusalCreds{creds, newRefusals(s.Metrics, s.Log, RefusalLogEvery, time.Now)}))
	}
	g := grpc.NewServer(opts...)
	collectortrace.RegisterTraceServiceServer(g, s)
	return g
}

func (s *Server) defaults() {
	if s.Limits == (Limits{}) {
		s.Limits = LimitsFor(DefaultMemoryLimitMiB)
	}
}

// busy says that the receiver has no room for more now: the texts or the rows that wait are over three quarters of their budget.
func (s *Server) busy() bool {
	return s.inflight.Load() > s.Limits.Texts/4*3 || s.pending.Load() > s.Limits.Rows/4*3
}

// tap runs when an export starts, before its message is read. It refuses the export, so that nothing is read for it, when the
// receiver is busy or already reads as many exports as its memory allows. The code is Unavailable, which an OTLP exporter may send again.
func (s *Server) tap(ctx context.Context, info *tap.Info) (context.Context, error) {
	if info.FullMethodName != collectortrace.TraceService_Export_FullMethodName { // the receiver has no other method: no place is taken for a call it cannot answer
		return ctx, status.Error(codes.Unimplemented, "ambit-capture takes trace exports only")
	}
	if s.busy() {
		s.Metrics.Refused.WithLabelValues("busy").Inc()
		return ctx, status.Error(codes.Unavailable, "ambit-capture is busy")
	}
	if s.exports.Add(1) > int64(s.Limits.MaxExports) {
		s.exports.Add(-1)
		s.Metrics.Refused.WithLabelValues("too many exports").Inc()
		return ctx, status.Error(codes.Unavailable, "ambit-capture reads as many exports as it can")
	}
	slot := &exportSlot{s: s}
	// The slot is given back when the RPC has ended (slotStats), that is after the handler has returned: a client that sends a whole message
	// and resets the stream must not free it while Export still holds the message. A stream that ends before gRPC has started the RPC gives
	// it back here.
	context.AfterFunc(ctx, func() {
		if !slot.began.Load() {
			slot.release()
		}
	})
	return context.WithValue(ctx, exportSlotKey{}, slot), nil
}

type exportSlotKey struct{}

// exportSlot is the place of one export among the exports that are read at the same time; it is given back once.
type exportSlot struct {
	s     *Server
	began atomic.Bool // gRPC has started the RPC: the end of the RPC gives the slot back
	once  sync.Once
}

func (e *exportSlot) release() { e.once.Do(func() { e.s.exports.Add(-1) }) }

// slotStats keeps the slot of an export until its RPC has ended: stats.End comes after the handler has returned.
type slotStats struct{}

func (slotStats) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context { return ctx }
func (slotStats) HandleConn(context.Context, stats.ConnStats)                       {}
func (slotStats) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	if slot, ok := ctx.Value(exportSlotKey{}).(*exportSlot); ok {
		slot.began.Store(true)
	}
	return ctx
}
func (slotStats) HandleRPC(ctx context.Context, st stats.RPCStats) {
	if _, ok := st.(*stats.End); ok {
		if slot, ok := ctx.Value(exportSlotKey{}).(*exportSlot); ok {
			slot.release()
		}
	}
}

// keysFresh says that the public keys were read lately (Keys that cannot go stale, such as the ones of a test, are always fresh).
func (s *Server) keysFresh() bool {
	f, ok := s.Processor.Keys.(interface{ Fresh() bool })
	return !ok || f.Fresh()
}

// Start runs the workers and the writer. Stop them with Close, after the gRPC server has stopped taking exports.
func (s *Server) Start(ctx context.Context) {
	if s.Workers == 0 {
		s.Workers = 4
	}
	s.defaults()
	if s.Now == nil {
		s.Now = time.Now
	}
	s.work = make(chan work, 4096)
	s.rows = make(chan []Row, 256)
	s.written = map[string]int64{}
	s.done = make(chan struct{})
	for i := 0; i < s.Workers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for w := range s.work { // until Close
				s.process(ctx, w)
			}
		}()
	}
	go func() { s.write(ctx); close(s.done) }()
}

// Close finishes the work that was accepted and writes it (the writer has InsertTimeout per write), then returns. Call it after
// grpc.Server.GracefulStop: nothing may be sent to the receiver after it.
func (s *Server) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	close(s.work)
	s.wg.Wait()
	close(s.rows)
	<-s.done
}

// Export reads the spans, checks each one against the windows, and queues the calls to process. It never fails an export because of
// content: a span that fails a check is dropped and counted.
func (s *Server) Export(_ context.Context, req *collectortrace.ExportTraceServiceRequest) (*collectortrace.ExportTraceServiceResponse, error) {
	var rejected int64
	if s.closed.Load() {
		return nil, status.Error(codes.Unavailable, "ambit-capture is stopping")
	}
	for _, rs := range req.GetResourceSpans() {
		for _, ss := range rs.GetScopeSpans() {
			for _, span := range ss.GetSpans() {
				s.Metrics.Received.WithLabelValues().Add(1)
				c := FromSpan(span)
				ws, reason := Matching(s.Windows, c)
				if reason != "" {
					s.Metrics.Dropped.WithLabelValues(reason).Inc()
					rejected++
					continue
				}
				size := callCost(c)
				if size > s.Limits.Texts { // refused, not decoded: it could never be held
					s.Metrics.Dropped.WithLabelValues(TooLarge).Inc()
					rejected++
					continue
				}
				if s.inflight.Add(size) > s.Limits.Texts {
					s.inflight.Add(-size)
					s.Metrics.Dropped.WithLabelValues("overloaded").Inc()
					rejected++
					continue
				}
				names := make([]string, len(ws))
				for i, w := range ws {
					names[i] = w.Name
				}
				select {
				case s.work <- work{call: c, windows: names, size: size}:
					s.Metrics.QueueBytes.Set(float64(s.inflight.Load()))
				default:
					s.inflight.Add(-size)
					s.Metrics.Dropped.WithLabelValues("overloaded").Inc()
					rejected++
				}
			}
		}
	}
	resp := &collectortrace.ExportTraceServiceResponse{}
	if rejected > 0 {
		resp.PartialSuccess = &collectortrace.ExportTracePartialSuccess{RejectedSpans: rejected}
	}
	return resp, nil
}

func (s *Server) process(ctx context.Context, w work) {
	defer func() { s.Metrics.QueueBytes.Set(float64(s.inflight.Add(-w.size))) }()
	if !s.keysFresh() { // the erasure markers may be missing: store nothing until the keys are read again
		s.Metrics.Dropped.WithLabelValues(KeysStale).Inc()
		return
	}
	active, _ := s.Windows.Active() // the windows as they are now: one may have been stopped while the call waited
	byName := map[string]int{}
	for i := range active {
		byName[active[i].Name] = i
	}
	var ws []*v1.CaptureWindow
	for _, name := range w.windows {
		i, ok := byName[name]
		if !ok {
			s.Metrics.Dropped.WithLabelValues(UnknownWindow).Inc()
			continue
		}
		if s.full(active[i].Name) {
			s.Metrics.NotStored.WithLabelValues("size limit").Inc()
			continue
		}
		ws = append(ws, &active[i])
	}
	if len(ws) == 0 {
		return
	}
	res := s.Processor.Process(ctx, w.call, ws)
	if res.Dropped != "" {
		s.Metrics.Dropped.WithLabelValues(res.Dropped).Inc()
		return
	}
	for i := 0; i < res.Failed; i++ {
		s.Metrics.NotStored.WithLabelValues(NoteMaskingFailed).Inc()
	}
	for _, r := range res.Rows {
		if r.Note == NoteNoKey {
			s.Metrics.NotStored.WithLabelValues(NoteNoKey).Inc()
		}
	}
	if len(res.Rows) == 0 {
		return
	}
	var size int64
	for _, r := range res.Rows {
		size += int64(len(r.Sealed)) + 256 // the sealed text and the other columns
	}
	if s.pending.Add(size) > s.Limits.Rows {
		s.pending.Add(-size)
		s.Metrics.Dropped.WithLabelValues("overloaded").Inc()
		return
	}
	select {
	case s.rows <- res.Rows:
	default:
		s.pending.Add(-size)
		s.Metrics.Dropped.WithLabelValues("overloaded").Inc()
	}
}

// full says that a window holds its limit already.
func (s *Server) full(window string) bool {
	if s.MaxBytesPerWindow <= 0 {
		return false
	}
	s.mu.Lock()
	n := s.written[window]
	s.mu.Unlock()
	if s.Stored != nil && s.Stored(window) > n {
		n = s.Stored(window)
	}
	return n >= s.MaxBytesPerWindow
}

// fence is the last check before rows are written: rows wait up to a second in a batch, and in that time a window may have been stopped,
// ended or deleted (its keys are destroyed and its rows deleted, and a late row would stay), or a person may have been erased. Such rows
// are dropped and counted. The rows of one window and person are all kept or all dropped, so a reference never points to a dropped row.
func (s *Server) fence(batch []Row) []Row {
	if !s.keysFresh() { // the same check as in process: the batch waited, and the keys may have gone stale since
		s.Metrics.Dropped.WithLabelValues(KeysStale).Add(float64(len(batch)))
		return nil
	}
	active, _ := s.Windows.Active()
	live := make(map[string]bool, len(active))
	for i := range active {
		live[active[i].Name] = true
	}
	kept := make([]Row, 0, len(batch))
	for _, r := range batch {
		switch {
		case !live[r.Window]:
			s.Metrics.Dropped.WithLabelValues(UnknownWindow).Inc()
		case s.Processor.Keys.Erased(r.SubjectHash):
			s.Metrics.Dropped.WithLabelValues(Erased).Inc()
		default:
			kept = append(kept, r)
		}
	}
	return kept
}

// write sends the rows to ClickHouse in batches. A failed write loses its rows (nothing is kept on disk) and is counted; the loss
// check of the console finds the calls whose spans never arrived in the table.
func (s *Server) write(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var batch []Row
	flush := func() {
		if len(batch) == 0 {
			return
		}
		var size int64
		for _, r := range batch {
			size += int64(len(r.Sealed)) + 256
		}
		defer func() { s.pending.Add(-size) }()
		batch = s.fence(batch)
		if len(batch) == 0 {
			return
		}
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), InsertTimeout)
		err := s.Sink.Insert(wctx, batch)
		cancel()
		if err != nil {
			slog.Error("capture: write failed; the rows are lost", "rows", len(batch), "err", err)
			s.Metrics.WriteErrors.WithLabelValues().Inc()
			batch = nil // not batch[:0]: the sealed rows must not stay reachable after their budget was given back
			return
		}
		s.Processor.Commit(batch) // only now can a later prompt point to these messages
		calls := map[string]map[string]bool{}
		for _, r := range batch {
			s.Metrics.Rows.WithLabelValues().Inc()
			s.Metrics.Bytes.WithLabelValues(r.Window).Add(float64(len(r.Sealed)))
			s.mu.Lock()
			s.written[r.Window] += int64(len(r.Sealed)) + RowCost
			s.mu.Unlock()
			if calls[r.Window] == nil {
				calls[r.Window] = map[string]bool{}
			}
			calls[r.Window][r.StepID] = true
		}
		for w, steps := range calls {
			s.Metrics.Calls.WithLabelValues(w).Add(float64(len(steps)))
		}
		batch = nil
	}
	for {
		select {
		case rows, ok := <-s.rows:
			if !ok { // Close: everything accepted is in batch
				flush()
				return
			}
			batch = append(batch, rows...)
			if len(batch) >= 2000 {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}
