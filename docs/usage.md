---
title: "Usage: requests, tokens and cost by day, model and person"
sidebar_label: Usage
description: "The Usage page and its API: requests, tokens, estimated cost and refusals by day, model, person, group, key and agent. Needs audit on (off by default)."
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
| `calls`, `would_refuse` | Counts |
| `input_tokens`, `output_tokens`, `cached_input_tokens` | Token counts. Cached input tokens are the gateway's `gen_ai.usage.cache_read.input_tokens` (agentgateway v1.7.0 writes it on its own for every model request whose provider reports cache reads); the column is 0 when the provider reports none |
| `duration_ms`, `lat_le_100`, `lat_le_500`, `lat_le_2000`, `lat_le_10000` | The sum of the request times in milliseconds, and how many requests took 100, 500, 2,000 and 10,000 ms or less (for medians and slow requests later) |

The table counts the same calls as the Audit page without its protocol messages, so for a whole-day period and any filter the Audit page also has, the **Usage requests and refused counts equal the Audit counts**. A test checks this against a ClickHouse for many filters. Differences you can see: the first day (see "Counted since"), a time of day inside the period (Usage counts whole UTC days), Audit's `identity` and `platform_declared` filters (Usage has none), and the email filter's link to a token subject, which Usage finds only from calls that it counts (Audit also finds it from protocol messages).

**The table holds personal data.** It stores each person's **email** and token subject and the **ID of the key** they used (the three older summary tables behind [Savings](savings.md) do not). It follows the retention of the raw records, `evidence.retention` (default `8760h`, one year), and not `evidence.summaryRetention`. The table expires whole UTC days: a row goes when its day is `evidence.retention` rounded up to whole days old, counted from midnight of that day. So a call can leave this table a few hours before or after it leaves `otel_logs`, which counts from the exact time of the call. It holds no prompt, no tool content and no error text. See [Compliance](compliance.md#where-the-evidence-is) and [Offboarding](offboarding.md#stored-usage-data-of-the-person) for how to delete one person's rows.

- **Counted since.** The view sees only records written after the console created it, and there is **no backfill** (a copy from `otel_logs` would count twice the records that the view also saw, because `otel_logs` has no insert time, and this table's view has no creation-time cutoff). The [Sessions](audit.md#where-sessions-are-stored) table has such a cutoff in its view, so it can copy the last 30 days once. The answers say `countedSince`, the day counting began. **That first day is partial**: it holds only the calls after the console created the view, so its figures can be lower than Audit's for the same day. Earlier days show no person, key, agent, tool or refusal figures. A new column would need a new table (`v3`) that starts empty, so the columns above are fixed.
- **Missing table.** The console creates the table when it starts, and retries until the collector has created `otel_logs`. Until then `GET /api/usage/summary` answers with `"summary": false`, a note, and the old answer (LLM requests and tokens per group and day, as `GET /api/usage`). A CSV, a breakdown and any answer with a filter answer `503` (the old answer cannot be filtered).
- **ClickHouse rights.** The same as for [Savings](savings.md#where-the-numbers-are-stored): `CREATE TABLE`, `CREATE VIEW`, `ALTER`, `INSERT`, `SELECT` in the database, and `SELECT` on `system.tables`. The [Sessions](audit.md#sessions-experimental) tables (`ambit_steps_v1`, `ambit_steps_state_v1`) need the same rights: `ALTER` covers the `DROP PARTITION` and `DELETE` of the one-time copy, and `INSERT` and `SELECT` on `otel_logs` and the new tables, and `SELECT` on `system.processes` (the copy does not replace a day while a copy of an earlier run still runs; without the right the copy stops and retries).
- **Cost.** Dollars are computed when the answer is made, at the current Model prices (`spec.price`), so a price change changes past days. Cached input tokens are priced at `spec.price.cachedInputPerMillionTokens` when the Model has it, and at the input price when it does not (then the estimate is high for a prompt that is mostly cached). Cached tokens are part of the input tokens: a record that counts more cached tokens than input tokens is stored with its input tokens as the cached tokens, so all its input tokens are priced at the cached price and no amount is negative. A model without a price is never shown as `0`: its tokens are in `unpricedTokens` and the model is named in `unpricedModels`.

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
| `totals` | `requests`, `refused`, `failed`, `wouldRefuse`, `inputTokens`, `outputTokens`, `cachedInputTokens`, `durationMs` (sum of the request times; the average is `durationMs / requests`), `unpricedTokens`, `cost` (US dollars; absent when no priced model was used) |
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

## `GET /api/usage` is deprecated

`GET /api/usage` (requests, tokens and cost per group and day, LLM only) is **deprecated since 0.7.0** and is removed in the release after. Use `GET /api/usage/summary` and `GET /api/usage/breakdown?by=group`. Until then the answer is unchanged, and it carries the headers `Deprecation: true` and `Link: </api/usage/summary>; rel="successor-version"`.

## Disk size

The summary table is small (about 3 bytes for each call). All the audit data together takes about 256 bytes for each call, and the default ClickHouse volume of 10 Gi fits one year only up to about 75,000 calls a day (with the recommended 1.5 times headroom). See the [sizing table](install.md#clickhouse-disk-size) and [`ambit check`](cli.md#ambit-check) (H9).

## Cost of the queries

The pull request that added the table records the measured rows, bytes and time of the new queries, against the same answer from `otel_logs`, for a seeded 30-day data set (`TestQueryCost`, `AMBIT_SAVINGS_BENCH=1`).
