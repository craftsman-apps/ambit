import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page, type Route } from "@playwright/test";
import { signInIfLive } from "./detail-mock";

const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";

// The Usage page (issue #494, "Overview board"): period and compare, filters in the address, six tiles, the chart stacked
// by model, the breakdown cards, CSV, and every state. Every /api call is answered here with made-up data (people at
// example.com), so these tests send nothing to a cluster and run against any console build:
//   cd web && npx vite --port 5198   (its /api proxy is never used: every call is answered below)
//   AMBIT_URL=http://localhost:5198 npx playwright test e2e/usage.spec.ts
// Run only by file path, never by a bare word filter. AMBIT_SCREENSHOTS_DIR is not used: docs-screenshots.mjs draws the docs images.

// A live console (CI) only serves a page to a signed-in person; the answers of /api stay mocked.
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

const PHONE = { width: 390, height: 844 };
const TODAY = new Date().toISOString().slice(0, 10);
const day = (back: number) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
const next = (d: string) => new Date(Date.parse(`${d}T00:00:00Z`) + 864e5).toISOString().slice(0, 10);
const KEY_ID = "abcdefghijkl";

const zero = { requests: 0, refused: 0, failed: 0, wouldRefuse: 0, inputTokens: 0, outputTokens: 0, cachedInputTokens: 0, durationMs: 0, unpricedTokens: 0 };
const fig = (o: object) => ({ ...zero, ...o });

type State = Record<string, any>;
const fresh = (): State => ({
  me: { email: "user10@example.com", name: "user10", role: "admin", groups: ["eng"], bootstrap: false },
  summary: "ok", summaryStatus: 200, breakdownStatus: {} as Record<string, number>, unpriced: ["claude"], countedSince: day(40),
  // "now" and "before" scale the two periods: refused goes up, errors go down
  empty: false,
  emptyCurrent: false,
});

// One day of the made-up gateway: gpt (priced) and claude (no price), tool calls, refusals.
const dayRows = (d: string, scale: number, refused: number, failed: number) => [
  { day: d, kind: "llm", ...fig({ requests: 40 * scale, refused, failed, inputTokens: 1000 * scale, outputTokens: 500 * scale, durationMs: 40 * scale * 800, unpricedTokens: 300 * scale, cost: 1.5 * scale }) },
  { day: d, kind: "mcp", ...fig({ requests: 10 * scale, durationMs: 10 * scale * 200 }) },
];
const modelRows = (d: string, scale: number) => [
  { day: d, model: "gpt", ...fig({ requests: 30 * scale, inputTokens: 700 * scale, outputTokens: 350 * scale, cost: 1.5 * scale }) },
  { day: d, model: "claude", ...fig({ requests: 10 * scale, inputTokens: 300 * scale, outputTokens: 150 * scale, unpricedTokens: 450 * scale }) },
];
const sum = (rows: any[]) => rows.reduce((t, r) => { for (const k of Object.keys(zero)) t[k] += r[k] ?? 0; if (r.cost !== undefined) t.cost = (t.cost ?? 0) + r.cost; return t; }, { ...zero } as any);

function summary(s: State, u: URL) {
  const q = u.searchParams;
  const count = q.get("from") ? Math.round((Date.parse(q.get("to")!) - Date.parse(q.get("from")!)) / 864e5) : ({ "24h": 2, "7d": 7, "30d": 30 } as Record<string, number>)[q.get("period") ?? "30d"];
  const last = q.get("from") ? new Date(Date.parse(q.get("to")!) - 864e5).toISOString().slice(0, 10) : TODAY;
  const first = new Date(Date.parse(`${last}T00:00:00Z`) - (count - 1) * 864e5).toISOString().slice(0, 10);
  const days = Array.from({ length: count }, (_, k) => new Date(Date.parse(`${first}T00:00:00Z`) + k * 864e5).toISOString().slice(0, 10));
  const period = (ds: string[], scale: number, refused: number, failed: number, isPrev = false) => {
    const none = s.empty || (s.emptyCurrent && !isPrev);
    const daily = none ? [] : ds.flatMap((d) => dayRows(d, scale, refused, failed));
    const models = none ? [] : ds.flatMap((d) => modelRows(d, scale));
    return { from: `${ds[0]}T00:00:00Z`, to: `${next(ds[ds.length - 1])}T00:00:00Z`, totals: sum(daily), daily, models, unpricedModels: none ? [] : s.unpriced };
  };
  const cur = period(days, 2, 3, 1);
  if (s.noCost) delete cur.totals.cost;
  if (s.withoutCounts) cur.totals.callsWithoutCounts = s.withoutCounts;
  const out: any = { summary: true, days: count, countedSince: s.countedSince, filters: [...q.keys()].filter((k) => !["period", "from", "to", "compare", "format"].includes(k)).map((k) => `${k}=${q.get(k)}`).join("; ") || "none",
    costNote: "Cost is an estimate at the current Model prices.", ...cur };
  if (q.get("compare") === "true") {
    const prev = Array.from({ length: count }, (_, k) => new Date(Date.parse(`${first}T00:00:00Z`) - (count - k) * 864e5).toISOString().slice(0, 10));
    out.previous = period(prev, 1, 1, 4, true);
  }
  return out;
}

const names: Record<string, any[]> = {
  model: [{ name: "gpt", priced: true, ...fig({ requests: 900, refused: 4, failed: 1, inputTokens: 21000, outputTokens: 10500, cost: 45 }) }, { name: "claude", priced: false, ...fig({ requests: 300, inputTokens: 9000, outputTokens: 4500, unpricedTokens: 13500 }) },
    { name: "Other", other: true, ...fig({ requests: 20, inputTokens: 100, outputTokens: 50, cost: 0.5 }) }],
  server: [{ name: "jira", ...fig({ requests: 200, refused: 5, failed: 2 }) }, { name: "time", ...fig({ requests: 80 }) }],
  tool: [{ name: "create_issue", server: "jira", ...fig({ requests: 150, refused: 5 }) }, { name: "get_current_time", server: "time", ...fig({ requests: 80 }) }],
  person: [{ name: "user01@example.com", ...fig({ requests: 500, refused: 2, inputTokens: 9000, outputTokens: 4000, cost: 20 }) }, { name: "", ...fig({ requests: 7, refused: 7 }) }],
  group: [{ name: "eng", ...fig({ requests: 700, inputTokens: 9000, outputTokens: 4000, cost: 30 }) }, { name: "(no group)", ...fig({ requests: 20 }) }],
  key: [{ name: KEY_ID, ...fig({ requests: 300, inputTokens: 5000, outputTokens: 2000, cost: 10 }) }, { name: "zzzzzzzzzzzz", ...fig({ requests: 2 }) }],
  agent: [{ name: "grok-bot-x7k2pq", ...fig({ requests: 120, failed: 3 }) }],
  ingress: [{ name: "", ...fig({ requests: 1000 }) }, { name: "public", ...fig({ requests: 200, refused: 9 }) }],
};

// Every request the page made, to check what it asks and what it never asks.
async function mock(page: Page, s: State): Promise<string[]> {
  const seen: string[] = [];
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route(/\/(api|auth)\//, async (route) => {
    const u = new URL(route.request().url());
    const p = u.pathname;
    seen.push(p + u.search);
    switch (p) {
      case "/api/me": return json(route, s.me);
      case "/api/config": return json(route, { mode: "direct", accessMode: "enforce", version: "0.7.0" });
      case "/api/models": return json(route, [{ name: "gpt", displayName: "gpt", model: "gpt-4o", provider: "OpenAI", allowedGroups: [], allowedUsers: [], allSignedIn: true, ready: "True", message: "", price: { inputPerMillionTokens: "2", outputPerMillionTokens: "8" }, keySecret: "", consoleKey: true },
        { name: "claude", displayName: "claude", model: "c", provider: "Anthropic", allowedGroups: [], allowedUsers: [], allSignedIn: true, ready: "True", message: "", price: null, keySecret: "", consoleKey: true }]);
      case "/api/servers": return json(route, [{ name: "jira", displayName: "jira", image: "", url: "https://mcp.example.com", connection: "", transport: "streamable-http", ready: "True", message: "", tools: [], requestedBy: "", approvedBy: "", gitManaged: false, rules: [], changedTools: [], toolPinningOff: false }]);
      case "/api/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: [] });
      case "/api/agents": return json(route, { agents: [], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } });
      case "/api/admin/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true },
        keys: [{ id: KEY_ID, name: "laptop", prefix: "ambit_ab", owner: "user01@example.com", status: "active" }, { id: "mmmmmmmmmmmm", name: "ci", prefix: "ambit_cd", owner: "ci@svc.ambit.internal", status: "active" }] });
      case "/api/usage/summary":
        if (s.summaryStatus !== 200) return json(route, { error: s.summaryStatus === 404 ? "no audit trail" : "The audit store did not answer." }, s.summaryStatus);
        if (u.searchParams.get("format") === "csv") return route.fulfill({ status: 200, contentType: "text/csv; charset=utf-8", headers: { "Content-Disposition": 'attachment; filename="usage.csv"' }, body: "x\r\n" });
        if (s.summary === "fallback") return json(route, { summary: false, note: "The usage summary table does not exist yet. The answer is the old Usage answer.", from: `${day(29)}T00:00:00Z`, to: `${next(TODAY)}T00:00:00Z`,
          usage: [{ day: day(1), group: "eng", requests: 12, inputTokens: 1000, outputTokens: 500, cost: 0.5 }, { day: day(1), group: "ops", requests: 3, inputTokens: 100, outputTokens: 50, unpricedModels: ["claude"] }] });
        return json(route, summary(s, u));
      case "/api/usage/breakdown": {
        const by = u.searchParams.get("by")!;
        if (u.searchParams.get("format") === "csv") return route.fulfill({ status: 200, contentType: "text/csv; charset=utf-8", headers: { "Content-Disposition": `attachment; filename="usage-by-${by}.csv"` }, body: "x\r\n" });
        const bad = s.breakdownStatus[by];
        if (bad) return json(route, { error: "The audit store did not answer." }, bad);
        const listed = by === "person" && s.withoutCounts ? names.person.map((r, i) => i ? r : { ...r, callsWithoutCounts: s.withoutCounts }) : names[by];
        const rows = by === "model" && s.keyModel ? [{ name: "ambit_abcdefghijklmnopqrstu", ...fig({ requests: 1, refused: 1 }) }, ...names[by]] : listed;
        return json(route, { by, from: "", to: "", countedSince: s.countedSince, filters: "none", top: by === "model" ? 2 : 10, names: by === "model" ? 5 : rows.length, rows: s.empty ? [] : rows, costNote: "" });
      }
      default: return json(route, p.startsWith("/api/") ? [] : {});
    }
  });
  return seen;
}

async function open(page: Page, s: State, path = "/usage", size?: { width: number; height: number }) {
  if (size) await page.setViewportSize(size);
  else await page.setViewportSize({ width: 1280, height: 900 });
  const seen = await mock(page, s);
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1, name: "Usage" })).toBeVisible();
  return seen;
}
const summaryCalls = (seen: string[]) => seen.filter((u) => u.startsWith("/api/usage/summary") && !u.includes("format=csv"));
const last = (seen: string[], prefix: string) => { const m = seen.filter((u) => u.startsWith(prefix)); return m[m.length - 1] ?? ""; };
const noSideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);
const tile = (page: Page, id: string) => page.getByTestId(`tile-${id}`);

test.use({ colorScheme: "light" });

test("the default is the last 30 days with the previous period; six tiles, the chart, three cards", async ({ page }) => {
  const seen = await open(page, fresh());
  await expect(page.getByTestId("tiles").getByRole("listitem")).toHaveCount(6);
  await expect(page.getByTestId("tiles").locator("li > span:first-child")).toHaveText(["Requests", "Tokens", "Estimated cost", "Refused", "Errors", "Average time"]);
  await expect(page.getByTestId("usage-bars").getByRole("listitem")).toHaveCount(30);
  for (const c of ["chart", "models", "mcp", "who"]) await expect(page.getByTestId(`card-${c}`)).toBeVisible();
  expect(summaryCalls(seen)[0]).toBe("/api/usage/summary?period=30d&compare=true");
  await expect(page.getByTestId("counted-since")).toContainText(`Counted since ${day(40)}`);
  await expect(page.getByTestId("counted-since")).toContainText("30 days");
  expect(seen.filter((u) => u === "/api/usage" || u.startsWith("/api/usage?"))).toEqual([]); // the deprecated endpoint is never called
});

test("period: 7 d, 24 h and a custom period are in the address and in the request; Back goes to the last one", async ({ page }) => {
  const seen = await open(page, fresh());
  await page.getByRole("button", { name: "7 d" }).click();
  await expect(page).toHaveURL(/\?period=7d$/);
  await expect(page.getByTestId("usage-bars").getByRole("listitem")).toHaveCount(7);
  expect(last(seen, "/api/usage/summary")).toBe("/api/usage/summary?period=7d&compare=true");
  await page.getByRole("button", { name: "24 h" }).click();
  await expect(page.getByTestId("usage-bars").getByRole("listitem")).toHaveCount(2);
  await page.getByRole("button", { name: "Custom" }).click();
  await page.getByLabel("First day (UTC)").fill(day(9));
  await page.getByLabel("Last day (UTC, included)").fill(day(5));
  await page.getByRole("button", { name: "Show this period" }).click();
  await expect(page).toHaveURL(new RegExp(`from=${day(9)}&to=${day(5)}`));
  await expect(page.getByTestId("usage-bars").getByRole("listitem")).toHaveCount(5);
  // the API does not include `to`: the page sends the day after the last day
  expect(last(seen, "/api/usage/summary")).toBe(`/api/usage/summary?from=${day(9)}&to=${day(4)}&compare=true`);
  await page.goBack();
  await expect(page.getByTestId("usage-bars").getByRole("listitem")).toHaveCount(2);
});

test("a custom period says what is wrong with it, in words", async ({ page }) => {
  await open(page, fresh());
  await page.getByRole("button", { name: "Custom" }).click();
  const why = page.getByTestId("period-why");
  await page.getByRole("button", { name: "Show this period" }).click();
  await expect(why).toHaveText("Give both days, like 2026-12-01.");
  await page.getByLabel("First day (UTC)").fill(day(1));
  await page.getByLabel("Last day (UTC, included)").fill(day(3));
  await page.getByRole("button", { name: "Show this period" }).click();
  await expect(why).toHaveText("The first day is after the last day.");
  await page.getByLabel("First day (UTC)").fill("2020-01-01");
  await page.getByLabel("Last day (UTC, included)").fill(TODAY);
  await page.getByRole("button", { name: "Show this period" }).click();
  await expect(why).toHaveText("A period is at most 1,100 days.");
  await expect(page).toHaveURL(/\/usage$/);
});

test("compare: off removes the arrows and the dashed outline and is in the address; on brings them back", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?period=7d");
  await expect(page.getByTestId("tile-change")).toHaveCount(6);
  await expect(page.getByTestId("bar-previous")).toHaveCount(7);
  await page.getByLabel("Compare with the previous period").uncheck();
  await expect(page).toHaveURL(/compare=false/);
  expect(last(seen, "/api/usage/summary")).toBe("/api/usage/summary?period=7d");
  await expect(page.getByTestId("tile-change")).toHaveCount(0);
  await expect(page.getByTestId("bar-previous")).toHaveCount(0);
  await page.getByLabel("Compare with the previous period").check();
  await expect(page.getByTestId("tile-change")).toHaveCount(6);
});

test("change arrows: more refused is red, fewer errors is green, more requests is neutral; each has words for a screen reader", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await expect(tile(page, "requests").getByTestId("tile-change")).toHaveAttribute("data-tone", "neutral");
  await expect(tile(page, "refused").getByTestId("tile-change")).toHaveAttribute("data-tone", "worse");
  await expect(tile(page, "refused").getByTestId("tile-change")).toContainText("▲ 200%");
  await expect(tile(page, "errors").getByTestId("tile-change")).toHaveAttribute("data-tone", "better");
  await expect(tile(page, "errors").getByTestId("tile-change")).toContainText("▼ 75%");
  await expect(tile(page, "refused").getByTestId("tile-change").locator(".sr-only")).toHaveText("Refused: up 200% from the previous period");
});

test("tiles: numbers, cost with the share of tokens that have no price, and an average time", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await expect(tile(page, "requests").getByTestId("tile-value")).toHaveText("700"); // 7 days x (40 llm + 10 mcp) x scale 2
  await expect(tile(page, "cost").getByTestId("tile-value")).toHaveText("$21.00");
  await expect(tile(page, "cost").getByTestId("tile-sub")).toHaveText(/\d+% of tokens have no price/);
  await expect(tile(page, "cost").getByTestId("tile-unpriced")).toContainText("No price: claude");
  await expect(tile(page, "time").getByTestId("tile-value")).toHaveText(/\d+ ms|\d\.\d s/);
});

test("no price: the tile never says $0, the legend and the chart mark the model, the table tags it", async ({ page }) => {
  const s = fresh();
  s.unpriced = ["claude", "gpt"]; // every model unpriced: no cost at all
  await open(page, s, "/usage?period=7d");
  await expect(page.getByTestId("legend")).toContainText("claude");
  await expect(page.getByTestId("legend").getByTestId("no-price").first()).toBeVisible();
  await expect(page.getByTestId("chart-unpriced")).toContainText("have no price");
  await expect(page.getByTestId("chart-unpriced")).toContainText("never priced as $0");
  const claude = page.getByTestId("row-model").filter({ hasText: "claude" });
  await expect(claude.getByTestId("no-price")).toBeVisible();
  await expect(claude).not.toContainText("$0");
});

test("a cost tile with no priced model says No price, not $0", async ({ page }) => {
  const s = fresh();
  s.noCost = true;
  await open(page, s, "/usage?period=7d");
  await expect(tile(page, "cost").getByTestId("tile-value")).toHaveText("No price");
});

test("the chart is stacked by model: a segment for each model, MCP tool calls on top, and a dashed outline for the previous period", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  const bars = page.getByTestId("usage-bars");
  await expect(bars.getByRole("listitem").first()).toHaveAttribute("aria-label", /calls, \d+ MCP tool calls, \d+ gpt, \d+ claude \(no price\)\. Previous period: \d+/);
  await expect(page.getByTestId("legend")).toContainText("gpt");
  await expect(page.getByTestId("legend")).toContainText("MCP tool calls");
  await expect(page.getByTestId("legend")).toContainText("Previous period");
  await expect(page.getByTestId("daily-figures")).not.toHaveAttribute("open", "");
  await page.getByTestId("daily-figures").getByText("Daily figures").click();
  await expect(page.getByTestId("daily-figures").getByRole("row")).toHaveCount(8); // header and 7 days
});

test("links: tiles and rows go to Audit with the same period and filters; names go to the model and server pages", async ({ page }) => {
  await open(page, fresh(), `/usage?period=7d&agent=bot&ingress=public`);
  const from = day(6);
  const refused = tile(page, "refused").getByRole("link", { name: /Audit/ });
  const href = (await refused.getAttribute("href"))!;
  const q = new URL(href, "http://x").searchParams;
  expect(Object.fromEntries(q)).toEqual({ from, to: TODAY, agent: "bot", ingress: "public", outcome: "refused" });
  await expect(tile(page, "requests").getByRole("link", { name: /Audit/ })).toHaveAttribute("href", /\/audit\?.*from=/);
  await expect(tile(page, "errors").getByRole("link", { name: /Audit/ })).toHaveAttribute("href", /outcome=failed/);
  const model = page.getByTestId("row-model").filter({ hasText: "gpt" });
  await expect(model.getByRole("link", { name: "gpt", exact: true })).toHaveAttribute("href", "/models/gpt");
  expect(Object.fromEntries(new URL((await model.getByRole("link", { name: /see these calls in Audit/ }).getAttribute("href"))!, "http://x").searchParams)).toMatchObject({ model: "gpt", agent: "bot" });
  await expect(page.getByTestId("row-model").filter({ hasText: "claude" }).getByRole("link", { name: "claude", exact: true })).toHaveAttribute("href", "/models/claude");
  const other = page.getByTestId("row-model").filter({ hasText: "Other" });
  await expect(other.getByRole("link")).toHaveCount(0);
  await page.getByRole("tab", { name: "Tool" }).click();
  const tool = page.getByTestId("row-tool").first();
  const t = new URL((await tool.getByRole("link", { name: /see these calls in Audit/ }).getAttribute("href"))!, "http://x").searchParams;
  expect(Object.fromEntries(t)).toMatchObject({ tool: "create_issue", server: "jira" });
  await expect(tool.getByRole("link", { name: "create_issue", exact: true })).toHaveAttribute("href", "/servers/jira"); // a tool's name opens its server
});

test("filters: chips from the address go into every request; removing one changes the address", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?model=gpt&outcome=refused&period=7d");
  await expect(page.getByTestId("chip-model")).toContainText("gpt");
  await expect(page.getByTestId("chip-outcome")).toContainText("Refused");
  expect(last(seen, "/api/usage/summary")).toBe("/api/usage/summary?period=7d&model=gpt&outcome=refused&compare=true");
  await expect.poll(() => seen.some((u) => u === "/api/usage/breakdown?period=7d&model=gpt&outcome=refused&by=person")).toBe(true);
  await page.getByRole("button", { name: "Remove filter Model: gpt" }).click();
  await expect(page).toHaveURL(/outcome=refused/);
  await expect(page).not.toHaveURL(/model=/);
  await expect(page.getByTestId("chip-model")).toHaveCount(0);
  await page.getByRole("button", { name: "Clear all filters" }).click();
  await expect(page).toHaveURL(/\/usage\?period=7d$/);
});

test("filters: add one by choosing a kind and a value; a row's Filter button adds its value", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await page.getByTestId("filter-name").selectOption("agent");
  await page.getByTestId("filter-value").fill("grok-bot-x7k2pq");
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page).toHaveURL(/agent=grok-bot-x7k2pq/);
  await expect(page.getByTestId("chip-agent")).toBeVisible();
  await page.getByTestId("row-model").filter({ hasText: "gpt" }).getByRole("button", { name: "Filter by gpt" }).click();
  await expect(page).toHaveURL(/model=gpt/);
  await expect(page.getByTestId("row-model").filter({ hasText: "gpt" }).getByRole("button", { name: "Filter by gpt" })).toHaveCount(0); // already a filter
  await page.getByRole("tab", { name: "Tool" }).click();
  await page.getByTestId("row-tool").first().getByRole("button", { name: "Filter by create_issue" }).click();
  await expect(page).toHaveURL(/server=jira/);
  await expect(page).toHaveURL(/tool=create_issue/);
});

test("filters: Called with (a choice) and Platform (a name) go to the API as identity and platform_declared, and to Audit as identity and platform (#523)", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?period=7d");
  await page.getByTestId("filter-name").selectOption("identity");
  await page.getByTestId("filter-value").selectOption({ label: "Service accounts" });
  await page.getByRole("button", { name: "Add filter" }).click();
  await page.getByTestId("filter-name").selectOption("platform");
  await page.getByTestId("filter-value").fill("opencode");
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page).toHaveURL(/identity=service-account/);
  await expect(page).toHaveURL(/platform=opencode/);
  await expect(page.getByTestId("chip-identity")).toContainText("Called with: Service accounts");
  await expect(page.getByTestId("chip-platform")).toContainText("Platform: opencode");
  await expect.poll(() => seen.some((u) => u.includes("/api/usage/summary") && u.includes("identity=service-account") && u.includes("platform_declared=opencode"))).toBe(true);
  expect(seen.some((u) => /[?&]platform=/.test(u))).toBe(false); // the API does not know "platform"
  const href = (await tile(page, "refused").getByRole("link", { name: /Audit/ }).getAttribute("href"))!;
  expect(Object.fromEntries(new URL(href, "http://x").searchParams)).toMatchObject({ identity: "service-account", platform: "opencode", outcome: "refused" });
  await page.getByTestId("filter-name").selectOption("platform");
  await page.getByTestId("filter-value").fill("Bad Name!");
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page.getByTestId("filter-why")).toContainText("A platform has letters, digits");
});

test("a key is picked by name: the address holds the key ID, never a key value", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await page.getByTestId("filter-name").selectOption("key");
  await page.getByTestId("filter-value").selectOption({ label: "laptop" });
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page).toHaveURL(new RegExp(`key=${KEY_ID}`));
  await expect(page.getByTestId("chip-key")).toContainText("laptop");
  await expect(page.getByTestId("chip-key")).not.toContainText(KEY_ID);
});

test("input mistakes are shown with their reason and nothing is sent: a pasted key, a bad agent name, an empty value", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?period=7d");
  const before = seen.length;
  await page.getByTestId("filter-name").selectOption("agent");
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page.getByTestId("filter-why")).toHaveText("Give a value.");
  await page.getByTestId("filter-value").fill("Bad Name!");
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page.getByTestId("filter-why")).toContainText("An agent name has letters, digits");
  await page.getByTestId("filter-name").selectOption("email");
  await page.getByTestId("filter-value").fill("ambit_abcdefghijklmnop");
  await page.getByRole("button", { name: "Add filter" }).click();
  await expect(page.getByTestId("filter-why")).toHaveText("A key value is never accepted here. Pick the key by name.");
  await expect(page.getByTestId("filter-value")).toHaveAttribute("aria-invalid", "true");
  await expect(page).toHaveURL(/\/usage\?period=7d$/);
  expect(seen.slice(before).filter((u) => u.includes("ambit_"))).toEqual([]);
  expect(JSON.stringify(seen)).not.toContain("ambit_abcdefghijklmnop");
});

test("a bad address is cleaned: a key value, a key that is not an ID and bad dates are dropped, named, and never sent", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?model=ambit_abcdefghijklmnopqrs&key=notanid&from=2026-13-01&to=zzz");
  const problems = page.getByTestId("problems");
  await expect(problems).toContainText("The model filter in the address was dropped: A key value is never accepted here.");
  await expect(problems).toContainText("The key filter in the address was dropped: A key is a key ID.");
  await expect(problems).toContainText("The dates in the address are not a period");
  await expect(page.getByTestId("tiles")).toBeVisible();
  expect(summaryCalls(seen)[0]).toBe("/api/usage/summary?period=30d&compare=true");
  expect(JSON.stringify(seen)).not.toContain("ambit_abcdefghijklmnopqrs");
  // the address is cleaned at once (a shared link or the history never holds a key value); the notes stay on the page
  await expect(page).toHaveURL(/\/usage$/);
  expect(page.url()).not.toContain("ambit_");
  await expect(problems).toContainText("The dates in the address are not a period");
  await page.getByRole("button", { name: "7 d" }).click();
  await expect(page.getByTestId("problems")).toHaveCount(0); // a change by the person clears the notes
});

test("breakdowns: each tab asks for its own `by`; the key tab shows names; empty names are told in words", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?period=7d");
  const asked = (by: string) => seen.includes(`/api/usage/breakdown?period=7d&by=${by}`);
  await expect(page.getByTestId("table-person")).toBeVisible();
  expect(asked("model")).toBe(true); expect(asked("server")).toBe(true); expect(asked("person")).toBe(true);
  expect(asked("tool")).toBe(false); // a tab is read when it opens
  await expect(page.getByTestId("row-person").nth(1)).toContainText("(no person)");
  await expect(page.getByTestId("row-person").nth(1).getByRole("link")).toHaveCount(0);
  for (const [tab, by] of [["Group", "group"], ["Key", "key"], ["Agent", "agent"], ["Entrance", "ingress"]] as const) {
    await page.getByRole("tab", { name: tab, exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`who=${by}`));
    await expect(page.getByTestId(`table-${by}`)).toBeVisible();
    expect(asked(by)).toBe(true);
  }
  await page.getByRole("tab", { name: "Key", exact: true }).click();
  const key = page.getByTestId("row-key").first();
  await expect(key).toContainText("laptop");
  await expect(key).toContainText(KEY_ID);
  await expect(page.getByTestId("row-key").nth(1)).toContainText("zzzzzzzzzzzz"); // a deleted key: the ID
  await page.getByRole("tab", { name: "Entrance", exact: true }).click();
  await expect(page.getByTestId("row-ingress").first()).toContainText("private");
  // the private entrance logs no value, and ingress=private matches those calls (#545): its row has the actions too
  await expect(page.getByTestId("row-ingress").first().getByRole("button", { name: "Filter by private" })).toBeVisible();
  await expect(page.getByTestId("row-ingress").first().getByRole("link", { name: /Audit/ })).toHaveAttribute("href", /ingress=private/);
  await expect(page.getByTestId("row-ingress").nth(1).getByRole("button", { name: "Filter by public" })).toBeVisible();
  await page.getByRole("tab", { name: "Group", exact: true }).click();
  await expect(page.getByTestId("row-group").first().getByRole("link", { name: /Audit/ })).toHaveCount(0); // Audit has no group filter
});

test("the Other row of a top list says how many names it holds; a group filter says Audit cannot filter by group", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d&group=eng");
  await expect(page.getByTestId("row-model").filter({ hasText: "Other" })).toContainText("Other (3 more)");
  await expect(page.getByTestId("group-note")).toContainText("leave out the group filter");
  const href = await tile(page, "requests").getByRole("link", { name: /Audit/ }).getAttribute("href");
  expect(href).not.toContain("group");
});

test("tabs work with the keyboard: arrows move and select, Home and End jump", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await page.getByRole("tab", { name: "Person" }).focus();
  await page.keyboard.press("ArrowRight");
  await expect(page.getByRole("tab", { name: "Group", exact: true })).toBeFocused();
  await expect(page.getByRole("tab", { name: "Group", exact: true })).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("End");
  await expect(page.getByRole("tab", { name: "Entrance", exact: true })).toBeFocused();
  await page.keyboard.press("Home");
  await expect(page.getByRole("tab", { name: "Person" })).toBeFocused();
  await expect(page).not.toHaveURL(/who=/);
});

test("the whole page is reachable with Tab and a filter is added with Enter", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await page.getByRole("button", { name: "24 h" }).focus();
  await page.keyboard.press("Tab"); // 7 d
  await page.keyboard.press("Tab"); // 30 d
  await page.keyboard.press("Tab"); // Custom
  await page.keyboard.press("Tab"); // Compare
  await expect(page.getByLabel("Compare with the previous period")).toBeFocused();
  await page.getByTestId("filter-name").focus();
  await page.keyboard.press("Tab");
  await page.keyboard.type("gpt");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/model=gpt/);
});

test("CSV: every table has a download link with the same period and filters, and the file is a download", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d&model=gpt");
  await expect(page.getByTestId("csv-summary")).toHaveAttribute("href", "/api/usage/summary?period=7d&model=gpt&format=csv");
  await expect(page.getByTestId("csv-model")).toHaveAttribute("href", "/api/usage/breakdown?period=7d&model=gpt&by=model&format=csv");
  await expect(page.getByTestId("csv-server")).toHaveAttribute("href", /by=server&format=csv/);
  await expect(page.getByTestId("csv-person")).toHaveAttribute("href", /by=person&format=csv/);
  // A download started by the link is not seen by page.route: against the local Vite server /api/usage/breakdown answers
  // index.html, so only the live console can prove its Content-Disposition file name (AMBIT_ADMIN_PASSWORD set).
  test.skip(!password, "needs a live console: the mock server cannot answer the download, so the console's Content-Disposition file name is checked there (AMBIT_ADMIN_PASSWORD not set)");
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByTestId("csv-model").click()]);
  expect(download.suggestedFilename()).toMatch(/\.(csv|txt)$/); // the console names the file in Content-Disposition
});

test("the retention of email and key ID is said in the Who card", async ({ page }) => {
  await open(page, fresh());
  const note = page.getByTestId("retention-note");
  await expect(note).toContainText("email");
  await expect(note).toContainText("key's ID");
  await expect(note).toContainText("evidence retention (default 1 year)");
  await expect(note.getByRole("link", { name: "See Evidence export" })).toHaveAttribute("href", "/settings/evidence");
});

test("counted since: a period that starts before the table's first day is warned about", async ({ page }) => {
  const s = fresh();
  s.countedSince = day(3);
  await open(page, s, "/usage?period=7d");
  await expect(page.getByTestId("counted-since")).toContainText(`Counted since ${day(3)}`);
  await expect(page.getByTestId("counted-since")).toContainText("no person, key, agent, tool or refusal figures");
  s.countedSince = day(30);
  await page.reload();
  await expect(page.getByTestId("counted-since")).not.toContainText("no person");
});

test("the summary table does not exist yet: the note and the old answer, no tiles, no breakdowns, no CSV, no filters sent", async ({ page }) => {
  const s = fresh();
  s.summary = "fallback";
  const seen = await open(page, s);
  await expect(page.getByTestId("fallback-note")).toContainText("does not exist yet");
  await expect(page.getByTestId("usage-fallback").getByRole("row")).toHaveCount(3);
  await expect(page.getByTestId("tiles")).toHaveCount(0);
  await expect(page.getByTestId("csv-summary")).toHaveCount(0);
  await expect(page.getByTestId("usage-fallback").getByTestId("no-price")).toHaveCount(1);
  expect(seen.filter((u) => u.startsWith("/api/usage/breakdown"))).toEqual([]);
});

test("no audit trail: said in words; the audit store down: said with Retry", async ({ page }) => {
  const s = fresh();
  s.summaryStatus = 404;
  await open(page, s);
  await expect(page.getByTestId("usage-error")).toContainText("Not known: the console has no audit trail");
  await expect(page.getByRole("button", { name: "Retry" })).toHaveCount(0);
  s.summaryStatus = 502;
  await page.reload();
  await expect(page.getByTestId("usage-error")).toContainText("The audit store did not answer.");
  s.summaryStatus = 200;
  await page.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByTestId("tiles")).toBeVisible();
});

test("a failed card says so inside the card and has its own Retry; the other cards are unaffected", async ({ page }) => {
  const s = fresh();
  s.breakdownStatus = { model: 502 };
  await open(page, s, "/usage?period=7d");
  await expect(page.getByTestId("card-models").getByTestId("card-error")).toContainText("The audit store did not answer.");
  await expect(page.getByTestId("card-mcp").getByTestId("table-server")).toBeVisible();
  await expect(page.getByTestId("card-who").getByTestId("table-person")).toBeVisible();
  await expect(tile(page, "requests")).toBeVisible();
  s.breakdownStatus = {};
  await page.getByTestId("card-models").getByRole("button", { name: "Retry" }).click();
  await expect(page.getByTestId("table-model")).toBeVisible();
});

test("a period with no calls: the tiles show zeros and one sentence says what to do; with a filter the sentence is different", async ({ page }) => {
  const s = fresh();
  s.empty = true;
  await open(page, s, "/usage?period=7d");
  await expect(page.getByTestId("usage-empty")).toContainText("Calls appear here after the first request");
  await expect(tile(page, "requests").getByTestId("tile-value")).toHaveText("0");
  await expect(tile(page, "cost").getByTestId("tile-value")).toHaveText("–");
  await expect(page.getByTestId("card-chart")).toHaveCount(0);
  await page.goto("/usage?period=7d&agent=bot");
  await expect(page.getByTestId("usage-empty")).toContainText("No calls match these filters");
});

test("an empty period with compare on still shows the chart when the previous period has calls", async ({ page }) => {
  const s = fresh();
  s.emptyCurrent = true;
  await open(page, s, "/usage?period=7d");
  await expect(page.getByTestId("usage-empty")).toHaveCount(0);
  await expect(page.getByTestId("card-chart")).toBeVisible();
  await expect(page.getByTestId("bar-previous").first()).toBeVisible();
  await page.goto("/usage?period=7d&compare=false");
  await expect(page.getByTestId("usage-empty")).toBeVisible();
});

test("a table with no rows says what is missing", async ({ page }) => {
  const s = fresh();
  await open(page, s, "/usage?period=7d");
  await page.route(/\/api\/usage\/breakdown\?.*by=agent/, (route) => route.fulfill({ json: { by: "agent", rows: [], names: 0, top: 10, countedSince: "", filters: "none", from: "", to: "", costNote: "" } }));
  await page.getByRole("tab", { name: "Agent", exact: true }).click();
  await expect(page.getByTestId("card-who").getByTestId("table-empty")).toHaveText("No agent figures in this period.");
});

test("a person who is not an admin is told, and no usage request is made", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, role: "viewer" };
  const seen = await open(page, s);
  await expect(page.getByTestId("usage-forbidden")).toHaveText("Only admins can see Usage.");
  expect(seen.filter((u) => u.startsWith("/api/admin/keys"))).toEqual([]); // the lookups are read for admins only (the menu itself reads models and servers)
  expect(seen.filter((u) => u.startsWith("/api/usage"))).toEqual([]);
});

test("the phone: 390 px, no sideways scroll, two tiles in a row, every card reachable", async ({ page }) => {
  await open(page, fresh(), "/usage?period=30d", PHONE);
  expect(await noSideways(page)).toBe(true);
  const boxes = await page.getByTestId("tiles").getByRole("listitem").evaluateAll((l) => l.map((e) => e.getBoundingClientRect().top));
  expect(boxes[0]).toBe(boxes[1]);
  expect(boxes[1]).toBeLessThan(boxes[2]);
  await page.getByRole("tab", { name: "Tool" }).click();
  await page.getByTestId("card-who").scrollIntoViewIfNeeded();
  expect(await noSideways(page)).toBe(true);
  await page.getByRole("button", { name: "Custom" }).click();
  expect(await noSideways(page)).toBe(true);
});

test("a long custom period (400 days) draws one bar a day, with names for every few days, also on a phone", async ({ page }) => {
  await open(page, fresh(), `/usage?from=${day(399)}&to=${TODAY}`);
  await expect(page.getByTestId("usage-bars").getByRole("listitem")).toHaveCount(400);
  expect(await noSideways(page)).toBe(true);
  await page.setViewportSize(PHONE);
  await expect.poll(() => noSideways(page)).toBe(true);
  // dense bars keep a visible top line on the MCP segment and no side border (the outline is the 3:1 distinction)
  const mcp = page.getByTestId("usage-bars").getByRole("listitem").last().locator("span.border-accent-text");
  expect(await mcp.first().evaluate((e) => { const c = getComputedStyle(e); return [c.borderTopWidth, c.borderLeftWidth, c.borderBottomWidth]; })).toEqual(["2px", "0px", "0px"]);
});

test("a window focus does not ask the summary or the breakdowns again within a minute (the answer is costly)", async ({ page }) => {
  const seen = await open(page, fresh(), "/usage?period=7d");
  await expect(page.getByTestId("table-model")).toBeVisible();
  const before = seen.length;
  await page.evaluate(() => { document.dispatchEvent(new Event("visibilitychange")); window.dispatchEvent(new Event("focus")); });
  await page.waitForTimeout(500);
  expect(seen.slice(before).filter((u) => u.startsWith("/api/usage/"))).toEqual([]);
});

test("days typed in the custom form stay when the page draws again (compare changes the address, not the days)", async ({ page }) => {
  await open(page, fresh(), `/usage?from=${day(9)}&to=${day(2)}`);
  const first = page.getByLabel("First day (UTC)");
  await first.fill(day(5));
  await page.getByLabel("Compare with the previous period").click();
  await expect(page).toHaveURL(/compare=false/);
  await expect(first).toHaveValue(day(5));
});

test("an Outcome filter leaves out the Refused and Errors links (they would open another slice than the figure shows)", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d&outcome=allowed");
  await expect(tile(page, "requests").getByRole("link")).toHaveCount(1);
  await expect(tile(page, "refused").getByRole("link")).toHaveCount(0);
  await expect(tile(page, "errors").getByRole("link")).toHaveCount(0);
  await page.goto("/usage?period=7d&outcome=refused");
  await expect(tile(page, "refused").getByRole("link")).toHaveCount(1); // the same outcome: the link is the same slice
  await expect(tile(page, "errors").getByRole("link")).toHaveCount(0);
});

test("a key value in a repeated parameter or in another parameter is removed from the address too", async ({ page }) => {
  await open(page, fresh(), "/usage?model=ambit_abcdefghijklmnopqrstu&model=gpt&compare=ambit_abcdefghijklmnopqrstu");
  await expect(page.getByTestId("problems")).toContainText("A key value");
  await expect(page).toHaveURL(/\/usage\?model=gpt$/);
  expect(page.url()).not.toContain("ambit_");
});

test("the tables are one scroll box on a phone: the wrapper scrolls, the table keeps its columns", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d", PHONE);
  const t = page.getByTestId("table-model");
  expect(await t.evaluate((e) => [getComputedStyle(e).display, getComputedStyle(e).overflowX])).toEqual(["table", "visible"]);
  await expect(page.getByRole("region", { name: /Usage by model/ })).toBeVisible();
});

test("a value that looks like a key is shown but never becomes a filter or a link", async ({ page }) => {
  const s = fresh();
  s.keyModel = true;
  await open(page, s, "/usage?period=7d");
  const row = page.getByTestId("row-model").filter({ hasText: "ambit_abcdefghijklmnopqrstu" });
  await expect(row).toBeVisible();
  await expect(row.getByRole("link")).toHaveCount(0);
  await expect(row.getByRole("button")).toHaveCount(0);
});

test("a past custom period: the days can still be changed up to today, and no bar is 'so far'", async ({ page }) => {
  await open(page, fresh(), `/usage?from=${day(20)}&to=${day(15)}`);
  await expect(page.getByLabel("Last day (UTC, included)")).toHaveAttribute("max", TODAY);
  await expect(page.getByTestId("usage-bars").getByRole("listitem").last()).not.toHaveAttribute("aria-label", /so far/);
});

test("compare when the previous period starts before the first counted day: the note says the changes are not complete", async ({ page }) => {
  const s = fresh();
  s.countedSince = day(10);
  await open(page, s, "/usage?period=7d");
  await expect(page.getByTestId("counted-since")).toContainText("The previous period starts on that day or before it");
  await expect(page.getByTestId("counted-since")).not.toContainText("no person");
});

test("the daily figures hold every number of the chart: each model, MCP calls and the previous period", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await page.getByTestId("daily-figures").getByText("Daily figures").click();
  const head = page.getByTestId("daily-figures").getByRole("columnheader");
  await expect(head).toHaveText(["Day", "Requests", "gpt", "claude (no price)", "MCP tool calls", "Previous period", "Refused", "Errors"]);
});

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme}: no accessibility violation on the page (WCAG 2.2 AA), with the chart, the tables and a filter`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await open(page, fresh(), "/usage?period=7d&agent=bot");
    await expect(page.getByTestId("table-person")).toBeVisible();
    const result = await new AxeBuilder({ page }).include("main").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();
    expect(result.passes.length).toBeGreaterThan(10);
    expect(result.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`)).toEqual([]);
  });
}

test("calls without token counts are said, not shown as 0 tokens", async ({ page }) => {
  await open(page, fresh(), "/usage?period=7d");
  await expect(tile(page, "cost")).toBeVisible();
  await expect(page.getByTestId("usage-unknown")).toHaveCount(0);
  await open(page, { ...fresh(), withoutCounts: 3 }, "/usage?period=7d");
  await expect(page.getByTestId("usage-unknown")).toHaveText("3 model calls have no token counts: their tokens and cost are not in these figures. A spending limit charges a streamed one an estimate.");
  // The table by person says whose calls those are.
  await expect(page.getByTestId("row-person").filter({ hasText: "user01@example.com" })).toContainText("3 without counts");
  await expect(page.getByTestId("table-person")).not.toContainText("0 without counts");
});
