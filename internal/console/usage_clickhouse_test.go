package console

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// The usage summary on a real ClickHouse (see savings_clickhouse_test.go for how to run these): the view fills the table,
// and for any filter the Usage counts equal the Audit counts for the same period and filter (#494).

type rec = map[string]string

func with(m rec, extra rec) rec {
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func gwLLM(model, email, status string, extra rec) rec {
	return with(rec{"gen_ai.request.model": model, "jwt.email": email, "http.status": status, "route": "ambit/llm", "ambit.identity": "jwt",
		"jwt.groups": `["eng"]`, "protocol": "llm"}, extra)
}

func gwMCP(server, tool, method, email, status string, extra rec) rec {
	return with(rec{"mcp.target": server, "gen_ai.tool.name": tool, "mcp.method.name": method, "jwt.email": email, "http.status": status,
		"route": "ambit/mcp", "ambit.identity": "jwt", "jwt.groups": `["eng"]`, "protocol": "mcp"}, extra)
}

// usageSeed writes the records the tests read. Row comments say what each one is for.
func usageSeed(t *testing.T, a *Audit) (from, to time.Time) {
	t.Helper()
	d1, d2 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	put := func(ts time.Time, m rec) { insertLog(t, a, ts, m) }
	// Day 1.
	put(d1, gwLLM("mock/echo", "ana@example.com", "200", rec{"jwt.sub": "sub-ana", "ambit.key_id": "aaaaaaaaaaaa", "ambit.identity": "key", "gen_ai.usage.input_tokens": "1000",
		"gen_ai.usage.output_tokens": "100", "gen_ai.usage.cache_read.input_tokens": "400", "gen_ai.usage.cache_creation.input_tokens": "200", "duration": "250ms", "ambit.ingress": "private", "ambit.platform_declared": "claude-code"}))
	put(d1.Add(time.Second), gwLLM("gpt-4o", "ana@example.com", "403", rec{"jwt.sub": "sub-ana", "error": "unauthorized model", "duration": "3ms", "ambit.ingress": "private"}))
	put(d1.Add(2*time.Second), gwLLM("gpt-4o", "ana@example.com", "502", rec{"error": "upstream failed", "duration": "12000ms"}))
	put(d1.Add(3*time.Second), gwLLM("mock/echo", "bob@example.com", "200", rec{"ambit.router": "auto", "gen_ai.usage.input_tokens": "2000", "gen_ai.usage.output_tokens": "50",
		"jwt.groups": `["eng","ml"]`, "duration": "900ms"}))
	// The gateway refused a model itself: no email, only the token's subject (as the Audit filter knows).
	put(d1.Add(4*time.Second), rec{"agw.ai.original_model": "secret-model", "jwt.sub": "sub-ana", "http.status": "403", "route": "ambit/llm", "error": "model not allowed", "jwt.groups": `["eng"]`})
	// A service account's call, no groups.
	put(d1.Add(5*time.Second), rec{"gen_ai.request.model": "mock/echo", "jwt.sub": "svc", "ambit.key_id": "cccccccccccc", "ambit.identity": "service account", "http.status": "200",
		"route": "ambit/llm", "gen_ai.usage.input_tokens": "10", "gen_ai.usage.output_tokens": "1", "jwt.groups": "[]"})
	// Day 2.
	put(d2, gwMCP("github", "create_issue", "tools/call", "bob@example.com", "200", rec{"ambit.agent": "grok-bot", "ambit.ingress": "public", "duration": "80ms", "ambit.platform_declared": "opencode"}))
	put(d2.Add(time.Second), gwMCP("github", "create_issue", "tools/call", "bob@example.com", "200", rec{"error": "authorization denied for tool create_issue"}))
	put(d2.Add(2*time.Second), gwMCP("time", "get_current_time", "tools/list", "ana@example.com", "200", nil)) // a protocol message: not counted
	put(d2.Add(3*time.Second), gwMCP("time", "get_current_time", "tools/call", "ana@example.com", "429", rec{"error": "rate limit exceeded"}))
	put(d2.Add(4*time.Second), rec{"url.path": "/v1/models", "route": "ambit-system/ambit-llm", "http.status": "200", "jwt.email": "ana@example.com", "jwt.groups": `["eng"]`})
	put(d2.Add(5*time.Second), rec{"ambit.kind": "compression", "jwt.email": "ana@example.com", "mcp.target": "github", "jwt.groups": `["eng"]`}) // a guard record: not a call
	// Audit-only mode: would be refused, allowed, and a served call with another mark.
	put(d2.Add(6*time.Second), gwLLM("gpt-4o", "ana@example.com", "200", rec{"ambit.accessMode": "audit", "ambit.wouldRefuse": "refuse:model", "gen_ai.usage.input_tokens": "500", "gen_ai.usage.output_tokens": "5"}))
	put(d2.Add(7*time.Second), gwLLM("mock/echo", "ana@example.com", "200", rec{"ambit.accessMode": "audit", "ambit.wouldRefuse": "allow"}))
	put(d2.Add(8*time.Second), gwLLM("mock/echo", "ana@example.com", "200", rec{"ambit.accessMode": "audit", "ambit.wouldRefuse": "other-model"}))
	// A wrong key: no person.
	put(d2.Add(10*time.Second), gwLLM("mock/echo", "bob@example.com", "200", rec{"jwt.groups": `["ml","ml"]`})) // a group listed twice counts once
	put(d2.Add(9*time.Second), rec{"ambit.identity": "invalid key", "http.status": "401", "route": "ambit/llm", "url.path": "/v1/chat/completions", "error": "invalid key"})
	return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
}

var usagePrices = map[string]v1.ModelPrice{"mock/echo": {InputPerMillionTokens: "1", OutputPerMillionTokens: "2", CacheWriteInputPerMillionTokens: "3"}}

func usageMux(a *Audit) *http.ServeMux {
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "admin@example.com", Role: RoleAdmin})
		}
	})
	return mux
}

func usageGet(t *testing.T, mux *http.ServeMux, path string) (int, map[string]any, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Body.String()
}

func TestUsageSummaryOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "usage_summary")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 400); err != nil { // again: nothing breaks, and the new retention applies
		t.Fatal(err)
	}
	var ddl string
	if err := a.DB.QueryRowContext(ctx, "SELECT create_table_query FROM system.tables WHERE database = currentDatabase() AND name = '"+callsTable+"'").Scan(&ddl); err != nil || !strings.Contains(ddl, "toIntervalDay(400)") {
		t.Fatalf("TTL of the usage table: %v %s", err, ddl)
	}
	from, to := usageSeed(t, a)
	a.Prices = func(context.Context) map[string]v1.ModelPrice { return usagePrices }
	day1, day2 := "2026-11-30", "2026-12-01"

	// The same answer before and after the parts are merged (a SummingMergeTree adds rows of the same key later).
	totals := func() UsageFigures {
		rows, err := a.UsageRows(ctx, from, to.AddDate(0, 0, -1), UsageFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return aggregateUsageRows(rows, day1, day2, usagePrices).Totals
	}
	before := totals()
	if _, err := a.DB.ExecContext(ctx, "OPTIMIZE TABLE "+callsTable+" FINAL"); err != nil {
		t.Fatal(err)
	}
	if after := totals(); !reflect.DeepEqual(after, before) {
		t.Errorf("merge changed the totals:\n%+v\n%+v", before, after)
	}
	// 15 gateway records are calls: the protocol message and the guard record are not.
	if before.Requests != 15 || before.Refused != 5 || before.Failed != 1 || before.WouldRefuse != 1 {
		t.Errorf("totals %+v", before)
	}
	// Tokens, cached tokens (a built-in attribute of agentgateway) and time are summed; gpt-4o has no price.
	if before.InputTokens != 3510 || before.OutputTokens != 156 || before.CachedInputTokens != 400 || before.DurationMs != 250+3+12000+900+80 {
		t.Errorf("sums %+v", before)
	}
	if before.UnpricedTokens != 505 || before.Cost == nil || fmt.Sprintf("%.6f", *before.Cost) != "0.003712" { // (2810*1 + 200*3 + 151*2)/1e6
		t.Errorf("cost %+v", before)
	}
	var l100, l500, l2000, l10000 uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT sum(lat_le_100), sum(lat_le_500), sum(lat_le_2000), sum(lat_le_10000) FROM "+callsTable).Scan(&l100, &l500, &l2000, &l10000); err != nil {
		t.Fatal(err)
	}
	if l100 != 12 || l500 != 13 || l2000 != 14 || l10000 != 14 { // 12000 ms is in no bucket; calls with no duration count as 0 ms
		t.Errorf("latency buckets %d %d %d %d", l100, l500, l2000, l10000)
	}

	// Equality with Audit: for every filter, the Usage counts are the Audit counts for the same period and filter.
	filters := []UsageFilter{{}, {Email: "ana@example.com"}, {Email: "bob@example.com"}, {Email: "nobody@example.com"}, {Model: "mock/echo"}, {Model: "auto"}, {Model: "gpt-4o"},
		{Model: "secret-model"}, {Server: "github"}, {Server: "time"}, {Tool: "create_issue"}, {Key: "aaaaaaaaaaaa"}, {Key: "cccccccccccc"}, {Agent: "grok-bot"},
		{Ingress: "public"}, {Ingress: "private"}, {Outcome: "allowed"}, {Outcome: "refused"}, {Outcome: "failed"}, {Outcome: "would-refuse"},
		{Email: "ana@example.com", Outcome: "refused"}, {Email: "ana@example.com", Model: "gpt-4o"}, {Server: "github", Outcome: "failed"}, {Model: "mock/echo", Ingress: "private", Key: "aaaaaaaaaaaa"},
		{Identity: "key"}, {Identity: "service-account"}, {Identity: "jwt"}, {Platform: "claude-code"}, {Platform: "opencode"}, {Platform: "nobody"},
		{Identity: "jwt", Platform: "opencode"}, {Identity: "key", Platform: "opencode"}, {Identity: "service-account", Email: "ana@example.com"}}
	for _, f := range filters {
		rows, err := a.UsageRows(ctx, from, to.AddDate(0, 0, -1), f)
		if err != nil {
			t.Fatal(err)
		}
		got := aggregateUsageRows(rows, day1, day2, nil).Totals
		cf := CallFilter{Agent: f.Agent, Ingress: f.Ingress, Model: f.Model, Server: f.Server, Tool: f.Tool, Key: f.Key, Identity: identities[f.Identity], Platform: f.Platform, CallsOnly: true}
		count := func(outcome string) uint64 {
			c := cf
			c.Outcome = outcome
			n, err := a.CountCalls(ctx, f.Email, from, to, c)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		if f.Outcome != "" { // an outcome filter narrows both sides the same way
			if want := count(f.Outcome); got.Requests != want {
				t.Errorf("filter %s: Usage %d requests, Audit %d", f.text(), got.Requests, want)
			}
			continue
		}
		if want := count(""); got.Requests != want {
			t.Errorf("filter %s: Usage %d requests, Audit %d", f.text(), got.Requests, want)
		}
		if want := count("refused"); got.Refused != want {
			t.Errorf("filter %s: Usage %d refused, Audit %d", f.text(), got.Refused, want)
		}
		if want := count("failed"); got.Failed != want {
			t.Errorf("filter %s: Usage %d failed, Audit %d", f.text(), got.Failed, want)
		}
		if want := count("would-refuse"); got.WouldRefuse != want {
			t.Errorf("filter %s: Usage %d would-refuse, Audit %d", f.text(), got.WouldRefuse, want)
		}
	}
	// The refusal logged without an email (only the subject) is found by the person's email, as in Audit.
	rows, _ := a.UsageRows(ctx, from, to.AddDate(0, 0, -1), UsageFilter{Email: "ana@example.com", Model: "secret-model"})
	if n := aggregateUsageRows(rows, day1, day2, nil).Totals.Refused; n != 1 {
		t.Errorf("the refusal that has only a subject: %d, want 1", n)
	}

	mux := usageMux(a)
	base := "from=" + day1 + "&to=2026-12-02"

	// The summary: totals, the daily series split by kind (the Overview of #507), the stack by model, counted since.
	code, sum, body := usageGet(t, mux, "/api/usage/summary?"+base+"&compare=true")
	if code != 200 || sum["summary"] != true || sum["countedSince"] != day1 || sum["days"] != float64(2) {
		t.Fatalf("summary: %d %s", code, body)
	}
	tot := sum["totals"].(map[string]any)
	if tot["requests"] != float64(15) || tot["refused"] != float64(5) || tot["cachedInputTokens"] != float64(400) || tot["unpricedTokens"] != float64(505) {
		t.Errorf("totals %v", tot)
	}
	kinds := map[string]float64{}
	for _, d := range sum["daily"].([]any) {
		m := d.(map[string]any)
		kinds[m["day"].(string)+" "+m["kind"].(string)] += m["requests"].(float64)
	}
	if fmt.Sprint(kinds) != "map[2026-11-30 llm:6 2026-12-01 llm:5 2026-12-01 mcp:3 2026-12-01 other:1]" {
		t.Errorf("daily by kind %v", kinds)
	}
	if len(sum["models"].([]any)) == 0 || fmt.Sprint(sum["unpricedModels"]) != "[gpt-4o]" {
		t.Errorf("models %v unpriced %v", sum["models"], sum["unpricedModels"])
	}
	if prev := sum["previous"].(map[string]any); prev["from"] != "2026-11-28T00:00:00Z" || prev["totals"].(map[string]any)["requests"] != float64(0) {
		t.Errorf("previous %v", prev)
	}
	// compare=true with a period that has a previous period holding calls: the previous totals are the previous days'.
	_, sum2, _ := usageGet(t, mux, "/api/usage/summary?from=2026-12-01&to=2026-12-02&compare=true")
	if p := sum2["previous"].(map[string]any)["totals"].(map[string]any); p["requests"] != float64(6) || sum2["totals"].(map[string]any)["requests"] != float64(9) {
		t.Errorf("1 day against the day before: %v / %v", sum2["totals"], p)
	}

	// The breakdowns.
	by := func(dim, extra string) (rows []map[string]any, names float64) {
		code, out, body := usageGet(t, mux, "/api/usage/breakdown?by="+dim+"&"+base+extra)
		if code != 200 {
			t.Fatalf("by=%s: %d %s", dim, code, body)
		}
		for _, r := range out["rows"].([]any) {
			rows = append(rows, r.(map[string]any))
		}
		return rows, out["names"].(float64)
	}
	rowsModel, n := by("model", "")
	if n != 3 || rowsModel[0]["name"] != "mock/echo" || rowsModel[0]["requests"] != float64(6) || rowsModel[0]["priced"] != true || rowsModel[0]["cost"] == nil {
		t.Errorf("by model: %d %v", int(n), rowsModel)
	}
	if un := rowsModel[1]; un["name"] != "gpt-4o" || un["requests"] != float64(3) || un["priced"] != false || un["cost"] != nil || un["unpricedTokens"] != float64(505) {
		t.Errorf("a model without a price has no cost, never 0: %v", un)
	}
	top1, n := by("person", "&top=1")
	if len(top1) != 2 || n != 5 || top1[0]["name"] != "ana@example.com" || top1[1]["other"] != true {
		t.Errorf("top 1 person and Other: %v", top1)
	}
	var sumReq float64
	for _, r := range top1 {
		sumReq += r["requests"].(float64)
	}
	if sumReq != 15 {
		t.Errorf("top and Other add up to %v, want 15", sumReq)
	}
	if rows, _ := by("tool", ""); len(rows) != 2 || rows[0]["name"] != "create_issue" || rows[0]["server"] != "github" || rows[0]["requests"] != float64(2) {
		t.Errorf("by tool: %v", rows)
	}
	if rows, _ := by("server", ""); len(rows) != 2 {
		t.Errorf("by server: %v", rows)
	}
	if rows, _ := by("key", ""); len(rows) != 2 || rows[0]["name"] == "" {
		t.Errorf("by key: %v", rows)
	}
	if rows, _ := by("agent", ""); len(rows) != 1 || rows[0]["name"] != "grok-bot" {
		t.Errorf("by agent: %v", rows)
	}
	rowsIngress, _ := by("ingress", "")
	if len(rowsIngress) != 2 {
		t.Errorf("by ingress (private with the calls that logged none, and public): %v", rowsIngress)
	}
	// ingress=private counts the calls that logged no entrance as well as the word (#545): the private path logs none.
	byName := map[string]float64{}
	for _, r := range rowsIngress {
		byName[r["name"].(string)] = r["requests"].(float64)
	}
	if byName["private"] == 0 || byName["public"] == 0 || byName[""] != 0 {
		t.Fatalf("the test data needs private and public calls, and no row with an empty name: %v", byName)
	}
	for ingress, want := range map[string]float64{"private": byName["private"], "public": byName["public"]} {
		code, out, body := usageGet(t, mux, "/api/usage/summary?"+base+"&ingress="+ingress)
		if code != 200 || out["totals"].(map[string]any)["requests"] != want {
			t.Errorf("ingress=%s: %d, want %v requests: %s", ingress, code, want, body)
		}
	}
	// A person in two groups counts in both rows; the group filter keeps one row.
	g, _ := by("group", "")
	gm := map[string]float64{}
	for _, r := range g {
		gm[r["name"].(string)] = r["requests"].(float64)
	}
	if gm["ml"] != 2 || gm["eng"] != 12 || gm["(no group)"] != 2 {
		t.Errorf("by group %v", gm)
	}
	if rows, _ := by("group", "&group=ml"); len(rows) != 1 || rows[0]["name"] != "ml" {
		t.Errorf("by group with the group filter: %v", rows)
	}
	_, sg, _ := usageGet(t, mux, "/api/usage/summary?"+base+"&group=ml")
	if sg["totals"].(map[string]any)["requests"] != float64(2) {
		t.Errorf("group filter: %v", sg["totals"])
	}

	// CSV: the header line names the period, the filters and the counting start; the rows follow the filters.
	code, _, csv := usageGet(t, mux, "/api/usage/summary?"+base+"&model=gpt-4o&format=csv")
	lines := strings.Split(strings.TrimSpace(csv), "\r\n")
	if code != 200 || !strings.HasPrefix(lines[0], `"Usage by day and kind, 2026-11-30 to 2026-12-01 (UTC days, both included). Filters: model=gpt-4o. Counted since 2026-11-30.`) ||
		!strings.HasPrefix(lines[1], `"day","kind","requests"`) || len(lines) != 4 {
		t.Errorf("summary CSV: %d\n%s", code, csv)
	}
	if _, _, csv := usageGet(t, mux, "/api/usage/breakdown?by=model&"+base+"&format=csv"); !strings.Contains(csv, `"gpt-4o","","","3"`) || !strings.Contains(csv, "Usage by model") {
		t.Errorf("breakdown CSV:\n%s", csv)
	}

	// Wrong parameters: 400, and a pasted key is refused without being repeated.
	pasted := "ambit_" + strings.Repeat("Q", 43)
	for _, q := range []string{"/api/usage/summary?key=" + pasted, "/api/usage/summary?email=" + pasted, "/api/usage/summary?key=short", "/api/usage/summary?outcome=bad",
		"/api/usage/summary?ingress=other", "/api/usage/summary?period=1y", "/api/usage/summary?period=7d&from=2026-11-01", "/api/usage/summary?compare=maybe",
		"/api/usage/summary?format=xml", "/api/usage/summary?from=2026-12-02&to=2026-12-01", "/api/usage/summary?from=2020-01-01&to=2026-12-01",
		"/api/usage/breakdown", "/api/usage/breakdown?by=color", "/api/usage/breakdown?by=model&top=0", "/api/usage/breakdown?by=model&top=101"} {
		code, _, body := usageGet(t, mux, q)
		if code != http.StatusBadRequest || strings.Contains(body, pasted) {
			t.Errorf("%s: %d %s", q, code, body)
		}
	}
	// The period names resolve to whole UTC days ending today.
	now := time.Now().UTC()
	for p, days := range map[string]int{"24h": 2, "7d": 7, "30d": 30, "": 30} {
		_, out, _ := usageGet(t, mux, "/api/usage/summary?period="+p)
		if out["days"] != float64(days) || out["to"] != usageDay(now).AddDate(0, 0, 1).Format(time.RFC3339) {
			t.Errorf("period %q: %v %v", p, out["days"], out["to"])
		}
	}
}

// Without the table the endpoint answers like GET /api/usage and says so (a CSV and a breakdown have no such answer).
func TestUsageSummaryFallbackOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "usage_missing")
	insertLog(t, a, time.Now().Add(-time.Hour), llm("user1@example.com", `["eng"]`, "mock/echo", "", 100, 10))
	a.Prices = func(context.Context) map[string]v1.ModelPrice { return usagePrices }
	mux := usageMux(a)
	code, out, body := usageGet(t, mux, "/api/usage/summary?period=7d")
	if code != 200 || out["summary"] != false || !strings.Contains(out["note"].(string), "does not exist yet") || len(out["usage"].([]any)) != 1 {
		t.Fatalf("fallback: %d %s", code, body)
	}
	_, old, _ := usageGet(t, mux, "/api/usage")
	if fmt.Sprint(old["usage"]) != fmt.Sprint(out["usage"]) {
		t.Errorf("the fallback differs from GET /api/usage:\n%v\n%v", out["usage"], old["usage"])
	}
	for _, q := range []string{"/api/usage/summary?format=csv", "/api/usage/breakdown?by=model", "/api/usage/summary?email=user1@example.com"} { // a filtered answer is never the unfiltered old one
		if code, _, body := usageGet(t, mux, q); code != http.StatusServiceUnavailable || !strings.Contains(body, "does not exist yet") {
			t.Errorf("%s: %d %s", q, code, body)
		}
	}
}

// #565 (G3): a refusal by ambit-guard and a result the guard withheld are counted the same way by Usage and by Audit: the first is
// refused, the second failed. The gateway logs a guard refusal as status 200 with "mcp: mcpGuardrails rejected: ...", and a
// withheld result with only mcp.error.code.
func TestUsageCountsGuardRefusalsLikeAudit(t *testing.T) {
	a := clickhouseTestDB(t, "usage_guard")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	d := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	insertLog(t, a, d, gwMCP("everything", "echo", "tools/call", "ana@example.com", "200", rec{"error": "mcp: mcpGuardrails rejected: rule args-echo: argument message must not contain secret"}))
	insertLog(t, a, d.Add(time.Second), gwMCP("crm", "get_customer", "tools/call", "ana@example.com", "200", rec{"mcp.error.code": "-32603", "ambit.call_id": "c_w"}))
	insertLog(t, a, d.Add(2*time.Second), gwMCP("crm", "get_customer", "tools/call", "ana@example.com", "200", rec{"ambit.call_id": "c_ok"}))
	// A JSON-RPC error of the MCP server itself (invalid params) is a failed call too.
	insertLog(t, a, d.Add(3*time.Second), gwMCP("crm", "get_customer", "tools/call", "ana@example.com", "200", rec{"mcp.error.code": "-32602", "ambit.call_id": "c_inv"}))
	// A result that the injection check refused (the code -32001, permission denied) is a refused call.
	insertLog(t, a, d.Add(4*time.Second), gwMCP("crm", "get_injected", "tools/call", "ana@example.com", "200", rec{"mcp.error.code": "-32001", "ambit.call_id": "c_inj"}))
	from, to := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	rows, err := a.UsageRows(ctx, from, to.AddDate(0, 0, -1), UsageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := aggregateUsageRows(rows, "2026-12-03", "2026-12-04", nil).Totals
	if got.Requests != 5 || got.Refused != 2 || got.Failed != 2 {
		t.Errorf("Usage: %+v, want 5 requests, 2 refused, 2 failed", got)
	}
	for outcome, want := range map[string]uint64{"": 5, "refused": got.Refused, "failed": got.Failed, "allowed": 1} {
		if n, err := a.CountCalls(ctx, "", from, to, CallFilter{Outcome: outcome, CallsOnly: true}); err != nil || n != want {
			t.Errorf("Audit outcome %q: %d %v, want %d", outcome, n, err, want)
		}
	}
}

// #565: a cluster that already has the view from an older console (other rules) gets the new SELECT at the next start,
// and the new rows are counted by the new rules. The view that the console makes carries the revision of its SELECT.
func TestUsageViewIsReplacedWhenItsRulesChange(t *testing.T) {
	a := clickhouseTestDB(t, "usage_view_replace")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	comment := func() string {
		var c string
		if err := a.DB.QueryRowContext(ctx, "SELECT comment FROM system.tables WHERE database = currentDatabase() AND name = '"+callsView+"'").Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if got := comment(); got != callsViewRevision() {
		t.Fatalf("a new view has revision %q, want %q", got, callsViewRevision())
	}
	// An old console made the view without a revision and with a rule that counts a guard refusal as failed.
	old := strings.ReplaceAll(callsSelect(""), "|^mcp: mcpGuardrails rejected: ", "")
	if old == callsSelect("") {
		t.Fatal("the test cannot make the old view: the refusal rule changed its text")
	}
	for _, q := range []string{"ALTER TABLE " + callsView + " MODIFY QUERY " + old, "ALTER TABLE " + callsView + " MODIFY COMMENT ''"} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	d := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	guardRefusal := gwMCP("everything", "echo", "tools/call", "ana@example.com", "200", rec{"error": "mcp: mcpGuardrails rejected: rule args-echo: argument message must not contain secret"})
	insertLog(t, a, d, guardRefusal)
	counts := func() (refused, failed uint64) {
		rows, err := a.UsageRows(ctx, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), UsageFilter{})
		if err != nil {
			t.Fatal(err)
		}
		u := aggregateUsageRows(rows, "2026-12-03", "2026-12-03", nil).Totals
		return u.Refused, u.Failed
	}
	if r, f := counts(); r != 0 || f != 1 {
		t.Fatalf("the old view counts refused %d failed %d, want 0 and 1", r, f)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	if got := comment(); got != callsViewRevision() {
		t.Errorf("revision after the start: %q", got)
	}
	insertLog(t, a, d.Add(time.Minute), guardRefusal)
	if r, f := counts(); r != 1 || f != 1 { // the old row keeps its outcome; the new one follows the new rules
		t.Errorf("after the replacement: refused %d failed %d, want 1 and 1", r, f)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil { // again: nothing changes
		t.Fatal(err)
	}
}

// A cluster of an unreleased build has the v2 table and view: the start drops both, and the v3 table is the only one left.
func TestUsageSummaryV2IsDropped(t *testing.T) {
	a := clickhouseTestDB(t, "usage_v2_drop")
	ctx := context.Background()
	for _, q := range []string{"CREATE TABLE " + callsTableV2 + " (day Date, calls UInt64) ENGINE = SummingMergeTree ORDER BY day",
		"CREATE MATERIALIZED VIEW " + callsTableV2 + "_mv TO " + callsTableV2 + " AS SELECT toDate(Timestamp) AS day, count() AS calls FROM otel_logs GROUP BY day"} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name LIKE 'ambit_calls_daily%'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 { // v3 and its view
		t.Errorf("%d usage tables and views after the start, want 2 (v3 and its view)", n)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil { // again: nothing to drop, no error
		t.Fatal(err)
	}
}

// #523: a record that counts more cached tokens than input tokens is cut to its input count when the view stores it, so
// regrouping the rows never changes the cost.
func TestUsageCachedTokensAreCutPerRecord(t *testing.T) {
	a := clickhouseTestDB(t, "usage_cached_clamp")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	d := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	insertLog(t, a, d, gwLLM("mock/echo", "ana@example.com", "200", rec{"gen_ai.usage.input_tokens": "1000", "gen_ai.usage.cache_read.input_tokens": "1500"}))
	insertLog(t, a, d.Add(time.Second), gwLLM("mock/echo", "bob@example.com", "200", rec{"gen_ai.usage.input_tokens": "1000"}))
	insertLog(t, a, d.Add(2*time.Second), gwLLM("mock/echo", "bob@example.com", "200", rec{"gen_ai.usage.input_tokens": "1000", "gen_ai.usage.cache_read.input_tokens": "-5"}))
	var in, cached int64
	if err := a.DB.QueryRowContext(ctx, "SELECT sum(input_tokens), sum(cached_input_tokens) FROM "+callsTable).Scan(&in, &cached); err != nil {
		t.Fatal(err)
	}
	if in != 3000 || cached != 1000 { // 1500 is cut to 1000, -5 to 0
		t.Errorf("input %d, cached %d, want 3000 and 1000", in, cached)
	}
}

// A table and view of a console without the cache-write column get it at the next start, and new records fill it. The
// rows from before keep their cost.
func TestUsageTableOfAnOlderConsoleGetsCacheWrites(t *testing.T) {
	a := clickhouseTestDB(t, "usage_summary")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	old := callsSelect("")
	line := old[strings.Index(old, cacheWriteSQL):]
	const column = "AS cache_write_input_tokens,\n" // the expression before it has more than one line
	old = strings.Replace(old, line[:strings.Index(line, column)+len(column)], "", 1)
	for _, q := range []string{"ALTER TABLE " + callsView + " MODIFY QUERY " + old, "ALTER TABLE " + callsView + " MODIFY COMMENT 'older'",
		"ALTER TABLE " + callsTable + " DROP COLUMN cache_write_input_tokens"} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	call := gwLLM("mock/echo", "ana@example.com", "200", rec{"gen_ai.usage.input_tokens": "1000", "gen_ai.usage.output_tokens": "0", "gen_ai.usage.cache_creation.input_tokens": "1000"})
	insertLog(t, a, at, call)
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	insertLog(t, a, at.Add(time.Second), call)
	rows, err := a.UsageRows(ctx, at, at, UsageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := aggregateUsageRows(rows, "2026-12-01", "2026-12-01", usagePrices).Totals
	if got.Cost == nil || fmt.Sprintf("%.6f", *got.Cost) != "0.004000" { // the old row at 1, the new one at 3
		t.Errorf("cost %+v", got)
	}
}

// A model call whose token counts the gateway does not have is not a call with 0 tokens: Usage says how many there are and
// Audit marks each one.
func TestUsageAndAuditSayWhenCountsAreNotKnown(t *testing.T) {
	a := clickhouseTestDB(t, "usage_unknown")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	d := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	const chat, messages = "/v1/chat/completions", "/v1/messages"
	in, out, mark := "gen_ai.usage.input_tokens", "gen_ai.usage.output_tokens", "ambit.counts_unknown"
	for i, c := range []struct {
		status, path string
		extra        rec
		unknown      bool
	}{
		{"200", chat, rec{in: "100", out: "10"}, false},
		{"200", "/v1/embeddings", rec{in: "9"}, false},                 // embeddings have no output
		{"200", chat, rec{mark: "true"}, true},                         // a stream that ended before its counts
		{"200", messages, rec{in: "50", out: "1", mark: "true"}, true}, // Anthropic: the first counts only
		{"200", chat, nil, true},                                       // no counts at all, and no mark (an older configuration)
		{"403", chat, rec{"error": "model not allowed"}, false},        // refused: it used nothing
		{"502", chat, rec{"error": "upstream failed"}, false},          // failed
		{"200", "/v1/models", nil, false},                              // not a model call
		{"", chat, rec{"http.response.status_code": "200"}, true},      // the newer name of the status
	} {
		extra := with(rec{"url.path": c.path, "ambit.call_id": fmt.Sprintf("c_%d", i)}, c.extra)
		insertLog(t, a, d.Add(time.Duration(i)*time.Second), gwLLM("mock/echo", "ana@example.com", c.status, extra))
	}
	from, to := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	rows, err := a.UsageRows(ctx, from, from, UsageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	totals := aggregateUsageRows(rows, "2026-12-03", "2026-12-03", nil).Totals
	if totals.CallsWithoutCounts != 4 {
		t.Errorf("Usage counts %d calls without counts, want 4", totals.CallsWithoutCounts)
	}
	// Their tokens are in no figure, the first counts of an Anthropic stream (c_3: 50 and 1) included.
	if totals.InputTokens != 109 || totals.OutputTokens != 10 {
		t.Errorf("Usage counts %d input and %d output tokens, want 109 and 10", totals.InputTokens, totals.OutputTokens)
	}
	dim, err := a.UsageDimRows(ctx, "model", from, from, UsageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var n uint64
	for _, r := range dim {
		n += r.Unknown
	}
	if n != 4 {
		t.Errorf("by model: %d calls without counts, want 4", n)
	}
	calls, err := a.Calls(ctx, "", from, to, 100, CallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var marked []string
	for _, c := range calls {
		if c.CountsUnknown {
			marked = append(marked, c.CallID)
		}
	}
	slices.Sort(marked)
	if fmt.Sprint(marked) != "[c_2 c_3 c_4 c_8]" {
		t.Errorf("Audit marks %v, want [c_2 c_3 c_4 c_8]", marked)
	}

	// The evidence export leaves the two token cells of those calls empty.
	var buf bytes.Buffer
	total := int64(0)
	w := &csvWriter{w: bufio.NewWriter(&buf), total: &total, max: 1000}
	params := clickhouse.Parameters{"from": chTime(from), "to": chTime(to), "email": "", "subjects": arrayLiteral(nil)}
	if err := (&Catalog{Audit: a}).writeCalls(ctx, w, evidenceCallsSQL, params, func(k Call) {
		if k.InputTokens < 0 || k.OutputTokens < 0 {
			t.Errorf("%s: negative counts in the export's sums", k.CallID)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.w.Flush(); err != nil {
		t.Fatal(err)
	}
	lines, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, l := range lines {
		tokens[l[slices.Index(callsHeader, "call_id")]] = l[slices.Index(callsHeader, "input_tokens")] + "/" + l[slices.Index(callsHeader, "output_tokens")]
	}
	for id, want := range map[string]string{"c_0": "100/10", "c_1": "9/0", "c_2": "/", "c_3": "/", "c_4": "/", "c_5": "0/0", "c_8": "/"} {
		if tokens[id] != want {
			t.Errorf("export %s: tokens %q, want %q", id, tokens[id], want)
		}
	}
}

// The two refusals that a normal client causes (another MCP version, an open event stream) are in Audit with their reason,
// and are no call in Usage and Sessions (docs/audit.md, "Why a call was refused").
func TestProtocolRefusalsAreNotCalls(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	d := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	// As the gateway writes them: it answers before it reads an MCP message, so the record has no method.
	refusal := func(status, reason string) rec {
		return rec{"http.status": status, "ambit.refusal": reason, "jwt.email": "ana@example.com", "jwt.groups": `["eng"]`,
			"route": "ambit/mcp", "ambit.identity": "jwt", "protocol": "mcp"}
	}
	insertLog(t, a, d, refusal("405", "event-stream"))
	insertLog(t, a, d.Add(time.Second), refusal("400", "mcp-version"))
	insertLog(t, a, d.Add(2*time.Second), gwMCP("time", "convert_time", "tools/call", "ana@example.com", "400",
		rec{"ambit.refusal": "no-rule", "error": "mcp: authorization denied for tool: convert_time"}))
	for _, table := range []struct{ name, query string }{
		{"Usage", "SELECT sum(calls), sumIf(calls, outcome = 'refused') FROM " + callsTable},
		{"Sessions", "SELECT count(), countIf(outcome = 'refused') FROM " + stepsTable},
	} {
		var calls, refused uint64
		if err := a.DB.QueryRowContext(ctx, table.query).Scan(&calls, &refused); err != nil {
			t.Fatal(err)
		}
		if calls != 1 || refused != 1 {
			t.Errorf("%s: %d calls, %d refused; want only the denied tool (1, 1)", table.name, calls, refused)
		}
	}
	for _, reason := range []string{"event-stream", "mcp-version"} {
		n, err := a.CountCalls(ctx, "", d, d.Add(time.Hour), CallFilter{Refusal: reason, Outcome: "refused", CallsOnly: true})
		if err != nil || n != 1 {
			t.Errorf("Audit, reason %s: %d records, %v; want 1", reason, n, err)
		}
	}
}
