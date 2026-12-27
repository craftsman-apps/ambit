// Agents (docs/agents.md, experimental in 0.8.x). Pure helpers, so they run without a browser.

export type AgentMode = "person" | "itself";
export type AgentState = "pending" | "active" | "stopping" | "stopped" | "deleting";
export type AgentView = {
  name: string; displayName: string; owner: string; mode: AgentMode; group?: string; identity?: string;
  platform: string; scope: string[]; connectionConsent: string[]; state: AgentState; rev: number; version: string;
  created: string; createdBy: string; manageable: boolean;
  // The stop (docs/agents.md): measured by the console. Stopped only when every Gateway confirmed it.
  stopRequestedAt?: string; stoppedAt?: string; stopUnlisted?: boolean; stopNotConfirmedAt?: string; orphanedAt?: string;
};
export type AgentSettings = { enabled: boolean; maxTotal: number; maxPerPerson: number; keyMaxDays: number };

// The platform values the design lists. Any other lower-case word is kept and shown as given.
export const knownPlatforms: [string, string][] = [
  ["chatgpt", "ChatGPT"], ["claude-ai", "Claude.ai"], ["gemini-enterprise", "Gemini Enterprise"], ["copilot-studio", "Copilot Studio"],
  ["grok", "Grok Bot"], ["agentcore", "AWS AgentCore"], ["cloudflare", "Cloudflare Agents"], ["orca", "Orca"], ["other", "Other"],
];
export const PLATFORM_RE = /^[a-z0-9][a-z0-9._-]{0,39}$/;
export const NAME_RE = /^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$/;
export const platformText = (p: string) => knownPlatforms.find(([v]) => v === p)?.[1] ?? p;

export const stateText: Record<AgentState, string> = {
  pending: "Being set up", active: "Active", stopping: "Stopping", stopped: "Stopped", deleting: "Being deleted",
};

export const modeText = (m: AgentMode) => (m === "itself" ? "Itself (service account)" : "Person (acts as its owner)");

// "none", "2 servers, 1 tool". An empty scope lets the agent use no tool.
export function scopeSummary(scope: string[]): string {
  const servers = scope.filter((e) => !e.includes("/")).length;
  const tools = scope.length - servers;
  const part = (n: number, w: string) => `${n} ${w}${n === 1 ? "" : "s"}`;
  if (scope.length === 0) return "none";
  return [servers && part(servers, "server"), tools && part(tools, "tool")].filter(Boolean).join(", ");
}

// A new scope entry list from checkbox state: a whole-server entry replaces that server's tool entries.
export function toggleScope(scope: string[], entry: string): string[] {
  const server = entry.split("/")[0];
  if (scope.includes(entry)) return scope.filter((e) => e !== entry);
  const whole = !entry.includes("/");
  return [...scope.filter((e) => !whole || e.split("/")[0] !== server), entry];
}

// One CIDR per line or separated by commas or spaces; the console checks the ranges.
export const parseRanges = (text: string): string[] => text.split(/[\s,]+/).filter(Boolean);

// The newest use of any key of each agent, by instant (the offsets of the times may differ, so text order is wrong).
// A key list has no agent without a key.
export function lastUseByAgent(keys: { agent?: string; lastUsed: string | null }[]): Map<string, string> {
  const m = new Map<string, string>();
  for (const k of keys) if (k.agent && k.lastUsed && (!m.has(k.agent) || Date.parse(k.lastUsed) > Date.parse(m.get(k.agent)!))) m.set(k.agent, k.lastUsed);
  return m;
}

// The header the platform sends. Both forms are accepted by the gateway; the key is shown once.
export const headerLines = (key: string) => [`Authorization: Bearer ${key}`, `x-api-key: ${key}`];

// "2026-11-26 09:15:02 UTC"
export const utcTime = (iso: string) => `${new Date(iso).toISOString().replace("T", " ").slice(0, 19)} UTC`;
export const secondsBetween = (from: string, to: string) => Math.max(0, Math.round((Date.parse(to) - Date.parse(from)) / 1000));

// The connections an agent may use are names; the person's own connections are the choices.
export const toggleName = (list: string[], name: string) => (list.includes(name) ? list.filter((n) => n !== name) : [...list, name]);

// An agent needs a server in its own scope too, not only in its owner's AccessRules.
export const agentScopeNote = "Agents can use a server only when their own scope lists it.";
// Router state of the access rules page after a rule with a new server was saved (not in the address).
export const ruleSavedNewServer = "ruleSavedNewServer";
