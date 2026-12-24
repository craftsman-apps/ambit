import { Fragment, useMemo, useState } from "react";
import { Link, Navigate, useNavigate, useRouterState, useSearch } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { createColumnHelper, createSortedRowModel, rowSortingFeature, sortFn_text, tableFeatures, useTable } from "@tanstack/react-table";
import { isProposed, sendJSON, useChanges, useConfig, useMe, useModels, useRule, useRules, useServers, type PullRequest, type RuleView } from "@/api";
import { PullRequestNotice } from "@/components/pull-request";
import { Button } from "@/components/ui/button";
import { DetailSkeleton, TitleHeading, linkClass, useQuickLook } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { cn } from "@/lib/utils";
import { agentPath } from "@/lib/agent-detail";
import { agentScopeNote, ruleSavedNewServer } from "@/lib/agents";
import { closedWording } from "@/lib/audit-mode";
import { listSearch, serverAccessText, serverText } from "@/lib/rule-form";
import type { AgentView } from "@/lib/agents";
import { useAgents } from "@/routes/agent-detail";

// TanStack Table v9: features are declared up front; only sorting is used here.
const features = tableFeatures({ rowSortingFeature, sortedRowModel: createSortedRowModel(), sortFns: { text: sortFn_text } });
const col = createColumnHelper<typeof features, RuleView>();
const who = (r: RuleView) => (r.allSignedIn ? "Everyone signed in" : [...r.groups, ...r.users].join(", "));
const canUse = (r: RuleView) => [...r.models, ...r.servers.map(serverText)].join("; ");
// A model or server name in the panel opens its page.
// A name that no longer exists (a rule can outlive its model or server) stays text: its page would only say "not found".
const ModelLink = ({ name }: { name: string }) => {
  const models = useModels();
  return models.data && !models.data.some((m) => m.name === name) ? <span className="font-mono">{name}</span>
    : <Link to="/models/$name" params={{ name }} className={`font-mono ${linkClass}`}>{name}</Link>;
};
const ServerLink = ({ name }: { name: string }) => {
  const servers = useServers();
  return servers.data && !servers.data.some((s) => s.name === name) ? <span className="font-mono">{name}</span>
    : <Link to="/servers/$name" params={{ name }} className={`font-mono ${linkClass}`}>{name}</Link>;
};

// A person in the panel. The service account of an itself-mode agent opens the agent's page (issue 537, the agent part; people
// and groups have no page yet). An account that is not an agent's, or an agent the caller may not see, stays text.
const UserName = ({ email, agents }: { email: string; agents: AgentView[] }) => {
  const a = agents.find((x) => x.identity === email);
  return a ? <Link to={agentPath(a.name)} className={linkClass} title={`Agent ${a.displayName}`}>{email}</Link> : <>{email}</>;
};

export function AccessRulesPage() {
  const { rule: selected, edit, filter: filterParam } = useSearch({ from: "/access-rules" });
  const navigate = useNavigate({ from: "/access-rules" });
  const me = useMe();
  const rules = useRules();
  const config = useConfig();
  const isAdmin = me.data?.role === "admin";
  const words = closedWording(config.data?.accessMode === "audit", isAdmin);
  const gitops = config.data?.mode === "gitops";
  const changes = useChanges(gitops && isAdmin); // the open changes are for admins only
  // The filter is in the address, so Cancel and Save on the form pages come back to the same list.
  const filter = filterParam === "attention" ? "attention" : "all";
  const savedNewServer = useRouterState({ select: (s) => !!(s.location.state as unknown as Record<string, unknown>)[ruleSavedNewServer] });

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
    // Who made a rule is sent to admins only, so only they get the column.
    ...(isAdmin ? [col.accessor((r) => (r.gitManaged ? "Git" : r.createdBy ? "Console" : "Cluster"), { id: "source", header: "Source",
      cell: (c) => <span className="font-mono text-small">{c.getValue()}</span> })] : []),
    col.accessor("ready", { header: "Status", cell: (c) => <Status ready={c.getValue()} /> }),
  ]), [isAdmin]);
  const data = useMemo(() => (rules.data ?? []).filter((r) => filter === "all" || r.ready !== "True"), [rules.data, filter]);
  const table = useTable({ features, columns, data }, (state) => state);
  const attention = (rules.data ?? []).filter((r) => r.ready !== "True").length;
  // Rows are reachable with Tab; Enter or Space opens the panel, the arrows and Esc work (issue 479). A rule has no page of its own: the panel is its detail, and New and Edit are pages (issue 485).
  const ql = useQuickLook("rule", table.getRowModel().rows.map((r) => r.original.name), () => "/access-rules", { page: false });
  // An old link with ?edit= opens the form page.
  if (edit) {
    const search = listSearch(filterParam, selected);
    return edit === "new" ? <Navigate to="/access-rules/new" search={search} replace /> : <Navigate to="/access-rules/$name/edit" params={{ name: edit }} search={search} replace />;
  }
  const toForm = (name?: string) => navigate(name
    ? { to: "/access-rules/$name/edit", params: { name }, search: listSearch(filterParam, name) as never }
    : { to: "/access-rules/new", search: listSearch(filterParam, selected) as never });

  return (
    <Shell crumb="Govern / Access rules">
      <SideLayout kind="rules" label="Rule details" open={!!selected} onClose={ql.close}
        side={selected ? <RuleDetailPanel name={selected} isAdmin={isAdmin} gitops={gitops} repository={config.data?.repository}
              onEdit={() => toForm(selected)} onDeleted={() => navigate({ search: (p: Record<string, unknown>) => ({ ...p, rule: undefined }) as never })} />
          : <p className="text-muted">Select a rule to see who it lets in and the policy the gateway enforces.</p>}>
        <section className="min-w-0 p-5">
          <div className="mb-4 flex items-end justify-between gap-3">
            <div>
              <h1 className="text-h1 font-semibold tracking-tight">Access rules</h1>
              <p className="text-muted">{words.rules}</p>
              {gitops && isAdmin && <p className="text-small text-muted">GitOps mode: changes open pull requests in <span className="font-mono">{config.data?.repository}</span>.</p>}
            </div>
            {isAdmin && <Button className="w-auto" onClick={() => toForm()}>New rule</Button>}
          </div>
          {savedNewServer && <p role="status" className="mb-4 rounded-md border border-line bg-surface p-3 text-small" data-testid="agent-scope-note">{agentScopeNote}</p>}
          {isAdmin && <div className="mb-3 flex gap-1.5 text-small">
            {([["all", `All ${rules.data?.length ?? 0}`], ["attention", `Needs attention ${attention}`]] as const).map(([k, label]) => (
              <button key={k} type="button" onClick={() => navigate({ search: (p: Record<string, unknown>) => ({ ...p, filter: k === "all" ? undefined : k }) as never, replace: true, state: true })} aria-pressed={filter === k}
                className={cn("rounded-md border px-2.5 py-0.5", filter === k ? "border-ink text-ink" : "border-line text-muted")}>{label}</button>
            ))}
          </div>}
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
                <tr><td colSpan={isAdmin ? 5 : 4} className="px-3 py-6 text-muted">{words.noRules} {isAdmin && "Create one with New rule."}</td></tr>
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
  const agents = useAgents(isAdmin).data?.agents ?? [];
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
        <p className="text-small text-muted">AccessRule{r.gitManaged ? " · managed in Git" : !isAdmin ? "" : r.createdBy ? ` · created in the console by ${r.createdBy}` : " · applied directly to the cluster (for example with kubectl)"}</p>
      </div>
      <dl className="grid grid-cols-[76px_1fr] gap-x-3 gap-y-2">
        <dt className="text-muted">Who</dt><dd>{r.allSignedIn ? "Every signed-in person (not service accounts)" : <>
          {r.groups.length > 0 && <span className="block">Members of <b>{r.groups.join(", ")}</b></span>}
          {r.users.length > 0 && <span className="block">People: <span className="font-mono">{r.users.map((u, i) => <Fragment key={u}>{i > 0 && ", "}<UserName email={u} agents={agents} /></Fragment>)}</span></span>}
          {!isAdmin && <span className="block text-small text-muted">Only your own groups and address are shown.</span>}</>}</dd>
        <dt className="text-muted">Can use</dt>
        <dd>{r.models.map((m, i) => <Fragment key={m}>{i > 0 && ", "}<ModelLink name={m} /></Fragment>)}
          {r.servers.map((sa) => <span key={sa.name} className="block">MCP <ServerLink name={sa.name} />{serverAccessText(sa)}</span>)}</dd>
        <dt className="text-muted">Status</dt><dd><Status ready={r.ready} /><span className="block text-small text-muted">{r.message}</span></dd>
      </dl>
      <div>
        <p className="mb-2 font-mono text-label uppercase tracking-[.12em] text-muted">Policy the gateway enforces</p>
        {!isAdmin && <p className="text-small text-muted">Only admins can see the policy text.</p>}
        {r.effective?.map((e) => (
          <div key={e.model} className="mb-2">
            <p className="mb-1 text-small text-muted"><ModelLink name={e.model} /> · <span className="font-mono">{e.modelName}</span></p>
            <pre className="whitespace-pre-wrap break-all rounded-md border border-line-soft bg-surface p-3 font-mono text-small leading-relaxed text-accent-text">{e.cel}</pre>
          </div>
        ))}
        {r.effectiveServers?.map((e) => (
          <div key={e.server} className="mb-2">
            <p className="mb-1 text-small text-muted">MCP server <ServerLink name={e.server} /></p>
            <pre className="whitespace-pre-wrap break-all rounded-md border border-line-soft bg-surface p-3 font-mono text-small leading-relaxed text-accent-text">{e.cel}</pre>
          </div>
        ))}
        {isAdmin && <p className="text-small text-muted">Merged from every rule that names the model or server.</p>}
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
      {isAdmin && r.gitManaged && !gitops && <p className="text-small text-muted">Change this rule with a pull request to your configuration repository.</p>}
      {del.isError && <p className="text-bad">{del.error.message}</p>}
    </div>
  );
}
