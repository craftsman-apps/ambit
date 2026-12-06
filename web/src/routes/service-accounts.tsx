import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { getJSON, sendJSON, useConfig, useGroups } from "@/api";
import { ciTabs } from "@/lib/tool-setup";
import { Button } from "@/components/ui/button";
import { Field, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { accountProblems, keyProblems, savedAs } from "@/lib/forms";
import { errorText } from "@/components/detail";
import { Shell } from "@/components/shell";
import { ConnectTool, CopyBlock, FirstUse, day, field, type KeyView, type URLs } from "@/routes/keys";

// Settings → Service accounts (admins only): non-human identities <name>@svc.ambit.internal for CI jobs and agents.
// The console has each key's hash only; a new key is shown once, here, and never again.

export type Settings = { enabled: boolean; maxDays: number; exposureDays: number; lastUsedAvailable: boolean };
export type Account = { name: string; displayName: string; identity: string; group: string; groupSeen: string | null; description: string; created: string; createdBy: string;
  keys: KeyView[]; warnings: string[] };
export type AccountList = { settings: Settings; accounts: Account[]; urls: URLs };
type Created = { key: string; view: KeyView; urls: URLs };

const DOMAIN = "@svc.ambit.internal";
const th = "px-3 py-2.5 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
// The newest use of any key of the account; "not yet" when none was used, "unknown" without the audit trail.
export function lastUse(a: Account, available: boolean): string {
  const t = a.keys.map((k) => k.lastUsed).filter((x): x is string => !!x).sort().pop();
  return t ? day(t) : available ? "not yet" : "unknown";
}

export const useAccounts = () => useQuery({ queryKey: ["service-accounts"], queryFn: () => getJSON<AccountList>("/api/admin/service-accounts") });
export const live = (a: Account) => a.keys.filter((k) => k.status !== "stopped");

function NewAccount({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const groups = useGroups();
  const [displayName, setDisplayName] = useState("");
  const [group, setGroup] = useState("");
  const [description, setDescription] = useState("");
  const create = useMutation({
    mutationFn: () => sendJSON("POST", "/api/admin/service-accounts", { displayName: displayName.trim(), group: group.trim(), description: description.trim() }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["service-accounts"] }); onClose(); },
  });
  const f = useCreateForm({ problems: accountProblems({ displayName, group, description }), mutation: create, values: { displayName, group, description },
    send: () => create.mutate(), fields: ["displayName", "name", "group", "description"] });
  const known = useAccounts().data?.accounts;
  const taken = useMemo(() => new Set(known?.map((a) => a.name)), [known]);
  const made = savedAs(displayName, 40, "account", taken);
  return (
    <form className="space-y-3 rounded-md border border-line p-4" aria-label="New service account" {...f.form}>
      <h2 className="font-semibold">New service account</h2>
      <NameField value={displayName} onChange={setDisplayName} error={f.errors.displayName ?? f.errors.name} placeholder="CI deploy (production)"
        naming={{ max: 40, fallback: "account", taken }} />
      <p className="text-small text-muted">
        Identity: <span data-testid="sa-identity" className="font-mono">{(displayName.trim() ? made : "<name>") + DOMAIN}</span>. Calls are recorded under this identity. It cannot be used again, even after the account is deleted.
      </p>
      <Field name="group" label="Group" error={f.errors.group}
        hint="The account gets what AccessRules and Budgets give this group, and nothing that is open to everyone signed in. A group of its own (for example eng-ci) keeps a runaway job from using up the people's group limits.">
        {(p) => <><input {...p} className={field} value={group} list="sa-groups" onChange={(e) => setGroup(e.target.value)} placeholder="eng-ci" />
          <datalist id="sa-groups">{groups.data?.filter((g) => !["ambit-admins", "ambit-approvers"].includes(g.name)).map((g) => <option key={g.name} value={g.name} />)}</datalist></>}
      </Field>
      <Field name="description" label="Description" optional error={f.errors.description}>
        {(p) => <input {...p} className={field} value={description} onChange={(e) => setDescription(e.target.value)} placeholder="GitHub Actions, repository web, release job" />}
      </Field>
      <SubmitBar label="Create" verb="create the account" pending={create.isPending} problems={f.problems} formError={f.formError} onCancel={onClose} />
    </form>
  );
}

// New key, or rotation when the account has one live key: after the new key is shown, offer to revoke the old one.
export function NewKey({ account, settings, onClose }: { account: Account; settings: Settings; onClose: () => void }) {
  const qc = useQueryClient();
  const options = [30, 90, 365].filter((d) => d <= settings.maxDays);
  const [old] = useState(() => live(account).length === 1 ? live(account)[0] : null); // the key to rotate out, fixed when the form opens: the refresh after Create adds the new one
  const [name, setName] = useState("");
  const [scope, setScope] = useState<"llm" | "mcp" | "both">("llm");
  const [days, setDays] = useState(String(options.includes(90) ? 90 : options[options.length - 1] ?? 30));
  const [created, setCreated] = useState<Created | null>(null); // the only place the plain key lives
  const [oldGone, setOldGone] = useState(false);
  const refresh = () => { for (const k of ["service-accounts", "admin-keys", "admin-key-events"]) qc.invalidateQueries({ queryKey: [k] }); };
  const create = useMutation({
    gcTime: 0, // the plain key must not stay in the mutation cache after it is dismissed
    mutationFn: () => sendJSON("POST", `/api/admin/service-accounts/${encodeURIComponent(account.name)}/keys`, { name: name.trim(), scope, days: Number(days) }) as Promise<Created>,
    onSuccess: (c) => { setCreated(c); refresh(); },
  });
  const revokeOld = useMutation({
    mutationFn: () => sendJSON("DELETE", `/api/admin/keys/${encodeURIComponent(old!.id)}`),
    onSuccess: () => { setOldGone(true); refresh(); },
  });
  const f = useCreateForm({ problems: keyProblems({ name }), mutation: create, values: { name, scope, days }, send: () => create.mutate(), fields: ["name", "scope", "days"] });
  if (created) {
    return (
      <div className="space-y-3 rounded-md border border-line p-4">
        <h3 className="font-semibold">Key ‘{created.view.name}’ created for {account.identity}</h3>
        <p className="font-medium">This is the only time the key is shown. Put it in the CI system's secret store now.</p>
        <CopyBlock text={created.key} testId="new-key" label="Key" />
        <ConnectTool urls={created.urls} keyText={created.key} scope={created.view.scope} tabsFor={ciTabs} title="Use it in a job" pickModel={false} />
        <FirstUse id={created.view.id} admin />
        {old && !oldGone && (
          <div className="space-y-2 rounded-md bg-warn-soft p-3" data-testid="rotate-old">
            <p>When the job uses the new key, revoke the old key ‘{old.name}’ ({old.prefix}). Its last use: {old.lastUsed ? day(old.lastUsed) : settings.lastUsedAvailable ? "not yet" : "unknown"}.</p>
            {revokeOld.isError && <p className="text-bad" role="alert">{revokeOld.error.message}</p>}
            <Button variant="outline" className="w-auto py-1" disabled={revokeOld.isPending} onClick={() => revokeOld.mutate()}>Revoke the old key now</Button>
          </div>
        )}
        {oldGone && <p role="status" className="text-ok">The old key is revoked.</p>}
        <Button className="w-auto" onClick={() => { setCreated(null); create.reset(); onClose(); }}>Done</Button>
      </div>
    );
  }
  return (
    <form className="space-y-3 rounded-md border border-line p-4" aria-label={old ? "Rotate key" : "New key"} {...f.form}>
      <h3 className="font-semibold">{old ? "Rotate key: create the new key" : "New key"}</h3>
      <Field name="name" label="Key name" error={f.errors.name} hint="Any characters. It helps you tell the keys apart.">
        {(p) => <input {...p} className={field} value={name} onChange={(e) => setName(e.target.value)} placeholder="gha-2026-12" autoComplete="off" />}
      </Field>
      <div className="grid grid-cols-2 gap-3">
        <Field name="scope" label="Scope" error={f.errors.scope}>
          {(p) => <select {...p} className={field} value={scope} onChange={(e) => setScope(e.target.value as "llm" | "mcp" | "both")}>
            <option value="llm">LLM</option><option value="mcp">MCP</option><option value="both">LLM and MCP</option></select>}
        </Field>
        <Field name="days" label="End date" error={f.errors.days}>
          {(p) => <select {...p} className={field} value={days} onChange={(e) => setDays(e.target.value)}>
            {options.map((d) => <option key={d} value={d}>{d} days from now</option>)}</select>}
        </Field>
      </div>
      <SubmitBar label="Create key" verb="create the key" pending={create.isPending} problems={f.problems} formError={f.formError} onCancel={onClose} />
    </form>
  );
}

// Settings → Service accounts: a table. A row opens the account's page (/settings/service-accounts/<name>): facts,
// warnings, keys (New key, Rotate key, Revoke), history and Delete.
export function ServiceAccountsPage() {
  const q = useAccounts();
  const config = useConfig();
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const s = q.data?.settings;
  const available = !!s?.lastUsedAvailable;
  return (
    <Shell crumb="Settings / Service accounts">
      <section className="max-w-5xl space-y-4 p-5">
        <div className="flex items-start justify-between gap-4">
          <div className="space-y-1">
            <h1 className="text-h1 font-semibold tracking-tight">Service accounts</h1>
            <p className="text-muted">Identities for CI jobs and background agents. A service account belongs to one group, has up to 2 keys, and keeps working when a person leaves.
              {" "}<a className="underline" href="https://ambitproject.dev/docs/service-accounts" target="_blank" rel="noreferrer">How service accounts work</a></p>
          </div>
          {s?.enabled && !creating && <Button className="w-auto shrink-0" onClick={() => setCreating(true)}>New service account</Button>}
        </div>
        {s && (
          <div className="space-y-1">
            <dl className="grid grid-cols-[210px_1fr] gap-x-3 gap-y-1.5">
              <dt className="text-muted">Service accounts</dt><dd>{s.enabled ? "On" : "Off"}</dd>
              <dt className="text-muted">Longest end date</dt><dd>{s.maxDays} days</dd>
              <dt className="text-muted">After the issuer is offboarded</dt><dd>{s.exposureDays === 0 ? "the key stops at once" : `the key stops within ${s.exposureDays} days`}</dd>
            </dl>
            <p className="text-small text-muted">Set in the Helm values (serviceAccounts.*)</p>
          </div>
        )}
        {config.data?.mode === "gitops" && <p className="text-muted">Service accounts and their keys are written by the console directly, not through Git. What they may use comes from AccessRules and Budgets, which go through pull requests.</p>}
        {q.data && !s?.enabled && <p className="text-muted">Service accounts are switched off. Existing keys are kept and refused by the gateways; revoking and deleting still work.</p>}
        {creating && <NewAccount onClose={() => setCreating(false)} />}
        {q.isError && <p className="text-bad" role="alert">{errorText(q.error, "service accounts")}</p>}
        {q.data?.accounts.length === 0 && <p className="text-muted">No service accounts.</p>}
        {!!q.data?.accounts.length && (
          <div className="relative overflow-x-auto"><table className="w-full border-collapse text-left">
            <caption className="sr-only">Service accounts. A row opens the account's page.</caption>
            <thead><tr className="border-b border-line">
              <th scope="col" className={th}>Identity</th><th scope="col" className={th}>Group</th><th scope="col" className={th}>Live keys</th>
              <th scope="col" className={th}>Last used</th><th scope="col" className={th}>Warnings</th></tr></thead>
            <tbody>
              {q.data.accounts.map((a) => {
                const href = `/settings/service-accounts/${encodeURIComponent(a.name)}`;
                return (
                  <tr key={a.name} data-testid={`sa-${a.name}`} className="cursor-pointer border-b border-line-soft align-top hover:bg-sunken"
                    onClick={(e) => { if (!(e.target as HTMLElement).closest("a")) navigate({ to: href }); }}>
                    <td className="px-3 py-2.5"><Link to={href} className="text-accent-text underline">{a.displayName || a.identity}</Link>
                      {a.displayName && <span className="block font-mono text-small text-muted">{a.identity}</span>}</td>
                    <td className="px-3 py-2.5 font-mono text-small">{a.group}</td>
                    <td className="px-3 py-2.5 tabular-nums">{live(a).length}</td>
                    <td className="whitespace-nowrap px-3 py-2.5">{lastUse(a, available)}</td>
                    <td className="px-3 py-2.5">{a.warnings.length ? <span className="text-warn">{a.warnings.length === 1 ? "1 warning" : `${a.warnings.length} warnings`}</span> : <span className="text-muted">none</span>}</td>
                  </tr>);
              })}
            </tbody>
          </table></div>
        )}
      </section>
    </Shell>
  );
}
