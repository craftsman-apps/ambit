import { Fragment, useEffect, useRef, useState } from "react";
import { PersonLink } from "@/components/person-link";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { sendJSON, useConfig, useConnections, useMe, useRequests, useServers, type RequestView, type ServerView } from "@/api";
import { Button } from "@/components/ui/button";
import { useQuickLook } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { useLayout } from "@/lib/panels";
import { cn } from "@/lib/utils";
import { closedWording } from "@/lib/audit-mode";
import { hostOf } from "@/lib/server-detail";
import { showHidden } from "@/lib/tool-diff";
import { ServerQuickLook } from "@/routes/server-detail";
import { WithdrawButton } from "@/routes/server-new";

// Each request as a card first showed it. Outside the page: the person can leave it inside the console and come back. A
// page load empties it, and sign-out, sign-in and a change of person all load the page (lib/session.ts).
const shownRequests = new Map<string, RequestView>();

const th = "px-3 py-2.5 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";

// "ghcr.io/org/server@sha256:ab82…" is too long for a table cell; the full digest is in the title.
const shortImage = (image: string) => {
  const [repo, digest] = image.split("@sha256:");
  return digest ? `${repo.split("/").slice(-1)[0]}@${digest.slice(0, 12)}` : image;
};
// Where a server runs: its image in the cluster, or the host of a server reached by URL.
// Only an admin and an approver get the address of a server, and a person gets it for their own requests.
const runs = (x: { image?: string; url?: string }) => x.url ? hostOf(x.url) : x.image ? shortImage(x.image) : "";

export function ServersPage() {
  const audit = useConfig().data?.accessMode === "audit";
  const me = useMe();
  const servers = useServers();
  const requests = useRequests();
  const [queueOpen, setQueueOpen] = useState(false);
  const tablet = useLayout() === "tablet";
  const waiting = (requests.data ?? []).filter((q) => !q.decision && !q.state);
  const decided = (requests.data ?? []).filter((q) => q.decision || q.state);
  const canDecide = me.data?.role === "admin" || me.data?.role === "approver";
  const admin = me.data?.role === "admin";
  const words = closedWording(audit, admin);
  // A person who cannot decide gets only their own requests, so the queue is theirs and not the approvers' one.
  const queueTitle = canDecide ? "Waiting for an approver" : "Your requests that wait";
  const ql = useQuickLook("server", (servers.data ?? []).map((s) => s.name), (n) => `/servers/${encodeURIComponent(n)}`);
  // The column shows the quick look of the selected server, or else the approver queue. The form is the page /servers/new.
  const quick = ql.selected !== undefined && !queueOpen;

  return (
    <Shell crumb="Govern / MCP servers">
      <SideLayout kind="servers" label={quick ? `Quick look: ${ql.selected}` : queueTitle}
        open={ql.selected !== undefined || queueOpen}
        onClose={() => { if (queueOpen) setQueueOpen(false); else ql.close(); }}
        side={quick ? <ServerQuickLook name={ql.selected!} onClose={ql.close} waiting={waiting.length}
          onShowQueue={() => { if (tablet) setQueueOpen(true); else ql.close(); }} /> : <div>
            <h2 className="mb-2 text-h2 font-semibold">{queueTitle} {(canDecide || waiting.length > 0) && <span className="font-mono text-muted">{waiting.length}</span>}</h2>
            {waiting.length === 0 && <p className="text-muted">{canDecide ? "Nothing is waiting." : "You have no request that waits."}</p>}
            <div className="space-y-3">
              {waiting.map((q) => <PendingCard key={q.name} q={q} me={me.data?.email ?? ""} canDecide={canDecide} />)}
            </div>
          </div>}>
        <section className="min-w-0 space-y-6 p-5">
          <div className="flex flex-wrap items-end justify-between gap-3">
            <div>
              <h1 className="text-h1 font-semibold tracking-tight">MCP servers</h1>
              <p className="text-muted">{words.servers}</p>
            </div>
            <div className="flex flex-wrap gap-2">
              {tablet && <Button variant="outline" className="w-auto whitespace-nowrap" onClick={() => setQueueOpen(true)}>{queueTitle}{(canDecide || waiting.length > 0) && ` ${waiting.length}`}</Button>}
              {admin && <Button asChild className="w-auto whitespace-nowrap"><Link to="/servers/new">Add server</Link></Button>}
              <Button asChild variant={admin ? "outline" : "primary"} className="w-auto whitespace-nowrap"><Link to="/servers/new" search={{ how: "request" }}>Request a server</Link></Button>
            </div>
          </div>
          {servers.isError && <p className="text-bad">{servers.error.message}</p>}
          <div className="relative overflow-x-auto"><table className="w-full border-collapse [&_td]:px-1.5 [&_th]:px-1.5 min-[1440px]:[&_td]:px-3 min-[1440px]:[&_th]:px-3">
            <thead>
              <tr className="border-b border-line">
                <th className={th}>Server</th>{admin && <th className={th}>Runs</th>}<th className={th}>Tools</th>
                <th className={th}>{admin ? "Rules" : "Your rules"}</th>{admin && <th className={th}>Approved by</th>}<th className={th}>Status</th>
                <th className={th}><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {servers.data?.map((s) => (
                <ServerRow key={s.name} s={s} ql={ql} admin={admin} />
              ))}
              {servers.data?.length === 0 && (
                <tr><td colSpan={admin ? 7 : 5} className="px-3 py-6 text-muted">{admin ? "No MCP servers yet. Add one." : "No MCP servers yet. Request one; an approver decides."}</td></tr>
              )}
            </tbody>
          </table></div>
          {decided.length > 0 && (
            <div>
              <h2 className="mb-2 font-mono text-label uppercase tracking-[.12em] text-muted">Decisions</h2>
              <div className="overflow-x-auto"><table className="w-full border-collapse text-body">
                <tbody>
                  {decided.map((q) => (
                    <tr key={q.name} className="border-b border-line-soft align-top">
                      <td className="whitespace-nowrap px-3 py-2"><DecisionName q={q} exists={servers.data?.some((s) => s.name === q.serverName) ?? false} />{q.displayName && <span className="block font-mono text-small text-muted">{q.serverName}</span>}</td>
                      <td className={cn("px-3 py-2", q.decision === "Denied" && "text-bad")}>{q.decision || (q.state === "PullRequestOpen" ? "Pull request open" : "Pull request state unknown")}</td>
                      <td className="px-3 py-2 text-muted">{q.decision ? `asked by ${q.requestedBy}, ${q.decision.toLowerCase()} by ${q.decidedBy}` : `asked by ${q.requestedBy}; the Server appears when the pull request is merged`}{q.comment && `: “${q.comment}”`}
                        {q.pullRequest && <> · <a className="text-accent-text underline" href={q.pullRequest} target="_blank" rel="noopener noreferrer">pull request</a></>}</td>
                      <td className="px-3 py-2 font-mono text-small text-muted" title={q.image || q.url}>{runs(q)}</td>
                    </tr>
                  ))}
                </tbody>
              </table></div>
            </div>
          )}
        </section>
      </SideLayout>
    </Shell>
  );
}

// A row: a click opens the quick look (?server=), the name opens the page, Test opens the page at its test section.
// Reading and approving tools, and the tools themselves, are on the page.
function ServerRow({ s, ql, admin }: { s: ServerView; ql: ReturnType<typeof useQuickLook>; admin: boolean }) {
  const noRule = closedWording(useConfig().data?.accessMode === "audit", admin).noServerRule;
  // Tools that are not approved are not sent to a person who is not an admin: only the names of changed ones and a count of new ones.
  const waitingTools = admin ? 0 : s.changedTools.length + (s.newTools ?? 0);
  const account = s.connection && <span className="block font-sans text-small text-muted">each user's own {s.connection} account</span>;
  const page = `/servers/${encodeURIComponent(s.name)}`;
  return (
    <tr {...ql.rowProps(s.name)} className={ql.rowClass(s.name)} data-testid={`server-${s.name}`}>
      <td className="whitespace-nowrap px-3 py-2.5"><Link to={page} className="text-accent-text underline">{s.displayName || s.name}</Link>{s.displayName && s.displayName !== s.name && <span className="block font-mono text-small text-muted">{s.name}</span>}{!admin && account}</td>
      {admin && <td className="min-w-[8.5rem] px-3 py-2.5 font-mono text-small [overflow-wrap:anywhere]" title={s.image || s.url}>{runs(s)}{account}</td>}
      <td className="px-3 py-2.5 tabular-nums">{s.tools.length || <span className="text-muted">–</span>}
        {waitingTools > 0 && <span className="block text-small text-muted">{waitingTools} {waitingTools === 1 ? "waits" : "wait"} for approval</span>}</td>
      <td className="px-3 py-2.5">{s.rules.length ? s.rules.map((r, i) => <Fragment key={r}><span className="whitespace-nowrap">{r}{i < s.rules.length - 1 && ","}</span> </Fragment>) : <span className="text-muted">{noRule}</span>}</td>
      {admin && <td className="whitespace-nowrap px-3 py-2.5">{s.approvedBy || <span className="text-muted">{s.gitManaged ? "pull request" : "added directly"}</span>}</td>}
      <td className="whitespace-nowrap px-3 py-2.5"><Status ready={s.ready} text={s.ready === "True" ? "Running" : undefined} />
        {s.ready === "False" && s.message && <span className="block max-w-56 whitespace-normal text-small text-bad">{s.message}</span>}
        {admin && s.changedTools.length > 0 && <span className="block text-small text-bad">{s.changedTools.length} tool(s) changed</span>}
        {s.toolPinningOff && <span className="block text-small text-warn" data-testid={`pinning-off-${s.name}`} title="No admin's account has read this server's tools, so a changed or new tool is not detected. Open the server and use an admin account to read its tools.">Tool pinning off</span>}</td>
      <td className="px-3 py-2.5"><Link to={page} hash="test" className="text-accent-text underline" aria-label={`Test ${s.name}`}>Test</Link></td>
    </tr>
  );
}

function PendingCard({ q: latest, me, canDecide }: { q: RequestView; me: string; canDecide: boolean }) {
  // The list is read again while the page is open, and a request can be replaced under the same name. The card keeps
  // showing the one that the person read, and decides nothing, until they ask for the new one (#1247).
  const [first, setFirst] = useState(() => shownRequests.get(latest.name) ?? latest);
  useEffect(() => { shownRequests.set(first.name, first); }, [first]);
  const replaced = latest.uid !== first.uid;
  const q = replaced ? { ...first, approvingBy: "" } : latest;
  const card = useRef<HTMLDivElement>(null);
  const qc = useQueryClient();
  const app = useConnections().data?.find((c) => c.name === q.connection)?.displayName ?? q.connection;
  const [comment, setComment] = useState("");
  const decide = useMutation({
    mutationFn: (d: "approve" | "deny") => sendJSON("POST", `/api/server-requests/${encodeURIComponent(q.name)}/${d}`, { comment, uid: q.uid }),
    onSuccess: () => qc.invalidateQueries(),
  });
  const own = q.requestedBy === me;
  const showNew = () => { setFirst(latest); setComment(""); decide.reset(); card.current?.focus({ preventScroll: true }); };
  // The second click of a double click decides nothing: after "Show the new request" the buttons can be under the pointer.
  const decideOn = (e: React.MouseEvent, d: "approve" | "deny") => { if (e.detail < 2) decide.mutate(d); };
  return (
    <div ref={card} tabIndex={-1} className="rounded-md border border-line bg-surface p-3" data-testid={`request-${q.serverName}`}>
      <p className="font-medium [overflow-wrap:anywhere]">{showHidden(q.displayName || q.serverName)}</p>
      <p className="text-small text-muted [overflow-wrap:anywhere]">{q.displayName && <><span className="font-mono">{q.serverName}</span> · </>}asked by <PersonLink email={q.requestedBy} /> · {q.transport}</p>
      <p className="mt-1 break-all font-mono text-small">{showHidden(q.url || q.image)}</p>
      {q.connection && <p className="text-small text-muted">Each user signs in to {showHidden(app ?? "")} with their own account.</p>}
      {q.settings && <Settings s={q.settings} />}
      {q.reason && <p className="mt-2">“{showHidden(q.reason)}”</p>}
      {q.note && <p className="mt-2 text-small text-warn">Earlier approval: {showHidden(q.note)}.</p>}
      {q.approvingBy && <p role="status" className="mt-2 text-small text-warn" data-testid={`approving-${q.serverName}`}>Being approved by {q.approvingBy} now. The decision comes in a moment.</p>}
      {canDecide && !own && (
        <div className="mt-3 space-y-2">
          <input id={`comment-${q.name}`} aria-label="Comment for the requester" className={field} value={comment}
            onChange={(e) => setComment(e.target.value)} placeholder="Comment (optional)" />
          <div className="flex flex-wrap gap-2">
            <Button className="w-auto" disabled={replaced || decide.isPending || !!q.approvingBy} onClick={(e) => decideOn(e, "approve")}>Approve {q.serverName}</Button>
            <Button variant="outline" className="w-auto" disabled={replaced || decide.isPending || !!q.approvingBy} onClick={(e) => decideOn(e, "deny")}>Deny</Button>
          </div>
          <p className="text-small text-muted">{q.url ? "Approving lets the gateway reach this URL." : "Approving starts exactly this image digest."} Access still needs a rule.</p>
        </div>
      )}
      {own && (
        <div className="mt-2 space-y-2">
          <p className="text-small text-muted">You asked for this, so another approver decides.</p>
          <WithdrawButton name={q.name} serverName={q.serverName} busy={replaced || !!q.approvingBy} />
        </div>
      )}
      {/* Below the buttons: when this block goes, Approve stays where it is. */}
      {replaced && (
        <div className="mt-3 space-y-2">
          <p role="alert" className="text-small text-warn">This request was replaced after you opened the page. Show the new request, read it and decide again.</p>
          <Button variant="outline" className="w-auto" onClick={showNew}>Show the new request</Button>
        </div>
      )}
      {decide.isError && <p className="mt-2 text-bad">{decide.error.message}</p>}
    </div>
  );
}

// Settings that an approval copies and the request form does not send (a request made with kubectl can hold them), as
// they are written in the object. A Secret is named, with its key; its content is never read.
function Settings({ s }: { s: NonNullable<RequestView["settings"]> }) {
  const lines = [
    ...(s.args ?? []).map((a) => ["Argument", a]),
    ...(s.env ?? []).map((e) => ["Environment", e.secretKeyRef ? `${e.name} from the Secret ${e.secretKeyRef.name}, key ${e.secretKeyRef.key}` : `${e.name}=${e.value ?? ""}`]),
    ...(s.mcpPort ? [["Server setting", `Port ${s.mcpPort}`]] : []),
    ...(s.resultCompression ? [["Server setting", `Result compression ${JSON.stringify(s.resultCompression)}`]] : []),
  ];
  return (
    <dl className="mt-2 rounded-md border border-warn p-2 text-small" data-testid="request-settings">
      {lines.map(([label, text], i) => <div key={i}><dt className="text-muted">{label}</dt><dd className="whitespace-pre-wrap break-all font-mono">{showHidden(text!)}</dd></div>)}
    </dl>
  );
}

// The name of a decided request. A server that exists links to its page, History section.
function DecisionName({ q, exists }: { q: RequestView; exists: boolean }) {
  const label = q.displayName || q.serverName;
  return exists ? <Link to="/servers/$name" params={{ name: q.serverName }} hash="history" className="text-accent-text underline">{label}</Link> : <>{label}</>;
}
