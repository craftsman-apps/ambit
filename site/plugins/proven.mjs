// The Ambit Proven report pages: /proven/v<version> for every report in src/data/proven/<version>.json, and /proven for the newest.
// A small local plugin (no dependency): the build reads the files, it uses no network. Add a report with
// `node scripts/proven-fetch.mjs <version>`. Without any report there is no page.
import {existsSync} from 'node:fs';
import {join} from 'node:path';
import {readReports} from '../scripts/proven-lib.mjs';

// The routes for a list of reports (newest first): one for each version, and /proven for the newest.
export function provenRoutes(reports) {
  const routes = reports.map((r, i) => ({path: `/proven/v${r.version}`, version: r.version, newest: i === 0}));
  if (reports.length) routes.push({path: '/proven', version: reports[0].version, newest: true, alias: true});
  return routes;
}

export default function provenPlugin(context) {
  const dir = join(context.siteDir, 'src', 'data', 'proven');
  return {
    name: 'ambit-proven',
    getPathsToWatch: () => [join(dir, '*.json')],
    async contentLoaded({actions}) {
      if (!existsSync(dir)) return;
      const reports = readReports(dir);
      const history = reports.map(({version, report}) => ({version, date: report.date, result: report.result, summary: report.summary}));
      for (const route of provenRoutes(reports)) {
        const report = reports.find((r) => r.version === route.version).report;
        const data = await actions.createData(`proven-${route.alias ? 'newest' : route.version}.json`, JSON.stringify({report, history, newest: route.newest, alias: route.alias === true}));
        actions.addRoute({path: route.path, component: '@site/src/components/proven/ProvenReport.tsx', exact: true, modules: {data}});
      }
    },
  };
}
