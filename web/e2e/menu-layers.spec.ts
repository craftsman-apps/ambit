import { expect, test, type Page, type Route } from "@playwright/test";
import { menu } from "./nav";

// Issue 708: the menu is above all page content. In the middle layout (768 to 1279 px, seen at about 1040 px) a section's
// page list opens as a layer on top of the page; the Help and Account panels open beside the rail. At several points of each,
// the topmost element must belong to the menu, on the three pages that have the most positioned content: Overview, Usage, Audit.
// Every /api call is answered here with made-up data, so nothing reaches a cluster:
//   cd web && npx vite --port 5197   (its /api proxy is never used)
//   AMBIT_URL=http://localhost:5197 npx playwright test e2e/menu-layers.spec.ts
// Run only by file path, never by a bare word filter.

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

const MIDDLE = { width: 1040, height: 800 };
const day = (back: number) => new Date(Date.now() - back * 864e5).toISOString().slice(0, 10);
const call = (n: number) => ({ time: new Date(Date.now() - n * 6e4).toISOString(), email: `user0${n}@example.com`, method: "tools/call", server: "jira", tool: "create_issue", model: "", status: "403", error: "authorization failed", agent: "" });
const daily = [{ day: day(1), kind: "llm", requests: 80, refused: 2, failed: 1 }, { day: day(0), kind: "llm", requests: 30, refused: 1, failed: 0 }];
const figures = { requests: 110, refused: 3, failed: 1, wouldRefuse: 0, inputTokens: 1000, outputTokens: 500, unpricedTokens: 0, cost: 12.34 };

async function mock(page: Page) {
  const json = (route: Route, body: unknown) => route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  await page.route(/\/(api|auth)\//, (route) => {
    const p = new URL(route.request().url()).pathname;
    switch (p) {
      case "/api/me": return json(route, { email: "user10@example.com", name: "user10", role: "admin", groups: ["eng"], bootstrap: false });
      case "/api/config": return json(route, { mode: "direct", accessMode: "enforce", version: "0.7.1" });
      case "/api/usage/summary": return json(route, { summary: true, from: `${day(6)}T00:00:00Z`, to: `${day(-1)}T00:00:00Z`, days: 7, countedSince: "", filters: "none", unpricedModels: [], totals: figures, daily, models: [], previous: { from: `${day(13)}T00:00:00Z`, to: `${day(6)}T00:00:00Z`, totals: figures, daily, models: [] } });
      case "/api/usage/breakdown": return json(route, { by: new URL(route.request().url()).searchParams.get("by"), from: "", to: "", countedSince: "", filters: "none", top: 10, names: 0, rows: [], costNote: "" });
      case "/api/audit": return json(route, { calls: [call(1), call(2), call(3)], total: 3 });
      case "/api/keys": case "/api/admin/keys": return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [] });
      case "/api/agents": return json(route, { agents: [], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } });
      default: return json(route, p.startsWith("/api/") ? [] : {});
    }
  });
}

// True when the topmost element at each of a grid of points inside the box belongs to the menu.
const menuOnTop = (page: Page, selector: string) => page.evaluate((sel) => {
  const box = document.querySelector(sel)?.getBoundingClientRect();
  if (!box || box.width === 0) return { ok: false, why: `${sel} is not shown` };
  const nav = document.querySelector('nav[aria-label="Console"]');
  const misses: string[] = [];
  for (const fx of [0.1, 0.5, 0.9]) for (const fy of [0.1, 0.3, 0.5, 0.7, 0.9]) {
    const x = box.left + box.width * fx, y = box.top + box.height * fy;
    const top = document.elementFromPoint(x, y);
    if (!top || !nav?.contains(top)) misses.push(`${Math.round(x)},${Math.round(y)} -> ${top?.tagName}.${(top as HTMLElement | null)?.className?.toString().slice(0, 40)}`);
  }
  return { ok: misses.length === 0, why: misses.join("; ") };
}, selector);

// A page can draw its own layers (a dropdown, a handle, a sticky header; issue #712). The pages here have little of that, so
// this puts one over the whole main area, at the level of the highest page layer (--z-raised) and the page's own stacking
// context: where the menu has no level of its own, this probe is on top of the page list, and the check fails.
const coverPage = (page: Page) => page.evaluate(() => {
  const main = document.querySelector("main");
  if (!main) throw new Error("no main element");
  const probe = document.createElement("div");
  probe.setAttribute("data-testid", "page-cover");
  probe.style.cssText = "position:fixed;inset:0;z-index:" + getComputedStyle(document.documentElement).getPropertyValue("--z-raised").trim() + ";background:rgba(255,0,0,.05)";
  main.appendChild(probe);
});

for (const [path, section, h1] of [["/", "Govern", "Overview"], ["/usage", "Evidence", "Usage"], ["/audit", "Evidence", "Audit"]] as const) {
  test.describe(`${h1} at ${MIDDLE.width} px`, () => {
    test.beforeEach(async ({ page }) => {
      await page.setViewportSize(MIDDLE);
      await mock(page);
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1, name: h1 })).toBeVisible();
    });

    test("the page list layer is above the page", async ({ page }) => {
      await menu(page).getByRole("button", { name: new RegExp(`^${section}`) }).click();
      await expect(page.locator("#menu-layer")).toBeVisible();
      await coverPage(page);
      expect(await menuOnTop(page, "#menu-layer")).toEqual({ ok: true, why: "" });
    });

    test("the Help and Account panels are above the page", async ({ page }) => {
      for (const name of ["Help", "Account"]) {
        await menu(page).getByRole("button", { name, exact: true }).click();
        const panel = page.locator(`#${await menu(page).getByRole("button", { name, exact: true }).getAttribute("aria-controls")}`);
        await expect(panel).toBeVisible();
        await coverPage(page);
        expect(await menuOnTop(page, `#${await panel.getAttribute("id")}`)).toEqual({ ok: true, why: "" });
        await page.keyboard.press("Escape");
      }
    });

    test("a rail tooltip is above the page", async ({ page }) => {
      await menu(page).getByRole("button", { name: new RegExp(`^${section}`) }).hover();
      await expect(page.getByRole("tooltip")).toBeVisible();
      await coverPage(page);
      expect(await menuOnTop(page, '[role="tooltip"]')).toEqual({ ok: true, why: "" });
    });
  });
}
