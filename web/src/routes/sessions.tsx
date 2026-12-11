import { useEffect, useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useMe } from "@/api";
import { Empty, ErrorWithRetry, Lines, Problems } from "@/components/detail";
import { MostRefusedCard } from "@/components/most-refused-card";
import { useOpened } from "@/components/sessions-nav";
import { Shell } from "@/components/shell";
import { ToolHealthCard } from "@/components/tool-health-card";
import { Button } from "@/components/ui/button";
import { Badge, LockBadge, MiniBar, MiniColumns, Swatch, Vz } from "@/components/viz";
import { useSessions } from "@/lib/sessions-data";
import { forbiddenKindText } from "@/lib/detail";
import { keyShaped } from "@/lib/usage";
import {
  GROUPS, OUTCOMES, PAGE, PERIODS, STEP_FILTERS, csvQuery, groupLabel, guardWords, isWide, length, listSearch, ms, num, range, readCard, readList, replayParams, sourceWords, valueLabel, whoWords,
  type ListState, type SessionRow,
} from "@/lib/sessions";
import { daysWords } from "@/lib/tool-health";

// Evidence / Sessions (0.8.0, P3; design 4, screen 1): what each agent or person did in a time range, one card for each session.
// Data: GET /api/sessions (docs/audit.md#sessions-experimental). The page shows metadata only: no prompt, answer or tool content.
// Every choice is in the address, so a reload or a pasted link keeps it. Text from the API (a tool or agent name) is shown as text.

const field = "min-w-0 rounded-md border border-line bg-surface px-2.5 py-1.5 text-body outline-none focus:border-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent max-md:min-h-11";

export function SessionsPage() {
  const opened = useOpened();
  const me = useMe().data;
  const admin = me?.role === "admin";
  const given = useSearch({ strict: false }) as Record<string, string | undefined>;
  const navigate = useNavigate();
  const { state, notes } = readList(given);
  // A part of the address that is not valid (a pasted key above all) is removed from the address at once and named here.
  const [named, setNamed] = useState<string[]>(() => (opened.note ? [opened.note] : []));
  useEffect(() => { opened.note = ""; }, []);
  const notesKey = JSON.stringify(notes);
  useEffect(() => {
    if (notes.length === 0) return;
    setNamed(notes);
    navigate({ to: "/sessions", search: listSearch(state) as never, replace: true });
  }, [notesKey]); // eslint-disable-line react-hooks/exhaustive-deps
  const set = (next: ListState) => { setNamed([]); navigate({ to: "/sessions", search: listSearch(next) as never }); };
  const res = useSessions(state, admin);
  useEffect(() => { opened.list = JSON.stringify(listSearch(state)); }, [state]);

  return (
    <Shell crumb="Evidence / Sessions">
      <section className="max-w-6xl space-y-4 p-5" data-testid="sessions">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Sessions</h1>
          <p className="text-muted">Calls grouped into sessions. A client session ID is used when the client sends one; otherwise 30 minutes without calls ends a session. All times are UTC. No content is shown here.</p>
        </div>
        {me && !admin ? <p role="alert" data-testid="sessions-forbidden">{forbiddenKindText("session")}</p> : (
          <>
            <Controls st={state} set={set} setNamed={setNamed} />
            <Problems items={named} />
            {/* The Tool health and Most refused cards (P4): whole UTC days, for the period of the list (or the days of the card row that opened it). */}
            <div data-testid="sessions-cards-slot" className="grid gap-3">
              <ToolHealthCard st={state} />
              <MostRefusedCard st={state} after={!res.isFetching} />
            </div>
            <ActiveFilter st={state} set={set} />
            <List res={res} st={state} set={set} />
          </>
        )}
      </section>
    </Shell>
  );
}

function Controls({ st, set, setNamed }: { st: ListState; set: (s: ListState) => void; setNamed: (n: string[]) => void }) {
  const [text, setText] = useState(st.q);
  useEffect(() => setText(st.q), [st.q]); // Back and Forward change the box too
  const search = (e: { preventDefault(): void }) => {
    e.preventDefault();
    const q = text.trim();
    if (keyShaped(q)) { setNamed(["A key value is never accepted here. Search by a person, agent, server, tool or model name."]); return; }
    set({ ...st, q, page: 1 });
  };
  return (
    <form onSubmit={search} className="grid gap-3 rounded-md border border-line bg-surface p-3 sm:grid-cols-2 lg:grid-cols-4" data-testid="sessions-controls" role="search" aria-label="Sessions">
      <label className="grid gap-1"><span className="text-small text-muted">Period</span>
        <select value={st.from ? "days" : st.period} onChange={(e) => set({ ...st, period: e.target.value as ListState["period"], from: "", to: "", page: 1 })} className={field}>
          {st.from && <option value="days" disabled>{daysWords(st.from, st.to)}</option>}
          {PERIODS.map(([v, t]) => <option key={v} value={v} disabled={v === "30d" && isWide(st.by)}>{t}{v === "30d" && isWide(st.by) ? " (not for this grouping)" : ""}</option>)}
        </select></label>
      <label className="grid gap-1"><span className="text-small text-muted">Group by</span>
        <select value={st.by} onChange={(e) => { const by = e.target.value as ListState["by"]; set({ ...st, by, period: isWide(by) && st.period === "30d" ? "7d" : st.period, page: 1 }); }} className={field}>
          {GROUPS.map(([v, t]) => <option key={v} value={v}>{t}</option>)}
        </select></label>
      <label className="grid gap-1"><span className="text-small text-muted">Outcome</span>
        <select value={st.outcome} onChange={(e) => set({ ...st, outcome: e.target.value as ListState["outcome"], page: 1 })} className={field}>
          {OUTCOMES.map(([v, t]) => <option key={v} value={v}>{t}</option>)}
        </select></label>
      <div className="grid gap-1 sm:col-span-2 lg:col-span-4">
        <label htmlFor="sessions-q" className="text-small text-muted">Search</label>
        <div className="flex flex-wrap gap-2">
          <input id="sessions-q" type="search" value={text} maxLength={200} onChange={(e) => setText(e.target.value)} placeholder="Person, agent, key ID, server, tool or model" className={`${field} min-w-56 flex-1`} />
          <Button type="submit" variant="outline" className="w-auto">Search</Button>
        </div>
      </div>
    </form>
  );
}

// The words of an empty list: what was asked for, so the person can tell "nothing happened" from "my filter is too narrow".
// "with a refused call (tool linear · create_issue, reason no-rule)": the outcome and the step filter of a card row, in words.
const callWords = (st: ListState) => {
  const what = [st.server && `server ${st.server}`, st.tool && `tool ${st.tool}`, st.model && `model ${st.model}`, st.reason && `reason ${st.reason === "none" ? "none recorded" : st.reason}`].filter(Boolean).join(", ");
  return `${st.outcome === "refused" ? "with a refused call" : st.outcome === "failed" ? "with a failed call" : what ? "with a call" : ""}${what ? ` (${what})` : ""}`;
};
const asked = (st: ListState) => [st.from ? daysWords(st.from, st.to) : PERIODS.find(([v]) => v === st.period)![1].toLowerCase(), callWords(st), st.q ? `that match “${st.q}”` : ""].filter(Boolean).join(" ");

// Shown when a card row (or an address) set a step filter or days: what the list is narrowed to, and a button to clear it.
function ActiveFilter({ st, set }: { st: ListState; set: (s: ListState) => void }) {
  if (!st.from && !STEP_FILTERS.some((k) => st[k])) return null;
  const clear = () => set({ ...st, outcome: "any", server: "", tool: "", model: "", reason: "", from: "", to: "", page: 1 });
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md border border-line bg-surface p-2.5" data-testid="sessions-active-filter">
      <span className="min-w-0 text-small [overflow-wrap:anywhere]">Sessions {callWords(st) || "in"}{st.from ? ` · ${daysWords(st.from, st.to)}` : ""}.</span>
      <Button type="button" variant="outline" className="w-auto" onClick={clear}>Show all sessions</Button>
    </div>
  );
}

function List({ res, st, set }: { res: ReturnType<typeof useSessions>; st: ListState; set: (s: ListState) => void }) {
  const opened = useOpened();
  const rows = res.data?.sessions ?? [];
  // The bars are scaled to the largest session of this page; the words under the legend say the three maxima.
  const max = { dur: Math.max(0, ...rows.map((r) => ms(r.end) - ms(r.start))), steps: Math.max(0, ...rows.map((r) => r.steps)), tokens: Math.max(0, ...rows.map((r) => r.tokens)) };
  // Back or Esc from a replay: the card that was opened gets the focus when the list is there. If the person has moved on before the
  // data came (a field was focused, a click anywhere), the focus is theirs: the request is dropped, as TitleHeading does for a panel (W3).
  useEffect(() => {
    if (!opened.address) return;
    const drop = () => { opened.address = ""; };
    document.addEventListener("focusin", drop);
    document.addEventListener("pointerdown", drop);
    return () => { document.removeEventListener("focusin", drop); document.removeEventListener("pointerdown", drop); };
  }, []);
  useEffect(() => {
    if (!opened.address || rows.length === 0) return;
    const el = [...document.querySelectorAll<HTMLElement>("[data-session]")].find((e) => e.dataset.session === opened.address);
    opened.address = "";
    el?.focus();
  }, [res.data]); // eslint-disable-line react-hooks/exhaustive-deps

  if (res.isError) return <ErrorWithRetry error={res.error} what="the sessions" onRetry={() => res.refetch()} />;
  if (res.isLoading) return <div role="status" aria-label="Loading sessions" data-testid="sessions-loading"><Lines /></div>;
  if (!res.data) return null;
  const a = res.data;
  const calls = rows.reduce((t, r) => t + r.steps, 0);
  const first = a.offset + 1, last = a.offset + rows.length;
  return (
    <>
      {a.filling && <p role="status" className="rounded-md border border-warn bg-warn-soft p-2.5" data-testid="sessions-filling">Older calls are still being copied into the sessions table, so earlier sessions may be missing for now.</p>}
      {a.cardFieldsMissing && <p role="status" className="rounded-md border border-warn bg-warn-soft p-2.5" data-testid="sessions-card-missing">Some details of these sessions could not be read just now: who the agent acts for, the guard counts and the calls over time. The cards do not show them, and a missing number does not mean zero. The sessions, their times and their counts are complete. Reload the page to try again.</p>}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-small text-muted" aria-label="Colour key">
        <span><Swatch tone="model" />model call</span><span><Swatch tone="tool" />tool call</span><span><Swatch tone="bad" />refused</span><span><Swatch tone="warn" />failed</span>
        {rows.length > 0 && <span data-testid="sessions-scale">Bars are scaled to the largest session on this page: {num(max.steps)} calls, {length(max.dur)}, {num(max.tokens)} tokens.</span>}
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-small text-muted" data-testid="sessions-count">
          {rows.length === 0 ? "0 sessions" : `${num(rows.length)} ${rows.length === 1 ? "session" : "sessions"} on this page (${num(first)}–${num(last)}) · ${num(calls)} calls · newest first`}
        </span>
        {rows.length > 0 && <a href={`/api/sessions?${csvQuery(st)}`} download className="text-small text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text">Export CSV</a>}
      </div>
      {rows.length === 0 ? (
        <div className="rounded-md border border-line bg-surface p-4" data-testid="sessions-empty">
          <Empty>No sessions {asked(st)}.</Empty>
          <p className="mt-1 text-small text-muted">{st.outcome !== "any" || st.q ? "Try All outcomes, clear the search or choose a longer period." : "Calls appear here when audit is on and an agent or person has made a call. "}
            {a.since && Date.parse(a.since) > Date.parse(a.period.from) ? `The sessions table counts calls since ${a.since.slice(0, 10)}.` : ""}</p>
        </div>
      ) : (
        <ul className="rounded-md border border-line bg-surface" aria-label="Sessions, newest first" data-testid="sessions-list">
          {rows.map((r) => <Card key={r.address} r={r} max={max} />)}
        </ul>
      )}
      {(st.page > 1 || a.hasMore) && (
        <nav aria-label="Pages" className="flex items-center justify-between gap-2">
          <Button type="button" variant="outline" className="w-auto" disabled={st.page <= 1} onClick={() => set({ ...st, page: st.page - 1 })}>Previous</Button>
          <span className="text-small text-muted">Page {st.page}{a.hasMore ? "" : " (last)"}</span>
          <Button type="button" variant="outline" className="w-auto" disabled={!a.hasMore} onClick={() => set({ ...st, page: st.page + 1 })}>Next</Button>
        </nav>
      )}
      <p className="text-small text-muted">A page has {PAGE} sessions. {a.since ? `The sessions table counts calls since ${a.since.slice(0, 10)}. ` : ""}Refused and failed counts equal the Audit counts for the same period.</p>
    </>
  );
}

function Card({ r, max }: { r: SessionRow; max: { dur: number; steps: number; tokens: number } }) {
  const opened = useOpened();
  const dur = ms(r.end) - ms(r.start);
  const ok = Math.max(0, r.steps - r.refused - r.failed);
  // A name that looks like a key (a tool name can hold anything) is shown as text and never put in an address: no link is made for it.
  const openable = !keyShaped(r.value);
  const card = readCard(r);
  const peak = card.calls ? Math.max(...card.calls) : 0;
  const guard = guardWords(card.guard);
  return (
    <li className="relative border-t border-line-soft first:border-t-0 hover:bg-hover" data-testid="session-card">
      <div className="grid gap-x-6 gap-y-1.5 p-3 min-[860px]:grid-cols-[minmax(280px,1fr)_minmax(0,2fr)]">
        <div className="grid min-w-0 content-start gap-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            {!openable ? <span className="font-medium [overflow-wrap:anywhere]" data-testid="session-nolink">{valueLabel(r.group, r.value)} <span className="font-normal text-muted">(not linked: the name looks like a key)</span></span> : <Link to="/sessions/$group/$value/$start" params={replayParams(r.address)} data-session={r.address} data-testid="session-link"
              className="font-medium [overflow-wrap:anywhere] after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-accent-text"
              onClick={() => { opened.address = r.address; }}>{valueLabel(r.group, r.value)}</Link>}
            {r.captured && <LockBadge />}
          </div>
          <span className="text-small text-muted">{[r.group !== "agent-run" && groupLabel(r.group), whoWords(r), sourceWords(r.source, r.clientProgram)].filter(Boolean).join(" · ")}</span>
          <span className="font-mono text-small text-muted">{range(r.start, r.end)} · {length(dur)}</span>
          {r.platform && <span className="text-small text-muted [overflow-wrap:anywhere]" data-testid="session-platform">Declared platform: {r.platform}</span>}
          {(r.models.length > 0 || r.servers.length > 0) && (
            <span className="text-small text-muted [overflow-wrap:anywhere]">{[r.models.length > 0 && `Models: ${r.models.join(", ")}`, r.servers.length > 0 && `Servers: ${r.servers.join(", ")}`].filter(Boolean).join(" · ")}</span>
          )}
        </div>
        <div className="grid min-w-0 grid-cols-2 gap-x-5 gap-y-2 min-[860px]:col-start-2 min-[860px]:row-start-1 lg:grid-cols-4">
          <Vz name="Duration" value={<b className="font-medium text-ink">{length(dur)}</b>} bar={<MiniBar parts={[{ value: dur, tone: "model" }]} max={max.dur} label={`${length(dur)}, scale ${length(max.dur)}`} />} />
          <Vz name="Calls" value={<><b className="font-medium text-ink">{num(r.modelCalls)}</b> model · <b className="font-medium text-ink">{num(r.toolCalls)}</b> tool</>}
            bar={<MiniBar parts={[{ value: r.modelCalls, tone: "model" }, { value: r.toolCalls, tone: "tool" }]} max={max.steps} label={`${num(r.modelCalls)} model calls, ${num(r.toolCalls)} tool calls, scale ${num(max.steps)}`} />} />
          {card.split && r.tokens > 0
            ? <Vz name="Tokens" value={<><b className="font-medium text-ink">{num(card.input)}</b> in · <b className="font-medium text-ink">{num(card.output)}</b> out</>}
                bar={<MiniBar parts={[{ value: card.input, tone: "model" }, { value: card.output, tone: "quiet" }]} max={max.tokens} label={`${num(card.input)} input tokens, ${num(card.output)} output tokens, scale ${num(max.tokens)}`} />} />
            : <Vz name="Tokens" value={r.tokens > 0 ? <b className="font-medium text-ink">{num(r.tokens)}</b> : "none, no model calls"}
                bar={<MiniBar parts={[{ value: r.tokens, tone: "model" }]} max={max.tokens} label={r.tokens > 0 ? `${num(r.tokens)} tokens, scale ${num(max.tokens)}` : "No tokens"} />} />}
          <Vz name="Outcome" value={<><b className="font-medium text-ink">{num(ok)}</b> OK · <b className="font-medium text-ink">{num(r.refused)}</b> refused · <b className="font-medium text-ink">{num(r.failed)}</b> failed</>}
            bar={<MiniBar parts={[{ value: ok, tone: "model" }, { value: r.refused, tone: "bad" }, { value: r.failed, tone: "warn" }]} max={r.steps} label={`${num(ok)} OK, ${num(r.refused)} refused, ${num(r.failed)} failed of ${num(r.steps)} calls`} />} />
          {card.calls && (
            <div className="col-span-2 lg:col-span-4">
              <Vz name="Calls over time" value={<>most <b className="font-medium text-ink">{num(peak)}</b> in one twelfth of the session</>}
                bar={<MiniColumns tone="quiet" counts={card.calls} max={peak} label={`Calls over time, in 12 equal parts of the session, from the start: ${card.calls.map(num).join(", ")}. The most in one part is ${num(peak)}.`} />} />
            </div>
          )}
        </div>
        <div className="flex flex-wrap content-start gap-1.5 min-[860px]:col-span-2 min-[860px]:row-start-2">
          {r.refused > 0 && <Badge tone="bad">{num(r.refused)} refused</Badge>}
          {r.failed > 0 && <Badge tone="warn">{num(r.failed)} failed</Badge>}
          {r.refused === 0 && r.failed === 0 && <Badge tone="ok">all OK</Badge>}
          <Badge>{num(r.steps)} {r.steps === 1 ? "call" : "calls"}</Badge>
          {card.ingress && <Badge title="The entrance of the calls">{card.ingress === "public" ? "Public entrance" : "Private entrance"}</Badge>}
          {guard.map((w) => <Badge key={w} title="The guard acted on these calls" >{w}</Badge>)}
        </div>
      </div>
    </li>
  );
}
