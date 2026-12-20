---
title: Capture the content of calls
description: Content capture is off by default. An admin turns it on for a set time; the text is masked and encrypted and kept for a short time.
---

# Capture the content of calls

Ambit's audit trail never keeps what was said in a call: no prompt, no answer, no tool arguments, no tool result. **Content capture** is an opt-in exception. For a short time, and for the calls you choose, Ambit keeps the text so that an admin can read it, for example to look into a security case.

This guide is for admins. It shows how to start a capture window, read what it captured, download it, and stop it. The settings and the way the content is stored are in [Concepts: Sessions and Capture](../concepts.md#sessions-and-capture).

## What you accept first

Read this before you turn capture on.

- **An admin can read personal data.** The text of a prompt or a tool result can hold names, business secrets and private words. Any admin can read it after a fresh sign-in. Nobody has to approve a window, and the captured person is not told.
- **Masking is pattern-based.** Before storage the text is masked: emails, card numbers, national ID numbers and keys become marks such as `<EMAIL_ADDRESS>`. Names, code and business text can stay readable. Masking does not make the text safe to share.
- **A downloaded file is outside Ambit's control.** The retention and the key destruction cover the stored rows, not a file on someone's disk. Whoever downloads a file must delete it when the retention ends. Each download is recorded.
- **You may need a legal basis.** Capture is a way to process personal data. Ask your data protection officer before you use it. [Compliance](../compliance.md) lists what Ambit stores.

What is **not** captured: images and files that a model reads, embeddings, the raw request to the model provider, and a tool result over 2 MiB (the gateway refuses it, with or without capture). A text over `capture.maxItemBytes` (256 KB by default) is cut and marked as cut. If the masking fails for a text, that text is not stored.

## Before you start

- The Helm value `capture.enabled` is `true`. Without it, the page **Settings → Content capture** says capture is off and has no form.
- You are an **admin**. Approvers and viewers cannot open the page, the content or the download, even when the person is the one who is captured.
- You can sign in again. Starting a window and the first reading of content need a sign-in of the **last 5 minutes**.

### The sign-in of the last 5 minutes

When you press **Start capture** (or open content for the first time), the console may send you through the sign-in again and bring you back to the same page, with the form as you left it.

- The console measures the 5 minutes itself. Dex, the sign-in service that Ambit ships, does not tell the console when you signed in, so the console starts a new sign-in, requires you to come back within 5 minutes, and checks that you are the same person (the same subject and email) as before. If your identity provider does send the time of the sign-in, it must be within 5 minutes too, and the console counts from that time. If it does not (Dex), the console counts from the **start** of the step-up (the sign-in that the page asks for before you read content), not from the moment you came back: a sign-in that took 4 minutes leaves you 1 minute before the next sign-in is needed.
- **If your upstream single sign-on session is still active, you may pass without typing a password.** Your identity provider can sign you in again from its own session. A stolen console cookie alone does not pass: the sign-in has to come back through your provider. Dex's local password login asks for the password every time.
- The **bootstrap admin** (the local account that Ambit makes at install) has no identity provider. It types its **password again** instead. The console checks it once, keeps nothing, and allows 5 wrong tries in 5 minutes. Each wrong try is a refusal record, like the other refused sign-ins (area `console-sign-in`, reason `wrong-password`); a try inside the lock-out is recorded with the reason `password-step-limit`. Neither holds the password.

After a sign-in, reading content opens a **grant of 15 minutes**, tied to your session. Signing out, a revoked session, or a restart of the console ends it.

## Who can see capture

Only admins can see that capture is on in the console. Everyone else sees nothing of it, except the people who read the notifications channel, when notifications are set up ([Who is told](#who-is-told)).

- **Windows.** The page **Settings → Content capture** and the whole `/api/capture` interface are for admins. An approver or a viewer does not get the menu entry; if they open the address, the page says "Only admins can see content capture." and the API answers 403. The people who are captured are not told ([Who is told](#who-is-told)).
- **The capture mark.** The **Content captured** mark on a session or a step is shown on the pages **Evidence → Sessions** and the session replay. Both are admin-only (the menu section **Evidence** and the API behind it are for admins), so a person who is not an admin never sees the mark.
- **Content.** Reading and downloading content is admin-only too, and needs the fresh sign-in described above.

## Roles and group changes

The role of a console session is fixed when the person signs in. If their groups change (for example in your identity provider), the new role applies from their **next sign-in**, at most `console.sessionHours` later (default 1). Ambit does not receive group changes over SCIM: its SCIM endpoint provisions users only. Until then, the old role stays in force on the other console pages, and an open 15-minute grant keeps working until the session ends. A new start or a first read of content asks for a fresh sign-in, which is refused once the role has changed. To remove the rights at once, offboard the person: adding them to the offboarding list, or SCIM deactivation or deletion, ends their open console sessions and CLI device sign-ins within a few seconds ([Offboarding](../offboarding.md), [Compliance](../compliance.md)).

## Start a window

1. Open **Settings → Content capture**.
2. Choose the scope: **Person** (by email), **Group**, **Agent**, **Server** or **Model**. Give 1 to 20 values. A form shows the **expected reach** from the last 7 days of usage ("1 person · 412 calls").
3. Give the **end** (UTC) and how many hours to **keep** the content after each call. A window is at most `capture.maxWindow` long and the content is kept at most `capture.maxRetention`.
4. Write the **reason or case number** (at most 200 characters, one line). It is stored with the window and shown to every admin.
5. Read the sentences under the form. They say what the window does:
   - A person scope and a group scope also capture the calls of the person's agents.
   - A model scope matches the model that served the call, after a fallback. To capture everything sent to a model, list it and the models it falls back to.
   - A model scope follows the name that clients send (`spec.model` of the Model). The console refuses a start (HTTP 400) when a listed Model sends a name with a wildcard such as `gpt-*`, because a window compares the exact name that clients send, so a name with a wildcard matches no call of that Model. It also refuses when another Model that is not listed sends the same name, exactly or by a wildcard, because the window would record the calls of both. The reason names the Models. List every Model with that name, or give the Models different names. The controller checks this again when it makes the gateway's filter: if a Model changes after the start and the window would record other models, the window is not applied and says **Not capturing** with the reason. The controller writes the narrower filter (without that window) before it writes the changed Model to the gateway, so the filter is changed first; agentgateway then needs a few seconds to run it on every gateway pod, and in those seconds a call of the new Model can still be exported for the window. Names are compared as agentgateway v1.8.1 compares them: byte for byte, so `GPT-4o` and `gpt-4o` are two names, and a name is exact, `*`, `x*` or `*x`. Agentgateway refuses any other use of `*` in a Model name (`foo*bar`, `*foo*`), so such a Model is never served and cannot share a name with a Model of a window.
   - The window is from the start up to, but not including, the end. A call counts by its start time.
   - An item over the size of `capture.maxItemBytes` (256 KB by default; the form shows your value) is cut. A tool result over 2 MiB is never captured.
   - Masking finds patterns. Names, code and business text can stay readable.
6. Press **Start capture**. The window is **Active** at once.

The console makes the window name (`cw-` and random letters and digits). You cannot choose it, so a name never holds the name of the captured person. The start is written to the capture audit table **before** the window takes effect. If that write fails, or if the window's key cannot be made, no window is created.

The count of lost calls (`AmbitCaptureCallsLost`) leaves out the calls of people who were erased: their rows were deleted on purpose.

A person who was **erased** from capture (see [Offboarding](../offboarding.md#erasing-a-person-from-capture)) is named on the form, with the date and the admin, and cannot be put in a scope. Nothing of an erased person is ever stored again.

If `capture.maxActiveWindows` windows are already active, a new start is refused.

## Read content

Captured calls have the badge **Content captured** on their card in **Evidence → Sessions** and on their steps in the replay. Open the replay of a session.

1. At a step with the badge, press **Show content**.
2. Give the **case reference** (at most 200 characters; the console proposes the window's reason). Press **Show content** again.
3. The text opens in place, as **plain text**. Nothing in it is run or turned into a link, a table or a picture, so a `<script>` or a Markdown link in a prompt shows as characters. The guard's marks (`<EMAIL_ADDRESS>`) are coloured.
4. The line under the text says who viewed it, the case, the time, and that **the view is recorded**. It also lists the earlier views of the step.

The console writes the record **before** it sends the text. If the record cannot be written, or the store of captured text does not answer, you get an error and **no text**.

The case reference is sent in the body of the request (`POST`), never in the address. So it is not in the access logs of your ingress or proxy, in the history of the browser or in a copied link. A view or a download is not a link you can save or share. The same is true for the address of a session in a download.

**The limit.** Each admin can read at most **200 steps per hour**, views and downloads together. A step counts again each time you open it. When the limit stops you, the page says so, the channel gets an event, and a new sign-in starts a new count. The count is kept in the memory of **one console replica**: a restart of the console, or a second replica, starts a count of its own. The limit slows down copying in bulk; it is not a strict ceiling in a cluster that runs more than one console.

**Busy console.** The console builds at most **2 views or downloads at the same time** (1 when `capture.maxItemBytes` is `2Mi` or more), because one step can be large and the console has a memory limit (see [Performance](../performance.md#content-download-capture)). A request that finds both places taken is answered `503` with the code `busy` and a `Retry-After` header of 5 seconds. Nothing is read, recorded or counted against your 200 steps for it. Press the button again after a few seconds. A view or a download keeps its place until its answer is written; an answer has at most 5 minutes (a view) or 30 minutes (a download) from its start, and a client that is slower ends it and gives the place back.

## Download

On the replay, **Download content** saves **one session**. On the page of a window (`/settings/capture/<window name>`), **Download the whole window** saves the content of the window.

Before the file is made, the page shows a line you must accept: *the copy is outside the retention control; you must delete it yourself when the retention ends*.

- The file is `ambit-capture-<window>-<session or all>.jsonl.gz`: [JSON lines](https://jsonlines.org), compressed with gzip. It is never CSV.
- **Line 1** is a header: `type`, `window`, `scope`, `downloaded_by`, `downloaded_at`, `case`, `file_id`, `steps`, `retention_ends`, `note` (the sentence about deleting the copy) and, for one session, `session`.
- **Each next line** is one step: `type`, `step`, `ts`, `kind`, `actor`, `server`, `tool`, `model`, `outcome`, `call_id` and `parts`. A part has `part` (`prompt-message`, `answer`, `tool-calls`, `arguments` or `result`), `text`, `plain_bytes`, `cut` and `masked_places`. A step with no stored text has empty `parts` and a `reason`.
- The text is **exactly what is stored** (masked). There is no way to ask for the unmasked text.
- A file has at most **2,000 steps** and **64 MB** of uncompressed text. A larger selection is refused. Download one session at a time instead.
- The file is built twice (once for the record, once while it is sent), both times with the same time for the retention. The console compares each line with the first pass before it sends it. If the window changed in between (a step arrived or was erased), the connection ends **before the file is whole**; the record then names a file that you did not get. Download again.
- The record of the download, with the **SHA-256 of the file**, is written before the file is sent. Count the steps too: a whole-window download counts every step against your 200 steps per hour, so a window with more than 200 captured steps can only be read session by session.

## Stop a window

Press **Stop now** on the window's row (or its page) and confirm. Any admin can stop any window. Capture stops at once; the stop is recorded with the admin's name and the time. Stopping twice does nothing the second time. Content that is already stored stays until its retention ends.

A window also ends by itself at its end time, when its size limit is reached, or when the admin who started it is offboarded. The page says why.

## After a window

| When | What happens |
|---|---|
| At the end of the retention | The last rows expire, the console destroys the window's key, deletes the rows and writes two proof records. The window shows **Deleted**, the time the keys were destroyed, and **rows after deletion: 0**. A day of a window that is too large for ClickHouse to drop (over `max_partition_size_to_drop`, 50 GB by default) is deleted row by row instead; this is slower, and the result is the same. |
| Downloaded copies | The window page shows how many copies were downloaded. They are **not** covered by the deletion. |
| An erased person | Their rows are deleted from every window and nothing of them is stored again. If the console stops in the middle of an erasure, the capture page says that an erasure is not finished, and the console finishes it (the rows in the capture table) when it starts again, and the export shows in the column `detail` that only the capture rows were done. The capture table is keyed by the email address: erasing one person of an address that belonged to two persons deletes the captured content of both and marks the address as never captured again (a documented limit of 0.9.0). |

**What the proof records count.** The two proof records of a window are in the capture audit table, and it is the record: the Audit log export reads them from there. `rows_before` of the record `rows-deleted` is the number of rows that were still in the table when the console deleted them. ClickHouse removes expired rows by itself (when it merges parts), so rows that it had removed already are not in the number, and the number is often 0 for a window that was read after its retention. It is not the number of calls or bytes that the window captured. The short copy of each proof in `otel_logs` is sent when the record is written; if the console stops just between the two, the copy is not sent again, and the audit table still has the record.

## Erase a person

On **Settings → Content capture**, **Erase a person** opens a dialog (a right-hand panel; Esc or **Close** closes it and returns focus to the button). It asks for the email address and the reason or case number, and shows this sentence before you erase:

> Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash.

- **When the address belonged to more than one person**, the dialog asks "Which person of this address?" with "the current person (since <date>)" and "the former person (until <date>)" (one option for each former person). Only the chosen person's Sessions rows in their period and records are erased; the statements for your ClickHouse admin carry that person's ID and period. The API takes `person` (the current person ID or one from `previous`); without it the API answers `400`: "This address belonged to more than one person. Choose the current or the former person." With one person on the address nothing changes for you and the field may be left out.
- **The captured content is erased for the address.** The capture table is keyed by the salted hash of the email address, so erasing either person erases the captured content of both persons of the address and marks the address as never captured again. This over-deletes (privacy-safe) and is a documented limit of 0.9.0.
- **After the erase** the owner record keeps only `subjectHash` for the erased current person (and `subject` is cleared): a later sign-in with another account is still held, and the held-address dialog shows "an earlier account". The proof record `erased` carries the one-way hash sentence in its `detail`; it never holds the email or a raw account ID.
- **Errors** are shown in the dialog with their reason: a missing field, the person choice, `400` input errors, `409` when capture was never turned on or an erasure is running, `503` `capture-starting` (try again in a few seconds), a `500` from a step that failed (ask again: every step is safe to repeat), and a sign-in older than 5 minutes (the dialog offers **Sign in again**; the bootstrap admin types the password again). The result shows the counts deleted and the statements to run in ClickHouse.
- **Every erasure needs a sign-in of the last 5 minutes** and is recorded with the admin and the case number. A call made after the erasure is recorded again, so offboard the person first.

## The erased people in the API

`GET /api/capture` (admins only) lists the people who were erased from capture in `erased`: one element for each person, `{"at": "...", "by": "..."}` (the time and the admin of the erasure; both are missing when the record of the erasure has expired). The person is never named: the hash is not shown. While an erasure was started and is not finished, its element also has `"unfinished": true`; the field is read-only and is missing when the erasure is done. `POST /api/capture/erase` takes `{"email": "...", "person": "...", "reason": "..."}` (`person` is optional when the address had one person; it is required when it had more), and answers `409` with a plain reason when capture was never turned on, `503` with `Retry-After: 5` and the `code` `capture-starting` when capture is turned on and the audit table is not made yet (try again in a few seconds), `400` for a mistake in the request, and `500` with the text of the error when a step failed (ask again: every step is safe to repeat). See [Offboarding](../offboarding.md#erasing-a-person-from-capture).

## Who is told

- **Other admins** can see every start, stop, view and download on the page (counts) and in the capture audit table, and the channel you set in `notifications.*` gets a message for each ([Notifications](../notifications.md)): started, stopped, viewed, downloaded and limit reached. A message never holds text of a call, a case reference or the name of the captured person.
- **The captured person is told nothing**, by the console, the API or the channel.

## When the CA of the hop is replaced

The console makes the CA of the hop between the gateway and `ambit-capture` (about every ten years, 60 days before the old one ends, or when its key Secret is lost) and keeps the old CA next to the new one in the ConfigMap `ambit-capture-ca` for 24 hours. For the first 15 minutes the certificates stay as they are, so that the gateway and the receiver both have the bundle before one of them uses a certificate of the new CA; then the console makes the certificate of the receiver and the client certificate of the gateway again from the new CA, and after 24 hours it removes the old CA. Exports do not stop at the change, and you do nothing. To replace the CA at once, without the 24-hour overlap (for example when its key may have been read), a cluster admin deletes both the Secret `ambit-capture-ca-key` and the ConfigMap `ambit-capture-ca` (the admission policy `ambit-capture-keys-writer` must allow it); the console then makes one new CA and new certificates in the same pass, and exports stop for about a minute while both sides read the new CA. Deleting the key Secret alone keeps the old CA for 24 hours. If you want to see it, the ConfigMap holds two certificates in `ca.crt` meanwhile. A CA file that cannot be read is in the log of `ambit-capture` (once for each state of the file), and the connections that fail are counted in `ambit_capture_connections_refused_total` (see [Alerts](../alerts.md#metrics-of-the-capture-receiver-without-an-alert)).

## If something goes wrong

| What you see | What to do |
|---|---|
| "Capture is turned off" | Ask the person who runs the cluster to set `capture.enabled`. |
| "Active · not capturing", and the reason names the Secret `ambit-capture-client` | The policy `ambit-capture-tls` does not name the client certificate (`backend.tls.mtlsCertificateRef` must be the one Secret `ambit-capture-client`). Without it the gateway would send no certificate and `ambit-capture` would refuse every connection, so the controller does not write the tracing block. Upgrade the chart, or restore the field. |
| `ambit_capture_connections_refused_total` rises, and `kubectl -n <ns> logs deploy/ambit-capture` has warnings "a connection was refused at the TLS handshake" | The log line holds the address of the peer and the reason: `no certificate` or `unknown CA` for a gateway means the Secret `ambit-capture-client` or the ConfigMap `ambit-capture-ca` is not the one the console made; `expired` means the certificate ended (the console makes a new one 30 days before the end). The receiver logs one line for each reason every 10 seconds and counts all of them. |
| The log of `ambit-capture` says "the CA file for the client certificates could not be read" | The ConfigMap `ambit-capture-ca` is mounted but its file has no certificate or cannot be read. The receiver keeps the CA it read before (or, if it has none, refuses every connection). The line is written once for each state of the file, not for each connection; it comes again only when the file changes and is still wrong. Look at the ConfigMap `ambit-capture-ca`: the console writes it again when its content differs from what it keeps. |
| The page sends you to sign in and comes back | This is the sign-in of the last 5 minutes. Press the button again. |
| "Reading content needs the password again" (bootstrap admin) | Type the password in the box. |
| "The record of this view could not be written" | The capture audit table did not answer. Nothing was shown. Try again in a minute. |
| "The console is reading other content right now" (`503`, `busy`) | Other views or downloads use both places. Try again after a few seconds. |
| A download stops before it is whole (the file is shorter than announced) | The window changed while the file was sent (a step arrived or was erased). Download again; the console logs it. |
| "You have read 200 steps in the last hour" | Sign in again to start a new count, or read fewer steps. |
| "…was erased from capture" | The person cannot be captured again. |
| "This address belonged to more than one person. Choose the current or the former person." | The address in the email field had two or more persons. Choose the current person or the former person in the erasure dialog (or send `person` to the API). |
| "An erasure that … started … is not finished" | The console stopped in the middle of an erasure. It finishes the rows in the capture table when it starts again. To do all of it now (the Sessions rows too), erase the person again with the same email address: every step is safe to repeat. |
| "Capture is starting. Try again in a few seconds." (503, code `capture-starting`, on a start or an erasure) | Capture was just turned on, or the console just started, and the capture audit table is not made yet. Nothing was written. Try again after a few seconds. |
| "Capture was never turned on in this install" (409 on an erasure) | Turn capture on first. Before that, the capture audit table does not exist, so no record of the erasure could be written. |
| The window is **Active** but says **Not capturing** and gives a reason (the badge says **Active · not capturing**, the window has a warning block, and the status line at the top counts these windows) | The gateway does not run the filter of the window yet (or any more), so no content is stored. The controller also writes this when it cannot apply a window: too many windows for the gateway's filter, a filter that is too long, or a model that does not exist. After a start this lasts a few seconds. Until agentgateway reports the TLS policy of the receiver as attached, the controller writes only a probe that exports nothing (the content must not travel without that check), and the window says that it waits for the attachment. If the reason says that the gateway did not attach the policy in time, the controller removed the probe and tries again after 30 seconds, then after 1, 2, 4 and at most 5 minutes. The 30 seconds count from the first probe, also when the controller restarts, and the policy must be attached for every Gateway that gets the block. The metric `ambit_capture_tls_policy_ready` is 0 meanwhile and the alert `AmbitCaptureNotCapturing` fires after 5 minutes. Calls made while a window does not capture are not stored and cannot be read later: `ambit-capture` stores a call in a window only while the controller lists the window as capturing (the ConfigMap `ambit-capture-state`), also when the call fits the scope of the window and another window exports it. |
| Calls are in the audit trail but their content is missing, and `ambit_capture_spans_dropped_total` counts the reason `overloaded` or `too large` | `ambit-capture` has no memory for the text (it keeps 20 percent of `capture.memoryLimitMiB` for texts that wait to be masked, see [Concepts](../concepts.md#sessions-and-capture)). `overloaded`: raise `capture.memoryLimitMiB`, or narrow the windows, or look at Presidio if it answers slowly. `too large`: the text is bigger than the whole budget (a very long array of numbers is the usual case); a larger limit helps. |
| The same, with the reason `keys not fresh` | `ambit-capture` could not read the ConfigMap of public keys for 20 seconds, so it stores nothing until it can (this keeps an erasure from being missed). Check the API server and the log of `ambit-capture` (`cannot read the public keys`). |
| A step has the badge but no text | The text is past its retention, was cut out by the masking, or is in an earlier step of the window (the page says so). |
