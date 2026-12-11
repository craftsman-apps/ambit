// Regenerates the console screenshots the documentation uses. No cluster and no sign-in: the Vite dev
// server serves web/, and Playwright answers every /api call with made-up data (people at example.com).
//   cd web && npm ci && npx vite --port 5173 &      (then, from web/)
//   BASE=http://localhost:5173 node docs-screenshots.mjs      (writes into ../docs/assets/console)
// Images: docs/assets/console/server-{add-form,request-warning}.png and quick-start-rule.png (docs/quick-start.md, request-an-app.md),
//         docs/assets/console/server-request-{form,approve}.png (1280x960 form, 1280x800 approve; docs/guides/request-an-app.md),
//         docs/assets/console/menu.png (1280x800), menu-rail.png and menu-expanded.png (1024x768, each also -dark) and menu-phone.png (390x844) (docs/console.md),
//         docs/assets/console/overview.png (1280x1440) and overview-phone.png (390 wide, whole page) (docs/console.md),
//         docs/assets/console/usage.png (1280x1700), usage-dark.png (1280x1700) and usage-phone.png (390 wide, whole page) (docs/console.md),
//         docs/assets/console/sessions.png, sessions-dark.png, session-replay.png and session-replay-dark.png (1280x1500) and session-replay-phone.png (390x1900) (docs/console.md).
//         docs/assets/console/capture.png, capture-dark.png (1280x1900) and capture-phone.png (390 wide, whole page): Settings, Content capture (docs/console.md, docs/guides/content-capture.md).
//         docs/assets/console/session-content.png and session-content-dark.png (1280x1500): the replay with the content of a step open; capture-download.png: the confirm line of a download.
//         docs/assets/console/sessions-cards.png, sessions-cards-dark.png (1280 wide) and sessions-cards-phone.png (390 wide): the Tool health and Most refused cards (docs/console.md).
import { chromium } from "@playwright/test";
import { isOwnerAddress } from "./e2e/base-url.ts";
import { b64, mockSessions } from "./e2e/sessions-mock.ts";
import { capturedWorld, mockCapture } from "./e2e/capture-mock.ts";
import { fileURLToPath } from "node:url";

const BASE = process.env.BASE ?? "http://localhost:5173";
if (isOwnerAddress(BASE)) throw new Error(`Refusing to open ${BASE}: it can be the owner's own Ambit. Use a Vite server with AMBIT_NO_API_PROXY=1 on another port.`);
const root = (p) => fileURLToPath(new URL(`../${p}`, import.meta.url));
const t = (d, h, m = 0, s = 0) => new Date(Date.UTC(2026, 9, 13 - d, h, m, s)).toISOString();

const realDigest = "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949";
const user = (email, role) => ({ email, name: email.split("@")[0], role, groups: ["eng"], bootstrap: false });
const timeImage = "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2000000000000000000000000000000000000000000000000abcd";
const req = (o) => ({ displayName: "", image: "", url: "", connection: "", transport: "stdio", reason: "", decision: "", decidedBy: "", decidedAt: null, comment: "", pullRequest: "", ...o });
const requests = [
  req({ name: "req-jira", serverName: "jira", displayName: "Jira", url: "https://mcp.atlassian.example/v1/mcp", connection: "atlassian", transport: "streamable-http",
    reason: "Engineering triages Jira tickets from Claude Code. Each person uses their own Atlassian account.", requestedBy: "user08@example.com", requestedAt: t(1, 9) }),
  req({ name: "req-sentry", serverName: "sentry", displayName: "Sentry", image: "ghcr.io/acme/mcp-sentry@sha256:77c1a0b9d8e7f6a5b4c3d2e1f00a1b2c3d4e5f60718293a4b5c6d7e8f9012345",
    reason: "On-call needs error context during incidents.", requestedBy: "user11@example.com", requestedAt: t(1, 11) }),
  req({ name: "req-time", serverName: "time", displayName: "Time", image: timeImage, requestedBy: "user07@example.com", requestedAt: t(9, 10),
    decision: "Approved", decidedBy: "user10@example.com", decidedAt: t(8, 10), comment: "Fine for engineering." }),
  req({ name: "req-shell", serverName: "shell-exec", image: "ghcr.io/acme/mcp-shell@sha256:001122334455667788990011223344556677889900112233445566778899aabb", requestedBy: "user05@example.com", requestedAt: t(12, 10),
    decision: "Denied", decidedBy: "user10@example.com", decidedAt: t(11, 10), comment: "Too broad. Ask for a read-only server." }),
];
const servers = [{ name: "time", displayName: "Time", image: timeImage, url: "", connection: "", transport: "stdio", ready: "True", message: "",
  tools: [{ name: "get_current_time", description: "Get the current time" }, { name: "convert_time", description: "Convert a time between time zones" }],
  requestedBy: "user07@example.com", approvedBy: "user10@example.com", gitManaged: false, rules: ["engineering-time"], changedTools: [] }];
const connections = [{ name: "atlassian", displayName: "Atlassian", state: "not-connected", revocable: false, connectURL: "/auth/connect/atlassian", servers: [] }];
const rule = (name, groups, models, o = {}) => ({ name, groups, users: [], allSignedIn: false, models, servers: [{ name: "time", tools: ["get_current_time"] }], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "user10@example.com", ...o });
const rules = [
  rule("engineering", ["eng"], ["claude-sonnet", "gpt-mini"]),
  rule("finance", ["finance"], ["gpt-mini"], { servers: [] }),
  rule("contractors", ["contractors"], ["gpt-mini"], { servers: [], ready: "False", reason: "ModelMissing", message: "Model gpt-small does not exist" }),
];
const ruleDetail = { ...rules[0], effective: [{ model: "claude-sonnet", modelName: "claude-sonnet-4", cel: "jwt.groups.exists(g, g == 'eng')" }, { model: "gpt-mini", modelName: "gpt-mini", cel: "jwt.groups.exists(g, g == 'eng')" }],
  effectiveServers: [{ server: "time", cel: "jwt.groups.exists(g, g == 'eng') && mcp.tool.name in ['get_current_time']" }] };
async function open(browser, { me, viewport, servers: list = servers, approvers = [{ email: "user10@example.com", role: "approver" }], more = {} }, path) {
  const ctx = await browser.newContext({ viewport });
  const page = await ctx.newPage();
  const unmocked = [];
  await page.route("**/api/**", (route) => {
    const p = new URL(route.request().url()).pathname;
    const body = { "/api/me": me, "/api/config": { mode: "direct" }, "/api/servers": list, "/api/server-requests": requests,
      "/api/connections": connections, "/api/server-requests/approvers": { approvers }, "/api/changes": [], "/api/groups": [{ name: "eng", source: "rules" }], "/api/access-rules": rules, "/api/access-rules/engineering": ruleDetail,
      "/api/models": [], "/api/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [], urls: { llm: "", mcp: "" } }, ...more }[p];
    if (body === undefined) { unmocked.push(p); return route.fulfill({ status: 404, json: { error: "not mocked" } }); }
    return route.fulfill({ json: typeof body === "function" ? body(new URL(route.request().url())) : body });
  });
  await page.goto(BASE + path);
  await page.waitForLoadState("networkidle");
  return { ctx, page, unmocked };
}

const browser = await chromium.launch({ channel: process.env.CI ? undefined : "chrome" });

{ // The form, signed in as a viewer.
  const { ctx, page, unmocked } = await open(browser, { me: user("user08@example.com", "viewer"), viewport: { width: 1280, height: 960 } }, "/servers");
  await page.getByRole("link", { name: "Request a server" }).click();
  const form = page.getByRole("form", { name: "Request a server" });
  await form.getByLabel("Name", { exact: true }).fill("Jira Cloud");
  await form.getByLabel("Already running elsewhere, reached by URL").check();
  await form.getByLabel("Server URL").fill("https://mcp.atlassian.example/v1/mcp");
  await form.getByLabel("Sign-in for each user").selectOption("atlassian");
  await form.getByLabel("Why your team needs it").fill(requests[0].reason);
  await page.evaluate(() => document.querySelectorAll("*").forEach((e) => { e.scrollTop = 0; })); // the filled textarea scrolled the page
  await page.screenshot({ path: root("docs/assets/console/server-request-form.png") });
  console.log("form unmocked:", unmocked.join(",") || "none");
  await ctx.close();
}
{ // Add server, signed in as an admin (docs/quick-start.md, docs/guides/request-an-app.md).
  const { ctx, page, unmocked } = await open(browser, { me: user("admin@ambit.local", "admin"), viewport: { width: 1280, height: 860 }, servers: [] }, "/servers"); // a new install has no server yet
  await page.getByRole("link", { name: "Add server" }).click();
  const form = page.getByRole("form", { name: "Add server" });
  await form.getByLabel("Name", { exact: true }).fill("Time");
  await form.getByLabel("Image, pinned by digest").fill(realDigest);
  await page.evaluate(() => document.querySelectorAll("*").forEach((e) => { e.scrollTop = 0; }));
  await page.screenshot({ path: root("docs/assets/console/server-add-form.png") });
  console.log("add unmocked:", unmocked.join(",") || "none");
  await ctx.close();
}
{ // The warning when no other approver is known, as an admin who chose Request.
  const { ctx, page, unmocked } = await open(browser, { me: user("admin@ambit.local", "admin"), viewport: { width: 1280, height: 640 }, approvers: [] }, "/servers/new?how=request");
  await page.getByTestId("no-approver").waitFor();
  await page.screenshot({ path: root("docs/assets/console/server-request-warning.png") });
  console.log("warning unmocked:", unmocked.join(",") || "none");
  await ctx.close();
}
{ // The access rule of Quick start step 4: everyone signed in, the one tool of the time server.
  const { ctx, page, unmocked } = await open(browser, { me: user("admin@ambit.local", "admin"), viewport: { width: 1280, height: 900 } }, "/access-rules");
  await page.getByRole("button", { name: "New rule" }).click();
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).fill("Everyone time");
  await form.getByLabel(/Everyone signed in/).check();
  await form.locator("#server-time").check();
  await form.locator("#server-time-some").check();
  await form.locator("#tool-time-get_current_time").check();
  await page.screenshot({ path: root("docs/assets/console/quick-start-rule.png") });
  console.log("rule unmocked:", unmocked.join(",") || "none");
  await ctx.close();
}
{ // Waiting requests, signed in as an approver.
  const { ctx, page, unmocked } = await open(browser, { me: user("user10@example.com", "approver"), viewport: { width: 1280, height: 800 } }, "/servers");
  await page.getByRole("heading", { name: "Waiting for an approver" }).waitFor();
  await page.screenshot({ path: root("docs/assets/console/server-request-approve.png") });
  console.log("approve unmocked:", unmocked.join(",") || "none");
  await ctx.close();
}
{ // The menu (docs/console.md): wide, tablet with a layer, phone.
  const admin = { me: user("user10@example.com", "admin") };
  const wide = await open(browser, { ...admin, viewport: { width: 1280, height: 800 } }, "/access-rules?rule=engineering");
  await wide.page.getByRole("heading", { name: "engineering" }).waitFor();
  await wide.page.screenshot({ path: root("docs/assets/console/menu.png") });
  console.log("menu unmocked:", wide.unmocked.join(",") || "none");
  await wide.ctx.close();
  const rail = await open(browser, { ...admin, viewport: { width: 1024, height: 768 } }, "/access-rules");
  await rail.page.getByRole("button", { name: /^Evidence/ }).click();
  await rail.page.screenshot({ path: root("docs/assets/console/menu-rail.png") });
  await rail.page.emulateMedia({ colorScheme: "dark" });
  await rail.page.screenshot({ path: root("docs/assets/console/menu-rail-dark.png") });
  await rail.ctx.close();
  // Expanded in the middle layout (issue 707): the page list docked beside the page, light and dark.
  const docked = await open(browser, { ...admin, viewport: { width: 1024, height: 768 } }, "/access-rules");
  await docked.page.getByRole("button", { name: "Expand menu" }).click();
  await docked.page.locator("#menu-pages").waitFor();
  await docked.page.mouse.move(700, 500); // off the button, so its tooltip is not in the picture
  await docked.page.screenshot({ path: root("docs/assets/console/menu-expanded.png") });
  await docked.page.emulateMedia({ colorScheme: "dark" });
  await docked.page.screenshot({ path: root("docs/assets/console/menu-expanded-dark.png") });
  await docked.ctx.close();
  const phone = await open(browser, { ...admin, viewport: { width: 390, height: 844 } }, "/access-rules");
  await phone.page.getByRole("button", { name: "Menu", exact: true }).click();
  await phone.page.getByRole("dialog", { name: "Menu" }).waitFor();
  await phone.page.screenshot({ path: root("docs/assets/console/menu-phone.png") });
  await phone.ctx.close();
}
{ // The Overview (docs/console.md): an admin on a day with a few things to do, wide and on a phone.
  const iso = (min) => new Date(Date.now() - min * 6e4).toISOString();
  const day = (back) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
  const model = (name, displayName, ready, message = "") => ({ name, displayName, model: name, provider: "OpenAI", allowedGroups: ["eng"], allowedUsers: [], allSignedIn: false, ready, message, price: null, keySecret: "", consoleKey: true });
  const daily = [[6, 410, 120], [5, 520, 150], [4, 480, 140], [3, 90, 20], [2, 70, 10], [1, 560, 170], [0, 280, 90]]
    .flatMap(([back, llm, mcp]) => [{ day: day(back), kind: "llm", requests: llm, refused: 3, failed: 2 }, { day: day(back), kind: "mcp", requests: mcp, refused: 1, failed: 1 }]);
  const sum = (rows) => ({ requests: rows.reduce((n, r) => n + r.requests, 0), refused: rows.reduce((n, r) => n + r.refused, 0), failed: rows.reduce((n, r) => n + r.failed, 0), wouldRefuse: 0, inputTokens: 912000, outputTokens: 188000, unpricedTokens: 66000, cost: 38.42 });
  const dep = (name, healthy) => ({ name, purpose: "", mode: "required", whenDown: "", healthy, detail: healthy ? "answers" : "no answer" });
  const refused = [1, 2, 3].map((n) => ({ time: iso(n * 41), email: `user0${n}@example.com`, method: "tools/call", server: "jira", tool: "create_issue", model: "", status: "403", error: "authorization failed" }));
  const more = {
    "/api/config": { mode: "direct", accessMode: "enforce", version: "0.7.0" },
    "/api/models": [model("claude-sonnet", "Claude Sonnet", "False", "The provider rejected the key"), model("gpt-mini", "GPT mini", "True")],
    "/api/me/access": { groups: ["eng"], models: ["claude-sonnet", "gpt-mini"], servers: [] },
    "/api/dependencies": [dep("Gateway", true), dep("Console", true), dep("ClickHouse", true), dep("Valkey", true)],
    "/api/budgets": [{ name: "eng", group: "eng", groupLimit: 1000, userLimit: null, groupUsed: 870, users: [], groupDollarLimit: "", groupSpent: 0, ready: "True", message: "", resetsAt: iso(-300), gitManaged: false }],
    "/api/agents": { agents: [{ name: "triage-bot", displayName: "Triage bot", owner: "user10@example.com", mode: "person", platform: "other", scope: [], connectionConsent: [], state: "active", rev: 1, created: iso(9000), createdBy: "user10@example.com", manageable: true }], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } },
    "/api/admin/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: [
      { id: "abcdefghij23", name: "laptop", prefix: "ambit_ab", scope: "both", created: iso(9000), expires: iso(-9000), until: iso(-3000), owner: "user05@example.com", lastUsed: null, status: "stops-soon", stopsBecause: "end-date" },
      { id: "abcdefghij24", name: "ci", prefix: "ambit_cd", scope: "mcp", created: iso(9000), expires: iso(-9000), until: iso(-3000), owner: "ci@svc.ambit.internal", lastUsed: null, status: "stops-soon", stopsBecause: "end-date" }] },
    "/api/usage/summary": { summary: true, from: iso(0), to: iso(0), days: 7, unpricedModels: [], totals: sum(daily), daily, previous: { totals: sum(daily.map((d) => ({ ...d, requests: Math.round(d.requests * 0.9) }))), daily: [] } },
    "/api/audit": (u) => (u.searchParams.get("guard") === "any" ? { calls: [], total: 2 } : { calls: refused, total: refused.length }),
  };
  const admin = { me: user("user10@example.com", "admin"), more };
  const wide = await open(browser, { ...admin, viewport: { width: 1280, height: 1440 } }, "/"); // tall, so the menu has its whole height
  await wide.page.getByTestId("card-chart").waitFor();
  await wide.page.getByTestId("card-refusals").getByTestId("card-main").waitFor();
  await wide.page.screenshot({ path: root("docs/assets/console/overview.png") });
  console.log("overview unmocked:", wide.unmocked.join(",") || "none");
  await wide.ctx.close();
  const phone = await open(browser, { ...admin, viewport: { width: 390, height: 844 } }, "/");
  await phone.page.getByTestId("card-chart").waitFor();
  await phone.page.getByTestId("card-refusals").getByTestId("card-main").waitFor();
  await phone.page.screenshot({ path: root("docs/assets/console/overview-phone.png"), fullPage: true });
  await phone.ctx.close();
}
{ // Usage (docs/console.md): 30 days, compared with the 30 before, one model without a price, filters off; wide, dark and phone.
  const day = (back) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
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
  const more = {
    "/api/config": { mode: "direct", accessMode: "enforce", version: "0.7.0" },
    "/api/models": ["claude-sonnet", "gpt-mini", "local-llama"].map((name) => ({ name, displayName: name, model: name, provider: "OpenAI", allowedGroups: ["eng"], allowedUsers: [], allSignedIn: false, ready: "True", message: "", price: name === "local-llama" ? null : { inputPerMillionTokens: "3", outputPerMillionTokens: "12" }, keySecret: "", consoleKey: true })),
    "/api/admin/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys },
    "/api/usage/summary": () => ({ summary: true, days: 30, countedSince: day(45), filters: "none", costNote: "Cost is an estimate at the current Model prices.", ...cur, previous: prev }),
    "/api/usage/breakdown": (u) => { const k = u.searchParams.get("by"); return { by: k, from: cur.from, to: cur.to, countedSince: day(45), filters: "none", top: 10, names: by[k].length, rows: by[k], costNote: "" }; },
  };
  const admin = { me: user("user10@example.com", "admin"), more };
  const wide = await open(browser, { ...admin, viewport: { width: 1280, height: 1700 } }, "/usage");
  await wide.page.getByTestId("table-person").waitFor();
  await wide.page.screenshot({ path: root("docs/assets/console/usage.png") });
  console.log("usage unmocked:", wide.unmocked.join(",") || "none");
  await wide.ctx.close();
  const dark = await open(browser, { ...admin, viewport: { width: 1280, height: 1700 } }, "/usage");
  await dark.page.emulateMedia({ colorScheme: "dark" });
  await dark.page.getByTestId("table-person").waitFor();
  await dark.page.screenshot({ path: root("docs/assets/console/usage-dark.png") });
  await dark.ctx.close();
  const phone = await open(browser, { ...admin, viewport: { width: 390, height: 844 } }, "/usage");
  await phone.page.getByTestId("table-person").waitFor();
  await phone.page.screenshot({ path: root("docs/assets/console/usage-phone.png"), fullPage: true });
  await phone.ctx.close();
}
{ // Sessions and the replay (docs/console.md): made-up calls of the release-bot (model calls and tool calls in two sessions), a person, an agent for a person; wide, dark and phone.
  const shoot = async (name, path, size, scheme) => {
    const ctx = await browser.newContext({ viewport: size, colorScheme: scheme });
    const page = await ctx.newPage();
    await mockSessions(page);
    await page.goto(BASE + path);
    await page.waitForLoadState("networkidle");
    await page.getByTestId(path === "/sessions" ? "session-card" : "step").first().waitFor();
    await page.screenshot({ path: root(`docs/assets/console/${name}.png`) });
    await ctx.close();
  };
  const replay = `/sessions/agent-run/${b64("release-bot")}/2026-12-07T09:14:02.000123456Z`;
  await shoot("sessions", "/sessions", { width: 1280, height: 1500 }, "light");
  await shoot("sessions-dark", "/sessions", { width: 1280, height: 1500 }, "dark");
  await shoot("session-replay", replay, { width: 1280, height: 1500 }, "light");
  await shoot("session-replay-dark", replay, { width: 1280, height: 1500 }, "dark");
  await shoot("session-replay-phone", replay, { width: 390, height: 1900 }, "light");
}
{ // The Tool health and Most refused cards of the Sessions page (docs/console.md): the two cards only, wide, dark and phone.
  const servers = [{ name: "linear", displayName: "Linear", tools: [{ name: "create_issue" }, { name: "get_issue" }], rules: [], changedTools: [] }];
  const shoot = async (name, size, scheme) => {
    const ctx = await browser.newContext({ viewport: size, colorScheme: scheme });
    const page = await ctx.newPage();
    await mockSessions(page, { servers });
    await page.goto(BASE + "/sessions");
    await page.waitForLoadState("networkidle");
    await page.getByTestId("most-refused-row").first().waitFor();
    await page.getByTestId("sessions-cards-slot").screenshot({ path: root(`docs/assets/console/${name}.png`) });
    await ctx.close();
  };
  await shoot("sessions-cards", { width: 1280, height: 1000 }, "light");
  await shoot("sessions-cards-dark", { width: 1280, height: 1000 }, "dark");
  await shoot("sessions-cards-phone", { width: 390, height: 1000 }, "light");
}
{ // Content capture (docs/console.md, docs/guides/content-capture.md): the page with a window on and a deleted one, the replay with content open, the download confirm. Made-up text.
  const shoot = async (name, path, size, scheme, act, o = {}) => {
    const ctx = await browser.newContext({ viewport: size, colorScheme: scheme });
    const page = await ctx.newPage();
    await mockSessions(page, { steps: capturedWorld() });
    await mockCapture(page, { contentText: "Search the repository for refunds: query \"refund <EMAIL_ADDRESS> order 88213\"" });
    await page.goto(BASE + path);
    await page.waitForLoadState("networkidle");
    await act(page);
    await (o.target ? o.target(page).screenshot({ path: root(`docs/assets/console/${name}.png`) }) : page.screenshot({ path: root(`docs/assets/console/${name}.png`), fullPage: !!o.full }));
    await ctx.close();
  };
  const ready = async (page) => { await page.getByTestId("capture-window").first().waitFor(); };
  const withForm = async (page) => {
    await ready(page);
    await page.getByLabel(/^People/).fill("dev.042@corp.example");
    await page.getByLabel("Reason or case number").fill("Case 4417: possible export of customer records through a model prompt.");
    await page.getByTestId("reach-figure").waitFor();
  };
  await shoot("capture", "/settings/capture", { width: 1280, height: 1900 }, "light", withForm);
  await shoot("capture-dark", "/settings/capture", { width: 1280, height: 1900 }, "dark", withForm);
  await shoot("capture-phone", "/settings/capture", { width: 390, height: 844 }, "light", withForm, { full: true });
  const replay = `/sessions/agent-run/${b64("release-bot")}/2026-12-07T09:14:05.007123456Z?all=0`;
  const open = async (page) => {
    await page.getByTestId("content-open").first().click();
    await page.getByTestId("content-ask").getByRole("button", { name: "Show content" }).click();
    await page.getByTestId("content-text").first().waitFor();
  };
  await shoot("session-content", replay, { width: 1280, height: 1500 }, "light", open);
  await shoot("session-content-dark", replay, { width: 1280, height: 1500 }, "dark", open);
  await shoot("capture-download", replay, { width: 1280, height: 1000 }, "light", async (page) => { await page.getByTestId("step").first().waitFor(); await page.getByTestId("download-open").click(); await page.getByTestId("download-confirm").waitFor(); },
    { target: (page) => page.getByTestId("replay-actions") });
}
await browser.close();
