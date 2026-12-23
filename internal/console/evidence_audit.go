package console

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/craftsman-apps/ambit/internal/capture"
)

// The audit export: every gateway record of a period (calls.csv), their number per UTC day (daily-counts.csv), the
// MCP app requests and decisions (app-requests.csv), the guard's compression records (compression.csv) and its masking and
// withheld records (guard-records.csv) and its injection findings (injection.csv).

// evidenceCallsWhere selects the gateway's records (no ambit.kind: compression records, app events, access snapshots
// and any later kind are other records) of [from, to), of everyone or of one person. A person's records are those
// with their email, and those without an email whose JWT subject was seen with it (refusals logged with the subject
// only; see callsSQL).
const evidenceCallsWhere = `LogAttributes['ambit.kind'] = ''
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String}
       OR (LogAttributes['jwt.email'] = '' AND has({subjects:Array(String)}, LogAttributes['jwt.sub'])))`

// evidenceCallsColumns are the columns writeCalls reads, after {classify}.
const evidenceCallsColumns = `Timestamp, LogAttributes['jwt.email'], LogAttributes['route'], LogAttributes['mcp.method.name'], LogAttributes['mcp.target'],
       LogAttributes['gen_ai.tool.name'],
       if(LogAttributes['gen_ai.request.model'] != '', LogAttributes['gen_ai.request.model'], LogAttributes['agw.ai.original_model']),
       {status}, ` + callErrorSQL + `,
       -- -1: the counts of a model call are not known (writeCalls leaves the two cells empty)
       if(` + unknownCountsSQL + `, -1, toInt64OrZero(LogAttributes['gen_ai.usage.input_tokens'])),
       if(` + unknownCountsSQL + `, -1, toInt64OrZero(LogAttributes['gen_ai.usage.output_tokens'])),
       LogAttributes['ambit.router'], LogAttributes['ambit.route'], LogAttributes['ambit.routeReason'],
       LogAttributes['ambit.key_id'], LogAttributes['ambit.identity'], LogAttributes['jwt.sub'],
       LogAttributes['ambit.accessMode'], c_mark, LogAttributes['ambit.rulesVersion'], c_outcome, LogAttributes['url.path'],
       ` + promptGuardSQL + `,
       if(LogAttributes['ambit.identity'] = 'invalid key', LogAttributes['client.address'], ''), LogAttributes['ambit.call_id'], ` + agentColumns + `,
       LogAttributes['ambit.session.client'], LogAttributes['` + capture.MarkAttr + `'], LogAttributes['ambit.person']`

var evidenceCallsSQL = withClassify(`{classify}
SELECT ` + evidenceCallsColumns + `
FROM otel_logs
WHERE ` + evidenceCallsWhere + `
ORDER BY Timestamp`)

// evidenceCountSQL counts the rows of calls.csv, compression.csv, guard-records.csv, injection.csv and refusals.csv, the files
// that can be large, for the maxRows check.
const evidenceCountSQL = `SELECT count() FROM otel_logs
WHERE (` + evidenceCallsWhere + `)
   OR (` + evidenceCompressionWhere + `)
   OR (` + evidenceGuardRecordsWhere + `)
   OR (` + evidenceInjectionWhere + `)
   OR (` + refusalsWhere + `)`

const evidenceAppSQL = appEventsSelect + `
ORDER BY Timestamp`

// evidenceCompressionSQL reads the guard's compression records (#203) of [from, to), of everyone or of one person, as
// stored: a record delivered twice is two rows. With protection.compressionAudit.caller false they have no email.
const evidenceCompressionSQL = `SELECT Timestamp, LogAttributes['ambit.call_id'], LogAttributes['jwt.email'], LogAttributes['ambit.key_id'],
       LogAttributes['mcp.target'], LogAttributes['gen_ai.tool.name'], LogAttributes['ambit.compress.type'], LogAttributes['ambit.compress.mode'],
       toInt64OrZero(LogAttributes['ambit.compress.part']), toInt64OrZero(LogAttributes['ambit.compress.bytes_in']),
       toInt64OrZero(LogAttributes['ambit.compress.bytes_out']), toInt64OrZero(LogAttributes['ambit.compress.omitted']), LogAttributes['jwt.groups']
FROM otel_logs
WHERE ` + evidenceCompressionWhere + `
ORDER BY Timestamp`

const evidenceCompressionWhere = `LogAttributes['ambit.kind'] = 'compression' AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})`

// evidenceGuardRecordsSQL reads the guard's masking and withheld records (#565, #576) of [from, to), of everyone or of one
// person, as stored: a record delivered twice is two rows. masked_places is filled for a masking record, withheld_reason for a
// withheld one; method is the MCP method of either. Never the masked data or the result.
const evidenceGuardRecordsSQL = `SELECT Timestamp, LogAttributes['ambit.call_id'], LogAttributes['ambit.kind'], LogAttributes['jwt.email'], LogAttributes['ambit.key_id'],
       LogAttributes['mcp.target'], LogAttributes['gen_ai.tool.name'],
       if(LogAttributes['ambit.kind'] = 'masking', LogAttributes['ambit.masking.method'], LogAttributes['ambit.withheld.method']),
       if(LogAttributes['ambit.kind'] = 'masking', LogAttributes['ambit.masking.count'], ''),
       if(LogAttributes['ambit.kind'] = 'withheld', LogAttributes['ambit.withheld.reason'], ''), LogAttributes['jwt.groups']
FROM otel_logs
WHERE ` + evidenceGuardRecordsWhere + `
ORDER BY Timestamp`

const evidenceGuardRecordsWhere = `LogAttributes['ambit.kind'] IN ('masking', 'withheld') AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})`

// evidenceInjectionSQL reads the injection guard's records (#384) of [from, to), of everyone or of one person, as stored: a
// record delivered twice is two rows. They hold the rule name and the action, never the matched text or the result.
const evidenceInjectionSQL = `SELECT Timestamp, LogAttributes['ambit.call_id'], LogAttributes['jwt.email'], LogAttributes['ambit.key_id'],
       LogAttributes['mcp.target'], LogAttributes['gen_ai.tool.name'], LogAttributes['ambit.injection.mode'],
       LogAttributes['ambit.injection.action'], LogAttributes['ambit.injection.rule']
FROM otel_logs
WHERE ` + evidenceInjectionWhere + `
ORDER BY Timestamp`

const evidenceInjectionWhere = `LogAttributes['ambit.kind'] = 'injection' AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})`

var injectionHeader = []string{"time", "call_id", "email", "key_id", "server", "tool", "mode", "action", "rule"}

var guardRecordsHeader = []string{"time", "call_id", "kind", "email", "key_id", "server", "tool", "method", "masked_places", "withheld_reason", "groups"}

var compressionHeader = []string{"time", "call_id", "email", "key_id", "server", "tool", "type", "mode", "part", "bytes_in", "bytes_out",
	"omitted", "groups"}

var callsHeader = []string{"time", "email", "what", "target", "outcome", "status", "error", "input_tokens", "output_tokens", "mark",
	"rules_version", "identity", "key_id", "subject", "route", "method", "server", "tool", "model", "router", "path", "access_mode",
	"client_address", "prompt_guard", "call_id",
	// Agents (experimental in 0.8.x), appended: the columns before them keep their place. agent_owner_at_issue is the
	// owner when the key or token was issued; agent_owner_now is the agent's record today (empty: no record).
	"agent", "agent_mode", "agent_owner_at_issue", "agent_owner_now", "platform_declared", "grant_id", "token_issuer", "ingress",
	// 0.7.0, appended: true for a call made by a console test button.
	"console_test",
	// 0.7.0 (#564), appended: why the gateway refused the call (a code, see docs/compliance.md), which Budget limit refused a
	// 429, the displayed prefix of an invalid key, and the agent whose deleted key it was (from the key history).
	"refusal", "limit", "limit_group", "key_prefix", "key_agent",
	// 0.8.0, appended: session is the hashed session ID of the client (empty: the client sent none); capture_window is the name of the
	// capture window that covered the call (the gateway marked it), empty otherwise. It is not the "captured" of the Sessions pages.
	"session", "capture_window",
	// 0.9.0, appended: person is the random person ID (ambit.person), empty for a call without one or before 0.9.0. It is not
	// the identity provider's account ID.
	"person"}

var appHeader = []string{"time", "action", "actor", "role", "server", "request", "requested_by", "image", "url", "tools", "comment",
	"refused_reason", "pull_request"}

// The Audit page's reading of a call (web/src/routes/audit.tsx: what, target, outcome), so the export and the page
// say the same.
var (
	refusedErr = regexp.MustCompile(`Unknown tool|authorization denied for tool|changed since it was approved|^mcp: mcpGuardrails rejected: |^MCP error ` + guardDeniedCode + `$`)
	rateLimit  = regexp.MustCompile(`(?i)rate limit`)
)

func callWhat(c Call) string {
	switch {
	case c.Method != "" && c.Tool != "":
		return c.Method + " · " + c.Tool
	case c.Method != "":
		return c.Method
	case c.Path == "/v1/models":
		return "Model list"
	case c.Identity == "invalid key":
		return cmp.Or(c.Path, c.Route)
	case c.Model != "" || strings.HasSuffix(c.Route, "llm"):
		return "LLM request"
	}
	return c.Route
}

func callTarget(c Call) string {
	switch {
	case c.Identity == "invalid key":
		return "from " + cmp.Or(c.ClientAddress, "an unknown address")
	case c.Router != "":
		t := c.Router + " → " + c.Model
		if l := cmp.Or(c.Label, c.LabelReason); l != "" {
			t += " (" + l + ")"
		}
		return t
	}
	return cmp.Or(c.Server, c.Model)
}

func callOutcome(c Call) string {
	switch c.PromptGuard {
	case "reject":
		return "Refused by prompt guard"
	case "audit":
		return "Prompt guard would refuse"
	case "mask":
		return "Masked by prompt guard"
	}
	switch c.Outcome {
	case "refused":
		return "Refused"
	case "would-refuse":
		return "Would be refused"
	case "other-model":
		return "Would use another model (unless a later route matched)"
	case "mark-missing":
		return "Mark missing"
	case "no-mark":
		return "Served, no verdict"
	}
	status, _ := strconv.Atoi(c.Status)
	refused := c.Status == "401" || c.Status == "403" || (c.Status == "429" && (rateLimit.MatchString(c.Error) || c.Limit != "")) || refusedErr.MatchString(c.Error) || (c.Refusal != "" && (c.Error != "" || status >= 400))
	switch {
	case refused:
		return "Refused by policy"
	case c.Error != "" || status >= 400:
		return "Failed"
	}
	return "OK"
}

func (c *Catalog) prepareAuditExport(ctx context.Context, q url.Values) (*exportJob, error) {
	if c.Audit == nil {
		return nil, refuse(http.StatusNotFound, "the audit store is off (evidence.enabled: false), so there is no audit log to export")
	}
	from, to, err := exportPeriod(q, c.Evidence.MaxDays)
	if err != nil {
		return nil, err
	}
	email := strings.TrimSpace(q.Get("email"))
	subjects, err := c.subjectsOf(ctx, email)
	if err != nil {
		return nil, err
	}
	params := clickhouse.Parameters{"from": chTime(from), "to": chTime(to), "email": email, "subjects": arrayLiteral(subjects)}
	var n uint64
	if err := c.Audit.DB.QueryRowContext(exportContext(ctx, params), evidenceCountSQL).Scan(&n); err != nil {
		return nil, err
	}
	capEv, err := c.captureEvidence(ctx, from, to, email, params)
	if err != nil {
		return nil, err
	}
	n += uint64(capEv.rows)
	if int64(n) > c.Evidence.MaxRows {
		return nil, refuse(http.StatusRequestEntityTooLarge, "the period has %d records, more than %d (evidence.exports.maxRows): split the period", n, c.Evidence.MaxRows)
	}
	src, err := c.auditSource(ctx)
	if err != nil {
		return nil, err
	}
	inside := src.insideRetention(from)
	first, last := periodName(from, to)
	job := &exportJob{
		export:     "audit",
		parameters: map[string]string{"from": from.Format(time.RFC3339Nano), "to": to.Format(time.RFC3339Nano), "email": email, "subject_count": strconv.Itoa(len(subjects))},
		sources: map[string]any{"auditRetention": src.Retention, "auditRetentionFrom": src.RetentionFrom, "oldestRecordKept": src.Oldest,
			"periodStartsInsideRetention": inside, "accessMode": c.publishedMode(ctx)},
		queries: map[string]string{"calls.csv": evidenceCallsSQL, "daily-counts.csv": "calls.csv rows per UTC day", "app-requests.csv": evidenceAppSQL,
			"compression.csv": evidenceCompressionSQL, "guard-records.csv": evidenceGuardRecordsSQL, "injection.csv": evidenceInjectionSQL, "refusals.csv": evidenceRefusalsSQL,
			"audit-gaps.csv": auditGapsSQL},
		notes:    []string{noteUTC, noteSigned, notePersonal, noteHashes},
		filename: fmt.Sprintf("ambit-audit-%s-%s.zip", first, last),
		period:   first + " to " + last,
	}
	job.notes = append(job.notes,
		"calls.csv holds every gateway record of the period (LogAttributes['ambit.kind'] = ''), refused calls and requests with an invalid key (empty email) included. Other record kinds (compression, MCP app events, access snapshots) are not in it.",
		"rules_version 'unknown': the gateway wrote no rules version on that record (records from before audit-only mode existed, or written while no access-log policy existed).",
		"daily-counts.csv counts the rows of calls.csv per UTC day. A day with 0 records, or with far fewer than the days around it, may be a gap (the collector was down or records were dropped): the export cannot tell a gap from a quiet day.",
		"app-requests.csv holds the MCP app requests, approvals, denials, approvals of changed tools, refused attempts and removals of the period (LogAttributes['ambit.kind'] = 'app-approval').",
		"refusals.csv holds the refused requests that are not gateway calls (LogAttributes['ambit.kind'] = 'refusal'): refused OAuth sign-ins, consents and token requests, console requests refused for a missing sign-in or role, refused CLI device sign-ins, and refused key and agent creations. Each row has the area, a fixed reason, the person when known, and never a key, a token, a password or a typed code. A row with suppressed_before above 0 stands for that many more of the same refusal that were not written because they came too fast.",
		"compression.csv holds the guard's records of the tool results it compressed (LogAttributes['ambit.kind'] = 'compression'): sizes and names, never content, one row per stored record (a record delivered twice is two rows; the same call_id and part). Its call_id is the call_id of the call's row in calls.csv. Calls from before 0.5.0, and records from an older gateway policy, have no call_id. With protection.compressionAudit.caller false the records have no email or key ID.",
		"guard-records.csv holds the guard's masking and withheld records (LogAttributes['ambit.kind'] = 'masking' or 'withheld'): when personal data was masked in a tool result (masked_places: how many places; never the data) and why the guard withheld a result (withheld_reason, a fixed name; never the result). One row per stored record (a record delivered twice is two rows). Its call_id is the call_id of the call's row in calls.csv, when that row is in the period too (a record can have no call_id, or its call can fall on the other side of the period's edge). A record has an email and key_id only when protection.compressionAudit.caller is true.",
		"audit-gaps.csv holds the times that Ambit saw in which audit records can be missing in the period (LogAttributes['ambit.kind'] = 'audit-gap'): from, to, the part of the audit path and the reason. An empty file does not prove that no record is missing: a pod that was deleted while the console was away is not seen.",
		"injection.csv holds the injection guard's findings (LogAttributes['ambit.kind'] = 'injection'): one row per finding (mode, action and the name of the rule that matched; never the matched text or the result). One row per stored record (a record delivered twice is two rows). Its call_id is the call_id of the call's row in calls.csv, when that row is in the period too; the records of resources/read and prompts/get have no call_id (the gateway gives the guard a call ID only for tools/call; issue #386), so they do not join; such a row is kept with an empty call_id. A record has an email and key_id only when protection.compressionAudit.caller is true.")
	job.notes = append(job.notes,
		"calls.csv has two columns at the end that older exports did not have: session (the hashed session ID of the client; empty when the client sent none) and capture_window (the name of the capture window that covered the call, that is, the gateway marked it as in scope; it is the window column of capture-windows.csv; empty otherwise, and for every call of an installation that never used capture). capture_window says the call was in scope of a window, not that its content is still there: the content is deleted when the window's retention ends, and a call whose content was lost is counted on the window's page. It is not the captured of the Sessions API and pages, which means that a session has stored content now. A call before 0.8.0 has neither value.")
	job.notes = append(job.notes, capEv.notes...)
	maps.Copy(job.queries, capEv.queries)
	if email != "" {
		job.notes = append(job.notes, "Limited to "+email+": calls with that jwt.email, and calls without an email whose JWT subject was seen with that email (the manifest records their count as subject_count, not the subjects). app-requests.csv: the events this person did or that concern their request. refusals.csv: the refusals that name this person. compression.csv, guard-records.csv and injection.csv: the records with that email (records without an email are not in them).")
	}
	if !inside {
		oldest := "none (the table is empty)"
		if src.Oldest != nil {
			oldest = src.Oldest.Format(time.RFC3339)
		}
		job.notes = append(job.notes, fmt.Sprintf("The period starts before the oldest record kept (%s; retention %s). Records before it were deleted: their absence does not mean there was no activity.", oldest, src.Retention))
	}

	perDay := map[string]int64{}
	var auditFrom, auditTo time.Time // the first and last record served in audit-only mode
	job.files = []exportFile{
		{name: "calls.csv", header: callsHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return eachDay(from, to, func(dayFrom, dayTo time.Time) error {
				p := maps.Clone(params)
				p["from"], p["to"] = chTime(dayFrom), chTime(dayTo)
				return c.writeCalls(ctx, w, evidenceCallsSQL, p, func(k Call) {
					perDay[k.Time.UTC().Format("2006-01-02")]++
					if k.AccessMode == "audit" {
						if auditFrom.IsZero() {
							auditFrom = k.Time
						}
						auditTo = k.Time
					}
				})
			})
		}},
		{name: "daily-counts.csv", header: []string{"day", "records"}, rows: func(_ context.Context, w *csvWriter) error {
			return eachDay(from, to, func(d, _ time.Time) error {
				w.rows++ // not counted against maxRows: one row per day
				day := d.Format("2006-01-02")
				return w.line([]any{day, perDay[day]})
			})
		}},
		{name: "app-requests.csv", header: appHeader, rows: func(ctx context.Context, w *csvWriter) error {
			rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), evidenceAppSQL)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				e, err := scanAppEvent(rows)
				if err != nil {
					return err
				}
				if err := w.Row(csvTime(e.Time), e.Action, e.Actor, e.Role, e.Server, e.Request, e.RequestedBy, e.Image, e.URL,
					strings.Join(e.Tools, ", "), e.Comment, e.Reason, e.PullRequest); err != nil {
					return err
				}
			}
			return rows.Err()
		}},
		{name: "compression.csv", header: compressionHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return eachDay(from, to, func(dayFrom, dayTo time.Time) error {
				p := maps.Clone(params)
				p["from"], p["to"] = chTime(dayFrom), chTime(dayTo)
				return c.writeCompression(ctx, w, p)
			})
		}},
		{name: "guard-records.csv", header: guardRecordsHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return eachDay(from, to, func(dayFrom, dayTo time.Time) error {
				p := maps.Clone(params)
				p["from"], p["to"] = chTime(dayFrom), chTime(dayTo)
				return c.writeGuardRecords(ctx, w, p)
			})
		}},
		{name: "injection.csv", header: injectionHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return eachDay(from, to, func(dayFrom, dayTo time.Time) error {
				p := maps.Clone(params)
				p["from"], p["to"] = chTime(dayFrom), chTime(dayTo)
				return c.writeInjection(ctx, w, p)
			})
		}},
		{name: "audit-gaps.csv", header: auditGapsHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return c.writeGaps(ctx, w, params)
		}},
		{name: "refusals.csv", header: refusalsHeader, rows: func(ctx context.Context, w *csvWriter) error {
			rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), evidenceRefusalsSQL)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				r, err := scanRefusal(rows)
				if err != nil {
					return err
				}
				if err := w.Row(csvTime(r.Time), r.Area, r.Reason, r.Actor, r.Role, r.Route, r.Status, r.Agent, r.Grant, r.Client, r.Source, r.Suppressed); err != nil {
					return err
				}
			}
			return rows.Err()
		}},
	}
	job.files = append(job.files, capEv.files...)
	job.notes = append(job.notes,
		"calls.csv has a new last column in 0.9.0, person: the random person ID of the call's holder (ambit.person), empty for a call without a person and for calls before 0.9.0. It is not the identity provider's account ID.",
		"calls.csv is read one UTC day at a time with the query in queries (from and to set to each day's bounds inside the period), so ClickHouse sorts one day of records at a time; the rows are the same as one query over the whole period.")
	job.finish = func(j *exportJob) {
		if !auditFrom.IsZero() {
			j.notes = append(j.notes, fmt.Sprintf("Audit-only mode (access.mode: audit) was in force for records from %s to %s: those requests were allowed, and the access rules only marked what they would have refused (columns access_mode and mark).",
				auditFrom.UTC().Format(time.RFC3339), auditTo.UTC().Format(time.RFC3339)))
		}
	}
	return job, nil
}

// eachDay calls fn for each UTC day of [from, to), with the day's bounds cut to the period.
func eachDay(from, to time.Time, fn func(dayFrom, dayTo time.Time) error) error {
	for d := from.UTC().Truncate(24 * time.Hour); d.Before(to); d = d.AddDate(0, 0, 1) {
		f, t := d, d.AddDate(0, 0, 1)
		if f.Before(from) {
			f = from
		}
		if t.After(to) {
			t = to
		}
		if err := fn(f, t); err != nil {
			return err
		}
	}
	return nil
}

// writeCalls writes the gateway records that query (evidenceCallsColumns) selects with params, in time order, and calls
// seen with each; prefix cells come first in each row.
func (c *Catalog) writeCalls(ctx context.Context, w *csvWriter, query string, params clickhouse.Parameters, seen func(Call), prefix ...any) error {
	var ownerNow func(string) string
	if c.Audit != nil {
		ownerNow = c.Audit.agentOwnerNow(ctx)
	}
	keyAgentOf := c.Audit.keyAgentLookup(ctx)
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k Call
		var requested, session, captureWindow string
		if err := rows.Scan(&k.Time, &k.Email, &k.Route, &k.Method, &k.Server, &k.Tool, &k.Model, &k.Status, &k.Error, &k.InputTokens, &k.OutputTokens,
			&requested, &k.Label, &k.LabelReason, &k.KeyID, &k.Identity, &k.Subject, &k.AccessMode, &k.Mark, &k.RulesVersion, &k.Outcome, &k.Path,
			&k.PromptGuard, &k.ClientAddress, &k.CallID,
			&k.Agent, &k.AgentMode, &k.AgentOwnerAtIssue, &k.PlatformDeclared, &k.GrantID, &k.TokenIssuer, &k.Ingress, &k.ConsoleTest,
			&k.Refusal, &k.Limit, &k.LimitGroup, &k.KeyPrefix, &session, &captureWindow, &k.Person); err != nil {
			return err
		}
		k.Router = routerOf(requested, k.Model)
		k.maskSubject()
		if ownerNow != nil && k.Agent != "" {
			k.AgentOwnerNow = ownerNow(k.Agent)
		}
		if k.Identity == "invalid key" {
			k.KeyAgent = keyAgentOf(k.KeyPrefix, k.Time)
		}
		in, out := any(k.InputTokens), any(k.OutputTokens)
		if k.InputTokens < 0 { // not known: an empty cell, not 0
			in, out, k.InputTokens, k.OutputTokens, k.CountsUnknown = "", "", 0, 0, true
		}
		seen(k)
		if err := w.Row(append(prefix, csvTime(k.Time), k.Email, callWhat(k), callTarget(k), callOutcome(k), k.Status, k.Error, in, out,
			k.Mark, cmp.Or(k.RulesVersion, "unknown"), k.Identity, k.KeyID, k.Subject, k.Route, k.Method, k.Server, k.Tool, k.Model, k.Router,
			k.Path, k.AccessMode, k.ClientAddress, k.PromptGuard, k.CallID,
			k.Agent, k.AgentMode, k.AgentOwnerAtIssue, k.AgentOwnerNow, k.PlatformDeclared, k.GrantID, k.TokenIssuer, k.Ingress, k.ConsoleTest,
			k.Refusal, k.Limit, k.LimitGroup, k.KeyPrefix, k.KeyAgent, session, captureWindow, k.Person)...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// writeCompression writes the compression records that evidenceCompressionSQL selects with params.
func (c *Catalog) writeCompression(ctx context.Context, w *csvWriter, params clickhouse.Parameters) error {
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), evidenceCompressionSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t time.Time
		var callID, email, keyID, server, tool, typ, mode, groups string
		var part, in, out, omitted int64
		if err := rows.Scan(&t, &callID, &email, &keyID, &server, &tool, &typ, &mode, &part, &in, &out, &omitted, &groups); err != nil {
			return err
		}
		if err := w.Row(csvTime(t), callID, email, keyID, server, tool, typ, mode, part, in, out, omitted, groups); err != nil {
			return err
		}
	}
	return rows.Err()
}

// writeGuardRecords writes the masking and withheld records that evidenceGuardRecordsSQL selects with params.
func (c *Catalog) writeGuardRecords(ctx context.Context, w *csvWriter, params clickhouse.Parameters) error {
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), evidenceGuardRecordsSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t time.Time
		var callID, kind, email, keyID, server, tool, method, places, reason, groups string
		if err := rows.Scan(&t, &callID, &kind, &email, &keyID, &server, &tool, &method, &places, &reason, &groups); err != nil {
			return err
		}
		if err := w.Row(csvTime(t), callID, kind, email, keyID, server, tool, method, places, reason, groups); err != nil {
			return err
		}
	}
	return rows.Err()
}

// writeInjection writes the injection records that evidenceInjectionSQL selects with params.
func (c *Catalog) writeInjection(ctx context.Context, w *csvWriter, params clickhouse.Parameters) error {
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), evidenceInjectionSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t time.Time
		var callID, email, keyID, server, tool, mode, action, rule string
		if err := rows.Scan(&t, &callID, &email, &keyID, &server, &tool, &mode, &action, &rule); err != nil {
			return err
		}
		if err := w.Row(csvTime(t), callID, email, keyID, server, tool, mode, action, rule); err != nil {
			return err
		}
	}
	return rows.Err()
}

// writeGaps writes the times with possibly missing records that auditGapsSQL selects with params, for everyone: a gap
// has no person.
func (c *Catalog) writeGaps(ctx context.Context, w *csvWriter, params clickhouse.Parameters) error {
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), auditGapsSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var from, to time.Time
		var part, reason string
		if err := rows.Scan(&from, &to, &part, &reason); err != nil {
			return err
		}
		if err := w.Row(csvTime(from), csvTime(to), part, reason); err != nil {
			return err
		}
	}
	return rows.Err()
}

// subjectsOf is the JWT subjects seen with email in the audit store (none for ""), as the Audit page's search uses them.
func (c *Catalog) subjectsOf(ctx context.Context, email string) ([]string, error) {
	subjects := []string{}
	if email == "" {
		return subjects, nil
	}
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, clickhouse.Parameters{"email": email}), subsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		subjects = append(subjects, s)
	}
	return subjects, rows.Err()
}
