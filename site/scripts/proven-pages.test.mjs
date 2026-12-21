import {test} from 'node:test';
import assert from 'node:assert/strict';
import {cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {spawnSync} from 'node:child_process';
import {checkProvenBuild, overviewProblems, provenPageProblems, stripCheck} from './check-proven-pages.mjs';
import {provenRoutes} from '../plugins/proven.mjs';
import {readReports, stripData} from './proven-lib.mjs';
import {OVERVIEW_DESCRIPTION, OVERVIEW_TITLE, reportDescription, reportTitle} from '../src/components/proven/meta.ts';

const RECORDED = fileURLToPath(new URL('./testdata/ambit-proven-0.9.0.json', import.meta.url));
const overview = (extra = '') => `<html><head><title data-rh="true">${OVERVIEW_TITLE} | Ambit</title><meta data-rh="true" name="description" content="${OVERVIEW_DESCRIPTION}"></head><body><h1>Ambit Proven</h1>${extra}</body></html>`;
const page = (v, extra = '') => `<html><head><title data-rh="true">Ambit Proven report: v${v} | Ambit</title><meta data-rh="true" name="description" content="Ambit Proven report: v${v}. The results of every check."><link data-rh="true" rel="canonical" href="https://ambitproject.dev/proven/v${v}"></head><body><h1>Ambit Proven report: v${v}</h1>${extra}</body></html>`;

test('a version gets /proven/v<version>, and /proven is the overview', () => {
  const reports = [{version: '0.9.1'}, {version: '0.9.0'}, {version: '0.9.0-rc.2'}];
  assert.deepEqual(provenRoutes(reports).map((r) => [r.path, r.version]),
    [['/proven/v0.9.1', '0.9.1'], ['/proven/v0.9.0', '0.9.0'], ['/proven/v0.9.0-rc.2', '0.9.0-rc.2'], ['/proven', '0.9.1']]);
  assert.deepEqual(provenRoutes(reports).filter((r) => r.overview).map((r) => r.path), ['/proven']);
  assert.deepEqual(provenRoutes([]), []);
});

test('the title, h1 and description helpers say "Ambit Proven report: v<version>"', () => {
  assert.equal(reportTitle('0.9.0'), 'Ambit Proven report: v0.9.0');
  const d = reportDescription('0.9.0');
  assert.ok(d.startsWith('Ambit Proven report: v0.9.0.') && d.length >= 50 && d.length <= 160, `${d.length}`);
});

test('a built page needs the title, one h1, the description and one canonical to its versioned page', () => {
  assert.deepEqual(provenPageProblems(page('0.9.0'), '0.9.0'), []);
  assert.equal(provenPageProblems(page('0.9.0'), '0.9.1').length, 4);
  assert.match(provenPageProblems(page('0.9.0', '<h1>x</h1>'), '0.9.0')[0], /2 h1/);
  const selfCanonical = page('0.9.0').replace('https://ambitproject.dev/proven/v0.9.0', 'https://ambitproject.dev/proven');
  assert.match(provenPageProblems(selfCanonical, '0.9.0')[0], /canonical link is not https:\/\/ambitproject.dev\/proven\/v0\.9\.0/);
  const noCanonical = page('0.9.0').replace(/<link[^>]+rel="canonical"[^>]*>/, '');
  assert.equal(provenPageProblems(noCanonical, '0.9.0').length, 1);
});

test('the overview needs its own title, one h1, its description and no canonical link to a report', () => {
  assert.deepEqual(overviewProblems(overview()), []);
  assert.equal(overviewProblems(page('0.9.0')).length, 4);
  assert.match(overviewProblems(overview('<link rel="canonical" href="https://ambitproject.dev/proven/v0.9.0">'))[0], /canonical link points to a report/);
  assert.match(overviewProblems(overview('<h1>x</h1>'))[0], /2 h1/);
});

test('every report in the data folder has its page and /proven is the overview', () => {
  const root = mkdtempSync(join(tmpdir(), 'proven-pages-'));
  try {
    const data = join(root, 'data');
    mkdirSync(data);
    cpSync(RECORDED, join(data, '0.9.0.json'));
    writeFileSync(join(data, '0.9.1.json'), JSON.stringify({...JSON.parse(readFileSync(RECORDED, 'utf8')), version: '0.9.1', tag: 'v0.9.1'}));
    const build = join(root, 'build');
    mkdirSync(join(build, 'proven'), {recursive: true});
    writeFileSync(join(build, 'proven', 'v0.9.0.html'), page('0.9.0'));
    writeFileSync(join(build, 'proven.html'), overview());
    const problems = checkProvenBuild(build, data);
    assert.deepEqual(problems, ['proven/v0.9.1: no built page (' + join(build, 'proven/v0.9.1.html') + ')']);
    writeFileSync(join(build, 'proven', 'v0.9.1.html'), page('0.9.1'));
    assert.deepEqual(checkProvenBuild(build, data), []);
    writeFileSync(join(build, 'proven.html'), page('0.9.0'));
    assert.match(checkProvenBuild(build, data)[0], /^proven: /);
    rmSync(join(build, 'proven.html'));
    assert.match(checkProvenBuild(build, data)[0], /^proven: no built page/);
    assert.deepEqual(checkProvenBuild(build, join(root, 'none')), []);
  } finally { rmSync(root, {recursive: true, force: true}); }
});

test('the reports committed in src/data/proven are valid (the folder is absent until the first release report)', () => {
  const dir = fileURLToPath(new URL('../src/data/proven', import.meta.url));
  assert.doesNotThrow(() => existsSync(dir) && readReports(dir));
});


test('a site tag needs the strip of the newest report; a release tag without its report skips the deploy; other builds are not checked', () => {
  const root = mkdtempSync(join(tmpdir(), 'proven-strip-'));
  try {
    const data = join(root, 'proven');
    mkdirSync(data);
    const recorded = JSON.parse(readFileSync(RECORDED, 'utf8'));
    const strip = join(root, 'ambit-proven.json');
    const writeStrip = (s) => writeFileSync(strip, JSON.stringify(s));
    const NOTHING = {problems: [], skipDeploy: false, notice: ''};
    // Not deploying: pull requests ('12/merge' or no tag), prerelease tags, branches.
    writeStrip({version: '0.0.0', checkedAt: '2026-12-15', marks: []});
    for (const ref of ['', '12/merge', 'v0.9.0-rc.2', 'main']) assert.deepEqual(stripCheck(ref, strip, data), NOTHING, ref);
    // A site tag with no report: the placeholder must not go live.
    assert.match(stripCheck('site-2027-01-21', strip, data).problems[0], /no report in src\/data\/proven/);
    // A stable release tag whose report is not there yet: no deploy, a notice, and the build succeeds.
    const skipped = stripCheck('v0.9.0', strip, data);
    assert.deepEqual([skipped.problems, skipped.skipDeploy], [[], true]);
    assert.match(skipped.notice, /the report of this version is added after the release run.*goes live from a site tag/);
    writeFileSync(join(data, '0.9.0.json'), JSON.stringify(recorded));
    // The report is there, the strip is the old one: both fail (a deploy would carry marks of no report).
    assert.match(stripCheck('v0.9.0', strip, data).problems[0], /ambit-proven\.json \(version 0\.0\.0\) is not the strip of the report of 0\.9\.0/);
    assert.match(stripCheck('site-2027-01-21', strip, data).problems[0], /is not the strip of the report of 0\.9\.0/);
    writeStrip(stripData(recorded));
    assert.deepEqual(stripCheck('v0.9.0', strip, data), NOTHING);
    assert.deepEqual(stripCheck('site-2027-01-21', strip, data), NOTHING);
    // A strip changed by hand (one mark) is not the strip of the report.
    writeStrip({...stripData(recorded), marks: stripData(recorded).marks.slice(1)});
    assert.equal(stripCheck('v0.9.0', strip, data).problems.length, 1);
    // v0.9.1 has no report yet: the report of 0.9.0 does not stand for it, the deploy is skipped.
    writeStrip(stripData(recorded));
    assert.equal(stripCheck('v0.9.1', strip, data).skipDeploy, true);
    // The strip file cannot be read.
    assert.match(stripCheck('v0.9.0', join(root, 'missing.json'), data).problems[0], /cannot be read/);
  } finally { rmSync(root, {recursive: true, force: true}); }
});

test('the check writes deploy=false to GITHUB_OUTPUT for a release tag without its report, and fails a site tag', () => {
  const root = mkdtempSync(join(tmpdir(), 'proven-cli-'));
  try {
    const out = join(root, 'output');
    writeFileSync(out, '');
    const script = fileURLToPath(new URL('./check-proven-pages.mjs', import.meta.url));
    const build = join(root, 'build');
    mkdirSync(join(build, 'proven'), {recursive: true});
    // The committed data of the repository: readReports of src/data/proven decides what pages are needed; use an empty build for no reports.
    const env = (ref) => ({...process.env, GITHUB_REF_TYPE: 'tag', GITHUB_REF_NAME: ref, GITHUB_OUTPUT: out});
    const dataDir = fileURLToPath(new URL('../src/data/proven', import.meta.url));
    const reports = existsSync(dataDir) ? readReports(dataDir) : [];
    for (const r of reports) { writeFileSync(join(build, 'proven', `v${r.version}.html`), page(r.version)); }
    if (reports.length) writeFileSync(join(build, 'proven.html'), overview());
    const release = spawnSync(process.execPath, [script, build], {encoding: 'utf8', env: env('v99.0.0')});
    assert.equal(release.status, 0, release.stderr);
    assert.match(release.stdout, /::notice title=The site is not deployed from this tag::v99\.0\.0: the report of this version is added after the release run/);
    assert.equal(readFileSync(out, 'utf8'), 'deploy=false\n');
    const siteTag = spawnSync(process.execPath, [script, build], {encoding: 'utf8', env: env('site-2027-01-21')});
    // With no report the site tag fails; with the committed reports the committed strip is the strip of the newest one, so it passes.
    if (reports.length) {
      assert.equal(siteTag.status, 0, siteTag.stderr);
    } else {
      assert.equal(siteTag.status, 1);
      assert.match(siteTag.stderr, /is not the strip of the report of|no report in src\/data\/proven/);
    }
  } finally { rmSync(root, {recursive: true, force: true}); }
});
