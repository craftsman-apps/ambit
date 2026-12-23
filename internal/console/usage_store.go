package console

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/auditsql"
)

// ambit_calls_daily_v3 is the summary behind the Usage page (#494). One row for each UTC day, kind and combination of
// the columns below; a SummingMergeTree adds the numbers of rows with the same key, so every read sums.
//
// Unlike the three summaries of savings_store.go, THIS TABLE HOLDS PERSONAL DATA: each person's email and token subject,
// and the ID of the key they used. It follows the raw records' retention (evidence.retention, default one year), not
// evidence.summaryRetention. docs/compliance.md and docs/offboarding.md say so, with the statement that deletes one person's rows.
//
// The columns are fixed on purpose: a summary cannot get history later, so a new column means a new table that starts empty
// (v3 added platform_declared for the Usage filter of that name, #523; v2 was never released and is dropped, see retireCallsV2).
// There is no backfill (a copy from otel_logs cannot be exact, see savings_store.go).
//
// The population is the one of the Audit page with "protocol messages" left out: every gateway record (ambit.kind is empty)
// whose MCP method is empty or tools/call. That is what makes Usage and Audit give the same counts for the same filter.
//
//	kind     mcp (tools/call), llm (a request of the model route), other (a model-list call, or a request that is neither)
//	outcome  ok (Audit's "allowed"), refused, failed, would-refuse or other (a served call of audit-only mode that is
//	         neither allowed nor would-refuse: other-model, mark-missing, no-mark): the classes of the Audit filter
//	groups   the record's jwt.groups text as it is, one row for each call (the page splits it when it reads)
//	subject  jwt.sub; with email it finds the refusals the gateway logged without an email (see usageWhere)
const (
	callsTable   = "ambit_calls_daily_v3"
	callsTableV2 = "ambit_calls_daily_v2"
	callsView    = callsTable + "_mv"
)

// callDurationSQL reads the gateway's duration ("123ms") as whole milliseconds; 0 when it is absent.
const callDurationSQL = `toUInt64OrZero(extract(LogAttributes['duration'], '^[0-9]+'))`

// callRowsSQL selects the records that are a call, as Usage and Sessions count them: a gateway record (not a guard's), and a
// model request or a tool call (not a protocol message). A request that the gateway refused for its MCP version or for asking
// for an event stream is a normal step of a client, not a call: Audit and the evidence export keep it with its reason.
const callRowsSQL = `LogAttributes['ambit.kind'] = '' AND LogAttributes['mcp.method.name'] IN ('', 'tools/call')
  AND LogAttributes['ambit.refusal'] NOT IN ('mcp-version', 'event-stream')`

// callKindSQL is the kind of a call row (also the kind of a step, steps_store.go); it needs c_method and c_call_model.
const callKindSQL = `multiIf(c_method = 'tools/call', 'mcp',
               LogAttributes['url.path'] = '/v1/models', 'other',
               LogAttributes['protocol'] = 'llm' OR c_call_model != '' OR endsWith(LogAttributes['route'], 'llm'), 'llm',
               'other')`

// callOutcomeSQL is the outcome of a call row, from the same definitions as the Audit outcome filter (also used for steps).
const callOutcomeSQL = `multiIf(` + refusedSQL + `, 'refused', ` + failedSQL + `, 'failed', ` + allowedSQL + `, 'ok', c_outcome = 'would-refuse', 'would-refuse', 'other')`

// cacheWriteSQL is the cache-write tokens of the records of a row.
const cacheWriteSQL = `sumIf(greatest(0, least(toInt64OrZero(LogAttributes['gen_ai.usage.cache_creation.input_tokens']), toInt64OrZero(LogAttributes['gen_ai.usage.input_tokens']) - greatest(0, toInt64OrZero(LogAttributes['gen_ai.usage.cache_read.input_tokens'])))), NOT ` + unknownCountsSQL + `)`

// unknownCountsSQL is true for a model call whose token counts are not known: the gateway marked it (a streamed answer
// without both counts and a finish reason, evidence/collector.yaml), or a successful call of a model API has neither count.
const unknownCountsSQL = `(LogAttributes['ambit.counts_unknown'] = 'true' OR (` + auditsql.Status + ` = '200' AND LogAttributes['error'] = ''
       AND LogAttributes['url.path'] IN ('/v1/chat/completions', '/v1/messages', '/v1/responses', '/v1/embeddings')
       AND LogAttributes['gen_ai.usage.input_tokens'] = '' AND LogAttributes['gen_ai.usage.output_tokens'] = ''))`

// callsSelect is the SELECT of the view; where narrows the records (the view has none; the query-cost check adds a time range).
func callsSelect(where string) string {
	return auditsql.With(`{classify},
     ` + callDurationSQL + ` AS c_dur,
     ` + callModelSQL + ` AS c_call_model
SELECT toDate(Timestamp, 'UTC') AS day,
       ` + callKindSQL + ` AS kind,
       LogAttributes['jwt.email'] AS email,
       LogAttributes['jwt.sub'] AS subject,
       LogAttributes['jwt.groups'] AS groups,
       LogAttributes['ambit.identity'] AS identity,
       LogAttributes['ambit.key_id'] AS key_id,
       LogAttributes['ambit.agent'] AS agent,
       LogAttributes['ambit.ingress'] AS ingress,
       LogAttributes['ambit.platform_declared'] AS platform_declared,
       c_call_model AS model,
       if(LogAttributes['ambit.router'] = c_call_model, '', LogAttributes['ambit.router']) AS router,
       LogAttributes['mcp.target'] AS server,
       LogAttributes['gen_ai.tool.name'] AS tool,
       -- The classes of the Audit outcome filter (audit.go), from the same definitions.
       ` + callOutcomeSQL + ` AS outcome,
       count() AS calls,
       countIf(c_outcome = 'would-refuse') AS would_refuse,
       -- A call whose counts are not known adds no tokens: an Anthropic stream that ended early has only its first counts.
       sumIf(toInt64OrZero(LogAttributes['gen_ai.usage.input_tokens']), NOT ` + unknownCountsSQL + `) AS input_tokens,
       sumIf(toInt64OrZero(LogAttributes['gen_ai.usage.output_tokens']), NOT ` + unknownCountsSQL + `) AS output_tokens,
       -- agentgateway v1.7.0 writes this built-in attribute for every LLM record that has cache reads (telemetry/log.rs).
       -- Cached tokens are part of the input tokens: a record that says more is cut to its input count, so no sum of rows can
       -- cost less than the records say (#523).
       sumIf(greatest(0, least(toInt64OrZero(LogAttributes['gen_ai.usage.cache_read.input_tokens']), toInt64OrZero(LogAttributes['gen_ai.usage.input_tokens']))), NOT ` + unknownCountsSQL + `) AS cached_input_tokens,
       -- Written to the cache: the built-in attribute of the same kind, cut to what the reads leave of the input tokens.
       ` + cacheWriteSQL + ` AS cache_write_input_tokens,
       countIf` + unknownCountsSQL + ` AS unknown_calls,
       sum(c_dur) AS duration_ms,
       countIf(c_dur <= 100) AS lat_le_100,
       countIf(c_dur <= 500) AS lat_le_500,
       countIf(c_dur <= 2000) AS lat_le_2000,
       countIf(c_dur <= 10000) AS lat_le_10000
FROM otel_logs
WHERE ` + callRowsSQL + where + `
GROUP BY day, kind, email, subject, groups, identity, key_id, agent, ingress, platform_declared, model, router, server, tool, outcome`)
}

// callsDDL are the statements that create ambit_calls_daily_v3 and its view; {days} is the retention in whole days.
func callsDDL(days int) []string {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS ` + callsTable + ` (
  day Date, kind LowCardinality(String), email String, subject String, groups String, identity LowCardinality(String), key_id String,
  agent LowCardinality(String), ingress LowCardinality(String), platform_declared LowCardinality(String), model LowCardinality(String), router LowCardinality(String),
  server LowCardinality(String), tool String, outcome LowCardinality(String),
  calls UInt64, would_refuse UInt64, input_tokens Int64, output_tokens Int64, cached_input_tokens Int64, cache_write_input_tokens Int64, unknown_calls UInt64,
  duration_ms UInt64, lat_le_100 UInt64, lat_le_500 UInt64, lat_le_2000 UInt64, lat_le_10000 UInt64
) ENGINE = SummingMergeTree
ORDER BY (day, kind, model, server, tool, outcome, email, subject, key_id, agent, ingress, platform_declared, identity, router, groups)
TTL day + INTERVAL {days} DAY`,
		// A table of an older console: the columns come first, then the view that writes them (the CREATE below, or ensureCallsView).
		`ALTER TABLE ` + callsTable + ` ADD COLUMN IF NOT EXISTS cache_write_input_tokens Int64, ADD COLUMN IF NOT EXISTS unknown_calls UInt64`,
		`CREATE MATERIALIZED VIEW IF NOT EXISTS ` + callsView + ` TO ` + callsTable + ` ` + viewSecurity + ` AS
` + callsSelect("") + ` COMMENT '` + callsViewRevision() + `'`,
	}
	for i := range stmts {
		stmts[i] = strings.ReplaceAll(stmts[i], "{days}", fmt.Sprint(days))
	}
	return stmts
}

// callsViewRevision is a short hash of the view's SELECT, kept as the view's comment. The view stores the outcome of a call
// when its record arrives, so a change of the refused, failed or allowed rules changes the view; CREATE ... IF NOT EXISTS
// would leave the old SELECT in place on a cluster that has the view (#565, found in the review of the guard records).
func callsViewRevision() string {
	h := sha256.Sum256([]byte(callsSelect("")))
	return hex.EncodeToString(h[:8])
}

// ensureCallsView replaces the SELECT of the view when the revision in its comment is not the console's. Rows that are in the
// table keep the outcome they were counted with; new rows follow the new rules. ALTER ... MODIFY QUERY is one step, so no
// record is missed, and it changes the view only when the revision differs (the creation day of the view is "counted since").
// A database object without QueryRowContext (the fake of a unit test) is not checked.
func ensureCallsView(ctx context.Context, db execer) error {
	r, ok := db.(interface {
		QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	})
	if !ok {
		return nil
	}
	var have string
	if err := r.QueryRowContext(ctx, `SELECT comment FROM system.tables WHERE database = currentDatabase() AND name = '`+callsView+`'`).Scan(&have); err != nil {
		return fmt.Errorf("read the revision of %s: %w", callsView, err)
	}
	want := callsViewRevision()
	if have == want {
		return nil
	}
	slog.Info("replacing the SELECT of the usage summary view", "view", callsView, "from", have, "to", want)
	for _, q := range []string{"ALTER TABLE " + callsView + " MODIFY QUERY " + callsSelect(""), "ALTER TABLE " + callsView + " MODIFY COMMENT '" + want + "'"} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(q, "\n", 2)[0], err)
		}
	}
	return nil
}

// retireCallsV2 drops the table and view of the first layout, if the database has them. Version 2 was only in unreleased
// builds; its rows are a count of records that are still in otel_logs, and the view would keep writing them. The table
// holds personal data (see the top of this file), so a failure to drop it is an error: the console says so and the
// operator drops it by hand. A database without the table is not asked to drop anything (the DROP right may be missing),
// and a database object without QueryRowContext (the fake of a unit test) is not checked.
func retireCallsV2(ctx context.Context, db execer) error {
	r, ok := db.(interface {
		QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	})
	if !ok {
		return nil
	}
	var n uint64
	if err := r.QueryRowContext(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name IN ('`+callsTableV2+`', '`+callsTableV2+`_mv')`).Scan(&n); err != nil {
		return fmt.Errorf("look for the old usage summary %s: %w", callsTableV2, err)
	}
	if n == 0 {
		return nil
	}
	for _, q := range []string{"DROP VIEW IF EXISTS " + callsTableV2 + "_mv", "DROP TABLE IF EXISTS " + callsTableV2} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s (the old usage summary holds personal data: drop %s and %s_mv by hand): %w", q, callsTableV2, callsTableV2, err)
		}
	}
	return nil
}

func callsTTL(days int) string {
	return fmt.Sprintf("ALTER TABLE %s MODIFY TTL day + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0", callsTable, days)
}

// RetentionDays converts a Helm duration of evidence.retention into whole days, rounded up, at least one: the table must
// not expire its rows the day they are written, and a short raw retention must not stop the console from starting.
func RetentionDays(s string) (int, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("evidence.retention %q: %w", s, err)
	}
	days := int(d / (24 * time.Hour))
	if d%(24*time.Hour) != 0 || days < 1 {
		days++
	}
	return days, nil
}

// UsageFilter narrows the Usage summary. The names are the Audit parameters (audit.md#api); Group is new. An empty field
// does not filter. Outcome is allowed, refused, failed or would-refuse; Key is a key ID, never a key.
type UsageFilter struct {
	Group, Email, Model, Server, Tool, Outcome, Key, Agent, Ingress string
	// Identity is how the caller was identified, as the Audit parameter spells it ("key", "service-account" or "jwt");
	// Platform is the declared platform of the agent. Both are as in Audit (#523).
	Identity, Platform string
}

// outcomeColumn maps the Audit outcome names to the values of the outcome column.
var outcomeColumn = map[string]string{"": "", "allowed": "ok", "refused": "refused", "failed": "failed", "would-refuse": "would-refuse"}

// groupsSQL is the group list of a row: the groups of the record, or "(no group)" when it has none.
const groupsSQL = `if(empty(JSONExtract(groups, 'Array(String)')), ['(no group)'], JSONExtract(groups, 'Array(String)'))`

// usageWhere is the filter of every read of the table. It follows the Audit filter (callsWhere in audit.go) one to one, so
// the two pages count the same calls: the model filter also matches the router the client asked for, and the email filter
// also matches a refusal that was logged with the token's subject but without the email.
const usageWhere = `WHERE day >= {dfrom:Date} AND day <= {dto:Date}
  AND ({email:String} = '' OR email = {email:String} OR (email = '' AND has({subs:Array(String)}, subject)))
  AND ({agent:String} = '' OR agent = {agent:String})
  AND ({platform:String} = '' OR platform_declared = {platform:String})
  AND ({identity:String} = '' OR identity = {identity:String})
  AND ({ingress:String} = '' OR ingress = {ingress:String} OR ({ingress:String} = 'private' AND ingress = '')) -- empty is private, as in Audit
  AND ({model:String} = '' OR model = {model:String} OR router = {model:String})
  AND ({server:String} = '' OR server = {server:String})
  AND ({tool:String} = '' OR tool = {tool:String})
  AND ({key:String} = '' OR key_id = {key:String})
  AND ({outcome:String} = '' OR outcome = {outcome:String})
  AND ({group:String} = '' OR has(` + groupsSQL + `, {group:String}))`

func (f UsageFilter) params(subs []string, from, to time.Time) clickhouse.Parameters {
	return clickhouse.Parameters{"email": chString(f.Email), "subs": arrayLiteral(subs), "agent": f.Agent, "ingress": f.Ingress, "platform": f.Platform, "identity": identities[f.Identity],
		"model": chString(f.Model), "server": chString(f.Server), "tool": chString(f.Tool), "key": f.Key,
		"outcome": outcomeColumn[f.Outcome], "group": chString(f.Group),
		"dfrom": from.UTC().Format("2006-01-02"), "dto": to.UTC().Format("2006-01-02")}
}

// usageSubjectsSQL reads the token subjects seen with an email, from the summary (the email filter's second branch).
const usageSubjectsSQL = `SELECT DISTINCT subject FROM ` + callsTable + ` WHERE email = {email:String} AND subject != '' LIMIT 100`

func (a *Audit) usageSubjects(ctx context.Context, email string) ([]string, error) {
	var subs []string
	if email == "" {
		return subs, nil
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email)})), usageSubjectsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// callRow is the sum of the table's rows for one day, kind, model and outcome.
type callRow struct {
	Day, Kind, Model, Outcome string
	Calls, WouldRefuse        uint64
	In, Out, Cached           int64
	CacheWrite                int64
	DurationMs, Unknown       uint64
}

const usageRowsSQL = `SELECT toString(day), kind, model, outcome, sum(calls), sum(would_refuse), sum(input_tokens), sum(output_tokens),
       sum(cached_input_tokens), sum(cache_write_input_tokens), sum(duration_ms), sum(unknown_calls)
FROM ` + callsTable + `
` + usageWhere + `
GROUP BY day, kind, model, outcome`

// UsageRows reads the summary for the UTC days from..to (inclusive), narrowed by the filter.
func (a *Audit) UsageRows(ctx context.Context, from, to time.Time, f UsageFilter) ([]callRow, error) {
	subs, err := a.usageSubjects(ctx, f.Email)
	if err != nil {
		return nil, err
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(f.params(subs, from, to))), usageRowsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []callRow
	for rows.Next() {
		var r callRow
		if err := rows.Scan(&r.Day, &r.Kind, &r.Model, &r.Outcome, &r.Calls, &r.WouldRefuse, &r.In, &r.Out, &r.Cached, &r.CacheWrite, &r.DurationMs, &r.Unknown); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// The dimensions of GET /api/usage/breakdown: the SQL of the name, of a second name (the server of a tool), the rows
// to keep, and whether the table must be read through an ARRAY JOIN.
type usageDim struct {
	name, name2 string
	keep        string // a condition; empty keeps all rows
	join        string
}

var usageDims = map[string]usageDim{
	"model":   {name: "model", name2: "''", keep: "model != ''"},
	"person":  {name: personSQL, name2: "''"},
	"group":   {name: "dim", name2: "''", join: "ARRAY JOIN arrayDistinct(" + groupsSQL + ") AS dim" /* a group listed twice counts once, as has() does */, keep: "({group:String} = '' OR dim = {group:String})"},
	"key":     {name: "key_id", name2: "''", keep: "key_id != ''"},
	"agent":   {name: "agent", name2: "''", keep: "agent != ''"},
	"ingress": {name: "if(ingress = '', 'private', ingress)", name2: "''"}, // the private path logs no entrance: one "private" row, as ingress=private counts both
	"server":  {name: "server", name2: "''", keep: "server != ''"},
	"tool":    {name: "tool", name2: "server", keep: "tool != ''"},
}

// usageDimRow is the sum of the rows with one name for one model and outcome.
type usageDimRow struct {
	Name, Name2, Model, Outcome string
	Calls, WouldRefuse          uint64
	In, Out, Cached             int64
	CacheWrite                  int64
	DurationMs, Unknown         uint64
}

// UsageDimRows reads the summary grouped by one dimension (and by model and outcome, so cost and the counts can be made).
func (a *Audit) UsageDimRows(ctx context.Context, by string, from, to time.Time, f UsageFilter) ([]usageDimRow, error) {
	d, ok := usageDims[by]
	if !ok {
		return nil, fmt.Errorf("unknown dimension %q", by)
	}
	subs, err := a.usageSubjects(ctx, f.Email)
	if err != nil {
		return nil, err
	}
	keep := ""
	if d.keep != "" {
		keep = "\n  AND " + d.keep
	}
	q := `SELECT ` + d.name + ` AS n, ` + d.name2 + ` AS n2, model, outcome, sum(calls), sum(would_refuse), sum(input_tokens), sum(output_tokens),
       sum(cached_input_tokens), sum(cache_write_input_tokens), sum(duration_ms), sum(unknown_calls)
FROM ` + callsTable + ` ` + d.join + `
` + usageWhere + keep + `
GROUP BY n, n2, model, outcome`
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(f.params(subs, from, to))), q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usageDimRow
	for rows.Next() {
		var r usageDimRow
		if err := rows.Scan(&r.Name, &r.Name2, &r.Model, &r.Outcome, &r.Calls, &r.WouldRefuse, &r.In, &r.Out, &r.Cached, &r.CacheWrite, &r.DurationMs, &r.Unknown); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UsageFigures are the sums the page shows: tiles, chart points and table rows all have this shape.
type UsageFigures struct {
	Requests          uint64 `json:"requests"`
	Refused           uint64 `json:"refused"` // the same classes as the Audit filter outcome=
	Failed            uint64 `json:"failed"`
	WouldRefuse       uint64 `json:"wouldRefuse"`
	InputTokens       int64  `json:"inputTokens"`
	OutputTokens      int64  `json:"outputTokens"`
	CachedInputTokens int64  `json:"cachedInputTokens"` // part of the input tokens, when the provider reports it; 0 until then
	DurationMs        uint64 `json:"durationMs"`        // sum of the requests' times; the average is durationMs / requests
	// CallsWithoutCounts are the model calls whose token counts are not known. Their tokens and cost are missing from the
	// figures (a spending limit charges an estimate for a streamed one).
	CallsWithoutCounts uint64 `json:"callsWithoutCounts"`
	// UnpricedTokens are the tokens of models without a price (they are counted, never priced as $0). Cost is in US dollars
	// at the current Model prices, with cache reads and writes at their prices when the Model has them; nil when no priced model was used.
	UnpricedTokens int64    `json:"unpricedTokens"`
	Cost           *float64 `json:"cost,omitempty"`
}

// tokenCost is the cost in US dollars of in input tokens (cached of them served from the provider's cache, written of them
// written to it) and out output tokens, as in the Budget's formula (controller.costCEL). Without a cache price those tokens
// are at the input price. Both are parts of the input tokens: the view cuts each record's counts, and this cuts the sum of a
// row again (a row from an older view), so no amount is negative.
func tokenCost(p v1.ModelPrice, in, out, cached, written int64) float64 {
	pin, _ := strconv.ParseFloat(p.InputPerMillionTokens, 64)
	pout, _ := strconv.ParseFloat(p.OutputPerMillionTokens, 64)
	pread, pwrite := pin, pin
	if p.CachedInputPerMillionTokens != "" {
		pread, _ = strconv.ParseFloat(p.CachedInputPerMillionTokens, 64)
	}
	if p.CacheWriteInputPerMillionTokens != "" {
		pwrite, _ = strconv.ParseFloat(p.CacheWriteInputPerMillionTokens, 64)
	}
	cached = max(0, min(cached, in))
	written = max(0, min(written, in-cached))
	return (float64(in-cached-written)*pin + float64(cached)*pread + float64(written)*pwrite + float64(out)*pout) / 1e6
}

// add counts one summed row; the cost uses the price of the row's model.
func (u *UsageFigures) add(model, outcome string, calls, wouldRefuse uint64, in, out, cached, written int64, durMs, unknown uint64, prices map[string]v1.ModelPrice) (unpriced bool) {
	u.Requests += calls
	u.WouldRefuse += wouldRefuse
	switch outcome {
	case "refused":
		u.Refused += calls
	case "failed":
		u.Failed += calls
	}
	u.InputTokens += in
	u.OutputTokens += out
	u.CachedInputTokens += cached
	u.DurationMs += durMs
	u.CallsWithoutCounts += unknown
	if model == "" || in+out == 0 {
		return false
	}
	p, ok := prices[model]
	if !ok {
		u.UnpricedTokens += in + out
		return true
	}
	if u.Cost == nil {
		u.Cost = new(float64)
	}
	*u.Cost += tokenCost(p, in, out, cached, written)
	return false
}

// UsageDay is one chart point: a day and the kind of call (llm, mcp or other).
type UsageDay struct {
	Day  string `json:"day"`
	Kind string `json:"kind"`
	UsageFigures
}

// UsageModelDay is one day of one model (LLM requests only), for the chart stacked by model.
type UsageModelDay struct {
	Day   string `json:"day"`
	Model string `json:"model"`
	UsageFigures
}

// UsageResult is the answer of the summary for one period.
type UsageResult struct {
	Totals         UsageFigures    `json:"totals"`
	Daily          []UsageDay      `json:"daily"`
	Models         []UsageModelDay `json:"models"`
	UnpricedModels []string        `json:"unpricedModels"`
}

// aggregateUsageRows totals the summed rows of the days from..to (both inclusive, "YYYY-MM-DD" text compares as dates).
func aggregateUsageRows(rows []callRow, from, to string, prices map[string]v1.ModelPrice) UsageResult {
	res := UsageResult{Daily: []UsageDay{}, Models: []UsageModelDay{}, UnpricedModels: []string{}}
	days, models := map[[2]string]*UsageDay{}, map[[2]string]*UsageModelDay{}
	for _, r := range rows {
		if r.Day < from || r.Day > to {
			continue
		}
		un := res.Totals.add(r.Model, r.Outcome, r.Calls, r.WouldRefuse, r.In, r.Out, r.Cached, r.CacheWrite, r.DurationMs, r.Unknown, prices)
		if un && !slices.Contains(res.UnpricedModels, r.Model) {
			res.UnpricedModels = append(res.UnpricedModels, r.Model)
		}
		d := days[[2]string{r.Day, r.Kind}]
		if d == nil {
			d = &UsageDay{Day: r.Day, Kind: r.Kind}
			days[[2]string{r.Day, r.Kind}] = d
		}
		d.add(r.Model, r.Outcome, r.Calls, r.WouldRefuse, r.In, r.Out, r.Cached, r.CacheWrite, r.DurationMs, r.Unknown, prices)
		if r.Kind == "llm" && r.Model != "" {
			m := models[[2]string{r.Day, r.Model}]
			if m == nil {
				m = &UsageModelDay{Day: r.Day, Model: r.Model}
				models[[2]string{r.Day, r.Model}] = m
			}
			m.add(r.Model, r.Outcome, r.Calls, r.WouldRefuse, r.In, r.Out, r.Cached, r.CacheWrite, r.DurationMs, r.Unknown, prices)
		}
	}
	for _, d := range days {
		res.Daily = append(res.Daily, *d)
	}
	for _, m := range models {
		res.Models = append(res.Models, *m)
	}
	slices.SortFunc(res.Daily, func(a, b UsageDay) int { return strings.Compare(a.Day+a.Kind, b.Day+b.Kind) })
	slices.SortFunc(res.Models, func(a, b UsageModelDay) int { return strings.Compare(a.Day+"\x00"+a.Model, b.Day+"\x00"+b.Model) })
	slices.Sort(res.UnpricedModels)
	return res
}

// UsageBreakdownRow is one row of a breakdown: a name (a model, a person, a tool with its Server in Server, ...), its
// figures, and Other for the row that sums everything below the top N.
type UsageBreakdownRow struct {
	Name   string `json:"name"`
	Server string `json:"server,omitempty"` // by=tool: the Server of the tool
	Other  bool   `json:"other,omitempty"`
	// Priced is false for a by=model row whose model has no price (its tokens are in UnpricedTokens, never cost 0).
	Priced *bool `json:"priced,omitempty"`
	UsageFigures
}

// aggregateBreakdown sums the rows per name and keeps the top rows by requests, then name; the rest is one "Other" row.
func aggregateBreakdown(rows []usageDimRow, by string, top int, prices map[string]v1.ModelPrice) (out []UsageBreakdownRow, names int) {
	idx := map[[2]string]*UsageBreakdownRow{}
	var all []*UsageBreakdownRow
	for _, r := range rows {
		k := [2]string{r.Name, r.Name2}
		b := idx[k]
		if b == nil {
			b = &UsageBreakdownRow{Name: r.Name, Server: r.Name2}
			idx[k] = b
			all = append(all, b)
		}
		b.add(r.Model, r.Outcome, r.Calls, r.WouldRefuse, r.In, r.Out, r.Cached, r.CacheWrite, r.DurationMs, r.Unknown, prices)
		if by == "model" {
			_, ok := prices[r.Model]
			b.Priced = &ok
		}
	}
	slices.SortFunc(all, func(a, b *UsageBreakdownRow) int {
		if a.Requests != b.Requests {
			return int(int64(b.Requests) - int64(a.Requests))
		}
		return strings.Compare(a.Name+"\x00"+a.Server, b.Name+"\x00"+b.Server)
	})
	out = []UsageBreakdownRow{}
	var other *UsageBreakdownRow
	for i, b := range all {
		if i < top {
			out = append(out, *b)
			continue
		}
		if other == nil {
			other = &UsageBreakdownRow{Name: "Other", Other: true}
		}
		other.Requests += b.Requests
		other.Refused += b.Refused
		other.Failed += b.Failed
		other.WouldRefuse += b.WouldRefuse
		other.InputTokens += b.InputTokens
		other.OutputTokens += b.OutputTokens
		other.CachedInputTokens += b.CachedInputTokens
		other.DurationMs += b.DurationMs
		other.CallsWithoutCounts += b.CallsWithoutCounts
		other.UnpricedTokens += b.UnpricedTokens
		if b.Cost != nil {
			if other.Cost == nil {
				other.Cost = new(float64)
			}
			*other.Cost += *b.Cost
		}
	}
	if other != nil {
		out = append(out, *other)
	}
	return out, len(all)
}
