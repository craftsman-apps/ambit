import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { agent, key, password, setup, snap, type Setup } from "./agents-mock";

// The agent page /agents/<name>, its quick look (?agent=<name>) and the Change page (issues 482, 407, 461): what each kind of agent
// shows, every action with its confirm, the states of the kit, and what a person who may not change the agent does not see.
// The kit's contract for agents (URL, Back, keyboard, accessibility) is in detail-kit.spec.ts. Every API answer is a mock
// (agents-mock.ts): run it with AMBIT_URL=http://localhost:5198 against a dev server whose /api proxy points nowhere.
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

const sent = async (seen: NonNullable<Setup["seen"]>, method: string, path: string) => {
  const find = () => seen.find((s) => s.method === method && s.path === path)?.body;
  await expect.poll(find).toBeTruthy();
  return find();
};
const mine = (o: Partial<Parameters<typeof agent>[0]> = {}) => agent({ name: "grok-bot-x7k2pq", displayName: "Grok Bot for sales", scope: ["crm/read_contact", "wiki"], ...o });
const use = [{ name: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:32:00Z", calls: 3, refused: 3, toolsMore: 2,
  tools: [{ server: "crm", tool: "read_contact", calls: 2 }, { server: "wiki", tool: "search", calls: 1 }] }];
const section = (page: Page, id: string) => page.getByTestId(`section-${id}`);
const head = (page: Page) => page.getByRole("article").locator("header"); // the page's own header, not the top bar

test.describe("the page of an active agent", () => {
  test("header, facts, tools it may use, apps, keys, tools used, history, danger zone, in the order of the kit", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq", name: "grok connector", lastUsed: "2026-11-24T08:30:00Z" })], use, seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
    await expect(page.getByRole("article").getByText("grok-bot-x7k2pq", { exact: true })).toBeVisible();
    await expect(page.getByRole("navigation", { name: "Breadcrumb" })).toHaveText("You/Agents/grok-bot-x7k2pq");
    const header = head(page);
    await expect(header).toContainText("Active");
    await expect(header.getByRole("button", { name: "Stop agent" })).toBeVisible();
    await expect(header.getByLabel("More actions")).toBeVisible();
    // facts
    await expect(page.getByText("user09@example.com (its owner, with the owner's access)")).toBeVisible();
    await expect(page.getByText("Person (acts as its owner)")).toBeVisible();
    await expect(page.getByText("Grok Bot (declared, not proved)")).toBeVisible();
    // the sections, in order
    const ids = await page.locator("section[data-testid^='section-']").evaluateAll((els) => els.map((e) => e.getAttribute("data-testid")));
    expect(ids).toEqual(["section-scope", "section-apps", "section-keys", "section-used", "section-history", "section-danger"]);
    await expect(section(page, "scope")).toContainText("crm/read_contact");
    await expect(section(page, "scope")).toContainText("wiki (all tools)");
    await expect(section(page, "scope").getByRole("link", { name: "Change" })).toHaveAttribute("href", "/agents/grok-bot-x7k2pq/edit");
    await expect(section(page, "keys").getByRole("link", { name: "grok connector" })).toHaveAttribute("href", "/keys?key=k1");
    await expect(section(page, "keys")).toContainText("ambit_AbCdE");
    await expect(section(page, "keys")).toContainText("2026-11-24");
    // tools used (issue 407): from the summary, for the owner too; the last use is the agent's, not a key's
    await expect(section(page, "used")).toContainText("Last used: 2026-11-24 08:32:00 UTC");
    await expect(page.getByTestId("last-used-source")).toContainText("the newest call with the agent's name, from the audit trail");
    await expect(page.getByTestId("refused")).toContainText("Refused by policy: 3 calls.");
    await expect(page.getByTestId("refused")).toContainText("A call with a key that was already deleted is not counted.");
    await expect(section(page, "used")).toContainText("crm · read_contact × 2");
    await expect(section(page, "used")).toContainText("wiki · search × 1");
    await expect(section(page, "used")).toContainText("and 2 other tools.");
    await expect(section(page, "used").getByRole("link", { name: "Search Audit for this agent" })).toHaveCount(0); // Audit is for admins
    expect(seen.find((s) => s.path === "/api/usage/agents")?.search).toBe("?agent=grok-bot-x7k2pq");
    await expect(section(page, "history")).toContainText("Created by user09@example.com.");
    await expect(section(page, "history").getByRole("link", { name: /stop evidence/ })).toHaveCount(0);
    await snap(page, "agents-page");
  });

  test("an admin sees the link to Audit; no audit trail says not known; a failed summary fails that section only", async ({ page }) => {
    await setup(page, { role: "admin", agents: [mine({ owner: "user10@example.com" })], use });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "used").getByRole("link", { name: "Search Audit for this agent" })).toBeVisible();
    await section(page, "used").getByRole("link", { name: "Search Audit for this agent" }).click();
    await expect(page).toHaveURL(/\/audit\?agent=grok-bot-x7k2pq$/);

    await page.goto("about:blank"); // leave the page before the next person is mocked: an open page asks /api/me again when it gets focus, and would load itself again in the middle of the next goto (#641, as in server-new.spec.ts)
    await page.unrouteAll();
    await setup(page, { agents: [mine()], useAvailable: false });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("no-audit-trail")).toContainText("Not known: the console has no audit trail");
    await expect(page.getByTestId("last-used")).toHaveCount(0); // no key has been used either: nothing to show, nothing invented
    await expect(page.getByTestId("refused")).toHaveCount(0);

    // no audit trail, but a key carries a last use: the page shows it and says it is the key's, not the agent's
    await page.unrouteAll();
    await setup(page, { agents: [mine()], useAvailable: false, keys: [key({ id: "k1", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-23T07:00:00Z" }), key({ id: "k2", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:00:00Z" })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("no-audit-trail")).toBeVisible();
    await expect(page.getByTestId("last-used")).toContainText("Last used: 2026-11-24 08:00:00 UTC");
    await expect(page.getByTestId("last-used-source")).toContainText("the newest use of a key of this agent that still exists");
    await expect(page.getByTestId("refused")).toHaveCount(0); // refusals are not known without the audit trail

    // the counting began inside the 30 days (no backfill): the page says from which day it counts, and still says no call was counted
    await page.unrouteAll();
    await setup(page, { agents: [mine()], useSince: new Date(Date.now() - 2 * 864e5).toISOString().slice(0, 10), use: [{ name: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:32:00Z", calls: 0, tools: [], toolsMore: 0 }] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("counted-since")).toContainText("The tools are counted since");

    // the summary table is not there yet: the last use is known, the tools are not, and the page does not say "no calls"
    await page.unrouteAll();
    await setup(page, { agents: [mine()], useSummary: false, use: [{ name: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:32:00Z", calls: 0, tools: [], toolsMore: 0 }] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("no-tool-counts")).toContainText("The tools are not counted yet");
    await expect(page.getByTestId("last-used")).toContainText("2026-11-24 08:32:00 UTC");
    await expect(section(page, "used").getByText(/No accepted tool call by this agent/)).toHaveCount(0);

    await page.unrouteAll();
    await setup(page, { agents: [mine()], useStatus: 503 });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "used").getByText("the audit store (ClickHouse) did not answer")).toBeVisible({ timeout: 15_000 });
    await expect(section(page, "used").getByRole("button", { name: "Retry" })).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
    await expect(section(page, "keys")).toBeVisible();
  });

  test("refused calls: a count with its meaning, 0 when none; the audit trail's last use wins over a key's; no count while the tools are unknown", async ({ page }) => {
    await setup(page, { agents: [mine()], use: [{ name: "grok-bot-x7k2pq", lastUsed: null, calls: 0, refused: 0, tools: [], toolsMore: 0 }],
      keys: [key({ id: "k1", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:00:00Z" })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("refused")).toContainText("Refused by policy: 0 calls.");
    // the audit trail has no call with the agent's name, a key was used: the key's time, labelled as the key's
    await expect(page.getByTestId("last-used-source")).toContainText("a key of this agent");

    await page.unrouteAll();
    await setup(page, { agents: [mine()], use: [{ name: "grok-bot-x7k2pq", lastUsed: "2026-11-25T09:00:00Z", calls: 0, refused: 1, tools: [], toolsMore: 0 }],
      keys: [key({ id: "k1", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:00:00Z" })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("refused")).toContainText("Refused by policy: 1 call.");
    await expect(page.getByTestId("last-used")).toContainText("2026-11-25 09:00:00 UTC");
    await expect(page.getByTestId("last-used-source")).toContainText("from the audit trail");

    await page.unrouteAll();
    await setup(page, { agents: [mine()], useSummary: false, use: [{ name: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:32:00Z", calls: 0, refused: 0, tools: [], toolsMore: 0 }] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("no-tool-counts")).toBeVisible();
    await expect(page.getByTestId("refused")).toHaveCount(0); // not counted yet is not "0 refused"
  });

  test("an agent that was never used says so", async ({ page }) => {
    await setup(page, { agents: [mine()], use: [] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "used")).toContainText("Last used: not yet");
    await expect(section(page, "used")).toContainText("No accepted tool call by this agent in the last 30 days.");
  });

  test("the audit store is not read again by a refresh of the list, a return to the window, or a stop (a clock that runs on its own)", async ({ page }) => {
    await page.clock.install();
    const seen: Setup["seen"] = [];
    const calls = (path: string) => seen.filter((s) => s.path === path).length;
    await setup(page, { agents: [mine()], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq" })], use, seen });
    await page.goto("/agents");
    await expect(page.getByTestId("agent-row-grok-bot-x7k2pq")).toBeVisible();
    await expect.poll(() => calls("/api/usage/agents")).toBe(1);
    const list = calls("/api/agents");
    await page.clock.runFor(61_000); // the list asks again every minute
    await expect.poll(() => calls("/api/agents")).toBeGreaterThan(list);
    await page.evaluate(() => { window.dispatchEvent(new Event("focus")); document.dispatchEvent(new Event("visibilitychange")); });
    await page.clock.runFor(1_000);
    expect(calls("/api/usage/agents")).toBe(1);

    // the page: Tools used is read once; a stop, and the polls that follow it, do not read it again
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "used")).toContainText("Last used: 2026-11-24 08:32:00 UTC");
    const used = calls("/api/usage/agents");
    await page.getByRole("button", { name: "Stop agent" }).click();
    await page.getByRole("alertdialog", { name: "Stop agent" }).getByRole("button", { name: "Stop agent" }).click();
    await sent(seen, "POST", "/api/agents/grok-bot-x7k2pq/stop");
    for (let i = 0; i < 4; i++) await page.clock.runFor(2_000); // the page asks again every 2 seconds while it stops
    await expect(page.getByTestId("problems").or(page.getByText("Stopped: confirmed on every gateway"))).toBeVisible();
    expect(calls("/api/usage/agents")).toBe(used);
  });

  test("Stop: the confirm names the agent and promises nothing; Stopped shows only after the console confirmed, with the measured time; then Start", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq" })], seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("button", { name: "Stop agent" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Stop agent" });
    await expect(dialog).toContainText("Stop Grok Bot for sales?");
    await expect(dialog).toContainText("The page shows Stopped only after every gateway has confirmed the stop.");
    await expect(dialog).toContainText("A call that is already on its way can still be accepted until then.");
    await expect(dialog).not.toContainText(/zero|no call/i);
    await expect(dialog.getByRole("button", { name: "Keep it running" })).toBeFocused();
    await snap(page, "agents-stop-confirm");
    await dialog.getByRole("button", { name: "Stop agent" }).click();
    expect(await sent(seen, "POST", "/api/agents/grok-bot-x7k2pq/stop")).toEqual({});
    await expect(page.getByTestId("problems")).toContainText("Stopping since 2026-11-25 10:00:00 UTC");
    await expect(page.getByTestId("problems")).toContainText("Until then a call can still be accepted.");
    await expect(head(page)).toContainText("Stopping");
    await expect(section(page, "keys").getByRole("button", { name: "New key" })).toHaveCount(0);
    await snap(page, "agents-stopping");
    // the page asks again every 2 seconds and shows Stopped when the console says so
    await expect(head(page)).toContainText("Stopped", { timeout: 15_000 });
    await expect(page.getByTestId("problems")).toHaveCount(0);
    await expect(section(page, "history")).toContainText("confirmed on every gateway 8 seconds after the request (measured)");
    await expect(section(page, "history")).toContainText("The keys stay deleted.");
    await expect(page.locator("body")).not.toContainText(/zero calls|no call will/i);
    await expect(page.getByRole("link", { name: "Change" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Stop agent" })).toHaveCount(0);
    await snap(page, "agents-stopped");
    await page.getByRole("button", { name: "Start agent" }).click();
    expect(await sent(seen, "POST", "/api/agents/grok-bot-x7k2pq/start")).toEqual({});
    await expect(head(page)).toContainText("Active");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeVisible();
    await expect(section(page, "keys").getByRole("button", { name: "New key" })).toBeVisible();
  });

  test("Keep it running closes the confirm and returns focus to the Stop button", async ({ page }) => {
    await setup(page, { agents: [mine()] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("button", { name: "Stop agent" }).click();
    await page.getByRole("button", { name: "Keep it running" }).click();
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeFocused();
  });

  test("New key: a form with its mistakes shown, the key shown once, then only its start; Revoke asks first", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], seen, keyDelayMs: 800, maxDays: 30 });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "keys")).toContainText("No keys. The agent cannot call anything until it has a key.");
    await page.getByRole("button", { name: "New key" }).click();
    const form = page.getByRole("form", { name: "New key for the agent" });
    await expect(form.getByLabel("End date").locator("option")).toHaveText(["30 days from now"]); // apiKeys.maxDays is 30
    await form.getByRole("button", { name: "Create key" }).click();
    await expect(form.getByRole("alert").first()).toBeVisible(); // the empty name is shown with its reason
    await form.getByLabel("Key name").fill("grok connector");
    await form.getByLabel("Source address ranges (optional)").fill("203.0.113.0/24\n2001:db8::/32");
    await form.getByRole("button", { name: "Create key" }).click();
    await expect(form.getByRole("button", { name: "Cancel" })).toBeDisabled(); // while the key is made, the form cannot be closed
    expect(await sent(seen, "POST", "/api/agents/grok-bot-x7k2pq/keys")).toEqual({ name: "grok connector", days: 30, sourceRanges: ["203.0.113.0/24", "2001:db8::/32"] });
    const shown = page.getByTestId("agent-key-created");
    await expect(shown).toContainText("This is the only time the key is shown");
    const plain = (await page.getByTestId("new-key").textContent())!;
    expect(plain).toMatch(/^ambit_[0-9A-Za-z]{43}$/);
    await expect(page.getByTestId("agent-header")).toContainText(`Authorization: Bearer ${plain}`);
    await snap(page, "agents-key-shown");
    await shown.getByRole("button", { name: "Done" }).click();
    await expect(page.getByTestId("new-key")).toHaveCount(0);
    expect(await page.content()).not.toContain(plain);
    expect(page.url()).not.toContain(plain);
    const row = section(page, "keys").getByRole("row", { name: /grok connector/ });
    await expect(row).toContainText("203.0.113.0/24, 2001:db8::/32");
    await row.getByRole("button", { name: "Revoke" }).click();
    await expect(row.getByRole("button", { name: "Keep it" })).toBeVisible();
    await row.getByRole("button", { name: "Revoke key" }).click();
    await expect(section(page, "keys").getByRole("row", { name: /grok connector/ })).toHaveCount(0);
  });

  test("Delete: in the danger zone and in the menu, with a confirm that names the agent; the list follows", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq" })], seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByLabel("More actions").click();
    await page.getByRole("link", { name: "Delete agent…" }).click();
    await expect(page).toHaveURL(/#danger$/);
    const zone = section(page, "danger");
    await zone.getByRole("button", { name: "Delete agent" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Delete agent" });
    await expect(dialog).toContainText("Delete Grok Bot for sales and its 1 live key?");
    await expect(dialog.getByRole("button", { name: "Keep it" })).toBeFocused();
    await dialog.getByRole("button", { name: "Keep it" }).click();
    expect(seen.some((s) => s.method === "DELETE" && s.path === "/api/agents/grok-bot-x7k2pq")).toBe(false);
    await zone.getByRole("button", { name: "Delete agent" }).click();
    await page.getByRole("alertdialog", { name: "Delete agent" }).getByRole("button", { name: "Delete agent" }).click();
    await expect(page).toHaveURL(/\/agents$/);
    await expect(page.getByTestId("agents-empty")).toBeVisible();
  });

  test("Save connections: an agent that changed after the boxes were ticked drops the draft, and a save sends the version the draft was made on (#666)", async ({ page }) => {
    const agents = [mine()];
    const seen: Setup["seen"] = [];
    await setup(page, { agents, seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    const consent = page.getByTestId("consent");
    const slack = consent.getByLabel("May use my Slack connection");
    await slack.check();
    await expect(consent.getByRole("button", { name: "Save connections" })).toBeEnabled();
    agents[0].scope = ["wiki"]; // another session narrows the scope: the version is new, the consent is the same
    agents[0].version = "u1.2";
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    await expect(slack).not.toBeChecked(); // the old draft is gone
    await expect(consent.getByRole("button", { name: "Save connections" })).toBeDisabled();
    await slack.check();
    await consent.getByRole("button", { name: "Save connections" }).click();
    expect(await sent(seen, "PATCH", "/api/agents/grok-bot-x7k2pq")).toEqual({ connectionConsent: ["slack"], version: "u1.2" });
  });

  test("Save connections: none ticked by default; the owner ticks one and saves; it gives nothing alone", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    const consent = page.getByTestId("consent");
    await expect(consent).toContainText("Nothing is ticked by default.");
    await expect(consent).toContainText("Ticking gives nothing by itself");
    const slack = consent.getByLabel("May use my Slack connection");
    await expect(slack).not.toBeChecked();
    await expect(consent.getByLabel("May use my Jira connection")).not.toBeChecked();
    await expect(consent).toContainText("(not connected yet)");
    await expect(consent.getByRole("button", { name: "Save connections" })).toBeDisabled();
    await slack.check();
    await consent.getByRole("button", { name: "Save connections" }).click();
    expect(await sent(seen, "PATCH", "/api/agents/grok-bot-x7k2pq")).toEqual({ connectionConsent: ["slack"], version: "u1.1" });
    await expect(consent.getByText("Saved.")).toBeVisible();
    await expect(consent.getByLabel("May use my Slack connection")).toBeChecked();
    await snap(page, "agents-consent");
  });

  test("consent: an unknown name can be removed; no connections says so; an admin sees another person's list read-only; an itself-mode agent has none", async ({ page }) => {
    await setup(page, { agents: [mine({ connectionConsent: ["slack", "old-app"] })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("consent")).toContainText("not a connection of yours: old-app");
    await page.getByTestId("consent").getByRole("button", { name: "Remove them" }).click();
    await expect(page.getByTestId("consent")).not.toContainText("old-app");

    await page.unrouteAll();
    await setup(page, { agents: [mine()], connections: [] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByTestId("consent")).toContainText("There are no apps with their own sign-in.");

    await page.goto("about:blank"); // leave the page before the next person is mocked: an open page asks /api/me again when it gets focus, and would load itself again in the middle of the next goto (#641, as in server-new.spec.ts)
    await page.unrouteAll();
    const theirs = agent({ name: "theirs-bbbbbb", displayName: "Theirs", owner: "user02@example.com", manageable: false, connectionConsent: ["slack"] });
    const itself = agent({ name: "nightly-report", displayName: "Nightly", mode: "itself", owner: "group:platform", identity: "nightly-report@svc.ambit.internal" });
    await setup(page, { role: "admin", agents: [theirs, itself] });
    await page.goto("/agents/theirs-bbbbbb");
    await expect(page.getByTestId("consent-list")).toContainText("Allowed: slack");
    await expect(page.getByTestId("consent").getByRole("checkbox")).toHaveCount(0);
    await page.goto("/agents/nightly-report");
    await expect(page.getByTestId("consent-itself")).toHaveText("An itself-mode agent gets no app connections in 0.6.0.");
  });
});

test.describe("an itself-mode agent and an orphan agent", () => {
  const itself = (o: Partial<Parameters<typeof agent>[0]> = {}) => agent({ name: "nightly-report", displayName: "Nightly report", mode: "itself", owner: "group:platform", group: "ops",
    identity: "nightly-report@svc.ambit.internal", platform: "agentcore", ...o });

  test("calls as its service account, which an admin can open; its group is a fact", async ({ page }) => {
    await setup(page, { role: "admin", agents: [itself()] });
    await page.goto("/agents/nightly-report");
    await expect(page.getByText("nightly-report@svc.ambit.internal")).toBeVisible();
    await expect(page.getByRole("link", { name: "Service accounts" })).toHaveAttribute("href", "/settings/service-accounts");
    await expect(page.getByText("Itself (service account)")).toBeVisible();
    await expect(page.getByText("AWS AgentCore (declared, not proved)")).toBeVisible();
    await expect(page.getByText("ops", { exact: true })).toBeVisible();
  });

  test("the owner left: the banner says so, and an admin moves the agent", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { role: "admin", agents: [itself({ owner: "former@example.com", orphanedAt: "2026-11-24T08:00:00Z" })], seen });
    await page.goto("/agents/nightly-report");
    await expect(page.getByTestId("problems")).toContainText("The owner of this agent left on 2026-11-24 08:00:00 UTC.");
    await expect(page.getByTestId("problems")).toContainText("Then it is stopped.");
    await expect(section(page, "history")).toContainText("The owner left. The agent was marked orphaned.");
    await page.getByLabel("New owner").fill("group:platform");
    await page.getByRole("button", { name: "Move agent" }).click();
    expect(await sent(seen, "PUT", "/api/agents/nightly-report/owner")).toEqual({ owner: "group:platform" });
    await expect(page.getByTestId("problems")).toHaveCount(0); // the mock clears orphanedAt: the page asks again
  });

  test("an orphan agent is not moved by a person; a pending agent says its account is not ready", async ({ page }) => {
    await setup(page, { agents: [itself({ owner: "user09@example.com", orphanedAt: "2026-11-24T08:00:00Z", state: "pending", manageable: false })] });
    await page.goto("/agents/nightly-report");
    await expect(page.getByTestId("problems")).toContainText("The service account of this agent is not ready yet.");
    await expect(page.getByRole("button", { name: "Move agent" })).toHaveCount(0);
  });
});

test.describe("the page of a stopped agent: history and evidence (issue 461)", () => {
  const stopped = (o: Partial<Parameters<typeof agent>[0]> = {}) => mine({ state: "stopped", stopRequestedAt: "2026-11-25T09:59:30Z", stoppedAt: "2026-11-25T09:59:38Z", ...o });

  test("the history lists the steps with their times; an admin gets the evidence link with its honest text; a person does not", async ({ page }) => {
    await setup(page, { role: "admin", agents: [stopped({ owner: "user02@example.com", manageable: false })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    const rows = page.getByTestId("agent-history").getByRole("listitem");
    await expect(rows).toHaveCount(3);
    await expect(rows.nth(0)).toContainText("Created by user09@example.com.");
    await expect(rows.nth(1)).toContainText("2026-11-25 09:59:30 UTC");
    await expect(rows.nth(1)).toContainText("Stop requested. The keys are deleted first.");
    await expect(rows.nth(2)).toContainText("Stopped: confirmed on every gateway 8 seconds after the request (measured)");
    await expect(section(page, "history")).toContainText("The record keeps the latest stop only.");
    const link = page.getByRole("link", { name: "Download the stop evidence (agent-stop.zip)" });
    await expect(link).toHaveAttribute("href", "/api/evidence/agent-stop/grok-bot-x7k2pq.zip");
    await expect(link).toHaveAttribute("download", "");
    // the text names what is counted, and what is not: a refused call with a key that was already deleted is not in the file
    await expect(section(page, "history")).toContainText("the calls with the agent's name after the request (accepted and refused), counted.");
    await expect(section(page, "history")).toContainText("A call with a key that was already deleted is not in it.");
    await expect(section(page, "history")).not.toContainText("the calls that were accepted after the request");
    await expect(page.getByRole("button", { name: "Start agent" })).toBeVisible();
    await snap(page, "agents-evidence");

    await page.goto("about:blank"); // leave the page before the next person is mocked: an open page asks /api/me again when it gets focus, and would load itself again in the middle of the next goto (#641, as in server-new.spec.ts)
    await page.unrouteAll();
    await setup(page, { agents: [stopped()] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("link", { name: /stop evidence/ })).toHaveCount(0);
  });

  test("the evidence link downloads the file the console serves", async ({ page }) => {
    await setup(page, { role: "admin", agents: [stopped({ owner: "user02@example.com", manageable: false })] });
    await page.route("**/api/evidence/agent-stop/grok-bot-x7k2pq.zip", (r) => r.fulfill({ status: 200, contentType: "application/zip",
      headers: { "Content-Disposition": 'attachment; filename="agent-stop-grok-bot-x7k2pq.zip"' }, body: "PK" }));
    await page.goto("/agents/grok-bot-x7k2pq");
    const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("link", { name: "Download the stop evidence (agent-stop.zip)" }).click()]);
    expect(download.suggestedFilename()).toMatch(/grok-bot-x7k2pq\.zip$/);
  });

  test("a stop that is not confirmed after 60 seconds, and a full stop list, are in the banner and in the history; a confirmed stop has no such row", async ({ page }) => {
    await setup(page, { agents: [mine({ state: "stopping", stopRequestedAt: "2026-11-25T09:58:00Z", stopNotConfirmedAt: "2026-11-25T09:59:00Z", stopUnlisted: true })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    const banner = page.getByTestId("problems");
    await expect(banner.getByRole("status").first()).toContainText("The stop is not confirmed on every gateway after 60 seconds (since 2026-11-25 09:59:00 UTC)");
    await expect(banner.getByRole("status").nth(1)).toContainText("The stop list is full (1,000 agents)");
    await expect(section(page, "history")).toContainText("Not confirmed on every gateway after 60 seconds.");
    await expect(head(page)).toContainText("Stopping"); // stays: the mock does not confirm it

    await page.unrouteAll();
    await setup(page, { agents: [stopped()] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "history")).not.toContainText("Not confirmed");
  });

  test("Start is refused while the proxies drop the keys: the console's reason is shown, the agent stays stopped", async ({ page }) => {
    await setup(page, { agents: [stopped()], startError: "wait one minute after the keys were deleted, then start the agent" });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("button", { name: "Start agent" }).click();
    await expect(page.getByRole("alert").filter({ hasText: "wait one minute after the keys were deleted" })).toBeVisible();
    await expect(head(page)).toContainText("Stopped");
  });

  test("a stopped agent cannot be changed and gets no new key", async ({ page }) => {
    await setup(page, { agents: [stopped()] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("link", { name: "Change" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "New key" })).toHaveCount(0);
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    await expect(page.getByText("This agent cannot be changed now: it is not active.")).toBeVisible();
  });
});

test.describe("who may change", () => {
  test("a person who may not change the agent sees no change action", async ({ page }) => {
    await setup(page, { agents: [mine({ manageable: false })], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq" })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
    for (const name of ["Stop agent", "Start agent", "Change", "New key", "Revoke", "Save connections", "Delete agent"]) {
      await expect(page.getByRole("button", { name })).toHaveCount(0);
    }
    await expect(page.getByRole("link", { name: "Change" })).toHaveCount(0);
    await expect(page.getByLabel("More actions")).toHaveCount(0);
    await expect(page.getByTestId("section-danger")).toHaveCount(0);
    await expect(page.getByTestId("consent-list")).toBeVisible(); // the list of allowed apps is read-only
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    await expect(page.getByText("Only the owner of this agent, or an admin for an itself-mode agent, can change it.")).toBeVisible();
    await expect(page.getByRole("form", { name: "Change the agent" })).toHaveCount(0);
  });

  test("an admin can stop, revoke a key and delete another person's agent, but not change it", async ({ page }) => {
    const agents = [agent({ name: "theirs-bbbbbb", displayName: "Theirs", owner: "user02@example.com", manageable: false })];
    await setup(page, { role: "admin", agents, keys: [key({ id: "k9", agent: "theirs-bbbbbb", name: "their key" })] });
    await page.goto("/agents/theirs-bbbbbb");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeVisible();
    await expect(page.getByTestId("section-danger")).toBeVisible();
    const row = page.getByRole("row", { name: /their key/ });
    await row.getByRole("button", { name: "Revoke" }).click();
    await row.getByRole("button", { name: "Revoke key" }).click();
    await expect(page.getByRole("row", { name: /their key/ })).toHaveCount(0);
    await expect(page.getByRole("link", { name: "Change" })).toHaveCount(0); // only the owner changes a person-mode agent
    await expect(page.getByRole("button", { name: "New key" })).toHaveCount(0);
  });
});

test.describe("the Change page (issue 505: the shared name field and field errors)", () => {
  test("it changes the name, the platform and the scope, then returns to the page", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine({ scope: ["crm/read_contact"] })], seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("link", { name: "Change" }).click();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq\/edit$/);
    await expect(page.getByRole("heading", { level: 1, name: "Change Grok Bot for sales" })).toBeVisible();
    await expect(page.getByRole("navigation", { name: "Breadcrumb" })).toHaveText("You/Agents/grok-bot-x7k2pq/Change");
    const form = page.getByRole("form", { name: "Change the agent" });
    await expect(form.getByLabel("Name", { exact: true })).toHaveValue("Grok Bot for sales");
    await form.getByLabel("Name", { exact: true }).fill("Grok Bot for support");
    await form.getByLabel("All tools of wiki").check();
    await form.getByRole("button", { name: "Save" }).click();
    expect(await sent(seen, "PATCH", "/api/agents/grok-bot-x7k2pq")).toEqual({ displayName: "Grok Bot for support", platform: "grok", scope: ["crm/read_contact", "wiki"], version: "u1.1" });
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
    await expect(section(page, "scope")).toContainText("wiki (all tools)");
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for support" })).toBeVisible();
  });

  test("every mistake is shown next to its field with its reason; Save sends nothing until it is fixed; Cancel goes back", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], seen });
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    const form = page.getByRole("form", { name: "Change the agent" });
    await form.getByLabel("Name", { exact: true }).fill("");
    await form.getByLabel("Declared platform").selectOption("__custom");
    await form.getByLabel("Platform name").fill("My Bot");
    await form.getByRole("button", { name: "Save" }).click();
    await expect(form.getByLabel("Name", { exact: true })).toBeFocused();
    await expect(form.getByRole("alert").filter({ hasText: "lower-case letters" })).toBeVisible();
    await expect(form.getByTestId("still-to-do")).toBeVisible();
    expect(seen.some((s) => s.method === "PATCH")).toBe(false);
    await form.getByLabel("Name", { exact: true }).fill("Grok");
    await form.getByLabel("Platform name").fill("my-bot");
    await expect(form.getByRole("alert")).toHaveCount(0);
    // an answer of the console about a field is shown, not lost
    await page.route("**/api/agents/grok-bot-x7k2pq", (r) => r.request().method() === "PATCH"
      ? r.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "the platform name is taken", field: "platform" }) }) : r.fallback());
    await form.getByRole("button", { name: "Save" }).click();
    await expect(form.getByRole("alert")).toContainText("The platform name is taken.");
    await form.getByRole("button", { name: "Cancel" }).click();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
  });
});

test.describe("the quick look (?agent=)", () => {
  test("a row click opens sections 1 to 4 and no change action; the link opens the page; the list keeps its row selected", async ({ page }) => {
    await setup(page, { role: "admin", agents: [mine({ owner: "user10@example.com" }), agent({ name: "old-bot-aaaaaa", displayName: "Old bot", state: "stopped" })] });
    await page.goto("/agents");
    await page.getByTestId("agent-row-grok-bot-x7k2pq").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\/agents\?agent=grok-bot-x7k2pq$/);
    const panel = page.locator("[data-quick-look]");
    await expect(panel.getByRole("heading", { level: 2, name: "Grok Bot for sales" })).toBeVisible();
    await expect(panel).toContainText("Active");
    await expect(panel.getByText("crm/read_contact")).toBeVisible();
    await expect(panel.getByText("Grok Bot (declared, not proved)")).toBeVisible();
    for (const id of ["keys", "apps", "used", "history", "danger"]) await expect(panel.getByTestId(`section-${id}`)).toHaveCount(0);
    for (const name of ["Stop agent", "Change", "New key", "Delete agent"]) await expect(panel.getByRole("button", { name })).toHaveCount(0);
    await expect(panel.getByRole("link", { name: "Open full page →" })).toHaveAttribute("href", "/agents/grok-bot-x7k2pq");
    await snap(page, "agents-quick-look");
    await panel.getByRole("link", { name: "Open full page →" }).click();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
    await page.goBack();
    await expect(page.locator("[data-quick-look]")).toBeVisible();
  });

  test("the old link /agents?agent=<name> keeps working: it opens the agent's panel, with the way to the page", async ({ page }) => {
    await setup(page, { agents: [mine()] });
    await page.goto("/agents?agent=grok-bot-x7k2pq");
    await expect(page.locator("[data-quick-look]").getByRole("heading", { name: "Grok Bot for sales" })).toBeVisible();
    await expect(page.locator("[data-quick-look]").getByRole("link", { name: "Open full page →" })).toBeVisible();
  });
});

test.describe("states of the kit", () => {
  test("loading shows the header and grey lines", async ({ page }) => {
    await setup(page, { agents: [mine()], useDelayMs: 1500 });
    await page.route("**/api/agents/grok-bot-x7k2pq", async (r) => { await new Promise((x) => setTimeout(x, 1000)); await r.fallback(); });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("status", { name: "Loading" }).first()).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  });

  test("not found, in the page and in the panel: a wrong name, or an agent of another person", async ({ page }) => {
    await setup(page, { agents: [mine()] });
    await page.goto("/agents/nobody-zzzzzz");
    await expect(page.getByText("There is no agent named nobody-zzzzzz. It may have been deleted.")).toBeVisible();
    await expect(page.getByRole("link", { name: "Back to Agents" })).toHaveAttribute("href", "/agents");
    await page.goto("/agents?agent=nobody-zzzzzz");
    await expect(page.locator("[data-quick-look]").getByText("There is no agent named nobody-zzzzzz. It may have been deleted.")).toBeVisible();
  });

  test("not allowed is told in words, never as a raw 403", async ({ page }) => {
    await setup(page, { agents: [mine()], oneStatus: 403 });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByText("You can see only the agents you own. Admins can see every agent.")).toBeVisible();
    await expect(page.locator("body")).not.toContainText(/403|forbidden/);
  });

  test("an API error is shown with Retry; the page comes when it works again", async ({ page }) => {
    const o: Setup = { agents: [mine()], oneStatus: 500 };
    await setup(page, o);
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByText("the console had a problem")).toBeVisible({ timeout: 15_000 });
    o.oneStatus = undefined;
    await page.getByRole("button", { name: "Retry" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  });

  test("an agent deleted while its page is open shows a banner and turns its actions off", async ({ page }) => {
    const drop = { name: "grok-bot-x7k2pq", value: false };
    await setup(page, { agents: [mine()], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq" })], drop });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeEnabled();
    drop.value = true;
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange"))); // the page reads the agent again
    await expect(page.getByTestId("deleted-banner")).toContainText("This agent was deleted.");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Delete agent" })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Revoke" })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Change" })).toBeDisabled();
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  });
});

test.describe("edge cases of the agent page (#574)", () => {
  test("leaving the page while a key is being made asks first; staying keeps the form and the key is shown", async ({ page }) => {
    const dialogs: string[] = [];
    let answer = false;
    page.on("dialog", (d) => { dialogs.push(d.message()); return answer ? d.accept() : d.dismiss(); });
    await setup(page, { agents: [mine()], keyDelayMs: 1500, maxDays: 30 });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("button", { name: "New key" }).click();
    const form = page.getByRole("form", { name: "New key for the agent" });
    await form.getByLabel("Key name").fill("grok connector");
    await form.getByRole("button", { name: "Create key" }).click();
    await expect(form.getByRole("button", { name: "Cancel" })).toBeDisabled();
    await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "Agents" }).click();
    await expect.poll(() => dialogs.length).toBe(1);
    expect(dialogs[0]).toContain("its secret is never shown");
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
    await expect(page.getByTestId("new-key")).toBeVisible({ timeout: 10_000 }); // the key is still shown once
    answer = true;
    await page.getByTestId("agent-key-created").getByRole("button", { name: "Done" }).click();
    await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "Agents" }).click();
    await expect(page).toHaveURL(/\/agents(\?.*)?$/);
    expect(dialogs.length).toBe(1); // no question once nothing is being made
  });

  test("a deleted agent stays deleted when a later read fails with a server error", async ({ page }) => {
    const drop = { name: "grok-bot-x7k2pq", value: false };
    const o: Setup = { agents: [mine()], keys: [key({ id: "k1", agent: "grok-bot-x7k2pq" })], drop };
    await setup(page, o);
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeEnabled();
    drop.value = true;
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    await expect(page.getByTestId("deleted-banner")).toBeVisible();
    o.oneStatus = 500;
    // this read is not tried again: the first 500 is the failed read
    let failures = 0;
    page.on("response", (r) => { if (r.url().includes("/api/agents/grok-bot-x7k2pq")) if (r.url().includes("/api/agents/grok-bot-x7k2pq") && r.status() === 500) failures++; });
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    await expect.poll(() => failures, { timeout: 20_000 }).toBe(1);
    await page.waitForTimeout(300);
    await expect(page.getByTestId("deleted-banner")).toBeVisible();
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeDisabled();
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  });

  test("Change: a change elsewhere keeps what was typed and says so; Start again takes the agent as it is", async ({ page }) => {
    const agents = [mine()];
    await setup(page, { agents });
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    const form = page.getByRole("form", { name: "Change the agent" });
    await form.getByLabel("Name", { exact: true }).fill("My own new name");
    await expect(page.getByTestId("changed-elsewhere")).toHaveCount(0);
    agents[0].displayName = "Renamed elsewhere";
    agents[0].rev += 1;
    agents[0].version = "u1.2";
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    await expect(page.getByTestId("changed-elsewhere")).toContainText("This agent was changed elsewhere");
    await expect(page.getByTestId("changed-elsewhere")).toContainText("Saving is refused");
    await expect(form.getByLabel("Name", { exact: true })).toHaveValue("My own new name");
    // Save sends the version of the page that was opened: the console refuses it, and the change elsewhere stays (#666)
    await form.getByRole("button", { name: "Save" }).click();
    await expect(form.getByRole("alert")).toContainText("changed after you opened the form");
    expect(agents[0].displayName).toBe("Renamed elsewhere");
    await page.getByRole("button", { name: "Start again from the agent as it is now" }).click();
    await expect(page.getByRole("form", { name: "Change the agent" }).getByLabel("Name", { exact: true })).toHaveValue("Renamed elsewhere");
    await expect(page.getByTestId("changed-elsewhere")).toHaveCount(0);
  });

  test("Change: a slow save that is cancelled still ends, but does not take the person back from where they went", async ({ page }) => {
    const seen: Setup["seen"] = [];
    await setup(page, { agents: [mine()], seen });
    await page.route("**/api/agents/grok-bot-x7k2pq", async (r) => {
      if (r.request().method() !== "PATCH") return r.fallback();
      await new Promise((ok) => setTimeout(ok, 1200));
      return r.fallback();
    });
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    const form = page.getByRole("form", { name: "Change the agent" });
    await form.getByLabel("Name", { exact: true }).fill("Grok Bot slow");
    await form.getByRole("button", { name: "Save" }).click();
    await form.getByRole("button", { name: "Cancel" }).click();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
    await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "Agents" }).click();
    await expect(page).toHaveURL(/\/agents(\?.*)?$/);
    await sent(seen, "PATCH", "/api/agents/grok-bot-x7k2pq"); // the save was sent
    await page.waitForTimeout(2000); // longer than the slow save
    await expect(page).toHaveURL(/\/agents(\?.*)?$/); // and it did not pull the person back to the agent page
  });

  test("on a phone, an old ?agent= link opens the agent page, not a panel", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page, { agents: [mine()] });
    await page.goto("/agents?agent=grok-bot-x7k2pq");
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  });

  test("the page's own links to the list on a phone: the Agents crumb stays on the list; only an address opened from outside goes to the page", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page, { agents: [mine()] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "Agents" }).click();
    await expect(page).toHaveURL(/\/agents\?agent=grok-bot-x7k2pq$/);
    await page.waitForTimeout(500);
    await expect(page).toHaveURL(/\/agents\?agent=grok-bot-x7k2pq$/); // not sent back to the page
    await expect(page.locator("[data-row='grok-bot-x7k2pq']")).toBeVisible(); // the list
  });

  test("a link inside the page does not ask while a key is being made", async ({ page }) => {
    const dialogs: string[] = [];
    page.on("dialog", (d) => { dialogs.push(d.message()); return d.dismiss(); });
    await setup(page, { agents: [mine()], keyDelayMs: 1500, maxDays: 30 });
    await page.goto("/agents/grok-bot-x7k2pq");
    await page.getByRole("button", { name: "New key" }).click();
    const form = page.getByRole("form", { name: "New key for the agent" });
    await form.getByLabel("Key name").fill("grok connector");
    await form.getByRole("button", { name: "Create key" }).click();
    await expect(form.getByRole("button", { name: "Cancel" })).toBeDisabled();
    await page.getByRole("navigation", { name: "On this page" }).getByRole("link", { name: "History" }).click();
    await page.waitForTimeout(300);
    expect(dialogs).toEqual([]);
    await expect(page.getByTestId("new-key")).toBeVisible({ timeout: 10_000 });
  });

  test("Change: a rename elsewhere with the same revision is noticed; Start again waits for a running save and then puts the focus in the form", async ({ page }) => {
    const agents = [mine()];
    await setup(page, { agents });
    await page.route("**/api/agents/grok-bot-x7k2pq", async (r) => {
      if (r.request().method() !== "PATCH") return r.fallback();
      await new Promise((ok) => setTimeout(ok, 1500)); // the console took the save at once, and answers late
      return r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(agents[0]) });
    });
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    const form = page.getByRole("form", { name: "Change the agent" });
    await form.getByRole("button", { name: "Save" }).click(); // a save is running
    agents[0].displayName = "Renamed elsewhere"; // rev is not changed by a rename; the version is
    agents[0].version = "u1.2";
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    const again = page.getByRole("button", { name: "Start again from the agent as it is now" });
    await expect(page.getByTestId("changed-elsewhere")).toBeVisible();
    await expect(again).toBeDisabled();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/, { timeout: 10_000 }); // the save ended and took the person back
  });

  test("Change: Start again puts the focus in the form", async ({ page }) => {
    const agents = [mine()];
    await setup(page, { agents });
    await page.goto("/agents/grok-bot-x7k2pq/edit");
    await expect(page.getByRole("form", { name: "Change the agent" })).toBeVisible();
    agents[0].displayName = "Renamed elsewhere";
    agents[0].version = "u1.2";
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    await page.getByRole("button", { name: "Start again from the agent as it is now" }).click();
    await expect(page.getByRole("form", { name: "Change the agent" }).getByLabel("Name", { exact: true })).toBeFocused();
  });

  test("when the usage read fails, the last use from the agent's keys is still shown, with the failure and Retry", async ({ page }) => {
    await setup(page, { agents: [mine()], useStatus: 500, keys: [key({ id: "k1", agent: "grok-bot-x7k2pq", lastUsed: "2026-11-24T08:30:00Z" })] });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(section(page, "used").getByRole("button", { name: "Retry" })).toBeVisible({ timeout: 15_000 });
    await expect(section(page, "used").getByTestId("last-used")).toContainText("2026-11-24 08:30:00 UTC");
  });
});

test.describe("accessibility (WCAG AA), light and dark, and a phone", () => {
  const axe = (page: Page) => new AxeBuilder({ page }).include("main").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]);
  const state = { agents: [mine({ connectionConsent: ["slack"] }), agent({ name: "old-bot-aaaaaa", displayName: "Old bot", state: "stopped", stopRequestedAt: "2026-11-25T09:59:30Z", stoppedAt: "2026-11-25T09:59:38Z" })],
    keys: [key({ id: "k1", agent: "grok-bot-x7k2pq", name: "grok connector" })], use };
  for (const scheme of ["light", "dark"] as const) {
    test(`the pages and the panel have no violations, ${scheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await setup(page, { ...state, role: "admin" });
      for (const path of ["/agents?agent=grok-bot-x7k2pq", "/agents/grok-bot-x7k2pq", "/agents/old-bot-aaaaaa", "/agents/grok-bot-x7k2pq/edit"]) {
        await page.goto(path);
        await expect(page.getByText("Loading…")).toHaveCount(0);
        await page.waitForLoadState("networkidle");
        const result = await axe(page).analyze();
        expect(result.passes.length).toBeGreaterThan(10);
        expect(result.violations.map((v) => `${path}: ${v.id} ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`)).toEqual([]);
      }
    });
  }

  test("at 390 px the page does not scroll sideways", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page, { ...state });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
    await page.waitForLoadState("networkidle");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
  });
});
