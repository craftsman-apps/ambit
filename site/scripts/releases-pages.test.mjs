import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync, mkdtempSync, readdirSync, readFileSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {pathToFileURL} from 'node:url';
import {describeRelease, postOf, readReleaseSummaries, releasePages, writeReleases} from './releases-pages.mjs';
import {readReleasePosts, sentenceCount} from './blog-posts.mjs';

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
  const pages = releasePages(md, [], {});
  assert.deepEqual(pages.map((p) => p.version), ['0.2.1', '0.2.0']);
  assert.ok(!pages.some((p) => p.content.includes('Unreleased') || p.content.includes('draft')));
  assert.ok(pages[0].content.endsWith('\n\n- First bullet.\n- Middle.\n\nUpgrade: run the command.\n\n- Last bullet.\n'));
  assert.ok(!pages[0].content.includes('Old.'));
  const stamps = releasePages(real).map((p) => p.content.match(/^date: (.+)$/m)[1]);
  assert.deepEqual([...stamps].sort().reverse(), stamps, 'file order is date order, also for versions of one day');
  assert.equal(new Set(stamps).size, stamps.length);
});

test('a heading without a date throws and names the heading', () => {
  assert.throws(() => releasePages('## 0.3.0\n\n- x\n', [], {}), /"## 0\.3\.0"/);
});

test('docs links are rewritten with fragments kept; https links are unchanged', () => {
  const [p] = releasePages('## 1.0.0 (2026-01-02)\n\n[a](docs/upgrading.md) [b](docs/guides/x.md) [c](docs/index.md#known-limitations) [d](docs/upgrading.md#to-audit) [e](https://github.com/o/r/blob/main/docs/a.md)\n', [], {});
  assert.ok(p.content.endsWith('[a](/docs/upgrading) [b](/docs/guides/x) [c](/docs#known-limitations) [d](/docs/upgrading#to-audit) [e](https://github.com/o/r/blob/main/docs/a.md)\n'));
});

test('stale files in the output folder are removed', () => {
  const dir = mkdtempSync(join(tmpdir(), 'rel-'));
  writeFileSync(join(dir, 'v9.9.9.md'), 'stale');
  writeReleases('## 0.1.0 (2026-10-12)\n\n- x\n', pathToFileURL(dir + '/'), {});
  assert.deepEqual(readdirSync(dir), ['v0.1.0.md']);
  assert.ok(!existsSync(join(dir, 'v9.9.9.md')));
});

test('the 0.7.0 release post is linked from its page without repeating the post description', () => {
  const pages = releasePages(real);
  const [p070, p060] = [pages.find((p) => p.version === '0.7.0'), pages.find((p) => p.version === '0.6.0')];
  const body = p070.content.split('---\n\n').slice(1).join('---\n\n');
  assert.ok(body.includes('Read the release post: [Ambit 0.7.0: what changes when you upgrade from 0.6.x](/blog/ambit-0-7-0)'));
  assert.ok(body.indexOf('Read the release post:') < body.indexOf('<details>'), 'the post link is above the folded notes');
  assert.ok(body.includes('<details>\n<summary>Full release notes</summary>\n\nAmbit 0.7.0 rebuilds the console'));
  assert.ok(!body.includes('## What is new\n\n1. **A new console**'), 'the release page must not repeat the post text');
  assert.ok(!p060.content.includes('what changes when you upgrade from 0.6.x'));
  assert.ok(!p070.content.includes('r28x-38p2-x8cj'));
  assert.ok(p070.content.includes('description: "Release notes of Ambit 0.7.0: changes, fixes and what to do when you upgrade."'));
});

test('a link to the release post comes from the release_version in the post front matter; drafts are skipped', () => {
  const posts = [
    {release_version: '1.2.3', title: 'Release [1.2.3]', permalink: '/blog/ambit-1-2-3', description: 'Short.'},
    {release_version: '1.2.4', title: 'Draft release', permalink: '/blog/draft', draft: true},
  ];
  assert.equal(postOf('1.2.3', posts), 'Read the release post: [Release \\[1.2.3\\]](/blog/ambit-1-2-3)\n\n---\n\n');
  assert.equal(postOf('1.2.4', posts), '');
  assert.equal(postOf('9.9.9', posts), '');
  const [page] = releasePages('## 1.2.3 (2026-01-02)\n\nAmbit 1.2.3 is small.\n', posts, {});
  assert.ok(page.content.includes('Read the release post: [Release \\[1.2.3\\]](/blog/ambit-1-2-3)'));
  assert.ok(page.content.includes('description: "Release notes of Ambit 1.2.3: changes, fixes and what to do when you upgrade."'));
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
  const [posted, drafted] = releasePages(md, posts, {});
  assert.ok(posted.content.includes('Read the release post: [Fixture with a folded description](/blog/fixture-folded)'));
  const desc = JSON.parse(posted.content.match(/^description: (.+)$/m)[1]);
  assert.equal(desc, 'Release notes of Ambit 9.9.9: changes, fixes and what to do when you upgrade.');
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
  const [p] = releasePages('## 1.0.0 (2026-01-02)\n\nAmbit 1.0.0 says "yes": a test.\n', [], {});
  assert.ok(p.content.includes('description: "Ambit 1.0.0 says \\"yes\\": a test."\n'));
});

const visibleText = (page) => {
  const body = page.content.split('---\n\n').slice(1).join('---\n\n');
  const before = body.split('<details>')[0].split('<!-- truncate -->').join('');
  return `${before}\nFull release notes`;
};
const visibleWords = (text) => text
  .replace(/^\|[\s:|-]+\|$/gm, '')
  .replace(/\|/g, ' ')
  .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
  .replace(/\*\*|`/g, '')
  .replace(/^#+\s*/gm, '')
  .replace(/^---\s*$/gm, '')
  .trim().split(/\s+/).length;

test('a release with a summary shows the Objective, Better than the previous release, fixes and upgrade warnings, then folds the full notes', () => {
  const summary = {
    objective: 'Ambit 1.2.4 fixes one thing.',
    better: [
      {before: 'One before.', now: 'One now.'},
      {before: 'Two before.', now: 'Two now.'},
      {before: 'Three before.', now: 'Three now.'},
    ],
    fixes: ['One fix.', 'Two fixes.', 'Three fixes.'],
    beforeUpgrade: ['One warning.'],
  };
  const md = '## 1.2.4 (2026-01-03)\n\nAmbit 1.2.4 is small.\n\n### What is new\n\n- One.\n\n## 1.2.3 (2026-01-02)\n\nAmbit 1.2.3 is older.\n';
  const [page] = releasePages(md, [], {'1.2.4': summary});
  const body = page.content.split('---\n\n').slice(1).join('---\n\n');
  assert.ok(page.content.includes('\ndate: 2026-01-03T12:00:00.000Z\ntoc_max_heading_level: 2\n---\n\n'));
  assert.ok(body.startsWith('**Objective.** Ambit 1.2.4 fixes one thing.\n\n<!-- truncate -->\n\n## Better than 1.2.3\n\n| Before in 1.2.3 | Now in 1.2.4 |\n| --- | --- |\n| One before. | One now. |\n| Two before. | Two now. |\n| Three before. | Three now. |\n\n## Selected fixes\n\n- One fix.\n- Two fixes.\n- Three fixes.\n\n## Before you upgrade\n\n- One warning.\n\nFull upgrade notes: [Upgrading](/docs/upgrading); full release notes below.\n\n'));
  assert.ok(body.includes('\n\n<details>\n<summary>Full release notes</summary>\n\nAmbit 1.2.4 is small.\n\n### What is new\n\n- One.\n\n</details>\n'));
  assert.ok(body.indexOf('<!-- truncate -->') < body.indexOf('## Better than 1.2.3'));
});

test('a summary without upgrade warnings has no Before you upgrade section', () => {
  const md = '## 1.2.4 (2026-01-03)\n\nAmbit 1.2.4 is small.\n\n## 1.2.3 (2026-01-02)\n\nAmbit 1.2.3 is older.\n';
  const [page] = releasePages(md, [], {
    '1.2.4': {
      objective: 'Ambit 1.2.4 is small.',
      better: [{before: 'A.', now: 'B.'}, {before: 'C.', now: 'D.'}, {before: 'E.', now: 'F.'}],
      fixes: ['D.', 'E.', 'F.'],
    },
  });
  assert.ok(!page.content.includes('## Before you upgrade'));
  assert.ok(!page.content.includes('Full upgrade notes'));
  assert.ok(page.content.includes('<details>\n<summary>Full release notes</summary>\n\nAmbit 1.2.4 is small.\n\n</details>\n'));
});

test('a first release summary has no Better than table', () => {
  const [page] = releasePages('## 1.0.0 (2026-01-02)\n\nAmbit 1.0.0 is the first release.\n', [], {
    '1.0.0': {objective: 'Ambit 1.0.0 is the first release.', fixes: ['This release fixes no publicly known vulnerability.']},
  });
  assert.ok(!page.content.includes('## Better than'));
  assert.ok(page.content.includes('**Objective.** Ambit 1.0.0 is the first release.\n\n<!-- truncate -->\n\n## Selected fixes\n\n- This release fixes no publicly known vulnerability.\n\n'));
});

test('a malformed summary fails with the version and field', () => {
  const better = [{before: 'A.', now: 'B.'}, {before: 'C.', now: 'D.'}, {before: 'E.', now: 'F.'}];
  const base = {objective: 'Ambit 1.2.3 fixes one thing.', better, fixes: ['D.', 'E.', 'F.']};
  const md = '## 1.2.3 (2026-01-02)\n\nAmbit 1.2.3 is small.\n\n## 1.2.2 (2026-01-01)\n\nAmbit 1.2.2 is older.\n';
  const call = (summary) => releasePages(md, [], {'1.2.3': summary});
  assert.throws(() => call({...base, objective: 'One. Two. Three.'}), /1\.2\.3\.objective/);
  assert.throws(() => call({...base, better: better.slice(0, 2)}), /1\.2\.3\.better/);
  assert.throws(() => call({...base, better: [...better, ...better, better[0]]}), /1\.2\.3\.better/);
  assert.throws(() => call({...base, better: [{before: 'A.', now: ''}, ...better.slice(1)]}), /1\.2\.3\.better/);
  assert.throws(() => call({...base, better: [{before: 'A.', now: 'B.', extra: 'x'}, ...better.slice(1)]}), /1\.2\.3\.better has an unknown key "extra"/);
  assert.throws(() => call({...base, fixes: ['A.', 'B.', 'C.', 'D.', 'E.', 'F.']}), /1\.2\.3\.fixes/);
  assert.throws(() => call({...base, fixes: []}), /1\.2\.3\.fixes/);
  assert.throws(() => call({...base, beforeUpgrade: ['A.', 'B.', 'C.', 'D.']}), /1\.2\.3\.beforeUpgrade/);
  assert.throws(() => call({...base, beforeUpgrade: []}), /1\.2\.3\.beforeUpgrade/);
  assert.throws(() => call({...base, extra: 'x'}), /unknown key "extra"/);
  assert.throws(() => releasePages(md, [], {'9.9.9': base}), /version 9\.9\.9 is not in CHANGELOG\.md/);
  assert.throws(() => releasePages('## 1.2.3 (2026-01-02)\n\nx\n', [], {'1.2.3': base}), /no previous release/);
});

test('every summary in release-summaries.json has the required counts and at most 300 visible words', () => {
  const pages = releasePages(real);
  const summaries = readReleaseSummaries();
  assert.ok(Object.keys(summaries).length >= 15);
  for (const [version, summary] of Object.entries(summaries)) {
    const page = pages.find((p) => p.version === version);
    assert.ok(page, version);
    const words = visibleWords(visibleText(page));
    assert.ok(words <= 300, `${version}: ${words} visible words`);
    assert.ok(sentenceCount(summary.objective) >= 1 && sentenceCount(summary.objective) <= 2, `${version}: objective sentences`);
    if (version === '0.1.0') {
      assert.equal(summary.better, undefined, '0.1.0: first release has no Better than table');
      assert.ok(!page.content.includes('## Better than'), '0.1.0: no Better than heading');
    } else {
      assert.ok(summary.better.length >= 3 && summary.better.length <= 6, `${version}: better rows`);
      for (const row of summary.better) assert.ok(row.before.trim() && row.now.trim(), `${version}: better row`);
    }
    assert.ok(summary.fixes.length >= 1 && summary.fixes.length <= 5, `${version}: fixes bullets`);
    assert.ok(!summary.beforeUpgrade || summary.beforeUpgrade.length <= 3, `${version}: beforeUpgrade bullets`);
  }
  assert.ok(pages.find((p) => p.version === '0.9.0').content.includes('## Better than 0.8.3\n\n| Before in 0.8.3 | Now in 0.9.0 |'));
  assert.ok(pages.find((p) => p.version === '0.8.2').content.includes('## Better than 0.8.0\n\n| Before in 0.8.0 | Now in 0.8.2 |'));
});

test('the visible summaries do not name internal details from the review', () => {
  const pages = releasePages(real);
  for (const version of Object.keys(readReleaseSummaries())) {
    const text = visibleText(pages.find((p) => p.version === version));
    for (const phrase of ['port 9978', '32 bytes', 'H11', 'Hydra container', 'ambit-capture']) {
      assert.ok(!text.includes(phrase), `${version}: visible summary contains "${phrase}"`);
    }
  }
});

test('each published security advisory is linked from the visible summary of the release that fixed it', () => {
  const pages = releasePages(real);
  const expected = {
    '0.9.0': ['GHSA-2f4x-5g7g-4j5g', 'GHSA-2wf9-8wvv-cg55', 'GHSA-hv9m-25j4-5mhv'],
    '0.8.3': ['GHSA-c8f4-73gx-94g7'],
    '0.8.2': ['GHSA-8fhp-v8p4-x7gr', 'GHSA-p978-pfc5-vvv2', 'GHSA-gjh7-vwc6-fh2q', 'GHSA-46c8-45qm-6q57', 'GHSA-w773-vx2j-c5gr', 'GHSA-r4pq-3g2r-gp85'],
    '0.8.0': ['GHSA-mj8f-242h-54r4', 'GHSA-7mrw-8675-rpcj', 'GHSA-26p7-8458-rq2q', 'GHSA-gxp4-cchx-qcpx'],
    '0.7.1': ['GHSA-4hcr-xrg9-3pv5', 'GHSA-m77f-q8g2-c6gx', 'GHSA-vm5v-wx87-c82w', 'GHSA-cqf6-966x-jrrx'],
    '0.7.0': ['GHSA-wqw4-cmw2-g78w', 'GHSA-vv6c-pjgf-8qv8', 'GHSA-9m8v-xj79-xq8w', 'GHSA-xc9f-qph6-mm88', 'GHSA-rrcp-h6g2-73q4', 'GHSA-m24h-pw2r-gw3g', 'GHSA-6m72-94hc-28qh'],
  };
  for (const [version, ids] of Object.entries(expected)) {
    const text = visibleText(pages.find((p) => p.version === version));
    for (const id of ids) assert.ok(text.includes(id), `${version}: ${id} is not linked in the visible summary`);
  }
  for (const version of ['0.9.0', '0.8.2']) {
    assert.ok(!pages.find((p) => p.version === version).content.includes('advisories will be published'), version);
  }
});
