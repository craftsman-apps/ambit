import { readFileSync } from "node:fs";
import { expect, test, type Page, type Route } from "@playwright/test";

// Audit search (#480, #491): no email needed, filters, key picked by name, paging and the search in the address. Every
// API answer is a mock (page.route) and the clock is fixed, so this needs no data: it runs against `npm run dev` with
// AMBIT_URL=http://localhost:5173. Against a console (make test-ui) it first signs in as the bootstrap admin.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
const NOW = new Date("2026-12-04T10:00:00Z");

const call = (i: number, extra: Record<string, unknown> = {}) => ({
  time: new Date(NOW.getTime() - i * 60_000).toISOString(), email: "user01@example.com", route: "ambit/llm", method: "", server: "", tool: "", model: "mock/echo", status: "200", error: "",
  inputTokens: 10, outputTokens: 5, router: "", label: "", labelReason: "", callId: `call-${i}`, ...extra,
});
const keys = [
  { id: "aaaaaaaaaaaa", name: "laptop", prefix: "ambit_bQUr", owner: "user01@example.com" },
  { id: "bbbbbbbbbbbb", name: "ci", prefix: "ambit_x9Kp", owner: "svc-ci@svc.ambit.internal" },
  { id: "cccccccccccc", name: "laptop", prefix: "ambit_Zt3m", owner: "user02@example.com" },
];

type Seen = URLSearchParams[];
// total calls exist; the mock pages them like the console does.
async function setup(page: Page, o: { total?: number; noTotal?: boolean; seen?: Seen; calls?: (q: URLSearchParams) => Record<string, unknown>[] } = {}) {
  await page.clock.setFixedTime(NOW);
  const json = (route: Route, body: unknown) => route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  const total = o.total ?? 250;
  const countFails = o.noTotal === true;
  await page.route("**/api/**", (r) => json(r, []));
  await page.route("**/api/me", (r) => json(r, { email: "user10@example.com", name: "User10", role: "admin", bootstrap: false }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/config", (r) => json(r, { mode: "direct", accessMode: "enforce" }));
  await page.route("**/api/admin/keys", (r) => json(r, { settings: { enabled: true }, keys }));
  await page.route("**/api/audit?*", (r) => {
    const q = new URL(r.request().url()).searchParams;
    o.seen?.push(q);
    const off = Number(q.get("offset") ?? 0), lim = Number(q.get("limit") ?? 1000);
    const calls = o.calls ? o.calls(q) : Array.from({ length: Math.max(0, Math.min(lim, total - off)) }, (_, i) => call(off + i));
    const all = o.calls && o.total === undefined ? calls.length : total;
    return json(r, { calls, total: countFails ? null : all, limit: lim, offset: off, limited: off + calls.length < all });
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

const search = (page: Page) => page.getByRole("button", { name: "Search" }).click();

test("a search with no email lists all calls, 100 to a page, for yesterday and today", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen });
  await page.goto("/audit");
  await expect(page.locator("#audit-email")).not.toHaveAttribute("required", "");
  await expect(page.locator("#audit-from")).toHaveValue("2026-12-03");
  await expect(page.locator("#audit-to")).toHaveValue("2026-12-04");
  await search(page);
  await expect(page.getByTestId("audit-count")).toContainText("250 calls, showing 1–100.");
  await expect(page.getByRole("row")).toHaveCount(101); // the header and 100 calls
  const q = seen.at(-1)!;
  expect([q.get("email"), q.get("limit"), q.get("offset"), q.get("protocol"), q.get("from"), q.get("to")]).toEqual([null, "100", "0", "false", "2026-12-03", "2026-12-05"]);
});

test("each filter is sent under its name and kept in the address", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 3 });
  await page.goto("/audit");
  await page.locator("#audit-email").fill("user01@example.com");
  await page.locator("#audit-model").fill("mock/echo");
  await page.locator("#audit-server").fill("github");
  await page.locator("#audit-tool").fill("create_issue");
  await page.locator("#audit-outcome").selectOption("refused");
  await page.locator("#audit-key").selectOption({ label: "ci" });
  await page.locator("#audit-identity").selectOption("service-account");
  await page.locator("#audit-agent").fill("grok-bot-x7k2pq");
  await page.locator("#audit-ingress").selectOption("public");
  await page.locator("#audit-refusal").selectOption("no-rule");
  await search(page);
  await expect(page.getByTestId("audit-count")).toBeVisible();
  const q = seen.at(-1)!;
  expect(Object.fromEntries(["email", "model", "server", "tool", "outcome", "key", "identity", "agent", "ingress", "refusal"].map((k) => [k, q.get(k)]))).toEqual({
    email: "user01@example.com", model: "mock/echo", server: "github", tool: "create_issue", outcome: "refused", key: "bbbbbbbbbbbb", identity: "service-account", agent: "grok-bot-x7k2pq", ingress: "public", refusal: "no-rule" });
  const url = new URL(page.url());
  expect(Object.fromEntries(url.searchParams)).toMatchObject({ email: "user01@example.com", model: "mock/echo", server: "github", tool: "create_issue", outcome: "refused", key: "bbbbbbbbbbbb", identity: "service-account", agent: "grok-bot-x7k2pq", ingress: "public", refusal: "no-rule", from: "2026-12-03", to: "2026-12-04" });
});

test("the reason filter: any reason, or one code; an unknown code in the address is dropped", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 1 });
  await page.goto("/audit?refusal=agent-stopped&from=2026-12-03&to=2026-12-04");
  await expect(page.locator("#audit-refusal")).toHaveValue("agent-stopped");
  expect(seen.at(-1)!.get("refusal")).toBe("agent-stopped");
  await page.locator("#audit-refusal").selectOption("any");
  await search(page);
  await expect(page).toHaveURL(/refusal=any/);
  expect(seen.at(-1)!.get("refusal")).toBe("any");
  await page.goto("/audit?refusal=made-up&from=2026-12-03&to=2026-12-04");
  await expect(page.locator("#audit-refusal")).toHaveValue("");
  expect(seen.at(-1)!.get("refusal")).toBeNull();
});

test("the Key list shows names; the owner and prefix only tell apart the same name; no field takes a key", async ({ page }) => {
  await setup(page, { total: 1 });
  await page.goto("/audit");
  await expect(page.locator("#audit-key option")).toHaveCount(4);
  const options = await page.locator("#audit-key option").allTextContents();
  expect(options).toEqual(["Any key", "ci", "laptop (user01@example.com, ambit_bQUr)", "laptop (user02@example.com, ambit_Zt3m)"]);
  await expect(page.locator("#audit-key")).toHaveJSProperty("tagName", "SELECT"); // a list, not a text box
});

test("a key pasted into the address is not sent, is removed from the address and is not shown", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 1 });
  const secret = "ambit_" + "aB3dE5gH7j".repeat(4) + "xyz";
  await page.goto(`/audit?key=${secret}&model=mock%2Fecho`);
  await expect(page.getByTestId("bad-key")).toBeVisible();
  await expect(page.getByTestId("audit-count")).toBeVisible();
  expect(seen.length).toBeGreaterThan(0);
  for (const q of seen) { expect(q.get("key")).toBeNull(); expect(q.toString()).not.toContain("aB3dE5gH7j"); }
  expect(seen.at(-1)!.get("model")).toBe("mock/echo");
  await expect.poll(() => page.url()).not.toContain("aB3dE5gH7j");
  await expect(page.locator("body")).not.toContainText(secret);
  expect(await page.locator("#audit-key").inputValue()).toBe("");
});

test("pages: Next and Previous, the page in the address, and Back works", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen });
  await page.goto("/audit");
  await search(page);
  await expect(page.getByTestId("audit-page")).toHaveText("Page 1 of 3");
  await expect(page.getByRole("button", { name: "Previous" })).toBeDisabled();
  await page.getByRole("button", { name: "Next" }).click();
  await expect(page.getByTestId("audit-page")).toHaveText("Page 2 of 3");
  expect(seen.at(-1)!.get("offset")).toBe("100");
  expect(new URL(page.url()).searchParams.get("page")).toBe("2");
  await page.getByRole("button", { name: "Next" }).click();
  await expect(page.getByTestId("audit-page")).toHaveText("Page 3 of 3");
  await expect(page.getByTestId("audit-count")).toContainText("250 calls, showing 201–250.");
  await expect(page.getByRole("button", { name: "Next" })).toBeDisabled();
  await page.goBack();
  await expect(page.getByTestId("audit-page")).toHaveText("Page 2 of 3");
  await page.getByRole("button", { name: "Previous" }).click();
  await expect(page.getByTestId("audit-page")).toHaveText("Page 1 of 3");
});

test("an address opened in a new tab shows the same form and the same results", async ({ page, context }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 3 });
  await page.goto("/audit");
  await page.locator("#audit-model").fill("mock/echo");
  await page.locator("#audit-outcome").selectOption("failed");
  await page.locator("#audit-key").selectOption({ label: "ci" });
  await search(page);
  await expect(page.getByTestId("audit-count")).toBeVisible();
  const link = page.url();
  const other = await context.newPage();
  const seen2: Seen = [];
  await setup(other, { seen: seen2, total: 3 });
  await other.goto(link);
  await expect(other.locator("#audit-model")).toHaveValue("mock/echo");
  await expect(other.locator("#audit-outcome")).toHaveValue("failed");
  await expect(other.locator("#audit-key")).toHaveValue("bbbbbbbbbbbb");
  await expect(other.getByTestId("audit-count")).toBeVisible();
  expect(seen2.at(-1)!.toString()).toBe(seen.at(-1)!.toString());
});

test("Export CSV holds every page of the current filters, with the call ID", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 1200 });
  await page.goto("/audit?model=mock%2Fecho&from=2026-12-03&to=2026-12-04");
  await expect(page.getByTestId("audit-count")).toContainText("1,200 calls");
  const before = seen.length;
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  const lines = readFileSync(await download.path(), "utf8").trim().split("\n");
  expect(lines).toHaveLength(1201); // the header and 1,200 calls
  expect(lines[0].endsWith(",ingress,call_id,masked_places,withheld_reason,refusal,limit,limit_group,key_prefix,key_agent,person")).toBe(true); // the columns of #564 come last, with person appended in 0.9.0
  expect(lines[1].endsWith('"call-0","","","","","","","",""')).toBe(true); // masked_places and withheld_reason, then the five of #564, all empty here
  const exportQueries = seen.slice(before);
  expect(exportQueries.map((q) => [q.get("model"), q.get("limit"), q.get("offset")])).toEqual([["mock/echo", "1000", "0"], ["mock/echo", "1000", "1000"]]);
  expect(download.suggestedFilename()).toBe("audit-mock_echo-2026-12-03-2026-12-04.csv");
});

test("an empty answer names the filters; a key that is not in the list still shows its ID", async ({ page }) => {
  await setup(page, { total: 0 });
  await page.goto("/audit?server=github&tool=create_issue&key=zzzzzzzzzzzz&outcome=refused");
  await expect(page.getByText("No calls to the server github, of the tool create_issue, made with the key zzzzzzzzzzzz, with the outcome Refused by policy in this period.")).toBeVisible();
  await expect(page.locator("#audit-key")).toHaveValue("zzzzzzzzzzzz");
});

test("text that looks like a number or a key stays as typed; a pasted key is not kept in any field", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 1 });
  await page.goto("/audit?model=1e3&tool=null&to=2026-13-01&from=2026-12-03");
  await expect(page.getByTestId("audit-count")).toBeVisible();
  const q = seen.at(-1)!;
  expect([q.get("model"), q.get("tool")]).toEqual(["1e3", "null"]); // not 1000, and not dropped
  expect(q.get("to")).toBe("2026-12-05"); // an impossible date falls back to today
  const secret = "ambit_" + "aB3dE5gH7j".repeat(4) + "xyz";
  await page.locator("#audit-model").fill(secret);
  await expect(page.locator("#audit-model")).toHaveValue("1e3"); // not kept
  await expect(page.getByTestId("bad-key")).toBeVisible();
  await page.locator("#audit-email").fill(`x${secret}`);
  await expect(page.locator("#audit-email")).toHaveValue("");
  await page.goto(`/audit?server=${secret}`);
  await expect(page.locator("#audit-server")).toHaveValue("");
  for (const s2 of seen) expect(s2.toString()).not.toContain("aB3dE5gH7j");
});

test("a key pasted into the agent field or into any address value is dropped; links in the old quoted form still work", async ({ page }) => {
  const seen: Seen = [];
  await setup(page, { seen, total: 1 });
  const secret = "ambit_" + "aB3dE5gH7j".repeat(4) + "xyz";
  await page.goto("/audit?agent=true&from=2026-12-03&to=2026-12-04");
  await page.locator("#audit-agent").fill(secret.toLowerCase());
  await expect(page.locator("#audit-agent")).toHaveValue("true");
  await expect(page.getByTestId("bad-key")).toBeVisible();
  await page.goto(`/audit?model=${secret}&agent=%22true%22`); // %22true%22 is how the router once wrote an agent called true
  await expect(page.getByTestId("bad-key")).toBeVisible();
  await expect(page.locator("#audit-agent")).toHaveValue("true");
  await expect.poll(() => page.url()).not.toContain("aB3dE5gH7j");
  for (const q of seen) expect(q.toString()).not.toContain("aB3dE5gH7j");
});

test("a page past the last one still shows Previous; when the count fails the calls and the pages still work", async ({ page }) => {
  await setup(page, { total: 50 });
  await page.goto("/audit?page=2&from=2026-12-03&to=2026-12-04");
  await expect(page.getByRole("button", { name: "Previous" })).toBeEnabled();
  await expect(page.getByTestId("audit-count")).toContainText("50 calls");
  const other = await page.context().newPage();
  await setup(other, { total: 250, noTotal: true });
  await other.goto("/audit?from=2026-12-03&to=2026-12-04");
  await expect(other.getByTestId("audit-count")).toContainText("100+ calls (the total is not known)");
  await expect(other.getByRole("button", { name: "Next" })).toBeEnabled();
  await other.getByRole("button", { name: "Next" }).click();
  await expect(other.getByTestId("audit-page")).toHaveText("Page 2");
});

test("the export ends where the search ended when it started, and follows the injection checkbox", async ({ page }) => {
  const seen: Seen = [];
  const withFinding = (i: number) => call(i, { method: "tools/call", server: "web", tool: "fetch_page", injection: { action: "masked", mode: "enforce", rules: ["chatml-marker"] } });
  await setup(page, { seen, calls: () => [withFinding(1), call(2)] });
  await page.goto("/audit?from=2026-12-03&to=2026-12-08"); // the end is in the future: the export stops at "now"
  await expect(page.getByTestId("audit-count")).toBeVisible();
  await page.getByLabel("Only results with an injection finding").check();
  const before = seen.length;
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  const lines = readFileSync(await download.path(), "utf8").trim().split("\n");
  expect(lines).toHaveLength(2); // the header and the one call with a finding
  const to = seen[before].get("to")!;
  expect(to.startsWith("2026-12-04T10:00:0")).toBe(true); // the clock is fixed at 10:00:00 on the 4th, so "now" is the end
});

// The picture of the Audit guide (AMBIT_SCREENSHOTS_DIR writes it).
test("screenshot: all calls, with the filters and the pages", async ({ page }) => {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  const mcp = (i: number, extra: Record<string, unknown>) => call(i, { route: "ambit/mcp", method: "tools/call", model: "", inputTokens: 0, outputTokens: 0, ...extra });
  const calls = [
    mcp(1, { server: "github", tool: "create_issue", email: "user01@example.com" }),
    call(2, { email: "user02@example.com", inputTokens: 1210, outputTokens: 388 }),
    mcp(3, { server: "github", tool: "create_issue", email: "user01@example.com", status: "403", error: "authorization denied for tool create_issue" }),
    mcp(4, { server: "time", tool: "get_current_time", email: "svc-ci@svc.ambit.internal", identity: "service account", keyId: "bbbbbbbbbbbb" }),
    call(5, { email: "user01@example.com", model: "gpt-4o", status: "403", error: "model not allowed", inputTokens: 0, outputTokens: 0 }),
    call(6, { email: "user02@example.com", model: "mock/echo", router: "auto", inputTokens: 640, outputTokens: 120 }),
  ];
  await setup(page, { calls: () => calls, total: 523 });
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await expect(page.getByTestId("audit-count")).toContainText("523 calls");
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/audit-search.png`, fullPage: true });
});

// Presses of the console test buttons (#577): a press with a key, and a press the console refused before it made a key.
test("the Audit page lists the presses of the test buttons, the refused ones too, and keeps the search in the address", async ({ page }) => {
  const seen: Seen = [];
  await setup(page);
  await page.route("**/api/audit?*tests=true*", (r) => {
    seen.push(new URL(r.request().url()).searchParams);
    return r.fulfill({ contentType: "application/json", body: JSON.stringify({ limited: false, tests: [
      { time: "2026-12-04T09:58:00Z", actor: "user02@example.com", role: "viewer", object: "model/gpt", action: "call", tool: "", outcome: "console-refused", reason: "limit", keyId: "", keyDeleted: "", suppressed: 3 },
      { time: "2026-12-04T09:50:00Z", actor: "user01@example.com", role: "viewer", object: "server/crm", action: "call", tool: "read", outcome: "answered", reason: "", keyId: "kkkkkkkkkkkk", keyDeleted: "true", suppressed: 0 },
    ] }) });
  });
  await page.goto("/audit");
  await page.locator("#audit-mode").selectOption("tests");
  await expect(page.locator("#audit-model")).toHaveCount(0); // a press has no model or tool filter
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page).toHaveURL(/mode=tests/);
  const rows = page.getByTestId("test-presses").locator("tbody tr");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0)).toContainText("model/gpt · call");
  await expect(rows.nth(0)).toContainText("console-refused");
  await expect(rows.nth(0)).toContainText("+3 more");
  await expect(rows.nth(0)).toContainText("none made");
  await expect(rows.nth(1)).toContainText("server/crm · call read");
  await expect(rows.nth(1)).toContainText("kkkkkkkkkkkk");
  await expect(rows.nth(1)).toContainText("deleted");
  await expect(rows.nth(1)).not.toContainText("not deleted");
  expect(Object.fromEntries(seen.at(-1)!)).toMatchObject({ tests: "true", email: "", from: "2026-12-03", to: "2026-12-05" });
  await page.reload(); // the search is in the address: the list is back
  await expect(page.getByTestId("test-presses").locator("tbody tr")).toHaveCount(2);
});

test("a call without token counts says so, on the page and in the CSV", async ({ page }) => {
  await setup(page, { calls: () => [call(0, { countsUnknown: true, inputTokens: 0, outputTokens: 0 }), call(1, { countsUnknown: true, inputTokens: 50, outputTokens: 1 }), call(2)] });
  await page.goto("/audit?from=2026-12-03&to=2026-12-04");
  await expect(page.getByRole("cell", { name: "tokens not known" })).toHaveCount(2);
  await expect(page.getByRole("cell", { name: "10 in / 5 out" })).toHaveCount(1);
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Export CSV" }).click()]);
  const lines = readFileSync(await download.path(), "utf8").trim().split("\n");
  const column = (name: string) => lines[0].split(",").indexOf(name);
  const cells = (i: number) => lines[i].split(",").slice(column("input_tokens"), column("output_tokens") + 1);
  expect([cells(1), cells(2), cells(3)]).toEqual([['""', '""'], ['""', '""'], ['"10"', '"5"']]);
});
