import { readFileSync } from "node:fs";
import { expect, test, type Page, type Route } from "@playwright/test";

// Audit-only mode in the console. Every API answer is a mock (page.route) and the clock is fixed, so this needs no
// data: it runs against `npm run dev` with AMBIT_URL=http://localhost:5173. The real console sends a person without a
// session to /login, so against a console (make test-ui) it first signs in as the bootstrap admin
// (AMBIT_ADMIN_PASSWORD). AMBIT_SCREENSHOTS_DIR writes the screens for review.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
const NOW = new Date("2026-10-15T10:00:00Z");

type Config = Record<string, unknown>;
const audit: Config = { mode: "direct", accessMode: "audit", modeSince: "2026-10-12T10:00:00Z", rulesVersion: "3f9a1c2b7d10", rulesSince: "2026-10-14T16:20:00Z" };
const enforce: Config = { mode: "direct", accessMode: "enforce", modeSince: "2026-10-01T00:00:00Z", rulesVersion: "3f9a1c2b7d10", rulesSince: "2026-10-01T00:00:00Z" };

const call = (time: string, extra: Record<string, unknown> = {}) => ({
  time, email: "user01@example.com", route: "ambit/llm", method: "", server: "", tool: "", model: "gpt-4o", status: "200", error: "",
  callId: `call-${time}`, inputTokens: 120, outputTokens: 40, router: "", label: "", labelReason: "", accessMode: "audit", mark: "allow", rulesVersion: "3f9a1c2b7d10", outcome: "allow", ...extra,
});
const calls = [
  call("2026-10-15T09:58:10Z", { mark: "refuse:model", outcome: "would-refuse" }),
  call("2026-10-15T09:55:00Z", { method: "tools/call", server: "github", tool: "create_issue", model: "", route: "ambit/mcp", mark: "refuse:tool", outcome: "would-refuse", inputTokens: 0, outputTokens: 0 }),
  call("2026-10-15T09:50:00Z", { model: "auto → mock/echo", mark: "other-model", outcome: "other-model" }),
  call("2026-10-15T09:40:00Z", { mark: "", outcome: "mark-missing" }),
  call("2026-10-15T09:30:00Z", { status: "403", error: "authorization failed", mark: "", outcome: "refused", inputTokens: 0, outputTokens: 0 }),
  call("2026-10-15T09:20:00Z", { mark: "allow", outcome: "allow" }),
  call("2026-10-15T09:10:00Z", { method: "tools/list", route: "ambit/mcp", model: "", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0 }),
];
const summary = {
  from: "2026-10-08T10:00:00Z", to: "2026-10-15T10:01:00Z", rules: "all", requests: 1240, people: 18, markMissing: 0, refused: 12, newest: "2026-10-15T09:58:10Z", limited: false,
  groups: [
    { group: "data-science", target: "gpt-4o", outcome: "would-refuse", requests: 812, people: 9 },
    { group: "eng", target: "gpt-4o", outcome: "would-refuse", requests: 388, people: 11 },
    { group: "(no group)", target: "github · create_issue", outcome: "would-refuse", requests: 40, people: 3 },
    { group: "eng", target: "auto → mock/echo", outcome: "other-model", requests: 7, people: 2 },
  ],
};

async function setup(page: Page, o: { role?: string; config: Config; summary?: object; calls?: object[]; seen?: string[] }) {
  await page.clock.setFixedTime(NOW);
  const json = (route: Route, body: unknown) => route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", (r) => json(r, []));
  await page.route("**/api/me", (r) => json(r, { email: "user10@example.com", name: "User10", role: o.role ?? "admin", bootstrap: false }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/config", (r) => json(r, o.config));
  // The server leaves out protocol messages (protocol=false) and filters by outcome; the mock does the same.
  await page.route("**/api/audit?*", (r) => {
    const q = new URL(r.request().url()).searchParams;
    const list = ((o.calls ?? calls) as { method?: string; outcome?: string }[]).filter((c) => (q.get("protocol") !== "false" || c.method !== "tools/list") && (!q.get("outcome") || c.outcome === q.get("outcome")));
    return json(r, { email: "user01@example.com", calls: list, total: list.length, limited: false });
  });
  await page.route("**/api/audit/would-refuse*", (r) => { o.seen?.push(new URL(r.request().url()).search); return json(r, o.summary ?? summary); });
}

async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png`, fullPage: true });
}

async function search(page: Page) {
  await page.goto("/audit");
  await page.locator("#audit-email").fill("user01@example.com");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByRole("row", { name: /tools\/call · create_issue/ })).toBeVisible();
}

test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });

test.beforeEach(async ({ page }) => {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
});

test("the banner shows only in audit-only mode, with the days", async ({ page }) => {
  await setup(page, { config: audit });
  await page.goto("/access-rules");
  const banner = page.getByTestId("access-mode-banner");
  await expect(banner).toContainText("Audit-only mode since 2026-10-12 (3 days).");
  await expect(banner).toContainText("every tool is listed to everyone");
  await expect(banner).toContainText("Access rules are recorded, not enforced.");
  await expect(banner.getByRole("link", { name: "See what would be refused" })).toBeVisible();
  await expect(banner).toContainText("access.mode: enforce");
  await snap(page, "banner-audit");

  await page.unrouteAll();
  await setup(page, { config: enforce });
  await page.goto("/access-rules");
  await expect(page.getByRole("navigation", { name: "Console" })).toBeVisible();
  await expect(page.getByTestId("access-mode-banner")).toHaveCount(0);
});

test("only admins get the Add model button", async ({ page }) => {
  await setup(page, { role: "viewer", config: enforce });
  await page.goto("/models");
  await expect(page.getByRole("heading", { name: "Models" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Add model" })).toHaveCount(0);

  await page.unrouteAll();
  await setup(page, { role: "admin", config: enforce });
  await page.goto("/models");
  await expect(page.getByRole("button", { name: "Add model" })).toBeVisible();
});

test("Add model in GitOps mode: the caveat says the key is not in Git; Bedrock and Vertex AI keys are entered", async ({ page }) => {
  // The console may be served over plain http, where crypto.randomUUID does not exist (this crashed the form in CI).
  await page.addInitScript(() => { Object.defineProperty(crypto, "randomUUID", { value: undefined }); });
  await setup(page, { config: { ...enforce, mode: "gitops", namespace: "ambit-system", repository: "acme/ambit-config" } });
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  let sent: Record<string, unknown> = {};
  await page.route("**/api/changes/3", (r) => json(r, { number: 3, closed: false, merged: false, steps: [] }));
  await page.route("**/api/models", (r) => {
    if (r.request().method() !== "POST") return json(r, []);
    sent = r.request().postDataJSON();
    return json(r, { pullRequest: { number: 3, url: "https://github.test/pull/3", title: "t", branch: "b" } }, 202);
  });
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("m1");
  await form.getByLabel("Model ID").fill("gpt-4o");
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await expect(form.getByTestId("key-caveat")).toContainText("The key is not put in Git.");
  await form.getByLabel("Provider").selectOption("Bedrock");
  await form.getByLabel("Enter the keys here").check();
  await expect(form.getByLabel("AWS secret access key")).toHaveAttribute("type", "password");
  await expect(form.getByLabel("AWS session token (optional)")).toHaveAttribute("type", "password");
  await expect(form.getByLabel("Use the gateway's cloud identity")).toBeVisible();
  await form.getByLabel("Provider").selectOption("VertexAI");
  await form.getByLabel("Upload the key file").check();
  await expect(form.getByLabel("Google service-account key file")).toHaveAttribute("type", "file");
  await form.getByLabel("Provider").selectOption("OpenAI");
  await form.getByLabel("Enter the key here").check();
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect(page.getByText("Pull request #3 opened")).toBeVisible();
  expect(sent).toMatchObject({ displayName: "m1", provider: "OpenAI", model: "gpt-4o", credentials: "entered", apiKey: "sk-not-a-real-key" });
  expect(sent.operation).toMatch(/^[a-z0-9]{6,32}$/);
});

test("everyone sees the banner; only admins get the link and the upgrade step", async ({ page }) => {
  await setup(page, { role: "viewer", config: audit });
  await page.goto("/access-rules");
  const banner = page.getByTestId("access-mode-banner");
  await expect(banner).toContainText("Audit-only mode since 2026-10-12");
  await expect(banner.getByRole("link")).toHaveCount(0);
  await expect(banner).not.toContainText("access.mode");
});

test("a switch that is not complete is shown with its error", async ({ page }) => {
  const pending = { mode: "audit", rulesVersion: "bbbbbbbbbbbb", step: "authorization", error: "waiting for agentgateway to apply AgentgatewayModel/gpt-4o generation 3: Accepted is Unknown (Pending: waiting for controller)" };
  await setup(page, { config: { ...enforce, pending } });
  await page.goto("/access-rules");
  await expect(page.getByTestId("mode-pending-banner")).toContainText("Mode switch to audit is not complete: waiting for agentgateway to apply AgentgatewayModel/gpt-4o generation 3");
  await expect(page.getByTestId("access-mode-banner")).toHaveCount(0); // the published mode is still enforce
  await snap(page, "banner-switch-not-complete");
});

test("a rules change that agentgateway rejected names the Model, the reason and the next step, and links the Models page", async ({ page }) => {
  const error = "agentgateway rejected Model/mistral-x: backend mistral-x: GCP credential JSON missing `type` field. Check the provider secret of Model/mistral-x, or remove the Model.";
  const pending = { mode: "enforce", rulesVersion: "bbbbbbbbbbbb", step: "authorization", error, objects: ["Model/mistral-x"] };
  await setup(page, { config: { ...enforce, pending } });
  await page.goto("/access-rules");
  const banner = page.getByTestId("mode-pending-banner");
  await expect(banner).toContainText(`The latest access-rule change is not active yet: ${error}`);
  await snap(page, "gate-rejected");
  await banner.getByRole("link", { name: "Open the Models page" }).click();
  await expect(page).toHaveURL(/\/models$/);
  // Nothing to link to for an unnamed rejection: the text alone.
  await page.unrouteAll();
  await setup(page, { config: { ...enforce, pending: { ...pending, objects: undefined, error: "a gateway pod rejected the update (AgentGatewayNackError): bad. agentgateway does not say which object; check the provider secret of each Model." } } });
  await page.goto("/access-rules");
  await expect(page.getByTestId("mode-pending-banner")).toContainText("does not say which object");
  await expect(page.getByTestId("mode-pending-banner").getByRole("link")).toHaveCount(0);
});

test("the list tells a real refusal, a verdict and a missing mark apart", async ({ page }) => {
  await setup(page, { config: audit });
  await search(page);
  const row = (re: RegExp) => page.getByRole("row", { name: re });
  await expect(row(/tools\/call · create_issue/)).toContainText("Would be refused (200)");
  const panel = page.locator("[data-quick-look]"); // a row is one line: the verdict, the reason and the notes are in the call panel
  await row(/tools\/call · create_issue/).locator("td").first().click();
  await expect(panel).toContainText("refuse:tool (rules version 3f9a1c2b7d10)");
  await expect(row(/09:58:10.*gpt-4o/)).toContainText("Would be refused (200)");
  await row(/auto → mock\/echo/).locator("td").first().click();
  await expect(panel).toContainText("Would use another model (unless a later route matched)");
  const real = row(/Refused \(403\)/);
  await expect(real).toHaveCount(1);
  await expect(real).not.toContainText("Would be refused");
  await real.locator("td").first().click();
  await expect(panel).toContainText("authorization failed");
  const missing = page.getByRole("row", { name: /Mark missing/ });
  await expect(missing).toHaveCount(1);
  await expect(missing).not.toContainText("Would be refused");
  await missing.locator("td").first().click();
  await expect(panel).toContainText("The rule expression failed, or the audit fields were not active yet.");
  await page.keyboard.press("Escape");
  await snap(page, "audit-list");
});

test("the filter keeps only the calls the rules would refuse", async ({ page }) => {
  await setup(page, { config: audit });
  await search(page);
  await page.locator("#audit-outcome").selectOption("would-refuse");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByText("Would be refused (200)")).toHaveCount(2);
  await expect(page.getByText("Mark missing")).toHaveCount(0);
  await expect(page.getByText("Refused (403)")).toHaveCount(0);
  await expect(page.getByText("Would use another model")).toHaveCount(0);
  await page.locator("#audit-outcome").selectOption("");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByText("Mark missing")).toHaveCount(1);
});

test("CSV has the outcome, the mark and the rules version", async ({ page }) => {
  await setup(page, { config: audit });
  await search(page);
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  const lines = readFileSync(await download.path(), "utf8").trim().split("\n");
  expect(lines[0]).toBe("time_utc,email,what,server_or_model,outcome,status,reason,input_tokens,output_tokens,mark,rules_version,result_bytes_in,result_bytes_out,compression,injection,agent,agent_mode,agent_owner_at_issue,agent_owner_now,platform_declared,grant_id,token_issuer,ingress,call_id,masked_places,withheld_reason,refusal,limit,limit_group,key_prefix,key_agent,person");
  expect(lines[1]).toContain('"Would be refused","200"');
  expect(lines[1]).toContain('"refuse:model","3f9a1c2b7d10"');
  expect(lines.find((l) => l.includes("authorization failed"))).toContain('"Refused","403"');
  expect(lines.find((l) => l.includes('"Mark missing"'))).toContain('"Mark missing","200"');
});

test("the summary shows its window, the newest record, the request-time wording and the two side lines", async ({ page }) => {
  const seen: string[] = [];
  await setup(page, { config: audit, seen });
  await page.goto("/audit");
  await expect(page.getByTestId("would-refuse-headline")).toHaveText("Requests from 2026-10-08 10:00 to 2026-10-15 10:01 (UTC): 1,240 requests from 18 people would have been refused.");
  const box = page.getByTestId("would-refuse-summary");
  await expect(page.getByTestId("would-refuse-newest")).toHaveText("Newest record: 2026-10-15 09:58.");
  await expect(box).toContainText("Each mark was computed when the request was served, with the rules in force at that time.");
  await expect(box).toContainText("Only since the current rules (version 3f9a1c2b7d10, since 2026-10-14 16:20)");
  await expect(box.getByRole("row", { name: "data-science gpt-4o 812 9" })).toBeVisible();
  await expect(box.getByRole("row", { name: "(no group) github · create_issue 40 3" })).toBeVisible();
  await expect(box.getByRole("row", { name: /mock\/echo/ })).toHaveCount(0); // another model is not "would be refused"
  await expect(box).toContainText("A person in two groups counts in both.");
  await expect(page.getByTestId("mark-missing-line")).toHaveText("Call records with a missing or failed mark: 0 (not counted above).");
  await expect(page.getByTestId("refused-line")).toHaveText("Refused for real (sign-in, budget, unpriced model): 12");
  await expect(page.getByTestId("stale-warning")).toHaveCount(0);
  await expect(page.getByTestId("switch-check")).toHaveCount(0); // all rules, not the current ones
  expect(seen[0]).toContain("rules=all");
  await snap(page, "audit-summary");
});

test("'only since the current rules' asks for the current version and says what the count means", async ({ page }) => {
  const seen: string[] = [];
  await setup(page, { config: audit, seen });
  await page.goto("/audit");
  await expect(page.getByTestId("would-refuse-headline")).toBeVisible();
  await page.route("**/api/audit/would-refuse*", (r) => { seen.push(new URL(r.request().url()).search); return r.fulfill({ contentType: "application/json", body: JSON.stringify({ ...summary, rules: "current", rulesVersion: "3f9a1c2b7d10", requests: 0, people: 0, groups: [] }) }); });
  await page.getByLabel(/Only since the current rules/).check();
  await expect(page.getByTestId("would-refuse-headline")).toContainText("0 requests from 0 people would have been refused.");
  expect(seen.at(-1)).toContain("rules=current");
  // The rules are 0 days old: nothing seen yet means little.
  await expect(page.getByTestId("switch-check")).toHaveText("The current rules have been in force for less than 1 day. Wait until they have been in force for 7 days before relying on this count.");
  await snap(page, "audit-summary-current-rules");
});

test("after 7 days of the current rules with nothing to count, the summary says switching would refuse nothing", async ({ page }) => {
  await setup(page, { config: { ...audit, rulesSince: "2026-10-07T08:00:00Z" } });
  await page.route("**/api/audit/would-refuse*", (r) => r.fulfill({ contentType: "application/json", body: JSON.stringify({ ...summary, rules: new URL(r.request().url()).searchParams.get("rules"), requests: 0, people: 0, groups: [] }) }));
  await page.goto("/audit");
  await page.getByLabel(/Only since the current rules/).check();
  await expect(page.getByTestId("switch-check")).toHaveText("Switching to enforcing now would refuse nothing seen since 2026-10-07 08:00 UTC.");
  // A missing mark is not "nothing".
  await page.route("**/api/audit/would-refuse*", (r) => r.fulfill({ contentType: "application/json", body: JSON.stringify({ ...summary, rules: "current", requests: 0, people: 0, markMissing: 3, groups: [] }) }));
  await page.getByLabel(/Only since the current rules/).uncheck();
  await page.getByLabel(/Only since the current rules/).check();
  await expect(page.getByTestId("switch-check")).toHaveCount(0);
});

test("missing marks are a warning with the next step", async ({ page }) => {
  await setup(page, { config: audit, summary: { ...summary, markMissing: 4 } });
  await page.goto("/audit");
  const line = page.getByTestId("mark-missing-line");
  await expect(line).toContainText("Call records with a missing or failed mark: 4 (not counted above).");
  await expect(line).toContainText("run `ambit check --production` and report the rule");
  await snap(page, "audit-summary-mark-missing");
});

test("a stale pipeline is a warning when the newest record is older than one hour", async ({ page }) => {
  await setup(page, { config: audit, summary: { ...summary, newest: "2026-10-15T08:30:00Z" } });
  await page.goto("/audit");
  await expect(page.getByTestId("stale-warning")).toContainText("No record in the last hour.");
  await expect(page.getByTestId("stale-warning")).toContainText("ambit check --production --deep");
  await snap(page, "audit-summary-stale");
});

test("after the switch to enforce, the summary stays for 30 days of audit-mode records, then goes", async ({ page }) => {
  await setup(page, { config: enforce, summary: { ...summary, newest: "2026-10-14T12:00:00Z" } });
  await page.goto("/audit");
  await expect(page.getByTestId("would-refuse-summary")).toBeVisible();
  await expect(page.getByTestId("stale-warning")).toHaveCount(0); // the pipeline warning is for audit-only mode
  await page.unrouteAll();
  await setup(page, { config: enforce, summary: { ...summary, newest: "2026-08-01T12:00:00Z" } });
  await page.goto("/audit");
  await expect(page.getByRole("heading", { name: "Audit" })).toBeVisible();
  await expect(page.getByTestId("would-refuse-summary")).toHaveCount(0);
  await setup(page, { config: enforce, summary: { ...summary, newest: null, requests: 0, groups: [] } });
});

test("in enforce mode the Audit page is as before", async ({ page }) => {
  const plain = [call("2026-10-15T09:00:00Z", { accessMode: "enforce", mark: "", outcome: "n/a" }), call("2026-10-15T08:00:00Z", { status: "403", accessMode: "enforce", mark: "", outcome: "n/a", error: "authorization failed" })];
  await setup(page, { config: enforce, calls: plain, summary: { ...summary, newest: null, requests: 0, groups: [] } });
  await page.goto("/audit");
  await page.locator("#audit-email").fill("user01@example.com");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByText("OK (200)")).toBeVisible();
  await expect(page.getByText("Refused by policy (403)")).toBeVisible();
  await expect(page.locator('#audit-outcome option[value="would-refuse"]')).toHaveCount(0); // no audit-only verdicts to filter by
});

test("the pages say what happens to what no rule names, by mode", async ({ page }) => {
  const pages: Array<[string, RegExp, RegExp]> = [
    ["/access-rules", /Audit-only mode: anything no rule names is let through and marked as would be refused/, /Anything no rule names is closed to everyone/],
    ["/models", /In audit-only mode a model that no access rule names is let through/, /A model is closed to everyone until an access rule names it/],
    ["/servers", /In audit-only mode their tools are let through/, /Their tools are closed to everyone until an access rule names them/],
    ["/", /named by no rule \(let through\)/, /closed to everyone/],
  ];
  const homeMocks = async () => { // the overview needs a person's access and one model that no rule names
    await page.route("**/api/me/access", (r) => r.fulfill({ contentType: "application/json", body: JSON.stringify({ groups: [], models: [], servers: [] }) }));
    await page.route("**/api/models", (r) => r.fulfill({ contentType: "application/json", body: JSON.stringify(r.request().headers()["referer"]?.endsWith("/") ? [{ name: "gpt-4o", allSignedIn: false, allowedGroups: [], allowedUsers: [] }] : []) }));
  };
  await setup(page, { config: audit });
  await homeMocks();
  for (const [path, inAudit] of pages) {
    await page.goto(path);
    await expect(page.locator("main")).toContainText(inAudit);
    await expect(page.locator("main")).not.toContainText(/closed to everyone|no model can be used/);
    await snap(page, `no-rule-wording-audit-${path === "/" ? "home" : path.slice(1)}`);
  }
  await page.unrouteAll();
  await setup(page, { config: enforce });
  await homeMocks();
  for (const [path, , inEnforce] of pages) {
    await page.goto(path);
    await expect(page.locator("main")).toContainText(inEnforce);
  }
});

test("Delete model in GitOps mode opens a pull request; the Secret is named", async ({ page }) => {
  await setup(page, { config: { ...enforce, mode: "gitops", namespace: "ambit-system", repository: "acme/ambit-config" } });
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  let method = "";
  await page.route("**/api/changes/4", (r) => json(r, { number: 4, closed: false, merged: false, steps: [] }));
  await page.route("**/api/models", (r) => json(r, [{ name: "m1", displayName: "", model: "gpt-4o", provider: "OpenAI", allowedGroups: [], allowedUsers: [],
    allSignedIn: false, ready: "True", message: "", price: null, keySecret: "ambit-llm-m1", consoleKey: true }]));
  await page.route("**/api/models/m1", (r) => {
    method = r.request().method();
    return json(r, { pullRequest: { number: 4, url: "https://github.test/pull/4", title: "Ambit: delete model m1", branch: "ambit/delete-model-m1-1" } }, 202);
  });
  await page.goto("/models/m1"); // Change key and Delete are on the model's page (issue 479)
  await expect(page.getByRole("button", { name: "Change key" })).toBeVisible();
  await page.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(page.getByRole("group", { name: "Delete m1" })).toContainText("The key Secret ambit-llm-m1 is deleted too.");
  await page.getByRole("button", { name: "Delete model" }).click();
  await expect(page.getByText("Pull request #4 opened")).toBeVisible();
  expect(method).toBe("DELETE");
});

test("Add model with Bedrock keys and with a Vertex AI key file: the keys are sent once and not shown", async ({ page }) => {
  await setup(page, { config: { ...enforce, mode: "direct", namespace: "ambit-system" } });
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  const sent: Record<string, unknown>[] = [];
  await page.route("**/api/models", (r) => {
    if (r.request().method() !== "POST") return json(r, []);
    sent.push(r.request().postDataJSON());
    return json(r, { name: "x", displayName: "", model: "m", provider: "Bedrock", allowedGroups: [], allowedUsers: [], allSignedIn: false, ready: "Unknown", message: "", price: null, keySecret: "", consoleKey: false }, 201);
  });
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  let form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("bed");
  await form.getByLabel("Provider").selectOption("Bedrock");
  await form.getByLabel("Model ID").fill("anthropic.claude-sonnet");
  await form.getByLabel("Enter the keys here").check();
  await form.getByLabel("AWS access key ID").fill("AKIAFAKE0123456789AB");
  await form.getByLabel("AWS secret access key").fill("fake-secret-not-real");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ provider: "Bedrock", credentials: "entered", awsKeys: { accessKey: "AKIAFAKE0123456789AB", secretKey: "fake-secret-not-real" } });
  expect(sent[0].apiKey).toBeUndefined();

  await page.getByRole("button", { name: "Add model" }).click();
  form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("vx");
  await form.getByLabel("Provider").selectOption("VertexAI");
  await form.getByLabel("Model ID").fill("gemini-2.5-pro");
  await form.getByLabel("Google Cloud project ID").fill("acme-ml");
  await form.getByLabel("Upload the key file").check();
  const file = JSON.stringify({ type: "service_account", client_email: "gw@acme-ml.iam.gserviceaccount.com", private_key: "FAKE-PRIVATE-KEY" });
  await form.getByLabel("Google service-account key file").setInputFiles({ name: "acme-ml.json", mimeType: "application/json", buffer: Buffer.from(file) });
  await expect(form.getByText("Selected: acme-ml.json")).toBeVisible();
  await expect(page.locator("body")).not.toContainText("FAKE-PRIVATE-KEY");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect.poll(() => sent.length).toBe(2);
  expect(sent[1]).toMatchObject({ provider: "VertexAI", credentials: "entered", googleKeyFile: file, vertexai: { projectId: "acme-ml" } });
});

// #203: the guard's record of a compressed tool result is shown on the row of its call, and exported.
const compressed = [
  call("2026-10-15T09:58:00Z", { method: "tools/call", server: "github", tool: "list_workflow_runs", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0,
    compression: { mode: "shorten", bytesIn: 38093, bytesOut: 10035, match: "call-id", parts: [{ part: 0, type: "logs", bytesIn: 38093, bytesOut: 10035, omitted: 14 }] } }),
  call("2026-10-15T09:57:00Z", { method: "tools/call", server: "github", tool: "list_workflow_runs", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0 }),
  call("2026-10-15T09:56:00Z", { method: "tools/call", server: "github", tool: "create_issue", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0,
    compression: { mode: "lossless", bytesIn: 3000, bytesOut: 1800, match: "call-id", parts: [{ part: 0, type: "json", bytesIn: 2000, bytesOut: 1200, omitted: 0 }, { part: 2, type: "yaml", bytesIn: 1000, bytesOut: 600, omitted: 0 }] } }),
];

test("a compressed tool result is tagged on its own row, with its sizes", async ({ page }) => {
  await setup(page, { config: enforce, calls: compressed });
  await search(page);
  const rows = page.getByRole("row", { name: /tools\/call · list_workflow_runs/ });
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0).getByTestId("compression-tag")).toHaveText("shortened");
  await expect(rows.nth(0).getByTestId("compression-tag")).toHaveAttribute("title", "shorten: parts were left out");
  await rows.nth(0).locator("td").first().click(); // the sizes are in the call panel; the row is one line
  await expect(page.locator("[data-quick-look]")).toContainText("Result shortened: 37.2 KB → 9.8 KB (shorten, logs, 14 parts left out)");
  await expect(rows.nth(1).getByTestId("compression-tag")).toHaveCount(0);
  const both = page.getByRole("row", { name: /tools\/call · create_issue/ });
  await expect(both.getByTestId("compression-tag")).toHaveText("compressed");
  await both.locator("td").first().click();
  await expect(page.locator("[data-quick-look]")).toContainText("Text 1: result compressed: 2.0 KB → 1.2 KB (lossless, json)");
  await expect(page.locator("[data-quick-look]")).toContainText("Text 3: result compressed: 1000 bytes → 600 bytes (lossless, yaml)");
  await expect(page.getByText("has no compression record")).toBeVisible();
  await snap(page, "audit-compression");
});

test("CSV has the compression columns at the end", async ({ page }) => {
  await setup(page, { config: enforce, calls: compressed });
  await search(page);
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  const lines = readFileSync(await download.path(), "utf8").trim().split("\n");
  expect(lines[0]).toBe("time_utc,email,what,server_or_model,outcome,status,reason,input_tokens,output_tokens,mark,rules_version,result_bytes_in,result_bytes_out,compression,injection,agent,agent_mode,agent_owner_at_issue,agent_owner_now,platform_declared,grant_id,token_issuer,ingress,call_id,masked_places,withheld_reason,refusal,limit,limit_group,key_prefix,key_agent,person");
  expect(lines[1]).toMatch(/"38093","10035","shorten logs 14",""(?:,"[^"]*"){17}$/);
  expect(lines[2]).toMatch(/"","","",""(?:,"[^"]*"){17}$/);
  expect(lines[3]).toMatch(/"3000","1800","lossless json 0; lossless yaml 0",""(?:,"[^"]*"){17}$/);
});

// #82: what the injection guard found in a tool result is tagged on the row of its call (rule names, never the text),
// can be filtered, and is exported.
const injected = [
  call("2026-10-15T09:58:00Z", { method: "tools/call", server: "web", tool: "fetch_page", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0,
    injection: { action: "masked", mode: "mask", rules: ["chatml-marker", "ignore-previous-instructions"] } }),
  call("2026-10-15T09:57:00Z", { method: "tools/call", server: "web", tool: "fetch_page", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0 }),
  call("2026-10-15T09:56:00Z", { method: "tools/call", server: "web", tool: "read_file", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0,
    injection: { action: "rejected", mode: "reject", rules: ["hide-from-user"] } }),
  // the search waits for this row (see search())
  call("2026-10-15T09:55:00Z", { method: "tools/call", server: "github", tool: "create_issue", model: "", route: "ambit/mcp", accessMode: "enforce", mark: "", outcome: "n/a", inputTokens: 0, outputTokens: 0 }),
];

test("an injection finding is tagged on its own row, with the rule names", async ({ page }) => {
  await setup(page, { config: enforce, calls: injected });
  await search(page);
  const masked = page.getByRole("row", { name: /tools\/call · fetch_page/ }).first();
  await expect(masked.getByTestId("injection-tag")).toHaveText("injection masked");
  await masked.locator("td").first().click();
  await expect(page.locator("[data-quick-look]").getByTestId("injection-rules")).toHaveText("Rules: chatml-marker, ignore-previous-instructions");
  await expect(page.getByRole("row", { name: /tools\/call · fetch_page/ }).nth(1).getByTestId("injection-tag")).toHaveCount(0);
  await expect(page.getByRole("row", { name: /tools\/call · read_file/ }).getByTestId("injection-tag")).toHaveText("injection refused");
  await expect(page.getByText("a tripwire")).toBeVisible();
  await snap(page, "audit-injection");
});

test("the injection filter keeps only the results with a finding", async ({ page }) => {
  await setup(page, { config: enforce, calls: injected });
  await search(page);
  await expect(page.getByRole("row", { name: /tools\/call/ })).toHaveCount(4);
  await page.getByLabel("Only results with an injection finding").check();
  await expect(page.getByRole("row", { name: /tools\/call/ })).toHaveCount(2);
  await expect(page.getByTestId("injection-tag")).toHaveCount(2);
});

test("calls without a finding show no injection filter", async ({ page }) => {
  await setup(page, { config: enforce, calls: compressed });
  await search(page);
  await expect(page.getByLabel("Only results with an injection finding")).toHaveCount(0);
});

test("CSV has the injection column at the end", async ({ page }) => {
  await setup(page, { config: enforce, calls: injected });
  await search(page);
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  const lines = readFileSync(await download.path(), "utf8").trim().split("\n");
  expect(lines[1]).toMatch(/"masked: chatml-marker; ignore-previous-instructions"(?:,"[^"]*"){17}$/);
  expect(lines[2]).toMatch(/""(?:,"[^"]*"){17}$/);
  expect(lines[3]).toMatch(/"rejected: hide-from-user"(?:,"[^"]*"){17}$/);
});
