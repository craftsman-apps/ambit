---
title: "What we believe"
description: "The Ambit project believes that an AI gateway for a company is seven jobs, that open-source projects already do each job well, and that the hard work is joining them and checking the result at every release. Ambit does that work once, in the open, so that a company can read and change its own AI gateway cluster."
date: 2026-12-14
authors: [ambit]
tags: [point-of-view]
image: /img/blog/what-we-believe.png
slug: /what-we-believe
---

**Short answer.** The Ambit project believes that an AI gateway for a company is seven jobs, that open-source projects already do each job well, and that the hard work is joining them and checking the result at every release. Ambit does that work once, in the open, so that a company can read and change its own AI gateway cluster.

## The parts are good, and they are free

A company that lets people and AI agents call models and tools needs a traffic gateway, a runtime for MCP servers, company sign-in, budgets, an audit trail, guards and cluster policy. LiteLLM, agentgateway, ToolHive, Dex, Valkey, ClickHouse and others do these jobs well, under open-source licences. We do not think a company should write its own version of any of them. Ambit is built from them, and says so on every page.

## The work is in the joins

A join is the place where one part must agree with another: sign-in must become keys, keys must get budgets and allowed tools, every refusal must reach the audit trail, and offboarding a person must reach every part. No single project owns a join, so each company that builds its own stack builds them again. We think joins are where an AI gateway fails, so that is where we spend our time.

## Writing is cheap now; checking is not

An AI coding agent can write the setup for a stack in an afternoon. It cannot give you a security review of the joins, a load test of the joined stack, or a new test each time one of the parts releases. Those need real clusters, attack cases and time. One shared set of checks, made in the open, is worth more than one private set in each company.

## You should be able to see and change your own gateway

Hosted gateways, such as AWS Bedrock AgentCore Gateway and Cloudflare AI Gateway, are good products that remove the work of running a gateway. In exchange, you configure the service and the vendor runs it. Ambit runs in your own Kubernetes cluster, and every part is a normal open-source project that you can read, list with `kubectl` and change. If you want no servers, use a hosted gateway; our comparison pages say so.

## What we promise, and what we do not

- **Open source, no paid edition.** Every feature is Apache-2.0. There is no paid support and no service-level agreement: your team is responsible for the system it runs.
- **Alpha.** The first release was on 2026-10-12, and the API (`v1alpha1`) can change between releases.
- **Fair to others.** Every statement about another project has a source and the date we read it, and each comparison says where the other project is stronger.
- **Accountability, in the product sense.** Every call has a person or an agent, and every agent has an owner.

## How we show it: Ambit Proven

Ambit Proven is the name of our verification suite. Today, every change that touches security gets a security review before it is merged, and end-to-end tests run on a cluster in the merge queue. On 2026-12-14, 15 security advisories were published, each with the version that fixes it. Planned for 0.9.0, and not done today: recognised outside checks, measurements for every release, and a public report for each release. We will not call a check done before it is.

## Sources

All pages, URLs and GitHub licence fields below were read on 2026-12-17.

- Amazon Bedrock AgentCore Gateway: https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html
- Cloudflare AI Gateway: https://developers.cloudflare.com/ai-gateway/
- Ambit security advisories: https://github.com/craftsman-apps/ambit/security/advisories
- Open-source projects named in this post (their licences and repositories): https://github.com/BerriAI/litellm, https://github.com/agentgateway/agentgateway, https://github.com/stacklok/toolhive, https://github.com/dexidp/dex, https://github.com/valkey-io/valkey, https://github.com/ClickHouse/ClickHouse and https://github.com/open-telemetry/opentelemetry-collector-contrib
- GitHub licence fields, read with the GitHub API on 2026-12-17: https://api.github.com/repos/BerriAI/litellm, https://api.github.com/repos/agentgateway/agentgateway, https://api.github.com/repos/stacklok/toolhive, https://api.github.com/repos/dexidp/dex, https://api.github.com/repos/valkey-io/valkey, https://api.github.com/repos/ClickHouse/ClickHouse and https://api.github.com/repos/open-telemetry/opentelemetry-collector-contrib

## Related docs

- [What is an MCP gateway?](/docs/mcp-gateway)
- [The AI gateway stack on Kubernetes, layer by layer](/docs/ai-gateway-stack)
- [Compliance and audits](/docs/compliance)
- [Upgrading](/docs/upgrading)

*Written by the Ambit project.*
