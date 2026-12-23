import { useState } from "react";
import { PersonLink } from "@/components/person-link";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { getJSON, sendJSON, useGroups, useMe } from "@/api";
import { Button } from "@/components/ui/button";
import { Field, FieldError, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { useQuickLook } from "@/components/detail";
import { Shell } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { PlatformField, ScopePicker } from "@/components/agent-fields";
import { agentPath } from "@/lib/agent-detail";
import { agentProblems, savedAs } from "@/lib/forms";
import { day, field, type KeyList } from "@/routes/keys";
import { lastUseByAgent, platformText, scopeSummary, stateText, type AgentSettings, type AgentView } from "@/lib/agents";
import { agentsKey, AgentQuickLook, useAgentUse, useAgents } from "@/routes/agent-detail";

// Agents (docs/agents.md). Experimental in 0.8.x: the agent API and these screens may change in a later release.
// A person makes agents for themselves; an admin also makes itself-mode agents (service accounts with an owner).
// The console has each key's hash only: a new key is shown once, on the agent's page, and never again.
// The list: a row click opens the quick look (?agent=<name>), the name opens the page (/agents/<name>, routes/agent-detail.tsx).

// The newest use of each agent's keys, in one request (a person's own keys; an admin's all keys). It is the fallback of the
// "last used" column when the summary of the agents (useAgentUse) has no answer.
const useKeyUse = (admin: boolean) => useQuery({ queryKey: [...agentsKey, "keys", admin],
  queryFn: () => getJSON<KeyList>(admin ? "/api/admin/keys" : "/api/keys") });

const th = "py-1.5 pr-3 font-normal";
// Names the console never gives an itself-mode agent (internal/console/agents.go): the name made from "stops" gets a suffix.
const reservedNames: ReadonlySet<string> = new Set(["stops", "stops-ack"]);
export const Experimental = () => <span className="ml-2 rounded border border-line px-1 align-middle font-sans text-small font-normal text-muted"
  title="The agent API and these screens may change in a later release, with a note in Upgrading. They do not change inside 0.8.x without a note.">Experimental</span>;

function NewAgent({ admin, settings, onClose }: { admin: boolean; settings: AgentSettings; onClose: (created?: string) => void }) {
  const qc = useQueryClient();
  const groups = useGroups(admin);
  const [mode, setMode] = useState<"person" | "itself">("person");
  const [displayName, setDisplayName] = useState("");
  const [platform, setPlatform] = useState("other");
  const [scope, setScope] = useState<string[]>([]);
  const [group, setGroup] = useState("");
  const [owner, setOwner] = useState("");
  const itself = mode === "itself";
  // The name is a display name with any characters. The console makes the agent's name from it: a person's agent gets
  // it with six random letters, an itself-mode agent's account name is the plain name (a suffix when it was used before).
  const create = useMutation({
    mutationFn: () => sendJSON("POST", "/api/agents", itself
      ? { mode, displayName: displayName.trim(), platform, scope, group: group.trim(), owner: owner.trim() }
      : { displayName: displayName.trim(), platform, scope }) as Promise<AgentView>,
    onSuccess: (a) => { qc.invalidateQueries({ queryKey: agentsKey }); onClose(a.name); },
  });
  const f = useCreateForm({ problems: agentProblems({ displayName, platform, itself, group }), mutation: create, values: { mode, displayName, platform, scope, group, owner },
    send: () => create.mutate(), fields: ["displayName", "name", "platform", "group", "owner", "scope"] });
  const e = f.errors;
  return (
    <form className="space-y-3 rounded-md border border-line p-4" aria-label="New agent" {...f.form}>
      <h2 className="font-semibold">New agent</h2>
      {admin && (
        <fieldset className="space-y-1" aria-label="Kind of agent">
          <legend className="mb-1 text-muted">Kind</legend>
          <label className="flex items-start gap-2"><input type="radio" name="agent-mode" className="mt-1" checked={!itself} onChange={() => setMode("person")} />
            <span><strong>Person.</strong> An agent for you. It acts as you, with your access.</span></label>
          <label className="flex items-start gap-2"><input type="radio" name="agent-mode" className="mt-1" checked={itself} onChange={() => setMode("itself")} />
            <span><strong>Itself.</strong> A shared agent that acts as a service account, with an owner who is accountable for it. Only admins make these.</span></label>
        </fieldset>
      )}
      <NameField value={displayName} onChange={setDisplayName} error={e.displayName ?? e.name} placeholder="Grok Bot for sales"
        naming={itself ? { max: 40, fallback: "agent", taken: reservedNames } : undefined} />
      <PlatformField value={platform} onChange={setPlatform} error={e.platform} />
      {itself && (
        <div className="space-y-3">
          <p className="text-small text-muted">Calls are recorded as <span className="font-mono">{(displayName.trim() ? savedAs(displayName, 40, "agent", reservedNames) : "<name>") + "@svc.ambit.internal"}</span>. The name cannot be used again.</p>
          <Field name="group" label="Group" error={e.group} hint="The agent gets what AccessRules and Budgets give this group, and then only what its scope names.">
            {(p) => <><input {...p} className={field} value={group} list="agent-groups" onChange={(ev) => setGroup(ev.target.value)} placeholder="ops" />
              <datalist id="agent-groups">{groups.data?.filter((g) => !["ambit-admins", "ambit-approvers"].includes(g.name)).map((g) => <option key={g.name} value={g.name} />)}</datalist></>}
          </Field>
          <Field name="owner" label="Owner" optional error={e.owner}>
            {(p) => <input {...p} className={field} value={owner} onChange={(ev) => setOwner(ev.target.value)} placeholder="a person's email, or group:platform. Empty: you" />}
          </Field>
        </div>
      )}
      <ScopePicker value={scope} onChange={setScope} />
      <FieldError error={e.scope} />
      <p className="text-small text-muted">You can make up to {settings.maxPerPerson} agents for yourself. A key for the agent comes next.</p>
      <SubmitBar label="Create agent" verb="create the agent" pending={create.isPending} problems={f.problems} formError={f.formError} onCancel={() => onClose()} />
    </form>
  );
}

export function AgentsPage() {
  const me = useMe().data;
  const admin = me?.role === "admin";
  const q = useAgents(admin);
  const use = useAgentUse({ admin });
  const keys = useKeyUse(admin);
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const s = q.data?.settings;
  const agents = q.data?.agents ?? [];
  const ql = useQuickLook("agent", agents.map((a) => a.name), agentPath, { bookmarkOpensPage: true });
  // Last used: the summary when it has the agent, else the newest use of the agent's keys.
  const fromKeys = lastUseByAgent(keys.data?.keys ?? []);
  const lastUsed = (name: string) => use.data?.agents.find((u) => u.name === name)?.lastUsed ?? fromKeys.get(name) ?? null;
  const auditTrail = use.data ? use.data.available : keys.data?.settings.lastUsedAvailable;
  return (
    <Shell crumb="You / Agents">
      <SideLayout kind="agents" label={`Quick look: ${ql.selected ?? ""}`} open={ql.selected !== undefined} onClose={ql.close} phone="hidden"
        side={ql.selected !== undefined ? <AgentQuickLook name={ql.selected} onClose={ql.close} /> : null}>
        <section className="min-w-0 space-y-4 p-5">
          <div className="flex items-start justify-between gap-4">
            <div className="space-y-1">
              <h1 className="text-h1 font-semibold tracking-tight">Agents<Experimental /></h1>
              <p className="text-muted">An agent is a program or hosted assistant, such as Grok Bot, a Copilot Studio agent or AWS AgentCore, that calls MCP tools with a key of its own. Each agent has a scope: the servers and tools it may use. Calls it makes are recorded in Audit with the agent's name, when the audit trail is set up.{" "}
                <a className="underline" href="https://ambitproject.dev/docs/agents" target="_blank" rel="noreferrer">How agents work</a></p>
            </div>
            {s?.enabled && !creating && <Button className="w-auto shrink-0" onClick={() => { setCreating(true); if (ql.selected) ql.close(); }}>New agent</Button>}
          </div>
          {q.isError && <p className="text-bad" role="alert">{q.error.message}</p>}
          {s && !s.enabled && <p className="text-muted" role="status">Agents are switched off by your administrator (Helm values agents.enabled and apiKeys.enabled).</p>}
          {creating && s && <NewAgent admin={admin} settings={s} onClose={(created) => { setCreating(false); if (created) navigate({ to: "/agents/$name", params: { name: created }, hash: "keys" }); }} />}
          {s?.enabled && agents.length === 0 && !creating && (
            <div className="space-y-1 rounded-md border border-dashed border-line p-4" data-testid="agents-empty">
              <p className="font-medium">{admin ? "There are no agents yet." : "You have no agents yet."}</p>
              <p className="text-muted">Make an agent when a hosted assistant should call your MCP tools. You choose which servers and tools it may use, and you get a key for it. Audit then shows every call under the agent's name.</p>
            </div>
          )}
          {agents.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-left" data-testid="agents-table">
                <thead><tr className="border-b border-line text-muted">
                  <th className={th}>Agent</th><th className={th}>Owner</th>
                  <th className={th} title="What the owner says the agent is. Ambit does not check it.">Declared platform</th><th className={th}>Kind</th>
                  <th className={th}>Last used</th><th className={th}>Tools it may use</th><th className={th}>State</th></tr></thead>
                <tbody>
                  {agents.map((a) => <AgentRow key={a.name} a={a} ql={ql} last={lastUsed(a.name)} audit={auditTrail} loaded={!!(use.data || keys.data)} />)}
                </tbody>
              </table>
            </div>
          )}
          {agents.length > 0 && auditTrail === false && <p className="text-muted" role="status" data-testid="no-audit-trail-note">The console has no audit trail (ClickHouse is not set up), so the last use of an agent is unknown and Audit has no calls to show.</p>}
          {agents.length > 0 && <p className="text-small text-muted">Last used is the newest call the gateway recorded with the agent's name; without a record of the agent, the newest call made with a key of the agent that still exists. “Declared platform” is what the owner said; Ambit does not check it.</p>}
        </section>
      </SideLayout>
    </Shell>
  );
}

// A row: a click opens the quick look, the name opens the page. The table has read-only columns; every action is on the page.
function AgentRow({ a, ql, last, audit, loaded }: { a: AgentView; ql: ReturnType<typeof useQuickLook>; last: string | null; audit: boolean | undefined; loaded: boolean }) {
  return (
    <tr {...ql.rowProps(a.name)} className={ql.rowClass(a.name)} data-testid={`agent-row-${a.name}`}>
      <td className="py-1.5 pr-3"><Link to={agentPath(a.name)} className="text-accent-text underline">{a.displayName}</Link>
        <span className="block font-mono text-small text-muted">{a.name}</span></td>
      <td className="pr-3 font-mono text-small"><PersonLink email={a.owner} /></td>
      <td className="pr-3">{platformText(a.platform)}</td>
      <td className="pr-3">{a.mode === "itself" ? "Itself" : "Person"}</td>
      <td className="pr-3">{last ? day(last) : audit === false ? "unknown" : loaded ? "not yet" : ""}</td>
      <td className="pr-3">{scopeSummary(a.scope)}</td>
      <td>{stateText[a.state] ?? a.state}</td>
    </tr>
  );
}
