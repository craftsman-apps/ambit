// The pure rules of the capture pages (0.8.0, P6b): the values of a scope, the form's mistakes, the way to sign in again, a stored text.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  CaptureError, FORM_SENTENCES, cutSentence, formSentenceList, contentErrorWords, hoursWords, iso, left, notCapturing, parseUTC, parseValues, scopeWords, splitMasks, startBody, startProblems,
  stepUpHref, timeUsed, utcText, when,
} from "../src/lib/capture.ts";

const limits = { retentionHours: 168, maxRetentionHours: 720, maxWindowHours: 168, maxActiveWindows: 3, maxItemKB: 256, hourItems: 200, grantMinutes: 15, freshSeconds: 300, fileSteps: 2000, fileMB: 64 };
const NOW = Date.UTC(2026, 11, 7, 10, 0);
const form = (o = {}) => ({ kind: "people", values: "dev.042@corp.example", end: "2026-12-08 18:00", keepHours: "168", reason: "Case 4417", ...o });

test("the five sentences of P0 and the masking sentence are the words the owner approved", () => {
  assert.equal(formSentenceList(256).length, 5);
  assert.match(FORM_SENTENCES.agents, /person scope and a group scope also capture the calls of the person's agents/);
  assert.match(FORM_SENTENCES.model, /model that served the call, after a fallback/);
  assert.match(FORM_SENTENCES.time, /up to, but not including, the end/);
  assert.match(FORM_SENTENCES.time, /by its start time/);
  // The size comes from capture.maxItemBytes: 1Ki, 256Ki and 8Mi are 1, 256 and 8192 KB.
  for (const kb of [1, 256, 8192]) {
    assert.equal(cutSentence(kb), `An item over ${kb} KB is cut, and the text says where.`);
    assert.ok(formSentenceList(kb).includes(cutSentence(kb)));
  }
  assert.match(FORM_SENTENCES.result, /2 MiB is never captured/);
  assert.match(FORM_SENTENCES.masking, /^Masking finds patterns/);
});

test("parseValues: commas and lines, trimmed, no blanks, no repeats; a person's email is lower case", () => {
  assert.deepEqual(parseValues(" a , b\n\nc;a ", "groups"), ["a", "b", "c"]);
  assert.deepEqual(parseValues("Dev.042@Corp.example, dev.042@corp.example", "people"), ["dev.042@corp.example"]);
  assert.deepEqual(parseValues("GitHub", "servers"), ["GitHub"]); // only a person's email is folded
  assert.deepEqual(parseValues("  ,\n ", "groups"), []);
});

test("parseUTC: a time of the form, and nothing else", () => {
  assert.equal(parseUTC("2026-12-08 18:00"), Date.UTC(2026, 11, 8, 18, 0));
  assert.equal(parseUTC("2026-12-08T18:00"), Date.UTC(2026, 11, 8, 18, 0));
  assert.equal(parseUTC("2026-02-31 10:00"), null); // not March 3
  assert.equal(parseUTC("2026-12-08 25:00"), null);
  assert.equal(parseUTC("tomorrow"), null);
  assert.equal(parseUTC(""), null);
  assert.equal(utcText(Date.UTC(2026, 11, 8, 18, 0)), "2026-12-08 18:00");
  assert.equal(iso(Date.UTC(2026, 11, 8, 18, 0)), "2026-12-08T18:00:00Z");
});

test("startProblems: a good form has none", () => {
  assert.deepEqual(startProblems(form(), limits, NOW), []);
});

test("startProblems: empty, mixed-up and too many values", () => {
  assert.equal(startProblems(form({ values: "" }), limits, NOW)[0].field, "values");
  assert.equal(startProblems(form({ values: "" }), limits, NOW)[0].missing, true); // not typed yet: shown after a blur or a press
  const twenty = Array.from({ length: 20 }, (_, i) => `p${i}@c.example`).join(",");
  assert.deepEqual(startProblems(form({ values: twenty }), limits, NOW), []);
  assert.match(startProblems(form({ values: `${twenty},p20@c.example` }), limits, NOW)[0].message, /At most 20 values. You gave 21./);
  assert.match(startProblems(form({ values: "not an email" }), limits, NOW)[0].message, /email/);
  assert.deepEqual(startProblems(form({ kind: "groups", values: "eng" }), limits, NOW), []);
});

test("startProblems: the end must be a time, later than now, and at most the longest window", () => {
  assert.match(startProblems(form({ end: "" }), limits, NOW)[0].message, /Give the end time/);
  assert.match(startProblems(form({ end: "soon" }), limits, NOW)[0].message, /like 2026-12-08 18:00/);
  assert.match(startProblems(form({ end: "2026-12-07 10:00" }), limits, NOW)[0].message, /already past/); // exactly now is past
  assert.deepEqual(startProblems(form({ end: "2026-12-07 10:01" }), limits, NOW), []);
  assert.deepEqual(startProblems(form({ end: "2026-12-14 10:00" }), limits, NOW), []); // exactly the longest window
  assert.match(startProblems(form({ end: "2026-12-14 10:01" }), limits, NOW)[0].message, /at most 7 days long/);
});

test("startProblems: keep time and reason", () => {
  assert.match(startProblems(form({ keepHours: "" }), limits, NOW)[0].message, /Give the hours/);
  assert.match(startProblems(form({ keepHours: "0" }), limits, NOW)[0].message, /Give the hours/);
  assert.match(startProblems(form({ keepHours: "abc" }), limits, NOW)[0].message, /Give the hours/);
  assert.deepEqual(startProblems(form({ keepHours: "720" }), limits, NOW), []);
  assert.match(startProblems(form({ keepHours: "721" }), limits, NOW)[0].message, /at most 30 days/);
  assert.match(startProblems(form({ reason: "  " }), limits, NOW)[0].message, /Give the reason/);
  assert.deepEqual(startProblems(form({ reason: "x".repeat(200) }), limits, NOW), []);
  assert.match(startProblems(form({ reason: "x".repeat(201) }), limits, NOW)[0].message, /It has 201/);
  assert.match(startProblems(form({ reason: "one\ntwo" }), limits, NOW)[0].message, /one line/);
});

test("startBody: the scope kind, UTC end, hours and reason; no name", () => {
  const b = startBody(form({ values: "A@x.example, b@x.example", reason: "  Case 1  " }));
  assert.deepEqual(b, { scope: { people: ["a@x.example", "b@x.example"] }, end: "2026-12-08T18:00:00Z", retentionHours: 168, reason: "Case 1" });
  assert.ok(!("name" in b));
  assert.deepEqual(startBody(form({ kind: "servers", values: "github" })).scope, { servers: ["github"] });
});

test("stepUpHref: the return address is a path of this console, never another site", () => {
  assert.equal(stepUpHref("/settings/capture"), "/auth/login?stepup=1&return=%2Fsettings%2Fcapture");
  assert.equal(stepUpHref("/sessions/agent-run/cmVsZWFzZS1ib3Q/2026-12-07T09:14:05.007123456Z?all=0"), "/auth/login?stepup=1&return=%2Fsessions%2Fagent-run%2FcmVsZWFzZS1ib3Q%2F2026-12-07T09%3A14%3A05.007123456Z%3Fall%3D0");
  for (const bad of ["https://evil.example/", "//evil.example", "javascript:alert(1)", "\\evil", "", "/\\evil"]) assert.equal(stepUpHref(bad), "/auth/login?stepup=1&return=%2Fsettings%2Fcapture", bad);
});

test("splitMasks: the guard's masks are marked, every other character stays as it is", () => {
  assert.deepEqual(splitMasks("write to <EMAIL_ADDRESS> now"), [{ text: "write to ", mask: false }, { text: "<EMAIL_ADDRESS>", mask: true }, { text: " now", mask: false }]);
  assert.deepEqual(splitMasks("<script>x</script> <img src=x onerror=1>"), [{ text: "<script>x</script> <img src=x onerror=1>", mask: false }]);
  assert.deepEqual(splitMasks("<A>"), [{ text: "<A>", mask: false }]); // too short to be a mask
  assert.deepEqual(splitMasks(""), []);
  assert.equal(splitMasks("a <CREDIT_CARD><US_SSN> b").map((x) => x.text).join(""), "a <CREDIT_CARD><US_SSN> b"); // nothing is lost
});

test("contentErrorWords: a code gets words that say what to do; an unknown code keeps the server's words", () => {
  assert.match(contentErrorWords(new CaptureError("x", 403, "fresh-sign-in")), /sign-in of the last 5 minutes/);
  assert.match(contentErrorWords(new CaptureError("x", 403, "password-step")), /password again/);
  assert.match(contentErrorWords(new CaptureError("You have read 200 steps.", 429, "bulk-limit")), /^You have read 200 steps\. .*Sign in again/);
  assert.match(contentErrorWords(new CaptureError("2,001 steps.", 413, "too-large")), /2,001 steps\. Download one session at a time/);
  assert.match(contentErrorWords(new CaptureError("x", 503, "record-failed")), /Nothing was shown/);
  assert.equal(contentErrorWords(new CaptureError("Own words.", 400, "bad-request")), "Own words.");
  assert.equal(new CaptureError("x", 403, "fresh-sign-in").needsSignIn, true);
  assert.equal(new CaptureError("x", 403, "password-step").needsPassword, true);
  assert.equal(new CaptureError("x", 500, "fresh-sign-in").needsSignIn, false);
});

test("words of times and scopes", () => {
  assert.equal(when("2026-12-08T18:00:00Z"), "2026-12-08 18:00 UTC");
  assert.equal(when(""), "");
  assert.equal(hoursWords(1), "1 hour");
  assert.equal(hoursWords(24), "24 hours");
  assert.equal(hoursWords(168), "7 days");
  assert.equal(hoursWords(36), "36 hours");
  assert.equal(left(0), "none");
  assert.equal(left(30_000), "1 min");
  assert.equal(left(90 * 60_000), "1 h 30 min");
  assert.equal(left(1106 * 3_600_000), "46 days 2 h");
  assert.equal(scopeWords({ agents: ["release-bot"] }), "Agent release-bot");
  assert.equal(scopeWords({ people: ["a@x", "b@x"] }), "Person a@x, b@x");
  assert.equal(scopeWords({}), "No scope");
});

test("timeUsed: 0 before the start, 1 after the end, a share between", () => {
  const w = { start: "2026-12-07T09:00:00Z", end: "2026-12-07T11:00:00Z", state: "Active" };
  assert.equal(timeUsed(w, Date.UTC(2026, 11, 7, 8)), 0);
  assert.equal(timeUsed(w, Date.UTC(2026, 11, 7, 10)), 0.5);
  assert.equal(timeUsed(w, Date.UTC(2026, 11, 7, 12)), 1);
  assert.equal(timeUsed({ ...w, end: w.start }, Date.UTC(2026, 11, 7, 10)), 0);
});

test("an Active window with capturing=false is not capturing; a window without the field, or with true, is", () => {
  assert.equal(notCapturing({ state: "Active", capturing: false }), true);
  assert.equal(notCapturing({ state: "Active", capturing: true }), false);
  assert.equal(notCapturing({ state: "Active" }), false);
  assert.equal(notCapturing({ state: "Ended", capturing: false }), false);
});
