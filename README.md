<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/ambit-logo-dark.svg">
    <img alt="Ambit" src="docs/assets/brand/ambit-logo.svg" width="260">
  </picture>
</p>

<p align="center"><b>The enterprise control proxy for AI agents</b><br>Give each agent an owner, allowed tools, an audit trail, and a kill switch.</p>

<p align="center"><a href="https://github.com/craftsman-apps/ambit/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/craftsman-apps/ambit?sort=semver"></a> <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/github/license/craftsman-apps/ambit"></a> <a href="https://ambitproject.dev/docs/"><img alt="Documentation: ambitproject.dev" src="https://img.shields.io/badge/docs-ambitproject.dev-blue"></a> <a href="https://scorecard.dev/viewer/?uri=github.com/craftsman-apps/ambit"><img alt="OpenSSF Scorecard" src="https://api.scorecard.dev/projects/github.com/craftsman-apps/ambit/badge"></a> <a href="https://www.bestpractices.dev/projects/18515"><img alt="OpenSSF Best Practices" src="https://www.bestpractices.dev/projects/18515/badge"></a> <a href="#status-alpha"><img alt="Status: alpha" src="https://img.shields.io/badge/status-alpha-orange"></a></p>

<p align="center">
  <a href="https://ambitproject.dev/docs/">Documentation</a> ·
  <a href="https://ambitproject.dev/docs/quick-start">Quick start</a> ·
  <a href="https://ambitproject.dev/docs/install">Install on your cluster</a> ·
  <a href="https://ambitproject.dev/faq">FAQ</a> ·
  <a href="https://ambitproject.dev/docs/mcp-gateway">What is an MCP gateway?</a> ·
  How Ambit compares with <a href="https://ambitproject.dev/docs/compare/litellm">LiteLLM</a> and <a href="https://ambitproject.dev/docs/compare/agentgateway">agentgateway</a> ·
  <a href="SECURITY.md">Security</a>
</p>

## What Ambit is

Ambit is an open-source control proxy for AI agents, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (on by default) and a kill switch (experimental).

Ambit is a self-hosted gateway, built on agentgateway, ToolHive and other open-source projects, that controls a company's use of AI. It decides who may use which AI models and which work apps (through MCP), sets spending limits, keeps an audit record, and removes access when someone leaves the company.

Ambit is built on agentgateway: a self-hosted control proxy that helps a company monitor, limit and audit the AI agents that call its tools. Each agent has an owner, a list of the tools it may use, and its own keys. With audit on (it is on by default, and delivery of records is best effort), every call is recorded with the agent and its owner, and an admin can export evidence of a stop. An admin, or the owner of a person's agent, can stop the agent (the kill switch is experimental, and its stop time was measured only on a test cluster). Agents on hosted platforms that can call an HTTPS MCP address with an API key in the `x-api-key` or `Authorization: Bearer` header (the guides cover Grok Bot and Copilot Studio as examples) can connect through an optional public front door. Agents and the front door are experimental in 0.10.x, and the request shapes are tested on a test cluster, not yet with a live platform account.

[agentgateway](https://agentgateway.dev) handles the traffic and [ToolHive](https://github.com/stacklok/toolhive) runs the MCP servers. Ambit adds identity-provider access rules, a console, per-person app sign-in, budgets, audit and offboarding, in one Helm chart.

## Why Ambit

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/ambit-why-dark.svg">
  <img alt="Without Ambit: User01, User04 and User02 share one team API key and call models directly, an AI agent reaches work apps through a shared service account, User02's key still works after they left, there is no record and the cost appears on next month's bill. With Ambit: everyone passes the Ambit gateway, which checks who they are, what they may use and their daily limit, records every call, and refuses User02." src="docs/assets/brand/ambit-why.svg" width="100%">
</picture>

| Without Ambit | With Ambit |
|---|---|
| Each team shares one provider API key, copied into scripts and laptops. | People sign in, or use a personal API key. Provider keys stay inside Ambit. |
| Anyone who has the key can use any model. | Access rules based on your identity provider's groups decide which models and MCP servers each team may use. |
| AI agents connect to work apps on their own, often through one shared service account. | Every MCP call passes one gateway. People connect their own app accounts, tools are checked, and personal data in results is masked. |
| The cost shows up on next month's bill. | Limits per group and per person, in requests per day or minute, or estimated dollars per day, week or month. |
| Nobody can say who sent what to which model. | With audit on (the default since 0.9.0), every call is recorded with the person who made it, refusals included; delivery of records is best effort. |
| Someone leaves, and their keys work until someone remembers to rotate them. | The identity provider disables them, and their keys, sessions and app sign-ins stop at once. |

## Architecture

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/ambit-architecture-dark.svg">
  <img alt="Request path: clients call one Ambit gateway, built on agentgateway, which checks the caller and their access, asks the budget service, guard, token broker and router as needed, then forwards to AI models or MCP servers and sends audit records through the OpenTelemetry Collector to ClickHouse. Setup: your identity provider signs people in through Dex and reports leavers to the console by SCIM; admins use the console, which stores Ambit objects; ambit-controller turns them into gateway configuration." src="docs/assets/brand/ambit-architecture.svg" width="100%">
</picture>

Blue is the path every request takes; grey is how admins and your identity provider set things up.

## Features

- **Approved models for coding tools.** Claude Code, Cursor and SDKs call your models through one address, with a personal API key or a token from your identity provider.
- **Models per team.** Access rules map identity-provider groups to models. Once a rule exists for a model or tool, access is denied unless a rule allows it.
- **MCP servers with per-person sign-in.** People connect their own account to an app (for example GitHub or Slack). An admin chooses which tools of each MCP server a group may call.
- **Budgets.** Limits per group and per person, in requests per day or minute and estimated dollars per day, week or month.
- **Offboarding.** When the identity provider deactivates someone, Ambit revokes their sessions, API keys and stored app grants.

With audit on (the default since 0.9.0; delivery of records is best effort), every call is kept in an audit log with the person who made it, refusals included, and shown in the console.

## Quick start

On a laptop with Docker (macOS, Linux, or Windows with WSL 2):

```sh
brew install craftsman-apps/tap/ambit    # or: curl -fsSL https://ambitproject.dev/install.sh | sh
ambit local up
```

`ambit local up` creates a local kind cluster, installs Ambit for testing only (plain HTTP, one gateway replica), adds a model and an access rule, makes a first call, and prints the console address and the sign-in.
The [full guide](https://ambitproject.dev/docs/quick-start) has the other install methods (PowerShell, npm, `go install`) and the next steps.

## Status: Alpha

Ambit is pre-1.0. The API is `ambitproject.dev/v1alpha1` and can change between releases.

| Tested | Not tested yet |
|---|---|
| Install and all features on kind, in CI on every pull request | Azure OpenAI, Amazon Bedrock and Vertex AI with real cloud accounts |
| Company sign-in through a test Keycloak, external ClickHouse and Valkey, GitOps with Argo CD | A 24-hour soak test (CI runs a 5-minute soak) |
| Request shapes for agents on hosted platforms, on a test cluster | Claude.ai, Copilot Studio and Grok Bot with live accounts |

## When not to use Ambit

- You need a hosted service. Ambit runs only in your Kubernetes cluster.
- You do not run Kubernetes. Ambit is installed with Helm and has no other install method.
- You need a stable API today. Wait for a release after `v1alpha1`.
- You need one proxy for a single team or one provider. A plain proxy is simpler.

## Documentation

- [Quick start](https://ambitproject.dev/docs/quick-start) and [Install on your cluster](https://ambitproject.dev/docs/install)
- [Concepts](https://ambitproject.dev/docs/concepts)
- [Models and providers](https://ambitproject.dev/docs/providers) · [Personal API keys](https://ambitproject.dev/docs/api-keys)
- [MCP servers and apps](https://ambitproject.dev/docs/presets) · [Budgets](https://ambitproject.dev/docs/budgets) · [Offboarding](https://ambitproject.dev/docs/offboarding)
- [Upgrading](https://ambitproject.dev/docs/upgrading)

## Credits

Ambit is built on these projects. Each keeps its own licence.

| Project | Use in Ambit | Licence |
|---|---|---|
| [agentgateway](https://github.com/agentgateway/agentgateway) | LLM and MCP traffic | Apache-2.0 |
| [ToolHive](https://github.com/stacklok/toolhive) | Runs MCP servers | Apache-2.0 |
| [Dex](https://github.com/dexidp/dex) | Sign-in and tokens | Apache-2.0 |
| [Gateway API](https://github.com/kubernetes-sigs/gateway-api) | Routing objects | Apache-2.0 |
| [ClickHouse](https://github.com/ClickHouse/ClickHouse) | Audit storage | Apache-2.0 |
| [OpenTelemetry Collector](https://github.com/open-telemetry/opentelemetry-collector-contrib) | Audit pipeline | Apache-2.0 |
| [Valkey](https://github.com/valkey-io/valkey) | Budget counters | BSD-3-Clause |
| [envoyproxy/ratelimit](https://github.com/envoyproxy/ratelimit) | Budget enforcement | Apache-2.0 |
| [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) | Preset checks and test MCP servers | Apache-2.0 (older code MIT) |
| Kubernetes client libraries, controller-runtime, CEL-go | Controller and rules | Apache-2.0 |
| React, TanStack, Tailwind CSS, Radix UI | Console front end | MIT |
| IBM Plex (Fontsource) | Console fonts | SIL OFL 1.1 |

## Contributing, security, licence

- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md). Conduct: [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
- Security: report vulnerabilities privately, see [SECURITY.md](SECURITY.md).
- Licence: Apache-2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE).
