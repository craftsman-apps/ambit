import {test} from 'node:test';
import assert from 'node:assert/strict';
import {spawnSync} from 'node:child_process';
import {existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {fetchProven} from './proven-fetch.mjs';
import {compareVersions, readReports, reportProblems} from './proven-lib.mjs';

// scripts/testdata/ambit-proven-0.9.0.json is a report that hack/proven-report.py wrote from the recorded inputs of
// release-proof run 50300586887 (hack/testdata/proven/), with every input present.
const RECORDED = fileURLToPath(new URL('./testdata/ambit-proven-0.9.0.json', import.meta.url));
const recorded = () => JSON.parse(readFileSync(RECORDED, 'utf8'));
const tmp = () => mkdtempSync(join(tmpdir(), 'proven-test-'));
const quiet = () => {};
const writeReport = (dir, report) => { const f = join(dir, 'report.json'); writeFileSync(f, JSON.stringify(report)); return f; };

test('the recorded report is valid', () => {
  assert.deepEqual(reportProblems(recorded(), '0.9.0'), []);
});

test('proven-fetch writes the released file and the data of the homepage strip, with the shape the homepage reads', () => {
  const data = tmp();
  try {
    fetchProven('0.9.0', {file: RECORDED, data, log: quiet});
    assert.deepEqual(JSON.parse(readFileSync(join(data, 'proven', '0.9.0.json'), 'utf8')), recorded());
    const strip = JSON.parse(readFileSync(join(data, 'ambit-proven.json'), 'utf8'));
    assert.deepEqual(Object.keys(strip), ['version', 'checkedAt', 'marks']);
    assert.equal(strip.version, '0.9.0');
    assert.equal(strip.checkedAt, '2027-01-20');
    assert.deepEqual(strip.marks, recorded().marks);
    assert.equal(strip.marks.length, 8);
    for (const m of strip.marks) {
      assert.deepEqual(Object.keys(m), ['id', 'label', 'value', 'detail', 'href']);
      assert.ok(m.value.trim() !== '' && m.href.startsWith('/proven#'));
    }
  } finally { rmSync(data, {recursive: true, force: true}); }
});

test('an older release does not replace the strip, and a newer one does; a release candidate is older than its release', () => {
  const data = tmp();
  try {
    fetchProven('0.9.0', {file: RECORDED, data, log: quiet});
    const older = {...recorded(), version: '0.9.0-rc.2', tag: 'v0.9.0-rc.2', date: '2027-01-16', marks: recorded().marks.slice(0, 2)};
    fetchProven('0.9.0-rc.2', {file: writeReport(data, older), data, log: quiet});
    assert.equal(JSON.parse(readFileSync(join(data, 'ambit-proven.json'), 'utf8')).version, '0.9.0');
    assert.deepEqual(readdirSync(join(data, 'proven')).sort(), ['0.9.0-rc.2.json', '0.9.0.json']);
    const newer = {...recorded(), version: '0.9.1', tag: 'v0.9.1', date: '2027-02-03', marks: recorded().marks.slice(0, 3)};
    fetchProven('0.9.1', {file: writeReport(data, newer), data, log: quiet});
    const strip = JSON.parse(readFileSync(join(data, 'ambit-proven.json'), 'utf8'));
    assert.deepEqual([strip.version, strip.checkedAt, strip.marks.length], ['0.9.1', '2027-02-03', 3]);
    assert.deepEqual(readReports(join(data, 'proven')).map((r) => r.version), ['0.9.1', '0.9.0', '0.9.0-rc.2']);
  } finally { rmSync(data, {recursive: true, force: true}); }
});

test('version order follows Semantic Versioning', () => {
  const sorted = ['0.9.0', '0.10.0', '0.9.0-rc.10', '0.9.0-rc.2', '0.9.0-alpha', '1.0.0'].sort(compareVersions);
  assert.deepEqual(sorted, ['0.9.0-alpha', '0.9.0-rc.2', '0.9.0-rc.10', '0.9.0', '0.10.0', '1.0.0']);
});

test('a report that is not valid is refused and nothing is written', () => {
  const cases = {
    'another version': (r) => ({...r, version: '0.9.1', tag: 'v0.9.1'}),
    'wrong schema': (r) => ({...r, schema: 'ambit.proven-report/v2'}),
    'a check that did not run but has a value': (r) => ({...r, checks: r.checks.map((c, i) => (i === 0 ? {...c, status: 'not_run', reason: 'x', value: 'Score 6.0 / 10'} : c))}),
    'a check that ran without a value': (r) => ({...r, checks: r.checks.map((c, i) => (i === 0 ? {...c, value: null} : c))}),
    'a check that did not run without a reason': (r) => ({...r, checks: r.checks.map((c, i) => (i === 0 ? {...c, status: 'not_run', value: null, reason: ''} : c))}),
    'nine marks': (r) => ({...r, marks: [...r.marks, r.marks[0]]}),
    'a mark without a value': (r) => ({...r, marks: r.marks.map((m, i) => (i === 0 ? {...m, value: '  '} : m))}),
    'a short commit': (r) => ({...r, commit: '9c1689a'}),
    'no list of blocking checks': (r) => ({...r, blocking: undefined}),
  };
  for (const [name, change] of Object.entries(cases)) {
    const data = tmp();
    try {
      assert.throws(() => fetchProven('0.9.0', {file: writeReport(data, change(recorded())), data, log: quiet}), /not valid/, name);
      assert.ok(!existsSync(join(data, 'proven')) && !existsSync(join(data, 'ambit-proven.json')), `${name}: nothing may be written`);
    } finally { rmSync(data, {recursive: true, force: true}); }
  }
});

test('a version with a leading v or a path is refused', () => {
  for (const bad of ['v0.9.0', '../0.9.0', '0.9', '']) assert.throws(() => fetchProven(bad, {file: RECORDED, data: tmp(), log: quiet}), /not a version/, bad);
});

test('the command prints what it wrote, and exits 2 without a version and 1 for a bad file', () => {
  const data = tmp();
  try {
    const script = fileURLToPath(new URL('./proven-fetch.mjs', import.meta.url));
    const ok = spawnSync(process.execPath, [script, '0.9.0', '--file', RECORDED, '--data', data], {encoding: 'utf8'});
    assert.equal(ok.status, 0, ok.stderr);
    assert.match(ok.stdout, /ambit-proven\.json \(8 marks\)/);
    assert.equal(spawnSync(process.execPath, [script], {encoding: 'utf8'}).status, 2);
    const bad = spawnSync(process.execPath, [script, '0.9.1', '--file', RECORDED, '--data', data], {encoding: 'utf8'});
    assert.equal(bad.status, 1);
    assert.match(bad.stderr, /the report is for version 0\.9\.0, not 0\.9\.1/);
  } finally { rmSync(data, {recursive: true, force: true}); }
});
