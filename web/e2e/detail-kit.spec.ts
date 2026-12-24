import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { key } from "./agents-mock";
import { model, setup, snap, panel, row, signInIfLive } from "./detail-mock";

// The detail kit's contract (issue 479): the click rule, URL and Back, keyboard, the states of an object, accessibility.
// Per-kind content is in model-detail.spec.ts and server-detail.spec.ts. Add the rows of your kind to the tests here.
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

test.describe("click rule", () => {
  test("a row click opens the quick look with sections 1 to 4; the name opens the page; the table keeps only read-only columns", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(row(page, "z-ai-glm-5-3")).toBeVisible();
    await expect(row(page, "z-ai-glm-5-3").getByRole("button")).toHaveCount(0); // no Edit price, Change key or Delete in the list
    await row(page, "z-ai-glm-5-3").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\/models\?model=z-ai-glm-5-3$/);
    const p = panel(page);
    await expect(p.getByRole("heading", { level: 2, name: "GLM 5.3" })).toBeVisible();
    await expect(p.getByText("z-ai-glm-5-3", { exact: true })).toBeVisible();
    await expect(p.getByText("z-ai/glm-5.3")).toBeVisible();
    await expect(p.getByTestId("section-who").getByRole("link", { name: "eng-models" })).toBeVisible();
    await expect(p.getByTestId("section-test")).toHaveCount(0); // the page has it, the panel does not
    await expect(p.getByRole("link", { name: "Open full page →" })).toHaveAttribute("href", "/models/z-ai-glm-5-3");
    await snap(page, "console-quick-look");
    await row(page, "z-ai-glm-5-3").locator('a[href$="/models/z-ai-glm-5-3"]').click();
    await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3$/);
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
  });

  test("a direct link opens the page, and a direct quick-look link opens the panel", async ({ page }) => {
    await setup(page);
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
    await page.goto("/models?model=free-model");
    await expect(panel(page).getByRole("heading", { name: "Free model" })).toBeVisible();
    await expect(row(page, "free-model")).toHaveAttribute("aria-current", "true");
  });

  test("one Back closes the panel, however many rows were looked at", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await row(page, "z-ai-glm-5-3").locator("td").nth(1).click();
    await row(page, "free-model").locator("td").nth(1).click();
    await row(page, "gpt").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\?model=gpt$/);
    await page.goBack();
    await expect(page).toHaveURL(/\/models$/);
    await expect(panel(page)).toHaveCount(0);
  });

  test("Esc on a quick look opened by a direct link stays on the list, also after another row was chosen", async ({ page }) => {
    await setup(page);
    await page.goto("/models?model=z-ai-glm-5-3");
    await row(page, "free-model").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\?model=free-model$/);
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
    await expect(row(page, "free-model")).toBeVisible();
  });

  test("an object name that looks like a number is read as text", async ({ page }) => {
    await setup(page, { models: [model({ name: "123", displayName: "Numbered" })] });
    await page.goto("/models?model=123");
    await expect(panel(page).getByRole("heading", { name: "Numbered" })).toBeVisible();
  });

  test("the breadcrumb links back to the list with the row selected", async ({ page }) => {
    await setup(page);
    await page.goto("/models/z-ai-glm-5-3");
    const crumbs = page.getByRole("navigation", { name: "Breadcrumb" });
    await expect(crumbs).toHaveText("Govern/Models/z-ai-glm-5-3");
    await expect(crumbs.getByText("Govern", { exact: true })).not.toHaveAttribute("href", /.*/); // the section word is not a link
    await crumbs.getByRole("link", { name: "Models" }).click();
    await expect(page).toHaveURL(/\/models\?model=z-ai-glm-5-3$/);
    await expect(panel(page)).toBeVisible();
  });

  test("at phone width a row click opens the full page", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page);
    await page.goto("/models");
    await row(page, "z-ai-glm-5-3").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3$/);
  });
});

test.describe("tablet and phone", () => {
  test("on a tablet the quick look is a drawer: a row click opens it, focus is in it, Esc closes it once and returns to the list", async ({ page }) => {
    await page.setViewportSize({ width: 1000, height: 800 });
    await setup(page);
    await page.goto("/models");
    await row(page, "z-ai-glm-5-3").locator("td").nth(1).click();
    const drawer = page.getByRole("dialog");
    await expect(drawer).toHaveAccessibleName("Quick look: z-ai-glm-5-3");
    await expect(drawer.getByRole("heading", { name: "GLM 5.3" })).toBeVisible();
    await expect(drawer.getByRole("button", { name: /^Close/ })).toHaveCount(1); // the drawer's own; the panel draws none
    await expect(drawer.getByRole("button", { name: /^Close/ })).toBeFocused();
    await page.keyboard.press("ArrowDown"); // from the drawer's button nothing moves; from the heading the arrows follow
    await drawer.getByRole("heading", { name: "GLM 5.3" }).focus();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?model=free-model$/);
    await expect(drawer.getByRole("heading", { name: "Free model" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page).toHaveURL(/\/models$/);
    await page.goBack(); // one step back left the list: Esc went through history once, not twice
    await expect(page).not.toHaveURL(/\/models/);
  });

  test("on a tablet, Show in the server panel opens the approver queue in the drawer", async ({ page }) => {
    await page.setViewportSize({ width: 1000, height: 800 });
    await setup(page);
    await page.goto("/servers?server=time");
    await page.getByTestId("waiting-bar").getByRole("button", { name: "Show" }).click();
    await expect(page.getByRole("dialog", { name: "Waiting for an approver" })).toBeVisible();
  });

  test("on a tablet, Esc on a rule opened by the arrows closes in one step and focus returns to the rule that was selected last", async ({ page }) => {
    await page.setViewportSize({ width: 1000, height: 800 });
    await setup(page);
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await page.getByRole("dialog").getByRole("heading", { name: "eng-models" }).focus();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?rule=eng-time$/);
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page).toHaveURL(/\/access-rules$/);
    await expect(row(page, "eng-time")).toBeFocused();
    await page.goBack();
    await expect(page).not.toHaveURL(/rule=/); // no blank entry was left behind: Back left the page
  });

  // Going Back is asynchronous. On a slow machine the popstate event comes after the timer that returns focus to the row, and
  // the drawer then gives focus to where it was before it opened (issue 613). The test delays history.back to make it slow.
  test("on a tablet, focus returns to the row selected last even when Back is slow", async ({ page }) => {
    await page.addInitScript(() => { const back = history.back.bind(history); history.back = () => { setTimeout(back, 100); }; });
    await page.setViewportSize({ width: 1000, height: 800 });
    await setup(page);
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await page.getByRole("dialog").getByRole("heading", { name: "eng-models" }).focus();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?rule=eng-time$/);
    await expect(page.getByRole("dialog").getByRole("heading", { name: "eng-time" })).toBeFocused(); // the drawer shows the new rule
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page).toHaveURL(/\/access-rules$/);
    await expect(row(page, "eng-time")).toBeFocused();
  });

  // Issue 619: Esc goes Back, and the popstate event comes later. A control that the user focuses in between keeps the focus.
  test("focus that the user moved to another control after Esc stays there when Back arrives", async ({ page }) => {
    await page.addInitScript(() => { const back = history.back.bind(history); history.back = () => { setTimeout(back, 300); }; });
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").locator("td").nth(1).click();
    await expect(panel(page).getByRole("heading", { name: "Free model" })).toBeVisible();
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape");
    const add = page.getByRole("button", { name: "Add model" });
    await add.focus(); // the user's own move, before Back is done
    await expect(page).toHaveURL(/\/models$/);
    await expect(panel(page)).toHaveCount(0);
    await page.waitForTimeout(200); // the effects of the render in which ?model= is gone have run
    await expect(add).toBeFocused();
  });

  // Issue 619 (Codex review): both at once. The user moves the focus, then Back arrives with the same selection: the guard is freed.
  test("focus moved after Esc and a Back that keeps the selection: the next Esc still closes the panel", async ({ page }) => {
    await page.addInitScript(() => {
      const back = history.back.bind(history);
      let first = true;
      history.back = () => {
        if (!first) { back(); return; }
        first = false;
        setTimeout(() => window.dispatchEvent(new PopStateEvent("popstate", { state: history.state })), 200);
      };
    });
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").locator("td").nth(1).click();
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Add model" }).focus(); // before Back is done
    await page.waitForTimeout(500);
    await expect(page).toHaveURL(/\?model=free-model$/);
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
  });

  // Issue 619 (Codex review): a link inside the row is a control the user chose, not the row.
  test("focus on a link in the row after Esc stays there when Back arrives", async ({ page }) => {
    await page.addInitScript(() => { const back = history.back.bind(history); history.back = () => { setTimeout(back, 300); }; });
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").locator("td").nth(1).click();
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape");
    const link = row(page, "free-model").getByRole("link").first();
    await link.focus();
    await expect(page).toHaveURL(/\/models$/);
    await page.waitForTimeout(200);
    await expect(link).toBeFocused();
  });

  // Issue 619 (Codex review): the drawer gives the focus back to where it was before it opened, which here is a control outside the
  // list; that is not the user's choice after Esc, and the row still gets the focus.
  test("on a tablet, the drawer giving the focus back to an outside control does not cancel the return to the row", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").locator("td").nth(1).click();
    await expect(panel(page)).toBeVisible();
    await page.getByRole("button", { name: "Add model" }).focus();
    await page.setViewportSize({ width: 1000, height: 800 }); // the panel becomes the drawer, which saves this focus
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.getByRole("dialog").getByRole("heading", { name: "Free model" }).focus();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(row(page, "free-model")).toBeFocused();
  });

  // Issue 619: Back that leaves the same selection must not leave the close guard set: the next Esc closes the panel.
  test("when Back leaves the same selection, the next Esc still closes the panel", async ({ page }) => {
    // The first Back does not leave the entry (the address and the selection stay, a popstate event comes); the next ones are real.
    await page.addInitScript(() => {
      const back = history.back.bind(history);
      let first = true;
      history.back = () => {
        if (!first) { back(); return; }
        first = false;
        setTimeout(() => window.dispatchEvent(new PopStateEvent("popstate", { state: history.state })), 50);
      };
    });
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\?model=free-model$/);
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape");
    await page.waitForTimeout(300);
    await expect(page).toHaveURL(/\?model=free-model$/); // that Back did not close it
    await row(page, "free-model").focus();
    await page.keyboard.press("Escape"); // the guard is not stuck: close() runs again
    await expect(page).toHaveURL(/\/models$/);
    await expect(panel(page)).toHaveCount(0);
  });

  test("on a phone the hidden models panel does not take the arrow keys", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page);
    await page.goto("/models?model=free-model");
    await row(page, "z-ai-glm-5-3").focus();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\/models\?model=free-model$/);
  });

  test("on a phone a quick-look link shows the list only; a row click opens the page", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page);
    await page.goto("/models?model=z-ai-glm-5-3");
    await expect(page.getByRole("heading", { name: "Models", exact: true })).toBeVisible();
    await expect(page.locator("[data-quick-look]")).toHaveCount(0);
    await row(page, "free-model").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\/models\/free-model$/);
  });
});

test.describe("keyboard", () => {
  // F3 of issue 511: one Tab stop for the list; the arrows move inside it; Space opens like Enter.
  test("the rows are one Tab stop; the arrows move the focus between rows; Space opens the quick look", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(row(page, "free-model")).toBeVisible();
    const rows = page.locator("[data-row]");
    const n = await rows.count();
    expect(n).toBeGreaterThan(2);
    await expect(page.locator('[data-row][tabindex="0"]')).toHaveCount(1); // the first row
    await expect(page.locator('[data-row][tabindex="-1"]')).toHaveCount(n - 1);
    await rows.first().focus();
    await page.keyboard.press("ArrowDown");
    await expect(rows.nth(1)).toBeFocused();
    await expect(page).toHaveURL(/\/models$/); // moving the focus opens nothing
    await expect(rows.nth(1)).toHaveAttribute("tabindex", "0"); // the row that had the focus last is the stop
    await expect(rows.first()).toHaveAttribute("tabindex", "-1");
    await page.keyboard.press("ArrowUp");
    await expect(rows.first()).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Space");
    await expect(page).toHaveURL(new RegExp(`\\?model=`));
    await expect(panel(page).getByRole("heading", { level: 2 })).toBeFocused();
  });

  // F4: each row says what Enter does.
  test("each row is described by 'Enter opens a quick look'", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    const r = page.locator("[data-row]").first();
    await expect(r).toHaveAccessibleDescription("Enter opens a quick look. Up and Down reach the other rows.");
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.locator("[data-row]").first()).toHaveAccessibleDescription("Enter opens the page. Up and Down reach the other rows.");
  });

  test("on a phone a server row says it opens the page", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await setup(page);
    await page.goto("/servers");
    await expect(page.locator("[data-row]").first()).toHaveAccessibleDescription("Enter opens the page. Up and Down reach the other rows.");
  });

  // F8: Back while the panel heading has the focus closes the panel; the focus goes to the row, not to the page.
  test("Back with the focus in the panel returns the focus to the row", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").focus();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByRole("heading", { name: "Free model" })).toBeFocused();
    await page.goBack();
    await expect(panel(page)).toHaveCount(0);
    await expect(row(page, "free-model")).toBeFocused();
  });

  // F3 (structure review): the links inside the other rows are out of the Tab order, so the list is one stop and the links of that row.
  test("Tab leaves the list after the links of the one Tab stop; the links of the other rows are not reached", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(page.locator("[data-row]").nth(1)).toBeVisible();
    const rows = await page.locator("[data-row]").count();
    expect(rows).toBeGreaterThan(1);
    await page.locator("[data-row]").first().focus();
    const seen: string[] = [];
    for (let i = 0; i < 6; i++) {
      await page.keyboard.press("Tab");
      seen.push(await page.evaluate(() => document.activeElement?.closest("[data-row]")?.getAttribute("data-row") ?? "-"));
    }
    const first = await page.locator("[data-row]").first().getAttribute("data-row");
    expect(seen.filter((r) => r !== "-" && r !== first)).toEqual([]); // no other row's link is reached
    expect(seen).toContain("-"); // and the focus left the list
    // the links stay in the page: a row that becomes the stop gets its links back
    await page.locator("[data-row]").nth(1).focus();
    await expect(page.locator("[data-row]").nth(1).locator("a").first()).not.toHaveAttribute("tabindex", "-1");
    await expect(page.locator("[data-row]").first().locator("a").first()).toHaveAttribute("tabindex", "-1");
  });

  // Codex review of the PR: the rule panel has no [data-quick-look], and the tablet drawer gives the focus back to its opener.
  test("Back from a rule's panel returns the focus to the rule's row", async ({ page }) => {
    await setup(page);
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\?rule=eng-models$/);
    await page.goBack();
    await expect(page).not.toHaveURL(/rule=/);
    await expect(row(page, "eng-models")).toBeFocused();
  });

  test("on a tablet, Back after the arrows returns the focus to the rule that was selected last", async ({ page }) => {
    await page.setViewportSize({ width: 1000, height: 800 });
    await setup(page);
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await page.getByRole("dialog").getByRole("heading", { name: "eng-models" }).focus();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?rule=eng-time$/);
    await page.goBack();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(row(page, "eng-time")).toBeFocused();
  });

  test("a deep link to a key that is not drawn yet leaves one row with the Tab stop", async ({ page }) => {
    const id = (i: number) => "aaaaaaaaa" + [...i.toString(6).padStart(3, "0")].map((c) => String(+c + 2)).join(""); // 12 characters of a-z and 2-7
    const keys = Array.from({ length: 201 }, (_, i) => key({ id: id(i), name: `key ${i}`, owner: `user${i}@example.com` }));
    await setup(page, { role: "admin" });
    await page.route("**/api/admin/keys", (r) => r.fulfill({ status: 200, contentType: "application/json",
      body: JSON.stringify({ settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys, urls: {} }) }));
    await page.goto(`/settings/keys?key=${id(200)}`);
    await expect(page.locator("[data-row]")).toHaveCount(200);
    await expect(page.locator("[data-row][tabindex='0']")).toHaveCount(1);
  });

  test("Tab reaches a row; Enter opens the quick look and moves focus to its heading; the arrows move the selection; Esc closes and returns to the row", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(row(page, "z-ai-glm-5-3")).toBeVisible();
    for (let i = 0; i < 30 && !(await row(page, "z-ai-glm-5-3").evaluate((e) => e === document.activeElement)); i++) await page.keyboard.press("Tab");
    await expect(row(page, "z-ai-glm-5-3")).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByRole("heading", { name: "GLM 5.3" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?model=free-model$/);
    await expect(row(page, "free-model")).toBeFocused();
    await expect(panel(page).getByRole("heading", { name: "Free model" })).toBeVisible();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?model=gpt$/);
    await page.keyboard.press("ArrowDown"); // the last row: it stays
    await expect(page).toHaveURL(/\?model=gpt$/);
    await page.keyboard.press("ArrowUp");
    await expect(page).toHaveURL(/\?model=free-model$/);
    await page.keyboard.press("Escape");
    await expect(panel(page)).toHaveCount(0);
    await expect(row(page, "free-model")).toBeFocused();
    await expect(page).toHaveURL(/\/models$/);
  });

  test("Enter on the row that is already open moves focus to the panel heading again", async ({ page }) => {
    await setup(page);
    await page.goto("/models?model=z-ai-glm-5-3");
    await row(page, "z-ai-glm-5-3").focus();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByRole("heading", { name: "GLM 5.3" })).toBeFocused();
  });

  test("Enter on the name link opens the page, not the panel", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await row(page, "z-ai-glm-5-3").locator('a[href$="/models/z-ai-glm-5-3"]').focus();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3$/);
    await expect(panel(page)).toHaveCount(0);
  });

  test("the same on MCP servers: the rows are reachable and the arrows follow", async ({ page }) => {
    await setup(page);
    await page.goto("/servers");
    await row(page, "time").focus();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByRole("heading", { name: "Time" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?server=github$/);
    await page.keyboard.press("Escape");
    await expect(row(page, "github")).toBeFocused();
  });

  // Issue 506 item 3: the MCP servers rows used to have a click handler only. With the detail kit, Tab reaches a row and Enter opens it.
  test("MCP servers: Tab reaches a row and Enter opens its quick look", async ({ page }) => {
    await setup(page);
    await page.goto("/servers");
    await expect(row(page, "time")).toBeVisible();
    await page.getByRole("main").focus();
    let reached = false;
    for (let i = 0; i < 40 && !reached; i++) {
      await page.keyboard.press("Tab");
      reached = await page.evaluate(() => document.activeElement?.hasAttribute("data-row") ?? false);
    }
    expect(reached, "Tab never reached a server row").toBe(true);
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\/servers\?server=/);
    await expect(panel(page).getByRole("heading", { level: 2 })).toBeFocused();
  });
});

test.describe("access rules rows", () => {
  // F5: the loading heading does not take the focus that Enter asked for; the real heading does.
  test("Enter on a rule: the focus waits for the real heading, not the 'Loading…' one", async ({ page }) => {
    await setup(page);
    await page.route("**/api/access-rules/eng-models", async (route) => { await new Promise((r) => setTimeout(r, 1200)); await route.fallback(); });
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { name: "Loading…" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "Loading…" })).not.toBeFocused();
    await expect(page.getByRole("heading", { name: "eng-models" })).toBeFocused();
  });

  test("the rows are reachable with Tab; Enter opens the panel and moves focus to its heading; the arrows and Esc work", async ({ page }) => {
    await setup(page);
    await page.goto("/access-rules");
    await expect(row(page, "eng-models")).toBeVisible();
    await expect(row(page, "eng-models")).toHaveAttribute("tabindex", "0");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\?rule=eng-models$/);
    await expect(page.getByRole("heading", { name: "eng-models" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?rule=eng-time$/);
    await expect(row(page, "eng-time")).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/access-rules$/);
    await expect(row(page, "eng-time")).toBeFocused();
  });
});

// Issue 609: the request for focus on the panel heading names its panel instead of lasting 2 s.
// Issue 663: when the panel closes and its row is not in the list yet, the focus goes to the row when it appears.
test.describe("the focus request of the quick look (issues 609 and 663)", () => {
  test("a panel that takes 3 s to load still gets the focus on its heading", async ({ page }) => {
    await setup(page);
    await page.route("**/api/access-rules/eng-models", async (route) => { await new Promise((r) => setTimeout(r, 3000)); await route.fallback(); });
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { name: "Loading…" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "eng-models" })).toBeFocused({ timeout: 8000 });
  });

  test("rule A opened by Enter, closed, rule B opened by mouse within 2 s: the focus stays on B's row and never goes to a heading", async ({ page }) => {
    await setup(page);
    await page.route("**/api/access-rules/eng-models", async (route) => { await new Promise((r) => setTimeout(r, 1500)); await route.fallback(); });
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter"); // the request for A's heading
    await page.keyboard.press("Escape"); // A closes before it has loaded
    await expect(page).toHaveURL(/\/access-rules$/);
    await row(page, "eng-time").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\?rule=eng-time$/);
    await expect(page.getByRole("heading", { name: "eng-time" })).toBeVisible();
    await page.waitForTimeout(1800); // A's answer would be here by now
    await expect(page.locator("[data-detail-title]")).not.toBeFocused();
    await expect(row(page, "eng-time")).toBeFocused();
  });

  test("Esc, then Enter at once on the same row (Back has not committed): the panel opens again and its heading has the focus", async ({ page }) => {
    await page.addInitScript(() => { const back = history.back.bind(history); history.back = () => { setTimeout(back, 400); }; });
    await setup(page);
    await page.goto("/models");
    await row(page, "free-model").locator("td").nth(1).click(); // the focus stays on the row
    await expect(panel(page).getByRole("heading", { name: "Free model" })).toBeVisible();
    await expect(row(page, "free-model")).toBeFocused();
    await page.keyboard.press("Escape");
    await page.keyboard.press("Enter"); // Back is still waiting: the URL still has ?model=
    await expect(page).toHaveURL(/\?model=free-model$/);
    await page.waitForTimeout(800);
    await expect(page).toHaveURL(/\?model=free-model$/);
    await expect(panel(page).getByRole("heading", { name: "Free model" })).toBeFocused();
  });

  test("a row that appears after ?model= is gone gets the focus", async ({ page }) => {
    await setup(page, { modelsDelayMs: 1500 });
    await page.goto("/models?model=free-model");
    await expect(row(page, "free-model")).toHaveCount(0); // the list is not here yet
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
    await expect(row(page, "free-model")).toBeVisible({ timeout: 8000 });
    await expect(row(page, "free-model")).toBeFocused();
  });

  test("a slow panel does not take the focus from a control the user went to while it loaded", async ({ page }) => {
    await setup(page);
    await page.route("**/api/access-rules/eng-models", async (route) => { await new Promise((r) => setTimeout(r, 2000)); await route.fallback(); });
    await page.goto("/access-rules");
    await row(page, "eng-models").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", { name: "Loading…" })).toBeVisible();
    await page.keyboard.press("Tab"); // the user moves on to another control
    const away = await page.evaluate(() => document.activeElement?.tagName);
    await expect(page.getByRole("heading", { name: "eng-models" })).toBeVisible({ timeout: 8000 });
    await expect(page.locator("[data-detail-title]")).not.toBeFocused();
    expect(await page.evaluate(() => document.activeElement?.tagName)).toBe(away);
  });

  test("a row that appears late does not take the focus after a click on the page (not a control)", async ({ page }) => {
    await setup(page, { modelsDelayMs: 1500 });
    await page.goto("/models?model=free-model");
    await expect(row(page, "free-model")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
    await page.getByRole("heading", { level: 1 }).click(); // pointerdown on text: no focus event
    await expect(row(page, "free-model")).toBeVisible({ timeout: 8000 });
    await page.waitForTimeout(300);
    await expect(row(page, "free-model")).not.toBeFocused();
  });

  test("a row that appears late does not take the focus after Tab moved it", async ({ page }) => {
    await setup(page, { modelsDelayMs: 1500 });
    await page.goto("/models?model=free-model");
    await expect(row(page, "free-model")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
    await page.keyboard.press("Tab");
    await expect(row(page, "free-model")).toBeVisible({ timeout: 8000 });
    await page.waitForTimeout(300);
    await expect(row(page, "free-model")).not.toBeFocused();
  });

  test("a row that does not come back within 10 s is not waited for", async ({ page }) => {
    test.setTimeout(40_000);
    await setup(page, { modelsDelayMs: 11_000 });
    await page.goto("/models?model=free-model");
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
    await expect(row(page, "free-model")).toBeVisible({ timeout: 20_000 });
    await page.waitForTimeout(300);
    await expect(row(page, "free-model")).not.toBeFocused();
  });

  test("a row that appears late does not take the focus from a control the user clicked meanwhile", async ({ page }) => {
    await setup(page, { modelsDelayMs: 1500 });
    await page.goto("/models?model=free-model");
    await expect(row(page, "free-model")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/\/models$/);
    const add = page.getByRole("button", { name: "Add model" });
    await add.click();
    await expect(row(page, "free-model")).toBeVisible({ timeout: 8000 });
    await page.waitForTimeout(300);
    await expect(row(page, "free-model")).not.toBeFocused();
  });
});

test.describe("agents (issue 482)", () => {
  test("the access rule panel links the service account of an agent to its page; other accounts, and people, stay text (issue 537, agents)", async ({ page }) => {
    await setup(page);
    await page.route("**/api/access-rules/ops-nightly", (route) => route.fulfill({ json: { name: "ops-nightly", groups: [], allSignedIn: false, models: [], servers: [], ready: "True", reason: "", message: "",
      gitManaged: false, createdBy: "", effective: [], effectiveServers: [], users: ["a@example.com", "nightly-report@svc.ambit.internal", "ghost-ci@svc.ambit.internal"] } }));
    await page.goto("/access-rules?rule=ops-nightly");
    const people = page.getByText("People:"); // the rules panel is a SideLayout, not a QuickLook
    await expect(people).toContainText("a@example.com, nightly-report@svc.ambit.internal, ghost-ci@svc.ambit.internal");
    await expect(people.getByRole("link")).toHaveCount(1); // not the person, and not an account that no agent uses
    await expect(people.getByRole("link", { name: "nightly-report@svc.ambit.internal" })).toHaveAttribute("href", "/agents/nightly-report");
    await people.getByRole("link").click();
    await expect(page).toHaveURL(/\/agents\/nightly-report$/);
    await expect(page.getByRole("heading", { level: 1, name: "Nightly report" })).toBeVisible();
  });

  test("a row click opens the quick look; the name opens the page; the table keeps only read-only columns", async ({ page }) => {
    await setup(page);
    await page.goto("/agents");
    await expect(row(page, "grok-bot-x7k2pq")).toBeVisible();
    // No Stop, Start, Revoke or Delete in the list. The one control of a row is the owner's address: an admin's way to that person.
    await expect(row(page, "grok-bot-x7k2pq").getByRole("button", { name: /Stop|Start|Revoke|Delete/ })).toHaveCount(0);
    await row(page, "grok-bot-x7k2pq").locator("td").nth(3).click(); // the Mode cell: the Owner cell leads to the person
    await expect(page).toHaveURL(/\/agents\?agent=grok-bot-x7k2pq$/);
    const p = panel(page);
    await expect(p.getByRole("heading", { level: 2, name: "Grok Bot for sales" })).toBeVisible();
    await expect(p.getByText("grok-bot-x7k2pq", { exact: true })).toBeVisible();
    await expect(p.getByTestId("section-scope")).toContainText("time/get_current_time");
    await expect(p.getByTestId("section-keys")).toHaveCount(0); // the page has them, the panel does not
    await expect(p.getByRole("link", { name: "Open full page →" })).toHaveAttribute("href", "/agents/grok-bot-x7k2pq");
    await row(page, "grok-bot-x7k2pq").locator('a[href$="/agents/grok-bot-x7k2pq"]').click();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
  });

  test("a direct link opens the page, and a direct quick-look link opens the panel; one Back closes the panel", async ({ page }) => {
    await setup(page);
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
    await page.goto("/agents");
    await row(page, "grok-bot-x7k2pq").locator("td").nth(3).click();
    await row(page, "old-bot-aaaaaa").locator("td").nth(3).click();
    await expect(page).toHaveURL(/\?agent=old-bot-aaaaaa$/);
    await page.goBack();
    await expect(page).toHaveURL(/\/agents$/);
    await expect(panel(page)).toHaveCount(0);
  });

  test("a direct page link reads one agent, not the list", async ({ page }) => {
    const seen: { method: string; path: string }[] = [];
    await setup(page, { seen });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("heading", { level: 1, name: "Grok Bot for sales" })).toBeVisible();
    expect(seen.some((s) => s.path === "/api/agents/grok-bot-x7k2pq")).toBe(true);
    expect(seen.some((s) => s.path === "/api/agents?all=true")).toBe(false);
  });

  test("Tab reaches a row; Enter opens the quick look and moves focus to its heading; the arrows move the selection; Esc closes and returns to the row", async ({ page }) => {
    await setup(page);
    await page.goto("/agents");
    await row(page, "grok-bot-x7k2pq").focus();
    await page.keyboard.press("Enter");
    await expect(panel(page).getByRole("heading", { name: "Grok Bot for sales" })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(page).toHaveURL(/\?agent=old-bot-aaaaaa$/);
    await expect(row(page, "old-bot-aaaaaa")).toBeFocused();
    await expect(panel(page).getByRole("heading", { name: "Old bot" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(panel(page)).toHaveCount(0);
    await expect(row(page, "old-bot-aaaaaa")).toBeFocused();
    await expect(page).toHaveURL(/\/agents$/);
  });

  test("at phone width a row click opens the full page", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 });
    await setup(page);
    await page.goto("/agents");
    await row(page, "grok-bot-x7k2pq").locator("td").nth(1).click();
    await expect(page).toHaveURL(/\/agents\/grok-bot-x7k2pq$/);
  });

  test("the breadcrumb links back to the list with the row selected", async ({ page }) => {
    await setup(page);
    await page.goto("/agents/grok-bot-x7k2pq");
    const crumbs = page.getByRole("navigation", { name: "Breadcrumb" });
    await expect(crumbs).toHaveText("You/Agents/grok-bot-x7k2pq");
    await crumbs.getByRole("link", { name: "Agents" }).click();
    await expect(page).toHaveURL(/\/agents\?agent=grok-bot-x7k2pq$/);
    await expect(panel(page)).toBeVisible();
  });

  test("on a tablet the quick look is a drawer", async ({ page }) => {
    await page.setViewportSize({ width: 1000, height: 800 });
    await setup(page);
    await page.goto("/agents");
    await row(page, "grok-bot-x7k2pq").locator("td").nth(1).click();
    await expect(page.getByRole("dialog")).toHaveAccessibleName("Quick look: grok-bot-x7k2pq");
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
  });

  test("states: not found in the page and the panel; not allowed in words; deleted while open", async ({ page }) => {
    await setup(page);
    await page.goto("/agents/nothing-here");
    await expect(page.getByText("There is no agent named nothing-here. It may have been deleted.")).toBeVisible();
    await expect(page.getByRole("link", { name: "Back to Agents" })).toHaveAttribute("href", "/agents");
    await page.goto("/agents?agent=gone");
    await expect(panel(page).getByText("There is no agent named gone. It may have been deleted.")).toBeVisible();

    await page.unrouteAll();
    await setup(page, { agentsStatus: 403 });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByText("You can see only the agents you own. Admins can see every agent.")).toBeVisible();
    await expect(page.locator("body")).not.toContainText(/403|forbidden/);

    await page.unrouteAll();
    const dropAgent = { name: "grok-bot-x7k2pq", value: false };
    await setup(page, { dropAgent });
    await page.goto("/agents/grok-bot-x7k2pq");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeEnabled();
    dropAgent.value = true;
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));
    await expect(page.getByTestId("deleted-banner")).toContainText("This agent was deleted.");
    await expect(page.getByRole("button", { name: "Stop agent" })).toBeDisabled();
  });
});

test.describe("states", () => {
  test("loading shows the header and grey lines, not a blank area", async ({ page }) => {
    await setup(page, { modelsDelayMs: 1500 });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByRole("status", { name: "Loading" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "Loading…" })).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
  });

  test("not found says what to do, in the page and in the panel", async ({ page }) => {
    await setup(page);
    await page.goto("/models/nothing-here");
    await expect(page.getByText("There is no model named nothing-here. It may have been deleted.")).toBeVisible();
    await expect(page.getByRole("link", { name: "Back to Models" })).toHaveAttribute("href", "/models");
    await page.goto("/servers?server=gone");
    await expect(panel(page).getByText("There is no MCP server named gone. It may have been deleted.")).toBeVisible();
  });

  test("not allowed is told in words, never as a raw 403", async ({ page }) => {
    await setup(page, { modelsStatus: 403 });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByText("Only admins can see the models.")).toBeVisible();
    await expect(page.locator("body")).not.toContainText(/403|only admins can see this/);
  });


  test("an API error is shown inside the failed section, with Retry; the other sections stay", async ({ page }) => {
    const rulesFail = { value: true };
    await setup(page, { rulesFail });
    await page.goto("/models/z-ai-glm-5-3");
    const who = page.getByTestId("section-who");
    await expect(who.getByText("the rules could not be read")).toBeVisible({ timeout: 15_000 }); // a failed read is tried again first
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
    await expect(page.getByTestId("section-test")).toBeVisible();
    rulesFail.value = false;
    await who.getByRole("button", { name: "Retry" }).click();
    await expect(who.getByRole("link", { name: "eng-models" })).toBeVisible();
  });

  test("a model deleted while its page is open shows a banner and turns its actions off", async ({ page }) => {
    const dropAfter = { name: "z-ai-glm-5-3", value: false };
    await setup(page, { dropAfter });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByRole("button", { name: "Edit price" })).toBeEnabled();
    dropAfter.value = true;
    await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange"))); // the list is read again
    await expect(page.getByTestId("deleted-banner")).toContainText("This model was deleted.");
    await expect(page.getByRole("button", { name: "Edit price" })).toBeDisabled();
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
  });
});

test.describe("accessibility (WCAG AA)", () => {
  const rulesFor = (page: Page) => new AxeBuilder({ page }).include("main").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]);
  for (const scheme of ["light", "dark"] as const) {
    test(`the panel and the pages have no violations, ${scheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await setup(page);
      for (const path of ["/models?model=free-model", "/models/z-ai-glm-5-3", "/servers?server=github", "/servers/github", "/servers/time#test", "/agents?agent=grok-bot-x7k2pq", "/agents/grok-bot-x7k2pq", "/agents/nightly-report", "/agents/old-bot-aaaaaa"]) {
        await page.goto(path);
        await expect(page.getByText("Loading…")).toHaveCount(0);
        await page.waitForLoadState("networkidle");
        const result = await rulesFor(page).analyze();
        expect(result.passes.length).toBeGreaterThan(10); // axe did run on the page
        expect(result.violations.map((v) => `${path}: ${v.id} ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`)).toEqual([]);
      }
    });
  }
});
