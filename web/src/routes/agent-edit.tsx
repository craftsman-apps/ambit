// Change an agent (/agents/<name>/edit): its name, the platform it says it is, and the tools it may use. A page, not a card
// (issue 482), with the shared name field and field errors (issue 505). The scope change is written into the agent's keys.
import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { sendJSON } from "@/api";
import { NameField, SubmitBar, useCreateForm } from "@/components/form";
import { Crumbs, DetailGate, DetailPage, TitleHeading, useDeleted, useDetail } from "@/components/detail";
import { Shell } from "@/components/shell";
import { PlatformField, ScopePicker } from "@/components/agent-fields";
import { agentPath, agentUsable } from "@/lib/agent-detail";
import { agentProblems } from "@/lib/forms";
import type { AgentView } from "@/lib/agents";
import { agentsKey, useAgent, useAgentSettings } from "@/routes/agent-detail";

// onReload: starts the form again from the agent as it is now (the person chose to drop what they typed).
function EditForm({ a, onReload, refocus }: { a: AgentView; onReload: () => void; refocus: boolean }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const deleted = useDeleted();
  const [displayName, setDisplayName] = useState(a.displayName);
  const [platform, setPlatform] = useState(a.platform);
  const [scope, setScope] = useState(a.scope);
  // The agent changed elsewhere (another tab, another person) after this form was opened: what the person typed stays, and the
  // page says so (#574). The old form started again at every new revision and the typed name was lost.
  // A rename or a change of platform may leave rev as it is, so the fields are compared too.
  // The save sends the version of the agent that this form was opened on: the console refuses it when the agent has changed since
  // (any change, a rename too; #666), so a save cannot replace what someone else did.
  const [openedOn] = useState(a.version);
  const formRef = useRef<HTMLFormElement>(null);
  useEffect(() => { if (refocus) formRef.current?.querySelector<HTMLElement>("input")?.focus(); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  // A save that is still running when the person cancels, or leaves the page, still ends (the change is saved), but it does
  // not take the person back to the agent page.
  const here = useRef(true);
  useEffect(() => { here.current = true; return () => { here.current = false; }; }, []);
  const back = () => navigate({ to: "/agents/$name", params: { name: a.name } });
  const cancel = () => { here.current = false; back(); };
  const save = useMutation({
    mutationFn: () => sendJSON("PATCH", `/api/agents/${encodeURIComponent(a.name)}`, { displayName: displayName.trim(), platform, scope, version: openedOn }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: agentsKey }); if (here.current) back(); },
  });
  const f = useCreateForm({ problems: agentProblems({ displayName, platform, itself: false, group: "" }), mutation: save, values: { displayName, platform, scope },
    send: () => save.mutate(), fields: ["displayName", "name", "platform", "scope"] });
  return (
    <form ref={formRef} className="max-w-2xl space-y-4" aria-label="Change the agent" {...f.form}>
      <NameField value={displayName} onChange={setDisplayName} error={f.errors.displayName ?? f.errors.name} label="Name" hint="Any characters. This is the name the console shows. The agent's object name stays the same." />
      <PlatformField value={platform} onChange={setPlatform} error={f.errors.platform} />
      <ScopePicker value={scope} onChange={setScope} />
      {f.errors.scope && <p role="alert" className="text-small text-bad">{f.errors.scope}</p>}
      <p className="text-small text-muted">A new scope is written into the agent's keys. The gateway uses it about a second after it has read the changed keys. If the answer is “try again”, the change may already be saved and a key may still carry the old scope: save again to finish it.</p>
      {a.version !== openedOn && (
        <p role="status" className="rounded-md border border-warn bg-warn-soft p-2.5" data-testid="changed-elsewhere">This agent was changed elsewhere after you opened this page. Saving is refused, so those changes are not replaced. What you typed stays here until you start again.{" "}
          <button type="button" className="text-accent-text underline disabled:opacity-60" disabled={save.isPending} onClick={onReload}>Start again from the agent as it is now</button></p>)}
      <SubmitBar label="Save" verb="save the agent" pending={save.isPending || deleted} problems={f.problems} formError={f.formError} onCancel={cancel} />
    </form>
  );
}

export function AgentEditPage() {
  const { name } = useParams({ from: "/agents/$name/edit" });
  const d = useDetail(useAgent(name), name);
  const enabled = useAgentSettings()?.enabled ?? true;
  const a = d.item;
  const [round, setRound] = useState(0);
  const blocked = a && !a.manageable ? "Only the owner of this agent, or an admin for an itself-mode agent, can change it."
    : a && !agentUsable(a, enabled) ? `This agent cannot be changed now: ${enabled ? "it is not active" : "agents are switched off by your administrator"}.` : "";
  return (
    <Shell crumb={<Crumbs items={[{ label: "You" }, { label: "Agents", to: "/agents", search: { agent: name } }, { label: name, to: agentPath(name) }, { label: "Change" }]} />}>
      <DetailPage ready={d.state === "ok" || d.state === "deleted"} nav={[]}>
        <DetailGate state={d.state} kind="agent" name={name} error={d.error} onRetry={d.retry} listHref="/agents">
          {a && <>
            <header className="mb-4"><TitleHeading>Change {a.displayName}</TitleHeading><p className="break-all font-mono text-small text-muted">{a.name}</p></header>
            {blocked ? <p role="status" className="rounded-md border border-warn bg-warn-soft p-2.5">{blocked} <Link to="/agents/$name" params={{ name }} className="text-accent-text underline">Back to the agent</Link></p>
              : <EditForm key={`${a.name}-${round}`} a={a} refocus={round > 0} onReload={() => setRound((r) => r + 1)} />}
          </>}
        </DetailGate>
      </DetailPage>
    </Shell>
  );
}
