package console

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// GET /api/sessions and GET /api/sessions/{group}/{value}/{start} (experimental, docs/audit.md). Both read ambit_steps_v1
// (steps_store.go). Admin only, like GET /api/audit. Every value reaches ClickHouse as a parameter; the only SQL text chosen by
// the request is one of the fixed expressions of sessionGroups.
//
// A session is the calls of one actor on one ingress, joined by the client session ID when a call has one, else cut by a gap of
// more than sessionGapSeconds between calls. The gap is fixed (no setting).
const (
	sessionGapSeconds = 1800
	sessionsMaxLimit  = 200    // one page of the list
	sessionsCSVLimit  = 10_000 // rows of the list as CSV
	sessionStepsCap   = 5_000  // steps of one replay, as JSON or CSV
	sessionsDefLimit  = 50
	sessionsMaxDays   = 30 // the longest period; server, tool and provider are cut at sessionsMaxDaysWide
	sessionsWideDays  = 7
	sessionValueMax   = 1000 // bytes of a group value
	sessionTime       = "2006-01-02T15:04:05.000000000Z"
	stepsCHTime       = "2006-01-02 15:04:05.000000000"
)

// sessionGroup is how a list is grouped: expr is the SQL of the group value; actorGroup says the value is itself the actor, so
// a session is the calls of one value; otherwise (client session, provider, server, tool) the calls of one agent-run actor
// inside the value are one session, so two actors that send the same client session ID are two sessions.
type sessionGroup struct {
	expr       string
	actorGroup bool
	wide       bool // not in the sort order of the table: the period is at most sessionsWideDays and the sort may use the disk
}

// A call without the attribute (no key ID, no agent, no server) is in the group with the empty value. That group is cut by actor,
// like client-session: the empty value alone would join the calls of all the actors that lack it into one session.
var sessionGroups = map[string]sessionGroup{
	"agent-run":      {expr: "actor", actorGroup: true},
	"person":         {expr: "email", actorGroup: true},
	"agent":          {expr: "agent", actorGroup: true},
	"key":            {expr: "key_id", actorGroup: true},
	"client-session": {expr: "client_session"},
	"provider":       {expr: "provider", wide: true},
	"server":         {expr: "server", wide: true},
	"tool":           {expr: "concat(server, ' · ', tool)", wide: true},
}

// The columns of the search text (email, agent, key_id, tool) are carried only when there is a search: the fewer columns, the less memory.
// sessionsSQL cuts the steps of the period into sessions and sums each one. {grp}, {pact}, {cols}, {cuts}, {sid}, {join}, {having} and
// {hits} are fixed text of this file; everything else is a parameter. Filters on the outcome and on the search text are in HAVING:
// they never change where a session starts or ends.
//
// A step with a client session ID is in the session of that ID. A step without one is cut by the gap from the step before it among
// the steps without an ID of the same group, entrance and actor (a partition): "cuts" has the times at which a session of the
// partition starts (its first step, and each step more than {gap} seconds after the one before it); the session of a step is the
// last cut at or before it. So a model call that has an ID and a tool call that has none, of one agent, do not cut each other into
// single-step sessions. Window functions were measured first: 560 MiB for 7 days, over the memory of the chart's ClickHouse
// (docs/performance.md). Two ways to find the last cut, by what was measured:
//   - sessionsCutsASOF, for a grouping by actor (agent-run, person, agent, key, client-session; up to 30 days): an ASOF join with
//     the cuts, one row each. Nothing is copied to the steps, so the memory does not grow with the number of cuts of an actor (an
//     agent that runs every hour has 720 in 30 days: 120 MiB, against 620 MiB with arrays). With the 33,000 partitions of a 7-day list by tool it was
//     slower and used more (19 s and 1.3 GiB, against 5 s and 385 MiB).
//   - sessionsCutsArrays, for server, tool and provider (up to 7 days, many partitions with a few cuts each): the cuts of a
//     partition are an array that each step counts in.
const sessionsSQL = sessionsWith + sessionsSelect + sessionsFrom + sessionsTail

// The parts of sessionsSQL. The most-refused card (toolhealth_api.go) takes the first and the third, so it cuts sessions with the same
// rules and the same text; {stepwhere} is empty for the list.
const sessionsWith = `WITH cuts AS (
  SELECT grp, ingress, pact, {cuts}
  FROM (SELECT {grp} AS grp, ingress, {pact} AS pact, arraySort(groupArray(toUnixTimestamp64Nano(ts))) AS st
        FROM ` + stepsTable + `
        WHERE ts >= {from:DateTime64(9, 'UTC')} AND ts < {to:DateTime64(9, 'UTC')} AND client_session = ''
        GROUP BY grp, ingress, pact))
`

const sessionsSelect = `SELECT grp, argMin(actor_kind, ts) AS kind_of, min(actor) AS actor_min, min(ts) AS started, max(ts) AS ended, count() AS steps,
       countIf(kind = 'llm') AS model_calls, countIf(kind = 'mcp') AS tool_calls,
       countIf(outcome = 'refused') AS refused, countIf(outcome = 'failed') AS failed,
       sum(input_tokens) AS tokens_in, sum(output_tokens) AS tokens_out,
       groupUniqArrayIf(3)(server, server != '') AS servers, groupUniqArrayIf(3)(model, model != '') AS models,
       argMin(session_source, ts) AS source, ingress AS ing, pact AS pa, client_session AS cs{hits}
`

const sessionsFrom = `FROM (
  SELECT s.*, if(s.client_session != '', 0, {sid}) AS sid
  FROM (SELECT ts, toUnixTimestamp64Nano(ts) AS tns, actor, actor_kind, ingress, client_session, session_source, kind, model, server, outcome, input_tokens, output_tokens{cols},
               {grp} AS grp, {pact} AS pact
        FROM ` + stepsTable + `
        WHERE ts >= {from:DateTime64(9, 'UTC')} AND ts < {to:DateTime64(9, 'UTC')}{stepwhere}) AS s
  {join} cuts AS c ON s.grp = c.grp AND s.ingress = c.ingress AND s.pact = c.pact{asof}
)
`

const sessionsTail = `GROUP BY grp, ingress, pact, client_session, sid
{having}
ORDER BY ended DESC, started DESC, grp ASC, actor_min ASC
LIMIT {limit:UInt32} OFFSET {offset:UInt32}`

// The two ways to find the cut of a step (see sessionsSQL): the cuts column or rows of the CTE, the expression of the session, the join.
const (
	sessionsCutsASOF   = `arrayJoin(arrayFilter((x, d, i) -> i = 1 OR d > {gap:UInt32} * 1000000000, st, arrayDifference(st), arrayEnumerate(st))) AS cut`
	sessionsSidASOF    = `c.cut`
	sessionsJoinASOF   = `ASOF LEFT JOIN`
	sessionsOnASOF     = ` AND s.tns >= c.cut`
	sessionsCutsArrays = `arrayFilter((x, d) -> d > {gap:UInt32} * 1000000000, st, arrayDifference(st)) AS cuts`
	sessionsSidArrays  = `arrayCount(x -> x <= s.tns, c.cuts)`
	sessionsJoinArrays = `LEFT JOIN`
)

// sessionsHits counts the steps that contain the search text (a case-insensitive text match, never a pattern).
const sessionsHits = `,
       countIf(positionCaseInsensitiveUTF8(concat(email, '\n', agent, '\n', key_id, '\n', server, '\n', tool, '\n', model), {q:String}) > 0) AS hits`

// SessionRow is one session of the list.
type SessionRow struct {
	Group      string   `json:"group"`
	Value      string   `json:"value"`
	Address    string   `json:"address"`
	ActorKind  string   `json:"actorKind"`
	Start      string   `json:"start"`
	End        string   `json:"end"`
	Steps      uint64   `json:"steps"`
	ModelCalls uint64   `json:"modelCalls"`
	ToolCalls  uint64   `json:"toolCalls"`
	Refused    uint64   `json:"refused"`
	Failed     uint64   `json:"failed"`
	Tokens     uint64   `json:"tokens"` // InputTokens + OutputTokens
	Servers    []string `json:"servers"`
	Models     []string `json:"models"`
	Source     string   `json:"source"`

	InputTokens  uint64 `json:"inputTokens"`
	OutputTokens uint64 `json:"outputTokens"`
	Ingress      string `json:"ingress"` // private or public (a call that logs no entrance is private)
	// The next fields come from one more query for the sessions of the page (sessionsPage): the JSON list has them, the CSV does not.
	Agent         string        `json:"agent"`           // the first agent of the session ("" when no call has one)
	AgentMode     string        `json:"agentMode"`       // itself or person: whom the agent acts for ("" when unknown)
	Person        string        `json:"person"`          // the email of the first call that has one; "" when the agent acts as itself
	Platform      string        `json:"platform"`        // the declared platform of the agent (what its owner said)
	ClientProgram string        `json:"clientProgram"`   // claude-code, opencode or codex when the session header says so, else ""
	Guard         *SessionGuard `json:"guard,omitempty"` // nil (no "guard") when the page's extra query failed: the answer says cardFieldsMissing
	Calls         []uint64      `json:"calls,omitempty"` // the calls in sessionBuckets equal parts of the session's time, counts only
	// Captured is true when content of a call of the session is stored and not yet expired (a capture window covered it): the card shows a
	// lock. The list is for admins only. It is a fact of the session, not a link: the replay says which window and which steps.
	Captured bool       `json:"captured"`
	key      sessionKey // what finds the steps of the session again
}

// clearCardFields empties what the page's query fills (sessionsPage), for an answer without it.
func (r *SessionRow) clearCardFields() {
	r.Agent, r.AgentMode, r.Person, r.Platform, r.ClientProgram, r.Guard, r.Calls, r.Captured = "", "", "", "", "", nil, nil, false
}

// SessionGuard counts the calls of a session that have a record of the guard (the same records and the same rule as the replay:
// a record without the caller's email is never tied to a person, so it is not counted).
type SessionGuard struct {
	Masked     uint64 `json:"masked"`     // calls with a masking record
	Withheld   uint64 `json:"withheld"`   // calls whose result was withheld
	Injection  uint64 `json:"injection"`  // calls with an injection record (found, masked or rejected)
	Compressed uint64 `json:"compressed"` // calls whose result was compressed
}

// sessionKey is what the steps of a session have in common (see sessionsSQL): the group value, the entrance, the actor of the cut,
// the client session and the first and last time. Not in the JSON: the client session is a hash that stays in the store.
type sessionKey struct {
	grp, ingress, pact, cs string
	from, to               int64 // nanoseconds
}

type sessionPeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// SessionsAnswer is the answer of GET /api/sessions.
type SessionsAnswer struct {
	Period  sessionPeriod `json:"period"`
	By      string        `json:"by"`
	Outcome string        `json:"outcome"`
	Limit   int           `json:"limit"`
	Offset  int           `json:"offset"`
	HasMore bool          `json:"hasMore"`
	Since   string        `json:"since"`
	Filling bool          `json:"filling"`
	// CardFieldsMissing is set when the query for the card fields of the page failed: the sessions are there, the fields that query
	// fills (agent, person, platform, program, guard, calls) are empty, and the page says so. Absent when all is well.
	CardFieldsMissing bool         `json:"cardFieldsMissing,omitempty"`
	Sessions          []SessionRow `json:"sessions"`
}

// SessionStep is one call of a session. InSession is set only with all=1.
type SessionStep struct {
	Time          string `json:"time"`
	Kind          string `json:"kind"`
	Actor         string `json:"actor"`
	ActorKind     string `json:"actorKind"`
	Email         string `json:"email"`
	KeyID         string `json:"keyId"`
	Agent         string `json:"agent"`
	Identity      string `json:"identity"`
	Ingress       string `json:"ingress"`
	ClientSession string `json:"clientSession"`
	SessionSource string `json:"sessionSource"`
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Router        string `json:"router"`
	Server        string `json:"server"`
	Tool          string `json:"tool"`
	Outcome       string `json:"outcome"`
	Refusal       string `json:"refusal"`
	Limit         string `json:"limit"`
	Status        string `json:"status"`
	McpErrorCode  int32  `json:"mcpErrorCode"`
	PromptGuard   string `json:"promptGuard"`
	DurationMs    uint32 `json:"durationMs"`
	InputTokens   uint32 `json:"inputTokens"`
	OutputTokens  uint32 `json:"outputTokens"`
	RequestBytes  uint32 `json:"requestBytes"`
	CallID        string `json:"callId"`
	SpanID        string `json:"spanId"`
	InSession     *bool  `json:"inSession,omitempty"`
	// Captured is true when content of the step is stored (not expired); CaptureWindow names the window. Both are set for admins only
	// (the replay is admin-only) and never hold content.
	Captured      bool       `json:"captured"`
	CaptureWindow string     `json:"captureWindow,omitempty"`
	Guard         *StepGuard `json:"guard,omitempty"`
	ts            time.Time  // the time with its nanoseconds, for the gap and the minutes
	g             string     // the value of the group expression
}

// StepGuard are the guard's records of one call: the same shapes as in GET /api/audit. Counts and names only.
type StepGuard struct {
	Masking     *Masking     `json:"masking,omitempty"`
	Withheld    *Withheld    `json:"withheld,omitempty"`
	Injection   *Injection   `json:"injection,omitempty"`
	Compression *Compression `json:"compression,omitempty"`
}

// SessionAnswer is the answer of GET /api/sessions/{group}/{value}/{start}.
type SessionAnswer struct {
	Group     string        `json:"group"`
	Value     string        `json:"value"`
	Start     string        `json:"start"`
	End       string        `json:"end"`
	All       bool          `json:"all"`
	Truncated bool          `json:"truncated"`
	Steps     []SessionStep `json:"steps"`
}

// SessionAddress is the path of the replay of a session. The value is base64url without padding, so any text (a person's email
// with + or /, Unicode, a newline) is one safe path segment; the empty value is "_", which no base64 text can be.
func SessionAddress(group, value string, start time.Time) string {
	v := "_"
	if value != "" {
		v = base64.RawURLEncoding.EncodeToString([]byte(value))
	}
	return "/api/sessions/" + group + "/" + v + "/" + start.UTC().Format(sessionTime)
}

func sessionValue(seg string) (string, error) {
	if seg == "_" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil || len(b) > sessionValueMax || !utf8.Valid(b) {
		return "", errors.New("the value of the address is not valid")
	}
	return string(b), nil
}

func (a *Audit) registerSteps(mux *http.ServeMux, admin func(func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc) {
	mux.HandleFunc("GET /api/sessions", admin(a.sessionsList))
	mux.HandleFunc("GET /api/sessions/{group}/{value}/{start}", admin(a.sessionReplay))
	// The two cards above the list (toolhealth_api.go). The paths are fixed words, so they do not match the replay's {group}/{value}/{start}.
	mux.HandleFunc("GET /api/sessions/tool-health", admin(a.toolHealth))
	mux.HandleFunc("GET /api/sessions/most-refused", admin(a.mostRefused))
}

// sessionsPeriod reads period (24h, 7d, 30d; the default is 24h) or from and to (RFC 3339 or a date; to is not included).
func sessionsPeriod(q map[string][]string, now time.Time) (from, to time.Time, err error) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if p := get("period"); p != "" {
		if get("from") != "" || get("to") != "" {
			return from, to, errors.New("give period, or from and to, not both")
		}
		d, ok := map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}[p]
		if !ok {
			return from, to, errors.New("period is 24h, 7d or 30d")
		}
		return now.Add(-d), now, nil
	}
	parse := func(v string) (time.Time, error) {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UTC(), nil
		}
		return time.Parse("2006-01-02", v)
	}
	var e1, e2 error
	switch f, t := get("from"), get("to"); {
	case f == "" && t == "":
		return now.Add(-24 * time.Hour), now, nil
	case t == "":
		from, e1 = parse(f)
		to = now
	case f == "":
		to, e2 = parse(t)
		from = to.Add(-24 * time.Hour)
	default:
		from, e1 = parse(f)
		to, e2 = parse(t)
	}
	if e1 != nil || e2 != nil {
		return from, to, errors.New("from and to are 2026-12-01 or RFC 3339")
	}
	if !from.Before(to) {
		return from, to, errors.New("from must be before to")
	}
	if !timeInRange(from, now) || !timeInRange(to, now) {
		return from, to, errors.New("from and to are between 1970 and tomorrow")
	}
	return from, to, nil
}

// timeInRange is true for a time ClickHouse's DateTime64(9) holds and the table can have: from 1970 to a day after now.
func timeInRange(t, now time.Time) bool {
	return !t.Before(time.Unix(0, 0)) && !t.After(now.Add(24*time.Hour))
}

func chStamp(t time.Time) string { return t.UTC().Format(stepsCHTime) }

// storeTable tells a missing table (503, a note) from a store that does not answer (502).
func (a *Audit) stepsReady(w http.ResponseWriter, r *http.Request) (since time.Time, filling, ok bool) {
	since, filling, ok, err := a.StepsHistory(r.Context())
	if err != nil {
		slog.Error("sessions: history", "err", err)
		writeErr(w, http.StatusBadGateway, "the audit store did not answer")
		return since, false, false
	}
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "the sessions table does not exist yet: the console creates it after the collector has created otel_logs")
		return since, false, false
	}
	return since, filling, true
}

func (a *Audit) sessionsList(w http.ResponseWriter, r *http.Request, _ Session) {
	q := r.URL.Query()
	for _, name := range []string{"period", "from", "to", "by", "outcome", "q", "limit", "offset", "format", "server", "tool", "model", "reason"} {
		if len(q[name]) > 1 {
			for _, v := range q[name] {
				if keyShaped.MatchString(v) {
					writeErr(w, http.StatusBadRequest, errKeyValue.Error())
					return
				}
			}
			writeErr(w, http.StatusBadRequest, "give "+name+" once")
			return
		}
	}
	by := q.Get("by")
	if by == "" {
		by = "agent-run"
	}
	grp, ok := sessionGroups[by]
	if !ok {
		writeErr(w, http.StatusBadRequest, "by is agent-run, person, agent, key, provider, server, tool or client-session")
		return
	}
	outcome := q.Get("outcome")
	if outcome == "" {
		outcome = "any"
	}
	if outcome != "any" && outcome != "refused" && outcome != "failed" {
		writeErr(w, http.StatusBadRequest, "outcome is any, refused or failed")
		return
	}
	search := q.Get("q")
	if keyShaped.MatchString(search) {
		writeErr(w, http.StatusBadRequest, errKeyValue.Error())
		return
	}
	if !callName(search) {
		writeErr(w, http.StatusBadRequest, "q is at most 200 characters, without control characters")
		return
	}
	sf, err := sessionStepFilter(q)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	csv := q.Get("format") == "csv"
	if v := q.Get("format"); v != "" && v != "csv" && v != "json" {
		writeErr(w, http.StatusBadRequest, "format is json or csv")
		return
	}
	maxLimit, limit := sessionsMaxLimit, sessionsDefLimit
	if csv {
		maxLimit, limit = sessionsCSVLimit, sessionsCSVLimit
	}
	offset := 0
	for name, dst := range map[string]*int{"limit": &limit, "offset": &offset} {
		if v := q.Get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || (name == "limit" && n < 1) || (name == "offset" && n > 1_000_000) {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("limit is 1 to %d and offset is 0 or more", maxLimit))
				return
			}
			*dst = n
		}
	}
	limit = min(limit, maxLimit) // a larger limit is cut, not refused
	now := time.Now().UTC()
	from, to, err := sessionsPeriod(q, now)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	days := sessionsMaxDays
	if grp.wide {
		days = sessionsWideDays
	}
	if to.Sub(from) > time.Duration(days)*24*time.Hour {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("a period is at most %d days when sessions are grouped by %s", days, by))
		return
	}
	since, filling, ok := a.stepsReady(w, r)
	if !ok {
		return
	}
	rows, more, err := a.sessions(r.Context(), by, grp, from, to, outcome, search, sf, limit, offset)
	if err != nil {
		slog.Error("sessions: list", "err", err)
		writeErr(w, http.StatusBadGateway, "the audit store did not answer")
		return
	}
	missing := false
	if !csv { // the card's fields cost one more query, for the sessions of the page only; the CSV has the columns of the list query
		if err := a.sessionsPage(r.Context(), grp, rows); err != nil { // the list is still useful: answer it without these fields
			slog.Error("sessions: card fields", "err", err)
			missing = true
			for i := range rows {
				rows[i].clearCardFields()
			}
		}
	}
	ans := SessionsAnswer{Period: sessionPeriod{From: from.Format(sessionTime), To: to.Format(sessionTime)}, By: by, Outcome: outcome, Limit: limit, Offset: offset,
		HasMore: more, Since: since.Format(sessionTime), Filling: filling, CardFieldsMissing: missing, Sessions: rows}
	if !csv {
		writeJSON(w, http.StatusOK, ans)
		return
	}
	note := fmt.Sprintf("Sessions by %s, %s to %s (UTC). Filters: outcome=%s; q=%s%s. Counted since %s%s. At most %d rows%s.", by, ans.Period.From, ans.Period.To, outcome, search, sf.text(), ans.Since,
		map[bool]string{true: " (earlier calls are still being copied)", false: ""}[filling], sessionsCSVLimit, map[bool]string{true: "; more sessions exist: narrow the period or the filters", false: ""}[more])
	table := make([][]any, 0, len(rows))
	for _, s := range rows {
		table = append(table, []any{s.Group, s.Value, s.Start, s.End, s.Steps, s.ModelCalls, s.ToolCalls, s.Refused, s.Failed, s.Tokens,
			strings.Join(s.Servers, "; "), strings.Join(s.Models, "; "), s.Source, s.InputTokens, s.OutputTokens, s.Ingress})
	}
	writeUsageCSV(w, "sessions-"+by+"-"+from.Format("2006-01-02"), note,
		[]any{"group", "value", "start", "end", "steps", "model_calls", "tool_calls", "refused", "failed", "tokens", "servers", "models", "source", "input_tokens", "output_tokens", "ingress"}, table)
}

// sessions runs sessionsSQL. It asks for one row more than limit to tell if another page exists.
func (a *Audit) sessions(ctx context.Context, by string, g sessionGroup, from, to time.Time, outcome, search string, sf sessionFilter, limit, offset int) ([]SessionRow, bool, error) {
	pact := "actor"
	if g.actorGroup { // a group value that is empty is cut by actor
		pact = "if(" + g.expr + " = '', actor, '')"
	}
	having, hits := "", ""
	var conds []string
	var extra []string // the columns of the step that the search and the filters read, each once
	need := func(c string) {
		if !slices.Contains(extra, c) {
			extra = append(extra, c)
		}
	}
	// A step filter (server, tool, model, reason) holds when ONE step has all of them and the outcome: a session with a refused call
	// to one tool and an allowed call to another does not match by two different steps.
	if cond := sf.cond(outcome); cond != "" {
		conds = append(conds, "countIf("+cond+") > 0")
		for _, c := range sf.columns() {
			need(c)
		}
	} else if outcome == "refused" {
		conds = append(conds, "refused > 0")
	} else if outcome == "failed" {
		conds = append(conds, "failed > 0")
	}
	if search != "" {
		hits = sessionsHits
		for _, c := range []string{"email", "agent", "key_id", "tool"} {
			need(c)
		}
		conds = append(conds, "hits > 0")
	}
	cols := ""
	if len(extra) > 0 {
		cols = ", " + strings.Join(extra, ", ")
	}
	if len(conds) > 0 {
		having = "HAVING " + strings.Join(conds, " AND ")
	}
	cuts, sid, join, asof := sessionsCutsASOF, sessionsSidASOF, sessionsJoinASOF, sessionsOnASOF
	if g.wide {
		cuts, sid, join, asof = sessionsCutsArrays, sessionsSidArrays, sessionsJoinArrays, ""
	}
	query := strings.NewReplacer("{cuts}", cuts, "{sid}", sid, "{join}", join, "{asof}", asof, "{grp}", g.expr, "{pact}", pact, "{having}", having, "{hits}", hits, "{cols}", cols, "{stepwhere}", "").Replace(sessionsSQL)
	params := clickhouse.Parameters{"gap": strconv.Itoa(sessionGapSeconds), "from": chStamp(from), "to": chStamp(to), "limit": strconv.Itoa(limit + 1), "offset": strconv.Itoa(offset)}
	if search != "" {
		params["q"] = chString(search)
	}
	sf.params(params)
	// The window functions sort the period; the sort and the grouping may use the disk after 64 MiB, and two threads read the period (each thread holds its own blocks) (design 2.5 asks for it for
	// server, tool and provider, which are not in the sort order of the table; the others are in the same bounds).
	settings := clickhouse.Settings{"max_execution_time": 60, "log_comment": "ambit-sessions-list",
		"max_bytes_before_external_sort": 64 << 20, "max_bytes_before_external_group_by": 64 << 20, "max_threads": 2}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(params), clickhouse.WithSettings(settings)), query)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []SessionRow{}
	for rows.Next() {
		var s SessionRow
		var start, end time.Time
		var actor string
		var hitsN uint64
		dst := []any{&s.Value, &s.ActorKind, &actor, &start, &end, &s.Steps, &s.ModelCalls, &s.ToolCalls, &s.Refused, &s.Failed, &s.InputTokens, &s.OutputTokens, &s.Servers, &s.Models, &s.Source,
			&s.key.ingress, &s.key.pact, &s.key.cs}
		if search != "" {
			dst = append(dst, &hitsN)
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, false, err
		}
		s.Group, s.Start, s.End = by, start.UTC().Format(sessionTime), end.UTC().Format(sessionTime)
		s.Address = SessionAddress(by, s.Value, start)
		s.Tokens = s.InputTokens + s.OutputTokens
		s.Ingress = cmp.Or(s.key.ingress, "private")
		s.key.grp, s.key.from, s.key.to = s.Value, start.UnixNano(), end.UnixNano()
		s.Guard, s.Calls = &SessionGuard{}, make([]uint64, sessionBuckets)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// sessionsPageSeconds is the longest the query of the card fields may run. The fields are extra: when the query takes longer (a session
// of weeks makes it read the guard's records of all those weeks), it is stopped and the list is answered without them (cardFieldsMissing).
const sessionsPageSeconds = 10

// sessionBuckets is the number of parts the calls of a session are counted in, for the small chart of a card.
const sessionBuckets = 12

// sessionsPageSQL reads what the card of a session shows and the list query does not give: for the sessions of one page only (the
// {page} parameter: one tuple of index, group value, entrance, actor of the cut, client session, first and last time in nanoseconds
// for each session), the calls in sessionBuckets equal parts of the session's time, the guard's records of its calls, and who it is
// (the first agent, mode, platform, program and person). The steps of a session are found again by the same key that cut it (the
// group value, the entrance, the actor of the cut and the client session) between its first and last time: two sessions of one key
// never overlap in time. Each session is read only for its own time ({swhere}: its time, and its actor when the cut has one, so the
// sort order (actor, ts) of the table finds it; not one range from the first to the last session of the page, which one session of
// days would stretch over everything between). The guard's records are rows of otel_logs that follow their call by seconds: they
// are read for the same times, from one minute before a session to guardRecordLag after it ({gwhere}, ranges that overlap are one), and each call has them only when the record names the
// same email as the call (like the replay, addStepGuards). One row of g for each call, so a record delivered twice counts once.
const sessionsPageSQL = `WITH pg AS (
  SELECT t.1 AS i, t.2 AS grp, t.3 AS ingress, t.4 AS pact, t.5 AS cs, t.6 AS s_ns, t.7 AS e_ns
  FROM (SELECT arrayJoin({page:Array(Tuple(UInt32, String, String, String, String, Int64, Int64))}) AS t)
), g AS (
  SELECT LogAttributes['ambit.call_id'] AS id, LogAttributes['jwt.email'] AS who,
         max(LogAttributes['ambit.kind'] = 'masking') AS m, max(LogAttributes['ambit.kind'] = 'withheld') AS w,
         max(LogAttributes['ambit.kind'] = 'injection') AS inj, max(LogAttributes['ambit.kind'] = 'compression') AS c
  FROM otel_logs
  WHERE LogAttributes['ambit.kind'] IN ('masking', 'withheld', 'injection', 'compression')
    AND ({gwhere})
    AND LogAttributes['jwt.email'] != '' AND LogAttributes['ambit.call_id'] != ''
  GROUP BY id, who
)
SELECT pg.i AS i, {buckets}, sum(g.m), sum(g.w), sum(g.inj), sum(g.c),
       argMinIf(s.agent, s.tns, s.agent != '') AS agent, argMinIf(s.agent_mode, s.tns, s.agent_mode != '') AS mode,
       argMinIf(s.email, s.tns, s.email != '') AS person, argMinIf(s.platform, s.tns, s.platform != '') AS platform,
       argMinIf(s.client_program, s.tns, s.client_program != '') AS program,
       countIf(s.cap) AS captured
FROM (SELECT toUnixTimestamp64Nano(ts) AS tns, {grp} AS grp, ingress, {pact} AS pact, client_session, call_id, email, agent, agent_mode, platform, client_program,
             {cap} AS cap
      FROM ` + stepsTable + `
      WHERE {swhere}) AS s
INNER JOIN pg ON s.grp = pg.grp AND s.ingress = pg.ingress AND s.pact = pg.pact AND s.client_session = pg.cs
LEFT JOIN g ON s.call_id = g.id AND s.email = g.who
WHERE s.tns >= pg.s_ns AND s.tns <= pg.e_ns
GROUP BY pg.i`

// sessionsPage fills the card fields of the rows (see sessionsPageSQL). A session that the query does not find (its steps are
// gone, for example by the retention between the two queries) keeps zeros.
func (a *Audit) sessionsPage(ctx context.Context, g sessionGroup, rows []SessionRow) error {
	if len(rows) == 0 {
		return nil
	}
	pact := "actor"
	if g.actorGroup {
		pact = "if(" + g.expr + " = '', actor, '')"
	}
	tuples := make([]string, len(rows))
	var sconds []string // the steps: one condition for each session that has an actor of its cut; the others are ranges of time that merge
	var open, guard []span
	for i, r := range rows {
		tuples[i] = fmt.Sprintf("(%d,%s,%s,%s,%s,%d,%d)", i, chQuote(r.key.grp), chQuote(r.key.ingress), chQuote(r.key.pact), chQuote(r.key.cs), r.key.from, r.key.to)
		switch { // the actor of the session, when the group or the cut says it: the sort order (actor, ts) then finds the session's steps
		case g.expr == "actor":
			sconds = append(sconds, "(actor = "+chQuote(r.key.grp)+" AND "+span{r.key.from, r.key.to}.sql("ts", "<=")+")")
		case r.key.pact != "":
			sconds = append(sconds, "(actor = "+chQuote(r.key.pact)+" AND "+span{r.key.from, r.key.to}.sql("ts", "<=")+")")
		default:
			open = append(open, span{r.key.from, r.key.to})
		}
		guard = append(guard, span{r.key.from - int64(time.Minute), r.key.to + int64(guardRecordLag)})
	}
	for _, sp := range mergeSpans(open) {
		sconds = append(sconds, "("+sp.sql("ts", "<=")+")")
	}
	var gconds []string
	for _, sp := range mergeSpans(guard) {
		gconds = append(gconds, "("+sp.sql("Timestamp", "<")+")")
	}
	buckets := make([]string, sessionBuckets)
	for i := range buckets {
		buckets[i] = fmt.Sprintf("countIf(intDiv((s.tns - pg.s_ns) * %d, pg.e_ns - pg.s_ns + 1) = %d)", sessionBuckets, i)
	}
	query := strings.NewReplacer("{buckets}", strings.Join(buckets, ", "), "{grp}", g.expr, "{pact}", pact,
		"{swhere}", strings.Join(sconds, " OR "), "{gwhere}", strings.Join(gconds, " OR "), "{cap}", a.capturedSQL(ctx, rows)).Replace(sessionsPageSQL)
	params := clickhouse.Parameters{"page": "[" + strings.Join(tuples, ",") + "]"}
	settings := clickhouse.Settings{"max_execution_time": sessionsPageSeconds, "log_comment": "ambit-sessions-page", "max_bytes_before_external_group_by": 64 << 20, "max_threads": 2}
	res, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(params), clickhouse.WithSettings(settings)), query)
	if err != nil {
		return err
	}
	defer res.Close()
	for res.Next() {
		var i uint32
		var n [sessionBuckets]uint64
		var m, w, inj, c, capN uint64
		var agent, mode, person, platform, program string
		dst := []any{&i}
		for k := range n {
			dst = append(dst, &n[k])
		}
		dst = append(dst, &m, &w, &inj, &c, &agent, &mode, &person, &platform, &program, &capN)
		if err := res.Scan(dst...); err != nil {
			return err
		}
		if int(i) >= len(rows) {
			continue
		}
		r := &rows[i]
		copy(r.Calls, n[:])
		r.Guard = &SessionGuard{Masked: m, Withheld: w, Injection: inj, Compressed: c}
		r.Agent, r.AgentMode, r.Platform, r.ClientProgram = agent, mode, platform, programWord(program)
		r.Captured = capN > 0
		if mode != "itself" { // an agent that acts as itself has the email of its service account: that is not a person
			r.Person = person
		}
	}
	return res.Err()
}

// span is a time range in nanoseconds since the epoch: from (included) to (included for the steps, excluded for the guard's records).
type span struct{ from, to int64 }

// sql is the condition on a column of time for the range. Both numbers are integers that this code made: nothing of the data is in it.
func (r span) sql(col, upper string) string {
	return fmt.Sprintf("%[1]s >= fromUnixTimestamp64Nano(%[2]d, 'UTC') AND %[1]s %[4]s fromUnixTimestamp64Nano(%[3]d, 'UTC')", col, r.from, r.to, upper)
}

// mergeSpans joins the ranges that overlap or touch, in time order.
func mergeSpans(in []span) []span {
	s := slices.Clone(in)
	slices.SortFunc(s, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	var out []span
	for _, r := range s {
		if n := len(out); n > 0 && r.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, r.to)
			continue
		}
		out = append(out, r)
	}
	return out
}

// programWord is the client program of a session when it is one of the words the gateway writes (ambit.session.program in the
// chart's access log); any other value of the column is not passed on, so the API keeps the promise of docs/audit.md whatever the table holds.
func programWord(v string) string {
	switch v {
	case "claude-code", "opencode", "codex":
		return v
	}
	return ""
}

// chQuote writes one String inside a tuple of a parameter: quoted, with the characters that the text format reads as escapes written as escapes.
func chQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`, "\t", `\t`, "\b", `\b`, "\f", `\f`, "\x00", `\0`).Replace(v) + "'"
}

const stepColumns = `ts, actor, actor_kind, email, key_id, agent, identity, ingress, client_session, session_source, kind, provider, model, router, server, tool,
       outcome, refusal, limit_hit, status, mcp_error_code, prompt_guard, duration_ms, input_tokens, output_tokens, request_bytes, call_id, span_id`

func scanSteps(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]SessionStep, error) {
	var out []SessionStep
	for rows.Next() {
		var s SessionStep
		if err := rows.Scan(&s.ts, &s.Actor, &s.ActorKind, &s.Email, &s.KeyID, &s.Agent, &s.Identity, &s.Ingress, &s.ClientSession, &s.SessionSource, &s.Kind, &s.Provider,
			&s.Model, &s.Router, &s.Server, &s.Tool, &s.Outcome, &s.Refusal, &s.Limit, &s.Status, &s.McpErrorCode, &s.PromptGuard, &s.DurationMs,
			&s.InputTokens, &s.OutputTokens, &s.RequestBytes, &s.CallID, &s.SpanID, &s.g); err != nil {
			return nil, err
		}
		s.ts = s.ts.UTC()
		s.Time = s.ts.Format(sessionTime)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *Audit) sessionReplay(w http.ResponseWriter, r *http.Request, _ Session) {
	q := r.URL.Query()
	group := r.PathValue("group")
	grp, ok := sessionGroups[group]
	if !ok {
		writeErr(w, http.StatusBadRequest, "the group is agent-run, person, agent, key, provider, server, tool or client-session")
		return
	}
	value, err := sessionValue(r.PathValue("value"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if keyShaped.MatchString(value) {
		writeErr(w, http.StatusBadRequest, errKeyValue.Error())
		return
	}
	start, err := time.Parse(time.RFC3339Nano, r.PathValue("start"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "the start of the address is a time like 2026-12-01T10:00:00.000000000Z")
		return
	}
	if !timeInRange(start, time.Now()) {
		writeErr(w, http.StatusBadRequest, "the start of the address is between 1970 and tomorrow")
		return
	}
	all := q.Get("all") == "1"
	if v := q.Get("all"); v != "" && v != "1" && v != "0" {
		writeErr(w, http.StatusBadRequest, "all is 1 or 0")
		return
	}
	csv := q.Get("format") == "csv"
	if v := q.Get("format"); v != "" && v != "csv" && v != "json" {
		writeErr(w, http.StatusBadRequest, "format is json or csv")
		return
	}
	if _, _, ok := a.stepsReady(w, r); !ok {
		return
	}
	ans, found, err := a.session(r.Context(), group, grp, value, start.UTC(), all)
	if err != nil {
		slog.Error("sessions: replay", "err", err)
		writeErr(w, http.StatusBadGateway, "the audit store did not answer")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "no session starts there")
		return
	}
	if !csv {
		a.markCaptured(r.Context(), ans.Steps)
		writeJSON(w, http.StatusOK, ans)
		return
	}
	note := fmt.Sprintf("Session %s %s from %s to %s (UTC)%s. At most %d steps%s.", group, value, ans.Start, ans.End,
		map[bool]string{true: ", with all calls of the same actor in those minutes", false: ""}[all], sessionStepsCap, map[bool]string{true: "; the session is cut here", false: ""}[ans.Truncated])
	table := make([][]any, 0, len(ans.Steps))
	for _, s := range ans.Steps {
		in := ""
		if s.InSession != nil {
			in = strconv.FormatBool(*s.InSession)
		}
		var masked, withheld, injection, cin, cout any = "", "", "", "", ""
		if g := s.Guard; g != nil {
			if g.Masking != nil {
				masked = g.Masking.Count
			}
			if g.Withheld != nil {
				withheld = g.Withheld.Reason
			}
			if g.Injection != nil {
				injection = g.Injection.Action + ": " + strings.Join(g.Injection.Rules, "; ")
			}
			if g.Compression != nil {
				cin, cout = g.Compression.BytesIn, g.Compression.BytesOut
			}
		}
		table = append(table, []any{s.Time, s.Kind, s.Actor, s.ActorKind, s.Email, s.KeyID, s.Agent, s.Identity, s.Ingress, s.ClientSession, s.SessionSource,
			s.Provider, s.Model, s.Router, s.Server, s.Tool, s.Outcome, s.Refusal, s.Limit, s.Status, int64(s.McpErrorCode), s.PromptGuard,
			int64(s.DurationMs), int64(s.InputTokens), int64(s.OutputTokens), int64(s.RequestBytes), s.CallID, in, masked, withheld, injection, cin, cout})
	}
	writeUsageCSV(w, "session-"+group+"-"+strings.NewReplacer(":", "").Replace(ans.Start), note,
		[]any{"time", "kind", "actor", "actor_kind", "email", "key_id", "agent", "identity", "ingress", "client_session", "session_source", "provider", "model", "router",
			"server", "tool", "outcome", "refusal", "limit", "status", "mcp_error_code", "prompt_guard", "duration_ms", "input_tokens", "output_tokens", "request_bytes",
			"call_id", "in_session", "masking_places", "withheld_reason", "injection", "compression_bytes_in", "compression_bytes_out"}, table)
}

// session finds the session that starts at start in the group and reads its steps; with all, also every call of the same actor
// in the minutes from its first to its last step. found is false when no step of the group starts at that time.
func (a *Audit) session(ctx context.Context, group string, g sessionGroup, value string, start time.Time, all bool) (*SessionAnswer, bool, error) {
	run := func(query string, params clickhouse.Parameters) ([]SessionStep, error) {
		rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(params), clickhouse.WithSettings(clickhouse.Settings{"max_execution_time": 60, "log_comment": "ambit-sessions-replay"})), query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanSteps(rows)
	}
	cols := stepColumns + `, ` + g.expr + ` AS g`
	// The step the session starts with names its actor, ingress and client session (the first by actor if two share the instant).
	first, err := run(`SELECT `+cols+` FROM `+stepsTable+` WHERE ts = {start:DateTime64(9, 'UTC')} AND `+g.expr+` = {value:String} ORDER BY actor, client_session, call_id LIMIT 1`,
		clickhouse.Parameters{"start": chStamp(start), "value": chString(value)})
	if err != nil || len(first) == 0 {
		return nil, false, err
	}
	head := first[0]
	where := ` AND ingress = {ingress:String} AND client_session = {cs:String}`
	params := clickhouse.Parameters{"start": chStamp(start), "end": chStamp(start.AddDate(0, 0, sessionsMaxDays)), "value": chString(value), "ingress": chString(head.Ingress), "cs": chString(head.ClientSession), "cap": strconv.Itoa(sessionStepsCap + 1)}
	byActor := !g.actorGroup || value == "" // a group value that is empty is cut by actor (see sessionsSQL)
	if byActor {
		where += ` AND actor = {actor:String}`
		params["actor"] = chString(head.Actor)
	}
	steps, err := run(`SELECT `+cols+` FROM `+stepsTable+` WHERE ts >= {start:DateTime64(9, 'UTC')} AND ts < {end:DateTime64(9, 'UTC')} AND `+g.expr+` = {value:String}`+where+` ORDER BY ts, call_id LIMIT {cap:UInt32}`, params)
	if err != nil {
		return nil, false, err
	}
	if head.ClientSession == "" { // the gap rule: the session ends at the first gap of more than sessionGapSeconds
		for i := 1; i < len(steps); i++ {
			if steps[i].ts.Sub(steps[i-1].ts) > sessionGapSeconds*time.Second {
				steps = steps[:i]
				break
			}
		}
	}
	truncated := len(steps) > sessionStepsCap
	if truncated {
		steps = steps[:sessionStepsCap]
	}
	firstTs, lastTs := steps[0].ts, steps[len(steps)-1].ts
	ans := &SessionAnswer{Group: group, Value: value, Start: firstTs.Format(sessionTime), End: lastTs.Format(sessionTime), All: all, Truncated: truncated}
	if all {
		// every call of the same actor in the whole minutes from the first to the last step
		actorCond, p := ` `+g.expr+` = {value:String}`, clickhouse.Parameters{"value": chString(value)}
		if byActor {
			actorCond, p = ` actor = {actor:String}`, clickhouse.Parameters{"actor": chString(head.Actor)}
		}
		p["from"], p["to"], p["cap"] = chStamp(firstTs.Truncate(time.Minute)), chStamp(lastTs.Truncate(time.Minute).Add(time.Minute)), strconv.Itoa(sessionStepsCap+1)
		steps, err = run(`SELECT `+cols+` FROM `+stepsTable+` WHERE ts >= {from:DateTime64(9, 'UTC')} AND ts < {to:DateTime64(9, 'UTC')} AND`+actorCond+` ORDER BY ts, call_id LIMIT {cap:UInt32}`, p)
		if err != nil {
			return nil, false, err
		}
		if len(steps) > sessionStepsCap {
			steps, ans.Truncated = steps[:sessionStepsCap], true
		}
		for i := range steps {
			s := &steps[i]
			in := s.g == value && s.Ingress == head.Ingress && s.ClientSession == head.ClientSession && !s.ts.Before(firstTs) && !s.ts.After(lastTs) && (!byActor || s.Actor == head.Actor)
			s.InSession = &in
		}
	}
	// the guard's records come seconds after their call: read the minutes of the steps, not everything since the start (design 2.5)
	lo, hi := steps[0].ts, steps[0].ts
	for _, s := range steps {
		if s.ts.Before(lo) {
			lo = s.ts
		}
		if s.ts.After(hi) {
			hi = s.ts
		}
	}
	if err := a.addStepGuards(ctx, steps, lo.Add(-time.Minute), hi.Add(guardRecordLag)); err != nil {
		return nil, false, err
	}
	ans.Steps = steps
	return ans, true, nil
}

// guardRecordLag is how long after a call its guard's records are read for (they are written a few seconds after it).
const guardRecordLag = 5 * time.Minute

// addStepGuards reads the guard's records of the steps, joined by the call ID (the same reading and the same rule as the Audit
// page: a record without the caller's email is never tied to a person). A step without a call ID (a model call) has none.
func (a *Audit) addStepGuards(ctx context.Context, steps []SessionStep, from, to time.Time) error {
	calls := make([]Call, len(steps))
	for i := range steps {
		calls[i] = Call{CallID: steps[i].CallID, Email: steps[i].Email}
	}
	if err := a.addCompression(ctx, "", from, to, calls); err != nil {
		return err
	}
	if err := a.addInjection(ctx, "", from, to, calls); err != nil {
		return err
	}
	if err := a.addMasking(ctx, "", from, to, calls); err != nil {
		return err
	}
	if err := a.addWithheld(ctx, "", from, to, calls); err != nil {
		return err
	}
	for i, c := range calls {
		if c.Compression != nil || c.Injection != nil || c.Masking != nil || c.Withheld != nil {
			steps[i].Guard = &StepGuard{Masking: c.Masking, Withheld: c.Withheld, Injection: c.Injection, Compression: c.Compression}
		}
	}
	return nil
}
