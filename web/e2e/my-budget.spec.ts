import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page, type Route } from "@playwright/test";

// The "Your budget" card on the Overview (GET /api/me/budget): a person's own limits, group states without amounts, the
// agents sentence, loading, empty, error with Retry, unknown use, 390 px, light and dark, axe. Every /api call is mocked.
// Run by explicit file path: `npx playwright test e2e/my-budget.spec.ts` (AMBIT_SCREENSHOTS_DIR writes the screens).

const WIDE = { width: 1280, height: 900 };
const PHONE = { width: 390, height: 844 };
test.use({ viewport: WIDE, colorScheme: "light", timezoneId: "Asia/Seoul" });

const AGENTS_SENTENCE = "Calls of your agents that act for you count as your own use; an agent that acts as itself counts as its service account, not as you.";

const near = {
  budgets: [{
    group: "eng", enforced: true, limits: [
      { per: "group", window: "month", kind: "dollars", state: "available", resetsAt: "2027-01-01T00:00:00Z", countedSince: "2026-12-23T09:14:00Z" },
      { per: "person", window: "week", kind: "dollars", limit: 50, used: 41, percent: 82, resetsAt: "2026-12-28T00:00:00Z" },
      { per: "group", window: "day", kind: "requests", state: "almost used", resetsAt: "2026-12-24T00:00:00Z" },
      { per: "person", window: "minute", kind: "requests", limit: 10, used: 4, percent: 40, resetsAt: "2026-12-23T13:05:00Z" },
    ],
  }],
  countsMissing: false,
};

const reached = {
  budgets: [
    { group: "eng", enforced: true, limits: [
      { per: "group", window: "day", kind: "requests", state: "reached", resetsAt: "2026-12-24T00:00:00Z" },
      { per: "person", window: "day", kind: "dollars", limit: 5, used: 7.5, percent: 150, resetsAt: "2026-12-24T00:00:00Z" },
    ] },
    { group: "ops", enforced: false, limits: [
      { per: "group", window: "week", kind: "dollars", state: "available", resetsAt: "2026-12-28T00:00:00Z" },
    ] },
  ],
  countsMissing: false,
};

const unknown = {
  budgets: [{ group: "eng", enforced: true, limits: [
    { per: "group", window: "day", kind: "requests", resetsAt: "2026-12-24T00:00:00Z" },
    { per: "person", window: "week", kind: "dollars", limit: 50, resetsAt: "2026-12-28T00:00:00Z" },
  ] }],
  countsMissing: true,
};

async function mock(page: Page, budget: object, o: { status?: number; delayMs?: number; failFirst?: boolean } = {}) {
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  let budgetCalls = 0;
  await page.route("**/api/**", async (route) => {
    const p = new URL(route.request().url()).pathname;
    if (p === "/api/me/budget") {
      budgetCalls++;
      if (o.delayMs) await new Promise((r) => setTimeout(r, o.delayMs));
      // 400: the page does not retry an answer it cannot use by itself, so the Retry button is the one that calls again.
      if (o.failFirst && budgetCalls === 1) return json(route, { error: "the counter store could not be read" }, 400);
      return o.status && o.status !== 200 ? json(route, budget, o.status) : json(route, budget);
    }
    switch (p) {
      case "/api/me": return json(route, { email: "user01@example.com", name: "user01", role: "viewer", groups: ["eng"], bootstrap: false });
      case "/api/config": return json(route, { mode: "direct", accessMode: "enforce", version: "0.11.0" });
      case "/api/models": return json(route, []);
      case "/api/servers": return json(route, []);
      case "/api/access-rules": return json(route, []);
      case "/api/server-requests": return json(route, []);
      case "/api/connections": return json(route, []);
      case "/api/me/access": return json(route, { groups: ["eng"], models: ["gpt"], servers: [] });
      case "/api/agents": return json(route, { agents: [], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } });
      case "/api/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: [], urls: { llm: "", mcp: "" } });
      case "/api/people/held": return json(route, { held: [] });
      default: return json(route, p.startsWith("/api/") ? [] : {});
    }
  });
  return { budgetCalls: () => budgetCalls };
}

async function open(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
  await expect(page.getByTestId("my-access")).toBeVisible();
}

test("loading shows the card skeleton, then the person's own limits", async ({ page }) => {
  await mock(page, near, { delayMs: 700 });
  await open(page);
  const card = page.getByTestId("my-budget");
  await expect(card).toBeVisible();
  await expect(card.getByRole("status", { name: "Loading" })).toBeVisible();
  await expect(card.getByTestId("my-budget-eng")).toBeVisible();
  await expect(card).toContainText(AGENTS_SENTENCE);
  await expect(card.getByTestId("my-limit")).toHaveCount(4);
});

test("limits off (empty answer): one line, with the agents sentence, and no error", async ({ page }) => {
  // limits.enabled=false: GET /api/me/budget answers an empty list, not 404, so the card says that no Budget applies.
  await mock(page, { budgets: [], countsMissing: false });
  await open(page);
  const card = page.getByTestId("my-budget");
  await expect(card).toContainText("No budget applies to you.");
  await expect(card).toContainText(AGENTS_SENTENCE);
  await expect(card.getByTestId("my-limit")).toHaveCount(0);
  await expect(card.getByRole("alert")).toHaveCount(0);
  await expect(card.getByRole("button", { name: "Retry" })).toHaveCount(0);
});

test("an error shows the reason, and Retry works with the keyboard", async ({ page }) => {
  const m = await mock(page, near, { failFirst: true });
  await open(page);
  const card = page.getByTestId("my-budget");
  await expect(card.getByRole("alert")).toContainText("the counter store could not be read");
  const retry = card.getByRole("button", { name: "Retry" });
  await expect(retry).toBeVisible();
  await retry.focus();
  await page.keyboard.press("Enter");
  await expect(card.getByTestId("my-budget-eng")).toBeVisible();
  expect(m.budgetCalls()).toBe(2);
});

test("near the limit: a person bar, an estimated amount and a group state with no amount", async ({ page }) => {
  await mock(page, near);
  await open(page);
  const card = page.getByTestId("my-budget");
  const rows = card.getByTestId("my-limit");
  await expect(rows).toHaveCount(4);
  // The same Counted since sentence as on the Budgets page, for a store that was emptied inside the window.
  await expect(rows.nth(0)).toContainText("Counted since 2026-12-23 09:14 UTC.");
  const week = rows.nth(1);
  await expect(week).toContainText("Your dollars this week");
  await expect(week).toContainText("82%");
  await expect(week).toContainText("$41.00 of $50 (estimated)");
  await expect(week.getByRole("meter", { name: "82% used" })).toBeVisible();
  await expect(week).toContainText("Resets 2026-12-28 00:00 UTC (Dec 28, 09:00 your time).");
  const dayGroup = rows.nth(2);
  await expect(dayGroup).toContainText("Whole group, requests today");
  await expect(dayGroup).toContainText("Almost used");
  await expect(dayGroup).not.toContainText("%");
  await expect(dayGroup).not.toContainText("of");
  await expect(dayGroup.getByRole("meter")).toHaveCount(0);
  await expect(rows.nth(3)).toContainText("4 of 10 requests");
});

test("reached and not enforced", async ({ page }) => {
  await mock(page, reached);
  await open(page);
  const card = page.getByTestId("my-budget");
  const eng = card.getByTestId("my-budget-eng");
  await expect(eng.getByTestId("my-limit").nth(0)).toContainText("Reached");
  await expect(eng.getByTestId("my-limit").nth(1)).toContainText("$7.50 of $5 (estimated)");
  await expect(eng.getByTestId("my-limit").nth(1)).toContainText("150%");
  const ops = card.getByTestId("my-budget-ops");
  await expect(ops).toContainText("Not enforced");
  await expect(ops.getByTestId("my-limit")).toHaveCount(0);
});

test("unknown use says so and shows no zero", async ({ page }) => {
  await mock(page, unknown);
  await open(page);
  const card = page.getByTestId("my-budget");
  await expect(card.getByTestId("my-budget-missing")).toContainText("Use is not known now: the counter store did not answer.");
  await expect(card.getByTestId("my-limit-unknown")).toHaveCount(2);
  await expect(card.getByTestId("my-limit-unknown").nth(1)).toContainText("Use not known (limit $50, estimated)");
  await expect(card.getByRole("meter")).toHaveCount(0);
  await expect(card).not.toContainText("0%");
  await expect(card).not.toContainText("Available");
});

for (const [size, viewport] of [["wide", WIDE], ["390", PHONE]] as const) {
  for (const scheme of ["light", "dark"] as const) {
    test(`the card fits without sideways scroll and passes axe, ${size} ${scheme}`, async ({ page }) => {
      await page.setViewportSize(viewport);
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await mock(page, near);
      await open(page);
      const card = page.getByTestId("my-budget");
      await expect(card.getByTestId("my-budget-eng")).toBeVisible();
      const fits = () => page.evaluate(() => [...document.querySelectorAll("html, main, section")].every((e) => e.scrollWidth <= e.clientWidth));
      expect(await fits()).toBe(true);
      const shots = process.env.AMBIT_SCREENSHOTS_DIR;
      if (shots) await page.screenshot({ path: `${shots}/my-budget-${size}-${scheme}.png`, fullPage: true });
      expect((await new AxeBuilder({ page }).include("main").analyze()).violations).toEqual([]);
    });
  }
}
