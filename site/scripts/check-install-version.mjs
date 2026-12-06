import {readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';

const root = new URL('../../', import.meta.url);
// The pages that name the version a reader installs. The first two must contain at least one match.
export const PAGES = ['docs/install-by-hand.md', 'docs/install.md', 'docs/quick-start.md', 'deploy/argocd/ambit-validate-workflow.yaml'];
const REQUIRED = ['docs/install-by-hand.md', 'docs/install.md'];
const SEMVER = '\\d+\\.\\d+\\.\\d+(?:-[0-9A-Za-z.-]+)?';
// Only these four patterns are install versions (the image tag is the one that the example `ambit validate` workflow runs). Kubernetes versions, image tags and digests are not.
const PATTERNS = [`releases/download/v(${SEMVER})`, `--version (${SEMVER})`, `cmd/ambit@v(${SEMVER})`, `ambit-console:(${SEMVER})`];

// latestRelease is the first "## <version> (YYYY-MM-DD)" heading; "## Unreleased" and prereleases ("0.3.0-rc.1") do not match.
// The site build also reads it (docusaurus.config.ts) for the version on the homepage.
function latestHeading(changelog) {
  const m = changelog.match(/^## (\d+\.\d+\.\d+) \((\d{4}-\d{2}-\d{2})\)/m);
  if (!m) throw new Error('CHANGELOG.md has no "## <version> (YYYY-MM-DD)" heading');
  return m;
}
export function latestRelease(changelog) {
  return latestHeading(changelog)[1];
}
// latestReleaseDate is the date of that heading; the homepage shows it next to the version.
export function latestReleaseDate(changelog) {
  return latestHeading(changelog)[2];
}

// installVersionProblems returns one message per problem. pages maps a file name to its text.
export function installVersionProblems(changelog, pages) {
  const latest = latestRelease(changelog);
  const problems = [];
  for (const [file, text] of Object.entries(pages)) {
    let found = 0;
    text.split('\n').forEach((line, i) => {
      for (const p of PATTERNS) {
        for (const m of line.matchAll(new RegExp(p, 'g'))) {
          found++;
          if (m[1] !== latest) problems.push(`${file}:${i + 1}: install version ${m[1]}, latest release is ${latest}`);
        }
      }
    });
    if (!found && REQUIRED.includes(file)) {
      problems.push(`${file}: no install version found (releases/download/v<X>, --version <X>); the check would be off`);
    }
  }
  return problems;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const read = f => readFileSync(new URL(f, root), 'utf8');
  const problems = installVersionProblems(read('CHANGELOG.md'), Object.fromEntries(PAGES.map(f => [f, read(f)])));
  if (problems.length) { console.error(problems.join('\n')); process.exit(1); }
  console.log(`install pages name release ${latestRelease(read('CHANGELOG.md'))}`);
}
