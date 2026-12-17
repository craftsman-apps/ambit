---
title: "An AI gateway is seven jobs, not one product"
description: "A company AI gateway needs seven jobs done: traffic, MCP servers, sign-in, budgets, audit, guards and cluster policy. Here are the open-source choices for each, and the joins between them."
date: 2026-12-14
authors: [ambit]
tags: [stack]
image: /img/blog/an-ai-gateway-is-seven-jobs.png
slug: /an-ai-gateway-is-seven-jobs
---

**Short answer.** When a company asks "which AI gateway?", it is asking for seven jobs: traffic, MCP servers, sign-in, budgets, audit, guards and cluster policy. Open-source projects do each job well; the difficult part is making them agree with each other, and testing that they still agree after every upgrade.

The Kubernetes AI Gateway Working Group says the same in its own way. In its announcement of 2026-03-09 it describes an AI gateway as network infrastructure that enforces policy on AI traffic, "rather than defining a distinct product category" ([Kubernetes blog](https://kubernetes.io/blog/2026/03/09/announcing-ai-gateway-wg/), read 2026-12-17). This essay is written by the Ambit project, which builds one stack of this kind. We name other choices for every job and say where they are stronger.

## The seven jobs

| # | Job | Open-source choices (licence, read 2026-12-17) | What Ambit 0.8.0 uses |
|---|---|---|---|
| 1 | **Traffic.** Accept model, MCP and agent calls, check the caller, route, apply limits | [agentgateway](https://github.com/agentgateway/agentgateway) (Apache-2.0); [LiteLLM](https://github.com/BerriAI/litellm) (MIT, except its enterprise directory) | agentgateway |
| 2 | **MCP servers.** Run the tool servers a company adds, so that only the gateway reaches them | [ToolHive](https://github.com/stacklok/toolhive) (Apache-2.0); [Obot](https://github.com/obot-platform/obot) (MIT) | ToolHive |
| 3 | **Sign-in.** Turn the company's accounts and groups into something the gateway can check | [Dex](https://github.com/dexidp/dex) (Apache-2.0); [Keycloak](https://github.com/keycloak/keycloak) (Apache-2.0) | Dex |
| 4 | **Budgets.** Count requests and spend per person and group, shared by every gateway replica | [envoyproxy/ratelimit](https://github.com/envoyproxy/ratelimit) (Apache-2.0) with [Valkey](https://github.com/valkey-io/valkey) (BSD-3-Clause); LiteLLM has budgets built in | envoyproxy/ratelimit and Valkey |
| 5 | **Audit.** Record every call, refusals included, with who and why | [OpenTelemetry Collector](https://github.com/open-telemetry/opentelemetry-collector-contrib) (Apache-2.0) with [ClickHouse](https://github.com/ClickHouse/ClickHouse) (Apache-2.0) | Both |
| 6 | **Guards.** Mask personal data, refuse unwanted prompts, catch injected instructions in tool results | [Presidio](https://github.com/data-privacy-stack/presidio) (MIT); [LLM Guard](https://github.com/protectai/llm-guard) (MIT) | Ambit's own guard |
| 7 | **Cluster policy.** Keep the parts apart: network rules, admission rules, secrets | Kubernetes NetworkPolicy, which acts only with a network plugin that enforces it ([Kubernetes docs](https://kubernetes.io/docs/concepts/services-networking/network-policies/)), for example [Cilium](https://github.com/cilium/cilium) (Apache-2.0); [Kyverno](https://github.com/kyverno/kyverno) (Apache-2.0) | Policies in the Helm chart |

Some projects cover more than one row. LiteLLM's open-source gateway lists virtual keys, budgets, rate limits, spend tracking, guardrails and an MCP gateway ([LiteLLM Enterprise page](https://docs.litellm.ai/docs/enterprise), read 2026-12-17). Obot lists an MCP gateway, an LLM gateway and an audit trail in every edition ([Obot pricing](https://obot.ai/pricing), read 2026-12-17), and budgets in dollars, tokens or requests ([Obot home page](https://obot.ai/), read 2026-12-17); its unified LLM gateway came in v0.28 ([Obot v0.28.0](https://obot.ai/blog/obot-platform-v0-28-0-release), read 2026-12-17). If your need is one of these, one project may be enough. [A part or a stack](/blog/a-part-or-a-stack) compares them.

## The joins

A join is the place where one job must agree with another. No single project owns a join. These are the ones we think matter most, what breaks without each, and a test that works on any stack.

| Join | What breaks without it | Test |
|---|---|---|
| Sign-in → keys | Shared service accounts; nobody can say for whom a call was made | Create a key; the audit record must name the person, or the agent and its owner |
| Keys → allowed models and tools | A new key reaches everything | Call a model and a tool with a new key: both must be refused |
| Keys → budgets | One key spends the month's budget | Send calls over a small budget through two replicas: the refusal must come at the limit |
| Refusals → audit | The refused calls, which an auditor asks about first, are missing | Make one refusal of each kind and count the records ([Every refusal, recorded](/blog/every-refusal-recorded)) |
| Offboarding → every part | The account is disabled, but keys and agents keep working | Deactivate a test person while a script calls with their key; count the calls accepted afterwards (it should be 0) |
| New MCP server → review and network rule | Unknown code runs with company tokens and can reach other servers | From one server pod, try to reach another server pod and the budget counters |
| Upgrade → all parts | A small change in one part breaks a join without notice | Upgrade one part under traffic, run every test above, roll back |

Defaults are part of the first test. agentgateway's documentation says "By default, all tool access is allowed" until you write a policy ([agentgateway docs](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/), read 2026-12-17). LiteLLM's key form, as shown on its home page, says "Leave empty to allow access to all models" ([litellm.ai](https://www.litellm.ai/), read 2026-12-17). An empty model list on a virtual key adds no key-level limit; team restrictions still apply ([LiteLLM model access](https://docs.litellm.ai/docs/proxy/access_management/llm), read 2026-12-17), and managed-agent permissions apply to managed calls through Agent Identity ([Agent Identity](https://docs.litellm.ai/docs/proxy/agent_identity/overview), read 2026-12-17). Both are reasonable choices for a single gateway that you configure yourself. In a stack, the join must say what a new key may reach before anyone writes a rule. In Ambit, a new key or agent reaches nothing until an access rule names it.

## Three ways to get the stack

| | Build and join it yourself | Install a stack that joins it | Use a hosted gateway |
|---|---|---|---|
| Examples | Any choice per row above | Ambit; Obot | AWS Bedrock AgentCore Gateway; Cloudflare AI Gateway |
| Where it runs | Your cluster | Your cluster (Obot also offers hosting) | The vendor's cloud |
| Can you read and change it | Yes | Yes | No: you configure it |
| Who tests the joins and follows each part's releases | You, for every part | The stack project, once for all users | The vendor |
| Best for | Unusual needs, and time to own every join | Platform teams that need the whole stack and want to read every part | Teams that want no servers and accept the vendor's limits |

AWS describes AgentCore Gateway as "a fully managed AI gateway" that also routes model calls ([AWS documentation](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html), read 2026-12-17). Cloudflare's AI Gateway adds analytics, logging, caching, rate limiting and routing to calls from your application ([Cloudflare docs](https://developers.cloudflare.com/ai-gateway/), read 2026-12-17); its documentation marks spend limits as deprecated. Hosted gateways are stronger when you want no servers to run. With them, you configure the service and the vendor runs the software, so you cannot read or change the gateway itself.

An AI coding agent can write the first version of the first column in an afternoon. The cost that remains is checking the joins, and repeating the check each time one of the parts releases a new version. Ambit 0.8.0 (released 2026-12-12) joins eight open-source projects; we do the checking for them once, in the open.

## What to do next

1. Write down the seven jobs and the project you use for each.
2. For each join, run the test in the table on your own install.
3. Repeat the tests after every upgrade of any part.

Ambit's end-to-end test scripts are in its repository, and `ambit check` reads an installed Ambit. [The AI gateway stack on Kubernetes, layer by layer](/docs/ai-gateway-stack) has the long version of this essay.

## Questions

**What is an AI gateway?**
It stands between the people and agents of a company and the models and tools they call. It checks who calls, what they may use and how much they may spend, and it records the call.

**Do I need all seven jobs?**
Only if you need all the controls. If you need one API for many models, LiteLLM alone is simpler.

**Can an AI agent build this stack for me?**
Yes, the first version. It cannot give you the security review, the load test, or the follow-up on each part's new releases. Plan for those.

**Is Ambit the only stack?**
No. Obot is another open-source stack, with a wider scope in some areas ([A part or a stack](/blog/a-part-or-a-stack)).

## Sources

All pages and URLs were read on 2026-12-17, and GitHub licence and creation-date fields with the GitHub API on 2026-12-17.

- Kubernetes AI Gateway Working Group announcement: https://kubernetes.io/blog/2026/03/09/announcing-ai-gateway-wg/
- Kubernetes NetworkPolicy documentation: https://kubernetes.io/docs/concepts/services-networking/network-policies/
- LiteLLM: https://www.litellm.ai/, https://docs.litellm.ai/docs/enterprise, https://docs.litellm.ai/docs/proxy/access_management/llm, https://docs.litellm.ai/docs/proxy/access_management/inheritance, https://docs.litellm.ai/docs/proxy/agent_identity/overview and https://docs.litellm.ai/docs/proxy/agent_identity/best_practices
- agentgateway: https://agentgateway.dev/, https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/, https://agentgateway.dev/enterprise/
- ToolHive: https://toolhive.dev/
- Obot: https://obot.ai/, https://obot.ai/pricing, https://obot.ai/blog/obot-platform-v0-28-0-release/, https://docs.obot.ai/configuration/auth-providers/ and https://docs.obot.ai/mcp-gateway/publish/
- AWS Bedrock AgentCore Gateway: https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html
- Cloudflare AI Gateway: https://developers.cloudflare.com/ai-gateway/
- Ambit releases and documentation: https://github.com/craftsman-apps/ambit/releases and https://ambitproject.dev/docs
- Licences and repository dates: the GitHub licence and created_at fields of the repositories named in the table, read with the GitHub API at https://api.github.com/repos/agentgateway/agentgateway, https://api.github.com/repos/BerriAI/litellm, https://api.github.com/repos/stacklok/toolhive, https://api.github.com/repos/obot-platform/obot, https://api.github.com/repos/dexidp/dex, https://api.github.com/repos/keycloak/keycloak, https://api.github.com/repos/envoyproxy/ratelimit, https://api.github.com/repos/valkey-io/valkey, https://api.github.com/repos/open-telemetry/opentelemetry-collector-contrib, https://api.github.com/repos/ClickHouse/ClickHouse, https://api.github.com/repos/data-privacy-stack/presidio, https://api.github.com/repos/protectai/llm-guard, https://api.github.com/repos/cilium/cilium and https://api.github.com/repos/kyverno/kyverno.

## Related docs

- [The AI gateway stack on Kubernetes, layer by layer](/docs/ai-gateway-stack)
- [Ambit vs LiteLLM](/docs/compare/litellm)
- [Ambit vs agentgateway](/docs/compare/agentgateway)
- [What is an MCP gateway?](/docs/mcp-gateway)
