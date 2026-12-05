import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useRouterState } from "@tanstack/react-router";
import { sendJSON, useModels, useMyAccess } from "@/api";
import { cn } from "@/lib/utils";
import { FIRST_USE_TIMEOUT_MS, firstUseLine, shellNames, toolTabs, usableModelIds, type Block, type Scope, type Shell as ShellName } from "@/lib/tool-setup";
import { Button } from "@/components/ui/button";
import { Field, SubmitBar, useCreateForm } from "@/components/form";
import { keyProblems } from "@/lib/forms";
import { addressDropped, addressDroppedText, keyNotes } from "@/lib/key-detail";
import { Shell } from "@/components/shell";
import { Tabs } from "@/components/tabs";

export type KeyView = { id: string; name: string; prefix: string; scope: "llm" | "mcp" | "both"; created: string;
  expires: string; until: string; owner?: string; lastUsed: string | null;
  status: "active" | "stops-soon" | "stopped"; stopsBecause: "inactivity" | "end-date";
  issuedBy?: string; exposed?: string; // service account keys only
  agent?: string; sourceRanges?: string[]; // agent keys only (docs/agents.md)
  consoleTest?: string }; // "server/<name>" on a console test key; only admins see these (docs/api-keys.md, "Console test keys")
// A key's owner is a service account when its identity is in this domain (only service account keys carry it).
export const isServiceAccount = (owner?: string) => !!owner?.endsWith("@svc.ambit.internal");
export type KeySettings = { enabled: boolean; inactivityDays: number; maxDays: number; lastUsedAvailable: boolean };
export type URLs = { llm: string; mcp: string };
// urls: the gateway addresses for the setup steps. The list never holds a plain key.
export type KeyList = { settings: KeySettings; keys: KeyView[]; urls?: URLs };
type Created = { key: string; view: KeyView; urls: URLs };

async function get<T>(url: string): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin" });
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `${url} returned ${r.status}`);
  return r.json();
}
// Key lists only, never a plain key. The banner (on every page) asks without last use, which costs an audit query.
export const useKeys = (lastUsed = true) => useQuery({ queryKey: ["keys", lastUsed],
  queryFn: () => get<KeyList>(lastUsed ? "/api/keys" : "/api/keys?lastUsed=false"), refetchInterval: 60_000 });

export const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 text-body outline-none focus:border-accent";
export const day = (iso: string) => iso.slice(0, 10);
// "inactivity": the owner's last sign-in sets the stop, before the key's end date.
export const statusText = (k: KeyView) => k.status === "stopped"
  ? (k.stopsBecause === "inactivity" ? "Stopped — owner inactive" : "Stopped — end date")
  : k.status === "stops-soon" ? "Stops soon" : "Active";
export const scopeName = { llm: "LLM", mcp: "MCP", both: "LLM and MCP" } as const;

// Copy with the clipboard API; if it is blocked, select the text so the person can press Ctrl+C.
export function CopyBlock({ text, testId, label }: { text: string; testId: string; label: string }) {
  const [state, setState] = useState<"" | "copied" | "select">("");
  const copy = async (el: HTMLElement | null) => {
    try { await navigator.clipboard.writeText(text); setState("copied"); }
    catch {
      if (el) { const r = document.createRange(); r.selectNodeContents(el); const s = getSelection(); s?.removeAllRanges(); s?.addRange(r); }
      setState("select");
    }
  };
  let pre: HTMLElement | null = null;
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between"><span className="text-muted">{label}</span>
        <Button type="button" variant="outline" className="w-auto py-1" aria-label={`Copy ${label}`} onClick={() => copy(pre)}>Copy</Button></div>
      <pre ref={(e) => { pre = e; }} data-testid={testId} className="overflow-x-auto whitespace-pre-wrap break-all rounded-md border border-line bg-sunken p-2 font-mono text-small select-all">{text}</pre>
      {state === "copied" && <p className="text-small text-muted" role="status">Copied.</p>}
      {state === "select" && <p className="text-small text-warn" role="status">Could not copy. The text is selected: press Ctrl+C (Cmd+C on a Mac).</p>}
    </div>
  );
}

// Shown under the snippets. The keys list already carries each key's last use (from the audit trail); poll it until
// the first request appears. The poll asks for the list only: the plain key is never sent again.
// admin: the key is a service account's, read from the admin list of every key.
export function FirstUse({ id, admin = false }: { id: string; admin?: boolean }) {
  const [started] = useState(Date.now);
  const [timedOut, setTimedOut] = useState(false);
  useEffect(() => { const t = setTimeout(() => setTimedOut(true), FIRST_USE_TIMEOUT_MS); return () => clearTimeout(t); }, []);
  const q = useQuery({ queryKey: ["keys", "first-use", id], refetchInterval: (query) => (query.state.data?.lastUsed || query.state.data?.available === false || timedOut ? false : 30_000),
    queryFn: async () => { const l = await get<KeyList>(admin ? "/api/admin/keys" : "/api/keys"); return { available: l.settings.lastUsedAvailable, lastUsed: l.keys.find((k) => k.id === id)?.lastUsed ?? null }; } });
  const line = firstUseLine({ available: q.data?.available, lastUsed: q.data?.lastUsed ?? null, waitedMs: timedOut ? FIRST_USE_TIMEOUT_MS : Date.now() - started });
  if (!line) return null;
  return <p data-testid="first-use" role="status" className={line.kind === "seen" ? "text-ok" : line.kind === "timeout" ? "text-warn" : "text-muted"}>{line.text}</p>;
}

// The per-tool setup steps for a key: the plain key right after it is created, else KEY_PLACEHOLDER.
// tabsFor: the setup tabs (toolTabs for a person's tools, ciTabs for a service account).
// pickModel false: no model picker (a service account's models are not the signed-in person's); the steps say <model-id>.
export function ConnectTool({ urls, keyText, scope, tabsFor = toolTabs, title = "Connect a tool", pickModel = true }:
  { urls: URLs; keyText: string; scope: Scope; tabsFor?: typeof toolTabs; title?: string; pickModel?: boolean }) {
  const models = useModels();
  const access = useMyAccess();
  const ids = usableModelIds(models.data, access.data);
  // on: the models the person turned on (null: all, at first); dflt: the default model, when it is still on. A list that
  // the models no longer match (the access changed) falls back to all.
  const [on, setOn] = useState<string[] | null>(null);
  const [dflt, setDflt] = useState("");
  const chosenIds = on ? ids.filter((m) => on.includes(m)) : ids;
  const picked = pickModel ? (chosenIds.length ? chosenIds : ids) : [];
  const model = picked.includes(dflt) ? dflt : picked[0] || "";
  // The default model list goes away when one model is left (the access list changed while the page was open). If it had
  // the focus, the focus goes to the model picker, not to the page (#547). Chrome fires blur when it removes a focused
  // element, so the blur is only noted after this render's effects have run (a timeout), and the effect is a layout one.
  const dfltFocused = useRef(false);
  const several = picked.length > 1;
  useLayoutEffect(() => {
    if (!several && dfltFocused.current) {
      dfltFocused.current = false;
      document.querySelector<HTMLElement>('[data-testid="model-picker"], [data-testid="no-model"]')?.focus(); // no model left: the sentence that says so
    }
  }, [several]);
  const tabs = tabsFor({ ...urls, key: keyText, model, models: model ? [model, ...picked.filter((m) => m !== model)] : undefined }, scope);
  const [active, setActive] = useState(tabs[0].id);
  const [shell, setShell] = useState<ShellName>("bash");
  const [variantId, setVariantId] = useState("");
  const tab = tabs.find((t) => t.id === active) ?? tabs[0];
  const variant = tab.variants?.find((v) => v.id === variantId) ?? tab.variants?.[0];
  const { steps, blocks } = variant ?? tab;
  const firstShells = blocks.findIndex((b) => b.shells);
  const picker = <div role="group" aria-label="Shell" className="flex items-center gap-1"><span className="mr-1 text-muted">Shell</span>
    {(Object.keys(shellNames) as ShellName[]).map((k) => <Button key={k} type="button" variant={k === shell ? "primary" : "outline"} aria-pressed={k === shell}
      className="w-auto py-1" onClick={() => setShell(k)}>{shellNames[k]}</Button>)}</div>;
  // One picker for the tab: above the command when the command differs between shells (a model ID that needs quoting) or the blocks use it, else above the first block that does.
  const cliVaries = !!tab.cli && new Set(Object.values(tab.cli.command)).size > 1;
  const pickerAtCli = !!tab.cli && (cliVaries || firstShells >= 0);
  const block = (b: Block, i: number) => <div key={`${tab.id}-${variant?.id ?? ""}-${i}-${b.shells ? shell : ""}`} className="space-y-3">{i === firstShells && !pickerAtCli && picker}
    <CopyBlock text={b.shells ? b.shells[shell] : b.text} testId={`snippet-${tab.id}-${i}`} label={b.label} /></div>;
  return (
    <>
      {title && <h3 className="pt-1 font-semibold">{title}</h3>}
      {scope !== "mcp" && pickModel && (ids.length ? (
        <div className="space-y-2">
          <fieldset className="space-y-1" data-testid="model-picker" tabIndex={-1}><legend className="text-muted">Models for the tool (at least one)</legend>
            <div className="flex flex-wrap gap-x-4 gap-y-1">{ids.map((m) => <label key={m} className="flex min-h-6 items-center gap-2">
              <input type="checkbox" checked={picked.includes(m)} disabled={picked.length === 1 && picked[0] === m}
                onChange={(e) => { setOn(e.target.checked ? [...picked, m] : picked.filter((x) => x !== m)); if (!e.target.checked && m === model) setDflt(""); }} /><span className="break-all">{m}</span></label>)}</div></fieldset>
          {picked.length > 1 && <label className="flex flex-wrap items-center gap-2"><span className="text-muted">Default model</span>
            <select className={cn(field, "w-auto max-w-full")} value={model} onChange={(e) => setDflt(e.target.value)}
              onFocus={() => { dfltFocused.current = true; }} onBlur={() => setTimeout(() => { dfltFocused.current = false; })}>
              {picked.map((m) => <option key={m} value={m}>{m}</option>)}</select></label>}
        </div>
      ) : models.data && access.data && <p className="text-muted" data-testid="no-model" tabIndex={-1}>No model is open to you. The snippets show {"<model-id>"}: replace it with a provider model name once you have access.</p>)}
      <Tabs id="tool" label="Tool" tabs={tabs.map((t) => [t.id, t.title] as const)} value={tab.id} onChange={setActive} panelClassName="space-y-3">
        {tab.warning && <p role="alert" data-testid="tab-warning" className="rounded-md bg-warn-soft p-2 text-warn">{tab.warning}</p>}
        {tab.cli && <div className="space-y-1" data-testid={`cli-${tab.id}`}>
          <p className="font-medium">Fastest: run this in a terminal (needs the ambit CLI)</p>
          {pickerAtCli && picker}
          <CopyBlock text={tab.cli.command[shell]} testId={`cli-command-${tab.id}`} label="Command" />
          <p className="text-small text-muted">{tab.cli.note}</p></div>}
        {tab.cli && <h4 className="pt-1 font-medium text-muted">Or set it up by hand</h4>}
        {tab.variants && <div role="group" aria-label={`${tab.title} version`} className="flex items-center gap-1"><span className="mr-1 text-muted">Version</span>
          {tab.variants.map((v) => <Button key={v.id} type="button" variant={v.id === variant?.id ? "primary" : "outline"} aria-pressed={v.id === variant?.id}
            className="w-auto py-1" onClick={() => setVariantId(v.id)}>{v.title}</Button>)}</div>}
        <ol className="list-decimal space-y-1 pl-5">{steps.map((s) => <li key={s}>{s}</li>)}</ol>
        {blocks.map(block)}
      </Tabs>
    </>
  );
}

function KeyCreated({ created, onDone }: { created: Created; onDone: () => void }) {
  return (
    <div className="space-y-3 rounded-md border border-line p-4">
      <h2 className="font-semibold">Key ‘{created.view.name}’ created</h2>
      <p className="font-medium">This is the only time the key is shown. Store it now.</p>
      <CopyBlock text={created.key} testId="new-key" label="Key" />
      <ConnectTool urls={created.urls} keyText={created.key} scope={created.view.scope} />
      <FirstUse id={created.view.id} />
      <Button className="w-auto" onClick={onDone}>Done</Button>
    </div>
  );
}

function CreateKey({ settings, onClose }: { settings: KeySettings; onClose: () => void }) {
  const qc = useQueryClient();
  const options = [30, 90, 365].filter((d) => d <= settings.maxDays);
  const [name, setName] = useState("");
  const [scope, setScope] = useState("both");
  const [days, setDays] = useState(String(options.includes(90) ? 90 : options[options.length - 1] ?? 30));
  const [created, setCreated] = useState<Created | null>(null); // the only place the plain key lives
  const create = useMutation({
    // gcTime 0 and reset() on Done: the plain key must not stay in TanStack's mutation cache after it is dismissed.
    // (The query client is deliberately not exposed on window to assert this in a browser test.)
    gcTime: 0,
    mutationFn: () => sendJSON("POST", "/api/keys", { name: name.trim(), scope, days: Number(days) }) as Promise<Created>,
    onSuccess: (c) => { setCreated(c); qc.invalidateQueries({ queryKey: ["keys"] }); },
  });
  const f = useCreateForm({ problems: keyProblems({ name }), mutation: create, values: { name, scope, days }, send: () => create.mutate(), fields: ["name", "scope", "days"] });
  if (created) return <KeyCreated created={created} onDone={() => { setCreated(null); create.reset(); onClose(); }} />;
  return (
    <form className="space-y-3 rounded-md border border-line p-4" aria-label="New key" {...f.form}>
      <h2 className="font-semibold">New key</h2>
      <Field name="name" label="Name" error={f.errors.name} hint="Any characters. It helps you tell your keys apart.">
        {(p) => <input {...p} className={field} value={name} onChange={(e) => setName(e.target.value)} placeholder="my laptop" autoComplete="off" />}
      </Field>
      <div className="grid grid-cols-2 gap-3">
        <Field name="scope" label="Scope" error={f.errors.scope}>
          {(p) => <select {...p} className={field} value={scope} onChange={(e) => setScope(e.target.value)}>
            <option value="llm">LLM</option><option value="mcp">MCP</option><option value="both">LLM and MCP</option></select>}
        </Field>
        <Field name="days" label="End date" error={f.errors.days}>
          {(p) => <select {...p} className={field} value={days} onChange={(e) => setDays(e.target.value)}>
            {options.map((d) => <option key={d} value={d}>{d} days from now</option>)}</select>}
        </Field>
      </div>
      {create.isError && create.error.message.startsWith("Sign in again") && (
        // sessions from before the upgrade carry no sign-in time; signing out and in again gives one
        <Button type="button" variant="outline" className="w-auto" onClick={async () => {
          await fetch("/auth/logout", { method: "POST", credentials: "same-origin" }).catch(() => null);
          window.location.assign("/login");
        }}>Sign out and sign in again</Button>
      )}
      <SubmitBar label="Create" verb="create the key" pending={create.isPending} problems={f.problems} formError={f.formError} onCancel={onClose} />
    </form>
  );
}

// My keys: the person's own keys. A row opens the key's page (/keys/<key ID>): facts, the setup steps, Revoke.
export function KeysPage() {
  const q = useKeys();
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const dropped = useRouterState({ select: (s) => !!(s.location.state as unknown as Record<string, unknown>)[addressDropped] });
  const enabled = q.data?.settings.enabled;
  const available = q.data?.settings.lastUsedAvailable ?? false;
  return (
    <Shell crumb="You / My keys">
      <section className="max-w-4xl space-y-4 p-5">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-h1 font-semibold tracking-tight">My keys</h1>
            <p className="text-muted">Personal keys for tools that call the gateway, such as Claude Code or Cursor. A key acts as you, and stops on its end date.</p>
            <p className="text-muted">A key is not a service account: for a CI job or a background agent, ask an admin for a <a className="underline" href="https://ambitproject.dev/docs/service-accounts" target="_blank" rel="noreferrer">service account</a>.</p>
          </div>
          {enabled && !creating && <Button className="w-auto shrink-0" onClick={() => setCreating(true)}>Create key</Button>}
        </div>
        {dropped && <p role="status" data-testid="address-dropped">{addressDroppedText}</p>}
        {q.data && !enabled && <p className="text-muted">Keys are switched off by your administrator.</p>}
        {creating && q.data && <CreateKey settings={q.data.settings} onClose={() => setCreating(false)} />}
        {q.isError && <p className="text-bad" role="alert">{q.error.message}</p>}
        {q.data?.keys.length === 0 && <p className="text-muted">You have no keys.</p>}
        {!!q.data?.keys.length && (
          <table className="w-full border-collapse text-left">
            <thead><tr className="border-b border-line text-muted">
              <th className="py-1.5 font-normal">Name</th><th className="font-normal">Scope</th><th className="font-normal">Starts with</th>
              <th className="font-normal">Status</th><th className="font-normal">Stops on</th><th className="font-normal">Last used</th></tr></thead>
            <tbody>
              {q.data.keys.map((k) => (
                <tr key={k.id} data-testid={`key-row-${k.id}`} className="cursor-pointer border-b border-line-soft hover:bg-sunken"
                  onClick={(e) => { if (!(e.target as HTMLElement).closest("a")) navigate({ to: `/keys/${encodeURIComponent(k.id)}` }); }}>
                  <td className="py-1.5"><Link to={`/keys/${encodeURIComponent(k.id)}`} className="text-accent-text underline-offset-2 hover:underline">{k.name}</Link></td><td>{scopeName[k.scope]}</td>
                  <td className="font-mono text-small">{k.prefix}</td>
                  <td>{statusText(k)}{keyNotes(k, available, Date.now()).filter((n) => !n.startsWith("Stops soon")).map((n) => <span key={n} className="block text-small text-warn">{n}</span>)}</td>
                  <td>{day(k.until)}</td><td>{k.lastUsed ? day(k.lastUsed) : "unknown"}</td>
                </tr>))}
            </tbody>
          </table>
        )}
      </section>
    </Shell>
  );
}
