---
title: "Performance: time the gateway adds to model and tool calls"
sidebar_label: Performance
description: How much time the Ambit gateway adds to a model call and to an MCP tool call, measured on one reference machine, and how to repeat the measurement.
---

# Performance

This page shows how much time the Ambit gateway adds to one request. The numbers come from one laptop with a local kind cluster, the **reference environment** below. They are reference numbers on one machine, not a guarantee: your cluster, your network and your provider decide the time a person waits. Repeat the measurement on your own cluster with `test/bench.sh` (see [Repeat the measurement](#repeat-the-measurement)).

## Results

Measured on 2026-11-25 on main at `feb597b` (after pull request #315) plus the two changes of pull request #389 (the benchmark script), in the [reference environment](#reference-environment). The first measurement, on 2026-11-10 at commit `d5e432c` (main after pull request #271), gave the same picture; the differences between the two are listed under Repeatability.

**These are reference numbers on one machine, not a guarantee.**

In plain words: at 10 requests per second (100 ms apart) the gateway added about 1.3 ms at the median (p50) to a model call with a personal API key. With a company token the added time was below what this method can measure (under 1.4 ms). At 50 and 100 requests per second the added p50 of a model call was smaller than the difference between two runs of the same direct request, so this method cannot measure it (the p95 of the company token was 0.8 and 0.4 ms). An MCP tool call through the guard added 1.5 to 4.0 ms at p50, and 1.5 to 3.8 ms with compression on.

Added time in milliseconds: the median of 3 runs of the case, minus the median of 3 runs of its direct baseline at the same rate. **Below noise (< X)** means the added time was smaller than X, the larger spread (highest minus lowest run) of the case and of its direct baseline in that cell; the method cannot tell such a time from 0, and it is not 0.

| Case | Rate (req/s) | Added p50 | Added p95 | Added p99 |
|---|---|---|---|---|
| llm-jwt | 10 | below noise (< 1.4) | below noise (< 2.3) | below noise (< 42.9) |
| llm-jwt | 50 | below noise (< 0.6) | 0.8 | below noise (< 1.0) |
| llm-jwt | 100 | below noise (< 0.5) | 0.4 | below noise (< 1.3) |
| llm-key | 10 | 1.3 | below noise (< 2.3) | below noise (< 42.9) |
| llm-key | 50 | below noise (< 0.6) | below noise (< 0.7) | below noise (< 1.0) |
| llm-key | 100 | below noise (< 0.6) | below noise (< 0.3) | below noise (< 0.8) |
| mcp-mask | 10 | 4.0 | 4.9 | 5.8 |
| mcp-mask | 50 | 2.2 | 3.0 | 3.1 |
| mcp-mask | 100 | 1.5 | 1.8 | 2.1 |
| mcp-compress | 10 | 3.8 | 5.2 | 6.8 |
| mcp-compress | 50 | 2.3 | 3.1 | 3.3 |
| mcp-compress | 100 | 1.5 | 1.8 | 2.2 |

All measurements, in milliseconds; the median of 3 runs, with the lowest and highest run in brackets:

| Case | Rate (req/s) | p50 | p95 | p99 | Throughput (req/s) | Errors |
|---|---|---|---|---|---|---|
| llm-direct | 10 | 3.9 [3.6-4.7] | 7.4 [7.2-9.5] | 11.3 [8.2-51.1] | 10.0 | 0 |
| llm-direct | 50 | 3.3 [2.9-3.5] | 5.6 [5.0-5.7] | 7.4 [6.9-7.9] | 50.0 | 0 |
| llm-direct | 100 | 2.6 [2.3-2.7] | 4.5 [4.3-4.6] | 6.4 [5.9-6.6] | 99.9 | 0 |
| llm-jwt | 10 | 5.0 [4.5-5.9] | 9.0 [8.9-9.9] | 11.8 [10.8-11.9] | 10.0 | 0 |
| llm-jwt | 50 | 3.9 [3.6-3.9] | 6.4 [6.1-6.7] | 7.8 [7.7-8.4] | 50.0 | 0 |
| llm-jwt | 100 | 3.0 [2.6-3.1] | 4.9 [4.8-5.0] | 5.8 [5.8-7.1] | 100.0 | 0 |
| llm-key | 10 | 5.2 [5.1-5.6] | 9.3 [9.1-9.3] | 11.0 [10.8-11.0] | 10.0 | 0 |
| llm-key | 50 | 3.6 [3.4-3.9] | 6.2 [6.0-6.3] | 7.7 [7.7-7.7] | 50.0 | 0 |
| llm-key | 100 | 2.6 [2.4-3.0] | 4.6 [4.4-4.7] | 5.6 [5.4-5.7] | 99.9 | 0 |
| mcp-direct | 10 | 2.8 [2.5-2.9] | 5.6 [5.6-6.1] | 7.1 [7.0-8.3] | 10.0 | 0 |
| mcp-direct | 50 | 2.3 [2.1-2.4] | 5.0 [4.8-5.1] | 6.7 [6.4-7.0] | 50.0 | 0 |
| mcp-direct | 100 | 2.0 [1.7-2.3] | 4.6 [4.1-4.8] | 6.2 [5.9-6.3] | 100.0 | 0 |
| mcp-mask | 10 | 6.8 [6.5-6.8] | 10.5 [10.4-10.9] | 12.9 [12.9-13.1] | 10.0 | 0 |
| mcp-mask | 50 | 4.5 [4.4-4.8] | 8.0 [7.8-8.0] | 9.8 [9.7-9.9] | 50.0 | 0 |
| mcp-mask | 100 | 3.5 [3.4-3.5] | 6.4 [6.3-6.4] | 8.3 [8.2-8.5] | 100.0 | 0 |
| mcp-compress | 10 | 6.6 [5.5-6.9] | 10.8 [10.1-11.3] | 13.9 [12.4-15.9] | 10.0 | 0 |
| mcp-compress | 50 | 4.6 [4.1-4.7] | 8.1 [7.5-8.2] | 10.0 [9.4-10.5] | 50.0 | 0 |
| mcp-compress | 100 | 3.5 [3.4-3.5] | 6.4 [6.4-6.7] | 8.4 [8.4-9.4] | 100.0 | 0 |

How to read the tables:

- **Every case is faster at 100 requests per second than at 10, the direct cases too**, and so the added time is also smaller at the higher rates. The cause was not measured. Because the direct requests, which do not pass Ambit, slow down in the same way, the likely cause is the test machine and not Ambit: with 100 ms between requests the CPUs of the Docker virtual machine can go idle, and connections between the parts are less often in use. This is a guess, not a result.
- **Masking and compression together was not slower than masking alone.** At 10 req/s the added p50 (3.8 and 4.0 ms) differ by less than the spread of the runs: the runs of `mcp-mask` lay between 6.5 and 6.8 ms, the runs of `mcp-compress` between 5.5 and 6.9 ms. At 50 and 100 req/s the two were 0.1 and 0 ms apart. So the difference is within the run-to-run spread; it does not show that compression makes a call faster.
- **p99 is the value that 1 request in 100 exceeds.** In one run of 600 requests (10 req/s) it rests on 6 requests, so one pause of the laptop moves it, as in the run of 51.1 ms in `llm-direct` at 10 req/s.
- Every measured request got HTTP 200: 0 errors in the 54 runs, and the gateway answered at the rate it was sent (Throughput). The sender checks the HTTP status only; one tool call of each MCP session is checked for a result before the run starts.

Repeatability: this run and the first one (2026-11-10, commit `d5e432c`) were made on the same machine with the same method. The p50 of every cell was within 1.0 ms of the first run (the largest: `mcp-compress` at 10 req/s, 6.6 ms against 5.6 ms), and within 22 % in relative terms. The added p50 of the MCP cases agree within 0.7 ms (for example `mcp-mask` at 10 req/s: 4.0 ms against 4.3 ms). For the model cases at 10 req/s the personal key gave 1.3 ms in both runs, and the company token gave 1.4 ms in the first run and was below noise (under 1.4 ms) in this one; the other model cells are below noise in both runs.

On 2026-11-10, in a first full run that was not published, one run (`mcp-mask` at 50 req/s) lost all 3,000 requests, and the logs did not show why. The cause (found 2026-11-25, issue #274) was in the test script, not in Ambit: `kubectl exec -i ... cat > file`, which copies the access token into the sender pod, delivers an empty file about once in 75 times (4 of 300 copies in a test for pull request #389). The run of 2026-11-10 recorded no status codes, so the cause cannot be proven for that one run; the symptoms are the same (no answer at all, and in the test 403 and no session id). With no token the gateway answered 403 to the MCP `initialize`, no session was opened, and every call of the run failed the same way. The same token works from outside the pod. `test/bench.sh` now checks the size of every file it copies into the pod with `put` and copies again, and `test/load` prints why requests failed. In this run the check repeated one copy (the log says so), and no request of the 54 runs failed. The numbers published on 2026-11-10 came from a second full run, in which no request failed, so they were not affected.

## Release numbers on a GitHub-hosted runner

The tables above come from one laptop and stay as they are: they are reference numbers for that machine. The workflow
`release-proof.yml` also measures a release on a kind cluster on a GitHub-hosted runner, together with the **previous release on
the same cluster**. These numbers are **measured on a GitHub-hosted runner**. The workflow installs the previous release from its
published charts and image on a kind cluster, waits until every pod is Ready and then a fixed 60 seconds, and runs `test/bench.sh`.
Then it upgrades the same cluster to the release candidate with `ambit upgrade`, waits the same way, and runs `test/bench.sh` again
with the same settings. Only after both benches does the candidate run the other checks (Pod Security, `test/contracts.sh`, the
breaking-point and restart tests). Both versions run in one job, on one runner and one cluster, one right after the other, with the same settings and the same
settle step, so a difference between them is not a difference between two computers or two clusters. One difference cannot be
removed: the candidate is measured second, on a cluster that already holds the audit records that the first bench left. The direct
baselines show whether that mattered, and the comparison is shown only when they agree (below).
(Before 0.9.0 the candidate was measured on a second cluster, after the upgrade and the other checks;
its direct baselines were 2.4 to 4 times worse at the 99th percentile, so the comparison was not fair.)

**What is recorded about the noise.** Every run records how late the sender was (`test/load` measures from the time a request was
scheduled, so a sender that is late adds its lateness to the request: the median and the 99th percentile of the lateness, in
`runs.tsv`), and the CPU use of the node (sampled every 10 seconds; the mean and the highest value for each run in `runs.tsv`, all
samples in `node-cpu.log`). Both are in the artifact.

**When the comparison is not shown.** Each case is measured together with a direct baseline: the same requests without Ambit (the
mock model or the test MCP server). Ambit is not in that path, so if a direct baseline is not the same in the two measurements, the
cluster was not in the same state, and the added times cannot be compared. The Ambit Proven report therefore shows the comparison of
a baseline at a rate only when the two releases agree on it: the median is at most 10 % apart (or 0.2 ms) and the 99th percentile
at most 25 % apart (or 0.5 ms). Otherwise the report says that the two measurements are not comparable in this run and shows the
direct numbers of both releases. A 99th percentile is shown only when the sender was late by at most 2 ms at its own 99th percentile
(in both cells it is made from; the sender's own floor is about 1.1 ms); otherwise only the median is shown. The numbers of this release alone (the added time of each case)
are always shown. The limits come from the five release runs made before the change: the direct baselines of the two releases
differed by 1.1 to 1.5 times at the median and by 2.4 to 4.6 times at the 99th percentile in all 20 pairs, while the three runs of
one cell differ by 6 % at the median and 15 % at the 99th percentile (the middle value over 40 cells).

The settings are `RATES` `10 50` (requests per second), `RUNS` `3`, `DURATION` `40s` and `WARMUP` `10s`, so each cell is the median of
three runs of 30 measured seconds. This is shorter than the laptop run (`10 50 100`, 70 s) so that the whole release run, with the
load and reliability tests below, takes about 3.5 hours. The result is in the artifact `ambit-proven-<commit>` of the run:
`summary.json` has the median p50, p95 and p99 of every case and rate for both versions and the difference of the medians (p50), and
`runner.json` has the runner label (`ubuntu-latest`), the runner image and its version, the CPU model and count, the memory, and the
kind and Kubernetes versions. A GitHub-hosted runner is a shared virtual machine: compare the two versions of one run with each
other (when the report says they are comparable), and do not compare a runner number with a laptop number or with the runner number of another release run.

## Load and reliability tests (Ambit Proven run)

The latency numbers above come from one laptop and are reference numbers. The Ambit Proven run measures three more things on a GitHub-hosted runner, with the candidate installed on a kind cluster as for a company install (audit trail on, budgets, guard): the breaking point under load, restarts under load with the lost audit records counted, and a rollback to the previous release. These release numbers are **measured on a GitHub-hosted runner**; each JSON file records the machine it ran on (CPU model and cores, memory, kind and Kubernetes versions) under `machine`. All three files have the common top-level fields `suite`, `pass`, `reason` (one line when `pass` is false), `previous` and `candidate` (the versions, where they apply), `settings` (the effective values after env overrides), `machine`, `started` and `finished`. The release run runs `test/stress.sh`, then `test/restarts.sh`, then `test/rollback.sh` (after the candidate cluster is deleted, on a fresh cluster) and collects `stress.json`, `restarts.json` and `rollback.json` from `OUT`. An Ambit Proven report joins these files (`ambit-proven-<version>.json`, attached to the release, and the page `/proven/<version>` on the website); the numbers of a release are in its report, not among the laptop numbers above. Each script exits 0 when it ran and wrote its JSON, also when `pass` is false; the JSON carries the verdict.

### Breaking point (`test/stress.sh`)

The suite runs on the candidate install with the chart defaults (audit on; `evidence.enabled` true) and sends open-loop load from a pod in the cluster at a rate that doubles from `START_RATE` (50 requests per second), separately on `llm-key` (chat completions through the gateway with a personal key) and `mcp-mask` (a `tools/call` of `crm_get_rows` through the gateway and the guard, masking on). Each step runs `DURATION` (20 s) after `WARMUP` (5 s). **Rule:** a valid step fails when the error rate (`errors/offered`, where `offered` counts the requests actually dispatched) is over `ERROR_RATE_PCT` (1 %) or p99 is over `P99_LIMIT_MS` (1000 ms); the path stops at its first failed step. A step whose sender could not sustain the requested rate (`sender.sustained` false: skipped ticks at `MAX_IN_FLIGHT` (2048), or the largest scheduling lag was over 1 s) is an **invalid measurement**, not a breaking point: the rate is retried up to `SENDER_ATTEMPTS` (3) times and every attempt is recorded with its `attempt`, `outcome` (`passed`, `failed` or `invalid`) and `valid_measurement`; if every attempt is invalid the path's `measurement_valid` is false, its `breaking_point.known` is false and `pass` is false. `stress.json` records every step (planned/offered/skipped/dispatched/achieved rate and scheduling lag under `sender`, offered, skipped, completed, errors, error rate, p50/p95/p99, status counts, `passed`, `fail_reasons`, `invalid_reasons`, the watched pod statistics) and per path `last_passed_rate`, `first_failed_rate`, `measurement_valid`, `invalid_steps` and `breaking_point` with the pod that limited the failing step: the first rule that applies is an OOMKilled or restarted pod among gateway, guard, collector, ClickHouse, console and controller, then a pod at 80 % or more of a memory or CPU limit, then the pod with the highest CPU peak, then the highest memory peak (`limiting_pod`, with its reason and numbers; never assigned to an invalid sender-limited step). Pod CPU and memory come from `kubectl top` samples every `SAMPLE_SECONDS` (2 s; the suite installs or needs metrics-server) and pod snapshots before and after the step. The sender catches up missed ticks when the node is busy, records the scheduling lag and measures latency from the scheduled tick to the first byte, so a delayed dispatch shows in p99; requests that arrive while `MAX_IN_FLIGHT` are in flight are skipped (counted separately in `skipped` and `sender.skipped`, not dispatched, not status `"0"` and not an error). It closes its TCP connections with RST (`-short-close`), so TIME_WAIT sockets do not use up the pod's ephemeral ports when the mock model server (HTTP/1.0) closes each connection. Requests use `REQUEST_TIMEOUT` (15 s), and an MCP answer with a JSON-RPC error or a tool result whose `isError` is true is an error even over HTTP 200. `pass` is true when both release paths (`llm-key` and `mcp-mask`, or the paths in `PATHS`) have a valid failed step before `MAX_RATE` (3200); invalid sender measurements fail the suite. Settings are the environment variables above plus `SENDER_ATTEMPTS`, `PATHS`, `REQUEST_TIMEOUT`, `MAX_IN_FLIGHT`, `CANDIDATE_IMAGE` and `OUT`; all can be overridden by environment. `NS` must be `ambit-system` (the test manifests name it), and the script checks that its kubeconfig names a local kind cluster before any change; the old `stress.json` is removed before validation.

### Restarts under load (`test/restarts.sh`)

**What the suite runs.** On the candidate install with the chart defaults (audit on, two collectors) it sends steady load from a pod in the cluster: `llm-key` at `RATE` (25) requests per second and `mcp-mask` at `RATE` requests per second (50 in total), with `MAX_IN_FLIGHT` (512) and `REQUEST_TIMEOUT` (10 s). A quiet run (`QUIET`, 20 s, no pod stopped) checks the counter itself: its dispatched calls must equal the distinct records stored and the rows stored, with no lost or duplicate record and a confirmed count (`pass` is false otherwise). Then, one at a time, it runs the stops in `STOPS` (default `gateway guard collector clickhouse clickhouse:12m collector+clickhouse console controller kill:gateway kill:collector`):

| Stop | What happens |
|---|---|
| `gateway`, `guard`, `collector`, `console`, `controller` | the pod is deleted with `kubectl delete pod` (normal grace time, a planned stop) |
| `clickhouse` | the `ambit-clickhouse-0` StatefulSet pod is deleted (normal grace time, a planned stop) |
| `clickhouse:12m` | the ClickHouse StatefulSet is scaled to 0, stays down for 12 minutes under the full load, and is scaled back to 1 (a planned stop). During the outage the MCP token is refreshed every `JWT_REFRESH_SECONDS` (60 s; tokens live 5 minutes) and `/tmp/jwt` in the sender pod is replaced, because the load tool reads it for every request. The row's `away_seconds` must be at least the 720 s the stop asks for (`away_seconds_expected`) |
| `collector+clickhouse` | `kubectl rollout restart` of the collector Deployment and the ClickHouse StatefulSet at the same time, then both roll out and become Ready (a planned stop) |
| `kill:gateway`, `kill:collector` | the first container of the selected pod is killed with SIGKILL through `crictl` on the node of that pod (as step 12 does; a kill) |

Around each stop it sends load for `BEFORE` (15 s), performs the stop, waits until a Ready pod serves again (`ready_after_seconds`), waits `SETTLE` (5 s), and sends load again for `AFTER` (30 s) after a fresh MCP session. `clickhouse:12m` adds the 12 minutes it holds ClickHouse down, plus the normal before/ready/settle/after time (about 13 minutes more than a stop that comes back at once, from the settings; the suite reports `away_seconds` as measured). Waiting for the audit-gap, matched-hash and console results to settle (below) adds at least `EXTRAS_STABLE` (60 s) per window, about 10 minutes for the default list. The Ambit Proven release run (`release-proof.yml`) runs the suite with the default `STOPS`, so it runs `clickhouse:12m`. A pull-request CI job that runs this suite should leave `clickhouse:12m` out by setting `STOPS` to the list without it; the pull-request CI on `main` does not run this suite. **This suite does not measure an upgrade from a previous release:** the rollout restart changes no image or configuration. The upgrade audit of `test/rollback.sh` (below) measures the upgrade from the previous release under load and requires 0 lost records.

**What is counted.** Every measured request carries its own session header value `<run_id>-<tag>-<n>` in `x-claude-code-session-id`; the gateway stores the first 16 hex characters of its SHA-256 in `ambit.session.client`. The load tool writes three fields for each request it actually dispatched to a sessions file (`-sessions-file`): the hash **and the dispatch time** (RFC 3339 UTC, milliseconds) **and the result**, the HTTP status or `0` when no HTTP answer arrived (for example connection refused or reset while a killed gateway or collector restarts). A request with result `0` never reached a gateway and is not a lost record: it is counted in `not_connected_requests` and, when it has no row, in `not_connected_without_record`; `lost_records` = `missing_records` minus those. Skipped ticks at `MAX_IN_FLIGHT` are reported separately as `calls_skipped`, are not dispatched and are not missing records. A window's records are the call records (no `ambit.kind`) joined per hash to the set of dispatched session hashes over a **wider time window**: `MATCH_WINDOW_PAD_SECONDS` (600 s) on both sides of the host-clock window, because record times use the cluster clock and the session hashes are unique per window. Rows with any other session hash are reported as `unrelated_session_rows` and ignored, never counted as our records. The hash list is split into blocks of at most 4,000 hashes and the statements are sent to `clickhouse-client --multiquery` on stdin (no hash is in a command argument and no statement comes near Linux's 128 KiB argument limit or ClickHouse's `max_query_size` of 256 KiB); 36,000 hashes (720 s at 50/s) fit and their block rows are added up. ClickHouse returns matched rows, matched distinct hashes, duplicate rows/hashes (a hash with more than one row), unrelated rows and missing hashes (dispatched hashes without a row), and the suite reports `calls_sent` (dispatched), `calls_skipped`, `answered`, `not_answered`, `statuses` (each HTTP code, or `"0"` for a transport error or timeout of a dispatched request), `dispatched_session_hashes`, `records_stored` (matched rows), `records_distinct`, `missing_records`, `duplicate_records`, `duplicate_hashes`, `lost_records`, `not_connected_requests`, `not_connected_without_record`, `extra_distinct_records`, `lost_answered_records`, `unrelated_session_rows`, `count_confirmed`, `exporter_drained`, `query_errors`, `metrics_errors`, `load_errors`, `hash_errors` and `incomplete_count`. A ClickHouse query error or a missing collector metric is never counted as zero: it is counted; the count is confirmed only after the collector's internal metrics (`:8888/metrics`) show the clickhouse exporter queue (`otelcol_exporter_queue_size`) and in-flight requests including retry backoff (`otelcol_exporter_in_flight_requests`) are 0 **on every collector pod** and the matched counts stay unchanged for `DRAIN_STABLE` (35 s), bounded by `DRAIN_TIMEOUT` (120 s). A confirmed count without numbers for matched rows/distinct is not a count: it fails as unconfirmed. When the deadline is reached the count is marked incomplete (`count_confirmed` false) and `pass` is false. Every stop also needs successful calls on both paths (`llm-key` and `mcp-mask`: completed > 0, no `401` answers).

**Audit-gap, matched-hash and console results wait.** After the gateway count is confirmed, `ap9_wait_extras` polls the audit-gap records overlapping the window, the distinct matched hashes of the window and (for a console stop) the console refusal record count until all three are unchanged for `EXTRAS_STABLE` (60 s: the console sends a gap record again only after 60 s, so one read could make a planned stop pass or a kill fail by chance), bounded by `EXTRAS_TIMEOUT` (default `DRAIN_TIMEOUT + 60`, 180 s). This is on top of the drain time of the count wait. A query error or a result that does not settle by the deadline is written as an error, never as zero, and fails the suite.

**Planned stops.** For a planned stop `lost_records` must be 0 and the count must be confirmed, else `pass` is false. This holds for `gateway`, `guard`, `collector`, `clickhouse`, `clickhouse:12m`, `collector+clickhouse`, `console` and `controller`: **with the conditions of this test** (chart defaults with two collectors, the steady `RATE` load, the senders and collectors of the tested version, ClickHouse back after 12 minutes) a planned stop loses no gateway audit record, and the suite fails if one is missing. Each stop row of the JSON has `planned` true or false. A **planned stop must give no audit-gap record** and the suite fails on any such record, with one exception: at `collector+clickhouse` a record with `ambit.gap.reason = 'store-away'` is allowed (Ambit writes it when a collector ends while ClickHouse is not ready, also on a clean stop); any other reason fails, lost records must still be 0, and the number of allowed records is in the row as `store_away_gap_records` and in `totals.store_away_gap_records`. This is a statement about this measurement, not a promise for every cluster: a crash can lose the last seconds, and a sender drops records under memory pressure, a full queue or a refused token (`docs/audit.md`).

**Duplicates in a planned stop.** `ALLOW_DUPLICATES` (default `1`) is one setting and is written into the JSON as `settings.allow_duplicates`, top-level `allow_duplicates` (true for 1, false for 0) and `duplicate_rule`. With the default `1`, a planned stop that stores a record twice is reported in `duplicate_records`/`duplicate_hashes` and does not fail the suite. With `0`, a duplicate record in a planned stop fails (`pass` false, the reason names the stop and the count), for a version that has the duplicate removal in ClickHouse; the quiet run always fails on a duplicate. Each planned stop row also has `duplicate_ok` (true, false, or null when the setting was not recorded). An old report without `ALLOW_DUPLICATES` says `not measured` and does not apply the rule.

**Kills.** In a kill (`kill:gateway`, `kill:collector`) lost records are allowed, but only from the last seconds, and Ambit must show the time. The rule has two parts, checked per kill stop row:

- **The 2 s window.** Every lost request must have been dispatched within 2 s before the end of the killed container (`kill_window_seconds` = 2). The container end is the `finishedAt` time of the terminated container from the Pod status (`container_ended`); Kubernetes writes it in whole seconds cut down, while the dispatch time has milliseconds, so the check accepts up to 1 s after `finishedAt` and counts 1 s on the other side too: a dispatch age between -1 s and 3 s (`kill_end_tolerance_seconds` = 1) passes. The dispatch time is the time the load tool wrote next to the lost request's hash in the sessions file. The per-window matched hashes are queried from ClickHouse to name the lost requests. The row reports `kill_recency_measured`, `kill_recency_ok` and `kill_recency_problem`, `lost_records_within_kill_window`, `lost_records_outside_kill_window`, `lost_records_without_time` and `lost_records_max_seconds_before_end`; a lost record outside that window fails the suite.
- **The audit-gap record.** The console watches the audit path and writes one record with `ambit.kind = 'audit-gap'` for an unclean end (`docs/audit.md`, "Times with missing records"). For a kill stop exactly one such record for the killed part (`gateway` or `collector`) with `ambit.gap.reason = 'unclean-stop'` must be in ClickHouse for the stop's window. Its time range (`ambit.gap.from` to `ambit.gap.to`, whole seconds) must be from <= to, must start within 1 s of 2 s before the container end and end within 1 s of the container end (`gap_range_ok`), and must cover every lost record's dispatch time; a false or reversed range fails even when no record was lost. The row reports `gap_measured`, `gap_expected` (false for a planned stop, true for a kill), `gap_ok`, `gap_range_ok`, `gap_records_count`, `gap_records`, `gap_record`, `gap_covers_lost_records`, `gap_uncovered_lost_records`, `gap_problem`, `gap_allowed_reasons` and `store_away_gap_records`. No such record, two such records, a bad range or one that misses a lost record fails the suite. An audit-gap query error is a failure, never zero records.

**The console's own records (issue 394).** During a planned `console` stop the suite adds a small load on the host: one `GET /api/keys` without a session every `CONSOLE_INTERVAL` (10 s), recording the time and HTTP code of each attempt. The console answers `401` and writes one refusal record for it (`ambit.kind = 'refusal'`, `ambit.refusal.area = 'console-api'`, `ambit.refusal = 'not-signed-in'`, route `GET /api/keys`). A console stop needs answered `401` requests **before** the stop (`console_actions_before_answered` > 0) **and after** the pod is Ready again (`console_actions_after_answered` > 0); with none on either side it is `not measured` (`console_measured` false) and `pass` is false. The suite counts the actions the console answered (`console_actions_sent`, `console_actions_answered`; connection errors while no console pod is ready are not answered and need no record), the refusal records stored in ClickHouse for the window (`console_records_stored`), the suppressions the recorder reports (`console_records_suppressed`) and the difference (`console_records_lost`, `console_records_extra`); `console_problem` gives the reason when it was not measured or failed. **If a planned stop loses a console record, the suite says so (the reason names the stop and the count) and `pass` is false; it is not hidden.** Top-level `console_audit_loss_measured` is true when a console stop measured its own records (an old report says false and "NOT MEASURED"), and `explanations.console_shutdown_issue_394` explains the known behaviour: the console writes its own audit records (MCP app requests and approvals, console test presses, refusal records), waits up to 10 s for running requests when it stops, then closes its recorder; a record queued after that is dropped and counted in `ambit_console_audit_send_failures_total{reason="closed"}` and alerted by `AmbitConsoleAuditSendFailed`. A request that still runs after the 10 s shutdown limit can therefore lose its record. The console load sends one short request each 10 s, so none is running at the 10 s shutdown limit: the known loss of issue 394 is not exercised here. The gateway call records counted in `lost_records` still do not include console records.

**Pass rule and fields.** Each entry of `stops` carries the stop fields above and `quiet` carries the call-record fields with `passed` (old field names keep their meaning; new fields are added), with `totals` over the stops. `pass` is true when the quiet run has no lost or duplicate record and a confirmed count; every stop became Ready and ended without an error and has successful calls on both paths without 401; every planned stop has `lost_records` 0, a confirmed count and no disallowed audit-gap record (and no duplicate when `ALLOW_DUPLICATES=0`); every kill passes the 2 s window (with 1 s tolerance) and has exactly one valid covering audit-gap record; and every console stop measured its own records with none lost. A report of the current format (`settings.format_version` 2) requires every measurement that applies: dispatch times and results, matched hashes, audit-gap results, console results for a console stop, and the away time of a scale stop. `not measured` is only for old reports without that setting; for them the new fields stay null, `not_measured` lists what was not measured (with the string "not measured"), and the old rules still apply. Failed calls while a stop runs do not fail the suite; they are shown in the table. Top-level `rule` states the rules in one place, and `allow_duplicates`, `duplicate_rule`, `kill_window_seconds`, `kill_end_tolerance_seconds` and `console_audit_loss_measured` record the effective settings and measurements.

**Limits.** This suite measures gateway load (`llm-key` and `mcp-mask`) and, during a console stop, console refusal records only; it does not measure guard records, MCP app approval records or console test presses, and **it does not measure an upgrade from a previous release** (the upgrade audit of `test/rollback.sh` measures that upgrade under load and requires 0 lost records). It checks the recorded time range of an audit-gap record against the dispatch times of the lost requests at whole seconds (the resolution of the record), not each row in ClickHouse. The console record count is a total of the filtered refusal records in the window, so another identical `GET /api/keys` without a session would hide one lost record. It cannot prove that no record was lost outside the measured windows, and no result here covers a cluster with other settings, a different load, a ClickHouse outage longer than 12 minutes or a crash of a part that the suite does not kill. It runs on kind with the chart defaults; the numbers are of that run and machine.

**Failure and run.** Every stop row is recorded in the manifest before the disruptive action. A stop failure (a pod deletion, rollout, scale or container kill error, a failed sender finalization, a missing MCP session before or after readiness, a pod that does not become Ready within `READY_TIMEOUT` (300 s), a pod that does not go away on a scale stop, or any other error during the stop) is recorded with its `error`, its running load is finalized, the JSON is written, and the script exits 0 with `pass` false; the `away_seconds` of a scale stop must meet its asked duration; `ap9_wait_pod_gone` takes only `NotFound` as gone, not any kubectl error. The old `restarts.json` is removed as soon as `OUT` is resolved, before validation. Settings are the environment variables above plus `DRAIN_STABLE`, `STOPS`, `DRAIN_TIMEOUT`, `READY_TIMEOUT`, `REQUEST_TIMEOUT`, `MAX_IN_FLIGHT`, `ALLOW_DUPLICATES`, `CONSOLE_INTERVAL`, `JWT_REFRESH_SECONDS`, `MATCH_WINDOW_PAD_SECONDS`, `EXTRAS_STABLE`, `EXTRAS_TIMEOUT`, `CANDIDATE_IMAGE` and `OUT`; all can be overridden by environment.

To run it on a kind cluster of your own with the candidate image loaded (one locked unit on a quiet machine, never the shared cluster of another session; always use `lockf -k`, which keeps the lock file when it ends):

```
lockf -k /tmp/ambit-kind.lock sh -c 'make image IMAGE=ambit-console:ap9 install && CANDIDATE_IMAGE=ambit-console:ap9 test/restarts.sh'
```

The verdict is in `$OUT/restarts.json` (default `./results`; raw inputs and the per-window gap, matched-hash and console TSV files are in `$OUT/raw/restarts/`). To check a version with the duplicate removal, run with `ALLOW_DUPLICATES=0`; to run without the 12-minute ClickHouse outage, set `STOPS` to the list without `clickhouse:12m`. The tests of the JSON writer, parsers, stop rules and result helpers with recorded inputs are in `test/ap9_report_test.py`; the script-level restart audit count and failure flow tests are in `test/ap9_restarts_flow_test.sh`; the upgrade audit report rules are in `test/ap9_report_test.py` and its script-level flow test with stubs is in `test/upgrade_audit_flow_test.sh`.

### Rollback to the previous release (`test/rollback.sh`)

The suite runs on a fresh cluster with no Ambit release; it fails fast without `PREVIOUS` or when an Ambit release or CRDs exist. It applies the previous release's dependency CRDs (`crds.yaml` of its GitHub release), installs `ambit-crds` and `ambit` from `oci://ghcr.io/craftsman-apps/charts` with `helm` at `PREVIOUS` (for example 0.8.2), and creates state: a `Model`, an `AccessRule`, a `Budget`, a `Server` with approved tools and an `Agent` with a key. Before the upgrade it checks a model call, an MCP tool call (the curl exit must be 0 and the JSON/SSE answer must be a complete JSON-RPC 2.0 tool result for request id 3, whose content is a non-empty typed list; a JSON-RPC error or `isError` is a failure), the agent key, the approved tools and the Budget, and that audit records arrive; it also takes immutable reference snapshots of the previous release: the fields owned by the `ambit-controller` field manager (including `agentgatewaypolicy/ambit-access-log`) and the live CRDs. Then it runs `ambit upgrade` to the candidate (dev CLI with `--chart-dir`, `--namespace`, `CANDIDATE_IMAGE` loaded in the kind node, stored values kept) and checks the same. It rolls back with `helm rollback ambit` and then `helm rollback ambit-crds` (the reverse of the upgrade order), and checks the same again, that the controller owns the recorded fields again (compared with the immutable previous-release snapshot; separate diagnostic snapshots are kept per attempt), that the live CRDs are compatible with the previous release and contain the expected CRDs (the dependency CRDs of the previous release and its `ambit-crds` chart; description-only changes such as ToolHive 0.80.0 are compatible, a type change under a property named `description`, a missing or structurally changed CRD is not, and a failed or empty snapshot is invalid, never an empty baseline), that `otel_logs` is readable, and that the pre-upgrade audit record is still stored. Each rollback runs `helm rollback` client-side on Helm 4 (`--server-side=false`): the three-way merge from the current release manifest to the previous one removes fields that the new chart added and the client-side CLI (`ambit` field manager) owns. A server-side rollback with `--force-conflicts` takes over changed fields but leaves those added fields in place (the 0.9.0 release run found the Dex sidecar container and the console's token volume and variable left behind, so the previous console and Dex did not start). An `invalid ownership metadata` error on the controller-written access-log policy runs the documented controller steps (stop the controller, wait for its pod, delete the policies) and retries the plain rollback, with every step checked so a failed scale or wait aborts before any delete or retry. `rollback.json` records the plain result, controller steps and plain retry (and the `forced_retry`, `force_conflicts_attempted` and `force_conflicts_needed` fields of the schema, which stay null or false because the rollback does not force), under `rollback.helm`; it records the controller field comparison under `controller_fields` and the `controller_fields_restored` check. Every phase has mandatory checks (the writer refuses a JSON that lacks them). Every check has a `result`: `passed`, `failed`, `skipped` or `inconclusive`. `pass` is true only when every check of `before_upgrade`, `after_upgrade` and `after_rollback` passed. If a rollback cannot work because of a one-way change, a specific completed check (the CRD comparison, or an `otel_logs` query that fails with a missing table or column) is `failed` and `one_way_change` names it; a skipped rollback (upgrade failed) or an inconclusive check (for example a temporary ClickHouse query failure or a snapshot that could not be taken) fails the suite but does not set `one_way_change`; `docs/upgrading.md` must already describe a one-way change. The summary is read as "rollback works; on Helm 4 it rolls back client-side (`--server-side=false`)". Settings are the environment variables above plus `AMBIT_BIN`, `AMBIT_CHART_DIR`, `CANDIDATE_VERSION`, `PREVIOUS_IMAGE_REPO`, `PREVIOUS_IMAGE_TAG`, `READY_TIMEOUT`, `CHECK_TIMEOUT`, `HELM_TIMEOUT`, `ALLOW_DUPLICATES`, `UPGRADE_BEFORE`, `UPGRADE_AFTER`, `UPGRADE_RATE`, `CONSOLE_INTERVAL`, `JWT_REFRESH_SECONDS`, `DRAIN_TIMEOUT`, `DRAIN_STABLE`, `EXTRAS_STABLE`, `EXTRAS_TIMEOUT`, `MATCH_WINDOW_PAD_SECONDS`, `WHOAMI_IMAGE` and `OUT`; `NS` must be `ambit-system`. The old `rollback.json` is removed before validation. The tests of the JSON writers, parsers and stop rule with recorded inputs are in `test/ap9_report_test.py`; the script-level retry flow tests are in `test/ap9_rollback_flow_test.sh`; the script-level restart audit count and failure flow tests are in `test/ap9_restarts_flow_test.sh`.

**Upgrade audit (0.10.0).** `test/rollback.sh` also measures the audit records across the `ambit upgrade` it already runs from the previous release to the candidate. From at least `UPGRADE_BEFORE` (60 s) before the upgrade command starts until at least `UPGRADE_AFTER` (60 s) after all workloads are ready again, it runs the load tool of the restart suite on the host at `UPGRADE_RATE` (25) requests per second on each path: model calls to the mock (`llm-key`) and MCP `tools/call` of `crm_get_rows` through the gateway and the guard (`mcp-mask`, 50 requests per second in total). It refreshes the MCP token every `JWT_REFRESH_SECONDS` (60 s; tokens live 5 minutes), makes a new MCP session once all workloads are ready, and during the same window sends one `GET /api/keys` without a session every `CONSOLE_INTERVAL` (10 s) so the console writes its own refusal records (401) that the audit counts. The suite needs the `ambit-whoami` test image (`WHOAMI_IMAGE`, `ambit-whoami:dev`; `make image` builds and loads it) for the `crm` server. The load runs with `ALLOW_DUPLICATES` (default 1) and the same block queries on stdin, drain wait (`DRAIN_TIMEOUT` 120 s, `DRAIN_STABLE` 35 s), extras wait (`EXTRAS_STABLE` 60 s, `EXTRAS_TIMEOUT` 180 s) and hash window padding (`MATCH_WINDOW_PAD_SECONDS` 600 s) as the restart suite.

The result is `rollback.json`'s `upgrade_audit`: `measured`, the previous and candidate versions, `started`/`ended` (load window), `upgrade_started`/`upgrade_ready`, `calls_sent`, `answered`, `not_answered`, `statuses`, `by_path`, `dispatched_session_hashes`, `records_stored`, `records_distinct`, `missing_records`, `lost_records`, `not_connected_requests`, `not_connected_without_record`, `duplicate_records`, `duplicate_hashes`, `allow_duplicates`, `duplicate_rule`, `duplicate_ok`, `count_confirmed`, `lost_by_part` and `parts` (gateway, guard, console), `audit_gap_records`, `audit_gap_ok`, `store_away_gap_records`, `pass` and `reason`. **With the conditions of this test** (chart defaults, this load, the previous release and candidate of this version, ClickHouse back after the upgrade) a request with an HTTP answer must have its gateway call record: `lost_records` must be 0, else the suite fails with a clear reason; a request with result `0` (no HTTP answer, for example while the gateway restarts) is counted in `not_connected_requests` and shown, not a lost record. Duplicates are shown and fail only with `ALLOW_DUPLICATES=0`, as in the restart suite. An audit-gap record in the upgrade window is shown with its part and reason and fails, except `reason = 'store-away'` (ClickHouse may restart in an upgrade), which is allowed and counted. The records of the **old release** are measured too: `parts.gateway` is the gateway call records, `parts.guard` compares the completed MCP calls with the guard's `masking` records (one per masked `crm_get_rows` result, distinct call IDs), and `parts.console` compares answered console 401 actions with the console's `refusal` records; `lost_by_part` names gateway, guard and console losses, and any loss fails the suite with the part and count, so a claim that an upgrade loses nothing shows what the old senders lost instead of hiding it with an exception. The rollback back to the previous release is unchanged and has no 0-lost rule; its audit records are not measured in this report ("not measured" on the Proven page for old reports without `upgrade_audit`). **Limits:** this is the upgrade of this tested version from the previous release (not arbitrary older versions or other values), under this load; best-effort delivery under memory pressure or a full queue is outside it, and it does not prove that no record was lost outside the measured window.

## Prompt guard

Measured on 2026-11-19 on the branch of the pull request that added the guard (main at `d23898b` plus the guard), in the [reference environment](#reference-environment), with `SUITE=guard test/bench.sh`. **Reference numbers on one machine, not a guarantee.** Another Ambit kind cluster ran in the same Docker virtual machine during the measurement (more noise than the table above).

In plain words: for prompts up to about 100 KB the [prompt guard](concepts.md#prompt-guard) added less time than the difference between two runs of the same request without it, so this method cannot measure it (under 1.5 ms at p50). For a 1 MB prompt it added about 5 ms. Coding agents send the whole conversation again with every request, so a long session sends prompts of hundreds of kilobytes.

What was measured: model requests through the gateway with a personal API key, to the mock model, 10 requests per second, 3 interleaved runs of 70 seconds (10 seconds of warm-up), without and with the guard. The guard had the four default built-in patterns (`CreditCard`, `Ssn`, `Email`, `PhoneNumber`) and 3 patterns of its own (`(?i)ignore (all )?(previous|prior) instructions`, `AKIA[0-9A-Z]{16}`, `(?i)\bproject[- ]falcon\b`), mode `reject`. The prompts are a coding conversation (a system prompt, then user and assistant turns with code and build output) of 1.3 KB, 101 KB and 1.0 MB, and match no pattern: the usual case, in which the guard reads all of the text and lets it through. **Added** is the median of the case with the guard minus the median of the same prompt without it.

| Prompt size | Without guard p50 / p99 | With guard p50 / p99 | Added p50 | Added p99 |
|---|---|---|---|---|
| 1.3 KB | 5.3 / 10.9 | 4.8 / 11.9 | below noise (< 1.5) | below noise (< 3.8) |
| 101 KB | 5.8 / 12.8 | 7.0 / 13.1 | below noise (< 1.5) | below noise (< 2.4) |
| 1.0 MB | 9.2 / 16.7 | 14.4 / 22.4 | 5.2 | 5.7 |

All measurements, in milliseconds; the median of 3 runs, with the lowest and highest run in brackets:

| Case | Rate (req/s) | p50 | p95 | p99 | Throughput (req/s) | Errors |
|---|---|---|---|---|---|---|
| llm-1kb | 10 | 5.3 [5.0-5.5] | 8.9 [8.6-9.2] | 10.9 [10.8-14.6] | 10.0 | 0 |
| llm-1kb-guard | 10 | 4.8 [4.6-6.1] | 8.8 [8.2-9.5] | 11.9 [9.8-13.5] | 10.0 | 0 |
| llm-100kb | 10 | 5.8 [5.4-6.8] | 9.9 [9.6-10.4] | 12.8 [12.0-14.4] | 10.0 | 0 |
| llm-100kb-guard | 10 | 7.0 [6.3-7.8] | 10.6 [10.4-10.8] | 13.1 [13.0-13.2] | 10.0 | 0 |
| llm-1mb | 10 | 9.2 [8.7-11.1] | 14.3 [13.3-14.4] | 16.7 [15.1-17.8] | 10.0 | 0 |
| llm-1mb-guard | 10 | 14.4 [14.3-16.0] | 19.5 [19.2-21.6] | 22.4 [21.5-25.9] | 10.0 | 0 |

The pull request had a gate at 100 KB: added p50 under 2 ms and added p99 under 10 ms. It passed (the added time was below the noise bounds of 1.5 ms and 2.4 ms). Prompts that match a pattern were not measured: in `reject` mode they end before the model, and in `mask` mode the guard also rewrites the prompt.

## Sessions list and replay

The Sessions API ([Audit](audit.md#sessions-experimental)) reads the table `ambit_steps_v1`. This section is the cost of its list and of the replay of one session on a ClickHouse as small as the chart's, measured on 2026-12-08 with the test `TestSessionsQueryCost` (`internal/console/steps_bench_test.go`). The numbers are reference numbers on one machine, not a guarantee.

What was measured:

- **Data**: 7 days of 1,000,000 calls each (7,002,000 steps through the real materialized view, the last 24 hours hold about 1,000,000 of them), 1,500 actors in bursts of about 200 steps, 5 servers, 30 tools, 8 models of 4 providers, about half of the steps with a client session ID, 3 % refused and 2 % failed. Two more agents: `heavy-agent` has one session of 2,000 steps (the replay), and `cron-agent` runs every hour for 30 days, 1,000 calls in each run and **no session ID**: 720 runs, 720,000 steps and 720 cuts in one actor, the hardest case for the cut of the sessions. The table took 233 MiB on disk (about 30 bytes a step).
- **ClickHouse**: the pinned image (26.3.36.6 at the time; 26.3.78.119 when this was measured, 26.3.80.13 in 0.9.0) with the chart's `clickhouse-low-memory.xml`, in a container limited to 1,536 MiB, which was the chart's pod until 0.8.2 (the server stops a query at about 1.2 GiB, which includes its caches and its code; the chart's pod has 2,048 MiB since 0.9.0, and the stop is at about 1.6 GiB: see "Memory of the ClickHouse pod" below). The parts were merged (`OPTIMIZE ... FINAL`) before the run.
- **Method**: the HTTP API of the console, `limit=200`, 3 runs per case (the first one is cold), the median. Memory is the `memory_usage` of the query in `system.query_log`. The 30-day list is measured for the groupings that allow it (not for `provider`, `server` and `tool`, at most 7 days).

| Grouping (`by`) | 24 hours: median | 24 hours: memory | 7 days: median | 7 days: memory | 30 days: median | 30 days: memory |
|---|---|---|---|---|---|---|
| `agent-run` | 0.17 s | 41 MiB | 1.3 s | 105 MiB | 1.5 s | 123 MiB |
| `person` | 0.16 s | 40 MiB | 1.4 s | 117 MiB | 1.6 s | 115 MiB |
| `agent` | 0.17 s | 39 MiB | 1.4 s | 110 MiB | 1.9 s | 167 MiB |
| `key` | 0.16 s | 40 MiB | 1.4 s | 105 MiB | 1.9 s | 156 MiB |
| `client-session` | 0.14 s | 39 MiB | 1.3 s | 99 MiB | 1.6 s | 149 MiB |
| `provider` | 0.35 s | 94 MiB | 2.2 s | 161 MiB | | |
| `server` | 0.36 s | 72 MiB | 2.0 s | 149 MiB | | |
| `tool` | 0.64 s | 75 MiB | 5.1 s | 386 MiB | | |

The replay of the session of 2,000 steps (all its steps and the guard records, 1 MB of JSON) took 35 ms (median of 3; 5 MiB of memory); the replay of a session of 1,000 steps that is 6 days old, 78 ms. The replay reads only the minutes of the session: its steps from the start for at most 30 days, and the guard records from one minute before its first step to five minutes after its last.

The limits are the estimates of the design and the test fails above them: the list of 24 hours for `agent-run` 1.5 s (the design said 0.3 to 1.5 s), for the other groupings 2 s (0.5 to 2 s) and, for `server`, `tool` and `provider`, 150 MiB of memory; the list of 7 days 8 s (2 to 8 s); the replay 0.3 s. The design has no number for 30 days: the test allows 20 s, and every list uses less than 600 MiB (the chart's ClickHouse stops at about 1.6 GiB since 0.9.0; at the 1,536 MiB of that measurement, about 1.2 GiB). Every case is under its limit; the slowest is the list of 7 days by `tool` (5.1 s). No rollup table is needed at 1,000,000 calls a day.

**The card fields (0.8.0, package P3).** The JSON list answer has more fields for each session (the token split, the entrance, who the agent is, the program, the guard counts and 12 counts of calls over time). The list query only gains the three keys that find a session again; the rest comes from **one more query for the sessions of the returned page** (`sessionsPage`: at most `limit` sessions, never for the CSV). It reads the steps of those sessions again (by the same key and the time of each session) and the guard's records of the minutes around them. Measured on 2026-12-09 in the ClickHouse pod of a kind cluster (the chart's pod of that time, 1,536 MiB; Docker Desktop with 6 GB, slower than the machine above), with the same seed and the same test, once with the code of P2 and once with the new code, `limit=200`, median of 3 runs of the whole request (list query and page query):

| Case | P2 | With the card fields |
|---|---|---|
| list 24 hours, `agent-run` | 0.32 s | 0.34 s |
| list 24 hours, `tool` | 1.3 s | 1.2 s |
| list 7 days, `agent-run` | 3.0 s | 2.8 s |
| list 7 days, `person` | 2.0 s | 2.6 s |
| list 7 days, `tool` | 11.0 s | 10.9 s |
| list 30 days, `agent-run` | 4.0 s | 3.0 s |
| replay of 2,000 steps | 51 ms | 46 ms |

The differences are the noise of the machine (the runs of one case differ by as much). The extra query itself, from `system.query_log` over all 146 list requests of the run: median 44 ms, slowest 203 ms, at most 20 MiB of memory, about 430,000 rows read (the list queries read 7 to 14 million rows). The memory of the list queries did not change measurably (the 7-day list by `tool` used 539 to 616 MiB with the code of P2 and 549 to 635 MiB with the new code; the runs of one code differ by as much).

**A session of days and the guard's records (review of PR 746).** The first seed had sessions of about 45 minutes and no guard records, which is the cheap case for the card fields: the page query reads the guard's records of the whole time of the page, and one session of days stretches that time. The test now also seeds the guard's records (one for about every ninth tool call, 50,000 a day, written the way the guard writes them) and `long-agent`, a session of 6 days that ends in the last hour (one tool call every 3 minutes, 2,880 calls, 320 of them with a guard record). It is on the first page of the lists of 7 and 30 days; a list of 24 hours cuts a session at the period, so it reads 24 hours for it. Measured on 2026-12-10 on the same machine, but in a Docker container of the chart's ClickHouse image and settings (1,536 MiB, the limit of that time; 2 CPUs) and not in the kind pod, with 8,075,200 records in `otel_logs` and 7,724,880 steps, `limit=200`, 3 runs of the page query alone:

| Page query of the list | Time (median) | Rows read | Memory |
|---|---|---|---|
| 24 hours, `agent-run` | 0.44 s | 1.8 million | 34 MiB |
| 24 hours, `person` | 0.34 s | 2.3 million | 22 MiB |
| 7 days, `agent-run` (the session of 6 days is on the page) | 1.7 s | 10.1 million | 43 MiB |
| 7 days, `person`, `agent`, `key` | 2.2 to 2.3 s | 12.6 million | 34 to 43 MiB |
| 7 days, `client-session` | 1.9 s | 10.1 million | 42 MiB |
| 7 days, `server`, `provider`, `tool` | 1.8 to 2.3 s | 8.2 to 8.9 million | 42 to 46 MiB |

So with a session of days on the page the extra query is **not small**: it reads about as many rows as the list query itself (the 6 days of the session: about 6 million records of the guard's table, and the steps of the other sessions of the page) and takes 1.7 to 2.3 s here, against 44 ms for the first seed. It stays at 22 to 46 MiB of memory. The first version of the query read one range from the first to the last session of the page; it now reads each session for its own time (and, for `agent-run`, its own actor, which the sort order of the table finds), and the guard's records of ranges that overlap once. That cut the rows read by up to a third (12.6 to 8.2 million for `tool`) and did not change the time much: the 6 days of the one session are most of the read. It cannot be cheaper without a table or an index for the guard's records of a call; the cost is the same as the replay of that session has. The time grows with the period: a list of 30 days with a session of 30 days reads about 5 times as much (not measured: the seed has 7 days). The query is stopped after 10 seconds, and the list is then answered without the card fields (`cardFieldsMissing`, see [Audit](audit.md#sessions-experimental)), so a slow card query costs at most 10 seconds and never the list.

The whole request (list query and page query, median of 3 runs, same seed, same container) is under its limit in every case except the 7-day list by `tool` (12.6 s against 8 s; see below): 24 hours 0.5 to 1.6 s (`agent-run` 0.59 s, limit 1.5 s; `tool` 1.56 s, limit 2 s), 7 days 4.1 to 7.2 s (limit 8 s), 30 days 5.2 to 6.6 s (limit 20 s), the replay of 2,000 steps 54 ms and of a session 6 days old 73 ms (limit 300 ms). No list used more than 850 MiB.

**On this machine the 7-day list by `tool` was over its limits with the code of P2 too** (11 s against 8 s, and 539 to 616 MiB against 600 MiB; in the container of 2026-12-10 it took 12.6 s, and in one run its list query was stopped at 1.2 GiB), and `provider` and `server` took 5 to 6 s; the numbers in the table above were measured on a faster machine (5.1 s and 386 MiB). The cause is the machine, not the card fields; it was filed as [issue 747](https://github.com/craftsman-apps/ambit/issues/747) and is fixed in the next paragraphs.

**The 7-day lists by `provider`, `server` and `tool` (0.8.0, issue 747).** These three groupings are not in the sort order of the table, and the list query kept the sums of every session of the period (the servers, the models, the tokens) in memory while it grouped 7 days of steps. The list now runs two queries (`sessionsWide` in `steps_api.go`): the first finds the sessions, with the group value, the entrance, the actor and the first and the last time of each, reading only the columns that it needs and keeping nothing for each session but those two times; the second sums only the sessions of the page (at most 200), reading each one for its own time and its own actor. The keys of the sessions go to ClickHouse as one parameter of the HTTP request, which ClickHouse refuses above 128 KiB as the URL has it (a quote or a backslash is two characters in the key and six in the URL), so a page is read in as many queries as the size of its keys asks for (96 KiB of URL for each), and a key that is too long alone (a tool name of 100 KiB) goes by a hash of its four parts; the card fields of such a row are left out (`cardFieldsMissing`) and the list answers. No new table and no migration; the list answers exactly what the old query answered (the test `TestStepsWideListEqualsTheArraysQuery` keeps the old query as a reference and compares both on random steps: the three groupings, the outcome, the search, the filters on one step, four pages, periods that cut sessions, and names with quotes and backslashes; `TestSessionsQueryCost` compares only the first page of 200 without filters on the seed, and for `tool` it skips that comparison, because ClickHouse stops the old query there). Measured on 2026-12-10 in the ClickHouse pod of a kind cluster (Docker Desktop with 6 GB), with the same seed (7,724,880 steps) and the same test, `limit=200`, median of 3 runs of the whole request (the list query, the query for the sums, and the query of the card fields), once with the code of 0.8.0 before this change and once after it:

| Case | Before: time | Before: memory of the list query | After: time | After: memory (the list query / the sums / the card fields, the highest of 3 runs) |
|---|---|---|---|---|
| list 7 days, `provider` | 8.05 s (7.6 to 8.2) | 278 to 317 MiB | 2.98 s (2.9 to 3.6) | 98 / 42 / 85 MiB |
| list 7 days, `server` | 8.12 s (7.8 to 8.6) | 319 to 380 MiB | 3.14 s (3.1 to 3.3) | 80 / 44 / 88 MiB |
| list 7 days, `tool` | stopped by ClickHouse (memory limit) in all 3 runs | not measured (the query was stopped; the measurement of issue 747: 11.0 s, 539 to 616 MiB) | 3.83 s (3.8 to 4.0) | 82 / 40 / 77 MiB |
| list 24 hours, `provider` | 1.27 s | | 0.77 s | 85 / 25 / 45 MiB (all three groupings, most) |
| list 24 hours, `server` | 1.22 s | | 0.95 s | |
| list 24 hours, `tool` | 1.73 s | | 1.05 s | |

All three are under the limits (8 s and 600 MiB) with room, so the longest period of these groupings stays 7 days: the API and the console are not changed. The first measurement of the new code the same day (before the test matched its memory lines to the requests by time) gave 3.34 s, 2.97 s and 3.61 s. The lists by the other groupings were not changed. The machine has a spread of up to 3 s between the runs of one case (for example the 7-day list by `agent-run` took 8.69, 5.52 and 8.33 s in one run, 5.6 s in another and 4.95 s before this change), so a case near the limit of 8 s can pass in one run and fail in the next. The query for the sums uses the primary key of the table; it reads little only when the merges of the seed have ended (right after the seed there are many small parts), so the test waits for the merges before it measures.

The same three lists for 7 days with a search, with the filters on one step, and as CSV (all sessions, up to 10,000), measured the same way (median of 3, whole request; `limit=200` except the CSV; a search `q=user1` with `outcome=refused`; the filters `server=github` and `reason=no-rule`):

| Case | `provider` | `server` | `tool` | Memory of the list query, first run (MiB) |
|---|---|---|---|---|
| search and outcome | 2.40 s | 2.20 s | 2.74 s | 86 / 80 / 107 |
| filters on one step | 1.71 s | 1.38 s | 1.95 s | 79 / 78 / 95 |
| CSV, three detail queries at a time | 4.35 s | 4.00 s | 4.44 s | 78 / 80 / 124 |
| CSV, one detail query at a time (first measurement) | 7.95 s | 7.34 s | 8.81 s | 79 / 80 / 125 |

The CSV of a list takes 1 query for the sessions and 50 or more for the sums (200 sessions each, or fewer when their names are long): one after the other they took 5 s, with `tool` over the limit of 8 s, so the list runs three at a time (`sessionsDetailParallel`), each of about 20 to 37 MiB (the detail queries of the CSV). In the second measurement 2 requests were stopped by ClickHouse because the whole server was at its memory limit of 1.2 GiB (one was a list by `key`, which this change does not touch, one was the search by `server`); a failed request counts as one hour in the median, so a median is the slower of the two other runs.

How the sessions are cut (`sessionsSQL` in `steps_api.go`): the first version used window functions and held 560 MiB for 7 days; the chart's ClickHouse stopped it. The second counted the cuts of each actor in an array that every step carries: 80 MiB for 7 days, but 620 MiB for 30 days of `cron-agent` (the array is copied to each step; memory grows with the steps times the cuts). The lists by actor now find the cut of a step with an ASOF join against one row for each cut (120 MiB for the same 30 days, 1.7 s). That join was slower for the lists by `server`, `tool` and `provider` (33,000 partitions with a few cuts each: 19 s and 1.3 GiB against 5 s and 385 MiB), so they kept the array until 0.8.0, when they changed to the two queries above (the cuts of a partition are found in an array of its times, which is not copied to the steps); they are at most 7 days. If you change the list query, run the test again.

**The one-time copy** (`BackfillSteps`, the first start after the upgrade) took 16 s for the 7,722,000 records of the seed, 2 s for 1,000,000 calls, so about 1 minute for the 30 days at 1,000,000 calls a day (`TestStepsBackfillCost`; the limit of the test is 30 minutes). It runs in the background, two threads, one day at a time, after a 2-minute wait. The 30 days stay. Measured again for 0.9.0 on the Mac mini M1 with `subject` and `issuer` selected: 24 s for the same seed (3 s for 1,000,000 rows, 1 minute 34 seconds for 30 days of 1,000,000 calls a day).

**The token subject and issuer columns and the person-row fill (0.9.0, issue 945).** The `subject` and `issuer` columns are new in 0.9.0 (`String`, `LogAttributes['jwt.sub']` and `LogAttributes['ambit.token_issuer']`). They are filled by the view for new calls; the Sessions list queries do not select them. At each start on the leader, the person-row fill runs one deterministic `ALTER TABLE ambit_steps_v1 UPDATE subject = actor WHERE subject = '' AND email = '' AND actor_kind = 'person'` over the whole table (the table TTL bounds it), with no `otel_logs` lookup, no watermark and no temporary table (see [Audit](audit.md#where-sessions-are-stored)). `TestSessionsQueryCost` was run before (main `c1feade0`, table without `subject`) and after (this change's schema with `subject` and `issuer` on the same seed; the columns were filled for 7,000,000 of the 7,724,880 steps in that earlier run, and the list queries do not select them): 7 days of 1,000,000 calls a day, the 2,000-step session, the 6-day session and the 720,000 steps of `cron-agent`, in the same local Docker container of ClickHouse 26.3.77.6 on the Mac mini M1, `limit=200`, median of 3 runs (the first cold). This machine is slower than the reference above: in both runs some 7-day lists take 6 to 12 s, over the 8 s limit, and the test exits 1 for those limits in both runs; compare the two columns of this table. No list was more than 10 % slower (the largest list change was +5.2 %); the replays stayed between 83 and 98 ms (limit 300 ms). On a synthetic table of 7,724,880 person rows with no email (every row needing the fill; the seed has none), `TestStepsSubjectFillCost` cleared `subject` and `issuer` on every row and timed the fill: 2 seconds on this machine (3 seconds for the whole test), about 0.3 seconds for 1,000,000 rows and about 7 seconds for 30 days of 1,000,000 calls a day in that worst case. The fill starts at once (no 2-minute wait).

**Erasure of one person (0.9.0, issue 945).** On the seed of [Sessions list and replay](#sessions-list-and-replay) (7,724,880 rows; 7 days of 1,000,000 calls plus the 720,000 steps of `cron-agent`) with one no-credentials refusal row on the first and on the last day (2 legacy Sessions rows with no email, no subject and `actor_kind = 'agent'`, so the legacy path runs over their 7-day time range), `TestStepsEraseCost` takes the person with the most calls, `cron@example.com` (720,000 rows), and runs `FindErasedIdentity` then `EraseSteps`: the lookup took 271 ms and the deterministic `DELETE` of that person's 720,000 rows 6.05 s, 6.32 s in total on the Mac mini M1. That is about 0.8 s for 1,000,000 calls, or about 4 minutes 59 seconds for 365 days of 1,000,000 calls a day, under the 10-minute timeout of an erasure. The lookup compares the email exactly for ASCII addresses (the gateway logs `trim().lowerAscii()`), so ClickHouse uses the bloom filter of the attribute values; a non-ASCII address compares with `lowerUTF8` on both sides. The legacy key scan takes candidates only from the person's raw calls with no email and runs only when the Sessions table has legacy rows (`email = ''`, `subject = ''`, `actor_kind = 'agent'`), limited to their time range. The erasure deletes and the fill's tombstone deletes run in bounded batches of at most 100 values per statement, match in Go (no salt in SQL), and use no temporary tables.

| Case | Before | After | Change |
|---|---|---|---|
| list 24h by agent-run | 1.207 s | 1.104 s | -8.5 % |
| list 24h by person | 0.715 s | 0.693 s | -3.1 % |
| list 24h by agent | 1.409 s | 1.049 s | -25.6 % |
| list 24h by key | 1.064 s | 0.963 s | -9.5 % |
| list 24h by client-session | 1.165 s | 1.053 s | -9.6 % |
| list 24h by provider | 1.267 s | 1.015 s | -19.9 % |
| list 24h by server | 1.234 s | 1.010 s | -18.2 % |
| list 24h by tool | 1.234 s | 1.181 s | -4.3 % |
| list 7d by agent-run | 9.593 s | 9.527 s | -0.7 % |
| list 7d by person | 7.298 s | 6.409 s | -12.2 % |
| list 7d by agent | 11.749 s | 10.423 s | -11.3 % |
| list 7d by key | 11.018 s | 9.766 s | -11.4 % |
| list 7d by client-session | 10.089 s | 9.615 s | -4.7 % |
| list 7d by provider | 7.392 s | 7.780 s | +5.2 % |
| list 7d by server | 8.404 s | 7.300 s | -13.1 % |
| list 7d by tool | 7.619 s | 7.620 s | +0.0 % |
| list 30d by agent-run | 11.413 s | 11.761 s | +3.0 % |
| list 30d by person | 8.064 s | 7.540 s | -6.5 % |
| list 30d by agent | 13.550 s | 12.185 s | -10.1 % |
| list 30d by key | 13.209 s | 10.818 s | -18.1 % |
| list 30d by client-session | 11.575 s | 10.685 s | -7.7 % |
| list 7d by provider, search | 2.204 s | 2.143 s | -2.8 % |
| list 7d by provider, step filters | 2.048 s | 1.687 s | -17.6 % |
| list 7d by provider, csv | 5.660 s | 5.469 s | -3.4 % |
| list 7d by server, search | 2.074 s | 2.016 s | -2.8 % |
| list 7d by server, step filters | 1.535 s | 1.515 s | -1.3 % |
| list 7d by server, csv | 5.395 s | 5.294 s | -1.9 % |
| list 7d by tool, search | 2.746 s | 2.692 s | -2.0 % |
| list 7d by tool, step filters | 2.223 s | 2.215 s | -0.4 % |
| list 7d by tool, csv | 6.654 s | 6.771 s | +1.8 % |
| replay of 2,000 steps | 0.116 s | 0.083 s | -28.4 % |
| replay of a session 6 days old | 0.086 s | 0.098 s | +14.0 % |

**The Most refused card** (package P4, `TestMostRefusedQueryCost`) cuts all the sessions of its period like the list by `agent-run`, and the Sessions page asks for it on every load. Measured on the same seed (7,722,880 steps: 1,000,000 calls a day for 7 days and the cron agent for 30 days), in a ClickHouse container of 1,536 MiB (measured at 1,536 MiB, the limit before 0.9.0), on a laptop with 4 CPUs, median of 3 runs of the whole request (two queries: the refusals of each row, and their sessions):

| Period | Whole request | Rows read (two queries) | Memory of the larger query |
|---|---|---|---|
| 7 days | 1.2 s (0.9 to 1.7 s) | 6.5 and 13.1 million | 74 MiB |
| 30 days (the seed has 7 days of calls, and 30 days of one agent) | 0.84 s (0.77 to 1.5 s) | 7.0 and 14.7 million | 80 MiB |

The card is over 1 s for 7 days, so the Sessions page asks for it **after the list has its answer** (the list is never slower because of it). Its Tool health card reads the daily summary table (a few thousand rows) and is not measured. The 30-day figure is not for a 30-day volume: the seed has 7 days of calls, so a team with 1,000,000 calls a day will take about 4 times as long for 30 days (not measured). When this card ran after the list tests in the same ClickHouse of 1,536 MiB (measured at 1,536 MiB), the server stopped a query for memory (the same stop that the 30-day list by client session hits there), so the measurement above is of a fresh server.

**Memory of the ClickHouse pod, stopped queries, and exports (0.8.2, issue 816).** In the cost test, ClickHouse stopped a few queries at its total memory limit while the memory of the query itself was small. The test now reads `MemoryTracking` of `system.metrics` (the memory that the limit counts: caches, code, primary keys, merges and every running query) before each request and samples it every 50 ms while the request runs, and prints both next to each line of the query log. Measured at 1,536 MiB on 2026-12-14 in a Docker container of the chart's image and settings (2 CPUs; the server stops a query at 80 % of that, 1,228 MiB), with the seed of the section above (7,724,880 steps, 8,075,200 records), the whole test three times, the container restarted before each run, while another builder used the same machine (so the times are slower than above and three lists were over their time limit in one run; the time limits are not the point here):

| Run | Memory of the server when the queries start | Highest memory of the server | Highest memory before one request | Requests stopped |
|---|---|---|---|---|
| 1 | 572 MiB | 1,013 MiB | 572 MiB | **1** (the 7-day list by `agent-run`: 254 MiB of its own, 565 MiB held by the rest of the server) |
| 2 | 119 MiB | 638 MiB | 185 MiB | 0 |
| 3 | 130 MiB | 785 MiB | 158 MiB | 0 |

So the stop is real and rare (1 stopped request in 3 runs), and the cause is what the issue guessed: the baseline. With nothing running the server held 119 to 572 MiB; run 1 started right after the seed and the restart, with 572 MiB, and the memory fell to about 140 MiB during the run (the first 40 lists were measured at 450 to 590 MiB; the work that follows a seed of 7.7 million records was probably still running; this was not proved). One list that needs 254 MiB reached the limit in that first part. A server that has run for a while is near 120 to 190 MiB before a request. The memory of the queries themselves (the highest of the three runs): a 7-day list by `agent-run`, `person`, `agent`, `key` or `client-session` 250 to 310 MiB (the 7.7 million steps are read once, this is the cost of the cut into sessions); a 7-day list by `provider`, `server` or `tool` 80 to 115 MiB, and its CSV up to 130 MiB; the query for the card fields about 100 MiB; one detail query for the sums 40 to 55 MiB. Two or three such queries at once, on top of 150 MiB of baseline, are what reach 1 GiB.

*Decision (owner, 2026-12-13): the default stays 1,536 MiB in 0.8.2; from 0.9.0 it is 2,048 MiB (issue 946).* The choice was between a larger pod and smaller mark caches. The mark caches are 256 + 64 + 16 MiB at most and are full only when many different parts are read; smaller caches would lower the baseline by at most that and make every list slower, so they were not the first choice. A pod of 2 GiB raises the stop from 1,228 MiB to 1,638 MiB (410 MiB more room) at no cost in speed. The caches stay.

**The same test at 2,048 MiB (0.9.0, issue 946).** Measured on 2026-12-16 with the same test, the same seed (7,724,880 steps) and the same settings as the table above, in a Docker container of the chart's image with the chart's `clickhouse-low-memory.xml`, **2,048 MiB** and 2 CPUs (the server stops a query at 80 % of that, 1,638 MiB), on a laptop with 4 CPUs and Docker Desktop with 6 GB, with no other build running. The whole `TestSessionsQueryCost` three times, a new container before each run (the test seeds its own data):

| Run | Memory of the server when the queries start | Highest memory of the server | Highest memory before one request | Requests stopped |
|---|---|---|---|---|
| 1 | 344 MiB | 896 MiB | 384 MiB | **0** |
| 2 | 347 MiB | 1,085 MiB | 737 MiB | **0** |
| 3 | 321 MiB | 1,013 MiB | 706 MiB | **0** |

**No request was stopped in the 3 runs at 2,048 MiB** (against 1 in 3 at 1,536 MiB), and the log of the server has no `MEMORY_LIMIT_EXCEEDED`. The highest memory of the server was 1,085 MiB, 553 MiB below the stop. The most that one query held was 438 MiB (a 7-day list by `agent-run`). Read this with care: the highest memory of these three runs (896 to 1,085 MiB) is below the stop of 1,228 MiB at 1,536 MiB too, so these three runs alone do not prove that the larger pod removes the stop; the stop at 1,536 MiB needs a high baseline at the start of a run (572 MiB in the run above), which the baseline here (321 to 347 MiB) did not have. What the numbers show is the room: with 2,048 MiB the highest memory was at most 66 % of the stop, with 1,536 MiB it was 82 % (run 1 above). Every time limit of the test passed in the three runs.

**The same test on the 26.3.78.119 image (2026-12-18).** On the Mac mini M1, in a Docker container of `clickhouse/clickhouse-server:26.3.78.119` with the chart's `clickhouse-low-memory.xml`, 2 CPUs and 2,048 MiB (the stop is at 1,638 MiB), `TestSessionsQueryCost` held at most 1,173,108,313 bytes of `MemoryTracking` (about 1,119 MiB, 68 % of the stop), with 0 requests stopped and ClickHouse stopped 0 queries at its total memory limit. The 7-day list time limits were overrun on this machine, as in the 26.3.77.6 run above; the memory settings held.

**If ClickHouse still stops queries.** When a Sessions list or the Audit page answers "the audit store did not answer" for a period that normally works, and the console log or the ClickHouse log has `MEMORY_LIMIT_EXCEEDED` ("Memory limit (total) exceeded"), raise `evidence.clickhouse.resources.limits.memory` above the default of 2048Mi (and `requests.memory` with it). Press the page again first: the stop comes from other work that ran at the same moment (a merge, another list), and the same request usually works a moment later. An install that has more than 1,000,000 calls a day and many 7-day lists by `agent-run`, `person`, `agent` or `key`, or several administrators who export the CSV of the Sessions list often, is the case to watch. The test above does not measure a limit higher than 2,048 MiB.

**Exports (CSV) of the lists by `provider`, `server` and `tool`.** One export runs its detail queries three at a time, so it holds 3 of the console's 10 connections to ClickHouse (the default of the Go driver) and 40 to 55 MiB of the server for each of its detail queries, for 10 to 25 seconds. The test now starts three exports of the 7-day list by `tool` at the same moment and opens a list of 24 hours by `person` in the meantime. The range of the 3 runs (the list of the other person is `limit=50`):

| | The three exports took | The other person's list took: median (slowest) | Highest memory of the server |
|---|---|---|---|
| Three exports at the same time (before) | 21 to 25 s, all about the same time | 4.2 to 5.2 s (4.6 to 5.8 s) | 543 to 569 MiB |
| One export at a time (0.8.2) | 12 to 14, 19 to 21 and 25 to 28 s | 2.0 to 2.2 s (2.9 to 4.2 s) | 632 to 659 MiB |

The total time for the three exports is about the same (the last one ends a few seconds later), and the other person's list is twice as fast. No request failed in either case, and no request was seen to wait for a connection (this was not measured directly). So the console does not need more connections; it runs **one such export at a time** (`wideExports` in `steps_api.go`): a second export waits for the first, and stops waiting when its request ends. A list that needs only one detail query (every page of the JSON list, and a CSV of fewer than 200 sessions) does not wait. The highest memory was not lower with one export at a time in this measurement (the other person's lists ran more often in the same time); it was under 700 MiB in both cases.

Repeat it (a few GB of disk, about 10 minutes for the seed): with a ClickHouse as above and `AMBIT_SAVINGS_BENCH=1`, run `go test ./internal/console -run TestSessionsQueryCost -v` (it seeds the database `steps_bench`) and then, on the seeded database, `AMBIT_STEPS_BENCH_SEEDED=1 go test ./internal/console -run TestStepsBackfillCost -v`; on the same seeded database `AMBIT_STEPS_BENCH_SEEDED=1 go test ./internal/console -run TestStepsSubjectFillCost -v` clears `subject` and `issuer` and measures the person-row fill over the whole table; `AMBIT_STEPS_BENCH_SEEDED=1 go test ./internal/console -run TestStepsEraseCost -v` measures `FindErasedIdentity` and `EraseSteps` on one person of the seed; `test/stepsavings.sh` runs the bench tests in the cluster's ClickHouse pod with `SAVINGS_BENCH=1`. `AMBIT_STEPS_BENCH_PER_DAY` sets the calls a day. The test prints `MEMORY` (the memory of the server when it starts), `QUERYLOG` (the memory of each query, with the memory of the server before the request and its highest), `EXPORTS` (three exports at once, with 3 slots and with 1) and `STOPPED` (the requests that did not answer 200, and the queries that ClickHouse stopped at its memory limit); run it three times, with a restart of ClickHouse before each run, to count the stops.

## Content download (capture)

A download of captured content (`capture.enabled`) holds one step in the console's memory, not the file. The console reads the rows of one step, opens them, writes the step into the gzip stream and drops it. It builds the file twice: the first pass writes into a hash only (this gives the size, the SHA-256, the counts and the SHA-256 of each line for the record); after the record is written, the second pass builds the same bytes while the file is sent. The cost is that the rows are read and decrypted twice. Both passes measure the retention at one time (the time of the request), not at the clock of the database in each pass, and the second pass compares each line with the first pass before it sends the line. If the rows changed between the two passes (a step arrived, or a person was erased), the second pass ends at the first line that differs: the connection ends before the file is whole, and the console logs it. A file that was whole never has another SHA-256 than the record. It never holds a step that the record does not list. The console container keeps its limit of 128Mi.

**At most 2 builds at once.** A view and a download are builds of content. The console runs at most 2 at the same time (1 when `capture.maxItemBytes` is `2Mi` or more). A third request is answered `503` with `Retry-After: 5` and writes no record. A build keeps its place until its answer is written, and every answer has one deadline from the start of the request: 5 minutes for a view, 30 minutes for a download. A client that reads more slowly than that has its answer ended and the place given back. Without the limit, many requests for large steps at the same time could use more than the 128Mi of the container.

- **Measured**: one download of the whole window, 5, 20 and 64 MB of English-like text in steps of 330 KB (the file of 64 MB of text is 12 MB). The Go heap in use during the request rose by 10 MB in all three cases (`TestADownloadHoldsOneStepInMemory`, with `AMBIT_TEST_CAPTURE_MB` = 5, 20 and 64, the garbage collector set to 5 % so that garbage does not count). The test fails above 32 MB. Before the change the same download of 64 MB needed about 194 MB.
- **What the figure holds**: the gzip writer (a little over 1 MB) and one step. The memory of a step depends on `capture.maxItemBytes`: one step is at most five parts (prompt, answer, tool calls, arguments, result), and a part is at most `capture.maxItemBytes`, 8 MiB at most. While a step is built the console holds its sealed rows, the five opened texts, and the answer or the line that encodes them, so a step of the largest size needs a multiple of its text, not the text alone (the earlier figure of about 40 MB was only the texts). The test `TestTheLargestStepStaysUnderItsFigure` opens a step of five parts of 8 MiB (40 MiB of text) and fails when the heap in use grows by more than **130 MB**. With the default `capture.maxItemBytes` of 256 Ki the largest step is five parts of 256 KiB (1.25 MiB of text), and the figure is a few MB. With `capture.maxItemBytes` of `2Mi` or more the console allows one build at a time, because two such builds would not fit the 128Mi of the container. The chart sets the memory limit of the console container to 128Mi (there is no Helm value for it) and `GOMEMLIMIT` to 102MiB (80 percent of it, as for `ambit-capture`), so that the Go heap is collected before the container is stopped. The test measures the live heap with the collector at 5 percent, which is lower than the container's peak. Even one step of the largest size can need more than the container has, and the console is then stopped for memory when it opens that step. If admins read content, keep `capture.maxItemBytes` below `2Mi`.
- **What this is not**: the figure is measured in one Go process with a fake store, not in a container on a cluster with ClickHouse. It does not include the console's usual memory or ClickHouse's answer buffer for one step's rows.

## Capture receiver memory

`ambit-capture` keeps the text of a call in memory until it is masked. Its two budgets follow `capture.memoryLimitMiB`: 20 percent for texts that wait to be masked, counted with the size of the tree that masking builds (about 4 times the text, and about 85 times for a long array of numbers), and 20 percent for sealed rows that wait to be written. A single export is at most the limit divided by 16 (at most 64 MiB), and 2 to 16 exports are read at the same time. These are the rules the unit tests check (`TestLimitsFollowTheMemoryLimit`); the factors are estimates that err on the high side, not measurements of a running pod. The numbers for 256, 1024 and 4096 MiB are in [Concepts](concepts.md#sessions-and-capture).

| `capture.memoryLimitMiB` | Texts waiting | Rows waiting | Largest export | Exports read at once |
|---|---|---|---|---|
| 256 | 51 MiB | 51 MiB | 16 MiB | 2 |
| 1024 (default) | 205 MiB | 205 MiB | 64 MiB | 2 |
| 4096 | 819 MiB | 819 MiB | 64 MiB | 6 |

Before this change both budgets were fixed at 256 MiB and each connection could read 8 exports of 64 MiB, whatever the limit.

## Storage per call

How much ClickHouse disk one call record needs, measured on 2026-12-10 with the test `TestStorageMeasure` (`internal/console/storage_measure_test.go`). The sizing table in [Install](install.md#clickhouse-disk-size) uses these numbers.

- **Data**: 1,000,000 call records of one day, loaded into `otel_logs` through the real insert path, so the views filled `ambit_calls_daily_v3` and `ambit_steps_v1` at the same time. Each record has about 45 attributes (the access-log attributes of the chart's policy and agentgateway's own fields); 1,500 actors, 5 servers, 30 tools, 8 models of 4 providers; 55 % model calls and 45 % tool calls, 3 % refused, 2 % failed. The resource columns of `otel_logs` stay empty in the seed; in a real install they hold the same few values in every record and cost almost nothing.
- **ClickHouse**: the pinned image 26.3.36.6 at the time (26.3.78.119 when this was measured, 26.3.80.13 in 0.9.0), in a container limited to 1,536 MiB (the chart's limit then; the size on disk does not depend on it) with the chart's `clickhouse-low-memory.xml`. `otel_logs` has the collector's own schema (`PARTITION BY toDate(Timestamp)`, ZSTD(1) on the text and map columns), created by OpenTelemetry Collector 0.161.0 from the chart's exporter settings, which was the pinned version when this was measured. Collector 0.167.0 creates a new table with ZSTD(3) (a little smaller, a little slower to write); a table that exists keeps its codecs.
- **Method**: after the load every table was merged to one part (`OPTIMIZE TABLE ... FINAL`); the bytes are the sums of `bytes_on_disk` (compressed) and `data_uncompressed_bytes` of the active parts in `system.parts`.
- **Limit of the numbers**: the seed is synthetic. A real install has less repetitive values (longer paths, more different user agents, request IDs), so measure your own table with the query below after a week of use.

| Table | Rows for 1,000,000 calls | On disk | Per call on disk | Per call, uncompressed |
|---|---|---|---|---|
| `otel_logs` (the audit records) | 1,000,000 | 198,906,578 B (190 MiB) | 198.9 B | 778.0 B |
| `ambit_steps_v1` (Sessions) | 1,000,000 | 53,792,795 B (51 MiB) | 53.8 B | 181.7 B |
| `ambit_calls_daily_v3` (Usage summary) | 134,201 | 3,377,106 B (3.2 MiB) | 3.4 B | 20.8 B |
| **Together** | | **256,076,479 B (244 MiB)** | **256.1 B** | 980.5 B |

The summary table holds one row for each different combination of day, person, key, model, server, tool and outcome, so its size per call falls when the same people repeat the same calls and grows when they do not. The three older Savings summary tables are small and are not in the sum.

| Table | Rows for 1,000 captured calls | Per 1,000 captured calls on disk | Status |
|---|---|---|---|
| `ambit_capture_v1` (content capture) | 11,546 (3,203 with text, 8,343 references to a message stored before) | **3.17 MB** (3,171 B for each call) | Measured on 2026-12-11 on ClickHouse 26.3.36.6, 50,000 captured calls, one part for each window and day after `OPTIMIZE TABLE ... FINAL`. It is added only for the calls inside a capture window, and replaces nothing above. |

How the capture row was measured: the test `TestCaptureStorageMeasure` (`internal/capture/storage_measure_test.go`, off unless `AMBIT_CAPTURE_STORAGE_MEASURE=1`) makes rows as `ambit-capture` does (zstd, then the seal to the window's key, one row for each text, a reference row for each prompt message that was stored before) and writes them with the receiver's own insert into a table made by the same DDL. The texts are slices of this repository's documents and Go files, so the size depends on the text of your calls. The shape of the calls: 55 % model calls in conversations of 10 calls (the system message once, then the last answer and the new user message of each call are stored, and every older message is a reference row; an answer of 0.5 to 5 KB, a user message of 0.2 to 3 KB, 30 % of the answers call a tool), and 45 % tool calls (arguments of 0.1 to 0.6 KB and a result of 0.5 to 12 KB). That is 5.1 KB of plain text for each call, 2.8 KB after zstd and the seal, and 3.2 KB on disk: about 0.6 B on disk for each byte of plain text, plus the rows that point to older messages. Sealed text cannot be compressed again by ClickHouse, so a text that compresses less (already compressed data, base64) takes more, and a text that is shorter takes less. A long conversation costs more rows for each call (every older message is a reference row of a few tens of bytes). The window's size limit (`capture.maxBytesPerWindow`) counts a fixed 32 B for each row besides its sealed bytes (0.8.0 counted 128 B, and 0.8.2 changed it to 32 B); the measured cost of the other columns is 29 B for each row, so the count is now close to the disk use. With the call shape above the limit counts about 3.2 KB for each call (2.8 KB + 11.5 rows x 32 B) and the rows take about 3.2 KB on disk, so a window stops when its rows take about as much as `capture.maxBytesPerWindow` (with 128 B it counted about 4.3 KB for each call and stopped at about 73 percent of the limit). The count is checked every 30 seconds, and the real disk use of a window can be a little above or below the limit when it stops. Both the receiver and the console count a row with the same constant (`RowCost` in `internal/capture/schema.go`).

To measure your own install, run in the ClickHouse pod (the password stays in the pod):

```sh
kubectl -n ambit-system exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --query "SELECT table, sum(rows), sum(bytes_on_disk) FROM system.parts WHERE active AND database = '"'"'otel'"'"' GROUP BY table"'
```

Repeat the measurement: start the pinned ClickHouse, create the database `storage_measure` (the test drops the tables in it and creates its own), let the collector create `otel_logs` in `otel`, save `SHOW CREATE TABLE otel.otel_logs FORMAT TSVRaw` to a file, and run `AMBIT_STORAGE_MEASURE=1 AMBIT_TEST_CLICKHOUSE_ADDR=<host:8123> AMBIT_TEST_CLICKHOUSE_USER=... AMBIT_TEST_CLICKHOUSE_PASSWORD=... AMBIT_TEST_OTEL_LOGS_DDL=<that file> go test ./internal/console -run TestStorageMeasure -v` (about 1 minute; `AMBIT_STORAGE_CALLS` sets the number of calls). The test prints one line for each table.

## What was measured

A request through Ambit takes the time of the direct request plus the time the gateway adds: the check of the token or personal key, the access rule, the budget check, the audit record, and for MCP the guard (masking and, if it is on, compression). To see only that added time, the model and the MCP server are small test servers with no real model or app behind them, and each case through the gateway is compared with a separate measurement of direct requests to the same test server.

| Case | Request | Path |
|---|---|---|
| `llm-direct` | `POST /v1/chat/completions` to the mock model server (`test/llm/mock.yaml`) | Directly to the mock, no gateway. The baseline for the two model cases. |
| `llm-jwt` | The same request | Through the gateway, with a company token (a JWT from the test identity provider, Keycloak). |
| `llm-key` | The same request | Through the gateway, with a personal API key (`ambit_...`). |
| `mcp-direct` | `tools/call` of `get_rows` (50 JSON rows, about 10 KB, one email address) on the test MCP server `crm` (`test/crm`) | Directly to the server, no gateway. The baseline for the two MCP cases. |
| `mcp-mask` | The same call | Through the gateway and the guard. The guard masks the email address. |
| `mcp-compress` | The same call | As `mcp-mask`, with `resultCompression: lossless` on the Server. The guard also compresses the result (9,876 to 5,015 bytes). |

What was on in the gateway, as in a company install: audit records (gateway access log to ClickHouse), budgets (one `Budget` for the caller's group, with a limit far above the load, so every model request is checked against Valkey), and MCP protection (the guard). One gateway replica.

Method:

- A pod inside the cluster sends the requests (`test/load`, open loop: it sends at a fixed rate, and a slow answer does not slow the sender). The sender does not cross the Docker port mapping of the laptop, so the numbers do not include it.
- Each run lasts 70 seconds. The first 10 seconds are a warm-up and are not counted. Latency is the time until the first byte of the answer.
- Three fixed rates: 10, 50 and 100 requests per second.
- Three runs of every case at every rate. The runs are interleaved: run 1 of every case and rate, then run 2, then run 3, so a slow change of the machine affects all cases alike.
- A value in the table is the median of the three runs, with the lowest and highest run in brackets. **Added** is the median of the case minus the median of its direct baseline at the same rate; an added time smaller than the spread between runs (of the case or of its baseline) is shown as below noise. A difference of percentiles is an estimate of the added time, not an exact value per request.
- Throughput is the number of answered requests in the measured 60 seconds, divided by 60. Errors counts every answer that was not HTTP 200, in all three runs.

## Reference environment

| Item | Value |
|---|---|
| Computer | Apple Mac mini, M4 Pro (12 CPU cores), 24 GB memory |
| Operating system | macOS 27.0 |
| Docker | Docker Desktop, Docker Engine 29.6.1; the Linux virtual machine has 4 CPUs and 5.8 GiB memory |
| Kubernetes | kind v0.33.0, one node, Kubernetes v1.37.0 |
| Ambit | `feb597b` plus the benchmark script of pull request #389, chart values `charts/ambit/values-kind.yaml` and `test/keycloak/values-sso.yaml` (audit, budgets and MCP protection on), one gateway replica |
| agentgateway | v1.7.0 |
| Other load | The owner's kind cluster (idle) and, for part of the time, test clusters of other work ran in the same Docker virtual machine. This is more noise than in the first measurement, and the results are close to it. |

## Repeat the measurement

`test/bench.sh` sets up what it needs on a local kind cluster with Ambit installed (the test identity provider, the mock model, the test MCP server, a `Budget` and a personal API key), runs every case, and prints the table. At the end it deletes the objects it created, and the objects of `test/protection/objects.yaml`, as steps 9 and compress do. Run it alone on the machine: other work on the same computer changes the numbers.

```sh
make kind-up image install
lockf -k /tmp/ambit-kind.lock test/bench.sh
```

To measure the prompt guard instead (the table under [Prompt guard](#prompt-guard), about 30 minutes): `lockf -k /tmp/ambit-kind.lock env SUITE=guard test/bench.sh`.

Settings, as environment variables: `SUITE` (`latency`, the default, or `guard`), `RATES` (default `10 50 100`; `10` for `guard`), `RUNS` (default `3`), `DURATION` (default `70s`, warm-up included), `WARMUP` (default `10s`) and `OUT` (a directory for the raw results). A complete run with the defaults took about 65 minutes on the reference machine, setup included.

To measure your own cluster, keep the method: send from a pod in the same cluster, and compare each case with a direct request to the same server.

## What these numbers do not show

- The time of a real model. A model answer takes from hundreds of milliseconds to many seconds; the time the gateway adds is small next to it. The time of the provider's network is not in these numbers.
- A cluster with several nodes, several gateway replicas, or a network between the client and the cluster.
- The highest rate the gateway can carry. The rates here are fixed, and all parts (the gateway, the test servers, the sender, Keycloak and ClickHouse) share 4 CPUs.
- Streaming answers, and MCP results much larger than 10 KB. Large prompts are measured only with and without the prompt guard (above). The guard's time grows with the size of a result.
