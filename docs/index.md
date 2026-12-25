---
title: "Ambit documentation: open-source MCP gateway and LLM gateway"
sidebar_label: Ambit documentation
description: Open-source MCP and LLM gateway for Kubernetes. Each agent gets an owner, allowed tools, an audit trail (on by default) and a kill switch (experimental).
slug: /
---

# Ambit documentation

**The enterprise control proxy for AI agents.** Give each agent an owner, allowed tools, an audit trail, and a kill switch.

Ambit is an open-source control proxy for AI agents, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (on by default) and a kill switch (experimental).

Ambit is a self-hosted gateway, built on agentgateway, ToolHive and other open-source projects, that controls a company's use of AI. It decides who may use which AI models and which work apps (through MCP), sets spending limits, keeps an audit record, and removes access when someone leaves the company.

Ambit is built on agentgateway: a self-hosted control proxy that helps a company monitor, limit and audit the AI agents that call its tools. Each agent has an owner, a list of the tools it may use, and its own keys. With audit on (it is on by default, and delivery of records is best effort), every call is recorded with the agent and its owner, and an admin can export evidence of a stop. An admin, or the owner of a person's agent, can stop the agent (experimental). Agents on hosted platforms that can call an HTTPS MCP address with an API key in the `x-api-key` or `Authorization: Bearer` header (the guides cover Grok Bot and Copilot Studio as examples) can connect through an optional public front door. Agents and the front door are experimental in 0.8.x, and the request shapes are tested on a test cluster, not yet with a live platform account.

[agentgateway](https://agentgateway.dev) handles the traffic and [ToolHive](https://github.com/stacklok/toolhive) runs the MCP servers. Ambit adds identity-provider access rules, a console, per-person app sign-in, budgets, audit and offboarding, in one Helm chart.

## Why Ambit

![Without Ambit: User01, User04 and User02 share one team API key and call models directly, an AI agent reaches work apps through a shared service account, User02’s key still works after they left, there is no record and the cost appears on next month’s bill. With Ambit: everyone passes the Ambit gateway, which checks who they are, what they may use and their daily limit, records every call, and refuses User02.](./assets/brand/ambit-why.svg#gh-light-mode-only)
![Without Ambit: User01, User04 and User02 share one team API key and call models directly, an AI agent reaches work apps through a shared service account, User02’s key still works after they left, there is no record and the cost appears on next month’s bill. With Ambit: everyone passes the Ambit gateway, which checks who they are, what they may use and their daily limit, records every call, and refuses User02.](./assets/brand/ambit-why-dark.svg#gh-dark-mode-only)

| Without Ambit | With Ambit |
|---|---|
| Each team shares one provider API key, copied into scripts and laptops. | People sign in, or use a personal API key. Provider keys stay inside Ambit. |
| Anyone who has the key can use any model. | Access rules based on your identity provider's groups decide which models and MCP servers each team may use. |
| AI agents connect to work apps on their own, often through one shared service account. | Every MCP call passes one gateway. People connect their own app accounts, tools are checked, and personal data in results is masked. |
| The cost shows up on next month's bill. | Limits per group and per person, in requests per day or minute or in estimated dollars per day, week or month. |
| Nobody can say who sent what to which model. | Every call is recorded, refusals included. |
| Someone leaves, and their keys work until someone remembers to rotate them. | The identity provider disables them, and their keys, sessions and app sign-ins stop at once. |

## Architecture

![Request path: clients call one Ambit gateway, built on agentgateway, which checks the caller and their access, asks the budget service, guard, token broker and router as needed, then forwards to AI models or MCP servers and sends audit records through the OpenTelemetry Collector to ClickHouse. Setup: your identity provider signs people in through Dex and reports leavers to the console by SCIM; admins use the console, which stores Ambit objects; ambit-controller turns them into gateway configuration.](./assets/brand/ambit-architecture.svg#gh-light-mode-only)
![Request path: clients call one Ambit gateway, built on agentgateway, which checks the caller and their access, asks the budget service, guard, token broker and router as needed, then forwards to AI models or MCP servers and sends audit records through the OpenTelemetry Collector to ClickHouse. Setup: your identity provider signs people in through Dex and reports leavers to the console by SCIM; admins use the console, which stores Ambit objects; ambit-controller turns them into gateway configuration.](./assets/brand/ambit-architecture-dark.svg#gh-dark-mode-only)

Blue is the path every request takes; grey is how admins and your identity provider set things up.

## Status: Alpha

Ambit is pre-1.0. The API is `ambitproject.dev/v1alpha1` and can change between releases.

| Tested | Not tested yet |
|---|---|
| Install and all features on kind, in CI on every pull request | Azure OpenAI, Amazon Bedrock and Vertex AI with real cloud accounts |
| Company sign-in through a test Keycloak, external ClickHouse and Valkey, GitOps with Argo CD | A 24-hour soak test (CI runs a 5-minute soak) |

## Known limitations

None are listed for this release. Until 0.4.0, a model call that the gateway refused itself (403 or 404) was recorded
without the caller (issue #87); records written before the upgrade to 0.4.0 stay that way.

## When not to use Ambit

- You need a hosted service. Ambit runs only in your Kubernetes cluster.
- You do not run Kubernetes. Ambit is installed with Helm and has no other install method.
- You need a stable API today. Wait for a release after `v1alpha1`.
- You need one proxy for a single team or one provider. A plain proxy is simpler.
- You need to confine what an agent does on a machine. Ambit does not confine what an agent does on a machine. Use a sandbox such as OpenShell, with Ambit as its only model endpoint: see [Run agents in a sandbox such as OpenShell](guides/sandbox-openshell.md).

## Next steps

- [What is an MCP gateway?](mcp-gateway.md): the idea, how it differs from an API gateway and an LLM gateway, and 10 questions to ask any MCP gateway. The [FAQ](/faq) has short answers.
- [Quick start](quick-start.md): install Ambit on a laptop with kind, add a free model and make a first call.
- [Concepts](concepts.md): the Ambit objects and how a request is checked.
- [Install on your cluster](install.md): single sign-on, TLS, your own ClickHouse and Valkey, Argo CD and a production checklist.
- Guides: [connect your coding agents](guides/coding-tools.md), [models per team](guides/models-per-team.md), [MCP servers with per-person sign-in](guides/mcp-apps.md), [asking for an MCP app and approving it](guides/request-an-app.md), [Claude Desktop with Ambit's models](guides/claude-desktop.md), [Claude Desktop with MCP tools](guides/claude-desktop-mcp.md), [spending limits](guides/spending-limits.md), [offboarding](guides/someone-leaves.md), [a quarterly access review](guides/access-review.md), [capturing the content of calls](guides/content-capture.md), [turning Ambit on without blocking anyone](guides/audit-only.md), [running agents in a sandbox such as OpenShell](guides/sandbox-openshell.md), and [connecting an OAuth MCP client](guides/oauth-mcp-client.md) (experimental).
- Use cases: [audit AI agent tool calls](use-cases/audit-ai-agent-tool-calls.md), [offboard people and their AI agents (experimental for agents)](use-cases/offboard-people-and-ai-agents.md), [control AI spend by team](use-cases/control-ai-spend-by-team.md), and [map Ambit to SOC 2, ISO 27001 and EU AI Act controls](use-cases/soc2-iso-27001-eu-ai-act-mapping.md) (a mapping, not a certificate).
- Comparisons, with sources and dates: [Ambit vs LiteLLM](compare/litellm.md), [Ambit vs agentgateway](compare/agentgateway.md) and [Ambit and ToolHive](compare/toolhive.md).
- Reference: [Models and providers](providers.md), [Personal API keys](api-keys.md), [The public front door](front-door.md) (experimental), [Agents](agents.md) (experimental), [OAuth sign-in for hosted MCP clients](oauth.md) (experimental), [MCP servers and apps](presets.md), [Budgets](budgets.md), [Model routing](routing.md), [Savings](savings.md), [Offboarding](offboarding.md), [Alerts](alerts.md), [Compliance and audits](compliance.md) and [Upgrading](upgrading.md).
