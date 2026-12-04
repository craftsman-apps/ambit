package console

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The Audit search filters, the total and the paging, run against a real ClickHouse: set AMBIT_TEST_CLICKHOUSE_ADDR to the
// HTTP address of one (host:port). The test makes its own database and drops it.
func TestAuditFiltersAgainstClickHouse(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("set AMBIT_TEST_CLICKHOUSE_ADDR=host:port to run the Audit filters against a ClickHouse")
	}
	ctx := context.Background()
	dbName := fmt.Sprintf("ambit_test_%d", time.Now().UnixNano())
	admin := clickhouse.OpenDB(&clickhouse.Options{Protocol: clickhouse.HTTP, Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default"}})
	exec := func(db *sql.DB, q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(admin, "CREATE DATABASE "+dbName)
	defer admin.ExecContext(ctx, "DROP DATABASE "+dbName)
	db := clickhouse.OpenDB(&clickhouse.Options{Protocol: clickhouse.HTTP, Addr: []string{addr}, Auth: clickhouse.Auth{Database: dbName, Username: "default"}})
	exec(db, "CREATE TABLE otel_logs (Timestamp DateTime64(9), LogAttributes Map(String, String)) ENGINE = MergeTree ORDER BY Timestamp")

	base := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	type rec map[string]string
	llm := func(model, email, status string, extra rec) rec {
		m := rec{"gen_ai.request.model": model, "jwt.email": email, "http.status": status, "route": "ambit/llm", "ambit.ingress": "private", "ambit.identity": "jwt"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	mcp := func(server, tool, method, email, status string, extra rec) rec {
		m := rec{"mcp.target": server, "gen_ai.tool.name": tool, "mcp.method.name": method, "jwt.email": email, "http.status": status, "route": "ambit/mcp", "ambit.ingress": "private", "ambit.identity": "jwt"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// Oldest first: row i is i seconds after base. Names say what each one is for.
	rows := []rec{
		0:  llm("mock/echo", "ana@example.com", "200", rec{"ambit.key_id": "aaaaaaaaaaaa", "ambit.identity": "key", "ambit.call_id": "call-0"}),
		1:  llm("mock/echo", "bob@example.com", "200", rec{"ambit.key_id": "bbbbbbbbbbbb", "ambit.identity": "key"}),
		2:  llm("gpt-4o", "ana@example.com", "403", rec{"error": "unauthorized model"}),
		3:  llm("gpt-4o", "ana@example.com", "502", rec{"error": "upstream failed"}),
		4:  llm("mock/echo", "", "200", rec{"jwt.sub": "svc", "ambit.key_id": "cccccccccccc", "ambit.identity": "service account"}),
		5:  mcp("time", "get_current_time", "tools/call", "ana@example.com", "200", rec{"ambit.key_id": "aaaaaaaaaaaa", "ambit.identity": "key", "ambit.agent": "grok-bot", "ambit.ingress": "public"}),
		6:  mcp("time", "get_current_time", "tools/list", "ana@example.com", "200", nil),
		7:  mcp("github", "create_issue", "tools/call", "bob@example.com", "200", nil),
		8:  mcp("github", "create_issue", "tools/call", "bob@example.com", "200", rec{"error": "authorization denied for tool create_issue"}),
		9:  llm("mock/echo", "bob@example.com", "429", rec{"error": "rate limit exceeded"}),
		10: llm("gpt-4o", "bob@example.com", "429", rec{"error": "provider overloaded"}),
		// A model the gateway refused itself has no request model; the name asked for is agw.ai.original_model.
		11: {"agw.ai.original_model": "secret-model", "jwt.email": "ana@example.com", "http.status": "403", "route": "ambit/llm", "error": "model not allowed"},
		// Not calls: a guard record and a console record.
		12: {"ambit.kind": "compression", "ambit.call_id": "call-0", "jwt.email": "ana@example.com"},
		13: {"ambit.kind": "console", "jwt.email": "ana@example.com"},
		// Routed: the client asked for "auto", the gateway answered with mock/echo.
		14: llm("mock/echo", "ana@example.com", "200", rec{"ambit.router": "auto"}),
		// Audit-only mode: served, and the rules would have refused it.
		15: llm("gpt-4o", "ana@example.com", "200", rec{"ambit.accessMode": "audit", "ambit.wouldRefuse": "refuse:model"}),
	}
	for i, r := range rows {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", base.Add(time.Duration(i)*time.Second), map[string]string(r))
	}

	a := &Audit{DB: db}
	from, to := base.Add(-time.Hour), base.Add(time.Hour)
	// which lists the rows (by index, newest first) a search returns, and checks the total against the same filter.
	which := func(email string, f CallFilter) []int {
		t.Helper()
		calls, err := a.Calls(ctx, email, from, to, 100, f)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		total, err := a.CountCalls(ctx, email, from, to, f)
		if err != nil || int(total) != len(calls) {
			t.Fatalf("%+v: total %d %v, rows %d", f, total, err, len(calls))
		}
		var out []int
		for _, c := range calls {
			out = append(out, int(c.Time.Sub(base)/time.Second))
		}
		return out
	}
	check := func(name, email string, f CallFilter, want ...int) {
		t.Helper()
		if got := which(email, f); !slices.Equal(got, want) {
			t.Errorf("%s: rows %v, want %v", name, got, want)
		}
	}

	check("no email, no filter: every call, not the guard and console records", "", CallFilter{}, 15, 14, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0)
	check("email", "ana@example.com", CallFilter{}, 15, 14, 11, 6, 5, 3, 2, 0)
	check("model", "", CallFilter{Model: "mock/echo"}, 14, 9, 4, 1, 0)
	check("model that was refused by the gateway itself", "", CallFilter{Model: "secret-model"}, 11)
	check("model asked for through a router", "", CallFilter{Model: "auto"}, 14)
	check("unknown model: empty, not an error", "", CallFilter{Model: "nothing"})
	check("server", "", CallFilter{Server: "github"}, 8, 7)
	check("tool", "", CallFilter{Tool: "get_current_time"}, 6, 5)
	check("server and tool", "", CallFilter{Server: "time", Tool: "create_issue"})
	check("model and email", "ana@example.com", CallFilter{Model: "gpt-4o"}, 15, 3, 2)
	check("key", "", CallFilter{Key: "aaaaaaaaaaaa"}, 5, 0)
	check("unknown key", "", CallFilter{Key: "zzzzzzzzzzzz"})
	check("key and email", "bob@example.com", CallFilter{Key: "aaaaaaaaaaaa"})
	check("agent", "", CallFilter{Agent: "grok-bot"}, 5)
	check("ingress", "", CallFilter{Ingress: "public"}, 5)
	check("service accounts", "", CallFilter{Identity: "service account"}, 4)
	check("outcome refused", "", CallFilter{Outcome: "refused"}, 11, 9, 8, 2)
	check("outcome failed", "", CallFilter{Outcome: "failed"}, 10, 3)
	check("outcome allowed", "", CallFilter{Outcome: "allowed"}, 15, 14, 7, 6, 5, 4, 1, 0)
	check("outcome would-refuse", "", CallFilter{Outcome: "would-refuse"}, 15)
	check("outcome and server", "", CallFilter{Outcome: "refused", Server: "github"}, 8)
	check("calls only: no tools/list", "", CallFilter{Server: "time", CallsOnly: true}, 5)

	// Paging: pages of 3 newest first; the total is the same on every page.
	var pages [][]int
	for off := 0; ; off += 3 {
		f := CallFilter{Offset: off}
		calls, err := a.Calls(ctx, "", from, to, 3, f)
		if err != nil {
			t.Fatal(err)
		}
		if len(calls) == 0 {
			break
		}
		total, _ := a.CountCalls(ctx, "", from, to, f)
		if total != 14 {
			t.Errorf("offset %d: total %d, want 14", off, total)
		}
		var p []int
		for _, c := range calls {
			p = append(p, int(c.Time.Sub(base)/time.Second))
		}
		pages = append(pages, p)
	}
	if fmt.Sprint(pages) != "[[15 14 11] [10 9 8] [7 6 5] [4 3 2] [1 0]]" {
		t.Errorf("pages %v", pages)
	}

	// The call ID is in the row; the guard's record of the same call joins without an email in the search.
	calls, _ := a.Calls(ctx, "", from, to, 100, CallFilter{Key: "aaaaaaaaaaaa", Outcome: "allowed", Model: "mock/echo"})
	if len(calls) != 1 || calls[0].CallID != "call-0" || calls[0].Compression == nil {
		t.Errorf("call ID or compression record: %+v", calls)
	}
}
