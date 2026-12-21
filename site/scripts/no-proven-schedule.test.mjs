import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {join} from 'node:path';
import {load} from 'cheerio';

// Owner rule (2026-12-22): the pages never say when Ambit Proven runs. They show reports and results only. A patch release may link
// the report of its minor release. The pages of the site structure must not use the wording that says "every release is proven".
export const SCHEDULE = /\b(every|each) (minor|major|release)\b|minor and major|1\.3 ?ms/i;
const PAGES = ['index', 'agent-control', 'access', 'audit-trail', 'sign-in', 'stack', 'compare', 'security', 'glossary', 'proven'];
const buildDir = join(fileURLToPath(new URL('..', import.meta.url)), 'build');

export function scheduleHits(html) {
  const main = load(html)('main').first().clone();
  main.find('script, style').remove();
  const text = main.html().replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ');
  return [...text.matchAll(new RegExp(SCHEDULE, 'gi'))].map((m) => text.slice(Math.max(0, m.index - 40), m.index + m[0].length + 40));
}

test('the pattern finds the wording that is not allowed', () => {
  assert.equal(scheduleHits('<main>Every minor and major release is Ambit Proven.</main>').length, 1);
  assert.equal(scheduleHits('<main>Each release file is signed.</main>').length, 1);
  assert.equal(scheduleHits('<main>About 1.3 ms added.</main>').length, 1);
  assert.deepEqual(scheduleHits('<main>Security and speed, measured. The report of a release is public.</main>'), []);
});

test('the pages of the site structure do not say when Ambit Proven runs, and show no laptop latency', {skip: !existsSync(join(buildDir, 'index.html')) && 'run npm run build first'}, () => {
  for (const page of PAGES) {
    const hits = scheduleHits(readFileSync(join(buildDir, `${page}.html`), 'utf8'));
    assert.deepEqual(hits, [], `${page}: ${hits.join(' | ')}`);
  }
});
