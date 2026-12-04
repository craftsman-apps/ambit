import { Fragment, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { sendJSON, useConfig, useConnections, useMe, useRequests, useServers, type RequestInput, type RequestView, type ServerView } from "@/api";
import { Button } from "@/components/ui/button";
import { Field, inputClass, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { serverProblems } from "@/lib/forms";
import { Shell, Status } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { useLayout } from "@/lib/panels";
import { cn } from "@/lib/utils";
import { closedWording } from "@/lib/audit-mode";

const th = "px-3 py-2.5 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";

// "ghcr.io/org/server@sha256:ab82…" is too long for a table cell; the full digest is in the title.
const shortImage = (image: string) => {
  const [repo, digest] = image.split("@sha256:");
  return digest ? `${repo.split("/").slice(-1)[0]}@${digest.slice(0, 12)}` : image;
};
// Where a server runs: its image in the cluster, or the host of a server reached by URL.
const runs = (x: { image: string; url: string }) => x.url ? new URL(x.url).host : shortImage(x.image);

export function ServersPage() {
  const words = closedWording(useConfig().data?.accessMode === "audit");
  const me = useMe();
  const servers = useServers();
  const requests = useRequests();
  const [open, setOpen] = useState<string | null>(null);
  const [asking, setAsking] = useState(false);
  const [queueOpen, setQueueOpen] = useState(false);
  const tablet = useLayout() === "tablet";
  const waiting = (requests.data ?? []).filter((q) => !q.decision && !q.state);
  const decided = (requests.data ?? []).filter((q) => q.decision || q.state);
  const canDecide = me.data?.role === "admin" || me.data?.role === "approver";

  return (
    <Shell crumb="Govern / MCP servers">
      <SideLayout kind="servers" label="Waiting for an approver" open={asking || queueOpen} onClose={() => { setAsking(false); setQueueOpen(false); }}
        side={<div className="space-y-5">
          {asking && <RequestForm onDone={() => setAsking(false)} />}
          <div>
            <h2 className="mb-2 text-h2 font-semibold">Waiting for an approver <span className="font-mono text-muted">{waiting.length}</span></h2>
            {waiting.length === 0 && <p className="text-muted">Nothing is waiting.</p>}
            <div className="space-y-3">
              {waiting.map((q) => <PendingCard key={q.name} q={q} me={me.data?.email ?? ""} canDecide={canDecide} />)}
            </div>
          </div>
        </div>}>
        <section className="min-w-0 space-y-6 p-5">
          <div className="flex items-end justify-between gap-3">
            <div>
              <h1 className="text-h1 font-semibold tracking-tight">MCP servers</h1>
              <p className="text-muted">{words.servers}</p>
            </div>
            <div className="flex gap-2">
              {tablet && <Button variant="outline" className="w-auto whitespace-nowrap" onClick={() => setQueueOpen(true)}>Waiting for an approver {waiting.length}</Button>}
              <Button className="w-auto whitespace-nowrap" onClick={() => setAsking(true)}>Request a server</Button>
            </div>
          </div>
          {servers.isError && <p className="text-bad">{servers.error.message}</p>}
          <div className="overflow-x-auto"><table className="w-full border-collapse [&_td]:px-1.5 [&_th]:px-1.5 min-[1440px]:[&_td]:px-3 min-[1440px]:[&_th]:px-3">
            <thead>
              <tr className="border-b border-line">
                <th className={th}>Server</th><th className={th}>Runs</th><th className={th}>Tools</th>
                <th className={th}>Rules</th><th className={th}>Approved by</th><th className={th}>Status</th>
              </tr>
            </thead>
            <tbody>
              {servers.data?.map((s) => (
                <ServerRow key={s.name} s={s} open={open === s.name} onToggle={() => setOpen(open === s.name ? null : s.name)} />
              ))}
              {servers.data?.length === 0 && (
                <tr><td colSpan={6} className="px-3 py-6 text-muted">No MCP servers yet. Request one; an approver decides.</td></tr>
              )}
            </tbody>
          </table></div>
          {decided.length > 0 && (
            <div>
              <h2 className="mb-2 font-mono text-label uppercase tracking-[.12em] text-muted">Decisions</h2>
              <table className="w-full border-collapse text-body">
                <tbody>
                  {decided.map((q) => (
                    <tr key={q.name} className="border-b border-line-soft align-top">
                      <td className="whitespace-nowrap px-3 py-2">{q.displayName || q.serverName}{q.displayName && <span className="block font-mono text-small text-muted">{q.serverName}</span>}</td>
                      <td className={cn("px-3 py-2", q.decision === "Denied" && "text-bad")}>{q.decision || (q.state === "PullRequestOpen" ? "Pull request open" : "Pull request state unknown")}</td>
                      <td className="px-3 py-2 text-muted">{q.decision ? `asked by ${q.requestedBy}, ${q.decision.toLowerCase()} by ${q.decidedBy}` : `asked by ${q.requestedBy}; the Server appears when the pull request is merged`}{q.comment && `: “${q.comment}”`}
                        {q.pullRequest && <> · <a className="text-accent-text underline" href={q.pullRequest} target="_blank" rel="noopener noreferrer">pull request</a></>}</td>
                      <td className="px-3 py-2 font-mono text-small text-muted" title={q.image || q.url}>{runs(q)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      </SideLayout>
    </Shell>
  );
}

function ServerRow({ s, open, onToggle }: { s: ServerView; open: boolean; onToggle: () => void }) {
  const noRule = closedWording(useConfig().data?.accessMode === "audit").noServerRule;
  const me = useMe();
  const qc = useQueryClient();
  const approve = useMutation({
    mutationFn: () => sendJSON("POST", `/api/servers/${encodeURIComponent(s.name)}/approve-tools`, {}),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["servers"] }),
  });
  const readTools = useMutation({
    mutationFn: () => sendJSON("PUT", `/api/servers/${encodeURIComponent(s.name)}/tool-reader`, {}),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["servers"] }),
  });
  const clearReader = useMutation({
    mutationFn: () => sendJSON("DELETE", `/api/servers/${encodeURIComponent(s.name)}/tool-reader`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["servers"] }),
  });
  return (
    <>
      <tr onClick={onToggle} aria-expanded={open} className={cn("cursor-pointer border-b border-line-soft align-top hover:bg-sunken", open && "bg-selected")}>
        <td className="whitespace-nowrap px-3 py-2.5"><span>{s.displayName || s.name}</span>{s.displayName && s.displayName !== s.name && <span className="block font-mono text-small text-muted">{s.name}</span>}</td>
        <td className="min-w-[8.5rem] px-3 py-2.5 font-mono text-small [overflow-wrap:anywhere]" title={s.image || s.url}>{runs(s)}
          {s.connection && <span className="block font-sans text-small text-muted">each user's own {s.connection} account</span>}</td>
        <td className="px-3 py-2.5 tabular-nums">{s.tools.length || <span className="text-muted">–</span>}</td>
        <td className="px-3 py-2.5">{s.rules.length ? s.rules.map((r, i) => <Fragment key={r}><span className="whitespace-nowrap">{r}{i < s.rules.length - 1 && ","}</span> </Fragment>) : <span className="text-muted">{noRule}</span>}</td>
        <td className="whitespace-nowrap px-3 py-2.5">{s.approvedBy || <span className="text-muted">{s.gitManaged ? "pull request" : "added directly"}</span>}</td>
        <td className="whitespace-nowrap px-3 py-2.5"><Status ready={s.ready} text={s.ready === "True" ? "Running" : undefined} />
          {s.changedTools.length > 0 && <span className="block text-small text-bad">{s.changedTools.length} tool(s) changed</span>}
          {s.toolPinningOff && <span className="block text-small text-warn" data-testid={`pinning-off-${s.name}`} title="No admin's account has read this server's tools, so a changed or new tool is not detected. Use an admin account to read its tools (open the row).">Tool pinning off</span>}</td>
      </tr>
      {s.changedTools.length > 0 && (
        <tr className="border-b border-line-soft bg-warn-soft">
          <td colSpan={6} className="px-3 py-2.5" data-testid={`changed-${s.name}`}>
            <b>Changed since approval:</b> <span className="font-mono">{s.changedTools.join(", ")}</span>. The gateway hides these tools and refuses calls to them.
            Read the new descriptions below before approving.
            {me.data?.role === "admin" && (
              <Button className="ml-3 w-auto" disabled={approve.isPending} onClick={(e) => { e.stopPropagation(); approve.mutate(); }}>Approve new definitions</Button>
            )}
            {approve.isError && <span className="block text-bad">{approve.error.message}</span>}
          </td>
        </tr>
      )}
      {open && (
        <tr className="border-b border-line-soft bg-sunken">
          <td colSpan={6} className="px-3 py-3">
            <p className="mb-2 text-small text-muted">
              Clients see these tools as <span className="font-mono">{s.name}_&lt;tool&gt;</span>. {s.url ? "URL" : "Image"} <span className="font-mono break-all">{s.url || s.image}</span>
              {s.connection && <> · each call uses the caller's own <span className="font-mono">{s.connection}</span> grant</>}
              {s.requestedBy && <> · asked for by {s.requestedBy}</>}
            </p>
            {s.connection && (
              <p className="mb-2 flex flex-wrap items-center gap-2 text-small" data-testid={`reader-${s.name}`}>
                {s.reader && s.toolsRead === "True" ? <span>Tools read with {s.reader}'s account{s.toolsReadAt && `, ${new Date(s.toolsReadAt).toLocaleString()}`}</span>
                  : s.reader && s.toolsRead === "False" ? <span className="text-warn">{s.reader}'s account could not read the tools: {s.toolsReadMessage}</span>
                  : s.reader ? <span className="text-muted">Waiting to read tools with {s.reader}'s account</span>
                  : <span className="text-muted">No account reads this server's tools yet</span>}
                {me.data?.role === "admin" && <>
                  <Button className="w-auto" disabled={readTools.isPending} onClick={() => readTools.mutate()}>Use my account to read tools</Button>
                  {s.reader && <Button variant="outline" className="w-auto" disabled={clearReader.isPending} onClick={() => clearReader.mutate()}>Clear</Button>}
                </>}
                {(readTools.isError || clearReader.isError) && <span className="text-bad" role="alert">{(readTools.error ?? clearReader.error)?.message}</span>}
              </p>
            )}
            {s.toolPinningOff && <p className="mb-2 text-small text-warn">Tool pinning is off for this server: no tool definitions are approved, so a changed or new tool reaches clients without review. An admin's account must read its tools once to pin them.</p>}
            {s.tools.length === 0 && <p className="text-muted">{s.ready === "True" ? "Reading tools…" : s.message || "Tools appear once the server is running."}</p>}
            <ul className="grid grid-cols-2 gap-x-6 gap-y-1">
              {s.tools.map((t) => (
                <li key={t.name}><span className="font-mono text-small">{t.name}</span>
                  {t.description && <span className="block truncate text-small text-muted" title={t.description}>{t.description}</span>}</li>
              ))}
            </ul>
          </td>
        </tr>
      )}
    </>
  );
}

function PendingCard({ q, me, canDecide }: { q: RequestView; me: string; canDecide: boolean }) {
  const qc = useQueryClient();
  const app = useConnections().data?.find((c) => c.name === q.connection)?.displayName ?? q.connection;
  const [comment, setComment] = useState("");
  const decide = useMutation({
    mutationFn: (d: "approve" | "deny") => sendJSON("POST", `/api/server-requests/${encodeURIComponent(q.name)}/${d}`, { comment }),
    onSuccess: () => qc.invalidateQueries(),
  });
  const own = q.requestedBy === me;
  return (
    <div className="rounded-md border border-line bg-surface p-3" data-testid={`request-${q.serverName}`}>
      <p className="font-medium">{q.displayName || q.serverName}</p>
      <p className="text-small text-muted">{q.displayName && <><span className="font-mono">{q.serverName}</span> · </>}asked by {q.requestedBy} · {q.transport}</p>
      <p className="mt-1 break-all font-mono text-small">{q.url || q.image}</p>
      {q.connection && <p className="text-small text-muted">Each user signs in to {app} with their own account.</p>}
      {q.reason && <p className="mt-2">“{q.reason}”</p>}
      {q.note && <p className="mt-2 text-small text-warn">Earlier approval: {q.note}.</p>}
      {canDecide && !own && (
        <div className="mt-3 space-y-2">
          <input id={`comment-${q.name}`} aria-label="Comment for the requester" className={field} value={comment}
            onChange={(e) => setComment(e.target.value)} placeholder="Comment (optional)" />
          <div className="flex flex-wrap gap-2">
            <Button className="w-auto" disabled={decide.isPending} onClick={() => decide.mutate("approve")}>Approve {q.serverName}</Button>
            <Button variant="outline" className="w-auto" disabled={decide.isPending} onClick={() => decide.mutate("deny")}>Deny</Button>
          </div>
          <p className="text-small text-muted">{q.url ? "Approving lets the gateway reach this URL." : "Approving starts exactly this image digest."} Access still needs a rule.</p>
        </div>
      )}
      {own && <p className="mt-2 text-small text-muted">You asked for this, so another approver decides.</p>}
      {decide.isError && <p className="mt-2 text-bad">{decide.error.message}</p>}
    </div>
  );
}

function RequestForm({ onDone }: { onDone: () => void }) {
  const qc = useQueryClient();
  const conns = useConnections();
  const servers = useServers();
  const requests = useRequests();
  const [remote, setRemote] = useState(false);
  const [f, setF] = useState<RequestInput>({ serverName: "", displayName: "", image: "", url: "", connection: "", transport: "stdio", reason: "" });
  const set = (k: keyof RequestInput) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>) => setF({ ...f, [k]: e.target.value });
  const where = (r: boolean) => { setRemote(r); setF({ ...f, image: "", url: "", connection: "", transport: r ? "streamable-http" : "stdio" }); };
  // The console makes the server's name from the display name; the form sends only the display name.
  const send = useMutation({
    mutationFn: () => sendJSON("POST", "/api/server-requests", { ...f, serverName: undefined, displayName: f.displayName.trim() }),
    onSuccess: () => { qc.invalidateQueries(); onDone(); },
  });
  const taken = useMemo(() => new Set([...(servers.data ?? []).map((s) => s.name), ...(requests.data ?? []).filter((q) => !q.decision).map((q) => q.serverName)]), [servers.data, requests.data]);
  const problems = serverProblems({ displayName: f.displayName, image: f.image, url: f.url, remote, transport: f.transport, reason: f.reason });
  const form = useCreateForm({ problems, mutation: send, values: { f, remote }, send: () => send.mutate(),
    fields: ["displayName", "serverName", "transport", "reason", ...(remote ? ["url", "connection"] : ["image"])] }); // only the fields on the screen
  const e = form.errors;
  return (
    <form {...form.form} aria-label="Request a server" className="space-y-3 rounded-md border border-line bg-surface p-4">
      <h2 className="text-h2 font-semibold">Request a server</h2>
      <NameField autoFocus value={f.displayName} onChange={(v) => setF({ ...f, displayName: v })} error={e.displayName ?? e.serverName}
        placeholder={remote ? "Jira" : "Postgres (read-only)"} naming={{ max: 40, fallback: "server", taken }} />
      <fieldset className="space-y-1">
        <legend className="mb-1 text-muted">Where it runs</legend>
        <label className="flex items-center gap-2"><input type="radio" name="req-where" checked={!remote} onChange={() => where(false)} /> In the cluster, from a container image</label>
        <label className="flex items-center gap-2"><input type="radio" name="req-where" checked={remote} onChange={() => where(true)} /> Already running elsewhere, reached by URL</label>
      </fieldset>
      {!remote && (
        <Field name="image" label="Image, pinned by digest" error={e.image}>
          {(p) => <input {...p} className={inputClass} value={f.image} onChange={set("image")} placeholder="ghcr.io/org/server@sha256:…" />}
        </Field>
      )}
      {remote && (
        <>
          <Field name="url" label="Server URL" error={e.url}>
            {(p) => <input {...p} className={inputClass} value={f.url} onChange={set("url")} placeholder="https://mcp.example.com/mcp" />}
          </Field>
          <Field name="connection" label="Sign-in for each user" error={e.connection}>
            {(p) => <select {...p} className={cn(inputClass, "font-sans")} value={f.connection} onChange={set("connection")}>
              <option value="">None: the server needs no user sign-in</option>
              {conns.data?.map((c) => <option key={c.name} value={c.name}>{c.displayName} (each user connects their own account)</option>)}
            </select>}
          </Field>
        </>
      )}
      <Field name="transport" label="Transport" error={e.transport}>
        {(p) => <select {...p} className={inputClass} value={f.transport} onChange={set("transport")}>
          {!remote && <option value="stdio">stdio</option>}<option value="streamable-http">streamable-http</option><option value="sse">sse</option>
        </select>}
      </Field>
      <Field name="reason" label="Why your team needs it" optional error={e.reason}>
        {(p) => <textarea {...p} className={cn(inputClass, "font-sans")} rows={3} value={f.reason} onChange={set("reason")} />}
      </Field>
      <SubmitBar label="Send request" verb="send the request" pending={send.isPending} problems={form.problems} formError={form.formError} onCancel={onDone} />
    </form>
  );
}
