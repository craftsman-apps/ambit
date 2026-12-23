// The agent page (/agents/<name>) and its quick look (?agent=<name> on the list). Sections 1 to 4 are the quick look; the
// page adds the apps with the owner's sign-in, the keys, the tools used, the stop history and the danger zone.
// Built on the detail kit (components/detail.tsx). Issue 482; last use and tools used are issue 407.
// Experimental in 0.8.x (docs/agents.md): the agent API and these screens may change.
import { PersonLink } from "@/components/person-link";
import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker, useNavigate, useParams } from "@tanstack/react-router";
import { getJSON, sendJSON, useConnections, useMe } from "@/api";
import { Button } from "@/components/ui/button";
import { Field, SubmitBar, useCreateForm } from "@/components/form";
import { LinkButton, linkClass, Crumbs, DetailGate, DetailHeader, DetailPage, DangerZone, Empty, ErrorWithRetry, Facts, Menu, Problems, QuickLook, Section, useDeleted, useDetail } from "@/components/detail";
import { Shell } from "@/components/shell";
import { agentPath, agentBanners, agentHistory, agentUsable, callsAs, evidenceAvailable, evidenceHref, evidenceText, stateTone, toolLabel, countedSinceNote, lastUse, lastUseSourceText, type AgentUseAnswer } from "@/lib/agent-detail";
import { headerLines, modeText, parseRanges, platformText, stateText, toggleName, utcTime, type AgentSettings, type AgentView } from "@/lib/agents";
import { keyProblems } from "@/lib/forms";
import { CopyBlock, FirstUse, day, field, statusText, type KeySettings, type KeyView } from "@/routes/keys";

const th = "py-1.5 pr-3 font-normal";
const plural = (n: number, w: string) => `${n} ${w}${n === 1 ? "" : "s"}`;

// ---- Reads -------------------------------------------------------------------------------------------------------

export type AgentList = { agents: AgentView[]; settings: AgentSettings };
export type AgentDetailData = AgentView & { keys?: KeyView[] };
type CreatedKey = { key: string; view: KeyView; urls: { mcp: string } };

export const agentsKey = ["agents"] as const;
// The list. While a stop is not confirmed, ask again every 5 seconds; else every minute.
export const agentListOptions = (admin: boolean) => ({ queryKey: [...agentsKey, "list", admin],
  refetchInterval: (q: { state: { data?: AgentList } }) => (q.state.data?.agents.some((a) => a.state === "stopping") ? 5_000 : 60_000),
  queryFn: () => getJSON<AgentList>(admin ? "/api/agents?all=true" : "/api/agents") });
export const useAgents = (admin: boolean) => useQuery(agentListOptions(admin));
// The same answer, as the rows only: the quick look finds its agent in it (a list read, like the models and servers).
const useAgentRows = (admin: boolean) => useQuery({ ...agentListOptions(admin), select: (r) => r.agents });
// One agent with its keys: the page's own read (GET /api/agents/{name}). While a stop is not confirmed, ask again every 2 seconds:
// the console reports Stopped only after every gateway confirmed. A 404 is "not found" (not yours, or never there).
export const useAgent = (name: string) => useQuery({ queryKey: [...agentsKey, "one", name], retry: false,
  refetchInterval: (q) => (q.state.data?.state === "stopping" && q.state.errorUpdateCount < 3 ? 2_000 : false),
  queryFn: () => getJSON<AgentDetailData>(`/api/agents/${encodeURIComponent(name)}`) });
// The settings (agents switched on, the longest key) are the same for everyone: read them from the caller's own list, which is short.
export const useAgentSettings = () => useAgents(false).data?.settings;

// Last use and tools used per agent (issue 407). One request for the agents the person may see; an admin adds all=true, or names one agent.
// Its own key, not under agentsKey: an action that invalidates the agents (stop, key, move) must not read the audit store again,
// and neither does a refresh of the list or a return to the window.
export const useAgentUse = (o: { admin: boolean; agent?: string }) => useQuery({ queryKey: ["agent-use", o.admin, o.agent ?? ""], retry: false, staleTime: 30_000, refetchOnWindowFocus: false,
  queryFn: () => getJSON<AgentUseAnswer>(`/api/usage/agents${o.agent ? `?agent=${encodeURIComponent(o.agent)}` : o.admin ? "?all=true" : ""}`) });

// ---- Sections 1 to 4 ----------------------------------------------------------------------------------------------

const dot = { ok: "bg-ok", warn: "bg-warn", plain: "bg-muted" } as const;
function State({ a }: { a: AgentView }) {
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap"><i className={`block size-[7px] rounded-full ${dot[stateTone(a.state)]}`} aria-hidden />{stateText[a.state] ?? a.state}</span>;
}

// Section 4: the tools the agent may use (its scope). The page adds the Change action.
function Scope({ a, action }: { a: AgentView; action?: React.ReactNode }) {
  return (
    <Section id="scope" title="Tools it may use">
      {a.scope.length === 0
        ? <Empty>None. With an empty scope the agent can use no tool.{action ? " Change it to add servers or tools." : ""}</Empty>
        : <ul data-testid="agent-scope" className="space-y-0.5">{a.scope.map((e) => <li key={e} className="font-mono text-small">{e.includes("/") ? e : `${e} (all tools)`}</li>)}</ul>}
      {action && <p className="mt-2">{action}</p>}
    </Section>
  );
}

// Sections 1 to 4. The page passes its own actions; the quick look passes none and gets the link to the page.
function AgentTop({ a, actions, menu, afterHeader, afterBanner, scopeAction }:
  { a: AgentView; actions?: React.ReactNode; menu?: React.ReactNode; afterHeader?: React.ReactNode; afterBanner?: React.ReactNode; scopeAction?: React.ReactNode }) {
  const admin = useMe().data?.role === "admin";
  const as = callsAs(a);
  return (
    <>
      <DetailHeader title={a.displayName} name={a.name} status={<State a={a} />} actions={actions} menu={menu} />
      {afterHeader}
      <Problems items={agentBanners(a)} />
      {afterBanner}
      <Facts items={[
        ["Owner", <span className="font-mono"><PersonLink email={a.owner} /></span>],
        ["Kind", modeText(a.mode)],
        ["Declared platform", `${platformText(a.platform)} (declared, not proved)`],
        ["Calls as", as.serviceAccount
          ? <span><span className="font-mono">{as.text}</span>{admin && <> · <Link to="/settings/service-accounts" className={linkClass}>Service accounts</Link></>}</span>
          : as.text],
        ...(a.group ? [["Group", <span className="font-mono">{a.group}</span>] as [string, React.ReactNode]] : []),
      ]} />
      <Scope a={a} action={scopeAction} />
    </>
  );
}

export function AgentQuickLook({ name, onClose }: { name: string; onClose: () => void }) {
  const admin = useMe().data?.role === "admin";
  const d = useDetail(useAgentRows(admin), (a) => a.name === name, name);
  return (
    <QuickLook key={name} fullPage={agentPath(name)} onClose={onClose}>
      <DetailGate state={d.state} kind="agent" name={name} error={d.error} onRetry={d.retry} listHref="/agents">
        {d.item && <AgentTop a={d.item} />}
      </DetailGate>
    </QuickLook>
  );
}

// ---- Actions ------------------------------------------------------------------------------------------------------

// A stop is complete only when every gateway has confirmed it; the page shows what the console measured and never promises
// that no call is accepted after the request. The answer of stop and start is the agent as it is now: put it in the page at
// once (no moment with the old controls), then ask again.
function useStopStart(name: string) {
  const qc = useQueryClient();
  const [confirm, setConfirm] = useState(false);
  const seed = (now: unknown) => {
    qc.setQueryData([...agentsKey, "one", name], (old: AgentDetailData | undefined) => ({ ...old, ...(now as AgentView) }));
    qc.invalidateQueries({ queryKey: agentsKey });
  };
  const stop = useMutation({ mutationFn: () => sendJSON("POST", `/api/agents/${encodeURIComponent(name)}/stop`, {}), onSuccess: (now) => { setConfirm(false); seed(now); } });
  const start = useMutation({ mutationFn: () => sendJSON("POST", `/api/agents/${encodeURIComponent(name)}/start`, {}), onSuccess: seed });
  return { confirm, setConfirm, stop, start };
}

function StopConfirm({ a, s }: { a: AgentView; s: ReturnType<typeof useStopStart> }) {
  if (!s.confirm || a.state !== "active") return null;
  return (
    <div role="alertdialog" aria-label="Stop agent" aria-describedby="stop-agent-text" className="mb-4 space-y-2 rounded-md border border-bad p-3">
      <p id="stop-agent-text">Stop <strong>{a.displayName}</strong>? Its keys are deleted and cannot be brought back; Start gives the agent new keys. The page shows Stopped only after every gateway has confirmed the stop. A call that is already on its way can still be accepted until then.</p>
      {s.stop.isError && <p className="text-bad" role="alert">{s.stop.error.message}</p>}
      <div className="flex gap-2">
        <Button className="w-auto" disabled={s.stop.isPending} onClick={() => s.stop.mutate()}>Stop agent</Button>
        <Button variant="outline" className="w-auto" autoFocus onClick={() => { s.setConfirm(false); setTimeout(() => document.getElementById("stop-agent-button")?.focus()); }}>Keep it running</Button>
      </div>
    </div>
  );
}

// The owner left (offboarding or a change at the identity provider): an admin moves an itself-mode agent to a new owner in time.
function MoveAgent({ a }: { a: AgentView }) {
  const qc = useQueryClient();
  const deleted = useDeleted();
  const [owner, setOwner] = useState("");
  const move = useMutation({ mutationFn: () => sendJSON("PUT", `/api/agents/${encodeURIComponent(a.name)}/owner`, { owner: owner.trim() }),
    onSuccess: () => { setOwner(""); qc.invalidateQueries({ queryKey: agentsKey }); } });
  return (
    <div className="mb-4 space-y-2">
      <form className="flex flex-wrap items-end gap-2" aria-label="Owner change" onSubmit={(e) => { e.preventDefault(); move.mutate(); }}>
        <label><span className="mb-1 block text-muted">New owner</span><input className={field} value={owner} required onChange={(e) => setOwner(e.target.value)} placeholder="a person's email, or group:platform" /></label>
        <Button type="submit" className="w-auto" disabled={deleted || move.isPending}>Move agent</Button>
      </form>
      {move.isError && <p className="text-bad" role="alert">{move.error.message}</p>}
    </div>
  );
}

// ---- Section 5: the apps with the owner's sign-in, and the keys ---------------------------------------------------

// Which of the owner's app connections the agent may use. Unticked by default. Only the owner changes it: the connection is the owner's own
// sign-in to the app. Ticking gives nothing alone: the owner must have connected the app, and the agent still needs the server in its
// scope and in the owner's AccessRules.
function Apps({ a, canChange }: { a: AgentView; canChange: boolean }) {
  const qc = useQueryClient();
  const deleted = useDeleted();
  const conns = useConnections();
  const [picked, setPicked] = useState(a.connectionConsent);
  // What the console has is the truth: when the agent changes (another session, a save, a change of its scope too), the boxes show
  // it and the draft is dropped, so an old draft cannot grant again. The save sends the version that the draft was made on (#666).
  const [base, setBase] = useState(a.version);
  useEffect(() => { setPicked(a.connectionConsent); setBase(a.version); }, [a.version]); // eslint-disable-line react-hooks/exhaustive-deps
  const save = useMutation({ mutationFn: () => sendJSON("PATCH", `/api/agents/${encodeURIComponent(a.name)}`, { connectionConsent: picked, version: base }),
    onSuccess: () => qc.invalidateQueries({ queryKey: agentsKey }) });
  const known = new Set((conns.data ?? []).map((c) => c.name));
  const gone = conns.data ? picked.filter((n) => !known.has(n)) : []; // unknown only once the connection list has arrived
  const changed = JSON.stringify([...picked].sort()) !== JSON.stringify([...a.connectionConsent].sort());
  return (
    <Section id="apps" title="Apps with the owner's sign-in">
      {a.mode === "itself" ? <p className="text-muted" data-testid="consent-itself">An itself-mode agent gets no app connections in 0.6.0.</p> : (
        <div className="space-y-1" data-testid="consent">
          <p className="text-small text-muted">Some MCP apps use a person's own login to that app (a connection). This agent may use {canChange ? "your" : "its owner's"} connection to an app only if it is ticked here. Nothing is ticked by default. Ticking gives nothing by itself: the app must be connected under My connections, the agent needs the app's server in its tools, and AccessRules must allow it.</p>
          {!canChange && <p data-testid="consent-list">{a.connectionConsent.length ? <>Allowed: <span className="font-mono">{a.connectionConsent.join(", ")}</span></> : "No connection is allowed."}</p>}
          {canChange && conns.isError && <p className="text-bad" role="alert">{conns.error.message}</p>}
          {canChange && conns.data && conns.data.length === 0 && <p className="text-muted">There are no apps with their own sign-in.</p>}
          {canChange && conns.data?.map((c) => (
            <label key={c.name} className="flex items-center gap-2">
              <input type="checkbox" checked={picked.includes(c.name)} onChange={() => setPicked(toggleName(picked, c.name))} />
              <span>May use my {c.displayName || c.name} connection</span>
              <span className="text-small text-muted">{c.state === "connected" ? "(connected)" : c.state === "broken" ? "(connection broken)" : "(not connected yet)"}</span>
            </label>))}
          {canChange && gone.length > 0 && <p className="text-small text-muted">Also allowed, but not a connection of yours: <span className="font-mono">{gone.join(", ")}</span>.{" "}
            <button type="button" className="underline" onClick={() => setPicked(picked.filter((n) => known.has(n)))}>Remove them</button></p>}
          {save.isError && <p className="text-bad" role="alert">{save.error.message}</p>}
          {canChange && <div className="flex items-center gap-2"><Button variant="outline" className="w-auto" disabled={deleted || !changed || save.isPending} onClick={() => save.mutate()}>Save connections</Button>
            {save.isSuccess && !changed && <span role="status" className="text-small text-ok">Saved.</span>}</div>}
        </div>)}
    </Section>
  );
}

function KeyShown({ created, admin, onDone }: { created: CreatedKey; admin: boolean; onDone: () => void }) {
  return (
    <div className="space-y-3 rounded-md border border-line p-4" data-testid="agent-key-created">
      <h3 className="font-semibold">Key ‘{created.view.name}’ created</h3>
      <p className="font-medium">This is the only time the key is shown. Put it into the platform's connector settings now.</p>
      <CopyBlock text={created.key} testId="new-key" label="Key" />
      <CopyBlock text={created.urls.mcp} testId="agent-mcp-url" label="MCP URL" />
      <CopyBlock text={headerLines(created.key).join("\n")} testId="agent-header" label="Header (send one of the two lines)" />
      <p className="text-small text-muted">Give the platform the MCP URL and one of the header lines. Where a platform asks for a header name and a value, use <span className="font-mono">Authorization</span> with <span className="font-mono">Bearer {"<key>"}</span>, or <span className="font-mono">x-api-key</span> with the key.</p>
      <FirstUse id={created.view.id} admin={admin} />
      <Button className="w-auto" onClick={onDone}>Done</Button>
    </div>
  );
}

function NewKey({ a, maxDays, admin, onClose, onBusy }: { a: AgentView; maxDays: number; admin: boolean; onClose: () => void; onBusy: (b: boolean) => void }) {
  const qc = useQueryClient();
  const options = [30, 90, 365].filter((d) => d <= maxDays);
  const [name, setName] = useState("");
  const [days, setDays] = useState(String(options.includes(90) ? 90 : options[options.length - 1] ?? 30));
  const [ranges, setRanges] = useState("");
  const [created, setCreated] = useState<CreatedKey | null>(null); // the only place the plain key lives
  const create = useMutation({
    gcTime: 0, // the plain key must not stay in the mutation cache after it is dismissed
    mutationFn: () => sendJSON("POST", `/api/agents/${encodeURIComponent(a.name)}/keys`, { name: name.trim(), days: Number(days), sourceRanges: parseRanges(ranges) }) as Promise<CreatedKey>,
    onMutate: () => onBusy(true),
    onSuccess: (c) => { setCreated(c); qc.invalidateQueries({ queryKey: agentsKey }); },
    onSettled: () => onBusy(false),
  });
  const f = useCreateForm({ problems: keyProblems({ name }), mutation: create, values: { name, days, ranges }, send: () => create.mutate(), fields: ["name", "days", "sourceRanges"] });
  // The key is shown only here: while it is being made, the form cannot be closed (the key would be lost).
  if (created) return <KeyShown created={created} admin={admin} onDone={() => { setCreated(null); create.reset(); onClose(); }} />;
  return (
    <form className="mb-3 space-y-3 rounded-md border border-line p-4" aria-label="New key for the agent" {...f.form}>
      <h3 className="font-semibold">New key</h3>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Field name="name" label="Key name" error={f.errors.name}>
          {(p) => <input {...p} className={field} value={name} onChange={(e) => setName(e.target.value)} placeholder="grok connector" autoComplete="off" />}
        </Field>
        <Field name="days" label="End date" error={f.errors.days}>
          {(p) => <select {...p} className={field} value={days} onChange={(e) => setDays(e.target.value)}>
            {options.map((d) => <option key={d} value={d}>{d} days from now</option>)}</select>}
        </Field>
      </div>
      <Field name="sourceRanges" label="Source address ranges" optional error={f.errors.sourceRanges}
        hint="One range per line, at most 10. With ranges, the key works only from an address inside one of them. Set them only when you know the address the gateway sees: behind a load balancer that hides the client address, every request looks like one address.">
        {(p) => <textarea {...p} className={field} rows={2} value={ranges} onChange={(e) => setRanges(e.target.value)} placeholder="203.0.113.0/24" />}
      </Field>
      <SubmitBar label="Create key" verb="create the key" pending={create.isPending} problems={f.problems} formError={f.formError} onCancel={onClose} cancelDisabled={create.isPending} />
    </form>
  );
}

// The keys of the agent. The setup steps of a key stay in the Keys flow (the key's name opens them); the console never shows a key again.
function Keys({ a, keys, usable, admin, maxDays }: { a: AgentDetailData; keys: KeyView[]; usable: boolean; admin: boolean; maxDays: number }) {
  const qc = useQueryClient();
  const deleted = useDeleted();
  const [addingKey, setAddingKey] = useState(false);
  const [confirmKey, setConfirmKey] = useState<string | null>(null);
  const [keyBusy, setKeyBusy] = useState(false);
  // While a key is being made, leaving the page would lose its secret: the key would exist, never shown, and use one of the two
  // slots until it is revoked (#574). The person is asked first; closing the tab asks too.
  useBlocker({ shouldBlockFn: ({ current, next }) => keyBusy && next.pathname !== current.pathname && !window.confirm("A key is being made for this agent. If you leave now, its secret is never shown and you will have to revoke the key. Leave anyway?"),
    enableBeforeUnload: () => keyBusy, disabled: !keyBusy });
  const revoke = useMutation({
    mutationFn: (id: string) => sendJSON("DELETE", `${admin ? "/api/admin/keys/" : "/api/keys/"}${encodeURIComponent(id)}`),
    onSuccess: () => { setConfirmKey(null); qc.invalidateQueries({ queryKey: agentsKey }); },
  });
  const live = keys.filter((k) => k.status !== "stopped");
  const mayAct = a.manageable || admin;
  return (
    <Section id="keys" title="Keys">
      {a.manageable && usable && !addingKey && live.length < 2 && <p className="mb-2"><Button variant="outline" className="w-auto" disabled={deleted} onClick={() => setAddingKey(true)}>New key</Button></p>}
      {addingKey && usable && <NewKey a={a} maxDays={maxDays} admin={admin} onClose={() => setAddingKey(false)} onBusy={setKeyBusy} />}
      {keyBusy && <span className="sr-only" role="status">Making the key</span>}
      {revoke.isError && <p className="mb-2 text-bad" role="alert">{revoke.error.message}</p>}
      {keys.length === 0 ? <Empty>{a.state === "stopping" ? "No keys are listed." : "No keys. The agent cannot call anything until it has a key."}</Empty> : (
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left" data-testid="agent-keys">
            <thead><tr className="border-b border-line text-muted"><th className={th}>Name</th><th className={th}>Starts with</th><th className={th}>Status</th><th className={th}>Stops on</th>
              <th className={th}>Last used</th><th className={th}>Source ranges</th><th /></tr></thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id} className="border-b border-line-soft align-top">
                  <td className="py-1.5 pr-3">{a.mode === "person" && a.manageable && k.status !== "stopped"
                    ? <Link to="/keys" search={{ key: k.id }} className={linkClass} title="The setup steps for this key">{k.name}</Link> : k.name}</td>
                  <td className="pr-3 font-mono text-small">{k.prefix}</td><td className="pr-3">{statusText(k)}</td><td className="pr-3">{day(k.until)}</td>
                  <td className="pr-3">{k.lastUsed ? day(k.lastUsed) : "not yet or unknown"}</td>
                  <td className="pr-3 font-mono text-small">{k.sourceRanges?.length ? k.sourceRanges.join(", ") : "any address"}</td>
                  <td className="text-right">
                    {mayAct && (confirmKey === k.id ? (
                      <span className="inline-flex gap-2" role="alert">
                        <Button className="w-auto py-1" disabled={deleted || revoke.isPending} onClick={() => revoke.mutate(k.id)}>Revoke key</Button>
                        <Button variant="outline" className="w-auto py-1" onClick={() => setConfirmKey(null)}>Keep it</Button>
                      </span>
                    ) : <Button variant="outline" className="w-auto py-1" disabled={deleted} onClick={() => setConfirmKey(k.id)}>Revoke</Button>)}
                  </td>
                </tr>))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}

// ---- Section 7: tools used. Section 8: stop history and evidence --------------------------------------------------

// The calls of the last 30 days that the gateway accepted, from the audit trail, for the agent's owner and for admins.
function ToolsUsed({ a, admin, keys }: { a: AgentView; admin: boolean; keys?: KeyView[] }) {
  const q = useAgentUse({ admin, agent: a.name });
  // After a failed refresh the answer kept from before is not shown: it may be about an agent that is not the person's now.
  const data = q.isError ? undefined : q.data;
  const mine = data?.agents.find((x) => x.name === a.name);
  const last = lastUse(mine, keys);
  // A failed read of the usage does not hide the last use of the agent's keys, which the agent's own read has (#574): the
  // section shows the failure and Retry in its place, and the rest stays.
  const reading = { isLoading: q.isLoading, isError: false, error: null, refetch: q.refetch };
  return (
    <Section id="used" title="Tools used, last 30 days" query={reading}>
      <div className="space-y-1" data-testid="tools-used">
        {q.isError && <ErrorWithRetry error={q.error} onRetry={() => q.refetch()} />}
        {q.isError && last && <p data-testid="last-used">Last used: {utcTime(last.at)} <span className="text-small text-muted" data-testid="last-used-source">({lastUseSourceText[last.source]})</span></p>}
        {data && !data.available && <p className="text-muted" role="status" data-testid="no-audit-trail">Not known: the console has no audit trail (ClickHouse is not set up).</p>}
        {data && (data.available || last) && <p data-testid="last-used">Last used: {last ? <>{utcTime(last.at)} <span className="text-small text-muted" data-testid="last-used-source">({lastUseSourceText[last.source]})</span></> : <span className="text-muted">not yet</span>}</p>}
        {data?.available && !data.summary && <p className="text-muted" role="status" data-testid="no-tool-counts">The tools are not counted yet: the console creates its usage summary after the audit trail is set up. The last use above is known.</p>}
        {data?.available && data.summary && countedSinceNote(data.countedSince, data.days, new Date()) && <p className="text-small text-muted" data-testid="counted-since">{countedSinceNote(data.countedSince, data.days, new Date())}</p>}
        {data?.available && data.summary && (!mine || mine.calls === 0) && <Empty>No accepted tool call by this agent in the last {data.days} days.</Empty>}
        {mine && mine.tools.length > 0 && (
          <ul className="space-y-0.5">{mine.tools.map((t) => <li key={`${t.server}/${t.tool}`}><span className="font-mono">{toolLabel(t)}</span> <span className="text-muted">× {t.calls}</span></li>)}</ul>)}
        {mine && mine.toolsMore > 0 && <p className="text-small text-muted">and {plural(mine.toolsMore, "other tool")}.</p>}
        {data?.available && data.summary && (
          <p data-testid="refused">Refused by policy: {plural(mine?.refused ?? 0, "call")}.
            <span className="block text-small text-muted">Tool calls with the agent's name that a rule, a budget or the tool list refused. A call with a key that was already deleted is not counted.</span></p>)}
        {admin && <p><Link to="/audit" search={{ agent: a.name }} className={linkClass}>Search Audit for this agent</Link></p>}
      </div>
    </Section>
  );
}

function History({ a, admin }: { a: AgentView; admin: boolean }) {
  const rows = agentHistory(a);
  return (
    <Section id="history" title="History">
      <ol className="space-y-1.5" data-testid="agent-history">
        {rows.map((r, i) => <li key={i}><span className="font-mono text-small text-muted">{utcTime(r.at)}</span> {r.text}</li>)}
      </ol>
      {a.stopRequestedAt && <p className="mt-1 text-small text-muted">The record keeps the latest stop only.</p>}
      {evidenceAvailable(a, admin) && (
        <p className="mt-3"><a className={linkClass} href={evidenceHref(a.name)} download>Download the stop evidence (agent-stop.zip)</a>
          <span className="block text-small text-muted">{evidenceText}</span></p>)}
    </Section>
  );
}

// ---- The page -----------------------------------------------------------------------------------------------------

function Controls({ a, name }: { a: AgentDetailData; name: string }) {
  // Everything under the header that changes the agent: in one component, so that a deleted agent turns it all off with useDeleted().
  const me = useMe().data;
  const admin = me?.role === "admin";
  const navigate = useNavigate();
  const qc = useQueryClient();
  const deleted = useDeleted();
  const settings = useAgentSettings();
  const s = useStopStart(name);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const limits = useQuery({ queryKey: [...agentsKey, "key-limits", name],
    queryFn: async () => {
      const k = await getJSON<KeySettings>("/api/settings/keys");
      const sa = admin && a.mode === "itself" ? await getJSON<{ settings: { maxDays: number } }>("/api/admin/service-accounts") : null;
      const n = Math.min(k.maxDays, sa?.settings.maxDays ?? Infinity);
      return Number.isFinite(n) ? n : 90; // NaN is never equal to itself: as query data it would re-render forever
    } });
  const remove = useMutation({
    mutationFn: () => sendJSON("DELETE", `/api/agents/${encodeURIComponent(name)}`),
    onSuccess: () => { qc.removeQueries({ queryKey: [...agentsKey, "one", name] }); qc.invalidateQueries({ queryKey: agentsKey }); navigate({ to: "/agents" }); },
  });
  const enabled = settings?.enabled ?? true;
  const usable = agentUsable(a, enabled);
  const mayAct = a.manageable || admin; // the owner (person mode) or an admin
  const maxDays = Math.min(settings?.keyMaxDays ?? 90, limits.data ?? Infinity);
  const keys = a.keys ?? [];
  const live = keys.filter((k) => k.status !== "stopped");
  const orphanMove = admin && enabled && a.orphanedAt && a.mode === "itself" && (a.state === "active" || a.state === "pending");
  const change = a.manageable && usable ? (deleted ? <Button variant="outline" className="w-auto" disabled>Change</Button> : <LinkButton to={`${agentPath(name)}/edit`}>Change</LinkButton>) : null;
  return (
    <>
      <AgentTop a={a}
        actions={<>
          {mayAct && a.state === "stopped" && <Button className="w-auto" disabled={deleted || s.start.isPending || !enabled} title={enabled ? "" : "Agents are switched off by your administrator"} onClick={() => s.start.mutate()}>Start agent</Button>}
          {mayAct && a.state === "active" && <Button id="stop-agent-button" variant="outline" className="w-auto" disabled={deleted} onClick={() => s.setConfirm(true)}>Stop agent</Button>}
        </>}
        menu={mayAct ? <Menu><Link to="." hash="danger" className="rounded px-2 py-1 text-bad hover:bg-hover">Delete agent…</Link></Menu> : undefined}
        afterHeader={<>
          {s.start.isError && <p className="mb-3 text-bad" role="alert">{s.start.error.message}</p>}
          <StopConfirm a={a} s={s} />
        </>}
        afterBanner={orphanMove ? <MoveAgent a={a} /> : undefined}
        scopeAction={change} />
      <Apps a={a} canChange={a.manageable && a.mode === "person" && usable} />
      <Keys a={a} keys={keys} usable={usable} admin={admin} maxDays={maxDays} />
      <ToolsUsed a={a} admin={admin} keys={a.keys} />
      <History a={a} admin={admin} />
      {mayAct && (
        <DangerZone>
          {confirmDelete ? (
            <div role="alertdialog" aria-label="Delete agent" aria-describedby="delete-agent-text" className="space-y-2">
              <p id="delete-agent-text">Delete <strong>{a.displayName}</strong> and its {plural(live.length, "live key")}? Platforms that use them stop within a second. {a.mode === "itself" ? "Its service account is deleted too, and the name cannot be used again." : ""}</p>
              {remove.isError && <p className="text-bad" role="alert">{remove.error.message}</p>}
              <div className="flex gap-2">
                <Button className="w-auto" disabled={deleted || remove.isPending} onClick={() => remove.mutate()}>Delete agent</Button>
                <Button variant="outline" className="w-auto" autoFocus onClick={() => setConfirmDelete(false)}>Keep it</Button>
              </div>
            </div>
          ) : <Button variant="outline" className="w-auto" disabled={deleted} onClick={() => setConfirmDelete(true)}>Delete agent</Button>}
        </DangerZone>)}
    </>
  );
}

export function AgentPage() {
  const { name } = useParams({ from: "/agents/$name" });
  const q = useAgent(name);
  const d = useDetail(q, name);
  // The list shows the state too; when this page learns of a new state (Stopped, after the poll), the list asks again.
  const seen = q.data?.state;
  const qc = useQueryClient();
  useEffect(() => { if (seen) qc.invalidateQueries({ queryKey: [...agentsKey, "list"] }); }, [seen, qc]);
  return (
    <Shell crumb={<Crumbs items={[{ label: "You" }, { label: "Agents", to: "/agents", search: { agent: name } }, { label: name }]} />}>
      <DetailPage ready={d.state === "ok" || d.state === "deleted"} nav={[["scope", "Tools it may use"], ["apps", "Apps"], ["keys", "Keys"], ["used", "Tools used"], ["history", "History"]]}>
        <DetailGate state={d.state} kind="agent" name={name} error={d.error} onRetry={d.retry} listHref="/agents">
          {d.item && <Controls a={d.item} name={name} />}
        </DetailGate>
      </DetailPage>
    </Shell>
  );
}

