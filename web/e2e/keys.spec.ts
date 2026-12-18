import { expect, test, type Page } from "@playwright/test";
import { goTo } from "./nav";

const password = process.env.AMBIT_ADMIN_PASSWORD ?? "";

async function signInAsAdmin(page: Page) {
  test.skip(!password, "AMBIT_ADMIN_PASSWORD not set");
  await page.goto("/");
  await expect(page).toHaveURL(/\/login$/);
  await page.getByRole("link", { name: "Sign in with bootstrap admin" }).click();
  await page.getByLabel("Email Address").fill("admin@ambit.local");
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Login" }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText("Signed in as admin (bootstrap)");
  // The hourly creation count is in the console's memory; start each test from zero.
  expect((await page.request.post("/api/test/keys/reset-limits", { data: {} })).status()).toBe(204);
}

type KeyRow = { id: string; name: string };
const listKeys = async (page: Page): Promise<KeyRow[]> => (await (await page.request.get("/api/keys")).json()).keys;
const revokeAll = async (page: Page) => { for (const k of (await listKeys(page)).filter((k) => k.name.startsWith("e2e"))) await page.request.delete(`/api/keys/${k.id}`); };
const createViaAPI = (page: Page, name: string) =>
  page.request.post("/api/keys", { data: { name, scope: "llm", days: 30 } });

test("create a key, see it once, revoke it", async ({ page }) => {
  await signInAsAdmin(page);
  try {
    await goTo(page, "My keys");
    await page.getByRole("button", { name: "Create key" }).click();
    await page.getByLabel("Name").fill("e2e laptop");
    await page.getByLabel("Scope").selectOption("both");
    await page.getByLabel("End date").selectOption("30");
    await page.getByRole("button", { name: "Create", exact: true }).click();
    const key = await page.getByTestId("new-key").textContent();
    expect(key).toMatch(/^ambit_[0-9A-Za-z]{43}$/);
    await expect(page.getByText("This is the only time the key is shown")).toBeVisible();
    await expect(page.getByTestId("snippet-claudeCode-0")).toContainText(key!);
    await expect(page.getByTestId("cli-command-claudeCode")).toContainText("ambit connect claude-code --url ");
    await page.getByRole("tab", { name: "SDK" }).click();
    await expect(page.getByTestId("cli-sdk")).toHaveCount(0); // the CLI does not support the SDK tab
    await page.getByRole("button", { name: "Done" }).click();
    await expect(page.getByTestId("new-key")).toHaveCount(0);
    const row = page.getByRole("row", { name: /e2e laptop/ });
    await expect(row).toContainText(key!.slice(0, 10));
    await expect(row).not.toContainText(key!.slice(10));
    await row.getByRole("link", { name: "e2e laptop" }).click(); // the key's page: Revoke is in its danger zone
    await page.getByRole("button", { name: "Revoke", exact: true }).click();
    await page.getByRole("button", { name: "Revoke key" }).click(); // in-page confirmation, no window.confirm
    await expect(page).toHaveURL(/\/keys$/);
    await expect(row).toHaveCount(0);
  } finally {
    await revokeAll(page);
  }
});

test("admins see every key and the settings read-only", async ({ page }) => {
  await signInAsAdmin(page);
  await goTo(page, "All keys");
  await expect(page).toHaveURL(/\/settings\/keys$/);
  // The History table can also hold a settings-changed row whose detail repeats "Inactivity limit": read the settings panel.
  await expect(page.getByTestId("settings-personal-keys").getByText("Inactivity limit", { exact: true })).toBeVisible();
  await expect(page.getByRole("spinbutton")).toHaveCount(0); // settings are not editable
});

test("a key that stops within 7 days shows a banner", async ({ page }) => {
  await signInAsAdmin(page);
  try {
    const made = await createViaAPI(page, "e2e banner");
    expect(made.status()).toBe(201);
    const id = (await made.json()).view.id;
    const until = new Date(Date.now() + 3 * 864e5).toISOString().replace(/\.\d+Z$/, "Z");
    const r = await page.request.post(`/api/test/keys/${id}/expire`, { data: { until } });
    expect(r.status()).toBe(204);
    await page.goto("/");
    await expect(page.getByTestId("key-banner")).toContainText("e2e banner");
    await expect(page.getByTestId("key-banner")).toContainText("stops on");
    await expect(page.getByTestId("key-banner")).toContainText("Sign in again"); // until is before the end date: inactivity
    await page.goto("/keys");
    await expect(page.getByRole("row", { name: /e2e banner/ }).getByRole("cell", { name: "Stops soon", exact: true })).toBeVisible();
  } finally {
    await revokeAll(page);
  }
});

test("the hourly limit shows its message", async ({ page }) => {
  await signInAsAdmin(page);
  try {
    // Create keys through the API until the hourly allowance of 10 is used; earlier keys this hour count too,
    // so stop at the first 429 (at most 10 tries).
    for (let i = 0; i < 10; i++) {
      const r = await createViaAPI(page, `e2e fill ${i}`);
      if (r.status() === 429) break;
      expect(r.status()).toBe(201);
    }
    await goTo(page, "My keys");
    await page.getByRole("button", { name: "Create key" }).click();
    await page.getByLabel("Name").fill("e2e eleventh");
    await page.getByRole("button", { name: "Create", exact: true }).click();
    await expect(page.getByRole("alert")).toContainText(/at most 10 keys per hour/i);
  } finally {
    await revokeAll(page);
  }
});

// Every /api answer the page receives, as text: a key is shown once, so no later answer may hold it.
function recordAnswers(page: Page) {
  const bodies: Promise<string>[] = [];
  page.on("response", (r) => { if (new URL(r.url()).pathname.startsWith("/api/")) bodies.push(r.text().catch(() => "")); });
  return async () => Promise.all(bodies);
}

test("a key's page shows the setup again, never the key", async ({ page }) => {
  await signInAsAdmin(page);
  try {
    const made = await createViaAPI(page, "e2e detail");
    expect(made.status()).toBe(201);
    const { key, view } = await made.json();
    const answers = recordAnswers(page);
    const list = await (await page.request.get("/api/keys")).json();
    expect(list.urls.llm).toMatch(/^https?:\/\//); // the addresses for the steps, without a key
    expect(JSON.stringify(list)).not.toContain(key);
    await page.goto("/keys");
    await page.getByRole("link", { name: "e2e detail" }).click();
    await expect(page).toHaveURL(new RegExp(`/keys/${view.id}$`));
    const detail = page.locator("main");
    await expect(page.getByRole("heading", { name: "e2e detail" })).toBeVisible();
    await expect(page.getByTestId("key-starts-with")).toHaveText(key.slice(0, 10));
    await expect(page.getByTestId("key-owner")).toHaveText("admin@ambit.local");
    await expect(page.getByTestId("key-created")).toHaveText(view.created.slice(0, 10));
    await expect(page.getByTestId("key-set-command")).toHaveText(`ambit key set --url ${list.urls.llm}`);
    await expect(page.getByTestId("snippet-claudeCode-0")).toContainText('"ANTHROPIC_AUTH_TOKEN": "ambit_..."');
    await expect(page.getByTestId("cli-command-claudeCode")).toContainText("ambit connect claude-code --url ");
    await page.getByRole("tab", { name: "opencode" }).click();
    await expect(page.getByTestId("snippet-opencode-0")).toContainText("'ambit_...' > ~/.config/ambit/opencode-key");
    await expect(detail).not.toContainText(key);
    // the page opens from its address too
    await page.reload();
    await expect(page.getByTestId("key-starts-with")).toHaveText(key.slice(0, 10));
    // an old ?key= link goes to the page
    await page.goto(`/keys?key=${view.id}`);
    await expect(page).toHaveURL(new RegExp(`/keys/${view.id}$`));
    for (const body of await answers()) expect(body).not.toContain(key);
  } finally {
    await revokeAll(page);
  }
});

test("the opencode tab shows opencode 2 first and keeps opencode 1", async ({ page }) => {
  await signInAsAdmin(page);
  try {
    await page.goto("/keys");
    await page.getByRole("button", { name: "Create key" }).click();
    await page.getByLabel("Name").fill("e2e opencode");
    await page.getByRole("button", { name: "Create", exact: true }).click();
    const key = await page.getByTestId("new-key").textContent();
    await page.getByRole("tab", { name: "opencode" }).click();
    await expect(page.getByRole("button", { name: "opencode 2" })).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByTestId("snippet-opencode-0")).toContainText(`chmod 600 ~/.config/ambit/opencode-key && printf '%s' '${key}' > ~/.config/ambit/opencode-key`);
    await expect(page.getByTestId("snippet-opencode-1")).toContainText('"providers"');
    await expect(page.getByTestId("snippet-opencode-1")).toContainText('"apiKey": "{file:~/.config/ambit/opencode-key}"');
    await expect(page.getByTestId("snippet-opencode-2")).toHaveText("opencode service restart");
    await expect(page.getByRole("tabpanel")).toContainText("authorization failed");
    await page.getByRole("button", { name: "PowerShell" }).click();
    await expect(page.getByTestId("snippet-opencode-0")).toContainText("icacls");
    await page.getByRole("button", { name: "opencode 1" }).click();
    await expect(page.getByTestId("snippet-opencode-0")).toContainText('"apiKey": "{env:AMBIT_API_KEY}"');
    await expect(page.getByTestId("snippet-opencode-1")).toContainText(`$env:AMBIT_API_KEY = "${key}"`);
    await page.getByRole("tab", { name: "MCP" }).click();
    await expect(page.getByRole("tabpanel")).toContainText('"Authorization": "Bearer {file:~/.config/ambit/opencode-key}"');
    await page.getByRole("button", { name: "Done" }).click();
  } finally {
    await revokeAll(page);
  }
});

test("Hermes Agent, Kilo Code and pi tabs, on the new key and on the key's page", async ({ page }) => {
  await signInAsAdmin(page);
  try {
    const answers = recordAnswers(page);
    await page.goto("/keys");
    await page.getByRole("button", { name: "Create key" }).click();
    await page.getByLabel("Name").fill("e2e new tools");
    await page.getByLabel("Scope").selectOption("both");
    await page.getByRole("button", { name: "Create", exact: true }).click();
    const key = (await page.getByTestId("new-key").textContent())!;
    const panel = page.getByRole("tabpanel");
    // Hermes and pi run ambit key print: no block on their tabs holds the key
    await page.getByRole("tab", { name: "Hermes Agent", exact: true }).click();
    await expect(page.getByTestId("cli-command-hermes")).toContainText("ambit connect hermes --url ");
    await expect(page.getByTestId("cli-command-hermes")).toContainText(" --mcp-url ");
    await expect(page.getByTestId("snippet-hermes-1")).toContainText("key_cmd: ambit key print --url ");
    await expect(panel).not.toContainText(key);
    await page.getByRole("tab", { name: "pi", exact: true }).click();
    await expect(page.getByTestId("snippet-pi-1")).toContainText('"apiKey": "!ambit key print --url ');
    await expect(page.getByTestId("snippet-pi-2")).toContainText('"defaultProvider": "ambit"');
    await expect(panel).not.toContainText(key);
    // Kilo Code reads a user-only key file
    await page.getByRole("tab", { name: "Kilo Code", exact: true }).click();
    await expect(page.getByTestId("snippet-kilocode-0")).toContainText(`chmod 600 ~/.config/ambit/kilo-key && printf '%s' '${key}' > ~/.config/ambit/kilo-key`);
    await expect(page.getByTestId("snippet-kilocode-1")).toContainText('"apiKey": "{file:~/.config/ambit/kilo-key}"');
    await page.getByRole("tab", { name: "MCP", exact: true }).click();
    await expect(panel).toContainText("hermes-mcp-headers.txt");
    await expect(panel).toContainText('"Authorization": "Bearer {file:~/.config/ambit/kilo-key}"');
    await expect(panel).toContainText('"provider": "ambit"');
    const id = (await listKeys(page)).find((k) => k.name === "e2e new tools")!.id;
    await page.getByRole("button", { name: "Done" }).click();
    // the key's page: the same tabs, with the placeholder
    await page.goto(`/keys/${id}`);
    const detail = page.locator("main");
    await page.getByRole("tab", { name: "Kilo Code", exact: true }).click();
    await expect(page.getByTestId("snippet-kilocode-0")).toContainText("'ambit_...' > ~/.config/ambit/kilo-key");
    await page.getByRole("tab", { name: "Hermes Agent", exact: true }).click();
    await expect(page.getByTestId("snippet-hermes-1")).toContainText("provider: custom:ambit");
    await page.getByRole("tab", { name: "pi", exact: true }).click();
    await expect(page.getByTestId("snippet-pi-1")).toContainText("!ambit key print");
    await page.getByRole("tab", { name: "MCP", exact: true }).click();
    await expect(panel).toContainText("printf 'Authorization: Bearer %s\\n' 'ambit_...'");
    await expect(detail).not.toContainText(key);
    // the key is in the answer that created it, and in no other answer
    expect((await answers()).filter((body) => body.includes(key)).length).toBe(1);
  } finally {
    await revokeAll(page);
  }
});
