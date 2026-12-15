import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync, readdirSync} from 'node:fs';
const site = readFileSync(new URL('../../.github/workflows/site.yml', import.meta.url), 'utf8');
const ci = readFileSync(new URL('../../.github/scripts/changes.sh', import.meta.url), 'utf8');

test('site workflow only for site files', () => {
  for (const p of ['"docs/**"', '"site/**"', '"README.md"', '".github/workflows/**"']) assert.ok(site.includes(p), p);
  assert.equal((site.match(/paths:/g) || []).length, 1);
});
test('the live site deploys only from a release tag or a site-* tag, never from main', () => {
  assert.ok(site.includes('push: { tags: ["v*", "site-*"] }'));
  assert.ok(!/branches: \[main\]/.test(site));
  assert.ok(site.includes("startsWith(github.ref, 'refs/tags/site-')"));
  assert.ok(site.includes("!contains(github.ref_name, '-')"), 'prerelease tags do not deploy');
});
test('site job names cannot collide with the required check "build"', () => {
  assert.ok(/^  site-build:/m.test(site) && /^  site-deploy:/m.test(site));
  assert.ok(!/^  build:/m.test(site));
});
test('deploy never runs for fork pull requests', () => {
  assert.ok(site.includes("github.event.pull_request.head.repo.full_name == github.repository"));
});
test('ci.yml treats site/ and the site workflow as documentation-only', () => {
  assert.ok(ci.includes('docs/* | site/*') && ci.includes('.github/workflows/site.yml'));
});
test('README address check has no allow-list left', () => {
  const pkg = readFileSync(new URL('../package.json', import.meta.url), 'utf8');
  assert.ok(!/check-readme-urls\.mjs \.\.\/README\.md build \S/.test(pkg));
});

// Token permissions: every workflow starts from nothing or read-only and writes per job (OpenSSF Scorecard, Token-Permissions).
const workflowDir = new URL('../../.github/workflows/', import.meta.url);
const workflows = readdirSync(workflowDir).filter((f) => /\.ya?ml$/.test(f)).map((f) => [f, readFileSync(new URL(f, workflowDir), 'utf8')]);
// The entries of the permissions mapping that starts on line m (flow style `{ a: read }` or a block of indented lines).
function permissionEntries(text, re) {
  const m = re.exec(text);
  if (!m) return null;
  const rest = m[1].replace(/#.*$/, '').trim();
  if (rest.startsWith('{')) return Object.fromEntries(rest.replace(/[{}]/g, '').split(',').map((x) => x.trim()).filter(Boolean).map((x) => x.split(/:\s*/)));
  const out = {};
  for (const l of text.slice(m.index + m[0].length).split('\n').slice(1)) {
    const kv = /^\s+([\w-]+):\s*(\w+)\s*$/.exec(l);
    if (!kv) break;
    out[kv[1]] = kv[2];
  }
  return out;
}
const workflowPermissions = (text) => permissionEntries(text, /^permissions:(.*)$/m);
const jobBlock = (text, job) => new RegExp(`^  ${job}:\\n(?:(?:    .*)?\\n)+`, 'm').exec(text)?.[0] ?? '';
const jobPermissions = (text, job) => permissionEntries(jobBlock(text, job), /^    permissions:(.*)$/m);

test('every workflow has workflow-level permissions that are empty or read-only', () => {
  assert.ok(workflows.length >= 7);
  for (const [name, text] of workflows) {
    const p = workflowPermissions(text);
    assert.ok(p, `${name}: no workflow-level permissions`);
    for (const [k, v] of Object.entries(p)) assert.ok(v === 'read' || v === 'none', `${name}: workflow-level ${k}: ${v}`);
  }
});
test('presets-contract writes issues in its job only', () => {
  const t = workflows.find(([n]) => n === 'presets-contract.yml')[1];
  assert.deepEqual(workflowPermissions(t), {contents: 'read'});
  assert.deepEqual(jobPermissions(t, 'contract'), {contents: 'read', issues: 'write'});
  assert.ok(t.includes('"issue","create"'), 'the job still opens an issue');
});
test('the scorecard workflow follows the restrictions for publishing results', () => {
  const t = workflows.find(([n]) => n === 'scorecard.yml')[1];
  assert.deepEqual(workflowPermissions(t), {});
  assert.deepEqual(jobPermissions(t, 'analysis'), {'security-events': 'write', 'id-token': 'write', contents: 'read', actions: 'read'});
  assert.ok(!/^(env|defaults):/m.test(t), 'no workflow-level env or defaults');
  assert.ok(/publish_results: true/.test(t));
  assert.ok(/ossf\/scorecard-action@[0-9a-f]{40} # v\d/.test(t), 'pinned by commit SHA');
  const codeql = /github\/codeql-action\/init@([0-9a-f]{40})/.exec(workflows.find(([n]) => n === 'codeql.yml')[1])[1];
  assert.ok(t.includes(`github/codeql-action/upload-sarif@${codeql} `), 'the same codeql-action pin as codeql.yml');
  assert.ok(!/^\s+run:/m.test(t), 'no run step in the job that publishes');
});
