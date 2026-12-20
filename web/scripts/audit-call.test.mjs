// The call panel's facts (issue 480). Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { callFacts, callKey, callWindow, exactTime, whoText, what, outcome } from "../src/lib/audit-call.ts";

const base = { time: "2026-12-04T09:58:00Z", email: "user01@example.com", route: "ambit/llm", method: "", server: "", tool: "", model: "", status: "200", error: "", inputTokens: 0, outputTokens: 0, router: "", label: "", labelReason: "" };
const facts = (c) => Object.fromEntries(callFacts(c));

test("an LLM call: time, who, entrance, tokens, key; nothing empty", () => {
  const f = facts({ ...base, model: "gpt-4o", callId: "c1", inputTokens: 120, outputTokens: 40, keyId: "aaaaaaaaaaaa", identity: "key", ingress: "private", path: "/v1/chat/completions" });
  assert.equal(f["Time (UTC)"], "2026-12-04 09:58:00");
  assert.equal(f.Who, "user01@example.com");
  assert.equal(f["Called with"], "A personal or agent key, key ID aaaaaaaaaaaa");
  assert.equal(f.Entrance, "Private");
  assert.equal(f.Tokens, "120 in / 40 out");
  assert.equal(f["Call ID"], "c1");
  assert.equal(f["Audit-only verdict"], undefined);
  assert.equal(f["Owner now"], undefined);
});

test("an agent call: the agent, its mode, the platform and the owner then and now", () => {
  const c = { ...base, agent: "grok-bot", agentMode: "itself", agentOwnerAtIssue: "a@x", agentOwnerNow: "", platformDeclared: "grok" };
  assert.equal(whoText(c), "Agent grok-bot (itself mode)");
  const f = facts(c);
  assert.equal(f["Owner when the key was made"], "a@x");
  assert.equal(f["Owner now"], "not known (the agent was removed)");
  assert.match(f["Declared platform"], /^Grok Bot \(what the owner said/);
});

test("a service account, an invalid key and a call with no person", () => {
  assert.equal(whoText({ ...base, identity: "service account", email: "ci@svc.ambit.internal" }), "Service account ci@svc.ambit.internal");
  assert.match(whoText({ ...base, identity: "invalid key", email: "" }), /^No person: the key was wrong/);
  assert.equal(facts({ ...base, identity: "invalid key", email: "", clientAddress: "10.0.0.1" })["From address"], "10.0.0.1");
  assert.equal(whoText({ ...base, email: "" }), "No person");
});

test("a refused call in audit-only mode: the verdict and the rules version", () => {
  const c = { ...base, route: "ambit/mcp", method: "tools/call", tool: "delete_repo", status: "403", error: "authorization denied for tool delete_repo", mark: "refuse:tool", rulesVersion: "3f9a1c2b7d10", outcome: "would-refuse", promptGuard: "audit" };
  const f = facts(c);
  assert.equal(f["Audit-only verdict"], "refuse:tool (rules version 3f9a1c2b7d10)");
  assert.equal(f.What, "tools/call · delete_repo");
  assert.equal(f["Prompt guard"], "Would have refused it (audit-only mode)");
  assert.equal(what(c), "tools/call · delete_repo");
  assert.equal(outcome({ ...base, status: "403", error: "x" }), "Refused by policy");
});

test("callKey: the call ID, or the time for a call that has none; callWindow holds exactly that nanosecond", () => {
  assert.equal(callKey({ ...base, callId: "abc" }), "abc");
  const t = "2026-12-04T09:58:00.123456789Z";
  assert.equal(callKey({ ...base, time: t }), "at-" + t);
  assert.deepEqual(callWindow(t), { from: "2026-12-04T09:58:00.123456789Z", to: "2026-12-04T09:58:00.123456790Z" });
  assert.deepEqual(callWindow("2026-12-04T09:58:00.5Z"), { from: "2026-12-04T09:58:00.500000000Z", to: "2026-12-04T09:58:00.500000001Z" }); // a short fraction
  assert.deepEqual(callWindow("2026-12-04T09:58:00Z"), { from: "2026-12-04T09:58:00.000000000Z", to: "2026-12-04T09:58:00.000000001Z" });
  assert.deepEqual(callWindow("2026-12-04T09:58:59.999999999Z"), { from: "2026-12-04T09:58:59.999999999Z", to: "2026-12-04T09:59:00.000000000Z" }); // carry into the next second
  assert.deepEqual(callWindow("2026-12-04T18:58:00.123456789+09:00"), { from: "2026-12-04T09:58:00.123456789Z", to: "2026-12-04T09:58:00.123456790Z" }); // an offset is turned to UTC
});

test("a call made by a console test button says so in the call panel; a normal call has no Test line", () => {
  assert.match(facts({ ...base, method: "tools/call", server: "time", tool: "get_current_time", consoleTest: true }).Test, /test button in the console/);
  assert.equal(facts(base).Test, undefined);
});

// #564: a refusal says why; a reason or a Budget limit makes the call a refusal whatever the status says.
import { refused, failed } from "../src/lib/audit-call.ts";

test("a refusal reason is a refusal and is told in words; a call with none has no line", () => {
  const c = { ...base, status: "403", error: "authorization failed", refusal: "offboarded" };
  assert.equal(facts(c)["Why refused"], "The person was offboarded (deactivated)");
  assert.equal(facts({ ...base, status: "200" })["Why refused"], undefined);
  // a tool call refused by the MCP policy is a JSON-RPC error with status 200 and no known error text
  const tool = { ...base, status: "200", error: "something the console does not know", refusal: "no-rule" };
  assert.equal(refused(tool), true);
  assert.equal(failed(tool), false);
  assert.equal(outcome(tool), "Refused by policy");
  assert.equal(facts({ ...base, status: "403", refusal: "a-code-of-a-later-version" })["Why refused"], "a-code-of-a-later-version");
});

// #949: an unknown server or tool name is answered like a denied tool, with HTTP 400 and the refusal reason unknown-name.
test("an unknown MCP name: the reason is told in words and the 400 is a refusal", () => {
  const c = { ...base, route: "ambit/mcp", method: "tools/call", status: "400", error: "unknown resource", refusal: "unknown-name" };
  assert.equal(facts(c)["Why refused"], "The server or tool name does not exist");
  assert.equal(refused(c), true);
  assert.equal(failed(c), false);
  assert.equal(outcome(c), "Refused by policy");
});

// S1 of the security review of #570: a reason alone does not make a served call a refusal (a rules change leaves the access log with
// the old rules for a short time).
test("a call with a reason that was served is not a refusal, and shows no reason", () => {
  const served = { ...base, status: "200", error: "", refusal: "no-rule" };
  assert.equal(refused(served), false);
  assert.equal(outcome(served), "OK");
  assert.equal(facts(served)["Why refused"], undefined);
  assert.equal(refused({ ...served, status: "403" }), true);
  assert.equal(refused({ ...served, error: "authorization denied for tool" }), true);
});

test("a 429 names the Budget limit; a 429 of a model provider stays a failure", () => {
  const c = { ...base, status: "429", error: "rate limit exceeded", limit: "user:requests:day", limitGroup: "eng" };
  assert.equal(facts(c)["Which limit"], "The person's requests limit per day (group eng)");
  assert.equal(facts({ ...c, limit: "group:dollars:day,user:dollars:day", limitGroup: "eng,ops" })["Which limit"], "The group's dollars limit per day or The person's dollars limit per day (group eng,ops)");
  assert.equal(refused({ ...base, status: "429", error: "", limit: "group:requests:minute" }), true);
  assert.equal(refused({ ...base, status: "429", error: "overloaded" }), false);
  assert.equal(failed({ ...base, status: "429", error: "overloaded" }), true);
});

test("an invalid key shows its prefix, and the agent when a stop deleted the key; a valid key shows neither", () => {
  const c = { ...base, identity: "invalid key", email: "", status: "403", refusal: "invalid-key", keyPrefix: "ambit_Ab12", keyAgent: "grok-bot" };
  assert.equal(facts(c)["The key"], "starts with ambit_Ab12; probably a key of agent grok-bot that a stop deleted (the first 10 characters match, which is not proof)");
  assert.equal(facts({ ...c, keyAgent: undefined })["The key"], "starts with ambit_Ab12");
  assert.equal(facts({ ...c, identity: "key", keyPrefix: "" })["The key"], undefined);
});

test("masked personal data: the panel says how many places and that the data is not recorded; no masking, no line", () => {
  assert.equal(facts({ ...base, method: "tools/call", masking: { count: 3 } })["Personal data masked"], "3 places in the result (the data is not recorded)");
  assert.equal(facts({ ...base, method: "tools/call", masking: { count: 1 } })["Personal data masked"], "1 place in the result (the data is not recorded)");
  assert.equal(facts({ ...base, method: "tools/call" })["Personal data masked"], undefined);
});

test("a guard refusal is refused by policy; a withheld result is a failed call with the guard's reason", () => {
  const deny = { ...base, route: "ambit/mcp", method: "tools/call", tool: "echo", status: "200", error: "mcp: mcpGuardrails rejected: rule args-echo: argument message must not contain secret" };
  assert.equal(outcome(deny), "Refused by policy");
  const w = { ...base, route: "ambit/mcp", method: "tools/call", tool: "get_customer", status: "200", error: "MCP error -32603", withheld: { reason: "masking-failed" } };
  assert.equal(outcome(w), "Failed");
  assert.match(facts(w)["Result withheld by the guard"], /check for personal data failed/);
  assert.equal(facts({ ...w, withheld: undefined })["Result withheld by the guard"], undefined);
  // any JSON-RPC error of an MCP server is a failed call (before 0.7.0 it counted as OK)
  assert.equal(outcome({ ...w, error: "MCP error -32602", withheld: undefined }), "Failed");
  // a result that the injection check refused has the code -32001 (permission denied): refused; the guard's text is matched from the start
  assert.equal(outcome({ ...w, error: "MCP error -32001", withheld: { reason: "injection-rejected" } }), "Refused by policy");
  assert.equal(outcome({ ...deny, error: "upstream said: mcpGuardrails rejected: not the guard" }), "Failed");
});

test("exactTime: the time to the nanosecond, short times padded; the Time fact of a call with no ID shows all of it (#555)", () => {
  assert.equal(exactTime("2026-12-04T09:58:00.123456789Z"), "2026-12-04 09:58:00.123456789");
  assert.equal(exactTime("2026-12-04T09:58:00.5Z"), "2026-12-04 09:58:00.500000000");
  assert.equal(exactTime("2026-12-04T09:58:00Z"), "2026-12-04 09:58:00.000000000");
  assert.equal(exactTime("2026-12-04T18:58:00.123456789+09:00"), "2026-12-04 09:58:00.123456789"); // an offset is turned to UTC, the fraction kept
  assert.equal(facts({ ...base, time: "2026-12-04T09:58:00.123456789Z" })["Time (UTC)"], "2026-12-04 09:58:00.123456789");
  assert.equal(facts({ ...base, time: "2026-12-04T09:58:00.123456789Z", callId: "abc" })["Time (UTC)"], "2026-12-04 09:58:00");
});
