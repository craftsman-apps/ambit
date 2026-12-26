<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/ambit-logo-dark.svg">
    <img alt="Ambit" src="docs/assets/brand/ambit-logo.svg" width="260">
  </picture>
</p>

<p align="center"><b>The AI gateway stack for enterprises.</b><br>Assembled, tested and security-reviewed.<br>Open source. No paid edition.</p>

<p align="center">Give each agent an owner, allowed tools, an audit trail, and a kill switch.</p>

<p align="center"><a href="https://github.com/craftsman-apps/ambit/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/craftsman-apps/ambit?sort=semver"></a> <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/github/license/craftsman-apps/ambit"></a> <a href="https://ambitproject.dev/docs/"><img alt="Documentation: ambitproject.dev" src="https://img.shields.io/badge/docs-ambitproject.dev-blue"></a> <a href="https://scorecard.dev/viewer/?uri=github.com/craftsman-apps/ambit"><img alt="OpenSSF Scorecard" src="https://api.scorecard.dev/projects/github.com/craftsman-apps/ambit/badge"></a> <a href="https://www.bestpractices.dev/projects/18515"><img alt="OpenSSF Best Practices" src="https://www.bestpractices.dev/projects/18515/badge"></a> <a href="#status-alpha"><img alt="Status: alpha" src="https://img.shields.io/badge/status-alpha-orange"></a></p>

<p align="center">
  <a href="https://ambitproject.dev/docs/">Documentation</a> ·
  <a href="https://ambitproject.dev/docs/quick-start">Quick start</a> ·
  <a href="https://ambitproject.dev/docs/install">Install on your cluster</a> ·
  <a href="https://ambitproject.dev/stack">The stack</a> ·
  <a href="https://ambitproject.dev/compare">Compare</a> ·
  <a href="https://ambitproject.dev/proven">Ambit Proven</a> ·
  <a href="https://ambitproject.dev/faq">FAQ</a> ·
  <a href="SECURITY.md">Security</a>
</p>

## What Ambit is

Ambit is an open-source AI gateway stack for enterprises, a self-hosted MCP gateway and LLM gateway for Kubernetes that gives each agent an owner, a list of allowed tools, an audit trail (on by default) and a kill switch (experimental).

Ambit installs [agentgateway](https://agentgateway.dev), [ToolHive](https://github.com/stacklok/toolhive), Dex, Valkey and ClickHouse in your cluster and joins them; you can read and change each part. agentgateway handles the traffic and ToolHive runs the MCP servers. Ambit adds identity-provider access rules, a console, per-person app sign-in, budgets, audit and offboarding.

## Why you need it

AI agents now call company tools. Ambit answers four questions about them.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/ambit-why-dark.svg">
  <img alt="Without Ambit: User01, User04 and User02 share one team API key and call models directly, an AI agent reaches work apps through a shared service account, User02's key still works after they left, there is no record and the cost appears on next month's bill. With Ambit: everyone passes the Ambit gateway, which checks who they are and what they may use. The agent has its own key, an owner and a list of allowed tools. Optional budgets limit each team and person per day, week or month. With audit on (default), every call is recorded, refusals too; delivery is best effort. User02's access stops within seconds of the SCIM deactivation. You can stop one agent (experimental)." src="docs/assets/brand/ambit-why.svg" width="100%">
</picture>

- **Who owns this agent, and what can it touch?** A named owner, its own key and a list of allowed tools. You can stop it on every gateway. Agents are experimental, and the stop time of the kill switch was measured only on a test cluster. [Agent control](https://ambitproject.dev/agent-control)
- **Which models and tools may each team use?** Rules from your company groups, and budgets per day, week or month. When a request needs approval, a different person must approve it; nobody approves their own request. An admin can still add a server directly. [Models, tools and budgets](https://ambitproject.dev/access)
- **A person left. Do their keys still work?** One SCIM deactivation ends their sessions and keys, and stops the agents that act as them. [Sign-in and offboarding](https://ambitproject.dev/sign-in)
- **What did the agent do?** Every call that reaches a gateway is recorded when audit is on (the default), refusals too; delivery is best effort. Prompts and answers are stored only if an admin opens a capture window. [Audit trail](https://ambitproject.dev/audit-trail)

## How Ambit is different

The whole stack, in your own cluster. The parts are free; joining them is the work. Ambit pins a version of every part and tests the parts together.

See [the full comparison](https://ambitproject.dev/compare), how Ambit compares with [LiteLLM](https://ambitproject.dev/docs/compare/litellm) and [agentgateway](https://ambitproject.dev/docs/compare/agentgateway), and [What is an MCP gateway?](https://ambitproject.dev/docs/mcp-gateway)

## Architecture

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/ambit-architecture-dark.svg">
  <img alt="Request path: people, coding agents and bots on hosted platforms (experimental, through the front door) call the Ambit gateway, built on agentgateway, which checks the caller and their access, asks the budget service (optional), guard (optional), token broker and router when needed, then forwards to AI models or MCP servers and sends audit records through the OpenTelemetry Collector to ClickHouse. Setup: your identity provider signs people in through Dex and reports leavers to the console by SCIM; admins use the console, which stores Ambit objects; ambit-controller turns them into gateway configuration." src="docs/assets/brand/ambit-architecture.svg" width="100%">
</picture>

Blue is the path every request takes; grey is how admins and your identity provider set things up.

## Features

- **Approved models for coding tools.** Claude Code, Cursor and SDKs call your models through one address, with a personal API key or a token from your identity provider. Model provider keys stay inside Ambit.
- **Denied unless allowed.** In enforcing mode, a new person, key or agent reaches no model and no tool until a rule allows it.
- **MCP servers with per-person sign-in.** People connect their own account to an app (for example GitHub or Slack). An admin chooses which tools of each MCP server a group may call.
- **Budgets.** Limits per group and per person, in requests per day or minute and estimated dollars per day, week or month, once `limits.enabled` is true.
- **Masking.** Personal data in the results of MCP tools is masked only when the guard is on (`protection.enabled`); it is off by default, and [errors and notifications are not masked](https://ambitproject.dev/docs/concepts#masking).
- **Offboarding.** Ambit also asks each app vendor to revoke the person's stored app grants; [some vendors cannot be asked](https://ambitproject.dev/sign-in).
- **Stopping an agent (experimental).** An admin, or the owner of a person's agent, can stop it, and an admin can export evidence of the stop.
- **Agents on hosted platforms (experimental).** An optional public front door lets agents connect when they can call an HTTPS MCP address with an API key in the `x-api-key` or `Authorization: Bearer` header. The guides cover Grok Bot and Copilot Studio as examples; the request shapes are tested on a test cluster, not yet with a live platform account.

## Ambit Proven

Security and speed, measured. Attack tests, measurements and supply-chain checks, with every result published. See [Ambit Proven](https://ambitproject.dev/proven).

## Quick start

On a laptop with Docker (macOS, Linux, or Windows with WSL 2):

```sh
brew install craftsman-apps/tap/ambit    # or: curl -fsSL https://ambitproject.dev/install.sh | sh
ambit local up
```

`ambit local up` creates a local kind cluster, installs Ambit for testing only (plain HTTP, one gateway replica), adds a model and an access rule, makes a first call, and prints the console address and the sign-in.
The [full guide](https://ambitproject.dev/docs/quick-start) has the other install methods (PowerShell, npm, `go install`) and the next steps.

On [your own cluster](https://ambitproject.dev/docs/install) you need Kubernetes 1.30 or later, DNS names, a TLS certificate and your identity provider:

```sh
ambit init                      # writes values.yaml; create the Secrets it names
ambit install -f values.yaml
ambit check
```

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
