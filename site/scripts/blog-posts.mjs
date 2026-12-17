// Reads the blog posts in site/blog/ for the release pages script and the tests. Front matter uses the YAML parser
// in the Docusaurus dependency tree (js-yaml; no new dependency).
import {existsSync, readFileSync, readdirSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import yaml from 'js-yaml';

// The one tag set of the Blog (site/blog/tags.yml). A post with another tag fails the Docusaurus build (onInlineTags).
export const FIXED_TAGS = ['point-of-view', 'stack', 'security', 'audit', 'comparison', 'release', 'how-to'];

// The Blog plugin options in docusaurus.config.ts; the build tests use the same values.
export const POSTS_PER_PAGE = 10;
export const FEED_LIMIT = 20;

export function parseFrontMatter(text) {
  const m = text.match(/^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)/);
  if (!m) return {data: {}, body: text};
  const loaded = yaml.load(m[1]);
  const data = loaded == null ? {} : loaded;
  if (typeof data !== 'object' || Array.isArray(data)) throw new Error('front matter must be a YAML object');
  // js-yaml reads an unquoted YYYY-MM-DD date as a Date; keep it as the YYYY-MM-DD string the blog scripts use.
  if (data.date instanceof Date) data.date = data.date.toISOString().slice(0, 10);
  return {data, body: text.slice(m[0].length)};
}

// The permalink of a Blog post: its slug, or the dated address Docusaurus makes from a YYYY-MM-DD-<name>.md file.
export function blogPermalink({slug, date, file = ''}) {
  if (slug) return `/blog/${String(slug).replace(/^\/+/, '')}`;
  const named = file.match(/^(\d{4})-(\d{2})-(\d{2})-(.+)\.mdx?$/);
  if (named) return `/blog/${named[1]}/${named[2]}/${named[3]}/${named[4]}`;
  if (date) {
    const [y, m, d] = String(date).slice(0, 10).split('-');
    if (y && m && d) return `/blog/${y}/${m}/${d}/${file.replace(/\.mdx?$/, '')}`;
  }
  return `/blog/${file.replace(/\.mdx?$/, '')}`;
}

export function readBlogPosts(dir) {
  const folder = dir instanceof URL ? fileURLToPath(dir) : String(dir);
  if (!existsSync(folder)) return [];
  return readdirSync(folder)
    .filter((f) => /\.mdx?$/.test(f) && !f.startsWith('_'))
    .sort()
    .map((file) => {
      const text = readFileSync(join(folder, file), 'utf8');
      const {data, body} = parseFrontMatter(text);
      return {file, ...data, body, permalink: blogPermalink({...data, file})};
    });
}

export function readReleasePosts(dir) {
  return readBlogPosts(dir).filter((p) => p.release_version !== undefined);
}

// The number of sentences in a description or summary. Periods inside numbers and names such as 0.7.0 do not count.
export function sentenceCount(text) {
  const s = String(text).trim();
  if (!s) return 0;
  return s.split(/(?<=[.!?])(?:\s+|$)/).filter((x) => x.trim()).length;
}
