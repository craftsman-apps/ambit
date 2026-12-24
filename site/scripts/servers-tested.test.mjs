import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
const servers = JSON.parse(read('../src/data/servers-tested.json'));
const page = read('../src/pages/servers-tested.tsx');
const config = read('../docusaurus.config.ts');
const llms = read('../static/llms.txt');
const count = (result) => servers.filter((s) => s.result === result).length;
const total = servers.length;
const callWorks = count('tool call works');
const shows = count('shows its tools');
const needs = count('needs your settings or account');
const fails = count('does not start');
const working = callWorks + shows;
const notWorking = needs + fails;
const settingsRequired = servers.filter((s) => s.settingsRequired);
const YOUR_SETTINGS = 'Your own settings (the list marks them as required)';
const settingCell = (s) => s.setting || (s.settingsRequired ? YOUR_SETTINGS : 'None');
const noExtra = servers.filter((s) => settingCell(s) === 'None').length;

test('the servers-tested data file has 59 unique rows and the four plain results', () => {
  assert.equal(total, 59);
  assert.equal(new Set(servers.map((s) => s.name)).size, total);
  for (const s of servers) {
    assert.ok(typeof s.name === 'string' && s.name.trim().length > 0);
    assert.ok(['tool call works', 'shows its tools', 'needs your settings or account', 'does not start'].includes(s.result), s.name);
    assert.ok(typeof s.settingsRequired === 'boolean', `${s.name}: settingsRequired`);
    assert.ok(typeof s.setting === 'string' && !s.setting.includes('\n'), `${s.name}: setting`);
    assert.ok(typeof s.note === 'string' && !s.note.includes('\n'), `${s.name}: note`);
    assert.ok(s.note.length <= 120, `${s.name}: note is not short`);
    assert.ok(s.note.split(/(?<=[.!?])\s+/).filter(Boolean).length <= 1, `${s.name}: note has more than one sentence`);
  }
  assert.equal(callWorks, 6);
  assert.equal(shows, 39);
  assert.equal(needs, 9);
  assert.equal(fails, 5);
  assert.equal(working, 45);
  assert.equal(notWorking, 14);
});

test('the 24 rows whose list entry requires settings come from the group 2 names in the CSV', () => {
  assert.equal(settingsRequired.length, 24);
  assert.deepEqual(settingsRequired.map((s) => s.name).sort(), [
    'astra-db-mcp', 'brightdata-mcp', 'buildkite', 'clarity-mcp-server', 'crowdstrike-falcon', 'dolt',
    'elasticsearch', 'firecrawl', 'github', 'grafana', 'heroku', 'launchdarkly', 'mcp-clickhouse', 'mcp-redfish',
    'okta', 'perplexity-ask', 'redis', 'sentry', 'snyk', 'sonarqube', 'stripe', 'supabase', 'suse-multi-linux-manager', 'uyuni',
  ]);
  assert.equal(servers.filter((s) => settingCell(s) === YOUR_SETTINGS).length, 24);
  assert.equal(servers.filter((s) => settingCell(s) === 'None').length, 29);
});

test('the six servers with a setting show a temporary folder size and path, and HOME=/tmp where used', () => {
  const withSetting = servers.filter((s) => s.setting).map((s) => s.name).sort();
  assert.deepEqual(withSetting, ['aws-api', 'azure', 'dockerhub', 'playwright', 'plotting', 'redhat-linux']);
  const byName = Object.fromEntries(servers.map((s) => [s.name, s]));
  for (const name of ['playwright', 'aws-api', 'plotting', 'redhat-linux']) {
    assert.match(byName[name].setting, /temporaryFolder: \{sizeMiB: (64|128)\} at \/tmp/, name);
  }
  assert.match(byName.azure.setting, /temporaryFolder: \{sizeMiB: 64, mountPath: \/home\/mcp\}/);
  assert.match(byName.dockerhub.setting, /temporaryFolder: \{sizeMiB: 64, mountPath: \/app\/logs\}/);
  for (const name of ['playwright', 'aws-api', 'redhat-linux']) assert.ok(byName[name].setting.includes('HOME=/tmp'), name);
  for (const name of ['azure', 'dockerhub', 'plotting']) assert.ok(!byName[name].setting.includes('HOME='), name);
});

test('the text numbers on the servers-tested page match the data file: 59, 45, 6, 14 and 24', () => {
  const answer = `${working} of the ${total} container servers in ToolHive's public list start and show their tools through Ambit 0.10.0.`;
  assert.equal(answer, "45 of the 59 container servers in ToolHive's public list start and show their tools through Ambit 0.10.0.");
  assert.ok(page.includes(answer), 'the page does not contain the exact opening answer');
  assert.ok(page.includes('for 6 servers a tool call'), 'the page does not state the 6 tool-call servers');
  assert.ok(page.includes(`${notWorking} do not start`), 'the page does not state the 14 servers that do not start');
  assert.ok(page.includes(`${callWorks + shows} servers answered`), 'the page does not state the 45 servers that answered');
  assert.ok(page.includes('The list marks settings as required for 24 servers; the test supplied invented placeholder values for them'), 'How we tested does not state the 24 invented-value servers');
  assert.equal(noExtra, 29);
  assert.ok(page.includes(`${noExtra} were tested with no extra setting. Of all ${total} servers, ${notWorking} do not start`), 'How we tested does not state the 29 no-extra-setting servers and the 14 that do not start');
  assert.ok(!page.includes('29 ran with no extra setting. The other 14 do not start'), 'the page still has the old no-extra-setting sentence');
  assert.ok(page.includes('The test ran on 2026-12-24 with the 0.10.0 code before its release (commit 16cc1db1)'), 'the page does not state the pre-release test commit');
  assert.equal((page.match(/before its release/g) ?? []).length, 1, 'the page states the pre-release test more than once');
  assert.ok(page.includes('For the 24 servers whose list entry marks settings as required, the test supplied invented placeholder values'), 'No real accounts does not state the 24 invented-value servers');
  assert.ok(page.includes('Your own settings (the list marks them as required)'));
  assert.ok(page.includes('ToolHive</Link> is an open-source project that runs MCP servers as containers in your cluster. Ambit uses it to run container servers'));
  assert.ok(page.includes('no setting of this test made it start'));
  assert.ok(!page.includes('in this checkout'), 'the page still says "in this checkout"');
  assert.ok(!page.includes('The table is generated from'), 'the page still names the data file path');
  assert.ok(page.includes('ToolHive\'s public list at commit <code>ff8121f098abd57fead1cf282b117fded8ee0dfc</code>') || page.includes('ff8121f098abd57fead1cf282b117fded8ee0dfc'));
  assert.ok(page.includes('2026-12-24') && page.includes('Ambit 0.10.0'));
});

test('the page shows one Server example with the documented temporary folder fields', () => {
  assert.equal((page.match(/kind: Server/g) ?? []).length, 1, 'the Server example must appear once');
  const yaml = page.match(/<pre>\{`([\s\S]*?)`\}<\/pre>/)?.[1] ?? '';
  assert.ok(yaml.includes('kind: Server'));
  assert.ok(yaml.includes('playwright'));
  assert.ok(yaml.includes('env: [{ name: HOME, value: /tmp }]'));
  assert.ok(yaml.includes('temporaryFolder: { sizeMiB: 128 }'));
  assert.ok(page.includes('/docs/presets#temporary-folder-for-a-server-that-saves-files'));
});

test('the page is listed in the menu, the footer and llms.txt, and uses none of the forbidden phrases', () => {
  assert.ok(config.includes("{to: '/servers-tested', label: 'Servers we tested'}"), 'navbar menu entry');
  assert.ok(config.includes("{label: 'Servers we tested', to: '/servers-tested'}"), 'footer entry');
  assert.match(llms, /^- \[Servers we tested\]\(https:\/\/ambitproject\.dev\/servers-tested\):/m, 'llms.txt entry');
  for (const bad of ['supports 108 servers', 'certified', 'compatible with all', 'supports MCP 2026-07-28']) {
    assert.ok(!page.toLowerCase().includes(bad.toLowerCase()), `page includes "${bad}"`);
  }
});
