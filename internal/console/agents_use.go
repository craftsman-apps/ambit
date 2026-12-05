package console

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/craftsman-apps/ambit/internal/identity"
)

// GET /api/usage/agents (#407): when each agent was last used, which tools it used in the last 30 days, and how many of its
// tool calls policy refused in the same days. EXPERIMENTAL
// with the agent API (docs/agents.md). The Agents page reads it; the answer is for the caller's own agents, for one agent
// the caller may see (?agent=<name>), or, for admins, every agent (?all=true). It reads the gateway's call records (last
// use, the time of the newest call with the agent's name) and the daily usage summary (the tools, counted per day), so
// the console has no second copy of either.

const (
	agentUseDays  = 30 // the period of the tool counts, in whole UTC days with today
	agentUseTools = 10 // tools named for each agent; the rest is counted in toolsMore
)

type agentToolUse struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Calls  uint64 `json:"calls"`
}

type agentUse struct {
	Name      string         `json:"name"`
	LastUsed  *time.Time     `json:"lastUsed"` // null: the agent has no call in the records
	Calls     uint64         `json:"calls"`    // accepted tool calls in the period
	Refused   uint64         `json:"refused"`  // tool calls with the agent's name that policy refused in the period (not a call with a key that was already deleted)
	Tools     []agentToolUse `json:"tools"`    // the most used first
	ToolsMore int            `json:"toolsMore"`
}

// shapeAgentUse puts the reads together, one entry for each name (in the order given). tools must be sorted by calls,
// the most used first, and hold only tools with an accepted call.
func shapeAgentUse(names []string, last map[string]time.Time, tools map[string][]agentToolUse, refused map[string]uint64) []agentUse {
	out := make([]agentUse, 0, len(names))
	for _, n := range names {
		u := agentUse{Name: n, Tools: []agentToolUse{}, Refused: refused[n]}
		if t, ok := last[n]; ok {
			u.LastUsed = &t
		}
		all := tools[n]
		for _, t := range all {
			u.Calls += t.Calls
		}
		if len(all) > agentUseTools {
			u.ToolsMore = len(all) - agentUseTools
			all = all[:agentUseTools]
		}
		u.Tools = append(u.Tools, all...)
		out = append(out, u)
	}
	return out
}

const agentLastUsedSQL = `SELECT LogAttributes['ambit.agent'], max(Timestamp) FROM otel_logs
WHERE Timestamp >= {from:DateTime64(9)} AND LogAttributes['ambit.kind'] = ''
  AND has({names:Array(String)}, LogAttributes['ambit.agent'])
GROUP BY LogAttributes['ambit.agent']`

// One read for both counts, of the tool calls (kind mcp: the method is tools/call; the protocol messages around a call are not). A
// refusal that came before the gateway had a tool name (a source range, say) is a row with an empty tool: it counts as refused.
// Accepted: the gateway served the call (allowed, or served in audit-only mode). Refused: the same class
// as the Audit filter outcome=refused (a policy refusal: 401, 403, a budget's 429, a tool refusal). A call that failed for another
// reason is neither.
const agentToolsSQL = `SELECT agent, server, tool, sumIf(calls, outcome IN ('ok', 'would-refuse', 'other')) AS n, sumIf(calls, outcome = 'refused') AS refused
FROM ` + callsTable + `
WHERE day >= {dfrom:Date} AND day <= {dto:Date} AND has({names:Array(String)}, agent) AND kind = 'mcp'
GROUP BY agent, server, tool
ORDER BY agent, n DESC, server, tool`

// AgentUse reads both for the named agents. since bounds the scan of the call records (the oldest agent's creation).
// countedSince is the first day the usage summary table counts (it has no backfill), or empty when the table does not exist
// yet: the tools are then unknown, not empty. A call counts as used when the gateway served it: allowed, or served in
// audit-only mode (would-refuse, other).
func (a *Audit) AgentUse(ctx context.Context, names []string, since time.Time, now time.Time) (use []agentUse, countedSince string, err error) {
	last := map[string]time.Time{}
	tools := map[string][]agentToolUse{}
	refused := map[string]uint64{}
	if len(names) > 0 {
		rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"names": arrayLiteral(names),
			"from": since.UTC().Format("2006-01-02 15:04:05.000000000")})), agentLastUsedSQL)
		if err != nil {
			return nil, "", err
		}
		for rows.Next() {
			var n string
			var t time.Time
			if err := rows.Scan(&n, &t); err != nil {
				rows.Close()
				return nil, "", err
			}
			last[n] = t
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, "", err
		}
	}
	if countedSince, err = a.countedSinceDay(ctx); err != nil {
		return nil, "", err
	}
	if countedSince != "" && len(names) > 0 {
		to := usageDay(now)
		rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"names": arrayLiteral(names),
			"dfrom": to.AddDate(0, 0, 1-agentUseDays).Format("2006-01-02"), "dto": to.Format("2006-01-02")})), agentToolsSQL)
		if err != nil {
			return nil, "", err
		}
		defer rows.Close()
		for rows.Next() {
			var n string
			var t agentToolUse
			var r uint64
			if err := rows.Scan(&n, &t.Server, &t.Tool, &t.Calls, &r); err != nil {
				return nil, "", err
			}
			refused[n] += r
			if t.Calls > 0 && t.Tool != "" { // a tool that was only refused (or refused before it had a name) is counted in refused, not named as used
				tools[n] = append(tools[n], t)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, "", err
		}
	}
	return shapeAgentUse(names, last, tools, refused), countedSince, nil
}

// countedSinceDay: the summary table is created after the collector has created otel_logs (usage_store.go). "" with no error:
// it does not exist yet. A ClickHouse failure is an error, not "the table is missing".
func (a *Audit) countedSinceDay(ctx context.Context) (string, error) {
	cov, err := a.summaryCover(ctx, callsTable, callsView)
	var missing summaryMissing
	if errors.As(err, &missing) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return cov.Since.Format("2006-01-02"), nil
}

// agentUseAnswer serves GET /api/usage/agents.
func (c *Catalog) agentUseAnswer(w http.ResponseWriter, r *http.Request, s Session) {
	q := r.URL.Query()
	var as []Agent
	var err error
	switch {
	case q.Get("agent") != "":
		var a Agent
		if a, err = c.Keys.GetAgent(r.Context(), q.Get("agent")); err == nil {
			if actor, _ := identity.CanonicalEmail(s.Email); s.Role != RoleAdmin && a.Owner != actor {
				err = ErrNoAgent // other people's agents are not confirmed
			}
			as = []Agent{a}
		}
	case q.Get("all") == "true":
		if s.Role != RoleAdmin {
			writeErr(w, http.StatusForbidden, "only admins can read the use of every agent")
			return
		}
		as, err = c.Keys.AllAgents(r.Context())
	default:
		as, err = c.Keys.AgentsOf(r.Context(), s.Email)
	}
	if err != nil {
		keyErr(w, err)
		return
	}
	if c.Audit == nil { // no audit trail: nothing is known about the use
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "summary": false, "countedSince": "", "days": agentUseDays, "agents": []agentUse{}})
		return
	}
	names := make([]string, len(as))
	oldest := time.Now()
	for i, a := range as {
		names[i] = a.Name
		if a.Created.Before(oldest) {
			oldest = a.Created
		}
	}
	sort.Strings(names)
	use, since, err := c.Audit.AgentUse(r.Context(), names, oldest, time.Now())
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "summary": since != "", "countedSince": since, "days": agentUseDays, "agents": use})
}
