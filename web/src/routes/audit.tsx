import { useEffect, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Button } from "@/components/ui/button";
import { Shell, Status } from "@/components/shell";
import { useConfig } from "@/api";
import { csvRow } from "@/lib/csv";
import { knownPlatforms, platformText } from "@/lib/agents";
import { guardLabel, isStale, outcomeLabel, switchCheck, utcMinute, type Outcome, type WouldRefuse } from "@/lib/audit-mode";

type Call = { time: string; email: string; route: string; method: string; server: string; tool: string; model: string; status: string; error: string; inputTokens: number; outputTokens: number; router: string; label: string; labelReason: string;
  // Audit-only mode: the verdict written when the request was served, the rules it was judged by, and its class.
  accessMode?: string; mark?: string; rulesVersion?: string; outcome?: Outcome;
  // The request path (/v1/models is a model list), and for a request with an invalid key the address it came from.
  path?: string; identity?: string; clientAddress?: string; keyId?: string;
  // What the prompt guard did: reject, audit (would refuse), mask, allow, or empty.
  promptGuard?: string;
  // What the guard did to the tool result (#203); absent when it did not compress it or its record did not arrive.
  compression?: Compression;
  // What the injection guard found in the tool result (protection.injectionGuard): the strongest action and the rule names; never the text.
  injection?: Injection;
  // The agent whose key or token made the call (docs/agents.md, experimental). The platform is what the owner declared, never a proof.
  agent?: string; agentMode?: "person" | "itself"; agentOwnerAtIssue?: string; agentOwnerNow?: string; platformDeclared?: string;
  grantId?: string; tokenIssuer?: string; ingress?: "private" | "public";
  // The call's ID (ambit.call_id), absent before 0.5.0: the call panel and links name a call by it.
  callId?: string };
type Injection = { action: "found" | "masked" | "rejected"; mode: string; rules: string[] };
type Compression = { mode: string; bytesIn: number; bytesOut: number; match: string;
  parts: { part: number; type: string; bytesIn: number; bytesOut: number; omitted: number }[] };
const injectionTag: Record<Injection["action"], { text: string; help: string; tone: string }> = {
  found: { text: "injection found", help: "Prompt-injection text was found in the result (audit mode: the result was not changed)", tone: "text-warn" },
  masked: { text: "injection masked", help: "Prompt-injection text was replaced or removed before the client got the result", tone: "text-warn" },
  rejected: { text: "injection refused", help: "The result was withheld because it held prompt-injection text", tone: "text-bad" },
};
const kb = (n: number) => n < 1024 ? `${n} bytes` : `${(n / 1024).toFixed(1)} KB`;
const modeHelp: Record<string, string> = { shorten: "shorten: parts were left out", lossless: "lossless: same information, fewer bytes" };
// "Result shortened: 37.2 KB → 9.8 KB (shorten, logs, 14 parts left out)", one line per compressed text.
const compressionLines = (z: Compression) => z.parts.map((p) => `${z.parts.length > 1 ? `Text ${p.part + 1}: r` : "R"}esult ${z.mode === "shorten" ? "shortened" : "compressed"}: ${kb(p.bytesIn)} → ${kb(p.bytesOut)} (${z.mode}, ${p.type}${z.mode === "shorten" ? `, ${p.omitted} ${p.omitted === 1 ? "part" : "parts"} left out` : ""})`);
// A routed call shows the router and the model that answered, e.g. "auto → mock/echo (coding)".
const target = (c: Call) => c.identity === "invalid key" ? `from ${c.clientAddress || "an unknown address"}` : c.router ? `${c.router} → ${c.model}${c.label || c.labelReason ? ` (${c.label || c.labelReason})` : ""}` : (c.server || c.model);
// "Agent grok-bot-x7k2pq (person mode), declared platform Grok Bot, owner at issue a@b; owner now c@d" (the owner now only when it differs).
// The platform is what the owner declared; Ambit does not check it.
const agentLine = (c: Call) => [`${c.agent} (${c.agentMode === "itself" ? "itself mode" : "person mode"})`,
  c.platformDeclared ? `declared platform: ${platformText(c.platformDeclared)}` : "",
  c.agentOwnerAtIssue ? `owner at issue: ${c.agentOwnerAtIssue}` : "",
  c.agentOwnerNow && c.agentOwnerNow !== c.agentOwnerAtIssue ? `owner now: ${c.agentOwnerNow}` : ""].filter(Boolean).join(" · ");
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
type Usage = { day: string; group: string; requests: number; inputTokens: number; outputTokens: number; cost?: number; unpricedModels?: string[] };

async function get<T>(url: string): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin" });
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `${url} returned ${r.status}`);
  return r.json();
}
const field = "w-full min-w-0 rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";
const th = "px-3 py-2 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const today = () => new Date().toISOString().slice(0, 10);
// A refusal by policy: no or bad token, a rule or offboarding said no, over budget, or a tool the
// person may not use (logged as "authorization denied for tool" since agentgateway v1.7.0, "Unknown tool" before)
// or that changed since it was approved.
// A 429 is a refusal only when the gateway's budget said so ("rate limit exceeded"); without that
// reason it came from the model provider (its own limit), which is a failure, not a policy decision.
const refused = (c: Call) => ["401", "403"].includes(c.status) || (c.status === "429" && /rate limit/i.test(c.error))
  || /Unknown tool|authorization denied for tool|changed since it was approved/.test(c.error);
const failed = (c: Call) => !refused(c) && (c.error !== "" || Number(c.status) >= 400);
const utc = (t: string) => new Date(t).toISOString().replace("T", " ").slice(0, 19);
const what = (c: Call) => c.method ? `${c.method}${c.tool ? ` · ${c.tool}` : ""}` : c.path === "/v1/models" ? "Model list"
  : c.identity === "invalid key" ? c.path || c.route : c.model || /llm$/.test(c.route) ? "LLM request" : c.route;
// In audit-only mode the server classifies a record (outcome); the page's own reading applies to every other record.
const outcome = (c: Call) => {
  const o = guardLabel(c.promptGuard, c.status) ?? outcomeLabel(c.outcome, c.status);
  if (o) return o.text.replace(/ \(\d+\)$/, "");
  return refused(c) ? "Refused by policy" : failed(c) ? "Failed" : "OK";
};

function csv(calls: Call[]) {
  // The compression columns are at the end, so existing spreadsheets keep their positions (#203).
  const rows = calls.map((c) => csvRow([utc(c.time), c.email || "no person", what(c), target(c), outcome(c), c.status, c.error, c.inputTokens, c.outputTokens, c.mark ?? "", c.rulesVersion ?? "",
    c.compression?.bytesIn ?? "", c.compression?.bytesOut ?? "", c.compression?.parts.map((p) => `${c.compression!.mode} ${p.type} ${p.omitted}`).join("; ") ?? "",
    c.injection ? `${c.injection.action}: ${c.injection.rules.join("; ")}` : "",
    c.agent ?? "", c.agentMode ?? "", c.agentOwnerAtIssue ?? "", c.agentOwnerNow ?? "", c.platformDeclared ?? "", c.grantId ?? "", c.tokenIssuer ?? "", c.ingress ?? "", c.callId ?? ""]));
  return ["time_utc,email,what,server_or_model,outcome,status,reason,input_tokens,output_tokens,mark,rules_version,result_bytes_in,result_bytes_out,compression,injection,agent,agent_mode,agent_owner_at_issue,agent_owner_now,platform_declared,grant_id,token_issuer,ingress,call_id", ...rows].join("\n") + "\n";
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
const searchKeys = ["email", "agent", "platform", "ingress", "model", "server", "tool", "outcome", "key", "identity", "from", "to", "page", "mode", "protocol"] as const;
export type AuditSearch = Partial<Record<(typeof searchKeys)[number], string>>;
export const auditSearch = (s: Record<string, unknown>): AuditSearch => Object.fromEntries(searchKeys.map((k) => [k, typeof s[k] === "string" ? s[k] : undefined])) as AuditSearch;

type Form = { invalidKey: boolean; approvals: boolean; email: string; agent: string; platform: string; ingress: string; model: string; server: string; tool: string;
  outcome: string; key: string; identity: string; from: string; to: string };
const pageSize = 100;
const maxPage = 10_001; // the API's offset ends at 1,000,000
const exportMax = 10_000;
const okName = (v?: string) => (v && /^[a-z0-9._-]{1,64}$/.test(v) ? v : undefined); // the console's rule; a bad link value is ignored
const okKey = (v?: string) => (v && /^[a-z2-7]{12}$/.test(v) ? v : undefined); // a key ID; anything else (a key included) is dropped
const oneOf = (v: string | undefined, list: string[]) => (v && list.includes(v) ? v : "");
const outcomes: [string, string][] = [["allowed", "OK"], ["refused", "Refused by policy"], ["failed", "Failed"]];
const identities: [string, string][] = [["service-account", "Service accounts"], ["key", "Personal and agent keys"], ["jwt", "Sign-in tokens"]];
const yesterday = () => new Date(Date.now() - 864e5).toISOString().slice(0, 10);
const blank = (): Form => ({ invalidKey: false, approvals: false, email: "", agent: "", platform: "", ingress: "", model: "", server: "", tool: "", outcome: "", key: "", identity: "", from: yesterday(), to: today() });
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
  return { badKey: (g.key !== undefined && !okKey(g.key)) || [g.email, g.model, g.server, g.tool, g.agent, g.platform].some(keyShaped),
    page: Math.min(maxPage, Math.max(1, Math.floor(Number(g.page)) || 1)), protocol: g.protocol === "true", form: {
    invalidKey: g.mode === "invalid", approvals: g.mode === "approvals", email: keyShaped(g.email) ? "" : g.email ?? "", agent: okName(g.agent) ?? "", platform: okName(g.platform) ?? "",
    ingress: oneOf(g.ingress, ["private", "public"]), model: noText(g.model), server: noText(g.server), tool: noText(g.tool),
    outcome: oneOf(g.outcome, [...outcomes.map(([v]) => v), "would-refuse"]), key: okKey(g.key) ?? "", identity: oneOf(g.identity, identities.map(([v]) => v)),
    from: date(g.from, d.from), to: date(g.to, d.to) } };
}
// The address of a search: only what the search uses, so a link carries no stale fields.
function toAddress(f: Form, page: number, protocol: boolean): AuditSearch {
  const a: AuditSearch = { from: f.from, to: f.to };
  if (f.invalidKey) return { ...a, mode: "invalid" };
  if (f.approvals) return { ...a, mode: "approvals", email: f.email.trim() || undefined };
  for (const k of ["email", "agent", "platform", "ingress", "model", "server", "tool", "outcome", "key", "identity"] as const) a[k] = f[k].trim() || undefined;
  if (protocol) a.protocol = "true";
  if (page > 1) a.page = String(page);
  return a;
}
// The request for one page of a search. Protocol messages (tools/list, initialize) are left out unless asked for.
const callsParams = (q: Form, offset: number, limit: number, protocol: boolean, until?: string) => new URLSearchParams({
  ...(q.invalidKey ? { invalidKey: "true" } : {
    ...(q.email && { email: q.email }), ...(q.agent && { agent: q.agent }), ...(q.platform && { platform_declared: q.platform }), ...(q.ingress && { ingress: q.ingress }),
    ...(q.model && { model: q.model }), ...(q.server && { server: q.server }), ...(q.tool && { tool: q.tool }), ...(q.outcome && { outcome: q.outcome }),
    ...(q.key && { key: q.key }), ...(q.identity && { identity: q.identity }), ...(!protocol && { protocol: "false" }), limit: String(limit), offset: String(offset) }),
  from: q.from, to: until ?? nextDay(q.to) });
type KeyChoice = { id: string; name: string; prefix: string; owner?: string };
// A key is picked by its name. Its owner and prefix are added only to tell apart keys with the same name.
const keyText = (k: KeyChoice, all: KeyChoice[]) => `${k.name || k.prefix}${all.filter((o) => o.name === k.name).length > 1 ? ` (${[k.owner, k.prefix].filter(Boolean).join(", ")})` : ""}`;

// "by a@b, of the agent x, with the model m, ..." for the empty answer.
const describe = (q: Form, keys: KeyChoice[]) => [q.email && `by ${q.email}`, q.agent && `of the agent ${q.agent}`, q.platform && `with the declared platform ${q.platform}`,
  q.model && `of the model ${q.model}`, q.server && `to the server ${q.server}`, q.tool && `of the tool ${q.tool}`, q.key && `made with the key ${keys.find((k) => k.id === q.key)?.name ?? q.key}`,
  q.identity && `from ${identities.find(([v]) => v === q.identity)?.[1].toLowerCase()}`, q.outcome && `with the outcome ${q.outcome === "would-refuse" ? "would be refused" : outcomes.find(([v]) => v === q.outcome)?.[1]}`,
  q.ingress && `through the ${q.ingress} entrance`].filter(Boolean).join(", ");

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
  const addrKey = JSON.stringify(given);
  useEffect(() => { setForm(fromAddress(JSON.parse(addrKey))?.form ?? blank()); }, [addrKey]); // Back and Forward change the form too
  const [droppedKey, setDroppedKey] = useState(false);
  const [onlyInjection, setOnlyInjection] = useState(false);
  const [exporting, setExporting] = useState("");
  const audit = useConfig().data?.accessMode === "audit";
  const keys = useQuery({ queryKey: ["audit-keys"], enabled: !form.invalidKey && !form.approvals, retry: false, staleTime: 60_000,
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
    queryKey: ["audit", q, page, protocol], enabled: !!q && !q.approvals, retry: false, placeholderData: keepPreviousData,
    queryFn: () => get<{ calls: Call[]; limited: boolean; total?: number | null }>(`/api/audit?${callsParams(q!, (page - 1) * pageSize, pageSize, protocol)}`),
  });
  const apps = useQuery({
    queryKey: ["audit-approvals", q], enabled: !!q?.approvals, retry: false,
    queryFn: () => get<{ events: AppEvent[]; limited: boolean }>(`/api/audit?${new URLSearchParams({ approvals: "true", email: q!.email, from: q!.from, to: nextDay(q!.to) })}`),
  });
  const all = res.data?.calls ?? [];
  const total = res.data?.total; // null when the count failed: the calls are right, the total is not known
  const more = !!res.data?.limited;
  const hasInjection = all.some((c) => c.injection);
  const hasVerdicts = all.some((c) => c.outcome === "would-refuse" || c.outcome === "other-model" || c.outcome === "mark-missing");
  const shown = all.filter((c) => !onlyInjection || q?.invalidKey || c.injection); // the injection findings are read after the page is chosen: this page only
  const go = (f: Form, p: number, proto: boolean) => navigate({ search: toAddress(f, p, proto) });
  const search = (e: React.FormEvent) => {
    e.preventDefault();
    setDroppedKey(false);
    // The same search again must ask again (after an error, or for new calls), not reuse the answer.
    if (JSON.stringify(toAddress(form, 1, protocol)) === JSON.stringify(toAddress(q ?? blank(), page, protocol)) && q) (q.approvals ? apps : res).refetch(); else go(form, 1, protocol);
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
      <section className="space-y-4 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Audit</h1>
          <p className="text-muted">Every call made through the gateway, including the ones it refused, and every request for an MCP app and its decision. Search with no filter lists all calls of the period, newest first. Kept for a year. Dates and times are UTC.</p>
        </div>
        <form className="grid grid-cols-[repeat(auto-fill,minmax(12rem,1fr))] items-end gap-2" onSubmit={search}>
          <label><span className="mb-1 block text-muted">Search</span>
            <select id="audit-mode" className={field} value={form.approvals ? "approvals" : form.invalidKey ? "invalid" : "email"} onChange={(e) => setForm({ ...form, invalidKey: e.target.value === "invalid", approvals: e.target.value === "approvals" })}>
              <option value="email">Calls</option><option value="invalid">Requests with an invalid key</option><option value="approvals">MCP app requests and approvals</option>
            </select></label>
          {!form.invalidKey && <label><span className="mb-1 block text-muted">Email (optional)</span><input id="audit-email" className={field} value={form.email} onChange={set("email")} placeholder="user01@acme.com" /></label>}
          {!form.invalidKey && !form.approvals && <>
            <label><span className="mb-1 block text-muted">Model (optional)</span><input id="audit-model" className={field} maxLength={200} value={form.model} onChange={set("model")} placeholder="mock/echo" /></label>
            <label><span className="mb-1 block text-muted">MCP server (optional)</span><input id="audit-server" className={field} maxLength={200} value={form.server} onChange={set("server")} placeholder="github" /></label>
            <label><span className="mb-1 block text-muted">Tool (optional)</span><input id="audit-tool" className={field} maxLength={200} value={form.tool} onChange={set("tool")} placeholder="create_issue" /></label>
            <label><span className="mb-1 block text-muted">Outcome</span><select id="audit-outcome" className={field} value={form.outcome} onChange={set("outcome")}>
              <option value="">Any</option>{outcomes.map(([v, t]) => <option key={v} value={v}>{t}</option>)}
              {(audit || hasVerdicts || form.outcome === "would-refuse") && <option value="would-refuse">Would be refused (audit-only mode)</option>}</select></label>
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
          <Button type="submit" className="w-auto" disabled={res.isFetching || apps.isFetching}>{res.isFetching || apps.isFetching ? "Searching…" : "Search"}</Button>
        </form>
        {droppedKey && <p className="text-bad" role="alert" data-testid="bad-key">Something that looks like a key was removed and not sent: a key in a link or a search box would leak. Pick a key by its name from the Key list.</p>}
        <WouldRefuseSummary />
        {q?.approvals && apps.isError && !apps.isFetching && <p className="text-bad" role="alert">{apps.error.message}</p>}
        {q?.approvals && apps.data && !apps.isError && <AppEvents events={apps.data.events} limited={apps.data.limited}
          onExport={() => download(`audit-app-approvals-${q.email || "all"}-${q.from}-${q.to}.csv`, appCsv(apps.data.events))} />}
        {res.isError && !res.isFetching && <p className="text-bad" role="alert">{res.error.message}</p>}
        {q && !q.approvals && res.data && !res.isError && (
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
                <thead><tr className="border-b border-line"><th className={th}>Time (UTC)</th><th className={th}>What</th><th className={th}>{q.invalidKey ? "Client" : "Server / model"}</th><th className={th}>Outcome</th><th className={th}>Tokens</th></tr></thead>
                <tbody>
                  {shown.map((c, i) => (
                    <tr key={c.callId || i} className="border-b border-line-soft align-top">
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-small">{utc(c.time)}</td>
                      <td className="px-3 py-2 font-mono">{what(c)}{c.identity === "service account" && (
                        <span data-testid="sa-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title={`Called with the service account key ${c.keyId ?? ""}`}>service account</span>)}
                        {c.agent && <span data-testid="agent-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted"
                          title={`Called with a key of the agent ${c.agent} (${c.agentMode === "itself" ? "itself mode" : "person mode"})`}>agent</span>}
                        {c.ingress === "public" && <span data-testid="ingress-badge" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title="The call came in through the public entrance">public</span>}
                        {c.agent && <span data-testid="agent-detail" className="block font-sans text-small text-muted">{agentLine(c)}</span>}
                        {c.injection && <>
                          <span data-testid="injection-tag" className={`ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small ${injectionTag[c.injection.action].tone}`} title={injectionTag[c.injection.action].help}>{injectionTag[c.injection.action].text}</span>
                          <span data-testid="injection-rules" className="block font-sans text-small text-muted">Rules: {c.injection.rules.join(", ")}</span>
                        </>}
                        {c.compression && <>
                          <span data-testid="compression-tag" className="ml-1.5 whitespace-nowrap rounded border border-line px-1 font-sans text-small text-muted" title={modeHelp[c.compression.mode]}>{c.compression.mode === "shorten" ? "shortened" : "compressed"}</span>
                          {compressionLines(c.compression).map((l, j) => <span key={j} className="block font-sans text-small text-muted">{l}</span>)}
                        </>}</td>
                      <td className="px-3 py-2 font-mono text-small">{target(c)}</td>
                      <td className="px-3 py-2"><OutcomeCell c={c} />
                        {c.error && <span className="block text-small text-muted">{c.error}</span>}</td>
                      <td className="px-3 py-2 font-mono text-small tabular-nums">{c.inputTokens || c.outputTokens ? `${c.inputTokens} in / ${c.outputTokens} out` : ""}</td>
                    </tr>
                  ))}
                  {shown.length === 0 && <tr><td colSpan={5} className="px-3 py-6 text-muted">{q.invalidKey ? "No requests with an invalid key in this period." : `No calls${describe(q, keyList) ? " " + describe(q, keyList) : ""} in this period.`}</td></tr>}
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
    </Shell>
  );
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
              <td className="px-3 py-2 font-mono text-small">{e.actor || (e.action === "removed" ? <span className="text-muted">not known</span> : "")}{e.role && <span className="block text-muted">{e.role}</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{e.server}{e.request && <span className="block text-muted">{e.request}</span>}</td>
              <td className="px-3 py-2 font-mono text-small">{e.requestedBy}</td>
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

// The Outcome cell. An audit-only verdict (would be refused, mark missing) is shown with the status the person got.
function OutcomeCell({ c }: { c: Call }) {
  const g = guardLabel(c.promptGuard, c.status);
  if (g) return <Status ready={g.tone === "bad" ? "False" : "Unknown"} text={g.text} />;
  const o = outcomeLabel(c.outcome, c.status);
  if (o) return <>
    <Status ready={o.tone === "bad" ? "False" : "Unknown"} text={o.text} />
    {o.note && <span className="block text-small text-muted">{o.note}</span>}
    {c.outcome === "would-refuse" && <span className="block text-small text-muted">Served in audit-only mode; judged when it was served ({c.mark})</span>}
  </>;
  return refused(c) ? <Status ready="False" text={`Refused by policy (${c.status})`} />
    : failed(c) ? <Status ready="Unknown" text={`Failed (${c.status})`} /> : <Status ready="True" text={`OK (${c.status})`} />;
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

// Usage (journey A3): LLM requests (and tokens, once the gateway reports them) per group per day.
export function UsagePage() {
  const res = useQuery({ queryKey: ["usage"], queryFn: () => get<{ usage: Usage[] }>("/api/usage") });
  const usage = res.data?.usage ?? [];
  const tokens = usage.some((u) => u.inputTokens || u.outputTokens);
  const costs = usage.some((u) => u.cost !== undefined);
  const unpriced = [...new Set(usage.flatMap((u) => u.unpricedModels ?? []))];
  // Small amounts keep two significant digits ($0.000048), not a misleading $0.00.
  const usd = (n: number) => n >= 0.01 || n === 0
    ? n.toLocaleString("en-US", { style: "currency", currency: "USD" })
    : n.toLocaleString("en-US", { style: "currency", currency: "USD", maximumSignificantDigits: 2 });
  return (
    <Shell crumb="Evidence / Usage">
      <section className="max-w-4xl space-y-4 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Usage</h1>
          <p className="text-muted">LLM requests, tokens and cost per group per day (UTC), last 30 days. Someone in two groups counts toward both. Cost comes from each model's price.</p>
          {res.data && !tokens && <p className="text-small text-muted">No token usage was recorded in this period.</p>}
          {unpriced.length > 0 && <p className="text-small text-warn">No price set for {unpriced.join(", ")}: their tokens are counted but not in the cost. Set a price on the Model.</p>}
        </div>
        {res.isLoading && <p className="text-muted">Loading…</p>}
        {res.isError && <p className="text-bad" role="alert">{res.error.message}</p>}
        {res.data && (
          <table className="w-full border-collapse text-body">
            <thead><tr className="border-b border-line"><th className={th}>Day</th><th className={th}>Group</th><th className={th}>Requests</th>
              {tokens && <><th className={th}>Input tokens</th><th className={th}>Output tokens</th></>}{costs && <th className={th}>Cost (USD)</th>}</tr></thead>
            <tbody>
              {usage.map((u) => (
                <tr key={u.day + u.group} className="border-b border-line-soft">
                  <td className="px-3 py-2 font-mono">{u.day}</td><td className="px-3 py-2">{u.group}</td>
                  <td className="px-3 py-2 tabular-nums">{u.requests}</td>
                  {tokens && <><td className="px-3 py-2 tabular-nums">{u.inputTokens.toLocaleString()}</td><td className="px-3 py-2 tabular-nums">{u.outputTokens.toLocaleString()}</td></>}
                  {costs && <td className="px-3 py-2 tabular-nums">{u.cost !== undefined ? usd(u.cost) : <span className="text-muted">–</span>}</td>}
                </tr>
              ))}
              {usage.length === 0 && <tr><td colSpan={6} className="px-3 py-6 text-muted">No LLM requests in the last 30 days.</td></tr>}
            </tbody>
          </table>
        )}
      </section>
    </Shell>
  );
}
