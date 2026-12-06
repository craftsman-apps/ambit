import { expect, test, type Page } from "@playwright/test";
import { setup, signInIfLive } from "./detail-mock";

// Issue 652: the budget form sends the version of the budget that it was opened on; the server refuses a save when the budget has
// changed since, and the form shows the message. Every API answer is a mock (see detail-mock.ts for how to run it).
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

// The list as the console sends it; "eng" is at generation 7.
const budget = (name: string, generation: number) => ({ name, group: name, groupLimit: 200, userLimit: 5, groupUsed: 0, users: [], groupDollarLimit: "", userDollarLimit: "", groupSpent: 0,
  groupMinuteLimit: null, userMinuteLimit: null, ready: "True", message: "", resetsAt: "2026-12-07T00:00:00Z", gitManaged: false, generation });
const list = (page: Page) => page.route("**/api/budgets", (route) =>
  route.request().method() === "GET" ? route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify([budget("eng", 7)]) }) : route.fallback());

test("Save sends the generation that the form was opened on, and a refusal for an old form is shown with its message", async ({ page }) => {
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
  expect(sent[0]).toMatchObject({ group: "eng", userRequestsPerDay: 9, generation: 7 });
});

test("a new budget sends no generation", async ({ page }) => {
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
  expect(sent[0]).not.toHaveProperty("generation");
});
