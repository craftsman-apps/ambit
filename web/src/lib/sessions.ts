// The Sessions list and the Session replay (0.8.0, P3). Types of GET /api/sessions and GET /api/sessions/{group}/{value}/{start}
// (docs/audit.md#sessions-experimental) and the pure rules of the two pages: what the address says, how a number becomes a bar,
// and the words for a step. The pages show metadata only: there is no content in these answers. Relative imports end in .ts
// because `node --test` cannot resolve the @/ alias.
import { keyShaped } from "./usage.ts";
import { guardText, injectionTag, limitText, refusalText, withheldText } from "./audit-call.ts";

// ---- The answers of the API ----

export type SessionRow = {
  group: string; value: string; address: string; actorKind: "agent" | "key" | "person" | "none" | string; start: string; end: string;
  steps: number; modelCalls: number; toolCalls: number; refused: number; failed: number; tokens: number; servers: string[]; models: string[];
  source: "client" | "mcp" | "" | string;
  captured?: boolean; // content was stored for this call (one meaning in P2, P6 and P7); on a session, for at least one of its calls. Absent today: no lock is drawn
  // The card fields (0.8.0 P3, additive in the API): the token split, the entrance, who the agent is, the client program, what the guard did and
  // the calls over the time of the session. An older console does not send them: readCard fills the empty values.
  inputTokens?: number; outputTokens?: number; ingress?: "private" | "public" | string;
  agent?: string; agentMode?: "itself" | "person" | "" | string; person?: string; platform?: string; clientProgram?: "claude-code" | "opencode" | "codex" | "" | string;
  guard?: SessionGuard; calls?: number[];
};
export type SessionGuard = { masked: number; withheld: number; injection: number; compressed: number };
export type SessionsAnswer = {
  period: { from: string; to: string }; by: string; outcome: string; limit: number; offset: number; hasMore: boolean; since: string; filling: boolean; sessions: SessionRow[];
  cardFieldsMissing?: boolean; // the console could not read the card fields of this page (who, guard counts, calls over time): the cards do not show them
};
export type StepGuard = {
  masking?: { count: number }; withheld?: { reason: string }; injection?: { action: string; rules: string[] };
  compression?: { mode: string; bytesIn: number; bytesOut: number };
};
export type Step = {
  time: string; kind: "llm" | "mcp" | "other" | string; actor: string; actorKind: string; email: string; keyId: string; agent: string; identity: string; ingress: string;
  clientSession: string; sessionSource: string; provider: string; model: string; router: string; server: string; tool: string;
  outcome: "ok" | "refused" | "failed" | "would-refuse" | "other" | string; refusal: string; limit: string; status: string; mcpErrorCode: number; promptGuard: string;
  durationMs: number; inputTokens: number; outputTokens: number; requestBytes: number; callId: string; spanId: string; inSession?: boolean; guard?: StepGuard;
  captured?: boolean; // content was stored for this call (P5, P6, P7)
  captureWindow?: string; // the window that holds the content (only when captured)
};
export type SessionAnswer = { group: string; value: string; start: string; end: string; all: boolean; truncated: boolean; steps: Step[] };

// ---- The list's address ----

export const GROUPS = [["agent-run", "Agent run"], ["person", "Person"], ["agent", "Agent"], ["key", "Key"], ["provider", "Provider"], ["server", "Server"], ["tool", "Tool"], ["client-session", "Client session"]] as const;
export type Group = (typeof GROUPS)[number][0];
export const PERIODS = [["24h", "Last 24 hours"], ["7d", "Last 7 days"], ["30d", "Last 30 days"]] as const;
export type Period = (typeof PERIODS)[number][0];
export const OUTCOMES = [["any", "All"], ["refused", "Refused"], ["failed", "Failed"]] as const;
export type Outcome = (typeof OUTCOMES)[number][0];
export const PAGE = 50;
export const isGroup = (v: unknown): v is Group => GROUPS.some(([g]) => g === v);
export const groupLabel = (g: string) => GROUPS.find(([v]) => v === g)?.[1] ?? g;
// Provider, server and tool are not in the sort order of the table: the API reads at most 7 days for them.
export const isWide = (g: Group) => g === "provider" || g === "server" || g === "tool";

// server, tool, model and reason are the filter of one step (a card row opens the list with them): a session is listed when ONE of its steps has the
// outcome and all of them. from and to are whole UTC days ([from, to), YYYY-MM-DD) that a card row sets so the list counts the days the card counted;
// they replace the period until the person chooses a period.
export type ListState = { period: Period; by: Group; outcome: Outcome; q: string; page: number; server: string; tool: string; model: string; reason: string; from: string; to: string };
export const DEFAULTS: ListState = { period: "24h", by: "agent-run", outcome: "any", q: "", page: 1, server: "", tool: "", model: "", reason: "", from: "", to: "" };
export const STEP_FILTERS = ["server", "tool", "model", "reason"] as const;
const DAY = /^\d{4}-\d{2}-\d{2}$/;
const REASON = /^(none|[a-z][a-z-]{0,39})$/;
const DAY_MS = 86_400_000;
// Days of a from/to pair, or 0 when it is not a valid pair of days (from before to, both real dates).
export const spanDays = (from: string, to: string) => { const a = Date.parse(from), b = Date.parse(to); return DAY.test(from) && DAY.test(to) && b > a ? Math.round((b - a) / DAY_MS) : 0; };
const MAX_PAGE = 20_000; // the API's offset ends at 1,000,000

// What the address says. A part that is not valid is dropped and named in `notes`, so a link never sends it on. A search text that
// looks like a key is never kept: a key in a link would leak into the history and the logs.
export function readList(given: Record<string, string | undefined>): { state: ListState; notes: string[] } {
  const notes: string[] = [];
  const s: ListState = { ...DEFAULTS };
  const { period, by, outcome, q, page, from, to } = given;
  if (period !== undefined) { if (PERIODS.some(([p]) => p === period)) s.period = period as Period; else notes.push("The period in the address is not valid, so the last 24 hours are shown."); }
  if (by !== undefined) { if (isGroup(by)) s.by = by; else notes.push("The grouping in the address is not valid, so sessions are grouped by agent run."); }
  if (outcome !== undefined) { if (OUTCOMES.some(([o]) => o === outcome)) s.outcome = outcome as Outcome; else notes.push("The outcome in the address is not valid, so all sessions are shown."); }
  if (q !== undefined && q !== "") {
    if (keyShaped(q)) notes.push("A key value was in the address. It was removed: a key is never accepted here.");
    else if (q.length > 200 || /[\u0000-\u001f\u007f]/.test(q)) notes.push("The search text in the address is not valid (at most 200 characters, no control characters), so it was removed.");
    else s.q = q;
  }
  for (const k of STEP_FILTERS) {
    const v = given[k];
    if (v === undefined || v === "") continue;
    if (keyShaped(v)) notes.push("A key value was in the address. It was removed: a key is never accepted here.");
    else if (v.length > 200 || /[\u0000-\u001f\u007f]/.test(v) || (k === "reason" && !REASON.test(v))) notes.push(`The ${k} in the address is not valid, so it was removed.`);
    else s[k] = v;
  }
  if (from !== undefined || to !== undefined) {
    if (spanDays(from ?? "", to ?? "") > 0) { s.from = from!; s.to = to!; } else notes.push("The days in the address are not valid (from and to are two dates, 2026-12-01 and 2026-12-08), so the period is used.");
  }
  if (page !== undefined) { const n = Math.floor(Number(page)); if (n >= 1 && n <= MAX_PAGE) s.page = n; else notes.push("The page in the address is not valid, so the first page is shown."); }
  if (s.from && isWide(s.by) && spanDays(s.from, s.to) > 7) { s.from = ""; s.to = ""; notes.push(`Sessions grouped by ${groupLabel(s.by).toLowerCase()} cover at most 7 days, so the days in the address were removed.`); }
  if (isWide(s.by) && s.period === "30d") { s.period = "7d"; notes.push(`Sessions grouped by ${groupLabel(s.by).toLowerCase()} cover at most 7 days, so the last 7 days are shown.`); }
  return { state: s, notes };
}
// The address of a state: only what differs from the defaults, so a link carries nothing else.
export function listSearch(s: ListState): Record<string, string | undefined> {
  return { period: s.period === DEFAULTS.period ? undefined : s.period, by: s.by === DEFAULTS.by ? undefined : s.by, outcome: s.outcome === DEFAULTS.outcome ? undefined : s.outcome,
    q: s.q || undefined, page: s.page > 1 ? String(s.page) : undefined, server: s.server || undefined, tool: s.tool || undefined, model: s.model || undefined, reason: s.reason || undefined,
    from: s.from || undefined, to: s.to || undefined };
}
// The part of the request that says when and which steps: the days when a card row set them, else the period.
function whenAndWhich(s: ListState, p: URLSearchParams) {
  if (s.from) { p.delete("period"); p.set("from", s.from); p.set("to", s.to); }
  for (const k of STEP_FILTERS) if (s[k]) p.set(k, s[k]);
}
export function listQuery(s: ListState, extra: Record<string, string> = {}): string {
  const p = new URLSearchParams({ period: s.period, by: s.by, outcome: s.outcome, limit: String(PAGE), offset: String((s.page - 1) * PAGE), ...extra });
  if (s.q) p.set("q", s.q);
  whenAndWhich(s, p);
  return p.toString();
}

// ---- The replay's address ----
// The page address is the API address without "/api": /sessions/<group>/<value>/<start>. The value is base64url text without padding
// (the empty value is "_"), so a person's email with + or @ or /, or any Unicode, is one safe path segment. It is never a key (a key ID is allowed).

const START = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?Z$/;
export const pageAddress = (apiAddress: string) => apiAddress.replace(/^\/api/, "");
export type Replay = { group: Group; seg: string; value: string; start: string };
// null with a reason when the address is not a session address. The value is decoded here only to refuse a key and to name the actor.
export function readReplay(group: string, seg: string, start: string): { replay: Replay } | { problem: string } {
  if (!isGroup(group)) return { problem: "This address does not name a kind of session. Open the session from the Sessions list." };
  if (!START.test(start) || Number.isNaN(Date.parse(start))) return { problem: "This address has no valid start time. Open the session from the Sessions list." };
  const value = decodeValue(seg);
  if (value === undefined) return { problem: "This address does not hold a valid name. Open the session from the Sessions list." };
  if (keyShaped(value)) return { problem: "A key value is never accepted in an address. Open the session from the Sessions list." };
  return { replay: { group, seg, value, start } };
}
export function decodeValue(seg: string): string | undefined {
  if (seg === "_") return "";
  if (!/^[A-Za-z0-9_-]+$/.test(seg)) return undefined;
  try {
    const b = atob(seg.replace(/-/g, "+").replace(/_/g, "/"));
    return new TextDecoder("utf-8", { fatal: true }).decode(Uint8Array.from(b, (c) => c.charCodeAt(0)));
  } catch { return undefined; }
}
export const replayApi = (r: Replay, all: boolean) => `/api/sessions/${r.group}/${r.seg}/${r.start}?all=${all ? 1 : 0}`;
// "All calls of this agent in this time" is on unless the address says all=0 (P0: Codex and opencode send their session ID only on
// model calls, so the model calls and the tool calls of one run are two sessions; the switch shows them together).
export const readAll = (v: unknown) => v !== "0";

// ---- Numbers into bars ----
// A bar is scaled to a stated maximum, and its exact number is always written next to it. Zero is an empty bar; a value above zero
// is never drawn thinner than one pixel (the CSS min-width); the maximum is the full bar; a maximum of zero or less is an empty bar.
export function barPercent(value: number, max: number): number {
  if (!(value > 0) || !(max > 0)) return 0;
  return Math.min(100, (value / max) * 100);
}
// The same on a log scale, for a time taken: 3 ms and 3 s both stay visible. log(1 + x) keeps 0 ms at zero.
export function logPercent(value: number, max: number): number {
  if (!(value > 0) || !(max > 0)) return 0;
  return Math.min(100, (Math.log1p(value) / Math.log1p(max)) * 100);
}
// The width of one step in the strip: from 1 (the shortest step of the session) to 4 (the longest), on a log scale. All steps equal: 2.5.
export function stripWeight(ms: number, min: number, max: number): number {
  if (!(max > min) || !(ms > 0)) return max > min ? 1 : 2.5;
  const lo = Math.max(1, min);
  if (!(max > lo)) return 2.5;
  return 1 + 3 * Math.min(1, Math.max(0, Math.log(Math.max(ms, lo) / lo) / Math.log(max / lo)));
}

// ---- Words and numbers ----

export const num = (n: number) => n.toLocaleString("en-US");
// "37 min 35 s", "2.4 s", "410 ms", "3 ms". Seconds are rounded to one place under 10 s.
export function took(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)} ms`;
  const s = ms / 1000;
  if (s < 10) return `${(Math.round(s * 10) / 10).toString()} s`;
  if (s < 60) return `${Math.round(s)} s`;
  return length(ms);
}
// A session's length: "11 min", "37 min 35 s", "2 h 5 min", "less than 1 s".
export function length(ms: number): string {
  const t = Math.round(ms / 1000);
  if (t < 1) return ms > 0 ? "under 1 s" : "0 s";
  if (t < 60) return `${t} s`;
  const m = Math.floor(t / 60), sec = t % 60;
  if (m < 60) return sec ? `${m} min ${sec} s` : `${m} min`;
  const h = Math.floor(m / 60), mm = m % 60;
  return mm ? `${h} h ${mm} min` : `${h} h`;
}
// The API's time has nanoseconds: Date keeps milliseconds, which is enough to show and to subtract.
export const ms = (t: string) => Date.parse(t);
export const utcDay = (t: string) => t.slice(0, 10);
export const utcClock = (t: string) => t.slice(11, 19);
// "2026-12-07 09:14:02 → 09:51:37" (the day of the end is added when it is another day).
export const range = (a: string, b: string) => `${utcDay(a)} ${utcClock(a)} → ${utcDay(b) === utcDay(a) ? "" : utcDay(b) + " "}${utcClock(b)}`;
// "+03:12" from the start of the session; "-00:20" for a call of the same agent before it (the switch "all calls").
export function sinceStart(t: string, start: string): string {
  const d = Math.round((ms(t) - ms(start)) / 1000);
  const a = Math.abs(d), h = Math.floor(a / 3600), m = Math.floor((a % 3600) / 60), s = a % 60;
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d < 0 ? "-" : "+"}${h ? `${p(h)}:` : ""}${p(m)}:${p(s)}`;
}

// How the session was joined: "client" is the session ID of the agent program; the API does not say which program. An MCP session is the
// gateway's own. No ID: cut by a gap of 30 minutes.
// The words of the session source. The client program is one of three fixed words that the gateway chose from the header that carried the ID;
// any other value is not shown as a program (the API text is never trusted to be a name).
const programWords: Record<string, string> = { "claude-code": "Claude Code", opencode: "opencode", codex: "Codex" };
export const programName = (p?: string) => (p && Object.hasOwn(programWords, p) ? programWords[p] : "");
export const sourceWords = (s: string, program?: string) => (s === "client" ? `${programName(program) || "Client"} session` : s === "mcp" ? "MCP session" : "30-minute gap");
export const kindWords: Record<string, string> = { agent: "Agent", key: "Key", person: "Person", none: "Unknown caller" };
// Who made the calls. An agent says whom it acts for: itself, or the person that it works for.
export function whoWords(r: Pick<SessionRow, "actorKind" | "agentMode" | "person">): string {
  if (r.actorKind !== "agent") return kindWords[r.actorKind] ?? r.actorKind;
  if (r.agentMode === "itself") return "Agent (acts as itself)";
  if (r.agentMode === "person") return r.person ? `Agent for ${r.person}` : "Agent for a person";
  return "Agent";
}
// The card's fields with the empty value for what an older API does not send, so the page never reads a missing number.
export const BUCKETS = 12;
export function readCard(r: SessionRow) {
  const input = Number(r.inputTokens ?? 0), output = Number(r.outputTokens ?? 0);
  const split = r.inputTokens !== undefined || r.outputTokens !== undefined;
  const g = r.guard ?? null; // no counts (an older console, or the card fields could not be read) is not "the guard did nothing"
  const calls = Array.isArray(r.calls) && r.calls.length === BUCKETS ? r.calls.map((n) => Math.max(0, Number(n) || 0)) : null;
  return { input, output, split, ingress: r.ingress === "public" || r.ingress === "private" ? r.ingress : "", guard: g, calls };
}
export const guardWords = (g: SessionGuard | null): string[] => !g ? [] : [
  g.masked > 0 && `${g.masked.toLocaleString("en-US")} ${g.masked === 1 ? "call" : "calls"} masked`,
  g.withheld > 0 && `${g.withheld.toLocaleString("en-US")} ${g.withheld === 1 ? "call" : "calls"} withheld`,
  g.injection > 0 && `${g.injection.toLocaleString("en-US")} ${g.injection === 1 ? "call" : "calls"} with an injection found`,
  g.compressed > 0 && `${g.compressed.toLocaleString("en-US")} ${g.compressed === 1 ? "call" : "calls"} compressed`,
].filter((x): x is string => !!x);
// A group value of "" has no name: say what is missing, in words.
const noValue: Record<string, string> = { "agent-run": "Unknown caller", person: "No person", agent: "No agent", key: "No key", provider: "No provider", server: "No server", tool: "No tool", "client-session": "No client session ID" };
export const valueLabel = (group: string, value: string) => (value.trim() === "" || (group === "tool" && value.trim() === "·") ? noValue[group] ?? "No value" : value);

// ---- A step ----

export const isModel = (s: Step) => s.kind === "llm";
export const isTool = (s: Step) => s.kind === "mcp";
export const isRefused = (s: Step) => s.outcome === "refused";
export const isFailed = (s: Step) => s.outcome === "failed";
// The guard acted: it wrote a record for the call (masked places, a withheld result, an injection finding, compression), or the prompt
// guard refused, masked or (audit-only mode) would have refused the request. "allow" and empty mean it did nothing.
export const guardActed = (s: Step) => !!s.guard || (s.promptGuard !== "" && s.promptGuard !== "allow");
export const FILTERS = [["all", "All"], ["model", "Model"], ["tools", "Tools"], ["refused", "Refused"], ["guard", "Guard"]] as const;
export type StepFilter = (typeof FILTERS)[number][0];
export const matches = (f: StepFilter, s: Step) => f === "all" || (f === "model" ? isModel(s) : f === "tools" ? isTool(s) : f === "refused" ? isRefused(s) : guardActed(s));
export const counts = (steps: Step[]): Record<StepFilter, number> => ({ all: steps.length, model: steps.filter(isModel).length, tools: steps.filter(isTool).length,
  refused: steps.filter(isRefused).length, guard: steps.filter(guardActed).length });

export const stepKind = (s: Step) => (isModel(s) ? "Model" : isTool(s) ? "Tool" : "Other");
// "openai/gpt-4.1-mini" for a model call (the provider is the part before the slash), "github · create_pull_request" for a tool call.
export const stepWhat = (s: Step) => (isTool(s) ? [s.server, s.tool].filter(Boolean).join(" · ") || "Tool call" : s.model || "Model request");
// "OK", "Refused · 403", "Failed · MCP error -32603", "Failed · 502".
export function outcomeWords(s: Step): string {
  const code = s.mcpErrorCode ? `MCP error ${s.mcpErrorCode}` : s.status && s.status !== "0" ? s.status : "";
  if (s.outcome === "ok") return "OK";
  if (s.outcome === "refused") return `Refused${s.promptGuard === "reject" ? " · guard" : code ? ` · ${code}` : ""}`;
  if (s.outcome === "failed") return `Failed${code ? ` · ${code}` : ""}`;
  if (s.outcome === "would-refuse") return "Would be refused (audit-only mode)";
  return "Other";
}
// The plain-words reason of a refused step: the code the gateway wrote, else the rule or limit of the guard or the budget.
export function refusalWords(s: Step): string | undefined {
  if (s.outcome !== "refused" && s.outcome !== "would-refuse") return undefined;
  if (s.refusal) return refusalText[s.refusal] ?? s.refusal;
  if (s.limit) return `${limitText(s)} was reached`;
  if (s.promptGuard === "reject") return "The prompt guard refused the request";
  if (s.guard?.injection?.action === "rejected") return `The injection guard refused the result${s.guard.injection.rules.length ? `: ${s.guard.injection.rules.join(", ")}` : ""}`;
  return undefined;
}
// Why the guard withheld a result, in words (the same as the Audit page).
export const withheldWords = (reason: string) => withheldText[reason] ?? `The guard withheld the result (${reason}).`

// Guard badges of a step: short words, each a fact the API gave (counts and names, never content).
export function guardBadges(s: Step): string[] {
  const g = s.guard, out: string[] = [];
  if (s.promptGuard && s.promptGuard !== "allow") out.push(`prompt guard: ${(Object.hasOwn(guardText, s.promptGuard) ? guardText[s.promptGuard] : s.promptGuard).toLowerCase()}`);
  if (g?.masking) out.push(`${g.masking.count} masked`);
  if (g?.withheld) out.push(`withheld: ${g.withheld.reason}`);
  if (g?.injection) out.push((Object.hasOwn(injectionTag, g.injection.action) ? injectionTag[g.injection.action as keyof typeof injectionTag].text : `injection ${g.injection.action}`));
  if (g?.compression) out.push("compressed");
  return out;
}

// One key for each step, for the list of the timeline: the same step has the same key when the filter or the switch changes the list (the
// index would move it), so a panel that is open inside a step (P6) stays open. A call ID or span ID names it; steps that have neither and the
// same time (the time has nanoseconds) are told apart by their order among the same.
export function stepKeys(steps: Step[]): string[] {
  const seen = new Map<string, number>();
  return steps.map((s) => {
    const base = `${s.time}|${s.kind}|${s.callId}|${s.spanId ?? ""}`;
    const n = seen.get(base) ?? 0;
    seen.set(base, n + 1);
    return n ? `${base}#${n}` : base;
  });
}

// ---- The strip: every step is one segment, in order ----
// With more steps than segments a segment is a run of steps: refused outranks failed outranks the kind that most of its steps have.
export type Seg = { from: number; to: number; weight: number; tone: "model" | "tool" | "bad" | "warn" | "quiet"; title: string };
export const STRIP_MAX = 120;
export function strip(steps: Step[], max = STRIP_MAX): Seg[] {
  if (steps.length === 0) return [];
  const per = Math.ceil(steps.length / max);
  const ds = steps.map((s) => s.durationMs).filter((d) => d > 0);
  const lo = ds.length ? Math.min(...ds) : 0, hi = ds.length ? Math.max(...ds) : 0;
  const out: Seg[] = [];
  for (let i = 0; i < steps.length; i += per) {
    const run = steps.slice(i, i + per);
    const refused = run.filter(isRefused).length, failed = run.filter(isFailed).length, models = run.filter(isModel).length, tools = run.filter(isTool).length;
    const tone = refused ? "bad" : failed ? "warn" : models >= tools && models > 0 ? "model" : tools > 0 ? "tool" : "quiet";
    const weight = run.reduce((t, s) => t + stripWeight(s.durationMs, lo, hi), 0) / run.length;
    const label = run.length === 1 ? `Step ${i + 1} · ${stepKind(run[0]).toLowerCase()} · ${took(run[0].durationMs)} · ${outcomeWords(run[0])}`
      : `Steps ${i + 1} to ${i + run.length} · ${models} model, ${tools} tool${refused ? `, ${refused} refused` : ""}${failed ? `, ${failed} failed` : ""}`;
    out.push({ from: i, to: i + run.length - 1, weight, tone, title: label });
  }
  return out;
}

// ---- Moving between the two pages ----
// "/api/sessions/<group>/<value>/<start>" (the list's `address`) as the parameters of the page route.
export function replayParams(address: string): { group: string; value: string; start: string } {
  const [, , , group = "", value = "", start = ""] = address.split("/");
  return { group, value, start };
}
// The list's own filters as a CSV request: every row of them up to the API's limit (10,000).
export function csvQuery(s: ListState): string {
  const p = new URLSearchParams({ period: s.period, by: s.by, outcome: s.outcome, format: "csv" });
  if (s.q) p.set("q", s.q);
  whenAndWhich(s, p);
  return p.toString();
}
