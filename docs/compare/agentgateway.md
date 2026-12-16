---
title: "Ambit vs agentgateway: what Ambit adds, with sources"
description: Ambit is built on agentgateway. What agentgateway does alone and what Ambit adds around it, compared row by row on 2026-11-30 with a source link on each claim.
---

# Ambit vs agentgateway

**Short answer.** Ambit is built on agentgateway. agentgateway moves the traffic to models and MCP tools and checks tokens. Ambit adds what a company needs around it: access rules from your identity provider, a console, agents with owners and scopes, per-person app sign-in, budgets, an audit log, offboarding, and ToolHive to run MCP servers, in one Helm chart. If you use agentgateway alone, you write and run those parts yourself. Ambit is alpha software.

**How this page was made.** The statements about agentgateway were compared on **2026-11-30** from its public documentation, and each one has a source link. They have not been checked again since. Documentation changes, so open the source before you rely on a row. "Not found" and "not in the docs" mean that the documentation we read does not show it, not that it cannot be built. If you see a mistake, [open an issue](https://github.com/craftsman-apps/ambit/issues).

## Choose agentgateway alone when

- You want the proxy only, and you have your own identity, audit and budget systems, or you do not need them.
- You need a project with a longer history and paid support from its vendor and partners.
- You do not run Kubernetes, or you need a different mode than Ambit uses.

## Choose Ambit when

- You run Kubernetes and want sign-in, SCIM offboarding, access rules, budgets, an audit log and a console, installed together and wired to each other.
- You want models and tools denied until a rule allows them.

## Row by row

| What is compared | Ambit | agentgateway alone (read on 2026-11-30) |
|---|---|---|
| Sign-in, SCIM, audit log | Sign-in through Dex, offboarding by SCIM, and an audit log of the calls that reach a gateway, once audit is on (it is on by default, and delivery of records is best effort). All Apache-2.0. See [Concepts](../concepts.md) and [Compliance and audits](../compliance.md). | Checks tokens from your identity provider. No SCIM or user directory was found in the documentation; access logs go out over OTLP. Sources: [MCP auth](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/auth/about/), [access logs](https://agentgateway.dev/docs/kubernetes/latest/documentation/observability/access-logs/). |
| Stop an agent, with proof | Experimental. The stop is confirmed on every gateway before the console shows Stopped, a call already on its way can still be accepted until then, and the calls accepted after the request are counted and put in an evidence file when audit is on (the default since 0.9.0). See [Agents](../agents.md#stopping-an-agent). | A2A proxying. No agent owner and no kill switch were found in the documentation we read. Source: [agents](https://agentgateway.dev/docs/kubernetes/latest/documentation/agent/about/). |
| Offboarding with proof | Sessions, keys and app grants end, and the export counts calls accepted afterwards. See [Offboarding](../offboarding.md). | We found no user directory in the documentation read on 2026-11-30, so we found nothing to offboard in the gateway itself. Source: [MCP auth](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/auth/about/). |
| Deny by default | Nobody reaches a model or tool until an access rule names their group or them. See [Concepts: AccessRule](../concepts.md#accessrule). | The documentation says "By default, all tool access is allowed." You add CEL rules to limit it. Source: [tool access](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/). |
| MCP servers in your cluster | ToolHive runs each server you add as its own container, pinned by digest, after an approver says yes. See [Ask for an MCP app and approve it](../guides/request-an-app.md). | Standalone mode runs a stdio server as a subprocess. On Kubernetes you deploy the servers yourself. Source: [stdio](https://agentgateway.dev/docs/standalone/latest/mcp/connect/stdio/). |
| Model providers | **Weaker.** Ambit uses agentgateway for its model traffic and names 19 providers, and Azure OpenAI, Amazon Bedrock and Vertex AI are not yet tested with real cloud accounts. See [Model providers](../providers.md). | **Stronger.** Many providers. Source: [documentation](https://agentgateway.dev/docs/kubernetes/latest/). |
| Maturity | **Weaker.** Alpha. First release 2026-10-12. The API is `v1alpha1`. A small team. | **Stronger.** Started in 2025 and is a Linux Foundation project. Source: [GitHub](https://github.com/agentgateway/agentgateway). |
| Support | **Weaker.** No paid support, no SOC 2 report, no ISO certificate. | **Stronger.** Paid support from Solo.io and other partners. Source: [enterprise](https://agentgateway.dev/enterprise/). |

## Read more

- [Ambit vs LiteLLM](litellm.md)
- [Ambit and ToolHive](toolhive.md)
- [What is an MCP gateway?](../mcp-gateway.md)
- [FAQ](/faq)
