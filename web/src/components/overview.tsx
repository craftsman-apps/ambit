import { useId, useState, useSyncExternalStore, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { ApiError } from "@/api";
import { Button } from "@/components/ui/button";
import { ago, bars, compact, nameList, risen, SEVERITY_WORDS, strip, trend, unpricedShare, type AttentionItem, type CardStatus, type Severity } from "@/lib/overview";
import type { UsageSummary } from "@/lib/overview-data";
import { cn } from "@/lib/utils";

// The Overview's parts (issue #507, design "Tidy board"): the "Needs you" strip, the setup list, the 7-day chart card and
// the status cards. The rules (order, grouping, cap, status words) are in lib/overview.ts; the list is useAttention().

const link = "inline-flex min-h-9 items-center rounded-md border border-line bg-surface px-3 py-1 font-medium text-ink hover:bg-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";
const tone: Record<Severity, string> = { fails: "bg-bad-soft text-bad", waits: "bg-warn-soft text-warn", soon: "bg-warn-soft text-warn", near: "bg-warn-soft text-warn" };

// 640 px: below it the strip shows 3 lines and a card shows no rows.
function useWide() {
  return useSyncExternalStore(
    (cb) => { const m = matchMedia("(min-width: 640px)"); m.addEventListener("change", cb); return () => m.removeEventListener("change", cb); },
    () => matchMedia("(min-width: 640px)").matches, () => true);
}

// ---- Needs you ----

export function NeedsYou({ items, total, personalKeys, loading, failed = [], onRetry }: {
  items: AttentionItem[]; total: number; personalKeys: number; loading?: boolean; failed?: string[]; onRetry?: () => void;
}) {
  const wide = useWide();
  const [open, setOpen] = useState(false);
  const list = useId();
  const limit = wide ? 5 : 3;
  const s = strip(items, limit, open);
  const canFold = items.length > limit + 1;
  return (
    <section aria-labelledby={`${list}-h`} data-testid="needs-you" className="rounded-md border border-line bg-surface">
      <h2 id={`${list}-h`} className="flex items-baseline gap-2 border-b border-line-soft px-4 py-2.5 font-semibold">
        Needs you {total > 0 && <span className="font-mono text-small font-normal text-muted" data-testid="needs-you-count">{total}</span>}
      </h2>
      {loading && items.length === 0
        ? <p className="px-4 py-3 text-muted" role="status" data-testid="needs-you-loading">Checking…</p>
        : items.length === 0
        ? failed.length === 0 && <p className="px-4 py-3" data-testid="needs-you-calm">Nothing needs you.</p>
        : (
          <ul id={list} className="divide-y divide-line-soft">
            {s.shown.map((i) => (
              <li key={`${i.kind}-${i.severity}`} data-testid={`need-${i.kind}`} data-severity={i.severity}
                className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-4 py-2.5">
                <span className={cn("w-32 shrink-0 rounded px-1.5 py-0.5 text-center text-small font-medium", tone[i.severity])}>{SEVERITY_WORDS[i.severity]}</span>
                <span className="min-w-0 flex-1 basis-60">
                  {i.line}: <span className="text-muted">{nameList(i.names)}</span>
                </span>
                <Link to={i.path} className={link} aria-label={`${i.cta}: ${i.line}`}>{i.cta}</Link>
              </li>
            ))}
          </ul>
        )}
      {canFold && (
        <button type="button" aria-expanded={open} aria-controls={list} data-testid="needs-you-toggle" onClick={() => setOpen(!open)}
          className="w-full border-t border-line-soft px-4 py-2.5 text-left text-accent-text hover:bg-hover focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent-text">
          {open ? "Show fewer" : `Show all ${s.total} · ${s.hidden.length} more line${s.hidden.length === 1 ? "" : "s"}: ${s.hiddenWords}`}
        </button>
      )}
      {failed.length > 0 && (
        <p className={cn("px-4 py-2.5", items.length > 0 && "border-t border-line-soft text-small")} role="status" data-testid="needs-you-failed">
          Some checks could not be read: {failed.join(", ")}. This list may be incomplete.{" "}
          {onRetry && <button type="button" onClick={onRetry} className="text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text">Retry</button>}
        </p>
      )}
      {personalKeys > 0 && (
        <p className="border-t border-line-soft px-4 py-2.5 text-small text-muted" data-testid="needs-you-footer">
          {personalKeys} personal key{personalKeys === 1 ? " of another person stops" : "s of other people stop"} within 7 days. Each owner sees a notice; nothing to do for you.{" "}
          <Link to="/settings/keys" className="text-accent-text underline">All keys</Link>
        </p>
      )}
    </section>
  );
}

// ---- Setup list (a new install) ----

export type Step = { id: string; label: string; done: boolean; to: string; cta: string; note?: string };
export function SetupList({ steps }: { steps: Step[] }) {
  const done = steps.filter((s) => s.done).length;
  return (
    <section aria-labelledby="setup-h" data-testid="setup-list" className="rounded-md border border-line bg-surface">
      <h2 id="setup-h" className="border-b border-line-soft px-4 py-2.5 font-semibold">Set up Ambit <span className="font-mono text-small font-normal text-muted">{done} of {steps.length} done</span></h2>
      <ol className="divide-y divide-line-soft">
        {steps.map((s, k) => (
          <li key={s.id} data-testid={`setup-${s.id}`} data-done={s.done} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-4 py-2.5">
            <span className="w-6 shrink-0 font-mono text-muted" aria-hidden="true">{k + 1}</span>
            <span className="min-w-0 flex-1 basis-60">
              <span className={s.done ? "text-muted line-through" : undefined}>{s.label}</span>
              <span className="sr-only">{s.done ? ", done" : ", not done"}</span>
              {s.note && <span className="block text-small text-muted">{s.note}</span>}
            </span>
            {s.done ? <span className="text-ok" aria-hidden="true">Done</span> : <Link to={s.to} className={link}>{s.cta}</Link>}
          </li>
        ))}
      </ol>
    </section>
  );
}

// ---- Cards ----

const statusTone: Record<CardStatus, string> = { OK: "text-ok", Check: "bg-warn-soft text-warn", Fails: "bg-bad-soft text-bad", Empty: "text-muted" };
export function StatusWord({ s }: { s: CardStatus }) {
  return <span data-testid="card-status" className={cn("rounded px-1.5 py-0.5 text-small font-medium", statusTone[s])}>{s}</span>;
}

export type CardState = { loading?: boolean; error?: unknown; retry?: () => void };
const errorWords = (e: unknown) => e instanceof ApiError && e.status === 403 ? "You are not allowed to see this." : e instanceof Error ? e.message : "This could not be read.";

// One card anatomy for all areas: title and one status word, one number with its caption, at most 4 rows (or one line
// when all is well), one footer link. The grid gives every card of a row the same height; the footer sits at the bottom.
export function OverviewCard({ id, title, status, main, caption, rows, quiet, footer, state }: {
  id: string; title: string; status: CardStatus; main?: ReactNode; caption?: ReactNode; rows?: ReactNode[]; quiet?: ReactNode;
  footer: { to: string; label: string; search?: Record<string, string> }; state?: CardState;
}) {
  const h = useId();
  const all = rows ?? [];
  const shown = all.length > 4 ? [...all.slice(0, 3), `and ${all.length - 3} more`] : all;
  return (
    <section aria-labelledby={h} data-testid={`card-${id}`} aria-busy={state?.loading || undefined} className="flex min-h-48 flex-col rounded-md border border-line bg-surface p-4">
      <header className="flex items-center justify-between gap-2">
        <h2 id={h} className="font-mono text-label font-medium uppercase tracking-[.12em] text-muted">{title}</h2>
        {!state?.loading && !state?.error && <StatusWord s={status} />}
      </header>
      {state?.loading ? <p className="mt-3 text-muted" role="status">Loading…</p>
        : state?.error ? (
          <div className="mt-3 space-y-2" role="alert">
            <p className="text-bad">{errorWords(state.error)}</p>
            {state.retry && <Button type="button" variant="outline" className="w-auto py-1" onClick={state.retry}>Retry</Button>}
          </div>
        ) : (
          <>
            {main !== undefined && <div className="mt-2 text-2xl font-semibold tabular-nums" data-testid="card-main">{main}</div>}
            {caption && <div className="text-small text-muted">{caption}</div>}
            {shown.length > 0
              ? <ul className="mt-3 hidden space-y-1.5 min-[640px]:block" data-testid="card-rows">{shown.map((r, k) => <li key={k} className="min-w-0 truncate" data-testid="card-row">{r}</li>)}</ul>
              : quiet && <p className="mt-3 text-muted hidden min-[640px]:block">{quiet}</p>}
          </>
        )}
      <Link to={footer.to} {...(footer.search ? { search: footer.search } : {})} className="mt-auto pt-3 text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text">{footer.label}</Link>
    </section>
  );
}

// ---- The 7-day chart ----

const usd = (n: number) => n >= 0.01 || n === 0 ? n.toLocaleString("en-US", { style: "currency", currency: "USD" }) : n.toLocaleString("en-US", { style: "currency", currency: "USD", maximumSignificantDigits: 2 });
const dayName = (d: string) => new Date(`${d}T00:00:00Z`).toLocaleDateString("en-US", { weekday: "short", day: "numeric", timeZone: "UTC" });

// Status of the chart card: Check when failed calls are more than 25% above the 7 days before.
export const chartStatus = (s?: UsageSummary): CardStatus => {
  if (!s?.totals) return "Empty";
  if (s.totals.requests === 0) return "Empty";
  return s.previous && risen(s.totals.failed, s.previous.totals.failed) ? "Check" : "OK";
};

export function ChartCard({ data, state, today }: { data?: UsageSummary; state: CardState; today: string }) {
  const h = useId();
  const days = bars(data?.daily ?? [], today);
  const max = Math.max(1, ...days.map((d) => d.total));
  const t = data?.totals;
  const empty = !t || t.requests === 0;
  const status = chartStatus(data);
  const note = data && data.summary === false ? "The usage summary is not ready yet." : "";
  const llm = days.reduce((n, d) => n + d.llm, 0), mcp = days.reduce((n, d) => n + d.mcp, 0);
  return (
    <section aria-labelledby={h} data-testid="card-chart" aria-busy={state.loading || undefined} className="rounded-md border border-line bg-surface p-4">
      <header className="flex items-center justify-between gap-2">
        <h2 id={h} className="font-mono text-label font-medium uppercase tracking-[.12em] text-muted">Calls, last 7 days</h2>
        {!state.loading && !state.error && <StatusWord s={status} />}
      </header>
      {state.loading ? <p className="mt-3 text-muted" role="status">Loading…</p>
        : state.error ? (
          <div className="mt-3 space-y-2" role="alert">
            <p className="text-bad">{state.error instanceof ApiError && state.error.status === 404
              ? "No audit trail: Ambit cannot show calls until the audit trail is on." : errorWords(state.error)}</p>
            {state.retry && <Button type="button" variant="outline" className="w-auto py-1" onClick={state.retry}>Retry</Button>}
          </div>
        ) : (
          <div className="mt-2 grid gap-4 min-[900px]:grid-cols-[1fr_16rem]">
            <div>
              <div className="flex flex-wrap items-baseline gap-x-3">
                <span className="text-2xl font-semibold tabular-nums" data-testid="chart-total">{empty ? "No calls yet" : t!.requests.toLocaleString("en-US")}</span>
                {!empty && <span className="text-small text-muted" data-testid="chart-trend">{data?.previous ? trend(t!.requests, data.previous.totals.requests) : ""}</span>}
              </div>
              {empty && <p className="text-small text-muted">{note || "Calls appear here after the first request through the gateway."}</p>}
              <ul className="mt-3 grid grid-cols-7 items-end gap-1.5 sm:gap-3" aria-label="Calls per day, UTC days" data-testid="chart-bars">
                {days.map((d) => (
                  <li key={d.day} data-testid={`chart-day-${d.day}`} data-total={d.total} data-llm={d.llm} data-mcp={d.mcp}
                    aria-label={`${dayName(d.day)}${d.today ? " (so far)" : ""}: ${d.total} calls, ${d.llm} LLM and ${d.mcp} MCP tool calls`}
                    className="flex min-w-0 flex-col items-center gap-1 text-center text-small">
                    <span className="tabular-nums text-muted" aria-hidden="true">{compact(d.total)}</span>
                    <span className="flex h-24 w-full max-w-12 flex-col justify-end border-b border-line" aria-hidden="true">
                      {d.mcp > 0 && <span className="block min-h-1 border-2 border-accent-text bg-accent-text/20" style={{ height: `${(d.mcp / max) * 100}%` }} />}
                      {d.llm > 0 && <span className="block min-h-px bg-accent-text" style={{ height: `${(d.llm / max) * 100}%` }} />}
                    </span>
                    <span className="block h-9 text-muted" aria-hidden="true">{dayName(d.day)}{d.today && <span className="block">so far</span>}</span>
                  </li>
                ))}
              </ul>
              <p className="mt-2 flex flex-wrap gap-x-4 text-small text-muted">
                <span><i className="mr-1 inline-block size-2.5 bg-accent-text align-baseline" aria-hidden="true" />LLM calls {llm.toLocaleString("en-US")}</span>
                <span><i className="mr-1 inline-block size-2.5 border-2 border-accent-text bg-accent-text/20 align-baseline" aria-hidden="true" />MCP tool calls {mcp.toLocaleString("en-US")}</span>
              </p>
            </div>
            <dl className="grid content-start gap-y-2 text-body" data-testid="chart-rows">
              <div><dt className="text-small text-muted">Estimated cost</dt><dd data-testid="chart-cost">{t?.cost !== undefined ? usd(t.cost) : "No price set"}</dd></div>
              <div><dt className="text-small text-muted">Tokens without a price</dt><dd data-testid="chart-unpriced">{t ? unpricedShare(t.unpricedTokens, t.inputTokens, t.outputTokens) : "0%"}</dd></div>
              <div><dt className="text-small text-muted">Failed calls</dt><dd data-testid="chart-failed">{(t?.failed ?? 0).toLocaleString("en-US")}</dd></div>
            </dl>
          </div>
        )}
      <p className="mt-3 flex flex-wrap items-baseline justify-between gap-2">
        <Link to="/usage" className="text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text">Open Usage</Link>
        <span className="text-small text-muted">Days are UTC. Cost is an estimate at the current model prices.</span>
      </p>
    </section>
  );
}

// A refused call as one row of the Refusals card: who, what, when.
export const callRow = (c: { time: string; email: string; agent?: string; server: string; tool: string; model: string; method: string }, now: Date) =>
  `${c.email || c.agent || "unknown"} · ${c.tool ? `${c.server ? `${c.server}/` : ""}${c.tool}` : c.model || c.method || "request"} · ${ago(c.time, now)}`;
