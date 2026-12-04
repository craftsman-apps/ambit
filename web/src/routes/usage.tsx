import { useEffect, useId, useState, type ReactNode } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { ApiError, getJSON, useMe, useModels, useServers } from "@/api";
import { DayBars, dayName, type BarDay } from "@/components/day-bars";
import { errorText } from "@/components/detail";
import { Shell } from "@/components/shell";
import { Button } from "@/components/ui/button";
import { useAllKeys } from "@/lib/overview-data";
import { nextTabId } from "@/lib/tool-setup";
import { cn } from "@/lib/utils";
import {
  FILTER_LABELS, FILTER_OF, FILTERS, INGRESS, MAX_DAYS, MCP, OUTCOMES, PRESETS, WHO, answerDays, apiQuery, auditSearchFor, dayCount, filterProblem,
  keyShaped, modelSeries, readSearch, rowFilter, rowName, stackDays, tiles, toSearch, usd, validDay,
  type Breakdown, type BreakdownRow, type FilterName, type Series, type Summary, type SummaryAnswer, type Tile, type UsageState,
} from "@/lib/usage";
import { compact } from "@/lib/overview";

// Evidence / Usage (issue #494, design "Overview board"): period and compare, filters in the address, six tiles, the daily
// chart stacked by model, "LLM by model", "MCP tool calls" and "Who". Every figure comes from GET /api/usage/summary and
// GET /api/usage/breakdown (docs/usage.md); the old GET /api/usage is not called. The rules are in lib/usage.ts.

const field = "min-w-0 rounded-md border border-line bg-surface px-2.5 py-1.5 text-body outline-none focus:border-accent max-md:min-h-11";
const link = "text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";
const th = "whitespace-nowrap px-3 py-2 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const num = "whitespace-nowrap px-3 py-2 text-right tabular-nums";
const toneClass = { neutral: "text-muted", better: "text-ok", worse: "text-bad" };
const n = (v: number) => v.toLocaleString("en-US");

export function UsagePage() {
  const me = useMe().data;
  const given = useSearch({ strict: false }) as Record<string, string | undefined>;
  const navigate = useNavigate();
  const st = readSearch(given);
  const admin = me?.role === "admin";
  // A part of the address that is not valid (a pasted key above all) is removed from the address at once and named here, so
  // it is not kept in a shared link or in the history. The notes stay until the person changes something.
  const [notes, setNotes] = useState<string[]>([]);
  const problemsKey = JSON.stringify(st.problems);
  // The router keeps only the last of a repeated parameter, so a key value in an earlier one is looked for in the raw address.
  const rawKey = keyShaped(((): string => { try { return decodeURIComponent(window.location.search); } catch { return window.location.search; } })());
  useEffect(() => {
    if (st.problems.length === 0 && !rawKey) return;
    setNotes([...st.problems, ...(rawKey && !st.problems.some((p) => p.includes("key value")) ? ["A key value was in the address. It was removed: a key is never accepted here."] : [])]);
    navigate({ to: "/usage", search: toSearch(st) as never, replace: true });
  }, [problemsKey, rawKey]); // eslint-disable-line react-hooks/exhaustive-deps
  const set = (next: UsageState) => { setNotes([]); navigate({ to: "/usage", search: toSearch(next) as never }); };

  const summary = useQuery({ queryKey: ["usage", "summary", apiQuery(st, {}, true)], enabled: admin, retry: false,
    queryFn: () => getJSON<SummaryAnswer>(`/api/usage/summary?${apiQuery(st, {}, true)}`) });
  const keys = useAllKeys();
  const models = useModels(), servers = useServers();
  const ready = summary.data?.summary === true ? summary.data : undefined;
  const days = summary.data?.from && summary.data.to ? answerDays(summary.data) : undefined;
  const lookups: Lookups = {
    keyName: (id) => { const k = keys.data?.keys.find((x) => x.id === id); return k ? { name: k.name || k.prefix, detail: id } : { name: id }; },
    model: (name) => models.data?.some((m) => m.name === name) ? `/models/${encodeURIComponent(name)}` : undefined,
    server: (name) => servers.data?.some((s) => s.name === name) ? `/servers/${encodeURIComponent(name)}` : undefined,
  };

  return (
    <Shell crumb="Evidence / Usage">
      <section className="max-w-6xl space-y-4 p-5" data-testid="usage">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Usage</h1>
          <p className="text-muted">Model requests, tokens, estimated cost, refused calls and errors, and MCP tool calls. All days are UTC days.</p>
        </div>
        {me && !admin ? <p role="alert" data-testid="usage-forbidden">Only admins can see Usage.</p> : (
          <>
            <Controls st={st} set={set} ready={!!ready} />
            <Filters st={st} set={set} keys={(keys.data?.keys ?? []).map((k) => ({ id: k.id, name: k.name, prefix: k.prefix, owner: k.owner }))} />
            {notes.length > 0 && (
              <ul className="space-y-1" role="status" data-testid="usage-problems">{notes.map((p) => <li key={p} className="rounded-md border border-warn bg-warn-soft p-2.5">{p}</li>)}</ul>
            )}
            <Body summary={summary} st={st} set={set} lookups={lookups} />
          </>
        )}
      </section>
    </Shell>
  );
}

type Lookups = { keyName: (id: string) => { name: string; detail?: string }; model: (n: string) => string | undefined; server: (n: string) => string | undefined };

// ---- Period, compare, export ----

function Controls({ st, set, ready }: { st: UsageState; set: (s: UsageState) => void; ready: boolean }) {
  const [custom, setCustom] = useState(st.range.kind === "custom");
  const [from, setFrom] = useState(st.range.kind === "custom" ? st.range.from : "");
  const [to, setTo] = useState(st.range.kind === "custom" ? st.range.to : "");
  const [why, setWhy] = useState("");
  useEffect(() => { if (st.range.kind === "custom") { setCustom(true); setFrom(st.range.from); setTo(st.range.to); } }, [st.range]);
  const limit = new Date().toISOString().slice(0, 10); // any day up to today, whatever period is open
  const apply = () => {
    const problem = !validDay(from) || !validDay(to) ? "Give both days, like 2026-12-01."
      : from > to ? "The first day is after the last day."
      : dayCount(from, to) > MAX_DAYS ? `A period is at most ${n(MAX_DAYS)} days.`
      : "";
    setWhy(problem);
    if (!problem) set({ ...st, range: { kind: "custom", from, to } });
  };
  const preset = st.range.kind === "preset" ? st.range.id : "";
  return (
    <div className="space-y-3 rounded-md border border-line bg-surface p-3" data-testid="usage-controls">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div role="group" aria-label="Period" className="flex flex-wrap items-center gap-1">
          {PRESETS.map(([id, label]) => (
            <Button key={id} type="button" variant={preset === id ? "primary" : "outline"} aria-pressed={preset === id} className="w-auto py-1"
              onClick={() => { setCustom(false); setWhy(""); set({ ...st, range: { kind: "preset", id } }); }}>{label}</Button>
          ))}
          <Button type="button" variant={st.range.kind === "custom" ? "primary" : "outline"} aria-pressed={st.range.kind === "custom"} aria-expanded={custom} className="w-auto py-1"
            onClick={() => setCustom(!custom)}>Custom</Button>
        </div>
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={st.compare} onChange={(e) => set({ ...st, compare: e.target.checked })} className="size-4 accent-[var(--color-accent)]" />
          Compare with the previous period
        </label>
        {ready && (
          <a href={`/api/usage/summary?${apiQuery(st, { format: "csv" })}`} download className={cn(link, "ml-auto")} data-testid="csv-summary">Download CSV (by day)</a>
        )}
      </div>
      {custom && (
        <form className="flex flex-wrap items-end gap-3" data-testid="custom-period" onSubmit={(e) => { e.preventDefault(); apply(); }}>
          <label className="grid gap-1"><span className="text-small text-muted">First day (UTC)</span>
            <input type="date" value={from} max={limit} onChange={(e) => setFrom(e.target.value)} className={field} aria-invalid={!!why || undefined} aria-describedby={why ? "period-why" : undefined} /></label>
          <label className="grid gap-1"><span className="text-small text-muted">Last day (UTC, included)</span>
            <input type="date" value={to} max={limit} onChange={(e) => setTo(e.target.value)} className={field} aria-invalid={!!why || undefined} aria-describedby={why ? "period-why" : undefined} /></label>
          <Button type="submit" variant="outline" className="w-auto">Show this period</Button>
          {why && <p id="period-why" role="alert" className="basis-full text-bad" data-testid="period-why">{why}</p>}
        </form>
      )}
    </div>
  );
}

// ---- Filters as chips ----

type KeyChoice = { id: string; name: string; prefix: string; owner?: string };
// A key is picked by its name. Its owner and prefix are added only to tell apart keys with the same name.
const keyText = (k: KeyChoice, all: KeyChoice[]) => `${k.name || k.prefix}${all.filter((o) => o.name === k.name).length > 1 ? ` (${[k.owner, k.prefix].filter(Boolean).join(", ")})` : ""}`;

function Filters({ st, set, keys }: { st: UsageState; set: (s: UsageState) => void; keys: KeyChoice[] }) {
  const [name, setName] = useState<FilterName>("model");
  const [value, setValue] = useState("");
  const [why, setWhy] = useState("");
  const id = useId();
  const active = FILTERS.filter((f) => st.filters[f]);
  const shown = (f: FilterName) => f === "key" ? (() => { const k = keys.find((x) => x.id === st.filters.key); return k ? keyText(k, keys) : st.filters.key; })() : f === "outcome"
    ? OUTCOMES.find(([v]) => v === st.filters.outcome)?.[1] : st.filters[f];
  const add = () => {
    const v = value.trim();
    const problem = filterProblem(name, v);
    setWhy(problem);
    if (problem) return;
    set({ ...st, filters: { ...st.filters, [name]: v } });
    setValue("");
  };
  const choose = (f: FilterName) => { setName(f); setValue(""); setWhy(""); };
  return (
    <div className="space-y-2" data-testid="usage-filters">
      {active.length > 0 && (
        <ul aria-label="Active filters" className="flex flex-wrap items-center gap-2">
          {active.map((f) => (
            <li key={f} data-testid={`chip-${f}`} className="inline-flex items-center gap-1 rounded-md border border-line bg-sunken py-0.5 pl-2.5 pr-0.5">
              <span><span className="text-muted">{FILTER_LABELS[f]}:</span> <span className="font-mono">{shown(f)}</span></span>
              <button type="button" aria-label={`Remove filter ${FILTER_LABELS[f]}: ${shown(f)}`} onClick={() => set({ ...st, filters: { ...st.filters, [f]: undefined } })}
                className="grid size-7 place-items-center rounded text-muted hover:bg-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-accent max-md:size-11">
                <span aria-hidden="true">×</span></button>
            </li>
          ))}
          <li><button type="button" className={link} onClick={() => set({ ...st, filters: {} })}>Clear all filters</button></li>
        </ul>
      )}
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add(); }} aria-label="Add a filter">
        <label className="grid gap-1"><span className="text-small text-muted">Filter by</span>
          <select value={name} onChange={(e) => choose(e.target.value as FilterName)} className={field} data-testid="filter-name">
            {FILTERS.map((f) => <option key={f} value={f}>{FILTER_LABELS[f]}</option>)}</select></label>
        <label className="grid gap-1" htmlFor={`${id}-value`}><span className="text-small text-muted">{FILTER_LABELS[name]}</span>
          {name === "key" ? (
            <select id={`${id}-value`} value={value} onChange={(e) => setValue(e.target.value)} className={field} data-testid="filter-value" aria-invalid={!!why || undefined}>
              <option value="">Pick a key by name</option>{keys.map((k) => <option key={k.id} value={k.id}>{keyText(k, keys)}</option>)}</select>
          ) : name === "outcome" || name === "ingress" ? (
            <select id={`${id}-value`} value={value} onChange={(e) => setValue(e.target.value)} className={field} data-testid="filter-value" aria-invalid={!!why || undefined}>
              <option value="">Choose</option>{(name === "outcome" ? OUTCOMES : INGRESS).map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
          ) : (
            <input id={`${id}-value`} value={value} onChange={(e) => setValue(e.target.value)} className={cn(field, "font-mono")} data-testid="filter-value" autoComplete="off"
              aria-invalid={!!why || undefined} aria-describedby={why ? `${id}-why` : undefined} />
          )}
        </label>
        <Button type="submit" variant="outline" className="w-auto">Add filter</Button>
        {why && <p id={`${id}-why`} role="alert" className="basis-full text-bad" data-testid="filter-why">{why}</p>}
      </form>
      {st.filters.group && (
        <p className="text-small text-muted" data-testid="group-note">The Audit links on this page leave out the group filter: Audit cannot filter by group.</p>
      )}
    </div>
  );
}

// ---- The page body: the states of the summary, then the cards ----

function Body({ summary, st, set, lookups }: { summary: UseQueryResult<SummaryAnswer>; st: UsageState; set: (s: UsageState) => void; lookups: Lookups }) {
  if (summary.isPending) return <p className="text-muted" role="status" data-testid="usage-loading">Loading…</p>;
  if (summary.isError) {
    const e = summary.error;
    const none = e instanceof ApiError && e.status === 404;
    return (
      <div className="space-y-2" role="alert" data-testid="usage-error">
        <p className="text-bad">{none ? "Not known: the console has no audit trail. Usage reads the audit trail in ClickHouse: turn on evidence.enabled in the Helm values." : errorText(e, "Usage")}</p>
        {!none && <Button type="button" variant="outline" className="w-auto py-1" onClick={() => summary.refetch()}>Retry</Button>}
      </div>
    );
  }
  const a = summary.data!;
  if (!a.summary) return <Fallback a={a} />;
  return <Board a={a} st={st} set={set} lookups={lookups} />;
}

// The summary table does not exist yet: the old answer (LLM requests per group and day) with the API's note.
function Fallback({ a: answer }: { a: Extract<SummaryAnswer, { summary: false }> }) {
  const a = { ...answer, usage: answer.usage ?? [], note: answer.note ?? "" }; // an answer with neither is an empty table, not a crash
  const tokens = a.usage.some((u) => u.inputTokens || u.outputTokens);
  const unpriced = [...new Set(a.usage.flatMap((u) => u.unpricedModels ?? []))];
  return (
    <div className="space-y-3" data-testid="usage-fallback">
      <p role="status" className="rounded-md border border-warn bg-warn-soft p-2.5" data-testid="fallback-note">
        {a.note} The tiles, the chart, the breakdowns, the filters and the CSV come when the table exists.
      </p>
      {unpriced.length > 0 && <p className="text-small text-warn">No price set for {unpriced.join(", ")}: their tokens are counted but not in the cost.</p>}
      <table className="w-full border-collapse text-body">
        <caption className="sr-only">LLM requests per group and day</caption>
        <thead><tr className="border-b border-line"><th className={th}>Day</th><th className={th}>Group</th><th className={cn(th, "text-right")}>Requests</th>
          {tokens && <><th className={cn(th, "text-right")}>Input tokens</th><th className={cn(th, "text-right")}>Output tokens</th></>}<th className={cn(th, "text-right")}>Cost</th></tr></thead>
        <tbody>
          {a.usage.map((u) => (
            <tr key={u.day + u.group} className="border-b border-line-soft">
              <td className="px-3 py-2 font-mono">{u.day}</td><td className="px-3 py-2">{u.group}</td><td className={num}>{n(u.requests)}</td>
              {tokens && <><td className={num}>{n(u.inputTokens)}</td><td className={num}>{n(u.outputTokens)}</td></>}
              <td className={num}>{u.cost !== undefined ? usd(u.cost) : <NoPrice />}</td>
            </tr>
          ))}
          {a.usage.length === 0 && <tr><td colSpan={6} className="px-3 py-6 text-muted">No LLM requests in this period.</td></tr>}
        </tbody>
      </table>
    </div>
  );
}

const NoPrice = () => <span data-testid="no-price" className="rounded bg-warn-soft px-1.5 py-0.5 text-small font-medium text-warn">no price</span>;

function Board({ a, st, set, lookups }: { a: Summary; st: UsageState; set: (s: UsageState) => void; lookups: Lookups }) {
  const days = answerDays(a);
  const audit = (extra: Partial<Record<FilterName, string>> = {}) => auditSearchFor(st, days, extra).search;
  // an empty current period still shows the chart when the compared previous period has calls (its outline is the answer)
  const empty = a.totals.requests === 0 && !(st.compare && (a.previous?.totals.requests ?? 0) > 0);
  // The first day of the table is partial, so a period that starts on it or before it is not complete; with compare, the previous period too.
  const early = days.from <= a.countedSince;
  const prevEarly = !early && !!a.previous && answerDays(a.previous).from <= a.countedSince;
  return (
    <>
      <p className={cn("text-small", early || prevEarly ? "text-warn" : "text-muted")} data-testid="counted-since">
        Counted since {a.countedSince}.{" "}
        {early ? "That first day is partial and days before it have no person, key, agent, tool or refusal figures. " : ""}
        {prevEarly ? "The previous period starts on that day or before it, so its figures may be incomplete and the changes against it may be wrong. " : ""}
        The period is {days.from === days.to ? days.from : `${days.from} to ${days.to}`} ({n(a.days)} day{a.days === 1 ? "" : "s"}){st.compare && a.previous ? `, compared with ${answerDays(a.previous).from} to ${answerDays(a.previous).to}` : ""}.
      </p>
      <Tiles list={tiles(a.totals, a.previous?.totals)} audit={audit} outcomeFilter={st.filters.outcome} unpricedModels={a.unpricedModels} lookups={lookups} />
      {empty ? (
        <p className="rounded-md border border-line bg-surface p-4 text-muted" role="status" data-testid="usage-empty">
          {Object.keys(st.filters).length > 0 ? "No calls match these filters in this period. Remove a filter or choose a longer period."
            : "No calls in this period. Calls appear here after the first request through the gateway."}
        </p>
      ) : (
        <>
          <ChartCard a={a} st={st} />
          <div className="grid gap-4 min-[1400px]:grid-cols-2">
            <ModelCard st={st} set={set} days={days} lookups={lookups} />
            <McpCard st={st} set={set} days={days} lookups={lookups} />
          </div>
          <WhoCard st={st} set={set} days={days} lookups={lookups} />
        </>
      )}
    </>
  );
}

// ---- Tiles ----

function Tiles({ list, audit, outcomeFilter, unpricedModels, lookups }: { list: Tile[]; outcomeFilter?: string; audit: (e?: Partial<Record<FilterName, string>>) => Record<string, string>; unpricedModels: string[]; lookups: Lookups }) {
  return (
    <ul aria-label="Totals" className="grid grid-cols-2 gap-3 min-[700px]:grid-cols-3 min-[1100px]:grid-cols-6" data-testid="tiles">
      {list.map((t) => (
        <li key={t.id} data-testid={`tile-${t.id}`} className="flex min-w-0 flex-col rounded-md border border-line bg-surface p-3">
          <span className="font-mono text-label font-medium uppercase tracking-[.12em] text-muted">{t.label}</span>
          <span className="mt-1 text-2xl font-semibold tabular-nums" data-testid="tile-value">{t.value}</span>
          {t.change && (
            <span data-testid="tile-change" data-tone={t.change.tone} className={cn("text-small", toneClass[t.change.tone])}>
              <span aria-hidden="true">{t.change.text}</span><span className="sr-only">{t.change.sr}</span>
            </span>
          )}
          {t.sub && <span className="text-small text-muted" data-testid="tile-sub">{t.sub}</span>}
          {t.id === "cost" && unpricedModels.length > 0 && (
            <span className="text-small" data-testid="tile-unpriced">
              No price: {unpricedModels.map((m, i) => (
                <span key={m}>{i > 0 && ", "}{lookups.model(m) ? <Link to={lookups.model(m)!} className={link}>{m}</Link> : m}</span>
              ))}</span>
          )}
          {/* with an Outcome filter, the Refused and Errors links would open another slice than the figure shows: they are left out */}
          {t.audit && !(t.outcome && outcomeFilter && outcomeFilter !== t.outcome) && (
            <Link to="/audit" search={(t.outcome ? { ...audit(), outcome: t.outcome } : audit()) as never} className={cn(link, "mt-auto pt-2 text-small")}
              aria-label={`${t.label}: see these calls in Audit`}>Audit</Link>
          )}
        </li>
      ))}
    </ul>
  );
}

// ---- Card frame, loading and failed states ----

function Card({ id, title, action, children }: { id: string; title: string; action?: ReactNode; children: ReactNode }) {
  const h = useId();
  return (
    <section aria-labelledby={h} data-testid={`card-${id}`} className="min-w-0 rounded-md border border-line bg-surface p-4">
      <header className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2 id={h} className="font-mono text-label font-medium uppercase tracking-[.12em] text-muted">{title}</h2>
        {action}
      </header>
      {children}
    </section>
  );
}

// A card reads its own breakdown: while it loads and when it fails, only this card says so.
function Read<T>({ q, children }: { q: UseQueryResult<T>; children: (d: T) => ReactNode }) {
  if (q.isPending) return <p className="text-muted" role="status" data-testid="card-loading">Loading…</p>;
  if (q.isError) return (
    <div className="space-y-2" role="alert" data-testid="card-error">
      <p className="text-bad">{errorText(q.error, "this")}</p>
      <Button type="button" variant="outline" className="w-auto py-1" onClick={() => q.refetch()}>Retry</Button>
    </div>
  );
  return <>{children(q.data!)}</>;
}

function Tabs<T extends string>({ id, label, tabs, value, onChange, children }: { id: string; label: string; tabs: readonly (readonly [T, string])[]; value: T; onChange: (t: T) => void; children: ReactNode }) {
  return (
    <>
      <div role="tablist" aria-label={label} className="mb-3 flex flex-wrap gap-1 border-b border-line"
        onKeyDown={(e) => { const next = nextTabId(tabs.map(([t]) => t), value, e.key); if (!next) return; e.preventDefault(); onChange(next as T); document.getElementById(`${id}-tab-${next}`)?.focus(); }}>
        {tabs.map(([t, name]) => (
          <button key={t} id={`${id}-tab-${t}`} role="tab" type="button" aria-selected={t === value} aria-controls={`${id}-panel`} tabIndex={t === value ? 0 : -1} onClick={() => onChange(t)}
            className={cn("-mb-px border-b-2 px-3 py-1.5 text-body focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent max-md:min-h-11",
              t === value ? "border-accent font-medium text-ink" : "border-transparent text-muted hover:text-ink")}>{name}</button>
        ))}
      </div>
      <div role="tabpanel" id={`${id}-panel`} aria-labelledby={`${id}-tab-${value}`} tabIndex={0} className="focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent">{children}</div>
    </>
  );
}

// ---- The daily chart ----

const hatch = (color: string): React.CSSProperties => ({ backgroundImage: `repeating-linear-gradient(135deg, ${color} 0 3px, transparent 3px 6px)`, boxShadow: `inset 0 0 0 1px ${color}` });
const fill = (s: Series): React.CSSProperties => ({ borderTop: "1px solid var(--color-surface)", ...(s.unpriced ? hatch(s.color) : { backgroundColor: s.color }) });
const swatch = (s: Series) => <i className="mr-1 inline-block size-2.5 align-baseline" style={s.unpriced ? hatch(s.color) : { backgroundColor: s.color }} aria-hidden="true" />;

function ChartCard({ a, st }: { a: Summary; st: UsageState }) {
  const series = modelSeries(a.models, a.unpricedModels);
  const from = a.from.slice(0, 10);
  const stack = stackDays(from, a.days, a.daily, a.models, series, a.previous ? { from: a.previous.from.slice(0, 10), daily: a.previous.daily } : undefined);
  const today = new Date().toISOString().slice(0, 10); // only the real UTC today is "so far"
  const barDays: BarDay[] = stack.map((d) => {
    return {
      day: d.day, total: d.total, prev: d.prev, today: d.day === today,
      label: `${dayName(d.day, a.days)}${d.day === today ? " (so far)" : ""}: ${d.total} calls, ${d.mcp} MCP tool calls${series.map((s) => `, ${d.models[s.key] ?? 0} ${s.label}${s.unpriced ? " (no price)" : ""}`).join("")}${d.rest > 0 ? `, ${d.rest} other` : ""}${d.prev !== undefined ? `. Previous period: ${d.prev}` : ""}`,
      attrs: { "data-mcp": d.mcp },
      segments: [
        { key: "mcp", value: d.mcp, className: "min-h-1 border-2 border-accent-text bg-accent-text/20" },
        { key: "rest", value: d.rest, className: "border border-muted bg-muted/30" },
        // the first model is the bottom segment
        ...[...series].reverse().map((s) => ({ key: s.key, value: d.models[s.key] ?? 0, style: fill(s) })),
      ],
    };
  });
  const mcp = stack.reduce((x, d) => x + d.mcp, 0), rest = stack.reduce((x, d) => x + d.rest, 0);
  const unpricedSeries = series.filter((s) => s.unpriced);
  return (
    <Card id="chart" title="Requests per day" action={<a href={`/api/usage/summary?${apiQuery(st, { format: "csv" })}`} download className={cn(link, "text-small")}>Download CSV</a>}>
      <DayBars days={barDays} ariaLabel="Requests per day, UTC days" testId="usage-bars" itemTestId="usage-day" height="h-40" />
      <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-small text-muted" aria-label="Legend" data-testid="legend">
        {series.map((s) => <li key={s.key}>{swatch(s)}{s.label} {n(s.requests)}{s.unpriced && <> <NoPrice /></>}</li>)}
        <li><i className="mr-1 inline-block size-2.5 border-2 border-accent-text bg-accent-text/20 align-baseline" aria-hidden="true" />MCP tool calls {n(mcp)}</li>
        {rest > 0 && <li><i className="mr-1 inline-block size-2.5 border border-muted bg-muted/30 align-baseline" aria-hidden="true" />Other calls {n(rest)}</li>}
        {a.previous && <li><i className="mr-1 inline-block size-2.5 border-2 border-dashed border-ink/60 align-baseline" aria-hidden="true" />Previous period</li>}
      </ul>
      {unpricedSeries.length > 0 && (
        <p className="mt-2 text-small" data-testid="chart-unpriced">
          Hatched: {unpricedSeries.map((s) => s.label).join(", ")} {unpricedSeries.length === 1 ? "has" : "have"} no price. Their tokens are counted, never priced as $0.
          {a.costNote && <span className="text-muted"> {a.costNote}</span>}
        </p>
      )}
      <details className="mt-3" data-testid="daily-figures">
        <summary className="cursor-pointer text-accent-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text">Daily figures</summary>
        <div className="relative mt-2 overflow-x-auto" role="region" aria-label="Calls per UTC day: the figures of the chart" tabIndex={0}>
          <table className="table! w-full min-w-[32rem] max-w-none! overflow-visible! border-collapse text-body [overflow-wrap:normal]">
            <caption className="sr-only">Calls per UTC day: by model, MCP tool calls, other calls and the previous period</caption>
            <thead><tr className="border-b border-line"><th className={th}>Day</th><th className={cn(th, "text-right")}>Requests</th>
              {series.map((s) => <th key={s.key} className={cn(th, "text-right")}>{s.label}{s.unpriced ? " (no price)" : ""}</th>)}
              <th className={cn(th, "text-right")}>MCP tool calls</th>{rest > 0 && <th className={cn(th, "text-right")}>Other calls</th>}
              {a.previous && <th className={cn(th, "text-right")}>Previous period</th>}
              <th className={cn(th, "text-right")}>Refused</th><th className={cn(th, "text-right")}>Errors</th></tr></thead>
            <tbody>
              {stack.map((d) => {
                const rows = a.daily.filter((r) => r.day === d.day);
                return (
                  <tr key={d.day} className="border-b border-line-soft">
                    <td className="whitespace-nowrap px-3 py-1.5 font-mono">{d.day}</td><td className={num}>{n(d.total)}</td>
                    {series.map((s) => <td key={s.key} className={num}>{n(d.models[s.key] ?? 0)}</td>)}
                    <td className={num}>{n(d.mcp)}</td>{rest > 0 && <td className={num}>{n(d.rest)}</td>}
                    {a.previous && <td className={num}>{n(d.prev ?? 0)}</td>}
                    <td className={num}>{n(rows.reduce((x, r) => x + r.refused, 0))}</td><td className={num}>{n(rows.reduce((x, r) => x + r.failed, 0))}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </details>
    </Card>
  );
}

// ---- Breakdown cards ----

type Days = { from: string; to: string };
const useBreakdown = (st: UsageState, by: string) => useQuery({ queryKey: ["usage", "breakdown", by, apiQuery(st, {})], retry: false,
  queryFn: () => getJSON<Breakdown>(`/api/usage/breakdown?${apiQuery(st, { by })}`) });
const csvLink = (st: UsageState, by: string) => (
  <a href={`/api/usage/breakdown?${apiQuery(st, { by, format: "csv" })}`} download className={cn(link, "text-small")} data-testid={`csv-${by}`}>Download CSV</a>
);

function ModelCard({ st, set, days, lookups }: { st: UsageState; set: (s: UsageState) => void; days: Days; lookups: Lookups }) {
  const q = useBreakdown(st, "model");
  return (
    <Card id="models" title="LLM by model" action={csvLink(st, "model")}>
      <Read q={q}>{(d) => <Table d={d} by="model" st={st} set={set} days={days} lookups={lookups} figures="llm" empty="No model requests in this period." />}</Read>
    </Card>
  );
}

function McpCard({ st, set, days, lookups }: { st: UsageState; set: (s: UsageState) => void; days: Days; lookups: Lookups }) {
  const q = useBreakdown(st, st.mcp);
  return (
    <Card id="mcp" title="MCP tool calls" action={csvLink(st, st.mcp)}>
      <Tabs id="mcp" label="MCP tool calls by" tabs={MCP} value={st.mcp} onChange={(mcp) => set({ ...st, mcp })}>
        <Read q={q}>{(d) => <Table d={d} by={st.mcp} st={st} set={set} days={days} lookups={lookups} figures="calls" empty="No MCP tool calls in this period." />}</Read>
      </Tabs>
    </Card>
  );
}

function WhoCard({ st, set, days, lookups }: { st: UsageState; set: (s: UsageState) => void; days: Days; lookups: Lookups }) {
  const q = useBreakdown(st, st.who);
  return (
    <Card id="who" title="Who" action={csvLink(st, st.who)}>
      <Tabs id="who" label="Usage by" tabs={WHO} value={st.who} onChange={(who) => set({ ...st, who })}>
        <p className="mb-2 text-small text-muted" data-testid="retention-note">
          Each person's email and each key's ID are kept in this summary for the evidence retention (default 1 year), as the audit records are.{" "}
          <Link to="/settings/evidence" className={link}>See Evidence export</Link>
        </p>
        <Read q={q}>{(d) => <Table d={d} by={st.who} st={st} set={set} days={days} lookups={lookups} figures="llm" empty={`No ${st.who === "ingress" ? "entrance" : st.who} figures in this period.`} />}</Read>
      </Tabs>
    </Card>
  );
}

// Calls figures (MCP): requests, refused, errors. LLM figures add tokens and cost. A model, tool or agent has no cost cell
// of 0: a model without a price is tagged "no price".
function Table({ d, by, st, set, days, lookups, figures, empty }: { d: Breakdown; by: string; st: UsageState; set: (s: UsageState) => void; days: Days; lookups: Lookups; figures: "llm" | "calls"; empty: string }) {
  if (d.rows.length === 0) return <p className="text-muted" data-testid="table-empty">{empty}</p>;
  const llm = figures === "llm";
  const filterName = FILTER_OF[by];
  return (
    <>
      <div className="relative overflow-x-auto" role="region" aria-label={`Usage by ${by}, scrolls sideways when narrow`} tabIndex={0}>
      {/* class "table": the phone rule of index.css makes a table a scrolling block; here the wrapper scrolls and the table keeps its columns */}
      <table className="table! w-full min-w-[32rem] max-w-none! overflow-visible! border-collapse [overflow-wrap:normal] text-body" data-testid={`table-${by}`}>
        <caption className="sr-only">Usage by {by}, the top {d.top} by requests</caption>
        <thead><tr className="border-b border-line">
          <th className={th}>{by === "ingress" ? "Entrance" : by[0].toUpperCase() + by.slice(1)}</th>
          <th className={cn(th, "text-right")}>Requests</th><th className={cn(th, "text-right")}>Refused</th><th className={cn(th, "text-right")}>Errors</th>
          {llm && <><th className={cn(th, "text-right")}>Tokens</th><th className={cn(th, "text-right")}>Cost</th></>}
          <th className={th}><span className="sr-only">Actions</span></th>
        </tr></thead>
        <tbody>
          {d.rows.map((r) => <Row key={`${r.name}\u0000${r.server ?? ""}\u0000${r.other ?? ""}`} r={r} by={by} d={d} st={st} set={set} days={days} lookups={lookups} llm={llm} filterName={filterName} />)}
        </tbody>
      </table>
      </div>
      {d.names > d.top && <p className="mt-2 text-small text-muted">{n(d.names)} names in all: the top {d.top} and the rest as Other.</p>}
    </>
  );
}

function Row({ r, by, d, st, set, days, lookups, llm, filterName }: { r: BreakdownRow; by: string; d: Breakdown; st: UsageState; set: (s: UsageState) => void; days: Days; lookups: Lookups; llm: boolean; filterName: FilterName }) {
  const value = rowFilter(by, r);
  const label = rowName(by, r);
  const key = by === "key" && value ? lookups.keyName(value) : undefined;
  const to = by === "model" ? lookups.model(r.name) : by === "server" || by === "tool" ? lookups.server(by === "tool" ? r.server ?? "" : r.name) : undefined;
  const agent = by === "agent" && value ? `/agents` : undefined;
  const name = r.other ? `Other (${n(d.names - d.top)} more)` : key ? key.name : label;
  const nameNode = to ? <Link to={to} className={link}>{name}</Link>
    : agent ? <Link to={agent} search={{ agent: value } as never} className={link}>{name}</Link> : <span className={r.name === "" ? "text-muted" : undefined}>{name}</span>;
  // What a click on the row adds: its value (a tool also names its server). The Audit link carries the same, minus the group:
  // Audit has no group filter.
  const patch: Partial<Record<FilterName, string>> = !value ? {} : by === "tool" ? { tool: value, ...(r.server && filterProblem("server", r.server) === "" ? { server: r.server } : {}) } : { [filterName]: value };
  const already = value !== undefined && Object.entries(patch).every(([k, v]) => st.filters[k as FilterName] === v);
  const canAudit = !r.other && by !== "group" && value !== undefined;
  return (
    <tr className={cn("border-b border-line-soft", r.other && "text-muted")} data-testid={`row-${by}`} data-name={r.other ? "Other" : r.name}>
      <td className="min-w-32 px-3 py-2 [overflow-wrap:anywhere]">
        {nameNode}{by === "tool" && r.server && <span className="block text-small text-muted">{r.server}</span>}
        {key?.detail && <span className="block font-mono text-small text-muted">{key.detail}</span>}
      </td>
      <td className={num}>{n(r.requests)}</td><td className={num}>{n(r.refused)}</td><td className={num}>{n(r.failed)}</td>
      {llm && <>
        <td className={num}>{compact(r.inputTokens + r.outputTokens)}</td>
        <td className={num}>
          {r.cost !== undefined && usd(r.cost)}
          {(r.unpricedTokens > 0 || r.priced === false) && <>{r.cost !== undefined && " "}<NoPrice /></>}
          {r.cost === undefined && r.unpricedTokens === 0 && r.priced !== false && <span className="text-muted">–</span>}
        </td>
      </>}
      <td className="whitespace-nowrap px-3 py-2 text-right text-small">
        {value !== undefined && !already && (
          <button type="button" className={link} aria-label={`Filter by ${label}`} onClick={() => set({ ...st, filters: { ...st.filters, ...patch } })}>Filter</button>
        )}
        {canAudit && <> <Link to="/audit" search={auditSearchFor(st, days, patch).search as never} className={link} aria-label={`${label}: see these calls in Audit`}>Audit</Link></>}
      </td>
    </tr>
  );
}

