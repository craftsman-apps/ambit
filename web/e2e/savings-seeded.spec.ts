import { expect, test } from "@playwright/test";
import { goTo } from "./nav";

// The Savings and Usage pages on records that look like real use (test/savings-seed/seed.sh: most people in one
// group, one in ten in two). Skipped unless SAVINGS_SEEDED=1. With SCREENSHOT_DIR it saves a screenshot of each page.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
const dir = process.env.SCREENSHOT_DIR;
test.use({ viewport: { width: 1280, height: 900 }, colorScheme: "light" });

test("Savings and Usage on seeded records", async ({ page }) => {
  test.skip(process.env.SAVINGS_SEEDED !== "1" || !password, "set SAVINGS_SEEDED=1 and AMBIT_ADMIN_PASSWORD");
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");

  await goTo(page, "Savings");
  await expect(page.getByRole("heading", { name: "Savings", level: 1 })).toBeVisible();
  const days = page.getByRole("table", { name: "Dollars saved per day" }).locator("tbody tr td:first-child");
  await expect(days.first()).toBeVisible();
  const oldest = (await days.allInnerTexts()).sort()[0];
  // "Counted since" is the oldest day the summaries hold, the first day of the chart: never a date inside it.
  await expect(page.getByText(`counted since ${oldest}`)).toBeVisible();
  // Every group is a part of the total; the shares of all groups add up to more than 100% (people in two groups).
  const shares = (await page.getByRole("table", { name: "Savings by group" }).locator("tbody tr td:last-child").allInnerTexts()).map((t) => parseInt(t));
  expect(shares.length).toBeGreaterThanOrEqual(3);
  for (const s of shares) expect(s).toBeLessThanOrEqual(100);
  expect(shares.reduce((a, b) => a + b, 0)).toBeGreaterThan(100);
  if (dir) await page.screenshot({ path: `${dir}/savings-after.png`, fullPage: true });

  await goTo(page, "Usage");
  await expect(page.getByRole("heading", { name: "Usage", level: 1 })).toBeVisible();
  // The seeded records reach the usage summary through its view: the Group tab lists the groups. If the summary table does
  // not exist yet, the page shows the old answer (requests per group and day) with a note.
  await expect(page.getByTestId("tiles").or(page.getByTestId("usage-fallback"))).toBeVisible();
  const groups = new Set(["eng", "support", "ml-research"]);
  if (await page.getByTestId("tiles").isVisible()) {
    await page.getByRole("tab", { name: "Group", exact: true }).click();
    await expect(page.getByTestId("table-group")).toBeVisible();
    const names = new Set(await page.getByTestId("row-group").evaluateAll((rows) => rows.map((r) => r.getAttribute("data-name"))));
    for (const g of groups) expect(names.has(g)).toBe(true);
  } else {
    expect(new Set(await page.getByTestId("usage-fallback").locator("tbody tr td:nth-child(2)").allInnerTexts())).toEqual(groups);
  }
  if (dir) await page.screenshot({ path: `${dir}/usage-after.png`, fullPage: true });
});
