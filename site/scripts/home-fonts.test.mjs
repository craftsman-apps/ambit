import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

// The CSS minifier (cssnano discardUnused) drops an @font-face whose family no `font-family` declaration names, even
// when a custom property (var(--sans)) uses it. Each font that src/css/site.css imports (the pages of the site structure) must be named literally.
export function unnamedFonts(css, familyOf) {
  const pkgs = [...new Set([...css.matchAll(/@import '@fontsource\/([^/]+)\//g)].map((m) => m[1]))];
  return pkgs.map(familyOf).filter((family) => !new RegExp(`font-family:\\s*['"]${family}['"]`).test(css));
}

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
const familyOf = (pkg) => read(`../node_modules/@fontsource/${pkg}/400.css`).match(/font-family: '([^']+)'/)[1];

test('every font the site pages import is named in a font-family declaration', () => {
  assert.deepEqual(unnamedFonts(read('../src/css/site.css'), familyOf), []);
});
test('every font the docs pages import (custom.css) is named in a font-family declaration', () => {
  assert.deepEqual(unnamedFonts(read('../src/css/custom.css'), familyOf), []);
});
test('a font used only through a variable is reported', () => {
  const css = "@import '@fontsource/x/400.css';\n.a{--sans:'X Sans',sans-serif;font:17px var(--sans)}";
  assert.deepEqual(unnamedFonts(css, () => 'X Sans'), ['X Sans']);
  assert.deepEqual(unnamedFonts(css + "\n.a{font-family:'X Sans'}", () => 'X Sans'), []);
});
