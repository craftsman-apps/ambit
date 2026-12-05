---
title: Compliance and audits
description: How Ambit's features map to SOC 2, ISO/IEC 27001:2022 and EU AI Act controls, which evidence you can show an auditor today, and what Ambit does not cover.
---

# Compliance and audits

Ambit runs in your cluster, so your audit covers it, in the same way it covers the rest of your systems. Ambit has no SOC 2 report and no ISO certificate of its own, and it does not plan to pursue one now. This page helps you pass **your** audit. It maps what Ambit does to the controls that auditors ask about, and it says where the evidence is today.

Three points to keep in mind:

- Ambit supports a control. It does not satisfy a control by itself. Your auditor judges your whole system: your identity provider, your cluster, your processes and your people.
- **Settings → Evidence export** exports three ready-made ZIP files for an auditor: an access review for a date, the offboarding records of a period, and the audit log of a period (see [Evidence exports](#evidence-exports)). Other evidence is on console pages, in ClickHouse queries, in Kubernetes objects in Git, and in Helm values.
- Ambit is Alpha software (see [Status](index.md#status-alpha)). Read [Limits](#limits) before you give any of this to an auditor.

This page is not legal advice.

## Where the evidence is

| Source | What it holds | How you get it |
|---|---|---|
| **Audit** page in the console (admins only) | Every call through the gateway: time (UTC), email, route, server, tool, model, status, tokens, routing label. Denied calls are included, with the model name the person asked for; model-list calls (`/v1/models`) are shown as "Model list". Requests with a wrong, revoked or expired key have no person: a second search lists them with time, path, status, the gateway's reason and the client address. A third search, **MCP app requests and approvals**, lists who asked for an MCP server, who approved or denied it, who approved changed tool definitions, and every refused attempt (for example a viewer who tried to approve, or a person who tried to approve their own request), with time, role, server, image or URL, comment and reason. A tool call whose result the guard shortened or compressed has a "shortened" or "compressed" tag and, for each compressed text, the sizes before and after, the type and the number of cuts (`GET /api/audit`: the field `compression`; the CSV: the last three columns `result_bytes_in`, `result_bytes_out`, `compression`). | Search all calls of a period (no email needed), newest first, 100 to a page, with filters for email, model, MCP server, tool, outcome, key (picked by name), service accounts, agent, declared platform and entrance; the search is in the page address, so it can be shared. Two other searches: requests with an invalid key, and MCP app requests and approvals. **Export** to CSV holds the current filters. See [Audit](audit.md). Needs `evidence.enabled: true`. |
| **ClickHouse** table `otel_logs` | The same records, as the source data. | Your own SQL queries. Retention is `evidence.retention` (default `8760h`, one year). The key ID of a call made with a personal key or a service account key is in `LogAttributes['ambit.key_id']`; `LogAttributes['ambit.identity']` is `service account`, `key`, `invalid key` or `jwt`. The calls of an [agent](agents.md) (experimental) also carry `ambit.agent`, `ambit.agent_mode`, `ambit.agent_owner_at_issue`, `ambit.platform_declared` (what the agent declared, never a proof), `ambit.grant_id`, `ambit.token_issuer` and `ambit.ingress` (`private`), read only from the verified key; records from before 0.6.0 do not have them. The Audit page and its CSV do not show the key ID. The records of MCP app requests and decisions have `LogAttributes['ambit.kind'] = 'app-approval'`; see [MCP app requests and approvals](#mcp-app-requests-and-approvals). The AccessRules in force are recorded as `LogAttributes['ambit.kind'] = 'access-snapshot'`; see [Access snapshots](#access-snapshots). |
| **ClickHouse** tables `ambit_llm_daily_v1`, `ambit_compress_daily_v1`, `ambit_classifier_daily_v1` | Daily counts behind the Savings page: requests and tokens per day, group, router and model; compressed tool result texts and bytes per day, group, server and type; router classifier calls and tokens per day, group and router. They hold no email and no content. Group names are the only identifying text (the Usage table above is different: it holds emails). | Your own SQL queries. Retention is `evidence.summaryRetention` (default `26280h`, three years). They count from the day the console created them; there is no backfill. |
| **ClickHouse** table `ambit_calls_daily_v2` | Daily counts behind the [Usage](usage.md) page: calls, refused, failed and would-refuse calls, tokens (input, output, cached input) and request times, per UTC day, kind (model request or tool call), person, key, agent, entrance, model, server, tool and outcome. **It holds personal data**: each person's email and token subject, the groups as logged, and the ID of the key. It holds no prompt, no tool content and no error text. | Your own SQL queries; `GET /api/usage/summary` and `GET /api/usage/breakdown`. Retention is `evidence.retention` (default `8760h`, one year), the same as the raw records, not `evidence.summaryRetention`. It counts from the day the console created it; there is no backfill. To delete one person's rows, see [Offboarding](offboarding.md#stored-usage-data-of-the-person). |
| **Usage** page (admins only) | Requests, tokens and estimated cost per day, and the breakdowns by model, person, group, key, agent, entrance, MCP server and tool, with refused calls and errors. | Console. See [Usage](usage.md) for the API (`GET /api/usage` is deprecated). |
| **Kubernetes objects** (`AccessRule`, `Model`, `Server`, `Budget`, `ModelRouter`, `Connection`) | Who may use what. With GitOps mode, every change is a pull request with its author, reviewer and time. | `kubectl get`, or your configuration repository. |
| **Settings → All keys** (admins only) | All personal API keys and service account keys, and the history of key changes: who created or revoked which key, settings changes, sign-ins that changed groups, and for service accounts `sa-create`, `sa-delete`, `sa-delete-key` and `exposed` (a key's end date lowered because the admin who issued it was offboarded) (newest 500). | Console. |
| **Settings → Service accounts** (admins only) | Each [service account](service-accounts.md): identity, group, description, who created it and when, its keys with who issued each one, and warnings (an issuer offboarded, a key not used for 30 days). The Audit page marks calls made by a service account. | Console. |
| **Settings → Evidence export** (admins only) | Three ZIP files, each with CSV files and a `manifest.json` (rows and SHA-256 of each file, the exact SQL, each source's available period): **Access review** for a date, **Offboarding** for a period, **Audit log** for a period. An export history with each ZIP's SHA-256. | Console; or `GET /api/evidence/{access,offboarding,audit}.zip` with an admin session. See [Evidence exports](#evidence-exports). |
| **`GET /api/evidence/agent-stop/<agent>.zip`** (admins only, experimental) | The stop of one [agent](agents.md#stopping-an-agent): the steps with seconds from the request, the agent's calls after it, and the measured counts. Needs `evidence.enabled`. | API. |
| **Settings → Offboarding** (admins only) | One record per person who left: trigger, sessions ended, gateway block, keys deleted, and each app vendor's answer to the revocation request. | Console. |
| **Servers** page | Requests to add an MCP server: who asked, who decided, the decision and the image digest. A person cannot approve their own request. An admin can add a server directly, with no approval; that is recorded as `added`. | Console. The flow is described in [Ask for an MCP app and approve it](guides/request-an-app.md). The same steps are also audit records (above), which stay when a `ServerRequest` is deleted. |
| **Helm values** | The settings that matter to an auditor: token issuers, TLS, `bootstrapAdmin.enabled`, `apiKeys.*`, `serviceAccounts.*`, `evidence.*`, `limits.*`, `protection.enabled`, `protection.compressionAudit.caller`. | `helm get values ambit -n ambit-system`, or your values file in Git. |

The Audit and Usage pages and the ClickHouse records exist only with `evidence.enabled: true`. The default is `false`.

### MCP app requests and approvals

The console writes one record for each step of an MCP app (an MCP server) request, through the same collector as the gateway's records, into `otel_logs`, with the same retention (`evidence.retention`). It also writes a Kubernetes Event on the `ServerRequest` (or the `Server`), but Kubernetes keeps Events for one hour by default, so use the records in ClickHouse as the evidence.

| `ambit.app.action` | When |
|---|---|
| `requested` | A person sent a request. |
| `approved` | An approver approved it. In GitOps mode, written when the console sees the pull request merged: the time is the merge time, and the person is the approver who opened the pull request. |
| `pull-request-opened` | GitOps mode: an approver approved, and the console opened the pull request. |
| `denied` | An approver denied it. |
| `withdrawn` | The person who made a request took it back while it waited. |
| `added` | An admin added a server directly, with no request and no approval (`POST /api/servers`). The record has no request. In GitOps mode it is written when the pull request is opened and carries its link. |
| `tools-approved` | An admin approved changed tool definitions (tool pinning, `protection.enabled`). |
| `removed` | The `Server` object was deleted, by anyone: the console, `kubectl`, or Argo CD pruning a server that left your configuration repository (GitOps mode). Written by the controller. See [Removing an app](#removing-an-app). |
| `approve-refused`, `deny-refused`, `withdraw-refused`, `add-refused`, `tools-approve-refused` | The console refused the attempt. The reason says why: for example `role viewer may not decide on server requests`, `role viewer may not add servers directly`, `not the requester`, `own request`, `already approved`, `the pull request is still open`, `no such request`. |

Fields (`LogAttributes`): `ambit.kind` (`app-approval`), `ambit.app.action`, `ambit.actor` (the email from the console sign-in), `ambit.actor.role` (`admin`, `approver` or `viewer`; empty for a GitOps approval seen at the merge and for a removal outside the console), `mcp.target` (the server name), `ambit.app.request` (the `ServerRequest` name), `ambit.app.requested_by`, `ambit.app.image` or `ambit.app.url`, `ambit.app.comment` (the reason of the request, or the comment of the decision), `ambit.app.pull_request`, `ambit.app.tools` (a JSON array, for `tools-approved`) and `ambit.app.refused_reason`. A refused attempt does not record the comment the person typed. These records have no `jwt.email`, so the Audit search for one person's calls, the Usage page and the Savings page do not count them as calls.

Example query: who approved which MCP servers in March 2026.

```sql
SELECT Timestamp, LogAttributes['mcp.target'] AS server, LogAttributes['ambit.actor'] AS approved_by,
       LogAttributes['ambit.app.requested_by'] AS requested_by, LogAttributes['ambit.app.image'] AS image
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'app-approval' AND LogAttributes['ambit.app.action'] = 'approved'
  AND Timestamp >= '2026-03-01' AND Timestamp < '2026-04-01'
ORDER BY Timestamp
```

If the console cannot send a record to the collector, the step still happens, the console logs an error, and the alert `AmbitConsoleAuditSendFailed` fires (with `alerts.enabled`). The `ServerRequest` object still holds the request and its decision.

#### Removing an app

When a `Server` object is deleted, the controller writes one `removed` record with the server name, the request it came from (`ambit.app.request`, `ambit.app.requested_by`) and its image or URL. This covers every way a server can go away:

- **In the console** (removing an app from the Apps page, or removing an unfinished addition): the record names the signed-in person (`ambit.actor`) and their role (`ambit.actor.role`).
- **With `kubectl delete`**, or by Argo CD pruning the server after your configuration repository changed (GitOps mode): Ambit sees the deletion but not who did it, so `ambit.actor` is empty. The Git history of your configuration repository (the merged pull request) or the Kubernetes audit log of your cluster names the person; use the time of the record to find it. In GitOps mode the console does not remove a `Server` itself (it opens pull requests), so the record is written when Argo CD applies the merge, not at the merge.

Limits: the controller must be running when the `Server` is deleted. A deletion while the controller is down or restarting is not recorded; the Git history and the Kubernetes audit log still hold it. A removal record is not written as a Kubernetes Event (the object is gone). When the controller cannot send it, `ambit_controller_record_dropped_total` goes up and the alert `AmbitControllerRecordsDropped` fires, as for access snapshots. The person's name comes from an annotation the console sets just before the deletion; anyone who can edit `Server` objects with `kubectl` can write a different name there, as they can delete the server, so treat the actor of a console removal as the console's record, not as proof against a cluster administrator.

### Refused sign-ins and console requests

Every refused request that is not a call to a gateway is recorded, with who and why, in the same `otel_logs` table and with the same retention (`evidence.retention`). They are written by `ambit-console` and `ambit-auth`, through the same collector. `ambit-auth` sends records only with `evidence.enabled: true`; without it the refusal is still logged in the pod log of the component.

Fields (`LogAttributes`): `ambit.kind` (`refusal`), `ambit.refusal.area`, `ambit.refusal` (the reason, a fixed word: never text from the request), `ambit.actor` (the person's email, when known), `ambit.actor.role` (the console role, when the person is signed in to the console), `ambit.refusal.route` (console API: the route, for example `PUT /api/access-rules/{name}`), `ambit.refusal.status` (the HTTP status the caller got), `ambit.agent`, `ambit.grant_id` and `ambit.refusal.client` (the OAuth client ID), `ambit.refusal.source` (the caller's address as the public Gateway wrote it, only in `ambit-auth` records where no person is known; the console records have none, because the console sits behind the gateway and does not know the caller's address: the gateway's access log has it) and `ambit.refusal.suppressed`. The severity is WARN. These records have no `jwt.email`, so the Audit search for one person's calls, the Usage page and the Savings page do not count them as calls.

The reason codes are lowercase words joined by hyphens, like the codes of the gateway's `ambit.refusal` (`offboarded` and `agent-stopped` mean the same in both). The gateway writes `ambit.refusal` on its call records (`ambit.kind` is empty); these records have `ambit.kind = 'refusal'`. The two code lists are different, so always filter on `ambit.kind` when you query `ambit.refusal`.

| `ambit.refusal.area` | Where | `ambit.refusal` (the reason) |
|---|---|---|
| `oauth-sign-in` | The sign-in of a person at your identity provider, for a hosted agent (`ambit-auth`) | `offboarded`, `email-unverified` (no person: the address is only a claim of the identity provider), `service-domain`, `no-email`, `idp-error`, `idp-no-code`, `idp-exchange`, `idp-iss`, `nonce-or-issuer`, `deny-unreadable` (the offboarding list could not be read, so nobody is let in); with no person: `bad-resource`, `bad-callback`, `no-transaction`, `challenge-used` |
| `oauth-consent` | The consent page | `consent-denied` (the person pressed Deny), `server-not-allowed`, `connection-not-allowed`, `agent-refused`, `bad-resource`, `not-bound` (the consent link was opened in another browser session than the sign-in; the person is the one the sign-in was made for, not the one who opened the link, which is a sign that a link was passed on); with no person: `bad-origin`, `bad-csrf`, `challenge-used` |
| `oauth-token` | A token or a refresh of a hosted agent | `offboarded`, `agent-stopped`, `incomplete`, `unreadable`, `grant-before-rotation`, `grant-too-old`, `agent-unreadable`, `agent-inactive` |
| `oauth-limit` | The rate limits of `ambit-auth` | the name of the limit that was reached (`register-all`, the limit of all callers together, has no address); `ambit.refusal.source` is the caller's address |
| `oauth-authorize` | The request that starts a sign-in (`/oauth2/auth`) | the parameter that was wrong: `repeated-parameter`, `request-object`, `response-type`, `pkce`, `response-mode`, `client`, `resource`, `scope` (no person) |
| `oauth-register` | A client registration that `ambit-auth` refused | `bad-json`, `name`, `redirect-count`, `application-type`, `auth-method`, `grant-types`, `response-types`, `scope`, `redirect-duplicate`, `redirect`, `cap` (no person) |
| `console-api` (sign-in) | The console's sign-in of a person on the offboarding list, or when the list cannot be read (`/auth/callback`; see [Offboarding](offboarding.md#signing-in-to-the-console-after-offboarding)) | `offboarded` (with the person), `deny-unreadable` |
| `console-sign-in` | The console's own sign-in (`/auth/callback`) | `no-sign-in`, `sign-in-expired`, `state-mismatch`, `idp-error`, `idp-exchange`, `id-token-invalid`, `nonce-mismatch`, `no-email`, `service-domain` (no person) |
| `console-api` | A console API request answered with `401` or `403` | `not-signed-in` (`401`), `not-allowed` (`403`: the role is not enough, or a rule of the route). `ambit.refusal.route` names the route |
| `cli-sign-in` | `ambit key create` and the page `/cli` | `wrong-code`, `locked-out`, `locked-out-all`, `open-budget`, `code-not-usable`, `code-cancelled`, `request-not-found`, `poll-after-deny`, `poll-expired`, `poll-too-fast`, `start-too-fast`, `grant-expired`, `different-key` (the key that was made is not the one the person approved) |
| `key-create` | A personal key or service account key that the console would not make | `offboarded`, `keys-off`, `service-accounts-off`, `key-limit`, `not-allowed`, `sign-in-again` |
| `agent-create` | An agent or an agent key that the console would not make | `offboarded`, `agents-off`, `agent-limit`, `agent-not-active`, `not-allowed`, `sign-in-again` |

Press of the **Test** button on a tool that is not read-only: the record is a `console-test` record with `ambit.test.outcome` `console-refused` and `ambit.test.reason` `tool not read-only` or `no read-only tool` (phrases with spaces, as in the other `console-test` records, not codes of the list above; see [API keys](api-keys.md)).

A refusal that has its own record is not written twice: the refused steps of an MCP app request (`*-refused`, above) and the refused test presses keep their records. The page `GET /api/me` answers `401` to a browser that is not signed in; that is its normal answer and is not recorded.

A loop must not flood the record. A refusal that names a person is the same refusal when area, reason, person, route, agent and client are the same; a refusal that names no person is the same refusal when area and reason are the same, whatever the address (nobody can make up new keys with new addresses). The same refusal is recorded 5 times at once and then once every 10 seconds. The repeats that were left out are counted in `ambit.refusal.suppressed` of the next record of the same refusal. A repeat that is not recorded still leaves one line in the pod log (the first one after a record, then one every 10 seconds, with the count so far). If the loop stops, the last repeats are counted only when the same refusal happens again, so the count can be missing; and when very many different people are refused at once (more than 4096), they share one budget, which never holds the refusals that name no person. The limit applies to the `console-test` refusals above in the same way. If a sign-in address holds an Ambit key, the record shows the person as `(not shown)`. A record never holds a key, a token, a password, a code a person typed, or the content of a request.

Example query: who was refused in the last 7 days, and why.

```sql
SELECT Timestamp, LogAttributes['ambit.refusal.area'] AS area, LogAttributes['ambit.refusal'] AS reason,
       LogAttributes['ambit.actor'] AS person, LogAttributes['ambit.refusal.route'] AS route
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'refusal' AND Timestamp >= now() - INTERVAL 7 DAY
ORDER BY Timestamp DESC
```

The **Audit** page shows them in the search mode **Refused sign-ins and console requests**, and the audit evidence export has them in `refusals.csv`. If `ambit-console` or `ambit-auth` cannot send a record to the collector, the refusal still happens and is logged; the alert `AmbitConsoleAuditSendFailed` (console) or `AmbitAuthAuditSendFailed` (`ambit-auth`) fires.

### Access snapshots

With `evidence.enabled`, the controller writes a record of every AccessRule in force into `otel_logs`, through the same collector, with the same retention (`evidence.retention`). With these records you can see who was allowed to use what on a past date, also after the rules changed. A record is written:

- when a change of the rules or of the access mode is active in the gateway;
- when only an AccessRule's text changes in a way the gateway does not see, for example an argument limit (the guard reads it directly);
- when the controller starts;
- once a day at 00:05 UTC, with the same content, so each day inside the retention has a record even when nothing changes.

Fields: `ambit.kind` (`access-snapshot`), `ambit.rulesVersion` (the same value as `ambit.rulesVersion` on the gateway's records judged by these rules), `ambit.rulesHash` (SHA-256 of the body), `ambit.snapshot.accessMode` (`enforce` or `audit`). The body (`Body`) is a JSON array of every AccessRule, `{"name": ..., "spec": ...}`, sorted by name. The only personal data is the emails in `users`, which are in the AccessRules already. These records have no `jwt.email`, so the Audit, Usage and Savings pages do not count them.

The rules in force at the end of a day D are in the newest record with `Timestamp` before the end of D:

```sql
SELECT Timestamp, LogAttributes['ambit.rulesVersion'] AS rules_version, LogAttributes['ambit.snapshot.accessMode'] AS mode, Body
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'access-snapshot' AND Timestamp < '2026-10-01'
ORDER BY Timestamp DESC
LIMIT 1
```

Records start at the upgrade to 0.5.0; there are none for earlier dates. Sending is best effort: when the collector cannot be reached, or the AccessRules together are larger than 1 MiB, the record is dropped, `ambit_controller_record_dropped_total` goes up and the alert `AmbitControllerRecordsDropped` fires (with `alerts.enabled`). The rules still apply. A missing change shows as two records in a row with different `ambit.rulesHash` values.

**Audit-only mode.** With `access.mode: audit`, the records are of requests that were allowed. Each record carries the verdict of the access rules in force when it was served (`ambit.wouldRefuse` for a model request, `ambit.wouldRefuseTool` for an MCP tool call: `allow`, `refuse:model`, `refuse:router`, `refuse:tool`, `other-model` or `n/a`), the mode (`ambit.accessMode`) and the version of those rules (`ambit.rulesVersion`). The verdict is not recomputed later, so a rule written afterwards does not change an older record. A request refused for another reason (sign-in, a budget, an unpriced model) has its real status, 401, 403 or 429. See [Turn Ambit on without blocking anyone](guides/audit-only.md).

### Evidence exports

**Settings → Evidence export** (admins only; Helm `evidence.exports.enabled`, default `true`) makes one ZIP file per export. Every ZIP holds CSV files and, as its last file, `manifest.json`. The CSV files are UTF-8 with a header row, RFC 4180 quoting and UTC times (RFC 3339). A cell that a spreadsheet would run as a formula (it starts with `=`, `+`, `-`, `@`, a tab or a carriage return) gets a leading `'`, as in the Audit page's CSV.

| Export | Files | Needs |
|---|---|---|
| **Access review** for a date D (`access.zip?date=D[&at=T]`) | `grants.csv` (rule, who, what, argument limits, rules version and access mode at the end of D, from the [access snapshot](#access-snapshots) in force), `keys.csv` (keys alive at the end of D), `people-seen.csv` (people whose calls carried each group in the 90 days before) | `evidence.enabled`; dates from the upgrade to 0.5.0 on |
| **Offboarding** for a period (`offboarding.zip?from=&to=`) | `offboarding.csv` (one row per offboarding record: trigger, sessions ended, gateway block, keys deleted, plus `last_accepted_call_before`, `accepted_calls_after`, which should be 0, and `first_refused_call_after`), `grants-revoked.csv`, `calls-after.csv` (each call counted in `accepted_calls_after`), `key-events.csv` | SCIM; the three audit columns and `calls-after.csv` need `evidence.enabled` |
| **Audit log** for a period (`audit.zip?from=&to=[&email=]`) | `calls.csv` (every gateway record, refused calls and wrong keys included; the Audit page's columns plus identity, key ID, subject, route, method, server, tool, model, router, path, access mode, prompt guard action, the client address on wrong-key rows only, `call_id`, and the columns of [agents](agents.md) (experimental), appended last: `agent`, `agent_mode`, `agent_owner_at_issue` (the owner when the key was issued), `agent_owner_now` (the agent's record when the export is made), `platform_declared`, `grant_id`, `token_issuer`, `ingress`), `daily-counts.csv` (records per UTC day), `app-requests.csv` (MCP app requests and decisions), `compression.csv` (one row per compressed tool result: call ID, caller, key ID, server, tool, type, mode, part, bytes in and out, items left out, groups; never content; its `call_id` is the call's `call_id` in `calls.csv`), `refusals.csv` (refused sign-ins and console requests, see [above](#refused-sign-ins-and-console-requests): time, area, reason, person, role, route, status, agent, grant ID, client, address, and the number of repeats left out before the row) | `evidence.enabled` |

`manifest.json` holds: the export and its parameters (the exact instants used), the Ambit version, the time and the admin, the namespace and console URL, each source's available period (`auditRetention` read from the `otel_logs` table's TTL, `oldestRecordKept`, `periodStartsInsideRetention`, the key history's 400 days, the first offboarding record), the rows and SHA-256 of each file, the exact SQL of each query (with parameter names, so it can be run again), and notes. `periodStartsInsideRetention` says only that the period starts after the oldest record kept; it does not say that no record inside the period is missing.

`accepted_calls_after` counts every status except 401 and 403 from 5 seconds after the offboarding until the export: a 404, 429 or 502 still means the gateway accepted the credential, so the count can only over-report. The 5 seconds cover calls already in flight.

**An earlier snapshot of the same day.** When the rules changed during D, the page lists the day's snapshots under the date and lets you choose one time instead of "End of the day". With the API: `GET /api/evidence/access/snapshots?date=D` (admin session) answers `{"date": "D", "snapshots": [{"time", "rulesVersion", "rulesHash", "accessMode"}]}`, oldest first (an empty list when the day has none). `access.zip?date=D&at=T` takes an RFC 3339 time T inside the UTC day D (else HTTP 400) and makes the whole ZIP as of T: `grants.csv` is the newest snapshot recorded at or before T (a snapshot at exactly T counts; it can come from an earlier day), `keys.csv` the keys alive at T, `people-seen.csv` the 90 days before T. The manifest `parameters` hold `at`, and the file is named `ambit-access-D-THHMMSSZ.zip`. Without `at` nothing changes: the end of D.

Dates (`YYYY-MM-DD`) are whole UTC days, both included; RFC 3339 times are exact instants. One export runs at a time. A period is at most `evidence.exports.maxDays` (default 366) and an export at most `evidence.exports.maxRows` rows (default 5,000,000; a larger one is refused: split the period). A failure after the download started (the store stopped, the browser left) leaves a file without a manifest that does not open, never one that looks complete. Each export is recorded in the export history (kept 400 days) with the admin, the period, the rows and the ZIP's SHA-256 (or the reason it failed); the files themselves are not kept. The files hold personal data (emails, groups, JWT subjects, key IDs, and IP addresses on wrong-key rows); store and share them under your company's data rules.

Measured: an audit export of 5,000,000 records over 365 days took 3 minutes and 8 seconds and made a 94 MiB ZIP; the console's memory grew by 20 MiB (ClickHouse 26.3 with the chart's 1536 MiB limit).

## SOC 2

SOC 2 reports use the AICPA Trust Services Criteria (the 2017 criteria, with the points of focus revised in 2022). The table covers the criteria where Ambit has something to show. The short labels next to the IDs are descriptions in this page's own words, not AICPA titles. "Your part" is what Ambit cannot do for you.

| Criterion | What an auditor asks | What Ambit provides | Evidence today | Your part |
|---|---|---|---|---|
| **CC6.1** Logical access security | Is access to information assets limited by security software and architecture? | Every request to a model or MCP server passes one gateway that checks a company token or a personal API key. Nothing is allowed by default. Provider credentials stay in Kubernetes Secrets and never reach the client. Admission policies protect the key Secrets. | `llm.jwt` and `mcp.jwt` and `gateway.tls` in the Helm values; `AccessRule` objects | Network, cluster and identity provider security. Ambit protects only the AI path. |
| **CC6.2** Registering users, issuing and removing credentials | Are users registered and approved before access, and is access removed when it is no longer needed? | People sign in through your identity provider. Personal keys have an end date (30, 90 or 365 days) and stop after 30 days (default) without a console sign-in. When the identity provider deactivates a person (SCIM), Ambit ends their sessions, blocks and deletes their keys, and revokes stored app grants where the vendor allows it. | Settings → Evidence export: **Offboarding** export (calls accepted after offboarding should be 0) and **Access review** (`keys.csv`); Settings → Offboarding records; Settings → All keys history; your identity provider's own records | Run the joiner and leaver process in your identity provider. Check the vendor answers in each offboarding record. |
| **CC6.3** Role-based access, least privilege, separation of duties | Is access granted by role and limited to what is needed? | Access rules grant models, MCP servers and single tools to identity-provider groups. A rule can limit the values of tool arguments. Console roles come from groups: `ambit-admins`, `ambit-approvers`, and view-only for everyone else. A person cannot approve their own server request. Each request, approval and denial, and each refused attempt (a viewer who tries to approve, a self-approval), is an audit record with the person, the role and the time. | Settings → Evidence export: **Access review** (`grants.csv`, `people-seen.csv`) and **Audit log** (`app-requests.csv`); `AccessRule` objects; Access rules and Servers pages; Audit page, search **MCP app requests and approvals** | Define the groups and review who is in them, with your identity provider's member lists ([Do a quarterly access review](guides/access-review.md)). Review of access is your process; Ambit does not remind you to do it. |
| **CC6.6** Protection against threats from outside the system boundary | Is the system protected from outside threats? | The gateway refuses requests without valid credentials. Pods of MCP servers that ToolHive runs are reachable only by the gateway. Daily budgets cap the use of a stolen credential. | `gateway.tls` and the Audit page (refused calls) | Firewall, network policy and exposure of the gateway to the internet. Ambit is not a web application firewall. |
| **CC6.7** Restricting transmission, movement and removal of information | Is information limited to authorised people and protected in transit? | HTTPS on the gateway (`gateway.tls`). On the MCP path, personal data in tool results is masked (card numbers, Korean resident registration numbers, US Social Security numbers and emails; names, addresses and more with the optional Presidio component, see [Masking](concepts.md#masking)). With `protection.enabled`, tool pinning refuses a tool whose definition changed. | `protection.enabled` and `gateway.tls` in the Helm values | On the model path, prompts are masked only by the [prompt guard](concepts.md#prompt-guard) in mode `mask`, and answers are not masked. See [Limits](#limits). |
| **CC7.2** Monitoring for anomalies | Are system components monitored for unusual activity? | Every call is recorded. The Usage page shows spend and requests per group per day. Prometheus alerts cover restarts, memory, a budget store that is down, audit records that fail to reach ClickHouse, and records of MCP app approvals that the console could not send. | Audit and Usage pages; `alerts.enabled`; ClickHouse queries | Ambit does not detect anomalies by itself. You query the records or send them to your monitoring system. |
| **CC7.3** Evaluating security events | Are possible security events evaluated? | The Audit page finds all calls of one person in a date range, counts refused and failed calls, and exports them to CSV. | Audit page and CSV export; Settings → Evidence export: **Audit log** export | Your incident process. Ambit supplies the records for it. |
| **CC8.1** Change management | Are changes to infrastructure and software authorised, tested and approved? | In GitOps mode, the console opens a pull request in your configuration repository for every change, and Argo CD applies what you merge. With `protection.enabled`, a tool whose definition changed stays hidden until an admin approves it again. Each new MCP server and each approval of changed tool definitions is an audit record: who asked, who approved, when, and which image or tools. | Pull request history in your configuration repository; Audit page, search **MCP app requests and approvals** | Your review and branch rules. In direct mode the console changes the cluster at once, with no pull request. |

CC6.8 (malicious software) and the availability, confidentiality and privacy categories are not mapped here.

## ISO/IEC 27001:2022

The controls below are in Annex A of ISO/IEC 27001:2022. Their titles and numbers are the same in ISO/IEC 27002:2022, which explains each control.

| Control | What Ambit provides | Evidence today | Your part |
|---|---|---|---|
| **5.15** Access control | Nothing is allowed by default. An `AccessRule` grants a group access to named models, MCP servers and tools. | `AccessRule` objects; Access rules page | Your access control policy, and the decision of who gets which group. |
| **5.16** Identity management | Ambit keeps no user directory. Identities come from your identity provider (email and groups in the token). SCIM deactivation ends a person's access in seconds. In one test, the first refusal came a median of about 350 ms after the revocation (see [Personal API keys](api-keys.md#measured)). | Helm values for the token issuer; Settings → Offboarding records | The identity lifecycle itself, including groups. |
| **5.17** Authentication information | A personal API key is shown once. Ambit stores only a SHA-256 hash. Keys have an end date and an inactivity limit. `apiKeys.enabled: false` refuses all keys at once. The bootstrap admin can be removed. | `apiKeys.*` and `bootstrapAdmin.enabled` in the Helm values; Settings → All keys | Passwords and multi-factor sign-in belong to your identity provider. |
| **5.18** Access rights | Rights are given through groups and rules, and they end when a person is offboarded or a key expires. Admins see every key and can revoke any of them. | Settings → Evidence export: **Access review** export; Access rules page; Settings → All keys and its history | The periodic review of access rights, and its record ([Do a quarterly access review](guides/access-review.md)). |
| **8.2** Privileged access rights | The console admin role is the group `ambit-admins`; the approver role is `ambit-approvers`. Console sessions last at most `console.sessionHours` (default 1). Key changes are logged. Each use of the approver and admin rights on MCP apps (approve, deny, approve changed tools) is an audit record, and so is each refused attempt. | Helm values; Settings → All keys history; Audit page, search **MCP app requests and approvals** | Who is in these groups, and how you control their use. Roles are group-based only; there are no custom roles. |
| **8.12** Data leakage prevention | On the MCP path, with `protection.enabled`: masking of personal data in tool results (card numbers, Korean resident registration numbers, US Social Security numbers and emails; more with the optional Presidio component, see [Masking](concepts.md#masking)), limits on tool arguments, and tool pinning. Result compression (`Server.spec.resultCompression`) is a cost control, not a security control; it runs before masking, so the masks still apply to what the client receives. While Presidio is set, JSON is not compressed, because removing its spaces lowered the share of names Presidio finds from 93.2% to 10.0% in a test (see [Compressing tool results](concepts.md#compressing-tool-results)). | `protection.enabled` in the Helm values; `llm.promptGuard` for prompts | On the model path, prompts are checked and masked only with the [prompt guard](concepts.md#prompt-guard) (patterns you set, off by default); answers are not checked. See [Limits](#limits). |
| **8.15** Logging | Every call is recorded, denied calls included. MCP app requests, approvals, denials, refused attempts and removals are recorded too, and so are refused sign-ins and refused console requests. Records go through the OpenTelemetry Collector to ClickHouse and are kept for `evidence.retention`. An alert fires when records fail to arrive. | Audit page; `otel_logs` table; Settings → Evidence export: **Audit log** export (`daily-counts.csv` makes a gap visible); `AmbitAuditLogsDropped`, `AmbitConsoleAuditSendFailed` and `AmbitAuthAuditSendFailed` alerts | Protect and back up ClickHouse, and limit who can read or change it. Ambit does not sign the log. |
| **8.16** Monitoring activities | The Audit and Usage pages, Prometheus alerts, and daily budgets that stop unusual spending. | Audit and Usage pages; [Alerts](alerts.md) | Reviewing the records and acting on them. |

## EU AI Act

Regulation (EU) 2024/1689 sets record-keeping duties for **high-risk** AI systems. Ambit records the calls that pass through it. It does not decide whether your system is high-risk, and it does not make a system compliant by itself.

The duties for high-risk systems apply from 2 December 2027 for systems listed in Annex III and from 2 August 2028 for systems that are safety components of products under Annex I. Regulation (EU) 2026/1744 (the Digital Omnibus on AI, in force since 27 July 2026) moved them from 2 August 2026. These dates come from summaries of the regulation, not from the Official Journal text. Confirm the dates and the article texts below on EUR-Lex before you rely on them.

| Provision | What it says | What Ambit provides |
|---|---|---|
| **Article 12** Record-keeping | A high-risk AI system must technically allow the automatic recording of events (logs) over its lifetime. | Ambit records each call to a model or MCP server with time, caller, model or tool, status and token counts. Whether these events are the ones Article 12 requires for your system is for you and your provider to decide. |
| **Article 19** Automatically generated logs | The provider of a high-risk system keeps the logs that its system generates, to the extent the logs are under its control, for a period suited to the purpose of the system and at least six months, unless other Union or national law says otherwise. | If you are the provider, Ambit's `evidence.retention` sets how long the records stay in ClickHouse. The default is one year. |
| **Article 26(6)** Obligations of deployers | A deployer keeps the logs automatically generated by the high-risk system, to the extent the logs are under its control, for a period suited to the purpose of the system and at least six months, unless other Union or national law says otherwise. | If you are the deployer, keep `evidence.retention` at six months or more, and check data protection law for the maximum. |

Ambit records metadata and token counts. It does not store the text of prompts or answers. If your system needs the content, you must record it elsewhere.

## Limits

These limits come from the current release. Tell your auditor about the ones that matter to a control.

- **Prompts are checked only by patterns you set, and answers are not checked.** Masking and argument limits work on MCP tool results and tool calls, with `protection.enabled`. On the model path, the [prompt guard](concepts.md#prompt-guard) (`llm.promptGuard`, off by default) checks prompts against built-in patterns, your own regular expressions and an optional webhook in your cluster, and records, refuses or masks what matches. It is a pattern filter, not a prompt-injection detector: it finds only the text its patterns describe. It does not check answers or embeddings. A `ModelRouter` of type `LLM` sends the last user message to its classifier model (a second data flow, to that model's provider); with the prompt guard in mode `reject` or `mask`, `ambit-router` applies the same rules first, so the classifier gets no refused prompt and only masked text (see [Prompt guard](concepts.md#prompt-guard)). In audit-only mode, a person the router does not grant is never classified. Vendor guardrails (OpenAI Moderation, Amazon Bedrock Guardrails, Google Model Armor) are not supported yet.
- **The injection guard is a tripwire.** With `protection.injectionGuard` (off by default), the guard looks for text that gives orders to the model in the results of tool calls, resource reads and prompts, after masking, and records, withholds or replaces what its rules and your patterns match (see [Injection guard](concepts.md#injection-guard)). It finds only the wording its rules describe: another wording, language or hiding place passes, so a result without a finding is not proven safe. It does not check tool arguments, JSON-RPC errors, notifications, server requests or the answers of models. Its records (`ambit.kind = 'injection'`) hold the rule name, the action, the server, the tool and the call, never the matched text. They are best effort like the compression records, and they are not in the evidence export files yet (issue #384). A webhook adds up to its timeout to every tool call.
- **With `shorten`, the model can receive a part of a tool result.** `Server.spec.resultCompression.mode: shorten` leaves out repeated log lines, passing tests, YAML comments and `managedFields`, and marks each cut in the text. Ambit does not store the original, so nobody can compare the original with what the client received (this is also true for masking). `lossless` keeps all information. This is a change to a tool result on the MCP path, where masking already works. It is not a change to a prompt on the model path: the client puts the result in its own next request, and Ambit does not change that request (except for the masks of the [prompt guard](concepts.md#prompt-guard) in mode `mask`). The line that `shorten` adds to a result is fixed Ambit text, not text added to a user's prompt.
- **Masking covers tool results only.** On the MCP path, the guard masks the result of a tool call, including a tool failure reported as a result (`isError: true`). A JSON-RPC error, a log or progress notification, or a sampling or elicitation request that a server sends during the call reaches the client unmasked, because agentgateway v1.7.0 does not send these messages to the guard (agentgateway [issue 4245](https://github.com/agentgateway/agentgateway/issues/4245), proposed fix [pull request 4345](https://github.com/agentgateway/agentgateway/pull/4345), not released; Ambit issue [#333](https://github.com/craftsman-apps/ambit/issues/333)). See the table in [Masking](concepts.md#masking). The audit log does not store the text of an MCP error: the record keeps `mcp.error.code` and drops `mcp.error.message`, also in the gateway's own log lines. On the [public front door](front-door.md), an admin must acknowledge this for each server (`Server` `spec.frontDoor.acceptUnmaskedServerMessages`); a server that is not acknowledged is not served.
- **Compression records are best effort, and they hold sizes, not content.** With `evidence.enabled`, the guard writes one record for each text it compressed into `otel_logs` (`ambit.kind = 'compression'`): the server, the tool, the type, the mode, the bytes before and after, the number of cuts, the caller's email and key ID, and `ambit.call_id`, which is also on the gateway's record of the same call. So the Audit page and a query can tell which call was shortened, for whom, and by how much. It cannot tell what was left out: Ambit never stores the content of a result. When the collector is down or the guard's queue is full, a record is dropped (`ambit_guard_record_dropped_total`, alert `AmbitGuardRecordsDropped`), so a missing record does not prove that a result was complete. With `protection.compressionAudit.caller: false` the records have no email and no key ID. To delete a person's records, delete the rows where `LogAttributes['jwt.email']` is theirs; the statement is the same for gateway and compression records: `ALTER TABLE otel.otel_logs DELETE WHERE LogAttributes['jwt.email'] = 'person@example.com'`. The Usage summary table keeps its own copy of the email and the key ID: delete the person's rows there too (`ALTER TABLE otel.ambit_calls_daily_v2 DELETE WHERE email = 'person@example.com'`; see [Offboarding](offboarding.md#stored-usage-data-of-the-person)).
- **Embeddings are counted but not charged.** The request count includes them; the dollar cost does not (see [Budgets](budgets.md)). Dollar amounts are estimates from list prices.
- **A stop of an agent is confirmed, not instant.** [Stopping an agent](agents.md#stopping-an-agent) deletes its keys at once and reports "stopped" only when every Gateway accepted the stop policy; the evidence file `agent-stop-<agent>.zip` counts the calls accepted after the request and never promises zero. If the agentgateway controller is down, keys the proxies already know keep working until it is back. The stop list holds at most 1,000 entries.
- **Budgets cover model requests only**, not MCP calls, and a limit can be exceeded by requests that are already running. [Agents](agents.md) have no budget or call limit of their own in 0.6.0.
- **The platform of an agent is what the agent declared.** `platform_declared` in the audit comes from the agent's record, not from the platform, and nothing proves it. No policy or billing uses it.
- **The audit log is not tamper-evident.** Ambit does not sign records, and an export to a SIEM is not documented. Anyone with write access to ClickHouse can change the records. The SHA-256 values of an evidence export detect a change or damage of the file after the export; they do not prove that the records were never changed, because the export history and ClickHouse are in the same cluster as the admins who could change them. For an anchor outside the cluster, send the ZIP's SHA-256 to the auditor when you hand over the file.
- **Evidence exports have limits.** Access reviews exist from the upgrade to 0.5.0 on (no snapshots before). Ambit keeps no group directory, so the access review needs your identity provider's member lists. Records are best effort: an export can miss records the collector dropped (`daily-counts.csv` makes a gap visible, not impossible). Downloaded files are outside Ambit's retention.
- **Group changes reach the console at the next sign-in**, so a removal from a group can take up to `console.sessionHours` to apply. Personal API keys keep the groups of the owner's last console sign-in for up to `apiKeys.inactivityDays` (default 30). To remove access at once, revoke the keys or offboard the person. Offboarding through SCIM acts at once.
- **Offboarding cannot revoke every app grant.** Microsoft 365 and Atlassian offer no way to revoke a user's grant to a third-party app. Revocation formats for GitHub, Slack and Notion are not yet tested against the real providers. See [Offboarding](offboarding.md).
- **One console replica**, and the chart's Valkey keeps no data after a restart (budget counters return to zero).
- **Not yet tested with real accounts:** Azure OpenAI, Amazon Bedrock and Vertex AI. There is no 24-hour soak test yet.
- **Alpha.** The API is `ambitproject.dev/v1alpha1` and can change between releases.

## Supply chain

For every release, the workflow `.github/workflows/release.yml` builds the console image `ghcr.io/craftsman-apps/ambit-console` for `linux/amd64` and `linux/arm64`, and publishes with it:

- an **SBOM** (software bill of materials, in SPDX format), and
- **build provenance** (a SLSA record of how and where the image was built, at `mode=max`),

both stored with the image in the registry. You can read them:

```sh
docker buildx imagetools inspect ghcr.io/craftsman-apps/ambit-console:0.1.0 --format '{{ json .SBOM }}'
docker buildx imagetools inspect ghcr.io/craftsman-apps/ambit-console:0.1.0 --format '{{ json .Provenance }}'
```

From 0.4.0 the image is also **signed** with [cosign](https://docs.sigstore.dev/cosign/) keyless signing: the
signature is bound to the release workflow's GitHub identity and recorded in Sigstore's public transparency log. To
verify a tag (cosign 2.0 or newer):

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.4.0 \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The command fails for an image that was not signed by that workflow on a `v*` tag. Releases before 0.4.0 are not signed.

Image labels give the source repository, licence (Apache-2.0), version and commit. The workflow's actions are pinned to commit hashes, and Dependabot proposes updates for Go modules, npm, base images and actions.

**Not yet shipped:** the Helm charts are published to the registry without an SBOM or signature. Third-party images that the chart installs (agentgateway, ToolHive, Dex, ClickHouse and others) come from their own projects, with their own release practices.

## Sources

The full texts of the SOC 2 criteria and the ISO controls are not free to read. This page names each control by its published number and describes it in its own words, so confirm the exact wording in the documents below before you quote it to an auditor.

- AICPA, *2017 Trust Services Criteria for Security, Availability, Processing Integrity, Confidentiality, and Privacy (With Revised Points of Focus — 2022)*, TSP Section 100: criteria CC6.1, CC6.2, CC6.3, CC6.6, CC6.7, CC7.2, CC7.3 and CC8.1. <https://www.aicpa-cima.com/resources/download/2017-trust-services-criteria-with-revised-points-of-focus-2022>
- ISO/IEC 27001:2022, Annex A, and ISO/IEC 27002:2022 (controls 5.15, 5.16, 5.17, 5.18, 8.2, 8.12, 8.15, 8.16). <https://www.iso.org/standard/75652.html>
- Regulation (EU) 2024/1689 (Artificial Intelligence Act), Articles 12, 19 and 26(6). <https://eur-lex.europa.eu/eli/reg/2024/1689/oj>
- Regulation (EU) 2026/1744 (Digital Omnibus on AI), which amends Article 113 and sets the application dates above. EUR-Lex: <https://eur-lex.europa.eu/eli/reg/2026/1744/oj>. Summary with the amended text: <https://artificialintelligenceact.eu/ai-act-explorer/digital-omnibus/>
- Ambit: [Concepts](concepts.md), [Install on your cluster](install.md), [Personal API keys](api-keys.md), [Offboarding](offboarding.md), [Budgets](budgets.md), [Alerts](alerts.md), and `.github/workflows/release.yml`.
