---
title: "Ambit and ToolHive: how they fit together"
description: ToolHive runs the MCP servers you add to Ambit as containers in your cluster. What each part does, what Ambit adds around it, and what ToolHive does not do.
---

# Ambit and ToolHive: how they fit together

**Short answer.** ToolHive is part of Ambit, not a competitor. When an admin approves an MCP server that someone asked for as a container image, ToolHive runs it as its own container in your cluster, and only Ambit can reach it. Ambit adds the request and approval, the checks on every call, the audit log and the console around it. Ambit is alpha software. For what ToolHive does by itself, read [its own project page](https://github.com/stacklok/toolhive); this page describes only how Ambit uses it.

## What each part does

| Step | Who | What |
|---|---|---|
| 1 | A person | Asks for an MCP server as a container image, pinned by digest. A tag is refused. |
| 2 | An approver | Approves the request. Nobody can approve their own request. |
| 3 | ToolHive | Runs the server as its own container in your cluster. Only Ambit can reach it. |
| 4 | Ambit | Checks every call (who is calling, which tools they may use), keeps the definition of each tool when it first sees it, and hides a changed or new tool until an admin approves it again (when the guard is on). |
| 5 | Ambit | When audit is on (it is on by default, and delivery of records is best effort), records the calls that reach a gateway, with the person and the server. |

See [Ask for an MCP app and approve it](../guides/request-an-app.md) and [Concepts: Server](../concepts.md#server).

## What Ambit does not take from ToolHive

- The app presets (GitHub, Slack and others) connect to the vendors' hosted MCP servers. ToolHive runs only the servers you add from an image.
- A server that speaks stdio cannot be used with per-person sign-in in Ambit; use an image that talks HTTP. See [MCP servers and apps](../presets.md#run-a-server-from-an-image).
- Ambit does not replace the documentation or the support of ToolHive. Both projects use the Apache-2.0 licence (ToolHive: [its LICENSE file](https://github.com/stacklok/toolhive/blob/main/LICENSE), checked 2026-12-21); see the credits in the [README](https://github.com/craftsman-apps/ambit#credits).

## When to use ToolHive on its own

Use ToolHive alone when you want to run and manage MCP servers and you do not need Ambit's identity, access rules, budgets, audit log and console. Use Ambit when you want those around the servers, installed in one Helm chart.

## Read more

- [Ambit vs agentgateway](agentgateway.md): the other project Ambit is built on.
- [Ambit vs LiteLLM](litellm.md)
- [What is an MCP gateway?](../mcp-gateway.md)
