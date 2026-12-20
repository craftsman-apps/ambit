// The Overview's rules (issue #507, design "Tidy board"). Pure functions with no imports, so they run without a browser.
// The list itself comes from useAttention() (attention.ts); this file orders it, groups it into lines, caps the lines,
// and decides a card's status word, so the strip, the menu badges and the cards cannot disagree.

export type SectionId = "govern" | "evidence" | "you" | "settings";
// How urgent an item is. The order here is the order of the strip: worst first.
//   fails  something is not working now          waits  something waits for this person
//   soon   something stops soon (a key)          near   a limit is almost reached (a budget)
export type Severity = "fails" | "waits" | "soon" | "near";
export const SEVERITIES: Severity[] = ["fails", "waits", "soon", "near"];
export const SEVERITY_WORDS: Record<Severity, string> = { fails: "Fails now", waits: "Waits for you", soon: "Stops soon", near: "Near limit" };

// The card an item belongs to. "rules" has no card: its items show in the strip and on the menu only.
export type Area = "health" | "models" | "servers" | "agents" | "budgets" | "rules" | "offboarding";

// Inside one severity the lines keep this order: parts of Ambit, models, MCP servers, agents, keys, budgets, rules.
export const KIND_ORDER = [
  "health", "model", "server", "server-tools", "request", "held", "unfinished", "unfinished-app", "agent", "agent-orphan", "connection",
  "key-agent", "key-service", "key-own", "budget-left-out", "budget", "change", "rule",
] as const;
export type Kind = (typeof KIND_ORDER)[number];

export type AttentionItem = {
  kind: Kind; area: Area; severity: Severity;
  path: string;        // the page that has the problem (a menu page: the badge goes on it)
  count: number;       // items, not lines: three servers are 3
  names: string[];     // what the items are called, up to all of them
  line: string;        // the strip's words, without the names: "3 MCP server requests wait for an approver"
  words: string;       // the menu badge's words: "3 requests waiting for an approver"
  cta: string;         // the button: "Review 3", or "Open" for one item
};

const rank = (i: AttentionItem) => SEVERITIES.indexOf(i.severity) * 100 + KIND_ORDER.indexOf(i.kind);
export const sortItems = (items: AttentionItem[]) => [...items].sort((a, b) => rank(a) - rank(b));
export const totalItems = (items: AttentionItem[]) => items.reduce((n, i) => n + i.count, 0);

// "jira, linear, notion" and then "and 2 more": up to 3 names.
export function nameList(names: string[], max = 3): string {
  const shown = names.slice(0, max).join(", ");
  return names.length > max ? `${shown} and ${names.length - max} more` : shown;
}

export type Strip = { shown: AttentionItem[]; hidden: AttentionItem[]; hiddenWords: string; total: number };
// At most `limit` lines (5, or 3 below 640 px). If only one line would be hidden it is shown, because "Show all" would
// cost a line as well. The hidden words name what is hidden, so nothing hides without its severity written.
export function strip(sorted: AttentionItem[], limit: number, expanded: boolean): Strip {
  const cut = expanded || sorted.length <= limit + 1 ? sorted.length : limit;
  const hidden = sorted.slice(cut);
  const per = SEVERITIES.map((s) => [s, hidden.filter((i) => i.severity === s).reduce((n, i) => n + i.count, 0)] as const).filter(([, n]) => n > 0);
  return { shown: sorted.slice(0, cut), hidden, hiddenWords: per.map(([s, n]) => `${n} ${SEVERITY_WORDS[s]}`).join(", "), total: totalItems(sorted) };
}

export type CardStatus = "OK" | "Check" | "Fails" | "Empty";
// A card's status word is the worst item of its area: Fails for "fails", Check for anything else. Without items it is
// Empty when nothing exists yet (a count of 0) and OK otherwise.
export function cardStatus(items: AttentionItem[], area: Area, empty = false, extraCheck = false): CardStatus {
  const mine = items.filter((i) => i.area === area);
  if (mine.some((i) => i.severity === "fails")) return "Fails";
  if (mine.length > 0 || extraCheck) return "Check";
  return empty ? "Empty" : "OK";
}

// A number is "more than 25% above" the 7 days before, and by at least 5, so a move from 1 to 2 is not a warning.
export const risen = (now: number, before: number) => now > before * 1.25 && now - before >= 5;

// 6600 -> "6.6k", 1200000 -> "1.2M"; the chart keeps the exact number in its table, this is for tight places.
export function compact(n: number): string {
  if (n < 1000) return String(n);
  const [v, u] = n < 1e6 ? [n / 1e3, "k"] : [n / 1e6, "M"];
  return `${v >= 100 ? Math.round(v) : Math.round(v * 10) / 10}${u}`;
}

// ---- The 7-day chart (GET /api/usage/summary?period=7d&compare=true) ----

export type UsageDay = { day: string; kind: string; requests: number; refused: number; failed: number };
export type Bar = { day: string; llm: number; mcp: number; total: number; today: boolean };
// Seven slots, oldest first, ending with `today` (a UTC day, "2026-12-05"). A day with no row is a slot of 0: the
// chart always has seven bars. Rows of a kind other than llm and mcp count in the total only.
export function bars(daily: UsageDay[], today: string): Bar[] {
  const end = new Date(`${today}T00:00:00Z`);
  return Array.from({ length: 7 }, (_, k) => {
    const d = new Date(end);
    d.setUTCDate(d.getUTCDate() - (6 - k));
    const day = d.toISOString().slice(0, 10);
    const rows = daily.filter((r) => r.day === day);
    const of = (kind: string) => rows.filter((r) => r.kind === kind).reduce((n, r) => n + r.requests, 0);
    return { day, llm: of("llm"), mcp: of("mcp"), total: rows.reduce((n, r) => n + r.requests, 0), today: day === today };
  });
}

// "▲ 12%" or "▼ 8%" against the 7 days before; nothing when there is no earlier number to compare with.
export function trend(now: number, before: number): string {
  if (before <= 0) return "";
  const pct = Math.round(Math.abs(now - before) / before * 100);
  return pct === 0 ? "no change" : `${now > before ? "▲" : "▼"} ${pct}%`;
}

// ---- The setup list of a new install ----

export type SetupFacts = { models: number; rules: number; servers: number; calls: number | null; signIn: boolean };
export type SetupStep = { id: string; label: string; done: boolean; optional?: boolean; to: string; cta: string };
// In menu and Quick start order. `calls` is null while the audit trail cannot be read: that step is then not counted.
export function setupSteps(f: SetupFacts): SetupStep[] {
  return [
    { id: "model", label: "Add a model", done: f.models > 0, to: "/models", cta: "Add a model" },
    { id: "rule", label: "Add an access rule", done: f.rules > 0, to: "/access-rules", cta: "Add a rule" },
    { id: "server", label: "Add an MCP server (optional)", done: f.servers > 0, optional: true, to: "/servers", cta: "Add a server" },
    { id: "call", label: "Make the first call", done: (f.calls ?? 0) > 0, to: "/keys", cta: "Create a key" },
    { id: "sign-in", label: "Connect your company sign-in", done: f.signIn, to: "/settings/sign-in", cta: "Open Sign-in" },
  ];
}
// The list goes away when the steps that are not optional are done. Without a readable audit trail the first call
// cannot be checked, so it does not hold the list back.
export const setupDone = (steps: SetupStep[], callsKnown: boolean) =>
  steps.every((s) => s.done || s.optional || (s.id === "call" && !callsKnown));

// "5 min ago", "3 h ago", "2 days ago"; "just now" under a minute (a clock ahead of ours is also "just now").
export function ago(iso: string, now: Date): string {
  const min = Math.floor((now.getTime() - new Date(iso).getTime()) / 6e4);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  if (min < 1440) return `${Math.floor(min / 60)} h ago`;
  const d = Math.floor(min / 1440);
  return `${d} day${d === 1 ? "" : "s"} ago`;
}

// The share of tokens that have no price, "8%", for the chart card; "0%" when there are no tokens.
export const unpricedShare = (unpriced: number, input: number, output: number) =>
  input + output > 0 ? `${Math.round((unpriced / (input + output)) * 100)}%` : "0%";

// The last UTC day the summary counted. `to` is not included (docs/usage.md), so it is the day before `to`.
export function lastDay(to: string): string {
  const d = new Date(`${to.slice(0, 10)}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() - 1);
  return d.toISOString().slice(0, 10);
}
