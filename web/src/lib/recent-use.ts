// "Recent use" of a model or an MCP server (issue 480, item 4): the last 7 days, from the usage summary, and the Audit link
// with the same filter. Pure, so `node --test` runs it.

export const noAuditTrail = "Not known: the console has no audit trail.";

// The days an answer of the usage API covers, as Audit's From and To (both days included). The answer says them (`from`, and
// `to` not included), so the link names the days the figures were made for, whatever the clocks say.
export function answerDays(from: string, toExclusive: string): { from: string; to: string } {
  return { from: from.slice(0, 10), to: new Date(Date.parse(toExclusive) - 864e5).toISOString().slice(0, 10) };
}

// The search of the "Open in Audit" link: the filter names are Audit's.
export type AuditFilter = { model?: string; server?: string; tool?: string };
export const auditSearch = (f: AuditFilter, days: { from: string; to: string }) => ({ ...f, ...days });

export type Figures = { requests: number; refused: number; failed: number; inputTokens: number; outputTokens: number; unpricedTokens: number; cost?: number };
export type ToolRow = { name: string; server?: string; other?: boolean } & Figures;

const n = (v: number) => v.toLocaleString("en-US");
// Small amounts keep two significant digits ($0.000048), not a misleading $0.00 (as the Usage page does).
export const usd = (v: number) => v >= 0.01 || v === 0
  ? v.toLocaleString("en-US", { style: "currency", currency: "USD" })
  : v.toLocaleString("en-US", { style: "currency", currency: "USD", maximumSignificantDigits: 2 });

// The facts of a model: calls (with the refused and failed ones named), tokens, and the cost with its limit said.
export function modelFacts(t: Figures): [string, string][] {
  const calls = t.requests === 0 ? "No calls" : `${n(t.requests)}${t.refused || t.failed ? ` (${[t.refused && `${n(t.refused)} refused`, t.failed && `${n(t.failed)} failed`].filter(Boolean).join(", ")})` : ""}`;
  const out: [string, string][] = [["Calls", calls]];
  if (t.inputTokens || t.outputTokens) out.push(["Tokens", `${n(t.inputTokens)} in / ${n(t.outputTokens)} out`]);
  if (t.cost !== undefined) out.push(["Estimated cost", usd(t.cost) + (t.unpricedTokens ? ` (${n(t.unpricedTokens)} tokens have no price and are not in it)` : "")]);
  else if (t.unpricedTokens) out.push(["Estimated cost", `Not known: the model has no price (${n(t.unpricedTokens)} tokens)`]);
  return out;
}

// Calls per tool. The usage table leaves out a call with no tool name (a call refused before the tool was read), so the
// total of the summary can be larger than the rows: the rest is told as one row, and the page's total equals Audit's.
export function toolRows(total: Figures, rows: ToolRow[]): ToolRow[] {
  const sum = (k: "requests" | "refused" | "failed") => rows.reduce((s, r) => s + r[k], 0);
  const rest = { requests: total.requests - sum("requests"), refused: total.refused - sum("refused"), failed: total.failed - sum("failed") };
  if (rest.requests <= 0) return rows;
  return [...rows, { name: "No tool name", other: true, ...rest, inputTokens: 0, outputTokens: 0, unpricedTokens: 0 }];
}

// The UTC day ("2026-12-05"): the 7 days of Recent use end with it, so it is part of the query's key, and a page left open
// past midnight UTC asks again (issue 554).
export const utcDay = (now = new Date()) => now.toISOString().slice(0, 10);
// Milliseconds from now to just after the next UTC midnight.
export const msToNextUtcDay = (now = new Date()) => Date.parse(`${utcDay(now)}T00:00:00Z`) + 864e5 + 1000 - now.getTime();

// The summary and the tool rows are separate requests, and a call that comes in between makes them disagree (the rows hold
// a call the total does not, or the other way round; also a UTC midnight between them moves the 7 days). The summary is read
// before and after the rows: if it is the same twice (the days and the three counts), nothing changed while the rows were read.
export const sameMoment = (a: { from: string; to: string; totals: Figures }, b: { from: string; to: string; totals: Figures }) =>
  a.from === b.from && a.to === b.to && (["requests", "refused", "failed"] as const).every((k) => a.totals[k] === b.totals[k]);
// After the last try the rows win: a total below its own parts would be a wrong number on the page.
export function settleTotals(total: Figures, rows: ToolRow[]): Figures {
  const t = { ...total };
  for (const k of ["requests", "refused", "failed"] as const) t[k] = Math.max(t[k], rows.reduce((s, r) => s + r[k], 0));
  return t;
}

// The API's 503 before the usage table exists. A 503 with other words (a proxy, a service that is down) is a failed read.
export const usageTableMissing = (e: unknown) => e instanceof Error && (e as { status?: number }).status === 503 && e.message.startsWith("The usage summary table does not exist yet");
