// The questions and answers of the FAQ page (/faq). One source: the visible text and the FAQPage
// structured data are both made from this list, so they cannot differ (Google asks that markup matches the page).
// Answers use two marks: [text](address) for a link (an address that starts with / is a page of this site) and `code`.
// Update at each release: the answers that name "0.10.x" or the experimental features, and "Does Ambit store our prompts?".
// Rules for the text: each claim keeps its condition in the same sentence (audit is on by default; agents, the kill
// switch and the front door are experimental; numbers are measured on a test cluster); a claim about another product
// has a source link and a date; no "compliant" and no "certified".
// This file holds plain data and functions, with no JSX, so that the tests in site/scripts can load it with Node.

import {reportPath} from './ambit-proven.ts';

export type Item = {id: string; q: string; a: string[]};
export type Group = {id: string; title: string; items: Item[]};

export type ProvenLatency = {version: string; modelMs: {min: number; max: number} | null; mcpMs: {min: number; max: number} | null};

export function latencyAnswer(p: ProvenLatency): string {
  if (!p.modelMs || !p.mcpMs) throw new Error('the Ambit Proven report has no latency measurements');
  const ms = (r: {min: number; max: number}) => `${r.min.toFixed(1)} to ${r.max.toFixed(1)} ms`;
  return `A little. In the Ambit Proven report of ${p.version}, measured on a GitHub-hosted runner, Ambit added ${ms(p.modelMs)} at the median to a model call, and ${ms(p.mcpMs)} at the median to an MCP tool call through the guard. Real clusters differ: [the method](/docs/performance) shows how to measure it on yours.`;
}

export function faqGroups(p: ProvenLatency): Group[] {
  return [
  {id: 'basics', title: 'The basics', items: [
    {id: 'what-is-ambit', q: 'What is Ambit?', a: [
      'Ambit is an open-source AI gateway stack for enterprises, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (on by default) and a kill switch (experimental). It is alpha software under Apache-2.0.',
      'It is built on agentgateway and ToolHive and installs with two Helm charts, `ambit-crds` and `ambit`. [What is an MCP gateway?](/docs/mcp-gateway) explains the idea.']},
    {id: 'free', q: 'Is Ambit free?', a: [
      'Yes. Ambit is open source under Apache-2.0, including every feature. There is no paid edition. You run it on your own infrastructure, so you pay for that infrastructure.']},
    {id: 'kubernetes', q: 'Does it need Kubernetes?', a: [
      'Yes. Ambit runs only in a Kubernetes cluster and installs with Helm. To try it on a laptop, `ambit local up` creates a small kind cluster in Docker; you do not need kubectl or Helm for that.']},
    {id: 'providers', q: 'Which model providers does Ambit support?', a: [
      'Ambit has 19 named providers, among them OpenAI, Anthropic, Gemini, Azure OpenAI, Amazon Bedrock and Vertex AI, and it can use any server that speaks the OpenAI API. Azure OpenAI, Bedrock and Vertex AI are not yet tested with real cloud accounts. See [Model providers](/docs/providers).']},
  ]},
  {id: 'home', title: 'Common questions', items: [
    {id: 'vs-why-litellm', q: 'Why not just LiteLLM?', a: [
      'Use LiteLLM when your need is one API to many models, with spend per team. It is one container and PostgreSQL, supports more providers (140+) and sells support. Use Ambit when you need the whole stack around the gateway: MCP servers in your cluster, company sign-in, budgets, audit, and an owner and a stop (experimental) for each agent, all under Apache-2.0.',
      'In LiteLLM, SSO for more than 5 users, SCIM and admin-change audit logs need the Enterprise licence ([source](https://docs.litellm.ai/docs/enterprise), read 2026-12-17). You can use both: Ambit can send model calls to a LiteLLM server.']},
    {id: 'agent-setup', q: "Can't I have an AI agent set this up for me?", a: [
      'Yes: an AI agent can write a setup for a gateway, an MCP runtime, sign-in and audit in an afternoon. It cannot give you the checks: a security review of the joins, a load test, and tests of the joins between eight projects. Ambit does those once for every user and publishes what exists (advisories, measured latency, upgrade tests and, from 0.9.0, the Ambit Proven reports).',
      'You can also have your agent install Ambit: it is three documented commands, and `ambit check` shows whether the install worked.']},
    {id: 'know-parts', q: 'Do I need to know agentgateway and ToolHive?', a: [
      'Not to start: `ambit init` asks plain questions and writes the values for every part. When you want to, you can read everything: each part is a normal open-source project in your cluster, `kubectl get pods -n ambit-system` shows them, and the chart\'s values file lists every setting with a comment.']},
    {id: 'paid-edition', q: 'Is there a paid edition?', a: [
      'No. Every feature is Apache-2.0. There is also no paid support and no service-level agreement: you run Ambit in your cluster, and your team is responsible for that system. Ambit is alpha.']},
    {id: 'audit-default', q: 'Is the audit log on by default?', a: [
      'Yes. Audit is on by default, including in the bare Helm chart (`evidence.enabled: true`); `ambit init` proposes it on, and `ambit local up` turns it on. You can turn it off with `evidence.enabled: false`; `ambit check --production` fails while it is off. Delivery of records is best effort: records can be dropped under load.']},
    {id: 'vs-obot', q: 'How is Ambit different from Obot?', a: [
      'Both are open source and self-hosted, with an MCP gateway, an LLM gateway, SCIM (Okta, Entra and OneLogin for Obot) and an audit log. Obot is broader: hosted MCP servers, a catalog of 200+ servers and a hosted option. Its Community edition is free for up to 100 users; Cloud and Enterprise are paid. Ambit adds a stop for each agent (experimental) that is confirmed on every gateway, an offboarding export that counts recorded calls attributed to the person from five seconds after offboarding (audit is on by default), and has no paid edition. Source: [obot.ai](https://obot.ai/), [pricing](https://obot.ai/pricing/), read 2026-12-17.']},
    {id: 'versions', q: 'Which version of each part is in a release?', a: [
      `Each release pins every part: the chart names the agentgateway and ToolHive versions, and every other image is pinned by digest. The stack page lists the version of each part pinned in the charts of this build; the [Ambit Proven report of ${p.version}](${reportPath(p.version)}) lists each part in the release next to the newest upstream version.`]},
    {id: 'aembit', q: 'Is Ambit the same as Aembit?', a: [
      'No. Aembit is a separate commercial company for workload and AI agent identity. Ambit is an open-source project at ambitproject.dev.']},
  ]},
  {id: 'security', title: 'Security and control', items: [
    {id: 'control-tools', q: 'How do I control which MCP tools my AI agents can use?', a: [
      'In its default enforcing mode, Ambit denies models and tools: nothing is reachable until an access rule allows it, and a new agent has an empty scope, which means no tool. An admin chooses which tools of each MCP server a group may call. See [How to control which MCP tools an AI agent can use](/docs/guides/mcp-apps).']},
    {id: 'tool-tokens', q: 'Can Ambit lower the tokens my agents use?', a: [
      'It can: in the default enforcing mode, each person or agent (experimental) sees only the tools that a rule allows, and a client that sends every tool definition to the model then sends fewer input tokens. How much you save depends on your servers, your client and your model\'s price for cached tokens, and we have not measured it for Ambit\'s access rules; see [Cut AI agent token spend by limiting tools](/docs/use-cases/cut-agent-token-spend).']},
    {id: 'stop-agent', q: 'How do I stop an AI agent immediately?', a: [
      'The owner or an admin chooses Stop agent. Ambit starts to delete the agent\'s keys at once and shows Stopped only after every gateway has confirmed the stop, and a call already on its way can still be accepted until then. This is experimental: on a test cluster the first call was refused after 0.92 seconds (median) and the stop was confirmed after 8.3 seconds, yours will differ, and the documentation shows the slower cases.',
      'See [Agents: how to stop an AI agent and prove it stopped](/docs/agents#stopping-an-agent).']},
    {id: 'leaver', q: 'How do I revoke a leaver\'s AI agent keys?', a: [
      'When your identity provider deactivates a person over SCIM, Ambit ends their sessions and personal keys, revokes their app grants at each provider that has a revocation address, and stops the agents that act as them. Its export lists the calls accepted afterwards, from the audit records (audit is on by default), and an empty list is the good result. A revoked key is refused about 350 ms later (median, test cluster).',
      'See [How to revoke a leaver\'s AI agent keys](/docs/guides/someone-leaves).']},
    {id: 'record', q: 'Does Ambit record every call?', a: [
      'Audit is on by default. With audit on, every request that reaches a gateway is recorded, refusals included, with the person or agent who made it; it can be turned off with `evidence.enabled: false`. Delivery is best effort: records can be dropped under load, so a missing record does not prove that nothing happened. See [Audit](/docs/audit).']},
    {id: 'prompts', q: 'Does Ambit store our prompts?', a: [
      'Not by default. Ambit records metadata and token counts: who called what, when, and the result. An admin can turn on content capture (it is off by default) for a person, group, agent, server or model, for a set time. The text is masked and encrypted, admins can read it, every start, view and download is recorded, and the stored copy is deleted after 7 days unless you set a shorter or longer time (Helm sets the longest allowed). One admin can start capture alone, and the person is not told: see [Content capture](/docs/compliance#content-capture-opt-in) for the risk this accepts.']},
    {id: 'report', q: 'Does Ambit have a SOC 2 report, and how does it map to ISO 27001 and the EU AI Act?', a: [
      'No. Ambit has no SOC 2 report and no ISO certificate. The compliance page maps Ambit\'s features to SOC 2, ISO/IEC 27001 and EU AI Act controls, with your part for each. It is a mapping, not a certificate and not a report, and your own audit covers Ambit because it runs in your cluster. See [Compliance and audits](/docs/compliance).']},
    {id: 'owner', q: 'How do I give each AI agent an owner and an audit trail?', a: [
      'Create the agent in the console. It gets a named owner, its own key, and a scope of tools. With audit on (it is on by default), each call is recorded with the agent, its declared platform and its owner when the key was issued. Agents are experimental. See [Agents](/docs/agents).']},
  ]},
  {id: 'install', title: 'Install and connect', items: [
    {id: 'laptop', q: 'How do I try Ambit on a laptop?', a: [
      'Install the ambit CLI and run `ambit local up`. It creates a local kind cluster, installs Ambit for testing only, adds a model and an access rule, and makes a first call. It needs Docker with about 6 GB of memory and takes 3 to 20 minutes. See the [Quick start](/docs/quick-start).']},
    {id: 'cluster', q: 'How do I install Ambit on my cluster?', a: [
      'Install two Helm charts, `ambit-crds` and `ambit`, then connect your identity provider, which signs people in through Dex. Audit storage is ClickHouse and budget counters are in Valkey, inside the cluster or your own. See [Install on your cluster](/docs/install).']},
    {id: 'tools', q: 'Which coding tools work with Ambit?', a: [
      'Coding tools such as Claude Code, Cursor and Codex, and SDKs, call models and MCP servers through Ambit with a personal key or a company token. `ambit connect` writes their settings (for Cursor it prints the steps). See [Connect your coding agents](/docs/guides/coding-tools).']},
    {id: 'platforms', q: 'Does Ambit work with Claude.ai, Copilot Studio or Grok Bot?', a: [
      'The docs have setups for Grok Bot, Copilot Studio, AWS AgentCore, Cloudflare Agents and a shared Claude.ai team key, through the public front door, which is experimental; they are tested with the requests the platforms send, not yet with live accounts. See [How to connect hosted agents to your MCP gateway](/docs/front-door).']},
    {id: 'spend', q: 'How do I set spending limits per team?', a: [
      'When budgets are on (`limits.enabled`, off until you set it), create a Budget for an identity-provider group. It limits what the whole group and each person in it may use in model requests: requests per day or per minute, and estimated dollars per day, week or month, and refuses further requests with HTTP 429 until the limit resets (midnight UTC for a day limit, the next Monday for a week limit, the next 1st for a month limit, or the next minute for a per-minute limit); a request already in progress can take a dollar limit over its cap. The dollar figure is an estimate from token counts and a price list; a streamed answer that ends without token counts is charged an estimate of them. Set a per-minute limit next to a dollar limit. See [How to set per-team LLM spending limits](/docs/guides/spending-limits).']},
  ]},
  {id: 'compare', title: 'How Ambit compares', items: [
    {id: 'vs-agentgateway', q: 'How is it different from agentgateway?', a: [
      'Ambit is built on agentgateway. agentgateway moves the traffic and checks tokens. Ambit adds what a company needs around it: access rules from your identity provider, a console, agents with owners and scopes, per-person app sign-in, budgets, the audit log, and offboarding.',
      'On deny by default: agentgateway\'s tool access page says "By default, all tool access is allowed" and shows how to limit it with CEL rules ([source](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/), read on 2026-12-17). A stop is by hand: revoke the agent\'s JWT, lower its rate limit or scale the gateway to zero ([source](https://agentgateway.dev/blog/2026-02-21-kill-switch/), read on 2026-12-17); in the pages we read there is no agent owner or confirmation. "Not found" means the documentation we read does not show it, not that it cannot be built.']},
    {id: 'vs-litellm', q: 'How is it different from LiteLLM, and is it an open-source alternative?', a: [
      'LiteLLM is an older and wider AI gateway, and it is open source too, with an Enterprise tier. It lists 140+ model providers ([source](https://www.litellm.ai/), read on 2026-12-17), and its documentation says that SSO is free for up to 5 users while SCIM and the audit log of admin changes need Enterprise ([source](https://docs.litellm.ai/docs/enterprise), read on 2026-12-17). Ambit is narrower: it is built for Kubernetes, denies models and tools by default, keeps every feature under one open licence, and focuses on MCP tools, agents and evidence for auditors.',
      'The two can work together: Ambit can use a LiteLLM server as an OpenAI-compatible model backend.']},
    {id: 'toolhive', q: 'How does Ambit work with ToolHive?', a: [
      'ToolHive is part of Ambit. When an admin approves an MCP server that someone asked for as a container image pinned by digest, ToolHive runs it as its own container in your cluster, and only Ambit can reach it. The app presets (GitHub, Slack and others) connect to the vendors\' hosted servers instead. See [Ask for an MCP app and approve it](/docs/guides/request-an-app).']},
  ]},
  {id: 'limits', title: 'Limits and status', items: [
    {id: 'experimental', q: 'What is experimental?', a: [
      'In 0.11.x: agents, the public front door for hosted platforms, OAuth sign-in, the injection guard and the Sessions API. They may change in a later release, with a note in the upgrade guide. They do not change without a note inside 0.11.x. The rest of Ambit is alpha: the API is `v1alpha1`.']},
    {id: 'latency', q: 'Does Ambit slow down calls?', a: [
      latencyAnswer(p)]},
    {id: 'not-use', q: 'When should I not use Ambit?', a: [
      'Do not use Ambit if you need a hosted service, if you do not run Kubernetes, if you need a stable API today (the API is `v1alpha1` and can change between releases), or if one plain proxy for a single team or one provider is enough. Ambit also does not confine what an agent does on a machine; use a sandbox for that. See [What is an MCP gateway?](/docs/mcp-gateway#where-ambit-does-not-fit).']},
  ]},
  ];
}

export const ITEMS = (p: ProvenLatency): Item[] => faqGroups(p).flatMap((g) => g.items);

// The marks of an answer as parts: {text} | {text, href} | {text, code}. The page turns them into elements.
export type Part = {text: string; href?: string; code?: boolean};
export function parts(answer: string): Part[] {
  const out: Part[] = [];
  const re = /\[([^\]]+)\]\(([^)]+)\)|`([^`]+)`/g;
  let at = 0;
  for (const m of answer.matchAll(re)) {
    if (m.index > at) out.push({text: answer.slice(at, m.index)});
    out.push(m[3] !== undefined ? {text: m[3], code: true} : {text: m[1], href: m[2]});
    at = m.index + m[0].length;
  }
  if (at < answer.length) out.push({text: answer.slice(at)});
  return out;
}

// The same answer as plain text, for the structured data.
export const plain = (answer: string): string => parts(answer).map((p) => p.text).join('');

export function faqJsonLd(site: string, p: ProvenLatency): object {
  return {
    '@context': 'https://schema.org',
    '@type': 'FAQPage',
    '@id': `${site}/faq#faq`,
    url: `${site}/faq`,
    name: 'Ambit (ambitproject.dev): questions and answers',
    mainEntity: ITEMS(p).map((i) => ({
      '@type': 'Question',
      name: i.q,
      acceptedAnswer: {'@type': 'Answer', text: i.a.map(plain).join(' ')},
    })),
  };
}
