// The homepage sections. Text and layout follow the approved homepage mockup (round 5): the headline, the diagram of
// what Ambit does with a call, the stack diagram, the by-hand comparison, Ambit Proven with its mark strip and the four
// qualities, the problems, the comparison tables, install, FAQ and the final call. The older detail sections (New in
// 0.8.0, Agents to Security) stay below the FAQ as approved.
// The version and its date come from CHANGELOG.md (docusaurus.config.ts customFields); the stack versions come from
// the charts of the build. Nothing here names a release version by hand.
// Update at each release: the experimental features named in the Security section. The FAQ answers are in src/data/faq.ts.
import type {CSSProperties, ReactNode} from 'react';
import Link from '@docusaurus/Link';
import {HOME_IDS, ITEMS} from '../../data/faq';
import provenData from '../../data/ambit-proven.json';
import {reportPath} from '../../data/ambit-proven';
import type {ProvenData} from '../../data/ambit-proven';
import ProvenMarks from './ProvenMarks';
import Answer from '../Answer';

// site/src/data/ambit-proven.json shape (AP10 generates it from the release report later):
// { version: string, checkedAt: string, marks: [{ id: string, label: string, value: string, detail: string, href: string }] }
// A mark with an empty value is not rendered; the strip has at most 8 marks.
const PROVEN = provenData as ProvenData;

export type StackVersions = {
  agentgateway: string;
  toolhive: string;
  dex: string;
  hydra: string;
  ratelimit: string;
  valkey: string;
  otel: string;
  clickhouse: string;
  gatewayApi: string;
};

// A console picture: the whole window, taken in the light and in the dark mode (web/home-screenshots.mjs writes docs/assets/home).
// The CSS shows the one of the page's mode. The pictures are of sample data.
function Shot({name, w, h, alt, dir = 'home'}: {name: string; w: number; h: number; alt: string; dir?: string}): ReactNode {
  return (
    <div className="shot" style={{'--w': String(w), '--h': String(h)} as CSSProperties}>
      <img className="lt" src={`/${dir}/${name}${dir === 'home' ? '-light' : ''}.png`} width={w} height={h} alt={alt} loading="lazy" />
      <img className="dk" src={`/${dir}/${name}-dark.png`} width={w} height={h} alt={alt} loading="lazy" />
    </div>
  );
}

const vr = (v: string): string => `v${v}`;

const growthSteps = [
  {tag: '0.5.0', n: 27}, {tag: '0.6.0', n: 32}, {tag: '0.7.0', n: 37},
  {tag: '0.7.1', n: 37}, {tag: '0.8.0', n: 38}, {tag: '0.8.2', n: 40}, {tag: '0.9.0', n: 46},
];
const growthTests = [
  {tag: '0.5.0', n: 186}, {tag: '0.6.0', n: 210}, {tag: '0.7.0', n: 264},
  {tag: '0.7.1', n: 266}, {tag: '0.8.0', n: 318}, {tag: '0.8.2', n: 339}, {tag: '0.9.0', n: 374},
];
const growthAdvisories = [
  {tag: '0.5.0', n: 0}, {tag: '0.6.0', n: 0}, {tag: '0.7.0', n: 7},
  {tag: '0.7.1', n: 4}, {tag: '0.8.0', n: 4}, {tag: '0.8.2', n: 6}, {tag: '0.8.3', n: 1},
];

export default function HomeSections({version, released, stack}: {version: string; released: string; stack: StackVersions}): ReactNode {
  return (
    <>
      <span className="sr" role="status" aria-live="polite" data-copy-status></span>
      <div className="nw">
      <section className="ah-hero" id="top">
        <div className="wrap">
          <Link className="rel" to="/releases"><i className="lamp"></i><span>{`Ambit ${version}, released ${released}. `}<u>Release notes</u></span></Link>
          <div className="hero-grid">
            <div>
              <div className="hl">
                <h1>The AI gateway stack for enterprises. Assembled, tested and security-reviewed.</h1>
                <p className="oss">Open source. No paid edition.</p>
                <p className="sub">Give each agent an owner, allowed tools, an audit trail, and a kill switch.</p>
              </div>
              <p className="def">Ambit installs and joins the open-source parts an AI gateway needs, in your own Kubernetes cluster: <b>agentgateway</b> for model and MCP traffic, <b>ToolHive</b> for MCP servers, <b>Dex</b> for company sign-in, <b>Valkey</b> for budgets and <b>ClickHouse</b> for audit. You can read and change every part.</p>
              <p className="aud">For platform teams on Kubernetes that need the whole stack: models, MCP tools, company sign-in, budgets, audit and agent control.</p>
              <div className="ctas">
                <a className="btn go" href="#install">Start on your laptop</a>
                <a className="btn" href="#install">Install on your cluster</a>
              </div>
              <p className="fine">Apache-2.0, every feature. No paid edition. Alpha: the API can change between releases.</p>
            </div>
            <div>
              <figure className="nterm" aria-label="Terminal output of ambit local up, as documented in the Quick start">
                <div className="bar"><span className="dots"><i></i><i></i><i></i></span><span>one command, a local test install</span><button className="copy r" type="button" data-copy="ambit local up" aria-label="Copy ambit local up">Copy</button></div>
<pre><span className="p">$</span>{" ambit local up\n"}<span className="g">✓</span>{" Preflight "}<span className="m">{"(0.4s)"}</span>{"\n"}<span className="g">✓</span>{" Cluster ambit (created) "}<span className="m">{"(41.2s)"}</span>{"\n"}<span className="g">✓</span>{" CRDs (Gateway API, agentgateway, ToolHive) "}<span className="m">{"(6.8s)"}</span>{"\n"}<span className="g">✓</span>{" Charts ambit-crds and ambit "}<span className="m">{"(3m12s)"}</span>{"\n"}<span className="g">✓</span>{" Model local-test (test model) "}<span className="m">{"(4.1s)"}</span>{"\n"}<span className="g">✓</span>{" Rule everyone-local "}<span className="m">{"(100ms)"}</span>{"\n"}<span className="g">✓</span>{" Test call "}<span className="m">{"(6.3s)"}</span>{"\n  local/echo answered: You said: Say hello in five words.\n\n"}<span className="b">{"Ambit is running."}</span>{"\n  Console:  http://console.localtest.me:8080\n  Sign in:  admin@ambit.local\n  Remove:   ambit local down"}</pre>
              </figure>
              <p className="term-note">Output from the <Link to="/docs/quick-start">Quick start</Link>. Needs Docker with about 6 GB of memory; takes 3 to 20 minutes, because it pulls about 1 GB of images. For testing only.</p>
            </div>
          </div>

          <div className="flow-h"><h2 id="flow-title">What Ambit does with every call</h2><span>who calls → five controls → where the call goes</span></div>
          <figure className="flow-fig" aria-labelledby="flow-title">
            <p className="sr">Diagram, read from left to right (top to bottom on a phone). Who calls: people, coding agents, and bots on hosted platforms. Every call goes to Ambit, which runs in your Kubernetes cluster. The five controls: owner (identity for model and MCP calls), allowed tools (in enforcing mode, models and MCP tools that a rule allows; in audit-only mode calls are allowed and recorded as would-be refused, but sign-in, offboarding, budgets and tool approval are still enforced), masked results (MCP tool results only, when the guard is on), audit trail (requests that reach a gateway, refusals too, when audit is on; delivery is best effort), and kill switch (agent keys; experimental). Then the call goes to model providers or to your company's MCP servers and tools. Model calls and MCP calls take different paths. A refused call ends at the control that refused it.</p>
            <div className="flow">
              <div className="end">
                <p className="end-h">Who calls</p>
                <div className="grp"><span className="ic" aria-hidden="true"><svg><use href="#fi-person" /></svg></span><b>People</b><span>Sign in with the company account, or use a personal key.</span></div>
                <div className="grp"><span className="ic" aria-hidden="true"><svg><use href="#fi-term" /></svg></span><b>Coding agents</b><span>Claude Code, Cursor, Codex and others, with a personal key.</span></div>
                <div className="grp"><span className="ic" aria-hidden="true"><svg><use href="#fi-cloud" /></svg></span><b>Bots on hosted platforms</b><span>Through the optional public front door, to MCP tools only.</span><span className="ptag exp">experimental</span></div>
              </div>
              <div className="conn" aria-hidden="true"></div>
              <div className="cl">
                <span className="cl-h">Your Kubernetes cluster</span>
                <div className="core">
                  <div className="core-h"><svg viewBox="0 0 32 32" aria-hidden="true"><use href="#mark" /></svg>Ambit<small>the five controls, and where they apply</small></div>
                  <ol className="gates">
                    <li><span className="k">1 identify</span><i className="lb" aria-hidden="true"></i><b>Owner</b><span className="d">Each key names a person, or an agent and its owner. Model and MCP calls.</span></li>
                    <li><span className="k">2 allow</span><i className="lb" aria-hidden="true"></i><b>Allowed tools</b><span className="d">In enforcing mode, only models and tools a rule allows; the rest is refused. Audit-only mode still needs sign-in and still enforces offboarding, budgets and tool approval.</span></li>
                    <li><span className="k">3 guard</span><i className="lb" aria-hidden="true"></i><b>Masked results</b><span className="d">MCP tool results only. Personal data in them is masked.</span><span className="ptag off">when you turn it on</span></li>
                    <li><span className="k">4 audit</span><i className="lb" aria-hidden="true"></i><b>Audit trail</b><span className="d">Requests that reach a gateway, refusals too, when audit is on. Best effort.</span><span className="ptag off">on by default</span></li>
                    <li className="stop"><span className="k">5 stop</span><i className="lb" aria-hidden="true"></i><b>Kill switch</b><span className="d">Agent keys: stop an agent. Shown as done when every gateway confirmed it.</span><span className="ptag exp">experimental</span></li>
                  </ol>
                  <p className="rf"><i aria-hidden="true"></i><span>A refused call ends at the control that refused it. With audit on, it is recorded too; delivery is best effort.</span></p>
                </div>
              </div>
              <div className="conn" aria-hidden="true"></div>
              <div className="end">
                <p className="end-h">Where the call goes</p>
                <div className="grp"><span className="ic" aria-hidden="true"><svg><use href="#fi-model" /></svg></span><b>Model providers</b><span>OpenAI, Anthropic, Gemini, Bedrock, self-hosted and more. Provider keys stay inside Ambit.</span></div>
                <div className="grp"><span className="ic" aria-hidden="true"><svg><use href="#fi-tool" /></svg></span><b>Your MCP servers and tools</b><span>Each company tool is an MCP server: a remote one, or one that runs in your cluster.</span></div>
              </div>
            </div>
            <figcaption className="flow-cap">The controls run on the model and MCP paths; the guard acts on MCP tool results when you turn it on. Audit-only mode allows calls while recording what the rules would refuse; it still needs sign-in and still enforces offboarding, budgets and tool approval. Audit delivery is best effort. What is inside Ambit, part by part, is in <a href="#stack">the stack</a> below.</figcaption>
          </figure>
        </div>
      </section>

      {/* (a) WHAT ONE INSTALL GIVES YOU */}
      <section className="s" id="stack">
        <div className="wrap">
          <p className="mk">What one install gives you</p>
          <h2>Assembled for you, never hidden from you.</h2>
          <p className="lede">Each layer is a well-known open-source project, at the version the release pins. The blue column is Ambit's own work: the joins between the layers, tested together as one piece.</p>

          <div className="stack" role="table" aria-label="The Ambit stack, layer by layer">
            <div className="srow shead" role="row">
              <div className="hd" role="columnheader">Layer</div>
              <div className="hd" role="columnheader">Open-source part, version pinned in the charts of this build, licence</div>
              <div className="hd am" role="columnheader">What Ambit adds</div>
            </div>

            <div className="srow" role="row">
              <div className="ly row-me" role="rowheader">Agent control<small>owners, scopes, stops</small></div>
              <div className="pt me" role="cell"><div className="part"><span className="nm"><a href="https://github.com/craftsman-apps/ambit">Ambit</a><span className="lic">Apache-2.0</span></span><span className="role">Console, controller, guard, router, sign-in pages, capture receiver, and the <code>ambit</code> command</span></div></div>
              <div className="ad" role="cell">Each agent gets a <b>named owner</b>, its own key and a <b>scope</b> of tools. A new agent reaches no model and no tool until a rule allows it. <b>Stop</b> is shown as done only after every gateway confirmed it.<span className="ptag exp">experimental</span></div>
            </div>
            <div className="jn" aria-hidden="true"><span>agent → owner, key, scope</span></div>

            <div className="srow" role="row">
              <div className="ly" role="rowheader">Traffic<small>models, MCP, agents</small></div>
              <div className="pt" role="cell"><div className="part"><span className="nm"><a href="https://github.com/agentgateway/agentgateway">agentgateway</a><span className="v">{stack.agentgateway}</span><span className="lic">Apache-2.0</span></span><span className="role">The proxy for model, MCP and agent-to-agent calls</span></div></div>
              <div className="ad" role="cell">Access rules from your identity provider's groups, down to single tools. Models and tools are denied until a rule allows them. A guard masks personal data in tool results when you turn it on.</div>
            </div>
            <div className="jn" aria-hidden="true"><span>rules → every gateway pod</span></div>

            <div className="srow" role="row">
              <div className="ly" role="rowheader">MCP servers<small>tools in your cluster</small></div>
              <div className="pt" role="cell"><div className="part"><span className="nm"><a href="https://github.com/stacklok/toolhive">ToolHive operator</a><span className="v">{stack.toolhive}</span><span className="lic">Apache-2.0</span></span><span className="role">Runs each MCP server as its own pod</span></div></div>
              <div className="ad" role="cell">A person asks for a server as an image <b>pinned by digest</b>; a <b>second person</b> approves it; it gets its <b>own network policy</b>. With the guard on, a changed tool is hidden until an admin approves it again.</div>
            </div>
            <div className="jn" aria-hidden="true"><span>new server → approval + own network rule</span></div>

            <div className="srow" role="row">
              <div className="ly" role="rowheader">Sign-in<small>people and platforms</small></div>
              <div className="pt" role="cell">
                <div className="part"><span className="nm"><a href="https://github.com/dexidp/dex">Dex</a><span className="v">{stack.dex}</span><span className="lic">Apache-2.0</span></span><span className="role">Company sign-in: OIDC, SAML, LDAP, GitHub</span></div>
                <div className="part"><span className="nm"><a href="https://github.com/ory/hydra">Ory Hydra</a><span className="v">{stack.hydra}</span><span className="lic">Apache-2.0</span><span className="ptag off">off unless you turn it on</span></span><span className="role">OAuth for hosted AI platforms; needs a PostgreSQL that you run</span></div>
              </div>
              <div className="ad" role="cell">Sign-in becomes <b>personal keys and agent keys</b>. When your identity provider deactivates someone (SCIM), their sessions and keys end, app grants are revoked where the vendor allows it, and their person-mode agents stop; itself-mode agents get a configurable orphan period (seven days by default) to move to a new owner or stop.<span className="ptag exp">OAuth: experimental</span></div>
            </div>
            <div className="jn" aria-hidden="true"><span>sign-in → keys → budgets</span></div>

            <div className="srow" role="row">
              <div className="ly" role="rowheader">Budgets<small>cost and rate limits</small></div>
              <div className="pt" role="cell">
                <div className="part"><span className="nm"><a href="https://github.com/envoyproxy/ratelimit">envoyproxy/ratelimit</a><span className="v">{stack.ratelimit}</span><span className="lic">Apache-2.0</span></span><span className="role">Counts requests for every gateway replica</span></div>
                <div className="part"><span className="nm"><a href="https://github.com/valkey-io/valkey">Valkey</a><span className="v">{stack.valkey}</span><span className="lic">BSD-3-Clause</span></span><span className="role">Keeps the counters</span></div>
              </div>
              <div className="ad" role="cell">Daily budgets per group and per person, in requests or estimated dollars, and requests per minute. Shared by every replica.</div>
            </div>
            <div className="jn" aria-hidden="true"><span>refusal → audit</span></div>

            <div className="srow" role="row">
              <div className="ly" role="rowheader">Audit<small>evidence for auditors</small></div>
              <div className="pt" role="cell">
                <div className="part"><span className="nm"><a href="https://github.com/open-telemetry/opentelemetry-collector-contrib">OpenTelemetry Collector</a><span className="v">{stack.otel}</span><span className="lic">Apache-2.0</span></span><span className="role">Carries the gateway's access records</span></div>
                <div className="part"><span className="nm"><a href="https://github.com/ClickHouse/ClickHouse">ClickHouse</a><span className="v">{stack.clickhouse}</span><span className="lic">Apache-2.0</span></span><span className="role">Stores them; you can use your own instead</span></div>
              </div>
              <div className="ad" role="cell">Every request that reaches a gateway, <b>refusals included</b>, with the person or agent (when the credential is valid) and the owner; delivery is best effort. Evidence ZIP files, Sessions and replay. <b>No prompt or answer is stored</b> unless an admin opens a capture window. A copy can go to your SIEM over OTLP.</div>
            </div>
            <div className="jn" aria-hidden="true"><span>offboarding → every part</span></div>

            <div className="srow" role="row">
              <div className="ly last" role="rowheader">Kubernetes<small>your cluster, 1.30 or later</small></div>
              <div className="pt last" role="cell"><div className="part"><span className="nm"><a href="https://github.com/kubernetes-sigs/gateway-api">Gateway API</a><span className="v">{stack.gatewayApi}</span><span className="lic">Apache-2.0</span></span><span className="role">The routing objects every gateway reads</span></div></div>
              <div className="ad last" role="cell">Network policies and admission policies in the chart. <code>ambit check</code> reads the whole install; <code>ambit upgrade</code> moves every part to the next release in one step and keeps your settings.</div>
            </div>
          </div>

          <div className="joins" aria-label="The joins Ambit makes and tests">
            <span>sign-in → keys</span><span>keys → budgets and allowed tools</span><span>agent → owner and stop</span><span>refusal → audit</span><span>offboarding → every part</span><span>new MCP server → second approver</span><span>one command upgrades all parts</span>
          </div>

          <dl className="dflt">
            <dt>On by default?</dt><dd>With the answers <code>ambit init</code> proposes: MCP, audit, budgets and the tool guard are on. <code>ambit local up</code> turns on MCP and audit. In the bare Helm chart, audit is on by default (<code>evidence.enabled: true</code>); MCP, budgets and the guard stay off until your values turn them on, and <code>ambit check --production</code> fails while audit or budgets are off. OAuth sign-in is off until you turn it on.</dd>
            <dt>Network policies</dt><dd>They act only with a network plugin that enforces them.</dd>
          </dl>
          <p className="src">Versions are read at build time from <a href="https://github.com/craftsman-apps/ambit/blob/main/charts/ambit/Chart.yaml">charts/ambit/Chart.yaml</a>, <a href="https://github.com/craftsman-apps/ambit/blob/main/charts/ambit/values.yaml">values.yaml</a> and <code>deploy/crds</code>.</p>
        </div>
      </section>

      {/* (b) WITHOUT AMBIT / WITH AMBIT */}
      <section className="s alt" id="why-ambit">
        <span id="by-hand" className="anchor" aria-hidden="true"></span>
        <div className="wrap">
          <p className="mk">Build it yourself, or install it</p>
          <h2>The parts are free. The joins are the work.</h2>
          <p className="lede">You can build this stack yourself, and an AI agent can write the first version in an afternoon. These are the jobs that come with it, the first day and every month after.</p>
          <div className="vs">
            <div className="hand">
              <h3>By hand</h3>
              <p className="subcap">Seven jobs. We give no hour count: nobody has measured one.</p>
              <ol>
                <li><span><b>Choose, pin and install eight projects</b> and the Gateway API, each with its own chart, values and version rules.</span></li>
                <li><span><b>Turn company sign-in into keys</b> for each person and each agent, with an end date.</span></li>
                <li><span><b>Join keys to budgets and to allowed models and tools,</b> so a new key reaches nothing until a rule allows it.</span></li>
                <li><span><b>Make every refusal land in the audit log,</b> with who and why.<small>Our own check before 0.7.0 found refusals that no part recorded. 0.7.0 closed those gaps (CHANGELOG, "Refusal logging").</small></span></li>
                <li><span><b>Make offboarding reach every part:</b> sessions, keys, app grants at each vendor, and the person's agents.</span></li>
                <li><span><b>Write the network rules between the parts,</b> so an MCP server cannot reach the budget counters or another server.</span></li>
                <li><span><b>Every month: follow each project's releases,</b> test the joins again, review security, measure load.</span></li>
              </ol>
            </div>
            <div className="one">
              <figure className="nterm" aria-label="Install on your cluster">
                <div className="bar"><span className="dots"><i></i><i></i><i></i></span><span>with Ambit, on your cluster</span></div>
<pre><span className="p">$</span>{" ambit init\n  "}<span className="m">{"# asks questions, writes values.yaml;"}</span>{"\n  "}<span className="m">{"# never asks for a secret value"}</span>{"\n"}<span className="p">$</span>{" ambit install -f values.yaml\n  "}<span className="m">{"# both charts, waits for the pods,"}</span>{"\n  "}<span className="m">{"# runs the production checklist"}</span>{"\n"}<span className="p">$</span>{" ambit check\n  "}<span className="m">{"# one line per check: ✓ ! ✗"}</span>{"\n\n"}<span className="m">{"# next release:"}</span>{"\n"}<span className="p">$</span>{" ambit upgrade"}</pre>
              </figure>
              <p className="term-note">You still bring the cluster, the DNS names, a TLS certificate and your identity provider. <Link to="/docs/install">Install on your cluster</Link></p>
              <div className="fit"><b>When you do not need Ambit.</b> If you need only one API for many models, <b>LiteLLM is simpler</b>: one container and PostgreSQL. If you want a hosted service, Cloudflare and AWS run a gateway for you, but you cannot read or change it. If you do not run Kubernetes, Ambit is not for you yet.</div>
            </div>
          </div>
        </div>
      </section>

      {/* PILLARS */}
      <section className="s" id="proof">
        <div className="wrap">
          <p className="mk">Proof you can check</p>
          <h2>Checked, not just assembled.</h2>
          <p className="lede">Every release is Ambit Proven: it passes Ambit's own checks (end-to-end tests, security reviews, upgrade tests and measurements) and, from 0.9.0, recognised outside checks. Every security fix adds a check that stays.</p>

          <div className="marks" aria-labelledby="marks-h">
            <div className="mh"><span className="pn">Ambit Proven</span><h3 id="marks-h">From 0.9.0, recognised outside checks on every release</h3><span className="ex">measured {PROVEN.checkedAt}</span></div>
            <ProvenMarks data={PROVEN} />
            <p className="mf"><span>Checked {PROVEN.checkedAt}.</span><a href={reportPath(PROVEN.version)}>Ambit Proven report: v{PROVEN.version}</a><span>Next: Gateway API conformance. Later: an independent security audit.</span></p>
          </div>

          <h3 className="pils-h">How the suite is organised: four qualities</h3>
          <div className="pils">
            <article className="qual">
              <h3>Secure</h3>
              <p className="q">Who reviewed it, and what did they find?</p>
              <p className="h">Today</p>
              <ul>
                <li><span><a href="https://github.com/craftsman-apps/ambit/security/advisories">Security advisories published</a> since 2026-12-07, each with the version that fixes it</span></li>
                <li><span>A security review of every change before it is merged; the reports are private, the result is the published advisories</span></li>
                <li><span>Console image signed with cosign; an SBOM for every image platform and CLI archive; build attestations. <a href="https://github.com/craftsman-apps/ambit/releases">Release assets</a>, <Link to="/docs/compliance">how to verify</Link></span></li>
                <li><span>CodeQL on every change to <code>main</code> and every week (Go and TypeScript). <a href="https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/codeql.yml">Workflow</a></span></li>
                <li><span>Network policies and admission policies in the chart</span></li>
              </ul>
              <p className="h">Planned</p>
              <ul className="pl">
                <li><span>A red-team suite each release: prompt injection, tool poisoning, sign-in bypass; each published advisory becomes an attack case</span></li>
                <li><span>Outside checks beyond the marks above: OSPS Baseline Level 1, and attack tests for the OWASP MCP and LLM lists and MITRE ATLAS</span></li>
                <li><span>A public summary of each release's security review</span></li>
                <li><span>Signed Helm charts</span></li>
              </ul>
            </article>
            <article className="qual">
              <h3>Measured</h3>
              <p className="q">How much time does it add, and where does it break?</p>
              <p className="h">Today</p>
              <ul>
                <li><span>About <b>1.3 ms</b> added at the median to a model call; <b>1.5 to 4.0 ms</b> to an MCP tool call through the guard. <Link to="/docs/performance">Method and conditions</Link></span></li>
                <li><span>Measured on a laptop kind cluster, November 2026; <code>test/bench.sh</code> repeats it on yours</span></li>
              </ul>
              <p className="h">Planned</p>
              <ul className="pl">
                <li><span>The same latency numbers for every release, measured on a reference cluster on a GitHub-hosted runner</span></li>
                <li><span>A sizing guide</span></li>
              </ul>
            </article>
            <article className="qual">
              <h3>Reliable</h3>
              <p className="q">Does it survive restarts and upgrades?</p>
              <p className="h">Today</p>
              <ul>
                <li><span>End-to-end tests on a cluster in the merge queue, before every code change reaches <code>main</code>. <a href="https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml">The CI workflow</a></span></li>
                <li><span>In the same workflow: an install of 0.7.1 upgraded with <code>ambit upgrade</code>, then a restart of every component</span></li>
                <li><span>A new version of one part is tried under traffic and rolled back (<code>test/upgrade.sh</code>, run by maintainers)</span></li>
                <li><span>Agent stop measured: first refusal after 0.92 s (median). <Link to="/docs/agents#stopping-an-agent">Measurements</Link></span></li>
                <li><span>Each release measures the breaking point under load, restarts under load with lost audit records counted, and a rollback to the previous release on a GitHub-hosted runner. <Link to="/docs/performance">Method</Link></span></li>
              </ul>
            </article>
            <article className="qual">
              <h3>Current</h3>
              <p className="q">How far behind upstream is it?</p>
              <p className="h">Today</p>
              <ul>
                <li><span>Every part pinned: by chart version or image digest. <a href="https://github.com/craftsman-apps/ambit/blob/main/charts/ambit/values.yaml">Chart values</a></span></li>
                <li><span>A written rule: a High or Critical upstream fix ships within 7 days, a Medium fix within 30 days; each release moves every part to the newest patch. <Link to="/docs/compliance">Rule</Link></span></li>
                <li><span>Each release post states how many days an upstream security fix took to reach Ambit. <Link to="/docs/compliance">Rule</Link></span></li>
              </ul>
              <p className="h">Planned</p>
              <ul className="pl">
                <li><span>A table per release: each part's version and the newest upstream version</span></li>
              </ul>
            </article>
          </div>
          <div className="proven"><span className="ptag plan">from 0.9.0</span><span><b>Proven: one public release report per release</b>, joining the four columns above, made by the release pipeline.</span></div>

          <h3 className="grow-h" id="grow-h">Ambit Proven grows with every release</h3>
          <ul className="grw" aria-labelledby="grow-h">
            <li className="gt">
              <span className="n">End-to-end step scripts</span>
              <b>27 &rarr; 46</b>
              <svg viewBox="0 0 100 28" preserveAspectRatio="none" aria-hidden="true"><polygon className="a1" points="0,24 16.7,18.2 33.3,12.4 50,12.4 66.7,11.3 83.3,8.9 100,2 100,28 0,28" /><polyline className="l1" points="0,24 16.7,18.2 33.3,12.4 50,12.4 66.7,11.3 83.3,8.9 100,2" /></svg>
              <span className="ax" aria-hidden="true"><span>{vr('0.5.0')}</span><span>{vr('0.9.0')}</span></span>
              <ul className="sr">{growthSteps.map((x) => <li key={x.tag}>{`${vr(x.tag)}: ${x.n}`}</li>)}</ul>
            </li>
            <li className="gt">
              <span className="n">Go test files</span>
              <b>186 &rarr; 374</b>
              <svg viewBox="0 0 100 28" preserveAspectRatio="none" aria-hidden="true"><polygon className="a2" points="0,24 16.7,21.2 33.3,14.9 50,14.6 66.7,8.6 83.3,6.1 100,2 100,28 0,28" /><polyline className="l2" points="0,24 16.7,21.2 33.3,14.9 50,14.6 66.7,8.6 83.3,6.1 100,2" /></svg>
              <span className="ax" aria-hidden="true"><span>{vr('0.5.0')}</span><span>{vr('0.9.0')}</span></span>
              <ul className="sr">{growthTests.map((x) => <li key={x.tag}>{`${vr(x.tag)}: ${x.n}`}</li>)}</ul>
            </li>
            <li className="gt">
              <span className="n">Security advisories fixed</span>
              <b>22 <small>since {vr('0.7.0')}</small></b>
              <span className="bars" aria-hidden="true"><span className="k3 z" title={`${vr('0.5.0')}: 0`}></span><span className="k3 z" title={`${vr('0.6.0')}: 0`}></span><span className="k3" style={{height: '100%'}} title={`${vr('0.7.0')}: 7`}></span><span className="k3" style={{height: '57.1%'}} title={`${vr('0.7.1')}: 4`}></span><span className="k3" style={{height: '57.1%'}} title={`${vr('0.8.0')}: 4`}></span><span className="k3" style={{height: '85.7%'}} title={`${vr('0.8.2')}: 6`}></span><span className="k3" style={{height: '14.3%'}} title={`${vr('0.8.3')}: 1`}></span></span>
              <span className="ax" aria-hidden="true"><span>{vr('0.5.0')}: 0</span><span>{vr('0.8.3')}: 1</span></span>
              <ul className="sr">{growthAdvisories.map((x) => <li key={x.tag}>{`${vr(x.tag)}: ${x.n}`}</li>)}</ul>
            </li>
          </ul>
          <p className="grow-cap">Counted with git on each release tag through {vr('0.9.0')} (advisories through {vr('0.8.3')}); counts show how much we check, not how well.</p>
          <details className="how"><summary>How we counted</summary><p>Counted with git on each release tag through {vr('0.9.0')} on 2026-12-20: <code>git ls-tree -r --name-only &lt;tag&gt;</code>, files matching <code>test/step*.sh</code> (the scripts the CI <code>e2e</code> job runs, listed in <code>.github/scripts/e2e-parts.sh</code>) and <code>*_test.go</code>. Advisories: <code>gh api repos/craftsman-apps/ambit/security-advisories</code>, published ones by the version that fixes them (22 through {vr('0.8.3')}, none yet for {vr('0.9.0')}; one more is closed, not published). Each line is drawn between its own lowest and highest value; the advisory bars are scaled to 7.</p></details>
        </div>
      </section>

      {/* (c) THE PROBLEMS */}
      <section className="s alt" id="problems">
        <div className="wrap">
          <p className="mk">The problems</p>
          <h2>Each one needs several layers to work together.</h2>
          <p className="lede">A single gateway answers part of each question. The answer comes from the joins.</p>
          <div className="probs">
            <article className="prob">
              <p className="who">The security lead</p>
              <h3>"Who owns this bot, and what can it touch?"</h3>
              <p className="lys"><span>sign-in</span><span>keys</span><span>MCP servers</span><span>audit</span></p>
              <p className="st bad"><em>today</em>The bot uses one shared service account. Nobody can say for whom it acts or which tools it may use.</p>
              <p className="st good"><em>with Ambit</em>The bot is an agent with a named owner, its own key and a scope. A new agent has an empty scope: no tool.</p>
              <p className="pf"><span className="ptag exp">experimental</span> <Link to="/docs/agents">Agents</Link></p>
            </article>
            <article className="prob">
              <p className="who">Security operations, during an incident</p>
              <h3>"Stop that agent now, and show me that it stopped."</h3>
              <p className="lys"><span>keys</span><span>every gateway pod</span><span>audit</span></p>
              <p className="st bad"><em>today</em>Someone finds and rotates every key. Nobody knows when the last call got through.</p>
              <p className="st good"><em>with Ambit</em>Stopped is shown only after every gateway confirmed. First refusal 0.92 s, confirmed 8.3 s (median, test cluster). The evidence file counts calls after the request.</p>
              <p className="pf"><span className="ptag exp">experimental</span> Count comes from the audit trail (on by default). <Link to="/docs/agents#stopping-an-agent">Stopping an agent</Link></p>
            </article>
            <article className="prob">
              <p className="who">IT and the auditor, at every departure</p>
              <h3>"A person left. Do their keys and agents still work?"</h3>
              <p className="lys"><span>identity provider</span><span>sessions</span><span>keys</span><span>app grants</span><span>agents</span><span>audit</span></p>
              <p className="st bad"><em>today</em>The account is disabled; API keys, app grants and the person's agents keep working.</p>
              <p className="st good"><em>with Ambit</em>One SCIM deactivation ends sessions and keys, stops their person-mode agents, gives itself-mode agents a configurable orphan period (7 days by default) to move or stop, and revokes app grants where the vendor allows it. The export counts recorded calls attributed to the person from five seconds after offboarding: "It should be 0."</p>
              <p className="pf">Count comes from the audit trail (on by default). <Link to="/docs/offboarding">Offboarding</Link></p>
            </article>
            <article className="prob">
              <p className="who">The platform team that owns the cluster</p>
              <h3>"A developer added an MCP server from the internet."</h3>
              <p className="lys"><span>MCP servers</span><span>network</span><span>approval</span><span>tool list</span></p>
              <p className="st bad"><em>today</em>Unknown code runs with company tokens, and a tool can change its description later without anyone noticing.</p>
              <p className="st good"><em>with Ambit</em>Image pinned by digest, a second person approves, its own pod and network policy. With the guard on, a changed tool is hidden until approved again.</p>
              <p className="pf"><Link to="/docs/guides/request-an-app">Ask for an MCP app and approve it</Link></p>
            </article>
            <article className="prob">
              <p className="who">The auditor, then the privacy officer</p>
              <h3>"What did the agent do? And do you store our prompts?"</h3>
              <p className="lys"><span>audit</span><span>sessions</span><span>capture</span><span>your SIEM</span></p>
              <p className="st bad"><em>today</em>Either nothing is recorded, or a tracing tool stores every prompt and answer for everyone.</p>
              <p className="st good"><em>with Ambit</em>Every request that reaches a gateway is recorded, refusals included, when audit is on; delivery is best effort. No content unless an admin opens a capture window for one scope and one time: masked, encrypted, deleted after 7 days by default, every view recorded.</p>
              <p className="pf"><Link to="/docs/audit">Audit</Link> · <Link to="/docs/guides/content-capture">Content capture</Link></p>
            </article>
          </div>
        </div>
      </section>

      {/* (d) COMPARISON */}
      <section className="s" id="fit">
        <div className="wrap">
          <p className="mk">Where Ambit fits</p>
          <h2>A part, a stack, or a cloud service.</h2>
          <p className="lede">Many good projects solve one layer. Two projects ship the stack. The cloud vendors run a gateway for you. The difference is where it runs and whether you can read and change it.</p>

          <div className="tbox" tabIndex={0} role="region" aria-label="Comparison of the parts, stacks and cloud gateways">
            <table>
              <thead>
                <tr className="grp"><th></th><th colSpan={3}>A part: you join the rest</th><th colSpan={2} className="am gsep">A stack: installed and joined</th><th colSpan={2} className="gsep">A cloud gateway: run for you</th></tr>
                <tr><th scope="col"><span className="sr">Question</span></th><th scope="col">LiteLLM</th><th scope="col">agentgateway</th><th scope="col">ToolHive</th><th scope="col" className="am gsep">Ambit</th><th scope="col">Obot</th><th scope="col" className="gsep">AWS Bedrock AgentCore Gateway</th><th scope="col">Cloudflare AI Gateway</th></tr>
              </thead>
              <tbody>
                <tr><th scope="row">Where it runs</th>
                  <td>Your servers: one container and PostgreSQL; Helm for Kubernetes</td>
                  <td>Your servers: one binary, Docker or Kubernetes</td>
                  <td>Your laptop, or Kubernetes (operator)</td>
                  <td className="am gsep">Your Kubernetes cluster, in your cloud account</td>
                  <td>Hosted by Obot (Obot Cloud), or your Kubernetes or Docker</td>
                  <td className="gsep">AWS, as a managed service</td>
                  <td>Cloudflare's network</td></tr>
                <tr><th scope="row">Can you read and change it?</th>
                  <td><span className="v yes">Yes</span>Open code</td>
                  <td><span className="v yes">Yes</span>Open code</td>
                  <td><span className="v yes">Yes</span>Open code</td>
                  <td className="am gsep"><span className="v yes">Yes, every part</span>Ambit and each project in it</td>
                  <td><span className="v yes">Yes</span>Open code</td>
                  <td className="gsep"><span className="v no">No</span>You configure it; AWS runs it</td>
                  <td><span className="v no">No</span>You configure it; Cloudflare runs it</td></tr>
                <tr><th scope="row">What it covers</th>
                  <td>One API to many models (140+ providers), spend per key and team; also MCP and agents</td>
                  <td>Model, MCP and agent-to-agent traffic, with its own UI. No user directory or SCIM</td>
                  <td>Runs and manages MCP servers; a registry and a virtual MCP gateway</td>
                  <td className="am gsep">Traffic, MCP servers, company sign-in, budgets, audit and agent control. Fewer model providers: 19 named plus any OpenAI-compatible server</td>
                  <td>MCP gateway, LLM gateway with budgets, hosted MCP servers, a catalog of 200+ servers, SCIM (Okta, Entra, OneLogin) and audit logs</td>
                  <td className="gsep">Fully managed AI gateway: MCP tools (MCP servers, Lambda, OpenAPI and Smithy targets), other agents and model routing; sign-in in and out</td>
                  <td>Model traffic: caching, rate limits, retries, logs, guardrails, data-loss prevention and identity-based policies (spend limits are deprecated)</td></tr>
                <tr><th scope="row">Licence</th>
                  <td>MIT core. SSO above 5 users, SCIM and admin-change audit logs need the Enterprise licence</td>
                  <td>Apache-2.0. Solo.io offers enterprise distributions and commercial support</td>
                  <td>Apache-2.0. Stacklok's Enterprise Platform includes a hardened distribution and enterprise support</td>
                  <td className="am gsep"><span className="v yes">Apache-2.0, every feature</span>No paid edition, and no paid support. Alpha</td>
                  <td>MIT; every edition runs the same code. Community is free for up to 100 users; Cloud and Enterprise are paid</td>
                  <td className="gsep">Commercial, paid per use</td>
                  <td>Commercial service</td></tr>
              </tbody>
            </table>
          </div>
          <p className="tfoot">Read on 2026-12-17 from each project's own pages: <a href="https://www.litellm.ai/">LiteLLM</a>, <a href="https://docs.litellm.ai/docs/enterprise">LiteLLM Enterprise</a>, <a href="https://agentgateway.dev/">agentgateway</a>, <a href="https://toolhive.dev/">ToolHive</a>, <a href="https://obot.ai/">Obot</a> and <a href="https://obot.ai/pricing/">Obot pricing</a>, <a href="https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html">AgentCore Gateway</a>, <a href="https://developers.cloudflare.com/ai-gateway/">Cloudflare AI Gateway</a> and <a href="https://developers.cloudflare.com/ai-gateway/features/policies/">Cloudflare policies</a>. AWS's own reference design for a multi-model gateway installs LiteLLM on ECS or EKS (<a href="https://aws.amazon.com/solutions/guidance/multi-provider-generative-ai-gateway-on-aws">AWS Solutions Library</a>). Okta and Microsoft Entra are not here: they are identity providers, and Ambit uses yours through Dex. If you see a mistake, open an issue.</p>

          <h3 className="tt">Why this stack: the agent controls</h3>
          <p className="tt-sub">Other stacks join parts too. These rows are what we did not find elsewhere, and the rows where others are stronger.</p>
          <div className="tbox" tabIndex={0} role="region" aria-label="Comparison of agent controls in Ambit, LiteLLM, agentgateway and Obot">
            <table>
              <thead><tr><th scope="col"><span className="sr">What is compared</span></th><th scope="col" className="am">{`Ambit ${version}, alpha`}</th><th scope="col">LiteLLM, open source and Enterprise</th><th scope="col">agentgateway alone</th><th scope="col">Obot</th></tr></thead>
              <tbody>
                <tr><th scope="row">Stop one agent, with proof</th>
                  <td className="am"><span className="v yes">Yes, experimental</span>Confirmed on every gateway; calls after the request counted (audit on by default)</td>
                  <td><span className="v part">Partly, paid</span>Webhook to the agent's own runtime; the agent stays enabled. With Agent Identity (Enterprise feature), a disabled managed agent (Okta or Entra identity configured in LiteLLM) is refused on its next call; the kill-switch fire is written to the Enterprise audit log. No proof file found</td>
                  <td><span className="v part">By hand</span>Revoke the agent's JWT, or scale the gateway to zero (blog). No owner, no confirmation</td>
                  <td><span className="v no">Not found</span>In the pages read</td></tr>
                <tr><th scope="row">Offboarding with proof</th>
                  <td className="am"><span className="v yes">Yes</span>Export counts calls accepted afterwards (audit on by default)</td>
                  <td><span className="v part">Partly, paid</span>SCIM blocks the person's keys (Enterprise). No export found</td>
                  <td><span className="v no">No</span>No user directory</td>
                  <td><span className="v part">Partly</span>SCIM (Okta, Entra and OneLogin) deactivates a user and revokes their sessions, API keys and tokens. No proof export found</td></tr>
                <tr><th scope="row">Sign-in, SCIM, audit log</th>
                  <td className="am"><span className="v yes">Included</span>All Apache-2.0</td>
                  <td><span className="v part">Paid</span>SSO free up to 5 users</td>
                  <td><span className="v no">Not included</span>JWT, OIDC and API keys; logs over OTLP</td>
                  <td><span className="v yes">Included</span>MIT; enterprise sign-in providers need free Community registration or a paid edition</td></tr>
                <tr><th scope="row">New agent or key reaches nothing</th>
                  <td className="am"><span className="v yes">Yes</span>Models and tools denied until a rule allows them</td>
                  <td><span className="v no">No</span>Leave a virtual key's models empty to add no key-level limit; team and managed-agent allow lists still apply</td>
                  <td><span className="v no">No</span>"By default, all tool access is allowed"</td>
                  <td><span className="v part">Not verified</span></td></tr>
                <tr><th scope="row">MCP server approval and tool pinning</th>
                  <td className="am"><span className="v yes">Yes</span>Digest pin, second approver, own network policy, changed tools hidden</td>
                  <td><span className="v part">Partly</span>stdio servers as processes, off by default</td>
                  <td><span className="v part">Partly</span>On Kubernetes you deploy servers yourself</td>
                  <td><span className="v part">Partly</span>Pins components to catalog snapshots in Obot-managed vMCPs (Git-managed ones refresh on sync); catalog of 200+ servers</td></tr>
                <tr><th scope="row">Model providers</th>
                  <td className="am"><span className="v part">Weaker</span>19 named plus OpenAI-compatible</td>
                  <td><span className="v yes">Stronger</span>140+ providers</td>
                  <td><span className="v yes">Strong</span>Many; Ambit uses it</td>
                  <td><span className="v part">Newer</span>Unified LLM gateway added in 0.28</td></tr>
                <tr><th scope="row">Maturity and support</th>
                  <td className="am"><span className="v part">Weaker</span>Alpha since 2026; no paid support; no SOC 2 report</td>
                  <td><span className="v yes">Stronger</span>Since 2023; Enterprise support; SOC 2 Type II (vendor's claim)</td>
                  <td><span className="v yes">Stronger</span>Agentic AI Foundation (Linux Foundation); Solo.io support</td>
                  <td><span className="v yes">Stronger</span>Paid support and a hosted option</td></tr>
              </tbody>
            </table>
          </div>
          <p className="tfoot">Compared on 2026-12-17, from public docs. Sources per row: <a href="https://docs.litellm.ai/docs/a2a_kill_switch">LiteLLM kill switch</a>, <a href="https://docs.litellm.ai/docs/proxy/agent_identity/best_practices">LiteLLM Agent Identity</a>, <a href="https://agentgateway.dev/blog/2026-02-21-kill-switch/">agentgateway kill-switch blog</a>, <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/">agentgateway tool access</a>, <a href="https://obot.ai/pricing/">Obot pricing</a>. "Not found" means the pages we read do not show it, not that it cannot be built. Detailed pages: <Link to="/docs/compare/litellm">Ambit vs LiteLLM</Link>, Ambit vs Obot (new), <Link to="/docs/compare/agentgateway">Ambit and agentgateway</Link>, <Link to="/docs/compare/toolhive">Ambit and ToolHive</Link>.</p>
        </div>
      </section>

      {/* (e) INSTALL */}
      <section className="s alt" id="quick-start">
        <span id="install" className="anchor" aria-hidden="true"></span>
        <div className="wrap">
          <p className="mk">Install</p>
          <h2>Try a local test install on a laptop. Then put it on your cluster.</h2>
          <div className="inst">
            <article className="ic">
              <h3>On your laptop <span className="ptag today">today</span></h3>
              <p>Docker with about 6 GB of memory. 3 to 20 minutes. For testing only.</p>
              <figure className="nterm"><div className="bar"><span>macOS and Linux</span><button className="copy r" type="button" data-copy={'brew install craftsman-apps/tap/ambit\nambit local up'} aria-label="Copy the commands">Copy</button></div>
<pre><span className="p">$</span>{" brew install craftsman-apps/tap/ambit\n"}<span className="p">$</span>{" ambit local up"}</pre></figure>
              <p>Windows: <code>irm https://ambitproject.dev/install.ps1 | iex</code>. <Link to="/docs/quick-start">Quick start</Link></p>
            </article>
            <article className="ic">
              <h3>On your cluster <span className="ptag today">today</span></h3>
              <p>Kubernetes 1.30 or later, DNS names, a TLS certificate and your identity provider.</p>
              <figure className="nterm"><div className="bar"><span>any Kubernetes</span><button className="copy r" type="button" data-copy={'ambit init\nambit install -f values.yaml\nambit check'} aria-label="Copy the commands">Copy</button></div>
<pre><span className="p">$</span>{" ambit init\n"}<span className="p">$</span>{" ambit install -f values.yaml\n"}<span className="p">$</span>{" ambit check"}</pre></figure>
              <p>Helm only also works: two charts. <Link to="/docs/install">Install on your cluster</Link></p>
            </article>
            <article className="ic planned">
              <h3>With an AI coding agent <span className="ptag plan">planned page</span></h3>
              <p>Ask your agent: "Install Ambit on our EKS cluster and show me <code>ambit check</code>." It runs the same three commands. A page with the exact steps for agents, linked from <code>llms.txt</code>, is planned.</p>
              <p>The commands exist today; the agent page does not.</p>
            </article>
          </div>
        </div>
      </section>

      {/* (f) FAQ */}
      <section className="s nfaq" id="faq">
        <div className="wrap">
          <p className="mk">Questions</p>
          <h2>Questions people ask</h2>
          <div className="faq">
            {HOME_IDS.map((id) => {
              const item = ITEMS.find((i) => i.id === id)!;
              return <details key={id}><summary>{item.q}<span className="new">new</span></summary><div className="a">{item.a.map((p, n) => <p key={n}><Answer text={p} /></p>)}</div></details>;
            })}
          </div>
        </div>
      </section>
      </div>

      {/* Update at each release: the content of this section is the news of one version (the 0.8.0 release notes). */}
      <section className="pil" id="new">
        <div className="wrap pil-grid">
          <div>
            <p className="mk">New in 0.8.0</p>
            <h2>Sessions and replay. Content capture, only when an admin turns it on.</h2>
            <p className="lede">Ambit now shows what each person or agent did in a session. It still stores no prompt, answer or tool content unless an admin turns on capture (off by default).</p>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>A Sessions page, for admins.</b> The calls of one person or agent are grouped into sessions. A replay shows each step in time order, with the refused and the failed steps marked.</span></li>
              <li><i className="lamp"></i><span><b>Opt-in content capture.</b> Off by default. An admin starts a capture window for one scope (a person, group, agent, MCP server or model) and a set time. The text of those calls is masked, encrypted and deleted after 7 days by default. Only admins read it, after a fresh sign-in, and every view is recorded in Audit.</span></li>
              <li><i className="lamp"></i><span><b>Notifications and an OTLP copy of the audit records.</b> Send events to a webhook, and copy the audit records to your own OpenTelemetry collector.</span></li>
              <li><i className="lamp"></i><span><b>Safer MCP servers.</b> Plain MCP session IDs are no longer written to the gateway pod log. Each MCP server that runs from an image gets its own network policy.</span></li>
              <li><i className="lamp"></i><span><b>Read the upgrade notes first.</b> Some servers must be renamed, and the first start of the new console can delete audit rows that are older than your retention.</span></li>
            </ul>
            <Link to="/releases" className="more">Release notes</Link>
          </div>
          <div>
            <div className="scr-tabs" role="tablist" aria-label="New console screens" data-tabs="n">
              <button role="tab" aria-selected="true" aria-controls="n-a" id="n-ta">Sessions</button>
              <button role="tab" aria-selected="false" aria-controls="n-b" id="n-tb" tabIndex={-1}>Replay</button>
              <button role="tab" aria-selected="false" aria-controls="n-c" id="n-tc" tabIndex={-1}>Capture</button>
            </div>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-a" aria-labelledby="n-ta">
              <div className="win-bar"><span className="url">console / Evidence / Sessions</span><span className="tag">Sample data</span></div>
              <Shot name="sessions-cards" dir="console" w={967} h={685} alt="Ambit console, Sessions: a list of sessions as cards, each with the person or agent, the time, the number of steps, the outcome and the tokens." />
              <figcaption className="cap"><b>Sessions.</b> The calls of one person or agent, grouped, with the outcome of each session.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-b" aria-labelledby="n-tb" hidden>
              <div className="win-bar"><span className="url">console / Evidence / Sessions / one session</span><span className="tag">Sample data</span></div>
              <Shot name="session-replay" dir="console" w={1280} h={1500} alt="Ambit console, the replay of one session: the header with the time, steps, outcome and tokens, the strip of steps and the timeline with a refused and a failed step." />
              <figcaption className="cap"><b>Replay.</b> Each step in time order. A refused step and a failed step are marked.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-c" aria-labelledby="n-tc" hidden>
              <div className="win-bar"><span className="url">console / Settings / Content capture</span><span className="tag">Sample data</span></div>
              <Shot name="capture" dir="console" w={1280} h={1900} alt="Ambit console, Settings, Content capture: the status line, the list of capture windows, and the form to start a window with the expected reach and what is stored." />
              <figcaption className="cap"><b>Content capture.</b> Off by default. A window has one scope and one end time, and the form says what is stored before you start it.</figcaption>
            </figure>
          </div>
        </div>
      </section>

      <section className="pil" id="agents">
        <div className="wrap pil-grid">
          <div>
            <p className="mk">01 Agents</p>
            <h2>Know every agent. Its owner, its key, its scope.</h2>
            <p className="lede">An agent is a program or a hosted assistant that calls MCP tools with a key of its own. Ambit records who owns it and what it may touch.</p>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>A named owner.</b> Anyone can create an agent for themselves; admins create agents that act as themselves.</span></li>
              <li><i className="lamp"></i><span><b>Its own key,</b> shown once, with an end date, and limited to source address ranges if you want.</span></li>
              <li><i className="lamp"></i><span><b>A scope:</b> the MCP servers and tools it may use. A new agent has an empty scope, which means no tool.</span></li>
              <li><i className="lamp"></i><span><b>The owner's consent</b> for each app sign-in the agent may use. Nothing is ticked by default.</span></li>
            </ul>
            <Link to="/docs/agents" className="more">How agents work</Link>
          </div>
          <div>
            <div className="scr-tabs" role="tablist" aria-label="Agent screens" data-tabs="p1">
              <button role="tab" aria-selected="true" aria-controls="p1-a" id="p1-ta">Agents</button>
              <button role="tab" aria-selected="false" aria-controls="p1-b" id="p1-tb" tabIndex={-1}>Owner's consent</button>
            </div>
            <figure className="win" role="tabpanel" tabIndex={0} id="p1-a" aria-labelledby="p1-ta">
              <div className="win-bar"><span className="url">console / You / Agents</span><span className="tag">Sample data</span></div>
              <Shot name="agents-list" w={2000} h={1320} alt="Ambit console, Agents page: three agents with their owner, declared platform, kind, last use, tools and state." />
              <figcaption className="cap"><b>Agents page.</b> "Declared platform" is what the owner said; Ambit does not check it.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="p1-b" aria-labelledby="p1-tb" hidden>
              <div className="win-bar"><span className="url">console / Grok Bot for sales</span><span className="tag">Sample data</span></div>
              <Shot name="agents-consent" w={2000} h={1320} alt="Ambit console, the page of one agent: the tools it may use and a checkbox for each app sign-in of the owner that the agent may use." />
              <figcaption className="cap"><b>The agent's page.</b> The owner ticks which of their app sign-ins the agent may use.</figcaption>
            </figure>
          </div>
        </div>
      </section>

      <section className="pil" id="control">
        <div className="wrap pil-grid">
          <div>
            <p className="mk">02 Tool calls</p>
            <h2>Control every tool call. Denied unless a rule allows it.</h2>
            <p className="lede">People and agents reach models and work apps through one gateway. Rules come from your identity provider's groups.</p>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>Access rules</b> map groups to models and MCP servers. An admin chooses which tools of each server a group may call.</span></li>
              <li><i className="lamp"></i><span><b>A guard on results,</b> when you turn it on: personal data in tool results is masked, and a prompt guard can mask or refuse patterns you choose.</span></li>
              <li><i className="lamp"></i><span><b>MCP servers run by ToolHive</b> in your cluster. A person asks for an app; an admin approves it.</span></li>
              <li><i className="lamp"></i><span><b>Provider keys stay inside Ambit.</b> People sign in or use a personal key. Daily budgets per group and per person.</span></li>
            </ul>
            <Link to="/docs/concepts" className="more">Concepts</Link>
          </div>
          <div>
            <div className="scr-tabs" role="tablist" aria-label="Decision views" data-tabs="p2">
              <button role="tab" aria-selected="true" aria-controls="p2-a" id="p2-ta">One decision</button>
              <button role="tab" aria-selected="false" aria-controls="p2-b" id="p2-tb" tabIndex={-1}>Audit: refused calls</button>
            </div>
            <figure className="win" role="tabpanel" tabIndex={0} id="p2-a" aria-labelledby="p2-ta">
              <div className="win-bar"><span className="url">what the gateway checks</span><span className="tag">Illustration</span></div>
              <div className="trace">
                <div className="req">nightly-report → github · tools/call delete_repo</div>
                <ol>
                  <li><i></i><span><b>Identify</b>Key belongs to agent nightly-report, owner group:platform</span><span className="r">known</span></li>
                  <li><i className="x"></i><span><b>Allow</b>Tool is not in the agent's scope</span><span className="r x">refused</span></li>
                  <li><i className="s"></i><span><b>Guard</b>Not reached</span><span className="r s">skipped</span></li>
                  <li><i></i><span><b>Audit</b>Refusal recorded with agent, owner and tool</span><span className="r">recorded</span></li>
                </ol>
                <div className="out">→ 403 to the caller. The server never sees the call.</div>
              </div>
              <figcaption className="cap"><b>Illustration, not a screenshot.</b> The order of checks follows the docs; names are invented.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="p2-b" aria-labelledby="p2-tb" hidden>
              <div className="win-bar"><span className="url">console / Evidence / Audit</span><span className="tag">Sample data</span></div>
              <Shot name="audit-refused" w={2000} h={1320} alt="Ambit console, Audit page: the panel of a call that was refused with 403, with the line Why refused: No access rule lets this person use the model, server or tool." />
              <figcaption className="cap"><b>Audit.</b> Refused calls are recorded too, and the call panel says why each one was refused.</figcaption>
            </figure>
          </div>
        </div>
      </section>

      <section className="pil" id="prove">
        <div className="wrap pil-grid">
          <div>
            <p className="mk">03 Evidence</p>
            <h2>Prove it. Records an auditor can read.</h2>
            <p className="lede">The audit log is on by default: HTTP requests that reach a gateway are recorded, refusals included, with the caller named when the credentials are valid; delivery is best effort. Ambit records who called what, when, and the result. It stores no prompt, answer or tool content unless you turn on content capture (off by default), for a scope and a time you choose.</p>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>An audit log</b> of HTTP requests that reach a gateway, refusals included, with the agent, its declared platform and its owner when the key was issued.</span></li>
              <li><i className="lamp"></i><span><b>Evidence exports:</b> ZIP files for an access review, offboarding records and the audit log of a period.</span></li>
              <li><i className="lamp"></i><span><b>Stop with proof.</b> The console shows Stopped only after every gateway confirmed the stop.</span></li>
              <li><i className="lamp"></i><span><b>Offboarding.</b> When your identity provider deactivates someone (SCIM), their sessions and keys end, app grants are revoked where the vendor allows it, and their person-mode agents stop (itself-mode agents get a configurable orphan period, seven days by default).</span></li>
            </ul>
            <Link to="/docs/compliance" className="more">Compliance mapping</Link>
          </div>
          <div>
            <div className="scr-tabs" role="tablist" aria-label="Evidence screens" data-tabs="p3">
              <button role="tab" aria-selected="true" aria-controls="p3-a" id="p3-ta">One agent's calls</button>
              <button role="tab" aria-selected="false" aria-controls="p3-b" id="p3-tb" tabIndex={-1}>Stopped, confirmed</button>
            </div>
            <figure className="win" role="tabpanel" tabIndex={0} id="p3-a" aria-labelledby="p3-ta">
              <div className="win-bar"><span className="url">console / Evidence / Audit</span><span className="tag">Sample data</span></div>
              <Shot name="audit-agent" w={2000} h={1320} alt="Ambit console, Audit page filtered to one person: the panel of a tool call by the agent grok-bot-x7k2pq with its declared platform, the owner when the key was made and the owner now." />
              <figcaption className="cap"><b>Audit for one agent.</b> The record keeps the owner at the time the key was issued and the owner now.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="p3-b" aria-labelledby="p3-tb" hidden>
              <div className="win-bar"><span className="url">console / Grok Bot for sales</span><span className="tag">Sample data</span></div>
              <Shot name="agents-stopped" w={2000} h={1320} alt="Ambit console, the page of an agent in state Stopped: the history shows the stop requested at 10:00:00 UTC and confirmed on every gateway 8 seconds later." />
              <figcaption className="cap"><b>Stopped.</b> "Confirmed on every gateway 8 seconds after the request (measured)."</figcaption>
            </figure>
          </div>
        </div>
      </section>

      <section className="stopw" id="console">
        <div className="wrap">
          <div className="stopw-head">
            <div>
              <p className="mk">04 See the console</p>
              <h2>Stop an agent in three steps, and see when it took effect.</h2>
            </div>
            <div className="stopw-actions">
              <button className="still-btn" type="button" data-still aria-pressed="false">Pause motion</button>
              <Link to="/docs/agents#stop-and-start" className="btn">Read about stop and start</Link>
            </div>
          </div>
          <div className="track" role="tablist" aria-label="Stop flow" data-tabs="stop" data-auto="6000">
            <button role="tab" aria-selected="true" aria-controls="s1" id="ts1"><span className="n"></span><i className="bar"></i><b>Ask to stop</b><span className="t">The console says what will happen: keys are deleted, and a call on its way can still be accepted until every gateway confirms.</span></button>
            <button role="tab" aria-selected="false" aria-controls="s2" id="ts2" tabIndex={-1}><span className="n"></span><i className="bar"></i><b>Stopping</b><span className="t">Keys are being deleted. The state stays Stopping until every gateway has confirmed.</span></button>
            <button role="tab" aria-selected="false" aria-controls="s3" id="ts3" tabIndex={-1}><span className="n"></span><i className="bar"></i><b>Stopped, confirmed</b><span className="t">The console shows when it was confirmed. Start gives the agent new keys.</span></button>
            <button role="tab" aria-selected="false" aria-controls="s4" id="ts4" tabIndex={-1}><span className="n"></span><i className="bar"></i><b>Check the record</b><span className="t">Audit shows each call the agent made, with its owner then and now.</span></button>
          </div>
          <div className="stop-screens">
            <figure className="win" role="tabpanel" tabIndex={0} id="s1" aria-labelledby="ts1">
              <div className="win-bar"><span className="url">console / You / Agents / Grok Bot for sales</span><span className="tag">Sample data</span></div>
              <Shot name="agents-stop-confirm" w={2000} h={1320} alt="Ambit console: a red box asks to confirm the stop of Grok Bot for sales and explains that its keys are deleted and cannot be brought back." />
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="s2" aria-labelledby="ts2" hidden>
              <div className="win-bar"><span className="url">console / You / Agents / Grok Bot for sales</span><span className="tag">Sample data</span></div>
              <Shot name="agents-stopping" w={2000} h={1320} alt="Ambit console: the agent is in state Stopping; the keys are being deleted." />
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="s3" aria-labelledby="ts3" hidden>
              <div className="win-bar"><span className="url">console / You / Agents / Grok Bot for sales</span><span className="tag">Sample data</span></div>
              <Shot name="agents-stopped" w={2000} h={1320} alt="Ambit console: the agent is Stopped, confirmed on every gateway 8 seconds after the request." />
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="s4" aria-labelledby="ts4" hidden>
              <div className="win-bar"><span className="url">console / Evidence / Audit</span><span className="tag">Sample data</span></div>
              <Shot name="audit-agent" w={2000} h={1320} alt="Ambit console, Audit page filtered to one person: the panel of a tool call by the agent grok-bot-x7k2pq with its declared platform, the owner when the key was made and the owner now." />
            </figure>
          </div>
        </div>
      </section>

      <section className="deploy" id="deploy">
        <div className="wrap deploy-grid">
          <div>
            <p className="mk">05 Deploy</p>
            <h2>Runs in your cluster. Try it on your laptop first.</h2>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>Two Helm charts</b> (CRDs and Ambit), with Gateway API objects you can keep in Git. GitOps with Argo CD is tested.</span></li>
              <li><i className="lamp"></i><span><b>Your identity provider</b> signs people in through Dex, and reports leavers by SCIM.</span></li>
              <li><i className="lamp"></i><span><b>Your storage:</b> the audit log in ClickHouse and budget counters in Valkey, inside the cluster or your own.</span></li>
              <li><i className="lamp"></i><span><b>One command for a test:</b> <code>ambit local up</code> makes a kind cluster, a model, an access rule and a first call.</span></li>
            </ul>
            <div className="ctas">
              <Link to="/docs/install" className="btn go">Install on your cluster</Link>
              <a className="btn" href="https://github.com/craftsman-apps/ambit">View the code</a>
            </div>
          </div>
          <figure className="term">
            <div className="win-bar"><span className="url">ambit local up</span><button className="copy" type="button" data-copy="ambit local up" aria-label="Copy the command"><svg className="idle"><use href="#i-copy" /></svg><svg className="done"><use href="#i-check" /></svg>Copy</button></div>
      <pre><span className="p">{"$"}</span>{" ambit local up\n"}<span className="g">{"\u2713"}</span>{" Preflight "}<span className="m">{"(0.4s)"}</span>{"\n"}<span className="g">{"\u2713"}</span>{" Cluster ambit (created) "}<span className="m">{"(41.2s)"}</span>{"\n"}<span className="g">{"\u2713"}</span>{" CRDs (Gateway API, agentgateway, ToolHive) "}<span className="m">{"(6.8s)"}</span>{"\n"}<span className="g">{"\u2713"}</span>{" Charts ambit-crds and ambit "}<span className="m">{"(3m12s)"}</span>{"\n"}<span className="g">{"\u2713"}</span>{" Model local-test (test model) "}<span className="m">{"(4.1s)"}</span>{"\n"}<span className="g">{"\u2713"}</span>{" Rule everyone-local "}<span className="m">{"(100ms)"}</span>{"\n"}<span className="g">{"\u2713"}</span>{" Test call "}<span className="m">{"(6.3s)"}</span>{"\n  local/echo answered: You said: Say hello in five words.\n\n"}<span className="b">{"Ambit is running."}</span>{"\n  Console:  http://console.localtest.me:8080\n  Sign in:  admin@ambit.local\n  Remove:   ambit local down"}</pre>
          </figure>
        </div>
      </section>

      <section className="meas" id="numbers">
        <div className="wrap">
          <p className="mk">06 Measured</p>
          <h2>About 1.3 ms added. Measured, with the method.</h2>
          <p className="lede">Each number comes from a test you can run again. Each one links to the page with its conditions.</p>
          <div className="reads">
            <Link to="/docs/performance" className="read"><span className="v">1.3<small>ms</small></span><span className="k">Added at the median</span><span className="c">Model call with a personal key, 10 requests per second.</span></Link>
            <Link to="/docs/agents#stopping-an-agent" className="read"><span className="v">0.92<small>s</small></span><span className="k">Stop to first refused call</span><span className="c">Median of 20 runs on a test cluster (kind, one gateway pod).</span></Link>
            <Link to="/docs/api-keys#measured" className="read"><span className="v">~350<small>ms</small></span><span className="k">Key revoked to first refusal</span><span className="c">Median of 20 runs, one key each for 20 people.</span></Link>
            <Link to="/docs/performance" className="read"><span className="v">1.5–4.0<small>ms</small></span><span className="k">MCP tool call through the guard</span><span className="c">Added at the median, with masking on, 10 to 100 requests per second.</span></Link>
          </div>
          <div className="charts">
            <div>
              <h3>Time the gateway adds, at the median</h3>
              <p className="unit">milliseconds, 10 requests per second, lower is better</p>
              <div className="bars">
                <div className="bar-row"><span className="name">Model call, personal key</span><span className="bt"><span className="bf" style={{'--v': '1.3'} as CSSProperties}></span></span><span className="val">1.3</span></div>
                <div className="bar-row"><span className="name">Model call, company token</span><span className="bt"><span className="bf noise" style={{'--v': '1.4'} as CSSProperties}></span></span><span className="val">&lt; 1.4*</span></div>
                <div className="bar-row"><span className="name">Tool call, mask + compress</span><span className="bt"><span className="bf" style={{'--v': '3.8'} as CSSProperties}></span></span><span className="val">3.8</span></div>
                <div className="bar-row"><span className="name">Tool call, masking</span><span className="bt"><span className="bf" style={{'--v': '4.0'} as CSSProperties}></span></span><span className="val">4.0</span></div>
              </div>
              <div className="axis" aria-hidden="true"><span></span><div><span>0</span><span>1</span><span>2</span><span>3</span><span>4</span><span>5</span></div><span></span></div>
              <p className="foot">* Below noise: smaller than the spread between runs, so the method cannot tell it from 0. It is not 0. Median of 3 runs minus a direct baseline.</p>
            </div>
            <div>
              <h3>Stopping an agent: what a client saw</h3>
              <p className="unit">seconds after the stop request, client calls every 25 ms</p>
              <div className="tl" role="img" aria-label="Timeline: at 0 seconds the stop is requested; at 0.92 seconds the first call is refused, after 36 calls were accepted; at 8.3 seconds the console reports stopped.">
                <div className="line"></div><div className="s1"></div><div className="s2"></div>
                <span className="pt" style={{'left': '0'} as CSSProperties}></span>
                <span className="pt red" style={{'left': 'calc(.92 / 9 * 100%)'} as CSSProperties}></span>
                <span className="pt grn" style={{'left': 'calc(8.3 / 9 * 100%)'} as CSSProperties}></span>
                <span className="lab up" style={{'left': '0'} as CSSProperties}><b>0 s</b>Stop requested</span>
                <span className="lab dn" style={{'left': 'calc(.92 / 9 * 100% - 10px)'} as CSSProperties}><b>0.92 s</b>First call refused. 36 calls were accepted after the request.</span>
                <span className="lab up" style={{'right': '0', 'textAlign': 'right'} as CSSProperties}><b>8.3 s</b>Console shows Stopped</span>
              </div>
              <p className="foot" style={{'marginTop': '44px'} as CSSProperties}>If the agentgateway controller is down, keys are not refused until it is back. The docs show this case and the others.</p>
            </div>
          </div>
          <div className="meas-foot">
            <p>Measured on kind (one node, one gateway pod) on a Mac mini M4 Pro, November 2026. Real clusters with more pods and a load balancer will differ. Run the tests on yours before you rely on a number.</p>
            <div className="links">
              <Link to="/docs/performance" className="btn">Latency method</Link>
              <Link to="/docs/agents#stopping-an-agent" className="btn">Stop measurements</Link>
            </div>
          </div>
        </div>
      </section>

      <section className="secu" id="security">
        <div className="wrap">
          <div className="secu-top">
            <div>
              <p className="mk">07 Security</p>
              <h2>Written for the security review.</h2>
              <p className="lede">What Ambit does, and what it does not do yet. You can check each line in the docs or in the code.</p>
              <ul className="chk">
                <li><b>Open the code: Ambit and every project it is built on are open source.</b> Ambit is Apache-2.0, in one repository.</li>
                <li><b>Dated releases</b> with a changelog and upgrade notes for each version.</li>
                <li><b>Private vulnerability reports,</b> as described in SECURITY.md.</li>
                <li><b>A compliance mapping</b> to SOC 2, ISO/IEC 27001 and the EU AI Act controls, with "your part" for each.</li>
              </ul>
            </div>
            <div className="status">
              <p className="mk">Honest status</p>
              <h3>Alpha. Read this before you rely on it.</h3>
              <ul>
                <li><i></i><span><b>Alpha.</b> The API is <code>v1alpha1</code> and can change between releases.</span></li>
                <li><i></i><span><b>Experimental in 0.9.x:</b> agents, the public front door, OAuth sign-in, the injection guard and the Sessions API. They may change in a later release, with an upgrade note.</span></li>
                <li><i></i><span><b>No SOC 2 report or ISO certificate,</b> and none planned now. Ambit runs in your cluster, so your audit covers it.</span></li>
                <li><i></i><span><b>Hosted platforms are not yet tested with live accounts.</b> Their setups are tested with the request shapes the platforms send.</span></li>
              </ul>
              <p style={{'marginTop': '16px', 'fontSize': '14px'} as CSSProperties}><a href="https://github.com/craftsman-apps/ambit#status-alpha">Full status: what is tested and what is not</a></p>
            </div>
          </div>
          <h3 className="ctl-h">What a security review asks for, and where to check it:</h3>
          <div className="ctls">
            <div className="ctl"><span className="h"><i className="lamp"></i>Default deny</span><p>Access is denied unless a rule allows it. A new agent has no tools.</p><Link to="/docs/concepts">concepts</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Self-hosted</span><p>Runs only in your Kubernetes cluster. There is no hosted service.</p><Link to="/docs/install">install</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Provider keys</span><p>Model provider keys stay inside Ambit. People and agents use their own Ambit keys instead.</p><Link to="/docs/providers">providers</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Own keys</span><p>A key per person and per agent, shown once, with an end date and optional source ranges.</p><Link to="/docs/api-keys">api keys</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Audit</span><p>Every request that reaches a gateway is recorded, refusals included; the audit trail is on by default (set evidence.enabled: false to turn it off) and delivery is best effort. No content is stored unless an admin turns on capture (off by default), for one scope and one time window.</p><Link to="/docs/compliance">compliance</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Offboarding</span><p>SCIM deactivation ends sessions and keys, revokes app grants where the vendor allows it, and stops person-mode agents (itself-mode agents get a configurable orphan period, seven days by default). A revoked key is refused about 350 ms later (median).</p><Link to="/docs/offboarding">offboarding</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Supply chain</span><p>The Ambit console image is signed with cosign (keyless). CLI archives carry build attestations you can verify.</p><Link to="/docs/compliance">verify</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Stop with proof</span><p>A stop is shown as done only after every gateway confirmed it. Limits are measured and published.</p><Link to="/docs/agents#stopping-an-agent">agents</Link></div>
          </div>
        </div>
      </section>

      <section className="nfinal">
        <div className="wrap">
          <h2>Run the local test install on your laptop today.</h2>
          <p>One command starts the gateway, MCP, sign-in and audit, with a model, an access rule and a first call. When you are ready, install the same charts on your cluster.</p>
          <div className="ctas">
            <Link to="/docs/quick-start" className="btn go">Quick start</Link>
            <a className="btn" href="https://github.com/craftsman-apps/ambit">Read the code</a>
          </div>
        </div>
      </section>
    </>
  );
}
