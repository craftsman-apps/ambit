// After `npm run build`: every report in src/data/proven has a page build/proven/v<version>.html with the title and the h1
// "Ambit Proven report: v<version>", /proven is the newest one, and the pages link only to pages and anchors that exist
// (Docusaurus checks that itself: onBrokenLinks and onBrokenAnchors are set to throw). Usage: node scripts/check-proven-pages.mjs build
import {appendFileSync, existsSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {decodeHtml as decode} from './check-page-meta.mjs';
import {isDeepStrictEqual} from 'node:util';
import {readReports, stripData} from './proven-lib.mjs';


function canonicalLinks(html) {
  return [...html.matchAll(/<link\b[^>]*>/gi)].map((m) => m[0])
    .filter((tag) => /\brel=["']canonical["']/i.test(tag))
    .map((tag) => /\bhref=["']([^"']+)["']/i.exec(tag)?.[1] ?? '');
}

// The problems of one built page for a version, as plain sentences. Both /proven/v<version> and /proven (the newest
// report's alias) carry the canonical link to /proven/v<version>.
export function provenPageProblems(html, version) {
  const want = `Ambit Proven report: v${version}`;
  const out = [];
  const title = /<title[^>]*>([^<]*)<\/title>/i.exec(html)?.[1];
  if (title === undefined || !decode(title).trim().startsWith(want)) out.push(`the title is not "${want}"`);
  const h1 = [...html.matchAll(/<h1[^>]*>([^<]*)<\/h1>/gi)].map((m) => decode(m[1]).trim());
  if (h1.length !== 1 || h1[0] !== want) out.push(`the page has ${h1.length} h1, and it is not "${want}"`);
  const meta = /<meta\b[^>]*\bname="description"[^>]*>/i.exec(html)?.[0] ?? '';
  const description = decode(/\bcontent="([^"]*)"/i.exec(meta)?.[1] ?? '');
  if (!description.startsWith(`${want}.`)) out.push(`the meta description does not start with "${want}."`);
  const canonical = `https://ambitproject.dev/proven/v${version}`;
  const canon = canonicalLinks(html);
  if (canon.length !== 1 || canon[0] !== canonical) out.push(`the canonical link is not ${canonical}`);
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

// The homepage strip (src/data/ambit-proven.json) is part of every deploy, and a deploy must not carry marks that no report stands
// behind (the placeholder of the homepage package, or an older release).
// - A site tag (site-...) deploys: the strip must be exactly the strip of the newest report in src/data/proven, or the build fails.
// - A stable release tag (v1.2.3) is made before its report exists (the release run makes the report; release checklist, step 7 adds it
//   after the tag). When src/data/proven has no report of that version, the deploy is skipped with a notice and the build succeeds. When
//   the report is there, the strip must be its strip, or the build fails.
// - Other builds (pull requests, prerelease tags, branches) are not checked.
// Returns {problems, skipDeploy, notice}.
export function stripCheck(ref, stripFile, reportsDir) {
  const result = {problems: [], skipDeploy: false, notice: ''};
  const stable = /^v\d+\.\d+\.\d+$/.test(ref ?? '');
  if (!stable && !/^site-./.test(ref ?? '')) return result;
  const reports = existsSync(reportsDir) ? readReports(reportsDir) : [];
  const report = stable ? reports.find((r) => r.version === ref.slice(1)) : reports[0];
  const fix = 'Run proven-fetch (release checklist, step 7) and push a site tag after that pull request is merged.';
  if (!report) {
    if (stable) return {...result, skipDeploy: true, notice: `${ref}: the report of this version is added after the release run, so the site is not deployed from this tag; the site goes live from a site tag. ${fix}`};
    result.problems.push(`${ref}: there is no report in src/data/proven, so the marks of the homepage have no report behind them. ${fix}`);
    return result;
  }
  let strip;
  try { strip = JSON.parse(readFileSync(stripFile, 'utf8')); } catch (err) { result.problems.push(`${ref}: ${stripFile} cannot be read: ${err.message}`); return result; }
  if (!isDeepStrictEqual(strip, stripData(report.report))) result.problems.push(`${ref}: src/data/ambit-proven.json (version ${strip?.version}) is not the strip of the report of ${report.version}. ${fix}`);
  return result;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const build = process.argv[2] ?? 'build';
  const reportsDir = fileURLToPath(new URL('../src/data/proven', import.meta.url));
  const ref = process.env.GITHUB_REF_TYPE === 'tag' ? process.env.GITHUB_REF_NAME : '';
  const strip = stripCheck(ref, fileURLToPath(new URL('../src/data/ambit-proven.json', import.meta.url)), reportsDir);
  const problems = [...checkProvenBuild(build, reportsDir), ...strip.problems];
  if (strip.skipDeploy) {
    console.log(`::notice title=The site is not deployed from this tag::${strip.notice}`);
    if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, 'deploy=false\n');
  }
  if (problems.length) {
    console.error(problems.join('\n'));
    process.exit(1);
  }
  console.log('every report in src/data/proven has its page, title, h1 and description');
}
