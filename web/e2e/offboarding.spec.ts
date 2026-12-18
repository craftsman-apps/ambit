import { expect, test, type Page, type Route } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";
import { goTo } from "./nav";

// UI1 (FX8b): the held-address dialog of the Offboarding page, the Overview's "Needs you" item, and the sign-in refusal
// page. Mocked: every /api call is answered here (people at example.com), and the Vite server's API proxy is never used.
//   cd web && npx vite --port 5198   (with AMBIT_NO_API_PROXY=1)
//   AMBIT_URL=http://localhost:5198 npx playwright test e2e/offboarding.spec.ts
// AMBIT_SCREENSHOTS_DIR writes the screenshots for docs/console.md and docs/guides/console.md.

const iso = (minAgo: number) => new Date(Date.now() - minAgo * 6e4).toISOString();
const day = (back: number) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
const TODAY = new Date().toISOString().slice(0, 10);

type Held = {
  email: string; source: string; subject: string; knownSubject: string; knownFirst: string; knownLast: string; at: string; via: string;
  keys: number; agents: number; connections: number; rules: string[]; windows: string[]; deciding: boolean; formerPerson: boolean;
};

const alice: Held = {
  email: "alice@example.com", source: "https://login.acme.test", subject: "u-alice-new", knownSubject: "u-alice-old",
  knownFirst: iso(60 * 24 * 30), knownLast: iso(60 * 48), at: iso(10), via: "oauth-sign-in", keys: 2, agents: 1, connections: 3,
  rules: ["engineering"], windows: ["cw-2026-01"], deciding: false, formerPerson: false,
};
const bob: Held = {
  email: "bob@example.com", source: "https://login.acme.test", subject: "u-bob-new", knownSubject: "", knownFirst: iso(60 * 24 * 20),
  knownLast: iso(60 * 24 * 2), at: iso(25), via: "console-sign-in", keys: 1, agents: 0, connections: 0, rules: [], windows: [],
  deciding: false, formerPerson: true,
};

type Reply = { status?: number; body: unknown };

type State = {
  me: { email: string; name: string; role: string; groups: string[]; bootstrap: boolean };
  held: Held[];
  resolves: Reply[];
  passwords: Reply[];
  resolveBodies: { email: string; body: any }[];
  passwordBodies: any[];
  seen: string[];
};

const fresh = (): State => ({
  me: { email: "admin@example.com", name: "admin", role: "admin", groups: ["eng"], bootstrap: false },
  held: [structuredClone(alice), structuredClone(bob)],
  resolves: [], passwords: [], resolveBodies: [], passwordBodies: [], seen: [],
});

// Against a live console (e2e part a: AMBIT_E2E_CONTEXT and the bootstrap password are set), a full page load of
// /settings/offboarding (the step-up return) needs a real session cookie; the rest of the spec stays mocked. Against
// the local Vite server there is no session layer, so nothing to do.
test.beforeEach(async ({ page }) => {
  const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
  if (!process.env.AMBIT_E2E_CONTEXT || !password) return;
  const login = await page.context().newPage();
  try {
    await login.goto("/");
    await expect(login).toHaveURL(/\/login$/);
    await login.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
    await login.getByLabel("Email Address").fill("admin@ambit.local");
    await login.getByLabel("Password").fill(password);
    await login.getByRole("button", { name: "Login" }).click();
    await expect(login.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
  } finally {
    await login.close();
  }
});

const model = { name: "gpt", displayName: "gpt", model: "gpt-4o", provider: "OpenAI", allowedGroups: ["eng"], allowedUsers: [], allSignedIn: false, ready: "True", message: "", price: null, keySecret: "", consoleKey: true };
const server = { name: "time", displayName: "time", image: "", url: "https://mcp.example.com", connection: "", transport: "streamable-http", ready: "True", message: "", tools: [], requestedBy: "", approvedBy: "", gitManaged: false, rules: ["eng"], changedTools: [], toolPinningOff: false };
const rule = { name: "eng", displayName: "eng", groups: ["eng"], users: [], allSignedIn: false, models: ["gpt"], servers: [], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "admin@example.com" };
const noFigures = { requests: 0, refused: 0, failed: 0, wouldRefuse: 0, inputTokens: 0, outputTokens: 0, unpricedTokens: 0 };
const summary = { summary: true, from: day(6), to: day(-1), days: 7, unpricedModels: [], totals: { ...noFigures, requests: 12 }, daily: [], previous: { totals: noFigures, daily: [] } };

async function mock(page: Page, s: State): Promise<void> {
  const json = (route: Route, body: unknown, status = 200, headers: Record<string, string> = {}) =>
    route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(body) });
  await page.route(/\/(api|auth)\//, async (route) => {
    const u = new URL(route.request().url());
    const p = u.pathname;
    s.seen.push(p + u.search);
    if (p === "/auth/login") { // the step-up sign-in, mocked as a successful sign-in that returns to the page it came from
      const back = u.searchParams.get("return") ?? "/";
      return route.fulfill({ status: 303, headers: { Location: back }, body: "" });
    }
    if (p.startsWith("/api/people/") && p.endsWith("/resolve")) {
      const email = decodeURIComponent(p.slice("/api/people/".length, -"/resolve".length));
      const body = route.request().postDataJSON();
      s.resolveBodies.push({ email, body });
      const r = s.resolves.shift() ?? { status: 200, body: { decision: body?.decision, done: true, person: "p-new-person", count: 1 } };
      if ((r.status ?? 200) === 200 || r.status === 202) {
        if (body?.decision === "same-person-all-of-source") {
          const source = s.held.find((h) => h.email === email)?.source;
          const skipped: string[] = (r.body as any)?.skipped ?? [];
          s.held = s.held.filter((h) => h.source !== source || skipped.includes(h.email));
        } else if ((r.status ?? 200) === 200) {
          s.held = s.held.filter((h) => h.email !== email);
        }
      }
      return json(route, r.body, r.status ?? 200);
    }
    if (p === "/api/people/password") {
      const body = route.request().postDataJSON();
      s.passwordBodies.push(body);
      const r = s.passwords.shift() ?? { status: 200, body: { ok: true, freshUntil: iso(-5) } };
      return json(route, r.body, r.status ?? 200);
    }
    switch (p) {
      case "/api/me": return json(route, s.me);
      case "/api/config": return json(route, { mode: "direct", accessMode: "enforce", version: "0.9.0" });
      case "/api/offboarding": return json(route, { scimURL: "https://ambit.example.com/scim/v2", records: [] });
      case "/api/people/held": return json(route, { held: s.held });
      case "/api/models": return json(route, [model]);
      case "/api/servers": return json(route, [server]);
      case "/api/access-rules": return json(route, [rule]);
      case "/api/usage/summary": return json(route, summary);
      case "/api/me/access": return json(route, { groups: ["eng"], models: ["gpt"], servers: [] });
      case "/api/connections": return json(route, []);
      case "/api/server-requests": return json(route, []);
      case "/api/dependencies": return json(route, []);
      case "/api/budgets": return json(route, []);
      case "/api/agents": return json(route, { agents: [], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } });
      case "/api/admin/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [] });
      case "/api/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: [] });
      case "/api/models/unfinished": return json(route, []);
      case "/api/apps/unfinished": return json(route, []);
      case "/api/audit": return json(route, { calls: [], total: 0 });
      case "/api/login-options": return json(route, { bootstrap: false, namespace: "ambit-system", sso: [] });
      default: return json(route, p.startsWith("/api/") ? [] : {});
    }
  });
}

async function openOffboarding(page: Page, s: State, size = { width: 1280, height: 900 }) {
  await page.setViewportSize(size);
  await mock(page, s);
  // The console server sends a page request without a session to /login; opening "/" lets the mocked admin into the
  // page, then the app itself opens Offboarding (the "Needs you" link when shown, the menu otherwise), as in the real console.
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
  if (await page.getByTestId("need-held").isVisible()) await page.getByTestId("need-held").getByRole("link").click();
  else await goTo(page, "Offboarding");
  await expect(page).toHaveURL(/\/settings\/offboarding$/);
  await expect(page.getByTestId("held-addresses")).toBeVisible();
}

async function openDialog(page: Page, email: string) {
  const review = page.getByTestId(`held-review-${email}`);
  await review.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
}

const noSideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);

test("keyboard only: Review opens the dialog, focus moves in and stays inside, Esc closes it and focus returns", async ({ page }) => {
  const s = fresh();
  await openOffboarding(page, s);
  const review = page.getByTestId("held-review-alice@example.com");
  await review.focus();
  await expect(review).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await expect(page.getByTestId("held-close")).toBeFocused();
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press(i % 4 === 3 ? "Shift+Tab" : "Tab");
    expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
  }
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(review).toBeFocused();
});

test("the dialog shows the account, the times, the counts, the rules and capture windows; an unknown account ID is an earlier account", async ({ page }) => {
  const s = fresh();
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  const d = page.getByTestId("held-dialog");
  await expect(page.getByTestId("held-dialog-title")).toHaveText("alice@example.com");
  await expect(d).toContainText("https://login.acme.test");
  await expect(page.getByTestId("held-known")).toHaveText("u-alice-old");
  await expect(page.getByTestId("held-refused")).toHaveText("u-alice-new");
  await expect(d).toContainText("OAuth sign-in");
  await expect(d).toContainText("Known first sign-in");
  await expect(d).toContainText("Known last sign-in");
  await expect(page.getByTestId("held-counts")).toHaveText("2 keys · 1 agent · 3 app connections");
  await expect(page.getByTestId("held-rule-link")).toHaveAttribute("href", "/access-rules?rule=engineering");
  await expect(page.getByTestId("held-window-link")).toHaveAttribute("href", "/settings/capture/cw-2026-01");
  await expect(page.getByTestId("held-same-person")).toBeVisible();
  await expect(page.getByTestId("held-former-person")).toHaveCount(0);
  // the new-person action names what happens to the former person and needs the tick
  await expect(d).toContainText("keys are deleted");
  await expect(d).toContainText("agents are stopped or put on the orphan clock");
  await expect(d).toContainText("app connections are revoked");
  await expect(d).toContainText("sessions are ended");
  await expect(page.getByTestId("held-new-person")).toBeDisabled();
  // bob: only a hash of the known account is kept, and the hold is a former person's account
  await page.keyboard.press("Escape");
  await openDialog(page, "bob@example.com");
  await expect(page.getByTestId("held-known")).toHaveText("an earlier account");
  await expect(page.getByTestId("held-refused")).toHaveText("u-bob-new");
  await expect(page.getByTestId("held-former-person")).toBeVisible();
  await expect(page.getByTestId("held-same-person")).toHaveCount(0);
  await expect(page.getByTestId("held-not-this-account")).toBeEnabled();
});

test("new person: the tick enables it, the body carries rulesChecked and the hold time, and the result is shown", async ({ page }) => {
  const s = fresh();
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  const tick = page.getByTestId("held-rules-check");
  await tick.focus();
  await page.keyboard.press("Space");
  await expect(tick).toBeChecked();
  const btn = page.getByTestId("held-new-person");
  await expect(btn).toBeEnabled();
  await btn.focus();
  await page.keyboard.press("Enter");
  await expect.poll(() => s.resolveBodies.length).toBe(1);
  expect(s.resolveBodies[0]).toEqual({ email: "alice@example.com", body: { decision: "new-person", rulesChecked: true, at: alice.at } });
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByTestId("held-result")).toContainText("Decided: a new person");
  await expect(page.getByTestId("held-item-alice@example.com")).toHaveCount(0);
});

test("a new-person decision that is not finished yet (202) keeps the address held and shows the step", async ({ page }) => {
  const s = fresh();
  s.resolves = [{ status: 202, body: { decision: "new-person", done: false, step: "waiting for the gateways to confirm the stop of the agents" } }];
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  await page.getByTestId("held-rules-check").check();
  await page.getByTestId("held-new-person").click();
  await expect(page.getByTestId("held-notice")).toContainText("waiting for the gateways to confirm the stop of the agents");
  await expect(page.getByTestId("held-notice")).toContainText("stays held");
  await expect(page.getByRole("dialog")).toBeVisible();
});

test("every error shows its reason (409 hold changed); the dialog stays open", async ({ page }) => {
  const s = fresh();
  const reason = "this address was held again since it was shown to you; reload the held addresses";
  s.resolves = [{ status: 409, body: { error: reason } }];
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  await page.getByTestId("held-same-person").click();
  await expect(page.getByTestId("held-error")).toContainText(reason);
  await expect(page.getByRole("dialog")).toBeVisible();
});

test("typed confirmation: the bulk action stays disabled until the source is typed exactly, and skipped earlier accounts are reported", async ({ page }) => {
  const s = fresh();
  s.resolves = [{ status: 200, body: { decision: "same-person-all-of-source", count: 1, skipped: ["bob@example.com"], done: true } }];
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  const field = page.getByTestId("held-bulk-confirm");
  const btn = page.getByTestId("held-bulk-button");
  await expect(btn).toBeDisabled();
  await field.focus();
  await page.keyboard.type("https://login.acme.test/extra");
  await expect(btn).toBeDisabled();
  await field.fill("");
  await page.keyboard.type("https://login.acme.test");
  await expect(btn).toBeEnabled();
  await btn.focus();
  await page.keyboard.press("Enter");
  await expect.poll(() => s.resolveBodies.length).toBe(1);
  expect(s.resolveBodies[0]).toEqual({ email: "alice@example.com", body: { decision: "same-person-all-of-source", confirm: "https://login.acme.test", at: alice.at } });
  await expect(page.getByTestId("held-result")).toContainText("Decided 1 address of this source.");
  await expect(page.getByTestId("held-result")).toContainText("Skipped (an earlier account): bob@example.com.");
  await expect(page.getByTestId("held-item-bob@example.com")).toBeVisible();
});

test("step-up round trip: a fresh-sign-in error sends the admin through StepUpURL and returns to the open dialog, then the decision succeeds", async ({ page }) => {
  const s = fresh();
  s.resolves = [
    { status: 403, body: { error: "Sign in again. Your last sign-in was more than 5 minutes ago.", code: "fresh-sign-in", stepUp: "/auth/login?stepup=1" } },
    { status: 200, body: { decision: "same-person", done: true, person: "p-alice" } },
  ];
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  await page.getByTestId("held-same-person").click();
  await expect(page.getByTestId("held-error")).toContainText("Your last sign-in was more than 5 minutes ago");
  const again = page.getByTestId("held-sign-in-again");
  await expect(again).toBeVisible();
  await again.click();
  // the step-up address carries the return to the page and to the open dialog (held=alice@example.com)
  await expect.poll(() => s.seen.some((p) => p.startsWith("/auth/login?stepup=1&return="))).toBe(true);
  const login = s.seen.find((p) => p.startsWith("/auth/login?stepup=1&return="))!;
  const back = new URL(login, "http://localhost").searchParams.get("return")!;
  expect(back).toBe("/settings/offboarding?held=alice%40example.com");
  // back on the page, the dialog is open again and the decision succeeds
  await expect(page.getByRole("dialog")).toBeVisible();
  await expect(page.getByTestId("held-dialog-title")).toHaveText("alice@example.com");
  await page.getByTestId("held-same-person").click();
  await expect(page.getByTestId("held-result")).toContainText("Decided: the same person.");
  expect(s.resolveBodies.at(-1)?.body).toEqual({ decision: "same-person", at: alice.at });
});

test("step-up round trip: a long held address with characters that need URL encoding stays on the dialog's return path", async ({ page }) => {
  const s = fresh();
  const email = "a&".repeat(70) + "b".repeat(90) + "@example.com"; // 242 bytes; its encoded return path is over 400 bytes
  s.held = [{ ...structuredClone(alice), email, at: iso(10) }];
  s.resolves = [
    { status: 403, body: { error: "Sign in again. Your last sign-in was more than 5 minutes ago.", code: "fresh-sign-in", stepUp: "/auth/login?stepup=1" } },
    { status: 200, body: { decision: "same-person", done: true, person: "p-long" } },
  ];
  await openOffboarding(page, s);
  await openDialog(page, email);
  await page.getByTestId("held-same-person").click();
  await expect(page.getByTestId("held-error")).toContainText("Your last sign-in was more than 5 minutes ago");
  await page.getByTestId("held-sign-in-again").click();
  await expect.poll(() => s.seen.some((p) => p.startsWith("/auth/login?stepup=1&return="))).toBe(true);
  const login = s.seen.find((p) => p.startsWith("/auth/login?stepup=1&return="))!;
  const back = new URL(login, "http://localhost").searchParams.get("return")!;
  expect(back).toBe("/settings/offboarding?held=" + encodeURIComponent(email));
  expect(back.length).toBeGreaterThan(300);
  expect(back.length).toBeLessThanOrEqual(1024);
  await expect(page.getByRole("dialog")).toBeVisible();
  await expect(page.getByTestId("held-dialog-title")).toHaveText(email);
});

test("a hold replaced by polling resets the dialog (fresh confirmations, no notice from the old hold)", async ({ page }) => {
  await page.clock.install();
  const s = fresh();
  s.held[0] = { ...structuredClone(alice), at: iso(10) };
  s.resolves = [{ status: 409, body: { error: "this address was held again since it was shown to you; reload the held addresses" } }];
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  await page.getByTestId("held-same-person").click();
  await expect(page.getByTestId("held-error")).toContainText("this address was held again");
  s.held[0] = { ...structuredClone(alice), at: iso(1), subject: "u-alice-newer" };
  await page.clock.fastForward(61_000);
  await expect(page.getByTestId("held-refused")).toHaveText("u-alice-newer", { timeout: 10_000 });
  await expect(page.getByTestId("held-error")).toHaveCount(0);
});

test("password step for the bootstrap admin: the reason is shown, a wrong password shows its reason, the right one retries the decision", async ({ page }) => {
  const s = fresh();
  s.me = { ...s.me, email: "admin@ambit.local", name: "admin", bootstrap: true };
  s.resolves = [
    { status: 403, body: { error: "Type the password again.", code: "password-step" } },
    { status: 200, body: { decision: "not-this-account", done: true, person: "p-alice" } },
  ];
  s.passwords = [
    { status: 403, body: { error: "The password is not right.", code: "wrong-password" } },
    { status: 200, body: { ok: true } },
  ];
  await openOffboarding(page, s);
  await openDialog(page, "alice@example.com");
  await page.getByTestId("held-not-this-account").click();
  await expect(page.getByTestId("held-error")).toContainText("Type the password again.");
  await expect(page.getByTestId("people-password-step")).toBeVisible();
  await page.getByTestId("people-password").fill("wrong");
  await page.getByTestId("people-password").press("Enter");
  await expect(page.getByTestId("people-password-error")).toHaveText("The password is not right.");
  expect(s.passwordBodies).toEqual([{ password: "wrong" }]);
  await page.getByTestId("people-password").fill("right-password");
  await page.getByTestId("people-password").press("Enter");
  await expect.poll(() => s.resolveBodies.length).toBe(2);
  expect(s.passwordBodies[1]).toEqual({ password: "right-password" });
  expect(s.resolveBodies[1]).toEqual({ email: "alice@example.com", body: { decision: "not-this-account", at: alice.at } });
  await expect(page.getByTestId("held-result")).toContainText("Decided: this account is refused and the current person stays.");
});

test("the Overview's Needs you list shows held addresses and links to the dialog", async ({ page }) => {
  const s = fresh();
  await page.setViewportSize({ width: 1280, height: 900 });
  await mock(page, s);
  await page.goto("/");
  const line = page.getByTestId("need-held");
  await expect(line).toBeVisible();
  await expect(line).toContainText("2 email addresses are on hold for an admin's decision");
  await expect(line).toContainText("alice@example.com");
  await expect(line).toContainText("bob@example.com");
  await expect(line.getByRole("link")).toHaveAttribute("href", "/settings/offboarding");
  await expect(line.getByRole("link")).toHaveText("Review 2");
});

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme}: the dialog, the list and the refusal page at 390 px pass axe and have no sideways scroll (screenshots for the docs)`, async ({ page }, info) => {
    test.setTimeout(120_000);
    const s = fresh();
    await page.emulateMedia({ colorScheme: scheme });
    await openOffboarding(page, s, { width: 390, height: 844 });
    expect(await noSideways(page)).toBe(true);
    expect((await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze()).violations).toEqual([]);
    const dir = process.env.AMBIT_SCREENSHOTS_DIR;
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/offboarding-held-phone-${scheme}.png`, fullPage: true });
    await openDialog(page, "alice@example.com");
    expect(await noSideways(page)).toBe(true);
    expect((await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze()).violations).toEqual([]);
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/held-dialog-phone-${scheme}.png` });
    // the sign-in refusal page
    await page.goto("/login?error=address-reused");
    await expect(page.getByTestId("sign-in-refused")).toBeVisible();
    await expect(page.getByRole("heading", { name: "Sign-in refused" })).toBeVisible();
    await expect(page.getByRole("alert")).toHaveText("Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you.");
    await expect(page.getByRole("link", { name: "Back to sign in" })).toHaveAttribute("href", "/login");
    expect(await noSideways(page)).toBe(true);
    expect((await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze()).violations).toEqual([]);
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/sign-in-refused-phone-${scheme}.png` });
  });
}

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme}: the screenshots for the docs at 1280 px (the held address on the Overview, the dialog, the refusal page)`, async ({ page }, info) => {
    test.setTimeout(120_000);
    const dir = process.env.AMBIT_SCREENSHOTS_DIR;
    const s = fresh();
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.emulateMedia({ colorScheme: scheme });
    await mock(page, s);
    await page.goto("/");
    await expect(page.getByTestId("need-held")).toBeVisible();
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/overview-held-${scheme}.png`, fullPage: true });
    await page.getByTestId("need-held").getByRole("link").click();
    await expect(page.getByTestId("held-addresses")).toBeVisible();
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/offboarding-held-${scheme}.png`, fullPage: true });
    await openDialog(page, "alice@example.com");
    expect((await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze()).violations).toEqual([]);
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/held-dialog-${scheme}.png` });
    await page.goto("/login?error=address-reused");
    await expect(page.getByTestId("sign-in-refused")).toBeVisible();
    if (dir && info.project.name === "chromium") await page.screenshot({ path: `${dir}/sign-in-refused-${scheme}.png` });
  });
}

test("keyboard: the refusal page's link is reachable and has a visible focus outline", async ({ page }) => {
  await page.goto("/login?error=address-held");
  const back = page.getByRole("link", { name: "Back to sign in" });
  await back.focus();
  await expect(back).toBeFocused();
  await expect(back).toHaveCSS("outline-style", "solid");
});
