#!/usr/bin/env bash
# Breaking point under load (AP9, docs/performance.md). Runs against an installed candidate cluster (like test/bench.sh)
# with the chart defaults: audit trail on (evidence.enabled true by default since 0.9.0), budgets, guard masking.
# Sends open-loop load from a pod inside the cluster at a rate that doubles from START_RATE, separately:
#   llm-key  POST /v1/chat/completions through the gateway with a personal API key
#   mcp-mask tools/call of crm_get_rows through the gateway and the guard (masking on)
# STOP RULE (the same rule for each step of both paths): a valid step fails when errors/offered > ERROR_RATE_PCT
# (1 %) or p99 > P99_LIMIT_MS (1000 ms); the path stops at its first failed step. A step whose sender could not
# sustain the requested rate (skipped ticks at MAX_IN_FLIGHT, or the largest scheduling lag was over 1 s) is an
# invalid measurement, not a breaking point: the rate is retried up to SENDER_ATTEMPTS (3) times, each attempt is
# recorded with its attempt number and outcome (passed, failed or invalid), and if every attempt is invalid the
# path's breaking point stays unknown (measurement_valid false) and the suite fails. Latency is measured from the
# scheduled tick to the first byte, so a delayed dispatch shows in p99. The JSON records every step, the last rate
# that passed, the first rate that failed, and the watched pod that limited the failing step: an OOMKilled or
# restarted pod of gateway, guard, collector, ClickHouse, console or controller first; otherwise a pod at 80 % or more
# of its memory or CPU limit; otherwise the pod with the highest CPU peak; otherwise the highest memory peak.
# Settings (environment): START_RATE (50), MAX_RATE (3200), DURATION (20s, measured part of a step), WARMUP (5s),
#   REQUEST_TIMEOUT (15s, a request that takes longer counts as an error), MAX_IN_FLIGHT (2048; a request that
#   arrives while this many are in flight is skipped and counted in sender.skipped), ERROR_RATE_PCT (1), P99_LIMIT_MS (1000),
#   SAMPLE_SECONDS (2, kubectl top interval), SENDER_ATTEMPTS (3 attempts at a rate whose sender could not sustain
#   it), PATHS ("llm-key mcp-mask"), CANDIDATE_IMAGE (ambit-console:dev; the image built and loaded in the kind
#   node), CANDIDATE_VERSION (the chart version in charts/ambit/Chart.yaml), OUT ($PWD/results, created when missing).
# Results: $OUT/stress.json (raw measurements in $OUT/raw/stress/). Common top-level fields: suite, pass, reason,
# previous (null), candidate {chart_version,commit,image}, settings, machine {hostname,runner,os,kernel,arch,
# cpu_model,cpu_cores,memory_bytes,kind_version,kubernetes_version}, started, finished. Suite fields: rule
# {max_error_rate_pct,max_p99_ms,fail_if,limiter_rule}, paths.<path> {steps[]{rate,attempt,outcome,valid_measurement,
# step_seconds,sender{planned,offered,skipped,dispatched,achieved_rate,max_lag_ms,p99_lag_ms,sustained},offered,skipped,
# completed,errors,error_rate_pct,p50_ms,p95_ms,p99_ms,statuses,passed,fail_reasons,invalid_reasons,limiting_pod,pods},
# last_passed_rate, first_failed_rate, measurement_valid, invalid_steps,
# breaking_point{last_passed_rate,first_failed_rate,limiting_pod,known,measurement_valid,invalid_steps}}.
# pass is true when both release paths (llm-key and mcp-mask, or the paths of PATHS) have a valid failed step (a
# breaking point was found before MAX_RATE with a sustained sender); false otherwise, with reason naming what is
# missing or which path's measurement is invalid.
# Exit code: 0 when the suite ran and wrote its JSON, even when pass is false; non-zero when it could not run
# (setup error) or could not write the JSON.
# Run as one locked unit on a quiet machine:
#   lockf -k /tmp/ambit-kind.lock sh -c 'make image IMAGE=ambit-console:ap9 install && CANDIDATE_IMAGE=ambit-console:ap9 test/stress.sh'
set -euo pipefail
cd "$(dirname "$0")/.."
# Resolve OUT and remove an old verdict before any validation can exit (a failed run never leaves an old report).
out_early=${OUT:-$PWD/results}
if ! mkdir -p "$out_early"; then echo "FAIL stress.sh: cannot create OUT=$out_early" >&2; exit 2; fi
out_early=$(cd "$out_early" && pwd)
rm -f "$out_early/stress.json"
export OUT=$out_early
[[ -s "${KUBECONFIG:-}" ]] || { echo "FAIL stress.sh: KUBECONFIG must name the kubeconfig file of the cluster under test" >&2; exit 2; }
kubectl config current-context >/dev/null || { echo "FAIL stress.sh: kubectl cannot read the context of KUBECONFIG=$KUBECONFIG" >&2; exit 2; }
NS=${1:-ambit-system}
# shellcheck disable=SC1091
source test/lib.sh
# shellcheck disable=SC1091
source test/lib-ap9.sh
ap9_require_kind_cluster
[[ "$NS" == ambit-system ]] || fail "stress.sh needs namespace ambit-system (the test manifests name it), not $NS"
export OPENROUTER_KEY_FILE=/nonexistent
G=ambitproject.dev
START_RATE=${START_RATE:-50}
MAX_RATE=${MAX_RATE:-3200}
DURATION=${DURATION:-20s}
WARMUP=${WARMUP:-5s}
REQUEST_TIMEOUT=${REQUEST_TIMEOUT:-15s}
MAX_IN_FLIGHT=${MAX_IN_FLIGHT:-2048}
ERROR_RATE_PCT=${ERROR_RATE_PCT:-1}
P99_LIMIT_MS=${P99_LIMIT_MS:-1000}
SAMPLE_SECONDS=${SAMPLE_SECONDS:-2}
SENDER_ATTEMPTS=${SENDER_ATTEMPTS:-3}
PATHS=${PATHS:-"llm-key mcp-mask"}
CANDIDATE_IMAGE=${CANDIDATE_IMAGE:-ambit-console:dev}
CANDIDATE_VERSION=${CANDIDATE_VERSION:-$(ap9_chart_version)}
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
POD=ap9-stress-load
[[ "$START_RATE" =~ ^[0-9]+$ && "$MAX_RATE" =~ ^[0-9]+$ ]] || fail "START_RATE and MAX_RATE must be whole rates in requests per second"
(( START_RATE > 0 && MAX_RATE >= START_RATE )) || fail "START_RATE must be positive and not above MAX_RATE"
[[ "$DURATION" =~ ^[0-9]+s$ && "$WARMUP" =~ ^[0-9]+s$ ]] || fail "DURATION and WARMUP must be seconds such as 20s and 5s"
[[ "$REQUEST_TIMEOUT" =~ ^[0-9]+s$ ]] || fail "REQUEST_TIMEOUT must be seconds such as 15s"
if [[ ! "$MAX_IN_FLIGHT" =~ ^[0-9]+$ ]] || (( MAX_IN_FLIGHT <= 0 )); then fail "MAX_IN_FLIGHT must be a positive whole number"; fi
if [[ ! "$SENDER_ATTEMPTS" =~ ^[0-9]+$ ]] || (( SENDER_ATTEMPTS <= 0 )); then fail "SENDER_ATTEMPTS must be a positive whole number"; fi
DUR_SECS=${DURATION%s}
WARM_SECS=${WARMUP%s}
LOAD_DURATION="$((DUR_SECS + WARM_SECS))s"
ap9_out_init stress
STARTED=$(ap9_now)
ap9_check_chart_deps
helm status ambit -n "$NS" >/dev/null 2>&1 || fail "Ambit is not installed in namespace $NS; install the candidate first"
ap9_image_values "$W/candidate-image.yaml" "$CANDIDATE_IMAGE"
export AMBIT_EXTRA_VALUES="$W/candidate-image.yaml"

KEYIDS=()
SPID=""
# shellcheck disable=SC2329
cleanup() {
  set +e
  if [[ -n "$SPID" ]]; then kill "$SPID" 2>/dev/null; wait "$SPID" 2>/dev/null; SPID=""; fi
  kubectl -n "$NS" delete pod "$POD" --ignore-not-found --wait=false >/dev/null 2>&1
  kubectl -n "$NS" delete "budgets.$G" stress --ignore-not-found >/dev/null 2>&1
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1
  for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/keys/$id" >/dev/null 2>&1 || true; done
}
# shellcheck disable=SC2154
trap 'rc=$?; cleanup; on_exit $rc' EXIT

# --- setup: test identity provider, mock model, crm server with the guard, budget, personal key, sender pod
ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: stress }
spec: { group: ml-research, userRequestsPerDay: 100000000, groupRequestsPerDay: 100000000 }
YAML
kubectl -n "$NS" rollout status deploy/crm deploy/ambit-guard deploy/ambit-otel-collector --timeout=240s >/dev/null
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null || fail "crm tools not pinned"
kubectl -n "$NS" wait "budgets.$G" stress --for=condition=Ready --timeout=60s >/dev/null || fail "budget not Ready"
[[ "$(ap9_ch "SHOW TABLES FROM otel LIKE 'otel_logs'")" == otel_logs ]] || fail "the audit trail is off: stress runs with the chart defaults (evidence.enabled true) and needs otel_logs"
sign_in keycloak user09 user09-test-pass || fail "sign in as user09"
mkkey stress llm

kubectl -n "$NS" delete pod "$POD" --ignore-not-found >/dev/null
# The chart's LimitRange gives a pod without resources a memory limit of 512Mi. The sender passes it at 1600 requests per
# second, is killed (exit 137), and the suite has no result (#1301). The sender is not a part under test: it gets its own limit.
kubectl -n "$NS" run "$POD" --image="$CURL_IMAGE" --restart=Never --override-type=strategic \
  --overrides="{\"spec\":{\"containers\":[{\"name\":\"$POD\",\"resources\":{\"requests\":{\"memory\":\"64Mi\"},\"limits\":{\"memory\":\"4Gi\"}}}]}}" \
  --command -- sleep 86400 >/dev/null
kubectl -n "$NS" wait pod "$POD" --for=condition=Ready --timeout=300s >/dev/null
arch=$(kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$W/load" ./test/load || fail "build the load tool"
kubectl -n "$NS" cp "$W/load" "$POD:/tmp/load" >/dev/null
in_pod() { kubectl -n "$NS" exec -i "$POD" -- "$@"; }
# Why the load tool can have been killed. At the memory limit the kubelet ends the whole container, then only the pod status
# says so (it can take a few seconds); while the container runs, the kernel's count of processes it killed for memory.
sender_memory() {
  local try why events
  for try in 1 2 3 4 5; do
    why=$(kubectl -n "$NS" get pod "$POD" -o jsonpath='{.status.containerStatuses[0].state.terminated.reason}' 2>/dev/null) || why=""
    if [[ -n "$why" ]]; then echo "the sender container ended: $why"; return; fi
    if events=$(in_pod sh -c 'grep -w oom_kill /sys/fs/cgroup/memory.events' 2>/dev/null); then echo "$events"; return; fi
    sleep 2
  done
  echo "not readable"
}
# put NAME: a file in the sender pod. kubectl exec -i can deliver an empty file rarely (#274), so the size is checked
# and the copy repeated until it matches.
put() {
  cat > "$W/put.$1"
  local want; want=$(wc -c < "$W/put.$1" | tr -d ' ')
  local try
  for try in 1 2 3 4 5; do
    if in_pod sh -c "cat > /tmp/$1" < "$W/put.$1" && [[ $(in_pod sh -c "wc -c < /tmp/$1" </dev/null | tr -d ' ') == "$want" ]]; then return 0; fi
    echo "  copy of $1 into the sender pod arrived with the wrong size (try $try of 5); copying again" >&2
  done
  echo "could not copy $1 (${want} bytes) into the sender pod" >&2
  return 1
}
echo '{"model":"mock/echo","messages":[{"role":"user","content":"Summarize the build log in one line."}]}' | put llm.json || fail "copy llm.json into the sender pod"
echo '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"crm_get_rows","arguments":{"n":50}}}' | put mcp.json || fail "copy mcp.json into the sender pod"
printf '%s' "$KEY" | put key || fail "copy key into the sender pod"
: | put none || fail "copy empty token file into the sender pod"

LLM_GW=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
MCP_GW=http://mcp.localtest.me:$HOST_PORT/mcp
ACCEPT='Accept: application/json, text/event-stream'
# A token through Keycloak (which goes to the gateway): during a retry after a high-load step the gateway may be
# restarting, so wait up to 60 s for a token instead of failing the run.
token_ok() { local t; t=$(token "$1" 2>/dev/null || true); [[ -n "$t" ]] || return 1; printf '%s' "$t" | put jwt; }
fresh_token() {
  local end=$((SECONDS + 60))
  while (( SECONDS < end )); do
    if token_ok "$1"; then return 0; fi
    sleep 2
  done
  fail "no token for $1 after 60s"
}
# shellcheck disable=SC2016
mcp_session() {
  in_pod sh -c 'curl -s -D - -o /dev/null -H "Authorization: Bearer $(cat /tmp/jwt)" -H "Content-Type: application/json" -H "$1" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{},\"clientInfo\":{\"name\":\"stress\",\"version\":\"1\"}}}" "$2"' \
    sh "$ACCEPT" "$MCP_GW" |
    awk 'tolower($1)=="mcp-session-id:"{print $2}' | tr -d '\r'
}
mcp_run_session() {
  local r="" end=$((SECONDS + 90))
  while (( SECONDS < end )); do
    if token_ok user01; then
      SID=$(mcp_session 2>/dev/null || true)
      if [[ -n "$SID" ]]; then
        r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID" 2>/dev/null || true)
        [[ "$r" == *'"result"'* ]] && return 0
      else
        echo "  no MCP session through the gateway yet"; sleep 2; continue
      fi
    fi
    echo "  MCP session not ready: ${r:0:200}"; sleep 2
  done
  fail "no working MCP session through the gateway: ${r:0:300}"
}
one() { # url tokenfile body [header...]: the headers go as positional arguments, never inside the sh script
  local u=$1 t=$2 b=$3
  shift 3
  local -a hs=()
  local x
  for x in "$@"; do hs+=(-H "$x"); done
  # shellcheck disable=SC2016
  in_pod sh -c 'u=$1; t=$2; b=$3; shift 3; exec curl -s -H "Authorization: Bearer $(cat "/tmp/$t")" -H "Content-Type: application/json" "$@" -d @"/tmp/$b" "$u"' sh "$u" "$t" "$b" ${hs[@]+"${hs[@]}"}
}

fresh_token user01
[[ $(one "$LLM_GW" key llm.json) == *'"choices"'* ]] || fail "the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
# shellcheck disable=SC2016
wait_for 30 '[[ $(one "$LLM_GW" key llm.json) == *"\"choices\""* ]]' || fail "the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
mcp_run_session
r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID")
[[ "$r" == *'<EMAIL>'* && "$r" != *minsu.kim@example.com* ]] || fail "the guard did not mask the crm result: ${r:0:300}"

if ! kubectl -n "$NS" top pods --no-headers >/dev/null 2>&1; then
  make -s metrics-server >/dev/null 2>&1 || true
fi
metrics_ok=0
for _ in $(seq 1 60); do
  if kubectl -n "$NS" top pods --no-headers >/dev/null 2>&1; then metrics_ok=1; break; fi
  sleep 2
done
[[ $metrics_ok == 1 ]] || fail "kubectl top pods does not answer (metrics-server is needed for the pod stats; run make metrics-server)"
echo "setup ready; measuring $PATHS from $START_RATE to $MAX_RATE req/s in steps of ${DURATION} (warm-up ${WARMUP})"

# sample_pods: kubectl top lines "epoch pod cpu memory" into a file until the stop file exists
sample_pods() { # out interval stopfile
  local out=$1 interval=$2 stop=$3 ts
  while [[ ! -f "$stop" ]]; do
    ts=$(date +%s)
    kubectl -n "$NS" top pods --no-headers 2>/dev/null | awk -v ts="$ts" '{print ts "\t" $1 "\t" $2 "\t" $3}' >> "$out" || true
    sleep "$interval"
  done
}

: > "$RAW/manifest.tsv"; : > "$RAW/summary.log"
for path in $PATHS; do
  [[ "$path" == llm-key || "$path" == mcp-mask ]] || fail "PATHS entries are llm-key and mcp-mask, not '$path'"
  rate=$START_RATE
  stop_rate=false
  while (( rate <= MAX_RATE )); do
    attempt=1
    while :; do
      id="$path-$rate"
      (( attempt > 1 )) && id="$path-$rate-attempt$attempt"
      if [[ "$path" == mcp-mask ]]; then fresh_token user01; mcp_run_session; fi
      kubectl -n "$NS" get pods -o json > "$RAW/$id-pods-start.json"
      top="$RAW/$id-top.tsv"; : > "$top"
      stopf="$W/stop-$id"; rm -f "$stopf"
      step_started=$(ap9_now)
      sample_pods "$top" "$SAMPLE_SECONDS" "$stopf" &
      SPID=$!
      stats_in_pod="/tmp/stats-$id.json"
      : > "$W/load.err"
      if [[ "$path" == llm-key ]]; then
        line=$(in_pod /tmp/load -url "$LLM_GW" -rate "$rate" -duration "$LOAD_DURATION" -warmup "$WARMUP" -token-file /tmp/key \
          -body-file /tmp/llm.json -timeout "$REQUEST_TIMEOUT" -max-in-flight "$MAX_IN_FLIGHT" -short-close -stats-file "$stats_in_pod" 2>"$W/load.err") ||
          fail "load tool failed on $path at $rate: $(head -c 300 "$W/load.err") (sender memory events: $(sender_memory))"
      else
        # shellcheck disable=SC2086
        line=$(in_pod /tmp/load -url "$MCP_GW" -rate "$rate" -duration "$LOAD_DURATION" -warmup "$WARMUP" -token-file /tmp/jwt \
          -body-file /tmp/mcp.json -header "$ACCEPT" -header "Mcp-Session-Id: $SID" -mcp -timeout "$REQUEST_TIMEOUT" -max-in-flight "$MAX_IN_FLIGHT" -short-close -stats-file "$stats_in_pod" 2>"$W/load.err") ||
          fail "load tool failed on $path at $rate: $(head -c 300 "$W/load.err") (sender memory events: $(sender_memory))"
      fi
      touch "$stopf"; wait "$SPID" 2>/dev/null || true; SPID=""
      step_ended=$(ap9_now)
      kubectl -n "$NS" get pods -o json > "$RAW/$id-pods-end.json"
      [[ ! -s "$W/load.err" ]] || sed "s/^/  $path $rate /" "$W/load.err" | tee -a "$RAW/summary.log"
      got=0
      for _ in 1 2 3 4 5; do
        if in_pod cat "$stats_in_pod" > "$RAW/$id-load.json" 2>/dev/null &&
          python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$RAW/$id-load.json" >/dev/null 2>&1; then got=1; break; fi
        sleep 1
      done
      [[ $got == 1 ]] || fail "could not read the load stats of $path at $rate (attempt $attempt)"
      [[ "$line" =~ ^p50=[0-9.]+ms\ p95=[0-9.]+ms\ p99=[0-9.]+ms\ offered=[0-9]+\ completed=[0-9]+\ errors=[0-9]+$ ]] ||
        fail "unexpected output of test/load on $path at $rate (attempt $attempt): $line"
      echo "$path $rate attempt $attempt $line" | tee -a "$RAW/summary.log"
      python3 test/ap9_report.py pods-aggregate --top "$top" --pods-start "$RAW/$id-pods-start.json" --pods-end "$RAW/$id-pods-end.json" \
        --started-at "$step_started" --ended-at "$step_ended" --out "$RAW/$id-pods.json"
      printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$path" "$rate" "$RAW/$id-load.json" "$RAW/$id-pods.json" "$DUR_SECS" "$attempt" >> "$RAW/manifest.tsv"
      verdict=$(python3 test/ap9_report.py stress-verdict --stats "$RAW/$id-load.json" --max-error-pct "$ERROR_RATE_PCT" --max-p99-ms "$P99_LIMIT_MS")
      echo "  $path at $rate req/s (attempt $attempt of $SENDER_ATTEMPTS): $verdict" | tee -a "$RAW/summary.log"
      if [[ "$verdict" == pass ]]; then
        rate=$((rate * 2))
        break
      fi
      if [[ "$verdict" == invalid:* ]]; then
        if (( attempt < SENDER_ATTEMPTS )); then
          echo "  sender could not sustain $rate req/s; retrying the rate (attempt $((attempt + 1)) of $SENDER_ATTEMPTS)" | tee -a "$RAW/summary.log"
          attempt=$((attempt + 1))
          continue
        fi
        echo "  sender could not sustain $rate req/s after $SENDER_ATTEMPTS attempts; measurement invalid, breaking point unknown" | tee -a "$RAW/summary.log"
        stop_rate=true
        break
      fi
      stop_rate=true
      break
    done
    [[ "$stop_rate" == true ]] && break
  done
done

FINISHED_AT=$(ap9_now)
CANDIDATE_JSON=$(ap9_candidate_json "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE")
python3 test/ap9_report.py meta --suite stress --started "$STARTED" --finished "$FINISHED_AT" --previous null --candidate "$CANDIDATE_JSON" \
  --set start_rate="$START_RATE" --set max_rate="$MAX_RATE" --set duration="$DURATION" --set warmup="$WARMUP" \
  --set error_rate_pct="$ERROR_RATE_PCT" --set p99_limit_ms="$P99_LIMIT_MS" --set sample_seconds="$SAMPLE_SECONDS" \
  --set request_timeout="$REQUEST_TIMEOUT" --set max_in_flight="$MAX_IN_FLIGHT" --set sender_attempts="$SENDER_ATTEMPTS" \
  --set paths="$PATHS" --set candidate_image="$CANDIDATE_IMAGE" --set candidate_version="$CANDIDATE_VERSION" \
  --set audit="on (chart default)" --set out="$OUT" --out "$RAW/meta.json"
python3 test/ap9_report.py stress --manifest "$RAW/manifest.tsv" --meta "$RAW/meta.json" \
  --max-error-pct "$ERROR_RATE_PCT" --max-p99-ms "$P99_LIMIT_MS" --out "$OUT/stress.json"
python3 - "$OUT/stress.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
print(f"stress: pass={d['pass']} reason={d['reason']!r}")
for p, r in d.get("paths", {}).items():
    lim = r["breaking_point"].get("limiting_pod")
    print(f"  {p}: last_passed={r['last_passed_rate']} first_failed={r['first_failed_rate']} "
          f"limiter={(lim or {}).get('component')}/{(lim or {}).get('reason')}")
PY
# shellcheck disable=SC2034
FINISHED=1
exit 0
