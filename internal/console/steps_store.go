package console

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/craftsman-apps/ambit/internal/auditsql"
	"github.com/craftsman-apps/ambit/internal/capture"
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
	mStepsSaltChanged = promauto.NewCounter(prometheus.CounterOpts{Name: "ambit_steps_subject_salt_changed_total",
		Help: "Times the capture salt did not match the fingerprint stored with the subject tombstones."})
)

// stepsSelect is the SELECT of the view and of the backfill; where narrows the records (a leading AND).
func stepsSelect(where string) string {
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
       LogAttributes['jwt.sub'] AS subject, LogAttributes['ambit.token_issuer'] AS issuer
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
  agent_mode LowCardinality(String), platform LowCardinality(String), client_program LowCardinality(String), subject String, issuer String
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(ts)
ORDER BY (actor, ts)
TTL toDateTime(ts) + INTERVAL ` + fmt.Sprint(days) + ` DAY`,
		// A table that an earlier console made lacks the columns of 0.8.0 (agent mode, platform, client program) and of 0.9.0 (subject, issuer):
		// its rows keep subject empty (the one-time fill sets it only on person rows with no email, from actor), and new rows fill it. Before
		// the view's SELECT is replaced (ensureStepsView).
		`ALTER TABLE ` + stepsTable + ` ADD COLUMN IF NOT EXISTS agent_mode LowCardinality(String), ADD COLUMN IF NOT EXISTS platform LowCardinality(String), ADD COLUMN IF NOT EXISTS client_program LowCardinality(String), ADD COLUMN IF NOT EXISTS subject String, ADD COLUMN IF NOT EXISTS issuer String`,
		`CREATE TABLE IF NOT EXISTS ` + stepsState + ` (key String, value String, at DateTime64(3, 'UTC')) ENGINE = MergeTree ORDER BY (key, at)`,
		`CREATE MATERIALIZED VIEW IF NOT EXISTS ` + stepsView + ` TO ` + stepsTable + ` ` + viewSecurity + ` AS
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
	stmts := append(stepsDDL(days, cutover), stepsTTL(days))
	for _, q := range stmts {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(q, "\n", 2)[0], err)
		}
	}
	return ensureStepsView(ctx, db)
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

	stateTombstoneRow     = "subject_tombstone_row:"     // salted hash of a raw subject still in the person record (S): matches rows with any email
	stateTombstonePair    = "subject_tombstone_pair:"    // salted hash of a (subject, issuer) pair of an erased call with an issuer (rows with no email)
	stateTombstoneSubject = "subject_tombstone_subject:" // salted hash of every subject of an erased call (rows with no email)
	stateTombstoneAny     = "subject_tombstone_any:"     // salted hash of a subject whose erased call had an empty issuer (any issuer; rows with no email)
	stateTombstoneSalt    = "subject_tombstone_salt"     // fingerprint (first 8 bytes of SHA-256, hex) of the salt of the tombstones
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
	if err := a.checkTombstoneSaltNow(ctx); err != nil {
		return err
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
		lo, hi := stepsTimeSQL(day.Format(stepsTimeLayout)), stepsTimeSQL(end.Format(stepsTimeLayout))
		if err := a.deleteErasedMarksInRange(ctx, day, end); err != nil {
			mStepsDays.WithLabelValues("failed").Inc()
			return fmt.Errorf("erased marks after the copy of %s: %w", day.Format("2006-01-02"), err)
		}
		if err := a.deleteTombstonedRows(ctx, "ts >= "+lo+" AND ts < "+hi); err != nil {
			mStepsDays.WithLabelValues("failed").Inc()
			return fmt.Errorf("tombstones after the copy of %s: %w", day.Format("2006-01-02"), err)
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

// stepsKeyCols are the columns that identify one call row for joins to otel_logs: the time of the call and the row's
// identifying attributes from the record (Sessions has no unique row id; call_id is empty for model calls). subject and issuer
// are not keys: a legacy row being matched has them empty while the raw record has them.
const stepsKeyCols = `ts, actor, kind, server, tool, model, call_id, span_id`

// captureSaltFingerprint is the fingerprint of the capture salt stored in the state table with the first tombstone: the
// first 8 bytes of its SHA-256, in hex. If the ConfigMap of capture is lost and a new salt is made, the fill and the creation
// copy see that the tombstones were made with another salt and stop with an error.
func captureSaltFingerprint(salt []byte) string {
	sum := sha256.Sum256(salt)
	return hex.EncodeToString(sum[:8])
}

// saltChangedError logs the mismatch, counts it in ambit_steps_subject_salt_changed_total and returns the error.
func saltChangedError(stored, current string) error {
	mStepsSaltChanged.Inc()
	if stored == "" {
		slog.Error("steps: subject tombstones exist without a stored capture salt fingerprint", "fingerprint", current)
		return fmt.Errorf("the capture salt changed or its fingerprint is missing: subject tombstones exist without a stored salt fingerprint")
	}
	slog.Error("steps: the capture salt changed; the subject tombstones cannot be matched", "storedFingerprint", stored, "currentFingerprint", current)
	return fmt.Errorf("the capture salt changed: the subject tombstones were made with salt fingerprint %s, now %s", stored, current)
}

// checkTombstoneSalt compares the salt's fingerprint with the one stored with the tombstones. Call it only when tombstones exist.
func checkTombstoneSalt(ctx context.Context, db queryer, salt []byte) error {
	fp, err := stepsStateGet(ctx, db, stateTombstoneSalt)
	if err != nil {
		return err
	}
	want := captureSaltFingerprint(salt)
	if fp != want {
		return saltChangedError(fp, want)
	}
	return nil
}

// checkTombstoneSaltNow checks the stored salt fingerprint when the state table holds any tombstone.
func (a *Audit) checkTombstoneSaltNow(ctx context.Context) error {
	sets, err := stepsTombstones(ctx, a.DB)
	if err != nil {
		return err
	}
	if len(sets) == 0 {
		return nil
	}
	if a.CaptureKeys == nil {
		return errors.New("subject tombstones exist but the capture keys are not set")
	}
	salt, err := a.CaptureKeys.Salt(ctx)
	if err != nil {
		return fmt.Errorf("read the capture salt for the subject tombstones: %w", err)
	}
	return checkTombstoneSalt(ctx, a.DB, salt)
}

// subjectTombstonePairHash and subjectTombstoneHash are the salted hashes stored in the state table for the subjects found
// at an erasure (pairs, every subject, and subjects without a known issuer).
func subjectTombstonePairHash(salt []byte, subject, issuer string) string {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte{0})
	h.Write([]byte(subject))
	h.Write([]byte{0})
	h.Write([]byte(issuer))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func subjectTombstoneHash(salt []byte, subject string) string {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte{0})
	h.Write([]byte(subject))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// boundedChunks splits items into batches of at most n (100: the most values one SQL statement carries).
func boundedChunks[T any](items []T, n int) [][]T {
	var out [][]T
	for len(items) > n {
		out = append(out, items[:n])
		items = items[n:]
	}
	if len(items) > 0 {
		out = append(out, items)
	}
	return out
}

// stepsTombstoneSet is the salted hashes of one erasure, with the period the erasure applies to (zero bounds: the whole
// table, as a tombstone of an erasure with no person record or of an older console does).
type stepsTombstoneSet struct {
	rowSubjects           []string
	pairs, subjects, anys []string
	from, to              time.Time
}

// parseTombstoneScope reads the scope value stored with a tombstone: "1" or empty is the whole table; "period:from|to"
// is a person record's period (empty bounds are open).
func parseTombstoneScope(v string) (from, to time.Time, err error) {
	if v == "" || v == "1" {
		return time.Time{}, time.Time{}, nil
	}
	rest, ok := strings.CutPrefix(v, "period:")
	if !ok {
		return time.Time{}, time.Time{}, fmt.Errorf("unknown subject tombstone scope %q", v)
	}
	p, err := parseErasePeriod(rest)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return p.From, p.To, nil
}

// stepsTombstones reads the salted tombstone hashes from the state table: raw subjects S (any email), pairs (subject,
// issuer), every subject, and subjects whose erased pair had an empty issuer (any issuer), grouped by the period stored with
// each tombstone.
func stepsTombstones(ctx context.Context, db querier) ([]stepsTombstoneSet, error) {
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT key, value FROM "+stepsState+" WHERE startsWith(key, '"+stateTombstoneRow+"') OR startsWith(key, '"+stateTombstonePair+"') OR startsWith(key, '"+stateTombstoneSubject+"') OR startsWith(key, '"+stateTombstoneAny+"')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byScope := map[string]*stepsTombstoneSet{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		from, to, err := parseTombstoneScope(v)
		if err != nil {
			return nil, err
		}
		scopeKey := formatErasePeriod(from, to)
		if from.IsZero() && to.IsZero() {
			scopeKey = ""
		}
		set := byScope[scopeKey]
		if set == nil {
			set = &stepsTombstoneSet{from: from, to: to}
			byScope[scopeKey] = set
		}
		if h, ok := strings.CutPrefix(k, stateTombstoneRow); ok && h != "" {
			set.rowSubjects = append(set.rowSubjects, h)
		} else if h, ok := strings.CutPrefix(k, stateTombstonePair); ok && h != "" {
			set.pairs = append(set.pairs, h)
		} else if h, ok := strings.CutPrefix(k, stateTombstoneSubject); ok && h != "" {
			set.subjects = append(set.subjects, h)
		} else if h, ok := strings.CutPrefix(k, stateTombstoneAny); ok && h != "" {
			set.anys = append(set.anys, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]stepsTombstoneSet, 0, len(byScope))
	for _, set := range byScope {
		sort.Strings(set.rowSubjects)
		sort.Strings(set.pairs)
		sort.Strings(set.subjects)
		sort.Strings(set.anys)
		if len(set.rowSubjects)+len(set.pairs)+len(set.subjects)+len(set.anys) > 0 {
			out = append(out, *set)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].from.Equal(out[j].from) {
			return out[i].from.Before(out[j].from)
		}
		return out[i].to.Before(out[j].to)
	})
	return out, nil
}

// deleteTombstonedRows removes the rows whose subject matches a salted tombstone of an erasure (extraWhere is an AND
// condition on the row, or empty), within the period stored with the tombstone when it has one: the raw subjects S still
// kept in the person record match rows with any email, and the pairs found in the records match rows with no email. It is
// deterministic (no Join map, safe on Replicated tables), in batches of at most 100 hashes per statement, with query
// logging off. It runs at the end of each subject fill pass and after each day of the creation copy.
func (a *Audit) deleteTombstonedRows(ctx context.Context, extraWhere string) error {
	sets, err := stepsTombstones(ctx, a.DB)
	if err != nil {
		return err
	}
	if len(sets) == 0 {
		return nil
	}
	if a.CaptureKeys == nil {
		return errors.New("subject tombstones exist but the capture keys are not set")
	}
	salt, err := a.CaptureKeys.Salt(ctx)
	if err != nil {
		return fmt.Errorf("read the capture salt for the subject tombstones: %w", err)
	}
	if err := checkTombstoneSalt(ctx, a.DB, salt); err != nil {
		return err
	}
	qctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}))
	for _, set := range sets {
		whereParts := []string{}
		if extraWhere != "" {
			whereParts = append(whereParts, extraWhere)
		}
		if !set.from.IsZero() {
			whereParts = append(whereParts, "ts >= "+stepsNanoTimeSQL(set.from))
		}
		if !set.to.IsZero() {
			whereParts = append(whereParts, "ts < "+stepsNanoTimeSQL(set.to))
		}
		baseWhere := ""
		if len(whereParts) > 0 {
			baseWhere = strings.Join(whereParts, " AND ")
		}
		// The raw subjects S still in the person record match rows with any email (and any issuer), within the period.
		if len(set.rowSubjects) > 0 {
			rowSet := make(map[string]bool, len(set.rowSubjects))
			for _, h := range set.rowSubjects {
				rowSet[h] = true
			}
			where := "subject != ''"
			if baseWhere != "" {
				where = baseWhere + " AND subject != ''"
			}
			rows, err := a.DB.QueryContext(qctx, "SELECT DISTINCT subject FROM "+stepsTable+" WHERE "+where)
			if err != nil {
				return err
			}
			var matched []string
			seen := map[string]bool{}
			for rows.Next() {
				var sub string
				if err := rows.Scan(&sub); err != nil {
					rows.Close()
					return err
				}
				if rowSet[subjectTombstoneHash(salt, sub)] && !seen[sub] {
					seen[sub] = true
					matched = append(matched, sub)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			sort.Strings(matched)
			for _, batch := range boundedChunks(matched, 100) {
				qc := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"ss": arrayLiteral(batch)}))
				q := "ALTER TABLE " + stepsTable + " DELETE WHERE "
				if baseWhere != "" {
					q += baseWhere + " AND "
				}
				q += "has({ss:Array(String)}, subject) SETTINGS mutations_sync = 2"
				if _, err := a.DB.ExecContext(qc, q); err != nil {
					return err
				}
			}
		}
		if len(set.pairs)+len(set.subjects)+len(set.anys) == 0 {
			continue
		}
		pairSet := make(map[string]bool, len(set.pairs))
		for _, h := range set.pairs {
			pairSet[h] = true
		}
		subjectSet := make(map[string]bool, len(set.subjects))
		for _, h := range set.subjects {
			subjectSet[h] = true
		}
		anySet := make(map[string]bool, len(set.anys))
		for _, h := range set.anys {
			anySet[h] = true
		}
		where := "email = ''"
		if baseWhere != "" {
			where = baseWhere + " AND email = ''"
		}
		// Match in Go: the salt never reaches a SQL statement. The state table holds only salted hashes, so the candidate
		// subjects and issuers are read (distinct, no email) and hashed here.
		rows, err := a.DB.QueryContext(qctx, "SELECT DISTINCT subject, issuer FROM "+stepsTable+" WHERE "+where+" AND subject != ''")
		if err != nil {
			return err
		}
		var matched []ErasedSubject
		seenPair := map[ErasedSubject]bool{}
		for rows.Next() {
			var sub, iss string
			if err := rows.Scan(&sub, &iss); err != nil {
				rows.Close()
				return err
			}
			p := ErasedSubject{Subject: sub, Issuer: iss}
			hit := false
			if iss == "" {
				hit = subjectSet[subjectTombstoneHash(salt, sub)]
			} else {
				hit = pairSet[subjectTombstonePairHash(salt, sub, iss)] || anySet[subjectTombstoneHash(salt, sub)]
			}
			if hit && !seenPair[p] {
				seenPair[p] = true
				matched = append(matched, p)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		sort.Slice(matched, func(i, j int) bool {
			if matched[i].Subject != matched[j].Subject {
				return matched[i].Subject < matched[j].Subject
			}
			return matched[i].Issuer < matched[j].Issuer
		})
		for _, batch := range boundedChunks(matched, 100) {
			ps := make([]string, len(batch))
			pi := make([]string, len(batch))
			for i, p := range batch {
				ps[i], pi[i] = p.Subject, p.Issuer
			}
			qc := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"ps": arrayLiteral(ps), "pi": arrayLiteral(pi)}))
			q := "ALTER TABLE " + stepsTable + " DELETE WHERE " + where + " AND arrayExists((s, i) -> s = subject AND i = issuer, {ps:Array(String)}, {pi:Array(String)}) SETTINGS mutations_sync = 2"
			if _, err := a.DB.ExecContext(qc, q); err != nil {
				return err
			}
		}
	}
	return nil
}

// deleteErasedMarksInRange removes the rows of [day, end) whose email or actor has an erased mark in capture. It reads the
// day's distinct email and actor values, hashes them in Go with the capture salt (lower-case and trimmed, like the erased
// mark), matches them against the marks, and deletes the matched values with a parameter array, in batches of at most 100
// values per statement; the salt is not in the SQL. A mark with periods (a person record's erasure) deletes the address's
// rows only inside those periods, so another person of the address keeps its rows. It runs after each day of the creation
// copy so a person erased while the copy runs does not stay from the copied day.
func (a *Audit) deleteErasedMarksInRange(ctx context.Context, day, end time.Time) error {
	if a.CaptureKeys == nil {
		return nil
	}
	marks, err := a.CaptureKeys.ErasedMarkScopes(ctx)
	if err != nil {
		return err
	}
	if len(marks) == 0 {
		return nil
	}
	salt, err := a.CaptureKeys.Salt(ctx)
	if errors.Is(err, ErrCaptureNoSalt) {
		return nil // no capture salt: no erased mark was ever written
	}
	if err != nil {
		return fmt.Errorf("read the capture salt for the erased marks: %w", err)
	}
	lo, hi := stepsTimeSQL(day.Format(stepsTimeLayout)), stepsTimeSQL(end.Format(stepsTimeLayout))
	type deleteJob struct {
		from, to time.Time
		values   []string
		seen     map[string]bool
	}
	jobs := map[string]*deleteJob{}
	add := func(from, to time.Time, value string) {
		key := from.UTC().Format(time.RFC3339Nano) + "|" + to.UTC().Format(time.RFC3339Nano)
		j := jobs[key]
		if j == nil {
			j = &deleteJob{from: from.UTC(), to: to.UTC(), seen: map[string]bool{}}
			jobs[key] = j
		}
		if !j.seen[value] {
			j.seen[value] = true
			j.values = append(j.values, value)
		}
	}
	qctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}))
	// The erasure deletes rows whose email or actor is the address: collect both columns' distinct values in the day,
	// hash them in Go, and match them against the mark.
	collect := func(column string) error {
		rows, err := a.DB.QueryContext(qctx, "SELECT DISTINCT "+column+" FROM "+stepsTable+" WHERE ts >= "+lo+" AND ts < "+hi+" AND "+column+" != ''")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			periods, ok := marks[capture.SubjectHash(salt, strings.ToLower(strings.TrimSpace(v)))]
			if !ok {
				continue
			}
			if periods == nil {
				add(day, end, v)
				continue
			}
			for _, p := range periods {
				from, to := day, end
				if !p.From.IsZero() && p.From.After(from) {
					from = p.From
				}
				if !p.To.IsZero() && p.To.Before(to) {
					to = p.To
				}
				if from.Before(to) {
					add(from, to, v)
				}
			}
		}
		return rows.Err()
	}
	if err := collect("email"); err != nil {
		return err
	}
	if err := collect("actor"); err != nil {
		return err
	}
	if len(jobs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(jobs))
	for key := range jobs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		j := jobs[key]
		sort.Strings(j.values)
		jlo, jhi := stepsTimeSQL(j.from.Format(stepsTimeLayout)), stepsTimeSQL(j.to.Format(stepsTimeLayout))
		for _, batch := range boundedChunks(j.values, 100) {
			qctx := clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"values": arrayLiteral(batch)}))
			q := "ALTER TABLE " + stepsTable + " DELETE WHERE ts >= " + jlo + " AND ts < " + jhi + " AND (has({values:Array(String)}, email) OR has({values:Array(String)}, actor)) SETTINGS mutations_sync = 2"
			if _, err := a.DB.ExecContext(qctx, q); err != nil {
				return err
			}
		}
	}
	return nil
}

// stepsPersonFillUpdate runs the person-row UPDATE (a variable for the tests).
var stepsPersonFillUpdate = func(ctx context.Context, db execer, q string) error {
	_, err := db.ExecContext(ctx, q)
	return err
}

// BackfillStepSubjects runs at each leader start: it fills the person rows without email from actor (they already hold the
// subject there; no otel_logs lookup, no issuer: an empty issuer means "cannot tell"), over the whole table (the table TTL
// bounds it), and deletes the rows of tombstoned subjects. It is deterministic, idempotent and safe on Replicated tables.
// New rows get subject and issuer from the view; older agent rows keep an empty subject.
func (a *Audit) BackfillStepSubjects(ctx context.Context) error {
	var need uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE subject = '' AND email = '' AND actor_kind = 'person'").Scan(&need); err != nil {
		return err
	}
	var updateErr error
	if need > 0 {
		upd := "ALTER TABLE " + stepsTable + " UPDATE subject = actor WHERE subject = '' AND email = '' AND actor_kind = 'person' SETTINGS mutations_sync = 2, max_threads = 2"
		if err := stepsPersonFillUpdate(ctx, a.DB, upd); err != nil {
			updateErr = fmt.Errorf("person subject fill: %w", err)
		}
	}
	// The tombstone delete runs whatever the result of the person-row UPDATE is.
	tombErr := a.deleteTombstonedRows(ctx, "")
	if tombErr != nil {
		tombErr = fmt.Errorf("subject tombstone delete: %w", tombErr)
	}
	if err := errors.Join(updateErr, tombErr); err != nil {
		return err
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE subject = ''").Scan(&left); err != nil {
		return err
	}
	slog.Info("steps subjects fill finished", "personRows", need, "rowsLeftEmpty", left)
	return nil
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
	// Low priority: the copy runs beside the console's own queries. insert_deduplicate = 0 works on an older external
	// ClickHouse; on 26.3 deduplicate_insert = enable overrides it, so a copy dropped by the block hash is caught below.
	where := " AND Timestamp >= " + lo + " AND Timestamp < " + hi
	q := `INSERT INTO ` + stepsTable + ` ` + stepsSelect(where) + ` SETTINGS max_threads = 2, insert_deduplicate = 0`
	if _, err := a.DB.ExecContext(ctx, q); err != nil {
		return 0, err
	}
	var n int64
	if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM `+stepsTable+` WHERE ts >= `+lo+` AND ts < `+hi).Scan(&n); err != nil {
		return 0, err
	}
	if n == 0 {
		// Count over the same SELECT as the copy: other records of the day (refusals, snapshots, audit gaps, protocol
		// requests) are no rows of the Sessions table and no error.
		var source int64
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM (`+stepsSelect(where)+`)`).Scan(&source); err != nil {
			return 0, fmt.Errorf("count the rows of %s for the Sessions table: %w", day.Format("2006-01-02"), err)
		}
		if source > 0 {
			return 0, fmt.Errorf("the copy of %s left 0 rows in %s while its source has %d rows for the day: ClickHouse removed the block as a duplicate (insert_deduplicate = 0 has no effect on 26.3, because deduplicate_insert = enable overrides it)", day.Format("2006-01-02"), stepsTable, source)
		}
	}
	return n, nil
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

// RunStepsBackfill runs the 0.8.0 backfill and then the subject fill until both succeed, retrying every retry. The console
// calls it only on the holder of its Lease (RunLeader), in its own goroutine: it is never on the path of a request.
func (a *Audit) RunStepsBackfill(ctx context.Context, retentionDays int, retry time.Duration) {
	a.runStepsBackfill(ctx, retentionDays, retry)
}

func (a *Audit) runStepsBackfill(ctx context.Context, retentionDays int, retry time.Duration) {
	for ctx.Err() == nil {
		if err := a.BackfillSteps(ctx, retentionDays); err != nil {
			slog.Warn("steps backfill failed; it resumes at the checkpoint", "err", err, "retry", retry)
		} else if err := a.BackfillStepSubjects(ctx); err == nil {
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
