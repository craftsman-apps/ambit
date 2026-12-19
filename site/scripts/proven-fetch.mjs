// Copy the Ambit Proven report of a release into the site and write the data of the homepage strip.
//   node scripts/proven-fetch.mjs <version> [--file <path to ambit-proven-<version>.json>] [--data <folder>]
// Without --file the report is downloaded from the GitHub release v<version> (`gh release download`, needs the GitHub CLI).
// Writes <data>/proven/<version>.json and, when <version> is the newest report in that folder, <data>/ambit-proven.json
// ({ version, checkedAt, marks: [{ id, label, value, detail, href }] }, read by the homepage). The default <data> is
// site/src/data. The site build itself uses no network: it reads these files. The release checklist runs this in a small
// pull request after the release tag and before the site tag.
import {execFileSync} from 'node:child_process';
import {mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {compareVersions, isVersion, readReports, reportProblems, stripData} from './proven-lib.mjs';

const REPO = 'craftsman-apps/ambit';

export function fetchProven(version, {file, data, log = console.log} = {}) {
  if (!isVersion(version)) throw new Error(`"${version}" is not a version like 0.9.0 (no leading v)`);
  const dataDir = data ?? fileURLToPath(new URL('../src/data/', import.meta.url));
  let text;
  if (file) {
    text = readFileSync(file, 'utf8');
  } else {
    const tmp = mkdtempSync(join(tmpdir(), 'proven-'));
    try {
      const asset = `ambit-proven-${version}.json`;
      execFileSync('gh', ['release', 'download', `v${version}`, '--repo', REPO, '--pattern', asset, '--dir', tmp], {stdio: ['ignore', 'inherit', 'inherit']});
      text = readFileSync(join(tmp, asset), 'utf8');
    } finally {
      rmSync(tmp, {recursive: true, force: true});
    }
  }
  const report = JSON.parse(text);
  const problems = reportProblems(report, version);
  if (problems.length) throw new Error(`the report for ${version} is not valid:\n- ${problems.join('\n- ')}`);
  const provenDir = join(dataDir, 'proven');
  mkdirSync(provenDir, {recursive: true});
  writeFileSync(join(provenDir, `${version}.json`), `${JSON.stringify(report, null, 2)}\n`);
  log(`wrote ${join(provenDir, `${version}.json`)}`);
  // The strip shows the newest report; a back-filled older report never replaces it.
  const newest = readReports(provenDir)[0].version;
  if (compareVersions(version, newest) === 0) {
    writeFileSync(join(dataDir, 'ambit-proven.json'), `${JSON.stringify(stripData(report), null, 2)}\n`);
    log(`wrote ${join(dataDir, 'ambit-proven.json')} (${report.marks.length} marks)`);
  } else {
    log(`${version} is older than ${newest}: ambit-proven.json is unchanged`);
  }
  return report;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  const opt = (name) => {
    const i = args.indexOf(name);
    if (i < 0) return undefined;
    const [v] = args.splice(i, 2).slice(1);
    return v;
  };
  const file = opt('--file');
  const data = opt('--data');
  if (args.length !== 1) {
    console.error('usage: node scripts/proven-fetch.mjs <version> [--file <report.json>] [--data <folder>]');
    process.exit(2);
  }
  try {
    fetchProven(args[0], {file, data});
  } catch (err) {
    console.error(`error: ${err.message}`);
    process.exit(1);
  }
}
