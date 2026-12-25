import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {faqGroups, faqJsonLd, parts, plain} from '../src/data/faq.ts';

// The FAQ text and the FAQPage structured data come from one list (site/src/data/faq.ts). These tests keep the rules of the
// audit (section 4.4): a claim keeps its condition in the same sentence, a claim about another product has a source and a date,
// and nothing says "compliant" or "certified".
const PROVEN = {version: '0.10.0', modelMs: {min: 1.0, max: 1.4}, mcpMs: {min: 3.7, max: 4.2}};
const GROUPS = faqGroups(PROVEN);
const ITEMS = GROUPS.flatMap((g) => g.items);
const text = (i) => [i.q, ...i.a].join('\n');

test('every question ends with ?, ids are unique, and ', () => {
  assert.ok(ITEMS.length >= 18);
  assert.ok(GROUPS.length >= 4);
  for (const i of ITEMS) assert.ok(i.q.endsWith('?') && i.a.length > 0, i.id);
  assert.equal(new Set(ITEMS.map((i) => i.id)).size, ITEMS.length);
});

test('the structured data has one Question for each item and the same text as the page, without marks', () => {
  const ld = faqJsonLd('https://ambitproject.dev', PROVEN);
  assert.equal(ld['@type'], 'FAQPage');
  assert.equal(ld.mainEntity.length, ITEMS.length);
  ITEMS.forEach((i, n) => {
    assert.equal(ld.mainEntity[n].name, i.q);
    assert.equal(ld.mainEntity[n].acceptedAnswer.text, i.a.map(plain).join(' '));
    assert.ok(!/[`\[\]]|\]\(/.test(ld.mainEntity[n].acceptedAnswer.text), `${i.id} keeps a mark in the plain text`);
  });
  assert.ok(!JSON.stringify(ld).includes('HowTo'));
});

test('parts: text, link and code marks', () => {
  assert.deepEqual(parts('Run `ambit local up`. See [the guide](/docs/x) now.'), [
    {text: 'Run '}, {text: 'ambit local up', code: true}, {text: '. See '}, {text: 'the guide', href: '/docs/x'}, {text: ' now.'}]);
  assert.equal(plain('Run `a` and [b](/c).'), 'Run a and b.');
});

test('no answer says "compliant" or "certified"', () => {
  for (const i of ITEMS) assert.ok(!/\b(compliant|certified)\b/i.test(text(i)), i.id);
  assert.ok(!/\b(compliant|certified)\b/i.test(readFileSync(new URL('../../docs/mcp-gateway.md', import.meta.url), 'utf8')));
});

test('a claim keeps its condition: the kill switch is experimental, audit is on by default', () => {
  for (const i of ITEMS) {
    const a = i.a.join('\n');
    // A comparison answer names the kill switch of another product ("not found"), not a claim about Ambit's.
    if (!i.id.startsWith('vs-') && /kill switch|Stop agent/.test(a)) assert.ok(/experimental/i.test(a), `${i.id}: the stop needs "experimental"`);
    if (/audit trail|every call|every request|each call/i.test(a)) assert.ok(/on by default|when audit is on|only when audit is on/i.test(a), `${i.id}: the audit needs "on by default"`);
  }
});

test('a comparison answer has a source link and a date', () => {
  for (const i of ITEMS.filter((x) => x.id.startsWith('vs-'))) {
    const a = i.a.join('\n');
    assert.ok(/\]\(https:\/\//.test(a) && /\d{4}-\d{2}-\d{2}/.test(a), i.id);
  }
});

test('an address of this site that starts with /docs has a documentation page', () => {
  for (const i of ITEMS) for (const p of i.a.flatMap(parts)) {
    if (!p.href?.startsWith('/docs/')) continue;
    const page = p.href.slice('/docs/'.length).replace(/#.*$/, '');
    assert.ok(existsSync(new URL(`../../docs/${page}.md`, import.meta.url)), `${i.id}: ${p.href}`);
  }
});

test('the explainer page has the 10 questions as a numbered list', () => {
  const md = readFileSync(new URL('../../docs/mcp-gateway.md', import.meta.url), 'utf8');
  const list = md.split('## 10 questions to ask any MCP gateway')[1].split('\n## ')[0];
  assert.equal([...list.matchAll(/^(\d+)\. \*\*/gm)].map((m) => m[1]).join(','), '1,2,3,4,5,6,7,8,9,10');
});
