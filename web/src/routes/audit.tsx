import { useEffect, useState } from "react";
import { PersonLink } from "@/components/person-link";
import { linkClass } from "@/components/detail";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Button } from "@/components/ui/button";
import { Problems, useQuickLook } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { useConfig } from "@/api";
import { csvRow } from "@/lib/csv";
import { knownPlatforms } from "@/lib/agents";
import { gapLines, type AuditGap } from "@/lib/audit-gaps";
import { isStale, switchCheck, utcMinute, type WouldRefuse } from "@/lib/audit-mode";
import { callKey, injectionTag, modeHelp, outcome, refusalText, target, utc, what, withheldText, type Call } from "@/lib/audit-call";
import { AuditCallPanel, OutcomeCell } from "@/routes/audit-call";

// One step of an MCP app's request and approval (issue #112): who did what, on which server, and why it was refused.
type AppEvent = { time: string; action: string; actor: string; role: string; server: string; request: string; requestedBy: string;
  image: string; url: string; comment: string; pullRequest: string; tools: string[]; reason: string };
const actionLabel: Record<string, string> = { requested: "Requested", approved: "Approved", denied: "Denied", withdrawn: "Withdrawn", added: "Added, no approval", "pull-request-opened": "Approved; pull request opened",
  "tools-approved": "Changed tools approved", removed: "Removed", "approve-refused": "Approve refused", "deny-refused": "Deny refused", "withdraw-refused": "Withdraw refused", "add-refused": "Add refused", "tools-approve-refused": "Tool approval refused" };
const appWhat = (e: AppEvent) => e.image || e.url || (e.tools.length ? e.tools.join(", ") : "");
function appCsv(events: AppEvent[]) {
  const rows = events.map((e) => csvRow([utc(e.time), e.action, e.actor, e.role, e.server, e.request, e.requestedBy, appWhat(e), e.comment, e.reason, e.pullRequest]));
  return ["time_utc,action,by,role,server,request,requested_by,image_url_or_tools,comment,refused_reason,pull_request", ...rows].join("\n") + "\n";
}

// A refused request that is not a gateway call (#566): a refused sign-in, console request, device sign-in or key creation.
type Refusal = { time: string; area: string; reason: string; actor: string; role: string; route: string; status: number; agent: string; grant: string; client: string; source: string; suppressed: number };
const areaLabel: Record<string, string> = { "oauth-sign-in": "Sign-in of a hosted agent", "oauth-consent": "Consent of a hosted agent", "oauth-token": "Token of a hosted agent", "oauth-limit": "Sign-in rate limit",
  "console-api": "Console request", "cli-sign-in": "CLI sign-in", "key-create": "Key creation", "agent-create": "Agent creation" };
const refusalWhat = (r: Refusal) => [r.route, r.agent && `agent ${r.agent}`, r.grant && `grant ${r.grant}`, r.client && `client ${r.client}`, r.source && `from ${r.source}`].filter(Boolean).join(" · ");
function refusalCsv(list: Refusal[]) {
  const rows = list.map((r) => csvRow([utc(r.time), r.area, r.reason, r.actor, r.role, r.route, r.status || "", r.agent, r.grant, r.client, r.source, r.suppressed || ""]));
  return ["time_utc,area,reason,actor,role,route,status,agent,grant_id,client,source,suppressed_before", ...rows].join("\n") + "\n";
}

// A press of a console test button (#577): server and model pages. A press the console refused before it made a key has no key.
type TestPress = { time: string; actor: string; role: string; object: string; action: string; tool: string; outcome: string; reason: string; keyId: string; keyDeleted: string; suppressed: number };
const pressWhat = (p: TestPress) => [p.object, p.action === "call" ? (p.tool ? `call ${p.tool}` : "call") : p.action].join(" · ");
function pressCsv(list: TestPress[]) {
  const rows = list.map((p) => csvRow([utc(p.time), p.object, p.action, p.tool, p.outcome, p.reason, p.actor, p.role, p.keyId, p.keyDeleted, p.suppressed || ""]));
  return ["time_utc,object,action,tool,outcome,reason,actor,role,key_id,key_deleted,suppressed_before", ...rows].join("\n") + "\n";
}

async function get<T>(url: string): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin" });
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `${url} returned ${r.status}`);
  return r.json();
}
const field = "w-full min-w-0 rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";
const th = "px-3 py-2 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const today = () => new Date().toISOString().slice(0, 10);

function csv(calls: Call[]) {
  // The compression columns are at the end, so existing spreadsheets keep their positions (#203). Person is appended in 0.9.0.
  const rows = calls.map((c) => csvRow([utc(c.time), c.email || "no person", what(c), target(c), outcome(c), c.status, c.error, c.countsUnknown ? "" : c.inputTokens, c.countsUnknown ? "" : c.outputTokens, c.mark ?? "", c.rulesVersion ?? "",
    c.compression?.bytesIn ?? "", c.compression?.bytesOut ?? "", c.compression?.parts.map((p) => `${c.compression!.mode} ${p.type} ${p.omitted}`).join("; ") ?? "",
    c.injection ? `${c.injection.action}: ${c.injection.rules.join("; ")}` : "",
    c.agent ?? "", c.agentMode ?? "", c.agentOwnerAtIssue ?? "", c.agentOwnerNow ?? "", c.platformDeclared ?? "", c.grantId ?? "", c.tokenIssuer ?? "", c.ingress ?? "", c.callId ?? "", c.masking?.count ?? "", c.withheld?.reason ?? "", c.refusal ?? "", c.limit ?? "", c.limitGroup ?? "", c.keyPrefix ?? "", c.keyAgent ?? "", c.person ?? ""]));
  return ["time_utc,email,what,server_or_model,outcome,status,reason,input_tokens,output_tokens,mark,rules_version,result_bytes_in,result_bytes_out,compression,injection,agent,agent_mode,agent_owner_at_issue,agent_owner_now,platform_declared,grant_id,token_issuer,ingress,call_id,masked_places,withheld_reason,refusal,limit,limit_group,key_prefix,key_agent,person", ...rows].join("\n") + "\n";
}
function download(name: string, text: string) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([text], { type: "text/csv" }));
  a.download = name;
  a.click();
  URL.revokeObjectURL(a.href);
}

// The search state is in the address (#480): every field of the form, the period and the page, so a search can be shared
// and Back works. A key is its ID, never the key itself.
const searchKeys = ["email", "person", "agent", "platform", "ingress", "model", "server", "tool", "outcome", "key", "identity", "refusal", "from", "to", "page", "mode", "protocol", "call"] as const;
type AuditPerson = { person: string; current: boolean; since?: string; until?: string };
const personId = (v?: string) => (v && /^p-[a-z2-7]{24}$/.test(v) ? v : undefined);
export type AuditSearch = Partial<Record<(typeof searchKeys)[number], string>>;
export const auditSearch = (s: Record<string, unknown>): AuditSearch => Object.fromEntries(searchKeys.map((k) => [k, typeof s[k] === "string" ? s[k] : undefined])) as AuditSearch;

type Form = { invalidKey: boolean; approvals: boolean; refusals: boolean; tests: boolean; email: string; person: string; agent: string; platform: string; ingress: string; model: string; server: string; tool: string;
  outcome: string; key: string; identity: string; refusal: string; from: string; to: string };
const pageSize = 100;
const maxPage = 10_001; // the API's offset ends at 1,000,000
const exportMax = 10_000;
const okName = (v?: string) => (v && /^[a-z0-9._-]{1,64}$/.test(v) ? v : undefined); // the console's rule; a bad link value is ignored
const okKey = (v?: string) => (v && /^[a-z2-7]{12}$/.test(v) ? v : undefined); // a key ID; anything else (a key included) is dropped
const oneOf = (v: string | undefined, list: string[]) => (v && list.includes(v) ? v : "");
const outcomes: [string, string][] = [["allowed", "OK"], ["refused", "Refused by policy"], ["failed", "Failed"]];
// Why the gateway refused (ambit.refusal): any reason, or one code.
const refusals: [string, string][] = [["any", "Any reason"], ...Object.entries(refusalText).map(([v, t]) => [v, t] as [string, string])];
const identities: [string, string][] = [["service-account", "Service accounts"], ["key", "Personal and agent keys"], ["jwt", "Sign-in tokens"]];
const yesterday = () => new Date(Date.now() - 864e5).toISOString().slice(0, 10);
const blank = (): Form => ({ invalidKey: false, approvals: false, refusals: false, tests: false, email: "", person: "", agent: "", platform: "", ingress: "", model: "", server: "", tool: "", outcome: "", key: "", identity: "", refusal: "", from: yesterday(), to: today() });
// A key's secret, wherever it is in a value: no field takes one, and one in a link is dropped.
const keyShaped = (v?: string) => !!v && /ambit_[0-9A-Za-z]{10,}/.test(v);
const noText = (v?: string) => (v && v.length <= 200 && !/[\u0000-\u001f\u007f]/.test(v) && !keyShaped(v) ? v : "");
const date = (v: string | undefined, def: string) => {
  const t = v && /^\d{4}-\d{2}-\d{2}$/.test(v) ? new Date(v + "T00:00:00Z") : null;
  return t && !isNaN(t.getTime()) && t.toISOString().slice(0, 10) === v ? v! : def; // 2026-13-01 and 2026-02-30 are not days
};

// What the address says. null: no search in it (the page waits for Search).
function fromAddress(g: AuditSearch): { form: Form; page: number; protocol: boolean; badKey: boolean } | null {
  if (!Object.values(g).some((v) => v !== undefined)) return null;
  const d = blank();
  return { badKey: (g.key !== undefined && !okKey(g.key)) || [g.email, g.model, g.server, g.tool, g.agent, g.platform, g.call].some(keyShaped),
    page: Math.min(maxPage, Math.max(1, Math.floor(Number(g.page)) || 1)), protocol: g.protocol === "true", form: {
    invalidKey: g.mode === "invalid", approvals: g.mode === "approvals", refusals: g.mode === "refusals", tests: g.mode === "tests", email: keyShaped(g.email) ? "" : g.email ?? "", person: personId(g.person) ?? "", agent: okName(g.agent) ?? "", platform: okName(g.platform) ?? "",
    ingress: oneOf(g.ingress, ["private", "public"]), model: noText(g.model), server: noText(g.server), tool: noText(g.tool),
    outcome: oneOf(g.outcome, [...outcomes.map(([v]) => v), "would-refuse"]), key: okKey(g.key) ?? "", identity: oneOf(g.identity, identities.map(([v]) => v)), refusal: oneOf(g.refusal, refusals.map(([v]) => v)),
    from: date(g.from, d.from), to: date(g.to, d.to) } };
}
// The address of a search: only what the search uses, so a link carries no stale fields.
function toAddress(f: Form, page: number, protocol: boolean): AuditSearch {
  const a: AuditSearch = { from: f.from, to: f.to };
  if (f.invalidKey) return { ...a, mode: "invalid" };
  if (f.approvals) return { ...a, mode: "approvals", email: f.email.trim() || undefined };
  if (f.refusals) return { ...a, mode: "refusals", email: f.email.trim() || undefined };
  if (f.tests) return { ...a, mode: "tests", email: f.email.trim() || undefined };
  for (const k of ["email", "agent", "platform", "ingress", "model", "server", "tool", "outcome", "key", "identity", "refusal"] as const) a[k] = f[k].trim() || undefined;
  if (f.person) a.person = f.person; // with the email (the choice below) or alone (a link from the person page)
  if (protocol) a.protocol = "true";
  if (page > 1) a.page = String(page);
  return a;
}
// The request for one page of a search. Protocol messages (tools/list, initialize) are left out unless asked for.
const callsParams = (q: Form, offset: number, limit: number, protocol: boolean, until?: string) => new URLSearchParams({
  ...(q.invalidKey ? { invalidKey: "true" } : {
    ...(q.email && { email: q.email }), ...(q.person && { person: q.person }), ...(q.agent && { agent: q.agent }), ...(q.platform && { platform_declared: q.platform }), ...(q.ingress && { ingress: q.ingress }),
    ...(q.model && { model: q.model }), ...(q.server && { server: q.server }), ...(q.tool && { tool: q.tool }), ...(q.outcome && { outcome: q.outcome }),
    ...(q.key && { key: q.key }), ...(q.identity && { identity: q.identity }), ...(q.refusal && { refusal: q.refusal }), ...(!protocol && { protocol: "false" }), limit: String(limit), offset: String(offset) }),
  from: q.from, to: until ?? nextDay(q.to) });
type KeyChoice = { id: string; name: string; prefix: string; owner?: string };
// A key is picked by its name. Its owner and prefix are added only to tell apart keys with the same name.
const keyText = (k: KeyChoice, all: KeyChoice[]) => `${k.name || k.prefix}${all.filter((o) => o.name === k.name).length > 1 ? ` (${[k.owner, k.prefix].filter(Boolean).join(", ")})` : ""}`;

// "by a@b, of the agent x, with the model m, ..." for the empty answer.
const describe = (q: Form, keys: KeyChoice[]) => [q.email && `by ${q.email}`, q.person && `of person ${q.person}`, q.agent && `of the agent ${q.agent}`, q.platform && `with the declared platform ${q.platform}`,
  q.model && `of the model ${q.model}`, q.server && `to the server ${q.server}`, q.tool && `of the tool ${q.tool}`, q.key && `made with the key ${keys.find((k) => k.id === q.key)?.name ?? q.key}`,
  q.identity && `from ${identities.find(([v]) => v === q.identity)?.[1].toLowerCase()}`, q.outcome && `with the outcome ${q.outcome === "would-refuse" ? "would be refused" : outcomes.find(([v]) => v === q.outcome)?.[1]}`,
  q.refusal && `refused for the reason ${q.refusal}`, q.ingress && `through the ${q.ingress} entrance`].filter(Boolean).join(", ");

// Audit (journey A5): the gateway's calls in a period, refused ones included, one page of 100 at a time. With no filter it
// lists every call; filters narrow it. Or every request made with an invalid key (wrong, revoked or expired), which has no
// person (issue #117), or the MCP apps' requests and decisions.
export function AuditPage() {
  const given = useSearch({ from: "/audit" });
  const navigate = useNavigate({ from: "/audit" });
  const addr = fromAddress(given);
  const q = addr?.form ?? null;
  const page = addr?.page ?? 1, protocol = addr?.protocol ?? false;
  const [form, setForm] = useState<Form>(addr?.form ?? blank());
  const addrKey = JSON.stringify({ ...given, call: undefined }); // opening or closing the call panel does not reset the form
  useEffect(() => { setForm(fromAddress(JSON.parse(addrKey))?.form ?? blank()); }, [addrKey]); // Back and Forward change the form too
  const [droppedKey, setDroppedKey] = useState(false);
  const [onlyInjection, setOnlyInjection] = useState(false);
  const [exporting, setExporting] = useState("");
  const audit = useConfig().data?.accessMode === "audit";
  const keys = useQuery({ queryKey: ["audit-keys"], enabled: !form.invalidKey && !form.approvals && !form.refusals && !form.tests, retry: false, staleTime: 60_000,
    queryFn: () => get<{ keys: KeyChoice[] }>("/api/admin/keys") });
  const keyList = (Array.isArray(keys.data?.keys) ? [...keys.data.keys] : []).sort((a, b) => (a.name || a.prefix).localeCompare(b.name || b.prefix));
  // A key in the address that is not a key ID (a pasted key) is removed from the address at once and never sent.
  useEffect(() => {
    if (!addr?.badKey) return;
    setDroppedKey(true);
    const clean = Object.fromEntries(Object.entries(given).map(([k, v]) => [k, k === "key" || keyShaped(v as string | undefined) ? undefined : v]));
    navigate({ search: clean, replace: true });
  }, [addr?.badKey]); // eslint-disable-line react-hooks/exhaustive-deps
  const res = useQuery({
    queryKey: ["audit", q, page, protocol], enabled: !!q && !q.approvals && !q.refusals && !q.tests, retry: false, placeholderData: keepPreviousData,
    queryFn: () => get<{ calls: Call[]; limited: boolean; total?: number | null; people?: AuditPerson[] }>(`/api/audit?${callsParams(q!, (page - 1) * pageSize, pageSize, protocol)}`),
  });
  const people = res.data?.people ?? [];
  const personDate = (s?: string) => (s ? s.slice(0, 10) : "");
  const apps = useQuery({
    queryKey: ["audit-approvals", q], enabled: !!q?.approvals, retry: false,
    queryFn: () => get<{ events: AppEvent[]; limited: boolean }>(`/api/audit?${new URLSearchParams({ approvals: "true", email: q!.email, from: q!.from, to: nextDay(q!.to) })}`),
  });
  const refs = useQuery({
    queryKey: ["audit-refusals", q], enabled: !!q?.refusals, retry: false,
    queryFn: () => get<{ refusals: Refusal[]; limited: boolean }>(`/api/audit?${new URLSearchParams({ refusals: "true", email: q!.email, from: q!.from, to: nextDay(q!.to) })}`),
  });
  const prs = useQuery({
    queryKey: ["audit-tests", q], enabled: !!q?.tests, retry: false,
    queryFn: () => get<{ tests: TestPress[]; limited: boolean }>(`/api/audit?${new URLSearchParams({ tests: "true", email: q!.email, from: q!.from, to: nextDay(q!.to) })}`),
  });
  const all = res.data?.calls ?? [];
  const total = res.data?.total; // null when the count failed: the calls are right, the total is not known
  const more = !!res.data?.limited;
  const hasInjection = all.some((c) => c.injection);
  const hasVerdicts = all.some((c) => c.outcome === "would-refuse" || c.outcome === "other-model" || c.outcome === "mark-missing");
  const shown = all.filter((c) => !onlyInjection || q?.invalidKey || c.injection); // the injection findings are read after the page is chosen: this page only
  const ql = useQuickLook("call", shown.map(callKey), () => "/audit", { page: false, hint: !(addr?.badKey || q?.approvals || q?.refusals || q?.invalidKey) });
  const go = (f: Form, p: number, proto: boolean) => navigate({ search: toAddress(f, p, proto) });
  const search = (e: React.FormEvent) => {
    e.preventDefault();
    setDroppedKey(false);
    // The same search again must ask again (after an error, or for new calls), not reuse the answer.
    if (JSON.stringify(toAddress(form, 1, protocol)) === JSON.stringify(toAddress(q ?? blank(), page, protocol)) && q) (q.approvals ? apps : q.refusals ? refs : q.tests ? prs : res).refetch(); else navigate({ search: { ...toAddress(form, 1, protocol), call: given.call } }); // an open call stays open: its period may be what changed
  };
  // The export holds exactly the current filters: every page of them, up to 10,000 calls.
  const exportCsv = async () => {
    setExporting("Exporting…");
    try {
      // The end is fixed when the export starts, so calls that arrive meanwhile cannot shift the pages.
      const end = new Date(Math.min(Date.parse(nextDay(q!.to) + "T00:00:00Z"), Date.now() + 1000)).toISOString();
      const rows: Call[] = []; let n = 0, capped = false;
      for (let off = 0; off < exportMax; off += 1000) {
        const r = await get<{ calls: Call[]; total?: number | null; limited?: boolean }>(`/api/audit?${callsParams(q!, off, 1000, protocol, end)}`);
        rows.push(...r.calls); n = r.total ?? rows.length; capped = !!r.limited;
        if (q!.invalidKey || r.calls.length < 1000 || !r.limited) break;
      }
      download(`audit-${q!.invalidKey ? "invalid-key" : ([q!.email, q!.agent, q!.platform, q!.model, q!.server, q!.tool, q!.key].find(Boolean) ?? "all-calls").replace(/[^\w@.-]/g, "_")}-${q!.from}-${q!.to}.csv`, csv(rows.filter((c) => !onlyInjection || c.injection)));
      setExporting(n > rows.length || (capped && rows.length >= exportMax) ? `The file holds the newest ${num(rows.length)}${n > rows.length ? ` of ${num(n)}` : ""} calls; more match. Narrow the period or the filters for the rest.` : "");
    } catch (e) { setExporting(`Export failed: ${(e as Error).message}`); }
  };
  // A pasted key is not kept in a field (it would go into the address and the history).
  const set = (k: keyof Form) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => {
    if (keyShaped(e.target.value)) { setDroppedKey(true); return; }
    setForm({ ...form, [k]: e.target.value.trim() });
  };
  const lastPage = Math.min(maxPage, Math.max(1, Math.ceil((total ?? 0) / pageSize)));
  const calls = !q?.invalidKey;
  const keyMissing = form.key !== "" && !keyList.some((k) => k.id === form.key);
  return (
    <Shell crumb="Evidence / Audit">
      <SideLayout kind="audit" label={`Call: ${ql.selected ?? ""}`} open={ql.selected !== undefined} onClose={ql.close} defaultWidth={380}
        side={ql.selected !== undefined && q && !addr?.badKey && !q.approvals && !q.refusals && !q.tests && !q.invalidKey ? <AuditCallPanel id={ql.selected} onClose={ql.close} from={q.from} to={nextDay(q.to)} row={all.find((c) => callKey(c) === ql.selected)} /> : null}>
      <section className="min-w-0 space-y-4 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Audit</h1>
          <p className="text-muted">Every call made through the gateway, including the ones it refused, every request for an MCP app and its decision, and the refused sign-ins and console requests that are not calls. Search with no filter lists all calls of the period, newest first. Kept for a year. Dates and times are UTC.</p>
        </div>
        <form className="grid grid-cols-[repeat(auto-fill,minmax(12rem,1fr))] items-end gap-2" onSubmit={search}>
          <label><span className="mb-1 block text-muted">Search</span>
            <select id="audit-mode" className={field} value={form.approvals ? "approvals" : form.refusals ? "refusals" : form.tests ? "tests" : form.invalidKey ? "invalid" : "email"} onChange={(e) => setForm({ ...form, invalidKey: e.target.value === "invalid", approvals: e.target.value === "approvals", refusals: e.target.value === "refusals", tests: e.target.value === "tests" })}>
              <option value="email">Calls</option><option value="invalid">Requests with an invalid key</option><option value="approvals">MCP app requests and approvals</option><option value="refusals">Refused sign-ins and console requests</option><option value="tests">Console test presses</option>
            </select></label>
          {!form.invalidKey && <label><span className="mb-1 block text-muted">Email (optional)</span><input id="audit-email" className={field} value={form.email} onChange={(e) => {
            if (keyShaped(e.target.value)) { setDroppedKey(true); return; }
            setForm({ ...form, email: e.target.value.trim(), person: "" });
          }} placeholder="user01@acme.com" /></label>}
          {!form.invalidKey && !form.approvals && !form.refusals && !form.tests && q?.email === form.email.trim() && people.length > 1 && (
            <label><span className="mb-1 block text-muted" title="This address belonged to more than one person. Choose one, or all calls of the address.">Person</span>
              <select id="audit-person" className={field} value={form.person} onChange={(e) => { const next = { ...form, person: e.target.value }; setForm(next); go(next, 1, protocol); }}>
                <option value="">All people of the address</option>
                {people.map((p) => <option key={p.person} value={p.person}>{p.current ? `Current person (since ${personDate(p.since)})` : `Former person (until ${personDate(p.until)})`}</option>)}
              </select></label>
          )}
          {!form.invalidKey && !form.approvals && !form.refusals && !form.tests && form.person && !form.email && (
            <p className="col-span-full" data-testid="audit-one-person">Only calls of the person <span className="font-mono">{form.person}</span>.{" "}
              <button type="button" className={linkClass} onClick={() => { const next = { ...form, person: "" }; setForm(next); go(next, 1, protocol); }}>Show all people</button></p>
          )}
          {!form.invalidKey && !form.approvals && !form.refusals && !form.tests && <>
            <label><span className="mb-1 block text-muted">Model (optional)</span><input id="audit-model" className={field} maxLength={200} value={form.model} onChange={set("model")} placeholder="mock/echo" /></label>
            <label><span className="mb-1 block text-muted">MCP server (optional)</span><input id="audit-server" className={field} maxLength={200} value={form.server} onChange={set("server")} placeholder="github" /></label>
            <label><span className="mb-1 block text-muted">Tool (optional)</span><input id="audit-tool" className={field} maxLength={200} value={form.tool} onChange={set("tool")} placeholder="create_issue" /></label>
            <label><span className="mb-1 block text-muted">Outcome</span><select id="audit-outcome" className={field} value={form.outcome} onChange={set("outcome")}>
              <option value="">Any</option>{outcomes.map(([v, t]) => <option key={v} value={v}>{t}</option>)}
              {(audit || hasVerdicts || form.outcome === "would-refuse") && <option value="would-refuse">Would be refused (audit-only mode)</option>}</select></label>
            <label><span className="mb-1 block text-muted" title="The reason the gateway wrote when it refused the call (ambit.refusal)">Reason refused</span><select id="audit-refusal" className={field} value={form.refusal} onChange={set("refusal")}>
              <option value="">Any call</option>{refusals.map(([v, t]) => <option key={v} value={v} title={t}>{v === "any" ? t : v}</option>)}</select></label>
            <label><span className="mb-1 block text-muted" title="Pick a key by its name. The address holds the key's ID, never the key.">Key</span><select id="audit-key" className={field} value={form.key} onChange={set("key")}>
              <option value="">Any key</option>{keyMissing && <option value={form.key}>Key {form.key} (not in the list)</option>}
              {keyList.map((k) => <option key={k.id} value={k.id}>{keyText(k, keyList)}</option>)}</select></label>
            <label><span className="mb-1 block text-muted">Called with</span><select id="audit-identity" className={field} value={form.identity} onChange={set("identity")}>
              <option value="">Anything</option>{identities.map(([v, t]) => <option key={v} value={v}>{t}</option>)}</select></label>
            <label><span className="mb-1 block text-muted">Agent (optional)</span><input id="audit-agent" className={field} value={form.agent} pattern="[a-z0-9._\-]{0,64}" title="The agent's name: lower-case letters, digits and . _ -" onChange={set("agent")} placeholder="grok-bot-for-sales-x7k2pq" /></label>
            <label><span className="mb-1 block text-muted" title="What the agent's owner said it is. Ambit does not check it.">Declared platform (optional)</span><input id="audit-platform" className={field} value={form.platform} list="audit-platforms" pattern="[a-z0-9._\-]{0,64}" title="A platform name: lower-case letters, digits and . _ -" onChange={set("platform")} placeholder="grok" />
              <datalist id="audit-platforms">{knownPlatforms.map(([v]) => <option key={v} value={v} />)}</datalist></label>
            <label><span className="mb-1 block text-muted">Entrance</span><select id="audit-ingress" className={field} value={form.ingress} onChange={set("ingress")}>
              <option value="">Any</option><option value="private">Private</option><option value="public">Public</option></select></label></>}
          <label><span className="mb-1 block text-muted">From (UTC)</span><input id="audit-from" type="date" className={field} value={form.from} onChange={(e) => setForm({ ...form, from: e.target.value })} /></label>
          <label><span className="mb-1 block text-muted">To (UTC, inclusive)</span><input id="audit-to" type="date" className={field} value={form.to} onChange={(e) => setForm({ ...form, to: e.target.value })} /></label>
          <Button type="submit" className="w-auto" disabled={res.isFetching || apps.isFetching || refs.isFetching || prs.isFetching}>{res.isFetching || apps.isFetching || refs.isFetching || prs.isFetching ? "Searching…" : "Search"}</Button>
        </form>
        {droppedKey && <p className="text-bad" role="alert" data-testid="bad-key">Something that looks like a key was removed and not sent: a key in a link or a search box would leak. Pick a key by its name from the Key list.</p>}
        <WouldRefuseSummary />
        {q && <Gaps from={q.from} to={nextDay(q.to)} />}
        {q?.approvals && apps.isError && !apps.isFetching && <p className="text-bad" role="alert">{apps.error.message}</p>}
        {q?.approvals && apps.data && !apps.isError && <AppEvents events={apps.data.events} limited={apps.data.limited}
          onExport={() => download(`audit-app-approvals-${q.email || "all"}-${q.from}-${q.to}.csv`, appCsv(apps.data.events))} />}
        {q?.refusals && refs.isError && !refs.isFetching && <p className="text-bad" role="alert">{refs.error.message}</p>}
        {q?.refusals && refs.data && !refs.isError && <RefusalList list={refs.data.refusals} limited={refs.data.limited}
          onExport={() => download(`audit-refusals-${q.email || "all"}-${q.from}-${q.to}.csv`, refusalCsv(refs.data.refusals))} />}
        {res.isError && !res.isFetching && <p className="text-bad" role="alert">{res.error.message}</p>}
        {q?.tests && prs.isError && !prs.isFetching && <p className="text-bad" role="alert">{prs.error.message}</p>}
        {q?.tests && prs.data && !prs.isError && <TestPressList list={prs.data.tests} limited={prs.data.limited}
          onExport={() => download(`audit-test-presses-${q.email || "all"}-${q.from}-${q.to}.csv`, pressCsv(prs.data.tests))} />}
        {q && !q.approvals && !q.refusals && !q.tests && res.data && !res.isError && (
          <>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-small text-muted">
              <span data-testid="audit-count">
                {q.invalidKey ? `${all.length} requests with an invalid key${res.data.limited ? " — showing the newest 1,000; narrow the period" : ""}.`
                  : <>{total == null ? `${num(all.length)}${more ? "+" : ""} ${all.length === 1 && !more ? "call" : "calls"} (the total is not known)` : `${num(total)} ${total === 1 ? "call" : "calls"}`}{all.length > 0 && (more || page > 1) ? `, showing ${num((page - 1) * pageSize + 1)}–${num((page - 1) * pageSize + all.length)}` : ""}.</>}
              </span>
              {calls && (hasInjection || onlyInjection) && <label className="inline-flex items-center gap-1.5"><input id="audit-injection" type="checkbox" checked={onlyInjection} onChange={(e) => setOnlyInjection(e.target.checked)} />
                Only results with an injection finding</label>}
              {calls && <label className="inline-flex items-center gap-1.5"><input id="audit-protocol" type="checkbox" checked={protocol} onChange={(e) => go(q, 1, e.target.checked)} />
                Show protocol messages</label>}
              <Button variant="outline" className="ml-auto w-auto" disabled={all.length === 0 || !!exporting && exporting === "Exporting…"} onClick={exportCsv}>Export CSV</Button>
            </div>
            {exporting && exporting !== "Exporting…" && <p className="text-small text-muted" role="status" data-testid="export-note">{exporting}</p>}
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-body">
                <thead><tr className="border-b border-line"><th className={th}>Time (UTC)</th><th className={th}>Person</th><th className={th}>What</th><th className={th}>{q.invalidKey ? "Client" : "Server / model"}</th><th className={th}>Outcome</th><th className={th}>Tokens</th></tr></thead>
                <tbody>
                  {shown.map((c, i) => (
                    <tr key={callKey(c) + i} {...ql.rowProps(callKey(c))} {...(shown.findIndex((x) => callKey(x) === callKey(c)) < i ? { tabIndex: -1 } : {})} className={ql.rowClass(callKey(c))} data-testid="audit-row">
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-small">{utc(c.time)}</td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-small" data-testid="audit-person">{c.person ? <PersonLink email={c.email} person={c.person}>{c.person}</PersonLink> : <span className="text-muted">—</span>}</td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono">{what(c)}{c.identity === "service account" && (
                        <span data-testid="sa-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title={`Called with the service account key ${c.keyId ?? ""}`}>service account</span>)}
                        {c.agent && <span data-testid="agent-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted"
                          title={`Called with a key of the agent ${c.agent} (${c.agentMode === "itself" ? "itself mode" : "person mode"})`}>agent</span>}
                        {c.consoleTest && <span data-testid="console-test-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title="Made by a test button in the console">console test</span>}
                        {c.ingress === "public" && <span data-testid="ingress-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title="The call came in through the public entrance">public</span>}
                        {c.injection && <span data-testid="injection-tag" className={`ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small ${injectionTag[c.injection.action].tone}`} title={injectionTag[c.injection.action].help}>{injectionTag[c.injection.action].text}</span>}
                        {c.withheld && <span data-testid="withheld-tag" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-warn" title={withheldText[c.withheld.reason] ?? c.withheld.reason}>withheld</span>}
                        {c.masking && <span data-testid="masking-tag" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title={`The guard masked personal data in ${c.masking.count} ${c.masking.count === 1 ? "place" : "places"} of the result`}>masked</span>}
                        {c.compression && <span data-testid="compression-tag" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title={modeHelp[c.compression.mode]}>{c.compression.mode === "shorten" ? "shortened" : "compressed"}</span>}</td>
                      <td className="max-w-64 truncate px-3 py-2 font-mono text-small" title={target(c)}>{target(c)}</td>
                      <td className="whitespace-nowrap px-3 py-2"><OutcomeCell c={c} /></td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-small tabular-nums">{c.countsUnknown ? "tokens not known" : c.inputTokens || c.outputTokens ? `${c.inputTokens} in / ${c.outputTokens} out` : ""}</td>
                    </tr>
                  ))}
                  {shown.length === 0 && <tr><td colSpan={6} className="px-3 py-6 text-muted">{q.invalidKey ? "No requests with an invalid key in this period." : `No calls${describe(q, keyList) ? " " + describe(q, keyList) : ""} in this period.`}</td></tr>}
                </tbody>
              </table>
            </div>
            {calls && (more || page > 1) && (
              <nav className="flex items-center gap-3" aria-label="Pages of calls">
                <Button variant="outline" className="w-auto" disabled={page <= 1 || res.isFetching} onClick={() => go(q, page - 1, protocol)}>Previous</Button>
                <span className="text-small text-muted" data-testid="audit-page">{total == null ? `Page ${page}` : `Page ${page} of ${num(lastPage)}`}</span>
                <Button variant="outline" className="w-auto" disabled={!more || page >= maxPage || res.isFetching} onClick={() => go(q, page + 1, protocol)}>Next</Button>
              </nav>)}
            {all.some((c) => c.method === "tools/call") && <p className="text-small text-muted">The injection guard is a tripwire: a result without an "injection" tag may still hold wording the rules do not know. Records name the rules and never hold the text of a result.</p>}
            {shown.some((c) => c.method === "tools/call") && <p className="text-small text-muted">A tool call without a "shortened" or "compressed" tag has no compression record. Records are best effort: if the server compresses results, check <code>ambit_guard_record_dropped_total</code>. Ambit never stores the content of a result.</p>}
          </>
        )}
      </section>
      </SideLayout>
    </Shell>
  );
}

// The times of the searched period in which audit records can be missing, above whatever the search shows.
function Gaps({ from, to }: { from: string; to: string }) {
  const r = useQuery({ queryKey: ["audit-gaps", from, to], retry: false, queryFn: () => get<{ gaps?: AuditGap[] }>(`/api/audit/gaps?${new URLSearchParams({ from, to })}`) });
  if (r.isError) return <p className="text-bad" role="alert">Ambit could not check this period for times with missing records: {r.error.message}</p>;
  return <Problems items={gapLines(r.data?.gaps ?? [])} />;
}

// MCP app requests, decisions and refused attempts (the console's records in otel_logs).
function AppEvents({ events, limited, onExport }: { events: AppEvent[]; limited: boolean; onExport: () => void }) {
  return <>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-small text-muted">
      <span>{events.length} events: {events.filter((e) => e.action.endsWith("-refused")).length} refused attempts{limited && " — showing the newest 1,000; narrow the period"}.</span>
      <Button variant="outline" className="ml-auto w-auto" disabled={events.length === 0} onClick={onExport}>Export CSV</Button>
    </div>
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-body" data-testid="app-events">
        <thead><tr className="border-b border-line"><th className={th}>Time (UTC)</th><th className={th}>Action</th><th className={th}>By</th><th className={th}>Server</th><th className={th}>Requested by</th><th className={th}>Image, URL or tools</th><th className={th}>Comment or reason</th></tr></thead>
        <tbody>
          {events.map((e, i) => (
            <tr key={i} className="border-b border-line-soft align-top">
              <td className="whitespace-nowrap px-3 py-2 font-mono text-small">{utc(e.time)}</td>
              <td className="px-3 py-2">{e.action.endsWith("-refused") ? <Status ready="False" text={actionLabel[e.action] ?? e.action} /> : (actionLabel[e.action] ?? e.action)}
                {e.pullRequest && <a className="block text-small text-accent underline" href={e.pullRequest} target="_blank" rel="noreferrer">pull request</a>}</td>
              <td className="px-3 py-2 font-mono text-small">{e.actor ? <PersonLink email={e.actor} /> : e.action === "removed" ? <span className="text-muted">not known</span> : ""}{e.role && <span className="block text-muted">{e.role}</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{e.server}{e.request && <span className="block text-muted">{e.request}</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{e.requestedBy && <PersonLink email={e.requestedBy} />}</td>
              <td className="break-all px-3 py-2 font-mono text-small">{appWhat(e)}</td>
              <td className="px-3 py-2 text-small">{e.reason || e.comment}</td>
            </tr>
          ))}
          {events.length === 0 && <tr><td colSpan={7} className="px-3 py-6 text-muted">No MCP app requests or decisions in this period.</td></tr>}
        </tbody>
      </table>
    </div>
  </>;
}

// Refused sign-ins, console requests, device sign-ins and key creations (#566). A refusal is not a call: it has a reason and a person, not a model or a tool.
function RefusalList({ list, limited, onExport }: { list: Refusal[]; limited: boolean; onExport: () => void }) {
  return <>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-small text-muted">
      <span data-testid="refusal-count">{list.length} refusals{limited && " — showing the newest 1,000; narrow the period"}. A row that says "+N more" stands for N more of the same refusal that came too fast to be written.</span>
      <Button variant="outline" className="ml-auto w-auto" disabled={list.length === 0} onClick={onExport}>Export CSV</Button>
    </div>
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-body" data-testid="refusals">
        <thead><tr className="border-b border-line"><th className={th}>Time (UTC)</th><th className={th}>What was refused</th><th className={th}>Reason</th><th className={th}>Person</th><th className={th}>Where</th></tr></thead>
        <tbody>
          {list.map((r, i) => (
            <tr key={i} className="border-b border-line-soft align-top">
              <td className="whitespace-nowrap px-3 py-2 font-mono text-small">{utc(r.time)}</td>
              <td className="px-3 py-2"><Status ready="False" text={areaLabel[r.area] ?? r.area} />{r.status > 0 && <span className="block font-mono text-small text-muted">HTTP {r.status}</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{r.reason}{r.suppressed > 0 && <span className="block text-muted">+{r.suppressed} more</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{r.actor ? <PersonLink email={r.actor} /> : <span className="text-muted">not known</span>}{r.role && <span className="block text-muted">{r.role}</span>}</td>
              <td className="break-all px-3 py-2 font-mono text-small">{refusalWhat(r)}</td>
            </tr>
          ))}
          {list.length === 0 && <tr><td colSpan={5} className="px-3 py-6 text-muted">No refused sign-ins or console requests in this period.</td></tr>}
        </tbody>
      </table>
    </div>
  </>;
}

// Presses of the test buttons of the server and model pages (#577), the ones the console refused before it made a key too.
function TestPressList({ list, limited, onExport }: { list: TestPress[]; limited: boolean; onExport: () => void }) {
  return <>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-small text-muted">
      <span data-testid="test-press-count">{list.length} presses{limited && " — showing the newest 1,000; narrow the period"}. A row that says "+N more" stands for N more refused presses that came too fast to be written.</span>
      <Button variant="outline" className="ml-auto w-auto" disabled={list.length === 0} onClick={onExport}>Export CSV</Button>
    </div>
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-body" data-testid="test-presses">
        <thead><tr className="border-b border-line"><th className={th}>Time (UTC)</th><th className={th}>What was pressed</th><th className={th}>Outcome</th><th className={th}>Person</th><th className={th}>Test key</th></tr></thead>
        <tbody>
          {list.map((p, i) => (
            <tr key={i} className="border-b border-line-soft align-top">
              <td className="whitespace-nowrap px-3 py-2 font-mono text-small">{utc(p.time)}</td>
              <td className="break-all px-3 py-2 font-mono text-small">{pressWhat(p)}</td>
              <td className="px-3 py-2 font-mono text-small">{p.outcome}{p.reason && <span className="block text-muted">{p.reason}</span>}{p.suppressed > 0 && <span className="block text-muted">+{p.suppressed} more</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{p.actor || <span className="text-muted">not known</span>}{p.role && <span className="block text-muted">{p.role}</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{p.keyId ? <>{p.keyId}<span className="block text-muted">{p.keyDeleted === "true" ? "deleted" : "not deleted"}</span></> : <span className="text-muted">none made</span>}</td>
            </tr>
          ))}
          {list.length === 0 && <tr><td colSpan={5} className="px-3 py-6 text-muted">No test presses in this period.</td></tr>}
        </tbody>
      </table>
    </div>
  </>;
}

const num = (n: number) => n.toLocaleString("en-US");

// While audit-only is on, and for 30 days after the last audit-mode record: how many requests the rules in force
// when each was served would have refused. Every mark was computed at request time by the gateway.
function WouldRefuseSummary() {
  const cfg = useConfig().data;
  const [current, setCurrent] = useState(false);
  const now = new Date();
  const from = new Date(now.getTime() - 7 * 864e5), to = new Date(now.getTime() + 60e3);
  const q = useQuery({
    queryKey: ["would-refuse", current, cfg?.rulesVersion], retry: false, refetchInterval: 60_000,
    queryFn: () => get<WouldRefuse>(`/api/audit/would-refuse?${new URLSearchParams({ from: from.toISOString(), to: to.toISOString(), rules: current ? "current" : "all" })}`),
  });
  const on = cfg?.accessMode === "audit";
  const s = q.data;
  const recent = !!s?.newest && now.getTime() - new Date(s.newest).getTime() < 30 * 864e5;
  if (q.isError) return on ? <p className="text-bad" role="alert">{q.error.message}</p> : null;
  if (!s || !(on || recent)) return null;
  const check = switchCheck(s, cfg?.rulesSince, now);
  return (
    <div className="space-y-2 rounded-md border border-line p-4" data-testid="would-refuse-summary">
      <p><strong data-testid="would-refuse-headline">Requests from {utcMinute(s.from)} to {utcMinute(s.to)} (UTC): {num(s.requests)} requests from {num(s.people)} people would have been refused.</strong>{" "}
        <span data-testid="would-refuse-newest">{s.newest ? `Newest record: ${utcMinute(s.newest)}.` : "No audit-mode record in this period."}</span>{" "}
        Each mark was computed when the request was served, with the rules in force at that time.</p>
      <label className="inline-flex items-center gap-1.5"><input id="would-refuse-current" type="checkbox" checked={current} onChange={(e) => setCurrent(e.target.checked)} />
        Only since the current rules{cfg?.rulesVersion ? ` (version ${cfg.rulesVersion}${cfg.rulesSince ? `, since ${utcMinute(cfg.rulesSince)}` : ""})` : ""}</label>
      {check && <p data-testid="switch-check">{check}</p>}
      {on && isStale(s.newest, now) && <p className="text-warn" role="alert" data-testid="stale-warning">
        No record in the last hour. If people used Ambit in that time, check the audit pipeline: <code className="font-mono">ambit check --production --deep</code>.</p>}
      {s.groups.filter((g) => g.outcome === "would-refuse").length > 0 && (
        <table className="w-full border-collapse text-body">
          <thead><tr className="border-b border-line"><th className={th}>Group</th><th className={th}>Model or tool</th><th className={th}>Requests</th><th className={th}>People</th></tr></thead>
          <tbody>
            {s.groups.filter((g) => g.outcome === "would-refuse").map((g) => (
              <tr key={g.group + g.target} className="border-b border-line-soft">
                <td className="px-3 py-2">{g.group}</td><td className="px-3 py-2 font-mono text-small">{g.target}</td>
                <td className="px-3 py-2 tabular-nums">{num(g.requests)}</td><td className="px-3 py-2 tabular-nums">{num(g.people)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {s.limited && <p className="text-small text-muted">Showing the first 10,000 rows.</p>}
      <p className="text-small text-muted">A person in two groups counts in both.</p>
      <p className={s.markMissing > 0 ? "text-warn" : "text-muted"} data-testid="mark-missing-line">
        Call records with a missing or failed mark: {num(s.markMissing)} (not counted above).
        {s.markMissing > 0 && " A rule expression failed, or the audit fields were not active yet; run `ambit check --production` and report the rule."}</p>
      <p className="text-muted" data-testid="refused-line">Refused for real (sign-in, budget, unpriced model): {num(s.refused)}</p>
    </div>
  );
}

function nextDay(d: string) { const t = new Date(d + "T00:00:00Z"); t.setUTCDate(t.getUTCDate() + 1); return t.toISOString().slice(0, 10); }
