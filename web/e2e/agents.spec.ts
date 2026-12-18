import { expect, test } from "@playwright/test";
import { goTo } from "./nav";
import { agent, agentCall, call, key, password, setup, snap, type Setup } from "./agents-mock";

// The Agents list and the Audit filters for agents (docs/agents.md, experimental). The page of one agent, its quick look and its
// Change page are in agent-detail.spec.ts. Every API answer is a mock (agents-mock.ts); against a console (make test-ui)
// it first signs in as the bootstrap admin (AMBIT_ADMIN_PASSWORD). AMBIT_SCREENSHOTS_DIR writes the screens for docs/agents.md.
test.use({ viewport: { width: 1280, height: 900 }, colorScheme: "light" });

test.beforeEach(async ({ page }) => {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
});

const lastAudit = (seen: NonNullable<Setup["seen"]>) => seen.filter((s) => s.path === "/api/audit").slice(-1)[0];
const sent = async (seen: NonNullable<Setup["seen"]>, method: string, path: string) => {
  const find = () => seen.find((s) => s.method === method && s.path === path)?.body;
  await expect.poll(find).toBeTruthy();
  return find();
};

test("empty states: no agents, agents switched off", async ({ page }) => {
  await setup(page);
  await page.goto("/agents");
  await expect(page.getByRole("heading", { name: "Agents" })).toBeVisible();
  await expect(page.getByTestId("agents-empty")).toContainText("You have no agents yet.");
  await expect(page.getByRole("button", { name: "New agent" })).toBeVisible();
  await expect(page.getByTestId("agents-table")).toHaveCount(0);
  await snap(page, "agents-empty");

  await page.unrouteAll();
  await setup(page, { enabled: false });
  await page.goto("/agents");
  await expect(page.getByText("Agents are switched off by your administrator")).toBeVisible();
  await expect(page.getByRole("button", { name: "New agent" })).toHaveCount(0);
  await expect(page.getByTestId("agents-empty")).toHaveCount(0);
});

test("list: owner, declared platform, kind, last used, tools, state; no audit trail says unknown", async ({ page }) => {
  const agents = [
    agent({ name: "grok-bot-x7k2pq", displayName: "Grok Bot for sales", scope: ["crm/read_contact", "wiki"] }),
    agent({ name: "claude-shared-q1w2e3", displayName: "Claude for the team", platform: "claude-ai", owner: "user09@example.com", scope: [] }),
    agent({ name: "nightly-report", displayName: "Nightly report", mode: "itself", owner: "group:platform", group: "ops", identity: "nightly-report@svc.ambit.internal", platform: "my-bot", state: "pending" }),
  ];
  const keys = [key({ id: "k1", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:30:00Z" }), key({ id: "k2", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-21T08:30:00Z" })];
  await setup(page, { role: "admin", agents, keys });
  await page.goto("/agents");
  const row = (n: string) => page.getByTestId(`agent-row-${n}`);
  await expect(row("grok-bot-x7k2pq")).toContainText("Grok Bot for sales");
  await expect(row("grok-bot-x7k2pq")).toContainText("user09@example.com");
  await expect(row("grok-bot-x7k2pq")).toContainText("Grok Bot"); // the declared platform, as a name
  await expect(row("grok-bot-x7k2pq")).toContainText("Person");
  await expect(row("grok-bot-x7k2pq")).toContainText("2026-11-24"); // the newest of its two keys
  await expect(row("grok-bot-x7k2pq")).toContainText("1 server, 1 tool"); // wiki is one server, crm/read_contact one tool
  await expect(row("claude-shared-q1w2e3")).toContainText("Claude.ai");
  await expect(row("claude-shared-q1w2e3")).toContainText("not yet");
  await expect(row("claude-shared-q1w2e3")).toContainText("none");
  await expect(row("nightly-report")).toContainText("group:platform");
  await expect(row("nightly-report")).toContainText("my-bot"); // an unknown platform is shown as given
  await expect(row("nightly-report")).toContainText("Itself");
  await expect(row("nightly-report")).toContainText("Being set up");
  await expect(page.getByRole("columnheader", { name: "Declared platform" })).toHaveAttribute("title", /Ambit does not check it/);
  await snap(page, "agents-list");
  // the name opens the page, a click on the row opens the quick look
  await expect(row("grok-bot-x7k2pq").getByRole("link", { name: "Grok Bot for sales" })).toHaveAttribute("href", "/agents/grok-bot-x7k2pq");
  await row("grok-bot-x7k2pq").locator("td").nth(1).click();
  await expect(page).toHaveURL(/\/agents\?agent=grok-bot-x7k2pq$/);
  await expect(page.locator("[data-quick-look]").getByRole("heading", { name: "Grok Bot for sales" })).toBeVisible();
  await expect(page.locator("[data-quick-look]").getByText("crm/read_contact")).toBeVisible();

  await page.unrouteAll();
  await setup(page, { role: "admin", agents, keys: [], lastUsedAvailable: false, useAvailable: false });
  await page.goto("/agents");
  await expect(row("grok-bot-x7k2pq")).toContainText("unknown");
  await expect(page.getByTestId("no-audit-trail-note")).toContainText("no audit trail");

  // the summary of the agents (issue 407) is the answer when it has the agent; the keys are the fallback when it has not
  await page.unrouteAll();
  await setup(page, { role: "admin", agents, keys, use: [{ name: "grok-bot-x7k2pq", lastUsed: "2026-11-25T07:00:00Z", calls: 1, tools: [], toolsMore: 0 }] });
  await page.goto("/agents");
  await expect(row("grok-bot-x7k2pq")).toContainText("2026-11-25"); // the summary, not the newest key (2026-11-24)
  await page.unrouteAll();
  await setup(page, { role: "admin", agents, keys, useAvailable: false });
  await page.goto("/agents");
  await expect(row("grok-bot-x7k2pq")).toContainText("2026-11-24"); // no summary: the newest use of its keys
});

test("a person sees only their own agents and no itself-mode choice", async ({ page }) => {
  await setup(page, { agents: [agent({ name: "mine-aaaaaa", displayName: "Mine" }), agent({ name: "theirs-bbbbbb", displayName: "Theirs", owner: "user02@example.com" })] });
  await page.goto("/agents");
  await expect(page.getByTestId("agent-row-mine-aaaaaa")).toBeVisible();
  await expect(page.getByTestId("agent-row-theirs-bbbbbb")).toHaveCount(0);
  await page.getByRole("button", { name: "New agent" }).click();
  const form = page.getByRole("form", { name: "New agent" });
  await expect(form.getByRole("group", { name: "Kind of agent" })).toHaveCount(0);
  await expect(form.getByLabel("Account name")).toHaveCount(0);
});

test("create an agent: its page opens at its keys", async ({ page }) => {
  const seen: Setup["seen"] = [];
  await setup(page, { seen });
  await page.goto("/agents");
  await goTo(page, "Agents");
  await expect(page).toHaveURL(/\/agents$/);
  await page.getByRole("button", { name: "New agent" }).click();
  const form = page.getByRole("form", { name: "New agent" });
  await form.getByLabel("Name", { exact: true }).fill("Grok Bot for sales");
  await form.getByLabel("Declared platform").selectOption("grok");
  await expect(form).toContainText("Ambit does not check it");
  await form.getByLabel("All tools of crm").check();
  await form.getByLabel("All tools of wiki").check();
  await snap(page, "agents-new");
  await form.getByRole("button", { name: "Create agent" }).click();

  expect(await sent(seen, "POST", "/api/agents")).toEqual({ displayName: "Grok Bot for sales", platform: "grok", scope: ["crm", "wiki"] });
  // the new agent's page opens at its keys: a key comes next (the key flow is in agent-detail.spec.ts)
  await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq#keys$/);
  await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  await expect(page.getByText("Grok Bot (declared, not proved)")).toBeVisible();
  await expect(page.getByTestId("agent-scope")).toContainText("crm (all tools)");
  await expect(page.getByTestId("section-keys")).toContainText("No keys.");
  await expect(page.getByRole("button", { name: "New key" })).toBeVisible();
});

test("a bad platform name is explained and Create sends nothing; a console error is shown", async ({ page }) => {
  await setup(page);
  await page.goto("/agents");
  await page.getByRole("button", { name: "New agent" }).click();
  const form = page.getByRole("form", { name: "New agent" });
  await form.getByLabel("Name", { exact: true }).fill("Odd bot");
  await form.getByLabel("Declared platform").selectOption("__custom");
  await form.getByLabel("Platform name").fill("My Bot");
  await expect(form.getByRole("alert")).toContainText("lower-case letters");
  await form.getByRole("button", { name: "Create agent" }).click();
  await expect(form.getByRole("alert")).toContainText("lower-case letters"); // still shown; nothing was sent
  await form.getByLabel("Platform name").fill("my-bot");
  await expect(form.getByRole("alert")).toHaveCount(0);
  // the limit of the console: 409
  await page.route("**/api/agents", (r) => r.request().method() === "POST" ? r.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "agent limit reached" }) }) : r.fallback());
  await form.getByRole("button", { name: "Create agent" }).click();
  await expect(form.getByRole("alert")).toContainText("Agent limit reached.");
});

test("admins make an itself-mode agent with an account name, group and owner", async ({ page }) => {
  const seen: Setup["seen"] = [];
  await setup(page, { role: "admin", seen });
  await page.goto("/agents");
  await expect(page.getByTestId("agents-empty")).toContainText("There are no agents yet.");
  await page.getByRole("button", { name: "New agent" }).click();
  const form = page.getByRole("form", { name: "New agent" });
  await form.getByLabel("Itself.", { exact: false }).check();
  await form.getByLabel("Name", { exact: true }).fill("Nightly report");
  await form.getByLabel("Declared platform").selectOption("agentcore");
  await expect(form).toContainText("nightly-report@svc.ambit.internal");
  await form.getByLabel("Group").fill("ops");
  await form.getByLabel("Owner (optional)").fill("group:platform");
  await form.getByLabel("All tools of wiki").check();
  await form.getByRole("button", { name: "Create agent" }).click();
  expect(await sent(seen, "POST", "/api/agents")).toEqual({
    mode: "itself", displayName: "Nightly report", platform: "agentcore", scope: ["wiki"], group: "ops", owner: "group:platform" });
  await expect(page).toHaveURL(/\/agents\/nightly-report#keys$/);
  await expect(page.getByText("nightly-report@svc.ambit.internal")).toBeVisible();
  await expect(page.getByText("Itself (service account)")).toBeVisible();
});

test("Audit filters: agent, declared platform and entrance; the agent badge; owner moved; CSV columns", async ({ page }) => {
  const seen: Setup["seen"] = [];
  const calls = [
    agentCall("2026-11-25T09:00:00Z", { ingress: "public", agentOwnerNow: "user02@example.com" }),
    agentCall("2026-11-25T08:00:00Z", { server: "wiki", tool: "search", agentMode: "itself", agent: "nightly-report", email: "nightly-report@svc.ambit.internal", platformDeclared: "agentcore", agentOwnerAtIssue: "group:platform", agentOwnerNow: "group:platform" }),
    call("2026-11-25T07:00:00Z", { server: "wiki", tool: "search" }),
  ];
  await setup(page, { role: "admin", seen, calls });
  const params = () => new URLSearchParams(lastAudit(seen).search);
  const search = () => page.getByRole("button", { name: "Search" }).click();
  await page.goto("/audit");
  await expect(page.locator("#audit-ingress")).toBeEnabled(); // alone it lists every call through that entrance

  // one person: their own call and the call their agent made
  await page.locator("#audit-email").fill("user09@example.com");
  await search();
  const first = page.getByRole("row", { name: /tools\/call · read_contact/ });
  await expect(first.getByTestId("agent-badge")).toHaveText("agent");
  await expect(first.getByTestId("ingress-badge")).toHaveText("public");
  await expect(first.getByTestId("agent-detail")).toHaveCount(0); // a row is one line; the agent's facts are in the call panel
  await first.locator("td").first().click();
  const panel = page.locator("[data-quick-look]");
  await expect(panel).toContainText("Agent grok-bot-x7k2pq (person mode)");
  await expect(panel).toContainText("Declared platform");
  await expect(panel).toContainText("Grok Bot");
  await expect(panel).toContainText("Owner when the key was made");
  await expect(panel).toContainText("user09@example.com");
  await expect(panel).toContainText("Owner now");
  await expect(panel).toContainText("user02@example.com");
  const plainRow = page.getByRole("row", { name: /tools\/call · search/ });
  await expect(plainRow).toHaveCount(1);
  await expect(plainRow.getByTestId("agent-badge")).toHaveCount(0);
  await snap(page, "audit-agent");

  // one agent, without an email: an itself-mode agent; the owner is shown once when it did not change
  await page.locator("#audit-email").fill("");
  await page.locator("#audit-agent").fill("nightly-report");
  await search();
  const second = page.getByRole("row", { name: /tools\/call · search/ });
  await expect(second).toHaveCount(1);
  await second.locator("td").first().click();
  await expect(page.locator("[data-quick-look]")).toContainText("Agent nightly-report (itself mode)");
  await expect(page.locator("[data-quick-look]")).toContainText("AWS AgentCore");
  await expect(page.locator("[data-quick-look]")).toContainText("group:platform");
  await expect(second.getByTestId("ingress-badge")).toHaveCount(0);
  expect(params().get("email")).toBeNull();

  // a declared platform and the public entrance: the filters are ANDed by the console
  await page.locator("#audit-agent").fill("");
  await page.locator("#audit-platform").fill("grok");
  await expect(page.locator("#audit-ingress")).toBeEnabled();
  await page.locator("#audit-ingress").selectOption("public");
  await search();
  await expect(page.getByRole("row", { name: /tools\/call · read_contact/ })).toBeVisible();
  await expect(page.getByRole("row", { name: /tools\/call/ })).toHaveCount(1);
  expect([params().get("platform_declared"), params().get("ingress"), params().get("agent"), params().get("email")]).toEqual(["grok", "public", null, null]);
  await page.locator("#audit-ingress").selectOption("private");
  await search();
  await expect(page.getByText("No calls with the declared platform grok, through the private entrance in this period.")).toBeVisible();

  await page.locator("#audit-ingress").selectOption("public");
  await search();
  await expect(page.getByRole("row", { name: /tools\/call · read_contact/ })).toBeVisible();
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  expect(download.suggestedFilename()).toMatch(/^audit-grok-/);
  const text = (await (await import("node:fs/promises")).readFile((await download.path())!, "utf8"));
  const [head, row1] = text.split("\n");
  expect(head.endsWith(",agent,agent_mode,agent_owner_at_issue,agent_owner_now,platform_declared,grant_id,token_issuer,ingress,call_id,masked_places,withheld_reason,refusal,limit,limit_group,key_prefix,key_agent,person")).toBe(true);
  expect(row1.endsWith('"grok-bot-x7k2pq","person","user09@example.com","user02@example.com","grok","","","public","call-2026-11-25T09:00:00Z","","","","","","","",""')).toBe(true); // then the call ID, masked_places, withheld_reason, the five columns of #564 and person (empty here)
});

test("Audit: switching to another search sends only what applies to it", async ({ page }) => {
  const seen: Setup["seen"] = [];
  await setup(page, { role: "admin", seen, calls: [] });
  await page.goto("/audit");
  await page.locator("#audit-agent").fill("grok-bot-x7k2pq");
  await page.locator("#audit-ingress").selectOption("public");
  await page.locator("#audit-mode").selectOption("invalid");
  await page.getByRole("button", { name: "Search" }).click();
  const q = new URLSearchParams(lastAudit(seen).search);
  expect([q.get("invalidKey"), q.get("agent"), q.get("ingress"), q.get("platform_declared")]).toEqual(["true", null, null, null]);
});

test("Audit: a bad value in the link is ignored, not sent", async ({ page }) => {
  const seen: Setup["seen"] = [];
  await setup(page, { role: "admin", seen, calls: [] });
  await page.goto("/audit?agent=Bad%20Name&platform=grok");
  await expect(page.locator("#audit-agent")).toHaveValue("");
  await expect(page.locator("#audit-platform")).toHaveValue("grok");
  const q = new URLSearchParams(lastAudit(seen).search);
  expect([q.get("agent"), q.get("platform_declared")]).toEqual([null, "grok"]);
});

test("Audit: a link from the Agents page searches at once; an empty answer names the filters", async ({ page }) => {
  const seen: Setup["seen"] = [];
  await setup(page, { role: "admin", seen, calls: [] });
  await page.goto("/audit?agent=grok-bot-x7k2pq");
  await expect(page.locator("#audit-agent")).toHaveValue("grok-bot-x7k2pq");
  await expect(page.getByText("No calls of the agent grok-bot-x7k2pq in this period.")).toBeVisible();
  expect(lastAudit(seen).search).toContain("agent=grok-bot-x7k2pq");

  // an email alone still works as before
  await page.locator("#audit-agent").fill("");
  await page.locator("#audit-email").fill("user01@example.com");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByText("No calls by user01@example.com in this period.")).toBeVisible();
  const q = new URLSearchParams(lastAudit(seen).search);
  expect([q.get("email"), q.get("agent"), q.get("ingress")]).toEqual(["user01@example.com", null, null]);
});

test("Audit: without an audit trail the error is shown, not an empty list", async ({ page }) => {
  await setup(page, { role: "admin", auditError: "the audit store (ClickHouse) did not answer, so no results are shown" });
  await page.goto("/audit?agent=grok-bot-x7k2pq");
  await expect(page.getByRole("alert").filter({ hasText: "the audit store (ClickHouse) did not answer" })).toBeVisible();
  await expect(page.getByText("No calls of the agent")).toHaveCount(0);
});


