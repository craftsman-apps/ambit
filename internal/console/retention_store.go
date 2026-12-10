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
//   - a table without day partitions (ambit_calls_daily_v3 and the three Savings summaries): one DELETE, only when it holds old
//     rows and no earlier mutation of the table is still running.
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
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const logsTable = "otel_logs"

// utcDay is the time of a summary row: its day is a UTC date, the table expires it from UTC midnight of that day.
const utcDay = "toDateTime(day, 'UTC')"

var mRetention = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_retention_purge_total",
	Help: "Statements that remove rows older than evidence.retention: a dropped partition, a delete mutation, or a failure."}, []string{"table", "action"})

// dayPartitionKey matches the partition keys that give one partition for each day.
var dayPartitionKey = regexp.MustCompile(`^(toDate|toYYYYMMDD)\(`)

// retentionTarget is a table and the expression of its row time; a row is old when that time plus the retention is past.
type retentionTarget struct {
	table, at string
	days      int
}

// EnforceRetention sets the TTL of otel_logs and removes the rows older than the retention from every table that holds audit
// or personal data. days is evidence.summaryRetention (the three Savings tables), callDays is evidence.retention.
// It never returns an error: each failure is a warning and the next table is tried.
func (a *Audit) EnforceRetention(ctx context.Context, days, callDays int) {
	if a.LogsRetentionOff { // evidence.retention of 0 or less: the collector gave otel_logs no TTL, so it keeps everything
		slog.Info("retention: evidence.retention is not a positive duration; otel_logs is left as it is")
	}
	logAt := "toDateTime(Timestamp)" // the collector's TTL expression; newer exporters have the column TimestampTime
	var n uint64
	if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = '`+logsTable+`' AND name = 'TimestampTime'`).Scan(&n); err == nil && n > 0 {
		logAt = "TimestampTime"
	}
	if !a.LogsRetentionOff {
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
	if !a.LogsRetentionOff {
		targets = append([]retentionTarget{{logsTable, logAt, callDays}}, targets...)
	}
	for _, t := range targets {
		if err := purgeOld(ctx, a.DB, t); err != nil {
			mRetention.WithLabelValues(t.table, "failed").Inc()
			slog.Warn("retention: cannot remove old rows; they stay until ClickHouse merges the table (the ClickHouse user needs ALTER DELETE and DROP PARTITION)", "table", t.table, "retentionDays", t.days, "err", err)
		}
	}
}

// purgeOld removes the rows of one table that are older than its retention.
func purgeOld(ctx context.Context, db *sql.DB, t retentionTarget) error {
	var key string
	if err := db.QueryRowContext(ctx, `SELECT partition_key FROM system.tables WHERE database = currentDatabase() AND name = '`+t.table+`'`).Scan(&key); err != nil {
		return fmt.Errorf("read the partition key: %w", err)
	}
	var cut int64 // unix seconds on the server's clock: a row is old when its time is before it
	if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT toUnixTimestamp(now() - INTERVAL %d DAY)", t.days)).Scan(&cut); err != nil {
		return fmt.Errorf("read the server time: %w", err)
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
	var running uint64
	if err := db.QueryRowContext(ctx, `SELECT count() FROM system.mutations WHERE database = currentDatabase() AND table = '`+table+`' AND NOT is_done`).Scan(&running); err == nil && running > 0 {
		slog.Info("retention: a mutation of the table is still running; the next start looks again", "table", table)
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
