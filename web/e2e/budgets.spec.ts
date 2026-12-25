import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { setup, signInIfLive } from "./detail-mock";

// The Budgets page: one line for each limit, and the form with the week and month fields and the gateway's 16 places.
// Every API answer is a mock (see detail-mock.ts for how to run it). AMBIT_SCREENSHOTS_DIR writes the screens.
test.use({ viewport: { width: 1280, height: 900 }, colorScheme: "light", timezoneId: "Asia/Seoul" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

const SINCE = "2026-12-23T09:14:00Z";
const user = (n: number, used: number, percent: number) => ({ email: `user${String(n).padStart(2, "0")}@example.com`, used, percent });
const limit = (window: string, kind: string, per: string, cap: number, resetsAt: string, o: object = {}) =>
  ({ window, kind, per, limit: cap, used: null, percent: null, resetsAt, ...o });
const view = (name: string, o: Record<string, unknown> = {}) => ({ name, group: name, groupLimit: null, userLimit: null, groupUsed: 0, users: [],
  groupDollarLimit: "", userDollarLimit: "", groupSpent: 0, groupWeekDollarLimit: "", userWeekDollarLimit: "", groupMonthDollarLimit: "", userMonthDollarLimit: "",
  groupMinuteLimit: null, userMinuteLimit: null, limits: [], places: 0, ready: "True", message: "", resetsAt: "2026-12-24T00:00:00Z", gitManaged: false, version: `u-${name}.1`, ...o });

const eng = view("eng", { groupMonthDollarLimit: "5000", userWeekDollarLimit: "50", groupLimit: 500, userMinuteLimit: 10, places: 4, limits: [
  limit("month", "dollars", "group", 5000, "2027-01-01T00:00:00Z", { used: 2100, percent: 42, countedSince: SINCE }),
  limit("week", "dollars", "person", 50, "2026-12-28T00:00:00Z", { users: [user(9, 41, 82), user(5, 3, 6), user(1, 2, 4), user(2, 1, 2), user(3, 0.5, 1), user(4, 0.00003, 0), user(6, 0.00002, 0)] }),
  limit("day", "requests", "group", 500, "2026-12-24T00:00:00Z", { used: 120, percent: 24 }),
  limit("minute", "requests", "person", 10, "2026-12-23T13:05:00Z"),
] });
const ops = view("ops", { places: 5, userDollarLimit: "5", limits: [limit("day", "dollars", "person", 5, "2026-12-24T00:00:00Z")] });

async function list(page: Page, budgets: object[]) {
  await page.route("**/api/budgets", (route) => route.request().method() === "GET"
    ? route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(budgets) }) : route.fallback());
}

test("each limit has its used part, percent and reset time in UTC and in the reader's time", async ({ page }) => {
  await setup(page);
  await list(page, [eng, ops]);
  await page.goto("/budgets");
  const card = page.getByTestId("budget-eng");
  const lines = card.getByTestId("limit");
  await expect(lines).toHaveCount(4);
  await expect(lines.nth(0)).toContainText("Whole group, dollars this month");
  await expect(lines.nth(0)).toContainText("42%");
  await expect(lines.nth(0)).toContainText("$2100.00 of $5000 (estimated)");
  await expect(lines.nth(0)).toContainText("Resets 2027-01-01 00:00 UTC (Jan 1, 09:00 your time).");
  await expect(lines.nth(0)).toContainText("Counted since 2026-12-23 09:14 UTC.");
  await expect(lines.nth(1)).toContainText("Each person, dollars this week: $50");
  await expect(lines.nth(1)).toContainText("user09@example.com82%$41.00 of $50 (estimated)");
  await expect(lines.nth(1)).not.toContainText("Counted since");
  // Five people are shown; the others open on request, and a tiny amount is not shown as $0.00.
  await expect(lines.nth(1).getByText("user04@example.com")).toBeHidden();
  await lines.nth(1).getByText("2 more people").click();
  await expect(lines.nth(1).getByText("$0.00003 of $50 (estimated)")).toBeVisible();
  await expect(lines.nth(2)).toContainText("Whole group, requests today");
  await expect(lines.nth(2)).toContainText("24%120 of 500 requests");
  await expect(lines.nth(3)).toContainText("Each person, requests this minute: 10");
  await expect(lines.nth(3)).toContainText("Nobody has used it in this window.");
});

test("without the counter store the limits and reset times stay", async ({ page }) => {
  await setup(page);
  await list(page, [view("eng", { countsMissing: true, places: 1, limits: [limit("week", "dollars", "group", 9, "2026-12-28T00:00:00Z")] })]);
  await page.goto("/budgets");
  const card = page.getByTestId("budget-eng");
  await expect(card).toContainText("Use is unavailable (the counter store is not reachable).");
  await expect(card.getByTestId("limit")).toContainText("Limit $9");
  await expect(card.getByTestId("limit")).toContainText("Resets 2026-12-28 00:00 UTC");
  await expect(card.getByRole("meter")).toHaveCount(0);
});

test("two limits with one key show not known, and a marked person limit keeps its list", async ({ page }) => {
  await setup(page);
  const shared = limit("day", "requests", "person", 10, "2026-12-24T00:00:00Z",
    { used: null, percent: null, unknown: true, users: [user(1, 4, 40), user(2, 9, 90)] });
  const group = limit("day", "requests", "group", 100, "2026-12-24T00:00:00Z", { used: null, percent: null, unknown: true });
  await list(page, [view("eng", { places: 1, limits: [shared] }), view("eng_user_viewer@example.com", { places: 1, limits: [group] })]);
  await page.goto("/budgets");
  const eng = page.getByTestId("budget-eng");
  const other = page.getByTestId("budget-eng_user_viewer@example.com");
  await expect(eng.getByTestId("limit")).toContainText("user01@example.com");
  await expect(eng.getByTestId("limit")).toContainText("4 of 10 requests");
  await expect(eng.getByTestId("limit")).toContainText("user02@example.com");
  await expect(eng.getByTestId("limit")).toContainText("9 of 10 requests");
  await expect(eng.getByTestId("limit")).toContainText("The use of somebody is not known.");
  await expect(eng.getByRole("meter")).toHaveCount(2);
  await expect(eng.getByText("Nobody has used it in this window.")).toHaveCount(0);
  await expect(other.getByTestId("limit")).toContainText("Limit 100 requests, use not known");
  await expect(other.getByText("Nobody has used it in this window.")).toHaveCount(0);
});

test("a cap is shown with its own decimals", async ({ page }) => {
  await setup(page);
  const week = "2026-12-28T00:00:00Z";
  await list(page, [view("eng", { places: 2, limits: [
    limit("week", "dollars", "group", 1.23456, week, { used: 1, percent: 81 }), limit("week", "dollars", "person", 1.5, week)] })]);
  await page.goto("/budgets");
  const lines = page.getByTestId("budget-eng").getByTestId("limit");
  await expect(lines.nth(0)).toContainText("$1.00 of $1.23456 (estimated)");
  await expect(lines.nth(1)).toContainText("Each person, dollars this week: $1.50");
});

test("a long group name fits a 390 px screen", async ({ page }) => {
  await setup(page);
  const group = "platform_engineering_europe_middle_east_and_africa_inference_team";
  await list(page, [view(group, { places: 1 })]);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/budgets");
  const card = page.getByTestId(`budget-${group}`);
  const fits = () => page.evaluate(() => [...document.querySelectorAll("html, main, section")].every((e) => e.scrollWidth <= e.clientWidth));
  await expect(card.getByRole("button", { name: "Delete" })).toBeInViewport({ ratio: 1 });
  expect(await fits()).toBe(true);
  await card.getByRole("button", { name: "Delete" }).click();
  await expect(card.getByRole("button", { name: "Keep it" })).toBeInViewport({ ratio: 1 });
  expect(await fits()).toBe(true);
});

test("removing one of two Budgets of a group says which one takes over", async ({ page }) => {
  await setup(page);
  await list(page, [view("eng"), view("eng-2", { group: "eng" }), view("ops")]);
  await page.goto("/budgets");
  const cards = page.getByTestId("budget-eng");
  await cards.first().getByRole("button", { name: "Delete" }).click();
  await expect(cards.first().getByRole("alert")).toContainText("Remove the budget for eng? The budget eng-2 then takes over.");
  await page.getByTestId("budget-ops").getByRole("button", { name: "Delete" }).click();
  await expect(page.getByTestId("budget-ops").getByRole("alert")).toContainText("Remove the budget for ops? The group will have no limit.");
});

test("the form counts the 16 places while the admin types, and sends the week and month fields", async ({ page }) => {
  await setup(page);
  await list(page, [eng, ops, view("ml", { places: 5 }), view("dup", { places: 0, limits: ops.limits })]);
  const sent: Record<string, unknown>[] = [];
  await page.route("**/api/budgets", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    sent.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ name: "web" }) });
  });
  await page.goto("/budgets");
  await page.getByRole("button", { name: "New budget" }).click();
  const form = page.getByRole("form", { name: "New budget" });
  const places = form.getByTestId("places");
  await expect(places).toHaveText("This Budget uses 0 limits. Other Budgets use 14 of 16. 2 are left.");
  await form.getByLabel("Group (as your identity provider names it)").fill("web");
  await form.getByLabel("Group dollars per week").fill("100");
  await expect(places).toHaveText("This Budget uses 1 limit. Other Budgets use 14 of 16. 1 is left.");
  await form.getByLabel("Per person dollars per week").fill("10");
  await expect(places).toHaveText("This Budget uses 2 limits. Other Budgets use 14 of 16. None are left.");
  await form.getByLabel("Group dollars per month").fill("400");
  await expect(places).toHaveText("The gateway takes 16 limits in all. This change needs 17. Remove 1 limit first.");
  await form.getByLabel("Group dollars per month").fill("");
  await form.getByLabel("Per person dollars per month").fill(" 40 ");
  await form.getByLabel("Group dollars per week").fill("");
  await form.getByRole("button", { name: "Add budget" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ group: "web", groupDollarsPerWeek: "", userDollarsPerWeek: "10", groupDollarsPerMonth: "", userDollarsPerMonth: "40" });
});

test("a change that does not raise the number is not refused above 16, and the form keeps the saved week and month values", async ({ page }) => {
  await setup(page);
  await list(page, [eng, view("big", { places: 14 })]);
  await page.goto("/budgets");
  await page.getByTestId("budget-eng").getByRole("button", { name: "Edit" }).click();
  const form = page.getByRole("form", { name: "Change budget for eng" });
  await expect(form.getByLabel("Group dollars per month")).toHaveValue("5000");
  await expect(form.getByLabel("Per person dollars per week")).toHaveValue("50");
  await expect(form.getByTestId("places")).toHaveText("This Budget uses 4 limits. Other Budgets use 14 of 16. None are left.");
  await form.getByLabel("Group dollars per day").fill("7");
  await expect(form.getByTestId("places")).toHaveText("The gateway takes 16 limits in all. This change needs 19. Remove 3 limits first.");
});

test("GitOps mode shows the refusal and opens no pull request", async ({ page }) => {
  await setup(page, { gitops: true });
  await list(page, [ops]);
  const refusal = "The gateway takes 16 limits in all. This change needs 17. Remove 1 limit first.";
  let refuse = true;
  await page.route("**/api/budgets", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    return refuse
      ? route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: refusal }) })
      : route.fulfill({ status: 202, contentType: "application/json", body: JSON.stringify({ pullRequest: { number: 7, url: "https://github.com/acme/platform/pull/7", title: "Add budget web", branch: "ambit/web" } }) });
  });
  await page.goto("/budgets");
  await page.getByRole("button", { name: "New budget" }).click();
  const form = page.getByRole("form", { name: "New budget" });
  await form.getByLabel("Group (as your identity provider names it)").fill("web");
  await form.getByLabel("Group dollars per month").fill("400");
  await form.getByRole("button", { name: "Add budget" }).click();
  await expect(form.getByRole("alert")).toHaveText(refusal);
  refuse = false;
  await form.getByRole("button", { name: "Add budget" }).click();
  await expect(page.getByText("Pull request #7 opened")).toBeVisible();
});

for (const [size, viewport] of [["wide", { width: 1280, height: 900 }], ["390", { width: 390, height: 844 }]] as const) {
  for (const scheme of ["light", "dark"] as const) {
    test(`the page and the form pass axe without sideways scroll, ${size} ${scheme}`, async ({ page }) => {
      await page.setViewportSize(viewport);
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await setup(page);
      await list(page, [eng, ops]);
      await page.goto("/budgets");
      await expect(page.getByTestId("budget-eng")).toBeVisible();
      const fits = () => page.evaluate(() => [...document.querySelectorAll("html, main, section")].every((e) => e.scrollWidth <= e.clientWidth));
      expect(await fits()).toBe(true);
      const shots = process.env.AMBIT_SCREENSHOTS_DIR;
      if (shots) await page.screenshot({ path: `${shots}/budgets-page-${size}-${scheme}.png`, fullPage: true });
      expect((await new AxeBuilder({ page }).include("main").analyze()).violations).toEqual([]);
      await page.getByTestId("budget-eng").getByRole("button", { name: "Edit" }).click();
      await expect(page.getByTestId("places")).toBeVisible();
      expect(await fits()).toBe(true);
      if (shots) await page.screenshot({ path: `${shots}/budgets-form-${size}-${scheme}.png`, fullPage: true });
      expect((await new AxeBuilder({ page }).include("main").analyze()).violations).toEqual([]);
    });
  }
}
