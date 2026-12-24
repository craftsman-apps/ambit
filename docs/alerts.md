---
title: "Alerts: Prometheus alerts for Ambit, with a first step"
sidebar_label: Alerts
description: The alerts that the Ambit chart installs for the Prometheus Operator, when each one fires and the first step to take. Turn them on with alerts.enabled.
---

# Alerts

With `alerts.enabled: true` the chart installs a `PrometheusRule` and a `PodMonitor` for the Prometheus
Operator. The rules read kube-state-metrics and cAdvisor (kube-prometheus-stack installs both), the
collector's own metrics, the guard's `ambit_guard_compress_*` metrics, the console's `ambit_console_audit_send_failures_total`, the console's budget metrics `ambit_budget_used_ratio{budget,limit}`, `ambit_budget_store_write_ok` and `ambit_budget_store_ping_ok` (with `limits.enabled`), and (with `notifications.enabled`) the console's `ambit_console_notify_total`. The console's metrics port (8084) is open to the whole cluster, now also when only `limits.enabled` is on. `ambit_budget_used_ratio` shows the names of the Budgets and how much of each group limit is used, without amounts and without persons. The collector in the chart writes its own counters without the suffix `_total` (for example `otelcol_exporter_send_failed_log_records`); the alerts read both forms, so a collector that is set to write the suffix works too. Set `alerts.labels` to the labels your Prometheus selects rules and monitors by:

```yaml
alerts:
  enabled: true
  labels: { release: kube-prometheus-stack }
```

The alerts of agents (`AmbitAgentStopNotConfirmed`, `AmbitStopPolicyDegraded`) and of OAuth sign-in (`AmbitHydra*`, `AmbitOAuth*`, and the values `alerts.oauth.*`) are new in 0.6.0 and experimental: their names and values may change in a later release, with an upgrade note.

| Alert | Severity | Fires when | First step |
|---|---|---|---|
| AmbitContainerRestarting | warning | a container restarted 2 or more times in 30 minutes | `kubectl -n <ns> describe pod <pod>`: read Last State |
| AmbitContainerOOMKilled | warning | a container was killed at its memory limit and restarted in the last 30 minutes | raise its limit in the chart values, or find what grew (below) |
| AmbitMemoryNearLimit | warning | a container used over 90% of its memory limit for 15 minutes | as above, before the kill |
| AmbitWorkloadUnavailable | warning | a Deployment or StatefulSet had fewer ready pods than it should for 10 minutes | `kubectl -n <ns> get events --sort-by=.lastTimestamp` |
| AmbitGuardCompressionFailing | warning | result compression of a server had an error or ran out of time in the last 30 minutes (only with `protection.enabled`). No call failed: the guard passed the original text | set `resultCompression.mode: off` on the Server if it continues, and read `kubectl -n <ns> logs deploy/ambit-guard` |
| AmbitGuardRecordsDropped | warning | the guard dropped compression records in the last 30 minutes (only with `protection.enabled` and `evidence.enabled`). No call failed. The Savings figures are lower than the real ones | `send_failed`: the collector was not reachable, read `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200`. `queue_full`: more records than the guard can send. `no_groups`: the gateway sent no groups for the call |
| AmbitBudgetStoreDown | critical | the ratelimit service or Valkey had no ready pod for 1 minute (only with `limits.enabled`) | with `FailClosed` the gateway refuses LLM and MCP requests; with `FailOpen` requests pass uncounted |
| AmbitBudgetReached | warning | a Budget's group limit in its day, week or month window is above its limit for 1 minute (`ambit_budget_used_ratio{budget,limit}` above 1). The labels name the Budget and the limit (`group:dollars:month`, `group:requests:day`, ...) (only with `limits.enabled`). New requests of the group are refused until the window starts again | raise the limit, or wait; see the Budget and its use on the Budgets page ([Budgets](budgets.md)). The threshold messages are separate: [Notifications](notifications.md#budget-alerts) |
| AmbitBudgetStoreWriteFailing | warning | the budget counter store answered `INFO persistence` with a failed append-file write or rewrite for 1 minute (`ambit_budget_store_write_ok` is 0; no value when persistence is off or the store refuses `INFO`) (only with `limits.enabled`). Budgets still work from memory, so nothing is refused now; a restart of the store can lose the day, week and month counters | check the disk and memory of the counter store: `kubectl -n <ns> logs statefulset/ambit-valkey`, or the external store when `limits.valkey.external.address` is set ([Budgets](budgets.md#alerts-when-a-limit-is-reached)) |
| AmbitBudgetStorePingFailing | critical | the budget counter store did not answer `PING` with `PONG` within 3 seconds, or answered with an error, except `NOPERM` (which is unknown: no value and one log line), for example a full disk with `appendfsync everysec`, a volume that hangs, or a file that is still loading, for 1 minute (`ambit_budget_store_ping_ok` is 0; only with `limits.enabled`). A store that looks Ready can fail this way; the signal also covers an external store and works when the store refuses `INFO` | check the disk, volume and log of the counter store: `kubectl -n <ns> logs statefulset/ambit-valkey`, or the external store when `limits.valkey.external.address` is set. With `FailClosed` the gateway refuses LLM and MCP requests until it works; with `FailOpen` requests may pass uncounted ([Budgets](budgets.md#alerts-when-a-limit-is-reached)) |
| AmbitAuditLogsDropped | critical | audit records failed to reach ClickHouse (`exporter="clickhouse"`: failed sends, and batches that its full queue did not take), or the collector refused them at its receiver (`receiver="otlp"`, near its memory limit), in the last 10 minutes (only with `evidence.enabled`). A counter that the collector creates at its first failure is reported for 10 minutes after it first appears; after one failed scrape of the collector's metrics, an old counter is not reported again as a new one. A failed OTLP export does not fire it: see AmbitAuditExportFailing | check ClickHouse first: `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200` |
| AmbitAuditSenderRefused | warning | the collector refused records from a sender that did not send the right token in the last 10 minutes, and this lasted 15 minutes (only with `evidence.enabled`; it also fires for a sender that is refused only every few minutes, and it stays quiet for the refusals of old pods that an upgrade replaces). Records of that sender are lost. The gateways have no counter of their own for this, so this alert is the only place where a refused gateway shows. The collector counts it only at metrics level `detailed`, which the chart sets | check that the Secret `ambit-otel-collector-token` exists (`kubectl -n <ns> get secret ambit-otel-collector-token`), that the policy is attached (`kubectl -n <ns> get agentgatewaypolicy ambit-otel-collector-auth`: Accepted and Attached), and the log of the sender. The first seconds of an install do not fire it (the senders keep their records until the token exists). A pod that is not one of Ambit's senders cannot send records: that is the intended answer. See [Audit](audit.md#who-can-write-records-and-with-which-clickhouse-user) |
| AmbitAuditCollectorDown | critical | the collector `ambit-otel-collector` has had no available pod for 2 minutes, or its Deployment does not exist (only with `evidence.enabled`; the second case needs kube-state-metrics with its Deployment series (`kube_deployment_status_replicas_available`), which must show at least one Deployment of the cluster: without them every series is missing, and the alert stays silent). The gateways drop their records without counting them; Ambit's own components try again for 60 seconds (queues of up to 5,000 records or 16 MiB), then drop and count them: the records are lost, not delayed | `kubectl -n <ns> describe pod -l app.kubernetes.io/name=ambit-otel-collector` and `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200` (also `-c export-ca` when `evidence.export.otlp.tls.caSecret` is set) |
| AmbitAuditGap | warning | the console counted a time in which audit records can be missing, in the last 10 minutes (only with `evidence.enabled`): a part of the audit path stopped without a clean end, or no collector was ready. Nobody can count the lost records | the Audit page shows the times; `kubectl -n <ns> logs deploy/ambit-console` names them too. Read why the part stopped: `kubectl -n <ns> get pods` and `describe pod` (Last State). See [Times with missing records](audit.md#times-with-missing-records) |
| AmbitAuditQueueWaiting | warning | a collector pod's queue for ClickHouse has not been empty for 15 minutes (only with `evidence.enabled`). ClickHouse is slow, away or refuses writes; records wait in the queue (up to 64 MiB per pod). A stop of that pod loses them; nothing is counted until the queue is full or the memory limiter refuses records (`AmbitAuditLogsDropped`) | check ClickHouse first: `kubectl -n <ns> get pods -l app.kubernetes.io/name=ambit-clickhouse`, `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-clickhouse`, and the collector: `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200` |
| AmbitAuditExportFailing | warning | the OTLP export (`evidence.export.otlp`) could not deliver records in the last 10 minutes: sends that failed after the retries, or batches that the full export queue dropped (only with `evidence.enabled` and the export on). ClickHouse has every record: the Audit page is complete and nothing is lost, only your monitoring misses them | the receiver, the header Secret and the CA Secret: `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200` has the failed sends; `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector -c export-ca --prefix --tail=200` says whether the CA Secret was used. See [Send records to your monitoring](audit.md#send-records-to-your-monitoring) |
| AmbitConsoleAuditSendFailed | warning | the console could not send records of MCP app requests, approvals, denials, refused attempts or console test presses to the collector in the last 30 minutes (only with `evidence.enabled`). The requests and decisions happened; the Audit page and `otel_logs` miss these records | the `ServerRequest` objects still hold the requests and decisions: `kubectl -n <ns> get serverrequests`. Read why: `kubectl -n <ns> logs deploy/ambit-console`, then check the collector |
| AmbitConsoleNotifyFailing | warning | a notification try failed or a message was lost (queue full) in the last hour, and no message was sent in that hour (only with `notifications.enabled`). The channel gets no messages | read the last failure on Settings → Dependencies. An answer of 403, 404 or 410 usually means the webhook was removed. Check the address in the Secret and that the receiver is reachable: [Notifications](notifications.md) |
| AmbitAuthAuditSendFailed | warning | `ambit-auth` could not send records of refused sign-ins, consents, token requests or rate limits to the collector in the last 30 minutes (only with `evidence.enabled`). The refusals happened; the Audit page and `otel_logs` miss these records | the pod log of `ambit-auth` has a line for each refusal that was recorded, and a summary line for repeats that were not: `kubectl -n <ns> logs deploy/ambit-auth`. Check the collector |
| AmbitControllerRecordsDropped | warning | the controller dropped access snapshot records in the last 30 minutes (only with `evidence.enabled`). The rules were applied; an access review export for this time has a gap until the next change or the daily record at 00:05 UTC | `send_failed`: the collector was not reachable, read `kubectl -n <ns> logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200`. `queue_full`: more records than the controller can send. `too_large`: the AccessRules together are larger than 1 MiB, read `kubectl -n <ns> logs deploy/ambit-controller` |
| AmbitControllerFailing | warning | Every pass of the Ambit controller ends with an error: changes of access rules, budgets and models may not be applied. A pass also ends with an error when only the status of one object could not be saved. A single error, a conflict that a later pass gets past, or a restart does not fire | No pass has succeeded for 15 minutes. Read the error: `kubectl -n <ns> logs deploy/ambit-controller --tail=100 \| grep -i error`. If the error says `parsing time`, see [Correct a wrong date](#correct-a-wrong-date). |
| AmbitAgentStopNotConfirmed | critical | an agent stop was requested more than 60 seconds ago and the named Gateway has not accepted the stop policy. The agent's keys are deleted, but the Gateway may still serve a token or a key it already knows | `kubectl -n <ns> get agentgatewaypolicy \| grep ambit-agent-stops`; `kubectl -n <ns> logs deploy/ambit-controller`; check the agentgateway controller. The agent stays in state `stopping` until the Gateway confirms |
| AmbitStopPolicyDegraded | critical | the stop list could not be turned into gateway policies (more than 1,000 entries, or an unreadable list). The last stop policies stay in force; new stops are not applied | `kubectl -n <ns> get configmap ambit-agent-stops-ack -o yaml` (field `degraded`) |
| AmbitHydraNotReady | critical | no Hydra pod was ready for 2 minutes (only with `oauth.enabled`). Nobody can connect a platform or refresh a connection; calls with an access token that was already issued work for up to 15 minutes | the database first (Hydra is not ready when it cannot reach it): `kubectl -n <ns> logs ambit-hydra-0 -c hydra`, `-c check-database`; then [Outage](oauth.md#outage) |
| AmbitOAuthTokenErrors | critical | more than 5% of the requests to Hydra's public endpoints (`/oauth2/token`, `/oauth2/revoke`, the key list) answered 5xx for 5 minutes, with at least one request every 50 seconds (only with `oauth.enabled`). Read from the Gateway's own request counter (`agentgateway_requests_total`, route `ambit-auth-hydra`), through the PodMonitor `ambit-public-gateway` | Hydra and its database, as above |
| AmbitHydraJanitorFailed | warning | a run of the clean-up job `ambit-hydra-janitor` failed and did not succeed on a retry (only with `oauth.enabled`). Expired tokens stay until the next run | `kubectl -n <ns> logs job/<job name>`: the usual cause is the database address or password |
| AmbitHydraJanitorStale | warning | the clean-up has not succeeded for `alerts.oauth.janitorMaxAgeHours` (6) hours, or never did although its CronJob is older than that (only with `oauth.enabled`; raise the value if you change `oauth.janitor.schedule`) | `kubectl -n <ns> get cronjob ambit-hydra-janitor` |
| AmbitOAuthDatabaseBackupOld | warning | **your** expression says that the newest backup of Hydra's database is older than `alerts.oauth.backupMaxAgeHours` (26) (only when `alerts.oauth.backupAgeSecondsExpr` is set) | your backup system; [Backup](oauth.md#backup) |
| AmbitOAuthDatabaseConnectionsHigh | warning | **your** expression says that more than `alerts.oauth.connectionsMaxRatio` (0.8) of the database's connections are in use (only when `alerts.oauth.connectionsUsedRatioExpr` is set) | [Pool sizing](oauth.md#pool-sizing) |

## Correct a wrong date

The controller cannot work when the status of an object holds a date that it cannot read. Its log says `parsing time` with the wrong
date, but not the name of the object. Find the date in the output of this command:

```sh
kubectl -n <ns> get servers,budgets,capturewindows -o yaml
```

A correct date looks like `2026-12-25T01:00:00Z`. Only `status.toolsReadAt` of a `Server` has six more digits:
`2026-12-25T01:00:00.000000Z`. Correct a `Server` with this command, and a Budget with `edit budget <name>`:

```sh
kubectl -n <ns> edit server <name> --subresource=status
```

Only the console account may write a capture window, so a cluster admin writes the corrected status as that account (kubectl 1.35 or
newer):

```sh
kubectl -n <ns> get capturewindow <name> -o yaml > window.yaml
# correct the date in window.yaml, then:
kubectl -n <ns> replace --subresource=status -f window.yaml \
  --as=system:serviceaccount:<ns>:ambit-console \
  --as-user-extra=authentication.kubernetes.io/pod-name=repair
```

Then restart the controller: `kubectl -n <ns> rollout restart deploy/ambit-controller`.

## The database alerts (OAuth, experimental)

Ambit cannot see inside your database, so the last two alerts above read **your** metrics. Put a PromQL expression in the values, and the alert
exists; leave it empty and there is none. The names depend on your database and its exporter. These are examples, **not tested by Ambit**:

```yaml
alerts:
  enabled: true
  oauth:
    # seconds since the newest backup
    backupAgeSecondsExpr: 'time() - max(cnpg_collector_last_available_backup_timestamp)'     # CloudNativePG
    backupMaxAgeHours: 26
    # the share of the database's connections in use, from 0 to 1
    connectionsUsedRatioExpr: 'sum(pg_stat_activity_count) / max(pg_settings_max_connections)'  # postgres_exporter
    connectionsMaxRatio: 0.8
```

For a managed service, use the metric that the service publishes: the age of its newest automatic snapshot or backup, and its
connection count against its limit (Amazon CloudWatch, Google Cloud Monitoring and Azure Monitor each have both). The rule fires when the
expression stays above its limit for 10 minutes. Test it once: set the limit low and see the alert fire.

## Metrics of the capture receiver without an alert

With `capture.enabled`, `ambit-capture` publishes metrics on port 8081. One of them has no alert, so that a port scan does not wake anyone; add your own rule if you want one:

| Metric | What it counts | First step |
|---|---|---|
| `ambit_capture_connections_refused_total{reason}` | Connections that failed the TLS handshake. `reason` is `no certificate` (the client sent none), `unknown CA` (the client certificate is not signed by the CA in `ambit-capture-ca`), `expired` (the client certificate has ended or is not valid yet) or `other` (any other failed handshake, for example a client that does not trust the receiver). A client that closes the connection before it sends anything is not counted. | `kubectl -n <ns> logs deploy/ambit-capture`: a warning with the address of the peer and the reason, at most one for each reason every 10 seconds. A gateway that is refused all the time means that the policy `ambit-capture-tls` or the Secret `ambit-capture-client` is wrong; see [Content capture](guides/content-capture.md#if-something-goes-wrong). |

What each reason usually means: `no certificate`: the gateway does not send the client certificate (the policy `ambit-capture-tls` has no `backend.tls.mtlsCertificateRef`, or the sender is not the gateway). `unknown CA`: the sender holds a certificate of another CA, or has not read the new CA bundle yet (after a CA change, see [Content capture](guides/content-capture.md#when-the-ca-of-the-hop-is-replaced)). `expired`: the certificate rotation did not reach the sender, so the gateway still presents an old client certificate. `other`: a client that does not trust the receiver (check the CA and the host name in the policy), or a scan.

To be told, add your own rule. This one fires when a sender is refused for one of the first three reasons during 10 minutes:

```yaml
- alert: AmbitCaptureConnectionsRefused
  expr: sum by (namespace, pod) (increase(ambit_capture_connections_refused_total{reason=~"no certificate|unknown CA|expired"}[10m])) > 0
  for: 10m
  labels: { severity: warning }
  annotations:
    summary: "ambit-capture refuses connections at the TLS handshake"
```

## Finding what grew

Memory per container: `kubectl -n <ns> top pods --containers`. Known causes:

- **Collector:** it holds failed batches for retry while ClickHouse refuses writes, up to 64 MiB, and
  refuses new records above 75% of its limit. Lost records raise AmbitAuditLogsDropped; the cause is
  usually ClickHouse.
- **ClickHouse:** `kubectl -n <ns> exec ambit-clickhouse-0 -- clickhouse-client -q "SELECT metric, value
  FROM system.metrics WHERE metric = 'GlobalThread'"`. The chart's settings keep it near 90 threads; many
  more means its thread pools were changed.
- **Gateway:** about 7 KiB per open MCP session, dropped after 30 minutes without use. With more than one gateway pod, a
  session that a client closes (HTTP DELETE) is dropped only in the pod that receives the DELETE; a pod that served the
  session earlier keeps its copy until it has not used it for 30 minutes. So under steady MCP traffic the memory of a gateway
  pod rises for the first 30 minutes and then levels off; it is not a leak. Measured on kind with three pods and about 36 new
  sessions a minute, each closed: 12 MiB at the start, 19 MiB after 35 minutes, then between 17 and 20 MiB for the next 75
  minutes (issue #383). Size `gateway.resources.limits.memory` for the level, not for the first minutes. The level is the
  pod's own memory plus 30 minutes of the sessions that the pod served; it grows with the number of new sessions a minute.
  Memory that keeps rising after more than 40 minutes of constant traffic needs another explanation.