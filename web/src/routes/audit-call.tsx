// The Audit call panel (issue 480): a click on a row opens it (?call=<call ID>). It holds every fact of the call, so a row is one
// line. Built on the detail kit; a call has no page of its own, so there is no "Open full page" link.
import { PersonLink } from "@/components/person-link";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useModels } from "@/api";
import { DetailGate, DetailHeader, Facts, Problems, QuickLook, Section, TitleHeading, useDetail } from "@/components/detail";
import { Status } from "@/components/shell";
import { compressionLines, callFacts, callKey, callWindow, exactTime, failed, injectionTag, modeHelp, refused, target, what, type Call } from "@/lib/audit-call";
import { guardLabel, outcomeLabel } from "@/lib/audit-mode";

const linkClass = "text-accent-text underline";

// The Outcome of a call, with the status the person got. An audit-only verdict (would be refused, mark missing) is shown with it.
export function OutcomeCell({ c, note = false }: { c: Call; note?: boolean }) {
  const g = guardLabel(c.promptGuard, c.status);
  if (g) return <Status ready={g.tone === "bad" ? "False" : "Unknown"} text={g.text} />;
  const o = outcomeLabel(c.outcome, c.status);
  if (o) return <>
    <Status ready={o.tone === "bad" ? "False" : "Unknown"} text={o.text} />
    {note && o.note && <span className="block text-small text-muted">{o.note}</span>}
    {note && c.outcome === "would-refuse" && <span className="block text-small text-muted">Served in audit-only mode; judged when it was served ({c.mark})</span>}
  </>;
  return refused(c) ? <Status ready="False" text={`Refused by policy (${c.status})`} />
    : failed(c) ? <Status ready="Unknown" text={`Failed (${c.status})`} /> : <Status ready="True" text={`OK (${c.status})`} />;
}

// The server and the model are links to their pages. The model of a call is the name clients send, so the page is found by it.
function Where({ c }: { c: Call }) {
  const models = useModels().data ?? [];
  const m = models.find((x) => x.model === c.model);
  return (
    <>
      {c.server && <Link to={`/servers/${encodeURIComponent(c.server)}`} className={`font-mono ${linkClass}`}>{c.server}</Link>}
      {!c.server && c.model && (m ? <Link to={`/models/${encodeURIComponent(m.name)}`} className={`font-mono ${linkClass}`}>{c.model}</Link> : <span className="font-mono">{c.model}</span>)}
      {c.router && <span className="block text-small text-muted">{target(c)}</span>}
    </>
  );
}

// of: how many calls share this name (a call with no call ID is named by its time; two can have the same nanosecond). The first
// has the header; each of the others starts with its own line.
function CallTop({ c, n = 1, of = 1 }: { c: Call; n?: number; of?: number }) {
  const facts = callFacts(c);
  const at = facts.findIndex(([l]) => l === "What") + 1; // the server or model comes right after what the call was
  const items: [string, React.ReactNode][] = facts.map(([l, v]) => [l, l === "Call ID" || l === "Request path" ? <span className="font-mono">{v}</span> : l === "Who" && c.email && v === c.email ? <PersonLink email={c.email} person={c.person} /> : v]);
  if (c.server || c.model) items.splice(at, 0, [c.server ? "MCP server" : "Model", <Where c={c} />]);
  return (
    <>
      {n === 1
        ? <DetailHeader title={what(c)} name={c.callId || exactTime(c.time)} status={<OutcomeCell c={c} note />} />
        : <h3 className="mb-2 mt-6 border-t border-line pt-4 font-semibold" data-testid="same-time-call">Call {n} of {of} at this time: {what(c)} <span className="font-normal"><OutcomeCell c={c} /></span></h3>}
      {n === 1 && of > 1 && <p role="status" className="mb-4 rounded-md border border-warn bg-warn-soft p-2.5" data-testid="same-time-note">{of} calls have no call ID and the same time, to the nanosecond. All {of} are shown.</p>}
      <Problems items={c.error ? [`Reason: ${c.error}`] : []} tone={refused(c) ? "bad" : "warn"} />
      <Facts items={items} />
      {c.injection && (
        <Section id="injection" title="Injection guard">
          <p><span data-testid="injection-tag" className={`rounded border border-line px-1 text-small ${injectionTag[c.injection.action].tone}`} title={injectionTag[c.injection.action].help}>{injectionTag[c.injection.action].text}</span></p>
          <p className="mt-1 text-muted" data-testid="injection-rules">Rules: {c.injection.rules.join(", ")}</p>
          <p className="mt-1 text-small text-muted">Mode: {c.injection.mode}. Records name the rules and never hold the text of a result.</p>
        </Section>
      )}
      {c.compression && (
        <Section id="compression" title="Result compression">
          <p><span data-testid="compression-tag" className="rounded border border-line px-1 text-small text-muted" title={modeHelp[c.compression.mode]}>{c.compression.mode === "shorten" ? "shortened" : "compressed"}</span></p>
          {compressionLines(c.compression).map((l, i) => <p key={i} className="mt-1 text-muted">{l}</p>)}
        </Section>
      )}
    </>
  );
}

// q: the search's period, because a call is read by its ID inside it. A call that is on the page already is shown at once and read again.
export function AuditCallPanel({ id, onClose, from, to, row }: { id: string; onClose: () => void; from: string; to: string; row?: Call }) {
  const byTime = id.startsWith("at-"); // a call with no call ID is found by its time: the API is asked for that nanosecond
  const q = useQuery({
    // gcTime 0: a miss (the record had not arrived yet) is not kept for the next time the call is opened
    queryKey: ["audit-call", id, from, to], retry: false, gcTime: 0, initialData: row ? { calls: [row] } : undefined, staleTime: row && !byTime ? Infinity : 0, // a row with a call ID is the whole call; a row named by its time is read again (another call can have the same time)
    queryFn: async () => {
      const p: Record<string, string> = byTime ? { ...callWindow(id.slice(3)), limit: "100" } : { call: id, from, to, limit: "1" };
      const r = await fetch(`/api/audit?${new URLSearchParams(p)}`, { credentials: "same-origin" });
      if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `The call could not be read (${r.status})`);
      return r.json() as Promise<{ calls: Call[] }>;
    },
    select: (d) => d.calls,
  });
  const d = useDetail(q, (c) => callKey(c) === id, id);
  const same = (q.data ?? []).filter((c) => callKey(c) === id); // the window holds one millisecond; the name is the time to the nanosecond
  return (
    <QuickLook key={id} onClose={onClose}>
      {d.state === "notFound" ? (
        <div className="space-y-2">
          <TitleHeading>Call not found</TitleHeading>
          <p role="alert">{byTime ? "No call at this time was found." : `No call with this ID is in the period of this search (${from} to ${to}, UTC). Set the dates to include it, and press Search.`} Audit keeps calls for a year.</p>
        </div>
      ) : (
        <DetailGate state={d.state} kind="call" name={id} error={d.error} onRetry={d.retry} listHref="/audit">
          {d.item && same.length > 1 ? same.map((c, i) => <CallTop key={i} c={c} n={i + 1} of={same.length} />) : d.item && <CallTop c={d.item} />}
        </DetailGate>
      )}
    </QuickLook>
  );
}
