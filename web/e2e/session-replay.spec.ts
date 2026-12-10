import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { signInIfLive } from "./detail-mock";
import { b64, mockSessions, ODD, type MockState } from "./sessions-mock";

// The Session replay (0.8.0, P3): the header, the filters, the timeline, the switch "Show all calls of this agent in this time", Copy link,
// long sessions and text-only rendering. Every /api call is answered by sessions-mock.ts (see sessions.spec.ts for how to run it).
test.beforeEach(async ({ page }) => { await signInIfLive(page); });
test.use({ colorScheme: "light" });

const PHONE = { width: 390, height: 844 };
// The sessions of the made-up release-bot: its model calls carry a client session, its tool calls only an MCP session (P0), so they are two sessions.
const MODEL = `/sessions/agent-run/${b64("release-bot")}/2026-12-07T09:14:02.000123456Z`;
const TOOLS = `/sessions/agent-run/${b64("release-bot")}/2026-12-07T09:14:05.007123456Z`;
const TRIAGE = `/sessions/agent-run/${b64("triage-agent")}/2026-12-07T07:30:40.000123456Z`;
// A page opened by an address that is not localhost or https (the test cluster is http://console.localtest.me:8080) has no navigator.clipboard,
// and the permission grant does not give it one: the tests use a clipboard of their own that keeps the last text.
const fakeClipboard = (page: Page) => page.addInitScript(() => {
  let text = "";
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async (t: string) => { text = t; }, readText: async () => text } });
});
async function open(page: Page, path: string, s: MockState = {}, size = { width: 1280, height: 1000 }) {
  await page.setViewportSize(size);
  const seen = await mockSessions(page, s);
  await page.goto(path);
  return seen;
}
const last = (seen: string[]) => [...seen].reverse().find((u) => u.startsWith("/api/sessions/")) ?? "";
const steps = (page: Page) => page.getByTestId("step");
const kinds = (page: Page) => steps(page).evaluateAll((els) => els.map((e) => e.getAttribute("data-kind")));
const times = (page: Page) => steps(page).evaluateAll((els) => els.map((e) => (e.querySelector("[title$=' UTC']") as HTMLElement).title));
const filter = (page: Page, id: string) => page.getByTestId(`filter-${id}`);

test("the header: actor, time, steps, outcome, tokens and who, each with a bar", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`);
  await expect(page.getByRole("heading", { level: 1, name: "release-bot" })).toBeVisible();
  await expect(page.getByText("Agent run · MCP session")).toBeVisible();
  const facts = page.getByTestId("replay-facts");
  await expect(facts).toContainText("2026-12-07 09:14:05 → 09:48:45 (34 min 40 s)");
  await expect(page.getByTestId("replay-steps")).toHaveText("14: 0 model calls, 14 tool calls");
  await expect(facts).toContainText("2 refused, 1 failed, 11 OK");
  await expect(facts).toContainText("None: no model calls");
  await expect(facts).toContainText("key abcdefghij23 · private entrance");
  await expect(facts.getByRole("img", { name: "11 OK, 2 refused, 1 failed of 14 steps" })).toBeVisible();
  await expect(page.getByText("9d41c07be25a6f30")).toBeVisible(); // the MCP session ID (a hash)
  await page.goto(`${MODEL}?all=0`);
  await expect(page.getByTestId("replay-tokens")).toContainText(/^[\d,]+ in · [\d,]+ out$/);
  await expect(page.getByText("Agent run · Client session")).toBeVisible();
  await expect(page.getByText("3f9c2a71d0b84e65")).toBeVisible();
});

test("the timeline is in time order; a model step shows its tokens; a refused step shows its reason in words", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`);
  await expect(steps(page)).toHaveCount(14);
  const t = await times(page);
  expect(t).toEqual([...t].sort());
  await expect(steps(page).first().getByTestId("step-what")).toContainText("github · search_code");
  await expect(steps(page).first().getByTestId("step-time")).toHaveText("+00:00");
  const refused = steps(page).filter({ hasText: "linear · create_issue" });
  await expect(refused.getByTestId("step-outcome")).toHaveText("Refused · 403");
  await expect(refused.getByTestId("step-why")).toContainText("No access rule lets this person use the model, server or tool");
  await expect(refused.getByTestId("step-why")).toContainText("no-rule");
  await expect(steps(page).filter({ hasText: "postgres-ro · query" }).getByTestId("step-why")).toContainText("injection guard refused the result: limit-sql");
  const failed = steps(page).filter({ hasText: "github · create_pull_request" });
  await expect(failed.getByTestId("step-outcome")).toHaveText("Failed · MCP error -32603");
  await expect(failed).toContainText("withheld: masking-failed");
  await expect(failed).toContainText("check for personal data failed");
  await open(page, `${MODEL}?all=0`);
  await expect(steps(page).first().getByTestId("step-tokens")).toContainText("18,000 in · 380 out tokens");
  await expect(steps(page).first()).toContainText("request 20.5 KiB");
  await expect(steps(page).first()).toContainText("1.5 s");
  await expect(steps(page).filter({ hasText: "Refused · 429" })).toContainText("group's dollars limit per day");
});

test("the filters All, Model, Tools, Refused and Guard hide the right steps", async ({ page }) => {
  await open(page, `${TOOLS}?all=1`); // 14 tool steps of this session + the model calls of the same minutes
  await expect(filter(page, "all")).toHaveText(/^All \d+$/);
  const total = Number((await filter(page, "all").innerText()).replace(/\D/g, ""));
  const nModel = Number((await filter(page, "model").innerText()).replace(/\D/g, ""));
  expect(nModel + 14).toBe(total);
  await filter(page, "tools").click();
  await expect(filter(page, "tools")).toHaveAttribute("aria-pressed", "true");
  await expect(steps(page)).toHaveCount(14);
  expect(new Set(await kinds(page))).toEqual(new Set(["mcp"]));
  await filter(page, "model").click();
  await expect(steps(page)).toHaveCount(nModel);
  expect(new Set(await kinds(page))).toEqual(new Set(["llm"]));
  await filter(page, "refused").click();
  await expect(steps(page)).toHaveCount(3); // two refused tool calls and one refused model call
  expect(new Set(await steps(page).evaluateAll((e) => e.map((x) => x.getAttribute("data-outcome"))))).toEqual(new Set(["refused"]));
  await filter(page, "guard").click();
  await expect(steps(page)).toHaveCount(5); // masked, withheld, injection, compression and one prompt-guard mask on a model call
  await filter(page, "all").click();
  await expect(steps(page)).toHaveCount(total);
});

test("the switch: the model-call session alone shows no tool calls; on, they appear in time order; off again removes them (P0)", async ({ page }) => {
  const seen = await open(page, `${MODEL}?all=0`);
  await expect(page.getByTestId("replay-all")).not.toBeChecked();
  await expect(steps(page)).toHaveCount(24);
  expect(new Set(await kinds(page))).toEqual(new Set(["llm"]));
  await page.getByLabel("Show all calls of this agent in this time").check();
  await expect(page).not.toHaveURL(/all=/); // on is the default: the address carries nothing
  expect(last(seen)).toMatch(/\?all=1$/);
  await expect(steps(page)).toHaveCount(38);
  expect(await kinds(page)).toContain("mcp");
  expect((await kinds(page)).filter((k) => k === "mcp")).toHaveLength(14);
  const t = await times(page);
  expect(t).toEqual([...t].sort()); // in time order, the two kinds mixed
  await expect(page.getByTestId("replay-others")).toContainText("Showing 38 calls: 24 of this session and 14 of the same agent's other sessions");
  await expect(steps(page).filter({ has: page.getByTestId("step-what").filter({ hasText: "github · search_code" }) }).first()).toContainText("other session");
  await page.getByLabel("Show all calls of this agent in this time").uncheck();
  await expect(page).toHaveURL(/\?all=0$/);
  await expect(steps(page)).toHaveCount(24);
  expect(new Set(await kinds(page))).toEqual(new Set(["llm"]));
});
test("the switch is on by default, is on every replay and its state is in the address", async ({ page }) => {
  const seen = await open(page, MODEL);
  await expect(page.getByTestId("replay-all")).toBeChecked();
  expect(last(seen)).toMatch(/\?all=1$/);
  await expect(steps(page)).toHaveCount(38);
  for (const path of [TRIAGE, `${TRIAGE}?all=0`]) { // a session with one kind of call only
    await page.goto(path);
    await expect(page.getByLabel("Show all calls of this agent in this time")).toBeVisible();
  }
  await expect(page.getByLabel("Show all calls of this agent in this time")).not.toBeChecked();
  await page.goto(TRIAGE);
  await expect(page.getByTestId("replay-others")).toHaveText("The agent made no calls outside this session in these minutes.");
});

test("Copy link: the copied link opens the same replay in a new page; it holds the group, the value and the start, never a key", async ({ page, context }) => {
  await fakeClipboard(page);
  await open(page, `${TOOLS}?all=0`);
  await page.getByRole("button", { name: "Copy link", exact: true }).click();
  await expect(page.getByTestId("replay-note")).toHaveText("Link copied.");
  const link = await page.evaluate(() => navigator.clipboard.readText());
  expect(link).toContain(`/sessions/agent-run/${b64("release-bot")}/2026-12-07T09:14:05.007123456Z`);
  expect(link).toContain("all=0");
  expect(link).not.toMatch(/ambit_/);
  const other = await context.newPage();
  await mockSessions(other);
  await other.goto(link);
  await expect(other.getByRole("heading", { level: 1, name: "release-bot" })).toBeVisible();
  await expect(other.getByTestId("replay-steps")).toHaveText("14: 0 model calls, 14 tool calls");
  await expect(other.getByTestId("replay-all")).not.toBeChecked();
});
test("Copy link: when the browser cannot copy, the link is shown to select", async ({ page }) => {
  await open(page, TOOLS);
  await page.evaluate(() => Object.defineProperty(navigator, "clipboard", { value: { writeText: () => Promise.reject(new Error("no")) } }));
  await page.getByRole("button", { name: "Copy link", exact: true }).click();
  await expect(page.getByTestId("replay-note")).toContainText("did not copy");
  await expect(page.getByTestId("replay-link")).toHaveValue(/\/sessions\/agent-run\//);
});
test("a name with + @ / and Unicode opens; no key value appears in any address the page uses", async ({ page }) => {
  const seen = await open(page, `/sessions/person/${b64(ODD)}/2026-12-07T04:00:00.000123456Z`, { odd: true });
  await expect(page.getByRole("heading", { level: 1, name: ODD })).toBeVisible();
  expect(seen.filter((u) => /ambit_[0-9A-Za-z]{10}/.test(decodeURIComponent(u)))).toEqual([]);
  expect(page.url()).not.toMatch(/ambit_/);
});
test("a key value in the address is refused: nothing is sent, the address is replaced and the list says why", async ({ page }) => {
  const seen = await open(page, `/sessions/key/${b64("ambit_abcdefghijklmnopqrstuvwxyz0123")}/2026-12-07T04:00:00.000000000Z`);
  await expect(page).toHaveURL(/\/sessions$/);
  await expect(page.getByTestId("problems")).toContainText("A key value was in the address of a session");
  expect(seen.filter((u) => u.startsWith("/api/sessions/") && !/^\/api\/sessions\/(tool-health|most-refused)/.test(u))).toEqual([]); // the two cards of the list are not a replay
});
test("a bad address says what is wrong and links back; an unknown session says so in words", async ({ page }) => {
  const seen = await open(page, "/sessions/nope/_/2026-12-07T04:00:00.000000000Z");
  await expect(page.getByRole("alert")).toContainText("does not name a kind of session");
  await expect(page.getByRole("link", { name: "Back to Sessions" })).toBeVisible();
  await page.goto(`/sessions/agent-run/${b64("release-bot")}/2026-12-07T04:00:00.000000000Z`);
  await expect(page.getByRole("alert")).toContainText("No session starts at this time");
  expect(seen.some((u) => u.includes("nope"))).toBe(false);
});
test("a session that is not found says so in its own words, keeps the name as the heading and links back with the list's choices (issue 766)", async ({ page }) => {
  await open(page, "/sessions?outcome=refused&period=7d", { replayStatus: 404 });
  await page.getByTestId("session-link").first().click();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("release-bot");
  await expect(page.getByRole("alert")).toHaveText(/^No session starts at this time\. The calls may be older than the retention of the audit records, or the link may be wrong\.$/);
  await expect(page.getByRole("alert")).not.toContainText("There is no");
  const back = page.getByRole("main").getByRole("link", { name: "Back to Sessions" });
  await expect(back).toHaveAttribute("href", /\/sessions\?(?=.*outcome=refused)(?=.*period=7d)/);
  await back.click();
  await expect(page).toHaveURL(/\/sessions\?(?=.*outcome=refused)(?=.*period=7d)/);
});
test("a replay that fails for another reason has Retry and the same link back (issue 766)", async ({ page }) => {
  await open(page, "/sessions?outcome=refused", { replayStatus: 502, listDelayMs: 0 });
  await page.getByTestId("session-link").first().click();
  await expect(page.getByRole("alert")).toContainText("The audit store did not answer");
  await expect(page.getByRole("button", { name: "Retry" })).toBeVisible();
  await expect(page.getByRole("main").getByRole("link", { name: "Back to Sessions" })).toHaveAttribute("href", /outcome=refused/);
});
test("403 is told in words, with the heading and the link back and no Retry; an error has Retry that asks again (issue 766)", async ({ page }) => {
  await open(page, TOOLS, { replayStatus: 403 });
  await expect(page.getByRole("alert")).toContainText("Only admins can see the sessions.");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("release-bot"); // the page keeps its heading and the link back (issue 766)
  await expect(page.getByRole("main").getByRole("link", { name: "Back to Sessions" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Retry" })).toHaveCount(0);
  await expect(steps(page)).toHaveCount(0);
  const seen = await open(page, TOOLS, { replayStatus: 502 });
  await expect(page.getByRole("alert")).toContainText("The audit store did not answer");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("release-bot");
  const before = seen.filter((u) => u.startsWith("/api/sessions/agent-run")).length;
  await page.getByRole("button", { name: "Retry" }).click();
  await expect.poll(() => seen.filter((u) => u.startsWith("/api/sessions/agent-run")).length).toBeGreaterThan(before); // Retry asks again
});

test("while the replay loads, the kit's skeleton is shown, then the replay (issue 766)", async ({ page }) => {
  await open(page, "/sessions", { replayDelayMs: 1500 });
  await page.getByTestId("session-link").first().click();
  const loading = page.getByRole("status", { name: "Loading" });
  await expect(loading).toBeVisible();
  await expect(loading).toHaveAttribute("aria-busy", "true");
  await expect(steps(page).first()).toBeVisible({ timeout: 8000 });
  await expect(loading).toHaveCount(0);
});
test("a person who is not an admin reads the sentence, keeps the heading and the link back, and no replay is asked for (issue 766)", async ({ page }) => {
  const seen = await open(page, TOOLS, { me: { email: "u@example.com", name: "u", role: "viewer", groups: [], bootstrap: false } });
  await expect(page.getByRole("alert")).toHaveText("Only admins can see the sessions.");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("release-bot");
  await expect(page.getByRole("main").getByRole("link", { name: "Back to Sessions" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Retry" })).toHaveCount(0);
  expect(seen.filter((u) => u.startsWith("/api/sessions/agent-run"))).toEqual([]);
});

test("a 2,000-step session does not freeze: 100 steps are drawn at a time and the strip has at most 120 segments", async ({ page }) => {
  await open(page, `/sessions/agent-run/${b64("batch-agent")}/2026-12-06T12:00:00.000123456Z?all=0`, { long: true });
  await expect(page.getByTestId("replay-steps")).toContainText("2,000:");
  await expect(steps(page)).toHaveCount(100);
  await expect(page.getByTestId("replay-shown")).toHaveText("100 of 2,000 steps");
  expect(await page.getByTestId("strip").locator("> span").count()).toBeLessThanOrEqual(120);
  const t0 = Date.now();
  await page.getByRole("button", { name: /^Show 100 more/ }).click();
  await expect(steps(page)).toHaveCount(200);
  expect(Date.now() - t0).toBeLessThan(2000);
  await page.getByTestId("filter-refused").click();
  await expect(steps(page)).toHaveCount(10); // every 211th of 2,000
  await page.getByTestId("filter-all").click();
  await expect(steps(page)).toHaveCount(100); // a filter starts again at the first 100
  // the page stays responsive: a keyboard press is handled at once
  await page.getByTestId("filter-model").focus();
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("filter-model")).toHaveAttribute("aria-pressed", "true");
});

test("text only: a tool name that holds HTML is shown as text, and no script runs", async ({ page }) => {
  await open(page, `/sessions/agent-run/${b64("<img src=x onerror=window.__xss=1>")}/2026-12-07T05:00:00.000123456Z`, { hostile: true });
  await expect(page.getByTestId("step-what")).toHaveText("Tool<b>srv</b> · <img src=x onerror=window.__xss=1>");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("<img src=x onerror=window.__xss=1>");
  await expect(page.locator("main img, main b")).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss)).toBeUndefined();
});

test("the places for P6 are left empty: no Download content button and no content panel", async ({ page }) => {
  await open(page, TOOLS);
  await expect(page.getByRole("button", { name: /Download/ })).toHaveCount(0);
  await expect(page.getByText("Content captured")).toHaveCount(0);
});

test("phone: no sideways scroll, controls at least 44 px, light and dark pass axe", async ({ page }) => {
  await open(page, TOOLS, {}, PHONE);
  await expect(steps(page).first()).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
  expect((await page.getByRole("button", { name: "Copy link", exact: true }).boundingBox())!.height).toBeGreaterThanOrEqual(44);
  expect((await page.locator("label", { hasText: "Show all calls" }).boundingBox())!.height).toBeGreaterThanOrEqual(44);
  for (const b of await page.getByRole("group", { name: "Show steps" }).getByRole("button").all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.setViewportSize({ width: 1280, height: 1000 });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("the switch value in the address is only 0 or 1: a key there is removed at once and never copied", async ({ page }) => {
  await fakeClipboard(page);
  const seen = await open(page, `${TOOLS}?all=ambit_abcdefghijklmnopqrstuvwxyz`);
  await expect(page).not.toHaveURL(/ambit_/);
  await expect(steps(page).first()).toBeVisible();
  await page.getByRole("button", { name: "Copy link", exact: true }).click();
  const link = await page.evaluate(() => navigator.clipboard.readText());
  expect(link).not.toMatch(/ambit_/);
  expect(seen.filter((u) => u.includes("ambit_"))).toEqual([]);
  await page.goBack(); // the address that held the key is not in the history: replace, not push
  expect(page.url()).not.toMatch(/ambit_/);
});

test("an audit-only 'would be refused' step is not counted as OK", async ({ page }) => {
  await open(page, `/sessions/agent-run/${b64("audit-only-agent")}/2026-12-07T02:00:00.000123456Z`, { wouldRefuse: true });
  await expect(page.getByTestId("replay-facts")).toContainText("1 would be refused (audit-only mode), 0 OK");
  await expect(page.getByTestId("step-outcome")).toHaveText("Would be refused (audit-only mode)");
});

test("Show more: the focus moves to the first new step, also when the button goes away", async ({ page }) => {
  await open(page, `/sessions/agent-run/${b64("many-agent")}/2026-12-07T01:00:00.000123456Z?all=0`, { many: true });
  await expect(steps(page)).toHaveCount(100);
  const more = page.getByRole("button", { name: "Show 1 more" });
  await more.focus();
  await page.keyboard.press("Enter");
  await expect(steps(page)).toHaveCount(101);
  await expect(more).toHaveCount(0);
  await expect(steps(page).nth(100)).toBeFocused();
});

test("a bar with a tiny part keeps every part visible", async ({ page }) => {
  await open(page, `/sessions/agent-run/${b64("batch-agent")}/2026-12-06T12:00:00.000123456Z?all=0`, { long: true });
  const widths = await page.getByTestId("replay-facts").getByRole("img", { name: /of 2,000 steps$/ }).first().locator("i").evaluateAll((els) => els.map((e) => e.getBoundingClientRect().width));
  expect(widths.every((w) => w >= 2.9)).toBe(true);
});

test("a session of a call that names nobody: its card opens the replay at the address with _ and shows the steps", async ({ page }) => {
  await open(page, "/sessions", { unnamed: true });
  const link = page.getByRole("link", { name: "Unknown caller", exact: true });
  await expect(link).toBeVisible();
  await link.click();
  await expect(page).toHaveURL(/\/sessions\/agent-run\/_\/2026-12-07T00(:|%3A)30(:|%3A)00\./);
  await expect(page.getByRole("heading", { level: 1, name: "Unknown caller" })).toBeVisible();
  await expect(steps(page)).toHaveCount(1);
  await page.reload(); // the address alone gives the same replay
  await expect(page.getByRole("heading", { level: 1, name: "Unknown caller" })).toBeVisible();
  await expect(steps(page)).toHaveCount(1);
});

test("Esc that closes a menu tooltip or layer does not leave the replay; the next Esc does", async ({ page }) => {
  await open(page, "/sessions", {}, { width: 1040, height: 800 }); // at this width the menu is a rail with tooltips and layers
  await page.getByTestId("session-link").first().click();
  await expect(page.getByTestId("session-replay")).toBeVisible();
  const url = page.url();
  const rail = page.getByRole("navigation").getByRole("button", { name: /^Evidence/ });
  await rail.hover();
  await expect(page.getByRole("tooltip")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("tooltip")).toHaveCount(0);
  expect(page.url()).toBe(url);
  await rail.click();
  await expect(page.locator("#menu-layer")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator("#menu-layer")).toHaveCount(0);
  expect(page.url()).toBe(url);
  await page.mouse.move(600, 600); // no tooltip any more (the button has the focus again, which shows it)
  await page.evaluate(() => (document.activeElement as HTMLElement).blur());
  await expect(page.getByRole("tooltip")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("sessions")).toBeVisible(); // nothing else was open: Esc leaves the replay
});

test("the steps keep their place when the filter or the switch changes the list (a stable key, not the index)", async ({ page }) => {
  await open(page, MODEL);
  const models = steps(page).filter({ has: page.getByText("Model", { exact: true }) });
  await expect(models.nth(1)).toBeVisible();
  const before = await steps(page).evaluateAll((els) => els.findIndex((e) => e.querySelector("[data-testid=step-what]")?.textContent?.startsWith("Model")));
  expect(before).toBe(0);
  const index = await steps(page).evaluateAll((els) => els.map((e, i) => (e.querySelector("[data-testid=step-what]")?.textContent?.startsWith("Model") ? i : -1)).filter((i) => i >= 0)[1]);
  expect(index).toBeGreaterThan(1); // with the tool calls in between, the second model step is not the second step of the list
  await models.nth(1).evaluate((el) => { (el as HTMLElement & { __kept?: number }).__kept = 1; });
  await filter(page, "model").click(); // now it is the second step of the list: another index, the same key
  const kept = await steps(page).nth(1).evaluate((el) => (el as HTMLElement & { __kept?: number }).__kept);
  expect(kept).toBe(1); // the same element, not a new one: a content panel that is open in it (P6) stays open
});

test("Esc to a list that loads late: the card gets the focus, unless the person moved on first (then the focus stays where they put it)", async ({ page }) => {
  for (const moveOn of [false, true]) {
    const s: MockState = {};
    await open(page, MODEL, s);
    await expect(steps(page).first()).toBeVisible();
    s.listDelayMs = 1500; // the list has no data in the cache: it loads late
    await page.keyboard.press("Escape");
    const search = page.getByLabel("Search");
    await expect(search).toBeVisible();
    if (moveOn) await search.focus();
    await expect(page.getByTestId("session-card")).toHaveCount(6);
    if (moveOn) await expect(search).toBeFocused();
    else await expect(page.locator("[data-session]:focus")).toHaveCount(1);
  }
});
