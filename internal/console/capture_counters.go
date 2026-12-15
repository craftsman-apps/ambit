package console

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	mCaptureFill = promauto.NewGaugeVec(prometheus.GaugeOpts{Name: "ambit_capture_window_fill_ratio",
		Help: "Stored content of a capture window as a part of capture.maxBytesPerWindow. The window stops at 1; AmbitCaptureWindowNearLimit fires at 0.8."}, []string{"window"})
	mCaptureLost = promauto.NewGaugeVec(prometheus.GaugeOpts{Name: "ambit_capture_lost_calls",
		Help: "Calls that were in scope of a capture window (the audit record carries the mark) and whose content never arrived."}, []string{"window"})
	mCaptureStops = promauto.NewCounter(prometheus.CounterOpts{Name: "ambit_capture_size_stops_total", Help: "Capture windows stopped at capture.maxBytesPerWindow."})
)

// querier is the part of a database that the counters job uses.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// noContentMCPMethods is the SQL list of the MCP methods whose requests store nothing, so that a record with the mark of a window and
// no row is not a lost call. Checked on a cluster (2026-12-11): a session of a person with initialize, notifications/initialized, ping,
// tools/list, resources/list, resources/templates/list, resources/read, prompts/list, prompts/get, completion/complete, logging/setLevel
// and two tools/call left rows for the two tools/call only.
const noContentMCPMethods = "'initialize', 'ping', 'tools/list', 'resources/list', 'resources/templates/list', 'resources/read', " +
	"'resources/subscribe', 'resources/unsubscribe', 'prompts/list', 'prompts/get', 'completion/complete', 'logging/setLevel'"

// CaptureCounters counts what each window holds (from ClickHouse, which only the console can read), writes it into the status of the
// window, stops a window that reached capture.maxBytesPerWindow, and counts the calls whose content never arrived: the access-log records
// that carry the in-scope mark (ambit.capture = window) and whose span.id is not in the capture table. agentgateway counts no failed
// or dropped spans, so this is where a loss shows (P0, 2026-12-08).
type CaptureCounters struct {
	DB       querier
	Windows  *CaptureWindows
	MaxBytes int64
	// Grace is how long a record may take to reach ClickHouse before a missing span counts as lost.
	Grace time.Duration
	// Keys tells which callers were erased from capture: their calls have no rows by design, so they are not lost (nil: every missing call counts).
	Keys *CaptureKeys
}

// Run counts every 30 seconds until ctx ends.
func (c *CaptureCounters) Run(ctx context.Context) {
	for {
		if err := c.Once(ctx); err != nil {
			slog.Warn("capture counters", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

// Once counts once.
func (c *CaptureCounters) Once(ctx context.Context) error {
	ws, err := c.Windows.Windows(ctx)
	if err != nil {
		return err
	}
	held, err := c.held(ctx)
	if err != nil {
		return fmt.Errorf("count the stored content: %w", err)
	}
	var errs []error
	erased := func(string) bool { return false }
	if c.Keys != nil {
		f, err := c.Keys.ErasedFilter(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("read the erased people (the lost calls are not counted this time): %w", err))
			erased = nil
		} else {
			erased = f
		}
	}
	for _, w := range ws {
		if w.Status.State == v1.CaptureDeleted {
			continue
		}
		h := held[w.Name]
		if err := c.Windows.SetCounts(ctx, w.Name, h.calls, h.bytes, h.people); err != nil {
			errs = append(errs, err)
		}
		if c.MaxBytes > 0 {
			mCaptureFill.WithLabelValues(w.Name).Set(float64(h.bytes) / float64(c.MaxBytes))
			if w.Status.State == v1.CaptureActive && h.bytes >= c.MaxBytes {
				switch err := c.Windows.Stop(ctx, w.Name, "ambit-console", fmt.Sprintf("size limit reached (%d bytes)", c.MaxBytes)); {
				case err == nil:
					mCaptureStops.Inc()
					slog.Warn("capture window stopped at its size limit", "window", w.Name, "bytes", h.bytes)
				case !errors.Is(err, ErrNotActive):
					errs = append(errs, err)
				}
			}
		}
		if erased == nil {
			continue
		}
		if lost, err := c.lost(ctx, w, erased); err != nil {
			errs = append(errs, err)
		} else {
			mCaptureLost.WithLabelValues(w.Name).Set(float64(lost))
		}
	}
	return errors.Join(errs...)
}

type held struct{ calls, bytes, people int64 }

// heldSQL counts what each window holds. A row counts its sealed bytes and capture.RowCost, the same as ambit-capture counts it.
func heldSQL() string {
	return fmt.Sprintf("SELECT `window`, uniqExact(step_id), sum(length(sealed)) + %d * count(), uniqExact(subject_hash) FROM %s GROUP BY `window`", capture.RowCost, capture.CaptureTable)
}

func (c *CaptureCounters) held(ctx context.Context) (map[string]held, error) {
	rows, err := c.DB.QueryContext(ctx, heldSQL())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]held{}
	for rows.Next() {
		var w string
		var h held
		if err := rows.Scan(&w, &h.calls, &h.bytes, &h.people); err != nil {
			return nil, err
		}
		out[w] = h
	}
	return out, rows.Err()
}

// lost counts the in-scope calls of the window whose span never reached the capture table. Calls that are younger than Grace are left out,
// and so are the calls of people who were erased from capture (erased says it for an email address): their rows were deleted, and nothing of
// them is stored again.
func (c *CaptureCounters) lost(ctx context.Context, w v1.CaptureWindow, erased func(email string) bool) (int64, error) {
	now := c.Windows.now()
	from, to := w.Spec.Start.Time, w.Spec.End.Time
	if limit := now.Add(-c.Grace); to.After(limit) {
		to = limit
	}
	// Rows expire (retention after the call) while the audit records stay: a call older than the retention has no row by design, so it
	// is not counted. An hour of margin keeps a row that is about to expire out of the count too.
	if earliest := now.Add(-w.Spec.Retention.Duration + time.Hour); from.Before(earliest) {
		from = earliest
	}
	if !to.After(from) {
		return 0, nil
	}
	// An MCP request of a method that stores nothing (initialize, notifications/*, ping, the lists) has the mark but no content: it is not
	// a lost call. Capture reads content only from llm.* and mcp.tool.* (capture.Content), so only tools/call and the LLM calls store any.
	// Only the methods named in noContentMCPMethods are left out: a record with another method, or with no method name, is counted.
	// An anti join, not "span.id NOT IN (SELECT ...)": on ClickHouse 26.3 the collector's otel_logs table has text indexes on the keys and
	// values of LogAttributes, and a NOT IN subquery on a LogAttributes value fails there with "Not-ready Set is passed as the second argument
	// for function 'notIn'" (code 49), so no loss was ever counted. A record without a span ID has no partner and is counted.
	const q = "SELECT l.email, count() FROM (SELECT LogAttributes['span.id'] AS sid, lower(LogAttributes['jwt.email']) AS email FROM otel_logs WHERE Timestamp >= fromUnixTimestamp64Nano(?) AND Timestamp < fromUnixTimestamp64Nano(?) " +
		"AND LogAttributes['" + capture.MarkAttr + "'] = ? AND NOT (LogAttributes['protocol'] = 'mcp' AND (startsWith(LogAttributes['mcp.method.name'], 'notifications/') OR LogAttributes['mcp.method.name'] IN (" + noContentMCPMethods + "))) ) AS l LEFT ANTI JOIN (SELECT DISTINCT step_id FROM " + capture.CaptureTable + " WHERE `window` = ?) AS c ON l.sid = c.step_id GROUP BY l.email"
	rows, err := c.DB.QueryContext(ctx, q, from.UnixNano(), to.UnixNano(), w.Name, w.Name)
	if err != nil {
		return 0, fmt.Errorf("count lost calls of %s: %w", w.Name, err)
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		var email string
		var count int64
		if err := rows.Scan(&email, &count); err != nil {
			return 0, err
		}
		if email == "" || !erased(email) {
			n += count
		}
	}
	return n, rows.Err()
}
