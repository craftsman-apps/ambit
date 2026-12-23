import { useEffect, useState } from "react";
import { PersonLink } from "@/components/person-link";
import { Link } from "@tanstack/react-router";
import { useConfig } from "@/api";
import { Button } from "@/components/ui/button";
import { errorText, useQuickLook } from "@/components/detail";
import { Shell } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { accountName, actionCodes, actionLabel, countText, day, filterHistory, filterKeys, filtering, historyRows, keyKind, keyKinds, keyNotes, noFilter, noHistoryFilter, pageCount, pageOf,
  settingsGroups, type HistoryFilter, type HistoryRow, type KeyFilter } from "@/lib/key-detail";
import { statusText, scopeName, type KeyView } from "@/routes/keys";
import { KeyQuickLook, OwnerCell, useAdminKeys, useKeyEvents } from "@/routes/key-detail";

// All keys (Settings, admins): the settings in words, every key in a table with a quick look (?key=<key ID>), and the
// History of key changes in words. The settings are Helm values: read-only here.

const th = "px-3 py-2.5 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const control = "rounded-md border border-line bg-surface px-2.5 py-1.5 text-body outline-none focus:border-accent";
const linkClass = "text-accent-text underline";
const ROWS = 200; // the table draws this many keys at a time

function Settings({ settings }: { settings: Parameters<typeof settingsGroups>[0] }) {
  return (
    <section aria-labelledby="key-settings" className="space-y-3">
      <h2 id="key-settings" className="font-semibold">Settings</h2>
      <div className="grid gap-x-10 gap-y-4 md:grid-cols-2">
        {settingsGroups(settings).map((g) => (
          <div key={g.title} data-testid={`settings-${g.title.toLowerCase().replace(/ /g, "-")}`}>
            <h3 className="mb-1.5 text-muted">{g.title}</h3>
            <dl className="grid grid-cols-[minmax(8rem,13rem)_1fr] gap-x-3 gap-y-1.5">
              {g.rows.map(([label, value]) => <div key={label} className="contents"><dt className="text-muted">{label}</dt><dd>{value}</dd></div>)}
            </dl>
          </div>
        ))}
      </div>
      <p className="text-small text-muted" data-testid="how-to-change">
        <span className="font-medium text-ink">How to change.</span> These are Helm values; this page cannot change them. Set them in the Helm values and upgrade the release
        (with the Ambit CLI: <span className="font-mono">ambit upgrade --reuse-values -f change.yaml</span>, where the file holds only the values you change).
        {settingsGroups(settings).map((g) => (
          <span key={g.title} className="block">{g.title}: {g.values.map((v, i) => <span key={v}>{i > 0 && ", "}<span className="font-mono">{v}</span></span>)}.{" "}
            <a className={linkClass} href={g.docs} target="_blank" rel="noopener noreferrer">Documentation</a></span>))}
      </p>
    </section>
  );
}

function Filters({ filter, onChange }: { filter: KeyFilter; onChange: (f: KeyFilter) => void }) {
  return (
    <form role="search" aria-label="Filter keys" className="flex flex-wrap items-end gap-3" onSubmit={(e) => e.preventDefault()}>
      <label className="block"><span className="mb-1 block text-small text-muted">Search by key name</span>
        <input type="search" className={`${control} w-48`} value={filter.q} onChange={(e) => onChange({ ...filter, q: e.target.value })} autoComplete="off" /></label>
      <label className="block"><span className="mb-1 block text-small text-muted">Kind</span>
        <select className={control} value={filter.kind} onChange={(e) => onChange({ ...filter, kind: e.target.value as KeyFilter["kind"] })}>
          <option value="">All kinds</option>{keyKinds.map((k) => <option key={k} value={k}>{k.charAt(0).toUpperCase() + k.slice(1)}</option>)}</select></label>
      <label className="block"><span className="mb-1 block text-small text-muted">Status</span>
        <select className={control} value={filter.status} onChange={(e) => onChange({ ...filter, status: e.target.value as KeyFilter["status"] })}>
          <option value="">Any status</option><option value="active">Active</option><option value="stops-soon">Stops soon</option><option value="stopped">Stopped</option></select></label>
      <label className="block"><span className="mb-1 block text-small text-muted">Owner</span>
        <input type="search" className={`${control} w-48`} value={filter.owner} onChange={(e) => onChange({ ...filter, owner: e.target.value })} placeholder="ana@example.com" autoComplete="off" /></label>
      {filtering(filter) && <Button type="button" variant="outline" className="w-auto" onClick={() => onChange(noFilter)}>Clear filters</Button>}
    </form>
  );
}

function KeyRow({ k, ql, available }: { k: KeyView; ql: ReturnType<typeof useQuickLook>; available: boolean }) {
  const notes = keyNotes(k, available, Date.now()).filter((n) => !n.startsWith("End date lowered"));
  return (
    <tr {...ql.rowProps(k.id)} className={ql.rowClass(k.id)} data-testid={`key-row-${k.id}`}>
      <td className="min-w-[9rem] px-3 py-2.5 [overflow-wrap:anywhere]"><OwnerCell k={k} /></td>
      <td className="min-w-[7rem] px-3 py-2.5 [overflow-wrap:anywhere]">{k.name}</td>
      <td className="whitespace-nowrap px-3 py-2.5">{keyKind(k)}</td>
      <td className="whitespace-nowrap px-3 py-2.5">{scopeName[k.scope]}</td>
      <td className="whitespace-nowrap px-3 py-2.5 font-mono text-small">{k.prefix}</td>
      <td className="px-3 py-2.5">{statusText(k)}{notes.map((n) => <span key={n} className="block text-small text-warn">{n}</span>)}</td>
      <td className="whitespace-nowrap px-3 py-2.5">{day(k.until)}</td>
      <td className="whitespace-nowrap px-3 py-2.5">{k.lastUsed ? day(k.lastUsed) : available ? "not yet" : "unknown"}</td>
    </tr>
  );
}

function KeysTable() {
  const keys = useAdminKeys();
  const [filter, setFilter] = useState<KeyFilter>(noFilter);
  const [limit, setLimit] = useState(ROWS);
  const all = keys.data?.keys ?? [];
  const shown = filterKeys(all, filter);
  const available = keys.data?.settings.lastUsedAvailable ?? false;
  const ql = useQuickLook("key", shown.slice(0, limit).map((k) => k.id), () => "/settings/keys", { page: false }); // the rows drawn: a deep link to a key not drawn yet gives no row the Tab stop
  useEffect(() => setLimit(ROWS), [filter]);
  return (
    <SideLayout kind="keys" label={`Quick look: ${ql.selected ?? ""}`} open={ql.selected !== undefined} onClose={ql.close} phone="below"
      side={ql.selected !== undefined ? <KeyQuickLook id={ql.selected} onClose={ql.close} /> : null}>
      <div className="min-w-0 space-y-3 p-5">
        <div className="flex flex-wrap items-baseline gap-x-4">
          <h2 className="font-semibold">Keys</h2>
          {keys.data && <p role="status" data-testid="key-count" className="text-muted">{countText(shown.length, all.length)}</p>}
        </div>
        {keys.isError && <p className="text-bad" role="alert">{errorText(keys.error, "all keys")}</p>}
        <Filters filter={filter} onChange={setFilter} />
        {keys.data && all.length === 0 && <p className="text-muted">Nobody has a key.</p>}
        {all.length > 0 && (
          <div className="relative overflow-x-auto"><table className="w-full border-collapse text-left">
            <caption className="sr-only">Every key. A row opens the key in a panel.</caption>
            <thead><tr className="border-b border-line">
              <th scope="col" className={th}>Owner</th><th scope="col" className={th}>Name</th><th scope="col" className={th}>Kind</th><th scope="col" className={th}>Scope</th>
              <th scope="col" className={th}>Starts with</th><th scope="col" className={th}>Status</th><th scope="col" className={th}>Stops on</th><th scope="col" className={th}>Last used</th></tr></thead>
            <tbody>
              {shown.slice(0, limit).map((k) => <KeyRow key={k.id} k={k} ql={ql} available={available} />)}
              {shown.length === 0 && <tr><td colSpan={8} className="px-3 py-6 text-muted">No key matches the filters.</td></tr>}
            </tbody>
          </table></div>
        )}
        {shown.length > limit && <Button variant="outline" className="w-auto" onClick={() => setLimit(limit + ROWS)}>Show {Math.min(ROWS, shown.length - limit)} more keys</Button>}
      </div>
    </SideLayout>
  );
}

// ---- History ----

function KeyCell({ r, live }: { r: HistoryRow; live: Set<string> }) {
  if (!r.keyId) return <span className="text-muted">–</span>;
  const label = r.keyName ? <>{r.keyName} <span className="font-mono text-small text-muted">{r.keyPrefix}</span></> : <span className="font-mono text-small">Key {r.keyId}</span>;
  return live.has(r.keyId) ? <Link to="/settings/keys" search={{ key: r.keyId }} className={linkClass}>{label}</Link> : <>{label} <span className="text-muted">(deleted)</span></>;
}
function OwnerText({ owner }: { owner: string }) {
  const account = accountName(owner);
  return account ? <Link to={`/settings/service-accounts/${encodeURIComponent(account)}`} className={linkClass}>{owner}</Link> : owner ? <PersonLink email={owner} /> : <span className="text-muted">–</span>;
}

function History() {
  const events = useKeyEvents();
  const keys = useAdminKeys();
  const [filter, setFilter] = useState<HistoryFilter>(noHistoryFilter);
  const [page, setPage] = useState(0);
  const rows = historyRows(events.data?.events ?? [], keys.data?.keys ?? []);
  const shown = filterHistory(rows, filter);
  const pages = pageCount(shown.length);
  const at = Math.min(page, pages - 1);
  const live = new Set((keys.data?.keys ?? []).map((k) => k.id));
  const present = actionCodes.filter((c) => rows.some((r) => r.code === c));
  const change = (f: HistoryFilter) => { setFilter(f); setPage(0); };
  return (
    <section aria-labelledby="key-history-title" className="space-y-3 p-5 pt-0">
      <div className="flex flex-wrap items-baseline gap-x-4">
        <h2 id="key-history-title" className="font-semibold">History</h2>
        {events.data && <p role="status" data-testid="history-count" className="text-muted">{shown.length === rows.length ? `${rows.length} changes` : `${shown.length} of ${rows.length} changes`}</p>}
      </div>
      <p className="text-small text-muted">The newest 500 changes of all keys, newest first. It never shows a key or its hash. Times are UTC.</p>
      {events.isError && <p className="text-bad" role="alert">{errorText(events.error, "the key history")}</p>}
      <form role="search" aria-label="Filter the history" className="flex flex-wrap items-end gap-3" onSubmit={(e) => e.preventDefault()}>
        <label className="block"><span className="mb-1 block text-small text-muted">Action</span>
          <select className={control} value={filter.action} onChange={(e) => change({ ...filter, action: e.target.value })}>
            <option value="">All actions</option>{present.map((c) => <option key={c} value={c}>{actionLabel(c)}</option>)}</select></label>
        <label className="block"><span className="mb-1 block text-small text-muted">Owner</span>
          <input type="search" className={`${control} w-48`} value={filter.owner} onChange={(e) => change({ ...filter, owner: e.target.value })} placeholder="ana@example.com" autoComplete="off" /></label>
        {(filter.action || filter.owner) && <Button type="button" variant="outline" className="w-auto" onClick={() => change(noHistoryFilter)}>Clear filters</Button>}
      </form>
      {events.data && rows.length === 0 && <p className="text-muted">No changes recorded.</p>}
      {rows.length > 0 && (
        <div className="relative overflow-x-auto"><table className="w-full border-collapse text-left" data-testid="history-table">
          <caption className="sr-only">History of key changes</caption>
          <thead><tr className="border-b border-line">
            <th scope="col" className={th}>When</th><th scope="col" className={th}>Who</th><th scope="col" className={th}>Action</th>
            <th scope="col" className={th}>Key</th><th scope="col" className={th}>Owner</th><th scope="col" className={th}>Detail</th></tr></thead>
          <tbody>
            {pageOf(shown, at).map((r) => (
              <tr key={r.key} className="border-b border-line-soft align-top">
                <td className="whitespace-nowrap px-3 py-2.5 font-mono text-small">{r.when}</td>
                <td className="px-3 py-2.5 [overflow-wrap:anywhere]">{r.who}{r.reason && <span className="block text-small text-muted">{r.reason}</span>}</td>
                <td className="px-3 py-2.5">{r.action}</td>
                <td className="px-3 py-2.5 [overflow-wrap:anywhere]"><KeyCell r={r} live={live} /></td>
                <td className="px-3 py-2.5 [overflow-wrap:anywhere]"><OwnerText owner={r.owner} /></td>
                <td className="px-3 py-2.5 text-muted [overflow-wrap:anywhere]">{r.detail}</td>
              </tr>))}
            {shown.length === 0 && <tr><td colSpan={6} className="px-3 py-6 text-muted">No change matches the filters.</td></tr>}
          </tbody>
        </table></div>
      )}
      {pages > 1 && (
        <nav aria-label="History pages" className="flex items-center gap-3">
          <Button variant="outline" className="w-auto" disabled={at === 0} onClick={() => setPage(at - 1)}>Newer</Button>
          <span className="text-muted" data-testid="history-page">Page {at + 1} of {pages}</span>
          <Button variant="outline" className="w-auto" disabled={at >= pages - 1} onClick={() => setPage(at + 1)}>Older</Button>
        </nav>
      )}
    </section>
  );
}

export function SettingsKeysPage() {
  const keys = useAdminKeys();
  const config = useConfig();
  return (
    <Shell crumb="Settings / All keys">
      <div className="space-y-6">
        <div className="max-w-5xl space-y-5 p-5 pb-0">
          <h1 className="text-h1 font-semibold tracking-tight">All keys</h1>
          {keys.data && <Settings settings={keys.data.settings} />}
          {config.data?.mode === "gitops" && <p className="text-muted">Keys are written by the console directly, not through Git.</p>}
        </div>
        <KeysTable />
        <History />
      </div>
    </Shell>
  );
}
