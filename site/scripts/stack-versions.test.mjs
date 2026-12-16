import {test} from 'node:test';
import assert from 'node:assert/strict';
import {stackVersions, stackVersionsTable} from './stack-versions.mjs';

test('the generated versions table escapes a backslash before a pipe in a cell', () => {
  const versions = {
    agentgateway: 'v1.8.1', toolhive: '0.80.0', dex: 'v2.46.1', hydra: 'v26.2.0',
    ratelimit: 'a\\b|c', valkey: '9.1.5', otel: '0.167.0', clickhouse: '26.3', gatewayApi: 'v1.7.0',
    ambit: '0.8.2', date: '2026-12-15',
  };
  const table = stackVersionsTable(versions);
  const budgetRow = table.children.find((row) => row.children[0].children[0].value === 'Budgets');
  assert.equal(budgetRow.children[2].children[0].value, 'commit a\\\\b\\|c; 9.1.5');
});

test('the generated versions table has the chart versions and the Ambit release from CHANGELOG.md', () => {
  const v = stackVersions();
  assert.match(v.agentgateway, /^v?\d+\.\d+\.\d+$/);
  assert.match(v.toolhive, /^\d+\.\d+\.\d+$/);
  assert.match(v.dex, /^v?\d+\.\d+\.\d+$/);
  assert.match(v.ambit, /^\d+\.\d+\.\d+$/);
  assert.match(v.date, /^\d{4}-\d{2}-\d{2}$/);
  const table = stackVersionsTable(v);
  assert.equal(table.children.length, 8);
  for (const row of table.children) assert.equal(row.children.length, 4);
});
