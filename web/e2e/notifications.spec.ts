import { expect, test, type Page, type Route } from "@playwright/test";

// Settings → Dependencies shows the delivery log of the notification sender (docs/notifications.md): the last send, the last
// failure and the last attempts, and never an address or a message body. Every /api call is answered here with made-up data,
// so nothing reaches a cluster. Run only by file path: npx playwright test e2e/notifications.spec.ts

// Against a console (make test-ui) a page address works only with a session, so the bootstrap admin signs in first (as in shell.spec.ts).
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
test.beforeEach(async ({ page }) => {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toBeVisible();
});

const at = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 6e4).toISOString();
const dep = { name: "Gateway", purpose: "Routes every request", mode: "required", whenDown: "Nothing is served.", healthy: true, detail: "ready" };
const log = [
  { time: at(1), event: "capture_viewed", result: "sent", status: 204 },
  { time: at(5), event: "server_request_waiting", result: "failed", status: 500, reason: "unexpected answer" },
  { time: at(65), event: "server_tools_changed", result: "failed", status: 0, reason: "timeout" },
];

async function mock(page: Page, notifications: unknown) {
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route(/\/(api|auth)\//, (route) => {
    switch (new URL(route.request().url()).pathname) {
      case "/api/me": return json(route, { email: "admin@example.com", name: "admin", role: "admin", groups: [], bootstrap: false });
      case "/api/config": return json(route, { mode: "direct", accessMode: "enforce", version: "0.8.0" });
      case "/api/dependencies": return json(route, [dep]);
      case "/api/keys": case "/api/admin/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [] });
      case "/api/notifications": return json(route, notifications);
      default: return json(route, []);
    }
  });
}

test("shows the last send, the last failure and the log, and nothing that is secret", async ({ page }) => {
  await mock(page, { enabled: true, lastSend: log[0], lastFailure: log[1], dropped: 2, log });
  await page.goto("/settings/dependencies");
  const box = page.getByTestId("notifications");
  await expect(box.getByRole("heading", { name: "Notifications" })).toBeVisible();
  await expect(page.getByTestId("notify-last-send")).toContainText("capture_viewed, HTTP 204");
  await expect(page.getByTestId("notify-last-failure")).toContainText("server_request_waiting, HTTP 500, unexpected answer");
  await box.getByText("The last 3 attempts").click();
  await expect(box.getByRole("row")).toHaveCount(4);
  await expect(box.getByRole("row", { name: /server_tools_changed/ })).toContainText("failed: timeout");
  expect(await box.innerText()).not.toMatch(/https?:\/\//);
});

test("says so when nothing was sent or failed yet", async ({ page }) => {
  await mock(page, { enabled: true, lastSend: null, lastFailure: null, dropped: 0, log: [] });
  await page.goto("/settings/dependencies");
  await expect(page.getByTestId("notify-last-send")).toHaveText("none since the console started");
  await expect(page.getByTestId("notify-last-failure")).toHaveText("none since the console started");
});

test("shows nothing when notifications are off", async ({ page }) => {
  await mock(page, { enabled: false, lastSend: null, lastFailure: null, dropped: 0, log: [] });
  await page.goto("/settings/dependencies");
  await expect(page.getByTestId("dep-Gateway")).toBeVisible();
  await expect(page.getByTestId("notifications")).toHaveCount(0);
});
