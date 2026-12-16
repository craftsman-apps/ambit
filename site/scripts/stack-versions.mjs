// Docs page docs/ai-gateway-stack.md has the line "The versions table is generated from charts/ambit when the site
// is built." This remark plugin replaces that paragraph at build time with a table of the parts pinned by
// charts/ambit on this commit, so the page cannot go out of date between releases. Only that paragraph is touched;
// every other docs page is unchanged.
import {readFileSync, readdirSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {latestRelease, latestReleaseDate} from './check-install-version.mjs';

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');

export function stackVersions() {
  const chart = read('../../charts/ambit/Chart.yaml');
  const values = read('../../charts/ambit/values.yaml');
  const dep = (name) => chart.match(new RegExp(`- name: ${name}\\n\\s+version: (\\S+)`))?.[1] ?? '';
  const image = (repo) => values.match(new RegExp(`${repo.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}:([^@\\s]+)@`))?.[1] ?? '';
  const dexRepo = values.match(/repository: ghcr\.io\/dexidp\/dex\n\s+tag: ([^@\s]+)/)?.[1] ?? '';
  const dex = dexRepo.replace(/-distroless$/, '');
  const gatewayApi = readdirSync(new URL('../../deploy/crds/', import.meta.url))
    .find((f) => /^gateway-api-standard-v\d/.test(f))?.replace(/^gateway-api-standard-/, '').replace(/\.yaml$/, '') ?? '';
  const clickhouse = values.match(/image: clickhouse\/clickhouse-server:([^@\s]+)@/)?.[1] ?? '';
  return {
    agentgateway: dep('agentgateway'),
    toolhive: dep('toolhive-operator'),
    dex,
    hydra: values.match(/image: oryd\/hydra:([^@\s]+)@/)?.[1] ?? '',
    ratelimit: values.match(/image: envoyproxy\/ratelimit:([^@\s]+)@/)?.[1] ?? '',
    valkey: values.match(/image: valkey\/valkey:([^@\s-]+)/)?.[1] ?? '',
    otel: values.match(/image: otel\/opentelemetry-collector-contrib:([^@\s]+)@/)?.[1] ?? '',
    clickhouse,
    gatewayApi,
    ambit: latestRelease(read('../../CHANGELOG.md')),
    date: latestReleaseDate(read('../../CHANGELOG.md')),
  };
}

export function stackVersionsTable(v = stackVersions()) {
  const rows = [
    ['Layer', 'Part', 'Version', 'Licence'],
    ['Traffic', 'agentgateway', v.agentgateway, 'Apache-2.0'],
    ['MCP servers', 'ToolHive operator', v.toolhive, 'Apache-2.0'],
    ['Sign-in', 'Dex; Ory Hydra (optional, experimental)', `${v.dex}; ${v.hydra}`, 'Apache-2.0'],
    ['Budgets', 'envoyproxy/ratelimit; Valkey', `commit ${v.ratelimit}; ${v.valkey}`, 'Apache-2.0; BSD-3-Clause'],
    ['Audit', 'OpenTelemetry Collector contrib; ClickHouse', `${v.otel}; ${v.clickhouse}`, 'Apache-2.0'],
    ['Cluster', 'Gateway API CRDs', v.gatewayApi, 'Apache-2.0'],
    ['Joins, console, agents', 'Ambit', `${v.ambit} (${v.date})`, 'Apache-2.0'],
  ];
  return {
    type: 'table',
    align: [null, null, null, null],
    children: rows.map((cells, index) => ({
      type: 'tableRow',
      children: cells.map((value) => ({
        type: 'tableCell',
        children: [{type: 'text', value: index === 0 ? value : value.replace(/\\/g, '\\\\').replace(/\|/g, '\\|')}],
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
