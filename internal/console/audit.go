package console

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/auditsql"
	"github.com/craftsman-apps/ambit/internal/controller"
)

// Audit answers from the gateway's access logs in ClickHouse (journey A5: "every call User01 made in
// March, including denied ones"; and token usage per group). Every input reaches ClickHouse as a
// server-side query parameter, never as SQL text.
type Audit struct {
	DB *sql.DB
	// LogsRetentionOff is set when evidence.retention is zero or negative: the collector gives otel_logs no TTL then, and EnforceRetention leaves it alone.
	LogsRetentionOff bool
	// Prices returns each model's price by the name clients send (from Model objects); nil means none.
	Prices func(ctx context.Context) map[string]v1.ModelPrice
	// Routers returns the ModelRouters as they are now (for the routing baseline of the Savings page); nil means none.
	Routers func(ctx context.Context) []RouterInfo
	// ReferenceInputPrice is the admin's price per million input tokens for compression dollars of a group without
	// priced LLM traffic; nil means none (console.savings.referenceInputPricePerMillion).
	ReferenceInputPrice *float64
	// AgentOwners returns each agent's owner as the records say now (agent name to owner); nil means none are known.
	// Audit adds it to a call as agentOwnerNow; the call itself keeps the owner at issue.
	AgentOwners func(ctx context.Context) (map[string]string, error)
	// KeyAgents returns the keys that a stop deleted, by displayed prefix, with the agent and the time of the stop (key history);
	// nil means none are known. Audit adds the agent to a call made with such a key after the stop (Call.KeyAgent), as a hint.
	KeyAgents func(ctx context.Context) (map[string][]DeletedKey, error)
	// CaptureKeys gives the install salt for the salted tombstones of erased subjects and the deleted rows of the copy.
	CaptureKeys *CaptureKeys
	// People returns the persons of an address (oldest first), for the current/former choice of the Audit page; nil: none known.
	People func(ctx context.Context, email string) ([]PersonAt, error)
	// DedupAllowed says whether the running collector sends synchronous inserts (async_insert=0) and its rollout has
	// finished; nil in tests means the deduplication window can be applied at once. Set by the console main.
	DedupAllowed func(ctx context.Context) (bool, error)

	sumMu sync.Mutex
	sum   summaryState

	// capReady is whether the capture table exists, checked at most once a minute (captureReady).
	capMu      sync.Mutex
	capReady   bool
	capChecked time.Time
}

// ClickHouse is where the audit store is: the chart's own (plain HTTP inside the cluster) or an external
// one such as ClickHouse Cloud (HTTPS, often on port 8443).
type ClickHouse struct {
	Addr     string // host:port of the HTTP or HTTPS interface
	User     string // default "ambit"
	Database string // default "otel"
	Password string
	TLS      *tls.Config // nil: plain HTTP
}

func clickhouseOptions(c ClickHouse) *clickhouse.Options {
	if c.User == "" {
		c.User = "ambit"
	}
	if c.Database == "" {
		c.Database = "otel"
	}
	return &clickhouse.Options{Protocol: clickhouse.HTTP, Addr: []string{c.Addr}, TLS: c.TLS,
		Auth: clickhouse.Auth{Database: c.Database, Username: c.User, Password: c.Password}, DialTimeout: 5 * time.Second}
}

// OpenAudit connects over ClickHouse's HTTP interface (HTTPS when c.TLS is set).
func OpenAudit(c ClickHouse) *Audit {
	return &Audit{DB: clickhouse.OpenDB(clickhouseOptions(c))}
}

// Call is one gateway request as the auditor sees it.
type Call struct {
	Time         time.Time `json:"time"`
	Email        string    `json:"email"`
	Route        string    `json:"route"`
	Method       string    `json:"method"` // MCP method, e.g. tools/call; empty for LLM calls
	Server       string    `json:"server"` // MCP server (mcp.target)
	Tool         string    `json:"tool"`
	Model        string    `json:"model"`
	Status       string    `json:"status"`
	Error        string    `json:"error"`
	InputTokens  int64     `json:"inputTokens"`
	OutputTokens int64     `json:"outputTokens"`
	// CountsUnknown: the gateway does not have the token counts of this model call, so they are not 0.
	CountsUnknown bool `json:"countsUnknown,omitempty"`
	// Router is the model name the client asked for when it differs from Model (a ModelRouter such as "auto").
	Router string `json:"router"`
	// Label and LabelReason are a classifier's label and why it was or was not set (empty for type Rules).
	Label       string `json:"label"`
	LabelReason string `json:"labelReason"`
	// KeyID is the personal API key id of a call made with a key; Identity says how the caller was identified
	// (key or JWT); Subject is the token's jwt.sub (empty for keys and for every call that carries Person; a call without a
	// person keeps its subject); Person is the random person ID (ambit.person), empty for calls before 0.9.0 or without a person.
	KeyID    string `json:"keyId"`
	Identity string `json:"identity"`
	Subject  string `json:"subject"`
	Person   string `json:"person"`
	// AccessMode is ambit.accessMode, Mark the verdict written when the request was served (empty when absent),
	// RulesVersion the rules it was judged by, and Outcome the class of auditmode.go: refused, would-refuse,
	// allow, other-model, mark-missing, no-mark or n/a.
	AccessMode   string `json:"accessMode"`
	Mark         string `json:"mark"`
	RulesVersion string `json:"rulesVersion"`
	Outcome      string `json:"outcome"`
	// Path is the request path (url.path), for display: /v1/models is a model-list call. ClientAddress is set only
	// for requests with an invalid key (InvalidKeyCalls).
	Path          string `json:"path"`
	ClientAddress string `json:"clientAddress,omitempty"`
	// PromptGuard is what the prompt guard (llm.promptGuard) did: reject, audit (it would have refused; audit mode),
	// mask, allow, or empty (no guard ran). From the ambit.promptGuard field: never the matched text.
	PromptGuard string `json:"promptGuard"`
	// Compression is what the guard did to the tool result (#203); nil when it did not compress it, or when no record
	// of it arrived.
	Compression *Compression `json:"compression,omitempty"`
	// Injection is what the injection guard (protection.injectionGuard) found in the result; nil when it found nothing, or
	// when no record of it arrived. From the guard's records, joined by the call ID; never the matched text.
	Injection *Injection `json:"injection,omitempty"`
	// Masking is how many places the guard masked personal data in the result (#565); nil when it masked none, or when no record
	// of it arrived. From the guard's masking records, joined by the call ID; never the data.
	Masking *Masking `json:"masking,omitempty"`
	// Withheld is why the guard withheld the result (#565): one of the reasons of docs/audit.md; nil when it did not, or when no
	// record of it arrived. The gateway's own record of such a call has only the error code.
	Withheld *Withheld `json:"withheld,omitempty"`
	// CallID (ambit.call_id) links the guard's records to this call and names it in the call panel; empty before 0.5.0.
	CallID string `json:"callId,omitempty"`
	// The agent of the call (docs/agents.md, experimental), read from a verified key or token; empty for a person's own
	// key or token. PlatformDeclared is what the agent's record says it is, never a proof. AgentOwnerAtIssue is the
	// owner when the credential was issued; AgentOwnerNow is added when the console reads (the agent's record today;
	// empty when the record is gone). GrantID joins an OAuth grant; TokenIssuer is the validated issuer of a token.
	// Ingress is private or public: the Gateway that took the call.
	Agent             string `json:"agent,omitempty"`
	AgentMode         string `json:"agentMode,omitempty"`
	AgentOwnerAtIssue string `json:"agentOwnerAtIssue,omitempty"`
	AgentOwnerNow     string `json:"agentOwnerNow,omitempty"`
	PlatformDeclared  string `json:"platformDeclared,omitempty"`
	GrantID           string `json:"grantId,omitempty"`
	TokenIssuer       string `json:"tokenIssuer,omitempty"`
	Ingress           string `json:"ingress,omitempty"`
	// Refusal is why the gateway refused the call (ambit.refusal): a code, invalid-key, no-credentials, offboarded, agent-stopped,
	// source-range, agent-scope, console-test, no-rule, unpriced-model or denied; empty for a call nobody refused. Limit and
	// LimitGroup say which Budget limit refused a 429 (ambit.limit, ambit.limit_group). KeyPrefix is the displayed prefix (10
	// characters, never more of the key) of a key that was presented and is not valid; KeyAgent is the agent whose key a stop
	// deleted, found by that prefix in the key history (never read from the record: the key was no longer valid).
	Refusal    string `json:"refusal,omitempty"`
	Limit      string `json:"limit,omitempty"`
	LimitGroup string `json:"limitGroup,omitempty"`
	KeyPrefix  string `json:"keyPrefix,omitempty"`
	KeyAgent   string `json:"keyAgent,omitempty"`
	// ConsoleTest is true for a call made with a console test key (a test button press): ambit.console_test is "1".
	// It is the only call the console itself makes for a person; the Audit page tags it and the export has a column.
	ConsoleTest bool `json:"consoleTest,omitempty"`
}

// agentColumns are the access-log attributes of an agent call, in the order of Call's agent fields; they come last in
// every query that reads calls.
const agentColumns = `LogAttributes['ambit.agent'], LogAttributes['ambit.agent_mode'], LogAttributes['ambit.agent_owner_at_issue'],
       LogAttributes['ambit.platform_declared'], LogAttributes['ambit.grant_id'], LogAttributes['ambit.token_issuer'], LogAttributes['ambit.ingress'],
       LogAttributes['ambit.console_test'] = '1', ` + refusalColumns

// refusalColumns are the access-log attributes of why a call was refused (#564), in the order of Call's Refusal, Limit, LimitGroup
// and KeyPrefix; they come after the agent columns in every query that reads calls.
const refusalColumns = `LogAttributes['ambit.refusal'], LogAttributes['ambit.limit'], LogAttributes['ambit.limit_group'], LogAttributes['ambit.key_prefix']`

// Compression is the guard's records of one call's result: one part per compressed text, and the sums.
type Compression struct {
	Mode     string            `json:"mode"` // lossless or shorten
	Parts    []CompressionPart `json:"parts"`
	BytesIn  int64             `json:"bytesIn"`
	BytesOut int64             `json:"bytesOut"`
	Match    string            `json:"match"` // call-id: joined by the call ID
}

// Injection is the injection guard's findings in one call's result: the strongest action (rejected, masked or found) and
// the names of the rules, in alphabetical order.
type Injection struct {
	Action string   `json:"action"`
	Mode   string   `json:"mode"`
	Rules  []string `json:"rules"`
}

// Masking is the guard's masking record of one call's result: the number of masked places.
type Masking struct {
	Count int64 `json:"count"`
}

// Withheld is the guard's withheld record of one call: the reason, as a fixed name (not-json-object, hidden-characters,
// masking-failed, keys-collide, injection-rejected, injection-too-many, injection-webhook-failed,
// unchecked-kind).
type Withheld struct {
	Reason string `json:"reason"`
}

// CompressionPart is one compressed text of the result (its index in content[]).
type CompressionPart struct {
	Part     int    `json:"part"`
	Type     string `json:"type"`
	BytesIn  int64  `json:"bytesIn"`
	BytesOut int64  `json:"bytesOut"`
	Omitted  int64  `json:"omitted"`
}

// guardActionsSQL is the list of actions of the guards of one call. It parses the JSON, so a value written with unicode
// escapes reads the same as plain text. An entry without phase, guard and action ("reject" alone) is not a guard action.
const guardActionsSQL = `arrayMap(x -> splitByChar(':', x)[-1], arrayFilter(x -> length(splitByChar(':', x)) >= 3, JSONExtract(LogAttributes['ambit.promptGuard'], 'Array(String)')))`

// promptGuardSQL reads ambit.promptGuard (["request:regex:reject", ...], one "phase:guard:action" per guard) as the
// strongest action of any guard. One column: the alias c_pg is defined inside the expression.
const promptGuardSQL = `multiIf(has((` + guardActionsSQL + ` AS c_pg), 'reject'), 'reject',
               has(c_pg, 'audit'), 'audit', has(c_pg, 'mask'), 'mask', has(c_pg, 'allow'), 'allow', '')`

// routerOf is the router a call went through: the requested name when it differs from the answering model.
func routerOf(requested, model string) string {
	if requested == "" || requested == model {
		return ""
	}
	return requested
}

const status = auditsql.Status

// callModelSQL is the model a call row shows: the answering model, or for a call the gateway refused itself the name asked
// for (agentgateway v1.7.0 logs it as agw.ai.original_model).
const callModelSQL = `if(LogAttributes['gen_ai.request.model'] != '', LogAttributes['gen_ai.request.model'], LogAttributes['agw.ai.original_model'])`

// The outcome filter follows the Outcome column of the Audit page. An audit-mode record the classifier judged (refused,
// would-refuse, other-model, mark-missing, no-mark) has that outcome; every other record (outside audit-only mode, or served
// and allowed) is read as the page reads it: refused by policy is 401, 403, a 429 with the budget's "rate limit" reason, or
// a tool refusal; failed is any other error or a status of 400 and up; the rest is OK.
const plainSQL = `c_outcome IN ('n/a', 'allow')`

// A call with ambit.refusal is refused when its answer was a failure too (a status of 400 and up, or an error: an MCP refusal is a
// JSON-RPC error inside a 200). The reason alone is not enough: for a short time after a rules change the access log still has
// the old rules, and a call the new rules serve would carry a reason (security review of #570, S1). A 429 with ambit.limit is a
// Budget refusal. Keep it equal to refused() in web/src/lib/audit-call.ts, to callOutcome in evidence_audit.go and to the
// classifier in internal/auditsql.
//
// A refusal of ambit-guard in the request phase (an argument limit, a tool that is not approved or changed, a fail-closed
// refusal) is a status 200 with the JSON-RPC error text "mcp: mcpGuardrails rejected: <the guard's reason>" (measured on
// agentgateway v1.7.0, #565). The match is anchored on that text, so words in a tool name or a provider's error do not make a
// failure look like a refusal. A result the guard withheld has no error text at all, only mcp.error.code (the text is removed
// from the log on purpose, issue 335): callErrorSQL gives it the text "MCP error <code>". The guard answers a result that its
// injection check refused with agentgateway's permission-denied code, -32001, and a result it could not check with -32603:
// the first is a refused call, the second a failed one. Any other JSON-RPC error of an MCP server is a failed call.
const guardDeniedCode = "-32001"
const callErrorSQL = `if(LogAttributes['error'] != '', LogAttributes['error'], if(LogAttributes['mcp.error.code'] != '', concat('MCP error ', LogAttributes['mcp.error.code']), ''))`
const policyRefusedSQL = `(c_status IN ('401', '403') OR (c_status = '429' AND match(LogAttributes['error'], '(?i)rate limit'))
       OR match(LogAttributes['error'], 'Unknown tool|authorization denied for tool|changed since it was approved|^mcp: mcpGuardrails rejected: ')
       OR LogAttributes['mcp.error.code'] = '` + guardDeniedCode + `'
       OR (LogAttributes['ambit.refusal'] != '' AND ` + errorSQL + `) OR (c_status = '429' AND LogAttributes['ambit.limit'] != ''))`
const errorSQL = `(` + callErrorSQL + ` != '' OR toUInt16OrZero(c_status) >= 400)`
const refusedSQL = `(c_outcome = 'refused' OR (` + plainSQL + ` AND ` + policyRefusedSQL + `))`
const failedSQL = `(` + plainSQL + ` AND NOT ` + policyRefusedSQL + ` AND ` + errorSQL + `)`
const allowedSQL = `(` + plainSQL + ` AND NOT ` + policyRefusedSQL + ` AND NOT ` + errorSQL + `)`

// callsWhere is the filter of the call list and of its count, so the total and the rows cannot disagree. Every filter is a
// server-side parameter; an empty one does not filter.
const callsWhere = `WHERE LogAttributes['ambit.kind'] = '' -- gateway records only: guard and console records (ambit.kind set) are not calls
  AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String}
       -- Some refusals (e.g. a model the user may not use) are logged with the token's subject but
       -- without the email attribute; match them through the subjects seen with this email.
       OR (LogAttributes['jwt.email'] = '' AND has({subs:Array(String)}, LogAttributes['jwt.sub'])))
  AND ({person:String} = '' OR LogAttributes['ambit.person'] = {person:String})
  AND ({agent:String} = '' OR LogAttributes['ambit.agent'] = {agent:String})
  AND ({platform:String} = '' OR LogAttributes['ambit.platform_declared'] = {platform:String})
  AND ({ingress:String} = '' OR LogAttributes['ambit.ingress'] = {ingress:String}
       OR ({ingress:String} = 'private' AND LogAttributes['ambit.ingress'] = '')) -- the private path logs no entrance: empty is private (docs/audit.md)
  AND ({model:String} = '' OR ` + callModelSQL + ` = {model:String} OR LogAttributes['ambit.router'] = {model:String})
  AND ({server:String} = '' OR LogAttributes['mcp.target'] = {server:String})
  AND ({tool:String} = '' OR LogAttributes['gen_ai.tool.name'] = {tool:String})
  AND ({key:String} = '' OR LogAttributes['ambit.key_id'] = {key:String})
  AND ({call:String} = '' OR LogAttributes['ambit.call_id'] = {call:String})
  AND ({identity:String} = '' OR LogAttributes['ambit.identity'] = {identity:String})
  AND ({guard:String} = '' OR ({guard:String} = 'any' AND hasAny(` + guardActionsSQL + `, ['reject', 'audit', 'mask']))) -- a guard acted: rejected, would have rejected (audit mode) or masked
  AND ({refusal:String} = '' OR LogAttributes['ambit.refusal'] = {refusal:String} OR ({refusal:String} = 'any' AND LogAttributes['ambit.refusal'] != '')) -- why the gateway refused: a reason code, or any
  AND ({calls_only:UInt8} = 0 OR LogAttributes['mcp.method.name'] IN ('', 'tools/call')) -- not the protocol messages
  AND ({outcome:String} = '' OR ({outcome:String} = 'refused' AND ` + refusedSQL + `)
       OR ({outcome:String} = 'failed' AND ` + failedSQL + `)
       OR ({outcome:String} = 'allowed' AND ` + allowedSQL + `)
       OR ({outcome:String} = 'would-refuse' AND c_outcome = 'would-refuse'))
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}`

var callsSQL = withClassify(`{classify}
SELECT Timestamp,
       -- the person asked for; for an agent or platform search the principal the gateway logged
       if({email:String} != '', {email:String}, LogAttributes['jwt.email']), LogAttributes['route'], LogAttributes['mcp.method.name'], LogAttributes['mcp.target'],
       LogAttributes['gen_ai.tool.name'],
       -- a model the gateway refused itself has no gen_ai.request.model
       ` + callModelSQL + `,
       {status}, ` + callErrorSQL + `,
       toInt64OrZero(LogAttributes['gen_ai.usage.input_tokens']), toInt64OrZero(LogAttributes['gen_ai.usage.output_tokens']),
       LogAttributes['ambit.router'], LogAttributes['ambit.route'], LogAttributes['ambit.routeReason'],
       LogAttributes['ambit.key_id'], LogAttributes['ambit.identity'], LogAttributes['jwt.sub'],
       LogAttributes['ambit.accessMode'], c_mark, LogAttributes['ambit.rulesVersion'], c_outcome, LogAttributes['url.path'],
       ` + promptGuardSQL + `, LogAttributes['ambit.call_id'], ` + agentColumns + `, LogAttributes['ambit.person'],
       ` + unknownCountsSQL + `
FROM otel_logs
` + callsWhere + `
ORDER BY Timestamp DESC, LogAttributes['ambit.call_id'] DESC -- the second key keeps calls of the same instant in one order from page to page
LIMIT {limit:UInt32} OFFSET {offset:UInt32}`)

// callsCountSQL counts all the calls callsSQL could return, without its limit.
var callsCountSQL = withClassify(`{classify}
SELECT count() FROM otel_logs
` + callsWhere)

// invalidKeySQL lists requests made with a key that is wrong, revoked or expired: they have no person. Only these
// fields are read; the access log never holds a key or the Authorization header.
var invalidKeySQL = `SELECT Timestamp, LogAttributes['route'], LogAttributes['url.path'], ` + status + `,
       LogAttributes['error'], LogAttributes['client.address']
FROM otel_logs
WHERE LogAttributes['ambit.identity'] = 'invalid key' AND LogAttributes['ambit.kind'] = ''
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
ORDER BY Timestamp DESC
LIMIT {limit:UInt32}`

const subsSQL = `SELECT DISTINCT LogAttributes['jwt.sub'] FROM otel_logs
WHERE LogAttributes['ambit.kind'] = '' AND LogAttributes['jwt.email'] = {email:String} AND LogAttributes['jwt.sub'] != '' LIMIT 100`

// AuditPerson is one person of the address in the Audit email filter: the random person ID and the period the person held
// the address (since the end of the person before it; until the end of a former person's period). It holds no account ID.
type AuditPerson struct {
	Person  string `json:"person"`
	Current bool   `json:"current"`
	Since   string `json:"since,omitempty"`
	Until   string `json:"until,omitempty"`
}

// auditPeopleView is the current/former choice of the Audit page: empty when the address had fewer than two persons (one
// person needs no choice), and never the raw account IDs (PersonAt.Subjects stays internal).
func auditPeopleView(ps []PersonAt) []AuditPerson {
	out := []AuditPerson{}
	if len(ps) < 2 {
		return out
	}
	for _, p := range ps {
		v := AuditPerson{Person: p.Person, Current: p.Current}
		if !p.Since.IsZero() {
			v.Since = p.Since.UTC().Format(time.RFC3339)
		}
		if !p.Current && !p.Until.IsZero() {
			v.Until = p.Until.UTC().Format(time.RFC3339)
		}
		out = append(out, v)
	}
	return out
}

// CallFilter narrows Calls. An empty field does not filter. Agent is an agent's name, Platform a declared platform, Ingress
// private or public; Model, Server and Tool are names as the rows show them (an unknown name gives no calls); Outcome is
// allowed, refused, failed or would-refuse; Key is a key ID, never a key; Identity is the recorded kind of the caller
// (key, service account or jwt); Call is a call ID (the call panel reads one call by it; an unknown ID gives no calls); CallsOnly leaves out protocol messages (tools/list, initialize and the like). Offset skips
// that many of the newest calls (paging). Guard is "any": only calls the prompt guard acted on (rejected, would have
// rejected in audit mode, or masked); it is how the Overview counts guard findings.
type CallFilter struct {
	Agent, Platform, Ingress, Model, Server, Tool, Outcome, Key, Identity, Guard, Call, Refusal string
	Person                                                                                      string
	CallsOnly                                                                                   bool
	Offset                                                                                      int
}

// subjects reads the token subjects seen with an email: two steps, because ClickHouse 26.3 fails on IN (subquery) inside
// OR over map keys ("Not-ready Set").
func (a *Audit) subjects(ctx context.Context, email string) ([]string, error) {
	var subs []string
	if email == "" {
		return subs, nil
	}
	srows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email)})), subsSQL)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	for srows.Next() {
		var s string
		if err := srows.Scan(&s); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, srows.Err()
}

func (f CallFilter) params(email string, subs []string, from, to time.Time) clickhouse.Parameters {
	calls := "0"
	if f.CallsOnly {
		calls = "1"
	}
	return clickhouse.Parameters{"email": chString(email), "subs": arrayLiteral(subs), "agent": f.Agent, "platform": f.Platform, "ingress": f.Ingress,
		"model": chString(f.Model), "server": chString(f.Server), "tool": chString(f.Tool), "outcome": f.Outcome, "key": f.Key, "identity": f.Identity, "guard": f.Guard, "call": chString(f.Call), "refusal": f.Refusal, "person": f.Person, "calls_only": calls,
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000")}
}

// maskSubject hides the raw token subject when a call carries a person ID: the API and calls.csv use person for it. A
// call without a person (a token of another issuer, or a call before 0.9.0) keeps its subject as before.
func (c *Call) maskSubject() {
	if c.Person != "" {
		c.Subject = ""
	}
}

// CountCalls counts the calls Calls would list for the same filter, without paging.
func (a *Audit) CountCalls(ctx context.Context, email string, from, to time.Time, f CallFilter) (uint64, error) {
	subs, err := a.subjects(ctx, email)
	if err != nil {
		return 0, err
	}
	var n uint64
	err = a.DB.QueryRowContext(clickhouse.Context(ctx, clickhouse.WithParameters(f.params(email, subs, from, to))), callsCountSQL).Scan(&n)
	return n, err
}

// Calls lists the gateway calls in [from, to), newest first, narrowed by the email (empty: everyone's) and the filter. It
// returns at most limit calls after the first f.Offset.
func (a *Audit) Calls(ctx context.Context, email string, from, to time.Time, limit int, f CallFilter) ([]Call, error) {
	subs, err := a.subjects(ctx, email)
	if err != nil {
		return nil, err
	}
	p := f.params(email, subs, from, to)
	p["limit"], p["offset"] = strconv.Itoa(limit), strconv.Itoa(f.Offset)
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(p))
	rows, err := a.DB.QueryContext(ctx, callsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Call{}
	for rows.Next() {
		var c Call
		var requested string
		if err := rows.Scan(&c.Time, &c.Email, &c.Route, &c.Method, &c.Server, &c.Tool, &c.Model, &c.Status, &c.Error, &c.InputTokens, &c.OutputTokens,
			&requested, &c.Label, &c.LabelReason, &c.KeyID, &c.Identity, &c.Subject, &c.AccessMode, &c.Mark, &c.RulesVersion, &c.Outcome, &c.Path, &c.PromptGuard, &c.CallID,
			&c.Agent, &c.AgentMode, &c.AgentOwnerAtIssue, &c.PlatformDeclared, &c.GrantID, &c.TokenIssuer, &c.Ingress, &c.ConsoleTest,
			&c.Refusal, &c.Limit, &c.LimitGroup, &c.KeyPrefix, &c.Person, &c.CountsUnknown); err != nil {
			return nil, err
		}
		c.Router = routerOf(requested, c.Model)
		c.maskSubject()
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := a.addCompression(ctx, email, from, guardNoEnd, out); err != nil {
		return out, err
	}
	if err := a.addInjection(ctx, email, from, guardNoEnd, out); err != nil {
		return out, err
	}
	if err := a.addMasking(ctx, email, from, guardNoEnd, out); err != nil {
		return out, err
	}
	return out, a.addWithheld(ctx, email, from, guardNoEnd, out)
}

// guardNoEnd is the end of the guard-record reads of the Audit page (they have none: a record follows its call by seconds). The
// Sessions replay bounds them to the minutes of the session.
var guardNoEnd = time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)

// guardReadSettings bound a guard-record read, which reads the attribute map of otel_logs.
var guardReadSettings = clickhouse.Settings{"max_execution_time": 60}

// injectionSQL reads the injection guard's records of the given calls by the same person: one row per call and rule, so a
// record delivered twice counts once. Like the compression records it is written up to a few seconds after its call, and
// with protection.compressionAudit.caller false it has no email and is not shown.
const injectionSQL = `SELECT LogAttributes['ambit.call_id'] AS id, LogAttributes['ambit.injection.rule'] AS rule, LogAttributes['jwt.email'] AS who,
       argMin(LogAttributes['ambit.injection.mode'], Timestamp), argMin(LogAttributes['ambit.injection.action'], Timestamp)
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'injection' AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND has({ids:Array(String)}, LogAttributes['ambit.call_id'])
GROUP BY id, rule, who
ORDER BY id, rule`

// injectionRank orders the actions: the strongest one is shown for the call.
var injectionRank = map[string]int{"found": 1, "masked": 2, "rejected": 3}

// addInjection sets Injection on the calls that have records.
func (a *Audit) addInjection(ctx context.Context, email string, from, to time.Time, calls []Call) error {
	byID := map[string]*Call{}
	var ids []string
	for i := range calls {
		if id := calls[i].CallID; id != "" && byID[id] == nil {
			byID[id] = &calls[i]
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email), "ids": arrayLiteral(ids),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000")}), clickhouse.WithSettings(guardReadSettings)), injectionSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, rule, who, mode, action string
		if err := rows.Scan(&id, &rule, &who, &mode, &action); err != nil {
			return err
		}
		c := byID[id]
		if c == nil || who == "" || who != c.Email { // a record without the caller (caller: false) is never tied to a person
			continue
		}
		if c.Injection == nil {
			c.Injection = &Injection{Mode: mode, Rules: []string{}}
		}
		c.Injection.Rules = append(c.Injection.Rules, rule)
		if injectionRank[action] > injectionRank[c.Injection.Action] {
			c.Injection.Action = action
		}
	}
	return rows.Err()
}

// maskingSQL reads the guard's masking records of the given calls by the same person: one row per call and method, so a record
// delivered twice counts once. Like the injection records it has no email with protection.compressionAudit.caller false and is
// then not shown.
const maskingSQL = `SELECT LogAttributes['ambit.call_id'] AS id, LogAttributes['jwt.email'] AS who,
       argMin(toInt64OrZero(LogAttributes['ambit.masking.count']), Timestamp)
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'masking' AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND has({ids:Array(String)}, LogAttributes['ambit.call_id'])
GROUP BY id, who
ORDER BY id`

// addMasking sets Masking on the calls that have a masking record.
func (a *Audit) addMasking(ctx context.Context, email string, from, to time.Time, calls []Call) error {
	byID := map[string]*Call{}
	var ids []string
	for i := range calls {
		if id := calls[i].CallID; id != "" && byID[id] == nil {
			byID[id] = &calls[i]
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email), "ids": arrayLiteral(ids),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000")}), clickhouse.WithSettings(guardReadSettings)), maskingSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, who string
		var n int64
		if err := rows.Scan(&id, &who, &n); err != nil {
			return err
		}
		if c := byID[id]; c != nil && who != "" && who == c.Email { // a record without the caller is never tied to a person
			c.Masking = &Masking{Count: n}
		}
	}
	return rows.Err()
}

// withheldSQL reads the guard's withheld records of the given calls by the same person, like maskingSQL.
const withheldSQL = `SELECT LogAttributes['ambit.call_id'] AS id, LogAttributes['jwt.email'] AS who,
       argMin(LogAttributes['ambit.withheld.reason'], Timestamp)
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'withheld' AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND has({ids:Array(String)}, LogAttributes['ambit.call_id'])
GROUP BY id, who
ORDER BY id`

// addWithheld sets Withheld on the calls that have a withheld record.
func (a *Audit) addWithheld(ctx context.Context, email string, from, to time.Time, calls []Call) error {
	byID := map[string]*Call{}
	var ids []string
	for i := range calls {
		if id := calls[i].CallID; id != "" && byID[id] == nil {
			byID[id] = &calls[i]
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email), "ids": arrayLiteral(ids),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000")}), clickhouse.WithSettings(guardReadSettings)), withheldSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, who, reason string
		if err := rows.Scan(&id, &who, &reason); err != nil {
			return err
		}
		if c := byID[id]; c != nil && who != "" && who == c.Email && reason != "" {
			c.Withheld = &Withheld{Reason: reason}
		}
	}
	return rows.Err()
}

// compressionSQL reads the guard's records of the given calls by the same person: one row per call and part, so a
// record delivered twice counts once. A record is written up to a few seconds after its call, so it is read from the
// period's start without an end; the call IDs bound the scan. With protection.compressionAudit.caller false the
// records have no email and are not shown.
// Every field comes from the same (the first) copy of a record.
const compressionSQL = `SELECT LogAttributes['ambit.call_id'] AS id, toInt64OrZero(LogAttributes['ambit.compress.part']) AS part, LogAttributes['jwt.email'] AS who,
       argMin(LogAttributes['ambit.compress.mode'], Timestamp), argMin(LogAttributes['ambit.compress.type'], Timestamp),
       argMin(toInt64OrZero(LogAttributes['ambit.compress.bytes_in']), Timestamp), argMin(toInt64OrZero(LogAttributes['ambit.compress.bytes_out']), Timestamp),
       argMin(toInt64OrZero(LogAttributes['ambit.compress.omitted']), Timestamp)
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'compression' AND ({email:String} = '' OR LogAttributes['jwt.email'] = {email:String})
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND has({ids:Array(String)}, LogAttributes['ambit.call_id'])
GROUP BY id, part, who
ORDER BY id, part`

// addCompression sets Compression on the calls that have records. Calls from before 0.5.0 have no call ID.
func (a *Audit) addCompression(ctx context.Context, email string, from, to time.Time, calls []Call) error {
	byID := map[string]*Call{}
	var ids []string
	for i := range calls {
		if id := calls[i].CallID; id != "" && byID[id] == nil {
			byID[id] = &calls[i]
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email), "ids": arrayLiteral(ids),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000")}), clickhouse.WithSettings(guardReadSettings)), compressionSQL)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, who, mode string
		var p CompressionPart
		if err := rows.Scan(&id, &p.Part, &who, &mode, &p.Type, &p.BytesIn, &p.BytesOut, &p.Omitted); err != nil {
			return err
		}
		c := byID[id]
		if c == nil || who == "" || who != c.Email { // a record without the caller (caller: false) is never tied to a person
			continue
		}
		if c.Compression == nil {
			c.Compression = &Compression{Mode: mode, Parts: []CompressionPart{}, Match: "call-id"}
		}
		c.Compression.Parts = append(c.Compression.Parts, p)
		c.Compression.BytesIn += p.BytesIn
		c.Compression.BytesOut += p.BytesOut
	}
	return rows.Err()
}

// InvalidKeyCalls lists the requests in [from, to) made with an invalid key, newest first. Identity is "invalid
// key"; Email and the other person fields stay empty.
func (a *Audit) InvalidKeyCalls(ctx context.Context, from, to time.Time, limit int) ([]Call, error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000"),
		"limit": strconv.Itoa(limit)}))
	rows, err := a.DB.QueryContext(ctx, invalidKeySQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Call{}
	for rows.Next() {
		c := Call{Identity: "invalid key"}
		if err := rows.Scan(&c.Time, &c.Route, &c.Path, &c.Status, &c.Error, &c.ClientAddress); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

const keysLastUsedSQL = `SELECT LogAttributes['ambit.key_id'], max(Timestamp) FROM otel_logs
WHERE Timestamp >= {from:DateTime64(9)} AND LogAttributes['ambit.kind'] = ''
  AND LogAttributes['ambit.key_id'] != '' AND has({ids:Array(String)}, LogAttributes['ambit.key_id'])
GROUP BY LogAttributes['ambit.key_id']`

// KeysLastUsed returns the time of each key's latest gateway call since from (the oldest key's creation, so the
// scan is bounded); keys never used are absent.
func (a *Audit) KeysLastUsed(ctx context.Context, ids []string, from time.Time) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"ids": arrayLiteral(ids),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000")})), keysLastUsedSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var t time.Time
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// chString writes a String parameter value: ClickHouse reads the value of an HTTP parameter in its escaped text format,
// where \n is a newline, so a backslash in a name (a model or tool called demo\net) is doubled to arrive as it is written.
func chString(v string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`, "\b", `\b`, "\f", `\f`, "\x00", `\0`).Replace(v)
}

// arrayLiteral writes an Array(String) parameter value: quoted, with \ and ' escaped.
func arrayLiteral(items []string) string {
	q := make([]string, len(items))
	for i, it := range items {
		q[i] = "'" + strings.ReplaceAll(strings.ReplaceAll(it, `\`, `\\`), `'`, `\'`) + "'"
	}
	return "[" + strings.Join(q, ",") + "]"
}

// GroupUsage is LLM requests, tokens and cost per group per day; a user in two groups counts toward both.
// Cost comes from each Model's price; tokens of models without a price are counted and named.
type GroupUsage struct {
	Day            string   `json:"day"`
	Group          string   `json:"group"`
	Requests       uint64   `json:"requests"`
	InputTokens    int64    `json:"inputTokens"`
	OutputTokens   int64    `json:"outputTokens"`
	Cost           *float64 `json:"cost,omitempty"` // US dollars; nil when no priced model was used
	UnpricedModels []string `json:"unpricedModels,omitempty"`
}

type usageRow struct {
	Day, Group, Model string
	Requests          uint64
	In, Out           int64
}

const usageSQL = `
SELECT toString(toDate(Timestamp, 'UTC')) AS day,
       arrayJoin(if(empty(JSONExtract(LogAttributes['jwt.groups'], 'Array(String)')), ['(no group)'], JSONExtract(LogAttributes['jwt.groups'], 'Array(String)'))) AS grp,
       LogAttributes['gen_ai.request.model'] AS model,
       count(),
       sum(toInt64OrZero(LogAttributes['gen_ai.usage.input_tokens'])),
       sum(toInt64OrZero(LogAttributes['gen_ai.usage.output_tokens']))
FROM otel_logs
WHERE LogAttributes['protocol'] = 'llm' AND LogAttributes['jwt.groups'] != ''
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
GROUP BY day, grp, model
ORDER BY day DESC, grp, model`

// usageSummarySQL reads the LLM daily summary (group rows only: grp ” is the all-groups row). It has the columns
// and the order of usageSQL.
const usageSummarySQL = `
SELECT toString(day), grp, model, sum(requests), sum(input_tokens), sum(output_tokens)
FROM ` + llmTable + `
WHERE grp != '' AND day >= {dfrom:Date} AND day <= {dto:Date}
GROUP BY day, grp, model
ORDER BY day DESC, grp, model`

func (a *Audit) usageRows(ctx context.Context, q string, params clickhouse.Parameters) ([]usageRow, error) {
	rows, err := a.DB.QueryContext(clickhouse.Context(ctx, clickhouse.WithParameters(params)), q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []usageRow
	for rows.Next() {
		var u usageRow
		if err := rows.Scan(&u.Day, &u.Group, &u.Model, &u.Requests, &u.In, &u.Out); err != nil {
			return nil, err
		}
		all = append(all, u)
	}
	return all, rows.Err()
}

// Usage reads LLM use per group per day; prices maps the model name clients send to its price. Days the LLM summary
// holds completely come from it (tens of rows per day); older days, and everything while the summary does not exist,
// come from the scan of otel_logs. The summary is per UTC day, so the first day of the period counts whole.
func (a *Audit) Usage(ctx context.Context, from, to time.Time, prices map[string]v1.ModelPrice) ([]GroupUsage, error) {
	cov, err := a.summaryCover(ctx, llmTable, llmView)
	if err != nil {
		return a.usageScan(ctx, from, to, prices) // the summary is not there (yet)
	}
	sp := usageSplit(cov, from, to)
	var all []usageRow
	if sp.summary {
		all, err = a.usageRows(ctx, usageSummarySQL, clickhouse.Parameters{"dfrom": sp.sumFrom.Format("2006-01-02"), "dto": sp.sumTo.Format("2006-01-02")})
		if err != nil {
			return nil, err
		}
	}
	if sp.scan {
		old, err := a.usageRows(ctx, usageSQL, clickhouse.Parameters{"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": sp.scanTo.UTC().Format("2006-01-02 15:04:05.000000000")})
		if err != nil {
			return nil, err
		}
		all = append(all, old...) // older days after newer ones: the order of usageSQL (day DESC)
	}
	return aggregateUsage(all, prices), nil
}

// usagePlan says which part of the period the summary answers (whole UTC days sumFrom..sumTo) and which part the scan
// answers (from `from` until scanTo).
type usagePlan struct {
	summary, scan  bool
	sumFrom, sumTo time.Time
	scanTo         time.Time
}

func usageSplit(cov cover, from, to time.Time) usagePlan {
	day := func(t time.Time) time.Time {
		t = t.UTC()
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
	fromDay, toDay := day(from), day(to.Add(-time.Nanosecond))
	p := usagePlan{sumFrom: fromDay, sumTo: toDay, scanTo: to}
	if cov.Full.After(p.sumFrom) {
		p.sumFrom = cov.Full
	}
	p.summary = !p.sumFrom.After(toDay)
	if cov.Full.After(fromDay) { // days before the summary is complete
		p.scan = true
		if cov.Full.Before(to) {
			p.scanTo = cov.Full
		}
	}
	return p
}

// usageScan is the whole answer from otel_logs: the fallback, and the reference the tests compare the summary to.
func (a *Audit) usageScan(ctx context.Context, from, to time.Time, prices map[string]v1.ModelPrice) ([]GroupUsage, error) {
	all, err := a.usageRows(ctx, usageSQL, clickhouse.Parameters{"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000")})
	if err != nil {
		return nil, err
	}
	return aggregateUsage(all, prices), nil
}

// aggregateUsage totals the rows per day and group (keeping their order) and prices each model's tokens.
func aggregateUsage(rows []usageRow, prices map[string]v1.ModelPrice) []GroupUsage {
	out := []GroupUsage{}
	idx := map[string]int{}
	for _, r := range rows {
		k := r.Day + "\x00" + r.Group
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, GroupUsage{Day: r.Day, Group: r.Group})
		}
		g := &out[i]
		g.Requests += r.Requests
		g.InputTokens += r.In
		g.OutputTokens += r.Out
		if r.Model == "" || r.In+r.Out == 0 {
			continue
		}
		p, priced := prices[r.Model]
		if !priced {
			if !slices.Contains(g.UnpricedModels, r.Model) {
				g.UnpricedModels = append(g.UnpricedModels, r.Model)
			}
			continue
		}
		in, _ := strconv.ParseFloat(p.InputPerMillionTokens, 64)
		outp, _ := strconv.ParseFloat(p.OutputPerMillionTokens, 64)
		c := (float64(r.In)*in + float64(r.Out)*outp) / 1e6
		if g.Cost == nil {
			g.Cost = new(float64)
		}
		*g.Cost += c
	}
	return out
}

// period reads from/to (RFC 3339 or YYYY-MM-DD) with a default of the last 30 days.
// agentOwnerNow reads the owners once and returns a lookup; nil when owners are not available. A failed read is
// logged and leaves the owner empty: the audit rows are still right.
func (a *Audit) agentOwnerNow(ctx context.Context) func(string) string {
	if a.AgentOwners == nil {
		return nil
	}
	owners, err := a.AgentOwners(ctx)
	if err != nil {
		slog.Warn("agent owners unknown", "err", err)
		return nil
	}
	return func(agent string) string { return owners[agent] }
}

// keyAgentLookup names the agent of a key that a stop deleted, by the key's displayed prefix and the time of the call: such a
// call is an invalid key with no agent in its record, only the prefix. The key history is read once, on the first use. The name
// is a hint: the call is named only for 30 days after the stop (NameKeyAgent), and not at all when keys of two agents fit.
func (a *Audit) keyAgentLookup(ctx context.Context) func(prefix string, at time.Time) string {
	var keys map[string][]DeletedKey
	loaded := false
	return func(prefix string, at time.Time) string {
		if a.KeyAgents == nil || prefix == "" {
			return ""
		}
		if !loaded {
			loaded = true
			var err error
			if keys, err = a.KeyAgents(ctx); err != nil {
				slog.Warn("agents of deleted keys unknown", "err", err)
			}
		}
		return NameKeyAgent(keys[prefix], at)
	}
}

// addKeyAgents sets KeyAgent on the calls made with a key that is not valid.
func (a *Audit) addKeyAgents(ctx context.Context, calls []Call) {
	agentOf := a.keyAgentLookup(ctx)
	for i := range calls {
		if calls[i].Identity == "invalid key" {
			calls[i].KeyAgent = agentOf(calls[i].KeyPrefix, calls[i].Time)
		}
	}
}

// filterValue: an agent name or a declared platform in a query (empty allowed).
var filterValue = regexp.MustCompile(`^[a-z0-9._-]{0,64}$`)

// keyID is the form of a key's ID (newKeyID): 12 lower-case base32 characters. A key's secret (ambit_ and 43 more
// characters) never matches it, so a pasted key is refused and never reaches a query, a log or a URL.
var keyID = regexp.MustCompile(`^[a-z2-7]{12}$`)

// keyShaped is a key's secret (ambit_ and letters or digits) wherever it appears in a value. No filter takes one.
var keyShaped = regexp.MustCompile(`ambit_[0-9A-Za-z]{10,}`)

var errKeyValue = errors.New("a filter holds something that looks like a key; keys are never searched for. Choose a key by its name (key= takes a key ID), and do not paste a key into a search or a link")

// callName is a model, server or tool name: free text, except control characters, at most 200 characters. It reaches
// ClickHouse as a parameter, never as SQL text.
func callName(v string) bool {
	return len(v) <= 200 && !strings.ContainsFunc(v, unicode.IsControl)
}

const (
	defaultCallLimit = 1000 // what the API always returned; the Audit page asks for 100
	maxCallLimit     = 1000
)

// identities maps the identity filter's values to what the gateway records in ambit.identity.
var identities = map[string]string{"": "", "key": "key", "service-account": "service account", "jwt": "jwt"}

// callFilter reads the filters and the paging of GET /api/audit. limit defaults to 1,000 (at most 1,000); offset skips the
// newest calls. A key must be a key ID: a pasted key is refused without being repeated.
func callFilter(q url.Values) (CallFilter, int, error) {
	f := CallFilter{Agent: q.Get("agent"), Platform: q.Get("platform_declared"), Ingress: q.Get("ingress"), Model: q.Get("model"),
		Server: q.Get("server"), Tool: q.Get("tool"), Outcome: q.Get("outcome"), Key: q.Get("key"), Identity: q.Get("identity"), Guard: q.Get("guard"), Call: q.Get("call"), Refusal: q.Get("refusal"), Person: strings.TrimSpace(q.Get("person"))}
	if f.Guard != "" && f.Guard != "any" {
		return f, 0, fmt.Errorf("guard is any")
	}
	for _, v := range []string{q.Get("email"), f.Person, f.Agent, f.Platform, f.Model, f.Server, f.Tool, f.Call} {
		if keyShaped.MatchString(v) {
			return f, 0, errKeyValue
		}
	}
	if f.Person != "" && !personIDPattern.MatchString(f.Person) {
		return f, 0, fmt.Errorf("person is a person ID (p- and 24 characters)")
	}
	if !filterValue.MatchString(f.Agent) || !filterValue.MatchString(f.Platform) {
		return f, 0, fmt.Errorf("agent and platform_declared are names (letters, digits, . _ -)")
	}
	if f.Refusal != "" && f.Refusal != "any" && !slices.Contains(controller.RefusalCodes, f.Refusal) {
		return f, 0, fmt.Errorf("refusal is any or one of %s", strings.Join(controller.RefusalCodes, ", "))
	}
	if f.Ingress != "" && f.Ingress != "private" && f.Ingress != "public" {
		return f, 0, fmt.Errorf("ingress is private or public")
	}
	for _, v := range []string{f.Model, f.Server, f.Tool, f.Call} {
		if !callName(v) {
			return f, 0, fmt.Errorf("model, server, tool and call are at most 200 characters, without control characters")
		}
	}
	if !slices.Contains([]string{"", "allowed", "refused", "failed", "would-refuse"}, f.Outcome) {
		return f, 0, fmt.Errorf("outcome is allowed, refused, failed or would-refuse")
	}
	if f.Key != "" && !keyID.MatchString(f.Key) {
		return f, 0, errKeyValue
	}
	id, ok := identities[f.Identity]
	if !ok {
		return f, 0, fmt.Errorf("identity is key, service-account or jwt")
	}
	f.Identity = id
	f.CallsOnly = q.Get("protocol") == "false"
	limit := defaultCallLimit
	for name, dst := range map[string]*int{"limit": &limit, "offset": &f.Offset} {
		if v := q.Get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || (name == "limit" && (n < 1 || n > maxCallLimit)) || (name == "offset" && n > 1_000_000) {
				return f, 0, fmt.Errorf("limit is 1 to %d and offset is 0 or more", maxCallLimit)
			}
			*dst = n
		}
	}
	return f, limit, nil
}

func period(r *http.Request) (time.Time, time.Time, error) {
	parse := func(v string, def time.Time) (time.Time, error) {
		if v == "" {
			return def, nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t, nil
		}
		return time.Parse("2006-01-02", v)
	}
	to, err := parse(r.URL.Query().Get("to"), time.Now().Add(time.Minute))
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("to: use 2026-03-31 or RFC 3339")
	}
	from, err := parse(r.URL.Query().Get("from"), to.AddDate(0, 0, -30))
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("from: use 2026-03-01 or RFC 3339")
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("from must be before to")
	}
	return from, to, nil
}

func (a *Audit) register(mux *http.ServeMux, admin func(func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc) {
	mux.HandleFunc("GET /api/audit/gaps", admin(a.gaps))
	mux.HandleFunc("GET /api/audit", admin(func(w http.ResponseWriter, r *http.Request, s Session) {
		q := r.URL.Query()
		email, invalid, approvals, refusals, tests := q.Get("email"), q.Get("invalidKey"), q.Get("approvals"), q.Get("refusals"), q.Get("tests")
		f, limit, err := callFilter(q)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		narrowed := f != CallFilter{Offset: f.Offset, CallsOnly: f.CallsOnly} // any filter besides paging and protocol messages
		if (refusals != "" || approvals != "" || invalid != "" || tests != "") && (q.Has("limit") || q.Has("offset")) {
			writeErr(w, http.StatusBadRequest, "limit and offset are for the search of calls; the other searches show the newest 1000")
			return
		}
		if tests != "" {
			if tests != "true" || refusals != "" || approvals != "" || invalid != "" || narrowed {
				writeErr(w, http.StatusBadRequest, "give tests=true, with an optional email")
				return
			}
		} else if refusals != "" {
			if refusals != "true" || approvals != "" || invalid != "" || narrowed {
				writeErr(w, http.StatusBadRequest, "give refusals=true, with an optional email")
				return
			}
		} else if approvals != "" {
			if approvals != "true" || invalid != "" || narrowed {
				writeErr(w, http.StatusBadRequest, "give approvals=true, with an optional email")
				return
			}
		} else if invalid != "" {
			if invalid != "true" || narrowed || email != "" {
				writeErr(w, http.StatusBadRequest, "give invalidKey=true alone")
				return
			}
		}
		from, to, err := period(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if tests != "" { // presses of the console test buttons, the refused ones too; email narrows to one person's
			list, err := a.TestPresses(r.Context(), email, from, to, 1000)
			if err != nil {
				storeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"tests": list, "email": email, "from": from, "to": to, "limited": len(list) == 1000})
			return
		}
		if refusals != "" { // refused sign-ins, console requests, device sign-ins and key creations; email narrows to one person's
			list, err := a.Refusals(r.Context(), email, from, to, 1000)
			if err != nil {
				storeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"refusals": list, "email": email, "from": from, "to": to, "limited": len(list) == 1000})
			return
		}
		if approvals != "" { // MCP app requests, decisions and refused attempts; email narrows to one person's
			events, err := a.AppEvents(r.Context(), email, from, to, 1000)
			if err != nil {
				storeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"approvals": true, "email": email, "from": from, "to": to, "events": events, "limited": len(events) == 1000})
			return
		}
		if invalid != "" {
			calls, err := a.InvalidKeyCalls(r.Context(), from, to, 1000)
			if err != nil {
				storeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"invalidKey": true, "from": from, "to": to, "calls": calls, "limited": len(calls) == 1000})
			return
		}
		calls, err := a.Calls(r.Context(), email, from, to, limit, f)
		if err != nil {
			storeErr(w, err)
			return
		}
		// The total is for the page's count line; if only the count fails, the calls are still right, so they are returned
		// (total null) and the failure is logged.
		var total any
		more := len(calls) == limit
		if n, err := a.CountCalls(r.Context(), email, from, to, f); err != nil {
			slog.Warn("audit count failed", "err", err)
		} else {
			total, more = n, n > uint64(f.Offset+len(calls))
		}
		if owner := a.agentOwnerNow(r.Context()); owner != nil {
			for i := range calls {
				calls[i].AgentOwnerNow = owner(calls[i].Agent)
			}
		}
		a.addKeyAgents(r.Context(), calls)
		// When the address in the email filter had more than one person, the page offers the current person and the former
		// person (the random person IDs only; never a provider account ID).
		people := []AuditPerson{}
		if email != "" && a.People != nil {
			if ps, perr := a.People(r.Context(), email); perr != nil {
				slog.Warn("audit: the persons of the address could not be read", "err", perr)
			} else {
				people = auditPeopleView(ps)
			}
		}
		// limited: more calls match than this answer holds (the next page, or a narrower period).
		writeJSON(w, http.StatusOK, map[string]any{"email": email, "agent": f.Agent, "platform_declared": f.Platform, "ingress": f.Ingress,
			"model": f.Model, "server": f.Server, "tool": f.Tool, "call": f.Call, "outcome": f.Outcome, "key": f.Key, "identity": q.Get("identity"),
			"person": f.Person, "people": people, "from": from, "to": to, "calls": calls, "total": total, "limit": limit, "offset": f.Offset, "limited": more})
	}))
	// Deprecated since 0.7.0 (docs/usage.md): GET /api/usage/summary answers the same question and more. It stays one release.
	mux.HandleFunc("GET /api/usage", admin(func(w http.ResponseWriter, r *http.Request, _ Session) {
		w.Header().Set("Deprecation", "true")
		w.Header().Set("Link", `</api/usage/summary>; rel="successor-version"`)
		from, to, err := period(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		var prices map[string]v1.ModelPrice
		if a.Prices != nil {
			prices = a.Prices(r.Context())
		}
		u, err := a.Usage(r.Context(), from, to, prices)
		if err != nil {
			storeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "usage": u})
	}))
	mux.HandleFunc("GET /api/usage/summary", admin(a.usageSummary))
	mux.HandleFunc("GET /api/usage/breakdown", admin(a.usageBreakdown))
	mux.HandleFunc("GET /api/savings", admin(a.savings))
}

// storeErr reports a failed ClickHouse query with its cause (admins only see these pages), so an
// empty page is never mistaken for "no calls".
func storeErr(w http.ResponseWriter, err error) {
	slog.Error("audit store", "err", err)
	writeErr(w, http.StatusBadGateway, "the audit store (ClickHouse) did not answer, so no results are shown: "+err.Error())
}
