import { expect, test, type Page, type Route } from "@playwright/test";
import { serverProblems } from "../src/lib/forms";

// The create forms (issue 474): a name with any characters, the Kubernetes name the console makes from it, and every
// mistake shown next to its field with the reason. Every API answer is a mock (page.route), so this needs no data: it
// runs against `npm run dev` with AMBIT_URL=http://localhost:5173. Against a console (make test-ui) it first signs in
// as the bootstrap admin (AMBIT_ADMIN_PASSWORD). AMBIT_SCREENSHOTS_DIR writes the screens for the docs.
const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";
const digest = "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949";

type Sent = { method: string; path: string; body: Record<string, unknown> };
type Answer = { status: number; body?: unknown };

// answers: what a POST to a path returns, in order (the last one repeats); without an entry a POST returns 201 {}.
async function setup(page: Page, o: { answers?: Record<string, Answer[]>; models?: object[]; servers?: object[]; rules?: object[] } = {}) {
  const sent: Sent[] = [];
  const count: Record<string, number> = {};
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const p = new URL(req.url()).pathname;
    if (req.method() === "POST") {
      sent.push({ method: "POST", path: p, body: req.postDataJSON() });
      const list = o.answers?.[p];
      if (list) { const a = list[Math.min(count[p] = (count[p] ?? -1) + 1, list.length - 1)]; return a.body === undefined ? route.fulfill({ status: a.status }) : json(route, a.body, a.status); }
      return json(route, {}, 201);
    }
    if (p === "/api/me") return json(route, { email: "user10@example.com", name: "User10", role: "admin", bootstrap: false });
    if (p === "/api/config") return json(route, { mode: "direct", accessMode: "enforce", namespace: "ambit-system" });
    if (p === "/api/models") return json(route, o.models ?? []);
    if (p === "/api/servers") return json(route, o.servers ?? []);
    if (p === "/api/access-rules") return json(route, o.rules ?? []);
    if (p === "/api/groups") return json(route, [{ name: "ops", source: "rules" }]);
    if (p === "/api/connections") return json(route, []);
    if (p === "/api/server-requests/approvers") return json(route, { approvers: [{ email: "user09@example.com", role: "approver" }] });
    if (p === "/api/server-requests") return json(route, []);
    if (p === "/api/admin/service-accounts") return json(route, { settings: { enabled: true, maxDays: 90 }, accounts: [], urls: {} });
    if (p === "/api/settings/keys") return json(route, { enabled: true, inactivityDays: 30, maxDays: 365, lastUsedAvailable: true });
    if (p === "/api/keys" || p === "/api/admin/keys") return json(route, { settings: { enabled: true, inactivityDays: 30, maxDays: 365, lastUsedAvailable: true }, keys: [], urls: {} });
    if (p === "/api/agents") return json(route, { agents: [], settings: { enabled: true, maxTotal: 2000, maxPerPerson: 10, keyMaxDays: 90 } });
    return json(route, []);
  });
  return sent;
}

// Against a console the bootstrap sign-in runs first, before any API answer is mocked (the login page needs the real
// /api/login-options). The tests call signIn() after setup(); by then it has nothing left to do.
async function signInForReal(page: Page) {
  if (!password) return;
  await page.goto("/");
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toBeVisible();
}
test.beforeEach(async ({ page }) => { await signInForReal(page); });
async function signIn(page: Page) { await page.goto("/"); }

async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png`, fullPage: true });
}

const model = (name: string) => ({ name, displayName: name, model: "x", provider: "OpenAI", allowedGroups: [], allowedUsers: [], allSignedIn: false, ready: "True", message: "", price: null, keySecret: "", consoleKey: false });

test("model: a name with a slash and dots is saved under a Kubernetes name the form shows", async ({ page }) => {
  const sent = await setup(page);
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await expect(form.getByTestId("saved-as")).toHaveCount(0); // nothing is shown before a name is typed
  await form.getByLabel("Name", { exact: true }).fill("z-ai/glm-5.3");
  await expect(form.getByTestId("saved-as-name")).toHaveText("z-ai-glm-5-3");
  await expect(form.getByTestId("key-caveat")).toContainText("ambit-llm-z-ai-glm-5-3");
  await form.getByLabel("Model ID").fill("z-ai/glm-5.3");
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ displayName: "z-ai/glm-5.3", model: "z-ai/glm-5.3", provider: "OpenAI" });
  expect(sent[0].body).not.toHaveProperty("name"); // the console makes the object name
});

test("model: Unicode and symbols are fine; a name with nothing usable gets a general name with a code", async ({ page }) => {
  await setup(page);
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("Zürich Modell ☃ (v2)");
  await expect(form.getByTestId("saved-as-name")).toHaveText("zurich-modell-v2");
  await expect(form.getByLabel("Name", { exact: true })).not.toHaveAttribute("aria-invalid", "true");
  await form.getByLabel("Name", { exact: true }).fill("日本語モデル");
  await expect(form.getByTestId("saved-as")).toContainText("no letters or digits");
  await expect(form.getByTestId("saved-as-name")).toHaveText(/^model-[a-z0-9]{4}$/);
});

test("model: a name that is already used gets a short code, and the form says so", async ({ page }) => {
  await setup(page, { models: [model("gpt-5-2")] });
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("GPT 5.2");
  await expect(form.getByTestId("saved-as-name")).toHaveText(/^gpt-5-2-[a-z0-9]{4}$/);
  await expect(form.getByTestId("saved-as")).toContainText("The name gpt-5-2 is already used, so the console adds a short code.");
  await snap(page, "form-model-name");
});

test("model: each mistake is shown next to its field with the reason, and the button says what is still to do", async ({ page }) => {
  const sent = await setup(page);
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await expect(form.getByTestId("still-to-do")).toHaveText("To create the model, still to do: Name, Model ID and API key.");
  await expect(form.getByRole("alert")).toHaveCount(0); // nothing is shown before the person has touched a field or pressed the button
  await form.getByRole("button", { name: "Create model" }).click();
  expect(sent).toHaveLength(0); // nothing is sent while something is missing
  await expect(form.getByLabel("Name", { exact: true })).toHaveAttribute("aria-invalid", "true");
  await expect(form.getByLabel("Name", { exact: true })).toBeFocused(); // the first mistake gets the focus
  await expect(form.getByRole("alert").filter({ hasText: "Give a name." })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "Give the model ID" })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "Enter the provider's API key." })).toBeVisible();
  await snap(page, "form-model-errors");
  // a wrong value is shown at once, with the reason; the reason goes away when the value is right
  await form.getByLabel("Base URL").fill("vllm:8000");
  await expect(form.getByRole("alert").filter({ hasText: "The base URL must look like http://vllm.models.svc:8000/v1" })).toBeVisible();
  await form.getByLabel("Base URL").fill("http://vllm.models.svc:8000/v1");
  await expect(form.getByRole("alert").filter({ hasText: "The base URL must look like" })).toHaveCount(0);
  // a name that is too long
  await form.getByLabel("Name", { exact: true }).fill("x".repeat(101));
  await expect(form.getByRole("alert").filter({ hasText: "The name is too long: at most 100 characters (you typed 101)." })).toBeVisible();
});

test("model: a base URL with a user name or password is refused next to its field", async ({ page }) => {
  const sent = await setup(page);
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("Self hosted");
  await form.getByLabel("Model ID").fill("local-model");
  await form.getByLabel("Base URL").fill("https://user:secret@vllm.models.svc:8000/v1");
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await expect(form.getByRole("alert").filter({ hasText: "The base URL must not contain a user name or password" })).toBeVisible();
  await form.getByRole("button", { name: "Create model" }).click();
  expect(sent).toHaveLength(0);
  await form.getByLabel("Base URL").fill("http://vllm.models.svc:8000/v1");
  await expect(form.getByRole("alert").filter({ hasText: "The base URL must not contain" })).toHaveCount(0);
});

test("model: an answer from the server is shown next to its field in plain words, until the field is changed", async ({ page }) => {
  await setup(page, { answers: { "/api/models": [{ status: 400, body: { error: "Pin the key: the provider refused it.", field: "key" } }, { status: 500 }] } });
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("Mini");
  await form.getByLabel("Model ID").fill("gpt-4o-mini");
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect(form.getByRole("alert").filter({ hasText: "Pin the key: the provider refused it." })).toBeVisible();
  await expect(form.getByLabel("API key")).toHaveAttribute("aria-invalid", "true");
  await form.getByLabel("API key").fill("sk-another");
  await expect(form.getByRole("alert")).toHaveCount(0); // the person changed it: the answer has been dealt with
  // an answer with no message of its own is turned into plain words, never "POST /api/models returned 500"
  await form.getByRole("button", { name: "Create model" }).click();
  await expect(form.getByTestId("form-error")).toContainText("The console had a problem. Try again.");
});

test("MCP server request: a name with symbols, the saved name, and the image and URL checked with their reasons", async ({ page }) => {
  const sent = await setup(page, { servers: [{ name: "postgres-read-only", displayName: "Postgres", image: "", url: "", connection: "", transport: "stdio", ready: "True", message: "", tools: [], rules: [], changedTools: [], toolPinningOff: false }] });
  await signIn(page);
  await page.goto("/servers");
  await page.getByRole("link", { name: "Request a server" }).click();
  const form = page.getByRole("form", { name: "Request a server" });
  await form.getByLabel("Name", { exact: true }).fill("Postgres (read-only)");
  await expect(form.getByTestId("saved-as")).toContainText("The name postgres-read-only is already used, so the console adds four letters or digits.");
  await form.getByLabel("Name", { exact: true }).fill("Zürich: Kalender / Büro");
  await expect(form.getByTestId("saved-as-name")).toHaveText("zurich-kalender-buro");
  await form.getByLabel("Image, pinned by digest").fill("ghcr.io/org/server:1.2");
  await expect(form.getByRole("alert").filter({ hasText: "Pin the image by digest" })).toBeVisible();
  await form.getByLabel("Already running elsewhere, reached by URL").check();
  await form.getByLabel("Server URL").fill("http://mcp.example.com/mcp");
  await expect(form.getByRole("alert").filter({ hasText: "Use https for a server outside the cluster" })).toBeVisible();
  await form.getByLabel("Server URL").fill("https://mcp.example.com/mcp?token=x");
  await expect(form.getByRole("alert").filter({ hasText: "without a query string or a fragment" })).toBeVisible();
  await form.getByLabel("In the cluster, from a container image").check();
  await form.getByLabel("Image, pinned by digest").fill(digest);
  await form.getByRole("button", { name: "Send request" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ displayName: "Zürich: Kalender / Büro", image: digest });
  expect(sent[0].body.serverName).toBeUndefined();
});

test("MCP server request: the server's reason for a rejected request is shown in the form", async ({ page }) => {
  await setup(page, { answers: { "/api/server-requests": [{ status: 400, body: { error: "There is no sign-in app named \"jira\". An admin adds apps under Settings, Apps.", field: "connection" } }] } });
  await signIn(page);
  await page.goto("/servers");
  await page.getByRole("link", { name: "Request a server" }).click();
  const form = page.getByRole("form", { name: "Request a server" });
  await form.getByLabel("Name", { exact: true }).fill("Jira");
  await form.getByLabel("Image, pinned by digest").fill(digest);
  await form.getByRole("button", { name: "Send request" }).click();
  // the field the server names is not on the screen (the sign-in choice is shown for a URL server only): the reason is above the buttons
  await expect(form.getByTestId("form-error")).toContainText("There is no sign-in app named");
});

test("access rule: a display name, and who and what must be chosen, each with its reason", async ({ page }) => {
  const sent = await setup(page, { models: [model("nemotron-3-super")], rules: [{ name: "finance", displayName: "Finance", groups: ["finance"], users: [], allSignedIn: false, models: ["nemotron-3-super"], servers: [], ready: "True", reason: "", message: "", gitManaged: false, createdBy: "x" }] });
  await signIn(page);
  await page.goto("/access-rules");
  await page.getByRole("button", { name: "New rule" }).click();
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).fill("Finance");
  await expect(form.getByTestId("saved-as-name")).toHaveText(/^finance-[a-z0-9]{4}$|^finance-…$/);
  await form.getByLabel("Name", { exact: true }).fill("Finance: payments / Zürich");
  await expect(form.getByTestId("saved-as-name")).toHaveText("finance-payments-zurich");
  await expect(form.getByTestId("still-to-do")).toHaveText("To create the rule, still to do: Who and Can use.");
  await form.getByRole("button", { name: "Create rule" }).click();
  await expect(form.getByRole("alert").filter({ hasText: "Choose who the rule lets in: a group, a person, or everyone signed in." })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "Choose at least one model or MCP server the rule gives access to." })).toBeVisible();
  await expect(form.getByRole("group", { name: "Who" })).toBeFocused(); // no field is wrong before it: the focus goes to the first group with a mistake
  await expect(form.getByRole("group", { name: "Who" })).toHaveAttribute("aria-invalid", "true");
  await snap(page, "form-rule-errors");
  await form.getByLabel("Everyone signed in").check();
  await form.getByLabel(/nemotron-3-super/).check();
  await form.getByRole("button", { name: "Create rule" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ displayName: "Finance: payments / Zürich", allSignedIn: true, models: ["nemotron-3-super"] });
});

// #538: the click on the button blurs the Name field. Its "Give a name." must not move the button before the mouse is
// released: a real mouse click (not Enter) must reach the button and show every mistake.
test("a mouse click on the button reaches it when the Name field has the focus and is empty", async ({ page }) => {
  await setup(page);
  await signIn(page);
  await page.goto("/access-rules");
  await page.getByRole("button", { name: "New rule" }).click();
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).focus();
  await form.getByRole("button", { name: "Create rule" }).click();
  // The press shows every mistake at once; a blur alone would show only the name's.
  await expect(form.getByRole("alert").filter({ hasText: "Choose who the rule lets in" })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "Give a name." })).toBeVisible();
});

test("an empty Name field still shows its mistake when the person leaves it for another field", async ({ page }) => {
  await setup(page);
  await signIn(page);
  await page.goto("/access-rules");
  await page.getByRole("button", { name: "New rule" }).click();
  const form = page.getByRole("form", { name: "New access rule" });
  await form.getByLabel("Name", { exact: true }).focus();
  await form.getByLabel("Everyone signed in").focus();
  await expect(form.getByRole("alert").filter({ hasText: "Give a name." })).toBeVisible();
});

// #503: a person who corrects a value while the request runs has dealt with the answer: it is not shown at the new value.
test("model: an answer that arrives after the person corrected the field is not shown at the corrected value", async ({ page }) => {
  await setup(page);
  let release!: () => void;
  const gate = new Promise<void>((r) => { release = r; });
  await page.route("**/api/models", async (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    await gate;
    return route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "The provider does not know this model.", field: "model" }) });
  });
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("Mini");
  await form.getByLabel("Model ID").fill("gpt-4o-mni");
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await form.getByRole("button", { name: "Create model" }).click();
  await form.getByLabel("Model ID").fill("gpt-4o-mini"); // corrected while the request runs
  const answered = page.waitForResponse((r) => r.url().endsWith("/api/models") && r.request().method() === "POST");
  release();
  await answered;
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))); // the answer has been drawn
  await expect(form.getByRole("alert")).toHaveCount(0);
  await expect(form.getByLabel("Model ID")).not.toHaveAttribute("aria-invalid", "true");
});

test("model: Azure resource name and AWS keys are checked in the browser with the reason at their own field", async ({ page }) => {
  await setup(page);
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("Azure one");
  await form.getByLabel("Model ID").fill("gpt-5.2");
  await form.getByLabel("Provider").selectOption("Azure");
  await form.getByLabel("Azure resource name").fill("A_");
  await form.getByLabel("API key").fill("sk-not-a-real-key");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect(form.getByLabel("Azure resource name")).toHaveAttribute("aria-invalid", "true");
  await expect(form.getByRole("alert").filter({ hasText: "lowercase letters, digits and dashes, 2 to 64 characters" })).toBeVisible();
  await form.getByLabel("Provider").selectOption("Bedrock");
  await form.getByLabel("AWS access key ID").fill("AKIAFAKE0123456789AB");
  await form.getByLabel("AWS secret access key").fill("has a space");
  await form.getByLabel("AWS session token").fill("a b");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect(form.getByLabel("AWS secret access key")).toHaveAttribute("aria-invalid", "true");
  await expect(form.getByLabel("AWS session token")).toHaveAttribute("aria-invalid", "true");
  await expect(form.getByLabel("AWS access key ID")).not.toHaveAttribute("aria-invalid", "true");
});

// The Apps page reads /api/apps and /api/presets; setup() answers every other list with [].
async function appsMocks(page: Page) {
  const app = { name: "github", displayName: "GitHub", authorizationURL: "", tokenURL: "https://github.com/login/oauth/access_token", revocationURL: "", clientID: "c", scopes: [], ready: "True", message: "", gitManaged: false, createdBy: "x", bound: true };
  const preset = { id: "jira", version: 1, displayName: "Jira", category: "Work", serverHost: "mcp.example.com", serverURL: "https://mcp.example.com/mcp", scopes: [], setup: "1. Register an app.\n2. Use https://console.example.com/connections/callback",
    placeholders: [{ name: "tenant", label: "Tenant name", example: "acme" }], clientIDLabel: "Client ID", clientSecretLabel: "Client secret", preview: false, revokes: true, docs: "https://docs.example.com" };
  await page.route("**/api/apps", (r) => r.request().method() === "GET" ? r.fulfill({ json: { callbackURL: "https://console.example.com/connections/callback", apps: [app] } }) : r.fallback());
  await page.route("**/api/presets", (r) => r.fulfill({ json: [preset] }));
  await page.route("**/api/apps/unfinished", (r) => r.fulfill({ json: [] }));
}

test("app: one name field with any characters; the object name is shown, and what is missing is said with its reason", async ({ page }) => {
  const sent = await setup(page);
  await appsMocks(page);
  await signIn(page);
  await page.goto("/settings/apps");
  await page.getByRole("button", { name: "Add an app" }).click();
  await page.getByRole("button", { name: "Custom app…" }).click();
  const form = page.getByRole("form", { name: "Add an app" });
  await expect(form.getByTestId("still-to-do")).toHaveText("To add the app, still to do: Name, Authorization URL, Token URL, Client ID and Client secret.");
  await form.getByLabel("Name users see").fill("GitHub");
  await expect(form.getByTestId("saved-as-name")).toHaveText(/^github-[a-z0-9]{4}$/); // github is already an app
  await expect(form.getByTestId("saved-as")).toContainText("The name github is already used");
  await form.getByLabel("Name users see").fill("Jira Cloud (EU) ✓");
  await expect(form.getByTestId("saved-as-name")).toHaveText("jira-cloud-eu");
  await form.getByRole("button", { name: "Add app" }).press("Enter");
  await expect(form.getByRole("alert").filter({ hasText: "Give the authorization URL from the provider's OAuth settings." })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "Give the client secret" })).toBeVisible();
  await expect(form.getByLabel("Authorization URL")).toBeFocused();
  await form.getByLabel("Authorization URL").fill("https://auth.example.com/authorize");
  await form.getByLabel("Token URL").fill("https://auth.example.com/token");
  await form.getByLabel("Client ID").fill("id");
  await form.getByLabel("Client secret").fill("secret-not-real");
  await snap(page, "form-app-name");
  await form.getByRole("button", { name: "Add app" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ name: "jira-cloud-eu", displayName: "Jira Cloud (EU) ✓", authorizationURL: "https://auth.example.com/authorize", clientID: "id" });
});

test("app: a retry after a failed save sends the same name, even when the app list now has it", async ({ page }) => {
  const sent = await setup(page, { answers: { "/api/apps": [{ status: 500, body: { error: "the cluster did not answer" } }, { status: 201, body: {} }] } });
  await appsMocks(page);
  await signIn(page);
  await page.goto("/settings/apps");
  await page.getByRole("button", { name: "Add an app" }).click();
  await page.getByRole("button", { name: "Custom app…" }).click();
  const form = page.getByRole("form", { name: "Add an app" });
  await form.getByLabel("Name users see").fill("Jira Cloud");
  await form.getByLabel("Authorization URL").fill("https://auth.example.com/authorize");
  await form.getByLabel("Token URL").fill("https://auth.example.com/token");
  await form.getByLabel("Client ID").fill("id");
  await form.getByLabel("Client secret").fill("secret-not-real");
  await form.getByRole("button", { name: "Add app" }).click();
  await expect(form.getByTestId("form-error")).toContainText("The cluster did not answer");
  // The first request did create the app: the list now has it, so a fresh choice would be jira-cloud-xxxx.
  await page.route("**/api/apps", (r) => r.request().method() === "GET"
    ? r.fulfill({ json: { callbackURL: "https://console.example.com/connections/callback", apps: [{ name: "jira-cloud", displayName: "Jira Cloud", authorizationURL: "", tokenURL: "", revocationURL: "", clientID: "c", scopes: [], ready: "True", message: "", gitManaged: false, createdBy: "x", bound: true }] } })
    : r.fallback());
  await page.evaluate(() => window.dispatchEvent(new Event("visibilitychange"))); // the list is read again
  await expect(form.getByTestId("saved-as")).toContainText("already used");
  await form.getByRole("button", { name: "Add app" }).click();
  await expect.poll(() => sent.length).toBe(2);
  expect(sent[1].body.name).toBe(sent[0].body.name);
  expect(sent[0].body.name).toBe("jira-cloud");
});

test("app from a preset: the same name field, the preset's own values, and the object name it sends", async ({ page }) => {
  const sent = await setup(page);
  await appsMocks(page);
  await signIn(page);
  await page.goto("/settings/apps/add/jira");
  const form = page.getByRole("form", { name: "Add Jira" });
  await expect(form.getByLabel("Name users see")).toHaveValue("Jira");
  await expect(form.getByTestId("still-to-do")).toHaveText("To add Jira, still to do: Tenant name, Client ID and Client secret.");
  await form.getByRole("button", { name: "Add Jira" }).press("Enter");
  await expect(form.getByRole("alert").filter({ hasText: "Give Tenant name." })).toBeVisible();
  await expect(form.getByLabel("Tenant name")).toBeFocused();
  await form.getByLabel("Tenant name").fill("acme");
  await form.getByLabel("Name users see").fill("Jira (Acme) / Zürich");
  await expect(form.getByTestId("saved-as-name")).toHaveText("jira-acme-zurich");
  await form.getByLabel("Client ID").fill("id");
  await form.getByLabel("Client secret").fill("secret-not-real");
  await form.getByRole("button", { name: "Add Jira" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].path).toBe("/api/apps/from-preset");
  expect(sent[0].body).toMatchObject({ preset: "jira", name: "jira-acme-zurich", displayName: "Jira (Acme) / Zürich", values: { tenant: "acme" } });
});

test("service account: the identity follows the name, and a group the console cannot use is explained", async ({ page }) => {
  const sent = await setup(page);
  await signIn(page);
  await page.goto("/settings/service-accounts");
  await page.getByRole("button", { name: "New service account" }).click();
  const form = page.getByRole("form", { name: "New service account" });
  await form.getByLabel("Name", { exact: true }).fill("CI deploy (production) ✓");
  await expect(form.getByTestId("sa-identity")).toHaveText("ci-deploy-production@svc.ambit.internal");
  await form.getByLabel("Group").fill("ambit-admins");
  await expect(form.getByRole("alert")).toContainText("ambit-admins is a console role; a service account cannot be in it. Choose another group.");
  await form.getByLabel("Group").fill("my group");
  await expect(form.getByRole("alert")).toContainText("A group may have letters, digits and . _ @ / - only");
  await form.getByLabel("Description").fill("d".repeat(201));
  await expect(form.getByRole("alert").filter({ hasText: "The description is too long: at most 200 characters (you typed 201)." })).toBeVisible();
  await form.getByLabel("Description").fill("");
  await form.getByLabel("Group").fill("eng-ci");
  await form.getByRole("button", { name: "Create", exact: true }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ displayName: "CI deploy (production) ✓", group: "eng-ci" });
  expect(sent[0].body).not.toHaveProperty("name");
});

test("agent: an itself-mode agent's account name is made from its name, and the group is checked", async ({ page }) => {
  const sent = await setup(page);
  await signIn(page);
  await page.goto("/agents");
  await page.getByRole("button", { name: "New agent" }).click();
  const form = page.getByRole("form", { name: "New agent" });
  await form.getByLabel("Itself.", { exact: false }).check();
  await expect(form.getByLabel("Account name")).toHaveCount(0);
  await form.getByLabel("Name", { exact: true }).fill("Nightly report: Zürich/Büro");
  await expect(form).toContainText("nightly-report-zurich-buro@svc.ambit.internal");
  await form.getByRole("button", { name: "Create agent" }).click();
  expect(sent).toHaveLength(0);
  await expect(form.getByRole("alert").filter({ hasText: "Give a group." })).toBeVisible();
  await form.getByLabel("Group").fill("ops");
  await form.getByRole("button", { name: "Create agent" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ mode: "itself", displayName: "Nightly report: Zürich/Büro", group: "ops" });
  expect(sent[0].body).not.toHaveProperty("name");
});

test("key: any characters in the name; an empty name and a server answer for the end date are shown at their fields", async ({ page }) => {
  const sent = await setup(page, { answers: { "/api/keys": [{ status: 400, body: { error: "Choose an end date: 30, 90 or 365 days from now.", field: "days" } }, { status: 201, body: {} }] } });
  await signIn(page);
  await page.goto("/keys");
  await page.getByRole("button", { name: "Create key" }).click();
  const form = page.getByRole("form", { name: "New key" });
  await form.getByRole("button", { name: "Create", exact: true }).click();
  expect(sent).toHaveLength(0);
  await expect(form.getByRole("alert").filter({ hasText: "Give a key name." })).toBeVisible();
  await form.getByLabel("Name", { exact: true }).fill("Büro-Laptop ☃ / 2026");
  await expect(form.getByRole("alert")).toHaveCount(0);
  await form.getByRole("button", { name: "Create", exact: true }).click();
  await expect(form.getByLabel("End date")).toHaveAttribute("aria-invalid", "true");
  await expect(form.getByRole("alert")).toContainText("Choose an end date: 30, 90 or 365 days from now.");
  expect(sent[0].body).toMatchObject({ name: "Büro-Laptop ☃ / 2026" });
});

test("the form's fields, errors and button fit inside the form at phone width", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await setup(page);
  await signIn(page);
  await page.goto("/models");
  await page.getByRole("button", { name: "Add model" }).click();
  const form = page.getByRole("form", { name: "Add model" });
  await form.getByLabel("Name", { exact: true }).fill("z-ai/glm-5.3");
  await form.getByRole("button", { name: "Create model" }).click();
  await expect(form.getByRole("alert").first()).toBeVisible();
  // The page shell is not yet laid out for a phone (issue filed); the form's own content must not run out of the form.
  const outside = await form.evaluate((f) => { const r = f.getBoundingClientRect(); return [...f.querySelectorAll("*")].filter((e) => e.getBoundingClientRect().right > r.right + 1).map((e) => e.tagName); });
  expect(outside).toEqual([]);
  await snap(page, "form-model-phone");
});

test("server: an admin who adds an image server can give it a temporary folder; a request and a URL server cannot", async ({ page }) => {
  const sent = await setup(page);
  await signIn(page);
  await page.goto("/servers/new");
  const form = page.getByRole("form", { name: "Add server" });
  await expect(form.getByText("Files are lost when the server restarts.")).toBeVisible();
  await form.getByLabel("Name", { exact: true }).fill("Memory");
  await form.getByLabel("Image, pinned by digest").fill(digest);
  await form.getByLabel("Give the server a folder it can write to").check();
  await form.getByLabel("Size limit (MiB)").fill("2000");
  await form.getByLabel("Path").fill("/etc/x");
  await form.getByRole("button", { name: "Add server" }).click();
  await expect(form.getByRole("alert").filter({ hasText: "a whole number from 1 to 1024" })).toBeVisible();
  await expect(form.getByRole("alert").filter({ hasText: "a system folder" })).toBeVisible();
  expect(sent).toHaveLength(0);
  await snap(page, "form-server-temporary-folder");
  // the other two ways do not show the setting
  await form.getByLabel("Already running elsewhere, reached by URL").check();
  await expect(form.getByText("Temporary folder")).toHaveCount(0);
  await page.getByLabel("Ask for it (another approver decides)").check();
  await page.getByLabel("In the cluster, from a container image").check();
  await expect(page.getByText("Temporary folder")).toHaveCount(0);
  await page.getByLabel("Add the server now (no approval)").check();
  await form.getByLabel("Image, pinned by digest").fill(digest);
  await form.getByLabel("Size limit (MiB)").fill("32");
  await form.getByLabel("Path").fill("/data");
  await form.getByRole("button", { name: "Add server" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].body).toMatchObject({ temporaryFolder: { sizeMiB: 32, mountPath: "/data" } });
});

test("server: the form accepts the folders that public server images write to, and not /", () => {
  const problems = (mountPath: string) => serverProblems({ displayName: "x", image: digest, url: "", remote: false, transport: "stdio", reason: "", folder: { sizeMiB: "64", mountPath } });
  for (const path of ["/tmp", "/home/mcp", "/app/logs", "/.cache", "/home/node/.cache", "/var/lib/mcp/.local"]) expect(problems(path), path).toEqual([]);
  expect(problems("/")).toHaveLength(1);
});
