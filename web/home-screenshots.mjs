// Regenerates the console screenshots of the homepage (site/src/components/home/HomeSections.tsx), in the light and the dark
// color mode. No cluster and no sign-in: a Vite server serves web/, and Playwright answers every /api call with made-up data
// (people at example.com, no real key). The answers come from the mocks of the Playwright specs (e2e/agents-mock.ts,
// e2e/detail-mock.ts) and from the data of docs-screenshots.mjs.
//   cd web && npm ci && AMBIT_NO_API_PROXY=1 npx vite --port 5173 &      (then, from web/)
//   BASE=http://localhost:5173 node home-screenshots.mjs      (writes docs/assets/home/<name>-light.png and <name>-dark.png)
import { chromium } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { isOwnerAddress } from "./e2e/base-url.ts";
import * as agents from "./e2e/agents-mock.ts";
import * as detail from "./e2e/detail-mock.ts";

const BASE = process.env.BASE ?? "http://localhost:5173";
if (isOwnerAddress(BASE)) throw new Error(`Refusing to open ${BASE}: it can be the owner's own Ambit. Use a Vite server with AMBIT_NO_API_PROXY=1 on another port.`);
const out = fileURLToPath(new URL("../docs/assets/home/", import.meta.url));
mkdirSync(out, { recursive: true });

// A window of 1000 x 660 pixels at twice the density: the page runs in its tablet layout (a narrow rail), and its text stays
// readable when the homepage shows the picture at about 670 pixels wide. Only the menu picture is wide (1280 x 760 at 1.5 times), to show the pages of a section next to the rail.
const TABLET = { viewport: { width: 1000, height: 660 }, deviceScaleFactor: 2 };
const WIDE = { viewport: { width: 1280, height: 760 }, deviceScaleFactor: 1.5 };
const iso = (min) => new Date(Date.now() - min * 6e4).toISOString();
const day = (back) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
const user = (email, role) => ({ email, name: email.split("@")[0], role, groups: ["eng"], bootstrap: false });
const json = (route, body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });

// Answers of /api paths from a table; a path that is not in it is a 404, and is reported at the end of the run.
const unmocked = new Set();
async function table(page, answers) {
  await page.route("**/api/**", (route) => {
    const u = new URL(route.request().url());
    const a = answers[u.pathname];
    if (a === undefined) { unmocked.add(u.pathname); return json(route, { error: "not mocked" }, 404); }
    return json(route, typeof a === "function" ? a(u) : a);
  });
}

// The data of the Overview, the Usage page and the menu: the same made-up install as docs-screenshots.mjs.
const model = (name, displayName, ready, message = "", price = { inputPerMillionTokens: "3", outputPerMillionTokens: "12" }) =>
  ({ name, displayName, model: name, provider: "OpenAI", allowedGroups: ["eng"], allowedUsers: [], allSignedIn: false, ready, message, price, keySecret: "", consoleKey: true });
const dep = (name) => ({ name, purpose: "", mode: "required", whenDown: "", healthy: true, detail: "answers" });
const timeServer = { name: "time", displayName: "Time", image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2000000000000000000000000000000000000000000000000abcd",
  url: "", connection: "", transport: "stdio", ready: "True", message: "", tools: [{ name: "get_current_time", description: "Get the current time" }, { name: "convert_time", description: "Convert a time between time zones" }],
  requestedBy: "user07@example.com", approvedBy: "user10@example.com", gitManaged: false, rules: ["engineering-time"], changedTools: [] };
const rule = (name, groups, models, o = {}) => ({ name, groups, users: [], allSignedIn: false, models, servers: [{ name: "time", tools: ["get_current_time"] }], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "user10@example.com", version: `u-${name}.1`, ...o });
const rules = [rule("engineering", ["eng"], ["claude-sonnet", "gpt-mini"]), rule("finance", ["finance"], ["gpt-mini"], { servers: [] }), rule("support", ["support"], ["gpt-mini"], { servers: [] })];
const ruleDetail = { ...rules[0], effective: [{ model: "claude-sonnet", modelName: "claude-sonnet-4", cel: "jwt.groups.exists(g, g == 'eng')" }, { model: "gpt-mini", modelName: "gpt-mini", cel: "jwt.groups.exists(g, g == 'eng')" }],
  effectiveServers: [{ server: "time", cel: "jwt.groups.exists(g, g == 'eng') && mcp.tool.name in ['get_current_time']" }] };
const shell = {
  "/api/me": user("user10@example.com", "admin"), "/api/config": { mode: "direct", accessMode: "enforce", version: "0.7.0" }, "/api/servers": [timeServer], "/api/server-requests": [],
  "/api/connections": [], "/api/server-requests/approvers": { approvers: [{ email: "user09@example.com", role: "approver" }] }, "/api/changes": [], "/api/groups": [{ name: "eng", source: "rules" }],
  "/api/access-rules": rules, "/api/access-rules/engineering": ruleDetail, "/api/models": [model("claude-sonnet", "Claude Sonnet", "True"), model("gpt-mini", "GPT mini", "True")],
  "/api/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [], urls: { llm: "", mcp: "" } },
  "/api/me/access": { groups: ["eng"], models: ["claude-sonnet", "gpt-mini"], servers: [] }, "/api/dependencies": ["Gateway", "Console", "ClickHouse", "Valkey"].map(dep),
};

function overviewData() {
  const daily = [[6, 410, 120], [5, 520, 150], [4, 480, 140], [3, 90, 20], [2, 70, 10], [1, 560, 170], [0, 280, 90]]
    .flatMap(([back, llm, mcp]) => [{ day: day(back), kind: "llm", requests: llm, refused: 3, failed: 2 }, { day: day(back), kind: "mcp", requests: mcp, refused: 1, failed: 1 }]);
  const sum = (rows) => ({ requests: rows.reduce((n, r) => n + r.requests, 0), refused: rows.reduce((n, r) => n + r.refused, 0), failed: rows.reduce((n, r) => n + r.failed, 0), wouldRefuse: 0, inputTokens: 912000, outputTokens: 188000, unpricedTokens: 66000, cost: 38.42 });
  const refused = [1, 2, 3].map((n) => ({ time: iso(n * 41), email: `user0${n}@example.com`, method: "tools/call", server: "jira", tool: "create_issue", model: "", status: "403", error: "authorization failed" }));
  return { ...shell,
    "/api/models": [model("claude-sonnet", "Claude Sonnet", "False", "The provider rejected the key"), model("gpt-mini", "GPT mini", "True")],
    "/api/budgets": [{ name: "eng", group: "eng", groupLimit: 1000, userLimit: null, groupUsed: 870, users: [], groupDollarLimit: "", groupSpent: 0, ready: "True", message: "", resetsAt: iso(-300), gitManaged: false }],
    "/api/agents": { agents: [{ name: "triage-bot", displayName: "Triage bot", owner: "user10@example.com", mode: "person", platform: "other", scope: [], connectionConsent: [], state: "active", rev: 1, created: iso(9000), createdBy: "user10@example.com", manageable: true }], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } },
    "/api/admin/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: [
      { id: "abcdefghij23", name: "laptop", prefix: "ambit_ab", scope: "both", created: iso(9000), expires: iso(-9000), until: iso(-3000), owner: "user05@example.com", lastUsed: null, status: "stops-soon", stopsBecause: "end-date" },
      { id: "abcdefghij24", name: "ci", prefix: "ambit_cd", scope: "mcp", created: iso(9000), expires: iso(-9000), until: iso(-3000), owner: "ci@svc.ambit.internal", lastUsed: null, status: "stops-soon", stopsBecause: "end-date" }] },
    "/api/usage/summary": { summary: true, from: `${day(6)}T00:00:00Z`, to: `${day(-1)}T00:00:00Z`, days: 7, unpricedModels: [], totals: sum(daily), daily, previous: { totals: sum(daily.map((d) => ({ ...d, requests: Math.round(d.requests * 0.9) }))), daily: [] } },
    "/api/audit": (u) => (u.searchParams.get("guard") === "any" ? { calls: [], total: 2 } : { calls: refused, total: refused.length }),
  };
}

function usageData() {
  const next = (d) => new Date(Date.parse(`${d}T00:00:00Z`) + 864e5).toISOString().slice(0, 10);
  const z = { requests: 0, refused: 0, failed: 0, wouldRefuse: 0, inputTokens: 0, outputTokens: 0, cachedInputTokens: 0, durationMs: 0, unpricedTokens: 0 };
  const fig = (o) => ({ ...z, ...o });
  const wave = (k, scale) => Math.round(scale * (0.55 + 0.45 * Math.abs(Math.sin(k / 3.1)) + (k % 7 > 4 ? -0.35 : 0)));
  const period = (from, scale, refused) => {
    const daily = [], models = [];
    for (let k = 0; k < 30; k++) {
      const d = day(from + k), v = Math.max(8, wave(k, scale));
      daily.push({ day: d, kind: "llm", ...fig({ requests: v, refused: Math.round(refused * v / 50), failed: Math.round(v / 40), inputTokens: v * 900, outputTokens: v * 300, durationMs: v * 1400, unpricedTokens: Math.round(v * 0.2 * 1200), cost: v * 0.8 * 0.012 }) });
      daily.push({ day: d, kind: "mcp", ...fig({ requests: Math.round(v / 3), refused: Math.round(v / 60), failed: Math.round(v / 90), durationMs: Math.round(v / 3) * 300 }) });
      models.push({ day: d, model: "claude-sonnet", ...fig({ requests: Math.round(v * 0.5), inputTokens: Math.round(v * 450), outputTokens: Math.round(v * 150), cost: v * 0.5 * 0.014 }) });
      models.push({ day: d, model: "gpt-mini", ...fig({ requests: Math.round(v * 0.3), inputTokens: Math.round(v * 270), outputTokens: Math.round(v * 90), cost: v * 0.3 * 0.002 }) });
      models.push({ day: d, model: "local-llama", ...fig({ requests: Math.round(v * 0.2), inputTokens: Math.round(v * 180), outputTokens: Math.round(v * 60), unpricedTokens: Math.round(v * 0.2 * 240) }) });
    }
    const all = (rows) => rows.reduce((t, r) => { for (const key of Object.keys(z)) t[key] += r[key] ?? 0; if (r.cost !== undefined) t.cost = (t.cost ?? 0) + r.cost; return t; }, { ...z });
    daily.reverse(); models.reverse();
    return { from: `${day(from + 29)}T00:00:00Z`, to: `${next(day(from))}T00:00:00Z`, totals: all(daily), daily, models, unpricedModels: ["local-llama"] };
  };
  const cur = period(0, 150, 9), prev = period(30, 130, 6);
  const rows = (list) => list.map(([name, requests, o = {}]) => ({ name, ...fig({ requests, refused: Math.round(requests / 90), failed: Math.round(requests / 150), inputTokens: requests * 900, outputTokens: requests * 300, cost: requests * 0.01, ...o }) }));
  const keys = [{ id: "abcdefghij23", name: "laptop", prefix: "ambit_ab", owner: "user05@example.com" }, { id: "abcdefghij24", name: "ci", prefix: "ambit_cd", owner: "ci@svc.ambit.internal" }];
  const by = {
    model: [...rows([["claude-sonnet", 2300], ["gpt-mini", 1400, { cost: 2.9 }]]), { name: "local-llama", priced: false, ...fig({ requests: 900, inputTokens: 700000, outputTokens: 230000, unpricedTokens: 930000 }) }],
    server: rows([["jira", 620, { cost: undefined }], ["time", 410, { cost: undefined }], ["github", 260, { cost: undefined }]]),
    tool: rows([["create_issue", 300, { cost: undefined }], ["search_issues", 250, { cost: undefined }], ["get_current_time", 410, { cost: undefined }]]).map((r, i) => ({ ...r, server: ["jira", "jira", "time"][i] })),
    person: rows([["user01@example.com", 1500], ["user02@example.com", 1100], ["user03@example.com", 900], ["ci@svc.ambit.internal", 700], ["", 40, { cost: undefined }]]),
    group: rows([["eng", 3300], ["ops", 900], ["(no group)", 120]]),
    key: rows([["abcdefghij23", 1900], ["abcdefghij24", 700]]),
    agent: rows([["triage-bot", 800]]),
    ingress: rows([["", 4200], ["public", 400]]),
  };
  return { ...shell,
    "/api/models": ["claude-sonnet", "gpt-mini", "local-llama"].map((name) => model(name, name, "True", "", name === "local-llama" ? null : undefined)),
    "/api/admin/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys },
    "/api/usage/summary": () => ({ summary: true, days: 30, countedSince: day(120), filters: "none", costNote: "Cost is an estimate at the current Model prices.", ...cur, previous: prev }),
    "/api/usage/breakdown": (u) => { const k = u.searchParams.get("by"); return { by: k, from: cur.from, to: cur.to, countedSince: day(120), filters: "none", top: 10, names: by[k].length, rows: by[k], costNote: "" }; },
  };
}

// Audit: a call that no access rule allowed, with the reason (the data of e2e/audit-call.spec.ts).
function auditData() {
  const base = { email: "user01@example.com", route: "ambit/llm", method: "", server: "", tool: "", model: "", status: "200", error: "", inputTokens: 0, outputTokens: 0, router: "", label: "", labelReason: "" };
  const calls = [
    { ...base, time: "2026-12-04T09:58:00Z", callId: "call-llm", model: "claude-sonnet", inputTokens: 120, outputTokens: 40, keyId: "aaaaaaaaaaaa", identity: "key", path: "/v1/chat/completions", ingress: "private" },
    { ...base, time: "2026-12-04T09:56:30Z", callId: "call-mcp", route: "ambit/mcp", method: "tools/call", server: "github", tool: "list_issues", identity: "jwt", ingress: "private" },
    { ...base, time: "2026-12-04T09:53:00Z", callId: "call-no-rule", email: "user02@example.com", model: "gpt-4o", status: "403", identity: "key", keyId: "aaaaaaaaaaaa", refusal: "no-rule", path: "/v1/chat/completions", ingress: "private" },
    { ...base, time: "2026-12-04T09:52:00Z", callId: "call-limit", email: "user03@example.com", model: "claude-sonnet", status: "429", identity: "jwt", limit: "group:dollars:day", limitGroup: "eng", path: "/v1/chat/completions" },
    { ...base, time: "2026-12-04T09:51:00Z", callId: "call-deleted", route: "ambit/mcp", email: "", status: "403", identity: "invalid key", clientAddress: "10.0.0.7", path: "/mcp", refusal: "invalid-key", keyPrefix: "ambit_ab12" },
    { ...base, time: "2026-12-04T09:48:00Z", callId: "call-llm-2", email: "user04@example.com", model: "gpt-mini", inputTokens: 300, outputTokens: 90, keyId: "cccccccccccc", identity: "key", path: "/v1/chat/completions", ingress: "private" },
  ];
  return { calls, answers: { ...shell, "/api/audit": (u) => {
    const one = u.searchParams.get("call");
    const list = one ? calls.filter((c) => c.callId === one) : calls;
    return { calls: list, total: list.length, limit: one ? 1 : 100, offset: 0, limited: false };
  } } };
}

// The page of a server whose tool changed: the data of detail-mock.ts, with a plain change (a new field, a hint turned on).
function approvalServer() {
  const change = { name: "create_issue", kind: "changed", fields: [
    { name: "description", now: '"Create an issue"', was: '"Create an issue"', changed: false },
    { name: "inputSchema", now: '{"properties":{"assignees":{"items":{"type":"string"},"type":"array"},"title":{"type":"string"}},"type":"object"}', was: '{"properties":{"title":{"type":"string"}},"type":"object"}', changed: true },
    { name: "title", now: '""', was: '""', changed: false },
    { name: "outputSchema", now: "null", was: "null", changed: false },
    { name: "annotations.title", now: '""', was: '""', changed: false },
    { name: "annotations.readOnlyHint", now: "false", was: "false", changed: false },
    { name: "annotations.destructiveHint", now: "true", was: "false", changed: true },
    { name: "annotations.idempotentHint", now: "false", was: "false", changed: false },
    { name: "annotations.openWorldHint", now: "true", was: "true", changed: false }] };
  return { ...detail.github, ready: "True", message: "", toolChanges: [change] };
}

const themes = ["light", "dark"];
const browser = await chromium.launch({ channel: process.env.CI ? undefined : "chrome" });
async function shoot(theme, size, name, run) {
  const ctx = await browser.newContext({ ...size, colorScheme: theme });
  const page = await ctx.newPage();
  await run(page);
  await page.waitForLoadState("networkidle");
  await page.waitForTimeout(500);
  await page.screenshot({ path: `${out}${name}-${theme}.png` });
  await ctx.close();
  console.log(`${name}-${theme}.png`);
}
const go = (page, path) => page.goto(BASE + path);

for (const theme of themes) {
  await shoot(theme, WIDE, "menu", async (page) => {
    await table(page, shell);
    await go(page, "/access-rules?rule=engineering");
    await page.getByRole("heading", { name: "engineering" }).waitFor();
  });
  await shoot(theme, TABLET, "overview", async (page) => {
    await table(page, overviewData());
    await go(page, "/");
    await page.getByTestId("card-chart").waitFor();
    await page.getByTestId("card-refusals").getByTestId("card-main").waitFor();
  });
  await shoot(theme, TABLET, "usage", async (page) => {
    await table(page, usageData());
    await go(page, "/usage");
    await page.getByTestId("table-person").waitFor();
  });
  await shoot(theme, TABLET, "audit-refused", async (page) => {
    await table(page, auditData().answers);
    await go(page, "/audit?from=2026-12-03&to=2026-12-04&call=call-no-rule");
    await page.locator("[data-quick-look]").getByText("Why refused", { exact: true }).waitFor();
  });
  await shoot(theme, TABLET, "tool-approval", async (page) => {
    await detail.setup(page, { servers: [detail.timeSrv, approvalServer(), detail.wiki] });
    await go(page, "/servers/github");
    const card = page.getByTestId("change-create_issue");
    await card.waitFor();
    await card.scrollIntoViewIfNeeded();
    await page.getByTestId("section-tools").evaluate((e) => e.scrollIntoView());
  });
  await shoot(theme, TABLET, "agents-list", async (page) => {
    const list = [
      agents.agent({ name: "grok-bot-x7k2pq", displayName: "Grok Bot for sales", scope: ["crm/read_contact", "wiki"] }),
      agents.agent({ name: "claude-shared-q1w2e3", displayName: "Claude for the team", platform: "claude-ai", scope: [] }),
      agents.agent({ name: "nightly-report", displayName: "Nightly report", mode: "itself", owner: "group:platform", group: "ops", identity: "nightly-report@svc.ambit.internal", platform: "my-bot", state: "pending" }),
    ];
    await agents.setup(page, { role: "admin", agents: list, keys: [agents.key({ id: "k1", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:30:00Z" })] });
    await go(page, "/agents");
    await page.getByTestId("agent-row-grok-bot-x7k2pq").waitFor();
  });
  await shoot(theme, TABLET, "agents-consent", async (page) => {
    await agents.setup(page, { agents: [agents.agent({ name: "grok-bot-x7k2pq", displayName: "Grok Bot for sales", scope: ["crm/read_contact", "wiki"] })] });
    await go(page, "/agents/grok-bot-x7k2pq");
    await page.getByTestId("consent").waitFor();
    await page.getByTestId("consent").getByLabel("May use my Slack connection").check();
    await page.getByTestId("consent").evaluate((e) => e.scrollIntoView());
  });
  { // The stop of an agent in three screens. One context keeps the mock's state from the confirm to Stopped.
    const ctx = await browser.newContext({ ...TABLET, colorScheme: theme });
    const page = await ctx.newPage();
    const a = agents.agent({ name: "grok-bot-x7k2pq", displayName: "Grok Bot for sales", scope: ["crm/read_contact", "wiki"] });
    await agents.setup(page, { agents: [a], keys: [agents.key({ id: "k1", agent: "grok-bot-x7k2pq" })], confirmAfter: 3 });
    await go(page, "/agents/grok-bot-x7k2pq");
    await page.getByRole("button", { name: "Stop agent" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Stop agent" });
    await dialog.waitFor();
    await page.waitForTimeout(500);
    await page.screenshot({ path: `${out}agents-stop-confirm-${theme}.png` });
    await dialog.getByRole("button", { name: "Stop agent" }).click();
    await page.getByTestId("problems").getByText(/Stopping since/).waitFor();
    await page.waitForTimeout(300);
    await page.screenshot({ path: `${out}agents-stopping-${theme}.png` });
    await page.getByText(/confirmed on every gateway 8 seconds after the request/).waitFor({ timeout: 20_000 });
    await page.getByTestId("section-history").evaluate((e) => e.scrollIntoView());   // the history says when every gateway confirmed
    await page.waitForTimeout(300);
    await page.screenshot({ path: `${out}agents-stopped-${theme}.png` });
    await ctx.close();
    console.log(`agents-stop-confirm, agents-stopping, agents-stopped ${theme}`);
  }
  await shoot(theme, TABLET, "audit-agent", async (page) => {
    const calls = [
      agents.agentCall("2026-11-25T09:00:00Z", { ingress: "public", agentOwnerNow: "user02@example.com" }),
      agents.agentCall("2026-11-25T08:00:00Z", { server: "wiki", tool: "search", agentMode: "itself", agent: "nightly-report", email: "nightly-report@svc.ambit.internal", platformDeclared: "agentcore", agentOwnerAtIssue: "group:platform", agentOwnerNow: "group:platform" }),
      agents.call("2026-11-25T07:00:00Z", { server: "wiki", tool: "search" }),
    ];
    await agents.setup(page, { role: "admin", calls });
    await go(page, "/audit");
    await page.locator("#audit-email").fill("user09@example.com");
    await page.getByRole("button", { name: "Search" }).click();
    await page.getByRole("row", { name: /tools\/call · read_contact/ }).locator("td").first().click();
    await page.locator("[data-quick-look]").getByText("Owner now").waitFor();
  });
}
await browser.close();
console.log("unmocked:", [...unmocked].join(",") || "none");
