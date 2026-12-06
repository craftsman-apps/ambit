// The approval screen's text helpers (issue 668).
import { test } from "node:test";
import assert from "node:assert/strict";
import { collapseDiff, diffCounts, fieldLabel, lineDiff, prettyJSON, showHidden } from "../src/lib/tool-diff.ts";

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
  assert.deepEqual(lineDiff(["a", "b"], ["c", "d"], 1), [{ kind: "del", text: "a" }, { kind: "del", text: "b" }, { kind: "add", text: "c" }, { kind: "add", text: "d" }]);
  assert.deepEqual(lineDiff(["a", "b"], ["a", "b"], 1), [{ kind: "same", text: "a" }, { kind: "same", text: "b" }]); // nothing to compare is not "large"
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

test("lineDiff: the lines that both have at the start and the end are not compared, so a long text with one change is one change", () => {
  const was = Array.from({ length: 3000 }, (_, i) => `  "v${i}",`);
  const now = was.slice();
  now[1500] = `  "changed",`;
  const d = lineDiff(was, now, 100); // far below the size where the full comparison would run
  assert.deepEqual(diffCounts(d), { added: 1, removed: 1 });
  assert.equal(d.length, 3001);
});

test("collapseDiff: the changed lines with 3 around them, and the count of the lines between", () => {
  const lines = Array.from({ length: 20 }, (_, i) => ({ kind: i === 10 ? "add" : "same", text: `l${i}` }));
  const rows = collapseDiff(lines, 3);
  assert.deepEqual(rows.map((r) => (r.kind === "skip" ? `skip${r.count}` : r.text)), ["skip7", "l7", "l8", "l9", "l10", "l11", "l12", "l13", "skip6"]);
  assert.deepEqual(collapseDiff([{ kind: "same", text: "a" }, { kind: "same", text: "b" }]), [{ kind: "skip", count: 2 }]);
  assert.deepEqual(collapseDiff([]), []);
  assert.deepEqual(diffCounts(lines), { added: 1, removed: 0 });
});

test("showHidden: blank spaces and blank glyphs are shown too", () => {
  for (const c of [" ", " ", " ", " ", " ", "　", "⠀", " "]) {
    assert.match(showHidden(`a${c}b`), /^a\\u\{[0-9A-F]+\}b$/, JSON.stringify(c));
  }
  assert.equal(showHidden("create_issue"), "create_issue");
  assert.equal(showHidden("a b"), "a b"); // an ordinary space is plain
});
