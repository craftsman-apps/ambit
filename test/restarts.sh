#!/usr/bin/env bash
# Restarts under load (AP9, docs/performance.md). Runs against an installed candidate cluster (like test/bench.sh) with
# the chart defaults (audit on, evidence.enabled true). Steady load from a pod in the cluster:
#   llm-key  POST /v1/chat/completions through the gateway with a personal API key at RATE req/s
#   mcp-mask tools/call of crm_get_rows through the gateway and the guard at RATE req/s (default 25 + 25 = 50/s)
# Every request carries a unique run ID in the x-claude-code-session-id header; the gateway stores its 16-hex SHA-256
# hash in ambit.session.client of each call record in otel_logs. For each stop the suite:
#   sends load at steady rate, stops one target, waits until it is Ready again, sends load again, stops the load,
#   waits for the audit records to arrive (counts stop changing or reach calls sent) and counts:
#   calls_sent, answered, not_answered, statuses{HTTP code or "0" for a transport error}, records_stored,
#   lost_records = max(0, calls_sent - records_stored), extra_records = max(0, records_stored - calls_sent),
#   lost_answered_records = max(0, answered - records_stored).
# A quiet run first (no pod stopped) checks that records_stored equals calls_sent: pass is false if any record of
# the quiet run is lost or extra, or if a stop did not record when its pod was ready.
# Stops one at a time, each by kubectl delete pod, then one container kill through crictl (SIGKILL), as test/step12.sh:
#   gateway guard collector clickhouse console controller kill:gateway  (STOPS overrides the list)
# Known behaviour the JSON explains (explanations.console_shutdown_issue_394): the console writes only its own audit
# records, and after its 10 s shutdown limit it drops records it still holds, counted in
# ambit_console_audit_send_failures_total{reason="closed"} and alerted by AmbitConsoleAuditSendFailed (issue #394).
# This suite counts the gateway call records of the load's run ID; the console stop does not write or hold them.
# Settings (environment): RATE (25 per path, total 2*RATE), BEFORE (15 s of load before the stop), AFTER (30 s of load
#   after the pod is Ready and SETTLE), SETTLE (5 s between Ready and the phase change), QUIET (20 s quiet run),
#   DRAIN_TIMEOUT (120 s to wait for ClickHouse records to settle), READY_TIMEOUT (300 s for a pod to be Ready),
#   REQUEST_TIMEOUT (10s, a request that takes longer counts as a transport error),
#   STOPS ("gateway guard collector clickhouse console controller kill:gateway"), CANDIDATE_IMAGE (ambit-console:dev),
#   CANDIDATE_VERSION (the chart version in charts/ambit/Chart.yaml), OUT ($PWD/results, created when missing).
# Results: $OUT/restarts.json (raw in $OUT/raw/restarts/). Common top-level fields: suite, pass, reason, previous
# (null), candidate {chart_version,commit,image}, settings, machine {hostname,runner,os,kernel,arch,cpu_model,
# cpu_cores,memory_bytes,kind_version,kubernetes_version}, started, finished. Suite fields: quiet{...}, stops[]{id,
# kind,method,target,pod,run_id,run_id_hash,stop_started,ready_after_seconds,calls_sent,completed,errors,answered,
# not_answered,statuses,records_stored,lost_records,extra_records,lost_answered_records,by_path,phases}, totals{...},
# explanations{console_shutdown_issue_394}.
# Exit code: 0 when the suite ran and wrote its JSON, even when pass is false; non-zero when it could not run
# (setup error) or could not write the JSON.
# Run as one locked unit on a quiet machine:
#   lockf /tmp/ambit-kind.lock sh -c 'make image IMAGE=ambit-console:ap9 install && CANDIDATE_IMAGE=ambit-console:ap9 test/restarts.sh'
set -euo pipefail
[[ -s "${KUBECONFIG:-}" ]] || { echo "FAIL restarts.sh: KUBECONFIG must name the kubeconfig file of the cluster under test" >&2; exit 2; }
kubectl config current-context >/dev/null || { echo "FAIL restarts.sh: kubectl cannot read the context of KUBECONFIG=$KUBECONFIG" >&2; exit 2; }
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
# shellcheck disable=SC1091
source test/lib.sh
# shellcheck disable=SC1091
source test/lib-ap9.sh
export OPENROUTER_KEY_FILE=/nonexistent
G=ambitproject.dev
RATE=${RATE:-25}
BEFORE=${BEFORE:-15}
AFTER=${AFTER:-30}
SETTLE=${SETTLE:-5}
QUIET=${QUIET:-20}
DRAIN_TIMEOUT=${DRAIN_TIMEOUT:-120}
READY_TIMEOUT=${READY_TIMEOUT:-300}
REQUEST_TIMEOUT=${REQUEST_TIMEOUT:-10s}
STOPS=${STOPS:-"gateway guard collector clickhouse console controller kill:gateway"}
CANDIDATE_IMAGE=${CANDIDATE_IMAGE:-ambit-console:dev}
CANDIDATE_VERSION=${CANDIDATE_VERSION:-$(ap9_chart_version)}
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
POD=ap9-restarts-load
if [[ ! "$RATE" =~ ^[0-9]+$ ]] || (( RATE <= 0 )); then fail "RATE must be a positive whole rate in requests per second per path"; fi
for v in BEFORE AFTER SETTLE QUIET DRAIN_TIMEOUT READY_TIMEOUT; do
  [[ "${!v}" =~ ^[0-9]+$ ]] || fail "$v must be a whole number of seconds"
done
[[ "$REQUEST_TIMEOUT" =~ ^[0-9]+s$ ]] || fail "REQUEST_TIMEOUT must be seconds such as 10s"
ap9_out_init restarts
STARTED=$(ap9_now)
PREFIX="ap9restarts$(date +%s)$$"
ap9_check_chart_deps
helm status ambit -n "$NS" >/dev/null 2>&1 || fail "Ambit is not installed in namespace $NS; install the candidate first"
ap9_image_values "$W/candidate-image.yaml" "$CANDIDATE_IMAGE"
export AMBIT_EXTRA_VALUES="$W/candidate-image.yaml"

KEYIDS=()
# shellcheck disable=SC2329
cleanup() {
  set +e
  kubectl -n "$NS" delete pod "$POD" --ignore-not-found --wait=false >/dev/null 2>&1
  kubectl -n "$NS" delete "budgets.$G" restarts --ignore-not-found >/dev/null 2>&1
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1
  for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/keys/$id" >/dev/null 2>&1 || true; done
}
# shellcheck disable=SC2154
trap 'rc=$?; cleanup; on_exit $rc' EXIT

# --- setup: test IdP, mock model, crm server with the guard, budget, personal key, sender pod
ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: restarts }
spec: { group: ml-research, userRequestsPerDay: 100000000, groupRequestsPerDay: 100000000 }
YAML
kubectl -n "$NS" rollout status deploy/crm deploy/ambit-guard deploy/ambit-otel-collector --timeout=240s >/dev/null
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null || fail "crm tools not pinned"
kubectl -n "$NS" wait "budgets.$G" restarts --for=condition=Ready --timeout=60s >/dev/null || fail "budget not Ready"
[[ "$(ap9_ch "SHOW TABLES FROM otel LIKE 'otel_logs'")" == otel_logs ]] || fail "the audit trail is off: restarts runs with the chart defaults (evidence.enabled true) and needs otel_logs"
sign_in keycloak user09 user09-test-pass || fail "sign in as user09"
mkkey restarts llm

kubectl -n "$NS" delete pod "$POD" --ignore-not-found >/dev/null
kubectl -n "$NS" run "$POD" --image="$CURL_IMAGE" --restart=Never --command -- sleep 86400 >/dev/null
kubectl -n "$NS" wait pod "$POD" --for=condition=Ready --timeout=300s >/dev/null
arch=$(kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$W/load" ./test/load || fail "build the load tool"
kubectl -n "$NS" cp "$W/load" "$POD:/tmp/load" >/dev/null
in_pod() { kubectl -n "$NS" exec -i "$POD" -- "$@"; }
exec_pod() { kubectl -n "$NS" exec "$POD" -- "$@"; }
put() {
  cat > "$W/put.$1"
  local want; want=$(wc -c < "$W/put.$1" | tr -d ' ')
  local try
  for try in 1 2 3 4 5; do
    if in_pod sh -c "cat > /tmp/$1" < "$W/put.$1" && [[ $(in_pod sh -c "wc -c < /tmp/$1" </dev/null | tr -d ' ') == "$want" ]]; then return 0; fi
    echo "  copy of $1 into the sender pod arrived with the wrong size (try $try of 5); copying again"
  done
  fail "could not copy $1 (${want} bytes) into the sender pod"
}
echo '{"model":"mock/echo","messages":[{"role":"user","content":"Summarize the build log in one line."}]}' | put llm.json
echo '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"crm_get_rows","arguments":{"n":50}}}' | put mcp.json
printf '%s' "$KEY" | put key
: | put none
printf '%s' "$(token user01)" | put jwt

LLM_GW=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
MCP_GW=http://mcp.localtest.me:$HOST_PORT/mcp
ACCEPT='Accept: application/json, text/event-stream'
fresh_token() { local t; t=$(token "$1"); [[ -n "$t" ]] || fail "no token for $1"; printf '%s' "$t" | put jwt; }
# shellcheck disable=SC2016
mcp_session() {
  in_pod sh -c 'curl -s -D - -o /dev/null -H "Authorization: Bearer $(cat /tmp/jwt)" -H "Content-Type: application/json" -H "'"$ACCEPT"'" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{},\"clientInfo\":{\"name\":\"restarts\",\"version\":\"1\"}}}" '"$MCP_GW"' |
    awk "tolower(\$1)==\"mcp-session-id:\"{print \$2}" | tr -d "\r"'
}
one() {
  local u=$1 t=$2 b=$3 hs=""; shift 3
  for x in "$@"; do hs+=" -H '$x'"; done
  # shellcheck disable=SC2086
  in_pod sh -c "curl -s -H \"Authorization: Bearer \$(cat /tmp/$t)\" -H 'Content-Type: application/json'$hs -d @/tmp/$b '$u'"
}
mcp_run_session() {
  local r=""
  for _ in 1 2 3; do
    fresh_token user01; SID=$(mcp_session)
    if [[ -n "$SID" ]]; then r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID"); fi
    [[ "$r" == *'"result"'* ]] && return 0
    echo "  MCP session not ready: ${r:0:200}"; sleep 2
  done
  fail "no working MCP session through the gateway: ${r:0:300}"
}
prepare_mcp() { fresh_token user01; SID=$(mcp_session); [[ -n "$SID" ]] || fail "no MCP session through the gateway"; }

[[ $(one "$LLM_GW" key llm.json) == *'"choices"'* ]] || fail "the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
# shellcheck disable=SC2016
wait_for 30 '[[ $(one "$LLM_GW" key llm.json) == *"\"choices\""* ]]' || fail "the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
mcp_run_session
r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID")
[[ "$r" == *'<EMAIL>'* && "$r" != *minsu.kim@example.com* ]] || fail "the guard did not mask the crm result: ${r:0:300}"

# --- load control in the sender pod: the load tool stops on SIGTERM and writes its result line and stats JSON.
start_load() { # path tag runid [sid]
  local path=$1 tag=$2 runid=$3 sid=${4:-}
  local out="/tmp/out-$tag" err="/tmp/err-$tag" stats="/tmp/stats-$tag.json" pidf="/tmp/pid-$tag"
  local -a a
  if [[ "$path" == llm ]]; then
    a=(-url "$LLM_GW" -rate "$RATE" -duration 1h -warmup 0s -token-file /tmp/key -body-file /tmp/llm.json
      -header "x-claude-code-session-id: $runid" -timeout "$REQUEST_TIMEOUT" -stats-file "$stats")
  else
    a=(-url "$MCP_GW" -rate "$RATE" -duration 1h -warmup 0s -token-file /tmp/jwt -body-file /tmp/mcp.json
      -header "$ACCEPT" -header "Mcp-Session-Id: $sid" -header "x-claude-code-session-id: $runid" -timeout "$REQUEST_TIMEOUT" -stats-file "$stats")
  fi
  # shellcheck disable=SC2016
  exec_pod sh -c 'out=$1; err=$2; stats=$3; pidf=$4; shift 4; rm -f "$out" "$err" "$stats" "$pidf"; nohup /tmp/load "$@" >"$out" 2>"$err" </dev/null & echo $! >"$pidf"' \
    sh "$out" "$err" "$stats" "$pidf" "${a[@]}" >/dev/null
}
stop_load() { # tag dest-without-json
  local tag=$1 dest=$2
  local out="/tmp/out-$tag" err="/tmp/err-$tag" stats="/tmp/stats-$tag.json" pidf="/tmp/pid-$tag"
  # shellcheck disable=SC2016
  exec_pod sh -c 'kill -TERM "$(cat "$1")" 2>/dev/null || true' sh "$pidf" >/dev/null 2>&1 || true
  local end=$((SECONDS + 60)) finished=0
  while (( SECONDS < end )); do
    # shellcheck disable=SC2016
    if exec_pod sh -c 'test -s "$1" && grep -q "errors=" "$2"' sh "$stats" "$out" >/dev/null 2>&1; then finished=1; break; fi
    sleep 1
  done
  [[ $finished == 1 ]] || fail "load $tag did not stop within 60 s after SIGTERM"
  sleep 1
  local got=0
  for _ in 1 2 3 4 5; do
    if exec_pod cat "$stats" > "$dest.json" 2>/dev/null && python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$dest.json" >/dev/null 2>&1; then got=1; break; fi
    sleep 1
  done
  [[ $got == 1 ]] || fail "could not read the stats of load $tag"
  exec_pod cat "$out" > "$dest.out" 2>/dev/null || true
  exec_pod cat "$err" > "$dest.err" 2>/dev/null || true
  grep -q 'p50=' "$dest.out" || fail "load $tag wrote no result line: $(head -c 300 "$dest.err")"
}
stop_pair() { # wid phase prefix
  local wid=$1 phase=$2 prefix=$3
  mkdir -p "$RAW/stats"
  stop_load "$prefix-llm" "$RAW/stats/$prefix-llm"
  stop_load "$prefix-mcp" "$RAW/stats/$prefix-mcp"
  printf '%s\t%s\tllm-key\t%s\n' "$wid" "$phase" "$RAW/stats/$prefix-llm.json" >> "$RAW/stats.tsv"
  printf '%s\t%s\tmcp-mask\t%s\n' "$wid" "$phase" "$RAW/stats/$prefix-mcp.json" >> "$RAW/stats.tsv"
  local l m
  l=$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("offered=%d errors=%d" % (d["offered"], d["errors"]))' "$RAW/stats/$prefix-llm.json")
  m=$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("offered=%d errors=%d" % (d["offered"], d["errors"]))' "$RAW/stats/$prefix-mcp.json")
  echo "  $wid $phase: llm $l, mcp $m" | tee -a "$RAW/summary.log"
}
sum_offered() { python3 -c 'import json,sys; print(sum(json.load(open(p))["offered"] for p in sys.argv[1:]))' "$@"; }

# wait_records HASH EXPECTED WID: waits until ClickHouse holds EXPECTED records for the run ID hash, or the count is
# unchanged for 8 s, or DRAIN_TIMEOUT passes; appends WID<TAB>count to the counts file.
wait_records() { # hash expected wid
  local hash=$1 expected=$2 wid=$3 end=$((SECONDS + DRAIN_TIMEOUT)) last=-1 stable=0 count=0
  while (( SECONDS < end )); do
    count=$(ap9_ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.session.client'] = '$hash' AND LogAttributes['ambit.kind'] = ''" || true)
    [[ "$count" =~ ^[0-9]+$ ]] || count=0
    (( count >= expected )) && break
    if [[ "$count" == "$last" ]]; then stable=$((stable + 2)); else stable=0; last=$count; fi
    (( stable >= 8 )) && break
    sleep 2
  done
  [[ "$count" =~ ^[0-9]+$ ]] || count=0
  printf '%s\t%s\n' "$wid" "$count" >> "$RAW/counts.tsv"
  echo "  $wid: sent=$expected records_stored=$count"
}

# --- quiet run: the same count with no pod stopped must lose 0 records
: > "$RAW/manifest.tsv"; : > "$RAW/stats.tsv"; : > "$RAW/counts.tsv"; : > "$RAW/hashes.tsv"; : > "$RAW/summary.log"
runid="${PREFIX}-quiet"
hash=$(ap9_sha16 "$runid")
printf 'quiet\t%s\n' "$hash" >> "$RAW/hashes.tsv"
printf 'quiet\tquiet\tnone\t\t%s\t\t\t\n' "$runid" >> "$RAW/manifest.tsv"
echo "=== quiet run (${QUIET}s, no pod stopped)"
prepare_mcp
start_load llm quiet-base-llm "$runid"
start_load mcp quiet-base-mcp "$runid" "$SID"
sleep "$QUIET"
stop_pair quiet base quiet-base
expected=$(sum_offered "$RAW/stats/quiet-base-llm.json" "$RAW/stats/quiet-base-mcp.json")
wait_records "$hash" "$expected" quiet

# --- stops: one pod or container at a time
for spec in $STOPS; do
  if [[ "$spec" == kill:* ]]; then
    comp=${spec#kill:}
    id="container-$comp"; method=crictl-kill
  else
    comp=$spec
    id="$comp"; method=delete-pod
  fi
  case "$comp" in gateway | guard | collector | clickhouse | console | controller) ;; *)
    fail "STOPS names gateway, guard, collector, clickhouse, console, controller or kill:<component>, not '$spec'" ;;
  esac
  runid="${PREFIX}-${id}"
  hash=$(ap9_sha16 "$runid")
  printf '%s\t%s\n' "$id" "$hash" >> "$RAW/hashes.tsv"
  pod=$(ap9_pod_for "$comp")
  if [[ -z "$pod" ]]; then
    echo "  pods in $NS: $(kubectl -n "$NS" get pods -o name 2>&1 | tr '\n' ' ')" >&2
    fail "no Running pod found for $comp"
  fi
  old_uid=$(ap9_pod_uid "$pod")
  old_restarts=0
  [[ "$method" == crictl-kill ]] && old_restarts=$(ap9_restarts "$pod")
  echo "=== stop $id ($method on $comp, pod $pod)"
  prepare_mcp
  start_load llm "$id-during-llm" "$runid"
  start_load mcp "$id-during-mcp" "$runid" "$SID"
  sleep "$BEFORE"
  stop_started=$(ap9_now)
  t0=$(ap9_epoch)
  if [[ "$method" == delete-pod ]]; then
    kubectl -n "$NS" delete pod "$pod" --wait=false >/dev/null
    if ! ap9_wait_new_pod "$comp" "$pod" "$old_uid" "$READY_TIMEOUT"; then
      kubectl -n "$NS" get pods -o wide >&2 || true
      fail "stop $id: no Ready pod for $comp within ${READY_TIMEOUT}s"
    fi
    ready_pod=$AP9_READY_POD
  else
    ap9_crictl_kill "$pod" || fail "crictl kill on $pod failed"
    if ! ap9_wait_restarted "$pod" "$old_restarts" "$READY_TIMEOUT"; then
      fail "container kill of $pod: the container did not restart and become Ready within ${READY_TIMEOUT}s"
    fi
    ready_pod=$pod
  fi
  t1=$(ap9_epoch)
  ready_after=$(python3 -c 'import sys; print(round(float(sys.argv[2]) - float(sys.argv[1]), 2))' "$t0" "$t1")
  echo "  $id: ready after ${ready_after}s ($ready_pod)"
  sleep "$SETTLE"
  stop_pair "$id" during "$id-during"
  prepare_mcp
  start_load llm "$id-after-llm" "$runid"
  start_load mcp "$id-after-mcp" "$runid" "$SID"
  sleep "$AFTER"
  stop_pair "$id" after "$id-after"
  printf '%s\tstop\t%s\t%s\t%s\t%s\t%s\t%s\n' "$id" "$method" "$comp" "$runid" "$stop_started" "$ready_after" "$ready_pod" >> "$RAW/manifest.tsv"
  expected=$(sum_offered "$RAW/stats/$id-during-llm.json" "$RAW/stats/$id-during-mcp.json" "$RAW/stats/$id-after-llm.json" "$RAW/stats/$id-after-mcp.json")
  wait_records "$hash" "$expected" "$id"
done

FINISHED_AT=$(ap9_now)
CANDIDATE_JSON=$(ap9_candidate_json "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE")
python3 test/ap9_report.py meta --suite restarts --started "$STARTED" --finished "$FINISHED_AT" --previous null --candidate "$CANDIDATE_JSON" \
  --set rate_per_path="$RATE" --set before_seconds="$BEFORE" --set after_seconds="$AFTER" --set settle_seconds="$SETTLE" \
  --set quiet_seconds="$QUIET" --set drain_timeout_seconds="$DRAIN_TIMEOUT" --set ready_timeout_seconds="$READY_TIMEOUT" \
  --set request_timeout="$REQUEST_TIMEOUT" \
  --set stops="$STOPS" --set candidate_image="$CANDIDATE_IMAGE" --set candidate_version="$CANDIDATE_VERSION" \
  --set audit="on (chart default)" --set out="$OUT" --out "$RAW/meta.json"
python3 test/ap9_report.py restarts --manifest "$RAW/manifest.tsv" --stats "$RAW/stats.tsv" --counts "$RAW/counts.tsv" \
  --hashes "$RAW/hashes.tsv" --meta "$RAW/meta.json" --out "$OUT/restarts.json"
python3 - "$OUT/restarts.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
print(f"restarts: pass={d['pass']} reason={d['reason']!r}")
q = d.get("quiet") or {}
print(f"  quiet: sent={q.get('calls_sent')} stored={q.get('records_stored')} lost={q.get('lost_records')}")
for s in d.get("stops", []):
    print(f"  {s['id']}: sent={s['calls_sent']} stored={s['records_stored']} lost={s['lost_records']} "
          f"lost_answered={s['lost_answered_records']} statuses={s['statuses']} ready={s['ready_after_seconds']}s")
PY
# shellcheck disable=SC2034
FINISHED=1
exit 0
