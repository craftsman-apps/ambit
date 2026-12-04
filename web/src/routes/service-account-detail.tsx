// A service account's page (/settings/service-accounts/<name>), built on the detail kit (components/detail.tsx): header (New key or
// Rotate key), warnings, facts, keys (Revoke), history, danger zone (Delete). Admins only: the list answer is the admins' own.
import { useState } from "react";
import { useMutation, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { sendJSON } from "@/api";
import { Button } from "@/components/ui/button";
import { Crumbs, DangerZone, DetailGate, DetailHeader, DetailPage, Empty, Facts, Menu, Problems, Section, useDeleted, useDetail } from "@/components/detail";
import { Shell } from "@/components/shell";
import { accountNameOf, historyRows } from "@/lib/key-detail";
import { day, scopeName, statusText } from "@/routes/keys";
import { KeyHistory, auditOfKey, useKeyEvents } from "@/routes/key-detail";
import { NewKey, lastUse, live, useAccounts, type Account, type AccountList } from "@/routes/service-accounts";

const linkClass = "text-accent-text underline";
const th = "px-3 py-2.5 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";

const accountsOf = (q: UseQueryResult<AccountList | undefined>) => ({ ...q, data: q.data?.accounts }) as unknown as UseQueryResult<Account[]>;
// What the sign-in records say about the account's group (#327): told as a fact; a group that was seen and is gone quiet is a warning.
export const groupSeenText = (seen: string | null) => seen === null ? "Not known: the console cannot read the sign-in records."
  : seen === "" ? "No person has signed in with this group. That is fine for a group made for this account alone; if the group is meant to have people, check its spelling."
  : `A person signed in with this group on ${seen}.`;

function Keys({ a, list, adding, onAdd }: { a: Account; list: AccountList; adding: boolean; onAdd: (v: boolean) => void }) {
  const qc = useQueryClient();
  const deleted = useDeleted();
  const [confirmKey, setConfirmKey] = useState<string | null>(null);
  const refresh = () => { for (const k of ["service-accounts", "admin-keys", "admin-key-events", "keys"]) qc.invalidateQueries({ queryKey: [k] }); };
  const revoke = useMutation({
    mutationFn: (id: string) => sendJSON("DELETE", `/api/admin/keys/${encodeURIComponent(id)}`),
    onSuccess: () => { setConfirmKey(null); refresh(); },
  });
  return (
    <Section id="keys" title="Keys">
      {adding && <div className="mb-4"><NewKey account={a} settings={list.settings} onClose={() => onAdd(false)} /></div>}
      {revoke.isError && <p className="mb-2 text-bad" role="alert">{revoke.error.message}</p>}
      {a.keys.length === 0 ? <Empty>No keys. Use New key in the header to make the first one.</Empty> : (
        <div className="relative overflow-x-auto"><table className="w-full border-collapse text-left">
          <caption className="sr-only">Keys of this service account</caption>
          <thead><tr className="border-b border-line"><th scope="col" className={th}>Starts with</th><th scope="col" className={th}>Name</th><th scope="col" className={th}>Scope</th>
            <th scope="col" className={th}>Status</th><th scope="col" className={th}>Stops on</th><th scope="col" className={th}>Last used</th><th scope="col" className={th}>Issued by</th>
            <th scope="col" className={th}><span className="sr-only">Actions</span></th></tr></thead>
          <tbody>
            {a.keys.map((k) => (
              <tr key={k.id} className="border-b border-line-soft align-top">
                <td className="px-3 py-2.5 font-mono text-small">{k.prefix}</td><td className="px-3 py-2.5 [overflow-wrap:anywhere]">{k.name}</td><td className="px-3 py-2.5">{scopeName[k.scope]}</td>
                <td className="px-3 py-2.5">{statusText(k)}</td><td className="whitespace-nowrap px-3 py-2.5">{day(k.until)}</td>
                <td className="whitespace-nowrap px-3 py-2.5">{k.lastUsed ? day(k.lastUsed) : list.settings.lastUsedAvailable ? "not yet" : "unknown"}</td>
                <td className="px-3 py-2.5 [overflow-wrap:anywhere]">{k.issuedBy}</td>
                <td className="px-3 py-2.5">
                  <div className="flex flex-wrap justify-end gap-2">
                    <Button asChild variant="outline" className="w-auto py-1"><Link to={auditOfKey(k.id)}>Show calls</Link></Button>
                    {confirmKey === k.id ? (
                      <span className="inline-flex gap-2" role="alert">
                        <Button className="w-auto py-1" disabled={revoke.isPending || deleted} onClick={() => revoke.mutate(k.id)}>Revoke key</Button>
                        <Button variant="outline" className="w-auto py-1" onClick={() => setConfirmKey(null)}>Keep it</Button>
                      </span>
                    ) : <Button variant="outline" className="w-auto py-1" disabled={deleted} onClick={() => setConfirmKey(k.id)}>Revoke</Button>}
                  </div>
                </td>
              </tr>))}
          </tbody>
        </table></div>
      )}
    </Section>
  );
}

// 503 "try again": the account is deleted but a key delete failed; one retry after the Retry-After time.
function DeleteAccount({ a }: { a: Account }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const deleted = useDeleted();
  const [confirming, setConfirming] = useState(false);
  const n = live(a).length;
  const remove = useMutation({
    mutationFn: async () => {
      try { return await sendJSON("DELETE", `/api/admin/service-accounts/${encodeURIComponent(a.name)}`); }
      catch (e) {
        if (!(e instanceof Error) || !/try again/.test(e.message)) throw e;
        await new Promise((r) => setTimeout(r, 15_000));
        return sendJSON("DELETE", `/api/admin/service-accounts/${encodeURIComponent(a.name)}`);
      }
    },
    onSuccess: () => { for (const k of ["service-accounts", "admin-keys", "admin-key-events", "keys"]) qc.invalidateQueries({ queryKey: [k] }); navigate({ to: "/settings/service-accounts", replace: true }); },
  });
  if (!confirming) return <Button variant="outline" className="w-auto" disabled={deleted} onClick={() => setConfirming(true)}>Delete service account</Button>;
  return (
    <div role="alertdialog" aria-label="Delete service account" className="space-y-2">
      <p>Delete <span className="font-mono">{a.identity}</span> and its {n} live {n === 1 ? "key" : "keys"}? Jobs that use them stop within a second. The name cannot be used again.</p>
      {remove.isError && <p className="text-bad" role="alert">{remove.error.message}</p>}
      <div className="flex gap-2">
        <Button className="w-auto" disabled={remove.isPending || deleted} onClick={() => remove.mutate()}>Delete service account</Button>
        <Button variant="outline" className="w-auto" onClick={() => setConfirming(false)}>Keep it</Button>
      </div>
    </div>
  );
}

function AccountBody({ a, list }: { a: Account; list: AccountList }) {
  const events = useKeyEvents();
  const deleted = useDeleted();
  const [adding, setAdding] = useState(false);
  const n = live(a).length;
  const canAdd = list.settings.enabled && n < 2 && !adding && !deleted;
  const mine = historyRows((events.data?.events ?? []).filter((e) => e.email === a.identity), a.keys);
  return (
    <div data-testid={`sa-${a.name}`}>
      <DetailHeader title={a.displayName || a.identity} name={a.identity}
        actions={<>
          <Button asChild variant="outline" className="w-auto"><Link to="/audit" search={{ identity: "service-account", email: a.identity }}>Show calls</Link></Button>
          {canAdd && <Button variant="outline" className="w-auto" onClick={() => setAdding(true)}>{n === 1 ? "Rotate key" : "New key"}</Button>}
        </>}
        menu={!deleted && <Menu><Link to="." hash="danger" className={linkClass}>Delete…</Link></Menu>} />
      <Problems items={a.warnings} />
      <Facts items={[
        ["Identity", <span className="font-mono text-small" data-testid="sa-identity">{a.identity}</span>],
        ["Group", <span className="font-mono text-small">{a.group}</span>],
        ["Group at sign-in", <span data-testid="sa-group-seen">{groupSeenText(a.groupSeen)}</span>],
        ...(a.description ? [["Description", a.description] as [string, string]] : []),
        ["Created", `${day(a.created)} by ${a.createdBy}`],
        ["Live keys", `${n} of 2`],
        ["Last used", lastUse(a, list.settings.lastUsedAvailable)],
      ]} />
      <Keys a={a} list={list} adding={adding} onAdd={setAdding} />
      <Section id="history" title="History" query={events}>
        <KeyHistory rows={mine} of="account" />
      </Section>
      {!deleted && (
        <DangerZone>
          <DeleteAccount a={a} />
        </DangerZone>
      )}
    </div>
  );
}

export function ServiceAccountPage() {
  const name = accountNameOf(useParams({ from: "/settings/service-accounts/$name" }).name) ?? ""; // anything else in an address is never shown back
  const q = useAccounts();
  const d = useDetail(accountsOf(q), (a) => a.name === name, name);
  const ready = d.state === "ok" || d.state === "deleted";
  if (!name) return (
    <Shell crumb={<Crumbs items={[{ label: "Settings" }, { label: "Service accounts", to: "/settings/service-accounts" }]} />}>
      <article className="max-w-4xl space-y-2 p-5">
        <h1 className="text-h1 font-semibold tracking-tight">Service account not found</h1>
        <p role="alert">This address does not hold a service account name. Open the account from <Link to="/settings/service-accounts" className={linkClass}>Service accounts</Link>.</p>
      </article>
    </Shell>
  );
  return (
    <Shell crumb={<Crumbs items={[{ label: "Settings" }, { label: "Service accounts", to: "/settings/service-accounts" }, { label: name }]} />}>
      <DetailPage ready={ready} nav={[["keys", "Keys"], ["history", "History"], ["danger", "Danger zone"]]}>
        <DetailGate state={d.state} kind="account" name={name} error={d.error} onRetry={d.retry} listHref="/settings/service-accounts">
          {d.item && q.data && <AccountBody key={name} a={d.item} list={q.data} />}
        </DetailGate>
      </DetailPage>
    </Shell>
  );
}
