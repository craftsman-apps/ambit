package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// GET /api/sessions/tool-health and GET /api/sessions/most-refused (0.8.0, P4): the two cards of the Sessions page. Both are admin
// only (registered with the Sessions API, steps_api.go) and read data an admin can already read in Usage and Audit.
//
// Tool health reads ambit_calls_daily_v3 (usage_store.go), so its period is whole UTC days, like Usage, and its counts are the
// Usage counts for the same filters. Most refused reads ambit_steps_v1 (steps_store.go), for the same UTC days, and cuts sessions
// with the SQL of the Sessions list, so the row's address opens a list with the same number of sessions.

const (
	cardDefDays = 7
	cardMaxDays = 30 // the longest period; the steps table is read for it
	cardDefTop  = 10
	cardMaxTop  = 100
)

// stepReasonSQL is the reason of a refused step: the code the gateway wrote (ambit.refusal), else "budget-limit" for a Budget 429
// or "prompt-guard" for a request the prompt guard rejected, else "" (nothing was recorded). The page words the code like Audit.
const stepReasonSQL = `multiIf(refusal != '', refusal, limit_hit != '', 'budget-limit', prompt_guard = 'reject', 'prompt-guard', '')`

// refusedTargetSQL says a refused step is a row of the Most refused card: a model request that names its model, or a tool call that
// names its server and tool. A refused call that names none of them (a call with no key, say) has no target to ask for.
const refusedTargetSQL = `outcome = 'refused' AND ((kind = 'llm' AND model != '') OR (kind != 'llm' AND server != '' AND tool != ''))`

// reasonNone is the value of the reason filter for a refused step that has no reason.
const reasonNone = "none"

var reasonCode = regexp.MustCompile(`^[a-z][a-z-]{0,39}$`)

// sessionFilter narrows the Sessions list to the sessions that have ONE step with the outcome and all of these (steps_api.go).
type sessionFilter struct{ Server, Tool, Model, Reason string }

func sessionStepFilter(q url.Values) (sessionFilter, error) {
	f := sessionFilter{Server: q.Get("server"), Tool: q.Get("tool"), Model: q.Get("model"), Reason: q.Get("reason")}
	if slices.ContainsFunc([]string{f.Server, f.Tool, f.Model, f.Reason}, keyShaped.MatchString) {
		return f, errKeyValue
	}
	for _, v := range []string{f.Server, f.Tool, f.Model} {
		if !callName(v) {
			return f, errors.New("server, tool and model are at most 200 characters, without control characters")
		}
	}
	if f.Reason != "" && f.Reason != reasonNone && !reasonCode.MatchString(f.Reason) {
		return f, errors.New("reason is a refusal code (for example no-rule), or none")
	}
	return f, nil
}

// cond is the condition on one step, or "" when no step filter is set (the list then keeps its plain outcome test).
func (f sessionFilter) cond(outcome string) string {
	if f == (sessionFilter{}) {
		return ""
	}
	var c []string
	if outcome == "refused" {
		c = append(c, "outcome = 'refused'")
	} else if outcome == "failed" {
		c = append(c, "outcome = 'failed'")
	} else if f.Reason == reasonNone {
		c = append(c, "outcome = 'refused'") // "no reason" is about a refusal: a call that worked has no reason either
	}
	if f.Server != "" {
		c = append(c, "server = {fserver:String}")
	}
	if f.Tool != "" {
		c = append(c, "tool = {ftool:String}")
	}
	if f.Model != "" {
		c = append(c, "model = {fmodel:String}")
	}
	switch f.Reason {
	case "":
	case reasonNone:
		c = append(c, "reason = ''")
	default:
		c = append(c, "reason = {freason:String}")
	}
	return strings.Join(c, " AND ")
}

// columns are the columns of the steps that cond reads and the list's inner query does not carry already.
func (f sessionFilter) columns() []string {
	var c []string
	if f.Tool != "" {
		c = append(c, "tool")
	}
	if f.Reason != "" {
		c = append(c, stepReasonSQL+" AS reason")
	}
	return c
}

func (f sessionFilter) params(p clickhouse.Parameters) {
	for k, v := range map[string]string{"fserver": f.Server, "ftool": f.Tool, "fmodel": f.Model} {
		if v != "" {
			p[k] = chString(v)
		}
	}
	if f.Reason != "" && f.Reason != reasonNone { // none is a test (reason = ''), not a value
		p["freason"] = chString(f.Reason)
	}
}

// text is the filter for the note of the CSV: "; server=x; tool=y", or nothing.
func (f sessionFilter) text() string {
	var b strings.Builder
	for _, p := range [][2]string{{"server", f.Server}, {"tool", f.Tool}, {"model", f.Model}, {"reason", f.Reason}} {
		if p[1] != "" {
			fmt.Fprintf(&b, "; %s=%s", p[0], p[1])
		}
	}
	return b.String()
}

// sessionsAddress is the address of the Sessions page for whole UTC days [from, to) and a step filter (empty values are left out).
func sessionsAddress(from, to time.Time, outcome string, f sessionFilter) string {
	if slices.ContainsFunc([]string{f.Server, f.Tool, f.Model}, keyShaped.MatchString) {
		return "" // a name that looks like a key is never put in an address (the list would refuse it); the row has no link
	}
	v := url.Values{"from": {csvDate(from)}, "to": {csvDate(to)}}
	for k, x := range map[string]string{"outcome": outcome, "server": f.Server, "tool": f.Tool, "model": f.Model, "reason": f.Reason} {
		if x != "" {
			v.Set(k, x)
		}
	}
	return "/sessions?" + v.Encode()
}

// cardPeriod reads period (24h, 7d, 30d) or from and to as the Usage API does (whole UTC days, 24h is yesterday and today), with 7d as
// the default and 30 days as the longest.
func cardPeriod(r *http.Request, now time.Time) (from, to time.Time, err error) {
	q := r.URL.Query()
	if q.Get("period") == "" && q.Get("from") == "" && q.Get("to") == "" {
		today := usageDay(now)
		return today.AddDate(0, 0, 1-cardDefDays), today.AddDate(0, 0, 1), nil
	}
	if from, to, err = usagePeriod(r, now); err != nil {
		return from, to, err
	}
	if int(to.Sub(from).Hours()/24) > cardMaxDays {
		return from, to, usageErr("a period is at most %d days", cardMaxDays)
	}
	if to.After(usageDay(now).AddDate(0, 0, 1)) { // the Sessions list, which a row opens, takes no later end
		return from, to, usageErr("to is at most the end of today")
	}
	return from, to, nil
}

func cardTop(q url.Values) (int, error) {
	v := q.Get("top")
	if v == "" {
		return cardDefTop, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > cardMaxTop {
		return 0, fmt.Errorf("top is 1 to %d", cardMaxTop)
	}
	return n, nil
}

// ---- Tool health ----

// ToolHealthRow is one tool. The shares are count / calls of the tool, all outcomes in the denominator; "over" is longer than the
// limit (a call of exactly 2000 ms is not over 2 s).
type ToolHealthRow struct {
	Server         string  `json:"server"`
	Tool           string  `json:"tool"`
	Calls          uint64  `json:"calls"`
	Failed         uint64  `json:"failed"`
	Refused        uint64  `json:"refused"`
	Over2s         uint64  `json:"over2s"`
	Over10s        uint64  `json:"over10s"`
	PeopleAffected uint64  `json:"peopleAffected"` // distinct people (personDailySQL) with at least one failed call
	FailedShare    float64 `json:"failedShare"`
	RefusedShare   float64 `json:"refusedShare"`
	Over2sShare    float64 `json:"over2sShare"`
	Over10sShare   float64 `json:"over10sShare"`
	Address        string  `json:"address"` // the Sessions page: the sessions with a failed call to the tool, or any call to it when none failed
}

type ToolHealthTotals struct {
	Tools  int    `json:"tools"` // tools with at least one call in the period
	Calls  uint64 `json:"calls"`
	Failed uint64 `json:"failed"`
}

// personDailySQL is the person of a call in the daily table. It is the rule of mostRefusedSQL (the Sessions table keeps one actor for each call:
// the agent, else the key, else the email, else the token subject): the email, else the token subject of a call that has no agent and no key.
// The subject of an agent's or a key's call, with no email, is no person, on both cards.
const personDailySQL = `if(email != '', email, if(agent = '' AND key_id = '', subject, ''))`

const toolHealthSQL = `SELECT server, tool, sum(calls), sumIf(calls, outcome = 'failed'), sumIf(calls, outcome = 'refused'),
       sum(calls) - sum(lat_le_2000), sum(calls) - sum(lat_le_10000),
       uniqExactIf(` + personDailySQL + `, outcome = 'failed' AND ` + personDailySQL + ` != '')
FROM ` + callsTable + `
` + usageWhere + ` AND tool != ''
GROUP BY server, tool`

func (a *Audit) toolHealthRows(ctx context.Context, from, to time.Time, f UsageFilter) ([]ToolHealthRow, error) {
	subs, err := a.usageSubjects(ctx, f.Email)
	if err != nil {
		return nil, err
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(f.params(subs, from, to.AddDate(0, 0, -1)))), toolHealthSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToolHealthRow
	for rows.Next() {
		var r ToolHealthRow
		if err := rows.Scan(&r.Server, &r.Tool, &r.Calls, &r.Failed, &r.Refused, &r.Over2s, &r.Over10s, &r.PeopleAffected); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// pickToolHealth keeps the tools worth a look (at least one failed call or one call over 2 s), worst first, at most top of them, with
// the totals of all tools that had calls. A tool with no call is never a row.
func pickToolHealth(rows []ToolHealthRow, top int, from, to time.Time) ([]ToolHealthRow, ToolHealthTotals) {
	t := ToolHealthTotals{}
	out := []ToolHealthRow{}
	for _, r := range rows {
		if r.Calls == 0 {
			continue
		}
		t.Tools++
		t.Calls += r.Calls
		t.Failed += r.Failed
		if r.Failed == 0 && r.Over2s == 0 {
			continue
		}
		n := float64(r.Calls)
		r.FailedShare, r.RefusedShare, r.Over2sShare, r.Over10sShare = float64(r.Failed)/n, float64(r.Refused)/n, float64(r.Over2s)/n, float64(r.Over10s)/n
		outcome := ""
		if r.Failed > 0 {
			outcome = "failed"
		}
		r.Address = sessionsAddress(from, to, outcome, sessionFilter{Server: r.Server, Tool: r.Tool})
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ToolHealthRow) int {
		switch {
		case a.Failed != b.Failed:
			return cmpU(b.Failed, a.Failed)
		case a.Over2s != b.Over2s:
			return cmpU(b.Over2s, a.Over2s)
		case a.Calls != b.Calls:
			return cmpU(b.Calls, a.Calls)
		}
		return strings.Compare(a.Server+"\x00"+a.Tool, b.Server+"\x00"+b.Tool)
	})
	if len(out) > top {
		out = out[:top]
	}
	return out, t
}

func cmpU(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

const cardNoTable = "The usage summary table does not exist yet (the console creates it after the collector has created otel_logs)."

func (a *Audit) toolHealth(w http.ResponseWriter, r *http.Request, _ Session) {
	q := r.URL.Query()
	from, to, err := cardPeriod(r, time.Now())
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	if q.Has("outcome") { // every share is of all calls of the tool, so an outcome filter would make them meaningless
		writeErr(w, http.StatusBadRequest, "outcome is not a filter of Tool health: it counts every outcome")
		return
	}
	f, err := usageFilter(q)
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	top, err := cardTop(q)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	since, ok, err := a.countedSince(r)
	if err != nil {
		storeErr(w, err)
		return
	}
	if !ok {
		if err := a.storeDown(r); err != nil {
			storeErr(w, err)
			return
		}
		writeErr(w, http.StatusServiceUnavailable, cardNoTable)
		return
	}
	rows, err := a.toolHealthRows(r.Context(), from, to, f)
	if err != nil {
		storeErr(w, err)
		return
	}
	tools, totals := pickToolHealth(rows, top, from, to)
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "days": int(to.Sub(from).Hours() / 24), "countedSince": since,
		"filters": f.text(), "top": top, "totals": totals, "tools": tools})
}

// ---- Most refused ----

// MostRefusedRow is one target (a tool of a server, or a model) and one reason. People are distinct people (the email, else the token
// subject of a call with no agent and no key; the same rule as Tool health, personDailySQL) with a refused call on the row; Sessions are the sessions of the Sessions list (by agent run) that have one.
type MostRefusedRow struct {
	Target   string `json:"target"` // tool or model
	Server   string `json:"server"`
	Tool     string `json:"tool"`
	Model    string `json:"model"`
	Reason   string `json:"reason"` // the ambit.refusal code; budget-limit; prompt-guard; "" when none was recorded
	Refused  uint64 `json:"refused"`
	People   uint64 `json:"people"`
	Sessions uint64 `json:"sessions"`
	Address  string `json:"address"`
}

// mostRefusedSQL counts the refused steps of each row, and their people. A step is a tool row when it is not a model request
// (refusedTargetSQL), so a tool call and a model call never share a row.
const mostRefusedSQL = `SELECT if(kind = 'llm', '', server) AS srv, if(kind = 'llm', '', tool) AS tl, if(kind = 'llm', model, '') AS mdl, ` + stepReasonSQL + ` AS reason,
       count(), uniqExactIf(person, person != '')
FROM (SELECT *, if(email != '', email, if(actor_kind = 'person', actor, '')) AS person FROM ` + stepsTable + `
      WHERE ts >= {from:DateTime64(9, 'UTC')} AND ts < {to:DateTime64(9, 'UTC')} AND ` + refusedTargetSQL + `)
GROUP BY srv, tl, mdl, reason`

// mostRefusedSessionsSQL counts the sessions of each row with the cuts of the Sessions list for by=agent-run. Only the refused steps
// of a target are joined with the cuts (the cuts themselves come from all steps), which gives each step the same session.
const mostRefusedSessionsSQL = sessionsWith + `SELECT if(kind = 'llm', '', server) AS srv, if(kind = 'llm', '', tool) AS tl, if(kind = 'llm', model, '') AS mdl, reason,
       uniqExact(grp, ingress, pact, client_session, sid) AS sessions
` + sessionsFrom + `GROUP BY srv, tl, mdl, reason`

type refusedKey struct{ srv, tl, mdl, reason string }

func (a *Audit) mostRefusedRows(ctx context.Context, from, to time.Time) (map[refusedKey]*MostRefusedRow, error) {
	params := clickhouse.Parameters{"from": chStamp(from), "to": chStamp(to), "gap": strconv.Itoa(sessionGapSeconds)}
	settings := clickhouse.Settings{"max_execution_time": 60, "log_comment": "ambit-most-refused",
		"max_bytes_before_external_sort": 64 << 20, "max_bytes_before_external_group_by": 64 << 20, "max_threads": 2}
	qctx := clickhouse.Context(ctx, clickhouse.WithParameters(params), clickhouse.WithSettings(settings))
	out := map[refusedKey]*MostRefusedRow{}
	rows, err := a.DB.QueryContext(qctx, mostRefusedSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k refusedKey
		var r MostRefusedRow
		if err := rows.Scan(&k.srv, &k.tl, &k.mdl, &k.reason, &r.Refused, &r.People); err != nil {
			return nil, err
		}
		r.Server, r.Tool, r.Model, r.Reason = k.srv, k.tl, k.mdl, k.reason
		r.Target = "tool"
		if k.mdl != "" {
			r.Target = "model"
		}
		out[k] = &r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	g := sessionGroups["agent-run"]
	pact := "if(" + g.expr + " = '', actor, '')"
	query := strings.NewReplacer("{cuts}", sessionsCutsASOF, "{sid}", sessionsSidASOF, "{join}", sessionsJoinASOF, "{asof}", sessionsOnASOF, "{grp}", g.expr, "{pact}", pact,
		"{cols}", ", tool, "+stepReasonSQL+" AS reason", "{stepwhere}", " AND "+refusedTargetSQL).Replace(mostRefusedSessionsSQL)
	srows, err := a.DB.QueryContext(qctx, query)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	for srows.Next() {
		var k refusedKey
		var n uint64
		if err := srows.Scan(&k.srv, &k.tl, &k.mdl, &k.reason, &n); err != nil {
			return nil, err
		}
		if r := out[k]; r != nil {
			// The two queries read at different moments: a session always holds at least one refusal of its row, so more sessions than
			// refusals can only come from a record that arrived between the reads.
			r.Sessions = min(n, r.Refused)
		}
	}
	return out, srows.Err()
}

// pickMostRefused orders the rows (refusals, people, then name), keeps top of them and sums the refusals of all rows.
func pickMostRefused(m map[refusedKey]*MostRefusedRow, top int, from, to time.Time) (rows []MostRefusedRow, total uint64) {
	rows = []MostRefusedRow{}
	for _, r := range m {
		total += r.Refused
		reason := r.Reason
		if reason == "" {
			reason = reasonNone
		}
		f := sessionFilter{Server: r.Server, Tool: r.Tool, Model: r.Model, Reason: reason}
		r.Address = sessionsAddress(from, to, "refused", f)
		rows = append(rows, *r)
	}
	slices.SortFunc(rows, func(a, b MostRefusedRow) int {
		switch {
		case a.Refused != b.Refused:
			return cmpU(b.Refused, a.Refused)
		case a.People != b.People:
			return cmpU(b.People, a.People)
		}
		return strings.Compare(a.Server+"\x00"+a.Tool+"\x00"+a.Model+"\x00"+a.Reason, b.Server+"\x00"+b.Tool+"\x00"+b.Model+"\x00"+b.Reason)
	})
	if len(rows) > top {
		rows = rows[:top]
	}
	return rows, total
}

func (a *Audit) mostRefused(w http.ResponseWriter, r *http.Request, _ Session) {
	q := r.URL.Query()
	for k := range q { // the approved shape has no filter: a script that sends one is told, not given the numbers of everybody
		if !slices.Contains([]string{"period", "from", "to", "top"}, k) {
			writeErr(w, http.StatusBadRequest, "Most refused takes only period, from, to and top")
			return
		}
	}
	from, to, err := cardPeriod(r, time.Now())
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	top, err := cardTop(q)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	since, filling, ok := a.stepsReady(w, r)
	if !ok {
		return
	}
	m, err := a.mostRefusedRows(r.Context(), from, to)
	if err != nil {
		slog.Error("sessions: most refused", "err", err)
		writeErr(w, http.StatusBadGateway, "the audit store did not answer")
		return
	}
	rows, total := pickMostRefused(m, top, from, to)
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "days": int(to.Sub(from).Hours() / 24), "since": since.Format(sessionTime), "filling": filling,
		"top": top, "refused": total, "rows": rows})
}
