import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import FeaturePage from '../components/site/FeaturePage';
import {Block, Limits, TableBox, TryIt} from '../components/site/blocks';
import {Term} from '../components/terms/Term.ts';
import type {StackVersions} from '../data/stack';

// The versions in the table come from the charts of this build (docusaurus.config.ts), so the table cannot go out of date.
export default function Stack(): ReactNode {
  const stack = (useDocusaurusContext().siteConfig.customFields as {stack: StackVersions}).stack;
  return (
    <FeaturePage
      title="The Ambit stack: the open-source parts and how they are joined"
      description="Ambit installs agentgateway, ToolHive, Dex, Valkey and ClickHouse in your Kubernetes cluster and joins them. Each part, its version, and what Ambit adds."
      name="The stack"
      h1="The open-source parts, joined and tested as one stack."
      lede={<>Ambit installs the open-source parts that an <Term id="ai-gateway">AI gateway</Term> needs in your own <Term id="cluster">Kubernetes cluster</Term>, and joins them. You can read and change every part. Each layer below is a well-known project at the version that this release pins. The blue column is Ambit's own work: the joins between the layers.</>}
      ctas={<><Link className="btn go" to="/docs/ai-gateway-stack">Read the stack docs</Link><Link className="btn" to="/docs/install">Install on your cluster</Link></>}
    >
      <Block mk="What one install gives you" title="Assembled for you, never hidden from you.">
                  <div className="stack" role="table" aria-label="The Ambit stack, layer by layer">
                    <div className="srow shead" role="row">
                      <div className="hd" role="columnheader">Layer</div>
                      <div className="hd" role="columnheader">Open-source part, version pinned in the charts of this build, licence</div>
                      <div className="hd am" role="columnheader">What Ambit adds</div>
                    </div>
        
                    <div className="srow" role="row">
                      <div className="ly row-me" role="rowheader">Agent control<small>owners, scopes, stops</small></div>
                      <div className="pt me" role="cell"><div className="part"><span className="nm"><a href="https://github.com/craftsman-apps/ambit">Ambit</a><span className="lic">Apache-2.0</span></span><span className="role">Console, controller, guard, router, sign-in pages, capture receiver, and the <code>ambit</code> command</span></div></div>
                      <div className="ad" role="cell">Each agent gets a <b>named owner</b>, its own key and a <b>scope</b> of tools. In enforcing mode, a new agent reaches no model and no tool until a rule allows it. <b>Stop</b> is shown as done only after every gateway confirmed it.<span className="ptag exp">experimental</span></div>
                    </div>
                    <div className="jn" aria-hidden="true"><span>agent → owner, key, scope</span></div>
        
                    <div className="srow" role="row">
                      <div className="ly" role="rowheader">Traffic<small>models, MCP, agents</small></div>
                      <div className="pt" role="cell"><div className="part"><span className="nm"><a href="https://github.com/agentgateway/agentgateway">agentgateway</a><span className="v">{stack.agentgateway}</span><span className="lic">Apache-2.0</span></span><span className="role">The proxy for model, MCP and agent-to-agent calls</span></div></div>
                      <div className="ad" role="cell">Access rules from your identity provider's groups, down to single tools. In enforcing mode, models and tools are denied until a rule allows them. A guard <Term id="masking">masks</Term> personal data in tool results when you turn it on.</div>
                    </div>
                    <div className="jn" aria-hidden="true"><span>rules → every gateway pod</span></div>
        
                    <div className="srow" role="row">
                      <div className="ly" role="rowheader">MCP servers<small>tools in your cluster</small></div>
                      <div className="pt" role="cell"><div className="part"><span className="nm"><a href="https://github.com/stacklok/toolhive">ToolHive operator</a><span className="v">{stack.toolhive}</span><span className="lic">Apache-2.0</span></span><span className="role">Runs each MCP server as its own pod</span></div></div>
                      <div className="ad" role="cell">Anyone can ask for a server. When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly. An image server must be <b><Term id="digest">pinned by digest</Term></b>, checked when it is added. A <b><Term id="network-policy">network policy</Term></b> limits who can connect to it. With the guard on (off in the bare chart), a changed tool is hidden until an admin approves it again.</div>
                    </div>
                    <div className="jn" aria-hidden="true"><span>new server → approval + network policy</span></div>
        
                    <div className="srow" role="row">
                      <div className="ly" role="rowheader">Sign-in<small>people and platforms</small></div>
                      <div className="pt" role="cell">
                        <div className="part"><span className="nm"><a href="https://github.com/dexidp/dex">Dex</a><span className="v">{stack.dex}</span><span className="lic">Apache-2.0</span></span><span className="role">Company sign-in: OIDC, SAML, LDAP, GitHub</span></div>
                        <div className="part"><span className="nm"><a href="https://github.com/ory/hydra">Ory Hydra</a><span className="v">{stack.hydra}</span><span className="lic">Apache-2.0</span><span className="ptag off">off unless you turn it on</span></span><span className="role">OAuth for hosted AI platforms; needs a PostgreSQL that you run</span></div>
                      </div>
                      <div className="ad" role="cell">Sign-in becomes <b>personal keys and agent keys</b>. When your identity provider deactivates someone (<Term id="scim">SCIM</Term>), their sessions and keys end, app grants are revoked where the vendor allows it, and their person-mode agents stop; itself-mode agents get a configurable orphan period (seven days by default) to move to a new owner or stop.<span className="ptag exp">OAuth: experimental</span></div>
                    </div>
                    <div className="jn" aria-hidden="true"><span>sign-in → keys → budgets</span></div>
        
                    <div className="srow" role="row">
                      <div className="ly" role="rowheader">Budgets<small>cost and rate limits</small></div>
                      <div className="pt" role="cell">
                        <div className="part"><span className="nm"><a href="https://github.com/envoyproxy/ratelimit">envoyproxy/ratelimit</a><span className="v">{stack.ratelimit}</span><span className="lic">Apache-2.0</span></span><span className="role">Counts requests for every gateway replica</span></div>
                        <div className="part"><span className="nm"><a href="https://github.com/valkey-io/valkey">Valkey</a><span className="v">{stack.valkey}</span><span className="lic">BSD-3-Clause</span></span><span className="role">Keeps the counters</span></div>
                      </div>
                      <div className="ad" role="cell">Budgets per group and per person, in requests per day or minute, or estimated dollars per day, week or month. Shared by every replica.</div>
                    </div>
                    <div className="jn" aria-hidden="true"><span>refusal → audit</span></div>
        
                    <div className="srow" role="row">
                      <div className="ly" role="rowheader">Audit<small>evidence for auditors</small></div>
                      <div className="pt" role="cell">
                        <div className="part"><span className="nm"><a href="https://github.com/open-telemetry/opentelemetry-collector-contrib">OpenTelemetry Collector</a><span className="v">{stack.otel}</span><span className="lic">Apache-2.0</span></span><span className="role">Carries the gateway's access records</span></div>
                        <div className="part"><span className="nm"><a href="https://github.com/ClickHouse/ClickHouse">ClickHouse</a><span className="v">{stack.clickhouse}</span><span className="lic">Apache-2.0</span></span><span className="role">Stores them; you can use your own instead</span></div>
                      </div>
                      <div className="ad" role="cell">Every request that reaches a gateway, <b>refusals included</b>, with the person or agent (when the credential is valid) and the owner; delivery is best effort. Evidence ZIP files, Sessions and replay. <b>No prompt or answer is stored</b> unless an admin opens a capture window. A copy can go to your SIEM over <Term id="otlp">OTLP</Term>.</div>
                    </div>
                    <div className="jn" aria-hidden="true"><span>offboarding → every part</span></div>
        
                    <div className="srow" role="row">
                      <div className="ly last" role="rowheader">Kubernetes<small>your cluster, 1.30 or later</small></div>
                      <div className="pt last" role="cell"><div className="part"><span className="nm"><a href="https://github.com/kubernetes-sigs/gateway-api">Gateway API</a><span className="v">{stack.gatewayApi}</span><span className="lic">Apache-2.0</span></span><span className="role">The routing objects every gateway reads</span></div></div>
                      <div className="ad last" role="cell">Network policies and admission policies in the chart. <code>ambit check</code> reads the whole install; <code>ambit upgrade</code> moves every part to the next release in one step and keeps your settings.</div>
                    </div>
                  </div>
                  <div className="joins" aria-label="The joins Ambit makes and tests">
                    <span>sign-in → keys</span><span>keys → budgets and allowed tools</span><span>agent → owner and stop</span><span>refusal → audit</span><span>offboarding → every part</span><span>new MCP server → different approver</span><span>one command upgrades all parts</span>
                  </div>
                  <dl className="dflt">
                    <dt>On by default?</dt><dd>With the answers <code>ambit init</code> proposes: MCP, audit, budgets and the tool guard are on. <code>ambit local up</code> turns on MCP and audit. In the bare Helm chart, audit is on by default (<code>evidence.enabled: true</code>); MCP, budgets and the guard stay off until your values turn them on, and <code>ambit check --production</code> fails while audit or budgets are off. OAuth sign-in is off until you turn it on.</dd>
                    <dt>Network policies</dt><dd>They limit who can connect to a pod, not where it connects out. They act only with a network plugin that enforces them.</dd>
                  </dl>
                  <p className="src">Versions are read at build time from <a href="https://github.com/craftsman-apps/ambit/blob/main/charts/ambit/Chart.yaml">charts/ambit/Chart.yaml</a>, <a href="https://github.com/craftsman-apps/ambit/blob/main/charts/ambit/values.yaml">values.yaml</a> and <code>deploy/crds</code>.</p>
      </Block>

      <Block alt id="by-hand" mk="Build it yourself, or install it" title="The parts are free. The joins are the work."
        lede="You can build this stack yourself, and an AI agent can write the first version in an afternoon. These are the jobs that come with it, the first day and every month after.">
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
                        <li><span><b>Write the network rules between the parts,</b> so that only the parts that need to connect to a pod can reach it.</span></li>
                        <li><span><b>Every month: follow each project's releases,</b> test the joins again, review security, measure load.</span></li>
                      </ol>
                    </div>
          <div className="one">
                      <figure className="nterm" aria-label="Install on your cluster">
                        <div className="bar"><span className="dots"><i></i><i></i><i></i></span><span>with Ambit, on your cluster</span></div>
        <pre><span className="p">$</span>{" ambit init\n  "}<span className="m">{"# asks questions, writes values.yaml;"}</span>{"\n  "}<span className="m">{"# never asks for a secret value"}</span>{"\n"}<span className="p">$</span>{" ambit install -f values.yaml\n  "}<span className="m">{"# both charts, waits for the pods,"}</span>{"\n  "}<span className="m">{"# runs the production checklist"}</span>{"\n"}<span className="p">$</span>{" ambit check\n  "}<span className="m">{"# one line per check: ✓ ! ✗"}</span>{"\n\n"}<span className="m">{"# next release:"}</span>{"\n"}<span className="p">$</span>{" ambit upgrade"}</pre>
                      </figure>
                      <p className="term-note">You still bring the cluster, the DNS names, a TLS certificate and your identity provider. <Link to="/docs/install">Install on your cluster</Link></p>
          </div>
        </div>
      </Block>

      <Block mk="How it is deployed" title="Runs in your cluster. Try it on your laptop first.">
        <TableBox label="How Ambit is deployed" head={['Part', 'How']} rows={[
          ['Charts', <>Two Helm charts: one for the CRDs and one for Ambit, with Gateway API objects that you can keep in Git. GitOps with Argo CD is tested.</>],
          ['Sign-in', 'Your identity provider signs people in through Dex, and tells Ambit about leavers over SCIM.'],
          ['Storage', 'The audit log is in ClickHouse and the budget counters are in Valkey, inside the cluster or your own.'],
          ['A test', <><code>ambit local up</code> makes a kind cluster, a model, an access rule and a first call. It is for testing only.</>],
        ]} />
        <p className="tfoot">You still bring a Kubernetes cluster (1.30 or later), DNS names, a TLS certificate and your identity provider.</p>
      </Block>

      <Block alt mk="What it does not do" title="Read this before you rely on it.">
        <Limits items={[
          <><b>No hosted service.</b> Ambit runs only in your Kubernetes cluster. If you do not run Kubernetes, it is not for you yet.</>,
          <><b>Ory Hydra is off unless you turn on OAuth,</b> and it needs a PostgreSQL that you run.</>,
          <><b>Network policies limit who can connect to a pod,</b> not where it connects out, and they act only with a network plugin that enforces them.</>,
          <><b>In the bare Helm chart, MCP, budgets and the guard are off</b> until your values turn them on. The audit trail is on.</>,
          <><b>The versions are pinned.</b> A newer version of a part reaches Ambit with a later release, and an upstream security fix follows the rule on the Ambit Proven page.</>,
        ]} />
      </Block>

      <Block mk="Try it" title="Install the whole stack with one command.">
        <TryIt links={[
          {to: '/docs/quick-start', title: 'Quick start', text: <><code>ambit local up</code> starts a test install on your laptop.</>},
          {to: '/docs/install', title: 'Install on your cluster', text: <><code>ambit init</code>, <code>ambit install</code> and <code>ambit check</code>.</>},
          {to: '/docs/upgrading', title: 'Upgrading', text: <><code>ambit upgrade</code> moves every part to the next release and keeps your settings.</>},
        ]} related={[{to: '/compare', label: 'Compare'}, {to: '/security', label: 'Security and status'}, {to: '/proven#upstream', label: 'Upstream parts and security fixes'}, {to: '/agent-control', label: 'Agent control'}]} />
      </Block>
    </FeaturePage>
  );
}
