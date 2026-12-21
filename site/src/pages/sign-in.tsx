import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import FeaturePage from '../components/site/FeaturePage';
import {Block, Limits, Problems, Shot, TableBox, TryIt, useReleaseLine} from '../components/site/blocks';
import {Term} from '../components/terms/Term.ts';

export default function SignIn(): ReactNode {
  const line = useReleaseLine();
  return (
    <FeaturePage
      title="Sign-in and offboarding: company login, leavers lose access"
      description="People sign in to Ambit with the company account through Dex. When the identity provider deactivates someone over SCIM, their sessions, keys and agents end."
      name="Sign-in and offboarding"
      group="Features"
      h1="People sign in with the company account. When one leaves, access ends."
      lede={<>Ambit uses your <Term id="idp">identity provider</Term> through <Term id="dex">Dex</Term>, so people sign in with the account they already have. That sign-in becomes personal keys and agent keys. When the identity provider deactivates someone, their access ends in every part of Ambit.</>}
      points={[
        <><b>Company sign-in through Dex.</b> OIDC, SAML, LDAP or GitHub. The groups from your identity provider decide the console roles and the access rules.</>,
        <><b>A key for each person and each agent.</b> Shown once, with an end date, and limited to source address ranges if you want.</>,
        <><b>One address, one account.</b> The first sign-in with an email address records the account at your identity provider and gives the address a person ID. A sign-in with another account of the same address is refused until an admin decides.</>,
        <><b>Offboarding by <Term id="scim">SCIM</Term>.</b> One deactivation ends the person's sessions and keys, revokes app grants where the vendor allows it, and stops the agents that act as them.</>,
      ]}
      ctas={<><Link className="btn go" to="/docs/offboarding">Read the Offboarding docs</Link><Link className="btn" to="/docs/quick-start">Try it on your laptop</Link></>}
      figure={(
        <Shot dir="console-pair" name="offboarding-held" w={1280} h={900} url="console / Settings / Offboarding" cap={<><b>Offboarding.</b> The SCIM address and token for your identity provider, and the addresses that are held until an admin decides.</>}
          alt="Ambit console, Settings, Offboarding: two held addresses with a Review button each, the SCIM base URL and a button to show the bearer token." />
      )}
    >
      <Block alt mk="The problem" title="Two questions that a disabled account does not answer">
        <Problems items={[
          {who: 'IT and the auditor, at every departure', q: '"A person left. Do their keys and agents still work?"',
            today: 'The account is disabled. API keys, app grants and the person\'s agents keep working.',
            ambit: 'One SCIM deactivation ends their sessions and keys, stops their person-mode agents, gives itself-mode agents a configurable orphan period (7 days by default) to move or stop, and revokes app grants where the vendor allows it.'},
          {who: 'The security lead', q: '"The address was reused. Does the new person get the old keys?"',
            today: 'An email address is the only link between a person and their keys.',
            ambit: 'Keys, agents and app connections belong to the person ID that the first sign-in gave the address. A sign-in with another account of the same address is refused, and the address is held until an admin decides.'},
        ]} />
      </Block>

      <Block mk="How it works" title="The identity provider says who a person is. Ambit turns that into keys.">
        <ol className="chain">
          <li><b>Your identity provider</b><span>Holds the company accounts and the groups. You bring it, for example Okta, Microsoft Entra ID or Google Workspace.</span></li>
          <li><b>Dex</b><span>Connects Ambit to it over OIDC, SAML, LDAP or GitHub.</span></li>
          <li><b>Ambit</b><span>Turns the sign-in into personal keys and agent keys, and the groups into console roles and access rules.</span></li>
          <li><b>Gateway</b><span>Checks the key on every model and MCP call.</span></li>
        </ol>
      </Block>

      <Block alt mk="When a person leaves" title="One deactivation, and then every part follows."
        lede="Your identity provider tells Ambit over SCIM that the person was deactivated. Ambit does the rest, and records what each vendor answered.">
        <ol className="track">
          <li><b>1 · Deactivate</b><span>In your identity provider, turn on "Deactivate users" for the SCIM app that points at Ambit.</span></li>
          <li className="stp"><b>2 · Sessions and keys end</b><span>The person's console sessions end and their keys are refused at the gateway. A revoked key was refused about 350 ms later (median of 20 runs on a test cluster).</span></li>
          <li className="dn"><b>3 · Agents follow</b><span>Person-mode agents stop. Itself-mode agents are marked orphaned and stop after the orphan period if nobody moves them.</span></li>
          <li><b>4 · Check the record</b><span>With the audit trail on, the offboarding export counts the calls of the person that were recorded and that the gateway accepted from five seconds after the offboarding. The number should be 0; a call that was not recorded is not counted.</span></li>
        </ol>
      </Block>

      <Block mk="App grants" title="Ambit asks each vendor to revoke. Some vendors cannot be asked.">
        <TableBox label="App grants by vendor" head={['Vendor', 'What Ambit can do', 'Tokens already issued']} rows={[
          ['Google Workspace', 'Revokes the grant with a standard request.', 'Revoked at once, with the paired token.'],
          ['GitHub', 'Deletes the whole grant.', 'Removed with the grant.'],
          ['Slack', 'Revokes the token.', 'Revoked at once.'],
          ['HubSpot', 'Deletes the refresh token.', 'Access tokens stay valid for up to 30 minutes.'],
          ['Microsoft 365 and Entra ID', 'Nothing: the vendor has no revocation endpoint for apps.', 'Valid until they expire, about 1 hour.'],
          ['Atlassian', 'Nothing: only the user can remove the app.', 'Valid until they expire.'],
        ]} />
        <p className="tfoot">The request formats come from each vendor's documentation and are not tested against the real vendors. <Link to="/docs/offboarding">All vendors and the answers Ambit records</Link></p>
      </Block>

      <Block alt mk="What it does not do" title="Read this before you rely on it.">
        <Limits items={[
          <><b>Ambit learns about a leaver from your identity provider.</b> Without SCIM, a personal key ends at its end date, or when its owner has not signed in for the set number of days.</>,
          <><b>A vendor token that was already issued can work until it expires</b> where the vendor has no way to revoke it.</>,
          <><b>Itself-mode agents are not stopped at once.</b> They keep working for the orphan period, 7 days by default, so that an admin can move them.</>,
          <><b>OAuth sign-in for hosted AI platforms is <Term id="experimental">experimental</Term> in {line}.</b> It is off unless you turn it on, and it needs a PostgreSQL that you run.</>,
          <><b>Ambit is not an identity provider.</b> You bring Okta, Microsoft Entra ID, Google Workspace or another one, and Ambit uses it through Dex.</>,
          <><b>Hosted platforms are not yet tested with live accounts.</b> Their setups are tested with the request shapes that the platforms send.</>,
        ]} />
      </Block>

      <Block mk="Try it" title="Sign in, make a key, and revoke it.">
        <TryIt links={[
          {to: '/docs/quick-start', title: 'Quick start', text: <><code>ambit local up</code> starts a test install and signs you in as an admin.</>},
          {to: '/docs/guides/someone-leaves', title: 'Someone leaves', text: 'Deactivate a person and see their keys and agents end.'},
          {to: '/docs/api-keys', title: 'Personal API keys', text: 'How a key is made, how the gateway checks it, and how it ends.'},
        ]} related={[{to: '/agent-control', label: 'Agent control'}, {to: '/access', label: 'Models, tools and budgets'}, {to: '/audit-trail', label: 'Audit trail'}, {to: '/docs/compliance', label: 'Compliance mapping'}]} />
      </Block>
    </FeaturePage>
  );
}
