import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page, type Route } from "@playwright/test";
import { agentOf, github, requests, setup, signInIfLive, snap, row, type Setup } from "./detail-mock";

// The person page (/people/<person ID>, issue 488) and the App page (/settings/apps/<name>, issue 489), both for admins only.
// No address is in any URL. The mocks are the answers of GET /api/people/{id}, POST /api/people/lookup and GET /api/apps/{name}/page; the Go tests hold the answers themselves.
test.use({ viewport: { width: 1280, height: 900 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

const dana = "dana+ops@example.com";
const danaID = "p-abcdefghijklmnopqrstuvwx";
const danaPage = `/people/${danaID}`;
const noSuch = "Ambit has no page for this ID or address. Either it is not known, or the data of the person was erased. An erased person who is not offboarded can still use Ambit: check Settings → Offboarding.";
const person = {
  email: dana, person: danaID, state: "active", groups: ["eng", "ops"], groupsAsOf: "2026-12-20T09:00:00Z",
  oauthGroups: ["platform"], oauthGroupsAsOf: "2026-12-22T09:00:00Z", rulesNotActive: false, accessMode: "enforce", earlierAgentGroups: false, grantDays: 0,
  models: [{ name: "z-ai-glm-5-3", displayName: "GLM 5.3", router: false, grants: [{ rule: "eng-models", via: "group", group: "eng" }] }],
  servers: [{ name: "time", displayName: "Time", all: [{ rule: "all-time", via: "everyone" }], tools: [{ name: "get_current_time", grants: [{ rule: "eng-time", via: "address", limited: true }] }] }],
  keys: [{ id: "k1", name: "laptop", prefix: "ambit_3f9a", scope: "llm+mcp", status: "active", lastUsed: "2026-12-22T10:00:00Z", created: "2026-11-01T10:00:00Z", expires: "2027-01-30T10:00:00Z", groups: ["eng"] }],
  agents: [{ name: "grok-bot-x7k2pq", displayName: "Grok Bot for sales", mode: "person", state: "stopped", useKnown: true, lastUsed: null }],
  connections: [{ app: "github", displayName: "GitHub", connectedAt: "2026-11-15T10:00:00Z", state: "broken" }],
  budgets: [{ name: "eng", group: "eng", ready: "True", message: "", limits: [
    { window: "month", kind: "dollars", per: "group", limit: 5000, used: 2100, percent: 42, resetsAt: "2027-01-01T00:00:00Z" },
    { window: "week", kind: "dollars", per: "person", limit: 50, used: 41, percent: 82, resetsAt: "2026-12-28T00:00:00Z" },
    { window: "day", kind: "requests", per: "person", limit: 5, used: 2, percent: 40, resetsAt: "2026-12-24T00:00:00Z" },
    { window: "day", kind: "dollars", per: "group", limit: 200, used: null, percent: null, resetsAt: "2026-12-24T00:00:00Z" }] },
  { name: "ops", group: "ops", ready: "False", message: "Not enforced: the gateway takes 16 limits in all.", countsMissing: true, limits: [
    { window: "week", kind: "requests", per: "person", limit: 90, used: null, percent: null, resetsAt: "2026-12-28T00:00:00Z" }] }],
  offboarding: [],
};
const offboarded = { ...person, state: "offboarded", models: [], servers: [], keys: [], agents: [], connections: [], budgets: [],
  offboarding: [{ at: "2026-12-21T10:00:00Z", trigger: "offboarded by an admin", keysDeleted: 2, sessionsEnded: 1, gatewayBlocked: true, agentsStopRequested: 1,
    grants: [{ connection: "github", revokedAtProvider: true }, { connection: "jira", revokedAtProvider: false, error: "the provider answered 500" }] }] };

const app = {
  name: "github", displayName: "GitHub", authorizationURL: "https://github.com/login/oauth/authorize", tokenURL: "https://github.com/login/oauth/access_token",
  revocationURL: "https://api.github.com/applications/abc/grant", clientID: "Iv1.0123456789", scopes: ["repo", "read:org"], ready: "True", message: "", gitManaged: false,
  createdBy: "user10@example.com", preset: "github@2", bound: true, callbackURL: "https://console.example.com/connections/callback", clientSecretSet: true,
  servers: [{ name: "github", displayName: "GitHub" }], people: [{ email: dana, person: danaID, connectedAt: "2026-11-15T10:00:00Z", checkedAt: "2026-12-22T10:00:00Z", state: "broken" }],
};
const preset = { id: "github", version: 2, displayName: "GitHub", category: "Code", serverHost: "api.githubcopilot.com", serverURL: "https://api.githubcopilot.com/mcp/",
  scopes: ["repo"], setup: "1. Open Developer settings.\n2. Create an OAuth app.", placeholders: [], clientIDLabel: "Client ID", clientSecretLabel: "Client secret", preview: false, revokes: true, docs: "" };

type Answer = { status?: number; body: unknown; delayMs?: number };
const fulfil = async (r: Route, a: Answer) => {
  if (a.delayMs) await new Promise((done) => setTimeout(done, a.delayMs));
  await r.fulfill({ status: a.status ?? 200, contentType: "application/json", body: JSON.stringify(a.body) });
};

// The shared mocks, plus the two new answers. seen records every API call; reads of a person are recorded by the console.
async function mock(page: Page, o: Setup & { person?: () => Answer; app?: () => Answer; lookup?: (email: string) => Answer } = {}) {
  const seen: { method: string; path: string }[] = [];
  await setup(page, { seen, ...o });
  // IDs only: /api/people/held is another admin read, which the shared mocks answer.
  await page.route(/\/api\/people\/p-[a-z2-7]+$/, (r) => fulfil(r, o.person?.() ?? { body: person }));
  await page.route("**/api/people/lookup", (r) => fulfil(r, o.lookup?.(r.request().postDataJSON().email) ?? { body: { person: danaID } }));
  await page.route("**/api/apps", (r) => fulfil(r, { body: { callbackURL: app.callbackURL, apps: [app] } }));
  await page.route("**/api/apps/unfinished", (r) => fulfil(r, { body: [] }));
  await page.route("**/api/apps/github/page", (r) => fulfil(r, o.app?.() ?? { body: app }));
  await page.route("**/api/apps/github", (r) => r.fulfill({ status: 204 }));
  await page.route("**/api/presets", (r) => fulfil(r, { body: [preset] }));
  return seen;
}

const main = (page: Page) => page.locator("main");
const violations = async (page: Page) => (await new AxeBuilder({ page }).include("main").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze())
  .violations.map((v) => `${v.id} ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`);
const noSidewaysScroll = async (page: Page) =>
  expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);

test.describe("person page", () => {
  test("says that the lists do not limit the person while audit mode is on, or when the mode is not known", async ({ page }) => {
    let accessMode = "audit";
    await mock(page, { person: () => ({ body: { ...person, accessMode } }) });
    await page.goto(danaPage);
    await expect(main(page)).toContainText("Audit-only mode is on: the access rules are recorded and not enforced, so this person can use more than this list shows.");
    accessMode = "";
    await page.reload();
    await expect(main(page)).toContainText("Ambit cannot tell whether audit-only mode is on. In that mode the access rules are not enforced, so this person may be able to use more than this list shows.");
  });

  test("says that an agent connected earlier can have other groups", async ({ page }) => {
    let grantDays = 30;
    await mock(page, { person: () => ({ body: { ...person, earlierAgentGroups: true, grantDays } }) });
    await page.goto(danaPage);
    await expect(main(page)).toContainText("An agent that was connected earlier keeps the groups of its own sign-in, for up to 30 days. This person may be able to use more than this list shows.");
    grantDays = 0;
    await page.reload();
    await expect(main(page)).toContainText("An agent that was connected earlier keeps the groups of its own sign-in until its grant ends. This person may be able to use more than this list shows.");
  });

  test("shows what the person can use with the rule that allows it, and what is theirs", async ({ page }) => {
    const calls: string[] = [];
    await mock(page, { person: () => { calls.push("read"); return { body: person }; } });
    await page.goto(danaPage);
    await expect(page.getByRole("heading", { level: 1, name: dana })).toBeVisible();
    await expect(page.getByTestId("person-groups")).toContainText("eng, ops");
    await expect(page.getByTestId("person-groups")).toContainText(/eng, ops\s*from the console sign-in on/);
    await expect(page.getByTestId("person-groups")).toContainText(/platform\s*from the sign-in for an app or agent on/);
    await expect(page.getByTestId("can-model-z-ai-glm-5-3")).toContainText("eng-models (group eng)");
    await expect(page.getByTestId("can-server-time")).toContainText("all tools, also tools it adds later");
    await expect(page.getByTestId("can-server-time")).toContainText("all-time (everyone signed in)");
    await expect(page.getByTestId("can-server-time-get_current_time")).toContainText("eng-time (this address, only with certain arguments)");
    await expect(page.getByTestId("section-keys")).toContainText("ambit_3f9a");
    await expect(page.getByTestId("section-agents")).toContainText("Grok Bot for sales");
    await expect(page.getByTestId("section-agents")).toContainText("no call in the records");
    await expect(page.getByTestId("section-connections")).toContainText("Needs a new connection");
    // Every window of a Budget, in the words of the Budgets page; the person's own use of a limit for each person.
    const limits = page.getByTestId("budget-eng").getByTestId("limit");
    await expect(limits).toHaveCount(4);
    await expect(limits.nth(0)).toContainText("Whole group, dollars this month");
    await expect(limits.nth(0)).toContainText("42%$2100.00 of $5000 (estimated)");
    await expect(limits.nth(0)).toContainText("Resets 2027-01-01 00:00 UTC");
    await expect(limits.nth(1)).toContainText("Each person, dollars this week: $50");
    await expect(limits.nth(1)).toContainText("82%$41.00 of $50 (estimated)");
    await expect(limits.nth(2)).toContainText("40%2 of 5 requests");
    await expect(limits.nth(3)).toContainText("Limit $200, use not known");
    await expect(page.getByTestId("budget-eng")).toContainText("Enforced");
    const ops = page.getByTestId("budget-ops");
    await expect(ops).toContainText("Not enforced: the gateway takes 16 limits in all.");
    await expect(ops).toContainText("Use is unavailable (the counter store is not reachable).");
    await expect(ops).toContainText("Limit 90 requests, use not known");
    await expect(ops).not.toContainText("Nobody has used it");
    await expect(ops.getByRole("meter")).toHaveCount(0);
    await expect(page.getByTestId("section-budgets")).not.toContainText("today against");
    await expect(page.getByTestId("section-offboarding")).toHaveCount(0);
    const audit = new URL((await page.getByRole("link", { name: "Audit of this person" }).getAttribute("href"))!, "http://x");
    expect(audit.pathname).toBe("/audit");
    expect(audit.search).toBe(`?person=${danaID}`);
    await snap(page, "person-page");

    await page.waitForLoadState("networkidle");
    // One opening is one read: coming back to the tab reads nothing again.
    await page.evaluate(() => { window.dispatchEvent(new Event("focus")); window.dispatchEvent(new Event("visibilitychange")); window.dispatchEvent(new Event("online")); });
    await page.waitForLoadState("networkidle");
    expect(calls).toHaveLength(1);
  });

  test("says that agents need a server in their own scope, with a link to the person's agents", async ({ page }) => {
    await mock(page);
    await page.goto(danaPage);
    const note = main(page).getByTestId("agent-scope-note");
    await expect(note).toContainText("Agents can use a server only when their own scope lists it.");
    const link = note.getByRole("link", { name: "this person's agents" });
    await expect(link).toHaveAttribute("href", "#agents");
    await expect(page.locator("#agents")).toBeVisible();
  });

  test("an offboarded person shows the record and no access", async ({ page }) => {
    await mock(page, { person: () => ({ body: offboarded }) });
    await page.goto(danaPage);
    await expect(page.getByTestId("section-access")).toContainText("Nothing: this person is offboarded.");
    await expect(page.getByTestId("section-offboarding")).toContainText("2 keys deleted");
    await expect(page.getByTestId("section-offboarding")).toContainText("github (revoked at the provider), jira (the provider answered 500)");
  });

  test("says that groups are not known, and never guesses them", async ({ page }) => {
    await mock(page, { person: () => ({ body: { ...person, groups: [], groupsAsOf: null, oauthGroups: [], oauthGroupsAsOf: null, models: [], servers: [], keys: [], agents: [], connections: [], budgets: [] } }) });
    await page.goto(danaPage);
    await expect(page.getByTestId("person-groups")).toHaveText("not known");
    await expect(main(page)).toContainText("Ambit has no groups for this person from any sign-in.");
    await expect(page.getByTestId("section-access")).toContainText("No access rule includes this person.");
    for (const [id, text] of [["keys", "No key."], ["agents", "No agent."], ["connections", "No app is connected."], ["budgets", "No budget counts this person."]]) {
      await expect(page.getByTestId(`section-${id}`)).toContainText(text);
    }
  });

  test("says when a rule change is not active, and when the last use of an agent cannot be known", async ({ page }) => {
    await mock(page, { person: () => ({ body: { ...person, groups: [], groupsAsOf: null, rulesNotActive: true, agents: [{ ...person.agents[0], useKnown: false }] } }) });
    await page.goto(danaPage);
    await expect(main(page)).toContainText("The last rule change is not active at the gateway. This person may be able to use more or less than this list shows.");
    await expect(page.getByTestId("section-agents")).toContainText("not known");
    await expect(page.getByTestId("person-groups")).toContainText("platform");
    await expect(main(page)).not.toContainText("Ambit has no groups for this person");
  });

  test("an unknown person, or an earlier holder of an address, gets one plain answer", async ({ page }) => {
    await mock(page, { person: () => ({ status: 404, body: { error: noSuch } }) });
    await page.goto("/people/p-zzzzzzzzzzzzzzzzzzzzzzzz");
    await expect(main(page).getByRole("alert")).toHaveText(noSuch);
    await expect(main(page).getByRole("button", { name: /Retry|Try again/ })).toHaveCount(0);
  });

  test("shows loading, then an error with a retry that works", async ({ page }) => {
    let fail = true;
    await mock(page, { person: () => (fail ? { status: 500, body: { error: "the console had a problem" }, delayMs: 800 } : { body: person }) });
    await page.goto(danaPage);
    await expect(page.getByRole("status", { name: "Loading" })).toBeVisible();
    await expect(main(page)).toContainText("the console had a problem");
    fail = false;
    await main(page).getByRole("button", { name: /Retry|Try again/ }).click();
    await expect(page.getByTestId("person-groups")).toContainText("eng");
  });

  test("works at 390 px and with the keyboard, with no accessibility violations", async ({ page }) => {
    await mock(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(danaPage);
    await expect(page.getByTestId("person-groups")).toBeVisible();
    await noSidewaysScroll(page);
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      expect(await violations(page)).toEqual([]);
    }
    const calls: string[] = [];
    page.on("request", (r) => { const u = new URL(r.url()); if (u.pathname === "/api/audit") calls.push(u.search); });
    await page.getByRole("link", { name: "Audit of this person" }).focus();
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("audit-one-person")).toContainText(danaID);
    await expect.poll(() => calls.some((c) => c.includes(`person=${danaID}`))).toBe(true);
    expect(calls.filter((c) => c.includes("email="))).toEqual([]);
    await page.getByRole("button", { name: "Show all people" }).click();
    await expect(page.getByTestId("audit-one-person")).toHaveCount(0);
  });
});

test.describe("finding a person by address", () => {
  test("the field opens the page, and the address stays out of every URL", async ({ page }) => {
    const asked: string[] = [], urls: string[] = [];
    await mock(page, { lookup: (email) => { asked.push(email); return email === dana ? { body: { person: danaID } } : { status: 404, body: { error: noSuch } }; } });
    await page.route("**/api/offboarding", (r) => fulfil(r, { body: { scimURL: "https://console.example.com/scim/v2", records: [] } }));
    await page.route("**/api/people/held", (r) => fulfil(r, { body: { held: [] } }));
    page.on("request", (r) => urls.push(r.url()));
    await page.goto("/settings/offboarding");
    const field = page.getByRole("textbox", { name: "Open the page of a person" });
    await field.fill("nobody@example.com");
    await field.press("Enter");
    await expect(main(page).getByRole("alert")).toHaveText(noSuch);
    await field.fill(dana);
    await field.press("Enter");
    await expect(page.getByRole("heading", { level: 1, name: dana })).toBeVisible();
    expect(page.url().endsWith(danaPage)).toBe(true);
    expect(asked).toEqual(["nobody@example.com", dana]);
    expect(urls.filter((u) => /@|%40/.test(new URL(u).pathname + new URL(u).search) && !u.includes("node_modules") && !u.includes("/@"))).toEqual([]);
  });
});

test.describe("app page", () => {
  test("the Apps table row opens the page, which shows both sides and never a secret", async ({ page }) => {
    await mock(page);
    await page.goto("/settings/apps");
    await page.getByTestId("app-github").getByRole("cell").nth(2).click();
    await expect(page).toHaveURL(/\/settings\/apps\/github$/);
    await expect(page.getByRole("heading", { level: 1, name: "GitHub" })).toBeVisible();
    await expect(page.getByTestId("section-provider")).toContainText("Create an OAuth app.");
    await expect(page.getByTestId("section-provider")).toContainText(app.callbackURL);
    await expect(page.getByTestId("app-secret")).toHaveText("The app refers to a Secret for it. It is never shown.");
    await expect(page.getByTestId("app-preset")).toContainText("github@2");
    await expect(page.getByTestId("section-servers").getByRole("link", { name: "GitHub" })).toHaveAttribute("href", "/servers/github");
    await expect(page.getByTestId("section-people")).toContainText("Needs a new connection");
    await expect(page.getByTestId("section-people").getByRole("link", { name: dana })).toBeVisible();
    await snap(page, "app-page");
    await expect(page.getByTestId("section-people")).toContainText("Earlier holders of an address and erased people are not listed.");
  });

  test("removes the app after a confirmation and returns to the list", async ({ page }) => {
    const seen = await mock(page);
    const removed: string[] = [];
    page.on("request", (r) => { if (r.method() === "DELETE") removed.push(new URL(r.url()).pathname); });
    await page.goto("/settings/apps/github");
    await page.getByRole("button", { name: "Remove github" }).click();
    await expect(main(page)).toContainText("Users can no longer use GitHub.");
    await page.getByRole("button", { name: "Keep it" }).click();
    expect(removed).toEqual([]);
    await page.getByRole("button", { name: "Remove github" }).click();
    await page.getByRole("button", { name: "Remove app" }).click();
    await expect(page).toHaveURL(/\/settings\/apps$/);
    expect(removed).toEqual(["/api/apps/github"]);
    expect(seen.length).toBeGreaterThan(0);
  });

  test("an app that is not bound offers to bind it", async ({ page }) => {
    await mock(page, { app: () => ({ body: { ...app, preset: undefined, bound: false, bindTo: "https://api.githubcopilot.com/mcp/", servers: [], people: [], clientSecretSet: false } }) });
    await page.goto("/settings/apps/github");
    await expect(page.getByRole("button", { name: "Bind to its server" })).toBeVisible();
    await expect(page.getByTestId("app-secret")).toHaveText("Not set");
    await expect(page.getByTestId("app-preset")).toHaveText("none: the details were typed in");
    await expect(page.getByTestId("section-servers")).toContainText("No server uses this app.");
    await expect(page.getByTestId("section-people")).toContainText("Nobody has connected this app.");
  });

  test("shows loading, a missing app, and an error with a retry", async ({ page }) => {
    let answer: Answer = { status: 404, body: { error: "no such app" }, delayMs: 800 };
    await mock(page, { app: () => answer });
    await page.goto("/settings/apps/github");
    await expect(page.getByRole("status", { name: "Loading" })).toBeVisible();
    await expect(main(page)).toContainText("There is no app named github.");
    await expect(page.getByRole("link", { name: "Back to Apps" })).toBeVisible();
    answer = { status: 500, body: { error: "the cluster did not answer" } };
    await page.reload();
    await expect(main(page)).toContainText("the cluster did not answer");
    answer = { body: app };
    await main(page).getByRole("button", { name: /Retry|Try again/ }).click();
    await expect(page.getByTestId("app-secret")).toBeVisible();
  });

  test("works at 390 px and with the keyboard, with no accessibility violations", async ({ page }) => {
    await mock(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings/apps/github");
    await expect(page.getByTestId("app-secret")).toBeVisible();
    await noSidewaysScroll(page);
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
      expect(await violations(page)).toEqual([]);
    }
    await page.getByTestId("section-people").getByRole("link", { name: dana }).focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { level: 1, name: dana })).toBeVisible();
  });
});

test.describe("who sees the two pages", () => {
  for (const role of ["approver", "viewer"] as const) {
    test(`${role}: both pages say that only admins can see them, and ask for nothing`, async ({ page }) => {
      const seen = await mock(page, { role });
      for (const path of [danaPage, "/people/p-zzzzzzzzzzzzzzzzzzzzzzzz", "/settings/apps/github"]) {
        await page.goto(path);
        await expect(main(page).getByRole("alert")).toHaveText("Only admins can see this page.");
        await expect(main(page).getByTestId("agent-scope-note")).toHaveCount(0);
      }
      await page.waitForLoadState("networkidle");
      expect(seen.filter((s) => /\/api\/people\/(p-|lookup)/.test(s.path) || s.path === "/api/apps/github/page")).toEqual([]);
    });

    test(`${role}: no name and no app is a link`, async ({ page }) => {
      await mock(page, { role, requests: [requests[1]], agents: [agentOf({ name: "a1", owner: dana })] });
      await page.route("**/api/connections", (r) => fulfil(r, { body: connections }));
      for (const [path, shown] of [["/servers", "user08@example.com"], ["/agents", dana], ["/connections", "GitHub"]]) {
        await page.goto(path);
        await expect(main(page)).toContainText(shown);
        await expect(main(page).locator('a[href^="/people/"], a[href^="/settings/apps/"]')).toHaveCount(0);
        await expect(main(page).getByRole("button", { name: /@/ })).toHaveCount(0);
      }
    });
  }

  const connections = [{ name: "github", displayName: "GitHub", state: "connected", servers: ["github"], connectURL: "#", revocable: true }];

  test("admin: names and apps lead to their pages", async ({ page }) => {
    await mock(page, { requests: [requests[1]], agents: [agentOf({ name: "a1", owner: dana })], servers: [github] });
    await page.route("**/api/connections", (r) => fulfil(r, { body: connections }));
    await page.goto("/connections");
    await expect(page.getByTestId("connection-github").getByRole("link", { name: "github" })).toHaveAttribute("href", "/settings/apps/github");
    await page.goto("/servers/github");
    await expect(main(page).locator('a[href="/settings/apps/github"]')).toHaveCount(1);
    for (const [path, name] of [["/servers", "user08@example.com"], ["/agents", dana]]) {
      await page.goto(path);
      await main(page).getByRole("button", { name }).click();
      await expect(page).toHaveURL(new RegExp(`${danaPage}$`));
    }
  });
});
