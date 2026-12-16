// Reads the blog posts in site/blog/ for the release pages script and the tests. Front matter here is simple
// (strings, booleans and one-line lists), so this parser needs no dependency. Docusaurus itself uses js-yaml.
import {existsSync, readFileSync, readdirSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';

// The one tag set of the Blog (site/blog/tags.yml). A post with another tag fails the Docusaurus build (onInlineTags).
export const FIXED_TAGS = ['point-of-view', 'stack', 'security', 'audit', 'comparison', 'release', 'how-to'];

function parseScalar(raw) {
  const s = raw.trim();
  if (s === 'true') return true;
  if (s === 'false') return false;
  if (s === 'null' || s === '~') return null;
  if (s.startsWith('"') && s.endsWith('"')) return JSON.parse(s);
  if (s.startsWith("'") && s.endsWith("'")) return s.slice(1, -1).replace(/''/g, "'");
  return s;
}

function parseValue(raw) {
  const s = raw.trim();
  if (s.startsWith('[') && s.endsWith(']')) {
    const inner = s.slice(1, -1).trim();
    if (!inner) return [];
    // Our lists hold simple tag or author keys; split on commas outside quotes.
    const out = [];
    let cur = '', quote = '';
    for (const ch of inner) {
      if (quote) { cur += ch; if (ch === quote) quote = ''; continue; }
      if (ch === '"' || ch === "'") { quote = ch; cur += ch; continue; }
      if (ch === ',') { out.push(parseScalar(cur)); cur = ''; continue; }
      cur += ch;
    }
    if (cur.trim()) out.push(parseScalar(cur));
    return out;
  }
  return parseScalar(s);
}

export function parseFrontMatter(text) {
  const m = text.match(/^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)/);
  if (!m) return {data: {}, body: text};
  const data = {};
  let listKey = null;
  for (const rawLine of m[1].split(/\r?\n/)) {
    const line = rawLine.replace(/\s+$/, '');
    if (!line.trim() || line.trim().startsWith('#')) continue;
    const item = line.match(/^\s*-\s+(.*)$/);
    if (item && listKey) { data[listKey].push(parseScalar(item[1])); continue; }
    const kv = line.match(/^([A-Za-z0-9_-]+):\s*(.*)$/);
    if (!kv) throw new Error(`front matter line not understood: ${line}`);
    const [, key, value] = kv;
    if (value === '') { data[key] = []; listKey = key; continue; }
    listKey = null;
    data[key] = parseValue(value);
  }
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
