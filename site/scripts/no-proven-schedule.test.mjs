import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {join} from 'node:path';
import {load} from 'cheerio';
import {readReports, provenNumbers} from './proven-lib.mjs';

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

// The same rule for the text outside the pages: the FAQ, the site description, llms.txt and the two docs pages that described the
// reports. A sentence that is about Ambit Proven or the release run must not say "every" or "each" release (minor or major).
const SOURCES = ['../src/data/faq.ts', '../docusaurus.config.ts', '../static/llms.txt', '../../docs/compliance.md', '../../docs/performance.md', '../../docs/attack-tests.md'];
const ABOUT_PROVEN = /Ambit Proven|release run|release-proof|public report|attack tests|reports?\b.*\brelease/i;
const CADENCE = /\b(every|each) (minor |major )?release\b(?! (page|note|post|file))/i;

test('the FAQ, the site description, llms.txt and the docs do not say when Ambit Proven or its measurements run', () => {
  for (const file of SOURCES) {
    const text = readFileSync(new URL(file, import.meta.url), 'utf8');
    const hits = text.split(/(?<=[.!?])\s+|\n/).filter((sentenceText) => ABOUT_PROVEN.test(sentenceText) && CADENCE.test(sentenceText));
    assert.deepEqual(hits, [], file);
  }
});

test('the FAQ gives the latency of the Ambit Proven run on the runner, read from the newest report, and no laptop number', () => {
  const faq = readFileSync(new URL('../src/data/faq.ts', import.meta.url), 'utf8');
  const [newest] = readReports(new URL('../src/data/proven/', import.meta.url).pathname);
  const n = provenNumbers(newest.report);
  assert.ok(faq.includes(`${n.modelMs.min.toFixed(1)} to ${n.modelMs.max.toFixed(1)} ms at the median to a model call`));
  assert.ok(faq.includes(`${n.mcpMs.min.toFixed(1)} to ${n.mcpMs.max.toFixed(1)} ms at the median to an MCP tool call`));
  assert.ok(faq.includes('GitHub-hosted runner') && !/1\.3 ?ms/.test(faq));
});
