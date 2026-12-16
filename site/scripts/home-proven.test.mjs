import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {MAX_MARKS, reportPath, shownMarks} from '../src/data/ambit-proven.ts';

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
const mark = (i, value = `Value ${i}`) => ({id: `m${i}`, label: `Mark ${i}`, value, detail: 'detail', href: `/proven#m${i}`});

test('the strip renders one mark per entry with a value, and none for an entry without a value', () => {
  const data = {version: '0.9.0', checkedAt: '2026-12-15', marks: [
    mark(0), mark(1, ''), mark(2, '   '), mark(3), mark(4),
  ]};
  assert.deepEqual(shownMarks(data).map((m) => m.id), ['m0', 'm3', 'm4']);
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
  assert.match(src, /site\/src\/data\/ambit-proven\.json/);
  assert.match(src, /\{ version, checkedAt, marks: \[\{ id, label, value, detail, href \}\] \}|version: string, checkedAt: string, marks: \[\{ id: string, label: string, value: string, detail: string, href: string \}\]/);
  assert.match(src, /shownMarks\(PROVEN\)\.map\(/);
  assert.match(src, /reportPath\(PROVEN\.version\)/);
  assert.match(src, /Ambit Proven report: v\{PROVEN\.version\}/);
});

test('the headline and "Open source. No paid edition." are on the page', () => {
  const src = read('../src/components/home/HomeSections.tsx');
  assert.ok(src.includes('The AI gateway stack for enterprises. Assembled, tested and security-reviewed.'));
  assert.ok(src.includes('Open source. No paid edition.'));
  assert.ok(src.includes('Give each agent an owner, allowed tools, an audit trail, and a kill switch.'));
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
