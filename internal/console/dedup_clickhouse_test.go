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

// #1136 (E8): on the pinned ClickHouse (26.3.80.13) the deduplication window alone removes a block written twice, both
// synchronous and asynchronous, and the five summary tables that the views fill count it once. The collector sends
// synchronous inserts (async_insert=0), so a repeat is a block of its own and does not lose a new block. The tests need
// AMBIT_TEST_CLICKHOUSE_ADDR (see savings_clickhouse_test.go), with the database steps_test.

// dedupCounts are the numbers that a block written once must increase by 1 in every summary table and by its rows in
// otel_logs.
type dedupCounts struct {
	logs, calls, steps, llm, compress, classifier uint64
}

func readDedupCounts(t *testing.T, a *Audit) dedupCounts {
	t.Helper()
	var c dedupCounts
	for _, q := range []struct {
		query string
		n     *uint64
	}{
		{"SELECT count() FROM otel_logs", &c.logs},
		{"SELECT toUInt64(sum(calls)) FROM " + callsTable, &c.calls},
		{"SELECT count() FROM " + stepsTable, &c.steps},
		{"SELECT toUInt64(sum(requests)) FROM " + llmTable + " WHERE grp = ''", &c.llm},
		{"SELECT toUInt64(sum(results)) FROM " + compressTable + " WHERE grp = ''", &c.compress},
		{"SELECT toUInt64(sum(calls)) FROM " + classifierTable + " WHERE grp = ''", &c.classifier},
	} {
		if err := a.DB.QueryRowContext(context.Background(), q.query).Scan(q.n); err != nil {
			t.Fatalf("%s: %v", q.query, err)
		}
	}
	return c
}

func (c dedupCounts) sub(p dedupCounts) dedupCounts {
	return dedupCounts{c.logs - p.logs, c.calls - p.calls, c.steps - p.steps, c.llm - p.llm, c.compress - p.compress, c.classifier - p.classifier}
}

func (c dedupCounts) String() string {
	return fmt.Sprintf("logs=%d calls=%d steps=%d llm=%d compress=%d classifier=%d",
		c.logs, c.calls, c.steps, c.llm, c.compress, c.classifier)
}

// dedupBlock is the SQL text of an INSERT of two records: an LLM call (Usage, Sessions, Savings LLM and classifier) and
// a guard compression record (Savings compression), so one block touches all five summary tables.
func dedupBlock(ts time.Time, email string) string {
	llmRec := llm(email, `["eng"]`, "gemma", "auto", 1000, 200)
	llmRec["ambit.router"] = "auto"
	llmRec["ambit.classifier.input_tokens"] = "300"
	llmRec["ambit.classifier.output_tokens"] = "2"
	comp := guardRecord("crm", "json", `["eng"]`, 4800, 900)
	row := func(attrs map[string]string) string {
		keys := make([]string, 0, len(attrs))
		for k := range attrs {
			keys = append(keys, k)
		}
		// the map has no required order; sort so the two inserts have the same text
		for i := 0; i < len(keys); i++ {
			for j := i + 1; j < len(keys); j++ {
				if keys[j] < keys[i] {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		kv := make([]string, 0, len(keys))
		for _, k := range keys {
			kv = append(kv, sq(k)+":"+sq(attrs[k]))
		}
		return fmt.Sprintf("('%s', {%s})", ts.UTC().Format("2006-01-02 15:04:05.000000000"), strings.Join(kv, ","))
	}
	return "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES " + row(llmRec) + ", " + row(comp)
}

func execDedup(t *testing.T, a *Audit, sql string, settings string) {
	t.Helper()
	if settings != "" {
		sql = strings.Replace(sql, " VALUES ", " SETTINGS "+settings+" VALUES ", 1)
	}
	if _, err := a.DB.ExecContext(context.Background(), sql); err != nil {
		t.Fatalf("%s: %v", settings, err)
	}
}

func TestDedupOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	ensureDedupWindows(ctx, a.DB)
	// Every table has the window after the console's start.
	for _, table := range dedupTables() {
		var engineFull string
		if err := a.DB.QueryRowContext(ctx, `SELECT engine_full FROM system.tables WHERE database = currentDatabase() AND name = '`+table+`'`).Scan(&engineFull); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if n, ok := dedupWindowIn(engineFull); !ok || n != dedupWindow {
			t.Errorf("%s: non_replicated_deduplication_window %d (present %v), want %d:\n%s", table, n, ok, dedupWindow, engineFull)
		}
	}
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	// 1. The same block twice, synchronous. The views count it once.
	start := readDedupCounts(t, a)
	block := dedupBlock(base, "dedup-sync@example.com")
	execDedup(t, a, block, "")
	afterOne := readDedupCounts(t, a).sub(start)
	if want := (dedupCounts{2, 1, 1, 1, 1, 1}); afterOne != want {
		t.Fatalf("after one synchronous block: %s, want %s", afterOne, want)
	}
	execDedup(t, a, block, "")
	afterTwo := readDedupCounts(t, a).sub(start)
	if afterTwo != afterOne {
		t.Errorf("the same synchronous block twice: %s; want %s (the second block dropped, views once)", afterTwo, afterOne)
	}

	// 2. The same block twice, asynchronous (wait_for_async_insert=1: each insert flushes on its own).
	start = readDedupCounts(t, a)
	block = dedupBlock(base.Add(time.Hour), "dedup-async@example.com")
	async := "async_insert=1, wait_for_async_insert=1"
	execDedup(t, a, block, async)
	afterOne = readDedupCounts(t, a).sub(start)
	if want := (dedupCounts{2, 1, 1, 1, 1, 1}); afterOne != want {
		t.Fatalf("after one asynchronous block: %s, want %s", afterOne, want)
	}
	execDedup(t, a, block, async)
	afterTwo = readDedupCounts(t, a).sub(start)
	if afterTwo != afterOne {
		t.Errorf("the same asynchronous block twice: %s; want %s (the second block dropped, views once)", afterTwo, afterOne)
	}

	// 3. A repeat of a stored block and a new block, one right after the other: synchronous inserts are separate blocks, so
	// the repeat is dropped and the new block stored. (The collector sends synchronous inserts: async_insert=0. A
	// multi-entry asynchronous flush with a repeat and a new block in the same partition of a partitioned table hits a
	// ClickHouse 26.3 fault, Invalid partition key size: 0, and loses the new block.)
	start = readDedupCounts(t, a)
	repeat := dedupBlock(base.Add(2*time.Hour), "dedup-repeat@example.com")
	execDedup(t, a, repeat, "")
	if got := readDedupCounts(t, a).sub(start); got != (dedupCounts{2, 1, 1, 1, 1, 1}) {
		t.Fatalf("after one synchronous block: %s", got)
	}
	fresh := dedupBlock(base.Add(3*time.Hour), "dedup-new@example.com")
	execDedup(t, a, repeat, "") // the earlier block again
	execDedup(t, a, fresh, "")  // a new block
	got := readDedupCounts(t, a).sub(start)
	if want := (dedupCounts{4, 2, 2, 2, 2, 2}); got != want {
		t.Errorf("a synchronous repeat and a new block: %s, want %s (only the new block stored)", got, want)
	}
}

func TestDedupWithoutAlterWarnsOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	ensureDedupWindows(ctx, a.DB)
	// Put otel_logs back to the default so the console has a table to change.
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs MODIFY SETTING non_replicated_deduplication_window = 0"); err != nil {
		t.Fatalf("reset the window: %v", err)
	}
	const user = "dedup_ro"
	for _, q := range []string{"DROP USER IF EXISTS " + user, "CREATE USER " + user + " IDENTIFIED WITH plaintext_password BY 'ro'", "GRANT SELECT ON steps_test.* TO " + user} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	t.Cleanup(func() { _, _ = a.DB.ExecContext(context.Background(), "DROP USER IF EXISTS "+user) })
	ro := OpenAudit(ClickHouse{Addr: os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), User: user, Password: "ro", Database: "steps_test"})
	defer ro.DB.Close() //nolint:errcheck
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	ensureDedupWindows(ctx, ro.DB)
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Errorf("%d warnings for a user that may not alter, want 1:\n%s", n, logs.String())
	}
	if s := logs.String(); !strings.Contains(s, "non_replicated_deduplication_window") || !strings.Contains(s, "otel_logs") {
		t.Errorf("the warning does not name the setting and the table:\n%s", s)
	}
	// The console can still read and write its tables.
	if err := a.DB.QueryRowContext(ctx, "SELECT 1").Scan(new(int)); err != nil {
		t.Fatal(err)
	}
	// Setting it with the console's user works, and a later start reads 1000 and does not warn (not even without ALTER).
	ensureDedupWindows(ctx, a.DB)
	var engineFull string
	if err := a.DB.QueryRowContext(ctx, `SELECT engine_full FROM system.tables WHERE database = currentDatabase() AND name = 'otel_logs'`).Scan(&engineFull); err != nil {
		t.Fatal(err)
	}
	if n, ok := dedupWindowIn(engineFull); !ok || n != dedupWindow {
		t.Errorf("after ensureDedupWindows: window %d (present %v), want %d:\n%s", n, ok, dedupWindow, engineFull)
	}
	logs.Reset()
	ensureDedupWindows(ctx, ro.DB)
	if logs.Len() != 0 {
		t.Errorf("a table that already has the window was altered or warned about:\n%s", logs.String())
	}
}
