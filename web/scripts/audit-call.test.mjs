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
