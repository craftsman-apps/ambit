import { expect, test, type Page, type Route } from "@playwright/test";
import { signInIfLive } from "./detail-mock";
import { keysSetup, ids } from "./keys-mock";

// Another person signs in, in another tab of the same browser: this tab must not keep the first person's answers (issue 550).
// Every API answer is a mock: see detail-mock.ts for how these specs run. The change is made by the test (switchTo); the tab
// finds out when the window gets focus again (the visibilitychange or focus event), as it does for a person who comes back to
// it, and then loads the page again.
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); }); // the live console (CI) serves no page without a sign-in

async function switchTo(page: Page, person: { email: string; role: string }, keys: object[], event: "focus" | "visibilitychange" = "visibilitychange") {
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", async (route) => {
    const p = new URL(route.request().url()).pathname;
    if (p === "/api/me") return json(route, { ...person, name: person.email.split("@")[0], groups: [], bootstrap: false });
    if (p.startsWith("/api/admin/")) return json(route, { error: "only admins can see this" }, 403);
    if (p === "/api/keys") return json(route, { settings: { enabled: true, inactivityDays: 14, maxDays: 365, lastUsedAvailable: true }, keys, urls: { llm: "http://llm.localtest.me:8080", mcp: "http://mcp.localtest.me:8080/mcp" } });
    return route.fallback();
  });
  // A read that the first page still has open would get the new person's 403 and make the console ask /api/me without any
  // event, so the page finishes its reads first.
  await page.waitForLoadState("networkidle");
  // The event is only scheduled here, because the page loads again when it sees the other person, and that ends an evaluate
  // that still runs in it. A page that has found the other person by itself and is loading already is no error either.
  await page.evaluate((name) => {
    setTimeout(() => (name === "focus" ? window.dispatchEvent(new Event("focus")) : document.dispatchEvent(new Event("visibilitychange", { bubbles: true }))));
  }, event).catch((err: Error) => { if (!err.message.includes("Execution context was destroyed")) throw err; });
}

test("the admin tables go when a non-admin signs in in another tab", async ({ page }) => {
  await keysSetup(page, { role: "admin" });
  await page.goto("/settings/keys");
  await expect(page.getByTestId("key-count")).toBeVisible();
  await expect(page.getByTestId(`key-row-${ids.laptop}`)).toBeVisible();
  await switchTo(page, { email: "user01@example.com", role: "viewer" }, []);
  await expect(page.getByTestId("key-count")).toHaveCount(0);
  await expect(page.getByTestId(`key-row-${ids.laptop}`)).toHaveCount(0);
  await expect(page.getByRole("alert").filter({ hasText: /admins/i }).first()).toBeVisible();
});

test("a key page of the first person is not a 'deleted' record for the second person", async ({ page }) => {
  await keysSetup(page, { role: "viewer" });
  await page.goto(`/keys/${ids.mine}`);
  await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toBeVisible();
  await switchTo(page, { email: "user02@example.com", role: "viewer" }, []);
  await expect(page.getByTestId("deleted-banner")).toHaveCount(0);
  await expect(page.getByText(`There is no key named ${ids.mine}.`)).toBeVisible();
  await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toHaveCount(0);
});

test("the same person signing in again keeps the page as it was (a deleted key is still shown as deleted)", async ({ page }) => {
  await keysSetup(page, { role: "viewer" });
  await page.goto(`/keys/${ids.mine}`);
  await expect(page.getByRole("heading", { level: 1, name: "work laptop" })).toBeVisible();
  await switchTo(page, { email: "user01@example.com", role: "viewer" }, []); // same person; the key was deleted meanwhile
  await expect(page.getByTestId("deleted-banner")).toBeVisible();
});

test("coming back to the tab with the window focus alone is enough to find the other person", async ({ page }) => {
  await keysSetup(page, { role: "admin" });
  await page.goto("/settings/keys");
  await expect(page.getByTestId(`key-row-${ids.laptop}`)).toBeVisible();
  await switchTo(page, { email: "user01@example.com", role: "viewer" }, [], "focus");
  await expect(page.getByTestId(`key-row-${ids.laptop}`)).toHaveCount(0);
});
