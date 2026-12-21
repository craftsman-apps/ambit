---
title: "An AI gateway is seven jobs, not one product"
description: "A company AI gateway needs seven jobs: traffic, MCP servers, sign-in, budgets, audit, guards and cluster policy. Here are the open-source choices for each."
date: 2026-12-14
authors: [ambit]
tags: [stack]
image: /img/blog/an-ai-gateway-is-seven-jobs.png
slug: /an-ai-gateway-is-seven-jobs
---

**Short answer.** When a company asks "which AI gateway?", it is asking for seven jobs: traffic, MCP servers, sign-in, budgets, audit, guards and cluster policy. Open-source projects do each job well. The difficult part is making them agree with each other, and testing that they still agree after every upgrade.

We are the Ambit project. We started with the question "which gateway?" and ended with a list of jobs and a list of joins between them. The Kubernetes AI Gateway Working Group describes an AI gateway as network infrastructure that enforces policy on AI traffic, "rather than defining a distinct product category" ([Kubernetes blog](https://kubernetes.io/blog/2026/03/09/announcing-ai-gateway-wg/), read 2026-12-17). We ran our tests only on Ambit. We do not know what other stacks do, so this post does not say.

## We split the question into seven jobs

![Seven jobs of an AI gateway, and the project Ambit 0.8.0 uses for each.](/img/figures/an-ai-gateway-is-seven-jobs.svg)

*Figure: the seven jobs, and the part Ambit 0.8.0 uses for each.*

| # | Job | Open-source choices (licence, read 2026-12-17) |
|---|---|---|
| 1 | **Traffic.** Accept model, MCP and agent calls, check the caller, route, apply limits | [agentgateway](https://github.com/agentgateway/agentgateway) (Apache-2.0); [LiteLLM](https://github.com/BerriAI/litellm) (MIT, except its enterprise directory) |
| 2 | **MCP servers.** Run the tool servers a company adds, so that only the gateway reaches them | [ToolHive](https://github.com/stacklok/toolhive) (Apache-2.0); [Obot](https://github.com/obot-platform/obot) (MIT) |
| 3 | **Sign-in.** Turn the company's accounts and groups into something the gateway can check | [Dex](https://github.com/dexidp/dex) (Apache-2.0); [Keycloak](https://github.com/keycloak/keycloak) (Apache-2.0) |
| 4 | **Budgets.** Count requests and spend per person and group, shared by every gateway replica | [envoyproxy/ratelimit](https://github.com/envoyproxy/ratelimit) (Apache-2.0) with [Valkey](https://github.com/valkey-io/valkey) (BSD-3-Clause); LiteLLM has budgets built in |
| 5 | **Audit.** Record every call, refusals included, with who and why | [OpenTelemetry Collector](https://github.com/open-telemetry/opentelemetry-collector-contrib) (Apache-2.0) with [ClickHouse](https://github.com/ClickHouse/ClickHouse) (Apache-2.0) |
| 6 | **Guards.** Mask personal data, refuse unwanted prompts, catch injected instructions in tool results | [Presidio](https://github.com/data-privacy-stack/presidio) (MIT); [LLM Guard](https://github.com/protectai/llm-guard) (MIT) |
| 7 | **Cluster policy.** Keep the parts apart: network rules, admission rules, secrets | Kubernetes NetworkPolicy, which acts only with a network plugin that enforces it ([Kubernetes docs](https://kubernetes.io/docs/concepts/services-networking/network-policies/)), for example [Cilium](https://github.com/cilium/cilium) (Apache-2.0); [Kyverno](https://github.com/kyverno/kyverno) (Apache-2.0) |

Some projects cover more than one row. LiteLLM's open-source gateway lists virtual keys, budgets, rate limits, spend tracking, guardrails and an MCP gateway ([LiteLLM Enterprise page](https://docs.litellm.ai/docs/enterprise), read 2026-12-17). Obot lists an MCP gateway, an LLM gateway and an audit trail in every edition ([Obot pricing](https://obot.ai/pricing), read 2026-12-17). If your need is one of these, one project may be enough. [A part or a stack](/blog/a-part-or-a-stack) compares them.

## The jobs were not the hard part

Each job had a good open-source project. What we found missing was the join: the place where one job must agree with another. No single project owns a join. Here are the ones we think matter most, each with a test that works on any stack.

| Join | What breaks without it | Test |
|---|---|---|
| Sign-in → keys | Nobody can say for whom a call was made | Create a key; the audit record must name the person, or the agent and its owner |
| Keys → allowed models and tools | A new key reaches everything | Call a model and a tool with a new key: both must be refused |
| Keys → budgets | One key spends the month's budget | Send calls over a small budget through two replicas: the refusal must come at the limit |
| Refusals → audit | The refused calls, which an auditor asks about first, are missing | Make one refusal of each kind and count the records ([Every refusal, recorded](/blog/every-refusal-recorded)) |
| Offboarding → every part | The account is disabled, but keys and agents keep working | Deactivate a test person while a script calls with their key; count the calls accepted afterwards |
| New MCP server → network rule | Unknown code runs with company tokens and can reach other servers | From one server pod, try to reach another server pod and the budget counters |
| Upgrade → all parts | A small change in one part breaks a join without notice | Upgrade one part under traffic, run every test above, roll back |

Defaults belong to the first test. agentgateway's documentation says "By default, all tool access is allowed" until you write a policy ([agentgateway docs](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/), read 2026-12-17). LiteLLM's key form says "Leave empty to allow access to all models" ([litellm.ai](https://www.litellm.ai/), read 2026-12-17); team restrictions still apply ([LiteLLM model access](https://docs.litellm.ai/docs/proxy/access_management/llm), read 2026-12-17). Both are reasonable for one gateway that you configure yourself. In a stack, the join must say what a new key may reach before anyone writes a rule. In Ambit, a new key or agent reaches nothing until an access rule names it.

## We changed to testing the joins

We moved our effort from choosing parts to testing joins. One example is the offboarding join. In our evidence step script, [`test/stepevidence.sh`](https://github.com/craftsman-apps/ambit/blob/main/test/stepevidence.sh), a test person calls a model, is deactivated through SCIM, and calls again. The export row for that person must show a last accepted call before, 0 accepted calls after, and a first refused call after. We run it on a real cluster as part of our release checks.

A test like this must be repeated after every release of every part. That repeated work is the cost of a stack, whoever builds it. Ambit 0.8.0 (released 2026-12-12) joins eight open-source projects. We do the checking for them once, in the open. We did not measure how long it takes to build and check the joins yourself, so we give no figure.

You have three ways to get a stack:

- **Build and join it yourself.** You test every join and follow every part's releases. Best for unusual needs.
- **Install a stack that joins it,** such as Ambit or Obot. The stack project tests the joins once for all users.
- **Use a hosted gateway,** such as AWS Bedrock AgentCore Gateway ([AWS documentation](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html), read 2026-12-17) or Cloudflare AI Gateway ([Cloudflare docs](https://developers.cloudflare.com/ai-gateway/), read 2026-12-17). The vendor runs it. You configure it and cannot read or change the gateway itself. This is stronger when you want no servers to run.

## What to do next

1. Write down the seven jobs and the project you use for each.
2. For each join, run the test in the table on your own install.
3. Repeat the tests after every upgrade of any part.

[The AI gateway stack on Kubernetes, layer by layer](/docs/ai-gateway-stack) has the long version of this essay.

## Questions

**What is an AI gateway?**
It stands between the people and agents of a company and the models and tools they call. It checks who calls, what they may use and how much they may spend, and it records the call.

**Do I need all seven jobs?**
Only if you need all the controls. If you need one API for many models, LiteLLM alone is simpler.

**Can an AI agent build this stack for me?**
It can write a first version. A security review, a load test and the follow-up on each part's releases are separate work.

**Is Ambit the only stack?**
No. Obot is another open-source stack ([A part or a stack](/blog/a-part-or-a-stack)). We ran our tests only on Ambit, so this post does not say what Obot's tests find.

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
