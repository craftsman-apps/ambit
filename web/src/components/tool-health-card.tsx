import { Link } from "@tanstack/react-router";
import { ErrorWithRetry, Empty, Lines } from "@/components/detail";
import { MiniBar, Vz } from "@/components/viz";
import { useToolHealth } from "@/lib/sessions-data";
import { keyShaped } from "@/lib/usage";
import { num, type ListState, type Period } from "@/lib/sessions";
import { daysWords, isSmall, maxCalls, percent, rowSearch, shareScale, shareWords, type ToolHealthRow } from "@/lib/tool-health";

// Tool health (0.8.0, P4; design 2.6, idea 1): which tools fail or are slow, from the daily usage summary, so the days are whole UTC days. Every
// number has a bar and its exact number as text. Refused is pale red and failed is pale amber, and both are also written as words. A row opens the
// sessions that had a failed call to the tool. Tool and server names come from the API and are shown as text.

const PEOPLE = "People with at least one failed call to this tool in these days, counted by email (or by the token's subject when a call has no email, no agent and no key). Most refused counts people by the same rule.";

export function ToolHealthCard({ st }: { st: ListState }) {
  const res = useToolHealth(st, true);
  return (
    <section aria-labelledby="tool-health-h" className="rounded-md border border-line bg-surface p-3" data-testid="tool-health">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 id="tool-health-h" className="text-h2 font-semibold">Tool health</h2>
        {res.data && <span className="font-mono text-label uppercase text-muted" data-testid="tool-health-days">{daysWords(res.data.from, res.data.to)}</span>}
      </div>
      {res.isError ? <ErrorWithRetry error={res.error} what="Tool health" onRetry={() => res.refetch()} />
        : res.isLoading ? <div role="status" aria-label="Loading tool health"><Lines /></div>
        : res.data ? <Body rows={res.data.tools} totals={res.data.totals} period={st.period} />
        : null}
    </section>
  );
}

function Body({ rows, totals, period }: { rows: ToolHealthRow[]; period: Period; totals: { tools: number; calls: number; failed: number } }) {
  const maxC = maxCalls(rows), scale = shareScale(rows);
  const small = rows.some((r) => isSmall(r.calls));
  return (
    <>
      {rows.length === 0 ? <div className="py-2" data-testid="tool-health-empty"><Empty>No failed or slow calls in this period.</Empty></div> : (
        <ul className="mt-1" aria-label="Tools that failed or were slow, worst first" data-testid="tool-health-rows">
          {rows.map((r) => <Row key={`${r.server}\u0000${r.tool}`} r={r} maxC={maxC} scale={scale} period={period} />)}
        </ul>
      )}
      <p className="mt-1 text-small text-muted" data-testid="tool-health-note">
        {num(totals.calls)} tool {totals.calls === 1 ? "call" : "calls"} to {num(totals.tools)} {totals.tools === 1 ? "tool" : "tools"}, {num(totals.failed)} failed. Days are whole UTC days: Last 24 hours is yesterday and today.
        Shares are of all calls to the tool; “over 2 s” means longer than 2 seconds.
        {rows.length > 0 && <> Bars: calls up to {num(maxC)}; shares up to {percent(scale, 1)} of a tool’s calls{small ? `; a tool with fewer than 20 calls shows its counts only, so one failed call is never “100 %”` : ""}. Choose a tool to open the sessions with a failed call.</>}
      </p>
    </>
  );
}

const name = (r: ToolHealthRow) => [r.server, r.tool].filter(Boolean).join(" · ");

function Row({ r, maxC, scale, period }: { r: ToolHealthRow; maxC: number; scale: number; period: Period }) {
  const search = keyShaped(r.server) || keyShaped(r.tool) ? null : rowSearch(r.address, period);
  const share = (label: string, count: number, value: number, tone: "warn" | "bad" | "quiet") => (
    <Vz name={label} value={<b className="font-medium text-ink">{shareWords(count, r.calls)}</b>}
      bar={<MiniBar parts={[{ value, tone }]} max={scale} label={`${label}: ${shareWords(count, r.calls)} of the calls, scale ${percent(scale, 1)}`} />} />
  );
  return (
    <li className="grid gap-1.5 border-t border-line-soft py-2 first:border-t-0" data-testid="tool-health-row">
      <div className="min-w-0 font-mono text-small [overflow-wrap:anywhere]">
        {search ? <Link to="/sessions" search={search as never} className="text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text">{name(r)}</Link>
          : <span>{name(r)} <span className="font-sans text-muted">(not linked: the name looks like a key)</span></span>}
        {" "}<span className="font-sans text-muted" title={PEOPLE} data-testid="tool-health-people">· {num(r.peopleAffected)} {r.peopleAffected === 1 ? "person" : "people"} with a failed call</span>
      </div>
      <div className="grid grid-cols-2 gap-x-5 gap-y-2 min-[700px]:grid-cols-5">
        <Vz name="Calls" value={<b className="font-medium text-ink">{num(r.calls)}</b>} bar={<MiniBar parts={[{ value: r.calls, tone: "model" }]} max={maxC} label={`Calls: ${num(r.calls)}, scale ${num(maxC)}`} />} />
        {share("Failed", r.failed, r.failedShare, "warn")}
        {share("Refused", r.refused, r.refusedShare, "bad")}
        {share("Over 2 s", r.over2s, r.over2sShare, "quiet")}
        {share("Over 10 s", r.over10s, r.over10sShare, "quiet")}
      </div>
    </li>
  );
}
