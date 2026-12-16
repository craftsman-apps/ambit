import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { signInIfLive } from "./detail-mock";
import { mockSessions } from "./sessions-mock";

// Most refused (#932): a server, tool or model name that looks like a key is never put in an address. A row whose
// server or tool name looks like a key gets no Add a rule link; a normal row keeps the link to the new-rule form with
// the server and the one tool. Every /api call is mocked; run only by file path against the local Vite server:
//   npx playwright test e2e/most-refused-key-name.spec.ts
// AMBIT_SCREENSHOTS_DIR writes the 1280 px and 390 px screenshots in light and dark.
test.beforeEach(async ({ page }) => { await signInIfLive(page); });
test.use({ colorScheme: "light" });

const KEY = "ambit_abcdefghijklmnopqrstuvwxyz";
const mrCard = (page: Page) => page.getByTestId("most-refused");
const mrRow = (page: Page) => mrCard(page).getByTestId("most-refused-row");

// Ambit knows both servers, and lists the key-shaped tool on wiki2, so Add a rule would be offered for both key-shaped rows if the
// names were not checked.
const KNOWN = {
  servers: [
    { name: "linear", displayName: "Linear", tools: [{ name: "create_issue" }, { name: "get_issue" }], rules: [], changedTools: [] },
    { name: "wiki2", displayName: "Wiki", tools: [{ name: KEY }], rules: [], changedTools: [] },
    { name: KEY, displayName: "Key-shaped server", tools: [{ name: "create_issue" }], rules: [], changedTools: [] },
  ],
  models: [],
};
const row = (server: string, tool: string) => ({ target: "tool", server, tool, model: "", reason: "no-rule", refused: 2, people: 1, sessions: 1,
  address: `/sessions?from=2026-12-07&to=2026-12-09&outcome=refused&reason=no-rule&server=${encodeURIComponent(server)}&tool=${encodeURIComponent(tool)}` });
const rows = [row("linear", "create_issue"), row("wiki2", KEY), row(KEY, "create_issue")];

async function open(page: Page, size = { width: 1280, height: 1000 }) {
  await page.setViewportSize(size);
  await mockSessions(page, KNOWN);
  await page.route(/\/api\/sessions\/most-refused/, (route) => route.fulfill({ status: 200, contentType: "application/json",
    body: JSON.stringify({ from: "2026-12-07T00:00:00Z", to: "2026-12-09T00:00:00Z", days: 2, since: "2026-11-10T00:00:00Z", filling: false, top: 10, refused: 6, rows }) }));
  await page.goto("/sessions");
  await expect(mrRow(page)).toHaveCount(3);
}

async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png`, fullPage: true });
}

test("a key-shaped server or tool name gets no Add a rule link; a normal row keeps the link to the form", async ({ page }) => {
  await open(page);
  const keyTool = mrRow(page).filter({ hasText: `wiki2 · ${KEY}` });
  const keyServer = mrRow(page).filter({ hasText: `${KEY} · create_issue` });
  const normal = mrRow(page).filter({ hasText: "linear · create_issue" });
  await expect(keyTool).toContainText("(not linked: the name looks like a key)");
  await expect(keyServer).toContainText("(not linked: the name looks like a key)");
  await expect(keyTool.getByRole("link", { name: "Add a rule" })).toHaveCount(0);
  await expect(keyServer.getByRole("link", { name: "Add a rule" })).toHaveCount(0);
  await expect(keyTool.getByRole("link")).toHaveCount(0);
  await expect(keyServer.getByRole("link")).toHaveCount(0);
  // No link on the card carries a key-shaped name.
  const hrefs = await mrCard(page).locator("a").evaluateAll((as) => as.map((a) => a.getAttribute("href") ?? ""));
  expect(hrefs.filter((h) => /ambit_[0-9A-Za-z]{10,}/.test(decodeURIComponent(h)))).toEqual([]);
  // The normal row still offers Add a rule, with the server and exactly that tool in the address.
  const add = normal.getByRole("link", { name: "Add a rule" });
  await expect(add).toBeVisible();
  await expect(add).toHaveAttribute("href", "/access-rules/new?server=linear&tool=create_issue");
  await add.click();
  await expect(page).toHaveURL(/\/access-rules\/new\?server=linear&tool=create_issue$/);
  await expect(page.locator("#server-linear")).toBeChecked();
  await expect(page.locator("#tool-linear-create_issue")).toBeChecked();
  await expect(page.locator("#tool-linear-get_issue")).not.toBeChecked();
});

test("the card is accessible and does not scroll sideways at phone width", async ({ page }) => {
  await open(page, { width: 390, height: 844 });
  await expect(mrRow(page).first()).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("screenshots at 1280 px and 390 px, light and dark", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await open(page, { width: 1280, height: 1000 });
  await snap(page, "most-refused-key-name-1280-light");
  await page.emulateMedia({ colorScheme: "dark" });
  await snap(page, "most-refused-key-name-1280-dark");
  await page.emulateMedia({ colorScheme: "light" });
  await page.setViewportSize({ width: 390, height: 844 });
  await snap(page, "most-refused-key-name-390-light");
  await page.emulateMedia({ colorScheme: "dark" });
  await snap(page, "most-refused-key-name-390-dark");
});
