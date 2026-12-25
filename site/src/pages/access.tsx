import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import FeaturePage from '../components/site/FeaturePage';
import {Block, Limits, Problems, Shot, Steps, TableBox, TryIt, range, useProven} from '../components/site/blocks';
import {Term} from '../components/terms/Term.ts';

export default function Access(): ReactNode {
  const p = useProven();
  return (
    <FeaturePage
      title="Models, tools and budgets: access rules for every AI call"
      description="Access rules from your company groups decide which models and MCP tools each team may use. In enforcing mode, a new key reaches nothing until a rule allows it."
      name="Models, tools and budgets"
      group="Features"
      h1="Allow only the models and tools that a rule allows."
      lede={<>People and agents reach models and company tools through one gateway. <Term id="access-rule">Access rules</Term> come from the groups of your <Term id="idp">identity provider</Term>. In enforcing mode, a call that no rule allows is refused.</>}
      points={[
        <><b>Rules from groups.</b> An access rule maps a group to models and <Term id="mcp-server">MCP servers</Term>. An admin chooses which tools of each server the group may call.</>,
        <><b><Term id="default-deny">Denied unless allowed.</Term></b> In enforcing mode, a new person, key or agent reaches no model and no tool until a rule allows it. In audit-only mode, requests pass and are recorded as would-be refused; sign-in and offboarding are still enforced. Budgets apply when they are on; tool pinning and argument limits apply only with the guard on.</>,
        <><b>A different person approves a request.</b> When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly. An image server must be <Term id="digest">pinned by digest</Term>; that is checked when the server is added. A <Term id="network-policy">network policy</Term> limits who can connect to it.</>,
        <><b>Budgets.</b> Per group and per person, in requests per day or minute, or estimated dollars per day, week or month. Model provider keys stay inside Ambit.</>,
      ]}
      ctas={<><Link className="btn go" to="/docs/concepts">Read the concepts</Link><Link className="btn" to="/docs/budgets">Budgets docs</Link></>}
      figure={(
        <Shot name="tool-approval" w={2000} h={1320} url="console / MCP servers / github" cap={<><b>Tool approval.</b> With the guard on, a tool that changed since its last approval is hidden, and the console shows the change.</>}
          alt="Ambit console, the tools of an MCP server: create_issue is waiting for approval, and its input schema changed by six added lines." />
      )}
    >
      <Block alt mk="The problem" title="Two questions that one shared provider key cannot answer">
        <Problems items={[
          {who: 'The platform team that owns the cluster', q: '"A developer added an MCP server from the internet."',
            today: 'Unknown code runs with company tokens, and a tool can change its description later without anyone noticing.',
            ambit: 'When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly. An image server must be pinned by digest, checked when it is added, and a network policy limits who can connect to it. With the guard on, a changed tool is hidden until an admin approves it again. The guard is off in the bare Helm chart; ambit init proposes it on.'},
          {who: 'The security lead', q: '"Which models and tools may each team use?"',
            today: 'Every team uses the same provider key and the same tools, and nobody can say who may use what.',
            ambit: 'Rules from your identity provider\'s groups name the models and the tools a group may use. In enforcing mode, a call without a rule is refused, and the refusal is recorded when audit is on.'},
        ]} />
      </Block>

      <Block mk="How a call is checked" title="In enforcing mode, a call goes through only when a rule allows it and a budget has room.">
        <div className="how">
          <figure className="trace">
            <div className="wb"><span>what the gateway checks</span><span>Illustration</span></div>
            <div className="req">dana (group:sales) → model large-model</div>
            <ol>
              <li><i></i><span><b>Identify</b>The sign-in token is valid. Dana is in group:sales.</span><span className="r">known</span></li>
              <li><i className="x"></i><span><b>Allow</b>No access rule gives group:sales the model large-model.</span><span className="r x">refused</span></li>
              <li><i className="s"></i><span><b>Guard</b>Not reached.</span><span className="r s">skipped</span></li>
              <li><i></i><span><b>Audit</b>The refusal is recorded with the person and the model.</span><span className="r">recorded</span></li>
            </ol>
            <div className="out">→ 403 to the caller. The model provider never sees the call.</div>
            <figcaption>Illustration, not a screenshot. The names are invented.</figcaption>
          </figure>
          <Steps items={[
            <><b>Identify.</b> The gateway reads the sign-in token or the key and finds the person or the agent, and the groups.</>,
            <><b>Allow.</b> An access rule must allow the model, or the MCP server and the tool. Anything else is refused.</>,
            <><b>Budget.</b> When budgets are on, a budget limits the group and each person in it. When a limit is used up, the call is refused with HTTP 429 until the day, week, month or minute resets.</>,
            <><b>Guard.</b> When you turn on the guard, personal data in the result of an MCP tool is <Term id="masking">masked</Term> before the agent sees it.</>,
            <><b>Record.</b> The call is recorded, refusals too. See <Link to="/audit-trail">Audit trail</Link>.</>,
          ]} />
        </div>
      </Block>

      <Block alt mk="Ask for an MCP server" title="A requested MCP server needs an approver and a rule."
        lede={<>Anyone signed in can ask for an MCP server. When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly. The request stays as the record of who asked and who decided.</>}>
        <ol className="track">
          <li><b>1 · Ask</b><span>Anyone signed in to the console asks for a server: an image, or the address of a server that runs elsewhere. For an image server the digest pin is checked when the server is added, and a tag is refused, because a tag can later point to different code.</span></li>
          <li className="stp"><b>2 · Approve</b><span>A member of the approver group or an admin approves or denies it. Nobody approves their own request, admins included.</span></li>
          <li className="dn"><b>3 · Allow</b><span>An admin writes an access rule that gives a group the tools. Until then, nobody can call the server.</span></li>
          <li><b>4 · Changes</b><span>With the guard on, a tool whose description or schema changed is hidden until an admin approves it again. The guard is off in the bare Helm chart; <code>ambit init</code> proposes it on.</span></li>
        </ol>
        <p className="meas">Time that Ambit adds at the <Term id="median">median</Term>, measured on a <Term id="runner">GitHub-hosted runner</Term>: {p.modelMs ? <>{range(p.modelMs)} to a model call</> : null}{p.mcpMs ? <>, {range(p.mcpMs)} to an MCP tool call through the guard</> : null}. <Link to="/proven#added">How it is measured</Link></p>
      </Block>

      <Block id="mcp-protections" mk="Protections for an MCP server" title="Five protections, and what each one needs.">
        <TableBox label="The protections of an MCP server" head={['Protection', 'What it does', 'Needs, or does not cover']} rows={[
          ['A different approver', 'A person cannot approve their own request, admins included.', 'An admin can still add a server alone. That is recorded in Audit as added, with no approval.'],
          ['Digest pin', 'An image server must be pinned by digest.', 'It is checked when the server is added, and only for image servers. A server that runs elsewhere has no image.'],
          ['Network policy', 'Limits who can connect to the server\'s pod.', 'It does not limit where the server connects out. It acts only with a network plugin that enforces network policies.'],
          ['Tool pinning', 'A tool whose definition changed is hidden and refused until an admin approves it again.', <>It works only with the guard on (<code>protection.enabled</code>). The bare Helm chart has it off; <code>ambit init</code> proposes it on.</>],
          ['Argument limits', 'An access rule can limit the arguments of a tool call.', 'The guard checks them, so they work only with the guard on.'],
        ]} />
      </Block>

      <Block alt mk="Budgets" title="A budget counts per day, week or month, and per minute, for a group and for each person in it.">
        <TableBox label="How a budget counts" head={['Property', 'Detail']} rows={[
          ['What it counts', 'Requests, estimated dollars, or both. Whichever runs out first refuses the request.'],
          ['Also', 'Requests per minute, to stop bursts.'],
          ['When it resets', 'At midnight UTC for a day limit, the next Monday for a week limit, the next 1st for a month limit, and the next full minute for a per-minute limit.'],
          ['What a refusal is', 'HTTP 429.'],
          ['Where the counters are', 'In Valkey, behind the rate limit service. Every gateway replica shares them.'],
          ['What counts as a request', 'A model request that the gateway let through, whatever the model answered. A refused request is not counted toward a daily limit.'],
          ['Per-minute counting', 'A per-minute limit counts a request when it arrives, a refused one too. Daily request limits count after the answer.'],
          ['If the counter store is down', <>By default, requests pass uncounted (<code>limits.failureMode: FailOpen</code>). <code>FailClosed</code> refuses them.</>],
        ]} />
        <p className="tfoot">A cap can be passed: requests sent at the same moment can go over it, because each is checked before the others are counted. The counts are kept in Valkey, which the chart installs without persistence, so a restart of Valkey loses the counts of the current minute and day. Dollar amounts are estimates from list prices; cache, batch and contract prices are not applied, so the spend is usually a little higher than the invoice. <Link to="/docs/budgets">Budgets docs</Link></p>
      </Block>

      <Block mk="What it does not do" title="Read this before you rely on it.">
        <Limits items={[
          <><b>Budgets count model requests only.</b> MCP tool calls are not counted by any budget or limit.</>,
          <><b>Masking reads supported patterns in MCP results only.</b> JSON-RPC errors and notifications can carry unmasked data. Argument limits check the arguments of a tool call separately, and only with the guard on. <Link to="/docs/concepts#masking">Masking and its limits</Link></>,
          <><b>Budgets and the guard are off in the bare Helm chart.</b> They stay off until your values turn them on. The answers that <code>ambit init</code> proposes turn them on.</>,
          <><b>Dollar amounts are estimates.</b> A model without a price is refused for a group that has a dollar limit.</>,
          <><b>A network policy limits who can connect to an MCP server,</b> not where the server connects out. It acts only with a network plugin that enforces it.</>,
          <><b>Fewer model providers than LiteLLM:</b> 19 named providers, plus any server that speaks the OpenAI API.</>,
          <><b>An admin can add an MCP server alone.</b> It is recorded in Audit as added, with no approval.</>,
        ]} />
      </Block>

      <Block alt mk="Try it" title="Allow a model for one team in a few minutes.">
        <TryIt links={[
          {to: '/docs/quick-start', title: 'Quick start', text: <><code>ambit local up</code> starts a test install with a model, a rule and a first call.</>},
          {to: '/docs/guides/models-per-team', title: 'Different models for different teams', text: 'Allow engineering one model and sales another, and see the other call refused.'},
          {to: '/docs/guides/request-an-app', title: 'Ask for an MCP app and approve it', text: 'How a person asks, how an approver decides, and what Ambit records.'},
        ]} related={[{to: '/agent-control', label: 'Agent control'}, {to: '/audit-trail', label: 'Audit trail'}, {to: '/sign-in', label: 'Sign-in and offboarding'}, {to: '/proven', label: 'Ambit Proven'}]} />
      </Block>
    </FeaturePage>
  );
}
