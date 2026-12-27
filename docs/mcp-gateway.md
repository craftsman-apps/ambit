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

## The six jobs of a gateway for AI agents

1. **Identify.** Every call carries a key or a token. The gateway turns it into a person or an agent, with an owner.
2. **Allow.** Rules say which models, MCP servers and tools each person, group or agent may use. In Ambit, in the default enforcing mode, models and tools are denied until a rule allows them, and a new agent has an empty scope, which means no tool (audit-only mode serves every call and shows what the rules would refuse).
3. **Guard.** The gateway can check the results that tools return. In Ambit this is off until you turn it on; it can mask personal data, refuse patterns you choose, and hide a tool whose definition changed until an admin approves it again.
4. **Audit.** The gateway records each call it handles, refusals included, with who made it when the credential is valid. In Ambit, audit is on by default, and delivery of records is best effort: records can be dropped under load.
5. **Budget.** Limits per group and per person, in requests or in estimated dollars, so that cost does not appear first on next month's bill.
6. **Stop.** A way to stop one agent, and to see when the stop took effect. In Ambit this is experimental: on a test cluster the stop was confirmed on every gateway after 8.3 seconds, and the documentation shows slower cases ([Stopping an agent](agents.md#stopping-an-agent)).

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

An open MCP session stops working when a `Server` is created or deleted: the next request of a session that started before gets HTTP 404 `session not found`. The client starts a new session, as the MCP specification says.

An MCP call to a server name that does not exist (`tools/call`, `prompts/get`, `resources/read`, `resources/subscribe` and `resources/unsubscribe` where that protocol version has them, `tasks/get`, `tasks/update`, `tasks/cancel`, `completion/complete`, `skills/get` and `resources/directory/read`), and a `tools/call` to a tool name that does not exist on a server whose tool definitions are pinned (the guard is on and at least one tool definition was approved or listed), get the same answer as a name the person may not use: HTTP 400 with the JSON-RPC error `-32602` and the request id. For a `tools/call` the message is "This tool is not available to you, or it does not exist. Ask your Ambit admin for access."; for the other methods it is "unknown resource". So the answer does not tell whether a tool exists. When a tool's pin check fails (a changed tool, an unapproved tool, a once-approved tool that is no longer listed, or a server with no approved tool definitions read) and no AccessRule grants the tool to the caller, the guard defers it to the access check, which gives the same answer; a caller with a rule for the tool or the whole server keeps the guard's refusal text. A per-person server without pins, or a server with no tool definitions read for a caller whose rule grants it, keeps the gateway's or server's own answer for an unknown tool; with the guard off, the gateway's access check decides. Audit records unknown names with the reason `unknown-name` and deferred pin failures with `no-rule`; see [Upgrading](upgrading.md#to-the-release-with-one-answer-for-mcp-names-that-cannot-be-used-090).

Ambit does not support MCP tasks yet: a `tools/call` that carries the `task` parameter runs normally without a task, and the task methods `tasks/get`, `tasks/result`, `tasks/cancel` and `tasks/list` (and `tasks/update`) are refused in every access mode.

## MCP versions

Clients and servers of the newest MCP version work through Ambit, on version 2025-11-25.

The MCP gateway speaks **2025-11-25, 2025-06-18, 2025-03-26 and 2024-11-05** with clients, on the private gateway and on the [public front door](front-door.md). A request says its version in the header `MCP-Protocol-Version`; without the header, the gateway reads `_meta` in the body; a request that names no version is accepted, as from an older client. The first request of a client, `initialize`, names the version it would like, and the answer names the version that is used.

**What a client of a newer version sees.** A request in a version outside the list gets HTTP 400 with the JSON-RPC error `-32022`, the list of these versions (`data.supported`) and the version it asked for (`data.requested`). The client libraries that can also speak an older version then start again with `initialize` in 2025-11-25, without a change on your side. A client that is set to **only** a newer version gets the error and cannot connect: change its setting so that it may use 2025-11-25. A request whose header and body name different versions is refused. `server/discover` belongs to the newest version and gets this answer in every version.

**No open event streams.** A `GET` on the MCP address is answered with HTTP 405, and `subscriptions/listen` is refused. MCP allows both, and clients keep working. A client does not get the message "the tool list changed" by itself: it sees a new or removed tool at its next `tools/list`, or in a new session. A tool call and its progress messages arrive on the answer of the call itself, so they are not affected.

**Stops and offboarding.** A stop of an agent, an offboarding and a change of access rules act on the next request. A call that is already running finishes. A restart of the gateway pods does not end it sooner: a pod that stops gives its running requests up to about a minute, and ends the ones that still run then. For an image server with `transport: stdio` (the default), ToolHive's streamable HTTP proxy in front of it ends an MCP request after 60 seconds at the latest, with the error `Timeout` (JSON-RPC code `-32000` on an event-stream answer, HTTP 504 on a plain JSON answer). That is ToolHive's default request timeout for its stdio proxy; ToolHive's `TOOLHIVE_PROXY_REQUEST_TIMEOUT` changes it, and Ambit does not set it. An image server with `transport: streamable-http` or `transport: sse` runs its own HTTP server behind ToolHive's transparent proxy, which sets no time limit on a call: the call lasts until the server answers, the client stops it, or the gateway pod stops. To end requests that run longer, restart the gateway pods (this ends the running calls of everyone):

```sh
kubectl -n ambit-system rollout restart deploy -l 'gateway.networking.k8s.io/gateway-name in (ambit,ambit-public)'
```

A pod that stops lets running requests finish for up to about a minute.

**In Audit** these refusals have the reason `mcp-version` or `event-stream` ([Why a call was refused](audit.md#why-a-call-was-refused)). Both are normal for clients that try the newest version first, or that ask for an event stream after they connect: such a client leaves one or a few records of each when it connects, and then works.

## Server versions and restarts

Ambit speaks MCP 2025-11-25 and older with servers. A server that also speaks a newer version works as long as Ambit's request is the first one after its start, so the controller asks in 2025-11-25.

A server that runs from an image over `stdio` can have been locked to a newer version already (it keeps the version of its first request). Ambit restarts its pod once for each change of the `Server` that meets such a refusal, and `Ready` says `Restarting` meanwhile; when the cluster refuses the change for 3 minutes, Ambit gives the restart up and the server shows `NewestVersionOnly`. The `Server`'s tools and approvals stay. When the server still refuses, `Ready` is `False`, reason `NewestVersionOnly`: use a version of the server that also accepts 2025-11-25. A remote server is not restarted and shows the same reason at once. The environment variable name `AMBIT_SERVER_RESTART` belongs to Ambit: a `Server` that sets it itself is not restarted by Ambit, and the message gives the command.

A server that answered before and does not answer now shows `ToolsRead=False`, reason `ReadFailed`; Ambit notices it at its next read of the server's tools.

After the pod of a server restarts:

- A client may need a new session; some servers (for example the memory server) go on without one.
- While a server is not up, a tool list can leave out its tools without an error. List again, or open a new session.

**A `stdio` server after its pod or container restarts.** When the pod of a `stdio` server is replaced, or only its container ends and starts again (a crash, or too little memory), ToolHive's proxy in front of it keeps the answer to `initialize` that it got from the old process. The new process never gets an `initialize`, and some servers (for example the time and the Terraform server) then refuse every request, also in a new session. Ambit repairs this by itself:

1. The controller sees that the server's pod, or its container, is not the one of the last good read of the tools, while the proxy is the same. It reads the tools at once, not at the next refresh; when many servers were replaced at the same time, it reads them one after the other.
2. When the read works, the controller reads once more 30 seconds after it saw the change, because the old process can still give the first answer (a forced deletion of the pod). When that read works too, nothing else happens.
3. When the read fails twice, 10 seconds apart, the controller asks ToolHive for a restart of the server's proxy (the annotation `mcpserver.toolhive.stacklok.dev/restarted-at` on the `MCPServer`). The server's pod is not replaced.

When the proxy was replaced together with the server (for example a drained node), nothing is restarted. If the read then fails, the controller records the two new pods, and repairs as above when the server's pod or container is replaced again.

Calls to that one server are cut for some seconds while the proxy restarts, and a client must open a new session. Other servers are not affected. You see the restart and its time in the condition `ProxyRestarted` of the `Server` and in the event `ProxyRestarted` (`kubectl -n <namespace> describe server <server name>`).

Ambit restarts a proxy at most once for each new pod or container, waits 10 minutes between two restarts, and stops after 3 restarts without a good read of the tools. Then the `Server` shows `Ready=False`, reason `ProxyRestartsStopped`, until a read works. When ToolHive has not made a restart 2 minutes after Ambit asked for it and the tools cannot be read, the `Server` shows `Ready=False`, reason `ProxyNotRestarted`, until a read works.

You still need the command below in these cases:

- The `Server` shows `ProxyRestartsStopped`. Look at the server's pod first (why it ends again and again).
- The `Server` shows `ProxyNotRestarted`. Look first at the ToolHive operator and at the proxy's pods (why no new one starts).
- The server already answered this way before you upgraded to this release, or before Ambit had read its tools once: Ambit has nothing to compare with.
- The proxy and the server were both replaced, and the server's pod or container was replaced once more before Ambit had read the tools through the new proxy.
- The server's pod was replaced again less than 10 minutes after a restart, and you do not want to wait.

```sh
kubectl -n <namespace> rollout restart deployment/<server name>
```

On a healthy server the command does no harm. A failed read of the tools shows as `ToolsRead=False`, reason `ReadFailed`, on the `Server` and on its page in the console; it goes away at the next good read. Remote servers (`url`) and servers with `transport: streamable-http` or `sse` do not have this fault, and Ambit restarts nothing for them.

## Where Ambit does not fit

- You need a hosted service. Ambit runs only in your Kubernetes cluster.
- You do not run Kubernetes. Ambit is installed with Helm and has no other install method.
- You need a stable API today. Ambit is alpha, and its API (`v1alpha1`) can change between releases.
- You need one proxy for a single team or one provider. A plain proxy is simpler.
- You need a SOC 2 report or an ISO certificate from the vendor. Ambit has neither; [Compliance and audits](compliance.md) is a mapping of its features to controls, not a certificate.

## Next steps

- [Quick start](quick-start.md): run Ambit on your laptop with one command.
- [Concepts](concepts.md): the Ambit objects and how a request is checked.
- [Questions people ask](/faq): short answers, with links.
