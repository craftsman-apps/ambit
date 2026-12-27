# Changelog

This file lists the major changes of each release, what you must do when you upgrade, and the publicly known
vulnerabilities that the release fixes. The release page on GitHub also lists every merged pull request.
For upgrade steps in detail, read [docs/upgrading.md](docs/upgrading.md).

## Unreleased

Each pull request adds a file in changelog/unreleased/ (see its README); the release assembles them here.

## 0.11.0 (2026-12-27)

Ambit 0.11.0 is a minor release after 0.10.0. Upgrade from 0.10.0 with `ambit upgrade`.
**Open MCP sessions end during the upgrade, and a script that approves or denies server requests through the console API
must now send the request's `uid`.** With 0.11.0, Ambit repairs a broken connection to an MCP server that it runs from an
image over `stdio` by itself, and a person can see their own budget.
**Read the upgrade notes** ([Upgrading](docs/upgrading.md#to-0110-what-to-do-in-order-0110)).
The agents, the public front door, OAuth sign-in, the injection guard and the Sessions API are still experimental.

### What is new

**MCP servers**

- When the pod or container of a `stdio` MCP server is replaced and the server no longer answers, Ambit restarts the
  server's ToolHive proxy by itself. Calls to that one server are cut for some seconds. Some cases still need a command
  ([Server versions and restarts](docs/mcp-gateway.md#server-versions-and-restarts)).

**Budgets**

- A person who is not an admin sees their own limits, their own use and when each limit starts again on the Overview.
  Every signed-in person can read the same with `GET /api/me/budget`.

**Console and CLI**

- An approval or a denial counts only for the server request that was shown.
- `ambit upgrade` warns when a pinned console image would keep the old version running.

**Sign-in**

- The Gateway passes to Dex only the methods and parameters that Ambit's sign-in uses.

**Upstream updates**

- ToolHive 0.82.0, the ToolHive registry API v1.10.0 and ClickHouse 26.3.84.3.

### Upgrade notes

Run `ambit upgrade` (or `ambit upgrade --local`). It upgrades the dependency CRDs (the ToolHive CRDs 0.82.0), then
`ambit-crds`, then `ambit`, keeps your Helm values, and lists the sections of [Upgrading](docs/upgrading.md) that apply.
With Helm only, keep that order and use `--reset-then-reuse-values` (not `--reuse-values`).
If you use the `ambit validate` workflow, raise its image tag to `0.11.0`.
The short list of steps is [To 0.11.0: what to do, in order](docs/upgrading.md#to-0110-what-to-do-in-order-0110).

### Verify the image signature

With cosign 3 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.11.0 \
  --certificate-identity https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v0.11.0 \
  --certificate-github-workflow-repository craftsman-apps/ambit \
  --certificate-github-workflow-trigger push \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The same command with `ghcr.io/craftsman-apps/charts/ambit:0.11.0` or `ghcr.io/craftsman-apps/charts/ambit-crds:0.11.0` verifies a chart.
Every release file has a `.sigstore.json` file and a build provenance that `gh attestation verify` checks; see
[Verify a download](docs/install.md#verify-a-download).

### Known limits and open issues

- **A client or server that accepts only an MCP version newer than 2025-11-25 does not work.**
- **The gateway keeps no open event stream,** and `background` requests on `/v1/responses` are not supported.
- **With `protection.enabled`, tools that ask for more input during a call are not supported yet.**
- **If the audit database is away when a collector stops,** the records that wait in that collector are lost. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try.
- **The person page can list too little** for agents that were connected before the upgrade to 0.10.0.
- **Some `stdio` servers still need a restart of their proxy by hand** after their pod or container was replaced. See
  [Server versions and restarts](docs/mcp-gateway.md#server-versions-and-restarts).
- **ToolHive's `stdio` proxy rounds whole numbers above 2^53** in tool arguments. Send such IDs as text.
- **MCP server proxies in one namespace can read each other's pod specs.** Run MCP servers that must not see each other in
  separate namespaces. See [Pod Security and service accounts](docs/install.md#pod-security-and-service-accounts).
- **Free text that an admin writes is stored as written.** The reason of a capture window and the case reference of a view
  are not masked, and they appear in the capture records and in the audit export. Do not write personal data in them.
- **Capture has limits.** One admin can start capture alone, and the captured person is not told. Masking is pattern-based.
  A file that an admin downloads is outside the retention. Images, embeddings and the raw request to the model provider are
  not captured. See [Compliance](docs/compliance.md#limits).
- **The Sessions API and the Sessions page are experimental**, and they need the audit trail (`evidence.enabled`, on by default).
- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or
  256 KiB of stored names and fingerprints. A tool whose definition is above 32 KiB waits until the server makes it shorter.
  A per-person server with no reader chosen is not pinned: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests from an
  MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a server on
  the front door needs the written acknowledgment.
- **Delivery of audit records is best effort** (a record can be dropped). A connection refused before any HTTP request (no
  PROXY protocol header, a wrong TLS name) is not recorded.
- **MCP sessions end when an MCP server is added or removed** (agentgateway v1.8, #943). A client that follows the MCP
  specification starts a new session.
- **Tokens of your own identity provider** (`llm.jwt`, `mcp.jwt`) are still looked up by email for an address's current person
  (see Upgrading, "binds each email address to one account").
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session ends; its
  tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public gateway (#410).
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- **Google presets:** Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent". A run of a Google preset through the console has not been done (#947). See [MCP servers and apps](docs/presets.md).
- The monday.com, Databricks and PagerDuty presets are not offered in the console until they pass the live check again (#244).
- winget and Scoop are available only when the maintainers have set them up; the release skips them with a notice otherwise.
  On Windows, use `install.ps1` or npm.

### All changes

- **Your own budget:** a signed-in person can see their own budget, for example after a refusal with HTTP 429 (too many requests). The **Your budget** card on the Overview (for a person who is not an admin) and `GET /api/me/budget` show the person's own use of each person limit (dollars are estimates), the state of each group limit without an amount, and when each limit starts again. Calls of an agent that acts for the person count as the person; an agent that acts as itself counts as its service account. Where a counter could belong to another group or person, the use shows as not known. When the counter store was emptied inside a window, the limit says **Counted since**.
- **Budgets page:** a group name that contains `_` could make the total of one group show as a person on another group's card ([#1259](https://github.com/craftsman-apps/ambit/issues/1259)). The page now gives each counter to the enforced Budgets first, and shows the use as not known when two enforced limits use the same counter.
- When the pod or the container of an MCP server that runs from an image over `stdio` is replaced, Ambit now sees it, tests the server, and restarts the server's ToolHive proxy (the part in front of the server that passes calls to it) by itself if the server no longer answers. Calls to that one server are cut for some seconds, and clients open a new session. The `Server` shows the restart in the condition `ProxyRestarted`. After 3 restarts without a good read of the tools it shows `Ready=False`, reason `ProxyRestartsStopped`. When ToolHive has not made a restart after 2 minutes and the tools cannot be read, it shows `Ready=False`, reason `ProxyNotRestarted`.
- The `ambit-controller` Role has one new right: `get`, `list` and `watch` on pods in the release namespace.
- The Gateway passes to Dex only the methods and parameters that Ambit's sign-in uses. A request with another method, an unknown or undecodable parameter name or an address longer than the limit is refused by the Gateway and does not reach Dex; a normal sign-in is unchanged. `docs/upgrading.md` says how to see a refusal.
- **Approve and deny need the request's `uid`** (unique ID). The console sends the `uid` of the server request that was shown and the API requires it, so a decision is refused when the request was replaced, and an open page turns off Approve and Deny until the new request is shown. A `Server` and a GitOps pull request carry the request's `uid`, so that the result can be found when the answer of an approval is lost.
- Console: the person page, and the access rules list after you save a rule with a new server, say that agents can use a server only when their own scope (the list of what the agent may use) names it. The person page links to the person's agents.
- Console: a model base URL with a user name or password is refused when a model is added, and the page of a model that has one, also in an additional endpoint, says what to change.
- CLI: `ambit upgrade` warns before the question when `console.image.tag` differs from the new version, and ends with a warning when the Ambit Deployments still run another image or when the images could not be checked. A mirror with the right tag, an image named by digest and a tag followed by a digest give no warning.
- **ToolHive 0.82.0** (operator, proxy runner, vMCP and CRDs) and the **ToolHive registry API v1.10.0**. The proxy of every image MCP server restarts once and open MCP sessions end; the `VirtualMCPServer` and `MCPExternalAuthConfig` CRDs gain the optional field `upstreamProviders[].displayName`.
- **ClickHouse 26.3.84.3** (it was 26.3.83.10), pinned by its digest: a newer patch on the 26.3 LTS (long-term support) line with upstream fixes. The bundled ClickHouse restarts once.
- Docs: the limits and steps from the 0.10.0 security advisories now appear in the budgets, console, request-an-app, upgrading, alerts and install pages.
- Build: updated Go modules (ClickHouse client v2.53.0, OpenTelemetry OTLP protos v1.12.0, google/jsonschema-go v0.4.4) and web packages (@tanstack/react-query 5.108.9, @tanstack/react-table 9.3.3, @playwright/test 1.66.1, Vite 8.4.5).
- Build: grpc-go 1.85.1, with an upstream security fix (GHSA-c8wq-grc8-qgrw). Low for Ambit: it concerns only the content capture receiver, which is off by default and takes connections only with the gateway's client certificate.

## 0.10.0 (2026-12-24)

Ambit 0.10.0 is a minor release after 0.9.0. Upgrade from 0.9.0 with `ambit upgrade`.
**Open MCP sessions end during the upgrade, a client that accepts only an MCP version newer than 2025-11-25 stops working,
and the gateway pods need one restart after the upgrade.** 0.10.0 adds week and month dollar budgets with cost messages,
a page for each person and each app, and one MCP version for all clients. The release has security fixes in several areas;
advisories follow after the release. **Read the upgrade notes** ([Upgrading](docs/upgrading.md#to-0100-what-to-do-in-order-0100)).
The agents, the public front door, OAuth sign-in, the injection guard and the Sessions API are still experimental.

### What is new

**Security fixes**

- Security fixes in budgets, the guard, the console, the MCP gateway, app connections, erasure, sign-in, the controller and
  the bundled services. Advisories follow after the release.

**Budgets and prices**

- Dollar limits per week and per month, next to the daily ones, for a group and for each person.
- A webhook message at 80 % and 100 % of a group's limit, and a Budgets page that shows each limit with what is used.
- Cache reads count at the cached price, and a Model can have a price for writing to the cache.
- The bundled Valkey keeps the budget counts on a volume, so a restart no longer sets them to zero.

**MCP**

- The gateway speaks MCP 2025-11-25 and older with every client, and keeps no event stream open.
- An MCP server from an image can have a temporary folder.

**Console**

- A page for each person and for each app. A person who is not an admin gets a catalogue without private fields.

**Audit trail**

- Two collector pods, so that a restart of one part keeps the audit records. The Audit page shows the times in which
  records can be missing.
- In an upgrade, the old collector pod keeps running for 60 seconds after a new one is Ready, so that the records that
  wait are written first.

**Upstream updates**

- ToolHive 0.81.0, the ToolHive registry API v1.9.0, ClickHouse 26.3.83.10, Valkey 9.2.2 and, in the CLI, the Helm library v4.3.3.

### Upgrade notes

Run `ambit upgrade` (or `ambit upgrade --local`). It upgrades the dependency CRDs (the ToolHive CRDs 0.81.0), then
`ambit-crds` (new optional fields of `Budget`, `Model` and `Server`), then `ambit`, keeps your Helm values, and lists the
sections of [Upgrading](docs/upgrading.md) that apply. With Helm only, keep that order and use `--reset-then-reuse-values`
(not `--reuse-values`). Then restart the gateway pods once:
`kubectl -n ambit-system rollout restart deploy -l 'gateway.networking.k8s.io/gateway-name in (ambit,ambit-public)'`.
If you use the `ambit validate` workflow, raise its image tag to `0.10.0`.
The short list of steps is [To 0.10.0: what to do, in order](docs/upgrading.md#to-0100-what-to-do-in-order-0100).
The two audit collector pods now have a default memory limit of 512Mi each; a limit that you set is kept.

### Verify the image signature

With cosign 3 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.10.0 \
  --certificate-identity https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v0.10.0 \
  --certificate-github-workflow-repository craftsman-apps/ambit \
  --certificate-github-workflow-trigger push \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The same command with `ghcr.io/craftsman-apps/charts/ambit:0.10.0` or `ghcr.io/craftsman-apps/charts/ambit-crds:0.10.0` verifies a chart.
Every release file has a `.sigstore.json` file and a build provenance that `gh attestation verify` checks; see
[Verify a download](docs/install.md#verify-a-download).

### Known limits and open issues

- **A client or server that accepts only an MCP version newer than 2025-11-25 does not work.**
- **The gateway keeps no open event stream,** and `background` requests on `/v1/responses` are not supported.
- **With `protection.enabled`, tools that ask for more input during a call are not supported yet.**
- **If the audit database is away when a collector stops,** the records that wait in that collector are lost. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try.
- **The person page can list too little** for agents that were connected before the upgrade.
- **After the pod or the container of a `stdio` server restarts,** some servers answer again only after a restart of their
  proxy. See [Server versions and restarts](docs/mcp-gateway.md#server-versions-and-restarts).
- **MCP server proxies in one namespace can read each other's pod specs.** Run MCP servers that must not see each other in
  separate namespaces. See [Pod Security and service accounts](docs/install.md#pod-security-and-service-accounts).
- **Free text that an admin writes is stored as written.** The reason of a capture window and the case reference of a view
  are not masked, and they appear in the capture records and in the audit export. Do not write personal data in them.
- **Capture has limits.** One admin can start capture alone, and the captured person is not told. Masking is pattern-based.
  A file that an admin downloads is outside the retention. Images, embeddings and the raw request to the model provider are
  not captured. See [Compliance](docs/compliance.md#limits).
- **The Sessions API and the Sessions page are experimental**, and they need the audit trail (`evidence.enabled`, on by default).
- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or
  256 KiB of stored names and fingerprints. A tool whose definition is above 32 KiB waits until the server makes it shorter.
  A per-person server with no reader chosen is not pinned: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests from an
  MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a server on
  the front door needs the written acknowledgment.
- **Delivery of audit records is best effort** (a record can be dropped). A connection refused before any HTTP request (no
  PROXY protocol header, a wrong TLS name) is not recorded.
- **MCP sessions end when an MCP server is added or removed** (agentgateway v1.8, #943). A client that follows the MCP
  specification starts a new session.
- **Tokens of your own identity provider** (`llm.jwt`, `mcp.jwt`) are still looked up by email for an address's current person
  (see Upgrading, "binds each email address to one account").
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session ends; its
  tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public gateway (#410).
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- **Google presets:** Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent". A run of a Google preset through the console has not been done (#947). See [MCP servers and apps](docs/presets.md).
- The monday.com, Databricks and PagerDuty presets are not offered in the console until they pass the live check again (#244).
- winget and Scoop are available only when the maintainers have set them up; the release skips them with a notice otherwise.
  On Windows, use `install.ps1` or npm.

### All changes

- The service account token guard behind the sign-in admin proxy, the Dex API proxy and the console's internal API now says in its log why it refused a caller (no token, not authenticated, wrong audience, another account, no pod), with the audience it expected, the number of refusals left out since the last line, and the API server's text when it gives one; at most one line for each reason in 10 seconds. The token is never logged.
- The Audit page shows the times that Ambit saw in which audit records can be missing: a gateway, the guard, the controller, `ambit-auth` or the collector stopped without a clean end, or no collector was ready. The record is also in the evidence export (`audit-gaps.csv`), in the copy for your monitoring (new fields `ambit.gap.id`, `ambit.gap.part`, `ambit.gap.reason`, `ambit.gap.from`, `ambit.gap.to`), and in the metric `ambit_audit_gaps_total` with the new alert `AmbitAuditGap`. With the audit trail on, the console's Role gets `get`, `list` and `watch` on pods in the release namespace.
- Budgets send a webhook message at 80 % and 100 % of a group's day, week or month limit by default (`alertAtPercent` changes the thresholds; events `budget_warning` and `budget_reached`), kept in `Budget.status.alerts` so a restart sends no duplicate. Do not put a person's name in a Budget's name: the message shows it.
- The console has `patch` on `budgets/status` (only with `limits.enabled` and `notifications.enabled`) and publishes `ambit_budget_used_ratio{budget,limit}`, `ambit_budget_store_write_ok` and `ambit_budget_store_ping_ok`; new alerts `AmbitBudgetReached`, `AmbitBudgetStoreWriteFailing` and `AmbitBudgetStorePingFailing`.
- The Overview's "near its limit" item covers group and personal week and month limits too, and no longer says "today's limit".
- A `Budget` can limit estimated dollars per week (Monday to Monday, UTC) and per calendar month, for the group and for each person: `groupDollarsPerWeek`, `userDollarsPerWeek`, `groupDollarsPerMonth` and `userDollarsPerMonth`. A month limit can be up to $429,496.72 and counts in steps of $0.0001. These limits need a counter store that keeps its data.
- A Budget refusal's `Retry-After` header can be up to 31 days.
- **Budgets page:** one line for each limit with what is used, the percent and the reset time in UTC and in your own time. Week and month dollar limits can be set in the form.
- **The form counts the gateway's 16 limits** and refuses a change that would raise the number above 16, also before a pull request in GitOps mode.
- After the counter store lost its counts, the page says from when it has counted.
- Once a day the console has the bundled Valkey rewrite its file, so that an ended counter key leaves the volume.
- Normal users see a catalogue without private fields. The console now sends a person who is not an admin only the models, servers and approved tools they can read about, their own requests, keys, agents and usage, and the access rules that apply to them; pages say "Not open to you" where something is not open. Approvers still see every server request. `GET /api/changes` is for admins only. See "What each person sees" in the console docs, and `docs/upgrading.md` if you have scripts that read the console API.
- A server address that contains a user name and password is now refused when a server is added or asked for.
- The approval card shows all settings of a request.
- The bundled Valkey keeps the budget counters on a volume (`limits.valkey.persistence`, on by default, 1Gi of the default StorageClass), so a restart no longer sets them to zero. `ambit-valkey` is now a StatefulSet; the counts of the current minute and day are lost once at this upgrade. See [Upgrading](docs/upgrading.md).
- Build: updated Go modules and web packages: Kubernetes libraries v0.37.4, golang.org/x/crypto v0.62.0, golang.org/x/net v0.65.0, golang.org/x/sys v0.51.0, golang.org/x/term v0.49.0, golang.org/x/text v0.45.0, MCP Go SDK v1.9.1; @tanstack/react-query 5.108.7, @tanstack/react-router 1.171.0, @fontsource/ibm-plex-mono 5.3.2, @playwright/test 1.66.0 and Vite 8.4.4. The Go image digest and the setup-oras action commit are new, still pinned.
- **Budgets and Usage price prompt caching the same way.** A spending limit now counts cache reads at `spec.price.cachedInputPerMillionTokens` (before: the input price), and both use the new optional `spec.price.cacheWriteInputPerMillionTokens` for cache writes. A Model without these prices costs the same as before. With a cache-read price, a dollar limit lasts longer for cached work; a cache-write price above the input price uses it faster ([#1193](https://github.com/craftsman-apps/ambit/issues/1193)).
- **The message of a Budget refusal says how long to wait** (for example "Try again in about 5 hours (17342 seconds)."), so a coding tool that shows no headers shows it too. It is one text for every limit and does not name the limit ([#1200](https://github.com/craftsman-apps/ambit/issues/1200)).
- The statements that `POST /api/capture/erase` prints, and those in `docs/offboarding.md`, now also find an email address that was in a searched URL in the access records (`url.path`, `url.query`): the new statements empty those two fields, and the record's body where it holds the address, and keep the record.
- An erasure also removes the groups that were kept from the sign-ins of the erased person.
- With `protection.enabled`, the guard refuses a tool call that carries `inputResponses` or `requestState` ("Ambit cannot check this kind of tool call"), and withholds a result whose `resultType` is not `complete` (Audit reason `unchecked-kind`). The same holds for an answer to a tool call that has no `content` list, and a tool list whose `resultType` is not `complete` is withheld.
- A result of `resources/read` or `prompts/get` without its list is withheld too, and a part of a result that the guard does not check is not sent.
- The guard uses the newest tool list when it decides on a call: a tool that a list shows with a definition that is not the approved one is refused at once. For a shared server that goes back to the approved definition, the tool works again after the next read of its tools and a new tool list.
- On a server with `connection`, a call is refused when the gateway cannot tell which person calls (an API key made before keys named their person, a service account, an agent that acts as itself).
- `Server` has a new status field, `toolsReadAt`: upgrade `ambit-crds` before `ambit`.
- A shared server whose tools could not be read shows it: the Server condition `ToolsRead=False` (`ReadFailed`) and a line on its page in the console. The next tool read is planned from the oldest last read.
- **The MCP gateway speaks one MCP version with every client: 2025-11-25 and older.** A request in a newer version gets the standard answer with the list of versions (HTTP 400, JSON-RPC error `-32022`), and client libraries that can speak an older version then connect by themselves. A client that is set to only a newer version stops working. `server/discover` gets this answer in every version. Audit reason: `mcp-version`. See [MCP versions](docs/mcp-gateway.md#mcp-versions).
- **The MCP gateway keeps no event stream open.** A `GET` on the MCP address is answered with HTTP 405, and `subscriptions/listen` is refused. A client sees a changed tool list at its next request for the list. Audit reason: `event-stream`. Usage, the Overview and Sessions do not count requests refused with `mcp-version` or `event-stream`; Audit and the evidence export keep them.
- In audit-only mode, `completion/complete` was answered HTTP 503 in 0.9.0. It works again.
- Changed: a call to a tool that you may not use, or that does not exist, now says "This tool is not available to you, or it does not exist. Ask your Ambit admin for access." instead of "unknown resource". The HTTP status (400) and the JSON-RPC code (`-32602`) are the same. Issue [#1194](https://github.com/craftsman-apps/ambit/issues/1194).
- A server from an image that also speaks a newer MCP version is asked in 2025-11-25. One that was locked to the newer version is restarted once; one that accepts only the newer version shows `Ready=False`, reason `NewestVersionOnly`.
- Known limit: a `stdio` server whose pod or container restarts can stop answering requests until its proxy restarts too (`kubectl -n <namespace> rollout restart deployment/<server name>`): calls fail with `-32602` and `ToolsRead=False` shows at the next read.
- Admins have a page for each person (`/people/<person ID>`): what they can use and which access rule allows it, their keys, agents, app connections, every limit of their budgets with its use in the current minute, day, week and month, and their offboarding record. No email address is in the page address: addresses in the console lead to the page, and an admin can find a person under Settings → Offboarding. Each opening is recorded in the audit store.
- Admins have a page for each app (Settings → Apps, then a row): what is set up at the provider and in Ambit, the servers that use it and the people who connected it.
- The error text of a provider of an app is shown without values of the app.
- An offboarding record holds only the connections of that person.
- An install where nothing changes is now quiet. The controller no longer rewrites the network policy of a `stdio` server on every pass, which restarted the pass several times a second and sent hundreds of requests a second to the Kubernetes API server. Objects that somebody changes or deletes by hand are still put back at once, now also the budget limits and the router settings. After an admin chooses a tool reader, the controller sees it within a minute.
- Ambit's own senders (the guard, controller, console, `ambit-auth` and the Hydra front) try to send audit records to the collector for 60 seconds (waits 1, 2, 4, 8 seconds, then every 8 seconds) and keep up to 5,000 records and 16 MiB in memory. A clean stop tries again for up to 5 seconds, also while the collector is starting. Records a sender still cannot deliver are dropped and counted, as before.
- Audit records are kept when one part of Ambit restarts, and when Ambit is upgraded; a crash can lose the last seconds. The audit collector now runs two pods (`evidence.collector.replicas`, default 2), with a PodDisruptionBudget, a 5-second preStop wait and 60 seconds to stop, so in a rolling restart one collector is ready while the other restarts. If the audit database is away at the moment a collector stops, the records that wait in that collector are lost. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try. The ClickHouse exporter keeps trying while ClickHouse is away and the queue has room, instead of dropping a batch after 5 minutes.
- The alert `AmbitAuditCollectorDown` and the docs now say that the gateways drop records without counting them, and that Ambit's own components try again for a short time and then drop and count them.
- A new warning alert `AmbitAuditQueueWaiting` fires when a collector pod's queue for ClickHouse has not been empty for 15 minutes. `AmbitAuditSenderRefused` sums the refusals of all collector pods by namespace, so a sender whose refusals alternate between the two pods still fires.
- The audit collector's default memory limit is 512Mi for each of the two collector pods (up from 256Mi without the export), so a full 64 MiB queue of audit records can wait while ClickHouse is away. A limit you set in `evidence.collector.resources.limits.memory` is kept; with less than 512Mi a long outage of ClickHouse can lose records.
- ClickHouse now removes audit record blocks that arrive twice, and the Usage, Sessions and Savings summary tables count them once. The collector sends synchronous inserts (`async_insert=0`), and the console sets the deduplication window on `otel_logs` and the five summary tables once the collector rollout with that configuration is done and the collector pods' termination grace period has passed. Tables with Replicated or Shared engines are left alone. Before a rollback to a release with the old collector, reset `non_replicated_deduplication_window` on the six tables (docs/upgrading.md). A duplicate that the collector mixes with other records is still stored twice; an external ClickHouse profile that forces asynchronous inserts can bring double records or lose a new block on 26.3.
- The restart test suite now fails when a planned stop loses an audit record, when a killed container loses a record from more than 2 seconds before its end, when Ambit shows no audit-gap record for a kill (or one for a planned stop), and when a planned console stop loses one of the console's own records. It also stops ClickHouse for 12 minutes under load, runs a rollout of collector and ClickHouse together, and reports duplicates according to `ALLOW_DUPLICATES` (default 1).
- **An MCP server from an image can have a temporary folder (`spec.temporaryFolder` on a `Server`).** A server that saves files, such as the reference memory server, no longer has to fail with a read-only file system. You set a size limit (`sizeMiB`, at most 1024) and, if you want, the path (`mountPath`, default `/tmp`); the rest of the file system stays read-only. Off by default, and servers without it do not restart. The files are lost when the server restarts, and Kubernetes stops and starts again a server that fills the folder.
- Dex always gets the form content type from the Gateway.
- With `oauth.enabled`, Hydra's anonymous usage reports to its maker, Ory, are now off (they were on from 0.6.0). Hydra still sends one start-up message for each start of a Hydra Pod. No chart value switches the reports on again. See [Upgrading](docs/upgrading.md#to-the-release-where-usage-and-crash-reports-to-makers-are-off-0100).
- The bundled ClickHouse no longer sends crash reports and reports of logical errors to its maker (they were on from 0.1.0). No chart value switches them on again. See [Upgrading](docs/upgrading.md#to-the-release-where-usage-and-crash-reports-to-makers-are-off-0100).
- Service accounts: `POST /api/admin/service-accounts` now keeps the `displayName` that is sent with an explicit `name`. Before, the account was stored with an empty display name.
- Docs: the test directory in the models-per-team guide now sets `LDAP_DOMAIN` to `acme.test`, so its entries and the Dex connector match and the directory starts.
- Docs: for a gateway call with a valid credential, Audit names the person, the key, the agent and the tool or model, but not the network address of the caller. The address is personal data in many countries, and behind a load balancer or proxy the gateway often sees only the address of that part. The stored record still holds the address the gateway saw as `client.address`; Audit shows the address in the invalid-key and refused-sign-in searches.
- The console may write only its own part of a status: an admission policy limits its account to a Budget's alerts and a Server's approved tools, and refuses any other change of those statuses, conditions included.
- New alert `AmbitControllerFailing` (warning) when every pass of the Ambit controller ends with an error for 15 minutes: changes of access rules, budgets and models may not be applied. A pass also ends with an error when only the status of one object could not be saved.
- **A streamed answer without token counts is charged an estimate.** The estimate counts toward every spending limit. Usage and Audit show its token counts as not known, not as 0, and Usage says how many calls that is. A server or provider that sends no counts in a stream is charged the estimate on every streamed answer.
- **The gateway sends `stream_options: {"include_usage": true}` for a streamed chat completion** and no longer forwards a client's other `stream_options`, so the token counts come once, at the end.
- **Ambit answers `/v1/responses` requests directly; `background` is not supported** (the gateway sends `background: false`).
- **A price change made in the console is written to the console's log** with the admin, the Model and the old and new prices.
- A provider's `429` with a date in `Retry-After` is no longer shown as a Budget refusal.
- While the counter store is away, a model call that a Budget limit applies to is answered at once (passed and not counted with `FailOpen`, refused with `FailClosed`) instead of after 10 to 20 seconds (#1268).
- The rollback test now also measures audit records across the upgrade from the previous release under load (50 requests per second): it reports gateway, guard and console losses in rollback.json, requires 0 lost records and shows the upgrade audit as not measured for old reports.
- **ToolHive 0.81.0** (operator, proxy runner, vMCP and CRDs) and the **ToolHive registry API v1.9.0**. The proxy of every image MCP server restarts once and open MCP sessions end; the `VirtualMCPServer` CRD gains the optional field `incomingAuth.scopeAuthorization`. Ambit now switches ToolHive's update check and anonymous usage metrics off by default; if you set `toolhive-operator.operator.env` yourself, include both entries. To switch them on again, set both entries there, `TOOLHIVE_SKIP_UPDATE_CHECK: "false"` and `TOOLHIVE_USAGE_METRICS_ENABLED: "true"`.
- **Valkey 9.2.2-alpine** (it was 9.1.5-alpine), pinned by its digest. The bundled Valkey restarts once and loses the budget counts of the current minute and day; it contains the same security fixes as 9.1.5.
- **ClickHouse 26.3.83.10** (it was 26.3.80.13), pinned by its digest: a newer patch on the 26.3 LTS line with upstream fixes. The bundled ClickHouse restarts once.
- **agentgateway** stays at v1.8.1; there is no newer patch on the 1.8 line.
- The CLI is built with the Helm library v4.3.3 (was v4.3.2), an upstream security release.
- The first admin password is now stored only as a hash. `ambit install` and `ambit local up` show the password once and send only its hash to the cluster. An install from an earlier release keeps working: the console replaces the stored password with its hash at the upgrade. A lost password is replaced with the new command `ambit admin reset-password`; `ambit local password` now sets a new password and prints it, because the old one can no longer be read. Deleting the Secret `ambit-initial-admin` now removes the password from Dex, and a new password ends the open console sessions of the bootstrap admin. A value in the Secret that Dex cannot use (not a bcrypt hash, or a cost outside 10 to 16) no longer stops the console from starting, and removes the password until it is fixed.
- The Ambit Proven report no longer calls a part "behind" when it is on the newest upstream version and only waits for an upstream security fix. It shows "Waiting on upstream" instead.
- Patch releases cut from main after a minor release with a published Ambit Proven report no longer run the release proof; their notes link to that report. Signing, SBOM, provenance and scans still run on every release.
- The website has a new structure: a shorter home, one page for each feature (agent control; models, tools and budgets; audit trail; sign-in and offboarding), pages for the stack, the comparison, security and status, a glossary with notes on technical terms, and an Ambit Proven overview at `/proven` that explains each check. The Ambit Proven reports stay at `/proven/v<version>`.

## 0.9.0 (2026-12-20)

Ambit 0.9.0 is a minor release after 0.8.2 (0.8.3 was a security-only patch). Upgrade from 0.8.2 or 0.8.3 with `ambit upgrade`.
**The audit trail is on by default from this release**: an install that never set `evidence.enabled` gets it at the upgrade and
needs about 2 GiB more memory and a default StorageClass (an install that set it to `false` keeps it off). 0.9.0 publishes
**Ambit Proven**, a report of the checks that the release passed. Each email address is bound to one account at your
identity provider, and the bundled Valkey, the audit collector and Dex's management API are protected with their own
credentials. The release has **security fixes in several areas**; the published advisories are linked under Security fixes.
**Read the upgrade notes**: open MCP sessions end during the upgrade, several pods restart, and several rules are stricter than in 0.8.2.
The agents, the public front door, OAuth sign-in, the injection guard and the Sessions API are still experimental.

### What is new

**Security fixes**

- Security fixes in sign-in and identity, in content capture, in the audit trail and its collector, in the bundled services
  (Valkey, ClickHouse and Dex), and in the rules for MCP servers and for the accounts of workloads. Published advisories:
  [GHSA-2f4x-5g7g-4j5g](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-2f4x-5g7g-4j5g),
  [GHSA-2wf9-8wvv-cg55](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-2wf9-8wvv-cg55) and
  [GHSA-hv9m-25j4-5mhv](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-hv9m-25j4-5mhv). Some of these
  fixes change what you see: they are listed in the upgrade notes.

**Ambit Proven**

- 0.9.0 publishes its **Ambit Proven report**: one file, `ambit-proven-0.9.0.json`, on the release page, and one
  page, [Ambit Proven report: v0.9.0](https://ambitproject.dev/proven/v0.9.0), on the website. It joins the results of the checks of that release and says which check did
  not run and why. A check that failed stops the release.
- What it checks: the OpenSSF Scorecard of the repository; SLSA Build level 3 provenance and Sigstore signatures for every
  release file, the console image and both Helm charts (see [Verify a download](docs/install.md#verify-a-download)); scans
  with govulncheck, Trivy, Grype and Kubescape, with a reviewed VEX file that explains each finding that does not affect
  Ambit; the Pod Security restricted check; and attack tests that map to the OWASP Top 10 lists for agentic applications, MCP
  and LLM applications, and to MITRE ATLAS (see [Attack tests](docs/attack-tests.md)).
- The release run installs the previous release on a kind cluster of a GitHub-hosted runner, measures it, upgrades it to the
  release candidate on the same cluster, and measures that too: the time Ambit adds to a call, the breaking point, restarts
  under load, and the rollback to the previous release. The numbers say "measured on a GitHub-hosted runner". The report shows
  the comparison with the previous release only when the baselines of the two measurements agree.
- A public versions table shows every upstream part Ambit ships, its newest release and the security fixes since the pin. The
  written rule for how fast Ambit follows upstream security fixes is in [Compliance and audits](docs/compliance.md).
  Dependabot proposes updates for the chart pins.

**Upstream updates**

- **ToolHive 0.80.0** (operator, proxy runner, vMCP image and CRDs; it was 0.79.1). The proxy of every image MCP server
  restarts once. A request with ambiguous member names is refused (HTTP 400, JSON-RPC error `-32600`).
- **Gateway API CRDs v1.7.1** (the standard install; it was v1.7.0).
- **ClickHouse 26.3.80.13** (it was 26.3.36.6 in 0.8.2), pinned by its digest.
- **Dex v2.46.1** (the distroless build) and the rate limit service build `1a27121a`, pinned by their digests: these are the
  images of 0.8.3, so an install that runs 0.8.3 has them already. **Valkey 9.1.5-alpine** (the Alpine build, also pinned by its
  digest) is new in 0.9.0.
- The images of ToolHive and agentgateway are pinned by digest in the chart's values. The console image is built with
  Node.js 26.15.1 (it was 26.13.1).
- agentgateway stays at v1.8.1, the OpenTelemetry Collector at 0.167.0 and Go at 1.27.5.

**Identity: one address, one account**

- The first sign-in with an email address records the account at your identity provider and gives the address a **person
  ID**. Keys, agents and app connections belong to that person. A sign-in with the same address and another account of the
  same identity provider is refused and the address is **held** until an admin decides (the same person, a new person, or
  not this account). A new holder of an address does not see the former holder's agents and keys, and the token broker does
  not give them the former holder's app tokens.
- Objects made before 0.9.0 belong to the person who signs in first with the address within **30 days** of the upgrade;
  after that, legacy keys and agents with no person are retired (see the upgrade notes).
- Offboarding records, the audit trail and the erasure of a person name the person (a random person ID), not the account ID
  at the identity provider. Erasing one person of an address that had more than one is possible, and the erasure proof says
  what is kept (a one-way hash of the account IDs). The captured content is keyed by the address, so erasing either person
  erases the captured content of the address.
- Adding a person to the offboarding list, or a SCIM deactivation or deletion, ends their open console sessions and CLI
  device sign-ins within a few seconds.

**Credentials for the bundled services**

- The audit collector accepts audit records only from Ambit's own senders, and writes them with its own ClickHouse user, which
  can only insert. The bundled Valkey requires a password. Dex's management API accepts only the console's service account
  token. Nothing to do by hand with the bundled services; with your own ClickHouse, two optional values give the collector its
  own user. New alert: `AmbitAuditSenderRefused`.
- The sign-in front in the Hydra pods and the proxies in front of Hydra's admin API and Dex's API limit the size and the number
  of requests, pass on only the grants Ambit uses, and normalize the host name of a request.

**MCP**

- MCP tasks are not supported yet: the gateway removes the `task` parameter from a tool call, and refuses the task methods.
- An MCP call to a server name or a tool name that does not exist gets the same answer as a call to a tool the person may not
  use (HTTP 400, JSON-RPC error `-32602`), for a server whose tool definitions are pinned; a per-person server without pins keeps its own
  answer. Audit shows the new refusal reason `unknown-name`.

**New admission rules**

- `ambit-workload-creators` gives the ToolHive operator, the proxy of an MCP server and the agentgateway controller an allow
  list for the pods they may start in Ambit's namespaces. Four cases of your own are refused (see the upgrade notes).
- `ambit-mcpserver-proxy-accounts` allows only the volume types `emptyDir`, `configMap`, `downwardAPI`, `projected` and
  `secret` in the StatefulSet that an MCP server proxy writes. `ambit-toolhive-workload-secrets` also checks the Secret name
  of a volume for a node plugin. The chart refuses a ToolHive operator or an agentgateway controller that would run as the
  account `default`.

**Console and CLI changes**

- The Overview's **Needs you** list and **Settings → Offboarding** show held addresses with a dialog to decide. The Content
  capture page has an **Erase a person** dialog, and the Audit page shows the person of each call.
- Sessions keeps the token subject and the issuer of a call in their own columns, and Tool health and Most refused count a
  person by email, else by token subject.
- Most refused and Tool health no longer put a name that looks like a key in a link. The audit log export of a busy day no
  longer stops the console. The console no longer offers the monday.com preset (its test account stopped working; a `Server`
  made from it is not changed).
- `ambit upgrade` warns before the question when the upgrade turns the audit trail on, when the cluster has no default
  StorageClass for the ClickHouse volume, when `agentgateway.rbac.gatewayNamespaces` is empty, and when a workload made from
  a ToolHive object uses one of Ambit's own Secrets. `ambit check` lists such workloads (H11); checks R4, P13 and P14 changed.

**Content capture and the audit export**

- Capture: the receiver counts the identity strings of a call in its memory budget, a window is not "capturing" when the
  gateway's TLS policy does not name the client certificate, the capture CA moves with an overlap of 24 hours, and the receiver
  stores a call only while the controller lists its window as capturing. The metric `ambit_capture_connections_refused_total`
  counts refused connections.
- The erasure of a person no longer depends on ClickHouse timing (the console looks again every 10 minutes), and it also
  deletes the person's Sessions rows.
- The OTLP export no longer sends trace and span IDs, cuts long strings, removes numbers that cannot be written as JSON, and
  survives a missing or invalid CA Secret. New alerts `AmbitAuditExportFailing` and `AmbitAuditCollectorDown`; the alert
  `AmbitAuditLogsDropped` now reads the real counter names.
- The controller writes the collector target of the access log itself and leaves out of the policy every attribute of
  `ambit-access-log-base` that reads the content of a call or a credential.

**Chart changes**

- New defaults: `evidence.enabled: true`, and `evidence.clickhouse.resources.limits.memory: 2048Mi` (it was `1536Mi`).
- New values: `agentgateway.rbac.allowAllGatewayNamespaces` (default `false`), `evidence.clickhouse.external.collector.user`
  and `evidence.clickhouse.external.collector.passwordSecret` (both optional). The chart refuses an empty or unset
  `agentgateway.rbac.gatewayNamespaces` (before, it warned).
- New default: `agentgateway.podSecurityContext.seccompProfile.type: RuntimeDefault` for the agentgateway pods.
- Pinned by digest in the values: the ToolHive operator, proxy runner, vMCP and registry API images, and the agentgateway
  controller and proxy images. With Helm, use `--reset-then-reuse-values` so these pins move (`ambit upgrade` does).
- The CRD of `Server` has one new optional status field, `clashingTools`. The Dex pod has a new container `dex-api`, and the
  Hydra pods have a probe on `/health/alive`. The ConfigMap of the audit collector is named `ambit-otel-collector-<checksum>`.
- New alerts: `AmbitAuditExportFailing`, `AmbitAuditCollectorDown` and `AmbitAuditSenderRefused`. The Secrets
  `ambit-valkey`, `ambit-otel-collector-token` and `ambit-otel-collector-clickhouse`: the console makes them at its start, not the chart.

**Docs and website**

- The website has a new homepage with the Ambit Proven checks of each release, and a Blog with the project's posts and the
  release posts. The release page of a version keeps the changelog and links to its release post.
- Documentation: what you see while ToolHive restarts its MCP proxies after an upgrade; Helm upgrade lines use
  `--reset-then-reuse-values`, with a table of what each flag keeps; rolling back an install that was made with Helm 4;
  the attack tests page; the upstream fix rule; the guide "Models per team" uses `ambit upgrade`.

### Upgrade notes

Run `ambit upgrade` (or `ambit upgrade --local`). It upgrades the dependency CRDs (the Gateway API CRDs v1.7.1, the agentgateway
CRDs v1.8.1 and the ToolHive CRDs 0.80.0), then `ambit-crds` (one new optional field in the status of `Server`), then `ambit`,
keeps your Helm values, and lists the sections of [Upgrading](docs/upgrading.md) that apply. With Helm only, keep that order
and use `--reset-then-reuse-values` (not `--reuse-values`). If you use the `ambit validate` workflow, raise its image tag to
`0.9.0`. These behaviours change:

- **The audit trail turns on unless you set it off.** The chart's default is `evidence.enabled: true`, with ClickHouse at a
  memory limit of 2048Mi and a volume of 10Gi from the default StorageClass. An install that set `evidence.enabled: false`
  keeps it off, as long as that value reaches the upgrade (`ambit upgrade -f <file>` alone replaces all values: the file
  has to set it too). `ambit upgrade` warns before the question and shows how to keep it off. An install that has the audit
  trail on and sets no ClickHouse memory restarts the ClickHouse pod once, with the new limit.
- **Open MCP sessions end during the upgrade.** The gateway pod restarts once, and the proxy of every MCP server that runs
  from an image restarts once (ToolHive 0.80.0), about 20 seconds after Helm returns. The client starts a new session
  (HTTP 404 "session not found"), and a request that arrives while a proxy is replaced can fail once (HTTP 500). Do the
  upgrade at a time with little traffic. An open session can also end when an MCP server is created or deleted (agentgateway v1.8).
- **Several pods restart once.** ClickHouse (new image and settings), the bundled Valkey (new image and a password), Dex (new
  container), the rate limit service, the audit collector and the console. The budget counts of the current minute and day
  start again, sign-ins in progress start again, and a few audit records that arrive at that moment can be lost. A collector pod
  that waits in `CreateContainerConfigError` for a minute or two is normal.
- **Everyone who uses a key or an agent must sign in once within 30 days.** Objects made before 0.9.0 belong to the person who
  signs in first with their address in the 30-day window. After it, keys with no person are deleted, person-mode agents are
  stopped, itself-mode agents start the orphan clock and app connections are revoked (service accounts and group-owned agents
  are not touched). A sign-in with another account of the
  same identity provider is refused and the address is held until an admin decides. **Decide held addresses before a rollback.**
- **A `console.image.tag` of your own must be 0.9.0 or later.** An older console does not make the Secrets of Valkey and the
  collector, so those pods do not start, and it does not send the token that Dex's management API needs.
- **Four cases of your own are refused from the controller's next write** (`ambit-workload-creators`): an `MCPServer` with
  a `spec.serviceAccount` other than `<server>-sa`, a Deployment of a ToolHive kind that Ambit already refuses, a gateway that
  does not run as the account of its own name, and a tool of yours that starts pods as `<server>-proxy-runner`. A volume of
  another type than the five above in an MCP server proxy's StatefulSet is refused. The commands to find them are in Upgrading.
- **The chart refuses** an empty or unset `agentgateway.rbac.gatewayNamespaces` (set the list, or
  `agentgateway.rbac.allowAllGatewayNamespaces: true` on purpose), a ToolHive operator or an agentgateway controller that
  would run as the account `default`, and the other combinations named in the section "To the release where the chart refuses
  an empty gatewayNamespaces" of Upgrading.
- **MCP answers change.** A call to a name that does not exist now gets HTTP 400 with `-32602` "unknown resource", like a call
  to a tool that is not allowed; a script that checked for another answer must check for `-32602`. The `task` parameter of a
  tool call is removed and the task methods are refused. The ToolHive proxy answers HTTP 400 with `-32600` for ambiguous member names.
- **New and changed files and columns.** `calls.csv`, `calls-after.csv` and `offboarding.csv` have a new last column `person`,
  `capture-erasures.csv` has a new last column `erase_id`, and `GET /api/audit` returns `person`. `subject` is empty for calls
  that carry a person. A script that reads these files by position is not affected; one that reads the last column is.
- **Sessions and external ClickHouse.** `ambit_steps_v1` gets the columns `subject` and `issuer`, and each start of the console
  fills `subject` of person rows in place. A ClickHouse user of your own needs `ALTER UPDATE` for it, and one more right so that
  the console can make the summary views run with the rights of their owner (see Upgrading and Install). People counts in
  Tool health and Most refused can be higher than in 0.8.x.
- **Audit collector and ClickHouse user.** The console makes the token and the user `ambit_collector` at its start. With your
  own ClickHouse, nothing changes at the upgrade; a separate collector user is an optional second step (see Install).
- **`valkey-cli` in the Valkey pod needs the password** (`--askpass`, from the Secret `ambit-valkey`). With your own Valkey
  nothing changes.
- **A tool of yours that reads the collector's ConfigMap by its old name** must use `ambit-otel-collector-<checksum>`; the old
  ConfigMap is removed.
- **Only if you edited `ambit-access-log-base`:** the controller replaces the collector target and the protocol, and leaves out
  attributes that read the content of a call or a credential (the policy carries the annotation
  `ambitproject.dev/access-log-base-changes`).
- **Only with content capture on (`capture.enabled`):** upgrade the chart and the image together. A window that the controller
  lists as "Active · not capturing" stores nothing. Starting a window right after capture is turned on can answer `503`
  (`capture-starting`, `Retry-After: 5`).
- **Only with the OTLP export on:** the copy has no trace or span IDs, strings are cut to 256 bytes and a list over 8192
  characters is removed. Check a rule at your receiver that reads them.
- **Only with OAuth sign-in on (`oauth.enabled`, experimental):** the sign-in front limits headers (about 16 KiB) and requests
  in progress (128), passes on only `authorization_code` and `refresh_token` at `POST /oauth2/token`, and sends Hydra a fixed
  `Content-Type`. A sign-in in progress can fail once at the upgrade; the person signs in again.
- **Rollback.** `helm rollback` to 0.8.2 or 0.8.3 works. Roll back an install made with Helm 4 with `helm rollback
  --server-side=false`. Follow the controller steps in [Upgrading](docs/upgrading.md#rolling-back-to-an-earlier-chart) first.
  The Secrets `ambit-valkey` and `ambit-otel-collector-*` stay; delete `ambit-valkey` after the rollback.

### Verify the image signature

With cosign 3 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.9.0 \
  --certificate-identity https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v0.9.0 \
  --certificate-github-workflow-repository craftsman-apps/ambit \
  --certificate-github-workflow-trigger push \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The same command with `ghcr.io/craftsman-apps/charts/ambit:0.9.0` or `ghcr.io/craftsman-apps/charts/ambit-crds:0.9.0` verifies a chart.
Every release file has a `.sigstore.json` file and a build provenance that `gh attestation verify` checks; see
[Verify a download](docs/install.md#verify-a-download).

### Known limits and open issues

- **MCP server proxies in one namespace can read each other's pod specs.** Run MCP servers that must not see each other in
  separate namespaces. See [Pod Security and service accounts](docs/install.md#pod-security-and-service-accounts).
- **Free text that an admin writes is stored as written.** The reason of a capture window and the case reference of a view
  are not masked, and they appear in the capture records and in the audit export. Do not write personal data in them.
- **Capture has limits.** One admin can start capture alone, and the captured person is not told. Masking is pattern-based.
  A file that an admin downloads is outside the retention. Images, embeddings and the raw request to the model provider are
  not captured. See [Compliance](docs/compliance.md#limits).
- **The Sessions API and the Sessions page are experimental**, and they need the audit trail (`evidence.enabled`, on by default).
- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or
  256 KiB of stored names and fingerprints. A tool whose definition is above 32 KiB waits until the server makes it shorter.
  A per-person server with no reader chosen is not pinned: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests from an
  MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a server on
  the front door needs the written acknowledgment.
- **Delivery of audit records is best effort** (a record can be dropped). A connection refused before any HTTP request (no
  PROXY protocol header, a wrong TLS name) is not recorded.
- **MCP sessions end when an MCP server is added or removed** (agentgateway v1.8, #943). A client that follows the MCP
  specification starts a new session.
- **Upstream findings that are accepted for now.** The images of Dex (#1054, #1085) and Hydra (#1055) are built with an older Go
  standard library than the newest fix. Each has a dated entry with a reason in the Ambit Proven report and moves to the first
  upstream release that fixes it.
- **Tokens of your own identity provider** (`llm.jwt`, `mcp.jwt`) are still looked up by email for an address's current person
  (see Upgrading, "binds each email address to one account").
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session ends; its
  tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public gateway (#410).
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- **Google presets:** Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent". A run of a Google preset through the console has not been done (#947). See [MCP servers and apps](docs/presets.md).
- The monday.com, Databricks and PagerDuty presets are not offered in the console until they pass the live check again (#244).
- winget and Scoop are available only when the maintainers have set them up; the release skips them with a notice otherwise.
  On Windows, use `install.ps1` or npm.

### All changes

- The repository publishes an OpenSSF Scorecard result, with a badge in the README. See [Compliance and audits](docs/compliance.md#openssf-scorecard).
- 0.9.0 publishes an Ambit Proven report with the results of its checks: one file, `ambit-proven-0.9.0.json`, on the release, and one page, [Ambit Proven report: v0.9.0](https://ambitproject.dev/proven/v0.9.0), on the site.
- Release files, the console image and both Helm charts carry SLSA Build level 3 provenance and Sigstore signatures; docs/compliance.md shows how to check them.
- Every change and release is scanned with govulncheck, Trivy, Grype and Kubescape; findings that do not affect Ambit are explained in a reviewed VEX file.
- The documentation states how fast Ambit follows upstream security fixes (docs/compliance.md).
- A new docs page lists the attack tests that run on every release and maps them to the OWASP Top 10 lists for agentic applications, MCP and LLM applications, and MITRE ATLAS.
- 0.9.0 is measured on a kind cluster on a GitHub-hosted runner, together with the previous release on the same runner.
- Upgrading: roll back an install made with Helm 4 and upgraded with `ambit upgrade` with `helm rollback --server-side=false` (client-side); `--force-conflicts` left the fields the new chart added (the Dex sidecar container and the console token volume) in place, so the previous console and Dex did not start. `test/rollback.sh` uses the same command.
- 0.9.0 measures the breaking point, restarts under load and a rollback to the previous release; the method is in docs/performance.md.
- The release run measures the previous release and the release candidate on the same cluster, one right after the other, and the Ambit Proven report shows the comparison with the previous release only when the direct baselines of the two measurements agree (and a 99th percentile only when the load sender was on time); otherwise it says that the two measurements are not comparable in this run.
- Fixed: `ambit-capture` counts the email, agent, server, model and window strings of a call in its memory budget, as it counts the texts.
- Fixed: a capture window is not "capturing" when the policy `ambit-capture-tls` does not name the client certificate (`backend.tls.mtlsCertificateRef: ambit-capture-client`); the reason names the Secret. Before, the window said "capturing" while the receiver refused every connection.
- Fixed: when the console makes a new capture CA, the ConfigMap `ambit-capture-ca` holds the old and the new CA for 24 hours, and the certificates move to the new CA after 15 minutes. Before, the export failed for a short time at the change.
- Added: the metric `ambit_capture_connections_refused_total{reason}` counts the connections that `ambit-capture` refuses at the TLS handshake (no certificate, unknown CA, expired, other), and the log has a warning with the address of the peer and the reason (at most one for each reason every 10 seconds). A CA file that cannot be read is logged once for each state of the file. There is no alert rule for it; [Alerts](docs/alerts.md) has the meaning of each reason and an example rule to copy.
- Fixed: the Most refused and Tool health cards no longer put a server, tool or model name that looks like a key in the Add a rule link or in the link to the Sessions list, and show a placeholder instead of the name.
- Changed: adding a person to the offboarding list, or SCIM deactivation or deletion, ends their open console sessions and CLI device sign-ins within a few seconds. A role change from the identity provider still applies at the next sign-in, because Ambit's SCIM endpoint does not provision groups.
- **Sessions keeps the token subject and issuer in their own columns.** `ambit_steps_v1` has two new columns `subject` (from `LogAttributes['jwt.sub']`) and `issuer` (from `LogAttributes['ambit.token_issuer']`), filled by the view for new calls. At each start of the 0.9.0 console a deterministic person-row fill sets `subject = actor` in place on person rows with no email (`subject = '' AND email = '' AND actor_kind = 'person'`), over the whole table (the table TTL bounds it), leaving `issuer` empty there (an empty issuer means "cannot tell"); older agent rows keep an empty subject, with no `otel_logs` lookup, watermark or temporary table, so it works the same on a Replicated table. Agent calls with a subject and no email count as a person from the upgrade on; older agent calls are not counted. An external ClickHouse user therefore needs `ALTER UPDATE` for the fill (in addition to the other Ambit table rights); no temporary tables are used.
- **Tool health and Most refused count a person by email, else token subject.** **People affected** and **People** can be higher than in 0.8.x for new agent calls with a token subject and no email; the subject can be the agent's own identity when the agent signs in with its own token without an email. A key call has no token subject (the collector clears `jwt.sub` on every request that presents a key).
- **Erasing a person from capture also deletes their Sessions rows with deterministic DELETEs.** `POST /api/capture/erase` matches ASCII email and actor exactly and non-ASCII addresses with `lowerUTF8`; reads the subjects of email records in one scan and takes legacy keys only from the person's raw calls with no email, limited to the time range of legacy Sessions rows (`email = ''`, `subject = ''`, `actor_kind = 'agent'`; skipped when there are none); matches rows with no email by `(issuer, subject)` pair (a row with an empty issuer matches by subject; an empty issuer on the erased pair matches any issuer), person-actor rows by actor under the same issuer rule, and legacy rows with an empty subject by their raw call's identifier only when every raw call with that key in the whole `otel_logs` (of any person, with or without a subject) belongs to the person and the row's issuer matches. It finds the subjects in the Sessions table (when it exists) and in all retained `otel_logs`, stores salted tombstones and a fingerprint of the capture salt in `ambit_steps_state_v1` before deleting (a missing state table or a changed capture salt is an error), and runs bounded batches of at most 100 values per statement with server-side parameter arrays and no temporary or Join tables, so it works the same on a Replicated external ClickHouse; each row is counted once and a failed batch can be asked again. Every fill pass and each copied day of the creation copy deletes rows matching the tombstones; the copy hashes the day's distinct email values in Go against the erased marks and deletes matches with a parameter array (no salt in the SQL), so an erasure during the copy stays complete. The printed `otel_logs` and `ambit_calls_daily_v3` statements are issuer-aware (including the empty-issuer "cannot tell" rule) and use `lowerUTF8` too. The SELECT lookups run with `log_queries = 0`; the DELETE commands keep the email, subjects and issuers in `system.mutations` (the last 100 finished mutations of `ambit_steps_v1`, `finished_mutations_to_keep`, which on `ambit_steps_v1` can mean months) and in Keeper for a `Replicated` table, and in `system.query_log` and likely the server log until their own retention. The capture salt never reaches ClickHouse SQL: tombstone and erased-mark matches are computed in Go and deleted by value; the salt fingerprint is stored with the first tombstone and a changed salt logs an error and counts in `ambit_steps_subject_salt_changed_total`. There are no temporary tables, so an external ClickHouse user no longer needs `DROP TABLE` for the fill or the erasure.
- Changed: ClickHouse 26.3.36.6 → 26.3.80.13, pinned by its digest; the bundled ClickHouse pod restarts once at the upgrade. See [Upgrading](docs/upgrading.md).
- Changed: the Gateway API CRDs (standard install) v1.7.0 → v1.7.1. Apply the new dependency CRDs first (`ambit upgrade` does). The standard CRDs change only in a version annotation and one message text.
- Changed: the Node.js build image of the console 26.13.1 → 26.15.1, pinned by its digest.
- Changed: Dex's management API (port 5557) now accepts only the console's service account token. Dex listens on the pod's loopback address (127.0.0.1), and a new container `dex-api` in the Dex pod passes the console's calls on and refuses the others (the metric `ambit_dex_api_refused_total` counts them). Dex's service account may create TokenReviews for this check. The Dex pod starts again at the upgrade; no manual step, and sign-ins in progress may need to start again.
- Added: the audit collector accepts audit records only from Ambit's own senders and writes them with its own ClickHouse user, which can only insert. The console makes the token (Secret `ambit-otel-collector-token`) and the user (`ambit_collector`, Secret `ambit-otel-collector-clickhouse`) at its start, so an upgrade needs no manual step with the bundled ClickHouse. The new alert `AmbitAuditSenderRefused` shows a sender that the collector refused. With your own ClickHouse, the new optional values `evidence.clickhouse.external.collector.user` and `.passwordSecret` give the collector its own user. See [Upgrading](docs/upgrading.md) and [Install](docs/install.md).
- Changed: the bundled Valkey requires a password. The console makes it at its first start in Secret `ambit-valkey`; the Valkey pod, the ratelimit service, `ambit-auth` and the console use it. No Helm value changes. The Valkey pod restarts once at the upgrade: budget counts of the current minute and day start again, and sign-ins in progress must start again. With your own Valkey (`limits.valkey.external`), nothing changes. `valkey-cli` in the Valkey pod needs `REDISCLI_AUTH`. See [Upgrading](docs/upgrading.md).
- Added: `ambit check` lists workloads made from ToolHive objects that use Ambit's own Secrets, and `ambit upgrade` prints the same list as a warning before it upgrades.
- Fixed: the erasure of a person from capture no longer depends on ClickHouse timing. Every 10 minutes the console looks again at the people who were erased, deletes rows that ClickHouse stored late and writes an `erased-late` record (it is in `capture-erasures.csv` of the Audit log export).
- Fixed: a record `erased` ends only the `erase-started` of the same erasure (each erasure has an ID in the new column `erase_id` of the capture audit table). The recovery after a console restart works also when the audit rows have expired. The expiry of a window sends no second `DELETE` while an earlier one runs.
- Fixed: starting a capture window, or erasing a person, right after capture is turned on answers `503` with the code `capture-starting` and `Retry-After: 5` ("Capture is starting. Try again in a few seconds.") instead of `500 start-failed` or `409`.
- Changed: `ambit-capture` stores a call in a window only while the controller lists the window as capturing. A window that says "Active · not capturing" stores nothing, also when a call fits its scope and another window exports it. Upgrade the chart and the image together: see [Upgrading](docs/upgrading.md).
- Fixed: when a Model's name is changed to the name of a Model in a model-scope window, the controller writes the narrower capture filter before it writes the Models, also in a pass that is not a change of the access rules.
- Fixed: the check of `ambit-access-log-base` compares the name of a global function without one leading dot, as it does for identifiers.
- Changed: `capture-erasures.csv` of the Audit log export has a new last column, `erase_id`, the ID of the erasure (empty for records of an older console and for `erased-late`).
- Fixed: a number that is not finite (NaN, infinity) anywhere in an exported value (inside a list or a map, or next to an attribute name that is listed twice) no longer drops a batch of the OTLP export, and no longer makes the session-ID guard of the collector skip. The export removes the number, sends the rest of the record and counts the record in `ambit_export_nonfinite_records_total`. A name that is listed twice, with a number that is not finite in one entry (also `service.name`), loses all its attributes in the export, as for any name listed twice, and is counted there too.
- Fixed: the alert `AmbitAuditCollectorDown` also fires when the collector's Deployment is deleted (it needs kube-state-metrics, and stays silent without it). The alerts `AmbitAuditLogsDropped` and `AmbitAuditExportFailing` no longer report an old failure counter again for 10 minutes after one failed scrape.
- Changed: the ConfigMap of the audit collector is now named `ambit-otel-collector-<checksum of its content>`, so a configuration change always starts pods with the matching configuration. Helm removes the old ConfigMap; see the upgrade page if a tool of yours reads it by its name.
- Changed: the OAuth token and revoke endpoints now send Hydra the fixed `Content-Type` value `application/x-www-form-urlencoded`. The `Content-Type` header of the caller is checked and not passed on. A request with another letter case, white space or a parameter such as `charset` still works.
- Fixed: the alert `AmbitAuditLogsDropped` reads the counter names that the collector writes (`otelcol_exporter_send_failed_log_records` and `otelcol_receiver_refused_log_records`, without `_total`). Before, it matched no real series and could not fire. It now counts only the ClickHouse exporter (failed sends, and batches that its full queue did not take, also the first ones) and the receiver of the collector, so a failed OTLP export no longer raises a critical alert that says audit records were lost.
- Added: the alert `AmbitAuditExportFailing` (warning) for a failed OTLP export (sends that failed, or batches that the full export queue dropped), and the alert `AmbitAuditCollectorDown` (critical) when the collector has no available pod for 2 minutes. They are listed in the Alerts page.
- Fixed: a CA Secret of the OTLP export (`evidence.export.otlp.tls.caSecret`) that does not exist, or whose `ca.crt` is not valid PEM, no longer stops the whole collector and loses audit records. An init container `export-ca` checks the CA before the collector starts; the export then fails closed (it never uses the system CAs), the failed sends are counted, `AmbitAuditExportFailing` fires, and ClickHouse keeps every record. A changed Secret is read at the next start of the collector.
- Changed: the OTLP export no longer sends the trace ID, the span ID and the trace flags of a record (the caller of a request chooses them), and it cuts a string value to 256 bytes and removes a list over 8192 characters. A number that is not finite (NaN, infinity) under an exported name is removed instead of making the export drop its whole batch, and the records that held one are counted in `ambit_export_nonfinite_records_total` (port 8889 of the collector).
- Fixed: the collector hashes the session IDs also when an attribute name is listed twice in a record: every entry of the session names is removed, so a raw ID in the second entry cannot stay.
- Fixed: the export removes the dictionary index of attribute names (`key_strindex`) from the copy, and `groupbyattrs/export` runs after `batch/export`.
- Changed: the controller writes the collector target and the Gateway of the access log itself, and leaves out of the access-log policy every attribute of `ambit-access-log-base` that reads the content of a call (the prompt or answer of a model, the arguments or result of a tool, a request or response body) or a credential (authentication headers, the headers sent to a backend). The expressions are read as CEL; one that is not valid CEL, or a base entry that is not an attribute, is left out. A policy that was written from a base that was changed carries the annotation `ambitproject.dev/access-log-base-changes`, and the controller log names the key and says whether it was replaced or refused. If you edited `ambit-access-log-base` yourself, read [Upgrading](docs/upgrading.md). The chart's own base is not changed by this.
- Fixed: after a restart of the controller while a change of the rules waits for agentgateway, an access-log policy that was deleted is written again at once, without the audit fields and the refusal reasons; the steps of the change write them.
- Fixed: when the controller starts and the access-log policy is missing, it is written with the mode and the rules version that are published (an audit-only install stays `audit`), not with `enforce`.
- Fixed: in audit-only mode, a `Server` that changed to a `url` or was refused loses its `MCPServer` and its network policy even when the pass cannot read the access-log base, and one removal that fails does not stop the others.
- Changed: the chart refuses an empty or unset `agentgateway.rbac.gatewayNamespaces` when the agentgateway RBAC is on (before, it only warned): the agentgateway controller could write in every namespace. The message names the value and the way out. A new value, `agentgateway.rbac.allowAllGatewayNamespaces` (default `false`), allows every namespace on purpose. `helm upgrade --reuse-values` from a release before 0.8.0 needs the list (`docs/upgrading.md`); `ambit upgrade` warns before the question when your values set the list to empty.
- Changed: the checks of `agentgateway.rbac.create` (the release namespace in `gatewayNamespaces`, the notes) read it as the subchart does: the text `"false"` is not off. The notes warning for an empty list is shown only when the subchart makes its service account.
- Fixed: the network policies of Dex and Hydra select the agentgateway controller by the name label of the subchart, so they work with `agentgateway.nameOverride` (before, the controller could not read Dex's keys or Hydra's key list, and gateway tokens failed after a key change).
- Fixed: a Hydra process that hangs is restarted: the container `hydra` has a startup probe and a liveness probe on `/health/alive` through port 4444.
- Changed: check P13 (Pod Security level) also checks the grants namespace, and check P14 follows the new rule and value.
- Changed: the drift test of Ambit's own Secrets renders every feature flag and finds values that name a Secret without the word "secret" in the key. The helper `ambit.ownSecrets` also lists Secrets that you give to the agentgateway controller or the ToolHive operator through extra volumes (`agentgateway.controller.extraVolumes`, `toolhive-operator.operator.volumes`: Secret, projected and node-plugin volumes), so an MCP server cannot take values from them. The role guard test of the chart covers more rights (mutating admission policies, `*/exec`, `persistentvolumes` and `rolebindings` create, `nodes` patch, impersonating `uids` and `userextras`).
- Changed: the admission policy `ambit-mcpserver-proxy-accounts` also refuses a StatefulSet of an MCP server proxy that has a volume of a type that hands a Secret to a node plugin or a storage driver (`csi`, `flexVolume`, `cephfs`, `rbd`, `iscsi`, `azureFile`, `cinder`, `scaleIO`, `storageos`), also when the `MCPServer` does not exist yet. Ambit's MCP servers use none of these types.
- **Each controller in Ambit's namespaces may start pods only under the accounts it is meant to use.** A new admission policy, `ambit-workload-creators`, gives the ToolHive operator, the proxy of an MCP server (`<server>-proxy-runner`) and the agentgateway controller an allow list, on top of `ambit-component-accounts`. Nothing that Ambit makes is refused. Four cases of your own are refused from the controller's next write: an `MCPServer` with a `spec.serviceAccount` other than `<server>-sa`, a Deployment of a ToolHive kind that Ambit already refuses, a gateway that does not run as the account of its own name (or whose name ends in `-proxy-runner` or `-sa`), and a tool of yours that starts pods as `<server>-proxy-runner`. See [Upgrading](docs/upgrading.md#to-the-release-with-an-allow-list-per-creator-of-workloads-090).
- **The StatefulSet that the proxy of an MCP server writes may have only `emptyDir`, `configMap`, `downwardAPI`, `projected` and `secret` volumes.** `ambit-mcpserver-proxy-accounts` now holds a list of allowed volume types instead of a list of refused ones, and `ambit-toolhive-workload-secrets` also checks the Secret name of a volume for a node plugin (`csi`, `flexVolume`, `cephfs`, `rbd`, `iscsi`, `azureFile`, `cinder`, `scaleIO`, `storageos`) against the Secrets that Ambit uses itself. Ambit's MCP servers use no volume.
- **The chart refuses a ToolHive operator that would run as the account `default`** (with `mcp.enabled`: `toolhive-operator.operator.serviceAccount.create` false or null with an empty `serviceAccount.name`, the name `default`, or `toolhive-operator.fullnameOverride` set to `default` where the subchart makes the account), because other pods of the release share that account. The message names the fix.
- **The chart refuses an agentgateway controller that would run as the account `default`** (`agentgateway.serviceAccount.create` true with the name `default`, or with an empty name and `agentgateway.fullnameOverride` `default`), because other pods of the release share that account. The message names the fix.
- Changed: the sign-in front in the Hydra pods (the container `hydra-public`) limits the size of the request headers (about 16 KiB) and the number of requests in progress (128; more get `503` with `Retry-After`), passes on only the grants `authorization_code` and `refresh_token` at `POST /oauth2/token`, and checks `GET /oauth2/auth` as `ambit-auth` does. Each refusal is one log line. The container needs the new environment variable `AMBIT_AUTH_RESOURCE`, which the chart sets.
- Changed: the proxies in front of Hydra's admin API and Dex's API share one TokenReview for many calls with the same new token, limit the reviews of new tokens for each caller address (a caller over the limit gets `429`, or the gRPC code `ResourceExhausted`), and the admin proxy limits its connections (256) and the time to send an answer (30 seconds).
- Changed: the buckets of the public Gateway's source limit and the refusal reasons read the normalized host name of the request (lower case, without port, trailing dot or user information) instead of the `Host` header as the caller wrote it. Two spellings of one host are in one bucket.
- **An email address is bound to one account at your identity provider.** The first sign-in with an address (in the console, with `ambit key create`, or at the OAuth sign-in host) records the account and gives the address a person ID; keys, agents and grants belong to that person ID, and the OAuth access token carries it as `ambit_person`. A sign-in with the same address and another account of the same identity provider is refused and the address is held: the Gateways, the sign-in host and the console refuse it (reasons `address-reused` and `address-held`) until an admin decides with `POST /api/people/{email}/resolve` (`same-person`, `new-person` or `same-person-all-of-source`; a sign-in within the last 5 minutes is needed, and `new-person` first offboards the former person). `GET /api/people/held` lists the held addresses. See [Offboarding](docs/offboarding.md#an-address-that-arrives-with-another-account) and [OAuth](docs/oauth.md#one-address-one-account).
- Agents and app connections belong to a person: a new holder of an email address does not see or manage the former holder's agents, does not use their keys and is not given their app tokens by the token broker. Person-mode and itself-mode agents owned by a person record `ownerPerson`; app connection grants record `person`. Moving an agent to a person needs that person to have signed in since the upgrade.
- A new sign-in with another account of the same identity provider is refused and the address is held. The login page shows the refusal sentence; the Overview's **Needs you** list and the **Held addresses** section of **Settings → Offboarding** show held addresses, with a dialog to decide "The same person", "A new person", "Not this account", or the same-person decision for every held address of one identity provider. A notification with a neutral text is sent once for each newly held address. The decision needs a sign-in of the last 5 minutes.
- Objects made before 0.9.0 belong to the person who signs in first with their address inside a fixed 30-day migration window (ConfigMap `ambit-person-migration`). Inside the window, the first bind marks the address's keys, agents and app connections with the person ID; the History event `person-bound` gives the completed counts. A replacement person, or a sign-in after the window, adopts nothing. After the window, legacy objects of addresses with no eligible first bind by the deadline are retired: keys deleted, person-mode agents stopped, itself-mode agents put on the orphan clock, app connections revoked and deleted; one History event `legacy-retired` is written per address. Service accounts and group-owned agents are not touched.
- The token broker receives `x-ambit-person` (removed from client requests on the routes that reach the token broker) and gives an app token only for the grant's current eligible person, refusing a held address; a legacy grant counts only for the address's eligible first-bound person inside the migration window. Tokens of your own identity provider (`external`, `llm.jwt` or `mcp.jwt`) are still looked up by email for the address's current person, or a legacy grant only where the person-checked path accepts it (an eligible first bind, or an unbound address inside the window), unless the address is held (a documented limit until a later release); a former person's grant is not given to the new holder. A missing header gives no token.
- **Offboarding records and new SCIM users.** Offboarding records have `person`, the random person ID of the address at the offboarding (the console's Offboarding page shows it), and `offboarding.csv` has `person` as its new last column. A new SCIM user (`POST /scim/v2/Users`) for an address that was offboarded unblocks the address and marks the owner record `released`; the next sign-in binds a new person ID and adopts nothing of the former person. Reactivating the same SCIM user keeps the person.
- **Erasing one person of an address that had more than one.** `POST /api/capture/erase` takes `person` (the current person ID or one from `previous`) and requires it when the address had more than one person; the Content capture page has an **Erase a person** dialog with the choice "the current person (since …)" / "the former person (until …)". Sessions rows and the printed `otel_logs` and `ambit_calls_daily_v3` statements are limited to the chosen person's period and records; the captured content is keyed by the email address, so erasing either person erases the captured content of the address and marks it as never captured again. After erasing the current person, identities keep only `subjectHash` (`subject` is cleared) and the erasure proof says that a one-way hash of the account IDs is kept.
- **Audit names the person.** The gateway writes the random person ID in the access-log attribute `ambit.person` (a key's person, or `ambit_person` of an Ambit token; empty for other tokens), and the evidence export sends it. `GET /api/audit` returns `person` in each call, takes the `person` filter and offers the current/former person choice when the email filter matches an address that belonged to more than one person; the Audit page shows the person per call and **Person** in the call detail, and `calls.csv` has `person` as its new last column. `subject` is empty for calls that carry a person; use `person` (a call without a person keeps its token subject), and the `subject` column of `calls.csv` keeps its place with the same rule. The Audit export manifest records the number of subjects used for an email filter as `subject_count`, not the subjects. For a call that carries a person, no raw identity provider account ID is shown on the Audit page or in the exports. A call without a person keeps its token subject, as before.
- Changed: MCP tasks are not supported yet. The gateway removes the `task` parameter from a tool call and runs the call normally; the task methods (`tasks/get`, `tasks/result`, `tasks/cancel`, `tasks/list`, `tasks/update`) are refused in every access mode. See [the upgrade note](docs/upgrading.md#to-the-release-where-mcp-tasks-are-not-supported-yet-090).
- Changed: one answer for MCP names that cannot be used. An MCP call to a server name that does not exist (`tools/call`, `prompts/get`, `resources/read`, `resources/subscribe` and `resources/unsubscribe` where that protocol version has them, `tasks/get`, `tasks/update`, `tasks/cancel`, `completion/complete`, `skills/get`, `resources/directory/read` and `subscriptions/listen`), and a `tools/call` to a tool name that does not exist on a server whose tool definitions are pinned (the guard is on and at least one tool definition was approved or listed), get the same answer as a call to a tool the person may not use: HTTP 400 with the JSON-RPC error `-32602` "unknown resource" and the request id. When a tool's pin check fails (a changed tool, an unapproved tool, a once-approved tool that is no longer listed, or a server with no approved tool definitions read) and no AccessRule grants the tool to the caller, the guard defers it to the access check, which gives the same answer; a caller with a rule for the tool or the whole server keeps the guard's refusal text. A per-person server without pins, or a server with no tool definitions read for a caller whose rule grants it, keeps the gateway's or server's own answer for an unknown tool; with the guard off, the gateway's access check decides. A client or script that checked for other answers to these calls should check for `-32602` instead. Audit shows unknown names as refused with the new reason `unknown-name`, and deferred pin failures as `no-rule`. See [the upgrade note](docs/upgrading.md#to-the-release-with-one-answer-for-mcp-names-that-cannot-be-used-090).
- Documented: changing the servers of the gateway ends open MCP sessions (HTTP 404 `session not found`); a client following the MCP specification starts a new session (`docs/mcp-gateway.md`, `docs/upgrading.md`).
- Documented: what you see while ToolHive restarts its MCP proxies after an upgrade (about 20 s after Helm returns, 6 to 12 s long; open sessions end, and a call at that moment can fail with HTTP 500 or 404), and that in three measured upgrades all audit records arrived within 6 s and none was lost (docs/upgrading.md). The upgrade test now waits for that restart.
- The audit log export of a busy day no longer stops the console.
- The console no longer offers the monday.com preset in its app list, because its test account stopped working and the preset could not pass the live check before this release. A `Server` you already made from it is not changed. It comes back when it passes the live check again.
- The preset release gate ignores test files (`*_test.go`) under the watched paths, so a change to tests alone does not require a new live run.
- Changed: The audit trail is on by default: the chart's default is now `evidence.enabled: true`, with ClickHouse at a memory limit of 2048Mi (it was 1536Mi) and a volume of 10Gi. A new install has the Audit, Usage and Savings pages and the evidence exports at once; it needs about 2 GiB more memory and a default StorageClass. An install that set `evidence.enabled: false` keeps it off. An install that never set it gets the audit trail at the upgrade: `ambit upgrade` says so before it asks, and shows how to keep it off (`evidence: {enabled: false}` in a values file with `--reuse-values -f`). See [the upgrade note](docs/upgrading.md#to-the-release-with-the-audit-trail-on-by-default-090).
- Changed: `ambit upgrade` warns before the question when the upgrade turns the audit trail on, and when the cluster has no default StorageClass for the ClickHouse volume. Check R4 (a default StorageClass) also runs when the values do not set `evidence.enabled`, because it is on then.
- Changed: an install that already runs the audit trail and does not set the ClickHouse memory restarts the ClickHouse pod once at the upgrade, with the new limit of 2048Mi. In the measurement of the Sessions queries, the larger limit gives more room before ClickHouse stops a query for memory (`docs/performance.md`).
- The website has a new homepage with the Ambit Proven checks of each release.
- The website has a Blog with the project's posts and the release posts.
- Maintainers: the release proof run (`release-proof.yml`) now runs the preset gate (`go run ./cmd/presetcheck gate`) on the release candidate before any cluster starts, so a release that the gate would refuse fails before the tag, not after it. A measure-only run skips it. The release workflow keeps its own gate. The release checklist says to confirm this step before any tag, release candidates included.
- Docs: the Helm lines in Upgrading now use `--reset-then-reuse-values` where `--reuse-values` would keep the old release's default values (for example the ToolHive image tags). A new table says what each flag keeps.
- Docs: the guide "Models per team" says which kubectl context its commands use and what a by-hand or non-local install runs for the upgrade step.
- Docs: the guide "Models per team" upgrades with `ambit upgrade --local --reuse-values -f sso-values.yaml` (it ran `helm upgrade` with an old fixed chart version and `--reuse-values`).
- Changed: the bundled images move to their newest builds, each pinned by its digest: Dex v2.45.1 → v2.46.1 (the distroless build, which has no shell), the rate limit service to the build `1a27121a` and Valkey 9.1.5 → 9.1.5-alpine. These builds contain upstream security fixes. Each of the three pods that runs restarts once at the upgrade; no value changes. See [Upgrading](docs/upgrading.md).
- The website has shorter titles and descriptions on four docs pages, a /favicon.ico file, and llms.txt lists the FAQ, comparison, use-case, capture and notification pages.
- The website has clearer titles on the releases list and the notifications page.
- The message of the admission policy `ambit-toolhive-secret-refs` for the ToolHive kinds that Ambit does not use is shorter: "Ambit does not use <kind>: it may not be created in Ambit's namespaces, and its spec may not change".
- Changed: update ToolHive to 0.80.0 (operator, proxy runner and CRDs). The proxy of every image MCP server restarts once, which ends its open MCP sessions. The proxy now refuses a request with ambiguous member names (HTTP 400, JSON-RPC error `-32600`).

## 0.8.3 (2026-12-16)

Security update. Dex moves to v2.46.1 and the rate limit service to a newer build; both contain upstream security fixes. If you use SAML company sign-in, upgrade soon. No other change; upgrade with `ambit upgrade`.

## 0.8.2 (2026-12-15)

Ambit 0.8.2 is a patch release. **0.8.1 was tagged but never published: the release workflow stopped at the preset gate.** Upgrade from 0.8.0 to 0.8.2. It updates agentgateway to v1.8.1 (with the Gateway API CRDs v1.7.0), ToolHive to 0.79.1, the
OpenTelemetry Collector to 0.167.0 and Valkey to 9.1.5, and it is built with Go 1.27.5. It has **security fixes in sign-in, content capture and the
rules for MCP servers**; the published advisories are linked under Security fixes. It adds admission policies, closes ports that
were open to every pod, and fixes problems in content capture, the Sessions page, the chart and the CLI.
**Read the upgrade notes**: an open MCP session ends during the upgrade, and several rules are stricter than in 0.8.0.
The agents, the public front door, OAuth sign-in, the injection guard and the Sessions API are still experimental.

### What is new

**Security fixes**

- Security fixes in sign-in (Dex and the experimental OAuth sign-in), in content capture, and in the rules that limit MCP
  servers and the namespaces of Ambit. Published advisories:
  [GHSA-8fhp-v8p4-x7gr](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-8fhp-v8p4-x7gr),
  [GHSA-p978-pfc5-vvv2](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-p978-pfc5-vvv2),
  [GHSA-gjh7-vwc6-fh2q](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-gjh7-vwc6-fh2q),
  [GHSA-46c8-45qm-6q57](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-46c8-45qm-6q57),
  [GHSA-w773-vx2j-c5gr](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-w773-vx2j-c5gr) and
  [GHSA-r4pq-3g2r-gp85](https://github.com/craftsman-apps/ambit/security/advisories/GHSA-r4pq-3g2r-gp85). Some of these
  fixes change what you see: they are listed in the upgrade notes.

**Upstream updates**

- **agentgateway v1.8.1** and the **Gateway API CRDs v1.7.0** (the standard install). The Helm value
  `agentgateway.agentgatewayModels.enabled` is removed. The AWS role of a Bedrock provider needs
  `bedrock:InvokeModel` and `bedrock:InvokeModelWithResponseStream`.
- **ToolHive 0.79.1** (operator and CRDs; it was 0.51.4).
- **OpenTelemetry Collector 0.167.0** and **Valkey 9.1.5**.
- **Go 1.27.5** (was 1.27.4) and `golang.org/x/net` v0.64.0 for the images and the CLI.

**New admission policies and network policies**

- `ambit-toolhive-secret-refs` refuses, for every requester in Ambit's namespaces, the fields of an `MCPServer` that name a
  Secret or another ToolHive object, and the creation of nine ToolHive kinds that Ambit does not use.
  `ambit-toolhive-workload-secrets` refuses a workload that the ToolHive operator or an MCP server proxy writes with one of
  Ambit's own Secrets.
- `ambit-access-log-fence` stops every service account of the release namespace from writing the access-log base
  ConfigMap. `ambit-capture-state-writer` lets only the controller write the capture state ConfigMap, and
  `ambit-capture-keys-writer` covers the new capture client certificate.
- The admission policy `ambit-sa-token-secrets` also covers the namespaces of the ToolHive operator, and
  `ambit-mcpserver-proxy-accounts` and `ambit-mcpserver-secrets` are stricter. A `Server` whose environment takes a value
  from a Secret that Ambit uses itself is not started (`SecretRefused`).
- New network policy `ambit-agentgateway-controller`: port 9978 of the agentgateway controller accepts only gateway
  pods, `ambit-controller` and the console.

**Content capture and Sessions**

- The gateway presents a client certificate to `ambit-capture`, which refuses a connection without one. The receiver keeps
  its memory inside `capture.memoryLimitMiB`, stores nothing when its keys are older than 20 seconds, and finds more
  hidden values when it masks. The controller writes the gateway's capture settings only when the receiver's TLS policy
  is attached. A row counts 32 bytes (was 128) against `capture.maxBytesPerWindow`.
- An erasure that stopped half way is finished at the next start. Views and downloads of captured text are limited to
  two at a time and have a deadline. A window that is Active but cannot be applied says "Active · not capturing" with
  the reason.
- Sessions: **Show all sessions** keeps the chosen period, **Add a rule** and **Request this app** fill in the form from
  the row, Tool health and Most refused count people by one rule, and the list by provider, server or tool no longer
  fails (502) with very long names. The CSV export of that list runs one at a time.

**Chart and CLI fixes**

- New value `connections.podSecurityLevel`. `ambit init`, `ambit install` and `ambit upgrade` with `-n <namespace>` set the
  two namespace lists of the chart. The chart refuses `toolhive-operator.operator.rbac.scope` other than `namespace`, and
  warns (new check P14) when `agentgateway.rbac.gatewayNamespaces` is empty. `ambit upgrade` shows the servers that check
  H10 names before it asks.
- Helm refuses an OTLP export endpoint that the collector cannot use. A missing header Secret of the OTLP export no longer
  stops the collector.
- The access-log policies take over only the keys that the chart's base ConfigMap is meant to carry.
- `ambit-controller` writes the network policy of each image `Server` in every mode, and a refused write marks only its
  `Server`.
- OAuth sign-in (experimental): one lost DNS answer no longer fails a sign-in, and two sign-ins of the same platform in
  one browser both finish.

**Docs**

- A page on rotating Ambit's own Secrets, the Google External consent screen (checked live on 2026-12-14), corrected
  version labels, and the performance notes for Sessions and capture.

### Upgrade notes

Run `ambit upgrade` (or `ambit upgrade --local`). It upgrades the dependency CRDs, then `ambit-crds`, then `ambit`, keeps
your Helm values, and lists the sections of [Upgrading](docs/upgrading.md) that apply. With Helm only, keep that order
(the Gateway API CRDs v1.7.0 and the agentgateway CRDs first, then `ambit-crds`, then `ambit`). If you use the
`ambit validate` workflow, raise its image tag to `0.8.2`. These behaviours change:

- **Open MCP sessions end during the upgrade.** The gateway pod restarts once and the proxy pod of every MCP server that
  runs from an image restarts once. The client starts a new session (HTTP 404 "session not found"); a request that
  arrives while a proxy is replaced can fail once (HTTP 500). Do the upgrade at a time with little traffic.
- **With agentgateway v1.8, an open MCP session can also end when an MCP server is created or deleted.** The next request of
  a session that started before gets HTTP 404 `session not found`, and the client has to start a new session, as the MCP
  specification says. A client that does not do this must be reconnected.
- **ToolHive 0.79.1.** The operator now makes the StatefulSet and the Services of an MCP server. If an object with one of
  these names has another owner, the `MCPServer` shows the phase `Failed` with the reason `ResourceNotOwned`: delete the
  object that is in the way. The proxy account of a server can no longer create objects or read pod logs and ConfigMaps.
  Check after the upgrade that no `MCPServer` is `Failed`. `helm rollback` to 0.8.0 works; apply the 0.8.0 ToolHive CRDs again first.
- **Two new admission policies for ToolHive objects.** In Ambit's namespaces, `ambit-toolhive-secret-refs` refuses an
  `MCPServer` that sets `spec.sessionStorage.passwordRef`, `spec.sessionStorage.tls.caCertSecretRef`,
  `spec.resourceOverrides.proxyDeployment.imagePullSecrets`, `spec.oidcConfigRef`, `spec.externalAuthConfigRef`,
  `spec.authServerRef`, `spec.webhookConfigRef` or `spec.telemetryConfigRef`, and the creation of `EmbeddingServer`,
  `MCPExternalAuthConfig`, `MCPOIDCConfig`, `MCPRegistry`, `MCPRemoteProxy`, `MCPServerEntry`, `MCPTelemetryConfig`,
  `MCPWebhookConfig` and `VirtualMCPServer`. `ambit-toolhive-workload-secrets` refuses a workload or service account that the
  ToolHive operator or the proxy of an MCP server writes when it uses a Secret that Ambit uses itself. Ambit uses none
  of these fields or kinds. An object of your own that already has them keeps running, but its spec cannot change until you
  remove the field. Give an MCP server a Secret key through `spec.secrets`.
- **A `Server` that takes an environment value from a Secret that Ambit uses itself stops** (`Ready` says `SecretRefused`;
  its pods and network policy are removed). Find them before the upgrade with the command in
  [Upgrading](docs/upgrading.md#to-the-release-with-network-policies-in-every-mode-082).
- **Service accounts of the release namespace can no longer write the ConfigMap `ambit-access-log-base`**; change it with
  `helm upgrade`. A key in it that the chart does not carry is ignored.
- **Port 9978 of the agentgateway controller accepts only gateway pods** (label `gateway.networking.k8s.io/gateway-name`),
  `ambit-controller` and the console. A pod of your own that connects to it is blocked. With an empty
  `agentgateway.rbac.gatewayNamespaces`, set the list to the namespaces that run your gateways.
- **The token Secret rule and Pod Security.** `ambit-sa-token-secrets` also covers `toolhive-operator.operator.rbac.allowedNamespaces`. The chart
  refuses `toolhive-operator.operator.rbac.scope: cluster` when `mcp.enabled` is true: set `scope: namespace`. With Argo CD, set the new
  value `connections.podSecurityLevel` to your Pod Security level. After `helm upgrade --reuse-values` the new defaults are
  not applied: set `agentgateway.rbac.gatewayNamespaces` yourself, and
  `agentgateway.controller.extraEnv.AGW_BACKEND_REF_GRANT_MODE=route-and-policy`.
- **agentgateway v1.8.1.** A policy that refers to a Service in another namespace needs a `ReferenceGrant` there (Ambit needs one only for
  a prompt-guard webhook in another namespace). `agentgateway.agentgatewayModels.enabled` is removed. Host names are matched
  without regard to letter case. A Bedrock role needs the two `bedrock:Invoke...` actions. Apply the Gateway API CRDs v1.7.0 and do not downgrade them.
- **Dex answers only the paths Ambit uses** (the sign-in, the pages, the discovery document, the signing keys and
  `POST /dex/token`); every other path under `/dex/` answers 404. Dex accepts only the authorization code, refresh and (with local
  accounts) password grants, and its web port is open to fewer pods.
- **Only with OAuth sign-in on (`oauth.enabled`, experimental):** Hydra's admin API listens inside its pods only; a tool of your own
  that called `ambit-hydra-admin:4445` gets `401`. A new container checks token and revoke requests. For about a minute a sign-in that is in progress can fail once; the
  person signs in again. Check that every `ambit-hydra` pod was replaced.
- **Only with content capture on (`capture.enabled`):** the gateway presents a client certificate to `ambit-capture`. Windows that are
  active during the upgrade lose the calls of that short time. A window that was close to its `capture.maxBytesPerWindow` limit runs
  longer, because a row counts 32 bytes now.
- **Only with the OTLP export on:** Helm refuses an endpoint that is not `host:port` (`grpc`) or an `http://` or `https://` address (`http`),
  and the copy has more fields emptied (the severity text, the event name, the scope and schema fields and the counts of dropped
  attributes). Check a rule at your receiver that reads one of them.
- **The audit collector and the bundled Valkey restart.** A few audit records that arrive at that moment can be lost, and the budget
  counts of the current minute and day and OAuth sign-ins in progress start again.
- **PostgreSQL for Hydra (only with OAuth sign-in on).** Keep the PostgreSQL that Hydra uses on the newest minor version of its line (17.12, 16.16 or 15.20 as of 2026-12-14); these minor versions fix security problems.
- **Server requests and image servers.** Approving a request that names a server name ending in `-proxy` or `-headless`, or a Secret that Ambit uses, is refused. A `Server` that gets a `url`,
  or is refused, loses its `MCPServer`. `ambit upgrade` shows the servers that check H10 names.

### Verify the image signature

With cosign 3 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.8.2 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The release page also lists the SBOM of every CLI archive and of each image platform. The commands to check them are in
[Verify a download](docs/install.md#verify-a-download).

### Known limits and open issues

- **MCP server proxies in one namespace can read each other's pod specs.** The admission policies limit what the proxy
  account of an MCP server may write. Since ToolHive 0.79 the account can no longer read pod logs and ConfigMaps, but it still reads the
  pods of its namespace, including the arguments and environment variables of the servers. Run MCP servers that must not see each other in
  separate namespaces. See [Pod Security and service accounts](docs/install.md#pod-security-and-service-accounts).
- **Free text that an admin writes is stored as written.** The reason of a capture window and the case reference of a view
  are not masked, and they appear in the capture records and in the audit export. Do not write personal data in them.
- **Capture has limits.** One admin can start capture alone, and the captured person is not told. Masking is
  pattern-based: names, code and business text can stay readable. A file that an admin downloads is outside the retention.
  Images, embeddings and the raw request to the model provider are not captured, and a call that ends more than five
  minutes after its window ended is not captured. See [Compliance](docs/compliance.md#limits).
- **A CA Secret of the OTLP export that does not exist, or is not valid PEM, stops the whole collector**, and audit records are lost until it is fixed (#883).
- **The Sessions API and the Sessions page are experimental**, and they need `evidence.enabled`. The Tool health table on
  the MCP server pages is not in this release.
- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or 256 KiB of stored names
  and fingerprints (fewer for long names). A tool whose definition is above 32 KiB waits until the server makes it shorter.
  A decimal number with 16 or more digits in a tool's schema can be read as two neighbouring numbers, so that tool stays hidden.
- **A per-person server with no reader chosen is not pinned**: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests
  from an MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a
  server on the front door needs the written acknowledgment.
- **Audit is off by default, and delivery of records is best effort** (a record can be dropped). A connection refused
  before any HTTP request (no PROXY protocol header, a wrong TLS name) is not recorded.
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- OAuth: the person is identified by the email address, so an identity provider that gives an old address to a new
  person gives that person the old person's grants (#405). Hydra's clean-up leaves two tables that grow by a few MB a day at 1,000 sign-ins a day (#435). To
  roll back Hydra, restore the database backup (#437).
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session
  ends; its tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public
  gateway (#410).
- **Google presets: Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent"** (Google Auth Platform, Clients). Mark your client, and enable both the product's API and its MCP
  API in the same Google Cloud project. A Google preset needs a console that Google accepts as a redirect address (https, or localhost); a console on a local kind cluster cannot use one, and a run through the console has not been done yet (#947). See [MCP servers and apps](docs/presets.md).
- winget and Scoop are not available until the maintainers set them up; the release then skips them with a notice. On
  Windows, use `install.ps1` or npm.
- The Databricks and PagerDuty presets were not verified again and are not offered in the console (#244).

### All changes

- OAuth sign-in (experimental): `ambit-auth` asks the console's name once more when a DNS answer does not come within the 3-second connect time, so one lost DNS answer no longer fails a sign-in with "Consent is not available now". It also keeps its connections to the console open and uses them again, instead of a new connection (and a new DNS lookup) for every call; before, each call left a connection open until the pod restarted.
- Changed: the access-log policies take over only the keys that the chart's `ambit-access-log-base` ConfigMap is meant to carry (the targets, the attributes to add and remove, and `otlp.protocol` and `otlp.backendRef`). Other keys are ignored, and the controller log names them once per change. A new admission policy, `ambit-access-log-fence`, stops every service account of the Ambit namespace from writing that ConfigMap; Helm, people and accounts of other namespaces are not affected.
- Capture: stricter checks before the gateway sends content. The controller writes the tracing block only when the TLS policy of the receiver is attached for every Gateway that gets it, keeps the 30-second wait across a restart or a failed pass, and only the controller may write the ConfigMap `ambit-capture-state` (a new admission policy, `ambit-capture-state-writer`). A capture window that is not in the gateway's filter is logged once, not on every pass.
- Sessions: **Show all sessions**, after a row of Tool health or Most refused was opened, goes back to the period that was chosen before (for example Last 7 days), not to Last 24 hours. The address keeps the period next to the days of the row.
- Most refused: **Add a rule** for a model row opens the form with no Model chosen when two or more Models use the same provider model and the row names none of them (before, the first one was chosen).
- Most refused: **Request this app** opens the request form with the server name of the row. The page address `/servers/new` takes a new field `name`; a name that the form does not accept is not used, and the form says why.
- Tool health and Most refused count people by one rule: the email, else the token subject of a call that has no agent and no key. Before, **People affected** of Tool health also counted the token subject of an agent's or a key's call that had no email, so the two cards could show different numbers for the same calls. The card text and the docs say so.
- Sessions: the list by provider, server or tool no longer fails with an error (502) when a page has up to 200 sessions with very long names and very long actors; the actors in the query text now have a size limit, as the other parts of the query already had.
- Sessions: the CSV export of the list by provider, server or tool runs one at a time in the console; a second export waits for the first. Three exports at the same moment made other pages slower. The Performance page now says how much memory the Sessions lists and exports need and when to raise the memory of ClickHouse (the default stays 1,536 MiB).
- OAuth sign-in (experimental): Hydra's admin API now listens inside its pods only. A new container, `hydra-admin`, serves port 4445 and passes a call on only with the service account token of `ambit-auth` or the console. A tool of your own that called `ambit-hydra-admin:4445` directly gets `401`; see [Upgrading](docs/upgrading.md).
- OAuth sign-in (experimental): two sign-ins of the same platform in one browser now both finish. Before, the second one made the first fail with `request_forbidden`.
- Text: version labels corrected in the CRD descriptions and the agents tooltip; the capture guide says who can see capture and that a role change applies at the next sign-in.
- Changed: update agentgateway to v1.8.1 and the Gateway API CRDs to v1.7.0. Apply the new CRDs first (`ambit upgrade` does). `agentgateway.agentgatewayModels.enabled` is removed. The model API is always on in agentgateway v1.8; a value that is still set is ignored. The AWS role of a Bedrock provider needs `bedrock:InvokeModel` and `bedrock:InvokeModelWithResponseStream`. The raw session of agentgateway's new `agentgateway.session` log attribute is not stored and not logged. The chart now requires a ReferenceGrant for cross-namespace backend references of policies (as for routes); Ambit needs one only for a prompt-guard webhook in another namespace, and a policy of your own that refers across namespaces needs one as well. agentgateway v1.8 matches host names without regard to letter case; the chart's rate-limit buckets and refusal reasons now compare the host in lower case. An open MCP session now ends (HTTP 404 "session not found"; the client starts a new session) when a Server is created or deleted.
- Changed: update the OpenTelemetry Collector to 0.167.0 and Valkey to 9.1.5. The audit table `otel_logs` keeps its columns; a new install creates it with a higher compression level (ZSTD(3) instead of ZSTD(1)), and a table that exists is not changed.
- Sign-in: Dex routes only the paths Ambit uses on the console host (the sign-in, the pages, the discovery document, the signing keys and `POST /dex/token`); every other path under `/dex/` answers 404, the `Range` header is removed, Dex accepts only the grants Ambit uses, and Dex's web port is open to the private Gateway, the agentgateway controller, the console and Dex itself. See [What of Dex is reachable](docs/install.md#what-of-dex-is-reachable) and [Upgrading](docs/upgrading.md).
- OAuth sign-in (experimental): a new container, `hydra-public`, in each Hydra pod checks `POST /oauth2/token` and `POST /oauth2/revoke` before Hydra and refuses client and grant assertions, other form types, bodies of more than 32 KiB and a revoked JWT with a key in its header; each refusal is recorded (area `oauth-token`, without the token). `ambit-auth` refuses `id_token_hint` on `/oauth2/auth`, and the Gateway removes the `baggage` header on the sign-in host. Hydra's own ports are on the pod's loopback address.
- Capture: the gateway now presents a client certificate to `ambit-capture`, and `ambit-capture` refuses a connection without a certificate from the console's capture CA. The console makes and renews the new Secret `ambit-capture-client`; no new Helm value and nothing to do. During an upgrade a window may show "not capturing" for a short time, and calls in those seconds are not stored. See [Upgrading](docs/upgrading.md).
- Capture: `ambit-capture` keeps its memory inside `capture.memoryLimitMiB`. The two budgets (texts that wait to be masked, rows that wait to be written) are now 20 percent of the limit each, a text counts with the size of the tree that masking builds, a busy receiver refuses an export before it reads it (the new metric `ambit_capture_exports_refused_total`), and the largest export and the number of exports read at the same time follow the limit. A new reason `too large` is counted in `ambit_capture_spans_dropped_total`.
- Capture: `ambit-capture` stores nothing when its last successful read of the public keys and erasure markers is older than 20 seconds (the reason `keys not fresh` is counted), so the wait after an erasure is a guarantee.
- Capture: masking finds a value after an escaped line break (`\n`, `\t`, `\r`) in a text that was written out twice, and in a document nested deeper than three levels inside a string. A text that needs more than 32 rounds of this is not stored.
- Capture: the end-to-end test checks that a 150,000-character prompt in Chinese and Japanese is answered and stored cut.
- Capture: an erasure that the console did not finish (it stopped after writing `erase-started`) is finished at the next start, by the hash of the person (the console notes each erasure it starts and finishes only those): the person is marked, their rows are deleted and the `erased` record is written once, in the name of `ambit-console`, with a note in the new column `detail` of `capture-erasures.csv` that only the capture rows were done. The capture page shows an erasure that is not finished (`GET /api/capture` has a new read-only field `unfinished` on each person of `erased`).
- Capture: the end of a window whose day is too large for `DROP PARTITION` (`max_partition_size_to_drop`) deletes the rows instead of stopping.
- Capture: the Audit log export reads the proof records from `ambit_capture_audit_v1`; the copy in `otel_logs` is documented as a copy that can be missing after a crash.
- Capture: the erase route answers 409 with a plain reason when capture was never turned on, and shows the text of an erasure error; the printed statements use the name of your ClickHouse database; people who were erased are not counted as lost calls; the expiry waits longer after each failure, like the window sweep. The docs say what `rows_before` of a proof counts.
- Capture: a row counts 32 bytes (was 128) against `capture.maxBytesPerWindow`, which is close to its disk use. Windows stop later; see the upgrade notes.
- Capture: a download compares each line of the file with the first pass before it sends the line, and both passes measure the retention at one time (not the clock of the database in each pass). When the window changed in between, the connection ends before the file is whole; the file never has another SHA-256 than its record.
- Capture: the console builds at most 2 views or downloads at the same time (1 when `capture.maxItemBytes` is `2Mi` or more). A request that finds every place taken is answered `503` with `Retry-After` and writes no record. Each answer of content has one deadline (5 minutes for a view, 30 for a download), and the console has a memory limit for its Go heap (`GOMEMLIMIT`, 102MiB). The figure for the largest step in the performance notes is corrected.
- Capture: when the identity provider sends no `auth_time` (Dex), the fresh sign-in is counted from the start of the step-up, not from its callback.
- Capture: each wrong password of the local admin's password step is a refusal record (area `console-sign-in`, reason `wrong-password`); a try inside the lock-out is recorded with the reason `password-step-limit`.
- Capture: `capture.maxItemBytes` reaches the console (`AMBIT_CAPTURE_MAX_ITEM_BYTES`): `GET /api/capture` answers the real `maxItemKB`, and the start form says the real size at which an item is cut.
- Capture: a model window is refused when the Model sends a name with a wildcard (it matches no call), or when another Model that is not in the window sends the same name (the window would record the calls of both). The reason names the Models. A window that is already active and would now record other models is not applied: it shows as not capturing, with the reason.
- Capture: the window page shows an Active window that the controller cannot apply (too many windows, a filter that is too long, an unknown model) as "Active · not capturing", with the reason, in the list and on the window page, and the status line counts only the windows that capture.
- Changed: with the OTLP export of the audit records on (`evidence.export.otlp`), Helm now refuses an endpoint that the collector cannot use: with `grpc`, one that is not `host:port` with a port number (for example `siem.example.com`); with `http`, one that is not an `http://` or `https://` address (for example `siem.example.com:4318`). Before, the install worked and the collector did not start, so the audit path to ClickHouse stopped too. IPv6 is written as `[::1]:4317`, without a zone ID.
- Changed: a header Secret of the OTLP export that does not exist no longer keeps the collector from starting. The export fails and is counted in `otelcol_exporter_send_failed_log_records`, and ClickHouse still gets every record. A CA Secret (`evidence.export.otlp.tls.caSecret`) that is missing or not valid PEM still stops the collector at start, and audit records are lost until it is fixed (#883). [Send records to your monitoring](docs/audit.md#send-records-to-your-monitoring) says this and lists the checks.
- Changed: the OTLP export now empties the other fields of a record that can hold text: the severity text, the event name, the name, version and schema URL of the scope, the schema URL of the resource and the counts of dropped attributes. The time, the severity number, the trace and span IDs and the flags stay. The documented list now names them.
- Changed: under a name of the export's field list, the OTLP export now keeps only a string, a number or a boolean (and, for `jwt.groups` and `ambit.promptGuard`, a list of strings). Any other value under such a name is removed. The Ambit senders do not produce such values.
- Text: `ambit.app.refused_reason` is a fixed sentence that says why the console refused an attempt, not a code; it can name a person or a role.
- MCP servers: `ambit-controller` writes the network policy of each image `Server` (`ambit-mcp-server-<name>`) before the steps that wait for the gateway, so audit-only mode and a change of access rules that is not yet active no longer hold it back. A refused write of one policy marks only its `Server` as `ApplyFailed` (the condition names the policy), and access rules still become active. A `Server` that gets a `url`, or is refused, loses its `MCPServer` and its policy.
- MCP servers: the admission policy `ambit-mcpserver-proxy-accounts` requires the label `toolhive: "true"` on the pod template of an MCP server's StatefulSet, so the network policies of the MCP servers cover every pod of a server.
- Approval of a server request checks the server name rule again: a request made before the upgrade, or with kubectl, for an image server with `streamable-http` or `sse` and a name that ends in `-proxy` or `-headless` is refused, with the field `serverName` and the way to ask again under another name.
- MCP servers: a `Server` may not take an environment value from a Secret that Ambit uses itself (the Secrets that Ambit makes, and every Secret that the values name). Approving a request that does is refused (field `env`), and a `Server` that does is not started: its `Ready` condition says `SecretRefused`, and its pods and network policy are removed. A `Server` that names such a Secret stops on upgrade; see [Upgrading](docs/upgrading.md) for the command that finds them and the fix.
- Docs: [Rotate Ambit's own Secrets](docs/install.md#rotate-ambits-own-secrets) gives the steps, in order, to change the four keys of `ambit-console-keys` (`session-key`, `client-secret`, `grant-key`, `scim-token`) and says what people see afterwards. An acceptance step (`test/steprotate.sh`) runs the documented commands. The page also has one line for each other Secret that Ambit uses.
- Token Secret rule: the admission policy `ambit-sa-token-secrets` also covers the namespaces in `toolhive-operator.operator.rbac.allowedNamespaces`. The chart refuses `toolhive-operator.operator.rbac.scope` other than `namespace` when `mcp.enabled` is true, and warns (the notes of `helm install` and `helm upgrade`, and the new check P14 of `ambit check`) when `agentgateway.rbac.gatewayNamespaces` is empty or not set, for example after `helm upgrade --reuse-values` from a release before 0.8.0. See [Upgrading](docs/upgrading.md#to-the-release-with-a-wider-token-secret-rule-and-a-pod-security-value-082).
- `ambit init`, `ambit install` and `ambit upgrade` with `-n <namespace>` (not `ambit-system`) set `agentgateway.rbac.gatewayNamespaces` and `toolhive-operator.operator.rbac.allowedNamespaces` to that namespace when your values do not set them, and print a line that says so. A list that your values set stays as it is.
- New value `connections.podSecurityLevel` (default `baseline`): the Pod Security level of the grants namespace where the chart cannot read the level that the namespace has, for example under Argo CD, which renders without access to the cluster. Set it to your level so that a sync does not replace it. See [Pod Security and service accounts](docs/install.md#pod-security-and-service-accounts).
- `ambit upgrade` shows, before it asks, the `Server`s that check H10 names (a name that ends in `-proxy` or `-headless`), with the link to the upgrade note.
- The role guard test of the chart also sees the rights `impersonate`, `bind`, `escalate`, `nodes/proxy`, `certificatesigningrequests/approval` and `serviceaccounts` create, and pins the rules of the ToolHive operator's role. CI runs `test/sa-token-secrets.sh` and `test/notify-secret.sh` on a kind cluster.
- Changed: port 9978 (xDS) of the agentgateway controller accepts only gateway pods (label `gateway.networking.k8s.io/gateway-name`, in the release namespace and in `agentgateway.rbac.gatewayNamespaces`), `ambit-controller` and the console (new network policy `ambit-agentgateway-controller`); ports 9092 and 9093 stay open. A pod that connected to 9978 without the label is blocked.
- Changed: the admission policy `ambit-mcpserver-secrets` refuses a projected service account token with an `audience` in the StatefulSet of an MCP server's proxy account.
- Changed: the contracts check C8 (`test/contracts.sh`) asserts that a denied tool is answered `unknown resource` on a server the person may use and on one the person may not use. Issue #949 aims at one answer for an unknown server name, an unknown tool and a denied tool.
- Build: the images and the CLI are built with Go 1.27.5 and `golang.org/x/net` v0.64.0 (were Go 1.27.4 and v0.63.0).
- Changed: update ToolHive to 0.79.1. Apply the new CRDs first (`ambit upgrade` does). The ToolHive operator now makes the StatefulSet and the Services of an MCP server, and refuses to change one that another object owns (the `MCPServer` shows the phase `Failed`, reason `ResourceNotOwned`). The proxy account of an MCP server has a narrower Role: it can no longer read pod logs and ConfigMaps. The proxy pod of every image server restarts once, which ends its open MCP sessions.
- Added: the admission policy `ambit-toolhive-workload-secrets` refuses a workload (Deployment, StatefulSet, Job, Pod and the like) or a service account that the ToolHive operator or the proxy of an MCP server writes in Ambit's namespaces when it uses a Secret that Ambit uses itself (an environment variable, `envFrom`, a Secret volume, a projected Secret source or an image pull Secret). Other Secrets and `spec.secrets` of an `MCPServer` are not affected.
- Added: the admission policy `ambit-toolhive-secret-refs` refuses, in Ambit's namespaces, the fields of an `MCPServer` that name a Secret or refer to another ToolHive object (`spec.sessionStorage.passwordRef`, `spec.sessionStorage.tls.caCertSecretRef`, `spec.resourceOverrides.proxyDeployment.imagePullSecrets`, `spec.oidcConfigRef`, `spec.externalAuthConfigRef`, `spec.authServerRef`, `spec.webhookConfigRef`, `spec.telemetryConfigRef`) and the creation of the ToolHive kinds that Ambit does not use (`EmbeddingServer`, `MCPExternalAuthConfig`, `MCPOIDCConfig`, `MCPRegistry`, `MCPRemoteProxy`, `MCPServerEntry`, `MCPTelemetryConfig`, `MCPWebhookConfig`, `VirtualMCPServer`). Ambit does not set these fields or use these kinds. Objects made before the upgrade keep running and may change metadata only; an `MCPServer` takes Secret keys only through `spec.secrets`.
- Fixed: the admission policy `ambit-mcpserver-pod-settings` no longer fails on an `MCPServer` without a `spec`.

## 0.8.0 (2026-12-12)

Ambit 0.8.0 adds the **Sessions** page with a replay of each session, **opt-in content capture**, a **notifications**
webhook and an **OTLP copy of the audit records**. It also keeps session IDs out of the gateway pod log, limits what MCP
server proxies can do in Ambit's namespaces, and makes a changed `evidence.retention` reach all the audit and summary tables.
**One promise changes. Before, Ambit stored no content. Now Ambit stores no content unless an admin turns on capture.**
Capture is off by default. **Read the upgrade notes**: several behaviours change, and the first start of the new console
can delete stored rows that are older than your retention. The agents, the public front door, OAuth sign-in, the
injection guard and the Sessions API are still experimental.

### What is new

**Sessions and Replay**

- **Evidence → Sessions** (admins) lists what each person, agent, key, model provider, MCP server or tool did in a period
  (24 hours, 7 days or 30 days), one card for each session. A session is the calls of one actor through one entry point (the gateway or the public front
  door, the optional public MCP gateway) that belong together: they carry the client's own session ID, or each is at most
  30 minutes after the one before. Filters: the outcome
  (refused or failed) and a search.
- A card opens the **replay**: the steps of the session as a timeline, with the time, the model or tool, the outcome and
  the reason when a call was refused, the time taken, the tokens, and what the guard did (masking, withheld result,
  injection finding, compression). A step with captured content has a **Show content** button for admins. The address of a session can be pasted into a ticket and never holds a key.
- Two cards for admins above the list: **Tool health** (tools with failed or slow calls) and **Most refused** (tools and
  models that were refused most, with the reason, and a button to add a rule or request the app). They count whole UTC
  days. The Tool health table on each MCP server page is not in 0.8.0; it comes in a 0.8.x patch.
- New experimental endpoints `GET /api/sessions`, `GET /api/sessions/{group}/{value}/{start}`,
  `GET /api/sessions/tool-health` and `GET /api/sessions/most-refused`, with CSV output. The console keeps one row for each
  call in the new ClickHouse table `ambit_steps_v1` (email and key ID included, with the retention of the raw records)
  and copies the last 30 days into it once, in the background, after the upgrade.
- Each audit record has session labels (`ambit.session.client`, `ambit.session.mcp`, `ambit.session.program`) and the
  request size. Session IDs are stored only as a hash of 16 hex characters. The pages show metadata only.

**Content capture (off by default)**

- An admin starts a **capture window** for one scope (people, groups, agents, MCP servers or models), a time and a
  retention, with a reason. While it is active, the text of the calls in scope (new prompt messages, answers, tool arguments and
  results; each text is cut at 256 KiB) is kept: it is **masked** by the guard, **encrypted with a key for that window**, and **deleted** when the retention
  ends (default 7 days, at most 30 days unless you set another limit in Helm). When the last row has expired, the key is
  destroyed and the proof is written to the audit records.
- Starting a window, erasing a person and the first view of captured text need a **fresh sign-in** (the last 5 minutes).
  Only **admins** can view or download captured text. Every start, stop, view and download is recorded in Audit, and the
  record is written before the text is shown. After the first view, an admin reads for 15 minutes under a case reference,
  and can read or download at most 200 steps an hour.
- **Erasure per person**: an admin erases one person from capture and from the Sessions table, and capture stores nothing of
  that person again.
- **Evidence export files** for capture: the Audit log ZIP has `capture-windows.csv`, `capture-views.csv`,
  `capture-downloads.csv` and `capture-erasures.csv` (only when capture was ever used; never content, and a captured person
  is a hash, never an email). The Access review ZIP has `admin-capture-activity.csv`. `calls.csv` has two new last
  columns, `session` and `capture_window`. A new `injection.csv` lists the findings of the injection guard.
- See [Capture the content of calls](docs/guides/content-capture.md), [Compliance](docs/compliance.md#content-capture-opt-in)
  for the risk that this design accepts (one admin can start capture alone, and the person is not told), and
  [Offboarding](docs/offboarding.md#erasing-a-person-from-capture).

**Notifications and OTLP export (both off by default)**

- **Notifications webhook:** a short message in one team channel when a request or a changed MCP tool waits for an admin,
  and, with capture on, when a window starts or stops or captured text is read or downloaded. The message is one generic
  JSON object with a plain `text` line, so Slack and Mattermost incoming webhooks accept it. The address is set in Helm
  and in a Secret only, and an admission policy keeps the console from writing that Secret. See
  [Notifications](docs/notifications.md).
- **OTLP export:** `evidence.export.otlp` sends a copy of the audit records to your SIEM or any OTLP receiver. Only the
  fields on the list in [Audit](docs/audit.md#send-records-to-your-monitoring) are sent, never a prompt, an answer, a tool
  argument or a tool result. A slow or dead receiver never blocks or drops the records for ClickHouse.

**Session IDs no longer in the gateway pod log**

- The gateway used to write the MCP session ID in plain text to its pod log and, with audit on, to the audit record. It
  now writes only the first 16 hex characters of its SHA-256 hash. Older records and log lines keep the plain value, and so
  do the records that are written during the upgrade, before the new policy is active: see the upgrade notes.

**MCP server proxy accounts and network rules**

- Two admission policies limit the account that ToolHive makes for the proxy of an MCP server in Ambit's namespaces: it can
  manage only its own server's StatefulSet and Services (`ambit-mcpserver-proxy-accounts`, `ambit-mcpserver-secrets`).
- Each MCP server that runs from an image (a `Server` with `image`) now accepts connections only from its own proxy pod.
  The controller makes one network policy for each such `Server`.
- Four more admission policies set which service accounts workloads in Ambit's namespaces can run as, the release
  namespace and the grants namespace get the Pod Security level `baseline`, service accounts can no longer make
  service-account token Secrets there, and the agentgateway controller writes only in the release namespace.
  `ambit check` has new checks for this (P13, H10).

**Release pipeline and supply chain**

- The release workflow checks the image by the digest that it pushed, not by its tag, so a re-run checks the same image. The
  npm packages are published with npm trusted publishing only, with no stored token. The preset version check also runs in
  the merge queue.
- Every release still has an SBOM for each CLI archive and each image platform, and the build attestations and the cosign
  signature.

**Console and CLI follow-ups**

- A changed `evidence.retention` now reaches all the audit and summary tables, also for rows that are stored already (see the
  upgrade notes).
- `ambit check` has a new check, H9, that warns when the ClickHouse volume will fill before the retention ends. The docs
  have a table of the disk size for 10,000, 100,000 and 1,000,000 calls a day.
- The console quick look has "Narrower", "Wider" and "Reset" buttons and a more reliable keyboard focus; in the menu, a
  section that needs attention and a section with something waiting have different marks, not only different colors. The
  Sessions replay uses the same loading, error and "not allowed" states as the other detail pages. The console test buttons
  try once more when the first connection to the gateway cannot be made.
- The five Google presets and [Presets](docs/presets.md) say when the Internal consent screen is required and when an
  External one with test users works.
- The documentation has a new FAQ page, a page "What is an MCP gateway?", three comparison pages (LiteLLM, agentgateway,
  ToolHive) and four use-case pages. The FAQ, the README and the documentation say "experimental in 0.8.x".

### Upgrade notes

Run `ambit upgrade` (or `ambit upgrade --local`). It upgrades `ambit-crds` first and then `ambit`, keeps your Helm values,
and lists the sections of [Upgrading](docs/upgrading.md) that apply. With Helm only, keep that order. If you use the
`ambit validate` workflow, raise its image tag to `0.8.0`. These behaviours change:

- **Upgrade `ambit-crds` first.** 0.8.0 adds the resource `CaptureWindow`. It does nothing while `capture.enabled` is
  false. The dependency CRDs come first of all (`ambit upgrade` does all three in the right order).
- **Content capture is off until an admin turns it on.** After the upgrade nothing stores content and the gateway sends
  nothing extra. To use it, set `capture.enabled: true` (it needs `evidence.enabled: true`); then an admin starts a window.
  Two admission policies are installed also while capture is off: only the console can write a capture window and the
  Secrets with the keys of a window.
- **MCP servers that run from an image, speak `streamable-http` or `sse`, and have a name that ends in `-proxy` or
  `-headless` do not start again.** Create the server again under another name and delete the old one. `ambit check` (H10)
  names them. After you create the new server, update the access rules that name the old one. See
  [Upgrading](docs/upgrading.md#servers-with-a-name-that-ends-in--proxy-or--headless).
- **One network policy for each MCP server that runs from an image.** Until the new controller has written the policies, the proxy of a
  `streamable-http` or `sse` server cannot open a new connection to its server pod. An `MCPServer` of your own in the
  release namespace needs a network policy of your own. Network policies act only with a network plugin that enforces them.
- **The collector memory limit is 512 MiB when the OTLP export is on** (256 MiB without it). A limit that you set in
  `evidence.collector.resources.limits.memory` is kept. The audit collector also restarts during the upgrade, so a record
  that arrives at that moment can be lost.
- **Older session IDs stay in your data until you remove them. Nothing is automatic.** Records and gateway logs from 0.7.1
  and older hold MCP session IDs in plain text. You run the steps in
  [After the upgrade: older session IDs](docs/upgrading.md#after-the-upgrade-older-session-ids): a new session key for each
  Gateway (every MCP client starts a new session once; do it at a quiet time) and, with `evidence.enabled`, a ClickHouse
  statement that replaces the plain values. Copies of old gateway log lines in your own log platform stay until its
  retention ends.
- **`evidence.retention` now reaches all the audit and summary tables. The first start of the new console can delete rows that
  are older than your retention, and this cannot be undone.** If you set the TTL of `otel_logs` by hand, set `evidence.retention` to the value
  you want before you upgrade. Export what you need first (Settings → Evidence export).
- **`ambit check` has the new check H9 for the ClickHouse disk.** It runs one read-only `SELECT` in the ClickHouse pod and so
  needs `create` on `pods/exec`; a warning never changes the exit code.
- **Pod Security and service accounts.** `ambit upgrade` sets the label `pod-security.kubernetes.io/enforce=baseline` on the
  release namespace unless it already has one (with Helm only, label the namespace yourself). Workloads of your own in Ambit's namespaces that need a privileged
  container, a host path or a host port are refused when they are created. Service accounts cannot make token Secrets
  there. The agentgateway controller writes only in the release namespace: Gateways of your own in other namespaces stop
  working until you add their namespaces to `agentgateway.rbac.gatewayNamespaces`. If you upgrade with `--reuse-values` or
  Ambit is not in `ambit-system`, set that list yourself (see [Upgrading](docs/upgrading.md#to-the-release-with-a-tighter-namespace-policy-080)).
- **Only if you use audit-only mode** (rules are recorded as "would be refused" and not enforced): the new audit fields use 4
  of the 64 attributes of the access-log policy. If your rules needed nearly all the room, every AccessRule shows
  `Ready=False` with the reason `AuditTooLarge` after the upgrade, and Ambit enforces the rules: it blocks the calls that
  they refuse. To check, look at the Ready condition of your AccessRules after the upgrade. To fix it, use fewer models in
  the rules, or switch to enforcing on purpose. See [Turn Ambit on without blocking anyone](docs/guides/audit-only.md).
- **The Audit log export has new columns and files** (see above). A script that reads `calls.csv` by column position keeps
  working; a script that checks the number of columns does not.

### Verify the image signature

With cosign 3 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.8.0 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The release page also lists the SBOM of every CLI archive and of each image platform. The commands to check them are in
[Verify a download](docs/install.md#verify-a-download).

### Known limits and open issues

- **MCP server proxies in one namespace can read each other's pod logs.** The admission policies limit what the proxy
  account of an MCP server may write, not what it may read. Run MCP servers that must not see each other in separate
  namespaces. See [Pod Security and service accounts](docs/install.md#pod-security-and-service-accounts).
- **Free text that an admin writes is stored as written.** The reason of a capture window and the case reference of a view
  are not masked, and they appear in the capture records and in the audit export. Do not write personal data in them.
- **Capture has limits.** One admin can start capture alone, and the captured person is not told. Masking is
  pattern-based: names, code and business text can stay readable. A file that an admin downloads is outside the retention.
  Images, embeddings and the raw request to the model provider are not captured, and a call that ends more than five
  minutes after its window ended is not captured. See [Compliance](docs/compliance.md#limits). Capture follow-ups are listed in
  the milestone v0.8.1.
- **The Sessions API and the Sessions page are experimental**, and they need `evidence.enabled`. The Tool health table on
  the MCP server pages is not in this release.
- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or 256 KiB of stored names
  and fingerprints (fewer for long names). A tool whose definition is above 32 KiB waits until the server makes it shorter.
  A decimal number with 16 or more digits in a tool's schema can be read as two neighbouring numbers, so that tool stays hidden.
- **A per-person server with no reader chosen is not pinned**: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests
  from an MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a
  server on the front door needs the written acknowledgment.
- **Audit is off by default, and delivery of records is best effort** (a record can be dropped). A connection refused
  before any HTTP request (no PROXY protocol header, a wrong TLS name) is not recorded.
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- OAuth: the person is identified by the email address, so an identity provider that gives an old address to a new
  person gives that person the old person's grants (#405). When the **same** client signs in twice in one browser, the second sign-in makes the first fail (#404). Hydra's clean-up leaves two tables that grow by a few MB a day at 1,000 sign-ins a day (#435). To
  roll back Hydra, restore the database backup (#437). Hydra's admin API trusts pod labels only (#402).
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session
  ends; its tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public
  gateway (#410).
- **Google presets: Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent"** (Google Auth Platform, Clients). Mark your client, and enable both the product's API and its MCP
  API in the same Google Cloud project. See [MCP servers and apps](docs/presets.md).
- winget and Scoop are not available until the maintainers set them up; the release then skips them with a notice. On
  Windows, use `install.ps1` or npm.
- The Databricks and PagerDuty presets were not verified again and are not offered in the console (#244).

### All changes

- The Sessions replay uses the same loading, error, "not found" and "not allowed" states as the other detail pages. A person who is not an admin now reads "Only admins can see the sessions." (on the replay and on the Sessions list), with the heading and a link back to the list, and a refused read has no Retry button. The error and "not allowed" states of the detail pages now show the object's name as the page heading.
- Changed: with the OTLP export of the audit records on (`evidence.export.otlp`), the chart sets the memory limit of the collector to 512 MiB instead of 384 MiB. In the CI test with a receiver that never answers, 384 MiB was too little in some runs (the collector refused records or hit its limit). A limit you set in `evidence.collector.resources.limits.memory` is kept, and without the export the limit stays 256 MiB. Fixes #806.
- A changed `evidence.retention` now reaches the capture audit table `ambit_capture_audit_v1` too (with `capture.enabled`): the console sets its new TTL and removes the rows older than the retention, as it does for the other tables. Before, it kept the retention it had when it was created.
- Content capture: the gateway filter of a window now starts on the first start of a window on a new install. Before, the controller waited for agentgateway to attach the TLS policy of the receiver, and agentgateway attaches it only after the filter exists. Now the controller first writes a probe that only names the receiver and exports nothing (its filter is false), and writes the real filter only when agentgateway reports the policy as attached. If the attachment does not come within 30 seconds, the probe is removed and the controller tries again after 30 seconds, then 1, 2, 4 and at most 5 minutes. No content leaves the gateway before the attachment.
- Content capture: a window that is Active but not in the gateway's filter shows "Not capturing" with the reason on its page and in the API (`capturing`, `notCapturingWhy`), so an Active window never looks like one that stores content when it does not.
- Two admission policies, `ambit-mcpserver-proxy-accounts` and `ambit-mcpserver-secrets` (the second with `mcp.enabled`), limit the service account that ToolHive makes for the proxy of an MCP server in Ambit's namespaces: it may create, change or delete only the StatefulSet named like its server (running as `<server>-sa`, with no PersistentVolumeClaim volume, its own pod labels and annotations, and only the Secret keys that the `MCPServer` names in `spec.secrets`) and the Services `mcp-<server>` and `mcp-<server>-headless` (which select only that server's pods), and attach to its own pods. MCP servers that Ambit starts are not affected, with one exception: a `Server` that runs from an image, speaks streamable-http or sse and has a name that ends in `-proxy` or `-headless` does not start (its Services would be named like those of another server). `ambit check` (H10) names such servers, the console no longer derives such a name and refuses a typed one with its reason, and [Upgrading](docs/upgrading.md#servers-with-a-name-that-ends-in--proxy-or--headless) says how to create the server again under another name. An `MCPServer` of your own that sets its own `serviceAccount`, a volume claim, other pod labels or annotations, or a Secret volume has to run in another namespace. `ambit-mcpserver-secrets` needs the `MCPServer` CRD (ToolHive's CRDs, applied by `ambit install` and `ambit upgrade`): while the CRD is missing, the API server refuses StatefulSet writes in Ambit's namespaces. See [Install](docs/install.md#pod-security-and-service-accounts).
- The FAQ answer "Does Ambit store our prompts?" now says that content capture exists: it is off by default, an admin turns it on for a scope and a time, the text is masked and encrypted, and it is deleted after a short retention. The FAQ, the README and the documentation say "experimental in 0.8.x" (not 0.7.x), and the list of experimental features now includes the Sessions API.
- Fixed: the console test buttons (List tools, Call a tool, Send test call) try once more when the first connection to the gateway cannot be made, instead of answering "the gateway did not answer in time" after 5 seconds. Nothing was sent when that happens, so the second try cannot make a second call. Fixes #849.
- Console: when you make `evidence.retention` longer while a delete of the earlier, shorter retention is still running (or failing and being retried), the next start of the console cancels that delete, so it no longer removes rows that the longer retention keeps. Rows it removed before stay removed. The ClickHouse user needs `KILL MUTATION` (it comes with `ALTER DELETE`). See [Install](docs/install.md).
- MCP servers that run from an image: each proxy pod now reaches only the pods of its own server. The chart's network policy `ambit-mcp-servers` admits only the Gateway, `ambit-controller` and `ambit-console` to a proxy pod (no other proxy pod), the new policy `ambit-mcp-servers-backends` admits no pod to a server pod, and `ambit-controller` makes one policy for each image `Server` (`ambit-mcp-server-<name>`) that admits that server's own proxy pods on its `mcpPort`, and removes it with the `Server`. After an upgrade, until the new `ambit-controller` has written the policies, the proxy of a `streamable-http` or `sse` server cannot open a new connection to its server pod. An `MCPServer` of your own in the release namespace needs a network policy of your own for its server pods. See [Network of MCP servers](docs/install.md#network-of-mcp-servers) and [Upgrading](docs/upgrading.md).
- Audit: each call record now has two session labels and a request size, so calls can be grouped into sessions: `ambit.session.client` (the agent's own session ID, for example Claude Code's `x-claude-code-session-id`), `ambit.session.mcp` (the MCP session) and `ambit.request_bytes` (the request's `Content-Length`; missing for a chunked request). Each session ID is stored only as the first 16 hex characters of its SHA-256 hash, never as the raw text, and the gateway's own `mcp.session.id` is no longer stored. The three fields use three of the 64 attributes of the access-log policy, so audit-only mode has room for slightly fewer rules. See [Audit](docs/audit.md#session-fields-in-the-record) and [Upgrading](docs/upgrading.md#to-the-release-with-session-fields-in-the-audit-record-080).
- Logs: the gateway no longer writes raw MCP session IDs to its log (its pod log) or to the audit record. It writes the first 16 hex characters of the SHA-256 hash instead, with `evidence.enabled` on or off (without evidence the chart adds the policy `ambit-session-log`). The collector no longer hashes a value that is already a hash. Older audit records and log lines keep the plain value: see [Upgrading](docs/upgrading.md#after-the-upgrade-older-session-ids) for a new gateway session key and a ClickHouse cleanup statement that you run yourself.
- Sessions API (experimental): `GET /api/sessions` lists sessions (the calls of one agent, key or person on one entrance, joined by the client's own session ID, or cut by a gap of more than 30 minutes), and `GET /api/sessions/{group}/{value}/{start}` returns the steps of one session in time order with the guard's records of each call. Both are for admins and can answer as CSV (`format=csv`). The console keeps one row for each call in the new ClickHouse table `ambit_steps_v1` (it holds email and key ID, with the retention of the raw records) and copies the last 30 days into it once, in the background, after the upgrade. See [Audit](docs/audit.md#sessions-experimental), [Offboarding](docs/offboarding.md#stored-usage-data-of-the-person) and [Usage](docs/usage.md#the-summary-table).
- Console: new **Evidence → Sessions** page (admins). It lists what each agent or person did in a time range, one card for each session, grouped by agent run, person, agent, key, provider, server, tool or client session, with filters for the period (24 hours, 7 days, 30 days), the outcome (refused or failed) and a search. A card opens the **replay**: the steps of the session as a timeline with the time, the model or tool, the outcome and the reason a call was refused, the time taken, the tokens and the guard's marks. The switch "Show all calls of this agent in this time" is on by default, because many agent programs send their session ID only on model calls, so a run's model calls and tool calls are two sessions. The page address of a session (`/sessions/<group>/<name>/<start>`) can be pasted into a ticket and never holds a key. The pages show metadata only. See [The Sessions page](docs/console.md#the-sessions-page) and [Audit](docs/audit.md#sessions-experimental).
- `GET /api/sessions` (experimental) has more fields on each session, all additive: `inputTokens`, `outputTokens`, `ingress`, `agent`, `agentMode`, `person`, `platform`, `clientProgram`, `guard` (calls with a masking, withheld, injection or compression record) and `calls` (12 counts over the time of the session). The cards show them. The CSV gets `input_tokens`, `output_tokens` and `ingress` only. The JSON list runs one more query, for the sessions of its page. The gateway's access log has one more attribute, `ambit.session.program` (`claude-code`, `opencode`, `codex` or empty: one of three fixed words, chosen from the header that carried the session ID, never the text of a header), and `ambit_steps_v1` gets the columns `agent_mode`, `platform` and `client_program`; the console adds them to an existing table, and calls stored before have them empty. The access log uses 4 of its 64 attributes for session fields. See [Audit](docs/audit.md#sessions-experimental).
- Console: the **Sessions** page has two new cards for admins. **Tool health** lists the tools with failed or slow calls (failed, over 2 s, over 10 s, people affected) and **Most refused** lists the tools and models that were refused most, with the reason. Both count whole UTC days. A Tool health row opens the Sessions list with the failed calls of that tool; a Most refused row opens the sessions with that refusal, and has **Add a rule** (the access rule form with the server and exactly that one tool) or **Request this app**. The Tool health table on each MCP server page is not in this release; it comes in a 0.8.x patch. See [The Sessions page](docs/console.md#tool-health-and-most-refused) and [Usage](docs/usage.md#tool-health-and-most-refused-sessions-page-cards).
- New admin-only endpoints `GET /api/sessions/tool-health` and `GET /api/sessions/most-refused`. `GET /api/sessions` (experimental) gets the exact filters `server`, `tool`, `model` and `reason`, all additive. The page `/sessions` accepts the address fields `server`, `tool`, `model`, `reason`, `from` and `to`, and `/access-rules/new` accepts `tool`.
- New (off by default): the `CaptureWindow` resource and the gateway settings behind opt-in content capture. While an admin's capture window is active, `ambit-controller` adds a tracing block to the access-log policies of both Gateways, scoped to the window's people, groups, agents, servers or models and to its time `[start, end)`. New Helm values `capture.enabled`, `capture.retention`, `capture.maxRetention`, `capture.maxWindow`, `capture.maxActiveWindows`, `capture.maxBytesPerWindow` and `capture.maxItemBytes`. While a window is active, the gateway sends its own `traceparent` header to every model provider and MCP server on that Gateway. See [Sessions and Capture](docs/concepts.md#sessions-and-capture).
- New (off by default, `capture.enabled`): `ambit-capture`, the pod that receives the content of captured calls from the gateway over TLS, checks each span against the active capture windows, masks it (the guard's masker plus patterns for cloud keys, private keys, bearer tokens and Ambit keys), keeps only new prompt messages, seals it and writes it to ClickHouse. It has its own ClickHouse user that can only insert, a NetworkPolicy that admits the Gateway pods only, and a read-only file system. New tables `ambit_capture_v1` and `ambit_capture_audit_v1`, new values `capture.memoryLimitMiB` and `capture.clickhouse.user` / `capture.clickhouse.passwordSecret` (external ClickHouse), and alerts for a window near its size limit, lost calls, failed writes, an overloaded receiver and failed masking. The console makes the certificate of `ambit-capture`.
- New (with `capture.enabled`): the keys and the end of life of a capture window. The console makes a key pair for each window before it becomes active; when the last row of a window has expired it destroys the key, deletes the window's rows and writes the proof records `keys-destroyed` and `rows-deleted` once each (also to `otel_logs`). New `POST /api/capture/erase` (admins only) erases one person from capture and from the Sessions table, marks them so that nothing of them is stored again, and returns the statements for `otel_logs` and the usage summary. See [Sessions and Capture](docs/concepts.md#sessions-and-capture) and [Offboarding](docs/offboarding.md#erasing-a-person-from-capture).
- New (with `capture.enabled`): the capture API of the console, for admins only (approvers and viewers get 403 on every route). `POST /api/capture/windows` starts a capture window and `POST /api/capture/windows/{name}/stop` stops it. `POST /api/capture/windows/{name}/steps/{step}/content` returns the captured text of one step and `POST /api/capture/windows/{name}/download` returns one session or one window as a masked JSON-lines file (`ambit-capture-<window>-<session or all>.jsonl.gz`, at most 2,000 steps and 64 MB). The case reference and the session address are sent in the JSON body of these two calls, never in the URL, so they are not in access logs, browser history or proxy logs; a GET to these paths is refused with 405. Every start, stop, view and download is written to `ambit_capture_audit_v1` before the text leaves the console, and nothing is sent if that write fails. A new `detail` column in that table holds the scope of a window.
- New (with `capture.enabled`): starting a window, erasing a person and the first view or download of captured text need a sign-in of the last 5 minutes (a step-up sign-in; the bootstrap admin types the password again). The console measures the 5 minutes itself, because Dex does not send `auth_time`. After that, one admin may read content for 15 minutes under a case reference. Each admin can read or download at most 200 steps per hour (counted in the memory of one console replica); the channel gets an event when the limit stops a request. Sessions and the replay of a session show which steps have captured content.
- New (with `capture.enabled`): **Settings → Content capture** (admins only) lists the capture windows with their state, scope, calls, size, views and downloads, starts a window (with the expected reach from the last 7 days and the sentences about what a window captures) and stops one with **Stop now** after a confirm. Each window has its own page at `/settings/capture/<name>`. In the replay of a session, a step with captured content has **Show content** (a case reference is asked, the text opens as plain text, and the line under it says the view is recorded) and the session has **Download content**, with a line that says the copy is outside the retention control. See [Capture the content of calls](docs/guides/content-capture.md) and [The console](docs/console.md#content-capture).
- New: the Audit log ZIP has four new files, `capture-windows.csv` (one row per capture window: scope (the people of a person scope as subject hashes, never emails), times, retention, reason, who started and stopped it, what was kept, how many times it was viewed and downloaded, and the proof that its keys and rows were deleted), `capture-views.csv` and `capture-downloads.csv` (one row for each time an admin opened or downloaded captured content: which admin, when, the case reference, the size, the file's SHA-256 for a download, and the captured person as a subject hash, never an email and never content) and `capture-erasures.csv` (the erasure records: a subject hash, never an email). They are only in the ZIP when capture was ever used. The period and email filters apply to them, and their rows count toward `evidence.exports.maxRows`. The Access review ZIP has `admin-capture-activity.csv`: which admins started or stopped a window, viewed or downloaded content, or erased a person in the 90 days before the date.
- Changed: `calls.csv` has two new columns at the end, `session` (the hashed session ID of the client) and `capture_window` (the name of the capture window that covered the call; not the `captured` of the Sessions pages, which means that a session has stored content now). A script that reads the file by column position keeps working: the new columns are last. The offboarding ZIP's `calls-after.csv` has them too.
- Docs: the compliance page says what content capture changes for an auditor (the new evidence files, ISO 27001 controls 8.2, 8.10, 8.11, 8.12 and 8.15, SOC 2 CC6.1 and CC6.3, the EU AI Act sentence, the limits) and states plainly the risk it accepts: one admin can start capture on anyone, and read and download it, without a second person and without telling the person. The upgrade guide has a 0.8.0 note for capture, and `ambit upgrade` lists the 0.8.0 notes.
- New: a message to one team channel when something waits for an admin (a request for an MCP server, or MCP server tools that changed since their approval). It is off by default; set `notifications.enabled` and `notifications.webhook.existingSecret` (an `https://` address in a Secret). The address is set in Helm only, so a console admin cannot change it. See [Notifications](docs/notifications.md).
- Settings → Dependencies shows the last send, the last failure and the last 200 attempts of the notification sender (kept in memory until the console restarts). The new alert `AmbitConsoleNotifyFailing` and the metric `ambit_console_notify_total` report failed deliveries.
- New: send a copy of the audit records to your own monitoring (a SIEM or any OTLP receiver) with `evidence.export.otlp` (off by default). Only the fields listed in the [Audit page of the docs](docs/audit.md#send-records-to-your-monitoring) are sent: never a prompt, an answer, a tool argument or a tool result, and any field that is not on the list is removed from the copy. A slow or dead receiver never blocks or drops the path to ClickHouse; the export has its own queue and counts what it drops. Headers come from a Secret and the CA from a Secret.
- The release namespace and the grants namespace have a Pod Security level (`baseline`): `ambit install`, `ambit upgrade` and `ambit local up` set it on the release namespace unless it already has one, and the chart sets it on the grants namespace. Four admission policies limit which service accounts workloads in Ambit's namespaces can run as: `ambit-mcpserver-pod-settings`, `ambit-router-scale-only` (with the LLM router), `ambit-component-accounts` and `ambit-workload-host-settings`. `ambit check` has a new check, P13, for the Pod Security level. People, tools in other namespaces and the Kubernetes controllers are not affected. See [Install](docs/install.md#pod-security-and-service-accounts) and [Upgrading](docs/upgrading.md#to-the-release-with-a-tighter-namespace-policy-080).
- Sessions API (experimental): the list of 7 days grouped by `provider`, `server` or `tool` reads less data and uses less memory. On the test seed (7.7 million steps, a ClickHouse as small as the chart's) it took 3.0 to 3.8 seconds instead of 8 seconds or a memory-limit error, and each query stays under 100 MiB. The answer is the same as before; the API and the console are not changed.
- Console: keyboard focus in the quick look is more reliable. A panel that is slow to load still gets the focus on its heading after Enter, a panel that was closed or replaced no longer takes the focus later, Enter pressed right after Esc opens the panel again instead of losing the focus, and when a list is slow to load, the focus goes back to the row once it appears (unless you chose another control meanwhile).
- Console: the width of the right column (quick look) can now be changed without dragging: the column has "Narrower", "Wider" and "Reset" buttons that work with the keyboard. In the menu rail, a section that needs attention now shows a diamond and a section with something waiting shows a round dot, so the two marks no longer differ by color only.
- `ambit check` has a new check, H9, that warns when the volume of the chart's ClickHouse will fill before `evidence.retention` ends ("the disk fills in 41 days; retention is 365 days"), from the current fill and the net growth. A warning does not change the exit code. It runs one read-only `SELECT` in the ClickHouse pod, so it needs `create` on `pods/exec` (otherwise it shows `-`, "needs pods/exec", and never fails `--fail-on-unknown`). The docs have a table of the ClickHouse disk size for 10,000, 100,000 and 1,000,000 calls a day and for 30 days, 90 days and one year, with measured bytes per call: the default 10 GiB fits only the low rows. See [Install](docs/install.md#clickhouse-disk-size) and [Performance](docs/performance.md#storage-per-call).
- The five Google presets (Gmail, Calendar, Drive, Docs, Sheets) and [Presets](docs/presets.md) now say when the Internal consent screen is required and when an External one with test users works (people outside a Workspace organization): up to 100 test users, the app stays in Testing, and Google ends each test user's consent after 7 days, so that person connects the server again. The setup text of the five presets changed, so their preset version is 4.
- The audit export (`ambit evidence` and the Evidence page) has a new file, `injection.csv`: one row for each finding of the injection guard (time, call ID, caller, key ID, server, tool, mode, action, rule name). It never holds the matched text or the result. See [Evidence exports](docs/compliance.md#evidence-exports).
- **Retention: a changed `evidence.retention` now reaches every table, also for rows that are stored already.** At each start the console sets the retention (TTL) of `otel.otel_logs` as it already did for the summary tables, and removes in the background the rows that are older than the retention (by more than one day; the TTL takes the last day) from `otel_logs`, `ambit_calls_daily_v3`, `ambit_steps_v1` and the three Savings summary tables (a whole old day is dropped as a partition; other tables get one bounded delete). **The first start after the upgrade can remove rows that were already past a retention you shortened earlier, and this cannot be undone. If you set a TTL on `otel_logs` by hand, set `evidence.retention` to the value you want first.** A daily summary row goes only when its whole UTC day is past the retention. A retention of `0s` or less keeps everything in `otel_logs`, Usage and Sessions (the Savings tables follow `evidence.summaryRetention`), and a retention over 20000 days is cut to 20000 days. With an external ClickHouse the user needs `ALTER MODIFY TTL` and `ALTER DELETE`; without them the console logs a warning and goes on. The Helm values `evidence.retention: 0`, an empty value and `null` now mean the same for the console and the collector: keep everything (before, the console used one year there while the collector kept everything). See [Install](docs/install.md#your-own-clickhouse-and-valkey), [Upgrading](docs/upgrading.md#to-the-release-where-evidenceretention-reaches-every-table-080) and [Offboarding](docs/offboarding.md#stored-usage-data-of-the-person) (#745, #765).
- With notifications on, the chart adds an admission policy (`ambit-notify-secret-writer`) that refuses writes to the notifications Secret by the console service account. See [Notifications](docs/notifications.md).
- Ambit refuses service-account token Secrets that a service account creates in its namespaces, and the agentgateway controller now writes only in the release namespace (`agentgateway.rbac.gatewayNamespaces`). See [Upgrading](docs/upgrading.md).
- The Google preset steps and [Presets](docs/presets.md) now also say that an External app can be published to In production for sessions longer than 7 days, and that Google may then require app verification for these scopes. The preset version of the five Google presets is 5.
- The README keeps the condition next to each claim: audit is off by default, the kill switch is experimental and measured only on a test cluster, access is denied once a rule exists, and Claude.ai, Copilot Studio and Grok Bot are not yet tested with live accounts.
- The documentation has three comparison pages: Ambit vs LiteLLM, Ambit vs agentgateway, and Ambit and ToolHive. Each statement about another project has a source link and the date it was compared (2026-11-30), and says where the other project is stronger.
- Documentation page titles and descriptions say what each page does, so they read better in search results and in answers. The pages "Give an agent tools and apps", "Offboard someone who leaves" and "Set spending limits" are now titled "How to control which MCP tools an AI agent can use", "How to revoke a leaver's AI agent keys" and "How to set per-team LLM spending limits". The sidebar names stay the same. Six long descriptions are shorter.
- Each release page on the website has the title "Ambit <version> release notes" and a description, instead of only the version number.
- The documentation has a new page, "What is an MCP gateway?": a plain explanation, how an MCP gateway differs from an API gateway and an LLM gateway, the six jobs of a gateway for AI agents, and 10 questions to ask any MCP gateway.
- The website has a new FAQ page at `/faq` with about 20 questions in five groups. The home page FAQ and the FAQ page use the same list of answers, and the FAQ page has `FAQPage` structured data made from that list.
- The website home page, the README and the documentation home page now say what Ambit is in one sentence that uses the words "MCP gateway" and "LLM gateway", and the home page has a new title and description. The headline does not change. Each claim in the sentence keeps its condition: the audit trail is off by default and the kill switch is experimental.
- The website has structured data for search engines (name, version, licence, source code), a `llms.txt` file with the main documentation links, and a `robots.txt` that asks crawlers not to fetch the search page. The search page and the paged release lists are no longer in the sitemap.
- The README has a documentation badge and an alpha badge, and links to the FAQ and to the comparison with LiteLLM and agentgateway.
- The documentation has four new use-case pages: audit AI agent tool calls (audit is off by default), offboard people and their AI agents (agents are experimental), control AI spend by team, and a short guide to the mapping of Ambit to SOC 2, ISO 27001 and EU AI Act controls (a mapping, not a certificate or a report).

## 0.7.1 (2026-12-08)

Ambit 0.7.1 is a small release after 0.7.0. It makes the upgrade path clearer (`ambit local up` on an older local
install now stops and points to `ambit upgrade --local`), fixes the console menu on middle-width screens, adds an SBOM
to every release, removes the Developer Preview requirement from the Google presets, and makes the experimental OAuth
sign-in and audit-only mode checks stricter. **Read the upgrade notes: `ambit local up` and the OAuth sign-in steps
behave differently.** The agents, the public front door, OAuth sign-in and the injection guard are still experimental.

### What is new

**Upgrade path and `ambit local up` on an existing install**

- `ambit local up` on a local install whose charts are older than the CLI stops before it resets your settings. It
  prints the installed and CLI versions, and `next: ambit upgrade --local`, and exits with 1. With `--chart-dir` it does not check.
- `ambit local up` checks the chart version that is deployed, not a newer revision left pending by a stopped upgrade.
  The `ambit upgrade --local` command it suggests repeats your `--name`, `--chart-repo` and `--kubeconfig`.
- A CLI built with `go install github.com/craftsman-apps/ambit/cmd/ambit@v0.7.1` now reports its version (`ambit 0.7.1`),
  so `ambit local up` works with it. Before, it reported `ambit dev`.
- The upgrade guide starts with the two parts of Ambit (the CLI and the install), says that a 0.6.x CLI must be
  updated first, and lists the three update commands.

**Console menu**

- The menu is drawn above the page content on every page. Before, on the Overview at about 1040 pixels wide, the page
  could cover the page list.
- From 768 to 1279 pixels wide, **Expand menu** docks the page list beside the page, and **Collapse menu** returns to
  the rail. The console remembers the choice for this width and for the wide layout separately.
- The submit button of a create form that still has something to fill in is now an outline with blue text, so its
  label passes the WCAG AA contrast.

**Supply chain and SBOM**

- Every release has an SBOM (SPDX JSON) for each CLI archive and for each platform of the console image. The release
  workflow attests the CLI SBOMs like the archives, and checks that all SBOMs and attestations exist before the
  release reaches Homebrew, npm, Scoop and winget.
- The install guide has a "Verify a download" section with the `gh attestation verify` and `cosign verify` commands.

**Wording**

- Chart values, CRD field descriptions and console code comments no longer say that agents, the public front door
  and OAuth sign-in are "experimental in 0.6.x". They say "experimental in 0.7.x", as the docs do.

**Test scripts**

- `test/stepaudit.sh` runs on a kind cluster that has its own host ports. Two end-to-end checks that failed by chance
  (a log search under `pipefail`, and a metric read that counted as zero) are made reliable.

**Google presets**

- The Google presets (Gmail, Calendar, Drive, Docs, Sheets) no longer require the Google Workspace Developer Preview
  Program, because Google's MCP servers are generally available. The `preview` label and the first setup step are
  removed. The setup text still says to mark the OAuth client for AI agents.
- All verified presets passed the live check again on 2026-12-08.

**OAuth hardening (experimental)**

- The request that returns to `/oauth2/auth` after the sign-in and after consent must be the first request unchanged.
  A changed parameter (another redirect address, PKCE challenge or scope) gets 400.
- Each sign-in step is decided once, also across a restart of Valkey, and a step must be finished within 11 minutes.
- The first request of a sign-in has its own limit, `oauth.rateLimit.signInStartsPerMinute` (40 a minute per public
  address; private and shared addresses are not counted).
- When Valkey does not answer, the own counters of `ambit-auth` keep the hourly registration limit when they make room
  for new callers.
- The bundled Valkey has a memory limit, `limits.valkey.maxMemory` (96mb), and removes the keys that expire soonest
  when it is full (`limits.valkey.maxMemoryPolicy`).

**Rule-change window in audit-only mode**

- When an AccessRule changes while a switch to audit-only mode waits for agentgateway, the controller starts the switch
  again from the current rules. Before it relaxes the authorization, it also checks that nothing the switch depends on
  changed (Model, ModelRouter, Budget, classifier key, access-log base) and that agentgateway accepted the access log.

### Upgrade notes

Read the section marked 0.7.1 in [Upgrading](docs/upgrading.md#to-the-release-with-the-stricter-local-up-the-valkey-memory-limit-and-oauth-sign-in-steps-071). `ambit upgrade` lists it for you. The notes of
0.7.0 still apply when you come from 0.6.x. In short:

- **There is no CRD field change in 0.7.1** (only descriptions). Upgrade `ambit-crds` first, then `ambit`, as always;
  `ambit upgrade` does both in this order. If you use the `ambit validate` workflow, raise its image tag to `0.7.1`.
- **`ambit local up` on an older local install stops with exit code 1.** Use `ambit upgrade --local`. A script that ran
  `ambit local up` to refresh an install must change. With the same version, with no install, or with `--chart-dir`, it
  works as before.
- **OAuth sign-in (experimental): a sign-in that is open while `ambit-auth` is upgraded, or while the bundled Valkey
  restarts, ends, and the person starts again from the platform.** A sign-in step that waits more than 11 minutes is refused.
  A request that returns to `/oauth2/auth` with a changed parameter gets 400. The first request of a sign-in is limited to
  40 a minute per public address (`oauth.rateLimit.signInStartsPerMinute`); raise it if many sign-ins come from one address.
- **The bundled Valkey has a memory limit** (`limits.valkey.maxMemory: 96mb`, policy `volatile-ttl`), so its pod restarts
  during the upgrade, and the budget counts of the current minute and day are lost once (Valkey has no persistence). This is
  true for every install with `limits.enabled` and no external Valkey, not only for OAuth. The chart refuses a `maxMemory` of 128mb or more and a policy other than `volatile-ttl` or
  `noeviction`. During a flood that fills Valkey, the minute rate limits can restart early. With an external Valkey, the
  chart cannot set the policy: set `maxmemory-policy` to `volatile-ttl` or `noeviction`, and keep no snapshots (or use the
  append-only file with `appendfsync always`). See [OAuth sign-in](docs/oauth.md).
- **A switch to audit-only mode stops at once, before any authorization is set to "allow", when agentgateway rejects the
  access log.** The reason names `AgentgatewayPolicy/ambit-access-log`. The controller tries again; if the rejection
  stays, fix the cause that the message names, or return to the old rules (see
  [Audit-only mode](docs/guides/audit-only.md#if-a-switch-does-not-complete)).
- **Google presets:** nothing to do. The OAuth client must still be marked "Use this client for an AI-powered agent".
- **A downgrade below 0.7.0 has not been tested.**

### Verify the image signature

With cosign 3 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.7.1 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The release page also lists the SBOM of every CLI archive and of each image platform. The commands to check them are in
[Verify a download](docs/install.md#verify-a-download).

### Known limits and open issues

- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or 256 KiB of stored names
  and fingerprints (fewer for long names). A server that lists and removes more tools than that can push the oldest
  approvals out, and such a tool then comes back as new. A tool that a server renames is always new,
  because its name is new. A tool whose definition is above 32 KiB waits until the server makes it shorter. A decimal
  number with 16 or more digits in a tool's schema can be read as two neighbouring numbers, so that tool stays hidden.
  An approval in the old form compares integers above 2^53 as floating-point numbers until it moves to the new form.
- **A per-person server with no reader chosen is not pinned**: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests
  from an MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a
  server on the front door needs the written acknowledgment.
- **Audit is off by default, and delivery of records is best effort** (a record can be dropped). A connection refused
  before any HTTP request (no PROXY protocol header, a wrong TLS name) is not recorded.
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- OAuth: the person is identified by the email address, so an identity provider that gives an old address to a new
  person gives that person the old person's grants (#405). When the **same** client signs in twice in one browser, the second sign-in makes the first fail (#404). Hydra's clean-up leaves two tables that grow by a few MB a day at 1,000 sign-ins a day (#435). To
  roll back Hydra, restore the database backup (#437). Hydra's admin API trusts pod labels only (#402).
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session
  ends; its tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public
  gateway (#410).
- The guard: a card number written as a JSON number with a decimal point or an exponent and above 2^53 can reach the
  guard already rounded by the gateway (#385). Injection records of `resources/read` and `prompts/get` have no call ID
  (#386), and the evidence export does not include injection records yet (#384).
- A removed MCP app is not recorded when the controller was not running at the moment of the deletion (#376).
- **Google presets: Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent"** (Google Auth Platform, Clients). Mark your client, and enable both the product's API and its MCP
  API in the same Google Cloud project. See [MCP servers and apps](docs/presets.md).
- winget and Scoop are not available until the maintainers set them up; the release then skips them with a notice. On
  Windows, use `install.ps1` or npm.
- The Databricks and PagerDuty presets were not verified again and are not offered in the console (#244).

### All changes

- `go install github.com/craftsman-apps/ambit/cmd/ambit@vX.Y.Z` now builds a CLI that reports its version (`ambit 0.7.1`), so `ambit local up` works with it.
- `ambit local up` on a local install whose charts are older than the CLI stops before it resets your settings, and says to run `ambit upgrade --local`.
- The upgrade docs start with the two parts of Ambit (the CLI and the install), the first step for 0.6.x, and the three update commands.
- The console menu is drawn above the page content on every page. Before, on the Overview at about 1040 pixels wide, the page could cover the page list.
- From 768 to 1279 pixels wide, the **Expand menu** button docks the page list beside the page, and **Collapse menu** returns to the rail. The console remembers the choice for this width and for the wide layout separately.
- The submit button of a create form that still has something to fill in is now an outline with blue text, so its label passes the WCAG AA contrast (it was dimmed).
- Every release now has an SBOM (SPDX JSON) for each CLI archive and for each platform of the console image. The release workflow attests the CLI SBOMs like the archives and checks that all SBOMs and attestations exist before the release reaches Homebrew, npm, Scoop and winget.
- The install docs have a "Verify a download" section with the `gh attestation verify` and `cosign verify` commands.
- Chart values, CRD field descriptions and console code comments no longer say that agents, the public front door and OAuth sign-in are "experimental in 0.6.x". They say "experimental in 0.7.x", as the docs do.
- `ambit local up` checks the chart version that is deployed, not a newer revision left pending by a stopped upgrade. The `ambit upgrade --local` command it suggests repeats your `--name`, `--chart-repo` and `--kubeconfig`.
- The Google presets (Gmail, Calendar, Drive, Docs, Sheets) no longer require the Google Workspace Developer Preview Program: Google's MCP servers are generally available. The `preview` label and the first setup step are removed. The setup text still says to mark the OAuth client for AI agents.
- OAuth sign-in (experimental): the checks of the sign-in steps are stricter. The request that returns to `/oauth2/auth` after the sign-in and after consent must be the first request unchanged, and each sign-in step is decided once, also across a restart of Valkey. A restart of Valkey now ends the sign-ins that are open at that moment; the person starts again from the platform. Sign-ins that are open while `ambit-auth` is upgraded to this version must be started again too.
- OAuth sign-in (experimental): when Valkey does not answer, `ambit-auth`'s own counters keep the hourly registration limit when they make room for new callers.
- OAuth sign-in (experimental): a sign-in step must be finished within 11 minutes. The first request of a sign-in has its own limit, `oauth.rateLimit.signInStartsPerMinute` (40 a minute per public address; private and shared addresses are not counted). A step whose ticket cannot be written in Valkey is refused with 503 and recorded (`store-full`, `store-unavailable`).
- Limits: the bundled Valkey now has a memory limit, `limits.valkey.maxMemory` (96mb, below its container limit), and removes the keys that expire soonest when it is full, `limits.valkey.maxMemoryPolicy` (`volatile-ttl`, or `noeviction`; the chart refuses other policies and a size of 128mb or more): the minute counters and sign-in tickets go before the day budget counters. During a flood that fills Valkey, the minute rate limits can restart early.
- Audit-only mode: when an AccessRule changes while a change in audit-only mode waits for agentgateway, the controller
  starts the change again from the current rules. Before it relaxes the authorization, it also checks that no Model,
  ModelRouter, Budget, classifier key or access-log base changed since the change started, and that agentgateway accepted the access log.

## 0.7.0 (2026-12-07)

Ambit 0.7.0 rebuilds the console (a new left menu, an Overview, a Usage page, a new Audit page, and a page for each
model, MCP server, key and agent), shows why a request was refused, makes tool approval show what you approve, and
adds `ambit status`, a one-step `ambit upgrade` and `ambit check` improvements. **Read the upgrade notes before you
upgrade: four API calls now refuse a request without a version, and a few tools need approval again.** The agents,
the public front door, OAuth sign-in and the injection guard of 0.6.0 are still experimental, as in 0.6.0 (the pages
that describe them say so).

### What is new

**Console: the left menu, Overview, Usage and Audit**

- **A new left menu.** A narrow rail with four sections (Govern, Evidence, You, Settings) sits next to the list of
  pages of one section. A dot on a section shows that something waits for you or needs attention. The account, the
  color mode and a Help menu (documentation, website, report an issue, release notes, installed version) are at the
  bottom. The console works on tablets and phones, and you can change the width of its panels.
- **Overview.** The first page now says what needs you, with one button for each kind of problem ("Fails now", "Waits for you",
  "Stops soon", "Near limit"; when no problem is found it says "Nothing needs you"), a chart of the calls of the last 7 days
  (LLM and MCP tool calls, estimated cost, failed calls) and six cards: Health, Models, MCP servers, Refusals and
  guard, Agents and keys, and Budgets. A person who is not an admin sees their own models, tools, keys and agents.
  A new install sees a setup list.
- **Usage.** A new page built on a summary table (with `evidence.enabled`): six tiles with the change from the
  previous period, a daily chart by model, and cards for LLM by model, MCP tool calls and Who (person, group, key,
  agent, entrance). Filter by period, group, person, model, MCP server, tool, outcome, key, agent, entrance, how the
  caller was identified and declared platform. Every table downloads as CSV and every row links to Audit with the same
  filters, and the counts equal the Audit counts. A model without a price is marked "no price" and is never counted
  as $0. A Model can have an optional price for cached input tokens
  (`spec.price.cachedInputPerMillionTokens`).
- **Audit.** One line for each call, and a call panel with everything about it (who, the entrance, the server or model,
  the outcome and the reason, the guard results, the tokens), with a link to one call. Search all calls without an
  email, with filters for model, MCP server, tool, outcome, key, entrance and more; the whole search is in the page
  address. New search modes: refused sign-ins and console requests, and presses of the console test buttons. Export
  CSV holds every page of the filter (up to 10,000 calls).

**Console: detail views and forms**

- **A page for each model, MCP server, key and agent.** A click on a row opens a quick look, the name opens the page.
  The model page has who can use it, its price and budgets, a test call to copy and its recent use. The server page
  has how it runs, who can use it, each tool with its state, the history of its request and its recent use. Keys have
  a page (`/keys/<key ID>`; a key value is never in an address), and so have service accounts and agents.
- **Test buttons.** The server page has **List tools** and **Call a tool**, and the model page has **Send test call**.
  Each press uses a key that lives at most 5 minutes, is used once and is deleted, and each press is in Audit.
- **Add a server directly.** An admin can add an MCP server at once (`/servers/new`, `POST /api/servers`); Audit
  records it. Everyone else asks, and another approver decides, as before. The person who asked can withdraw a waiting
  request.
- **Forms.** Every create form takes a name with any characters (the console makes the Kubernetes name from it and
  shows it before you save), shows each mistake next to its field with the reason, and refuses to save over a change
  made by someone else (see the upgrade notes). The access rule form is a full page.
- **Connect a tool** in the console and `ambit connect` take several models. `ambit connect codex` writes one Codex
  profile for each model (Codex 0.134.0 or later reads them with `codex --profile`), and `ambit disconnect` never deletes a file that a link points to.

**Agents**

- An agent has a page with its owner, kind, tools, app connections, keys, the tools it used in the last 30 days, its
  last use and the history of its stop. The stop evidence file says what each summary row counts. Changing an
  agent's scope now narrows its keys first.

**The public front door and OAuth follow-ups**

- The front door gateway removes a client's own `x-ambit-*` routing headers, as the private gateway does.
- Device sign-in for `ambit key create` has a limit for each caller address, the new value `apiKeys.deviceSignIn`
  (default `true`) to turn it off, and shows the address that the command connected from.
- Refusal records of `ambit-auth` hold the status the person got, and console refusals hold the caller's address.

**Refusal logging**

- **Audit says why a call was refused**: `invalid-key`, `no-credentials`, `offboarded`, `agent-stopped`,
  `source-range`, `agent-scope`, `console-test`, `no-rule`, `unpriced-model` or `denied`, and for a Budget 429 which
  limit it hit. A call with a deleted key can be tied to the agent it probably belonged to.
- Refused sign-ins, console requests (`401`, `403`) and key requests are recorded with the reason and, when it is known,
  the person, in the new audit export file `refusals.csv` (delivery is best effort, like all audit records). The console refuses a person on the offboarding list, and refuses an ID
  token without `email_verified: true`, and records that refusal without a person (see the upgrade notes). The guard records masking and withheld results
  (never their data) in `guard-records.csv`.

**Tool approval**

- The approval of changed tools is on the server's page, in the Tools section. It shows every field the approval
  covers (description, title, input and output schema, annotations) and what changed since the last approval, and it
  approves what you read, not what is on the server at the click.
- The tool pin now keeps the exact value of a large integer, hides a tool name that a server lists twice with different
  definitions, keeps the earlier approval of a tool that the server does not list for a while, and keeps a per-person
  server pinned once a reader has read it.

**GitOps**

- A change to an existing object is made on the file in your configuration repository, so a merged change that Argo CD
  has not synced is not undone by the next pull request. Adding a server, an app or a model is refused when the
  repository already has its file. The install guide says how to protect the repository with the example `ambit
  validate` workflow (`deploy/argocd/ambit-validate-workflow.yaml`).

**Command-line tool**

- **`ambit upgrade`** is one step: it updates the CLI with the package manager that installed it (Homebrew, npm, Scoop,
  winget), asks first, and lets the new CLI upgrade the cluster. It keeps the Helm values that you set, and lists the
  sections of the upgrade guide that apply. `ambit upgrade -f values.yaml --reuse-values` changes one setting and
  keeps the rest. `ambit upgrade --local` upgrades a cluster made by `ambit local up`.
- **`ambit status`** prints, on one screen, the cluster, the versions, each workload, the settings and the counts of
  models, servers, rules and agents. `ambit local status` also shows Docker, the kind node and the host ports.
- **`ambit check`** prints the same summary before its checklist and warns when audit is off.
- **`ambit key create`** makes a personal key from the terminal; you confirm it on the console page `/cli`.

### Upgrade notes

Read [Upgrading](docs/upgrading.md), the sections marked 0.7.0. `ambit upgrade` lists them for you. In short:

- **Upgrade `ambit-crds` first, then `ambit`** (`ambit upgrade` does both in this order). The CRDs change: `Server`
  status gains `definition` in `tools` and `approvedTools` and the field `toolPinningRequired`, a `Model` price gains
  the cached input price, an `AccessRule` gains `spec.displayName`, and `ServerRequest` accepts the decision `Withdrawn`. With an old CRD the new fields are
  dropped and every tool approval is refused until the CRDs are upgraded.
- **Four API calls now need a version, and refuse a request without it** (this breaks a script that sends none):
  `PUT /api/access-rules/{name}`, `PUT /api/budgets/{name}` and `PATCH /api/agents/{name}` need `version` (read it from
  the rule, budget or agent API), and `POST /api/servers/{name}/approve-tools` needs `toolsVersion` (read it from
  `GET /api/servers` after you looked at the changed tools). A request without it gets 400, a request with an old one
  gets 409. A console tab that was open before the upgrade shows "Reload the page" once when you save in it.
  `approve-tools` approves only the changed or new tools whose definition the console shows; the others stay waiting.
  The answer is `{"approved": [...], "waiting": [...]}`, and it is 409 when nothing can be approved. A script must
  check `waiting` and read `toolsVersion` again before the next approval.
- **Other API changes.** The Audit searches for requests with an invalid key, MCP app requests, refusals and test
  presses answer 400 when a request gives `limit` or `offset` (before, they were ignored). `POST /auth/cli/start` no
  longer returns `verificationUrl`. An app's display name is limited to 100 characters (before, 200 bytes), and the
  same limit applies to a model or an MCP server request that sends an explicit object name with a display name.
  `ambit connect --dry-run` needs `--model`. `ambit install` and `ambit upgrade` ignore the `HELM_KUBE*` cluster
  variables and use the cluster of your kubeconfig.
- **Some tools need approval again, once**, on the Servers page, in two cases only. (1) A tool whose input or output
  schema has a plain integer that a 64-bit float cannot hold exactly (between 9007199254740993 and
  18446744073709551615, or down to -9223372036854775808). (2) A tool whose approval is still in the old form (made
  before 0.5.0) and that has a title, an output schema or annotations other than the defaults. In both cases the tool
  is hidden and refused until an admin approves it. Every other tool keeps its approval.
- **Per-person servers with a chosen reader hide their tools until a read succeeds.** Before you upgrade, look at the
  per-person servers that show "Tool pinning off" and have a reader. If that reader's account lists no tool of the
  server, users lose these tools after the upgrade. Choose a reader whose account sees the tools. A reader that cannot
  be used (the connection is broken, the account is offboarded, the server address changed) or whose read fails also
  leaves everyone without these tools, and `status.toolPinningRequired` stays set once it is on. The Servers page and
  the condition `ToolsRead` (reason `ReaderCannotRead` or `ReadFailed`) say so: connect the account again and choose
  it as the reader again, or choose another reader. A per-person server with no reader chosen and no successful read
  passes its tools without pinning, as before.
- **New status fields** on `Server`: `status.tools[].definition`, `status.approvedTools[].definition` and
  `status.toolPinningRequired`; `GET /api/servers` gives `toolChanges`, `toolsVersion` and `frontDoor`.
- **The console's port 8080 now admits only the private Gateway's pods** (new NetworkPolicy `ambit-console`). A pod or an
  ingress of your own that calls `ambit-console:8080` must go through the Gateway. The metrics port 8084 is now open
  to the cluster. With `evidence.enabled`, the new NetworkPolicy `ambit-otel-collector` admits the audit port (4317)
  only from Ambit's own pods: a pod of yours that sends records there needs one of their labels or a NetworkPolicy of
  your own. The Gateway writes the caller's address on the console route with the new policy
  `ambit-console-client-address`.
- **The console sign-in refuses an ID token without `email_verified: true`**, and records the refusal. A provider that
  sends no `email_verified` (Microsoft Entra ID) is refused until you set `config.insecureSkipEmailVerified: true` on
  its connector in `sso.connectors`. Set it only if the provider guarantees that an address belongs to the person who
  signs in. The console also refuses a person on the offboarding list, and refuses every sign-in except the bootstrap
  admin's when it cannot read that list.
- **GitOps mode: a change to an existing object needs its file in your configuration repository.** The console makes
  the change on that file; when the file is missing or conflicts with the change, it opens no pull request and says
  why. Commit the missing manifests before you rely on console edits.
- **Device sign-in (`ambit key create`) has a limit for each caller address** when the Gateway reports a public
  address; callers behind a private or shared address (a load balancer that replaces the address) share the global
  limit.
- **New Helm values, all optional:** `gateway.service.externalTrafficPolicy` (`Cluster` is the default and changes
  nothing; `Local`, for a LoadBalancer or NodePort Service, shows the real caller address on the private Gateway,
  reaches only nodes that run a Gateway pod (the load balancer must health-check the nodes), and also changes the
  address that the private MCP route checks against the source ranges of agent keys, so review those ranges first; any other value fails the
  render, and so does a wrong `frontDoor.service.externalTrafficPolicy`), `apiKeys.deviceSignIn` (default `true`) and
  `console.testCalls.enabled` (default `true`).
- **The example `ambit validate` workflow** in `deploy/argocd/ambit-validate-workflow.yaml` names the image tag
  `0.7.0`. If you copied it, raise the tag in your repository.
- **Audit and the evidence export get more.** The access log has new attributes (`ambit.refusal`, `ambit.limit`,
  `ambit.limit_group`, `ambit.key_prefix`, `ambit.console_test`), and `calls.csv` and the Audit CSV get new columns at
  the end (the old columns keep their place). The rules version shown in Audit changes once. In audit-only mode the
  new fixed fields leave less room (the limit is 64 attributes for each Gateway): an install that used nearly all of
  it gets the condition `AuditTooLarge` on its AccessRules and enforces the rules. Check the status of your
  AccessRules after the upgrade. A JSON-RPC error that an
  MCP server answers itself, and a tool call that the guard refuses, are now counted (as failed and as refused), so a
  count of failures or refusals can be higher after the upgrade.
- **With `evidence.enabled`, the console creates one more ClickHouse table**, `ambit_calls_daily_v3`, when it starts.
  It holds personal data (each person's email and key ID) for `evidence.retention` and counts from the day it is
  created. With an external ClickHouse the console user needs `CREATE TABLE`, `CREATE VIEW`, `ALTER`, `INSERT` and
  `SELECT`. `GET /api/usage` is deprecated and is removed in the next release: use `GET /api/usage/summary` and
  `GET /api/usage/breakdown`.
- **The test buttons add one admission policy**, `ambit-access-mode-writer`: only the controller may write the ConfigMap
  `ambit-access-mode`. A policy of your own that accepts Ambit keys by their label must refuse test keys.
- **A downgrade below 0.7.0 has not been tested.**

### Verify the image signature

With cosign 2.0 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.7.0 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

### Known limits and open issues

- **Tool approval limits.** The earlier approvals of tools that a server no longer lists are kept up to 2000 approvals or 256 KiB of stored names
  and fingerprints (fewer for long names). A server that lists and removes more tools than that can push the oldest
  approvals out, and such a tool then comes back as new. A tool that a server renames is always new,
  because its name is new. A tool whose definition is above 32 KiB waits until the server makes it shorter. A decimal
  number with 16 or more digits in a tool's schema can be read as two neighbouring numbers, so that tool stays hidden.
  An approval in the old form compares integers above 2^53 as floating-point numbers until it moves to the new form.
- **A per-person server with no reader chosen is not pinned**: its tools pass without approval.
- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests
  from an MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a
  server on the front door needs the written acknowledgment.
- **Audit is off by default, and delivery of records is best effort** (a record can be dropped). A connection refused
  before any HTTP request (no PROXY protocol header, a wrong TLS name) is not recorded.
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- OAuth: the person is identified by the email address, so an identity provider that gives an old address to a new
  person gives that person the old person's grants (#405). When the **same** client signs in twice in one browser, the second sign-in makes the first fail (#404). Hydra's clean-up leaves two tables that grow by a few MB a day at 1,000 sign-ins a day (#435). To
  roll back Hydra, restore the database backup (#437). Hydra's admin API trusts pod labels only (#402), the same
  browser may be able to send again an approval or denial after a restart of the bundled Valkey (#403, #421), and the
  authorization request is not compared with the first request after sign-in (#420).
- Access mode: when a switch from enforce to audit-only waits for the access log and a rule edit at that moment makes the
  audit fields too large, authorization may be relaxed for a short time before Ambit falls back to enforcing (#446).
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session
  ends; its tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public
  gateway (#410).
- The guard: a card number written as a JSON number with a decimal point or an exponent and above 2^53 can reach the
  guard already rounded by the gateway (#385). Injection records of `resources/read` and `prompts/get` have no call ID
  (#386), and the evidence export does not include injection records yet (#384).
- A removed MCP app is not recorded when the controller was not running at the moment of the deletion (#376).
- **Google presets: Google's MCP servers refuse tokens of an OAuth client that is not marked "Use this client for an
  AI-powered agent"** (Google Auth Platform, Clients). Mark your client, and enable both the product's API and its MCP
  API in the same Google Cloud project. See [MCP servers and apps](docs/presets.md).
- winget and Scoop are not available until the maintainers set them up; the release then skips them with a notice. On
  Windows, use `install.ps1` or npm.
- The Databricks and PagerDuty presets were not verified again and are not offered in the console (#244).

### All changes


- Controller: the offboarding policy is applied first in every pass, and it no longer waits for the access log. When the access log's base cannot be read, when its policy cannot be written, or when its step fails in audit-only mode, people who were offboarded are still refused in the same pass.
- Audit-only mode: a 429 that a model provider answered is counted as a failed call, as in enforce mode, and no longer as "Refused for real". Only a 429 from the gateway's own limit (a Budget, or its rate-limit error) is refused. The counts of Audit, Usage and the Overview now agree between the two modes.
- MCP server approval: an approval now takes the request first and creates the `Server` (or opens the GitOps pull request) second. A deny or a withdrawal at the same moment can no longer leave a `Server` while the request says Denied or Withdrawn. If the create fails, the request goes back to waiting.
- GitOps mode: approving a server request, or adding a server directly, is refused when `servers/<name>.yaml` is already on the base branch, so a merged manifest that Argo CD has not applied yet is not replaced.
- **Chart: `frontDoor.service.externalTrafficPolicy` is checked.** Only `Cluster` or `Local` is allowed; any other value (for example `local`) now fails the render. The default (`Local`) does not change.
- **New Helm value `gateway.service.externalTrafficPolicy` (public API).** `Cluster` (default, nothing changes) or `Local`; any other value fails the render. With `Local` the private Gateway sees the real address of callers that reach it by a public address, so the console's device sign-in page shows it and the per-address limit of `ambit key create` counts each address on its own. Callers on private addresses (an office network, a VPN) still share one address view. `Local` also changes the address that the private MCP route checks against the source ranges of agent keys, so review those ranges first. Traffic then reaches only nodes that run a Gateway pod, and the load balancer must health-check the nodes. See "Keep the callers' addresses" in the install guide.
- **Audit says why the gateway refused a call (#564).** Each refused call now has a reason code in the access log (`ambit.refusal`): `invalid-key`, `no-credentials`, `offboarded`, `agent-stopped`, `source-range`, `agent-scope`, `console-test`, `no-rule`, `unpriced-model` or `denied`. The Audit call panel shows it as "Why refused", the new **Reason refused** filter (API: `refusal=`) searches it, and Audit, Usage, the Overview and the evidence export count these calls as refused in the same way, also when an MCP refusal comes back as HTTP 200. The public front door writes the same codes.
- **A Budget 429 names the limit it hit.** The access log has `ambit.limit` (`group` or `user`, `requests` or `dollars`, `minute` or `day`) and `ambit.limit_group`; the call panel shows "Which limit".
- **A call with a deleted key can be tied to its agent.** The access log keeps the first 10 characters of an invalid key (`ambit.key_prefix`), and an agent stop remembers the prefixes of the keys it deletes. Audit shows the agent (`keyAgent`) on such calls; `ambit.agent` still holds only what the gateway verified. The CSV and `calls.csv` get the columns `refusal`, `limit`, `limit_group`, `key_prefix` and `key_agent` at the end. See [Why a call was refused](docs/audit.md#why-a-call-was-refused).
- **Audit: refusals by `ambit-guard` are counted as refused, with the guard's reason.** A tool call that breaks an argument limit, names an unknown tool or a tool that changed after approval was shown as **Failed** in Audit (agentgateway v1.7.0 answers it with HTTP 200 and the text `mcp: mcpGuardrails rejected: <reason>`). It now counts as **refused** in Audit, Usage, the Overview and the evidence export, with the guard's reason on the call. A result that the injection guard refused (a rule matched, too many matches, hidden characters) also counts as **refused** (the guard now answers with agentgateway's permission-denied code `-32001`; it was `-32603`); a result the guard could not check (not a JSON object, masking failed, colliding keys, a failed webhook) counts as **failed**. **A JSON-RPC error that an MCP server answers itself now counts as failed in Audit, Usage, the Overview and the export** (it counted as OK before), so a failure count can be higher after the upgrade; the call shows `MCP error <code>`. A `tools/call` the guard cannot read is refused as before and now leaves a line in the guard's log.
- **Audit: masking and withheld results are recorded (public API).** With `evidence.enabled`, the guard writes a record into `otel_logs` each time it masks personal data in a result (`ambit.kind = 'masking'`: `mcp.target`, `gen_ai.tool.name`, `ambit.masking.method`, `ambit.masking.count`, `jwt.email`, `ambit.key_id`, `ambit.call_id`) and each time it withholds a result (`ambit.kind = 'withheld'`: the same fields, with `ambit.withheld.method` and `ambit.withheld.reason`, one of `not-json-object`, `hidden-characters`, `masking-failed`, `keys-collide`, `injection-rejected`, `injection-too-many`, `injection-webhook-failed`). A record never holds the data or the text of the result. `GET /api/audit` adds `masking` (`count`) and `withheld` (`reason`) to a call; the Audit page shows **masked** and **withheld** tags, the call panel says how many places and why, and **Export CSV** on the Audit page adds the columns `masked_places` and `withheld_reason` after `call_id`. The records are best effort, like the compression and injection records, and they are in the audit export as `guard-records.csv`.
- **Docs and `ambit check`: what Audit does not record.** The Audit, concepts, install, front door and compliance pages now say that audit is off by default, that delivery of records is best effort (a record can be dropped), and that a connection refused before any HTTP request (no PROXY protocol header, a wrong TLS name) is not recorded. `ambit check` warns when `evidence.enabled` is false.
- The console sign-in now refuses an ID token that does not say `email_verified: true`, and records the refusal (area `console-sign-in`, reason `email-unverified`, no person). A provider that sends no `email_verified` (Microsoft Entra ID) is refused until you set `config.insecureSkipEmailVerified: true` on its Dex connector in `sso.connectors`; that makes Dex say "verified" for every address, so set it only if the provider guarantees that an address belongs to the person who signs in.
- Every refused request is now recorded with the person and the reason: refused sign-ins, consents, token requests and rate limits of hosted agents (`ambit-auth`), console API requests answered with `401` or `403`, refused `ambit key create` sign-ins, and keys or agents that the console would not make. The **Audit** page has a new search mode, **Refused sign-ins and console requests**; the audit evidence export has a new file, `refusals.csv`. `ambit-auth` has a new alert, `AmbitAuthAuditSendFailed`, and sends records when `evidence.enabled` is true.
- The console sign-in now refuses a person on the offboarding list (the person gets no session), and refuses everybody except the bootstrap admin when the list cannot be read. Each refusal is recorded (area `console-sign-in`) with the person. Offboarding already ended the person's console sessions; now they cannot sign in again until your identity provider reactivates them.
- `ambit local down` no longer fails when Docker has already removed the cluster's node container: a cluster that is gone after a failed delete counts as deleted (#636).
- Budgets: a Budget whose limits the gateway cannot take is shown with `Ready` false and the reason `TooManyLimits`, and in the Overview's "Needs you" list. The oldest Budgets are enforced first, so a new Budget never takes the limits of an older one.
- The console has a new left menu. A narrow rail with four sections (Govern, Evidence, You, Settings) sits next to a list
  of the pages of one section; the section of the current page is always the one shown. Every page has an icon, and a
  section shows a dot when something waits for you (a server request) or needs attention (an access rule that is not
  applied, a degraded model or server). The account (name, role, color mode, Sign out) and a new Help menu (documentation,
  website, GitHub, report an issue, release notes and the installed version) are at the bottom of the rail. The menu order is
  now Models, Access rules, MCP servers, like the Overview cards. The two Keys pages are called "My keys" and "All keys",
  and the Settings page "Evidence" is called "Evidence export". The counts next to Models, Access rules and MCP servers are gone.
- You can change the width of the console panels: drag the edge of the page list (or use the arrow keys on it), double click
  to reset; drag it below its minimum, or use the button, to collapse it to the rail. The right column of the Access rules
  and MCP servers pages resizes the same way. Both widths and the collapsed state are remembered in the browser.
- The console works on tablets and phones. From 768 to 1279 pixels the menu is a rail whose page lists open on click, tap or
  Enter, and the right column is a drawer over the list. Under 768 pixels a Menu button in the top bar opens the menu as a
  drawer, tables scroll inside themselves, and the page does not scroll sideways.
- `GET /api/config` of the console also returns `version`, the installed Ambit version.
- `ambit status` prints what your Ambit is and how it is set on one screen: the cluster, the versions, each workload, the settings (guard, audit, limits, front door, OAuth), the number of models, servers, access rules and agents, and a pointer to `ambit check` when something is wrong. It only reads. `ambit local status` does the same for the cluster that `ambit local up` made, and also shows Docker, the kind node and the host ports, with the command that fixes a stopped Docker or node. Both are short names for `ambit check --summary`; `ambit check` now prints the same summary before its checklist.
- `ambit upgrade` is now the one-step update: it looks for a newer release, updates the CLI with the package manager that installed it (Homebrew, npm, Scoop or winget; it prints the exact command for other installs), asks first, and lets the new CLI upgrade the cluster. The cluster step keeps the Helm values you set (`protection.enabled`, `limits.enabled`, `frontDoor.*`), so `-f` or `--reuse-values` is no longer required. `ambit update` is the same command.
- `ambit upgrade -f values.yaml --reuse-values` now works: the file goes on top of the stored values, so you can change one setting without resetting the others. `-f` alone still replaces all values.
- `ambit upgrade --local` upgrades the cluster that `ambit local up` made and keeps your settings; `ambit local up` still resets them. A release left pending by a stopped run is recovered automatically only on such a cluster.
- `ambit upgrade` and `ambit install` skip the production checklist when `console.url` is under `localtest.me`, as `ambit check` does.
- Helm now acts on the cluster of your kubeconfig and context only: the `HELM_KUBEAPISERVER`, `HELM_KUBETOKEN` and the other `HELM_KUBE*` cluster variables no longer send `ambit install` or `ambit upgrade` to a different cluster than the one the CLI shows.
- New command `ambit key create`: makes a personal key from the terminal, with the same scope and end date choices and rules as **Keys > Create key** in the console, and stores it in your keychain (or the key file) so that `ambit key print` and `ambit connect` use it at once. The key is printed only with `--show`. You confirm the request by typing a code on the new console page `/cli`. `--output json` is allowed for this command.
- `ambit connect` takes several models: repeat `--model` (the first is the default), or leave it out to use every model that your key may use, read from the gateway. opencode, Kilo Code and pi get all of them in their file; Claude Code, Hermes Agent and Codex get the default model (the first two read the list from the gateway; for Claude Code connect now sets `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY=1`). Running connect again adds or takes out models instead of refusing, and keeps a model you picked in the tool. `--dry-run` now needs `--model`. Also: `--force` replaces a Codex `model_providers.ambit` written with dotted keys or as an inline table (#490, #257).
- **Docs: which models a coding tool shows.** The coding tools guide now says which tools read the model list of `GET /v1/models` (Claude Code on request, Hermes Agent, Claude Desktop) and which need the model names in their settings (Codex, opencode, Kilo Code, pi, Cursor), with how each was checked. `GET /v1/models` lists only the models that the key or token may use under your access rules; this is now tested for a token and for a key, with two people who have different access.
- Console, My keys, **Connect a tool**: choose several models instead of one (all the models that you may use are on at first) and a **Default model**. The command and the settings of every tool match what `ambit connect` writes with several models: opencode, Kilo Code, pi and Cursor get every model, Claude Code and Hermes Agent get the default model (and read the list from the gateway), Codex gets the default model. The Claude Code settings now also set `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY` (#490).
- `ambit connect codex` with several models writes one Codex profile for each model: a file `~/.codex/<name>.config.toml` (or `$CODEX_HOME/<name>.config.toml`) next to `config.toml`, which `codex --profile <name>` reads (Codex 0.134.0 and later; an older Codex needs `codex -m <model id>`). `config.toml` keeps the default model. `<name>` is made from the model ID (`nvidia/nemotron-3-super-120b-a12b:free` gives `nvidia-nemotron-3-super-120b-a12b-free`). Run connect again to change the models: the files of models that you may not use any more are deleted, and files that you wrote stay. A file of the same name that you wrote is a conflict (`--force` replaces it and keeps a backup). `ambit disconnect codex` deletes the files that connect wrote. With one model nothing changes. The console's Codex tab shows the same files and the `codex --profile` commands. Model IDs with special characters are now escaped in the Codex files (#490, #547).
- `ambit disconnect` never deletes the file that a symbolic link points to, for every tool. When a file that it would delete is a link (for example a Codex profile file linked into your dotfiles folder), it leaves the link and the file and prints a `!` line that says so. A connect that stopped before it wrote its files is now undone by `ambit disconnect` (and finished by the next `ambit connect`) also when it changed a file that an earlier connect had written, and a `CODEX_HOME` that is a link to the folder of an earlier connect is treated as the same folder (#567).
- Model IDs with special characters are quoted for your shell in the copied `ambit connect` command and in the command that `ambit connect` prints: a word that starts with `=` (zsh), an apostrophe (PowerShell, fish), and a space. The console's Connect a tool section shows the command for the shell you pick. The Hermes `config.yaml` model is always a quoted string, also with a DEL character in the ID (#547).
- **Usage: a new summary table and two API endpoints.** With `evidence.enabled`, the console creates `ambit_calls_daily_v3` in ClickHouse (kept for `evidence.retention`, default one year). It counts every call per UTC day, kind (model request or tool call), person, key, agent, entrance, model, server, tool and outcome, with tokens (input, output and cached input) and request times. **It holds personal data: each person's email and the ID of the key they used.** There is no backfill: it counts from the day the console creates it. `GET /api/usage/summary` (totals, previous period, a daily series split by kind and by model, "counted since") and `GET /api/usage/breakdown?by=model|person|group|key|agent|ingress|server|tool` (top rows and "Other") take a period and the Audit filters, and export CSV with `format=csv`. For the same period and filter, their request and refused counts equal the Audit counts. `GET /api/usage` is deprecated and is removed in the next release. See [Usage](docs/usage.md) and [Offboarding](docs/offboarding.md#stored-usage-data-of-the-person) for how to delete one person's rows.
- **Usage: the page is rebuilt on the usage summary.** **Evidence → Usage** now shows six tiles (requests, tokens, estimated cost, refused, errors and average time) with the change from the previous period, a daily chart stacked by model, and the cards LLM by model, MCP tool calls (server and tool) and Who (person, group, key, agent and entrance). Choose 24 h, 7 d, 30 d or your own days; filter by group, person, model, MCP server, tool, outcome, key (picked by name), agent and entrance. The period, filters and tabs are in the address, every table downloads as CSV, and every row and tile links to Audit with the same filters. A model without a price is marked **no price** and is never counted as `$0`. The page says from which day it counts, and that each person's email and key ID are kept for the evidence retention. Until the summary table exists, the page shows the old table of requests per group and day. See [Usage](docs/usage.md) and the [console guide](docs/console.md#the-usage-page).
- The console has a new Overview page. At the top, **Needs you** lists what needs you, one line for each kind of problem with a
  severity word (Fails now, Waits for you, Stops soon, Near limit) and one button; a calm day is one line, "Nothing needs you".
  Below it are a chart of the calls of the last 7 days (LLM and MCP tool calls, estimated cost, failed calls) and six cards
  with one status word each: Health, Models, MCP servers, Refusals and guard, Agents and keys, and Budgets. It now also shows what
  it missed before: a model or MCP server that is not ready, a part of Ambit that does not answer, agent and service account
  key problems, models and apps that were not added completely, and the server requests that wait for approvers. A new
  install sees a setup list instead of "Nothing". A person who is not an admin sees their own models, tools, connections,
  keys and agents. The menu badges and the Overview read the same list, so their counts are equal.
- `GET /api/audit` has a new filter, `guard=any`: only the calls the prompt guard acted on (rejected, would have rejected in
  audit-only mode, or masked). The Overview uses it for its count of guard findings.
- Console: every create form (models, MCP server requests, service accounts, agents, keys) takes a name with any characters, such as `z-ai/glm-5.3` or `Zürich team`. The console makes the Kubernetes name from it (`z-ai-glm-5-3`), shows it before you save ("Saved as ..."), and adds a short code when that name is already used. The name you typed is the one the console shows; `kubectl` and the CLI use the Kubernetes name.
- Console: every mistake in a create form is shown next to its field with the reason, the button says what is still to do, and an error from the server (for example a rejected image or a name that is not allowed) is shown in plain words in the form instead of being lost.
- Console: a model and an MCP server each have a page (`/models/<name>`, `/servers/<name>`) and a quick look. A row click opens the quick look on the right, the name opens the page, and the quick look is the top of the page. Arrow keys, Enter and Esc work on the rows, and one Back closes the quick look.
- Console: the model page has who can use the model, its price and budgets, and a test call to copy with the name that clients send. Edit price, Change key and Delete moved from the list to the page. The list shows the reason when a model is Degraded.
- Console: the MCP server page has how the server runs, who can use it, each tool with its state, a test call to copy and the history of the request. The expanding row is gone. `GET /api/servers` gives `frontDoor` for each server.
- On **Audit**, each call is now one line. Click a call to open a **call panel** with everything about it: who made it (a person, a service account, or an agent with its owner then and now), what it was called with, the entrance, the server or model (as links to their pages), the outcome and the reason, the audit-only verdict and the rules version, the guard results, the tokens and the call ID. The call ID is in the address (`?call=`), so you can send a link to one call.
- The Audit API has a new filter `call=<call ID>`: it returns that one call, or no call.
- The model page and the MCP server page have a **Recent use** section (admins): the calls, tokens and estimated cost of a model for the last 7 days, or the calls of a server and the calls per tool. **Open in Audit** opens Audit with the same filter and the same days, so the numbers match. Without an audit trail the section says "Not known: the console has no audit trail."
- **Console: an agent has a page and a quick look.** In **You → Agents**, a click on a row opens a quick look on the right, and the agent's name opens its page (`/agents/<name>`). The page has the facts (owner, kind, declared platform, who it calls as), the tools it may use, the apps with the owner's sign-in, the keys, the tools used, the history of its stop, and a danger zone. **Change** (tools, name, declared platform) and **Delete agent** moved from the list to the page, and a new agent opens its page at the keys. The stop evidence link is on the page.
- **Agents: last use and tools used.** The Agents list shows each agent's newest call, and the agent's page shows the tools it used in the last 30 days with the number of calls, and how many tool calls policy refused. Without an audit trail the last use comes from the agent's keys, and the page says so. New endpoint `GET /api/usage/agents` (experimental, with the agent API): the owner reads their own agents, admins read every agent. It needs the audit trail (ClickHouse).
- **Agent stop evidence: each summary row says what it counts (#461).** `summary.csv` in `agent-stop.zip` has a new column `note`. An empty `first_refused_call_seconds_from_request` now says that a call with a key that was already deleted is not counted (it is logged without the agent's name), so an empty cell is not read as "no call was refused". The row "reported as not confirmed after 60 s" in `timeline.csv` is written only when that report was made.
- **Console: an agent's service account in an access rule links to the agent.** In the access rule panel, under "People", the account `<name>@svc.ambit.internal` of an itself-mode agent opens the agent's page. Other accounts and people are text.
- Console: if a web address holds something that is not a key ID (for example a pasted key) in `/keys/<value>` or `?key=<value>`, the console now replaces the address with `/keys` and a short message. The value does not stay in the address bar or in the Back history.
- Console: a key has a page (`/keys/<key ID>`) with its facts, the steps to connect a tool and Revoke in the danger zone. **My keys** is a table; old `?key=` links go to the page. The address never holds a key.
- Console: **Settings → All keys** shows the settings in words, a table with kind and notes (Stops soon, Not used for N days), search by key name, filters by kind, status and owner, and a quick look of one key with its own history and Revoke.
- Console: the History of keys is a readable table with plain-word actions, who did it and why (the console says "Ambit (automatic)" and the reason when it deletes a key), filters by action and owner, and pages of 50. A key made by `ambit key create` shows the sign-in steps and "Forwarded for (not verified)". `GET /api/admin/key-events` gives `keyName` and `keyPrefix` for each event, and `cleanup-delete` says `because=inactivity` or `because=end-date`.
- Console: **Settings → Service accounts** is a table, and each account has a page (`/settings/service-accounts/<name>`) with its facts, warnings, keys, history and Delete. The page warns when the account's group was last seen at a sign-in 30 days ago or more. `GET /api/admin/service-accounts` gives `groupSeen` for each account.
- Console: an access rule's New and Edit forms are full-width pages (`/access-rules/new` and `/access-rules/<name>/edit`) instead of the narrow side panel. Cancel and Save return to the list with the same filter and the rule selected. The old `?edit=` address still works. In the rule's panel, model and MCP server names are links to their pages, and "New rule with this model" on a model page opens the new rule with that model chosen.
- Console: Tab no longer leaves a drawer when focus is on a heading that is not a tab stop.
- Console: the form to add an app (a custom app and an app from a preset) has one name field, like the other create forms: the name people see, with any characters. The form shows the Kubernetes name it makes from it, shows each mistake next to its field with the reason, and the button says what is still to do. The name of an app from a preset is now made from its display name (before: the preset's ID).
- An admin can add an MCP server directly, with no request and no second person: `POST /api/servers` takes the same fields as a server request and creates the server at once. Audit records it as `added`, with no approval, and a person who is not an admin is refused and recorded (`add-refused`). Requests from anyone else keep the two-person rule: nobody, an admin included, approves their own request. The page for this follows in a later change.
- The person who made a request can withdraw it while it waits: `POST /api/server-requests/{name}/withdraw`. The request stays as the record with the decision `Withdrawn`, and Audit records `withdrawn`. Upgrade the `ambit-crds` chart for this: the old `ServerRequest` definition does not accept the new decision.
- `GET /api/server-requests/approvers` lists the other approvers and admins who signed in in the last 90 days, so a request form can warn when nobody else could decide.
- The MCP servers page has a page for adding servers, `/servers/new`, instead of a form in the right column. An admin chooses **Add server**: the server is added at once, and Audit records that the admin added it, with no approval. Everyone else chooses **Request a server**, and another approver decides, as before. An admin can still choose to ask. The right column keeps the queue of requests that wait for an approver and the quick look of a server.
- The request form warns before it sends when no other approver or admin is known. Ambit counts only people who signed in to the console in the last 90 days, and the warning says so. An admin can then add the server directly.
- The person who asked can **Withdraw** a waiting request, from the queue or from the form page. In **Decisions**, the name of a request links to the server's History when the server exists.
- Quick start step 4 shows the console way first (Add server, New rule, **Test this server**), with the kubectl commands under "Or with kubectl". Long lines in its code blocks are broken so that nothing is cut off.
- A server cannot be named `new`: its page, `/servers/new`, is the page that adds a server. A display name "New" is saved as `new-` and four letters or digits.
- **Call a tool** on the MCP server page now says "Refused" when the gateway does not let you use the tool (the real gateway answers HTTP 400, which the console showed as "Failed"). A tool that says a required argument is missing (the test sends none; the Time server's `get_current_time` does this) is shown as "Reached <tool>. It needs arguments that the test does not send." and no longer as a failure. The test-button sections of the model and server pages have screenshots in the console guide and the quick start (#484).
- Audit and Usage: the filter `ingress=private` now finds the calls on the private path. They log no entrance, and the filter compared with the word only, so it found no call. The Usage page's Entrance tab counts them in one "private" row, with the Filter button and the Audit link.
- **Models: an optional price for cached input tokens.** `spec.price.cachedInputPerMillionTokens` (dollars per million tokens, same format as the other prices) prices the input tokens that the provider served from its cache. The Usage cost estimate uses it; without it every input token stays at the input price, so nothing changes for a Model that does not set it. Spending limits do not use it. The console has the field in the price form of a model, and `PUT /api/models/{name}/price` takes `cachedInputPerMillionTokens` (left out: the Model keeps its cached price; empty: the Model has none).
- Audit call panel: a call that has no call ID (a model request, a refused call, a call from before 0.5.0) is named by its time to the nanosecond, and the panel shows that time instead of "no call ID". Two calls in the same millisecond are told apart. If two calls have exactly the same time, the panel shows both.
- Evidence export: the audit export (`audit.zip`) has a new file, `guard-records.csv`, with the guard's masking and withheld records: time, call ID, kind (`masking` or `withheld`), caller, key ID, server, tool, method, how many places were masked, why the result was withheld, and groups. It never holds the masked data or the result. It follows the same period and `email` filter as `compression.csv`, counts in `evidence.exports.maxRows`, and is named in `manifest.json`.
- Console Overview: "Show all" in the Needs-you strip moves keyboard focus to the first new line and says that all lines are shown. "Open Usage" opens the Usage page on the last 7 days, the same period as the chart, so the totals agree. The Refusals card says which 7-day figures make it "Check" and shows no status word when the usage summary could not be read. Loading and error states of the cards are the same as on the model and MCP server pages.
- Recent use (model page and MCP server page): the tool rows and the total of an MCP server come from one moment (the page reads the summary before and after the rows, and again when a call came in between), a page left open past midnight UTC reads the new 7 days, and a missing usage table shows "Not known: the usage summary is not ready yet." instead of the API's error text.
- **Usage: filter by how the caller was identified and by declared platform.** The Usage page and `GET /api/usage/summary` and `GET /api/usage/breakdown` take `identity` (`key`, `service-account` or `jwt`) and `platform_declared`, with the same values and checks as in Audit. The page has them as the filters **Called with** and **Platform**, and its Audit links carry them. The summary table is now `ambit_calls_daily_v3` (one more column); it counts from the day the console creates it.
- Agents: the last use of an agent starts at its creation time, and its tool counts start on the day after, so a deleted agent with the same name no longer adds its calls to a new agent. A usage read that fails now shows an error instead of a page without the "counted since" note; the agent's page still shows the last use of its keys with a Retry button.
- Agent page: leaving the page while a key is being made asks first (the key's secret would be lost). An agent that was deleted stays marked as deleted when a later read fails. On a phone, an old `/agents?agent=<name>` address opens the agent's page.
- Change agent: a change made elsewhere no longer replaces what you typed; the page says so and offers "Start again from the agent as it is now". A save that you cancelled no longer takes you back to the agent page after you went somewhere else.
- Agents list: the last use of an agent compares times from different time zones as moments, not as text.
- MCP server requests: while an approver is approving a request, the list says "Being approved by <person>" and does not offer Approve, Deny or Withdraw (the click used to fail with a 409).
- MCP server requests: when the answer to the creation of the server or of its pull request is lost, the console looks the object up again before it gives the request back. A deny can no longer succeed beside a server that was created.
- GitOps: a pull request that adds or changes one file is made from one commit of the base branch (the file and the branch no longer come from two reads), and its branch name has a finer time stamp, so a retry in the same second no longer fails with a duplicate branch.
- Console lists: the rows of a list are one Tab stop. The Up and Down keys move between the rows, and Space or Enter opens the quick look. A screen reader says what Enter does on a row. When you close a quick look with the browser's Back button while the focus is inside it, the focus returns to the row.
- MCP server page: when protection is off, a grant with limits on the arguments is shown as "not applied", because the controller does not apply it.
- Console forms: a mouse click on "Create" no longer misses the button when an empty Name field has the focus (the "Give a name." message used to move the button before the mouse was released).
- Console forms: an answer from the server that arrives after you corrected the field is no longer shown at the corrected value.
- Add model: the console now checks the Azure resource name (lowercase letters, digits and dashes, 2 to 64 characters) and shows the reason at that field. A mistake in the AWS secret access key or the AWS session token is shown at its own field, not at the access key ID.
- Apps API: an app's display name is limited to 100 characters, counted as characters, like every other name in the console (it was 200 bytes). The same limit applies to an MCP server request or a model that sends an explicit object name together with a display name.
- Agents: a person's agent gets the same readable name as other objects (Zürich becomes `zurich`, not `z-rich`). The new itself-mode form no longer promises the name `stops@svc.ambit.internal`: the console always adds a suffix to the reserved names `stops` and `stops-ack`.
- Connect a tool: when the list of models you may use shrinks to one while the default model list has the focus, the focus moves to the model list instead of the page.
- The **Audit** page has a new search mode, **Console test presses**. It lists the presses of the test buttons on the server and model pages, including the presses the console refused before it made a key. The first press of a server test button no longer reports a refusal when the gateway had only not loaded the test key yet, and a reply that is cut off is reported as a failure. The check that every model object carries the test-key clause now reads all models of the namespace, so an old Ambit model object that the controller no longer wants is checked too.
- The Audit searches for requests with an invalid key, MCP app requests, refusals and test presses now answer `400` when a request gives `limit` or `offset`; before, the two were ignored.
- In GitOps mode, a change to an existing object (a model price, a budget, an access rule, an app binding) is now made on the file in your configuration repository, not on the live object, so a change that is merged and not yet synced by Argo CD is no longer undone by the next pull request from the console. When the file and the change conflict, or the repository has no file for the object, the console opens no pull request and says why.
- After Esc closes a quick look, focus no longer jumps back to the row when you moved it to another control in the meantime, and Esc works again when the browser's Back leaves the same quick look open.
- The access rule and budget edit forms now send the version of the object that the form was opened on (its identity and the generation of its spec). When the object has changed since (a synced change, another person's save, or it was deleted and made again), saving is refused with a message to reload the page, in Direct and in GitOps mode; before, the form wrote back the old values of the fields that you had not touched. **API change:** `PUT /api/access-rules/{name}` and `PUT /api/budgets/{name}` now require `version` in the body, the `version` that `GET /api/access-rules`, `GET /api/access-rules/{name}` and `GET /api/budgets` return. A script reads the object first and sends its version; a request without it gets 400, a request with an old one gets 409. Both refusals are recorded (reasons `version-missing` and `stale-form`). A save that Kubernetes refuses because the object changed while it was being saved now answers 409 (reason `write-conflict`) instead of 500.
- The install guide now says how to protect the configuration repository in GitOps mode: require an approval and the check `ambit validate`, and make the check run on the merge result (merge queue, or "require branches to be up to date"), because two valid changes can merge into an object the cluster refuses. `deploy/argocd/ambit-validate-workflow.yaml` is a GitHub Actions workflow for that check.
- Approving changed tools now approves the tool definitions that the admin read, not those that are on the server at the click. The Servers page sends the version of the tool list that it shows (`toolsVersion` in `GET /api/servers`) with `POST /api/servers/{name}/approve-tools`. If a tool changed after the page was read, the approval is refused with 409 and a message to reload; a request without `toolsVersion` gets 400. Both refusals are recorded in the tool approval audit records.
- The agent edit form and the app connections of an agent now send the version of the agent that the page was opened on. When the agent has changed since (another tab, another person; a rename too), saving is refused with a message to reload the page, and nothing is changed; before, the form wrote back its old values. The ticks of the app connections of an agent are dropped when the agent changes, so an old draft cannot be saved. The warning "This agent was changed elsewhere" no longer offers to replace those changes. **API change:** `PATCH /api/agents/{name}` now requires `version` in the body, the `version` that `GET /api/agents` and `GET /api/agents/{name}` return. A request without it gets 400, a request with an old one gets 409. Both refusals are recorded (reasons `version-missing` and `stale-form`). The same request sent again after a 503 ("the change is saved but a key still has the old scope") is not refused: it changes nothing now, and it finishes the keys.
- The approval of changed MCP server tools is on the server's page, in the Tools section, and shows every field that the approval covers (description, title, input and output schema, annotations) and what changed since the last approval. The quick look links to it, and **List tools** says when read-only tools wait for approval. If the server changes the tools again after the page showed them, the button is off until the page shows the new definitions. New field `definition` in `status.tools[]` and `status.approvedTools[]` of a `Server` (upgrade the CRD chart with the controller); `GET /api/servers` gives `toolChanges`. See [Upgrading](docs/upgrading.md).
- Tool pinning now sees every digit of a large integer in a tool's schema. Before, an integer that a 64-bit float cannot hold (such as `1234567890123456789`) was rounded, so a change of it was not seen. A tool whose schema has such an integer (a plain integer from -9223372036854775808 to 18446744073709551615 that a 64-bit float does not hold) needs approval again once, on the Servers page; no other tool changes. The guard also reads annotation keys by their exact names, as the controller and the clients do; no pin changes for this. See [Upgrading](docs/upgrading.md).
- Changing an agent's scope so that it takes tools away now narrows each key first, to what the key already allows and the new scope allows, and never lowers a key's revision. A key is never wider than the saved scope as long as every writer of agent records and keys runs in the console under its lock in the leader's term, as all of them do today. If the agent's record changed meanwhile, the save is still refused (409) and the keys are at most narrower than the record.
- A tool name that an MCP server lists twice with different definitions is hidden (it cannot be approved and the gateway refuses it); the Server says why in the condition `ToolsRead=False`, reason `DuplicateToolName`. A name listed twice with the same definition counts once. See [Upgrading](docs/upgrading.md).
- A tool approved before 0.5.0 that has a title, an output schema or annotations other than the defaults now needs approval once after the upgrade, with those fields marked as changed (before, they were taken over as approved without being shown). An approval now keeps the earlier approval of a tool that the server does not list at that moment, so the tool comes back as changed, with what changed since its approval. See [Upgrading](docs/upgrading.md). A tool that waits because its definition is not shown keeps its approval.
- An approval keeps the earlier approvals of tools that the server does not list for much longer: up to 2000 (before, 200), within a size limit counted as stored, with their definitions kept while there is room. A tool that comes back after a long list of other tools shows as changed, not as new. When an approval lets old approvals go because of the limit, the Servers page says how many. The size budget of tool definitions now counts the stored size (a definition full of "<" no longer makes the status too large to store). See [Upgrading](docs/upgrading.md).
- A per-person server that a reader has read once now stays pinned: a later read that lists nothing, fails, or gives another reason hides the tools without an approval instead of letting them pass. `Server` status gains `toolPinningRequired`. See [Upgrading](docs/upgrading.md).
- Approval of a per-person server's tools now starts when an admin chooses a reader for it, not at the first successful read. Until a read succeeds its tools are hidden and calls are refused; if the chosen reader cannot be used (broken connection, offboarded account, changed server URL) or the vendor fails the read, the Servers page says why and what to do (connect the account again and choose it as the reader again, or choose another reader), and `ToolsRead` has the reason `ReaderCannotRead` or `ReadFailed`. A server with no chosen reader is unchanged. See [Upgrading](docs/upgrading.md).
- The console now answers the controller's read of a per-person server's tools within 10 seconds (before, the renewal of the reader's token and the read could take up to 15 seconds each); a read that takes longer counts as failed (`ReadFailed`).
- The `ToolsPinned` condition of a server now lists at most 50 changed tool names (each cut to 100 bytes), then how many more. Before, a server with about 1000 changed tools made the message longer than the 32768 characters that a condition allows, and every status write of that server was refused.
- The public front door gateway, and the private gateway when `llm.enabled` is false, now remove a client's own `x-ambit-route`, `x-ambit-route-reason`, `x-ambit-config` and `x-ambit-classifier-*` request headers, as the private gateway with `llm.enabled` already did. Only `ambit-router` sets these headers, and the audit record of a call reads them.
- Audit searches all calls without an email: press Search with no filter to list every call of the period, newest first,
  100 to a page, with the total, Previous and Next. New filters: model, MCP server, tool, outcome (OK, refused by
  policy, failed), key, service accounts (and personal or agent keys, or sign-in tokens), next to email, agent,
  declared platform and entrance; entrance no longer needs another filter. A key is picked by its name from a list; the
  address and the API hold the key ID, and a key pasted into any field or link is refused and never sent. The whole search is in the page
  address, so it can be shared and Back works. Export CSV holds every page of the current filters (up to 10,000
  calls) and has a `call_id` column. `GET /api/audit` takes `model`, `server`, `tool`, `outcome`, `key`, `identity`,
  `protocol`, `limit` and `offset`, and answers with `total` and the `callId` of each call. See the new Audit page in the docs.
- **Evidence: the collector takes records from Ambit's own pods only.** With `evidence.enabled`, a new NetworkPolicy `ambit-otel-collector` admits the OTLP port (4317) only from the gateways' pods, `ambit-guard`, `ambit-controller`, `ambit-console` and `ambit-auth`; the metrics and health ports stay open. A pod of yours that sends records to the audit trail needs one of these labels or a NetworkPolicy that admits it. See [Compliance](docs/compliance.md#limits).
- The MCP server page has **List tools** and **Call a tool** buttons. Each press makes a key that lives at most 5 minutes, uses it once for one tool (a tool the server marks as read-only, no arguments) and deletes it. The gateway applies the person's own access, so a refusal is shown as a refusal. Each press is in Audit; calls made this way have the attribute `ambit.console_test`, a "console test" tag in Audit, and a `console_test` column in the evidence export. New chart value `console.testCalls.enabled` (default `true`); new admission policy `ambit-access-mode-writer` (only the controller writes the ConfigMap `ambit-access-mode`). A policy of your own that accepts keys by their label must refuse keys with `consoleTest` (see [Console test keys](docs/api-keys.md#console-test-keys)) (#484).
- The model page has a **Send test call** button. The console makes a key that works only for this model and lives 5 minutes at most, waits until the gateway has loaded it (a probe on the Codex model-list route that no limit counts), sends one small chat call once, deletes the key and shows the answer. A refusal is shown as a refusal. The controller adds the test-key rule to every model object, and a router line or a fallback copy refuses test keys; it publishes `consoleTestLLM` in the ConfigMap `ambit-access-mode` when that is in force, and the button stays off until then. The button is shown only when the LLM route is on (`llm.enabled`) and has a host name (`llm.host`). The LLM route accepts a test key on `/v1/chat/completions` only. `/api/config` has a new field `testModels`; the endpoint `POST /api/test/model/{name}/call` is internal and unstable (#484).
- `ambit key create`: the console page where you confirm the command now shows the address that the command connected from, as the Gateway saw it, and the key history keeps it (`from`). It was the Gateway's own address before. When the address is private, loopback, link-local or shared, the page says that a node or a load balancer may have put its own address in place of the caller's, so that the address does not show who started the command.
- The console's main port (8080) now admits the private Gateway's pods only (new NetworkPolicy `ambit-console`; the policies of the token broker and of the internal API no longer open it). A pod of your own that called the console on port 8080 directly must now go through the Gateway. Port 8084 (metrics) is open to the cluster; with the quick start's settings (no OAuth) it was closed before when the token broker's policy selected the console.
- New value `apiKeys.deviceSignIn` (default `true`). With `false` the console refuses the sign-in of commands (`ambit key create`) and records the refusal (`device-sign-in-off`); keys made in the console keep working.
- `ambit key create`: with an `http://` console address the command connects only to a loopback address and never through a proxy. Text from the console is printed without control characters. The key name limit counts characters, not bytes.
- Console: the answer to `POST /auth/cli/start` no longer has the field `verificationUrl`. The start limit is now 2 a second (a burst of 20), with at most 1000 open requests.
- Console, GitOps mode: a pull request from a fork whose branch name starts with `ambit/` no longer counts as one of the console's pull requests, so it cannot block a name or be taken for a pending change.
- In GitOps mode, adding an app from a preset or adding a model now answers 409 when the repository already has a file for it on its base branch (merged and not yet applied by Argo CD), instead of opening a pull request that would replace the file. Nothing is written in that case; the key that the console made for the model or the app is removed. Sending the same operation again after its pull request exists still returns that pull request.
- Console, direct mode: when a model add loses its name and the console removes its key Secret at the same moment another model starts to use that Secret, the Secret is put back with its key, instead of leaving that model without a key.
- Console, GitOps mode: when two people add an access rule or a model of the same name in the same moment, only the older pull request stays open; the newer one is closed and its caller gets 409 (or the next free name, when the name was made from a display name). A key Secret is no longer removed when another model already uses it, and a model add that is sent again after its pull request was closed keeps its name. In direct mode, a retry with a new derived name is checked again for an identical grant. A model add that loses its name in GitOps mode removes its own key Secret (also one left by an earlier try of the same operation), unless the winning pull request's model names that Secret. An operation ID like `r1759300000` (the ending of a moved branch) is refused with 400.
- Console: when two admins add something with the same name at the same moment, the console now uses the next free name for the second one (models, access rules and server requests made from a display name), instead of answering 409 or leaving two waiting requests for one server name (the request that lost is withdrawn). A name typed by the caller is still refused: 409 for models and access rules, a field error (400) for server requests. A model operation that is sent again keeps the name it first got.
- Refusal records are more exact: a sign-in or consent refusal of `ambit-auth` records the status the person got (400 when Hydra could not take the refusal, not 302), and a refusal of a device sign-in grant names the person and the role of the grant, not those of a browser session sent along with it.
- Console refusal records now hold the caller's address (`ambit.refusal.source`). The Gateway writes it on the console route (new policy `ambit-console-client-address`); the console records no address when the request has no valid address in that header (for example with `kubectl port-forward` to the console).
- Device sign-in (`ambit key create`): one caller address (an IPv6 address counts as its /48) can no longer keep every other person's sign-in start refused: each address has its own limit (a burst of 5, then one every 3 seconds) and at most 20 waiting requests, using the address the Gateway writes, when it is a public one (a private or shared address is the same for every caller behind a load balancer, so those starts have the global limit only). With `apiKeys.deviceSignIn: false`, polling and the key request with an approved sign-in are refused too. A refusal for switched-off keys or switched-off sign-in now has a `reason` field (`keys-off` or `device-sign-in-off`), and the command words its next step by it.
- Console: the referrer policy is now `no-referrer`.
- Console: an open tab loads its page again when another person signs in in another tab of the same browser, so it does not keep the first person's data.
- Console: a service account's group detail says "Not known: the console cannot read the sign-in records" (instead of the warning that the group was never seen) when the console's list of groups cannot be read.
- Console: the Audit filter for calls that a prompt guard acted on (`guard=any`) reads the guard field as JSON.
- The new tagline of Ambit is "The enterprise control proxy for AI agents". It replaces the old tagline in the README, the documentation home page, the website and the package descriptions (npm, Homebrew, Scoop, winget, Helm chart).
- The sub-line under the Ambit tagline now reads "Give each agent an owner, allowed tools, an audit trail, and a kill switch." in the README, the documentation home page and the website.
- The website has a new home page in the logo blue, dark first with a light theme: the five checks on every call,
  a quick start for each system, a "Why Ambit" section with an honest comparison with LiteLLM and agentgateway
  (dated, with its sources), console screens, measured numbers, the security status and a FAQ. The docs use the
  same colours, the navigation bar links to Agents and Compliance, and the social preview image shows the headline
  and the five checks.

## 0.6.0 (2026-11-29)

**Everything new in 0.6.0 is experimental.** The agent API, the agent fields of keys and audit records, the public
front door, OAuth sign-in, the injection guard, `Server.spec.frontDoor`, and every new Helm value, endpoint, alert
and audit field of this release may change in 0.7.0. A change comes with an upgrade note; nothing changes silently
inside 0.6.x. What may be relied on: the `ambit_` key format, the seven agent audit attributes and the eight columns
appended to `calls.csv` (exports only ever append columns). The new features that open Ambit to the internet (the
front door and OAuth) are **off by default**: an upgrade changes nothing there until you turn them on.

### What is new

- **Agents (experimental).** A person can make an agent for their own work, and an admin can make an agent that is a
  service account with an owner (an "itself-mode" agent). An agent key carries its own scope: the MCP servers and tools
  it may use, and optionally the source addresses it may come from. The gateway allows a call only when the owner's
  AccessRules **and** the key's scope allow it (in audit-only mode the AccessRules only record, but the key's scope is
  still enforced). A person-mode agent uses one of its owner's app connections only when the owner allowed it. Stopping
  an agent is confirmed on every gateway before the console says "Stopped". Offboarding a person stops their
  person-mode agents; their itself-mode agents keep working for 7 days (`agents.orphanDays`) so that an admin can give
  them a new owner, and are then stopped. Audit records name the agent, its mode, the platform it declared (never
  checked by Ambit) and its owner. New page **You → Agents**, new Audit filters, and a stop evidence export. See
  [Agents](docs/agents.md).
- **The public front door for hosted agents (experimental, off by default).** With `frontDoor.enabled: true` the chart
  adds a second gateway, `ambit-public`, with its own pods and Service (a load balancer by default). With keys it serves
  HTTPS only, one host name and one path (`/mcp`); OAuth sign-in adds a second host name for sign-in and the discovery
  documents. It serves only the MCP servers that an admin put on it (`Server.spec.frontDoor`, with a written
  acknowledgment that the server's error messages and notifications are not masked). The console, Dex and the LLM
  host are not reachable there. Requests are limited per key and per source address; the limit per source address
  also counts refused requests. Guides describe what to enter in several hosted agent platforms that can send a key in a
  header; each says that example requests passed against a test installation and that **no live account was
  tested**. See [The public front door](docs/front-door.md).
- **OAuth sign-in for MCP clients (experimental, off by default).** Standards-based OAuth for MCP clients that cannot
  send a fixed key: the client sends the person to Ambit's sign-in host, the person signs in with the company account
  and ticks the servers the client may use, and the client gets a short-lived token (15 minutes) that opens exactly
  those tools, checked on every call together with the person's AccessRules, offboarding and the stop list. It uses
  Ory Hydra v26.2.0 and needs the front door, `oauth.enabled: true`, your OIDC identity provider and **a PostgreSQL 15,
  16 or 17 database that you run, with verified TLS**, and backups of it that you make. A check at every start refuses a
  database without verified TLS, another version, a superuser role or too few connections (it cannot check backups).
  Emergency controls: `ambit oauth block on` refuses every OAuth token on the public route about a second after a
  gateway accepts the policy (keys keep working; try a token on each public gateway pod), and one admin call rotates
  the signing keys and ends the refresh of every connection (a gateway pod can accept tokens of the old key for up to 5
  minutes, so keep the block on until each pod refuses them). Ambit names no hosted platform as supported: no platform has
  been tested with a live account. The default list of callback addresses that may register
  (`oauth.registration.dynamic.redirectHosts`) is a starting point to review, not a statement that a platform works.
  See [OAuth sign-in](docs/oauth.md) and the guide [Connect an OAuth MCP client](docs/guides/oauth-mcp-client.md).
- **Guard changes.** New injection guard for MCP results (off by default, `protection.injectionGuard`): it looks for
  prompt-injection text with 13 built-in rules, your own patterns and an optional webhook, and records, withholds or
  masks it. It finds only the wording its rules describe; it does not detect every injection. The MCP guard now also
  masks the values of `_meta`, reads long numbers (16 or more digits) from the digits it receives instead of a rounded
  value (a number with a decimal point or an exponent can already be rounded by the gateway, #385), and withholds a tool
  list that is not a list of tools.
  The documentation now lists exactly which server messages are masked and which are not. See
  [Masking](docs/concepts.md#masking) and [Injection guard](docs/concepts.md#injection-guard).
- **Audit changes.** Removing an MCP app is an audit record. The access review export can be made as of an earlier time
  of the same day. The console sends its audit records from a queue, so a slow collector no longer delays app
  approvals. When the collector cannot be reached or is not ready, the guard and the controller send their records
  again, up to two more times.
- **Faster access changes.** Removing access no longer waits for a rules change that is still in progress, and the
  first image server of a new cluster is ready much sooner (measured on kind: 10 s instead of 129 s).
- **Command-line tool:** `ambit oauth block`, clearer `ambit local up` messages when Docker is busy, safer quoting in
  `ambit connect` on Windows, and `install.sh` installs the Apple silicon build under Rosetta.

### Upgrade notes

Read [Upgrading](docs/upgrading.md), the three sections for 0.6.0. `ambit upgrade` lists them for you. In short:

- **No Helm dependency changes:** agentgateway stays at v1.7.0, and `crds.yaml` is the same as in 0.5.0 (OAuth adds Ory
  Hydra, only when you turn it on). **The Ambit CRDs change:** `Server` gains `spec.frontDoor`, and `ServerRequest`
  gains `spec.server.frontDoor` (an approval ignores it). Upgrade `ambit-crds`, then `ambit` (`ambit upgrade`
  does both).
- **Agents are on by default** (`agents.enabled: true`): after the upgrade, people can make agents and agent keys for
  themselves. Set `agents.enabled: false` to refuse new agents and agent keys.
- **App connections can fail for a short time during the upgrade.** The 0.6.0 token broker gives a person's app
  connection token only when the gateway names the calling agent (header `x-ambit-agent`, from a policy that the
  upgraded controller writes). Until the controller has written it, MCP calls that need a person's connection fail.
  After the rollout, try one existing connection.
- **The front door, OAuth sign-in and the injection guard are off by default** and change nothing until you turn them on.
- **The rules version shown in Audit changes once** after the upgrade (the MCP access policy has one more clause). The
  access of people does not change.
- **The MCP guard masks more:** `_meta` values, and long numbers from the digits it receives (a result with a run of 16
  or more digits needs about 5.4 times its size in memory while it is checked, 3 times for other results). With
  `protection.enabled`, a `tools/list` answer that is not a list of tools is withheld. Test tools whose results contain
  long numbers first.
- **With `evidence.enabled`:** the access log gets the agent attributes, and `calls.csv` gets eight columns at the end,
  also with the front door off. **With `limits.enabled`:** pods other than the public gateway no longer reach port 8080
  of the ratelimit service.
- **The metric `ambit_console_audit_send_failures_total` has a new `reason` label.** A query of your own now sees one
  series per reason; sum over `reason` to get the old number.
- **New Helm values, all optional:**

  | Value | Default | What it does |
  |---|---|---|
  | `agents.*` | `enabled: true` | Agents and agent keys; limits `maxTotal` (2000), `maxPerPerson` (10), `keyMaxDays` (90), `orphanDays` (7) |
  | `frontDoor.*` | `enabled: false` | The public front door: host, TLS Secret, replicas, Service, client address mode, rate limits |
  | `oauth.*` | `enabled: false` | OAuth sign-in: Hydra, database Secrets, your identity provider, registration rules, rate limits, token lifetimes |
  | `protection.injectionGuard.*` | `enabled: false` | The injection guard: mode, built-in rules, your patterns, webhook |
  | `alerts.oauth.*` | empty expressions | Database backup and connection alerts from your own metrics (only with OAuth) |

- **A downgrade below 0.6.0 has not been tested.** Before one, turn off `oauth.enabled` and `frontDoor.enabled`, and
  delete agents and their keys.

### Verify the image signature

With cosign 2.0 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.6.0 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

### Known limits and open issues

- **The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests
  from an MCP server**; they reach the client unmasked, because agentgateway sends only successful results to the guard
  ([agentgateway issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), Ambit #333). This is why a
  server on the front door needs the written acknowledgment.
- **No hosted platform has been tested with a live account**, neither with a key nor with OAuth.
- OAuth: the person is identified by the email address, so an identity provider that gives an old address to a new
  person gives that person the old person's grants (#405).
- OAuth: two sign-ins of the **same** client in one browser disturb each other; the first one fails and the person
  connects again (#404).
- OAuth: Hydra's clean-up leaves authorization codes and finished sign-in records, so two tables grow by a few MB a
  day at 1,000 sign-ins a day (#435).
- OAuth: to roll back Hydra, restore the database backup; `hydra migrate sql down` deletes every sign-in record and
  token (#437).
- OAuth: Hydra's admin API trusts pod labels only (#402); after a restart of the bundled Valkey, the same browser may
  be able to send again an approval or denial that it made less than 20 minutes before (#403, #421); the authorization
  request is not compared with the first request after sign-in (#420). There is no scheduled rotation of the signing
  keys.
- Access mode: when a switch from enforce to audit-only waits for the access log and a rule edit at that moment makes
  the audit fields too large, authorization may be relaxed for a short time before Ambit falls back to enforcing. Found
  by review, not reproduced (#446).
- Front door: an MCP session that is already open keeps a server that was taken off the front door until the session
  ends; its tool calls are still refused (#401). The stop of an agent with a key has not been measured on the public
  gateway yet (the stop of an OAuth agent has), and a route attached to two gateways counts for both (#410).
- The guard: a card number written as a JSON number with a decimal point or an exponent and above 2^53 can reach the
  guard already rounded by the gateway (#385). Injection records of `resources/read` and `prompts/get` have no call ID
  (#386), and the evidence export does not include injection records yet (#384).
- A removed MCP app is not recorded when the controller was not running at the moment of the deletion (#376).
- **Google presets (also in 0.5.0): Google's MCP servers now refuse tokens of an OAuth client that is not marked
  "Use this client for an AI-powered agent"** (Google Auth Platform, Clients). Mark your client, also one made before,
  or create a new client for Ambit with the option selected. Enable both the product's API and its MCP API (for
  example Gmail MCP API, `gmailmcp.googleapis.com`) in the same Google Cloud project. If the sign-in works but the MCP server answers `401` `invalid_token`, check these first. The setup steps
  of the five Google presets (version 2) now say so; an app made from an older version shows that a newer version
  exists, with no other change. See [MCP servers and apps](docs/presets.md).
- winget and Scoop are still not available until the maintainers set them up; the release then skips them with a
  notice. On Windows, use `install.ps1` or npm.
- The Databricks and PagerDuty presets passed live checks before, but their test accounts stopped working; they are
  not verified again and not offered in the console (#244).

### All changes

- The setup steps of the Gmail, Google Calendar, Google Drive, Google Docs and Google Sheets presets (now version 2) say to select "Use this client for an AI-powered agent" on the OAuth client, also on a client made earlier: Google's MCP servers refuse the tokens of a client without it. Nothing else in the presets changes.
- The access review export can be made as of an earlier time of the same day. When the rules changed during the date, Settings → Evidence lists the day's snapshots and lets you choose one. API: `GET /api/evidence/access.zip?date=D&at=T` (T is an RFC 3339 time inside the UTC day D; the whole ZIP is as of T) and the new `GET /api/evidence/access/snapshots?date=D`. Without `at`, the export is as before.
- A collector that is down or slow no longer delays MCP app requests, approvals and denials in the console. Before, each decision could wait up to 5 seconds. The console now sends its audit records from a queue; a record that cannot be delivered is still counted (`ambit_console_audit_send_failures_total`, now with a `reason` label) and still raises the alert `AmbitConsoleAuditSendFailed`.
- Removing an MCP app is now an audit record. When a `Server` is deleted, the controller writes a `removed` record (`ambit.kind = app-approval`) with the server, its request, who asked for it, and its image or URL; the Audit page shows it under MCP app requests and approvals. The record names the person when the console removed the app. A deletion by `kubectl`, or by Argo CD in GitOps mode, is recorded without a person (the Git history or the Kubernetes audit log names them). `docs/compliance.md` describes the limits.
- Fixed a rare race in a rules change: if someone deleted the access-log policy at the same moment the controller checked that step, the next step (authorization) could be written before the access log was active again. The step now waits until the policy is written again and agentgateway has accepted it.
- Docs: the prompt guard webhook can run in another namespace (`llm.promptGuard.webhook.namespace`); the gateway and `ambit-router` both call it. This is now tested on every release candidate, and the docs say which connections the webhook must accept.
- **An agent uses a person's app connection only when the person allowed it (experimental).** The gateway tells the token broker which agent is calling, from the verified key (a header sent by the client has no effect), and the broker gives the owner's token only for the apps listed in the agent's `connectionConsent`. It checks the agent's record on every request. If the record cannot be read, or the agent is stopped or in itself mode, no token is given. A gateway that does not send the agent header gives no connection token to anyone. See [Agents](docs/agents.md#apps-with-a-persons-own-sign-in).
- **Stopping an agent is confirmed on every Gateway, and offboarding stops a person's agents (experimental).** `POST /api/agents/{name}/stop` writes the agent to a stop list, deletes its keys, and the controller turns the list into policies on every MCP and LLM route (150 agents per policy, 1,000 in all). The agent is reported `stopped` only after each Gateway accepted the policy; if one does not within 60 seconds, an event and the alerts `AmbitAgentStopNotConfirmed` and `AmbitStopPolicyDegraded` say so. The new export `agent-stop-<agent>.zip` shows the measured times and the number of calls accepted after the request, never a promise of zero. Offboarding a person stops their person-mode agents and gives the itself-mode agents they own 7 days to get a new owner. See [Agents](docs/agents.md#stopping-an-agent).
- `install.sh` now installs the Apple silicon build when it runs in a terminal under Rosetta, and prints a PATH line that stays correct when the install folder has a quote, a space or a `$`.
- `ambit connect hermes` and `ambit connect pi` on Windows now write the path of `ambit` in double quotes, which `cmd.exe` and Git Bash both read (a path with a typographic quote, which got PowerShell single quotes before, failed in `cmd.exe`). A path or address with `$`, a backtick or a double quote is refused with a clear message, because no quoting is right for it.
- `ambit connect` no longer writes a backup of the old content for a file that changed since it was read; it stops and asks you to run the command again.
- The guard and the controller send a log record again, up to two more times (after 1 s and after 2 more s), when its send to the collector fails because the collector cannot be reached or is not ready. Before, one failed send lost the records of that batch, for example the first send of a new pod or a send while the collector restarts. A batch that still fails is dropped and counted as before (`ambit_guard_record_dropped_total` for the guard, `ambit_controller_record_dropped_total` for the controller).
- Docs: how long an access rule change takes to reach the gateway, with measured times (a deleted rule: under 0.5 s; a deletion that arrives during another change waits for it, about 5 s), and that a streamed answer is charged to the UTC day in which it ends.
- `ambit local up` now asks Docker a second time when `docker info` does not answer in 15 seconds, and then says "Docker did not answer (it may be busy)" with `docker info` as the next step, instead of "Docker is not running".
- While a pod waits for its container to start, the progress line of `ambit local up` names the image and how long ago the pod was created.
- `ambit local up --chart-dir` and `ambit install --chart-dir` now ask for `helm dependency build` when the chart has no packed dependencies (`*.tgz`), not only when the folder is missing. `docs/cli.md` describes the steps for running from a checkout.
- **Agents (experimental): a key that carries its own scope.** A person can make an agent for themselves, and an admin can make an agent that is a service account with an owner, a declared platform and a scope. The agent's key lists the MCP servers and tools it may use and can be limited to source address ranges. The gateway allows a call only when the owner's AccessRules **and** the key's scope allow it. Audit records the agent, its mode, the platform it declared and its owner at the time the key was issued; the Audit API takes `agent=`, `platform_declared=` and `ingress=`, and `calls.csv` has eight new columns after `call_id`. The API and these fields are experimental in 0.6.x and may change in 0.7.0 with a note. See [Agents](docs/agents.md). The rules version in Audit changes once after the upgrade, because the MCP access policy has one more clause.
- **A public front door for hosted agents (experimental, off by default).** With `frontDoor.enabled: true` the chart adds a second Gateway, `ambit-public`, with its own pods and load balancer. It serves HTTPS only, one host name (`frontDoor.host`) and one route, the exact path `/mcp`, and accepts API keys only; the console, Dex and the LLM host answer 404 there, and Kubernetes refuses any other route on that Gateway. Requests are limited per key and per source address by the shared ratelimit service, and per pod as a second line. Audit records of both Gateways carry `ambit.ingress` (`public` or `private`), and offboarded people are refused on the public route too. In this change the route has no servers yet: they are chosen in the next change of this release series. The values, objects and audit field are experimental in 0.6.x and may change in 0.7.0. See [The public front door](docs/front-door.md).
- **Guides for hosted agents that connect with a key (experimental).** New pages for Grok Bot, Copilot Studio (API key), AWS AgentCore Gateway and Cloudflare Agents, and a separate, clearly marked lower-assurance page for one shared Claude.ai key for a whole team. Each says what to enter in the platform, which agent to make (a person's own, or one in itself mode), and what is not verified: **request shape tested; not yet tested with a live account**. The test `test/stepplatforms.sh` sends each platform's request shape to the public front door of a test cluster. See [The public front door](docs/front-door.md#connect-a-platform).
- **Choose which MCP servers the public front door serves (experimental).** A `Server` gets the field `spec.frontDoor` (`enabled` and `acceptUnmaskedServerMessages`). The controller writes a separate backend, `ambit-mcp-public`, with only the servers that are on the front door and acknowledged, and its own access policy; the public route uses only that backend, so a hosted agent cannot reach any other server and no header decides it. A server that is marked without the acknowledgment (the admin's written note that its error messages and notifications are not masked, issue #333) is not served at all (`Ready` `False`, reason `FrontDoorNotAcknowledged`); a server with a connection cannot be on the front door yet. Only the pods of front-door servers accept the public gateway (network policy `ambit-mcp-servers-front-door`). The guard now also withholds a tool list that is not an object with a list of tools. An approved server request never puts its server on the front door. See [The public front door](docs/front-door.md#choose-the-servers).
- **Agents page: stop, start and app connections (experimental).** The owner or an admin can stop an agent on its page. The page shows Stopping until every gateway has confirmed the stop, then Stopped with the time it took, as the console measured it; it never says that no call is accepted. Admins get a link to the stop evidence. A stopped agent can be started again. For a person-mode agent, the owner chooses which of their own app connections the agent may use (nothing is allowed by default). An agent whose owner left shows a banner, and an admin can move an itself-mode agent to a new owner. See [Agents](docs/agents.md).
- **Agents page and Audit filters (experimental).** **You → Agents** lists agents with their owner, declared platform, kind, last use, scope and state. A person makes an agent for themselves, picks the servers and tools it may use, and makes a key that is shown once. Admins also make itself-mode agents. The platform is always shown as "declared": Ambit does not check it. **Evidence → Audit** can search by agent, by declared platform and by entrance (private or public), marks calls made by an agent with a badge, and its CSV export has the eight new agent columns at the end. Without an audit trail the page says "unknown" instead of an empty answer. See [Agents](docs/agents.md).
- **OAuth sign-in, part 2: `ambit-auth`, the sign-in host (experimental, off by default).** With `oauth.enabled: true` and `oauth.signIn.*` (your OIDC identity provider: Okta, Entra ID, Google, Keycloak), a hosted platform can send a person to `https://<frontDoor.authHost>` to sign in with the company account. Ambit checks the sign-in (state, nonce, the provider's issuer, a verified email, not a service account, not offboarded), shows a consent page that names the platform as it declared itself and lists only the servers the person may use, none ticked, and sends the platform back with `code`, `state` and the authorization server's `iss`. Only the code flow with PKCE S256, one `resource` that is the MCP URL, and the query response mode are accepted. Platforms may register themselves for redirect addresses on named hosts (`chatgpt.com` and `claude.ai` by default) and loopback addresses, with limits per caller address that all replicas share, a cap of 500 clients and a clean-up of unused ones. Two sign-ins in one browser work. A refresh is refused for an offboarded person and for a stopped agent or grant. Tokens do not open the public MCP route yet: that follows in the next change. See [OAuth sign-in](docs/oauth.md).
- **OAuth sign-in: the emergency block no longer disappears under GitOps (experimental, off by default).** `ambit oauth block on` creates a policy of its own, `ambit-oauth-emergency-block`, that refuses every OAuth token on the public MCP route within a second; no chart and no Git repository contains it, so a Helm upgrade, Argo CD self-heal and Flux drift correction leave it alone until `ambit oauth block off`. The old runbook edit of the chart's token policy is undone by Argo CD self-heal and is no longer the way; `oauth.emergencyBlock` stays for plain Helm installs. `ambit oauth block status` names every way in which tokens are blocked. See [OAuth sign-in](docs/oauth.md) and [the CLI](docs/cli.md).
- **OAuth sign-in, part 3: tokens open the public MCP route (experimental, off by default).** With `oauth.enabled: true` the public route has a second rule for tokens: a request without a key and without a valid token gets `401` with the resource metadata challenge (so a platform can start a sign-in), and a token of Ambit's sign-in host opens exactly the tools its person ticked, checked on every call, together with the person's AccessRules, offboarding and the stop list. Keys keep working on the same route. The console gets an internal API for `ambit-auth` (the servers a person may offer, the agent that a consent creates, whether an agent is still active) that only `ambit-auth`'s own service account token can call, and admins can list and delete the OAuth clients of platforms. A refresh now asks the console whether the agent is still active, and a grant ends after `oauth.maxGrantDays` (30), because the groups in a token are those of the sign-in. `oauth.emergencyBlock`, or one `kubectl patch` of a policy, refuses every token of the sign-in host at once, also while Hydra is down, and leaves keys alone. See [OAuth sign-in](docs/oauth.md).
- **OAuth sign-in, part 1: Ory Hydra and its PostgreSQL database (experimental, off by default).** With `oauth.enabled: true` (and the front door, `frontDoor.authHost` and three Secrets that you create) the chart runs Ory Hydra v26.2.0 on a PostgreSQL 15, 16 or 17 database that you run, with TLS and backups. A check at every start refuses a database without verified TLS, a version outside 15 to 17, a superuser role and too few connections, and names the fix. Hydra's pods start one at a time, and a pod is Ready only while each signing key set holds exactly one key, so refreshed tokens never name the wrong key. The sign-in host gets three exact routes (`POST /oauth2/token`, `POST /oauth2/revoke`, `GET /.well-known/jwks.json`); everything else of Hydra answers 404, and a network policy keeps every other pod away from Hydra, whose admin port can read its private keys. Nobody can sign in yet: the sign-in pages follow in the next changes of this release series. The values, objects and endpoints are experimental in 0.6.x and may change in 0.7.0. See [OAuth sign-in](docs/oauth.md).
- **OAuth sign-in, part 4: emergency rotation of the signing keys (experimental, off by default).** One admin call (`POST /api/admin/oauth/signing-key/emergency-rotation`, with a confirmation text) replaces the keys of both of Hydra's signing sets and ends every OAuth connection of every platform: the token hook refuses the refresh of every grant made before the rotation, and each person connects the platform again. The answer holds two probe tokens (one signed by the old key, one by the new key) for a check on every public gateway pod; the runbook in [OAuth sign-in](docs/oauth.md) gives the steps, the check and the measured times. `GET /api/admin/oauth/signing-key` shows the key IDs. There is no scheduled rotation in 0.6.0.
- **OAuth sign-in: a bucket for the calls of hosted platforms, and two safer registration defaults (experimental, off by default).** Calls to the MCP URL with an OAuth token in the shape of a JWT now have a rate limit of their own, `oauth.rateLimit.bearerPerMinute` (1,200 a minute per address), because a platform sends the calls of many people from a few addresses and the 120 of the key bucket gave them 429 in normal use. Keys, wrong keys and every header that is not a plain JWT keep the 120, so key guessing is limited as before; junk tokens count in the new bucket only and are answered with a cheap 401. A client that registered and was never used is deleted after 1 hour (was 24), and the global registration limit is 200 an hour (was 15), so that a flood of registrations needs about 20 addresses all the time instead of 2; the chart refuses values where `globalPerHour` x (`neverUsedClientHours` + 1) is more than `maxClients`. See [Rate limits](docs/front-door.md#rate-limits) and [OAuth sign-in](docs/oauth.md).
- **OAuth sign-in, part 6: rate limits in separate buckets, and a guide for OAuth MCP clients (experimental, off by default).** With `oauth.enabled: true` the public Gateway counts requests per caller address in five buckets that never use each other up: calls to the MCP address, discovery (the metadata documents and the 401 that starts a sign-in), sign-in pages, tokens (Hydra's `/oauth2/token`, which did not pass `ambit-auth`) and registration. The address is the one the Gateway sees; a header that the caller writes (`X-Forwarded-For` and similar) is never read. New values `oauth.rateLimit.discoveryPerMinute` (600), `signInPerMinute` (300, about 40 sign-ins a minute from one shared address) and `tokenPerMinute` (600). The page "The public front door" lists the supported load-balancer modes, and the new guide "Connect an OAuth MCP client" shows every request of the flow, each one tested on kind. See [OAuth sign-in](docs/oauth.md) and [the guide](docs/guides/oauth-mcp-client.md).
- **OAuth sign-in: fixes from the security review (experimental, off by default).** Dynamic registration now accepts only the callback paths on the allowed hosts (`oauth.registration.dynamic.redirectHosts` takes `host/path` entries; the default names the callbacks of ChatGPT and Claude; a bare host still allows every path and the guide says when that is safe). The token rule of the public route requires the audience to be exactly the MCP URL. A controller that runs without the token issuer lets no token use a tool on the public backend. The console's status call of the signing keys reads Hydra's public key list instead of its private keys (the console may now reach Hydra's public port). The guide says that deleting a platform's client does not keep the platform out, and how to.
- **The documentation says exactly what the MCP guard masks.** A table in [Masking](docs/concepts.md#masking) lists each message a server can send during a tool call. A tool failure reported as a result (`isError: true`) is masked. A JSON-RPC error, log and progress notifications, and sampling and elicitation requests still reach the client unmasked, because the gateway does not send them to the guard (agentgateway issue 4245). The new e2e check 1f covers the error result.
- **New: an injection guard for MCP tool results (off by default).** With `protection.injectionGuard.enabled`, `ambit-guard` looks for prompt-injection text ("ignore previous instructions", chat template tokens, hidden Unicode characters and similar) in the results of tool calls, resource reads and prompts, after masking. Mode `audit` records each finding, `reject` withholds the result, `mask` replaces the text with `<PROMPT_INJECTION>`. 13 built-in rules with stable names (switch one off with `disabledBuiltins`), your own regular expressions in `patterns`, and an optional webhook in your cluster. The Audit page tags the calls and has a filter, and the metric `ambit_guard_injection_total{server,action}` counts findings. It is a tripwire, not a detector: it finds only the wording its rules describe. New Helm values: `protection.injectionGuard.{enabled,mode,builtins,disabledBuiltins,patterns,webhook}`. See [Injection guard](docs/concepts.md#injection-guard).
- The guard now masks personal data in the values of the `_meta` object of a tool result (and of `resources/read` and `prompts/get` results), not only in the content. The keys of `_meta` stay as they are.
- **The MCP guard masks large numbers from their exact digits.** A card number written as a JSON number with more than 15 digits (for example 19 digits), or with a decimal point or an exponent (`4.111111111111111e15`), was checked from a rounded value and could pass unmasked. The guard now reads the digits the server wrote. A result that has such a number keeps all its numbers as written (`12.50` stays `12.50`) and needs about 5.4 times its size in memory while it is checked (3 times for other results). See [Masking](docs/concepts.md#masking).
- **The public front door's source limit now counts refused requests too (#390).** Before, a request with a wrong or missing key (403) or for an unknown path (404) was counted by no limit, because agentgateway runs rate limits after authentication and route matching, so a flood of such requests was not slowed. The new policy `ambit-public-source-limit` makes the Gateway ask the ratelimit service to count every request of a source address before it checks the key; over `frontDoor.rateLimit.perSourcePerMinute` the answer is 429. The Service `ambit-ratelimit` now also exposes port 8080. If Valkey is down while the ratelimit service runs, the front door answers 400 to every request. See [The public front door](docs/front-door.md#rate-limits).
- **Gateway memory under steady MCP traffic is explained (#383).** With several gateway pods, a session that a client closes stays in the other pods for the 30 idle minutes that agentgateway uses, so the memory of each pod rises for the first 30 minutes of steady traffic and then stays level; it is not a leak (a 110 minute test on three pods: 12 MiB at the start, about 19 MiB at the level). The sizing advice for `gateway.resources.limits.memory` is in [Alerts](docs/alerts.md).
- Fixed a 2-minute wait when the first MCP Server (an image server) is added to a cluster. The controller waited for agentgateway to attach the access policy `ambit-mcp-access` to the MCP backend, but that backend is created only after the server answers, which the controller does after that wait. The first rules change ran into `access.activationTimeout` (120 s) and no Server showed a status until then. For a policy whose backend (or target) it did not create in the same step, the controller now waits only until agentgateway has accepted it (an invalid policy still stops the change), not until it is attached. Measured on kind: servers Ready after 129 s before, after 10 s now. When the server has answered and its backend appears, the controller waits once for the first attachment of the policy (a NACK stops the change).
- **The ratelimit service's port 8080 is closed to every pod except the public gateway's (#417).** Before, the network policy `ambit-ratelimit` opened port 8080 (`/json` and the health check) to every pod in the namespace, and `/json` can change any counter, so an MCP server pod could fill or reset the limits of the public front door. Now only the public gateway pods reach port 8080, and only when `frontDoor.enabled` is true; the private gateway pods keep port 8081. The kubelet's health check is not affected. See [The public front door](docs/front-door.md#rate-limits).
- Removing access no longer waits for a rules change that is already in progress. When you delete an `AccessRule`, or take a group, a person, a model, a server or a tool out of one, while the controller is still waiting for agentgateway to apply an earlier change, the controller stops that wait and writes the removal at once (a new change that has the same effect on grants as before). Before, the removal waited for the earlier change, about 5 s with the default settings and up to 2 times `access.activationTimeout` when agentgateway did not accept a step. A new or wider rule keeps its order and its waits. In audit-only mode the order of the steps stays.

## 0.5.0 (2026-11-24)

### What is new

- **Service accounts.** CI jobs and background agents get their own identity, `<name>@svc.ambit.internal`, with up
  to 2 keys. An admin creates one under **Settings → Service accounts** and gives it exactly one group. AccessRules,
  Budgets and Audit treat the account as one person of that group, and Audit marks its calls as `service account`.
  Its keys do not stop for inactivity; a key stops within 7 days when the admin who issued it is offboarded.
  `allSignedIn: true` does not grant a service account (see the upgrade notes). See
  [Service accounts](docs/service-accounts.md).
- **Evidence exports for auditors.** On the new page **Settings → Evidence** (admins only), an admin chooses and
  downloads a ZIP file: an access review for a date (who may use what), offboarding evidence for a period (no
  accepted call after a person left), or the audit log for a period. Each ZIP has CSV files and `manifest.json`,
  which lists the SHA-256 of each file. The access review needs `evidence.enabled` and covers dates from the upgrade to 0.5.0 on.
  MCP app requests and approvals are now audit records too. See [Compliance](docs/compliance.md#evidence-exports)
  and the new guide [Do a quarterly access review](docs/guides/access-review.md).
- **Prompt guard on the model path, off by default.** With `llm.promptGuard.enabled: true`, the gateway checks the
  prompt of every chat, messages and responses request before it reaches a model, with built-in patterns (card
  numbers, US Social Security numbers, email addresses, phone numbers), your own regular expressions and an optional
  webhook in your cluster. Mode `audit` (the default when turned on) only records; `reject` refuses with a JSON
  error; `mask` replaces the matches. In modes `reject` and `mask`, a `ModelRouter` of type `LLM` does not send a
  refused prompt to its classifier, and sends a masked prompt masked. Nothing changes until you turn it on. See [Prompt guard](docs/concepts.md#prompt-guard).
- **The MCP guard is stricter.** It masks card numbers next to dates and times, more written forms of card numbers,
  resident registration numbers, US Social Security numbers and emails, and also object keys, numbers and `uri`
  values in structured content. It masks `resources/read` and `prompts/get` results too. Fewer ordinary numbers are
  taken for card numbers. A tool result that is not a JSON object is withheld.
- **Argument limits are harder to get around.** A limit holds for the argument name in any mix of upper and lower
  case letters (`Query`, `QUERY`), and `notContains` treats one or more spaces, tabs or new lines, and SQL comments,
  as one space. A limit can set `min` next to `max`.
- **Tool pinning covers more of each tool:** its title, output schema and standard annotations. Approvals made
  before the upgrade carry over when the name, description and input schema are unchanged.
- **Security fixes.** The CLI and the console image are built with Go 1.27.4, which fixes GO-2026-6859
  (`net/http`) and GO-2026-6809 (`crypto/x509`). The console uses brotli v1.2.7 and compress v1.20.3, which fix
  GO-2026-6888 and GO-2026-6865. `govulncheck ./...` reports no called vulnerability.
- **Clearer errors for clients.** A model request with no key gets 403 with "authorization failed: no Ambit key or
  token was sent", in Anthropic's error format for `/v1/messages` and OpenAI's for the other paths. A refusal by the prompt guard is a JSON error with code
  `prompt_guard`.
- **Command-line tool (`ambit`) for any cluster:** `ambit init` writes a `values.yaml` by asking questions (also for
  Argo CD), `ambit install` installs Ambit (`--dry-run` changes nothing), `ambit upgrade` upgrades in the right order
  and lists the upgrade notes that apply, and `ambit uninstall` removes it. They write ordinary Helm releases, so you
  can mix them with `helm`. Tested in CI on kind and k3s.
- **More coding tools:** `ambit connect hermes`, `kilocode` and `pi`, and opencode 2 support.
- **Docs:** the page "Install locally by hand" moved from `/docs/local-up` to
  [`/docs/install-by-hand`](docs/install-by-hand.md); the old address redirects to it.

### Upgrade notes

Read [Upgrading](docs/upgrading.md), section "To the release with service accounts (0.5.0)". `ambit upgrade` lists it
for you. In short:

- **No dependency change:** agentgateway stays at v1.7.0, and `crds.yaml` is the same as in 0.4.0. **The Ambit CRDs
  change:** AccessRule gains `arguments[].min`, and the Server status gains `tools[].legacyFingerprint`. Upgrade
  `ambit-crds`, then `ambit`, as before (`ambit upgrade` does both).
- **Tool approvals move to the new fingerprint by themselves.** The controller moves each approval when it next reads
  a server's tools (at start, then every 10 minutes), if the tool's name, description and input schema are the
  approved ones. A tool that changed stays hidden until an admin approves it again. The controller logs
  `approvals made before 0.5.0 moved to the new tool fingerprint`.
- **A shared server whose tools were never read is now closed** (`ToolsPinned=False`, reason `NotRead`) until the
  controller reads them. A server with `connection` whose tools no admin has read stays usable and shows
  "Tool pinning off".
- **`allSignedIn: true` grants every person, but no service account.** No service account exists before 0.5.0, so
  nothing changes at the upgrade. When you add a service account, name its group or identity in a rule.
- **Tokens with an email that ends in `@svc.ambit.internal` are refused** by the gateways, the console sign-in and
  SCIM.
- **New Helm values, all optional:**

  | Value | Default | What it does |
  |---|---|---|
  | `llm.promptGuard.*` | `enabled: false` | Prompt guard on the model path (mode, built-in patterns, your patterns, reject message, webhook) |
  | `serviceAccounts.enabled` | `true` | `false` is the emergency stop for service account keys at the gateways |
  | `serviceAccounts.maxDays` | `90` | Longest end date of a service account key: 30, 90 or 365 |
  | `serviceAccounts.exposureDays` | `7` | Days a service account key keeps working after the admin who issued it is offboarded (0 to 30) |
  | `evidence.exports.enabled` | `true` | The Settings → Evidence page and its API |
  | `evidence.exports.maxRows` | `5000000` | An export with more rows is refused (413) |
  | `evidence.exports.maxDays` | `366` | The longest period of one export |
  | `protection.compressionAudit.caller` | `true` | `false` keeps the caller's email and key ID out of compression records |

- **Some answers change.** A model request with no key gets a new 403 message, in Anthropic's error format for
  `/v1/messages` and OpenAI's for the other paths. A prompt guard refusal is
  JSON (it was plain text). In audit-only mode, the summary's "refused" count no longer includes prompt guard
  refusals. The MCP guard masks more text, and withholds a tool result that is not a JSON object.
- **The audit log no longer stores the text of an MCP server's JSON-RPC error** (`mcp.error.message`), because it
  can hold personal data. `mcp.error.code` stays.
- **The console needs one more right**, to create Events; the chart adds it. With `evidence.enabled`, the console
  also has a new metrics port, 8084.
- **Before a downgrade below 0.5.0:** delete service accounts first. After it, approve the tools again (the older
  guard does not know the new fingerprints), remove `min` from argument limits, and run the SQL statement in
  [Upgrading](docs/upgrading.md) that removes the email from the compression records.

### Verify the image signature

With cosign 2.0 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.5.0 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

### Known limits

- **winget and Scoop are not available yet.** The release workflow can publish to them, but the Scoop bucket and the
  first winget package are not set up, so the release skips both with a notice. On Windows, use `install.ps1` or
  npm. The first winget package also needs Microsoft's review, which takes days.
- The MCP guard does not see JSON-RPC errors, log and progress notifications, and sampling or elicitation requests
  from an MCP server; they reach the client unmasked. See [Compliance](docs/compliance.md#limits).
- The prompt guard checks prompts only, not answers or embeddings.
- A number above 2^53 in a tool result is masked from a rounded value, so its masked form can differ from the
  original in the last digits (issue #360).
- The Databricks and PagerDuty presets are still not verified and not offered in the console (issue #244).
- The benchmark run in which all MCP requests with masking failed is still not explained (issue #274).

### All changes

- CLI on Windows: `winget install CraftsmanApps.Ambit` and `scoop install ambit/ambit` (bucket `craftsman-apps/scoop-ambit`) install the same binary as the GitHub release, checked by SHA-256, once the maintainers have set up the Scoop bucket and the first winget package (not yet for 0.5.0; see Known limits) (#78).
- Release workflow: before any channel is written, `gh attestation verify` proves that `checksums.txt` was made by this repository's release workflow; a Windows job checks the zip, `install.ps1`, Scoop and the winget manifests (#78).
- CLI: `ambit install --dry-run` checks the cluster, renders both charts and lets the API server validate the dependency CRDs and every object whose kind exists, and lists the objects whose CRD is not installed yet; it changes nothing (#78).
- CLI: `ambit init` writes `values.yaml` for `ambit install` by asking questions (addresses, company sign-in, gateway tokens, TLS, audit log, budgets, tool protection, GitOps, replicas). It never asks for a secret value: it prints the `kubectl create secret` commands for the Secrets the values name (#78).
- CLI: `ambit init --gitops argocd` also writes the dependency CRDs and four Argo CD Applications (with an optional parent Application) into a configuration repository, so Argo CD installs Ambit (#78).
- CLI: `ambit install -f values.yaml` installs Ambit on any cluster: it shows the target and asks, checks the cluster, applies the dependency CRDs (never downgrades a newer Gateway API CRD, asks before it changes an existing one), installs the Helm releases `ambit-crds` and `ambit`, waits for the pods and runs the production checklist (exit 3 when a production check fails). `--secret-file <secret>/<key>=<path>` creates the Secrets the values name from files, outside Helm (#78).
- CLI: `ambit uninstall` removes the releases `ambit` and `ambit-crds` after you type the context name, and lists what stays in the cluster (CRDs, your objects, audit volumes) (#78).
- CLI: `ambit check` R2 checks every permission an install needs, also ClusterRoleBindings, admission policies and the objects in the namespace (#78).
- CI: `ambit install`, `upgrade` and `uninstall` are tested on k3s as well as on kind, so the CLI is proven on a cluster that is not kind (#78).
- CLI: two `ambit local up` or `ambit local down` runs for the same `--name` no longer run at the same time; the second stops at once with exit 1 (#107).
- CLI: with `--output json`, a failure prints `{"error": {"what", "why", "next", "code"}}` on standard output, and `ambit check --pre --local --output json` prints its JSON when the kind cluster cannot be checked (#107).
- CLI: `--verbose` output redacts every line of a multi-line secret, such as a PEM private key, and a secret that a long line splits across two pieces (#108).
- CLI: waiting for pods shows a Deployment whose rollout is in progress as `1/1 ready, 0/1 updated`, names workloads that have no pod next to the waiting pods, and names the cause instead of `context deadline exceeded` when the time runs out (#108).
- CLI: `ambit local up --name` refuses the names that Windows reserves (`con`, `nul`, `com1` and others) on every system (#108).
- CLI: the `--deep` audit check no longer counts the collector's `_created` series as sent records (#108).
- Release workflow: a re-run of an older stable tag is no longer marked as the latest release and is not sent to Homebrew or npm (#108).
- CLI: `ambit upgrade -f values.yaml` (or `--reuse-values`) upgrades Ambit to the CLI's version in the right order, finds releases installed with Helm under any name, lists the upgrade notes between the two versions, refuses a downgrade, and refuses a release left pending unless `--recover-pending` (15 minutes or older, asks first). `ambit upgrade` and `helm upgrade` can be mixed, and `helm rollback` works on the releases (#78).
- `ambit connect hermes`, `ambit connect kilocode` and `ambit connect pi` add Ambit as an OpenAI-compatible provider and make it the default model, and `ambit disconnect` removes it again. Hermes Agent (`~/.hermes/config.yaml`, provider `key_cmd`) and pi (`~/.pi/agent/models.json`, `apiKey` starting with `!`) run `ambit key print` to read the key, so no file holds it. Kilo Code cannot run a command for the key, and its VS Code extension starts Kilo in the background, so connect writes the key to `~/.config/ambit/kilo-key`, which only you can read, and `kilo.jsonc` refers to it with `{file:...}`.
- New flag `ambit connect --mcp-url <address>` for `hermes`, `kilocode` and `pi`: it also adds the Ambit MCP gateway as the MCP server `ambit`, with the same key (scope LLM and MCP). Hermes gets the `mcp-remote` bridge with the header file `~/.ambit/hermes-mcp-headers.txt` (mode `0600`), because Hermes reads MCP headers only from its config or its environment.
- `ambit key set` and `ambit connect --replace-key` also write the new key into the Kilo Code key file and the Hermes header file.
- Console, **Keys**: new tabs **Hermes Agent**, **Kilo Code** and **pi** under **Connect a tool**, on the new key and on the key's page, and a block for each of them on the MCP tab.
- Docs: [Connect your coding agents](docs/guides/coding-tools.md) has a section for Hermes Agent, Kilo Code and pi, with the steps by hand and the known limits.
- `ambit connect opencode` supports opencode 2. opencode 2 sends model calls from a background service that does not see the shell function, so the old setup sent no key and the gateway answered 403 "authorization failed". For opencode 2 (found with `opencode --version`), connect now writes the key to `~/.config/ambit/opencode-key`, which only you can read, and the provider reads it with `{file:...}`. It writes the opencode 2 format (`providers`), or the older `provider` format when your file uses it, adds no shell function, removes the one an earlier connect added, and tells you to run `opencode service restart`. `ambit disconnect opencode` deletes the key file. opencode 1 works as before.
- `ambit key set` also writes the new key into the files that `ambit connect` wrote for that address and that hold the key: the opencode 2 key file and the `claude-desktop-mcp` header file.
- Console, **Keys**: the opencode tab shows the opencode 2 steps (the key file, the config, the service restart), with opencode 1 under **Version**. The MCP tab's opencode block reads the key file too.
- Console, **Keys**: choose a key's name to open its page: name, scope, dates, last use, owner, `ambit key set`, and the **Connect a tool** steps again, with `ambit_...` where the key goes. The console still shows a key only once.
- **Prompt guard on the model path (`llm.promptGuard`), off by default.** The gateway checks the prompt of every chat, messages and responses request before it reaches a model, with patterns built into the gateway (card numbers, US Social Security numbers, email addresses, phone numbers), your own regular expressions, and an optional webhook in your cluster. Three modes: `audit` (the default when turned on: record what would be refused, change nothing), `reject` (403 with your message; the model is not called and the prompt is not charged to daily budgets) and `mask` (matches replaced before the model sees the prompt). The prompt text never leaves the cluster. The Audit page shows "Refused by prompt guard", "Prompt guard would refuse" and "Masked by prompt guard", apart from access-rule refusals; no record holds the matched text. Answers and embeddings are not checked. See [Prompt guard](docs/concepts.md#prompt-guard).
- **A `ModelRouter` of type `LLM` sends its classifier model only text that passed the prompt guard.** The gateway asks `ambit-router` for the label before it runs the prompt guard, so a prompt the guard refuses or masks used to reach the classifier model unchanged. With `llm.promptGuard` in mode `reject` or `mask`, `ambit-router` now applies the same patterns, built-in patterns and webhook, from the same Helm values, before it calls the classifier: a refused prompt is not sent (route reason `guard`), and a masked prompt is sent masked. In mode `audit` nothing changes. The webhook Service must accept connections from the `ambit-router` pods. See [Prompt guard](docs/concepts.md#prompt-guard).
- **The prompt guard's refusal is a JSON error.** Mode `reject` answers with `{"type": "error", "error": {"type": "permission_error", "code": "prompt_guard", "message": "<rejectMessage>"}}` and `content-type: application/json`, which OpenAI and Anthropic clients both read as an error (it was plain text).
- **Audit-only mode: the summary's "refused" count no longer includes refusals by the prompt guard.** They are not access refusals. The Audit page still lists them as "Refused by prompt guard".
- Audit: MCP app requests, approvals, denials, approvals of changed tool definitions, and refused attempts (for example a viewer who tries to approve, or a self-approval) are now audit records. They are in ClickHouse `otel_logs` (`ambit.kind = app-approval`, kept for `evidence.retention`), on the Audit page under the new search "MCP app requests and approvals" with CSV export, and in `GET /api/audit?approvals=true`. Each step also writes a Kubernetes Event on the `ServerRequest` or `Server` (#112).
- Alerts: `AmbitConsoleAuditSendFailed` fires when the console cannot send these records to the collector (metric `ambit_console_audit_send_failures_total`, on the new console metrics port 8084 with `evidence.enabled`).
- Each compression record (one per tool result text the guard shortened or compressed, with `evidence.enabled`) now names the caller and the call: the caller's email and key ID, the tool, the index of the text, and `ambit.call_id`, a random ID that the gateway's record of the same call also has. The record still holds no content. New Helm value `protection.compressionAudit.caller` (default `true`); `false` keeps the email and key ID out of the records. See [Compliance](docs/compliance.md#limits). Before a downgrade below 0.5.0, read [Upgrading](docs/upgrading.md).
- The Audit page shows which tool calls had their result shortened or compressed by the guard: a "shortened" or "compressed" tag on the call's row and the sizes before and after (for example "Result shortened: 37.2 KB → 9.8 KB (shorten, logs, 14 parts left out)"). `GET /api/audit` gives the same facts in a new field `compression`, and the Audit CSV has three new columns at the end: `result_bytes_in`, `result_bytes_out` and `compression`. A record of the guard is never a row of its own on the Audit page. See [Compliance](docs/compliance.md#where-the-evidence-is).
- Evidence exports, part 3: admins can download an access review for a date, `GET /api/evidence/access.zip?date=2026-12-31`: `grants.csv` (one row per AccessRule, who and what in force at the end of the date, from the controller's access snapshots, with argument limits, the rules version and the access mode), `keys.csv` (personal and service account keys alive at the end of the date), `people-seen.csv` (people whose calls carried each group in the 90 days before) and `manifest.json` (the snapshot used and every snapshot of the day). Group membership comes from your identity provider; the manifest says so. Access reviews are available from the upgrade to 0.5.0 on.
- Evidence exports, part 1: admins can download the audit log of a period as one ZIP file, `GET /api/evidence/audit.zip?from=2026-10-01&to=2026-12-31[&email=...]` (dates are whole UTC days, both included; at most `evidence.exports.maxDays`, default 366, and `evidence.exports.maxRows`, default 5,000,000 rows). The ZIP holds `calls.csv` (every gateway record, with the identity, key ID, rules version, prompt guard action and, for wrong-key requests, the client address), `daily-counts.csv` (records per UTC day, to make a gap visible), `app-requests.csv` (MCP app requests and decisions) and `manifest.json` (rows and SHA-256 of each file, the exact SQL, the audit retention read from the table and the oldest record kept). Each export is recorded with the ZIP's SHA-256; `GET /api/evidence` lists them. The Settings → Evidence page follows in a later change.
- Evidence exports, part 2: admins can download the offboarding evidence of a period, `GET /api/evidence/offboarding.zip?from=…&to=…`: `offboarding.csv` (one row per offboarding record, with the last accepted call before, the number of calls the gateway accepted from 5 s after the offboarding until the export, which should be 0, and the first refused call after), `grants-revoked.csv`, `calls-after.csv` (each accepted call after the offboarding; an empty file is the good result), `key-events.csv` (key and service account key revocations of the period) and `manifest.json` with each source's available period. Without `evidence.enabled` the audit columns are empty and the manifest says so.
- Evidence exports: the audit export ZIP gains `compression.csv` (one row per compression record of the guard: call ID, caller, server, tool, mode, sizes; never content), and `calls.csv` and `calls-after.csv` gain a last column `call_id`, which links a call to its compression records (#348).
- Console: new page **Settings → Evidence** (admins only). Pick an export (access review for a date, offboarding or audit log for a period; the default is the last full quarter) and download it in three clicks. The page shows the audit retention and the oldest record kept (in red when the period starts before it), says when a date has no access snapshot, shows the ZIP's SHA-256 after each download to send to the auditor, and lists the export history. New guide: [Do a quarterly access review](docs/guides/access-review.md). `docs/compliance.md` describes the three exports and points SOC 2 CC6.2, CC6.3, CC7.3 and ISO/IEC 27001 controls 5.18 and 8.15 to them.
- With `evidence.enabled`, the controller records the AccessRules in force in the audit store (`otel_logs`, `ambit.kind` = `access-snapshot`): when a rules or access mode change is active, when only an argument limit changes, at start, and once a day at 00:05 UTC. These records are the base of the coming evidence exports ("who may use what on date D"); see "Access snapshots" in `docs/compliance.md`. A new alert, `AmbitControllerRecordsDropped`, fires when a record could not be sent.
- MCP guard: a card number is now masked when a date, time or other short number stands next to it, as in a log line `2026-11-17 10:00:01 4111 1111 1111 1111` or a card followed by its expiry date or CVV (#295).
- MCP guard: the default masks find more written forms: card numbers with dots, runs of spaces or full-width digits; foreign resident registration numbers (7th digit 5 to 8); resident registration numbers and US Social Security numbers without a dash or with spaces, when a label such as `RRN`, `주민등록번호` or `SSN` stands just before them; and emails URL-encoded as `%40` (#296). The placeholders are the same (`<NATIONAL_ID>`, `<CARD_NUMBER>`, `<EMAIL>`); more text is masked.
- MCP guard: fewer ordinary numbers are masked as card numbers: a number that starts with 0, 1, 7, 8 or 9 (for example a Unix time in milliseconds) is not a card number, and a number written in groups must start with a group of 4 digits and use one kind of separator, as cards are printed (#296).
- MCP guard: a tool result that is not a JSON object is withheld instead of passed unchecked (#333).
- Audit log: the text of an MCP server's JSON-RPC error (`mcp.error.message`) is no longer stored in ClickHouse or written to the gateway's log, because it can hold personal data the guard does not see; `mcp.error.code` stays (#335).
- Docs: concepts.md and compliance.md list the written forms each default mask finds, and say that JSON-RPC errors, log and progress notifications, and sampling or elicitation requests from an MCP server reach the client unmasked, because the gateway sends only tool results to the guard (#333).
- Argument limits: a limit on an argument now also holds for every letter case of its name (`Query`, `QUERY` for `query`), because MCP servers written in Go read those as the same argument (#334).
- Argument limits: `notContains` treats runs of spaces, tabs and new lines, and SQL comments (`/* ... */`), as one space, so `DROP  TABLE` and `DROP/**/TABLE` are refused by `notContains: [DROP TABLE]`. The text inside a comment is checked too (#301).
- MCP guard: masking now also reads object keys and numbers in structured content and `uri` values; a masked number becomes the placeholder text, and a result whose keys mask to the same text is withheld (#298).
- MCP guard: results of `resources/read` and `prompts/get` are masked like tool results; the gateway sends them to the guard (#297).
- MCP guard: when the guard cannot read a `Server`, its tools are hidden and calls refused instead of passed without tool pinning (#300).
- Tool pinning: a shared server (no `connection`) whose tools have not been read yet now has its tools hidden and refused until they are read. A server with `connection` whose tools no admin's account has read stays usable, and now shows that tool pinning is off: condition `ToolsPinned=False`, reason `NotPinned`, and "Tool pinning off" on the Servers page (#300).
- Argument limits: a limit can now set `min` (a number at least this value) next to `max`. A limit with only `max` still allows 0 and negative numbers, as before. The access rules page offers "at least" (#302).
- Tool pinning now also covers a tool's title, output schema and standard annotations (`readOnlyHint`, `destructiveHint` and the others), so a server that changes them after approval has the tool hidden until an admin approves it again. Approvals made before the upgrade carry over when the tool's name, description and input schema are unchanged; see Upgrading (#299).
- Service accounts (#83): identities for CI jobs and background agents, named `<name>@svc.ambit.internal`. An admin creates one under **Settings → Service accounts** with exactly one group and a description, and gives it up to 2 keys (ordinary `ambit_` keys, shown once, with environment variable and GitHub Actions steps). AccessRules (`groups` or `users`), Budgets and Audit see the account as one person of its group; Audit marks its calls as `service account`. Its keys do not stop for inactivity and are not touched when a person is offboarded, except that a key stops within 7 days when the admin who issued it is offboarded (rotate it). Names are never reused. The account page warns about keys not used for 30 days. See docs/service-accounts.md.
- New console endpoints for admins: `GET` and `POST /api/admin/service-accounts`, `DELETE /api/admin/service-accounts/{name}` and `POST /api/admin/service-accounts/{name}/keys`. Keys are revoked with the existing `DELETE /api/admin/keys/{id}`.
- New Helm values: `serviceAccounts.enabled` (default `true`; `false` is the emergency stop for service account keys at the gateways), `serviceAccounts.maxDays` (default `90`) and `serviceAccounts.exposureDays` (default `7`).
- Changed: `allSignedIn: true` in an AccessRule grants every person, but no service account. A service account gets only what a rule names by its group or identity. See docs/upgrading.md.
- The gateways refuse a token whose email (or, with `requireEmail: false`, whose subject) ends with `@svc.ambit.internal`; the console refuses such a sign-in, and SCIM refuses such a user.
- Security: the CLI, the console image and the test images are built with Go 1.27.4 (was Go 1.27.2 for the CLI and Go 1.27.3 for the console image). This fixes GO-2026-6859 (`net/http`) and GO-2026-6809 (`crypto/x509`). The console also uses `github.com/andybalholm/brotli` v1.2.7 and `github.com/klauspost/compress` v1.20.3 (through clickhouse-go v2.51.0, #309), which fix GO-2026-6888 and GO-2026-6865. `govulncheck ./...` reports no called vulnerability (#357).
- **A model request with no key says so.** A request to the LLM gateway with no Ambit key and no token (or an empty one, such as `Authorization: Bearer ` with nothing after it) still gets 403, now with the message "authorization failed: no Ambit key or token was sent", which says how to send a key and where to make one. The body is in the API's error format (Anthropic's for `/v1/messages`, OpenAI's for the others). A wrong key, a wrong token and a model the access rules refuse keep their answers (#321).
- The docs page "Install locally by hand" moved from `/docs/local-up` to `/docs/install-by-hand`, so it no longer reads as the page of `ambit local up`. The old address redirects to the new one (#320).
- `ambit connect opencode` with opencode 1, after a connect for opencode 2, now replaces Ambit's opencode 2 entry and deletes the opencode 2 key file. Before, it stopped with "uses the opencode v2 config format" (#305).
- A failed `ambit connect` no longer leaves an empty folder that it created for a new file (#305).
- `ambit connect` stops when a config file is a link to a file that does not exist, and says so; before, it replaced the link with a plain file (#257).

## 0.4.0 (2026-11-16)

### What is new

- **agentgateway v1.7.0.** The gateway is agentgateway v1.7.0 (was v1.6.0). A model call that the gateway refuses
  itself (403 for a model the person may not use, 404 for a model that does not exist) now shows on the Audit page
  the person who made the call; before, these rows had no person (issue #87).
- **Per-minute request limits.** A Budget can now limit requests per clock minute (UTC):
  `userRequestsPerMinute` (each person) and `groupRequestsPerMinute` (the whole group). A request counts when it
  arrives, also when it is then refused, so many requests sent at the same time all count. The console's Budgets page sets them
  (issue #85). See [Budgets](docs/budgets.md).
- **More on the Audit page.** A refused model call names the model the person asked for, `/v1/models` calls show as
  "Model list", and a second search lists requests made with a wrong, revoked or expired key (issue #117). In
  audit-only mode, a served call that no access rule judges is shown as "Served, no verdict" (issue #136).
- **Model keys in the console.** An admin can change a model's API key (**Change key**) and delete a model
  (**Delete**) on the Models page, also in GitOps mode (issues #166, #167). Add model and Change key accept AWS keys
  for Bedrock and a Google service-account key file for Vertex AI (issue #168). The console never shows a stored key.
- **The Savings page subtracts the classifier's cost.** For a ModelRouter of type `LLM`, the routing saving is now
  net of what the classifier calls cost; a router whose classifier costs more than it saves shows a negative saving
  (issue #216).
- **Command-line tool (`ambit`):**
  - `ambit key set --url <address>` stores a key in the keychain without connecting a tool.
  - `ambit connect claude-desktop-mcp --url <MCP address>` connects Claude Desktop through `mcp-remote`;
    `ambit disconnect claude-desktop-mcp` removes it.
  - `ambit connect` and `ambit disconnect` are safer: a move to a new address deletes the old key when no tool uses
    it, two runs at the same time do not lose state, and `ambit disconnect --revoke` revokes each deleted key at the
    console, so it stops working at once (the console's new endpoint `DELETE /api/keys/self`).
  - `ambit lint <file or directory>` warns on AccessRules that give wide access.
- **Signed images and npm trusted publishing.** The console image is signed with cosign (keyless, Sigstore) from
  this release; see "Verify the image signature" below. The npm packages are published through npm trusted
  publishing (GitHub OIDC).
- **Docusign preset version 2**, for Docusign's MCP server that now answers a request without a token with HTTP 401.
  An app made from version 1 does not change.
- **New page: [Performance](docs/performance.md).** On one reference laptop with a local kind cluster (2026-11-10),
  the gateway added 1.3 ms (personal API key) and 1.4 ms (company token) at the median (p50) to a model call at 10
  requests per second, and 1.4 to 4.3 ms at the median to an MCP tool call. These are numbers from one machine, not a guarantee; `test/bench.sh`
  repeats the measurement on your cluster.
- **New guide: [Run agents in a sandbox such as OpenShell](docs/guides/sandbox-openshell.md).** It makes the Ambit
  gateway the only model endpoint of an agent in an OpenShell sandbox.

### Upgrade notes

- **Apply the new dependency CRDs first** (`crds.yaml` of this release, with agentgateway v1.7.0's CRDs), then
  upgrade `ambit-crds`, then `ambit`. See [Upgrade and uninstall](docs/install.md#upgrade-and-uninstall) and
  [Upgrading](docs/upgrading.md). The agentgateway CRDs only gain fields, so objects you have stay valid.
- **The Budget CRD has two new optional fields**, `userRequestsPerMinute` and `groupRequestsPerMinute`. Existing
  Budgets need no change, and an older controller does not know the new fields.
- **The policy `ambit-llm-usage` is removed.** The controller deletes this generated AgentgatewayPolicy during the
  upgrade (issue #261). agentgateway v1.7.0 reports token usage for every streamed request itself, so dollar limits
  still charge streamed answers.
- **Embeddings requests count against daily request limits after the answer**, like other requests. An embeddings
  request that the gateway refuses (403 or 429) no longer counts. Per-minute limits count every request when it
  arrives.
- **Some answers change.** A tool the person may not use is answered `unknown resource` (before: `Unknown tool:
  <name>`). Gateway errors no longer include internal details; the status codes are the same. Every streamed chat
  request ends with a usage chunk, also when the client set `stream_options.include_usage` to false. `/v1/messages`
  requests to OpenAI's own API are sent as Responses requests. The text of a Budget refusal (429) no longer says
  "daily", and `Retry-After` is the reset of the limit that refused.
- **No new chart values.** The console needs two more rights, which the chart adds: delete Models, and patch the
  model key Secrets.
- **With an external ClickHouse**, the console creates a third summary table, `ambit_classifier_daily_v1`, and its
  view. The user needs no rights beyond those of 0.3.0.
- **Audit rows written before the upgrade keep their caller-less model refusals.** Only refusals after the upgrade
  show the caller.

### Verify the image signature

With cosign 2.0 or newer:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.4.0 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The command fails for an image that the release workflow did not sign on a `v*` tag. Releases before 0.4.0 are not
signed. See [Supply chain](docs/compliance.md#supply-chain).

### Known limits

- The Databricks and PagerDuty presets are still not verified and not offered in the console: their test accounts
  do not work (issue #244).
- In one benchmark run (MCP tool calls with masking, 50 requests per second), all 3,000 requests through the gateway
  failed. The other runs of the same case had no errors, and the cause is not known (issue #274).
- The test mock model in `test/llm/mock.yaml` does not end a streamed answer with `finish_reason`, so a coding agent
  pointed at it sends requests without end (issue #275). Real providers are not affected; this is a test tool only.

### All changes

- Audit page: in audit-only mode, a served model request or tool call that no access rule judges (its mark is `n/a`) is now shown as a call, "Served, no verdict", instead of being sorted with protocol messages.
- `ambit connect claude-desktop-mcp --url <MCP address>` writes the `mcp-remote` entry to `claude_desktop_config.json` and the key to the header file `~/.ambit/mcp-headers.txt` (mode 0600); `ambit disconnect claude-desktop-mcp` removes both.
- `ambit connect` to a new `--url` deletes the stored key of the old address when no tool uses it any more, and prints the line to revoke it.
- `ambit connect`, `disconnect` and `key set` take a lock file, so two runs at the same time do not lose a record of the state file.
- `ambit disconnect opencode` without a state file looks for the shell function in the bash, zsh and fish profiles, not only in the profile of the current `$SHELL`.
- `ambit disconnect` prints each deleted key at once, so a failure to delete a later key does not hide the earlier ones.
- A key stored with `ambit key set` stays when the last tool that uses its address is disconnected or moved to another address; only `ambit disconnect --all` deletes it.
- Console: Add model and Change key accept AWS keys for Bedrock (access key ID, secret access key, optional session token) and a Google service-account key file for Vertex AI. The console stores them in the Secret `ambit-llm-<name>` and never shows them. Tested with fake keys only (#168).
- Console: an admin can change a model's API key on the Models page (**Change key**). The console writes the new key into the same Secret `ambit-llm-<name>` that it created when the model was added, also in GitOps mode, and never shows it. Secrets made outside the console are not changed (#166).
- Console: an admin can delete a model (**Delete**). The console refuses while an access rule, a model router or another model's fallback names the model. In Direct mode it deletes the Model and the key Secret the console created; in GitOps mode it opens a pull request, and the key is listed under **Keys without a model** once the Model is gone (#167).
- Console: **Unfinished additions** on the Models page is now **Keys without a model**. Remove key now also checks the Secrets of a model's `additionalEndpoints`.
- `ambit key set --url <address>` stores a key in the keychain without connecting a tool, so that `ambit key print` can serve a helper such as the `headersHelper` of a managed Claude Desktop.
- `ambit lint <file or directory>...` warns on AccessRules that give wide access: `allSignedIn: true`, and a server without a `tools` list (every tool, including tools added later). `--strict` exits 1 when there is a warning.
- Docusign preset version 2: the Docusign MCP server now answers a request without a token with HTTP 401 and OAuth resource metadata (before: 403). Nothing changes for an app made from version 1; its URLs and scopes are the same.
- Release images are signed with cosign (keyless, Sigstore) from 0.4.0. `docs/compliance.md` (Supply chain) shows the `cosign verify` command.
- The release publishes the npm packages through npm trusted publishing (GitHub OIDC); the stored npm token stays only as a fallback until a release has published without it.
- The console endpoint `DELETE /api/keys/self` revokes the key that is sent as the bearer token, and only that key. It reads no session cookie, is rate limited (30 a minute per console process), and writes the History action `revoke-self`.
- `ambit disconnect --revoke` revokes each key it deletes at the console, so a key stops working at once.
- Savings: the routing figure is now net of the classifier. For a ModelRouter of type `LLM`, ambit-router puts the classifier call's input and output tokens on the request, the audit record keeps them, and the Savings page subtracts their cost at the classifier Model's price. The router table shows the classifier's cost, and a router whose classifier costs more than it saves shows a negative saving. Classifier calls that time out, and days before this version, are not counted (#216).
- Embeddings requests now count against daily request limits after the answer, like all other requests. An embeddings request that the gateway refuses (403 or 429) no longer counts. Per-minute limits are unchanged: they still count every request when it arrives.
- Ambit no longer creates the policy `ambit-llm-usage`; the upgrade deletes it. The gateway (agentgateway v1.7.0) turns usage reporting on for every streamed request itself, so dollar limits still charge streamed answers.
- The Audit page names the model a person asked for when the gateway refused it (403 or 404), and shows `/v1/models` calls as "Model list" (issue #117).
- The Audit page has a second search: requests made with a wrong, revoked or expired key. They have no person; each row shows the time, path, status, the gateway's reason and the client address. The API is `GET /api/audit?invalidKey=true&from=&to=`.
- New page [Performance](docs/performance.md): the time the Ambit gateway adds to a model call and to an MCP tool call, measured on one reference machine, and `test/bench.sh` to repeat the measurement.
- The gateway is agentgateway v1.7.0 (was v1.6.0). Apply the new third-party CRDs before you upgrade the chart (`kubectl apply --server-side -f deploy/crds/`); see [Upgrading](https://ambitproject.dev/upgrading).
- A model call that the gateway refuses itself (403 for a model the person may not use, 404 for a model that does not exist) now appears on the Audit page under the caller. Before, these rows had no caller (issue #87).
- A tool call to a tool the person may not use is now answered `unknown resource` (it was `Unknown tool: <name>`), the same answer as for a tool that does not exist. The Audit page still shows it as refused by policy.
- Every streamed chat request now ends with a usage chunk (token counts), also when the client set `stream_options.include_usage` to false. Before, only people in a group with a dollar limit got it.
- `/v1/messages` requests to a Model with provider `OpenAI` and no `baseURL` (OpenAI's own API) are now sent to OpenAI as Responses requests, not Chat Completions. Thinking blocks from earlier turns are not sent to OpenAI in either format.
- Gateway error answers no longer include internal details such as addresses or upstream error text. The status codes are unchanged.
- New guide [Run agents in a sandbox such as OpenShell](docs/guides/sandbox-openshell.md): an OpenShell provider profile that makes the Ambit gateway the only model endpoint of an agent in a sandbox, tested with OpenShell v0.1.7 and opencode on 2026-11-10. The "When not to use Ambit" list says that Ambit does not confine what an agent does on a machine.
- Budgets can limit requests per minute: `userRequestsPerMinute` (each person) and `groupRequestsPerMinute` (the whole group), per clock minute (UTC). A request counts when it arrives, also when it is then refused, so a burst cannot get past the limit. The console's Budgets page sets them (issue #85).
- The text of a Budget refusal (HTTP 429) no longer says "daily": it covers per-minute and daily limits. `Retry-After` is the reset of the limit that refused: the rest of the minute for a per-minute limit, which is checked first, or the time to midnight UTC for a daily limit.
- The homepage shows the latest released version, read from `CHANGELOG.md` at build time, instead of a fixed `v0.1.0`. The README badges show the latest release and the license.

## 0.3.0 (2026-11-09)

### What is new

- **Model fallback and load sharing.** A Model can name other Models in `fallback` and extra servers in
  `additionalEndpoints`. When a server answers 5xx or 429, the next server or Model answers the request. Several
  servers of one Model share the requests. Access rules, budgets and the audit record follow the Model that
  answered. See [Fallback and several servers](docs/providers.md#fallback-and-several-servers).
- **Smaller MCP tool results.** An admin can set `resultCompression` on a `Server` (`off`, `lossless` or `shorten`).
  Smaller tool results mean fewer input tokens in every later turn. Measured on 2026-11-02 with opencode 2.1.4 and
  Codex 0.159.3 (model openai/gpt-4.1-mini, 3 runs): `shorten` used 49% fewer input tokens per session with opencode
  and 31% fewer with Codex; `lossless` used 16% and 3% fewer. In 20 test questions, no answer was lost with
  `lossless`, and `shorten` answered as well as no compression. It is off by default. See
  [Compressing tool results](docs/concepts.md#compressing-tool-results).
- **Savings page** (Evidence → Savings, admins only). It shows what compression and model routing saved in the last
  30 days, in estimated tokens and dollars, by day, group, server and router. It needs `evidence.enabled`. See
  [Savings](docs/savings.md).
- **Servers from an image, with each person's own sign-in.** A `Server` that runs an image over HTTP can now have a
  `connection`: each person signs in to the vendor with their own account, and Ambit passes that person's token to
  the container through ToolHive's proxy. A Server that runs an image can also set `env` (values or Secret keys) and
  `args` for its container.
- **Masking handles large tool results.** `ambit-guard` accepts tool results up to 32 MiB (before: 4 MiB) and no
  longer runs out of memory at about 12 MiB.
- **Two privacy fixes for Presidio users.** (1) Setting Presidio no longer turns off the built-in masks (Korean
  resident registration numbers, US Social Security numbers, card numbers, emails); the built-in masks run first
  and Presidio adds to them (issue #189). (2) While Presidio is set, JSON tool results are not compressed, because
  compressed JSON hid most names from Presidio: the share of names found fell from 93.2% to 10.0% (issue #207).
- **Fixes:** the Zoom preset no longer fails the nightly contract check by mistake, and Codex no longer logs
  `failed to decode models response` (the gateway answers its `/v1/models` request in the shape Codex reads).

### Upgrade notes

- **Upgrade both charts, `ambit-crds` first.** The CRDs of `Model`, `Server` and `ServerRequest` have new optional
  fields: `fallback` and `additionalEndpoints` on a Model; `resultCompression`, `env` and `args` on a Server and in
  the server part of a ServerRequest.
  An older controller does not know them. Existing objects need no change.
- **The `ambit-guard` memory limit is now 512 MiB** (before: 128 MiB), set by the new value
  `protection.memoryLimitMiB`. The memory request stays 32 MiB, so scheduling does not change. A large tool result can
  make the guard use up to 512 MiB on its node.
- **New chart values** (all optional, with defaults): `protection.memoryLimitMiB` (512),
  `protection.presidio.timeout` (`10s`), `evidence.summaryRetention` (`26280h`, three years),
  `console.savings.referenceInputPricePerMillion` (empty). `protection.presidio.anonymizerURL` is no longer used; an
  existing value is accepted.
- **With an external ClickHouse**, the Savings page needs more rights for the ClickHouse user: `CREATE VIEW`,
  `ALTER` (modify TTL) and `SELECT` on `system.tables`, in addition to what it had.
- **A Model with `baseURL`** (a server you host) that lists `additionalEndpoints` must give each of those entries its
  own `baseURL`. Ambit refuses the Model otherwise.

### Known limits

- The Savings page counts from the day the summaries are created after the upgrade. There is no backfill of older
  days. All its numbers are estimates, and routing savings do not subtract the classifier's cost (issue #216).
- Compression changes the text of a tool result. Codex sends the model `structuredContent`, not the text, so for a
  tool that returns both, compression does not help with Codex. opencode 2.x in its default mode sends neither.
- `ambit-guard` refuses tool results larger than 32 MiB.
- A `Server` that runs a `stdio` image cannot have a `connection`.
- The nightly contract check of the DocuSign preset fails, because DocuSign's server does not ask an unauthenticated
  request to sign in (issue #222). The preset itself passed the live check for this release.
- The console no longer offers the Databricks and PagerDuty presets: their test accounts stopped working, so they
  could not pass the live check before this release (issue #244). A `Server` you already made from either preset is
  not changed.

### All changes

- Changelog entries are one file per pull request in changelog/unreleased/.
- CI: the image is built in its own job, and e2e runs in more parallel parts; a full run takes about 17 minutes instead of 26.
- Docs: Compressing tool results now has measured savings with opencode and Codex, and says which part of a tool result each client sends to the model: Codex sends `structuredContent` and not `content[].text`, so compression of the text does not help for a tool that returns both.
- A Model's `fallback` answers a request for the Model's name only for people who may use both Models. A person who may use the fallback but not the Model gets 403 for the Model's name, whether the Model works or fails.
- When a Model has a `baseURL` (a server you host), every entry in `additionalEndpoints` needs its own `baseURL`. Ambit refuses the Model otherwise, so no prompt can reach the provider's public server by mistake.
- Guard: with `evidence.enabled`, `ambit-guard` writes one record to the audit trail for each tool result text it compresses (Server, type, bytes before and after, the caller's groups; no email, no content). The coming Savings page counts them. A new `AmbitGuardRecordsDropped` alert (with `alerts.enabled`) shows when records were dropped. No call is changed or slowed by this.
- Savings page (Evidence → Savings, admins only): what tool result compression and model routing saved in the last 30 days, in estimated tokens and dollars, for each day, group, server and router. Every figure is labelled as an estimate. Compression dollars use each group's own average input price, else `console.savings.referenceInputPricePerMillion`, else tokens only. One control, "Later turns that carry each result" (default 0), shows what a result that is sent again would add; Ambit does not measure that number. Routing is measured against the most expensive priced model each router can choose, and does not subtract the classifier's cost. It counts from the day the summaries were created; there is no backfill. See Savings in the docs.
- Evidence: with `evidence.enabled`, the console creates two daily summary tables in ClickHouse (`ambit_llm_daily_v1` and `ambit_compress_daily_v1`) and a read-only admin API `GET /api/savings` that reads them. The summaries hold counts only (no email, no content) and are kept for the new value `evidence.summaryRetention` (default `26280h`, three years). They count from the day they are created. With an external ClickHouse, the user also needs `CREATE VIEW`, `ALTER` (modify TTL) and `SELECT` on `system.tables`. The new value `console.savings.referenceInputPricePerMillion` sets the price used for groups without priced LLM requests. The page that shows this comes in the next release note.
- Tool result compression: an admin can set `resultCompression` (`mode: off`, `lossless` or `shorten`) on a `Server` to make its tool results smaller before the client stores them, so each later turn costs fewer tokens. It works on JSON, CSV and tables, YAML, logs and test output; other text is not changed. `lossless` removes only layout. `shorten` also leaves out repeated log lines, passing tests, YAML comments and `managedFields`, marks each cut, and tells the model to call the tool again with a narrower query. It is off by default, runs before masking, and a fault in a compressor never fails a call. See Compressing tool results in Concepts.
- Guard: `ambit-guard` serves Prometheus metrics (`ambit_guard_compress_*`) on port 8081, the chart adds a `PodMonitor` for them and an `AmbitGuardCompressionFailing` alert when `alerts.enabled`, and a panic in the guard now fails one call instead of ending the process (which made every MCP call fail until the pod restarted).
- Masking: ambit-guard now accepts tool results larger than 4 MiB (the gRPC limit is 32 MiB). With the default memory limit, results up to 10 MiB were masked in a test; larger ones can make the guard run out of memory (see Masking in Concepts).
- Masking with Presidio: a tool result is sent to the analyzer in a few large calls instead of two calls per string, and Ambit replaces the findings itself. The anonymizer is no longer called. The new value `protection.presidio.timeout` (default 10 s) limits all analyzer calls of one result.
- Masking with Presidio: the built-in masks (Korean resident registration numbers, US Social Security numbers, card numbers, emails) now run first, and Presidio adds to them. Before, setting Presidio turned the built-in masks off.
- A Server can now have a `connection` (each person's own sign-in) and an `image`, when the image talks HTTP (`transport: streamable-http` or `sse`). Before, `connection` needed a `url`. A `stdio` image with a `connection` is still refused, with a clearer message. The person's token reaches the container through ToolHive's proxy. The console's "request an app" form accepts the same combination.
- A `Server` that runs an image can now set `env` (inline values, or a key of a Secret) and `args` for its container. Names that ToolHive sets are refused.
- A `Server` that runs an image and has a `connection` can now have its tools listed: bind the Connection (`serverURL`) to the address of the server's ToolHive proxy (`http://mcp-<name>-proxy.<namespace>.svc:8080/mcp`). Before, such a server was refused by a bound Connection and its tools could not be read. The console is now allowed to reach the proxy of a server for this.
- A Model can list other Models in `fallback` and extra servers in `additionalEndpoints`: when a server returns a 5xx or 429 response, the request is answered by the next server or Model, and several servers of one Model share the requests. Access rules, budgets and the audit record follow the Model that answered. See Model providers.
- Masking with Presidio: while `protection.presidio.analyzerURL` is set, the guard no longer compresses JSON tool results (issue #207). Removing the spaces in JSON lowered the share of names Presidio finds from 93.2% to 10.0%, so names reached the client unmasked. JSON now keeps its original layout; logs, tables, YAML and test output are still compressed. The new outcome `skipped_presidio` of `ambit_guard_compress_results_total` counts these results.
- Masking: `ambit-guard` now uses less memory for a large tool result, and the new value `protection.memoryLimitMiB` (default 512) sets its memory limit. Before, a result of about 12 MiB made the guard run out of memory and restart, and every MCP call failed while it restarted. Results up to the 32 MiB message limit are now masked (see Masking in Concepts).
- Preset check: the nightly contract check accepts resource metadata that the server names on another host (Zoom does this), if the metadata's `resource` is the server's URL or a parent of it and the address is https. This fixes the false failure for the Zoom preset.
- Codex: the gateway answers Codex's request for the model list (`GET /v1/models?client_version=...`) with `{"models":[]}`, the shape Codex reads. Codex no longer logs `failed to decode models response`. Other clients get the same OpenAI list as before.
- Savings page: the group chart now shows each group's share of the total instead of dollars that looked larger than the total, and says that people in several groups count in each group. "Counted since" now shows the oldest day the summaries hold, so it never conflicts with the chart.
- Usage page: reads the daily LLM summary table for the days it holds completely, instead of scanning every audit record. The numbers are the same; the page is much faster with a large audit trail. Days before the summary began still come from the audit records.
- The console no longer offers the Databricks and PagerDuty presets in its app list. Their test accounts stopped working, so they could not pass the live check before this release. A `Server` you already made from either preset is not changed. They come back when they pass the live check again.

## 0.2.3 (2026-10-18)

- Access rules can name people (`users`, email addresses) as well as groups.
  People are matched by a verified email (`accessRules.usersRequireVerifiedEmail`, default true); `ambit check --production` warns (P12) when it is false.
  Upgrade the controller and the ambit-guard together (the chart does this). An older guard does not know `users` and does not apply argument limits for people listed there.
- The LLM gateway answers 404, not 403, for a path it does not serve (for example /v1/v1/messages from a doubled base URL, or /v1/messages/count_tokens), with or without a key; the body names the path.
- GitOps mode: an app request shows Pull request open until its pull request is merged, and only then Approved; if the pull request is closed without a merge, the request goes back to waiting and can be approved again.
- ambit check --deep no longer fails P4 and P11 when a provider answers 429 or 5xx: it tries the next Ready model (up to 3) and names the models it tried. If every model failed that way, the result is Unknown.
- With HTTPS on, plain HTTP requests to the MCP host now redirect to HTTPS, like the console and LLM hosts.
- The console refuses an access rule that grants exactly what another rule grants.
- The access rule form suggests known group names as you type and says that groups come from your identity provider.
- The console sign-in page tells you where to find the bootstrap admin password if you lose it.
- ambitproject.dev page views reach PostHog, and the site's own fonts load; the site's Content-Security-Policy blocked both in 0.2.2.
- The changelog moved to its own menu, Releases, with one page per version and an RSS feed.
- The by-hand local install and Install on your cluster pages install 0.2.2; they still installed 0.1.0, and the quick start's go install named 0.2.0. The by-hand page is now named Install locally by hand and is under Reference.
- Connect your coding agents is now under Getting started, right after the Quick start; its first steps follow the console's Keys page, and the button name is Create key.
- The top menu no longer has Quick start; it is the first page under Docs.
- Admins can add a model in the console, with the API key typed in the console or taken from an existing Secret.
- CI: the CLI snapshot build is named after the newest release tag, not a site deploy tag.

## 0.2.2 (2026-10-17)

- The website has a changelog page, [ambitproject.dev/releases](https://ambitproject.dev/releases), made from CHANGELOG.md.
- The `ambit local up` section of the quick start is shorter and states the order in which the OpenRouter key is chosen.
- The console box "Connect a tool" (Keys page) shows the `ambit connect` command first for Claude Code, Codex, opencode and Cursor; the manual steps are shorter and come second.
- The three guides (coding tools; Codex, opencode and Hermes; other agents) are now one shorter page, "Connect your coding agents", at `guides/coding-tools`. The two old addresses redirect to it.
- ambitproject.dev counts page views with PostHog, without cookies or local storage, on the production site only.
- Maintainers: CI runs each job only when files it builds or tests change.

Upgrade: nothing to do. The charts and the API are unchanged; the console image has the new "Connect a tool" box.

## 0.2.1 (2026-10-16)

- The `ambit` command-line tool is now on Homebrew and npm for the first time: `brew install craftsman-apps/tap/ambit`
  and `npm install -g @craftsman-apps/ambit`. These two ways to install start with 0.2.1; for 0.2.0 use `install.sh`
  or `install.ps1`.
- The release builds the command-line tool for the tag that was pushed, and marks a release as the latest only when
  all of its command-line files are present.
- The Homebrew formula is written from the verified `checksums.txt` of the release.
- The npm packages are published by their absolute paths.
- Offboarding now applies while the controller waits for agentgateway to settle after a rule or mode change (see Security).
- A test of the key leader (`TestLeaderStartsTheTermAfterRepair`) failed now and then because it checked its result
  before the code under test had recorded it. The test now waits; the key leader did not change.

Upgrade: nothing to do. The chart is unchanged; the controller image has the offboarding fix.

Security: since 0.2.0, an offboarded person's sign-in token could keep working for up to about 3 seconds when an
access-rule change was being applied at the same moment; now offboarding applies at once. No security advisory was
published for this defect.

## 0.2.0 (2026-10-16)

- The `ambit` command-line tool, first released here. Install it with Homebrew (`brew install craftsman-apps/tap/ambit`),
  npm (`npx @craftsman-apps/ambit`), `install.sh` (macOS and Linux) or `install.ps1` (Windows). Commands:
  `ambit local up`, `local down` and `local password` (a local Ambit in a kind cluster), `ambit check` (including
  `--production`), `ambit validate` (checks Ambit YAML files), and `ambit version`. See [docs/cli.md](docs/cli.md).
- `ambit connect` and `ambit disconnect` set up Claude Code, Codex, opencode and Cursor to use your Ambit gateway
  with a personal key, and put the settings back. The key is kept in the keychain of your computer, or in a file
  with mode 0600, and never in a tool's config file. `ambit key print` prints the key for a tool that needs it
  (it refuses on a terminal unless you pass `--reveal`). `disconnect` does not revoke the key; revoke it in the console.
  On Windows PowerShell 5.1, `connect opencode` warns when the execution policy does not load profile scripts and
  prints the command to run. See [docs/guides/coding-tools.md](docs/guides/coding-tools.md).
- New guides: [Claude Desktop with Ambit's models](docs/guides/claude-desktop.md), [Claude Desktop with MCP tools](docs/guides/claude-desktop-mcp.md),
  [connect your coding agents](docs/guides/coding-tools.md),
  [Turn Ambit on without blocking anyone](docs/guides/audit-only.md), and the pages [install](docs/install.md),
  [CLI](docs/cli.md), [concepts](docs/concepts.md) and [compliance](docs/compliance.md).
- Known limitation: when the model router refuses a request (status 403 or 404), Ambit records the refusal but not
  who made it (an agentgateway v1.6.0 bug). See [Known limitations](docs/index.md#known-limitations).
- Audit-only mode (`access.mode: audit`): every signed-in request to a model or an MCP tool goes through, every tool is
  listed to everyone, and each audit record says whether the access rules in force at that moment would have refused
  it. The console shows a banner, a "would be refused" badge and filter, and a summary on the Audit page.
  `ambit check --production` has the new check P11. Sign-in, offboarding, budgets, argument limits and tool approval
  stay enforced. See [Turn Ambit on without blocking anyone](docs/guides/audit-only.md).
- Each change of a mode or of the access rules now waits until agentgateway reports it applied, and a change that is
  not applied within `access.activationTimeout` (120 s) shows `ModeSwitchStalled` or `RulesNotActive` on the
  AccessRules. `ambit local up` waits for the first rule to be Ready.
- `ambit connect` and `ambit disconnect` wait up to 60 seconds for the keychain (the unlock dialog of a Linux
  desktop); `ambit key print` still waits 2 seconds.
- Fix: `helm upgrade --reuse-values` from 0.1.0 works. A missing `access` value means `enforce`, an activation timeout
  of 120 s and a settle time of 3 s.

Upgrade: the AgentgatewayPolicy `ambit-access-log` is now written by `ambit-controller` (same name), so there is a
gap of about a second without an access-log policy during the upgrade, and a rollback to an earlier chart needs four
manual commands. See [docs/upgrading.md](docs/upgrading.md#to-the-release-with-audit-only-mode).

## 0.1.0 (2026-10-12)

First release. Ambit is Alpha software: the API is `ambitproject.dev/v1alpha1` and can change between releases.

- Access rules from identity-provider groups for models and for MCP servers and their tools.
- MCP servers run by ToolHive or remote, with per-person sign-in to work apps, tool pinning, argument limits and
  masking of personal data in tool results.
- Personal API keys for tools that cannot refresh a sign-in, and offboarding by SCIM that ends sessions and keys
  and revokes app grants where the vendor allows it.
- Daily budgets per group and per person, in requests or estimated dollars.
- Audit records of every call in ClickHouse, with a console page to search and export them.
- GitOps mode: console changes become pull requests, and Argo CD applies them.
- Container image with an SBOM and build provenance; Helm charts at `ghcr.io/craftsman-apps/charts`.

Upgrade: there is no earlier release to upgrade from.

Security: this release fixes no publicly known vulnerability.
