// The access rule pages /access-rules/new and /access-rules/<name>/edit (issue 485): the form that used to sit in the right
// column. Built on the detail kit like the models and servers pages. The panel on the list stays the rule's detail.
import { useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { ApiError, isProposed, sendJSON, useConfig, useGroups, useMe, useModels, useRules, useServers, type ArgumentRule, type PullRequest, type RuleInput, type RuleView, type ServerAccess } from "@/api";
import { Crumbs, DetailGate, DetailPage, TitleHeading, useDeleted, useDetail } from "@/components/detail";
import { FieldError, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { GroupField } from "@/components/group-field";
import { PeopleField } from "@/components/people-field";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell } from "@/components/shell";
import { ruleSavedNewServer } from "@/lib/agents";
import { ruleProblems } from "@/lib/forms";
import { TOOL_BUDGET, build, kindOf, listSearch, prefill, split, valueOf, type LimitKind } from "@/lib/rule-form";

export type RuleFormSearch = { filter?: string; rule?: string; model?: string; server?: string; tool?: string };
export const ruleFormSearch = (s: Record<string, unknown>): RuleFormSearch => ({
  filter: typeof s.filter === "string" ? s.filter : undefined, rule: typeof s.rule === "string" ? s.rule : undefined,
  model: typeof s.model === "string" ? s.model : undefined, server: typeof s.server === "string" ? s.server : undefined,
  tool: typeof s.tool === "string" ? s.tool : undefined,
});

export const NewRulePage = () => <RulePage search={useSearch({ from: "/access-rules/new" })} />;
export const EditRulePage = () => <RulePage name={useParams({ from: "/access-rules/$name/edit" }).name} search={useSearch({ from: "/access-rules/$name/edit" })} />;

function RulePage({ name, search }: { name?: string; search: RuleFormSearch }) {
  const navigate = useNavigate();
  const me = useMe();
  const admin = me.data?.role === "admin";
  const config = useConfig();
  const d = useDetail(useRules(), (r) => r.name === name, name ?? "");
  // Cancel and Save return to the list with the same filter and the rule selected. After a rule with a new server is
  // saved, the list also says that agents need that server in their own scope.
  const back = (rule?: string, newServer = false) => navigate({ to: "/access-rules", search: listSearch(search.filter, rule ?? search.rule) as never,
    ...(newServer ? { state: { [ruleSavedNewServer]: true } as never } : {}) });
  const list = { label: "Access rules", to: "/access-rules", search: listSearch(search.filter, name ?? search.rule) };
  const form = (r?: RuleView) => <RuleForm key={name ?? "new"} name={name} init={r} pre={search} repository={config.data?.repository} onDone={back} />;
  return (
    <Shell crumb={<Crumbs items={[{ label: "Govern" }, list, ...(name ? [{ label: name }, { label: "Edit" }] : [{ label: "New rule" }])]} />}>
      <DetailPage ready nav={[]}>
        {me.isPending ? null : !admin ? <p role="alert">Only admins can create or change access rules.</p>
          : !name ? form()
          : <DetailGate state={d.state} kind="rule" name={name} error={d.error} onRetry={d.retry} listHref="/access-rules">
              {d.item && (d.item.gitManaged && config.data?.mode !== "gitops"
                ? <ReadOnly r={d.item} onBack={() => back(name)} />
                : form(d.item))}
            </DetailGate>}
      </DetailPage>
    </Shell>
  );
}

// A rule from Git is changed in Git, unless the console runs in GitOps mode (then Save opens a pull request).
function ReadOnly({ r, onBack }: { r: RuleView; onBack: () => void }) {
  return (
    <div className="space-y-3">
      <TitleHeading>{r.displayName || r.name}</TitleHeading>
      <p>This rule is managed in Git. Change it with a pull request to your configuration repository.</p>
      <button type="button" className="text-accent-text underline" onClick={onBack}>Back to Access rules</button>
    </div>
  );
}

function RuleForm({ name, init: current, pre, repository, onDone }: { name?: string; init?: RuleView; pre: RuleFormSearch; repository?: string; onDone: (name?: string, newServer?: boolean) => void }) {
  // One snapshot of the rule: the values that the form shows and the version that it sends come from the same read. A list that
  // is read again while the form is open does not change them; if the rule has changed, Save is refused (409) and the page is reloaded.
  const [init] = useState(current);
  const deleted = useDeleted();
  const [pr, setPR] = useState<PullRequest | null>(null);
  const models = useModels();
  const servers = useServers();
  const qc = useQueryClient();
  const [ruleName, setRuleName] = useState("");
  const rules = useRules();
  const taken = useMemo(() => new Set(rules.data?.map((x) => x.name)), [rules.data]);
  const [everyone, setEveryone] = useState<boolean | null>(null);
  const [groups, setGroups] = useState<string[] | null>(null);
  const [users, setUsers] = useState<string[] | null>(null);
  const known = useGroups();
  const [picked, setPicked] = useState<string[] | null>(null);
  // A new rule opened from a model or server page, or from a card of the Sessions page (server and one tool), starts with it chosen.
  const start = prefill(pre, models.data?.map((m) => m.name) ?? [], servers.data?.map((s) => s.name) ?? [], (n) => servers.data?.find((s) => s.name === n)?.tools.map((t) => t.name));
  const allSignedIn = everyone ?? init?.allSignedIn ?? false;
  const chosenGroups = groups ?? init?.groups ?? [];
  const chosenUsers = users ?? init?.users ?? [];
  const chosen = picked ?? init?.models ?? start.models;
  const [pickedServers, setPickedServers] = useState<ServerAccess[] | null>(null);
  const chosenServers = pickedServers ?? init?.servers ?? start.servers;
  const setServer = (name: string, sa: ServerAccess | null) =>
    setPickedServers([...chosenServers.filter((x) => x.name !== name), ...(sa ? [sa] : [])].sort((a, b) => a.name.localeCompare(b.name)));
  const toolCount = chosenServers.reduce((n, sa) =>
    n + (sa.tools?.length ?? servers.data?.find((x) => x.name === sa.name)?.tools.length ?? 0), 0);
  const openedOn = init?.version; // the server refuses a save when the rule has changed since
  const addedServer = chosenServers.some((s) => !(init?.servers ?? []).some((o) => o.name === s.name));
  const save = useMutation({
    mutationFn: (body: RuleInput) =>
      name ? sendJSON("PUT", `/api/access-rules/${encodeURIComponent(name)}`, body) : sendJSON("POST", "/api/access-rules", body),
    onSuccess: (res) => { qc.invalidateQueries(); if (isProposed(res)) setPR(res.pullRequest); else onDone(name ?? (res as RuleView).name, addedServer); },
    // The rule is gone: read the list again, so the page says so and Save goes off.
    onError: (e) => { if (e instanceof ApiError && e.status === 404) qc.invalidateQueries({ queryKey: ["rules"] }); },
  });
  const problems = ruleProblems({ displayName: ruleName, allSignedIn, groups: chosenGroups, users: chosenUsers, models: chosen, servers: chosenServers.length }, !name);
  const f = useCreateForm({ problems, mutation: save, values: { ruleName, allSignedIn, chosenGroups, chosenUsers, chosen, chosenServers },
    send: () => save.mutate({ ...(name ? {} : { displayName: ruleName.trim() }), allSignedIn,
      groups: allSignedIn ? [] : chosenGroups, users: allSignedIn ? [] : chosenUsers, models: chosen, servers: chosenServers,
      ...(name ? { version: openedOn } : {}) }),
    fields: ["displayName", "name", "who", "canUse"] });
  if (pr) return <PullRequestNotice pr={pr} repository={repository} onDone={() => onDone(name)} />;
  return (
    <>
      <TitleHeading>{name ? `Edit ${init?.displayName || name}` : "New access rule"}</TitleHeading>
      {name && init?.displayName && init.displayName !== name && <p className="mb-4 break-all font-mono text-small text-muted">{name}</p>}
      <form {...f.form} aria-label={name ? `Edit ${name}` : "New access rule"} className="mt-4 space-y-5">
        {!name && <NameField value={ruleName} onChange={setRuleName} error={f.errors.displayName ?? f.errors.name} placeholder="Finance payments" naming={{ max: 63, fallback: "rule", taken }} />}
        <fieldset className="space-y-1.5" tabIndex={-1} aria-invalid={f.errors.who ? true : undefined} aria-describedby={f.errors.who ? "rule-who-error" : undefined}>
          <legend className="mb-1 text-muted">Who</legend>
          <label className="flex items-center gap-2"><input id="who-some" type="radio" checked={!allSignedIn} onChange={() => setEveryone(false)} /> Groups and people</label>
          {!allSignedIn && (
            <div className="ml-6 grid gap-3 sm:grid-cols-2">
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
          {models.isError && <p role="alert" className="text-bad">{models.error.message}</p>}
          <div className="grid gap-x-4 sm:grid-cols-2">
            {models.data?.map((m) => (
              <label key={m.name} className="flex items-center gap-2 py-0.5">
                <input id={`model-${m.name}`} type="checkbox" checked={chosen.includes(m.name)}
                  onChange={(e) => setPicked(e.target.checked ? [...chosen, m.name] : chosen.filter((x) => x !== m.name))} />
                <span className="whitespace-nowrap font-mono">{m.name}</span> <span className="min-w-0 truncate text-small text-muted">{m.model}</span>
              </label>
            ))}
          </div>
        </fieldset>
        <fieldset>
          <legend className="mb-1 text-muted">MCP tools</legend>
          {servers.isError && <p role="alert" className="text-bad">{servers.error.message}</p>}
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
                    {sa.tools && (
                      <div className="ml-6 grid gap-x-4 sm:grid-cols-2 lg:grid-cols-3">
                        {srv.tools.map((t) => (
                          <label key={t.name} className="flex items-center gap-2">
                            <input id={`tool-${srv.name}-${t.name}`} type="checkbox" checked={sa.tools!.includes(t.name)}
                              onChange={(e) => setServer(srv.name, { ...sa, tools: e.target.checked ? [...sa.tools!, t.name] : sa.tools!.filter((x) => x !== t.name) })} />
                            <span className="min-w-0 break-all font-mono text-small">{t.name}</span>
                          </label>
                        ))}
                      </div>
                    )}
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
        <SubmitBar label={name ? "Save changes" : "Create rule"} verb={name ? "save the rule" : "create the rule"} pending={save.isPending || deleted} problems={f.problems} formError={f.formError} onCancel={() => onDone(name)} />
        <p className="text-small text-muted">{repository ? "Saving opens a pull request; the change applies once it is merged." : "The change reaches the gateway within seconds."}</p>
      </form>
    </>
  );
}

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
          <select aria-label="Condition" className={cell} value={kindOf(a)} onChange={(e) => set(i, build(a.name, e.target.value as LimitKind, typed[i] ?? valueOf(a)))}>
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
