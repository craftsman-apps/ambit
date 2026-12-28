---
title: "Audit: what Ambit records for each call (on by default)"
sidebar_label: Audit
description: The Audit page lists model requests and MCP tool calls, refused ones too, with who made them. Audit is on by default, and delivery of records is best effort.
---

# Audit

The **Audit** page (**Evidence → Audit**, admins only) lists the calls that went through the gateway: model requests and MCP tool calls, the refused ones too. It reads the audit trail in ClickHouse (`evidence.enabled: true`). Without it the page says that the audit store did not answer.

**What Audit records, and what it does not.** With audit on, every request that reaches a gateway as an HTTP request is a record, refused ones too, with who made it (when the credential was valid), what it asked for, the status and the reason the gateway or the guard gave. For a gateway call with a valid credential, the Audit page and `GET /api/audit` name the person, the key, the agent and the tool or model, but they do not show the network address of the caller. The address is personal data in many countries, and behind a load balancer or a proxy the gateway often sees only the address of that part, not the caller's computer. The stored record in ClickHouse still holds the address the gateway saw as `client.address` (`LogAttributes['client.address']`), and ClickHouse keeps it for `evidence.retention` (one year by default). With `evidence.export.otlp.enabled` (off by default), the copy sent to your monitoring also includes `client.address`; that copy is in the receiving system, which has its own retention and deletion (see [Records that leave the cluster](compliance.md#records-that-leave-the-cluster)). For the records of gateway calls, Audit shows an address only for a request with an invalid key: the invalid-key search has the **Client** column (`clientAddress` in the API; `calls.csv` fills `client_address` only for those rows). The search **Refused sign-ins and console requests** also shows the caller's address, as `from <address>` in its rows (`ambit.refusal.source`, the address the Gateway saw (for IPv6 callers of `ambit-auth`, only the /64 or /48 network), when the record has one); its CSV and `refusals.csv` in the Audit log export have the column `source`. The capture audit exports (`capture-views.csv` and `capture-downloads.csv`) have the `client_address` of the admin who viewed or downloaded captured content. Which rows an erasure or a deletion removes is in [Stored usage data of the person](offboarding.md#stored-usage-data-of-the-person). With audit off (`evidence.enabled: false`) no request is recorded durably. Two kinds of refusal never reach Audit: a connection that is refused before any HTTP request (no PROXY protocol header, a wrong TLS name; see [the public front door](front-door.md#load-balancers-and-the-client-address)), and a request that never reaches the gateway. **Audit records are kept when one part of Ambit restarts, and when Ambit is upgraded; a crash can lose the last seconds.** If the audit database is away at the moment a collector stops, the records that wait in that collector are lost. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try. The chart runs two collector pods, so in a rolling restart one can restart while the other serves. **Delivery is best effort:** records travel from the gateway to ClickHouse through a collector that drops records under memory pressure or when its queue is full (the alert `AmbitAuditLogsDropped` fires, see [Alerts](alerts.md)), so a missing record does not prove that nothing happened. The guard's own records (compression, injection, masking and withheld results) are best effort in the same way.

**Records that arrive twice.** ClickHouse removes a block of audit records that arrives twice. The collector sends synchronous inserts (`async_insert=0` on its ClickHouse connection). The console sets `non_replicated_deduplication_window = 1000` on `otel_logs` and on the five summary tables that its views fill once the collector rollout with that configuration is done and the collector pods' termination grace period has passed; tables with a `Replicated...` or `Shared...` engine are left alone. A block is removed only when it is identical. A sender that got no answer sends its batch again with the same records; the collector groups records into batches (every two seconds), so a repeated batch that arrives alone is identical and is removed, while a repeated batch that the collector mixes with other records forms a different block and stays twice. An external ClickHouse profile or server setting that forces asynchronous inserts can bring double records, and on ClickHouse 26.3 with a partitioned table it can lose a new block when a repeat and a new block share one asynchronous flush. The console starts when it may not change a table (`ALTER`) and logs one warning; duplicate records then stay as they are. If ClickHouse could not write to its disk (disk full or a storage error) and inserts still fail with 'Cannot write to canceled buffer' after the disk has space again, restart ClickHouse. In that case a batch that was being written at the moment of the error can be missing.

## Search

Press **Search** with no filter to list **all calls** of the period, newest first. No email is needed. The period starts as yesterday and today (UTC); change **From** and **To** (both days are included).

The page shows 100 calls at a time. The line above the table gives the total ("250 calls, showing 101–200"). **Previous** and **Next** move between pages. Calls are ordered by time, newest first; a call that arrives while you page moves the later pages by one. Protocol messages (`tools/list`, `initialize` and the like) are left out; tick **Show protocol messages** to include them.

Every filter is optional. Filters work alone and together; a call must match all of the filters you give.

| Field | What it matches |
|---|---|
| **Email** | The person the call was made as. A call of a person-mode [agent](agents.md) counts as its owner's. Refusals that the gateway logged without an email are included. When the address belonged to more than one person, a **Person** list appears: **All people of the address**, **Current person (since <date>)** or **Former person (until <date>)** |
| **Person** | The random person ID of the call (`ambit.person`). It is shown for each call in the list and as **Person** in the call detail. It is never the identity provider's account ID; the raw account ID is not shown on the Audit page. A search can filter by the person ID alone: **Audit of this person** on the [person page](console.md#the-person-page) does this |
| **Model** | The model the call used. For a call the gateway refused before it chose a model, the name the client asked for. For a call that went through a [router](routing.md), the router's name matches too |
| **MCP server** | The server of a tool call, by the name of the `McpServer` |
| **Tool** | The tool name. Combine it with a server: two servers can have a tool with the same name |
| **Outcome** | The same outcome as the Outcome column. **OK**; **Refused by policy** (no or bad sign-in, a rule, offboarding, a budget, an unpriced model, a tool the person may not use, a call that `ambit-guard` refused, or a result that the [injection guard](concepts.md#injection-guard) refused); **Failed** (any other error, or a status of 400 and up; this includes a JSON-RPC error that an MCP server answered, shown as `MCP error <code>`, which counted as OK before 0.7.0, and a result that the guard could not check); or **Would be refused (audit-only mode)** (served, and the rules would have refused it; shown only while [audit-only mode](guides/audit-only.md) is on or the page has such calls). Calls that audit-only mode marks in another way (no verdict, another model, mark missing) are in none of the first three |
| **Reason refused** | **Any reason** lists every call the gateway refused with a reason code; or pick one code (`no-rule`, `agent-stopped`, ...). See [Why a call was refused](#why-a-call-was-refused) |
| **Key** | The calls made with one key. See below |
| **Called with** | **Service accounts** (every call made with a [service account](service-accounts.md) key), **Personal and agent keys**, or **Sign-in tokens** |
| **Agent**, **Declared platform** | Calls of one [agent](agents.md), or of agents that declare one platform |
| **Entrance** | **Private** or **Public** (the [public front door](front-door.md)) |

If nothing matches, the page lists the filters it used ("No calls of the model mock/echo, with the outcome Refused by policy in this period."). A model or server that does not exist gives an empty result, not an error.

![Audit with the filters and the first page of 523 calls: the counts, the calls with their outcome, and Previous and Next.](assets/console/audit-search.png)

### Search by key

The **Key** field is a list. Each entry shows the key's **name**. When two keys have the same name, the entry also shows the owner and the first characters of the key (`Starts with`, as on the Keys page), only to tell them apart. The list holds personal keys, agent keys and service account keys.

No field in the console accepts a key, and the other fields refuse text that looks like one (a model, server, tool, email, agent or platform that holds `ambit_` and more characters is dropped, not kept in the box and not sent). The address holds the **key ID** (12 characters, for example `abcdefghij23`), never the key. A key in a search box or in a link would leak into the browser history, logs and shared links. If a link holds anything else under `key`, the console removes it from the address, does not send it, and says so. The API also refuses it (see below).

A key that was deleted is not in the list. Its calls are still in Audit: open a link with its ID, and the list shows "Key abcdefghij23 (not in the list)".

### Person IDs

A **person ID** is `p-` and 24 characters of lower-case base32, made at random when an address is first bound to an identity provider account (or when it is given to a new person). It is the ID that keys, agents, app connections and audit records carry. It is a random pseudonym: it is **not** the identity provider's account ID and cannot be turned back into it outside Ambit. The raw account IDs stay in the owner record of the address (a Secret) and, before an erasure, in an admin's held-address dialog; an erasure keeps only a one-way hash of them. For a call that carries a person, no raw identity provider account ID is shown on the Audit page or in the exports. A call without a person keeps its token subject, as before.

The gateway writes `ambit.person` on each call: `apiKey.person` for a valid key (empty for a key of 0.8.x that no sign-in stamped), `jwt.ambit_person` for a token of Ambit's sign-in issuer, and empty for any other token (the tokens of your own identity provider in `llm.jwt`/`mcp.jwt`) or a call made with an invalid key. Calls from before 0.9.0 have no `ambit.person`.

`GET /api/audit` returns `person` in each call and takes the filter `person` (the person ID). When the email filter matches an address that belonged to more than one person, the answer also has `people`: the current person and each former person, with `person`, `current` and the dates `since`/`until`. The Audit page offers that choice, shows the person per call, and shows **Person** in the call detail. `subject` is empty for calls that carry a person; use `person`. A call without a person (a token of another issuer, or before 0.9.0) keeps its token subject. The Audit log export's `calls.csv` has `person` as its new last column (empty for a call without a person and for calls before 0.9.0); its `subject` column keeps its place and follows the same rule. The version before 0.9.0 has no `person` column. The export manifest records the number of subjects used for the email filter as `subject_count`, not the subjects. The offboarding export gets the same last column.

**What does not use the person ID.** Most refused, Tool health and Sessions count people by the email of the call, else its token subject, so two holders of one address count as one person there (see below). Approvers keep the email. Guard records join the access log by call ID, which now has `ambit.person`. Refusal records of `address-reused` and `address-held` carry the email only, because the refused account has no person.

### Who opened the page of a person

Each time an admin opens the [person page](console.md#the-person-page), the console writes one record to `otel.otel_logs` with `ambit.kind` = `person-viewed`, the admin's address (`ambit.actor`), their console role (`ambit.actor.role`) and the person ID of the person whose page it was (`ambit.viewed.person`). The record holds **no address of the viewed person**. **The Audit page and the Audit log export do not show these records.** To answer "who opened the page of this person", ask ClickHouse, with the person ID in place of `p-...` (the link "Audit of this person" on the person page has it as `person`):

```sql
SELECT Timestamp, LogAttributes['ambit.actor'] AS who, LogAttributes['ambit.actor.role'] AS role
FROM otel.otel_logs
WHERE LogAttributes['ambit.kind'] = 'person-viewed' AND LogAttributes['ambit.viewed.person'] = 'p-...'
ORDER BY Timestamp DESC
```

- After an [erasure](offboarding.md#stored-usage-data-of-the-person) the record stays and still holds no address. Somebody who may read the Secrets in the Ambit namespace can still match the person ID to the address, because Ambit keeps the owner record and the offboarding record.
- The record follows `evidence.retention`. With `evidence.enabled` off there is no record, only a line in the console log with the admin's address and the person ID.
- [The export to your monitoring](#send-records-to-your-monitoring) sends the record with `ambit.kind`, `ambit.actor` and `ambit.actor.role`, without `ambit.viewed.person`.
- The page is shown also when the record cannot be delivered, as with other reads by an admin; the console counts the failure.

### Addresses in the access log

The console is served by the same gateway as the models and MCP servers, and the gateway's access log records the **path and the query** of each request (in `otel.otel_logs` as `url.path` and `url.query`, and in the line of the gateway pod's log). So an email address that an admin searches can be there: in an Audit or Usage search, in an audit export, in a Sessions link of one person, or in the decision on a held address (`POST /api/people/<email>/resolve`), and in the lookup that your identity provider sends over SCIM (`GET /scim/v2/Users?filter=...`). Such a record follows `evidence.retention`. The [erase statements](offboarding.md#stored-usage-data-of-the-person) empty `url.path`, `url.query` and the record's `Body` (method, path and status) where they hold the address; the line of the gateway pod's log is outside Ambit. The person page is not affected: its address holds the person ID only.

## Why a call was refused

The gateway answers many refusals with the same status (403). Since 0.7.0 it writes the **reason** with each refused call, in the attribute `ambit.refusal`, so you do not have to guess. The call panel shows it as **Why refused**, and the **Reason refused** filter searches it. The same page and the same code are used on the [public front door](front-door.md).

The code names the **first** reason that applies, in this order:

| Code | The call was refused because |
|---|---|
| `invalid-key` | the key is unknown, deleted, revoked or expired |
| `no-credentials` | there was no key and no valid sign-in token (a token with no usable email counts as none) |
| `offboarded` | the person was [offboarded](offboarding.md) |
| `address-held` | the email address [arrived with another account](offboarding.md#an-address-that-arrives-with-another-account) and an admin has not decided yet |
| `agent-stopped` | the [agent](agents.md#stopping-an-agent) (or its OAuth grant) was stopped |
| `source-range` | the agent's key was used from an address outside its source ranges |
| `event-stream` | the client asked for an open event stream, which the gateway does not offer: a `GET` on the MCP address (405), or `subscriptions/listen` (400). See [MCP versions](mcp-protocol.md#mcp-versions) |
| `mcp-version` | the request named an [MCP version](mcp-protocol.md#mcp-versions) that the gateway does not speak, or was `server/discover` (400). A client that also speaks an older version then connects with that version |
| `unknown-name` | the server or tool name does not exist (the call gets the same answer as for a name the person may not use: for a tool call "This tool is not available to you, or it does not exist. Ask your Ambit admin for access.", for the other methods `unknown resource`) |
| `agent-scope` | the agent's key or token does not list this server or tool |
| `console-test` | a console test key was used for something other than its one test target |
| `no-rule` | no [AccessRule](concepts.md) lets the person use the model, server or tool. For a model, only the gateway's own `403` is told this way: a `401` or `403` that the model provider answered (an expired provider key, say) has no reason and stays a provider error. A `tools/call` to a tool whose pin check failed (it changed since it was approved, is new, was approved in the past and is no longer listed, or its server has no approved tool definitions read) is told this way when no AccessRule grants the tool to the caller: the guard defers the refusal to the gateway's access check, which answers it like a tool the person may not use |
| `unpriced-model` | the model has no price, and the person's group has a dollar [Budget](budgets.md) limit |
| `denied` | the gateway refused the call (401 or 403) and none of the reasons above explains it. For example a service account key when service accounts are off |

`no-rule` is never written in [audit-only mode](guides/audit-only.md) for an AccessRule decision, because no rule refuses there (`ambit.wouldRefuse` tells what the rules would do). It is written there for a pin failure deferred for a caller without a grant, which is refused in every mode. A call nobody refused has no code, and neither has a call the prompt guard rejected: the guard has its own outcome (the **Guard** badge and the `guard` filter). In the first seconds after a person is offboarded or an agent is stopped, the gateway may already refuse their calls while the reason still says `denied` or `no-rule`: the reason is written as soon as the controller has read the new list. The code is never more than one word from this list: it holds no key, name or text from the request.

**A Budget 429** says which limit it hit, in `ambit.limit` as `<group|user>:<requests|dollars>:<minute|day|week|month>` (for example `group:dollars:day`), and, for a group limit, the group in `ambit.limit_group`. The call panel shows it as **Which limit**. Only a 429 that the Budget made has them; a 429 from the model provider has neither and stays a failure. A week or month limit never has the same number as another limit. For about a minute after a Budget changes, the rate limit service can still have the old numbers, so this field can name the wrong week or month limit then. When two daily or per-minute limits have the same number, the field lists both (`group:requests:day,user:requests:day`).

**A call with a key that is no longer valid** has no person. Its record keeps `ambit.key_prefix`, the first 10 characters of the key (`ambit_` and 4 more, the same as **Starts with** on the Keys page; never the key). Only a value with the length of a key (49 characters) gives a prefix, so other text sent in a key header is never copied. When a [stop](agents.md#stopping-an-agent) deleted the key of an agent, the console remembers the prefix in the key history for 400 days, and the Audit page shows the agent as **probably** the agent of that key (`keyAgent`). It is a hint, not a proof: the record has only the first 10 characters, which anyone who has seen the key list can send, and 4 characters are random, so another invalid key can have the same prefix. So the page names the agent only for calls made after the stop and no more than 30 days after it, and names none when the keys of two agents fit. The agent is read from the key history when the page is opened. It is never written into `ambit.agent`, which holds only what the gateway verified, and the agent filter and the counts by agent do not use it.

The call detail also shows **Person**, the random person ID of the call (empty for a call before 0.9.0 or without a person). The Audit list shows the person in its own column; when the email belongs to more than one person the **Person** list narrows the list to the current or a former person. No raw identity provider account ID is shown there.

![The Audit page with the Person list for an address that belonged to two persons, and the person ID in each row.](assets/console/audit-person-light.png)

![The Audit page with the Person list in the dark color mode.](assets/console/audit-person-dark.png)

![The call panel with the Person fact (the random person ID).](assets/console/audit-call-person-light.png)

![The call panel of a call the gateway refused: Refused by policy (403), and "Why refused: No access rule lets this person use the model, server or tool".](assets/console/audit-call-refused.png)

**`mcp-version` and `event-stream` are not counted as calls.** A normal client can cause them: it tries the newest MCP version first, or asks for the event stream. So [Usage](usage.md), the Overview and the Sessions page leave these records out, from the requests and from the refused calls. The Audit page and the [evidence export](compliance.md#evidence-exports) keep them with their reason. To see how many there are, open **Audit** and set **Reason refused** to one of the two codes (or call `GET /api/audit?refusal=event-stream`; the `total` of the answer is the number). A client that repeats the request without end shows there.

Every other refused call counts as **Refused by policy** in Audit, [Usage](usage.md), the Overview and the evidence export by the same rule: a status of 401 or 403, a 429 with a Budget limit, or a refusal reason together with a failed answer (an error, or a status of 400 and up). A tool call refused in an MCP answer (HTTP 200 with a JSON-RPC error) is a refusal when it has a reason and the error. A call that has a reason but was served (HTTP 200, no error) is not a refusal: for a short time after a rules change the access log still has the old rules, and a call the new rules allow can carry a reason from them. Other kinds of records (those with `ambit.kind` set) may use the same attribute names for their own meaning; the calls on this page are the records with no `ambit.kind`, so always filter on `ambit.kind` in your own SQL.

## Times with missing records

Audit records are kept when one part of Ambit restarts, and when Ambit is upgraded; a crash can lose the last seconds. If the audit database is away at the moment a collector stops, the records that wait in that collector are lost. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try.

Ambit does not say how many records a crash lost: the gateway counts nothing, and a killed process takes its counters with it, so no number would be honest. It names the **time** in which records can be missing. The console watches the pods of the audit path in its namespace (the gateways, `ambit-guard`, `ambit-controller`, `ambit-auth`, the collector and the bundled ClickHouse) and writes one record with `ambit.kind = 'audit-gap'` when:

| What happened | `ambit.gap.reason` | Time in the record |
|---|---|---|
| A container of a gateway, the guard, the controller, `ambit-auth` or the collector ended with an exit code other than 0 | `unclean-stop` | from 3 seconds before the end until the end (a collector that restarts in its pod: see below) |
| Such a pod was removed while its container ran, so there is no end state | `pod-lost` | from 3 seconds before the pod stopped being ready until the removal |
| No collector was ready | `no-collector` | from the last ready moment until the next one |
| A collector ended, cleanly or not, while the bundled ClickHouse had no ready pod, at most 2 seconds before that, or up to 45 seconds after it was ready again | `store-away` | from 3 seconds before ClickHouse was away, or before the collector ended when that came first, until the end (a collector that restarts in its pod: see below) |

A collector whose container restarts in its pod can lose records for a moment longer: the gateways can still send to it before the new container takes records, also while the other collector is ready. Its record lasts until 3 seconds after the new container started (3 seconds after the end when the console does not yet see it running, or when it starts more than 10 seconds after the end). A collector pod that is removed with its normal grace period leaves the Service 5 seconds before its container stops, so its record is not made longer. After a forced removal (grace period 0) records can be lost for some seconds after the end of the record.

One event gives one record. When the collector ends and is then not ready, that is one record: it has the reason of the end and lasts until a collector is ready again. A clean stop, a rollout, a pod that never started and a part that you switch off give no record. A removal of the only collector pod (`kubectl delete pod`, a node drain) leaves a time without a ready collector, and that is recorded.

The **Audit** page shows the times of the chosen period above the results: at most five lines, the newest first, then the number of the others. The record is also in the Audit log ZIP of the [evidence export](compliance.md#evidence-exports) (`audit-gaps.csv`), in the copy for [your monitoring](#send-records-to-your-monitoring) and in the metric `ambit_audit_gaps_total{part,reason}` (alert [`AmbitAuditGap`](alerts.md)). No record holds a pod log, an environment value or the name of a Secret.

While no collector is ready the console keeps the record in the ConfigMap `ambit-audit-gaps` (up to 200 records; after that the oldest is given up and the console logs it) and sends it when a collector is ready. Only the console may write this ConfigMap (the admission policies fence it by name and by its label `ambitproject.dev/audit-gaps`, so a delete of many objects is refused too); it is not part of the Helm release and can be deleted after `helm uninstall`. So the page shows the time only after the collector is back; during the outage the alert `AmbitAuditCollectorDown` tells you. A record can reach your monitoring twice; the Audit page and the export count it once by `ambit.gap.id`.

**Limits.** No line does not prove that no record is missing:

- A pod that was deleted while the console was not running is not seen. After its own restart the console reads the last end state of the containers that still exist, and nothing else. A deletion that the console saw but had not yet written to the ConfigMap `ambit-audit-gaps` when the console stopped is lost too.
- A time without a ready collector, or without ClickHouse, that begins and ends while the console is not running is not seen.
- A collector that was never ready gives no record: a first install has no gap before the first ready collector. A collector container that ends before its pod was ever Ready gives no record either (it had no record to lose); when the console cannot be sure, it writes the record. One case is different: the console has never seen a ready collector (after an install or an upgrade), and at its first look a ready collector shows an earlier exit. That gives no record.
- A pod on a dead node shows only when its pod is removed: until then the console sees it as not ready, not gone.
- The time in a record can be shorter than the real one. It starts 3 seconds before the end because a part normally hands its records on within 2 seconds, a call is sent before its record is written, and Kubernetes gives the end in whole seconds. When a collector crashes while ClickHouse is slow, refuses inserts, or is an external one that is away, all records in that collector's queue are lost, and they can be many minutes old. When the guard, the controller or `ambit-auth` crashes while the collector refuses records, up to 60 seconds can be lost.
- With an external ClickHouse, a collector that stops cleanly while the database is away gives no record. The same is true for the bundled ClickHouse while it hangs or refuses inserts but still counts as ready. Kubernetes needs up to about 30 seconds to see that it hangs, and 40 to 50 seconds when its node dies.
- When a node dies, Kubernetes marks its pods as not ready only after about 40 to 50 seconds (its default). The loss begins up to that much before the time in the record.
- When a node crashes and starts again, the container runtime reports the time it came back as the end. The record starts when the pod stopped being ready, if the console saw that; else it names the time the node came back.
- While the console cannot write the ConfigMap `ambit-audit-gaps`, it keeps up to 1,000 observations in memory and logs it; a restart of the console loses them.
- A collector that crashes just after it took a record can lose it; the metric, the alert and the console log still have it.
- The console does not watch itself, the Hydra public front or `ambit-capture`, and not an external ClickHouse.
- Records that are lost while the parts run (memory pressure, full queues, a refused token) give no line here; they have their own alerts.
- The watch needs `evidence.enabled`; with it the console's service account may `get`, `list` and `watch` pods in the release namespace only. The console can then read the specs of all pods in the namespace, including plain environment values and arguments.

## Session fields in the record

Each call record has four fields that group calls together and tell how big a request was and which program sent the session ID. They are in `LogAttributes` of the ClickHouse table `otel_logs` (with `evidence.enabled: true`). Later pages use them to show the calls of one session.

| Field | What it holds |
|---|---|
| `ambit.session.client` | The **client session**: the session ID that the agent program sends in its own header, for example Claude Code's `x-claude-code-session-id`, any `x-<name>-session-id`, or opencode's `x-session-id`. Codex's `session-id`, `session_id`, `thread-id` and `conversation_id` count only when the User-Agent is Codex. Stored as a hash (see below) |
| `ambit.session.mcp` | The ID of the MCP session of a tool call (the `Mcp-Session-Id` header). Stored as a hash. The private and the public gateway give different IDs, so one agent run can have two |
| `ambit.session.program` | The **client program** that the client session ID came from: `claude-code`, `opencode` or `codex`, or empty. It is one of these three words, chosen by Ambit from the header whose value is the session ID that the gateway used (`x-claude-code-session-id`; `x-opencode-session-id` or `x-session-id`; Codex's `session-id`, `session_id`, `thread-id` or `conversation_id`, which count only with Codex's User-Agent). It is never the text of a header and never the User-Agent. A client can send any of these headers, so like the session ID it proves nothing. It is empty when there is no client session, or when the ID came from another header such as `x-<name>-session-id` |
| `ambit.request_bytes` | The `Content-Length` of the request, in bytes. Ambit never reads the body to measure it. A request sent in chunks has no length: the field is then missing, never `0` |

**What a client session means.** It is text that the client chose. It groups calls and proves nothing: any client can send any value, so never use it to decide who may do what.

**The values are hashed.** The gateway replaces each session ID by the first 16 characters of its SHA-256 hash (lowercase hex, no salt) before it writes anything, so these fields never hold the raw text, in the record or in the gateway's own log (its pod log). The collector hashes a value again only when it is not 16 hex characters yet, so the same ID gives the same 16 characters everywhere. An ID that a client also puts in the request path or query string stays in the `url` fields of the record, which this change does not touch. The hash is the same for the same ID, on every install, so you can find the calls of a session you know: `echo -n '<the ID>' | shasum -a 256 | cut -c1-16`. A random ID such as a UUID cannot be read back from its hash; a short or guessable ID can be found by trying values, because the hash has no salt. The gateway's own `mcp.session.id` field is not written any more (`ambit.session.mcp` takes its place). With `evidence.enabled: false` the pod log has the same hash in `ambit.session.mcp` and still no raw ID (chart policy `ambit-session-log`). Records and log lines written before 0.8.0 may still hold the raw ID: see [Upgrading](upgrading.md#to-the-release-with-session-fields-in-the-audit-record-080) for the key change and the cleanup.

**When there is no session.**
- A call with no session header has no `ambit.session.client` (the field is missing, not the hash of an empty text).
- The gateway uses a session header only when its value has 8 or more characters and only letters, digits, `-` and `_`. A shorter value, or a value with a space or another character, is ignored: the gateway then tries its other header names, and if none fits, the record has no client session.
- If the header is sent twice, the gateway uses the first value. A very long value (8000 characters tested) is hashed like any other.
- A value that is empty, or not text, is deleted by the collector, and the record is still stored.
- A call with both an agent header and an MCP session has both fields.

The four fields are in the access-log policy, so they use four of its 64 attributes (see [Turn Ambit on without blocking anyone](guides/audit-only.md#3-write-the-rules)).

## Send records to your monitoring

With `evidence.enabled: true` you can send a copy of the audit records to your own monitoring: a SIEM, or any receiver that speaks OpenTelemetry (OTLP). It is **off by default**. Ambit sends **metadata only**. The copy keeps only the fields in the lists below. Every other field is removed from the copy, so a prompt, an answer, a tool argument or a tool result never leaves the cluster this way, even if a later version adds such a field to a record. ClickHouse and the Audit page still get every record: the filter changes only the copy.

```yaml
evidence:
  enabled: true
  export:
    otlp:
      enabled: true
      endpoint: siem.example.com:4317      # grpc: host:port. http: https://siem.example.com:4318
      protocol: grpc                       # grpc (default) or http
      headers:                             # each value is read from a Secret that already exists
        - { name: Authorization, secret: siem-token, key: header }
      tls:
        insecure: false                    # the default. true sends without TLS
        caSecret: siem-ca                  # optional: a Secret with key ca.crt (PEM) for a receiver behind a private CA
      timeout: 10s
      retry: { initialInterval: 5s, maxInterval: 30s, maxElapsedTime: 120s }
      queueBytes: 8388608                  # the size of the export queue in the collector's memory (8 MiB)
```

| Value | What it does |
|---|---|
| `enabled` | `false` by default. Needs `evidence.enabled: true` and an `endpoint`; Helm refuses the install without them |
| `endpoint` | With `grpc`: `host:port`. With `http`: the base address, for example `https://siem.example.com:4318` (the collector adds `/v1/logs`). No `user:password@` in it (Helm refuses it: use `headers`), and `http://` needs `tls.insecure: true` |
| `protocol` | `grpc` or `http` (OTLP over HTTP, protobuf) |
| `headers` | A list of `name`, `secret`, `key`: the header `name` gets the value of `key` in the Secret `secret` (same namespace as the release). The value is never in the values, in a ConfigMap or in a log. The collector reads it when it starts: after you change the Secret, restart the collector (`kubectl rollout restart deployment/ambit-otel-collector`) |
| `tls.insecure` | `false`: the collector checks the receiver's certificate and sends nothing when it is not valid. `true` sends in clear text: use it only inside a network you control |
| `tls.caSecret` | A Secret with key `ca.crt` for a receiver whose certificate comes from a private CA. Without it, the CAs of the collector image are used. With an `http://` address the records go without TLS and the CA has no effect |
| `timeout`, `retry` | How long one send may take, and how a failed send is tried again. After `maxElapsedTime` the batch is dropped |
| `queueBytes` | The size of the export queue. See [When the receiver is slow or down](#when-the-receiver-is-slow-or-down) |

A receiver that is a collector, as an example (`otlp` receiver with a `debug` or a file exporter): set `endpoint: otel-receiver.monitoring.svc:4317`, `tls.insecure: true` inside your own network, or give it a certificate and set `tls.caSecret`.

**The header Secret and the CA Secret should exist and stay valid.** Create them before you install or restart the collector, and check them when you change them. A wrong one never stops the path to ClickHouse, but your monitoring then gets no records, and the alert `AmbitAuditExportFailing` says so. What a bad setting does:

| Setting | What happens | Does it stop the path to ClickHouse? |
|---|---|---|
| `endpoint` that the collector cannot use: with `grpc`, a value that is not `host:port` with a port number (for example `siem.example.com`, `siem.example.com:abc`, or an IPv6 address with a zone ID); with `http`, a value that is not an `http://` or `https://` address with a host, an optional port and an optional path (for example `siem.example.com:4318`) | Helm refuses the install or upgrade and names the value. IPv6 is written as `[::1]:4317` (no zone ID) | No: nothing is installed |
| A header Secret (or its key) that does not exist | The collector starts and sends the header with an empty value. A receiver that checks the header refuses the records, so the export fails and is counted in `otelcol_exporter_send_failed_log_records`. A receiver that does not check it accepts them without the credential, so check your receiver. ClickHouse gets every record | No |
| A CA Secret (`tls.caSecret`) that does not exist, a key `ca.crt` that is missing, or a `ca.crt` with no valid PEM certificate | The collector starts and stays ready. A check that runs before it (the init container `export-ca`) gives the export a CA that trusts nothing, so **the export fails closed**: it never falls back to the CAs of the collector image and never skips the check of the receiver's certificate. Every send fails with "unknown authority" and is counted in `otelcol_exporter_send_failed_log_records`, and the alert `AmbitAuditExportFailing` fires. ClickHouse gets every record | No |

What "valid" means for `ca.crt`: the same rule as the collector, so the two never disagree. At least one block must be a certificate in PEM form that Go's `x509.CertPool.AppendCertsFromPEM` accepts. A block that cannot be read is skipped, a file with a valid block and a broken one uses the valid one, and a certificate that is not a CA is accepted as a trust anchor. Text that has no readable certificate (an empty file, plain text, a private key) is not valid, and neither is a file larger than 512 KiB. The init container writes only the accepted certificates, each one again as PEM, to the file `/etc/ambit/export-ca/ca.crt` of the pod (the path that the collector's `ca_file` has had since 0.8.0): any other text in your file (comments, control characters) is not passed on. The init container never stops the pod for this; it stops only when it cannot write its own file (a full or read-only volume of the pod), which has nothing to do with your Secret. Its log has the result and the reason, never the content of the file: `kubectl -n ambit-system logs -l app.kubernetes.io/name=ambit-otel-collector -c export-ca --prefix --tail=200`. **The check runs when the collector starts:** after you create or change the Secret, restart the collector (`kubectl -n ambit-system rollout restart deployment/ambit-otel-collector`).

So when your monitoring gets no records, read the log of `export-ca` first, then check the Secret (`kubectl get secret siem-ca -o jsonpath='{.data.ca\.crt}' | base64 -d | openssl x509 -noout -subject`). The tests `test/collector-export.sh` (the collector with each kind of file) and `test/stepevidence.sh` (a cluster) run these cases.

If the collector has no available pod, for any reason, the alert `AmbitAuditCollectorDown` fires. While it is down, the gateways drop their records without counting them, and Ambit's own components try again for 60 seconds (records wait in a queue of up to 5,000 records or 16 MiB, 8 MiB in the Hydra public front), then drop and count them; the records are lost, not delayed. See [Alerts](alerts.md).

The chart runs two collector pods by default (`evidence.collector.replicas: 2`): in a rolling restart one stays ready while the other restarts. Each pod waits 5 seconds before it stops (preStop), has 60 seconds to stop, and its ClickHouse exporter keeps a failed batch while ClickHouse is away and tries again until it is written or the pod's queue (64 MiB) is full, instead of giving up after 5 minutes (`retry_on_failure.max_elapsed_time: 0`). While ClickHouse is away, records wait in the collector until the pod's queue (64 MiB) is full; all records of one gateway pod go to one collector pod. At 50 calls a second, a full queue holds records for more than 20 minutes (calculated, not measured). Measured: with ClickHouse away for 12 minutes at this rate, all 39,303 records were stored; the fuller of the two pods held 33 MB of records and used 256 MiB of memory at most. Measured on kind: 10 upgrades at 50 records a second lost nothing and stored 76 rows twice (a record can be stored twice); 10 killed collector pods lost 712 of 24,200 records (about 1.4 seconds for each kill); with ClickHouse away for 12 minutes, the old 5-minute limit lost 1,950 of 37,000 records. The restart test of every minor release repeats a 12-minute outage and fails when one record is lost. In an upgrade, the old collector pod keeps running for 60 seconds after a new one is Ready, so that the records that wait are written first (the upgrade takes about one to two minutes longer; not with Argo CD, which renders the chart as an install). If the audit database is away at the moment a collector stops, the records that wait in that collector are lost. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try. The alert `AmbitAuditQueueWaiting` fires when a collector pod's queue has not been empty for 15 minutes.

### The fields that are sent

These are all the fields: the attributes in the tables below, and the other fields of a record in [The other fields of a record](#the-other-fields-of-a-record). **The list is a contract:** a field is added only with a note in the changelog and in these tables. The record body is never sent, and neither are the attributes of the scope. A value under one of these names is a string, a number or a boolean; `jwt.groups` and `ambit.promptGuard` may also be a list of strings. Any other value under a name (a map, bytes, a list of anything else, or a list under another name) is removed, so a later version of a sender cannot send nested content under an allowed name. A bytes element inside such a list of strings is sent as text. A string value is cut to its first 256 bytes (never in the middle of a character; the longest value that is sent, an email address, has at most 254 characters), and a list whose text is longer than 8192 characters is removed. A number that is not finite (NaN, positive or negative infinity) cannot be written as JSON, so it is removed from the copy; the rest of the record is sent. This holds at any depth of a value: a list of strings that holds one, under `jwt.groups` or `ambit.promptGuard`, is removed whole, and a map under an exported name is removed anyway. A batch is never dropped for such a number. A value of a session field (`ambit.session.client`, `ambit.session.mcp`) that is not text is removed before the copy is made (the collector keeps only a hash of each session ID), so a number there is not counted. The collector counts the records (and the records of a resource) that held one in `ambit_export_nonfinite_records_total` (on its port 8889, which the PodMonitor `ambit-otel-collector` scrapes; one series for each collector pod, with no label of the record's resource, which appears with the first such record). ClickHouse keeps the record: the long text and a number that is not finite included (a list that holds such a number cannot be written as text, so ClickHouse does not keep the content of that list). A record or a resource that holds the same allowed attribute name twice loses all its attributes in the export (OTLP does not allow a name twice), also when one of the two entries is a number that is not finite; such a record is counted in `ambit_export_nonfinite_records_total` too (it lost attributes in the export). The same check keeps the session names out of ClickHouse: a record that holds a session name twice loses every entry of the session names there, also next to a number that is not finite. Which fields a record has depends on its kind (`ambit.kind`): the gateway's record of a call, the guard's records, the refusal records of the console and the sign-in service, the access snapshot and the app approval records. See [Where the evidence is](compliance.md#where-the-evidence-is) for each kind.

| Field | What it holds |
|---|---|
| `ambit.kind` | The kind of record. Missing for the gateway's record of a call |
| `ambit.call_id` | The call ID; the guard's records of the same call carry it too |
| `jwt.email` | The person the call was made as |
| `jwt.groups` | The groups of that person |
| `jwt.sub` | The subject of a sign-in token (empty for a key) |
| `ambit.person` | The random person ID (`p-` and 24 base32 characters): the key's person for a valid key, the token's `ambit_person` claim for a token of Ambit's sign-in issuer, empty for any other token and for an invalid key. Not the identity provider's account ID; empty for calls before 0.9.0 |
| `ambit.key_id` | The key ID (12 characters), never the key |
| `mcp.target` | The MCP server |
| `gen_ai.tool.name` | The tool |
| `route` | The gateway route |
| `protocol` | `llm` or `mcp` |
| `duration` | How long the call took |
| `client.address` | The address of the caller as the gateway saw it. It is in the stored record and in this copy; Audit shows it only for a gateway call with an invalid key |
| `http.status` | The HTTP status |
| `http.response.status_code` | The HTTP status |
| `mcp.method.name` | The MCP method (`tools/call` and so on) |
| `mcp.error.code` | The JSON-RPC error code. Never the error text |
| `gen_ai.request.model` | The model that answered |
| `agw.ai.original_model` | The model the client asked for |
| `gen_ai.usage.input_tokens` | Input tokens |
| `gen_ai.usage.output_tokens` | Output tokens |
| `gen_ai.usage.cache_read.input_tokens` | Input tokens read from the provider's cache |
| `ambit.identity` | `key`, `service account`, `invalid key` or `jwt` |
| `ambit.console_test` | `1` for a call with a console test key |
| `ambit.ingress` | `private` or `public` (the front door) |
| `ambit.agent` | The agent |
| `ambit.agent_mode` | The agent mode |
| `ambit.agent_owner_at_issue` | The agent's owner when its key was made |
| `ambit.platform_declared` | The platform the agent declared |
| `ambit.grant_id` | The OAuth grant |
| `ambit.token_issuer` | Who issued the sign-in token |
| `ambit.router` | The router the client asked for |
| `ambit.route` | The label a router chose |
| `ambit.classifier.input_tokens` | Tokens the router's classifier read |
| `ambit.classifier.output_tokens` | Tokens the router's classifier wrote |
| `ambit.promptGuard` | What the prompt guard did, as `phase:guard:action`, never the matched text |
| `ambit.accessMode` | `enforce` or `audit` |
| `ambit.rulesVersion` | The version of the AccessRules that judged the call |
| `ambit.wouldRefuse` | In audit-only mode: the rules would have refused the call |
| `ambit.wouldRefuseTool` | In audit-only mode: the rules would have refused the tool |
| `ambit.refusal` | The reason code of a refused call |
| `ambit.limit` | The Budget limit a 429 hit |
| `ambit.limit_group` | The group of that limit |
| `ambit.session.client` | The client session, 16 hex characters of a SHA-256 hash |
| `ambit.session.mcp` | The MCP session, 16 hex characters of a SHA-256 hash |
| `ambit.request_bytes` | The `Content-Length` of the request |
| `ambit.counts_unknown` | `true` for a streamed answer that ended without its token counts. Audit then shows the counts as not known (`countsUnknown` in the API, empty cells in `calls.csv`), and a [spending limit](budgets.md#streamed-answers-without-token-counts) charges an estimate |
| `ambit.compress.type` | Compression record: the type of the text |
| `ambit.compress.mode` | The mode |
| `ambit.compress.part` | The index of the text in the result |
| `ambit.compress.bytes_in` | Bytes before |
| `ambit.compress.bytes_out` | Bytes after |
| `ambit.compress.omitted` | The number of cuts |
| `ambit.masking.method` | Masking record: the MCP method |
| `ambit.masking.count` | How many places were masked |
| `ambit.injection.rule` | Injection record: the rule name |
| `ambit.injection.mode` | The mode |
| `ambit.injection.action` | `found`, `masked` or `rejected` |
| `ambit.withheld.method` | Withheld record: the MCP method |
| `ambit.withheld.reason` | Why the result was withheld |
| `ambit.refusal.area` | Refusal record: where the refusal happened |
| `ambit.refusal.route` | The console route |
| `ambit.refusal.status` | The HTTP status the caller got |
| `ambit.refusal.client` | The OAuth client ID |
| `ambit.refusal.source` | The caller's address |
| `ambit.refusal.suppressed` | How many records of the same kind were left out |
| `ambit.actor` | The person who acted (email) |
| `ambit.actor.role` | Their console role |
| `ambit.rulesHash` | Access snapshot: SHA-256 of the AccessRules |
| `ambit.snapshot.accessMode` | `enforce` or `audit` |
| `ambit.app.action` | App approval record: what happened |
| `ambit.app.request` | The `ServerRequest` name |
| `ambit.app.requested_by` | Who asked |
| `ambit.app.image` | The image of the requested server |
| `ambit.app.pull_request` | The pull request of a GitOps approval |
| `ambit.app.tools` | The tools approved (a JSON array) |
| `ambit.app.dropped_approvals` | How many old approvals were dropped |
| `ambit.app.refused_reason` | Why the console refused an attempt: a fixed sentence, not a code (for example `role viewer may not add servers directly`). It can name a person or a role |
| `ambit.gap.id` | A time with missing records: the name of the event, the same if the record is sent twice |
| `ambit.gap.part` | The part of the audit path: `gateway`, `guard`, `controller`, `auth` or `collector` |
| `ambit.gap.reason` | `unclean-stop`, `pod-lost`, `no-collector` or `store-away` |
| `ambit.gap.from` | Start of the time (UTC, RFC 3339) |
| `ambit.gap.to` | End of the time (UTC, RFC 3339); it is also the time of the record |
| `ambit.test.action` | Console test record: the action |
| `ambit.test.created` | Whether a test key was made |
| `ambit.test.key_deleted` | Whether it was deleted |
| `ambit.test.key_id` | The test key ID |
| `ambit.test.object` | The tested object |
| `ambit.test.outcome` | The outcome |
| `ambit.test.reason` | The reason code |
| `ambit.test.tool` | The tested tool |

The resource attributes that are sent (every other resource attribute is removed):

| Field | What it holds |
|---|---|
| `service.name` | The sender (`ambit-guard` and so on, or the gateway) |
| `service.namespace` | Its namespace |

### The other fields of a record

A record has fields that are not attributes. These are sent, and they hold numbers only:

| Field | What it holds |
|---|---|
| `time_unix_nano` | When the event happened |
| `observed_time_unix_nano` | When the sender saw it (set by the sender) |
| `severity_number` | The severity as a number |

These fields can hold text, so the export empties them: the severity text (`severity_text`), the event name (`event_name`), the name, version and schema URL of the scope, the schema URL of the resource, the entity references of the resource and the counts of dropped attributes. The export also empties the trace ID (`trace_id`), the span ID (`span_id`) and the trace flags (`flags`): the gateway takes them from the trace context of the request (the `traceparent` header), so the caller of a request chooses their value, and nothing in Ambit reads them from the exported copy (ClickHouse keeps them, and the Audit page uses them there). (Since 0.9.0; older versions sent them.) The index of an attribute name in a dictionary (`key_strindex`, a number that only newer OTLP senders set) is never sent. The test `test/collector-export.sh` sets every field of the OTLP messages and fails when a field arrives that this table does not list.

### What is never sent

- Prompts, answers, tool arguments and tool results. They are not in the audit records at all.
- Any field that is not in the table above, at any level: the record, the resource, the scope and the body. This includes fields that hold text a person or the gateway wrote: the error text (`error`), the URL path (`url.path`), the reason text of a router (`ambit.routeReason`), the comment and the address of an app request (`ambit.app.comment`, `ambit.app.url`: an address can hold a path or credentials) and the first characters of an invalid key (`ambit.key_prefix`).
- The text fields of a record: the severity text, the event name, the name, version and schema URL of the scope, and the schema URL of the resource (see [The other fields of a record](#the-other-fields-of-a-record)).
- The mark that a call was inside a capture window. It is for admins: it is not sent in this export. The Audit log ZIP of the [evidence export](compliance.md#evidence-exports) (admins only) has it as the column `capture_window` of `calls.csv` (the name of the window that covered the call), together with the hashed client session (`session`). `capture_window` is not the `captured` of the Sessions pages, which says that a session has stored content now.
- Raw session IDs: the session fields are hashes (see [Session fields in the record](#session-fields-in-the-record)).

A receiver therefore gets who (email, groups, key ID), what (server, tool, model, route), the outcome (status, reason, error code), sizes, and the session hashes. The email and the address of a caller are personal data: see [Compliance](compliance.md#records-that-leave-the-cluster).

### When the receiver is slow or down

A slow or dead receiver never blocks or drops the path to ClickHouse. The export has its own pipeline and its own queue of `queueBytes` (8 MiB by default). The queue holds batches while the receiver is slow or a send is tried again. When it is full, the collector drops new batches **of the export only** and counts them: `otelcol_exporter_enqueue_failed_log_records` with `exporter="otlp/export"` (or `otlphttp/export`), and `otelcol_exporter_send_failed_log_records` for batches that failed after the retries. The export is therefore best effort, like the rest of the audit path: a missing record at your receiver does not prove that nothing happened, and ClickHouse has the full record.

Each collector pod has one memory limit (`evidence.collector.resources`), shared by both paths; the chart runs two collector pods by default (`evidence.collector.replicas`). The default is 512 MiB for each pod, without or with the export. **With the export on, a limit of 256 MiB (values copied from an older release) still becomes 512 MiB**; any other limit you set is kept. **Ambit does not check a value you set:** a limit below 512 MiB can make the limiters refuse audit records under load (with the export on, or a long outage of ClickHouse), so do not set one lower. Why 512 MiB: the CI test fills the export queue of a receiver that never answers, with 60 MiB of records. At 384 MiB, the heap went over the main limiter's line in 3 of 8 runs and the collector reached its limit in 2 of 8. At 512 MiB, none of 8 runs did, and the smallest margin to the limit was 71 MiB. Without the export the default is also 512 MiB.

Two memory limiters protect the paths, and they act in this order:

1. The export has its own `memory_limiter/export`. When the heap of the collector reaches 50% of the memory limit, the export refuses new batches and drops them. The count is `otelcol_processor_memory_limiter_refused_log_records{processor="memory_limiter/export"}` (it appears after the first refusal); the drops of the export queue are counted in `otelcol_exporter_enqueue_failed_log_records`. ClickHouse is not affected.
2. The main `memory_limiter` refuses new records for both paths when the heap reaches 55% of the limit (about 282 MiB of heap at 512 MiB). The receiver counts them (`otelcol_receiver_refused_log_records`), the gateway sees a failed send and the alert `AmbitAuditLogsDropped` fires (see [Alerts](alerts.md)). The export limiter is set lower, so a full export queue should not make this one refuse, but the two sample the heap once a second, so a very fast burst can still reach the main limiter: the export reduces the risk, and the alert tells you. The ClickHouse exporter's queue is capped at 64 MiB per pod. A full 64 MiB queue needs about 260 to 285 MiB of heap (calculated from two runs), which is about the main limiter's line at the default 512 MiB memory limit (about 282 MiB of heap). A completely full queue was not measured, so near the end the limiter can refuse records before the queue is full; those refusals count in `otelcol_receiver_refused_log_records` and fire `AmbitAuditLogsDropped`. Whoever needs a longer outage covered sets a higher limit. At 256 MiB the main memory limiter refused records before the queue was full.

A queued batch takes more heap than its size on the wire (the queue counts the size of the records before compression): in the CI test, a saturated export raised the peak of the collector by 109 to 152 MiB over the same burst without the export, because of the copy and the batches that are being sent again. So a larger `queueBytes` does not give you more records at the receiver once the heap is at 50%: the export drops them earlier. In tests with a queue of 16 MiB or more, a burst of 60 MiB of records with a receiver that never answered sometimes took the heap over the main limiter's line, and audit records were refused or lost, so **`queueBytes` is limited to 1 MiB to 8 MiB** (Helm refuses other values), and the default is 8 MiB, the size that was measured. The test `test/collector-export.sh` runs a receiver that is down for 60 seconds, and a receiver that never answers with more records than the queue holds: ClickHouse got every accepted record, the main limiter refused none, and the collector did not restart.

**Use HTTPS, and a receiver that does not redirect.** With `protocol: http`, the collector follows up to 10 redirects from the receiver and sends the configured headers (and, for a 307 or 308, also the records) again to the new address, whatever its host or scheme. A receiver or a load balancer that redirects to another address would get your token and the records. Use an endpoint that answers directly, or use `grpc`, which does not follow redirects.

## Who can write records, and with which ClickHouse user

The collector (`ambit-otel-collector`) takes records from Ambit's own senders only: the gateways, the guard, the controller, the console and the sign-in service of OAuth (`ambit-auth` and the front of its Hydra pods). Two things hold this, one on top of the other:

- **The network policy** `ambit-otel-collector` admits only the pods of those senders to the OTLP port.
- **A token.** The collector's receiver refuses every call that has no `authorization: Bearer <token>` header with the right token, before it reads the body of the call. The console makes the token once, at its first start, in the Secret `ambit-otel-collector-token` (key `token`). The gateways send it through the policy `ambit-otel-collector-auth` (an `AgentgatewayPolicy` on the Service `ambit-otel-collector`); the other senders read it from a file that the chart mounts from the same Secret. One token is for every sender: it shows that a record comes from a component of Ambit, not which one.

The collector writes to ClickHouse with its own user, `ambit_collector`, which the console makes in the bundled ClickHouse. The user can **insert** into `otel_logs` and create that one table, and nothing else: it cannot read, change or delete any row or table. The console keeps its own user, `ambit`, for the summaries, the retention and the capture tables. The summary views of the console (Usage, Sessions, Savings) run with the rights of that user, so an insert by the collector still fills them. With your own ClickHouse, the collector uses the console's user unless you set `evidence.clickhouse.external.collector.user`: see [Install](install.md#a-separate-user-for-the-collector).

**When a sender is refused.** The sender's records are lost: a sender does not send a record again after a refusal for its token. Where it is counted:

| Sender | Counted at the sender | Alert |
|---|---|---|
| the gateways | nowhere (the gateway has no counter for a refused export) | `AmbitAuditSenderRefused` |
| the guard, the console, the controller, `ambit-auth`, the Hydra front | their own counters (`..._dropped_total`, `..._send_failures_total`) | `AmbitAuditSenderRefused`, and the alert of the sender where it has one |

The collector counts the refusals in its own metrics, `rpc_server_call_duration_count` with `rpc_response_status_code="UNAUTHENTICATED"`. Prometheus 3 keeps the dots of the collector's names (`rpc.server.call.duration_count`, label `rpc.response.status_code`); the PodMonitor `ambit-otel-collector` that the chart installs with `alerts.enabled` gives them the underscore names that the alert reads. The chart sets the collector's metrics level to `detailed` for this (about 34 more series for each collector pod); at the default level a refused call is not counted at all. The alert [`AmbitAuditSenderRefused`](alerts.md) fires when a refusal is counted in the last 10 minutes and this lasts 15 minutes (so it also fires for a sender that is refused only every few minutes, and not for the refusals of old pods that an upgrade replaces).

A sender that starts before the console has made the token (the first seconds of an install) keeps its batch and sends it when the token file has a value; records that come in meanwhile wait in its queue of up to 5,000 records or 16 MiB (8 MiB in the Hydra public front container), and a full queue drops the new record and counts it (`..._dropped_total`, reason `queue_full`). A sender tries a batch again for 60 seconds (waits 1, 2, 4, 8 seconds, then every 8 seconds), and a clean stop tries again for up to 5 seconds; after its retries a batch is dropped and counted. The collector of a first install starts after the console has made the ClickHouse user, so the first seconds can still exceed those retries. The guard, the controller and the other senders start without waiting for the console.

**To change the token,** delete the Secret and restart the console; it makes a new one. The gateways get the new value at once, and the collector and the other senders read the new file at the next sync of the kubelet (up to about a minute). Records that are sent while the two sides have different tokens are refused and lost, so change it when traffic is low. Ambit does not change the token by itself.

## Attributes that are never added to the access log

The access log is not under the controls of the [capture windows](concepts.md#sessions-and-capture): every call has a row, and the rows are kept for the retention time. For this reason the controller leaves the content of a call, and the credentials of a call, out of it. The static part of the access-log policy is the ConfigMap `ambit-access-log-base`. The controller reads each expression in its `frontend.accessLog.attributes.add` as CEL. If the expression reads one of the values below, the controller does not write that attribute into the policy, writes the line `the access-log base was changed by the controller` into its log, and names the attribute and why in the annotation `ambitproject.dev/access-log-base-changes` of the policy. These are refused too:

- an expression that is not valid CEL, and an entry that has no name, or whose name or expression is empty or longer than the policy allows (256 and 16,384 characters);
- a call of `variables()` (it returns every attribute of the call) or of `unredacted()` (it shows a value that the gateway hides);
- a whole object that holds one of these values (`llm`, `mcp`, `mcp.tool`, `request`, `response`, `source`, `request.headers`, `response.headers`), used as a value, or a function called on such an object. `has(...)` on such an object is allowed, because it reads nothing of it;
- an index that is not a fixed name (for example `llm[x]`).

| Value | What it holds |
|---|---|
| `request.body`, `request.bodyPrefix`, `response.body`, `response.bodyPrefix` | the body of the HTTP request or response |
| `llm.prompt`, `llm.completion`, `llm.toolCalls`, `llmRequest` | what was sent to a model, what it answered, the tool calls it made (with their arguments), the raw request |
| `mcp.tool.arguments`, `mcp.tool.result`, `mcp.tool.error` | the arguments, the result and the error of a tool call |
| `mcp.toolsList`, `mcp.promptsList`, `mcp.resourcesList`, `mcp.resourceTemplatesList`, `mcp.params`, `mcp.result` | the lists and the payloads of an MCP request or answer |
| `callout` | the answer of a policy callout |
| `guardrails`, except `phase`, `guard` and `action` of each element | the text of a prompt-guard webhook |
| `upstreamCalls`, `source.connectHeaders` | the headers that the gateway sends to a backend after it signed in, and the headers of the connection |
| the headers `authorization`, `proxy-authorization`, `cookie`, `set-cookie` and `x-api-key`, and `request.headers` or `response.headers` as a whole | credentials of the caller |

The headers `authorization` and `x-api-key` may be tested or cut short, and nothing else: a test that a header is there (`"x-api-key" in request.headers`), `startsWith` with a fixed text, `size()`, `type()`, and `substring(0, n)` with whole numbers and `n` of 10 at most, with a choice by `?:` or `replace("Bearer ", "")` in front (the chart reads the first 10 characters of a key this way, to name the key in the record). Any other use of these two headers is refused. The other headers are read by a fixed name, for example `request.headers["x-ambit-route"]`.

Attributes that say how a call went stay allowed, for example `llm.requestModel`, the token counts, `mcp.tool.name`, `mcp.sessionId`, `request.path` and `response.code`. The list was read from the CEL attributes of agentgateway v1.8.1 and is checked again at each agentgateway update. The collector target and the Gateway are fixed as well: `frontend.accessLog.otlp.backendRef` is always the collector Service of the chart, `frontend.accessLog.otlp.protocol` is `GRPC`, and `targetRefs` of `ambit-access-log` is the Gateway `ambit`.

A record of audit-only mode that has no `ambit.wouldRefuse` field has no verdict (for example right after a restart of the controller while a change of the rules waits); it does not mean that the rules would have allowed the call.

## Sessions (experimental)

The console shows sessions on the **Sessions** page (**Evidence → Sessions**) and the steps of one session as a replay: see [The Sessions page](console.md#the-sessions-page). The page uses the two endpoints below.

A **session** is the calls of one actor on one entrance that belong together. The two Sessions endpoints are **experimental in 0.11.x**: a later release may change them, with a note in the release notes, as for the [agent API](agents.md#public-api-experimental). They need `evidence.enabled: true` and are for admins only, like `GET /api/audit`.

In plain words: the audit log is a list of single calls; a session is a group of calls that one agent made in one run. Ambit cuts the list into sessions for you, so you can read what an agent did from the first call to the last.

**What is one session.**

- The calls of one **actor** are one session when they carry the same **client session** (the session ID the agent program sends, see [Session fields in the record](#session-fields-in-the-record); the MCP session ID is used when there is no client session). The calls can be hours apart. The actor is the agent, else the key, else the person, unless you choose another grouping with `by`.
- Calls with **no** session ID are cut by a **gap**: a call that comes **more than 1,800 seconds (30 minutes)** after the one before starts a new session. Exactly 1,800 seconds is still the same session. The gap is fixed; there is no setting for it.
- The same client session ID from two different actors is **two sessions**. An ID joins calls of the same actor only, because a client can send any text.
- Two entrances (`private` and `public`) are never one session.
- A call with an ID and a call without one of the same agent are cut separately: the model calls of an agent run usually carry the agent's session ID, and its tool calls usually carry only an MCP session ID (or none), so they are often **two sessions**. Use `all=1` (below) to see them together.
- The ID is text that the client chose. It groups calls and proves nothing, and the page never uses it to decide who may do what.

The list counts the same calls as [Usage](usage.md): protocol messages (`initialize`, `tools/list`) are not steps, and the refused and failed counts equal the Audit counts for the same period.

**How the two cards count a person.** Tool health (People affected) and Most refused (People) both count a person by one expression: the email of the call, else its token subject (`if(email != '', email, subject)`), whatever agent made the call. A call with neither an email nor a subject is not a person. The rule is the same as the `person` grouping of Usage and one expression in the code (`personSQL` in `internal/console/toolhealth_api.go`). The subject can be the agent's own identity when the agent signs in with its own token without an email; such an agent counts as one person. A key call has no token subject (the collector clears `jwt.sub` on every request that presents a key). The subject comes from the `subject` column of `ambit_steps_v1` on Most refused and from the `subject` column of the daily summary on Tool health. **Two holders of one email address count as one person on these two cards and in Sessions** (they group by email or subject, not by the person ID). The person ID (`ambit.person`) is what Audit shows, filters on and exports.

### `GET /api/sessions`

Answers `200` with JSON, `400` for a wrong parameter, `503` while the table does not exist yet (the console creates it after the collector has created `otel_logs`) and `502` when the audit store does not answer.

| Parameter | Value |
|---|---|
| `period` | `24h` (default), `7d` or `30d`, back from now. Do not combine with `from` and `to` |
| `from`, `to` | `2026-12-03` or RFC 3339; the end is not included. At most 30 days; with `by=provider`, `server` or `tool` at most 7 days |
| `by` | How the list is grouped: `agent-run` (default: the agent, else the key, else the person), `person` (email), `agent`, `key` (key ID), `client-session`, `provider` (the part of the model name before `/`), `server`, `tool` (shown as `server · tool`). A call without the attribute (no key ID, no agent, no email, no model provider, no server or tool, or no identity at all, such as a refused call of an unknown caller) is in the group with the empty value (`_` in the address). That group is cut by actor, so the calls of different callers are never one session. With `provider`, `server` and `tool` the sessions are those of one actor, counted over the calls with that value, so a session that used two servers is in two rows |
| `outcome` | `any` (default), `refused` or `failed`: only sessions with at least one such call. The sessions are cut first, so this never changes where a session starts or ends |
| `q` | A search text, at most 200 characters without control characters: only sessions with a call whose email, agent, key ID, server, tool or model contains it (not case-sensitive; a text, never a pattern). A key (`ambit_` and more) gives `400` |
| `server`, `tool`, `model`, `reason` | Exact filters on one call (not a text search; a key gives `400`). With `outcome=refused` or `failed`, a session matches only when **one call** has that outcome and all the given values together. `reason` is the refusal code (`ambit.refusal`), `budget-limit`, `prompt-guard`, or `none` for a refused call with no reason recorded. Without `outcome`, a session matches when one call has all the values. Used by the rows of the [Tool health and Most refused cards](usage.md#tool-health-and-most-refused-sessions-page-cards) |
| `limit`, `offset` | 1 to 200 (default 50; a larger value is cut to 200), and the sessions to skip |
| `format` | `json` (default) or `csv` |

The answer has `period`, `by`, `outcome`, `limit`, `offset`, `hasMore` (another page exists; there is no total), `since` (the first time the table covers) `filling` (`true` while the [one-time copy](#where-sessions-are-stored) of older calls still runs), `cardFieldsMissing` (only present, and `true`, when the console could not read the card fields of the page, see below) and `sessions`, newest end first (equal ends: by value). Each session has:

| Field | Meaning |
|---|---|
| `group`, `value` | The grouping and the group value |
| `address` | The path of the replay (below). Use it as given |
| `actorKind` | `agent`, `key`, `person` or `none` |
| `start`, `end` | Times of the first and last call, UTC, with nanoseconds |
| `steps`, `modelCalls`, `toolCalls`, `refused`, `failed`, `tokens` | Counts; `tokens` is input plus output |
| `servers`, `models` | Up to 3 names each |
| `source` | `client` (the agent's session ID), `mcp` (the MCP session) or empty (cut by the gap) |
| `inputTokens`, `outputTokens` | The two parts of `tokens` |
| `ingress` | `private` or `public`: the entrance of the calls (a call that logged no entrance is `private`) |
| `agent`, `agentMode`, `person` | The first agent of the session (empty when no call has one), whom it acts for (`itself` or `person`; empty when unknown, and for calls from before the upgrade) and the email of the first call that has one (empty when the agent acts as itself: the email of its service account is not a person) |
| `platform` | The platform that the agent's owner declared (Ambit does not check it), from the first call that has one |
| `clientProgram` | `claude-code`, `opencode` or `codex` when the client session ID told it (see `ambit.session.program`), else empty (the API passes no other value, whatever the table holds). The page shows it as "Claude Code session", "Codex session" or "opencode session", else "Client session" |
| `guard` | `masked`, `withheld`, `injection` and `compressed`: the number of calls of the session that have a record of that kind from the guard (masking, a withheld result, an injection finding of any action, compression). The same records and the same rule as in the replay: a record counts only when it names the same email as its call. A record delivered twice counts once |
| `calls` | 12 counts: the calls of the session in 12 equal parts of its time, from the first to the last call. They add up to `steps` |

The fields from `agent` to `calls` come from one more query, for the sessions of the page only. If that query fails (a time-out, for example), the list is still answered: the sessions and all their other fields are there, `cardFieldsMissing` is `true`, and `agent`, `agentMode`, `person`, `platform`, `clientProgram` are empty and `guard` and `calls` are absent (an absent count is not a zero). The page says so once.

`format=csv` gives the table as CSV with a first line that names the period and the filters. Columns: `group`, `value`, `start`, `end`, `steps`, `model_calls`, `tool_calls`, `refused`, `failed`, `tokens`, `servers`, `models`, `source` (names joined with `; `), `input_tokens`, `output_tokens` and `ingress`. The CSV has none of the other fields (agent, person, platform, program, guard, calls): they cost one more query, which the JSON list runs only for the sessions of its page. A CSV has at most 10,000 rows (`limit` up to 10,000, default 10,000); a text cell that starts with `=`, `+`, `-`, `@`, a tab or a carriage return gets a leading `'`, as in the [evidence exports](compliance.md#evidence-exports).

### `GET /api/sessions/{group}/{value}/{start}`

The calls of one session in time order. `group` is the `by` name, `value` is the group value as **base64url text without padding** (the empty value is `_`), and `start` is the session's start time with 9 digits, for example `2026-12-08T09:14:02.123456789Z`. Take the whole path from the `address` of the list: the value is never a key, so a key ID may be in it but never a key. `404` when no session starts there. A session that began before the period starts, in the list, at its first call in the period, and the replay of that address begins there and goes on to the end of the session, also past the end of the period. An address with the time of a call in the middle of a session gives the rest of the session from that call, not a `404`; the replay reads at most 30 days from the start. Two sessions of different actors with the same group value and the same start time to the nanosecond have one address; the replay shows the one of the first actor in alphabetical order.

| Parameter | Value |
|---|---|
| `all` | `1`: also every call of the same actor in the whole minutes from the session's first to its last call, including the calls of other sessions. Each step then has `inSession` (`true` or `false`). Another actor's calls are never added. It is the way to see the model calls and the tool calls of one agent run together |
| `format` | `json` (default) or `csv` |

The answer has `group`, `value`, `start`, `end`, `all`, `truncated` (`true` when the session has more than 5,000 calls; the first 5,000 are shown) and `steps`. Each step has `time`, `kind` (`llm`, `mcp` or `other`: a model-list call), `actor`, `actorKind`, `email`, `keyId`, `agent`, `identity`, `ingress`, `clientSession` (the hash), `sessionSource`, `provider`, `model`, `router`, `server`, `tool`, `outcome` (`ok`, `refused`, `failed`, `would-refuse` or `other`: the classes of the [Audit filter](#api)), `refusal`, `limit`, `status`, `mcpErrorCode`, `promptGuard` (what the prompt guard did, as one word, like `promptGuard` in `GET /api/audit`: `reject`, `audit`, `mask`, `allow` or empty), `durationMs`, `inputTokens`, `outputTokens`, `requestBytes`, `callId`, `spanId` and, with `all=1`, `inSession`. A step with a `callId` and an `email` has `guard` when the guard wrote records for the call (a record is tied to a call only when it has the same email, as in `GET /api/audit`; a call without an email, such as an agent's own, has none), read from one minute before the first step to five minutes after the last: `masking`, `withheld`, `injection` and `compression`, in the same shapes as in `GET /api/audit` (counts and names only, never content). A model call has no `callId` and no `guard`, and is still a step. The CSV has one row per step; its columns are `time`, `kind`, `actor`, `actor_kind`, `email`, `key_id`, `agent`, `identity`, `ingress`, `client_session`, `session_source`, `provider`, `model`, `router`, `server`, `tool`, `outcome`, `refusal`, `limit`, `status`, `mcp_error_code`, `prompt_guard`, `duration_ms`, `input_tokens`, `output_tokens`, `request_bytes`, `call_id`, `in_session`, `masking_places`, `withheld_reason`, `injection`, `compression_bytes_in`, `compression_bytes_out`, with the same formula guard and at most 5,000 rows.

```sh
# Sessions of the last 7 days that had a refused call; then the first one, with the other calls of the same agent in that time:
curl -s -b "$COOKIES" "$CONSOLE/api/sessions?period=7d&outcome=refused&limit=20"
curl -s -b "$COOKIES" "$CONSOLE$ADDRESS?all=1"
```

### Where sessions are stored

The console keeps one row for each call in the ClickHouse table `ambit_steps_v1`, filled by a materialized view from `otel_logs`, with the retention of the raw records (`evidence.retention`, rounded up to whole days, like the Usage summary). **The table holds personal data** (the email, the token subject, the token issuer and the key ID of each call; see [Offboarding](offboarding.md#stored-usage-data-of-the-person)). The columns are `ts`, `actor`, `actor_kind`, `email`, `key_id`, `agent`, `identity`, `groups`, `ingress`, `client_session`, `session_source`, `kind`, `provider`, `model`, `router`, `server`, `tool`, `outcome`, `refusal`, `limit_hit`, `status`, `mcp_error_code`, `prompt_guard`, `duration_ms`, `input_tokens`, `output_tokens`, `request_bytes`, `call_id`, `span_id`, `agent_mode`, `platform`, `client_program`, `subject` and `issuer`; it holds no prompt, no tool content and no error text. `subject` is `LogAttributes['jwt.sub']` and `issuer` is `LogAttributes['ambit.token_issuer']` of the call (new in 0.9.0), filled by the view for new calls; older person rows with no email get `subject = actor` by the in-place fill below, and older agent rows keep an empty `subject` and `issuer`.

**Older calls.** A materialized view fills a table only with new records, so after the upgrade the console copies the last 30 days (or `evidence.retention`, when it is shorter) from `otel_logs` into the table, **once**, in the background, one UTC day at a time, oldest first. It writes a log line for each day (`steps backfill: day copied`) and the metrics `ambit_steps_backfill_days_total{result="done|failed"}`, `ambit_steps_backfill_rows_total` and `ambit_steps_backfill_pending_days` on the console's metrics port. The answer says `filling: true` until it is done. Calls from before the upgrade have no session ID, so the gap rule cuts them. The three columns `agent_mode`, `platform` and `client_program` are new in 0.8.0: the console adds them to a table that an earlier console made, and the calls that table already holds keep them empty (a card then shows no platform, no program and no word about whom an agent acts for). A table that the console creates for the first time has them from the one-time copy on, for every call that has the field in its record. The view takes the records at or after the *cutover* (one minute after the view is created, kept in the view's comment), and the copy takes only the records before it, so no call is counted twice, even when records arrive while the copy runs. The copy starts 2 minutes after the cutover, so records that arrive a little late (on any of the days) are copied; **a record that reaches ClickHouse more than 2 minutes after the cutover, with a time before it, is in neither and is not counted.** If the retention is raised while the copy runs and the console restarts, the copy starts again from its first day. The table is partitioned by UTC day, whatever the time zone of the ClickHouse server. After each copied day the copy deletes the rows of erased people (it reads the day's distinct email and actor values, hashes them in Go with the capture salt, matches them against the erased marks and deletes the matches with a parameter array, within the mark's period when it has one; it reads the day's subjects and, for the pair tombstones, the no-email subjects and issuers, hashes them in Go, matches them against the salted subject tombstones and deletes the matches by value, within the tombstone's period when it has one; no SQL carries the capture salt), so an erasure that runs while the copy runs stays complete. The table `ambit_steps_state_v1` holds the progress and salted hashes of erased subjects (it holds no email or raw subject): after a restart the copy goes on after the last finished day, and a day that was not finished is replaced, never added to.

**The token subject and issuer (0.9.0, issue 945).** `subject` and `issuer` are new in 0.9.0, added to an existing table with `ALTER TABLE ... ADD COLUMN IF NOT EXISTS subject String, ADD COLUMN IF NOT EXISTS issuer String`. New rows get both from the view. At each start of a 0.9.0 console on the holder of its Lease, the deterministic person-row fill runs over the whole table (the table TTL bounds it): `ALTER TABLE ambit_steps_v1 UPDATE subject = actor WHERE subject = '' AND email = '' AND actor_kind = 'person'`. It leaves `issuer` empty there; an empty issuer means "cannot tell". There is no lookup of older agent rows in `otel_logs`, no watermark, no retention argument and no temporary table; the fill is idempotent and works the same on a `Replicated*MergeTree` table and while the view writes new calls. Older agent rows keep an empty `subject` and `issuer`; agent calls with a subject and no email count as a person from the upgrade on, and older calls are not counted. Each pass ends with deterministic DELETEs of the rows with no email whose `subject` or `(subject, issuer)` pair is a salted tombstone of an erasure stored in `ambit_steps_state_v1` (pairs, every subject, and subjects without an issuer), in batches of at most 100 hashes per statement. The SELECT lookups run with `log_queries = 0`, so they stay out of `system.query_log`; the deterministic DELETEs keep ClickHouse's normal logging: the console's DELETE commands keep the email, subjects and issuers in `system.mutations` until 100 later finished mutations of `ambit_steps_v1` (`finished_mutations_to_keep`, default 100; on `ambit_steps_v1` that can mean months; and in Keeper for a `Replicated` table), and they are also in `system.query_log` and likely in the server log until their own retention. The fill and copy match tombstoned rows in Go and DELETE by value, so no SQL carries the capture salt. A fingerprint of the capture salt (the first 8 bytes of its SHA-256) is stored in the state table with the first tombstone; if the salt changes, the fill and the creation copy log an error, count it in `ambit_steps_subject_salt_changed_total` and stop with an error that says the salt changed. Because the fill only updates rows that exist, an erasure before, during or after it stays complete: a deleted row is never brought back.

The queries read this narrow table, not the `Map` column of `otel_logs`. [Performance](performance.md#sessions-list-and-replay) has the measured times at one million calls a day.

## The call panel

Each call is one line in the table: the time, what it was, the server or model, the outcome and the tokens, with short badges (service account, agent, public, injection, shortened). Click a row, or focus it with Tab and press Enter, to open the **call panel** on the right (on a tablet it is a drawer; on a phone it is under the table). **Esc** closes it, and **Up** and **Down** move to the call before or after. The panel holds every fact of the call:

- the time (UTC), and who made it: a person, a service account, or an agent with its mode, its declared platform (what the owner said; Ambit does not check it), the owner when the key was made, and the owner now;
- what it was called with (a personal or agent key, a service account key, a sign-in token) and the key ID, never a key;
- the entrance (private or public), the request, and the **MCP server** or **model**, each a link to its page;
- the outcome and the reason, **why the gateway refused it** ("No access rule lets this person use the model, server or tool"), and for a 429 **which Budget limit** refused it (see [Why a call was refused](#why-a-call-was-refused)); for a call made with an invalid key, the first 10 characters of the key and, when a stop deleted it, the agent it belonged to (a call that `ambit-guard` refused shows the guard's rule and reason, for example `rule limit-message: argument message must not contain secret`, and counts as **refused**; a result that the injection guard refused counts as **refused** too (`MCP error -32001`), and a result that the guard could not check counts as **failed** (`MCP error -32603`), each with the reason of the withhold from the guard's record), and, in [audit-only mode](guides/audit-only.md), the verdict and the version of the rules;
- what the prompt guard did, the injection rules that found something, the result compression lines, how many places the guard **masked** in the result, and the **reason** when the guard **withheld** the result (never the content of a result);
- the tokens, and the call ID.

![The call panel next to the Audit table: an MCP call with its injection finding and its compressed result.](assets/console/audit-call.png)

The call ID is in the address (`?call=<id>`), so you can send a link to one call. The page finds the call in the period of the search (the two days in the dates): if you open a link to an old call, set **From** and **To** to include it. The gateway gives a call ID to MCP tool calls. Any other call (a model request, a refused call, a call from before 0.5.0) has none; the panel names it by its time instead (`call=at-2026-12-04T09:58:00.123456789Z`) and shows that time to the nanosecond. A link finds the call by the exact time, so it must hold all nine digits that the call row's address holds. Two calls in the same millisecond have different names. In the rare case that two calls have the same nanosecond, the panel shows both, one after the other, with a note.

## The search is in the address

Every field of the search, the period and the page are in the address of the page, so you can send a link, open it in another tab and get the same form and the same results. **Back** goes to the earlier search. The names are the same as in the API:

| Address | Meaning |
|---|---|
| `email`, `model`, `server`, `tool`, `outcome`, `agent`, `ingress` | The filters above. `outcome` is `allowed`, `refused`, `failed` or `would-refuse` |
| `key` | A key ID |
| `identity` | `service-account`, `key` or `jwt` |
| `refusal` | `any`, or a reason code |
| `platform` | The declared platform |
| `from`, `to` | Days (UTC), `2026-12-03` |
| `page` | The page, from 1 |
| `call` | A call ID: opens the call panel (see above). Searching again closes it |
| `protocol` | `true` shows protocol messages |
| `mode` | `invalid` (requests with an invalid key) or `approvals` (MCP app requests and approvals) |

A value that is not valid (a name with spaces in `agent`, a date that is not a date, a key that is not a key ID) is ignored. An address with no parameter does not search until you press **Search**.

Example: `/audit?server=github&outcome=refused&from=2026-12-03&to=2026-12-04` lists the refused calls to the server `github` on those two days.

## Export CSV

**Export CSV** exports exactly the current filters: all pages of the search, not only the page you see, up to the newest 10,000 calls. The export ends at the moment you press the button, so new calls do not shift its pages (a call the collector stores late, with an older time, can still move the pages by one). If **Only results with an injection finding** is ticked, the file holds only those calls. If there are more, the page says so; narrow the period or the filters. The last columns are `call_id`, `masked_places` (how many places the guard masked) and `withheld_reason`. The columns `refusal`, `limit`, `limit_group`, `key_prefix` and `key_agent` come last, after `withheld_reason`.

## Two other searches

Choose another **Search** mode to list the requests made with an **invalid key** (wrong, revoked or expired; they have no person), the **MCP app requests and approvals**, the **Refused sign-ins and console requests**, or the **Console test presses**. These take only the period (and, for approvals, refusals and presses, an email).

The refusals list shows each refusal that is not a call to a gateway: a refused sign-in of a hosted agent, a refused consent or token request, the sign-in rate limit, a console API request answered with `401` or `403`, a refused `ambit key create` sign-in, and a key or agent that the console would not make. Each row has the time, the area, the person (or, for `ambit-auth` refusals with no person, the caller's address), the console role, the route, the reason and the HTTP status. The areas and reasons are in [Compliance](compliance.md#refused-sign-ins-and-console-requests). **Export CSV** exports the list. Repeats of the same refusal in a loop are counted in the `suppressed` column of the next row, not written one by one.

## API

`GET /api/audit` (admins). Answers `200` with JSON, `400` for a wrong parameter, `502` when the audit store does not answer.

| Parameter | Value |
|---|---|
| `email` | A person's email. Empty or absent: everyone |
| `agent` | An agent's name (`a-z`, `0-9`, `.`, `_`, `-`, at most 64 characters) |
| `platform_declared` | A declared platform, same characters |
| `ingress` | `private` or `public`. A call on the private path logs no entrance, so `private` also finds the calls with an empty entrance |
| `model`, `server`, `tool` | A name, at most 200 characters, exactly as the call rows show it |
| `outcome` | `allowed`, `refused`, `failed` or `would-refuse` |
| `call` | A call ID (the `callId` of a call): exactly one call, or none. Give a `from` and a `to` that include its time. The console uses it to open the call panel |
| `key` | A **key ID**: 12 characters from `a-z` and `2-7`. Take it from `GET /api/admin/keys` (`id`). Anything else, a key included, gives `400` and is not repeated in the answer. The text filters (`email`, `agent`, `platform_declared`, `model`, `server`, `tool`) refuse a value that holds a key (`ambit_` and more characters) in the same way |
| `identity` | `service-account`, `key` or `jwt` |
| `refusal` | `any` lists the calls with a refusal reason; or one reason code (`no-rule`, `agent-stopped`, ...). Anything else gives `400` |
| `guard` | `any` lists only the calls the prompt guard acted on: it rejected them, would have rejected them (audit-only mode) or masked them. The Overview uses it to count guard findings |
| `protocol` | `false` leaves out protocol messages (`tools/list`, `initialize`). Absent: they are included |
| `from`, `to` | `2026-12-03` or RFC 3339; the end is not included. Default: the last 30 days |
| `limit` | Calls to return, 1 to 1000. Default 1000. The console asks for 100 |
| `offset` | Calls to skip, newest first. Default 0 |

`invalidKey=true`, `approvals=true`, `refusals=true` and `tests=true` are separate searches and do not mix with the filters above or with each other. They take no `limit` or `offset` (a request with one is answered 400): they show the newest 1000. `refusals=true` takes `email`, `from` and `to`, and answers `{refusals, email, from, to, limited}`: the newest 1000 refusals first, `limited` is `true` when there are more. Each refusal has `time`, `area`, `reason`, `actor`, `role`, `route`, `status`, `agent`, `grant`, `client`, `source` and `suppressed`. `tests=true` takes the same parameters and answers `{tests, email, from, to, limited}`: the presses of the test buttons of the server and model pages (including the presses the console refused before it made a key), newest 1000 first. Each press has `time`, `actor`, `role`, `object` (`server/<name>` or `model/<name>`), `action`, `tool`, `outcome`, `reason`, `keyId`, `keyDeleted` and `suppressed`.

The answer has `calls`, the `total` of calls that match (without `limit` and `offset`), `limit`, `offset`, and `limited`, which is `true` when more calls match than the answer holds. If only the count fails (for example a time-out on a very large period), the calls are still returned, `total` is `null` and `limited` is `true` when the answer is full. It also repeats the filters. Each call has `callId` (the gateway's ID of the call; absent for calls from before 0.5.0), `masking` (`{"count": 3}`: how many places the guard masked in the result; absent when nothing was masked or without `evidence.enabled`), `withheld` (`{"reason": "injection-rejected"}`: why the guard withheld the result, see [Withheld results](concepts.md#withheld-results); absent otherwise), `time`, `email`, `server`, `tool`, `model`, `status`, `error`, `keyId`, `identity`, the token counts, the fields described in [Agents](agents.md#audit) and, when they apply, `refusal`, `limit`, `limitGroup`, `keyPrefix` and `keyAgent` (see [Why a call was refused](#why-a-call-was-refused)). Records from before 0.7.0 do not have them.

```sh
# The refused calls of the last two days, 100 at a time (second page):
curl -s -b "$COOKIES" "$CONSOLE/api/audit?outcome=refused&from=2026-12-03&to=2026-12-05&limit=100&offset=100"

# Every call made with one key (the ID comes from GET /api/admin/keys):
curl -s -b "$COOKIES" "$CONSOLE/api/audit?key=abcdefghij23&from=2026-12-01&to=2026-12-08"

# Every call of every service account:
curl -s -b "$COOKIES" "$CONSOLE/api/audit?identity=service-account"
```

### Cost of a search without an email

A search with no email reads the whole period. The audit store keeps its records by time, so the period is the limit: every search has one, and the total is counted over the same period. A search of a few days is quick; a search of a whole year with no filter reads every record of the year. Narrow the period or add a filter for a large audit trail.
