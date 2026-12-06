// The approval screen's text helpers (issue 668).
import { test } from "node:test";
import assert from "node:assert/strict";
import { fieldLabel, lineDiff, prettyJSON, showHidden } from "../src/lib/tool-diff.ts";

test("prettyJSON: a string is shown as its text; an object over lines; a number keeps its digits", () => {
  assert.deepEqual(prettyJSON(`"Create an issue\\nthen close it"`), ["Create an issue", "then close it"]);
  assert.deepEqual(prettyJSON(`{"a":{"b":[1,2]},"c":"x, {y}: z","d":{},"e":[]}`), [
    "{", `  "a": {`, `    "b": [`, "      1,", "      2", "    ]", "  },", `  "c": "x, {y}: z",`, `  "d": {},`, `  "e": []`, "}",
  ]);
  assert.ok(prettyJSON(`{"max":9007199254740993}`).includes(`  "max": 9007199254740993`));
  assert.deepEqual(prettyJSON(`"a \\"quoted\\" word"`), [`a "quoted" word`]);
  assert.deepEqual(prettyJSON("null"), ["null"]);
});

test("lineDiff: shows what was added and removed, and falls back to all-removed all-added when it is large", () => {
  assert.deepEqual(lineDiff(["a", "b", "c"], ["a", "x", "c", "d"]), [
    { kind: "same", text: "a" }, { kind: "del", text: "b" }, { kind: "add", text: "x" }, { kind: "same", text: "c" }, { kind: "add", text: "d" },
  ]);
  assert.deepEqual(lineDiff([], ["a"]), [{ kind: "add", text: "a" }]);
  assert.deepEqual(lineDiff(["a"], ["a"]), [{ kind: "same", text: "a" }]);
  assert.deepEqual(lineDiff(["a", "b"], ["a", "b"], 1), [{ kind: "del", text: "a" }, { kind: "del", text: "b" }, { kind: "add", text: "a" }, { kind: "add", text: "b" }]);
});

test("fieldLabel: plain names for the fields the approval covers", () => {
  assert.equal(fieldLabel("inputSchema"), "Input schema");
  assert.equal(fieldLabel("annotations.readOnlyHint"), "Annotation readOnlyHint");
  assert.equal(fieldLabel("description"), "Description");
});

test("prettyJSON: text that looks the same but differs is shown differently (zero-width and direction characters, null and the string null)", () => {
  assert.notDeepEqual(prettyJSON(`"Create issue"`), prettyJSON(`"Create\u200bissue"`));
  assert.deepEqual(prettyJSON(`"Create\u200bissue"`), ["Create\\u{200B}issue"]);
  assert.deepEqual(prettyJSON(`"a\u202eb"`), ["a\\u{202E}b"]);
  assert.deepEqual(prettyJSON(`{"description":"x\u200by"}`), ["{", `  "description": "x\\u{200B}y"`, "}"]); // raw characters inside a schema too
  assert.deepEqual(prettyJSON("null"), ["null"]);
  assert.deepEqual(prettyJSON(`"null"`), [`"null"`]);
  assert.deepEqual(prettyJSON(`""`), [`""`]);
  assert.deepEqual(prettyJSON(`" padded "`), [`" padded "`]);
  assert.deepEqual(prettyJSON(`"12"`), [`"12"`]);
  assert.equal(showHidden("tab\there"), "tab\there"); // a tab is plain
  assert.equal(showHidden("a\u{E0041}b"), "a\\u{E0041}b");
});
