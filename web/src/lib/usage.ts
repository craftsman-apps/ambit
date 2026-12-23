// The Usage page's rules (issue #494): the address (period, compare, filters, tabs), the requests to
// GET /api/usage/summary and /api/usage/breakdown, the tiles, and the stacked daily chart. Pure functions with no browser
// and no React, so scripts/usage.test.mjs runs them. The API is described in docs/usage.md.
import { compact, trend } from "./overview.ts";
import { usd } from "./savings.ts";

// ---- What the API answers ----

export type Totals = {
  requests: number; refused: number; failed: number; wouldRefuse: number; inputTokens: number; outputTokens: number; cachedInputTokens: number; callsWithoutCounts?: number;
  durationMs: number; unpricedTokens: number; cost?: number;
};
export type DayRow = Totals & { day: string; kind: string };
export type ModelDayRow = Totals & { day: string; model: string };
export type Period = { from: string; to: string; totals: Totals; daily: DayRow[]; models: ModelDayRow[]; unpricedModels: string[] };
// `to` is not included (docs/usage.md): the last day of the period is the day before it.
export type Summary = Period & { summary: true; days: number; countedSince: string; filters: string; costNote: string; previous?: Period };
// The old answer, when the summary table does not exist yet: LLM requests per group and day.
export type OldRow = { day: string; group: string; requests: number; inputTokens: number; outputTokens: number; cost?: number; unpricedModels?: string[] };
export type Fallback = { summary: false; note: string; from: string; to: string; usage: OldRow[] };
export type SummaryAnswer = Summary | Fallback;
export type BreakdownRow = Totals & { name: string; server?: string; other?: boolean; priced?: boolean };
export type Breakdown = { by: string; from: string; to: string; countedSince: string; filters: string; top: number; names: number; rows: BreakdownRow[]; costNote: string };

// ---- The address ----

export const FILTERS = ["group", "email", "model", "server", "tool", "outcome", "key", "agent", "ingress", "identity", "platform"] as const;
export type FilterName = (typeof FILTERS)[number];
export const FILTER_LABELS: Record<FilterName, string> = { group: "Group", email: "Person", model: "Model", server: "MCP server", tool: "Tool", outcome: "Outcome", key: "Key", agent: "Agent", ingress: "Entrance", identity: "Called with", platform: "Platform" };
export const OUTCOMES: [string, string][] = [["allowed", "OK"], ["refused", "Refused"], ["failed", "Failed"], ["would-refuse", "Would be refused (audit mode)"]];
export const INGRESS: [string, string][] = [["private", "Private"], ["public", "Public"]];
// The values of the identity filter and their words are the Audit page's ("Called with").
export const IDENTITIES: [string, string][] = [["service-account", "Service accounts"], ["key", "Personal and agent keys"], ["jwt", "Sign-in tokens"]];

export const PRESETS = [["24h", "24 h"], ["7d", "7 d"], ["30d", "30 d"]] as const;
export type PresetId = (typeof PRESETS)[number][0];
export const WHO = [["person", "Person"], ["group", "Group"], ["key", "Key"], ["agent", "Agent"], ["ingress", "Entrance"]] as const;
export type WhoBy = (typeof WHO)[number][0];
export const MCP = [["server", "Server"], ["tool", "Tool"]] as const;
export type McpBy = (typeof MCP)[number][0];
export const MAX_DAYS = 1100;

export type UsageSearch = Partial<Record<"period" | "from" | "to" | "compare" | "who" | "mcp" | FilterName, string>>;
export const SEARCH_KEYS = ["period", "from", "to", "compare", "who", "mcp", ...FILTERS] as const;
export const usageSearch = (s: Record<string, unknown>): UsageSearch =>
  Object.fromEntries(SEARCH_KEYS.map((k) => [k, typeof s[k] === "string" ? s[k] : undefined])) as UsageSearch;

export type Range = { kind: "preset"; id: PresetId } | { kind: "custom"; from: string; to: string }; // custom: both days included
export type UsageState = { range: Range; compare: boolean; filters: Partial<Record<FilterName, string>>; who: WhoBy; mcp: McpBy; problems: string[] };

const DAY = /^\d{4}-\d{2}-\d{2}$/;
export const validDay = (v?: string): v is string => {
  const t = v && DAY.test(v) ? new Date(`${v}T00:00:00Z`) : null;
  return !!t && !isNaN(t.getTime()) && t.toISOString().slice(0, 10) === v; // 2026-02-30 is not a day
};
export const addDays = (day: string, n: number) => { const d = new Date(`${day}T00:00:00Z`); d.setUTCDate(d.getUTCDate() + n); return d.toISOString().slice(0, 10); };
export const dayCount = (from: string, to: string) => Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 864e5) + 1; // both included

// A key's secret, wherever it is in a value: no field takes one (the same check as Audit and the API).
export const keyShaped = (v?: string) => !!v && /ambit_[0-9A-Za-z]{10,}/.test(v);
const KEY_ID = /^[a-z2-7]{12}$/;
const AGENT = /^[a-z0-9._-]{1,64}$/;
// The API allows 200 bytes (UTF-8) and no control character of any kind.
const text = (v: string) => new TextEncoder().encode(v).length <= 200 && !/\p{Cc}/u.test(v);

// Why a filter value is not accepted, or "" when it is. The page says it next to the field; the same words explain a bad address.
export function filterProblem(name: FilterName, v: string): string {
  if (keyShaped(v)) return "A key value is never accepted here. Pick the key by name.";
  if (v === "") return "Give a value.";
  if (name === "key") return KEY_ID.test(v) ? "" : "A key is a key ID. Pick the key by name.";
  if (name === "agent" || name === "platform") return AGENT.test(v) ? "" : `${name === "agent" ? "An agent name" : "A platform"} has letters, digits, dots, underscores and hyphens (at most 64).`;
  if (name === "ingress") return INGRESS.some(([x]) => x === v) ? "" : "The entrance is private or public.";
  if (name === "identity") return IDENTITIES.some(([x]) => x === v) ? "" : "Called with is a service account, a key or a sign-in token.";
  if (name === "outcome") return OUTCOMES.some(([x]) => x === v) ? "" : "The outcome is OK, refused, failed or would be refused.";
  return text(v) ? "" : "A value has at most 200 bytes (a letter outside A to Z takes 2 to 4) and no control characters.";
}

// What the address says. A part of it that is not valid is dropped and named in `problems`, so the page never shows
// figures for a period or filter the person did not mean.
export function readSearch(s: UsageSearch): UsageState {
  const problems: string[] = [];
  let range: Range = { kind: "preset", id: "30d" };
  if (s.from !== undefined || s.to !== undefined) {
    if (validDay(s.from) && validDay(s.to) && s.from <= s.to && dayCount(s.from, s.to) <= MAX_DAYS) range = { kind: "custom", from: s.from, to: s.to };
    else problems.push(`The dates in the address are not a period (from and to are days like 2026-12-01, from is not after to, at most ${MAX_DAYS.toLocaleString("en-US")} days). The last 30 days are shown.`);
  } else if (s.period !== undefined) {
    const p = PRESETS.find(([id]) => id === s.period);
    if (p) range = { kind: "preset", id: p[0] };
    else problems.push("The period in the address is not 24h, 7d or 30d. The last 30 days are shown.");
  }
  const filters: UsageState["filters"] = {};
  for (const name of FILTERS) {
    const v = s[name];
    if (v === undefined || v === "") continue;
    const why = filterProblem(name, v);
    if (why) problems.push(`The ${FILTER_LABELS[name].toLowerCase()} filter in the address was dropped: ${why}`);
    else filters[name] = v;
  }
  return { range, compare: s.compare !== "false", filters, problems,
    who: WHO.find(([id]) => id === s.who)?.[0] ?? "person", mcp: MCP.find(([id]) => id === s.mcp)?.[0] ?? "server" };
}

// The address of a state: only what differs from the default, so a link carries nothing stale.
export function toSearch(st: UsageState): UsageSearch {
  const a: UsageSearch = {};
  if (st.range.kind === "custom") { a.from = st.range.from; a.to = st.range.to; } else if (st.range.id !== "30d") a.period = st.range.id;
  if (!st.compare) a.compare = "false";
  if (st.who !== "person") a.who = st.who;
  if (st.mcp !== "server") a.mcp = st.mcp;
  for (const f of FILTERS) if (st.filters[f]) a[f] = st.filters[f];
  return a;
}

// The query of the two endpoints. A custom period ends the day after its last day: the API does not include `to`.
export function apiQuery(st: UsageState, extra: Record<string, string> = {}, withCompare = false): string {
  const p = new URLSearchParams(st.range.kind === "custom" ? { from: st.range.from, to: addDays(st.range.to, 1) } : { period: st.range.id });
  for (const f of FILTERS) if (st.filters[f]) p.set(f === "platform" ? "platform_declared" : f, st.filters[f]!); // the API's name for the platform
  if (withCompare && st.compare) p.set("compare", "true");
  for (const [k, v] of Object.entries(extra)) p.set(k, v);
  return p.toString();
}

// The Audit page's address for the same period and filters (#480 names). Audit has no group filter, so a group is left out
// and `groupLeftOut` tells the page to say so. `days` are the UTC days of the answer: from, and the last day included.
export function auditSearchFor(st: UsageState, days: { from: string; to: string }, extra: Partial<Record<FilterName, string>> = {}) {
  const f = { ...st.filters, ...extra };
  const search: Record<string, string> = { from: days.from, to: days.to };
  for (const name of FILTERS) if (name !== "group" && f[name]) search[name] = f[name]!;
  return { search, groupLeftOut: !!f.group };
}

// The days of an answer: its `from`, and the day before `to`.
export const answerDays = (a: { from: string; to: string }) => ({ from: a.from.slice(0, 10), to: addDays(a.to.slice(0, 10), -1) });

// ---- Tiles ----

export type Tone = "neutral" | "better" | "worse";
export type Tile = { id: string; label: string; value: string; sub?: string; change?: { text: string; sr: string; tone: Tone }; outcome?: string; audit?: boolean };

export const duration = (ms: number) => ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)} s`;
export const unpricedShare = (t: Pick<Totals, "unpricedTokens" | "inputTokens" | "outputTokens">) =>
  t.inputTokens + t.outputTokens > 0 ? Math.round((t.unpricedTokens / (t.inputTokens + t.outputTokens)) * 100) : 0;
const avg = (t: Totals) => (t.requests > 0 ? t.durationMs / t.requests : null);

// A change against the previous period: "▲ 12%". more refusals or errors are worse and fewer are better; every other figure
// is neutral (a busier week is not bad). Nothing when the earlier period had none to compare with.
export function change(now: number | null, before: number | null | undefined, kind: "neutral" | "bad-when-up", what: string): Tile["change"] {
  if (now === null || before === null || before === undefined) return undefined;
  const t = trend(now, before);
  if (t === "") return undefined;
  const same = t === "no change";
  const up = now > before;
  const tone: Tone = same || kind === "neutral" ? "neutral" : up ? "worse" : "better";
  return { text: t, tone, sr: same ? `${what}: no change from the previous period` : `${what}: ${up ? "up" : "down"} ${t.slice(2)} from the previous period` };
}

export function tiles(t: Totals, p?: Totals): Tile[] {
  const share = unpricedShare(t);
  const tokens = t.inputTokens + t.outputTokens;
  return [
    { id: "requests", label: "Requests", value: t.requests.toLocaleString("en-US"), sub: "model requests and tool calls",
      change: p && change(t.requests, p.requests, "neutral", "Requests"), audit: true },
    { id: "tokens", label: "Tokens", value: compact(tokens), sub: `${compact(t.inputTokens)} in · ${compact(t.outputTokens)} out`,
      change: p && change(tokens, p.inputTokens + p.outputTokens, "neutral", "Tokens") },
    { id: "cost", label: "Estimated cost", value: t.cost !== undefined ? usd(t.cost) : tokens > 0 ? "No price" : "–",
      sub: share > 0 ? `${share}% of tokens have no price` : t.cost !== undefined ? "at the current model prices" : undefined,
      change: p && change(t.cost ?? null, p.cost, "neutral", "Cost") },
    { id: "refused", label: "Refused", value: t.refused.toLocaleString("en-US"), sub: "by policy", outcome: "refused", audit: true,
      change: p && change(t.refused, p.refused, "bad-when-up", "Refused") },
    { id: "errors", label: "Errors", value: t.failed.toLocaleString("en-US"), sub: "failed calls", outcome: "failed", audit: true,
      change: p && change(t.failed, p.failed, "bad-when-up", "Errors") },
    { id: "time", label: "Average time", value: avg(t) === null ? "–" : duration(avg(t)!), sub: "per request",
      change: p && change(avg(t), avg(p), "neutral", "Average time") },
  ];
}

// ---- The daily chart, stacked by model ----

export type Series = { key: string; label: string; color: string; unpriced: boolean; requests: number; other?: boolean };
const COLORS = ["var(--color-s1)", "var(--color-s2)", "var(--color-s3)", "var(--color-s4)", "var(--color-s5)"];
const OTHER_COLOR = "var(--color-s-other)";
export const SERIES_MAX = COLORS.length;

// The models of the chart: the five with most requests in the period (ties by name), the rest as "Other models". A model
// without a price is marked (hatched in the chart), also inside "Other models".
export function modelSeries(models: ModelDayRow[], unpriced: string[]): Series[] {
  const per = new Map<string, number>();
  for (const m of models) per.set(m.model, (per.get(m.model) ?? 0) + m.requests);
  const sorted = [...per].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  const top: Series[] = sorted.slice(0, SERIES_MAX).map(([name, requests], i) => ({ key: name, label: name, color: COLORS[i], unpriced: unpriced.includes(name), requests }));
  const rest = sorted.slice(SERIES_MAX);
  if (rest.length > 0) top.push({ key: "\u0000other", label: "Other models", color: OTHER_COLOR, unpriced: rest.some(([n]) => unpriced.includes(n)), requests: rest.reduce((n, [, r]) => n + r, 0), other: true });
  return top;
}

export type StackDay = { day: string; total: number; mcp: number; llm: number; rest: number; models: Record<string, number>; prev?: number };
// One entry for each UTC day from `from` for `count` days: the calls by model, the MCP tool calls, and the rest (model-list
// calls, requests that name no model) so the parts always add up to the total. `previous` is the previous period's rows;
// its day k is drawn against this period's day k.
export function stackDays(from: string, count: number, daily: DayRow[], models: ModelDayRow[], series: Series[], previous?: { from: string; daily: DayRow[] }): StackDay[] {
  const inSeries = new Map(series.filter((s) => !s.other).map((s) => [s.key, s]));
  const out: StackDay[] = [];
  for (let k = 0; k < count; k++) {
    const day = addDays(from, k);
    const rows = daily.filter((r) => r.day === day);
    const total = rows.reduce((n, r) => n + r.requests, 0);
    const mcp = rows.filter((r) => r.kind === "mcp").reduce((n, r) => n + r.requests, 0);
    const per: Record<string, number> = Object.create(null); // a model may be called "constructor"
    for (const m of models) if (m.day === day) { const key = inSeries.has(m.model) ? m.model : "\u0000other"; per[key] = (per[key] ?? 0) + m.requests; }
    const byModel = Object.values(per).reduce((n, v) => n + v, 0);
    const prevDay = previous ? addDays(previous.from, k) : undefined;
    out.push({ day, total, mcp, llm: rows.filter((r) => r.kind === "llm").reduce((n, r) => n + r.requests, 0), rest: total - mcp - byModel, models: per,
      prev: previous ? previous.daily.filter((r) => r.day === prevDay).reduce((n, r) => n + r.requests, 0) : undefined });
  }
  return out;
}

// ---- Rows ----

// What a row of a breakdown is called, and the filter a click on it adds. An empty name is a call with no value: a person
// the gateway did not know (a wrong key), or the private entrance (no entrance was logged).
export function rowName(by: string, r: Pick<BreakdownRow, "name" | "other">): string {
  if (r.other) return "Other";
  if (r.name !== "") return r.name;
  return by === "ingress" ? "private" : by === "person" ? "(no person)" : "(none)";
}
export const FILTER_OF: Record<string, FilterName> = { model: "model", person: "email", group: "group", key: "key", agent: "agent", ingress: "ingress", server: "server", tool: "tool" };
// The value a filter takes for a row, or undefined when the row cannot be a filter or an Audit link:
//  - Other, and a call with no value (the private entrance is the exception: its calls log no entrance, and `ingress=private`
//    matches the empty value as well as the word, #545);
//  - a tool whose server is not known or not valid (the link would open the tool of every server);
//  - a person that has no email (the name is then a token subject, and the email filter finds a subject only from an email);
//  - a value the filters would refuse (a key value among them: it never goes into an address, even when a call logged one as a model name).
export function rowFilter(by: string, r: BreakdownRow): string | undefined {
  const name = FILTER_OF[by];
  if (r.other || !name) return undefined;
  if (r.name === "") return by === "ingress" ? "private" : undefined;
  // a tool name is only meaningful with its server: another server may have a tool of the same name
  if (by === "tool" && (!r.server || filterProblem("server", r.server) !== "")) return undefined;
  if (by === "person" && !r.name.includes("@")) return undefined;
  return filterProblem(name, r.name) === "" ? r.name : undefined;
}

export { usd };
