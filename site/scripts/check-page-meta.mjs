import {existsSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';

// Bing URL Inspection flags titles over 70 characters (including the " | Ambit" suffix) and descriptions outside 50 to 160.
// A title under 30 characters does not say what the page is.
export const TITLE_MIN = 30;
export const TITLE_MAX = 70;
export const DESCRIPTION_MIN = 50;
export const DESCRIPTION_MAX = 160;

const ENTITIES = {amp: '&', lt: '<', gt: '>', quot: '"', apos: "'"};

export function decodeHtml(text) {
  return text.replace(/&(#x[0-9a-f]+|#\d+|amp|lt|gt|quot|apos);/gi, (all, e) => {
    if (e[0] === '#') {
      const code = e[1].toLowerCase() === 'x' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10);
      return Number.isFinite(code) ? String.fromCodePoint(code) : all;
    }
    return ENTITIES[e.toLowerCase()] ?? all;
  });
}

// One problem line per limit missed, for a single built page.
export function pageMetaProblems(html) {
  const problems = [];
  const titleMatch = /<title[^>]*>([\s\S]*?)<\/title>/i.exec(html);
  if (!titleMatch) problems.push('no <title>');
  else {
    const title = decodeHtml(titleMatch[1]).trim();
    if (title.length < TITLE_MIN) problems.push(`title is ${title.length} characters (must be at least ${TITLE_MIN}): ${title}`);
    if (title.length > TITLE_MAX) problems.push(`title is ${title.length} characters (limit ${TITLE_MAX}): ${title}`);
  }
  const meta = /<meta\b[^>]*\bname=["']description["'][^>]*>/i.exec(html);
  if (!meta) problems.push('no meta description');
  else {
    const content = /\bcontent="([^"]*)"/i.exec(meta[0]) ?? /\bcontent='([^']*)'/i.exec(meta[0]);
    if (!content) problems.push('meta description has no content');
    else {
      const description = decodeHtml(content[1]).trim();
      if (description.length < DESCRIPTION_MIN || description.length > DESCRIPTION_MAX) {
        problems.push(`description is ${description.length} characters (must be ${DESCRIPTION_MIN} to ${DESCRIPTION_MAX}): ${description}`);
      }
    }
  }
  return problems;
}

export function sitemapUrls(sitemapXml) {
  return [...sitemapXml.matchAll(/<loc>([^<]+)<\/loc>/g)].map(m => decodeHtml(m[1]).trim());
}

// Every page in build/sitemap.xml, from its built HTML file (flat <path>.html or <path>/index.html).
export function buildMetaProblems(sitemapXml, buildDir) {
  const urls = sitemapUrls(sitemapXml);
  if (!urls.length) return ['sitemap has no <loc> entries'];
  const problems = [];
  for (const url of urls) {
    const pathname = decodeURIComponent(new URL(url).pathname).replace(/^\/+|\/+$/g, '');
    const candidates = pathname ? [`${pathname}.html`, join(pathname, 'index.html')] : ['index.html'];
    const file = candidates.map(c => join(buildDir, c)).find(existsSync);
    if (!file) {
      problems.push(`${url}: no built page (${candidates.join(' or ')})`);
      continue;
    }
    for (const problem of pageMetaProblems(readFileSync(file, 'utf8'))) problems.push(`${url}: ${problem}`);
  }
  return problems;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [buildDir = 'build'] = process.argv.slice(2);
  const sitemap = readFileSync(join(buildDir, 'sitemap.xml'), 'utf8');
  const problems = buildMetaProblems(sitemap, buildDir);
  if (problems.length) {
    console.error(`sitemap pages outside the title or description limits:\n${problems.join('\n')}`);
    process.exit(1);
  }
  console.log(`all ${sitemapUrls(sitemap).length} sitemap pages have a title of ${TITLE_MIN} to ${TITLE_MAX} characters and a description of ${DESCRIPTION_MIN} to ${DESCRIPTION_MAX} characters`);
}
