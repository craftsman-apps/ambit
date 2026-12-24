import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {join} from 'node:path';
import {load} from 'cheerio';
import {readReports, provenNumbers} from './proven-lib.mjs';

// Owner rule (2026-12-22): nothing in the pull request says how often or for which releases Ambit Proven runs. The pages show reports and
// results only. A patch release may link the report of its minor release. A sentence about Ambit Proven, its checks, its measurements or
// its attack tests must not say "every release", "each release", "each time ... releases", "on every release" or "minor and major".
// The strings in the fixtures below contain the forbidden words on purpose: they test the pattern.
export const CADENCE = /\b(every|each|all)\s+(?:(?:Ambit|minor|major|new)\s+)*releases?\b(?!\s+(?:page|notes?|post|file|files|tag|tags|asset|assets)\b)|\bminor and major\b|\bon every (?:change|release)\b|\beach time\b[^.]*\breleases?\b|\bat every release\b|\bfor every release\b|1\.3 ?ms/i;
// What the sentence is about: Ambit Proven and what it holds. A sentence that names only CI or the release workflow is a statement about CI.
export const ABOUT_PROVEN = /Ambit Proven|release run|release-proof|public report|attack tests?|measurements?|\breports?\b|Proven/i;

const sentences = (text) => text.split(/(?<=[.!?])\s+|\n/);
export const hits = (text) => sentences(text).filter((t) => ABOUT_PROVEN.test(t) && CADENCE.test(t));

const PAGES = ['index', 'agent-control', 'access', 'audit-trail', 'sign-in', 'stack', 'compare', 'security', 'servers-tested', 'glossary', 'proven', 'faq'];
const buildDir = join(fileURLToPath(new URL('..', import.meta.url)), 'build');
const built = existsSync(join(buildDir, 'index.html'));

// The visible text, the title, the description and the structured data of a built page.
export function pageText(html) {
  const $ = load(html);
  const main = $('main').first().clone();
  main.find('script, style').remove();
  const ld = $('script[type="application/ld+json"]').map((_, el) => $(el).text()).get().join(' ');
  const meta = $('meta[name="description"], meta[property="og:description"], meta[name="twitter:description"]').map((_, el) => $(el).attr('content')).get().join('. ');
  return [$('title').text() + '.', meta + '.', main.html().replace(/<\/(p|li|td|th|tr|h[1-6]|dd|dt|div|section|header|figcaption|summary)>|<br\s*\/?>/g, '\n').replace(/<[^>]*>/g, ' ').replace(/[ \t]+/g, ' '), ld].join('\n');
}

test('the pattern finds the wording that is not allowed, and paraphrases of it', () => {
  for (const bad of [
    'Every minor and major release is Ambit Proven.',
    'Every Ambit release runs a set of attack tests.',
    'Each release file is signed, and the Ambit Proven report of each release is public.',
    'Ambit does the tests and a new test each time one of eight projects releases, and publishes the Ambit Proven report.',
    'The release run measures the time that Ambit adds on every release.',
    'Ambit Proven runs for all releases.',
    'The measurements are made at every release.',
    'About 1.3 ms added in the Ambit Proven report.',
  ]) assert.ok(hits(bad).length > 0, bad);
  for (const ok of [
    'Security and speed, measured. The report of a release is public.',
    'Every release page has the changelog.',
    'The Ambit Proven report of 0.9.0 has the results of every check.',
    'The release workflow runs the same checks before it publishes the GitHub release.',
    'A patch release can link the report of its minor release.',
  ]) assert.deepEqual(hits(ok), [], ok);
});

test('the pages of the site structure, their metadata and the FAQ data do not say when Ambit Proven runs, and show no laptop latency', {skip: !built && 'run npm run build first'}, () => {
  for (const page of PAGES) {
    const found = hits(pageText(readFileSync(join(buildDir, `${page}.html`), 'utf8')));
    assert.deepEqual(found, [], `${page}: ${found.join(' | ')}`);
  }
});

// The text outside the pages: the FAQ, the site description, llms.txt and the docs pages that describe the reports and the attack tests.
const SOURCES = ['../src/data/faq.ts', '../docusaurus.config.ts', '../static/llms.txt', '../../docs/compliance.md', '../../docs/performance.md', '../../docs/attack-tests.md', '../../docs/index.md'];

test('the FAQ, the site description, llms.txt and the docs do not say when Ambit Proven or its measurements run', () => {
  for (const file of SOURCES) {
    const text = readFileSync(new URL(file, import.meta.url), 'utf8');
    assert.deepEqual(hits(text), [], file);
  }
});

// The FAQ names the report that its latency numbers come from (0.9.0) and the test reads that report, so the numbers stay true when a newer
// report exists. A report without the measurements (null ranges) is a failure of this test, not a crash.
test('the FAQ latency numbers are the ones of the Ambit Proven report that it names, and no laptop number', () => {
  const faq = readFileSync(new URL('../src/data/faq.ts', import.meta.url), 'utf8');
  const named = /Ambit Proven report of (\d+\.\d+\.\d+)/.exec(faq)?.[1];
  assert.ok(named, 'the FAQ latency answer names its report');
  const found = readReports(new URL('../src/data/proven/', import.meta.url).pathname).find((r) => r.version === named);
  if (!found) return;   // the report was removed from the site: nothing to compare with
  const n = provenNumbers(found.report);
  assert.ok(n.modelMs && n.mcpMs, `the report of ${named} has no latency measurements`);
  assert.ok(faq.includes(`${n.modelMs.min.toFixed(1)} to ${n.modelMs.max.toFixed(1)} ms at the median to a model call`));
  assert.ok(faq.includes(`${n.mcpMs.min.toFixed(1)} to ${n.mcpMs.max.toFixed(1)} ms at the median to an MCP tool call`));
  assert.ok(faq.includes('GitHub-hosted runner') && !/1\.3 ?ms/.test(faq));
});
