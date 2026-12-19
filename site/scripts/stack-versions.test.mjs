import {test} from 'node:test';
import assert from 'node:assert/strict';
import {parseStackVersions, stackVersions, stackVersionsTable} from './stack-versions.mjs';

const chart = `dependencies:
  - name: agentgateway
    version: v1.8.1
  - name: toolhive-operator
    version: 0.80.0
`;
const values = `oauth:
  hydra:
    image: oryd/hydra:v26.2.0@sha256:aa
evidence:
  clickhouse:
    image: clickhouse/clickhouse-server:26.3.77.6@sha256:bb
  collector:
    image: otel/opentelemetry-collector-contrib:0.167.0@sha256:cc
limits:
  ratelimit:
    image: "envoyproxy/ratelimit:a\\\\b|c@sha256:dd"
  valkey:
    image: valkey/valkey:9.1.5-alpine@sha256:ee
dex:
  image:
    repository: ghcr.io/dexidp/dex
    tag: v2.46.1-distroless@sha256:ff
`;
const crdFiles = ['gateway-api-standard-v1.7.0.yaml'];
const expectedRows = [
  ['Layer', 'Part', 'Version', 'Licence'],
  ['Traffic', 'agentgateway', 'v1.8.1', 'Apache-2.0'],
  ['MCP servers', 'ToolHive operator', '0.80.0', 'Apache-2.0'],
  ['Sign-in', 'Dex; Ory Hydra (optional, experimental)', 'v2.46.1; v26.2.0', 'Apache-2.0'],
  ['Budgets', 'envoyproxy/ratelimit; Valkey', 'commit a\\\\b\\|c; 9.1.5', 'Apache-2.0; BSD-3-Clause'],
  ['Audit', 'OpenTelemetry Collector contrib; ClickHouse', '0.167.0; 26.3.77.6', 'Apache-2.0'],
  ['Cluster', 'Gateway API CRDs', 'v1.7.0', 'Apache-2.0'],
];

test('the versions table has exact cells from the chart pins, with no release number', () => {
  const versions = parseStackVersions({chart, values, crdFiles});
  assert.deepEqual(stackVersionsTable(versions).children.map((row) => row.children.map((cell) => cell.children[0].value)), expectedRows);
});

test('quoted values and extra spaces or key order parse the same way', () => {
  const quotedChart = `dependencies:
  - version :  "v1.8.1"
    name:   "agentgateway"
  - name: 'toolhive-operator'
    version :   '0.80.0'
`;
  const quotedValues = `evidence:
    collector:
      image :   "otel/opentelemetry-collector-contrib:0.167.0@sha256:cc"
    clickhouse:
      image:  'clickhouse/clickhouse-server:26.3.77.6@sha256:bb'
limits:
    ratelimit:
        image:   "envoyproxy/ratelimit:a\\\\b|c@sha256:dd"
    valkey:
        image: 'valkey/valkey:9.1.5-alpine@sha256:ee'
oauth:
    hydra:
        image : "oryd/hydra:v26.2.0@sha256:aa"
dex:
    image :
        tag:  "v2.46.1-distroless@sha256:ff"
        repository: 'ghcr.io/dexidp/dex'
`;
  const versions = parseStackVersions({chart: quotedChart, values: quotedValues, crdFiles});
  assert.deepEqual(stackVersionsTable(versions).children.map((row) => row.children.map((cell) => cell.children[0].value)), expectedRows);
});

test('a missing pin fails the build with the name of the missing part', () => {
  assert.throws(() => parseStackVersions({chart: chart.replace('agentgateway', 'other'), values, crdFiles}), /missing pin for chart dependency agentgateway/);
  assert.throws(() => parseStackVersions({chart, values: values.replace(/oauth:\n(?:.*\n)*?evidence:/, 'evidence:'), crdFiles}), /missing pin for Ory Hydra/);
  assert.throws(() => parseStackVersions({chart, values, crdFiles: []}), /missing pin for Gateway API CRDs/);
});

test('the real charts and CRD folder give all pins', () => {
  const v = stackVersions();
  assert.match(v.agentgateway, /^v?\d+\.\d+\.\d+$/);
  assert.match(v.toolhive, /^\d+\.\d+\.\d+$/);
  assert.match(v.dex, /^v?\d+\.\d+\.\d+$/);
  assert.match(v.hydra, /^v?\d+\.\d+\.\d+$/);
  assert.match(v.ratelimit, /^[0-9a-f]+$/);
  assert.match(v.valkey, /^\d+\.\d+\.\d+$/);
  assert.match(v.otel, /^\d+\.\d+\.\d+$/);
  assert.match(v.clickhouse, /^\d+\.\d+/);
  assert.match(v.gatewayApi, /^v\d+\.\d+\.\d+$/);
  assert.equal('ambit' in v, false, 'no release number in the chart versions');
});
