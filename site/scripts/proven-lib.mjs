// The Ambit Proven report files (hack/proven-report.py writes them, schema ambit.proven-report/v1): version order, validation,
// and the data of the homepage strip. Shared by scripts/proven-fetch.mjs and plugins/proven.mjs. No network, no dependency.
import {readdirSync, readFileSync} from 'node:fs';
import {join} from 'node:path';

export const SCHEMA = 'ambit.proven-report/v1';
export const MAX_MARKS = 8;
const VERSION = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$/;
const STATUSES = ['pass', 'warn', 'fail', 'not_run', 'info'];
const GROUPS = ['secure', 'measured', 'reliable', 'current'];

export function isVersion(v) {
  return typeof v === 'string' && VERSION.test(v);
}

// Semantic Versioning 2.0.0 order: 0.9.0-rc.2 < 0.9.0-rc.10 < 0.9.0.
export function compareVersions(a, b) {
  const [ma, mb] = [VERSION.exec(a), VERSION.exec(b)];
  if (!ma || !mb) throw new Error(`not a version: ${!ma ? a : b}`);
  for (let i = 1; i <= 3; i++) if (+ma[i] !== +mb[i]) return +ma[i] < +mb[i] ? -1 : 1;
  if (!ma[4] || !mb[4]) return ma[4] === mb[4] ? 0 : ma[4] ? -1 : 1;
  const [pa, pb] = [ma[4].split('.'), mb[4].split('.')];
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    if (pa[i] === undefined) return -1;
    if (pb[i] === undefined) return 1;
    const [na, nb] = [/^\d+$/.test(pa[i]), /^\d+$/.test(pb[i])];
    if (na && nb && +pa[i] !== +pb[i]) return +pa[i] < +pb[i] ? -1 : 1;
    if (na !== nb) return na ? -1 : 1;
    if (!na && !nb && pa[i] !== pb[i]) return pa[i] < pb[i] ? -1 : 1;
  }
  return 0;
}

// The problems of a report as plain sentences (an empty list: the report can be shown).
export function reportProblems(doc, version) {
  const out = [];
  const bad = (m) => out.push(m);
  if (!doc || typeof doc !== 'object' || Array.isArray(doc)) return ['the report is not a JSON object'];
  if (doc.schema !== SCHEMA) bad(`schema is ${JSON.stringify(doc.schema)}, not ${SCHEMA}`);
  if (!isVersion(doc.version)) bad(`version ${JSON.stringify(doc.version)} is not a version`);
  if (version !== undefined && doc.version !== version) bad(`the report is for version ${doc.version}, not ${version}`);
  if (doc.tag !== `v${doc.version}`) bad(`tag ${JSON.stringify(doc.tag)} is not v${doc.version}`);
  if (!/^[0-9a-f]{40}$/.test(doc.commit ?? '')) bad('commit is not a 40-character commit');
  if (!/^\d{4}-\d{2}-\d{2}$/.test(doc.date ?? '')) bad('date is not YYYY-MM-DD');
  if (!['passed', 'passed with warnings', 'failed'].includes(doc.result)) bad(`result ${JSON.stringify(doc.result)} is unknown`);
  if (!Array.isArray(doc.blocking)) bad('blocking is not a list');
  if (!Array.isArray(doc.checks) || doc.checks.length === 0) bad('the report has no checks');
  for (const c of Array.isArray(doc.checks) ? doc.checks : []) {
    if (!c || typeof c.id !== 'string' || typeof c.title !== 'string') { bad('a check has no id or title'); continue; }
    if (!STATUSES.includes(c.status)) bad(`check ${c.id}: status ${JSON.stringify(c.status)} is unknown`);
    if (!GROUPS.includes(c.group)) bad(`check ${c.id}: group ${JSON.stringify(c.group)} is unknown`);
    // A check that did not run has a reason and no value; a check that ran has a value.
    if (c.status === 'not_run' && (c.value !== null || !c.reason)) bad(`check ${c.id}: a check that did not run needs a reason and no value`);
    if (c.status !== 'not_run' && (typeof c.value !== 'string' || c.value.trim() === '')) bad(`check ${c.id}: a check that ran needs a value`);
  }
  if (!Array.isArray(doc.marks) || doc.marks.length > MAX_MARKS) bad(`marks must be a list of at most ${MAX_MARKS}`);
  for (const m of Array.isArray(doc.marks) ? doc.marks : []) {
    for (const k of ['id', 'label', 'value', 'detail', 'href']) if (typeof m?.[k] !== 'string') bad(`mark ${m?.id}: ${k} is not a string`);
    if (typeof m?.value === 'string' && m.value.trim() === '') bad(`mark ${m.id} has no value`);
  }
  if (!Array.isArray(doc.notCovered)) bad('notCovered is not a list');
  return out;
}

// The data of the homepage strip: { version, checkedAt, marks: [{ id, label, value, detail, href }] }.
export function stripData(report) {
  return {version: report.version, checkedAt: report.date, marks: report.marks};
}

// Every report in a folder (<version>.json), newest first. A file that is not a valid report for its own name is an error.
export function readReports(dir) {
  const reports = [];
  for (const name of readdirSync(dir).filter((n) => n.endsWith('.json')).sort()) {
    const version = name.slice(0, -'.json'.length);
    const report = JSON.parse(readFileSync(join(dir, name), 'utf8'));
    const problems = isVersion(version) ? reportProblems(report, version) : [`the file name ${name} is not <version>.json`];
    if (problems.length) throw new Error(`${name}: ${problems.join('; ')}`);
    reports.push({version, report});
  }
  return reports.sort((a, b) => compareVersions(b.version, a.version));
}

// The numbers of one report that the site pages quote outside the report itself (the home and the feature pages): the result, and the
// ranges of the Ambit Proven run on the GitHub-hosted runner. Read from the report, so a page never types them by hand.
// modelMs and mcpMs: the lowest and the highest median of the time that Ambit adds, over all rates; rps: the lowest "last step that
// passed" of the breaking-point test. A value that the report does not have is null.
export function provenNumbers(report) {
  const check = (id) => report.checks.find((c) => c.id === id);
  const added = check('added')?.detail?.added ?? [];
  const range = (prefix) => {
    const v = added.filter((r) => r.case.startsWith(prefix) && Number.isFinite(r.p50_ms)).map((r) => r.p50_ms);
    return v.length ? {min: Math.min(...v), max: Math.max(...v)} : null;
  };
  const rates = Object.values(check('stress')?.detail?.paths ?? {}).map((p) => p.lastPassedRate).filter(Number.isFinite);
  const m = report.measuredOn;
  return {
    version: report.version, date: report.date, result: report.result, ...report.summary,
    modelMs: range('llm-'), mcpMs: range('mcp-'), rps: rates.length ? Math.min(...rates) : null,
    vcpu: Number(/^(\d+) vCPU/.exec(m?.cpu ?? '')?.[1]) || null, runner: m?.label ?? null,
  };
}
