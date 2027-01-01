---
title: "Ambit docs: AI gateway stack, MCP gateway and LLM gateway"
sidebar_label: Ambit documentation
description: "Open-source AI gateway stack for enterprises: a self-hosted MCP gateway and LLM gateway for Kubernetes. Audit on by default; kill switch experimental."
slug: /
---

# Ambit documentation

**The AI gateway stack for enterprises.** Assembled, tested and security-reviewed. Open source. No paid edition.

Give each agent an owner, allowed tools, an audit trail, and a kill switch.

## What Ambit is

Ambit is an open-source AI gateway stack for enterprises, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (on by default) and a kill switch (experimental).

Ambit installs [agentgateway](https://agentgateway.dev), [ToolHive](https://github.com/stacklok/toolhive), Dex, Valkey and ClickHouse in your cluster and joins them; you can read and change each part. agentgateway handles the traffic and ToolHive runs the MCP servers. Ambit adds identity-provider access rules, a console, per-person app sign-in, budgets, audit and offboarding.

## Why you need it

AI agents now call company tools. Ambit answers four questions about them.

![Without Ambit: User01, User04 and User02 share one team API key and call models directly, an AI agent reaches work apps through a shared service account, User02's key still works after they left, there is no record and the cost appears on next month's bill. With Ambit: everyone passes the Ambit gateway, which checks who they are and what they may use. The agent has its own key, an owner and a list of allowed tools. Optional budgets limit each team and person per day, week or month. With audit on (default), every call is recorded, refusals too; delivery is best effort. User02's access stops within seconds of the SCIM deactivation. You can stop one agent (experimental).](./assets/brand/ambit-why.svg#gh-light-mode-only)
![Without Ambit: User01, User04 and User02 share one team API key and call models directly, an AI agent reaches work apps through a shared service account, User02's key still works after they left, there is no record and the cost appears on next month's bill. With Ambit: everyone passes the Ambit gateway, which checks who they are and what they may use. The agent has its own key, an owner and a list of allowed tools. Optional budgets limit each team and person per day, week or month. With audit on (default), every call is recorded, refusals too; delivery is best effort. User02's access stops within seconds of the SCIM deactivation. You can stop one agent (experimental).](./assets/brand/ambit-why-dark.svg#gh-dark-mode-only)

- **Who owns this agent, and what can it touch?** A named owner, its own key and a list of allowed tools. You can stop it on every gateway. Agents are experimental, and the stop time of the kill switch was measured only on a test cluster. [Agent control](/agent-control)
- **Which models and tools may each team use?** Rules from your company groups, and budgets per day, week or month. When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly. [Models, tools and budgets](/access)
- **A person left. Do their keys still work?** One SCIM deactivation ends their sessions and keys, and stops the agents that act as them. [Sign-in and offboarding](/sign-in)
- **What did the agent do?** Every call that reaches a gateway is recorded when audit is on (the default), refusals too; delivery is best effort. Prompts and answers are stored only if an admin opens a capture window. [Audit trail](/audit-trail)

## How Ambit is different

The whole stack, in your own cluster. The parts are free; joining them is the work. Ambit pins a version of every part and tests the parts together.

See [the full comparison](/compare), how Ambit compares with [LiteLLM](compare/litellm.md) and [agentgateway](compare/agentgateway.md), and [What is an MCP gateway?](mcp-gateway.md)

## Architecture

![Request path: people, coding agents and bots on hosted platforms (experimental, through the front door) call the Ambit gateway, built on agentgateway, which checks the caller and their access, asks the budget service (optional), guard (optional), token broker and router when needed, then forwards to AI models or MCP servers and sends audit records through the OpenTelemetry Collector to ClickHouse. Setup: your identity provider signs people in through Dex and reports leavers to the console by SCIM; admins use the console, which stores Ambit objects; ambit-controller turns them into gateway configuration.](./assets/brand/ambit-architecture.svg#gh-light-mode-only)
![Request path: people, coding agents and bots on hosted platforms (experimental, through the front door) call the Ambit gateway, built on agentgateway, which checks the caller and their access, asks the budget service (optional), guard (optional), token broker and router when needed, then forwards to AI models or MCP servers and sends audit records through the OpenTelemetry Collector to ClickHouse. Setup: your identity provider signs people in through Dex and reports leavers to the console by SCIM; admins use the console, which stores Ambit objects; ambit-controller turns them into gateway configuration.](./assets/brand/ambit-architecture-dark.svg#gh-dark-mode-only)

Blue is the path every request takes; grey is how admins and your identity provider set things up.

## Status: Alpha

Ambit is pre-1.0. The API is `ambitproject.dev/v1alpha1` and can change between releases.

| Tested | Not tested yet |
|---|---|
| Install and all features on kind, in CI on every pull request | Azure OpenAI, Amazon Bedrock and Vertex AI with real cloud accounts |
| Company sign-in through a test Keycloak, external ClickHouse and Valkey, GitOps with Argo CD | A 24-hour soak test (CI runs a 5-minute soak) |
| Request shapes for agents on hosted platforms, on a test cluster | Claude.ai, Copilot Studio and Grok Bot with live accounts |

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
- Use cases: [audit AI agent tool calls](use-cases/audit-ai-agent-tool-calls.md), [offboard people and their AI agents (experimental for agents)](use-cases/offboard-people-and-ai-agents.md), [control AI spend by team](use-cases/control-ai-spend-by-team.md), [cut AI agent token spend by limiting tools](use-cases/cut-agent-token-spend.md), and [map Ambit to SOC 2, ISO 27001 and EU AI Act controls](use-cases/soc2-iso-27001-eu-ai-act-mapping.md) (a mapping, not a certificate).
- Comparisons, with sources and dates: [Ambit vs LiteLLM](compare/litellm.md), [Ambit vs agentgateway](compare/agentgateway.md) and [Ambit and ToolHive](compare/toolhive.md).
- Reference: [Models and providers](providers.md), [Personal API keys](api-keys.md), [The public front door](front-door.md) (experimental), [Agents](agents.md) (experimental), [OAuth sign-in for hosted MCP clients](oauth.md) (experimental), [MCP servers and apps](presets.md), [Budgets](budgets.md), [Model routing](routing.md), [Savings](savings.md), [Offboarding](offboarding.md), [Alerts](alerts.md), [Compliance and audits](compliance.md) and [Upgrading](upgrading.md).
