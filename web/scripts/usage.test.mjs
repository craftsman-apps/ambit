// The Usage page's rules (issue #494). Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { apiQuery, auditSearchFor, change, filterProblem, modelSeries, readSearch, rowFilter, rowName, stackDays, tiles, toSearch } from "../src/lib/usage.ts";

const base = (o = {}) => ({ requests: 0, refused: 0, failed: 0, wouldRefuse: 0, inputTokens: 0, outputTokens: 0, cachedInputTokens: 0, durationMs: 0, unpricedTokens: 0, ...o });

test("readSearch: the default is 30 days with compare on; the address of the default is empty", () => {
  const st = readSearch({});
  assert.deepEqual(st.range, { kind: "preset", id: "30d" });
  assert.equal(st.compare, true);
  assert.deepEqual(toSearch(st), {});
});

test("readSearch and toSearch round trip: preset, custom period, filters, tabs, compare off", () => {
  const s = { from: "2026-12-01", to: "2026-12-03", compare: "false", who: "key", mcp: "tool", model: "gpt", key: "abcdefghijkl", outcome: "refused" };
  const st = readSearch(s);
  assert.deepEqual(st.range, { kind: "custom", from: "2026-12-01", to: "2026-12-03" });
  assert.equal(st.compare, false);
  assert.deepEqual(st.problems, []);
  assert.deepEqual(toSearch(st), s);
  assert.deepEqual(toSearch(readSearch({ period: "7d" })), { period: "7d" });
});

test("readSearch drops what is not valid and names it: bad dates, a pasted key, a key that is not an ID, a bad entrance", () => {
  assert.match(readSearch({ from: "2026-02-30", to: "2026-03-01" }).problems[0], /not a period/);
  assert.match(readSearch({ from: "2026-12-05", to: "2026-12-01" }).problems[0], /not a period/);
  assert.match(readSearch({ from: "2020-01-01", to: "2026-12-01" }).problems[0], /1,100 days/);
  assert.match(readSearch({ period: "90d" }).problems[0], /24h, 7d or 30d/);
  const st = readSearch({ model: "ambit_abcdefghijklmn", key: "notanid", ingress: "side", agent: "Bad Name", outcome: "nope" });
  assert.deepEqual(st.filters, {});
  assert.equal(st.problems.length, 5);
  assert.ok(st.problems.every((p) => !p.includes("ambit_abcdefghijklmn")), "a key value is never repeated");
});

test("filterProblem: the reason for each mistake; a valid value gives none", () => {
  assert.equal(filterProblem("model", "gpt"), "");
  assert.equal(filterProblem("model", ""), "Give a value.");
  assert.match(filterProblem("email", "ambit_abcdefghijklmn"), /never accepted/);
  assert.match(filterProblem("key", "x"), /key ID/);
  assert.equal(filterProblem("key", "abcdefghijkl"), "");
  assert.match(filterProblem("ingress", "x"), /private or public/);
  assert.match(filterProblem("identity", "admin"), /service account, a key or a sign-in token/);
  assert.equal(filterProblem("identity", "service-account"), "");
  assert.match(filterProblem("platform", "Bad Name"), /A platform has letters/);
  assert.equal(filterProblem("platform", "claude-code"), "");
  assert.match(filterProblem("model", "a".repeat(201)), /200 bytes/);
  assert.match(filterProblem("tool", "a\u0007b"), /control characters/);
  assert.match(filterProblem("tool", "a\u0085b"), /control characters/, "a C1 control character too");
  assert.equal(filterProblem("tool", "가".repeat(66)), "", "198 bytes");
  assert.match(filterProblem("tool", "가".repeat(67)), /200 bytes/, "201 bytes: the API refuses it");
});

test("apiQuery: a preset, or a custom period that ends the day after its last day; filters in a fixed order; compare only for the summary", () => {
  const st = readSearch({ period: "7d", outcome: "refused", model: "gpt" });
  assert.equal(apiQuery(st), "period=7d&model=gpt&outcome=refused");
  assert.equal(apiQuery(st, {}, true), "period=7d&model=gpt&outcome=refused&compare=true");
  assert.equal(apiQuery(st, { by: "tool", format: "csv" }), "period=7d&model=gpt&outcome=refused&by=tool&format=csv");
  assert.equal(apiQuery(readSearch({ from: "2026-12-01", to: "2026-12-03", compare: "false" }), {}, true), "from=2026-12-01&to=2026-12-04");
  assert.equal(apiQuery(readSearch({ from: "2026-12-30", to: "2026-12-31" })), "from=2026-12-30&to=2027-01-01");
});

test("identity and platform: the API says platform_declared; the address and Audit say platform; a bad value is dropped and named", () => {
  const st = readSearch({ period: "7d", identity: "jwt", platform: "opencode" });
  assert.equal(apiQuery(st), "period=7d&identity=jwt&platform_declared=opencode");
  assert.deepEqual(toSearch(st), { period: "7d", identity: "jwt", platform: "opencode" });
  assert.deepEqual(auditSearchFor(st, { from: "2026-12-01", to: "2026-12-07" }).search, { from: "2026-12-01", to: "2026-12-07", identity: "jwt", platform: "opencode" });
  const bad = readSearch({ identity: "root", platform: "Bad Name" });
  assert.deepEqual(bad.filters, {});
  assert.equal(bad.problems.length, 2);
});

test("auditSearchFor: the same period and filters under the Audit names, without the group; the answer's last day is included", () => {
  const st = readSearch({ group: "eng", agent: "bot", email: "a@example.com" });
  const r = auditSearchFor(st, { from: "2026-12-01", to: "2026-12-07" }, { model: "gpt" });
  assert.deepEqual(r.search, { from: "2026-12-01", to: "2026-12-07", email: "a@example.com", model: "gpt", agent: "bot" });
  assert.equal(r.groupLeftOut, true);
  assert.equal(auditSearchFor(readSearch({}), { from: "a", to: "b" }).groupLeftOut, false);
});

test("change: refused and errors are worse when up and better when down; everything else is neutral; no change and no base are quiet", () => {
  assert.equal(change(12, 10, "bad-when-up", "Refused").tone, "worse");
  assert.equal(change(5, 10, "bad-when-up", "Errors").tone, "better");
  assert.equal(change(12, 10, "neutral", "Requests").tone, "neutral");
  assert.equal(change(10, 10, "bad-when-up", "Refused").tone, "neutral");
  assert.equal(change(10, 10, "neutral", "Requests").text, "no change");
  assert.equal(change(5, 0, "neutral", "Requests"), undefined);
  assert.equal(change(5, undefined, "neutral", "Requests"), undefined);
  assert.equal(change(null, 5, "neutral", "Cost"), undefined);
  assert.equal(change(12, 10, "neutral", "Requests").sr, "Requests: up 20% from the previous period");
});

test("tiles: six, in order; cost with no priced model is 'No price', never $0; the share of unpriced tokens is stated", () => {
  const t = tiles(base({ requests: 1000, refused: 10, failed: 2, inputTokens: 8000, outputTokens: 2000, unpricedTokens: 2500, durationMs: 500_000, cost: 12.5 }));
  assert.deepEqual(t.map((x) => x.id), ["requests", "tokens", "cost", "refused", "errors", "time"]);
  assert.equal(t[0].value, "1,000");
  assert.equal(t[1].value, "10k");
  assert.equal(t[2].value, "$12.50");
  assert.equal(t[2].sub, "25% of tokens have no price");
  assert.equal(t[5].value, "500 ms");
  assert.equal(tiles(base({ requests: 5, inputTokens: 100, outputTokens: 100, unpricedTokens: 200 }))[2].value, "No price");
  assert.equal(tiles(base())[2].value, "–");
  assert.equal(tiles(base())[5].value, "–");
  assert.deepEqual(t.filter((x) => x.audit).map((x) => x.id), ["requests", "refused", "errors"]);
  assert.equal(tiles(base({ requests: 10, durationMs: 25_000 }))[5].value, "2.5 s");
});

test("modelSeries: the top five by requests, the rest as 'Other models'; an unpriced model is marked, also inside Other", () => {
  const rows = ["a", "b", "c", "d", "e", "f", "g"].map((model, i) => ({ day: "2026-12-01", model, ...base({ requests: 100 - i }) }));
  const s = modelSeries(rows, ["g"]);
  assert.deepEqual(s.map((x) => x.label), ["a", "b", "c", "d", "e", "Other models"]);
  assert.equal(s.at(-1).requests, 95 + 94);
  assert.equal(s.at(-1).unpriced, true);
  assert.equal(modelSeries(rows, ["a"])[0].unpriced, true);
  assert.deepEqual(modelSeries([], []), []);
});

test("stackDays: one entry for each day; model parts, MCP calls and the rest add up to the total; the previous period lines up by position", () => {
  const daily = [
    { day: "2026-12-01", kind: "llm", ...base({ requests: 10 }) }, { day: "2026-12-01", kind: "mcp", ...base({ requests: 5 }) },
    { day: "2026-12-01", kind: "other", ...base({ requests: 1 }) }, { day: "2026-12-03", kind: "llm", ...base({ requests: 2 }) },
  ];
  const models = [{ day: "2026-12-01", model: "a", ...base({ requests: 6 }) }, { day: "2026-12-01", model: "z", ...base({ requests: 3 }) }, { day: "2026-12-03", model: "a", ...base({ requests: 2 }) }];
  const series = modelSeries(models, []);
  const prev = { from: "2026-11-28", daily: [{ day: "2026-11-28", kind: "llm", ...base({ requests: 4 }) }] };
  const d = stackDays("2026-12-01", 3, daily, models, series, prev);
  assert.equal(d.length, 3);
  assert.deepEqual([d[0].total, d[0].mcp, d[0].rest, d[0].models.a, d[0].models.z, d[0].prev], [16, 5, 2, 6, 3, 4]);
  assert.deepEqual([d[1].total, d[1].mcp, d[1].rest, d[1].prev], [0, 0, 0, 0]); // a day with no rows is a slot of 0
  assert.equal(d[2].total, 2);
  assert.equal(stackDays("2026-12-01", 1, daily, models, series)[0].prev, undefined);
});

test("rowName and rowFilter: empty names are told in words; Other, unknown people and key values cannot be filters; the private entrance filters by private", () => {
  assert.equal(rowName("person", { name: "" }), "(no person)");
  assert.equal(rowName("ingress", { name: "" }), "private");
  assert.equal(rowName("model", { name: "x", other: true }), "Other");
  assert.equal(rowFilter("person", { name: "" }), undefined);
  assert.equal(rowFilter("ingress", { name: "" }), "private", "calls with no entrance are the private ones: ingress=private matches them (#545)");
  assert.equal(rowFilter("ingress", { name: "public" }), "public");
  assert.equal(rowFilter("person", { name: "abc-subject" }), undefined, "a token subject is not an email");
  assert.equal(rowFilter("person", { name: "a@example.com" }), "a@example.com");
  assert.equal(rowFilter("model", { name: "ambit_abcdefghijklmnop" }), undefined, "a key value never goes into an address");
  assert.equal(rowFilter("key", { name: "notanid" }), undefined);
  assert.equal(rowFilter("tool", { name: "create_issue" }), undefined, "a tool without its server could open the tool of every server");
  assert.equal(rowFilter("tool", { name: "create_issue", server: "jira" }), "create_issue");
  assert.equal(rowFilter("model", { name: "gpt" }), "gpt");
  assert.equal(rowFilter("model", { name: "Other", other: true }), undefined);
});

test("stackDays: a model called constructor or __proto__ is a model like any other", () => {
  const models = [{ day: "2026-12-01", model: "constructor", ...base({ requests: 4 }) }, { day: "2026-12-01", model: "__proto__", ...base({ requests: 3 }) }];
  const daily = [{ day: "2026-12-01", kind: "llm", ...base({ requests: 7 }) }];
  const d = stackDays("2026-12-01", 1, daily, models, modelSeries(models, []))[0];
  assert.equal(d.models.constructor, 4);
  assert.equal(d.models["__proto__"], 3);
  assert.equal(d.rest, 0);
});
