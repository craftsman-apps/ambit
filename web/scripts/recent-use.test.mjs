// Recent use (issue 480): the days, the facts and the tool rows. Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { answerDays, auditSearch, modelFacts, msToNextUtcDay, sameMoment, settleTotals, toolRows, usageTableMissing, usd, utcDay } from "../src/lib/recent-use.ts";

const fig = (o = {}) => ({ requests: 0, refused: 0, failed: 0, inputTokens: 0, outputTokens: 0, unpricedTokens: 0, ...o });

test("answerDays: the days of an answer, the end not included, as Audit's From and To", () => {
  assert.deepEqual(answerDays("2026-11-28T00:00:00Z", "2026-12-05T00:00:00Z"), { from: "2026-11-28", to: "2026-12-04" });
  assert.deepEqual(answerDays("2026-12-28T00:00:00Z", "2027-01-04T00:00:00Z"), { from: "2026-12-28", to: "2027-01-03" }); // across a year
});

test("auditSearch: the filter and the days", () => {
  assert.deepEqual(auditSearch({ model: "gpt-4o" }, { from: "2026-11-28", to: "2026-12-04" }), { model: "gpt-4o", from: "2026-11-28", to: "2026-12-04" });
});

test("modelFacts: calls with refused and failed, tokens, cost; no calls; no price", () => {
  assert.deepEqual(modelFacts(fig({ requests: 1200, refused: 3, failed: 1, inputTokens: 5000, outputTokens: 2000, cost: 0.5 })),
    [["Calls", "1,200 (3 refused, 1 failed)"], ["Tokens", "5,000 in / 2,000 out"], ["Estimated cost", "$0.50"]]);
  assert.deepEqual(modelFacts(fig()), [["Calls", "No calls"]]);
  assert.deepEqual(modelFacts(fig({ requests: 4, inputTokens: 10, outputTokens: 5, unpricedTokens: 15 })).at(-1), ["Estimated cost", "Not known: the model has no price (15 tokens)"]);
  assert.equal(modelFacts(fig({ requests: 4, inputTokens: 10, cost: 0.000048, unpricedTokens: 3 })).at(-1)[1], "$0.000048 (3 tokens have no price and are not in it)");
  assert.equal(usd(0), "$0.00");
});

test("toolRows: a call with no tool name is told as a row, so the total equals Audit's", () => {
  const rows = [{ name: "create_issue", server: "github", ...fig({ requests: 5, refused: 1 }) }, { name: "list_issues", server: "github", ...fig({ requests: 3 }) }];
  const out = toolRows(fig({ requests: 10, refused: 2, failed: 1 }), rows);
  assert.equal(out.length, 3);
  assert.deepEqual([out[2].name, out[2].requests, out[2].refused, out[2].failed], ["No tool name", 2, 1, 1]);
  assert.equal(toolRows(fig({ requests: 8, refused: 1 }), rows).length, 2); // nothing left over: no extra row
});

test("utcDay and msToNextUtcDay: the key changes at midnight UTC, whatever the local zone", () => {
  assert.equal(utcDay(new Date("2026-12-05T23:59:59.500Z")), "2026-12-05");
  assert.equal(utcDay(new Date("2026-12-06T00:00:00Z")), "2026-12-06");
  assert.equal(msToNextUtcDay(new Date("2026-12-05T23:59:50Z")), 11_000); // 10 s to midnight and 1 s more
  assert.equal(msToNextUtcDay(new Date("2026-12-05T00:00:00Z")), 86_401_000);
  assert.equal(msToNextUtcDay(new Date("2026-12-31T12:00:00Z")), 12 * 3600_000 + 1000); // across a year
});

test("sameMoment: the summary read before and after the rows is the same only when nothing came in between", () => {
  const a = { from: "2026-11-28T00:00:00Z", to: "2026-12-05T00:00:00Z", totals: fig({ requests: 10, refused: 2, failed: 1 }) };
  assert.equal(sameMoment(a, { ...a, totals: { ...a.totals, inputTokens: 5 } }), true); // tokens do not decide
  assert.equal(sameMoment(a, { ...a, totals: fig({ requests: 11, refused: 2, failed: 1 }) }), false); // a call came in
  assert.equal(sameMoment(a, { ...a, totals: fig({ requests: 10, refused: 3, failed: 1 }) }), false); // a refused one
  assert.equal(sameMoment(a, { ...a, from: "2026-11-29T00:00:00Z", to: "2026-12-06T00:00:00Z" }), false); // midnight UTC passed
});

test("settleTotals: after the last try the total is never below its rows", () => {
  const rows = [{ name: "a", ...fig({ requests: 5, refused: 1 }) }, { name: "b", ...fig({ requests: 3 }) }];
  const t = settleTotals(fig({ requests: 7, refused: 0, failed: 2 }), rows);
  assert.deepEqual([t.requests, t.refused, t.failed], [8, 1, 2]);
  assert.equal(toolRows(t, rows).length, 2, "after settling there is no wrong 'No tool name' row");
});

test("usageTableMissing: only the API's 503 for the missing table; another 503 is a failed read", () => {
  const e = (status, message) => Object.assign(new Error(message), { status });
  assert.equal(usageTableMissing(e(503, "The usage summary table does not exist yet (the console creates it after the collector has created otel_logs).")), true);
  assert.equal(usageTableMissing(e(503, "upstream connect error")), false);
  assert.equal(usageTableMissing(e(502, "The usage summary table does not exist yet")), false);
  assert.equal(usageTableMissing(undefined), false);
});
