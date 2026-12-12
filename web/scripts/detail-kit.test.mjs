// The detail kit's shared helpers (issue 479). Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { neighbour, notFoundText, deletedText, forbiddenText, forbiddenKindText, noRuleText, shellUrl } from "../src/lib/detail.ts";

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
  assert.equal(notFoundText("session", "release-bot"), "There is no session named release-bot. It may have been deleted."); // the Sessions replay is a detail page too (issue 766)
  assert.equal(forbiddenText("budgets"), "Only admins can see budgets.");
  assert.equal(forbiddenKindText("model"), "Only admins can see the models.");
  assert.equal(forbiddenKindText("agent"), "You can see only the agents you own. Admins can see every agent."); // a person sees their own agents
});

test("noRuleText: closed in enforcing mode, let through and marked in audit-only mode", () => {
  assert.equal(noRuleText("model", false), "No access rule names this model. It is closed to everyone until an access rule names it.");
  assert.match(noRuleText("server", true), /^No access rule names this MCP server\. In audit-only mode it is let through/);
});

test("shellUrl: a plain address stays as it is, anything else is quoted for the shell", () => {
  assert.equal(shellUrl("http://llm.localtest.me:8080/v1/chat/completions"), "http://llm.localtest.me:8080/v1/chat/completions");
  assert.equal(shellUrl("http://x/$(rm -rf ~)"), "'http://x/$(rm -rf ~)'");
  assert.equal(shellUrl("http://x/a'b"), "'http://x/a'\\''b'");
  assert.equal(shellUrl("http://x/a b;c"), "'http://x/a b;c'");
});
