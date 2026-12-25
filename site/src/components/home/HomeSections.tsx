import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import provenData from '../../data/ambit-proven.json';
import type {ProvenData} from '../../data/ambit-proven';
import {Term} from '../terms/Term.ts';
import {range, type ProvenFacts} from '../site/blocks';
import MarkLabel from './MarkLabel';

// The home page: five sections. The version, its date and the Ambit Proven numbers are read at build time (CHANGELOG.md, the
// newest report in src/data/proven, and the strip of marks in src/data/ambit-proven.json), so nothing here names a release by hand.
const PROVEN = provenData as ProvenData;

const resultText = (p: ProvenFacts): string =>
  `${p.result[0].toUpperCase()}${p.result.slice(1)}: ${p.passed} checks passed, ${p.failed} failed.`;

export default function HomeSections(): ReactNode {
  const {version, released, proven} = useDocusaurusContext().siteConfig.customFields as {version: string; released: string; proven: ProvenFacts};
  const p = proven;
  return (
    <>
      <section className="hero" id="top">
        <div className="wrap">
          <Link className="rel" to="/releases"><i></i><span>{`Ambit ${version}, released ${released}. `}<u>Release notes</u></span></Link>
          <h1>
            The <Term id="ai-gateway">AI gateway</Term> stack for enterprises. <span>Assembled, tested and security-reviewed.</span>
          </h1>
          <p className="oss">
            Open source. No paid edition.
          </p>
          <p className="sub">
            Give each <Term id="agent">agent</Term> an owner, allowed tools, an <Term id="audit-trail">audit trail</Term>, and a <Term id="kill-switch">kill switch</Term>.
          </p>
          <div className="ctas">
            <a className="btn go" href="#start">Start on your laptop</a><Link className="btn" to="/docs/install">Install on your cluster</Link>
          </div>
          <p>
            <Link className="pchip" to="/proven"><span className="pn">Ambit Proven · v{p.version}</span><span>{resultText(p)}</span><u>What we check</u></Link>
          </p>
          <figure className="flow" aria-label="What Ambit does with every call">
            <div className="end">
              <p className="end-h">
                Who calls
              </p>
              <div className="grp">
                <b>People</b>
              </div>
              <div className="grp">
                <b>Coding agents</b>
              </div>
              <div className="grp">
                <b>Bots on hosted platforms</b><span className="ptag exp">experimental</span>
              </div>
            </div>
            <div className="conn" aria-hidden="true">
            </div>
            <div className="cl">
              <span className="cl-h">Your <Term id="cluster">Kubernetes cluster</Term></span>
              <div className="core">
                <div className="core-h">
                  <svg viewBox="0 0 32 32" aria-hidden="true"><path d="M25.53 21.50A11 11 0 1 1 25.53 10.50" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" /><path d="M16 16H30" fill="none" stroke="var(--logo)" strokeWidth="3" strokeLinecap="round" /><circle cx="16" cy="16" r="3.5" fill="var(--logo)" /></svg>Ambit
                </div>
                <ol className="gates">
                  <li>
                    <i className="lb"></i><b>Owner</b>
                  </li>
                  <li>
                    <i className="lb"></i><b>Allowed tools</b>
                  </li>
                  <li>
                    <i className="lb"></i><b><Term id="masking">Masked results</Term></b><span className="ptag off">off by default</span>
                  </li>
                  <li>
                    <i className="lb"></i><b>Audit trail</b><span className="ptag off">on by default</span>
                  </li>
                  <li className="stop">
                    <i className="lb"></i><b>Kill switch</b><span className="ptag exp">experimental</span>
                  </li>
                </ol>
              </div>
            </div>
            <div className="conn" aria-hidden="true">
            </div>
            <div className="end">
              <p className="end-h">
                Where the call goes
              </p>
              <div className="grp">
                <b>Model providers</b>
              </div>
              <div className="grp">
                <b>Your <Term id="mcp-server">MCP servers</Term></b>
              </div>
            </div>
          </figure>
          <p className="flow-cap">
            Ambit installs agentgateway, ToolHive, Dex, Valkey and ClickHouse in your cluster and joins them. You can read and change each part. <Link to="/stack">The stack</Link>
          </p>
        </div>
      </section>

      <section className="s alt" id="why">
        <div className="wrap">
          <p className="mk">
            Why you need it
          </p>
          <h2>
            AI agents now call company tools. Ambit answers four questions about them.
          </h2>
          <div className="fq">
            <article className="card">
              <h3>
                Who owns this agent, and what can it touch?
              </h3>
              <p>
                A named owner, its own <Term id="api-key">key</Term> and a list of allowed tools. You can stop it on every gateway.
              </p>
              <span className="ft"><Link className="go" to="/agent-control">Agent control</Link><span className="ptag exp">experimental</span></span>
            </article>
            <article className="card">
              <h3>
                Which models and tools may each team use?
              </h3>
              <p>
                Rules from your company groups, and budgets per day, week or month. When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly.
              </p>
              <span className="ft"><Link className="go" to="/access">Models, tools and budgets</Link></span>
            </article>
            <article className="card">
              <h3>
                A person left. Do their keys still work?
              </h3>
              <p>
                One <Term id="scim">SCIM</Term> deactivation ends their sessions and keys, and stops the agents that act as them.
              </p>
              <span className="ft"><Link className="go" to="/sign-in">Sign-in and offboarding</Link></span>
            </article>
            <article className="card">
              <h3>
                What did the agent do?
              </h3>
              <p>
                Every call that reaches a gateway is recorded when audit is on, refusals too; delivery is best effort. Prompts and answers are stored only if an admin opens a capture window.
              </p>
              <span className="ft"><Link className="go" to="/audit-trail">Audit trail</Link><span className="ptag off">on by default</span></span>
            </article>
          </div>
        </div>
      </section>

      <section className="s" id="difference">
        <div className="wrap">
          <p className="mk">
            How Ambit is different
          </p>
          <h2>
            The whole stack, in your own cluster.
          </h2>
          <p className="lede">
            The parts are free; joining them is the work. Ambit pins a version of every part and tests the parts together.
          </p>
          <div className="tbox cmp" tabIndex={0} role="region" aria-label="Compact comparison">
            <table>
              <thead>
                <tr>
                  <th className="q" scope="col">
                    <span style={{position: "absolute", left: "-9999px"}}>Question</span>
                  </th>
                  <th scope="col" className="am">
                    Ambit
                  </th>
                  <th scope="col">
                    ToolHive
                  </th>
                  <th scope="col">
                    agentgateway
                  </th>
                  <th scope="col">
                    LiteLLM
                  </th>
                  <th scope="col">
                    Obot
                  </th>
                  <th scope="col">
                    AWS and Cloudflare
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <th scope="row" className="q">
                    What it is
                  </th>
                  <td className="am">
                    <span className="v">The whole stack, joined</span>
                  </td>
                  <td>
                    Runs MCP servers
                  </td>
                  <td>
                    Proxy for model and MCP calls
                  </td>
                  <td>
                    One API for many models
                  </td>
                  <td>
                    A stack
                  </td>
                  <td>
                    A hosted gateway
                  </td>
                </tr>
                <tr>
                  <th scope="row" className="q">
                    Where it runs
                  </th>
                  <td className="am">
                    Your Kubernetes
                  </td>
                  <td>
                    Laptop or Kubernetes
                  </td>
                  <td>
                    Your servers
                  </td>
                  <td>
                    Your servers
                  </td>
                  <td>
                    Obot Cloud or yours
                  </td>
                  <td>
                    The vendor's cloud
                  </td>
                </tr>
                <tr>
                  <th scope="row" className="q">
                    Read and change it
                  </th>
                  <td className="am">
                    <span className="v yes">Every part</span>
                  </td>
                  <td>
                    <span className="v yes">Yes</span>
                  </td>
                  <td>
                    <span className="v yes">Yes</span>
                  </td>
                  <td>
                    <span className="v yes">Yes</span>
                  </td>
                  <td>
                    <span className="v yes">Yes</span>
                  </td>
                  <td>
                    <span className="v no">No</span>
                  </td>
                </tr>
                <tr>
                  <th scope="row" className="q">
                    Paid edition
                  </th>
                  <td className="am">
                    <span className="v yes">None</span>
                  </td>
                  <td>
                    Stacklok Enterprise
                  </td>
                  <td>
                    Solo.io Enterprise
                  </td>
                  <td>
                    Enterprise: SSO above 5 users, SCIM
                  </td>
                  <td>
                    Cloud and Enterprise
                  </td>
                  <td>
                    Paid service
                  </td>
                </tr>
                <tr>
                  <th scope="row" className="q">
                    Maturity
                  </th>
                  <td className="am">
                    <span className="v part">Alpha, since 2026</span>No paid support
                  </td>
                  <td>
                    Stacklok support
                  </td>
                  <td>
                    Linux Foundation
                  </td>
                  <td>
                    Since 2023
                  </td>
                  <td>
                    Paid support
                  </td>
                  <td>
                    Vendor support
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <p className="tfoot">
            Read on 2026-12-17 from each project's own pages. <Link to="/compare">Sources and the full comparison</Link>
          </p>
        </div>
      </section>

      <section className="s alt" id="proven"><div className="wrap">
        <p className="mk">Ambit Proven</p>
        <h2>Security and speed, measured.</h2>
        <p className="lede">Attack tests, measurements and supply-chain checks, with every result published.</p>
        <div className="pv-head"><span className="pn">Ambit Proven · v{p.version}</span><span className={`res ${p.failed ? 'fail' : p.warned ? 'warn' : 'pass'}`}>{p.result[0].toUpperCase() + p.result.slice(1)}</span><span>{p.passed} passed, {p.failed} failed. Checked {p.date}.</span></div>
        <ul className="mgrid">
          {PROVEN.marks.filter((m) => m.value.trim() !== '').slice(0, 8).map((m) => (
            <li className="mm" key={m.id}><span className="n"><MarkLabel id={m.id} label={m.label} /></span><Link to={m.href}>{m.value}</Link></li>
          ))}
        </ul>
        <div className="nums">
          {p.modelMs ? <div><b>{range(p.modelMs)}</b><span>added to a model call, <Term id="median">median</Term></span></div> : null}
          {p.rps ? <div><b>{p.rps}</b><span><Term id="rps">requests per second</Term>: the highest load step that passed</span></div> : null}
          <div className="on">v{p.version} run, on a <Term id="runner">GitHub-hosted runner</Term>{p.vcpu ? ` with ${p.vcpu} vCPU` : ''}</div>
        </div>
        <div className="ctas"><Link className="btn go" to="/proven">What each check means</Link><Link className="btn" to={`/proven/v${p.version}`}>Ambit Proven report: v{p.version}</Link></div>
      </div></section>

      <section className="s" id="start">
        <div className="wrap">
          <p className="mk">
            Start
          </p>
          <h2>
            Try it on your laptop. Then install it on your cluster.
          </h2>
          <div className="inst">
            <article className="card">
              <h3>
                On your laptop
              </h3>
              <p>
                Docker with about 6 GB of memory.
              </p>
              <figure className="nterm">
                <div className="bar">
                  <span>macOS and Linux</span>
                </div>
                <pre>
                  <span className="p">{"$"}</span>{" brew install craftsman-apps/tap/ambit\n"}<span className="p">{"$"}</span>{" ambit local up"}
                </pre>
              </figure>
              <Link to="/docs/quick-start">Quick start</Link>
            </article>
            <article className="card">
              <h3>
                On your cluster
              </h3>
              <p>
                Kubernetes 1.30 or later, DNS names, a TLS certificate and your identity provider.
              </p>
              <figure className="nterm">
                <div className="bar">
                  <span>any Kubernetes</span>
                </div>
                <pre>
                  <span className="p">{"$"}</span>{" ambit init\n"}<span className="p">{"$"}</span>{" ambit install -f values.yaml\n"}<span className="p">{"$"}</span>{" ambit check"}
                </pre>
              </figure>
              <Link to="/docs/install">Install on your cluster</Link>
            </article>
          </div>
          <p className="status">
            Ambit is <Term id="alpha">alpha</Term>: the API can change between releases. <Link to="/security">Security and status</Link>
          </p>
        </div>
      </section>
    </>
  );
}
