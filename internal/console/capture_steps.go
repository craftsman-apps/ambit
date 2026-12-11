package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// The Sessions side of capture: which steps and sessions have stored content (the lock), the steps of a session for a download, and the
// reach figure of the start form. Everything here reads counts and IDs; the content itself is read by CaptureConsole.Access only.

// captureReady says whether the capture table exists (it is made when capture is turned on; it stays when capture is turned off). The answer
// is kept for a minute: the Sessions list asks on every page.
func (a *Audit) captureReady(ctx context.Context) bool {
	a.capMu.Lock()
	defer a.capMu.Unlock()
	if time.Since(a.capChecked) < time.Minute {
		return a.capReady
	}
	rows, err := a.DB.QueryContext(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", capture.CaptureTable)
	if err != nil {
		return a.capReady // keep the last answer; a failed check is tried again at the next page
	}
	defer rows.Close()
	var n uint64
	if rows.Next() {
		_ = rows.Scan(&n)
	}
	a.capReady, a.capChecked = n > 0, time.Now()
	return a.capReady
}

// capturedSQL is the condition {cap} of the card query: the call has stored content that has not expired. "0" without a capture table.
func (a *Audit) capturedSQL(ctx context.Context, rows []SessionRow) string {
	if len(rows) == 0 || !a.captureReady(ctx) {
		return "0"
	}
	lo, hi := rows[0].key.from, rows[0].key.to
	for _, r := range rows {
		lo, hi = min(lo, r.key.from), max(hi, r.key.to)
	}
	return fmt.Sprintf("span_id != '' AND span_id IN (SELECT step_id FROM %s WHERE ts >= fromUnixTimestamp64Nano(%d, 'UTC') AND ts <= fromUnixTimestamp64Nano(%d, 'UTC') AND note IN ('', '%s') AND expires_at > now())",
		capture.CaptureTable, lo-int64(time.Hour), hi+int64(time.Hour), capture.NoteReference)
}

// markCaptured sets Captured and CaptureWindow on the steps that have stored content. A failure leaves the steps unmarked (the replay is
// still there; the page then shows no content panel) and is logged.
func (a *Audit) markCaptured(ctx context.Context, steps []SessionStep) {
	if len(steps) == 0 || !a.captureReady(ctx) {
		return
	}
	ids := make([]string, 0, len(steps))
	lo, hi := steps[0].ts, steps[0].ts
	for _, s := range steps {
		if validSpanID(s.SpanID) {
			ids = append(ids, chQuote(s.SpanID))
		}
		if s.ts.Before(lo) {
			lo = s.ts
		}
		if s.ts.After(hi) {
			hi = s.ts
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"max_execution_time": 10, "log_comment": "ambit-sessions-captured"})),
		fmt.Sprintf("SELECT step_id, argMin(`window`, ts) FROM %s WHERE step_id IN (%s) AND ts >= fromUnixTimestamp64Nano(%d, 'UTC') AND ts <= fromUnixTimestamp64Nano(%d, 'UTC') AND note IN ('', '%s') AND expires_at > now() GROUP BY step_id",
			capture.CaptureTable, strings.Join(ids, ","), lo.UnixNano()-int64(time.Hour), hi.UnixNano()+int64(time.Hour), capture.NoteReference))
	if err != nil {
		slog.Warn("sessions: stored content of steps", "err", err)
		return
	}
	defer rows.Close()
	win := map[string]string{}
	for rows.Next() {
		var id, w string
		if rows.Scan(&id, &w) == nil {
			win[id] = w
		}
	}
	for i := range steps {
		if w, ok := win[steps[i].SpanID]; ok {
			steps[i].Captured, steps[i].CaptureWindow = true, w
		}
	}
}

// AuditSteps is CaptureSteps on the audit store.
type AuditSteps struct{ A *Audit }

var _ CaptureSteps = AuditSteps{}

// Session reads the steps of the session at address ("group/value/start", the tail of the replay's address), without the other calls of the actor.
func (s AuditSteps) Session(ctx context.Context, address string) ([]SessionStep, bool, error) {
	parts := strings.Split(address, "/")
	if len(parts) != 3 {
		return nil, false, errors.New("the session address is group/value/start")
	}
	grp, ok := sessionGroups[parts[0]]
	if !ok {
		return nil, false, errors.New("the group of the session address is not known")
	}
	value, err := sessionValue(parts[1])
	if err != nil {
		return nil, false, err
	}
	start, err := time.Parse(time.RFC3339Nano, parts[2])
	if err != nil || !timeInRange(start, time.Now()) {
		return nil, false, errors.New("the start of the session address is not a time")
	}
	ans, found, err := s.A.session(ctx, parts[0], grp, value, start.UTC(), false)
	if err != nil || !found {
		return nil, false, err
	}
	return ans.Steps, true, nil
}

// StepsBySpan reads steps by span ID.
func (s AuditSteps) StepsBySpan(ctx context.Context, spans []string, from, to time.Time) (map[string]SessionStep, error) {
	ids := make([]string, 0, len(spans))
	for _, id := range spans {
		if validSpanID(id) {
			ids = append(ids, chQuote(id))
		}
	}
	out := map[string]SessionStep{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.A.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"max_execution_time": 30, "log_comment": "ambit-capture-steps"})),
		fmt.Sprintf("SELECT %s FROM %s WHERE span_id IN (%s) AND ts >= fromUnixTimestamp64Nano(%d, 'UTC') AND ts < fromUnixTimestamp64Nano(%d, 'UTC')", stepColumns, stepsTable,
			strings.Join(ids, ","), from.UnixNano(), to.UnixNano()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps, err := scanSteps(rows)
	if err != nil {
		return nil, err
	}
	for _, st := range steps {
		st.Time = st.ts.UTC().Format(sessionTime)
		out[st.SpanID] = st
	}
	return out, nil
}

// Reach counts the people and calls of the last 7 days in the Usage summary that a scope would have captured. A person or a group scope
// includes the agents of the person (their keys carry the owner's email and groups); a model scope is the model that served the call.
func (s AuditSteps) Reach(ctx context.Context, scope v1.CaptureScope, wire map[string]string) (int64, int64, error) {
	kind, values := scopeKindValues(scope)
	var cond string
	switch kind {
	case "people":
		cond, values = "lower(email) IN {v:Array(String)}", lowerAll(values)
	case "groups":
		cond = "hasAny(JSONExtract(groups, 'Array(String)'), {v:Array(String)})"
	case "agents":
		cond = "agent IN {v:Array(String)}"
	case "servers":
		cond = "kind = 'mcp' AND server IN {v:Array(String)}"
	case "models":
		cond = "kind = 'llm' AND model IN {v:Array(String)}"
		names := make([]string, 0, len(values))
		for _, m := range values {
			if w := wire[m]; w != "" {
				names = append(names, w)
			}
		}
		values = names
	default:
		return 0, 0, errors.New("no scope")
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = chQuote(v)
	}
	rows, err := s.A.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"v": "[" + strings.Join(quoted, ",") + "]"}),
		clickhouse.WithSettings(clickhouse.Settings{"max_execution_time": 10, "log_comment": "ambit-capture-reach"})),
		"SELECT uniqExact(if(email != '', email, if(subject != '', subject, key_id))), sum(calls) FROM "+callsTable+" WHERE day >= today() - 6 AND kind IN ('llm', 'mcp') AND "+cond)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var people, calls int64
	if rows.Next() {
		var p, c uint64
		if err := rows.Scan(&p, &c); err != nil {
			return 0, 0, err
		}
		people, calls = int64(p), int64(c)
	}
	return people, calls, rows.Err()
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = strings.ToLower(v)
	}
	return out
}
