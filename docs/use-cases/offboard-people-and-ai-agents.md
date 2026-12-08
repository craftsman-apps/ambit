---
title: Offboard people and their AI agents
description: When your identity provider deactivates a person, Ambit ends their keys and sessions, revokes app grants and stops their agents, and counts calls accepted afterwards.
---

# Offboard people and their AI agents

**The problem.** Someone leaves the company. Their personal API keys, their sign-ins to work apps and the agents that act as them keep working until someone remembers to rotate each one.

**What Ambit does.** When your identity provider deactivates a person over SCIM, Ambit ends their console sessions, deletes their personal API keys, blocks tokens that are still valid, and revokes the app grants they stored. It stops the agents that act as them (agents are experimental). It keeps a record of each step. In one test on a test cluster, the first refusal of a revoked key came a median of about 350 ms after the revocation (20 runs); yours will differ.

## What you do

1. **Connect SCIM.** In the console, open **Settings → Offboarding**. It shows the SCIM address and a token. Add them as a SCIM app in your identity provider and turn on **Deactivate users**.
2. **Deactivate the person** in your identity provider, as you do today. Deleting the user has the same effect.
3. **Check that it worked.** The person's keys are gone (**Settings → All keys**), their browser is signed out, and a call with their old key is refused.
4. **Export the record.** **Settings → Evidence export → Offboarding** makes a ZIP file with one row for each offboarding (the trigger, the sessions ended, the keys deleted and the number of calls the gateway accepted afterwards), a list of the grants revoked, and a list of those calls. An empty list is the good result: the count should be 0.

![The history of a stop on an agent's page, with the link to the stop evidence.](../assets/console/agents-evidence.png)

## What to know before you rely on it

- **App grants.** Ambit revokes a stored app grant at the provider when you gave the app a revocation address. Where an app has none, Ambit deletes its own copy of the grant, and a token the provider already issued keeps working until it expires. [Offboarding](../offboarding.md) lists what each provider does.
- **Agents.** An agent that acts as the person is stopped. An agent that belongs to the person, but acts as itself, keeps working for `agents.orphanDays` (7 days by default), then is stopped. An admin can move it to a new owner.
- **The count.** The count of calls accepted afterwards starts 5 seconds after the offboarding, so calls already on their way are not counted. A call that the gateway refused with 401 or 403 is not counted.
- **Audit.** The two audit columns and the list of calls after need audit turned on, and audit is off by default.

## Read more

- [How to revoke a leaver's AI agent keys](../guides/someone-leaves.md): the steps, with commands you can run on a laptop.
- [Offboarding](../offboarding.md): the revocation formats, provider by provider.
- [Agents: how to stop an AI agent and prove it stopped](../agents.md)
- [Do a quarterly access review](../guides/access-review.md)
