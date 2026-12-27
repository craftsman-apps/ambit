// The person page (/people/<person ID>, admins only, issue 488): who a person is, what the access rules let them use and why, and
// what is theirs. The console records each opening, so the page never reads again by itself: a new opening is a new read.
import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { ApiError, getJSON, useMe, type PersonGrant, type PersonPageData } from "@/api";
import { DetailHeader, DetailPage, DetailSkeleton, Empty, ErrorWithRetry, Facts, linkClass, Problems, Section, TitleHeading } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { agentPath } from "@/lib/agent-detail";
import { agentScopeNote } from "@/lib/agents";
import { personBudgetsNote } from "@/lib/budgets";
import { BudgetNotes, Limit } from "@/routes/budgets";
import { day, scopeName, statusText } from "@/routes/keys";

const th = "py-1.5 pr-3 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const td = "py-1.5 pr-3 align-top [overflow-wrap:anywhere]";
const stateText = { active: "Active", held: "Held: an admin has to say who has this address now", offboarded: "Offboarded" };
const stateTone = { active: "True", held: "Unknown", offboarded: "False" };

export const grantText = (g: PersonGrant) => (g.via === "everyone" ? "everyone signed in" : g.via === "group" ? `group ${g.group}` : "this address") + (g.limited ? ", only with certain arguments" : "");

function Grants({ grants }: { grants: PersonGrant[] }) {
  return (
    <ul>
      {grants.map((g) => (
        <li key={`${g.rule} ${g.via} ${g.group ?? ""}`}>
          <Link to="/access-rules" search={{ rule: g.rule }} className={`font-mono ${linkClass}`}>{g.rule}</Link> <span className="text-muted">({grantText(g)})</span>
        </li>
      ))}
    </ul>
  );
}

// A table that scrolls sideways inside its own box, so the page does not at phone width.
function Table({ head, label, children }: { head: string[]; label: string; children: ReactNode }) {
  return (
    <div className="overflow-x-auto" tabIndex={0} role="region" aria-label={label}>
      <table className="w-full border-collapse text-body">
        <thead><tr className="border-b border-line">{head.map((h) => <th key={h} className={th}>{h}</th>)}</tr></thead>
        <tbody className="[&>tr]:border-b [&>tr]:border-line-soft">{children}</tbody>
      </table>
    </div>
  );
}

// The groups of one sign-in, with its date. Nothing when there was no such sign-in.
function Groups({ names, at, from }: { names: string[]; at: string | null; from: string }) {
  return at && <span className="block">{names.join(", ") || "none"} <span className="text-small text-muted">from {from} on {day(at)}</span></span>;
}

function Access({ p }: { p: PersonPageData }) {
  if (p.state !== "active") return <Empty>{p.state === "offboarded" ? "Nothing: this person is offboarded. The offboarding record shows what was done." : "Nothing while the address is held: sign-ins with it are refused."}</Empty>;
  if (p.models.length + p.servers.length === 0) return <Empty>No access rule includes this person.</Empty>;
  return (
    <div className="space-y-4">
      {p.models.length > 0 && (
        <Table label="Models" head={["Model", "Allowed by"]}>
          {p.models.map((m) => (
            <tr key={m.name} data-testid={`can-model-${m.name}`}>
              <td className={td}>{m.router ? <span className="font-mono">{m.name}</span> : <Link to="/models/$name" params={{ name: m.name }} className={`font-mono ${linkClass}`}>{m.name}</Link>}
                {m.router && <span className="block text-small text-muted">router</span>}</td>
              <td className={td}><Grants grants={m.grants} /></td>
            </tr>
          ))}
        </Table>
      )}
      {p.servers.length > 0 && (
        <Table label="MCP servers" head={["MCP server and tool", "Allowed by"]}>
          {p.servers.flatMap((s) => [
            ...(s.all.length > 0 ? [{ tool: "", grants: s.all }] : []),
            ...s.tools.map((t) => ({ tool: t.name, grants: t.grants })),
          ].map((row) => (
            <tr key={`${s.name}/${row.tool}`} data-testid={`can-server-${s.name}${row.tool && `-${row.tool}`}`}>
              <td className={td}><Link to="/servers/$name" params={{ name: s.name }} className={`font-mono ${linkClass}`}>{s.name}</Link>
                <span className="block text-small">{row.tool ? <span className="font-mono">{row.tool}</span> : "all tools, also tools it adds later"}</span></td>
              <td className={td}><Grants grants={row.grants} /></td>
            </tr>
          )))}
        </Table>
      )}
      <p className="text-small text-muted">A tool that waits for an admin's approval is refused until it is approved, whatever a rule says.</p>
    </div>
  );
}

function Body({ p }: { p: PersonPageData }) {
  const active = p.state === "active";
  const note = personBudgetsNote(p.budgetCountsMissing, p.budgets.length);
  return (
    <>
      <DetailHeader name={p.email} status={<Status ready={stateTone[p.state]} text={stateText[p.state]} />}
        actions={<Link to="/audit" search={{ person: p.person }} className={linkClass}>Audit of this person</Link>} />
      <Problems items={[
        ...(active && p.accessMode === "audit" ? ["Audit-only mode is on: the access rules are recorded and not enforced, so this person can use more than this list shows."] : []),
        ...(active && !p.accessMode ? ["Ambit cannot tell whether audit-only mode is on. In that mode the access rules are not enforced, so this person may be able to use more than this list shows."] : []),
        ...(active && p.earlierAgentGroups ? [`An agent that was connected earlier keeps the groups of its own sign-in${p.grantDays ? `, for up to ${p.grantDays} days` : " until its grant ends"}. This person may be able to use more than this list shows.`] : []),
        ...(active && p.rulesNotActive ? ["The last rule change is not active at the gateway. This person may be able to use more or less than this list shows."] : []),
        ...(active && !p.groupsAsOf && !p.oauthGroupsAsOf ? ["Ambit has no groups for this person from any sign-in. Rules for a group are not counted below."] : []),
      ]} />
      <Facts items={[
        ["Groups", p.groupsAsOf || p.oauthGroupsAsOf
          ? <span data-testid="person-groups">
              <Groups names={p.groups} at={p.groupsAsOf} from="the console sign-in" />
              <Groups names={p.oauthGroups} at={p.oauthGroupsAsOf} from="the sign-in for an app or agent" />
              <span className="block text-small text-muted">A change at the identity provider shows after the next sign-in.</span>
            </span>
          : <span data-testid="person-groups" className="text-muted">not known</span>],
      ]} />
      <Section id="access" title="What this person can use">
        <Access p={p} />
        {active && <p className="text-small text-muted" data-testid="agent-scope-note">{agentScopeNote} See <a href="#agents" className={linkClass}>this person's agents</a>.</p>}
      </Section>
      <Section id="keys" title="Keys">
        {p.keys.length === 0 ? <Empty>No key.</Empty> : (
          <Table label="Keys" head={["Name", "Starts with", "Scope", "Status", "Last used"]}>
            {p.keys.map((k) => (
              <tr key={k.id}>
                <td className={td}><Link to="/settings/keys" search={{ key: k.id }} className={linkClass}>{k.name}</Link></td>
                <td className={`${td} font-mono text-small`}>{k.prefix}</td>
                <td className={td}>{scopeName[k.scope]}</td>
                <td className={td}>{statusText(k)}</td>
                <td className={td}>{k.lastUsed ? day(k.lastUsed) : "not known"}</td>
              </tr>
            ))}
          </Table>
        )}
      </Section>
      <Section id="agents" title="Agents">
        {p.agents.length === 0 ? <Empty>No agent.</Empty> : (
          <Table label="Agents" head={["Agent", "Mode", "State", "Last used"]}>
            {p.agents.map((a) => (
              <tr key={a.name}>
                <td className={td}><Link to={agentPath(a.name)} className={linkClass}>{a.displayName || a.name}</Link></td>
                <td className={td}>{a.mode === "itself" ? "acts as itself" : "acts for this person"}</td>
                <td className={td}>{a.state}</td>
                <td className={td}>{!a.useKnown ? "not known" : a.lastUsed ? day(a.lastUsed) : "no call in the records"}</td>
              </tr>
            ))}
          </Table>
        )}
      </Section>
      <Section id="connections" title="App connections">
        {p.connections.length === 0 ? <Empty>No app is connected.</Empty> : (
          <Table label="App connections" head={["App", "Connected", "State"]}>
            {p.connections.map((c) => (
              <tr key={c.app}>
                <td className={td}><Link to="/settings/apps/$name" params={{ name: c.app }} className={linkClass}>{c.displayName || c.app}</Link></td>
                <td className={td}>{day(c.connectedAt)}</td>
                <td className={td}>{c.state === "broken" ? "Needs a new connection" : c.state}</td>
              </tr>
            ))}
          </Table>
        )}
      </Section>
      <Section id="budgets" title="Budgets">
        {note && <Empty>{note}</Empty>}
        {p.budgets.map((b) => (
          <div key={b.name} className="mb-4" data-testid={`budget-${b.name}`}>
            <div className="mb-1 flex flex-wrap items-center justify-between gap-3">
              <h3 className="min-w-0 break-all font-semibold"><Link to="/budgets" className={linkClass}>{b.name}</Link> <span className="text-small font-normal text-muted">group {b.group}</span></h3>
              <Status ready={b.ready} text={b.ready === "True" ? "Enforced" : undefined} />
            </div>
            <BudgetNotes b={b} />
            <ul className="divide-y divide-line-soft">
              {b.limits.map((l) => <Limit key={`${l.window}-${l.kind}-${l.per}`} l={l} missing={!!b.countsMissing} onePerson />)}
            </ul>
          </div>
        ))}
      </Section>
      {p.offboarding.length > 0 && (
        <Section id="offboarding" title="Offboarding record">
          {p.offboarding.map((o) => (
            <p key={o.at} className="mb-2">{day(o.at)}: {o.trigger}. {o.keysDeleted} keys deleted, {o.sessionsEnded} console sessions ended,
              {" "}{o.agentsStopRequested} agents told to stop, {o.gatewayBlocked ? "blocked at the gateway" : "not blocked at the gateway"}.
              {o.grants.length > 0 && <span className="block text-small text-muted">Apps: {o.grants.map((g) => `${g.connection} (${g.revokedAtProvider ? "revoked at the provider" : g.error || "not revoked at the provider"})`).join(", ")}</span>}</p>
          ))}
        </Section>
      )}
    </>
  );
}

export function PersonPage() {
  const { id } = useParams({ strict: false }) as { id: string };
  const role = useMe().data?.role;
  // Each read is one recorded opening: no read on focus, on reconnect or on a timer, and nothing kept for the next visit.
  const q = useQuery({
    queryKey: ["person", id], enabled: role === "admin", queryFn: () => getJSON<PersonPageData>(`/api/people/${encodeURIComponent(id)}`),
    retry: false, staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false, refetchOnReconnect: false,
  });
  const unknown = q.error instanceof ApiError && q.error.status === 404;
  return (
    <Shell crumb="Person">
      <DetailPage nav={q.data ? [["access", "Access"], ["keys", "Keys"], ["agents", "Agents"], ["connections", "Apps"], ["budgets", "Budgets"]] : []} ready={!!q.data}>
        {role && role !== "admin" ? <><TitleHeading>Person</TitleHeading><p role="alert">Only admins can see this page.</p></>
          : q.data ? <Body p={q.data} />
          : unknown ? <><TitleHeading>Person</TitleHeading><p role="alert">{q.error!.message}</p></>
          : q.isError ? <><TitleHeading>Person</TitleHeading><ErrorWithRetry error={q.error} onRetry={() => q.refetch()} /></>
          : <DetailSkeleton />}
      </DetailPage>
    </Shell>
  );
}
