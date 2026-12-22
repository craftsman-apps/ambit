import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import FeaturePage from '../components/site/FeaturePage';
import {Block, Limits, TryIt, useReleaseLine} from '../components/site/blocks';
import {Term} from '../components/terms/Term.ts';

const CONTROLS: {h: string; text: ReactNode; to: string; link: string}[] = [
  {h: 'Denied unless allowed', text: 'In enforcing mode, access is denied unless a rule allows it. A new agent has no tools. In audit-only mode, requests pass and are recorded as would-be refused.', to: '/docs/concepts', link: 'concepts'},
  {h: 'Self-hosted', text: 'Runs only in your Kubernetes cluster. There is no hosted service.', to: '/docs/install', link: 'install'},
  {h: 'Provider keys', text: 'Model provider keys stay inside Ambit. People and agents use their own Ambit keys instead.', to: '/docs/providers', link: 'providers'},
  {h: 'Own keys', text: 'A key per person and per agent, shown once, with an end date and optional source ranges.', to: '/docs/api-keys', link: 'api keys'},
  {h: 'Audit', text: 'Every request that reaches a gateway is recorded, refusals included. The audit trail is on by default (set evidence.enabled: false to turn it off), and delivery is best effort. No content is stored unless an admin turns on capture (off by default), for one scope and one time window.', to: '/docs/compliance', link: 'compliance'},
  {h: 'Offboarding', text: 'SCIM deactivation ends sessions and keys, revokes app grants where the vendor allows it, and stops person-mode agents (itself-mode agents get a configurable orphan period, seven days by default). A revoked key is refused about 350 ms later (median).', to: '/docs/offboarding', link: 'offboarding'},
  {h: 'Supply chain', text: 'The Ambit console image is signed with cosign (keyless). CLI archives carry build attestations you can verify.', to: '/docs/compliance', link: 'verify'},
  {h: 'Stop with proof', text: 'A stop is shown as done only after every gateway confirmed it. Limits are measured and published.', to: '/docs/agents#stopping-an-agent', link: 'agents'},
];

export default function Security(): ReactNode {
  const line = useReleaseLine();
  return (
    <FeaturePage
      title="Ambit security and status: what it does and does not do"
      description="Ambit's alpha and experimental status, the eight controls a security review asks for, how to verify a release, and how to report a vulnerability."
      name="Security and status"
      h1="Written for the security review."
      lede="What Ambit does, and what it does not do yet. You can check each line in the docs or in the code."
      points={[
        <><b>Open code.</b> Ambit is Apache-2.0, in one repository, and every project it is built on is open source.</>,
        <><b>Dated releases</b> with a changelog and upgrade notes for each version.</>,
        <><b>Private vulnerability reports,</b> as described in SECURITY.md.</>,
        <><b>A compliance mapping</b> to SOC 2, ISO/IEC 27001 and the EU AI Act controls, with "your part" for each.</>,
      ]}
      ctas={<><Link className="btn go" to="/docs/compliance">Compliance mapping</Link><Link className="btn" to="/proven">Ambit Proven</Link></>}
    >
      <Block alt mk="Honest status" title="Alpha. Read this before you rely on it.">
        <Limits items={[
          <><b><Term id="alpha">Alpha.</Term></b> The API is <code>v1alpha1</code> and can change between releases.</>,
          <><b><Term id="experimental">Experimental</Term> in {line}:</b> agents, the public front door, OAuth sign-in, the injection guard and the Sessions API. They may change in a later release, with an upgrade note.</>,
          <><b>No SOC 2 report or ISO certificate,</b> and none planned now. Ambit runs in your cluster, so your audit covers it.</>,
          <><b>Hosted platforms are not yet tested with live accounts.</b> Their setups are tested with the request shapes that the platforms send.</>,
        ]} />
        <p className="tfoot"><a href="https://github.com/craftsman-apps/ambit#status-alpha">Full status: what is tested and what is not</a></p>
      </Block>

      <Block mk="The eight controls" title="What a security review asks for, and where to check it.">
        <div className="ctls">
          {CONTROLS.map((c) => (
            <div className="ctl" key={c.h}><span className="h"><i className="lamp"></i>{c.h}</span><p>{c.text}</p><Link to={c.to}>{c.link}</Link></div>
          ))}
        </div>
      </Block>

      <Block alt mk="Verify a release" title="Check that a file is the one that Ambit's release workflow built."
        lede={<>The CLI archives, the console image and both Helm charts have build <Term id="provenance">provenance</Term>, and the console image and the charts are signed with <Term id="cosign">cosign</Term>. The Ambit Proven report shows the result of these checks for a release.</>}>
        <figure className="nterm" aria-label="Verify a CLI archive">
          <div className="bar"><span>verify a CLI archive</span></div>
          <pre><span className="p">$</span>{' gh attestation verify ambit_linux_amd64.tar.gz --repo craftsman-apps/ambit'}</pre>
        </figure>
        <p className="tfoot"><Link to="/docs/compliance">How to verify the image, the charts and the other files</Link> · <Link to="/proven#sigstore">Sigstore signatures in the Ambit Proven report</Link></p>
      </Block>

      <Block mk="Report a problem" title="Report a vulnerability in private.">
        <Limits items={[
          <><b>Private reports.</b> Use the <a href="https://github.com/craftsman-apps/ambit/security/policy">security policy</a> on GitHub. Do not open a public issue for a vulnerability.</>,
          <><b>Published advisories.</b> <a href="https://github.com/craftsman-apps/ambit/security/advisories">Security advisories</a> have been published since 2026-12-07, each with the version that fixes it.</>,
          <><b>A security review of every change</b> before it is merged. The reports are private; the result is the published advisories.</>,
        ]} />
      </Block>

      <Block alt mk="Try it" title="Read the proof, then run it yourself.">
        <TryIt links={[
          {to: '/proven', title: 'Ambit Proven', text: 'Every check explained, with the tool and the result of each report.'},
          {to: '/docs/compliance', title: 'Compliance mapping', text: 'SOC 2, ISO/IEC 27001 and the EU AI Act, with your part for each control.'},
          {to: '/docs/attack-tests', title: 'Attack tests', text: 'The attack tests, and the OWASP and MITRE ATLAS items that they map to.'},
        ]} related={[{to: '/stack', label: 'The stack'}, {to: '/compare', label: 'Compare'}, {to: '/agent-control', label: 'Agent control'}, {to: '/audit-trail', label: 'Audit trail'}]} />
      </Block>
    </FeaturePage>
  );
}
