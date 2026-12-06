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

// #564 against a real ClickHouse (AMBIT_TEST_CLICKHOUSE_ADDR=host:port, as the other Audit tests): the reason of a refusal, the
// Budget limit of a 429 and the prefix of an invalid key come back in the call, the Refused outcome counts them whatever the
// status, and the reason filter finds them.
func TestAuditRefusalReasonsAgainstClickHouse(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("set AMBIT_TEST_CLICKHOUSE_ADDR=host:port to run the Audit refusal reasons against a ClickHouse")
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
	rows := []rec{
		// 0: an LLM request refused for no access rule (the gateway answered 403)
		{"gen_ai.request.model": "gpt-4o", "jwt.email": "ana@example.com", "http.status": "403", "route": "ambit/llm", "ambit.identity": "jwt", "ambit.refusal": "no-rule"},
		// 1: an MCP tool refused for the agent's scope; the gateway answers a JSON-RPC error inside a 200
		{"mcp.target": "time", "gen_ai.tool.name": "get_current_time", "mcp.method.name": "tools/call", "jwt.email": "ana@example.com", "http.status": "200", "route": "ambit/mcp", "ambit.identity": "key", "ambit.refusal": "agent-scope", "ambit.agent": "bot-x7k2pq", "error": "authorization denied for tool"},
		// 2: a Budget refusal: a 429 that names its limit
		{"gen_ai.request.model": "mock/echo", "jwt.email": "bob@example.com", "http.status": "429", "route": "ambit/llm", "ambit.identity": "jwt", "ambit.limit": "group:dollars:day", "ambit.limit_group": "eng"},
		// 3: a 429 of the provider: a failure, no limit
		{"gen_ai.request.model": "gpt-4o", "jwt.email": "bob@example.com", "http.status": "429", "route": "ambit/llm", "ambit.identity": "jwt", "error": "provider overloaded"},
		// 4: a deleted key: an invalid key with its prefix and no person
		{"http.status": "403", "route": "ambit/mcp", "ambit.identity": "invalid key", "ambit.refusal": "invalid-key", "ambit.key_prefix": "ambit_ab12", "client.address": "10.0.0.7"},
		// 5: an invalid key whose prefix is not in the key history
		{"http.status": "403", "route": "ambit/mcp", "ambit.identity": "invalid key", "ambit.refusal": "invalid-key", "ambit.key_prefix": "ambit_zz99"},
		// 6: served
		{"gen_ai.request.model": "mock/echo", "jwt.email": "ana@example.com", "http.status": "200", "route": "ambit/llm", "ambit.identity": "jwt"},
		// 7: refused for the person's offboarding, on the public front door
		{"gen_ai.request.model": "mock/echo", "jwt.email": "old@example.com", "http.status": "403", "route": "ambit/llm", "ambit.identity": "jwt", "ambit.refusal": "offboarded", "ambit.ingress": "public"},
		// 8: audit-only mode keeps the agent's scope: this call is refused (an MCP error in a 200) although the rules' mark says refuse:tool
		{"mcp.target": "time", "gen_ai.tool.name": "get_current_time", "mcp.method.name": "tools/call", "jwt.email": "ana@example.com", "http.status": "200", "route": "ambit/mcp", "ambit.identity": "key", "ambit.refusal": "agent-scope", "ambit.accessMode": "audit", "ambit.wouldRefuseTool": "refuse:tool", "error": "authorization denied for tool"},
		// 9: audit-only mode, served, and the rules would have refused it: not a refusal
		{"mcp.target": "time", "gen_ai.tool.name": "get_current_time", "mcp.method.name": "tools/call", "jwt.email": "ana@example.com", "http.status": "200", "route": "ambit/mcp", "ambit.identity": "key", "ambit.accessMode": "audit", "ambit.wouldRefuseTool": "refuse:tool"},
		// 10: served just after a rules change: the access log still had the old rules, so the call has a reason but its answer did not fail (S1)
		{"mcp.target": "time", "gen_ai.tool.name": "get_current_time", "mcp.method.name": "tools/call", "jwt.email": "ana@example.com", "http.status": "200", "route": "ambit/mcp", "ambit.identity": "key", "ambit.refusal": "no-rule"},
	}
	for i, r := range rows {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", base.Add(time.Duration(i)*time.Second), map[string]string(r))
	}
	a := &Audit{DB: db, KeyAgents: func(context.Context) (map[string][]DeletedKey, error) {
		// the stop was before the calls of this test (they are an hour ago): the call of row 4 is named
		return map[string][]DeletedKey{"ambit_ab12": {{Agent: "bot-x7k2pq", At: base.Add(-time.Minute)}}}, nil
	}}
	from, to := base.Add(-time.Hour), base.Add(time.Hour)
	which := func(f CallFilter) []int {
		t.Helper()
		calls, err := a.Calls(ctx, "", from, to, 100, f)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		total, err := a.CountCalls(ctx, "", from, to, f)
		if err != nil || int(total) != len(calls) {
			t.Fatalf("%+v: total %d %v, rows %d", f, total, err, len(calls))
		}
		var out []int
		for _, c := range calls {
			out = append(out, int(c.Time.Sub(base)/time.Second))
		}
		return out
	}
	check := func(name string, f CallFilter, want ...int) {
		t.Helper()
		if got := which(f); !slices.Equal(got, want) {
			t.Errorf("%s: rows %v, want %v", name, got, want)
		}
	}
	check("refused: reasons, a Budget 429 and an MCP error in a 200; not a provider 429", CallFilter{Outcome: "refused"}, 8, 7, 5, 4, 2, 1, 0)
	check("failed: the provider's 429 only", CallFilter{Outcome: "failed"}, 3)
	check("allowed: a call served after a rules change has a stale reason and is no refusal", CallFilter{Outcome: "allowed"}, 10, 6)
	check("audit-only mode: only the call that was served is would-refuse", CallFilter{Outcome: "would-refuse"}, 9)
	check("any reason", CallFilter{Refusal: "any"}, 10, 8, 7, 5, 4, 1, 0)
	check("one reason", CallFilter{Refusal: "no-rule"}, 10, 0)
	check("invalid key", CallFilter{Refusal: "invalid-key"}, 5, 4)
	check("a reason nobody had", CallFilter{Refusal: "agent-stopped"})
	check("reason and agent", CallFilter{Refusal: "agent-scope", Agent: "bot-x7k2pq"}, 1)
	check("reason on the public door", CallFilter{Refusal: "offboarded", Ingress: "public"}, 7)

	calls, err := a.Calls(ctx, "", from, to, 100, CallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	a.addKeyAgents(ctx, calls) // the HTTP handler does this after the query
	by := map[int]Call{}
	for _, c := range calls {
		by[int(c.Time.Sub(base)/time.Second)] = c
	}
	if c := by[0]; c.Refusal != "no-rule" || c.Limit != "" {
		t.Errorf("row 0: %+v", c)
	}
	if c := by[2]; c.Limit != "group:dollars:day" || c.LimitGroup != "eng" || c.Refusal != "" {
		t.Errorf("row 2: %+v", c)
	}
	if c := by[4]; c.KeyPrefix != "ambit_ab12" || c.KeyAgent != "bot-x7k2pq" || c.Agent != "" {
		t.Errorf("row 4: the agent is named by the key history, and the verified agent field stays empty: %+v", c)
	}
	if c := by[5]; c.KeyPrefix != "ambit_zz99" || c.KeyAgent != "" {
		t.Errorf("row 5: %+v", c)
	}
}
