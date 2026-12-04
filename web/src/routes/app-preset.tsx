import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams, useSearch } from "@tanstack/react-router";
import { isProposed, sendJSON, useConfig, useServers, type EffectiveAccess, type PresetAddInput, type PresetView, type PullRequest, type ServerView } from "@/api";
import { Button } from "@/components/ui/button";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell } from "@/components/shell";
import { Field, NameField, SubmitBar, inputClass, useCreateForm } from "@/components/form";
import { presetProblems, savedAs } from "@/lib/forms";

const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";
async function get<T>(url: string): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin" });
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `${url} returned ${r.status}`);
  return r.json();
}
// getRandomValues works on plain HTTP; randomUUID needs a secure context.
export const newOperation = () => Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, "0")).join("");

function CopyLine({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="flex items-center gap-2">
      <code id="callback-url" className="min-w-0 flex-1 break-all rounded-md border border-line bg-sunken px-2.5 py-1.5 font-mono text-small">{text}</code>
      <Button variant="outline" className="w-auto" onClick={() => navigator.clipboard.writeText(text).then(() => setCopied(true), () => {
        const r = document.createRange(); r.selectNodeContents(document.getElementById("callback-url")!); getSelection()?.removeAllRanges(); getSelection()?.addRange(r);
      })}>{copied ? "Copied" : "Copy"}</Button>
    </div>
  );
}

function SetupForm({ p, onAdded }: { p: PresetView; onAdded: (app: string) => void }) {
  const qc = useQueryClient();
  const repository = useConfig().data?.repository;
  const [operation] = useState(newOperation); // one per form: a retry reuses it
  const [f, setF] = useState({ displayName: p.displayName, clientID: "", clientSecret: "" });
  // The object name is made from the display name (the "Saved as" line shows it). An app and its server share it, so both lists count as used.
  const apps = useQuery({ queryKey: ["apps"], queryFn: () => get<{ apps: { name: string }[] }>("/api/apps") });
  const servers = useServers();
  const taken = new Set([...(apps.data?.apps ?? []), ...(servers.data ?? [])].map((x) => x.name));
  // The name sent with this operation stays while the display name stays: a refetch that now lists the new app as used must not change the retry's name.
  const sent = useRef<{ display: string; name: string } | null>(null);
  const name = sent.current?.display === f.displayName ? sent.current.name : savedAs(f.displayName, 40, "app", taken, operation);
  const [values, setValues] = useState<Record<string, string>>({});
  const [serverURL, setServerURL] = useState(p.serverURL);
  const [scopes, setScopes] = useState((p.scopes ?? []).join(" "));
  const [pr, setPR] = useState<PullRequest | null>(null);
  const custom = serverURL !== p.serverURL || scopes !== (p.scopes ?? []).join(" ");
  const add = useMutation({
    mutationFn: () => { sent.current = { display: f.displayName, name }; return sendJSON("POST", "/api/apps/from-preset", {
      operation, preset: p.id, version: p.version, ...f, displayName: f.displayName.trim(), name, values,
      overrides: custom ? { serverURL: serverURL !== p.serverURL ? serverURL : undefined, scopes: scopes.split(/\s+/).filter(Boolean) } : undefined,
    } satisfies PresetAddInput); },
    onSuccess: (res) => { qc.invalidateQueries({ queryKey: ["apps"] }); if (isProposed(res)) setPR(res.pullRequest); else onAdded(name); },
  });
  const form = useCreateForm({ problems: presetProblems({ ...f, placeholders: p.placeholders ?? [], values }), mutation: add, values: { f, values, serverURL, scopes },
    send: () => add.mutate(), fields: ["displayName", "name"] });
  if (pr) return <PullRequestNotice pr={pr} repository={repository} onDone={() => onAdded(name)} />;
  const e = form.errors;
  const steps = (p.setup ?? "").split(/\n(?=\d+\.\s)/).map((s) => s.replace(/^\d+\.\s*/, ""));
  const callback = p.setup.match(/https?:\/\/\S+\/connections\/callback/)?.[0] ?? "";
  return (
    <form {...form.form} className="space-y-4" aria-label={`Add ${p.displayName}`}>
      <section className="space-y-2 rounded-md border border-line p-4">
        <h2 className="font-semibold">At {p.displayName}</h2>
        <ol className="list-decimal space-y-1 pl-5">{steps.map((s, i) => <li key={i}>{s}</li>)}</ol>
        {callback && <CopyLine text={callback} />}
      </section>
      <section className="space-y-3 rounded-md border border-line p-4">
        <h2 className="font-semibold">In Ambit</h2>
        {(p.placeholders ?? []).map((ph) => (
          <Field key={ph.name} name={ph.name} label={ph.label} error={e[ph.name]}>
            {(fp) => <input {...fp} className={inputClass} placeholder={ph.example} value={values[ph.name] ?? ""} onChange={(ev) => setValues({ ...values, [ph.name]: ev.target.value })} />}
          </Field>
        ))}
        <div className="grid grid-cols-2 gap-3">
          <div className="col-span-2">
            <NameField label="Name users see" value={f.displayName} onChange={(v) => setF({ ...f, displayName: v })} error={e.displayName ?? e.name}
              naming={{ max: 40, fallback: "app", taken, opSuffix: operation }} />
          </div>
          <Field name="clientID" label={p.clientIDLabel} error={e.clientID}>
            {(fp) => <input {...fp} aria-label="Client ID" className={inputClass} value={f.clientID} onChange={(ev) => setF({ ...f, clientID: ev.target.value })} />}
          </Field>
          <Field name="clientSecret" label={p.clientSecretLabel} error={e.clientSecret}>
            {(fp) => <input {...fp} aria-label="Client secret" type="password" autoComplete="new-password" className={inputClass} value={f.clientSecret} onChange={(ev) => setF({ ...f, clientSecret: ev.target.value })} />}
          </Field>
        </div>
        <details>
          <summary className="cursor-pointer text-accent-text">Advanced: server URL and scopes</summary>
          <div className="mt-3 space-y-3">
            <label className="block"><span className="mb-1 block text-muted">MCP server URL</span>
              <input id="preset-server-url" className={field} value={serverURL} onChange={(e) => setServerURL(e.target.value)} /></label>
            <label className="block"><span className="mb-1 block text-muted">Scopes, separated by spaces</span>
              <input id="preset-scopes" className={field} value={scopes} onChange={(e) => setScopes(e.target.value)} /></label>
            {custom && <p className="text-warn">Changed values make this a custom app: it is no longer the tested preset.</p>}
          </div>
        </details>
        <p className={p.revokes ? "" : "text-warn"}>
          {p.revokes ? `When someone leaves, Ambit asks ${p.displayName} to revoke their access. If ${p.displayName} does not confirm it, the Offboarding page shows the error.`
            : `${p.displayName} offers no way to revoke a user's access. Ambit deletes its copy; access ends when the token expires.`}
        </p>
        <p className="text-small text-muted">The secret goes straight into a Kubernetes Secret. It is never shown again and never goes to Git.</p>
        <SubmitBar label={`Add ${p.displayName}`} verb={`add ${p.displayName}`} pending={add.isPending} problems={form.problems} formError={form.formError} />
      </section>
    </form>
  );
}

function PickTools({ app }: { app: string }) {
  const qc = useQueryClient();
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => get<ServerView[]>("/api/servers"), refetchInterval: 3000 });
  const access = useQuery({ queryKey: ["access", app], queryFn: () => get<EffectiveAccess>(`/api/servers/${encodeURIComponent(app)}/access`) });
  const [asked, setAsked] = useState<number | null>(null);
  const [checked, setChecked] = useState<Record<string, boolean>>({});
  const [groups, setGroups] = useState("");
  const read = useMutation({
    mutationFn: () => sendJSON("PUT", `/api/servers/${encodeURIComponent(app)}/tool-reader`, {}),
    onSuccess: () => { setAsked(Date.now()); qc.invalidateQueries({ queryKey: ["servers"] }); },
  });
  const grant = useMutation({
    mutationFn: () => sendJSON("POST", "/api/access-rules", { name: `${app}-users`, groups: groups.split(/[\s,]+/).filter(Boolean), users: [], allSignedIn: false,
      servers: [{ name: app, tools: Object.keys(checked).filter((k) => checked[k]) }] }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["access", app] }),
  });
  const srv = servers.data?.find((s) => s.name === app);
  const a = access.data;
  const waitedTooLong = asked !== null && Date.now() - asked > 30_000 && !srv?.tools.length;
  return (
    <section className="space-y-3 rounded-md border border-line p-4">
      <p role={srv?.ready === "False" || access.isError ? "alert" : undefined}>{srv?.ready === "False" ? `This server is not ready: ${srv.message || "no reason given"}`
        : access.isPending ? "Loading…"
        : access.isError ? access.error.message
        : !a || (!a.allSignedIn && a.groups.length === 0 && a.users.length === 0) ? "Nobody can use its tools yet."
        : `Groups: ${a.groups.join(", ") || "none"}${a.users.length ? ` · people: ${a.users.join(", ")}` : ""} · all signed-in users: ${a.allSignedIn ? "yes" : "no"} · a rule grants all tools: ${a.allTools ? "yes" : "no"}`}</p>
      {a?.allTools && <p className="text-warn">An existing access rule already grants every tool of this server, including tools it adds later.</p>}
      <h2 className="font-semibold">Pick tools</h2>
      <p className="text-muted">Ambit can read this server's tools only with someone's account. Your account is used for that alone, and every admin can see the tool list it returns.</p>
      <div className="flex flex-wrap gap-2">
        <a className="underline" href={`/connections/${encodeURIComponent(app)}/connect`}>Connect your account</a>
        <Button className="w-auto" disabled={read.isPending} onClick={() => read.mutate()}>Use my account to read tools</Button>
      </div>
      {read.isError && <p className="text-bad" role="alert">{read.error.message}</p>}
      {waitedTooLong && <p className="text-muted">Still reading; come back to this page later.</p>}
      {!!srv?.tools.length && (
        <table className="w-full text-body"><tbody>
          {srv.tools.map((t) => (
            <tr key={t.name} className="border-b border-line-soft">
              <td className="px-2 py-1.5"><input type="checkbox" aria-label={t.name} checked={!!checked[t.name]} onChange={(e) => setChecked({ ...checked, [t.name]: e.target.checked })} /></td>
              <td className="px-2 py-1.5 font-mono">{t.name}</td>
              <td className="px-2 py-1.5">{t.description}</td>
              <td className="px-2 py-1.5 text-small">
                {t.destructiveHint && <span className="text-bad">the server says: can delete or change data</span>}
                {t.readOnlyHint && !t.destructiveHint && <span className="text-muted">the server says: read-only</span>}
              </td>
            </tr>
          ))}
        </tbody></table>
      )}
      {!!srv?.tools.length && (
        <div className="flex flex-wrap items-end gap-2">
          <label className="block"><span className="mb-1 block text-muted">Groups</span>
            <input id="grant-groups" className={field} value={groups} onChange={(e) => setGroups(e.target.value)} /></label>
          <Button className="w-auto" disabled={grant.isPending || !Object.values(checked).some(Boolean)} onClick={() => grant.mutate()}>Create access rule</Button>
          <Link to="/settings/apps" className="underline">Skip, do it later</Link>
        </div>
      )}
      {grant.isError && <p className="text-bad" role="alert">{grant.error.message}</p>}
    </section>
  );
}

export function AppPresetPage() {
  const { id } = useParams({ strict: false }) as { id: string };
  const search = useSearch({ strict: false }) as { app?: string; step?: string };
  const q = useQuery({ queryKey: ["presets"], queryFn: () => get<PresetView[]>("/api/presets") });
  const [added, setAdded] = useState<string | null>(search.step === "tools" && search.app ? search.app : null);
  const p = q.data?.find((x) => x.id === id);
  return (
    <Shell crumb={`Settings / Apps / ${p?.displayName ?? id}`}>
      <section className="max-w-4xl space-y-4 p-5">
        <h1 className="text-h1 font-semibold tracking-tight">{p?.displayName ?? id}</h1>
        {p && <p className="text-muted">Preset {p.id}, version {p.version}{p.testedOn ? ` · tested ${p.testedOn}` : ""}{p.preview ? " · preview" : ""}
          {p.requires ? ` · needs: ${p.requires}` : ""} · <a className="underline" href={p.docs} target="_blank" rel="noreferrer">vendor guide</a></p>}
        {q.isError && <p className="text-bad" role="alert">{q.error.message}</p>}
        {q.isSuccess && !p && <p className="text-bad" role="alert">No preset named {id}.</p>}
        {p && !added && <SetupForm p={p} onAdded={setAdded} />}
        {added && <PickTools app={added} />}
      </section>
    </Shell>
  );
}
