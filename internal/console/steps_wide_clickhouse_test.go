package console

import (
	"context"
	"fmt"
	"maps"
	"math/rand"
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
	from, to := stepsT0.Add(-7*24*time.Hour), stepsT0.Add(24*time.Hour)
	insertLogs(t, a, batch)
	var n uint64
	if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n < 500 {
		t.Fatalf("%d steps seeded: %v", n, err)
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

// A page of sessions with long names is read in several detail queries: no query takes more keys than the limit, none is empty, and no key is lost.
func TestDetailChunk(t *testing.T) {
	long := strings.Repeat("x", 700)
	var keys []sessionKey
	for i := range 200 {
		keys = append(keys, sessionKey{grp: fmt.Sprintf("crm · %s%03d", long, i), ingress: "private", pact: "ana@example.com"})
	}
	n, parts := 0, 0
	for rest := keys; len(rest) > 0; parts++ {
		c := detailChunk(rest)
		if c < 1 || c > sessionsDetailChunk {
			t.Fatalf("chunk of %d keys", c)
		}
		n, rest = n+c, rest[c:]
	}
	if n != 200 || parts < 4 {
		t.Fatalf("%d keys in %d queries; long names must be split", n, parts)
	}
	short := make([]sessionKey, sessionsMaxLimit+5)
	if c := detailChunk(short); c < 1 || c > sessionsDetailChunk {
		t.Fatalf("short keys: chunk of %d", c)
	}
	if detailChunk(nil) != 0 {
		t.Fatal("no keys, no chunk")
	}
}
