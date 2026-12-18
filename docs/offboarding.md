---
title: "Offboarding: how Ambit revokes app grants per SaaS provider"
sidebar_label: "Offboarding: which SaaS providers truly revoke"
description: When your identity provider deactivates someone over SCIM, Ambit asks each provider to revoke their stored app grants and records the answer.
---

# Offboarding: which SaaS providers truly revoke

When the identity provider deactivates someone (SCIM), Ambit revokes each of their stored app grants at the
provider and keeps a record of the provider's answer. By default it sends a standard RFC 7009 revocation
request: `POST <revocationURL>` with the form fields `token` and `token_type_hint`, and the app's client ID and
secret as HTTP Basic authentication. Where an app has no revocation URL, Ambit only deletes its own copy of the
grant; a token the provider already issued keeps working until it expires.

Some providers use their own format. Ambit picks it from the revocation URL you enter for the app:

| Revocation URL to enter | Format Ambit sends |
|---|---|
| `https://api.github.com/applications/{client_id}/grant` (GitHub Enterprise Server: `https://<host>/api/v3/applications/{client_id}/grant`) | GitHub: `DELETE`, app credentials, `{"access_token": ...}`; removes the whole grant |
| `https://slack.com/api/auth.revoke` | Slack: the user's token revokes itself; Ambit reads `"ok"` in the answer |
| `https://api.notion.com/v1/oauth/revoke` | Notion: app credentials, `{"token": ...}`, header `Notion-Version: 2026-03-11` |
| `https://api.hubapi.com/oauth/v1/refresh-tokens` | HubSpot: `DELETE .../refresh-tokens/<refresh token>` |
| anything else | standard RFC 7009 |

For GitHub, Slack and Notion, which take the access token, Ambit first renews an expired token. These formats
come from each provider's documentation (checked 2026-10-01) and are **not tested against the real providers**,
which needs an account with each. Each provider's endpoint:

| Provider | Revocation endpoint | Works with a standard (RFC 7009) request? | Tokens already issued | What is removed |
|---|---|---|---|---|
| Google (Workspace) | `POST https://oauth2.googleapis.com/revoke` | Yes (likely: client authentication is not required, so Ambit's is extra) | Revoked at once, including the paired token | The whole grant |
| Salesforce | `POST https://<MyDomain>.my.salesforce.com/services/oauth2/revoke` | Yes (likely: same reason) | Revoking a refresh token revokes its access tokens | The token(s) |
| Linear | `POST https://api.linear.app/oauth/revoke` | Probably (client authentication not documented) | Access tokens expire after 24 hours | As requested |
| Zoom | `POST https://zoom.us/oauth/revoke` | Probably (`token_type_hint` support not documented) | Access tokens expire after 1 hour | Not documented |
| GitHub (OAuth App, GitHub App user tokens) | `DELETE https://api.github.com/applications/{client_id}/grant` | **No**: needs DELETE with a JSON body `{"access_token": ...}` | Removed with the grant | The whole grant (or one token with `/token`) |
| Slack | `GET` or `POST https://slack.com/api/auth.revoke` | **No**: the token itself as bearer | Revoked at once | The token only |
| Notion | `POST https://api.notion.com/v1/oauth/revoke` | **No**: JSON body and a `Notion-Version` header | Revoked at once | The token only |
| HubSpot | `DELETE https://api.hubapi.com/oauth/v1/refresh-tokens/{token}` | **No**: DELETE with the token in the path | Access tokens stay valid up to 30 minutes | The refresh token only |
| Microsoft 365 / Entra ID (Graph) | none | **No endpoint.** Only admin actions: `revokeSignInSessions` (all of the user's apps) or deleting the app's consent grant | Stay valid until they expire (about 1 hour) | — |
| Atlassian (Jira, Confluence Cloud) | none | **No endpoint.** Only the user can remove the app, in their account settings | Stay valid until they expire | — |

Apps added from a preset show the same answer on the "Set up" screen, and the table of presets in
[presets.md](presets.md) has a "Revokes at vendor" column with one value per preset.

## What this means today

- Ambit revokes at the provider for **Google and Salesforce**, very likely for **Linear and Zoom** (standard
  format), and for **GitHub, Slack and Notion** (their own formats).
- For **HubSpot**, Ambit revokes the refresh token; the access token already issued works for up to 30
  minutes more. HubSpot offers no way to end it sooner.
- For **Microsoft and Atlassian**, no API can revoke a user's grant to a third-party app; deleting Ambit's
  copy is all that is possible, and existing access tokens expire on their own (about an hour).

Sources: [Google](https://developers.google.com/identity/protocols/oauth2/web-server#tokenrevoke),
[Salesforce](https://help.salesforce.com/s/articleView?id=xcloud.remoteaccess_revoke_token.htm),
[Linear](https://linear.app/developers/oauth-2-0-authentication),
[Zoom](https://developers.zoom.us/docs/integrations/oauth/),
[GitHub](https://docs.github.com/en/rest/apps/oauth-applications),
[Slack](https://docs.slack.dev/reference/methods/auth.revoke),
[Notion](https://developers.notion.com/reference/revoke-token),
[HubSpot](https://developers.hubspot.com/docs/api-reference/auth-oauth-v1/guide),
[Microsoft revokeSignInSessions](https://learn.microsoft.com/en-us/graph/api/user-revokesigninsessions),
[Microsoft oauth2PermissionGrant delete](https://learn.microsoft.com/en-us/graph/api/oauth2permissiongrant-delete),
[Atlassian](https://developer.atlassian.com/cloud/jira/platform/oauth-2-3lo-apps/).

## Signing in to the console after offboarding

Adding a person to the offboarding list, or SCIM deactivation or deletion, ends their open console sessions and CLI
device sign-ins within a few seconds. A session or CLI grant issued before that does not work again after the person is
reactivated; the person signs in again. The console also refuses a **new** sign-in of a person on the
offboarding list: the person sees "Sign-in refused: this account cannot sign in.", gets no session, and the refusal is
recorded with the person's email (area `console-sign-in`, reason `offboarded`, see
[Compliance](compliance.md#refused-sign-ins-and-console-requests)). If the offboarding list cannot be read, nobody signs
in to the console (reason `deny-unreadable`); the bootstrap admin of a new install is the only exception, because it is
not a person of your identity provider and cannot be on the list; to shut it out, set `bootstrapAdmin.enabled: false`
(the advice for production). A person is on the list until your identity provider reactivates them.

A change of a person's groups at your identity provider still applies at their next console sign-in, at most
`console.sessionHours` later: Ambit does not receive group changes over SCIM, because its SCIM endpoint provisions users
only. To remove a person's access at once, offboard them as above.

If the list cannot be read and the bootstrap admin is off, nobody can sign in until it is fixed. Look at the list with
`kubectl -n ambit-system get configmap ambit-offboarded -o yaml`: `data.emails` must be a JSON list of email addresses, for
example `["person@example.com"]`. Fix it with `kubectl -n ambit-system edit configmap ambit-offboarded`. The console owns the `held` key of the same ConfigMap (the held addresses); do not edit it by hand: the repair removes entries that are not held. A hand block belongs in `emails`.

## An address that arrives with another account

Ambit binds each email address to one account at your identity provider ([One address, one account](oauth.md#one-address-one-account)). When a person leaves, your identity
provider may later give the same address to a new person, or may change the account ID of the same person. A sign-in with the address and **another account of the same identity
provider** is refused, and the address is **held** until an admin decides. Nobody signs in with a held address, not even the account that was known before: the person sees
"Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you."

What a hold does: the Gateways refuse the address's keys and tokens (reason `address-held`), the token hook refuses its refresh, the console ends its sessions and makes no key or agent
for it, the sign-in host offers it no server, and a capture window started by that admin stops. Its keys, agents and app connections are **not** deleted: the decision says what happens to them.

**List the held addresses** (admins only):

```
GET /api/people/held
```

It answers, for each address, the identity provider (`source`), the account that was refused (`subject`) and the known account (`knownSubject`, or `"an earlier account"` when only its hash is kept), when and by which sign-in (`via`: `console-sign-in` or
`oauth-sign-in`), the time of the hold (`at`, RFC 3339), what the address owns (`keys`, `agents`, `connections`), the AccessRules that name it in `users` (`rules`) and the capture windows that name it (`windows`).
`formerPerson` is `true` when the refused account is one of the address's earlier accounts (`previous[].accounts`). These are the only places where an account ID is shown.

**The console.** On **Settings → Offboarding**, the **Held addresses** section lists each held address and opens the decision dialog. The dialog shows the known and refused account IDs (or "an earlier account"), the first and last sign-in of the known account, the time and way of the refused sign-in, the counts of keys, agents and app connections, links to the AccessRules and capture windows that name the address, and the actions. The Overview's **Needs you** list has the line "An email address is on hold for an admin's decision" with a link to the page. Every error is shown with its reason; a sign-in of more than 5 minutes ago sends the admin through the sign-in again and back to the dialog, and the bootstrap admin types its password again in the dialog.

**Decide** (admins only, and the admin must have signed in within the last 5 minutes, as for [content capture](guides/content-capture.md#the-sign-in-of-the-last-5-minutes): a session that is older gets `403` with `code` `fresh-sign-in` and the address `stepUp` to sign in again):

```
POST /api/people/alice@example.com/resolve
{"decision": "same-person", "at": "<the held view's at>"}
```

`at` is optional and, when given, must be the time of the hold the admin saw: a hold that ended and came back is refused with `409` ("this address was held again since it was shown to you"). The dialog sends it.

| Decision | Use it when | What Ambit does |
|---|---|---|
| `same-person` | The identity provider changed the account ID of the same person | The new account replaces the known account of that identity provider. The person ID, keys, agents and app connections stay. The hold ends. **Refused** (`409`) for a hold whose refused account is an earlier account of the address (`formerPerson: true`) |
| `new-person` | The address now belongs to another person | Ambit first **offboards the former person** (app connections revoked, console sessions ended, keys deleted, the keys the person issued for service accounts limited by the exposure rule, agents stopped or orphaned, capture windows that name the address ended; an offboarding record with the trigger "address given to a new person", without the gateway block, because the hold already refuses the address), then writes a **new person ID**, records the former one in `previous`, and ends the hold. Send `"rulesChecked": true`: AccessRules that name the address in `users` now apply to the new person, so check them first (the held list shows them) |
| `not-this-account` | The refused account must not get the address (for example an earlier account of the address, or a second account the provider let someone make) | Ends the hold, keeps the person and its identities unchanged, and records the refused account's keyed hash (source and hash only, never the raw ID) in the address's `refused` list. A later sign-in with that account is refused with the same sentence, without holding the address again and without ending the current person's sessions again. The History event `person-resolved` has `decision=not-this-account` |
| `same-person-all-of-source` | The identity provider changed the account IDs of everyone (a new app registration, while the source stays the same) | The decision `same-person` for every held address of that source. Send `"confirm"` with the source exactly as the held list shows it. Holds whose refused account is an earlier account are skipped and listed in the answer's `skipped` array |

A non-admin gets `403`, an address that is not held `404`, a running decision or a changed hold `409`. If a step of `new-person` fails, the answer is `202` with the step that failed; the address stays held and the hourly
repair of the console runs the decision again (a decision that was begun more than 10 minutes ago; each step checks that this run still holds the address). Every step can be repeated. The History records `person-resolved` with the admin who decided. A decision on a held address needs the bootstrap admin's password step if the admin is the local bootstrap admin; other admins need a sign-in of the last 5 minutes.

A person who left and came back with the same account is not held: reactivating the user (SCIM PATCH `active=true` of the same user) lifts the offboarding, and the account is the one that is bound.

When the identity provider **creates a new SCIM user** (`POST /scim/v2/Users`) with an address that was offboarded, Ambit unblocks the address and, when the address had a person record, marks it `released`. `KeyService.BindPerson` then binds a **new** person ID at the next sign-in (`generation` + 1, the former person in `previous`) and adopts nothing of the former person. A rehired person with the same provider account gets a new person ID too, because the former person's keys, agents and app connections were removed at the offboarding. A SCIM PUT that changes the email address keeps today's behaviour: the keys of the old email are deleted, and the person ID is not moved to the new address in 0.9.0. Offboarding records get the field `person` (the random person ID at the offboarding; no provider account ID), and the Offboarding page shows it.

## Agents of the person (experimental)

When a person is offboarded, Ambit also handles their [agents](agents.md): after the block list and the deletion of their keys, it
**stops every person-mode agent they own** with the [stop state machine](agents.md#stopping-an-agent) (stop list, keys deleted, every Gateway
confirms), and marks the **itself-mode agents they own as orphaned**: such an agent keeps working for `agents.orphanDays` (7 days) so
that an admin can move it to a new owner (`PUT /api/agents/{name}/owner`); then it is stopped. The offboarding record shows
`agentsStopped` and `agentsOrphaned`. Like the key deletion, the step is repeated while the identity provider retries.

## Stored usage data of the person

Offboarding stops a person's access. It does not delete what Ambit already stored about their calls. With `evidence.enabled`, the person's emails and token subjects are in three places in ClickHouse, and all age out with `evidence.retention` (default one year, unless it is `0s` or less). With `capture.enabled` there are two more (below):

- the raw records, `otel.otel_logs` (email, subject and key ID in `LogAttributes`);
- the [Usage](usage.md) summary table, `otel.ambit_calls_daily_v3` (columns `email`, `subject` and `key_id`). The three summary tables behind [Savings](savings.md) hold no email;
- the [Sessions](audit.md#sessions-experimental) table, `otel.ambit_steps_v1`, with one row for each call (columns `email`, `subject` (the token subject), `issuer` (the token issuer), `key_id`, and `actor`, which is the agent, else the key ID, else the email, else the token subject). Its state table `ambit_steps_state_v1` holds no email or raw subject: it holds the creation copy's progress and salted hashes (tombstones) of the subjects of erased people.
- with [content capture](concepts.md#sessions-and-capture) only: the capture table `ambit_capture_v1` holds the sealed content of the person's calls (the person is a salted hash, not the email), and the capture audit table `ambit_capture_audit_v1` holds the emails of the admins who acted and, for each view or download of captured content, the email of the person whose content it was (the Audit log export lists them in `capture-views.csv` and `capture-downloads.csv`). The capture table expires by its own retention (`capture.retention`); [Erasing a person from capture](#erasing-a-person-from-capture) deletes the person's rows earlier. The capture audit table is the evidence of who read what and when, so Ambit keeps it as long as `evidence.retention`, and an erasure does not delete from it (the record of an erasure holds only the hash).

The console applies `evidence.retention` to these tables at each start, also to rows that are stored already: when you shorten it, the rows older than the new value are removed in the background soon after the console starts (see [Install](install.md#your-own-clickhouse-and-valkey) for the ClickHouse rights it needs). The Savings summary tables hold no email and follow `evidence.summaryRetention`. With `evidence.retention` of `0s` or less nothing ages out of these three tables: delete the rows yourself. With `capture.enabled`, the capture audit table `ambit_capture_audit_v1` (who looked at captured content, with the email of the actor) follows `evidence.retention` in the same way: when you change it, the console sets the new retention on that table too, and removes the older rows. Its `0s` or less behaves as for the three tables.

Ambit does not delete these rows when a person leaves, because the Audit and Usage pages exist to show what that person did. If your data rules require deletion earlier, run these statements (an admin of the ClickHouse; replace the email and the subject):

```sql
ALTER TABLE otel.otel_logs DELETE WHERE lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('person@example.com') OR (LogAttributes['jwt.email'] = '' AND LogAttributes['jwt.sub'] = 'subject-of-the-person' AND (LogAttributes['ambit.token_issuer'] = '' OR LogAttributes['ambit.token_issuer'] = 'https://issuer.example'));
ALTER TABLE otel.ambit_calls_daily_v3 DELETE WHERE lowerUTF8(email) = lowerUTF8('person@example.com') OR (email = '' AND subject IN ('subject-of-the-person'));
ALTER TABLE otel.ambit_steps_v1 DELETE WHERE lowerUTF8(email) = lowerUTF8('person@example.com') OR (email = '' AND subject = 'subject-of-the-person' AND (issuer = '' OR issuer = 'https://issuer.example')) OR (email = '' AND actor_kind = 'person' AND actor = 'subject-of-the-person' AND (issuer = '' OR issuer = 'https://issuer.example'));
```

Add one `OR` branch for every token subject and issuer pair that belongs to the person (single-quoted, no quotes inside a subject or issuer); the email comparison is lower-cased on both sides with `lowerUTF8`, as the console's own statements are. The subject branch deletes only calls that have no email, so a different person who has an explicit email and the same subject string keeps their rows. Match the issuer together with the subject when the row has one; a row with an empty issuer means "cannot tell" and matches by subject alone (the `issuer = '' OR issuer = '...'` form above); when the erased call itself had no issuer, the subject matches no-email rows under any issuer. The Usage summary table keeps no issuer, so its subject branch matches by subject alone. A refusal that the gateway logged with the token's subject and no email has no email in any of the three places; delete it by `LogAttributes['jwt.sub']`, `subject` and `actor`. The deletion removes these calls from the totals of the Usage and Audit pages and from the Sessions list.

The answer of `POST /api/capture/erase` (below) deletes the Sessions rows itself with deterministic `ALTER TABLE ... DELETE` statements, in bounded batches of at most 100 values per statement, with server-side parameter arrays and no temporary or Join tables; they work the same on a `Replicated` external ClickHouse. It finds the person's (issuer, subject) pairs in `ambit_steps_v1` (when it exists) and in all retained `otel_logs` history, even when the Sessions table does not exist yet, and stores their salted hashes (tombstones) and a fingerprint of the capture salt (the first 8 bytes of its SHA-256) in `ambit_steps_state_v1` before deleting the rows (a missing state table is an error, so a failed write does not lose the link between the email and the subject). If the capture salt changes (for example the ConfigMap was lost), the fill and the creation copy log an error, count it in `ambit_steps_subject_salt_changed_total` and stop with an error that says the salt changed instead of quietly missing the tombstones. To recover after a salt change, put the old salt back from a backup, or remove the tombstones and the salt fingerprint from `ambit_steps_state_v1` and accept that earlier erasures are no longer swept. It deletes the rows whose `email` is the person's, whose `actor` is the person's email, the rows with no email whose `(issuer, subject)` pair belongs to the person, the rows with no email whose `actor` is the person's subject and `actor_kind` is `person`, and a legacy row (`email = ''`, `subject = ''`, `actor_kind = 'agent'`) by the identifier of its raw call (its time and identifying attributes), only when every raw call with that key in the whole `otel_logs` (of any person, with or without a subject) belongs to the person and the row's issuer matches (or is empty). The legacy keys come only from the person's raw calls with no email (subject, pair or pair-subject keys), never from email calls. The subject, pair and actor matches apply only to rows with no email. A row with a known issuer matches the same `(issuer, subject)` pair; an empty issuer on the row (records before 0.6.0) means "cannot tell", so the subject alone matches the rows with no email; an empty issuer on the erased pair matches rows with no email under any issuer. A refusal logged with only a token subject is deleted by its `actor` too. A call with no email, only a token subject (an agent's call when the agent signs in with its own token without an email; a key call has no token subject), is thus deleted with the person, and the count in `sessionRows` is the number of rows deleted. The subjects found are stored as salted hashes (tombstones) in `ambit_steps_state_v1` (pairs, every subject, and subjects without an issuer); every subject fill pass and the creation copy after each copied day delete the rows with no email that match a tombstone (and the email rows that match an erased mark): they read the candidate subjects/issuers or the day's distinct email values, hash them in Go with the salt, and delete the matches by value with parameter arrays, so no SQL carries the salt and a later fill or copy cannot leave an erased subject behind. The other two tables (`otel_logs` and `ambit_calls_daily_v3`) are deleted only by the statements above; run them as an admin too. The console's deterministic DELETE commands keep the email, subjects and issuers in `system.mutations` until 100 later finished mutations of `ambit_steps_v1` (`finished_mutations_to_keep`, default 100; on `ambit_steps_v1` that can mean months), and in Keeper for a `Replicated` table; they are also in `system.query_log` and likely in the server log (`system.text_log`) until their own retention. The console's SELECT lookups run with `log_queries = 0`, so they stay out of `system.query_log`.

### Erasing a person from capture

Content kept by a [capture window](concepts.md#sessions-and-capture) is also stored data of the person. It expires by itself (`capture.retention`), and an admin can erase one person earlier with **Settings → Content capture → Erase a person** or with `POST /api/capture/erase` (send JSON `{"email": "person@example.com", "person": "p-...", "reason": "Case 4411"}`; `person` is optional, see below; admins only, and only after a sign-in of the last 5 minutes, as for starting a window).

**When the address belonged to more than one person.** If the owner record of the address has a former person (`previous` is not empty), the API needs `person` (the current person ID, or one from `previous`). Without it the API answers `400` with "This address belonged to more than one person. Choose the current or the former person." The console dialog fetches the persons of the address from the Audit API and asks "the current person (since <date>)" or "the former person (until <date>)". With one person on the address nothing changes for the admin and `person` may be empty. The person's period runs from the `until` of the person before it (no lower bound for the first person of the address) to its own `until` (now for the current person). With more than one person, the Sessions rows, the `otel_logs` statement and the usage summary statement are limited to that person's period and records: Sessions rows with `ts` in the period and (`email` or `actor` = the address, or `subject IN S`), where S is the raw token subjects still kept in the record for that person (the current person only; no account ID of a former person is kept); `otel_logs` rows with `LogAttributes['ambit.person']` = the person ID, `jwt.email` = the address or `jwt.sub IN S`, in the period; `ambit_calls_daily_v3` rows of the address in the UTC days of the period (the day of a change is erased for both persons, as the statement's comment says). With one person the Sessions rows are as before plus `subject IN S`, and the statements also carry `LogAttributes['ambit.person']` and `jwt.sub IN S`. The captured content stays keyed by the salted hash of the email address: erasing either person erases the captured content of **both** persons of the address and marks the address as never captured again. That over-deletes (privacy-safe) and is a documented limit of 0.9.0.

**What stays after an erase (owner decision D6 B).** When the erased person is the address's current person, Ambit clears `subject` in every entry of `identities` in the owner record and keeps `subjectHash`. Reuse detection still works, and the held-address list and dialog then show "an earlier account" for the known account. Nothing else in the record holds a raw account ID of that person. The proof record `erased` carries this sentence in its `detail`: "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash." The dialog shows the same sentence before the admin confirms.

The console then, in this order:

1. writes the record `erase-started` to the capture audit table. If it cannot, nothing else happens;
2. marks the person as erased for `ambit-capture`, which stores nothing of them again (a call that was in flight, or a restart, cannot bring them back: the receiver checks the mark again just before each write, as long as it can read the mark; it reads it every 5 seconds);
3. waits 45 seconds for the receiver to read the mark, then deletes the person's rows in `ambit_capture_v1` in every window; finds the person's (issuer, subject) pairs in the Sessions table (when it exists) and in all retained `otel_logs` (or uses only the selected person's period and S when the address had more than one person), stores the salted tombstones in `ambit_steps_state_v1`, and deletes the rows in `ambit_steps_v1` with deterministic DELETEs in bounded batches; if capture had no install salt yet, it makes one first so the erased mark is written; then clears `subject` in the current person's identities when the current person was erased;
4. writes the proof record `erased` (rows before and after, the hash of the person, the reason, and the one-way hash sentence for an address with a person record; **not** the email) and a copy of it and of `erase-started` to `otel_logs`.

If an erasure of the same person is running in the same console, the route answers `409` and writes nothing; ask again when it has finished. If capture was never turned on, the route answers `409` with that reason and writes nothing: there is no capture audit table to write the record to. If capture is turned on and the console has not made the audit table yet, or the table is one of an older release that does not have its column `erase_id` yet (a few seconds after `capture.enabled` is first set, or after the console starts; also with capture off), the route answers `503` with `Retry-After: 5` and `{"code": "capture-starting", "error": "Capture is starting. Try again in a few seconds."}`, and writes nothing: ask again after a few seconds. If a step fails, the answer is `500` with the text of the error. The console may also stop in the middle (a restart). Each erasure has an ID. Before its first record the console writes a note about the erasure into the ConfigMap `ambit-capture-pubkeys` (the key `erasing.<hash>`, with the ID as its value) and removes the note after its last record, so a stop at any point leaves the note. The note is in the ConfigMap, which does not expire, so the recovery works also when the audit rows have expired meanwhile (a short `evidence.retention` and a console that was stopped for longer): it needs no `erase-started` record. The ID is also in the column of both records, and a record `erased` ends only the `erase-started` with the same ID: if an admin erases the same person again while the recovery runs, the second erasure stays not finished until it ends itself, or until the next start finishes it. The capture page shows the erasure as not finished, and at its next start the console finishes the capture part for each note it finds, by the hash of the person (marks the person, deletes their rows, writes `erased` in the name of `ambit-console` with a note in the column `detail` that only the capture rows were done). A row in the capture audit table without a note is not an erasure of the console and is not finished. It does not know the email address, so the Sessions rows and the statements below need a new erasure with the same email address (the column `detail` of `capture-erasures.csv` in the Audit log export says which erasures were finished this way); a record that was finished already is never repeated. **Two console pods.** During a rollout two console pods can run for a short time and both recover the same erasure. Every step is safe to repeat (the mark, the deletion, the record), so the end state is right: the person is erased and the note is gone. The only trace is that the same erasure (the same ID) can have two `erased` records; both say that no rows were left. `rows_before` of the proof is the number of rows that were still in the table when they were deleted, and `rows-deleted` of a window counts the same way: rows that ClickHouse had removed already (their retention was over) are not in it.

The answer lists what was deleted and the two statements for `otel_logs` and `ambit_calls_daily_v3` shown above (with the name of your ClickHouse database, not always `otel`), issuer-aware (`LogAttributes['ambit.token_issuer']` in `otel_logs`; the Usage summary table has no issuer column), lower-casing the email with `lowerUTF8`, with the person ID (`LogAttributes['ambit.person']` in `otel_logs`), the raw subjects still in the record (`jwt.sub IN S`) and the person's period when the address had more than one person: the console does not run them, because it has no right to delete from those tables. Run them as an admin of the ClickHouse. Do not write the person's email in the reason (the console refuses it); the console's DELETE commands keep the email, subjects and issuers in `system.mutations` until 100 later finished mutations of `ambit_steps_v1` (`finished_mutations_to_keep`, default 100; on `ambit_steps_v1` that can mean months; and in Keeper for a `Replicated` table); they are also in `system.query_log` and likely in the server log until their own retention. The console's SELECT lookups run with `log_queries = 0`. The Sessions table is filled from `otel_logs` as calls arrive: a call of the person made after the erasure is recorded again, so offboarding (which blocks their calls) comes first. If the call fails in the middle, ask again: every step is safe to repeat.

**Rows that arrive late.** The receiver stops writing the rows of an erased person when it reads the mark (it checks the mark again before each write), and it waits at most 20 seconds for ClickHouse to answer a write. ClickHouse can still commit a write that it had received and that the receiver gave up on, after the deletion ran. So that the erasure does not depend on that timing, the console looks again at every person with an erased mark every 10 minutes (and at its start): when it finds rows of such a person in the capture table, it deletes them and writes the record `erased-late` (the hash, the number of rows found and left, in the name of `ambit-console`; it is in `capture-erasures.csv` too). The check starts from the marks in the ConfigMap, so it also works after a restart of the console. It also looks at a person whose erasure did not finish, and it leaves alone a person whose rows an unfinished `DELETE` of ClickHouse is already removing. An erasure that is asked again while such a `DELETE` of the person runs waits for it and does not send a second one. In the same way the expiry of a window does not send a second `DELETE` of its rows while an earlier one is not finished (a `DELETE` of a very large window can take longer than the console waits for it); it looks again at its next pass.

Each capture window has one key pair (not one for each person), so erasing a person deletes their rows and does not destroy a key; the window's key is destroyed when the whole window expires. **Backups.** A backup of your ClickHouse that was made before the erasure still holds the person's sealed rows until the backup expires. The sealed rows can be opened only with the window's private key, which is in a Kubernetes Secret and is destroyed when the window expires. That protects an old ClickHouse backup only if no backup of the Secret from the same period exists: an etcd snapshot, or a Velero backup (which includes Secrets by default), together with the ClickHouse backup opens every row of the window (any copy of the key opens every row of that window in the backup). Treat both kinds of backup as holding the content until they expire. Rows that were deleted can also remain in ClickHouse parts that are inactive for a few minutes after the deletion (`old_parts_lifetime`, 8 minutes by default) or that are in the `detached` directory; the counts in the proof do not include them. The Sessions table is copied once from `otel_logs` when it is created; after each copied day the copy deletes the rows of erased people (email rows by the erased marks and no-email rows by the salted subject tombstones), so an erasure that runs while the copy runs stays complete. New rows get `subject` and `issuer` from the view. At each start of a 0.9.0 console, a deterministic person-row fill sets `subject = actor` in place where `subject = ''`, `email = ''` and `actor_kind = 'person'`, over the whole table (the table TTL bounds it), and leaves `issuer` empty there (an empty issuer means "cannot tell"); there is no lookup of older agent rows in `otel_logs`, no watermark and no temporary table, so it works the same on a Replicated table. The fill updates rows already in the table in place and never inserts a row, so it cannot bring erased rows back; it also deletes the rows of tombstoned subjects at the end of each pass. If you drop and make the Sessions table again, its creation copy deletes erased rows after each copied day too; run the `otel_logs` statement above for the raw records as well.

**What stays open.** Agent calls with a token subject and no email count as a person from the upgrade on, but older agent rows already in `ambit_steps_v1` keep an empty `subject` and are not counted (see [Upgrading](upgrading.md#to-the-release-where-sessions-keeps-the-token-subject-and-issuer-090)). A legacy row with no email and an empty `subject` is erased by its raw call's identifier only when every raw call with that key belongs to the person and the row's issuer matches (or is empty): a key shared with another person or a row with another issuer stays. A subject that the identity provider reuses for a new person can delete that person's rows that have no email (an empty issuer on a row or on the erased call means "cannot tell"). Erasure works the same on a `Replicated` external ClickHouse: it uses deterministic DELETEs in bounded batches and no temporary or Join tables.

## Prove it to an auditor: the offboarding export

**Settings → Evidence export → Offboarding** exports the offboarding records of a period as one ZIP file (admins only; see [Evidence exports](compliance.md#evidence-exports)). `offboarding.csv` has one row per record, with three columns from the audit store and the `person` column (the random person ID of the address at the offboarding; empty for a record of an address without a person and for records written before 0.9.0) at the end: `email`, `at`, `trigger`, `sessions_ended`, `gateway_blocked`, `keys_deleted`, `keys_exposed`, `keys_error`, `complete`, `last_accepted_call_before`, `accepted_calls_after`, `first_refused_call_after`, `person`. `calls-after.csv` has the columns of `calls.csv` after its first two, so its last column is `person` too. The three audit columns are:

- `last_accepted_call_before`: the person's last accepted call before the offboarding.
- `accepted_calls_after`: the person's calls from 5 seconds after the offboarding until the export that the gateway **accepted**, meaning any status except 401 and 403. **It should be 0.** The offboarding block is a gateway rule that answers 403, so any other status (a 404 for an unknown model, a 429 for a budget, a 502 when the provider is down) means the gateway accepted the person's credential and is an exception to look at. The 5 seconds cover calls already in flight; revocation takes about 350 ms (median). Counting this wide can only over-report, never hide a call.
- `first_refused_call_after`: the first 401 or 403 after the offboarding. It shows the block worked when the person, or a tool with their key, tried again. It is empty when nobody tried.

`calls-after.csv` lists each call counted in `accepted_calls_after`; an empty file is the good result. `grants-revoked.csv` has one row per app grant, with the vendor's answer, and `key-events.csv` the key history of the period (offboarding, revocations, and service account keys whose end date was lowered because the admin who issued them left).

The three audit columns need `evidence.enabled` and are limited by the audit retention; the key history is kept 400 days. The manifest gives each source's available period.

