import type {ReactNode} from 'react';
import Head from '@docusaurus/Head';
import Layout from '@theme/Layout';
import Link from '@docusaurus/Link';
import ProvenMarks from '../home/ProvenMarks';
import '../../css/proven.css';
import {reportDescription, reportTitle} from './meta';
import {reportPath} from '../../data/ambit-proven';
import type {Check, Group, HistoryItem, PageData, Report, Status} from './types';

const SITE = 'https://ambitproject.dev';
const REPO = 'https://github.com/craftsman-apps/ambit';

const QUALITIES: {group: Group; title: string; question: string; id: string}[] = [
  {group: 'secure', id: 'secure', title: 'Secure', question: 'Who reviewed it, and what did they find?'},
  {group: 'measured', id: 'measured', title: 'Measured', question: 'How much time does it add, and where does it break?'},
  {group: 'reliable', id: 'reliable', title: 'Reliable', question: 'Does it survive restarts and upgrades?'},
  {group: 'current', id: 'current', title: 'Current', question: 'How far behind upstream is it?'},
];
const CHIP: Record<Status, string> = {pass: 'Passed', warn: 'Warning', fail: 'Failed', not_run: 'Not run', info: 'Score'};
const RESULT_CHIP: Record<Report['result'], {cls: string; text: string}> = {
  passed: {cls: 'pass', text: 'Passed'},
  'passed with warnings': {cls: 'warn', text: 'Passed with warnings'},
  failed: {cls: 'fail', text: 'Failed'},
};


const ms = (n: number | null | undefined) => (typeof n === 'number' ? `${n.toFixed(1)}` : '–');
const Chip = ({status}: {status: Status}) => <span className={`res ${status === 'info' ? 'na' : status === 'not_run' ? 'na' : status}`}>{CHIP[status]}</span>;
const SummaryBar = ({s}: {s: Report['summary']}) => {
  const total = s.passed + s.warned + s.failed + s.notRun;
  return (
    <div className="seg" role="img" aria-label={`${total} checks with a release gate: ${s.passed} passed, ${s.warned} warnings, ${s.failed} failed, ${s.notRun} not run`}>
      {s.passed > 0 && <i className="fill-p" style={{flex: s.passed}} />}
      {s.warned > 0 && <i className="fill-w" style={{flex: s.warned}} />}
      {s.failed > 0 && <i className="fill-f" style={{flex: s.failed}} />}
      {s.notRun > 0 && <i className="fill-n" style={{flex: s.notRun}} />}
    </div>
  );
};

function Table({head, rows}: {head: ReactNode[]; rows: ReactNode[][]}) {
  return (
    <div className="tbox">
      <table>
        <thead><tr>{head.map((h, i) => <th key={i} scope="col">{h}</th>)}</tr></thead>
        <tbody>{rows.map((r, i) => <tr key={i}>{r.map((c, j) => (j === 0 ? <th key={j} scope="row">{c}</th> : <td key={j}>{c}</td>))}</tr>)}</tbody>
      </table>
    </div>
  );
}

// The numbers behind a check, by check id. A check that did not run has none.
function Detail({check, report}: {check: Check; report: Report}): ReactNode {
  const d = check.detail;
  if (check.status === 'not_run') return null;
  switch (check.id) {
    case 'scorecard':
      return (
        <>
          <div className="meter" role="img" aria-label={`Score ${d.score} out of 10`}><i style={{width: `${Math.max(0, Math.min(100, d.score * 10))}%`}} /></div>
          <p className="note">Read from scorecard.dev{d.date ? ` on ${String(d.date).slice(0, 10)}` : ''}. Lowest checks: {(d.lowest ?? []).slice(0, 6).map((c: {name: string; score: number}) => `${c.name} ${c.score}`).join(', ')}.</p>
          <p className="ev"><a href="https://scorecard.dev/viewer/?uri=github.com/craftsman-apps/ambit">Public score page</a></p>
        </>
      );
    case 'bestpractices':
      return <p className="ev">{d.url ? <a href={d.url}>The project's answers on bestpractices.dev</a> : null}</p>;
    case 'codeql': {
      const s = d.bySeverity ?? {};
      return <p className="note">Open alerts by severity: Critical {s.critical ?? 0}, High {s.high ?? 0}, Medium {s.medium ?? 0}, Low {s.low ?? 0}.</p>;
    }
    case 'govulncheck':
      return <p className="note">Findings of any kind: {d.findings ?? 0}. In packages that are not called: {d.packageOnly ?? 0}. In modules that are not used: {d.moduleOnly ?? 0}.</p>;
    case 'trivy': {
      const c = d.counts ?? {};
      return (
        <>
          <div className="sev" aria-label="Findings of all images, by severity">
            {(['critical', 'high', 'medium', 'low'] as const).map((k) => <div key={k} className={k === 'critical' ? 'c' : k === 'high' ? 'h' : undefined}><b>{c[k] ?? 0}</b>{k[0].toUpperCase() + k.slice(1)}</div>)}
          </div>
          <p className="note"><b>{d.hits ?? 0}</b> Critical and High hits across {d.reports ?? 0} image reports. A hit is one finding in one image report, so a vulnerability that is in several images counts several times.
            {' '}<b>{d.explainedFindings ?? 0}</b> of the hits have a statement in the VEX file that a release accepts ({d.explainedStatements ?? 0} statements for {d.explainedDistinct ?? 0} distinct vulnerabilities): fixed, not affected, or affected with an approved, dated release exception (listed below).
            {d.acceptedAffected ? <>{' '}<b>{d.acceptedAffected}</b> of them are affected and accepted by an exception; each names its tracking issue and its review date.</> : null}
            {' '}<b>{d.remainingCriticalHigh}</b> {d.remainingCriticalHigh === 1 ? 'has' : 'have'} no statement that a release accepts: no statement, a statement that is still under investigation, or an affected one without an approved exception.
            {d.ownImage ? <> Ambit's own console image: {d.ownImage.critical} Critical, {d.ownImage.high} High.</> : null}
            {d.grypeCounts ? <> Grype, as a second opinion: {d.grypeCounts.critical ?? 0} Critical, {d.grypeCounts.high ?? 0} High.</> : null}</p>
          {(d.accepted ?? []).length ? (
            <>
              <p className="note"><b>Accepted for this release:</b> these hits do affect the image. Each has a dated exception that the owner approved{d.acceptedUntil ? `; the earliest ends on ${d.acceptedUntil}` : ''}.</p>
              <Table head={['Image', 'Vulnerability', 'Severity', 'Hits', 'Exception ends', 'Tracking issue']}
                rows={d.accepted.map((r: any) => [r.image, r.vulnerability, r.severity, r.hits, r.until ?? '–', r.issue ? <a key="i" href={r.issue}>{r.issue.replace(/^.*\/issues\//, '#')}</a> : '–'])} />
            </>
          ) : null}
        </>
      );
    }
    case 'kubescape':
      return (
        <Table head={['Render', 'NSA/CISA score', 'Failed controls', 'With a written reason', 'Without']}
          rows={Object.entries<any>(d.renders ?? {}).map(([name, r]) => [name === 'all' ? 'Every optional feature on' : name === 'default' ? 'Default values' : name,
            r.nsaScore != null ? `${Math.round(r.nsaScore)} %` : '–', r.failedControls ?? '–', r.excepted ?? '–', r.unexplained ?? '–'])} />
      );
    case 'ai':
      return (
        <>
          <Table head={['List', 'Tested', 'Out of scope', 'Failed', 'Not run', 'Items']}
            rows={(d.lists ?? []).map((l: any) => [<>{l.name}{l.version ? <small> {l.version}</small> : null}</>, <b key="t">{l.tested}</b>, l.out_of_scope, l.failed, l.not_run, l.total])} />
          <p className="ev">What each item maps to, and what stays out of a gateway's reach: <Link to={report.attack?.docs ?? '/docs/attack-tests'}>Attack tests and the OWASP mapping</Link>.</p>
        </>
      );
    case 'added':
      return (
        <>
          <Table head={['Case', 'Requests per second', 'Added, median (ms)', 'Added, 95th percentile (ms)', 'Added, 99th percentile (ms)']}
            rows={(d.added ?? []).map((r: any) => [r.case, r.rate, ms(r.p50_ms), ms(r.p95_ms), ms(r.p99_ms)])} />
          {(d.added ?? []).some((r: any) => r.p99Reason) ? <p className="ev">99th percentile not shown: {(d.added ?? []).filter((r: any) => r.p99Reason).map((r: any) => `${r.case} at ${r.rate} requests per second (${r.p99Reason})`).join('; ')}.</p> : null}
        </>
      );
    case 'stress':
      return (
        <Table head={['Path', 'Last step that passed (requests per second)', 'First step that failed', 'Limited by']}
          rows={Object.entries<any>(d.paths ?? {}).map(([name, p]) => [name, p.lastPassedRate ?? '–', p.firstFailedRate ?? 'none up to the top step', p.limitedBy ? `${p.limitedBy} (${p.reason})` : '–'])} />
      );
    case 'restarts':
      return (
        <>
          <Table head={['Component stopped', 'How', 'Ready again after (s)', 'Failed calls', 'Audit records lost', 'Audit-gap', 'Console records lost']}
            rows={(d.stops ?? []).map((s: any) => [s.id, s.method, s.readyAfterSeconds ?? '–', s.errors ?? '–', s.lostRecords ?? '–',
              'planned' in s ? (s.gapOk === true ? (s.storeAwayGaps ? `allowed (store-away ${s.storeAwayGaps})` : (s.planned === false ? 'verified' : 'none')) : s.gapOk === false ? 'failed' : 'not measured') : 'not measured',
              typeof s.consoleRecordsLost === 'number' ? s.consoleRecordsLost : ('consoleRecordsLost' in s ? '–' : 'not measured')])} />
          <p className="note">Duplicates: {d.duplicateRule ?? 'not measured'}. Console records measured: {d.consoleAuditLossMeasured === true ? 'yes' : 'not measured'}. Kill window: {typeof d.killWindowSeconds === 'number' ? `${d.killWindowSeconds} s (${d.killEndToleranceSeconds ?? 1} s tolerance)` : 'not measured'}. An upgrade from a previous release is not measured by this suite.</p>
          {d.passRule ? <p className="note"><b>Rule of the suite.</b> {d.passRule}</p> : null}
        </>
      );
    case 'rollback': {
      const ua = d.upgradeAudit;
      return (
        <>
          <p className="note">Previous release {d.previous ?? 'not named'}; {d.checks} checks in all phases: {Object.entries<boolean>(d.phases ?? {}).map(([k, v]) => `${k.replace(/_/g, ' ')} ${v ? 'passed' : 'failed'}`).join(', ')}.</p>
          {ua?.measured === true ? (
            <Table head={['Previous release', 'Requests sent', 'Answered', 'Records stored', 'Lost: gateway / guard / console', 'Duplicates', 'No answer: not connected / written', 'Audit-gap']}
              rows={[[ua.previousVersion ?? '–', ua.sent ?? '–', ua.answered ?? '–', ua.recordsStored ?? '–',
                `${ua.lostByPart?.gateway ?? '–'} / ${ua.lostByPart?.guard ?? '–'} / ${ua.lostByPart?.console ?? '–'}`,
                ua.duplicates ?? '–', `${ua.notConnected ?? '–'} / ${ua.unanswered ?? '–'}`, ua.auditGapOk === true ? `ok${ua.storeAwayGapRecords ? ` (${ua.storeAwayGapRecords} store-away)` : ''}` : ua.auditGapOk === false ? 'failed' : 'not measured']]} />
          ) : <p className="note">Upgrade audit records: not measured in this report.</p>}
          {ua?.notRestarted?.length ? <p className="note">Not restarted by this upgrade: {ua.notRestarted.join(', ')}.</p> : null}
        </>
      );
    }
    default:
      return null;
  }
}

function CheckCard({check, report}: {check: Check; report: Report}) {
  return (
    <article className={`ck${check.id === 'versions' || check.id === 'ai' || check.id === 'trivy' || check.id === 'kubescape' || check.id === 'added' || check.id === 'stress' || check.id === 'restarts' ? ' wide' : ''}`} id={check.id}>
      <header><h3>{check.title}</h3><Chip status={check.status} /></header>
      {check.value ? <p className="big2">{check.value}</p> : null}
      <p className="who">{check.summary}</p>
      {check.reason ? <p className="why1"><b>{check.status === 'not_run' ? 'Why it did not run: ' : 'Reason: '}</b>{check.reason}</p> : null}
      {check.allowedReason ? <p className="why1"><b>Allowed to stay not run: </b>{check.allowedReason}</p> : null}
      <Detail check={check} report={report} />
      {!check.gate && check.status !== 'not_run' ? <p className="ev">A score, not a release gate.</p> : null}
      {check.raw ? <p className="ev">Raw result: <a href={check.raw.url}>{check.raw.file}</a> (a file of the release)</p> : null}
    </article>
  );
}

function Versions({report}: {report: Report}) {
  const rows = report.versions;
  if (!rows) return null;
  return (
    <Table head={['Part', 'In this release', 'Newest on its line', 'Newest upstream', 'Upstream security fixes', 'State']}
      rows={rows.map((r) => [
        <>{r.name}<small>{r.kind}</small></>,
        <code key="p">{r.pinned}</code>, r.sameLine ? <code key="s">{r.sameLine}</code> : '–', r.newest ? <code key="n">{r.newest}</code> : '–',
        r.advisories.length ? r.advisories.map((a) => <span key={a.id}>{a.url ? <a href={a.url}>{a.id}</a> : a.id} ({a.severity}{a.fixedVersion ? `, fixed in ${a.fixedVersion}` : ''}{a.days != null ? `, ${a.days} days since the fix` : a.waiting ? `, no upstream fix since ${a.waiting}` : ''}); </span>) : 'None',
        <span key="st" className={`res ${r.status === 'current' ? 'pass' : r.status === 'behind' || r.status === 'waiting_on_upstream' ? 'warn' : 'na'}`}>{r.status === 'current' ? 'Current' : r.status === 'behind' ? 'Behind' : r.status === 'waiting_on_upstream' ? 'Waiting on upstream' : 'Not a version tag'}</span>,
      ])} />
  );
}

function Comparison({report}: {report: Report}) {
  const c = report.comparison;
  const notComparable = c?.notComparable ?? [];  // a report made before this field existed has none
  if (!c || (c.rows.length === 0 && notComparable.length === 0)) return null;
  const delta = (a: number | null, b: number | null) => { if (a === null || b === null) return '–'; const x = b - a; return `${x > 0 ? '+' : ''}${x.toFixed(1)}`; };
  const late = c.rows.filter((r) => r.p99Reason);
  return (
    <>
      <div className="tcap"><h3 id="compare">Compared with the previous release{c.previous ? `, v${c.previous}` : ''}</h3></div>
      <p className="who">Both releases were measured one after the other in the same job, on the same runner. The table compares the time that Ambit adds: the time of a case minus the time of the direct baseline (the same requests without Ambit) of the same release, at the same requests per second. Times are in milliseconds; a negative change is faster. The raw times of both releases are in the raw file of the release. {c.rule ?? ''}</p>
      {c.rows.length > 0 ? (
        <Table head={['Case', 'Requests per second', 'Added, median: previous → this', 'Change', 'Added, 99th percentile: previous → this', 'Change']}
          rows={c.rows.map((r) => [r.case, r.rate, `${ms(r.previous.p50_ms)} → ${ms(r.candidate.p50_ms)}`, delta(r.previous.p50_ms, r.candidate.p50_ms),
            `${ms(r.previous.p99_ms)} → ${ms(r.candidate.p99_ms)}`, delta(r.previous.p99_ms, r.candidate.p99_ms)])} />
      ) : null}
      {late.length > 0 ? <p className="ev">99th percentile not shown: {late.map((r) => `${r.case} at ${r.rate} requests per second (${r.p99Reason})`).join('; ')}.</p> : null}
      {notComparable.length > 0 ? (
        <>
          <p className="why1"><b>Not comparable in this run: </b>the two measurements of the cases below cannot be compared, because the direct baseline, which does not pass Ambit, was not the same in the two measurements. The direct numbers are shown.</p>
          <Table head={['Direct baseline', 'Requests per second', 'Cases that use it', 'Direct median: previous → this', 'Direct 99th percentile: previous → this']}
            rows={notComparable.map((n) => [n.baseline, n.rate, n.cases.join(', '), `${ms(n.previous.p50_ms)} → ${ms(n.candidate.p50_ms)}`, `${ms(n.previous.p99_ms)} → ${ms(n.candidate.p99_ms)}`])} />
        </>
      ) : null}
    </>
  );
}

function History({items, current}: {items: HistoryItem[]; current: string}) {
  if (items.length < 2) return null;
  return (
    <div>
      <p className="strip-h">Every report on this site</p>
      <div className="rstrip">
        {items.slice(0, 5).map((h) => (
          <div key={h.version} className={`rs${h.version === current ? ' cur' : ''}`}>
            <span className="v"><Link to={`/proven/v${h.version}`}>v{h.version}</Link></span><span className="d">{h.date}</span>
            <SummaryBar s={h.summary} />
            <span className="n">{h.summary.passed} passed · {h.summary.warned} warn · <b>{h.summary.failed} failed</b></span>
          </div>
        ))}
      </div>
    </div>
  );
}

export default function ProvenReport({data}: {data: PageData}): ReactNode {
  const {report, history} = data;
  const total = report.summary.passed + report.summary.warned + report.summary.failed + report.summary.notRun;
  const chip = RESULT_CHIP[report.result];
  const problems = report.checks.filter((c) => c.status === 'warn' || c.status === 'fail' || c.status === 'not_run');
  const m = report.measuredOn;
  const byGroup = (g: Group) => report.checks.filter((c) => c.group === g);
  return (
    <Layout title={reportTitle(report.version)} description={reportDescription(report.version)}>
      {data.alias ? (
        <Head>
          <link rel="canonical" href={`${SITE}${reportPath(report.version)}`} />
        </Head>
      ) : null}
      <main className="pv">
        <header className="top" id="top">
          <div className="wrap">
            <p className="crumb"><Link to="/">Ambit</Link> / Ambit Proven / v{report.version}</p>
            <h1>{reportTitle(report.version)}</h1>
            <p className="meta">
              <span>Released {report.date}</span>
              <span>Commit <a href={`${REPO}/commit/${report.commit}`}><code>{report.commit.slice(0, 8)}</code></a></span>
              <span>Made by the release pipeline; nobody edits it by hand</span>
              <span><a href={`${REPO}/releases/tag/${report.tag}`}>Release {report.tag}</a> · file <code>ambit-proven-{report.version}.json</code></span>
            </p>
            <div className="sum">
              <div className="verdict">
                <p className="lbl">Overall result</p>
                <div className="big"><span className={`res ${chip.cls}`}>{chip.text}</span></div>
                <SummaryBar s={report.summary} />
                <div className="counts">
                  <div><b>{report.summary.passed}</b>passed of {total}</div>
                  <div><b>{report.summary.warned}</b>warnings, each with a reason</div>
                  <div><b>{report.summary.failed}</b>failed</div>
                </div>
                {report.summary.notRun > 0 ? <p className="note"><b>{report.summary.notRun}</b> {report.summary.notRun === 1 ? 'check' : 'checks'} did not run; each says why below. A check that did not run shows no value.</p> : null}
                {problems.length ? (
                  <ul className="why" aria-label="Reasons for the warnings, failures and checks that did not run">
                    {problems.map((c) => <li key={c.id}><span><a href={`#${c.id}`}>{c.title}</a>: {c.reason}{c.allowedReason ? <> Allowed to stay not run: {c.allowedReason}</> : null}</span></li>)}
                  </ul>
                ) : null}
                <p className="note">How to read it: Passed means the check met its rule. A warning has a written reason. A failed check is shown as failed, with its reason. A check that did not run shows no value. {report.summary.info} {report.summary.info === 1 ? 'score has' : 'scores have'} no gate and {report.summary.info === 1 ? 'is' : 'are'} not counted.</p>
              </div>
              <History items={history} current={report.version} />
            </div>
            <nav className="toc" aria-label="The four qualities">
              {QUALITIES.map((q) => <a key={q.id} href={`#${q.id}`}>{q.title}</a>)}
              <a href="#notyet">Not covered yet</a>
            </nav>
          </div>
        </header>

        <section className="g" id="marks">
          <div className="wrap">
            <p className="mk">The marks on the homepage</p>
            <h2>What the strip shows for this release</h2>
            <p className="lede">Each mark comes from a check below that ran and passed. A check that did not run, or failed, has no mark.</p>
            {report.marks.length ? <ProvenMarks data={{version: report.version, checkedAt: report.date, marks: report.marks.map((mk) => ({...mk, href: mk.href.replace(/^\/proven#/, '#')}))}} /> : <p className="note">No check of this release has a result that qualifies for a mark.</p>}
          </div>
        </section>

        {m ? (
          <section className="g alt" id="runner">
            <div className="wrap">
              <p className="runner"><b>{m.label}.</b> {m.runner}; {m.os}{m.image ? `; image ${m.image}${m.imageVersion ? ` ${m.imageVersion}` : ''}` : ''}; {m.cpu}; {m.memoryGiB ?? '?'} GiB memory; {m.kind ?? 'kind'}; Kubernetes {m.kubernetes ?? '?'}.
                {m.run ? <> <a href={m.run}>The release run</a>{m.raw ? <>, <a href={m.raw.url}>runner.json</a></> : null}.</> : null}</p>
              <p className="who">Numbers from a shared cloud runner vary from run to run. Use them to compare releases that were measured the same way, not as a promise for your cluster.</p>
            </div>
          </section>
        ) : (
          <section className="g alt" id="runner"><div className="wrap"><p className="runner"><b>Where it was measured is not known:</b> runner.json of the release run is missing.</p></div></section>
        )}

        {QUALITIES.map((q, i) => (
          <section key={q.id} className={`g${i % 2 === 0 ? ' alt' : ''}`} id={q.id}>
            <div className="wrap">
              <p className="mk">{q.title}</p>
              <h2>{q.question}</h2>
              <div className="cards">
                {byGroup(q.group).map((c) => <CheckCard key={c.id} check={c} report={report} />)}
              </div>
              {q.group === 'measured' ? <Comparison report={report} /> : null}
              {q.group === 'current' ? (
                <>
                  <div className="tcap"><h3>Versions in v{report.version}</h3></div>
                  <Versions report={report} />
                  <p className="tfoot">Rule: every release moves each part to the newest patch on its line. A fix for a High or Critical upstream advisory that applies to Ambit ships in a patch release within 7 days, Medium within 30 days. Day 0 is the day upstream publishes a release that contains the fix.</p>
                </>
              ) : null}
            </div>
          </section>
        ))}

        <section className="g" id="notyet">
          <div className="wrap">
            <p className="mk">Not covered yet</p>
            <h2>What this report does not cover, and when it comes</h2>
            <div className="later">
              {report.notCovered.map((n) => (
                <div className="lt" key={n.title}><span className="res next">{n.when}</span><h3>{n.title}</h3><p>{n.text}</p></div>
              ))}
            </div>
          </div>
        </section>

        <footer className="foot">
          <div className="wrap">
            <p>This report was made on {report.generatedAt.slice(0, 10)} by <code>hack/proven-report.py</code> in the release workflow, and attached to the release with its raw results. It lists every check; one that did not run says so.</p>
            <p><a href={`${REPO}/releases/download/${report.tag}/ambit-proven-${report.version}.json`}>Download ambit-proven-{report.version}.json</a> · <Link to="/docs/compliance">Compliance and audits</Link></p>
          </div>
        </footer>
      </main>
    </Layout>
  );
}
