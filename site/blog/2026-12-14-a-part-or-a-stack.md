---
title: "A part or a stack: LiteLLM, agentgateway, ToolHive and Ambit"
description: "LiteLLM, agentgateway and ToolHive each do one job; Obot and Ambit are stacks. Which to choose and where each is stronger, with dated sources."
date: 2026-12-14
authors: [ambit]
tags: [comparison]
image: /img/blog/a-part-or-a-stack.png
slug: /a-part-or-a-stack
---

**Short answer.** LiteLLM, agentgateway and ToolHive are parts: each does one job of an AI gateway very well, and you join the rest yourself. Obot and Ambit are stacks that install and join many jobs. Obot covers more and sells support and hosting. Ambit is Apache-2.0 for every feature, runs only in your Kubernetes cluster and is alpha.

We are the Ambit project, so read this knowing that we are one of the five. We read the pages of each project on 2026-12-17 and list them in the sources. "Not found" means that the pages we read do not show it, not that it does not exist. We ran tests only on Ambit. We do not know what the other projects record or refuse, so this post does not say. If we got something wrong, open an issue.

## We tried to sort five projects by what they are

![Three kinds of product: a part, a stack and a hosted gateway, with the projects in each.](/img/figures/a-part-or-a-stack.svg)

*Figure: three kinds of product, and where the five projects and two hosted gateways fall.*

We first compared the projects feature by feature. That did not work, because the projects do not do the same amount. So we sorted them by kind:

- **A part** does one job. You choose the other parts and write the joins ([An AI gateway is seven jobs, not one product](/blog/an-ai-gateway-is-seven-jobs) lists the seven jobs).
- **A stack** installs several parts and joins them. You still run it, and you can read it.
- **A hosted gateway** is run by a vendor. You configure it; you do not run it.

## What we found, with where each is stronger

| | What it is | Licence and paid parts | Where it is stronger |
|---|---|---|---|
| **LiteLLM** (part) | One OpenAI-style API for "140+ providers and 1,800+ models"; also virtual keys, budgets, rate limits, guardrails and an MCP gateway | MIT, except its enterprise directory. Enterprise adds SSO beyond 5 users, SCIM, admin-change audit logs, Agent Identity and support SLAs | Provider breadth; age (repository created 2023-07-27); a SOC 2 Type II audit, which the vendor states; paid support |
| **agentgateway** (part) | An open-source proxy for model, MCP and agent-to-agent (A2A) traffic, with its own UI | Apache-2.0. Enterprise distributions and support come from partners, including Solo.io | Runs anywhere; hosted by the Agentic AI Foundation, part of the Linux Foundation; the direct choice if you want a proxy and will write the policy. Ambit is built on it |
| **ToolHive** (part) | Runs and manages MCP servers: a registry, a Kubernetes operator, a gateway and a portal | Apache-2.0. Stacklok sells an Enterprise Platform | Depth in running MCP servers; a vetted registry; a desktop app. Ambit uses its operator |
| **Obot** (stack) | An AI control plane: MCP gateway, LLM gateway (unified since v0.28), a catalog of "200+ MCP servers", device management, agent environments | MIT; "every edition runs the same code". Community is free for up to 100 users; a hosted plan from $199 a month for 10 users; an Enterprise licence with support | Wider scope; a hosted option; the catalog; SCIM for Okta, Entra ID and OneLogin; paid support |
| **Ambit** (stack) | Traffic, MCP servers, sign-in, budgets, audit and agent control for Kubernetes, built from eight open-source projects (one optional) in release 0.8.0 (2026-12-12) | Apache-2.0 for every feature. No paid edition, no paid support | You can read and change every part; models and tools are denied until a rule allows them; each agent has an owner and a stop (experimental) |
| **AWS Bedrock AgentCore Gateway** (hosted) | "A fully managed AI gateway" for tools, agents and models | A paid AWS service (pricing not checked) | No servers to run; inbound and outbound authentication in one service |
| **Cloudflare AI Gateway** (hosted) | Analytics, logging, caching, rate limiting and routing for model calls; spend limits are marked Deprecated | "Available on all plans" (pricing not checked) | No servers to run; caching at Cloudflare's network |

Pages and licence fields were read on 2026-12-17. Ambit's row comes from its README and documentation on the same date.

## Where we found Ambit weaker

- **Providers.** Ambit lists 19 named model providers and any server that speaks the OpenAI API. LiteLLM lists 140+.
- **Maturity.** Ambit's repository was created on 2026-09-23 and its first release was on 2026-10-12. Its API is `v1alpha1` and can change between releases. The other four repositories were created on 2023-07-27 (LiteLLM), 2024-09-05 (Obot), 2025-03-12 (ToolHive) and 2025-03-18 (agentgateway).
- **Support and reports.** Ambit has no paid support and no service-level agreement. LiteLLM and Obot sell support, and LiteLLM states a SOC 2 Type II audit.
- **Scope.** Ambit runs only in a Kubernetes cluster. Obot also offers a hosted plan. agentgateway and ToolHive also run on a laptop or a virtual machine.

## What we changed: Ambit adds joins, not parts

Ambit does not replace agentgateway or ToolHive. It runs them. We built the joins and the tests of the joins: sign-in turned into personal and agent keys, access rules from your identity provider's groups, budgets shared by every gateway replica, an audit record for every refusal ([Every refusal, recorded](/blog/every-refusal-recorded)), offboarding that reaches keys, sessions and app grants, and a network rule around every MCP server you add.

Defaults differ between a part and a stack. agentgateway's documentation says "By default, all tool access is allowed" until you write a policy. In Ambit, a new key or agent reaches no model and no tool until an access rule names it. Both are reasonable for what each project is; they are different starting points.

## If you need only one thing

| If you need | Use |
|---|---|
| One API for many models, spend per team, no Kubernetes | LiteLLM: simpler, more providers, paid support |
| A proxy for model, MCP and A2A traffic that runs anywhere; you write the policy | agentgateway |
| To run and manage MCP servers, on a laptop or in a cluster | ToolHive |
| A broad control plane, a hosted option, a large catalog and paid support | Obot |
| The whole stack in your own cluster, one open licence, an owner and a stop for each agent | Ambit (alpha) |
| No servers to run | AWS or Cloudflare |

The choices can be combined. Ambit can send model calls to a LiteLLM server (its documentation describes a Model with a `baseURL`), so a company with a large LiteLLM setup does not have to leave it.

## Questions

**Is Ambit a replacement for LiteLLM?**
No. LiteLLM is a model gateway with more providers. Ambit is a stack for Kubernetes that adds MCP servers, company sign-in, budgets, audit and agent control. You can use both.

**Is Ambit a fork of agentgateway or ToolHive?**
No. Ambit installs them as they are, at the versions each release pins, and adds the joins around them.

**Why would I choose Ambit over Obot?**
If you want one licence for every feature, with no paid edition, and an owner and a stop for every agent. Choose Obot if you want a hosted option, a larger catalog, device management or paid support.

**Which should a small team start with?**
If you need models only, LiteLLM. If you need MCP servers and run Kubernetes, try the stacks on a laptop first: `ambit local up` for Ambit.

## Sources

All pages, URLs, GitHub licence fields and repository created dates below were read on 2026-12-17.

- LiteLLM: https://www.litellm.ai/, https://docs.litellm.ai/docs/enterprise, https://docs.litellm.ai/docs/proxy/access_management/llm, https://docs.litellm.ai/docs/proxy/access_management/inheritance, https://docs.litellm.ai/docs/proxy/agent_identity/overview, https://docs.litellm.ai/docs/proxy/agent_identity/best_practices and https://github.com/BerriAI/litellm/blob/main/LICENSE
- agentgateway: https://agentgateway.dev/, https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/ and https://agentgateway.dev/enterprise/
- ToolHive: https://toolhive.dev/
- Obot: https://obot.ai/, https://obot.ai/pricing, https://obot.ai/blog/obot-platform-v0-28-0-release/, https://docs.obot.ai/configuration/auth-providers/ and https://docs.obot.ai/mcp-gateway/publish/
- AWS Bedrock AgentCore Gateway: https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html
- Cloudflare AI Gateway: https://developers.cloudflare.com/ai-gateway/
- GitHub repository created dates (created_at) and licence fields, read with the GitHub API on 2026-12-17: https://api.github.com/repos/BerriAI/litellm, https://api.github.com/repos/agentgateway/agentgateway, https://api.github.com/repos/stacklok/toolhive, https://api.github.com/repos/obot-platform/obot and https://api.github.com/repos/craftsman-apps/ambit
- Ambit: https://github.com/craftsman-apps/ambit, https://github.com/craftsman-apps/ambit/releases, its README and https://ambitproject.dev/docs on 2026-12-17.

## Related docs

- [Ambit vs LiteLLM](/docs/compare/litellm)
- [Ambit vs agentgateway](/docs/compare/agentgateway)
- [Ambit vs ToolHive](/docs/compare/toolhive)
- [The AI gateway stack on Kubernetes, layer by layer](/docs/ai-gateway-stack)
- [Ambit documentation](/docs)
