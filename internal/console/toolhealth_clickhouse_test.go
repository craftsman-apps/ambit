package console

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"testing"
	"time"
)

// The Tool health and Most refused cards on a real ClickHouse (see savings_clickhouse_test.go for how to run these; scratch database
// "tool_health"). The numbers of Tool health equal Usage for the same filters; a row of Most refused opens a Sessions list with the
// same number of sessions.

type toolHealthAnswer struct {
	From, To     time.Time
	Days         int
	CountedSince string
	Filters      string
	Totals       ToolHealthTotals
	Tools        []ToolHealthRow
}

type mostRefusedAnswer struct {
	From, To time.Time
	Days     int
	Filling  bool
	Refused  uint64
	Rows     []MostRefusedRow
}

func cardsDB(t *testing.T) *Audit {
	t.Helper()
	a := clickhouseTestDB(t, "tool_health")
	ctx := context.Background()
	// The steps view first, with a cutover that takes every record: EnsureSummaries would create it with "now" as the cutover.
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	return a
}

func toolStep(t *testing.T, a *Audit, at time.Time, email, server, tool, status string, extra rec) {
	t.Helper()
	insertLog(t, a, at, gwMCP(server, tool, "tools/call", email, status, extra))
}

// For a seeded period and any filter of Usage, the calls, failed and refused of a tool in the card equal the Usage numbers by tool.
func TestCardsToolHealthEqualsUsage(t *testing.T) {
	a := cardsDB(t)
	ctx := context.Background()
	from, to := usageSeed(t, a)
	d2 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	// More tool calls on day 2: a failed one (slow), a failed one of a person with no email, a slow one that worked.
	toolStep(t, a, d2.Add(20*time.Second), "bob@example.com", "github", "create_issue", "502", rec{"error": "upstream failed", "duration": "2500ms"})
	insertLog(t, a, d2.Add(21*time.Second), gwMCP("github", "create_issue", "tools/call", "", "500", rec{"error": "upstream failed", "jwt.sub": "sub-x", "duration": "40ms"}))
	toolStep(t, a, d2.Add(22*time.Second), "ana@example.com", "time", "get_current_time", "200", rec{"duration": "11000ms", "ambit.ingress": "public"})
	mux := stepsMux(a)
	for _, filter := range []string{"", "server=github", "server=time", "tool=create_issue", "email=bob@example.com", "email=ana@example.com", "group=eng", "agent=grok-bot", "ingress=public", "ingress=private"} {
		path := "/api/sessions/tool-health?top=100&" + qperiod(csvDate(from), csvDate(to)) + "&" + filter
		card := getJSON[toolHealthAnswer](t, mux, path, 200)
		f, err := usageFilter(mustQuery(filter))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := a.UsageDimRows(ctx, "tool", from, to.AddDate(0, 0, -1), f)
		if err != nil {
			t.Fatal(err)
		}
		usage, _ := aggregateBreakdown(rows, "tool", 1000, nil)
		var calls, failed uint64
		byTool := map[[2]string]UsageBreakdownRow{}
		for _, u := range usage {
			byTool[[2]string{u.Server, u.Name}] = u
			calls += u.Requests
			failed += u.Failed
		}
		if card.Totals.Tools != len(usage) || card.Totals.Calls != calls || card.Totals.Failed != failed {
			t.Errorf("filter %q: card totals %+v, Usage %d tools, %d calls, %d failed", filter, card.Totals, len(usage), calls, failed)
		}
		for _, r := range card.Tools {
			u, ok := byTool[[2]string{r.Server, r.Tool}]
			if !ok || r.Calls != u.Requests || r.Failed != u.Failed || r.Refused != u.Refused {
				t.Errorf("filter %q, %s/%s: card %d calls, %d failed, %d refused; Usage %+v", filter, r.Server, r.Tool, r.Calls, r.Failed, r.Refused, u)
			}
			delete(byTool, [2]string{r.Server, r.Tool})
		}
		for k, u := range byTool { // a tool that Usage counts as failed is in the card
			if u.Failed > 0 {
				t.Errorf("filter %q: %v failed %d times in Usage and is not in the card", filter, k, u.Failed)
			}
		}
	}
	// The one tool with failures, in numbers: github create_issue has 4 calls (ok, refused, failed, failed), 2 failed by 2 people (bob and sub-x).
	card := getJSON[toolHealthAnswer](t, mux, "/api/sessions/tool-health?"+qperiod(csvDate(from), csvDate(to)), 200)
	if len(card.Tools) == 0 || card.Tools[0].Server != "github" || card.Tools[0].Tool != "create_issue" || card.Tools[0].Calls != 4 || card.Tools[0].Failed != 2 ||
		card.Tools[0].Refused != 1 || card.Tools[0].PeopleAffected != 2 || card.Tools[0].Over2s != 1 {
		t.Errorf("card: %+v", card.Tools)
	}
	if card.Filters != "none" || card.CountedSince == "" || card.Days != 2 {
		t.Errorf("card header: %+v", card)
	}
}

func mustQuery(s string) url.Values { v, _ := url.ParseQuery(s); return v }

// Shares on a set with known values, the buckets at exactly 2 s and 10 s, the day edges, and 24 h against 7 d.
func TestCardsToolHealthSharesBucketsAndDays(t *testing.T) {
	a := cardsDB(t)
	now := time.Now().UTC()
	today := usageDay(now)
	yesterday := today.AddDate(0, 0, -1)
	at := func(ms int) string { return fmt.Sprintf("%dms", ms) }
	// slow/export: 8 calls. Durations 1999, 2000 (not over 2 s), 2001, 9999, 10000 (over 2 s, not over 10 s), 10001, a refused 3 ms call and a failed call of a person
	// with no email. The first two are at the first and the last nanosecond of yesterday; one failed call of 5000 ms is in the last nanosecond of the day before.
	toolStep(t, a, yesterday, "p1@example.com", "slow", "export", "200", rec{"duration": at(1999)})
	toolStep(t, a, today.Add(-time.Nanosecond), "p1@example.com", "slow", "export", "200", rec{"duration": at(2000)})
	toolStep(t, a, today, "p1@example.com", "slow", "export", "500", rec{"duration": at(2001), "error": "boom"})
	toolStep(t, a, today, "p2@example.com", "slow", "export", "200", rec{"duration": at(9999)})
	toolStep(t, a, today, "p1@example.com", "slow", "export", "500", rec{"duration": at(10000), "error": "boom"})
	toolStep(t, a, today, "p2@example.com", "slow", "export", "200", rec{"duration": at(10001)})
	toolStep(t, a, today, "p2@example.com", "slow", "export", "403", rec{"duration": at(3), "ambit.refusal": "no-rule"})
	insertLog(t, a, today, gwMCP("slow", "export", "tools/call", "", "500", rec{"jwt.sub": "sub-9", "error": "boom", "duration": at(100)}))
	toolStep(t, a, yesterday.Add(-time.Nanosecond), "p3@example.com", "slow", "export", "500", rec{"duration": at(5000), "error": "boom"})
	// once/only: one call, failed. fine/ping: 3 fast calls that worked. refused/x: 2 refused calls.
	toolStep(t, a, today, "p3@example.com", "once", "only", "500", rec{"duration": at(50), "error": "boom"})
	for i := 0; i < 3; i++ {
		toolStep(t, a, today, "p3@example.com", "fine", "ping", "200", rec{"duration": at(20)})
	}
	for i := 0; i < 2; i++ {
		toolStep(t, a, today, "p3@example.com", "refused", "x", "403", rec{"duration": at(2), "ambit.refusal": "no-rule"})
	}
	mux := stepsMux(a)

	h24 := getJSON[toolHealthAnswer](t, mux, "/api/sessions/tool-health?period=24h", 200)
	if h24.Days != 2 || !h24.From.Equal(yesterday) || !h24.To.Equal(today.AddDate(0, 0, 1)) {
		t.Errorf("24h is yesterday and today: %+v", h24)
	}
	var export ToolHealthRow
	for _, r := range h24.Tools {
		if r.Tool == "export" {
			export = r
		}
	}
	// 8 calls in 24 h: failed 3 (2001, 10000, the person with no email), refused 1, over 2 s: 2001, 9999, 10000, 10001 = 4, over 10 s: 10001 = 1,
	// people with a failed call: p1 and sub-9.
	if export.Calls != 8 || export.Failed != 3 || export.Refused != 1 || export.Over2s != 4 || export.Over10s != 1 || export.PeopleAffected != 2 {
		t.Errorf("24h export: %+v", export)
	}
	if export.FailedShare != 3.0/8 || export.RefusedShare != 1.0/8 || export.Over2sShare != 4.0/8 || export.Over10sShare != 1.0/8 {
		t.Errorf("shares: %+v", export)
	}
	// The totals: export 8, once 1, ping 3, x 2 = 14 calls in 4 tools; 4 failed. The healthy tool and the refused-only tool are not rows.
	if h24.Totals != (ToolHealthTotals{Tools: 4, Calls: 14, Failed: 4}) {
		t.Errorf("24h totals %+v", h24.Totals)
	}
	names := []string{}
	for _, r := range h24.Tools {
		names = append(names, r.Server+"/"+r.Tool)
	}
	if !reflect.DeepEqual(names, []string{"slow/export", "once/only"}) {
		t.Errorf("rows %v", names)
	}
	if once := h24.Tools[1]; once.Calls != 1 || once.Failed != 1 || once.PeopleAffected != 1 {
		t.Errorf("a tool with one call: %+v", once)
	}
	// 7 days: the failed call of the day before yesterday is in, and the people with a failed call are p1, sub-9 and p3.
	h7 := getJSON[toolHealthAnswer](t, mux, "/api/sessions/tool-health?period=7d", 200)
	for _, r := range h7.Tools {
		if r.Tool == "export" && (r.Calls != 9 || r.Failed != 4 || r.Over2s != 5 || r.PeopleAffected != 3) {
			t.Errorf("7d export: %+v", r)
		}
	}
	if h7.Totals.Calls != 15 || h24.Totals.Calls == h7.Totals.Calls {
		t.Errorf("24h and 7d give the same count: %+v %+v", h24.Totals, h7.Totals)
	}
	// A filter on one server: the others are not counted.
	if one := getJSON[toolHealthAnswer](t, mux, "/api/sessions/tool-health?period=24h&server=once", 200); one.Totals.Calls != 1 || len(one.Tools) != 1 {
		t.Errorf("server filter: %+v", one)
	}
	// Nothing in the period: no rows and zero totals.
	if empty := getJSON[toolHealthAnswer](t, mux, "/api/sessions/tool-health?from=2020-01-01&to=2020-01-02", 200); len(empty.Tools) != 0 || empty.Totals != (ToolHealthTotals{}) {
		t.Errorf("empty period: %+v", empty)
	}
	for _, bad := range []string{"period=1y", "top=0", "top=101", "tool=ambit_abcdefghijklmnop", "key=ambit_abcdefghijklmnop"} {
		if c := codeOf(mux, "/api/sessions/tool-health?"+bad); c != 400 {
			t.Errorf("%s: %d, want 400", bad, c)
		}
	}
}

// Most refused: the rows, their people and sessions, their reasons, and the list behind each row shows the same number of sessions.
func TestCardsMostRefusedRowsAndTheirSessions(t *testing.T) {
	a := cardsDB(t)
	mux := stepsMux(a)
	t0 := stepsT0
	refused := func(at time.Time, email, server, tool, reason string, extra rec) {
		x := rec{"http.status": "403"}
		if reason != "" {
			x["ambit.refusal"] = reason
		}
		mcpStep(t, a, at, email, server, tool, with(x, extra))
	}
	// linear create_issue, no-rule: ana twice in one session and once 3 hours later (a second session), bob twice with one client session ID
	// 2 hours apart (one session), and a person with no email (a token subject only). 6 refusals, 3 people, 4 sessions.
	refused(t0, "ana@example.com", "linear", "create_issue", "no-rule", nil)
	refused(t0.Add(time.Minute), "ana@example.com", "linear", "create_issue", "no-rule", nil)
	refused(t0.Add(3*time.Hour), "ana@example.com", "linear", "create_issue", "no-rule", nil)
	refused(t0, "bob@example.com", "linear", "create_issue", "no-rule", rec{"ambit.session.client": "cs-bob"})
	refused(t0.Add(2*time.Hour), "bob@example.com", "linear", "create_issue", "no-rule", rec{"ambit.session.client": "cs-bob"})
	insertLog(t, a, t0, gwMCP("linear", "create_issue", "tools/call", "", "403", rec{"jwt.sub": "sub-z", "ambit.refusal": "no-rule"}))
	// Another reason on the same tool is another row; a call that worked (bob's session has it) is not a refusal; a call of the same tool
	// with another server is another row.
	refused(t0, "carol@example.com", "linear", "create_issue", "agent-scope", nil)
	mcpStep(t, a, t0.Add(time.Minute), "bob@example.com", "linear", "create_issue", rec{"ambit.session.client": "cs-bob"})
	refused(t0, "dan@example.com", "other", "create_issue", "no-rule", nil)
	// A refusal with no recorded reason, and a Budget 429 and a model refusal.
	refused(t0, "ana@example.com", "github", "delete_repo", "", rec{"ambit.session.client": "cs-ana"})
	llmStep(t, a, t0, "ana@example.com", "mock/echo", rec{"http.status": "429", "error": "rate limit exceeded", "ambit.limit": "group:dollars:day"})
	llmStep(t, a, t0.Add(time.Minute), "bob@example.com", "gpt-5", rec{"http.status": "403", "ambit.refusal": "no-rule"})
	llmStep(t, a, t0.Add(time.Hour), "dan@example.com", "gpt-5", rec{"http.status": "403", "ambit.refusal": "no-rule"})
	// A call with no key: it names no model and no server, so it is not a row. A tool call that worked is not a refusal.
	insertLog(t, a, t0, rec{"ambit.identity": "invalid key", "http.status": "401", "route": "ambit/llm", "url.path": "/v1/chat/completions", "error": "invalid key", "ambit.refusal": "invalid-key"})
	mcpStep(t, a, t0, "erin@example.com", "linear", "create_issue", nil)

	card := getJSON[mostRefusedAnswer](t, mux, "/api/sessions/most-refused?top=100&"+stepsDay, 200)
	if card.Days != 1 || card.Refused != 6+1+1+1+1+2 {
		t.Errorf("header: %+v", card)
	}
	type want struct {
		target, server, tool, model, reason string
		refused, people, sessions           uint64
	}
	var got []want
	for _, r := range card.Rows {
		got = append(got, want{r.Target, r.Server, r.Tool, r.Model, r.Reason, r.Refused, r.People, r.Sessions})
	}
	sort.Slice(got, func(i, j int) bool { return fmt.Sprint(got[i]) < fmt.Sprint(got[j]) })
	wants := []want{
		{"model", "", "", "gpt-5", "no-rule", 2, 2, 2},
		{"model", "", "", "mock/echo", "budget-limit", 1, 1, 1},
		{"tool", "github", "delete_repo", "", "", 1, 1, 1},
		{"tool", "linear", "create_issue", "", "agent-scope", 1, 1, 1},
		{"tool", "linear", "create_issue", "", "no-rule", 6, 3, 4},
		{"tool", "other", "create_issue", "", "no-rule", 1, 1, 1},
	}
	sort.Slice(wants, func(i, j int) bool { return fmt.Sprint(wants[i]) < fmt.Sprint(wants[j]) })
	if !reflect.DeepEqual(got, wants) {
		t.Errorf("rows:\n got %v\nwant %v", got, wants)
	}
	if card.Rows[0].Tool != "create_issue" || card.Rows[0].Refused != 6 {
		t.Errorf("the row with most refusals is first: %+v", card.Rows[0])
	}
	// Every row opens a list that shows the same number of sessions as the card says, for the same days.
	for _, r := range card.Rows {
		ans := getJSON[SessionsAnswer](t, mux, "/api"+r.Address+"&limit=200", 200)
		if uint64(len(ans.Sessions)) != r.Sessions {
			t.Errorf("%s: the card says %d sessions, the list behind it %d", r.Address, r.Sessions, len(ans.Sessions))
		}
		var refusedCalls uint64
		for _, s := range ans.Sessions {
			refusedCalls += s.Refused
		}
		if refusedCalls < r.Refused { // a session may also hold refusals of other rows
			t.Errorf("%s: the list has %d refused calls, the card %d", r.Address, refusedCalls, r.Refused)
		}
	}
	// top
	if top2 := getJSON[mostRefusedAnswer](t, mux, "/api/sessions/most-refused?top=2&"+stepsDay, 200); len(top2.Rows) != 2 || top2.Refused != card.Refused {
		t.Errorf("top 2: %+v", top2)
	}
	// The list filter: one step has the outcome and all the filters. The session of bob has a refused call to linear and an allowed one: it is in the list of the
	// refused row once, and ana's session with github is not in it.
	byTool := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&server=github&tool=create_issue&outcome=refused", 200)
	if len(byTool.Sessions) != 0 {
		t.Errorf("a tool that github does not have: %d sessions", len(byTool.Sessions))
	}
	if n := len(getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&server=linear&tool=create_issue&limit=200", 200).Sessions); n != 6 {
		t.Errorf("sessions that called linear create_issue with any outcome: %d, want 6 (the four, carol and erin; bob's is one of the four)", n)
	}
	if n := len(getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&outcome=refused&reason=none&limit=200", 200).Sessions); n != 1 {
		t.Errorf("reason=none: %d sessions, want 1", n)
	}
	if n := len(getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&outcome=refused&model=gpt-5&limit=200", 200).Sessions); n != 2 {
		t.Errorf("model=gpt-5: %d sessions, want 2", n)
	}
	if n := len(getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&outcome=refused&reason=budget-limit&limit=200", 200).Sessions); n != 1 {
		t.Errorf("reason=budget-limit: %d sessions, want 1", n)
	}
	// A list with only an outcome behaves as before the filters existed.
	if n := len(getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&outcome=refused&limit=200", 200).Sessions); n < 8 {
		t.Errorf("outcome=refused: %d sessions", n)
	}
	for _, bad := range []string{"top=0", "period=1y", "from=2026-12-02&to=2026-12-01"} {
		if c := codeOf(mux, "/api/sessions/most-refused?"+bad); c != 400 {
			t.Errorf("%s: %d, want 400", bad, c)
		}
	}
	if c := codeOf(mux, "/api/sessions?"+stepsDay+"&tool=ambit_abcdefghijklmnop"); c != 400 {
		t.Errorf("a key as a tool filter: %d, want 400", c)
	}
}

// A refusal just before UTC midnight counts for its own day and not for the next: the days of the card are the days of the list.
func TestCardsMostRefusedDayEdges(t *testing.T) {
	a := cardsDB(t)
	mux := stepsMux(a)
	midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{midnight.Add(-time.Nanosecond), midnight} {
		mcpStep(t, a, at, "ana@example.com", "linear", "create_issue", rec{"http.status": "403", "ambit.refusal": "no-rule"})
	}
	for day, want := range map[string]uint64{"from=2026-12-01&to=2026-12-02": 1, "from=2026-12-02&to=2026-12-03": 1, "from=2026-12-01&to=2026-12-03": 2} {
		card := getJSON[mostRefusedAnswer](t, mux, "/api/sessions/most-refused?"+day, 200)
		if card.Refused != want {
			t.Errorf("%s: %d refused, want %d", day, card.Refused, want)
		}
	}
}

// Both cards count a person by one rule (issues 800 and 945): the email, else the token subject, whatever agent or key made the call. Seven
// callers each fail one call and are refused one call of their own tool; People of Most refused and People affected of Tool health must be the
// same number, and the number the rule says. The last case is a person who was erased (their rows deleted from the three tables), next to one
// who was not.
func TestCardsCountPeopleByOneRule(t *testing.T) {
	a := cardsDB(t)
	ctx := context.Background()
	t0 := stepsT0
	callers := []struct {
		name  string
		email string
		extra rec
		want  uint64
	}{
		{"agent", "", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-agent"}, 1},                           // an agent with a token subject and no email
		{"key", "", rec{"ambit.key_id": "aaaaaaaaaaaa", "ambit.identity": "key", "jwt.sub": "sub-key"}, 1}, // a key with a token subject and no email
		{"email", "ana@example.com", nil, 1},
		{"email and agent", "bea@example.com", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-bea"}, 1}, // the email decides, not the agent or the subject
		{"subject", "", rec{"jwt.sub": "sub-only"}, 1},                                                  // a token subject, no email, no agent, no key
		{"none", "", nil, 0}, // no email and no subject
		{"erased", "gone@example.com", rec{"jwt.sub": "sub-gone"}, 1},
	}
	for i, c := range callers {
		tool := "t-" + c.name
		at := t0.Add(time.Duration(i) * time.Hour)
		insertLog(t, a, at, gwMCP("crm", tool, "tools/call", c.email, "502", with(rec{"error": "upstream failed"}, c.extra)))
		insertLog(t, a, at.Add(time.Second), gwMCP("crm", tool, "tools/call", c.email, "403", with(rec{"ambit.refusal": "no-rule"}, c.extra)))
	}
	// Two calls of ana@example.com with different token subjects on the same tool must count as one person: the rule is the
	// email first, so a subject-first count gives three people for t-email.
	insertLog(t, a, t0.Add(8*time.Hour), gwMCP("crm", "t-email", "tools/call", "ana@example.com", "502", rec{"error": "upstream failed", "jwt.sub": "sub-ana-1"}))
	insertLog(t, a, t0.Add(8*time.Hour+time.Second), gwMCP("crm", "t-email", "tools/call", "ana@example.com", "403", rec{"ambit.refusal": "no-rule", "jwt.sub": "sub-ana-2"}))
	// the erased person's tool also has a call of a person who stays and a subject-only call of the erased person (an agent
	// call with no email); then EraseSteps deletes the erased person's Sessions rows, and the raw records and daily table too
	at := t0.Add(10 * time.Hour)
	insertLog(t, a, at, gwMCP("crm", "t-erased", "tools/call", "stays@example.com", "502", rec{"error": "upstream failed"}))
	insertLog(t, a, at.Add(time.Second), gwMCP("crm", "t-erased", "tools/call", "stays@example.com", "403", rec{"ambit.refusal": "no-rule"}))
	insertLog(t, a, at.Add(2*time.Second), gwMCP("crm", "t-erased", "tools/call", "", "502", rec{"error": "upstream failed", "ambit.agent": "grok-bot", "jwt.sub": "sub-gone"}))
	insertLog(t, a, at.Add(3*time.Second), gwMCP("crm", "t-erased", "tools/call", "", "403", rec{"ambit.refusal": "no-rule", "ambit.agent": "grok-bot", "jwt.sub": "sub-gone"}))
	cs := ClickHouseCaptureStore{DB: a.DB}
	goneSubjects, err := cs.FindErasedSubjects(ctx, "gone@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := cs.EraseSteps(ctx, "gone@example.com", goneSubjects); err != nil || n != 4 {
		t.Fatalf("EraseSteps: %d rows (%v), want 4 (email and subject-only rows)", n, err)
	}
	for _, stmt := range []string{
		"ALTER TABLE otel_logs DELETE WHERE LogAttributes['jwt.email'] = 'gone@example.com' OR LogAttributes['jwt.sub'] = 'sub-gone' SETTINGS mutations_sync = 2",
		"ALTER TABLE " + callsTable + " DELETE WHERE email = 'gone@example.com' OR subject = 'sub-gone' SETTINGS mutations_sync = 2",
	} {
		if _, err := a.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	mux := stepsMux(a)
	health := getJSON[toolHealthAnswer](t, mux, "/api/sessions/tool-health?top=100&"+stepsDay, 200)
	refused := getJSON[mostRefusedAnswer](t, mux, "/api/sessions/most-refused?top=100&"+stepsDay, 200)
	for _, c := range callers {
		tool := "t-" + c.name
		var h, r []uint64
		for _, x := range health.Tools {
			if x.Tool == tool {
				h = append(h, x.PeopleAffected)
			}
		}
		for _, x := range refused.Rows {
			if x.Tool == tool {
				r = append(r, x.People)
			}
		}
		if len(h) != 1 || len(r) != 1 {
			t.Fatalf("%s: %d rows in Tool health, %d in Most refused", tool, len(h), len(r))
		}
		want := c.want
		if c.name == "erased" {
			want = 1 // only the person who stays: the erased person's rows (email and subject-only) are gone from both tables
		}
		if h[0] != want || r[0] != want {
			t.Errorf("%s: Tool health counts %d people, Most refused %d, the rule says %d", tool, h[0], r[0], want)
		}
	}
}
