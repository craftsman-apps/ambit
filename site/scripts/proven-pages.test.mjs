import {test} from 'node:test';
import assert from 'node:assert/strict';
import {cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {checkProvenBuild, provenPageProblems} from './check-proven-pages.mjs';
import {provenRoutes} from '../plugins/proven.mjs';
import {readReports} from './proven-lib.mjs';
import {reportDescription, reportTitle} from '../src/components/proven/meta.ts';

const RECORDED = fileURLToPath(new URL('./testdata/ambit-proven-0.9.0.json', import.meta.url));
const page = (v, extra = '') => `<html><head><title data-rh="true">Ambit Proven report: v${v} | Ambit</title><meta data-rh="true" name="description" content="Ambit Proven report: v${v}. The results of every check."></head><body><h1>Ambit Proven report: v${v}</h1>${extra}</body></html>`;

test('a version gets /proven/v<version>, and the newest also /proven', () => {
  const reports = [{version: '0.9.1'}, {version: '0.9.0'}, {version: '0.9.0-rc.2'}];
  assert.deepEqual(provenRoutes(reports).map((r) => [r.path, r.version]),
    [['/proven/v0.9.1', '0.9.1'], ['/proven/v0.9.0', '0.9.0'], ['/proven/v0.9.0-rc.2', '0.9.0-rc.2'], ['/proven', '0.9.1']]);
  assert.deepEqual(provenRoutes([]), []);
});

test('the title, h1 and description helpers say "Ambit Proven report: v<version>"', () => {
  assert.equal(reportTitle('0.9.0'), 'Ambit Proven report: v0.9.0');
  const d = reportDescription('0.9.0');
  assert.ok(d.startsWith('Ambit Proven report: v0.9.0.') && d.length >= 50 && d.length <= 160, `${d.length}`);
});

test('a built page needs the title, one h1 and the description', () => {
  assert.deepEqual(provenPageProblems(page('0.9.0'), '0.9.0'), []);
  assert.equal(provenPageProblems(page('0.9.0'), '0.9.1').length, 3);
  assert.match(provenPageProblems(page('0.9.0', '<h1>x</h1>'), '0.9.0')[0], /2 h1/);
});

test('every report in the data folder has its page and /proven is the newest', () => {
  const root = mkdtempSync(join(tmpdir(), 'proven-pages-'));
  try {
    const data = join(root, 'data');
    mkdirSync(data);
    cpSync(RECORDED, join(data, '0.9.0.json'));
    writeFileSync(join(data, '0.9.1.json'), JSON.stringify({...JSON.parse(readFileSync(RECORDED, 'utf8')), version: '0.9.1', tag: 'v0.9.1'}));
    const build = join(root, 'build');
    mkdirSync(join(build, 'proven'), {recursive: true});
    writeFileSync(join(build, 'proven', 'v0.9.0.html'), page('0.9.0'));
    writeFileSync(join(build, 'proven.html'), page('0.9.1'));
    const problems = checkProvenBuild(build, data);
    assert.deepEqual(problems, ['proven/v0.9.1: no built page (' + join(build, 'proven/v0.9.1.html') + ')']);
    writeFileSync(join(build, 'proven', 'v0.9.1.html'), page('0.9.1'));
    assert.deepEqual(checkProvenBuild(build, data), []);
    writeFileSync(join(build, 'proven.html'), page('0.9.0'));
    assert.match(checkProvenBuild(build, data)[0], /^proven: /);
    assert.deepEqual(checkProvenBuild(build, join(root, 'none')), []);
  } finally { rmSync(root, {recursive: true, force: true}); }
});

test('the reports committed in src/data/proven are valid', () => {
  const dir = fileURLToPath(new URL('../src/data/proven', import.meta.url));
  assert.doesNotThrow(() => readReports(dir));
});

