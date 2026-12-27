import { expect, test, type Page, type Route } from "@playwright/test";
import { gpt, rules, setup, snap, signInIfLive, type Setup } from "./detail-mock";

// The access rule pages (issue 485): /access-rules/new and /access-rules/<name>/edit as full-width pages, the panel's
// name links, and the way back to the list. Every API answer is a mock (see detail-mock.ts for how to run it).
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

type Sent = { method: string; path: string; body: Record<string, unknown> };
// Adds to detail-mock's answers: what a save returns, a rule that Git manages, the policy shown in the panel, and a rule
// that is deleted while its page is open (flag.gone).
async function mocks(page: Page, o: { saveStatus?: number; saveBody?: unknown; gitops?: boolean; setup?: Setup } = {}) {
  const sent: Sent[] = [];
  const flag = { gone: false };
  await setup(page, o.setup);
  const fromGit = { ...rules[0], name: "from-git", gitManaged: true, createdBy: "" };
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", (route) => {
    const req = route.request();
    const p = new URL(req.url()).pathname;
    if (req.method() === "POST" || req.method() === "PUT") {
      if (!p.startsWith("/api/access-rules")) return route.fallback();
      sent.push({ method: req.method(), path: p, body: req.postDataJSON() });
      if (o.saveStatus === 404) flag.gone = true; // the rule is gone: the list no longer has it
      return json(route, o.saveBody ?? { name: "finance-payments-eu" }, o.saveStatus ?? 200);
    }
    if (p === "/api/changes/7") return json(route, { number: 7, url: "https://git.example/pull/7", title: "Change from-git", merged: false, closed: false, verb: "change", kind: "AccessRule", name: "from-git", steps: [] });
    if (p === "/api/config" && o.gitops) return json(route, { mode: "gitops", accessMode: "enforce", repository: "acme/config" });
    if (p === "/api/access-rules") return json(route, [...rules, fromGit].filter((r) => !(flag.gone && r.name === "eng-time")));
    if (p === "/api/access-rules/eng-models") return json(route, { ...rules[0], effective: [{ model: "z-ai-glm-5-3", modelName: "z-ai/glm-5.3", cel: "true" }], effectiveServers: [] });
    if (p === "/api/access-rules/eng-time") return json(route, { ...rules[1], effective: [], effectiveServers: [{ server: "time", cel: "true" }] });
    return route.fallback();
  });
  return { sent, flag };
}
const choose = (page: Page, name: string | RegExp) => page.getByRole("form").getByLabel(name);

test("the panel's model and server names are links to their pages", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules?rule=eng-models");
  const panel = page.locator("aside[aria-label='Rule details']");
  await expect(panel.getByRole("link", { name: "z-ai-glm-5-3" }).first()).toHaveAttribute("href", "/models/z-ai-glm-5-3");
  await expect(panel.getByRole("link", { name: "z-ai-glm-5-3" })).toHaveCount(2); // "Can use" and the policy
  await panel.getByRole("link", { name: "z-ai-glm-5-3" }).first().click();
  await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3$/);
  await page.goto("/access-rules?rule=eng-time");
  await expect(panel.getByRole("link", { name: "time", exact: true })).toHaveCount(2);
  await expect(panel.getByRole("link", { name: "time", exact: true }).first()).toHaveAttribute("href", "/servers/time");
  await expect(panel).toContainText("get_current_time"); // the tools stay as text after the link
  await panel.getByRole("link", { name: "time", exact: true }).first().click();
  await expect(page).toHaveURL(/\/servers\/time$/);
});

test("New rule opens the page, Create saves and returns to the list with the same filter and the rule selected", async ({ page }) => {
  const { sent } = await mocks(page);
  await page.goto("/access-rules?filter=attention&rule=eng-time");
  await page.getByRole("button", { name: "New rule" }).click();
  await expect(page).toHaveURL("/access-rules/new?filter=attention&rule=eng-time");
  await expect(page.getByRole("heading", { level: 1, name: "New access rule" })).toBeVisible();
  await expect(page.locator("aside")).toHaveCount(0); // a page, not the side column
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).fill("Finance payments (EU)");
  await expect(form.getByTestId("saved-as-name")).toHaveText("finance-payments-eu");
  await form.getByLabel("Everyone signed in").check();
  await form.getByLabel("gpt").check();
  await snap(page, "rule-form-new");
  await form.getByRole("button", { name: "Create rule" }).click();
  await expect(page).toHaveURL("/access-rules?filter=attention&rule=finance-payments-eu");
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ method: "POST", path: "/api/access-rules", body: { displayName: "Finance payments (EU)", allSignedIn: true, models: ["gpt"] } });
});

test("Edit opens the page with the rule's values, Save changes sends a PUT, Cancel keeps the list state", async ({ page }) => {
  const { sent } = await mocks(page);
  await page.goto("/access-rules?rule=eng-time");
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  await expect(page).toHaveURL("/access-rules/eng-time/edit?rule=eng-time");
  await expect(page.getByRole("heading", { level: 1, name: "Edit eng-time" })).toBeVisible();
  await expect(choose(page, /^time\b/)).toBeChecked();
  await expect(choose(page, "Only these tools")).toBeChecked();
  await expect(choose(page, "get_current_time")).toBeChecked();
  await expect(choose(page, "convert_time")).not.toBeChecked();
  await choose(page, "convert_time").check();
  const limits = page.getByTestId("limits-time");
  await limits.getByRole("button", { name: "Add a limit" }).click();
  await limits.getByLabel("Argument name").fill("timezone");
  await limits.getByLabel("Values").fill("UTC, Europe/Paris");
  await snap(page, "rule-form-edit");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page).toHaveURL("/access-rules?rule=eng-time");
  expect(sent[0]).toMatchObject({ method: "PUT", path: "/api/access-rules/eng-time", body: { servers: [{ name: "time", tools: ["get_current_time", "convert_time"], arguments: [{ name: "timezone", oneOf: ["UTC", "Europe/Paris"] }] }] } });
  await page.goto("/access-rules?filter=attention&rule=eng-time");
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page).toHaveURL("/access-rules?filter=attention&rule=eng-time");
  await expect(page.getByRole("button", { name: /^Needs attention/ })).toHaveAttribute("aria-pressed", "true");
  expect(sent).toHaveLength(1);
});

// Issue 652: the form sends the version of the rule that it was opened on; the server refuses a save when the rule has changed since.
test("Save sends the version that the form was opened on, and a refusal for an old form is shown with its message", async ({ page }) => {
  const { sent } = await mocks(page, { saveStatus: 409, saveBody: { error: "This access rule was changed after you opened the form. Reload the page and make your change again." } });
  await page.goto("/access-rules/eng-time/edit");
  await choose(page, "convert_time").check();
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page.getByTestId("form-error")).toHaveText("This access rule was changed after you opened the form. Reload the page and make your change again.");
  expect(sent).toHaveLength(1);
  expect(sent[0].body.version).toBe("u-time.4"); // eng-time's version in the mock
  await expect(page).toHaveURL(/\/access-rules\/eng-time\/edit$/); // the form stays; nothing was saved
});

test("a new rule sends no version", async ({ page }) => {
  const { sent } = await mocks(page);
  await page.goto("/access-rules/new");
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).fill("Finance payments");
  await form.getByLabel("Everyone signed in").check();
  await form.getByLabel("gpt").check();
  await form.getByRole("button", { name: "Create rule" }).click();
  await expect(page).toHaveURL("/access-rules?rule=finance-payments-eu"); // the mock answers with this name
  expect(sent[0].body).not.toHaveProperty("version");
});

test("an old ?edit= link opens the form page", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules?edit=new");
  await expect(page).toHaveURL("/access-rules/new");
  await expect(page.getByRole("heading", { level: 1, name: "New access rule" })).toBeVisible();
  await page.goto("/access-rules?edit=eng-time&rule=eng-time");
  await expect(page).toHaveURL("/access-rules/eng-time/edit?rule=eng-time");
  await expect(page.getByRole("heading", { level: 1, name: "Edit eng-time" })).toBeVisible();
});

test("a link from a model or server page starts the new rule with it chosen; an unknown name is ignored", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules/new?model=z-ai-glm-5-3");
  await expect(choose(page, /^z-ai-glm-5-3/)).toBeChecked();
  await expect(choose(page, "gpt")).not.toBeChecked();
  await page.goto("/access-rules/new?server=time");
  await expect(choose(page, /^time\b/)).toBeChecked();
  await expect(choose(page, "All tools, including ones it adds later")).toBeChecked();
  await page.goto("/access-rules/new?model=gone&server=gone");
  await expect(page.getByRole("form", { name: "New access rule" })).toBeVisible();
  await expect(page.getByRole("form").locator("input[type=checkbox]:checked")).toHaveCount(0);
});

test("a first click on a server or model on the new page works: no field has focus whose error would move the box (issue 538)", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules/new");
  await choose(page, /^time\b/).check();
  await choose(page, "gpt").check();
});

test("every mistake is shown with its reason, and an answer from the server is shown in the form", async ({ page }) => {
  await mocks(page, { saveStatus: 409, saveBody: { error: "access rule eng-models already grants exactly this" } });
  await page.goto("/access-rules/new");
  const form = page.getByRole("form", { name: "New access rule" });
  await expect(form.getByTestId("still-to-do")).toHaveText("To create the rule, still to do: Name, Who and Can use.");
  await form.getByRole("button", { name: "Create rule" }).press("Enter"); // not a click: the Name error appears on blur and moves the button
  await expect(form.getByRole("alert").filter({ hasText: "Choose who the rule lets in" })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "Choose at least one model or MCP server" })).toBeVisible();
  await form.getByLabel("Name", { exact: true }).fill("日本語 ☃ rule");
  await form.getByLabel("Everyone signed in").check();
  await form.getByLabel("z-ai-glm-5-3").check();
  await form.getByRole("button", { name: "Create rule" }).click();
  await expect(form.getByTestId("form-error")).toHaveText("Access rule eng-models already grants exactly this.");
  await expect(page).toHaveURL(/\/access-rules\/new$/); // the form keeps what was typed
});

test("a rule that is not there shows the not found state; one deleted while it is edited keeps its form with Save off", async ({ page }) => {
  const { flag } = await mocks(page);
  await page.goto("/access-rules/nope/edit");
  await expect(page.getByRole("alert")).toContainText("There is no access rule named nope. It may have been deleted.");
  await expect(page.getByRole("link", { name: "Back to Access rules" })).toHaveAttribute("href", "/access-rules");
  await page.goto("/access-rules/eng-time/edit");
  await expect(page.getByRole("button", { name: "Save changes" })).toBeEnabled();
  flag.gone = true;
  await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange"))); // the list is read again
  await expect(page.getByTestId("deleted-banner")).toContainText("This access rule was deleted.");
  await expect(page.getByRole("button", { name: "Save changes" })).toBeDisabled();
});

test("a rule managed in Git is read-only here; in GitOps mode Save opens a pull request", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules/from-git/edit");
  await expect(page.getByText("This rule is managed in Git. Change it with a pull request")).toBeVisible();
  await expect(page.getByRole("form")).toHaveCount(0);
  await mocks(page, { gitops: true, saveBody: { pullRequest: { number: 7, url: "https://git.example/pull/7" } } });
  await page.goto("/access-rules/from-git/edit");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Pull request #7 opened" })).toBeVisible();
});

test("a viewer who is not an admin cannot use the pages", async ({ page }) => {
  await setup(page, { role: "viewer" });
  await page.goto("/access-rules/new");
  await expect(page.getByRole("alert")).toHaveText("Only admins can create or change access rules.");
});

test("at 390 px the form is one column and the page does not scroll sideways", async ({ page }) => {
  await mocks(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/access-rules/eng-time/edit");
  await expect(page.getByRole("button", { name: "Save changes" })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test("a name in the panel whose model or server no longer exists stays text, not a link to a page that says not found", async ({ page }) => {
  await mocks(page, { setup: { models: [gpt], servers: [] } });
  await page.goto("/access-rules?rule=eng-models");
  const panel = page.locator("aside[aria-label='Rule details']");
  await expect(panel.getByText("z-ai-glm-5-3").first()).toBeVisible();
  await expect(panel.getByRole("link", { name: "z-ai-glm-5-3" })).toHaveCount(0);
  await page.goto("/access-rules?rule=eng-time");
  await expect(panel.getByText("get_current_time")).toBeVisible();
  await expect(panel.getByRole("link", { name: "time", exact: true })).toHaveCount(0);
});

test("Save on a rule that was deleted says so: the banner shows and Save goes off", async ({ page }) => {
  await mocks(page, { saveStatus: 404, saveBody: { error: "no access rule named eng-time" } });
  await page.goto("/access-rules/eng-time/edit");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page.getByTestId("deleted-banner")).toBeVisible();
  await expect(page.getByRole("button", { name: "Save changes" })).toBeDisabled();
});

test("saving a rule with a new server says that agents need the server in their own scope", async ({ page }) => {
  await mocks(page, { saveBody: { name: "eng-time" } });
  await page.goto("/access-rules/new");
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).fill("Time for agents");
  await form.getByLabel("Everyone signed in").check();
  await choose(page, /^time\b/).check();
  await form.getByRole("button", { name: "Create rule" }).click();
  await expect(page).toHaveURL("/access-rules?rule=eng-time");
  await expect(page.getByTestId("agent-scope-note")).toHaveText("Agents can use a server only when their own scope lists it.");
});

test("saving a rule with a new server added to it says that agents need the server in their own scope; other saves do not", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules/eng-time/edit");
  await choose(page, /^github\b/).check();
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page).toHaveURL("/access-rules?rule=eng-time");
  await expect(page.getByTestId("agent-scope-note")).toHaveText("Agents can use a server only when their own scope lists it.");
  await page.goto("/access-rules/eng-models/edit");
  await choose(page, "gpt").check();
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page).toHaveURL("/access-rules?rule=eng-models");
  await expect(page.getByTestId("agent-scope-note")).toHaveCount(0);
});

test("changing the filter with a rule open keeps Esc closing the panel with one Back", async ({ page }) => {
  await mocks(page);
  await page.goto("/access-rules");
  await page.getByRole("row", { name: /eng-models/ }).click();
  await expect(page).toHaveURL("/access-rules?rule=eng-models");
  await page.getByRole("button", { name: /^Needs attention/ }).click();
  await expect(page).toHaveURL("/access-rules?rule=eng-models&filter=attention");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL("/access-rules");
});
