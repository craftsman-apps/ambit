---
title: How to revoke a leaver's AI agent keys
sidebar_label: Offboard someone who leaves
description: Connect your identity provider over SCIM, deactivate a person, and see their keys, sessions and app grants end, with a record as proof.
---

# How to revoke a leaver's AI agent keys

**What you get:** when your identity provider deactivates a person, Ambit stops their access within seconds. It deletes their personal API keys, ends their console sessions, blocks tokens that are still valid and revokes their connected apps at the vendor. It keeps a record of what it did.

## Before you start

You need:

- the cluster from the [Quick start](../quick-start.md) with the people of [Different models for different teams](models-per-team.md). This guide offboards User04, who is in `engineering`;
- the model rule `engineering-models` and the tool rule `engineering-time` ([Give an agent tools and apps](mcp-apps.md)), so that User04 has something to lose;
- no budgets that block User04. If you did [Set spending limits](spending-limits.md), delete its budgets first and wait a minute:

  ```sh
  kubectl -n ambit-system delete budgets.ambitproject.dev engineering sales
  ```

- two personal API keys for User04, made in the console as in [Connect your coding agents](coding-tools.md): one with the scope **LLM**, in `USER04_KEY`, and one with the scope **MCP**, in `USER04_MCP_KEY`. Keep User04 signed in to the console in a browser. User01 also needs a key, in `USER01_KEY`.

In real use, your identity provider (Okta, Entra ID) sends the SCIM requests. In this guide you send them yourself with `curl`, so you can see each step.

## 1. Find the SCIM address and token

In the console, open **Settings** and then **Offboarding**. The page shows the base URL of the SCIM endpoint and a bearer token behind **Show token**. In your identity provider, add a SCIM app with this URL and token, and turn on **Deactivate users**.

For this guide, read the token from the cluster. The command puts it in a variable without printing it:

```sh
SCIM=http://console.localtest.me:8080/scim/v2
SCIM_TOKEN=$(kubectl -n ambit-system get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
```

The endpoint refuses requests without the token:

```sh
curl -s -o /dev/null -w 'HTTP %{http_code}\n' $SCIM/Users
```

```text
HTTP 401
```

## 2. Provision User04

Your identity provider creates a user in Ambit before it can deactivate one. Create User04 the way the provider does:

```sh
curl -s -X POST $SCIM/Users -H "Authorization: Bearer $SCIM_TOKEN" -H 'Content-Type: application/scim+json' \
  -d '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"user04@example.com","active":true,"emails":[{"value":"user04@example.com","primary":true}]}' | tee user04-scim.json
ID=$(sed -E 's/.*"id":"([^"]+)".*/\1/' user04-scim.json)
```

The answer has `"active":true` and an `id`. The address in `userName` and `emails` must be the address User04 signs in with.

## Check that User04 has access

Before you offboard User04, check that the keys and the session of that person work. The function `mcp` is the one from [Give an agent tools and apps](mcp-apps.md).

```sh
curl -s -o /dev/null -w 'User04 LLM key: HTTP %{http_code}\n' http://llm.localtest.me:8080/v1/chat/completions \
  -H "Authorization: Bearer $USER04_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"nvidia/nemotron-3-super-120b-a12b:free","messages":[{"role":"user","content":"hi"}]}'
mcp "$USER04_MCP_KEY" '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

The first command prints `User04 LLM key: HTTP 200`. The second lists the tool `time_get_current_time`. In the console, **Settings → All keys** lists User04's keys as **Active**, and User04's browser is signed in.

## 3. Deactivate User04

```sh
curl -s -w '\nHTTP %{http_code}\n' -X PATCH $SCIM/Users/$ID -H "Authorization: Bearer $SCIM_TOKEN" -H 'Content-Type: application/scim+json' \
  -d '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}'
```

The answer has `"active":false` and ends with `HTTP 200`. Deleting the user in the identity provider (`DELETE $SCIM/Users/$ID`) has the same effect.

## Check it works

Run the same checks as before. The gateway needs a few seconds to learn about the block, so repeat a command if it still shows 200.

```sh
curl -s -o /dev/null -w 'User04 LLM key: HTTP %{http_code}\n' http://llm.localtest.me:8080/v1/chat/completions \
  -H "Authorization: Bearer $USER04_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"nvidia/nemotron-3-super-120b-a12b:free","messages":[{"role":"user","content":"hi"}]}'
mcp "$USER04_MCP_KEY" '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

```text
User04 LLM key: HTTP 403
authorization failed
HTTP 403
```

User04's console session ended. Reload the console in the browser of that person, and it shows the sign-in page. The console API answers `401` for the session cookie of that person. The keys are deleted, not only blocked: as an admin, open **Settings** and **Keys** and see that User04 has none. User01 is not affected:

```sh
curl -s -o /dev/null -w 'User01 LLM key: HTTP %{http_code}\n' http://llm.localtest.me:8080/v1/chat/completions \
  -H "Authorization: Bearer $USER01_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"nvidia/nemotron-3-super-120b-a12b:free","messages":[{"role":"user","content":"hi"}]}'
```

```text
User01 LLM key: HTTP 200
```

### The record

Ambit keeps a record of each offboarding. As an admin, open **Settings** and **Offboarding**, or read the same data from the console API. The record for User04 looks like this. Your times and counts are different:

```json
{
  "email": "user04@example.com",
  "person": "p-abcdefghijklmnopqrstuvwx",
  "at": "2026-10-13T08:20:07.193204178Z",
  "trigger": "scim PATCH active=false",
  "grants": [],
  "sessionsEnded": 2,
  "gatewayBlocked": true,
  "keysDeleted": 3,
  "completeSuccess": true
}
```

- `person`: the random person ID of the address when it was offboarded (empty if the address had none). It is not the identity provider's account ID.
- `sessionsEnded`: the console sessions that were ended.
- `gatewayBlocked`: the gateways now refuse the person's email, even for a token that has not expired.
- `keysDeleted`: the personal API keys that were deleted.
- `grants`: one line for each connected app, with `revokedAtProvider` set to `true` when the vendor confirmed the revocation. The list is empty here because User04 connected no app. A revocation that a vendor does not confirm shows its error and marks the record `completeSuccess: false`. Which vendors truly revoke is in [Offboarding](../offboarding.md).

## 4. Prove it to an auditor

In the console, open **Settings → Evidence export**. In **Offboarding**, set both dates to today and select **Download**. In `offboarding.csv` of the ZIP file, the row for `user04@example.com` has `gateway_blocked` `true` and `accepted_calls_after` `0`: from 5 seconds after the offboarding (calls already in flight) until the export, the gateway accepted no call of User04 that the audit store kept. `first_refused_call_after` has the time of the first refused request from the [Check it works](#check-it-works) step. The last column, `person`, is the random person ID of the record (as the console shows it on **Settings → Offboarding**). The first three columns come from the audit store: without `evidence.enabled: true` they are empty, and the manifest says why. The page shows the ZIP's SHA-256; send it to the auditor with the file. What each column means is in [Offboarding](../offboarding.md#prove-it-to-an-auditor-the-offboarding-export).

## Their agents

If the person made [agents](../agents.md) (experimental), offboarding stops them: each person-mode agent goes through the stop state
machine (stop list, keys deleted, every Gateway confirms). An agent that is a service account with this person as owner keeps working
for 7 days and shows as orphaned; move it to a new owner (`PUT /api/agents/{name}/owner`) or it is stopped.

## If the person comes back

Reactivating the user in the identity provider (SCIM PATCH `active=true` of the same user) lifts the block. The old keys and app grants stay deleted. The person signs in with the same person ID and creates new keys.

If the identity provider **creates a new SCIM user** for an address that was offboarded (for example after deleting the user and hiring someone again), Ambit also unblocks the address and marks the record `released`. The next sign-in binds a **new person ID** and adopts nothing of the former person; this is true also when the same identity provider account is used again, because the former person's objects were removed at the offboarding. A new SCIM user for an address that is already active and bound to a person does not release it.

While a user is deactivated, the console refuses to make keys for that person with `this person is offboarded`.

## If the address is given to someone else

If your identity provider gives the address of a leaver to a new person, the first sign-in of the new person is refused and the address is **held**
(the person sees: "Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you."). Nothing of the leaver is
deleted by the hold; an admin decides. Sign in as an admin, then:

```
curl -s -H "Cookie: ambit_session=$SESSION" https://ambit.example.com/api/people/held
curl -s -X POST -H "Cookie: ambit_session=$SESSION" -H 'Content-Type: application/json' \
  -d '{"decision":"new-person","rulesChecked":true}' https://ambit.example.com/api/people/user04@example.com/resolve
```

`new-person` offboards the leaver first (keys, app connections, agents) and then lets the new person in with a new person ID. Check the AccessRules that name the address in `users` before you
send it. When the address is held, an admin can also decide in the console on **Settings → Offboarding** (**Held addresses**): "The same person", "A new person", "Not this account" (refuse the refused account and keep the current person), or the bulk decision for every held address of one identity provider. The details, including `formerPerson` and `not-this-account`, are in [Offboarding](../offboarding.md#an-address-that-arrives-with-another-account).

## Related

- [Offboarding](../offboarding.md): which vendors truly revoke a person's grants.
- [Personal API keys](../api-keys.md): how keys follow the identity, and what offboarding does to them.
- [Give an agent tools and apps](mcp-apps.md): connected apps.
- [Do a quarterly access review](access-review.md): the access review export.
