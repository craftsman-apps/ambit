import { expect, test, type Page, type Route } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";

// The detail kit, the model page and the MCP server page (issue 479): the click rule (row = quick look, name = page),
// URL and Back, keyboard, each state, and an accessibility check. Every API answer is a mock (page.route), so this
// needs no data: run it against `npx vite --port 5198` with AMBIT_URL=http://localhost:5198 (use a dev server whose /api
// proxy does not point at a real console: every /api call is answered here, so none is proxied). Against a console
// (make test-ui) it first signs in as the bootstrap admin (AMBIT_ADMIN_PASSWORD).
// AMBIT_SCREENSHOTS_DIR writes the screens for docs/guides/console.md.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";

const model = (o: Record<string, unknown> & { name: string }) => ({
  displayName: "", model: o.name, provider: "Openrouter", allowedGroups: [], allowedUsers: [], allSignedIn: false, ready: "True", message: "", price: null,
  keySecret: "ambit-llm-" + o.name, consoleKey: true, ...o });
const glm = model({ name: "z-ai-glm-5-3", displayName: "GLM 5.3", model: "z-ai/glm-5.3", allowedGroups: ["eng"], price: { inputPerMillionTokens: "0.6", outputPerMillionTokens: "2.2" } });
const free = model({ name: "free-model", displayName: "Free model", model: "nvidia/nemotron-3-ultra-550b-a55b:free", ready: "False", message: "The provider rejected the key (401)", consoleKey: false });
const gpt = model({ name: "gpt", displayName: "GPT", model: "gpt-4o-mini", provider: "OpenAI", allSignedIn: true });

const server = (o: Record<string, unknown> & { name: string }) => ({
  displayName: "", image: "", url: "", connection: "", transport: "stdio", ready: "True", message: "", tools: [], requestedBy: "", approvedBy: "", gitManaged: false,
  rules: [], changedTools: [], toolPinningOff: false, frontDoor: false, ...o });
const timeSrv = server({ name: "time", displayName: "Time", image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949",
  tools: [{ name: "get_current_time", description: "Get the current time" }, { name: "convert_time", description: "Convert a time between zones" }],
  requestedBy: "user07@example.com", approvedBy: "user10@example.com", rules: ["eng-time"] });
const github = server({ name: "github", displayName: "GitHub", url: "https://mcp.github.example/mcp", connection: "github", transport: "streamable-http", ready: "False", message: "Waiting for the pod",
  tools: [{ name: "list_issues" }, { name: "create_issue" }], changedTools: ["create_issue"], reader: "user10@example.com", toolsRead: "True", toolsReadAt: "2026-12-01T09:00:00Z", approvedBy: "user10@example.com" });
const wiki = server({ name: "wiki", displayName: "Wiki", url: "https://wiki.example/mcp", transport: "streamable-http", tools: [{ name: "search" }], toolPinningOff: true, frontDoor: true, gitManaged: true });

const rules = [
  { name: "eng-models", groups: ["eng"], users: [], allSignedIn: false, models: ["z-ai-glm-5-3"], servers: [], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "user10@example.com" },
  { name: "eng-time", groups: ["eng"], users: ["a@example.com"], allSignedIn: false, models: [], servers: [{ name: "time", tools: ["get_current_time"] }], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "" },
  { name: "all-time", groups: [], users: [], allSignedIn: true, models: [], servers: [{ name: "time" }], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "" },
];
const requests = [
  { name: "req-time", serverName: "time", displayName: "Time", image: timeSrv.image, url: "", connection: "", transport: "stdio", reason: "Engineering needs the time.", requestedBy: "user07@example.com",
    requestedAt: "2026-11-02T10:00:00Z", decision: "Approved", decidedBy: "user10@example.com", decidedAt: "2026-11-03T10:00:00Z", comment: "Fine for engineering.", pullRequest: "", state: "", note: "" },
  { name: "req-jira", serverName: "jira", displayName: "Jira", image: "", url: "https://mcp.atlassian.example/v1/mcp", connection: "atlassian", transport: "streamable-http", reason: "Triage.", requestedBy: "user08@example.com",
    requestedAt: "2026-12-02T10:00:00Z", decision: "", decidedBy: "", decidedAt: null, comment: "", pullRequest: "", state: "", note: "" },
];

type Setup = { role?: "admin" | "viewer"; models?: object[]; servers?: object[]; modelsDelayMs?: number; modelsStatus?: number; rulesFail?: { value: boolean }; seen?: { method: string; path: string; body?: unknown }[]; dropAfter?: { name: string; value: boolean } };

async function setup(page: Page, o: Setup = {}) {
  const role = o.role ?? "admin";
  const email = role === "admin" ? "user10@example.com" : "user01@example.com";
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const p = new URL(req.url()).pathname;
    const m = req.method();
    o.seen?.push({ method: m, path: p, body: m === "GET" ? undefined : req.postDataJSON() });
    if (p === "/api/me") return json(route, { email, name: email.split("@")[0], role, groups: ["eng"], bootstrap: false });
    if (p === "/api/config") return json(route, { mode: "direct", accessMode: "enforce" });
    if (p === "/api/models" && m === "GET") {
      if (o.modelsDelayMs) await new Promise((r) => setTimeout(r, o.modelsDelayMs));
      if (o.modelsStatus) return json(route, { error: o.modelsStatus === 403 ? "only admins can see this" : "the cluster did not answer" }, o.modelsStatus);
      const list = o.models ?? [glm, free, gpt];
      return json(route, o.dropAfter?.value ? list.filter((x) => (x as { name: string }).name !== o.dropAfter!.name) : list);
    }
    if (p === "/api/servers" && m === "GET") return json(route, o.servers ?? [timeSrv, github, wiki]);
    const oneRule = p.match(/^\/api\/access-rules\/([^/]+)$/);
    if (oneRule && m === "GET") return json(route, { ...rules.find((r) => r.name === oneRule[1]), effective: [], effectiveServers: [] });
    if (p === "/api/access-rules" && m === "GET") return o.rulesFail?.value ? json(route, { error: "the rules could not be read" }, 500) : json(route, rules);
    if (p === "/api/server-requests") return json(route, requests);
    if (p === "/api/keys") return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: true }, keys: [], urls: { llm: "http://llm.localtest.me:8080", mcp: "http://mcp.localtest.me:8080/mcp" } });
    if (p === "/api/budgets") return json(route, [{ name: "eng", group: "eng", groupLimit: 200, userLimit: 5, groupDollarLimit: "", userDollarLimit: "" }, { name: "ml", group: "ml", groupLimit: 10, userLimit: null, groupDollarLimit: "", userDollarLimit: "" }]);
    if (/^\/api\/models\/[^/]+\/price$/.test(p) && m === "GET") return json(route, { price: null, suggestion: null, listError: "", licenceURL: "" });
    if (p === "/api/models/unfinished" || p === "/api/changes" || p === "/api/groups") return json(route, []);
    if (m !== "GET") return route.fulfill({ status: 204 });
    return json(route, []);
  });
}

async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png` });
}

test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });

test.beforeEach(async ({ page }) => {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
});

const panel = (page: Page) => page.locator("aside[data-quick-look]");
const row = (page: Page, name: string) => page.locator(`[data-row="${name}"]`);

test.describe("click rule", () => {
  test("a row click opens the quick look with sections 1 to 4; the name opens the page; the table keeps only read-only columns", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(row(page, "z-ai-glm-5-3")).toBeVisible();
    await expect(row(page, "z-ai-glm-5-3").getByRole("button")).toHaveCount(0); // no Edit price, Change key or Delete in the list
    await row(page, "z-ai-glm-5-3").getByText("GLM 5.3").click();
    await expect(page).toHaveURL(/\/models\?model=z-ai-glm-5-3$/);
    const p = panel(page);
    await expect(p.getByRole("heading", { level: 2, name: "GLM 5.3" })).toBeVisible();
    await expect(p.getByText("z-ai-glm-5-3", { exact: true })).toBeVisible();
    await expect(p.getByText("z-ai/glm-5.3")).toBeVisible();
    await expect(p.getByTestId("section-who").getByRole("link", { name: "eng-models" })).toBeVisible();
    await expect(p.getByTestId("section-test")).toHaveCount(0); // the page has it, the panel does not
    await expect(p.getByRole("link", { name: "Open full page →" })).toHaveAttribute("href", "/models/z-ai-glm-5-3");
    await snap(page, "console-quick-look");
    await row(page, "z-ai-glm-5-3").getByRole("link", { name: "z-ai-glm-5-3", exact: true }).click();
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
    await row(page, "z-ai-glm-5-3").getByText("GLM 5.3").click();
    await row(page, "free-model").getByText("Free model").click();
    await row(page, "gpt").getByText("GPT", { exact: true }).click();
    await expect(page).toHaveURL(/\?model=gpt$/);
    await page.goBack();
    await expect(page).toHaveURL(/\/models$/);
    await expect(panel(page)).toHaveCount(0);
  });

  test("Esc on a quick look opened by a direct link stays on the list, also after another row was chosen", async ({ page }) => {
    await setup(page);
    await page.goto("/models?model=z-ai-glm-5-3");
    await row(page, "free-model").getByText("Free model").click();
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
    await row(page, "z-ai-glm-5-3").getByText("GLM 5.3").click();
    await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3$/);
  });
});

test.describe("keyboard", () => {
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

  test("Enter on the name link opens the page, not the panel", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await row(page, "z-ai-glm-5-3").getByRole("link", { name: "z-ai-glm-5-3", exact: true }).focus();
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
});

test.describe("access rules rows", () => {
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

  test("a viewer sees the page without admin actions, and budgets say who may see them", async ({ page }) => {
    await setup(page, { role: "viewer" });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Edit price" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Change key" })).toHaveCount(0);
    await expect(page.getByTestId("section-danger")).toHaveCount(0);
    await expect(page.getByTestId("section-price")).toContainText("Only admins can see budgets.");
    await expect(page.getByText("Secret ambit-llm-z-ai-glm-5-3")).toHaveCount(0); // the key source is for admins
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

  test("an empty Who can use it says the model is closed, and offers a new rule", async ({ page }) => {
    await setup(page);
    await page.goto("/models?model=free-model");
    const who = panel(page).getByTestId("section-who");
    await expect(who).toContainText("No access rule names this model. It is closed to everyone until an access rule names it.");
    await expect(who.getByRole("link", { name: "New access rule" })).toHaveAttribute("href", /edit=new/);
  });
});

test.describe("model page", () => {
  test("a Degraded model shows its reason on the list, in the panel and on the page", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(row(page, "free-model")).toContainText("The provider rejected the key (401)");
    await row(page, "free-model").getByText("Free model").click();
    await expect(panel(page).getByTestId("problems")).toContainText("Degraded: The provider rejected the key (401)");
    await page.goto("/models/free-model");
    await expect(page.getByTestId("problems")).toContainText("Degraded: The provider rejected the key (401)");
  });

  test("the test snippet uses the name clients send and the gateway address, and explains each answer", async ({ page }) => {
    await setup(page);
    await page.goto("/models/z-ai-glm-5-3#test");
    const snippet = page.getByTestId("model-snippet");
    await expect(snippet).toContainText("curl -s -w '\\nHTTP %{http_code}\\n' http://llm.localtest.me:8080/v1/chat/completions");
    await expect(snippet).toContainText('"model":"z-ai/glm-5.3"');
    await expect(snippet).toContainText("read -s KEY");
    await expect(snippet).not.toContainText("z-ai-glm-5-3"); // the object name never goes into the call
    await expect(page.getByRole("row", { name: /^401 / })).toContainText("The key is wrong, expired, or has no model scope.");
    await expect(page.getByRole("row", { name: /^200 / })).toBeVisible();
    await expect(page.getByTestId("section-test")).toBeInViewport(); // the #test link scrolled to the section
    await snap(page, "console-model-test");
    await page.goto("/models/free-model");
    await expect(page.getByTestId("model-snippet")).toContainText('"model":"nvidia/nemotron-3-ultra-550b-a55b:free"');
  });

  test("the list's Test link opens the page at its test section", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await page.getByRole("link", { name: "Test z-ai-glm-5-3" }).click();
    await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3#test$/);
  });

  test("an admin edits the price from the page header and deletes from the danger zone, which is last and names the model", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.goto("/models/z-ai-glm-5-3");
    await page.getByRole("button", { name: "Edit price" }).click();
    const form = page.getByRole("form", { name: "Price of z-ai-glm-5-3" });
    await form.getByLabel("Input $ per million").fill("1.00");
    await form.getByLabel("Output $ per million").fill("4.00");
    await form.getByRole("button", { name: "Save price" }).click();
    expect(seen.find((s) => s.method === "PUT" && s.path === "/api/models/z-ai-glm-5-3/price")?.body).toEqual({ inputPerMillionTokens: "1.00", outputPerMillionTokens: "4.00" });
    // sections in the order of the kit: header, facts, who, price, test, danger
    const ids = await page.locator("main section[id]").evaluateAll((els) => els.map((e) => e.id));
    expect(ids).toEqual(["who", "price", "test", "danger"]);
    await page.getByRole("button", { name: "Delete", exact: true }).click();
    await expect(page.getByRole("group", { name: "Delete z-ai-glm-5-3" })).toContainText("Delete model z-ai-glm-5-3?");
  });

  test("budgets that apply are the budgets of the groups that can use the model", async ({ page }) => {
    await setup(page);
    await page.goto("/models/z-ai-glm-5-3");
    const price = page.getByTestId("section-price");
    await expect(price).toContainText("$0.6 / $2.2 per million");
    await expect(price.getByRole("link", { name: "eng" })).toBeVisible();
    await expect(price).toContainText("200 requests a day for the group");
    await expect(price.getByRole("link", { name: "ml" })).toHaveCount(0);
  });
});

test.describe("MCP server page", () => {
  test("a row click opens the quick look and the expanding row is gone; the name opens the page with the tools and their states", async ({ page }) => {
    await setup(page);
    await page.goto("/servers");
    await row(page, "github").getByText("GitHub", { exact: true }).click();
    await expect(page).toHaveURL(/\/servers\?server=github$/);
    await expect(row(page, "github")).not.toHaveAttribute("aria-expanded", /.*/);
    const p = panel(page);
    await expect(p.getByRole("heading", { name: "GitHub" })).toBeVisible();
    await expect(p.getByTestId("problems")).toContainText("Degraded: Waiting for the pod");
    await expect(p.getByTestId("problems")).toContainText("Tools changed since approval: create_issue");
    await expect(p).toContainText("Each person signs in to github with their own account");
    await expect(p.getByTestId("section-tools")).toHaveCount(0);
    await row(page, "github").getByRole("link", { name: "github", exact: true }).click();
    await expect(page).toHaveURL(/\/servers\/github$/);
    await expect(page.getByTestId("tool-list_issues")).toContainText("Approved");
    await expect(page.getByTestId("tool-create_issue")).toContainText("Changed or new: waiting for approval");
    await expect(page.getByTestId("reader-github")).toContainText("Tools read with user10@example.com's account");
  });

  test("the page: how it runs, who can use it with the tools each rule allows, the test snippet, and the history from the requests", async ({ page }) => {
    await setup(page);
    await page.goto("/servers/time");
    await expect(page.getByRole("heading", { level: 1, name: "Time" })).toBeVisible();
    await expect(page.locator("dl").getByText("ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf")).toBeVisible();
    await expect(page.getByText("Shared: one identity for everyone")).toBeVisible();
    const who = page.getByTestId("section-who");
    await expect(who).toContainText("eng-time");
    await expect(who).toContainText("lets in eng, a@example.com: get_current_time");
    await expect(who).toContainText("lets in Everyone signed in: all tools");
    const snippet = page.getByTestId("server-snippet");
    await expect(snippet).toContainText("MCP=http://mcp.localtest.me:8080/mcp");
    await expect(snippet).toContainText('"name":"time_get_current_time"');
    const history = page.getByTestId("section-history");
    await expect(history).toContainText("user07@example.com asked for it");
    await expect(history).toContainText("user10@example.com approved it: “Fine for engineering.”");
    const ids = await page.locator("main section[id]").evaluateAll((els) => els.map((e) => e.id));
    expect(ids).toEqual(["who", "tools", "test", "history"]); // no danger zone: the console cannot remove a server yet
    await snap(page, "console-server-page");
  });

  test("an admin approves the changed tools from the header; the front door and pinning are told", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.goto("/servers/github");
    await page.getByRole("button", { name: "Approve changed tools" }).click();
    await expect.poll(() => seen.some((s) => s.method === "POST" && s.path === "/api/servers/github/approve-tools")).toBe(true);
    await page.goto("/servers/wiki");
    await expect(page.getByText("On for this server. The public front door must also be on in the install.")).toBeVisible();
    await expect(page.getByTestId("problems")).toContainText("Tool pinning is off");
    await expect(page.getByTestId("tool-search")).toContainText("Not pinned");
    await expect(page.getByRole("button", { name: "Approve changed tools" })).toHaveCount(0);
  });

  test("a viewer does not get the approve button, and a server no rule names says it is closed", async ({ page }) => {
    await setup(page, { role: "viewer" });
    await page.goto("/servers/github");
    await expect(page.getByRole("button", { name: "Approve changed tools" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Use my account to read tools" })).toHaveCount(0);
    await expect(page.getByTestId("section-who")).toContainText("No access rule names this MCP server. It is closed to everyone until an access rule names it.");
  });

  test("Request a server works while a quick look is open and keeps its draft when another row is chosen", async ({ page }) => {
    await setup(page);
    await page.goto("/servers?server=time");
    await page.getByRole("button", { name: "Request a server" }).click();
    await page.getByLabel("Name", { exact: true }).fill("draft-name");
    await row(page, "github").getByText("GitHub", { exact: true }).click();
    await expect(page.getByLabel("Name", { exact: true })).toHaveValue("draft-name");
    await page.getByRole("button", { name: "Cancel" }).click();
    await expect(panel(page).getByRole("heading", { name: "GitHub" })).toBeVisible();
  });

  test("after a request is sent, the quick look closes so the queue shows the new request", async ({ page }) => {
    await setup(page);
    await page.goto("/servers?server=time");
    await page.getByRole("button", { name: "Request a server" }).click();
    await page.getByLabel("Name", { exact: true }).fill("new-one");
    await page.getByLabel("Image, pinned by digest").fill("ghcr.io/example/mcp-new@sha256:" + "a".repeat(64));
    await page.getByRole("button", { name: "Send request" }).click();
    await expect(page.getByRole("heading", { name: /Waiting for an approver/ })).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
  });

  test("the test call uses a tool that is safe with no arguments", async ({ page }) => {
    const safe = server({ name: "db", displayName: "DB", tools: [{ name: "drop_table", destructiveHint: true }, { name: "list_tables", readOnlyHint: true }] });
    await setup(page, { servers: [safe] });
    await page.goto("/servers/db");
    await expect(page.getByTestId("server-snippet")).toContainText('"name":"db_list_tables"');
    await expect(page.getByTestId("server-snippet")).not.toContainText("drop_table");
  });

  test("the approver queue stays in the column; with a server selected, a bar says how many requests wait and Show returns to the queue", async ({ page }) => {
    await setup(page);
    await page.goto("/servers");
    await expect(page.getByRole("heading", { name: /Waiting for an approver/ })).toBeVisible();
    await row(page, "time").getByText("Time", { exact: true }).click();
    await expect(page.getByTestId("waiting-bar")).toContainText("1 request waiting for an approver");
    await page.getByTestId("waiting-bar").getByRole("button", { name: "Show" }).click();
    await expect(page.getByRole("heading", { name: /Waiting for an approver/ })).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
  });
});

test.describe("accessibility (WCAG AA)", () => {
  const rulesFor = (page: Page) => new AxeBuilder({ page }).include("main").withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]);
  for (const scheme of ["light", "dark"] as const) {
    test(`the panel and the pages have no violations, ${scheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await setup(page);
      for (const path of ["/models?model=free-model", "/models/z-ai-glm-5-3", "/servers?server=github", "/servers/github", "/servers/time#test"]) {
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
