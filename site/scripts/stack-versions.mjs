// Docs page docs/ai-gateway-stack.md has the line "The versions table is generated from charts/ambit when the site
// is built." This remark plugin replaces that paragraph at build time with a table of the parts pinned in the charts
// of this build (charts/ambit/Chart.yaml, charts/ambit/values.yaml and deploy/crds/ of the build commit), so the page
// cannot go out of date between releases and always pairs versions of the same build. Only that paragraph is touched;
// every other docs page is unchanged.
import {readFileSync, readdirSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import yaml from 'js-yaml';

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const missingPin = (label) => new Error(`stack-versions: missing pin for ${label}`);

function loadYaml(label, text) {
  const doc = yaml.load(text);
  if (!doc || typeof doc !== 'object' || Array.isArray(doc)) throw missingPin(label);
  return doc;
}

function imageVersion(label, ref, repo, transform = (tag) => tag) {
  if (typeof ref !== 'string') throw missingPin(label);
  const [repoAndTag] = ref.trim().split('@');
  const prefix = `${repo}:`;
  if (!repoAndTag.startsWith(prefix)) throw missingPin(label);
  const tag = repoAndTag.slice(prefix.length);
  if (!tag) throw missingPin(label);
  return transform(tag);
}

export function parseStackVersions({chart, values, crdFiles}) {
  const chartDoc = loadYaml('Chart.yaml', chart);
  const valuesDoc = loadYaml('values.yaml', values);
  const deps = Array.isArray(chartDoc.dependencies) ? chartDoc.dependencies : [];
  const dep = (name) => {
    const d = deps.find((x) => x && typeof x === 'object' && x.name === name);
    if (!d || d.version === undefined || d.version === null || String(d.version).trim() === '') {
      throw missingPin(`chart dependency ${name}`);
    }
    return String(d.version).trim();
  };
  const dexRepo = valuesDoc.dex?.image?.repository;
  const dexTag = valuesDoc.dex?.image?.tag;
  if (dexRepo !== 'ghcr.io/dexidp/dex' || typeof dexTag !== 'string' || !dexTag.trim()) throw missingPin('Dex');
  const dex = dexTag.trim().split('@')[0].replace(/-distroless$/, '');
  if (!dex) throw missingPin('Dex');
  const gatewayApiFile = [...crdFiles].filter((f) => /^gateway-api-standard-v\d.*\.yaml$/.test(f)).sort().at(-1);
  if (!gatewayApiFile) throw missingPin('Gateway API CRDs in deploy/crds/');
  return {
    agentgateway: dep('agentgateway'),
    toolhive: dep('toolhive-operator'),
    dex,
    hydra: imageVersion('Ory Hydra', valuesDoc.oauth?.hydra?.image, 'oryd/hydra'),
    ratelimit: imageVersion('envoyproxy/ratelimit', valuesDoc.limits?.ratelimit?.image, 'envoyproxy/ratelimit'),
    valkey: imageVersion('Valkey', valuesDoc.limits?.valkey?.image, 'valkey/valkey', (tag) => {
      const m = tag.match(/^([0-9]+(?:\.[0-9]+)+)/);
      if (!m) throw missingPin('Valkey');
      return m[1];
    }),
    otel: imageVersion('OpenTelemetry Collector', valuesDoc.evidence?.collector?.image, 'otel/opentelemetry-collector-contrib'),
    clickhouse: imageVersion('ClickHouse', valuesDoc.evidence?.clickhouse?.image, 'clickhouse/clickhouse-server'),
    gatewayApi: gatewayApiFile.replace(/^gateway-api-standard-/, '').replace(/\.yaml$/, ''),
  };
}

export function stackVersions() {
  return parseStackVersions({
    chart: read('../../charts/ambit/Chart.yaml'),
    values: read('../../charts/ambit/values.yaml'),
    crdFiles: readdirSync(new URL('../../deploy/crds/', import.meta.url)),
  });
}

const escapeCell = (value) => String(value).replace(/\\/g, '\\\\').replace(/\|/g, '\\|');

export function stackVersionsTable(v = stackVersions()) {
  const rows = [
    ['Layer', 'Part', 'Version', 'Licence'],
    ['Traffic', 'agentgateway', v.agentgateway, 'Apache-2.0'],
    ['MCP servers', 'ToolHive operator', v.toolhive, 'Apache-2.0'],
    ['Sign-in', 'Dex; Ory Hydra (optional, experimental)', `${v.dex}; ${v.hydra}`, 'Apache-2.0'],
    ['Budgets', 'envoyproxy/ratelimit; Valkey', `commit ${v.ratelimit}; ${v.valkey}`, 'Apache-2.0; BSD-3-Clause'],
    ['Audit', 'OpenTelemetry Collector contrib; ClickHouse', `${v.otel}; ${v.clickhouse}`, 'Apache-2.0'],
    ['Cluster', 'Gateway API CRDs', v.gatewayApi, 'Apache-2.0'],
  ];
  return {
    type: 'table',
    align: [null, null, null, null],
    children: rows.map((cells, index) => ({
      type: 'tableRow',
      children: cells.map((value) => ({
        type: 'tableCell',
        children: [{type: 'text', value: index === 0 ? value : escapeCell(value)}],
      })),
    })),
  };
}

const MARKER = 'The versions table is generated from charts/ambit when the site is built.';
const isMarker = (node) => node.type === 'paragraph' && node.children?.length === 1
  && node.children[0].type === 'text' && node.children[0].value.trim() === MARKER;

function replaceMarker(node) {
  if (!node || !Array.isArray(node.children)) return false;
  const index = node.children.findIndex(isMarker);
  if (index === -1) {
    for (const child of node.children) if (replaceMarker(child)) return true;
    return false;
  }
  node.children[index] = stackVersionsTable();
  return true;
}

export default function remarkStackVersions() {
  return (tree) => {
    replaceMarker(tree);
  };
}
