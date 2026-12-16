---
title: "Every refusal, recorded: the join nobody builds"
description: "Audit logs often miss the calls an auditor asks about first: the refused ones. What we found missing in our own stack before Ambit 0.7.0, what changed, and a test you can run on any AI gateway."
date: 2026-12-14
authors: [ambit]
tags: [audit, security]
image: /img/blog/every-refusal-recorded.png
slug: /every-refusal-recorded
---

**Short answer.** An audit log that holds only accepted calls cannot answer the questions auditors ask first: who tried to do something they were not allowed to do, and why was it refused. In a stack of several open-source parts, a refusal can happen in five places, and each place records (or does not record) in its own way, so a company must join them.

This essay is written by the Ambit project. It describes a gap we found in our own stack, and what Ambit 0.7.0 (released 2026-12-07) changed. We have not run the test at the end on other projects, so we make no claim about them.

## Why refusals matter most

Accepted calls are the normal case. The calls that show a problem are the refused ones: a key that was deleted but is still in use, a person who left the company, an agent that tries a tool outside its list, a script that hits a budget. An auditor, or a security team after an incident, asks about these first. If they are not in the record, the record cannot answer.

## Five places where a refusal happens

In a stack made of several parts, a call can be refused by:

1. **Sign-in:** a person or a hosted AI platform fails to sign in, or a token refresh is refused.
2. **The console:** a person without the right role asks for something, or asks for a key or an agent that is not allowed.
3. **The gateway:** no valid key, no access rule, a person who was offboarded, an agent that was stopped or is outside its scope.
4. **The guard:** a tool call or a tool result is refused (an argument over its limit, a tool whose description changed after approval, an injected instruction).
5. **Budgets:** a request is over a limit.

Each of these is a different program with its own log. Nobody owns the join, so the question "are all five recorded, with who and why?" has no answer unless someone checks. LiteLLM's Enterprise page, for example, says its Enterprise licence adds audit logs that track "every admin action and key-level change" ([LiteLLM Enterprise](https://docs.litellm.ai/docs/enterprise), read 2026-12-17); whether a refused model call is recorded is a different question, and it is one to test. Obot lists an audit trail in every edition ([Obot pricing](https://obot.ai/pricing), read 2026-12-17); the same test applies.

## What we found missing before 0.7.0

On 2026-12-05 the project owner decided that every refused request must be recorded, with who and why, in 0.7.0. We had listed the gaps in three public issues ([#564](https://github.com/craftsman-apps/ambit/issues/564), [#565](https://github.com/craftsman-apps/ambit/issues/565), [#566](https://github.com/craftsman-apps/ambit/issues/566)). With audit on, the main gaps were:

| Place | What was not recorded, or was recorded in a way that misled |
|---|---|
| Gateway | One generic 403 covered seven different reasons (no access rule, person offboarded, agent stopped, outside the agent's scope, outside its source ranges, a model with no price under a dollar limit, a test key outside its target). The record did not say which. |
| Gateway | After a stop deleted an agent's keys, later calls were recorded as "invalid key", with no agent, person or key ID. |
| Budgets | A 429 from a budget did not say which limit it hit (group or person, requests or dollars). |
| Guard | Refusals by the guard were counted as "Failed", not "Refused", so refusal counts on the Audit, Usage and Overview pages and in the evidence export were too low. |
| Guard | Personal data masked in a tool result left only a guard log line, with no person and no call ID. |
| Sign-in | Refused OAuth sign-ins and token refreshes did not log the email, although Ambit knew it. |
| Console | Console requests answered with 401 or 403 wrote nothing (except decisions on server requests). Refused key or agent creation wrote nothing. Command-line device sign-in abuse (wrong-code lockouts, cancelled codes) wrote nothing. |

Two more gaps were in what we told readers in 0.7.0. In 0.7.0, a bare Helm install left it off, so no refused request was recorded durably, and our concepts page said "denied calls included" without that condition. And audit delivery is best effort, which the pages that describe audit did not state clearly enough.

## What 0.7.0 changed

These are the changes listed in the 0.7.0 section of the [CHANGELOG](https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md), under "Refusal logging" and the entries for #564 to #566:

- **A reason for each gateway refusal.** The access log now holds one of ten reason codes (`invalid-key`, `no-credentials`, `offboarded`, `agent-stopped`, `source-range`, `agent-scope`, `console-test`, `no-rule`, `unpriced-model`, `denied`). The Audit page shows it as "Why refused" and can filter on it. The public front door (an optional second gateway for hosted AI platforms, experimental) writes the same codes.
- **A budget refusal names its limit:** group or person, requests or dollars, per minute or per day.
- **A call with a deleted key can be linked to its agent.** Ambit keeps a short prefix of an invalid key (never the key). When a stop deleted an agent's keys, Audit names the agent as the probable one. This is a hint, not proof, and the docs say so.
- **Guard refusals count as refused**, with the guard's reason. Masking and withheld results are recorded with the person and call ID, never with the data.
- **Refused sign-ins, console requests and key requests are recorded** with the reason and, when known, the person. The audit export has a new file, `refusals.csv`.
- **The documentation and `ambit check` say what audit does not record:** in 0.7.0, a bare Helm install left it off, delivery is best effort (the collector can drop records under pressure, and an alert exists), and a connection refused before any HTTP request (for example no PROXY protocol header) has no record. `ambit check` warns when audit is off.

Two limits remain. A refusal is recorded only with audit on. In 0.7.0, a bare Helm install left it off until your values turned it on; `ambit init` proposed it and `ambit local up` turned it on. From 0.9.0, audit is on by default, and an install that sets `evidence.enabled: false` keeps it off. And because delivery is best effort, a missing record does not prove that nothing happened.

## A test you can run on any gateway

Make one refusal of each kind, then count the records. Each record must say who (or that the caller was unknown) and why.

| Refusal to make | Expected record |
|---|---|
| A call with no key | One record, reason "no credentials" or the equivalent |
| A call with a wrong or deleted key | One record, reason "invalid key"; the agent, if your stack can tell |
| A person with no access rule calls a model, then a tool | Two records, reason "no rule" |
| An agent calls a tool outside its list | One record, reason "outside scope" |
| A person over a small budget | One record that names the limit |
| A person who was deactivated calls | One record, reason "offboarded" |
| A tool call the guard refuses | One record, counted as refused |
| A person without the role opens an admin page | One record in the console's log |

If the counts do not match, you have found a join that nobody built. Then wait and count again, because delivery can be delayed. Repeat the test after every upgrade of any part.

## Questions

**Why are refused calls more important than accepted calls?**
They show attempts that the controls stopped. An auditor needs them to see that the controls work, and a security team needs them to see what was tried.

**Does Ambit record every refusal today?**
According to the 0.7.0 changelog and the Audit documentation read on 2026-12-17: with audit on (audit is on by default from 0.9.0; in 0.7.0, a bare Helm install left it off), every refusal that reaches a gateway as an HTTP request, and the refusals of sign-in, console and key requests. Refusals before any HTTP request are not recorded, and delivery is best effort.

**Is audit on by default?**
From 0.9.0, yes: audit is on by default, and an install that sets `evidence.enabled: false` keeps it off. In 0.7.0, a bare Helm install left it off; `ambit init` proposed it, `ambit local up` turned it on, and `ambit check` warned when it was off.

**Can I run this test on LiteLLM, agentgateway or Obot?**
Yes. We have not run it on them, so we do not say what they record.

## Sources

All pages and URLs were read on 2026-12-17.

- LiteLLM Enterprise: https://docs.litellm.ai/docs/enterprise
- LiteLLM sources re-checked for these posts: https://docs.litellm.ai/docs/proxy/access_management/llm and https://docs.litellm.ai/docs/proxy/agent_identity/best_practices
- Obot pricing: https://obot.ai/pricing
- Obot sources re-checked for these posts: https://obot.ai/blog/obot-platform-v0-28-0-release/, https://docs.obot.ai/configuration/auth-providers/ and https://docs.obot.ai/mcp-gateway/publish/
- Ambit issues #564, #565 and #566: https://github.com/craftsman-apps/ambit/issues/564, https://github.com/craftsman-apps/ambit/issues/565, https://github.com/craftsman-apps/ambit/issues/566
- Ambit CHANGELOG, section 0.7.0: https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md
- Ambit Audit documentation: https://ambitproject.dev/docs/audit

## Related docs

- [Audit](/docs/audit)
- [Compliance and audits](/docs/compliance)
- [Upgrading](/docs/upgrading)
- [What is an MCP gateway?](/docs/mcp-gateway)
