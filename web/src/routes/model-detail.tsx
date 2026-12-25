// The model page (/models/<name>) and its quick look (?model=<name> on the list): sections 1 to 4 are the quick look,
// the page adds price and budgets, the test call and the danger zone. Built on the detail kit (components/detail.tsx).
// Not built yet, so left out (they need other work): History (a model has no change record).
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { getJSON, isProposed, sendJSON, useBudgets, useConfig, useGatewayUrls, useMe, useModels, useRules, type BudgetView, type ModelPrice, type ModelView, type PriceInfo, type PullRequest, type TestResult } from "@/api";
import { Button } from "@/components/ui/button";
import { LinkButton, linkClass, Crumbs, DangerZone, DetailGate, DetailHeader, DetailPage, Empty, errorText, Facts, Menu, Problems, QuickLook, Section, useDeleted, useDetail } from "@/components/detail";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell, Status } from "@/components/shell";
import { providerName } from "@/lib/providers";
import { noRuleText } from "@/lib/detail";
import { keySource, modelProblems, modelResults, modelSnippet, modelTestNote, rulesNamingModel } from "@/lib/model-detail";
import { CopyBlock } from "@/routes/keys";
import { RecentUse } from "@/routes/recent-use";
import { KeyFields, emptyKeys, keyBody, type KeyValues } from "@/routes/add-model";

const field = "w-28 rounded-md border border-line bg-surface px-2 py-1 font-mono text-small outline-none focus:border-accent";
export const priceText = (p: ModelPrice) => `$${p.inputPerMillionTokens} / $${p.outputPerMillionTokens} per million${p.cachedInputPerMillionTokens ? `, cached input $${p.cachedInputPerMillionTokens}` : ""}${p.cacheWriteInputPerMillionTokens ? `, cache write $${p.cacheWriteInputPerMillionTokens}` : ""}`;
// The controller appends "refused for groups …: no price" to the Ready message when a dollar budget applies.
export const refusedText = (message?: string) => message?.match(/refused for groups [^;]*/)?.[0];

// Edit a model's price (admins): type it, use LiteLLM's suggestion, or remove it. Saving changes the Model
// in Direct mode, or opens a pull request in GitOps mode.
export function PriceEditor({ m, onDone }: { m: ModelView; onDone: () => void }) {
  const qc = useQueryClient();
  const repository = useConfig().data?.repository;
  const info = useQuery({ queryKey: ["price", m.name], queryFn: () => getJSON<PriceInfo>(`/api/models/${encodeURIComponent(m.name)}/price`) });
  const [input, setInput] = useState(m.price?.inputPerMillionTokens ?? "");
  const [output, setOutput] = useState(m.price?.outputPerMillionTokens ?? "");
  const [cached, setCached] = useState(m.price?.cachedInputPerMillionTokens ?? "");
  const [cacheWrite, setCacheWrite] = useState(m.price?.cacheWriteInputPerMillionTokens ?? "");
  const [pr, setPR] = useState<PullRequest | null>(null);
  const save = useMutation({
    mutationFn: (body: object) => sendJSON("PUT", `/api/models/${encodeURIComponent(m.name)}/price`, body),
    onSuccess: (res) => { qc.invalidateQueries({ queryKey: ["models"] }); qc.invalidateQueries({ queryKey: ["recent-use"] }); if (isProposed(res)) setPR(res.pullRequest); else onDone(); },
  });
  if (pr) return <PullRequestNotice pr={pr} repository={repository} onDone={onDone} />;
  const s = info.data?.suggestion;
  return (
    <form className="mt-2 space-y-2 rounded-md border border-line p-2" aria-label={`Price of ${m.name}`}
      onSubmit={(e) => { e.preventDefault(); save.mutate({ inputPerMillionTokens: input.trim(), outputPerMillionTokens: output.trim(), cachedInputPerMillionTokens: cached.trim(), cacheWriteInputPerMillionTokens: cacheWrite.trim() }); }}>
      <div className="flex flex-wrap items-end gap-2">
        <label className="block"><span className="mb-1 block text-small text-muted">Input $ per million</span>
          <input id={`price-in-${m.name}`} inputMode="decimal" className={field} value={input} onChange={(e) => setInput(e.target.value)} required /></label>
        <label className="block"><span className="mb-1 block text-small text-muted">Output $ per million</span>
          <input id={`price-out-${m.name}`} inputMode="decimal" className={field} value={output} onChange={(e) => setOutput(e.target.value)} required /></label>
        <label className="block"><span className="mb-1 block text-small text-muted">Cached input price $ per million (optional)</span>
          <input id={`price-cached-${m.name}`} inputMode="decimal" className={field} value={cached} onChange={(e) => setCached(e.target.value)} aria-describedby={`price-cached-note-${m.name}`} /></label>
        <label className="block"><span className="mb-1 block text-small text-muted">Cache write price $ per million (optional)</span>
          <input id={`price-write-${m.name}`} inputMode="decimal" className={field} value={cacheWrite} onChange={(e) => setCacheWrite(e.target.value)} aria-describedby={`price-cached-note-${m.name}`} /></label>
        <Button type="submit" className="w-auto" disabled={save.isPending}>Save price</Button>
        {m.price && <Button type="button" variant="outline" className="w-auto" disabled={save.isPending} onClick={() => save.mutate({ remove: true })}>Remove price</Button>}
        <Button type="button" variant="outline" className="w-auto" onClick={onDone}>Cancel</Button>
      </div>
      <p id={`price-cached-note-${m.name}`} className="text-small text-muted">Cached input tokens are the input tokens that the provider served from its cache; cache write tokens are the input tokens that it stored there. Leave a cache price empty to count those tokens at the input price. Usage and spending limits use these prices.</p>
      {s && (
        <p className="flex flex-wrap items-center gap-2 text-small text-muted">
          <span>Suggested: {priceText(s)} (LiteLLM list of {s.date}, {s.source})</span>
          <Button type="button" variant="outline" className="w-auto" disabled={save.isPending}
            onClick={() => save.mutate({ inputPerMillionTokens: s.inputPerMillionTokens, outputPerMillionTokens: s.outputPerMillionTokens })}>Use this price</Button>
        </p>
      )}
      {info.data && !s && <p className="text-small text-muted">No suggestion for this model.</p>}
      {info.data?.listError && <p className="text-small text-warn">The price mirror could not be read ({info.data.listError}); suggestions come from the list built into this release.</p>}
      {save.isError && <p className="text-small text-bad" role="alert">{save.error.message}</p>}
    </form>
  );
}

// Change the key in the model's console key Secret (admins). The key is sent once and cleared from the page.
export function KeyEditor({ m, onDone }: { m: ModelView; onDone: (changed: boolean) => void }) {
  const [keys, setKeys] = useState<KeyValues>(emptyKeys);
  const save = useMutation({
    mutationFn: (body: object) => sendJSON("PUT", `/api/models/${encodeURIComponent(m.name)}/key`, body),
    onSuccess: () => onDone(true),
  });
  return (
    <form className="mt-2 space-y-2 rounded-md border border-line p-2" aria-label={`Key of ${m.name}`}
      onSubmit={(e) => { e.preventDefault(); save.mutate(keyBody(m.provider, keys)); setKeys(emptyKeys); }}>
      <KeyFields provider={m.provider} v={keys} set={setKeys} fresh />
      <p className="text-small text-muted">The new key replaces the one in the Secret <span className="font-mono">{m.keySecret}</span>. The console never shows it.</p>
      <div className="flex gap-2">
        <Button type="submit" className="w-auto" disabled={save.isPending}>Save key</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={() => onDone(false)}>Cancel</Button>
      </div>
      {save.isError && <p className="text-small text-bad" role="alert">{save.error.message}</p>}
    </form>
  );
}

type Deleted = { secret: string; secretRemoved: boolean; secretNote?: string };

// Delete a model (admins). Refused while an access rule, a router or another model's fallback names it.
export function DeleteModel({ m, onDone }: { m: ModelView; onDone: (result: string) => void }) {
  const qc = useQueryClient();
  const repository = useConfig().data?.repository;
  const [pr, setPR] = useState<PullRequest | null>(null);
  const del = useMutation({
    mutationFn: () => sendJSON("DELETE", `/api/models/${encodeURIComponent(m.name)}`),
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ["models"] }); qc.invalidateQueries({ queryKey: ["unfinished-models"] }); qc.invalidateQueries({ queryKey: ["model-secrets"] });
      if (isProposed(res)) { setPR(res.pullRequest); return; }
      const d = res as Deleted;
      onDone(`Model ${m.name} deleted.` + (d.secret ? (d.secretRemoved ? ` Its Secret ${d.secret} was removed.` : ` The Secret ${d.secret} was ${d.secretNote}.`) : ""));
    },
  });
  if (pr) return <PullRequestNotice pr={pr} repository={repository} onDone={() => onDone("")} />;
  return (
    <div className="mt-2 space-y-2 rounded-md border border-line p-2" role="group" aria-label={`Delete ${m.name}`}>
      <p className="text-small">Delete model <span className="font-mono">{m.name}</span>? People lose access to it at once.{" "}
        {m.consoleKey ? <>The key Secret <span className="font-mono">{m.keySecret}</span> is deleted too.</>
          : m.keySecret ? <>The Secret <span className="font-mono">{m.keySecret}</span> is kept.</> : null}</p>
      <div className="flex gap-2">
        <Button type="button" className="w-auto" disabled={del.isPending} onClick={() => del.mutate()}>Delete model</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={() => onDone("")}>Cancel</Button>
      </div>
      {del.isError && <p className="text-small text-bad" role="alert">{del.error.message}</p>}
    </div>
  );
}


const pageHref = (name: string) => `/models/${encodeURIComponent(name)}`;
// A link that looks like the outline buttons next to it.

// Section 4. Every rule that names the model, as a link; the empty state says it is closed and what to do.
function WhoCanUse({ m }: { m: ModelView }) {
  const rules = useRules();
  const admin = useMe().data?.role === "admin";
  const audit = useConfig().data?.accessMode === "audit";
  const named = rulesNamingModel(rules.data ?? [], m.name);
  return (
    <Section id="who" title="Who can use it" query={rules}>
      {named.length === 0
        ? <Empty>{noRuleText("model", audit, admin)} {admin && <Link to="/access-rules/new" search={{ model: m.name }} className={linkClass}>New rule with this model</Link>}</Empty>
        : <ul className="space-y-1">{named.map((r) => <li key={r.rule}><Link to="/access-rules" search={{ rule: r.rule }} className={`font-mono ${linkClass}`}>{r.rule}</Link> <span className="text-muted">lets in {r.who}</span></li>)}</ul>}
      {!admin && named.length > 0 && <p className="mt-2 text-small text-muted">Only the rules that include you are shown.</p>}
    </Section>
  );
}

// Sections 1 to 4: what the quick look shows, and the top of the page. actions and menu: the page's own buttons.
function ModelTop({ m, test, actions, menu }: { m: ModelView; test: React.ReactNode; actions?: React.ReactNode; menu?: React.ReactNode }) {
  const admin = useMe().data?.role === "admin";
  return (
    <>
      <DetailHeader title={m.displayName} name={m.name} status={<Status ready={m.ready} />} actions={<>{test}{actions}</>} menu={menu} />
      <Problems items={modelProblems(m)} tone="bad" />
      <Facts items={[
        ["Name clients send", <span className="font-mono">{m.model}</span>],
        ["Provider", providerName[m.provider] ?? m.provider],
        ...(admin && m.baseURL ? [["Base URL", <span className="break-all font-mono" data-testid="model-base-url">{m.baseURL}</span>] as [string, React.ReactNode]] : []),
        ...(admin && m.additionalBaseURLs?.length ? [["Additional base URLs", <span className="break-all font-mono" data-testid="model-additional-base-urls">{m.additionalBaseURLs.join(", ")}</span>] as [string, React.ReactNode]] : []),
        ...(admin ? [["Key", keySource(m)] as [string, string]] : []),
      ]} />
      <WhoCanUse m={m} />
    </>
  );
}

export function ModelQuickLook({ name, onClose }: { name: string; onClose: () => void }) {
  const d = useDetail(useModels(), (m) => m.name === name, name);
  return (
    <QuickLook key={name} fullPage={pageHref(name)} onClose={onClose}>
      <DetailGate state={d.state} kind="model" name={name} error={d.error} onRetry={d.retry} listHref="/models">
        {d.item && <ModelTop m={d.item} test={<LinkButton to={pageHref(name)} hash="test">Test</LinkButton>} />}
      </DetailGate>
    </QuickLook>
  );
}

const limits = (b: BudgetView) => [b.groupLimit != null && `${b.groupLimit} requests a day for the group`, b.userLimit != null && `${b.userLimit} for each person`,
  b.groupDollarLimit && `$${b.groupDollarLimit} a day for the group`, b.userDollarLimit && `$${b.userDollarLimit} for each person`,
  b.groupMinuteLimit != null && `${b.groupMinuteLimit} requests a minute for the group`, b.userMinuteLimit != null && `${b.userMinuteLimit} a minute for each person`].filter(Boolean).join(", ");

// Section 5: the price. Section 5b: the budgets of the groups that can use the model. Budgets are for admins, so the
// query is off for everyone else (a section whose query is off shows its children).
function PriceAndBudgets({ m }: { m: ModelView }) {
  const admin = useMe().data?.role === "admin";
  const budgets = useBudgets({ enabled: admin });
  const applies = (budgets.data ?? []).filter((b) => m.allSignedIn || m.allowedGroups.includes(b.group));
  return (
    <>
      <Section id="price" title="Price">
        <p>{m.price ? <span className="font-mono">{priceText(m.price)}</span> : <span className="text-muted">No price. A dollar budget cannot count this model's cost.</span>}</p>
        {refusedText(m.message) && <p className="text-small text-warn">{refusedText(m.message)}</p>}
      </Section>
      <Section id="budgets" title="Budgets that apply" query={budgets}>
        {!admin ? <Empty>Only admins can see budgets.</Empty>
          : applies.length === 0 ? <Empty>No budget applies to the groups that use this model. <Link to="/budgets" className={linkClass}>Budgets</Link></Empty>
          : <ul className="space-y-1">{applies.map((b) => <li key={b.name}><Link to="/budgets" hash={b.group} className={`font-mono ${linkClass}`}>{b.group}</Link> <span className="text-muted">{limits(b)}</span></li>)}</ul>}
        {admin && <p className="mt-2 text-small text-muted">A budget limits the people in its group. A person who is let in by name can also be limited by the budgets of the groups they belong to.</p>}
      </Section>
    </>
  );
}

// Section 6: the call to copy. The model is the name clients send, never the object name.
function SendTestCall({ m }: { m: ModelView }) {
  const on = useConfig().data?.testModels;
  const deleted = useDeleted();
  const press = useMutation<TestResult, Error, void>({ mutationFn: () => sendJSON("POST", `/api/test/model/${encodeURIComponent(m.name)}/call`, {}) });
  const can = !!on && !m.model.includes("*") && !deleted && !press.isPending;
  return (
    <div className="mb-4" data-testid="test-buttons">
      <p className="mb-2 text-muted">{modelTestNote(on, m.model)}</p>
      {!!on && !m.model.includes("*") && <Button variant="outline" className="w-auto" disabled={!can} onClick={() => press.mutate()}>Send test call</Button>}
      <div role="status" aria-live="polite" className="mt-3 min-h-6" data-testid="test-result">
        {press.isPending && <span className="text-muted">Checking...</span>}
        {press.isError && <span className="text-bad">{errorText(press.error, "this test")}</span>}
        {press.data && !press.isPending && (
          <span className={press.data.outcome === "answered" ? "" : press.data.outcome === "refused" ? "text-warn" : "text-bad"}>
            <span className="font-medium">{press.data.outcome === "answered" ? "Answered. " : press.data.outcome === "refused" ? "Refused. " : "Failed. "}</span>{press.data.text}
          </span>
        )}
      </div>
    </div>
  );
}

function TestModel({ m }: { m: ModelView }) {
  const urls = useGatewayUrls();
  const llm = urls.data?.llm ?? "http://<gateway address>";
  return (
    <Section id="test" title="Test this model" query={urls}>
      <SendTestCall m={m} />
      <p className="mb-2">Run this in a terminal. It sends one small call as the key's owner and may cost a few tokens. Paste an <span className="font-mono">ambit_</span> key when it asks (it is not shown). You make a key on <Link to="/keys" className={linkClass}>Keys</Link>.</p>
      <CopyBlock text={modelSnippet(llm, m.model)} testId="model-snippet" label="Test call (curl)" />
      <table className="mt-3 w-full border-collapse text-small">
        <caption className="sr-only">What each answer means</caption>
        <thead><tr className="border-b border-line text-left font-mono text-label uppercase tracking-[.1em] text-muted"><th scope="col" className="py-1.5 pr-3 font-medium">Answer</th><th scope="col" className="py-1.5 font-medium">Meaning</th></tr></thead>
        <tbody>{modelResults.map((r) => <tr key={r.code} className="border-b border-line-soft align-top"><th scope="row" className="py-1.5 pr-3 text-left font-mono font-normal">{r.code}</th><td className="py-1.5">{r.means}</td></tr>)}</tbody>
      </table>
    </Section>
  );
}

function ModelBody({ m, onNotice }: { m: ModelView; onNotice: (text: string) => void }) {
  const admin = useMe().data?.role === "admin";
  const deleted = useDeleted();
  const [editing, setEditing] = useState<"price" | "key" | null>(null);
  const [confirming, setConfirming] = useState(false);
  return (
    <>
      <ModelTop m={m}
        test={<LinkButton to="." hash="test">Test</LinkButton>}
        actions={admin && <>
          <Button variant="outline" className="w-auto" disabled={deleted} aria-expanded={editing === "price"} onClick={() => setEditing(editing === "price" ? null : "price")}>Edit price</Button>
          {m.consoleKey && <Button variant="outline" className="w-auto" disabled={deleted} aria-expanded={editing === "key"} onClick={() => { onNotice(""); setEditing(editing === "key" ? null : "key"); }}>Change key</Button>}
        </>}
        menu={admin && !deleted && <Menu><Link to="." hash="danger" className={linkClass}>Delete…</Link></Menu>} />
      {editing === "price" && !deleted && <div className="mb-4"><PriceEditor m={m} onDone={() => setEditing(null)} /></div>}
      {editing === "key" && !deleted && <div className="mb-4"><KeyEditor m={m} onDone={(changed) => { setEditing(null); if (changed) onNotice(`Key of ${m.name} changed. New requests use it within a few seconds.`); }} /></div>}
      <PriceAndBudgets m={m} />
      <TestModel m={m} />
      <RecentUse kind="model" value={m.model} />
      {admin && !deleted && (
        <DangerZone>
          {confirming
            ? <DeleteModel m={m} onDone={(msg) => { setConfirming(false); onNotice(msg); }} />
            : <Button variant="outline" className="w-auto" onClick={() => { onNotice(""); setConfirming(true); }}>Delete</Button>}
        </DangerZone>
      )}
    </>
  );
}

export function ModelPage() {
  const { name } = useParams({ from: "/models/$name" });
  const d = useDetail(useModels(), (m) => m.name === name, name);
  const admin = useMe().data?.role === "admin";
  const [notice, setNotice] = useState("");
  const ready = d.state === "ok" || d.state === "deleted";
  return (
    <Shell crumb={<Crumbs items={[{ label: "Govern" }, { label: "Models", to: "/models", search: { model: name } }, { label: name }]} />}>
      <DetailPage ready={ready} nav={[["who", "Who can use it"], ["price", "Price"], ["budgets", "Budgets"], ["test", "Test"], ["recent", "Recent use"], ...(admin ? [["danger", "Danger zone"] as [string, string]] : [])]}>
        {notice && <p className="mb-3 text-small" role="status" data-testid="model-notice">{notice}</p>}
        <DetailGate state={d.state} kind="model" name={name} error={d.error} onRetry={d.retry} listHref="/models">
          {d.item && <ModelBody key={name} m={d.item} onNotice={setNotice} />}
        </DetailGate>
      </DetailPage>
    </Shell>
  );
}
