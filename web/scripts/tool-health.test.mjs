// The pure rules of the Tool health and Most refused cards (0.8.0, P4): shares that do not mislead, reason words equal to Audit's, rows that open the
// Sessions list, and which buttons a row has.
import { test } from "node:test";
import assert from "node:assert/strict";
import { daysWords, percent, shareWords, isSmall, reasonWords, shareScale, rowSearch, ruleSearch, actions, maxCalls, safeNames, showName, keyNamePlaceholder } from "../src/lib/tool-health.ts";
import { refusalText } from "../src/lib/audit-call.ts";
import { readList } from "../src/lib/sessions.ts";

test("daysWords: whole UTC days, the end day not included", () => {
  assert.equal(daysWords("2026-12-04T00:00:00Z", "2026-12-11T00:00:00Z"), "2026-12-04 to 2026-12-10 (UTC days)");
  assert.equal(daysWords("2026-12-09T00:00:00Z", "2026-12-10T00:00:00Z"), "2026-12-09 (UTC day)");
  assert.equal(daysWords("2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"), "2026-12-01 to 2026-12-31 (UTC days)");
});

test("a tool with one call shows the exact number, not 100 %", () => {
  assert.equal(shareWords(1, 1), "1 of 1");
  assert.equal(shareWords(3, 19), "3 of 19");
  assert.equal(isSmall(19), true); assert.equal(isSmall(20), false);
  assert.equal(shareWords(87, 725), "87 of 725 (12.0 %)");
  assert.equal(shareWords(0, 725), "0 of 725 (0 %)");
  assert.equal(shareWords(1, 5_000), "1 of 5,000 (under 0.1 %)"); // a share above zero is never written as 0
  assert.equal(percent(1, 3), "33.3 %");
  assert.equal(percent(5, 0), "0 %");
});

test("reasonWords are the words of Audit for every code, and plain words for the others", () => {
  for (const [code, words] of Object.entries(refusalText)) assert.equal(reasonWords(code), words);
  assert.equal(reasonWords("no-rule"), "No access rule lets this person use the model, server or tool");
  assert.equal(reasonWords(""), "No reason was recorded");
  assert.equal(reasonWords("budget-limit"), "A Budget limit was reached");
  assert.equal(reasonWords("prompt-guard"), "The prompt guard refused the request");
  assert.equal(reasonWords("future-code"), "future-code");
  assert.equal(reasonWords("constructor"), "constructor"); // never a property of the object
});

const row = (o) => ({ server: "s", tool: "t", calls: 100, failed: 0, refused: 0, over2s: 0, over10s: 0, peopleAffected: 0, failedShare: 0, refusedShare: 0, over2sShare: 0, over10sShare: 0, address: "", ...o });

test("shareScale ignores a tool with few calls; the maximum of calls is for the calls bar", () => {
  const rows = [row({ calls: 1, failed: 1, failedShare: 1 }), row({ calls: 725, failedShare: 0.12, over2sShare: 0.03 }), row({ calls: 2410, over2sShare: 0.09 })];
  assert.equal(shareScale(rows), 0.12);
  assert.equal(shareScale([row({ calls: 1, failedShare: 1 })]), 0.01);
  assert.equal(shareScale([]), 0.01);
  assert.equal(maxCalls(rows), 2410);
  assert.equal(maxCalls([]), 0);
});

test("rowSearch turns a row address into the search of the Sessions page, and refuses anything else", () => {
  const a = "/sessions?from=2026-12-04&outcome=refused&reason=no-rule&server=linear&to=2026-12-11&tool=create_issue";
  assert.deepEqual(rowSearch(a), { from: "2026-12-04", outcome: "refused", reason: "no-rule", server: "linear", to: "2026-12-11", tool: "create_issue" });
  // the page reads the same search back into the same list
  const { state, notes } = readList(rowSearch(a));
  assert.deepEqual(notes, []);
  assert.deepEqual([state.outcome, state.server, state.tool, state.reason, state.from, state.to], ["refused", "linear", "create_issue", "no-rule", "2026-12-04", "2026-12-11"]);
  assert.deepEqual(rowSearch("/sessions?from=2026-12-04&model=openai%2Fgpt-4.1&to=2026-12-05"), { from: "2026-12-04", model: "openai/gpt-4.1", to: "2026-12-05" });
  assert.equal(rowSearch("/sessions?tool=ambit_abcdefghijklmnop&from=2026-12-04&to=2026-12-05"), null); // a name that looks like a key is never put in an address
  assert.equal(rowSearch("/api/sessions?from=2026-12-04"), null);
  assert.equal(rowSearch("/sessions?evil=1"), null);
  assert.equal(rowSearch("https://example.com/sessions?from=2026-12-04"), null);
});

test("Add a rule opens the form with the server and the one tool, or the model", () => {
  const known = { models: [{ name: "gpt-4-1", model: "openai/gpt-4.1" }] };
  assert.deepEqual(ruleSearch({ target: "tool", server: "linear", tool: "create_issue", model: "" }, known), { server: "linear", tool: "create_issue" });
  assert.deepEqual(ruleSearch({ target: "model", server: "", tool: "", model: "openai/gpt-4.1" }, known), { model: "gpt-4-1" }); // the Model's own name, as the rule form lists it
  assert.deepEqual(ruleSearch({ target: "model", server: "", tool: "", model: "gpt-4-1" }, known), { model: "gpt-4-1" });
  // A Model's own name wins over another Model's provider id, whatever their order
  const twin = { models: [{ name: "b", model: "x" }, { name: "x", model: "y" }] };
  assert.deepEqual(ruleSearch({ target: "model", server: "", tool: "", model: "x" }, twin), { model: "x" });
});

test("buttons: only admins; Add a rule for a listed tool or a known model; Request this app for a server that Ambit does not have", () => {
  const known = { servers: [{ name: "linear", tools: [{ name: "create_issue" }] }], models: [{ name: "gpt-4-1", model: "openai/gpt-4.1" }] };
  const tool = (server, t) => ({ target: "tool", server, tool: t, model: "" });
  assert.deepEqual(actions("admin", tool("linear", "create_issue"), known), { rule: true, request: false });
  assert.deepEqual(actions("admin", tool("linear", "delete_all"), known), { rule: false, request: false }); // the server does not list it: nothing to grant
  assert.deepEqual(actions("admin", tool("jira", "search"), known), { rule: false, request: true });
  assert.deepEqual(actions("admin", { target: "model", server: "", tool: "", model: "openai/gpt-4.1" }, known), { rule: true, request: false });
  // A Budget stop and a prompt-guard refusal are not fixed by an access rule; a missing rule is
  for (const reason of ["budget-limit", "prompt-guard"]) {
    assert.deepEqual(actions("admin", { target: "model", server: "", tool: "", model: "openai/gpt-4.1", reason }, known), { rule: false, request: false });
    assert.deepEqual(actions("admin", { ...tool("linear", "create_issue"), reason }, known), { rule: false, request: false });
  }
  assert.deepEqual(actions("admin", { ...tool("linear", "create_issue"), reason: "no-rule" }, known), { rule: true, request: false });
  assert.deepEqual(actions("admin", { target: "model", server: "", tool: "", model: "gpt-4-1" }, known), { rule: true, request: false });
  assert.deepEqual(actions("admin", { target: "model", server: "", tool: "", model: "gone" }, known), { rule: false, request: false });
  for (const role of ["viewer", "approver", undefined]) {
    assert.deepEqual(actions(role, tool("jira", "search"), known), { rule: false, request: false });
    assert.deepEqual(actions(role, tool("linear", "create_issue"), known), { rule: false, request: false });
  }
  assert.deepEqual(actions("admin", tool("jira", "search"), {}), { rule: false, request: false }); // not loaded yet: no button
});

test("rowSearch keeps the period of the page next to the days of the row, so that Show all sessions goes back to it", () => {
  const a = "/sessions?from=2026-12-04&outcome=refused&to=2026-12-11";
  assert.deepEqual(rowSearch(a, "7d"), { from: "2026-12-04", outcome: "refused", to: "2026-12-11", period: "7d" });
  assert.deepEqual(rowSearch(a, "30d"), { from: "2026-12-04", outcome: "refused", to: "2026-12-11", period: "30d" });
  assert.deepEqual(rowSearch(a, "24h"), { from: "2026-12-04", outcome: "refused", to: "2026-12-11" }); // the default is not written
  assert.deepEqual(rowSearch(a), { from: "2026-12-04", outcome: "refused", to: "2026-12-11" }); // no period chosen: as before
  assert.deepEqual(rowSearch(a, "1y"), { from: "2026-12-04", outcome: "refused", to: "2026-12-11" }); // a value that is not a period is not written
  // The page reads it back: the days narrow the list, the period is what "Show all sessions" returns to.
  const { state } = readList(rowSearch(a, "7d"));
  assert.deepEqual([state.period, state.from, state.to], ["7d", "2026-12-04", "2026-12-11"]);
  assert.equal(readList({ ...state, from: "", to: "" }).state.period, "7d");
  assert.equal(rowSearch("/sessions?evil=1", "7d"), null);
});

test("safeNames: one check for names that look like keys, shared by the row links and Add a rule", () => {
  const key = "ambit_abcdefghijklmnopqrstuvwxyz";
  assert.equal(safeNames({ server: "linear", tool: "create_issue", model: "openai/gpt-4.1" }), true);
  assert.equal(safeNames({ server: "linear", tool: "create_issue" }), true);
  assert.equal(safeNames({ server: key, tool: "create_issue" }), false);
  assert.equal(safeNames({ server: "linear", tool: key }), false);
  assert.equal(safeNames({ server: "linear", tool: "create_issue", model: key }), false);
  assert.equal(safeNames({ server: "", tool: "", model: key }), false);
});

test("showName hides a key-shaped name instead of printing it in full", () => {
  const key = "ambit_abcdefghijklmnopqrstuvwxyz012345";
  assert.equal(showName("linear"), "linear");
  assert.equal(showName(undefined), "");
  assert.equal(showName(key), keyNamePlaceholder);
  assert.equal(showName(key).includes(key), false);
  assert.equal(showName(key).includes("ambit_"), false);
});

test("Add a rule and its search carry no key-shaped server, tool or model name", () => {
  const key = "ambit_abcdefghijklmnopqrstuvwxyz";
  const known = {
    servers: [{ name: "linear", tools: [{ name: "create_issue" }, { name: key }] }, { name: key, tools: [{ name: "create_issue" }] }],
    models: [{ name: "gpt-4-1", model: "openai/gpt-4.1" }, { name: key, model: "provider/model" }],
  };
  const tool = (server, t) => ({ target: "tool", server, tool: t, model: "" });
  assert.deepEqual(ruleSearch(tool(key, "create_issue"), known), {}); // a key-shaped server is not put in an address
  assert.deepEqual(ruleSearch(tool("linear", key), known), {}); // nor a key-shaped tool
  assert.deepEqual(actions("admin", tool(key, "create_issue"), known), { rule: false, request: false });
  assert.deepEqual(actions("admin", tool("linear", key), known), { rule: false, request: false });
  assert.deepEqual(ruleSearch(tool("linear", "create_issue"), known), { server: "linear", tool: "create_issue" });
  assert.deepEqual(actions("admin", tool("linear", "create_issue"), known), { rule: true, request: false });
  // A normal server that Ambit does not have still offers Request this app, whose link holds no server name.
  assert.deepEqual(actions("admin", tool("jira", "search"), known), { rule: false, request: true });
  // A key-shaped Model name is not put in the address either.
  assert.deepEqual(ruleSearch({ target: "model", server: "", tool: "", model: key }, known), {});
  assert.deepEqual(actions("admin", { target: "model", server: "", tool: "", model: key }, known), { rule: false, request: false });
  assert.deepEqual(ruleSearch({ target: "model", server: "", tool: "", model: "openai/gpt-4.1" }, known), { model: "gpt-4-1" });
});

test("Add a rule: a row that names no Model exactly and fits several Models opens the form with no Model; one match is that Model", () => {
  const row = (model) => ({ target: "model", server: "", tool: "", model });
  const two = { models: [{ name: "budget-a", model: "openai/gpt-4.1" }, { name: "budget-b", model: "openai/gpt-4.1" }] };
  assert.deepEqual(ruleSearch(row("openai/gpt-4.1"), two), { model: undefined }); // two Models use this provider model: no choice is made
  assert.deepEqual(actions("admin", row("openai/gpt-4.1"), two), { rule: true, request: false }); // the button stays: the person picks the Model in the form
  assert.deepEqual(ruleSearch(row("openai/gpt-4.1"), { models: [two.models[0]] }), { model: "budget-a" }); // one match
  assert.deepEqual(ruleSearch(row("budget-b"), two), { model: "budget-b" }); // the row names a Model exactly
  const own = { models: [{ name: "x", model: "y" }, { name: "b", model: "x" }, { name: "c", model: "x" }] };
  assert.deepEqual(ruleSearch(row("x"), own), { model: "x" }); // a Model's own name wins over two Models with that provider id
  assert.deepEqual(actions("admin", row("nobody"), two), { rule: false, request: false });
});
