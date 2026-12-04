// Regenerates the console screenshots the documentation uses. No cluster and no sign-in: the Vite dev
// server serves web/, and Playwright answers every /api call with made-up data (people at example.com).
//   cd web && npm ci && npx vite --port 5173 &      (then, from web/)
//   BASE=http://localhost:5173 node docs-screenshots.mjs      (writes into ../docs/assets/console)
// Images: docs/assets/console/server-{add-form,request-warning}.png and quick-start-rule.png (docs/quick-start.md, request-an-app.md),
//         docs/assets/console/server-request-{form,approve}.png (1280x960 form, 1280x800 approve; docs/guides/request-an-app.md),
//         docs/assets/console/menu.png (1280x800), menu-rail.png (1024x768) and menu-phone.png (390x844) (docs/console.md).
import { chromium } from "@playwright/test";
import { fileURLToPath } from "node:url";

const BASE = process.env.BASE ?? "http://localhost:5173";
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
async function open(browser, { me, viewport, servers: list = servers, approvers = [{ email: "user10@example.com", role: "approver" }] }, path) {
  const ctx = await browser.newContext({ viewport });
  const page = await ctx.newPage();
  const unmocked = [];
  await page.route("**/api/**", (route) => {
    const p = new URL(route.request().url()).pathname;
    const body = { "/api/me": me, "/api/config": { mode: "direct" }, "/api/servers": list, "/api/server-requests": requests,
      "/api/connections": connections, "/api/server-requests/approvers": { approvers }, "/api/changes": [], "/api/groups": [{ name: "eng", source: "rules" }], "/api/access-rules": rules, "/api/access-rules/engineering": ruleDetail,
      "/api/models": [], "/api/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [], urls: { llm: "", mcp: "" } } }[p];
    if (body === undefined) { unmocked.push(p); return route.fulfill({ status: 404, json: { error: "not mocked" } }); }
    return route.fulfill({ json: body });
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
  await rail.ctx.close();
  const phone = await open(browser, { ...admin, viewport: { width: 390, height: 844 } }, "/access-rules");
  await phone.page.getByRole("button", { name: "Menu", exact: true }).click();
  await phone.page.getByRole("dialog", { name: "Menu" }).waitFor();
  await phone.page.screenshot({ path: root("docs/assets/console/menu-phone.png") });
  await phone.ctx.close();
}
await browser.close();
