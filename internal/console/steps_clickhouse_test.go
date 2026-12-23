package console

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
// On an older external ClickHouse the backfill's INSERT SELECT is deduplicated by its block hash. After an ALTER DELETE
// (the cutover day, before the checkpoint is written) the rows are gone but the block hash is not, so the same copy
// must not be removed as a repeat: insert_deduplicate = 0 makes the copy write the rows again.
func TestStepsBackfillCopyAfterAlterDelete(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" MODIFY SETTING non_replicated_deduplication_window = 1000"); err != nil {
		t.Fatalf("set non_replicated_deduplication_window on the Sessions table: %v", err)
	}
	// On ClickHouse 26.3 the default deduplicate_insert_select = enable_when_possible skips this INSERT SELECT because
	// its SELECT has no ORDER BY, and deduplicate_insert = enable overrides insert_deduplicate: set both on this test's
	// connection so the second copy would be removed as a repeat of the first block unless insert_deduplicate = 0
	// turns deduplication off. (force_enable refuses a SELECT without ORDER BY, and also overrides insert_deduplicate.)
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"deduplicate_insert_select": "enable_even_for_bad_queries",
		"deduplicate_insert":        "backward_compatible_choice",
	}))
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mcpStep(t, a, day.Add(time.Hour), "copy@example.com", "github", "copy1", nil)
	for i := 1; i <= 2; i++ {
		n, err := a.backfillDay(ctx, day, day.AddDate(0, 0, 1), true)
		if err != nil || n != 1 {
			t.Fatalf("copy %d: rows %d, err %v; want 1 row", i, n, err)
		}
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE ts >= "+stepsTimeSQL(day.Format(stepsTimeLayout))+" AND ts < "+stepsTimeSQL(day.AddDate(0, 0, 1).Format(stepsTimeLayout))).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows after two copies with ALTER DELETE between: %d (%v), want 1", n, err)
	}
}

// On ClickHouse 26.3 deduplicate_insert = enable overrides insert_deduplicate = 0, so a backfill copy can be dropped as
// a duplicate of an earlier block while otel_logs holds rows for that day. backfillDay must return an error then, so
// the day is not checkpointed and is tried again; a day without rows in otel_logs is no error.
func TestStepsBackfillDroppedCopyIsAnError(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	oldGrace, oldLead := stepsGrace, stepsLead
	stepsGrace, stepsLead = 0, 0
	t.Cleanup(func() { stepsGrace, stepsLead = oldGrace, oldLead })
	if err := ensureStepsAt(ctx, a.DB, 365, stepsNow(ctx, a.DB)); err != nil {
		t.Fatal(err)
	}
	cut, _, err := stepsCutover(ctx, a.DB)
	if err != nil {
		t.Fatal(err)
	}
	day := cut.Truncate(24 * time.Hour)
	end := day.AddDate(0, 0, 1)
	if cut.Before(end) {
		end = cut
	}
	lo, hi := stepsTimeSQL(day.Format(stepsTimeLayout)), stepsTimeSQL(end.Format(stepsTimeLayout))
	seedAt := end.Add(-time.Millisecond)
	if seedAt.Before(day) {
		t.Fatalf("the cutover %v is at the start of its day", cut)
	}
	mcpStep(t, a, seedAt, "dropped@example.com", "github", "dropped", nil)
	// A day with only a record that is not a call (a protocol message): the copy leaves 0 rows on purpose.
	other := day.AddDate(0, 0, -3)
	insertLog(t, a, other.Add(12*time.Hour), gwMCP("github", "tools", "tools/list", "other@example.com", "200", nil))
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" MODIFY SETTING non_replicated_deduplication_window = 1000"); err != nil {
		t.Fatalf("set non_replicated_deduplication_window on the Sessions table: %v", err)
	}
	// deduplicate_insert = enable overrides insert_deduplicate = 0, and enable_even_for_bad_queries deduplicates this
	// INSERT SELECT without ORDER BY: a second copy of the same day is dropped while otel_logs has its row.
	dropCtx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"deduplicate_insert":        "enable",
		"deduplicate_insert_select": "enable_even_for_bad_queries",
	}))
	if n, err := a.backfillDay(dropCtx, day, end, true); err != nil || n != 1 {
		t.Fatalf("first copy: rows %d, err %v; want 1", n, err)
	}
	if err := a.BackfillSteps(dropCtx, 365); err == nil || !strings.Contains(err.Error(), "backfill of "+day.Format("2006-01-02")) {
		t.Fatalf("BackfillSteps with a dropped copy: %v; want an error for %s", err, day.Format("2006-01-02"))
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE ts >= "+lo+" AND ts < "+hi).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows after the dropped copy: %d (%v), want 0", n, err)
	}
	if v, err := stepsStateGet(ctx, a.DB, stateDay); err != nil {
		t.Fatal(err)
	} else if strings.HasPrefix(v, day.Format("2006-01-02")+"|") {
		t.Errorf("the dropped day was checkpointed: %q", v)
	}
	// The next run tries the day again; with the default settings the copy is stored.
	if err := a.BackfillSteps(ctx, 365); err != nil {
		t.Fatalf("BackfillSteps after the dropped copy: %v", err)
	}
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE ts >= "+lo+" AND ts < "+hi).Scan(&n); err != nil || n != 1 {
		t.Errorf("rows after the retry: %d (%v), want 1", n, err)
	}
	otherLo, otherHi := stepsTimeSQL(other.Format(stepsTimeLayout)), stepsTimeSQL(other.AddDate(0, 0, 1).Format(stepsTimeLayout))
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE ts >= "+otherLo+" AND ts < "+otherHi).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows of the day with only a non-call record: %d (%v), want 0", n, err)
	}
	if v, err := stepsStateGet(ctx, a.DB, stateDay); err != nil {
		t.Fatal(err)
	} else if !strings.HasPrefix(v, day.Format("2006-01-02")+"|") {
		t.Errorf("the day with only a non-call record was not checkpointed through: %q", v)
	}
	// A day without rows in otel_logs is no error.
	empty := day.AddDate(0, 0, -2)
	if n, err := a.backfillDay(ctx, empty, empty.AddDate(0, 0, 1), false); err != nil || n != 0 {
		t.Errorf("a day without rows: rows %d, err %v; want 0, nil", n, err)
	}
}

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

// The subject fill sets subject = actor on person rows with no email (actor_kind person), over the whole table and at each
// start. Agent rows and email rows keep an empty subject (no otel_logs lookup), and issuer stays empty there.
func TestStepsSubjectFillPersonRowsOnly(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	mcpStep(t, a, at, "alice@example.com", "github", "email-row", rec{"jwt.sub": "sub-email", "ambit.token_issuer": "iss-email"})
	mcpStep(t, a, at.Add(time.Second), "", "github", "person-row", rec{"jwt.sub": "sub-person", "ambit.token_issuer": "iss-person"})
	mcpStep(t, a, at.Add(2*time.Second), "", "github", "agent-row", rec{"ambit.agent": "agent-a", "jwt.sub": "sub-agent", "ambit.token_issuer": "iss-agent"})
	clearStepsSubjects(t, a)
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"email-row": "|", "person-row": "sub-person|", "agent-row": "|"}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the subject fill:\n got %v\nwant %v", got, want)
	}
	// A second run is a no-op and adds no row.
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after a second run:\n got %v\nwant %v", got, want)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 3 {
		t.Errorf("%d rows (%v), want 3", n, err)
	}
	var watermarks uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsState+" WHERE key IN ('subject_through', 'subject_day')").Scan(&watermarks); err != nil || watermarks != 0 {
		t.Errorf("subject fill watermarks in the state table: %d (%v), want 0", watermarks, err)
	}
}

// The person-row fill covers the whole table with no retention argument or watermark: an old person row is filled too.
func TestStepsSubjectFillCoversWholeTable(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	mcpStep(t, a, d0.AddDate(0, 0, -120).Add(12*time.Hour), "", "github", "d120", rec{"jwt.sub": "sub-old"})
	mcpStep(t, a, d0.AddDate(0, 0, -1).Add(12*time.Hour), "", "github", "d1", rec{"jwt.sub": "sub-new"})
	clearStepsSubjects(t, a)
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"d120": "sub-old", "d1": "sub-new"}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, map[string]string{"d120": "sub-old|", "d1": "sub-new|"}) {
		t.Errorf("after the fill:\n got %v\nwant %v", got, want)
	}
}

// A person row that an older console wrote after the last start (empty subject) is filled at the next start; there is no
// permanent done marker, and issuer stays empty there.
func TestStepsSubjectFillFillsRowsWrittenLater(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if _, err := a.DB.ExecContext(ctx, "TRUNCATE TABLE "+stepsState); err != nil {
		t.Fatal(err)
	}
	clock := stepsClock(ctx, a.DB).UTC()
	at := clock.Add(-2 * time.Hour)
	mcpStep(t, a, at, "", "github", "old", rec{"jwt.sub": "sub-old", "ambit.token_issuer": "iss-old"})
	clearStepsSubjects(t, a)
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjectIssuers(t, a)["old"]; got != "sub-old|" {
		t.Fatalf("after the first fill: %q", got)
	}
	late := clock.Add(-time.Second)
	mcpStep(t, a, late, "", "github", "late", rec{"jwt.sub": "sub-late", "ambit.token_issuer": "iss-late"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool = 'late' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"old": "sub-old|", "late": "sub-late|"}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the second start:\n got %v\nwant %v", got, want)
	}
}

// Two passes at the same time write the same subject and add no row.
func TestStepsSubjectFillRunsTwiceAtOnce(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	mcpStep(t, a, at, "", "github", "once-a", rec{"jwt.sub": "sub-a"})
	mcpStep(t, a, at.Add(time.Second), "", "github", "once-b", rec{"jwt.sub": "sub-b"})
	clearStepsSubjects(t, a)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- a.BackfillStepSubjects(ctx) }()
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

// A late record that the view writes before or after the fill is kept once, with its subject; the fill updates only the
// old person row and does not duplicate or drop the new rows.
func TestStepsSubjectFillWithLateViewRecord(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	mcpStep(t, a, at, "", "github", "old", rec{"jwt.sub": "sub-old"})
	clearStepsSubjects(t, a)
	mcpStep(t, a, at.Add(time.Second), "", "github", "late-before", rec{"jwt.sub": "sub-late-before"})
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	mcpStep(t, a, at.Add(2*time.Second), "", "github", "late-after", rec{"jwt.sub": "sub-late-after"})
	want := map[string]string{"old": "sub-old", "late-before": "sub-late-before", "late-after": "sub-late-after"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after late records in both orders:\n got %v\nwant %v", got, want)
	}
	var n int
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&n); err != nil || n != 3 {
		t.Errorf("%d rows (%v), want 3", n, err)
	}
}

// A person row with no email already holds its subject in actor: the fill sets subject = actor even when its raw record is
// gone (no otel_logs read), and leaves issuer empty.
func TestStepsSubjectFillPersonFromActorWithoutRaw(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsClock(ctx, a.DB).UTC().Add(-time.Hour)
	mcpStep(t, a, at, "", "crm", "person-sub", rec{"jwt.sub": "sub-person", "ambit.token_issuer": "iss-person"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool = 'person-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE otel_logs DELETE WHERE LogAttributes['gen_ai.tool.name'] = 'person-sub' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjectIssuers(t, a); got["person-sub"] != "sub-person|" {
		t.Errorf("the person row from actor: %v, want sub-person|", got)
	}
}

// An erasure stores salted tombstones of the subjects it found (pairs, every subject and subjects without an issuer) and
// each fill pass ends with deterministic DELETEs of the rows with no email whose issuer and subject match them. A row with
// an empty issuer matches by subject; a row with another issuer does not match a pair tombstone; an empty issuer at the
// erasure is a wildcard over the no-email rows, the same policy as the direct erasure.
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
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	const secretSub, secretIssuer = "sub-tomb", "https://issuer-tomb.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(time.Second), "bob@example.com", "crm", "bob-email", rec{"jwt.sub": "sub-bob", "ambit.token_issuer": "iss-bob"})
	res, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "Alice@Example.com", "", "Case 1")
	if err != nil || res.SessionRows != 1 {
		t.Fatalf("Erase: %+v (%v), want 1 Sessions row", res, err)
	}
	joined := strings.Join(res.Statements, "\n")
	for _, want := range []string{
		"lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('alice@example.com')",
		"LogAttributes['jwt.sub'] = '" + secretSub + "'",
		"LogAttributes['ambit.token_issuer'] = '" + secretIssuer + "'",
		"lowerUTF8(email) = lowerUTF8('alice@example.com')",
		"email = '' AND subject IN ('" + secretSub + "')",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the erasure statements do not include %q: %s", want, joined)
		}
	}
	var pairTombs, subTombs uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(startsWith(key, '"+stateTombstonePair+"')), countIf(startsWith(key, '"+stateTombstoneSubject+"')) FROM "+stepsState).Scan(&pairTombs, &subTombs); err != nil || pairTombs == 0 || subTombs == 0 {
		t.Fatalf("tombstones in the state table: pair %d subject %d (%v)", pairTombs, subTombs, err)
	}
	// A subject-only call of the erased person appears later: the pair row is deleted, a row with empty issuer (cannot tell)
	// is deleted by the subject tombstone, a row with another issuer and another subject stay.
	mcpStep(t, a, at.Add(2*time.Hour), "", "crm", "late-pair", rec{"ambit.agent": "agent-a", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(3*time.Hour), "", "crm", "late-other-issuer", rec{"ambit.agent": "agent-b", "jwt.sub": secretSub, "ambit.token_issuer": "https://issuer-other.example"})
	mcpStep(t, a, at.Add(4*time.Hour), "", "crm", "late-no-issuer", rec{"ambit.agent": "agent-c", "jwt.sub": secretSub})
	mcpStep(t, a, at.Add(5*time.Hour), "", "crm", "late-other-sub", rec{"ambit.agent": "agent-d", "jwt.sub": "sub-other", "ambit.token_issuer": secretIssuer})
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"bob-email":         "sub-bob|iss-bob",
		"late-other-issuer": secretSub + "|https://issuer-other.example",
		"late-other-sub":    "sub-other|" + secretIssuer,
	}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the fill and tombstone delete:\n got %v\nwant %v", got, want)
	}
	// An empty issuer at the erasure is a wildcard: carol's call has no issuer, so a later subject-only row of her subject
	// under any issuer is deleted too.
	mcpStep(t, a, at.Add(6*time.Hour), "carol@example.com", "crm", "carol-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-wild"})
	if _, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "carol@example.com", "", "Case 2"); err != nil {
		t.Fatal(err)
	}
	mcpStep(t, a, at.Add(7*time.Hour), "", "crm", "late-wild", rec{"ambit.agent": "agent-e", "jwt.sub": "sub-wild", "ambit.token_issuer": "https://issuer-any.example"})
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stepsTableSubjectIssuers(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after an empty issuer tombstone delete:\n got %v\nwant %v", got, want)
	}
}

// A missing state table is an error with a clear text: the erasure does not delete the Sessions rows and lose the link to
// the tombstones.
func TestStepsTombstonesNeedStateTable(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"jwt.sub": "sub-a", "ambit.token_issuer": "https://issuer-a.example"})
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "DROP TABLE "+stepsState+" SYNC"); err != nil {
		t.Fatal(err)
	}
	err := ClickHouseCaptureStore{DB: a.DB}.AddSubjectTombstones(ctx, "0123456789abcdef", nil, nil, []string{"0123456789abcdef0123456789abcdef"}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), stepsState) || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("AddSubjectTombstones without the state table: %v", err)
	}
	_, err = (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "alice@example.com", "", "Case 1")
	if err == nil || !strings.Contains(err.Error(), stepsState) || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("Erase without the state table: %v", err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE email = 'alice@example.com'").Scan(&left); err != nil || left != 1 {
		t.Errorf("Sessions rows after the failed erasure: %d (%v), want 1 left", left, err)
	}
}

// U13 (FX8c): an address with two persons. EraseSteps for the former person only deletes rows of its period matching the
// address (email or actor); the current person's rows stay. For the current person it deletes its period and subject IN S.
func TestStepsErasePersonPeriod(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	store := ClickHouseCaptureStore{DB: a.DB}
	const addr = "two@example.com"
	t1 := stepsT0 // the change from the former person to the current person
	now := t1.Add(24 * time.Hour)
	insert := func(ts time.Time, email, actor, actorKind, subject, tool string) {
		t.Helper()
		q := "INSERT INTO " + stepsTable + " (ts, actor, actor_kind, email, subject, issuer, kind, outcome, tool) VALUES (?, ?, ?, ?, ?, '', 'mcp', 'ok', ?)"
		if _, err := a.DB.ExecContext(ctx, q, ts, actor, actorKind, email, subject, tool); err != nil {
			t.Fatal(err)
		}
	}
	// Former person's period (zero..t1).
	insert(t1.Add(-2*time.Hour), addr, addr, "person", "", "former-email")
	insert(t1.Add(-time.Hour), "", addr, "person", "sub-old", "former-actor")
	insert(t1.Add(-30*time.Minute), "", "agent-old", "agent", "sub-old", "former-subject")
	// Current person's period (t1..now): subject S = sub-current.
	insert(t1.Add(time.Hour), addr, addr, "person", "", "current-email")
	insert(t1.Add(2*time.Hour), "", "agent-new", "agent", "sub-current", "current-subject-noemail")
	insert(t1.Add(3*time.Hour), "other@example.com", "k", "key", "sub-current", "current-subject-otheremail")
	insert(now.Add(time.Hour), addr, addr, "person", "", "after-now")

	formerScope := &EraseScope{Multi: true, Person: "p-former", To: t1}
	n, err := store.EraseSteps(ctx, addr, ErasedIdentity{Scope: formerScope})
	if err != nil || n != 2 {
		t.Fatalf("former EraseSteps: %d rows (%v), want 2", n, err)
	}
	count := func(tool string) uint64 {
		t.Helper()
		var c uint64
		if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = ?", tool).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	for tool, want := range map[string]uint64{
		"former-email": 0, "former-actor": 0, "former-subject": 1,
		"current-email": 1, "current-subject-noemail": 1, "current-subject-otheremail": 1, "after-now": 1,
	} {
		if got := count(tool); got != want {
			t.Errorf("after the former erasure, %s rows = %d, want %d", tool, got, want)
		}
	}
	curScope := &EraseScope{Multi: true, Person: "p-current", From: t1, To: now, Subjects: []string{"sub-current"}}
	n, err = store.EraseSteps(ctx, addr, ErasedIdentity{Scope: curScope})
	if err != nil || n != 3 {
		t.Fatalf("current EraseSteps: %d rows (%v), want 3 (the email, the two subject rows in the period)", n, err)
	}
	for tool, want := range map[string]uint64{
		"former-subject": 1, "current-email": 0, "current-subject-noemail": 0, "current-subject-otheremail": 0, "after-now": 1,
	} {
		if got := count(tool); got != want {
			t.Errorf("after the current erasure, %s rows = %d, want %d", tool, got, want)
		}
	}
}

// U13 (FX8c): the Sessions copy and the subject fill respect the period stored with an erased mark and with the subject
// tombstones: an address with two persons keeps the other person's rows in the same copied day.
func TestStepsBackfillPersonScopedErasure(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	oldGrace, oldLead := stepsGrace, stepsLead
	stepsGrace, stepsLead = 0, 0
	t.Cleanup(func() { stepsGrace, stepsLead = oldGrace, oldLead })
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "DROP VIEW "+stepsView); err != nil {
		t.Fatal(err)
	}
	if err := ensureStepsAt(ctx, a.DB, 365, stepsNow(ctx, a.DB)); err != nil {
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
	cut, _, err := stepsCutover(ctx, a.DB)
	if err != nil {
		t.Fatal(err)
	}
	day := cut.Truncate(24*time.Hour).AddDate(0, 0, -1)
	at := day.Add(12 * time.Hour)
	t1 := at.Add(time.Hour)     // change from the former person to the current person
	t2 := at.Add(2 * time.Hour) // end of the erased current person's period
	const addr, subCur = "two@example.com", "sub-cur"
	mcpStep(t, a, t1.Add(-time.Minute), addr, "crm", "former-email", rec{})
	mcpStep(t, a, t1.Add(time.Minute), addr, "crm", "current-email", rec{})
	mcpStep(t, a, t1.Add(-2*time.Minute), "", "crm", "former-subject", rec{"ambit.agent": "agent-f", "jwt.sub": subCur})
	mcpStep(t, a, t1.Add(2*time.Minute), "", "crm", "current-subject", rec{"ambit.agent": "agent-c", "jwt.sub": subCur})
	mcpStep(t, a, t1.Add(-time.Minute), "other-former@example.com", "crm", "former-subject-otheremail", rec{"jwt.sub": subCur})
	mcpStep(t, a, t1.Add(time.Minute), "other-current@example.com", "crm", "current-subject-otheremail", rec{"jwt.sub": subCur})
	// A row whose actor is the address with no email column: the erased mark's address matches both columns.
	mcpStep(t, a, t1.Add(-time.Minute), "", "crm", "former-actor", rec{"jwt.sub": addr})
	addrHash, err := keys.SubjectHash(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.MarkErasedPeriod(ctx, addrHash, time.Time{}, t1); err != nil {
		t.Fatal(err)
	}
	// S (the current person's raw subject) matches rows with any email, only in the current person's period.
	if err := (ClickHouseCaptureStore{DB: a.DB}).AddSubjectTombstones(ctx, captureSaltFingerprint(salt), &EraseScope{From: t1, To: t2}, []string{subjectTombstoneHash(salt, subCur)}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillSteps(ctx, 2); err != nil {
		t.Fatal(err)
	}
	insert := func(ts time.Time, tool string) {
		t.Helper()
		q := "INSERT INTO " + stepsTable + " (ts, actor, actor_kind, email, subject, issuer, kind, outcome, tool) VALUES (?, 'agent-x', 'agent', '', ?, '', 'mcp', 'ok', ?)"
		if _, err := a.DB.ExecContext(ctx, q, ts, subCur, tool); err != nil {
			t.Fatal(err)
		}
	}
	// The same subject outside the erased period stays in the creation copy; the fill deletes only the period's row.
	insert(t1.Add(-3*time.Minute), "former-subject-late")
	insert(t1.Add(3*time.Minute), "current-subject-late")
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(tool string) uint64 {
		t.Helper()
		var c uint64
		if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = ?", tool).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	for tool, want := range map[string]uint64{
		"former-email": 0, "current-email": 1, "former-actor": 0,
		"former-subject": 1, "current-subject": 0,
		"former-subject-otheremail": 1, "current-subject-otheremail": 0,
		"former-subject-late": 1, "current-subject-late": 0,
	} {
		if got := count(tool); got != want {
			t.Errorf("after the scoped copy and fill, %s rows = %d, want %d", tool, got, want)
		}
	}
}

// U13 (FX8c): one person on the address: as before, plus subject IN S (raw subjects still kept in the record).
func TestStepsEraseSinglePersonRecordSubjects(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	store := ClickHouseCaptureStore{DB: a.DB}
	const addr = "one@example.com"
	at := stepsT0
	insert := func(ts time.Time, email, subject, tool string) {
		t.Helper()
		q := "INSERT INTO " + stepsTable + " (ts, actor, actor_kind, email, subject, issuer, kind, outcome, tool) VALUES (?, 'a', 'agent', ?, ?, '', 'mcp', 'ok', ?)"
		if _, err := a.DB.ExecContext(ctx, q, ts, email, subject, tool); err != nil {
			t.Fatal(err)
		}
	}
	insert(at, addr, "", "one-email")
	insert(at, "other@example.com", "sub-s", "one-subject")
	insert(at, "", "sub-other", "other-subject")
	insert(at.Add(2*time.Hour), addr, "", "one-after")
	n, err := store.EraseSteps(ctx, addr, ErasedIdentity{Scope: &EraseScope{Person: "p-one", To: at.Add(time.Hour), Subjects: []string{"sub-s"}}})
	if err != nil || n != 2 {
		t.Fatalf("single-person EraseSteps: %d (%v), want 2", n, err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&left); err != nil || left != 2 {
		t.Fatalf("%d rows left (%v), want 2 (other-subject and the row after the erasure time)", left, err)
	}
	if got := stepsTableSubjects(t, a); len(got) != 2 || got["other-subject"] != "sub-other" || got["one-after"] != "" {
		t.Fatalf("remaining rows: %v", got)
	}
}

// The identity search reads otel_logs even when the Sessions table does not exist yet, and the printed statements are
// issuer-aware and lower-case the email the same way as the console's DELETE.
func TestStepsFindErasedSubjectsWithoutSessionsTable(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	for _, q := range []string{"DROP VIEW " + stepsView, "DROP TABLE " + stepsTable} {
		if _, err := a.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	const sub, issuer = "sub-raw-only", "https://issuer-raw-only.example"
	insertLog(t, a, at, gwMCP("crm", "raw-only", "tools/call", "alice@example.com", "200", rec{"ambit.agent": "grok-bot", "jwt.sub": sub, "ambit.token_issuer": issuer}))
	res, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "Alice@Example.com", "", "Case 9")
	if err != nil || res.SessionRows != 0 {
		t.Fatalf("Erase without a Sessions table: %+v (%v)", res, err)
	}
	joined := strings.Join(res.Statements, "\n")
	for _, want := range []string{
		"lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('alice@example.com')",
		"LogAttributes['ambit.token_issuer'] = '" + issuer + "'",
		"lowerUTF8(email) = lowerUTF8('alice@example.com')",
		"subject IN ('" + sub + "')",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the erasure statements do not include %q: %s", want, joined)
		}
	}
	var tombstones uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsState+" WHERE startsWith(key, '"+stateTombstonePair+"') OR startsWith(key, '"+stateTombstoneSubject+"')").Scan(&tombstones); err != nil || tombstones == 0 {
		t.Fatalf("tombstones stored from otel_logs without a Sessions table: %d (%v)", tombstones, err)
	}
}

// A table that 0.9.0 upgraded without the subject column still has the legacy agent row found by the raw call key; the
// identities are read from otel_logs and the row and the email row are deleted.
func TestStepsEraseLegacySubjectOnlyAgentRow(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	clock := stepsClock(ctx, a.DB).UTC()
	d0 := clock.Truncate(24 * time.Hour)
	at := d0.AddDate(0, 0, -45).Add(12 * time.Hour)
	mcpStep(t, a, at, "gone@example.com", "crm", "gone-email", rec{"ambit.agent": "grok-bot", "ambit.key_id": "kkkkkkkkkkkk", "jwt.sub": "sub-gone"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "gone-agent", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-gone"})
	mcpStep(t, a, at.Add(2*time.Second), "bob@example.com", "crm", "bob", rec{"jwt.sub": "sub-bob"})
	// The shape of a table that 0.9.0 upgraded with ALTER: drop the columns and the view, then let ensureSteps bring them back.
	for _, q := range []string{"DROP VIEW " + stepsView, "ALTER TABLE " + stepsTable + " DROP COLUMN subject, DROP COLUMN issuer"} {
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
	subjects, err := store.FindErasedIdentity(ctx, "gone@example.com")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.EraseSteps(ctx, "gone@example.com", subjects)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	if got, want := stepsTableSubjects(t, a), map[string]string{"bob": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("after the erasure:\n got %v\nwant %v", got, want)
	}
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	var bob uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&bob); err != nil || bob != 1 {
		t.Errorf("bob rows: %d (%v), want 1", bob, err)
	}
}

// The subject match applies only to rows with no email, and matches the token issuer together with the subject: the same
// subject string under another issuer (or with another explicit email) stays.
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
	subjects, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.EraseSteps(ctx, "alice@example.com", subjects)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	want := map[string]string{"bob-email": "shared", "other-sub": "shared"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after the erasure:\n got %v\nwant %v", got, want)
	}
}

// A row with no email and an empty issuer (cannot tell) matches the subject of the erased pair; a row with another issuer
// does not.
func TestStepsEraseRowWithoutIssuerMatched(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	const issuerA, issuerB = "https://issuer-a.example", "https://issuer-b.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared", "ambit.token_issuer": issuerA})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "no-issuer", rec{"ambit.agent": "agent-a", "jwt.sub": "shared"})
	mcpStep(t, a, at.Add(2*time.Second), "", "crm", "other-issuer", rec{"ambit.agent": "agent-b", "jwt.sub": "shared", "ambit.token_issuer": issuerB})
	store := ClickHouseCaptureStore{DB: a.DB}
	subjects, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.EraseSteps(ctx, "alice@example.com", subjects)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	if got, want := stepsTableSubjects(t, a), map[string]string{"other-issuer": "shared"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after the erasure:\n got %v\nwant %v", got, want)
	}
}

// The person-actor match (a legacy person row with no email and empty subject) uses the issuer when the row has one: the
// row under the erased pair's issuer and the row with no issuer are deleted, the same actor under another issuer stays.
func TestStepsErasePersonActorIssuer(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	const issuerA, issuerB = "https://issuer-a.example", "https://issuer-b.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"jwt.sub": "shared", "ambit.token_issuer": issuerA})
	for i, r := range []struct{ tool, issuer string }{{"actor-a", issuerA}, {"actor-b", issuerB}, {"actor-empty", ""}} {
		q := "INSERT INTO " + stepsTable + " (ts, actor, actor_kind, email, subject, issuer, kind, outcome, tool) VALUES (?, 'shared', 'person', '', '', ?, 'mcp', 'ok', ?)"
		if _, err := a.DB.ExecContext(ctx, q, at.Add(time.Duration(i+1)*time.Second), r.issuer, r.tool); err != nil {
			t.Fatal(err)
		}
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	subjects, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.EraseSteps(ctx, "alice@example.com", subjects)
	if err != nil || n != 3 {
		t.Fatalf("EraseSteps: %d rows (%v), want 3 (email row, actor under issuer A, actor with no issuer)", n, err)
	}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, map[string]string{"actor-b": ""}) {
		t.Errorf("after the erasure:\n got %v", got)
	}
}

// The raw-call key match uses the subject-only raw call of the person and the row's issuer: a legacy row with the
// person's raw key but another issuer stays, and the same row with an empty issuer (cannot tell) is deleted.
func TestStepsEraseLegacyRawKeyIssuer(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	const issuerA, issuerB = "https://issuer-a.example", "https://issuer-b.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared", "ambit.token_issuer": issuerA})
	// A subject-only raw call of alice; its Sessions row is the legacy row (empty email and subject, actor_kind agent).
	mcpStep(t, a, at.Add(time.Second), "", "crm", "legacy-src", rec{"ambit.agent": "old-agent", "jwt.sub": "shared", "ambit.token_issuer": issuerA})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = ? WHERE tool = 'legacy-src' SETTINGS mutations_sync = 2", issuerB); err != nil {
		t.Fatal(err)
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	id, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Subjects) != 1 || id.Subjects[0] != (ErasedSubject{Subject: "shared", Issuer: issuerA}) {
		t.Fatalf("subjects: %+v", id.Subjects)
	}
	if len(id.LegacyKeys) != 1 || id.LegacyKeys[0].Issuer != issuerA {
		t.Fatalf("legacy keys: %+v, want one key with issuer A", id.LegacyKeys)
	}
	// The email row is deleted; the legacy row with another issuer stays.
	if n, err := store.EraseSteps(ctx, "alice@example.com", id); err != nil || n != 1 {
		t.Fatalf("EraseSteps with another issuer on the row: %d rows (%v), want 1 (only the email row)", n, err)
	}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, map[string]string{"legacy-src": ""}) {
		t.Errorf("the row with another issuer was deleted: %v", got)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE issuer = '' WHERE tool = 'legacy-src' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if n, err := store.EraseSteps(ctx, "alice@example.com", id); err != nil || n != 1 {
		t.Fatalf("EraseSteps with an empty issuer on the row: %d rows (%v), want 1", n, err)
	}
	if got := stepsTableSubjects(t, a); len(got) != 0 {
		t.Errorf("rows left: %v", got)
	}
}

// Duplicate subject-only raw calls of the same person with the same key (two subjects) all belong to the person, so the
// legacy rows with that key are deleted; the unambiguous key of the same person deletes its legacy row too. A key shared
// with another person is tested in TestStepsEraseAmbiguousKeyTwoPeople.
func TestStepsEraseAmbiguousRawKey(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	// Alice's email calls identify her two token pairs.
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email-1", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-1", "ambit.token_issuer": "iss-1"})
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email-2", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-2", "ambit.token_issuer": "iss-2"})
	// Two subject-only raw calls of alice with the same key columns (same time, agent, server, tool) and different subjects,
	// plus one with a unique key.
	mcpStep(t, a, at.Add(time.Second), "", "crm", "dup-key", rec{"ambit.agent": "old-agent", "jwt.sub": "sub-1", "ambit.token_issuer": "iss-1"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "dup-key", rec{"ambit.agent": "old-agent", "jwt.sub": "sub-2", "ambit.token_issuer": "iss-2"})
	mcpStep(t, a, at.Add(2*time.Second), "", "crm", "unique-key", rec{"ambit.agent": "old-agent", "jwt.sub": "sub-1", "ambit.token_issuer": "iss-1"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '', issuer = '' WHERE tool IN ('dup-key', 'unique-key') SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	id, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Subjects) != 2 {
		t.Fatalf("subjects: %+v", id.Subjects)
	}
	if len(id.LegacyKeys) != 3 { // two issuers for the duplicate key + one for the unique key
		t.Fatalf("legacy keys: %+v, want 3 entries", id.LegacyKeys)
	}
	// Two email rows, two duplicate legacy rows and the unique legacy row are deleted.
	n, err := store.EraseSteps(ctx, "alice@example.com", id)
	if err != nil || n != 5 {
		t.Fatalf("EraseSteps: %d rows (%v), want 5 (two email rows, two duplicate rows and one unique row)", n, err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d legacy rows left (%v), want 0", left, err)
	}
}

// A subject-only raw-call key shared by two different people (the same eight identifying columns) is kept: the legacy
// row of the erased person stays because a raw call with that key belongs to another person.
func TestStepsEraseAmbiguousKeyTwoPeople(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	// Alice's email call gives her token pair; both alice and bob have a subject-only raw call with the same key.
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "sub-a", "ambit.token_issuer": "iss-a"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "same-key", rec{"ambit.agent": "old-agent", "jwt.sub": "sub-a", "ambit.token_issuer": "iss-a"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "same-key", rec{"ambit.agent": "old-agent", "jwt.sub": "sub-b", "ambit.token_issuer": "iss-b"})
	// Alice's subject-only row is a legacy row (no email, no subject, actor_kind agent); bob's row keeps its subject.
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE email = '', subject = '', issuer = '' WHERE email = '' AND subject = 'sub-a' AND tool = 'same-key' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	store := ClickHouseCaptureStore{DB: a.DB}
	id, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(id.LegacyKeys) != 0 {
		t.Errorf("legacy keys: %+v, want none (the key maps to two raw calls of two people)", id.LegacyKeys)
	}
	if n, err := store.EraseSteps(ctx, "alice@example.com", id); err != nil || n != 1 {
		t.Fatalf("EraseSteps: %d rows (%v), want 1 (only alice's email row)", n, err)
	}
	var legacy uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'same-key' AND email = '' AND subject = ''").Scan(&legacy); err != nil || legacy != 1 {
		t.Errorf("legacy row left: %d (%v), want 1", legacy, err)
	}
	var bob uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'same-key' AND email = '' AND subject = 'sub-b'").Scan(&bob); err != nil || bob != 1 {
		t.Errorf("bob's row left: %d (%v), want 1", bob, err)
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
	s := ClickHouseCaptureStore{DB: a.DB}
	subjects, err := s.FindErasedIdentity(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	if len(subjects.Subjects) != 1 || subjects.Subjects[0].Subject != "sub-elise" || subjects.Subjects[0].Issuer != "iss-elise" {
		t.Errorf("subjects: %+v", subjects.Subjects)
	}
	n, err := s.EraseSteps(ctx, email, subjects)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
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
	store := ClickHouseCaptureStore{DB: a.DB}
	subjects, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.EraseSteps(ctx, "alice@example.com", subjects)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	if got := stepsTableSubjects(t, a); len(got) != 0 {
		t.Errorf("rows left: %v", got)
	}
}

// An empty issuer means "cannot tell" on the erased side: the subject matches the rows with no email whatever their issuer;
// a row with another explicit email stays.
func TestStepsEraseEmptyIssuerMatchesAnyIssuer(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	at := stepsT0
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared"})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "other-sub", rec{"ambit.agent": "agent-b", "jwt.sub": "shared", "ambit.token_issuer": "https://issuer-b.example"})
	mcpStep(t, a, at.Add(2*time.Second), "bob@example.com", "crm", "bob-email", rec{"ambit.agent": "grok-bot", "jwt.sub": "shared", "ambit.token_issuer": "https://issuer-b.example"})
	store := ClickHouseCaptureStore{DB: a.DB}
	subjects, err := store.FindErasedIdentity(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.EraseSteps(ctx, "alice@example.com", subjects)
	if err != nil || n != 2 {
		t.Fatalf("EraseSteps: %d rows (%v), want 2", n, err)
	}
	want := map[string]string{"bob-email": "shared"}
	if got := stepsTableSubjects(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("rows left:\n got %v\nwant %v", got, want)
	}
}

// More than 100 subjects and issuers are deleted in bounded batches (at most 100 values per statement). All tombstones
// and their salt fingerprint are written before the first DELETE, each row is counted once, a failure before the second
// pair batch returns an error, and asking again finishes the remaining rows.
func TestStepsEraseManySubjectsInBatches(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	at := stepsT0
	const n = 150
	for i := 0; i < n; i++ {
		sub := fmt.Sprintf("sub-%03d", i)
		iss := fmt.Sprintf("https://issuer-%03d.example", i)
		mcpStep(t, a, at.Add(time.Duration(i)*time.Second), "alice@example.com", "crm", fmt.Sprintf("batch-%03d", i),
			rec{"jwt.sub": sub, "ambit.token_issuer": iss})
		// A no-email, subject-only row of the same person: the subject batches delete these (not the email branch).
		q := "INSERT INTO " + stepsTable + " (ts, actor, actor_kind, email, subject, issuer, kind, outcome, tool) VALUES (?, 'agent-x', 'agent', '', ?, ?, 'mcp', 'ok', ?)"
		if _, err := a.DB.ExecContext(ctx, q, at.Add(time.Duration(i)*time.Second), sub, iss, fmt.Sprintf("noemail-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var calls int
	var tombstonesAtFirst uint64
	eraseStepsBeforeDelete = func(where string) error {
		calls++
		if calls == 1 {
			if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsState+" WHERE startsWith(key, '"+stateTombstonePair+"') OR startsWith(key, '"+stateTombstoneSubject+"') OR startsWith(key, '"+stateTombstoneAny+"')").Scan(&tombstonesAtFirst); err != nil {
				return err
			}
		}
		if calls == 3 {
			return errors.New("stop before the second pair batch")
		}
		return nil
	}
	t.Cleanup(func() { eraseStepsBeforeDelete = nil })
	e := &CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}
	if _, err := e.Erase(ctx, "admin@example.com", "alice@example.com", "", "Case 1"); err == nil || !strings.Contains(err.Error(), "stop before the second pair batch") {
		t.Fatalf("first Erase: %v, want the batch stop", err)
	}
	if tombstonesAtFirst < 300 {
		t.Errorf("tombstones in the state table before the first DELETE: %d, want 300 (150 pairs and 150 subjects)", tombstonesAtFirst)
	}
	var fp uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsState+" WHERE key = '"+stateTombstoneSalt+"'").Scan(&fp); err != nil || fp != 1 {
		t.Errorf("salt fingerprint rows before/after the failed erasure: %d (%v), want 1", fp, err)
	}
	var left uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&left); err != nil || left != 50 {
		t.Fatalf("after the failed pair batch: %d rows left (%v), want 50", left, err)
	}
	eraseStepsBeforeDelete = nil
	res, err := e.Erase(ctx, "admin@example.com", "alice@example.com", "", "Case 1")
	if err != nil || res.SessionRows != 50 {
		t.Fatalf("retry Erase: %+v (%v), want 50 Session rows (the remaining pair batch)", res, err)
	}
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows left after the retry (%v), want 0", left, err)
	}
}

// The SELECT lookups of an erasure and the fill run with log_queries = 0 (no Select row with the email, subjects, issuers
// or salted hashes). No SQL carries the capture salt: the fill and the creation copy read the candidate subjects/emails
// and hash them in Go, then DELETE by value; system.mutations holds no salt hex after the copied day and after the fill.
// The deterministic DELETEs keep ClickHouse's normal logging, so the email and token subjects are in system.query_log,
// system.mutations and system.text_log (when present), as docs/offboarding.md says. No Join map or temporary table is used.
func TestStepsSubjectFillNoSensitiveInQueryLog(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	oldGrace, oldLead := stepsGrace, stepsLead
	stepsGrace, stepsLead = 0, 0
	t.Cleanup(func() { stepsGrace, stepsLead = oldGrace, oldLead })
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "DROP VIEW "+stepsView); err != nil {
		t.Fatal(err)
	}
	cs := stepsNow(ctx, a.DB)
	if err := ensureStepsAt(ctx, a.DB, 365, cs); err != nil {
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
	saltHex := hex.EncodeToString(salt)
	saltB64 := base64.StdEncoding.EncodeToString(salt)
	start := stepsClock(ctx, a.DB).UTC().Add(-time.Second)
	assertNoSaltInSQL := func(when string) {
		if _, err := a.DB.ExecContext(ctx, "SYSTEM FLUSH LOGS"); err != nil {
			t.Logf("SYSTEM FLUSH LOGS: %v", err)
			return
		}
		var n uint64
		for _, needle := range []string{saltHex, saltB64} {
			if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.query_log WHERE event_time >= toDateTime(?) AND query NOT LIKE '%system.%' AND position(query, ?) > 0`, start.Truncate(time.Second), needle).Scan(&n); err != nil {
				t.Logf("system.query_log is not readable: %v", err)
				return
			}
			if n != 0 {
				t.Errorf("%d system.query_log rows of any kind contain the capture salt %q after %s", n, needle, when)
			}
			if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.mutations WHERE database = currentDatabase() AND table = ? AND create_time >= toDateTime(?) AND position(command, ?) > 0`, stepsTable, start.Truncate(time.Second), needle).Scan(&n); err != nil {
				t.Logf("system.mutations is not readable: %v", err)
				return
			}
			if n != 0 {
				t.Errorf("%d system.mutations commands contain the capture salt %q after %s", n, needle, when)
			}
		}
	}
	const secretSub, secretIssuer, secretEmail = "secret-subject-2b1f", "https://secret-issuer-2b1f.example", "erase-me@example.com"
	at := stepsClock(ctx, a.DB).UTC().Add(-2 * time.Hour)
	// These records are before the view's cutover: the view takes nothing, the creation copy copies them.
	mcpStep(t, a, at, secretEmail, "crm", "erase-email", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "erase-sub", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(2*time.Second), "legacy@example.com", "crm", "legacy", rec{"jwt.sub": "legacy-sub", "ambit.token_issuer": "legacy-iss"})
	mcpStep(t, a, at.Add(3*time.Second), "", "crm", "person-row", rec{"jwt.sub": "sub-person"})
	res, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", secretEmail, "", "Case 1")
	if err != nil || res.SessionRows != 0 {
		t.Fatalf("Erase before the copy: %+v (%v), want 0 Sessions rows (the table is empty)", res, err)
	}
	if err := a.BackfillSteps(ctx, 1); err != nil {
		t.Fatal(err)
	}
	assertNoSaltInSQL("a copied day")
	if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+stepsTable+" (ts, actor, actor_kind, email, subject, issuer, kind, outcome, tool) VALUES (?, 'ghost-agent', 'agent', '', ?, ?, 'mcp', 'ok', 'late-tombstone')", stepsClock(ctx, a.DB).UTC(), secretSub, secretIssuer); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '' WHERE tool = 'person-row' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	if err := a.BackfillStepSubjects(ctx); err != nil {
		t.Fatal(err)
	}
	assertNoSaltInSQL("BackfillStepSubjects")
	var lateTombstone uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'late-tombstone'").Scan(&lateTombstone); err != nil || lateTombstone != 0 {
		t.Errorf("late tombstone row: %d (%v), want 0 (the tombstone delete did not match)", lateTombstone, err)
	}
	var filled string
	if err := a.DB.QueryRowContext(ctx, "SELECT subject FROM "+stepsTable+" WHERE tool = 'person-row'").Scan(&filled); err != nil || filled != "sub-person" {
		t.Errorf("the person row after the fill: %q (%v), want sub-person", filled, err)
	}
	if _, err := a.DB.ExecContext(ctx, "SYSTEM FLUSH LOGS"); err != nil {
		t.Skipf("system.query_log is not readable by this user: %v", err)
	}
	secretNeedles := []string{
		saltHex, saltB64, secretSub, secretIssuer, secretEmail,
		subjectTombstonePairHash(salt, secretSub, secretIssuer), subjectTombstoneHash(salt, secretSub),
	}
	var n uint64
	for _, needle := range secretNeedles {
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.query_log WHERE event_time >= toDateTime(?) AND type = 'QueryFinish' AND query_kind = 'Select' AND query NOT LIKE '%system.%' AND position(query, ?) > 0`, start.Truncate(time.Second), needle).Scan(&n); err != nil {
			t.Skipf("system.query_log is not readable: %v", err)
		}
		if n != 0 {
			t.Errorf("%d Select query_log rows contain %q (log_queries = 0 was lost on a lookup)", n, needle)
		}
	}
	for _, needle := range []string{secretEmail, secretSub} {
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.query_log WHERE event_time >= toDateTime(?) AND query_kind != 'Select' AND query NOT LIKE '%system.%' AND position(query, ?) > 0`, start.Truncate(time.Second), needle).Scan(&n); err != nil {
			t.Skipf("system.query_log is not readable: %v", err)
		}
		if n == 0 {
			t.Errorf("system.query_log has no DELETE row containing %q (documented in docs/offboarding.md)", needle)
		}
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.mutations WHERE database = currentDatabase() AND table = ? AND create_time >= toDateTime(?) AND position(command, ?) > 0`, stepsTable, start.Truncate(time.Second), needle).Scan(&n); err != nil {
			t.Logf("system.mutations is not readable: %v", err)
		} else if n == 0 {
			t.Errorf("system.mutations has no mutation containing %q (documented in docs/offboarding.md)", needle)
		}
	}
	var hasTextLog uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM system.tables WHERE database = 'system' AND name = 'text_log'").Scan(&hasTextLog); err == nil && hasTextLog > 0 {
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.text_log WHERE event_time >= toDateTime(?) AND position(message, ?) > 0`, start.Truncate(time.Second), secretSub).Scan(&n); err != nil {
			t.Logf("system.text_log is not readable: %v", err)
		} else if n == 0 {
			t.Errorf("system.text_log has no row containing the test subject %q", secretSub)
		}
	}
	for _, banned := range []string{"joinGet", "CREATE TEMPORARY TABLE"} {
		if err := a.DB.QueryRowContext(ctx, `SELECT count() FROM system.query_log WHERE event_time >= toDateTime(?) AND query NOT LIKE '%system.%' AND position(query, ?) > 0`, start.Truncate(time.Second), banned).Scan(&n); err != nil {
			t.Skipf("system.query_log is not readable: %v", err)
		}
		if n != 0 {
			t.Errorf("%d query_log rows contain %q", n, banned)
		}
	}
	var gone, legacy, person uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(email = ? OR subject = ?), countIf(email = 'legacy@example.com'), countIf(tool = 'person-row') FROM "+stepsTable, secretEmail, secretSub).Scan(&gone, &legacy, &person); err != nil {
		t.Fatal(err)
	}
	if gone != 0 || legacy != 1 || person != 1 {
		t.Fatalf("after the copied day: %d rows of the erased person, %d legacy rows, %d person rows; want 0, 1, 1", gone, legacy, person)
	}
}

// When the person-row UPDATE fails, the tombstone delete still runs, and both results are returned.
func TestStepsSubjectFillTombstoneDeleteRunsAfterUpdateFailure(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	at := stepsT0
	const secretSub, secretIssuer = "sub-n3", "https://issuer-n3.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	if _, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "alice@example.com", "", "Case 1"); err != nil {
		t.Fatal(err)
	}
	// A row matching the tombstone and a person row whose subject is empty (the UPDATE would fill it).
	mcpStep(t, a, at.Add(time.Second), "", "crm", "tombstone-row", rec{"ambit.agent": "agent-a", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(2*time.Second), "", "crm", "person-row", rec{"jwt.sub": "sub-person"})
	if _, err := a.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" UPDATE subject = '' WHERE tool = 'person-row' SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	old := stepsPersonFillUpdate
	var ran bool
	stepsPersonFillUpdate = func(_ context.Context, _ execer, q string) error {
		ran = strings.Contains(q, "UPDATE subject = actor")
		return errors.New("forced UPDATE failure")
	}
	t.Cleanup(func() { stepsPersonFillUpdate = old })
	err := a.BackfillStepSubjects(ctx)
	if err == nil || !strings.Contains(err.Error(), "person subject fill: forced UPDATE failure") {
		t.Fatalf("BackfillStepSubjects: %v, want the UPDATE error", err)
	}
	if !ran {
		t.Fatal("the person-row UPDATE was not called")
	}
	var tombstoneLeft, personLeft uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'tombstone-row'").Scan(&tombstoneLeft); err != nil || tombstoneLeft != 0 {
		t.Errorf("tombstone row left: %d (%v), want 0 (the tombstone delete did not run after the UPDATE failure)", tombstoneLeft, err)
	}
	if err := a.DB.QueryRowContext(ctx, "SELECT count() FROM "+stepsTable+" WHERE tool = 'person-row' AND subject = ''").Scan(&personLeft); err != nil || personLeft != 1 {
		t.Errorf("person row: %d (%v), want 1 with its empty subject", personLeft, err)
	}
}

// The salt fingerprint is stored with the first tombstone. If the capture ConfigMap is lost and a new salt is made, the
// fill and the creation copy stop with an error that says the salt changed, and a new erasure with the new salt does too.
func TestStepsTombstonesSaltChanged(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	keys, kube := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	at := stepsT0
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"jwt.sub": "sub-a", "ambit.token_issuer": "https://issuer-a.example"})
	if _, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "alice@example.com", "", "Case 1"); err != nil {
		t.Fatal(err)
	}
	oldSalt, err := keys.Salt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fp string
	if err := a.DB.QueryRowContext(ctx, "SELECT argMax(value, at) FROM "+stepsState+" WHERE key = '"+stateTombstoneSalt+"'").Scan(&fp); err != nil || fp != captureSaltFingerprint(oldSalt) {
		t.Fatalf("stored salt fingerprint %q (%v), want %q", fp, err, captureSaltFingerprint(oldSalt))
	}
	// The ConfigMap is lost and a new salt is made.
	cm, err := kube.CoreV1().ConfigMaps(testNS).Get(ctx, "ambit-capture-pubkeys", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	newSalt := bytes.Repeat([]byte{7}, 32)
	cm.Data["salt"] = base64.StdEncoding.EncodeToString(newSalt)
	if _, err := kube.CoreV1().ConfigMaps(testNS).Update(ctx, cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	before := testutil.ToFloat64(mStepsSaltChanged)
	if err := a.BackfillStepSubjects(ctx); err == nil || !strings.Contains(err.Error(), "salt changed") {
		t.Fatalf("BackfillStepSubjects with a changed salt: %v", err)
	}
	if err := a.BackfillSteps(ctx, 365); err == nil || !strings.Contains(err.Error(), "salt changed") {
		t.Fatalf("BackfillSteps with a changed salt: %v", err)
	}
	if err := (ClickHouseCaptureStore{DB: a.DB}).AddSubjectTombstones(ctx, captureSaltFingerprint(newSalt), nil, nil, []string{"0123456789abcdef0123456789abcdef"}, nil, nil); err == nil || !strings.Contains(err.Error(), "salt changed") {
		t.Fatalf("AddSubjectTombstones with a changed salt: %v", err)
	}
	if d := testutil.ToFloat64(mStepsSaltChanged) - before; d != 3 {
		t.Errorf("ambit_steps_subject_salt_changed_total increased by %v, want 3 (fill, copy, AddSubjectTombstones)", d)
	}
}

// An erasure while a resumed creation copy runs: the person erased before the copy of their day is not brought back by
// the copy (their email row is removed by the erased mark and their subject-only row by the tombstone after the day).
func TestStepsBackfillCopyErasedDuringResume(t *testing.T) {
	a := clickhouseTestDB(t, "steps_test")
	ctx := context.Background()
	old, oldLead := stepsGrace, stepsLead
	stepsGrace, stepsLead = 2*time.Second, 0
	t.Cleanup(func() { stepsGrace, stepsLead = old, oldLead })
	if err := ensureStepsAt(ctx, a.DB, 365, stepsEpoch); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.ExecContext(ctx, "DROP VIEW "+stepsView); err != nil {
		t.Fatal(err)
	}
	cs := stepsNow(ctx, a.DB)
	if err := ensureStepsAt(ctx, a.DB, 365, cs); err != nil {
		t.Fatal(err)
	}
	cut, csText, err := stepsCutover(ctx, a.DB)
	if err != nil {
		t.Fatal(err)
	}
	cutDay := cut.Truncate(24 * time.Hour)
	day := cutDay.AddDate(0, 0, -1)
	at := day.Add(12 * time.Hour)
	keys, _ := newKeys()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	a.CaptureKeys = keys
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	const secretSub, secretIssuer = "sub-copy", "https://issuer-copy.example"
	mcpStep(t, a, at, "alice@example.com", "crm", "alice-email", rec{"ambit.agent": "grok-bot", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(time.Second), "", "crm", "alice-sub", rec{"ambit.agent": "agent-a", "jwt.sub": secretSub, "ambit.token_issuer": secretIssuer})
	mcpStep(t, a, at.Add(2*time.Second), "bob@example.com", "crm", "bob-email", rec{"jwt.sub": "sub-bob"})
	// The copy of the day before yesterday is done; the resume starts at yesterday.
	if err := stepsStatePut(ctx, a.DB, stateDay, cutDay.AddDate(0, 0, -2).Format("2006-01-02")+"|"+csText+"|2"); err != nil {
		t.Fatal(err)
	}
	start := stepsClock(ctx, a.DB).UTC().Add(-time.Second)
	done := make(chan error, 1)
	go func() { done <- a.BackfillSteps(ctx, 2) }()
	time.Sleep(100 * time.Millisecond)
	if _, err := (&CaptureErase{Keys: keys, Store: ClickHouseCaptureStore{DB: a.DB}}).Erase(ctx, "admin@example.com", "alice@example.com", "", "Case 7"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var gone, bob uint64
	if err := a.DB.QueryRowContext(ctx, "SELECT countIf(email = 'alice@example.com' OR subject = ?), countIf(email = 'bob@example.com') FROM "+stepsTable, secretSub).Scan(&gone, &bob); err != nil {
		t.Fatal(err)
	}
	if gone != 0 || bob != 1 {
		t.Errorf("after the resumed copy and the erasure: %d rows of the erased person, %d rows of bob; want 0 and 1", gone, bob)
	}
	// The email rows erased by the copy are deleted with a parameter array of email values; the salt is not in that SQL.
	if _, err := a.DB.ExecContext(ctx, "SYSTEM FLUSH LOGS"); err == nil {
		salt, err := keys.Salt(ctx)
		if err != nil {
			t.Fatal(err)
		}
		saltHex := hex.EncodeToString(salt)
		var withEmail, withSalt uint64
		q := `SELECT count() FROM system.query_log WHERE event_time >= toDateTime(?) AND query_kind = 'Alter' AND query NOT LIKE '%system.query_log%' AND position(query, 'alice@example.com') > 0`
		if err := a.DB.QueryRowContext(ctx, q, start.Truncate(time.Second)).Scan(&withEmail); err != nil {
			t.Logf("system.query_log is not readable: %v", err)
		} else if withEmail == 0 {
			t.Errorf("no query_log row deletes the erased email value")
		}
		if err := a.DB.QueryRowContext(ctx, q+" AND (position(query, ?) > 0 OR position(query, ?) > 0)", start.Truncate(time.Second), saltHex, base64.StdEncoding.EncodeToString(salt)).Scan(&withSalt); err != nil {
			t.Logf("system.query_log is not readable: %v", err)
		} else if withSalt != 0 {
			t.Errorf("%d query_log rows deleting the erased email contain the salt", withSalt)
		}
	}
}
