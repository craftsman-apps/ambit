import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import FeaturePage from '../components/site/FeaturePage';
import {Block, Limits, Problems, Shot, TableBox, TryIt, useReleaseLine} from '../components/site/blocks';
import {Term} from '../components/terms/Term.ts';

export default function AuditTrail(): ReactNode {
  const line = useReleaseLine();
  return (
    <FeaturePage
      title="Audit trail: every AI call recorded, no prompts stored"
      description="Ambit records every request that reaches a gateway, refusals too. It stores no prompt or answer unless an admin opens a capture window for one scope and time."
      name="Audit trail"
      group="Features"
      tags={<span className="ptag off">on by default</span>}
      h1="Know what each agent did, without storing what it said."
      lede={<>The <Term id="audit-trail">audit trail</Term> records who called which model or tool, when, and with what result. It is on by default. It stores no prompt, answer or tool content unless an admin opens a capture window.</>}
      points={[
        <><b>Every request that reaches a gateway is recorded when audit is on,</b> refusals too, with the person or agent (when the credential is valid) and the owner. Delivery is best effort.</>,
        <><b>No content by default.</b> An admin can open a capture window for one scope and one time. The text is masked, encrypted and deleted after 7 days by default.</>,
        <><b>Sessions and replay.</b> The calls of one person or agent, grouped, with each step in time order and the refused and failed steps marked.</>,
        <><b>Evidence files and a copy for your <Term id="siem">SIEM</Term>.</b> ZIP files for an access review or offboarding, and the audit records over <Term id="otlp">OTLP</Term> to your own collector.</>,
      ]}
      ctas={<><Link className="btn go" to="/docs/audit">Read the Audit docs</Link><Link className="btn" to="/docs/quick-start">Try it on your laptop</Link></>}
      figure={(
        <Shot name="audit-refused" w={2000} h={1320} url="console / Evidence / Audit" cap={<><b>Audit.</b> Refused calls are recorded too, and the call panel says why each one was refused.</>}
          alt="Ambit console, Audit page: the panel of a call that was refused with 403, with the line Why refused: No access rule lets this person use the model, server or tool." />
      )}
    >
      <Block alt mk="The problem" title="Two questions that a tracing tool alone cannot answer">
        <Problems items={[
          {who: 'The auditor, then the privacy officer', q: '"What did the agent do? And do you store our prompts?"',
            today: 'Either nothing is recorded, or a tracing tool stores every prompt and answer for everyone.',
            ambit: 'Every request that reaches a gateway is recorded when audit is on, refusals included; delivery is best effort. No content is stored unless an admin opens a capture window for one scope and one time: masked, encrypted, deleted after 7 days by default, and every view is recorded.'},
          {who: 'Security operations, after an incident', q: '"Show me every call this agent made, and for whom."',
            today: 'The calls are spread over the logs of the gateway, the tools and the identity provider, and a shared account hides who acted.',
            ambit: 'Audit names the agent, its owner when the key was issued and its owner now. It filters by person, agent, model, tool, outcome and the reason for a refusal.'},
        ]} />
      </Block>

      <Block mk="How it works" title="The gateway writes a record for each request. You read it in the console or in your SIEM.">
        <ol className="chain">
          <li><b>Gateway</b><span>Writes an access record for each request that reaches it, refusals too.</span></li>
          <li><b>OpenTelemetry Collector</b><span>Carries the records. It can also send a copy over OTLP to your own collector.</span></li>
          <li><b>ClickHouse</b><span>Stores them. You can use your own ClickHouse instead.</span></li>
          <li><b>Console</b><span>Audit, Sessions, Usage and the evidence files read the stored records.</span></li>
        </ol>
      </Block>

      <Block alt mk="Read what happened" title="From one refused call to the whole session, and the evidence file.">
        <ol className="track">
          <li><b>1 · Search Audit</b><span>Filter by person, agent, model, MCP server, tool, outcome or the reason a call was refused. Press Search with no filter to list all calls of a period.</span></li>
          <li className="stp"><b>2 · Open a call</b><span>The panel says who made it, what it asked for, the status, and why the gateway or the guard refused it.</span></li>
          <li className="dn"><b>3 · Open the session</b><span>Sessions groups the calls of one person or agent. A replay shows each step in time order.</span></li>
          <li><b>4 · Export evidence</b><span>Admins download ZIP files for an access review, for offboarding, or the audit log of a period.</span></li>
        </ol>
        <div className="pair">
          <Shot dir="console" name="sessions-cards" w={967} h={685} url="console / Evidence / Sessions" cap={<><b>Sessions.</b> The calls of one person or agent, grouped, with the outcome of each session.</>}
            alt="Ambit console, Sessions: a list of sessions as cards, each with the person or agent, the time, the number of steps, the outcome and the tokens." />
          <Shot dir="console" name="capture" w={1280} h={1900} url="console / Settings / Content capture" cap={<><b>Content capture.</b> Off by default. A window has one scope and one end time, and the form says what is stored before you start it.</>}
            alt="Ambit console, Settings, Content capture: the status line, the list of capture windows, and the form to start a window with the expected reach and what is stored." />
        </div>
      </Block>

      <Block mk="What is stored" title="Records by default. Content only when an admin opens a window.">
        <TableBox label="What the audit trail stores" head={['What', 'Stored?', 'Who can read it']} rows={[
          ['A record of each request: person or agent, owner, model or tool, status, reason', 'Yes, when audit is on. It is on by default.', 'Admins, on the Audit page and in evidence files.'],
          ['The prompt, the answer, the arguments and the result of a tool', 'No.', '–'],
          ['The text of calls in a capture window', 'Only for the scope and the time of the window. Masked, encrypted, deleted after 7 days by default.', 'Admins, after a fresh sign-in. Every view is recorded in Audit.'],
          ['A copy of the audit records', 'Only when you set it up. It goes over OTLP to your own collector.', 'Your SIEM.'],
        ]} />
        <p className="tfoot">A capture window has one scope: a person, a group, an agent, an MCP server or a model. <Link to="/docs/guides/content-capture">Content capture guide</Link></p>
      </Block>

      <Block alt mk="What it does not do" title="Read this before you rely on it.">
        <Limits items={[
          <><b>Delivery is best effort.</b> A record can be lost when a part stops. The Ambit Proven report counts the records lost when each part is stopped under load. <Link to="/proven#restarts">Pods stopped under load</Link></>,
          <><b>Only requests that reach a gateway are recorded.</b> A call that never arrives at a gateway is not in the trail.</>,
          <><b>The caller is named only when the credential was valid.</b> A call with an invalid key is recorded without a person.</>,
          <><b>You can turn it off.</b> Set <code>evidence.enabled: false</code>. Then the Audit page, the evidence files and the stop and offboarding counts have nothing to read.</>,
          <><b><Term id="experimental">Experimental</Term> in {line}:</b> the Sessions API. It may change in a later release, with an upgrade note.</>,
          <><b>It is not a certificate.</b> The compliance mapping shows which controls the trail supports, and which part is yours.</>,
        ]} />
      </Block>

      <Block mk="Try it" title="Make a call, refuse a call, and find both in Audit.">
        <TryIt links={[
          {to: '/docs/quick-start', title: 'Quick start', text: <><code>ambit local up</code> starts a test install with a model, a rule and a first call.</>},
          {to: '/docs/audit', title: 'Audit', text: 'Search, the call panel, why a call was refused, and the API.'},
          {to: '/docs/guides/access-review', title: 'Access review', text: 'Download the evidence ZIP for an access review.'},
        ]} related={[{to: '/agent-control', label: 'Agent control'}, {to: '/access', label: 'Models, tools and budgets'}, {to: '/sign-in', label: 'Sign-in and offboarding'}, {to: '/docs/compliance', label: 'Compliance mapping'}]} />
      </Block>
    </FeaturePage>
  );
}
