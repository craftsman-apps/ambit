import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { signInIfLive } from "./detail-mock";
import { APPLIED, capturedWorld, mockCapture, NOT_APPLIED, NOT_APPLIED_WHY, type CaptureMock, type CaptureSeen, win } from "./capture-mock";
import { b64, mockSessions } from "./sessions-mock";
import { FORM_SENTENCES, formSentenceList } from "../src/lib/capture";

// Content capture (0.8.0, P6b): the Settings page (list, start form, Stop now), the window page, and the content panel and download in the
// session replay. Every /api call is answered by sessions-mock.ts and capture-mock.ts. Run one file against the local Vite server that Playwright
// starts: `npx playwright test e2e/capture.spec.ts` (never against a console: see e2e/README.md).
test.beforeEach(async ({ page }) => { await signInIfLive(page); });
test.use({ colorScheme: "light" });

const PHONE = { width: 390, height: 844 };
const TOOLS = `/sessions/agent-run/${b64("release-bot")}/2026-12-07T09:14:05.007123456Z`;

async function open(page: Page, path: string, c: CaptureMock = {}, me?: object, size = { width: 1280, height: 1100 }): Promise<CaptureSeen> {
  await page.setViewportSize(size);
  await mockSessions(page, { steps: capturedWorld(), ...(me ? { me } : {}) });
  const seen = await mockCapture(page, c);
  await page.goto(path);
  return seen;
}
const xss = (page: Page) => page.evaluate(() => (window as unknown as { __xss?: number }).__xss);
const noSideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);

// ---- Admin only ----

test("an approver and a viewer see no capture page and the page asks nothing", async ({ page }) => {
  for (const role of ["approver", "viewer"]) {
    const seen = await open(page, "/settings/capture", {}, { email: "user11@example.com", name: "user11", role, groups: ["eng"], bootstrap: false });
    await expect(page.getByTestId("capture-forbidden")).toHaveText("Only admins can see content capture.");
    expect(seen.calls).toEqual([]);
    await expect(page.getByTestId("capture-start")).toHaveCount(0);
    await page.goto("/settings/capture/cw-4411");
    await expect(page.getByTestId("capture-forbidden")).toBeVisible();
    expect(seen.calls).toEqual([]);
  }
});

test("the menu has the page under Settings for an admin", async ({ page }) => {
  await open(page, "/settings/capture");
  await expect(page.getByRole("link", { name: "Content capture" }).first()).toBeVisible();
  await expect(page.getByTestId("capture-page")).toBeVisible();
});

// ---- The list ----

test("the list: states, scope, who started it, calls, bytes, views, downloads, and the deleted window", async ({ page }) => {
  await open(page, "/settings/capture");
  await expect(page.getByTestId("capture-status")).toContainText("1 window on");
  await expect(page.getByTestId("capture-count")).toHaveText("1 on, 1 not on");
  const active = page.getByTestId("capture-window").filter({ hasText: "cw-4411" });
  await expect(active).toHaveAttribute("data-state", "Active");
  await expect(active).toContainText("Agent release-bot");
  await expect(active).toContainText("sec.lead-1@corp.example");
  await expect(active).toContainText("Case 4411: data sent to an unknown MCP server");
  await expect(active.getByTestId("window-counts")).toContainText("412 calls");
  await expect(active.getByTestId("window-views")).toHaveText("3");
  await expect(active.getByTestId("window-downloads")).toHaveText("1");
  await expect(active.getByRole("button", { name: "Stop now, window cw-4411" })).toBeVisible();
  const gone = page.getByTestId("capture-window").filter({ hasText: "cw-4398" });
  await expect(gone).toHaveAttribute("data-state", "Deleted");
  await expect(gone.getByTestId("window-deleted")).toContainText("rows after deletion: 0");
  await expect(gone.getByTestId("window-deleted")).toContainText("2 copies were downloaded");
  await expect(gone.getByTestId("window-deleted")).toContainText("not covered by the deletion");
  await expect(gone.getByRole("button", { name: /Stop/ })).toHaveCount(0);
});

test("a window name opens the window page; a name that does not exist says so", async ({ page }) => {
  await open(page, "/settings/capture");
  await page.getByRole("link", { name: "cw-4411" }).click();
  await expect(page).toHaveURL(/\/settings\/capture\/cw-4411$/);
  await expect(page.getByRole("heading", { level: 1, name: "cw-4411" })).toBeVisible();
  await expect(page.getByTestId("window-reason")).toContainText("Case 4411");
  await expect(page.getByRole("button", { name: /Download the whole window/ })).toBeVisible();
  await page.goto("/settings/capture/cw-nothing");
  await expect(page.getByTestId("capture-window-missing")).toContainText("There is no capture window with this name");
});

test("the window page of a deleted window shows the key destruction and no stop button", async ({ page }) => {
  await open(page, "/settings/capture/cw-4398");
  await expect(page.getByTestId("window-deleted")).toContainText("Keys destroyed 2026-12-05");
  await expect(page.getByRole("button", { name: /Stop/ })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /Download the whole window/ })).toHaveCount(0);
});

test("a window of an erased person says so", async ({ page }) => {
  await open(page, "/settings/capture", { windows: [win({ name: "cw-4402", scope: { people: ["dev.042@corp.example"] }, scopeKind: "people", erased: [{ value: "dev.042@corp.example", at: "2026-12-01T09:00:00Z", by: "sec.lead-1@corp.example" }] })], erased: [{ value: "x", at: "2026-12-01T09:00:00Z", by: "sec.lead-1@corp.example" }] });
  await expect(page.getByTestId("window-erased")).toContainText("dev.042@corp.example was erased on 2026-12-01 by sec.lead-1@corp.example");
  await expect(page.getByTestId("capture-erased-count")).toContainText("1 person was erased");
});

test("capture off: the page says how to turn it on and has no start form", async ({ page }) => {
  await open(page, "/settings/capture", { enabled: false, windows: [] });
  await expect(page.getByTestId("capture-status")).toContainText("capture.enabled");
  await expect(page.getByTestId("capture-start")).toHaveCount(0);
});

// ---- Start ----

test("the form shows every sentence of P0 and the masking sentence", async ({ page }) => {
  await open(page, "/settings/capture");
  const form = page.getByTestId("capture-start");
  expect(formSentenceList(256)).toHaveLength(5);
  for (const s of formSentenceList(256)) await expect(form.getByTestId("capture-sentences")).toContainText(s);
  await expect(form.getByTestId("capture-masking")).toHaveText(FORM_SENTENCES.masking);
  await expect(form).toContainText(FORM_SENTENCES.alone);
  await expect(form.getByTestId("capture-sentences")).toContainText("person's agents");
  await expect(form.getByTestId("capture-sentences")).toContainText("256 KB");
  await expect(form.getByTestId("capture-sentences")).toContainText("2 MiB");
});

// The sentence about the size of an item is built from capture.maxItemBytes: the console says it as maxItemKB.
for (const kb of [1, 256, 8192]) {
  test(`the form says that an item over ${kb} KB is cut`, async ({ page }) => {
    await open(page, "/settings/capture", { maxItemKB: kb });
    const sentences = page.getByTestId("capture-start").getByTestId("capture-sentences");
    await expect(sentences).toContainText(`An item over ${kb} KB is cut, and the text says where.`);
    for (const other of [1, 256, 8192].filter((k) => k !== kb)) await expect(sentences).not.toContainText(`An item over ${other} KB is cut`);
  });
}

test("the form: a missing value, a reason that is too long and a past end show their reasons, and the button says what is still to do", async ({ page }) => {
  await open(page, "/settings/capture");
  const form = page.getByRole("form", { name: "Start a capture window" });
  await page.getByRole("button", { name: "Start capture" }).click();
  await expect(form.getByRole("alert").first()).toBeVisible();
  await expect(page.getByTestId("still-to-do")).toContainText("still to do");
  // A press moves the focus to the first mistake one frame later (form.tsx). Wait for it: a fill before it types into the wrong field.
  await expect(form.getByLabel(/^People/)).toBeFocused();
  await form.getByLabel(/^People/).fill("dev.042@corp.example");
  await form.getByLabel("End (UTC)").fill("2020-01-01 10:00");
  await form.getByLabel("Reason or case number").fill("x".repeat(201));
  await page.getByRole("button", { name: "Start capture" }).click();
  await expect(form).toContainText("The end is already past");
  await expect(form).toContainText("The reason is at most 200 characters. It has 201.");
  await expect(form.getByLabel("End (UTC)")).toBeFocused(); // the first mistake now
  await form.getByLabel(/^People/).fill(Array.from({ length: 21 }, (_, i) => `p${i}@corp.example`).join("\n"));
  await expect(page.getByTestId("values-count")).toHaveText("21 of 20");
  await expect(form).toContainText("At most 20 values. You gave 21.");
});

test("the reach figure follows the scope: one person, then a server", async ({ page }) => {
  const seen = await open(page, "/settings/capture");
  const form = page.getByRole("form", { name: "Start a capture window" });
  await form.getByLabel(/^People/).fill("Dev.042@corp.example");
  await expect(page.getByTestId("reach-figure")).toHaveText("1 person · 412 calls");
  expect(seen.reaches[seen.reaches.length - 1]).toEqual({ people: ["dev.042@corp.example"] });
  await page.getByTestId("kind-servers").click();
  await form.getByLabel(/^MCP servers/).fill("github");
  await expect(page.getByTestId("reach-figure")).toHaveText("37 people · 9,120 calls");
  expect(seen.reaches[seen.reaches.length - 1]).toEqual({ servers: ["github"] });
});

test("an erased person is named before the start and the form will not start", async ({ page }) => {
  const seen = await open(page, "/settings/capture", { erased: [{ value: "erin@corp.example", at: "2026-12-01T09:00:00Z", by: "sec.lead-1@corp.example" }] });
  const form = page.getByRole("form", { name: "Start a capture window" });
  await form.getByLabel(/^People/).fill("erin@corp.example");
  await form.getByLabel("Reason or case number").fill("Case 1");
  await expect(form).toContainText("erin@corp.example was erased from capture on 2026-12-01 by sec.lead-1@corp.example. Erased people are never captured again.");
  await page.getByRole("button", { name: "Start capture" }).click();
  expect(seen.started).toEqual([]);
});

test("a start with a fresh sign-in sends the scope, end, keep time and reason, and the window shows at once", async ({ page }) => {
  const seen = await open(page, "/settings/capture");
  const form = page.getByRole("form", { name: "Start a capture window" });
  await form.getByLabel(/^People/).fill("dev.042@corp.example, ops.019@corp.example");
  const end = new Date(Date.now() + 3 * 3_600_000).toISOString().slice(0, 16).replace("T", " ");
  await form.getByLabel("End (UTC)").fill(end);
  await form.getByLabel("Reason or case number").fill("Case 4417: possible export of customer records");
  await page.getByRole("button", { name: "Start capture" }).click();
  await expect(page.getByTestId("capture-started")).toContainText("Window cw-new0000001 started");
  expect(seen.started).toHaveLength(1);
  expect(seen.started[0].scope).toEqual({ people: ["dev.042@corp.example", "ops.019@corp.example"] });
  expect(seen.started[0].retentionHours).toBe(168);
  expect(seen.started[0].reason).toBe("Case 4417: possible export of customer records");
  expect(seen.started[0].end).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:00Z$/);
  expect(seen.started[0]).not.toHaveProperty("name"); // the console makes the name
  await expect(page.getByTestId("capture-window").filter({ hasText: "cw-new0000001" })).toHaveAttribute("data-state", "Active");
});

test("a server refusal is shown in the form, in words", async ({ page }) => {
  await open(page, "/settings/capture", { startStatus: 400, startError: "A window holds at most 3 active windows." });
  const form = page.getByRole("form", { name: "Start a capture window" });
  await form.getByLabel(/^People/).fill("dev.042@corp.example");
  await form.getByLabel("Reason or case number").fill("Case 1");
  await page.getByRole("button", { name: "Start capture" }).click();
  await expect(page.getByTestId("form-error")).toContainText("A window holds at most 3 active windows.");
});

test("without a fresh sign-in the form sends the admin to sign in again and keeps what was typed", async ({ page }) => {
  const seen = await open(page, "/settings/capture", { fresh: false });
  await expect(page.getByTestId("capture-needs-fresh")).toContainText("you sign in again first");
  const form = page.getByRole("form", { name: "Start a capture window" });
  await form.getByLabel(/^People/).fill("dev.042@corp.example");
  await form.getByLabel("Reason or case number").fill("Case 4417");
  const signIn = page.waitForRequest((r) => new URL(r.url()).pathname === "/auth/login");
  await page.getByRole("button", { name: "Sign in again and start" }).click();
  const req = new URL((await signIn).url());
  expect(req.searchParams.get("stepup")).toBe("1");
  expect(req.searchParams.get("return")).toBe("/settings/capture");
  expect(seen.started).toEqual([]); // nothing was sent: the start waits for the sign-in
  // the way back: the form is as it was, and the admin presses Start
  await page.goto("/settings/capture");
  await expect(page.getByTestId("capture-draft-back")).toBeVisible();
  await expect(form.getByLabel(/^People/)).toHaveValue("dev.042@corp.example");
  await expect(form.getByLabel("Reason or case number")).toHaveValue("Case 4417");
});

test("the bootstrap admin types the password again: a wrong one is refused, the right one starts the window", async ({ page }) => {
  const seen = await open(page, "/settings/capture", { fresh: false, bootstrap: true });
  const form = page.getByRole("form", { name: "Start a capture window" });
  await form.getByLabel(/^People/).fill("dev.042@corp.example");
  await form.getByLabel("Reason or case number").fill("Case 4417");
  await page.getByRole("button", { name: "Type the password and start" }).click();
  const box = page.getByTestId("password-step");
  await expect(box).toBeVisible();
  await expect(box.getByLabel("Type the password of this account again")).toBeFocused();
  await box.getByLabel("Type the password of this account again").fill("wrong-password");
  await box.getByRole("button", { name: "Check password" }).click();
  await expect(box.getByRole("alert")).toHaveText("The password is not right.");
  await expect(box.getByLabel("Type the password of this account again")).toHaveValue(""); // not kept
  await box.getByLabel("Type the password of this account again").fill("right-password");
  await box.getByRole("button", { name: "Check password" }).click();
  await expect(page.getByTestId("capture-started")).toBeVisible();
  expect(seen.passwords).toBe(2);
  expect(seen.started).toHaveLength(1);
  expect(JSON.stringify(seen.started)).not.toContain("password");
});

// ---- Stop now ----

test("Stop now asks first; Escape and Keep it running leave the window on and give the focus back", async ({ page }) => {
  const seen = await open(page, "/settings/capture");
  const stop = page.getByRole("button", { name: "Stop now, window cw-4411" });
  await stop.click();
  const ask = page.getByTestId("stop-confirm");
  await expect(ask).toContainText("Stop window cw-4411 now?");
  await expect(ask.getByRole("button", { name: "Keep it running" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(ask).toHaveCount(0);
  await expect(stop).toBeFocused();
  expect(seen.stopped).toEqual([]);
  await stop.click();
  await page.getByRole("button", { name: "Keep it running" }).click();
  await expect(ask).toHaveCount(0);
  expect(seen.stopped).toEqual([]);
});

test("Stop now stops the window after the confirm", async ({ page }) => {
  const seen = await open(page, "/settings/capture");
  await page.getByRole("button", { name: "Stop now, window cw-4411" }).click();
  await page.getByTestId("stop-yes").click();
  await expect(page.getByTestId("capture-window").filter({ hasText: "cw-4411" })).toHaveAttribute("data-state", "Stopped");
  expect(seen.stopped).toEqual(["cw-4411"]);
  await expect(page.getByTestId("capture-status")).toContainText("No window is on");
});

test("a stop that fails says so and the window stays on the page", async ({ page }) => {
  await open(page, "/settings/capture", { stopFails: true });
  await page.getByRole("button", { name: "Stop now, window cw-4411" }).click();
  await page.getByTestId("stop-yes").click();
  await expect(page.getByTestId("stop-confirm").getByRole("alert")).toContainText("could not be stopped");
  await expect(page.getByTestId("capture-window").filter({ hasText: "cw-4411" })).toHaveAttribute("data-state", "Active");
});

// ---- The replay: lock, content, download ----

test("the replay shows the lock on the captured steps, the notice of the window, and nothing of the content before it is asked for", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`);
  await expect(page.getByTestId("capture-notice-window")).toContainText("Content captured in window cw-4411");
  await expect(page.getByTestId("capture-notice-window")).toContainText("Scope: Agent release-bot. Started by sec.lead-1@corp.example");
  await expect(page.getByTestId("capture-notice-window")).toContainText("Deleted on 2026-12-16");
  await expect(page.getByTestId("step").filter({ hasText: "Content captured" })).toHaveCount(3);
  await expect(page.getByTestId("content-open")).toHaveCount(3);
  await expect(page.getByTestId("content")).toHaveCount(0);
});

test("the content is plain text: a script, an image tag, a formula and a Markdown link show as characters and nothing runs; masks are marked", async ({ page }) => {
  const seen = await open(page, `${TOOLS}?all=0`);
  await page.getByTestId("content-open").first().click();
  const ask = page.getByTestId("content-ask");
  await expect(ask.getByLabel(/^Case reference/)).toHaveValue("Case 4411: data sent to an unknown MCP server"); // proposed from the window's reason
  await ask.getByLabel(/^Case reference/).fill("Case 4411");
  await ask.getByRole("button", { name: "Show content" }).click();
  const text = page.getByTestId("content-text").first();
  await expect(text).toContainText("<script>window.__xss=1</script>");
  await expect(text).toContainText("<img src=x onerror=window.__xss=1>");
  await expect(text).toContainText("=cmd|' /C calc'!A0");
  await expect(text).toContainText("[click here](javascript:window.__xss=1) **bold** # heading");
  expect(await page.locator("[data-testid=content] script, [data-testid=content] img, [data-testid=content] a, [data-testid=content] strong").count()).toBe(0);
  expect(await xss(page)).toBeUndefined();
  await expect(page.getByTestId("content-part").first()).toContainText("2 masked");
  await expect(text.locator("span", { hasText: "<EMAIL_ADDRESS>" }).first()).toBeVisible();
  expect(seen.contentCases).toEqual(["Case 4411"]);
  expect(seen.contentUrls).toHaveLength(1);
  expect(seen.contentUrls[0]).toMatch(/^\/api\/capture\/windows\/[^/?]+\/steps\/[^/?]+\/content$/); // no query: the case reference is in the body
  await expect(page.getByTestId("content-viewed")).toContainText("Viewed as user10@example.com (admin) · case Case 4411 · ");
  await expect(page.getByTestId("content-viewed")).toContainText("this view is recorded");
  await expect(page.getByTestId("content-earlier")).toContainText("sec.lead-1@corp.example");
  await page.getByRole("button", { name: "Hide content" }).click();
  await expect(page.getByTestId("content")).toHaveCount(0);
  await expect(page.getByText("window.__xss=1")).toHaveCount(0); // the text is gone from the page
});

test("a view needs a case reference", async ({ page }) => {
  const seen = await open(page, `${TOOLS}?all=0`);
  await page.getByTestId("content-open").first().click();
  const ask = page.getByTestId("content-ask");
  await ask.getByLabel(/^Case reference/).fill("");
  await expect(ask.getByRole("button", { name: "Show content" })).toBeDisabled();
  expect(seen.contentCases).toEqual([]);
});

test("a view that needs a new sign-in offers the way, and it returns to this replay", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`, { contentStatus: 403, contentCode: "fresh-sign-in" });
  await page.getByTestId("content-open").first().click();
  await page.getByTestId("content-ask").getByRole("button", { name: "Show content" }).click();
  await expect(page.getByTestId("content-refused")).toContainText("sign-in of the last 5 minutes");
  const signIn = page.waitForRequest((r) => new URL(r.url()).pathname === "/auth/login");
  await page.getByRole("button", { name: "Sign in again" }).click();
  const u = new URL((await signIn).url());
  expect(u.searchParams.get("stepup")).toBe("1");
  expect(u.searchParams.get("return")).toBe(`${TOOLS}?all=0`);
  await expect(page.getByTestId("content")).toHaveCount(0);
});

test("the bootstrap admin types the password when a view asks for it", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`, { contentStatus: 403, contentCode: "password-step", bootstrap: true });
  await page.getByTestId("content-open").first().click();
  await page.getByTestId("content-ask").getByRole("button", { name: "Show content" }).click();
  await page.getByRole("button", { name: "Type the password" }).click();
  await expect(page.getByTestId("password-step")).toBeVisible();
});

test("the hourly limit is explained and shows no content", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`, { contentStatus: 429, contentCode: "bulk-limit" });
  await page.getByTestId("content-open").first().click();
  await page.getByTestId("content-ask").getByRole("button", { name: "Show content" }).click();
  await expect(page.getByTestId("content-refused")).toContainText("You have read 200 steps in the last hour.");
  await expect(page.getByTestId("content-refused")).toContainText("Sign in again to start a new count");
  await expect(page.getByTestId("content")).toHaveCount(0);
});

test("Download content: the confirm line comes first, then the file is saved, and the record is mentioned", async ({ page }) => {
  const seen = await open(page, `${TOOLS}?all=0`);
  await page.getByTestId("download-open").click();
  const box = page.getByTestId("download-confirm");
  await expect(page.getByTestId("download-line")).toContainText("The copy is outside the retention control.");
  await expect(page.getByTestId("download-line")).toContainText("you must delete it yourself when the retention ends on 2026-12-16");
  await expect(page.getByTestId("download-line")).toContainText("3 of 14 steps have content");
  expect(seen.downloads).toEqual([]); // nothing is asked before the confirm
  const file = page.waitForEvent("download");
  await box.getByLabel(/^Case reference/).fill("Case 4411");
  await box.getByRole("button", { name: "I understand, download" }).click();
  const d = await file;
  expect(d.suggestedFilename()).toBe("ambit-capture-cw-4411-3f9c2a71.jsonl.gz");
  expect(seen.downloads).toHaveLength(1);
  expect(seen.downloads[0]).toEqual({ case: "Case 4411", session: `agent-run/${b64("release-bot")}/2026-12-07T09:14:05.007123456Z` });
  expect(seen.contentUrls.every((x) => !x.includes("?") && !x.includes("Case"))).toBe(true); // nothing that identifies a case or a session is in the URL
  await expect(page.getByTestId("download-saved")).toContainText("The download is recorded");
});

test("a download that is too large says how to split it", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`, { downloadStatus: 413, downloadCode: "too-large" });
  await page.getByTestId("download-open").click();
  await page.getByTestId("download-confirm").getByLabel(/^Case reference/).fill("Case 1");
  await page.getByRole("button", { name: "I understand, download" }).click();
  await expect(page.getByTestId("content-refused")).toContainText("A file holds at most 2,000.");
  await expect(page.getByTestId("content-refused")).toContainText("Download one session at a time");
});

test("the whole-window download from the window page uses no session", async ({ page }) => {
  const seen = await open(page, "/settings/capture/cw-4411");
  await page.getByRole("button", { name: /Download the whole window/ }).click();
  const box = page.getByTestId("download-confirm");
  await box.getByLabel(/^Case reference/).fill("Case 4411");
  const file = page.waitForEvent("download");
  await box.getByRole("button", { name: "I understand, download" }).click();
  expect((await file).suggestedFilename()).toBe("ambit-capture-cw-4411-all.jsonl.gz");
  expect(seen.downloads[0]).toEqual({ case: "Case 4411" });
  expect(seen.contentUrls).toEqual(["/api/capture/windows/cw-4411/download"]);
});

// ---- A window that the controller cannot apply (0.8.1, #784) ----

test("a window that is not applied says not capturing, with the reason, in the list and on its page", async ({ page }) => {
  await open(page, "/settings/capture", { windows: [NOT_APPLIED, APPLIED] });
  const off = page.getByTestId("capture-window").filter({ hasText: "cw-4420" });
  await expect(off.getByText("Active · not capturing")).toBeVisible();
  await expect(off.getByTestId("window-not-capturing")).toContainText("Not capturing");
  await expect(off.getByTestId("window-not-capturing-why")).toHaveText(NOT_APPLIED_WHY);
  await expect(off.getByTestId("window-why")).toHaveCount(0);
  await expect(page.getByTestId("capture-not-capturing")).toContainText("1 active window is not capturing.");
  await expect(page.getByTestId("capture-status")).toContainText("1 window on");
  await expect(page.getByTestId("capture-count")).toHaveText("1 on, 1 not on");
  // the applied window shows nothing new
  const on = page.getByTestId("capture-window").filter({ hasText: "cw-4411" });
  await expect(on.getByTestId("window-not-capturing")).toHaveCount(0);
  await expect(on.getByTestId("window-why")).toBeVisible();
  await expect(on.getByText("not capturing")).toHaveCount(0);
  await page.goto("/settings/capture/cw-4420");
  await expect(page.getByTestId("window-not-capturing-why")).toHaveText(NOT_APPLIED_WHY);
  await expect(page.getByText("Active · not capturing")).toBeVisible();
});

test("an applied window and a window without the field show no not-capturing text", async ({ page }) => {
  await open(page, "/settings/capture", { windows: [APPLIED] });
  await expect(page.getByTestId("capture-window")).toHaveCount(1);
  await expect(page.getByTestId("window-not-capturing")).toHaveCount(0);
  await expect(page.getByTestId("capture-not-capturing")).toHaveCount(0);
  await page.goto("/settings/capture/cw-4411");
  await expect(page.getByTestId("window-not-capturing")).toHaveCount(0);
});

test("a window that the controller applies later goes back to the normal view", async ({ page }) => {
  const seen = await open(page, "/settings/capture/cw-4420", { windows: [NOT_APPLIED] });
  await expect(page.getByTestId("window-not-capturing")).toBeVisible();
  Object.assign(seen.windows[0], { capturing: true, notCapturingWhy: undefined, stateWhy: "Capturing until 2026-12-09T09:00:00Z." });
  await page.reload();
  await expect(page.getByTestId("window-not-capturing")).toHaveCount(0);
  await expect(page.getByTestId("window-why")).toHaveText("Capturing until 2026-12-09T09:00:00Z.");
  await expect(page.getByText("Active · not capturing")).toHaveCount(0);
});

test("the not-capturing text passes axe in both colours at 390 px and has no sideways scroll", async ({ page }) => {
  await open(page, "/settings/capture", { windows: [NOT_APPLIED, APPLIED] }, undefined, PHONE);
  await expect(page.getByTestId("window-not-capturing")).toBeVisible();
  expect(await noSideways(page)).toBe(true);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.goto("/settings/capture/cw-4420");
  await expect(page.getByTestId("window-not-capturing")).toBeVisible();
  expect(await noSideways(page)).toBe(true);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("a window that is not applied can be opened and its stop confirm reached with the keyboard", async ({ page }) => {
  const seen = await open(page, "/settings/capture", { windows: [NOT_APPLIED] });
  await page.getByRole("link", { name: "cw-4420" }).focus();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/settings\/capture\/cw-4420$/);
  await expect(page.getByTestId("window-not-capturing")).toBeVisible();
  await page.getByRole("button", { name: "Stop now, window cw-4420" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("button", { name: "Keep it running" })).toBeFocused();
  expect(seen.stopped).toEqual([]);
});

// ---- Phone, colours, keyboard ----

test("phone: no sideways scroll, buttons at least 44 px, light and dark pass axe (list and start form)", async ({ page }) => {
  await open(page, "/settings/capture", {}, undefined, PHONE);
  await expect(page.getByTestId("capture-window").first()).toBeVisible();
  expect(await noSideways(page)).toBe(true);
  for (const b of await page.getByRole("group", { name: "Scope kind" }).getByRole("button").all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("phone: the replay with an open content panel and the download confirm has no sideways scroll and passes axe in both colours", async ({ page }) => {
  await open(page, `${TOOLS}?all=0`, {}, undefined, PHONE);
  await page.getByTestId("content-open").first().click();
  await page.getByTestId("content-ask").getByRole("button", { name: "Show content" }).click();
  await expect(page.getByTestId("content-text").first()).toBeVisible();
  await page.getByTestId("download-open").click();
  expect(await noSideways(page)).toBe(true);
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
});

test("desktop: the window page passes axe in both colours; the start form works with the keyboard alone", async ({ page }) => {
  await open(page, "/settings/capture/cw-4411");
  await expect(page.getByTestId("window-reason")).toBeVisible();
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  expect((await new AxeBuilder({ page }).analyze()).violations).toEqual([]);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/settings/capture");
  await page.getByRole("button", { name: "Model", exact: true }).focus(); // the last scope button: Tab goes to the values
  await page.keyboard.press("Tab");
  await page.keyboard.type("dev.042@corp.example");
  await expect(page.getByLabel(/^People/)).toHaveValue("dev.042@corp.example");
});
