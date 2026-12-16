package console

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The steps table and the Sessions API on a real ClickHouse (see savings_clickhouse_test.go for how to run these; they use the
// scratch database "steps_test"). TestStepsAdminOnly needs no ClickHouse for the refusals.

var stepsEpoch = "1970-01-01 00:00:00" // a view with this cutover takes every record, so a test can seed records of any time

func stepsDB(t *testing.T) *Audit {
	t.Helper()
	a := clickhouseTestDB(t, "steps_test")
	if err := ensureStepsAt(context.Background(), a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	return a
}

func stepsMux(a *Audit) *http.ServeMux {
	mux := http.NewServeMux()
	a.registerSteps(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "admin@example.com", Role: RoleAdmin})
		}
	})
	return mux
}

func getJSON[T any](t *testing.T, mux http.Handler, path string, want int) T {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	if rec.Code != want {
		t.Fatalf("GET %s: %d %s, want %d", path, rec.Code, rec.Body, want)
	}
	var v T
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return v
}

func qperiod(from, to string) string {
	return "from=" + url.QueryEscape(from) + "&to=" + url.QueryEscape(to)
}

const stepsDay = "from=2026-12-01&to=2026-12-02"

var stepsT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// mcpStep and llmStep write one gateway record of a call; extra adds attributes (the session ones, an agent, a key).
func mcpStep(t *testing.T, a *Audit, at time.Time, email, server, tool string, extra rec) {
	t.Helper()
	insertLog(t, a, at, gwMCP(server, tool, "tools/call", email, "200", extra))
}

func llmStep(t *testing.T, a *Audit, at time.Time, email, model string, extra rec) {
	t.Helper()
	insertLog(t, a, at, gwLLM(model, email, "200", extra))
}

func codeOf(mux http.Handler, path string) int {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec.Code
}

func sessionCount(ans SessionsAnswer, value string) (n, steps int) {
	for _, s := range ans.Sessions {
		if s.Value == value {
			n++
			steps += int(s.Steps)
		}
	}
	return
}

// The view fills the table, with the same calls and the same outcome classes as Usage and Audit: a protocol message is not a
// step, and the counts of refused and failed calls equal the Audit counts for the same period and filter (the way Usage does it).
func TestStepsMatchAudit(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	from, to := usageSeed(t, a)
	count := func(where string) (n, refused, failed uint64) {
		q := "SELECT count(), countIf(outcome = 'refused'), countIf(outcome = 'failed') FROM " + stepsTable + " WHERE " + where
		if err := a.DB.QueryRowContext(ctx, q).Scan(&n, &refused, &failed); err != nil {
			t.Fatal(err)
		}
		return
	}
	if n, refused, failed := count("1"); n != 15 || refused != 5 || failed != 1 { // the 15 calls that Usage counts: not tools/list, not the guard record
		t.Errorf("steps: %d calls, %d refused, %d failed; want 15, 5, 1", n, refused, failed)
	}
	var protocol uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'get_current_time' AND kind = 'mcp' AND outcome = 'ok'").Scan(&protocol); err != nil || protocol != 0 {
		t.Errorf("a tools/list message is a step: %d %v", protocol, err)
	}
	for _, f := range []struct {
		where string
		cf    CallFilter
	}{
		{"1", CallFilter{}}, {"email = 'bob@example.com'", CallFilter{}}, {"server = 'github'", CallFilter{Server: "github"}}, {"server = 'time'", CallFilter{Server: "time"}},
		{"tool = 'create_issue'", CallFilter{Tool: "create_issue"}}, {"key_id = 'aaaaaaaaaaaa'", CallFilter{Key: "aaaaaaaaaaaa"}}, {"agent = 'grok-bot'", CallFilter{Agent: "grok-bot"}},
		{"ingress = 'public'", CallFilter{Ingress: "public"}}, {"identity = 'key'", CallFilter{Identity: "key"}}, {"model = 'gpt-4o'", CallFilter{Model: "gpt-4o"}},
	} {
		n, refused, failed := count(f.where)
		email := ""
		if strings.HasPrefix(f.where, "email = ") {
			email = "bob@example.com"
		}
		cf := f.cf
		cf.CallsOnly = true
		for outcome, got := range map[string]uint64{"": n, "refused": refused, "failed": failed} {
			c := cf
			c.Outcome = outcome
			want, err := a.CountCalls(ctx, email, from, to, c)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("filter %s, outcome %q: steps %d, Audit %d", f.where, outcome, got, want)
			}
		}
	}
	// The second part of Usage's rule: the model of a call the gateway refused itself, and a guard record is not a step.
	var secret, guard uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(model = 'secret-model'), countIf(kind = 'other' AND server = 'github' AND tool = '') FROM "+stepsTable).Scan(&secret, &guard); err != nil || secret != 1 || guard != 0 {
		t.Errorf("secret-model %d, guard record %d: %v", secret, guard, err)
	}
}

// Sessions: the client session wins over the gap; the gap is 1,800 seconds (more than that starts a session); calls of another
// actor do not cut a session; the same client ID from two actors is two sessions; a call with an ID and a call without one of
// one agent do not cut each other into single steps.
func TestStepsSessionRules(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	m := func(email string, at time.Time, id string) {
		mcpStep(t, a, at, email, "github", "list", rec{"ambit.session.client": id})
	}
	// the client session wins: 2 hours apart, one ID: one session. 1 minute apart, two IDs: two sessions.
	m("long@x.com", stepsT0, "s1")
	m("long@x.com", stepsT0.Add(2*time.Hour), "s1")
	m("two@x.com", stepsT0, "p")
	m("two@x.com", stepsT0.Add(time.Minute), "q")
	// the boundary: exactly 1,800 s is one session, 1,801 s and 1,800 s + 1 ns are two
	m("g1800@x.com", stepsT0, "")
	m("g1800@x.com", stepsT0.Add(1800*time.Second), "")
	m("g1801@x.com", stepsT0, "")
	m("g1801@x.com", stepsT0.Add(1801*time.Second), "")
	m("g1800ns@x.com", stepsT0, "")
	m("g1800ns@x.com", stepsT0.Add(1800*time.Second+1), "")
	// two actors interleaved, no IDs: each is one session
	for i := 0; i < 3; i++ {
		m("ia@x.com", stepsT0.Add(time.Duration(10*i)*time.Minute), "")
		m("ib@x.com", stepsT0.Add(time.Duration(10*i+5)*time.Minute), "")
	}
	// the same client ID from two actors: two sessions, never one
	for _, who := range []string{"d1@x.com", "d2@x.com"} {
		m(who, stepsT0, "same")
		m(who, stepsT0.Add(5*time.Minute), "same")
	}
	// model calls with an ID and tool calls without, interleaved: two sessions of 3 steps
	for i := 0; i < 3; i++ {
		llmStep(t, a, stepsT0.Add(time.Duration(2*i)*time.Minute), "mix@x.com", "mock/echo", rec{"ambit.session.client": "mx"})
		m("mix@x.com", stepsT0.Add(time.Duration(2*i+1)*time.Minute), "")
	}
	ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&limit=200", 200)
	for value, want := range map[string][2]int{"long@x.com": {1, 2}, "two@x.com": {2, 2}, "g1800@x.com": {1, 2}, "g1801@x.com": {2, 2}, "g1800ns@x.com": {2, 2},
		"ia@x.com": {1, 3}, "ib@x.com": {1, 3}, "d1@x.com": {1, 2}, "d2@x.com": {1, 2}, "mix@x.com": {2, 6}} {
		if n, steps := sessionCount(ans, value); n != want[0] || steps != want[1] {
			t.Errorf("%s: %d sessions with %d steps, want %d with %d", value, n, steps, want[0], want[1])
		}
	}
	if len(ans.Sessions) != 14 {
		t.Errorf("%d sessions, want 14", len(ans.Sessions))
	}
	// by client session: the value "same" has two sessions (one for each actor), never one
	cs := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=client-session&limit=200", 200)
	if n, steps := sessionCount(cs, "same"); n != 2 || steps != 4 {
		t.Errorf("client ID 'same' from two actors: %d sessions with %d steps, want 2 with 4", n, steps)
	}
	// the session with 2 hours between two calls has its two steps and its time range
	for _, s := range ans.Sessions {
		if s.Value == "long@x.com" && (s.Start != "2026-12-01T10:00:00.000000000Z" || s.End != "2026-12-01T12:00:00.000000000Z" || s.Source != "client") {
			t.Errorf("long session: %+v", s)
		}
	}
	// the replay of the gap session ends at the gap
	for _, s := range ans.Sessions {
		if s.Value == "g1801@x.com" {
			r := getJSON[SessionAnswer](t, mux, s.Address, 200)
			if len(r.Steps) != 1 {
				t.Errorf("the replay of a session cut by the gap has %d steps, want 1", len(r.Steps))
			}
		}
		if s.Value == "g1800ns@x.com" && s.Start == "2026-12-01T10:00:00.000000000Z" {
			if r := getJSON[SessionAnswer](t, mux, s.Address, 200); len(r.Steps) != 1 {
				t.Errorf("1,800 s and 1 ns: the replay has %d steps, want 1", len(r.Steps))
			}
		}
		if s.Value == "g1800@x.com" {
			if r := getJSON[SessionAnswer](t, mux, s.Address, 200); len(r.Steps) != 2 {
				t.Errorf("1,800 s: the replay has %d steps, want 2", len(r.Steps))
			}
		}
	}
}

// Every grouping: one test for each value of by, a small set; the value ” is its own group and no step is dropped.
func TestStepsEveryGrouping(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	llmStep(t, a, stepsT0, "ana@example.com", "mock/echo", rec{"ambit.session.client": "c1"})
	mcpStep(t, a, stepsT0.Add(time.Minute), "ana@example.com", "github", "create_issue", rec{"ambit.agent": "grok-bot", "ambit.key_id": "aaaaaaaaaaaa", "ambit.session.mcp": "c2", "ambit.ingress": "public"})
	mcpStep(t, a, stepsT0.Add(2*time.Minute), "bob@example.com", "crm", "get_row", nil)
	insertLog(t, a, stepsT0.Add(3*time.Minute), rec{"gen_ai.request.model": "gpt-4o", "jwt.sub": "svc", "http.status": "200", "route": "ambit/llm", "protocol": "llm"})
	mcpStep(t, a, stepsT0.Add(4*time.Minute), "ana@example.com", "time", "get_time", rec{"ambit.agent": "grok-bot"})
	want := map[string]map[string]int{ // by -> value -> steps
		"agent-run":      {"ana@example.com": 1, "grok-bot": 2, "bob@example.com": 1, "svc": 1},
		"person":         {"ana@example.com": 3, "bob@example.com": 1, "": 1},
		"agent":          {"grok-bot": 2, "": 3},
		"key":            {"aaaaaaaaaaaa": 1, "": 4},
		"client-session": {"c1": 1, "c2": 1, "": 3},
		"provider":       {"mock": 1, "": 4},
		"server":         {"github": 1, "crm": 1, "time": 1, "": 2},
		"tool":           {"github · create_issue": 1, "crm · get_row": 1, "time · get_time": 1, " · ": 2},
	}
	// agent-run: the agent, else the key, else the person: step 2 has an agent too, so it is grok-bot's
	for by, values := range want {
		ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by="+by+"&limit=200", 200)
		got, total := map[string]int{}, 0
		for _, s := range ans.Sessions {
			got[s.Value] += int(s.Steps)
			total += int(s.Steps)
			if s.Group != by {
				t.Errorf("by %s: a row says group %q", by, s.Group)
			}
		}
		if total != 5 {
			t.Errorf("by %s: %d steps in all sessions, want 5 (no step dropped or counted twice)", by, total)
		}
		for v, n := range values {
			if got[v] != n {
				t.Errorf("by %s: value %q has %d steps, want %d (all: %v)", by, v, got[v], n, got)
			}
		}
		for _, s := range ans.Sessions { // every row can be opened
			if r := getJSON[SessionAnswer](t, mux, s.Address, 200); len(r.Steps) != int(s.Steps) {
				t.Errorf("by %s, value %q: the list says %d steps, the replay has %d", by, s.Value, s.Steps, len(r.Steps))
			}
		}
	}
	// kinds, models and servers of a row
	ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=person&limit=200", 200)
	var models, tools uint64
	for _, s := range ans.Sessions { // ana has a session on each entrance
		if s.Value == "ana@example.com" {
			models += s.ModelCalls
			tools += s.ToolCalls
		}
	}
	if models != 1 || tools != 2 {
		t.Errorf("ana: %d model calls, %d tool calls", models, tools)
	}
	// outcome and q only narrow the list
	mcpStep(t, a, stepsT0.Add(10*time.Hour), "bob@example.com", "crm", "get_row", rec{"ambit.refusal": "no-rule", "http.status": "403", "error": "denied"})
	ans = getJSON[SessionsAnswer](t, mux, "/api/sessions?from=2026-12-01&to=2026-12-02&by=person&outcome=refused", 200)
	if len(ans.Sessions) != 1 || ans.Sessions[0].Value != "bob@example.com" || ans.Sessions[0].Refused != 1 {
		t.Errorf("outcome=refused: %+v", ans.Sessions)
	}
	ans = getJSON[SessionsAnswer](t, mux, "/api/sessions?from=2026-12-01&to=2026-12-02&by=person&q=GROK", 200)
	if len(ans.Sessions) != 2 || ans.Sessions[0].Value != "ana@example.com" || ans.Sessions[1].Value != "ana@example.com" { // her two sessions with the agent (one on each entrance)
		t.Errorf("q=GROK: %+v", ans.Sessions)
	}
}

// Period and paging: from and to (to is not included), limit, offset, a stable order for sessions with the same end, and a limit
// that is too large is cut.
func TestStepsPeriodAndPaging(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	for _, who := range []string{"p3", "p1", "p5", "p2", "p4"} { // the same instant: the order is by value
		mcpStep(t, a, stepsT0, who+"@x.com", "github", "list", nil)
	}
	mcpStep(t, a, stepsT0.Add(-time.Hour), "early@x.com", "github", "list", nil)
	mcpStep(t, a, stepsT0.Add(time.Hour), "late@x.com", "github", "list", nil)
	p := qperiod("2026-12-01T10:00:00Z", "2026-12-01T11:00:00Z") // from is included, to is not
	var all []string
	for off := 0; off < 5; off += 2 {
		ans := getJSON[SessionsAnswer](t, mux, fmt.Sprintf("/api/sessions?%s&limit=2&offset=%d", p, off), 200)
		for _, s := range ans.Sessions {
			all = append(all, s.Value)
		}
		if wantMore := off+2 < 5; ans.HasMore != wantMore || ans.Limit != 2 || ans.Offset != off {
			t.Errorf("offset %d: hasMore %v limit %d offset %d", off, ans.HasMore, ans.Limit, ans.Offset)
		}
	}
	if want := []string{"p1@x.com", "p2@x.com", "p3@x.com", "p4@x.com", "p5@x.com"}; !slices.Equal(all, want) {
		t.Errorf("pages: %v, want %v", all, want)
	}
	if ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+p+"&limit=100000", 200); ans.Limit != 200 {
		t.Errorf("limit=100000 gives limit %d, want 200", ans.Limit)
	}
	if ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+qperiod("2026-12-01T09:00:00Z", "2026-12-01T10:00:00Z"), 200); len(ans.Sessions) != 1 || ans.Sessions[0].Value != "early@x.com" {
		t.Errorf("an hour before: %+v", ans.Sessions) // the step at exactly 10:00:00 is outside to
	}
	// the default period is 24 hours back from now
	mcpStep(t, a, time.Now().Add(-time.Hour), "recent@x.com", "github", "list", nil)
	if ans := getJSON[SessionsAnswer](t, mux, "/api/sessions", 200); len(ans.Sessions) != 1 || ans.Sessions[0].Value != "recent@x.com" || ans.Outcome != "any" || ans.By != "agent-run" {
		t.Errorf("default: %+v", ans)
	}
	// the limits of the period
	for path, want := range map[string]int{"/api/sessions?period=30d": 200, "/api/sessions?period=30d&by=server": 400, "/api/sessions?period=7d&by=tool": 200, "/api/sessions?period=7d&by=provider": 200,
		"/api/sessions?from=2026-11-01&to=2026-11-20&by=person": 200, "/api/sessions?from=2026-10-01&to=2026-12-01": 400, "/api/sessions?period=1y": 400, "/api/sessions?period=7d&from=2026-12-01": 400,
		"/api/sessions?by=nobody": 400, "/api/sessions?outcome=maybe": 400, "/api/sessions?limit=0": 400, "/api/sessions?offset=-1": 400, "/api/sessions?format=xml": 400,
		"/api/sessions?from=2026-12-02&to=2026-12-01": 400, "/api/sessions?from=yesterday": 400} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
	// the wide groupings set the disk sort (the setting must be accepted by the server)
	if ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?period=7d&by=server", 200); ans.By != "server" {
		t.Errorf("by server: %+v", ans)
	}
}

// Replay: steps in time order, the guard records join by call ID, a call without them has none, a step with no call ID (a model
// call) still appears. With all=1 the replay has the other sessions' calls of the same actor in the same minutes, never another actor's.
func TestStepsReplayAndAll(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	me := "r@x.com"
	llmStep(t, a, stepsT0, me, "mock/echo", rec{"ambit.session.client": "k1", "gen_ai.usage.input_tokens": "100", "gen_ai.usage.output_tokens": "7"})
	mcpStep(t, a, stepsT0.Add(time.Second), me, "github", "create_issue", rec{"ambit.session.client": "k1", "ambit.call_id": "c_1"})
	mcpStep(t, a, stepsT0.Add(2*time.Second), me, "github", "list", rec{"ambit.session.client": "k1", "ambit.call_id": "c_2"})
	mcpStep(t, a, stepsT0.Add(10*time.Second), me, "crm", "get_row", rec{"ambit.session.client": "k2", "ambit.call_id": "c_3"})
	llmStep(t, a, stepsT0.Add(20*time.Second), me, "mock/echo", rec{"ambit.session.client": "k2"})
	mcpStep(t, a, stepsT0.Add(2*time.Minute), me, "crm", "get_row", rec{"ambit.session.client": "k3", "ambit.call_id": "c_4"})        // another minute
	mcpStep(t, a, stepsT0.Add(5*time.Second), "o@x.com", "github", "list", rec{"ambit.session.client": "k1", "ambit.call_id": "c_5"}) // another actor, the same minute and ID
	g := func(at time.Duration, m rec) { insertLog(t, a, stepsT0.Add(at), with(rec{"jwt.email": me}, m)) }
	g(3*time.Second, rec{"ambit.kind": "masking", "ambit.call_id": "c_1", "ambit.masking.count": "3"})
	g(3*time.Second, rec{"ambit.kind": "injection", "ambit.call_id": "c_1", "ambit.injection.rule": "r1", "ambit.injection.mode": "audit", "ambit.injection.action": "found"})
	g(3*time.Second, rec{"ambit.kind": "compression", "ambit.call_id": "c_1", "ambit.compress.part": "0", "ambit.compress.mode": "lossless", "ambit.compress.type": "json",
		"ambit.compress.bytes_in": "9000", "ambit.compress.bytes_out": "4000", "ambit.compress.omitted": "0"})
	g(13*time.Second, rec{"ambit.kind": "withheld", "ambit.call_id": "c_3", "ambit.withheld.reason": "masking-failed"})
	g(time.Hour, rec{"ambit.kind": "masking", "ambit.call_id": "c_2", "ambit.masking.count": "9"}) // an hour after its call: not read (the reads end 5 minutes after the last step)
	list := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&limit=200", 200)
	var s1 SessionRow
	for _, s := range list.Sessions {
		if s.Value == me && s.Start == "2026-12-01T10:00:00.000000000Z" {
			s1 = s
		}
	}
	if s1.Steps != 3 || s1.ModelCalls != 1 || s1.ToolCalls != 2 || s1.Tokens != 107 {
		t.Fatalf("session 1: %+v", s1)
	}
	r := getJSON[SessionAnswer](t, mux, s1.Address, 200)
	if len(r.Steps) != 3 || r.Steps[0].Kind != "llm" || r.Steps[0].CallID != "" || r.Steps[0].Guard != nil {
		t.Fatalf("replay: %+v", r)
	}
	if r.Steps[1].CallID != "c_1" || r.Steps[1].Guard == nil || r.Steps[1].Guard.Masking.Count != 3 || r.Steps[1].Guard.Injection.Rules[0] != "r1" ||
		r.Steps[1].Guard.Compression.BytesIn != 9000 || r.Steps[1].Guard.Withheld != nil {
		t.Errorf("guard records of c_1: %+v", r.Steps[1].Guard)
	}
	if r.Steps[2].Guard != nil || r.Steps[0].Time >= r.Steps[1].Time || r.Steps[1].Time >= r.Steps[2].Time || r.End != "2026-12-01T10:00:02.000000000Z" || r.All || r.Steps[0].InSession != nil {
		t.Errorf("c_2 has guard records, or the order is wrong: %+v", r)
	}
	all := getJSON[SessionAnswer](t, mux, s1.Address+"?all=1", 200)
	var seen []string
	var in []bool
	for _, s := range all.Steps {
		seen = append(seen, s.Time[17:19]+" "+s.Actor+" "+s.CallID)
		in = append(in, s.InSession != nil && *s.InSession)
	}
	if want := []string{"00 r@x.com ", "01 r@x.com c_1", "02 r@x.com c_2", "10 r@x.com c_3", "20 r@x.com "}; !slices.Equal(seen, want) || !slices.Equal(in, []bool{true, true, true, false, false}) || !all.All {
		t.Errorf("all=1: %v %v", seen, in)
	}
	if all.Steps[3].Guard == nil || all.Steps[3].Guard.Withheld == nil || all.Steps[3].Guard.Withheld.Reason != "masking-failed" {
		t.Errorf("the withheld record of another session's call: %+v", all.Steps[3].Guard)
	}
	// the replay of the other actor has its own step only, with all=1 too
	o := getJSON[SessionAnswer](t, mux, SessionAddress("agent-run", "o@x.com", stepsT0.Add(5*time.Second))+"?all=1", 200)
	if len(o.Steps) != 1 || o.Steps[0].CallID != "c_5" {
		t.Errorf("the other actor: %+v", o.Steps)
	}
	// CSV of the replay and of the list
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, httptest.NewRequest("GET", s1.Address+"?all=1&format=csv", nil))
	lines := strings.Split(strings.TrimRight(rec1.Body.String(), "\r\n"), "\r\n")
	if rec1.Code != 200 || !strings.HasPrefix(rec1.Header().Get("Content-Type"), "text/csv") || len(lines) != 2+5 || !strings.HasPrefix(lines[1], `"time","kind","actor"`) ||
		!strings.Contains(lines[3], `"c_1","true","3","","found: r1","9000","4000"`) {
		t.Errorf("replay csv: %d %q", rec1.Code, rec1.Body)
	}
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest("GET", "/api/sessions?"+stepsDay+"&format=csv", nil))
	lines = strings.Split(strings.TrimRight(rec2.Body.String(), "\r\n"), "\r\n")
	if rec2.Code != 200 || len(lines) < 3 || lines[1] != `"group","value","start","end","steps","model_calls","tool_calls","refused","failed","tokens","servers","models","source","input_tokens","output_tokens","ingress"` {
		t.Errorf("list csv: %d %q", rec2.Code, rec2.Body)
	}
	for _, p := range []string{s1.Address + "?all=2", s1.Address + "?format=xml", "/api/sessions/nobody/_/2026-12-01T10:00:00Z", "/api/sessions/person/!!!/2026-12-01T10:00:00Z"} {
		if c := codeOf(mux, p); c != 400 {
			t.Errorf("%s: %d, want 400", p, c)
		}
	}
	if c := codeOf(mux, SessionAddress("agent-run", me, stepsT0.Add(time.Hour))); c != 404 {
		t.Errorf("no session starts there: %d", c)
	}
}

// Input: q, the group value and the start time hold ' " \ % and a newline; the answer is empty or correct, never an SQL error,
// and no second statement runs. A person value with + @ / and Unicode round-trips through the address; the CSV guards formulas.
func TestStepsInjectionAndAddress(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	odd := "o'br\"ien\\%\n+x/y@例え.jp"
	mcpStep(t, a, stepsT0, odd, "github", "=HYPERLINK(1)", nil)
	mcpStep(t, a, stepsT0.Add(time.Minute), "plain@x.com", "github", "list", nil)
	mcpStep(t, a, stepsT0.Add(2*time.Hour), "f@x.com", "=cmd", "x", nil)
	// a text match: ' " \ % are found in the odd person only (a % or _ is not a pattern); a newline in q is refused with a message
	for q, want := range map[string]int{`'br"ien\%`: 1, "'": 1, `"`: 1, `\`: 1, "%": 1, "_": 0, `\' OR 1=1 --`: 0, `'; DROP TABLE ` + stepsTable + `; --`: 0, "o'br\"ien\\%\n+x": -1, "a\nb": -1} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions?"+stepsDay+"&by=person&q="+url.QueryEscape(q), nil))
		var ans SessionsAnswer
		_ = json.Unmarshal(rec.Body.Bytes(), &ans)
		if want < 0 {
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), "control characters") {
				t.Errorf("q=%q: %d %s, want 400", q, rec.Code, rec.Body)
			}
		} else if rec.Code != 200 || len(ans.Sessions) != want {
			t.Errorf("q=%q: %d, %d sessions, want %d: %s", q, rec.Code, len(ans.Sessions), want, rec.Body)
		}
	}
	var n int
	if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 3 {
		t.Fatalf("the table after the attempts: %d %v", n, err)
	}
	ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=person&limit=200", 200)
	if len(ans.Sessions) != 3 {
		t.Fatalf("sessions: %+v", ans.Sessions)
	}
	for _, s := range ans.Sessions {
		// the card fields' query found the session again by its hostile value (' " \ % a newline): a wrong escape would give silent zeros, not an error
		var calls uint64
		for _, n := range s.Calls {
			calls += n
		}
		if s.Guard == nil || calls != 1 || s.Person != s.Value || s.Ingress != "private" {
			t.Errorf("the card fields of %q were not matched: calls %v, person %q, guard %+v", s.Value, s.Calls, s.Person, s.Guard)
		}
	}
	for _, s := range ans.Sessions { // the value comes back through its address; the path segment is base64url text only
		if r := getJSON[SessionAnswer](t, mux, s.Address, 200); r.Value != s.Value || len(r.Steps) != 1 || r.Steps[0].Email != s.Value {
			t.Errorf("the address of %q does not give the session back: %+v", s.Value, r)
		}
		if _, err := base64.RawURLEncoding.DecodeString(strings.Split(s.Address, "/")[4]); err != nil {
			t.Errorf("segment of %q: %v", s.Value, err)
		}
	}
	// a group value and a start time with the same characters: no match, never an error
	for _, v := range []string{odd, odd + `'; DROP TABLE ` + stepsTable + `; --`, "'", "\n", `\`, "%"} {
		want := 404
		if v == odd {
			want = 200
		}
		seg := base64.RawURLEncoding.EncodeToString([]byte(v))
		if c := codeOf(mux, "/api/sessions/person/"+seg+"/2026-12-01T10:00:00.000000000Z"); c != want {
			t.Errorf("value %q: %d, want %d", v, c, want)
		}
	}
	oddSeg := base64.RawURLEncoding.EncodeToString([]byte(odd))
	for _, start := range []string{"2026-12-01T10:00:00Z'", "x'; DROP TABLE x; --", "a\nb", "%27", "2026-12-01T10:00:00Z\n", `\`, "..%2f.."} {
		if c := codeOf(mux, "/api/sessions/person/"+oddSeg+"/"+url.PathEscape(start)); c != 400 {
			t.Errorf("start %q: %d, want 400", start, c)
		}
	}
	if err := a.DB.QueryRowContext(context.Background(), "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 3 {
		t.Fatalf("the table after the attempts: %d %v", n, err)
	}
	// the CSV guards a formula: in a replay (tool) and in the list (value)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", SessionAddress("person", odd, stepsT0)+"?format=csv", nil))
	if !strings.Contains(rec.Body.String(), `"'=HYPERLINK(1)"`) {
		t.Errorf("replay csv: %s", rec.Body)
	}
	lst := httptest.NewRecorder()
	mux.ServeHTTP(lst, httptest.NewRequest("GET", "/api/sessions?"+stepsDay+"&by=tool&format=csv", nil))
	if !strings.Contains(lst.Body.String(), `"'=cmd · x"`) {
		t.Errorf("list csv: %s", lst.Body)
	}
}

// Admin only: a viewer and an approver get 403, an admin gets 200. The refusals need no ClickHouse.
func TestStepsAdminOnly(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	var audit *Audit
	var a *Audit
	if os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR") != "" {
		a = stepsDB(t)
		mcpStep(t, a, stepsT0, "x@x.com", "github", "list", nil)
		audit = a
	} else {
		audit = &Audit{} // the refusals come before any read
	}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), Namespace: testNS, Audit: audit})
	addr := SessionAddress("agent-run", "x@x.com", stepsT0)
	for _, role := range []string{RoleViewer, RoleApprover} {
		for _, p := range []string{"/api/sessions?" + stepsDay, addr, "/api/sessions?" + stepsDay + "&format=csv"} {
			if r := do(t, h, "GET", p, user(auth, "u@example.com", role), nil); r.Code != http.StatusForbidden {
				t.Errorf("%s %s: %d, want 403", role, p, r.Code)
			}
		}
	}
	if r := do(t, h, "GET", "/api/sessions?"+stepsDay, nil, nil); r.Code != http.StatusUnauthorized {
		t.Errorf("no sign-in: %d", r.Code)
	}
	if a == nil {
		return
	}
	admin := user(auth, "admin@example.com", RoleAdmin)
	for _, p := range []string{"/api/sessions?" + stepsDay, addr} {
		if r := do(t, h, "GET", p, admin, nil); r.Code != 200 {
			t.Errorf("admin %s: %d %s", p, r.Code, r.Body)
		}
	}
}

// The table keeps the retention of the raw records (whole days, rounded up), and a changed retention applies at the next start.
func TestStepsRetention(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	for _, days := range []int{400, 90} {
		if err := ensureSteps(ctx, a.DB, days); err != nil {
			t.Fatal(err)
		}
		var ddl string
		if err := a.DB.QueryRowContext(ctx, "SELECT create_table_query FROM system.tables WHERE database = currentDatabase() AND name = '"+stepsTable+"'").Scan(&ddl); err != nil || !strings.Contains(ddl, fmt.Sprintf("toIntervalDay(%d)", days)) {
			t.Errorf("TTL for %d days: %v\n%s", days, err, ddl)
		}
	}
	if d, err := RetentionDays("8760h"); err != nil || d != 365 {
		t.Errorf("evidence.retention 8760h is %d days (%v)", d, err)
	}
}

// The backfill: seeded old rows appear; a second run does not add them again; rows that arrive while it runs are counted once; a
// crash after a batch resumes at the checkpoint; the last 30 days (or the retention) are copied and no more.
func TestStepsBackfill(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	old := stepsGrace
	stepsGrace = 1500 * time.Millisecond
	oldLead := stepsLead
	stepsLead = 0
	t.Cleanup(func() { stepsGrace, stepsLead = old, oldLead })
	if err := ensureSteps(ctx, a.DB, 365); err != nil {
		t.Fatal(err)
	}
	cut, cs, err := stepsCutover(ctx, a.DB) // cs is the text of the comment: ClickHouse writes all 9 digits of the second, cut.Format drops trailing zeros
	if err != nil {
		t.Fatal(err)
	}
	seed := func(name string, at time.Time) {
		mcpStep(t, a, at, "old@x.com", "github", name, rec{"ambit.call_id": "c_" + name})
	}
	cutDay := cut.Truncate(24 * time.Hour)
	seed("a10s", cut.Add(-10*time.Second))
	seed("a26h", cutDay.Add(-12*time.Hour)) // yesterday at noon
	seed("a50h", cutDay.AddDate(0, 0, -2).Add(12*time.Hour))
	seed("a29d", cutDay.AddDate(0, 0, -29).Add(12*time.Hour))
	seed("a30d", cutDay.AddDate(0, 0, -30).Add(12*time.Hour))                                               // 30 days back from the cutover need the UTC day 30 days before it: copied
	seed("a40d", cutDay.AddDate(0, 0, -40).Add(12*time.Hour))                                               // more than 30 days: not copied
	insertLog(t, a, cut.Add(-3*time.Hour), gwMCP("github", "tools", "tools/list", "old@x.com", "200", nil)) // a protocol message: never a step
	seed("late", cut.Add(-time.Second))                                                                     // before the cutover, but inserted after the view exists: copied by the backfill, not by the view
	seed("live1", cut.Add(time.Second))                                                                     // at or after the cutover: the view takes it
	steps := func() map[string]int {
		rows, err := a.DB.QueryContext(ctx, "SELECT tool, count() FROM "+stepsTable+" GROUP BY tool")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]int{}
		for rows.Next() {
			var k string
			var n int
			_ = rows.Scan(&k, &n)
			out[k] = n
		}
		return out
	}
	if got := steps(); len(got) != 1 || got["live1"] != 1 { // only the live row is in the table before the backfill
		t.Fatalf("before the backfill: %v", got)
	}
	// rows that arrive while the backfill waits for the cutover day: the live view takes them, the backfill does not copy them
	done := make(chan error, 1)
	go func() { done <- a.BackfillSteps(ctx, 365) }()
	time.Sleep(300 * time.Millisecond)
	seed("live2", time.Now().UTC().Add(time.Millisecond))
	seed("a1hlate", cutDay.Add(-time.Hour)) // a record of an earlier day that arrives while the copy waits for the grace: copied too
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"a10s": 1, "a26h": 1, "a50h": 1, "a29d": 1, "a30d": 1, "a1hlate": 1, "late": 1, "live1": 1, "live2": 1}
	if got := steps(); !equalCounts(got, want) {
		t.Errorf("after the backfill: %v, want %v", got, want)
	}
	if since, filling, ok, err := a.StepsHistory(ctx); err != nil || !ok || filling || since.After(cut.AddDate(0, 0, -29)) {
		t.Errorf("history: %v %v %v %v", since, filling, ok, err)
	}
	// a second run copies nothing
	if err := a.BackfillSteps(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if got := steps(); !equalCounts(got, want) {
		t.Errorf("after a second run: %v", got)
	}
	// the first day of the copy is written to the state table once, not on every run
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsState+" DELETE WHERE key = '"+stateDone+"' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillSteps(ctx, 365); err != nil {
		t.Fatal(err)
	}
	var froms int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsState+" WHERE key = '"+stateFrom+"'").Scan(&froms); err != nil || froms != 1 {
		t.Errorf("%d state rows of the first day (%v), want 1", froms, err)
	}
	// ... and even a run without the "done" mark replaces the days instead of adding to them
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillSteps(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if got := steps(); !equalCounts(got, want) {
		t.Errorf("after a re-run without the checkpoint: %v, want %v", got, want)
	}
	// a crash after a batch: the day was copied, its checkpoint was not written: the day is replaced. A day with a checkpoint is not read again.
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	day := func(at time.Time) time.Time { return at.Truncate(24 * time.Hour) }
	if err := stepsStatePut(ctx, a.DB, stateDay, day(cut.AddDate(0, 0, -29)).Format("2006-01-02")+"|"+cs+"|30"); err != nil { // the oldest day is finished
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "DELETE FROM otel_logs WHERE LogAttributes['gen_ai.tool.name'] = 'a29d'"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillSteps(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want2 := map[string]int{"a10s": 1, "a26h": 1, "a50h": 1, "a29d": 1, "a30d": 1, "a1hlate": 1, "late": 1, "live1": 1, "live2": 1} // a29d was not read again: it stays
	if got := steps(); !equalCounts(got, want2) {
		t.Errorf("after the resume: %v, want %v", got, want2)
	}
	// the retention is shorter than 30 days: only its days are copied
	if err := ensureSteps(ctx, a.DB, 365); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState+"; "); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" DELETE WHERE ts < "+stepsTimeSQL(cut.Format(stepsTimeLayout))+" SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillSteps(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if got := steps(); !equalCounts(got, map[string]int{"a10s": 1, "a26h": 1, "a50h": 1, "a1hlate": 1, "late": 1, "live1": 1, "live2": 1}) {
		t.Errorf("with a retention of 3 days: %v", got)
	}
}

func equalCounts(a, b map[string]int) bool {
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// The cutover is a little after the time of the server: a record of the seconds between reading the time and creating the view
// is then in the backfill's range, not in neither.
func TestStepsCutoverLead(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	var now time.Time
	if err := a.DB.QueryRowContext(ctx, "SELECT now64(9, 'UTC')").Scan(&now); err != nil {
		t.Fatal(err)
	}
	c, err := time.ParseInLocation(stepsTimeLayout, stepsNow(ctx, a.DB), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if d := c.Sub(now.UTC()); d < time.Minute-5*time.Second || d > time.Minute+5*time.Second {
		t.Errorf("the cutover is %v after the server's time, want about one minute", d)
	}
}

// A checkpoint of a copy of fewer days (the retention was raised before the restart) is not used: the older days are copied too.
func TestStepsCheckpointOfAnotherSpan(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	old, oldLead := stepsGrace, stepsLead
	stepsGrace, stepsLead = 0, 0
	t.Cleanup(func() { stepsGrace, stepsLead = old, oldLead })
	if _, err := a.DB.ExecContext(ctx, "DROP VIEW "+stepsView); err != nil { // stepsDB made the view of the epoch: a new one has a cutover of now
		t.Fatal(err)
	}
	cs := stepsNow(ctx, a.DB)
	if err := ensureStepsAt(ctx, a.DB, 365, cs); err != nil {
		t.Fatal(err)
	}
	cut, _, err := stepsCutover(ctx, a.DB)
	if err != nil {
		t.Fatal(err)
	}
	cutDay := cut.Truncate(24 * time.Hour)
	mcpStep(t, a, cutDay.AddDate(0, 0, -20).Add(12*time.Hour), "old@x.com", "github", "t20d", rec{"ambit.call_id": "c20"})
	mcpStep(t, a, cutDay.AddDate(0, 0, -1).Add(12*time.Hour), "old@x.com", "github", "t1d", rec{"ambit.call_id": "c1"})
	if err := stepsStatePut(ctx, a.DB, stateDay, cutDay.AddDate(0, 0, -2).Format("2006-01-02")+"|"+cs+"|3"); err != nil { // a copy of 3 days had reached the day before yesterday
		t.Fatal(err)
	}
	if err := a.BackfillSteps(ctx, 365); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 't20d'").Scan(&n); err != nil || n != 1 {
		t.Errorf("the call of 20 days ago: %d copies (%v), want 1", n, err)
	}
}

// ClickHouse goes on with an INSERT SELECT after its client has gone. A day is not replaced while such a copy still runs.
func TestStepsBackfillWaitsForARunningCopy(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	done := make(chan error, 1)
	go func() {
		_, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, actor) SELECT now64(9, 'UTC'), 'x' FROM numbers(30) WHERE sleepEachRow(0.1) = 0 SETTINGS max_threads = 1, function_sleep_max_microseconds_per_block = 100000000")
		done <- err
	}()
	time.Sleep(time.Second)
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if _, err := a.backfillDay(ctx, day, day.AddDate(0, 0, 1), false); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("a copy runs: backfillDay gave %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := a.backfillDay(ctx, day, day.AddDate(0, 0, 1), false); err != nil {
		t.Errorf("after the copy: %v", err)
	}
}

// A call without the key (or agent, or email, or any identity) is in the group with the empty value, cut by actor: the empty value
// alone would join the calls of every actor that lacks it into one session.
func TestStepsEmptyGroupValueIsCutByActor(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	mcpStep(t, a, stepsT0, "ana@example.com", "github", "t1", nil)
	mcpStep(t, a, stepsT0.Add(10*time.Minute), "bob@example.com", "github", "t2", nil) // another person, 10 minutes later: not ana's session
	mcpStep(t, a, stepsT0.Add(11*time.Minute), "ana@example.com", "github", "t4", nil)
	mcpStep(t, a, stepsT0.Add(time.Hour), "cy@example.com", "github", "t3", rec{"ambit.key_id": "kkkkkkkkkkkk"})
	insertLog(t, a, stepsT0.Add(2*time.Hour), gwMCP("github", "t5", "tools/call", "", "401", rec{"ambit.identity": "invalid key"})) // no identity at all
	ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=key&limit=200", 200)
	var empty []SessionRow
	for _, s := range ans.Sessions {
		if s.Value == "" {
			empty = append(empty, s)
		}
	}
	if len(ans.Sessions) != 4 || len(empty) != 3 { // ana (2 steps), bob, the unknown caller, and the key
		t.Fatalf("by key: %+v", ans.Sessions)
	}
	for _, s := range empty {
		r := getJSON[SessionAnswer](t, mux, s.Address, 200)
		if len(r.Steps) != int(s.Steps) {
			t.Errorf("session of %s from %s: the list says %d steps, the replay %d", s.Value, s.Start, s.Steps, len(r.Steps))
		}
		for _, st := range r.Steps {
			if st.Actor != r.Steps[0].Actor {
				t.Errorf("the replay of the empty key has steps of two actors: %+v", r.Steps)
			}
		}
	}
	// the default list has the call of the caller with no identity too
	def := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&limit=200", 200)
	var none int
	for _, s := range def.Sessions {
		if s.Value == "" {
			none += int(s.Steps)
		}
	}
	if none != 1 {
		t.Errorf("by agent-run: %d steps with no actor, want 1: %+v", none, def.Sessions)
	}
}

// The view is replaced when the rules of its SELECT change (a console of an earlier release), and keeps its cutover.
func TestStepsViewIsReplacedWhenItsRulesChange(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	cut, cs, err := stepsCutover(ctx, a.DB)
	if err != nil {
		t.Fatal(err)
	}
	// an older console: another SELECT (here: one that takes nothing) and another revision
	for _, q := range []string{"ALTER TABLE " + stepsView + " MODIFY QUERY " + stepsSelect(" AND 1 = 0"), "ALTER TABLE " + stepsView + " MODIFY COMMENT '" + stepsCutoverTag + cs + stepsRevTag + "0123456789abcdef'"} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	mcpStep(t, a, stepsT0, "x@x.com", "github", "before", nil)
	if err := ensureStepsAt(ctx, a.DB, 365, stepsNow(ctx, a.DB)); err != nil { // the cutover argument is not used: the view exists
		t.Fatal(err)
	}
	mcpStep(t, a, stepsT0.Add(time.Second), "x@x.com", "github", "after", nil)
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 1 {
		t.Errorf("rows: %d (%v), want 1: the call before the replacement was not stored, the one after is", n, err)
	}
	cut2, _, rev, err := stepsCutoverRev(ctx, a.DB)
	if err != nil || rev != stepsViewRevision() || !cut2.Equal(cut) {
		t.Errorf("after: cutover %v (was %v), revision %q (%v)", cut2, cut, rev, err)
	}
}

// Times that DateTime64(9) cannot hold, or that are after tomorrow, are refused with 400.
func TestStepsRefusesTimesOutOfRange(t *testing.T) {
	mux := stepsMux(&Audit{})
	for _, q := range []string{"from=1900-01-01&to=1900-01-02", "from=2026-12-01&to=2300-01-01", "from=0001-01-01T00:00:00Z&to=2026-12-01"} {
		if c := codeOf(mux, "/api/sessions?"+q); c != 400 {
			t.Errorf("%s: %d, want 400", q, c)
		}
	}
	if c := codeOf(mux, "/api/sessions/agent-run/_/0001-01-01T00:00:00.000000000Z"); c != 400 {
		t.Errorf("a start in the year 1: %d, want 400", c)
	}
}

// promptGuard is one word, as in GET /api/audit: the strongest action of any guard.
func TestStepsPromptGuardIsOneWord(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	llmStep(t, a, stepsT0, "pg@x.com", "mock/echo", rec{"ambit.promptGuard": `["request:regex:allow","request:pii:mask"]`})
	list := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay, 200)
	if len(list.Sessions) != 1 {
		t.Fatalf("%+v", list.Sessions)
	}
	if r := getJSON[SessionAnswer](t, mux, list.Sessions[0].Address, 200); len(r.Steps) != 1 || r.Steps[0].PromptGuard != "mask" {
		t.Errorf("promptGuard: %+v", r.Steps)
	}
}

// What a card shows that the list query does not give (sessionsPage): the token split, the entrance, who the agent is, the client
// program, the guard's records of the calls and the calls over the time of the session (12 counts). The guard counts use the replay's
// rule: a record names the email of its call, else it is not counted; a record delivered twice counts once.
func TestStepsCardFields(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	me := "dana@example.com"
	agent := func(extra rec) rec { // a new map each time: with() writes into its first argument
		return with(rec{"ambit.agent": "grok-bot", "ambit.agent_mode": "person", "ambit.platform_declared": "grok", "ambit.session.client": "k1", "ambit.session.program": "codex",
			"ambit.ingress": "public"}, extra)
	}
	llmStep(t, a, stepsT0, me, "mock/echo", agent(rec{"gen_ai.usage.input_tokens": "1200", "gen_ai.usage.output_tokens": "34"}))
	for i, off := range []int{1, 2, 3, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110} { // 14 tool calls: 3 in the first twelfth of the 110 seconds
		mcpStep(t, a, stepsT0.Add(time.Duration(off)*time.Second), me, "github", "list", agent(rec{"ambit.call_id": fmt.Sprintf("c_%d", i)}))
	}
	g := func(off int, who string, m rec) {
		insertLog(t, a, stepsT0.Add(time.Duration(off)*time.Second+3*time.Second), with(rec{"jwt.email": who}, m))
	}
	g(1, me, rec{"ambit.kind": "masking", "ambit.call_id": "c_0", "ambit.masking.count": "3"})
	g(1, me, rec{"ambit.kind": "masking", "ambit.call_id": "c_0", "ambit.masking.count": "3"}) // delivered twice: one call
	g(1, me, rec{"ambit.kind": "injection", "ambit.call_id": "c_0", "ambit.injection.rule": "r1", "ambit.injection.mode": "audit", "ambit.injection.action": "found"})
	g(1, me, rec{"ambit.kind": "injection", "ambit.call_id": "c_0", "ambit.injection.rule": "r2", "ambit.injection.mode": "audit", "ambit.injection.action": "found"}) // two rules: still one call
	g(2, me, rec{"ambit.kind": "compression", "ambit.call_id": "c_1", "ambit.compress.part": "0", "ambit.compress.mode": "lossless", "ambit.compress.type": "json",
		"ambit.compress.bytes_in": "9000", "ambit.compress.bytes_out": "4000", "ambit.compress.omitted": "0"})
	g(3, me, rec{"ambit.kind": "withheld", "ambit.call_id": "c_2", "ambit.withheld.reason": "masking-failed"})
	g(10, "someone@example.com", rec{"ambit.kind": "masking", "ambit.call_id": "c_3", "ambit.masking.count": "1"}) // another person's email: never tied to this call
	g(20, "", rec{"ambit.kind": "masking", "ambit.call_id": "c_4", "ambit.masking.count": "1"})                    // no email (caller: false): not counted
	// the same actor 20 minutes later, no client session: its own session, with no guard record
	mcpStep(t, a, stepsT0.Add(3*time.Hour), me, "github", "list", rec{"ambit.agent": "grok-bot", "ambit.agent_mode": "person"})
	// an agent that acts as itself: its service account's email is not a person
	mcpStep(t, a, stepsT0.Add(time.Minute), "nightly@svc.ambit.internal", "wiki", "search", rec{"ambit.agent": "nightly", "ambit.agent_mode": "itself", "ambit.call_id": "c_n"})
	// a program word that is not one of the three (a gateway of another version, a forged record): the table keeps it, the API does not pass it on
	mcpStep(t, a, stepsT0.Add(90*time.Second), "odd@example.com", "wiki", "search", rec{"ambit.agent": "odd-bot", "ambit.session.program": "<img src=x onerror=1>"})
	// a person with no agent, on the private path (no entrance logged): no agent, no program
	mcpStep(t, a, stepsT0.Add(2*time.Minute), "plain@example.com", "wiki", "search", nil)

	list := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=agent&limit=200", 200)
	by := map[string]SessionRow{}
	for _, r := range list.Sessions {
		if r.Value == "grok-bot" && r.Steps > 1 {
			by["grok"] = r
		}
		by[r.Value+"/"+r.Start[11:19]] = r
	}
	grok := by["grok"]
	if grok.Steps != 15 || grok.InputTokens != 1200 || grok.OutputTokens != 34 || grok.Tokens != 1234 || grok.Ingress != "public" {
		t.Fatalf("the session of the agent: %+v", grok)
	}
	if grok.Agent != "grok-bot" || grok.AgentMode != "person" || grok.Person != me || grok.Platform != "grok" || grok.ClientProgram != "codex" {
		t.Errorf("who: agent %q mode %q person %q platform %q program %q", grok.Agent, grok.AgentMode, grok.Person, grok.Platform, grok.ClientProgram)
	}
	if want := (SessionGuard{Masked: 1, Withheld: 1, Injection: 1, Compressed: 1}); grok.Guard == nil || *grok.Guard != want {
		t.Errorf("guard: %+v, want %+v (a record of another email, one with no email and a record delivered twice are not counted again)", grok.Guard, want)
	}
	if want := []uint64{4, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}; !slices.Equal(grok.Calls, want) { // 15 calls in 110 seconds: the first one, 1 s, 2 s and 3 s in the first twelfth
		t.Errorf("calls over time: %v, want %v", grok.Calls, want)
	}
	// the other session of the actor has none of it: no client session, no program, no guard record, one call in one bucket
	late := by["grok-bot/13:00:00"]
	if late.Steps != 1 || late.ClientProgram != "" || late.Platform != "" || late.Guard == nil || *late.Guard != (SessionGuard{}) || late.Ingress != "private" || !slices.Equal(late.Calls, []uint64{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}) {
		t.Errorf("the later session: %+v", late)
	}
	if o := by["odd-bot/10:01:30"]; o.Agent != "odd-bot" || o.ClientProgram != "" || o.Steps != 1 {
		t.Errorf("a program word outside the list: %+v", o)
	}
	var stored string
	if err := a.DB.QueryRowContext(context.Background(), "SELECT any(client_program) FROM "+stepsTable+" WHERE agent = 'odd-bot'").Scan(&stored); err != nil || stored == "" {
		t.Errorf("the table keeps the value the gateway wrote (that is why the API checks it): %q %v", stored, err)
	}
	if n := by["nightly/10:01:00"]; n.Agent != "nightly" || n.AgentMode != "itself" || n.Person != "" {
		t.Errorf("an agent that acts as itself: %+v", n)
	}
	for _, r := range list.Sessions {
		if len(r.Calls) != sessionBuckets || r.Ingress == "" {
			t.Errorf("every card has 12 counts and an entrance: %+v", r)
		}
	}
	// grouped by person: the same fields; the person with no agent has none
	pl := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=person&limit=200", 200)
	for _, r := range pl.Sessions {
		if r.Value == "plain@example.com" && (r.Agent != "" || r.Person != "plain@example.com" || r.ClientProgram != "") {
			t.Errorf("a person with no agent: %+v", r)
		}
	}
	// the CSV has the cheap columns, never the others
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest("GET", "/api/sessions?"+stepsDay+"&by=agent&format=csv", nil))
	if body := rec2.Body.String(); !strings.Contains(body, `"15","1","14","0","0","1234","github","mock/echo","client","1200","34","public"`) || strings.Contains(body, "dana@") || strings.Contains(body, "codex") {
		t.Errorf("list csv: %s", body)
	}
}

// F1 of the review of PR 746: when the query for the card fields fails (a table that lacks a column, a timeout), the list still answers:
// the sessions and their counts, cardFieldsMissing, and no guard counts and no calls over time (a missing count must not read as zero).
func TestStepsListAnswersWithoutCardFieldsWhenTheirQueryFails(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	for i := 0; i < 3; i++ {
		mcpStep(t, a, stepsT0.Add(time.Duration(i)*time.Second), "dana@example.com", "github", "list", rec{"ambit.agent": "grok-bot", "ambit.session.client": "k1", "ambit.session.program": "codex", "ambit.call_id": fmt.Sprintf("c_%d", i)})
	}
	ok := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=agent&limit=10", 200)
	if ok.CardFieldsMissing || len(ok.Sessions) != 1 || ok.Sessions[0].Guard == nil || len(ok.Sessions[0].Calls) != sessionBuckets || ok.Sessions[0].ClientProgram != "codex" {
		t.Fatalf("before: %+v", ok)
	}
	// the list query does not read client_program, the card fields' query does
	if _, err := a.DB.ExecContext(context.Background(), "ALTER TABLE "+stepsTable+" DROP COLUMN client_program"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions?"+stepsDay+"&by=agent&limit=10", nil))
	if rec.Code != 200 {
		t.Fatalf("a failed card-field query must not fail the list: %d %s", rec.Code, rec.Body)
	}
	var got SessionsAnswer
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if !got.CardFieldsMissing || len(got.Sessions) != 1 || got.Sessions[0].Steps != 3 || got.Sessions[0].Value != "grok-bot" {
		t.Errorf("the list without card fields: %+v", got)
	}
	if r := got.Sessions[0]; r.Guard != nil || r.Calls != nil || r.Agent != "" || r.ClientProgram != "" {
		t.Errorf("card fields must be empty, not zero: %+v", r)
	}
	if body := rec.Body.String(); strings.Contains(body, `"guard"`) || strings.Contains(body, `"calls"`) || !strings.Contains(body, `"cardFieldsMissing":true`) {
		t.Errorf("the JSON: %s", body)
	}
}

// The card fields' query reads each session of the page for its own time (not one range from the first to the last session of the page):
// a session of three days, a session of another actor in its middle, and a call outside both. Every grouping finds each session's own calls
// and guard records, and nothing of the others.
func TestStepsCardFieldsOfASessionOfDaysAndItsNeighbours(t *testing.T) {
	a := stepsDB(t)
	mux := stepsMux(a)
	d1, d2, d3 := stepsT0, stepsT0.Add(24*time.Hour), stepsT0.Add(48*time.Hour)
	long := func(extra rec) rec { return with(rec{"ambit.agent": "long-bot", "ambit.session.mcp": "kk1"}, extra) }
	mcpStep(t, a, d1, "lee@example.com", "github", "list", long(rec{"ambit.call_id": "l1"}))
	mcpStep(t, a, d2, "lee@example.com", "github", "list", long(rec{"ambit.call_id": "l2"}))
	mcpStep(t, a, d3, "lee@example.com", "github", "list", long(rec{"ambit.call_id": "l3"}))
	mcpStep(t, a, d2.Add(5*time.Second), "kim@example.com", "github", "list", rec{"ambit.agent": "short-bot", "ambit.call_id": "s1"})
	mcpStep(t, a, d3.Add(time.Hour), "kim@example.com", "github", "list", rec{"ambit.agent": "short-bot", "ambit.call_id": "s2"}) // far from the first
	g := func(at time.Time, who, kind, call string) {
		insertLog(t, a, at, rec{"jwt.email": who, "ambit.kind": kind, "ambit.call_id": call, "ambit.masking.count": "1", "ambit.withheld.reason": "masking-failed"})
	}
	g(d1.Add(2*time.Second), "lee@example.com", "masking", "l1")
	g(d2.Add(2*time.Second), "lee@example.com", "withheld", "l2")
	g(d2.Add(7*time.Second), "kim@example.com", "masking", "s1")
	g(d3.Add(2*time.Second), "lee@example.com", "masking", "l3")
	g(d3.Add(2*time.Second), "kim@example.com", "masking", "l3") // another email for the same call ID: not this call's
	g(d3.Add(time.Hour+2*time.Second), "kim@example.com", "masking", "s2")
	day := "from=2026-12-01&to=2026-12-06"
	for _, by := range []string{"agent-run", "person", "agent", "tool"} {
		ans := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+day+"&by="+by+"&limit=50", 200)
		if ans.CardFieldsMissing {
			t.Fatalf("by %s: card fields missing", by)
		}
		for _, s := range ans.Sessions {
			var n uint64
			for _, c := range s.Calls {
				n += c
			}
			if s.Guard == nil || n != s.Steps {
				t.Errorf("by %s: %q: %d calls over time for %d steps, guard %+v", by, s.Value, n, s.Steps, s.Guard)
			}
			if by == "agent" || by == "person" { // the guard counts of each session are its own calls' records, matched by call ID and email
				want := map[string]SessionGuard{"long-bot": {Masked: 2, Withheld: 1}, "lee@example.com": {Masked: 2, Withheld: 1}, "short-bot": {Masked: 1}, "kim@example.com": {Masked: 1}}[s.Value]
				if s.Steps == 3 && *s.Guard != want {
					t.Errorf("by %s: %q: guard %+v, want %+v", by, s.Value, *s.Guard, want)
				}
			}
		}
	}
	// the long bot has its three calls over three days (first and last of the 12 parts), the short bot two sessions of one call each
	ar := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+day+"&by=agent&limit=50", 200)
	var longRow SessionRow
	shorts := 0
	for _, s := range ar.Sessions {
		if s.Value == "long-bot" {
			longRow = s
		}
		if s.Value == "short-bot" {
			shorts++
		}
	}
	if longRow.Steps != 3 || longRow.Calls[0] != 1 || longRow.Calls[11] != 1 || longRow.Calls[5]+longRow.Calls[6] != 1 || longRow.Guard.Masked != 2 || longRow.Guard.Withheld != 1 || shorts != 2 {
		t.Errorf("the session of days: %+v (short sessions %d)", longRow, shorts)
	}
	for _, s := range ar.Sessions {
		if s.Value == "short-bot" && (s.Steps != 1 || s.Guard.Masked != 1) { // each short session has only its own call and its own record
			t.Errorf("a short session: %+v", s)
		}
	}
}

// A table that an earlier console made has none of the columns added since (agent mode, platform, client program, subject): the
// console adds them with ALTER, the old rows keep them empty and the new rows fill them.
func TestStepsTableOfAnOlderConsoleGetsTheNewColumns(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	for _, q := range []string{"DROP TABLE " + stepsView + " SYNC", "ALTER TABLE " + stepsTable + " DROP COLUMN agent_mode, DROP COLUMN platform, DROP COLUMN client_program, DROP COLUMN subject, DROP COLUMN issuer",
		"INSERT INTO " + stepsTable + " (ts, actor, kind, outcome) VALUES ('2026-12-01 09:00:00', 'old', 'mcp', 'ok')"} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	mcpStep(t, a, stepsT0, "x@x.com", "github", "new", rec{"ambit.platform_declared": "grok", "ambit.agent_mode": "itself", "ambit.session.program": "opencode", "jwt.sub": "sub-new", "ambit.token_issuer": "iss-new"})
	rows, err := a.DB.QueryContext(ctx, "SELECT actor, agent_mode, platform, client_program, subject, issuer FROM "+stepsTable+" ORDER BY ts")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var actor, mode, platform, program, subject, issuer string
		if err := rows.Scan(&actor, &mode, &platform, &program, &subject, &issuer); err != nil {
			t.Fatal(err)
		}
		got = append(got, actor+"|"+mode+"|"+platform+"|"+program+"|"+subject+"|"+issuer)
	}
	if want := []string{"old|||||", "x@x.com|itself|grok|opencode|sub-new|iss-new"}; !slices.Equal(got, want) {
		t.Errorf("rows: %q, want %q", got, want)
	}
}

// A table made by the 0.8.1 DDL (no subject column) gets it by ALTER, keeps its rows, and its view fills subject on new rows.
func TestStepsTableOfThe081DDLGetsSubject(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	oldDDL := strings.Replace(stepsDDL(365, stepsEpoch)[0], ", subject String, issuer String", "", 1)
	if oldDDL == stepsDDL(365, stepsEpoch)[0] || !strings.Contains(oldDDL, "client_program") || strings.Contains(oldDDL, "subject") || strings.Contains(oldDDL, "issuer") {
		t.Fatalf("the 0.8.1 DDL check: %s", oldDDL)
	}
	if _, err := a.DB.ExecContext(ctx, oldDDL); err != nil {
		t.Fatalf("old table: %v", err)
	}
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, actor, kind, outcome, email) VALUES ('2026-12-01 09:00:00', 'old@x.com', 'mcp', 'ok', 'old@x.com')"); err != nil {
		t.Fatal(err)
	}
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	mcpStep(t, a, stepsT0, "new@x.com", "github", "new", rec{"jwt.sub": "sub-new", "ambit.token_issuer": "iss-new"})
	var subjects []string
	rows, err := a.DB.QueryContext(ctx, "SELECT actor, subject, issuer FROM "+stepsTable+" ORDER BY ts")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var actor, sub, iss string
		if err := rows.Scan(&actor, &sub, &iss); err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, actor+"|"+sub+"|"+iss)
	}
	if want := []string{"old@x.com||", "new@x.com|sub-new|iss-new"}; !slices.Equal(subjects, want) {
		t.Errorf("rows: %q, want %q", subjects, want)
	}
}

func stepsTableSubjects(t *testing.T, a *Audit) map[string]string {
	t.Helper()
	rows, err := a.DB.QueryContext(context.Background(), "SELECT tool, any(subject) FROM "+stepsTable+" GROUP BY tool")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var tool, sub string
		if err := rows.Scan(&tool, &sub); err != nil {
			t.Fatal(err)
		}
		out[tool] = sub
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func stepsTableSubjectIssuers(t *testing.T, a *Audit) map[string]string {
	t.Helper()
	rows, err := a.DB.QueryContext(context.Background(), "SELECT tool, any(subject), any(issuer) FROM "+stepsTable+" GROUP BY tool")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var tool, sub, iss string
		if err := rows.Scan(&tool, &sub, &iss); err != nil {
			t.Fatal(err)
		}
		out[tool] = sub + "|" + iss
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func clearStepsSubjects(t *testing.T, a *Audit) {
	t.Helper()
	if _, err := a.DB.ExecContext(context.Background(), "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE 1 SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
}

// The one-time subject fill updates subject in place from otel_logs over the whole table (all retained days, not only 30);
// a second run does nothing.
func TestStepsSubjectBackfill(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	todayAt := clock.Add(-time.Second)
	if todayAt.Before(d0) {
		todayAt = clock
	}
	mcpStep(t, a, d0.AddDate(0, 0, -2).Add(12*time.Hour), "alice@example.com", "github", "d2-alice", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-a", "ambit.token_issuer": "iss-a"})
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(12*time.Hour), "", "github", "d1-bob", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-b"})
	mcpStep(t, a, todayAt, "carol@example.com", "github", "today-carol", rec{"jwt.sub": "sub-c"})
	mcpStep(t, a, d0.AddDate(0, 0, -45).Add(12*time.Hour), "old@example.com", "github", "old45", rec{"jwt.sub": "sub-old"})
	clearStepsSubjects(t, a)
	var have uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(subject != '') FROM "+stepsTable).Scan(&have); err != nil || have != 0 {
		t.Fatalf("before: %d rows with a subject (%v)", have, err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"d2-alice": "sub-a", "d1-bob": "sub-b", "today-carol": "sub-c", "old45": "sub-old"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the subject fill:\n got %v\nwant %v", got, want)
	}
	if got := stepsTableSubjectIssuers(t, a); got["d2-alice"] != "sub-a|iss-a" || got["d1-bob"] != "sub-b|" {
		t.Errorf("subject and issuer after the fill: %v", got)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 4 {
		t.Errorf("%d rows (%v), want 4 (no row added or dropped)", n, err)
	}
	if through, err := stepsStateGet(ctx, a.DB, stateSubjectThrough); err != nil || through == "" {
		t.Errorf("through marker %q (%v)", through, err)
	}
	// A second run is a no-op: even without the raw records, its rows stay.
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs DELETE WHERE LogAttributes['gen_ai.tool.name'] = 'd2-alice' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after a second run:\n got %v\nwant %v", got, want)
	}
}

// The fill is over the whole table, even with a small retention argument: an older day in the table is filled too.
func TestStepsSubjectBackfillCoversWholeTable(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	mcpStep(t, a, d0.AddDate(0, 0, -120).Add(12*time.Hour), "old@example.com", "github", "d120", rec{"jwt.sub": "sub-old"})
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(12*time.Hour), "new@example.com", "github", "d1", rec{"jwt.sub": "sub-new"})
	clearStepsSubjects(t, a)
	if err := a.BackfillStepSubjects(ctx, 2); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"d120": "sub-old", "d1": "sub-new"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("with retention 2 days:\n got %v\nwant %v", got, want)
	}
}

// A run after a stop goes on after the day of the state checkpoint, not from the first day again.
func TestStepsSubjectBackfillResumesAtCheckpoint(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	todayAt := clock.Add(-time.Second)
	if todayAt.Before(d0) {
		todayAt = clock
	}
	mcpStep(t, a, d0.AddDate(0, 0, -2).Add(12*time.Hour), "d2@example.com", "github", "d2", rec{"jwt.sub": "sub-d2"})
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(12*time.Hour), "d1@example.com", "github", "d1", rec{"jwt.sub": "sub-d1"})
	mcpStep(t, a, todayAt, "d0@example.com", "github", "d0", rec{"jwt.sub": "sub-d0"})
	clearStepsSubjects(t, a)
	if err := stepsStatePut(ctx, a.DB, stateSubjectDay, d0.AddDate(0, 0, -2).Format("2006-01-02")+"|all"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs DELETE WHERE LogAttributes['gen_ai.tool.name'] = 'd2' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"d2": "", "d1": "sub-d1", "d0": "sub-d0"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after a resume:\n got %v\nwant %v", got, want)
	}
}

// An erasure before the fill (without any capture window or erased mark, with the link between email and subject older than
// 30 days) leaves nothing for the fill to restore: the fill updates in place and never inserts a row. A subject-only agent
// call is deleted too, and the other rows get their subject.
func TestStepsSubjectBackfillLeavesOutErasedPerson(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	old := d0.AddDate(0, 0, -45).Add(12 * time.Hour)
	recent := d0.AddDate(0, 0, -1).Add(12 * time.Hour)
	mcpStep(t, a, old, "gone@example.com", "crm", "gone-link", rec{"ambit.agent": "grok-bot", "ambit.key_id": "kkkkkkkkkkkk", "jwt.sub": "sub-gone"})
	mcpStep(t, a, recent, "", "crm", "gone-agent", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-gone"})
	mcpStep(t, a, recent.Add(time.Second), "bob@example.com", "crm", "bob-email", rec{"jwt.sub": "sub-bob"})
	mcpStep(t, a, recent.Add(2*time.Second), "", "crm", "bob-agent", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-bob2"})
	clearStepsSubjects(t, a)
	// Capture never opened a window: no salt and no erased mark. The erasure still deletes the Sessions rows.
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	keys, _ := newKeys()
	a.CaptureKeys = keys
	e := &CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}
	res, err := e.Erase(ctx, "admin@example.com", "gone@example.com", "Case 4411")
	if err != nil || res.SessionRows != 2 || res.CaptureRows != 0 {
		t.Fatalf("Erase: %+v (%v), want 2 Sessions rows and 0 capture rows", res, err)
	}
	if got := strings.Join(res.Statements, "\n"); !strings.Contains(got, "LogAttributes['jwt.sub'] IN ('sub-gone')") || !strings.Contains(got, "subject IN ('sub-gone')") {
		t.Errorf("the erasure statements do not include the subject: %s", got)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"bob-email": "sub-bob", "bob-agent": "sub-bob2"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the subject fill:\n got %v\nwant %v", got, want)
	}
}

// An erasure that finishes between two days of the fill is not undone by the next day's update.
func TestStepsSubjectFillErasureBetweenDays(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	d1, d2 := d0.AddDate(0, 0, -2), d0.AddDate(0, 0, -1)
	at1, at2 := d1.Add(12*time.Hour), d2.Add(12*time.Hour)
	mcpStep(t, a, at1, "gone@example.com", "crm", "d1-gone-email", rec{"jwt.sub": "sub-gone"})
	mcpStep(t, a, at1.Add(time.Second), "", "crm", "d1-gone-agent", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-gone"})
	mcpStep(t, a, at1.Add(2*time.Second), "bob@example.com", "crm", "d1-bob", rec{"jwt.sub": "sub-bob"})
	mcpStep(t, a, at2, "gone@example.com", "crm", "d2-gone-email", rec{"jwt.sub": "sub-gone"})
	mcpStep(t, a, at2.Add(time.Second), "", "crm", "d2-gone-agent", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-gone"})
	mcpStep(t, a, at2.Add(2*time.Second), "bob@example.com", "crm", "d2-bob", rec{"jwt.sub": "sub-bob"})
	clearStepsSubjects(t, a)
	// Day 1 is filled, then the erasure runs, then day 2 is filled from the checkpoint.
	if _, err := a.fillSubjectDay(ctx, d1, d2, false); err != nil {
		t.Fatal(err)
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	if n, _, err := store.EraseSteps(ctx, "gone@example.com"); err != nil || n != 4 {
		t.Fatalf("EraseSteps: %d rows (%v), want 4", n, err)
	}
	if err := stepsStatePut(ctx, a.DB, stateSubjectDay, d1.Format("2006-01-02")+"|all"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"d1-bob": "sub-bob", "d2-bob": "sub-bob"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the fill across the erasure:\n got %v\nwant %v", got, want)
	}
}

// Two passes at the same time write the same subject and add no row.
func TestStepsSubjectBackfillRunsTwiceAtOnce(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(12*time.Hour), "a@example.com", "github", "once-a", rec{"jwt.sub": "sub-a"})
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(13*time.Hour), "", "github", "once-b", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-b"})
	clearStepsSubjects(t, a)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- a.BackfillStepSubjects(ctx, 365) }()
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Errorf("a run: %v", err)
		}
	}
	want := map[string]string{"once-a": "sub-a", "once-b": "sub-b"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after two runs at once:\n got %v\nwant %v", got, want)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d rows (%v), want 2", n, err)
	}
}

// A late record that the view writes before or after the fill is kept once, with its subject; the fill does not duplicate or
// drop it.
func TestStepsSubjectFillWithLateViewRecord(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	day := d0.AddDate(0, 0, -1)
	at := day.Add(12 * time.Hour)
	mcpStep(t, a, at, "old@example.com", "github", "old", rec{"jwt.sub": "sub-old"})
	clearStepsSubjects(t, a)
	// The view writes a late record of the same day before the fill.
	mcpStep(t, a, at.Add(time.Second), "late-before@example.com", "github", "late-before", rec{"jwt.sub": "sub-late-before"})
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	// The view writes another late record of the same day after the fill.
	mcpStep(t, a, at.Add(2*time.Second), "late-after@example.com", "github", "late-after", rec{"jwt.sub": "sub-late-after"})
	want := map[string]string{"old": "sub-old", "late-before": "sub-late-before", "late-after": "sub-late-after"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after late records in both orders:\n got %v\nwant %v", got, want)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 3 {
		t.Errorf("%d rows (%v), want 3", n, err)
	}
}

// An upgraded table with a legacy subject-only agent row older than 30 days (empty subject) is deleted by the row identifier
// that matches its raw call in otel_logs; the count includes it.
func TestStepsEraseLegacySubjectOnlyAgentRow(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	at := d0.AddDate(0, 0, -45).Add(12 * time.Hour)
	mcpStep(t, a, at, "gone@example.com", "crm", "gone-email", rec{"ambit.agent": "grok-bot", "ambit.key_id": "kkkkkkkkkkkk", "jwt.sub": "sub-gone"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "gone-agent", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-gone"})
	mcpStep(t, a, at.Add(2*time.Second), "bob@example.com", "crm", "bob", rec{"jwt.sub": "sub-bob"})
	// The shape of a table that 0.9.0 upgraded with ALTER: drop the column and its view, then let ensureSteps bring them back.
	for _, q := range []string{"DROP VIEW " + stepsView, "ALTER TABLE " + stepsTable + " DROP COLUMN subject"} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	var withSubject uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(subject != '') FROM "+stepsTable).Scan(&withSubject); err != nil || withSubject != 0 {
		t.Fatalf("before the erasure: %d old rows with a subject (%v), want 0", withSubject, err)
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	n, _, err := store.EraseSteps(ctx, "gone@example.com")
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	if got, want := stepsTableSubjects(t, a), map[string]string{"bob": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("after the erasure:\n got %v\nwant %v", got, want)
	}
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if got, want := stepsTableSubjects(t, a), map[string]string{"bob": "sub-bob"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after the subject fill:\n got %v\nwant %v", got, want)
	}
}

// The subject match applies only to rows with no email, and matches the token issuer together with the subject when the raw
// call is there: the same subject string under another issuer (or with another explicit email) stays.
func TestStepsEraseSubjectMatchOnlyWithoutEmail(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	const issuerA, issuerB = "https://issuer-a.example", "https://issuer-b.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared", "ambit.token_issuer": issuerA})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "alice-sub", rec{"ambit.agent": "agent-a", "jwt.sub": "shared", "ambit.token_issuer": issuerA})
	mcpStep(t, a, at.Add(2*time.Second), "bob@example.com", "crm", "bob-email", rec{"jwt.sub": "shared", "ambit.token_issuer": issuerA})
	mcpStep(t, a, at.Add(3*time.Second), "", "crm", "other-sub", rec{"ambit.agent": "agent-b", "jwt.sub": "shared", "ambit.token_issuer": issuerB})
	store := ClickHouseCaptureStore{DB: a.DB}
	n, _, err := store.EraseSteps(ctx, "alice@example.com")
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	want := map[string]string{"bob-email": "shared", "other-sub": "shared"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the erasure:\n got %v\nwant %v", got, want)
	}
}

// A row that an older console wrote after the last fill (empty subject and issuer) is filled at the next start; there is no
// permanent done marker.
func TestStepsSubjectFillFillsRowsWrittenLater(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(12*time.Hour), "old@example.com", "github", "old", rec{"jwt.sub": "sub-old", "ambit.token_issuer": "iss-old"})
	clearStepsSubjects(t, a)
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjectIssuers(t, a)["old"]; got != "sub-old|iss-old" {
		t.Fatalf("after the first fill: %q", got)
	}
	late := stepsClock(ctx, a.DB).UTC().Add(time.Second)
	mcpStep(t, a, late, "late@example.com", "github", "late", rec{"jwt.sub": "sub-late", "ambit.token_issuer": "iss-late"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool = 'late' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"old": "sub-old|iss-old", "late": "sub-late|iss-late"}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the second start:\\n got %v\\nwant %v", got, want)
	}
}

// A key (the row's identifying columns) with two different jwt.sub values is ambiguous: it is left empty and counted as left
// empty, never filled with one of them.
func TestStepsSubjectFillSkipsAmbiguousKey(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	at := stepsClock(ctx, a.DB).UTC().Add(-time.Hour)
	mcpStep(t, a, at, "", "crm", "ambig", rec{"ambit.agent": "same-agent", "jwt.sub": "sub-1", "ambit.token_issuer": "iss-1"})
	mcpStep(t, a, at, "", "crm", "ambig", rec{"ambit.agent": "same-agent", "jwt.sub": "sub-2", "ambit.token_issuer": "iss-2"})
	clearStepsSubjects(t, a)
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(subject = '') FROM "+stepsTable+" WHERE tool = 'ambig'").Scan(&left); err != nil || left != 2 {
		t.Errorf("rows left empty: %d (%v), want 2", left, err)
	}
}

// An erasure stores salted tombstones of the subjects it found, and each fill pass ends with a DELETE of the rows with no
// email whose subject matches a tombstone (a row the fill has just filled for an erased person is removed again). The answer
// prints the subjects found for the person.
func TestStepsSubjectFillTombstones(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	at := d0.AddDate(0, 0, -1).Add(12 * time.Hour)
	const secretSub, secretIssuer = "sub-tomb", "https://issuer-tomb.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(time.Second), "bob@example.com", "crm", "bob-email", rec{"jwt.sub": "sub-bob", "ambit.token_issuer": "iss-bob"})
	res, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "alice@example.com", "Case 1")
	if err != nil || res.SessionRows != 1 {
		t.Fatalf("Erase: %+v (%v), want 1 Sessions row", res, err)
	}
	if got := strings.Join(res.Statements, "\n"); !strings.Contains(got, "LogAttributes['jwt.sub'] IN ('"+secretSub+"')") || !strings.Contains(got, "subject IN ('"+secretSub+"')") {
		t.Errorf("the erasure statements do not include the subject: %s", got)
	}
	var tombstones uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsState+" WHERE startsWith(key, '"+stateTombstonePair+"') OR startsWith(key, '"+stateTombstoneAny+"')").Scan(&tombstones); err != nil || tombstones == 0 {
		t.Fatalf("tombstones in the state table: %d (%v)", tombstones, err)
	}
	// A subject-only call of the erased person appears later (raw record and a row that an older console would write with an
	// empty subject and issuer); the fill fills it and the tombstone DELETE removes it.
	insertLog(t, a, at.Add(time.Hour), gwMCP("crm", "late-sub", "tools/call", "", "403", rec{"ambit.refusal": "no-rule", "ambit.agent": "agent-a", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer}))
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool = 'late-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"bob-email": "sub-bob|iss-bob"}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the fill and tombstone delete:\n got %v\nwant %v", got, want)
	}
}

// EraseSteps lower-cases the email with Go strings.ToLower and compares with lowerUTF8: Élise@example.com is found.
func TestStepsEraseUnicodeEmail(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	const email = "Élise@example.com"
	mcpStep(t, a, at, email, "crm", "elise-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-elise", "ambit.token_issuer": "iss-elise"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "elise-sub", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-elise", "ambit.token_issuer": "iss-elise"})
	n, subjects, err := (ClickHouseCaptureStore{DB: a.DB}).EraseSteps(ctx, email)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	if len(subjects) != 1 || subjects[0].Subject != "sub-elise" || subjects[0].Issuer != "iss-elise" {
		t.Errorf("subjects: %+v", subjects)
	}
	if got := stepsTableSubjects(t, a); len(got) != 0 {
		t.Errorf("rows left: %v", got)
	}
}

// A refusal logged with only the token subject is a person row with actor = subject and email = "": it is deleted by the
// actor condition even when its subject column is empty and its raw record is gone.
func TestStepsEraseSubjectOnlyPersonActor(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"jwt.sub": "sub-person", "ambit.token_issuer": "iss-person"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "refusal-sub", rec{"jwt.sub": "sub-person", "ambit.token_issuer": "iss-person", "ambit.refusal": "no-rule"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool = 'refusal-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs DELETE WHERE LogAttributes['gen_ai.tool.name'] = 'refusal-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	n, _, err := (ClickHouseCaptureStore{DB: a.DB}).EraseSteps(ctx, "alice@example.com")
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	if got := stepsTableSubjects(t, a); len(got) != 0 {
		t.Errorf("rows left: %v", got)
	}
}

// An empty issuer means "cannot tell": the subject matches the rows with no email whatever their issuer; a row with
// another explicit email stays.
func TestStepsEraseEmptyIssuerMatchesAnyIssuer(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "other-sub", rec{"ambit.agent": "agent-b", "jwt.sub": "shared", "ambit.token_issuer": "https://issuer-b.example"})
	mcpStep(t, a, at.Add(2*time.Second), "bob@example.com", "crm", "bob-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared", "ambit.token_issuer": "https://issuer-b.example"})
	n, _, err := (ClickHouseCaptureStore{DB: a.DB}).EraseSteps(ctx, "alice@example.com")
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	want := map[string]string{"bob-email": "shared"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("rows left:\n got %v\nwant %v", got, want)
	}
}

// The salt, erased subjects and issuers do not land in system.query_log (the statements that carry them run with
// log_queries = 0); the salted hashes are in the state table only.
func TestStepsSubjectFillNoSensitiveInQueryLog(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	salt, err := keys.Salt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const secretSub, secretIssuer = "secret-subject-2b1f", "https://secret-issuer-2b1f.example"
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	mcpStep(t, a, at, "erase-me@example.com", "crm", "erase-email", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(time.Second), "legacy@example.com", "crm", "legacy", rec{"jwt.sub": "legacy-sub", "ambit.token_issuer": "legacy-iss"})
	clearStepsSubjects(t, a)
	start := stepsClock(ctx, a.DB).UTC().Add(-time.Second)
	if _, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "erase-me@example.com", "Case 1"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "SYSTEM FLUSH LOGS"); err != nil {
		t.Skipf("system.query_log is not readable by this user: %v", err)
	}
	saltHex := hex.EncodeToString(salt)
	needles := []string{saltHex, base64.StdEncoding.EncodeToString(salt), secretSub, secretIssuer, subjectTombstonePairHash(salt, secretSub, secretIssuer)}
	var n uint64
	for _, needle := range needles {
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.query_log WHERE event_time >= toDateTime(?) AND query NOT LIKE '%system.query_log%' AND position(query, ?) > 0`, start.Truncate(time.Second), needle).Scan(&n); err != nil {
			t.Skipf("system.query_log is not readable: %v", err)
		}
		if n != 0 {
			t.Errorf("%d query_log rows contain %q", n, needle)
		}
	}
}

// A person row with no email already holds its subject in actor: the fill sets subject = actor even when its raw record is
// gone (no otel_logs read).
func TestStepsSubjectFillPersonFromActorWithoutRaw(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	at := stepsClock(ctx, a.DB).UTC().Add(-time.Hour)
	mcpStep(t, a, at, "", "crm", "person-sub", rec{"jwt.sub": "sub-person", "ambit.token_issuer": "iss-person"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool = 'person-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs DELETE WHERE LogAttributes['gen_ai.tool.name'] = 'person-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx, 365); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjectIssuers(t, a); got["person-sub"] != "sub-person|" {
		t.Errorf("the person row from actor: %v, want sub-person|", got)
	}
}

// On a replicated table the agent/email lookup is skipped: person rows without email get subject = actor, and the other
// rows stay empty; no joinGet mutation is run.
func TestStepsSubjectFillReplicatedSkipsLookup(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	day := d0.AddDate(0, 0, -1)
	at := day.Add(12 * time.Hour)
	mcpStep(t, a, at, "email@example.com", "crm", "email-row", rec{"jwt.sub": "sub-email", "ambit.token_issuer": "iss-email"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "agent-row", rec{"ambit.agent": "agent-a", "jwt.sub": "sub-agent", "ambit.token_issuer": "iss-agent"})
	mcpStep(t, a, at.Add(2*time.Second), "", "crm", "person-row", rec{"jwt.sub": "sub-person", "ambit.token_issuer": "iss-person"})
	clearStepsSubjects(t, a)
	if _, err := a.fillSubjectDay(ctx, day, day.AddDate(0, 0, 1), true); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"email-row": "|", "agent-row": "|", "person-row": "sub-person|"}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("on a replicated table:\n got %v\nwant %v", got, want)
	}
}
