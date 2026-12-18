// After `npm run build`: every report in src/data/proven has a page build/proven/v<version>.html with the title and the h1
// "Ambit Proven report: v<version>", /proven is the newest one, and the pages link only to pages and anchors that exist
// (Docusaurus checks that itself: onBrokenLinks and onBrokenAnchors are set to throw). Usage: node scripts/check-proven-pages.mjs build
import {existsSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {readReports} from './proven-lib.mjs';

const decode = (s) => s.replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#x27;/g, "'");

// The problems of one built page for a version, as plain sentences.
export function provenPageProblems(html, version) {
  const want = `Ambit Proven report: v${version}`;
  const out = [];
  const title = /<title[^>]*>([\s\S]*?)<\/title>/i.exec(html)?.[1];
  if (title === undefined || !decode(title).trim().startsWith(want)) out.push(`the title is not "${want}"`);
  const h1 = [...html.matchAll(/<h1[^>]*>([\s\S]*?)<\/h1>/gi)].map((m) => decode(m[1].replace(/<[^>]+>/g, '')).trim());
  if (h1.length !== 1 || h1[0] !== want) out.push(`the page has ${h1.length} h1, and it is not "${want}"`);
  const meta = /<meta\b[^>]*\bname="description"[^>]*>/i.exec(html)?.[0] ?? '';
  const description = decode(/\bcontent="([^"]*)"/i.exec(meta)?.[1] ?? '');
  if (!description.startsWith(`${want}.`)) out.push(`the meta description does not start with "${want}."`);
  return out;
}

export function checkProvenBuild(buildDir, dataDir) {
  if (!existsSync(dataDir)) return [];
  const reports = readReports(dataDir);
  const problems = [];
  const page = (path, version) => {
    const file = join(buildDir, `${path}.html`);
    if (!existsSync(file)) return problems.push(`${path}: no built page (${file})`);
    for (const p of provenPageProblems(readFileSync(file, 'utf8'), version)) problems.push(`${path}: ${p}`);
  };
  for (const r of reports) page(`proven/v${r.version}`, r.version);
  if (reports.length) page('proven', reports[0].version);
  return problems;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const build = process.argv[2] ?? 'build';
  const problems = checkProvenBuild(build, fileURLToPath(new URL('../src/data/proven', import.meta.url)));
  if (problems.length) {
    console.error(problems.join('\n'));
    process.exit(1);
  }
  console.log('every report in src/data/proven has its page, title, h1 and description');
}
