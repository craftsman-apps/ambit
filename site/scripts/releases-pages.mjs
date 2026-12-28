// Generates one page per released version in site/generated-releases/ (gitignored) from the root CHANGELOG.md.
// Runs before `npm run build` and `npm start`. "## Unreleased" is skipped; any other "## " heading needs "(YYYY-MM-DD)".
// Release posts are Blog posts in site/blog/ (tag "release", release_version in the front matter). The release page keeps
// the changelog and links to the post instead of repeating its text.
// A release with an entry in site/release-summaries.json shows the short summary at the top (Objective, Better than the
// previous release, selected fixes and, when the release has them, the upgrade warnings); the list page shows the
// Objective only, and the full changelog is folded in a <details> block below. A release without an entry keeps the full
// changelog at the top.
import {existsSync, mkdirSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {readReleasePosts, sentenceCount} from './blog-posts.mjs';

const rewriteLinks = (s) => s.replace(/\]\(docs\/([^)#\s]+)\.md(#[^)\s]*)?\)/g, (_, p, frag = '') => `](${p === 'index' ? '/docs' : `/docs/${p}`}${frag})`);

const postsDir = new URL('../blog/', import.meta.url);
const summariesFile = new URL('../release-summaries.json', import.meta.url);
const releasePost = (version, posts) => posts.find((p) => !p.draft && String(p.release_version) === String(version));

export function readReleaseSummaries(file = summariesFile) {
  return JSON.parse(readFileSync(file, 'utf8'));
}

const bulletList = (items) => items.map((item) => `- ${item}`).join('\n');

function checkList(version, name, items, min, max) {
  if (!Array.isArray(items) || items.length < min || items.length > max || items.some((item) => typeof item !== 'string' || !item.trim())) {
    throw new Error(`release-summaries.json: ${version}.${name} must be a list of ${min} to ${max} non-empty strings`);
  }
}

function checkBetter(version, rows) {
  if (!Array.isArray(rows) || rows.length < 3 || rows.length > 6) throw new Error(`release-summaries.json: ${version}.better must be a list of 3 to 6 rows`);
  for (const row of rows) {
    if (!row || typeof row !== 'object' || Array.isArray(row)) throw new Error(`release-summaries.json: ${version}.better rows must have before and now`);
    for (const key of Object.keys(row)) {
      if (key !== 'before' && key !== 'now') throw new Error(`release-summaries.json: ${version}.better has an unknown key "${key}"`);
    }
    if (typeof row.before !== 'string' || !row.before.trim() || typeof row.now !== 'string' || !row.now.trim()) {
      throw new Error(`release-summaries.json: ${version}.better rows must have non-empty before and now strings`);
    }
  }
}

function checkSummary(version, summary) {
  const allowed = ['objective', 'better', 'fixes', 'beforeUpgrade'];
  for (const key of Object.keys(summary)) {
    if (!allowed.includes(key)) throw new Error(`release-summaries.json: ${version} has an unknown key "${key}"`);
  }
  if (typeof summary.objective !== 'string' || !summary.objective.trim()) throw new Error(`release-summaries.json: ${version}.objective must be a non-empty string`);
  if (sentenceCount(summary.objective) > 2) throw new Error(`release-summaries.json: ${version}.objective must be 1 or 2 sentences`);
  if (summary.better !== undefined) checkBetter(version, summary.better);
  checkList(version, 'fixes', summary.fixes, 1, 5);
  if (summary.beforeUpgrade !== undefined) checkList(version, 'beforeUpgrade', summary.beforeUpgrade, 1, 3);
}

// The visible top of a release page: the summary block, with the truncate marker after the Objective so the Releases
// list shows the Objective line only. The "Better than" table compares with the previous published release (the next
// dated section of CHANGELOG.md); the first release has no table. The link to the full upgrade notes is added when the
// release has upgrade notes.
export function summaryOf(version, summary, previous) {
  checkSummary(version, summary);
  const lines = [`**Objective.** ${summary.objective}`, '<!-- truncate -->'];
  if (summary.better) {
    if (!previous) throw new Error(`release-summaries.json: ${version} has no previous release in CHANGELOG.md to compare with`);
    const rows = summary.better.map((row) => `| ${row.before} | ${row.now} |`).join('\n');
    lines.push(`## Better than ${previous}\n\n| Before in ${previous} | Now in ${version} |\n| --- | --- |\n${rows}`);
  }
  lines.push(`## Selected fixes\n\n${bulletList(summary.fixes)}`);
  if (summary.beforeUpgrade) {
    lines.push(`## Before you upgrade\n\n${bulletList(summary.beforeUpgrade)}\n\nFull upgrade notes: [Upgrading](/docs/upgrading); full release notes below.`);
  }
  return `${lines.join('\n\n')}\n\n`;
}

const escapeLinkText = (s) => String(s).replace(/\\/g, '\\\\').replace(/\[/g, '\\[').replace(/\]/g, '\\]');

// One line above that version's changelog with a link to its Blog post, separated by a rule.
export function postOf(version, posts = readReleasePosts(postsDir)) {
  const post = releasePost(version, posts);
  if (!post) return '';
  return `Read the release post: [${escapeLinkText(post.title)}](${post.permalink})\n\n---\n\n`;
}

// The description of a release page, for search results: the first sentences of the paragraph that starts with
// "Ambit <version>" (the changelog section when there is no release post), up to 155 characters. A section
// without such a paragraph gets a fixed sentence. Markdown marks are removed. A release with a post gets a fixed
// sentence of its own, so that the page and the post do not have the same description (see releasePages).
const stripMarks = (s) => s.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1').replace(/[`*]/g, '').replace(/\s+/g, ' ').trim();
export function describeRelease(text, version, date) {
  const block = text.split(/\n\s*\n/).map((b) => b.trim()).find((b) => b.startsWith(`Ambit ${version} `));
  let out = '';
  for (const sentence of block ? stripMarks(block).match(/.+?(?:[.!?](?=\s|$)|$)/g) ?? [] : []) {
    const next = out ? `${out} ${sentence.trim()}` : sentence.trim();
    if (next.length > 155) break;
    out = next;
  }
  return out || `Release notes of Ambit ${version} (${date}): what is new, what changed and what to do when you upgrade.`;
}

export function releasePages(md, posts = readReleasePosts(postsDir), summaries = readReleaseSummaries()) {
  const sections = [];
  for (const section of md.split(/^(?=## )/m).filter((x) => x.startsWith('## '))) {
    const [heading, ...rest] = section.split('\n');
    const title = heading.slice(3).trim();
    if (title === 'Unreleased') continue;
    const m = title.match(/^(\S+) \((\d{4}-\d{2}-\d{2})\)$/);
    if (!m) throw new Error(`CHANGELOG.md: heading "## ${title}" must look like "## <version> (YYYY-MM-DD)"`);
    sections.push({version: m[1], date: m[2], text: rest.join('\n')});
  }
  const pages = [];
  for (const [index, section] of sections.entries()) {
    const {version, date, text} = section;
    const previous = sections[index + 1]?.version;
    // Versions of one day keep the file order (newest first): the blog sorts by date only, so a second per position breaks the tie.
    const stamp = new Date(Date.parse(`${date}T12:00:00Z`) - index * 1000).toISOString();
    const post = releasePost(version, posts);
    const postLine = postOf(version, posts);
    const description = JSON.stringify(post ? `Release notes of Ambit ${version}: changes, fixes and what to do when you upgrade.` : describeRelease(text, version, date));
    const notes = rewriteLinks(text.trim());
    const summary = summaries[version];
    const body = summary
      ? `${rewriteLinks(summaryOf(version, summary, previous))}${postLine}<details>\n<summary>Full release notes</summary>\n\n${notes}\n\n</details>\n`
      : `<!-- truncate -->\n\n${postLine}${notes}\n`;
    // The folded notes keep their h3 headings out of the table of contents: it lists the summary sections only.
    const toc = summary ? 'toc_max_heading_level: 2\n' : '';
    pages.push({version, date, file: `v${version}.md`, content: `---\ntitle: Ambit ${version} release notes\ndescription: ${description}\nslug: v${version}\ndate: ${stamp}\n${toc}---\n\n${body}`});
  }
  const versions = new Set(pages.map((p) => p.version));
  for (const version of Object.keys(summaries)) {
    if (!versions.has(version)) throw new Error(`release-summaries.json: version ${version} is not in CHANGELOG.md`);
  }
  return pages;
}

export function writeReleases(md, dir, summaries = readReleaseSummaries()) {
  const pages = releasePages(md, undefined, summaries);
  rmSync(dir, {recursive: true, force: true});
  mkdirSync(dir, {recursive: true});
  for (const p of pages) writeFileSync(new URL(p.file, dir), p.content);
  return pages;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  writeReleases(readFileSync(new URL('../../CHANGELOG.md', import.meta.url), 'utf8'), new URL('../generated-releases/', import.meta.url));
}
