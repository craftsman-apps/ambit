---
title: Audit AI agent tool calls
description: Record the model calls and MCP tool calls of your people and AI agents, refusals included, with who made them. Audit is off by default; delivery is best effort.
---

# Audit AI agent tool calls

**The problem.** An AI agent calls a chat tool, a code host or a database for a person, perhaps through one shared account. Later someone asks which agent called which tool, for whom, and what was refused. Without a record, nobody can answer.

**What Ambit does.** Every call passes one gateway. With audit turned on (it is off by default), each HTTP request that reaches a gateway is recorded, refusals included, with who made it when the credential was valid, what it asked for, the status and, when there is one, the reason for a refusal. Delivery of records is best effort: records can be dropped under load, so a missing record does not prove that nothing happened.

## What you do

1. **Turn audit on.** Set `evidence.enabled: true` in the Helm values. Without it, no request is recorded durably, and the Audit page says that the audit store did not answer. See [Install on your cluster](../install.md).
2. **Give each agent an owner and its own key.** With audit on, a call with an agent's key is recorded with the agent, the platform its owner declared, and the owner when the key was issued. Agents are experimental. See [Agents](../agents.md).
3. **Search the calls.** In the console, open **Evidence → Audit** (admins only). Filter by person, agent, model, MCP server, tool, outcome or reason refused. Each refused call says why, for example "No access rule lets this person use the model, server or tool".
4. **Export a period for an auditor.** **Settings → Evidence export → Audit log** makes a ZIP file with the calls as CSV and a `manifest.json` that holds the number of rows, a checksum of each file and the exact query, so someone else can repeat it.

![Audit with the filters and the first page of calls: the counts, the calls with their outcome, and Previous and Next.](../assets/console/audit-search.png)

## What the record does not hold

- Two kinds of refusal never reach Audit: a connection refused before any HTTP request, and a request that never reaches the gateway.
- A call whose credential was not valid is recorded without a person.
- Audit shows calls through the gateway only. It does not show what an agent does on its own machine; use a sandbox for that ([Run agents in a sandbox such as OpenShell](../guides/sandbox-openshell.md)).

## If you are not ready to block anything

[Turn Ambit on without blocking anyone](../guides/audit-only.md) installs Ambit in audit-only mode: access rules are not enforced, so calls are not refused for lack of a rule, while sign-in, offboarding, budgets and the other checks still apply. With audit on, it shows which requests your access rules would refuse. You write the rules from that list, then switch to enforcing.

## Read more

- [Audit](../audit.md): every filter, the reason codes and the call panel.
- [Compliance and audits](../compliance.md): which evidence maps to which control. It is a mapping, not a certificate.
- [What is an MCP gateway?](../mcp-gateway.md)
