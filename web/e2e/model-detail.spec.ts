import { expect, test } from "@playwright/test";
import { glm, type Setup, setup, snap, panel, row, signInIfLive } from "./detail-mock";

// The model page (issue 479): list, panel, page, test snippet, price, budgets, key. The kit's contract is in detail-kit.spec.ts.
test.use({ viewport: { width: 1280, height: 800 }, colorScheme: "light" });
test.beforeEach(async ({ page }) => { await signInIfLive(page); });

test.describe("model page", () => {
  test("a Degraded model shows its reason on the list, in the panel and on the page", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await expect(row(page, "free-model")).toContainText("The provider rejected the key (401)");
    await row(page, "free-model").locator("td").nth(1).click();
    await expect(panel(page).getByTestId("problems")).toContainText("Degraded: The provider rejected the key (401)");
    await page.goto("/models/free-model");
    await expect(page.getByTestId("problems")).toContainText("Degraded: The provider rejected the key (401)");
  });

  test("a model whose base URL contains a user name or password says what to change", async ({ page }) => {
    await setup(page, { models: [{ ...glm, baseURL: "https://***@vllm.example/v1" }] });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByTestId("problems")).toContainText("A base URL contains a user name or password");
    await expect(page.getByTestId("problems")).toContainText("Change spec.baseURL");
  });

  test("credentials in an additional endpoint's base URL get the same notice", async ({ page }) => {
    await setup(page, { models: [{ ...glm, baseURL: "http://vllm.example/v1", additionalBaseURLs: ["https://***@vllm2.example/v1"] }] });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByTestId("problems")).toContainText("A base URL contains a user name or password");
    await expect(page.getByTestId("problems")).toContainText("spec.additionalEndpoints[].baseURL");
    await expect(page.getByTestId("model-additional-base-urls")).toContainText("https://***@vllm2.example/v1");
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

  test("Send test call: keyboard use, the answer is announced, a refusal says so, no key reaches the browser, and with the button off the page says why", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen, testCalls: true, testModels: true });
    await page.goto("/models/z-ai-glm-5-3");
    const result = page.getByTestId("test-result");
    await expect(result).toHaveAttribute("role", "status");
    await page.getByRole("button", { name: "Send test call" }).focus();
    await page.keyboard.press("Enter");
    await expect(result).toContainText("Answered. glm answered in 0.8 s: ok.");
    expect(seen.filter((x) => x.method === "POST").map((x) => x.path)).toEqual(["/api/test/model/z-ai-glm-5-3/call"]);
    const held = await page.evaluate(async () => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, document.cookie, location.href, await indexedDB.databases?.()]));
    expect(held).not.toMatch(/ambit_[0-9A-Za-z]{10,}/);
    await setup(page, { testCalls: true, testModels: true, testAnswer: { status: 200, body: { kind: "model", outcome: "refused", text: "No access rule lets you use GLM.", ms: 5, keyId: "k4" } } });
    await page.goto("/models/z-ai-glm-5-3");
    await page.getByRole("button", { name: "Send test call" }).click();
    await expect(result).toContainText("Refused. No access rule lets you use GLM.");
    await setup(page, { testCalls: true, testModels: false });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByRole("button", { name: "Send test call" })).toHaveCount(0);
    await expect(page.getByTestId("test-buttons")).toContainText("The test button is off on this installation");
  });

  test("the list's Test link opens the page at its test section", async ({ page }) => {
    await setup(page);
    await page.goto("/models");
    await page.getByRole("link", { name: "Test z-ai-glm-5-3" }).click();
    await expect(page).toHaveURL(/\/models\/z-ai-glm-5-3#test$/);
  });

  test("an admin sets the two cache prices: they are sent with the price (#523, #1193)", async ({ page }) => {
    const seen: NonNullable<Setup["seen"]> = [];
    await setup(page, { seen });
    await page.goto("/models/z-ai-glm-5-3");
    await page.getByRole("button", { name: "Edit price" }).click();
    const form = page.getByRole("form", { name: "Price of z-ai-glm-5-3" });
    await form.getByLabel("Input $ per million").fill("3");
    await form.getByLabel("Output $ per million").fill("15");
    await form.getByLabel("Cached input price $ per million (optional)").fill("0.30");
    await form.getByLabel("Cache write price $ per million (optional)").fill("3.75");
    await expect(form.getByText("Leave a cache price empty to count those tokens at the input price.")).toBeVisible();
    await form.getByRole("button", { name: "Save price" }).click();
    await expect.poll(() => seen.find((s) => s.method === "PUT" && s.path === "/api/models/z-ai-glm-5-3/price")?.body).toEqual({ inputPerMillionTokens: "3", outputPerMillionTokens: "15", cachedInputPerMillionTokens: "0.30", cacheWriteInputPerMillionTokens: "3.75" });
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
    expect(seen.find((s) => s.method === "PUT" && s.path === "/api/models/z-ai-glm-5-3/price")?.body).toEqual({ inputPerMillionTokens: "1.00", outputPerMillionTokens: "4.00", cachedInputPerMillionTokens: "", cacheWriteInputPerMillionTokens: "" });
    // sections in the order of the kit: header, facts, who, price, test, danger
    const ids = await page.locator("main section[id]").evaluateAll((els) => els.map((e) => e.id));
    expect(ids).toEqual(["who", "price", "budgets", "test", "recent", "danger"]);
    await page.getByRole("button", { name: "Delete", exact: true }).click();
    await expect(page.getByRole("group", { name: "Delete z-ai-glm-5-3" })).toContainText("Delete model z-ai-glm-5-3?");
  });

  test("budgets that apply are the budgets of the groups that can use the model", async ({ page }) => {
    await setup(page);
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByTestId("section-price")).toContainText("$0.6 / $2.2 per million");
    const budgets = page.getByTestId("section-budgets");
    await expect(budgets.getByRole("link", { name: "eng" })).toBeVisible();
    await expect(budgets).toContainText("200 requests a day for the group");
    await expect(budgets.getByRole("link", { name: "ml" })).toHaveCount(0);
  });

  test("a viewer sees the page without admin actions, and budgets say who may see them", async ({ page }) => {
    await setup(page, { role: "viewer" });
    await page.goto("/models/z-ai-glm-5-3");
    await expect(page.getByRole("heading", { level: 1, name: "GLM 5.3" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Edit price" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Change key" })).toHaveCount(0);
    await expect(page.getByTestId("section-danger")).toHaveCount(0);
    // the budgets query is switched off for a viewer: the section says so at once, it does not stay on grey lines
    await expect(page.getByTestId("section-budgets")).toContainText("Only admins can see budgets.");
    await expect(page.getByTestId("section-budgets").getByRole("status")).toHaveCount(0);
    await expect(page.getByText("Secret ambit-llm-z-ai-glm-5-3")).toHaveCount(0); // the key source is for admins
  });


  test("an empty Who can use it says the model is closed, and offers a new rule", async ({ page }) => {
    await setup(page);
    await page.goto("/models?model=free-model");
    const who = panel(page).getByTestId("section-who");
    await expect(who).toContainText("No access rule names this model. It is closed to everyone until an access rule names it.");
    await expect(who.getByRole("link", { name: "New rule with this model" })).toHaveAttribute("href", "/access-rules/new?model=free-model");
  });
});
