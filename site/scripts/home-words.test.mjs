import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {join} from 'node:path';
import {load} from 'cheerio';

// The home has at most about 650 visible words (owner decision 2026-12-22; the first screen at 1440 x 900 has at most 100,
// counted in a browser). Visible words: the text of <main>, without the closed term notes and the text for screen readers.
export function visibleWords(html) {
  const $ = load(html);
  const main = $('main.sx').first().clone();
  main.find('.tn, .sr, script, style').remove();
  const text = main.html().replace(/<[^>]*>/g, ' ');
  return text.split(/\s+/).filter((w) => /[\p{L}\p{N}]/u.test(w)).length;
}

const build = join(fileURLToPath(new URL('..', import.meta.url)), 'build', 'index.html');

test('visibleWords leaves out closed term notes and screen reader text', () => {
  const html = '<main class="sx"><p>one two</p><button class="term">three</button><span class="tn">a long note of many words</span><span class="sr">hidden text</span></main>';
  assert.equal(visibleWords(html), 3);
});

test('the built home has at most 650 visible words and five sections', {skip: !existsSync(build) && 'run npm run build first'}, () => {
  const html = readFileSync(build, 'utf8');
  const words = visibleWords(html);
  assert.ok(words > 300 && words <= 650, `${words} words`);
  assert.equal(load(html)('main.sx > section').length, 5);
});
