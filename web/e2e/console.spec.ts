import { expect, test, type Page } from "@playwright/test";
import { goTo } from "./nav";
import { kubeContext, kubectl as kubectlOn } from "./kube";

const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";

// The live console address (AMBIT_URL or the CI cluster on port 8080) with the host name of another localtest.me service.
function liveURL(host: string): string {
  const url = new URL((process.env.AMBIT_URL ?? "").trim() || "http://console.localtest.me:8080");
  url.hostname = `${host}.localtest.me`;
  return url.origin;
}

// These tests sign in and run kubectl against a cluster: without the password and an explicit test context they do nothing.
test.skip(!password || !kubeContext(), "needs AMBIT_ADMIN_PASSWORD and AMBIT_E2E_CONTEXT (use `make test-ui`)");

// Screens for review: written only when AMBIT_SCREENSHOTS_DIR is set.
async function snap(page: Page, name: string) {
  const dir = process.env.AMBIT_SCREENSHOTS_DIR;
  if (!dir) return;
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: `${dir}/${name}.png` });
}

// Fail any test whose page reports a Content-Security-Policy violation.
test.beforeEach(async ({ page }) => {
  const violations: string[] = [];
  page.on("console", (m) => { if (/Content Security Policy/i.test(m.text())) violations.push(m.text()); });
  (page as Page & { _cspViolations?: string[] })._cspViolations = violations;
});
test.afterEach(async ({ page }) => {
  expect((page as Page & { _cspViolations?: string[] })._cspViolations ?? []).toEqual([]);
});

async function signInAsBootstrapAdmin(page: Page) {
  test.skip(!password, "AMBIT_ADMIN_PASSWORD not set");
  await page.goto("/");
  await expect(page).toHaveURL(/\/login$/);
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
}

test("unauthenticated visitors land on the login page", async ({ page }) => {
  await page.goto("/access-rules");
  await expect(page).toHaveURL(/\/login$/);
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
});

test("sign-in page says where a lost bootstrap password is", async ({ page }) => {
  await page.goto("/login");
  const hint = page.getByTestId("lost-password-hint");
  await expect(hint).toBeVisible();
  await expect(hint).toContainText("ambit admin reset-password");
  await expect(hint).toContainText("ambit local password");
  await expect(hint).toContainText("ambit-initial-admin");
  await expect(hint).toContainText("only a hash");
});

test("bootstrap admin signs in and sees the overview", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await expect(page.getByText("You are using the bootstrap admin.")).toBeVisible();
});

test("theme switch changes and remembers the mode", async ({ page }) => {
  await page.goto("/login");
  await page.getByRole("button", { name: "Dark" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.getByRole("button", { name: "System" }).click();
  await expect(page.locator("html")).not.toHaveAttribute("data-theme", /.+/);
});

test("admin creates a rule in the form, sees the merged policy, and deletes it", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, /Access rules/);
  await page.getByRole("button", { name: "New rule" }).click();
  await page.getByLabel("Name", { exact: true }).fill("ui-test-finance");
  await page.getByRole("combobox", { name: "Group names" }).fill("finance");
  await page.getByRole("combobox", { name: "Group names" }).press("Enter");
  await page.getByLabel(/nemotron-3-super/).check();
  await page.getByRole("button", { name: "Create rule" }).click();
  await expect(page).toHaveURL(/rule=ui-test-finance/);
  await expect(page.getByText("created in the console by admin@ambit.local")).toBeVisible();
  await expect(page.getByText(/\(has\(apiKey\.keyId\) \? apiKey\.groups : \(has\(jwt\.groups\) \? jwt\.groups : \[\]\)\)\.exists\(g, g in \["finance"/)).toBeVisible();
  await page.getByRole("button", { name: "Delete", exact: true }).click();
  await page.getByRole("button", { name: "Delete ui-test-finance" }).click();
  await expect(page.getByRole("cell", { name: "ui-test-finance" })).toHaveCount(0);
});

test("group field suggests known groups, adds and removes chips, and explains where groups come from", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  const made = await page.request.post("/api/access-rules", { data: { name: "ui-test-known-group", groups: ["e2e-payments-team"], models: ["nemotron-3-super"] } });
  expect(made.status()).toBe(201);
  try {
    await page.goto("/access-rules/new");
    await expect(page.getByTestId("groups-help")).toContainText("Groups come from your identity provider. Ambit does not create them.");
    await expect(page.getByRole("link", { name: "Groups and console roles" })).toHaveAttribute("href", "https://ambitproject.dev/docs/install#groups-and-console-roles");
    const box = page.getByRole("combobox", { name: "Group names" });
    await box.fill("PAYMENTS");
    await page.getByRole("option", { name: /e2e-payments-team/ }).click();
    await expect(page.getByTestId("group-chip-e2e-payments-team")).toBeVisible();
    await page.getByRole("button", { name: "Remove e2e-payments-team" }).click();
    await expect(page.getByTestId("group-chip-e2e-payments-team")).toHaveCount(0);
    // A name that is not known can be added; an invalid one is refused with a message.
    await box.fill("brand-new-group");
    await expect(page.getByRole("option", { name: "Add 'brand-new-group'" })).toBeVisible();
    await box.press("Enter");
    await expect(page.getByTestId("group-chip-brand-new-group")).toBeVisible();
    await box.fill("bad name!");
    await box.press("Enter");
    await expect(page.getByText(/is not a valid group name/)).toBeVisible();
    await expect(page.getByTestId("group-chip-bad name!")).toHaveCount(0);
    await box.fill("");
    await box.press("Backspace");
    await expect(page.getByTestId("group-chip-brand-new-group")).toHaveCount(0);
  } finally {
    await page.request.delete("/api/access-rules/ui-test-known-group");
  }
});

test("a rule can name people by email, alone or with groups", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  try {
    await page.goto("/access-rules/new");
    await expect(page.getByTestId("people-help")).toHaveText("Prefer groups; use people for exceptions.");
    await page.getByLabel("Name", { exact: true }).fill("ui-test-people");
    const box = page.getByRole("textbox", { name: "Email addresses" });
    await box.fill("not an email");
    await box.press("Enter");
    await expect(page.getByText(/is not an email address/)).toBeVisible();
    await box.fill(" Pilot.User@example.com ");
    await box.press("Enter");
    await expect(page.getByTestId("person-chip-pilot.user@example.com")).toBeVisible();
    await page.getByLabel(/nemotron-3-super/).check();
    await page.getByRole("button", { name: "Create rule" }).click();
    await expect(page).toHaveURL(/rule=ui-test-people/);
    await expect(page.getByText("People: pilot.user@example.com")).toBeVisible();
    await expect(page.getByText(/in \["pilot\.user@example\.com"\]/)).toBeVisible();
    await expect(page.getByRole("row", { name: /ui-test-people/ })).toContainText("pilot.user@example.com");
  } finally {
    await page.request.delete("/api/access-rules/ui-test-people");
  }
});

test("creating a rule that duplicates another rule shows the refusal", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  const made = await page.request.post("/api/access-rules", { data: { name: "ui-test-dup-a", groups: ["e2e-dup"], models: ["nemotron-3-super"] } });
  expect(made.status()).toBe(201);
  try {
    await page.goto("/access-rules/new");
    await page.getByLabel("Name", { exact: true }).fill("ui-test-dup-b");
    await page.getByRole("combobox", { name: "Group names" }).fill("e2e-dup");
    await page.getByRole("combobox", { name: "Group names" }).press("Enter");
    await page.getByLabel(/nemotron-3-super/).check();
    await page.getByRole("button", { name: "Create rule" }).click();
    await expect(page.getByText("access rule ui-test-dup-a already grants exactly this")).toBeVisible();
  } finally {
    await page.request.delete("/api/access-rules/ui-test-dup-a");
  }
});

test("MCP servers: tools are listed, and a request waits for another approver", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, /MCP servers/);
  await expect(page.getByRole("heading", { name: "MCP servers" })).toBeVisible();
  const time = page.getByRole("row", { name: /^time\b/i }).first();
  await expect(time.getByText("Running")).toBeVisible();
  await time.getByText("Running").click(); // a row click opens the quick look (issue 479); the name opens the page with the tools
  await expect(page.locator("[data-quick-look]").getByRole("heading", { name: /time/i })).toBeVisible();
  await time.locator('a[href$="/servers/time"]').first().click();
  await expect(page).toHaveURL(/\/servers\/time$/);
  await expect(page.getByTestId("tool-get_current_time")).toContainText("Approved");
  await page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link", { name: "MCP servers" }).click();

  const name = `ui-${Date.now().toString(36)}`; // unique per run; step 4b's cleanup removes requests
  await page.getByRole("link", { name: "Request a server" }).click();
  await page.getByLabel("Name", { exact: true }).fill(name);
  await page.getByLabel("Image, pinned by digest").fill("ghcr.io/stacklok/dockyard/uvx/mcp-server-time:2026.8.18");
  await page.getByRole("button", { name: "Send request" }).click();
  await expect(page.getByText(/Pin the image by digest/)).toBeVisible();
  await page.getByLabel("Image, pinned by digest").fill(
    "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949");
  await page.getByRole("button", { name: "Send request" }).click();
  const card = page.getByTestId(`request-${name}`);
  await expect(card.getByText("You asked for this, so another approver decides.")).toBeVisible();
  await expect(card.getByRole("button", { name: /^Approve/ })).toHaveCount(0);
});

// Issue 479, against the real console: a row opens the quick look, the name opens the page, and the page holds the
// test snippet with the name clients send. (e2e/detail-kit.spec.ts, model-detail.spec.ts and server-detail.spec.ts cover the states and the keyboard with mocked answers.)
test("Models and MCP servers: the quick look and the page show real objects and a test snippet", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await page.goto("/models");
  const row = page.getByTestId("model-mock-unpriced");
  const client = (await row.locator("td").nth(1).innerText()).trim();
  await row.locator("td").nth(1).click();
  await expect(page).toHaveURL(/\/models\?model=mock-unpriced$/);
  await expect(page.locator("[data-quick-look]")).toContainText("mock-unpriced");
  await row.locator('a[href$="/models/mock-unpriced"]').first().click();
  await expect(page).toHaveURL(/\/models\/mock-unpriced$/);
  await expect(page.getByTestId("model-snippet")).toContainText("/v1/chat/completions");
  await expect(page.getByTestId("model-snippet")).toContainText(`"model":"${client}"`);
  await snap(page, "5-model-page");
  await page.goto("/servers/time");
  await expect(page.getByTestId("tool-get_current_time")).toContainText("Approved");
  // the call line names a tool only when the server marks one as read-only, so the test does not pin which
  await expect(page.getByTestId("server-snippet")).toContainText('"method":"tools/list"');
  await snap(page, "6-server-page");
});

test("MCP servers: a server already running elsewhere is requested by URL", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, /MCP servers/);
  const name = `ui-remote-${Date.now().toString(36)}`;
  await page.getByRole("link", { name: "Request a server" }).click();
  await page.getByLabel("Name", { exact: true }).fill(name);
  await page.getByLabel("Already running elsewhere, reached by URL").check();
  await page.getByLabel("Server URL").fill("http://mcp.example.com/mcp");
  await page.getByRole("button", { name: "Send request" }).click();
  await expect(page.getByText(/Use https for a server outside the cluster/)).toBeVisible();
  await page.getByLabel("Server URL").fill("https://mcp.example.com/mcp");
  await page.getByRole("button", { name: "Send request" }).click();
  const card = page.getByTestId(`request-${name}`);
  await expect(card.getByText("https://mcp.example.com/mcp")).toBeVisible();
  await expect(card.getByText(/streamable-http/)).toBeVisible();
});

// Issue #112: a request and a refused self-approval are audit records, shown in the Audit page's third search.
test("Audit lists MCP app requests and refused approvals", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  const name = `ui-audit-${Date.now().toString(36)}`;
  const req = await page.request.post("/api/server-requests", { data: { serverName: name, url: "https://mcp.example.com/audit" } });
  expect(req.status()).toBe(201);
  const created = await req.json();
  const reqName = created.name;
  expect((await page.request.post(`/api/server-requests/${reqName}/approve`, { data: { uid: created.uid } })).status()).toBe(403); // own request

  await goTo(page, "Audit");
  await page.locator("#audit-mode").selectOption("approvals");
  await expect(page.getByLabel("Email (optional)")).toHaveValue("");
  const rows = page.getByTestId("app-events").getByRole("row").filter({ hasText: name });
  await expect(async () => {
    await page.getByRole("button", { name: "Search" }).click();
    await expect(rows).toHaveCount(2, { timeout: 2000 });
  }).toPass({ timeout: 90_000 });
  await expect(rows.filter({ hasText: "Requested" })).toContainText("admin@ambit.local");
  await expect(rows.filter({ hasText: "Approve refused" })).toContainText("own request");
});

test("rules form offers each server's tools", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await page.goto("/access-rules/new");
  await page.getByLabel(/^time\b/).check();
  await page.getByLabel("Only these tools").check();
  await expect(page.getByLabel("convert_time")).toBeVisible();
  await expect(page.getByLabel("get_current_time")).toBeVisible();
  // Argument limits: typed values keep their commas and spaces while typing.
  await page.getByLabel("get_current_time").check();
  const limits = page.getByTestId("limits-time");
  await limits.getByRole("button", { name: "Add a limit" }).click();
  await limits.getByLabel("Argument name").fill("timezone");
  await limits.getByLabel("Values").pressSequentially("UTC, Europe/Paris");
  await expect(limits.getByLabel("Values")).toHaveValue("UTC, Europe/Paris");
});

test("Sign-in settings: Check verifies the provider and shows the callback URL", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Sign-in");
  await expect(page.getByRole("heading", { name: "Sign-in", exact: true })).toBeVisible();
  await page.getByLabel("Issuer URL").fill(`${liveURL("keycloak")}/realms/acme/`);
  await page.getByRole("button", { name: "Check" }).click();
  await expect(page.getByText(/a trailing slash counts/)).toBeVisible();
  await page.getByLabel("Issuer URL").fill(`${liveURL("keycloak")}/realms/acme`);
  await page.getByRole("button", { name: "Check" }).click();
  await expect(page.getByTestId("sso-check")).toContainText(`${liveURL("console")}/dex/callback`);
});

test("My connections page lists the apps you can connect", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "My connections");
  await expect(page.getByRole("heading", { name: "My connections" })).toBeVisible();
  await expect(page.getByText("Each call uses your grant, never someone else's.")).toBeVisible();
});

test("Offboarding page shows the SCIM endpoint and reveals the token on request", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Offboarding");
  await expect(page.getByText(`${liveURL("console")}/scim/v2`)).toBeVisible();
  await page.getByRole("button", { name: "Show token" }).click();
  await expect(page.getByRole("button", { name: "Show token" })).toHaveCount(0);
});

test("Audit page searches one person's calls", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Audit");
  await page.getByLabel("Email").fill("user01@example.com");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByTestId("audit-count")).toContainText(/\d+ calls?/);
  await expect(page.getByRole("button", { name: "Export CSV" })).toBeVisible();
});

// Issue #117: a model list call, the name of a refused model, and a request with an invalid key are in Audit.
test("Audit page shows model lists, refused model names and invalid-key requests", async ({ page, request }) => {
  test.setTimeout(240_000); // two waits of up to 90 s for records to reach ClickHouse
  const llm = `${liveURL("llm")}/v1`;
  const tok = await request.post(`${liveURL("keycloak")}/realms/acme/protocol/openid-connect/token`, {
    form: { grant_type: "password", client_id: "ambit-cli-test", username: "user01", password: "user01-test-pass" } });
  const auth = { Authorization: `Bearer ${(await tok.json()).access_token}` };
  expect((await request.get(`${llm}/models`, { headers: auth })).status()).toBe(200);
  const chat = (model: string, headers: Record<string, string>) =>
    request.post(`${llm}/chat/completions`, { headers, data: { model, messages: [{ role: "user", content: "hi" }] } });
  expect((await chat("ui/no-such-model", auth)).status()).toBe(404);
  expect((await chat("mock/unpriced", { Authorization: "Bearer ambit_uitestuitestuitestuitestuitestuitestuitest1" })).status()).toBe(403);

  await signInAsBootstrapAdmin(page);
  await goTo(page, "Audit");
  await page.getByLabel("Email").fill("user01@example.com");
  await expect(async () => {
    await page.getByRole("button", { name: "Search" }).click();
    await expect(page.getByRole("cell", { name: "ui/no-such-model" }).first()).toBeVisible({ timeout: 2000 });
  }).toPass({ timeout: 90_000 });
  await expect(page.getByRole("cell", { name: "Model list" }).first()).toBeVisible();

  await page.locator("#audit-mode").selectOption("invalid");
  await expect(page.getByLabel("Email")).toHaveCount(0);
  await expect(async () => {
    await page.getByRole("button", { name: "Search" }).click();
    await expect(page.getByRole("cell", { name: "/v1/chat/completions" }).first()).toBeVisible({ timeout: 2000 });
  }).toPass({ timeout: 90_000 });
  await expect(page.getByRole("columnheader", { name: "Client" })).toBeVisible();
});

test("Budgets page adds, changes and removes a group budget", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Budgets");
  await expect(page.getByRole("heading", { name: "Budgets" })).toBeVisible();
  await page.getByRole("button", { name: "New budget" }).click();
  await page.getByLabel("Group (as your identity provider names it)").fill("ui-test-group");
  await page.getByLabel("Each person, requests per day").fill("25");
  await page.getByLabel("Each person, requests per minute").fill("7");
  await page.getByRole("button", { name: "Add budget" }).click();
  const card = page.getByTestId("budget-ui-test-group");
  await expect(card.getByText("Each person, requests today: 25")).toBeVisible();
  await expect(card.getByText("Each person, requests this minute: 7")).toBeVisible();
  await card.getByRole("button", { name: "Edit" }).click();
  await page.getByLabel("Each person, requests per day").fill("40");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(card.getByText("Each person, requests today: 40")).toBeVisible();
  await card.getByRole("button", { name: "Delete" }).click();
  await card.getByRole("button", { name: "Remove budget" }).click();
  await expect(card).toHaveCount(0);
});

test("Apps page adds an app for per-user sign-in and removes it", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Apps");
  await page.getByRole("button", { name: "Add an app" }).click();
  await page.getByRole("button", { name: "Custom app…" }).click();
  await expect(page.getByText(/\/connections\/callback/)).toBeVisible();
  const name = `ui-app-${Date.now().toString(36)}`;
  await page.getByLabel("Name users see").fill(`UI app ${name.slice(7)}`); // the console makes the object name from it: ui-app-<time>
  await expect(page.getByTestId("saved-as-name")).toHaveText(name);
  await page.getByLabel("Authorization URL").fill("https://auth.example.com/authorize");
  await page.getByLabel("Token URL").fill("https://auth.example.com/token");
  await page.getByLabel(/Revocation URL/).fill("https://api.github.com/applications/ui-client/grant");
  await page.getByLabel("Client ID").fill("ui-client");
  await page.getByLabel("Client secret").fill("ui-secret-not-shown");
  await page.getByRole("button", { name: "Add app" }).click();
  const row = page.getByTestId(`app-${name}`);
  await expect(row.getByText(`UI app ${name.slice(7)}`)).toBeVisible();
  await expect(page.getByText("ui-secret-not-shown")).toHaveCount(0);
  await expect(row.getByRole("cell", { name: "Yes", exact: true })).toBeVisible();
  await row.getByRole("button", { name: "Remove" }).click();
  await row.getByRole("button", { name: "Remove app" }).click();
  await expect(row).toHaveCount(0);
});

test("Dependencies page shows each component, its failure mode and its health", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Dependencies");
  const gateway = page.getByTestId("dep-Gateway");
  await expect(gateway.getByText("Answers")).toBeVisible();
  await expect(gateway.getByText(/All MCP and LLM requests fail/)).toBeVisible();
  await expect(page.getByTestId("dep-ClickHouse").getByText("answers queries")).toBeVisible();
  await expect(page.getByTestId("dep-Valkey").getByText(/Fails (open|closed)\./)).toBeVisible();
  await expect(page.getByText("Everything answers")).toBeVisible();
});

test("Budgets page sets a dollar limit and shows estimated spend", async ({ page }) => {
  await signInAsBootstrapAdmin(page);
  await page.goto("/budgets");
  await page.getByRole("button", { name: "New budget" }).click();
  await page.getByLabel("Group (as your identity provider names it)").fill("ui-dollars");
  await page.getByLabel("Group dollars per day").fill("50");
  await page.getByRole("button", { name: "Add budget" }).click();
  const row = page.getByTestId("budget-ui-dollars");
  await expect(row.getByText("$0.00 of $50 (estimated)")).toBeVisible();
  // 3 units ($0.00003) spent: shown exactly, not as $0.00
  const key = `ambit-llm_spend_group_ui-dollars_${Math.floor(Date.now() / 86_400_000) * 86_400}`;
  const valkey = (...a: string[]) => {
    const pw = Buffer.from(kubectlOn(["-n", "ambit-system", "get", "secret", "ambit-valkey", "-o", "jsonpath={.data.password}"], { encoding: "utf8" }), "base64").toString();
    return kubectlOn(["-n", "ambit-system", "exec", "-i", "statefulset/ambit-valkey", "--", "sh", "-c",
      'IFS= read -r REDISCLI_AUTH; export REDISCLI_AUTH; exec valkey-cli "$@"', "sh", ...a], { input: pw + "\n" });
  };
  valkey("SET", key, "3");
  try {
    await page.reload();
    await expect(row.getByText("$0.00003 of $50 (estimated)")).toBeVisible();
  } finally {
    valkey("DEL", key);
  }
  await row.getByRole("button", { name: "Delete" }).click();
  await row.getByRole("button", { name: "Remove budget" }).click();
  await expect(row).toHaveCount(0);
});

test.describe("model prices", () => {
  const kubectl = (args: string[], input?: string) => kubectlOn(["-n", "ambit-system", ...args], { input });
  test.beforeAll(() => {
    kubectl(["apply", "-f", "-"], `apiVersion: ambitproject.dev/v1alpha1
kind: Model
metadata: { name: ui-gpt }
spec: { provider: OpenAI, model: gpt-4o-mini, credentialsRef: { name: ambit-llm-mock } }
`);
  });
  test.afterAll(() => { kubectl(["delete", "models.ambitproject.dev", "ui-gpt", "--ignore-not-found"]); });

  test("Model page: an admin edits and removes a price", async ({ page }) => {
    await signInAsBootstrapAdmin(page);
    await page.goto("/models/mock-unpriced"); // Edit price is in the page header (issue 479)
    const price = page.getByTestId("section-price");
    await expect(price.getByText(/^No price/)).toBeVisible();
    await page.getByRole("button", { name: "Edit price" }).click();
    await page.getByLabel("Input $ per million").fill("1.00");
    await page.getByLabel("Output $ per million").fill("4.00");
    await page.getByRole("button", { name: "Save price" }).click();
    await expect(price.getByText("$1.00 / $4.00 per million")).toBeVisible();
    await page.getByRole("button", { name: "Edit price" }).click();
    await page.getByRole("button", { name: "Remove price" }).click();
    await expect(price.getByText(/^No price/)).toBeVisible();
    await page.goto("/models");
    await expect(page.getByRole("link", { name: "LiteLLM licence" })).toBeVisible();
  });

  test("Model page: Use this price saves the suggested price", async ({ page }) => {
    await signInAsBootstrapAdmin(page);
    await page.goto("/models/ui-gpt");
    await page.getByRole("button", { name: "Edit price" }).click();
    await expect(page.getByText(/Suggested: \$0\.15 \/ \$0\.6 per million \(LiteLLM list of 2026-10-02, built in\)/)).toBeVisible();
    await page.getByRole("button", { name: "Use this price" }).click();
    await expect(page.getByTestId("section-price").getByText("$0.15 / $0.6 per million")).toBeVisible();
  });
});

test.describe("add model", () => {
  // The later tests use the model the first one adds: a failure skips them instead of running them on a missing model.
  test.describe.configure({ mode: "serial" });
  const name = `ui-add-${Date.now().toString(36)}`;
  const kubectl = (args: string[]) => kubectlOn(["-n", "ambit-system", ...args]);
  test.afterAll(() => {
    kubectl(["delete", "models.ambitproject.dev", name, "--ignore-not-found"]);
    kubectl(["delete", "secret", `ambit-llm-${name}`, "--ignore-not-found"]);
  });

  test("an admin adds a model with a typed key; the caveat shows and the model is listed", async ({ page }) => {
    await signInAsBootstrapAdmin(page);
    await page.goto("/models");
    await page.getByRole("button", { name: "Add model" }).click();
    const form = page.getByRole("form", { name: "Add model" });
    await form.getByLabel("Name", { exact: true }).fill(name);
    await form.getByLabel("Model ID").fill("gpt-4o-mini");
    await expect(form.getByLabel("API key")).toHaveAttribute("type", "password");
    await expect(form.getByTestId("key-caveat")).toContainText(`Anyone who can read Secrets in this namespace can read the key.`);
    await expect(form.getByTestId("key-caveat")).toContainText(`ambit-llm-${name}`);
    await form.getByLabel("API key").fill("sk-e2e-not-a-real-key");
    await form.getByRole("button", { name: "Create model" }).click();
    await expect(page.getByTestId(`model-${name}`)).toBeVisible();
    await expect(page.getByTestId(`model-${name}`)).toContainText("gpt-4o-mini");
    await expect(page.locator("body")).not.toContainText("sk-e2e-not-a-real-key");
  });

  // The test reads the Secret's metadata only (uid, annotations), never its data.
  test("an admin changes the key: the same Secret is updated in place and no key is shown", async ({ page }) => {
    const meta = (path: string) => kubectl(["get", "secret", `ambit-llm-${name}`, "-o", `jsonpath={${path}}`]).toString();
    const uid = meta(".metadata.uid");
    await signInAsBootstrapAdmin(page);
    await page.goto(`/models/${name}`);
    await page.getByRole("button", { name: "Change key" }).click();
    const form = page.getByRole("form", { name: `Key of ${name}` });
    await expect(form.getByLabel("New API key")).toHaveAttribute("type", "password");
    await form.getByLabel("New API key").fill("sk-e2e-new-not-a-real-key");
    await form.getByRole("button", { name: "Save key" }).click();
    await expect(page.getByTestId("model-notice")).toContainText(`Key of ${name} changed`);
    expect(meta(".metadata.uid")).toBe(uid);
    expect(meta(".metadata.annotations.ambitproject\\.dev/key-changed-by")).not.toBe("");
    await expect(page.locator("body")).not.toContainText("sk-e2e-new-not-a-real-key");
    await expect(page.locator("body")).not.toContainText("sk-e2e-not-a-real-key");
  });

  test("delete is refused while an access rule names the model, then removes the Model and its Secret", async ({ page }) => {
    const rule = `${name}-rule`;
    kubectlOn(["-n", "ambit-system", "apply", "-f", "-"], { input: `apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata: { name: ${rule} }
spec: { groups: [eng], models: [${name}] }
` });
    try {
      await signInAsBootstrapAdmin(page);
      await page.goto(`/models/${name}`);
      await page.getByRole("button", { name: "Delete", exact: true }).click();
      const confirm = page.getByRole("group", { name: `Delete ${name}` });
      await expect(confirm).toContainText(`The key Secret ambit-llm-${name} is deleted too.`);
      await confirm.getByRole("button", { name: "Delete model" }).click();
      await expect(confirm.getByRole("alert")).toContainText(`the access rules ${rule} name this model`);
    } finally {
      kubectl(["delete", "accessrules.ambitproject.dev", rule, "--ignore-not-found"]);
    }
    await page.reload();
    await page.getByRole("button", { name: "Delete", exact: true }).click();
    await page.getByRole("group", { name: `Delete ${name}` }).getByRole("button", { name: "Delete model" }).click();
    await expect(page.getByTestId("model-notice")).toContainText(`Model ${name} deleted. Its Secret ambit-llm-${name} was removed.`);
    await expect(page.getByTestId("deleted-banner")).toBeVisible(); // the page says the model is gone and turns its actions off
    await page.goto("/models");
    await expect(page.getByTestId(`model-${name}`)).toHaveCount(0);
    expect(kubectl(["get", "secret", "-o", "name"]).toString()).not.toContain(`secret/ambit-llm-${name}\n`);
  });
});

const presetsE2E = !!process.env.AMBIT_PRESETS_E2E;

// Step 5 removes its objects when it ends; these tests set up the whoami server and the saas app themselves.
test.beforeAll(() => {
  if (!presetsE2E) return;
  const ns = process.env.AMBIT_NS ?? "ambit-system";
  const secret = kubectlOn(["-n", `${ns}-grants`, "create", "secret", "generic", "ambit-conn-saas", "--from-literal=clientSecret=saas-test-client-secret", "--dry-run=client", "-o", "yaml"], { encoding: "utf8" });
  kubectlOn(["apply", "-f", "-"], { input: secret });
  kubectlOn(["-n", ns, "apply", "-f", "../test/connections/objects.yaml"]);
  kubectlOn(["-n", ns, "rollout", "status", "deploy/whoami", "--timeout=120s"]);
});

test("admin adds an app from a preset, reads its tools with their own account, and grants one tool", async ({ page }) => {
  test.skip(!presetsE2E, "needs console.testPresets=true and step 5 objects");
  const name = `whoami-${Date.now().toString(36)}`;
  try {
  await signInAsBootstrapAdmin(page);
  await goTo(page, "Apps");
  await page.getByRole("button", { name: "Add an app" }).click();
  await expect(page.getByRole("link", { name: /Who am I \(test preset\)/ })).toBeVisible();
  await snap(page, "1-apps-preset-grid");
  await page.getByPlaceholder(/Search/).fill("who am i");
  await page.getByRole("link", { name: /Who am I \(test preset\)/ }).click();
  await expect(page.getByText("/connections/callback").first()).toBeVisible();
  await page.getByLabel("Name users see").fill(name); // the object name is made from it: the same text
  await expect(page.getByTestId("saved-as-name")).toHaveText(name);
  await page.getByLabel("Client ID").fill("ambit-connect");
  await page.getByLabel("Client secret").fill("saas-test-client-secret");
  await snap(page, "2-add-from-preset");
  await page.getByRole("button", { name: /^Add Who am I/ }).click();
  await expect(page.getByText("Nobody can use its tools yet")).toBeVisible();
  // Connect with the admin's own SaaS account (Keycloak realm saas), then agree to read tools with it.
  await page.getByRole("link", { name: "Connect your account" }).click();
  await page.getByLabel("Username or email").fill("user01");
  await page.getByLabel("Password", { exact: true }).fill("user01-saas-pass");
  await page.getByRole("button", { name: "Sign In" }).click();
  await page.goto(`/settings/apps/add/whoami-test?app=${name}&step=tools`);
  await page.getByRole("button", { name: "Use my account to read tools" }).click();
  const rows = page.getByRole("checkbox");
  await expect(rows).toHaveCount(2, { timeout: 40_000 }); // the whoami server has two tools: whoami and whoami_admin
  for (const box of await rows.all()) await expect(box).not.toBeChecked(); // nothing granted by default
  await page.getByRole("checkbox", { name: "whoami", exact: true }).check();
  await page.getByLabel("Groups").fill("eng");
  await snap(page, "3-pick-tools");
  await page.getByRole("button", { name: "Create access rule" }).click();
  await expect(page.getByText(/Groups: eng/)).toBeVisible();
  await goTo(page, /MCP servers/);
  await page.goto(`/servers/${name}`); // the tools and who read them are on the server page (issue 479)
  await expect(page.getByTestId(`reader-${name}`)).toContainText("Tools read with");
  await snap(page, "4-servers-reader");
  } finally {
    // Remove what this test created, also when it fails.
    const ns = process.env.AMBIT_NS ?? "ambit-system";
    for (const kind of ["accessrules", "servers", "connections"]) {
      const obj = kind === "accessrules" ? `${name}-users` : name;
      try { kubectlOn(["-n", ns, "delete", `${kind}.ambitproject.dev`, obj, "--ignore-not-found"]); } catch { /* best effort */ }
    }
    try {
      const secrets = kubectlOn(["-n", `${ns}-grants`, "get", "secret", "-o", "name"], { encoding: "utf8" }).split("\n")
        .filter((n) => n === `secret/ambit-conn-${name}` || n.startsWith(`secret/grant-${name}-`));
      if (secrets.length) kubectlOn(["-n", `${ns}-grants`, "delete", ...secrets, "--ignore-not-found"]);
    } catch { /* best effort */ }
  }
});

test("an unfinished addition can be removed", async ({ page }) => {
  test.skip(!presetsE2E, "needs console.testPresets=true");
  await signInAsBootstrapAdmin(page);
  // The console refuses a taken name before it creates the Secret, so make the state a crashed request leaves: a Secret with no Connection or Server.
  const ns = process.env.AMBIT_NS ?? "ambit-system";
  const input = JSON.stringify({ operation: "e2eunfinished1", preset: "whoami-test", version: 1, name: "e2eunfin", displayName: "Unfinished", clientID: "x", clientSecret: "", values: {} });
  const kubectl = (...a: string[]) => kubectlOn(["-n", `${ns}-grants`, ...a]);
  kubectl("delete", "secret", "ambit-conn-e2eunfin", "--ignore-not-found");
  kubectl("create", "secret", "generic", "ambit-conn-e2eunfin", "--from-literal=clientSecret=y");
  kubectl("label", "secret", "ambit-conn-e2eunfin", "ambitproject.dev/app-secret=e2eunfin");
  kubectl("annotate", "secret", "ambit-conn-e2eunfin", "ambitproject.dev/operation=e2eunfinished1", `ambitproject.dev/preset-input=${input}`);
  // Direct mode lists a Secret only after 10 seconds, so a request still in progress is not shown as unfinished.
  const row = page.getByTestId("unfinished-e2eunfinished1");
  await expect(async () => {
    await page.goto("/settings/apps");
    await expect(row).toBeVisible({ timeout: 1000 });
  }).toPass({ timeout: 30_000 });
  await row.getByRole("button", { name: "Remove" }).click();
  await row.getByRole("button", { name: "Remove addition" }).click();
  await expect(row).toHaveCount(0);
});
