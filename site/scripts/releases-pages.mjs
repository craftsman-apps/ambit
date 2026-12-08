// Generates one blog post per released version in site/generated-releases/ (gitignored) from the root CHANGELOG.md.
// Runs before `npm run build` and `npm start`. "## Unreleased" is skipped; any other "## " heading needs "(YYYY-MM-DD)".
import {existsSync, mkdirSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';

const rewriteLinks = (s) => s.replace(/\]\(docs\/([^)#\s]+)\.md(#[^)\s]*)?\)/g, (_, p, frag = '') => `](${p === 'index' ? '/docs' : `/docs/${p}`}${frag})`);

// A release post in site/release-posts/<version>.md goes above that version's changelog, separated by a rule.
const postsDir = new URL('../release-posts/', import.meta.url);
const postOf = (version) => {
  const f = new URL(`${version}.md`, postsDir);
  return existsSync(f) ? `${rewriteLinks(readFileSync(f, 'utf8').trim())}\n\n---\n\n` : '';
};

// The description of a release page, for search results: the first sentences of the paragraph that starts with
// "Ambit <version>" (the release post when there is one, else the changelog section), up to 155 characters. A section
// without such a paragraph gets a fixed sentence. Markdown marks are removed.
const stripMarks = (s) => s.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1').replace(/[`*_]/g, '').replace(/\s+/g, ' ').trim();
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

export function releasePages(md) {
  const pages = [];
  for (const section of md.split(/^(?=## )/m).filter((x) => x.startsWith('## '))) {
    const [heading, ...rest] = section.split('\n');
    const title = heading.slice(3).trim();
    if (title === 'Unreleased') continue;
    const m = title.match(/^(\S+) \((\d{4}-\d{2}-\d{2})\)$/);
    if (!m) throw new Error(`CHANGELOG.md: heading "## ${title}" must look like "## <version> (YYYY-MM-DD)"`);
    // Versions of one day keep the file order (newest first): the blog sorts by date only, so a second per position breaks the tie.
    const stamp = new Date(Date.parse(`${m[2]}T12:00:00Z`) - pages.length * 1000).toISOString();
    const post = postOf(m[1]);
    const description = JSON.stringify(describeRelease(post || rest.join('\n'), m[1], m[2]));
    pages.push({version: m[1], date: m[2], file: `v${m[1]}.md`, content: `---\ntitle: Ambit ${m[1]} release notes\ndescription: ${description}\nslug: v${m[1]}\ndate: ${stamp}\n---\n\n${post}${rewriteLinks(rest.join('\n').trim())}\n`});
  }
  return pages;
}

export function writeReleases(md, dir) {
  const pages = releasePages(md);
  rmSync(dir, {recursive: true, force: true});
  mkdirSync(dir, {recursive: true});
  for (const p of pages) writeFileSync(new URL(p.file, dir), p.content);
  return pages;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  writeReleases(readFileSync(new URL('../../CHANGELOG.md', import.meta.url), 'utf8'), new URL('../generated-releases/', import.meta.url));
}
