import { expect, test, type Page, type Route } from "@playwright/test";
import { signInIfLive } from "./detail-mock";

// The line above the Audit page's results for the times in which records can be missing (issue 1136). Every API answer is a
// mock. A live console serves no page without a sign-in, so it signs in there first.
const gap = (i: number, extra: Record<string, string> = {}) => ({
  from: `2026-12-23T10:${String(50 - i).padStart(2, "0")}:05Z`, to: `2026-12-23T10:${String(50 - i).padStart(2, "0")}:07Z`, part: "gateway", reason: "unclean-stop", ...extra,
});

test.beforeEach(async ({ page }) => { await signInIfLive(page); });

async function open(page: Page, gaps: unknown[]) {
  const json = (route: Route, body: unknown) => route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", (r) => json(r, []));
  await page.route("**/api/me", (r) => json(r, { email: "user10@example.com", name: "User10", role: "admin", bootstrap: false }));
  await page.route("**/api/keys*", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  await page.route("**/api/config", (r) => json(r, { mode: "direct", accessMode: "enforce" }));
  await page.route("**/api/admin/keys", (r) => json(r, { settings: { enabled: true }, keys: [] }));
  const seen: URLSearchParams[] = [];
  await page.route("**/api/audit?*", (r) => json(r, { calls: [], total: 0, limited: false }));
  await page.route("**/api/audit/gaps?*", (r) => { seen.push(new URL(r.request().url()).searchParams); return json(r, { gaps }); });
  await page.goto("/audit?from=2026-12-23&to=2026-12-23");
  await expect(page.getByTestId("audit-count")).toBeVisible();
  return seen;
}

test("no line when no record can be missing", async ({ page }) => {
  const seen = await open(page, []);
  await expect.poll(() => seen.length).toBeGreaterThan(0);
  expect([seen[0].get("from"), seen[0].get("to")]).toEqual(["2026-12-23", "2026-12-24"]);
  await expect(page.getByText("Records can be missing")).toHaveCount(0);
});

test("one time with missing records", async ({ page }) => {
  await open(page, [{ from: "2026-12-23T10:41:05Z", to: "2026-12-23T10:41:07Z", part: "gateway", reason: "unclean-stop" }]);
  await expect(page.getByTestId("problems")).toHaveText("Records can be missing: 2026-12-23 10:41:05 to 10:41:07 UTC. A gateway stopped without a clean end.");
});

for (const colorScheme of ["light", "dark"] as const) {
  test(`seven times: the five newest and the number of the others, at 390 px in ${colorScheme} mode`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme });
    await open(page, [
      gap(0, { part: "collector", reason: "no-collector" }),
      gap(1, { part: "collector", reason: "store-away" }),
      gap(2, { part: "guard", reason: "pod-lost" }),
      gap(3), gap(4), gap(5), gap(6),
    ]);
    const lines = page.getByTestId("problems").getByRole("status");
    await expect(lines).toHaveText([
      "Records can be missing: 2026-12-23 10:50:05 to 10:50:07 UTC. No audit collector was ready.",
      "Records can be missing: 2026-12-23 10:49:05 to 10:49:07 UTC. The audit collector stopped while ClickHouse was not ready, or shortly before or after that.",
      "Records can be missing: 2026-12-23 10:48:05 to 10:48:07 UTC. The guard disappeared without a clean end.",
      "Records can be missing: 2026-12-23 10:47:05 to 10:47:07 UTC. A gateway stopped without a clean end.",
      "Records can be missing: 2026-12-23 10:46:05 to 10:46:07 UTC. A gateway stopped without a clean end.",
      "Records can also be missing at 2 other times in this period.",
    ]);
    for (const line of await lines.all()) {
      const box = (await line.boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(390);
    }
  });
}
