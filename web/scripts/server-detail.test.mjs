// The MCP server page's helpers (issue 479): rules, tool states, banners, test call.
import { test } from "node:test";
import assert from "node:assert/strict";
import { pickTool, readOnlyTools, rulesNamingServer, serverProblems, serverSnippet, testNote, toolState, waitingReadOnly } from "../src/lib/server-detail.ts";

const rule = (o) => ({ name: "r", groups: [], users: [], allSignedIn: false, models: [], servers: [], ...o });
const server = (o) => ({ name: "time", ready: "True", message: "", tools: [], changedTools: [], toolPinningOff: false, image: "", url: "", ...o });

test("rulesNamingServer: names the allowed tools, or all tools", () => {
  const rules = [
    rule({ name: "some", groups: ["eng"], users: ["a@example.com"], servers: [{ name: "time", tools: ["get_current_time"] }] }),
    rule({ name: "all", allSignedIn: true, servers: [{ name: "time" }] }),
    rule({ name: "other", servers: [{ name: "crm" }] }),
  ];
  assert.deepEqual(rulesNamingServer(rules, "time"), [
    { rule: "some", what: "get_current_time", who: "eng, a@example.com" },
    { rule: "all", what: "all tools", who: "Everyone signed in" },
  ]);
});

test("toolState: approved, changed or new, and not pinned", () => {
  const s = server({ changedTools: ["b"] });
  assert.equal(toolState(s, "a"), "approved");
  assert.equal(toolState(s, "b"), "changed");
  assert.equal(toolState(server({ toolPinningOff: true, changedTools: ["b"] }), "b"), "not-pinned");
});

test("serverSnippet: initialize, list, and one call of the first tool with the server's name in front", () => {
  const s = serverSnippet("http://mcp.localtest.me:8080/mcp", "time", "get_current_time");
  assert.match(s, /^read -s KEY; echo/);
  assert.match(s, /MCP=http:\/\/mcp\.localtest\.me:8080\/mcp/);
  assert.match(s, /"method":"initialize"/);
  assert.match(s, /"method":"tools\/list"/);
  assert.match(s, /"name":"time_get_current_time"/);
});
test("serverSnippet: a server with no tools read yet has no call line", () => {
  const s = serverSnippet("http://mcp/mcp", "time");
  assert.match(s, /tools\/list/);
  assert.doesNotMatch(s, /tools\/call/);
});

test("pickTool: only a tool marked read-only; an unmarked tool may be destructive (the MCP default), so it is not chosen", () => {
  assert.equal(pickTool([{ name: "a" }, { name: "b", readOnlyHint: true }]), "b");
  assert.equal(pickTool([{ name: "del", destructiveHint: true }, { name: "x" }]), undefined);
  assert.equal(pickTool([{ name: "x" }]), undefined);
  assert.equal(pickTool([]), undefined);
});
test("rulesNamingServer: a rule that names the server twice shows both entries; argument limits are told", () => {
  const rules = [
    rule({ name: "two", groups: ["eng"], servers: [{ name: "time", tools: ["a"] }, { name: "time", tools: ["b", "a"] }] }),
    rule({ name: "one-all", groups: ["eng"], servers: [{ name: "time", tools: ["a"] }, { name: "time" }] }),
    rule({ name: "args", groups: ["eng"], servers: [{ name: "time", tools: ["a"], arguments: [{ tool: "a" }] }] }),
  ];
  assert.deepEqual(rulesNamingServer(rules, "time").map((r) => r.what), ["a, b", "all tools", "a (with limits on the arguments)"]);
});

test("rulesNamingServer: with protection off a grant with argument limits is told as not applied (F9)", () => {
  const off = "ArgumentLimitsNeedProtection";
  const only = rule({ name: "args", reason: off, groups: ["eng"], servers: [{ name: "time", tools: ["a"], arguments: [{ tool: "a" }] }] });
  const mixed = rule({ name: "mixed", reason: off, groups: ["eng"], servers: [{ name: "time", tools: ["a"], arguments: [{ tool: "a" }] }, { name: "time", tools: ["b"] }, { name: "other", arguments: [{ tool: "x" }] }] });
  const [a] = rulesNamingServer([only], "time");
  assert.equal(a.none, true); // the page does not say the rule "lets in" anyone
  assert.match(a.what, /^A grant with limits on the arguments is not applied: it needs protection \(ambit-guard\), which is off\.$/);
  const [m] = rulesNamingServer([mixed], "time");
  assert.equal(m.none, undefined);
  assert.equal(m.what, "b. A grant with limits on the arguments is not applied: it needs protection (ambit-guard), which is off.");
  // another reason, or protection on: the limits are enforced, so the grant is told as before
  const on = rule({ name: "ok", reason: "Valid", groups: ["eng"], servers: [{ name: "time", tools: ["a"], arguments: [{ tool: "a" }] }] });
  assert.equal(rulesNamingServer([on], "time")[0].what, "a (with limits on the arguments)");
});

test("serverProblems: a ready server has none; each problem has its own line", () => {
  assert.deepEqual(serverProblems(server()), []);
  const p = serverProblems(server({ ready: "False", message: "pod not started", changedTools: ["x"], toolPinningOff: true }));
  assert.equal(p.length, 3);
  assert.match(p[0], /^Degraded: pod not started/);
  assert.match(p[1], /x\. The gateway hides/);
  assert.match(p[2], /pinning is off/);
});
test("serverSnippet quotes an address with shell characters", () => {
  assert.match(serverSnippet("http://h/$(id)", "s"), /^MCP='http:\/\/h\/\$\(id\)'$/m);
});

test("readOnlyTools: only tools the server marks read-only, and not a changed or new one", () => {
  const s = server({ tools: [{ name: "read", readOnlyHint: true }, { name: "wipe", destructiveHint: true }, { name: "plain" }, { name: "moved", readOnlyHint: true }], changedTools: ["moved"] });
  assert.deepEqual(readOnlyTools(s), ["read"]);
  assert.deepEqual(readOnlyTools(server({ tools: [{ name: "wipe", destructiveHint: true }] })), []);
});

test("testNote: off, nothing to test, or what the test does", () => {
  assert.match(testNote(undefined, ["a"]), /off on this installation/);
  assert.match(testNote(false, ["a"]), /off on this installation/);
  assert.match(testNote(true, []), /marks no tool as read-only/);
  assert.match(testNote(true, [], ["a"]), /read-only tools of this server wait for approval \(a\)/); // not "marks no tool as read-only" (issue 668)
  const on = testNote(true, ["a"]);
  assert.match(on, /deletes it/);
  assert.match(on, /5 minutes/);
  assert.match(on, /marked Console test/);
});

test("waitingReadOnly: the read-only tools that wait for approval (issue 668)", () => {
  const s = { tools: [{ name: "a", readOnlyHint: true }, { name: "b", readOnlyHint: true }, { name: "c" }], changedTools: ["a", "c"] };
  assert.deepEqual(waitingReadOnly(s), ["a"]);
  assert.deepEqual(readOnlyTools(s), ["b"]);
});
