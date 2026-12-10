import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { signInIfLive } from "./detail-mock";
import { b64, mockSessions, ODD, type MockState } from "./sessions-mock";

// The Sessions list (0.8.0, P3). Every /api call is answered by sessions-mock.ts with made-up data, so these tests send nothing to a cluster:
//   cd web && AMBIT_NO_API_PROXY=1 npx vite --port 5198     (no /api proxy: every call is answered by the mock)
//   AMBIT_URL=http://localhost:5198 npx playwright test e2e/sessions.spec.ts
// Run only by file path, never by a bare word filter. Without AMBIT_URL, Playwright starts its own Vite server on :5173.
test.beforeEach(async ({ page }) => { await signInIfLive(page); });
test.use({ colorScheme: "light" });

const PHONE = { width: 390, height: 844 };
async function open(page: Page, s: MockState = {}, path = "/sessions", size = { width: 1280, height: 1000 }) {
  await page.setViewportSize(size);
  const seen = await mockSessions(page, s);
  await page.goto(path);
  return seen;
}
const lastList = (seen: string[]) => [...seen].reverse().find((u) => u.startsWith("/api/sessions?") && !u.includes("format=csv")) ?? "";
const cards = (page: Page) => page.getByTestId("session-card");
const card = (page: Page, name: string, source?: string) => cards(page).filter({ has: page.getByRole("link", { name, exact: true }) }).filter({ hasText: source ?? "" });

test("a card shows the exact numbers, each with a bar and the words for it", async ({ page }) => {
  await open(page);
  await expect(page.getByRole("heading", { level: 1, name: "Sessions" })).toBeVisible();
  await expect(cards(page)).toHaveCount(6);
  const model = card(page, "release-bot", "opencode session");
  await expect(model).toContainText("Agent (acts as itself) · opencode session");
  await expect(model).toContainText("2026-12-07 09:14:02 → 09:49:41");
  await expect(model).toContainText("24 model · 0 tool");
  await expect(model).toContainText("1 refused");
  await expect(model).toContainText("Models: openai/gpt-4.1-mini");
  // every number has a bar with the same number in its label
  await expect(model.getByRole("img", { name: /^24 model calls, 0 tool calls, scale/ })).toBeVisible();
  await expect(model.getByRole("img", { name: /^23 OK, 1 refused, 0 failed of 24 calls$/ })).toBeVisible();
  const tools = card(page, "release-bot", "MCP session");
  await expect(tools).toContainText("0 model · 14 tool");
  await expect(tools).toContainText("none, no model calls");
  await expect(tools).toContainText("2 refused");
  await expect(tools).toContainText("1 failed");
  await expect(tools).toContainText("Servers: github, jira, linear");
  await expect(card(page, "ops.019@corp.example")).toContainText("30-minute gap");
  await expect(card(page, "ops.019@corp.example")).toContainText("4 refused");
  await expect(card(page, "dev.042@corp.example", "Codex session")).toContainText("all OK"); // refused and failed also have words, never colour alone
  await expect(page.getByTestId("sessions-count")).toContainText("6 sessions on this page");
  await expect(page.getByTestId("sessions-scale")).toContainText("Bars are scaled to the largest session on this page: 52 calls");
  await expect(page.locator("[data-slot='content-lock']")).toHaveCount(0); // no lock until the API says captured
  await expect(page.getByTestId("sessions-cards-slot")).toBeAttached(); // the place of Tool health and Most refused (P4)
});

test("a lock badge appears only when the API says the content was captured", async ({ page }) => {
  await open(page, { captured: true });
  await expect(page.getByText("Content captured")).toHaveCount(1);
});

test("the choices are in the address and in the request, and a reload keeps them", async ({ page }) => {
  const seen = await open(page);
  await expect(cards(page)).toHaveCount(6);
  expect(lastList(seen)).toBe("/api/sessions?period=24h&by=agent-run&outcome=any&limit=50&offset=0");
  await page.getByLabel("Group by").selectOption("person");
  await expect(page).toHaveURL(/\?by=person$/);
  expect(lastList(seen)).toContain("by=person");
  await page.getByLabel("Period").selectOption("7d");
  await expect(page).toHaveURL(/\?period=7d&by=person$/);
  expect(lastList(seen)).toContain("period=7d");
  await page.getByLabel("Outcome").selectOption("refused");
  await expect(page).toHaveURL(/outcome=refused/);
  await expect(cards(page)).toHaveCount(3); // release-bot twice (one refused model call, two refused tool calls), ops.019 once
  await page.getByLabel("Search").fill("jira");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page).toHaveURL(/q=jira/);
  expect(lastList(seen)).toBe("/api/sessions?period=7d&by=person&outcome=refused&limit=50&offset=0&q=jira");
  await page.reload();
  await expect(page.getByLabel("Group by")).toHaveValue("person");
  await expect(page.getByLabel("Period")).toHaveValue("7d");
  await expect(page.getByLabel("Outcome")).toHaveValue("refused");
  await expect(page.getByLabel("Search")).toHaveValue("jira");
  await page.goBack();
  await expect(page.getByLabel("Search")).toHaveValue("");
});
test("group by: each grouping asks the API for it; server, tool and provider cover at most 7 days", async ({ page }) => {
  const seen = await open(page);
  await page.getByLabel("Period").selectOption("30d");
  for (const [label, by] of [["Agent", "agent"], ["Key", "key"], ["Client session", "client-session"], ["Person", "person"]] as const) {
    await page.getByLabel("Group by").selectOption({ label });
    await expect.poll(() => lastList(seen)).toContain(`by=${by}`);
  }
  await page.getByLabel("Group by").selectOption("server"); // 30 d is not valid for it: the page asks for 7 d
  await expect.poll(() => lastList(seen)).toContain("period=7d&by=server");
  await expect(page.getByLabel("Period").locator("option[value='30d']")).toBeDisabled();
});
test("search: a key value is never sent or kept", async ({ page }) => {
  const seen = await open(page);
  await page.getByLabel("Search").fill("ambit_abcdefghijklmnopqrstuvwxyz");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByTestId("problems")).toContainText("A key value is never accepted here");
  expect(seen.filter((u) => u.includes("ambit_"))).toEqual([]);
  await expect(page).toHaveURL(/\/sessions$/);
});
test("an address with a key value or bad choices is cleaned at once and says so", async ({ page }) => {
  const seen = await open(page, {}, "/sessions?q=ambit_abcdefghijklmnopqrstuvwxyz&period=1y");
  await expect(page.getByTestId("problems")).toContainText("A key value was in the address");
  await expect(page).toHaveURL(/\/sessions$/);
  expect(seen.filter((u) => u.includes("ambit_"))).toEqual([]);
});
test("paging: Next and Previous move by 50 and are in the address", async ({ page }) => {
  const seen = await open(page, { long: true, steps: undefined });
  await expect(page.getByRole("navigation", { name: "Pages" })).toHaveCount(0); // 7 sessions: one page
  expect(lastList(seen)).toContain("offset=0");
  await page.goto("/sessions?page=2");
  await expect(page.getByRole("button", { name: "Previous" })).toBeEnabled();
  expect(lastList(seen)).toContain("offset=50");
});

test("empty: says what was asked for and what to try", async ({ page }) => {
  await open(page, { empty: true });
  await expect(page.getByTestId("sessions-empty")).toContainText("No sessions last 24 hours.");
  await open(page, { empty: true }, "/sessions?outcome=refused&q=zzz");
  await expect(page.getByTestId("sessions-empty")).toContainText("with a refused call that match “zzz”");
});
test("loading shows grey lines and the word Loading", async ({ page }) => {
  await open(page, { listDelayMs: 800 });
  await expect(page.getByTestId("sessions-loading")).toBeVisible();
  await expect(cards(page)).toHaveCount(6);
});
test("error: the audit store did not answer, with Retry; not ready (503) in plain words", async ({ page }) => {
  await open(page, { listStatus: 502 });
  await expect(page.getByRole("alert")).toContainText("The audit store did not answer");
  await expect(page.getByRole("button", { name: "Retry" })).toBeVisible();
  await open(page, { listStatus: 503 });
  await expect(page.getByRole("alert")).toContainText("Sessions are not ready yet");
});
test("403 says not allowed in plain words and shows no data", async ({ page }) => {
  await open(page, { listStatus: 403 });
  await expect(page.getByRole("alert")).toHaveText(/Only admins can see Sessions\./);
  await expect(cards(page)).toHaveCount(0);
  await expect(page.getByText("release-bot")).toHaveCount(0);
});
test("a person who is not an admin sees no data and sends no request for it", async ({ page }) => {
  const seen = await open(page, { me: { email: "u@example.com", name: "u", role: "viewer", groups: [], bootstrap: false } });
  await expect(page.getByTestId("sessions-forbidden")).toHaveText("Only admins can see Sessions.");
  expect(seen.filter((u) => u.startsWith("/api/sessions"))).toEqual([]);
});
test("filling: names the copy that is still running", async ({ page }) => {
  await open(page, { filling: true });
  await expect(page.getByTestId("sessions-filling")).toContainText("still being copied");
});

test("text only: a tool or agent name that holds HTML is shown as text and does not run", async ({ page }) => {
  await open(page, { hostile: true });
  const link = page.getByRole("link", { name: "<img src=x onerror=window.__xss=1>" });
  await expect(link).toBeVisible();
  await expect(page.locator("main img")).toHaveCount(0);
  await expect(page.getByText("Servers: <b>srv</b>")).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss)).toBeUndefined();
});

test("the card fields could not be read: the cards stay, the page says so once, and a missing count is not shown as zero", async ({ page }) => {
  await open(page, { noCard: true });
  await expect(page.getByTestId("sessions-card-missing")).toHaveCount(1);
  await expect(page.getByTestId("sessions-card-missing")).toContainText("could not be read just now");
  await expect(cards(page)).toHaveCount(6);
  await expect(card(page, "release-bot", "Agent · Client session")).toContainText("2026-12-07 09:14:02 → 09:49:41"); // no program, no mode: the older words
  await expect(page.getByTestId("spark")).toHaveCount(0); // no calls over time
  await expect(page.getByText(/masked|withheld|injection found|compressed/)).toHaveCount(0);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("keyboard: Tab reaches the controls and then the cards; Enter opens a card; Esc returns focus to it", async ({ page }) => {
  await open(page);
  await expect(cards(page)).toHaveCount(6);
  const first = page.getByTestId("session-link").first();
  await first.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("session-replay")).toBeVisible();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("release-bot");
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("sessions")).toBeVisible();
  await expect(page.getByTestId("session-link").first()).toBeFocused();
  await page.getByTestId("session-link").nth(2).click();
  await page.goBack(); // Back does the same as Esc
  await expect(page.getByTestId("session-link").nth(2)).toBeFocused();
  // Tab order: the controls come before the first card
  await page.getByLabel("Period").focus();
  for (const name of ["Group by", "Outcome", "Search"]) { await page.keyboard.press("Tab"); await expect(page.getByLabel(name)).toBeFocused(); }
  await page.keyboard.press("Tab"); await expect(page.getByRole("button", { name: "Search" })).toBeFocused();
});

test("a link to a session works with + @ / and Unicode in the name", async ({ page }) => {
  await open(page, { odd: true });
  await page.getByLabel("Search").fill("bot@corp");
  await page.getByRole("button", { name: "Search" }).click();
  const link = page.getByRole("link", { name: ODD, exact: true });
  await expect(link).toBeVisible();
  await link.click();
  await expect(page).toHaveURL(new RegExp(`/sessions/agent-run/${b64(ODD)}/`));
  await expect(page.getByRole("heading", { level: 1, name: ODD })).toBeVisible();
});

test("phone: no sideways scroll, controls at least 44 px, light and dark pass axe", async ({ page }) => {
  await open(page, {}, "/sessions", PHONE);
  await expect(cards(page)).toHaveCount(6);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
  for (const loc of [page.getByLabel("Period"), page.getByLabel("Group by"), page.getByLabel("Outcome"), page.getByLabel("Search"), page.getByRole("button", { name: "Search" })])
    expect((await loc.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.setViewportSize({ width: 1280, height: 1000 });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("menu: Sessions is under Evidence, for admins only", async ({ page }) => {
  await open(page);
  await page.getByRole("navigation", { name: "Console" }).getByRole("button", { name: /^Evidence/ }).click();
  await expect(page.getByRole("navigation", { name: "Console" }).getByRole("link", { name: "Sessions" })).toBeVisible();
  const viewer = await page.context().newPage();
  await open(viewer, { me: { email: "u@example.com", name: "u", role: "viewer", groups: [], bootstrap: false } }, "/");
  await expect(viewer.getByRole("navigation", { name: "Console" }).getByRole("link", { name: "Sessions" })).toHaveCount(0);
  await expect(viewer.getByRole("navigation", { name: "Console" }).getByRole("button", { name: /^Evidence/ })).toHaveCount(0);
});

test("a name that looks like a key is shown as text and has no link, so it never reaches an address", async ({ page }) => {
  const seen = await open(page, { keyName: true });
  await page.getByLabel("Group by").selectOption("tool");
  await expect(page.getByTestId("session-nolink")).toContainText("(not linked: the name looks like a key)");
  await expect(page.getByRole("link", { name: /ambit_/ })).toHaveCount(0);
  expect(page.url()).not.toMatch(/ambit_/);
  expect(seen.filter((u) => /ambit_[0-9A-Za-z]{10}/.test(u))).toEqual([]);
});

test("a card shows the token split, the entrance, who the agent acts for, the program, the guard and the calls over time", async ({ page }) => {
  await open(page);
  const model = card(page, "release-bot", "opencode session");
  await expect(model).toContainText(/Tokens\s*[\d,]+ in · [\d,]+ out/);
  await expect(model.getByRole("img", { name: /^[\d,]+ input tokens, [\d,]+ output tokens, scale [\d,]+$/ })).toBeVisible();
  await expect(model).toContainText("Declared platform: agentcore");
  await expect(model).toContainText("Private entrance");
  // 12 counts that add up to the 24 calls, in the label for a screen reader and as 12 columns
  const spark = model.getByRole("img", { name: /^Calls over time, in 12 equal parts of the session, from the start: / });
  const counts = ((await spark.getAttribute("aria-label")) ?? "").split("start: ")[1].split(".")[0].split(", ").map((n) => Number(n.replace(/,/g, "")));
  expect(counts).toHaveLength(12);
  expect(counts.reduce((a, b) => a + b, 0)).toBe(24);
  await expect(spark.locator("> span")).toHaveCount(12);
  await expect(model).toContainText(new RegExp(`most ${Math.max(...counts)} in one twelfth of the session`));
  const triage = card(page, "triage-agent");
  await expect(triage).toContainText("Agent for dev.017@corp.example · MCP session");
  await expect(triage).toContainText("Public entrance");
  await expect(triage).toContainText("Declared platform: claude-ai");
  const tools = card(page, "release-bot", "MCP session");
  for (const w of ["1 call masked", "1 call withheld", "1 call with an injection found", "1 call compressed"]) await expect(tools).toContainText(w);
  await expect(model).not.toContainText("masked"); // no guard record, no badge
  await expect(card(page, "dev.042@corp.example", "Codex session")).toContainText("Person · Codex session");
});

test("an older API without the card fields still gives readable cards", async ({ page }) => {
  await open(page, { old: true });
  await expect(cards(page)).toHaveCount(6);
  const model = card(page, "release-bot", "Client session");
  await expect(model).toContainText("Agent · Client session");
  await expect(model).toContainText(/Tokens[\d,]+Outcome/); // one number, no split
  await expect(model).not.toContainText(" in · ");
  await expect(model).not.toContainText("entrance");
  await expect(page.getByTestId("spark")).toHaveCount(0);
});

test("text of the program, platform and person fields is shown as text; an unknown program word is not shown", async ({ page }) => {
  await open(page, { evil: true });
  const c = card(page, "release-bot", "Client session");
  await expect(c).toContainText("Declared platform: <img src=x onerror=window.__xss=1>");
  await expect(c).toContainText("Agent for <b>x</b>@corp.example");
  await expect(c).not.toContainText("script");
  expect(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss)).toBeUndefined();
  await expect(page.locator("img[src='x']")).toHaveCount(0);
});

test("the cards with the new fields have no axe violations, light, dark and 390 px", async ({ page }) => {
  await open(page);
  await expect(cards(page)).toHaveCount(6);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.setViewportSize(PHONE);
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});
