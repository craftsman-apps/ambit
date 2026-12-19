import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page, type Route } from "@playwright/test";
import { signInIfLive } from "./detail-mock";
import { capturedWorld, mockCapture, type CaptureSeen } from "./capture-mock";
import { mockSessions } from "./sessions-mock";
const APPROVED_ERASURE_TEXT = "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash.";

// FX8c: the Audit filter by person, "Person" in the call detail, and the erasure dialog (current/former choice and the
// D6 B text). Every API answer is a mock; run one file against the local Vite server Playwright starts:
//   cd web && npx playwright test e2e/fx8c.spec.ts
// AMBIT_SCREENSHOTS_DIR writes the screenshots for docs/console.md and docs/guides/console.md.
test.beforeEach(async ({ page }) => { await signInIfLive(page); });
test.use({ colorScheme: "light" });

const NOW = new Date("2026-12-04T10:00:00Z");
const NOW_ISO = NOW.toISOString();
const pid = (c: string) => "p-" + c.repeat(24);
const FORMER = pid("a"), CURRENT = pid("b");
const RAW_ACCOUNT_ID = "idp-account-id-raw-secret-42"; // never in any API answer or on the page

const peopleOfAlice = [
  { person: FORMER, current: false, since: "2026-01-01T00:00:00Z", until: "2026-06-01T00:00:00Z" },
  { person: CURRENT, current: true, since: "2026-06-01T00:00:00Z" },
];
const call = (id: string, person: string, email: string, extra: Record<string, unknown> = {}) => ({
  time: NOW_ISO, email, route: "ambit/llm", method: "", server: "", tool: "", model: "mock/echo", status: "200", error: "", inputTokens: 10, outputTokens: 5,
  router: "", label: "", labelReason: "", identity: "jwt", callId: id, person, path: "/v1/chat/completions", ...extra,
});
const calls = [call("call-current", CURRENT, "alice@example.com"), call("call-former", FORMER, "alice@example.com"), call("call-bob", pid("c"), "bob@example.com")];

type AuditSeen = URLSearchParams[];
async function mockAudit(page: Page, seen: AuditSeen) {
  const json = (r: Route, body: unknown, status = 200) => r.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/me", (r) => json(r, { email: "user10@example.com", name: "User10", role: "admin", groups: ["eng"], bootstrap: false }));
  await page.route("**/api/config", (r) => json(r, { mode: "direct", accessMode: "enforce", version: "0.9.0" }));
  await page.route("**/api/admin/keys", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/models", (r) => json(r, []));
  await page.route("**/api/audit/would-refuse*", (r) => json(r, { requests: 0, people: 0, from: NOW_ISO, to: NOW_ISO, newest: "", groups: [] }));
  await page.route("**/api/audit?*", (r) => {
    const q = new URL(r.request().url()).searchParams;
    seen.push(q);
    if (q.get("call")) {
      const one = calls.filter((c) => c.callId === q.get("call"));
      return json(r, { calls: one, total: one.length, limit: 1, offset: 0, limited: false });
    }
    const email = q.get("email") ?? "", person = q.get("person") ?? "";
    let out = calls.filter((c) => !email || c.email === email);
    if (email === "alice@example.com") out = out.filter((c) => !person || c.person === person);
    const people = email === "alice@example.com" ? peopleOfAlice : [];
    return json(r, { calls: out, total: out.length, limit: 100, offset: 0, limited: false, people });
  });
}

const noSideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);
const a11y = (page: Page) => new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();

test("Audit: the person choice is shown only for an address with more than one person, filters, and names the person per call", async ({ page }) => {
  const seen: AuditSeen = [];
  await page.clock.setFixedTime(NOW);
  await mockAudit(page, seen);
  await page.goto("/audit?email=alice%40example.com&from=2026-12-03&to=2026-12-04");
  await expect(page.locator("#audit-person")).toBeVisible();
  await expect(page.locator("#audit-person option")).toHaveText(["All people of the address", "Former person (until 2026-06-01)", "Current person (since 2026-06-01)"]);
  await expect(page.getByTestId("audit-person")).toHaveText([CURRENT, FORMER]);
  // keyboard: the select is reachable with Tab and changes the search through the address
  await page.locator("#audit-person").focus();
  await expect(page.locator("#audit-person")).toBeFocused();
  await page.locator("#audit-person").selectOption(FORMER);
  await expect.poll(() => page.url()).toContain(`person=${FORMER}`);
  await expect.poll(() => seen.at(-1)?.get("person")).toBe(FORMER);
  await expect(page.getByTestId("audit-person")).toHaveText([FORMER]);
  await expect(page.getByTestId("audit-row")).toHaveCount(1);
  // a single-person address has no choice
  await page.goto("/audit?email=bob%40example.com&from=2026-12-03&to=2026-12-04");
  await expect(page.getByTestId("audit-row")).toHaveCount(1);
  await expect(page.locator("#audit-person")).toHaveCount(0);
  await expect(page.locator("body")).not.toContainText(RAW_ACCOUNT_ID);
});

test("Audit: the call detail shows Person (the person ID), and no raw account ID appears", async ({ page }) => {
  const seen: AuditSeen = [];
  await page.clock.setFixedTime(NOW);
  await mockAudit(page, seen);
  await page.goto(`/audit?email=alice%40example.com&from=2026-12-03&to=2026-12-04&call=call-current`);
  const p = page.locator("[data-quick-look]");
  await expect(p).toBeVisible();
  await expect(p.getByText("Person", { exact: true }).locator("xpath=following-sibling::dd[1]")).toHaveText(CURRENT);
  await expect(page.locator("body")).not.toContainText(RAW_ACCOUNT_ID);
});

type EraseSeen = { audit: string[]; erases: any[]; passwords: string[] };
async function openCapture(page: Page, o: { auditPeople?: object[]; erase?: { status: number; body: unknown }[]; size?: { width: number; height: number }; scheme?: "light" | "dark" } = {}): Promise<{ capture: CaptureSeen; seen: EraseSeen }> {
  await page.setViewportSize(o.size ?? { width: 1280, height: 900 });
  if (o.scheme) await page.emulateMedia({ colorScheme: o.scheme });
  await mockSessions(page, { steps: capturedWorld() });
  const capture = await mockCapture(page, { windows: [], enabled: true });
  const seen: EraseSeen = { audit: [], erases: [], passwords: [] };
  const json = (r: Route, status: number, body: unknown) => r.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  const queue = [...(o.erase ?? [])];
  await page.route("**/api/audit?*", (r) => {
    const q = new URL(r.request().url()).searchParams;
    seen.audit.push(q.toString());
    const email = q.get("email") ?? "";
    const people = o.auditPeople ?? (email === "alice@example.com" ? peopleOfAlice : []);
    return json(r, 200, { calls: [], total: 0, people });
  });
  await page.route("**/api/capture/erase", (r) => {
    const body = r.request().postDataJSON();
    seen.erases.push(body);
    const next = queue.shift() ?? { status: 200, body: { captureRows: 4, sessionRows: 2, statements: ["ALTER TABLE otel.otel_logs DELETE WHERE ...;"], note: "Run the statements as an admin of the ClickHouse." } };
    return json(r, next.status, next.body);
  });
  await page.route("**/api/capture/password", (r) => {
    const body = r.request().postDataJSON();
    seen.passwords.push(body?.password ?? "");
    if (body?.password !== "right-password") return json(r, 403, { error: "The password is not right.", code: "wrong-password" });
    return json(r, 200, { ok: true, freshUntil: NOW_ISO });
  });
  await page.goto("/settings/capture");
  return { capture, seen };
}

async function openErase(page: Page) {
  const open = page.getByTestId("erase-open");
  await open.focus();
  await expect(open).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await expect(page.getByTestId("erase-close")).toBeFocused();
}

test("erasure: the current/former choice and its text, keyboard, the request body and the result", async ({ page }) => {
  const { seen } = await openCapture(page, {});
  await openErase(page);
  const d = page.getByTestId("erase-dialog");
  await expect(page.getByTestId("erase-text")).toHaveText(APPROVED_ERASURE_TEXT);
  await expect(page.getByTestId("erase-people")).toHaveCount(0);
  await page.getByTestId("erase-email").fill("alice@example.com");
  await expect(page.getByTestId("erase-people")).toBeVisible();
  await expect(d).toContainText("Which person of this address?");
  await expect(page.getByTestId("erase-address-limit")).toContainText("erasing either person erases the captured content of the whole address");
  await expect(page.locator("label", { hasText: "the current person" })).toContainText("the current person (since 2026-06-01)");
  await expect(page.locator("label", { hasText: "the former person" })).toContainText("the former person (until 2026-06-01)");
  await page.getByTestId("erase-reason").fill("Case 4411");
  // no choice yet: shown with its reason
  await page.getByTestId("erase-submit").click();
  await expect(page.getByTestId("erase-person-error")).toContainText("Choose the current or the former person.");
  const former = page.getByTestId("erase-person-former");
  await former.focus();
  await page.keyboard.press("Space");
  await expect(former).toBeChecked();
  await page.getByTestId("erase-submit").click();
  await expect.poll(() => seen.erases.length).toBe(1);
  expect(seen.erases[0]).toEqual({ email: "alice@example.com", person: FORMER, reason: "Case 4411" });
  await expect(page.getByTestId("erase-result")).toContainText("The person was erased.");
  await expect(page.getByTestId("erase-result")).toContainText("Captured rows deleted: 4");
  await expect(page.getByTestId("erase-result")).toContainText("Sessions rows deleted: 2");
  await expect(page.getByTestId("erase-statements")).toContainText("otel_logs");
  await expect(page.locator("body")).not.toContainText(RAW_ACCOUNT_ID);
  // Esc closes the dialog and focus returns to the button that opened it
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByTestId("erase-open")).toBeFocused();
});

test("erasure: one person on the address shows no choice; server errors and the password step show their reasons", async ({ page }) => {
  await openCapture(page, {
    auditPeople: [],
    erase: [
      { status: 400, body: { error: "This address belonged to more than one person. Choose the current or the former person." } },
      { status: 409, body: { error: "Capture was never turned on in this install, so there is nothing to erase and no record of an erasure can be written." } },
      { status: 503, body: { error: "Capture is starting. Try again in a few seconds.", code: "capture-starting" } },
      { status: 403, body: { error: "Type the password again.", code: "password-step" } },
      { status: 200, body: { captureRows: 1, sessionRows: 0, statements: ["ALTER TABLE otel.otel_logs DELETE WHERE ...;"], note: "Done." } },
    ],
  });
  await openErase(page);
  // empty fields show their reasons
  await page.getByTestId("erase-submit").click();
  await expect(page.getByTestId("erase-email-error")).toContainText("Give the email address");
  await expect(page.getByTestId("erase-reason-error")).toContainText("Give the reason");
  await page.getByTestId("erase-email").fill("bob@example.com");
  await page.getByTestId("erase-reason").fill("Case 7");
  await page.waitForTimeout(400);
  await expect(page.getByTestId("erase-people")).toHaveCount(0);
  const submit = page.getByTestId("erase-submit");
  await submit.click();
  await expect(page.getByTestId("erase-error")).toContainText("This address belonged to more than one person");
  await submit.click();
  await expect(page.getByTestId("erase-error")).toContainText("Capture was never turned on");
  await submit.click();
  await expect(page.getByTestId("erase-error")).toContainText("Capture is starting");
  await submit.click();
  await expect(page.getByTestId("erase-error")).toContainText("Type the password again.");
  await expect(page.getByTestId("password-step")).toBeVisible();
  await page.locator('[data-testid="password-step"] input').fill("wrong");
  await page.keyboard.press("Enter");
  await expect(page.locator('[data-testid="password-step"] [role="alert"]')).toHaveText("The password is not right.");
  await page.locator('[data-testid="password-step"] input').fill("right-password");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("erase-result")).toContainText("The person was erased.");
});

test("erasure: a fresh sign-in error offers Sign in again with its reason", async ({ page }) => {
  await openCapture(page, { auditPeople: [], erase: [{ status: 403, body: { error: "Sign in again. Your last sign-in was more than 5 minutes ago.", code: "fresh-sign-in", stepUp: "/auth/login?stepup=1" } }] });
  await openErase(page);
  await page.getByTestId("erase-email").fill("bob@example.com");
  await page.getByTestId("erase-reason").fill("Case 8");
  await page.getByTestId("erase-submit").click();
  await expect(page.getByTestId("erase-error")).toContainText("Your last sign-in was more than 5 minutes ago");
  await expect(page.getByTestId("erase-sign-in-again")).toBeVisible();
});

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme}: the erasure dialog and the Audit person choice at 390 px pass axe, have no sideways scroll and make the docs screenshots`, async ({ page }, info) => {
    test.setTimeout(120_000);
    const dir = process.env.AMBIT_SCREENSHOTS_DIR;
    await openCapture(page, { size: { width: 390, height: 844 }, scheme });
    expect(await noSideways(page)).toBe(true);
    await openErase(page);
    await page.getByTestId("erase-email").fill("alice@example.com");
    await expect(page.getByTestId("erase-people")).toBeVisible();
    await expect(page.getByTestId("erase-text")).toHaveText(APPROVED_ERASURE_TEXT);
    expect(await noSideways(page)).toBe(true);
    expect((await a11y(page)).violations).toEqual([]);
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/erase-dialog-phone-${scheme}.png` });
    await page.keyboard.press("Escape");
    await page.setViewportSize({ width: 1280, height: 900 });
    await openErase(page);
    await page.getByTestId("erase-email").fill("alice@example.com");
    await expect(page.getByTestId("erase-people")).toBeVisible();
    expect((await a11y(page)).violations).toEqual([]);
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/erase-dialog-${scheme}.png` });
    // the Audit page with the person choice at 390 px
    await page.setViewportSize({ width: 390, height: 844 });
    const seen: AuditSeen = [];
    await mockAudit(page, seen);
    await page.goto("/audit?email=alice%40example.com&from=2026-12-03&to=2026-12-04");
    await expect(page.locator("#audit-person")).toBeVisible();
    expect(await noSideways(page)).toBe(true);
    expect((await a11y(page)).violations).toEqual([]);
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/audit-person-phone-${scheme}.png` });
  });
}

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme}: screenshots of the Audit page, the call detail and the erasure dialog at 1280 px`, async ({ page }, info) => {
    test.setTimeout(120_000);
    const dir = process.env.AMBIT_SCREENSHOTS_DIR;
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.emulateMedia({ colorScheme: scheme });
    const seen: AuditSeen = [];
    await mockAudit(page, seen);
    await page.goto("/audit?email=alice%40example.com&from=2026-12-03&to=2026-12-04");
    await expect(page.locator("#audit-person")).toBeVisible();
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/audit-person-${scheme}.png` });
    await page.locator(`[data-row="call-current"] td`).first().click();
    const p = page.locator("[data-quick-look]");
    await expect(p.getByText("Person", { exact: true })).toBeVisible();
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/audit-call-person-${scheme}.png` });
  });
}
