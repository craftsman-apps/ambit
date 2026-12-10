// The access rule pages' helpers (issue 485): argument limits, the text of a server grant, the way back to the list,
// and the model or server a new rule starts with.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build, kindOf, limitText, listSearch, prefill, serverAccessText, serverText, split, valueOf } from "../src/lib/rule-form.ts";
import { ruleProblems } from "../src/lib/forms.ts";

test("serverText names the tools and the limits; serverAccessText is the same without the server name", () => {
  assert.equal(serverText({ name: "everything" }), "everything: all tools");
  assert.equal(serverText({ name: "time", tools: ["get_current_time", "convert_time"] }), "time: get_current_time, convert_time");
  const sa = { name: "db", tools: ["query"], arguments: [{ name: "database", oneOf: ["analytics", "reporting"] }, { name: "rows", max: "1000" }] };
  assert.equal(serverText(sa), "db: query (database one of analytics/reporting; rows ≤ 1000)");
  assert.equal(serverAccessText(sa), ": query (database one of analytics/reporting; rows ≤ 1000)");
});

test("a limit with two conditions becomes two rows, and editing one row keeps the other", () => {
  const rows = split({ name: "rows", min: "1", max: "1000" });
  assert.deepEqual(rows, [{ name: "rows", min: "1" }, { name: "rows", max: "1000" }]);
  assert.equal(limitText({ name: "q", notContains: ["drop", "delete"] }), "q without drop/delete");
  assert.deepEqual(rows.map(kindOf), ["min", "max"]);
  assert.equal(valueOf({ name: "q", oneOf: ["a", "b"] }), "a, b");
});

test("build reads a list for oneOf and notContains, and one value for min and max", () => {
  assert.deepEqual(build("db", "oneOf", " analytics , reporting,, "), { name: "db", oneOf: ["analytics", "reporting"] });
  assert.deepEqual(build("rows", "max", " 1000 "), { name: "rows", max: "1000" });
  assert.deepEqual(build("db", "oneOf", ""), { name: "db", oneOf: [] });
});

test("listSearch keeps the attention filter and the selected rule, and drops the defaults", () => {
  assert.deepEqual(listSearch("attention", "eng"), { filter: "attention", rule: "eng" });
  assert.deepEqual(listSearch("all", undefined), { filter: undefined, rule: undefined });
  assert.deepEqual(listSearch("anything else", ""), { filter: undefined, rule: undefined });
});

test("prefill chooses the model or server from the link, and ignores a name that does not exist", () => {
  assert.deepEqual(prefill({ model: "gpt" }, ["gpt", "glm"], ["time"]), { models: ["gpt"], servers: [] });
  assert.deepEqual(prefill({ server: "time" }, ["gpt"], ["time"]), { models: [], servers: [{ name: "time" }] });
  assert.deepEqual(prefill({ model: "gone", server: "gone" }, ["gpt"], ["time"]), { models: [], servers: [] });
  assert.deepEqual(prefill({ model: "gpt" }, [], []), { models: [], servers: [] }); // the lists are not loaded yet
});

test("prefill with a server and a tool chooses exactly that tool, never all the tools of the server", () => {
  const toolsOf = (n) => ({ linear: ["create_issue", "get_issue"], time: [] })[n];
  assert.deepEqual(prefill({ server: "linear", tool: "create_issue" }, [], ["linear", "time"], toolsOf), { models: [], servers: [{ name: "linear", tools: ["create_issue"] }] });
  // a tool the server does not list, a server that is gone, or the tools not loaded yet: nothing is chosen (not "all tools")
  assert.deepEqual(prefill({ server: "linear", tool: "delete_all" }, [], ["linear"], toolsOf), { models: [], servers: [] });
  assert.deepEqual(prefill({ server: "gone", tool: "create_issue" }, [], ["linear"], toolsOf), { models: [], servers: [] });
  assert.deepEqual(prefill({ server: "linear", tool: "" }, [], ["linear"], toolsOf), { models: [], servers: [] }); // an empty tool is not "all tools"
  assert.deepEqual(prefill({ server: "linear", tool: "create_issue" }, [], ["linear"]), { models: [], servers: [] });
  assert.deepEqual(prefill({ tool: "create_issue" }, [], ["linear"], toolsOf), { models: [], servers: [] }); // a tool with no server
  assert.deepEqual(prefill({ server: "linear" }, [], ["linear"], toolsOf), { models: [], servers: [{ name: "linear" }] }); // the old link still means all tools
});

test("ruleProblems: any display name is accepted; who and can-use are the mistakes, each with its reason", () => {
  const ok = { displayName: "Finance: payments (EU) 💳", allSignedIn: false, groups: ["finance"], users: [], models: ["gpt"], servers: 0 };
  assert.deepEqual(ruleProblems(ok, true), []);
  const none = ruleProblems({ ...ok, displayName: "  ", groups: [], models: [] }, true);
  assert.deepEqual(none.map((p) => p.field), ["displayName", "who", "canUse"]);
  assert.ok(none.every((p) => p.message.length > 10));
  assert.deepEqual(ruleProblems({ ...ok, displayName: "", groups: [], models: [] }, false).map((p) => p.field), ["who", "canUse"]); // edit: the name is not asked
  assert.deepEqual(ruleProblems({ ...ok, groups: [], allSignedIn: true, models: [], servers: 1 }, true), []);
});
