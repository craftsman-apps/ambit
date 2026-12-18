---
title: "Personal API keys: use Ambit from coding tools and SDKs"
sidebar_label: Personal API keys
description: A personal API key lets one person use Ambit from Claude Code, Cursor, an SDK or an MCP client, with the same access rules, budgets and offboarding.
---

# Personal API keys

A personal API key lets one person use Ambit from a tool that cannot refresh a sign-in token: Claude Code,
Cursor, an OpenAI or Anthropic SDK, or an MCP client. A request with a key is treated like a request with
that person's token: the same access rules, budgets, audit records and offboarding.

## What a key is, and is not

- A key is a **personal credential**. It carries the access of its owner, never more. It carries the groups
  the owner had at their last console sign-in, for up to `apiKeys.inactivityDays`. When you remove someone from
  a group in the identity provider, their keys lose that group at their next console sign-in. For an immediate
  effect, offboard the person (or revoke their keys).
- A key is **not a service account**. It belongs to a person and stops when that person is offboarded or has
  not signed in to the console for a while. For a CI job or a background agent, an admin creates a
  [service account](service-accounts.md).
- The key is **shown once**, when you create it. Ambit stores only a SHA-256 hash and a short display prefix
  (`ambit_` and 4 characters). If you lose a key, revoke it and create a new one.
- Treat the key like a password: do not paste it into chat, tickets or a Git repository.
- A key starts with `ambit_`, so secret scanners can recognise a leaked key.

## Create and use a key

In a terminal you can make the key with `ambit key create --console-url <console address>`: you confirm a code on the console page `/cli`, and the CLI stores the key in your keychain (see [`ambit key create`](cli.md#ambit-key-create)). The same key can be made in the console:

1. Sign in to the console and open **My keys**.
2. Give the key a name (any characters, 1 to 100; it is a label, so nothing is made from it), choose the scope and the
   end date, and create it. A mistake is shown next to its field, with the reason.
3. Copy the key, choose the tab for your tool and copy its snippet. The console fills in your company's addresses and
   the model name you choose. The tabs are Claude Code, Codex, opencode, Hermes Agent, Kilo Code, pi, Cursor, SDK
   (OpenAI and Anthropic) and MCP.
   Where a tool reads an environment variable, the tab shows the line for bash or zsh, fish and PowerShell. The
   opencode tab shows opencode 2 first, and opencode 1 under **Version**.
   The `ambit connect` command is written for the shell you choose when a model ID needs quotes (for example an ID that
   starts with `=`, or that holds an apostrophe); for other IDs the command is the same in every shell.
4. To see the steps again later, choose the key's name in the list. The key's page shows its name, scope, dates, last
   use and owner, the command `ambit key set --url <llm>`, and the same tabs with `ambit_...` where the key goes. It
   never shows the key again.

Clients can send the key as `Authorization: Bearer <key>` or as `x-api-key: <key>`. Both work on both
gateways. Clients send the **provider's model ID** (for example `google/gemma-4-31b-it:free`), not the name of
the Model object.

With the `ambit` CLI you do not need to copy the snippets: `ambit connect <tool> --url <llm> [--model <model>]...`
writes the settings for Claude Code, Codex, opencode, Hermes Agent, Kilo Code and pi, and keeps the key in the keychain
of your computer; opencode 2 and Kilo Code read it from a file that only you can read (see
[Where the Ambit CLI keeps the key](#where-the-ambit-cli-keeps-the-key)).

The console writes these snippets for you. `<llm>` is the LLM address (for example `https://llm.example.com`),
`<mcp>` is the MCP address (for example `https://mcp.example.com/mcp`) and `<model>` is the provider's model ID.
[Connect your coding agents](guides/coding-tools.md) has the snippets for each tool.

**Claude Code**, merged into the `"env"` object of `~/.claude/settings.json` (never a project's
`.claude/settings.json`). Restart Claude Code and run `/status` to check the base URL:

```json
{"env": {"ANTHROPIC_BASE_URL": "<llm>", "ANTHROPIC_AUTH_TOKEN": "ambit_...", "ANTHROPIC_MODEL": "<model>",
  "ANTHROPIC_DEFAULT_OPUS_MODEL": "<model>", "ANTHROPIC_DEFAULT_SONNET_MODEL": "<model>", "ANTHROPIC_DEFAULT_HAIKU_MODEL": "<model>"}}
```

**Cursor**, in the model settings:

```text
OpenAI API Key: ambit_...
Override OpenAI Base URL: <llm>/v1
```

Cursor sends requests from its own servers, not from your computer. Ambit's LLM address must therefore be
reachable from the internet, over HTTPS. Cursor does not work with a local or private address such as
http://localhost, or with a cluster that cannot be reached from the internet. This exposes the LLM gateway to
the internet; it is protected only by keys and tokens.

**OpenAI SDK and other OpenAI-compatible tools**:

```bash
export OPENAI_BASE_URL=<llm>/v1
export OPENAI_API_KEY=ambit_...
```

**Anthropic SDK**:

```bash
export ANTHROPIC_BASE_URL=<llm>
export ANTHROPIC_API_KEY=ambit_...
```

**MCP, with Claude Code**:

```bash
claude mcp add --transport http ambit <mcp> --header "Authorization: Bearer ambit_..."
```

A key with scope `LLM` gets every tab except MCP. A key with scope `MCP` gets only the MCP tab, with commands for Claude Code, Codex,
opencode and Cursor. The model list on the screen shows only the models your access rules allow. After you create a
key, the console shows "Waiting for the first request with this key…" and then "First request seen at HH:MM". This
uses the same last-use data as the **Last used** column. Without the audit trail the console shows no line. After 5
minutes without a request it says "No request seen yet. Check the steps above, or see Audit."

## How `ambit key create` signs in

The key API of the console accepts only a person who is signed in the browser. The CLI has no browser session, so `ambit key create` uses a device sign-in:

1. The CLI asks the console for a request (`POST /auth/cli/start`, no sign-in needed) and sends the key it wants (name, scope, end date) and the computer name. The console checks the key rules at once, so a refused request fails before you open a browser. The answer holds a code (8 letters and digits without look-alikes, shown as `ABCD-2345`) and a secret that only the CLI knows.
2. In the console you open `/cli` and type the code. The page shows the key, the computer name (self-reported: the console cannot check it), the address that the command connected from as the Gateway saw it (behind a load balancer or a node that replaces the caller's address it is that address, the same for every request, and it does not show who started the command; the page says so for private and shared addresses) and the time, and you confirm or deny. Only the browser session that typed the code can answer.
3. The CLI asks for the answer with the secret in the body of `POST /auth/cli/poll`. After a confirmation it receives a grant once. The CLI sends it to `POST /api/keys`, and the key is made for you, with the same rules as in the console.

The code, the secret and the grant are never in a web address, and the console logs none of them. The answer to the start request holds only the code, the secret, the lifetime and the poll interval: no address. Starting needs no sign-in, so it is limited for all callers together: 2 starts a second (a burst of 20), and at most 1000 requests open at the same time; more are refused until some end. Each caller address also has its own limit: a burst of 5 starts, then one every 3 seconds, and at most 20 waiting requests (an IPv6 address counts by its /48). The limits count by the address that the Gateway saw. With `gateway.service.externalTrafficPolicy: Local` (default `Cluster`) the Gateway sees each caller's own address, so the page shows it and each address has its own limit; see [Keep the callers' addresses](install.md#keep-the-callers-addresses). When that address is private, loopback, link-local or shared (a node or a load balancer put its own address in place of the caller's), every caller has the same address, so such starts have the global limit only. A cluster whose nodes have public (global) IPv6 addresses is not covered by this: there the load balancer or node still puts one public address (one key) in place of every caller's, and all callers count as one address. A switch-off of `apiKeys.deviceSignIn` also refuses the poll and the key request (409, with the `reason` `device-sign-in-off`; `keys-off` when keys are off). A request lives 10 minutes. A grant lives 5 minutes, works once, works only for the key you saw, and only at `POST /api/keys`. It ends when your console session ends (sign-out, offboarding). A code can be looked up 5 times. A person (all their sessions together) can look up at most 10 different codes an hour (typing a code again costs nothing) and may type 5 wrong codes in 10 minutes; all people together may type 200 wrong codes in 10 minutes. The computer name must be `cli` and a host name (letters, digits, dot, dash, underscore), and the key name (at most 100 characters, counted as characters, not bytes) must not contain invisible characters or look like a key. The console keeps requests in memory: a restart ends the open ones, and you run the command again. The page says to confirm only a command you started yourself, just now. The command prints the address of the person who confirmed ("key created for ..."); if it is not yours, someone else confirmed your request, and an administrator should revoke the key. The history in **Settings → All keys** records who opened (the first time only), confirmed or denied a request (`cli-signin-open`, `cli-signin-confirm`, `cli-signin-deny`). These records and the `create` record of the key carry the request ID and the address that started the request (the address the Gateway wrote into `x-ambit-client-address`, which is a node's or a load balancer's address when the Gateway does not see the caller's own; and the `X-Forwarded-For` header as reported by the sender), so an administrator can link a key to the request that made it.

## Where the Ambit CLI keeps the key

`ambit connect` asks for the key once and stores it. It never writes the key into a tool's config file. The tool runs
`ambit key print --url <llm>` to read it.

Some tools cannot run a command to read the key, so `ambit connect` also writes the key to a file that only your user
can read (mode `0600`; on Windows an access list for your user only): opencode 2 reads `~/.config/ambit/opencode-key`,
because it sends model calls from a background service that does not see your terminal; Kilo Code reads
`~/.config/ambit/kilo-key`, because its VS Code extension starts Kilo in the background; `claude-desktop-mcp` reads
`~/.ambit/mcp-headers.txt`; and the MCP server of Hermes Agent (with `--mcp-url`) reads `~/.ambit/hermes-mcp-headers.txt`,
because Hermes reads MCP headers only from its config or its environment. `ambit key set` writes a new key into these files too, and `ambit disconnect` deletes them.
Their content is never printed, and the state file holds only a hash of it.

| System | Where the key is stored |
|---|---|
| macOS | the login keychain, item with the service `ambit` and the LLM address as the account |
| Windows | the Credential Manager, a generic credential with the target `ambit:<LLM address>` |
| Linux | the Secret Service over D-Bus (GNOME Keyring, KWallet, KeePassXC); it needs a D-Bus session and an unlocked keyring |

There is one key for each LLM address, and all tools connected to that address use it. If there is no Secret Service on
Linux (an SSH session, WSL without a desktop, a container), ambit stores the key in a file instead and prints a warning:
`<config folder>/ambit/keys/<16 hex digits>`, readable by your user only (mode `0600`, on Windows an access list for your
user only). On macOS and Windows a keychain error stops the command; it does not fall back to a file. `--key-store file`
chooses the file on purpose. The state file `connect.json` in the same `ambit` folder says which store holds the key and
what ambit wrote into which file. It never holds a key.

`ambit key print --url <llm>` prints the stored key and a line end, and nothing else. It reads only the keychain or the
file, so it needs no network and no cluster. On a terminal it refuses unless you add `--reveal`, so that the key does not
stay in the scrollback by accident; a tool runs it without a terminal. If no key is stored it exits with 1 and says which
`ambit connect` command stores one.

**What the keychain protects, and what it does not.** It keeps the key from other users of the computer, and out of
plain-text config files, backups and shell history. It does **not** keep the key from programs that run as your user:
`ambit key print` gives the key to any such program, because the tools need exactly that.

**Disconnecting does not revoke, unless you add `--revoke`.** `ambit disconnect` deletes the stored key when no other
tool uses it. The key itself stays valid at the gateway until you revoke it (next section).

## Revoke a key

In the console, open **My keys** and revoke the key. The gateway then refuses it. Do this when you disconnect for good,
when a computer is lost, or when you think someone else has the key.

From the CLI, `ambit disconnect <tool> --revoke` (or `--all --revoke`) revokes each key it deletes. It sends the key
to the console endpoint `DELETE /api/keys/self` as `Authorization: Bearer <key>`:

- The key itself is the only credential. The endpoint has no key ID and does not read the session cookie, so a key
  can revoke only itself, and a signed-in browser cannot trigger it. Someone who has stolen a key can revoke it,
  which gains them nothing.
- `204`: the key is deleted at once; the History has the action `revoke-self` with the owner as actor. `401`: the
  key is not in the Ambit format, unknown, or revoked already (one answer for all three). `429`: more than 30
  requests a minute after a burst of 10, counted per console process (`Retry-After: 60`). `503`: this console is not
  the key writer yet (`Retry-After: 15`).
- It works also when keys are switched off in the settings: revoking is always safe.

```sh
curl -X DELETE -H "Authorization: Bearer $AMBIT_API_KEY" https://console.example.com/api/keys/self
```

## Scope, end date and limits

| Item | Rule |
|---|---|
| Scope | `LLM`, `MCP`, or both. A key is refused on a gateway outside its scope. |
| End date | 30, 90 or 365 days, chosen at creation. Default 90. Not longer than `apiKeys.maxDays`. |
| Inactivity | A key also stops when its owner has not signed in to the console for `apiKeys.inactivityDays` (default 30). Each console sign-in restarts this count and copies the owner's current groups onto all their keys. |
| Keys per person | At most 20 active keys. |
| Creations per person | At most 10 per hour. A console restart resets the count. |
| Name | 1 to 100 characters. |

A key that has stopped is deleted and is never revived. The person creates a new one. Lowering a setting
lowers existing end dates for good, and a later raise of `apiKeys.maxDays` does not extend them. Changing
`apiKeys.inactivityDays` recomputes when each key stops, never past its end date.

Each key shows a status: **Active**, **Stops soon** (within 7 days), **Stopped — owner inactive** (no console
sign-in for `apiKeys.inactivityDays`) or **Stopped — end date**. A stopped key is deleted within the hour.

Seven days before a key stops, the console shows a banner on every page to its owner. If the key stops because
the owner has not signed in, the banner asks them to sign in again; if it reaches its end date, the banner asks
them to create a new key before that date. Ambit sends no email.

If the console says **Sign in again to create keys**, your session started before this release. Sign out and
sign in again.

## What admins see

![A key's page: owner, kind, scope, dates, and the steps to connect a tool with a placeholder where the key goes.](assets/console/console-key-page.png)

**My keys** is a table of your own keys. A row opens the key's page at `/keys/<key ID>`: facts, **Connect a tool** and **Revoke** in the danger zone. An old link `/keys?key=<key ID>` goes to the page. The address holds the key ID, never a key. If an address holds a value that is not a key ID (for example a pasted key), the console replaces it at once with `/keys` and a short message, so the value stays neither in the address bar nor in the Back history, and the page never shows it. A person sees and opens only their own keys.

![Settings → All keys: the settings in words, the table, and a quick look on the right with the history of one key.](assets/console/console-all-keys-panel.png)

Under **Settings → All keys**, admins see:

- **The settings in words**, in two groups (personal keys, service account keys), and how to change them. They are Helm
  values, so the page is **read-only**: it names each value and links to this page.
- **Every key** in a table: owner, name, kind (personal, agent or service account), scope, the first characters, status
  and end date. A note under the status says **Stops soon**, **Not used for N days** (needs the audit trail, otherwise
  last use is unknown) or **End date lowered**. Search by key name, and filter by kind, status and owner. The page says how many keys match;
  it draws the first 200.
- **A quick look.** A row opens a panel on the right (`?key=<key ID>`): the facts, the history of that key and a
  **Revoke** button with a confirmation that names the key. **Show calls** opens **Audit** filtered by the key ID. The
  owner of an agent key links to the agent, and the owner of a service account key links to the account's page.
- **The History**, a table with when, who, action, key, owner and detail. Actions are in words (**Key created**,
  **Key revoked**, **Deleted by the console**, **Command-line sign-in opened**, **confirmed**, **denied**,
  **Service account created**, **Settings changed** and so on). When the console deletes a key by itself, the **Who**
  cell says **Ambit (automatic)** and the reason: the owner did not sign in within the inactivity limit, or the end
  date passed. A key made by `ambit key create` shows the sign-in steps, the computer name and "Forwarded for (not
  verified)": the address in the `X-Forwarded-For` header, as the sender reported it. Filter by action and owner; it
  shows 50 rows a page. The key is a link while it exists and says "(deleted)" after. The History keeps the newest 500
  changes, never shows a key or its hash, and every sign-in that refreshes keys is also written to the console log.

![The History: one line a change, with the key as a link, who did it and why.](assets/console/console-all-keys-history.png)

Everyone who can sign in can create keys. A person sees and revokes only their own keys. A person who is not an admin
who opens **All keys** is told so in words.

### API for the pages

All of these need a console session. The admin answers are `403` for a person who is not an admin.

| Method and path | Answer |
|---|---|
| `GET /api/keys` | The person's own keys, the addresses for the setup steps, the settings. |
| `GET /api/admin/keys` | Every key, and the settings with `serviceAccounts: {enabled, maxDays, exposureDays, lastUsedAvailable}` added. |
| `GET /api/admin/key-events` | The History: each event has `at`, `actor`, `action`, `keyId`, `email`, `detail`, and (new) `keyName` and `keyPrefix`, so a deleted key can still be named. |
| `DELETE /api/admin/keys/{id}` | `204`: revoke any key. |

The action `cleanup-delete` carries the detail `because=inactivity` or `because=end-date`. A record written before this release has no reason, and the page shows no reason for it.

## Settings

Set these in the Helm values. A change restarts the console, which applies the new values to all existing keys
before it serves requests.

| Value | Default | Meaning |
|---|---|---|
| `apiKeys.enabled` | `true` | `false`: the gateways accept tokens only, and every key is refused after the next gateway update (a few seconds), even if the console is down. Keys are kept. Creating a key answers 409. Revoking still works. Switching back on restores keys that have not stopped. This is the **emergency stop for all keys**: deleting key Secrets with `kubectl` is refused by design. |
| `apiKeys.inactivityDays` | `30` | Days without a console sign-in before a key stops (1 to 365). |
| `apiKeys.maxDays` | `365` | Longest end date a person may choose: 30, 90 or 365. |
| `apiKeys.deviceSignIn` | `true` | `false`: the console refuses the sign-in of commands (`ambit key create`; see [How `ambit key create` signs in](#how-ambit-key-create-signs-in)) with the message "sign-in of commands is switched off on this console", and records the refusal (area `cli-sign-in`, reason `device-sign-in-off`). Keys made in the console keep working. Use it where a policy blocks device sign-in flows. |
| `llm.jwt.requireEmail` | `true` | Refuse tokens without a usable `email` claim at the LLM gateway. |
| `mcp.jwt.requireEmail` | `true` | The same, at the MCP gateway. |

With `requireEmail: false`, a token without an email is identified by its subject (`sub`). Offboarding cannot
block such a token before it expires. See [upgrading.md](upgrading.md).

## Offboarding

When the identity provider deactivates or deletes a person (SCIM), Ambit:

1. adds their email to the gateway block list, so their keys and tokens are refused after the next gateway update (a few seconds);
2. deletes all their keys, and records how many.

Reactivating the person removes the block. Their old keys stay deleted. They create new ones.

[Service account](service-accounts.md) keys are not affected, with one exception: when the person is an admin who
issued a service account key, that key stops within `serviceAccounts.exposureDays` (default 7 days) unless it is
rotated (the exposure rule).

When the identity provider changes a person's email, Ambit deletes the keys under the old email. Keys follow
the identity: the person creates new keys, which carry the new email.

While keys are still left to delete, the SCIM endpoint answers **503** with `Retry-After: 30`. Identity
providers retry on 503, so the change completes later. Offboarding of SaaS grants is described in
[offboarding.md](offboarding.md).

## How the gateway checks a key

Every request to the LLM or MCP gateway must pass these checks. A request that fails one gets **403** (while keys are on).
On the LLM gateway, a request with no key and no token at all (or an empty one, such as `Authorization: Bearer ` with
nothing after it) gets 403 with the message "authorization failed: no Ambit key or token was sent", which says how to
send a key. Every other refusal keeps its message.

1. The request has a credential. If it carries `x-api-key`, or `Authorization: Bearer ambit_...`, it presents a
   key, and **only the key counts**. A token sent alongside is ignored; the audit record names the key's owner and
   key ID, never the token's owner.
2. The key's hash matches a stored key, and the key has the scope of this gateway.
3. The key has not passed its end (`until`). `until` is the earlier of the chosen end date and the last
   console sign-in plus `apiKeys.inactivityDays`.
4. The owner's email is not on the offboarding block list.
5. The owner's groups (from the key) allow the model, the MCP tool and the budget, as for a token.
6. For the key of an [agent](agents.md) (experimental): if the key names source ranges, the client address is inside one
   of them (checked with step 2), and the MCP tool is in the agent's scope (checked with step 5).

A request without a key must carry a valid token, with a usable `email` claim unless `requireEmail` is
`false`. A token whose email ends with `@svc.ambit.internal` (the [service account](service-accounts.md) domain) is
refused; with `requireEmail: false`, so is a token without an email whose subject ends with it. With
`serviceAccounts.enabled: false`, the keys of service accounts are refused at step 2.

Before the request goes on, the gateway removes the `Authorization` and `x-api-key` headers. The provider or
MCP server never receives the key. Ambit then adds the provider's own credential. Audit records show the key
ID, never the key.

## Console test keys

The **List tools** and **Call a tool** buttons on an MCP server page ([the server page](guides/console.md#the-mcp-server-page)), and the **Send test call** button on a model page ([the model page](guides/console.md#test-a-model)), need a key. The console makes one for each press, uses it once, and deletes it. You do not see it, you do not copy it, and the console never shows it, logs it, or sends it to your browser.

A console test key is an ordinary key (for a server press an MCP key, for a model press an LLM key) with these limits:

- It lives at most **5 minutes**. The gateway refuses it after that, even if the console cannot delete it.
- It is for **one model** (the model button: one small chat call and a probe that shows nothing) or for **one tool call or one list of tools** on one server. For **Call a tool** it can call only that one tool, and only a tool the server marks as read-only, with no arguments.
- It has the groups you have now, so the gateway answers the same as for your own key. A refusal is a real answer, and it is in Audit.
- It is not in **My keys** and does not count in your 20 keys and 10 keys an hour. Admins see live test keys in **All keys**, marked "Console test", and can revoke one by its ID.
- Offboarding a person deletes their test keys with all their other keys.

Limits for the buttons: 6 presses a minute, 60 an hour and 2 at the same time for each person; for the whole installation, 20 live test keys and 60 new test keys a minute. Over a limit, the console answers 429 and says which limit.

The press is recorded in Audit as an app event with the person, the server, the tool, the key ID and the result. Each call that the gateway served is in the access log with `ambit.console_test` set to `1`; the Audit page shows a "console test" tag on it, the call panel has a "Test" line, and the evidence export has a `console_test` column (the last column of `calls.csv`).

**For operators.**

- The test key is safe only when the gateway applies the extra rule that the controller adds to the MCP access policies (for the server buttons) and to every model object (for the model button; a router line and a fallback copy refuse test keys, so a test key reaches only the model it was made for). The controller publishes the second mark as `consoleTestLLM`. The model route of the chart accepts a test key on the chat path only, and on the Codex model-list route that the console uses to see that the key is loaded. The console makes no key until the controller has published that this rule is in force for the current rules (the settings `consoleTestMCP` for the server buttons and `consoleTestLLM` for the model button, in the ConfigMap `ambit-access-mode`). Until then the buttons answer "the gateway is not ready" (503, try again in a moment). Only the controller may write that ConfigMap; the admission policy `ambit-access-mode-writer` enforces it.
- The model test sends the model's own name, so it is never routed by a ModelRouter. A model with a fallback is called through its failover: the main model answers, and the fallback copies refuse a test key. A test call is a real call: it counts in the person's budgets and limits, and it may cost a few tokens.
- **A policy you write yourself that accepts keys by their label** (an `AgentgatewayPolicy` or a route that reads the Ambit key labels) would accept a test key as it accepts any key. Make it refuse keys that carry `consoleTest` in their metadata (`!has(apiKey.consoleTest)`). The public front door does this already.
- The model button is shown only when the LLM route is on (`llm.enabled`) and has a host name (`llm.host`); the chart then gives the console the setting `AMBIT_TEST_LLM_URL`. With the route off, the button is not shown and the console starts as before.
- The console sends the test call to the gateway inside the cluster (`AMBIT_GATEWAY_URL`, set by the chart). It does not use the public address and does not use a proxy.
- Ten people pressing at the same moment can use all 20 live test keys. Others then get 429 for a short time.
- The press record is sent without waiting. If the collector is down, a record can be lost; the alert `AmbitConsoleAuditSendFailed` ([Alerts](alerts.md)) fires. The access log of the gateway still has every call.
- To turn the buttons off, set `console.testCalls.enabled=false`. The buttons then disappear and the console makes no test key.
- After a rollback to the earlier console, test keys that are still alive show in the key lists for at most 5 minutes. This is harmless.

## Keys of agents

A key can belong to an [agent](agents.md): created through `POST /api/agents/{name}/keys`, MCP only, with the agent's scope
and optional source ranges in its metadata. It is a key of its owner in every other way: it is listed in **My keys**, counts
among the 20 keys of a person, is revoked in the same way, and is deleted when the person is offboarded. Agent keys end
after at most `agents.keyMaxDays` (default 90) days. The **My keys** list shows the agent's name for such a key.

## Operations

- **One console replica.** The chart refuses `console.replicas` above 1. The console Deployment uses
  `RollingUpdate` with `maxSurge: 0`: the old pod stops before the new one starts.
- **One writer.** The Lease `ambit-key-writer` names the console pod that may write keys. After a console
  restart, key writes are refused for about 15 seconds (the answer is 503) while the old Lease expires.
- **Admission policies.** The chart installs two `ValidatingAdmissionPolicy` objects. `ambit-keys-writer` lets
  only the console's service account write key Secrets, owner records and key events. `ambit-key-lease` lets
  only the console change or delete the Lease, so no other component can take the Lease over, or delete it
  and so stop key writes. The namespace controller and the garbage collector may
  delete these objects, so a namespace can always be removed. This needs `kube-controller-manager` started
  with `--use-service-account-credentials`. kind and most kubeadm-based clusters start it this way. On managed
  services (EKS, GKE, AKS) you cannot see this flag; check with your provider. Without it, the namespace
  controller runs as a shared account that this policy does not allow, and a namespace that holds keys cannot
  be deleted. Deleting the key objects yourself is refused too. Run `helm uninstall` first (it removes the
  policies), or delete the `ambit-keys-writer-*` policy bindings, then delete the namespace.
- **Uninstall.** `helm uninstall` removes the policies but not the key Secrets, owner records and key events:
  the console created them, not Helm. They work again if you install Ambit again in the same namespace. If you
  do not want that, delete them after the uninstall:

  ```bash
  kubectl -n <namespace> delete secret -l ambitproject.dev/key=true
  kubectl -n <namespace> delete secret -l ambitproject.dev/key-owner-record=true
  kubectl -n <namespace> delete configmap -l ambitproject.dev/key-event=true
  ```
- **No Lease-holder check.** The policies do not check which console pod holds the Lease. This is on purpose.
  The API server can keep an old copy of the Lease for hours, and a check on that copy refused every key
  write, including the deletions that offboarding needs. Do not add such a check. The console decides which
  pod writes.
- **Trust.** A component that can create pods in the Ambit namespace can run as the console's service account.
  Such components (for example, controllers that create pods there) are trusted like namespace admins. Such a
  component can create or delete keys. Give the right to create pods in the Ambit namespace only to accounts
  you trust as administrators.
- **Hourly repair.** Every hour, and at each start, the console re-checks all keys. It deletes keys that have
  stopped, keys of offboarded people and unreadable keys, and re-applies the settings and each owner's groups.
- **Accepted risk.** A stale console pod could make one write in the few seconds of a takeover. Only a pod that
  runs as the console's service account can do this. The effects are small: offboarding does not depend on key
  deletion (the block list refuses the email anyway); an extra key still carries only its owner's access
  and ends at its `until`; a key may keep older groups until the next repair, at most one hour.
- **Console down.** Keys keep working until their `until`. Creating, refreshing and revoking keys, and SCIM
  offboarding, wait until the console is back. Requests that need a Connection token (SaaS access through the
  console's token broker) fail until the console is back.
- **Never enable agentgateway CEL debug tracing.** It can print keys in clear text. The chart never turns it
  on.
- **Kubernetes 1.30 or later.** The chart refuses to render on older clusters.

## Measured

Kubernetes v1.37.0 (kind), agentgateway v1.6.0, 2026-10-11. One run only; do not treat these numbers as guarantees. Test cluster: kind v0.33.0, Ambit commit 214fd2d.

| Measure | Result |
|---|---|
| Memory, 0 to 1,000 keys | control plane 65 to 87 MiB, proxy 12 to 23 MiB (an upper bound: the test Secrets carried an extra annotation and traffic ran during sampling) |
| All 1,000 keys accepted | 8.4 s after the first Secret was created (loading took 5.4 s; includes one sweep of 1,000 requests) |
| Revocation to first refusal (20 runs) | median about 350 ms (20 runs, one key each for 20 people; six runs about 55 ms, the others 320 to 414 ms), maximum 414 ms |
| Console restart, repair of 20 keys | 24 s (most of it is the 15 s Lease wait) |
| Proxy pod restart to first success with a key | 3.4 s |
