package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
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
		0:  llm("mock/echo", "ana@example.com", "200", rec{"ambit.key_id": "aaaaaaaaaaaa", "ambit.identity": "key", "ambit.call_id": "call-0", "ambit.person": "p-aaaaaaaaaaaaaaaaaaaaaaaa", "jwt.sub": "raw-person-subject"}),
		1:  llm("mock/echo", "bob@example.com", "200", rec{"ambit.key_id": "bbbbbbbbbbbb", "ambit.identity": "key", "ambit.person": "p-bbbbbbbbbbbbbbbbbbbbbbbb"}),
		2:  llm("gpt-4o", "ana@example.com", "403", rec{"error": "unauthorized model", "jwt.sub": "raw-no-person-subject"}),
		3:  llm("gpt-4o", "ana@example.com", "502", rec{"error": "upstream failed"}),
		4:  llm("mock/echo", "", "200", rec{"jwt.sub": "svc", "ambit.key_id": "cccccccccccc", "ambit.identity": "service account"}),
		5:  mcp("time", "get_current_time", "tools/call", "ana@example.com", "200", rec{"ambit.key_id": "aaaaaaaaaaaa", "ambit.identity": "key", "ambit.agent": "grok-bot", "ambit.ingress": "public", "ambit.person": "p-aaaaaaaaaaaaaaaaaaaaaaaa"}),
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
		// A name with a backslash and an n in it is a name, not a newline.
		16: llm(`demo\net`, "ana@example.com", "200", nil),
		// Audit-only mode: a 429 the provider answered is a failure, as in enforce mode (#628); a 200 with an error is a failure too.
		17: llm("gpt-4o", "bob@example.com", "429", rec{"error": "provider overloaded", "ambit.accessMode": "audit", "ambit.wouldRefuse": "allow"}),
		18: llm("gpt-4o", "bob@example.com", "200", rec{"error": "stream cut", "ambit.accessMode": "audit", "ambit.wouldRefuse": "allow"}),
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

	check("no email, no filter: every call, not the guard and console records", "", CallFilter{}, 18, 17, 16, 15, 14, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0)
	check("email", "ana@example.com", CallFilter{}, 16, 15, 14, 11, 6, 5, 3, 2, 0)
	check("model", "", CallFilter{Model: "mock/echo"}, 14, 9, 4, 1, 0)
	check("model that was refused by the gateway itself", "", CallFilter{Model: "secret-model"}, 11)
	check("model asked for through a router", "", CallFilter{Model: "auto"}, 14)
	check("a name with a backslash and an n", "", CallFilter{Model: `demo\net`}, 16)
	check("unknown model: empty, not an error", "", CallFilter{Model: "nothing"})
	check("server", "", CallFilter{Server: "github"}, 8, 7)
	check("tool", "", CallFilter{Tool: "get_current_time"}, 6, 5)
	check("server and tool", "", CallFilter{Server: "time", Tool: "create_issue"})
	check("model and email", "ana@example.com", CallFilter{Model: "gpt-4o"}, 15, 3, 2)
	check("key", "", CallFilter{Key: "aaaaaaaaaaaa"}, 5, 0)
	check("person", "", CallFilter{Person: "p-aaaaaaaaaaaaaaaaaaaaaaaa"}, 5, 0)
	check("person of bob", "", CallFilter{Person: "p-bbbbbbbbbbbbbbbbbbbbbbbb"}, 1)
	check("person and email", "ana@example.com", CallFilter{Person: "p-aaaaaaaaaaaaaaaaaaaaaaaa"}, 5, 0)
	check("person and another email", "bob@example.com", CallFilter{Person: "p-aaaaaaaaaaaaaaaaaaaaaaaa"})
	check("unknown key", "", CallFilter{Key: "zzzzzzzzzzzz"})
	check("call ID", "", CallFilter{Call: "call-0"}, 0)
	check("call ID and a filter it does not match", "", CallFilter{Call: "call-0", Model: "gpt-4o"})
	check("unknown call ID: empty, not an error", "", CallFilter{Call: "nothing"})
	check("key and email", "bob@example.com", CallFilter{Key: "aaaaaaaaaaaa"})
	check("agent", "", CallFilter{Agent: "grok-bot"}, 5)
	check("ingress", "", CallFilter{Ingress: "public"}, 5)
	check("service accounts", "", CallFilter{Identity: "service account"}, 4)
	check("outcome refused", "", CallFilter{Outcome: "refused"}, 11, 9, 8, 2)
	check("outcome failed", "", CallFilter{Outcome: "failed"}, 18, 17, 10, 3)
	check("outcome allowed", "", CallFilter{Outcome: "allowed"}, 16, 14, 7, 6, 5, 4, 1, 0)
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
		if total != 17 {
			t.Errorf("offset %d: total %d, want 17", off, total)
		}
		var p []int
		for _, c := range calls {
			p = append(p, int(c.Time.Sub(base)/time.Second))
		}
		pages = append(pages, p)
	}
	if fmt.Sprint(pages) != "[[18 17 16] [15 14 11] [10 9 8] [7 6 5] [4 3 2] [1 0]]" {
		t.Errorf("pages %v", pages)
	}

	// The call ID is in the row; the guard's record of the same call joins without an email in the search.
	calls, _ := a.Calls(ctx, "", from, to, 100, CallFilter{Key: "aaaaaaaaaaaa", Outcome: "allowed", Model: "mock/echo"})
	if len(calls) != 1 || calls[0].CallID != "call-0" || calls[0].Compression == nil {
		t.Errorf("call ID or compression record: %+v", calls)
	}

	// Guard records join a call by its ID and by the caller: one with no email (compressionAudit.caller false) is never tied to
	// the person of the gateway row, in a search with an email or without one.
	t0 := base.Add(100 * time.Second)
	put := func(i int, r rec) {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", t0.Add(time.Duration(i)*time.Second), map[string]string(r))
	}
	put(0, mcp("time", "get_current_time", "tools/call", "ana@example.com", "200", rec{"ambit.call_id": "call-a"}))
	put(1, mcp("time", "get_current_time", "tools/call", "ana@example.com", "200", rec{"ambit.call_id": "call-b"}))
	put(2, rec{"ambit.kind": "compression", "ambit.call_id": "call-a", "jwt.email": "ana@example.com", "ambit.compress.part": "0", "ambit.compress.mode": "shorten", "ambit.compress.type": "logs", "ambit.compress.bytes_in": "900", "ambit.compress.bytes_out": "300"})
	put(3, rec{"ambit.kind": "compression", "ambit.call_id": "call-b", "ambit.compress.part": "0", "ambit.compress.mode": "shorten", "ambit.compress.type": "logs", "ambit.compress.bytes_in": "900", "ambit.compress.bytes_out": "300"})
	put(4, rec{"ambit.kind": "injection", "ambit.call_id": "call-b", "ambit.injection.rule": "chatml-marker", "ambit.injection.mode": "enforce", "ambit.injection.action": "masked"})
	put(5, rec{"ambit.kind": "masking", "ambit.call_id": "call-a", "jwt.email": "ana@example.com", "ambit.masking.count": "3", "ambit.masking.method": "tools/call"})
	put(6, rec{"ambit.kind": "masking", "ambit.call_id": "call-b", "ambit.masking.count": "2", "ambit.masking.method": "tools/call"})
	for _, email := range []string{"", "ana@example.com"} {
		got, err := a.Calls(ctx, email, t0.Add(-time.Second), t0.Add(time.Minute), 10, CallFilter{Tool: "get_current_time"})
		if err != nil || len(got) != 2 {
			t.Fatalf("email %q: %+v %v", email, got, err)
		}
		if b, a2 := got[0], got[1]; b.CallID != "call-b" || b.Compression != nil || b.Injection != nil || a2.CallID != "call-a" || a2.Compression == nil || a2.Compression.BytesIn != 900 {
			t.Errorf("email %q: call-b %+v %+v, call-a %+v", email, b.Compression, b.Injection, a2.Compression)
		}
		// The masking record (G4) joins by call ID and person like the others; one without the caller is never tied to a person.
		if got[0].Masking != nil || got[1].Masking == nil || got[1].Masking.Count != 3 {
			t.Errorf("email %q: masking of call-b %+v, of call-a %+v", email, got[0].Masking, got[1].Masking)
		}
	}

	// The endpoint over the same data: no email, the first and the second page, the total, an unknown model.
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	get := func(q string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/audit?from="+from.Format(time.RFC3339)+"&to="+to.Format(time.RFC3339)+"&"+q, nil))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, p1 := get("limit=1&offset=0")
	_, p2 := get("limit=1&offset=1")
	c1, c2 := p1["calls"].([]any), p2["calls"].([]any)
	if code != 200 || len(c1) != 1 || len(c2) != 1 || c1[0].(map[string]any)["time"] == c2[0].(map[string]any)["time"] || p1["total"] != float64(19) || p1["limited"] != true || p2["offset"] != float64(1) {
		t.Errorf("pages over HTTP: %d %v %v", code, p1, p2)
	}
	if _, none := get("model=nothing"); none["total"] != float64(0) || len(none["calls"].([]any)) != 0 || none["limited"] != false {
		t.Errorf("unknown model over HTTP: %v", none)
	}
	if code, _ := get("key=ambit_" + strings.Repeat("Q", 43)); code != http.StatusBadRequest {
		t.Errorf("a key value over HTTP: %d", code)
	}

	// Refusal records (internal/refusal): sign-in, console, device sign-in and key creation refusals that are not gateway calls.
	// They are never counted as calls (not in the search, its total, or the last use of a key), the Refusals search lists them
	// newest first, and one person's search matches the person in any letter case.
	callsBefore, _ := a.CountCalls(ctx, "", from, to, CallFilter{})
	tr := base.Add(300 * time.Second)
	for i, r := range []rec{
		{"ambit.kind": "refusal", "ambit.refusal.area": "oauth-sign-in", "ambit.refusal": "offboarded", "ambit.actor": "ana@example.com", "ambit.refusal.status": "302"},
		{"ambit.kind": "refusal", "ambit.refusal.area": "oauth-limit", "ambit.refusal": "signin", "ambit.refusal.source": "203.0.113.7", "ambit.refusal.status": "429", "ambit.refusal.suppressed": "12"},
		{"ambit.kind": "refusal", "ambit.refusal.area": "console-api", "ambit.refusal": "not-allowed", "ambit.actor": "bob@example.com", "ambit.actor.role": "viewer",
			"ambit.refusal.route": "PUT /api/access-rules/{name}", "ambit.refusal.status": "403", "ambit.key_id": "aaaaaaaaaaaa", "ambit.agent": "grok-bot"},
		{"ambit.kind": "refusal", "ambit.refusal.area": "oauth-token", "ambit.refusal": "stopped", "ambit.actor": "Ana@Example.com", "ambit.agent": "grok-bot",
			"ambit.grant_id": "g-1", "ambit.refusal.client": "c1", "ambit.refusal.status": "403"},
	} {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", tr.Add(time.Duration(i)*time.Second), map[string]string(r))
	}
	if n, _ := a.CountCalls(ctx, "", from, to, CallFilter{}); n != callsBefore {
		t.Errorf("refusal records are counted as calls: %d, was %d", n, callsBefore)
	}
	if got, _ := a.Calls(ctx, "", from, to, 100, CallFilter{Agent: "grok-bot"}); len(got) != 1 {
		t.Errorf("the agent filter matches %d rows, want 1 (the refusal records of the agent are not calls)", len(got))
	}
	if used, _ := a.KeysLastUsed(ctx, []string{"aaaaaaaaaaaa"}, from); !used["aaaaaaaaaaaa"].Before(tr) {
		t.Errorf("a refusal record counts as the last use of a key: %v", used)
	}
	all, err := a.Refusals(ctx, "", from, to, 100)
	if err != nil || len(all) != 4 || all[0].Reason != "stopped" || all[3].Reason != "offboarded" {
		t.Fatalf("refusals: %+v %v", all, err)
	}
	if r := all[2]; r.Area != "oauth-limit" || r.Source != "203.0.113.7" || r.Status != 429 || r.Suppressed != 12 || r.Actor != "" {
		t.Errorf("the rate limit record: %+v", r)
	}
	if r := all[1]; r.Route != "PUT /api/access-rules/{name}" || r.Role != "viewer" || r.Status != 403 {
		t.Errorf("the console record: %+v", r)
	}
	if r := all[0]; r.Agent != "grok-bot" || r.Grant != "g-1" || r.Client != "c1" {
		t.Errorf("the token record: %+v", r)
	}
	one, err := a.Refusals(ctx, "ANA@example.com", from, to, 100)
	if err != nil || len(one) != 2 {
		t.Errorf("ana's refusals: %+v %v", one, err)
	}
	if lim, _ := a.Refusals(ctx, "", from, to, 2); len(lim) != 2 {
		t.Errorf("limit: %d rows", len(lim))
	}
	if code, out := get("refusals=true"); code != 200 || len(out["refusals"].([]any)) != 4 || out["limited"] != false {
		t.Errorf("refusals over HTTP: %d %v", code, out)
	}
	if code, out := get("refusals=true&email=bob%40example.com"); code != 200 || len(out["refusals"].([]any)) != 1 {
		t.Errorf("bob's refusals over HTTP: %d %v", code, out)
	}
	if code, _ := get("refusals=true&model=x"); code != http.StatusBadRequest {
		t.Errorf("refusals with a filter: %d", code)
	}
	if code, _ := get("refusals=true&approvals=true"); code != http.StatusBadRequest {
		t.Errorf("refusals and approvals: %d", code)
	}

	// The presses of the console test buttons (#577): a press with a key, a press that was refused before any key, and a record
	// of another kind that must not be listed.
	for i, r := range []rec{
		{"ambit.kind": "console-test", "ambit.actor": "ana@example.com", "ambit.actor.role": "viewer", "ambit.test.object": "server/crm", "ambit.test.action": "call",
			"ambit.test.tool": "read", "ambit.test.outcome": "answered", "ambit.test.key_id": "kkkkkkkkkkkk", "ambit.test.key_deleted": "true"},
		{"ambit.kind": "console-test", "ambit.actor": "bob@example.com", "ambit.actor.role": "viewer", "ambit.test.object": "model/gpt", "ambit.test.action": "call",
			"ambit.test.outcome": "console-refused", "ambit.test.reason": "limit", "ambit.refusal.suppressed": "3"},
		{"ambit.kind": "refusal", "ambit.refusal.area": "key-create", "ambit.refusal": "limit", "ambit.actor": "ana@example.com"},
	} {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", tr.Add(time.Duration(10+i)*time.Second), map[string]string(r))
	}
	presses, err := a.TestPresses(ctx, "", from, to, 100)
	if err != nil || len(presses) != 2 || presses[0].Actor != "bob@example.com" || presses[1].Actor != "ana@example.com" {
		t.Fatalf("test presses: %+v %v", presses, err)
	}
	if p := presses[1]; p.Object != "server/crm" || p.Tool != "read" || p.Outcome != "answered" || p.KeyID != "kkkkkkkkkkkk" || p.KeyDeleted != "true" {
		t.Errorf("the press with a key: %+v", p)
	}
	if p := presses[0]; p.Outcome != "console-refused" || p.Reason != "limit" || p.KeyID != "" || p.Suppressed != 3 {
		t.Errorf("the press refused before a key: %+v", p)
	}
	if one, _ := a.TestPresses(ctx, "ANA@example.com", from, to, 100); len(one) != 1 {
		t.Errorf("ana's presses: %+v", one)
	}
	if code, out := get("tests=true"); code != 200 || len(out["tests"].([]any)) != 2 || out["limited"] != false {
		t.Errorf("test presses over HTTP: %d %v", code, out)
	}
	if n, _ := a.CountCalls(ctx, "", from, to, CallFilter{}); n != callsBefore {
		t.Errorf("test presses are counted as calls: %d, was %d", n, callsBefore)
	}

	// Guard refusals (#565, G3): ambit-guard denies with status 200 and the error "mcp: mcpGuardrails rejected: <reason>" (measured on
	// agentgateway v1.7.0). That is a refusal by policy. A result the guard withheld has only mcp.error.code: a failed call, and
	// the reason is in the guard's withheld record. Tool "guard_echo" keeps these rows out of the other checks.
	g0 := base.Add(200 * time.Second)
	putG := func(i int, r rec) {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", g0.Add(time.Duration(i)*time.Second), map[string]string(r))
	}
	putG(0, mcp("everything", "guard_echo", "tools/call", "ana@example.com", "200", rec{"error": "mcp: mcpGuardrails rejected: rule args-echo: argument message must not contain secret"}))
	putG(1, mcp("everything", "guard_echo", "tools/call", "ana@example.com", "200", rec{"mcp.error.code": "-32603", "ambit.call_id": "call-w"}))
	putG(2, mcp("everything", "guard_echo", "tools/call", "ana@example.com", "200", rec{"ambit.call_id": "call-ok"}))
	putG(3, rec{"ambit.kind": "withheld", "ambit.call_id": "call-w", "jwt.email": "ana@example.com", "ambit.withheld.reason": "masking-failed", "ambit.withheld.method": "tools/call"})
	putG(4, rec{"ambit.kind": "withheld", "ambit.call_id": "call-ok", "ambit.withheld.reason": "keys-collide"}) // no caller: never tied to a person
	// A result that the injection check refused: the guard answers PERMISSION_DENIED, agentgateway logs the code -32001 and no text.
	putG(5, mcp("everything", "guard_echo", "tools/call", "ana@example.com", "200", rec{"mcp.error.code": "-32001", "ambit.call_id": "call-i"}))
	putG(6, rec{"ambit.kind": "withheld", "ambit.call_id": "call-i", "jwt.email": "ana@example.com", "ambit.withheld.reason": "injection-rejected", "ambit.withheld.method": "tools/call"})
	// Words of the guard's text in a tool name or a provider's error do not make a failure look like a refusal.
	putG(7, mcp("everything", "guard_echo", "tools/call", "ana@example.com", "200", rec{"error": "upstream said: mcpGuardrails rejected: not the guard"}))
	gt0 := g0.Add(-time.Second)
	gwhich := func(outcome string) []Call {
		t.Helper()
		got, err := a.Calls(ctx, "", gt0, gt0.Add(time.Minute), 10, CallFilter{Tool: "guard_echo", Outcome: outcome})
		n, cerr := a.CountCalls(ctx, "", gt0, gt0.Add(time.Minute), CallFilter{Tool: "guard_echo", Outcome: outcome})
		if err != nil || cerr != nil || int(n) != len(got) {
			t.Fatalf("outcome %q: %v %v total %d rows %d", outcome, err, cerr, n, len(got))
		}
		return got
	}
	if got := gwhich("refused"); len(got) != 2 || !strings.Contains(got[1].Error, "mcpGuardrails rejected: rule args-echo") ||
		got[0].CallID != "call-i" || got[0].Error != "MCP error -32001" || got[0].Withheld == nil || got[0].Withheld.Reason != "injection-rejected" {
		t.Errorf("guard refusals are not refused by policy (the newest call first): %+v", got)
	}
	if got := gwhich("failed"); len(got) != 2 || got[0].Error != "upstream said: mcpGuardrails rejected: not the guard" || got[1].CallID != "call-w" || got[1].Error != "MCP error -32603" || got[1].Withheld == nil || got[1].Withheld.Reason != "masking-failed" {
		t.Errorf("withheld result is not a failed call with its reason: %+v", got)
	}
	if got := gwhich("allowed"); len(got) != 1 || got[0].CallID != "call-ok" || got[0].Withheld != nil {
		t.Errorf("the allowed call or a withheld record without a caller: %+v", got)
	}

	// guard=any (#529): a guard acted (reject, audit, mask); "allow", an empty list and no record did not. The field is JSON, so a
	// value written with unicode escapes counts the same as plain text. Tool "pg_echo" keeps these rows out of the other checks.
	p0 := base.Add(300 * time.Second)
	for i, pg := range []string{`["request:regex:reject"]`, `["request:regex:allow","response:pii:mask"]`, `["request:regex:\u0072eject"]`, `["request:regex:allow"]`, `[]`, "", `["request:regex:audit"]`, `["reject"]`} {
		r := mcp("everything", "pg_echo", "tools/call", "ana@example.com", "200", nil)
		if pg != "" {
			r["ambit.promptGuard"] = pg
		}
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", p0.Add(time.Duration(i)*time.Second), map[string]string(r))
	}
	pt0 := p0.Add(-time.Second)
	any, err := a.Calls(ctx, "", pt0, pt0.Add(time.Minute), 10, CallFilter{Tool: "pg_echo", Guard: "any"})
	n, cerr := a.CountCalls(ctx, "", pt0, pt0.Add(time.Minute), CallFilter{Tool: "pg_echo", Guard: "any"})
	if err != nil || cerr != nil || int(n) != len(any) {
		t.Fatalf("guard=any: %v %v total %d rows %d", err, cerr, n, len(any))
	}
	var gotAny []int
	for _, c := range any {
		gotAny = append(gotAny, int(c.Time.Sub(p0)/time.Second))
	}
	if want := []int{6, 2, 1, 0}; !slices.Equal(gotAny, want) {
		t.Errorf("guard=any rows %v, want %v (a unicode-escaped value counts; allow, an empty list, no record and an entry without phase and guard do not)", gotAny, want)
	}

	// ingress=private (#545). Tool "ingress_private" keeps these rows out of the other checks. The private path logs no entrance
	// (docs/audit.md), so ingress=private must find an empty one as well as the word.
	h0 := base.Add(300 * time.Second)
	putH := func(i int, r rec) {
		exec(db, "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES (?, ?)", h0.Add(time.Duration(i)*time.Second), map[string]string(r))
	}
	putH(0, mcp("everything", "ingress_private", "tools/call", "ana@example.com", "200", rec{"ambit.ingress": ""}))
	putH(1, mcp("everything", "ingress_private", "tools/call", "ana@example.com", "200", rec{"ambit.ingress": "private"}))
	putH(2, mcp("everything", "ingress_private", "tools/call", "ana@example.com", "200", rec{"ambit.ingress": "public"}))
	ht0 := h0.Add(-time.Second)
	hcalls := func(f CallFilter) []int {
		t.Helper()
		f.Tool = "ingress_private"
		got, err := a.Calls(ctx, "", ht0, ht0.Add(time.Minute), 10, f)
		n, cerr := a.CountCalls(ctx, "", ht0, ht0.Add(time.Minute), f)
		if err != nil || cerr != nil || int(n) != len(got) {
			t.Fatalf("%+v: %v %v total %d rows %d", f, err, cerr, n, len(got))
		}
		var at []int
		for _, c := range got {
			at = append(at, int(c.Time.Sub(h0)/time.Second))
		}
		return at
	}
	for name, c := range map[string]struct {
		f    CallFilter
		want string
	}{
		"ingress=private: an empty entrance and the word": {CallFilter{Ingress: "private"}, "[1 0]"},
		"ingress=public": {CallFilter{Ingress: "public"}, "[2]"},
	} {
		if got := fmt.Sprint(hcalls(c.f)); got != c.want {
			t.Errorf("%s: calls %s, want %s", name, got, c.want)
		}
	}

	// U14: Calls masks the raw subject when the call carries a person; a call without a person keeps its subject.
	allCalls, err := a.Calls(ctx, "", from, to, 100, CallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	sawPerson, sawOther := false, false
	for _, c := range allCalls {
		if c.Person != "" && c.Subject != "" {
			t.Errorf("a call with person %s still has its raw subject %q", c.Person, c.Subject)
		}
		if c.Time.Equal(base) {
			sawPerson = true
			if c.Person != "p-aaaaaaaaaaaaaaaaaaaaaaaa" || c.Subject != "" {
				t.Errorf("person call: person %q subject %q, want the person and an empty subject", c.Person, c.Subject)
			}
		}
		if c.Time.Equal(base.Add(2 * time.Second)) {
			sawOther = true
			if c.Person != "" || c.Subject != "raw-no-person-subject" {
				t.Errorf("call without a person: person %q subject %q, want no person and its subject", c.Person, c.Subject)
			}
		}
	}
	if !sawPerson || !sawOther {
		t.Fatalf("the expected rows were not returned: person %v other %v", sawPerson, sawOther)
	}
}
