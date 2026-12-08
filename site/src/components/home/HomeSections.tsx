// The homepage sections. Text and layout follow the approved design (Signal path, logo blue, hero A, Why Ambit).
// The version and its date come from CHANGELOG.md (docusaurus.config.ts customFields); nothing here names a version by hand.
// Update at each release: the experimental features named in the Security section and the FAQ ("0.7.x").
import type {CSSProperties, ReactNode} from 'react';
import Link from '@docusaurus/Link';

// A console picture: the whole window, taken in the light and in the dark mode (web/home-screenshots.mjs writes docs/assets/home).
// The CSS shows the one of the page's mode. The pictures are of sample data.
function Shot({name, w, h, alt}: {name: string; w: number; h: number; alt: string}): ReactNode {
  return (
    <div className="shot" style={{'--w': String(w), '--h': String(h)} as CSSProperties}>
      <img className="lt" src={`/home/${name}-light.png`} width={w} height={h} alt={alt} loading="lazy" />
      <img className="dk" src={`/home/${name}-dark.png`} width={w} height={h} alt={alt} loading="lazy" />
    </div>
  );
}

export default function HomeSections({version, released}: {version: string; released: string}): ReactNode {
  return (
    <>
      <section className="ah-hero">
        <div className="wrap">
          <Link className="rel" to="/releases"><i className="lamp"></i><span>{`Ambit ${version}, released ${released}. `}<u>Release notes</u></span></Link>
          <div className="hero-top">
            <h1>The enterprise control proxy for AI agents</h1>
            <div>
              <p className="sub">Give each agent an owner, allowed tools, an audit trail, and a kill switch.</p>
              <p className="def">Ambit is an open-source control proxy for AI agents, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (off by default) and a kill switch (experimental).</p>
              <div className="ctas">
                <a className="btn go" href="#quick-start">Start on your laptop</a>
                <Link to="/docs/install" className="btn">Install on your cluster</Link>
              </div>
              <p className="fine">Apache-2.0. Self-hosted on Kubernetes. Alpha.</p>
            </div>
          </div>
        </div>

        <div className="wrap bus-wrap">
          <div className="bus" role="img" aria-label="Diagram. Left: hosted platforms such as Grok Bot, Claude.ai, Copilot Studio, AWS AgentCore and Cloudflare Agents, and your own agents and coding tools such as Claude Code, Cursor and Codex. Middle: Ambit in your Kubernetes cluster, which runs five checks on every call: identify (key to agent and owner), allow (scope and access rules), guard (mask, check results), audit (every call, refusals too) and stop (kill switch, with proof). Right: company tools over MCP, such as Slack, GitHub, Linear, Google Workspace and internal tools, and model providers.">
            <svg className="wires" aria-hidden="true"></svg>
            <div className="end from">
              <p className="end-h">Agents and tools</p>
              <div className="grp" data-port><span className="gh">Hosted platforms</span><span className="gs">Examples. Through the public front door, experimental.</span><ul className="chips"><li className="chip" data-chip><span className="ic"><svg><use href="#g-bot" /></svg></span><span>Grok Bot</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-chat" /></svg></span><span>Claude.ai</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-bot" /></svg></span><span>Copilot Studio</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-cloud" /></svg></span><span>AWS AgentCore</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-cloud" /></svg></span><span>Cloudflare Agents</span></li></ul></div>
              <div className="grp" data-port><span className="gh">Your agents and coding tools</span><span className="gs">With a personal key or a company token.</span><ul className="chips"><li className="chip" data-chip><span className="ic"><svg><use href="#g-term" /></svg></span><span>Claude Code</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-code" /></svg></span><span>Cursor</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-term" /></svg></span><span>Codex</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-code" /></svg></span><span>Scripts and SDKs</span></li></ul></div>
              </div>
            <div className="conn in" aria-hidden="true"></div>
            <div className="core" id="core">
              <div className="core-h"><svg><use href="#mark" /></svg>Ambit<span>in your Kubernetes cluster</span></div>
              <ol className="gates">
                <li style={{'--i': '0'} as CSSProperties}><b>Identify</b><span className="lb"></span><span className="d">key → agent, owner</span></li>
                <li style={{'--i': '1'} as CSSProperties}><b>Allow</b><span className="lb"></span><span className="d">scope + access rules</span></li>
                <li style={{'--i': '2'} as CSSProperties}><b>Guard</b><span className="lb"></span><span className="d">mask, check results</span></li>
                <li style={{'--i': '3'} as CSSProperties}><b>Audit</b><span className="lb"></span><span className="d">every call, refusals too</span></li>
                <li style={{'--i': '4'} as CSSProperties} className="stop"><b>Stop</b><span className="lb"></span><span className="d">kill switch, with proof</span></li>
              </ol>
              <i className="pulse" aria-hidden="true"></i>
            </div>
            <div className="conn out" aria-hidden="true"></div>
            <div className="end to">
              <p className="end-h">What they reach</p>
              <div className="grp" data-port><span className="gh">Company tools over MCP</span><span className="gs">Examples. Each one is an MCP server.</span><ul className="chips"><li className="chip" data-chip><span className="ic"><svg><use href="#g-hash" /></svg></span><span>Slack</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-branch" /></svg></span><span>GitHub</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-tasks" /></svg></span><span>Linear</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-doc" /></svg></span><span>Google Workspace</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-db" /></svg></span><span>Internal tools</span></li></ul></div>
              <div className="grp" data-port><span className="gh">Model providers</span><span className="gs">Provider keys stay inside Ambit.</span><ul className="chips"><li className="chip" data-chip><span className="ic"><svg><use href="#g-model" /></svg></span><span>OpenAI</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-model" /></svg></span><span>Anthropic</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-model" /></svg></span><span>Gemini</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-model" /></svg></span><span>Mistral</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-model" /></svg></span><span>OpenRouter</span></li><li className="chip" data-chip><span className="ic"><svg><use href="#g-server" /></svg></span><span>Self-hosted</span></li></ul></div>
              </div>
          </div>
          <div className="ticker" aria-hidden="true">
            <span className="tk-h">audit, sample</span>
            <div className="tk"><ul>
              <li>grok-bot · read_contact <span className="ok">200</span></li><li>user01 · claude-code · llm <span className="ok">200</span></li><li>nightly-report · create_issue <span className="no">403</span></li><li>user04 · cursor · llm <span className="ok">200</span></li><li>copilot-agent · search <span className="ok">200</span></li><li>grok-bot · stopped <span className="no">401</span></li>
              <li>grok-bot · read_contact <span className="ok">200</span></li><li>user01 · claude-code · llm <span className="ok">200</span></li><li>nightly-report · create_issue <span className="no">403</span></li><li>user04 · cursor · llm <span className="ok">200</span></li><li>copilot-agent · search <span className="ok">200</span></li><li>grok-bot · stopped <span className="no">401</span></li>
            </ul></div>
          </div>
          <div className="note-row"><p className="note">Every call passes the same five checks. Hosted platforms reach Ambit through its public front door (experimental). Audit lines are sample data.</p><button className="still-btn" type="button" data-still aria-pressed="false">Pause motion</button></div>
        </div>
      </section>

      <section className="qs" id="quick-start">
        <div className="wrap">
          <div>
            <h2>Quick start</h2>
            <p className="qs-note">Needs Docker with about 6 GB of memory. <code>ambit local up</code> creates a local kind cluster in 3 to 20 minutes, for testing only. <Link to="/docs/quick-start">Full guide</Link></p>
          </div>
          <div>
            <div className="utabs" role="tablist" aria-label="Your system" data-tabs="qs">
              <button role="tab" aria-selected="true" aria-controls="qs-mac" id="t-mac">macOS</button>
              <button role="tab" aria-selected="false" aria-controls="qs-linux" id="t-linux" tabIndex={-1}>Linux</button>
              <button role="tab" aria-selected="false" aria-controls="qs-win" id="t-win" tabIndex={-1}>Windows</button>
              <button role="tab" aria-selected="false" aria-controls="qs-helm" id="t-helm" tabIndex={-1}>Your cluster</button>
            </div>
            <div className="cmd" role="tabpanel" id="qs-mac" aria-labelledby="t-mac">
              <pre><span className="p">{"$ "}</span>{"brew install craftsman-apps/tap/ambit\n"}<span className="p">{"$ "}</span>{"ambit local up"}</pre>
              <button className="copy" type="button" aria-label="Copy the commands" data-copy={"brew install craftsman-apps/tap/ambit\nambit local up"}><svg className="idle"><use href="#i-copy" /></svg><svg className="done"><use href="#i-check" /></svg></button>
            </div>
            <div className="cmd" role="tabpanel" id="qs-linux" aria-labelledby="t-linux" hidden>
              <pre><span className="p">{"$ "}</span>{"curl -fsSL https://ambitproject.dev/install.sh | sh\n"}<span className="p">{"$ "}</span>{"ambit local up"}</pre>
              <button className="copy" type="button" aria-label="Copy the commands" data-copy={"curl -fsSL https://ambitproject.dev/install.sh | sh\nambit local up"}><svg className="idle"><use href="#i-copy" /></svg><svg className="done"><use href="#i-check" /></svg></button>
            </div>
            <div className="cmd" role="tabpanel" id="qs-win" aria-labelledby="t-win" hidden>
              <pre><span className="p">{"PS> "}</span>{"irm https://ambitproject.dev/install.ps1 | iex\n"}<span className="p">{"PS> "}</span>{"ambit local up"}</pre>
              <button className="copy" type="button" aria-label="Copy the commands" data-copy={"irm https://ambitproject.dev/install.ps1 | iex\nambit local up"}><svg className="idle"><use href="#i-copy" /></svg><svg className="done"><use href="#i-check" /></svg></button>
            </div>
            <div className="cmd" role="tabpanel" id="qs-helm" aria-labelledby="t-helm" hidden>
              <pre><span className="p">{"$ "}</span>{`helm install ambit-crds oci://ghcr.io/craftsman-apps/charts/ambit-crds --version ${version} -n ambit-system --create-namespace --wait
`}<span className="p">{"$ "}</span>{`helm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version ${version} -n ambit-system -f values.yaml --wait --timeout 10m`}</pre>
              <button className="copy" type="button" aria-label="Copy the commands" data-copy={`helm install ambit-crds oci://ghcr.io/craftsman-apps/charts/ambit-crds --version ${version} -n ambit-system --create-namespace --wait\nhelm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version ${version} -n ambit-system -f values.yaml --wait --timeout 10m`}><svg className="idle"><use href="#i-copy" /></svg><svg className="done"><use href="#i-check" /></svg></button>
            </div>
          </div>
        </div>
      </section>

      <section className="wa" id="why-ambit">
        <div className="wrap">
          <p className="mk">Why Ambit</p>
          <h2>Open source all the way down, built to run in your cluster, and able to prove what it did.</h2>
          <p className="lede">Three reasons to choose Ambit, then an honest table: where similar projects are stronger, it says so.</p>
          <div className="wa-grid">
            <article className="rt wide">
              <p className="n">01</p>
              <h3>A complete open-source stack in one chart</h3>
              <p className="say">Ambit puts proven open-source projects together for a company, and adds the controller and the console. One Helm chart installs them and wires them to each other.</p>
              <div className="parts">
                <p className="parts-h"><code>helm install ambit</code><span>one chart, Apache-2.0, every feature</span></p>
                <ol>
                  <li className="me"><i className="lamp"></i><b>Ambit</b><span>Rules, keys, agents, console and evidence</span></li>
                  <li><i className="lamp"></i><b>agentgateway</b><span>Traffic to models and MCP tools</span></li>
                  <li><i className="lamp"></i><b>ToolHive</b><span>Runs MCP servers in your cluster</span></li>
                  <li><i className="lamp"></i><b>Dex</b><span>Company sign-in</span></li>
                  <li><i className="lamp"></i><b>ClickHouse + OpenTelemetry Collector</b><span>Audit log</span></li>
                  <li><i className="lamp"></i><b>Valkey + ratelimit</b><span>Budgets and request limits</span></li>
                </ol>
              </div>
              <p className="src">Sources: <a href="https://github.com/craftsman-apps/ambit#credits">README, credits</a> · <a href="https://github.com/craftsman-apps/ambit/blob/main/charts/ambit/values.yaml">chart values</a> · <Link to="/docs/install">install</Link>. OAuth sign-in for hosted platforms (experimental) also needs a PostgreSQL database that you run.</p>
            </article>
            <article className="rt">
              <p className="n">02</p>
              <h3>Run MCP servers inside your cluster, safely</h3>
              <ol className="steps">
                <li><i></i><span><b>Someone asks for a server</b> as a container image, pinned by digest. A tag is refused.</span></li>
                <li><i></i><span><b>An approver says yes.</b> Nobody can approve their own request.</span></li>
                <li><i></i><span><b>ToolHive runs it as its own container.</b> Only Ambit can reach it.</span></li>
                <li><i></i><span><b>Its tools are pinned</b> when the guard is on: a changed or new tool is hidden until an admin approves it again.</span></li>
              </ol>
              <p className="honest"><b>Honest note:</b> the app presets (GitHub, Slack and others) connect to the vendors' hosted servers. ToolHive runs the servers you add from an image.</p>
              <p className="src">Sources: <Link to="/docs/guides/request-an-app">request an app</Link> · <Link to="/docs/concepts#server">concepts: Server</Link> · <Link to="/docs/presets">app presets</Link></p>
            </article>
            <article className="rt">
              <p className="n">03</p>
              <h3>Stop an agent, and prove it <span className="exp">experimental</span></h3>
              <div className="stopline" role="img" aria-label="Measured stop of one agent: requested at 0 seconds, first call refused at 0.92 seconds (median), confirmed on every gateway at 8.3 seconds.">
                <div><i></i><b>0 s</b><span>Stop requested</span></div>
                <div className="r"><i></i><b>0.92 s</b><span>First call refused (median)</span></div>
                <div className="g"><i></i><b>8.3 s</b><span>Confirmed on every gateway</span></div>
              </div>
              <p className="zip"><code className="z">agent-stop.zip</code><code>timeline.csv</code><code>calls-after-request.csv</code><code>summary.csv</code></p>
              <p className="say" style={{'fontSize': '15px'} as CSSProperties}>The file counts every call accepted after the request. When a person leaves, SCIM offboarding ends their sessions, keys and app grants, stops the agents that act as them, and its export lists the calls accepted afterwards: an empty list is the good result.</p>
              <p className="src">Sources: <Link to="/docs/agents#stopping-an-agent">agents: stopping</Link> · <Link to="/docs/offboarding">offboarding</Link>. Measured on a test cluster; yours will differ. The docs also show the cases where a stop is slower.</p>
            </article>
          </div>

          <div className="cmp-h">
            <div>
              <h3>Ambit, LiteLLM and agentgateway, side by side</h3>
              <p>LiteLLM and agentgateway are good projects, and Ambit is built on agentgateway. This table shows where each one is stronger.</p>
            </div>
            <p className="cmp-date">Compared on 2026-11-30, from public docs</p>
          </div>
          <div className="cmp-box">
          <table className="cmp" role="table">
            <thead><tr role="row"><th role="columnheader" scope="col"><span className="vh">What is compared</span></th><th role="columnheader" scope="col" className="am">Ambit<small>{`${version}, alpha`}</small></th><th role="columnheader" scope="col">LiteLLM<small>open source + Enterprise</small></th><th role="columnheader" scope="col">agentgateway<span className="al"> alone</span><small>without Ambit</small></th></tr></thead>
            <tbody>
              <tr role="row"><th role="rowheader" scope="row">Sign-in, SCIM, audit log</th><td role="cell" className="am"><span className="v yes">Included</span><span className="s">all Apache-2.0</span></td><td role="cell"><span className="v part">Paid</span><span className="s">SSO free to 5 users</span></td><td role="cell"><span className="v no">Not included</span><span className="s">tokens only</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">Stop an agent, with proof</th><td role="cell" className="am"><span className="v yes">Yes, experimental</span><span className="s">stop confirmed, evidence file</span></td><td role="cell"><span className="v part">Webhook</span><span className="s">agent stays enabled</span></td><td role="cell"><span className="v no">Not found</span><span className="s">not in the docs</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">Offboarding with proof</th><td role="cell" className="am"><span className="v yes">Yes</span><span className="s">counts calls after</span></td><td role="cell"><span className="v part">Partly, paid</span><span className="s">keys blocked, Enterprise</span></td><td role="cell"><span className="v no">Not included</span><span className="s">no user directory</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">Deny by default</th><td role="cell" className="am"><span className="v yes">Yes</span><span className="s">models and tools</span></td><td role="cell"><span className="v part">Partly</span><span className="s">keys inherit team access</span></td><td role="cell"><span className="v no">No</span><span className="s">until you add CEL rules</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">MCP servers in your cluster</th><td role="cell" className="am"><span className="v yes">Yes</span><span className="s">containers, digest, approval</span></td><td role="cell"><span className="v part">Partly</span><span className="s">stdio, off by default</span></td><td role="cell"><span className="v part">Partly</span><span className="s">stdio, standalone only</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">Model providers</th><td role="cell" className="am"><span className="v part">Weaker</span><span className="s">19 + OpenAI-compatible</span></td><td role="cell"><span className="v yes">Stronger</span><span className="s">100+</span></td><td role="cell"><span className="v yes">Strong</span><span className="s">many</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">Maturity</th><td role="cell" className="am"><span className="v part">Weaker</span><span className="s">alpha, since 2026</span></td><td role="cell"><span className="v yes">Stronger</span><span className="s">since 2023, ~2,000 people</span></td><td role="cell"><span className="v yes">Stronger</span><span className="s">Linux Foundation, ~300 people</span></td></tr>
              <tr role="row"><th role="rowheader" scope="row">Support</th><td role="cell" className="am"><span className="v part">Weaker</span><span className="s">none, no SOC 2 report</span></td><td role="cell"><span className="v yes">Stronger</span><span className="s">Enterprise, SOC 2 claim</span></td><td role="cell"><span className="v yes">Stronger</span><span className="s">Solo.io and partners</span></td></tr>
            </tbody>
          </table>
          </div>
          <details className="cmp-more">
            <summary>Details and sources for each row</summary>
            <ol>
              <li><b>Sign-in, SCIM, audit log</b><p><span className="who">Ambit</span>Sign-in through Dex, offboarding by SCIM, and an audit log of every call. All Apache-2.0. <Link to="/docs/concepts">concepts</Link> <Link to="/docs/offboarding">offboarding</Link> <Link to="/docs/compliance">compliance</Link></p><p><span className="who">LiteLLM</span>SSO is free for up to 5 users. SCIM, JWT auth and the audit log of admin changes need Enterprise. Request and spend logs are free. <a href="https://docs.litellm.ai/docs/enterprise">enterprise</a> <a href="https://docs.litellm.ai/docs/proxy/audit_logs">audit_logs</a> <a href="https://docs.litellm.ai/docs/tutorials/scim_litellm">scim</a></p><p><span className="who">agentgateway</span>Checks tokens from your identity provider. No SCIM or user directory found; access logs go out over OTLP. <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/auth/about/">mcp auth</a> <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/observability/access-logs/">access logs</a></p></li>
              <li><b>Stop an agent, with proof</b><p><span className="who">Ambit</span>The stop is confirmed on every gateway; calls after the request are counted; an evidence file for the auditor. <Link to="/docs/agents#stopping-an-agent">agents: stopping</Link></p><p><span className="who">LiteLLM</span>The kill switch calls the agent's own runtime. "The agent stays registered and enabled" in LiteLLM. <a href="https://docs.litellm.ai/docs/a2a_kill_switch">a2a_kill_switch</a></p><p><span className="who">agentgateway</span>A2A proxying. No agent owner or kill switch in the documentation read. <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/agent/about/">a2a</a></p></li>
              <li><b>Offboarding with proof</b><p><span className="who">Ambit</span>Sessions, keys and app grants end; the agents that act as the person stop. The export counts calls accepted afterwards; an empty list is the good result. <Link to="/docs/offboarding">offboarding</Link></p><p><span className="who">LiteLLM</span>SCIM deactivation blocks every key of the person (Enterprise). No proof export found. <a href="https://docs.litellm.ai/docs/tutorials/scim_litellm">scim</a></p><p><span className="who">agentgateway</span>No user directory, so nothing to offboard in the gateway itself. <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/auth/about/">mcp auth</a></p></li>
              <li><b>Deny by default</b><p><span className="who">Ambit</span>Nobody reaches a model or tool until an access rule names their group or them. <Link to="/docs/concepts#accessrule">concepts: AccessRule</Link></p><p><span className="who">LiteLLM</span>A key with no MCP setting inherits its team's access; allow_all_keys opens a server to every key. <a href="https://docs.litellm.ai/docs/mcp">mcp</a></p><p><span className="who">agentgateway</span>"By default, all tool access is allowed." You add CEL rules to limit it. <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/">tool access</a></p></li>
              <li><b>MCP servers in your cluster</b><p><span className="who">Ambit</span>ToolHive runs each server you add as its own container, pinned by digest, after an approver says yes. <Link to="/docs/guides/request-an-app">request-an-app</Link> <Link to="/docs/concepts#server">concepts: Server</Link></p><p><span className="who">LiteLLM</span>stdio servers start as processes of the proxy, off unless LITELLM_ENABLE_MCP_STDIO=true. <a href="https://docs.litellm.ai/docs/mcp">mcp</a></p><p><span className="who">agentgateway</span>Standalone mode runs a stdio server as a subprocess. On Kubernetes you deploy servers yourself. <a href="https://agentgateway.dev/docs/standalone/latest/mcp/connect/stdio/">stdio</a></p></li>
              <li><b>Model providers</b><p><span className="who">Ambit</span>19 named providers, plus any OpenAI-compatible server you run. <Link to="/docs/providers">providers</Link></p><p><span className="who">LiteLLM</span>100+ providers. <a href="https://github.com/BerriAI/litellm">README</a></p><p><span className="who">agentgateway</span>Many providers; Ambit uses agentgateway for its model traffic. <a href="https://agentgateway.dev/docs/kubernetes/latest/">docs</a></p></li>
              <li><b>Maturity</b><p><span className="who">Ambit</span>Alpha. First release 2026-10-12; the API is v1alpha1; a small team. <a href="https://github.com/craftsman-apps/ambit/releases">releases</a></p><p><span className="who">LiteLLM</span>Since 2023, about 2,000 contributors, about 64,000 GitHub stars, weekly releases. <a href="https://github.com/BerriAI/litellm">GitHub</a></p><p><span className="who">agentgateway</span>Since 2025, about 300 contributors, a Linux Foundation project, monthly releases. <a href="https://github.com/agentgateway/agentgateway">GitHub</a></p></li>
              <li><b>Support</b><p><span className="who">Ambit</span>No paid support, no SOC 2 report or ISO certificate. Your own audit covers it, as it runs in your cluster. <Link to="/docs/compliance">compliance</Link></p><p><span className="who">LiteLLM</span>Enterprise support with response targets; SOC 2 Type II (the vendor's claim). <a href="https://docs.litellm.ai/docs/enterprise">enterprise</a></p><p><span className="who">agentgateway</span>Paid support from Solo.io and other partners. <a href="https://agentgateway.dev/enterprise/">enterprise</a></p></li>
            </ol>
          </details>
          <p className="cmp-foot">"Not found" and "not in the docs" mean the documentation we read does not show it, not that it cannot be built. Counts of contributors and stars change every day. If you see a mistake, <a href="https://github.com/craftsman-apps/ambit/issues" style={{'color': 'var(--sig-ink)'} as CSSProperties}>open an issue</a>.</p>
        </div>
      </section>

      <section className="spec">
        <div className="wrap">
          <ul className="facts">
            <li><a className="srow" href="https://github.com/craftsman-apps/ambit/blob/main/LICENSE"><span className="k">Licence, all features</span><span className="dots"></span><span className="val">Apache-2.0</span></a></li>
            <li><a className="srow" href="https://github.com/craftsman-apps/ambit/releases"><span className="k">{`Released ${released}`}</span><span className="dots"></span><span className="val">{`v${version}`}</span></a></li>
            <li><Link to="/docs/install" className="srow"><span className="k">On Kubernetes, with Helm</span><span className="dots"></span><span className="val">Self-hosted</span></Link></li>
            <li><a className="srow" href="https://github.com/craftsman-apps/ambit#credits"><span className="k">Traffic and MCP servers</span><span className="dots"></span><span className="val">agentgateway, ToolHive</span></a></li>
            <li><a className="srow" href="https://github.com/craftsman-apps/ambit#credits"><span className="k">Sign-in and audit storage</span><span className="dots"></span><span className="val">Dex, ClickHouse</span></a></li>
          </ul>
          <p className="spec-note">No customer logos here: Ambit is alpha and has none yet. Each fact above links to where you can check it. <a href="https://github.com/craftsman-apps/ambit#when-not-to-use-ambit">When not to use Ambit</a></p>
        </div>
      </section>

      {/* Update at each release: the content of this section is the news of one version (the 0.7.0 release notes). */}
      <section className="pil" id="new">
        <div className="wrap pil-grid">
          <div>
            <p className="mk">New in 0.7.0</p>
            <h2>Every refusal explained. Tool changes you can read. A new console.</h2>
            <p className="lede">The console is rebuilt, and the audit trail now says why a request was refused.</p>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>Refused requests say who and why.</b> Audit says why a call was refused. Refused sign-ins and console requests have their own list, with the person when it is known.</span></li>
              <li><i className="lamp"></i><span><b>Tool approval shows what changed.</b> The server page shows each field an approval covers and the change since the last approval. A tool whose definition is too large to show is not approved by the page.</span></li>
              <li><i className="lamp"></i><span><b>Protection against stale edits.</b> Saving a rule, a budget or an agent over a change made by someone else is refused, and the console asks you to reload the page.</span></li>
              <li><i className="lamp"></i><span><b>A redesigned console.</b> A left menu with four sections, an Overview of what needs you, a Usage page, and a page for each model, MCP server, key and agent. It works on tablets and phones.</span></li>
              <li><i className="lamp"></i><span><b><code>ambit upgrade</code> and <code>ambit status</code>.</b> One command upgrades the command-line tool and the cluster (it asks first) and keeps your Helm values. One screen shows the versions, the workloads, the settings and the counts.</span></li>
            </ul>
            <Link to="/releases" className="more">Release notes</Link>
          </div>
          <div>
            <div className="scr-tabs" role="tablist" aria-label="New console screens" data-tabs="n">
              <button role="tab" aria-selected="true" aria-controls="n-a" id="n-ta">Menu</button>
              <button role="tab" aria-selected="false" aria-controls="n-b" id="n-tb" tabIndex={-1}>Overview</button>
              <button role="tab" aria-selected="false" aria-controls="n-c" id="n-tc" tabIndex={-1}>Usage</button>
              <button role="tab" aria-selected="false" aria-controls="n-d" id="n-td" tabIndex={-1}>Audit</button>
              <button role="tab" aria-selected="false" aria-controls="n-e" id="n-te" tabIndex={-1}>Tool approval</button>
            </div>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-a" aria-labelledby="n-ta">
              <div className="win-bar"><span className="url">console / Govern / Access rules</span><span className="tag">Sample data</span></div>
              <Shot name="menu" w={1920} h={1140} alt="Ambit console: a narrow rail with four sections (Govern, Evidence, You, Settings) on the left, the pages of Govern next to it, and the list of access rules with the details of one rule on the right." />
              <figcaption className="cap"><b>The left menu.</b> Four sections. A dot on a section means that something waits for you.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-b" aria-labelledby="n-tb" hidden>
              <div className="win-bar"><span className="url">console / Govern / Overview</span><span className="tag">Sample data</span></div>
              <Shot name="overview" w={2000} h={1320} alt="Ambit console, Overview: a list of what needs you (a model that fails, a key that stops soon, a budget near its limit) and a chart of the calls of the last 7 days." />
              <figcaption className="cap"><b>Overview.</b> It says what needs you, with a button for each problem, then the calls of 7 days.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-c" aria-labelledby="n-tc" hidden>
              <div className="win-bar"><span className="url">console / Evidence / Usage</span><span className="tag">Sample data</span></div>
              <Shot name="usage" w={2000} h={1320} alt="Ambit console, Usage: a period bar and tiles for requests, tokens, estimated cost, refused calls, errors and average time, each with the change from the previous period." />
              <figcaption className="cap"><b>Usage.</b> Each tile shows the change from the previous period and links to Audit with the same filters.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-d" aria-labelledby="n-td" hidden>
              <div className="win-bar"><span className="url">console / Evidence / Audit</span><span className="tag">Sample data</span></div>
              <Shot name="audit-refused" w={2000} h={1320} alt="Ambit console, Audit page: the panel of a call that was refused with 403, with the line Why refused: No access rule lets this person use the model, server or tool." />
              <figcaption className="cap"><b>Audit.</b> Each refused call has a reason. Refused sign-ins and console requests have their own list.</figcaption>
            </figure>
            <figure className="win" role="tabpanel" tabIndex={0} id="n-e" aria-labelledby="n-te" hidden>
              <div className="win-bar"><span className="url">console / Govern / MCP servers / GitHub</span><span className="tag">Sample data</span></div>
              <Shot name="tool-approval" w={2000} h={1320} alt="Ambit console, the page of an MCP server: a tool waits for approval, and its input schema shows the added lines in green, with the fields that did not change listed as unchanged." />
              <figcaption className="cap"><b>Tool approval.</b> You approve what you read: every field the approval covers, and what changed since the last approval.</figcaption>
            </figure>
          </div>
        </div>
      </section>

      <section className="why">
        <div className="wrap">
          <p className="mk">The problem</p>
          <h2 style={{'marginTop': '14px'} as CSSProperties}>Agents now call your company's tools for your people. Give each one an owner, a scope and a record, and keep the power to stop it.</h2>
          <div className="states">
            <div>
              <span className="st bad"><i></i>Without a control proxy</span>
              <p>An agent connects to Slack or GitHub with one shared account. Nobody can say who it acts for.</p>
              <p>Provider keys are copied into scripts and laptops.</p>
            </div>
            <div>
              <span className="st bad"><i></i>When something goes wrong</span>
              <p>There is no record of which tool was called, for whom, or what was refused.</p>
              <p>To stop an agent, someone has to find and rotate every key it had.</p>
            </div>
            <div>
              <span className="st good"><i></i>With Ambit</span>
              <p>Every agent has a named owner, its own key and a list of tools. Every call is checked and recorded.</p>
              <p>One button stops it, and the console shows when every gateway confirmed.</p>
            </div>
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
            <p className="lede">With the audit log turned on (it is off by default), every call is recorded with the person or agent who made it. Ambit records metadata and token counts, not the text of prompts or answers.</p>
            <ul className="pts">
              <li><i className="lamp"></i><span><b>An audit log</b> of every call, refusals included, with the agent, its declared platform and its owner when the key was issued.</span></li>
              <li><i className="lamp"></i><span><b>Evidence exports:</b> ZIP files for an access review, offboarding records and the audit log of a period.</span></li>
              <li><i className="lamp"></i><span><b>Stop with proof.</b> The console shows Stopped only after every gateway confirmed the stop.</span></li>
              <li><i className="lamp"></i><span><b>Offboarding.</b> When your identity provider deactivates someone (SCIM), their sessions, keys and app grants end.</span></li>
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
            <Link to="/docs/agents#stop-and-start" className="btn">Read about stop and start</Link>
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
                <li><b>Read the code your keys pass through.</b> Ambit is Apache-2.0, in one repository; agentgateway and the other projects it is built on are open source too.</li>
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
                <li><i></i><span><b>Experimental in 0.7.x:</b> agents, the public front door, OAuth sign-in and the injection guard. They may change in a later release, with an upgrade note.</span></li>
                <li><i></i><span><b>No SOC 2 report or ISO certificate,</b> and none planned now. Ambit runs in your cluster, so your audit covers it.</span></li>
                <li><i></i><span><b>Hosted platforms are not yet tested with live accounts.</b> Their setups are tested with the request shapes the platforms send.</span></li>
              </ul>
              <p style={{'marginTop': '16px', 'fontSize': '14px'} as CSSProperties}><a href="https://github.com/craftsman-apps/ambit#status-alpha">Full status: what is tested and what is not</a></p>
            </div>
          </div>
          <h3 className="ctl-h">The controls a security review will check for:</h3>
          <div className="ctls">
            <div className="ctl"><span className="h"><i className="lamp"></i>Default deny</span><p>Access is denied unless a rule allows it. A new agent has no tools.</p><Link to="/docs/concepts">concepts</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Self-hosted</span><p>Runs only in your Kubernetes cluster. There is no hosted service.</p><Link to="/docs/install">install</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Provider keys</span><p>Model provider keys stay inside Ambit. People and agents use their own Ambit keys instead.</p><Link to="/docs/providers">providers</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Own keys</span><p>A key per person and per agent, shown once, with an end date and optional source ranges.</p><Link to="/docs/api-keys">api keys</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Audit</span><p>Every call is recorded, refusals included, once the audit log is on (it is off by default). No text of prompts or answers is stored.</p><Link to="/docs/compliance">compliance</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Offboarding</span><p>SCIM deactivation ends sessions, keys and app grants. A revoked key is refused about 350 ms later (median).</p><Link to="/docs/offboarding">offboarding</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Supply chain</span><p>The Ambit console image is signed with cosign (keyless). CLI archives carry build attestations you can verify.</p><Link to="/docs/compliance">verify</Link></div>
            <div className="ctl"><span className="h"><i className="lamp"></i>Stop with proof</span><p>A stop is shown as done only after every gateway confirmed it. Limits are measured and published.</p><Link to="/docs/agents#stopping-an-agent">agents</Link></div>
          </div>
        </div>
      </section>

      <section className="faq" id="faq">
        <div className="wrap faq-grid">
          <div className="side">
            <p className="mk">08 Questions</p>
            <h2 style={{'marginTop': '14px'} as CSSProperties}>Questions people ask</h2>
            <p>Short answers. The <Link to="/docs">docs</Link> have the detail.</p>
          </div>
          <div className="qa">
            <details><summary>Is Ambit free?</summary><div className="a"><p>Yes. Ambit is open source under Apache-2.0, including every feature. There is no paid edition. You run it on your own infrastructure, so you pay for that infrastructure.</p></div></details>
            <details><summary>Does it need Kubernetes?</summary><div className="a"><p>Yes. Ambit runs only in a Kubernetes cluster and installs with Helm. To try it on a laptop, <code>ambit local up</code> creates a small kind cluster in Docker; you do not need kubectl or Helm for that.</p></div></details>
            <details><summary>How is it different from agentgateway?</summary><div className="a"><p>Ambit is built on agentgateway. agentgateway moves the traffic and checks tokens. Ambit adds what a company needs around it: access rules from your identity provider, a console, agents with owners and scopes, per-person app sign-in, budgets, the audit log, and offboarding, in one Helm chart.</p></div></details>
            <details><summary>How is it different from LiteLLM?</summary><div className="a"><p>LiteLLM is an older and wider AI gateway, with a very large list of models and a paid tier for features such as SSO and audit logs. Ambit is narrower: it is built for Kubernetes, denies by default, keeps every feature under one open licence, and focuses on MCP tools, agents and evidence for auditors.</p><p>The two can work together: Ambit can use a LiteLLM server as an OpenAI-compatible model backend.</p></div></details>
            <details><summary>Which agents and platforms work?</summary><div className="a"><p>Coding tools such as Claude Code, Cursor and Codex, and SDKs, call models and MCP servers through Ambit with a personal key or a company token. <code>ambit connect</code> writes their settings (for Cursor it prints the steps).</p><p>For hosted platforms, the docs have setups for Grok Bot, Copilot Studio, AWS AgentCore, Cloudflare Agents and a shared Claude.ai team key. These are tested with the requests the platforms send, not yet with live accounts.</p></div></details>
            <details><summary>What is experimental?</summary><div className="a"><p>In 0.7.x: agents, the public front door for hosted platforms, OAuth sign-in and the injection guard. They may change in a later release, with a note in the upgrade guide. They do not change without a note inside 0.7.x. The rest of Ambit is alpha: the API is <code>v1alpha1</code>.</p></div></details>
            <details><summary>Does Ambit slow down calls?</summary><div className="a"><p>A little. On a test cluster it added about 1.3 ms at the median to a model call with a personal key, and 1.5 to 4.0 ms to an MCP tool call through the guard. <Link to="/docs/performance">The method</Link> shows how to measure it on your cluster.</p></div></details>
            <details><summary>Does Ambit store our prompts?</summary><div className="a"><p>No. Ambit records metadata and token counts: who called what, when, and the result. It does not store the text of prompts or answers. If you need the content, record it elsewhere.</p></div></details>
          </div>
        </div>
      </section>

      <section className="final">
        <div className="wrap">
          <h2>Run it yourself. Start on your laptop today.</h2>
          <p>One command starts Ambit with a model, an access rule and a first call. When you are ready, install the same charts on your cluster.</p>
          <div className="ctas">
            <Link to="/docs/quick-start" className="btn go">Quick start</Link>
            <a className="btn" href="https://github.com/craftsman-apps/ambit">GitHub</a>
          </div>
          <div className="cmd">
            <pre><span className="p">{"$ "}</span>{"brew install craftsman-apps/tap/ambit"}</pre>
            <button className="copy" type="button" aria-label="Copy the command" data-copy="brew install craftsman-apps/tap/ambit"><svg className="idle"><use href="#i-copy" /></svg><svg className="done"><use href="#i-check" /></svg></button>
          </div>
        </div>
      </section>

    </>
  );
}
