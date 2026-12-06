import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {PAGES, latestRelease, latestReleaseDate, installVersionProblems} from './check-install-version.mjs';

const read = f => readFileSync(new URL(`../../${f}`, import.meta.url), 'utf8');
const CL = '# Changelog\n\n## Unreleased\n\n- x\n\n## 0.2.2 (2026-10-17)\n\n- y\n\n## 0.1.0 (2026-10-12)\n';
const good = 'R=https://github.com/o/r/releases/download/v0.2.2\nhelm install a --version 0.2.2\n';
const pages = (over = {}) => ({'docs/install-by-hand.md': good, 'docs/install.md': good, 'docs/quick-start.md': 'go install x/cmd/ambit@v0.2.2', ...over});

test('the real CHANGELOG and pages agree', () => {
  assert.deepEqual(installVersionProblems(read('CHANGELOG.md'), Object.fromEntries(PAGES.map(f => [f, read(f)]))), []);
});
test('Unreleased is skipped when picking the latest release', () => {
  assert.equal(latestRelease(CL), '0.2.2');
});
test('the date of the latest release comes from the same heading', () => {
  assert.equal(latestReleaseDate(CL), '2026-10-17');
  assert.equal(latestReleaseDate('## Unreleased\n\n## 1.0.0-rc.1 (2026-12-01)\n\n## 0.9.0 (2026-11-30)\n'), '2026-11-30');
  assert.throws(() => latestReleaseDate('# Changelog\n\n## Unreleased\n'), /no "## <version> \(YYYY-MM-DD\)" heading/);
});
test('an old version fails and names file, line and version', () => {
  const p = installVersionProblems(CL, pages({'docs/install.md': 'a\nb\nhelm install --version 0.1.0\n' + good}));
  assert.deepEqual(p, ['docs/install.md:3: install version 0.1.0, latest release is 0.2.2']);
});
test('each of the four patterns is checked', () => {
  const old = 'releases/download/v0.1.0 --version 0.1.0 cmd/ambit@v0.1.0 ghcr.io/o/ambit-console:0.1.0';
  assert.equal(installVersionProblems(CL, pages({'docs/quick-start.md': old})).length, 4);
});
test('the image tag in the example workflow is checked: an old tag fails, the latest passes', () => {
  const wf = 'deploy/argocd/ambit-validate-workflow.yaml';
  assert.deepEqual(installVersionProblems(CL, pages({[wf]: 'ghcr.io/o/ambit-console:0.2.2 validate /repo/ambit'})), []);
  assert.deepEqual(installVersionProblems(CL, pages({[wf]: 'a\nghcr.io/o/ambit-console:0.1.0 validate /repo/ambit'})), [`${wf}:2: install version 0.1.0, latest release is 0.2.2`]);
  assert.ok(PAGES.includes(wf));
});
test('a required page with no match fails; quick-start may have none', () => {
  assert.equal(installVersionProblems(CL, pages({'docs/install-by-hand.md': 'no versions here'})).length, 1);
  assert.deepEqual(installVersionProblems(CL, pages({'docs/quick-start.md': 'nothing'})), []);
});
test('--version <new version> and other numbers are ignored', () => {
  const text = good + 'helm upgrade --version <new version>\nKubernetes 1.30 image v0.1.0 sha256:0123\n';
  assert.deepEqual(installVersionProblems(CL, pages({'docs/install.md': text})), []);
});
test('latestRelease: the newest dated heading, prereleases skipped, error without one', () => {
  assert.equal(latestRelease('## Unreleased\n\n## 0.3.0 (2026-11-09)\n\n## 0.2.3 (2026-10-18)\n'), '0.3.0');
  assert.equal(latestRelease('## 0.4.0-rc.1 (2026-11-20)\n\n## 0.3.0 (2026-11-09)\n'), '0.3.0');
  assert.throws(() => latestRelease('# Changelog\n\n## Unreleased\n\n- x\n'), /no "## <version> \(YYYY-MM-DD\)" heading/);
});
