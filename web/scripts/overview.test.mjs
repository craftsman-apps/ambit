// The Overview's rules (issue #507): order, grouping into lines, the cap, status words, the chart's seven days, the setup
// list. Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ago, bars, lastDay, cardStatus, compact, nameList, risen, setupDone, setupSteps, sortItems, strip, totalItems, trend, unpricedShare } from "../src/lib/overview.ts";

const item = (kind, severity, count = 1, area = "models") => ({ kind, severity, area, section: "govern", path: "/x", count, names: Array.from({ length: count }, (_, i) => `n${i}`), line: kind, words: kind, cta: "Open" });

test("order: Fails now, Waits for you, Stops soon, Near limit; inside one severity the fixed kind order", () => {
  const got = sortItems([item("budget", "near"), item("key-own", "soon"), item("request", "waits"), item("rule", "fails"), item("model", "fails"), item("health", "fails"), item("server-tools", "waits")]);
  assert.deepEqual(got.map((i) => i.kind), ["health", "model", "rule", "server-tools", "request", "key-own", "budget"]);
});

test("a budget the gateway has no room for is in Fails now, after the servers and before the keys", () => {
  const got = sortItems([item("key-own", "soon"), item("budget-left-out", "fails", 1, "budgets"), item("budget", "near"), item("agent", "fails"), item("rule", "fails")]);
  assert.deepEqual(got.map((i) => i.kind), ["agent", "budget-left-out", "rule", "key-own", "budget"]);
});

test("counts are items, not lines", () => {
  assert.equal(totalItems([item("request", "waits", 4), item("model", "fails", 2), item("budget", "near", 1)]), 7);
});

test("nameList: up to 3 names, then 'and N more'", () => {
  assert.equal(nameList(["a"]), "a");
  assert.equal(nameList(["a", "b", "c"]), "a, b, c");
  assert.equal(nameList(["a", "b", "c", "d", "e"]), "a, b, c and 2 more");
});

test("strip: at most 5 lines; the rest is named by severity; Show all opens everything", () => {
  const items = sortItems([item("health", "fails"), item("model", "fails", 2), item("server", "fails"), item("request", "waits", 4), item("agent", "fails"), item("key-own", "soon"), item("budget", "near", 2)]);
  const s = strip(items, 5, false);
  assert.equal(s.shown.length, 5);
  assert.equal(s.hidden.length, 2);
  assert.equal(s.total, 12);
  assert.equal(s.hiddenWords, "1 Stops soon, 2 Near limit");
  assert.equal(strip(items, 5, true).shown.length, 7);
  assert.equal(strip(items, 5, true).hidden.length, 0);
});

test("strip: when only one line would be hidden it is shown; below 640 px the cap is 3", () => {
  const six = sortItems(["health", "model", "server", "agent", "connection", "rule"].map((k) => item(k, "fails")));
  assert.equal(strip(six, 5, false).shown.length, 6);
  assert.equal(strip(six, 3, false).shown.length, 3);
  const four = six.slice(0, 4);
  assert.equal(strip(four, 3, false).shown.length, 4);
  assert.equal(strip([], 5, false).shown.length, 0);
});

test("card status: Fails for a failing item, Check for any other, Empty when nothing exists, OK otherwise", () => {
  const items = [item("model", "fails", 1, "models"), item("request", "waits", 1, "servers"), item("budget", "near", 1, "budgets")];
  assert.equal(cardStatus(items, "models"), "Fails");
  assert.equal(cardStatus(items, "servers"), "Check");
  assert.equal(cardStatus(items, "budgets"), "Check");
  assert.equal(cardStatus(items, "health"), "OK");
  assert.equal(cardStatus(items, "health", true), "Empty");
  assert.equal(cardStatus(items, "models", true), "Fails"); // a problem beats Empty
  assert.equal(cardStatus([], "agents", false, true), "Check"); // a number that rose
});

test("risen: more than 25% above the 7 days before, and by at least 5", () => {
  assert.equal(risen(13, 10), false); // +3
  assert.equal(risen(16, 10), true);
  assert.equal(risen(12, 10), false); // +2
  assert.equal(risen(5, 0), true);
  assert.equal(risen(4, 0), false);
  assert.equal(risen(100, 90), false); // +11%
});

test("bars: seven days, oldest first, a day without a row is 0, kinds add up to the day", () => {
  const daily = [
    { day: "2026-12-03", kind: "llm", requests: 80, refused: 0, failed: 0 }, { day: "2026-12-03", kind: "mcp", requests: 20, refused: 0, failed: 0 },
    { day: "2026-12-05", kind: "llm", requests: 7, refused: 0, failed: 0 }, { day: "2026-11-20", kind: "llm", requests: 999, refused: 0, failed: 0 },
  ];
  const b = bars(daily, "2026-12-05");
  assert.deepEqual(b.map((d) => d.day), ["2026-11-29", "2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"]);
  assert.deepEqual(b.map((d) => d.total), [0, 0, 0, 0, 100, 0, 7]);
  assert.equal(b[4].llm + b[4].mcp, b[4].total);
  assert.deepEqual(b.map((d) => d.today), [false, false, false, false, false, false, true]);
  assert.equal(bars([], "2026-12-05").length, 7); // a new install keeps its seven slots
});

test("compact and trend", () => {
  assert.equal(compact(999), "999");
  assert.equal(compact(6600), "6.6k");
  assert.equal(compact(120000), "120k");
  assert.equal(compact(1200000), "1.2M");
  assert.equal(trend(112, 100), "▲ 12%");
  assert.equal(trend(92, 100), "▼ 8%");
  assert.equal(trend(100, 100), "no change");
  assert.equal(trend(5, 0), "");
  assert.equal(unpricedShare(120, 1000, 500), "8%");
  assert.equal(unpricedShare(0, 0, 0), "0%");
});

test("ago", () => {
  const now = new Date("2026-12-05T10:00:00Z");
  assert.equal(ago("2026-12-05T09:59:40Z", now), "just now");
  assert.equal(ago("2026-12-05T10:05:00Z", now), "just now"); // a clock ahead
  assert.equal(ago("2026-12-05T09:55:00Z", now), "5 min ago");
  assert.equal(ago("2026-12-05T07:00:00Z", now), "3 h ago");
  assert.equal(ago("2026-12-03T10:00:00Z", now), "2 days ago");
});

test("setup list: menu and Quick start order; it goes away when the steps that are not optional are done", () => {
  const fresh = setupSteps({ models: 0, rules: 0, servers: 0, calls: 0, signIn: false });
  assert.deepEqual(fresh.map((s) => s.id), ["model", "rule", "server", "call", "sign-in"]);
  assert.equal(setupDone(fresh, true), false);
  const done = setupSteps({ models: 1, rules: 1, servers: 0, calls: 3, signIn: true });
  assert.equal(setupDone(done, true), true); // the MCP server is optional
  const noCalls = setupSteps({ models: 1, rules: 1, servers: 0, calls: null, signIn: true });
  assert.equal(setupDone(noCalls, false), true); // no audit trail: the first call cannot be checked
  assert.equal(setupDone(noCalls, true), false);
});

test("lastDay: the summary's `to` is not included, so the last day is the day before", () => {
  assert.equal(lastDay("2026-12-06"), "2026-12-05");
  assert.equal(lastDay("2026-12-01"), "2026-11-30");
  assert.equal(lastDay("2027-01-01T00:00:00Z"), "2026-12-31");
});
