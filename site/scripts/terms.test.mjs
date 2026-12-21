import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createElement} from 'react';
import {renderToStaticMarkup} from 'react-dom/server';
import {TERMS} from '../src/data/terms.ts';
import {Term, TermPage} from '../src/components/terms/Term.ts';
import {termProblems} from './check-terms.mjs';

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
const render = (...children) => renderToStaticMarkup(createElement(TermPage, null, ...children));
const term = (id, label) => createElement(Term, {id}, label);

test('every term has a title and one or two plain sentences', () => {
  assert.ok(Object.keys(TERMS).length >= 60);
  for (const [id, t] of Object.entries(TERMS)) {
    assert.match(id, /^[a-z0-9-]+$/, id);
    assert.ok(t.title.trim().length > 0, id);
    const sentences = t.text.split(/(?<=[.!?])\s+(?=[A-Z])/);
    assert.ok(t.text.endsWith('.') && sentences.length >= 1 && sentences.length <= 3, `${id}: ${sentences.length} sentences`);
  }
});

test('a term renders a button with its note and a link to the glossary entry', () => {
  const html = render(term('slsa', 'SLSA'));
  assert.match(html, /<button[^>]*class="term"[^>]*data-term="slsa"[^>]*>SLSA<\/button>/);
  assert.match(html, /class="tn"[^>]*popover="auto"|popover="auto"[^>]*class="tn"/);
  assert.ok(html.includes('SLSA Build level 3') && html.includes('href="/glossary#slsa"') && html.includes('All terms'));
});

test('an unknown term fails the render, so the build fails', () => {
  assert.throws(() => render(term('no-such-term', 'x')), /Unknown term "no-such-term"/);
  assert.throws(() => render(term('toString', 'x')), /Unknown term/);
});

test('only the first use of a term on a page is a note', () => {
  const html = render(term('median', 'median'), ' and ', term('median', 'the median again'), ' and ', term('cve', 'CVE'));
  assert.equal((html.match(/data-term="median"/g) || []).length, 1);
  assert.equal((html.match(/data-term="cve"/g) || []).length, 1);
  assert.ok(html.includes('the median again') && !html.includes('<button type="button" class="term" data-term="median">the median again'));
  const two = render(term('median', 'a')) + render(term('median', 'b'));
  assert.equal((two.match(/data-term="median"/g) || []).length, 2, 'each page has its own first use');
});

test('a term inside a link, a note twice and a missing note are reported', () => {
  const ok = render(term('slsa', 'SLSA'));
  assert.deepEqual(termProblems(`<p>${ok} <a href="/x">plain</a></p>`), []);
  const inLink = `<a href="/x">${ok}</a>`;
  assert.deepEqual(termProblems(inLink), ['the term "slsa" is inside a link']);
  assert.match(termProblems(ok + ok)[0], /"slsa" is a note more than once/);
  assert.deepEqual(termProblems('<button type="button" class="term" data-term="x" popovertarget="tn1">x</button>'), ['the note tn1 is missing']);
});

test('a closed note is never visible: the style hides it whatever display another rule sets', () => {
  const css = read('../src/css/site.css');
  assert.match(css, /\.sx \.tn:not\(:popover-open\)\{display:none !important\}/);
  assert.match(css, /@supports not selector\(:popover-open\)\{\.sx \.tn\{display:none !important\}\}/);
});
