import { ApiError, ATTENTION_STALE, useConfig, useConnections, useMe, useModels, useMyAccess, useRequests, useRules, useServers } from "@/api";
import { sortItems, type Area, type AttentionItem, type Kind, type Severity } from "@/lib/overview";
import type { KeyView } from "@/routes/keys";
import {
  useAgentList, useAdminBudgets, useAllKeys, useDependencies, useHeldAddresses, useIsAdmin, useOwnKeys, useUnfinishedApps, useUnfinishedModels,
} from "@/lib/overview-data";

export type { AttentionItem, Area, Kind, SectionId, Severity } from "@/lib/overview";

// What needs the signed-in person, in one list (issue #507). The Overview strip, the menu badges (#493) and the cards'
// status words all read this list, so their counts agree. One item per kind and severity; `count` is the objects in it.
// Who sees what: an admin sees every source; an approver also the server requests that wait; everyone sees the problems of
// their own models and tools, connections, keys and agents. A person who is not an admin never triggers an admin endpoint.
//   fails  a model, server, part of Ambit, agent stop, connection or access rule that is not working
//   waits  a server request, changed tools, an unfinished add, an agent without an owner, a change that is not applied
//   soon   a key (agent, service account or the person's own) that stops within 7 days
//   near   a budget at 80% or more of a group limit for the day, week or month, or of a personal daily limit (a budget the gateway has no room for is in "fails")

type Text = [one: string, many: string]; // "{n}" is the count
const KIND: Record<Kind, { area: Area; severity: Severity; path: string; text: Text; words: Text }> = {
  health: { area: "health", severity: "fails", path: "/settings/dependencies", text: ["A part of Ambit is not answering", "{n} parts of Ambit are not answering"], words: ["1 not answering", "{n} not answering"] },
  model: { area: "models", severity: "fails", path: "/models", text: ["A model is not working", "{n} models are not working"], words: ["1 need attention", "{n} need attention"] },
  server: { area: "servers", severity: "fails", path: "/servers", text: ["An MCP server is not ready", "{n} MCP servers are not ready"], words: ["1 not ready", "{n} not ready"] },
  "server-tools": { area: "servers", severity: "waits", path: "/servers", text: ["An MCP server has changed tools; the gateway hides them until you approve them again", "{n} MCP servers have changed tools; the gateway hides them until you approve them again"], words: ["1 with changed tools", "{n} with changed tools"] },
  request: { area: "servers", severity: "waits", path: "/servers", text: ["An MCP server request waits for an approver", "{n} MCP server requests wait for an approver"], words: ["1 request waiting for an approver", "{n} requests waiting for an approver"] },
  held: { area: "offboarding", severity: "waits", path: "/settings/offboarding", text: ["An email address is on hold for an admin's decision", "{n} email addresses are on hold for an admin's decision"], words: ["1 address on hold", "{n} addresses on hold"] },
  unfinished: { area: "models", severity: "waits", path: "/models", text: ["A model was not added completely", "{n} models were not added completely"], words: ["1 not finished", "{n} not finished"] },
  "unfinished-app": { area: "servers", severity: "waits", path: "/settings/apps", text: ["An app was not added completely", "{n} apps were not added completely"], words: ["1 not finished", "{n} not finished"] },
  agent: { area: "agents", severity: "fails", path: "/agents", text: ["An agent's stop is not confirmed by every gateway", "{n} agents' stops are not confirmed by every gateway"], words: ["1 stop not confirmed", "{n} stops not confirmed"] },
  "agent-orphan": { area: "agents", severity: "waits", path: "/agents", text: ["An agent has lost its owner", "{n} agents have lost their owner"], words: ["1 without an owner", "{n} without an owner"] },
  connection: { area: "agents", severity: "fails", path: "/connections", text: ["One of your connections is broken; your agent cannot use it until you reconnect", "{n} of your connections are broken; your agent cannot use them until you reconnect"], words: ["1 broken", "{n} broken"] },
  "key-agent": { area: "agents", severity: "soon", path: "/agents", text: ["An agent key stops within 7 days", "{n} agent keys stop within 7 days"], words: ["1 key stops soon", "{n} keys stop soon"] },
  "key-service": { area: "agents", severity: "soon", path: "/settings/service-accounts", text: ["A service account key stops within 7 days", "{n} service account keys stop within 7 days"], words: ["1 key stops soon", "{n} keys stop soon"] },
  "key-own": { area: "agents", severity: "soon", path: "/keys", text: ["One of your keys stops within 7 days", "{n} of your keys stop within 7 days"], words: ["1 key stops soon", "{n} keys stop soon"] },
  "budget-left-out": { area: "budgets", severity: "fails", path: "/budgets", text: ["A budget is not enforced: the gateway has no room for its limits", "{n} budgets are not enforced: the gateway has no room for their limits"], words: ["1 not enforced", "{n} not enforced"] },
  budget: { area: "budgets", severity: "near", path: "/budgets", text: ["A budget is at 80% or more of a limit", "{n} budgets are at 80% or more of a limit"], words: ["1 near its limit", "{n} near their limit"] },
  change: { area: "rules", severity: "waits", path: "/access-rules", text: ["An access change is not active yet", "{n} access changes are not active yet"], words: ["1 not active yet", "{n} not active yet"] },
  rule: { area: "rules", severity: "fails", path: "/access-rules", text: ["An access rule is not applied", "{n} access rules are not applied"], words: ["1 need attention", "{n} need attention"] },
};

// The keys of a key list. Array.isArray, because an answer that is a bare array has a `keys` method, not a list.
const keysOf = (l?: { keys?: KeyView[] }) => (Array.isArray(l?.keys) ? l!.keys : []);

const SERVICE_DOMAIN = "@svc.ambit.internal"; // the same rule as isServiceAccount in routes/keys.tsx

export type AttentionState = {
  items: AttentionItem[];
  pending: boolean; // a list the items are built from has not answered yet
  failed: string[]; // the lists that could not be read: an empty `items` is then not an all-clear
  retry: () => void;
};

// The list, plus whether it can be trusted: while a source is loading or after one failed, "nothing needs you" is unknown.
export const useAttention = (): AttentionItem[] => useAttentionState().items;

export function useAttentionState(): AttentionState {
  const meQuery = useMe();
  const me = meQuery.data;
  const role = me?.role;
  const admin = useIsAdmin();
  const fresh = { staleTime: ATTENTION_STALE };
  const rulesQ = useRules(fresh), modelsQ = useModels(fresh), serversQ = useServers(fresh), requestsQ = useRequests(fresh), accessQ = useMyAccess(fresh);
  const configQ = useConfig(), connsQ = useConnections(fresh), depsQ = useDependencies(), budgetsQ = useAdminBudgets(), allKeysQ = useAllKeys();
  const agentsQ = useAgentList(), ownKeysQ = useOwnKeys(), unfinishedModelsQ = useUnfinishedModels(), unfinishedAppsQ = useUnfinishedApps(), heldQ = useHeldAddresses();
  const rules = rulesQ.data ?? [];
  const models = modelsQ.data ?? [];
  const servers = serversQ.data ?? [];
  const requests = requestsQ.data ?? [];
  const access = accessQ.data;
  const config = configQ.data;
  const conns = connsQ.data ?? [];
  // A disabled query still returns what an earlier admin session cached in this tab, so admin data is read only for an admin.
  const adminList = <T,>(d: T[] | undefined): T[] => (admin && Array.isArray(d) ? d : []);
  const deps = adminList(depsQ.data);
  const budgets = adminList(budgetsQ.data);
  const allKeys = admin ? keysOf(allKeysQ.data) : [];
  const agents = agentsQ.data?.agents ?? [];
  const ownKeys = keysOf(ownKeysQ.data);
  const unfinishedModels = adminList(unfinishedModelsQ.data);
  const unfinishedApps = adminList(unfinishedAppsQ.data);
  const held = adminList(heldQ.data?.held);

  // The sources this person's list is built from. A query that is switched off (another role) is not waited for. 404: the
  // answer of an install without that part (no audit trail for budgets, no apps), not a failure.
  const approver = role === "approver";
  type Source = [name: string, q: { isPending: boolean; isError: boolean; fetchStatus: string; error: unknown; refetch: () => unknown }, on: boolean, ok404?: boolean];
  const sources: Source[] = [
    ["your account", meQuery, true], ["models", modelsQ, true], ["MCP servers", serversQ, true], ["your access", accessQ, true],
    ["connections", connsQ, true], ["agents", agentsQ, true], ["your keys", ownKeysQ, true],
    ["access rules", rulesQ, admin], ["server requests", requestsQ, admin || approver], ["settings", configQ, admin],
    ["dependencies", depsQ, admin], ["budgets", budgetsQ, admin, true], ["all keys", allKeysQ, admin],
    ["unfinished models", unfinishedModelsQ, admin, true], ["unfinished apps", unfinishedAppsQ, admin, true],
    ["held addresses", heldQ, admin],
  ];
  const live = sources.filter(([, , on]) => on);
  const notFound = (e: unknown) => e instanceof ApiError && e.status === 404;
  const failedSources = live.filter(([, q, , ok404]) => q.isError && !(ok404 && notFound(q.error)));
  const pending = live.some(([, q]) => q.isPending && q.fetchStatus !== "idle");
  const failed = failedSources.map(([name]) => name);
  const retry = () => failedSources.forEach(([, q]) => q.refetch());

  const items: AttentionItem[] = [];
  const add = (kind: Kind, names: string[], severity: Severity = KIND[kind].severity) => {
    if (names.length === 0) return;
    const k = KIND[kind], n = names.length;
    const [one, many] = k.text, [wone, wmany] = k.words;
    items.push({ kind, area: k.area, severity, path: k.path, count: n, names,
      line: n === 1 ? one : many.replace("{n}", String(n)), words: n === 1 ? wone : wmany.replace("{n}", String(n)), cta: n === 1 ? "Open" : `Review ${n}` });
  };
  const label = (x: { displayName?: string; name: string }) => x.displayName || x.name;

  // A person who is not an admin sees the models and servers their rules give them, not the whole list.
  const mine = <T extends { name: string }>(all: T[], names: string[] | undefined) => (admin ? all : all.filter((x) => names?.includes(x.name)));
  add("health", deps.filter((d) => !d.healthy).map((d) => d.name));
  add("model", mine(models, access?.models).filter((m) => m.ready !== "True").map(label));
  add("server", mine(servers, access?.servers?.map((s) => s.server)).filter((s) => s.ready !== "True").map(label));
  if (admin) add("server-tools", servers.filter((s) => s.changedTools.length > 0).map(label));
  if (admin || role === "approver") add("request", requests.filter((q) => !q.decision && !q.state && (admin || q.requestedBy !== me?.email)).map(label)); // an approver cannot decide their own request
  if (admin) add("held", held.map((h) => h.email));
  add("unfinished", unfinishedModels.map((u) => u.model ?? u.operation));
  add("unfinished-app", unfinishedApps.map((u) => u.app ?? u.operation));
  add("agent", agents.filter((a) => a.stopNotConfirmedAt && a.state !== "stopped").map(label));
  add("agent-orphan", agents.filter((a) => a.orphanedAt).map(label));
  add("connection", conns.filter((c) => c.state === "broken").map(label));
  if (admin) {
    const soon = allKeys.filter((k) => k.status === "stops-soon");
    add("key-agent", soon.filter((k) => k.agent).map((k) => k.agent!));
    add("key-service", soon.filter((k) => !k.agent && k.owner?.endsWith(SERVICE_DOMAIN)).map((k) => k.name));
  }
  add("key-own", ownKeys.filter((k) => k.status === "stops-soon" && !k.agent).map((k) => k.name));
  if (!admin) add("key-agent", ownKeys.filter((k) => k.status === "stops-soon" && k.agent).map((k) => k.agent!)); // an admin has them in the list of all keys
  // Near its limit: a group limit of the day, week or month window, or a personal daily limit, at 80% or more. The
  // personal daily case also reads the older day fields for the shapes that carry no limits list.
  const near = new Map<string, Set<string>>();
  const addNear = (group: string, window: string) => {
    if (!near.has(group)) near.set(group, new Set());
    near.get(group)!.add(window);
  };
  for (const b of budgets) {
    for (const l of b.limits ?? []) {
      if (l.per === "group" && (l.window === "day" || l.window === "week" || l.window === "month") && l.percent != null && l.percent >= 80) addNear(b.group, l.window);
      if (l.per === "person" && l.window === "day" && (l.users ?? []).some((u) => u.percent != null && u.percent >= 80)) addNear(b.group, "day");
    }
    const users = b.users ?? [];
    if ((b.userLimit && users.some((u) => u.used >= 0.8 * b.userLimit!))
      || (Number(b.userDollarLimit) > 0 && users.some((u) => u.spent >= 0.8 * Number(b.userDollarLimit)))) addNear(b.group, "day");
  }
  add("budget-left-out", budgets.filter((b) => b.ready === "False" && b.reason === "TooManyLimits").map((b) => b.group));
  if (near.size > 0) {
    const order = ["day", "week", "month"] as const;
    const word = { day: "daily", week: "weekly", month: "monthly" } as const;
    const present = order.filter((w) => [...near.values()].some((s) => s.has(w)));
    const shown = present.map((w) => word[w]);
    const phrase = shown.length === 1 ? shown[0] : shown.length === 2 ? `${shown[0]} or ${shown[1]}` : `${shown[0]}, ${shown[1]} or ${shown[2]}`;
    const names = [...near.keys()];
    const n = names.length;
    const k = KIND.budget;
    items.push({ kind: "budget", area: k.area, severity: k.severity, path: k.path, count: n, names,
      line: n === 1 ? `A budget is at 80% or more of its ${phrase} limit` : `${n} budgets are at 80% or more of their ${phrase} limit`,
      words: n === 1 ? k.words[0] : k.words[1].replace("{n}", String(n)), cta: n === 1 ? "Open" : `Review ${n}` });
  }
  if (admin && config?.pending) add("change", [config.pending.step || "pending"], config.pending.error ? "fails" : "waits");
  if (admin) add("rule", rules.filter((r) => r.ready !== "True").map(label));
  return { items: sortItems(items), pending, failed, retry };
}

// Personal keys of other people that stop within 7 days: a count only (owner decision), shown in the strip's footer for
// admins. Nothing here is an action for the admin, so it is not an item in the list above.
export function usePersonalKeysStopping(): number {
  const me = useMe().data;
  const keys = keysOf(useAllKeys().data);
  if (me?.role !== "admin") return 0;
  return keys.filter((k) => k.status === "stops-soon" && !k.agent && !k.owner?.endsWith(SERVICE_DOMAIN) && k.owner !== me.email).length;
}
