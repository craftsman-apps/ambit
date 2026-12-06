import { expect, test, type Page } from "@playwright/test";
import { setup, signInIfLive } from "./detail-mock";

// Issue 652: the budget form sends the version of the budget that it was opened on; the server refuses a save when the budget has
// changed since, and the form shows the message. Every API answer is a mock (see detail-mock.ts for how to run it).
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

// The list as the console sends it; "eng" is at version u-eng.7.
const budget = (name: string, version: string) => ({ name, group: name, groupLimit: 200, userLimit: 5, groupUsed: 0, users: [], groupDollarLimit: "", userDollarLimit: "", groupSpent: 0,
  groupMinuteLimit: null, userMinuteLimit: null, ready: "True", message: "", resetsAt: "2026-12-07T00:00:00Z", gitManaged: false, version });
const list = (page: Page) => page.route("**/api/budgets", (route) =>
  route.request().method() === "GET" ? route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify([budget("eng", "u-eng.7"), { ...budget("ml", "u-ml.1"), userLimit: 8 }]) }) : route.fallback());

test("Save sends the version that the form was opened on, and a refusal for an old form is shown with its message", async ({ page }) => {
  await setup(page);
  await list(page);
  const sent: Record<string, unknown>[] = [];
  await page.route("**/api/budgets/eng", (route) => {
    if (route.request().method() !== "PUT") return route.fallback();
    sent.push(route.request().postDataJSON());
    return route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "This budget was changed after you opened the form. Reload the page and make your change again." }) });
  });
  await page.goto("/budgets");
  await page.getByTestId("budget-eng").getByRole("button", { name: "Edit" }).click();
  const form = page.getByRole("form", { name: "Change budget for eng" });
  await form.getByLabel("Each person, requests per day").fill("9");
  await form.getByRole("button", { name: "Save" }).click();
  await expect(form.getByRole("alert")).toHaveText("This budget was changed after you opened the form. Reload the page and make your change again.");
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ group: "eng", userRequestsPerDay: 9, version: "u-eng.7" });
});

test("a new budget sends no version", async ({ page }) => {
  await setup(page);
  await list(page);
  const sent: Record<string, unknown>[] = [];
  await page.route("**/api/budgets", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    sent.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ name: "ops" }) });
  });
  await page.goto("/budgets");
  await page.getByRole("button", { name: "New budget" }).click();
  await page.getByLabel("Group (as your identity provider names it)").fill("ops");
  await page.getByLabel("Each person, requests per day").fill("3");
  await page.getByRole("button", { name: "Add budget" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).not.toHaveProperty("version");
});

// The form on the page is one component: moving from New (or from one budget) to another budget's Edit must not keep the first
// form's values or version, or a save would go to the second budget with the first one's state.
test("Edit on another row starts a form of its own: its values and its version", async ({ page }) => {
  await setup(page);
  await list(page);
  const sent: { url: string; body: Record<string, unknown> }[] = [];
  await page.route("**/api/budgets/*", (route) => {
    if (route.request().method() !== "PUT") return route.fallback();
    sent.push({ url: new URL(route.request().url()).pathname, body: route.request().postDataJSON() });
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ name: "ml" }) });
  });
  await page.goto("/budgets");
  await page.getByRole("button", { name: "New budget" }).click();
  await page.getByLabel("Group (as your identity provider names it)").fill("eng");
  await page.getByLabel("Each person, requests per day").fill("1");
  await page.getByTestId("budget-eng").getByRole("button", { name: "Edit" }).click();
  await expect(page.getByLabel("Each person, requests per day")).toHaveValue("5"); // eng's value, not the draft of the new form
  await page.getByTestId("budget-ml").getByRole("button", { name: "Edit" }).click();
  const form = page.getByRole("form", { name: "Change budget for ml" });
  await expect(form.getByLabel("Each person, requests per day")).toHaveValue("8");
  await form.getByRole("button", { name: "Save" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ url: "/api/budgets/ml", body: { group: "ml", userRequestsPerDay: 8, version: "u-ml.1" } });
});
