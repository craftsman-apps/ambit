---
title: "A part or a stack: LiteLLM, agentgateway, ToolHive, Obot and Ambit"
description: "LiteLLM, agentgateway and ToolHive each do one job of an AI gateway, while Obot and Ambit install a stack. Which to choose, and where each is stronger, with dated sources."
date: 2026-12-14
authors: [ambit]
tags: [comparison]
image: /img/blog/a-part-or-a-stack.png
slug: /a-part-or-a-stack
---

**Short answer.** LiteLLM, agentgateway and ToolHive are parts: each does one job of an AI gateway very well, and you join the rest yourself. Obot and Ambit are stacks that install and join many jobs; Obot covers more and sells support and hosting, while Ambit is Apache-2.0 for every feature, runs only in your Kubernetes cluster and is alpha.

This essay is written by the Ambit project, so read it knowing that we are one of the five. Every fact about another project was read on its own pages on 2026-12-17 and is listed in the sources at the end of this post. "Not found" means that the pages we read do not show it, not that it does not exist. If we got something wrong, open an issue.

## Three kinds of product

- **A part** does one job. You choose the other parts and write the joins between them ([An AI gateway is seven jobs, not one product](/blog/an-ai-gateway-is-seven-jobs) lists the seven jobs).
- **A stack** installs several parts and joins them. You still run it, and you can read it.
- **A hosted gateway** is run by a vendor. You configure it; you do not run it.

## Each project, with where it is stronger

| | What it is | Licence and paid parts | Where it is stronger |
|---|---|---|---|
| **LiteLLM** (a part) | A gateway with one OpenAI-style API for "140+ providers and 1,800+ models"; its open-source gateway also lists virtual keys, budgets, rate limits, spend tracking, guardrails and an MCP gateway | MIT, except its enterprise directory. An Enterprise licence adds SSO beyond 5 users, SCIM, admin-change audit logs, Agent Identity (next-call blocking for configured managed identities) and support SLAs | Provider breadth; age (repository created 2023-07-27); a SOC 2 Type II audit, which the vendor states; paid support with response times |
| **agentgateway** (a part) | An open-source proxy for model, MCP and agent-to-agent (A2A) traffic, with its own UI; runs on Kubernetes, virtual machines, Docker or as one binary | Apache-2.0. Enterprise distributions and support come from partners, including Solo.io | Runs anywhere; hosted by the Agentic AI Foundation, part of the Linux Foundation; the most direct choice if you want a proxy and will write the policy yourself. Ambit is built on it |
| **ToolHive** (a part) | Runs and manages MCP servers: a registry, a Kubernetes operator, a gateway and a portal | Apache-2.0. Stacklok sells an Enterprise Platform with a hardened distribution and support | Depth in running MCP servers; a vetted registry; a desktop app. Ambit uses its operator |
| **Obot** (a stack) | An AI control plane: an MCP gateway, an LLM gateway (unified since v0.28), a catalog of "200+ MCP servers" (an Obot-managed vMCP keeps a snapshot of its catalog entry; a Git-managed one refreshes on sync), device management (Obot Sentry), and agent environments | MIT; "every edition runs the same code". Community is free for up to 100 users; enterprise sign-in providers need the free Community registration or a paid edition; a hosted plan from $199 a month for 10 users; an Enterprise licence with unlimited users and support | Wider scope; a hosted option; the catalog; SCIM for Okta, Entra ID and OneLogin; paid support; a repository created 2024-09-05 |
| **Ambit** (a stack) | A stack for Kubernetes: traffic, MCP servers, sign-in, budgets, audit and agent control, built from eight open-source projects (one of them optional) in release 0.8.0 (2026-12-12) | Apache-2.0 for every feature. No paid edition, no paid support | You can read and change every part; models and tools are denied until a rule allows them; each agent has an owner and a stop (experimental); one licence |
| **AWS Bedrock AgentCore Gateway** (hosted) | "A fully managed AI gateway" for tools, agents and models, which also routes model calls; turns OpenAPI, Smithy and Lambda targets into MCP tools | A paid AWS service (pricing not checked) | No servers to run; inbound and outbound authentication in one service; one-click integrations with tools such as Slack and Jira |
| **Cloudflare AI Gateway** (hosted) | Analytics, logging, caching, rate limiting and routing for calls to many model providers; Data Loss Prevention and Guardrails are marked Beta, and spend limits are marked Deprecated | A Cloudflare service, "available on all plans" (pricing not checked) | No servers to run; caching at Cloudflare's network; a one-line start |

Dates: pages and licence fields read 2026-12-17. Ambit's own row comes from its README and documentation on the same date.

## Where Ambit is weaker

- **Providers.** Ambit lists 19 named model providers and any server that speaks the OpenAI API (documentation, 2026-12-17). LiteLLM lists 140+.
- **Maturity.** Ambit's repository was created on 2026-09-23 and its first release was on 2026-10-12. Its API is `v1alpha1` and can change between releases. The repositories of the other four were created on 2023-07-27 (LiteLLM), 2024-09-05 (Obot), 2025-03-12 (ToolHive) and 2025-03-18 (agentgateway).
- **Support and reports.** Ambit has no paid support, no service-level agreement and no SOC 2 report. LiteLLM and Obot sell support, and LiteLLM states a SOC 2 Type II audit.
- **Scope.** Ambit runs only in a Kubernetes cluster. Obot also offers a hosted plan. agentgateway and ToolHive also run on a laptop or a virtual machine.
- **Checks.** Ambit Proven, our verification suite, will publish its first results with 0.9.0. Until then we ask you to read the advisories and the test scripts, not a report.

## What Ambit adds to the parts

Ambit does not replace agentgateway or ToolHive; it runs them. What it adds is the joins and the tests of the joins: sign-in turned into personal and agent keys, access rules from your identity provider's groups, budgets shared by every gateway replica, an audit record for every refusal ([Every refusal, recorded](/blog/every-refusal-recorded)), offboarding that reaches keys, sessions and app grants, and a network rule around every MCP server you add. We have not run the same tests on Obot, so we do not say that it lacks any of them. Test each stack with the list in [An AI gateway is seven jobs, not one product](/blog/an-ai-gateway-is-seven-jobs).

Two defaults differ between the parts and a stack, and both are worth knowing. agentgateway's documentation says that "By default, all tool access is allowed" until you write a policy (read 2026-12-17). In Ambit, a new key or agent reaches no model and no tool until an access rule names it. Both are reasonable for what each project is; they are different starting points.

## If you need only one thing

| If you need | Use | Why |
|---|---|---|
| One API for many models, spend per team, no Kubernetes | LiteLLM | Simpler, more providers, paid support available |
| A proxy for model, MCP and A2A traffic that runs anywhere, and you will write the policy | agentgateway | The proxy itself, vendor-neutral |
| To run and manage MCP servers, on a laptop or in a cluster | ToolHive | Built for exactly that |
| A broad control plane, a hosted option, a large catalog and paid support | Obot | Wider scope and a company behind it |
| The whole stack in your own cluster, one open licence, an owner and a stop for each agent, and the right to read every part | Ambit | Joined and tested as one piece; alpha |
| No servers to run | AWS or Cloudflare | The vendor runs it |

The choices can be combined. Ambit can send model calls to a LiteLLM server (its documentation describes a Model with a `baseURL`), so a company with a large LiteLLM setup does not have to leave it.

## Questions

**Is Ambit a replacement for LiteLLM?**
No. LiteLLM is a model gateway with more providers. Ambit is a stack for Kubernetes that adds MCP servers, company sign-in, budgets, audit and agent control. You can use both.

**Is Ambit a fork of agentgateway or ToolHive?**
No. Ambit installs them as they are, at the versions each release pins, and adds the joins around them.

**Why would I choose Ambit over Obot?**
If you want one licence for every feature, with no paid edition, and want an owner and a stop for every agent. Choose Obot if you want a hosted option, a larger catalog, device management or paid support.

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
