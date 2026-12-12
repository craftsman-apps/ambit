package console

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
)

// evidence.retention reaches every table, also for rows that are stored already (#745, #765), on a real ClickHouse (see
// savings_clickhouse_test.go for how to run these; the scratch database is "retention_test").

// retentionTables are the tables that hold audit or personal data, with the expression of the time of a row.
var retentionTables = map[string]string{logsTable: "Timestamp", stepsTable: "ts", callsTable: "toDateTime(day)",
	llmTable: "toDateTime(day)", compressTable: "toDateTime(day)", classifierTable: "toDateTime(day)", capture.AuditTable: "toDateTime(time)"}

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
	if err := EnsureCaptureTables(ctx, a.DB, 365); err != nil { // the capture audit table follows evidence.retention too (#829)
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, ago := range []int{40, 10} {
		at := now.AddDate(0, 0, -ago)
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.AuditTable+" (time, actor, action, `window`) VALUES (?, 'admin@example.com', 'view', 'cw-1')", at); err != nil {
			t.Fatal(err)
		}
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
	for run := 1; run <= 2; run++ { // the second run changes nothing and fails nothing
		a.EnforceRetention(ctx, 30, 30)
		retentionSettled(t, a)
		for table := range retentionTables {
			if old, fresh := retentionRows(t, a, table); old != 0 || fresh == 0 {
				t.Errorf("run %d: %s has %d rows older than 35 days (want 0) and %d newer than 20 days (want some)", run, table, old, fresh)
			}
		}
		for _, table := range []string{logsTable, capture.AuditTable} {
			if ddl := retentionTTLDays(t, a, table); !strings.Contains(ddl, "toIntervalDay(30)") {
				t.Errorf("run %d: the TTL of %s is not 30 days:\n%s", run, table, ddl)
			}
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
	for _, table := range []string{logsTable, capture.AuditTable} {
		if ddl := retentionTTLDays(t, a, table); !strings.Contains(ddl, "toIntervalDay(90)") {
			t.Errorf("the TTL of %s is not 90 days:\n%s", table, ddl)
		}
	}
}

// Capture is off: the capture audit table does not exist, and that is no failure (no warning, no counted failure).
func TestRetentionWithoutCaptureTables(t *testing.T) {
	a := retentionSeed(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "DROP TABLE "+capture.AuditTable+" SYNC"); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)
	a.EnforceRetention(ctx, 30, 30)
	retentionSettled(t, a)
	if strings.Contains(logs.String(), capture.AuditTable) || strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("the missing capture audit table is logged as a problem:\n%s", logs.String())
	}
	if old, _ := retentionRows(t, a, callsTable); old != 0 {
		t.Errorf("the other tables are not purged: %d old rows left in %s", old, callsTable)
	}
}

// #774: a delete that started with a shorter retention and is not done must not outlive a longer retention. The delete is held
// unfinished with SYSTEM STOP MERGES (the user needs that grant). This test runs only where a ClickHouse is given
// (AMBIT_TEST_CLICKHOUSE_ADDR); there it fails, and does not skip, when it cannot show the case, so that a run in CI cannot pass without it.
func TestRetentionLongerCancelsALaterDelete(t *testing.T) {
	a := retentionSeed(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "SYSTEM STOP MERGES "+callsTable); err != nil {
		t.Fatalf("cannot stop merges (the ClickHouse user needs SYSTEM STOP MERGES): %v", err)
	}
	defer func() { _, _ = a.DB.ExecContext(ctx, "SYSTEM START MERGES "+callsTable) }()
	unfinished := func(like string) (n uint64) {
		q := "SELECT count() FROM system.mutations WHERE database = currentDatabase() AND table = '" + callsTable + "' AND NOT is_done AND position(command, '" + like + "') > 0"
		if err := a.DB.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The retention was 1 day: the delete removes every row older than 2 days (both seeded calls). A second delete is of another kind.
	short, _ := retentionCut(time.Now().Unix(), 1)
	for _, stmt := range []string{
		fmt.Sprintf("ALTER TABLE %s DELETE WHERE toUnixTimestamp(toDateTime(%s)) < %d", callsTable, utcDay, short),
		"ALTER TABLE " + callsTable + " DELETE WHERE day < toDate('1970-01-02')",
	} {
		if _, err := a.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if unfinished("toUnixTimestamp") != 1 || unfinished("1970-01-02") != 1 {
		t.Fatal("ClickHouse did not hold the mutations back; the test cannot show the case")
	}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)
	if rows, err := a.DB.QueryContext(ctx, "SELECT mutation_id, command FROM system.mutations WHERE database = currentDatabase() AND table = '"+callsTable+"' AND NOT is_done"); err == nil {
		for rows.Next() {
			var id, cmd string
			_ = rows.Scan(&id, &cmd)
			t.Logf("unfinished before: %s: %s", id, cmd) // what ClickHouse wrote for the two statements
		}
		rows.Close()
	}
	a.EnforceRetention(ctx, 30, 30) // the retention is longer now (30 days): the cut-off of the first delete is later than the new one
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		t.Logf("console log: %s", line)
	}
	if n := unfinished("toUnixTimestamp"); n != 0 {
		t.Errorf("%d unfinished age deletes with a later cut-off are left", n)
	}
	if n := unfinished("1970-01-02"); n != 1 {
		t.Errorf("a delete of another kind was killed or lost: %d", n)
	}
	if _, err := a.DB.ExecContext(ctx, "SYSTEM START MERGES "+callsTable); err != nil {
		t.Fatal(err)
	}
	retentionSettled(t, a)
	if _, fresh := retentionRows(t, a, callsTable); fresh == 0 {
		t.Error("the delete that was cancelled removed the rows of the 10-day call")
	}
	if !t.Failed() {
		t.Log("ok: the unfinished delete with a later cut-off was cancelled, the delete of another kind stayed, the rows of the 10-day call are kept")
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

// evidence.retention of zero or less keeps everything, as the collector does: no table loses a row and otel_logs gets no TTL
// (M1 of the review). The values are the ones the console start passes.
func TestRetentionOffKeepsEverything(t *testing.T) {
	for _, in := range []string{"0s", "0", "-1h"} {
		a := retentionSeed(t)
		days, off, err := EvidenceRetention(in)
		if err != nil || !off {
			t.Fatalf("%q: days %d off %v err %v", in, days, off, err)
		}
		a.LogsRetentionOff = off
		type pair struct{ old, fresh uint64 }
		before := map[string]pair{}
		for table := range retentionTables {
			o, f := retentionRows(t, a, table)
			before[table] = pair{o, f}
		}
		ttl := retentionTTLDays(t, a, logsTable)
		a.EnforceRetention(context.Background(), days, days)
		retentionSettled(t, a)
		for table := range retentionTables {
			if o, f := retentionRows(t, a, table); (pair{o, f}) != before[table] {
				t.Errorf("%q: %s changed from %v to %d old and %d new rows", in, table, before[table], o, f)
			}
		}
		if retentionTTLDays(t, a, logsTable) != ttl {
			t.Errorf("%q: the TTL of otel_logs changed", in)
		}
	}
}

// A retention of 525600h (60 years) or 876000h (100 years) is out of the range of a DateTime: the console cuts it to MaxRetentionDays,
// and the purge removes nothing, whichever value reaches it (H1 of the review).
func TestRetentionVeryLongKeepsEverything(t *testing.T) {
	for _, in := range []string{"525600h", "876000h"} {
		a := retentionSeed(t)
		days, off, err := EvidenceRetention(in)
		if err != nil || off || days != MaxRetentionDays {
			t.Fatalf("%q: days %d off %v err %v", in, days, off, err)
		}
		type pair struct{ old, fresh uint64 }
		before := map[string]pair{}
		for table := range retentionTables {
			o, f := retentionRows(t, a, table)
			before[table] = pair{o, f}
		}
		raw, _ := RetentionDays(in) // the uncut value (21900 or 36500 days) must be as safe
		for _, d := range []int{days, raw} {
			a.EnforceRetention(context.Background(), d, d)
			retentionSettled(t, a)
			for table := range retentionTables {
				if o, f := retentionRows(t, a, table); (pair{o, f}) != before[table] {
					t.Errorf("%q with %d days: %s changed from %v to %d old and %d new rows", in, d, table, before[table], o, f)
				}
			}
		}
	}
}

// The cut-off is computed in integers: out-of-range retentions give no cut-off.
func TestRetentionCut(t *testing.T) {
	now := int64(1_796_000_000) // December 2026
	for _, tc := range []struct {
		days int
		ok   bool
		want int64
	}{{30, true, now - 31*86400}, {1, true, now - 2*86400}, {MaxRetentionDays, true, now - (MaxRetentionDays+1)*86400},
		{0, false, 0}, {-5, false, 0}, {21900, false, 0}, {36500, false, 0}, {MaxRetentionDays + 1, false, 0}} {
		if got, ok := retentionCut(now, tc.days); ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%d days: %d %v, want %d %v", tc.days, got, ok, tc.want, tc.ok)
		}
	}
	if _, ok := retentionCut(1_000_000, 30); ok { // a clock before 1970 + 31 days
		t.Error("a cut-off before 1970 was accepted")
	}
	for in, want := range map[string]struct {
		days int
		off  bool
	}{"8760h": {365, false}, "36h": {2, false}, "525600h": {MaxRetentionDays, false}, "876000h": {MaxRetentionDays, false},
		"0s": {MaxRetentionDays, true}, "0": {MaxRetentionDays, true}, "-1h": {MaxRetentionDays, true}} {
		if days, off, err := EvidenceRetention(in); err != nil || days != want.days || off != want.off {
			t.Errorf("%q: %d %v %v, want %d %v", in, days, off, err, want.days, want.off)
		}
	}
	if _, _, err := EvidenceRetention("one year"); err == nil {
		t.Error("a malformed retention was accepted")
	}
}

// The boundary, for every table (M2 of the review): with the clock fixed, a row before the cut-off is removed and every row from
// the cut-off on is kept, to the second. The cut-off is the retention and one day (the last day is left to the TTL). A daily row
// is old when its whole UTC day is before it.
func TestRetentionBoundaryIsExactInEveryTable(t *testing.T) {
	a := retentionSeed(t)
	ctx := context.Background()
	const days = 30
	// The fixed clock is two days ahead, at noon UTC, so the rows near the cut-off are newer than the real TTL of 30 days and no merge removes them.
	now := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 2).Add(12 * time.Hour)
	cut := time.Unix(now.Unix()-(days+1)*86400, 0).UTC() // noon of day X
	x := cut.Truncate(24 * time.Hour)
	all := []string{logsTable, stepsTable, callsTable, llmTable, compressTable, classifierTable}
	exact := []string{logsTable, stepsTable}
	cases := []struct {
		name    string
		at      time.Time
		removed []string // the tables that lose the row
	}{
		{"day-before-last-second", x.Add(-time.Second), all},
		{"cut-minus-1s", cut.Add(-time.Second), exact},
		{"cut-exact", cut, nil},
		{"cut-plus-1s", cut.Add(time.Second), nil},
		{"next-day-start", x.AddDate(0, 0, 1), nil},
		{"day-before-start", x.AddDate(0, 0, -1), all},
	}
	key := func(table, name string) (col, val string) {
		switch table {
		case logsTable:
			return "LogAttributes['jwt.email']", name + "@example.com"
		case stepsTable, callsTable:
			return "email", name + "@example.com"
		}
		return "grp", "g-" + name
	}
	for _, c := range cases {
		r := llm(c.name+"@example.com", `["g-`+c.name+`"]`, "gemma", "auto", 500, 50)
		r["ambit.classifier.input_tokens"], r["ambit.classifier.output_tokens"] = "300", "2"
		insertLog(t, a, c.at, r)
		insertLog(t, a, c.at, guardRecord("crm", "json", `["g-`+c.name+`"]`, 4800, 900))
	}
	count := func(table, name string) uint64 {
		col, val := key(table, name)
		var n uint64
		if err := a.DB.QueryRowContext(ctx, fmt.Sprintf("SELECT count() FROM %s WHERE %s = '%s'", table, col, val)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := map[string]map[string]uint64{}
	for _, c := range cases {
		before[c.name] = map[string]uint64{}
		for _, table := range all {
			if before[c.name][table] = count(table, c.name); before[c.name][table] == 0 {
				t.Fatalf("%s: %s has no seeded row", c.name, table)
			}
		}
	}
	for run := 1; run <= 2; run++ {
		a.enforceRetentionAt(ctx, now.Unix(), days, days)
		retentionSettled(t, a)
		for _, c := range cases {
			for _, table := range all {
				want := before[c.name][table]
				if slices.Contains(c.removed, table) {
					want = 0
				}
				if got := count(table, c.name); got != want {
					t.Errorf("run %d: %s, row at %s: %s has %d rows, want %d", run, c.name, c.at.Format(time.RFC3339), table, got, want)
				}
			}
		}
	}
}
