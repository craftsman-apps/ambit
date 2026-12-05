package console

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestShapeAgentUse(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var many []agentToolUse
	for i := 12; i > 0; i-- { // twelve tools, the most used first
		many = append(many, agentToolUse{Server: "crm", Tool: fmt.Sprintf("t%02d", i), Calls: uint64(i)})
	}
	got := shapeAgentUse([]string{"a-bot", "b-bot", "c-bot"}, map[string]time.Time{"a-bot": t0},
		map[string][]agentToolUse{"a-bot": many, "b-bot": {{Server: "wiki", Tool: "search", Calls: 3}}}, map[string]uint64{"a-bot": 5})
	if len(got) != 3 || got[0].LastUsed == nil || !got[0].LastUsed.Equal(t0) || got[0].Calls != 78 || len(got[0].Tools) != agentUseTools || got[0].ToolsMore != 2 || got[0].Refused != 5 {
		t.Errorf("a-bot: %+v", got[0])
	}
	if got[1].LastUsed != nil || got[1].Calls != 3 || got[1].ToolsMore != 0 || !reflect.DeepEqual(got[1].Tools, []agentToolUse{{"wiki", "search", 3}}) {
		t.Errorf("b-bot: %+v", got[1])
	}
	// an agent with no call: null lastUsed and an empty list (not null), so the page can tell "none" from "unknown"
	b, _ := json.Marshal(got[2])
	if string(b) != `{"name":"c-bot","lastUsed":null,"calls":0,"refused":0,"tools":[],"toolsMore":0}` {
		t.Errorf("c-bot: %s", b)
	}
}

// Who may read what, and what an install without an audit trail answers. The queries are in TestAgentUseOnClickHouse.
func TestAgentUseAPI(t *testing.T) {
	f, _ := saFixture(t, nil)
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	if err := f.keys.Client.Create(context.Background(), scopeReady()); err != nil {
		t.Fatal(err)
	}
	admin, ana, bob := f.cookie("admin@example.com", RoleAdmin), f.cookie("ana@acme.com", RoleViewer), f.cookie("bob@acme.com", RoleViewer)
	if r := f.call(t, "GET", "/api/usage/agents", nil, nil); r.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", r.Code)
	}
	r := f.call(t, "POST", "/api/agents", ana, map[string]any{"displayName": "Grok Bot", "platform": "grok"})
	var a agentView
	_ = json.Unmarshal(r.Body.Bytes(), &a)
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	// no audit trail: available false, and no list is invented
	var ans struct {
		Available bool       `json:"available"`
		Summary   bool       `json:"summary"`
		Days      int        `json:"days"`
		Agents    []agentUse `json:"agents"`
	}
	for _, c := range []struct {
		who  *http.Cookie
		path string
		code int
	}{
		{ana, "/api/usage/agents", 200}, {ana, "/api/usage/agents?agent=" + a.Name, 200}, {admin, "/api/usage/agents?agent=" + a.Name, 200},
		{admin, "/api/usage/agents?all=true", 200}, {bob, "/api/usage/agents", 200},
		{bob, "/api/usage/agents?agent=" + a.Name, http.StatusNotFound}, // not confirmed, as GET /api/agents/{name}
		{bob, "/api/usage/agents?all=true", http.StatusForbidden},
		{ana, "/api/usage/agents?agent=no-such-agent", http.StatusNotFound},
	} {
		r := f.call(t, "GET", c.path, c.who, nil)
		if r.Code != c.code {
			t.Errorf("%s: %d %s", c.path, r.Code, r.Body)
			continue
		}
		if c.code == 200 {
			ans.Agents = nil
			if err := json.Unmarshal(r.Body.Bytes(), &ans); err != nil || ans.Available || ans.Summary || ans.Days != 30 || ans.Agents == nil || len(ans.Agents) != 0 {
				t.Errorf("%s without an audit trail: %s", c.path, r.Body)
			}
		}
	}
	if r := f.call(t, "GET", "/api/usage/agents?agent=no-such-agent", bob, nil); strings.Contains(r.Body.String(), a.Name) {
		t.Errorf("a name is repeated: %s", r.Body)
	}
}

// The two reads on a real ClickHouse (see savings_clickhouse_test.go for how to run it): the newest call with the agent's
// name, and the accepted tool calls of the last 30 days, the most used first.
func TestAgentUseOnClickHouse(t *testing.T) {
	a := clickhouseTestDB(t, "agent_use")
	ctx := context.Background()
	if err := EnsureSummaries(ctx, a.DB, 365, 365); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	put := func(ts time.Time, m rec) { insertLog(t, a, ts, m) }
	day := func(n int, h int) time.Time {
		return now.AddDate(0, 0, -n).Truncate(24 * time.Hour).Add(time.Duration(h) * time.Hour)
	}
	ag := func(name string) rec { return rec{"ambit.agent": name, "ambit.agent_mode": "person"} }
	put(day(3, 9), gwMCP("crm", "read_contact", "tools/call", "ana@example.com", "200", ag("grok-bot")))
	put(day(2, 9), gwMCP("crm", "read_contact", "tools/call", "ana@example.com", "200", ag("grok-bot")))
	put(day(1, 9), gwMCP("wiki", "search", "tools/call", "ana@example.com", "200", ag("grok-bot")))
	put(day(1, 10), gwMCP("wiki", "search", "tools/call", "ana@example.com", "403", with(ag("grok-bot"), rec{"error": "authorization denied for tool search"})))                // refused: the last use, not a tool used
	put(day(1, 11), gwMCP("wiki", "search", "tools/list", "ana@example.com", "200", ag("grok-bot")))                                                                            // a protocol message: not counted as a tool
	put(day(40, 9), gwMCP("crm", "old_tool", "tools/call", "ana@example.com", "200", ag("grok-bot")))                                                                           // before the period of the tool counts
	put(day(1, 10), gwMCP("crm", "delete_contact", "tools/call", "ana@example.com", "403", with(ag("grok-bot"), rec{"error": "authorization denied for tool delete_contact"}))) // refused, and a tool that was only refused
	put(day(1, 10), gwMCP("crm", "read_contact", "tools/call", "ana@example.com", "429", with(ag("grok-bot"), rec{"error": "rate limit exceeded"})))                            // refused by a budget
	put(day(1, 10), gwMCP("crm", "read_contact", "tools/call", "ana@example.com", "500", with(ag("grok-bot"), rec{"error": "upstream failed"})))                                // failed: neither accepted nor refused
	put(day(1, 10), gwMCP("", "", "tools/call", "ana@example.com", "403", with(ag("grok-bot"), rec{"error": "authorization denied for tool"})))                                 // refused before the tool had a name
	put(day(40, 9), gwMCP("crm", "delete_contact", "tools/call", "ana@example.com", "403", with(ag("grok-bot"), rec{"error": "authorization denied for tool delete_contact"}))) // before the period
	put(day(1, 12), gwMCP("crm", "read_contact", "tools/call", "bob@example.com", "200", ag("other-bot")))
	put(day(1, 13), gwMCP("crm", "read_contact", "tools/call", "bob@example.com", "200", nil)) // a person's own call: no agent
	use, counted, err := a.AgentUse(ctx, []string{"grok-bot", "new-bot"}, day(60, 0), now)
	if err != nil || counted == "" || len(use) != 2 {
		t.Fatalf("%v %q %+v", err, counted, use)
	}
	g := use[0]
	if g.LastUsed == nil || g.LastUsed.Before(day(1, 11)) || g.Calls != 3 || g.Refused != 4 || // the wiki search, the delete, the rate limit and the call with no tool name; not the 500, not the old one

		!reflect.DeepEqual(g.Tools, []agentToolUse{{"crm", "read_contact", 2}, {"wiki", "search", 1}}) {
		t.Errorf("grok-bot: %+v", g)
	}
	if n := use[1]; n.LastUsed != nil || n.Calls != 0 || len(n.Tools) != 0 {
		t.Errorf("new-bot: %+v", n)
	}
	// since bounds the scan: a start after the newest call finds no last use
	if use, _, err := a.AgentUse(ctx, []string{"grok-bot"}, day(0, 0), now); err != nil || use[0].LastUsed != nil {
		t.Errorf("since: %v %+v", err, use)
	}
}

// A database that answers the queries of AgentUse from a script: the creation day of the summary view (1970: it does not
// exist), an error for one of them, and the rows.
type useDB struct {
	view   time.Time // answer of the view's creation day
	viewEr error
	tools  [][]driver.Value
	asked  []string
}

func (d *useDB) Connect(context.Context) (driver.Conn, error) { return useConn{d}, nil }
func (d *useDB) Driver() driver.Driver                        { return nil }

type useConn struct{ d *useDB }

func (useConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (useConn) Close() error                        { return nil }
func (useConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }
func (c useConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.d.asked = append(c.d.asked, q)
	switch {
	case q == agentLastUsedSQL:
		return &useRows{cols: 2, rows: [][]driver.Value{{"grok-bot", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}}}, nil
	case strings.Contains(q, "system.tables"):
		if c.d.viewEr != nil {
			return nil, c.d.viewEr
		}
		return &useRows{cols: 1, rows: [][]driver.Value{{c.d.view}}}, nil
	case strings.Contains(q, "minOrNull(day)"):
		return &useRows{cols: 1, rows: [][]driver.Value{{time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)}}}, nil
	case q == agentToolsSQL:
		return &useRows{cols: 5, rows: c.d.tools}, nil
	}
	return nil, fmt.Errorf("unexpected query: %s", q)
}

type useRows struct {
	cols, i int
	rows    [][]driver.Value
}

func (r *useRows) Columns() []string { return make([]string, r.cols) }
func (r *useRows) Close() error      { return nil }
func (r *useRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

// The summary table is not there yet: the last use is known and the tools are unknown (countedSince empty), and the tools
// query is not asked. Any other failure of ClickHouse is an error, never "the table is missing".
func TestAgentUseSummaryMissingAndFailing(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	since := now.AddDate(0, 0, -10)

	d := &useDB{view: time.Unix(0, 0)} // ClickHouse answers 1970 for a view that does not exist
	use, counted, err := (&Audit{DB: sql.OpenDB(d)}).AgentUse(context.Background(), []string{"grok-bot"}, since, now)
	if err != nil || counted != "" || len(use) != 1 || use[0].LastUsed == nil || len(use[0].Tools) != 0 {
		t.Fatalf("missing: %v %q %+v", err, counted, use)
	}
	for _, q := range d.asked {
		if q == agentToolsSQL {
			t.Error("the tools were read from a table that does not exist")
		}
	}

	d = &useDB{view: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), tools: [][]driver.Value{{"grok-bot", "crm", "read_contact", uint64(4), uint64(1)}, {"grok-bot", "wiki", "search", uint64(0), uint64(2)}}}
	use, counted, err = (&Audit{DB: sql.OpenDB(d)}).AgentUse(context.Background(), []string{"grok-bot"}, since, now)
	if err != nil || counted != "2026-11-30" || use[0].Calls != 4 || use[0].Refused != 3 || len(use[0].Tools) != 1 { // a tool that was only refused is not named as used
		t.Fatalf("there: %v %q %+v", err, counted, use)
	}

	boom := errors.New("clickhouse: connection reset")
	use, counted, err = (&Audit{DB: sql.OpenDB(&useDB{viewEr: boom})}).AgentUse(context.Background(), []string{"grok-bot"}, since, now)
	if !errors.Is(err, boom) || counted != "" || use != nil {
		t.Errorf("a failure is not a missing table: %v %q %+v", err, counted, use)
	}
}
