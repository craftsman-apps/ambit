// The detail kit's helpers and the model and server pages' text (issue 479). Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  degradedReason, deletedText, noRuleText, forbiddenText, keySource, modelProblems, modelSnippet, neighbour, notFoundText,
  pickTool, rulesNamingModel, rulesNamingServer, serverProblems, serverSnippet, shellUrl, toolState,
} from "../src/lib/detail.ts";

const rule = (o) => ({ name: "r", groups: [], users: [], allSignedIn: false, models: [], servers: [], ...o });
const server = (o) => ({ name: "time", ready: "True", message: "", tools: [], changedTools: [], toolPinningOff: false, image: "", url: "", ...o });

test("neighbour: Up and Down move one row and stop at the ends", () => {
  const rows = ["a", "b", "c"];
  assert.equal(neighbour(rows, "b", 1), "c");
  assert.equal(neighbour(rows, "b", -1), "a");
  assert.equal(neighbour(rows, "c", 1), "c");
  assert.equal(neighbour(rows, "a", -1), "a");
});
test("neighbour: nothing selected, or a selected row that left the list", () => {
  assert.equal(neighbour(["a", "b"], undefined, 1), "a");
  assert.equal(neighbour(["a", "b"], undefined, -1), "b");
  assert.equal(neighbour(["a", "b"], "gone", 1), "a");
  assert.equal(neighbour([], "a", 1), undefined);
});

test("the state texts say what is wrong in plain words", () => {
  assert.equal(notFoundText("model", "z-ai-glm-5-3"), "There is no model named z-ai-glm-5-3. It may have been deleted.");
  assert.equal(notFoundText("server", "github"), "There is no MCP server named github. It may have been deleted.");
  assert.equal(deletedText("model"), "This model was deleted. Its actions are off.");
  assert.equal(forbiddenText("budgets"), "Only admins can see budgets.");
});

test("noRuleText: closed in enforcing mode, let through and marked in audit-only mode", () => {
  assert.equal(noRuleText("model", false), "No access rule names this model. It is closed to everyone until an access rule names it.");
  assert.match(noRuleText("server", true), /^No access rule names this MCP server\. In audit-only mode it is let through/);
});

test("rulesNamingModel: lists the rules that name the model, and who they let in", () => {
  const rules = [rule({ name: "eng", groups: ["eng"], models: ["glm", "gpt"] }), rule({ name: "all", allSignedIn: true, models: ["gpt"] }), rule({ name: "none", models: [] })];
  assert.deepEqual(rulesNamingModel(rules, "glm"), [{ rule: "eng", what: "this model", who: "eng" }]);
  assert.deepEqual(rulesNamingModel(rules, "gpt").map((r) => r.who), ["eng", "Everyone signed in"]);
  assert.deepEqual(rulesNamingModel(rules, "missing"), []);
});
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

test("problem banners: a ready model and server have none; each problem has its own line", () => {
  assert.deepEqual(modelProblems({ ready: "True", message: "" }), []);
  assert.deepEqual(modelProblems({ ready: "False", message: "key rejected" }), ["Degraded: key rejected"]);
  assert.deepEqual(modelProblems({ ready: "False", message: "" }), ["Degraded: the model is not ready"]);
  assert.deepEqual(serverProblems(server()), []);
  const p = serverProblems(server({ ready: "False", message: "pod not started", changedTools: ["x"], toolPinningOff: true }));
  assert.equal(p.length, 3);
  assert.match(p[0], /^Degraded: pod not started/);
  assert.match(p[1], /x\. The gateway hides/);
  assert.match(p[2], /pinning is off/);
});
test("degradedReason: only a Degraded model shows a reason in the list", () => {
  assert.equal(degradedReason({ ready: "True", message: "ok" }), "");
  assert.equal(degradedReason({ ready: "False", message: "key rejected" }), "key rejected");
  assert.equal(degradedReason({ ready: "False", message: "" }), "not ready");
});

test("keySource never holds a key value", () => {
  assert.equal(keySource({ keySecret: "", consoleKey: false }), "The gateway's cloud identity");
  assert.equal(keySource({ keySecret: "llm-glm", consoleKey: true }), "Secret llm-glm, created by the console");
  assert.equal(keySource({ keySecret: "mine", consoleKey: false }), "Secret mine, managed outside the console");
});

test("modelSnippet: the client name goes in the call, the key is typed hidden", () => {
  const s = modelSnippet("http://llm.localtest.me:8080", "z-ai/glm-5.3");
  assert.match(s, /^read -s KEY; echo/);
  assert.match(s, /curl -s -w '\\nHTTP %\{http_code\}\\n' http:\/\/llm\.localtest\.me:8080\/v1\/chat\/completions/);
  assert.match(s, /"model":"z-ai\/glm-5\.3"/);
  assert.match(s, /"max_tokens":50/);
  assert.doesNotMatch(s, /ambit_[a-z0-9]{8}/);
});
test("modelSnippet: a client name with a quote cannot break out of the JSON", () => {
  const s = modelSnippet("http://llm", `x"y`);
  assert.match(s, /"model":"x\\"y"/);
});

test("modelSnippet: a single quote in the client name is escaped for the shell", () => {
  assert.match(modelSnippet("http://llm", "it's"), /"model":"it'\\''s"/);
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

test("shellUrl: a plain address stays as it is, anything else is quoted for the shell", () => {
  assert.equal(shellUrl("http://llm.localtest.me:8080/v1/chat/completions"), "http://llm.localtest.me:8080/v1/chat/completions");
  assert.equal(shellUrl("http://x/$(rm -rf ~)"), "'http://x/$(rm -rf ~)'");
  assert.equal(shellUrl("http://x/a'b"), "'http://x/a'\\''b'");
  assert.equal(shellUrl("http://x/a b;c"), "'http://x/a b;c'");
});
test("the snippets quote an address with shell characters", () => {
  assert.match(modelSnippet("http://h/$(id)", "m"), /'http:\/\/h\/\$\(id\)\/v1\/chat\/completions'/);
  assert.match(serverSnippet("http://h/$(id)", "s"), /^MCP='http:\/\/h\/\$\(id\)'$/m);
});

test("pickTool: a read-only tool first, then one not marked destructive, never a destructive one", () => {
  assert.equal(pickTool([{ name: "a" }, { name: "b", readOnlyHint: true }]), "b");
  assert.equal(pickTool([{ name: "del", destructiveHint: true }, { name: "x" }]), "x");
  assert.equal(pickTool([{ name: "del", destructiveHint: true }]), undefined);
  assert.equal(pickTool([]), undefined);
});
