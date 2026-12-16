#!/usr/bin/env bash
# Restarts under load (AP9, docs/performance.md). Runs against an installed candidate cluster (like test/bench.sh) with
# the chart defaults (audit on, evidence.enabled true). Steady load from a pod in the cluster:
#   llm-key  POST /v1/chat/completions through the gateway with a personal API key at RATE req/s
#   mcp-mask tools/call of crm_get_rows through the gateway and the guard at RATE req/s (default 25 + 25 = 50/s)
# Every measured request carries its own session header value <run_id>-<tag>-<n> (x-claude-code-session-id); the
# gateway stores the first 16 hex characters of its SHA-256 in ambit.session.client of the call record. A window's
# records are the call records (no ambit.kind) in the window's time range with a non-empty session hash. For each stop:
#   the suite sends load at steady rate, stops one target, waits until it is Ready again, sends load again, stops the
#   load, waits for the audit records to arrive (until distinct records reach calls sent, or rows and distinct stay
#   unchanged for DRAIN_STABLE seconds, longer than the collector retry interval; DRAIN_TIMEOUT at most), then queries
#   ClickHouse for the rows and distinct session hashes of the window and reports:
#   calls_sent, answered, not_answered, statuses{HTTP code or "0" for a transport error}, records_stored (rows),
#   records_distinct, missing_records = max(0, calls_sent - records_distinct), duplicate_records = max(0, rows -
#   distinct), lost_records = missing_records, extra_distinct_records, lost_answered_records, count_confirmed,
#   query_errors. A ClickHouse query error is not a zero count: it is counted in query_errors, the count is
#   unconfirmed when no stable count was reached, and pass is false. A stop whose pod does not become Ready within
#   READY_TIMEOUT is recorded with its error, its running load is finalized, the JSON is written and the suite exits 0
#   with pass false.
# A quiet run first (no pod stopped) checks that calls sent, rows and distinct records are equal: pass is false if a
# record is missing, duplicated or unconfirmed, or if a stop did not become Ready or recorded an error.
# Stops one at a time, each by kubectl delete pod, then one container kill through crictl (SIGKILL) on the node of
# the selected pod, as test/step12.sh: gateway guard collector clickhouse console controller kill:gateway (STOPS
# overrides the list). Console-originated audit records are not measured (see explanations.console_shutdown_issue_394):
# known behaviour #394 is that the console drops its own audit records it cannot send after its 10 s shutdown limit,
# counted in ambit_console_audit_send_failures_total{reason="closed"} and alerted by AmbitConsoleAuditSendFailed; this
# suite sends gateway traffic only and counts gateway call records.
# Settings (environment): RATE (25 per path, total 2*RATE), BEFORE (15 s of load before the stop), AFTER (30 s of load
#   after the pod is Ready and SETTLE), SETTLE (5 s between Ready and the phase change), QUIET (20 s quiet run),
#   DRAIN_TIMEOUT (120 s to wait for ClickHouse records to settle), DRAIN_STABLE (35 s unchanged accepted as settled),
#   READY_TIMEOUT (300 s for a pod to be Ready), REQUEST_TIMEOUT (10s, a request that takes longer counts as a
#   transport error), STOPS ("gateway guard collector clickhouse console controller kill:gateway"),
#   CANDIDATE_IMAGE (ambit-console:dev), CANDIDATE_VERSION (the chart version in charts/ambit/Chart.yaml),
#   OUT ($PWD/results, created when missing). NS must be ambit-system (the test manifests name it).
# Results: $OUT/restarts.json (raw in $OUT/raw/restarts/). Common top-level fields: suite, pass, reason, previous
# (null), candidate {chart_version,commit,image}, settings, machine {hostname,runner,os,kernel,arch,cpu_model,
# cpu_cores,memory_bytes,kind_version,kubernetes_version}, started, finished. Suite fields: quiet{...}, stops[]{id,
# kind,method,target,pod,run_id,window_started,window_ended,error,stop_started,ready_after_seconds,calls_sent,
# completed,errors,answered,not_answered,statuses,records_stored,records_distinct,duplicate_records,missing_records,
# extra_distinct_records,lost_records,extra_records,lost_answered_records,count_confirmed,query_errors,
# incomplete_count,by_path,phases}, totals{...}, console_audit_loss_measured (false), match, explanations.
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
ap9_require_kind_cluster
[[ "$NS" == ambit-system ]] || fail "restarts.sh needs namespace ambit-system (the test manifests name it), not $NS"
export OPENROUTER_KEY_FILE=/nonexistent
G=ambitproject.dev
RATE=${RATE:-25}
BEFORE=${BEFORE:-15}
AFTER=${AFTER:-30}
SETTLE=${SETTLE:-5}
QUIET=${QUIET:-20}
DRAIN_TIMEOUT=${DRAIN_TIMEOUT:-120}
DRAIN_STABLE=${DRAIN_STABLE:-35}
READY_TIMEOUT=${READY_TIMEOUT:-300}
REQUEST_TIMEOUT=${REQUEST_TIMEOUT:-10s}
MAX_IN_FLIGHT=${MAX_IN_FLIGHT:-512}
STOPS=${STOPS:-"gateway guard collector clickhouse console controller kill:gateway"}
CANDIDATE_IMAGE=${CANDIDATE_IMAGE:-ambit-console:dev}
CANDIDATE_VERSION=${CANDIDATE_VERSION:-$(ap9_chart_version)}
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
POD=ap9-restarts-load
if [[ ! "$RATE" =~ ^[0-9]+$ ]] || (( RATE <= 0 )); then fail "RATE must be a positive whole rate in requests per second per path"; fi
for v in BEFORE AFTER SETTLE QUIET DRAIN_TIMEOUT DRAIN_STABLE READY_TIMEOUT; do
  [[ "${!v}" =~ ^[0-9]+$ ]] || fail "$v must be a whole number of seconds"
done
[[ "$REQUEST_TIMEOUT" =~ ^[0-9]+s$ ]] || fail "REQUEST_TIMEOUT must be seconds such as 10s"
if [[ ! "$MAX_IN_FLIGHT" =~ ^[0-9]+$ ]] || (( MAX_IN_FLIGHT <= 0 )); then fail "MAX_IN_FLIGHT must be a positive whole number"; fi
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
  in_pod sh -c 'curl -s -D - -o /dev/null -H "Authorization: Bearer $(cat /tmp/jwt)" -H "Content-Type: application/json" -H "$1" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{},\"clientInfo\":{\"name\":\"restarts\",\"version\":\"1\"}}}" "$2"' \
    sh "$ACCEPT" "$MCP_GW" |
    awk 'tolower($1)=="mcp-session-id:"{print $2}' | tr -d '\r'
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
      -session-header x-claude-code-session-id -session-prefix "${runid}-${tag}" -timeout "$REQUEST_TIMEOUT" -max-in-flight "$MAX_IN_FLIGHT" -stats-file "$stats")
  else
    a=(-url "$MCP_GW" -rate "$RATE" -duration 1h -warmup 0s -token-file /tmp/jwt -body-file /tmp/mcp.json -mcp
      -header "$ACCEPT" -header "Mcp-Session-Id: $sid" -session-header x-claude-code-session-id -session-prefix "${runid}-${tag}"
      -timeout "$REQUEST_TIMEOUT" -max-in-flight "$MAX_IN_FLIGHT" -stats-file "$stats")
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
ap9_time_sql() { python3 -c 'import datetime; print(datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M:%S.%f"))'; }

# wait_records WID EXPECTED WINDOW_STARTED WINDOW_ENDED: queries rows and distinct session hashes in the window's
# time range. A query error is counted, never turned into 0. The count is confirmed when distinct reaches EXPECTED,
# or rows and distinct are unchanged for DRAIN_STABLE seconds; DRAIN_TIMEOUT bounds the wait. Appends
# WID<TAB>rows<TAB>distinct<TAB>confirmed<TAB>query_errors to the counts file (empty counts when no query worked).
wait_records() { # wid expected window_started window_ended
  local wid=$1 expected=$2 ws=$3 we=$4
  local end=$((SECONDS + DRAIN_TIMEOUT)) last="" stable=0 rows="" distinct="" confirmed=false qerr=0 out r d
  local sql="SELECT count(), uniqExact(LogAttributes['ambit.session.client']) FROM otel.otel_logs WHERE Timestamp >= toDateTime64('$ws', 9, 'UTC') AND Timestamp <= toDateTime64('$we', 9, 'UTC') AND LogAttributes['ambit.kind'] = '' AND mapContains(LogAttributes, 'ambit.session.client') AND LogAttributes['ambit.session.client'] != ''"
  while (( SECONDS < end )); do
    if out=$(ap9_ch "$sql" 2>/dev/null) && [[ -n "$out" ]]; then
      IFS=$'\t' read -r r d <<<"$out"
      if [[ "${r:-}" =~ ^[0-9]+$ && "${d:-}" =~ ^[0-9]+$ ]]; then
        rows=$r; distinct=$d
        if (( distinct == expected )); then confirmed=true; break; fi
        if [[ "$r/$d" == "$last" ]]; then stable=$((stable + 2)); else stable=0; last="$r/$d"; fi
        (( stable >= DRAIN_STABLE )) && { confirmed=true; break; }
      else
        qerr=$((qerr + 1)); stable=0; last=""
      fi
    else
      qerr=$((qerr + 1)); stable=0; last=""
    fi
    sleep 2
  done
  printf '%s\t%s\t%s\t%s\t%s\n' "$wid" "${rows:-}" "${distinct:-}" "$confirmed" "$qerr" >> "$RAW/counts.tsv"
  echo "  $wid: sent=$expected rows=${rows:-?} distinct=${distinct:-?} confirmed=$confirmed query_errors=$qerr"
}

# --- quiet run: the same count with no pod stopped must lose 0 records and have no duplicates
: > "$RAW/manifest.tsv"; : > "$RAW/stats.tsv"; : > "$RAW/counts.tsv"; : > "$RAW/summary.log"
runid="${PREFIX}-quiet"
printf 'quiet\tquiet\tnone\t\t%s\t\t\t\t\t\t\n' "$runid" >> "$RAW/manifest.tsv"
echo "=== quiet run (${QUIET}s, no pod stopped)"
prepare_mcp
window_started=$(ap9_time_sql)
start_load llm quiet-base-llm "$runid"
start_load mcp quiet-base-mcp "$runid" "$SID"
sleep "$QUIET"
stop_pair quiet base quiet-base
window_ended=$(ap9_time_sql)
expected=$(sum_offered "$RAW/stats/quiet-base-llm.json" "$RAW/stats/quiet-base-mcp.json")
wait_records quiet "$expected" "$window_started" "$window_ended"
# append the window times to the quiet manifest row (the row was written before the times were known)
python3 - "$RAW/manifest.tsv" quiet "$window_started" "$window_ended" <<'PY'
import sys
path, wid, ws, we = sys.argv[1:5]
lines = open(path).read().splitlines()
for i, line in enumerate(lines):
    cols = line.split("\t")
    if cols[0] == wid:
        while len(cols) < 11:
            cols.append("")
        cols[8], cols[9] = ws, we
        lines[i] = "\t".join(cols)
open(path, "w").write("\n".join(lines) + "\n")
PY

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
  echo "=== stop $id ($method on $comp)"
  prepare_mcp
  pod=$(ap9_pod_for "$comp")
  if [[ -z "$pod" ]]; then
    echo "  pods in $NS: $(kubectl -n "$NS" get pods -o name 2>&1 | tr '\n' ' ')" >&2
    fail "no Running pod found for $comp"
  fi
  old_uid=$(ap9_pod_uid "$pod")
  old_restarts=0
  [[ "$method" == crictl-kill ]] && old_restarts=$(ap9_restarts "$pod")
  window_started=$(ap9_time_sql)
  start_load llm "$id-during-llm" "$runid"
  start_load mcp "$id-during-mcp" "$runid" "$SID"
  sleep "$BEFORE"
  stop_started=$(ap9_now)
  t0=$(ap9_epoch)
  stop_error=""
  ready_pod=""
  if [[ "$method" == delete-pod ]]; then
    kubectl -n "$NS" delete pod "$pod" --wait=false >/dev/null
    if ap9_wait_new_pod "$comp" "$pod" "$old_uid" "$READY_TIMEOUT"; then
      ready_pod=$AP9_READY_POD
    else
      stop_error="pod did not become Ready within ${READY_TIMEOUT}s"
    fi
  else
    if ! ap9_crictl_kill "$pod"; then
      stop_error="crictl kill on $pod failed"
    elif ap9_wait_restarted "$pod" "$old_restarts" "$READY_TIMEOUT"; then
      ready_pod=$pod
    else
      stop_error="container did not restart and become Ready within ${READY_TIMEOUT}s"
    fi
  fi
  if [[ -z "$stop_error" ]]; then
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
  else
    echo "  $id: STOP FAILED: $stop_error" | tee -a "$RAW/summary.log"
    ready_after=""
    stop_pair "$id" during "$id-during"
  fi
  window_ended=$(ap9_time_sql)
  printf '%s\tstop\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$id" "$method" "$comp" "$runid" "$stop_started" "$ready_after" "$ready_pod" "$window_started" "$window_ended" "$stop_error" >> "$RAW/manifest.tsv"
  stats_files=("$RAW/stats/$id-during-llm.json" "$RAW/stats/$id-during-mcp.json")
  [[ -f "$RAW/stats/$id-after-llm.json" ]] && stats_files+=("$RAW/stats/$id-after-llm.json" "$RAW/stats/$id-after-mcp.json")
  expected=$(sum_offered "${stats_files[@]}")
  wait_records "$id" "$expected" "$window_started" "$window_ended"
  if [[ -n "$stop_error" ]]; then
    echo "=== stop failed; writing the JSON with pass false"
    break
  fi
done

FINISHED_AT=$(ap9_now)
CANDIDATE_JSON=$(ap9_candidate_json "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE")
python3 test/ap9_report.py meta --suite restarts --started "$STARTED" --finished "$FINISHED_AT" --previous null --candidate "$CANDIDATE_JSON" \
  --set rate_per_path="$RATE" --set before_seconds="$BEFORE" --set after_seconds="$AFTER" --set settle_seconds="$SETTLE" \
  --set quiet_seconds="$QUIET" --set drain_timeout_seconds="$DRAIN_TIMEOUT" --set drain_stable_seconds="$DRAIN_STABLE" \
  --set ready_timeout_seconds="$READY_TIMEOUT" --set request_timeout="$REQUEST_TIMEOUT" --set max_in_flight="$MAX_IN_FLIGHT" --set stops="$STOPS" \
  --set candidate_image="$CANDIDATE_IMAGE" --set candidate_version="$CANDIDATE_VERSION" \
  --set audit="on (chart default)" --set out="$OUT" --out "$RAW/meta.json"
python3 test/ap9_report.py restarts --manifest "$RAW/manifest.tsv" --stats "$RAW/stats.tsv" --counts "$RAW/counts.tsv" \
  --meta "$RAW/meta.json" --out "$OUT/restarts.json"
python3 - "$OUT/restarts.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
print(f"restarts: pass={d['pass']} reason={d['reason']!r}")
q = d.get("quiet") or {}
print(f"  quiet: sent={q.get('calls_sent')} rows={q.get('records_stored')} distinct={q.get('records_distinct')} missing={q.get('missing_records')} duplicate={q.get('duplicate_records')} confirmed={q.get('count_confirmed')}")
for s in d.get("stops", []):
    print(f"  {s['id']}: sent={s['calls_sent']} rows={s['records_stored']} distinct={s['records_distinct']} missing={s['missing_records']} duplicate={s['duplicate_records']} statuses={s['statuses']} ready={s['ready_after_seconds']}s confirmed={s['count_confirmed']} error={s.get('error')}")
PY
# shellcheck disable=SC2034
FINISHED=1
exit 0
