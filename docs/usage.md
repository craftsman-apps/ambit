---
title: "Usage: requests, tokens and cost by day, model and person"
sidebar_label: Usage
description: "The Usage page and its API: requests, tokens, estimated cost and refusals by day, model, person, group, key and agent. Needs audit on (the default since 0.9.0)."
---

# Usage

The **Usage** page (**Evidence → Usage**, admins only) shows how the gateway was used: requests, tokens, estimated cost, refused calls and errors, by day, model, person, group, key, agent, entrance, MCP server and tool. It reads the audit trail in ClickHouse (`evidence.enabled: true`). Without it, the API says that the audit store did not answer.

This page describes the table behind the Usage page and the two API endpoints it uses. The page itself is described in the [console guide](console.md#the-usage-page). The **Recent use** sections of the [model page and the MCP server page](guides/console.md#the-model-page) read the two endpoints for the last 7 days (`period=7d`) with the `model` or `server` filter, so their calls equal the Audit total for the same filter and days.

## The summary table

The console keeps one table in ClickHouse, `ambit_calls_daily_v3`, and fills it with a materialized view each time the collector writes a block of records. One row holds the calls of one UTC day with the same kind, person, key, agent, entrance, declared platform, model, server, tool and outcome. The API reads this table, not every record of the period, so a 30-day answer reads thousands of rows, not millions.

| Column | Holds |
|---|---|
| `day`, `kind` | The UTC day, and `llm` (a model request), `mcp` (a tool call, `tools/call`) or `other` (a model-list call, or a request that is neither) |
| `email`, `subject`, `groups`, `identity`, `key_id`, `agent`, `platform_declared`, `ingress` | Who and how: the email and token subject of the caller, the groups as the gateway logged them (JSON text), `jwt`, `key` or `service account`, the key ID, the agent, the platform the agent declared (a statement of the agent, not a proof), `private` or `public` |
| `model`, `router`, `server`, `tool` | The model that answered (for a call that the gateway refused itself, the name that was asked for), the router the client asked for when it differs, the MCP server and the tool |
| `outcome` | `ok`, `refused`, `failed`, `would-refuse` or `other`. The classes are those of the [Audit](audit.md#api) filter `outcome` (`ok` is `allowed`; `other` is a served call of audit-only mode that is neither allowed nor would-refuse) |
| `calls`, `would_refuse`, `unknown_calls` | Counts. `unknown_calls` are model requests whose token counts are not known: they add no tokens and no cost here. Rows written before the console added this column have 0 |
| `input_tokens`, `output_tokens`, `cached_input_tokens`, `cache_write_input_tokens` | Token counts. Cached input tokens are the gateway's `gen_ai.usage.cache_read.input_tokens` and cache-write tokens its `gen_ai.usage.cache_creation.input_tokens` (agentgateway writes them on its own for every model request whose provider reports them); a column is 0 when the provider reports none |
| `duration_ms`, `lat_le_100`, `lat_le_500`, `lat_le_2000`, `lat_le_10000` | The sum of the request times in milliseconds, and how many requests took 100, 500, 2,000 and 10,000 ms or less (for medians and slow requests later) |

The table counts the same calls as the Audit page without its protocol messages, so for a whole-day period and any filter the Audit page also has, the **Usage requests and refused counts equal the Audit counts**. The one exception: records refused with the reason `mcp-version` or `event-stream` are in Audit and not in Usage ([why](audit.md#why-a-call-was-refused)). A test checks this against a ClickHouse for many filters. Differences you can see: the first day (see "Counted since"), a time of day inside the period (Usage counts whole UTC days), Audit's `identity` and `platform_declared` filters (Usage has none), and the email filter's link to a token subject, which Usage finds only from calls that it counts (Audit also finds it from protocol messages).

**The table holds personal data.** It stores each person's **email** and token subject and the **ID of the key** they used (the three older summary tables behind [Savings](savings.md) do not). It follows the retention of the raw records, `evidence.retention` (default `8760h`, one year), and not `evidence.summaryRetention`. The table expires whole UTC days: a row goes when its day is `evidence.retention` rounded up to whole days old, counted from midnight of that day. So a call can leave this table a few hours before or after it leaves `otel_logs`, which counts from the exact time of the call. It holds no prompt, no tool content and no error text. See [Compliance](compliance.md#where-the-evidence-is) and [Offboarding](offboarding.md#stored-usage-data-of-the-person) for how to delete one person's rows.

- **Counted since.** The view sees only records written after the console created it, and there is **no backfill** (a copy from `otel_logs` would count twice the records that the view also saw, because `otel_logs` has no insert time, and this table's view has no creation-time cutoff). The [Sessions](audit.md#where-sessions-are-stored) table has such a cutoff in its view, so it can copy the last 30 days once. The answers say `countedSince`, the day counting began. **That first day is partial**: it holds only the calls after the console created the view, so its figures can be lower than Audit's for the same day. Earlier days show no person, key, agent, tool or refusal figures. The console adds the `cache_write_input_tokens` column to a table of an older release when it starts; the rows from before have 0 there, so their cost does not change.
- **Missing table.** The console creates the table when it starts, and retries until the collector has created `otel_logs`. Until then `GET /api/usage/summary` answers with `"summary": false`, a note, and the old answer (LLM requests and tokens per group and day, as `GET /api/usage`). A CSV, a breakdown and any answer with a filter answer `503` (the old answer cannot be filtered).
- **ClickHouse rights.** The same as for [Savings](savings.md#where-the-numbers-are-stored): `CREATE TABLE`, `CREATE VIEW`, `ALTER` (including `ALTER DELETE`, `ALTER UPDATE` and `ALTER ADD COLUMN`), `INSERT`, `SELECT` in the database, and `SELECT` on `system.tables` and `system.columns`. The [Sessions](audit.md#sessions-experimental) tables (`ambit_steps_v1`, `ambit_steps_state_v1`) need the same rights: `ALTER DELETE` covers the `DROP PARTITION` and `DELETE` of the one-time copy and the deterministic `DELETE`s of an erasure, `ALTER UPDATE` is the person-row fill, and `INSERT` and `SELECT` cover `otel_logs` and the new tables (the salted tombstones go into `ambit_steps_state_v1` with `INSERT`), and `SELECT` on `system.processes` (the copy does not replace a day while a copy of an earlier run still runs; without the right the copy stops and retries). There are no temporary or Join-engine tables, so `DROP TABLE` is not needed for the fill or the erasure.
- **Cost.** Dollars are computed when the answer is made, at the current Model prices (`spec.price`), so a price change changes past days. The formula is the one of [spending limits](budgets.md#how-spending-is-counted): cached input tokens (cache reads) are priced at `spec.price.cachedInputPerMillionTokens` and cache-write tokens at `spec.price.cacheWriteInputPerMillionTokens` when the Model has them, and at the input price when it does not. Both are part of the input tokens: a record that counts more of them than input tokens is cut to its input tokens, so no amount is negative. A model without a price is never shown as `0`: its tokens are in `unpricedTokens` and the model is named in `unpricedModels`.

## API

Both endpoints are for admins and answer `200` with JSON, `400` for a wrong parameter, `502` when the audit store does not answer. They take the same period and filters.

| Parameter | Value |
|---|---|
| `period` | `24h`, `7d` or `30d` (default). The summary is per UTC day, so these are whole days ending today: `24h` is yesterday and today, `7d` the last seven days. Do not combine with `from` and `to` |
| `from`, `to` | `2026-12-03` or RFC 3339; the end is not included, as in Audit. A time inside a day counts that whole day (so a period with times is not the same period as in Audit). At most 1,100 days |
| `group` | A group name (`(no group)` for calls without one) |
| `email`, `model`, `server`, `tool`, `outcome`, `key`, `agent`, `platform_declared`, `identity`, `ingress` | As in [Audit](audit.md#api): the same names, values and checks. Give each filter once. A key is a **key ID**; a pasted key gives `400` and is not repeated |
| `format` | `csv` for the current table: the first line names the period, the filters and the counting start, then the header and the rows |

`model` also matches the router the client asked for. `email` also matches a refusal that the gateway logged with the token's subject but without the email, as Audit does.

### `GET /api/usage/summary`

Extra parameter: `compare=true` adds the previous period (the same number of days before `from`). The answer has:

| Field | Meaning |
|---|---|
| `summary` | `true`. `false` when the table does not exist yet (see above) |
| `from`, `to`, `days` | The days that were read (`to` is not included) |
| `countedSince` | The first UTC day the table counts. Days before it hold no figures |
| `filters` | The filters used, as text |
| `totals` | `requests`, `refused`, `failed`, `wouldRefuse`, `inputTokens`, `outputTokens`, `cachedInputTokens`, `callsWithoutCounts` (model requests whose token counts are not known; their tokens and cost are in no figure), `durationMs` (sum of the request times; the average is `durationMs / requests`), `unpricedTokens`, `cost` (US dollars; absent when no priced model was used) |
| `daily` | One entry for each day and `kind` (`llm`, `mcp`, `other`) with the same figures: the daily chart split by kind |
| `models` | One entry for each day and model (LLM requests only): the daily chart stacked by model |
| `unpricedModels` | Models with tokens and no price |
| `previous` | With `compare=true`: `from`, `to`, `totals`, `daily`, `models`, `unpricedModels` of the previous period |
| `costNote` | How cost is estimated |

`requests` counts every call, so it equals the Audit total for the same filter (without protocol messages). `refused` and `failed` count the calls of the Audit `outcome` classes of the same names; `outcome=allowed` and `outcome=would-refuse` filter the same way.

```sh
# The last 7 days, with the 7 days before them:
curl -s -b "$COOKIES" "$CONSOLE/api/usage/summary?period=7d&compare=true"

# Refused calls of one person in December, as CSV:
curl -s -b "$COOKIES" "$CONSOLE/api/usage/summary?from=2026-12-01&to=2026-12-08&email=person@example.com&outcome=refused&format=csv"
```

### `GET /api/usage/breakdown`

Extra parameters: `by` (required) is `model`, `person`, `group`, `key`, `agent`, `ingress`, `server` or `tool`; `top` is how many rows to keep, 1 to 100 (default 10).

The answer has `by`, `from`, `to`, `countedSince`, `filters`, `top`, `names` (how many names exist), and `rows`: the top rows by requests, then one row with `"other": true` that sums the rest. Each row has `name` and the figures of `totals` above. A `tool` row also has `server`. A `model` row has `priced` (`false` for a model without a price). The name of a `person` row is the email, or the token subject when there was no email; it is empty for a call with no person, such as a request with a wrong key. A person in two groups counts in both `group` rows, so group rows can add up to more than the total. `by=model`, `key`, `agent`, `server` and `tool` leave out calls with no value.

```sh
curl -s -b "$COOKIES" "$CONSOLE/api/usage/breakdown?by=tool&period=30d&top=5"
```

## Tool health and Most refused (Sessions page cards)

The two cards at the top of the [Sessions page](console.md#tool-health-and-most-refused) use two admin-only endpoints. In plain words: **Tool health** says which tools fail or are slow and how many people that hit; **Most refused** says which tool or model people were refused most, and why.

**How the numbers are made.**

- **Tool health reads the summary table above**, so its calls and failed counts equal the Usage counts of the same days and the same filters (`GET /api/usage/breakdown?by=tool`). A test checks this for many filters.
- **Periods are whole UTC days**, as in Usage. `24h` is yesterday and today, `7d` the last seven days, and `to` is not included. The default is `7d`; the longest is 30 days. Because a row of the Sessions list is a rolling time, a card row opens the list with the same days as `from` and `to` (`2026-12-04` to `2026-12-11`), so the list counts the same days as the card.
- **Shares** are the count divided by all calls of the tool in the period, with every outcome in the divisor. A tool with fewer than 20 calls is shown as "2 of 7", not as a percentage, because 1 of 3 says little.
- **Over 2 s** is a call that took **more than** 2,000 ms; a call of exactly 2,000 ms is not over. **Over 10 s** is the same for 10,000 ms. The table keeps a count of calls up to each limit, so these are exact. They are the time the gateway measured for the whole call.
- **People affected** is the number of different people with **at least one failed call** of the tool in the period. It is counted by the email of the call, else by its token subject (`if(email != '', email, subject)`), whatever agent made the call; a call with neither an email nor a subject is not counted. The subject can be the agent's own identity when the agent signs in with its own token without an email; such an agent counts as one person. A key call has no token subject (the collector clears `jwt.sub` on every request that presents a key). This is the same rule as **People** of Most refused and as the `person` grouping of the Usage breakdown, so both cards give the same person the same answer. A refused call does not count: a refusal is the gateway's answer, not a failure of the tool. The card says this in the tooltip of the number.
- **A tool is listed when it has at least one failed call or at least one call over 2 s.** The list is sorted by failed calls, then by calls over 2 s, then by calls. A tool with no calls in the period is not listed. A tool with only slow calls is listed with 0 failed.
- **Most refused reads the Sessions table** (`ambit_steps_v1`). A row is one target (a tool of a server, or a model) and one **reason**. The reason is the refusal code the gateway logged (`ambit.refusal`); when there is none, `budget-limit` for a budget stop, `prompt-guard` for a prompt the guard rejected, and empty otherwise (shown as "No reason was recorded"). **People** are the people with a refused call on the row, by the same rule as **People affected** of Tool health: the email, else the token subject (`if(email != '', email, subject)`), whatever agent made the call; the subject comes from the `subject` column of the Sessions table (new in 0.9.0, filled by the view for new calls; an older person row with no email gets `subject = actor` in place at each start, while an older agent row keeps an empty `subject` and counts by its email only). **Sessions** are the sessions of the Sessions list (grouped by agent run) that hold such a refused call, cut with the same rule as the list, so a row opens a list with the same session count.
- The key filter takes a **key ID** only. A key is never accepted and never repeated in an answer or an address.

Both endpoints answer `200`, `400` for a wrong parameter, `403` for anyone who is not an admin, `401` without sign-in, `503` while the table does not exist yet, and `502` when the audit store does not answer.

| Endpoint | Parameters | Answer |
|---|---|---|
| `GET /api/sessions/tool-health` | `period` (`24h`, `7d` default, `30d`) or `from` and `to` (at most 30 days); `top` (1 to 100, default 10); the same filters as the table above (`group`, `email`, `model`, `server`, `tool`, `key`, `agent`, `platform_declared`, `identity`, `ingress`; not `outcome`, which answers `400`, because every share is of all calls of the tool) | `from`, `to`, `days`, `countedSince`, `filters`, `top`, `totals` (`tools` with calls, `calls`, `failed`) and `tools`: each with `server`, `tool`, `calls`, `failed`, `refused`, `over2s`, `over10s`, `peopleAffected`, `failedShare`, `refusedShare`, `over2sShare`, `over10sShare` and `address` (the Sessions page of the failed calls of this tool, or of all its calls when none failed) |
| `GET /api/sessions/most-refused` | `period` or `from` and `to` (as above); `top` (1 to 100, default 10). It takes **no filter**: any other parameter answers `400` | `from`, `to`, `days`, `since`, `filling` (`true` while the [one-time copy](audit.md#where-sessions-are-stored) of older calls runs), `top`, `refused` (the refused calls of all rows, that is the refused calls that name a model, or a server and a tool) and `rows`: each with `target` (`tool` or `model`), `server`, `tool`, `model`, `reason`, `refused`, `people`, `sessions` and `address` |

```sh
curl -s -b "$COOKIES" "$CONSOLE/api/sessions/tool-health?period=7d&top=5"
curl -s -b "$COOKIES" "$CONSOLE/api/sessions/most-refused?from=2026-12-01&to=2026-12-08"
```

**Not in 0.8.0.** The **Tool health table on each MCP server page** is not built. It comes in a 0.8.x patch. Until then, the card on the Sessions page can be narrowed to one server with the `server` filter of the endpoint.

## `GET /api/usage` is deprecated

`GET /api/usage` (requests, tokens and cost per group and day, LLM only) is **deprecated since 0.7.0** and is removed in the release after. Use `GET /api/usage/summary` and `GET /api/usage/breakdown?by=group`. Until then the answer is unchanged, and it carries the headers `Deprecation: true` and `Link: </api/usage/summary>; rel="successor-version"`.

## Disk size

The summary table is small (about 3 bytes for each call). All the audit data together takes about 256 bytes for each call, and the default ClickHouse volume of 10 Gi fits one year only up to about 75,000 calls a day (with the recommended 1.5 times headroom). See the [sizing table](install.md#clickhouse-disk-size) and [`ambit check`](cli.md#ambit-check) (H9).

## Cost of the queries

The pull request that added the table records the measured rows, bytes and time of the new queries, against the same answer from `otel_logs`, for a seeded 30-day data set (`TestQueryCost`, `AMBIT_SAVINGS_BENCH=1`).
