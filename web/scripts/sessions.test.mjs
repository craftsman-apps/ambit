// The pure rules of the Sessions and Replay pages (0.8.0, P3): number-to-bar scales, the address, the words of a step.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  barPercent, logPercent, stripWeight, strip, readList, listSearch, readReplay, decodeValue, sinceStart, length, took, matches, counts, outcomeWords, refusalWords,
  guardBadges, valueLabel, sourceWords, replayParams, range, programName, whoWords, readCard, guardWords, BUCKETS, stepKeys, listQuery, csvQuery, spanDays,
} from "../src/lib/sessions.ts";

const step = (o = {}) => ({ time: "2026-12-07T09:14:02.000000000Z", kind: "llm", outcome: "ok", refusal: "", limit: "", status: "200", mcpErrorCode: 0, promptGuard: "", durationMs: 100, inputTokens: 0, outputTokens: 0,
  server: "", tool: "", model: "m", requestBytes: 0, callId: "", ...o });

test("barPercent: zero, one, the maximum, all equal, and a maximum that is zero", () => {
  assert.equal(barPercent(0, 52), 0);
  assert.equal(barPercent(1, 52), (1 / 52) * 100); // never zero: the CSS gives it a minimum width
  assert.ok(barPercent(1, 52) > 0);
  assert.equal(barPercent(52, 52), 100);
  assert.equal(barPercent(7, 7), 100); // all sessions equal: every bar is full
  assert.equal(barPercent(60, 52), 100); // never wider than the bar
  assert.equal(barPercent(5, 0), 0);
  assert.equal(barPercent(-3, 10), 0);
  assert.equal(barPercent(NaN, 10), 0);
});
test("logPercent: a 3 ms step and a 3 s step both stay visible; zero stays empty", () => {
  assert.equal(logPercent(0, 3000), 0);
  assert.equal(logPercent(3000, 3000), 100);
  assert.ok(logPercent(3, 3000) > 10 && logPercent(3, 3000) < 30);
  assert.ok(logPercent(300, 3000) > logPercent(30, 3000));
});
test("stripWeight: 1 for the shortest step, 4 for the longest, 2.5 when all are equal", () => {
  assert.equal(stripWeight(3, 3, 3400), 1);
  assert.ok(Math.abs(stripWeight(3400, 3, 3400) - 4) < 1e-9);
  assert.equal(stripWeight(50, 50, 50), 2.5);
  assert.equal(stripWeight(0, 3, 3400), 1);
});
test("strip: one segment for each step up to the maximum, runs of steps above it; refused outranks failed", () => {
  const few = [step(), step({ kind: "mcp", outcome: "refused" }), step({ outcome: "failed" })];
  assert.deepEqual(strip(few).map((s) => s.tone), ["model", "bad", "warn"]);
  const many = Array.from({ length: 1000 }, (_, i) => step({ outcome: i === 5 ? "failed" : i === 6 ? "refused" : "ok" }));
  const segs = strip(many, 100);
  assert.ok(segs.length <= 100);
  assert.equal(segs[0].tone, "bad"); // steps 0 to 9 hold a refused and a failed step
  assert.equal(segs.reduce((n, s) => n + (s.to - s.from + 1), 0), 1000);
  assert.deepEqual(strip([]), []);
});

test("readList: the defaults, a good address, and every bad part dropped with a note", () => {
  assert.deepEqual(readList({}), { state: { period: "24h", by: "agent-run", outcome: "any", q: "", page: 1, server: "", tool: "", model: "", reason: "", from: "", to: "" }, notes: [] });
  const ok = readList({ period: "7d", by: "person", outcome: "refused", q: "release-bot", page: "3" });
  assert.deepEqual(ok.state, { period: "7d", by: "person", outcome: "refused", q: "release-bot", page: 3, server: "", tool: "", model: "", reason: "", from: "", to: "" });
  assert.deepEqual(listSearch(ok.state), { period: "7d", by: "person", outcome: "refused", q: "release-bot", page: "3", server: undefined, tool: undefined, model: undefined, reason: undefined, from: undefined, to: undefined });
  const bad = readList({ period: "1y", by: "nope", outcome: "x", page: "0" });
  assert.equal(bad.notes.length, 4);
  assert.equal(bad.state.period, "24h");
  assert.deepEqual(listSearch(readList({}).state), { period: undefined, by: undefined, outcome: undefined, q: undefined, page: undefined, server: undefined, tool: undefined, model: undefined, reason: undefined, from: undefined, to: undefined });
});
test("readList: a key in the search text is never kept; provider, server and tool cover 7 days at most", () => {
  const k = readList({ q: "ambit_abcdefghijklmnop" });
  assert.equal(k.state.q, "");
  assert.match(k.notes[0], /key value/);
  const w = readList({ by: "server", period: "30d" });
  assert.equal(w.state.period, "7d");
  assert.equal(w.notes.length, 1);
  assert.equal(readList({ q: "x".repeat(201) }).state.q, "");
});

test("readReplay: a value with + @ / and Unicode is one safe segment; the empty value is _; a key is refused", () => {
  const value = "dév+bot@corp.example/ä-日本語";
  const seg = Buffer.from(value, "utf8").toString("base64url");
  const r = readReplay("person", seg, "2026-12-07T09:14:02.000123456Z");
  assert.equal(r.replay.value, value);
  assert.equal(decodeValue("_"), "");
  assert.equal(readReplay("agent-run", "_", "2026-12-07T09:14:02Z").replay.value, "");
  const key = Buffer.from("ambit_abcdefghijklmnopqrstuvwx", "utf8").toString("base64url");
  assert.match(readReplay("key", key, "2026-12-07T09:14:02.000000000Z").problem, /key value/);
  assert.ok(readReplay("key", Buffer.from("abcdefghij23").toString("base64url"), "2026-12-07T09:14:02.000000000Z").replay); // a key ID is allowed
  assert.ok(readReplay("nope", seg, "2026-12-07T09:14:02Z").problem);
  assert.ok(readReplay("person", seg, "yesterday").problem);
  assert.ok(readReplay("person", "a b!", "2026-12-07T09:14:02Z").problem);
  assert.equal(decodeValue("/////"), undefined);
});
test("replayParams splits the address the API gave", () => {
  assert.deepEqual(replayParams("/api/sessions/agent-run/cmVsZWFzZS1ib3Q/2026-12-07T09:14:02.000000000Z"), { group: "agent-run", value: "cmVsZWFzZS1ib3Q", start: "2026-12-07T09:14:02.000000000Z" });
});

test("times and lengths in plain words", () => {
  assert.equal(sinceStart("2026-12-07T09:14:05.000000000Z", "2026-12-07T09:14:02.000000000Z"), "+00:03");
  assert.equal(sinceStart("2026-12-07T09:13:42.000000000Z", "2026-12-07T09:14:02.000000000Z"), "-00:20");
  assert.equal(sinceStart("2026-12-07T10:15:02.000000000Z", "2026-12-07T09:14:02.000000000Z"), "+01:01:00");
  assert.equal(length(37 * 60_000 + 35_000), "37 min 35 s");
  assert.equal(length(11 * 60_000), "11 min");
  assert.equal(length(2 * 3600_000 + 5 * 60_000), "2 h 5 min");
  assert.equal(length(0), "0 s");
  assert.equal(took(410), "410 ms");
  assert.equal(took(2400), "2.4 s");
  assert.equal(took(37_000), "37 s");
  assert.equal(range("2026-12-07T09:14:02.000000000Z", "2026-12-08T01:00:00.000000000Z"), "2026-12-07 09:14:02 → 2026-12-08 01:00:00");
  assert.equal(sourceWords("client"), "Client session");
  assert.equal(sourceWords("mcp"), "MCP session");
  assert.equal(sourceWords(""), "30-minute gap");
  assert.equal(valueLabel("agent", ""), "No agent");
  assert.equal(valueLabel("tool", " · "), "No tool");
  assert.equal(valueLabel("agent-run", "release-bot"), "release-bot");
});

test("the filters of the replay hide the right steps", () => {
  const steps = [step(), step({ kind: "mcp" }), step({ kind: "mcp", outcome: "refused", refusal: "no-rule" }), step({ guard: { masking: { count: 2 } } }), step({ promptGuard: "mask" }), step({ promptGuard: "allow" })];
  assert.deepEqual(counts(steps), { all: 6, model: 4, tools: 2, refused: 1, guard: 2 });
  assert.equal(steps.filter((s) => matches("guard", s)).length, 2);
  assert.equal(steps.filter((s) => matches("refused", s)).length, 1);
  assert.equal(steps.filter((s) => matches("all", s)).length, 6);
});
test("a refused step has its reason in words; a failed one its error; the guard has badges", () => {
  assert.equal(outcomeWords(step({ outcome: "refused", status: "403" })), "Refused · 403");
  assert.equal(outcomeWords(step({ outcome: "failed", mcpErrorCode: -32603 })), "Failed · MCP error -32603");
  assert.equal(outcomeWords(step()), "OK");
  assert.match(refusalWords(step({ outcome: "refused", refusal: "no-rule" })), /No access rule/);
  assert.match(refusalWords(step({ outcome: "refused", limit: "group:dollars:day" })), /group's dollars limit per day/);
  assert.equal(refusalWords(step()), undefined);
  assert.deepEqual(guardBadges(step({ promptGuard: "mask", guard: { masking: { count: 2 }, withheld: { reason: "masking-failed" } } })), ["prompt guard: masked text in it", "2 masked", "withheld: masking-failed"]);
});
test("the words of a refusal, a limit and the guard are the Audit page's words (one source: audit-call.ts)", () => {
  assert.equal(refusalWords(step({ outcome: "refused", limit: "user:requests:minute" })), "The person's requests limit per minute was reached");
  assert.equal(refusalWords(step({ outcome: "refused", limit: "group:dollars:day,user:dollars:day" })), "The group's dollars limit per day or The person's dollars limit per day was reached");
  assert.deepEqual(guardBadges(step({ guard: { injection: { action: "rejected", rules: [] } } })), ["injection refused"]);
  assert.deepEqual(guardBadges(step({ guard: { injection: { action: "found", rules: [] } } })), ["injection found"]);
  assert.deepEqual(guardBadges(step({ promptGuard: "reject" })), ["prompt guard: refused the request"]);
  assert.deepEqual(guardBadges(step({ promptGuard: "audit" })), ["prompt guard: would have refused it (audit-only mode)"]);
  assert.deepEqual(guardBadges(step({ promptGuard: "strange" })), ["prompt guard: strange"]); // a word the page does not know is shown as it came
  assert.deepEqual(guardBadges(step({ promptGuard: "constructor", guard: { injection: { action: "toString", rules: [] } } })), ["prompt guard: constructor", "injection toString"]); // names of Object are not words
  assert.deepEqual(guardBadges(step({ promptGuard: "allow" })), []);
});
test("stepKeys: one stable key for each step; the same step has the same key when the filter or the switch changes the list", () => {
  const a = step({ time: "2026-12-07T09:14:02.000000001Z", callId: "c_1" }), b = step({ time: "2026-12-07T09:14:02.000000002Z", callId: "c_2" });
  const twin1 = step({ time: "2026-12-07T09:14:03.000000000Z" }), twin2 = step({ time: "2026-12-07T09:14:03.000000000Z" }); // no call ID, same time: still two keys
  const all = [a, twin1, b, twin2];
  const k = stepKeys(all);
  assert.equal(new Set(k).size, 4);
  assert.deepEqual(stepKeys([a, b]).map((x, i) => x === k[[0, 2][i]]), [true, true]); // a filtered list: the keys of a and b do not move
  assert.deepEqual(stepKeys([b, a]), [k[2], k[0]]);
  assert.deepEqual(stepKeys([]), []);
});

// ---- The card fields (the list answer of 0.8.0 P3) ----

test("sourceWords names the client program only from the fixed list; any other text is not shown", () => {
  assert.equal(sourceWords("client", "claude-code"), "Claude Code session");
  assert.equal(sourceWords("client", "codex"), "Codex session");
  assert.equal(sourceWords("client", "opencode"), "opencode session");
  assert.equal(sourceWords("client", ""), "Client session");
  assert.equal(sourceWords("client"), "Client session");
  assert.equal(sourceWords("client", "<img src=x onerror=alert(1)>"), "Client session");
  assert.equal(sourceWords("client", "__proto__"), "Client session");
  assert.equal(sourceWords("client", "toString"), "Client session");
  assert.equal(sourceWords("mcp", "codex"), "MCP session"); // the program is told only for a client session
  assert.equal(sourceWords("", "codex"), "30-minute gap");
  assert.equal(programName("codex"), "Codex");
  assert.equal(programName("constructor"), "");
});

test("whoWords: an agent says whom it acts for; others keep their kind", () => {
  assert.equal(whoWords({ actorKind: "agent", agentMode: "itself", person: "" }), "Agent (acts as itself)");
  assert.equal(whoWords({ actorKind: "agent", agentMode: "person", person: "dev.017@corp.example" }), "Agent for dev.017@corp.example");
  assert.equal(whoWords({ actorKind: "agent", agentMode: "person", person: "" }), "Agent for a person");
  assert.equal(whoWords({ actorKind: "agent", agentMode: "", person: "" }), "Agent");
  assert.equal(whoWords({ actorKind: "agent" }), "Agent");
  assert.equal(whoWords({ actorKind: "person", agentMode: "itself", person: "x" }), "Person");
  assert.equal(whoWords({ actorKind: "key" }), "Key");
  assert.equal(whoWords({ actorKind: "none" }), "Unknown caller");
});

test("readCard: an answer without the card fields gives empty values, never a missing number", () => {
  const old = readCard({ tokens: 10 });
  assert.deepEqual(old, { input: 0, output: 0, split: false, ingress: "", guard: null, calls: null }); // no guard counts: not "no guard action"
  const full = readCard({ inputTokens: 1200, outputTokens: 34, ingress: "public", guard: { masked: 1, withheld: 0, injection: 2, compressed: 0 }, calls: [4, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1] });
  assert.equal(full.split, true); assert.equal(full.input, 1200); assert.equal(full.ingress, "public"); assert.equal(full.calls.length, BUCKETS);
  assert.equal(readCard({ ingress: "elsewhere" }).ingress, ""); // only the two entrances
  assert.equal(readCard({ calls: [1, 2, 3] }).calls, null); // not 12 counts: no chart
  assert.deepEqual(readCard({ calls: [1, -2, "x", ...Array(9).fill(0)] }).calls.slice(0, 3), [1, 0, 0]);
});

test("guardWords: nothing for counts that were not sent, one phrase for each kind that acted, with the count and the word 'call'", () => {
  assert.deepEqual(guardWords(null), []);
  assert.deepEqual(guardWords({ masked: 0, withheld: 0, injection: 0, compressed: 0 }), []);
  assert.deepEqual(guardWords({ masked: 1, withheld: 3, injection: 1, compressed: 1200 }),
    ["1 call masked", "3 calls withheld", "1 call with an injection found", "1,200 calls compressed"]);
});

// A card row opens the list with the step filter and the days the card counted (0.8.0, P4).
test("readList: the step filter and the days of a card row are kept, and a bad part is dropped with a note", () => {
  const ok = readList({ outcome: "refused", server: "linear", tool: "create_issue", reason: "no-rule", from: "2026-12-04", to: "2026-12-11" });
  assert.deepEqual(ok.notes, []);
  assert.equal(ok.state.server, "linear"); assert.equal(ok.state.tool, "create_issue"); assert.equal(ok.state.reason, "no-rule");
  assert.equal(ok.state.from, "2026-12-04"); assert.equal(ok.state.to, "2026-12-11");
  assert.deepEqual(listSearch(ok.state), { period: undefined, by: undefined, outcome: "refused", q: undefined, page: undefined, server: "linear", tool: "create_issue", model: undefined, reason: "no-rule", from: "2026-12-04", to: "2026-12-11" });
  assert.equal(readList({ reason: "none" }).state.reason, "none");
  for (const bad of [{ reason: "No Rule" }, { reason: "a_b" }, { tool: "ambit_abcdefghijklmnop" }, { model: "x".repeat(201) }, { tool: "a\nb" }]) {
    const r = readList(bad);
    assert.equal(r.notes.length, 1, JSON.stringify(bad));
    assert.deepEqual([r.state.reason, r.state.tool, r.state.model], ["", "", ""]);
  }
  // days: both, in order, real dates; else the period is used and the page says so
  for (const bad of [{ from: "2026-12-04" }, { to: "2026-12-04" }, { from: "2026-12-11", to: "2026-12-04" }, { from: "yesterday", to: "today" }, { from: "2026-12-04", to: "2026-12-04" }]) {
    const r = readList(bad);
    assert.equal(r.notes.length, 1, JSON.stringify(bad));
    assert.deepEqual([r.state.from, r.state.to], ["", ""]);
  }
  assert.equal(spanDays("2026-12-04", "2026-12-11"), 7);
  // provider, server and tool cover 7 days at most: 8 days of a card are dropped with a note
  const w = readList({ by: "tool", from: "2026-12-01", to: "2026-12-09" });
  assert.equal(w.state.from, ""); assert.equal(w.notes.length, 1);
});

test("listQuery and csvQuery: the days replace the period, the step filter is sent, and a list without them keeps its request", () => {
  const plain = readList({}).state;
  assert.equal(listQuery(plain), "period=24h&by=agent-run&outcome=any&limit=50&offset=0");
  const row = readList({ outcome: "failed", server: "github", tool: "create_pull_request", from: "2026-12-04", to: "2026-12-11" }).state;
  assert.equal(listQuery(row), "by=agent-run&outcome=failed&limit=50&offset=0&from=2026-12-04&to=2026-12-11&server=github&tool=create_pull_request");
  assert.equal(csvQuery(row), "by=agent-run&outcome=failed&format=csv&from=2026-12-04&to=2026-12-11&server=github&tool=create_pull_request");
  assert.ok(!listQuery(row).includes("period="));
});
