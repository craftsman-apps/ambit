---
title: "Budgets: request and dollar limits per group and person"
sidebar_label: "Budgets: requests and dollars"
description: A Budget limits what a group and each person may use, in estimated dollars per day, week or month and in requests per day or minute. A refusal is HTTP 429.
---

# Budgets: requests and dollars

A `Budget` limits what one identity-provider group uses per day (UTC), for the whole group and for each
person in it. It can count **requests**, **estimated dollars**, or both; whichever runs out first refuses the
request (HTTP 429) until midnight UTC. Dollars can also be limited per [week and per month](#week-and-month-limits). It can also limit **requests per minute**, to stop bursts (see
[Per-minute limits](#per-minute-limits)). Every gateway replica shares the same counters (envoy ratelimit and
Valkey). A group has one Budget; a second one for the same group is reported and ignored.

```yaml
apiVersion: ambitproject.dev/v1alpha1
kind: Budget
metadata: { name: eng }
spec:
  group: eng
  groupDollarsPerDay: "50"      # the whole group
  userDollarsPerDay: "5"        # each person
  userRequestsPerDay: 500       # optional: also cap requests
  alertAtPercent: [80, 100]     # optional: messages at 80 % and 100 % (the default)
```

Admins can set the same fields on the console's [Budgets page](#the-budgets-page), which shows what is used of each limit. Per-person dollar
limits count by the token's email, or by its subject (`sub`) when it has no email.

## Week and month limits

```yaml
spec:
  group: eng
  groupDollarsPerMonth: "5000"  # the whole group, per calendar month
  userDollarsPerWeek: "50"      # each person, per week
```

| Field | Window (UTC) | Largest value |
|---|---|---|
| `groupDollarsPerWeek`, `userDollarsPerWeek` | from Monday 00:00 to the next Monday 00:00 | $42,949.67 |
| `groupDollarsPerMonth`, `userDollarsPerMonth` | from the 1st 00:00 to the next 1st 00:00 | $429,496.72 |

- A month counts in steps of $0.0001, so each answer is rounded up to the next $0.0001. An answer that costs $0.00002
  counts as $0.0001 for the month and as $0.00002 for the day and the week.
- **Week and month limits need a counter store that keeps its data.** The Valkey that the chart installs keeps it on a
  volume (`limits.valkey.persistence.enabled`, on by default). With the volume turned off, or with an external Valkey
  without persistence, a restart of Valkey starts the week and the month again at 0.
- Day, week and month limits all apply: any limit that is over refuses the request.
- Before a rollback to 0.9.0 or older, check every Budget that has a week or month limit: the older version ignores
  them, and a save in its console removes them. Set daily limits that keep the spend you want. The older version
  still shows these Budgets as Ready. A rollback of `ambit-crds` also removes the fields from a stored Budget at its next
  write, so they can be missing after you upgrade again. Save the Budgets before the rollback
  (`kubectl -n <namespace> get budgets -o yaml`), and set the week and month limits again after the next upgrade.
- Ambit tells limits apart by their number. So a week or month cap can be a few units higher (at the largest value:
  lower) than you set, one unit for each other limit that would have the same number: $0.00001 for a week, $0.0001 for a
  month. For each unit, at most one more answer passes.
- A new limit counts from the moment it is in force. What was spent earlier in the same week or month is not in the
  count, so use a lower value for the first, partial month. The same holds for a limit that you remove and set again, and
  for the time in which a Budget was not enforced. A changed value keeps the count.
- A limit for each person keeps the person's email address in the name of its counter: for a day limit until 24 hours
  after the last request, for a week limit until 7 days after it, for a month limit until the end of the month (each up
  to 5 minutes longer). Offboarding does not remove it. The file on the volume can keep the text longer: see
  [Offboarding](offboarding.md). A new person who gets the same address in that time continues the count.

## How requests are counted

This section is about daily request limits. A request counts against a daily request limit when the gateway has
let it through to the model: the count goes up by
one after the answer, whatever the model answered (an error from the provider counts too). Requests the gateway
refuses are not counted: no `AccessRule` allows the model (403), a model without a price for a group with a dollar
limit (403), or a Budget limit already reached (429).

| Request | Counted? |
|---|---|
| `/v1/chat/completions`, `/v1/messages`, `/v1/responses`, streamed or not, and `/v1/embeddings` | Yes |
| A refused request (403 or 429) | No |

## How spending is counted

Each answer costs `input tokens × input price + output tokens × output price`, from the model's price
(`Model.spec.price`, dollars per million tokens), rounded up to $0.00001 (to $0.0001 for a month limit). That step
is also the counting unit, so a cap can be at most **$42,949.67** a day or a week, and **$429,496.72** a month. Some input tokens can have a price of their own:

| Input tokens | Price | Without that price on the Model |
|---|---|---|
| read from the provider's cache | `cachedInputPerMillionTokens` | the input price |
| written to the provider's cache | `cacheWriteInputPerMillionTokens` | the input price |

[Usage](usage.md) uses the same formula. Amounts are **estimates from list prices, not a bill**: batch prices,
contract prices, prices that depend on the cache's lifetime or the length of the prompt, and the different prices of
the hosts behind a router such as OpenRouter are not applied. The estimate can be higher or lower than the invoice.
A price change applies to requests that start after it; an answer still running when the price changes is
charged at the price from when it started.
A charge is added to the day, week and month (UTC) in which the answer's token counts arrive, or in which a streamed answer without them
ends: a streamed answer that starts before midnight UTC and ends after it is counted for the new day, and the old day
does not get it.

| Request | Charged? |
|---|---|
| `/v1/chat/completions`, `/v1/messages`, `/v1/responses`, streamed or not | Yes, by the answer's token counts |
| A streamed answer that ends without its token counts | An [estimate](#streamed-answers-without-token-counts) |
| `/v1/embeddings` | **No**: an embeddings answer has an input token count but no output token count, and the charge needs both |
| An answer that is not streamed and has no token counts | **No** |
| A refused or failed request | No (no tokens) |

For a streamed `/v1/chat/completions` request the gateway always sends the model
`stream_options: {"include_usage": true}`, so the stream ends with one extra chunk that carries the token counts
(standard OpenAI behavior). Other `stream_options` that the client sent are not forwarded.

Ambit answers `/v1/responses` requests directly; `background` is not supported.

### Streamed answers without token counts

A streamed answer can end before the provider has sent its token counts: the connection breaks, the client stops it, or
the provider sends none. It is then charged an estimate:

- **Input:** the provider's count if it already sent one, else the request's `Content-Length` in bytes divided by 4. A
  request without a `Content-Length`, or with a compressed body, gets a fixed, high number, so a proxy that sends
  requests on in chunks leads to higher estimates. A request that refers to input that is not in its body (an earlier
  response, a conversation, a stored prompt, or a file, image, video or audio by ID or address) gets at least that high number.
  That number is 131,072 tokens, and the estimate of the input is at most 1,048,576 tokens. The estimate can be too low: a text with
  more than one token for 4 bytes, or input outside the body that is larger than that number, is charged too little.
- **Output:** an estimate from the longest answer the request allows (`max_tokens`, `max_completion_tokens` or
  `max_output_tokens`), a fixed number when the request names none, and never less than a count the provider sent.
  An estimate counts at most 8,192 output tokens, unless the provider already sent a higher count or the answer reached
  the request's maximum (then at most 131,072). Several answers in one request (`n`) are counted together.

A client that closes the connection before the answer starts is not charged, and the call does not count against a daily request
limit. Only a per-minute request limit counts it.

The estimate can be far from what the provider charges. For example, a stopped request with images can be charged much
more, because an image has many bytes and fewer tokens. Set `userDollarsPerDay` next to `groupDollarsPerDay`, so that
the estimates of one person do not use up the limit of the group.

A provider that never sends token counts in a stream is charged an estimate on **every** streamed answer. Dollar limits
need a server that sends the counts once, at the end of a streamed answer: a server option that sends them in every
chunk (vLLM's `--enable-force-include-usage`) also makes the charge an estimate.

[Usage](usage.md) and [Audit](audit.md) show the token counts of such a call as not known. The estimate is in the
spending limit only, so Usage can show less than the limit has counted.

Set a [per-minute limit](#per-minute-limits) next to every dollar limit: a dollar limit counts an answer after it ends,
and a per-minute limit bounds how many requests can start before that.

## Alerts when a limit is reached

A Budget can send a message through the [notifications](notifications.md) webhook before people see refusals. It
watches the **group** limits of the day, week and month windows, requests and dollars; person limits and per-minute
limits are not watched.

```yaml
spec:
  group: eng
  groupDollarsPerMonth: "500"
  alertAtPercent: [50, 80, 100]   # one to three different whole numbers from 1 to 100
```

- `alertAtPercent` holds 1 to 3 different whole numbers from 1 to 100. Without it the thresholds are 80 and 100. The
  console's Budgets form edits it.
- A threshold below 100 sends the event `budget_warning`; 100 sends `budget_reached`. The two are never merged.
- "Passed" uses the same number as the refusal: the counter is above that percentage of the compiled limit, and at 100
  it is above the compiled number, which is when the gateway refuses the next request. A daily request limit is compiled
  as the Budget's number minus one.
- The console looks at the counters once a minute, so a message comes up to about a minute after the threshold is
  passed. Answers that are already running can still go over the limit and are charged.
- What was sent is kept in `Budget.status.alerts`: `{ group, limit, windowStart, percent, cap, time }`. For example:
  `{ "group": "eng", "limit": "group:dollars:month", "windowStart": "2026-12-01T00:00:00Z", "percent": 80, "cap": "500", "time": "2026-12-19T10:02:11Z" }`.
  The entry is written before the message is sent. A restart of the console or two consoles do not send the same
  threshold again in the same window. A console that stops between the write and the send loses that message; this is
  accepted, and the entry stays. A message that the channel does not take is lost too (see
  [Delivery](notifications.md#delivery)): it is not sent again in the same window. The alert `AmbitConsoleNotifyFailing`
  fires when the channel does not take messages.
- A changed limit (`cap`), a changed group or a new window can send again. A threshold added later and already passed sends one message
  at the next look. Several thresholds passed at one look send one message, for the highest, and all are written as
  sent. A threshold removed sends nothing. A lost counter (the store started empty) does not send a second message in
  that window; old windows' entries are removed at the next write.
- With notifications off (or the event not in `notifications.events`) no entry is written. After they are turned on,
  thresholds already passed are sent once.
- When the counter store is not reachable, no message and no entry are written; the console logs one warning for the
  outage, not one a minute. An external store that refuses `INFO` gives no `ambit_budget_store_write_ok` value and one
  warning.
- **Do not put a person's name in the name of a Budget.** The Budget's name is in the message on a channel other people
  read. The message holds no person, no email and no amount; the Budget name is cleaned like other names in
  [Notifications](notifications.md#the-format). The console makes the name of a Budget from the name of its group. For a
  group that is named after a person, create the Budget with `kubectl` or in Git and give it a neutral name.

The console publishes `ambit_budget_used_ratio{budget,limit}` (the counter divided by the compiled limit),
`ambit_budget_store_write_ok` (from one `INFO persistence` call in the same loop: 1 when the last append-file write and
rewrite succeeded, 0 when one failed, no value when persistence is off) and `ambit_budget_store_ping_ok` (1 when the
store answers `PING` with `PONG` within 3 seconds, 0 when `PING` fails, times out or answers with an error, for example
a full disk with `appendfsync everysec`, a hanging volume or a file that is still loading). The chart's
[alerts](alerts.md) fire `AmbitBudgetReached` above 1, `AmbitBudgetStoreWriteFailing` when the write metric is 0, and
`AmbitBudgetStorePingFailing` when the ping metric is 0: a store that looks Ready can fail these ways, also when it is
external or refuses `INFO`, so an admin must hear of it. A full or broken disk of the counter store does not stop the
budgets by itself; a restart of the store can lose the day, week and month counters.

## When a cap is passed

For daily, weekly and monthly limits, the gateway checks the total before each request and adds the cost (or the one request) after
the answer. So a
cap can be exceeded: every request that started while the total was not yet above the cap finishes and is charged
(for example several requests sent at the same moment), and a charge reaches the counter a moment after its
answer. Once the total is above the cap, new requests are refused.

Requests that run at the same time can go over a request limit by the number of requests in flight: each one was
checked before the others were counted. Dollar limits behave the same.

The refusal says which limit it hit, in the access log (`ambit.limit`: `group` or `user`, `requests` or `dollars`, `minute`, `day`, `week` or `month`; `ambit.limit_group`: the group of a group limit). The [Audit](audit.md#why-a-call-was-refused) call panel shows it as "Which limit". The gateway reads it from the `x-ratelimit-limit` number of the refusal and tells the limits apart by their values; when two daily or per-minute limits have the same value, both are listed.

A refused request gets HTTP 429 and a `Retry-After` header: the seconds until the window of the limit ends
(midnight UTC, the next Monday, the next 1st, or the next full minute), so it can be up to 31 days. When several day, week or month
limits are used up, the header has the longest of these times. A per-minute limit is checked earlier, so its refusal says
only the rest of the minute, and the next request after that minute is refused with the longer time. The body is an
error in the API's format: OpenAI's for `/v1/chat/completions`, `/v1/completions`, `/v1/responses` and
`/v1/embeddings` (`"type": "insufficient_quota"`, `"code": "budget_exceeded"`), Anthropic's for `/v1/messages`
(`"type": "rate_limit_error"`). The message is the same for every limit; only the waiting time differs:

- "A Budget limit was reached: a request or spending limit per minute, day, week or month, for you or for your group. Try again in about 5 hours (18000 seconds)."

The waiting time is the number of `Retry-After`, so a tool that shows no headers shows it too. Up to 60 seconds the
message says the seconds only ("Try again in 40 seconds."). A longer wait also has minutes (up to 2 hours), hours (up to
2 days) or days, rounded up, so that nobody tries too early.

It does not say which limit it was, because the gateway does not pass that on; an admin sees it in Audit. The
gateway removes `x-ratelimit-*` headers from every response, because their numbers are the rate limit service's
internal ones, not the Budget's.

## Per-minute limits

```yaml
spec:
  group: eng
  userRequestsPerMinute: 30     # each person
  groupRequestsPerMinute: 300   # everyone in eng together
```

- **The window is a clock minute (UTC).** The count starts again at each full minute, so a client can send up to
  twice the limit across a minute boundary (the limit at 10:00:59 and again at 10:01:00).
- **A request counts when it arrives**, also when the gateway then refuses it (403, a daily limit, or this limit).
  This is different from daily request limits, which count after the answer: a per-minute limit is for bursts, and
  requests sent at the same moment must not all pass before any is counted.
- **Counted**: `/v1/chat/completions`, `/v1/messages`, `/v1/responses` and `/v1/embeddings` by members of the group.
  Not counted: `/v1/models` and MCP tool calls.
- Each field is from 1 to 1,000,000. A Budget may have only per-minute limits. Daily and per-minute limits both
  apply: any limit that is over refuses the request.
- The counts are kept in Valkey. The one the chart installs keeps them on a volume, so a restart does not set them to
  zero ([Install](install.md#your-own-clickhouse-and-valkey)).
- While Valkey is away, a request that a limit applies to is answered at once: with `limits.failureMode: FailOpen`
  (the default) it passes and is not counted, with `FailClosed` it is refused. The cost of an answer that ends then is
  lost. If Valkey does not answer (it stops without closing its connections, or needs more than 3 seconds for a
  reply), such a request waits up to about 6 seconds and is then handled the same way.
- The console's Budgets page shows the use of the current minute. The count starts again at the next minute.

## The Budgets page

The page shows one line for each limit: what is used, the limit, the percent and the time when the limit resets, in UTC
and in your own time. A limit for each person has one line per person who used some of it.

- A line says **Counted since** a time when the counter store has counted only since then, after the window began: the
  store lost its counts (a restart without a volume, or a new store), or Ambit was upgraded from a release without this
  line. The console keeps this time in the key `ambit:counters-since`.
- The form counts the [16 limits](#how-many-limits-fit) while you type and refuses a change that raises the number
  above 16. In GitOps mode the console checks this before it opens the pull request.
- An external Valkey needs `GET`, `MGET`, `SCAN`, `SET` and `PING` for the console's user. `INFO` is optional: without it
  there is no `ambit_budget_store_write_ok` value. Without `PING` (`NOPERM`) counting still works; there is no
  `ambit_budget_store_ping_ok` value and the console logs the refusal once.
- Once a day the console sends `BGREWRITEAOF` to the Valkey that the chart installs, when that Valkey keeps a file. The
  file then no longer holds the keys of ended windows, so an email address leaves the disk about a day (in a rare case two
  days) after its last counter ends. `BGREWRITEAOF` by hand removes it at once ([Offboarding](offboarding.md#stored-usage-data-of-the-person)).
  The console never sends it to an external Valkey.

## Your own budget

Every signed-in person can read their own budget with `GET /api/me/budget` and a console session; a person who is not an
admin also sees the **Your budget** card on the Overview under **What you can use**. The person and the groups come from
the session only: no parameter, header or body can name another person or group. The answer lists each effective Budget of
one of the person's groups (from the last sign-in; a group removed at the identity provider shows until the next
sign-in).

- For each **person** limit: the window (`minute`, `day`, `week` or `month`), the kind (`dollars` or `requests`), the
  limit, the person's own use, the percent and when it starts again. Dollar amounts are estimates.
- For each **group** limit: the window, the kind, when it starts again and one state: `available` (below 80% of the
  limit), `almost used` (80% or more) or `reached` (100% or more). The answer and the page do not show the group's limit,
  use or percent: in a small group they would show what another person used.
- No other person's name, email or use is in the answer. A Budget that the gateway does not enforce (`enforced: false`) is
  shown as **Not enforced**, without the reason; the counters of a Budget that is not enforced are not read.
- When the counter store cannot be read, `countsMissing` is true and the use is unknown: the answer omits `used`,
  `percent` and `state`, and the page shows **Use is not known**, never 0. The same holds for a window in which an earlier
  holder of the address used the counter, and for a counter key that could belong to another group or person (below).
- No Budget applies to the person: `budgets` is empty and the card says so in one line.
- When the counter store was emptied inside a window, a limit carries `countedSince` and the page says **Counted since**
  the time, as on the [Budgets page](#the-budgets-page).

A person can work out the group's limit from their own calls between "almost used" and "reached" if nobody else calls in that time, and in a group of two they can also work out the use of the other person.

The counter keys are read by exact key (one `MGET`, no `SCAN`): the key of a person limit carries the session's address.
The values are the same counters that the gateway checks, so they show what a refusal is based on; answers that are still
running are charged after they end and are not in the count until then.

**Calls of agents.** Calls of an agent that acts for a person (person mode) count as that person's own use, for person
and group limits: the agent's key is made for its owner's address and groups. Calls of an agent that acts as itself
(itself mode) count as its service account `<name>@svc.ambit.internal`, not as its owner. Agents have no budget count of
their own.

**Key safety (#1259).** A counter key joins its parts with `_`, and a group name may contain `_` and other characters that
an email address also has. So one key string can belong to two parts: for example the whole-group key of a group
`eng_spend_week_user_ops` is the same string as the key of a person named `ops` in group `eng`. The key format is
unchanged, so a running count stays across the upgrade. Instead:

- `GET /api/me/budget` trusts a key only when no other enforced limit of any effective Budget can write the same string;
  otherwise it reports that limit's use as unknown. A count that a deleted Budget with such a name left in the same
  window is shown, because the gateway enforces it.
- The admin Budgets page gives a key first to the limits of enforced Budgets (a real limit before the four daily patterns
  read for display), and among them to the group with the longest name; when two enforced limits write the same key in
  the store, both show the use as not known.

## Service accounts

A [service account](service-accounts.md) counts as one person of its group: the `user*` limits give it its own
counter, and the `group*` limits share the group's counter with the people in the group. So a CI job in a loop can
use up its group's limit and refuse the people in that group for the rest of the minute or day. Give jobs a group of
their own (for example `eng-ci`) with its own Budget.

## Applying a change

A change to a Budget takes up to about a minute to apply: the rate limit service reads budgets from a mounted
ConfigMap, which Kubernetes refreshes on the kubelet's sync cycle (1 minute by default).

## How many limits fit

The gateway takes at most 16 limits in all. Each field that is set counts as one: a daily request
limit, a per-minute limit, or a dollar limit of a day, a week or a month, each for the group or for a person. A Budget with a group limit and a person
limit uses two.

Budgets are taken oldest first (by creation time), so a new Budget never takes the limits of an older one.
The opposite can happen: a limit that you add to an older Budget can push a newer Budget out. Look at the Budgets after
such a change. When more than 16 limits are configured already, removing or lowering an older Budget can also change
which newer Budget is enforced. A Budget whose
limits do not fit in what is left is **not enforced**. Calls of that group go through **without its limits**, so the group can
spend without a cap until you make room. Ambit tells admins in two places:

- The Budget's `Ready` condition is `False` with the reason `TooManyLimits` (`kubectl get budgets -o yaml`).
- The Overview's "Needs you" list shows "A budget is not enforced".

To fix it, remove limits from other Budgets (for example a per-minute limit that you do not need, or a person limit), so that
all the Budgets together use 16 limits or fewer. The Budget that was left out is enforced in the next pass. Budgets after it
that still fit are enforced.

## Models without a price

A model without a price cannot be counted, so it is **refused (403) to every group with a dollar limit**
(so is a Model whose name has a wildcard, such as `gpt-*`, because requests name the real model);
other groups can still use it. The Models page says which groups it is refused to. A price of `0` is a price:
a free in-house model can be priced at `0` and used. If several Models share one model name with different
prices, that name counts as having no price. If they differ only in the cached-input price, cache reads are counted at the input price; if only in the cache-write price, cache writes are counted at the highest of their prices.

## Prices

Admins edit a model's price on the model's page with **Edit price** (Direct mode saves it; GitOps mode opens a pull request). The
editor also **suggests** a price from [LiteLLM's model price list](https://github.com/BerriAI/litellm), which
nothing applies until an admin clicks **Use this price**. Self-hosted models (`spec.baseURL`) get no suggestion.

- **Built in:** each Ambit release carries a copy of the list (regenerated with `hack/prices.py`), so
  suggestions work without network access.
- **Mirror (optional):** set `prices.sourceURL` to an HTTPS copy of `model_prices_and_context_window.json`,
  for example in Artifactory, Nexus or an internal Git mirror. The console reads it at start and once a day;
  it follows no redirects, waits at most 20 seconds, reads at most 10 MiB, refuses compressed responses, and
  keeps the last good list if a read fails. Ambit does not restrict the console's outgoing traffic; if your
  cluster does, allow the mirror (the console honours `HTTPS_PROXY`).
- LiteLLM's list is MIT-licensed; its licence ships with the console (`/api/prices/licence`).
