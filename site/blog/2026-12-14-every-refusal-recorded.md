---
title: "Every refusal, recorded: the join nobody builds"
description: "Audit logs often miss refused calls an auditor asks about first. What was missing before Ambit 0.7.0, what changed, and a test you can run on any AI gateway."
date: 2026-12-14
authors: [ambit]
tags: [audit, security]
image: /img/blog/every-refusal-recorded.png
slug: /every-refusal-recorded
---

**Short answer.** An audit log that holds only accepted calls cannot answer the first questions an auditor asks: who tried something they were not allowed to do, and why it was refused. In a stack of several open-source parts, a refusal can happen in five places, and each place records in its own way. We found this gap in our own stack, fixed it in Ambit 0.7.0, and now test it on every release.

We ran this test only on Ambit. We do not know what other AI gateways record, so this post does not say.

## We looked for refusals and did not find them

Accepted calls are the normal case. The refused calls show a problem: a key that was deleted but is still in use, a person who left the company, an agent that tries a tool outside its list. An auditor asks about these first.

In our own stack, a call can be refused in five places: sign-in, the console, the gateway, the guard (the part that checks tool calls and results) and budgets. Each is a different program with its own log. Nobody owns the join. So on 2026-12-05 we listed what each place recorded, with audit on, in three public issues ([#564](https://github.com/craftsman-apps/ambit/issues/564), [#565](https://github.com/craftsman-apps/ambit/issues/565), [#566](https://github.com/craftsman-apps/ambit/issues/566)).

## What we found

- **The gateway** answered with one generic 403 for seven different reasons: no access rule, a person who was offboarded, a stopped agent, an agent outside its scope, a call outside its source ranges, a model with no price under a dollar limit, and a test key outside its target. The record did not say which one.
- **After a stop deleted an agent's keys,** later calls were recorded as "invalid key", with no agent, person or key ID.
- **A budget 429** did not say which limit it hit.
- **The guard's refusals** were counted as "Failed", not "Refused". Refusal counts on the Audit, Usage and Overview pages were too low.
- **Refused sign-ins and console requests** wrote nothing or too little. Console requests answered 401 or 403 wrote no record, except decisions on server requests. Refused OAuth sign-ins did not log the email, although Ambit knew it.

We also found two gaps in what we told readers. In 0.7.0, a bare Helm install left audit off, but our concepts page said "denied calls included" without that condition. And audit delivery is best effort, which the audit pages did not say clearly.

## What we changed

![Before 0.7.0, five places that refuse a call wrote little or nothing. From 0.7.0, each writes one record with the reason, and the export has refusals.csv.](/img/figures/every-refusal-recorded-before-after.svg)

*Figure: what each of the five places recorded when it refused a call.*

The 0.7.0 section of the [CHANGELOG](https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md) lists the changes under "Refusal logging":

- Each gateway refusal now has one of ten reason codes (`invalid-key`, `no-credentials`, `offboarded`, `agent-stopped`, `source-range`, `agent-scope`, `console-test`, `no-rule`, `unpriced-model`, `denied`). The Audit page shows it as "Why refused" and can filter on it.
- A budget refusal names its limit: group or person, requests or dollars.
- Ambit keeps a short prefix of an invalid key (never the key). When a stop deleted an agent's keys, Audit names the agent as the probable one. This is a hint, not proof.
- Guard refusals count as refused, with the guard's reason.
- Refused sign-ins, console requests and key requests are recorded with the reason and, when known, the person. The audit export has a new file, `refusals.csv`.
- The documentation and `ambit check` now say what audit does not record, and `ambit check` warns when audit is off.

## How we test it

A fix we cannot test is only a claim. Our evidence step script, [`test/stepevidence.sh`](https://github.com/craftsman-apps/ambit/blob/main/test/stepevidence.sh), makes refusals on a real cluster and then counts the records. Two of its checks:

- **Offboarding (check 4).** A test person calls a model, is deactivated through SCIM, and calls again. The export row for that person must show a last accepted call before, 0 accepted calls after, and a first refused call after.
- **Refusals (check 6).** The script makes one request with no session, two requests from a viewer who lacks the role, one console sign-in by an offboarded person, and two wrong command-line sign-in codes. Each request must write exactly one record, with the person and the reason. The script fails on a duplicate. It also checks that no record holds a key, a sign-in code or a response body, and that a caller cannot write the client address of its own refusal. Then it opens the audit export and checks that `refusals.csv` has every record.

The script is part of our release checks. We did not measure a rate of missed records. The test shows that these refusals write one record each, not that no refusal is ever lost.

## What is still not recorded

- A refusal is recorded only with audit on. In 0.7.0, a bare Helm install left it off. From 0.9.0, audit is on by default, and an install that sets `evidence.enabled: false` keeps it off.
- Delivery is best effort: the collector can drop records under pressure, and an alert exists. A missing record does not prove that nothing happened.
- A connection refused before any HTTP request (for example no PROXY protocol header) has no record.

## Run the same test on any gateway

Make one refusal of each kind, then count the records. Each record must say who (or that the caller was unknown) and why: no key, a wrong or deleted key, a person with no access rule, an agent outside its tool list, a person over a small budget, a deactivated person, a tool call the guard refuses, and a person without the role who opens an admin page. If the counts do not match, you have found a join that nobody built. Wait and count again, because delivery can be delayed, and repeat the test after every upgrade of any part.

LiteLLM's Enterprise page says its Enterprise licence adds audit logs that track "every admin action and key-level change" ([LiteLLM Enterprise](https://docs.litellm.ai/docs/enterprise), read 2026-12-17). Obot lists an audit trail in every edition ([Obot pricing](https://obot.ai/pricing), read 2026-12-17). Whether either records a refused model call is a different question, and it is one to test.

## Questions

**Why are refused calls more important than accepted calls?**
They show attempts that the controls stopped. An auditor needs them to see that the controls work.

**Does Ambit record every refusal today?**
With audit on (the default from 0.9.0), every refusal that reaches a gateway as an HTTP request, and the refusals of sign-in, console and key requests, per the 0.7.0 changelog and the Audit documentation read on 2026-12-17. Refusals before any HTTP request are not recorded, and delivery is best effort.

**Can I run this test on LiteLLM, agentgateway or Obot?**
Yes. We ran this test only on Ambit. We do not know what LiteLLM, agentgateway or Obot record, so this post does not say.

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
