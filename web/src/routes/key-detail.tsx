// A key: its page on My keys (/keys/<key ID>) and its quick look on All keys (?key=<key ID>), built on the detail kit
// (components/detail.tsx). The URL holds the key ID, never a key. The console has only a key's hash, so no page or panel
// shows the key: the steps on the page show a placeholder where the person puts in the key they saved.
// The page: header, problems, facts, Connect a tool, danger zone. The panel (admins): header, problems, facts, history, danger zone.
import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { getJSON, sendJSON, useMe } from "@/api";
import { Button } from "@/components/ui/button";
import { Crumbs, DangerZone, DetailGate, DetailHeader, DetailPage, Empty, Facts, Menu, Problems, QuickLook, Section, useDeleted, useDetail } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { accountName, eventsOfKey, keyIdOf, historyRows, keyKind, keyNotes, stopsBecause, type HistoryRow, type KeyEventView } from "@/lib/key-detail";
import { keySetCommand } from "@/lib/tool-setup";
import { ConnectTool, CopyBlock, day, scopeName, statusText, useKeys, type KeyList, type KeyView, type KeySettings, type URLs } from "@/routes/keys";

// Where the key goes in the steps of a key that is no longer shown: the person puts in the key they saved.
const KEY_PLACEHOLDER = "ambit_...";
const linkClass = "text-accent-text underline";
const LinkButton = ({ children, ...p }: React.ComponentProps<typeof Link>) => <Button asChild variant="outline" className="w-auto"><Link {...p}>{children}</Link></Button>;

export type AdminKeyList = { settings: KeySettings & { serviceAccounts?: { enabled: boolean; maxDays: number; exposureDays: number } }; keys: KeyView[] };
export const useAdminKeys = () => useQuery({ queryKey: ["admin-keys"], queryFn: () => getJSON<AdminKeyList>("/api/admin/keys") });
export const useKeyEvents = () => useQuery({ queryKey: ["admin-key-events"], queryFn: () => getJSON<{ events: KeyEventView[] | null }>("/api/admin/key-events") });
// useDetail reads a list; a key's lists answer { settings, keys }.
export const keysOf = (q: UseQueryResult<{ keys: KeyView[] } | undefined>) => ({ ...q, data: q.data?.keys }) as unknown as UseQueryResult<KeyView[]>;
export const auditOfKey = (id: string) => `/audit?key=${encodeURIComponent(id)}`;

// ---- Sections 1 to 3: header, problems, facts (the page and the panel draw the same) -------------------------------------

// Where the owner of a key goes: a service account's page, and an agent's page for an agent's key.
export function OwnerCell({ k }: { k: KeyView }) {
  const account = accountName(k.owner);
  return (
    <>
      {account ? <Link to={`/settings/service-accounts/${encodeURIComponent(account)}`} className={linkClass}>{k.owner}</Link> : k.owner}
      {k.agent && <span className="block">Agent <Link to="/agents" search={{ agent: k.agent }} className={`font-mono ${linkClass}`}>{k.agent}</Link></span>}
    </>
  );
}

export function KeyTop({ k, lastUsedAvailable, owner, actions, menu }: { k: KeyView; lastUsedAvailable: boolean; owner: ReactNode; actions?: ReactNode; menu?: ReactNode }) {
  const notes = keyNotes(k, lastUsedAvailable, Date.now());
  const stopped = k.status === "stopped";
  const t = (id: string, v: ReactNode, mono = false) => <span data-testid={`key-${id}`} className={mono ? "font-mono text-small" : undefined}>{v}</span>;
  return (
    <>
      <DetailHeader title={k.name} name={k.id} actions={actions} menu={menu}
        status={<Status ready={stopped ? "False" : k.status === "stops-soon" ? "Unknown" : "True"} text={statusText(k)} />} />
      <Problems tone="bad" items={stopped ? [`This key has stopped (${k.stopsBecause === "inactivity" ? "its owner did not sign in" : "its end date passed"}). The gateways refuse it, and it is deleted within the hour.`] : []} />
      <Problems items={notes} />
      <Facts items={[
        ["Owner", t("owner", owner)],
        ["Kind", t("kind", keyKind(k))],
        ["Scope", t("scope", scopeName[k.scope])],
        ["Starts with", t("starts-with", k.prefix, true)],
        ["Created", t("created", day(k.created))],
        ["End date", t("end-date", day(k.expires))],
        ["Stops on", t("stops-on", <>{day(k.until)}{!stopped && k.until !== k.expires && <span className="text-muted"> ({stopsBecause(k)})</span>}</>)],
        ["Last used", t("last-used", k.lastUsed ? day(k.lastUsed) : lastUsedAvailable ? "not yet" : "unknown")],
        ...(k.issuedBy ? [["Issued by", t("issued-by", k.issuedBy)] as [string, ReactNode]] : []),
        ...(k.sourceRanges?.length ? [["Accepted from", t("ranges", k.sourceRanges.join(", "), true)] as [string, ReactNode]] : []),
        ["Key ID", t("id", k.id, true)],
      ]} />
    </>
  );
}

// ---- Revoke: the same words and the same confirm on the page and in the panel ---------------------------------------------

// admin: the key is another person's, so the admin endpoint is used; on My keys the person's own.
export function RevokeKey({ k, admin, onDone }: { k: KeyView; admin: boolean; onDone: () => void }) {
  const qc = useQueryClient();
  const deleted = useDeleted();
  const [confirming, setConfirming] = useState(false);
  const revoke = useMutation({
    mutationFn: () => sendJSON("DELETE", `${admin ? "/api/admin/keys/" : "/api/keys/"}${encodeURIComponent(k.id)}`),
    onSuccess: () => { for (const key of ["keys", "admin-keys", "admin-key-events", "service-accounts"]) qc.invalidateQueries({ queryKey: [key] }); onDone(); },
  });
  if (!confirming) return <Button variant="outline" className="w-auto" disabled={deleted} onClick={() => setConfirming(true)}>Revoke</Button>;
  return (
    <div role="group" aria-label={`Revoke ${k.name}`} className="space-y-2">
      <p>Revoke the key ‘{k.name}’ (<span className="font-mono">{k.prefix}</span>)? The gateways refuse it within about a second. This cannot be undone.</p>
      {revoke.isError && <p className="text-bad" role="alert">{revoke.error.message}</p>}
      <div className="flex gap-2">
        <Button className="w-auto" disabled={revoke.isPending || deleted} onClick={() => revoke.mutate()}>Revoke key</Button>
        <Button variant="outline" className="w-auto" onClick={() => setConfirming(false)}>Keep it</Button>
      </div>
    </div>
  );
}

// ---- The page on My keys --------------------------------------------------------------------------------------------------

// An existing key's steps. The console showed the key once, when it was created, and cannot show it again.
function Connect({ k, urls }: { k: KeyView; urls?: URLs }) {
  return (
    <Section id="connect" title="Connect a tool">
      {k.status === "stopped" ? <Empty>This key has stopped, so there is nothing to connect. Create a new key on <Link to="/keys" className={linkClass}>My keys</Link>.</Empty> : (
        <div className="space-y-3">
          <p>The console showed this key once, when it was created, and cannot show it again. Where the steps below show <span className="font-mono">{KEY_PLACEHOLDER}</span>, put in the key you saved. {k.agent
            ? <>This key belongs to the agent <span className="font-mono">{k.agent}</span> and carries its scope. If you lost it, revoke this key and create a new key for the agent on the <Link to="/agents" search={{ agent: k.agent }} className="underline">Agents page</Link>; a key created on My keys has no scope.</>
            : "If you lost it, revoke this key and create a new one."}</p>
          {urls ? (
            <>
              <div className="space-y-1">
                <CopyBlock text={keySetCommand(urls, k.scope)} testId="key-set-command" label="Store the key you saved in your keychain (ambit CLI)" />
                <p className="text-small text-muted">It asks for the key (the input is hidden). After it, ambit connect and ambit key print use the stored key.</p>
              </div>
              <ConnectTool urls={urls} keyText={KEY_PLACEHOLDER} scope={k.scope} title="" />
            </>
          ) : <Empty>The gateway addresses are not known, so the steps cannot be shown.</Empty>}
        </div>
      )}
    </Section>
  );
}

function KeyBody({ k, list }: { k: KeyView; list: KeyList }) {
  const me = useMe().data;
  const admin = me?.role === "admin";
  const navigate = useNavigate();
  const deleted = useDeleted();
  return (
    <>
      <KeyTop k={k} lastUsedAvailable={list.settings.lastUsedAvailable} owner={<OwnerCell k={{ ...k, owner: me?.email ?? "" }} />}
        actions={<>
          {admin && <LinkButton to={auditOfKey(k.id)}>Show calls</LinkButton>}
          {k.status !== "stopped" && <LinkButton to="." hash="connect">Connect a tool</LinkButton>}
        </>}
        menu={!deleted && <Menu><Link to="." hash="danger" className={linkClass}>Revoke…</Link></Menu>} />
      <Connect k={k} urls={list.urls} />
      <DangerZone>
        <p className="mb-2 text-muted">Revoking stops every tool that uses this key. It cannot be undone; create a new key if you need one.</p>
        <RevokeKey k={k} admin={false} onDone={() => navigate({ to: "/keys", replace: true })} />
      </DangerZone>
    </>
  );
}

export function KeyPage() {
  const id = keyIdOf(useParams({ from: "/keys/$id" }).id) ?? ""; // an address that holds anything else (a key, say) is never shown back
  const q = useKeys();
  const d = useDetail(keysOf(q), (k) => k.id === id, id);
  const ready = d.state === "ok" || d.state === "deleted";
  if (!id) return (
    <Shell crumb={<Crumbs items={[{ label: "You" }, { label: "My keys", to: "/keys" }]} />}>
      <article className="max-w-4xl space-y-2 p-5">
        <h1 className="text-h1 font-semibold tracking-tight">Key not found</h1>
        <p role="alert">This address does not hold a key ID (12 letters and digits). The console never takes a key in an address. Open the key from <Link to="/keys" className={linkClass}>My keys</Link>.</p>
      </article>
    </Shell>
  );
  return (
    <Shell crumb={<Crumbs items={[{ label: "You" }, { label: "My keys", to: "/keys" }, { label: d.item?.name ?? id }]} />}>
      <DetailPage ready={ready} nav={[["connect", "Connect a tool"], ["danger", "Danger zone"]]}>
        <DetailGate state={d.state} kind="key" name={id} error={d.error} onRetry={d.retry} listHref="/keys">
          {d.item && q.data && <KeyBody key={id} k={d.item} list={q.data} />}
        </DetailGate>
      </DetailPage>
    </Shell>
  );
}

// ---- The quick look on All keys (admins) -----------------------------------------------------------------------------------

// A key's own history as a list: the panel is narrow, so each row stacks.
export function KeyHistory({ rows, of = "key" }: { rows: HistoryRow[]; of?: "key" | "account" }) {
  if (rows.length === 0) return <Empty>No change of this {of} is recorded. The History keeps the newest 500 changes of all keys.</Empty>;
  return (
    <ol className="space-y-2.5" data-testid="key-history">
      {rows.map((r) => (
        <li key={r.key} className="border-l-2 border-line pl-3">
          <span className="block font-mono text-small text-muted">{r.when}</span>
          <span className="block">{r.action}{of === "account" && r.keyName && <span className="text-muted"> · {r.keyName}{r.keyPrefix && ` (${r.keyPrefix})`}</span>}</span>
          <span className="block text-small text-muted">{r.who}{r.reason && ` (${r.reason})`}{r.detail && ` · ${r.detail}`}</span>
        </li>))}
    </ol>
  );
}

export function KeyQuickLook({ id, onClose }: { id: string; onClose: () => void }) {
  const q = useAdminKeys();
  const events = useKeyEvents();
  const d = useDetail(keysOf(q), (k) => k.id === id, id);
  return (
    <QuickLook key={id} onClose={onClose}>
      <DetailGate state={d.state} kind="key" name={id} error={d.error} onRetry={d.retry} listHref="/settings/keys">
        {d.item && q.data && (
          <>
            <KeyTop k={d.item} lastUsedAvailable={q.data.settings.lastUsedAvailable} owner={<OwnerCell k={d.item} />}
              actions={<LinkButton to={auditOfKey(d.item.id)}>Show calls</LinkButton>} />
            <Section id="history" title="History" query={events}>
              <KeyHistory rows={historyRows(eventsOfKey(events.data?.events ?? [], id), q.data.keys)} />
            </Section>
            <DangerZone>
              <RevokeKey k={d.item} admin onDone={onClose} />
            </DangerZone>
          </>
        )}
      </DetailGate>
    </QuickLook>
  );
}
