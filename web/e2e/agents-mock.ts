import { type Page, type Route } from "@playwright/test";

// The mocked console of agents.spec.ts and agent-detail.spec.ts (docs/agents.md, experimental). Every API answer is a mock
// (page.route) and the clock is fixed, so this needs no data: it runs against `npm run dev` with
// AMBIT_URL=http://localhost:5173 (use a dev server whose /api proxy does not point at a real console: every /api call
// is answered here, so none is proxied). Against a console (make test-ui) it first signs in as the bootstrap admin
// (AMBIT_ADMIN_PASSWORD). AMBIT_SCREENSHOTS_DIR writes the screens for docs/agents.md.
export const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
export const NOW = new Date("2026-11-25T10:00:00Z");

export type Agent = { stopRequestedAt?: string; stoppedAt?: string; stopUnlisted?: boolean; stopNotConfirmedAt?: string; orphanedAt?: string; name: string; displayName: string; owner: string; mode: "person" | "itself"; group?: string; identity?: string; platform: string;
  scope: string[]; connectionConsent: string[]; state: string; rev: number; version: string; created: string; createdBy: string; manageable: boolean };
export type Key = { id: string; name: string; prefix: string; scope: "mcp"; created: string; expires: string; until: string; lastUsed: string | null; status: string; stopsBecause: string;
  agent: string; sourceRanges?: string[] };

export const agent = (o: Partial<Agent> & { name: string }): Agent => ({
  displayName: o.name, owner: "user09@example.com", mode: "person", platform: "grok", scope: [], connectionConsent: [], state: "active", rev: 1, version: "u1.1",
  created: "2026-11-20T09:00:00Z", createdBy: "user09@example.com", manageable: true, ...o });
export const key = (o: Partial<Key> & { id: string; agent: string }): Key => ({
  name: "connector", prefix: "ambit_AbCdE", scope: "mcp", created: "2026-11-20T09:00:00Z", expires: "2027-02-18T09:00:00Z", until: "2027-02-18T09:00:00Z",
  lastUsed: null, status: "active", stopsBecause: "end-date", ...o });

export const servers = [
  { name: "crm", displayName: "CRM", image: "", url: "", connection: "", transport: "streamable-http", ready: "True", message: "", tools: [{ name: "read_contact" }, { name: "update_contact" }], rules: [], changedTools: [], toolPinningOff: false },
  { name: "wiki", displayName: "Wiki", image: "", url: "", connection: "", transport: "streamable-http", ready: "True", message: "", tools: [{ name: "search" }], rules: [], changedTools: [], toolPinningOff: false },
];
export const call = (time: string, extra: Record<string, unknown> = {}) => ({
  time, email: "user09@example.com", route: "ambit/mcp", method: "tools/call", server: "crm", tool: "read_contact", model: "", status: "200", error: "",
  callId: `call-${time}`, inputTokens: 0, outputTokens: 0, router: "", label: "", labelReason: "", ...extra });
export const agentCall = (time: string, extra: Record<string, unknown> = {}) => call(time, {
  agent: "grok-bot-x7k2pq", agentMode: "person", agentOwnerAtIssue: "user09@example.com", agentOwnerNow: "user09@example.com", platformDeclared: "grok", ingress: "private", ...extra });

export type Setup = { confirmAfter?: number; startError?: string; connections?: object[]; saMaxDays?: number; keyDelayMs?: number; maxDays?: number; role?: "admin" | "viewer"; agents?: Agent[]; keys?: Key[]; enabled?: boolean; lastUsedAvailable?: boolean; calls?: object[]; auditError?: string;
  // The summary of last use and tools used (GET /api/usage/agents, issue 407): the agents it has, or an error status; useDelayMs holds the answer back.
  use?: { name: string; lastUsed: string | null; calls: number; refused?: number; tools: { server: string; tool: string; calls: number }[]; toolsMore: number }[]; useAvailable?: boolean; useSummary?: boolean; useSince?: string; useStatus?: number; useDelayMs?: number;
  // The agent is gone for GET /api/agents/{name} once value is true (deleted while the page is open); oneStatus: every such read fails with it.
  drop?: { name: string; value: boolean }; oneStatus?: number;
  seen?: { method: string; path: string; search: string; body?: unknown }[] };

// A small stateful mock of the console: agents, their keys, the audit trail.
export async function setup(page: Page, o: Setup = {}) {
  await page.clock.setFixedTime(NOW);
  const role = o.role ?? "viewer";
  const email = role === "admin" ? "user10@example.com" : "user09@example.com";
  const agents = o.agents ?? [];
  const keys = o.keys ?? [];
  let polls = 0;
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  const settings = { enabled: o.enabled ?? true, maxTotal: 2000, maxPerPerson: 10, keyMaxDays: 90 };
  const keySettings = { enabled: true, inactivityDays: 30, maxDays: o.maxDays ?? 90, lastUsedAvailable: o.lastUsedAvailable ?? true };
  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const u = new URL(req.url());
    const p = u.pathname;
    const m = req.method();
    o.seen?.push({ method: m, path: p, search: u.search, body: req.postDataJSON() });
    if (p === "/api/me") return json(route, { email, name: email.split("@")[0], role, groups: ["eng"], bootstrap: false });
    if (p === "/api/config") return json(route, { mode: "direct", accessMode: "enforce" });
    if (p === "/api/settings/keys") return json(route, keySettings);
    if (p === "/api/admin/service-accounts") return json(route, { settings: { enabled: true, maxDays: o.saMaxDays ?? 90 }, accounts: [], urls: {} });
    if (p === "/api/connections") return json(route, o.connections ?? [
      { name: "slack", displayName: "Slack", state: "connected", revocable: true, connectURL: "/auth/connect/slack", servers: ["chat"] },
      { name: "jira", displayName: "Jira", state: "not-connected", revocable: false, connectURL: "/auth/connect/jira", servers: ["tickets"] }]);
    if (p === "/api/servers") return json(route, servers);
    if (p === "/api/groups") return json(route, [{ name: "ops", source: "rules" }]);
    if (p === "/api/keys" || p === "/api/admin/keys") return json(route, { settings: keySettings, keys, urls: { llm: "https://llm.example.com", mcp: "https://mcp.example.com/mcp" } });
    if (p === "/api/agents" && m === "GET") return json(route, { agents: role === "admin" ? agents : agents.filter((a) => a.owner === email), settings });
    if (p === "/api/agents" && m === "POST") {
      const b = req.postDataJSON();
      const made = String(b.displayName).toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, ""); // the console makes the name
      const a = agent({ name: b.mode === "itself" ? made : "grok-bot-x7k2pq", displayName: b.displayName, platform: b.platform, scope: b.scope, mode: b.mode ?? "person",
        owner: b.owner || email, group: b.group, identity: b.mode === "itself" ? `${made}@svc.ambit.internal` : undefined, createdBy: email });
      agents.push(a);
      return json(route, a, 201);
    }
    if (p === "/api/usage/agents") {
      if (o.useDelayMs) await new Promise((r) => setTimeout(r, o.useDelayMs));
      if (o.useStatus) return json(route, { error: "the audit store (ClickHouse) did not answer" }, o.useStatus);
      return json(route, { available: o.useAvailable ?? true, summary: o.useSummary ?? true, countedSince: o.useSince ?? "2026-01-01", days: 30, agents: o.useAvailable === false ? [] : (o.use ?? []) });
    }
    const one = p.match(/^\/api\/agents\/([^/]+)$/);
    if (one) {
      if (m === "GET" && o.oneStatus) return json(route, { error: o.oneStatus === 403 ? "forbidden" : "the console had a problem" }, o.oneStatus);
      const a = agents.find((x) => x.name === one[1] && !(o.drop?.value && o.drop.name === x.name));
      if (!a) return json(route, { error: "no such agent" }, 404);
      if (m === "GET") {
        // a stop is confirmed after a few polls: the console reports Stopped only when every gateway confirmed
        if (a.state === "stopping" && !a.stopNotConfirmedAt && ++polls >= (o.confirmAfter ?? 2)) { a.state = "stopped"; a.stoppedAt = "2026-11-25T10:00:08Z"; }
        return json(route, { ...a, keys: keys.filter((k) => k.agent === a.name) });
      }
      if (m === "PATCH") {
        // like the console: a change must carry the version of the agent it was made from
        const { version, ...change } = req.postDataJSON();
        if (!version) return json(route, { error: "This request has no version of the agent. Reload the page and make your change again." }, 400);
        if (version !== a.version) return json(route, { error: "This agent was changed after you opened the form. Reload the page and make your change again." }, 409);
        Object.assign(a, change);
        a.version = `u1.${Number(a.version.split(".")[1]) + 1}`;
        return json(route, a);
      }
      if (m === "DELETE") { agents.splice(agents.indexOf(a), 1); return route.fulfill({ status: 204 }); }
    }
    const own = p.match(/^\/api\/agents\/([^/]+)\/owner$/);
    if (own && m === "PUT") { const a = agents.find((x) => x.name === own[1])!; a.owner = req.postDataJSON().owner; delete a.orphanedAt; return json(route, a); }
    const act = p.match(/^\/api\/agents\/([^/]+)\/(stop|start)$/);
    if (act && m === "POST") {
      const a = agents.find((x) => x.name === act[1]);
      if (!a) return json(route, { error: "no such agent" }, 404);
      if (act[2] === "stop") { a.state = "stopping"; a.stopRequestedAt = "2026-11-25T10:00:00Z"; polls = 0; keys.splice(0, keys.length, ...keys.filter((k) => k.agent !== a.name)); return json(route, a, 202); }
      if (o.startError) return json(route, { error: o.startError }, 409);
      a.state = "active"; delete a.stoppedAt; delete a.stopRequestedAt; return json(route, a);
    }
    const newKey = p.match(/^\/api\/agents\/([^/]+)\/keys$/);
    if (newKey && m === "POST") {
      const b = req.postDataJSON();
      if (o.keyDelayMs) await new Promise((r) => setTimeout(r, o.keyDelayMs));
      const k = key({ id: `k${keys.length + 1}`, agent: newKey[1], name: b.name, sourceRanges: b.sourceRanges?.length ? b.sourceRanges : undefined });
      keys.push(k);
      return json(route, { key: "ambit_SECRETSECRETSECRETSECRETSECRETSECRETSECRET1", view: k, urls: { mcp: "https://mcp.example.com/mcp" } }, 201);
    }
    const revoke = p.match(/^\/api\/(?:admin\/)?keys\/([^/]+)$/);
    if (revoke && m === "DELETE") { keys.splice(keys.findIndex((k) => k.id === revoke[1]), 1); return route.fulfill({ status: 204 }); }
    if (p === "/api/audit") {
      if (o.auditError) return json(route, { error: o.auditError }, 502);
      const q = u.searchParams;
      const hit = (c: Record<string, unknown>) => (!q.get("email") || c.email === q.get("email")) && (!q.get("agent") || c.agent === q.get("agent"))
        && (!q.get("platform_declared") || c.platformDeclared === q.get("platform_declared")) && (!q.get("ingress") || c.ingress === q.get("ingress"));
      return json(route, { calls: (o.calls ?? []).filter((c) => hit(c as Record<string, unknown>)), limited: false });
    }
    return json(route, []);
  });
}

export async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png`, fullPage: true });
}

