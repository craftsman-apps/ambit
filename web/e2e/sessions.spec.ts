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
  await expect(page.getByRole("alert")).toHaveText(/Only admins can see the sessions\./);
  await expect(cards(page)).toHaveCount(0);
  await expect(page.getByText("release-bot")).toHaveCount(0);
});
test("a person who is not an admin sees no data and sends no request for it", async ({ page }) => {
  const seen = await open(page, { me: { email: "u@example.com", name: "u", role: "viewer", groups: [], bootstrap: false } });
  await expect(page.getByTestId("sessions-forbidden")).toHaveText("Only admins can see the sessions.");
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

// ---- The Tool health and Most refused cards (0.8.0, P4) ----
// With the base world of sessions-mock.ts (the 7th of December; the mock's "today" is the 8th, so Last 24 hours is the 7th and the 8th):
//   Tool health: github · get_file (32 calls, 1 failed, 1 over 2 s), github · create_pull_request (1 call, failed, over 2 s). 7 tools, 75 calls, 2 failed.
//   Most refused: openai/gpt-4.1-mini budget-limit (5 refusals, 1 person, 2 sessions), linear · create_issue no-rule (1, 0, 1), postgres-ro · query, no reason (1, 0, 1).
const thCard = (page: Page) => page.getByTestId("tool-health");
const mrCard = (page: Page) => page.getByTestId("most-refused");
const KNOWN = {
  servers: [{ name: "linear", displayName: "Linear", tools: [{ name: "create_issue" }, { name: "get_issue" }], rules: [], changedTools: [] }],
  models: [{ name: "gpt-4-1-mini", displayName: "GPT 4.1 mini", model: "openai/gpt-4.1-mini", provider: "openai", allowedGroups: [], allowedUsers: [], allSignedIn: true, ready: "True", message: "", price: null }],
};

test("tool health: failed, refused and slow shares with a bar and the exact number, days named, and one call is not 100 %", async ({ page }) => {
  const seen = await open(page);
  await expect(page.getByTestId("tool-health-rows")).toBeVisible();
  expect(seen).toContain("/api/sessions/tool-health?period=24h");
  await expect(page.getByTestId("tool-health-days")).toHaveText("2026-12-07 to 2026-12-08 (UTC days)");
  const rows = thCard(page).getByTestId("tool-health-row");
  await expect(rows).toHaveCount(2);
  const files = rows.nth(0), pr = rows.nth(1);
  await expect(files).toContainText("github · get_file");
  await expect(files).toContainText("32"); // calls
  await expect(files).toContainText("1 of 32 (3.1 %)"); // failed share, with the count
  await expect(files).toContainText("1 person with a failed call");
  await expect(pr).toContainText("github · create_pull_request");
  await expect(pr.getByText("1 of 1", { exact: true })).toHaveCount(2); // failed and over 2 s: one call is the exact number
  await expect(pr).not.toContainText("100 %");
  await expect(pr).toContainText("0 people with a failed call");
  // every number has a bar whose label holds the same number
  await expect(files.getByRole("img")).toHaveCount(5);
  await expect(files.getByRole("img", { name: /^Calls: 32, scale 32$/ })).toBeVisible();
  await expect(files.getByRole("img", { name: /^Failed: 1 of 32 \(3\.1 %\) of the calls, scale 3\.1 %$/ })).toBeVisible();
  // failed is pale amber and refused pale red, both with their word; the caption says the days are whole UTC days
  await expect(files.locator("i.viz-warn")).toHaveCount(1);
  await expect(files.getByText("Failed", { exact: true })).toBeVisible();
  await expect(files.getByText("Refused", { exact: true })).toBeVisible();
  await expect(page.getByTestId("tool-health-note")).toContainText("75 tool calls to 7 tools, 2 failed. Days are whole UTC days: Last 24 hours is yesterday and today.");
  await expect(page.getByTestId("tool-health-people")).toHaveCount(2);
  await expect(page.getByTestId("tool-health-people").first()).toHaveAttribute("title", "People with at least one failed call to this tool in these days, counted by email, or by the token's subject when a call has no email. Most refused counts people by the same rule.");
});

test("tool health: a row opens the sessions with a failed call to the tool, for the days of the card, and the same sessions are listed", async ({ page }) => {
  const seen = await open(page);
  await thCard(page).getByRole("link", { name: "github · get_file" }).click();
  await expect.poll(() => lastList(seen)).toContain("outcome=failed");
  const u = new URL(page.url());
  expect(Object.fromEntries(u.searchParams)).toMatchObject({ outcome: "failed", server: "github", tool: "get_file", from: "2026-12-07", to: "2026-12-09" });
  expect(lastList(seen)).toBe("/api/sessions?by=agent-run&outcome=failed&limit=50&offset=0&from=2026-12-07&to=2026-12-09&server=github&tool=get_file");
  await expect(cards(page)).toHaveCount(1); // the triage agent's session has the failed call
  await expect(page.getByTestId("sessions-active-filter")).toContainText("with a failed call (server github, tool get_file) · 2026-12-07 to 2026-12-08 (UTC days)");
  await expect(page.getByLabel("Period")).toHaveValue("days");
  // the cards count the same days, and Show all sessions clears the filter
  expect(seen).toContain("/api/sessions/tool-health?from=2026-12-07&to=2026-12-09");
  await page.getByRole("button", { name: "Show all sessions" }).click();
  await expect(cards(page)).toHaveCount(6);
  await expect(page.getByTestId("sessions-active-filter")).toHaveCount(0);
  await expect(page).toHaveURL(/\/sessions$/);
  // a reload keeps the filter of an address
  await page.goto("/sessions?outcome=failed&server=github&tool=get_file&from=2026-12-07&to=2026-12-09");
  await expect(cards(page)).toHaveCount(1);
});

test("tool health: the empty state, the error state with Retry, and the period of the page", async ({ page }) => {
  await open(page, { thEmpty: true });
  await expect(page.getByTestId("tool-health-empty")).toHaveText("No failed or slow calls in this period.");
  const seen = await open(page, { thStatus: 502 });
  await expect(thCard(page).getByRole("alert")).toContainText("The audit store did not answer");
  await expect(thCard(page).getByRole("button", { name: "Retry" })).toBeVisible();
  await expect(cards(page)).toHaveCount(6); // the list does not depend on the card
  await page.getByLabel("Period").selectOption("7d");
  await expect.poll(() => seen.filter((u) => u.startsWith("/api/sessions/tool-health")).pop()).toBe("/api/sessions/tool-health?period=7d");
});

test("most refused: rows with their reason in Audit's words, people, sessions, and a bar for each number", async ({ page }) => {
  const seen = await open(page);
  const rows = mrCard(page).getByTestId("most-refused-row");
  await expect(rows).toHaveCount(3);
  expect(seen).toContain("/api/sessions/most-refused?period=24h");
  await expect(rows).toHaveCount(3);
  const model = rows.nth(0), linear = rows.nth(1), pg = rows.nth(2);
  await expect(model).toContainText("openai/gpt-4.1-mini");
  await expect(model.getByTestId("most-refused-reason")).toHaveText("A Budget limit was reached");
  await expect(model.getByRole("img", { name: "5 refused calls, scale 5" })).toBeVisible();
  await expect(model.getByRole("img", { name: "1 person, scale 1" })).toBeVisible();
  await expect(model.getByRole("img", { name: "2 sessions, scale 2" })).toBeVisible();
  await expect(model.locator("i.viz-bad")).toHaveCount(1); // refused is pale red, and the word "Refused calls" is there
  await expect(model.getByText("Refused calls", { exact: true })).toBeVisible();
  await expect(linear).toContainText("linear · create_issue");
  await expect(linear.getByTestId("most-refused-reason")).toHaveText("No access rule lets this person use the model, server or tool"); // the words of Audit
  await expect(pg.getByTestId("most-refused-reason")).toHaveText("No reason was recorded");
  await expect(mrCard(page)).toContainText("A refused call that names no model, server or tool is not listed.");
  await expect(page.getByTestId("most-refused-days")).toHaveText("2026-12-07 to 2026-12-08 (UTC days)");
});

test("most refused: a row opens a list with the same number of sessions as the row says", async ({ page }) => {
  const seen = await open(page);
  const model = mrCard(page).getByTestId("most-refused-row").nth(0);
  await model.getByRole("link", { name: "openai/gpt-4.1-mini" }).click();
  await expect.poll(() => lastList(seen)).toContain("model=openai%2Fgpt-4.1-mini");
  expect(lastList(seen)).toBe("/api/sessions?by=agent-run&outcome=refused&limit=50&offset=0&from=2026-12-07&to=2026-12-09&model=openai%2Fgpt-4.1-mini&reason=budget-limit");
  await expect(cards(page)).toHaveCount(2); // the row said 2 sessions
  await expect(page.getByTestId("sessions-count")).toContainText("2 sessions on this page");
  await expect(page.getByTestId("sessions-active-filter")).toContainText("with a refused call (model openai/gpt-4.1-mini, reason budget-limit)");
  // a row with no reason opens the list with reason=none, and shows its one session
  await open(page);
  await mrCard(page).getByRole("link", { name: "postgres-ro · query" }).click();
  await expect.poll(() => new URL(page.url()).searchParams.get("reason")).toBe("none");
  await expect(cards(page)).toHaveCount(1);
});

test("most refused: Add a rule opens the form with the server and exactly that tool; Request this app for a server Ambit does not have; no button for an unknown model", async ({ page }) => {
  await open(page, { ...KNOWN });
  const linear = mrCard(page).getByTestId("most-refused-row").filter({ hasText: "linear · create_issue" });
  await expect(linear.getByRole("link", { name: "Add a rule" })).toBeVisible();
  await expect(linear.getByRole("link", { name: "Request this app" })).toHaveCount(0);
  const pg = mrCard(page).getByTestId("most-refused-row").filter({ hasText: "postgres-ro · query" });
  await expect(pg.getByRole("link", { name: "Request this app" })).toBeVisible(); // the server is not in Ambit
  await expect(pg.getByRole("link", { name: "Add a rule" })).toHaveCount(0);
  const model = mrCard(page).getByTestId("most-refused-row").filter({ hasText: "openai/gpt-4.1-mini" });
  await expect(model).toContainText("A Budget limit was reached");
  await expect(model.getByRole("link", { name: "Add a rule" })).toHaveCount(0); // an access rule does not change a Budget stop
  await linear.getByRole("link", { name: "Add a rule" }).click();
  await expect(page).toHaveURL(/\/access-rules\/new\?server=linear&tool=create_issue$/);
  await expect(page.locator("#server-linear")).toBeChecked();
  await expect(page.locator("#server-linear-some")).toBeChecked(); // only these tools, not all tools of the server
  await expect(page.locator("#server-linear-all")).not.toBeChecked();
  await expect(page.locator("#tool-linear-create_issue")).toBeChecked();
  await expect(page.locator("#tool-linear-get_issue")).not.toBeChecked();
  await page.goBack();
  await mrCard(page).getByTestId("most-refused-row").filter({ hasText: "postgres-ro · query" }).getByRole("link", { name: "Request this app" }).click();
  await expect(page).toHaveURL(/\/servers\/new\?how=request&name=postgres-ro$/); // the form starts with the name of the row
  // a Model that Ambit does not have gets no button (the lists are empty here)
  await open(page);
  await expect(mrCard(page).getByRole("link", { name: "Add a rule" })).toHaveCount(0);
});

// ---- 0.8.2: the period that was chosen, and the Model of a Most refused row ----

test("Show all sessions returns to the period that was chosen before a row of Tool health or Most refused was opened (#799)", async ({ page }) => {
  await open(page, {}, "/sessions?period=7d");
  await expect(page.getByLabel("Period")).toHaveValue("7d");
  await thCard(page).getByRole("link", { name: "github · get_file" }).click();
  await expect(page.getByTestId("sessions-active-filter")).toBeVisible();
  await expect(page.getByLabel("Period")).toHaveValue("days");
  expect(Object.fromEntries(new URL(page.url()).searchParams)).toMatchObject({ period: "7d", from: "2026-12-02", to: "2026-12-09" }); // the days of the 7-day card
  await page.getByRole("button", { name: "Show all sessions" }).click();
  await expect(page.getByTestId("sessions-active-filter")).toHaveCount(0);
  await expect(page.getByLabel("Period")).toHaveValue("7d");
  await expect(page).toHaveURL(/\/sessions\?period=7d$/);
  // the same for a Most refused row
  await mrCard(page).getByRole("link", { name: "postgres-ro · query" }).click();
  await expect(page.getByTestId("sessions-active-filter")).toBeVisible();
  await page.getByRole("button", { name: "Show all sessions" }).click();
  await expect(page.getByLabel("Period")).toHaveValue("7d");
  // and for Last 30 days
  await page.getByLabel("Period").selectOption("30d");
  await thCard(page).getByRole("link", { name: "github · get_file" }).click();
  await page.getByRole("button", { name: "Show all sessions" }).click();
  await expect(page.getByLabel("Period")).toHaveValue("30d");
});

test("with no period chosen, Show all sessions still shows Last 24 hours; the address does not carry the default period", async ({ page }) => {
  await open(page);
  await thCard(page).getByRole("link", { name: "github · get_file" }).click();
  expect(new URL(page.url()).searchParams.has("period")).toBe(false);
  await page.getByRole("button", { name: "Show all sessions" }).click();
  await expect(page.getByLabel("Period")).toHaveValue("24h");
  await expect(page).toHaveURL(/\/sessions$/);
  await mrCard(page).getByRole("link", { name: "postgres-ro · query" }).click();
  expect(new URL(page.url()).searchParams.has("period")).toBe(false);
  await page.getByRole("button", { name: "Show all sessions" }).click();
  await expect(page.getByLabel("Period")).toHaveValue("24h");
});

// A Most refused row for a Model, with a reason that an access rule can fix (the made-up sessions only refuse a Model for a Budget limit).
const modelRow = (model: string) => ({ target: "model", server: "", tool: "", model, reason: "no-rule", refused: 3, people: 2, sessions: 2,
  address: `/sessions?from=2026-12-07&model=${encodeURIComponent(model)}&outcome=refused&reason=no-rule&to=2026-12-09` });
const twin = (name: string) => ({ name, displayName: name, model: "openai/gpt-4.1", provider: "openai", allowedGroups: [], allowedUsers: [], allSignedIn: true, ready: "True", message: "", price: null });

async function openWithModelRow(page: Page, row: string, models: object[]) {
  await page.setViewportSize({ width: 1280, height: 1000 });
  await mockSessions(page, { servers: [], models });
  await page.route(/\/api\/sessions\/most-refused/, (route) => route.fulfill({ status: 200, contentType: "application/json",
    body: JSON.stringify({ from: "2026-12-07T00:00:00Z", to: "2026-12-09T00:00:00Z", days: 2, since: "2026-11-10T00:00:00Z", filling: false, top: 10, refused: 3, rows: [modelRow(row)] }) }));
  await page.goto("/sessions");
  await expect(mrCard(page).getByTestId("most-refused-row")).toHaveCount(1);
}

test("most refused: two Models use the provider model of a row that names neither: Add a rule opens the form with no Model chosen (#797)", async ({ page }) => {
  await openWithModelRow(page, "openai/gpt-4.1", [twin("budget-a"), twin("budget-b")]);
  const add = mrCard(page).getByRole("link", { name: "Add a rule" });
  await expect(add).toBeVisible(); // the person chooses the Model in the form
  await add.click();
  await expect(page).toHaveURL(/\/access-rules\/new$/);
  await expect(page.locator("#model-budget-a")).not.toBeChecked(); // both Models are listed, and neither is chosen
  await expect(page.locator("#model-budget-b")).not.toBeChecked();
});

test("most refused: a Model that Ambit does not have gets no Add a rule, also when the reason is a missing rule", async ({ page }) => {
  await openWithModelRow(page, "openai/gpt-4.1", [twin("other")].map((m) => ({ ...m, model: "anthropic/claude" })));
  await expect(mrCard(page).getByTestId("most-refused-row")).toContainText("openai/gpt-4.1");
  await expect(mrCard(page).getByRole("link", { name: "Add a rule" })).toHaveCount(0);
});

test("most refused: one Model has the provider model of the row: Add a rule opens the form with that Model; a row that names a Model exactly opens that Model", async ({ page }) => {
  await openWithModelRow(page, "openai/gpt-4.1", [twin("budget-a")]);
  await mrCard(page).getByRole("link", { name: "Add a rule" }).click();
  await expect(page).toHaveURL(/\/access-rules\/new\?model=budget-a$/);
  await expect(page.locator("#model-budget-a")).toBeChecked();
  await openWithModelRow(page, "budget-b", [twin("budget-a"), twin("budget-b")]);
  await mrCard(page).getByRole("link", { name: "Add a rule" }).click();
  await expect(page).toHaveURL(/\/access-rules\/new\?model=budget-b$/);
  await expect(page.locator("#model-budget-b")).toBeChecked();
  await expect(page.locator("#model-budget-a")).not.toBeChecked();
});

test("the cards are for admins: a viewer and an approver see no card and no request is sent for them", async ({ page }) => {
  for (const role of ["viewer", "approver"]) {
    const seen = await open(page, { me: { email: "u@example.com", name: "u", role, groups: [], bootstrap: false } });
    await expect(page.getByTestId("sessions-forbidden")).toBeVisible();
    await expect(thCard(page)).toHaveCount(0);
    await expect(mrCard(page)).toHaveCount(0);
    await expect(page.getByRole("link", { name: /Add a rule|Request this app/ })).toHaveCount(0);
    expect(seen.filter((u) => u.startsWith("/api/sessions"))).toEqual([]);
  }
});

test("most refused: empty state, error state with Retry, and the copy that is still running", async ({ page }) => {
  await open(page, { mrEmpty: true });
  await expect(page.getByTestId("most-refused-empty")).toHaveText("No refused calls in this period.");
  await open(page, { mrStatus: 503 });
  await expect(mrCard(page).getByRole("alert")).toContainText("Sessions are not ready yet");
  await expect(mrCard(page).getByRole("button", { name: "Retry" })).toBeVisible();
  await open(page, { filling: true });
  await expect(page.getByTestId("most-refused-filling")).toContainText("still being copied");
});

test("the cards show a tool or server name that holds HTML as text, and a name that looks like a key has no link", async ({ page }) => {
  const seen = await open(page, { evilCards: true });
  const name = "<b>srv2</b> · <img src=x onerror=window.__xss=2>";
  await expect(thCard(page).getByRole("link", { name })).toBeVisible();
  await expect(mrCard(page).getByRole("link", { name })).toBeVisible();
  await expect(page.locator("main img")).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss)).toBeUndefined();
  await expect(thCard(page)).toContainText("wiki2 · (hidden: looks like a key)");
  await expect(thCard(page)).toContainText("(not linked: the name looks like a key)");
  await expect(thCard(page)).not.toContainText("ambit_abcdefghijklmnopqrstuvwxyz");
  await expect(page.getByRole("link", { name: /ambit_/ })).toHaveCount(0);
  expect(seen.filter((u) => /ambit_[0-9A-Za-z]{10}/.test(u))).toEqual([]);
});

test("the cards at 390 px: no sideways scroll, and no axe violation in light, dark and wide", async ({ page }) => {
  await open(page, { ...KNOWN, evilCards: true }, "/sessions", PHONE);
  await expect(thCard(page).getByTestId("tool-health-row").first()).toBeVisible();
  await expect(mrCard(page).getByTestId("most-refused-row").first()).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
  for (const link of await mrCard(page).getByRole("link", { name: /Add a rule|Request this app/ }).all()) expect((await link.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.setViewportSize({ width: 1280, height: 1000 });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "light" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("most refused asks after the list has its answer, so the list is never the slower for it", async ({ page }) => {
  const seen = await open(page);
  await expect(mrCard(page).getByTestId("most-refused-row")).toHaveCount(3);
  const list = seen.findIndex((u) => u.startsWith("/api/sessions?") && !u.includes("format=csv"));
  const card = seen.findIndex((u) => u.startsWith("/api/sessions/most-refused"));
  expect(list).toBeGreaterThanOrEqual(0);
  expect(card).toBeGreaterThan(list);
});
