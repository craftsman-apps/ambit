import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import FeaturePage from '../components/site/FeaturePage';
import {Block} from '../components/site/blocks';

// The comparison was read from each project's own pages on the date named under each table. Update the date and the cells together.
export default function Compare(): ReactNode {
  const {version} = useDocusaurusContext().siteConfig.customFields as {version: string};
  return (
    <FeaturePage
      title="Compare Ambit with LiteLLM, agentgateway, ToolHive and Obot"
      description="Where Ambit fits next to the parts, the stacks and the cloud gateways: where each runs, can you read it, what it covers, its licence, and what Ambit lacks."
      name="Compare"
      h1="A part, a stack, or a cloud service."
      lede="Many good projects solve one layer. Two projects ship the stack. The cloud vendors run a gateway for you. The difference is where it runs and whether you can read and change it."
    >
      <Block alt mk="When you do not need Ambit" title="Pick the simpler tool when it is enough.">
                      <div className="fit" style={{marginTop: 26}}><b>When you do not need Ambit.</b> If you need only one API for many models, <b>LiteLLM is simpler</b>: one container and PostgreSQL. If you want a hosted service, Cloudflare and AWS run a gateway for you, but you cannot read or change it. If you do not run Kubernetes, Ambit is not for you yet.</div>
      </Block>
      <Block mk="Where Ambit fits" title="The parts, the stacks and the cloud gateways, side by side.">
                  <div className="tbox wide" tabIndex={0} role="region" aria-label="Comparison of the parts, stacks and cloud gateways">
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
                  <div className="tbox wide" tabIndex={0} role="region" aria-label="Comparison of agent controls in Ambit, LiteLLM, agentgateway and Obot">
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
                          <td className="am"><span className="v yes">Yes</span>In enforcing mode, models and tools are denied until a rule allows them; audit-only mode records instead</td>
                          <td><span className="v no">No</span>Leave a virtual key's models empty to add no key-level limit; team and managed-agent allow lists still apply</td>
                          <td><span className="v no">No</span>"By default, all tool access is allowed"</td>
                          <td><span className="v part">Not verified</span></td></tr>
                        <tr><th scope="row">MCP server approval and tool pinning</th>
                          <td className="am"><span className="v yes">Yes</span>Image servers pinned by digest when added, a request needs a different person to approve it and nobody approves their own (an admin can still add a server directly), a network policy limits who connects, changed tools hidden and argument limits checked only when the guard is on (off in the bare chart)</td>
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
                  <p className="tfoot">Compared on 2026-12-17, from public docs. Sources per row: <a href="https://docs.litellm.ai/docs/a2a_kill_switch">LiteLLM kill switch</a>, <a href="https://docs.litellm.ai/docs/proxy/agent_identity/best_practices">LiteLLM Agent Identity</a>, <a href="https://agentgateway.dev/blog/2026-02-21-kill-switch/">agentgateway kill-switch blog</a>, <a href="https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/">agentgateway tool access</a>, <a href="https://obot.ai/pricing/">Obot pricing</a>. "Not found" means the pages we read do not show it, not that it cannot be built. Detailed pages: <Link to="/docs/compare/litellm">Ambit vs LiteLLM</Link>, <Link to="/docs/compare/agentgateway">Ambit and agentgateway</Link>, <Link to="/docs/compare/toolhive">Ambit and ToolHive</Link>.</p>
      </Block>
    </FeaturePage>
  );
}
