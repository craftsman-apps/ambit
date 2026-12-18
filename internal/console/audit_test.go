package console

import (
	"context"
	"encoding/json"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/auditsql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPeriodDefaultsAndValidation(t *testing.T) {
	from, to, err := period(httptest.NewRequest("GET", "/api/audit?from=2026-03-01&to=2026-04-01", nil))
	if err != nil || !from.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("march: %v %v %v", from, to, err)
	}
	from, to, err = period(httptest.NewRequest("GET", "/api/audit", nil))
	if err != nil || to.Sub(from) != 30*24*time.Hour {
		t.Fatalf("default: %v %v %v", from, to, err)
	}
	for _, q := range []url.Values{{"from": {"2026-04-01"}, "to": {"2026-03-01"}}, {"from": {"march"}}, {"to": {"1'; DROP TABLE otel_logs"}}} {
		if _, _, err := period(httptest.NewRequest("GET", "/api/audit?"+q.Encode(), nil)); err == nil {
			t.Errorf("%s accepted", q)
		}
	}
}

func TestArrayLiteralEscapes(t *testing.T) {
	if got := arrayLiteral([]string{"a", `b'c`, `d\e`}); got != `['a','b\'c','d\\e']` {
		t.Fatalf("%s", got)
	}
	if got := arrayLiteral(nil); got != "[]" {
		t.Fatalf("%s", got)
	}
}

// A failing audit store is reported as such, not as a Kubernetes problem (seen in the console review:
// ClickHouse ran out of memory and the page said "could not reach Kubernetes").
func TestAuditStoreFailureNamesClickHouse(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"}) // nothing listens here
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	for _, u := range []string{"/api/audit?email=user01%40example.com", "/api/usage"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "ClickHouse") || strings.Contains(rec.Body.String(), "Kubernetes") {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body.String())
		}
	}
}

// The audit reads the status under the v1.5 and the v1.6 attribute names (upgrade check, 2026-10-01).
func TestCallsSQLReadsBothStatusNames(t *testing.T) {
	if !strings.Contains(callsSQL, "LogAttributes['http.status']") || !strings.Contains(callsSQL, "LogAttributes['http.response.status_code']") || strings.Contains(callsSQL, "{status}") {
		t.Fatal(callsSQL)
	}
}

// Usage totals per group and day, with cost from each model's price; tokens of models without a price
// are counted but named, so the cost is never silently low.
func TestUsageCost(t *testing.T) {
	rows := []usageRow{
		{Day: "2026-10-01", Group: "eng", Model: "gpt-small", Requests: 10, In: 1_000_000, Out: 500_000},
		{Day: "2026-10-01", Group: "eng", Model: "llama-local", Requests: 5, In: 2000, Out: 100},
		{Day: "2026-10-01", Group: "eng", Model: "", Requests: 2}, // refused before a model was read
		{Day: "2026-10-01", Group: "ml", Model: "llama-local", Requests: 1, In: 10, Out: 10},
	}
	prices := map[string]v1.ModelPrice{"gpt-small": {InputPerMillionTokens: "0.15", OutputPerMillionTokens: "0.6"}}
	got := aggregateUsage(rows, prices)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	eng := got[0]
	if eng.Group != "eng" || eng.Requests != 17 || eng.InputTokens != 1_002_000 || eng.OutputTokens != 500_100 {
		t.Fatalf("eng %+v", eng)
	}
	if eng.Cost == nil || *eng.Cost < 0.4499 || *eng.Cost > 0.4501 || len(eng.UnpricedModels) != 1 || eng.UnpricedModels[0] != "llama-local" {
		t.Fatalf("eng cost %+v %v", eng.Cost, eng.UnpricedModels)
	}
	if ml := got[1]; ml.Cost != nil || len(ml.UnpricedModels) != 1 {
		t.Fatalf("ml %+v", ml)
	}
}

func TestCallsSelectTheRouter(t *testing.T) {
	for _, a := range []string{"ambit.router", "ambit.route", "ambit.routeReason"} {
		if !strings.Contains(callsSQL, "LogAttributes['"+a+"']") {
			t.Fatal("calls query does not read " + a)
		}
	}
	if got := routerOf("auto", "mock/echo"); got != "auto" {
		t.Fatalf("router %q", got)
	}
	if got := routerOf("mock/echo", "mock/echo"); got != "" { // a direct request: no router
		t.Fatalf("direct request shows router %q", got)
	}
}

func TestCallsSelectKeyIdentityAndSubject(t *testing.T) {
	for _, a := range []string{"ambit.key_id", "ambit.identity", "jwt.sub"} {
		if !strings.Contains(callsSQL, "LogAttributes['"+a+"']") {
			t.Fatal("calls query does not read " + a)
		}
	}
}

func TestKeysLastUsedSQL(t *testing.T) {
	for _, s := range []string{"max(Timestamp)", "LogAttributes['ambit.key_id']", "{ids:Array(String)}", "GROUP BY", "Timestamp >= {from:DateTime64(9)}"} {
		if !strings.Contains(keysLastUsedSQL, s) {
			t.Errorf("missing %q in %s", s, keysLastUsedSQL)
		}
	}
	if got, err := (&Audit{}).KeysLastUsed(context.Background(), nil, time.Time{}); err != nil || len(got) != 0 {
		t.Fatal(got, err) // no ids, no query (DB is nil)
	}
}

// Records with ambit.kind set (the guard's compression records, the console's app records) are not gateway calls: every
// query of gateway records must skip them, even when they name the person (#203).
func TestGatewayQueriesSkipOtherRecordKinds(t *testing.T) {
	for name, q := range map[string]string{"callsSQL": callsSQL, "subsSQL": subsSQL, "keysLastUsedSQL": keysLastUsedSQL,
		"invalidKeySQL": invalidKeySQL, "wouldRefuseTotalsSQL": wouldRefuseTotalsSQL, "wouldRefuseGroupsSQL": wouldRefuseGroupsSQL,
		"MarkMissingLast24h": auditsql.MarkMissingLast24h} {
		if !strings.Contains(q, "LogAttributes['ambit.kind'] = ''") {
			t.Errorf("%s has no record-kind filter:\n%s", name, q)
		}
	}
}

// Usage reads the LLM summary for the days it holds completely and the scan for older days (issue #215).
func TestUsageSplit(t *testing.T) {
	d := func(s string) time.Time { x, _ := time.Parse("2006-01-02 15:04", s); return x }
	cases := []struct {
		name           string
		full           string // first complete day
		from, to       string
		summary, scan  bool
		sumFrom, sumTo string
		scanTo         string
	}{
		{"summary covers the whole period", "2026-10-01 00:00", "2026-10-05 10:30", "2026-11-02 12:00", true, false, "2026-10-05 00:00", "2026-11-02 00:00", "2026-11-02 12:00"},
		{"summary began in the middle of the period", "2026-10-20 00:00", "2026-10-05 10:30", "2026-11-02 12:00", true, true, "2026-10-20 00:00", "2026-11-02 00:00", "2026-10-20 00:00"},
		{"summary not complete for any day of the period", "2026-11-03 00:00", "2026-10-05 10:30", "2026-11-02 12:00", false, true, "2026-11-03 00:00", "2026-11-02 00:00", "2026-11-02 12:00"},
		{"first complete day is the end of the period: scan only, no double count", "2026-11-01 00:00", "2026-10-05 10:30", "2026-11-01 00:00", false, true, "", "", "2026-11-01 00:00"},
		{"period ends at midnight: that day is not in it", "2026-10-01 00:00", "2026-10-30 00:00", "2026-11-01 00:00", true, false, "2026-10-30 00:00", "2026-10-31 00:00", "2026-11-01 00:00"},
	}
	for _, c := range cases {
		p := usageSplit(cover{Full: d(c.full)}, d(c.from), d(c.to))
		if p.summary != c.summary || p.scan != c.scan || (c.summary && (!p.sumFrom.Equal(d(c.sumFrom)) || !p.sumTo.Equal(d(c.sumTo)))) || (c.scan && !p.scanTo.Equal(d(c.scanTo))) {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
}

// Issue #117: a refused model row shows the name asked for (agentgateway v1.7.0 logs it as agw.ai.original_model
// when gen_ai.request.model is empty), and every row carries its path, so a /v1/models call can be named.
func TestCallsShowRequestedModelAndPath(t *testing.T) {
	for _, want := range []string{
		"if(LogAttributes['gen_ai.request.model'] != '', LogAttributes['gen_ai.request.model'], LogAttributes['agw.ai.original_model'])",
		"LogAttributes['url.path']",
	} {
		if !strings.Contains(callsSQL, want) {
			t.Errorf("callsSQL lacks %s", want)
		}
	}
}

// Issue #117: requests with an invalid key have no person; their search returns only time, route, path, status,
// error and client address, never another attribute of the record.
func TestInvalidKeySQLSelectsOnlySixFields(t *testing.T) {
	sel := invalidKeySQL[strings.Index(invalidKeySQL, "SELECT"):strings.Index(invalidKeySQL, "FROM")]
	got := strings.Count(sel, "LogAttributes[")
	for _, a := range []string{"route", "url.path", "error", "client.address"} {
		if !strings.Contains(sel, "LogAttributes['"+a+"']") {
			t.Errorf("invalidKeySQL does not select %s", a)
		}
	}
	// route, url.path, error, client.address, plus auditsql.Status (three reads of the two status names)
	if got != 7 || !strings.Contains(sel, "Timestamp") {
		t.Errorf("invalidKeySQL selects %d attributes: %s", got, sel)
	}
	if !strings.Contains(invalidKeySQL, "LogAttributes['ambit.identity'] = 'invalid key'") {
		t.Error(invalidKeySQL)
	}
}

// Searching calls, requests with an invalid key and MCP app approvals are three modes; filters of the call search do not mix with the other two.
func TestAuditSearchModes(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"}) // nothing listens here
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	for u, code := range map[string]int{
		"/api/audit": http.StatusBadGateway, // no email: all calls (#480)
		"/api/audit?email=user01%40example.com&invalidKey=true": http.StatusBadRequest,
		"/api/audit?invalidKey=yes":                             http.StatusBadRequest,
		"/api/audit?invalidKey=true":                            http.StatusBadGateway, // reaches the store
		// Agents (experimental): an agent or a declared platform selects calls like an email does; ingress only narrows.
		"/api/audit?agent=grok-y":                            http.StatusBadGateway,
		"/api/audit?platform_declared=grok&ingress=public":   http.StatusBadGateway,
		"/api/audit?email=user01%40example.com&agent=grok-y": http.StatusBadGateway,
		"/api/audit?ingress=public":                          http.StatusBadGateway, // alone: every call through that entrance
		"/api/audit?agent=Grok%20Y":                          http.StatusBadRequest,
		"/api/audit?agent=grok-y&ingress=both":               http.StatusBadRequest,
		"/api/audit?invalidKey=true&agent=grok-y":            http.StatusBadRequest,
		"/api/audit?approvals=true&agent=grok-y":             http.StatusBadRequest,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != code {
			t.Errorf("%s: %d %s, want %d", u, rec.Code, rec.Body.String(), code)
		}
	}
}

// The Audit page tells a prompt-guard refusal from an access-rule refusal by ambit.promptGuard alone (the chart's
// access-log field), and reads only the action of each guard.
func TestCallsSelectConsoleTest(t *testing.T) {
	if !strings.Contains(callsSQL, "LogAttributes['ambit.console_test'] = '1'") {
		t.Error("calls query does not read ambit.console_test")
	}
}

func TestCallsSelectPromptGuard(t *testing.T) {
	for _, want := range []string{"JSONExtract(LogAttributes['ambit.promptGuard'], 'Array(String)')", "splitByChar(':', x)[-1]",
		"'reject'), 'reject',\n               has(c_pg, 'audit'), 'audit', has(c_pg, 'mask'), 'mask'"} {
		if !strings.Contains(callsSQL, want) {
			t.Errorf("callsSQL lacks %s", want)
		}
	}
	// The prompt guard and the call ID (#203) are fields 23 and 24 of the 37 Calls scans; then eight are the agent
	// attributes (docs/agents.md) and the console-test mark, the next four say why the gateway refused (#564), and the
	// last one is the person ID (FX8c).
	sel := callsSQL[strings.Index(callsSQL, "SELECT Timestamp"):strings.Index(callsSQL, "FROM otel_logs")]
	if n := topLevelCommas(sel) + 1; n != 37 {
		t.Errorf("callsSQL selects %d columns, Calls scans 37:\n%s", n, sel)
	}
}

// #203: compression records are read for the shown calls only, for the same person, once per call and part.
func TestCompressionSQL(t *testing.T) {
	for _, want := range []string{"LogAttributes['ambit.kind'] = 'compression'", "LogAttributes['jwt.email'] = {email:String}",
		"has({ids:Array(String)}, LogAttributes['ambit.call_id'])", "Timestamp >= {from:DateTime64(9)}", "GROUP BY id, part"} {
		if !strings.Contains(compressionSQL, want) {
			t.Errorf("compressionSQL lacks %s", want)
		}
	}
	calls := []Call{{Tool: "list_runs"}, {Method: "tools/list"}}
	if err := (&Audit{}).addCompression(context.Background(), "user01@example.com", time.Time{}, time.Time{}, calls); err != nil || calls[0].Compression != nil {
		t.Fatal(calls, err) // no call IDs (records from before 0.5.0), no query (DB is nil)
	}
}

// Injection records are read for the shown calls only, for the same person, once per call and rule; they are not calls.
func TestInjectionSQL(t *testing.T) {
	for _, want := range []string{"LogAttributes['ambit.kind'] = 'injection'", "LogAttributes['jwt.email'] = {email:String}",
		"has({ids:Array(String)}, LogAttributes['ambit.call_id'])", "Timestamp >= {from:DateTime64(9)}", "GROUP BY id, rule"} {
		if !strings.Contains(injectionSQL, want) {
			t.Errorf("injectionSQL lacks %s", want)
		}
	}
	if strings.Contains(injectionSQL, "matched") || strings.Contains(injectionSQL, "Body") {
		t.Error("injectionSQL reads text of a result: records hold rule names only")
	}
	calls := []Call{{Tool: "get_page"}, {Method: "tools/list"}}
	if err := (&Audit{}).addInjection(context.Background(), "user01@example.com", time.Time{}, time.Time{}, calls); err != nil || calls[0].Injection != nil {
		t.Fatal(calls, err) // no call IDs, no query (DB is nil)
	}
}

// Masking records are read for the shown calls only, for the same person, once per call (#565); they are not calls and hold no data.
func TestMaskingSQL(t *testing.T) {
	for _, want := range []string{"LogAttributes['ambit.kind'] = 'masking'", "LogAttributes['jwt.email'] = {email:String}",
		"has({ids:Array(String)}, LogAttributes['ambit.call_id'])", "Timestamp >= {from:DateTime64(9)}", "GROUP BY id, who"} {
		if !strings.Contains(maskingSQL, want) {
			t.Errorf("maskingSQL lacks %s", want)
		}
	}
	calls := []Call{{Tool: "get_page"}, {Method: "tools/list"}}
	if err := (&Audit{}).addMasking(context.Background(), "user01@example.com", time.Time{}, time.Time{}, calls); err != nil || calls[0].Masking != nil {
		t.Fatal(calls, err) // no call IDs, no query (DB is nil)
	}
}

// topLevelCommas counts the commas outside brackets and quotes.
func topLevelCommas(s string) int {
	n, depth, quoted := 0, 0, false
	for _, r := range s {
		switch {
		case r == '\'':
			quoted = !quoted
		case quoted:
		case r == '(' || r == '[':
			depth++
		case r == ')' || r == ']':
			depth--
		case r == ',' && depth == 0:
			n++
		}
	}
	return n
}

// A search with no email lists all calls: it reaches the store (here: not running, so 502) instead of being refused (#480, #491).
// Each filter is checked as a parameter before the store is asked.
func TestAuditSearchWithoutEmailAndFilterChecks(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"}) // nothing listens here
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	secret := "ambit_" + strings.Repeat("aB3dE5gH7j", 4) + "xyz" // the shape of a key (49 characters)
	for u, want := range map[string]int{
		"/api/audit":                                     http.StatusBadGateway, // no email, no filter: all calls
		"/api/audit?model=mock%2Fecho":                   http.StatusBadGateway,
		"/api/audit?server=time&tool=get_current_time":   http.StatusBadGateway,
		"/api/audit?outcome=refused":                     http.StatusBadGateway,
		"/api/audit?outcome=would-refuse":                http.StatusBadGateway,
		"/api/audit?key=abcdefghij23":                    http.StatusBadGateway, // a key ID
		"/api/audit?ingress=public":                      http.StatusBadGateway, // alone since 0.7.0
		"/api/audit?identity=service-account":            http.StatusBadGateway,
		"/api/audit?limit=100&offset=200&protocol=false": http.StatusBadGateway,
		"/api/audit?key=" + secret:                       http.StatusBadRequest, // a pasted key is never sent on
		"/api/audit?key=ABCDEFGHIJ23":                    http.StatusBadRequest, // not a key ID
		"/api/audit?key=abcdefghij2":                     http.StatusBadRequest,
		"/api/audit?model=" + secret:                     http.StatusBadRequest, // a key in any text filter is refused
		"/api/audit?tool=x" + secret:                     http.StatusBadRequest,
		"/api/audit?server=" + secret:                    http.StatusBadRequest,
		"/api/audit?email=" + secret:                     http.StatusBadRequest,
		"/api/audit?outcome=ok":                          http.StatusBadRequest,
		"/api/audit?ingress=elsewhere":                   http.StatusBadRequest,
		"/api/audit?identity=robot":                      http.StatusBadRequest,
		"/api/audit?model=" + strings.Repeat("m", 201):   http.StatusBadRequest,
		"/api/audit?tool=a%00b":                          http.StatusBadRequest,
		"/api/audit?limit=0":                             http.StatusBadRequest,
		"/api/audit?limit=1001":                          http.StatusBadRequest,
		"/api/audit?limit=x":                             http.StatusBadRequest,
		"/api/audit?offset=-1":                           http.StatusBadRequest,
		"/api/audit?invalidKey=true&model=x":             http.StatusBadRequest,
		"/api/audit?invalidKey=true&email=a%40b.c":       http.StatusBadRequest,
		"/api/audit?approvals=true&server=x":             http.StatusBadRequest,
		"/api/audit?approvals=true&ingress=public":       http.StatusBadRequest,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != want {
			t.Errorf("%s: %d %s, want %d", u, rec.Code, rec.Body.String(), want)
		}
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("%s: the answer repeats the key", u)
		}
	}
}

// callFilter: each filter is read as it is written, the paging has bounds, and a key value is refused.
func TestCallFilterParsing(t *testing.T) {
	f, limit, err := callFilter(url.Values{"model": {"mock/echo"}, "server": {"time"}, "tool": {"get_current_time"}, "outcome": {"failed"},
		"key": {"abcdefghij23"}, "agent": {"grok-bot"}, "ingress": {"public"}, "identity": {"service-account"}, "protocol": {"false"}, "limit": {"100"}, "offset": {"300"}})
	want := CallFilter{Model: "mock/echo", Server: "time", Tool: "get_current_time", Outcome: "failed", Key: "abcdefghij23", Agent: "grok-bot",
		Ingress: "public", Identity: "service account", CallsOnly: true, Offset: 300}
	if err != nil || f != want || limit != 100 {
		t.Fatalf("%+v %d %v", f, limit, err)
	}
	if f, limit, err = callFilter(url.Values{}); err != nil || f != (CallFilter{}) || limit != 1000 {
		t.Fatalf("defaults: %+v %d %v", f, limit, err)
	}
	// A model name keeps its characters: slashes, colons, spaces and non-ASCII letters are legal there.
	if f, _, err = callFilter(url.Values{"model": {"anthropic/claude 5:é"}}); err != nil || f.Model != "anthropic/claude 5:é" {
		t.Fatalf("%+v %v", f, err)
	}
	// guard=any is the one guard filter (the Overview's count of guard findings); any other value is refused.
	if f, _, err = callFilter(url.Values{"guard": {"any"}}); err != nil || f.Guard != "any" {
		t.Fatalf("guard=any: %+v %v", f, err)
	}
	if _, _, err = callFilter(url.Values{"guard": {"reject"}}); err == nil {
		t.Fatal("guard=reject must be refused")
	}
	// call is a call ID (the call panel's lookup); a key-shaped or control-character value is refused.
	if f, _, err = callFilter(url.Values{"call": {"0a1b2c3d4e5f"}}); err != nil || f.Call != "0a1b2c3d4e5f" || !strings.Contains(callsSQL, "{call:String}") || !strings.Contains(callsCountSQL, "{call:String}") {
		t.Fatalf("call: %+v %v", f, err)
	}
	for _, bad := range []string{"ambit_" + strings.Repeat("Q", 43), "a\nb", strings.Repeat("x", 201)} {
		if _, _, err = callFilter(url.Values{"call": {bad}}); err == nil || strings.Contains(err.Error(), "QQQ") {
			t.Fatalf("call %q must be refused: %v", bad, err)
		}
	}
	_, _, err = callFilter(url.Values{"key": {"ambit_" + strings.Repeat("Q", 43)}})
	if err == nil || strings.Contains(err.Error(), "QQQ") {
		t.Fatalf("a key value must be refused without being repeated: %v", err)
	}
}

// The list and its count use one filter, and every filter is a parameter.
func TestCallsSQLSharesTheFilterWithTheCount(t *testing.T) {
	for _, p := range []string{"{email:String}", "{agent:String}", "{platform:String}", "{ingress:String}", "{model:String}", "{server:String}", "{tool:String}",
		"{outcome:String}", "{key:String}", "{identity:String}", "{guard:String}", "{refusal:String}", "{calls_only:UInt8}", "{from:DateTime64(9)}", "{to:DateTime64(9)}"} {
		if !strings.Contains(callsSQL, p) || !strings.Contains(callsCountSQL, p) {
			t.Errorf("a query does not use %s", p)
		}
	}
	if !strings.Contains(callsSQL, "LIMIT {limit:UInt32} OFFSET {offset:UInt32}") || strings.Contains(callsCountSQL, "LIMIT") {
		t.Error("paging belongs to the list only")
	}
	if !strings.Contains(callsSQL, "LogAttributes['ambit.call_id']") {
		t.Error("the call ID is not read")
	}
}

// guard=any keeps the calls a guard acted on (reject, audit, mask) and leaves out "allow" and no record. The query parses
// the JSON (as the Action column does), so a value with unicode escapes counts; a regex on the raw text would miss it.
func TestGuardFilterParsesTheJSON(t *testing.T) {
	if strings.Contains(callsWhere, "match(LogAttributes['ambit.promptGuard']") {
		t.Fatal("guard=any must not match the raw text of ambit.promptGuard")
	}
	want := "{guard:String} = 'any' AND hasAny(" + guardActionsSQL + ", ['reject', 'audit', 'mask'])"
	if !strings.Contains(callsWhere, want) {
		t.Fatalf("callsWhere has no guard filter on the parsed actions: %s", callsWhere)
	}
	if !strings.Contains(guardActionsSQL, "JSONExtract(LogAttributes['ambit.promptGuard'], 'Array(String)')") || !strings.Contains(promptGuardSQL, guardActionsSQL) {
		t.Fatal("the filter and the Action column must read the field in the same way")
	}
}

// The call ID is in the answer (the panel and the Audit link use it) and the CSV of the page reads it from there.
// ingress=private finds the calls that logged no entrance (the private path), as well as a literal "private" (#545).
func TestIngressPrivateMatchesAnEmptyEntrance(t *testing.T) {
	if !strings.Contains(callsWhere, "{ingress:String} = 'private' AND LogAttributes['ambit.ingress'] = ''") {
		t.Error("callsWhere: ingress=private does not match an empty entrance")
	}
}

// The call ID is in the answer (the panel and the Audit link use it) and the CSV of the page reads it from there.
func TestCallJSONHasCallID(t *testing.T) {
	b, _ := json.Marshal(Call{CallID: "c-123"})
	if !strings.Contains(string(b), `"callId":"c-123"`) {
		t.Fatal(string(b))
	}
}
