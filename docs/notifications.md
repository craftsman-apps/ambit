---
title: "Notifications: webhook messages from Ambit"
sidebar_label: Notifications
description: Webhook messages from Ambit for admin requests, Budget thresholds and capture events when capture is on; off by default.
---

# Notifications

Ambit can post a short message to one channel when something waits for an admin, when a Budget passes a threshold (at
80 % and 100 % of a group limit by default), and (when capture is on) when a capture window starts or stops or when
captured content is read. The channel is a web address that you set in the Helm values. It is off by default.

**Why it exists.** An admin can change things in the console alone. A message in a channel that other people read is the
only control they see at once. For that reason the address is set in Helm and in a Secret only: no console screen shows it
or changes it, so the admin who acts cannot turn it off or point it somewhere else.

## Turn it on

1. Create a Secret that holds the address of the channel. It must be an `https://` address. Slack and Mattermost give you
   such an address as an "incoming webhook", and they accept the message as it is.

   ```sh
   kubectl -n ambit-system create secret generic ambit-notify --from-literal=url='https://hooks.example.com/services/...'
   ```

2. Set the values and run `helm upgrade`:

   ```yaml
   notifications:
     enabled: true
     webhook:
       existingSecret: ambit-notify
       key: url
   ```

The console reads the address from a mounted file when it starts. A new address needs a restart of the console
(`kubectl -n ambit-system rollout restart deploy/ambit-console`).

| Value | Default | Meaning |
|---|---|---|
| `notifications.enabled` | `false` | `false` sends nothing and starts nothing. |
| `notifications.webhook.existingSecret` | empty | Name of your Secret. Required when `enabled` is `true`. |
| `notifications.webhook.key` | `url` | The key in the Secret that holds the address. |
| `notifications.events` | all event names | The events that are sent (names below). An empty list sends none. An install that sets its own list gets the budget messages only after it adds `budget_warning` and `budget_reached`. |
| `notifications.rateLimitPerHour` | `1` | Messages for each merged "Needs you" kind in one hour. It does not apply to `address_held` or capture events. |

## What is sent, and when

| Event | When |
|---|---|
| `server_request_waiting` | A request for an MCP server has no decision yet. |
| `server_tools_changed` | The tools of an MCP server changed after an admin approved them. The gateway hides them until they are approved again. In a merged message, `count` is the number of changes, and one server can count more than once. |
| `address_held` | An email address arrived with another account and is held for an admin's decision. One message for each newly held address, never merged or limited (`count` is always 1); the message never names the address. Its text is "An email address is on hold because it arrived with another account. An admin must decide in Ambit." and its link is the Offboarding page. |
| `capture_started` | An admin started a capture window. |
| `capture_stopped` | An admin stopped a capture window before its end. |
| `capture_ended` | A capture window ended by itself (its end time, its size limit, or the admin who started it left). |
| `capture_viewed` | An admin opened captured content. |
| `capture_downloaded` | An admin downloaded captured content. |
| `capture_bulk_limit_reached` | An admin reached the limit of content items per hour. |
| `budget_warning` | A group limit of a Budget passed a threshold below 100 % (80 % by default; see [Budgets](budgets.md#alerts-when-a-limit-is-reached)). |
| `budget_reached` | A group limit of a Budget passed 100 %: the gateway refuses new requests of that group for that limit. Never merged with `budget_warning`. |

The first three are the "Needs you" items of the Overview (a held address is decided on **Settings → Offboarding**, see [The console](console.md#held-addresses)). The console looks at the
cluster every 30 seconds, so a message comes within about 30 seconds after the item appears. Items that already wait when the
console starts are not announced again. The capture events are sent by the capture features when they happen.

**Merging.** For a merged "Needs you" kind (`server_request_waiting`, `server_tools_changed`), the first trigger in an hour is sent at once, with `count` 1. Further triggers of the
same kind in the next hour are sent as one message at the end of that hour, with their number in `count` ("3 MCP server
requests came in and wait for approval."). The summary counts as the first message of the next hour, so a kind never sends more than `notifications.rateLimitPerHour` messages in an hour. With a rate of 1, a kind that triggers all the time gives one message an hour. `address_held`, the budget events and capture events are never merged and have no limit: each one is one message.

## Budget alerts

A Budget's `alertAtPercent` lists one to three whole numbers from 1 to 100: the percentages of a **group** limit of the
day, week or month window (requests or dollars) at which a message is sent. Without it, the thresholds are 80 and 100.
A threshold below 100 sends `budget_warning`; 100 sends `budget_reached`. Person limits and per-minute limits are not
watched.

- The console looks at the counters once a minute, so a message comes up to about a minute after the threshold is
  passed. Answers that are already running can still go over the limit.
- What was sent is recorded in `Budget.status.alerts` before the message is put in the queue. A restart of the console
  and two consoles do not send the same threshold again in the same window. A console that stops between the write and
  the send loses that message; this is accepted, and the entry stays in the status. A message that the channel does not
  take is lost too (see [Delivery](#delivery)): it is not sent again in the same window. The alert
  `AmbitConsoleNotifyFailing` fires when the channel does not take messages.
- A changed limit (another `cap`) or a new window can send again. A threshold added later that is already passed sends
  once at the next look. Several thresholds passed at one look send one message, for the highest, and all are recorded
  as sent. A lost counter (the store started empty) does not send a second message in that window.
- With notifications off (or the event not in `notifications.events`) no entry is written; after notifications are turned
  on, thresholds already passed are sent once.
- When the counter store is not reachable, no message and no entry are written, and the console logs one warning for the
  outage (not one a minute). An external store that refuses `INFO` gives no `ambit_budget_store_write_ok` value and one
  warning.
- Do not put a person's name in the name of a Budget: the Budget's name is in the message, and other people read the
  channel. The message holds no person, no email and no amount. The Budget name passes the same cleaning as admin and
  window names (see [The format](#the-format)). The console makes the name of a Budget from the name of its group. For a
  group that is named after a person, create the Budget with `kubectl` or in Git and give it a neutral name.

```json
{"text":"Budget eng: 80% of the group's dollar limit for this month is used. The month ends 2027-01-01 00:00 UTC.","event":"budget_warning","time":"2026-12-19T10:02:11Z","count":1,"link":"https://console.example.com/budgets","budget":"eng","percent":80,"limit":"group:dollars:month"}
```

`link` is the Budgets page. `limit` is the label of the limit: `group:dollars:month`, `group:dollars:week`,
`group:dollars:day` or `group:requests:day`. The message has no field named `window`: `window` is a capture window's
name.

The console publishes `ambit_budget_used_ratio{budget,limit}` and `ambit_budget_store_write_ok`; [Alerts](alerts.md)
lists the rules `AmbitBudgetReached` and `AmbitBudgetStoreWriteFailing`. `ambit_budget_store_write_ok` comes from
`INFO persistence` of the counter store: 1 when the last append-file write and rewrite succeeded, 0 when one failed, and
no value when persistence is off or the store refuses `INFO`.

## The format

One HTTP `POST` with `Content-Type: application/json`. The body has these fields:

| Field | Meaning |
|---|---|
| `text` | One plain line for a person. A Slack-style incoming webhook accepts the body as it is: it reads `text` and ignores the rest. |
| `event` | The event name from the table above. |
| `time` | When Ambit made the message, in UTC (RFC 3339). |
| `count` | How many triggers the message stands for. 1, except for a merged "Needs you" message. |
| `link` | The console page of the item. |
| `actor` | Capture events only: the email of the admin who acted. Not present when the window ended by itself. |
| `scope` | Capture events only: the kind of scope, one of `people`, `groups`, `agents`, `servers`, `models`. |
| `window` | Capture events only: the name of the capture window. |
| `budget` | Budget events only: the Budget's name (cleaned). |
| `percent` | Budget events only: the threshold that was passed, from 1 to 100. |
| `limit` | Budget events only: the label of the limit, for example `group:dollars:month`. |

Examples:

```json
{"text":"An MCP server request waits for approval.","event":"server_request_waiting","time":"2026-12-08T09:30:00Z","count":1,"link":"https://console.example.com/servers"}
```

```json
{"text":"An email address is on hold because it arrived with another account. An admin must decide in Ambit.","event":"address_held","time":"2026-12-08T09:35:00Z","count":1,"link":"https://console.example.com/settings/offboarding"}
```

```json
{"text":"sec.lead@corp.example started capture window cw-4411-a7k2 (scope: people).","event":"capture_started","time":"2026-12-08T09:30:00Z","count":1,"link":"https://console.example.com/settings/capture/cw-4411-a7k2","actor":"sec.lead@corp.example","scope":"people","window":"cw-4411-a7k2"}
```

```json
{"text":"Budget eng: 100% of the group's request limit for today is used. The day ends 2026-12-20 00:00 UTC.","event":"budget_reached","time":"2026-12-19T10:05:00Z","count":1,"link":"https://console.example.com/budgets","budget":"eng","percent":100,"limit":"group:requests:day"}
```

A message never holds the text of a session, a key, the name of a server or the name of the person who is captured.
Ambit never sends a message to a captured person. Characters other than letters, digits and `- _ . @ +` in the admin,
window and Budget names (and `:` in the limit label) are replaced with `?`, so a name cannot add a link or mention a
whole channel.

## Delivery

- The receiver has 5 seconds to answer. A `2xx` answer is success.
- A message is tried at most 3 times, with a wait of 1 and then 3 seconds. A `5xx`, `408` or `429` answer, a timeout and a
  network error are tried again. Any other answer (a `404`, a `401`, a redirect) is not.
- Redirects are not followed.
- Only `https://` addresses are accepted. Ambit refuses to start with another kind of address.
- Ambit does not connect to link-local addresses (169.254.0.0/16 and fe80::/10, which hold the cloud metadata services), to
  the metadata address 100.100.100.200, or to loopback addresses (127.0.0.0/8 and ::1, the console's own pod). The check is
  made on the address that the connection really uses, so a name that changes its answer is caught. Other private addresses are
  allowed, so a receiver inside the cluster works. A proxy is never used.
- A failed delivery never slows or fails a console request. Messages wait in a queue of 100; when it is full, the oldest is
  dropped and counted.
- When the console stops, it tries each message that is still queued once, for up to 4 seconds. A merged "Needs you"
  message whose hour has not ended is not sent (`address_held` messages are never merged: each one is queued at once).

## See what happened

**Settings → Dependencies → Notifications** shows the last send, the last failure, the number of messages lost because the
queue was full, and the last 200 attempts (time, event, result, HTTP status). It never shows the address or a message.

**Known limit: the log is in memory, for the one console replica.** A restart of the console empties it, and so does the
queue.

The metric `ambit_console_notify_total{result}` counts tries: `sent`, `failed` (each try that did not deliver) and `dropped`
(messages lost because the queue was full). The alert `AmbitConsoleNotifyFailing` fires when a try failed or a message was lost in the last
hour and no message was sent in that hour ([Alerts](alerts.md)). A webhook that was removed usually answers 403, 404 or 410, which is
not tried again, so the alert counts messages and not tries. Both need `notifications.enabled`; the alert also needs `alerts.enabled`.

The address is a secret: it is never written to a log, a metric, the delivery log or an error message. A failed try is
named with a fixed word (`timeout`, `connection failed`, `certificate not trusted`, `name not found`, `address not allowed`,
`unexpected answer`).

## Test it

1. Turn it on as above and restart the console. The console log says `notifications on`.
2. Make something wait, for example a new request for an MCP server from a user who is not an approver. A message arrives
   within about 30 seconds.
3. Look at **Settings → Dependencies → Notifications**. "Last send" shows the time, the event and `HTTP 200`.

If nothing arrives, read "Last failure" on the same page, and `kubectl -n ambit-system logs deploy/ambit-console | grep notification`.
`certificate not trusted` means the receiver's certificate is not signed by a CA that the console trusts; put your CA in
`console.caBundleSecret` ([Install](install.md)).

## Keep the channel outside the control of the admins

One admin can start a capture window alone. The channel message is how other people learn about it at once, so it helps
only if the admin who acts does not control the channel and other people read it. Advice:

- Make the channel one that the console admins cannot change. The chart installs a ValidatingAdmissionPolicy
  (`ambit-notify-secret-writer`) when `notifications.enabled` is `true`. It refuses create, update and delete of the Secret
  named in `notifications.webhook.existingSecret` by the console's service account (`ambit-console`), so the console's own account cannot
  change the address. It covers that one Secret and that one account. Helm, the operator and
  people with their own Kubernetes access are not affected, so do not give console admins Kubernetes write access to Secrets
  in the Ambit namespace (the Secret must be in that namespace, because the console mounts it), or fill the Secret from a
  secret store such as External Secrets, so that a change in the cluster is undone.
- Keep the number of console admins small.
- Have a few people (security, works council, a manager) read the channel, and ask them to react to a start that they do not expect.
- The channel is a signal, not a record. The Audit page and the evidence export hold the record.
