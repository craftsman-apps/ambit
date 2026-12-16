package console

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/auditsql"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ambit_steps_v1 has one row for each call (a "step"): the narrow table behind the Sessions API (steps_api.go). A materialized
// view fills it from otel_logs, like ambit_calls_daily_v3 (usage_store.go), and it counts THE SAME CALLS as Usage: gateway
// records (ambit.kind is empty) whose MCP method is empty or tools/call, with the outcome of the Audit filter. Protocol
// messages (initialize, tools/list) are not steps.
//
// THIS TABLE HOLDS PERSONAL DATA: the person's email and the key ID. It follows evidence.retention, like ambit_calls_daily_v3
// (docs/compliance.md and docs/offboarding.md say so, with the statements that delete one person's rows).
//
// The columns are public: customers with ClickHouse access may read them. client_session holds the hash the collector wrote
// (16 hex characters, never the raw ID).
//
// History. A materialized view fills only new rows, and otel_logs has no insert time. So the view is created with a
// cutover: its SELECT takes only records with Timestamp >= the cutover (the time of its creation, read from ClickHouse), and
// the one-time backfill (below) takes only records with Timestamp < the cutover. The two ranges do not overlap, so no call is
// counted twice. A record whose Timestamp is before the cutover but that reaches otel_logs later than stepsGrace after it is in
// neither range; that is the one limit of the count.
const (
	stepsTable = "ambit_steps_v1"
	stepsView  = stepsTable + "_mv"
	// stepsState holds the backfill's progress (key, value, time of the write). It holds no personal data.
	stepsState = "ambit_steps_state_v1"
	// stepsCutoverTag starts the comment of the view; the rest is the cutover, UTC, as ClickHouse prints it.
	stepsCutoverTag = "cutover="
	stepsRevTag     = ";rev="
	stepsTimeLayout = "2006-01-02 15:04:05.999999999"
	// stepsBackfillDays is how far back the backfill copies (the retention, when it is shorter).
	stepsBackfillDays = 30
)

// stepsGrace is how long the backfill waits after the cutover before it reads the cutover day, so records that arrive a little
// late (the collector sends in batches) are copied. It is a variable for the tests.
var stepsGrace = 2 * time.Minute

// stepsLead is how far after the time of the server the view's cutover is (a variable for the tests).
var stepsLead = time.Minute

var (
	mStepsDays = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_steps_backfill_days_total",
		Help: "Days the one-time backfill of ambit_steps_v1 has finished (done) or failed on (failed)."}, []string{"result"})
	mStepsRows = promauto.NewCounter(prometheus.CounterOpts{Name: "ambit_steps_backfill_rows_total",
		Help: "Rows the one-time backfill has written to ambit_steps_v1."})
	mStepsPending = promauto.NewGauge(prometheus.GaugeOpts{Name: "ambit_steps_backfill_pending_days",
		Help: "Days the one-time backfill of ambit_steps_v1 still has to copy; 0 when it is done."})
)

// stepsSelect is the SELECT of the view and of the backfill; where narrows the records (a leading AND).
func stepsSelect(where string) string { return stepsSelectWith(where, "") }

// stepsSelectWith is stepsSelect with columns appended to its SELECT (for joins to the rows, outside the view).
func stepsSelectWith(where, extra string) string {
	return auditsql.With(`{classify},
     ` + callDurationSQL + ` AS c_dur,
     ` + callModelSQL + ` AS c_call_model,
     LogAttributes['jwt.email'] AS c_email,
     LogAttributes['ambit.key_id'] AS c_key,
     LogAttributes['ambit.agent'] AS c_agent,
     ` + callKindSQL + ` AS c_kind,
     if(LogAttributes['ambit.session.client'] != '', LogAttributes['ambit.session.client'], LogAttributes['ambit.session.mcp']) AS c_session
SELECT Timestamp AS ts,
       -- who made the call: the agent, else the key, else the person, else the token's subject
       multiIf(c_agent != '', c_agent, c_key != '', c_key, c_email != '', c_email, LogAttributes['jwt.sub']) AS actor,
       multiIf(c_agent != '', 'agent', c_key != '', 'key', c_email != '' OR LogAttributes['jwt.sub'] != '', 'person', 'none') AS actor_kind,
       c_email AS email, c_key AS key_id, c_agent AS agent, LogAttributes['ambit.identity'] AS identity,
       LogAttributes['jwt.groups'] AS groups, LogAttributes['ambit.ingress'] AS ingress,
       c_session AS client_session,
       multiIf(LogAttributes['ambit.session.client'] != '', 'client', LogAttributes['ambit.session.mcp'] != '', 'mcp', '') AS session_source,
       c_kind AS kind,
       -- the part of the model name before the first /, for a model request
       if(c_kind = 'llm' AND position(c_call_model, '/') > 0, substring(c_call_model, 1, position(c_call_model, '/') - 1), '') AS provider,
       c_call_model AS model,
       if(LogAttributes['ambit.router'] = c_call_model, '', LogAttributes['ambit.router']) AS router,
       LogAttributes['mcp.target'] AS server, LogAttributes['gen_ai.tool.name'] AS tool,
       ` + callOutcomeSQL + ` AS outcome,
       LogAttributes['ambit.refusal'] AS refusal, LogAttributes['ambit.limit'] AS limit_hit,
       c_status AS status, toInt32OrZero(LogAttributes['mcp.error.code']) AS mcp_error_code,
       ` + promptGuardSQL + ` AS prompt_guard,
       toUInt32(least(c_dur, 4294967295)) AS duration_ms,
       toUInt32OrZero(LogAttributes['gen_ai.usage.input_tokens']) AS input_tokens,
       toUInt32OrZero(LogAttributes['gen_ai.usage.output_tokens']) AS output_tokens,
       toUInt32OrZero(LogAttributes['ambit.request_bytes']) AS request_bytes,
       LogAttributes['ambit.call_id'] AS call_id, LogAttributes['span.id'] AS span_id,
       LogAttributes['ambit.agent_mode'] AS agent_mode, LogAttributes['ambit.platform_declared'] AS platform,
       LogAttributes['ambit.session.program'] AS client_program,
       LogAttributes['jwt.sub'] AS subject` + extra + `
FROM otel_logs
WHERE ` + callRowsSQL + where)
}

// stepsViewSelect is the SELECT of the view: the calls from the cutover on.
func stepsViewSelect(cutover string) string {
	return stepsSelect(" AND Timestamp >= " + stepsTimeSQL(cutover))
}

// stepsViewRevision is a short hash of the view's SELECT, kept in its comment after the cutover (like callsViewRevision for the
// Usage view, #565): the view stores the class of a call when its record arrives, so a change of the shared rules (refused,
// failed, kind, the guard's words) must reach the view of an installed console too.
func stepsViewRevision() string {
	h := sha256.Sum256([]byte(stepsViewSelect("{cutover}")))
	return hex.EncodeToString(h[:8])
}

// stepsViewComment is the comment of the view: "cutover=<time>;rev=<hash>".
func stepsViewComment(cutover string) string {
	return stepsCutoverTag + cutover + stepsRevTag + stepsViewRevision()
}

// stepsCutoverSQL is a ClickHouse time literal of one cutover or bound.
func stepsTimeSQL(t string) string { return "toDateTime64('" + t + "', 9, 'UTC')" }

// stepsDDL are the statements that create ambit_steps_v1, its view and the state table; days is the retention in whole days and
// cutover the view's first record time (a UTC time as ClickHouse prints it). The sort order (actor, ts) makes the sessions of one
// actor a few blocks; the day partitions bound a period.
func stepsDDL(days int, cutover string) []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS ` + stepsTable + ` (
  ts DateTime64(9, 'UTC'),
  actor String, actor_kind LowCardinality(String),
  email String, key_id String, agent LowCardinality(String), identity LowCardinality(String),
  groups String, ingress LowCardinality(String),
  client_session String, session_source LowCardinality(String),
  kind LowCardinality(String), provider LowCardinality(String), model LowCardinality(String),
  router LowCardinality(String), server LowCardinality(String), tool String,
  outcome LowCardinality(String), refusal LowCardinality(String), limit_hit LowCardinality(String),
  status LowCardinality(String), mcp_error_code Int32, prompt_guard String,
  duration_ms UInt32, input_tokens UInt32, output_tokens UInt32, request_bytes UInt32,
  call_id String, span_id String,
  agent_mode LowCardinality(String), platform LowCardinality(String), client_program LowCardinality(String), subject String
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(ts)
ORDER BY (actor, ts)
TTL toDateTime(ts) + INTERVAL ` + fmt.Sprint(days) + ` DAY`,
		// A table that an earlier console made lacks the columns of 0.8.0 (agent mode, platform, client program) and of 0.9.0 (subject):
		// its rows keep subject empty until the one-time subject fill updates them in place, and new rows fill it. Before the view's SELECT is
		// replaced (ensureStepsView).
		`ALTER TABLE ` + stepsTable + ` ADD COLUMN IF NOT EXISTS agent_mode LowCardinality(String), ADD COLUMN IF NOT EXISTS platform LowCardinality(String), ADD COLUMN IF NOT EXISTS client_program LowCardinality(String), ADD COLUMN IF NOT EXISTS subject String`,
		`CREATE TABLE IF NOT EXISTS ` + stepsState + ` (key String, value String, at DateTime64(3, 'UTC')) ENGINE = MergeTree ORDER BY (key, at)`,
		`CREATE MATERIALIZED VIEW IF NOT EXISTS ` + stepsView + ` TO ` + stepsTable + ` AS
` + stepsViewSelect(cutover) + ` COMMENT '` + stepsViewComment(cutover) + `'`,
	}
}

func stepsTTL(days int) string {
	return fmt.Sprintf("ALTER TABLE %s MODIFY TTL toDateTime(ts) + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0", stepsTable, days)
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// stepsNow is the time of the ClickHouse server plus one minute, as the view's cutover. The lead covers the seconds between
// reading the time and creating the view: a record of that time would be too new for the backfill and too early for the view.
// The backfill waits for the cutover (and stepsGrace) before it reads anything, so it takes those records. A database object without QueryRowContext (the fake
// of a unit test) gives the console's clock.
func stepsNow(ctx context.Context, db execer) string {
	if q, ok := db.(queryer); ok {
		var s string
		if q.QueryRowContext(ctx, `SELECT toString(now64(9, 'UTC') + INTERVAL `+fmt.Sprint(int(stepsLead.Seconds()))+` SECOND)`).Scan(&s) == nil {
			return s
		}
	}
	return time.Now().UTC().Add(stepsLead).Format(stepsTimeLayout)
}

// stepsClock is the time of the ClickHouse server (the cutover is in its clock, not in the console's); the console's clock when
// the server does not answer.
func stepsClock(ctx context.Context, db any) time.Time {
	if q, ok := db.(queryer); ok {
		var t time.Time
		if q.QueryRowContext(ctx, `SELECT now64(9, 'UTC')`).Scan(&t) == nil {
			return t.UTC()
		}
	}
	return time.Now().UTC()
}

// ensureSteps creates ambit_steps_v1, its view and its state table, and sets the retention. Safe to run again: the view keeps
// the cutover of its first creation.
func ensureSteps(ctx context.Context, db execer, days int) error {
	return ensureStepsAt(ctx, db, days, stepsNow(ctx, db))
}

// ensureStepsAt is ensureSteps with the cutover a new view gets (the tests make one that takes every record).
func ensureStepsAt(ctx context.Context, db execer, days int, cutover string) error {
	fresh := false
	if q, ok := db.(queryer); ok {
		var n uint64
		if err := q.QueryRowContext(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = '"+stepsTable+"'").Scan(&n); err == nil {
			fresh = n == 0
		}
	}
	stmts := append(stepsDDL(days, cutover), stepsTTL(days))
	for _, q := range stmts {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(q, "\n", 2)[0], err)
		}
	}
	if err := ensureStepsView(ctx, db); err != nil {
		return err
	}
	if fresh { // a new table and view fill subject from the start, so there are no rows without it to re-derive
		return stepsStatePut(ctx, db, stateSubjectDone, stepsSubjectDone)
	}
	return nil
}

// ensureStepsView replaces the SELECT of the view when the revision in its comment is not the console's, keeping the cutover.
// Rows in the table keep the class they were stored with; new rows follow the new rules. ALTER ... MODIFY QUERY is one step, so
// no record is missed. A database object without QueryRowContext (the fake of a unit test) is not checked.
func ensureStepsView(ctx context.Context, db execer) error {
	q, ok := db.(queryer)
	if !ok {
		return nil
	}
	_, cs, rev, err := stepsCutoverRev(ctx, q)
	if err != nil {
		return err
	}
	want := stepsViewRevision()
	if rev == want {
		return nil
	}
	slog.Info("replacing the SELECT of the steps view", "view", stepsView, "from", rev, "to", want)
	for _, s := range []string{"ALTER TABLE " + stepsView + " MODIFY QUERY " + stepsViewSelect(cs), "ALTER TABLE " + stepsView + " MODIFY COMMENT '" + stepsViewComment(cs) + "'"} {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(s, "\n", 2)[0], err)
		}
	}
	return nil
}

// stepsCutover reads the cutover from the comment of the view: the time its records start.
func stepsCutover(ctx context.Context, db queryer) (time.Time, string, error) {
	t, cs, _, err := stepsCutoverRev(ctx, db)
	return t, cs, err
}

// stepsCutoverRev also gives the revision of the view's SELECT ("" for a comment without one).
func stepsCutoverRev(ctx context.Context, db queryer) (time.Time, string, string, error) {
	var c string
	if err := db.QueryRowContext(ctx, `SELECT comment FROM system.tables WHERE database = currentDatabase() AND name = '`+stepsView+`'`).Scan(&c); err != nil {
		return time.Time{}, "", "", fmt.Errorf("read the cutover of %s: %w", stepsView, err)
	}
	rest, ok := strings.CutPrefix(c, stepsCutoverTag)
	if !ok {
		return time.Time{}, "", "", fmt.Errorf("the comment of %s has no cutover: %q", stepsView, c)
	}
	s, rev, _ := strings.Cut(rest, stepsRevTag)
	t, err := time.ParseInLocation(stepsTimeLayout, s, time.UTC)
	if err != nil {
		return time.Time{}, "", "", fmt.Errorf("the cutover of %s: %w", stepsView, err)
	}
	return t, s, rev, nil
}

// state reads the latest value of a key of the state table; "" when it has none.
func stepsStateGet(ctx context.Context, db queryer, key string) (string, error) {
	var v string
	err := db.QueryRowContext(ctx, `SELECT argMax(value, at) FROM `+stepsState+` WHERE key = '`+key+`'`).Scan(&v)
	return v, err
}

func stepsStatePut(ctx context.Context, db execer, key, value string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO `+stepsState+` (key, value, at) VALUES ('`+key+`', '`+value+`', now64(3, 'UTC'))`)
	return err
}

const (
	stateFrom = "backfill_from" // the first time the backfill covers
	stateDay  = "backfill_day"  // "<last finished day>|<cutover>|<days covered>": the checkpoint
	stateDone = "backfill_done" // the cutover, when the whole backfill is finished

	stateSubjectFrom = "subject_from" // "<first day>|<last day>": the days the one-time subject fill covers
	stateSubjectDay  = "subject_day"  // "<last finished day>": the checkpoint
	stateSubjectDone = "subject_done" // "subject-1", when the subject fill is finished (or was never needed)
	stepsSubjectDone = "subject-1"
)

// StepsHistory says from when ambit_steps_v1 has calls and whether the backfill is still running. ok is false when the table
// does not exist yet.
func (a *Audit) StepsHistory(ctx context.Context) (since time.Time, filling, ok bool, err error) {
	cut, cs, err := stepsCutover(ctx, a.DB)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, false, nil // no view yet
	}
	if err != nil {
		return time.Time{}, false, false, err
	}
	since = cut
	if v, err := stepsStateGet(ctx, a.DB, stateFrom); err == nil && v != "" {
		if t, err := time.ParseInLocation(stepsTimeLayout, strings.SplitN(v, "|", 2)[0], time.UTC); err == nil && strings.HasSuffix(v, "|"+cs) {
			since = t
		}
	}
	done, err := stepsStateGet(ctx, a.DB, stateDone)
	return since, done != cs, true, err
}

// BackfillSteps copies the calls before the view's cutover into ambit_steps_v1: the last stepsBackfillDays days (the retention,
// when it is shorter), one UTC day at a time, oldest first. It is safe to run again and to stop at any time.
//
//   - The view takes records from the cutover on, the backfill only records before it: no call is counted twice, whatever is
//     inserted while it runs.
//   - A finished day is written to the state table (the checkpoint). A run after a crash goes on after it. A day that is not
//     finished is replaced, not added to: its rows are deleted first.
//   - It waits for the cutover and stepsGrace after it before it reads the first day (late records of any day).
func (a *Audit) BackfillSteps(ctx context.Context, retentionDays int) error {
	cut, cs, err := stepsCutover(ctx, a.DB)
	if err != nil {
		return err
	}
	if done, err := stepsStateGet(ctx, a.DB, stateDone); err != nil {
		return err
	} else if done == cs {
		mStepsPending.Set(0)
		return nil
	}
	n := min(stepsBackfillDays, retentionDays)
	cutDay := cut.Truncate(24 * time.Hour)
	first := cutDay.AddDate(0, 0, -n) // n whole days back from the cutover need the UTC day n days before it too
	// written once, not on every retry (the state table has no TTL)
	wantFrom := first.Format(stepsTimeLayout) + "|" + cs
	if have, err := stepsStateGet(ctx, a.DB, stateFrom); err != nil {
		return err
	} else if have != wantFrom {
		if err := stepsStatePut(ctx, a.DB, stateFrom, wantFrom); err != nil {
			return err
		}
	}
	next := first
	if v, err := stepsStateGet(ctx, a.DB, stateDay); err != nil {
		return err
	} else if parts := strings.Split(v, "|"); len(parts) == 3 && parts[1] == cs && parts[2] == strconv.Itoa(n) { // a checkpoint of another span (the retention changed) starts again
		if t, err := time.Parse("2006-01-02", parts[0]); err == nil && !t.Before(first) {
			next = t.AddDate(0, 0, 1)
		}
	}
	mStepsPending.Set(float64(max(0, int(cutDay.Sub(next).Hours()/24)+1)))
	// Records of the last minutes before the cutover may still be on their way from the collector (it sends in batches), on any
	// day the first copy reads: it starts when the grace has passed.
	if wait := cut.Add(stepsGrace).Sub(stepsClock(ctx, a.DB)); wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	for day := next; !day.After(cutDay); day = day.AddDate(0, 0, 1) {
		end := day.AddDate(0, 0, 1)
		if cut.Before(end) {
			end = cut
		}
		rows, err := a.backfillDay(ctx, day, end, day.Equal(cutDay))
		if err != nil {
			mStepsDays.WithLabelValues("failed").Inc()
			return fmt.Errorf("backfill of %s: %w", day.Format("2006-01-02"), err)
		}
		if err := stepsStatePut(ctx, a.DB, stateDay, day.Format("2006-01-02")+"|"+cs+"|"+strconv.Itoa(n)); err != nil {
			return err
		}
		mStepsDays.WithLabelValues("done").Inc()
		mStepsRows.Add(float64(rows))
		mStepsPending.Set(float64(max(0, int(cutDay.Sub(day).Hours()/24))))
		slog.Info("steps backfill: day copied", "day", day.Format("2006-01-02"), "rows", rows, "daysLeft", int(cutDay.Sub(day).Hours()/24))
	}
	slog.Info("steps backfill finished", "from", first.Format("2006-01-02"), "cutover", cs)
	return stepsStatePut(ctx, a.DB, stateDone, cs)
}

// stepsKeyCols are the columns that identify one call row for joins to otel_logs: the call's time and the attributes that do not
// depend on the outcome rules (a row written by an older console keeps the class it was stored with), and not subject (the row
// being filled has it empty, while the raw record has it). sipHash128 of their values is the key.
const stepsKeyCols = `ts, actor, email, key_id, agent, identity, groups, ingress, client_session, session_source, kind, provider, model, router, server, tool, call_id, span_id, input_tokens, output_tokens, request_bytes`

// stepsMapName is a unique name of a temporary Join-engine table of a copy or an erasure (one per run, so two console
// replicas never share or replace each other's map).
func stepsMapName(prefix string) (string, error) {
	b := make([]byte, 6)
	if _, err := crand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// stepsCurrentDatabase is the database of the connection (as an identifier) and a literal for joinGet, which wants the
// table of the map with its database in a string argument (an unqualified name is looked up in default, not in the current one).
func stepsCurrentDatabase(ctx context.Context, db querier) (ident, literal string, err error) {
	rows, err := db.QueryContext(ctx, "SELECT currentDatabase()")
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	var name string
	if rows.Next() {
		if err := rows.Scan(&name); err != nil {
			return "", "", err
		}
	} else if err := rows.Err(); err != nil {
		return "", "", err
	}
	ident = chIdentifier(name)
	literal = strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(ident)
	return ident, literal, nil
}

func stepsDropMap(ctx context.Context, db execer, qualified string) {
	if _, err := db.ExecContext(context.WithoutCancel(ctx), "DROP TABLE IF EXISTS "+qualified+" SYNC"); err != nil {
		slog.Warn("steps: a temporary map table could not be dropped", "table", qualified, "err", err)
	}
}

// BackfillStepSubjects fills the subject column of the rows already in ambit_steps_v1 (whole table, bounded only by its
// retention TTL) from otel_logs, in place: one ALTER UPDATE per UTC day, fed by a temporary Join-engine table that maps the
// hash of the call row's columns (without subject) to LogAttributes['jwt.sub'] of the record. An UPDATE never inserts a row,
// so it cannot bring back a row that an erasure deleted, whenever the erasure ran; it is safe to run twice, on two console
// replicas at once, and while the view writes new calls (those already carry subject, and the UPDATE touches only rows with
// subject = ”). It is one-time: a checkpoint in the state table lets a restart go on at the next day, and the done mark
// makes a second run do nothing.
func (a *Audit) BackfillStepSubjects(ctx context.Context, _ int) error {
	if done, err := stepsStateGet(ctx, a.DB, stateSubjectDone); err != nil {
		return err
	} else if done == stepsSubjectDone {
		mStepsPending.Set(0)
		return nil
	}
	// The UTC days that have a row without a subject (all retained days, not only 30).
	rows, err := a.DB.QueryContext(ctx, "SELECT DISTINCT toString(toDate(ts, 'UTC')) FROM "+stepsTable+" WHERE subject = '' ORDER BY 1")
	if err != nil {
		return err
	}
	var days []time.Time
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return err
		}
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			rows.Close()
			return err
		}
		days = append(days, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(days) == 0 { // every row has its subject already (or there are no rows)
		mStepsPending.Set(0)
		return stepsStatePut(ctx, a.DB, stateSubjectDone, stepsSubjectDone)
	}
	first, last := days[0], days[len(days)-1]
	window := first.Format("2006-01-02") + "|" + last.Format("2006-01-02")
	if have, err := stepsStateGet(ctx, a.DB, stateSubjectFrom); err != nil {
		return err
	} else if have != window {
		if err := stepsStatePut(ctx, a.DB, stateSubjectFrom, window); err != nil {
			return err
		}
	}
	next := first
	if v, err := stepsStateGet(ctx, a.DB, stateSubjectDay); err != nil {
		return err
	} else if v != "" {
		if t, err := time.Parse("2006-01-02", v); err == nil {
			next = t.AddDate(0, 0, 1)
		}
	}
	pending := 0
	for _, day := range days {
		if !day.Before(next) {
			pending++
		}
	}
	mStepsPending.Set(float64(pending))
	for _, day := range days {
		if day.Before(next) {
			continue
		}
		rows, err := a.fillSubjectDay(ctx, day, day.AddDate(0, 0, 1))
		if err != nil {
			mStepsDays.WithLabelValues("failed").Inc()
			return fmt.Errorf("subject fill of %s: %w", day.Format("2006-01-02"), err)
		}
		if err := stepsStatePut(ctx, a.DB, stateSubjectDay, day.Format("2006-01-02")); err != nil {
			return err
		}
		mStepsDays.WithLabelValues("done").Inc()
		mStepsRows.Add(float64(rows))
		pending = max(0, pending-1)
		mStepsPending.Set(float64(pending))
		slog.Info("steps subjects backfill: day filled", "day", day.Format("2006-01-02"), "rows", rows, "daysLeft", pending)
	}
	mStepsPending.Set(0)
	slog.Info("steps subjects backfill finished", "from", first.Format("2006-01-02"), "to", last.Format("2006-01-02"))
	return stepsStatePut(ctx, a.DB, stateSubjectDone, stepsSubjectDone)
}

// fillSubjectDay updates subject in place for the rows of [day, end) that lack it, from the records of the same day in
// otel_logs. A temporary Join-engine table maps the row key (sipHash128 of stepsKeyCols) to the record's jwt.sub; the
// ALTER UPDATE touches only rows with subject = ” and a subject in the map. Two runs at once write the same value; a row
// deleted by an erasure before or during the update is never inserted again; a row the view writes while the update runs
// already has its subject and is not touched.
func (a *Audit) fillSubjectDay(ctx context.Context, day, end time.Time) (int64, error) {
	lo, hi := stepsTimeSQL(day.Format(stepsTimeLayout)), stepsTimeSQL(end.Format(stepsTimeLayout))
	mapName, err := stepsMapName("ambit_steps_subject_map_")
	if err != nil {
		return 0, err
	}
	db, dbLit, err := stepsCurrentDatabase(ctx, a.DB)
	if err != nil {
		return 0, err
	}
	qualified := db + "." + mapName
	if _, err := a.DB.ExecContext(ctx, "CREATE TABLE "+qualified+" (k FixedString(16), subject String) ENGINE = Join(ANY, LEFT, k)"); err != nil {
		return 0, err
	}
	drop := true
	defer func() {
		if drop {
			stepsDropMap(ctx, a.DB, qualified)
		}
	}()
	joinName := dbLit + "." + mapName
	q := "INSERT INTO " + qualified + " SELECT sipHash128(" + stepsKeyCols + "), subject FROM (" +
		stepsSelect(" AND Timestamp >= "+lo+" AND Timestamp < "+hi) + ") WHERE subject != ''"
	if _, err := a.DB.ExecContext(ctx, q); err != nil {
		return 0, err
	}
	var mapped uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+qualified).Scan(&mapped); err != nil || mapped == 0 {
		return 0, err
	}
	key := "sipHash128(" + stepsKeyCols + ")"
	upd := "ALTER TABLE " + stepsTable + " UPDATE subject = joinGet('" + joinName + "', 'subject', " + key + ")" +
		" WHERE subject = '' AND ts >= " + lo + " AND ts < " + hi + " AND joinGet('" + joinName + "', 'subject', " + key + ") != ''" +
		" SETTINGS mutations_sync = 2, max_threads = 2"
	if _, err := a.DB.ExecContext(ctx, upd); err != nil {
		drop = false // a mutation that keeps running needs its map; the next run makes a new one
		return 0, err
	}
	var rows uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE ts >= "+lo+" AND ts < "+hi+" AND subject != ''").Scan(&rows); err != nil {
		return 0, err
	}
	return int64(rows), nil
}

// backfillDay replaces the rows of [day, end) with a copy from otel_logs. The days before the cutover day hold only backfilled
// rows (the view writes from the cutover on), so the partition is dropped; the cutover day also holds live rows, which are all
// at or after the cutover, so only the rows before it are deleted.
func (a *Audit) backfillDay(ctx context.Context, day, end time.Time, cutoverDay bool) (int64, error) {
	lo, hi := stepsTimeSQL(day.Format(stepsTimeLayout)), stepsTimeSQL(end.Format(stepsTimeLayout))
	if err := stepsNoCopyRunning(ctx, a.DB); err != nil {
		return 0, err
	}
	if cutoverDay {
		if _, err := a.DB.ExecContext(ctx, `ALTER TABLE `+stepsTable+` DELETE WHERE ts >= `+lo+` AND ts < `+hi+` SETTINGS mutations_sync = 2`); err != nil {
			return 0, err
		}
	} else if _, err := a.DB.ExecContext(ctx, `ALTER TABLE `+stepsTable+` DROP PARTITION ID '`+day.Format("20060102")+`'`); err != nil {
		return 0, err
	}
	// Low priority: the copy runs beside the console's own queries.
	q := `INSERT INTO ` + stepsTable + ` ` + stepsSelect(" AND Timestamp >= "+lo+" AND Timestamp < "+hi) + ` SETTINGS max_threads = 2`
	if _, err := a.DB.ExecContext(ctx, q); err != nil {
		return 0, err
	}
	var n int64
	err := a.DB.QueryRowContext(ctx, `SELECT count() FROM `+stepsTable+` WHERE ts >= `+lo+` AND ts < `+hi).Scan(&n)
	return n, err
}

// stepsNoCopyRunning refuses when a copy into the steps table still runs in ClickHouse: ClickHouse goes on with an INSERT SELECT
// after its client has gone (the console restarted), and its last blocks would be added to the replacement.
func stepsNoCopyRunning(ctx context.Context, db queryer) error {
	var running uint64
	if err := db.QueryRowContext(ctx, `SELECT count() FROM system.processes WHERE is_initial_query AND startsWith(query, 'INSERT INTO `+stepsTable+` ')`).Scan(&running); err != nil {
		return fmt.Errorf("check for a running copy: %w", err)
	} else if running > 0 {
		return fmt.Errorf("a copy of an earlier run is still running in ClickHouse; trying again later")
	}
	return nil
}

// runStepsBackfill runs the backfill and then the one-time subject fill until both succeed, retrying every retry. It is called
// after the tables exist, in its own goroutine: it is never on the path of a request.
func (a *Audit) runStepsBackfill(ctx context.Context, retentionDays int, retry time.Duration) {
	for ctx.Err() == nil {
		if err := a.BackfillSteps(ctx, retentionDays); err != nil {
			slog.Warn("steps backfill failed; it resumes at the checkpoint", "err", err, "retry", retry)
		} else if err := a.BackfillStepSubjects(ctx, retentionDays); err == nil {
			return
		} else {
			slog.Warn("steps subjects backfill failed; it resumes at the checkpoint", "err", err, "retry", retry)
		}
		select {
		case <-ctx.Done():
		case <-time.After(retry):
		}
	}
}
