package console

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// evidence.retention reaches every table, also for rows that are stored already (#745, #765), on a real ClickHouse (see
// savings_clickhouse_test.go for how to run these; the scratch database is "retention_test").

// retentionTables are the tables that hold audit or personal data, with the expression of the time of a row.
var retentionTables = map[string]string{logsTable: "Timestamp", stepsTable: "ts", callsTable: "toDateTime(day)",
	llmTable: "toDateTime(day)", compressTable: "toDateTime(day)", classifierTable: "toDateTime(day)"}

// retentionSeed creates every table and seeds one call (with the records every table counts) 40 days and one 10 days ago.
func retentionSeed(t *testing.T) *Audit {
	t.Helper()
	a := clickhouseTestDB(t, "retention_test")
	ctx := context.Background()
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil { // the steps view takes every record, so old ones are counted
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, ago := range []int{40, 10} {
		at := now.AddDate(0, 0, -ago)
		r := llm("ana@example.com", `["eng"]`, "gemma", "auto", 500, 50)
		r["ambit.classifier.input_tokens"], r["ambit.classifier.output_tokens"] = "300", "2"
		r["ambit.key_id"] = "k1"
		insertLog(t, a, at, r)
		insertLog(t, a, at.Add(time.Second), guardRecord("crm", "json", `["eng"]`, 4800, 900))
	}
	return a
}

// retentionRows counts the rows of a table older than 35 days (the 40-day call) and newer than 20 days (the 10-day call).
func retentionRows(t *testing.T, a *Audit, table string) (old, fresh uint64) {
	t.Helper()
	at := retentionTables[table]
	q := fmt.Sprintf("SELECT countIf(%s < now() - INTERVAL 35 DAY), countIf(%s >= now() - INTERVAL 20 DAY) FROM %s", at, at, table)
	if err := a.DB.QueryRowContext(context.Background(), q).Scan(&old, &fresh); err != nil {
		t.Fatalf("%s: %v", table, err)
	}
	return
}

// retentionSettled waits until ClickHouse has finished the DELETE mutations that a run started.
func retentionSettled(t *testing.T, a *Audit) {
	t.Helper()
	for range 100 {
		var n uint64
		if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM system.mutations WHERE database = currentDatabase() AND NOT is_done").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("a mutation did not finish")
}

func retentionTTLDays(t *testing.T, a *Audit, table string) string {
	t.Helper()
	var ddl string
	if err := a.DB.QueryRowContext(context.Background(), "SELECT create_table_query FROM system.tables WHERE database = currentDatabase() AND name = '"+table+"'").Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	return ddl
}

// A shorter retention changes the TTL of otel_logs (#765) and removes the old rows of every table, and only them (#745).
func TestRetentionShorterRemovesOldRows(t *testing.T) {
	a := retentionSeed(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs MODIFY TTL toDateTime(Timestamp) + INTERVAL 365 DAY"); err != nil {
		t.Fatal(err)
	}
	for table := range retentionTables {
		if old, fresh := retentionRows(t, a, table); old == 0 || fresh == 0 {
			t.Fatalf("%s is seeded with %d old and %d new rows", table, old, fresh)
		}
	}
	// A partition that holds records on both sides of the cutoff: only the older one goes (it is not a call, so only otel_logs has it).
	cut := time.Now().UTC().AddDate(0, 0, -30)
	insertLog(t, a, cut.Add(-2*time.Minute), map[string]string{"test": "just-before"})
	insertLog(t, a, cut.Add(2*time.Minute), map[string]string{"test": "just-after"})

	for run := 1; run <= 2; run++ { // the second run changes nothing and fails nothing
		a.EnforceRetention(ctx, 30, 30)
		retentionSettled(t, a)
		for table := range retentionTables {
			if old, fresh := retentionRows(t, a, table); old != 0 || fresh == 0 {
				t.Errorf("run %d: %s has %d rows older than 35 days (want 0) and %d newer than 20 days (want some)", run, table, old, fresh)
			}
		}
		var before, after uint64
		if err := a.DB.QueryRowContext(ctx, "SELECT countIf(LogAttributes['test'] = 'just-before'), countIf(LogAttributes['test'] = 'just-after') FROM otel_logs").Scan(&before, &after); err != nil || before != 0 || after != 1 {
			t.Errorf("run %d: the record just before the cutoff: %d (want 0), just after: %d (want 1) (%v)", run, before, after, err)
		}
		if ddl := retentionTTLDays(t, a, logsTable); !strings.Contains(ddl, "toIntervalDay(30)") {
			t.Errorf("run %d: the TTL of otel_logs is not 30 days:\n%s", run, ddl)
		}
	}
}

// A longer retention removes nothing and sets the TTL.
func TestRetentionLongerKeepsRows(t *testing.T) {
	a := retentionSeed(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs MODIFY TTL toDateTime(Timestamp) + INTERVAL 30 DAY"); err != nil {
		t.Fatal(err)
	}
	type pair struct{ old, fresh uint64 }
	before := map[string]pair{}
	for table := range retentionTables {
		o, f := retentionRows(t, a, table)
		before[table] = pair{o, f}
	}
	a.EnforceRetention(ctx, 90, 90)
	retentionSettled(t, a)
	for table := range retentionTables {
		if o, f := retentionRows(t, a, table); (pair{o, f}) != before[table] {
			t.Errorf("%s: %v rows before, %d old and %d new after a longer retention", table, before[table], o, f)
		}
	}
	if ddl := retentionTTLDays(t, a, logsTable); !strings.Contains(ddl, "toIntervalDay(90)") {
		t.Errorf("the TTL of otel_logs is not 90 days:\n%s", ddl)
	}
}

// A run that is stopped (a restart) leaves nothing half done: the next run finishes the work.
func TestRetentionRestartFinishes(t *testing.T) {
	a := retentionSeed(t)
	stopped, stop := context.WithCancel(context.Background())
	stop()
	a.EnforceRetention(stopped, 30, 30) // every statement fails; it must not panic or remove anything
	for table := range retentionTables {
		if old, _ := retentionRows(t, a, table); old == 0 {
			t.Errorf("%s lost its old rows in a stopped run", table)
		}
	}
	a.EnforceRetention(context.Background(), 30, 30)
	retentionSettled(t, a)
	for table := range retentionTables {
		if old, fresh := retentionRows(t, a, table); old != 0 || fresh == 0 {
			t.Errorf("%s has %d old and %d new rows after the restart", table, old, fresh)
		}
	}
}

// A user without ALTER: a warning for the TTL and for each table, no panic, and no row is lost.
func TestRetentionWithoutGrantWarns(t *testing.T) {
	a := retentionSeed(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "CREATE USER IF NOT EXISTS retention_ro IDENTIFIED WITH plaintext_password BY 'ro'"); err != nil {
		t.Skipf("cannot create a user: %v", err)
	}
	if _, err := a.DB.ExecContext(ctx, "GRANT SELECT, INSERT ON retention_test.* TO retention_ro"); err != nil {
		t.Skipf("cannot grant: %v", err)
	}
	ro := OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: "retention_ro", Password: "ro", Database: "retention_test"})
	defer ro.DB.Close()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	ro.EnforceRetention(ctx, 30, 30)
	if !strings.Contains(logs.String(), "cannot set the TTL of otel_logs") || !strings.Contains(logs.String(), "cannot remove old rows") {
		t.Errorf("no warning for the missing grant:\n%s", logs.String())
	}
	for table := range retentionTables {
		if old, _ := retentionRows(t, a, table); old == 0 {
			t.Errorf("%s lost its old rows without the grant", table)
		}
	}
}

// evidence.retention of zero or less: the collector gives otel_logs no TTL and it keeps everything; the console must not add one.
func TestRetentionOffLeavesRawRecords(t *testing.T) {
	a := retentionSeed(t)
	a.LogsRetentionOff = true
	before, _ := retentionRows(t, a, logsTable)
	ttl := retentionTTLDays(t, a, logsTable)
	a.EnforceRetention(context.Background(), 30, 1)
	retentionSettled(t, a)
	if after, _ := retentionRows(t, a, logsTable); after != before || retentionTTLDays(t, a, logsTable) != ttl {
		t.Errorf("otel_logs changed: %d old rows before, %d after", before, after)
	}
}
