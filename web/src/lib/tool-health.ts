// The Tool health and Most refused cards of the Sessions page (0.8.0, P4): the answers of GET /api/sessions/tool-health and
// GET /api/sessions/most-refused (docs/usage.md#tool-health-and-most-refused-sessions-page) and the pure rules of the two cards.
// Relative imports end in .ts because `node --test` cannot resolve the @/ alias.
import { refusalText } from "./audit-call.ts";
import { keyShaped } from "./usage.ts";
import { DEFAULTS, num, PERIODS, STEP_FILTERS, type Period } from "./sessions.ts";

// ---- The answers of the API ----

export type ToolHealthRow = {
  server: string; tool: string; calls: number; failed: number; refused: number; over2s: number; over10s: number; peopleAffected: number;
  failedShare: number; refusedShare: number; over2sShare: number; over10sShare: number; address: string;
};
export type ToolHealthAnswer = {
  from: string; to: string; days: number; countedSince: string; filters: string; top: number;
  totals: { tools: number; calls: number; failed: number }; tools: ToolHealthRow[];
};
export type MostRefusedRow = {
  target: "tool" | "model" | string; server: string; tool: string; model: string; reason: string; refused: number; people: number; sessions: number; address: string;
};
export type MostRefusedAnswer = { from: string; to: string; days: number; since: string; filling: boolean; top: number; refused: number; rows: MostRefusedRow[] };

// ---- Words ----

// The days a card counted: both cards count whole UTC days ("to" is not included).
export function daysWords(from: string, to: string): string {
  const a = from.slice(0, 10), last = new Date(Date.parse(to.slice(0, 10)) - 86_400_000).toISOString().slice(0, 10);
  return a === last ? `${a} (UTC day)` : `${a} to ${last} (UTC days)`;
}

// Fewer calls than this and a percentage says more than the numbers know: 1 failed call of 1 is not "100 %". The card writes "1 of 1".
export const SMALL = 20;
export const isSmall = (calls: number) => calls < SMALL;
// "12.0 %", "under 0.1 %" for a share above zero that rounds to nothing, "0 %".
export function percent(count: number, calls: number): string {
  if (!(count > 0) || !(calls > 0)) return "0 %";
  const p = (count / calls) * 100;
  return p < 0.05 ? "under 0.1 %" : `${(Math.round(p * 10) / 10).toFixed(1)} %`;
}
// "87 of 725 (12.0 %)" and, for a tool with few calls, only "1 of 1".
export const shareWords = (count: number, calls: number) => (isSmall(calls) ? `${num(count)} of ${num(calls)}` : `${num(count)} of ${num(calls)} (${percent(count, calls)})`);

// The words of a refusal reason: the same as Audit for the gateway's codes, and words for the two reasons that come from other records.
export function reasonWords(code: string): string {
  if (code === "") return "No reason was recorded";
  if (code === "budget-limit") return "A Budget limit was reached";
  if (code === "prompt-guard") return "The prompt guard refused the request";
  return Object.hasOwn(refusalText, code) ? refusalText[code] : code;
}

// ---- Bars ----

// The largest share among the tools with enough calls; the bars of the four shares are scaled to it (a tool with 1 call and 1 failure would
// otherwise make every other bar a line). A bar never goes past the full track. 0.01 when no tool has enough calls: the bars then read as "not on this scale".
export function shareScale(rows: ToolHealthRow[]): number {
  const m = Math.max(0, ...rows.filter((r) => !isSmall(r.calls)).flatMap((r) => [r.failedShare, r.refusedShare, r.over2sShare, r.over10sShare]));
  return m > 0 ? m : 0.01;
}
export const maxCalls = (rows: { calls: number }[]) => Math.max(0, ...rows.map((r) => r.calls));

// ---- Rows that open the Sessions list ----

// A row's address ("/sessions?...") as the search of the Sessions page. null when it does not hold what the page accepts: a value that looks like a
// key is never put in an address, so such a row is shown as text.
const ALLOWED = new Set(["from", "to", "outcome", "reason", ...STEP_FILTERS]);
// period is the period of the page that holds the card: the row's days replace it in the list, and the address keeps it, so that "Show all sessions"
// goes back to it (the default period is not written: an address holds only what differs from the defaults).
export function rowSearch(address: string, period?: Period): Record<string, string> | null {
  if (!address.startsWith("/sessions?")) return null;
  const out: Record<string, string> = {};
  for (const [k, v] of new URLSearchParams(address.slice("/sessions?".length))) {
    if (!ALLOWED.has(k) || keyShaped(v)) return null;
    out[k] = v;
  }
  if (period && period !== DEFAULTS.period && PERIODS.some(([p]) => p === period)) out.period = period;
  return out;
}

// A name that looks like a key is never put in an address or offered in a link. The row links to the Sessions list, Add a rule and its buttons
// share this one check.
export const safeNames = (r: { server?: string; tool?: string; model?: string }) => ![r.server, r.tool, r.model].some(keyShaped);

// A key-shaped name is never shown in full in the console: both cards print this placeholder instead.
export const keyNamePlaceholder = "(hidden: looks like a key)";
export const showName = (v?: string) => (keyShaped(v) ? keyNamePlaceholder : v ?? "");

// A call's model is the name the client asked for or the provider's model id; an access rule lists the Model by its own name. A Model whose own
// name is the called name wins. Otherwise the Models with that provider model id are the matches: one match is the Model, and more than one is
// not a choice that the page can make (two Models can use the same provider model), so it names none.
type Match = { found: boolean; name?: string };
function modelOf(models: Known["models"], called: string): Match {
  const own = models?.find((m) => m.name === called);
  if (own) return { found: true, name: own.name };
  const same = (models ?? []).filter((m) => m.model === called);
  return { found: same.length > 0, name: same.length === 1 ? same[0].name : undefined };
}

// What "Add a rule" opens: the new-rule form with the server and the one tool, or the Model (by its own name; no Model when several fit).
export function ruleSearch(r: Pick<MostRefusedRow, "target" | "server" | "tool" | "model">, known: Known): { server?: string; tool?: string; model?: string } {
  if (!safeNames(r)) return {};
  return r.target === "model" ? { model: modelOf(known.models, r.model).name } : { server: r.server, tool: r.tool };
}

// Which buttons a Most refused row has. Both are for admins (the page is admin only; a viewer never sees them). A tool of a server that Ambit has can
// get a rule when the server lists the tool; a server that Ambit does not have can be requested; a model that Ambit has can get a rule. Names are
// read as they are: nothing is guessed. `servers` and `models` are undefined until they are loaded: no button yet.
export type Known = { servers?: { name: string; tools: { name: string }[] }[]; models?: { name: string; model?: string }[] };
// An access rule does not change a Budget stop or a prompt-guard refusal, so those rows get no "Add a rule".
const NO_RULE_FIX = new Set(["budget-limit", "prompt-guard"]);
export function actions(role: string | undefined, r: Pick<MostRefusedRow, "target" | "server" | "tool" | "model"> & { reason?: string }, known: Known): { rule: boolean; request: boolean } {
  const none = { rule: false, request: false };
  if (role !== "admin") return none;
  const fixable = !NO_RULE_FIX.has(r.reason ?? "");
  if (r.target === "model") return { rule: fixable && safeNames(r) && modelOf(known.models, r.model).found, request: false };
  if (!known.servers) return none;
  const s = known.servers.find((x) => x.name === r.server);
  return s ? { rule: fixable && safeNames(r) && s.tools.some((t) => t.name === r.tool), request: false } : { rule: false, request: true };
}
