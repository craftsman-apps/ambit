#!/usr/bin/env bash
# The collector's credentials on kind (FX14-b and FX14-c, docs/audit.md "Who can write records"):
#   0  upgrade from the previous release (default 0.8.2) with evidence on and traffic running: one `helm upgrade`, no manual step.
#      The records from before the upgrade are all still there, no record is written twice, the collector now logs in as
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
#   lockf /tmp/ambit-kind.lock sh -c 'KIND_CLUSTER=<name> make image install && test/stepcollectorcreds.sh'
#   AMBIT_PREVIOUS_VERSION  the release to upgrade from (default 0.8.2)
#   AMBIT_EXTRA_VALUES      extra values for this checkout's chart (for example another image tag)
#   CRED_STEPS              "0" (upgrade and rollback), "1" (steps 1-3 on the installed chart) or "0 1" (default)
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
  [[ -n "$PF" ]] && kill "$PF" 2>/dev/null || true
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
col_pod() { kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --field-selector=status.phase=Running -o jsonpath='{.items[0].metadata.name}'; }
# one request that the gateway refuses (no token): it still writes a record. Prints the HTTP status.
req() { curl -s -o /dev/null -w '%{http_code}' -m 5 -H 'Content-Type: application/json' -d '{"model":"none","messages":[]}' "$LLM/v1/chat/completions" || true; }
gateway_rows() { ch "SELECT count() FROM otel.otel_logs WHERE ServiceName = 'ambit' AND Timestamp >= '$1'" 2>/dev/null || echo 0; }
duplicates() { ch "SELECT count() - uniqExact(Timestamp, toString(LogAttributes)) FROM otel.otel_logs" 2>/dev/null || echo "?"; }
wait_rows() { # wait_rows SINCE N: at least N gateway rows since SINCE, within 120 s
  wait_for 120 "[[ \$(gateway_rows '$1') -ge $2 ]]" || fail "$3: only $(gateway_rows "$1") of $2 gateway records reached ClickHouse in 120 s"
}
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
command helm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version "$PREV" -n "$NS" -f "$W/prev-values.yaml" \
  --set evidence.enabled=true --set console.image.repository=ghcr.io/craftsman-apps/ambit-console --set console.image.tag="$PREV" \
  --set console.image.pullPolicy=IfNotPresent --wait --timeout 10m >/dev/null || fail "0a install of release $PREV"
prev_rev=$(command helm history ambit -n "$NS" -o json | uv run --no-project python -c 'import sys,json; print(json.load(sys.stdin)[-1]["revision"])')
kubectl -n "$NS" get secret ambit-otel-collector-token >/dev/null 2>&1 && fail "0a release $PREV has the collector's token Secret"
T0=$(utc); sleep 1
send_n 25
wait_rows "$T0" 25 "0a release $PREV"
before=$(gateway_rows "$T0")
pass "0a release $PREV installed with evidence on; $before gateway records are in ClickHouse; the collector wrote as ambit"

# 0b · one helm upgrade, no manual step, with traffic running (a request every 0.5 s)
( while true; do req >> "$W/codes"; echo >> "$W/codes"; sleep 0.5; done ) &
TRAFFIC=$!
T1=$(utc); sleep 1
helm upgrade ambit charts/ambit -n "$NS" "${NEW[@]}" --wait --timeout 10m >/dev/null || fail "0b helm upgrade to this chart"
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "0b the collector is not ready after the upgrade"
for i in $(seq 1 60); do [[ $(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --no-headers | wc -l) -eq 1 ]] && break; sleep 2; done
T2=$(utc)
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
(( kept >= before )) || fail "0b $kept records from before the upgrade, there were $before: records were lost"
dup=$(duplicates); [[ "$dup" == 0 ]] || fail "0b $dup records are in otel_logs twice"
after=$(gateway_rows "$T2")
during=$(ch "SELECT count() FROM otel.otel_logs WHERE ServiceName = 'ambit' AND Timestamp >= '$T1' AND Timestamp < '$T2'")  # reported, not asserted: a record of an old sender that meets the new collector is refused
pass "0b $kept of the $before records from before the upgrade are kept; none is twice; $during records while the upgrade ran, $after records since it finished ($ok of $served requests in the traffic loop got an answer; a record of an old gateway pod that is refused during the change is counted, see 1)"
# who writes now
ch "SYSTEM FLUSH LOGS" >/dev/null
sleep 8; ch "SYSTEM FLUSH LOGS" >/dev/null
writers=$(ch "SELECT DISTINCT user FROM system.query_log WHERE type = 'QueryFinish' AND query_kind = 'Insert' AND arrayExists(t -> t LIKE '%otel_logs', tables) AND event_time > now() - INTERVAL 20 SECOND ORDER BY user" | tr '\n' ' ')
[[ "$writers" == "ambit_collector " ]] || fail "0b the users that wrote into otel_logs in the last 20 seconds: '$writers' (want only ambit_collector)"
pass "0b the collector writes as ambit_collector; no other user inserts into otel_logs"
nov=$(ch "SELECT count() FROM system.tables WHERE database = 'otel' AND engine = 'MaterializedView' AND position(create_table_query, 'SQL SECURITY DEFINER') = 0")
tot=$(ch "SELECT count() FROM system.tables WHERE database = 'otel' AND engine = 'MaterializedView'")
[[ "$nov" == 0 && "$tot" -ge 5 ]] || fail "0b $nov of $tot materialized views have no SQL SECURITY DEFINER"
pass "0b all $tot materialized views have SQL SECURITY DEFINER"
# the Usage summary follows the records, through the views, as the collector's user writes them
u1=$(ch "SELECT sum(calls) FROM otel.ambit_calls_daily_v3"); send_n 10
wait_for 90 "[[ \$(ch 'SELECT sum(calls) FROM otel.ambit_calls_daily_v3') -ge $((u1 + 10)) ]]" || fail "0b the Usage summary did not count 10 new calls (before $u1, now $(ch 'SELECT sum(calls) FROM otel.ambit_calls_daily_v3'))"
pass "0b the Usage summary counts the new calls ($u1 → $(ch 'SELECT sum(calls) FROM otel.ambit_calls_daily_v3'))"
[[ $(duplicates) == 0 ]] || fail "0b duplicates after the new calls"

# 0c · one rollback, with the documented steps (scale the controller to 0, delete its policy, rollback)
kubectl -n "$NS" scale deployment ambit-controller --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-controller --timeout=120s >/dev/null
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log --ignore-not-found >/dev/null
command helm rollback ambit "$prev_rev" -n "$NS" --wait --timeout 8m >/dev/null || fail "0c helm rollback to $PREV"
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "0c the old collector is not ready after the rollback"
for i in $(seq 1 60); do [[ $(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --no-headers | wc -l) -eq 1 ]] && break; sleep 2; done
T3=$(utc); sleep 2; send_n 15
wait_rows "$T3" 15 "0c rolled back to $PREV"
[[ $(duplicates) == 0 ]] || fail "0c duplicates after the rollback"
ch "SYSTEM FLUSH LOGS" >/dev/null; sleep 8; ch "SYSTEM FLUSH LOGS" >/dev/null
writers=$(ch "SELECT DISTINCT user FROM system.query_log WHERE type = 'QueryFinish' AND query_kind = 'Insert' AND arrayExists(t -> t LIKE '%otel_logs', tables) AND event_time > now() - INTERVAL 20 SECOND ORDER BY user" | tr '\n' ' ')
[[ "$writers" == "ambit " ]] || fail "0c after the rollback the users that wrote into otel_logs: '$writers' (want ambit)"
[[ $(ch "SELECT count() FROM system.users WHERE name = 'ambit_collector'") == 1 ]] || fail "0c the user ambit_collector is gone after the rollback (it stays, unused)"
nov=$(ch "SELECT count() FROM system.tables WHERE database = 'otel' AND engine = 'MaterializedView' AND position(create_table_query, 'SQL SECURITY DEFINER') = 0")
[[ "$nov" == 0 ]] || fail "0c $nov views lost SQL SECURITY DEFINER in the rollback"
pass "0c rollback to $PREV: records keep arriving (as ambit), no duplicates; the user ambit_collector stays, unused; the views keep SQL SECURITY DEFINER"

# 0d · upgrade again, for the steps that follow
helm upgrade ambit charts/ambit -n "$NS" "${NEW[@]}" --wait --timeout 10m >/dev/null || fail "0d helm upgrade again"
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "0d the collector is not ready"
for i in $(seq 1 60); do [[ $(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --no-headers | wc -l) -eq 1 ]] && break; sleep 2; done
T4=$(utc); sleep 2; send_n 10
wait_rows "$T4" 10 "0d upgraded again"
[[ $(duplicates) == 0 ]] || fail "0d duplicates after the second upgrade"
pass "0d upgraded again: records arrive, no duplicates"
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
scrape() { kubectl get --raw "/api/v1/namespaces/$NS/pods/$(col_pod):8888/proxy/metrics"; }
wait_for 60 'scrape | grep -E "^rpc_server_call_duration(_seconds)?_count\{.*rpc_response_status_code=\"UNAUTHENTICATED\"" >/dev/null' || fail "1 the collector does not count the refused calls (rpc_server_call_duration_count, UNAUTHENTICATED): $(scrape | grep -c '^rpc_server' ) rpc series"
refused=$(scrape | awk '/^rpc_server_call_duration(_seconds)?_count\{/ && /rpc_response_status_code="UNAUTHENTICATED"/ {s += $NF} END {print s + 0}')
(( refused >= 8 )) || fail "1 the collector counted $refused refused calls, want at least 8"
pass "1 the collector counts the refused calls: rpc_server_call_duration_count{rpc_response_status_code=\"UNAUTHENTICATED\"} = $refused"
# the alert's own expression, on a Prometheus (the image of test/alerts.sh) that scrapes the collector's metrics port through a port-forward
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml --set alerts.enabled=true,evidence.enabled=true > "$W/alerts-render.yaml"
uv run --no-project --with pyyaml python - "$W" "$NS" "$(col_pod)" <<'PY'
import sys, yaml
w, ns, pod = sys.argv[1:4]
rules = [d for d in yaml.safe_load_all(open(f"{w}/alerts-render.yaml")) if d and d.get("kind") == "PrometheusRule"]
r = [x for g in rules[0]["spec"]["groups"] for x in g["rules"] if x["alert"] == "AmbitAuditSenderRefused"]
assert len(r) == 1, r
open(f"{w}/alert-expr.txt", "w").write(r[0]["expr"].strip())
# the collector's PodMonitor: its metricRelabelings go into the scrape config of the test Prometheus (Prometheus 3 keeps the dots of
# rpc.server.call.duration and its status label; the alert reads the names with underscores)
pm = [d for d in yaml.safe_load_all(open(f"{w}/alerts-render.yaml")) if d and d.get("kind") == "PodMonitor" and d["metadata"]["name"] == "ambit-otel-collector"]
snake = {"sourceLabels": "source_labels", "targetLabel": "target_label"}
relabel = [{snake.get(k, k): v for k, v in rc.items()} for rc in pm[0]["spec"]["podMetricsEndpoints"][0]["metricRelabelings"]]
open(f"{w}/prom.yml", "w").write(yaml.safe_dump({"global": {"scrape_interval": "5s", "evaluation_interval": "5s"}, "scrape_configs": [{"job_name": "collector",
  "static_configs": [{"targets": ["host.docker.internal:18888"], "labels": {"namespace": ns, "pod": pod}}], "metric_relabel_configs": relabel}]}))
PY
kubectl -n "$NS" port-forward --address 0.0.0.0 "pod/$(col_pod)" 18888:8888 >/dev/null 2>&1 & PF=$!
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
assert d["status"]=="success" and len(r)==1 and float(r[0]["value"][1])>0, d
print(r[0]["metric"], r[0]["value"][1])' "$res" || fail "1 the expression of AmbitAuditSenderRefused returns no refusal: $res"
pass "1 the expression of the alert AmbitAuditSenderRefused returns the refusal (checked on a Prometheus that scrapes the collector)"
kill "$PF" 2>/dev/null || true; PF=""; docker rm -f "$PROM" >/dev/null 2>&1 || true; PROM=""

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
