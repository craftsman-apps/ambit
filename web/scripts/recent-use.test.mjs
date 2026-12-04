// Recent use (issue 480): the days, the facts and the tool rows. Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { answerDays, auditSearch, modelFacts, toolRows, usd } from "../src/lib/recent-use.ts";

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
