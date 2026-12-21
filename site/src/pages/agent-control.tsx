import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import FeaturePage from '../components/site/FeaturePage';
import {Term} from '../components/terms/Term.ts';
import {useReleaseLine} from '../components/site/blocks';

export default function AgentControl(): ReactNode {
  const line = useReleaseLine();
  return (
    <FeaturePage
      title="Agent control: an owner, a key and a stop for each AI agent"
      description="Give each AI agent a named owner, its own key and a list of allowed tools, and stop it on every gateway. The console shows Stopped only when all confirm."
      name="Agent control"
      group="Features"
      tags={<span className="ptag exp">experimental</span>}
      h1="Know every agent, and stop it when you need to."
      lede={<>An <Term id="agent">AI agent</Term> is a program or a hosted assistant that calls company tools by itself, with a key of its own: a chat bot for the sales team, a Copilot Studio agent, a nightly script. Ambit gives each agent a named owner and a list of allowed tools, and lets you stop it on every gateway.</>}
      points={[
        <><b>A named owner.</b> Anyone can create an agent for themselves. Admins create agents that act as a <Term id="service-account">service account</Term>, owned by a person or a team.</>,
        <><b>Its own <Term id="api-key">key</Term>.</b> Shown once, with an end date (up to 90 days by default), and limited to <Term id="source-range">source address ranges</Term> if you want.</>,
        <><b>A <Term id="scope">scope</Term> of tools.</b> The <Term id="mcp-server">MCP servers</Term> and tools it may use. A new agent has an empty scope, which means no tool.</>,
        <><b>A <Term id="kill-switch">kill switch</Term>.</b> Stop the agent on every gateway. The console shows Stopped only after every gateway has confirmed it.</>,
      ]}
      ctas={<><Link className="btn go" to="/docs/agents">Read the Agents docs</Link><Link className="btn" to="/docs/quick-start">Try it on your laptop</Link></>}
      figure={(
              <figure className="shot">
                <div className="wb">
                  <span>console / You / Agents</span><span>Sample data</span>
                </div>
                <img className="dk" src="/home/agents-list-dark.png" width="2000" height="1320" alt="Ambit console, Agents page: three agents with their owner, declared platform, kind, last use, tools and state." />{' '}<img className="lt" src="/home/agents-list-light.png" width="2000" height="1320" alt="Ambit console, Agents page: three agents with their owner, declared platform, kind, last use, tools and state." />
                <figcaption>
                  <b>Agents page.</b> "Declared platform" is what the owner said; Ambit does not check it.
                </figcaption>
              </figure>
      )}
    >
    <section className="s alt">
      <div className="wrap">
        <p className="mk">
          The problem
        </p>
        <h2>
          Two questions that a shared service account cannot answer
        </h2>
        <div className="qs">
          <article className="card q">
            <p className="who">
              The security lead
            </p>
            <h3>
              "Who owns this bot, and what can it touch?"
            </h3>
            <p className="st bad">
              <em>today</em>The bot uses one shared service account. Nobody can say for whom it acts or which tools it may use.
            </p>
            <p className="st good">
              <em>with Ambit</em>The bot is an agent with a named owner, its own key and a scope. Its calls appear in the <Term id="audit-trail">audit trail</Term> with the agent, its owner when the key was issued, and its owner now.
            </p>
          </article>
          <article className="card q">
            <p className="who">
              Security operations, during an incident
            </p>
            <h3>
              "Stop that agent now, and show me that it stopped."
            </h3>
            <p className="st bad">
              <em>today</em>Someone finds and rotates every key. Nobody knows when the last call got through.
            </p>
            <p className="st good">
              <em>with Ambit</em>One click on Stop agent. Stopped is shown only after every gateway confirmed it, and the stop evidence counts the calls made after the request.
            </p>
          </article>
        </div>
      </div>
    </section>
    <section className="s">
      <div className="wrap">
        <p className="mk">
          How a call is checked
        </p>
        <h2>
          An agent's call reaches a tool only if the owner's rules and the agent's scope both allow it.
        </h2>
        <div className="how">
          <figure className="trace" style={{margin: "0"}}>
            <div className="wb">
              <span>what the gateway checks</span><span>Illustration</span>
            </div>
            <div className="req">
              nightly-report → github · tools/call delete_repo
            </div>
            <ol>
              <li>
                <i></i><span><b>Identify</b>The key belongs to the agent nightly-report, owner group:platform.</span><span className="r">known</span>
              </li>
              <li>
                <i className="x"></i><span><b>Allow</b>The tool is not in the agent's scope.</span><span className="r x">refused</span>
              </li>
              <li>
                <i className="s"></i><span><b>Guard</b>Not reached.</span><span className="r s">skipped</span>
              </li>
              <li>
                <i></i><span><b>Audit</b>The refusal is recorded with the agent, the owner and the tool.</span><span className="r">recorded</span>
              </li>
            </ol>
            <div className="out">
              → 403 to the caller. The MCP server never sees the call.
            </div>
            <figcaption>
              Illustration, not a screenshot. The order of the checks follows the docs; the names are invented.
            </figcaption>
          </figure>
          <ol className="steps">
            <li>
              <span className="n">1</span><span><b>Identify.</b> The gateway reads the key and finds the agent, its mode and its owner.</span>
            </li>
            <li>
              <span className="n">2</span><span><b>Allow.</b> The tool must be allowed twice: by the owner's <Term id="access-rule">access rules</Term> and by the agent's scope. Anything else is refused.</span>
            </li>
            <li>
              <span className="n">3</span><span><b>Guard.</b> When you turn on the guard, personal data in the tool's result is <Term id="masking">masked</Term> before the agent sees it.</span>
            </li>
            <li>
              <span className="n">4</span><span><b>Record.</b> The call is recorded with the agent, its mode, the platform it declared and its owner when the key was issued. Refused calls are recorded too, when audit is on.</span>
            </li>
          </ol>
        </div>
      </div>
    </section>
    <section className="s alt">
      <div className="wrap">
        <p className="mk">
          Stop an agent
        </p>
        <h2>
          Stop an agent in three steps, and see when it took effect.
        </h2>
        <p className="lede">
          The owner (for an agent that acts as its owner) or an admin chooses Stop agent on the agent's page. Ambit deletes the agent's keys at once and puts the agent on a stop list on every model and MCP route of every gateway.
        </p>
        <ol className="track">
          <li>
            <b>1 · Ask to stop</b><span>The console says what will happen: the keys are deleted, and a call that is already on its way can still be accepted until every gateway confirms.</span>
          </li>
          <li className="stp">
            <b>2 · Stopping</b><span>The keys are deleted. The steps are repeated every 2 seconds until every gateway has confirmed.</span>
          </li>
          <li className="dn">
            <b>3 · Stopped, confirmed</b><span>The console shows the time of the confirmation. Start gives the agent new keys; the old keys stay deleted.</span>
          </li>
          <li>
            <b>Check the record</b><span>Admins download the stop evidence, <code>agent-stop.zip</code>: each step, each gateway's confirmation, and the calls made after the request, counted.</span>
          </li>
        </ol>
        <div className="tl" role="img" aria-label="Timeline: at 0 seconds the stop is requested; at 0.92 seconds the first call is refused, after 36 calls were accepted; at 8.3 seconds the console shows Stopped.">
          <div className="line">
          </div>
          <div className="s1">
          </div>
          <div className="s2">
          </div>
          <span className="pt" style={{left: "0"}}></span><span className="pt red" style={{left: "calc(.92 / 9 * 100%)"}}></span><span className="pt grn" style={{left: "calc(8.3 / 9 * 100%)"}}></span>{' '}<span className="lab up" style={{left: "0"}}><b>0 s</b>Stop requested</span>{' '}<span className="lab dn" style={{left: "calc(.92 / 9 * 100% - 10px)"}}><b>0.92 s</b>First call refused. 36 calls were accepted after the request.</span>{' '}<span className="lab up" style={{right: "0", textAlign: "right"}}><b>8.3 s</b>The console shows Stopped</span>
        </div>
        <p className="meas">
          What a client saw, calling every 25 ms. <Term id="median">Median</Term> of 20 runs on a test cluster (<Term id="kind">kind</Term>, one gateway pod) on a Mac mini M4 Pro, November 2026. Real clusters with more pods will differ. <Link to="/docs/agents#stopping-an-agent">Stop measurements and the slower cases</Link>
        </p>
      </div>
    </section>
    <section className="s">
      <div className="wrap">
        <p className="mk">
          Two kinds of agent
        </p>
        <h2>
          An agent acts as its owner, or as itself.
        </h2>
        <div className="tbox" tabIndex={0} role="region" aria-label="Two kinds of agent">
          <table>
            <thead>
              <tr>
                <th scope="col" style={{width: "170px"}}>
                  <span style={{position: "absolute", left: "-9999px"}}>Property</span>
                </th>
                <th scope="col">
                  Person mode
                </th>
                <th scope="col">
                  Itself mode
                </th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <th scope="row">
                  Who creates it
                </th>
                <td>
                  Any signed-in person, for themselves
                </td>
                <td>
                  Admins only
                </td>
              </tr>
              <tr>
                <th scope="row">
                  Who it acts as
                </th>
                <td>
                  Its owner: the same groups, access rules, budgets and offboarding as the owner's own keys
                </td>
                <td>
                  A service account with one group
                </td>
              </tr>
              <tr>
                <th scope="row">
                  Owner
                </th>
                <td>
                  The person who created it. It never changes.
                </td>
                <td>
                  A person or a team that is responsible for it. An admin can move it.
                </td>
              </tr>
              <tr>
                <th scope="row">
                  When the owner leaves
                </th>
                <td>
                  The agent stops with the owner's keys
                </td>
                <td>
                  A waiting period (7 days by default) to move it to a new owner, or it stops
                </td>
              </tr>
              <tr>
                <th scope="row">
                  Keys
                </th>
                <td>
                  Up to 2 live keys, with an end date
                </td>
                <td>
                  Up to 2 keys, with an end date
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p className="tfoot">
          There is no delegation: an agent never acts for a person other than its owner. A team that wants one shared assistant uses one itself-mode agent. <Link to="/docs/agents">Agents docs</Link>
        </p>
      </div>
    </section>
    <section className="s alt">
      <div className="wrap">
        <p className="mk">
          What it does not do
        </p>
        <h2>
          Read this before you rely on it.
        </h2>
        <ul className="lim">
          <li>
            <b><Term id="experimental">Experimental</Term> in {line}.</b> The agent API, the agent fields of a key and the agent columns of the audit trail may change in a later release, with an upgrade note.
          </li>
          <li>
            <b>A call on its way can still be accepted</b> until every gateway confirms the stop. Ambit counts these calls; it does not promise that there are none.
          </li>
          <li>
            <b>If the agentgateway controller is down,</b> keys are not refused until it is back. The docs show this case and the other slow cases.
          </li>
          <li>
            <b>No budget of its own.</b> Agents add no budget and no limit. Budgets apply to people and groups.
          </li>
          <li>
            <b>The declared platform is not checked.</b> It is what the owner said the agent is. No rule, limit or bill uses it.
          </li>
          <li>
            <b>Hosted platforms are not yet tested with live accounts.</b> Their setups are tested with the request shapes that the platforms send.
          </li>
        </ul>
      </div>
    </section>
    <section className="s">
      <div className="wrap">
        <p className="mk">
          Try it
        </p>
        <h2>
          Create an agent on your laptop in a few minutes.
        </h2>
        <div className="try">
          <Link to="/docs/quick-start"><b>Quick start</b><span><code>ambit local up</code> starts a test install with a model, a rule and a first call.</span></Link>{' '}<Link to="/docs/agents"><b>Agents</b><span>Create an agent, give it a scope and a key, stop it and start it again.</span></Link>{' '}<Link to="/docs/guides/agents/grok-bot"><b>Connect a hosted agent</b><span>Guides for a Grok bot, Copilot Studio, AWS AgentCore and Cloudflare (experimental).</span></Link>
        </div>
        <p className="rel">
          Related pages: <Link to="/audit-trail">Audit trail</Link> · <Link to="/sign-in">Sign-in and offboarding</Link> · <Link to="/access">Models, tools and budgets</Link> · <Link to="/proven">Ambit Proven</Link>
        </p>
      </div>
    </section>
    </FeaturePage>
  );
}
