// Docs page docs/ai-gateway-stack.md has the line "The versions table is generated from charts/ambit when the site
// is built." This remark plugin replaces that paragraph at build time with a table of the parts pinned in the charts
// of this build (charts/ambit/Chart.yaml, charts/ambit/values.yaml and deploy/crds/ of the build commit), so the page
// cannot go out of date between releases and always pairs versions of the same build. Only that paragraph is touched;
// every other docs page is unchanged.
import {readFileSync, readdirSync} from 'node:fs';
import {fileURLToPath} from 'node:url';

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// Every pin is required: a missing pin throws instead of rendering an empty or wrong cell.
function matchPin(label, text, re, group = 1) {
  const value = text.match(re)?.[group];
  if (!value) throw new Error(`stack-versions: missing pin for ${label}`);
  return value;
}

export function parseStackVersions({chart, values, crdFiles}) {
  const dep = (name) => matchPin(`chart dependency ${name}`, chart, new RegExp(`- name: ${escapeRe(name)}\\n\\s+version: (\\S+)`));
  const dexTag = matchPin('Dex', values, /repository: ghcr\.io\/dexidp\/dex\r?\n\s+tag: ([^@\s]+)/);
  const gatewayApiFile = [...crdFiles].filter((f) => /^gateway-api-standard-v\d.*\.yaml$/.test(f)).sort().at(-1);
  if (!gatewayApiFile) throw new Error('stack-versions: missing pin for Gateway API CRDs in deploy/crds/');
  return {
    agentgateway: dep('agentgateway'),
    toolhive: dep('toolhive-operator'),
    dex: dexTag.replace(/-distroless$/, ''),
    hydra: matchPin('Ory Hydra', values, /image: oryd\/hydra:([^@\s]+)@/),
    ratelimit: matchPin('envoyproxy/ratelimit', values, /image: envoyproxy\/ratelimit:([^@\s]+)@/),
    valkey: matchPin('Valkey', values, /image: valkey\/valkey:([0-9]+(?:\.[0-9]+)+)/),
    otel: matchPin('OpenTelemetry Collector', values, /image: otel\/opentelemetry-collector-contrib:([^@\s]+)@/),
    clickhouse: matchPin('ClickHouse', values, /image: clickhouse\/clickhouse-server:([^@\s]+)@/),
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
