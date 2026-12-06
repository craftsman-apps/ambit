// The agents page helpers (docs/agents.md). Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { lastUseByAgent, NAME_RE, parseRanges, PLATFORM_RE, platformText, scopeSummary, toggleScope } from "../src/lib/agents.ts";

test("scopeSummary: an empty scope says none; servers and tools are counted", () => {
  assert.equal(scopeSummary([]), "none");
  assert.equal(scopeSummary(["crm"]), "1 server");
  assert.equal(scopeSummary(["crm", "wiki", "jira/create_issue"]), "2 servers, 1 tool");
  assert.equal(scopeSummary(["jira/create_issue", "jira/get_issue"]), "2 tools");
});

test("toggleScope: a whole server replaces its tools; a tool is added and removed", () => {
  assert.deepEqual(toggleScope([], "crm"), ["crm"]);
  assert.deepEqual(toggleScope(["crm/read_contact", "wiki"], "crm"), ["wiki", "crm"]);
  assert.deepEqual(toggleScope(["crm"], "crm"), []);
  assert.deepEqual(toggleScope(["wiki"], "crm/read_contact"), ["wiki", "crm/read_contact"]);
  assert.deepEqual(toggleScope(["crm/read_contact", "crm/list"], "crm/list"), ["crm/read_contact"]);
});

test("parseRanges: lines, commas and spaces; empty text gives none", () => {
  assert.deepEqual(parseRanges(""), []);
  assert.deepEqual(parseRanges("203.0.113.0/24\n2001:db8::/32"), ["203.0.113.0/24", "2001:db8::/32"]);
  assert.deepEqual(parseRanges(" 10.0.0.0/8, 192.0.2.0/24 "), ["10.0.0.0/8", "192.0.2.0/24"]);
});

test("lastUseByAgent: the newest key use per agent; keys without an agent or a use are skipped", () => {
  const m = lastUseByAgent([
    { agent: "a", lastUsed: "2026-11-20T10:00:00Z" }, { agent: "a", lastUsed: "2026-11-22T10:00:00Z" }, { agent: "a", lastUsed: null },
    { agent: "b", lastUsed: null }, { lastUsed: "2026-11-25T10:00:00Z" },
  ]);
  assert.equal(m.get("a"), "2026-11-22T10:00:00Z");
  assert.equal(m.has("b"), false);
  assert.equal(m.size, 1);
});

test("lastUseByAgent: times with different offsets are compared as instants, not as text (#574)", () => {
  // 12:00 at +09:00 is 03:00 UTC, earlier than 10:00 UTC, though "2026-11-22T12:00..." sorts after "2026-11-22T10:00..." as text
  const m = lastUseByAgent([{ agent: "a", lastUsed: "2026-11-22T10:00:00Z" }, { agent: "a", lastUsed: "2026-11-22T12:00:00+09:00" }]);
  assert.equal(m.get("a"), "2026-11-22T10:00:00Z");
  const n = lastUseByAgent([{ agent: "a", lastUsed: "2026-11-22T12:00:00+09:00" }, { agent: "a", lastUsed: "2026-11-22T04:00:00Z" }]);
  assert.equal(n.get("a"), "2026-11-22T04:00:00Z");
});

test("platform and name checks follow the console's patterns", () => {
  assert.equal(platformText("claude-ai"), "Claude.ai");
  assert.equal(platformText("my-bot"), "my-bot");
  assert.ok(PLATFORM_RE.test("grok") && PLATFORM_RE.test("a.b_c-1") && !PLATFORM_RE.test("Grok") && !PLATFORM_RE.test("-x") && !PLATFORM_RE.test("a".repeat(41)));
  assert.ok(NAME_RE.test("nightly-report") && !NAME_RE.test("Nightly") && !NAME_RE.test("-a") && !NAME_RE.test("a-"));
});

import { secondsBetween, toggleName, utcTime } from "../src/lib/agents.ts";
const agent = (o) => ({ name: "a", displayName: "A", owner: "u@example.com", mode: "person", platform: "grok", scope: [], connectionConsent: [], state: "active", rev: 1, created: "", createdBy: "", manageable: true, ...o });

test("utcTime and secondsBetween", () => {
  assert.equal(utcTime("2026-11-26T09:15:02.500Z"), "2026-11-26 09:15:02 UTC");
  assert.equal(secondsBetween("2026-11-26T09:00:00Z", "2026-11-26T09:00:08.4Z"), 8);
  assert.equal(secondsBetween("2026-11-26T09:00:10Z", "2026-11-26T09:00:00Z"), 0);
});

test("toggleName adds and removes a connection name", () => {
  assert.deepEqual(toggleName([], "slack"), ["slack"]);
  assert.deepEqual(toggleName(["slack", "jira"], "slack"), ["jira"]);
});
