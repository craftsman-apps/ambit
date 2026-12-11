package console

// evidence.retention for rows that are already stored (#745, #765).
//
// MODIFY TTL ... materialize_ttl_after_modify = 0 changes only new parts and merged parts, so after a shorter retention the
// old rows stay on disk. Every table below holds audit or personal data (the email and the key ID of the caller). At each start
// the console removes the rows that are older than the retention, in the background, and sets the TTL of otel_logs (the
// collector sets it only when it creates the table):
//
//   - a table partitioned by day (ambit_steps_v1, and otel_logs): a whole old partition is dropped (DROP PARTITION ID, exact and
//     cheap); a partition that holds old and new rows gets one DELETE limited to that partition;
//   - a table without day partitions (ambit_calls_daily_v3, the three Savings summaries and the capture audit table): one DELETE, only when it holds old
//     rows and no earlier mutation of the table is still running.
//
// A DELETE of this code that is not done yet and has a cut-off after the current one (the operator made the retention longer while it
// ran, or while it failed and was retried) would remove rows that are inside the retention now: it is cancelled with KILL MUTATION
// before the table is looked at (#774). Rows that it deleted already stay deleted.
//
// Only rows whose own time is older than the retention are removed: every statement is guarded by a count of old and new rows
// read from the table itself, and the cutoff is the ClickHouse server's clock, the same clock the TTL uses. The work is safe to
// repeat and to stop at any time: a DELETE is a mutation that ClickHouse keeps, and a second run finds nothing left to do.
// A failure (for example a missing grant) is a warning; the console runs on.

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/craftsman-apps/ambit/internal/capture"
)

const logsTable = "otel_logs"

// MaxRetentionDays is the longest retention the console applies (about 54 years). A longer one is cut to it: a DateTime ends in
// 2106, so "now minus N days" and "time plus N days" would overflow for a value such as 876000h.
const MaxRetentionDays = 20000

// EvidenceRetention converts evidence.retention into whole days for the tables that follow it. A value of zero or less means
// "keep everything", as it does for the collector (it sets no TTL on otel_logs): off is true and the days are MaxRetentionDays,
// so no table removes a row. A value over MaxRetentionDays is cut to it.
func EvidenceRetention(s string) (days int, off bool, err error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, false, fmt.Errorf("evidence.retention %q: %w", s, err)
	}
	if d <= 0 {
		return MaxRetentionDays, true, nil
	}
	days, err = RetentionDays(s)
	return min(days, MaxRetentionDays), false, err
}

// captureAuditAt is the row time of the capture audit table, as in the TTL of capture.AuditDDL.
const captureAuditAt = "toDateTime(time)"

// utcDay is the time of a summary row: its day is a UTC date, and the row sums calls up to the end of that day, so it is old
// only when the whole day is past.
const utcDay = "toDateTime(day + 1, 'UTC')"

var mRetention = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_retention_purge_total",
	Help: "Statements that remove rows older than evidence.retention: a dropped partition, a delete mutation, a delete that was cancelled because the retention became longer, or a failure."}, []string{"table", "action"})

// dayPartitionKey matches the partition keys that give one partition for each day.
var dayPartitionKey = regexp.MustCompile(`^(toDate|toYYYYMMDD)\(`)

// retentionTarget is a table and the expression of its row time; a row is old when that time plus the retention is past.
type retentionTarget struct {
	table, at string
	days      int
}

// retentionCut is the time (unix seconds) before which a row is removed: the retention and one more day before now. The last day
// is left to the TTL, so a normal start rewrites nothing; only rows that an old TTL kept (#745) are removed. ok is false for a
// retention that is not a whole number of days between 1 and MaxRetentionDays, or when the result is not after 1970: nothing is
// removed then. It is computed here, in integers, and never by the database (a date out of range is undefined there).
func retentionCut(now int64, days int) (cut int64, ok bool) {
	if days < 1 || days > MaxRetentionDays {
		return 0, false
	}
	cut = now - int64(days+1)*86400
	return cut, cut > 0
}

// EnforceRetention sets the TTL of otel_logs and removes the rows older than the retention from every table that holds audit
// or personal data (the capture audit table too, when capture is on). days is evidence.summaryRetention (the three Savings tables), callDays is evidence.retention.
// It never returns an error: each failure is a warning and the next table is tried.
func (a *Audit) EnforceRetention(ctx context.Context, days, callDays int) {
	var now int64 // the server's clock: the TTL uses it too
	if err := a.DB.QueryRowContext(ctx, "SELECT toUnixTimestamp(now())").Scan(&now); err != nil {
		slog.Warn("retention: cannot read the server time; nothing is removed", "err", err)
		return
	}
	a.enforceRetentionAt(ctx, now, days, callDays)
}

func (a *Audit) enforceRetentionAt(ctx context.Context, now int64, days, callDays int) {
	if a.LogsRetentionOff { // evidence.retention of 0 or less: the collector gave otel_logs no TTL, so it keeps everything
		slog.Info("retention: evidence.retention is not a positive duration; otel_logs is left as it is")
	}
	logAt := "toDateTime(Timestamp)" // the collector's TTL expression; newer exporters have the column TimestampTime
	var n uint64
	if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = '`+logsTable+`' AND name = 'TimestampTime'`).Scan(&n); err == nil && n > 0 {
		logAt = "TimestampTime"
	}
	if !a.LogsRetentionOff && callDays >= 1 && callDays <= MaxRetentionDays {
		if _, err := a.DB.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s MODIFY TTL %s + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0", logsTable, logAt, callDays)); err != nil {
			slog.Warn("retention: cannot set the TTL of otel_logs; the raw records keep the retention they were created with (the ClickHouse user needs ALTER MODIFY TTL)", "retentionDays", callDays, "err", err)
		}
	}
	targets := []retentionTarget{
		{stepsTable, "toDateTime(ts)", callDays},
		{callsTable, utcDay, callDays},
		{llmTable, utcDay, days},
		{compressTable, utcDay, days},
		{classifierTable, utcDay, days},
	}
	// The capture audit table exists only when capture is on. Its TTL is set when the console creates it (capture.AuditDDL), so a
	// changed evidence.retention reaches it here (#829). Off ("keep everything") is MaxRetentionDays, as it is at creation.
	var captured uint64
	if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = '`+capture.AuditTable+`'`).Scan(&captured); err == nil && captured > 0 && callDays >= 1 && callDays <= MaxRetentionDays {
		if _, err := a.DB.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s MODIFY TTL %s + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0", capture.AuditTable, captureAuditAt, callDays)); err != nil {
			slog.Warn("retention: cannot set the TTL of the capture audit table; it keeps the retention it was created with (the ClickHouse user needs ALTER MODIFY TTL)", "table", capture.AuditTable, "retentionDays", callDays, "err", err)
		}
		targets = append(targets, retentionTarget{capture.AuditTable, captureAuditAt, callDays})
	}
	if !a.LogsRetentionOff {
		targets = append([]retentionTarget{{logsTable, logAt, callDays}}, targets...)
	}
	for _, t := range targets {
		cut, ok := retentionCut(now, t.days)
		if !ok {
			slog.Info("retention: the retention is out of range for removing rows; nothing is removed", "table", t.table, "retentionDays", t.days)
			continue
		}
		if err := killStaleDeletes(ctx, a.DB, t, cut); err != nil {
			slog.Warn("retention: cannot look at the unfinished deletes of the table; one that has a later cut-off than the retention now may still remove rows (ClickHouse user: SELECT on system.mutations and KILL MUTATION, which needs ALTER DELETE)", "table", t.table, "err", err)
		}
		if err := purgeOld(ctx, a.DB, t, cut); err != nil {
			mRetention.WithLabelValues(t.table, "failed").Inc()
			slog.Warn("retention: cannot remove old rows; they stay until ClickHouse merges the table (the ClickHouse user needs ALTER DELETE, which also covers DROP PARTITION)", "table", t.table, "retentionDays", t.days, "err", err)
		}
	}
}

// mutationID is the form of a mutation_id of system.mutations (a number, or "mutation_N.txt"): nothing else goes into KILL MUTATION.
var mutationID = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,100}$`)

// ageDeleteCut returns the cut-off (unix seconds) of a mutation command that is an age DELETE of this code for the row time at:
// "DELETE WHERE toUnixTimestamp(toDateTime(<at>)) < <cut>", with or without IN PARTITION ID. Any other command (the erasure of a
// person, a TTL change, a delete with another condition) is not one: ok is false and it is never killed. ClickHouse writes the
// command again from its parsed form, so white space, parentheses, quotes and backticks are ignored on both sides.
func ageDeleteCut(command, at string) (cut int64, ok bool) {
	norm := strings.NewReplacer("(", "", ")", "", "'", "", "`", "", `"`, "")
	strip := func(x string) string { return strings.Join(strings.Fields(norm.Replace(x)), "") }
	re := regexp.MustCompile(`^DELETE(?:INPARTITION(?:ID)?[A-Za-z0-9_\-]*)?WHERE` + regexp.QuoteMeta(strip("toUnixTimestamp(toDateTime("+at+"))")) + `<([0-9]{1,12})$`)
	m := re.FindStringSubmatch(strip(command))
	if m == nil {
		return 0, false
	}
	cut, err := strconv.ParseInt(m[1], 10, 64)
	return cut, err == nil
}

// killStaleDeletes cancels the unfinished age DELETEs of the table whose cut-off is after cut (unix seconds): they would remove rows
// that the retention keeps now (#774). A delete with the same or an earlier cut-off is left alone.
func killStaleDeletes(ctx context.Context, db *sql.DB, t retentionTarget, cut int64) error {
	rows, err := db.QueryContext(ctx, `SELECT mutation_id, command FROM system.mutations WHERE database = currentDatabase() AND table = '`+t.table+`' AND NOT is_done`)
	if err != nil {
		return fmt.Errorf("list the unfinished mutations: %w", err)
	}
	var ids []string
	var firstErr error
	for rows.Next() {
		var id, command string
		if err := rows.Scan(&id, &command); err != nil {
			firstErr = err
			break
		}
		if c, ok := ageDeleteCut(command, t.at); ok && c > cut && mutationID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if firstErr == nil {
		firstErr = rows.Err()
	}
	for _, id := range ids {
		if _, err := db.ExecContext(ctx, "KILL MUTATION WHERE database = currentDatabase() AND table = '"+t.table+"' AND mutation_id = '"+id+"'"); err != nil {
			firstErr = cmpErr(firstErr, fmt.Errorf("kill mutation %s: %w", id, err))
			continue
		}
		mRetention.WithLabelValues(t.table, "killed_mutation").Inc()
		slog.Info("retention: cancelled an unfinished delete whose cut-off is later than the retention now", "table", t.table, "mutation", id)
	}
	return firstErr
}

// purgeOld removes the rows of one table whose time is before cut (unix seconds).
func purgeOld(ctx context.Context, db *sql.DB, t retentionTarget, cut int64) error {
	var key string
	if err := db.QueryRowContext(ctx, `SELECT partition_key FROM system.tables WHERE database = currentDatabase() AND name = '`+t.table+`'`).Scan(&key); err != nil {
		return fmt.Errorf("read the partition key: %w", err)
	}
	at := fmt.Sprintf("toUnixTimestamp(toDateTime(%s))", t.at)
	if !dayPartitionKey.MatchString(key) {
		return deleteOld(ctx, db, t.table, "", fmt.Sprintf("%s < %d", at, cut))
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT partition_id FROM system.parts WHERE database = currentDatabase() AND table = '`+t.table+`' AND active`)
	if err != nil {
		return fmt.Errorf("list the partitions: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A partition of day D can hold rows up to 14 hours either side of D in UTC (the time zone of the column), so it is a candidate
	// until a day after the cutoff; the counts below decide.
	limit := time.Unix(cut, 0).UTC().AddDate(0, 0, 1)
	sure := time.Unix(cut, 0).UTC().AddDate(0, 0, -2) // a partition of this day or before holds only rows older than the cutoff, whatever the time zone
	var firstErr error
	for _, id := range ids {
		day, err := time.Parse("20060102", id)
		if err != nil { // a layout this code does not know (for example a composite key): one DELETE with the age test for the table
			return deleteOld(ctx, db, t.table, "", fmt.Sprintf("%s < %d", at, cut))
		}
		if day.After(limit) {
			continue
		}
		var old, fresh uint64
		if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT countIf(%s < %d), countIf(%s >= %d) FROM %s WHERE _partition_id = '%s'", at, cut, at, cut, t.table, id)).Scan(&old, &fresh); err != nil {
			firstErr = cmpErr(firstErr, fmt.Errorf("count partition %s: %w", id, err))
			continue
		}
		switch {
		case old == 0:
		case fresh == 0 && !day.After(sure): // a late row could land in a partition that may hold newer rows, so only a partition that cannot is dropped
			if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s DROP PARTITION ID '%s'", t.table, id)); err != nil {
				firstErr = cmpErr(firstErr, fmt.Errorf("drop partition %s: %w", id, err))
				continue
			}
			mRetention.WithLabelValues(t.table, "dropped_partition").Inc()
			slog.Info("retention: dropped a partition older than the retention", "table", t.table, "partition", id, "rows", old, "retentionDays", t.days)
		default:
			if err := deleteOld(ctx, db, t.table, id, fmt.Sprintf("%s < %d", at, cut)); err != nil {
				firstErr = cmpErr(firstErr, err)
			}
		}
	}
	return firstErr
}

func cmpErr(first, err error) error {
	if first != nil {
		return first
	}
	return err
}

// deleteOld starts one DELETE mutation of the rows where old is true (in one partition when partition is not empty), unless the
// table has none of them or an earlier mutation of the table is still running (a restart must not stack the same DELETE).
func deleteOld(ctx context.Context, db *sql.DB, table, partition, old string) error {
	where := old
	if partition != "" {
		where = "_partition_id = '" + partition + "' AND " + old
	}
	var n uint64
	if err := db.QueryRowContext(ctx, `SELECT count() FROM `+table+` WHERE `+where).Scan(&n); err != nil {
		return fmt.Errorf("count old rows: %w", err)
	}
	if n == 0 {
		return nil
	}
	// A mutation of another partition does not stop this one; a mutation of the whole table (no PARTITION in its command) does.
	mine := ""
	if partition != "" {
		mine = " AND (position(command, 'IN PARTITION') = 0 OR position(command, 'PARTITION ID ''" + partition + "''') > 0)"
	}
	var running uint64
	var failure string
	if err := db.QueryRowContext(ctx, `SELECT count(), anyIf(latest_fail_reason, latest_fail_reason != '') FROM system.mutations WHERE database = currentDatabase() AND table = '`+table+`' AND NOT is_done`+mine).Scan(&running, &failure); err == nil && running > 0 {
		if failure != "" { // a mutation that fails and is retried for ever blocks the retention of the table until someone kills it
			slog.Warn("retention: a mutation of the table has failed and is not done; old rows stay until it is killed (KILL MUTATION) or fixed", "table", table, "reason", failure)
		} else {
			slog.Info("retention: a mutation of the table is still running; the next start looks again", "table", table)
		}
		return nil
	}
	in := ""
	if partition != "" {
		in = " IN PARTITION ID '" + partition + "'"
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" DELETE"+in+" WHERE "+old); err != nil {
		return fmt.Errorf("delete old rows: %w", err)
	}
	mRetention.WithLabelValues(table, "delete_mutation").Inc()
	slog.Info("retention: started a delete of the rows older than the retention", "table", table, "partition", partition, "rows", n)
	return nil
}
