import { expect, test, type Page, type Route } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";
import { menu } from "./nav";

// The console shell (issue #493): sections rail and page list, collapse and resize, layers on a tablet, the drawer on
// a phone, the right column at three widths, the Help and account panels. Every /api call is answered here with made-up
// data (people at example.com), so these tests send nothing to the cluster and run against any console build:
// `AMBIT_URL=http://localhost:5173 npx playwright test e2e/shell.spec.ts` against `npx vite --port 5173`. Against a
// console (make test-ui) a page address works only with a session, so the bootstrap admin signs in first (as in
// forms.spec.ts), before any answer is mocked.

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

const WIDE = { width: 1280, height: 800 };
const TABLET = { width: 1024, height: 768 };
const PHONE = { width: 390, height: 844 };

const rule = { name: "eng", groups: ["eng"], users: [], allSignedIn: false, models: ["gpt"], servers: [], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "admin@example.com" };
const waiting = { name: "req-jira", serverName: "jira", displayName: "Jira", image: "", url: "https://mcp.example.com/mcp", connection: "", transport: "streamable-http", reason: "Triage tickets.",
  requestedBy: "user08@example.com", requestedAt: "2026-10-12T09:00:00Z", decision: "", decidedBy: "", decidedAt: null, comment: "", pullRequest: "", state: "", note: "" };

async function mock(page: Page, role: "admin" | "viewer" = "admin", version = "0.7.0") {
  const data: Record<string, unknown> = {
    "/api/me": { email: `user10@example.com`, name: "user10", role, groups: ["eng"], bootstrap: false },
    "/api/config": { mode: "direct", accessMode: "enforce", version },
    "/api/access-rules": [rule],
    "/api/access-rules/eng": { ...rule, effective: [{ model: "gpt", modelName: "gpt-x", cel: "jwt.groups.exists(g, g == 'eng')" }], effectiveServers: [] },
    "/api/server-requests": [waiting],
    "/api/me/access": { groups: ["eng"], models: ["gpt"], servers: [] },
    "/api/me/budget": { budgets: [], countsMissing: false },
    "/api/agents": { agents: [], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } },
    "/api/admin/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [] },
    "/api/admin/service-accounts": { settings: { enabled: true, maxDays: 90 }, accounts: [], urls: { llm: "http://llm.example.com", mcp: "http://mcp.example.com/mcp" } },
    "/api/offboarding": { scimURL: "https://console.example.com/scim/v2", records: [] },
    "/api/evidence": { exports: [], running: false, maxDays: 366, maxRows: 1000000, retention: "8760h", retentionFrom: "helm", history: [] },
    "/api/login-options": { bootstrap: false, namespace: "ambit-system", sso: [] },
    "/api/apps": { callbackURL: "https://console.example.com/callback", apps: [] },
    "/api/keys": { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [], urls: { llm: "http://llm.example.com", mcp: "http://mcp.example.com/mcp" } },
  };
  await page.route(/\/(api|auth)\//, (route: Route) => {
    const p = new URL(route.request().url()).pathname;
    if (p in data) return route.fulfill({ json: data[p] });
    return route.fulfill({ status: p.startsWith("/api/") && !p.includes(".") ? 200 : 404, json: [] });
  });
}
async function open(page: Page, path: string, size = WIDE, role: "admin" | "viewer" = "admin") {
  await page.setViewportSize(size);
  await mock(page, role);
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
}
const section = (page: Page, name: string) => menu(page).getByRole("button", { name: new RegExp(`^${name}`) });
const pages = (page: Page) => menu(page).getByRole("link");
const saved = (page: Page, key: string) => page.evaluate((k) => localStorage.getItem(k), key);
const noSidewaysScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);

test.describe("menu: sections and pages", () => {
  test("an admin sees four sections, and each lists its pages in the designed order", async ({ page }) => {
    await open(page, "/");
    await expect(menu(page).locator("button[aria-pressed]")).toHaveText([/^Govern/, /^Evidence/, /^You/, /^Settings/]);
    await expect(pages(page)).toHaveText([/^Overview/, /^Models/, /^Access rules/, /^MCP servers/, /^Budgets/]);
    await section(page, "Evidence").click();
    await expect(pages(page)).toHaveText(["Audit", "Sessions", "Usage", "Savings"]);
    await section(page, "You").click();
    await expect(pages(page)).toHaveText(["My connections", "My keys", "Agents"]);
    await section(page, "Settings").click();
    await expect(pages(page)).toHaveText(["Sign-in", "Apps", "All keys", "Service accounts", "Offboarding", "Evidence export", "Content capture", "Dependencies"]);
  });

  test("the Overview cards keep the menu's order for the areas they share: Models, MCP servers, then Budgets (e2e/overview.spec.ts has the rest)", async ({ page }) => {
    await open(page, "/");
    const cards = page.getByTestId("overview-cards").getByRole("heading", { level: 2 });
    await expect(cards).toHaveText(["Health", "Models", "MCP servers", "Refusals and guard", "Agents and keys", "Budgets"]);
  });

  test("a viewer sees only Govern and You, without Budgets", async ({ page }) => {
    await open(page, "/", WIDE, "viewer");
    await expect(menu(page).locator("button[aria-pressed]")).toHaveText([/^Govern/, /^You/]);
    await expect(pages(page)).toHaveText([/^Overview/, /^Models/, /^Access rules/, /^MCP servers/]);
  });

  test("a sub-page keeps its menu item highlighted: exactly one link has aria-current, and Overview is not it", async ({ page }) => {
    await page.setViewportSize(WIDE);
    await mock(page, "admin");
    await page.goto("/settings/apps/add/github");
    await expect(menu(page)).toBeVisible();
    const current = menu(page).locator("[aria-current='page']");
    await expect(current).toHaveCount(1);
    await expect(current).toHaveText("Apps");
    await expect(section(page, "Settings")).toHaveAttribute("aria-pressed", "true");
    // The home page is the one exact match: no other page makes Overview current.
    await page.goto("/models");
    await expect(menu(page).locator("[aria-current='page']")).toHaveText("Models");
    await page.goto("/");
    await expect(menu(page).locator("[aria-current='page']")).toHaveText("Overview");
  });

  test("exactly one link has aria-current, and the list follows the page across sections", async ({ page }) => {
    await open(page, "/models");
    const current = menu(page).locator("[aria-current='page']");
    await expect(current).toHaveCount(1);
    await expect(current).toHaveText("Models");
    await expect(section(page, "Govern")).toHaveAttribute("aria-pressed", "true");
    // Looking at another section does not change the page; its list has no current link.
    await section(page, "Settings").click();
    await expect(section(page, "Settings")).toHaveAttribute("aria-pressed", "true");
    await expect(menu(page).locator("[aria-current='page']")).toHaveCount(0);
    await menu(page).getByRole("link", { name: "Apps" }).click();
    await expect(page).toHaveURL(/\/settings\/apps$/);
    await expect(section(page, "Settings")).toHaveAttribute("aria-pressed", "true");
    await expect(menu(page).locator("[aria-current='page']")).toHaveText("Apps");
    // A link in the page (not in the menu) to a page of another section brings that section's list back.
    await page.goto("/");
    await section(page, "You").click();
    await page.getByRole("main").getByRole("link", { name: /^Models/ }).click();
    await expect(page).toHaveURL(/\/models$/);
    await expect(section(page, "Govern")).toHaveAttribute("aria-pressed", "true");
    await expect(menu(page).locator("[aria-current='page']")).toHaveText("Models");
  });

  test("a page opened by its address shows its own section", async ({ page }) => {
    await open(page, "/settings/keys");
    await expect(section(page, "Settings")).toHaveAttribute("aria-pressed", "true");
    await expect(menu(page).locator("[aria-current='page']")).toHaveText("All keys");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("All keys");
  });

  test("the two key pages and the export page have their own names", async ({ page }) => {
    await open(page, "/keys");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("My keys");
    await open(page, "/settings/evidence");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Evidence export");
  });

  test("badges say their words: waiting requests on the page and its section", async ({ page }) => {
    await open(page, "/");
    await expect(menu(page).getByRole("link", { name: /^MCP servers\s*,\s*1 request waiting for an approver/ })).toBeVisible();
    await expect(section(page, "Govern")).toContainText("1 thing needs you");
    await expect(section(page, "Evidence")).not.toContainText("need");
  });
});

test("one rule for needs attention: a model or server that is not ready counts, a ready one does not", async ({ page }) => {
  await page.setViewportSize(WIDE);
  await mock(page);
  const model = (name: string, ready: string) => ({ name, displayName: name, model: "x", provider: "OpenAI", allowedGroups: [], allowedUsers: [], allSignedIn: true, ready, message: "", price: null, keySecret: "", consoleKey: false });
  await page.route("**/api/models", (r) => r.fulfill({ json: [model("a", "True"), model("b", "Unknown"), model("c", "False")] }));
  await page.goto("/");
  await expect(menu(page).getByRole("link", { name: /^Models\s*,\s*2 need attention/ })).toBeVisible();
  await expect(menu(page).getByRole("link", { name: /^Access rules$/ })).toBeVisible(); // its rule is ready: no badge
});

// Issue 506 item 5: the two marks differ by shape and text, not by color only.
test.describe("the marks of 'waiting' and 'needs attention' differ without color", () => {
  const down = { name: "ambit-gateway", purpose: "x", mode: "x", whenDown: "x", healthy: false, detail: "no answer" };
  for (const [scheme, forced] of [["light", "none"], ["dark", "none"], ["light", "active"]] as const) {
    test(`rail dots: a round dot and a diamond; page badges: text and an alert icon (${scheme}, forced colors ${forced})`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme, forcedColors: forced });
      await page.setViewportSize(WIDE);
      await mock(page);
      await page.route("**/api/dependencies", (r) => r.fulfill({ json: [down] }));
      await page.goto("/");
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      const waiting = section(page, "Govern").locator('[data-mark="waiting"]'); // one server request waits
      const attention = section(page, "Settings").locator('[data-mark="attention"]'); // a part of Ambit is down
      await expect(waiting).toBeVisible();
      await expect(attention).toBeVisible();
      const shape = (l: ReturnType<Page["locator"]>) => l.evaluate((e) => { const c = getComputedStyle(e), r = e.getBoundingClientRect(); return { radius: c.borderTopLeftRadius, rotated: c.rotate !== "none", w: Math.round(r.width) }; });
      const a = await shape(attention), w = await shape(waiting);
      expect(a.rotated).toBe(true); // a diamond
      expect(w.rotated).toBe(false); // a round dot
      expect(parseFloat(w.radius)).toBeGreaterThanOrEqual(4);
      expect(parseFloat(a.radius)).toBeLessThan(4);
      // In forced colors the fill is the system text color, so the shape stays visible.
      if (forced === "active") expect(await attention.evaluate((e) => getComputedStyle(e).backgroundColor)).not.toBe("rgba(0, 0, 0, 0)");
      // The page list: "waiting" is text, "needs attention" has an icon and the count.
      await section(page, "Settings").click();
      const dependencies = menu(page).getByRole("link", { name: /^Dependencies/ });
      await expect(dependencies.locator("svg").last()).toBeVisible();
      await expect(dependencies).toContainText("1 not answering"); // for screen readers
      await section(page, "Govern").click();
      await expect(menu(page).getByRole("link", { name: /^MCP servers/ })).toContainText("1 new");
      // The accessible names stay.
      await expect(section(page, "Settings")).toContainText("1 thing needs you");
      if (forced === "none") expect((await new AxeBuilder({ page }).analyze()).violations.map((v) => v.id)).toEqual([]); // axe does not check colors in forced-colors mode
    });
  }
});

test.describe("menu: collapse and resize (1280 px)", () => {
  test("the menu width can be changed without dragging, with visible buttons, and it is remembered (WCAG 2.5.7)", async ({ page }) => {
    await open(page, "/models");
    const handle = menu(page).getByRole("separator", { name: "Resize menu" });
    const group = menu(page).getByRole("group", { name: "Width of menu" });
    await expect(group).toBeVisible();
    await expect(handle).toHaveAttribute("aria-valuenow", "208");
    await group.getByRole("button", { name: "Make menu wider" }).click();
    await expect(handle).toHaveAttribute("aria-valuenow", "240");
    await group.getByRole("button", { name: "Make menu narrower" }).focus();
    await page.keyboard.press("Enter");
    await page.keyboard.press("Enter");
    await expect(handle).toHaveAttribute("aria-valuenow", "176");
    expect(JSON.parse((await saved(page, "ambit-menu"))!)).toEqual({ width: 176, collapsed: false });
    await page.keyboard.press("Enter");
    await expect(handle).toHaveAttribute("aria-valuenow", "160");
    await expect(group.getByRole("button", { name: "Make menu narrower" })).toHaveAttribute("aria-disabled", "true");
    await page.keyboard.press("Enter"); // at the minimum: nothing happens, the menu does not collapse
    await expect(handle).toHaveAttribute("aria-valuenow", "160");
    await group.getByRole("button", { name: "Reset width of menu" }).click();
    await expect(handle).toHaveAttribute("aria-valuenow", "208");
    await group.getByRole("button", { name: "Make menu wider" }).click();
    await page.reload();
    await expect(menu(page).getByRole("separator", { name: "Resize menu" })).toHaveAttribute("aria-valuenow", "240");
    expect((await new AxeBuilder({ page }).analyze()).violations.map((v) => v.id)).toEqual([]);
  });

  test("the collapse button turns the page list into a rail and the choice is remembered", async ({ page }) => {
    await open(page, "/models");
    const button = menu(page).getByRole("button", { name: "Collapse menu" });
    await expect(button).toHaveAttribute("aria-expanded", "true");
    await expect(page.locator("#menu-pages")).toBeVisible();
    await button.click();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await expect(menu(page).getByRole("button", { name: "Expand menu" })).toHaveAttribute("aria-expanded", "false");
    await page.reload();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await menu(page).getByRole("button", { name: "Expand menu" }).click();
    await page.reload();
    await expect(page.locator("#menu-pages")).toBeVisible();
    await expect(menu(page).getByRole("button", { name: "Collapse menu" })).toBeVisible();
  });

  test("the handle is a separator: arrow keys, Home and End, collapse below the minimum, double click reset", async ({ page }) => {
    await open(page, "/models");
    const handle = menu(page).getByRole("separator", { name: "Resize menu" });
    await expect(handle).toHaveAttribute("aria-valuenow", "208");
    await handle.focus();
    await page.keyboard.press("ArrowRight");
    await expect(handle).toHaveAttribute("aria-valuenow", "224");
    await page.keyboard.press("Shift+ArrowRight");
    await expect(handle).toHaveAttribute("aria-valuenow", "288");
    await page.keyboard.press("End");
    await expect(handle).toHaveAttribute("aria-valuenow", "320");
    await page.keyboard.press("ArrowRight");
    await expect(handle).toHaveAttribute("aria-valuenow", "320"); // the maximum holds
    await page.keyboard.press("Home");
    await expect(handle).toHaveAttribute("aria-valuenow", "160");
    await page.keyboard.press("ArrowLeft"); // below the minimum: collapsed
    await expect(handle).toHaveAttribute("aria-valuenow", "0");
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await page.keyboard.press("ArrowRight"); // from the rail: opens at the minimum
    await expect(handle).toHaveAttribute("aria-valuenow", "160");
    await handle.dblclick();
    await expect(handle).toHaveAttribute("aria-valuenow", "208");
  });

  test("dragging the handle sets the width, the limits hold, the width is remembered", async ({ page }) => {
    await open(page, "/models");
    const handle = menu(page).getByRole("separator", { name: "Resize menu" });
    const box = (await handle.boundingBox())!;
    const y = box.y + box.height / 2, x = box.x + box.width / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + 60, y, { steps: 5 });
    await page.mouse.up();
    await expect(handle).toHaveAttribute("aria-valuenow", "268");
    await expect(page.locator("#menu-pages")).toHaveCSS("width", "268px");
    await page.reload();
    await expect(menu(page).getByRole("separator", { name: "Resize menu" })).toHaveAttribute("aria-valuenow", "268");
    // Far to the right: stops at the maximum.
    const b2 = (await handle.boundingBox())!;
    await page.mouse.move(b2.x + b2.width / 2, y);
    await page.mouse.down();
    await page.mouse.move(b2.x + 400, y, { steps: 5 });
    await page.mouse.up();
    await expect(handle).toHaveAttribute("aria-valuenow", "320");
    // Far to the left: collapses into the rail.
    const b3 = (await handle.boundingBox())!;
    await page.mouse.move(b3.x + b3.width / 2, y);
    await page.mouse.down();
    await page.mouse.move(b3.x - 300, y, { steps: 8 });
    await page.mouse.up();
    await expect(handle).toHaveAttribute("aria-valuenow", "0");
    await page.reload();
    await expect(menu(page).getByRole("separator", { name: "Resize menu" })).toHaveAttribute("aria-valuenow", "0");
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    // Dragging the rail open expands it.
    const b4 = (await menu(page).getByRole("separator", { name: "Resize menu" }).boundingBox())!;
    await page.mouse.move(b4.x + b4.width / 2, y);
    await page.mouse.down();
    await page.mouse.move(b4.x + 200, y, { steps: 5 });
    await page.mouse.up();
    await expect(page.locator("#menu-pages")).toBeVisible();
    await expect(menu(page).getByRole("separator", { name: "Resize menu" })).not.toHaveAttribute("aria-valuenow", "0");
  });

  test("a damaged saved value is ignored", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("ambit-menu", '{"width":"wide","collapsed":3}'));
    await open(page, "/models");
    await expect(menu(page).getByRole("separator", { name: "Resize menu" })).toHaveAttribute("aria-valuenow", "208");
  });
});

test.describe("menu: expand in the middle layout (768 to 1279 px, issue 707)", () => {
  const expand = (page: Page) => menu(page).getByRole("button", { name: "Expand menu" });
  const collapse = (page: Page) => menu(page).getByRole("button", { name: "Collapse menu" });
  const mainWidth = (page: Page) => page.locator("main").evaluate((m) => m.getBoundingClientRect().width);

  test("the button is in the rail; Expand docks the page list beside the page, Collapse returns to the rail", async ({ page }) => {
    await open(page, "/models", TABLET);
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await expect(expand(page)).toHaveAttribute("aria-expanded", "false");
    await expect(expand(page)).toHaveAttribute("aria-controls", "menu-pages");
    const rail = await mainWidth(page);
    await expand(page).click();
    await expect(page.locator("#menu-pages")).toBeVisible();
    await expect(pages(page)).toHaveText([/^Overview/, /^Models/, /^Access rules/, /^MCP servers/, /^Budgets/]);
    await expect(collapse(page)).toHaveAttribute("aria-expanded", "true");
    await expect(menu(page).getByRole("separator")).toHaveCount(0);
    expect(await mainWidth(page)).toBeLessThan(rail);
    await collapse(page).click();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    expect(await mainWidth(page)).toBe(rail);
    await section(page, "Evidence").click();
    await expect(page.locator("#menu-layer")).toBeVisible();
  });

  test("it works from the keyboard, and the focus stays on the button", async ({ page }) => {
    await open(page, "/models", TABLET);
    await expand(page).focus();
    await page.keyboard.press("Enter");
    await expect(page.locator("#menu-pages")).toBeVisible();
    await expect(collapse(page)).toBeFocused();
    await page.keyboard.press("Space");
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await expect(expand(page)).toBeFocused();
  });

  test("the state is kept after a reload, in both states", async ({ page }) => {
    await open(page, "/models", TABLET);
    await expand(page).click();
    await page.reload();
    await expect(page.locator("#menu-pages")).toBeVisible();
    await expect(collapse(page)).toBeVisible();
    await collapse(page).click();
    await page.reload();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await expect(expand(page)).toBeVisible();
  });

  test("at 768 px with the list docked, no page scrolls sideways", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("ambit-menu-tablet", JSON.stringify({ width: 208, collapsed: false })));
    await page.setViewportSize({ width: 768, height: 800 });
    await mock(page);
    for (const path of ["/", "/models", "/access-rules?rule=eng", "/servers", "/servers/new", "/budgets", "/audit", "/usage", "/savings", "/connections", "/keys", "/agents",
      "/settings/sign-in", "/settings/apps", "/settings/keys", "/settings/service-accounts", "/settings/offboarding", "/settings/evidence", "/settings/dependencies"]) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await expect(page.locator("#menu-pages")).toBeVisible();
      await page.waitForLoadState("networkidle");
      const wide = await page.evaluate(() => [...document.body.querySelectorAll("*")].filter((e) => e.getBoundingClientRect().right > innerWidth + 1 && !(function clipped(n: Element | null): boolean { return !!n && n !== document.body && (getComputedStyle(n).overflowX !== "visible" || clipped(n.parentElement)); })(e.parentElement)).slice(0, 3).map((e) => `${e.tagName}.${String((e as HTMLElement).className).slice(0, 50)}`));
      expect(await noSidewaysScroll(page), `${path} scrolls sideways; wider than the window: ${wide.join(" | ")}`).toBe(true);
    }
  });

  test("a pinned layer is gone after a resize through a docked layout", async ({ page }) => {
    await page.addInitScript(() => { if (!localStorage.getItem("ambit-menu-tablet")) localStorage.setItem("ambit-menu-tablet", JSON.stringify({ width: 208, collapsed: false })); });
    await open(page, "/models", WIDE);
    await collapse(page).click();
    await section(page, "Evidence").click();
    await expect(page.locator("#menu-layer")).toBeVisible();
    await page.setViewportSize(TABLET); // docked here
    await expect(page.locator("#menu-pages")).toBeVisible();
    await expect(section(page, "Evidence")).toBeFocused(); // the layer had the focus: it moves to the button, not to <body>
    await page.setViewportSize(WIDE);
    await expect(page.locator("#menu-layer")).toHaveCount(0);
    await expect(section(page, "Evidence")).toBeFocused();
  });

  test("an open layer closes when the list is docked", async ({ page }) => {
    await open(page, "/models", TABLET);
    await section(page, "Evidence").click();
    await expect(page.locator("#menu-layer")).toBeVisible();
    await expand(page).click();
    await expect(page.locator("#menu-layer")).toHaveCount(0);
    await expect(page.locator("#menu-pages")).toBeVisible();
  });

  test("the middle and the wide layout save their state apart", async ({ page }) => {
    await open(page, "/models", TABLET);
    await expand(page).click();
    expect(await saved(page, "ambit-menu")).toBeNull();
    expect(JSON.parse((await saved(page, "ambit-menu-tablet"))!).collapsed).toBe(false);
    // Wide is open by default, whatever the middle layout says; collapsing there does not change the middle one.
    await page.setViewportSize(WIDE);
    await expect(collapse(page)).toBeVisible();
    await collapse(page).click();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    await page.setViewportSize(TABLET);
    await expect(page.locator("#menu-pages")).toBeVisible();
    await collapse(page).click();
    await page.setViewportSize(WIDE);
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    expect(JSON.parse((await saved(page, "ambit-menu"))!).collapsed).toBe(true);
  });

  test("a stored width out of range is clamped in the wide layout; the middle layout ignores a stored width", async ({ page }) => {
    await page.addInitScript(() => { localStorage.setItem("ambit-menu", '{"width":5000,"collapsed":false}'); localStorage.setItem("ambit-menu-tablet", '{"width":5000,"collapsed":false}'); });
    await open(page, "/models", WIDE);
    await expect(menu(page).getByRole("separator", { name: "Resize menu" })).toHaveAttribute("aria-valuenow", "320");
    expect((await page.locator("#menu-pages").boundingBox())!.width).toBe(320);
    await page.setViewportSize(TABLET);
    await expect(page.locator("#menu-pages")).toHaveCSS("width", "208px"); // no resize handle here: the default width (#712)
    expect(await noSidewaysScroll(page)).toBe(true);
  });

  test("an old middle-layout record with a width is read, and no width is written back", async ({ page }) => {
    await page.addInitScript(() => { if (!localStorage.getItem("ambit-menu-tablet")) localStorage.setItem("ambit-menu-tablet", JSON.stringify({ width: 300, collapsed: false })); });
    await open(page, "/models", TABLET);
    await expect(page.locator("#menu-pages")).toBeVisible(); // keeps its collapsed flag (expanded)
    expect((await page.locator("#menu-pages").boundingBox())!.width).toBe(208);
    await collapse(page).click();
    expect(JSON.parse((await saved(page, "ambit-menu-tablet"))!)).toEqual({ collapsed: true });
    await page.reload();
    await expect(page.locator("#menu-pages")).toHaveCount(0); // and collapsed is read back
    await expand(page).click();
    expect(JSON.parse((await saved(page, "ambit-menu-tablet"))!)).toEqual({ collapsed: false });
  });

  test("an old middle-layout record that is collapsed, with a width, stays collapsed", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("ambit-menu-tablet", JSON.stringify({ width: 300, collapsed: true })));
    await open(page, "/models", TABLET);
    await expect(expand(page)).toBeVisible();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
  });

  test("the right column drawer covers the rail and the docked list", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("ambit-menu-tablet", JSON.stringify({ width: 208, collapsed: false })));
    await open(page, "/access-rules", TABLET);
    await page.getByRole("row", { name: /eng/ }).click();
    await expect(page.getByRole("dialog", { name: "Rule details" })).toBeVisible();
    for (const x of [30, 150]) expect(await page.evaluate((px) => document.elementFromPoint(px, 400)?.getAttribute("data-testid"), x)).toBe("drawer-scrim");
  });

  test("a damaged saved value is ignored: the rail", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("ambit-menu-tablet", '{"collapsed":"no"}'));
    await open(page, "/models", TABLET);
    await expect(expand(page)).toBeVisible();
  });

  test("the phone drawer has no expand button", async ({ page }) => {
    await open(page, "/models", PHONE);
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    await expect(page.getByRole("dialog", { name: "Menu" })).toBeVisible();
    await expect(page.getByRole("button", { name: /^(Expand|Collapse) menu$/ })).toHaveCount(0);
  });
});

test.describe("menu: layers (rail only)", () => {
  async function checkLayer(page: Page, size: { width: number; height: number }, collapse: boolean, how: "click" | "enter" | "tap") {
    await open(page, "/models", size);
    if (collapse) await menu(page).getByRole("button", { name: "Collapse menu" }).click();
    await expect(page.locator("#menu-pages")).toHaveCount(0);
    const button = section(page, "Evidence");
    await expect(page.locator("#menu-layer")).toHaveCount(0);
    if (how === "click") await button.click();
    else if (how === "tap") await button.tap();
    else { await button.focus(); await page.keyboard.press("Enter"); }
    const layer = page.locator("#menu-layer");
    await expect(layer).toBeVisible();
    await expect(button).toHaveAttribute("aria-expanded", "true");
    await expect(layer.getByRole("link")).toHaveText(["Audit", "Sessions", "Usage", "Savings"]);
    await expect(layer.getByRole("link").first()).toBeFocused();
    // Esc closes it and returns focus to the section button.
    await page.keyboard.press("Escape");
    await expect(layer).toHaveCount(0);
    await expect(button).toBeFocused();
    // Open again; choosing a page closes the layer and opens the page.
    await button.click();
    await layer.getByRole("link", { name: "Usage" }).click();
    await expect(page).toHaveURL(/\/usage$/);
    await expect(layer).toHaveCount(0);
  }
  test("tablet width: a rail by default; a section's pages open on click", async ({ page }) => checkLayer(page, TABLET, false, "click"));
  test("tablet width: the layer opens on Enter", async ({ page }) => checkLayer(page, TABLET, false, "enter"));
  test("collapsed at 1280 px: the layer opens on click", async ({ page }) => checkLayer(page, WIDE, true, "click"));
  test("collapsed at 1280 px: the layer opens on Enter", async ({ page }) => checkLayer(page, WIDE, true, "enter"));

  test.describe("touch", () => {
    test.use({ hasTouch: true });
    test("tablet width: the layer opens on tap", async ({ page }) => checkLayer(page, TABLET, false, "tap"));
  });

  test("tablet width: no resize handle; a click outside closes the layer", async ({ page }) => {
    await open(page, "/models", TABLET);
    await expect(menu(page).getByRole("separator")).toHaveCount(0);
    await section(page, "Govern").click();
    await expect(page.locator("#menu-layer")).toBeVisible();
    await page.getByRole("heading", { level: 1 }).click();
    await expect(page.locator("#menu-layer")).toHaveCount(0);
  });

  test("Esc closes a layer that opened under the pointer while the focus is in the page", async ({ page }) => {
    await open(page, "/models", TABLET);
    await page.getByRole("heading", { level: 1 }).click();
    await section(page, "Evidence").hover();
    await expect(page.locator("#menu-layer")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.locator("#menu-layer")).toHaveCount(0);
  });

  test("a layer also opens when the pointer rests on a section button, and closes when it leaves", async ({ page }) => {
    await open(page, "/models", TABLET);
    await section(page, "Evidence").hover();
    await expect(page.locator("#menu-layer").getByRole("link")).toHaveText(["Audit", "Sessions", "Usage", "Savings"]);
    await page.mouse.move(700, 400);
    await expect(page.locator("#menu-layer")).toHaveCount(0);
  });

  test("tabbing out of the layer closes it", async ({ page }) => {
    await open(page, "/models", TABLET);
    await section(page, "You").click();
    const links = page.locator("#menu-layer").getByRole("link");
    await expect(links.first()).toBeFocused();
    for (let i = 0; i < 3; i++) await page.keyboard.press("Tab");
    await expect(page.locator("#menu-layer")).toHaveCount(0);
  });

  test("the rail has tooltips on hover and keyboard focus, and Esc hides them", async ({ page }) => {
    await open(page, "/models", TABLET);
    await menu(page).getByRole("button", { name: "Help" }).hover();
    await expect(page.getByRole("tooltip")).toHaveText("Help");
    await page.keyboard.press("Escape");
    await expect(page.getByRole("tooltip")).toHaveCount(0);
    await page.mouse.move(700, 400);
    await section(page, "Govern").focus();
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Tab");
    await expect(page.getByRole("tooltip")).toHaveText("Govern, 1 thing needs you");
  });

  test("the rail buttons that show a tooltip also carry the same words as their names", async ({ page }) => {
    await open(page, "/models", TABLET);
    for (const name of ["Help", "Account"]) await expect(menu(page).getByRole("button", { name, exact: true })).toBeVisible();
  });
});

test.describe("the three widths meet at 768 and 1280 px", () => {
  const shape = async (page: Page) => ({
    pages: await page.locator("#menu-pages").count(), drawerButton: await page.getByRole("button", { name: "Menu", exact: true }).count(),
    rail: await menu(page).count(), handle: await page.getByRole("separator", { name: "Resize rule details" }).count(),
  });
  for (const [width, want] of [
    [1280, { pages: 1, drawerButton: 0, rail: 1, handle: 1 }], [1279, { pages: 0, drawerButton: 0, rail: 1, handle: 0 }],
    [768, { pages: 0, drawerButton: 0, rail: 1, handle: 0 }], [767, { pages: 0, drawerButton: 1, rail: 0, handle: 0 }],
  ] as const) {
    test(`${width} px`, async ({ page }) => {
      await open(page, "/access-rules", { width, height: 800 });
      expect(await shape(page)).toEqual(want);
    });
  }
});

test.describe("menu: Help and account", () => {
  test("Help lists the website, GitHub and the docs, with the installed version", async ({ page }) => {
    await open(page, "/");
    const button = menu(page).getByRole("button", { name: "Help" });
    await button.click();
    await expect(button).toHaveAttribute("aria-expanded", "true");
    const links = menu(page).getByRole("link", { name: /\(opens in a new tab\)/ });
    await expect(links).toHaveCount(5);
    const target = async (name: string) => menu(page).getByRole("link", { name: new RegExp(`^${name}`) });
    await expect(await target("Documentation")).toHaveAttribute("href", "https://ambitproject.dev/docs");
    await expect(await target("Website")).toHaveAttribute("href", "https://ambitproject.dev");
    await expect(await target("GitHub")).toHaveAttribute("href", "https://github.com/craftsman-apps/ambit");
    await expect(await target("Report an issue")).toHaveAttribute("href", "https://github.com/craftsman-apps/ambit/issues/new/choose");
    await expect(await target("Release notes")).toHaveAttribute("href", "https://github.com/craftsman-apps/ambit/releases/tag/v0.7.0");
    for (let i = 0; i < 5; i++) {
      await expect(links.nth(i)).toHaveAttribute("target", "_blank");
      await expect(links.nth(i)).toHaveAttribute("rel", /noopener/);
      await expect(links.nth(i)).toHaveAttribute("rel", /noreferrer/);
    }
    await expect(page.getByTestId("ambit-version")).toHaveText("Ambit 0.7.0");
    await page.keyboard.press("Escape");
    await expect(links).toHaveCount(0);
    await expect(button).toBeFocused();
  });

  test("a viewer does not get the \"waiting for you\" badge", async ({ page }) => {
    await open(page, "/", WIDE, "viewer");
    await expect(menu(page).getByRole("link", { name: /^MCP servers$/ })).toBeVisible();
    await expect(section(page, "Govern")).not.toContainText("need");
  });

  test("the Help links send nothing from the console", async ({ page }) => {
    const sent: string[] = [];
    page.on("request", (r) => { if (!new URL(r.url()).host.startsWith("localhost") && !r.url().includes(new URL(page.url() || "http://x").host)) sent.push(r.url()); });
    await open(page, "/");
    await menu(page).getByRole("button", { name: "Help" }).click();
    expect(sent.filter((u) => /ambitproject|github/.test(u))).toEqual([]);
  });

  test("the account panel shows the person, the color mode switch and Sign out; a click outside closes it", async ({ page }) => {
    await open(page, "/");
    const button = menu(page).getByRole("button", { name: "Account" });
    await button.click();
    await expect(menu(page).getByText("user10@example.com")).toBeVisible();
    await expect(menu(page).getByText("admin", { exact: true })).toBeVisible();
    await menu(page).getByRole("button", { name: "Dark" }).click();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await expect(menu(page).getByRole("button", { name: "Sign out" })).toBeVisible();
    await expect(menu(page).locator("form[action='/auth/logout']")).toHaveAttribute("method", "post");
    await page.getByRole("heading", { level: 1 }).click();
    await expect(menu(page).getByRole("button", { name: "Sign out" })).toHaveCount(0);
    await button.click();
    await page.keyboard.press("Escape");
    await expect(button).toBeFocused();
    await expect(menu(page).getByRole("button", { name: "Sign out" })).toHaveCount(0);
  });

  test("an install that reports no version shows none", async ({ page }) => {
    await page.setViewportSize(WIDE);
    await mock(page, "admin", "");
    await page.goto("/");
    await menu(page).getByRole("button", { name: "Help" }).click();
    await expect(page.getByTestId("ambit-version")).toHaveCount(0);
    await expect(menu(page).getByRole("link", { name: /^Release notes/ })).toHaveAttribute("href", "https://github.com/craftsman-apps/ambit/releases");
  });
});

test.describe("phone width (390 px)", () => {
  test("the menu is a drawer: a button opens it, Esc closes it, focus goes in and comes back", async ({ page }) => {
    await open(page, "/models", PHONE);
    await expect(menu(page)).toHaveCount(0);
    const button = page.getByRole("button", { name: "Menu", exact: true });
    await expect(button).toHaveAttribute("aria-expanded", "false");
    await button.click();
    const dialog = page.getByRole("dialog", { name: "Menu" });
    await expect(dialog).toBeVisible();
    await expect(dialog).toHaveAttribute("aria-modal", "true");
    await expect(dialog.getByRole("navigation", { name: "Console" })).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Close menu" })).toBeFocused();
    await expect(page.locator("body")).toHaveCSS("overflow", "hidden");
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(button).toBeFocused();
    await expect(page.locator("body")).not.toHaveCSS("overflow", "hidden");
  });

  test("focus stays inside the drawer, a tap outside closes it, choosing a page closes it", async ({ page }) => {
    await open(page, "/models", PHONE);
    const button = page.getByRole("button", { name: "Menu", exact: true });
    await button.click();
    const dialog = page.getByRole("dialog", { name: "Menu" });
    for (let i = 0; i < 25; i++) {
      await page.keyboard.press("Tab");
      expect(await page.evaluate(() => !!document.activeElement?.closest("[role=dialog]"))).toBe(true);
    }
    for (let i = 0; i < 25; i++) {
      await page.keyboard.press("Shift+Tab");
      expect(await page.evaluate(() => !!document.activeElement?.closest("[role=dialog]"))).toBe(true);
    }
    await page.getByTestId("drawer-scrim").click({ position: { x: 360, y: 400 } });
    await expect(dialog).toHaveCount(0);
    await expect(button).toBeFocused();
    await button.click();
    await dialog.getByRole("link", { name: "Access rules" }).click();
    await expect(page).toHaveURL(/\/access-rules$/);
    await expect(dialog).toHaveCount(0);
    await expect(page.getByRole("main")).toBeFocused(); // the Menu button is gone with the old page: focus starts at the new page
  });

  test("a focused control that disappears does not let Tab leave a tablet drawer", async ({ page }) => {
    await open(page, "/servers", TABLET);
    await page.getByRole("button", { name: /^Waiting for an approver 1/ }).click();
    const dialog = page.getByRole("dialog", { name: "Waiting for an approver" });
    await dialog.getByRole("button", { name: "Approve jira" }).focus();
    await page.evaluate(() => (document.activeElement as HTMLElement).remove()); // as when the card leaves the queue
    await page.keyboard.press("Tab");
    expect(await page.evaluate(() => !!document.activeElement?.closest("[role=dialog]"))).toBe(true);
  });

  test("the drawer shows both columns; a section button switches the list; rows are at least 44 px high", async ({ page }) => {
    await open(page, "/models", PHONE);
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Menu" });
    await expect(dialog.getByRole("link")).toHaveText([/^Overview/, /^Models/, /^Access rules/, /^MCP servers/, /^Budgets/]);
    await dialog.getByRole("button", { name: /^Settings/ }).click();
    await expect(dialog.getByRole("link")).toHaveCount(8);
    const boxes = [
      ...(await dialog.getByRole("link").all()), ...(await dialog.getByRole("button", { name: /^(Govern|Evidence|You|Settings)/ }).all()),
      dialog.getByRole("button", { name: "Close menu" }), dialog.getByRole("button", { name: "Help" }), dialog.getByRole("button", { name: "Account" }),
    ];
    for (const b of boxes) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expect(page.getByRole("button", { name: "Menu", exact: true })).toHaveCount(1);
  });

  test("the Help and account panels open inside the drawer", async ({ page }) => {
    await open(page, "/models", PHONE);
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Menu" });
    await dialog.getByRole("button", { name: "Help" }).click();
    await expect(dialog.getByRole("link", { name: /^GitHub/ })).toBeVisible();
    await page.keyboard.press("Escape"); // closes the panel first
    await expect(dialog.getByRole("link", { name: /^GitHub/ })).toHaveCount(0);
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "Account" }).click();
    await expect(dialog.getByRole("button", { name: "Sign out" })).toBeVisible();
    const box = (await dialog.getByRole("button", { name: "Sign out" }).boundingBox())!;
    expect(box.x + box.width).toBeLessThanOrEqual(PHONE.width);
    expect(box.height).toBeGreaterThanOrEqual(44);
  });

  for (const scheme of ["light", "dark"] as const) test(`the page never scrolls sideways on any page (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize(PHONE);
    await mock(page);
    for (const path of ["/", "/models", "/access-rules?rule=eng", "/servers", "/servers/new", "/budgets", "/audit", "/usage", "/savings", "/connections", "/keys", "/agents",
      "/settings/sign-in", "/settings/apps", "/settings/keys", "/settings/service-accounts", "/settings/offboarding", "/settings/evidence", "/settings/dependencies"]) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await page.waitForLoadState("networkidle");
      expect(await noSidewaysScroll(page), `${path} scrolls sideways (${scheme})`).toBe(true);
    }
  });

  test("a phone screen at 400% zoom (a 320 px wide window) does not scroll sideways either", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 640 });
    await mock(page);
    for (const path of ["/", "/access-rules", "/servers"]) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      expect(await noSidewaysScroll(page), `${path} scrolls sideways`).toBe(true);
    }
  });
});

test.describe("right column of a list page", () => {
  const aside = (page: Page, name: string) => page.getByRole("complementary", { name });

  test("1280 px: beside the list; the handle resizes it with keys, drag and double click; the width is remembered per kind", async ({ page }) => {
    await open(page, "/access-rules");
    await expect(aside(page, "Rule details")).toBeVisible();
    const handle = page.getByRole("separator", { name: "Resize rule details" });
    await expect(handle).toHaveAttribute("aria-valuenow", "300");
    await handle.focus();
    await page.keyboard.press("ArrowLeft"); // the handle moves left: wider
    await expect(handle).toHaveAttribute("aria-valuenow", "316");
    await page.keyboard.press("ArrowRight");
    await page.keyboard.press("ArrowRight");
    await expect(handle).toHaveAttribute("aria-valuenow", "284");
    await page.keyboard.press("Home");
    await expect(handle).toHaveAttribute("aria-valuenow", "240");
    await page.keyboard.press("ArrowRight");
    await expect(handle).toHaveAttribute("aria-valuenow", "240"); // the minimum holds
    await page.keyboard.press("End");
    const max = Number(await handle.getAttribute("aria-valuenow"));
    expect(max).toBeGreaterThan(400);
    expect(max).toBeLessThanOrEqual(640);
    await handle.dblclick();
    await expect(handle).toHaveAttribute("aria-valuenow", "300");
    // Drag: 80 px to the left makes it 80 px wider.
    const box = (await handle.boundingBox())!;
    const y = box.y + 200, x = box.x + box.width / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x - 80, y, { steps: 5 });
    await page.mouse.up();
    await expect(handle).toHaveAttribute("aria-valuenow", "380");
    await expect(aside(page, "Rule details")).toHaveCSS("width", "380px");
    expect(await saved(page, "ambit-side-rules")).toBe("380");
    await page.reload();
    await expect(page.getByRole("separator", { name: "Resize rule details" })).toHaveAttribute("aria-valuenow", "380");
    // Another kind of column has its own width.
    await page.goto("/servers");
    await expect(page.getByRole("separator", { name: "Resize waiting for an approver" })).toHaveAttribute("aria-valuenow", "300");
  });

  test("1280 px: the width can be changed without dragging, with visible buttons, and it is remembered (WCAG 2.5.7)", async ({ page }) => {
    await open(page, "/access-rules");
    const handle = page.getByRole("separator", { name: "Resize rule details" });
    const group = aside(page, "Rule details").getByRole("group", { name: "Width of rule details" });
    await expect(group).toBeVisible();
    await expect(handle).toHaveAttribute("aria-valuenow", "300");
    await group.getByRole("button", { name: "Make rule details wider" }).click();
    await expect(handle).toHaveAttribute("aria-valuenow", "332");
    const wider = await group.getByRole("button", { name: "Make rule details wider" }).boundingBox();
    await page.mouse.click(wider!.x + wider!.width / 2, wider!.y + wider!.height / 2); // the same spot again: still "Wider", the buttons did not move under the pointer
    await expect(handle).toHaveAttribute("aria-valuenow", "364");
    await group.getByRole("button", { name: "Make rule details narrower" }).click();
    await expect(handle).toHaveAttribute("aria-valuenow", "332");
    await group.getByRole("button", { name: "Make rule details narrower" }).click();
    await group.getByRole("button", { name: "Make rule details narrower" }).click();
    await expect(handle).toHaveAttribute("aria-valuenow", "268");
    expect(await saved(page, "ambit-side-rules")).toBe("268");
    // The keyboard reaches the buttons and presses them; the minimum holds and the button is then disabled.
    await group.getByRole("button", { name: "Make rule details narrower" }).focus();
    await page.keyboard.press("Enter");
    await expect(handle).toHaveAttribute("aria-valuenow", "240");
    await expect(group.getByRole("button", { name: "Make rule details narrower" })).toHaveAttribute("aria-disabled", "true");
    await expect(group.getByRole("button", { name: "Make rule details narrower" })).toBeFocused(); // not blurred at the limit
    await group.getByRole("button", { name: "Reset" }).click();
    await expect(handle).toHaveAttribute("aria-valuenow", "300");
    await group.getByRole("button", { name: "Make rule details wider" }).click();
    await page.reload();
    await expect(page.getByRole("separator", { name: "Resize rule details" })).toHaveAttribute("aria-valuenow", "332");
    const axe = await new AxeBuilder({ page }).analyze();
    expect(axe.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`)).toEqual([]);
  });

  test("768 to 1279 px: a drawer over the list; a row opens it; Esc, the close button and Enter work; focus returns to the row", async ({ page }) => {
    await open(page, "/access-rules", TABLET);
    await expect(aside(page, "Rule details")).toHaveCount(0);
    const row = page.getByRole("row", { name: /eng/ });
    await row.click();
    const dialog = page.getByRole("dialog", { name: "Rule details" });
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole("heading", { name: "eng" })).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Close rule details" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(row).toBeFocused();
    await expect(page).toHaveURL(/\/access-rules$/);
    await page.keyboard.press("Enter"); // the row is a control: Enter opens it
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "Close rule details" }).click();
    await expect(dialog).toHaveCount(0);
    await expect(row).toBeFocused();
  });

  test("768 to 1279 px: Esc is marked as used, so content that also listens for Esc can skip it", async ({ page }) => {
    await open(page, "/access-rules", TABLET);
    await page.getByRole("row", { name: /eng/ }).click();
    await expect(page.getByRole("dialog", { name: "Rule details" })).toBeVisible();
    await page.evaluate(() => { document.addEventListener("keydown", (e) => { if (e.key === "Escape") (window as unknown as { escPrevented: boolean }).escPrevented = e.defaultPrevented; }); });
    await page.keyboard.press("Escape");
    expect(await page.evaluate(() => (window as unknown as { escPrevented: boolean }).escPrevented)).toBe(true);
  });

  test("768 to 1279 px: Tab from a heading that is not a tab stop stays in the drawer (issue 524)", async ({ page }) => {
    await open(page, "/access-rules", TABLET);
    await page.getByRole("row", { name: /eng/ }).click();
    const dialog = page.getByRole("dialog", { name: "Rule details" });
    await expect(dialog).toBeVisible();
    const inDialog = () => page.evaluate(() => !!document.activeElement?.closest("[role=dialog]"));
    // A heading with tabIndex -1 after the last control: Tab wraps to the first control (the close button).
    await dialog.evaluate((d) => { const h = document.createElement("h2"); h.id = "after"; h.tabIndex = -1; h.textContent = "After"; d.appendChild(h); h.focus(); });
    await page.keyboard.press("Tab");
    await expect(dialog.getByRole("button", { name: "Close rule details" })).toBeFocused();
    // One before the first control: Shift+Tab wraps to the last control.
    await dialog.evaluate((d) => { const h = document.createElement("h2"); h.tabIndex = -1; h.textContent = "Before"; d.prepend(h); h.focus(); });
    await page.keyboard.press("Shift+Tab");
    expect(await inDialog()).toBe(true);
    await expect(dialog.getByRole("button", { name: "Close rule details" })).not.toBeFocused();
    // The real case: the rule heading takes focus on Enter, and Tab from it never leaves the dialog.
    await page.keyboard.press("Escape");
    // Esc goes Back in the history: the drawer is gone only when that ends. An Enter before it opens nothing (the page still
    // has the row selected), and the Back then closes the drawer the heading was in.
    await expect(dialog).toHaveCount(0);
    await expect(page.getByRole("row", { name: /eng/ })).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(dialog.getByRole("heading", { name: "eng" })).toBeFocused();
    for (let i = 0; i < 8; i++) { await page.keyboard.press("Tab"); expect(await inDialog()).toBe(true); }
  });

  test("768 to 1279 px: a summary is a tab stop and a tabindex -1 button is not, so Tab wraps at the right place", async ({ page }) => {
    await open(page, "/access-rules", TABLET);
    await page.getByRole("row", { name: /eng/ }).click();
    const dialog = page.getByRole("dialog", { name: "Rule details" });
    await expect(dialog).toBeVisible();
    // The last tab stop is a <summary>; a button with tabindex -1 comes after it.
    await dialog.evaluate((d) => { d.insertAdjacentHTML("beforeend", '<details><summary id="last">More</summary></details><button tabindex="-1">Not a tab stop</button>'); });
    await dialog.locator("#last").focus();
    await page.keyboard.press("Tab");
    await expect(dialog.getByRole("button", { name: "Close rule details" })).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(dialog.locator("#last")).toBeFocused();
  });

  test("768 to 1279 px: Esc closes the queue drawer and returns focus to the button that opened it", async ({ page }) => {
    await open(page, "/servers", TABLET);
    const opener = page.getByRole("button", { name: /^Waiting for an approver 1/ });
    await opener.click();
    const dialog = page.getByRole("dialog", { name: "Waiting for an approver" });
    await expect(dialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(opener).toBeFocused();
  });

  test("under 768 px: Request a server opens the full-width page with the first field focused", async ({ page }) => {
    await open(page, "/servers", PHONE);
    await page.getByRole("link", { name: "Request a server" }).click();
    await expect(page).toHaveURL(/\/servers\/new/);
    const field = page.locator("[data-field='displayName']");
    await expect(field).toBeFocused();
    await expect(field).toBeInViewport();
    expect(await noSidewaysScroll(page)).toBe(true);
  });

  test("768 to 1279 px: the server queue opens from a button in a drawer", async ({ page }) => {
    await open(page, "/servers", TABLET);
    await expect(aside(page, "Waiting for an approver")).toHaveCount(0);
    await page.getByRole("button", { name: /^Waiting for an approver 1/ }).click();
    const dialog = page.getByRole("dialog", { name: "Waiting for an approver" });
    await expect(dialog.getByText("jira", { exact: true })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  });

  test("under 768 px: the server queue is a section below the list, there is no handle", async ({ page }) => {
    await open(page, "/servers", PHONE);
    const queue = aside(page, "Waiting for an approver");
    await expect(queue).toBeVisible();
    await expect(queue.getByText("jira", { exact: true })).toBeVisible();
    await expect(page.getByRole("separator", { name: /^Resize waiting/ })).toHaveCount(0);
    const [q, h] = [(await queue.boundingBox())!, (await page.getByRole("heading", { level: 1 }).boundingBox())!];
    expect(q.y).toBeGreaterThan(h.y);
    expect(q.x).toBeLessThan(40);
    expect(await noSidewaysScroll(page)).toBe(true);
  });

  test("the list keeps its state when the window changes width", async ({ page }) => {
    await open(page, "/access-rules");
    await page.getByRole("button", { name: /Needs attention/ }).click();
    await expect(page.getByRole("button", { name: /Needs attention/ })).toHaveAttribute("aria-pressed", "true");
    await page.setViewportSize(TABLET);
    await expect(menu(page).getByRole("separator")).toHaveCount(0);
    await expect(page.getByRole("button", { name: /Needs attention/ })).toHaveAttribute("aria-pressed", "true");
  });
});
