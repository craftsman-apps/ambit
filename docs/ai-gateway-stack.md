---
title: "The AI gateway stack on Kubernetes, layer by layer"
sidebar_label: The AI gateway stack
description: "How to build an AI gateway on Kubernetes: the seven layers (traffic, MCP servers, sign-in, budgets, audit, guards, cluster policy), the open-source choices for each, and the joins between them that you must build and test."
---

# The AI gateway stack on Kubernetes, layer by layer

**Short answer.** An AI gateway on Kubernetes is not one program. A company that lets people and AI agents call models and tools needs seven layers: a **traffic gateway** for model, MCP and agent calls; a **runtime for MCP servers**; **company sign-in**; **budgets and rate limits**; an **audit trail**; **guards** on prompts and tool results; and **cluster policy** that keeps the parts apart. Each layer has good open-source projects. The hard part is the **joins** between them: sign-in must become keys, keys must get budgets and allowed tools, every refusal must reach the audit trail, and offboarding a person must reach every layer. You can build and join the layers yourself, install a stack that joins them (Ambit, Obot), or use a cloud service that runs a gateway for you (AWS, Cloudflare).

This page is written by the Ambit project. Ambit is one of the stacks described here. We name the other choices for each layer, with sources, and we say where others are stronger.

---

## What "AI gateway" means here

An AI gateway sits between the people and agents of a company and the AI services and tools they call. LiteLLM's FAQ defines it as "a single control point in front of many LLM providers" ([LiteLLM](https://www.litellm.ai/), read 2026-12-17). With AI agents, the gateway also carries **MCP** tool calls (Model Context Protocol) and calls between agents (A2A), so it has to know who the caller is, which tools it may use, and what it did.

Kubernetes has a working group for this: the AI Gateway Working Group, announced on 2026-03-09, which aims to define terms like "AI Gateway" for Kubernetes and the standards needed to manage AI traffic at the Gateway and HTTPRoute level ([Kubernetes blog](https://kubernetes.io/blog/2026/03/09/announcing-ai-gateway-wg/), [charter](https://www.kubernetes.dev/community/community-groups/wg/ai-gateway/charter/), read 2026-12-17). Routing to self-hosted inference workloads inside the cluster (your own GPUs or model servers) is a separate project, the [Gateway API Inference Extension](https://github.com/kubernetes-sigs/gateway-api-inference-extension) (Apache-2.0); it is not covered here.

---

## The seven layers

```
   people, coding tools, your agents, hosted AI platforms
                          │
   ┌──────────────────────▼───────────────────────┐
   │ 1 Traffic gateway   model · MCP · A2A calls  │◄── 3 Sign-in (who is calling)
   │   checks: identify → allow → guard → audit   │◄── 4 Budgets (how much)
   └───────┬──────────────────────────┬───────────┘──► 5 Audit trail (what happened)
           │                          │                6 Guards (what is in it)
   ┌───────▼────────┐        ┌────────▼────────┐
   │ model providers │        │ 2 MCP servers   │   7 Cluster policy around all of it:
   │ (outside)       │        │ (in the cluster)│     network rules, admission, secrets
   └────────────────┘        └─────────────────┘
```

### Layer 1. Traffic gateway

**Job.** Accept model, MCP and agent-to-agent calls; check the caller; route to the right provider or tool server; apply limits; write a record of each call.

| Project | What it is | Licence | Source (read 2026-12-17) |
|---|---|---|---|
| agentgateway | Rust proxy for model, MCP and A2A traffic, with its own UI. Ambit's traffic layer | Apache-2.0; Solo.io sells an Enterprise edition | [agentgateway.dev](https://agentgateway.dev/), [GitHub](https://github.com/agentgateway/agentgateway) |
| LiteLLM | One OpenAI-style API to 140+ model providers, spend per key and team; also MCP and A2A | MIT core; SSO above 5 users, SCIM, admin-change audit logs and Agent Identity need the Enterprise licence; next-call blocking works only for configured managed identities (GitHub names no single licence) | [litellm.ai](https://www.litellm.ai/), [Enterprise](https://docs.litellm.ai/docs/enterprise) |
| Agent Router (was Envoy AI Gateway) | Envoy-based router for models and MCP tools | Apache-2.0 | [GitHub](https://github.com/envoyproxy/ai-gateway) |
| Bifrost | Go gateway for model, MCP and agent traffic | Apache-2.0; Maxim sells Enterprise | [GitHub](https://github.com/maximhq/bifrost) |
| Portkey gateway | Model gateway with guardrails; Portkey is now part of Palo Alto Networks | MIT | [GitHub](https://github.com/Portkey-AI/gateway) |
| Kong Gateway | API gateway with AI plugins | Apache-2.0 (which AI features are paid was not checked) | [GitHub](https://github.com/Kong/kong) |

**What to check when you choose.** What a new key or token may reach **before** you write any rule (agentgateway: "By default, all tool access is allowed" ([tool access](https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/)); LiteLLM's key form: "Leave empty to allow access to all models" ([litellm.ai](https://www.litellm.ai/)); an empty virtual-key model list adds no key-level limit, while team and managed-agent allow lists still apply ([access inheritance](https://docs.litellm.ai/docs/proxy/access_management/inheritance)))). Whether per-tool rules exist for MCP. Whether every refusal is logged with the caller.

### Layer 2. Runtime for MCP servers

**Job.** Run the MCP servers your company adds (from container images) next to the gateway, so that only the gateway reaches them, and keep their tool lists from changing without review.

| Project | What it is | Licence | Source |
|---|---|---|---|
| ToolHive | Runs and manages MCP servers: desktop app, Kubernetes operator, registry, virtual MCP gateway. Ambit's MCP runtime | Apache-2.0; Stacklok sells Enterprise | [toolhive.dev](https://toolhive.dev/), [GitHub](https://github.com/stacklok/toolhive) |
| Docker MCP Gateway | Runs MCP servers as containers from Docker's catalog | MIT | [GitHub](https://github.com/docker/mcp-gateway) |
| Microsoft MCP Gateway | Reverse proxy and lifecycle for MCP servers on Kubernetes | MIT | [GitHub](https://github.com/microsoft/mcp-gateway) |
| IBM ContextForge | Gateway and registry in front of MCP, A2A and REST/gRPC APIs | Apache-2.0 | [GitHub](https://github.com/IBM/mcp-context-forge) |
| Obot | MCP gateway with hosted MCP servers and a catalog (also a unified LLM gateway since v0.28; see "Stacks" below) | MIT | [GitHub](https://github.com/obot-platform/obot) |

**What to check.** Can a server be pinned to an image digest? Who approves a new server? Does each server get its own network rule? What happens when a server changes a tool's description after approval (a "rug pull")? For Obot: an Obot-managed vMCP keeps a snapshot of its catalog entry until an owner applies an update, while a Git-managed vMCP refreshes on catalog sync ([Obot docs](https://docs.obot.ai/mcp-gateway/publish)).

### Layer 3. Company sign-in

**Job.** Turn your identity provider's accounts and groups into something the gateway can check: tokens for people, keys for scripts and agents, and OAuth for hosted AI platforms that connect to your tools.

| Project | What it is | Licence | Source |
|---|---|---|---|
| Dex | OIDC bridge to your identity provider (OIDC, SAML, LDAP, GitHub and others). Ambit's sign-in | Apache-2.0 | [GitHub](https://github.com/dexidp/dex) |
| Keycloak | Full identity and access server | Apache-2.0 | [GitHub](https://github.com/keycloak/keycloak) |
| Ory Hydra | OAuth 2.0 and OpenID Connect server; Ambit uses it for hosted platforms (experimental, off by default) | Apache-2.0 | [GitHub](https://github.com/ory/hydra) |

**What to check.** SCIM: when a person is deactivated, does anything reach the gateway? Obot supports SCIM for Okta, Entra ID and OneLogin ([Obot v0.28.0](https://obot.ai/blog/obot-platform-v0-28-0-release)). Groups: are they read at sign-in only, or kept current? Agents: does an agent need an account in your identity provider (Okta for AI Agents and Microsoft Entra Agent ID are commercial options that do this inside their own platforms)?

### Layer 4. Budgets and rate limits

**Job.** Count requests and estimated spend per person, group and agent, shared by every gateway replica, and refuse calls over the limit.

| Project | What it is | Licence | Source |
|---|---|---|---|
| envoyproxy/ratelimit | Rate-limit service for Envoy-based proxies. Ambit's counter service | Apache-2.0 | [GitHub](https://github.com/envoyproxy/ratelimit) |
| Valkey | Key-value store, the Linux Foundation fork of Redis. Ambit's counter store | BSD-3-Clause | [GitHub](https://github.com/valkey-io/valkey) |
| Limitador | Rate limiter from the Kuadrant project | Apache-2.0 | [GitHub](https://github.com/Kuadrant/limitador) |
| Built into the gateway | LiteLLM (budgets per key, team, org; some are Enterprise) | as above | as above |

**What to check.** What happens when the counter store is down: are calls let through (fail open) or refused (fail closed)? Do budgets survive a restart?

### Layer 5. Audit trail

**Job.** Record every call, **refusals included**, with the person or agent, the owner and the reason, and keep it for an auditor without storing prompts nobody agreed to store.

| Project | What it is | Licence | Source |
|---|---|---|---|
| OpenTelemetry Collector | Receives and forwards the gateway's access records; can copy them to your SIEM. Ambit's pipeline | Apache-2.0 | [GitHub](https://github.com/open-telemetry/opentelemetry-collector-contrib) |
| ClickHouse | Column store for the records. Ambit's store | Apache-2.0 | [GitHub](https://github.com/ClickHouse/ClickHouse) |
| OpenSearch | Search store for logs | Apache-2.0 | [GitHub](https://github.com/opensearch-project/OpenSearch) |
| Grafana Loki | Log store | AGPL-3.0 | [GitHub](https://github.com/grafana/loki) |
| Langfuse | Traces and evaluations of agent quality; stores prompts and answers by design. A different job from a security audit trail | MIT core (GitHub names no single licence) | [langfuse.com](https://langfuse.com/) |

**What to check.** Are refused calls recorded, or only accepted ones? Is delivery guaranteed or best effort, and how many records are lost when the collector restarts? Who can read stored content?

### Layer 6. Guards on prompts and tool results

**Job.** Mask personal data in tool results, refuse prompts that match patterns you choose, and catch prompt injection in tool output.

| Project | What it is | Licence | Source |
|---|---|---|---|
| Presidio | Finds and masks personal data | MIT | [GitHub](https://github.com/data-privacy-stack/presidio) |
| LLM Guard | Scanners for prompts and answers | MIT | [GitHub](https://github.com/protectai/llm-guard) |
| NeMo Guardrails | Programmable guardrails for LLM apps | see repository | [GitHub](https://github.com/NVIDIA/NeMo-Guardrails) |
| Built into the gateway | agentgateway (regex, moderation, cloud guards, webhook), Ambit's guard (masking, prompt guard, injection guard, experimental) | as above | as above |

**What to check.** The added time for long prompts: coding agents send the whole conversation again with every call, so prompts of hundreds of kilobytes are normal.

### Layer 7. Cluster policy

**Job.** Keep the parts apart: an MCP server must not reach the budget counters, the sign-in server's admin port or another server; only the right accounts may change the gateway's objects.

| Tool | What it does | Licence | Source |
|---|---|---|---|
| Kubernetes NetworkPolicy | Network rules between pods; acts only with a network plugin that enforces it (for example Cilium or Calico) | Apache-2.0 (Kubernetes, Cilium) | [Cilium](https://github.com/cilium/cilium) |
| ValidatingAdmissionPolicy | Built-in admission rules in CEL | Apache-2.0 | Kubernetes |
| Kyverno, OPA Gatekeeper | Policy engines | Apache-2.0 | [Kyverno](https://github.com/kyverno/kyverno), [Gatekeeper](https://github.com/open-policy-agent/gatekeeper) |
| External Secrets Operator | Provider keys from your secret store | Apache-2.0 | [GitHub](https://github.com/external-secrets/external-secrets) |

---

## The joins: what you build between the layers

Each layer above works alone. A company needs them to work **together**. These are the joins, what breaks without each, and a test you can run.

| Join | What must happen | What breaks without it | Test |
|---|---|---|---|
| **Sign-in → keys** | A person signs in and gets a personal key; an agent gets its own key with a named owner; each key has an end date | Shared service accounts; nobody can say for whom a call was made | Create a key; check that the audit record names the person or the agent and its owner |
| **Keys → allowed models and tools** | A new key or agent reaches **nothing** until a rule names it; rules come from identity-provider groups, down to single tools | A new key reaches every model and every tool | Call a model and a tool with a brand-new key: both must be refused |
| **Keys → budgets** | Every key's calls count against the person's and the group's budget, on every replica | One key on a laptop spends the month's budget | Send calls over a small budget through two replicas; the refusal must come at the limit, not at twice the limit |
| **Refusals → audit** | Every refusal, at every layer (sign-in, console, gateway, guard, budget), is recorded with who and why | The calls an auditor cares most about are the ones missing | Make one refusal of each kind; count the records |
| **Offboarding → every layer** | One deactivation in the identity provider ends sessions, keys, app grants at each vendor, and the agents that act for the person; a report counts calls accepted afterwards | The account is disabled; the keys and agents keep working | Deactivate a test person while a script calls with their key; count accepted calls after the deactivation (it should be 0) |
| **New MCP server → review and its own network rule** | A server is pinned by image digest, approved by a second person, and gets a network rule that admits only its own proxy | Unknown code runs with company tokens and can reach other servers | From one server pod, try to reach another server pod, the counter store and the sign-in admin port |
| **Stop one agent → every replica** | A stop is done only when every gateway replica has confirmed it, and calls after the request are counted | "Stopped" in the console while a replica still accepts calls | Stop an agent while it calls every 25 ms; record the first refusal and the confirmation time |
| **Upgrade → all layers together** | When any of the projects above releases (several do every month), the joins are tested again before the new version runs | A minor upstream change silently breaks a join; upstream security fixes wait | Upgrade one part under traffic, run every test above, roll back |

---

## Three ways to get the stack

| | Build and join it yourself | Install a stack that joins it | Use a cloud gateway |
|---|---|---|---|
| **Examples** | Any choice per layer above; an AI coding agent can write the first setup | **Ambit** (agentgateway, ToolHive, Dex, ratelimit, Valkey, OpenTelemetry Collector, ClickHouse; Apache-2.0, no paid edition), **Obot** (MCP gateway, unified LLM gateway since v0.28, hosted MCP servers, catalog, SCIM for Okta, Entra ID and OneLogin, audit log; MIT; Community free up to 100 users; enterprise sign-in needs the free Community registration or a paid edition) | **AWS Bedrock AgentCore Gateway** (a fully managed AI gateway for tools, agents and model calls), **Cloudflare AI Gateway** (managed model gateway: caching, rate limits, logs, guardrails, data-loss rules; spend limits are marked deprecated, and guardrails and data-loss rules are Beta) |
| **Where it runs** | Your cluster | Your cluster (Obot also offers hosting) | The vendor's cloud |
| **Can you read and change it** | Yes | Yes | No: you configure it |
| **Who tests the joins and follows upstream releases** | You, for every release of every part | The stack project, once for all users; check what it publishes | The vendor |
| **Best for** | Teams with unusual needs and time to own every join | Platform teams on Kubernetes that need the whole stack and want to read every part | Teams that want no servers and accept the vendor's limits |

Sources: [Obot](https://obot.ai/), [AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html), [Cloudflare AI Gateway](https://developers.cloudflare.com/ai-gateway/), read 2026-12-17. AWS's own reference design for a multi-provider model gateway deploys LiteLLM on Amazon ECS or EKS ([AWS Solutions Library](https://aws.amazon.com/solutions/guidance/multi-provider-generative-ai-gateway-on-aws)), which is the "build it yourself" path with one part.

**If you need only one API for many models**, you do not need a stack: LiteLLM alone is simpler (one container and PostgreSQL). The stack matters when you also need MCP tools, company sign-in, budgets per group, an audit trail and control of agents.

---

## If an AI agent builds the stack for you

An AI coding agent can write the Helm values and the glue for these layers in an afternoon. That is the cheap part. Three things are not:

1. **Checking the result.** One 2026 study of GPT-4o and Gemini 2.0 Flash, on 89 synthetic scenarios built around insecure patterns, found that, without an explicit request for secure code, only 7% of the generated infrastructure scripts were secure (with that request, 17% for GPT-4o and 8% for Gemini), and that a general prompt left more than half of security defects undetected in real GitHub repositories ([arXiv 2602.03648](https://arxiv.org/html/2602.03648), read 2026-12-17).
2. **Load.** Nobody knows the breaking point of a stack that exists in one company only.
3. **Every month after.** Each layer's project releases on its own schedule, sometimes with security fixes. Someone has to read each release, upgrade, and run the join tests again.

Whichever path you take, run the tests in "The joins" table after the install and after every upgrade.

---

## Ambit's choices, with the versions pinned in the charts of this build

These parts are pinned in the charts of this build:

The versions table is generated from charts/ambit when the site is built.

Install on a laptop: `ambit local up`. On a cluster: `ambit init`, then `ambit install -f values.yaml`, then `ambit check`. See [Install on your cluster](/docs/install). Ambit is alpha; agents, OAuth sign-in and the public front door are experimental in 0.8.x.

---

## Sources

All pages were read on 2026-12-17, and GitHub licence and creation-date fields with the GitHub API on the same date.

- Kubernetes AI Gateway Working Group: https://kubernetes.io/blog/2026/03/09/announcing-ai-gateway-wg/ and https://www.kubernetes.dev/community/community-groups/wg/ai-gateway/charter/
- LiteLLM: https://www.litellm.ai/, https://docs.litellm.ai/docs/enterprise, https://docs.litellm.ai/docs/proxy/access_management/llm, https://docs.litellm.ai/docs/proxy/access_management/inheritance, https://docs.litellm.ai/docs/proxy/agent_identity/overview and https://docs.litellm.ai/docs/proxy/agent_identity/best_practices
- agentgateway: https://agentgateway.dev/, https://agentgateway.dev/docs/kubernetes/latest/documentation/mcp/tool-access/ and https://agentgateway.dev/enterprise/
- ToolHive: https://toolhive.dev/
- Obot: https://obot.ai/, https://obot.ai/pricing, https://obot.ai/blog/obot-platform-v0-28-0-release/, https://docs.obot.ai/configuration/auth-providers/ and https://docs.obot.ai/mcp-gateway/publish/
- AWS Bedrock AgentCore Gateway: https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html
- AWS Guidance for Multi-Provider Generative AI Gateway: https://aws.amazon.com/solutions/guidance/multi-provider-generative-ai-gateway-on-aws
- Cloudflare AI Gateway: https://developers.cloudflare.com/ai-gateway/
- "Can Developers rely on LLMs for Secure IaC Development?": https://arxiv.org/html/2602.03648
- Licences and repository dates: the GitHub licence and created_at fields of the repositories named above, read with the GitHub API.
- Ambit: `charts/ambit/Chart.yaml`, `charts/ambit/values.yaml` and `deploy/crds/` on main (b400ed52); the versions table is generated from the same files of the build commit.
