// The menu's saved state in the middle (tablet) layout (issue 712): only the collapsed flag, old records still read.
import { test } from "node:test";
import assert from "node:assert/strict";
import { isRailSaved } from "../src/lib/panels.ts";

test("isRailSaved: the new record has only the collapsed flag", () => {
  assert.equal(isRailSaved({ collapsed: true }), true);
  assert.equal(isRailSaved({ collapsed: false }), true);
});

test("isRailSaved: an old record with a width is still read, expanded and collapsed", () => {
  assert.equal(isRailSaved({ width: 300, collapsed: false }), true);
  assert.equal(isRailSaved({ width: 208, collapsed: true }), true);
});

test("isRailSaved: a damaged record is refused (the default is used)", () => {
  for (const v of [null, undefined, 7, "x", [], {}, { width: 208 }, { collapsed: "yes" }]) assert.equal(isRailSaved(v), false);
});
