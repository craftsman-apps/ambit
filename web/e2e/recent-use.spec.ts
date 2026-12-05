import { expect, test, type Page, type Route } from "@playwright/test";
import { setup, signInIfLive, panel, row, snap } from "./detail-mock";

// "Recent use" on the model page and the MCP server page (#480, item 4): the last 7 days from the usage summary, an "Open in Audit"
// link with the same filter and days, and the sentence for a console with no audit trail. Every API answer is a mock: run it
// against `npx vite --port <free port>` with AMBIT_URL=http://localhost:<port> (by file path only).
test.use({ viewport: { width: 1280, height: 900 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

const totals = (o: Record<string, unknown> = {}) => ({ requests: 1200, refused: 3, failed: 1, wouldRefuse: 0, inputTokens: 50000, outputTokens: 20000, cachedInputTokens: 0, durationMs: 0, unpricedTokens: 0, cost: 0.5, ...o });
const summary = (o: Record<string, unknown> = {}) => ({ summary: true, from: "2026-11-28T00:00:00Z", to: "2026-12-05T00:00:00Z", days: 7, countedSince: "2026-11-01", filters: "x", totals: totals(), daily: [], models: [], unpricedModels: [], ...o });
const tool = (name: string, requests: number, refused = 0, failed = 0) => ({ name, server: "github", requests, refused, failed, wouldRefuse: 0, inputTokens: 0, outputTokens: 0, cachedInputTokens: 0, durationMs: 0, unpricedTokens: 0 });

type Opts = { trail?: boolean; sum?: unknown; summaryStatus?: number; tools?: unknown[]; seen?: string[] };
async function usage(page: Page, o: Opts = {}) {
  const json = (r: Route, body: unknown, status = 200) => r.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/admin/keys*", (r) => json(r, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: o.trail ?? true }, keys: [] }));
  await page.route("**/api/usage/**", (r) => {
    const u = new URL(r.request().url());
    o.seen?.push(u.pathname + u.search);
    if (o.summaryStatus) return json(r, { error: "the audit store (ClickHouse) did not answer" }, o.summaryStatus);
    if (u.pathname.endsWith("/breakdown")) return json(r, { by: "tool", rows: o.tools ?? [] });
    return json(r, o.sum ?? summary());
  });
  // Audit, for the link: the same filter gives the same total.
  await page.route("**/api/audit?*", (r) => json(r, { calls: [], total: 1200, limit: 100, offset: 0, limited: true }));
}

test("model: calls, tokens and cost for 7 days, and a link to Audit with the same filter and the same days", async ({ page }) => {
  const seen: string[] = [];
  await setup(page);
  await usage(page, { seen });
  await page.goto("/models/z-ai-glm-5-3");
  const s = page.getByTestId("section-recent");
  await expect(s).toContainText("1,200 (3 refused, 1 failed)");
  await expect(s).toContainText("50,000 in / 20,000 out");
  await expect(s).toContainText("$0.50");
  expect(seen).toEqual(["/api/usage/summary?period=7d&model=z-ai%2Fglm-5.3"]); // the name clients send, as Audit's rows show it
  const link = s.getByRole("link", { name: "Open in Audit" });
  await expect(link).toHaveAttribute("href", /\/audit\?.*model=z-ai%2Fglm-5\.3/);
  await expect(link).toHaveAttribute("href", /from=2026-11-28.*to=2026-12-04|to=2026-12-04.*from=2026-11-28/);
  await s.scrollIntoViewIfNeeded();
  await snap(page, "console-model-recent-use");
  // Recent use equals Audit for the same filter: the link opens a search with the same filter, and its total is the same number
  const audit: URLSearchParams[] = [];
  await page.route("**/api/audit?*", (r) => { audit.push(new URL(r.request().url()).searchParams); return r.fulfill({ contentType: "application/json", body: JSON.stringify({ calls: [], total: 1200, limit: 100, offset: 0, limited: true }) }); });
  await link.click();
  await expect(page.getByTestId("audit-count")).toContainText("1,200 calls");
  expect([audit.at(-1)!.get("model"), audit.at(-1)!.get("from"), audit.at(-1)!.get("to")]).toEqual(["z-ai/glm-5.3", "2026-11-28", "2026-12-05"]);
});

test("model: no calls, and a model with no price says its cost is not known", async ({ page }) => {
  await setup(page);
  await usage(page, { sum: summary({ totals: totals({ requests: 0, refused: 0, failed: 0, inputTokens: 0, outputTokens: 0, cost: undefined }) }) });
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent")).toContainText("No calls");
  await page.unroute("**/api/usage/**");
  await page.route("**/api/usage/**", (r) => r.fulfill({ contentType: "application/json", body: JSON.stringify(summary({ totals: totals({ cost: undefined, unpricedTokens: 70000 }) })) }));
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent")).toContainText("Not known: the model has no price (70,000 tokens)");
});

test("server: calls per tool, a tool row opens Audit for the server and the tool, a call with no tool name is told", async ({ page }) => {
  const seen: string[] = [];
  await setup(page);
  await usage(page, { seen, sum: summary({ totals: totals({ requests: 10, refused: 2, failed: 1 }) }), tools: [tool("create_issue", 5, 1), tool("list_issues", 3)] });
  await page.goto("/servers/github");
  const table = page.getByTestId("tool-use");
  await expect(table.getByRole("row", { name: /create_issue/ })).toContainText("5");
  await expect(table.getByRole("row", { name: /No tool name/ })).toContainText("2"); // 10 calls in all, 8 with a tool name
  await expect(page.getByTestId("section-recent")).toContainText("10 (2 refused, 1 failed)");
  expect(seen.sort()).toEqual(["/api/usage/breakdown?by=tool&top=20&period=7d&server=github", "/api/usage/summary?period=7d&server=github", "/api/usage/summary?period=7d&server=github"]); // the summary before and after the rows
  await expect(table.getByRole("link", { name: "create_issue" })).toHaveAttribute("href", /\/audit\?.*server=github.*tool=create_issue|tool=create_issue.*server=github/);
  await expect(page.getByTestId("section-recent").getByRole("link", { name: "Open in Audit" })).toHaveAttribute("href", /server=github/);
});

test("server: a call that comes in between the reads does not make the tools add up to a wrong total", async ({ page }) => {
  const seen: string[] = [];
  let sums = 0;
  await setup(page);
  await usage(page, { trail: true });
  await page.unroute("**/api/usage/**");
  await page.route("**/api/usage/**", (r) => {
    const u = new URL(r.request().url());
    seen.push(u.pathname);
    const json = (body: unknown) => r.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
    if (u.pathname.endsWith("/summary")) { sums++; return json(summary({ totals: totals({ requests: sums === 1 ? 8 : 9, refused: 0, failed: 0 }) })); } // the 9th call comes in after the first read
    return json({ by: "tool", rows: [tool("create_issue", 5), tool("list_issues", 4)] });
  });
  await page.goto("/servers/github");
  const table = page.getByTestId("tool-use");
  await expect(page.getByTestId("section-recent")).toContainText("Calls9");
  await expect(table.getByRole("row", { name: /create_issue/ })).toContainText("5");
  await expect(table.getByRole("row", { name: /No tool name/ })).toHaveCount(0);
  expect(seen).toEqual(["/api/usage/summary", "/api/usage/breakdown", "/api/usage/summary", "/api/usage/breakdown", "/api/usage/summary"]); // the second summary differed: rows and summary read again
});

test("a page left open past midnight UTC asks again, so 'today included' is true", async ({ page }) => {
  const seen: string[] = [];
  await page.clock.install({ time: new Date("2026-12-05T23:59:40Z") });
  await setup(page);
  await usage(page, { seen });
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent")).toContainText("1,200");
  const before = seen.filter((u) => u.startsWith("/api/usage/summary")).length;
  expect(before).toBe(1);
  await page.clock.fastForward(30_000); // 00:00:10 UTC on the next day
  await expect.poll(() => seen.filter((u) => u.startsWith("/api/usage/summary")).length).toBe(2);
});

test("no audit trail: the section says so and asks nothing", async ({ page }) => {
  const seen: string[] = [];
  await setup(page);
  await usage(page, { trail: false, seen });
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent")).toContainText("Not known: the console has no audit trail.");
  await page.goto("/servers/github");
  await expect(page.getByTestId("section-recent")).toContainText("Not known: the console has no audit trail.");
  expect(seen).toEqual([]);
});

test("the usage summary table is not there yet, and a failed read has Retry", async ({ page }) => {
  await setup(page);
  await usage(page, { sum: { summary: false, note: "x", usage: [] } });
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent")).toContainText("Not known: the usage summary is not ready yet.");
  // Before the table exists a filtered request is a 503 with the API's own sentence (issue 554): the section does not show it.
  await page.unroute("**/api/usage/**");
  await page.route("**/api/usage/**", (r) => r.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "The usage summary table does not exist yet (the console creates it after the collector has created otel_logs)." }) }));
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent")).toContainText("Not known: the usage summary is not ready yet.");
  await expect(page.getByTestId("section-recent")).not.toContainText("otel_logs");
  await expect(page.getByTestId("section-recent").getByRole("alert")).toHaveCount(0);
  await page.unroute("**/api/usage/**");
  await page.route("**/api/usage/**", (r) => r.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "upstream connect error" }) })); // not the missing table
  await page.goto("/models/z-ai-glm-5-3");
  await expect(page.getByTestId("section-recent").getByRole("alert")).toContainText("upstream connect error");
  await expect(page.getByTestId("section-recent").getByRole("button", { name: "Retry" })).toBeVisible();
  let fail = true;
  await page.route("**/api/usage/**", (r) => fail ? r.fulfill({ status: 502, contentType: "application/json", body: JSON.stringify({ error: "the audit store did not answer" }) })
    : r.fulfill({ contentType: "application/json", body: JSON.stringify(summary()) }));
  await page.goto("/models/z-ai-glm-5-3");
  const s = page.getByTestId("section-recent");
  await expect(s.getByRole("alert")).toContainText("the audit store did not answer");
  fail = false;
  await s.getByRole("button", { name: "Retry" }).click();
  await expect(s).toContainText("1,200");
});

test("a person who is not an admin is told, and nothing is asked", async ({ page }) => {
  const seen: string[] = [];
  await setup(page, { role: "viewer" });
  await usage(page, { seen });
  await page.goto("/models/gpt");
  await expect(page.getByTestId("section-recent")).toContainText("Only admins can see recent use.");
  expect(seen).toEqual([]);
});

test("the quick look does not ask for recent use, and a refresh of the list does not ask again", async ({ page }) => {
  const seen: string[] = [];
  const lists: string[] = [];
  await setup(page);
  await usage(page, { seen });
  await page.route("**/api/servers", (r) => { lists.push("servers"); return r.fallback(); });
  await page.goto("/servers");
  await row(page, "github").locator("td").first().click();
  await expect(panel(page)).toContainText("github");
  expect(seen).toEqual([]); // sections 1 to 4 only
  await page.goto("/servers/github");
  await expect(page.getByTestId("section-recent")).toContainText("1,200");
  const asked = seen.length, listed = lists.length;
  await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange"))); // the list refreshes when the tab is shown again
  await expect.poll(() => lists.length).toBeGreaterThan(listed);
  await page.waitForTimeout(500); // a refresh that was going to happen has started by now
  expect(seen.length).toBe(asked);
});

test("phone width: the section fits", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await setup(page);
  await usage(page, { sum: summary({ totals: totals({ requests: 10 }) }), tools: [tool("a_tool_with_a_rather_long_name_for_a_phone", 7)] });
  await page.goto("/servers/github");
  await expect(page.getByTestId("tool-use")).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
});
