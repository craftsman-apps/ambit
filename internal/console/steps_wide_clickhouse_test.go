package console

import (
	"context"
	"fmt"
	"maps"
	"math/rand"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The list for provider, server and tool (sessionsWide, two queries) must give the answer of the query that it replaced: sessionsSQL with
// an array of the cuts on every step. That query is kept here, as the reference, and both run on the same steps (see
// savings_clickhouse_test.go for how to run these tests; they use the scratch database "steps_test"; TestSessionsQueryCost also compares
// them on its seed).
const (
	refCutsArrays = `arrayFilter((x, d) -> d > {gap:UInt32} * 1000000000, st, arrayDifference(st)) AS cuts`
	refSidArrays  = `arrayCount(x -> x <= s.tns, c.cuts)`
	refJoinArrays = `LEFT JOIN`
)

// refWideSessions is sessions() of the release before sessionsWide, for a grouping that is not in the sort order of the table.
func refWideSessions(a *Audit, by string, g sessionGroup, from, to time.Time, outcome, search string, sf sessionFilter, limit, offset int) ([]SessionRow, bool, error) {
	having, hits, cols := "", "", ""
	var conds []string
	var extra []string
	if cond := sf.cond(outcome); cond != "" { // one step has the filters and the outcome
		conds = append(conds, "countIf("+cond+") > 0")
		extra = append(extra, sf.columns()...)
	} else if outcome == "refused" {
		conds = append(conds, "refused > 0")
	} else if outcome == "failed" {
		conds = append(conds, "failed > 0")
	}
	if search != "" {
		hits = sessionsHits
		for _, c := range []string{"email", "agent", "key_id", "tool"} {
			if !slices.Contains(extra, c) {
				extra = append(extra, c)
			}
		}
		conds = append(conds, "hits > 0")
	}
	if len(extra) > 0 {
		cols = ", " + strings.Join(extra, ", ")
	}
	if len(conds) > 0 {
		having = "HAVING " + strings.Join(conds, " AND ")
	}
	query := strings.NewReplacer("{cuts}", refCutsArrays, "{sid}", refSidArrays, "{join}", refJoinArrays, "{asof}", "", "{grp}", g.expr, "{pact}", "actor",
		"{having}", having, "{hits}", hits, "{cols}", cols, "{stepwhere}", "").Replace(sessionsSQL)
	params := clickhouse.Parameters{"gap": strconv.Itoa(sessionGapSeconds), "from": chStamp(from), "to": chStamp(to), "limit": strconv.Itoa(limit + 1), "offset": strconv.Itoa(offset)}
	if search != "" {
		params["q"] = chString(search)
	}
	sf.params(params)
	rows, err := a.DB.QueryContext(clickhouse.Context(context.Background(), clickhouse.WithParameters(params), clickhouse.WithSettings(sessionsSettings("ambit-sessions-reference"))), query)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out, err := scanSessions(rows, by, search != "")
	if err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// sameSessions says how the two lists differ ("" when they do not): every field of the list query, in the same order. The servers and
// the models are three of the values at most, and which three is not defined: they are compared as sets when there are fewer than three.
func sameSessions(got, want []SessionRow) string {
	if len(got) != len(want) {
		return fmt.Sprintf("%d sessions, want %d", len(got), len(want))
	}
	for i := range got {
		g, w := got[i], want[i]
		for _, f := range []struct {
			name string
			a, b []string
		}{{"servers", g.Servers, w.Servers}, {"models", g.Models, w.Models}} {
			if len(f.a) != len(f.b) || (len(f.a) < 3 && !slices.Equal(slices.Sorted(slices.Values(f.a)), slices.Sorted(slices.Values(f.b)))) {
				return fmt.Sprintf("session %d: %s %v, want %v", i, f.name, f.a, f.b)
			}
		}
		g.Servers, g.Models, w.Servers, w.Models, g.Guard, w.Guard = nil, nil, nil, nil, nil, nil
		if fmt.Sprintf("%+v", g) != fmt.Sprintf("%+v", w) {
			return fmt.Sprintf("session %d:\n got %+v\nwant %+v", i, g, w)
		}
	}
	return ""
}

func TestStepsWideListEqualsTheArraysQuery(t *testing.T) {
	a := stepsDB(t)
	r := rand.New(rand.NewSource(7))
	// 14 actors (people, keys and agents), each with 150 steps. The time between two steps of an actor is one of: a second, minutes, exactly
	// the gap (no cut), the gap and a nanosecond (a cut), hours; strictly more than 0, so two sessions of one actor and group never
	// have the same first and last time. A third of the calls have a client session ID (a pool of four, shared by the actors).
	gaps := []time.Duration{time.Second, 90 * time.Second, 5 * time.Minute, 29 * time.Minute, sessionGapSeconds * time.Second, sessionGapSeconds*time.Second + 1, 31 * time.Minute, 2 * time.Hour}
	servers, tools := []string{"github", "crm", "jira"}, []string{"list", "get", "create_issue", "git_log"}
	models := []string{"openai/gpt-4o", "openai/o3", "anthropic/sonnet", "mock/echo", "plain-model"}
	statuses := []string{"200", "200", "200", "200", "403", "502"}
	var batch []logRow
	insertLog := func(_ *testing.T, _ *Audit, at time.Time, m rec) { batch = append(batch, logRow{at, m}) } // one insert for all: a part for each record is slow
	for u := range 14 {
		email := fmt.Sprintf("user%d@example.com", u)
		at := stepsT0.Add(-6 * 24 * time.Hour).Add(time.Duration(u) * time.Minute)
		for range 150 {
			at = at.Add(gaps[r.Intn(len(gaps))])
			if at.After(stepsT0.Add(23 * time.Hour)) { // the whole seed is in the last 7 days
				break
			}
			extra := rec{}
			if r.Intn(3) == 0 {
				extra["ambit.session.client"] = fmt.Sprintf("sess-%d", r.Intn(4))
			}
			if r.Intn(5) == 0 {
				extra["ambit.ingress"] = "public"
			}
			if u%4 == 0 {
				extra["ambit.agent"] = fmt.Sprintf("bot-%d", u)
			}
			if u%5 == 1 {
				extra["ambit.key_id"], extra["ambit.identity"] = fmt.Sprintf("%012d", u), "key"
			}
			st := statuses[r.Intn(len(statuses))]
			if st == "403" && r.Intn(2) == 0 {
				extra["ambit.refusal"] = "no-rule" // the other refusals have no reason
			}
			if r.Intn(2) == 0 {
				extra["gen_ai.usage.input_tokens"], extra["gen_ai.usage.output_tokens"] = strconv.Itoa(r.Intn(900)), strconv.Itoa(r.Intn(90))
				insertLog(t, a, at, gwLLM(models[r.Intn(len(models))], email, st, extra))
			} else {
				insertLog(t, a, at, gwMCP(servers[r.Intn(len(servers))], tools[r.Intn(len(tools))], "tools/call", email, st, extra))
			}
		}
	}
	// two steps of one actor at the same time, in two groups; and a step with no group value (an LLM call has no server)
	insertLog(t, a, stepsT0, gwMCP("github", "list", "tools/call", "same@example.com", "200", nil))
	insertLog(t, a, stepsT0, gwMCP("github", "get", "tools/call", "same@example.com", "200", nil))
	insertLog(t, a, stepsT0, gwLLM("openai/gpt-4o", "same@example.com", "200", nil))
	// calls with no person, key or agent: the actor is empty, so the detail query finds them by their time only (pageKeys)
	insertLog(t, a, stepsT0.Add(2*time.Minute), gwMCP("github", "list", "tools/call", "", "200", nil))
	insertLog(t, a, stepsT0.Add(3*time.Minute), gwMCP("jira", "get", "tools/call", "", "403", nil))
	from, to := stepsT0.Add(-7*24*time.Hour), stepsT0.Add(24*time.Hour)
	insertLogs(t, a, batch)
	var n uint64
	if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n < 500 {
		t.Fatalf("%d steps seeded: %v", n, err)
	}
	if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM "+stepsTable+" WHERE actor = ''").Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d steps with no actor (want 2): %v", n, err)
	}
	ctx := context.Background()
	checked := 0
	for _, by := range []string{"provider", "server", "tool"} {
		g := sessionGroups[by]
		for _, f := range []struct {
			outcome, search string
			sf              sessionFilter
		}{{"", "", sessionFilter{}}, {"refused", "", sessionFilter{}}, {"failed", "", sessionFilter{}}, {"", "git", sessionFilter{}}, {"", "BOT-4", sessionFilter{}}, {"refused", "jira", sessionFilter{}}, {"failed", "user3@", sessionFilter{}}, {"", "no-such-text", sessionFilter{}},
			{"", "", sessionFilter{Server: "github"}}, {"", "", sessionFilter{Tool: "get"}}, {"", "", sessionFilter{Model: "openai/o3"}}, {"", "", sessionFilter{Reason: "no-rule"}}, {"", "", sessionFilter{Reason: reasonNone}},
			{"refused", "", sessionFilter{Server: "crm", Tool: "list"}}, {"refused", "", sessionFilter{Reason: "no-rule"}}, {"failed", "", sessionFilter{Server: "jira"}}, {"", "user3@", sessionFilter{Server: "github", Reason: "no-rule"}}} {
			for _, p := range []struct{ limit, offset int }{{100000, 0}, {7, 0}, {7, 5}, {1, 3}} {
				got, gotMore, err := a.sessions(ctx, by, g, from, to, f.outcome, f.search, f.sf, p.limit, p.offset)
				if err != nil {
					t.Fatalf("%s %+v %+v: %v", by, f, p, err)
				}
				want, wantMore, err := refWideSessions(a, by, g, from, to, f.outcome, f.search, f.sf, p.limit, p.offset)
				if err != nil {
					t.Fatalf("%s %+v %+v: the reference query: %v", by, f, p, err)
				}
				if d := sameSessions(got, want); d != "" || gotMore != wantMore {
					t.Fatalf("by %s, filters %+v, page %+v: more %v (want %v); %s", by, f, p, gotMore, wantMore, d)
				}
				checked += len(got)
			}
		}
	}
	if checked < 2000 { // a test that compares empty lists proves nothing
		t.Fatalf("only %d sessions were compared", checked)
	}
	// periods that start or end in the middle of sessions: a session is cut at the edge of the period, in both queries
	for _, per := range []struct{ from, to time.Time }{{from.Add(2 * 24 * time.Hour), to.Add(-2 * 24 * time.Hour)}, {stepsT0.Add(-90 * time.Minute), to}, {from, stepsT0.Add(-3*24*time.Hour - 17*time.Minute)}} {
		for _, by := range []string{"provider", "server", "tool"} {
			for _, outcome := range []string{"", "refused"} {
				got, gotMore, err := a.sessions(ctx, by, sessionGroups[by], per.from, per.to, outcome, "", sessionFilter{}, 100000, 0)
				if err != nil {
					t.Fatalf("%s %v: %v", by, per, err)
				}
				want, wantMore, err := refWideSessions(a, by, sessionGroups[by], per.from, per.to, outcome, "", sessionFilter{}, 100000, 0)
				if err != nil {
					t.Fatalf("%s %v: the reference query: %v", by, per, err)
				}
				if d := sameSessions(got, want); d != "" || gotMore != wantMore || (outcome == "" && len(got) == 0) {
					t.Fatalf("by %s, period %v to %v, outcome %q: %d sessions; %s", by, per.from, per.to, outcome, len(got), d)
				}
			}
		}
	}
	// a period that is empty and one with a single instant
	if got, more, err := a.sessions(ctx, "tool", sessionGroups["tool"], to, to.Add(time.Hour), "", "", sessionFilter{}, 10, 0); err != nil || len(got) != 0 || more {
		t.Errorf("an empty period: %v %v %v", got, more, err)
	}
}

type logRow struct {
	at    time.Time
	attrs rec
}

// insertLogs writes the records in one statement (see insertLog).
func insertLogs(t *testing.T, a *Audit, rows []logRow) {
	t.Helper()
	vals := make([]string, len(rows))
	for i, r := range rows {
		var kv []string
		for _, k := range slices.Sorted(maps.Keys(r.attrs)) {
			kv = append(kv, sq(k)+":"+sq(r.attrs[k]))
		}
		vals[i] = fmt.Sprintf("('%s', {%s})", r.at.UTC().Format("2006-01-02 15:04:05.000000000"), strings.Join(kv, ","))
	}
	if _, err := a.DB.ExecContext(context.Background(), "INSERT INTO otel_logs (Timestamp, LogAttributes) VALUES "+strings.Join(vals, ",")); err != nil {
		t.Fatal(err)
	}
}

// hostileNames are tool names that grow when they are written: quotes and backslashes are two characters in the tuple and three more in
// the URL, a newline and the letters outside ASCII (two, three and four bytes) are escapes too.
func hostileNames(tag string, n, size int) []string {
	unit := []string{"'", `\`, "\n", "\"", "\t", "é", "日", "\U0001F600", "%", "&", "=", "+", " ", "x"}
	out := make([]string, n)
	for i := range out {
		var b strings.Builder
		for j := 0; b.Len() < size; j++ {
			b.WriteString(unit[(i*7+j*3+j/5)%len(unit)])
		}
		out[i] = fmt.Sprintf("%s%03d:%s", tag, i, b.String())
	}
	return out
}

// The keys of a page are sent in as many queries as their size asks for: whatever the names are, the parameter that ClickHouse reads (the page
// as the URL has it) is under its 128 KiB, a key that is too long alone is hashed with the long keys that follow it, and no key is lost.
func TestKeyRun(t *testing.T) {
	var keys []sessionKey
	add := func(names ...string) {
		for _, n := range names {
			keys = append(keys, sessionKey{grp: "crm · " + n, ingress: "private", pact: "ana@example.com", from: int64(len(keys)) * 1e9, to: int64(len(keys))*1e9 + 5})
		}
	}
	add(hostileNames("m", 60, 700)...)    // 200 of these do not fit one query
	add(hostileNames("l", 30, 12_000)...) // a few to a query
	add(hostileNames("h", 2, 300_000)...) // alone over the budget: hashed, together
	add(hostileNames("k", 5, 3_000)...)
	add(strings.Repeat("'", 70_000)) // 140 KiB in the tuple
	add(hostileNames("s", 80, 40)...)
	keys = append(keys, sessionKey{grp: "crm · tool", ingress: "public", pact: strings.Repeat("\\", 100_000), from: 1, to: 2}) // an actor that is too long for the text of the query
	g := sessionGroups["tool"]
	rest, queries, hashedKeys := keys, 0, 0
	for len(rest) > 0 {
		n, hashed := keyRun(rest, sessionsDetailChunk)
		if n < 1 || n > sessionsDetailChunk {
			t.Fatalf("a run of %d keys", n)
		}
		for _, k := range rest[:n] {
			if p, q := keyCost(k); (p > sessionsParamBytes || q > sessionsQueryBytes) != hashed {
				t.Fatalf("a key of %d and %d bytes is in a run that hashed=%v", p, q, hashed)
			}
		}
		if hashed {
			hashedKeys += n
		} else {
			tuples, sconds := pageKeys(rest[:n], g)
			// what clickhouse-go sends: the parameter in the URL, form-encoded
			if size := len(url.Values{"param_page": {"[" + strings.Join(tuples, ",") + "]"}}.Encode()); size >= 128<<10 {
				t.Fatalf("a run of %d keys is %d bytes in the URL (ClickHouse stops at %d)", n, size, 128<<10)
			}
			if size := len(strings.Join(sconds, " OR ")); size >= 256<<10 {
				t.Fatalf("a run of %d keys has %d bytes of conditions", n, size)
			}
		}
		queries++
		rest = rest[n:]
	}
	// two names of 300,000 bytes, the one of 70,000 quotes, and the actor of 100,000 backslashes
	if hashedKeys != 4 || queries < 8 {
		t.Fatalf("%d keys hashed (want 4), %d queries: the long keys were not split", hashedKeys, queries)
	}
	short := make([]sessionKey, sessionsMaxLimit+5)
	if n, hashed := keyRun(short, sessionsDetailChunk); n != sessionsDetailChunk || hashed {
		t.Fatalf("short keys: %d, hashed %v", n, hashed)
	}
	if n, _ := keyRun(short, 1000); n < 1000-1 && n != len(short) {
		t.Fatalf("a run of the CSV is %d keys", n)
	}
}

// A list that takes many detail queries (the CSV) holds the slot of its console: a second one waits until the first ends, and a request that ends
// while it waits leaves at once, without taking the slot (issue 816).
func TestExportSlotsOneAtATime(t *testing.T) {
	slots := make(exportSlots, 1)
	first, err := slots.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := slots.acquire(gone); err == nil {
		t.Fatal("a request that has ended took the slot")
	}
	first()
	if _, err := slots.acquire(gone); err == nil { // the slot is free now: a request that has ended still does not take it
		t.Fatal("a request that has ended took the free slot")
	}
	first, _ = slots.acquire(context.Background())
	got := make(chan func())
	go func() {
		release, err := slots.acquire(context.Background())
		if err != nil {
			t.Error(err)
		}
		got <- release
	}()
	select {
	case <-got:
		t.Fatal("the second export ran while the first held the slot")
	case <-time.After(50 * time.Millisecond):
	}
	first()
	select {
	case release := <-got:
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("the second export did not run after the first ended")
	}
	if release, err := slots.acquire(context.Background()); err != nil { // the slot is free again
		t.Fatal(err)
	} else {
		release()
	}
}

// A run of hashed keys has a budget for the text of its query too (issue 815): the actors of the keys are in the conditions, so 200 keys with
// actors over 1.2 KiB must be split, and the text of every query stays under max_query_size (256 KiB). With short actors the run is unchanged.
func TestKeyRunHashedTextBudget(t *testing.T) {
	g := sessionGroups["tool"]
	build := func(n int, actor func(i int) string) []sessionKey {
		keys := make([]sessionKey, n)
		for i := range keys {
			keys[i] = sessionKey{grp: "crm · " + hostileNames("h", 1, 300_000)[0], ingress: "private", pact: actor(i), from: int64(i) * 1e9, to: int64(i)*1e9 + 5, hash: uint64(i)}
		}
		return keys
	}
	for _, c := range []struct {
		name      string
		actor     func(int) string
		oneRun    bool // the 200 keys are one query
		splitInto int  // at least this many queries when not one run
	}{
		{"short actors", func(int) string { return "ana@example.com" }, true, 0},
		{"no actor", func(int) string { return "" }, true, 0},
		{"actors of 1.3 KiB with quotes", func(i int) string { return strings.Repeat("'", 1300) + fmt.Sprint(i) }, false, 2},
		{"actors of the limit, all quotes", func(i int) string { return strings.Repeat("'", sessionsHashActor) }, false, 10},
		{"actors over the limit are left out", func(i int) string { return strings.Repeat("\\", 100_000) }, true, 0},
		{"each actor different and long", func(i int) string { return fmt.Sprintf("agent-%03d-%s", i, strings.Repeat("é", 1900)) }, false, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			rest, queries, total := build(200, c.actor), 0, 0
			for len(rest) > 0 {
				n, hashed := keyRun(rest, sessionsDetailChunk)
				if !hashed || n < 1 {
					t.Fatalf("run of %d keys, hashed %v", n, hashed)
				}
				_, sconds := hashedConds(rest[:n], g)
				if size := len(strings.Join(sconds, " OR ")); size >= sessionsQueryBytes { // the budget (128 KiB) is under max_query_size (256 KiB)
					t.Fatalf("a run of %d hashed keys has %d bytes of conditions (budget %d, max_query_size %d)", n, size, sessionsQueryBytes, 256<<10)
				}
				if c.name == "actors of 1.3 KiB with quotes" || c.name == "short actors" { // the actors under the limit are all in the conditions
					if got := strings.Count(strings.Join(sconds, " "), "(actor = "); got != n {
						t.Fatalf("%d conditions for %d keys", got, n)
					}
				}
				queries, total, rest = queries+1, total+n, rest[n:]
			}
			if total != 200 {
				t.Fatalf("%d keys in the runs, want 200", total)
			}
			if c.oneRun && queries != 1 {
				t.Fatalf("%d queries, want 1", queries)
			}
			if !c.oneRun && queries < c.splitInto {
				t.Fatalf("%d queries, want at least %d", queries, c.splitInto)
			}
		})
	}
	// a hashed key that is the last of its kind and the only key
	if n, hashed := keyRun(build(1, func(int) string { return "x" }), sessionsDetailChunk); n != 1 || !hashed {
		t.Fatalf("one key: %d, %v", n, hashed)
	}
}

// A tool name that is too long to send in a query, or that grows when it is written, does not fail the list: the sessions are the ones of the
// query of the release before, the sums are right, the card fields are cleared only for the sessions whose key was not sent, and the CSV has them all.
func TestStepsWideHostileNames(t *testing.T) {
	a := stepsDB(t)
	names := slices.Concat(hostileNames("s", 6, 40), hostileNames("m", 60, 700), hostileNames("l", 40, 12_000), hostileNames("h", 2, 150_000), hostileNames("k", 3, 1_000))
	var batch []logRow
	for i, n := range names {
		at := stepsT0.Add(time.Duration(i) * time.Minute)
		batch = append(batch, logRow{at, gwMCP("crm", n, "tools/call", fmt.Sprintf("user%d@example.com", i%5), "200", nil)})
		if i%9 == 0 { // a refused call in a session of two steps
			batch = append(batch, logRow{at.Add(time.Second), gwMCP("crm", n, "tools/call", fmt.Sprintf("user%d@example.com", i%5), "403", rec{"ambit.refusal": "no-rule"})})
		}
	}
	insertLogs(t, a, batch)
	ctx := context.Background()
	from, to := stepsT0.Add(-time.Hour), stepsT0.Add(12*time.Hour)
	g := sessionGroups["tool"]
	for _, f := range []struct {
		outcome string
		sf      sessionFilter
	}{{"", sessionFilter{}}, {"refused", sessionFilter{}}, {"", sessionFilter{Server: "crm"}}} {
		got, more, err := a.sessions(ctx, "tool", g, from, to, f.outcome, "", f.sf, 200, 0)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		want, wantMore, err := refWideSessions(a, "tool", g, from, to, f.outcome, "", f.sf, 200, 0)
		if err != nil {
			t.Fatalf("%+v: the reference query: %v", f, err)
		}
		if d := sameSessions(got, want); d != "" || more != wantMore || (f.outcome == "" && len(got) != len(names)) {
			t.Fatalf("%+v: %d sessions (%d seeded), more %v (want %v); %s", f, len(got), len(names), more, wantMore, d)
		}
	}
	mux := stepsMux(a)
	ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=tool&limit=200", 200)
	if len(ans.Sessions) != len(names) || !ans.CardFieldsMissing {
		t.Fatalf("%d sessions (want %d), cardFieldsMissing %v (the two names of 150,000 bytes have no card fields)", len(ans.Sessions), len(names), ans.CardFieldsMissing)
	}
	long, cards := 0, 0
	for _, s := range ans.Sessions {
		if s.Steps < 1 || s.ToolCalls != s.Steps {
			t.Fatalf("a session with %d steps and %d tool calls: %.80q", s.Steps, s.ToolCalls, s.Value)
		}
		if s.Guard == nil {
			long++
			if len(s.Value) < 100_000 {
				t.Errorf("a session of %d bytes has no card fields", len(s.Value))
			}
		} else {
			cards++
		}
	}
	if long != 2 || cards != len(names)-2 {
		t.Errorf("%d sessions without card fields, %d with; want 2 and %d", long, cards, len(names)-2)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/sessions?"+stepsDay+"&by=tool&format=csv", nil))
	for _, tag := range []string{"s005:", "m059:", "l039:", "h000:", "h001:", "k002:"} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), tag) {
			t.Fatalf("csv: %d, %d bytes, no %s", w.Code, w.Body.Len(), tag)
		}
	}
}
