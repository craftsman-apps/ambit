import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtempSync, mkdirSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {buildMetaProblems, decodeHtml, pageMetaProblems} from './check-page-meta.mjs';

const page = (title, description) =>
  `<html><head><title>${title}</title><meta data-rh="true" name="description" content="${description}"></head></html>`;

function site(pages) {
  const dir = mkdtempSync(join(tmpdir(), 'meta-'));
  const locs = pages.map(p => `<url><loc>https://ambitproject.dev${p.path}</loc></url>`).join('');
  writeFileSync(join(dir, 'sitemap.xml'), `<?xml version="1.0"?><urlset>${locs}</urlset>`);
  for (const p of pages) {
    const file = p.file ?? (p.path === '/' ? 'index.html' : p.path.slice(1) + '.html');
    mkdirSync(join(dir, file, '..'), {recursive: true});
    writeFileSync(join(dir, file), page(p.title ?? 'A page with a title of thirty characters | Ambit', p.description ?? 'A description that is exactly long enough to pass the min.'));
  }
  return {dir, sitemap: `<?xml version="1.0"?><urlset>${locs}</urlset>`};
}

test('pages within the limits pass, flat files and directory index files', () => {
  const {dir, sitemap} = site([
    {path: '/'},
    {path: '/docs/one', file: 'docs/one/index.html'},
    {path: '/docs/two'},
  ]);
  assert.deepEqual(buildMetaProblems(sitemap, dir), []);
});

test('title at 30 and 70 passes; 29 and 71 fail', () => {
  const atMin = 'x'.repeat(30 - ' | Ambit'.length) + ' | Ambit';
  const under = 'x'.repeat(29 - ' | Ambit'.length) + ' | Ambit';
  const at = 'x'.repeat(70 - ' | Ambit'.length);
  const over = 'x'.repeat(71 - ' | Ambit'.length);
  assert.deepEqual(pageMetaProblems(page(atMin, 'A description that is exactly long enough to pass the min.')), []);
  assert.match(pageMetaProblems(page(under, 'A description that is exactly long enough to pass the min.'))[0], /title is 29 characters/);
  assert.deepEqual(pageMetaProblems(page(`${at} | Ambit`, 'A description that is exactly long enough to pass the min.')), []);
  assert.match(pageMetaProblems(page(`${over} | Ambit`, 'A description that is exactly long enough to pass the min.'))[0], /title is 71 characters/);
});

test('description at 50 and 160 passes; 49 and 161 fail', () => {
  const title = 'A page with a title of thirty characters | Ambit';
  assert.deepEqual(pageMetaProblems(page(title, 'x'.repeat(50))), []);
  assert.deepEqual(pageMetaProblems(page(title, 'x'.repeat(160))), []);
  assert.match(pageMetaProblems(page(title, 'x'.repeat(49)))[0], /description is 49 characters/);
  assert.match(pageMetaProblems(page(title, 'x'.repeat(161)))[0], /description is 161 characters/);
});

test('missing title or meta description is reported', () => {
  assert.deepEqual(pageMetaProblems('<html><head></head></html>'), ['no <title>', 'no meta description']);
});

test('HTML entities count as the characters a reader sees', () => {
  assert.equal(decodeHtml('Ambit&#x27;s &amp; &quot;tools&quot;'), 'Ambit\'s & "tools"');
  const title = 'A page with a title of thirty characters | Ambit';
  const text = 'Ambit&#x27;s description is long enough to pass the fifty character minimum.';
  assert.deepEqual(pageMetaProblems(page(title, text)), []);
  assert.deepEqual(pageMetaProblems(page(title, "Which controls Ambit's records support, and what stays your part; a mapping, not a certificate.")), []);
});

test('a sitemap page with no built file is reported', () => {
  const {dir, sitemap} = site([{path: '/docs/one'}]);
  mkdirSync(join(dir, 'other'));
  assert.match(buildMetaProblems(sitemap, join(dir, 'other'))[0], /no built page/);
});

test('an empty sitemap is an error, not a pass', () => {
  assert.deepEqual(buildMetaProblems('<urlset></urlset>', '/tmp'), ['sitemap has no <loc> entries']);
});
