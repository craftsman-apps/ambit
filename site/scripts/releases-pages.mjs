// Generates one page per released version in site/generated-releases/ (gitignored) from the root CHANGELOG.md.
// Runs before `npm run build` and `npm start`. "## Unreleased" is skipped; any other "## " heading needs "(YYYY-MM-DD)".
// Release posts are Blog posts in site/blog/ (tag "release", release_version in the front matter). The release page keeps
// the changelog and links to the post instead of repeating its text.
import {existsSync, mkdirSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {readReleasePosts} from './blog-posts.mjs';

const rewriteLinks = (s) => s.replace(/\]\(docs\/([^)#\s]+)\.md(#[^)\s]*)?\)/g, (_, p, frag = '') => `](${p === 'index' ? '/docs' : `/docs/${p}`}${frag})`);

const postsDir = new URL('../blog/', import.meta.url);
const releasePost = (version, posts) => posts.find((p) => !p.draft && String(p.release_version) === String(version));

const escapeLinkText = (s) => String(s).replace(/\\/g, '\\\\').replace(/\[/g, '\\[').replace(/\]/g, '\\]');

// One line above that version's changelog with a link to its Blog post, separated by a rule.
export function postOf(version, posts = readReleasePosts(postsDir)) {
  const post = releasePost(version, posts);
  if (!post) return '';
  return `Read the release post: [${escapeLinkText(post.title)}](${post.permalink})\n\n---\n\n`;
}

// The description of a release page, for search results: the first sentences of the paragraph that starts with
// "Ambit <version>" (the changelog section when there is no release post), up to 155 characters. A section
// without such a paragraph gets a fixed sentence. Markdown marks are removed. A release post's own description is
// used when the post text is not on the page (see releasePages).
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

export function releasePages(md, posts = readReleasePosts(postsDir)) {
  const pages = [];
  for (const section of md.split(/^(?=## )/m).filter((x) => x.startsWith('## '))) {
    const [heading, ...rest] = section.split('\n');
    const title = heading.slice(3).trim();
    if (title === 'Unreleased') continue;
    const m = title.match(/^(\S+) \((\d{4}-\d{2}-\d{2})\)$/);
    if (!m) throw new Error(`CHANGELOG.md: heading "## ${title}" must look like "## <version> (YYYY-MM-DD)"`);
    // Versions of one day keep the file order (newest first): the blog sorts by date only, so a second per position breaks the tie.
    const stamp = new Date(Date.parse(`${m[2]}T12:00:00Z`) - pages.length * 1000).toISOString();
    const post = releasePost(m[1], posts);
    const postLine = postOf(m[1], posts);
    const description = JSON.stringify(post ? post.description : describeRelease(rest.join('\n'), m[1], m[2]));
    pages.push({version: m[1], date: m[2], file: `v${m[1]}.md`, content: `---\ntitle: Ambit ${m[1]} release notes\ndescription: ${description}\nslug: v${m[1]}\ndate: ${stamp}\n---\n\n${postLine}${rewriteLinks(rest.join('\n').trim())}\n`});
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
