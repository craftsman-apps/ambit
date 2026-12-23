import { useEffect, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { isProposed, sendJSON, useApprovers, useConfig, useConnections, useMe, useRequests, useServers, type PullRequest, type RequestInput } from "@/api";
import { Button } from "@/components/ui/button";
import { Crumbs } from "@/components/detail";
import { Field, inputClass, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell } from "@/components/shell";
import { addressName, serverProblems, slugName } from "@/lib/forms";
import { keyShaped } from "@/lib/usage";
import { cn } from "@/lib/utils";

type How = "add" | "request";
const empty: RequestInput = { serverName: "", displayName: "", image: "", url: "", connection: "", transport: "stdio", reason: "" };

// The requester takes back a request that still waits. It stays in the list of decisions as Withdrawn.
export function WithdrawButton({ name, serverName, busy = false }: { name: string; serverName: string; busy?: boolean }) {
  const qc = useQueryClient();
  const withdraw = useMutation({
    mutationFn: () => sendJSON("POST", `/api/server-requests/${encodeURIComponent(name)}/withdraw`, {}),
    onSuccess: () => qc.invalidateQueries(),
  });
  return (
    <>
      <Button variant="outline" className="w-auto max-w-full whitespace-normal [overflow-wrap:anywhere]" disabled={withdraw.isPending || busy} onClick={() => withdraw.mutate()}>Withdraw {serverName}</Button>
      {withdraw.isError && <p role="alert" className="mt-1 text-small text-bad">{withdraw.error.message}</p>}
    </>
  );
}

// /servers/new, a full-width page. An admin adds a server directly (recorded in Audit, no approval) or can still ask for
// one; everyone else asks, and another approver decides (nobody decides their own request).
export function ServerNewPage() {
  const me = useMe().data;
  const admin = me?.role === "admin";
  const search = useSearch({ strict: false }) as { how?: string; name?: string };
  const [picked, setPicked] = useState<How | null>(search.how === "request" ? "request" : null);
  // The name that the address gave, kept as it was when the page opened. A value that looks like a key is taken out of the address at once
  // (a key is never kept in an address or in the history); the form says that it was not used.
  const [given] = useState(search.name);
  const navigate = useNavigate();
  useEffect(() => {
    if (keyShaped(search.name)) navigate({ to: "/servers/new", search: (search.how === "request" ? { how: "request" } : {}) as never, replace: true });
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  const how: How = admin ? (picked ?? "add") : "request";
  const requests = useRequests();
  const mine = (requests.data ?? []).filter((q) => !q.decision && !q.state && q.requestedBy === me?.email);
  return (
    <Shell crumb={<Crumbs items={[{ label: "Govern" }, { label: "MCP servers", to: "/servers" }, { label: how === "add" ? "Add server" : "Request a server" }]} />}>
      <section className="max-w-4xl min-w-0 space-y-6 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">{how === "add" ? "Add server" : "Request a server"}</h1>
          <p className="text-muted">{how === "add"
            ? "You are an admin, so the server is added now and Audit records that you added it. No one else approves it."
            : "Nothing runs until another approver or admin approves the request. Nobody decides on their own request."}</p>
        </div>
        {mine.length > 0 && (
          <div data-testid="my-requests">
            <h2 className="mb-2 text-h2 font-semibold">Your requests that wait</h2>
            <ul className="space-y-2">
              {mine.map((q) => (
                <li key={q.name} className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-surface p-3">
                  <span><span className="font-medium">{q.displayName || q.serverName}</span> <span className="text-small text-muted">{q.approvingBy ? `is being approved by ${q.approvingBy}` : "waits for an approver"}</span></span>
                  <span><WithdrawButton name={q.name} serverName={q.serverName} busy={!!q.approvingBy} /></span>
                </li>
              ))}
            </ul>
          </div>
        )}
        <ServerForm how={how} admin={admin} onHow={setPicked} nameFromAddress={given} />
      </section>
    </Shell>
  );
}

function ServerForm({ how, admin, onHow, nameFromAddress }: { how: How; admin: boolean; onHow: (h: How) => void; nameFromAddress?: string }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const config = useConfig().data;
  const conns = useConnections();
  const servers = useServers();
  const requests = useRequests();
  const approvers = useApprovers();
  const [remote, setRemote] = useState(false);
  const [pr, setPR] = useState<PullRequest | null>(null);
  const [folder, setFolder] = useState({ on: false, sizeMiB: "64", mountPath: "/tmp" });
  const fromAddress = useMemo(() => addressName(nameFromAddress), [nameFromAddress]);
  const [f, setF] = useState<RequestInput>({ ...empty, displayName: fromAddress.name });
  const set = (k: keyof RequestInput) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>) => setF({ ...f, [k]: e.target.value });
  const where = (r: boolean) => { setRemote(r); setF({ ...f, image: "", url: "", connection: "", transport: r ? "streamable-http" : "stdio" }); };
  // The console makes the server's name from the display name; the form sends only the display name.
  // Only an admin who adds an image server can set a temporary folder.
  const withFolder = (h: How) => h === "add" && !remote && folder.on;
  const body = (h: How) => ({ ...f, serverName: undefined, displayName: f.displayName.trim(),
    temporaryFolder: withFolder(h) ? { sizeMiB: Number(folder.sizeMiB), mountPath: folder.mountPath } : undefined });
  const send = useMutation({
    // The choice is a variable of the call, not read later: a call that waits (offline) or is in flight keeps the endpoint it was sent to.
    mutationFn: (h: How) => sendJSON("POST", h === "add" ? "/api/servers" : "/api/server-requests", body(h)),
    onSuccess: (res, h) => {
      qc.invalidateQueries();
      if (h === "request") navigate({ to: "/servers" }); // the request shows in the queue, with Withdraw
      else if (isProposed(res)) setPR(res.pullRequest);
      else navigate({ to: "/servers", search: { server: (res as { name: string }).name } });
    },
  });
  // "new" is reserved: the page /servers/new adds a server, so the console never names a server "new".
  const taken = useMemo(() => new Set(["new", ...(servers.data ?? []).map((s) => s.name), ...(requests.data ?? []).filter((q) => !q.decision).map((q) => q.serverName)]), [servers.data, requests.data]);
  const problems = serverProblems({ displayName: f.displayName, image: f.image, url: f.url, remote, transport: f.transport, reason: f.reason, folder: withFolder(how) ? folder : undefined });
  const form = useCreateForm({ problems, mutation: send, values: { f, remote, how, folder }, send: () => send.mutate(how),
    fields: ["displayName", "serverName", "transport", "reason", ...(remote ? ["url", "connection"] : ["image"]), ...(withFolder(how) ? ["sizeMiB", "mountPath"] : [])] }); // only the fields on the screen
  const e = form.errors;
  const others = approvers.data?.approvers ?? [];
  if (pr) return <PullRequestNotice pr={pr} repository={config?.repository} onDone={() => navigate({ to: "/servers" })} />;
  return (
    <form {...form.form} aria-label={how === "add" ? "Add server" : "Request a server"} className="space-y-4 rounded-md border border-line bg-surface p-4">
      {admin && (
        <fieldset className="space-y-1">
          <legend className="mb-1 text-muted">What you want to do</legend>
          <label className="flex items-center gap-2"><input id="how-add" type="radio" name="how" checked={how === "add"} disabled={send.isPending} onChange={() => onHow("add")} /> Add the server now (no approval)</label>
          <label className="flex items-center gap-2"><input type="radio" name="how" checked={how === "request"} disabled={send.isPending} onChange={() => onHow("request")} /> Ask for it (another approver decides)</label>
        </fieldset>
      )}
      {how === "request" && approvers.isSuccess && (others.length === 0
        ? <div role="status" data-testid="no-approver" className="rounded-md border border-warn bg-warn-soft p-3 text-small">
            <p className="font-medium">No one else can decide on this request.</p>
            <p>Ambit knows only people who signed in to the console in the last 90 days, and none of them is another approver or admin. Nobody decides on their own request, so it would wait.</p>
            <p>{admin ? <>You are an admin: <button type="button" className="text-accent-text underline" onClick={() => { onHow("add"); requestAnimationFrame(() => document.getElementById("how-add")?.focus()); }}>add the server now</button>, with no approval.</>
              : "Ask an admin to add the server, or ask an approver to sign in to the console once."}</p>
          </div>
        : <p className="text-small text-muted" data-testid="approvers">Could decide on it: {others.slice(0, 5).map((a) => a.email).join(", ")}{others.length > 5 && ` and ${others.length - 5} more`}. These are approvers and admins who signed in in the last 90 days.</p>)}
      {how === "add" && config?.mode === "gitops" && <p className="text-small text-muted">This install uses GitOps: adding the server opens a pull request.</p>}
      {fromAddress.why && <p role="alert" className="rounded-md border border-bad bg-bad-soft p-3 text-small [overflow-wrap:anywhere]" data-testid="name-from-address">{fromAddress.why}</p>}
      {fromAddress.name !== "" && taken.has(slugName(fromAddress.name, 40)) && f.displayName === fromAddress.name && (
        <p role="status" className="rounded-md border border-warn bg-warn-soft p-3 text-small [overflow-wrap:anywhere]" data-testid="name-taken">A server or a request named {slugName(fromAddress.name, 40)} already exists. The form starts with the name {fromAddress.name}; change it, or the console adds four letters or digits to it.</p>
      )}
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
      {how === "add" && !remote && (
        <fieldset className="space-y-2">
          <legend className="mb-1 text-muted">Temporary folder</legend>
          <label className="flex items-center gap-2"><input type="checkbox" checked={folder.on} disabled={send.isPending} onChange={(ev) => setFolder({ ...folder, on: ev.target.checked })} /> Give the server a folder it can write to</label>
          <p className="text-small text-muted">Files are lost when the server restarts.</p>
          {folder.on && (
            <>
              <Field name="sizeMiB" label="Size limit (MiB)" error={e.sizeMiB}>
                {(p) => <input {...p} className={inputClass} inputMode="numeric" value={folder.sizeMiB} onChange={(ev) => setFolder({ ...folder, sizeMiB: ev.target.value })} />}
              </Field>
              <Field name="mountPath" label="Path" error={e.mountPath}>
                {(p) => <input {...p} className={inputClass} value={folder.mountPath} onChange={(ev) => setFolder({ ...folder, mountPath: ev.target.value })} />}
              </Field>
            </>
          )}
        </fieldset>
      )}
      <Field name="reason" label={how === "add" ? "Why the team needs it" : "Why your team needs it"} optional error={e.reason}>
        {(p) => <textarea {...p} className={cn(inputClass, "font-sans")} rows={3} value={f.reason} onChange={set("reason")} />}
      </Field>
      <SubmitBar label={how === "add" ? "Add server" : "Send request"} verb={how === "add" ? "add the server" : "send the request"} pending={send.isPending}
        problems={form.problems} formError={form.formError} onCancel={() => navigate({ to: "/servers" })} />
    </form>
  );
}
