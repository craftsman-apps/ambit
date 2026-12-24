import {useEffect} from 'react';
import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import useBrokenLinks from '@docusaurus/useBrokenLinks';
import Page from '../site/Page';
import {Term} from '../terms/Term.ts';
import growth from '../../data/ambit-growth.json';
import '../../css/site-proven.css';
import {explainFor} from './explain';
import {OVERVIEW_DESCRIPTION, OVERVIEW_TITLE} from './meta';
import {count, currency, notRunText, ownImage, partState, rollbackState, sentence, shownValue} from './logic.ts';
import type {Check, Group, HistoryItem, Report, Status} from './types';

// The Ambit Proven overview (/proven). Every number on the page is read from the reports in src/data/proven (the plugin
// plugins/proven.mjs hands over the newest report and one line for each report); the explanations are in explain.tsx.
export type OverviewData = {report: Report; history: HistoryItem[]};

const REPO = 'https://github.com/craftsman-apps/ambit';
const GROUPS: {group: Group; title: string; question: string}[] = [
  {group: 'secure', title: 'Secure', question: 'Who checked it, and what did they find?'},
  {group: 'measured', title: 'Measured', question: 'How much time does it add, and where does it break?'},
  {group: 'reliable', title: 'Reliable', question: 'Does it survive restarts and upgrades?'},
  {group: 'current', title: 'Current', question: 'How far behind upstream is it?'},
];
const CHIP: Record<Status, [string, string]> = {pass: ['pass', 'Passed'], warn: ['warn', 'Warning'], fail: ['fail', 'Failed'], not_run: ['na', 'Not run'], info: ['score', 'Score']};
const RESULT_CLASS: Record<Report['result'], string> = {passed: 'pass', 'passed with warnings': 'warn', failed: 'fail'};
// Anchors of the old /proven (the newest report) that only the report page has.
export const OLD_REPORT_ANCHORS = ['marks', 'compare'];
const STATE = {current: ['pass', 'Current'], waiting: ['warn', 'Waiting on upstream'], behind: ['warn', 'Behind'], not_checked: ['na', 'Not a version tag']} as const;
const WIDE = new Set(['ai', 'versions']);
const CASES: Record<string, string> = {
  'llm-key': 'Model call, personal key', 'llm-jwt': 'Model call, company sign-in token',
  'mcp-mask': 'MCP tool call, masking on', 'mcp-compress': 'MCP tool call, masking and compression',
};
const PARTS: Record<string, string> = {
  gateway: 'Gateway', guard: 'Guard', collector: 'Audit collector', clickhouse: 'ClickHouse', console: 'Console', controller: 'Controller',
  'collector+clickhouse': 'Collector + ClickHouse', 'clickhouse:12m': 'ClickHouse away for 12 minutes',
  'container-gateway': 'Gateway container', 'container-collector': 'Collector container',
};
const HOW: Record<string, string> = {'delete-pod': 'pod deleted', 'crictl-kill': 'container killed', 'kill-container': 'container killed',
  rollout: 'both rolled out at once', scale: 'scaled to 0 and back'};

const fmt = (n: number | null | undefined, digits = 1): string => (typeof n === 'number' ? n.toFixed(digits) : '–');
const cap = (s: string): string => s[0].toUpperCase() + s.slice(1);
const Chip = ({status}: {status: Status}) => <span className={`res ${CHIP[status][0]}`}>{CHIP[status][1]}</span>;

function Box({label, head, rows}: {label: string; head: ReactNode[]; rows: ReactNode[][]}): ReactNode {
  return (
    <div className="tbox" tabIndex={0} role="region" aria-label={label}>
      <table>
        <thead><tr>{head.map((h, i) => <th key={i} scope="col">{h}</th>)}</tr></thead>
        <tbody>{rows.map((r, i) => <tr key={i}>{r.map((c, j) => (j === 0 ? <th key={j} scope="row">{c}</th> : <td key={j} className={typeof c === 'number' ? 'num' : undefined}>{c}</td>))}</tr>)}</tbody>
      </table>
    </div>
  );
}

// The result of one check in this report, in a sentence or two, from the numbers of the report.
function Result({check, report}: {check: Check; report: Report}): ReactNode {
  const notRun = notRunText(check);
  if (notRun) return <>{notRun}</>;
  const d = check.detail;
  switch (check.id) {
    case 'scorecard': {
      const low: {name: string; score: number}[] = d.lowest ?? [];
      const counted = low.filter((l) => l.score >= 0);
      const open = low.filter((l) => l.score < 0).map((l) => l.name);
      return <>{check.value}, read from scorecard.dev on {String(d.date).slice(0, 10)}. Lowest sub-scores: {counted.map((l) => `${l.name} ${l.score}`).join(', ')}{open.length ? `; ${open.join(' and ')} could not be computed` : ''}. A score, not a release gate.</>;
    }
    case 'bestpractices':
      return <>{check.value ?? check.summary}</>;
    case 'slsa':
      return <>{d.files} release files, the console image and both charts have provenance from the workflow <code>release-build.yml</code>, checked with <code>gh attestation verify</code> on the tag.</>;
    case 'sigstore':
      return <>The console image and both Helm charts carry a cosign signature; every CLI file has a <code>.sigstore.json</code> bundle ({d.bundles} bundles). The check verified them against the <Term id="digest">digests</Term> that the build pushed.</>;
    case 'sbom':
      return <>{d.sboms} SPDX files: one for each of the {d.archives} CLI archives and one for each image platform.</>;
    case 'codeql': {
      const s = d.bySeverity ?? {};
      return <>{d.open} open alerts: Critical {s.critical ?? 0}, High {s.high ?? 0}, Medium {s.medium ?? 0}, Low {s.low ?? 0}.</>;
    }
    case 'govulncheck':
      return <>{d.reachable} reachable, and {d.findings} findings of any kind.</>;
    case 'trivy': {
      const own = ownImage(d);
      return <>{d.reports} image reports. Ambit's own console image: {own.critical ?? '–'} Critical, {own.high ?? '–'} High.{check.reason ? ` ${cap(check.reason)}${/[.]$/.test(check.reason) ? '' : '.'}` : ''}{d.acceptedAffected ? ` A hit is one finding in one image report; the exceptions and their tracking issues are in the table of upstream parts below.` : ''}</>;
    }
    case 'kubescape': {
      const r = d.renders ?? {};
      const part = (k: string, label: string) => (r[k] ? `${Math.round(r[k].nsaScore)} % ${label} (${r[k].failedControls} failed controls, ${r[k].unexplained ? `${r[k].unexplained} without a reason` : 'each with a reason'})` : null);
      return <>{[part('default', 'with the default values'), part('all', 'with every optional feature on')].filter(Boolean).join(' and ')}. The report shows the lower score.</>;
    }
    case 'podsecurity':
      return <>{d.podsChecked} pods checked against the {d.profile} level, {d.findings} findings.</>;
    case 'ai':
      return <>For the OWASP Agentic list: {(report.attack?.lists ?? []).find((l) => l.id === 'owasp-agentic')?.tested ?? '–'} of {(report.attack?.lists ?? []).find((l) => l.id === 'owasp-agentic')?.total ?? '–'} items tested. All lists:</>;
    case 'added': {
      const rows: {case: string; p50_ms: number}[] = d.added ?? [];
      const span = (prefix: string) => { const v = rows.filter((r) => r.case.startsWith(prefix)).map((r) => r.p50_ms); return v.length ? `${fmt(Math.min(...v))} to ${fmt(Math.max(...v))} ms` : null; };
      return <>At the median: {span('llm-') ? `${span('llm-')} added to a model call` : ''}{span('mcp-') ? `, and ${span('mcp-')} to an MCP tool call through the guard` : ''}. <a href="#runner">All numbers</a></>;
    }
    case 'stress': {
      const paths = Object.entries<any>(d.paths ?? {});
      return <>{paths.map(([k, p]) => `${CASES[k] ?? k}: ${p.lastPassedRate ?? '–'} requests per second${p.firstFailedRate ? `; at ${p.firstFailedRate} it failed (${p.limitedBy}: ${String(p.reason).replace(/_/g, ' ')})` : ''}`).join('. ')}. <a href="#runner">Table</a></>;
    }
    case 'restarts': {
      const t = d.totals ?? {};
      return <>{(d.stops ?? []).length} stops. {t.errors ?? '–'} failed calls of {t.calls_sent ?? '–'}; {t.lost_records ?? '–'} audit records lost{(d.lost ?? []).length ? ` (${(d.lost as {stop: string; records: number}[]).map((l) => `${l.records} while ${PARTS[l.stop]?.toLowerCase() ?? l.stop} was stopped`).join(', ')})` : ''}. <a href="#runner">Table</a></>;
    }
    case 'rollback': {
      const state = rollbackState(d.phases);
      const ua = d.upgradeAudit;
      const audit = ua?.measured === true
        ? ` Upgrade audit: ${ua.sent ?? '–'} requests sent, ${ua.answered ?? '–'} answered, ${ua.recordsStored ?? '–'} records stored, lost: gateway ${ua.lostByPart?.gateway ?? '–'}, guard ${ua.lostByPart?.guard ?? '–'}, console ${ua.lostByPart?.console ?? '–'}; ${ua.duplicates ?? '–'} duplicates, no answer: ${ua.notConnected ?? '–'} not connected, ${ua.unanswered ?? '–'} written without answer (${ua.unansweredWithoutRecord ?? '–'} without a record), audit-gap ${ua.auditGapOk === true ? 'ok' : ua.auditGapOk === false ? 'failed' : 'not measured'}${ua.storeAwayGapRecords ? ` (${ua.storeAwayGapRecords} store-away)` : ''}.${ua.notRestarted?.length ? ` Not restarted by this upgrade: ${ua.notRestarted.join(', ')}.` : ''} ${ua.pass === true ? 'Upgrade audit passed.' : 'Upgrade audit failed.'}`
        : ' Upgrade audit records: not measured in this report.';
      return <>{count(d.checks) ?? '–'} checks {state === 'passed' ? 'passed in all three phases' : state === 'failed' ? 'ran; at least one phase failed' : 'are not recorded for the phases'}, with release {d.previous ?? 'not named'} as the previous release.{audit}</>;
    }
    case 'versions': {
      const c = currency(report.versions);
      return <>{c.onNewest} of {c.checked} checked parts are on the newest patch of their line.{c.outdated.length ? ` Behind: ${c.outdated.join(', ')}.` : ''}{c.unfixedAdvisory.length ? ` Open security advisory with no upstream fix yet: ${c.unfixedAdvisory.join(', ')}.` : ''} <a href="#upstream">The full table</a></>;
    }
    default:
      return <>{check.value ?? check.summary}</>;
  }
}

function Card({check, report}: {check: Check; report: Report}): ReactNode {
  const ex = explainFor(check.id, check.detail);
  return (
    <article className={`ck${WIDE.has(check.id) ? ' wide' : ''}`} id={check.id}>
      <header>
        <div><h4>{check.title}</h4>{ex ? <p className="tool">Tool: {ex.tool}</p> : null}</div>
        <div className="r"><Chip status={check.status} /><b>{shownValue(check, report.versions)}</b></div>
      </header>
      {ex ? (
        <dl>
          <dt>What it is</dt><dd>{ex.is}</dd>
          <dt>What it proves</dt><dd>{ex.proves}</dd>
          <dt>What it does not</dt><dd>{ex.not}</dd>
          <dt>In v{report.version}</dt>
          <dd className="in"><Result check={check} report={report} />{check.id === 'ai' ? <AttackTable report={report} /> : null}</dd>
        </dl>
      ) : (
        <dl><dt>What it is</dt><dd>{check.summary}</dd><dt>In v{report.version}</dt><dd className="in"><Result check={check} report={report} /></dd></dl>
      )}
      {ex?.run ? <p className="run">{ex.run}</p> : null}
    </article>
  );
}

function AttackTable({report}: {report: Report}): ReactNode {
  const lists = report.attack?.lists ?? [];
  return (
    <table className="mini">
      <thead><tr><th>List</th><th>Version</th><th>Tested</th><th>Outside a gateway's reach</th><th>Failed</th><th>Not run</th></tr></thead>
      <tbody>{lists.map((l) => <tr key={l.id}><td>{l.name}</td><td>{l.version ?? '–'}</td><td><b>{l.tested} of {l.total}</b>{l.id === 'mitre-atlas' ? ' techniques' : ''}</td><td>{l.out_of_scope}</td><td>{l.failed}</td><td>{l.not_run}</td></tr>)}</tbody>
    </table>
  );
}

// A growth tile: a line (or bars) over the counted tags, scaled between the lowest and the highest value.
function Growth({title, total, series, bars}: {title: string; total: ReactNode; series: {tag: string; n: number}[]; bars?: boolean}): ReactNode {
  const ns = series.map((s) => s.n);
  const [min, max] = bars ? [0, Math.max(...ns)] : [Math.min(...ns), Math.max(...ns)];
  const y = (n: number) => (max === min ? 14 : 26 - ((n - min) / (max - min)) * 24);
  const pts = series.map((s, i) => `${((i / (series.length - 1)) * 100).toFixed(1)},${y(s.n).toFixed(1)}`).join(' ');
  return (
    <li className="gt">
      <span className="n">{title}</span><b>{total}</b>
      <svg viewBox="0 0 100 28" preserveAspectRatio="none" aria-hidden="true">
        {bars ? null : <polygon points={`${pts} 100,28 0,28`} />}
        <polyline points={pts} />
      </svg>
      <span className="ax"><span>v{series[0].tag}{bars ? `: ${series[0].n}` : ''}</span><span>v{series[series.length - 1].tag}{bars ? `: ${series[series.length - 1].n}` : ''}</span></span>
      <ul className="sr">{series.map((s) => <li key={s.tag}>{`v${s.tag}: ${s.n}`}</li>)}</ul>
    </li>
  );
}

export default function ProvenOverview({data}: {data: OverviewData}): ReactNode {
  const {report, history} = data;
  const {collectAnchor} = useBrokenLinks();
  ['top', 'why', 'releases', 'checks', 'runner', 'upstream', 'notyet', ...report.checks.map((c) => c.id)].forEach(collectAnchor);
  // The old /proven was the newest report, with the anchors #marks and #compare; they are on the report page now.
  useEffect(() => {
    const go = () => {
      const id = window.location.hash.slice(1);
      if (OLD_REPORT_ANCHORS.includes(id)) window.location.replace(`/proven/v${report.version}#${id}`);
    };
    go();
    window.addEventListener('hashchange', go);
    return () => window.removeEventListener('hashchange', go);
  }, [report.version]);
  const s = report.summary;
  const total = s.passed + s.warned + s.failed + s.notRun;
  const problems = report.checks.filter((c) => c.status === 'warn' || c.status === 'fail' || c.status === 'not_run');
  const info = report.checks.filter((c) => c.status === 'info');
  const m = report.measuredOn;
  const rows = report.versions ?? [];
  const trivy = report.checks.find((c) => c.id === 'trivy')?.detail;
  const accepted: {image: string; vulnerability: string; hits: number; until?: string; issue?: string}[] = trivy?.accepted ?? [];
  const acceptedFor = (name: string, kind: string) => {
    if (kind !== 'image') return [];
    const base = name.toLowerCase();
    return accepted.filter((a) => base.includes(a.image.split('/').pop()!.toLowerCase()));
  };
  const added: any[] = report.checks.find((c) => c.id === 'added')?.detail.added ?? [];
  const prev = new Map((report.comparison?.rows ?? []).map((r) => [`${r.case}@${r.rate}`, r.previous.p50_ms]));
  const stress = Object.entries<any>(report.checks.find((c) => c.id === 'stress')?.detail.paths ?? {});
  const stops: any[] = report.checks.find((c) => c.id === 'restarts')?.detail.stops ?? [];
  const restarts = report.checks.find((c) => c.id === 'restarts')?.detail;
  const rollback = report.checks.find((c) => c.id === 'rollback')?.detail;
  const stepTotal = growth.advisories.reduce((a, x) => a + x.n, 0);
  return (
    <Page title={OVERVIEW_TITLE} description={OVERVIEW_DESCRIPTION} page="proven">
      <header className="top" id="top"><div className="wrap">
        <p className="crumb"><Link to="/">Ambit</Link> / Ambit Proven</p>
        <span className="pn">Ambit Proven · v{report.version}</span>
        <h1>Ambit Proven</h1>
        <p className="lede">Ambit Proven is the set of public checks of Ambit: tools and lists that someone else maintains, run against Ambit's files, images and charts. This page explains each check in plain words, shows the result of each report, and shows how current each <Term id="upstream">upstream</Term> part is.</p>
        <nav className="jump" aria-label="On this page"><a href="#why">Why it exists</a><a href="#releases">Results by release</a><a href="#checks">The checks, explained</a><a href="#runner">Measured on a GitHub-hosted runner</a><a href="#upstream">Upstream parts and security fixes</a><a href="#notyet">Not covered yet</a></nav>
        <div className="latest">
          <div>
            <p className="lbl">Newest report</p>
            <div className="vr"><b>v{report.version}</b><span className={`res ${RESULT_CLASS[report.result]}`}>{cap(report.result)}</span></div>
            <div className="seg" role="img" aria-label={`${total} checks with a release gate: ${s.passed} passed, ${s.warned} warnings, ${s.failed} failed, ${s.notRun} not run`}>
              {s.passed > 0 && <i className="p" style={{flex: s.passed}} />}{s.warned > 0 && <i className="w" style={{flex: s.warned}} />}{s.failed > 0 && <i className="f" style={{flex: s.failed}} />}{s.notRun > 0 && <i className="n" style={{flex: s.notRun}} />}
            </div>
            <div className="counts"><div><b>{s.passed}</b>passed of {total}</div><div><b>{s.warned}</b>warnings, each with a reason</div><div><b>{s.failed}</b>failed</div><div><b>{s.notRun}</b>not run, with the reason</div></div>
            <p className="meta">Released {report.date} · commit <a href={`${REPO}/commit/${report.commit}`}><code>{report.commit.slice(0, 8)}</code></a>{info.length ? ` · plus ${info.length} ${info.length === 1 ? 'score' : 'scores'} with no gate (${info.map((c) => c.value).join(', ')})` : ''}. <Link to={`/proven/v${report.version}`}>Ambit Proven report: v{report.version}</Link></p>
          </div>
          <ul className="why" aria-label="Warnings and checks that did not run">
            {problems.map((c) => (
              <li key={c.id}><Chip status={c.status} /><span><a href={`#${c.id}`}>{c.title}</a>: {c.id === 'versions' ? <Result check={c} report={report} /> : sentence(c.reason || c.summary)}{c.allowedReason && c.status === 'not_run' ? ` ${c.allowedReason}` : ''}</span></li>
            ))}
          </ul>
        </div>
      </div></header>

      <section className="s" id="why"><div className="wrap">
        <p className="mk">Why it exists</p>
        <h2>You should be able to check Ambit, not only trust it.</h2>
        <p className="lede">Ambit sits between your people, your AI agents and your company tools. An AI assistant can now write a gateway stack in an afternoon. The work that stays is checking the stack. Ambit Proven is that checking, done in public: the reports and the results of every check.</p>
        <div className="rules">
          <div className="card"><span className="n">1</span><h3>Outside tools and public standards</h3><p>Each check is a tool or a list that someone else maintains: the <Term id="openssf">OpenSSF</Term>, <Term id="slsa">SLSA</Term>, <Term id="sigstore">Sigstore</Term>, Trivy, the Go team, Kubescape, <Term id="owasp">OWASP</Term> and MITRE. Most of them you can run yourself.</p></div>
          <div className="card"><span className="n">2</span><h3>The release pipeline writes the report</h3><p>Nobody edits the report by hand. The raw result of each check is a file attached to the GitHub release.</p></div>
          <div className="card"><span className="n">3</span><h3>Every result is shown</h3><p>A warning is shown with its written reason. A check that failed is shown as failed, and a failed check with a release gate stops that release. A check that did not run is named, with the reason, and shows no value.</p></div>
          <div className="card"><span className="n">4</span><h3>Every report is public</h3><p>A report is a page on this website and one file on the GitHub release. The page of a patch release can link to the report of its minor release.</p></div>
        </div>
      </div></section>

      <section className="s alt" id="releases"><div className="wrap">
        <p className="mk">Results by release</p>
        <h2>The result of each report</h2>
        <Box label="Results by release" head={['Release', 'Date', 'Result', 'Passed', 'Warnings', 'Failed', 'Not run', 'Report']} rows={history.map((h) => [
          <>v{h.version}</>, <span className="num" key="d">{h.date}</span>, <span className={`res ${RESULT_CLASS[h.result]}`} key="r">{cap(h.result)}</span>,
          h.summary.passed, h.summary.warned, h.summary.failed, h.summary.notRun, <Link to={`/proven/v${h.version}`} key="l">Ambit Proven report: v{h.version}</Link>,
        ])} />
        <p className="tfoot">A version that is not in this table has no report of its own.</p>

        <h3 className="mh">How much Ambit checks, over time <small>counted with git on the tag of each version</small></h3>
        <ul className="grw">
          <Growth title="End-to-end step scripts" total={`${growth.steps[0].n} → ${growth.steps[growth.steps.length - 1].n}`} series={growth.steps} />
          <Growth title="Go test files" total={`${growth.tests[0].n} → ${growth.tests[growth.tests.length - 1].n}`} series={growth.tests} />
          <Growth title="Security advisories fixed" bars total={<>{stepTotal} <small>since v{growth.advisories[2].tag}, through v{growth.advisoriesThrough}</small></>} series={growth.advisories} />
        </ul>
        <p className="tfoot">Counted with git on the tags through v{growth.countedThrough} on {growth.countedOn} (advisories through v{growth.advisoriesThrough}). The counts show how much we check, not how well. Step scripts: files matching <code>test/step*.sh</code>, the scripts that the CI end-to-end job runs. Go test files: <code>*_test.go</code>. Advisories: <a href={`${REPO}/security/advisories`}>published ones</a>, by the version that fixes them. Each line is drawn between its own lowest and highest value; the advisory bars are scaled to the highest count.</p>
      </div></section>

      <section className="s" id="checks"><div className="wrap">
        <p className="mk">The checks, explained</p>
        <h2>Every check: what it is, what it proves, and what it does not</h2>
        <p className="lede">The checks are grouped by four questions. Each card names the tool, with a link, and shows the result in v{report.version}.</p>
        {GROUPS.map((g) => (
          <div key={g.group}>
            <div className="qh" id={g.group}><h3>{g.title}</h3><span>{g.question}</span></div>
            <div className="cks">{report.checks.filter((c) => c.group === g.group).map((c) => <Card key={c.id} check={c} report={report} />)}</div>
          </div>
        ))}
      </div></section>

      <section className="s alt" id="runner"><div className="wrap">
        <p className="mk">Measured on a GitHub-hosted runner</p>
        <h2>The numbers of the v{report.version} report</h2>
        {m ? (
          <div className="runner">
            <span className="lb">{m.label}</span>
            <dl>
              <div><dt>Machine</dt><dd>{m.runner.replace('github-hosted ', 'GitHub-hosted ')}{m.image ? `, image ${m.image}${m.imageVersion ? ` ${m.imageVersion}` : ''}` : ''}</dd></div>
              <div><dt>CPU and memory</dt><dd>{m.cpu}; {m.memoryGiB ?? '?'} GiB</dd></div>
              <div><dt>Cluster</dt><dd><Term id="kind">kind</Term> {(m.kind ?? '').replace(/^kind /, '').split(' ')[0]}, Kubernetes {m.kubernetes ?? '?'}</dd></div>
              <div><dt>When</dt><dd>{m.started ? `${m.started.slice(0, 10)}, ${m.started.slice(11, 16)} to ${(m.finished ?? '').slice(11, 16)} UTC` : '–'}</dd></div>
              {m.run ? <div><dt>Run</dt><dd><a href={m.run}>{m.run.replace(/^.*\/runs\//, 'Run ')}</a></dd></div> : null}
              {m.raw ? <div><dt>Raw file</dt><dd><a href={m.raw.url}>{m.raw.file}</a></dd></div> : null}
            </dl>
          </div>
        ) : <p className="tfoot">Where it was measured is not known: runner.json of the report is missing.</p>}
        <p className="tfoot">Numbers from a shared cloud machine vary from run to run. Use them to compare reports that were measured the same way, not as a promise for your cluster. The machine shown here is the one of the speed numbers; the restart and rollback results can come from another GitHub-hosted machine. Method: <Link to="/docs/performance">Performance</Link>.</p>

        <h3 className="mh">Time Ambit adds <small>milliseconds, lower is better{report.comparison?.previous ? `; v${report.comparison.previous} measured in the same job` : ''}</small></h3>
        <Box label="Time Ambit adds" head={['Call', 'Requests per second', 'Median', '95th percentile', '99th percentile', ...(report.comparison?.previous ? [`Median in v${report.comparison.previous}`] : [])]} rows={added.map((r) => [
          CASES[r.case] ?? r.case, r.rate, fmt(r.p50_ms), fmt(r.p95_ms), fmt(r.p99_ms), ...(report.comparison?.previous ? [fmt(prev.get(`${r.case}@${r.rate}`))] : []),
        ])} />
        <p className="tfoot">Added time is the time with Ambit minus the time without Ambit at the same percentile, so a higher percentile can show a smaller added time. {report.comparison?.rule ?? ''}</p>

        <h3 className="mh">Breaking point</h3>
        <Box label="Breaking point" head={['Call', 'Last step that passed', 'First step that failed', 'What failed']} rows={stress.map(([k, p]) => [
          CASES[k] ?? k, p.lastPassedRate != null ? `${p.lastPassedRate} per second` : '–', p.firstFailedRate != null ? `${p.firstFailedRate} per second` : 'none up to the top step',
          p.limitedBy ? `The ${p.limitedBy}: ${String(p.reason).replace(/_/g, ' ').replace('oom killed', 'out of memory')}` : '–',
        ])} />

        <h3 className="mh">Pods stopped under load <small>{restarts?.totals?.calls_sent?.toLocaleString('en-US')} calls sent during the test</small></h3>
        <Box label="Pods stopped under load" head={['Part stopped', 'How', 'Ready again after', 'Failed calls', 'Audit records lost', 'Audit-gap', 'Console records lost']} rows={stops.map((x) => [
          PARTS[x.id] ?? x.id, HOW[x.method] ?? x.method, `${fmt(x.readyAfterSeconds, 2)} s`, x.errors ?? '–', x.lostRecords ? <b key="l" style={{color: 'var(--warn)'}}>{x.lostRecords}</b> : (x.lostRecords ?? '–'),
          'planned' in x ? (x.gapOk === true ? (x.storeAwayGaps ? `allowed (store-away ${x.storeAwayGaps})` : (x.planned === false ? 'verified' : 'none')) : x.gapOk === false ? 'failed' : 'not measured') : 'not measured',
          typeof x.consoleRecordsLost === 'number' ? x.consoleRecordsLost : ('consoleRecordsLost' in x ? '–' : 'not measured'),
        ])} />
        <p className="tfoot">Duplicates: {restarts?.duplicateRule ?? 'not measured'}. Console records measured: {restarts?.consoleAuditLossMeasured === true ? 'yes' : 'not measured'}. Kill window: {typeof restarts?.killWindowSeconds === 'number' ? `${restarts.killWindowSeconds} s (${restarts.killEndToleranceSeconds ?? 1} s tolerance)` : 'not measured'}. An upgrade from a previous release is not measured by this suite.</p>

        {rollback ? (<>
          <h3 className="mh">Upgrade and rollback</h3>
          <p className="lede" style={{fontSize: 16}}>Release {rollback.previous} installed, upgraded to v{report.version} with <code>ambit upgrade</code>, and rolled back to {rollback.previous}. {rollbackState(rollback.phases) === 'passed' ? `The same ${rollback.checks} checks passed before the upgrade, after the upgrade and after the rollback.` : rollbackState(rollback.phases) === 'failed' ? 'At least one phase failed.' : 'The phases are not recorded in the report.'}</p>
          {rollback.upgradeAudit?.measured === true ? (
            <Box label="Upgrade audit" head={['Previous release', 'Requests sent', 'Answered', 'Records stored', 'Lost: gateway / guard / console', 'Duplicates', 'No answer: not connected / written', 'Audit-gap']} rows={[[
              rollback.upgradeAudit.previousVersion ?? '–', rollback.upgradeAudit.sent ?? '–', rollback.upgradeAudit.answered ?? '–', rollback.upgradeAudit.recordsStored ?? '–',
              `${rollback.upgradeAudit.lostByPart?.gateway ?? '–'} / ${rollback.upgradeAudit.lostByPart?.guard ?? '–'} / ${rollback.upgradeAudit.lostByPart?.console ?? '–'}`,
              rollback.upgradeAudit.duplicates ?? '–', `${rollback.upgradeAudit.notConnected ?? '–'} / ${rollback.upgradeAudit.unanswered ?? '–'}`,
              rollback.upgradeAudit.auditGapOk === true ? `ok${rollback.upgradeAudit.storeAwayGapRecords ? ` (${rollback.upgradeAudit.storeAwayGapRecords} store-away)` : ''}` : rollback.upgradeAudit.auditGapOk === false ? 'failed' : 'not measured',
            ]]} />
          ) : <p className="tfoot">Upgrade audit records: not measured in this report.</p>}
          {rollback.upgradeAudit?.notRestarted?.length ? <p className="tfoot">Not restarted by this upgrade: {rollback.upgradeAudit.notRestarted.join(', ')}.</p> : null}
        </>) : null}
      </div></section>

      <section className="s" id="upstream"><div className="wrap">
        <p className="mk">Upstream parts and security fixes</p>
        <h2>Every part from another project, and how current it is in v{report.version}</h2>
        <div className="rulebox">
          <div className="card"><b>7 days</b><span>for a High or Critical upstream security fix that applies to Ambit: it ships in a patch release.</span></div>
          <div className="card"><b>30 days</b><span>for a Medium fix. A Low fix, or one that does not apply to Ambit, goes into the next release.</span></div>
          <div className="card"><b>Newest patch</b><span>A release moves each part to the newest patch on its line. Day 0 is the day upstream publishes a release that contains the fix.</span></div>
        </div>
        <Box label={`Upstream parts in v${report.version}`} head={['Part', `Pinned in v${report.version}`, 'Newest patch of its line', 'Newest upstream', 'Open upstream security advisories', 'Accepted image findings', 'State']} rows={rows.map((r) => {
          const acc = acceptedFor(r.name, r.kind);
          const hits = acc.reduce((n, a) => n + a.hits, 0);
          const issues = [...new Set(acc.map((a) => a.issue).filter(Boolean))] as string[];
          return [
            <>{r.name}<small>{r.kind}</small></>,
            <span className="num" key="p">{r.pinned}</span>, <span className="num" key="s">{r.sameLine ?? '–'}</span>, <span className="num" key="n">{r.newest ?? '–'}</span>,
            r.advisories.length ? r.advisories.map((a) => <span key={a.id}>{a.url ? <a href={a.url}>{a.id}</a> : a.id} ({a.severity}{a.fixedVersion ? `, fixed in ${a.fixedVersion}` : a.waiting ? `; no upstream fix yet, waiting since ${a.waiting}` : ''}{a.days != null ? `, ${a.days} days since the fix` : ''}) </span>) : 'None',
            acc.length ? <>{hits} High or Critical hits, until {acc[0].until ?? '–'}; {issues.map((u, i) => <span key={u}>{i ? ', ' : ''}<a href={u}>{u.replace(/^.*\/issues\//, '#')}</a></span>)}</> : (r.kind === 'image' ? 'None' : '–'),
            <span className={`res ${STATE[partState(r)][0]}`} key="st">{STATE[partState(r)][1]}</span>,
          ];
        })} />
        <p className="tfoot">"Current" means the part is on the newest patch of its version line. A newer line is a separate decision for a later release. A hit is one finding in one image report. Raw file: <a href={`${REPO}/releases/download/${report.tag}/ambit-proven-${report.version}-versions.json`}>ambit-proven-{report.version}-versions.json</a>.</p>
      </div></section>

      <section className="s alt" id="notyet"><div className="wrap">
        <p className="mk">Not covered yet</p>
        <h2>What Ambit Proven does not cover, and when it comes</h2>
        <div className="later">
          {report.notCovered.map((n) => <div className="card" key={n.title}><span className="next">{n.when}</span><h3>{n.title}</h3><p>{n.text}</p></div>)}
        </div>
        <p className="tfoot" style={{marginTop: 22}}>Each report is made by <code>hack/proven-report.py</code> in the release workflow and attached to the GitHub release with its raw results. <a href={`${REPO}/releases/download/${report.tag}/ambit-proven-${report.version}.json`}>Download ambit-proven-{report.version}.json</a> · <Link to={`/proven/v${report.version}`}>Ambit Proven report: v{report.version}</Link></p>
      </div></section>
    </Page>
  );
}
