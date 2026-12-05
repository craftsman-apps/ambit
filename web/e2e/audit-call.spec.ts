import { expect, test, type Page, type Route } from "@playwright/test";

// The Audit call panel (#480): a row is one line, a click opens the panel (?call=<call ID>) with every fact of the call, and
// the address round-trips. Every API answer is a mock (page.route) and the clock is fixed: run it against `npm run dev` with
// AMBIT_URL=http://localhost:5173 (by file path only). Against a console (make test-ui) it first signs in as the bootstrap admin.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
const NOW = new Date("2026-12-04T10:00:00Z");

const base = { email: "user01@example.com", route: "ambit/llm", method: "", server: "", tool: "", model: "", status: "200", error: "", inputTokens: 0, outputTokens: 0, router: "", label: "", labelReason: "" };
const llm = { ...base, time: "2026-12-04T09:58:00Z", callId: "call-llm", model: "z-ai/glm-5.3", inputTokens: 120, outputTokens: 40, keyId: "aaaaaaaaaaaa", identity: "key", path: "/v1/chat/completions", ingress: "private" };
const mcp = { ...base, time: "2026-12-04T09:57:00Z", callId: "call-mcp", route: "ambit/mcp", method: "tools/call", server: "github", tool: "create_issue", identity: "jwt", ingress: "public",
  injection: { action: "masked", mode: "mask", rules: ["chatml-marker", "ignore-previous-instructions"] },
  compression: { mode: "shorten", bytesIn: 38093, bytesOut: 10035, match: "call-id", parts: [{ part: 0, type: "logs", bytesIn: 38093, bytesOut: 10035, omitted: 14 }] } };
const denied = { ...base, time: "2026-12-04T09:56:00Z", callId: "call-denied", route: "ambit/mcp", method: "tools/call", server: "github", tool: "delete_repo", status: "403", error: "authorization denied for tool delete_repo",
  accessMode: "audit", mark: "refuse:tool", rulesVersion: "3f9a1c2b7d10", outcome: "would-refuse", identity: "jwt" };
const agent = { ...base, time: "2026-12-04T09:55:00Z", callId: "call-agent", route: "ambit/mcp", method: "tools/call", server: "crm", tool: "read_contact", identity: "key", keyId: "bbbbbbbbbbbb",
  agent: "grok-bot-x7k2pq", agentMode: "person", agentOwnerAtIssue: "user09@example.com", agentOwnerNow: "user02@example.com", platformDeclared: "grok", ingress: "public" };
const noId = { ...base, time: "2026-12-04T09:54:00.123456789Z", model: "mock/echo", status: "429", error: "rate limit exceeded", identity: "jwt" }; // an LLM call has no call ID: it is named by its time
// #564: why the gateway refused a call, the Budget limit of a 429, and the key of a stopped agent
const noRule = { ...base, time: "2026-12-04T09:53:00Z", callId: "call-no-rule", model: "gpt-4o", status: "403", identity: "key", keyId: "aaaaaaaaaaaa", refusal: "no-rule", path: "/v1/chat/completions", ingress: "private" };
const limited = { ...base, time: "2026-12-04T09:52:00Z", callId: "call-limit", model: "mock/echo", status: "429", identity: "jwt", limit: "group:dollars:day", limitGroup: "eng", path: "/v1/chat/completions" };
const deletedKey = { ...base, time: "2026-12-04T09:51:00Z", callId: "call-deleted", route: "ambit/mcp", email: "", status: "403", identity: "invalid key", clientAddress: "10.0.0.7", path: "/mcp",
  refusal: "invalid-key", keyPrefix: "ambit_ab12", keyAgent: "grok-bot-x7k2pq" };
const all = [llm, mcp, denied, agent, noId, noRule, limited, deletedKey];

type Seen = URLSearchParams[];
// A time as nanoseconds since the epoch, like the API's window: [from, to) holds one nanosecond.
const ns = (t: string) => BigInt(Math.floor(Date.parse(t) / 1000)) * 1_000_000_000n + BigInt((/\.(\d+)/.exec(t)?.[1] ?? "").padEnd(9, "0"));
async function setup(page: Page, o: { seen?: Seen; byCall?: (q: URLSearchParams) => { status?: number; body: unknown; delay?: number } } = {}) {
  await page.clock.setFixedTime(NOW);
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", (r) => json(r, []));
  await page.route("**/api/me", (r) => json(r, { email: "user10@example.com", name: "User10", role: "admin", bootstrap: false }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/config", (r) => json(r, { mode: "direct", accessMode: "enforce" }));
  await page.route("**/api/admin/keys", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/models", (r) => json(r, [{ name: "z-ai-glm-5-3", displayName: "GLM 5.3", model: "z-ai/glm-5.3", provider: "Openrouter", allowedGroups: [], allowedUsers: [], allSignedIn: true, ready: "True", message: "", price: null, keySecret: "", consoleKey: true }]));
  await page.route("**/api/audit?*", async (r) => {
    const q = new URL(r.request().url()).searchParams;
    o.seen?.push(q);
    const one = q.get("call");
    if (one || q.get("limit") === "100" && q.get("from")?.includes("T")) { // the panel reads one call: by its ID, or by the millisecond of its time
      const x = o.byCall?.(q);
      if (x?.delay) await new Promise((res) => setTimeout(res, x.delay));
      if (x) return json(r, x.body, x.status ?? 200);
      const c = one ? all.filter((a) => a.callId === one) : all.filter((a) => ns(a.time) >= ns(q.get("from")!) && ns(a.time) < ns(q.get("to")!));
      return json(r, { calls: c, total: c.length, limit: 1, offset: 0, limited: false });
    }
    return json(r, { calls: all, total: all.length, limit: 100, offset: 0, limited: false });
  });
}

test.use({ viewport: { width: 1280, height: 900 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
});

async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png`, fullPage: true });
}
const panel = (page: Page) => page.locator("[data-quick-look]");
const rowOf = (page: Page, id: string) => page.locator(`[data-row="${id}"]`);
const noIdKey = "at-" + noId.time;

test("every row is one line, and a row click opens the panel with the call ID in the address", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await expect(page.getByTestId("audit-row")).toHaveCount(8);
  const h = await page.getByTestId("audit-row").evaluateAll((rows) => rows.map((r) => r.getBoundingClientRect().height));
  expect(Math.max(...h) - Math.min(...h)).toBeLessThan(4); // a call with an agent, an injection finding and a compression has the height of the plainest one
  await rowOf(page, "call-llm").locator("td").first().click();
  await expect(page).toHaveURL(/call=call-llm/);
  await expect(panel(page)).toBeVisible();
  await page.goBack();
  await expect(panel(page)).toHaveCount(0);
});

test("an LLM call: time, who, entrance, model (a link), key, tokens, outcome", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-llm");
  const p = panel(page);
  await expect(p.getByRole("heading", { level: 2 })).toHaveText("LLM request");
  await expect(p).toContainText("2026-12-04 09:58:00");
  await expect(p).toContainText("user01@example.com");
  await expect(p).toContainText("Private");
  await expect(p).toContainText("120 in / 40 out");
  await expect(p).toContainText("key ID aaaaaaaaaaaa");
  await expect(p).toContainText("OK (200)");
  await expect(p.getByRole("link", { name: "z-ai/glm-5.3" })).toHaveAttribute("href", "/models/z-ai-glm-5-3");
  await expect(p.getByRole("link", { name: /Open full page/ })).toHaveCount(0);
  await expect(page.getByRole("heading", { level: 1 })).toHaveCount(1);
});

test("an MCP call: the server is a link; the injection rules and the compression lines are there", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-mcp");
  const p = panel(page);
  await expect(p).toContainText("tools/call · create_issue");
  await expect(p.getByRole("link", { name: "github" })).toHaveAttribute("href", "/servers/github");
  await expect(p).toContainText("Public");
  await expect(p.getByTestId("injection-tag")).toHaveText("injection masked");
  await expect(p.getByTestId("injection-rules")).toHaveText("Rules: chatml-marker, ignore-previous-instructions");
  await expect(p.getByTestId("compression-tag")).toHaveText("shortened");
  await expect(p).toContainText("Result shortened: 37.2 KB → 9.8 KB (shorten, logs, 14 parts left out)");
  await snap(page, "audit-call");
});

test("a refused call: the reason, the audit-only verdict and the rules version", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-denied");
  const p = panel(page);
  await expect(p.getByTestId("problems")).toContainText("Reason: authorization denied for tool delete_repo");
  await expect(p).toContainText("Would be refused");
  await expect(p).toContainText("refuse:tool (rules version 3f9a1c2b7d10)");
});

test("a refused call says why: the reason, the Budget limit of a 429, and the agent of a deleted key", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-no-rule");
  const fact = (label: string) => panel(page).getByText(label, { exact: true }).locator("xpath=following-sibling::dd[1]");
  await expect(fact("Why refused")).toHaveText("No access rule lets this person use the model, server or tool");
  await expect(panel(page)).toContainText("Refused by policy");
  await snap(page, "audit-call-refused");
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-limit");
  await expect(fact("Which limit")).toHaveText("The group's dollars limit per day (group eng)");
  await expect(panel(page)).toContainText("Refused by policy");
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-deleted");
  await expect(fact("Why refused")).toHaveText("The key was not valid: it is unknown, deleted, revoked or expired");
  await expect(fact("The key")).toHaveText("starts with ambit_ab12; probably a key of agent grok-bot-x7k2pq that a stop deleted (the first 10 characters match, which is not proof)");
  await expect(panel(page)).not.toContainText("ambit_ab12" + "x");
});

test("an agent call: the agent, its mode, the declared platform, and the owner then and now", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-agent");
  const p = panel(page);
  await expect(p).toContainText("Agent grok-bot-x7k2pq (person mode)");
  await expect(p).toContainText("Grok Bot");
  await expect(p.getByText("Owner when the key was made").locator("xpath=following-sibling::dd[1]")).toHaveText("user09@example.com");
  await expect(p.getByText("Owner now").locator("xpath=following-sibling::dd[1]")).toHaveText("user02@example.com");
});

test("a call that is not on the page is read by its ID; the request names the call and the period", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen });
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-denied");
  await expect(panel(page)).toContainText("delete_repo");
  const q = seen.find((s) => s.get("call"))!;
  expect([q.get("call"), q.get("from"), q.get("to"), q.get("limit")]).toEqual(["call-denied", "2026-12-03", "2026-12-05", "1"]);
});

test("a call with no call ID is named by its time: its row opens the panel, and so does a link to it", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen });
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await rowOf(page, noIdKey).locator("td").first().click();
  await expect(page).toHaveURL(/call=at-2026-12-04T09/);
  await expect(panel(page)).toContainText("Reason: rate limit exceeded");
  await expect(panel(page)).toContainText("2026-12-04 09:54:00.123456789"); // the name of a call with no call ID: its time, to the nanosecond
  await expect(panel(page)).not.toContainText("no call ID");
  await page.goto(`/audit?from=2026-12-03&to=2026-12-04&call=${noIdKey}`); // a link: the call is read by the millisecond of its time
  await expect(panel(page)).toContainText("Reason: rate limit exceeded");
});

test("calls with no call ID in one millisecond are told apart by the nanosecond; two with the same nanosecond are both shown (#555)", async ({ page }) => {
  const a = { ...noId, time: "2026-12-04T09:54:00.123456789Z", error: "first" };
  const b = { ...noId, time: "2026-12-04T09:54:00.123999999Z", error: "second" }; // the same millisecond, another nanosecond
  const c1 = { ...noId, time: "2026-12-04T09:55:00.5Z", error: "twin one" }, c2 = { ...noId, time: "2026-12-04T09:55:00.5Z", error: "twin two", status: "403" };
  const seen: Seen = [];
  await setup(page, { seen, byCall: (q) => ({ body: { calls: [a, b, c1, c2].filter((x) => ns(x.time) >= ns(q.get("from")!) && ns(x.time) < ns(q.get("to")!)), total: 0, limit: 100, offset: 0, limited: false } }) });
  await page.goto(`/audit?from=2026-12-03&to=2026-12-04&call=at-${b.time}`);
  await expect(panel(page)).toContainText("Reason: second");
  await expect(panel(page)).not.toContainText("Reason: first");
  expect(seen.some((q) => q.get("from") === "2026-12-04T09:54:00.123999999Z" && q.get("to") === "2026-12-04T09:54:00.124000000Z")).toBe(true); // the API is asked for that one nanosecond
  await expect(panel(page)).toContainText("2026-12-04 09:54:00.123999999");
  await expect(page.getByTestId("same-time-note")).toHaveCount(0);
  await page.goto(`/audit?from=2026-12-03&to=2026-12-04&call=at-${a.time}`);
  await expect(panel(page)).toContainText("Reason: first");
  await expect(panel(page)).not.toContainText("Reason: second");
  await page.goto(`/audit?from=2026-12-03&to=2026-12-04&call=at-${c1.time}`);
  await expect(page.getByTestId("same-time-note")).toContainText("2 calls have no call ID and the same time, to the nanosecond. All 2 are shown.");
  await expect(panel(page)).toContainText("Reason: twin one");
  await expect(panel(page)).toContainText("Reason: twin two");
  await expect(page.getByTestId("same-time-call")).toHaveCount(1); // the second call has its own line; the first has the header
  await expect(panel(page)).toContainText("2026-12-04 09:55:00.500000000"); // a time the API wrote short is padded to nine digits
});

test("a row named by its time is read again when it is opened, so a twin with the same time is shown too", async ({ page }) => {
  const c1 = { ...noId, time: "2026-12-04T09:54:00.123456789Z", error: "twin one" }, c2 = { ...noId, time: "2026-12-04T09:54:00.123456789Z", error: "twin two" };
  await setup(page, { byCall: (q) => q.get("from")?.includes("T") ? { body: { calls: [c1, c2], total: 2, limit: 100, offset: 0, limited: false } } : undefined as never });
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await rowOf(page, noIdKey).locator("td").first().click();
  await expect(page.getByTestId("same-time-note")).toBeVisible();
  await expect(panel(page)).toContainText("Reason: twin two");
});

test("a row with a call ID is opened with the keyboard; Esc closes the panel", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await rowOf(page, "call-llm").focus();
  await page.keyboard.press("Enter");
  await expect(panel(page)).toBeVisible();
  await expect(panel(page).getByRole("heading", { level: 2 })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
  await expect(rowOf(page, "call-llm")).toBeFocused();
});

test("opening the panel keeps the form the person is editing", async ({ page }) => {
  await setup(page);
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await page.locator("#audit-tool").fill("half-typed");
  await rowOf(page, "call-llm").locator("td").first().click();
  await expect(panel(page)).toBeVisible();
  await expect(page.locator("#audit-tool")).toHaveValue("half-typed");
});

test("states: loading, not found, error with Retry", async ({ page }) => {
  let fail = true;
  await setup(page, { byCall: (q) => !q.get("call") ? { body: { calls: [] } } : q.get("call") === "call-gone" ? { body: { calls: [], total: 0, limited: false } }
    : q.get("call") === "call-slow" ? { body: { calls: [{ ...llm, callId: "call-slow" }] }, delay: 800 }
    : fail ? { status: 502, body: { error: "the audit store did not answer" } } : { body: { calls: [{ ...llm, callId: "call-error" }] } } });
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-slow");
  await expect(panel(page).getByRole("status", { name: "Loading" })).toBeVisible();
  await expect(panel(page)).toContainText("LLM request");
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-gone");
  await expect(panel(page).getByRole("alert")).toContainText("No call with this ID is in the period of this search");
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=at-2026-12-04T08:00:00Z");
  await expect(panel(page).getByRole("alert")).toContainText("No call at this time was found.");
  await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-error");
  await expect(panel(page).getByRole("alert")).toContainText("the audit store did not answer");
  fail = false;
  await panel(page).getByRole("button", { name: "Retry" }).click();
  await expect(panel(page)).toContainText("LLM request");
});

test("a key in the call address is dropped and never sent", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen });
  await page.goto("/audit?call=ambit_" + "Q".repeat(43));
  await expect(page.getByTestId("bad-key")).toBeVisible();
  expect(seen.every((s) => !(s.get("call") ?? "").includes("ambit_"))).toBe(true);
});

test.describe("phone width", () => {
  test.use({ viewport: { width: 390, height: 800 } });
  test("the panel is under the list and the page does not scroll sideways", async ({ page }) => {
    await setup(page);
    await page.goto("/audit?from=2026-12-03&to=2026-12-04&call=call-mcp");
    await expect(panel(page)).toContainText("create_issue");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
  });
});
