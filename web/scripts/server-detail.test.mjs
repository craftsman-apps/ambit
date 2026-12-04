// The MCP server page's helpers (issue 479): rules, tool states, banners, test call.
import { test } from "node:test";
import assert from "node:assert/strict";
import { pickTool, rulesNamingServer, serverProblems, serverSnippet, toolState } from "../src/lib/server-detail.ts";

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

test("pickTool: a read-only tool first, then one not marked destructive, never a destructive one", () => {
  assert.equal(pickTool([{ name: "a" }, { name: "b", readOnlyHint: true }]), "b");
  assert.equal(pickTool([{ name: "del", destructiveHint: true }, { name: "x" }]), "x");
  assert.equal(pickTool([{ name: "del", destructiveHint: true }]), undefined);
  assert.equal(pickTool([]), undefined);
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
