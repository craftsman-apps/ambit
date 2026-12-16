import { Link } from "@tanstack/react-router";
import { useMe, useModels, useServers } from "@/api";
import { ErrorWithRetry, Empty, Lines } from "@/components/detail";
import { Button } from "@/components/ui/button";
import { Badge, MiniBar, Vz } from "@/components/viz";
import { useMostRefused } from "@/lib/sessions-data";
import { keyShaped } from "@/lib/usage";
import { num, type ListState, type Period } from "@/lib/sessions";

const plural = (n: number, one: string, many: string) => `${num(n)} ${n === 1 ? one : many}`;
import { actions, daysWords, reasonWords, rowSearch, ruleSearch, safeNames, showName, type MostRefusedRow } from "@/lib/tool-health";

// Most refused (0.8.0, P4; design 2.6, idea 3): what people asked for that policy refused, so an admin can add a rule or ask for the app. One row for
// each tool or model and reason. A row opens the sessions behind it (the same number of sessions as the row says); the buttons are for admins.

// `after` is true once the list has its answer: the card cuts all the sessions of the period like the list does (about 1 s for 7 days at
// 1 million calls a day), so it asks after the list and the list is never the slower for it.
export function MostRefusedCard({ st, after }: { st: ListState; after: boolean }) {
  const res = useMostRefused(st, after);
  const me = useMe().data;
  const servers = useServers(), models = useModels();
  return (
    <section aria-labelledby="most-refused-h" className="rounded-md border border-line bg-surface p-3" data-testid="most-refused">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 id="most-refused-h" className="text-h2 font-semibold">Most refused</h2>
        {res.data && <span className="font-mono text-label uppercase text-muted" data-testid="most-refused-days">{daysWords(res.data.from, res.data.to)}</span>}
      </div>
      {res.isError ? <ErrorWithRetry error={res.error} what="Most refused" onRetry={() => res.refetch()} />
        : res.isLoading ? <div role="status" aria-label="Loading most refused"><Lines /></div>
        : res.data ? (
          <>
            {res.data.filling && <p role="status" className="mt-1 rounded-md border border-warn bg-warn-soft p-2" data-testid="most-refused-filling">Older calls are still being copied into the sessions table, so earlier refusals may be missing for now.</p>}
            {res.data.rows.length === 0 ? <div className="py-2" data-testid="most-refused-empty"><Empty>No refused calls in this period.</Empty></div> : (
              <ul className="mt-1" aria-label="Most refused, most refusals first" data-testid="most-refused-rows">
                {res.data.rows.map((r) => <Row key={`${r.server}\u0000${r.tool}\u0000${r.model}\u0000${r.reason}`} r={r} rows={res.data.rows} role={me?.role} period={st.period}
                  known={{ servers: servers.data, models: models.data }} />)}
              </ul>
            )}
            <p className="mt-1 text-small text-muted">
              Whole UTC days: Last 24 hours is yesterday and today. People are counted by email (or by the token’s subject when a call has no email, no agent and no key). A refused call that names no model, server or tool is not listed.
              {res.data.rows.length > 0 && <> Bars are scaled to the row with the most: {plural(Math.max(...res.data.rows.map((r) => r.refused)), "refusal", "refusals")}, {plural(Math.max(...res.data.rows.map((r) => r.people)), "person", "people")}, {plural(Math.max(...res.data.rows.map((r) => r.sessions)), "session", "sessions")}. Choose a name to open its sessions.</>}
            </p>
          </>
        ) : null}
    </section>
  );
}

function Row({ r, rows, role, known, period }: { r: MostRefusedRow; rows: MostRefusedRow[]; role: string | undefined; period: Period; known: Parameters<typeof actions>[2] }) {
  const label = r.target === "model" ? showName(r.model) : [showName(r.server), showName(r.tool)].filter(Boolean).join(" · ");
  const search = safeNames(r) ? rowSearch(r.address, period) : null;
  const a = actions(role, r, known);
  const max = { refused: Math.max(...rows.map((x) => x.refused)), people: Math.max(...rows.map((x) => x.people)), sessions: Math.max(...rows.map((x) => x.sessions)) };
  const link = "text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";
  return (
    <li className="grid gap-1.5 border-t border-line-soft py-2 first:border-t-0" data-testid="most-refused-row">
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <Badge>{r.target === "model" ? "Model" : "Tool"}</Badge>
        <span className="min-w-0 font-mono text-small [overflow-wrap:anywhere]">
          {search ? <Link to="/sessions" search={search as never} className={link}>{label}</Link> : <span>{label} <span className="font-sans text-muted">(not linked: the name looks like a key)</span></span>}
        </span>
        {/* Pale red and words: the reason can be long, so it wraps (a Badge does not) */}
        <span className="rounded-[3px] border border-bad bg-bad-soft px-1.5 text-small text-bad" title={r.reason ? `Code ${r.reason}` : "The call has no reason code"} data-testid="most-refused-reason">{reasonWords(r.reason)}</span>
      </div>
      <div className="grid grid-cols-2 gap-x-5 gap-y-2 min-[700px]:grid-cols-3">
        <Vz name="Refused calls" value={<b className="font-medium text-ink">{num(r.refused)}</b>} bar={<MiniBar parts={[{ value: r.refused, tone: "bad" }]} max={max.refused} label={`${num(r.refused)} refused calls, scale ${num(max.refused)}`} />} />
        <Vz name="People" value={<b className="font-medium text-ink">{num(r.people)}</b>} bar={<MiniBar parts={[{ value: r.people, tone: "model" }]} max={max.people} label={`${num(r.people)} ${r.people === 1 ? "person" : "people"}, scale ${num(max.people)}`} />} />
        <Vz name="Sessions" value={<b className="font-medium text-ink">{num(r.sessions)}</b>} bar={<MiniBar parts={[{ value: r.sessions, tone: "tool" }]} max={max.sessions} label={`${num(r.sessions)} ${r.sessions === 1 ? "session" : "sessions"}, scale ${num(max.sessions)}`} />} />
      </div>
      {(a.rule || a.request) && (
        <div className="flex flex-wrap gap-2">
          {a.rule && <Button variant="outline" className="w-auto" asChild><Link to="/access-rules/new" search={ruleSearch(r, known) as never}>Add a rule</Link></Button>}
          {a.request && <Button variant="outline" className="w-auto" asChild><Link to="/servers/new" search={(keyShaped(r.server) || !r.server ? { how: "request" } : { how: "request", name: r.server }) as never}>Request this app</Link></Button>}
        </div>
      )}
    </li>
  );
}
