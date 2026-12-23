// What is special to an agent page: the banner lines, the stop history, the facts. Pure, so `node --test` runs it.
import type { AgentView } from "./agents.ts"; // relative with .ts: node --test cannot resolve the @/ alias
import { secondsBetween, stateText, utcTime } from "./agents.ts";

export const agentPath = (name: string) => `/agents/${encodeURIComponent(name)}`;

// A person can use an agent's controls (keys, scope, consent) only while it is active and agents are switched on.
export const agentUsable = (a: Pick<AgentView, "state">, enabled: boolean) => a.state === "active" && enabled;

// Section 2, the problem banners of an agent, most serious first. Each says what is wrong and what it means.
export function agentBanners(a: AgentView): string[] {
  const out: string[] = [];
  if (a.state === "stopping") {
    if (a.stopNotConfirmedAt) out.push(`The stop is not confirmed on every gateway after 60 seconds (since ${utcTime(a.stopNotConfirmedAt)}). The steps are repeated until every gateway confirms. Until then a call can still be accepted. Ask your administrator to check the alert “stop not confirmed” and the controllers.`);
    if (a.stopUnlisted) out.push("The stop list is full (1,000 agents). The keys are deleted, but the stop is not complete until there is room on the list.");
    if (!a.stopNotConfirmedAt) out.push(`Stopping since ${a.stopRequestedAt ? utcTime(a.stopRequestedAt) : "a moment ago"}. The keys are being deleted. The agent is shown as Stopped only after every gateway has confirmed the stop. Until then a call can still be accepted.`);
  }
  if (a.orphanedAt) {
    out.push(`The owner of this agent left on ${utcTime(a.orphanedAt)}. ${a.state === "active" || a.state === "pending"
      ? "The agent keeps working for a limited time (the Helm value agents.orphanDays, 7 by default). Then it is stopped. An admin can move it to a new owner."
      : `The agent is now ${stateText[a.state].toLowerCase()}.`}`);
  }
  if (a.state === "pending") out.push("The service account of this agent is not ready yet. Keys can be made when the state is Active.");
  return out;
}

// The state word of the header, and the tone of its dot: active is good, a stop in progress needs a look, stopped is plain.
export type Tone = "ok" | "warn" | "plain";
export const stateTone = (s: AgentView["state"]): Tone => (s === "active" ? "ok" : s === "stopped" ? "plain" : "warn");

// "Calls as": a person's agent acts as its owner; an itself-mode agent acts as its own service account.
export const callsAs = (a: Pick<AgentView, "mode" | "owner" | "identity">) =>
  a.mode === "itself" ? { text: a.identity ?? "", serviceAccount: true } : { text: `${a.owner} (its owner, with the owner's access)`, serviceAccount: false };

// Section 8: what happened to the agent, oldest first, from the console's own record. Only the latest stop is kept.
export type HistoryRow = { at: string; text: string };
export function agentHistory(a: AgentView): HistoryRow[] {
  const rows: HistoryRow[] = [{ at: a.created, text: a.createdBy ? `Created by ${a.createdBy}.` : "Created." }];
  if (a.orphanedAt) rows.push({ at: a.orphanedAt, text: "The owner left. The agent was marked orphaned." });
  if (a.stopRequestedAt) rows.push({ at: a.stopRequestedAt, text: "Stop requested. The keys are deleted first." });
  if (a.stopNotConfirmedAt) rows.push({ at: a.stopNotConfirmedAt, text: "Not confirmed on every gateway after 60 seconds. The steps are repeated until every gateway confirms." });
  if (a.stoppedAt) rows.push({ at: a.stoppedAt, text: `Stopped: confirmed on every gateway${a.stopRequestedAt ? ` ${secondsBetween(a.stopRequestedAt, a.stoppedAt)} seconds after the request (measured)` : ""}. The keys stay deleted. Start gives the agent new keys.` });
  return rows.sort((x, y) => x.at.localeCompare(y.at));
}

// The evidence file exists once a stop was requested; only an admin who may act on the agent gets it, and the audit store must be on.
export const evidenceAvailable = (a: AgentView, admin: boolean) => admin && (a.state === "stopping" || a.state === "stopped");
export const evidenceHref = (name: string) => `/api/evidence/agent-stop/${encodeURIComponent(name)}.zip`;
export const evidenceText = "Times of each step, the confirmation of each gateway, and the calls with the agent's name after the request (accepted and refused), counted. A call with a key that was already deleted is not in it. It needs evidence to be switched on.";

// ---- Last use and tools used (issue 407). The answer of the summary endpoint; the path is in routes/agent-detail.tsx. ----

export type AgentUse = { name: string; lastUsed: string | null; calls: number; refused: number; tools: { server: string; tool: string; calls: number }[]; toolsMore: number };
// available: false when the console has no audit trail. summary: false when the usage summary table does not exist yet, so the tools are unknown (last use is still known).
export type AgentUseAnswer = { available: boolean; summary: boolean; countedSince?: string; days: number; agents: AgentUse[] };

// "crm · read_contact"
export const toolLabel = (t: { server: string; tool: string }) => (t.server ? `${t.server} · ${t.tool}` : t.tool);

// The tool counts have no backfill: they start on the day the console created its usage summary. When that day is inside the
// period, a count of zero or a short list is not the whole period, and the page says from which day it counts.
export function countedSinceNote(countedSince: string | undefined, days: number, now: Date): string | null {
  if (!countedSince) return null;
  const first = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() - (days - 1))).toISOString().slice(0, 10);
  return countedSince > first ? `The tools are counted since ${countedSince}, the day the console began to count them.` : null;
}

// The last use of an agent and where it comes from. The audit trail has the newest call with the agent's name; without an
// answer (no audit trail, or no call with the name) the newest use of the agent's keys that still exist is the fallback, as in
// the Agents list. The page says which, because they are not the same record.
export type LastUse = { at: string; source: "audit" | "keys" };
export const lastUseSourceText = { audit: "the newest call with the agent's name, from the audit trail", keys: "the newest use of a key of this agent that still exists" } as const;
export function lastUse(use: { lastUsed: string | null } | undefined, keys: { lastUsed: string | null }[] | undefined): LastUse | null {
  if (use?.lastUsed) return { at: use.lastUsed, source: "audit" };
  const k = (keys ?? []).reduce<string | null>((m, x) => (x.lastUsed && (m === null || Date.parse(x.lastUsed) > Date.parse(m)) ? x.lastUsed : m), null); // by instant: the offsets of the times may differ
  return k ? { at: k, source: "keys" } : null;
}
