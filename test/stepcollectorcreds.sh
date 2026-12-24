#!/usr/bin/env bash
# The collector's credentials on kind (FX14-b and FX14-c, docs/audit.md "Who can write records"):
#   0  upgrade from the previous release (default 0.8.2) with evidence on and traffic running: one `helm upgrade`, no manual step.
#      The records from before the upgrade are all still there, none of them is written twice (a record is written twice outside
#      a ClickHouse restart: that fails; inside the restart window it is printed, see "A record that is written twice"), the collector now logs in as
#      ambit_collector (the old pod wrote as ambit until then), every materialized view has SQL SECURITY DEFINER, and the Usage
#      summary keeps counting. Then one rollback to the previous release (with the documented steps of test/stepaudit.sh): records
#      keep arriving, as the user ambit. Then the upgrade again.
#   1  a sender without the token is refused: a pod with the labels of every sender of the NetworkPolicy, with no token and with a wrong
#      token, gets grpc-status 16 (Unauthenticated); the collector counts it (rpc_server_call_duration_count, UNAUTHENTICATED); the
#      expression of the rendered alert AmbitAuditSenderRefused, run by a Prometheus on this computer against the collector's own metrics,
#      returns the refusal. A pod with the right token is accepted (the token of this test cluster is read from its own Secret).
#   2  the collector's user cannot read or change anything: SELECT, ALTER DELETE, TRUNCATE, DROP, CREATE TABLE, another database, the user
#      list and a grant are all refused; its inserts are what fills the summary tables.
#   3  the records of every sender arrive as before (the gateway, the console, the guard is covered by test/stepcompress.sh and
#      test/stepevidence.sh): the console's refusal records are in otel_logs; the summary views work for the console.
# Reinstalls Ambit: run under the shared kind lock, on a cluster of your own with its own kubeconfig (docs/maintainers/step-tests.md):
#   lockf -k /tmp/ambit-kind.lock sh -c 'KIND_CLUSTER=<name> make image install && test/stepcollectorcreds.sh'
#   AMBIT_PREVIOUS_VERSION  the release to upgrade from (default 0.8.2)
#   AMBIT_EXTRA_VALUES      extra values for this checkout's chart (for example another image tag)
#   CRED_STEPS              "0" (upgrade and rollback), "1" (steps 1-3 on the installed chart) or "0 1" (default)
#   CRED_INJECT_DUP         "1": step 0d copies one record from before the upgrade, and the duplicate check must fail (a check of the check)
#   CRED_INJECT_WRITE       "1": step 0b writes one row into otel_logs as the user ambit, and the writer check must fail (a check of the check)
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
PREV=${AMBIT_PREVIOUS_VERSION:-0.8.2}
LLM=${AMBIT_LLM_URL:-http://llm.localtest.me:$HOST_PORT}
PORT=(); [[ "$HOST_PORT" != 8080 ]] && PORT=(--set "gateway.port=$HOST_PORT")
NEW=(-f charts/ambit/values-kind.yaml ${AMBIT_EXTRA_VALUES:+-f "$AMBIT_EXTRA_VALUES"} --set evidence.enabled=true --set "console.url=$BASE" ${PORT[@]+"${PORT[@]}"})
TRAFFIC=""; PROM=""; PF=""
cleanup() {
  [[ -n "$TRAFFIC" ]] && kill "$TRAFFIC" 2>/dev/null || true
  for _pf in $PF; do kill "$_pf" 2>/dev/null || true; done
  [[ -n "$PROM" ]] && docker rm -f "$PROM" >/dev/null 2>&1 || true
  kubectl -n "$NS" delete pod -l ambit-test-probe=cred --ignore-not-found --wait=false >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
# chc SQL: the same as the collector's user (the password of this test cluster, read from its own Secret, goes in through the environment of the pod's shell)
chc() { local pw; pw=$(kubectl -n "$NS" get secret ambit-otel-collector-clickhouse -o jsonpath='{.data.password}' | base64 -d)
  kubectl -n "$NS" exec ambit-clickhouse-0 -- env "CPW=$pw" sh -c 'clickhouse-client --user ambit_collector --password "$CPW" -q "$0"' "$1" 2>&1; }
utc() { date -u +"%Y-%m-%d %H:%M:%S"; }
want() { [[ " ${CRED_STEPS:-0 1} " == *" $1 "* ]]; }
col_pods() { live_pods "$NS" -l app.kubernetes.io/name=ambit-otel-collector --field-selector=status.phase=Running; }
col_pod() { col_pods | sed -n 1p; }
# wait_collectors: every desired collector pod (old releases: 1, this chart: 2) is running and no old pod is left.
wait_collectors() {
  local end=$((SECONDS + 120)) want have
  while (( SECONDS < end )); do
    want=$(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.replicas}' 2>/dev/null || true)
    have=$(col_pods | wc -l | tr -d ' ')
    [[ -n "$want" && "$have" == "$want" ]] && return 0
    sleep 2
  done
  return 1
}
# one request that the gateway refuses (no token): it still writes a record. Prints the HTTP status.
req() { curl -s -o /dev/null -w '%{http_code}' -m 5 -H 'Content-Type: application/json' -d '{"model":"none","messages":[]}' "$LLM/v1/chat/completions" || true; }
gateway_rows() { ch "SELECT count() FROM otel.otel_logs WHERE ServiceName = 'ambit' AND Timestamp >= '$1'" 2>/dev/null || echo 0; }
# A record that is written twice. The claim of step 0 is that no record from before an upgrade is lost or written twice, and that nothing is
# written twice outside a ClickHouse restart. A helm upgrade or rollback restarts ClickHouse (a new image or environment); the collector's
# exporter sends with async inserts, and a batch that ClickHouse flushed while it stopped can be sent again after the restart (#1136, at
# least once). So duplicates inside a "restart window" are printed and not counted; every other duplicate fails.
#   the window: from the start of the helm command (less the collector's batch timeout: a record that waits in the batch when ClickHouse
#   stops is a little older than the command) until the new ClickHouse pod is Ready, plus the exporter's retry period; both are read
#   from the collector's configuration, with the exporter's default (30 s) when it sets none.
collector_cfg() { kubectl -n "$NS" get cm "$(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.template.spec.volumes[?(@.name=="config")].configMap.name}')" -o jsonpath='{.data.config\.yaml}'; }
OUTSIDE="1"   # an SQL condition on Timestamp: true outside every restart window so far
win_open() { WS=$(utc); }   # call right before the helm command
win_close() {               # win_close LABEL: after the helm command and the rollout; prints the window
  local ready wb we cfg RETRY BATCH
  cfg=$(collector_cfg)   # the configuration of the collector that runs now (this chart's, or the previous release's after a rollback)
  RETRY=$(printf '%s\n' "$cfg" | sed -n '/^ *retry_on_failure:/{s/.*max_interval: *\([0-9][0-9]*\)s.*/\1/p;q;}'); RETRY=${RETRY:-30}
  BATCH=$(printf '%s\n' "$cfg" | sed -n 's/.*batch: *{ *timeout: *\([0-9][0-9]*\)s.*/\1/p'); BATCH=${BATCH:-2}
  ready=$(kubectl -n "$NS" get pod ambit-clickhouse-0 -o jsonpath='{.status.conditions[?(@.type=="Ready")].lastTransitionTime}')
  wb=$(ch "SELECT toString(toDateTime('$WS') - INTERVAL $BATCH SECOND)"); we=$(ch "SELECT toString(greatest(parseDateTimeBestEffort('$ready'), toDateTime('$(utc)')) + INTERVAL $RETRY SECOND)")
  OUTSIDE="$OUTSIDE AND (Timestamp < '$wb' OR Timestamp > '$we')"
  echo "$1 restart window: from $wb (helm command at $WS, less $BATCH s batch timeout) to $we (ClickHouse pod Ready at $ready, plus $RETRY s retry period)"
}
# dup_rows CONDITION: the rows that are in otel_logs more than once and match the condition
dup_rows() { ch "SELECT Timestamp, n, a FROM (SELECT Timestamp, count() AS n, any(substring(toString(LogAttributes), 1, 120)) AS a FROM otel.otel_logs GROUP BY Timestamp, toString(LogAttributes) HAVING n > 1) WHERE $1 ORDER BY Timestamp LIMIT 20"; }
dup_count() { ch "SELECT toString(coalesce(sum(n - 1), 0)) FROM (SELECT Timestamp, count() AS n FROM otel.otel_logs GROUP BY Timestamp, toString(LogAttributes) HAVING n > 1) WHERE $1" 2>/dev/null || echo "?"; }
check_dups() { # check_dups LABEL: duplicates inside a restart window are printed, any other duplicate fails
  local inside outside; inside=$(dup_count "NOT ($OUTSIDE)"); outside=$(dup_count "$OUTSIDE")
  if [[ "$inside" != 0 ]]; then
    echo "$1: $inside records were written twice inside a restart window (printed, not a failure; the collector sends a batch again after ClickHouse restarted, #1136): time, count, attributes"
    dup_rows "NOT ($OUTSIDE)"
  fi
  if [[ "$outside" != 0 ]]; then dup_rows "$OUTSIDE" >&2 || true; fail "$1 $outside records are in otel_logs twice outside a restart window"; fi
}
wait_rows() { # wait_rows SINCE N: at least N gateway rows since SINCE, within 120 s
  wait_for 120 "[[ \$(gateway_rows '$1') -ge $2 ]]" || fail "$3: only $(gateway_rows "$1") of $2 gateway records reached ClickHouse in 120 s"
}
# collector_templates: the pod templates of the collector pods that exist now, comma separated
collector_templates() { kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector -o jsonpath='{range .items[*]}{.metadata.labels.pod-template-hash}{"\n"}{end}' | sort -u | paste -sd, -; }
# old_collectors_gone TEMPLATES: no collector pod of these templates is left. A pod that is stopping still sends what it holds, for
# as long as its stop time, and the rollout and wait_collectors do not wait for it.
old_collectors_gone() {
  local out end=$((SECONDS + 180))
  while (( SECONDS < end )); do
    out=$(kubectl -n "$NS" get pods -l "app.kubernetes.io/name=ambit-otel-collector,pod-template-hash in ($1)" -o name) && [[ -z "$out" ]] && return 0
    sleep 2
  done
  return 1
}
# writers_since TIME: the users of the inserts into otel_logs that started after TIME. system.query_log.tables also lists the
# tables a query only reads (the console's copy of calls reads otel_logs), so the written table comes from the query text.
writers_since() {
  ch "SYSTEM FLUSH LOGS" >/dev/null; sleep 8; ch "SYSTEM FLUSH LOGS" >/dev/null
  ch "SELECT DISTINCT user FROM system.query_log WHERE type = 'QueryFinish' AND query_kind = 'Insert' AND replaceRegexpAll(extract(query, '(?i)INSERT[[:space:]]+INTO[[:space:]]+([^[:space:](]+)'), '[^A-Za-z0-9_.]', '') IN ('otel.otel_logs', 'otel_logs') AND query_start_time_microseconds > toDateTime64('$1', 6, 'UTC') ORDER BY user" | tr '\n' ' '
}
ch_now() { ch "SELECT toString(now64(6, 'UTC'))"; }
send_n() { local i; for i in $(seq 1 "$1"); do req >/dev/null; sleep 0.2; done; }

if want 0; then
# 0a · the previous release, with evidence on, and traffic
kubectl apply --server-side --force-conflicts -f deploy/crds/ >/dev/null
command helm upgrade --install ambit-crds charts/ambit-crds -n "$NS" --create-namespace --wait >/dev/null
command helm uninstall ambit -n "$NS" --wait >/dev/null 2>&1 || true
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log --ignore-not-found >/dev/null
kubectl -n "$NS" delete configmap ambit-access-log-base ambit-access-mode --ignore-not-found >/dev/null
# Secrets of an earlier run of this step: the previous release must start without them, as an install from 0.8.2 does.
kubectl -n "$NS" delete secret ambit-otel-collector-token ambit-otel-collector-clickhouse --ignore-not-found >/dev/null
kubectl -n "$NS" delete pvc -l app.kubernetes.io/name=ambit-clickhouse --ignore-not-found --wait=true >/dev/null 2>&1 || true
# CI checks out without tags: fetch the tag of the previous release when it is missing
git rev-parse -q --verify "v$PREV^{commit}" >/dev/null 2>&1 || git fetch -q --depth=1 origin "refs/tags/v$PREV:refs/tags/v$PREV" || fail "0a the tag v$PREV is not here and cannot be fetched"
git show "v$PREV:charts/ambit/values-kind.yaml" > "$W/prev-values.yaml"
.github/scripts/retry-network.sh "helm pull ambit $PREV" helm pull oci://ghcr.io/craftsman-apps/charts/ambit --version "$PREV" -d "$W" >/dev/null || fail "0a install of release $PREV"
command helm install ambit "$W/ambit-$PREV.tgz" -n "$NS" -f "$W/prev-values.yaml" \
  --set evidence.enabled=true --set console.image.repository=ghcr.io/craftsman-apps/ambit-console --set console.image.tag="$PREV" \
  --set console.image.pullPolicy=IfNotPresent --wait --timeout 10m >/dev/null || fail "0a install of release $PREV"
prev_rev=$(command helm history ambit -n "$NS" -o json | uv run --no-project python -c 'import sys,json; print(json.load(sys.stdin)[-1]["revision"])')
kubectl -n "$NS" get secret ambit-otel-collector-token >/dev/null 2>&1 && fail "0a release $PREV has the collector's token Secret"
# The release's controller makes the access-log policy after the install returns, and the gateway takes it a moment later: a request
# sent before that has no record. Send one request every 2 s until the first record arrives, then count 25 new requests.
Tp=$(utc)
wait_for 180 "req >/dev/null; [[ \$(gateway_rows '$Tp') -ge 1 ]]" || fail "0a release $PREV: the gateway wrote no access-log record in 180 s"
sleep 8   # the records of the probes are in ClickHouse before the counted ones start
T0=$(utc); sleep 1
send_n 25
wait_rows "$T0" 25 "0a release $PREV"
# the number before the upgrade is what ClickHouse holds when no record is on its way any more (3 reads, 3 s apart, the same)
before=-1; same=0
for i in $(seq 1 30); do
  cur=$(gateway_rows "$T0"); if [[ "$cur" == "$before" ]]; then same=$((same + 1)); else same=0; fi
  before=$cur; (( same >= 2 )) && break; sleep 3
done
pass "0a release $PREV installed with evidence on; $before gateway records are in ClickHouse; the collector wrote as ambit"

# 0b · one helm upgrade, no manual step, with traffic running (a request every 0.5 s)
( while true; do req >> "$W/codes"; echo >> "$W/codes"; sleep 0.5; done ) &
TRAFFIC=$!
T1=$(utc); sleep 1
old=$(collector_templates)
win_open
helm upgrade ambit charts/ambit -n "$NS" "${NEW[@]}" --wait --timeout 10m >/dev/null || fail "0b helm upgrade to this chart"
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "0b the collector is not ready after the upgrade"
wait_collectors || fail "0b the collector pods are not the $(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.replicas}') desired ones"
T2=$(utc)
win_close 0b
sleep 15; kill "$TRAFFIC" 2>/dev/null || true; TRAFFIC=""
served=$(grep -c . "$W/codes" || true)
ok=$(grep -cE '^(200|[34][0-9][0-9])$' "$W/codes" || true)
sleep 10
pass "0b helm upgrade finished (one command); the console made the token and the collector's user without a step by hand"
# every Secret key is there, and the gate was written
[[ $(kubectl -n "$NS" get secret ambit-otel-collector-clickhouse -o jsonpath='{.data.ready}') != "" ]] || fail "0b the key ready is missing"
[[ $(kubectl -n "$NS" get secret ambit-otel-collector-token -o jsonpath='{.data.token}') != "" ]] || fail "0b the token is missing"
# the records from before the upgrade are kept, once each
kept=$(ch "SELECT count() FROM otel.otel_logs WHERE ServiceName = 'ambit' AND Timestamp >= '$T0' AND Timestamp < '$T1'")
if (( kept < before )); then
  # name the window and the rows: a count alone cannot tell a lost record from a record that is not yet visible
  echo "0b window T0=$T0 T1=$T1 now=$(utc): before=$before kept=$kept; rows per second near the window:" >&2
  ch "SELECT toStartOfSecond(Timestamp, 'UTC') AS s, count() FROM otel.otel_logs WHERE ServiceName = 'ambit' GROUP BY s ORDER BY s LIMIT 40" >&2 || true
  fail "0b $kept records from before the upgrade, there were $before: records were lost"
fi
# no record from before the upgrade is in otel_logs twice (they were in ClickHouse before the restart), and nothing is twice outside the window
pre_dup=$(ch "SELECT count() - uniqExact(Timestamp, toString(LogAttributes)) FROM otel.otel_logs WHERE Timestamp >= '$T0' AND Timestamp < '$T1'")
if [[ "$pre_dup" != 0 ]]; then dup_rows "Timestamp >= '$T0' AND Timestamp < '$T1'" >&2 || true; fail "0b $pre_dup of the records from before the upgrade are in otel_logs twice"; fi
check_dups "0b"
after=$(gateway_rows "$T2")
during=$(ch "SELECT count() FROM otel.otel_logs WHERE ServiceName = 'ambit' AND Timestamp >= '$T1' AND Timestamp < '$T2'")  # reported, not asserted: a record of an old sender that meets the new collector is refused
pass "0b $kept of the $before records from before the upgrade are kept; none of them is twice; $during records while the upgrade ran, $after records since it finished ($ok of $served requests in the traffic loop got an answer; a record of an old gateway pod that is refused during the change is counted, see 1)"
# who writes now: inserts that start after the last collector pod of before the upgrade is gone
old_collectors_gone "$old" || fail "0b a collector pod of before the upgrade is still there after 180 s"
since=$(ch_now); send_n 10
if [[ "${CRED_INJECT_WRITE:-}" == 1 ]]; then ch "INSERT INTO otel.otel_logs (Timestamp, ServiceName, Body) VALUES (now64(9), 'cred-inject', 'a write by ambit')" >/dev/null; fi
writers=$(writers_since "$since")
[[ "$writers" == "ambit_collector " ]] || fail "0b the users that wrote into otel_logs after the old collector was gone: '$writers' (want only ambit_collector)"
pass "0b the collector writes as ambit_collector; no other user inserts into otel_logs"
nov=$(ch "SELECT count() FROM system.tables WHERE database = 'otel' AND engine = 'MaterializedView' AND position(create_table_query, 'SQL SECURITY DEFINER') = 0")
tot=$(ch "SELECT count() FROM system.tables WHERE database = 'otel' AND engine = 'MaterializedView'")
[[ "$nov" == 0 && "$tot" -ge 5 ]] || fail "0b $nov of $tot materialized views have no SQL SECURITY DEFINER"
pass "0b all $tot materialized views have SQL SECURITY DEFINER"
# the Usage summary follows the records, through the views, as the collector's user writes them
u1=$(ch "SELECT sum(calls) FROM otel.ambit_calls_daily_v3"); send_n 10
wait_for 90 "[[ \$(ch 'SELECT sum(calls) FROM otel.ambit_calls_daily_v3') -ge $((u1 + 10)) ]]" || fail "0b the Usage summary did not count 10 new calls (before $u1, now $(ch 'SELECT sum(calls) FROM otel.ambit_calls_daily_v3'))"
pass "0b the Usage summary counts the new calls ($u1 → $(ch 'SELECT sum(calls) FROM otel.ambit_calls_daily_v3'))"
check_dups "0b after the new calls"

# 0c · one rollback, with the documented steps (scale the controller to 0, delete its policy, rollback)
kubectl -n "$NS" scale deployment ambit-controller --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-controller --timeout=120s >/dev/null
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log --ignore-not-found >/dev/null
old=$(collector_templates)
win_open
command helm rollback ambit "$prev_rev" -n "$NS" --wait --timeout 8m >/dev/null || fail "0c helm rollback to $PREV"
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "0c the old collector is not ready after the rollback"
wait_collectors || fail "0c the collector pods are not the $(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.replicas}') desired ones"
win_close 0c
T3=$(utc); sleep 2; send_n 15
wait_rows "$T3" 15 "0c rolled back to $PREV"
check_dups "0c after the rollback"
old_collectors_gone "$old" || fail "0c a collector pod of before the rollback is still there after 180 s"
since=$(ch_now); send_n 10
writers=$(writers_since "$since")
[[ "$writers" == "ambit " ]] || fail "0c after the rollback the users that wrote into otel_logs: '$writers' (want ambit)"
[[ $(ch "SELECT count() FROM system.users WHERE name = 'ambit_collector'") == 1 ]] || fail "0c the user ambit_collector is gone after the rollback (it stays, unused)"
nov=$(ch "SELECT count() FROM system.tables WHERE database = 'otel' AND engine = 'MaterializedView' AND position(create_table_query, 'SQL SECURITY DEFINER') = 0")
[[ "$nov" == 0 ]] || fail "0c $nov views lost SQL SECURITY DEFINER in the rollback"
pass "0c rollback to $PREV: records keep arriving (as ambit), none twice outside the restart window; the user ambit_collector stays, unused; the views keep SQL SECURITY DEFINER"

# 0d · upgrade again, for the steps that follow
win_open
helm upgrade ambit charts/ambit -n "$NS" "${NEW[@]}" --wait --timeout 10m >/dev/null || fail "0d helm upgrade again"
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "0d the collector is not ready"
wait_collectors || fail "0d the collector pods are not the $(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.replicas}') desired ones"
win_close 0d
T4=$(utc); sleep 2; send_n 10
wait_rows "$T4" 10 "0d upgraded again"
# self-check of the duplicate check (CRED_INJECT_DUP=1): one copy of a record from before the upgrade, which is outside every window, must fail it
[[ "${CRED_INJECT_DUP:-}" == 1 ]] && ch "INSERT INTO otel.otel_logs SELECT * FROM otel.otel_logs WHERE ServiceName = 'ambit' AND Timestamp >= '$T0' AND Timestamp < '$T1' LIMIT 1" >/dev/null
check_dups "0d after the second upgrade"
pass "0d upgraded again: records arrive, none twice outside the restart window"
fi

if want 1; then
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=120s >/dev/null || fail "1 the collector is not ready"
# 1 · a sender without the token is refused, and it is counted
SENDER_LABELS=(app.kubernetes.io/name=ambit-guard app.kubernetes.io/name=ambit-controller app.kubernetes.io/name=ambit-console app.kubernetes.io/name=ambit-auth app.kubernetes.io/name=ambit-hydra gateway.networking.k8s.io/gateway-name=ambit)
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
# grpc_try NAME LABEL [AUTHORIZATION]: the grpc-status of an empty ExportLogsServiceRequest sent from a pod with that label ("none" when no answer)
grpc_try() {
  local out try
  for try in 1 2; do
    out=$(kubectl -n "$NS" run "$1-$try" --rm -i --restart=Never --image="$CURL_IMAGE" --labels="$2,ambit-test-probe=cred" --command -- sh -c \
      "printf '\\0\\0\\0\\0\\0' | curl --http2-prior-knowledge -s -D - -o /dev/null -H 'content-type: application/grpc' -H 'te: trailers' ${3:+-H 'authorization: $3'} --data-binary @- --connect-timeout 5 --max-time 8 http://ambit-otel-collector:4317/opentelemetry.proto.collector.logs.v1.LogsService/Export" 2>&1) || true
    if grep -qi '^grpc-status' <<<"$out"; then grep -i '^grpc-status' <<<"$out" | tr -d '\r' | tail -1 | awk '{print $2}'; return 0; fi
    kubectl -n "$NS" delete pod "$1-$try" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  done
  echo "none: $(tr '\n' ' ' <<<"$out" | cut -c1-200)"
}
n=0
for label in "${SENDER_LABELS[@]}"; do
  n=$((n + 1))
  got=$(grpc_try "cred-none-$n" "$label"); [[ "$got" == 16 ]] || fail "1 a pod with the label $label and no token got grpc-status '$got', want 16 (Unauthenticated)"
done
got=$(grpc_try cred-wrong app.kubernetes.io/name=ambit-console "Bearer not-the-token"); [[ "$got" == 16 ]] || fail "1 a pod with a wrong token got grpc-status '$got', want 16"
got=$(grpc_try cred-scheme app.kubernetes.io/name=ambit-console "Basic abc"); [[ "$got" == 16 ]] || fail "1 a pod with another scheme got grpc-status '$got', want 16"
tok=$(kubectl -n "$NS" get secret ambit-otel-collector-token -o jsonpath='{.data.token}' | base64 -d)
got=$(grpc_try cred-right app.kubernetes.io/name=ambit-console "Bearer $tok"); [[ "$got" == 0 ]] || fail "1 a pod with the right token got grpc-status '$got', want 0"
pass "1 a pod with each sender's label and no token, a wrong token, or another scheme gets Unauthenticated; the right token is accepted"
# counted at the collector, with the names that the alert reads
scrape() { # returns 1 when a collector pod's metrics cannot be read (never hides a failed scrape)
  local pods pod out
  pods=$(col_pods)
  [[ -n "$pods" ]] || return 1
  for pod in $pods; do
    out=$(kubectl get --raw "/api/v1/namespaces/$NS/pods/$pod:8888/proxy/metrics") || return 1
    printf '%s\n' "$out"
  done
}
wait_for 60 'scrape | grep -E "^rpc_server_call_duration(_seconds)?_count\{.*rpc_response_status_code=\"UNAUTHENTICATED\"" >/dev/null' || fail "1 the collector does not count the refused calls (rpc_server_call_duration_count, UNAUTHENTICATED): $(scrape | grep -c '^rpc_server' ) rpc series"
refused=$(scrape | awk '/^rpc_server_call_duration(_seconds)?_count\{/ && /rpc_response_status_code="UNAUTHENTICATED"/ {s += $NF} END {print s + 0}')
(( refused >= 8 )) || fail "1 the collector counted $refused refused calls, want at least 8"
pass "1 the collector counts the refused calls: rpc_server_call_duration_count{rpc_response_status_code=\"UNAUTHENTICATED\"} = $refused"
# the alert's own expression, on a Prometheus (the image of test/alerts.sh) that scrapes the collector's metrics port through a port-forward
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml --set alerts.enabled=true,evidence.enabled=true > "$W/alerts-render.yaml"
# One port-forward and one scrape target for every collector pod: with two collectors a refusal can be counted on either.
PF=""; local_port=18888; : > "$W/prom-pods.txt"
for _pod in $(col_pods); do
  echo "$_pod $local_port" >> "$W/prom-pods.txt"
  kubectl -n "$NS" port-forward --address 0.0.0.0 "pod/$_pod" "$local_port:8888" >/dev/null 2>&1 & PF="$PF $!"
  local_port=$((local_port + 1))
done
uv run --no-project --with pyyaml python - "$W" "$NS" <<'PY'
import sys, yaml
w, ns = sys.argv[1:3]
rules = [d for d in yaml.safe_load_all(open(f"{w}/alerts-render.yaml")) if d and d.get("kind") == "PrometheusRule"]
r = [x for g in rules[0]["spec"]["groups"] for x in g["rules"] if x["alert"] == "AmbitAuditSenderRefused"]
assert len(r) == 1, r
open(f"{w}/alert-expr.txt", "w").write(r[0]["expr"].strip())
# the collector's PodMonitor: its metricRelabelings go into the scrape config of the test Prometheus (Prometheus 3 keeps the dots of
# rpc.server.call.duration and its status label; the alert reads the names with underscores)
pm = [d for d in yaml.safe_load_all(open(f"{w}/alerts-render.yaml")) if d and d.get("kind") == "PodMonitor" and d["metadata"]["name"] == "ambit-otel-collector"]
snake = {"sourceLabels": "source_labels", "targetLabel": "target_label"}
relabel = [{snake.get(k, k): v for k, v in rc.items()} for rc in pm[0]["spec"]["podMetricsEndpoints"][0]["metricRelabelings"]]
static = []
for line in open(f"{w}/prom-pods.txt"):
    if not line.strip(): continue
    pod, port = line.split()
    static.append({"targets": [f"host.docker.internal:{port}"], "labels": {"namespace": ns, "pod": pod}})
open(f"{w}/prom.yml", "w").write(yaml.safe_dump({"global": {"scrape_interval": "5s", "evaluation_interval": "5s"}, "scrape_configs": [{"job_name": "collector",
  "static_configs": static, "metric_relabel_configs": relabel}]}))
PY
sleep 3
PROM=ambit-fx14b-prom
docker rm -f "$PROM" >/dev/null 2>&1 || true
docker run -d --name "$PROM" --add-host host.docker.internal:host-gateway -v "$W/prom.yml:/etc/prometheus/prometheus.yml:ro" -p 127.0.0.1:19090:9090 prom/prometheus:v3.7.3 >/dev/null || fail "1 cannot start the test Prometheus"
wait_for 60 'curl -s http://127.0.0.1:19090/-/ready >/dev/null' || fail "1 the test Prometheus does not start"
# the refusal must be inside the 5-minute window of rate(): keep calling without a token while the scrapes collect samples
loops=(); for i in $(seq 1 12); do grpc_try "cred-loop-$i" app.kubernetes.io/name=ambit-console >/dev/null & loops+=($!); sleep 5; done; wait "${loops[@]}"  # not a bare wait: the port-forward runs in the background too
expr=$(cat "$W/alert-expr.txt")
res=$(curl -s -G http://127.0.0.1:19090/api/v1/query --data-urlencode "query=$expr")
uv run --no-project python -c 'import json,sys
d=json.loads(sys.argv[1]); r=d["data"]["result"]
assert d["status"]=="success" and len(r)>=1 and any(float(x["value"][1])>0 for x in r), d
print([(x["metric"], x["value"][1]) for x in r])' "$res" || fail "1 the expression of AmbitAuditSenderRefused returns no refusal: $res"
pass "1 the expression of the alert AmbitAuditSenderRefused returns the refusal (checked on a Prometheus that scrapes the collector)"
for _pf in $PF; do kill "$_pf" 2>/dev/null || true; done; PF=""; docker rm -f "$PROM" >/dev/null 2>&1 || true; PROM=""

# 2 · the collector's user can only insert
for q in "SELECT count() FROM otel.otel_logs" "SELECT Body FROM otel.otel_logs LIMIT 1" "ALTER TABLE otel.otel_logs DELETE WHERE 1" "TRUNCATE TABLE otel.otel_logs" \
  "DROP TABLE otel.otel_logs" "ALTER TABLE otel.otel_logs MODIFY TTL toDateTime(Timestamp) + INTERVAL 1 DAY" "CREATE TABLE otel.x_cred (a UInt8) ENGINE = Memory" \
  "CREATE DATABASE evil_cred" "DROP DATABASE otel" "SELECT name FROM system.users" "GRANT SELECT ON otel.* TO ambit_collector" \
  "INSERT INTO otel.ambit_calls_daily_v3 (day) VALUES (today())" "INSERT INTO otel.ambit_steps_v1 (ts) VALUES (now())"; do
  out=$(chc "$q") && fail "2 the collector's user may run: $q ($out)"
  grep -qiE "ACCESS_DENIED|Not enough privileges|Code: 497|Code: 164|Code: 60 " <<<"$out" || fail "2 '$q' failed for another reason than the rights: $out"
done
if [[ $(ch "EXISTS TABLE otel.ambit_capture_audit_v1") == 1 ]]; then
  out=$(chc "INSERT INTO otel.ambit_capture_audit_v1 (time) VALUES (now())") && fail "2 the collector's user may insert into the capture audit table"
  grep -qiE "ACCESS_DENIED|Not enough privileges|Code: 497" <<<"$out" || fail "2 the capture audit table: refused for another reason than the rights: $out"
fi
seen=$(chc "SELECT name FROM system.tables WHERE database = 'otel'" | tr '\n' ' ')
[[ "$seen" == "otel_logs " ]] || fail "2 the collector's user sees these tables of otel: '$seen' (want otel_logs only)"
out=$(chc "CREATE DATABASE IF NOT EXISTS otel") || fail "2 the collector's user cannot run CREATE DATABASE IF NOT EXISTS otel, which its exporter runs at every start: $out"
pass "2 the collector's user is refused SELECT, ALTER, TRUNCATE, DROP, CREATE TABLE, another database, the user list, a grant, and the other tables; it sees only otel_logs"

# 3 · every sender's records, and the summaries for the console
since=$(utc); sleep 1
send_n 5
wait_rows "$since" 5 "3"
services=$(ch "SELECT DISTINCT ServiceName FROM otel.otel_logs WHERE Timestamp > now() - INTERVAL 1 DAY ORDER BY ServiceName" | tr '\n' ' ')
[[ " $services " == *" ambit "* ]] || fail "3 no gateway record in the last day (services: $services)"
pass "3 the gateway's records of this step arrive (5 new); the services that wrote in the last day: $services. The other senders have their records checked in test/stepaudit.sh, stepevidence.sh, stepcapture.sh, stepcompress.sh and stepoauth.sh"
for t in ambit_calls_daily_v3; do  # the other summary tables need model calls: test/stepaudit.sh and stepsavings.sh fill and check them
  [[ $(ch "SELECT count() FROM otel.$t") -gt 0 ]] || fail "3 the summary table $t has no rows: its view did not run for the collector's inserts"
done
pass "3 the Usage summary table has rows made through its view from the collector's inserts (step 0b counted its growth for new calls)"
fi
done_step collectorcreds
