import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, mkdtempSync, readdirSync, readFileSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {pathToFileURL} from 'node:url';
import {describeRelease, postOf, releasePages, writeReleases} from './releases-pages.mjs';
import {readReleasePosts} from './blog-posts.mjs';

const real = readFileSync(new URL('../../CHANGELOG.md', import.meta.url), 'utf8');

test('every dated version in CHANGELOG.md gives one file with the right slug, title and date', () => {
  const heads = [...real.matchAll(/^## (\S+) \((\d{4}-\d{2}-\d{2})\)$/gm)];
  const pages = releasePages(real);
  assert.ok(heads.length >= 3);
  assert.equal(pages.length, heads.length);
  heads.forEach(([, v, d], i) => {
    assert.equal(pages[i].file, `v${v}.md`);
    assert.ok(pages[i].content.startsWith(`---\ntitle: Ambit ${v} release notes\ndescription: "`));
    assert.ok(pages[i].content.includes(`\nslug: v${v}\ndate: ${d}T`));
    const desc = JSON.parse(pages[i].content.match(/^description: (.+)$/m)[1]);
    assert.ok(desc.length >= 20 && desc.length <= 160, `v${v}: description is ${desc.length} characters`);
    assert.ok(!/authors|tags/.test(pages[i].content.split('---')[1]));
  });
});

test('Unreleased is not emitted and the next version is complete', () => {
  const md = '# Changelog\n\n## Unreleased\n\nAdd a line.\n\n- draft\n\n## 0.2.1 (2026-10-16)\n\n- First bullet.\n- Middle.\n\nUpgrade: run the command.\n\n- Last bullet.\n\n## 0.2.0 (2026-10-15)\n\n- Old.\n';
  const pages = releasePages(md);
  assert.deepEqual(pages.map((p) => p.version), ['0.2.1', '0.2.0']);
  assert.ok(!pages.some((p) => p.content.includes('Unreleased') || p.content.includes('draft')));
  assert.ok(pages[0].content.endsWith('\n\n- First bullet.\n- Middle.\n\nUpgrade: run the command.\n\n- Last bullet.\n'));
  assert.ok(!pages[0].content.includes('Old.'));
  const stamps = releasePages(real).map((p) => p.content.match(/^date: (.+)$/m)[1]);
  assert.deepEqual([...stamps].sort().reverse(), stamps, 'file order is date order, also for versions of one day');
  assert.equal(new Set(stamps).size, stamps.length);
});

test('a heading without a date throws and names the heading', () => {
  assert.throws(() => releasePages('## 0.3.0\n\n- x\n'), /"## 0\.3\.0"/);
});

test('docs links are rewritten with fragments kept; https links are unchanged', () => {
  const [p] = releasePages('## 1.0.0 (2026-01-02)\n\n[a](docs/upgrading.md) [b](docs/guides/x.md) [c](docs/index.md#known-limitations) [d](docs/upgrading.md#to-audit) [e](https://github.com/o/r/blob/main/docs/a.md)\n');
  assert.ok(p.content.endsWith('[a](/docs/upgrading) [b](/docs/guides/x) [c](/docs#known-limitations) [d](/docs/upgrading#to-audit) [e](https://github.com/o/r/blob/main/docs/a.md)\n'));
});

test('stale files in the output folder are removed', () => {
  const dir = mkdtempSync(join(tmpdir(), 'rel-'));
  writeFileSync(join(dir, 'v9.9.9.md'), 'stale');
  writeReleases('## 0.1.0 (2026-10-12)\n\n- x\n', pathToFileURL(dir + '/'));
  assert.deepEqual(readdirSync(dir), ['v0.1.0.md']);
  assert.ok(!existsSync(join(dir, 'v9.9.9.md')));
});

test('the 0.7.0 release post is a link above its changelog with the post description, and only there', () => {
  const [p070, p060] = [releasePages(real).find((p) => p.version === '0.7.0'), releasePages(real).find((p) => p.version === '0.6.0')];
  const body = p070.content.split('---\n\n').slice(1).join('---\n\n');
  assert.ok(body.startsWith('Read the release post: [Ambit 0.7.0: what changes when you upgrade from 0.6.x](/blog/ambit-0-7-0)\n\n---\n\n'));
  assert.ok(body.indexOf('\n\n---\n\n') < body.indexOf('### What is new\n', body.indexOf('\n\n---\n\n')));
  assert.ok(!body.includes('\n## '), 'the release page must not repeat the post headings or text');
  assert.ok(!p060.content.includes('what changes when you upgrade from 0.6.x'));
  assert.ok(!p070.content.includes('r28x-38p2-x8cj'));
  assert.ok(p070.content.includes('description: "Ambit 0.7.0 rebuilds the console'));
});

test('a link to the release post comes from the release_version in the post front matter; drafts are skipped', () => {
  const posts = [
    {release_version: '1.2.3', title: 'Release [1.2.3]', permalink: '/blog/ambit-1-2-3', description: 'Short.'},
    {release_version: '1.2.4', title: 'Draft release', permalink: '/blog/draft', draft: true},
  ];
  assert.equal(postOf('1.2.3', posts), 'Read the release post: [Release \\[1.2.3\\]](/blog/ambit-1-2-3)\n\n---\n\n');
  assert.equal(postOf('1.2.4', posts), '');
  assert.equal(postOf('9.9.9', posts), '');
  const [page] = releasePages('## 1.2.3 (2026-01-02)\n\nAmbit 1.2.3 is small.\n', posts);
  assert.ok(page.content.includes('Read the release post: [Release \\[1.2.3\\]](/blog/ambit-1-2-3)'));
  assert.ok(page.content.includes('description: "Short."'));
});

test('markdown link text escapes a backslash before the brackets in a post title', () => {
  const posts = [{release_version: '2.0.0', title: 'Release \\ [2.0.0]', permalink: '/blog/ambit-2-0-0'}];
  assert.equal(postOf('2.0.0', posts), 'Read the release post: [Release \\\\ \\[2.0.0\\]](/blog/ambit-2-0-0)\n\n---\n\n');
});

test('front matter uses the YAML parser: a folded description works and a draft release post is not linked', () => {
  const posts = readReleasePosts(new URL('./fixtures/blog/', import.meta.url));
  const folded = posts.find((p) => p.release_version === '9.9.9');
  assert.ok(folded, 'folded fixture missing');
  assert.equal(folded.description.trim(), 'A folded description that wraps over two lines.');
  const draft = posts.find((p) => p.release_version === '9.9.10');
  assert.equal(draft?.draft, true, 'draft release fixture missing');
  const md = '## 9.9.9 (2026-01-02)\n\nAmbit 9.9.9 is small.\n\n## 9.9.10 (2026-01-03)\n\nAmbit 9.9.10 is small.\n';
  const [posted, drafted] = releasePages(md, posts);
  assert.ok(posted.content.includes('Read the release post: [Fixture with a folded description](/blog/fixture-folded)'));
  const desc = JSON.parse(posted.content.match(/^description: (.+)$/m)[1]);
  assert.equal(desc.trim(), 'A folded description that wraps over two lines.');
  assert.ok(!drafted.content.includes('Read the release post:'), 'a draft release post must not be linked');
  assert.ok(drafted.content.includes('description: "Ambit 9.9.10 is small."'));
});

test('the description is the first sentences of the "Ambit <version>" paragraph, without marks, up to 155 characters', () => {
  const text = '## Ambit 1.0.0: what changes\n\nAmbit 1.0.0 is a **small** release after 0.9.0. It has `ambit upgrade` and [a guide](docs/upgrading.md). A third sentence that is long enough to pass the limit of one hundred and fifty-five characters in total.\n\nMore.';
  assert.equal(describeRelease(text, '1.0.0', '2026-01-02'), 'Ambit 1.0.0 is a small release after 0.9.0. It has ambit upgrade and a guide.');
});

test('an underscore in a name stays', () => {
  assert.equal(describeRelease('Ambit 1.0.0 renames `client_id` to app_id.', '1.0.0', '2026-01-02'), 'Ambit 1.0.0 renames client_id to app_id.');
});

test('a section without an "Ambit <version>" paragraph gets the fixed description', () => {
  assert.equal(describeRelease('- First.\n- Second.\n', '0.1.0', '2026-10-12'), 'Release notes of Ambit 0.1.0 (2026-10-12): what is new, what changed and what to do when you upgrade.');
  assert.ok(describeRelease('Upgrade: nothing to do.\n\n### What is new\n', '0.2.2', '2026-10-17').startsWith('Release notes of Ambit 0.2.2'));
});

test('the front matter of a page with a quote or a colon in its description is valid JSON-quoted YAML', () => {
  const [p] = releasePages('## 1.0.0 (2026-01-02)\n\nAmbit 1.0.0 says "yes": a test.\n');
  assert.ok(p.content.includes('description: "Ambit 1.0.0 says \\"yes\\": a test."\n'));
});
