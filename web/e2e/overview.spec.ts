import { expect, test, type Page, type Route } from "@playwright/test";
import { menu } from "./nav";

// The Overview (issue #507, "Tidy board"): the "Needs you" strip, the 7-day chart, six status cards, the setup list of a new
// install, and the person's own view for a viewer and an approver. Every /api call is answered here with made-up data
// (people at example.com), so these tests send nothing to a cluster and run against any console build:
//   cd web && npx vite --port 5198   (its /api proxy is never used: every call is answered below)
//   AMBIT_URL=http://localhost:5198 npx playwright test e2e/overview.spec.ts
// AMBIT_SCREENSHOTS_DIR writes the screens for docs/guides/console.md. Run only by file path, never by a bare word filter.

const WIDE = { width: 1280, height: 800 };
const TABLET = { width: 820, height: 1000 };
const PHONE = { width: 390, height: 844 };
const TODAY = new Date().toISOString().slice(0, 10);
const day = (back: number) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
const iso = (minAgo: number) => new Date(Date.now() - minAgo * 6e4).toISOString();

const model = (name: string, o: object = {}) => ({ name, displayName: name, model: "gpt-4o", provider: "OpenAI", allowedGroups: ["eng"], allowedUsers: [], allSignedIn: false, ready: "True", message: "", price: null, keySecret: "", consoleKey: true, ...o });
const server = (name: string, o: object = {}) => ({ name, displayName: name, image: "", url: "https://mcp.example.com", connection: "", transport: "streamable-http", ready: "True", message: "", tools: [], requestedBy: "", approvedBy: "", gitManaged: false, rules: ["eng"], changedTools: [], toolPinningOff: false, ...o });
const rule = (name: string, o: object = {}) => ({ name, displayName: name, groups: ["eng"], users: [], allSignedIn: false, models: ["gpt"], servers: [], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "admin@example.com", ...o });
const request = (name: string) => ({ name: `req-${name}`, serverName: name, displayName: name, image: "", url: "https://mcp.example.com", connection: "", transport: "streamable-http", reason: "Needed.", requestedBy: "user08@example.com", requestedAt: iso(60), decision: "", decidedBy: "", decidedAt: null, comment: "", pullRequest: "", state: "", note: "" });
const key = (id: string, o: object = {}) => ({ id, name: id, prefix: "ambit_ab", scope: "both", created: iso(9999), expires: iso(-9999), until: iso(-9999), owner: "user05@example.com", lastUsed: null, status: "active", stopsBecause: "end-date", ...o });
const agent = (name: string, o: object = {}) => ({ name, displayName: name, owner: "user10@example.com", mode: "person", platform: "other", scope: [], connectionConsent: [], state: "active", rev: 1, version: "u1.1", created: iso(9999), createdBy: "user10@example.com", manageable: true, ...o });
const limit = (window: string, kind: string, per: string, cap: number, used: number, percent: number) =>
  ({ window, kind, per, limit: cap, used, percent, resetsAt: iso(-600) });
const budget = (group: string, used: number, o: object = {}, limits?: object[]) => ({ name: group, group, groupLimit: 100, userLimit: null, groupUsed: used, users: [],
  groupDollarLimit: "", groupSpent: 0, limits: limits ?? [limit("day", "requests", "group", 100, used, used)], ready: "True", message: "", resetsAt: iso(-600), gitManaged: false, ...o });
const dep = (name: string, healthy: boolean) => ({ name, purpose: "p", mode: "required", whenDown: "w", healthy, detail: healthy ? "answers" : "no answer" });
const call = (n: number) => ({ time: iso(n * 7), email: `user0${n}@example.com`, method: "tools/call", server: "jira", tool: "create_issue", model: "", status: "403", error: "authorization failed", agent: "" });

type Day = { day: string; kind: "llm" | "mcp"; requests: number; refused: number; failed: number };
const figures = (daily: Day[]) => ({ requests: daily.reduce((n, d) => n + d.requests, 0), refused: daily.reduce((n, d) => n + d.refused, 0), failed: daily.reduce((n, d) => n + d.failed, 0), wouldRefuse: 0, inputTokens: 1000, outputTokens: 500, unpricedTokens: 120, cost: 12.34 });

// The state of the made-up console. A test changes it before it opens the page, or between two page loads.
type State = Record<string, any>;
const fresh = (): State => ({
  me: { email: "user10@example.com", name: "user10", role: "admin", groups: ["eng"], bootstrap: false },
  config: { mode: "direct", accessMode: "enforce", version: "0.7.0" },
  models: [model("gpt")], servers: [server("time")], rules: [rule("eng")], requests: [], held: [], connections: [], dependencies: [dep("Gateway", true), dep("ClickHouse", true)],
  budgets: [budget("eng", 10)], agents: [], adminKeys: [], ownKeys: [], unfinishedModels: [], unfinishedApps: [],
  access: { groups: ["eng"], models: ["gpt"], servers: [{ server: "time", allTools: true, tools: [], rules: ["eng"] }] },
  myBudget: { budgets: [], countsMissing: false },
  daily: [{ day: day(1), kind: "llm", requests: 80, refused: 2, failed: 1 }, { day: day(1), kind: "mcp", requests: 20, refused: 0, failed: 0 }, { day: TODAY, kind: "llm", requests: 30, refused: 1, failed: 0 }],
  previous: [{ day: day(8), kind: "llm", requests: 90, refused: 1, failed: 1 }],
  summaryStatus: 200, dependenciesStatus: 200, refused: [call(1), call(2)], guardTotal: 0, delay: 0,
});

// Every request the page made, to check what a viewer never asks.
async function mock(page: Page, s: State): Promise<string[]> {
  const seen: string[] = [];
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route(/\/(api|auth)\//, async (route) => {
    const u = new URL(route.request().url());
    const p = u.pathname;
    seen.push(p + u.search);
    if (s.delay) await new Promise((r) => setTimeout(r, s.delay));
    switch (p) {
      case "/api/me": return json(route, s.me);
      case "/api/config": return json(route, s.config);
      case "/api/models": return json(route, s.models);
      case "/api/servers": return json(route, s.servers);
      case "/api/access-rules": return json(route, s.rules);
      case "/api/server-requests": return json(route, s.requests);
      case "/api/people/held": return json(route, { held: s.held ?? [] });
      case "/api/connections": return s.connectionsStatus ? json(route, { error: "The connections could not be read." }, s.connectionsStatus) : json(route, s.connections);
      case "/api/me/access": return json(route, s.access);
      case "/api/me/budget": return json(route, s.myBudget);
      case "/api/dependencies": return s.dependenciesStatus === 200 ? json(route, s.dependencies) : json(route, { error: "The health check failed." }, s.dependenciesStatus);
      case "/api/budgets": return json(route, s.budgets);
      case "/api/agents": return json(route, { agents: s.agents, settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } });
      case "/api/admin/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: s.adminKeys });
      case "/api/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: s.ownKeys });
      case "/api/models/unfinished": return json(route, s.unfinishedModels);
      case "/api/apps/unfinished": return json(route, s.unfinishedApps);
      case "/api/usage/summary":
        if (s.summaryStatus !== 200) return json(route, { error: "The audit trail is not installed." }, s.summaryStatus);
        return json(route, { summary: true, from: day(6), to: s.summaryTo ?? day(-1), days: 7, unpricedModels: [], totals: figures(s.daily), daily: s.daily, previous: { totals: figures(s.previous), daily: s.previous } });
      case "/api/audit":
        if (u.searchParams.get("guard") === "any") return s.guardTotal === null ? json(route, { calls: [call(1)], total: null }) : json(route, { calls: [], total: s.guardTotal });
        return json(route, { calls: s.refused, total: s.refused.length });
      default: return json(route, p.startsWith("/api/") ? [] : {});
    }
  });
  return seen;
}

async function open(page: Page, s: State, size = WIDE) {
  await page.setViewportSize(size);
  const seen = await mock(page, s);
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
  await expect(page.getByTestId("needs-you").or(page.getByTestId("setup-list"))).toBeVisible();
  return seen;
}
const strip = (page: Page) => page.getByTestId("needs-you");
const card = (page: Page, id: string) => page.getByTestId(`card-${id}`);
const status = (page: Page, id: string) => card(page, id).getByTestId("card-status");
const noSideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);

// ---- Needs you: one test per source ----
// [name, kind, severity, severity word, how to break it, how to fix it, words in the line, the page its button opens, the card that says it]
type Source = [string, string, string, string, (s: State) => void, (s: State) => void, RegExp, string, string?];
const sources: Source[] = [
  ["a part of Ambit is down", "health", "fails", "Fails now", (s) => { s.dependencies = [dep("Gateway", false), dep("ClickHouse", true)]; }, (s) => { s.dependencies = [dep("Gateway", true)]; }, /A part of Ambit is not answering: Gateway/, "/settings/dependencies", "health"],
  ["a model that is not ready", "model", "fails", "Fails now", (s) => { s.models = [model("gpt", { ready: "False" })]; }, (s) => { s.models = [model("gpt")]; }, /A model is not working: gpt/, "/models", "models"],
  ["an MCP server that is not ready", "server", "fails", "Fails now", (s) => { s.servers = [server("time", { ready: "False" })]; }, (s) => { s.servers = [server("time")]; }, /An MCP server is not ready: time/, "/servers", "servers"],
  ["changed tools", "server-tools", "waits", "Waits for you", (s) => { s.servers = [server("time", { changedTools: ["a"] })]; }, (s) => { s.servers = [server("time")]; }, /An MCP server has changed tools.*: time/, "/servers", "servers"],
  ["a server request", "request", "waits", "Waits for you", (s) => { s.requests = [request("jira")]; }, (s) => { s.requests = []; }, /An MCP server request waits for an approver: jira/, "/servers", "servers"],
  ["a held address", "held", "waits", "Waits for you", (s) => { s.held = [{ email: "alice@example.com", source: "https://login.acme.test", subject: "u-new", knownSubject: "u-old", knownFirst: iso(600), knownLast: iso(10), at: iso(2), via: "oauth-sign-in", keys: 1, agents: 0, connections: 0, rules: [], windows: [], deciding: false, formerPerson: false }]; }, (s) => { s.held = []; }, /An email address is on hold for an admin's decision: alice@example.com/, "/settings/offboarding"],
  ["an unfinished model", "unfinished", "waits", "Waits for you", (s) => { s.unfinishedModels = [{ model: "claude", operation: "op1" }]; }, (s) => { s.unfinishedModels = []; }, /A model was not added completely: claude/, "/models", "models"],
  ["an unfinished app", "unfinished-app", "waits", "Waits for you", (s) => { s.unfinishedApps = [{ app: "github", operation: "op2" }]; }, (s) => { s.unfinishedApps = []; }, /An app was not added completely: github/, "/settings/apps", "servers"],
  ["an agent stop that is not confirmed", "agent", "fails", "Fails now", (s) => { s.agents = [agent("bot", { state: "stopping", stopNotConfirmedAt: iso(5) })]; }, (s) => { s.agents = [agent("bot", { state: "stopped" })]; }, /An agent's stop is not confirmed by every gateway: bot/, "/agents", "agents"],
  ["an agent without an owner", "agent-orphan", "waits", "Waits for you", (s) => { s.agents = [agent("bot", { orphanedAt: iso(30) })]; }, (s) => { s.agents = [agent("bot")]; }, /An agent has lost its owner: bot/, "/agents", "agents"],
  ["a broken connection", "connection", "fails", "Fails now", (s) => { s.connections = [{ name: "github", displayName: "GitHub", state: "broken", revocable: true, connectURL: "", servers: [] }]; }, (s) => { s.connections = []; }, /One of your connections is broken.*: GitHub/, "/connections", "agents"],
  ["an agent key that stops soon", "key-agent", "soon", "Stops soon", (s) => { s.adminKeys = [key("k1", { agent: "bot", status: "stops-soon" })]; }, (s) => { s.adminKeys = [key("k1", { agent: "bot" })]; }, /An agent key stops within 7 days: bot/, "/agents", "agents"],
  ["a service account key that stops soon", "key-service", "soon", "Stops soon", (s) => { s.adminKeys = [key("ci", { owner: "ci@svc.ambit.internal", status: "stops-soon" })]; }, (s) => { s.adminKeys = []; }, /A service account key stops within 7 days: ci/, "/settings/service-accounts", "agents"],
  ["the person's own key that stops soon", "key-own", "soon", "Stops soon", (s) => { s.ownKeys = [key("laptop", { owner: "user10@example.com", status: "stops-soon" })]; }, (s) => { s.ownKeys = []; }, /One of your keys stops within 7 days: laptop/, "/keys", "agents"],
  ["a budget near its limit", "budget", "near", "Near limit", (s) => { s.budgets = [budget("eng", 85)]; }, (s) => { s.budgets = [budget("eng", 10)]; }, /A budget is at 80% or more of its daily limit: eng/, "/budgets", "budgets"],
  ["a budget the gateway has no room for", "budget-left-out", "fails", "Fails now", (s) => { s.budgets = [{ ...budget("eng", 10), ready: "False", reason: "TooManyLimits" }]; }, (s) => { s.budgets = [budget("eng", 10)]; }, /A budget is not enforced: the gateway has no room for its limits: eng/, "/budgets", "budgets"],
  ["an access change that is not active", "change", "waits", "Waits for you", (s) => { s.config = { ...s.config, pending: { mode: "enforce", rulesVersion: "v2", step: "authorization" } }; }, (s) => { s.config = { mode: "direct", accessMode: "enforce" }; }, /An access change is not active yet: authorization/, "/access-rules"],
  ["an access rule that is not applied", "rule", "fails", "Fails now", (s) => { s.rules = [rule("eng", { ready: "False" })]; }, (s) => { s.rules = [rule("eng")]; }, /An access rule is not applied: eng/, "/access-rules"],
];

test.describe("Needs you: one line for each source", () => {
  for (const [name, kind, severity, word, breakIt, fix, words, to, area] of sources) {
    test(`${name}: appears with its words, severity and button, and goes when it is fixed`, async ({ page }) => {
      const s = fresh();
      breakIt(s);
      await open(page, s);
      const line = strip(page).getByTestId(`need-${kind}`);
      await expect(line).toBeVisible();
      await expect(line).toHaveText(words);
      await expect(line).toContainText(word);
      await expect(line).toHaveAttribute("data-severity", severity);
      await expect(line.getByRole("link")).toHaveAttribute("href", to);
      if (area) await expect(status(page, area)).toHaveText(severity === "fails" ? "Fails" : "Check");
      fix(s);
      await page.reload();
      await expect(strip(page)).toBeVisible();
      await expect(strip(page).getByTestId(`need-${kind}`)).toHaveCount(0);
      await expect(strip(page).getByTestId("needs-you-calm")).toHaveText("Nothing needs you.");
    });
  }
});

test("a calm day is one line, and every card says OK", async ({ page }) => {
  await open(page, fresh());
  await expect(strip(page).getByTestId("needs-you-calm")).toHaveText("Nothing needs you.");
  await expect(strip(page).getByRole("listitem")).toHaveCount(0);
  for (const id of ["health", "models", "servers", "refusals", "agents", "budgets"]) await expect(card(page, id)).toBeVisible();
  // Health, Models, MCP servers, Refusals and guard, Agents and keys (none yet), Budgets
  await expect(page.getByTestId("overview-cards").getByTestId("card-status")).toHaveText(["OK", "OK", "OK", "OK", "Empty", "OK"]);
});

// ---- The strip: grouping, order, cap ----

const many = (s: State) => {
  s.dependencies = [dep("Gateway", false), dep("ClickHouse", true)];
  s.models = [model("a", { ready: "False" }), model("b", { ready: "False" })];
  s.requests = [request("jira"), request("linear"), request("notion"), request("slack")];
  s.servers = [server("time", { changedTools: ["x"] })];
  s.budgets = [budget("eng", 90), budget("ops", 95)];
  s.adminKeys = [key("ci", { owner: "ci@svc.ambit.internal", status: "stops-soon" })];
  s.rules = [rule("eng", { ready: "False" })];
};

test("items of one kind share one line: up to 3 names, then 'and N more'; counts are items, not lines", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s);
  const line = strip(page).getByTestId("need-request");
  await expect(line).toHaveText(/4 MCP server requests wait for an approver: jira, linear, notion and 1 more/);
  await expect(line.getByRole("link")).toHaveText("Review 4");
  await expect(strip(page).getByTestId("needs-you-count")).toHaveText(String(1 + 2 + 4 + 1 + 2 + 1 + 1)); // 12 items
});

test("the order is Fails now, Waits for you, Stops soon, Near limit; inside one severity a fixed kind order", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s);
  await strip(page).getByTestId("needs-you-toggle").click();
  const lines = strip(page).getByRole("listitem");
  await expect(lines).toHaveCount(7);
  const kinds = await lines.evaluateAll((l) => l.map((e) => e.getAttribute("data-testid")));
  expect(kinds).toEqual(["need-health", "need-model", "need-rule", "need-server-tools", "need-request", "need-key-service", "need-budget"]);
});

test("at most 5 lines; 'Show all' names what it hides, opens in place (aria-expanded) and 'Show fewer' closes it", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s);
  const lines = strip(page).getByRole("listitem");
  const toggle = strip(page).getByTestId("needs-you-toggle");
  await expect(lines).toHaveCount(5);
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(toggle).toHaveText("Show all 12 · 2 more lines: 1 Stops soon, 2 Near limit");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(toggle).toHaveText("Show fewer");
  await expect(lines).toHaveCount(7);
  await toggle.click();
  await expect(lines).toHaveCount(5);
});

test("'Show all' moves focus to the first new line, Tab goes on through the new lines, and 'Show fewer' keeps focus on its button (issue #528)", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s);
  const lines = strip(page).getByRole("listitem");
  const toggle = strip(page).getByTestId("needs-you-toggle");
  await toggle.focus();
  await page.keyboard.press("Enter");
  await expect(lines).toHaveCount(7);
  await expect(lines.nth(5).getByRole("link")).toBeFocused();
  await expect(strip(page).getByTestId("needs-you-live")).toHaveText("All 12 items are shown, 7 lines.");
  await page.keyboard.press("Tab");
  await expect(lines.nth(6).getByRole("link")).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(toggle).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(lines).toHaveCount(5);
  await expect(toggle).toBeFocused();
  await expect(strip(page).getByTestId("needs-you-live")).toHaveText("");
});

test("if only one line would be hidden it is shown, with no 'Show all'", async ({ page }) => {
  const s = fresh();
  many(s);
  s.budgets = [budget("eng", 10)]; // 6 lines: the sixth is shown instead of "Show all 1 more line"
  await open(page, s);
  await expect(strip(page).getByRole("listitem")).toHaveCount(6);
  await expect(strip(page).getByTestId("needs-you-toggle")).toHaveCount(0);
});

test("below 640 px the cap is 3 lines, and four lines are all shown", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s, PHONE);
  await expect(strip(page).getByRole("listitem")).toHaveCount(3);
  await expect(strip(page).getByTestId("needs-you-toggle")).toHaveText(/^Show all 12 · 4 more lines: /);
  s.rules = [rule("eng")]; s.servers = [server("time")]; s.adminKeys = []; // health, models, requests, budgets: four lines
  await page.reload();
  await expect(strip(page).getByRole("listitem")).toHaveCount(4);
  await expect(strip(page).getByTestId("needs-you-toggle")).toHaveCount(0);
});

test("personal keys that stop soon are a count in the footer for an admin, with no names", async ({ page }) => {
  const s = fresh();
  s.adminKeys = [key("a", { owner: "user05@example.com", status: "stops-soon" }), key("b", { owner: "user06@example.com", status: "stops-soon" })];
  await open(page, s);
  const footer = strip(page).getByTestId("needs-you-footer");
  await expect(footer).toContainText("2 personal keys of other people stop within 7 days");
  await expect(footer).not.toContainText("user05");
  await expect(strip(page).getByTestId("needs-you-calm")).toBeVisible(); // not an action: the strip stays calm
});

// ---- Roles ----

const adminOnly = ["/api/dependencies", "/api/budgets", "/api/admin/keys", "/api/usage/summary", "/api/models/unfinished", "/api/apps/unfinished", "/api/audit"];

test("a viewer never calls an admin endpoint, sees no Health card, budgets, refusals or chart, and gets their own areas", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, role: "viewer" };
  s.models = [model("gpt", { ready: "False" }), model("other")];
  s.requests = [request("jira")];
  s.access = { groups: ["eng"], models: ["gpt"], servers: [{ server: "time", allTools: true, tools: [], rules: ["eng"] }] };
  const seen = await open(page, s);
  await expect(page.getByTestId("card-models")).toBeVisible();
  for (const id of ["health", "budgets", "refusals", "chart"]) await expect(card(page, id)).toHaveCount(0);
  await expect(page.getByTestId("card-status")).toHaveCount(3);
  await expect(strip(page).getByTestId("need-model")).toContainText("A model is not working: gpt"); // their own model, not the other one
  await expect(strip(page).getByTestId("need-request")).toHaveCount(0);
  await expect(page.getByTestId("my-access")).toBeVisible();
  const asked = seen.filter((u) => adminOnly.some((p) => u.startsWith(p)) || u.includes("all=true"));
  expect(asked).toEqual([]);
});

test("an approver sees the requests that wait and the MCP servers card with the queue, and calls no admin endpoint", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, role: "approver" };
  s.requests = [request("jira"), request("linear")];
  const seen = await open(page, s);
  await expect(strip(page).getByTestId("need-request")).toContainText("2 MCP server requests wait for an approver: jira, linear");
  await expect(card(page, "servers")).toContainText("2 waiting for an approver");
  await expect(card(page, "health")).toHaveCount(0);
  expect(seen.filter((u) => adminOnly.some((p) => u.startsWith(p)) || u.includes("all=true"))).toEqual([]);
});

test("an admin asks for every agent and the admin endpoints", async ({ page }) => {
  const seen = await open(page, fresh());
  for (const p of ["/api/dependencies", "/api/budgets", "/api/admin/keys?lastUsed=false", "/api/usage/summary?period=7d&compare=true", "/api/agents?all=true"]) expect(seen.some((u) => u === p)).toBe(true);
});

test("a viewer sees problems of the models they may use by name only; a display name of someone else's model does not count", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, role: "viewer" };
  s.models = [model("prod", { ready: "True" }), model("other", { displayName: "prod", ready: "False" })];
  s.access = { groups: [], models: ["prod"], servers: [] };
  await open(page, s);
  await expect(strip(page).getByTestId("need-model")).toHaveCount(0);
});

test("an approver's own request is not theirs to decide; a viewer is warned about their own agent key", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, role: "approver" };
  s.requests = [{ ...request("jira"), requestedBy: "user10@example.com" }, request("linear")];
  s.ownKeys = [key("bot-key", { agent: "bot", status: "stops-soon" })];
  await open(page, s);
  await expect(strip(page).getByTestId("need-request")).toContainText("An MCP server request waits for an approver: linear");
  await expect(strip(page).getByTestId("need-key-agent")).toContainText("An agent key stops within 7 days: bot");
});

test("a budget counts as near its limit by a week group limit; a low person limit does not count", async ({ page }) => {
  const s = fresh();
  s.budgets = [budget("eng", 1, {}, [
    limit("day", "requests", "group", 100, 1, 1),
    limit("week", "dollars", "group", 100, 85, 85),
    { ...limit("month", "dollars", "person", 10, 0, 0), used: null, percent: null, users: [{ email: "a@example.com", used: 1, percent: 10 }] },
  ])];
  await open(page, s);
  const line = strip(page).getByTestId("need-budget");
  await expect(line).toContainText("A budget is at 80% or more of its weekly limit: eng");
  await expect(line).not.toContainText("monthly");
});

test("the menu does not ask for every list again at each click: a second page asks only for its own", async ({ page }) => {
  const s = fresh();
  const seen = await open(page, s);
  await menu(page).getByRole("button", { name: /^Govern/ }).click();
  await menu(page).getByRole("link", { name: /^Models/ }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Models" })).toBeVisible();
  for (const u of ["/api/admin/keys?lastUsed=false", "/api/budgets", "/api/apps/unfinished", "/api/connections", "/api/me/access"]) expect(seen.filter((x) => x === u)).toHaveLength(1);
});

test("a budget nobody used today (users: null in the answer) does not break the page", async ({ page }) => {
  const s = fresh();
  s.budgets = [{ ...budget("eng", 0), users: null, userLimit: 5 }, { name: "ml", group: "ml", groupLimit: 10, userLimit: null, groupDollarLimit: "", userDollarLimit: "" }];
  await open(page, s);
  await expect(strip(page).getByTestId("need-budget")).toHaveCount(0);
  await expect(card(page, "budgets").getByTestId("card-main")).toHaveText("2");
});

test("seven quiet days do not send an established install back to the setup list while something needs you", async ({ page }) => {
  const s = fresh();
  s.daily = []; s.previous = [];
  s.models = [model("gpt", { ready: "False" })];
  await open(page, s);
  await expect(page.getByTestId("setup-list")).toHaveCount(0);
  await expect(strip(page).getByTestId("need-model")).toBeVisible();
});

test("a list that cannot be read is not an all-clear: the strip names it and Retry reads it again", async ({ page }) => {
  test.setTimeout(45_000);
  const s = fresh();
  s.connectionsStatus = 500;
  await open(page, s);
  await expect(strip(page).getByTestId("needs-you-calm")).toHaveCount(0);
  // the shared lists retry three times (1, 2 and 4 seconds) before they count as failed
  await expect(strip(page).getByTestId("needs-you-failed")).toContainText("Some checks could not be read: connections", { timeout: 15_000 });
  s.connectionsStatus = 0;
  await strip(page).getByRole("button", { name: "Retry" }).click();
  await expect(strip(page).getByTestId("needs-you-calm")).toBeVisible();
  await expect(strip(page).getByTestId("needs-you-failed")).toHaveCount(0);
});

test("a budget counts as near its limit by a person's dollars too", async ({ page }) => {
  const s = fresh();
  s.budgets = [{ ...budget("eng", 1), userDollarLimit: "10", users: [{ email: "a@example.com", used: 1, spent: 9 }] }];
  await open(page, s);
  await expect(strip(page).getByTestId("need-budget")).toContainText("eng");
});

for (const [window, word] of [["day", "daily"], ["week", "weekly"], ["month", "monthly"]] as const) {
  test(`a budget counts as near its limit by a person's ${window} limit from the limits list at 80%`, async ({ page }) => {
    const s = fresh();
    s.budgets = [budget("eng", 1, {}, [
      { ...limit(window, "requests", "person", 10, 0, 0), used: null, percent: null, users: [{ email: "a@example.com", used: 8, percent: 80 }] },
    ])];
    await open(page, s);
    await expect(strip(page).getByTestId("need-budget")).toContainText(`A budget is at 80% or more of its ${word} limit: eng`);
  });
}

test("a person below 80% of a personal day, week or month limit, or near a per-minute limit, does not count", async ({ page }) => {
  const s = fresh();
  s.budgets = [budget("eng", 1, {}, [
    { ...limit("day", "requests", "person", 10, 0, 0), used: null, percent: null, users: [{ email: "a@example.com", used: 7, percent: 79 }] },
    { ...limit("week", "dollars", "person", 10, 0, 0), used: null, percent: null, users: [{ email: "a@example.com", used: 7.9, percent: 79 }] },
    { ...limit("month", "dollars", "person", 10, 0, 0), used: null, percent: null, users: [{ email: "a@example.com", used: 7.9, percent: 79 }] },
    { ...limit("minute", "requests", "person", 10, 0, 0), used: null, percent: null, users: [{ email: "a@example.com", used: 9, percent: 90 }] },
  ])];
  await open(page, s);
  await expect(strip(page).getByTestId("need-budget")).toHaveCount(0);
});

test("a budget near its limit is 'near' in the menu, not 'soon'", async ({ page }) => {
  const s = fresh();
  s.budgets = [budget("eng", 85)];
  await open(page, s);
  await menu(page).getByRole("button", { name: /^Govern/ }).click();
  await expect(menu(page).getByRole("link", { name: /^Budgets/ })).toContainText("1 near");
});

test("the servers caption of an approver does not count their own request", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, role: "approver" };
  s.requests = [{ ...request("jira"), requestedBy: "user10@example.com" }, request("linear")];
  await open(page, s);
  await expect(card(page, "servers")).toContainText("1 waiting for an approver");
});

test("a card with more than 4 rows says how many more there are", async ({ page }) => {
  const s = fresh();
  s.agents = [agent("a", { state: "stopping", stopNotConfirmedAt: iso(5) }), agent("b", { orphanedAt: iso(30) })];
  s.connections = [{ name: "github", displayName: "GitHub", state: "broken", revocable: true, connectURL: "", servers: [] }];
  s.adminKeys = [key("k1", { agent: "a", status: "stops-soon" }), key("ci", { owner: "ci@svc.ambit.internal", status: "stops-soon" })];
  s.ownKeys = [key("laptop", { owner: "user10@example.com", status: "stops-soon" })];
  await open(page, s);
  const rows = card(page, "agents").getByTestId("card-row");
  await expect(rows).toHaveCount(4);
  await expect(rows.last()).toHaveText("and 3 more");
});

test("the guard row says '1+' when the count could not be made but a call was found", async ({ page }) => {
  const s = fresh();
  s.guardTotal = null;
  await open(page, s);
  await expect(card(page, "refusals")).toContainText("1+ calls changed by the prompt guard (24 h)");
});

test("the chart's last day is the day before the answer's `to`, not the browser's clock", async ({ page }) => {
  const s = fresh();
  s.summaryTo = day(0); // the summary ends yesterday (to is not included)
  await open(page, s);
  await expect(page.getByTestId(`chart-day-${day(1)}`)).toContainText("so far");
  await expect(page.getByTestId(`chart-day-${TODAY}`)).toHaveCount(0);
});

test("390 px dark: a budget near its monthly limit names the window, stays readable and has no sideways scroll", async ({ page }) => {
  const s = fresh();
  s.budgets = [budget("eng", 10, {}, [limit("month", "dollars", "group", 500, 450, 90)])];
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  await open(page, s, PHONE);
  const line = strip(page).getByTestId("need-budget");
  await expect(line).toContainText("A budget is at 80% or more of its monthly limit: eng");
  await expect(line).toHaveAttribute("data-severity", "near");
  expect(await noSideways(page)).toBe(true);
  const [fg, bg] = await line.evaluate((e) => [getComputedStyle(e).color, getComputedStyle(document.body).backgroundColor]);
  expect(fg).not.toBe(bg);
});

// ---- Menu badges read the same list ----

test("the menu badges add up to the strip's count", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s);
  const total = Number(await strip(page).getByTestId("needs-you-count").innerText());
  let sum = 0;
  for (const name of ["Govern", "Evidence", "You", "Settings"]) {
    const label = (await menu(page).getByRole("button", { name: new RegExp(`^${name}`) }).textContent()) ?? "";
    sum += Number(/(\d+) things? needs? you/.exec(label)?.[1] ?? 0);
  }
  expect(sum).toBe(total);
});

// ---- Cards ----

test("a card's status word is the worst item of its area; fine cards say OK, an empty area says Empty", async ({ page }) => {
  const s = fresh();
  s.models = [model("gpt", { ready: "False" })];
  s.servers = [server("time", { changedTools: ["x"] })];
  s.budgets = [];
  await open(page, s);
  await expect(status(page, "models")).toHaveText("Fails");
  await expect(status(page, "servers")).toHaveText("Check");
  await expect(status(page, "budgets")).toHaveText("Empty");
  await expect(status(page, "health")).toHaveText("OK");
  await expect(card(page, "models").getByTestId("card-rows")).toContainText("1 need attention");
});

for (const [name, size] of [["1280", WIDE], ["820", TABLET]] as const) {
  test(`the six cards of a row have the same height at ${name} px, with one card full of rows`, async ({ page }) => {
    const s = fresh();
    s.models = [model("a", { ready: "False" }), model("b", { ready: "False" })];
    s.servers = [server("a", { ready: "False" }), server("b", { changedTools: ["x"] })];
    s.requests = [request("jira")];
    s.refused = [call(1), call(2), call(3), call(4), call(5)];
    s.guardTotal = 3;
    await open(page, s, size);
    await expect(card(page, "refusals").getByTestId("card-row")).toHaveCount(4); // the cap: 4 rows at most
    const boxes = await page.getByTestId("overview-cards").locator("> section").evaluateAll((els) => els.map((e) => { const r = e.getBoundingClientRect(); return { top: Math.round(r.top), h: Math.round(r.height), w: Math.round(r.width) }; }));
    expect(boxes).toHaveLength(6);
    const rows = new Map<number, number[]>();
    for (const b of boxes) rows.set(b.top, [...(rows.get(b.top) ?? []), b.h]);
    expect(rows.size).toBe(size === WIDE ? 2 : 3);
    for (const hs of rows.values()) expect(new Set(hs).size).toBe(1);
    expect(new Set(boxes.map((b) => b.w)).size).toBe(1); // one width
  });
}

test("the Refusals card lists the newest refused calls, the guard count, and asks Audit with outcome=refused", async ({ page }) => {
  const s = fresh();
  s.guardTotal = 2;
  const seen = await open(page, s);
  const c = card(page, "refusals");
  await expect(c.getByTestId("card-main")).toHaveText("2");
  await expect(c.getByTestId("card-row").first()).toContainText("user01@example.com · jira/create_issue ·");
  await expect(c).toContainText("2 calls changed by the prompt guard (24 h)");
  await expect(c.getByRole("link", { name: "Audit" })).toHaveAttribute("href", /\/audit\?outcome=refused/);
  expect(seen.some((u) => /^\/api\/audit\?outcome=refused&limit=5/.test(u))).toBe(true);
  expect(seen.some((u) => /^\/api\/audit\?guard=any&limit=1/.test(u))).toBe(true);
});

test("the Refusals card is not coloured by access-rule problems; it says Check when refused calls rose 25% over the 7 days before", async ({ page }) => {
  const s = fresh();
  s.rules = [rule("eng", { ready: "False" })];
  await open(page, s);
  await expect(status(page, "refusals")).toHaveText("OK");
  s.daily = [{ day: day(1), kind: "llm", requests: 100, refused: 20, failed: 0 }];
  s.previous = [{ day: day(8), kind: "llm", requests: 100, refused: 10, failed: 0 }];
  await page.reload();
  await expect(status(page, "refusals")).toHaveText("Check");
  // The number is 24 hours and the word is the 7-day trend: the card says so (issue #531).
  await expect(card(page, "refusals").getByTestId("refusals-trend")).toHaveText("Check: 20 in the last 7 days, 10 in the 7 days before");
});

test("the Refusals card shows no status word when the usage summary failed or is not ready (a guessed OK is worse)", async ({ page }) => {
  const s = fresh();
  s.summaryStatus = 500;
  await open(page, s);
  await expect(card(page, "refusals").getByTestId("card-main")).toHaveText("2");
  await expect(status(page, "refusals")).toHaveCount(0);
  await expect(card(page, "refusals").getByTestId("refusals-trend")).toHaveCount(0);
  s.summaryStatus = 200;
  await page.reload();
  await expect(status(page, "refusals")).toHaveText("OK");
});

test("the Health card counts the parts that answer and names the ones that do not", async ({ page }) => {
  const s = fresh();
  s.dependencies = [dep("Gateway", false), dep("ClickHouse", true), dep("Valkey", true)];
  await open(page, s);
  await expect(card(page, "health").getByTestId("card-main")).toHaveText("2 of 3");
  await expect(card(page, "health").getByTestId("card-row")).toContainText("Gateway · no answer");
});

// ---- The 7-day chart ----

test("the chart has seven bars, one per UTC day; each bar is the day's sum of the same endpoint as Usage; today says 'so far'", async ({ page }) => {
  const s = fresh();
  s.daily = [
    { day: day(6), kind: "llm", requests: 10, refused: 0, failed: 0 }, { day: day(5), kind: "llm", requests: 20, refused: 0, failed: 0 }, { day: day(5), kind: "mcp", requests: 5, refused: 0, failed: 0 },
    { day: day(1), kind: "llm", requests: 80, refused: 0, failed: 1 }, { day: day(1), kind: "mcp", requests: 20, refused: 0, failed: 0 }, { day: TODAY, kind: "mcp", requests: 7, refused: 0, failed: 0 },
  ];
  await open(page, s);
  const bars = page.getByTestId("chart-bars").getByRole("listitem");
  await expect(bars).toHaveCount(7);
  const got = await bars.evaluateAll((l) => l.map((e) => [e.getAttribute("data-testid"), Number(e.getAttribute("data-total")), Number(e.getAttribute("data-llm")), Number(e.getAttribute("data-mcp"))]));
  const want = Array.from({ length: 7 }, (_, k) => {
    const d = day(6 - k);
    const rows = (s.daily as Day[]).filter((r) => r.day === d);
    const of = (kind: string) => rows.filter((r) => r.kind === kind).reduce((n, r) => n + r.requests, 0);
    return [`chart-day-${d}`, rows.reduce((n, r) => n + r.requests, 0), of("llm"), of("mcp")];
  });
  expect(got).toEqual(want);
  await expect(page.getByTestId(`chart-day-${TODAY}`)).toContainText("so far");
  await expect(page.getByTestId("chart-total")).toHaveText(String(10 + 25 + 100 + 7));
  await expect(page.getByTestId("chart-cost")).toHaveText("$12.34");
  await expect(page.getByTestId("chart-unpriced")).toHaveText("8%");
  await expect(card(page, "chart").getByRole("link", { name: "Open Usage" })).toHaveAttribute("href", "/usage?period=7d"); // the chart is 7 days: the Usage page opens on the same period (issue #530)
});

test("a new install's chart keeps its seven slots and says 'No calls yet'", async ({ page }) => {
  const s = fresh();
  s.daily = [];
  s.previous = [];
  await open(page, s);
  await expect(page.getByTestId("chart-total")).toHaveText("No calls yet");
  await expect(page.getByTestId("chart-bars").getByRole("listitem")).toHaveCount(7);
  await expect(status(page, "chart")).toHaveText("Empty");
});

test("failed calls 25% above the 7 days before make the chart say Check", async ({ page }) => {
  const s = fresh();
  s.previous = [{ day: day(8), kind: "llm", requests: 100, refused: 0, failed: 4 }];
  s.daily = [{ day: day(1), kind: "llm", requests: 100, refused: 0, failed: 12 }];
  await open(page, s);
  await expect(status(page, "chart")).toHaveText("Check");
});

// ---- New install ----

test("a new install shows the setup list in place of the strip, in order; cards keep their place and say Empty", async ({ page }) => {
  const s = fresh();
  s.models = []; s.rules = []; s.servers = []; s.budgets = []; s.daily = []; s.previous = []; s.access = { groups: [], models: [], servers: [] };
  s.me = { ...s.me, bootstrap: true };
  await open(page, s);
  const list = page.getByTestId("setup-list");
  await expect(list.getByRole("listitem")).toHaveText([/Add a model/, /Add an access rule/, /Add an MCP server \(optional\)/, /Make the first call/, /Connect your company sign-in/]);
  await expect(strip(page)).toHaveCount(0);
  await expect(page.getByText("Nothing needs you.")).toHaveCount(0); // no false "all is well"
  await expect(card(page, "models").getByTestId("card-status")).toHaveText("Empty");
  await expect(card(page, "servers").getByTestId("card-status")).toHaveText("Empty");
  await expect(card(page, "budgets").getByTestId("card-status")).toHaveText("Empty");
  await expect(page.getByTestId("overview-cards").locator("> section")).toHaveCount(6);
});

test("the setup list goes away when the steps that are not optional are done", async ({ page }) => {
  const s = fresh();
  s.rules = []; s.models = [];
  await open(page, s);
  await expect(page.getByTestId("setup-list")).toBeVisible();
  await expect(page.getByTestId("setup-model")).toHaveAttribute("data-done", "false");
  s.models = [model("gpt")]; s.rules = [rule("eng")]; // the first call is in the default chart data, the sign-in is not the bootstrap one
  await page.reload();
  await expect(strip(page)).toBeVisible();
  await expect(page.getByTestId("setup-list")).toHaveCount(0);
});

// ---- States ----

test("loading: each card shows the kit's loading lines and is marked busy; nothing says 'Nothing needs you' before the data is in", async ({ page }) => {
  const s = fresh();
  s.delay = 600;
  await page.setViewportSize(WIDE);
  await mock(page, s);
  await page.goto("/");
  await expect(card(page, "health")).toHaveAttribute("aria-busy", "true");
  await expect(card(page, "health").getByRole("status", { name: "Loading" })).toBeVisible(); // the detail kit's grey lines
  await expect(strip(page).getByTestId("needs-you-loading")).toHaveText("Checking…");
  await expect(page.getByText("Nothing needs you.")).toHaveCount(0);
  await expect(strip(page).getByTestId("needs-you-calm")).toBeVisible({ timeout: 10_000 });
  await expect(card(page, "health").getByTestId("card-status")).toHaveText("OK", { timeout: 10_000 });
});

test("an error is shown in its own card with Retry; the other cards stay", async ({ page }) => {
  const s = fresh();
  s.dependenciesStatus = 500;
  await open(page, s);
  const c = card(page, "health");
  await expect(c.getByRole("alert")).toContainText("The health check failed.");
  await expect(card(page, "models").getByTestId("card-status")).toHaveText("OK");
  s.dependenciesStatus = 200;
  await c.getByRole("button", { name: "Retry" }).click();
  await expect(c.getByTestId("card-status")).toHaveText("OK");
});

test("no audit trail: the chart and the Refusals card say so, and the rest of the page works", async ({ page }) => {
  const s = fresh();
  s.summaryStatus = 404;
  await open(page, s);
  await expect(card(page, "chart").getByRole("alert")).toContainText("No audit trail");
  await expect(card(page, "models")).toBeVisible();
});

// ---- Phone, keyboard, themes ----

test("phone: no sideways scroll, one column, links at least 36 px high, cards show no rows", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s, PHONE);
  expect(await noSideways(page)).toBe(true);
  const boxes = await page.getByTestId("overview-cards").locator("> section").evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().left)));
  expect(new Set(boxes).size).toBe(1);
  for (const l of await strip(page).getByRole("link").all()) expect((await l.boundingBox())!.height).toBeGreaterThanOrEqual(36);
  await expect(card(page, "models").getByTestId("card-rows")).toBeHidden();
  await expect(card(page, "models").getByTestId("card-status")).toBeVisible();
});

test("keyboard: Tab reaches each line's button and 'Show all'; Enter opens and closes it", async ({ page }) => {
  const s = fresh();
  many(s);
  await open(page, s);
  const toggle = strip(page).getByTestId("needs-you-toggle");
  await toggle.focus();
  await expect(toggle).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await toggle.focus(); // Enter moved focus to the first new line (issue #528): back to the button for "Show fewer"
  await page.keyboard.press("Enter");
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  const first = strip(page).getByRole("listitem").first().getByRole("link");
  await first.focus();
  await expect(first).toBeFocused();
  await expect(first).toHaveCSS("outline-style", "solid");
});

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme}: the status words and the strip are readable (text and background differ), and the shot for the docs is taken`, async ({ page }, info) => {
    const s = fresh();
    s.models = [model("gpt", { ready: "False" })];
    s.requests = [request("jira")];
    await page.emulateMedia({ colorScheme: scheme });
    await open(page, s);
    const word = status(page, "models");
    const [fg, bg] = await word.evaluate((e) => [getComputedStyle(e).color, getComputedStyle(document.body).backgroundColor]);
    expect(fg).not.toBe(bg);
    const dir = process.env.AMBIT_SCREENSHOTS_DIR;
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/overview-${scheme}.png`, fullPage: true });
  });
}
