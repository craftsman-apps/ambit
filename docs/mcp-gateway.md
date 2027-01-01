---
title: "What is an MCP gateway? A plain explanation and 10 questions"
description: An MCP gateway (also called an MCP proxy) sits between AI agents and MCP servers. What it does, how it differs from API and LLM gateways, and a checklist.
---

# What is an MCP gateway?

An **MCP gateway** is a proxy that sits between AI agents and the MCP servers they call. It checks who is calling, decides which tools that caller may use, and keeps a record of each call. Some documents call the same thing an **MCP proxy**. This page explains what it does, how it differs from two similar things, and gives you 10 questions to ask about any MCP gateway, ours included.

MCP is the Model Context Protocol, an open protocol with which an AI agent calls tools on a server: read a ticket, send a message, create a file. See [modelcontextprotocol.io](https://modelcontextprotocol.io). Without a gateway, each agent connects to each server on its own, often with one shared account, and nobody can say which agent did what, for whom.

## How it differs from an API gateway and an LLM gateway

- **An API gateway** sits in front of the HTTP APIs of your own applications. It usually decides by address and method. An MCP tool call is a message inside one request, so to allow one tool and refuse another, the gateway has to read the message. A plain API gateway does not do that.
- **An LLM gateway** sits between your applications and model providers such as OpenAI or Anthropic. It gives people one address, keeps the provider keys, counts use and applies budgets. It handles calls to models, not calls to tools.
- **An MCP gateway** handles calls to tools. Many products do both jobs, with one set of identities and one record. Ambit is both: an MCP gateway and an LLM gateway.

## MCP gateway and MCP registry

An MCP registry is a list of MCP servers: their names, where to get them, and which ones your company has approved. It answers "which servers exist, and which may we use?". An MCP gateway is in the path of each call. It answers "may this caller use this tool now?", and it records the answer. A registry alone does not stop a call, because an agent that knows a server's address can still call it directly.

Many companies want both. In Ambit, a person asks for a server, a different person approves it, and from then on calls go through the gateway. An admin can also add a server directly, with no request and no second person.

## MCP gateway and MCP server

An MCP server offers tools: it does the work in GitHub, Slack or a database. An MCP gateway offers no tools of its own. It stands in front of the servers, shows each caller only the tools that caller may use, and passes an allowed call on to the right server. To the agent it looks like one MCP server; to each server it looks like a client.

## How one tool call goes through a gateway

1. The agent sends the call to the gateway's address, with a key or a token.
2. The gateway reads the credential and finds the person or the agent behind it.
3. It reads the MCP message, finds the server and the tool, and checks the rules. A call that no rule allows stops here, and the server never sees it.
4. It sends an allowed call to the server, with the credential for that server and not the caller's own key.
5. The server answers. The gateway can check the answer, for example to mask personal data, and passes it to the agent.
6. It writes a record: who, which tool, when, and allowed or refused.

## Do you need one?

You probably do when several people or agents share MCP servers, when a tool can change data in a company system, or when someone must be able to show later which agent did what. You probably do not when one person uses a few servers on their own computer: the settings of the agent program are enough, and a gateway is one more thing to run.

## The six jobs of a gateway for AI agents

1. **Identify.** Every call carries a key or a token. The gateway turns it into a person or an agent, with an owner.
2. **Allow.** Rules say which models, MCP servers and tools each person, group or agent may use. In Ambit, in the default enforcing mode, models and tools are denied until a rule allows them, and a new agent has an empty scope, which means no tool (audit-only mode serves every call and shows what the rules would refuse).
3. **Guard.** The gateway can check the results that tools return. In Ambit this is off until you turn it on; it can mask personal data, refuse patterns you choose, and hide a tool whose definition changed until an admin approves it again.
4. **Audit.** The gateway records each call it handles, refusals included, with who made it when the credential is valid. In Ambit, audit is on by default, and delivery of records is best effort: records can be dropped under load.
5. **Budget.** Limits per group and per person, in requests or in estimated dollars, so that cost does not appear first on next month's bill.
6. **Stop.** A way to stop one agent, and to see when the stop took effect. In Ambit this is experimental: on a test cluster the stop was confirmed on every gateway after 8.3 seconds, and the documentation shows slower cases ([Stopping an agent](agents.md#stopping-an-agent)).

## What a gateway does not protect against

- **Calls that do not pass through it.** A server that an agent starts on a laptop, or an address the agent calls directly, is invisible to the gateway. Close the direct way with network rules.
- **A wrong use of an allowed tool.** If an agent may send messages and a text it read tells it to send a bad one, the call is allowed. Give each agent few tools.
- **What a server does by itself.** The gateway sees the call and the answer, not the work inside the server.
- **Bad text that no check recognises.** Checks on tool results find the patterns they know, not every attack.

The page [Attack tests](attack-tests.md) lists what Ambit tests in each minor release and what stays out of a gateway's reach.

## 10 questions to ask any MCP gateway

1. **Who is calling?** Can every call be tied to a person, or to an agent with a named owner, instead of one shared service account?
2. **What is the default?** Is a new agent, server or tool refused until a rule allows it, or allowed until you add a rule?
3. **How fine is the rule?** Can you allow single tools of a server, or only the whole server?
4. **What happens when a tool changes?** Is a changed or new tool hidden until someone approves it again?
5. **Whose account does the tool use?** Does each person connect their own account to an app, or does the agent borrow a shared one?
6. **What is recorded, and is recording on?** Is a refused call recorded, with the reason? Does the record say who made the call? Is recording on by default? Can records be lost?
7. **Can you limit cost?** Is there a limit per team and per person, and what happens at the limit?
8. **How do you stop one agent?** And how do you know the stop took effect on every gateway, and how many calls were accepted after you asked?
9. **What happens when a person leaves?** Are their keys, sessions and app sign-ins ended, and can you show it?
10. **Who runs it, and how mature is it?** Does it run in your cluster or only as a hosted service? What does it add to each call, how was that measured, and what has not yet been tested with live accounts?

Write the answers in a table for each product you look at, and note the date. Documentation changes, so a table of answers ages quickly.

### Ask also about new MCP versions

The MCP specification gets a new version every few months, so ask the vendor: Which versions does the gateway speak with clients, and which with servers? What does a client get that asks for a newer version: a clear error with the supported versions, or a broken connection? Do open sessions end during an upgrade? Where is the list of supported versions published? Ambit's answers are on the page [MCP versions, sessions and server restarts](mcp-protocol.md).

## Where Ambit fits

Ambit answers the 10 questions like this. Each answer has its condition, and each links to the page that shows it.

| Question | Ambit |
|---|---|
| 1 | A key for each person and each agent. An agent has an owner. See [Agents](agents.md) (experimental). |
| 2 | In the default enforcing mode, models and tools are denied until an access rule allows them. See [Concepts](concepts.md#how-a-request-is-checked). |
| 3 | An admin chooses which tools of each server a group may call. See [Give an agent tools and apps](guides/mcp-apps.md). |
| 4 | When the guard is on, Ambit keeps each tool's definition when it first sees it; a changed or new tool is hidden until an admin approves it again. For a server with per-person sign-in, an admin first picks a tool reader ([The tool reader](presets.md#the-tool-reader)). |
| 5 | People connect their own app accounts. See [MCP servers and apps](presets.md). |
| 6 | Every call that reaches a gateway, refusals included, once audit is on (it is on by default). Delivery is best effort. See [Audit](audit.md). |
| 7 | When budgets are on (`limits.enabled`), budgets per group and per person for model requests, in requests per day or minute or estimated dollars per day, week or month; a request already in progress can take a dollar limit over its cap. See [Set spending limits](guides/spending-limits.md). |
| 8 | Stop agent (experimental): Stopped shows only after every gateway confirmed, and a call already on its way can still be accepted until then; the calls accepted after the request are counted when audit is on. See [Agents](agents.md#stopping-an-agent). |
| 9 | SCIM offboarding ends sessions and keys, revokes app grants where the provider has a revocation address, and the export lists the calls accepted afterwards (from the audit records, so audit must be on). See [Offboard someone who leaves](guides/someone-leaves.md). |
| 10 | Open source (Apache-2.0), self-hosted on Kubernetes only, alpha. About 1.3 ms added at the median to a model call with a personal key, at 10 requests per second on a test cluster; the method is in [Performance](performance.md). Hosted platforms are not yet tested with live accounts. |

## Where Ambit does not fit

- You need a hosted service. Ambit runs only in your Kubernetes cluster.
- You do not run Kubernetes. Ambit is installed with Helm and has no other install method.
- You need a stable API today. Ambit is alpha, and its API (`v1alpha1`) can change between releases.
- You need one proxy for a single team or one provider. A plain proxy is simpler.
- You need a SOC 2 report or an ISO certificate from the vendor. Ambit has neither; [Compliance and audits](compliance.md) is a mapping of its features to controls, not a certificate.

## MCP versions

The MCP gateway speaks 2025-11-25, 2025-06-18, 2025-03-26 and 2024-11-05, and a client or server of the newest version works through Ambit on 2025-11-25. A client that is set to use only a newer version cannot connect; see [MCP versions](mcp-protocol.md#mcp-versions).

## Server versions and restarts

Ambit restarts a `stdio` server or its proxy by itself in the cases that the reference page lists. The other cases need a command; see [Server versions and restarts](mcp-protocol.md#server-versions-and-restarts).

## Short answers

**Does the MCP specification define a gateway?** No. The specification names three roles: host, client and server ([MCP specification](https://modelcontextprotocol.io/specification/latest), read on 2026-12-28). A gateway is a product that acts as a server for the agent and as a client for each server.

**May a gateway pass the agent's token on to the server?** Not unchanged. MCP's security guidance forbids a server to accept a token that was not issued for it, or to send a client's token on to another API ([security best practices](https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices), read on 2026-12-28). A gateway needs its own credential for each server.

**Is an MCP gateway the same as an MCP proxy?** Mostly yes. Both words are used for a proxy between agents and MCP servers. "Gateway" usually means that it also checks access and keeps records.

**Which MCP gateways are open source?** Several, and they differ in what they include. Our [comparison](/compare) shows LiteLLM, agentgateway, ToolHive, Obot and Ambit side by side, with sources and the date we read them.

**Does an MCP gateway lower token spend?** It can. When a gateway shows an agent fewer tools, a client that sends every tool definition to the model sends less. The saving depends on the client, the number of tools and the price of cached tokens; see [Cut AI agent token spend by limiting tools](use-cases/cut-agent-token-spend.md).

## Next steps

- [Quick start](quick-start.md): run Ambit on your laptop with one command.
- [Concepts](concepts.md): the Ambit objects and how a request is checked.
- [Questions people ask](/faq): short answers, with links.
