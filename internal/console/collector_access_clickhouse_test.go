package console

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
)

// FX14-c (3.8): the collector's user on a real ClickHouse (the image the chart pins). Skipped unless AMBIT_TEST_CLICKHOUSE_ADDR is set (see
// savings_clickhouse_test.go); the user in AMBIT_TEST_CLICKHOUSE_USER needs access management (the chart's CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1).
// The scratch database fx14_access must not exist or may be dropped; the test creates and drops it.

const accessDB = "fx14_access"

func TestCollectorUserOnClickHouse(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("AMBIT_TEST_CLICKHOUSE_ADDR is not set")
	}
	ctx := context.Background()
	adminUser, adminPw := os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD")
	boot := OpenAudit(ClickHouse{Addr: addr, User: adminUser, Password: adminPw, Database: "default"})
	for _, q := range []string{"DROP DATABASE IF EXISTS " + accessDB + " SYNC", "CREATE DATABASE " + accessDB, "DROP USER IF EXISTS " + CollectorClickHouseUser} {
		if _, err := boot.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = boot.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+accessDB+" SYNC")
		_, _ = boot.DB.ExecContext(ctx, "DROP USER IF EXISTS "+CollectorClickHouseUser)
		boot.DB.Close()
	})
	a := clickhouseTestDB(t, accessDB) // the console's user, with otel_logs as the collector makes it
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	// A view of an earlier revision that the console's code does not know: no SQL SECURITY clause, a name not in the code.
	for _, q := range []string{
		"CREATE TABLE old_target (day Date, n UInt64) ENGINE = SummingMergeTree ORDER BY day",
		"CREATE MATERIALIZED VIEW old_revision_mv TO old_target AS SELECT toDate(Timestamp) AS day, count() AS n FROM otel_logs GROUP BY day",
	} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil { // the five views of this revision, with the clause
		t.Fatal(err)
	}

	const password = "pw-of-the-collector-1"
	for i := range 2 { // it is safe to run again (every console start runs it)
		if err := CollectorAccessSQL(ctx, a.DB, accessDB, password); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	views, err := ListViews(ctx, a.DB)
	if err != nil || len(views) < 6 {
		t.Fatalf("views %v, err %v: want the five of the console and the old one", views, err)
	}
	for _, v := range views {
		if !strings.Contains(v.Create, "SQL SECURITY DEFINER") {
			t.Errorf("view %s has no SQL SECURITY DEFINER after the step: %s", v.Name, v.Create)
		}
	}

	c := OpenAudit(ClickHouse{Addr: addr, User: CollectorClickHouseUser, Password: password, Database: accessDB})
	t.Cleanup(func() { c.DB.Close() })
	// It writes records, and every view target gets them (the views run with the console user's rights).
	ts := time.Now().UTC()
	insertLog(t, c, ts, llm("user1@example.com", `["eng"]`, "claude-sonnet", "", 1000, 200))
	insertLog(t, c, ts, guardRecord("crm", "json", `["eng"]`, 900, 100))
	for _, table := range []string{llmTable, compressTable, callsTable, "old_target"} {
		var n uint64
		if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+table).Scan(&n); err != nil || n == 0 {
			t.Errorf("%s has %d rows after the collector's insert (err %v): a view did not run", table, n, err)
		}
	}
	// It makes what the exporter makes at its start (create_schema), and nothing else.
	for _, q := range []string{"CREATE DATABASE IF NOT EXISTS " + accessDB, "CREATE TABLE IF NOT EXISTS otel_logs (Timestamp DateTime64(9)) ENGINE = Memory"} {
		if _, err := c.DB.ExecContext(ctx, q); err != nil {
			t.Errorf("the collector's user is refused what its exporter runs at start: %s: %v", q, err)
		}
	}
	for _, q := range []string{
		"SELECT count() FROM otel_logs",
		"SELECT Timestamp FROM otel_logs LIMIT 1",
		"INSERT INTO " + capture.AuditTable + " (time) VALUES (now())",
		"INSERT INTO " + llmTable + " (day, grp, router, model, requests, input_tokens, output_tokens) VALUES (today(), '', '', 'm', 1, 1, 1)",
		"INSERT INTO " + callsTable + " (day) VALUES (today())",
		"ALTER TABLE otel_logs DELETE WHERE 1",
		"TRUNCATE TABLE otel_logs",
		"DROP TABLE otel_logs",
		"ALTER TABLE otel_logs MODIFY TTL toDateTime(Timestamp) + INTERVAL 1 DAY",
		"CREATE TABLE x_fx14 (a UInt8) ENGINE = Memory",
		"CREATE DATABASE evil_fx14",
		"DROP DATABASE " + accessDB,
		"SELECT name FROM system.users",
		"SHOW CREATE USER " + CollectorClickHouseUser + " ",
		"ALTER USER " + CollectorClickHouseUser + " IDENTIFIED BY 'x'",
		"GRANT SELECT ON " + accessDB + ".* TO " + CollectorClickHouseUser,
		// what a user with only these rights could still try: the server's own tables, table functions that read or reach outside, and the
		// statements that change or stop work (they stay refused while select_from_system_db_requires_grant is true, and a later image
		// or setting that opens one of them fails here). Measured on 26.3.78.119: SELECT * FROM numbers(1) and CREATE TEMPORARY TABLE are
		// allowed; they read no data of Ambit and reach nothing outside the session.
		"SELECT query FROM system.query_log LIMIT 1",
		"SELECT * FROM system.processes",
		"SELECT * FROM url('http://127.0.0.1:1/x', CSV, 'a UInt8')", // a table function that leaves the server needs a source grant
		"SELECT * FROM file('x_fx14', CSV, 'a UInt8')",
		"SELECT * FROM remote('127.0.0.1', system.one)",
		"SELECT * FROM merge(currentDatabase(), '.*')",
		"OPTIMIZE TABLE otel_logs FINAL",
		"SYSTEM STOP MERGES otel_logs",
		"KILL QUERY WHERE user = 'ambit'",
		"CREATE OR REPLACE TABLE otel_logs (a UInt8) ENGINE = Memory",
		"RENAME TABLE otel_logs TO x_fx14",
	} {
		if _, err := c.DB.ExecContext(ctx, q); err == nil {
			t.Errorf("the collector's user may run: %s", q)
		}
	}
	rows, err := c.DB.QueryContext(ctx, "SELECT name FROM system.tables WHERE database = '"+accessDB+"'")
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		seen = append(seen, n)
	}
	rows.Close()
	if len(seen) != 1 || seen[0] != "otel_logs" {
		t.Errorf("the collector's user sees the tables %v, want only otel_logs", seen)
	}

	// The password follows the Secret at every start: a new value works, the old one does not.
	if err := CollectorAccessSQL(ctx, a.DB, accessDB, "pw-of-the-collector-2"); err != nil {
		t.Fatal(err)
	}
	old := OpenAudit(ClickHouse{Addr: addr, User: CollectorClickHouseUser, Password: password, Database: accessDB})
	defer old.DB.Close()
	if _, err := old.DB.ExecContext(ctx, "SELECT 1"); err == nil {
		t.Error("the old password still works")
	}
	nw := OpenAudit(ClickHouse{Addr: addr, User: CollectorClickHouseUser, Password: "pw-of-the-collector-2", Database: accessDB})
	defer nw.DB.Close()
	if _, err := nw.DB.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Errorf("the new password does not work: %v", err)
	}
}

// With a user that cannot insert into a view target, the old views (no SQL SECURITY) make the insert fail: this is the case the
// step prevents. Kept as a check of the claim in the design (3.3), on the same server.
func TestInsertWithoutSQLSecurityIsHalfDone(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("AMBIT_TEST_CLICKHOUSE_ADDR is not set")
	}
	ctx := context.Background()
	adminUser, adminPw := os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD")
	boot := OpenAudit(ClickHouse{Addr: addr, User: adminUser, Password: adminPw, Database: "default"})
	const db = "fx14_access2"
	for _, q := range []string{"DROP DATABASE IF EXISTS " + db + " SYNC", "CREATE DATABASE " + db, "DROP USER IF EXISTS " + CollectorClickHouseUser} {
		if _, err := boot.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = boot.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+db+" SYNC")
		_, _ = boot.DB.ExecContext(ctx, "DROP USER IF EXISTS "+CollectorClickHouseUser)
		boot.DB.Close()
	})
	a := clickhouseTestDB(t, db)
	for _, q := range []string{
		"CREATE TABLE old_target (day Date, n UInt64) ENGINE = SummingMergeTree ORDER BY day",
		"CREATE MATERIALIZED VIEW old_revision_mv TO old_target AS SELECT toDate(Timestamp) AS day, count() AS n FROM otel_logs GROUP BY day",
	} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range collectorUserSQL(db, "pw-x") { // the user without the step that secures the views
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	c := OpenAudit(ClickHouse{Addr: addr, User: CollectorClickHouseUser, Password: "pw-x", Database: db})
	defer c.DB.Close()
	_, err := c.DB.ExecContext(ctx, "INSERT INTO otel_logs (Timestamp) VALUES (now())")
	if err == nil {
		t.Fatal("an insert fired a view that runs with the inserting user's rights and still succeeded: the design's premise (3.3) no longer holds on this ClickHouse")
	}
	if !strings.Contains(err.Error(), "SELECT") {
		t.Errorf("unexpected failure: %v", err)
	}
}

// L2: the console's ClickHouse user changes (external.user) and the old user is dropped. The console moves its views to the new user at
// its next start, and the collector's inserts still fill every target. Without the move, the views would name a user that is gone.
func TestViewsFollowTheConsoleUserOnClickHouse(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("AMBIT_TEST_CLICKHOUSE_ADDR is not set")
	}
	ctx := context.Background()
	adminUser, adminPw := os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD")
	boot := OpenAudit(ClickHouse{Addr: addr, User: adminUser, Password: adminPw, Database: "default"})
	const db, oldUser, newUser = "fx14_move", "fx14_old_console", "fx14_new_console"
	cleanup := func() {
		for _, q := range []string{"DROP DATABASE IF EXISTS " + db + " SYNC", "DROP USER IF EXISTS " + oldUser, "DROP USER IF EXISTS " + newUser, "DROP USER IF EXISTS " + CollectorClickHouseUser} {
			_, _ = boot.DB.ExecContext(ctx, q)
		}
	}
	cleanup()
	t.Cleanup(func() { cleanup(); boot.DB.Close() })
	setup := []string{"CREATE DATABASE " + db}
	for _, u := range []string{oldUser, newUser} { // a console user: all rights on its database, and the list of tables
		setup = append(setup, "CREATE USER "+u+" IDENTIFIED WITH sha256_password BY 'pw-"+u+"'", "GRANT ALL ON "+db+".* TO "+u, "GRANT SELECT ON system.tables TO "+u)
	}
	for _, q := range setup {
		if _, err := boot.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	ddl, err := os.ReadFile(os.Getenv("AMBIT_TEST_OTEL_LOGS_DDL"))
	if err != nil {
		t.Fatal(err)
	}
	// the views are made by the old console user, as 0.9.0 does at its first start
	old := OpenAudit(ClickHouse{Addr: addr, User: oldUser, Password: "pw-" + oldUser, Database: db})
	t.Cleanup(func() { old.DB.Close() })
	if _, err := old.DB.ExecContext(ctx, strings.NewReplacer("otel.otel_logs", "otel_logs", "CREATE TABLE otel_logs", "CREATE TABLE IF NOT EXISTS otel_logs").Replace(string(ddl))); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, old.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	if _, err := SecureViews(ctx, old.DB); err != nil {
		t.Fatal(err)
	}
	// the console is moved to another user, and the old user is dropped
	nw := OpenAudit(ClickHouse{Addr: addr, User: newUser, Password: "pw-" + newUser, Database: db})
	t.Cleanup(func() { nw.DB.Close() })
	views, err := ListViews(ctx, nw.DB)
	if err != nil || len(views) < 5 {
		t.Fatalf("views %v, err %v", views, err)
	}
	for _, v := range views {
		if storedDefiner(v.Create) != oldUser {
			t.Fatalf("%s has the definer %q before the move, want %s", v.Name, storedDefiner(v.Create), oldUser)
		}
	}
	if failed, err := SecureViews(ctx, nw.DB); err != nil || len(failed) != 0 {
		t.Fatalf("the new console user could not move the views %v: %v", failed, err)
	}
	views, _ = ListViews(ctx, nw.DB)
	for _, v := range views {
		if storedDefiner(v.Create) != newUser {
			t.Errorf("%s has the definer %q after the move, want %s", v.Name, storedDefiner(v.Create), newUser)
		}
	}
	if _, err := boot.DB.ExecContext(ctx, "DROP USER "+oldUser); err != nil {
		t.Fatal(err)
	}
	for _, q := range collectorUserSQL(db, "pw-collector") {
		if _, err := boot.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	c := OpenAudit(ClickHouse{Addr: addr, User: CollectorClickHouseUser, Password: "pw-collector", Database: db})
	t.Cleanup(func() { c.DB.Close() })
	insertLog(t, c, time.Now().UTC(), llm("user1@example.com", `["eng"]`, "claude-sonnet", "", 1000, 200)) // fails the test when a view cannot run
	var n uint64
	if err := nw.DB.QueryRowContext(ctx, "SELECT count() FROM "+llmTable).Scan(&n); err != nil || n == 0 {
		t.Errorf("%s has %d rows after the collector's insert (err %v)", llmTable, n, err)
	}
}
