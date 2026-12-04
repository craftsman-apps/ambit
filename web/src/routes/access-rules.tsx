import { Fragment, useMemo, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { createColumnHelper, createSortedRowModel, rowSortingFeature, sortFn_text, tableFeatures, useTable } from "@tanstack/react-table";
import { isProposed, sendJSON, useChanges, useConfig, useGroups, useMe, useModels, useRule, useRules, useServers, type PullRequest, type ArgumentRule, type RuleInput, type RuleView, type ServerAccess } from "@/api";
import { GroupField } from "@/components/group-field";
import { PeopleField } from "@/components/people-field";
import { PullRequestNotice } from "@/components/pull-request";
import { Button } from "@/components/ui/button";
import { FieldError, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { ruleProblems } from "@/lib/forms";
import { DetailSkeleton, TitleHeading, useQuickLook } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { cn } from "@/lib/utils";
import { closedWording } from "@/lib/audit-mode";

// TanStack Table v9: features are declared up front; only sorting is used here.
const features = tableFeatures({ rowSortingFeature, sortedRowModel: createSortedRowModel(), sortFns: { text: sortFn_text } });
const col = createColumnHelper<typeof features, RuleView>();
const who = (r: RuleView) => (r.allSignedIn ? "Everyone signed in" : [...r.groups, ...r.users].join(", "));
// "time: get_current_time" or "everything: all tools"; argument limits follow in brackets.
const limitText = (a: ArgumentRule) => split(a).map((x) => x.oneOf ? `${x.name} one of ${x.oneOf.join("/")}` : x.notContains ? `${x.name} without ${x.notContains.join("/")}` : `${x.name} ≤ ${x.max}`).join("; ");
const serverText = (sa: ServerAccess) => `${sa.name}: ${sa.tools?.length ? sa.tools.join(", ") : "all tools"}${sa.arguments?.length ? ` (${sa.arguments.map(limitText).join("; ")})` : ""}`;
const canUse = (r: RuleView) => [...r.models, ...r.servers.map(serverText)].join("; ");
// A client works best with about 40 tools or fewer (journey U5).
const TOOL_BUDGET = 40;

export function AccessRulesPage() {
  const { rule: selected, edit } = useSearch({ from: "/access-rules" });
  const navigate = useNavigate({ from: "/access-rules" });
  const me = useMe();
  const rules = useRules();
  const config = useConfig();
  const words = closedWording(config.data?.accessMode === "audit");
  const gitops = config.data?.mode === "gitops";
  const changes = useChanges(gitops);
  const [filter, setFilter] = useState<"all" | "attention">("all");
  const isAdmin = me.data?.role === "admin";

  const columns = useMemo(() => col.columns([
    col.accessor("name", { header: "Rule", cell: (c) => (
      <><span className="whitespace-nowrap">{c.row.original.displayName || c.getValue()}</span>
        {c.row.original.displayName && c.row.original.displayName !== c.getValue() && <span className="block font-mono text-small text-muted">{c.getValue()}</span>}
        {c.row.original.ready === "False" && <span className="block text-small text-muted">{c.row.original.message}</span>}</>) }),
    col.accessor(who, { id: "who", header: "Who", cell: (c) => c.row.original.allSignedIn ? c.getValue() : <>
      {c.row.original.groups.map((g, i, a) => <Fragment key={g}><span className="whitespace-nowrap">{g}{i < a.length - 1 && ","}</span> </Fragment>)}
      {c.row.original.users.length > 0 && <span className="block text-small">{c.row.original.users.map((u, i, a) =>
        <Fragment key={u}><span className="whitespace-nowrap font-mono">{u}{i < a.length - 1 && ","}</span> </Fragment>)}</span>}</> }),
    col.accessor(canUse, { id: "models", header: "Can use" }),
    col.accessor((r) => (r.gitManaged ? "Git" : r.createdBy ? "Console" : "Cluster"), { id: "source", header: "Source",
      cell: (c) => <span className="font-mono text-small">{c.getValue()}</span> }),
    col.accessor("ready", { header: "Status", cell: (c) => <Status ready={c.getValue()} /> }),
  ]), []);
  const data = useMemo(() => (rules.data ?? []).filter((r) => filter === "all" || r.ready !== "True"), [rules.data, filter]);
  const table = useTable({ features, columns, data }, (state) => state);
  const attention = (rules.data ?? []).filter((r) => r.ready !== "True").length;
  // Rows are reachable with Tab; Enter or Space opens the panel, the arrows and Esc work (issue 479). There is no rule page yet.
  const ql = useQuickLook("rule", table.getRowModel().rows.map((r) => r.original.name), () => "/access-rules", { page: false, drop: ["edit"] });

  return (
    <Shell crumb="Govern / Access rules">
      <SideLayout kind="rules" label="Rule details" open={!!(edit || selected)} onClose={() => { if (edit) navigate({ search: {} }); else ql.close(); }}
        side={edit ? <RuleForm name={edit === "new" ? undefined : edit} repository={config.data?.repository} onDone={(n) => navigate({ search: n ? { rule: n } : {} })} />
          : selected ? <RuleDetailPanel name={selected} isAdmin={isAdmin} gitops={gitops} repository={config.data?.repository}
              onEdit={() => navigate({ search: { edit: selected } })} onDeleted={() => navigate({ search: {} })} />
          : <p className="text-muted">Select a rule to see who it lets in and the policy the gateway enforces.</p>}>
        <section className="min-w-0 p-5">
          <div className="mb-4 flex items-end justify-between gap-3">
            <div>
              <h1 className="text-h1 font-semibold tracking-tight">Access rules</h1>
              <p className="text-muted">{words.rules}</p>
              {gitops && <p className="text-small text-muted">GitOps mode: changes open pull requests in <span className="font-mono">{config.data?.repository}</span>.</p>}
            </div>
            {isAdmin && <Button className="w-auto" onClick={() => navigate({ search: { edit: "new" } })}>New rule</Button>}
          </div>
          <div className="mb-3 flex gap-1.5 text-small">
            {([["all", `All ${rules.data?.length ?? 0}`], ["attention", `Needs attention ${attention}`]] as const).map(([k, label]) => (
              <button key={k} type="button" onClick={() => setFilter(k)} aria-pressed={filter === k}
                className={cn("rounded-md border px-2.5 py-0.5", filter === k ? "border-ink text-ink" : "border-line text-muted")}>{label}</button>
            ))}
          </div>
          {gitops && !!changes.data?.length && (
            <div className="mb-4 rounded-md border border-line p-3" data-testid="pending-changes">
              <p className="mb-1 font-mono text-label uppercase tracking-[.12em] text-muted">Waiting for review in Git</p>
              {changes.data.map((pr) => (
                <p key={pr.number}><a className="text-accent-text underline" href={pr.url} target="_blank" rel="noopener noreferrer">#{pr.number}</a> {pr.title}
                  {pr.author && <span className="text-small text-muted"> · by {pr.author}</span>}</p>
              ))}
            </div>
          )}
          {changes.isError && <p className="mb-3 text-bad">{changes.error.message}</p>}
          {rules.isError && <p className="text-bad">{rules.error.message}</p>}
          <table className="w-full border-collapse">
            <thead>
              {table.getHeaderGroups().map((hg) => (
                <tr key={hg.id} className="border-b border-line">
                  {hg.headers.map((h) => (
                    <th key={h.id} className="px-3 py-2.5 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted">
                      <button type="button" onClick={h.column.getToggleSortingHandler()} className="uppercase tracking-[.1em]">
                        <table.FlexRender header={h} />
                        {{ asc: " ↑", desc: " ↓" }[h.column.getIsSorted() as string] ?? ""}
                      </button>
                    </th>
                  ))}
                </tr>
              ))}
            </thead>
            <tbody>
              {table.getRowModel().rows.map((row) => (
                <tr key={row.id} {...ql.rowProps(row.original.name)} className={ql.rowClass(row.original.name)}>
                  {row.getAllCells().map((c) => <td key={c.id} className="px-3 py-2.5"><table.FlexRender cell={c} /></td>)}
                </tr>
              ))}
              {rules.data?.length === 0 && (
                <tr><td colSpan={5} className="px-3 py-6 text-muted">{words.noRules} {isAdmin && "Create one with New rule."}</td></tr>
              )}
            </tbody>
          </table>
        </section>
      </SideLayout>
    </Shell>
  );
}

function RuleDetailPanel({ name, isAdmin, gitops, repository, onEdit, onDeleted }:
  { name: string; isAdmin: boolean; gitops: boolean; repository?: string; onEdit: () => void; onDeleted: () => void }) {
  const q = useRule(name);
  const qc = useQueryClient();
  const [confirm, setConfirm] = useState(false);
  const [pr, setPR] = useState<PullRequest | null>(null);
  const del = useMutation({
    mutationFn: () => sendJSON("DELETE", `/api/access-rules/${encodeURIComponent(name)}`),
    onSuccess: (res) => { qc.invalidateQueries(); if (isProposed(res)) setPR(res.pullRequest); else onDeleted(); },
  });
  if (q.isPending) return <DetailSkeleton level={2} />;
  if (q.isError) return <p className="text-bad">{q.error.message}</p>;
  const r = q.data;
  return (
    <div className="space-y-5">
      <div>
        <TitleHeading level={2} className="text-h2 font-medium">{r.displayName || r.name}</TitleHeading>
        {r.displayName && <p className="font-mono text-small text-muted">{r.name}</p>}
        <p className="text-small text-muted">AccessRule · {r.gitManaged ? "managed in Git" : r.createdBy ? `created in the console by ${r.createdBy}` : "applied directly to the cluster (for example with kubectl)"}</p>
      </div>
      <dl className="grid grid-cols-[76px_1fr] gap-x-3 gap-y-2">
        <dt className="text-muted">Who</dt><dd>{r.allSignedIn ? "Every signed-in person (not service accounts)" : <>
          {r.groups.length > 0 && <span className="block">Members of <b>{r.groups.join(", ")}</b></span>}
          {r.users.length > 0 && <span className="block">People: <span className="font-mono">{r.users.join(", ")}</span></span>}</>}</dd>
        <dt className="text-muted">Can use</dt>
        <dd>{r.models.join(", ")}{r.servers.map((sa) => <span key={sa.name} className="block">MCP {serverText(sa)}</span>)}</dd>
        <dt className="text-muted">Status</dt><dd><Status ready={r.ready} /><span className="block text-small text-muted">{r.message}</span></dd>
      </dl>
      <div>
        <p className="mb-2 font-mono text-label uppercase tracking-[.12em] text-muted">Policy the gateway enforces</p>
        {r.effective.map((e) => (
          <div key={e.model} className="mb-2">
            <p className="mb-1 text-small text-muted">{e.model} · <span className="font-mono">{e.modelName}</span></p>
            <pre className="whitespace-pre-wrap break-all rounded-md border border-line-soft bg-surface p-3 font-mono text-small leading-relaxed text-accent-text">{e.cel}</pre>
          </div>
        ))}
        {r.effectiveServers.map((e) => (
          <div key={e.server} className="mb-2">
            <p className="mb-1 text-small text-muted">MCP server {e.server}</p>
            <pre className="whitespace-pre-wrap break-all rounded-md border border-line-soft bg-surface p-3 font-mono text-small leading-relaxed text-accent-text">{e.cel}</pre>
          </div>
        ))}
        <p className="text-small text-muted">Merged from every rule that names the model or server.</p>
      </div>
      {pr && <PullRequestNotice pr={pr} repository={repository} onDone={() => { setPR(null); setConfirm(false); }} />}
      {isAdmin && (!r.gitManaged || gitops) && !pr && (
        <div className="flex gap-2">
          <Button variant="outline" className="w-auto" onClick={onEdit}>Edit</Button>
          {confirm
            ? <Button className="w-auto bg-bad! border-bad!" onClick={() => del.mutate()} disabled={del.isPending}>Delete {r.name}</Button>
            : <Button variant="outline" className="w-auto" onClick={() => setConfirm(true)}>Delete</Button>}
        </div>
      )}
      {r.gitManaged && !gitops && <p className="text-small text-muted">Change this rule with a pull request to your configuration repository.</p>}
      {del.isError && <p className="text-bad">{del.error.message}</p>}
    </div>
  );
}

function RuleForm({ name, repository, onDone }: { name?: string; repository?: string; onDone: (name?: string) => void }) {
  const [pr, setPR] = useState<PullRequest | null>(null);
  const models = useModels();
  const servers = useServers();
  const existing = useRule(name);
  const qc = useQueryClient();
  const init = existing.data;
  const [ruleName, setRuleName] = useState("");
  const rules = useRules();
  const taken = useMemo(() => new Set(rules.data?.map((x) => x.name)), [rules.data]);
  const [everyone, setEveryone] = useState<boolean | null>(null);
  const [groups, setGroups] = useState<string[] | null>(null);
  const [users, setUsers] = useState<string[] | null>(null);
  const known = useGroups();
  const [picked, setPicked] = useState<string[] | null>(null);
  const allSignedIn = everyone ?? init?.allSignedIn ?? false;
  const chosenGroups = groups ?? init?.groups ?? [];
  const chosenUsers = users ?? init?.users ?? [];
  const chosen = picked ?? init?.models ?? [];
  const [pickedServers, setPickedServers] = useState<ServerAccess[] | null>(null);
  const chosenServers = pickedServers ?? init?.servers ?? [];
  const setServer = (name: string, sa: ServerAccess | null) =>
    setPickedServers([...chosenServers.filter((x) => x.name !== name), ...(sa ? [sa] : [])].sort((a, b) => a.name.localeCompare(b.name)));
  const toolCount = chosenServers.reduce((n, sa) =>
    n + (sa.tools?.length ?? servers.data?.find((x) => x.name === sa.name)?.tools.length ?? 0), 0);
  const save = useMutation({
    mutationFn: (body: RuleInput) =>
      name ? sendJSON("PUT", `/api/access-rules/${encodeURIComponent(name)}`, body) : sendJSON("POST", "/api/access-rules", body),
    onSuccess: (res) => { qc.invalidateQueries(); if (isProposed(res)) setPR(res.pullRequest); else onDone(name ?? (res as RuleView).name); },
  });
  const problems = ruleProblems({ displayName: ruleName, allSignedIn, groups: chosenGroups, users: chosenUsers, models: chosen, servers: chosenServers.length }, !name);
  const f = useCreateForm({ problems, mutation: save, values: { ruleName, allSignedIn, chosenGroups, chosenUsers, chosen, chosenServers },
    send: () => save.mutate({ ...(name ? {} : { displayName: ruleName.trim() }), allSignedIn,
      groups: allSignedIn ? [] : chosenGroups, users: allSignedIn ? [] : chosenUsers, models: chosen, servers: chosenServers }),
    fields: ["displayName", "name", "who", "canUse"] });
  if (name && existing.isPending) return null;
  if (pr) return <PullRequestNotice pr={pr} repository={repository} onDone={() => onDone(name)} />;
  const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";
  return (
    <form {...f.form} aria-label={name ? `Edit ${name}` : "New access rule"} className="space-y-4">
      <h2 className="text-h2 font-semibold">{name ? `Edit ${name}` : "New access rule"}</h2>
      {!name && <NameField value={ruleName} onChange={setRuleName} error={f.errors.displayName ?? f.errors.name} placeholder="Finance payments" naming={{ max: 63, fallback: "rule", taken }} />}
      <fieldset className="space-y-1.5" tabIndex={-1} aria-invalid={f.errors.who ? true : undefined} aria-describedby={f.errors.who ? "rule-who-error" : undefined}>
        <legend className="mb-1 text-muted">Who</legend>
        <label className="flex items-center gap-2"><input id="who-some" type="radio" checked={!allSignedIn} onChange={() => setEveryone(false)} /> Groups and people</label>
        {!allSignedIn && (
          <div className="ml-6 space-y-2">
            <div><span className="mb-1 block text-small text-muted">Members of groups</span>
              <GroupField value={chosenGroups} onChange={setGroups} known={known.data ?? []} /></div>
            <div><span className="mb-1 block text-small text-muted">People</span>
              <PeopleField value={chosenUsers} onChange={setUsers} /></div>
          </div>
        )}
        <label className="flex items-center gap-2"><input id="who-everyone" type="radio" checked={allSignedIn} onChange={() => setEveryone(true)} /> Everyone signed in <span className="text-muted">(not service accounts)</span></label>
        <FieldError id="rule-who-error" error={f.errors.who} />
      </fieldset>
      <fieldset tabIndex={-1} aria-invalid={f.errors.canUse ? true : undefined} aria-describedby={f.errors.canUse ? "rule-canuse-error" : undefined}>
        <legend className="mb-1 text-muted">Can use</legend>
        {models.data?.map((m) => (
          <label key={m.name} className="flex items-center gap-2 py-0.5">
            <input id={`model-${m.name}`} type="checkbox" checked={chosen.includes(m.name)}
              onChange={(e) => setPicked(e.target.checked ? [...chosen, m.name] : chosen.filter((x) => x !== m.name))} />
            <span className="whitespace-nowrap font-mono">{m.name}</span> <span className="text-small text-muted">{m.model}</span>
          </label>
        ))}
      </fieldset>
      <fieldset>
        <legend className="mb-1 text-muted">MCP tools</legend>
        {servers.data?.length === 0 && <p className="text-small text-muted">No MCP servers yet.</p>}
        {servers.data?.map((srv) => {
          const sa = chosenServers.find((x) => x.name === srv.name);
          return (
            <div key={srv.name} className="py-0.5">
              <label className="flex items-center gap-2">
                <input id={`server-${srv.name}`} type="checkbox" checked={!!sa} onChange={(e) => setServer(srv.name, e.target.checked ? { name: srv.name } : null)} />
                <span className="font-mono">{srv.name}</span> <span className="text-small text-muted">{srv.tools.length} tools</span>
              </label>
              {sa && (
                <div className="ml-6 mt-1 space-y-0.5 text-body">
                  <label className="flex items-center gap-2"><input id={`server-${srv.name}-all`} type="radio" checked={!sa.tools}
                    onChange={() => setServer(srv.name, { name: srv.name })} /> All tools, including ones it adds later</label>
                  <label className="flex items-center gap-2"><input id={`server-${srv.name}-some`} type="radio" checked={!!sa.tools}
                    onChange={() => setServer(srv.name, { name: srv.name, tools: [] })} /> Only these tools</label>
                  {sa.tools && srv.tools.map((t) => (
                    <label key={t.name} className="ml-6 flex items-center gap-2">
                      <input id={`tool-${srv.name}-${t.name}`} type="checkbox" checked={sa.tools!.includes(t.name)}
                        onChange={(e) => setServer(srv.name, { ...sa, tools: e.target.checked ? [...sa.tools!, t.name] : sa.tools!.filter((x) => x !== t.name) })} />
                      <span className="font-mono text-small">{t.name}</span>
                    </label>
                  ))}
                  {sa.tools && srv.tools.length === 0 && <p className="ml-6 text-muted">Tools appear once the server is running.</p>}
                  {sa.tools && sa.tools.length > 0 && <ArgumentLimits sa={sa} onChange={(args) => setServer(srv.name, { ...sa, arguments: args.length ? args : undefined })} />}
                </div>
              )}
            </div>
          );
        })}
        {toolCount > TOOL_BUDGET && (
          <p className="mt-1 rounded-md border border-warn bg-warn-soft p-2 text-small">This rule grants {toolCount} tools. Agents choose tools less reliably above about {TOOL_BUDGET}; consider only the tools this group needs.</p>
        )}
      </fieldset>
      <FieldError id="rule-canuse-error" error={f.errors.canUse} />
      <SubmitBar label={name ? "Save changes" : "Create rule"} verb={name ? "save the rule" : "create the rule"} pending={save.isPending} problems={f.problems} formError={f.formError} onCancel={() => onDone(name)} />
      <p className="text-small text-muted">{repository ? "Saving opens a pull request; the change applies once it is merged." : "The change reaches the gateway within seconds."}</p>
    </form>
  );
}

type Kind = "oneOf" | "notContains" | "min" | "max";
// One condition per row: a limit with several conditions (possible in YAML) becomes several rows with the same
// argument name, which means the same thing (all must hold), so editing one row never drops another.
const split = (a: ArgumentRule): ArgumentRule[] => {
  const out: ArgumentRule[] = [];
  if (a.oneOf) out.push({ name: a.name, oneOf: a.oneOf });
  if (a.notContains) out.push({ name: a.name, notContains: a.notContains });
  if (a.min) out.push({ name: a.name, min: a.min });
  if (a.max) out.push({ name: a.name, max: a.max });
  return out.length ? out : [a];
};
const kindOf = (a: ArgumentRule): Kind => (a.oneOf ? "oneOf" : a.notContains ? "notContains" : a.min !== undefined ? "min" : "max");
const valueOf = (a: ArgumentRule) => a.oneOf?.join(", ") ?? a.notContains?.join(", ") ?? a.min ?? a.max ?? "";
const build = (name: string, kind: Kind, value: string): ArgumentRule => {
  const list = value.split(",").map((v) => v.trim()).filter(Boolean);
  return kind === "min" || kind === "max" ? { name, [kind]: value.trim() } : { name, [kind]: list };
};

// Argument limits for the chosen tools (requirement 8): a call this rule allows must meet every limit, or it
// is refused with the reason. ambit-guard enforces them; without protection, a grant with limits grants nothing.
function ArgumentLimits({ sa, onChange }: { sa: ServerAccess; onChange: (a: ArgumentRule[]) => void }) {
  const args = (sa.arguments ?? []).flatMap(split);
  // What was typed in each Values box, so commas and spaces survive until the next character.
  const [typed, setTyped] = useState<Record<number, string>>({});
  const set = (i: number, a: ArgumentRule) => onChange(args.map((x, j) => (j === i ? a : x)));
  const cell = "rounded-md border border-line bg-surface px-2 py-1 font-mono text-small outline-none focus:border-accent";
  return (
    <div className="ml-6 mt-2 space-y-1.5 rounded-md border border-line-soft p-2" data-testid={`limits-${sa.name}`}>
      <p className="text-small text-muted">Argument limits for these tools. A call this rule allows must meet every limit, or it is refused with the reason. Another rule that grants the same tool without limits still allows the call.</p>
      {args.map((a, i) => (
        <div key={i} className="flex flex-wrap items-center gap-1.5">
          <input aria-label="Argument name" className={`${cell} w-28`} value={a.name} placeholder="database"
            onChange={(e) => set(i, build(e.target.value, kindOf(a), typed[i] ?? valueOf(a)))} />
          <select aria-label="Condition" className={cell} value={kindOf(a)} onChange={(e) => set(i, build(a.name, e.target.value as Kind, typed[i] ?? valueOf(a)))}>
            <option value="oneOf">must be one of</option>
            <option value="notContains">must not contain</option>
            <option value="min">at least</option>
            <option value="max">at most</option>
          </select>
          <input aria-label="Values" className={`${cell} min-w-0 flex-1`} value={typed[i] ?? valueOf(a)}
            placeholder={kindOf(a) === "min" ? "1" : kindOf(a) === "max" ? "1000" : "analytics, reporting"}
            onChange={(e) => { setTyped({ ...typed, [i]: e.target.value }); set(i, build(a.name, kindOf(a), e.target.value)); }} />
          <button type="button" className="text-small text-muted underline" onClick={() => { setTyped({}); onChange(args.filter((_, j) => j !== i)); }}>Remove</button>
        </div>
      ))}
      <button type="button" className="text-small text-accent-text underline" onClick={() => onChange([...args, { name: "", oneOf: [] }])}>Add a limit</button>
    </div>
  );
}
