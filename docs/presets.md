---
title: "App presets: ready entries for GitHub, Slack and other apps"
sidebar_label: App presets
description: A preset is a ready entry for a work app whose vendor runs its own MCP server with per-person sign-in. How an admin adds an app, and what a preset holds.
---

# App presets

A preset is a ready entry for a work app (GitHub, Slack, Salesforce and others) whose vendor runs its own MCP
server with per-user sign-in (OAuth). It holds the vendor's URLs, scopes and setup steps, so an admin does not
type them. Every preset shown in the console has passed a live test with a real test account. A preset that has
not passed is not shown.

A preset does not hold secrets. The company registers its own OAuth app at the vendor and enters that app's
client ID and secret in Ambit.

## Adding an app

Open Apps, then "Add an app". There are four screens.

1. **Choose.** A grid of presets with a search box and category buttons. Each card can show `tested <date>`,
   `preview` (the vendor's server is in preview) and `needs: ...` (an access program or plan the vendor
   requires). "Custom app..." opens the manual form.
2. **Set up.** Two parts.
   - "At <vendor>": numbered steps to register an OAuth app. The steps contain the callback URL of your Ambit
     install, with a Copy button.
   - "In Ambit": values the preset needs from you (for example your Salesforce My Domain or ServiceNow
     instance name), the name users see (any characters; the form shows the Kubernetes name the console
     makes from it, for example `jira-cloud`), the client ID and the client secret. A mistake is shown next to
     its field with the reason, and the button says what is still to do. "Advanced" shows the
     MCP server URL and the scopes. Changing either is allowed; the app is then a custom app. The screen says
     whether Ambit can revoke a person's access at that vendor when they leave (see
     [offboarding.md](offboarding.md)).
3. **Add.** Ambit creates the client secret, a Connection and a Server together. In GitOps mode it opens one
   pull request that holds both files. The Connection carries the server URL and the resource, so it is bound
   to that server.
4. **Pick tools.** After the app is added and you have connected your own account, you read the tool list (see
   "The tool reader"), tick the tools to allow (all unticked at first), choose groups, and create an access
   rule. "Skip" creates no rule. The result line states who has access, counted from all rules.

Rules and limits:

- A Connection that has a server URL is bound. Any other Server that names it is refused: `Ready=False`,
  reason `ConnectionBound`.
- Changing the server URL or the resource of a connection after users have connected makes their grants
  "reconnect": each user signs in again.
- `authorizeParams` (extra authorize query parameters) allows at most 16 entries. These keys are refused:
  `client_id`, `redirect_uri`, `state`, `code_challenge`, `code_challenge_method`, `scope`, `resource`,
  `response_type`, `response_mode`, `request`, `request_uri`.
- Production presets accept `https` URLs only. A testing preset (`AMBIT_TEST_PRESETS`, Helm value
  `console.testPresets`) may also use plain `http`, only for `localhost` and hosts under `localtest.me`, `.svc` or `.svc.cluster.local`
  hosts.
- For apps whose tokens do not expire (for example GitHub), Ambit cannot tell when the app cancels a token.
  If the agent loses access, choose Connect again on the Connections page.

### Removing an app

- Direct mode: "Remove app" also removes the Server that the same preset addition created.
- GitOps mode: the Server stays in Git. Remove it with a second pull request. This is a known limit.

### Unfinished additions

An addition can stop half way (for example the console restarts after it created the secret). The Apps page
lists these as unfinished additions with "Finish" and "Remove".

- Direct mode hides additions younger than 10 seconds, because they may still be running.
- Removing a complete addition is refused; use "Remove app" instead.
- In GitOps mode "Remove" is offered only when no open or merged pull request uses the branch.

## Run a server from an image

A server with `connection` can also be an `image` that talks HTTP, for example an open-source MCP server that you
run in your cluster and that reads the user's token from the `Authorization` header instead of keeping its own
sign-in. Set `transport: streamable-http` (or `sse`) and `mcpPort`. A `stdio` image with `connection` is refused
(`connection needs a remote server (url), or an image whose transport is streamable-http or sse`).

Each call reaches the container through ToolHive's proxy with the calling person's own token in
`Authorization: Bearer <token>`. The server must accept that token and must not ask the person to sign in again.

Configure the container with `env` and `args` (images only; set by an admin or in GitOps, the console's request
form does not offer them):

- `env` is a list of variables. Each has a `name` and either an inline `value` or a `secretKeyRef` (`name` and `key`
  of a Secret in Ambit's namespace). Put a secret value only in a Secret. A Secret key becomes the variable; two
  variables cannot use the same Secret (use one Secret for each). Names that ToolHive sets (`TOOLHIVE_*`,
  `MCP_TRANSPORT`, `MCP_PORT`, `FASTMCP_PORT`, `MCP_HOST`) are refused. At most 16 variables. A variable may not take its value from a
  Secret that Ambit uses itself: the Secrets that Ambit makes (`ambit-console-keys`, `ambit-initial-admin`, `ambit-clickhouse`, `ambit-valkey`,
  `ambit-otel-collector-token`, `ambit-otel-collector-clickhouse`, `ambit-router-credentials`, `ambit-dex-config`, `kgateway-xds-cert`, `ambit-session-key`, `ambit-public-session-key`, and the names that start with `ambit-capture-`, `ambit-conn-`,
  `ambit-llm-`, `ambit-key-`, `ambit-sso-` or `sh.helm.release.v1.`) and every Secret that your values name (certificates,
  database passwords, the OAuth Secrets, the GitOps key, the notification address), including the Secrets that the environment of the
  Ambit components takes from the subcharts (agentgateway and the ToolHive operator), and every Secret that a `Model`, one of its
  `additionalEndpoints` or a `Connection` points to. Approving such a request is refused (field
  `env`), and a `Server` that names one is not started: its `Ready` condition says `SecretRefused`. Copy the value into a Secret with
  another name and use that one. To change the value of one of Ambit's own Secrets, see [Rotate Ambit's own Secrets](install.md#rotate-ambits-own-secrets).
- `args` are passed to the container after the image's own command. At most 32.

To list the tools of the server and to bind the Connection to it, set the Connection's `serverURL` to the address of
the server's ToolHive proxy: `http://mcp-<server name>-proxy.<namespace>.svc:8080/mcp` (`/sse` for `sse`). The token
broker then gives a token only to that server, and an admin can use "Use my account to read tools" as for a remote
server. The console reaches the proxy for that, and only for a bound server. A Connection with no `serverURL` also
works, but then the tools are not listed and a rule grants the whole server or names its tools.

The server is added to the gateway once its proxy answers. It does not need a token for that: any answer below HTTP
500, including 401, counts.

### Example: Google Workspace MCP (not tested with a real Google account)

This is an example, **not tested with a real Google account**. It runs
[google_workspace_mcp](https://github.com/taylorwilsdon/google_workspace_mcp) (MIT) in its external OAuth mode:
the server keeps no sign-in of its own and uses the Google token that Ambit's token broker adds to each call.
Read-only, with the scopes `openid email` and `gmail.readonly`.

What the settings come from (the project at commit `53c392d`, version 2.4.0):

- Image `ghcr.io/taylorwilsdon/google_workspace_mcp`, tags such as `2.4.0`, `2.4`, `2` and `latest`
  (`.github/workflows/docker-publish.yml`, `type=semver` tags; `helm-chart/workspace-mcp/values.yaml:5`). Ambit
  needs a digest: look up the digest of the tag you reviewed (for example with `docker buildx imagetools inspect`)
  and use `ghcr.io/taylorwilsdon/google_workspace_mcp@sha256:<64 hex>`.
- It listens on port 8000 and starts with `--transport streamable-http` (`Dockerfile:33`, `Dockerfile:48`).
- `MCP_ENABLE_OAUTH21=true` and `EXTERNAL_OAUTH21_PROVIDER=true` select the external mode; the second needs the
  first (`auth/oauth_config.py:96`, `auth/oauth_config.py:108-113`).
- `GOOGLE_OAUTH_CLIENT_ID` is still required in OAuth 2.1 mode (`main.py:236-248`, `core/server.py:618-622`); the
  client secret is not required in external mode (`core/server.py:624`).
- `WORKSPACE_MCP_READ_ONLY=true` requests only read-only scopes and disables tools that write (`main.py:643-647`, `auth/scopes.py:268`).

```yaml
apiVersion: ambitproject.dev/v1alpha1
kind: Connection
metadata: { name: google-gmail }
spec:
  displayName: Google (Gmail, read only)
  authorizationURL: https://accounts.google.com/o/oauth2/v2/auth
  tokenURL: https://oauth2.googleapis.com/token
  revocationURL: https://oauth2.googleapis.com/revoke
  clientID: <your OAuth client ID>.apps.googleusercontent.com
  clientSecretRef: { name: ambit-conn-google-gmail }   # Ambit's Secret for the client secret
  scopes: ["openid", "email", "https://www.googleapis.com/auth/gmail.readonly"]
  authorizeParams: { access_type: offline, prompt: consent }
  serverURL: http://mcp-gmail-proxy.ambit-system.svc:8080/mcp
---
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: gmail }
spec:
  displayName: Gmail (read only)
  image: ghcr.io/taylorwilsdon/google_workspace_mcp@sha256:<64 hex>
  transport: streamable-http
  mcpPort: 8000
  connection: google-gmail
  env:
    - { name: MCP_ENABLE_OAUTH21, value: "true" }
    - { name: EXTERNAL_OAUTH21_PROVIDER, value: "true" }
    - { name: WORKSPACE_MCP_READ_ONLY, value: "true" }
    - { name: GOOGLE_OAUTH_CLIENT_ID, value: <your OAuth client ID>.apps.googleusercontent.com }
```

Check on your own account before you rely on it: that the server accepts the token (it may call Google to check
it), that `gmail.readonly` is enough for the tools you grant, and that the Google OAuth app is set up for your
users.

Limits:

- A `Connection` that has a `serverURL` refuses any other address (`ConnectionBound`), including the proxy address
  of another image server.
- If the proxy address changes (the server is renamed or moved to another namespace), change `serverURL` too;
  users then connect again.

## Temporary folder for a server that saves files

The container of an image server has a read-only file system, so a server that saves files fails with `EROFS` (read-only
file system) on every write. Give it one folder it can write to with `temporaryFolder` (images only). It is off unless
you set it:

```yaml
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: memory }
spec:
  image: ghcr.io/stacklok/dockyard/npx/server-memory@sha256:4ad6e5960e34f9aceeb1dee88ebed235bebe1cc63f19f77f6f7544f3db80e584
  env: [{ name: MEMORY_FILE_PATH, value: /tmp/memory.jsonl }]
  temporaryFolder: { sizeMiB: 64 }
```

The example points the server at the folder with a variable in `spec.env`. Where a server writes is up to its image: if it
writes to a fixed path such as `/tmp` or `/app/logs`, set `mountPath` to that path; if it writes under its home folder, you
can instead set `spec.env` `HOME` to the folder.

- `sizeMiB` is required: the size limit in MiB, from 1 to 1024.
- `mountPath` is where the folder appears in the container (default `/tmp`). It is an absolute path of letters, digits,
  `.`, `_` and `-`, at most 256 characters. It cannot be `/`, `/var`, `/var/run` or a folder under it, or `/bin`, `/boot`,
  `/dev`, `/etc`, `/lib`, `/lib32`, `/lib64`, `/libx32`, `/proc`, `/run`, `/sbin`, `/sys` or `/usr` or a folder under one
  of these. Files that the image has at this path are hidden by the folder.

The data is temporary. **It is not a place for data to keep.**

- All people who may use the server share this folder: what one person saves, the others can read and change through the
  server.
- The files are gone when the pod is replaced (a change of the image, an eviction, a move to another node). When only the
  program crashes and starts again in the same pod, they stay.
- A server that writes more than the limit is stopped and started again by Kubernetes (the pod is evicted), with an empty
  folder. This check is not instant, so a fast writer can pass the limit for a short time.
- The limit counts for each server. There is no limit for all servers together, so plan the disk of the nodes for the sum.
  The folder is on the node's disk.

The rest of the server stays as before: the root file system is read-only, the server does not run as root and gets no
added rights. The setting becomes an `emptyDir` volume; Ambit cannot mount a host path, a volume claim, a Secret or a
ConfigMap with it. An admin sets it when they add the server (the console's Add server form) or in GitOps. A server request
cannot carry it: the request form does not offer it, and a request that names it is refused.

## Put a server on the public front door

Hosted agents on the internet reach only the servers marked with `spec.frontDoor` (experimental; needs `frontDoor.enabled`
in the Helm values). Both fields are needed, and the second is a written acknowledgment that the server's error
messages and notifications are not masked (see [The public front door](front-door.md#choose-the-servers)):

```yaml
spec:
  frontDoor:
    enabled: true
    acceptUnmaskedServerMessages: true
```

A server with a `connection` cannot be on the front door yet. A server request never carries `frontDoor`: an admin sets it on
the running server.

## The tool reader

A per-user server has no shared account, so Ambit cannot list its tools by itself. An admin lends their own
account for this.

- On the server's page (click the server's name on the Servers page), an admin clicks "Use my account to read tools" in the Tools section. Only that admin, from their own
  session, can give this consent.
- The console lists the server's tools with that account and shows names, descriptions and the server's own
  hints (`read-only`, `can delete or change data`). The hints are claims of the server, not checked by Ambit.
- Every admin can see the tool descriptions on the server's page, with "Tools read with <email>'s account" and
  the time. The consent button says so.
- There is one reader per server. A new consent replaces the old one.
- Consent ends when the reader disconnects the app, reconnects it, is offboarded, or when the server URL
  changes. Any admin can clear it with "Clear".
- The controller gets tool metadata only, never tokens, from the console on port 8083. The network policy
  admits only the controller to that port.
- With no reader chosen the controller keeps the last list and sets `ToolsRead=False`, reason
  `ReaderUnavailable`; the Servers page asks for a reader. When a reader was chosen but cannot be used, the reason is
  `ReaderCannotRead` (see below).
- A server that lists a tool name twice with different definitions gets `ToolsRead=False`, reason `DuplicateToolName`
  (also a server that is not per person): the name is hidden until the server lists it once.
- **Approval starts when an admin chooses a reader.** From that moment the tools of the server need approval, as on any
  other server, even before the first read. Until a read succeeds, every tool of the server is hidden and calls are
  refused. This holds when the chosen reader cannot be used (its connection is broken because the provider refused to
  renew it, the person was offboarded, or the server URL changed) and when the vendor's read fails. The server then has
  `ToolsRead=False` with the reason `ReaderCannotRead` (the connection or the account) or `ReadFailed` (the vendor's
  read, or a read that took more than 10 seconds), and the Servers page says what to do: connect the app again and choose that account as the reader again (a connection that is made again carries no consent), or choose another reader. **A server whose reader
  is broken therefore shows no tools to anyone until it is fixed**; this is the price of not letting a vendor keep the
  tools unchecked by failing the reader. The first successful read pins the tools. The server keeps the fact in
  `status.toolPinningRequired`, which is never cleared: it stays pinned when the reader is cleared or changed later, and a
  later read that fails, lists no tool, or gives another reason hides the tools that have no approval (it never turns
  pinning off). If the first successful read lists no tool, the tools that appear later are pinned at their first read,
  as on a shared server.
- **A server with no chosen reader has tool pinning off:** its tools are usable, but a changed or new tool is not
  detected. The condition is `ToolsPinned=False`, reason `NotPinned`, and the Servers page shows "Tool pinning off".
  Choose a reader on the Servers page to turn approval on.

Known limit: with protection on, a tool that is hidden from one user's list can still be called by name, if
the vendor shows that user a different definition than it shows the reader. Calls are checked against the
reader's approved definition. This matters only for vendors that show different definitions to different
users. The live check reports such vendors when a second test account is configured.

Maintainers: see [Preset testing](https://github.com/craftsman-apps/ambit/blob/main/docs/maintainers/preset-testing.md).

## Presets

`Revokes at vendor`: yes when Ambit can revoke a person's grant at the vendor when they leave (see
[offboarding.md](offboarding.md)). `Live-checked`: the date of the last passing live check.

| id | Vendor | Server | Revokes at vendor | Needs | Live-checked |
|---|---|---|---|---|---|
| github | GitHub | api.githubcopilot.com | yes |  | 2026-10-07 |
| linear | Linear | mcp.linear.app | yes |  | 2026-10-07 |
| asana | Asana | mcp.asana.com | yes |  | 2026-10-07 |
| monday | monday.com | mcp.monday.com | yes |  | not now (see below) |
| airtable | Airtable | mcp.airtable.com | no |  | 2026-10-07 |
| box | Box | mcp.box.com | yes |  | not yet |
| dropbox | Dropbox | mcp.dropbox.com | no |  | 2026-10-07 |
| canva | Canva | mcp.canva.com | no | Multi-factor authentication on the developer's Canva account | 2026-10-07 |
| slack | Slack | mcp.slack.com | yes |  | 2026-10-07 |
| zoom | Zoom | mcp.zoom.us | yes |  | 2026-10-07 |
| webex | Webex | mcp.webexapis.com | no | Control Hub admin enables the server | not yet |
| hubspot | HubSpot | mcp.hubspot.com | yes |  | 2026-10-07 |
| salesforce | Salesforce | api.salesforce.com | yes | Enterprise Edition or above, or a Developer Edition org | not yet |
| docusign | Docusign | mcp.docusign.com | no | Integration key (Go-Live review for production) | 2026-10-07 |
| servicenow | ServiceNow | your instance (service-now.com) | yes | MCP Server Console, Zurich Patch 9 or Australia Patch 2 or later | not yet |
| databricks | Databricks | your workspace host | no | SQL warehouse; account admin creates the app connection | not now (see below) |
| pagerduty | PagerDuty | mcp.pagerduty.com | yes | Advanced Permissions | not now (see below) |
| gmail | Gmail | gmailmcp.googleapis.com | yes | Google Cloud project in a Workspace organization (Internal consent screen), or an External consent screen with test users (see below) | 2026-10-08 |
| google-calendar | Google Calendar | calendarmcp.googleapis.com | yes | Google Cloud project in a Workspace organization (Internal consent screen), or an External consent screen with test users (see below) | 2026-10-08 |
| google-drive | Google Drive | drivemcp.googleapis.com | yes | Google Cloud project in a Workspace organization (Internal consent screen), or an External consent screen with test users (see below) | 2026-10-08 |
| google-docs | Google Docs | docsmcp.googleapis.com | yes | Google Cloud project in a Workspace organization (Internal consent screen), or an External consent screen with test users (see below) | 2026-10-08 |
| google-sheets | Google Sheets | sheetsmcp.googleapis.com | yes | Google Cloud project in a Workspace organization (Internal consent screen), or an External consent screen with test users (see below) | 2026-10-08 |

**Linear renamed its tools.** On 2026-12-25 Linear's MCP server listed new tool names, for example `ListIssues` in place
of `list_issues`. An access rule that lists tools by name (`tools:`) does not cover the new names: add them to the rule.
When tool pinning is on for the server (an admin chose a [tool reader](#the-tool-reader)), the new names wait for approval
on the server's page, and calls to them are refused until an admin approves them. This change comes from Linear and does
not depend on your Ambit version.

**Which consent screen.** In Google Auth Platform, Audience, you choose the user type of the app:

- **Internal** works only for members of the Google Workspace organization that owns the Google Cloud project. Google
  refuses everyone else with an `org_internal` error. Use it when every person who connects is in your organization.
  Google may also require your Workspace administrators to allow the app for restricted scopes (Gmail and Drive).
- **External with test users** works for people outside a Workspace organization, or when you have no organization.
  Keep the app in Testing and add every account that will connect (also your own colleagues) under Audience, Test users. The limits: up to 100 test users; the app stays in
  Testing (it is not verified by Google), so Google may show a warning that the app is not verified; and Google ends a test user's
  consent after 7 days, which also ends the refresh token. The person must then connect the server again in Ambit.
  Run on 2026-12-14: the `google-drive` preset passed the live check (`make preset-live`) with an External consent
  screen in Testing state and one test user, an account of the same Google Workspace organization as the project.
  Google showed the consent page without the unverified-app warning for that account; a test user from outside the
  organization may still see it. Google's Audience page showed an "OAuth user cap" of 100 users, counted over the
  lifetime of the app (a separate limit from the 100 test users), and Google's Data Access page lists `drive.readonly` as a
  restricted scope. The 7-day limit was not waited for. The refusal of
  an account that is not a test user was **not run**: as Google documents it, that account sees an "Access blocked" page
  (error 403 `access_denied`) and Ambit gets no token; add the account under Audience, Test users, then connect again.
  On a new project Google's console may show an error ("An error occurred while creating the OAuth configuration" or
  "An error updating your test users has occurred") although the change may have been saved (it was in the run): reload the page and check before you try again.
- **Personal** mode (one Google account, the one that created the app) has no 7-day limit, but no other account can
  sign in.

Google's text: [Manage App Audience](https://support.google.com/cloud/answer/15549945) and [Configure the Google
Workspace MCP servers](https://developers.google.com/workspace/guides/configure-mcp-servers) (it says to select
External if you cannot select Internal, and to add test users); the 7-day limit also in [Using OAuth 2.0 to Access
Google APIs](https://developers.google.com/identity/protocols/oauth2) (Refresh token expiration).

**Google's redirect addresses.** For an `http` address Google accepts only the loopback addresses (`localhost`, `127.0.0.1` and `[::1]`); every other
redirect address must use `https`. Ambit's redirect address is your console address plus `/connections/callback`. A
console on a local kind cluster (`http://console.localtest.me:8080`) therefore cannot use a Google preset: use a console
with an `https` address. The live check of 2026-12-14 used `http://127.0.0.1:8765/callback`, not the console; a run through
the console has not been done yet (issue #947).

**The Google presets need an OAuth client marked for AI agents.** Google's MCP servers refuse tokens of an OAuth client
that is not marked as one (enforced since November 2026). In the Google Cloud console, open Google Auth Platform, then
Clients, choose your client, select **Use this client for an AI-powered agent**, and save. A client made before this
option existed must be changed too. Google's console says that the change can take from 5 minutes to a few hours, and
that it may not be possible to undo it. If you cannot select it, or the client also serves other apps, create a new
client for Ambit with the option selected, and enter its Client ID and Client secret in Ambit. See Google's
[Configure the Google Workspace MCP servers](https://developers.google.com/workspace/guides/configure-mcp-servers).

**Google's MCP servers are generally available** (since 2026-11-24); no preview program is needed. The standard tier
allows 5,000 requests a day per project per product; Google plans billing for a Scaled tier from 2027-04-01 (for which products, see Google's [quota and pricing guide](https://developers.google.com/workspace/guides/quota-pricing)).

**They also need two APIs each** in the Google Cloud project of your OAuth client (APIs & Services, Library,
then Enable): the product's own API and its MCP API. The MCP APIs are Gmail MCP API (`gmailmcp.googleapis.com`),
Google Calendar MCP API (`calendarmcp.googleapis.com`), Google Drive MCP API (`drivemcp.googleapis.com`), Google Docs
MCP API (`docsmcp.googleapis.com`) and Google Sheets MCP API (`sheetsmcp.googleapis.com`). If Google shows new terms on
an API's page, accept them there. If the sign-in works but the MCP server answers `401` with `error="invalid_token"` to
every tool list and tool call, check these things first.

Databricks and PagerDuty passed the live check on 2026-10-07, but are not offered in the console since 0.3.0: their
test accounts stopped working (the Databricks trial ended; PagerDuty refuses the test account's token), so they could
not be checked again before the release. monday.com passed on 2026-10-07 and is not offered since 0.9.0 for the same
reason: the trial of its test account ended. A `Server` you already made from one of these presets is not changed. They
come back when they pass the live check again.

PayPal is not in the initial list: its MCP server accepts only clients that register themselves (dynamic client
registration), which Ambit adds in phase 2.

Salesforce is in the catalog but not in the initial list (phase 2). Its hosted MCP servers (Setup, MCP Servers,
"Salesforce Servers") exist only in Developer Edition orgs and Enterprise Edition or above; trial orgs show only
"External servers". The preset is not live-checked yet.

Box, Webex and ServiceNow are in the catalog but not in the initial list (phase 2); none is live-checked yet:

- Box: the MCP server integration is configured in the Box Admin Console, which needs a Business plan or above.
- Webex: a Control Hub admin must turn on the Messaging MCP server; free Webex accounts have no Control Hub.
- ServiceNow: needs an instance with the MCP Server Console; free developer instances were unavailable (waitlist).

## Agents and connections (experimental)

A person-mode [agent](agents.md#apps-with-a-persons-own-sign-in) gets the person's token for an app only when the person ticked that
connection for the agent. Without it the server is left out of the agent's session, as for a person who has not connected the app.
