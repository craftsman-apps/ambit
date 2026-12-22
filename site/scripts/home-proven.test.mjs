import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createElement} from 'react';
import {renderToStaticMarkup} from 'react-dom/server';
import {MAX_MARKS, reportPath, shownMarks} from '../src/data/ambit-proven.ts';
import ProvenMarks from '../src/components/home/ProvenMarks.ts';

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
const mark = (i, value = `Value ${i}`) => ({id: `m${i}`, label: `Mark ${i}`, value, detail: 'detail', href: `/proven#m${i}`});

test('the strip renders one mark per entry with a value, and none for an entry without a value', () => {
  const data = {version: '0.9.0', checkedAt: '2026-12-15', marks: [
    mark(0), mark(1, ''), mark(2, '   '), mark(3), mark(4),
  ]};
  assert.deepEqual(shownMarks(data).map((m) => m.id), ['m0', 'm3', 'm4']);
});

test('render test: a blank value is not shown, the cap of 8 holds, and every mark links to its href anchor', () => {
  const data = {version: '0.9.0', checkedAt: '2026-12-15', marks: [
    mark(0), mark(1, '   '), mark(2), mark(3), mark(4),
    mark(5), mark(6), mark(7), mark(8), mark(9),
  ]};
  const html = renderToStaticMarkup(createElement(ProvenMarks, {data}));
  const hrefs = [...html.matchAll(/href="([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(hrefs, ['/proven#m0', '/proven#m2', '/proven#m3', '/proven#m4', '/proven#m5', '/proven#m6', '/proven#m7', '/proven#m8']);
  assert.equal((html.match(/class="mm"/g) || []).length, 8);
  assert.ok(html.includes('Value 0'));
  assert.ok(!html.includes('Mark 1'), 'the blank mark must not be rendered');
  assert.ok(!html.includes('Mark 9'), 'the ninth mark with a value must be dropped by the cap');
});

test('the strip shows at most 8 marks', () => {
  const data = {version: '0.9.0', checkedAt: '2026-12-15', marks: Array.from({length: 12}, (_, i) => mark(i))};
  assert.equal(MAX_MARKS, 8);
  assert.equal(shownMarks(data).length, 8);
  assert.deepEqual(shownMarks(data).map((m) => m.id), ['m0', 'm1', 'm2', 'm3', 'm4', 'm5', 'm6', 'm7']);
});

test('site/src/data/ambit-proven.json has the documented shape, at most 8 marks, and real values', () => {
  const data = JSON.parse(read('../src/data/ambit-proven.json'));
  assert.equal(typeof data.version, 'string');
  assert.equal(typeof data.checkedAt, 'string');
  assert.ok(Array.isArray(data.marks) && data.marks.length <= 8);
  for (const m of data.marks) {
    for (const k of ['id', 'label', 'value', 'detail', 'href']) assert.equal(typeof m[k], 'string', `${m.id}.${k}`);
    assert.ok(m.value.trim().length > 0, `${m.id} has no value and must not be rendered`);
    assert.ok(!/\bexample\b|\bN\b/.test(m.value), `${m.id} must not use an example or placeholder value`);
  }
  assert.equal(shownMarks(data).length, data.marks.length);
  assert.equal(reportPath(data.version), `/proven/v${data.version}`);
});

test('the homepage strip maps the data through shownMarks and keeps the documented shape in a comment', () => {
  const src = read('../src/components/home/HomeSections.tsx');
  assert.match(src, /src\/data\/ambit-proven\.json/);
  assert.match(src, /PROVEN\.marks\.filter\(\(m\) => m\.value\.trim\(\) !== ''\)\.slice\(0, 8\)/);
  assert.match(src, /Ambit Proven report: v\{p\.version\}/);
  assert.match(src, /`\/proven\/v\$\{p\.version\}`/);
  const marks = read('../src/components/home/ProvenMarks.ts');
  assert.match(marks, /value\.trim\(\) !== ''\)\.slice\(0, MAX_MARKS\)/);
});

test('the Ambit Proven section has the owner-approved title and line, and says nothing about when it runs', () => {
  const src = read('../src/components/home/HomeSections.tsx');
  assert.ok(src.includes('<h2>Security and speed, measured.</h2>'));
  assert.ok(src.includes('Attack tests, measurements and supply-chain checks, with every result published.'));
  assert.ok(!/every (minor|major|release)|each release|minor and major/i.test(src));
});

test('the headline, "Open source. No paid edition." and the sub-line are on the page', () => {
  const src = read('../src/components/home/HomeSections.tsx');
  assert.match(src, /<Term id="ai-gateway">AI gateway<\/Term> stack for enterprises\. <span>Assembled, tested and security-reviewed\.<\/span>/);
  assert.ok(src.includes('Open source. No paid edition.'));
  assert.match(src, /Give each <Term id="agent">agent<\/Term> an owner, allowed tools, an <Term id="audit-trail">audit trail<\/Term>, and a <Term id="kill-switch">kill switch<\/Term>\./);
});

test('the speed numbers are the Ambit Proven run numbers, read from the report; the laptop number is gone', () => {
  const src = read('../src/components/home/HomeSections.tsx');
  assert.ok(src.includes('range(p.modelMs)') && src.includes('p.rps'));
  assert.ok(!/1\.3 ?ms/.test(src));
});

test('the page title and description contain "enterprise AI gateway"', () => {
  const index = read('../src/pages/index.tsx');
  const title = index.match(/const TITLE = '([^']+)'/)?.[1] ?? '';
  const description = index.match(/const DESCRIPTION = '([^']+)'/)?.[1] ?? '';
  assert.match(title, /enterprise AI gateway/i);
  assert.match(description, /enterprise AI gateway/i);
  const config = read('../docusaurus.config.ts');
  const meta = config.match(/name: 'description', content: '([^']+)'/)?.[1] ?? '';
  assert.match(meta, /enterprise AI gateway/i);
});
