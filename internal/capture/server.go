package capture

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

// MaxMessage is the largest OTLP message the receiver accepts. The gateway cuts each text itself (first layer); a message over this
// limit makes the receiver refuse the whole batch of up to 512 spans, with no count (second layer, measured in P0).
const MaxMessage = 64 << 20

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
	// Budget is the memory the receiver may hold for texts that wait to be processed or written.
	Budget  int64
	Workers int
	Metrics *Metrics
	Now     func() time.Time

	inflight atomic.Int64 // bytes of text that wait to be processed
	pending  atomic.Int64 // bytes of sealed rows that wait to be written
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
	Received, Dropped, NotStored, Rows, Bytes, Calls, WriteErrors *prometheus.CounterVec
	QueueBytes                                                    prometheus.Gauge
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
		QueueBytes:  prometheus.NewGauge(prometheus.GaugeOpts{Name: "ambit_capture_queue_bytes", Help: "Text waiting to be processed or written."}),
	}
	reg.MustRegister(m.QueueBytes)
	return m
}

// GRPC returns the gRPC server of the receiver (TLS when creds is not nil).
func (s *Server) GRPC(creds credentials.TransportCredentials) *grpc.Server {
	// A few streams at a time: each export can be 64 MiB, and the text of all of them is held in memory.
	opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(MaxMessage), grpc.MaxConcurrentStreams(8)}
	if creds != nil {
		opts = append(opts, grpc.Creds(creds))
	}
	g := grpc.NewServer(opts...)
	collectortrace.RegisterTraceServiceServer(g, s)
	return g
}

// Start runs the workers and the writer. Stop them with Close, after the gRPC server has stopped taking exports.
func (s *Server) Start(ctx context.Context) {
	if s.Workers == 0 {
		s.Workers = 4
	}
	if s.Budget == 0 {
		s.Budget = 256 << 20
	}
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

// Close finishes the work that was accepted and writes it (the writer has 30 seconds per write), then returns. Call it after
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
				var size int64
				for _, f := range c.Fields {
					size += int64(len(f.Text))
				}
				if s.inflight.Add(size) > s.Budget {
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
	if s.pending.Add(size) > s.Budget {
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
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		err := s.Sink.Insert(wctx, batch)
		cancel()
		if err != nil {
			slog.Error("capture: write failed; the rows are lost", "rows", len(batch), "err", err)
			s.Metrics.WriteErrors.WithLabelValues().Inc()
			batch = batch[:0]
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
		batch = batch[:0]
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
