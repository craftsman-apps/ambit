---
title: "Ambit vs LiteLLM: what differs, with sources"
description: Ambit and LiteLLM are both open source. Where each is stronger, compared row by row on 2026-11-30 from public documentation, with a source link on each claim.
---

# Ambit vs LiteLLM

**Short answer.** Both are open source. LiteLLM is the older and wider AI gateway, with a very long list of model providers and a paid Enterprise tier. Ambit is narrower: it is built for Kubernetes, denies models and tools by default, keeps every feature under one open licence, and focuses on MCP tools, agents and evidence for auditors. Ambit is alpha software. Choose by what you need, not by this page alone.

**How this page was made.** The statements about LiteLLM were compared on **2026-11-30** from the public documentation, and each one has a source link. They have not been checked again since. Documentation changes, so open the source before you rely on a row. "Not found" means that the documentation we read does not show it, not that it cannot be built. If you see a mistake, [open an issue](https://github.com/craftsman-apps/ambit/issues).

## Choose LiteLLM when

- You need many model providers. LiteLLM lists 100+; Ambit has 19 named providers and any server that speaks the OpenAI API.
- You need a mature project with paid support and response targets. Ambit has no paid support.
- You do not run Kubernetes, or you need one proxy for one team.

## Choose Ambit when

- You run Kubernetes and want one Helm chart with sign-in, SCIM offboarding, an audit log, budgets and a console, all Apache-2.0 and with no paid edition.
- You want models and tools denied until a rule allows them.
- You need to stop an AI agent and see when the stop took effect (experimental), or to show what happened to a leaver's keys.

## Row by row

| What is compared | Ambit | LiteLLM (read on 2026-11-30) |
|---|---|---|
| Sign-in, SCIM, audit log | Sign-in through Dex, offboarding by SCIM, and an audit log of the calls that reach a gateway, once audit is on (it is on by default, and delivery of records is best effort). All Apache-2.0. See [Concepts](../concepts.md), [Offboarding](../offboarding.md) and [Compliance and audits](../compliance.md). | SSO is free for up to 5 users. SCIM, JWT auth and the audit log of admin changes need Enterprise. Request and spend logs are free. Sources: [enterprise](https://docs.litellm.ai/docs/enterprise), [audit logs](https://docs.litellm.ai/docs/proxy/audit_logs), [SCIM](https://docs.litellm.ai/docs/tutorials/scim_litellm). |
| Stop an agent, with proof | Experimental. The stop is confirmed on every gateway before the console shows Stopped, a call already on its way can still be accepted until then, and the calls accepted after the request are counted and put in an evidence file when audit is on (the default since 0.9.0). Measured on a test cluster; slower cases are in [Agents](../agents.md#stopping-an-agent). | The kill switch calls the agent's own runtime, and "the agent stays registered and enabled" in LiteLLM. Source: [a2a kill switch](https://docs.litellm.ai/docs/a2a_kill_switch). |
| Offboarding with proof | Sessions, keys and app grants end, and the agents that act as the person stop. The export counts calls accepted afterwards; an empty list is the good result. See [Offboarding](../offboarding.md). | SCIM deactivation blocks every key of the person (Enterprise). We found no export that proves it in the documentation read on 2026-11-30. Source: [SCIM](https://docs.litellm.ai/docs/tutorials/scim_litellm). |
| Deny by default | Nobody reaches a model or tool until an access rule names their group or them. See [Concepts: AccessRule](../concepts.md#accessrule). | A key with no MCP setting inherits its team's access; `allow_all_keys` opens a server to every key. Source: [MCP](https://docs.litellm.ai/docs/mcp). |
| MCP servers in your cluster | ToolHive runs each server you add as its own container, pinned by digest, after an approver says yes. See [Ask for an MCP app and approve it](../guides/request-an-app.md). | stdio servers start as processes of the proxy, and are off unless `LITELLM_ENABLE_MCP_STDIO=true`. Source: [MCP](https://docs.litellm.ai/docs/mcp). |
| Model providers | **Weaker.** 19 named providers, and any OpenAI-compatible server you run; Azure OpenAI, Amazon Bedrock and Vertex AI are not yet tested with real cloud accounts. See [Model providers](../providers.md). | **Stronger.** 100+ providers. Source: [README](https://github.com/BerriAI/litellm). |
| Maturity | **Weaker.** Alpha. First release 2026-10-12. The API is `v1alpha1`. A small team. | **Stronger.** Since 2023. Source: [GitHub](https://github.com/BerriAI/litellm). |
| Support | **Weaker.** No paid support, no SOC 2 report, no ISO certificate. [Compliance and audits](../compliance.md) maps Ambit's features to controls; your auditor decides the scope. | **Stronger.** Enterprise support with response targets; a SOC 2 Type II report (the vendor's claim). Source: [enterprise](https://docs.litellm.ai/docs/enterprise). |

## Can they work together?

Yes. Ambit can use a LiteLLM server as an OpenAI-compatible model backend: add a `Model` with a `baseURL` that points to it. See [Model providers](../providers.md).

## Read more

- [Ambit vs agentgateway](agentgateway.md)
- [What is an MCP gateway?](../mcp-gateway.md): 10 questions to ask any gateway.
- [FAQ](/faq)
