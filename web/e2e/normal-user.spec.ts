import { expect, test, type Page } from "@playwright/test";
import { rules, setup, signInIfLive, snap, row } from "./detail-mock";

// What a person who is not an admin sees (0.10.0): the API sends them a catalogue without private fields, and the pages say
// in plain words what is not open to them. The mocks here are those reduced answers; the Go tests hold the answers themselves.
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

const open = { name: "time", displayName: "Time", connection: "", transport: "stdio", ready: "True", gitManaged: false, toolPinningOff: false, frontDoor: false,
  tools: [{ name: "get_current_time", description: "Get the current time", readOnlyHint: true }], changedTools: ["convert_time"], newTools: 2, toolsRead: "True", toolsReadReason: "", rules: ["eng-time"] };
const notMine = { ...open, name: "github", displayName: "GitHub", connection: "github", transport: "streamable-http", tools: [], changedTools: [], newTools: 3, rules: [] };
const model = { name: "z-ai-glm-5-3", displayName: "GLM 5.3", model: "z-ai/glm-5.3", provider: "Openrouter", allowedGroups: ["eng"], allowedUsers: [], allSignedIn: false, ready: "True", price: null };
const closedModel = { ...model, name: "gpt", displayName: "GPT", model: "gpt-4o-mini", provider: "OpenAI", allowedGroups: [] };
const myRule = { name: "eng-time", groups: ["eng"], users: [], allSignedIn: false, models: [], servers: [{ name: "time", tools: ["get_current_time"] }], ready: "True", gitManaged: false };

async function asViewer(page: Page, o: { rules?: object[] } = {}) {
  const seen: { method: string; path: string }[] = [];
  await setup(page, { role: "viewer", gitops: true, servers: [open, notMine], models: [model, closedModel], requests: [], testCalls: true, seen });
  const json = (body: unknown) => (r: { fulfill: (o: object) => Promise<void> }) => r.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/access-rules", json(o.rules ?? [myRule]));
  await page.route("**/api/access-rules/eng-time", json(myRule));
  return seen;
}

const rulePanel = (page: Page) => page.locator("aside[aria-label='Rule details']");

// Words that say something is shut for everyone, or that nobody has it: a person who is not an admin cannot know either.
const forAdminsOnly = /Nobody yet|closed to everyone|no model can be used/;

test("the server list has no address or approver columns and says what is not open", async ({ page }) => {
  await asViewer(page);
  await page.goto("/servers");
  await expect(row(page, "github")).toContainText("Not open to you");
  await expect(row(page, "github")).toContainText("3 wait for approval");
  await expect(row(page, "time")).toContainText("eng-time");
  for (const h of ["Runs", "Approved by"]) await expect(page.getByRole("columnheader", { name: h })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Your requests that wait" })).toBeVisible();
  await expect(page.locator("main")).not.toContainText(forAdminsOnly);
  await snap(page, "normal-user-servers");
});

test("a server page shows the approved tools and that others wait, with no address", async ({ page }) => {
  await asViewer(page);
  await page.goto("/servers/time");
  await expect(page.getByTestId("tool-get_current_time")).toContainText("Get the current time");
  await expect(page.locator("dl").first()).toContainText("1 open, 3 wait for an admin's approval");
  for (const dt of ["URL", "Image", "Approved by"]) await expect(page.locator("dt", { hasText: dt })).toHaveCount(0);
  await expect(page.getByTestId("changed-tools")).toContainText("Changed, waiting for approval: convert_time");
  await expect(page.getByTestId("changed-tools")).toContainText("2 new tools wait for approval.");
  await expect(page.getByTestId("section-history")).toContainText("Only your own requests are shown here.");
  await expect(page.getByRole("button", { name: /Approve|Use my account/ })).toHaveCount(0);
  await snap(page, "normal-user-server-page");

  await page.goto("/servers/github");
  await expect(page.getByTestId("section-tools")).toContainText("No tool is open yet.");
  await expect(page.getByTestId("test-buttons")).toContainText("No read-only tool is open to test yet");
  await expect(page.getByTestId("test-buttons")).not.toContainText("marks no tool as read-only");
  await expect(page.getByTestId("section-who")).toContainText("No access rule includes you for this MCP server. It is not open to you.");
  await expect(page.locator("main")).not.toContainText(forAdminsOnly);
});

test("models say what is not open to the reader", async ({ page }) => {
  await asViewer(page, { rules: [] });
  await page.goto("/models");
  await expect(page.getByTestId("model-gpt")).toContainText("Not open to you");
  await expect(page.getByTestId("model-z-ai-glm-5-3")).toContainText("eng");
  await expect(page.locator("main")).not.toContainText(forAdminsOnly);
  await snap(page, "normal-user-models");

  await page.goto("/models/gpt");
  await expect(page.getByTestId("section-who")).toContainText("No access rule includes you for this model. It is not open to you.");
  await expect(page.locator("main")).not.toContainText(forAdminsOnly);
});

test("the rules page shows the rules that apply, without authors or policy text, and asks for no open changes", async ({ page }) => {
  const seen = await asViewer(page);
  await page.goto("/access-rules?rule=eng-time");
  await expect(rulePanel(page)).toContainText("Only admins can see the policy text.");
  await expect(rulePanel(page)).toContainText("Only your own groups and address are shown.");
  await expect(page.getByRole("columnheader", { name: "Source" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Needs attention/ })).toHaveCount(0);
  await expect(page.locator("main")).not.toContainText(/applied directly to the cluster|GitOps mode/);
  expect(seen.filter((s) => s.path === "/api/changes")).toEqual([]);
  await snap(page, "normal-user-access-rules");
});

test("with no rule that applies, the rules page says so", async ({ page }) => {
  await asViewer(page, { rules: [] });
  await page.goto("/access-rules");
  await expect(page.locator("main")).toContainText("No access rule applies to you.");
  await expect(page.locator("main")).not.toContainText(forAdminsOnly);
});

test("the card of a waiting request shows every setting that the approval copies", async ({ page }) => {
  const request = { name: "req-crm", serverName: "crm", displayName: "CRM", image: "ghcr.io/org/crm@sha256:ab", url: "", connection: "", transport: "stdio", reason: "",
    requestedBy: "user07@example.com", requestedAt: "2026-12-02T10:00:00Z", decision: "", decidedBy: "", decidedAt: null, comment: "", pullRequest: "", state: "", note: "",
    settings: { env: [{ name: "MODE", value: "fast" }, { name: "TOKEN", secretKeyRef: { name: "crm-token", key: "token" } }], args: ["--verbose"], mcpPort: 9000 } };
  await setup(page, { role: "approver", requests: [request] });
  await page.goto("/servers");
  const card = page.getByTestId("request-crm");
  for (const text of ["MODE=fast", "TOKEN from the Secret crm-token, key token", "--verbose", "Port 9000"]) await expect(card).toContainText(text);
});

test("the card of a waiting request shows characters that are not visible in every text of the request", async ({ page }) => {
  const turn = "\u202e", gap = "\u200b";
  const request = { name: "req-crm", serverName: "crm", displayName: `CRM${gap}`, image: "", url: `https://good.example/${turn}gnp.mcp`, connection: `app${gap}`, transport: "streamable-http", reason: `Needed${turn}`,
    requestedBy: "user07@example.com", requestedAt: "2026-12-02T10:00:00Z", decision: "", decidedBy: "", decidedAt: null, comment: "", pullRequest: "", state: "", note: `note${gap}` };
  await setup(page, { role: "approver", requests: [request] });
  await page.goto("/servers");
  const card = page.getByTestId("request-crm");
  for (const text of ["CRM\\u{200B}", "https://good.example/\\u{202E}gnp.mcp", "app\\u{200B}", "Needed\\u{202E}", "note\\u{200B}"]) await expect(card).toContainText(text);
  expect(await card.innerText()).not.toMatch(new RegExp(`[${turn}${gap}]`));
});

test("an admin still sees every column", async ({ page }) => {
  await setup(page);
  await page.goto("/servers");
  for (const h of ["Runs", "Approved by"]) await expect(page.getByRole("columnheader", { name: h })).toBeVisible();
  await snap(page, "admin-servers");
  await page.goto("/servers/time");
  await expect(page.locator("dt", { hasText: "Approved by" })).toBeVisible();
  await snap(page, "admin-server-page");
  await page.goto("/models");
  await expect(page.getByRole("columnheader", { name: "Who can use it" })).toBeVisible();
  await snap(page, "admin-models");
  await page.goto(`/access-rules?rule=${rules[1]!.name}`);
  await expect(page.getByRole("columnheader", { name: "Source" })).toBeVisible();
  await expect(rulePanel(page)).toContainText("Policy the gateway enforces");
  await snap(page, "admin-access-rules");
});
