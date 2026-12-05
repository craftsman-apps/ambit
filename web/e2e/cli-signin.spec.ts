import { expect, test, type Page, type Route } from "@playwright/test";

// The page /cli (sign-in of `ambit key create`). Every API answer is a mock (page.route), so this needs no data and no
// cluster: run it against `npm run dev` on your own port, for example
//   npx vite --port 5191 --strictPort &  AMBIT_URL=http://localhost:5191 npx playwright test e2e/cli-signin.spec.ts
// (always with the file path, never with a word filter).
// Against a console (make test-ui) it first signs in as the bootstrap admin (AMBIT_ADMIN_PASSWORD), like agents.spec.ts;
// every API answer below is still a mock.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
const request = { id: "req-0123456789", name: "work laptop", scope: "both", days: 90, machine: "cli work-mac.local", asked: "2026-12-04T10:00:00Z" };
const notFound = { error: "This code was not found or has expired. Check the code in your terminal, or run the command again." };

test.beforeEach(async ({ page }) => {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
});

type Calls = { lookups: string[]; decisions: string[] };

async function setup(page: Page, o: { lookup?: (code: string) => { status: number; body: unknown }; decide?: { status: number; body?: unknown } } = {}): Promise<Calls> {
  const calls: Calls = { lookups: [], decisions: [] };
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", (r) => json(r, []));
  await page.route("**/api/me", (r) => json(r, { email: "person@example.com", name: "Person", role: "viewer", bootstrap: false }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/config", (r) => json(r, { mode: "direct", accessMode: "enforce" }));
  await page.route("**/api/cli/lookup", (r) => {
    const code = r.request().postDataJSON().code as string;
    calls.lookups.push(code);
    const a = (o.lookup ?? ((c) => (c.replace(/[^A-Za-z0-9]/g, "").toUpperCase() === "BCDF2345" ? { status: 200, body: request } : { status: 404, body: notFound })))(code);
    return json(r, a.body, a.status);
  });
  await page.route("**/api/cli/requests/*/*", (r) => {
    calls.decisions.push(`${r.request().method()} ${new URL(r.request().url()).pathname} ${r.request().headers()["content-type"]}`);
    const d = o.decide ?? { status: 204 };
    return d.status === 204 ? r.fulfill({ status: 204 }) : json(r, d.body, d.status);
  });
  return calls;
}

test("a code shows what the command asks for, with the self-reported computer name, and Confirm answers it", async ({ page }) => {
  const calls = await setup(page);
  await page.goto("/cli");
  await expect(page.getByRole("heading", { name: "Sign in a command" })).toBeVisible();
  await page.getByRole("textbox", { name: "Code" }).fill("bcdf 2345"); // lower case, a space: the same code
  await page.getByRole("button", { name: "Continue" }).click();
  const panel = page.getByRole("group", { name: "A command asks to create a key for you" });
  await expect(panel).toBeVisible();
  await expect(page.getByTestId("cli-name")).toHaveText("work laptop");
  await expect(panel.getByText("LLM and MCP")).toBeVisible();
  await expect(panel.getByText("90 days")).toBeVisible();
  await expect(page.getByTestId("cli-machine")).toContainText("cli work-mac.local");
  await expect(page.getByTestId("cli-machine")).toContainText("Ambit cannot check it");
  await expect(panel.getByText("Confirm only if you started the command yourself, just now.")).toBeVisible();
  await expect(panel).toBeFocused(); // a screen reader is taken to the request
  // Neither the code nor a key is anywhere in the address.
  expect(page.url()).not.toContain("BCDF");
  await page.getByRole("button", { name: "Confirm: create the key" }).click();
  await expect(page.getByTestId("cli-confirmed")).toContainText("Go back to your terminal");
  expect(calls.lookups).toEqual(["bcdf 2345"]);
  expect(calls.decisions).toEqual(["POST /api/cli/requests/req-0123456789/confirm application/json"]);
  await expect(page.getByRole("button", { name: "Confirm: create the key" })).toHaveCount(0);
});

test("Deny ends the request", async ({ page }) => {
  const calls = await setup(page);
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByRole("button", { name: "Deny" }).click();
  await expect(page.getByTestId("cli-denied")).toContainText("no key is created");
  expect(calls.decisions).toEqual(["POST /api/cli/requests/req-0123456789/deny application/json"]);
});

test("a wrong code is explained, and the person can try again", async ({ page }) => {
  await setup(page);
  await page.goto("/cli");
  const code = page.getByRole("textbox", { name: "Code" });
  await code.fill("AAAA-AAAA");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByRole("alert")).toContainText("This code was not found or has expired");
  await expect(code).toHaveValue("AAAA-AAAA"); // the input is kept, so a typing mistake is easy to fix
  await code.fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByTestId("cli-name")).toHaveText("work laptop");
});

test("too many wrong codes show the console's reason", async ({ page }) => {
  await setup(page, { lookup: () => ({ status: 429, body: { error: "at most 10 keys per hour" } }) });
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("AAAA-AAAA");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByRole("alert")).toHaveText("at most 10 keys per hour");
});

test("a request that expired while the page was open is explained", async ({ page }) => {
  await setup(page, { decide: { status: 404, body: { error: "This request was not found or has expired. Run the command again." } } });
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByRole("button", { name: "Confirm: create the key" }).click();
  await expect(page.getByRole("alert")).toContainText("Run the command again");
  await expect(page.getByTestId("cli-confirmed")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Confirm: create the key" })).toBeEnabled(); // the person can still deny
});

test("a session from before the sign-in times is told to sign in again", async ({ page }) => {
  await setup(page, { decide: { status: 401, body: { error: "Sign in again to create keys" } } });
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByRole("button", { name: "Confirm: create the key" }).click();
  await expect(page.getByRole("alert")).toHaveText("Sign in again to create keys");
});

test("the whole flow works with the keyboard", async ({ page }) => {
  const calls = await setup(page);
  await page.goto("/cli");
  await expect(page.getByRole("textbox", { name: "Code" })).toBeFocused(); // the first thing to do is focused
  await page.keyboard.type("bcdf-2345");
  await page.keyboard.press("Enter");
  const panel = page.getByRole("group", { name: "A command asks to create a key for you" });
  await expect(panel).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(page.getByRole("button", { name: "Confirm: create the key" })).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(page.getByRole("button", { name: "Deny" })).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("cli-confirmed")).toBeVisible();
  expect(calls.decisions).toHaveLength(1);
});

test("the Continue button waits for a code", async ({ page }) => {
  const calls = await setup(page);
  await page.goto("/cli");
  await expect(page.getByRole("button", { name: "Continue" })).toBeDisabled();
  await page.getByRole("textbox", { name: "Code" }).fill("  ");
  await expect(page.getByRole("button", { name: "Continue" })).toBeDisabled();
  expect(calls.lookups).toEqual([]);
});

for (const scheme of ["light", "dark"] as const) {
  test(`on a phone (390 px, ${scheme}) nothing is cut off and the buttons can be reached`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 390, height: 844 });
    await setup(page);
    await page.goto("/cli");
    await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
    await page.getByRole("button", { name: "Continue" }).click();
    const panel = page.getByRole("group", { name: "A command asks to create a key for you" });
    await expect(panel).toBeVisible();
    const fits = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
    expect(fits, "the page scrolls sideways").toBe(true);
    const box = await panel.boundingBox();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(390);
    for (const name of ["Confirm: create the key", "Deny"]) {
      const b = await page.getByRole("button", { name }).boundingBox();
      expect(b!.x).toBeGreaterThanOrEqual(0);
      expect(b!.x + b!.width).toBeLessThanOrEqual(390);
    }
  });
}

test("the History in Settings > All keys labels what the command's requests carry, and says the forwarded address is not verified", async ({ page }) => {
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", (r) => json(r, []));
  await page.route("**/api/me", (r) => json(r, { email: "admin@example.com", name: "Admin", role: "admin", bootstrap: false }));
  await page.route("**/api/config", (r) => json(r, { mode: "direct", accessMode: "enforce" }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/admin/keys", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  const detail = JSON.stringify({ via: "cli", machine: "cli work-mac", request: "req-0123456789", from: "203.0.113.7", forwardedFor: "198.51.100.9" });
  await page.route("**/api/admin/key-events", (r) => json(r, { events: [
    { at: "2026-12-04T10:00:00Z", actor: "person@example.com", action: "create", keyId: "k1", email: "person@example.com", detail },
    { at: "2026-12-04T09:00:00Z", actor: "person@example.com", action: "revoke", keyId: "k0", email: "person@example.com", detail: "plain text stays" },
  ] }));
  await page.goto("/settings/keys");
  const row = page.getByRole("row", { name: /create/ });
  await expect(row).toContainText("Forwarded for (not verified): 198.51.100.9");
  await expect(row).toContainText("Asked from: 203.0.113.7");
  await expect(row).toContainText("Request: req-0123456789");
  await expect(row).not.toContainText("forwardedFor");
  await expect(page.getByRole("row", { name: /revoke/ })).toContainText("plain text stays");
});

test("the address that asked is shown when the Gateway wrote one, and not shown when it did not", async ({ page }) => {
  await setup(page, { lookup: () => ({ status: 200, body: { ...request, from: "203.0.113.7" } }) });
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByTestId("cli-from")).toContainText("203.0.113.7");
  await expect(page.getByTestId("cli-from")).toContainText("not of the computer");
  await expect(page.getByTestId("cli-from")).not.toContainText("does not show who started the command");
});

test("a private address is not presented as the address of the person's network", async ({ page }) => {
  await setup(page, { lookup: () => ({ status: 200, body: { ...request, from: "10.0.12.34", fromShared: true } }) });
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByTestId("cli-from")).toContainText("10.0.12.34");
  await expect(page.getByTestId("cli-from")).toContainText("does not show who started the command");
  await expect(page.getByTestId("cli-from")).not.toContainText("Deny if you do not know it");
  await expect(page.getByTestId("cli-from")).not.toContainText("your network");
});

test("with no address in the answer the page shows no address row", async ({ page }) => {
  await setup(page);
  await page.goto("/cli");
  await page.getByRole("textbox", { name: "Code" }).fill("BCDF-2345");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByTestId("cli-machine")).toBeVisible();
  await expect(page.getByTestId("cli-from")).toHaveCount(0);
});
