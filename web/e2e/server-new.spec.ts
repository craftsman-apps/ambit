import AxeBuilder from "@axe-core/playwright";
import { expect, type Page, test } from "@playwright/test";
import { type Setup, requests, setup, snap, panel, row, signInIfLive } from "./detail-mock";
import { goTo, menu } from "./nav";

// /servers/new (issue 486, 477): Add server for admins, Request a server for everyone else, the warning when no other
// approver is known, Withdraw, and the queue in the right column. Every API answer is a mock (see detail-mock.ts).
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

const digest = "ghcr.io/example/mcp-new@sha256:" + "a".repeat(64);
// A request the viewer of these tests (user01@example.com) made.
const own = { ...requests[1], name: "req-wiki", serverName: "wiki", displayName: "Wiki", requestedBy: "user01@example.com" };
const seenPosts = (seen: NonNullable<Setup["seen"]>) => seen.filter((s) => s.method === "POST");

test.describe("Add server and Request a server", () => {
  test("an admin sees Add server as the main action; it adds the server at once, with no approval", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.goto("/servers");
    await expect(page.getByRole("link", { name: "Add server" })).toBeVisible();
    await expect(page.getByRole("link", { name: "Request a server" })).toBeVisible();
    await page.getByRole("link", { name: "Add server" }).click();
    await expect(page).toHaveURL(/\/servers\/new$/);
    await expect(page.getByRole("heading", { level: 1, name: "Add server" })).toBeVisible();
    await expect(page.getByText("No one else approves it.")).toBeVisible();
    await expect(page.getByTestId("no-approver")).toHaveCount(0);
    await snap(page, "console-server-add");
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Add server" }).click();
    await expect.poll(() => seenPosts(seen).length).toBe(1);
    expect(seenPosts(seen)[0]).toMatchObject({ path: "/api/servers", body: { displayName: "New one", image: digest } });
    expect((seenPosts(seen)[0].body as Record<string, unknown>).serverName).toBeUndefined();
    await expect(page).toHaveURL(/\/servers\?server=new-one$/); // the new server's quick look
  });

  test("an admin can still choose to ask for the server: the radio and ?how=request switch the form to the two-person rule", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.goto("/servers/new");
    await page.getByLabel("Ask for it (another approver decides)").check();
    await expect(page.getByRole("heading", { level: 1, name: "Request a server" })).toBeVisible();
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Send request" }).click();
    await expect.poll(() => seenPosts(seen).length).toBe(1);
    expect(seenPosts(seen)[0].path).toBe("/api/server-requests");
    await page.goto("/servers/new?how=request");
    await expect(page.getByRole("form", { name: "Request a server" })).toBeVisible();
    await expect(page.getByLabel("Ask for it (another approver decides)")).toBeChecked();
  });

  test("a person who is not an admin only sees Request a server and cannot reach Add server", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    for (const role of ["viewer", "approver"] as const) {
      seen.length = 0;
      await setup(page, { role, seen });
      await page.goto("/servers");
      await expect(page.getByRole("link", { name: "Add server" })).toHaveCount(0);
      await page.goto("/servers/new?how=add"); // typing the address does not help
      await expect(page.getByRole("heading", { level: 1, name: "Request a server" })).toBeVisible();
      await expect(page.getByRole("radio", { name: /Add the server now/ })).toHaveCount(0);
      await page.getByLabel("Name", { exact: true }).fill("New one");
      await page.getByLabel("Image, pinned by digest").fill(digest);
      await page.getByRole("button", { name: "Send request" }).click();
      await expect.poll(() => seenPosts(seen).length).toBe(1);
      expect(seenPosts(seen)[0].path).toBe("/api/server-requests");
      await page.goto("about:blank"); // the open page asks /api/me again when it gets focus; with the next person mocked it would load itself again in the middle of the next goto
      await page.unroute("**/api/**");
    }
  });

  test("with no other approver the form warns before sending and says only people who signed in within 90 days count; an admin can add instead", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { approvers: [], seen });
    await page.goto("/servers/new?how=request");
    const warning = page.getByTestId("no-approver");
    await expect(warning).toContainText("No one else can decide on this request.");
    await expect(warning).toContainText("signed in to the console in the last 90 days");
    await snap(page, "console-server-request-warning");
    await warning.getByRole("button", { name: "add the server now" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "Add server" })).toBeVisible();
    await expect(page.getByRole("radio", { name: /Add the server now/ })).toBeFocused(); // the focused button went away: the focus goes to the choice it changed
    await expect(warning).toHaveCount(0);
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Add server" }).click();
    await expect.poll(() => seenPosts(seen).map((s) => s.path)).toEqual(["/api/servers"]);
  });

  test("the warning is not shown when another approver is known; the form names who could decide", async ({ page }) => {
    await setup(page, { approvers: [{ email: "user09@example.com", role: "approver" }, { email: "user11@example.com", role: "admin" }] });
    await page.goto("/servers/new?how=request");
    await expect(page.getByTestId("approvers")).toContainText("user09@example.com, user11@example.com");
    await expect(page.getByTestId("no-approver")).toHaveCount(0);
  });

  test("a viewer with no other approver gets the warning without the Add option, and can still send the request", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { role: "viewer", approvers: [], seen });
    await page.goto("/servers/new");
    const warning = page.getByTestId("no-approver");
    await expect(warning).toContainText("Ask an admin to add the server");
    await expect(warning.getByRole("button")).toHaveCount(0);
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Send request" }).click();
    await expect.poll(() => seenPosts(seen).length).toBe(1);
  });

  test("while a request is being sent, the choice between Add and Request cannot change, and the call goes where it was sent", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.route("**/api/server-requests", async (route) => { if (route.request().method() === "POST") await new Promise((r) => setTimeout(r, 800)); await route.fallback(); });
    await page.goto("/servers/new?how=request");
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Send request" }).click();
    await expect(page.getByRole("radio", { name: /Add the server now/ })).toBeDisabled();
    await expect(page).toHaveURL(/\/servers$/);
    expect(seenPosts(seen).map((s) => s.path)).toEqual(["/api/server-requests"]);
  });

  test("a server named New is saved under another name, because /servers/new is this page", async ({ page }) => {
    await setup(page);
    await page.goto("/servers/new");
    await page.getByLabel("Name", { exact: true }).fill("New");
    await expect(page.getByTestId("saved-as-name")).toHaveText(/^new-/);
  });

  test("the server's reason is shown in the form (a server with that name exists)", async ({ page }) => {
    await setup(page);
    await page.route("**/api/servers", (route) => route.request().method() === "POST"
      ? route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: 'a server named "new-one" already exists' }) }) : route.fallback());
    await page.goto("/servers/new");
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Add server" }).click();
    await expect(page.getByTestId("form-error")).toContainText('server named "new-one" already exists');
  });

  test("in GitOps mode an admin's Add server shows the pull request it opened", async ({ page }) => {
    await setup(page, { gitops: true });
    await page.goto("/servers/new");
    await expect(page.getByText("This install uses GitOps: adding the server opens a pull request.")).toBeVisible();
    await page.getByLabel("Name", { exact: true }).fill("New one");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await page.getByRole("button", { name: "Add server" }).click();
    await expect(page.getByRole("status").filter({ hasText: "Pull request #7 opened" })).toBeVisible();
  });
});

test.describe("Withdraw and the queue", () => {
  test("the requester can withdraw a waiting request from the queue; nobody else sees Withdraw, and an own request has no Approve", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { role: "viewer", requests: [...requests, own], seen });
    await page.goto("/servers");
    const mine = page.getByTestId("request-wiki");
    await expect(mine.getByText("You asked for this, so another approver decides.")).toBeVisible();
    await expect(mine.getByRole("button", { name: /^Approve/ })).toHaveCount(0);
    await expect(page.getByTestId("request-jira").getByRole("button", { name: /^Withdraw/ })).toHaveCount(0);
    await mine.getByRole("button", { name: "Withdraw wiki" }).click();
    await expect.poll(() => seenPosts(seen).map((s) => s.path)).toEqual(["/api/server-requests/req-wiki/withdraw"]);
  });

  test("an admin who asked can withdraw too, and does not see Withdraw on another person's request", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { requests: [...requests, { ...own, requestedBy: "user10@example.com" }], seen });
    await page.goto("/servers");
    await expect(page.getByTestId("request-jira").getByRole("button", { name: "Approve jira" })).toBeVisible();
    await expect(page.getByTestId("request-jira").getByRole("button", { name: /^Withdraw/ })).toHaveCount(0);
    await page.getByTestId("request-wiki").getByRole("button", { name: "Withdraw wiki" }).click();
    await expect.poll(() => seenPosts(seen).length).toBe(1);
  });

  test("the form page lists the person's own waiting requests with Withdraw", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { role: "viewer", requests: [...requests, own], seen });
    await page.goto("/servers/new");
    const list = page.getByTestId("my-requests");
    await expect(list).toContainText("Wiki");
    await expect(list).not.toContainText("Jira");
    await list.getByRole("button", { name: "Withdraw wiki" }).click();
    await expect.poll(() => seenPosts(seen).map((s) => s.path)).toEqual(["/api/server-requests/req-wiki/withdraw"]);
  });

  test("a refused withdraw shows the reason", async ({ page }) => {
    await setup(page, { role: "viewer", requests: [...requests, own] });
    await page.route("**/api/server-requests/req-wiki/withdraw", (route) => route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "this request was already decided" }) }));
    await page.goto("/servers");
    await page.getByRole("button", { name: "Withdraw wiki" }).click();
    await expect(page.getByTestId("request-wiki").getByRole("alert")).toContainText("this request was already decided");
  });

  test("Approve and Deny send the UID of the request that was shown; a refusal says the request was replaced", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { requests: [requests[1]], seen });
    let approvedBody: unknown;
    await page.route("**/api/server-requests/req-jira/approve", async (route) => {
      approvedBody = route.request().postDataJSON();
      await route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "This request was replaced after you opened the page. Reload the page, read the new request and decide again." }) });
    });
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    await card.getByRole("button", { name: "Approve jira" }).click();
    await expect(card.getByText("This request was replaced after you opened the page")).toBeVisible();
    expect(approvedBody).toEqual({ comment: "", uid: "uid-req-jira" });
    await card.getByRole("button", { name: "Deny" }).click();
    await expect.poll(() => seen.filter((s) => s.method === "POST" && s.path === "/api/server-requests/req-jira/deny").map((s) => s.body))
      .toEqual([{ comment: "", uid: "uid-req-jira" }]);
  });

  // The list is read again when the window gets the focus: a request that was replaced under the same name must not be
  // decided by somebody who read the one before.
  const replacement = { ...requests[1], uid: "uid-req-jira-new", url: "https://mcp.replaced.example/v1/mcp" };
  const readAgain = (page: Page) => page.evaluate(() => window.dispatchEvent(new Event("visibilitychange")));

  test("a request replaced under the same name turns Approve and Deny off until the new one is shown", async ({ page }) => {
    const o: Setup & { seen: NonNullable<Setup["seen"]> } = { requests: [requests[1]], seen: [] };
    await setup(page, o);
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    await card.getByLabel("Comment for the requester").fill("Looks right");
    o.requests = [replacement];
    await readAgain(page);
    const notice = card.getByRole("alert");
    await expect(notice).toContainText("This request was replaced after you opened the page");
    await expect(card.getByRole("button", { name: "Approve jira" })).toBeDisabled();
    await expect(card.getByRole("button", { name: "Deny" })).toBeDisabled();
    expect((await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa"]).analyze()).violations).toEqual([]);
    await expect(card).not.toContainText("mcp.replaced.example"); // the card still shows what was read
    expect(seenPosts(o.seen)).toEqual([]);
    await card.getByRole("button", { name: "Show the new request" }).click();
    await expect(notice).toHaveCount(0);
    await expect(card).toBeFocused(); // the focused button went away
    await expect(card).toContainText("mcp.replaced.example");
    await expect(card.getByLabel("Comment for the requester")).toHaveValue(""); // it was written about the other request
    await card.getByRole("button", { name: "Approve jira" }).click();
    await expect.poll(() => seenPosts(o.seen).map((s) => s.body)).toEqual([{ comment: "", uid: "uid-req-jira-new" }]);
  });

  test("a page reload shows the new request with its buttons on", async ({ page }) => {
    const o: Setup & { seen: NonNullable<Setup["seen"]> } = { requests: [requests[1]], seen: [] };
    await setup(page, o);
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    await expect(card.getByRole("button", { name: "Deny" })).toBeEnabled();
    o.requests = [replacement];
    await readAgain(page);
    await expect(card.getByRole("button", { name: "Deny" })).toBeDisabled();
    await page.reload();
    await card.getByRole("button", { name: "Deny" }).click();
    await expect.poll(() => seenPosts(o.seen).map((s) => s.body)).toEqual([{ comment: "", uid: "uid-req-jira-new" }]);
  });

  test("a card that went away and came back still knows which request was shown", async ({ page }) => {
    const o: Setup = { requests: [requests[1]] };
    await setup(page, o);
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    await expect(card.getByRole("button", { name: "Deny" })).toBeEnabled();
    // The quick look of a server takes the column of the queue, so the card is gone while the list changes.
    await page.getByTestId("server-time").locator("td").nth(2).click();
    await expect(card).toHaveCount(0);
    o.requests = [replacement];
    const read = page.waitForResponse("**/api/server-requests");
    await readAgain(page);
    await read;
    await page.keyboard.press("Escape");
    await expect(card.getByRole("button", { name: "Deny" })).toBeDisabled();
    // The same when a read between the delete and the create finds no request.
    await card.getByRole("button", { name: "Show the new request" }).click();
    o.requests = [];
    await readAgain(page);
    await expect(card).toHaveCount(0);
    o.requests = [requests[1]];
    await readAgain(page);
    await expect(card.getByRole("button", { name: "Deny" })).toBeDisabled();
  });

  test("the request that was shown is still known after leaving the page inside the console", async ({ page }) => {
    const o: Setup = { requests: [requests[1]] };
    await setup(page, o);
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    await expect(card.getByRole("button", { name: "Deny" })).toBeEnabled();
    o.requests = [replacement];
    // Overview reads the list too, so the new request is already there when the person comes back.
    const read = page.waitForResponse("**/api/server-requests");
    await goTo(page, "Overview");
    await read;
    await goTo(page, "MCP servers");
    await expect(card.getByRole("alert")).toContainText("This request was replaced");
    await expect(card.getByRole("button", { name: "Deny" })).toBeDisabled();
    await expect(card).not.toContainText("mcp.replaced.example");
  });

  test("another person who signs in after a sign-out does not get the request that the first one was shown", async ({ page }) => {
    await setup(page, { requests: [requests[1]] });
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    await expect(card.getByRole("button", { name: "Deny" })).toBeEnabled();
    // Sign out posts a form and the sign-in comes back through redirects: both load the page. This answer stands for both.
    await page.route("**/auth/logout", (route) => route.fulfill({ contentType: "text/html", body: '<meta http-equiv="refresh" content="0;url=/servers">' }));
    await page.unroute("**/api/**");
    await setup(page, { role: "approver", requests: [replacement] });
    await menu(page).getByRole("button", { name: "Account" }).click();
    await menu(page).getByRole("button", { name: "Sign out" }).click();
    await expect(card).toContainText("mcp.replaced.example");
    await expect(card.getByRole("button", { name: "Deny" })).toBeEnabled();
    await expect(card.getByRole("alert")).toHaveCount(0);
  });

  test("Show the new request does not move Approve, and the second click of a double click decides nothing", async ({ page }) => {
    const o: Setup & { seen: NonNullable<Setup["seen"]> } = { requests: [requests[1]], seen: [] };
    await setup(page, o);
    await page.goto("/servers");
    const card = page.getByTestId("request-jira");
    const approve = card.getByRole("button", { name: "Approve jira" });
    await expect(approve).toBeEnabled();
    o.requests = [replacement];
    await readAgain(page);
    await expect(approve).toBeDisabled();
    const before = (await approve.boundingBox())!;
    await card.getByRole("button", { name: "Show the new request" }).click();
    await expect(approve).toBeEnabled();
    const after = (await approve.boundingBox())!;
    expect(Math.abs(after.y - before.y)).toBeLessThan(before.height);
    // A new request with more text can still move Approve under the pointer, so a second click does not decide.
    await page.mouse.move(after.x + after.width / 2, after.y + after.height / 2);
    await page.mouse.down({ clickCount: 2 });
    await page.mouse.up({ clickCount: 2 });
    await card.getByLabel("Comment for the requester").fill("read it");
    await approve.click();
    await expect.poll(() => seenPosts(o.seen).map((s) => s.body)).toEqual([{ comment: "read it", uid: "uid-req-jira-new" }]);
  });

  test("a withdrawn request is in Decisions, and a name that is a server links to its History", async ({ page }) => {
    const withdrawn = { ...own, decision: "Withdrawn", decidedBy: "user01@example.com", decidedAt: "2026-12-03T10:00:00Z" };
    await setup(page, { requests: [requests[0], withdrawn] });
    await page.goto("/servers");
    await expect(page.getByTestId("request-wiki")).toHaveCount(0);
    const decisions = page.getByRole("heading", { name: "Decisions" }).locator("xpath=..");
    await expect(decisions).toContainText("Withdrawn");
    await expect(decisions).toContainText("asked by user01@example.com, withdrawn by user01@example.com");
    await expect(decisions.getByRole("link", { name: "Time" })).toHaveAttribute("href", "/servers/time#history"); // a server that exists
    await expect(decisions.getByRole("link", { name: "Wiki" })).toHaveAttribute("href", "/servers/wiki#history"); // wiki is in the mock's server list
  });

  test("the waiting bar in the quick look counts 0, 1 and 2 waiting requests; the column shows the queue again with Show and with Esc", async ({ page }) => {
    const two = [...requests, { ...requests[1], name: "req-db", serverName: "db", displayName: "DB" }];
    for (const [list, bar] of [[[requests[0]], ""], [requests, "1 request waiting for an approver"], [two, "2 requests waiting for an approver"]] as const) {
      await setup(page, { requests: [...list] });
      await page.goto("/servers?server=time");
      await expect(panel(page).getByRole("heading", { name: "Time" })).toBeVisible();
      if (bar) await expect(page.getByTestId("waiting-bar")).toContainText(bar);
      else await expect(page.getByTestId("waiting-bar")).toHaveCount(0);
      await page.unroute("**/api/**");
    }
    await setup(page, { requests: two });
    await page.goto("/servers");
    await row(page, "time").locator("td").nth(1).click();
    await page.getByTestId("waiting-bar").getByRole("button", { name: "Show" }).click();
    await expect(page.getByRole("heading", { name: /Waiting for an approver/ })).toContainText("2");
    await row(page, "time").locator("td").nth(1).click();
    await expect(panel(page)).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(panel(page)).toHaveCount(0);
    await expect(page.getByRole("heading", { name: /Waiting for an approver/ })).toBeVisible();
  });
});

test.describe("accessibility and phone width", () => {
  for (const scheme of ["light", "dark"] as const) {
    test(`the page, with the warning, an error and the queue, has no WCAG AA violations (${scheme})`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await setup(page, { approvers: [], requests: [...requests, own] });
      await page.goto("/servers/new?how=request");
      await page.getByRole("button", { name: "Send request" }).click(); // shows the mistakes
      await expect(page.getByTestId("no-approver")).toBeVisible();
      for (const path of [null, "/servers"]) {
        if (path) { await page.goto(path); await expect(page.getByRole("heading", { name: /Waiting for an approver/ })).toBeVisible(); }
        await page.waitForLoadState("networkidle");
        if (!path) await expect(page.locator("[data-incomplete]")).toBeVisible(); // the button this scan must cover (issue 533)
        const result = await new AxeBuilder({ page }).include("main").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();
        expect(result.passes.length).toBeGreaterThan(10);
        expect(result.violations.map((v) => `${path}: ${v.id} ${v.nodes.map((n) => n.target.join(" ")).join(" | ")}`)).toEqual([]);
      }
    });
  }

  test("at 390 px a withdraw button with a long server name wraps instead of scrolling sideways, on the form page and in the queue", async ({ page }) => {
    const long = "a".repeat(40);
    await page.setViewportSize({ width: 390, height: 844 });
    await setup(page, { role: "viewer", requests: [...requests, { ...own, serverName: long, displayName: "" }] });
    for (const path of ["/servers/new", "/servers"]) {
      await page.goto(path);
      await expect(page.getByRole("button", { name: `Withdraw ${long}` }).first()).toBeVisible();
      const box = (await page.getByRole("button", { name: `Withdraw ${long}` }).first().boundingBox())!;
      expect(box.x + box.width, `${path}: the button is inside the screen`).toBeLessThanOrEqual(390);
      expect(await page.evaluate(() => document.documentElement.scrollWidth), `${path}: the page scrolls sideways`).toBeLessThanOrEqual(390);
    }
  });

  test("at 390 px the form fits, the controls are at least 44 px high and nothing scrolls sideways", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await setup(page, { approvers: [] });
    await page.goto("/servers/new");
    await expect(page.getByRole("form", { name: "Add server" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
    for (const name of ["Add server", "Cancel"]) expect((await page.getByRole("button", { name, exact: true }).boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await snap(page, "console-server-add-phone");
  });
});

// ---- 0.8.2 (#798): the page address field `name`: Most refused sends the server name of the row ----

test.describe("the server name of the page address", () => {
  const nameField = (page: import("@playwright/test").Page) => page.getByLabel("Name", { exact: true });

  test("a valid name starts the form; the name is shown as typed and the saved-as note names the Kubernetes name", async ({ page }) => {
    await setup(page, {});
    await page.goto("/servers/new?how=request&name=" + encodeURIComponent("Postgres (read-only) é"));
    await expect(nameField(page)).toHaveValue("Postgres (read-only) é");
    await expect(page.getByTestId("saved-as-name")).toHaveText("postgres-read-only-e");
    await expect(page.getByTestId("name-from-address")).toHaveCount(0);
    await expect(page.getByTestId("name-taken")).toHaveCount(0);
  });

  test("a missing name keeps the old empty form", async ({ page }) => {
    await setup(page, {});
    await page.goto("/servers/new?how=request");
    await expect(nameField(page)).toHaveValue("");
    await expect(page.getByTestId("name-from-address")).toHaveCount(0);
    await expect(page.getByTestId("name-taken")).toHaveCount(0);
    await expect(page.getByTestId("saved-as")).toHaveCount(0);
  });

  test("a name that is already taken (by a request that waits) starts the form and says so with its reason", async ({ page }) => {
    await setup(page, {});
    await page.goto("/servers/new?how=request&name=jira");
    await expect(nameField(page)).toHaveValue("jira");
    await expect(page.getByTestId("name-taken")).toContainText("A server or a request named jira already exists");
    await expect(page.getByTestId("saved-as")).toContainText("The name jira is already used");
  });

  test("a name that the form does not accept leaves the field empty and shows the reason: too long, a control character, a key", async ({ page }) => {
    await setup(page, {});
    for (const [name, why] of [["x".repeat(101), "too long: at most 100 characters (you typed 101)"], ["a%0Ab", "line break or another control character"], ["ambit_abcdefghijklmnopqrstuvwxyz", "looks like a key"], ["", "Give a name"]] as const) {
      await page.goto(`/servers/new?how=request&name=${name}`);
      await expect(nameField(page)).toHaveValue("");
      await expect(page.getByTestId("name-from-address")).toContainText(why);
    }
    // a key is not kept in the address or the history
    await page.goto("/servers/new?how=request&name=ambit_abcdefghijklmnopqrstuvwxyz");
    await expect(page.getByTestId("name-from-address")).toContainText("looks like a key");
    await expect(page).toHaveURL(/\/servers\/new\?how=request$/);
  });

  test("the name of the address can be changed and the form sent with Enter; the page passes axe in light and dark, and at 390 px", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.goto("/servers/new?how=request&name=jira");
    await expect(page.getByTestId("name-taken")).toBeVisible();
    expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
    await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
    expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
    expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
    await page.emulateMedia({ colorScheme: "light" });
    await nameField(page).focus();
    await page.keyboard.press("End");
    await page.keyboard.type(" two");
    await page.getByLabel("Image, pinned by digest").fill(digest);
    await nameField(page).focus();
    await page.keyboard.press("Enter"); // Enter in the name field sends the form
    await expect.poll(() => seenPosts(seen).length).toBe(1);
    expect(seenPosts(seen)[0]).toMatchObject({ path: "/api/server-requests", body: { displayName: "jira two" } });
  });
});
