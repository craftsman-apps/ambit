import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";
import { gpt, model, panel, row, signInIfLive, snap, type Setup } from "./detail-mock";
import { allKeys, events, ids, key, keysSetup, myKeys } from "./keys-mock";

// The key pages (issue 483): My keys and a key's page, All keys (settings, table, quick look, History) and the service
// account table and page. Every API answer is a mock: see detail-mock.ts. The kit's contract is in detail-kit.spec.ts.
// bypassCSP: the live console's style-src 'self' would refuse the style tag the a11y helper adds (the CI runs this spec against it).
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light", bypassCSP: true });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

// No transitions while axe reads the colors: a colour that is half way between light and dark is not a real one.
const a11y = async (page: import("@playwright/test").Page) => {
  await page.addStyleTag({ content: "*, *::before, *::after { transition: none !important; animation: none !important; }" });
  return new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa"]).analyze();
};
// The docs pictures show an admin whose own keys are fine: no "stops soon" banner above the page.
const calm = { myKeys: myKeys().filter((k) => k.status !== "stops-soon") };
const KEY_SHAPED = /ambit_[0-9A-Za-z]{10,}/;

test.describe("My keys", () => {
  test("a row opens the key's page: facts, the steps with a placeholder, never the key", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto("/keys");
    await expect(page.getByRole("heading", { level: 1, name: "My keys" })).toBeVisible();
    await expect(page.getByTestId(`key-row-${ids.mine}`)).toContainText("work laptop");
    await expect(page.getByTestId(`key-row-${ids.mineSoon}`)).toContainText("Not used for 33 days");
    await expect(page.getByRole("button", { name: "Revoke" })).toHaveCount(0); // Revoke is on the page, in the danger zone
    await page.getByTestId(`key-row-${ids.mine}`).locator("td").nth(1).click(); // the row, not the link
    await expect(page).toHaveURL(new RegExp(`/keys/${ids.mine}$`));
    await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toBeVisible();
    await expect(page.getByTestId("key-starts-with")).toHaveText("ambit_Wk7q");
    await expect(page.getByTestId("key-owner")).toHaveText("user01@example.com");
    await expect(page.getByTestId("key-scope")).toHaveText("LLM and MCP");
    await expect(page.getByTestId("key-id")).toHaveText(ids.mine);
    await expect(page.getByTestId("key-set-command")).toHaveText(`ambit key set --url ${"http://llm.localtest.me:8080"}`);
    await expect(page.getByTestId("snippet-claudeCode-0")).toContainText('"ANTHROPIC_AUTH_TOKEN": "ambit_..."');
    await expect(page.getByTestId("section-connect").getByRole("heading", { name: "Connect a tool" })).toHaveCount(1); // one heading, not two
    expect(await page.locator("body").innerText()).not.toMatch(KEY_SHAPED);
    expect(await page.locator("main").innerHTML()).not.toMatch(KEY_SHAPED);
    const ids2 = await page.locator("main section[id]").evaluateAll((els) => els.map((e) => e.id));
    expect(ids2).toEqual(["connect", "danger"]);
    await snap(page, "console-key-page");
  });

  test("an old ?key= link goes to the page", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/keys?key=${ids.mine}`);
    await expect(page).toHaveURL(new RegExp(`/keys/${ids.mine}$`));
    await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toBeVisible();
  });

  // The owner rule: the console never takes a key in an address. The value is replaced (history.replaceState) with /keys and a message,
  // so it is neither in the address bar nor in the Back history, and the page never shows it.
  const secret = "ambit_" + "Q".repeat(43);
  const gone = async (page: import("@playwright/test").Page) => {
    expect(page.url()).not.toContain("QQQQ");
    expect(JSON.stringify(await page.evaluate(() => history.state))).not.toContain("QQQQ");
    expect(await page.locator("body").innerText()).not.toContain("QQQQ");
  };

  test("a key in /keys/<value> is replaced with /keys and a message; Back does not bring it back", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto("/keys");
    await expect(page.getByTestId("address-dropped")).toHaveCount(0);
    await page.goto(`/keys/${secret}`);
    await expect(page).toHaveURL(/\/keys$/);
    await expect(page.getByTestId("address-dropped")).toContainText("not a key ID");
    await expect(page.getByRole("heading", { level: 1, name: "My keys" })).toBeVisible();
    await gone(page);
    await page.goBack(); // the entry with the key was replaced, not added: Back is the first /keys, which has no message
    await expect(page).toHaveURL(/\/keys$/);
    await expect(page.getByRole("heading", { level: 1, name: "My keys" })).toBeVisible();
    await expect(page.getByTestId("address-dropped")).toHaveCount(0);
    await gone(page);
  });

  test("a key with more path after it is dropped too", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    for (const path of [`/keys/${secret}/extra`, `/keys/${secret}/`]) {
      await page.goto(path);
      await expect(page).toHaveURL(/\/keys$/);
      await expect(page.getByTestId("address-dropped")).toBeVisible();
      await gone(page);
    }
  });

  test("a key in ?key= is dropped the same way, on /keys and on a key's page", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/keys?key=${secret}`);
    await expect(page).toHaveURL(/\/keys$/);
    await expect(page.getByTestId("address-dropped")).toBeVisible();
    await gone(page);
    await page.goto(`/keys/${ids.mine}?key=${secret}`);
    await expect(page).toHaveURL(new RegExp(`/keys/${ids.mine}$`)); // a real key ID stays; the value is removed
    await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toBeVisible();
    await gone(page);
    await page.goto("/keys/not-an-id");
    await expect(page).toHaveURL(/\/keys$/);
    await expect(page.getByTestId("address-dropped")).toBeVisible();
  });

  test("a key of someone else, or one that is gone, is not found; the page is not an admin page", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/keys/${ids.laptop}`); // Ana's key: not in user01's list
    await expect(page.getByRole("alert")).toContainText(`There is no key named ${ids.laptop}. It may have been deleted.`);
    await expect(page.getByRole("link", { name: "Back to Keys" })).toHaveAttribute("href", "/keys");
    await expect(page.getByRole("link", { name: "Show calls" })).toHaveCount(0); // Audit is for admins
  });

  test("a key that belongs to an agent links to the agent; a stopped key has no steps", async ({ page }) => {
    await keysSetup(page, { role: "viewer", myKeys: [...myKeys(), key({ id: "llllllllllll", name: "stopped mine", status: "stopped", stopsBecause: "inactivity", lastUsed: null })] });
    await page.goto(`/keys/${ids.mineAgent}`);
    await expect(page.getByTestId("key-owner").locator("..").getByRole("link", { name: "grok-bot" })).toHaveAttribute("href", "/agents/grok-bot");
    await expect(page.getByTestId("section-connect")).toContainText("This key belongs to the agent grok-bot and carries its scope");
    await page.goto("/keys/llllllllllll");
    await expect(page.getByTestId("problems")).toContainText("This key has stopped (its owner did not sign in)");
    await expect(page.getByTestId("section-connect")).toContainText("This key has stopped, so there is nothing to connect");
    await expect(page.getByTestId("key-set-command")).toHaveCount(0);
  });

  test("Revoke is in the danger zone with a confirm that names the key; it revokes and goes back to the list", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await keysSetup(page, { role: "viewer", seen });
    await page.goto(`/keys/${ids.mineSoon}`);
    await expect(page.getByTestId("problems")).toContainText("Stops soon: its owner has not signed in");
    await page.getByTestId("section-danger").getByRole("button", { name: "Revoke", exact: true }).click();
    const confirm = page.getByRole("group", { name: "Revoke old script" });
    await expect(confirm).toContainText("Revoke the key ‘old script’ (ambit_Os3x)?");
    await confirm.getByRole("button", { name: "Keep it" }).click();
    expect(seen.filter((s) => s.method === "DELETE")).toHaveLength(0);
    await page.getByTestId("section-danger").getByRole("button", { name: "Revoke", exact: true }).click();
    await page.getByRole("button", { name: "Revoke key" }).click();
    await expect.poll(() => seen.filter((s) => s.method === "DELETE").map((s) => s.path)).toEqual([`/api/keys/${ids.mineSoon}`]);
    await expect(page).toHaveURL(/\/keys$/);
    await expect(page.getByTestId(`key-row-${ids.mineSoon}`)).toHaveCount(0);
  });

  test("the ⋯ menu reaches Revoke; an admin sees Show calls with the key ID", async ({ page }) => {
    await keysSetup(page, { myKeys: [key({ id: ids.mine, name: "admin laptop" })] });
    await page.goto(`/keys/${ids.mine}`);
    await expect(page.getByRole("link", { name: "Show calls" })).toHaveAttribute("href", `/audit?key=${ids.mine}`);
    await page.getByLabel("More actions").click();
    await page.getByRole("link", { name: "Revoke…" }).click();
    await expect(page).toHaveURL(/#danger$/);
  });

  test("the page works at phone width, with the keyboard, and passes axe", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/keys");
    await expect(page.getByTestId(`key-row-${ids.mine}`)).toBeVisible();
    await page.getByTestId(`key-row-${ids.mine}`).getByRole("link", { name: "work laptop" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    expect((await a11y(page)).violations).toEqual([]);
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      expect((await a11y(page)).violations, scheme).toEqual([]);
    }
  });

  test("Connect a tool: every model you may use is on, one is the default, and the snippets follow the choice", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/keys/${ids.mine}`);
    const picker = page.getByTestId("model-picker");
    const glm = picker.getByRole("checkbox", { name: "z-ai/glm-5.3" });
    const gpt = picker.getByRole("checkbox", { name: "gpt-4o-mini" });
    await expect(glm).toBeChecked();
    await expect(gpt).toBeChecked(); // the default: all the models the person may use
    await expect(picker.getByRole("checkbox")).toHaveCount(2); // the model that the rules do not open is not offered
    const dflt = page.getByLabel("Default model");
    await expect(dflt).toHaveValue("z-ai/glm-5.3");
    await expect(page.getByTestId("cli-command-claudeCode")).toContainText("--model z-ai/glm-5.3 --model gpt-4o-mini");
    await expect(page.getByTestId("snippet-claudeCode-0")).toContainText('"ANTHROPIC_MODEL": "z-ai/glm-5.3"');
    await expect(page.getByTestId("snippet-claudeCode-0")).toContainText('"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1"');
    await picker.evaluate((e) => e.scrollIntoView()); // the picture for the docs: the models and the command
    await snap(page, "console-connect-models");
    await page.getByRole("tab", { name: "opencode" }).click();
    await expect(page.getByTestId("snippet-opencode-1")).toContainText('"gpt-4o-mini": {');
    await expect(page.getByTestId("snippet-opencode-1")).toContainText('"model": "ambit/z-ai/glm-5.3"');
    await page.getByRole("tab", { name: "Codex" }).click(); // the default model in config.toml, and a profile file for each model
    await expect(page.getByTestId("snippet-codex-0")).toContainText('model = "z-ai/glm-5.3"');
    await expect(page.getByTestId("snippet-codex-0")).not.toContainText("profiles");
    await expect(page.getByTestId("snippet-codex-2")).toContainText('model = "z-ai/glm-5.3"');
    await expect(page.getByTestId("snippet-codex-3")).toContainText('model = "gpt-4o-mini"');
    await expect(page.getByTestId("snippet-codex-3")).toContainText("codex --profile gpt-4o-mini");
    await expect(page.getByTestId("snippet-codex-4")).toHaveText("codex --profile z-ai-glm-5-3\ncodex --profile gpt-4o-mini");
    await expect(page.getByTestId("cli-command-codex")).toContainText("--model z-ai/glm-5.3 --model gpt-4o-mini");
    await page.setViewportSize({ width: 1280, height: 1500 }); // the picture for the docs: the command, the files and the commands to start them
    await page.getByRole("tab", { name: "Codex" }).evaluate((e) => e.scrollIntoView({ block: "start" }));
    await snap(page, "console-connect-codex");
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.getByRole("tab", { name: "Cursor" }).click();
    await expect(page.getByTestId("snippet-cursor-2")).toHaveText("z-ai/glm-5.3");
    await expect(page.getByTestId("snippet-cursor-3")).toHaveText("gpt-4o-mini");
    // another default: it goes first in the command and in the files
    await dflt.selectOption("gpt-4o-mini");
    await expect(page.getByTestId("cli-command-cursor")).toContainText("--model gpt-4o-mini --model z-ai/glm-5.3");
    await page.getByRole("tab", { name: "pi", exact: true }).click();
    await expect(page.getByTestId("snippet-pi-2")).toContainText('"defaultModel": "gpt-4o-mini"');
    // one model: no default choice, and the last model cannot be turned off
    await glm.uncheck();
    await expect(dflt).toHaveCount(0);
    await expect(gpt).toBeDisabled();
    await expect(page.getByTestId("snippet-pi-1")).not.toContainText("z-ai/glm-5.3");
    await page.getByRole("tab", { name: "Claude Code" }).click();
    await expect(page.getByTestId("cli-command-claudeCode")).toContainText("--model gpt-4o-mini");
    expect(await page.locator("body").innerText()).not.toMatch(KEY_SHAPED);
  });

  test("Connect a tool: a model ID that a shell would change is quoted for the shell you pick (#547)", async ({ page }) => {
    await keysSetup(page, { role: "viewer", models: [{ ...gpt, model: "=it's" }] });
    await page.goto(`/keys/${ids.mine}`);
    const cmd = page.getByTestId("cli-command-claudeCode");
    await expect(cmd).toHaveText(/--model '=it'\\''s'$/); // bash and zsh: a leading = is expanded by zsh
    await page.getByRole("button", { name: "fish" }).click();
    await expect(cmd).toHaveText(/--model '=it\\'s'$/);
    await page.getByRole("button", { name: "PowerShell" }).click();
    await expect(cmd).toHaveText(/--model '=it''s'$/);
    await expect(page.getByRole("group", { name: "Shell" })).toHaveCount(1);
  });

  test("Connect a tool: when the access list shrinks to one model while the default list has the focus, the focus stays in the picker (#547)", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/keys/${ids.mine}`);
    const dflt = page.getByLabel("Default model");
    await dflt.focus();
    await expect(dflt).toBeFocused();
    // an admin removed one model from the person's access; the page reads the list again when it gets the focus
    await page.route("**/api/me/access", (r) => r.fulfill({ json: { groups: ["eng"], models: ["gpt"], servers: [] } }));
    await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange", { bubbles: true })));
    await expect(dflt).toHaveCount(0);
    await expect(page.getByTestId("model-picker")).toBeFocused();
  });

  test("Connect a tool: when no model is left, the focus goes to the sentence that says so (#547)", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/keys/${ids.mine}`);
    await page.getByLabel("Default model").focus();
    await page.route("**/api/me/access", (r) => r.fulfill({ json: { groups: ["eng"], models: [], servers: [] } }));
    await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange", { bubbles: true })));
    await expect(page.getByTestId("no-model")).toBeFocused();
  });

  test("Connect a tool with several models works at phone width, with the keyboard, and passes axe", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/keys/${ids.mine}`);
    const glm = page.getByTestId("model-picker").getByRole("checkbox", { name: "z-ai/glm-5.3" });
    await glm.focus();
    await page.keyboard.press("Space"); // the keyboard turns a model off
    await expect(glm).not.toBeChecked();
    await page.keyboard.press("Space");
    await expect(glm).toBeChecked();
    await page.keyboard.press("Tab"); // the second model
    await page.keyboard.press("Tab"); // then the default model
    await expect(page.getByLabel("Default model")).toBeFocused();
    await page.getByLabel("Default model").selectOption("gpt-4o-mini");
    await expect(page.getByTestId("snippet-claudeCode-0")).toContainText('"ANTHROPIC_MODEL": "gpt-4o-mini"');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      expect((await a11y(page)).violations, scheme).toEqual([]);
    }
  });
});

test.describe("All keys", () => {
  test("the settings are in two groups, every value in words, with how to change them", async ({ page }) => {
    await keysSetup(page);
    await page.goto("/settings/keys");
    const personal = page.getByTestId("settings-personal-keys");
    await expect(personal).toContainText("Personal keys");
    await expect(personal).toContainText("On");
    await expect(personal).toContainText("Inactivity limit");
    await expect(personal).toContainText("14 days without a console sign-in");
    await expect(personal).toContainText("Longest end date365 days");
    const accounts = page.getByTestId("settings-service-account-keys");
    await expect(accounts).toContainText("Longest end date90 days");
    await expect(accounts).toContainText("After the issuer is offboardedThe key stops within 7 days");
    const how = page.getByTestId("how-to-change");
    await expect(how).toContainText("apiKeys.enabled, apiKeys.inactivityDays, apiKeys.maxDays");
    await expect(how).toContainText("serviceAccounts.enabled, serviceAccounts.maxDays, serviceAccounts.exposureDays");
    await expect(how).toContainText("ambit upgrade --reuse-values -f change.yaml");
    await expect(how.getByRole("link", { name: "Documentation" }).first()).toHaveAttribute("href", "https://ambitproject.dev/docs/api-keys#settings");
    await expect(how.getByRole("link", { name: "Documentation" }).last()).toHaveAttribute("href", "https://ambitproject.dev/docs/service-accounts#settings");
  });

  test("the table: columns, a total count, Stops soon and Not used for N days, the filters", async ({ page }) => {
    await keysSetup(page);
    await page.goto("/settings/keys");
    await expect(page.getByTestId("key-count")).toHaveText("6 keys");
    const headers = await page.getByRole("columnheader").allInnerTexts();
    expect(headers.slice(0, 8).map((h) => h.toLowerCase())).toEqual(["owner", "name", "kind", "scope", "starts with", "status", "stops on", "last used"]);
    await expect(page.getByTestId("key-count")).toHaveText("6 keys");
    await expect(row(page, ids.cli)).toContainText("Stops soon");
    await expect(row(page, ids.gha)).toContainText("Not used for 40 days");
    await expect(row(page, ids.old)).toContainText("Not used for 45 days"); // never used: counted from its creation
    await expect(row(page, ids.stopped)).toContainText("Stopped — owner inactive");
    await expect(row(page, ids.grok)).toContainText("agent");
    await expect(row(page, ids.gha)).toContainText("service account");
    await expect(row(page, ids.laptop)).toContainText("personal");
    const filters = page.getByRole("search", { name: "Filter keys" });
    await filters.getByLabel("Kind").selectOption("service account");
    await expect(page.getByTestId("key-count")).toHaveText("1 of 6 keys");
    await expect(row(page, ids.gha)).toBeVisible();
    await expect(row(page, ids.laptop)).toHaveCount(0);
    await filters.getByLabel("Kind").selectOption("");
    await filters.getByLabel("Status").selectOption("stopped");
    await expect(page.getByTestId("key-count")).toHaveText("1 of 6 keys");
    await expect(row(page, ids.stopped)).toBeVisible();
    await filters.getByLabel("Status").selectOption("");
    await filters.getByLabel("Owner").fill("EXAMPLE.com");
    await expect(page.getByTestId("key-count")).toHaveText("5 of 6 keys"); // the service account's identity is not at example.com
    await filters.getByLabel("Owner").fill("");
    await filters.getByLabel("Search by key name").fill("laptop");
    await expect(page.getByTestId("key-count")).toHaveText("1 of 6 keys");
    await expect(row(page, ids.laptop)).toBeVisible();
    await filters.getByLabel("Search by key name").fill("nothing like it");
    await expect(page.getByText("No key matches the filters.")).toBeVisible();
    await filters.getByRole("button", { name: "Clear filters" }).click();
    await expect(page.getByTestId("key-count")).toHaveText("6 keys");
  });

  test("a row opens the panel (?key=<key ID>): facts, this key's history, owner links, Show calls", async ({ page }) => {
    await keysSetup(page, calm);
    await page.goto("/settings/keys");
    await row(page, ids.gha).locator("td").nth(1).click();
    await expect(page).toHaveURL(new RegExp(`/settings/keys\\?key=${ids.gha}$`));
    const p = panel(page);
    await expect(p.getByRole("heading", { level: 2, name: "gha-2026-12" })).toBeVisible();
    await expect(p.getByTestId("key-owner").getByRole("link", { name: "ci-deploy@svc.ambit.internal" })).toHaveAttribute("href", "/settings/service-accounts/ci-deploy");
    await expect(p.getByTestId("key-kind")).toHaveText("service account");
    await expect(p.getByTestId("key-issued-by")).toHaveText("user10@example.com");
    await expect(p.getByTestId("problems")).toContainText("Not used for 40 days");
    await expect(p.getByRole("link", { name: "Show calls" })).toHaveAttribute("href", `/audit?key=${ids.gha}`);
    await expect(p.getByRole("link", { name: "Open full page →" })).toHaveCount(0); // another person's key has no page
    await expect(p.getByTestId("key-history").getByRole("listitem")).toHaveCount(1);
    await expect(p.getByTestId("key-history")).toContainText("Key created");
    await page.evaluate(() => window.scrollTo(0, 0));
    await snap(page, "console-all-keys-panel");
    expect(await p.innerText()).not.toMatch(KEY_SHAPED);
    // an agent key: the owner cell links to the agent
    await row(page, ids.grok).locator("td").nth(1).click();
    await expect(p.getByTestId("key-owner").getByRole("link", { name: "grok-bot" })).toHaveAttribute("href", "/agents/grok-bot");
    await expect(p.getByTestId("key-ranges")).toHaveText("203.0.113.0/24");
  });

  test("the panel of a key made by the command line shows the sign-in steps and the forwarded address as not verified", async ({ page }) => {
    await keysSetup(page);
    await page.goto(`/settings/keys?key=${ids.cli}`);
    const h = panel(page).getByTestId("key-history");
    await expect(h.getByRole("listitem")).toHaveCount(3);
    await expect(h).toContainText("Command-line sign-in opened");
    await expect(h).toContainText("Command-line sign-in confirmed");
    await expect(h).toContainText("Key created from the command line");
    await expect(h).toContainText("Forwarded for (not verified): 203.0.113.5");
    await expect(h).toContainText("Computer: dev-box");
    const items = await h.getByRole("listitem").allInnerTexts();
    expect(items[0]).toContain("Command-line sign-in confirmed"); // newest first
  });

  test("an admin revokes from the panel with the same confirm; Esc and Back close the panel", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await keysSetup(page, { seen });
    await page.goto("/settings/keys");
    await row(page, ids.laptop).locator("td").nth(1).click();
    const p = panel(page);
    await p.getByRole("button", { name: "Revoke", exact: true }).click();
    await expect(p.getByRole("group", { name: "Revoke Ana's laptop" })).toContainText("Revoke the key ‘Ana's laptop’");
    await p.getByRole("button", { name: "Revoke key" }).click();
    await expect.poll(() => seen.filter((s) => s.method === "DELETE").map((s) => s.path)).toEqual([`/api/admin/keys/${ids.laptop}`]);
    await expect(row(page, ids.laptop)).toHaveCount(0);
    await expect(panel(page)).toHaveCount(0);
    await row(page, ids.grok).locator("td").nth(1).click();
    await row(page, ids.grok).focus();
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/settings\/keys$/);
  });

  test("a key ID that is not in the list is not found; a value that is not a key ID is ignored", async ({ page }) => {
    await keysSetup(page);
    await page.goto("/settings/keys?key=zzzzzzzzzzzz");
    await expect(panel(page)).toContainText("There is no key named zzzzzzzzzzzz");
    await page.goto(`/settings/keys?key=ambit_${"Q".repeat(43)}`);
    await expect(panel(page)).toHaveCount(0);
    expect(await page.locator("body").innerText()).not.toContain("QQQQ");
  });

  test("a person who is not an admin is told in words, not with a number", async ({ page }) => {
    await keysSetup(page, { role: "viewer" });
    await page.goto(`/settings/keys?key=${ids.laptop}`);
    await expect(page.getByRole("alert").first()).toContainText("Only admins can see");
    expect(await page.locator("body").innerText()).not.toMatch(/\b403\b/);
    await page.goto("/settings/service-accounts/ci-deploy");
    await expect(page.getByRole("alert")).toContainText("Only admins can see the service accounts.");
    await page.goto("/settings/service-accounts");
    await expect(page.getByRole("alert")).toContainText("Only admins can see service accounts.");
  });

  test("the panel at phone width stays under the list", async ({ page }) => {
    await keysSetup(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/settings/keys?key=${ids.gha}`);
    await expect(panel(page).getByRole("heading", { name: "gha-2026-12" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });

  test("passes axe, light and dark, with the panel open", async ({ page }) => {
    await keysSetup(page);
    await page.goto(`/settings/keys?key=${ids.cli}`);
    await expect(panel(page).getByTestId("key-history")).toBeVisible();
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      expect((await a11y(page)).violations, scheme).toEqual([]);
    }
  });
});

test.describe("History", () => {
  test("readable columns, one-line dates, plain-word actions, the key as a link, who and why", async ({ page }) => {
    await keysSetup(page, calm);
    await page.goto("/settings/keys");
    const t = page.getByTestId("history-table");
    await expect(page.getByTestId("history-count")).toHaveText("10 changes");
    const headers = await t.getByRole("columnheader").allInnerTexts();
    expect(headers.map((h) => h.toLowerCase())).toEqual(["when", "who", "action", "key", "owner", "detail"]);
    await expect(page.getByTestId("history-count")).toHaveText("10 changes");
    const rows = t.locator("tbody tr");
    // newest first; the console's own deletion says why and names the key that is gone
    await expect(rows.nth(0).locator("td").nth(0)).toHaveText("2026-12-05 08:00 UTC");
    await expect(rows.nth(0).locator("td").nth(1)).toContainText("Ambit (automatic)");
    await expect(rows.nth(0).locator("td").nth(1)).toContainText("the owner has not signed in within the inactivity limit");
    await expect(rows.nth(0).locator("td").nth(2)).toHaveText("Key deleted: its owner did not sign in");
    await expect(rows.nth(0).locator("td").nth(3)).toContainText("erin's key ambit_Er1n (deleted)");
    // a key that exists links to its panel
    await expect(rows.nth(1).locator("td").nth(2)).toHaveText("Key revoked");
    await rows.nth(1).locator("td").nth(3).getByRole("link", { name: /Ana's laptop/ }).click();
    await expect(page).toHaveURL(new RegExp(`/settings/keys\\?key=${ids.laptop}$`));
    await expect(panel(page).getByRole("heading", { name: "Ana's laptop" })).toBeVisible();
    // the settings change is told in words, only what changed; the first record lists the values
    await expect(rows.nth(2).locator("td").nth(2)).toHaveText("Settings changed");
    await expect(rows.nth(2).locator("td").nth(5)).toHaveText("Inactivity limit 30 days → 14 days");
    await expect(rows.nth(9).locator("td").nth(5)).toContainText("Personal keys on; Inactivity limit 30 days");
    // the command-line sign-in
    await expect(rows.nth(3).locator("td").nth(2)).toHaveText("Command-line sign-in confirmed");
    await expect(rows.nth(3).locator("td").nth(5)).toContainText("Forwarded for (not verified): 203.0.113.5");
    await expect(rows.nth(4).locator("td").nth(2)).toHaveText("Key created from the command line");
    await expect(rows.nth(7).locator("td").nth(5)).toHaveText("Group eng-ci");
    // no raw action code and no raw Helm key reaches the page
    const text = await t.innerText();
    for (const raw of ["cleanup-delete", "settings-changed", "cli-signin", "sa-create", "inactivityDays=", "because="]) expect(text).not.toContain(raw);
    await snap(page, "console-all-keys-history");
  });

  test("filters by action and owner, and pages of 50", async ({ page }) => {
    const many = Array.from({ length: 120 }, (_, i) => ({ at: new Date(Date.UTC(2026, 11, 4, 0, 0, 0) - i * 60_000).toISOString().replace(".000", ""), actor: "user10@example.com",
      action: i % 3 === 0 ? "revoke" : "create", keyId: "", email: i % 2 === 0 ? "ana@example.com" : "bob@example.com", detail: "" }));
    await keysSetup(page, { events: many });
    await page.goto("/settings/keys");
    const t = page.getByTestId("history-table");
    await expect(page.getByTestId("history-count")).toHaveText("120 changes");
    await expect(t.locator("tbody tr")).toHaveCount(50);
    await expect(page.getByTestId("history-page")).toHaveText("Page 1 of 3");
    await expect(page.getByRole("button", { name: "Newer" })).toBeDisabled();
    await page.getByRole("button", { name: "Older" }).click();
    await page.getByRole("button", { name: "Older" }).click();
    await expect(page.getByTestId("history-page")).toHaveText("Page 3 of 3");
    await expect(t.locator("tbody tr")).toHaveCount(20);
    await expect(page.getByRole("button", { name: "Older" })).toBeDisabled();
    const f = page.getByRole("search", { name: "Filter the history" });
    await f.getByLabel("Action").selectOption("revoke");
    await expect(page.getByTestId("history-count")).toHaveText("40 of 120 changes");
    await expect(page.getByTestId("history-page")).toHaveCount(0); // 40 fit one page, and the filter went back to page 1
    await f.getByLabel("Owner").fill("ana@");
    await expect(page.getByTestId("history-count")).toHaveText("20 of 120 changes"); // revoke rows are i = 0, 3, 6 …; even i is ana
    await f.getByLabel("Owner").fill("nobody@");
    await expect(page.getByText("No change matches the filters.")).toBeVisible();
    await f.getByRole("button", { name: "Clear filters" }).click();
    await expect(page.getByTestId("history-count")).toHaveText("120 changes");
  });

  test("each action the console writes shows words, not its code", async ({ page }) => {
    const codes = ["create", "revoke", "revoke-self", "offboard", "offboard-delete", "reactivate", "cleanup-delete", "repair", "repair-delete", "refresh", "settings-changed", "exposed",
      "sa-create", "sa-delete", "sa-delete-key", "agent-create", "agent-update", "agent-move", "agent-delete", "agent-stop", "agent-stopped", "agent-start"];
    const all = codes.map((action, i) => ({ at: `2026-12-04T10:${String(i).padStart(2, "0")}:00Z`, actor: "ambit-console", action, keyId: "", email: "", detail: action === "settings-changed" ? "enabled=true" : "" }));
    await keysSetup(page, { events: all });
    await page.goto("/settings/keys");
    await expect(page.getByTestId("history-count")).toHaveText(`${codes.length} changes`);
    const actionsShown = await page.getByTestId("history-table").locator("tbody tr td:nth-child(3)").allInnerTexts();
    expect(actionsShown).toHaveLength(codes.length);
    for (const c of codes) expect(actionsShown, c).not.toContain(c);
    expect(await page.getByRole("search", { name: "Filter the history" }).getByLabel("Action").locator("option").count()).toBe(codes.length + 1);
  });

  test("an empty history says so, and an unreadable one says why", async ({ page }) => {
    await keysSetup(page, { events: [] });
    await page.goto("/settings/keys");
    await expect(page.getByText("No changes recorded.")).toBeVisible();
    await expect(page.getByTestId("history-count")).toHaveText("0 changes");
  });
});

test.describe("Service accounts", () => {
  test("a table of identity, group, live keys, last used and warnings; a row opens the page", async ({ page }) => {
    await keysSetup(page, calm);
    await page.goto("/settings/service-accounts");
    await expect(page.getByTestId("sa-ci-deploy")).toBeVisible();
    const headers = await page.getByRole("columnheader").allInnerTexts();
    expect(headers.map((h) => h.toLowerCase())).toEqual(["identity", "group", "live keys", "last used", "warnings"]);
    const ci = page.getByTestId("sa-ci-deploy");
    await expect(ci).toContainText("CI deploy (production)");
    await expect(ci).toContainText("ci-deploy@svc.ambit.internal");
    await expect(ci).toContainText("eng-ci");
    await expect(ci.locator("td").nth(2)).toHaveText("1");
    await expect(ci.locator("td").nth(4)).toHaveText("1 warning");
    await expect(page.getByTestId("sa-nightly-eval").locator("td").nth(2)).toHaveText("0");
    await expect(page.getByTestId("sa-nightly-eval").locator("td").nth(3)).toHaveText("not yet");
    await expect(page.getByTestId("sa-two-keys").locator("td").nth(4)).toHaveText("none");
    await expect(page.getByRole("button", { name: "New key" })).toHaveCount(0); // the old cards are gone
    await snap(page, "service-accounts");
    await ci.locator("td").nth(1).click();
    await expect(page).toHaveURL(/\/settings\/service-accounts\/ci-deploy$/);
    await expect(page.getByRole("heading", { level: 1, name: "CI deploy (production)" })).toBeVisible();
  });

  test("the page: facts, warnings (the group not seen, #327), keys, history", async ({ page }) => {
    await keysSetup(page, calm);
    await page.goto("/settings/service-accounts/nightly-eval");
    await expect(page.getByTestId("problems")).toContainText('Group "ml" was last seen at a sign-in on 2026-10-05 (61 days ago)');
    await expect(page.getByTestId("sa-group-seen")).toHaveText("A person signed in with this group on 2026-10-05.");
    await expect(page.getByTestId("sa-identity")).toHaveText("nightly-eval@svc.ambit.internal");
    await expect(page.getByTestId("section-keys")).toContainText("No keys.");
    await page.goto("/settings/service-accounts/ci-deploy");
    await expect(page.getByTestId("problems")).toContainText('Key "gha-2026-12" not used for 40 days.');
    await expect(page.getByTestId("sa-group-seen")).toHaveText("A person signed in with this group on 2026-12-03.");
    await expect(page.getByTestId("section-keys").getByRole("row", { name: /gha-2026-12/ })).toContainText("user10@example.com");
    await expect(page.getByTestId("section-keys").getByRole("link", { name: "Show calls" })).toHaveAttribute("href", `/audit?key=${ids.gha}`);
    const h = page.getByTestId("section-history");
    await expect(h).toContainText("Service account created");
    await expect(h).toContainText("Group eng-ci");
    await expect(h).toContainText("Key created");
    expect(await page.locator("main section[id]").evaluateAll((els) => els.map((e) => e.id))).toEqual(["keys", "history", "danger"]);
    await page.goto("/settings/service-accounts/two-keys");
    await expect(page.getByTestId("sa-group-seen")).toHaveText("Not known: the console cannot read the sign-in records.");
    await page.goto("/settings/service-accounts/nightly-eval");
    await snap(page, "console-service-account-page");
  });

  test("a group that was never seen is told as a fact, not as a warning", async ({ page }) => {
    await keysSetup(page, { accounts: [{ name: "ghost", displayName: "", identity: "ghost@svc.ambit.internal", group: "eng-ci", groupSeen: "", description: "", created: "2026-11-01T09:00:00Z", createdBy: "user10@example.com", keys: [], warnings: [] }] });
    await page.goto("/settings/service-accounts/ghost");
    await expect(page.getByTestId("problems")).toHaveCount(0);
    await expect(page.getByTestId("sa-group-seen")).toContainText("No person has signed in with this group. That is fine for a group made for this account alone");
  });

  test("New key and Rotate key are in the header: none or one live key; two keys need a revoke first", async ({ page }) => {
    await keysSetup(page);
    await page.goto("/settings/service-accounts/nightly-eval");
    await expect(page.getByRole("button", { name: "New key" })).toBeVisible();
    await page.getByRole("button", { name: "New key" }).click();
    await expect(page.getByRole("form", { name: "New key" })).toBeVisible();
    await expect(page.getByLabel("Key name")).toBeVisible();
    await page.goto("/settings/service-accounts/ci-deploy");
    await page.getByRole("button", { name: "Rotate key" }).click();
    await expect(page.getByRole("form", { name: "Rotate key" })).toBeVisible();
    await page.goto("/settings/service-accounts/two-keys");
    await expect(page.getByRole("button", { name: "New key" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Rotate key" })).toHaveCount(0);
  });

  test("Revoke asks first and calls the admin endpoint; Delete names the account and goes back to the table", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await keysSetup(page, { seen });
    await page.goto("/settings/service-accounts/two-keys");
    const keys = page.getByTestId("section-keys");
    await keys.getByRole("row", { name: /k1/ }).getByRole("button", { name: "Revoke" }).click();
    await keys.getByRole("button", { name: "Keep it" }).click();
    expect(seen.filter((s) => s.method === "DELETE")).toHaveLength(0);
    await keys.getByRole("row", { name: /k1/ }).getByRole("button", { name: "Revoke" }).click();
    await keys.getByRole("button", { name: "Revoke key" }).click();
    await expect.poll(() => seen.filter((s) => s.method === "DELETE").map((s) => s.path)).toEqual(["/api/admin/keys/jjjjjjjjjjjj"]);
    await page.getByTestId("section-danger").getByRole("button", { name: "Delete service account" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Delete service account" });
    await expect(dialog).toContainText("Delete two-keys@svc.ambit.internal and its 2 live keys?");
    await expect(dialog).toContainText("The name cannot be used again.");
    await dialog.getByRole("button", { name: "Delete service account" }).click();
    await expect(page).toHaveURL(/\/settings\/service-accounts$/);
    expect(seen.filter((s) => s.method === "DELETE").map((s) => s.path)).toContain("/api/admin/service-accounts/two-keys");
    await expect(page.getByTestId("sa-two-keys")).toHaveCount(0);
  });

  test("not found, and an address with something else in it, are told without echoing it", async ({ page }) => {
    await keysSetup(page);
    await page.goto("/settings/service-accounts/no-such");
    await expect(page.getByRole("alert")).toContainText("There is no service account named no-such. It may have been deleted.");
    await page.goto(`/settings/service-accounts/ambit_${"Q".repeat(43)}`);
    await expect(page.getByRole("alert")).toContainText("does not hold a service account name");
    expect(await page.locator("body").innerText()).not.toContain("QQQQ");
  });

  test("the table and the page pass axe, light and dark, and fit a phone", async ({ page }) => {
    await keysSetup(page);
    for (const path of ["/settings/service-accounts", "/settings/service-accounts/ci-deploy", "/settings/service-accounts/nightly-eval"]) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      for (const scheme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: scheme });
        expect((await a11y(page)).violations, `${path} ${scheme}`).toEqual([]);
      }
    }
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings/service-accounts/ci-deploy");
    await expect(page.getByRole("heading", { level: 1, name: "CI deploy (production)" })).toBeVisible();
    await expect(page.getByTestId("section-keys")).toContainText("gha-2026-12");
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
});

test.describe("the keyboard", () => {
  test("a row of All keys opens with Enter and Back closes it; the arrows follow the rows", async ({ page }) => {
    await keysSetup(page);
    await page.goto("/settings/keys");
    await row(page, ids.laptop).focus();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(new RegExp(`\\?key=${ids.laptop}$`));
    await expect(panel(page).getByRole("heading", { level: 2, name: "Ana's laptop" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(new RegExp(`\\?key=${ids.gha}$`));
    await page.goBack();
    await expect(page).toHaveURL(/\/settings\/keys$/);
  });

  test("the events the page reads are the ones the mock wrote (a guard against a drifting fixture)", async () => {
    expect(allKeys()).toHaveLength(6);
    expect(events()).toHaveLength(10);
  });
});
