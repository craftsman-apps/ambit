#!/usr/bin/env bash
# Restarts under load (AP9, docs/performance.md). Runs against an installed candidate cluster (like test/bench.sh) with
# the chart defaults (audit on, evidence.enabled true, two collectors). Steady load from a pod in the cluster:
#   llm-key  POST /v1/chat/completions through the gateway with a personal API key at RATE req/s
#   mcp-mask tools/call of crm_get_rows through the gateway and the guard at RATE req/s (default 25 + 25 = 50/s)
# Every measured request carries its own session header value <run_id>-<tag>-<n> (x-claude-code-session-id); the
# gateway stores the first 16 hex characters of its SHA-256 in ambit.session.client of the call record. The load tool
# writes the hash, the dispatch time (RFC 3339 UTC, milliseconds) AND the result of each request it actually dispatched
# to a sessions file (-sessions-file): the HTTP status; 0 only when nothing of the request was written to a connection;
# -1 when it was written (fully or partly) and no HTTP answer came. A result 0 request is counted in
# not_connected_requests, not in lost_records; a result -1 request without a record counts as lost in
# unanswered_without_record. Skipped ticks (the MAX_IN_FLIGHT limit) are counted
# separately and are not sent requests, not calls_sent and not missing records.
# A window's records are the call records (no ambit.kind) whose session hash is one of those dispatched hashes, in a
# wider time window (MATCH_WINDOW_PAD_SECONDS on both sides; the hash set is unique per window and the host clock
# can differ from the cluster clock): ClickHouse joins rows to that set per hash in blocks sent on stdin (rows with
# any other session hash are reported as unrelated_session_rows and ignored). The hash list never goes into a
# command argument. For each stop:
#   the suite sends load at steady rate, stops one target, waits until it is Ready again, sends load again, stops the
#   load, waits for the audit records to arrive. The count is confirmed only after the collector's clickhouse exporter
#   queue and in-flight requests are 0 on every collector pod and the matched counts stay unchanged for DRAIN_STABLE
#   seconds (longer than the collector batch interval; the exporter's queue and retry state are read from its internal
#   metrics); DRAIN_TIMEOUT bounds the wait. After that the audit-gap, matched-hash and console results are polled
#   until stable for EXTRAS_STABLE seconds (90 s: the console retries a gap record only after more than 60 s plus a
#   tick), bounded by EXTRAS_TIMEOUT (DRAIN_TIMEOUT + 60); the counts (rows, distinct, duplicates) are read again in
#   that settled poll and replace the window's counts row. A deadline result is incomplete. The JSON reports:
#   calls_sent (dispatched requests), calls_skipped, answered, not_answered, statuses{HTTP code; "0" when nothing was
#   written to a connection; "-1" when the request was written and no HTTP answer came}, dispatched_session_hashes,
#   records_stored (matched rows), records_distinct, missing_records (dispatched hashes without a row),
#   duplicate_records (rows of a dispatched hash above one per hash), duplicate_hashes, lost_records = missing_records
#   minus not_connected_without_record (a "0" request is not lost; a "-1" request without a record is lost),
#   not_connected_requests, not_connected_without_record, unanswered_requests, unanswered_without_record,
#   extra_distinct_records, lost_answered_records (by hash), unrelated_session_rows, count_confirmed,
#   exporter_drained, query_errors, metrics_errors, load_errors, hash_errors, incomplete_count. A ClickHouse query
#   error or missing collector metric is not a zero count: it is counted, the count is unconfirmed when no stable
#   drained count was reached, and pass is false.
# A stop failure (pod deletion/rollout/scale error, failed load finalization, no MCP session after readiness, or a pod
# that does not become Ready within READY_TIMEOUT) is recorded as the stop's error, its running load is finalized, the
# JSON is written, and the suite exits 0 with pass false. The stop row is recorded in the manifest before the disruptive
# action, and the old suite JSON is removed as soon as OUT is resolved (before any validation).
# A quiet run first (no pod stopped) checks that calls sent, distinct records and rows are equal: pass is false if a
# record is missing, duplicated or unconfirmed, or if a stop did not become Ready or recorded an error.
# Planned stops: one at a time, gateway, guard, collector, clickhouse, collector+clickhouse (rollout restart of both at
#   the same time), console, controller by deleting the pod with its normal grace time; "clickhouse:12m" scales the
#   StatefulSet to 0, holds it away for 12 minutes under load and scales it back. A planned stop must lose 0 audit
#   records (lost_records = 0, else pass is false); a planned stop must give no audit-gap record, except
#   collector+clickhouse where records with reason store-away are allowed and counted in store_away_gap_records. A duplicate record in
#   a planned stop is allowed when ALLOW_DUPLICATES=1 (default) and fails when ALLOW_DUPLICATES=0; the value used is in
#   the JSON (allow_duplicates, settings.allow_duplicates, duplicate_rule) and lost_records still counts gateway calls.
# Kills: kill:gateway and kill:collector SIGKILL the first container through crictl (as test/step12.sh). Lost records
#   are allowed only from the last seconds: every lost request must have been dispatched within 2 s before the
#   container ended (its finishedAt time from the Pod status; whole seconds, so 1 s tolerance applies on both
#   sides: age -1 s to 3 s; for the collector a request dispatched after the end is also allowed until the new
#   container was ready, container_ready), and exactly one audit-gap record (ambit.kind = audit-gap, docs/audit.md) for
#   the killed part with reason unclean-stop must have a valid range near end-3 s/end (collector: up to 3 s after
#   container_ready) and cover every lost record. The JSON
#   fields are planned, container_ended, kill_window_seconds, kill_recency_*, lost_records_*_kill_window,
#   gap_*, and the matched hashes are queried per kill window to name the lost hashes.
# Console records (issue 394): during a planned console stop a small load on the host calls GET /api/keys without a
#   session every CONSOLE_INTERVAL seconds; every 401 asks the console for a refusal record (ambit.kind=refusal, area
#   console-api, reason not-signed-in, route GET /api/keys). A console stop needs answered 401 requests before the
#   stop and after the pod is Ready again, else it is not measured and pass is false; the suite compares answered
#   actions with the records stored (and suppresses) and reports console_actions_*, console_records_* and
#   console_measured; a lost console record fails pass. Known behaviour #394 stays: requests still running after the
#   10 s shutdown limit can lose their record; one short request each 10 s does not exercise it. The suite does not
#   measure an upgrade from a previous release.
# Settings (environment): RATE (25 per path, total 2*RATE), BEFORE (15 s of load before the stop), AFTER (30 s of load
#   after the pod is Ready and SETTLE), SETTLE (5 s between Ready and the phase change), QUIET (20 s quiet run),
#   DRAIN_TIMEOUT (300 s to wait for ClickHouse records to settle), DRAIN_STABLE (35 s of drained unchanged counts
#   accepted as settled), READY_TIMEOUT (300 s for a pod to be Ready), REQUEST_TIMEOUT (10s, a request that takes
#   longer counts as a transport error), MAX_IN_FLIGHT (512; excess ticks are skipped and counted in calls_skipped),
#   STOPS ("gateway guard collector clickhouse clickhouse:12m collector+clickhouse console controller kill:gateway
#   kill:collector"), ALLOW_DUPLICATES (1 default; 0 makes a duplicate in a planned stop fail), CONSOLE_INTERVAL
#   (10 s between the small console actions), JWT_REFRESH_SECONDS (60 s token refresh during clickhouse:12m),
#   MATCH_WINDOW_PAD_SECONDS (600 s wider window for the match, gap and console queries), EXTRAS_STABLE (90 s),
#   EXTRAS_TIMEOUT (DRAIN_TIMEOUT+60),
#   CANDIDATE_IMAGE (ambit-console:dev), CANDIDATE_VERSION (the chart version
#   in charts/ambit/Chart.yaml), OUT ($PWD/results, created when missing). NS must be ambit-system (the test manifests
#   name it).
# Results: $OUT/restarts.json (raw in $OUT/raw/restarts/). Common top-level fields: suite, pass, reason, previous
# (null), candidate {chart_version,commit,image}, settings, machine {hostname,runner,os,kernel,arch,cpu_model,
# cpu_cores,memory_bytes,kind_version,kubernetes_version}, started, finished. Suite fields: quiet{...}, stops[]{id,
# kind,planned,method,target,pod,run_id,window_started,window_ended,error,stop_started,ready_after_seconds,
# container_ended,container_ready,away_seconds,calls_sent,calls_skipped,completed,errors,answered,not_answered,statuses,
# dispatched_session_hashes,records_stored,records_distinct,duplicate_records,duplicate_hashes,missing_records,
# lost_records,not_connected_requests,not_connected_without_record,unanswered_requests,unanswered_without_record,extra_distinct_records,extra_records,
# lost_answered_records,unrelated_session_rows,count_confirmed,
# exporter_drained,query_errors,metrics_errors,load_errors,hash_errors,incomplete_count,by_path,phases,
# duplicate_ok,duplicate_problem,gap_*,kill_recency_*,lost_records_*_kill_window,console_*,problems}, totals{...},
# allow_duplicates, duplicate_rule, kill_window_seconds, console_audit_loss_measured, not_measured, rule, match,
# explanations.
# Exit code: 0 when the suite ran and wrote its JSON, even when pass is false; non-zero when it could not run
# (setup error) or could not write the JSON.
# Run as one locked unit on a quiet machine:
#   lockf -k /tmp/ambit-kind.lock sh -c 'make image IMAGE=ambit-console:ap9 install && CANDIDATE_IMAGE=ambit-console:ap9 test/restarts.sh'
set -euo pipefail
cd "$(dirname "$0")/.."
# Resolve OUT and remove an old verdict before any validation can exit (a failed run never leaves an old report).
out_early=${OUT:-$PWD/results}
if ! mkdir -p "$out_early"; then echo "FAIL restarts.sh: cannot create OUT=$out_early" >&2; exit 2; fi
out_early=$(cd "$out_early" && pwd)
rm -f "$out_early/restarts.json"
export OUT=$out_early
[[ -s "${KUBECONFIG:-}" ]] || { echo "FAIL restarts.sh: KUBECONFIG must name the kubeconfig file of the cluster under test" >&2; exit 2; }
kubectl config current-context >/dev/null || { echo "FAIL restarts.sh: kubectl cannot read the context of KUBECONFIG=$KUBECONFIG" >&2; exit 2; }
NS=${1:-ambit-system}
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
# The limit for a count to settle. After the 12 minute ClickHouse outage the collector waits up to 45 s for its next
# try, then sends the backlog, and then the count must stay unchanged for DRAIN_STABLE (35 s).
DRAIN_TIMEOUT=${DRAIN_TIMEOUT:-300}
DRAIN_STABLE=${DRAIN_STABLE:-35}
READY_TIMEOUT=${READY_TIMEOUT:-300}
REQUEST_TIMEOUT=${REQUEST_TIMEOUT:-10s}
MAX_IN_FLIGHT=${MAX_IN_FLIGHT:-512}
STOPS=${STOPS:-"$AP9_RESTARTS_DEFAULT_STOPS"}
ALLOW_DUPLICATES=${ALLOW_DUPLICATES:-1}
CONSOLE_INTERVAL=${CONSOLE_INTERVAL:-10}
JWT_REFRESH_SECONDS=${JWT_REFRESH_SECONDS:-60}
MATCH_WINDOW_PAD_SECONDS=${MATCH_WINDOW_PAD_SECONDS:-600}
EXTRAS_STABLE=${EXTRAS_STABLE:-90}
EXTRAS_TIMEOUT=${EXTRAS_TIMEOUT:-$((DRAIN_TIMEOUT + 60))}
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
case "$ALLOW_DUPLICATES" in 0|1) ;; *) fail "ALLOW_DUPLICATES must be 0 or 1";; esac
if [[ ! "$CONSOLE_INTERVAL" =~ ^[0-9]+$ ]] || (( CONSOLE_INTERVAL <= 0 )); then fail "CONSOLE_INTERVAL must be a positive whole number of seconds"; fi
if [[ ! "$JWT_REFRESH_SECONDS" =~ ^[0-9]+$ ]] || (( JWT_REFRESH_SECONDS <= 0 )); then fail "JWT_REFRESH_SECONDS must be a positive whole number of seconds"; fi
if [[ ! "$MATCH_WINDOW_PAD_SECONDS" =~ ^[0-9]+$ ]]; then fail "MATCH_WINDOW_PAD_SECONDS must be a whole number of seconds"; fi
if [[ ! "$EXTRAS_STABLE" =~ ^[0-9]+$ ]]; then fail "EXTRAS_STABLE must be a whole number of seconds"; fi
if [[ ! "$EXTRAS_TIMEOUT" =~ ^[0-9]+$ ]] || (( EXTRAS_TIMEOUT <= 0 )); then fail "EXTRAS_TIMEOUT must be a positive whole number of seconds"; fi
ap9_out_init restarts
STARTED=$(ap9_now)
PREFIX="ap9restarts$(date +%s)$$"
ap9_check_chart_deps
helm status ambit -n "$NS" >/dev/null 2>&1 || fail "Ambit is not installed in namespace $NS; install the candidate first"
ap9_image_values "$W/candidate-image.yaml" "$CANDIDATE_IMAGE"
export AMBIT_EXTRA_VALUES="$W/candidate-image.yaml"

KEYIDS=()
CONSOLE_PID=""
# shellcheck disable=SC2329
cleanup() {
  set +e
  if declare -F stop_console_load >/dev/null 2>&1; then stop_console_load; fi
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
# put NAME: a file in the sender pod; returns 1 when the copy did not arrive with the right size. kubectl exec -i can
# deliver an empty file rarely (#274), so the size is checked and the copy repeated until it matches.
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
printf '%s' "$(token user01)" | put jwt || fail "copy jwt into the sender pod"

LLM_GW=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
MCP_GW=http://mcp.localtest.me:$HOST_PORT/mcp
ACCEPT='Accept: application/json, text/event-stream'
fresh_token_try() {
  local t; t=$(token "$1" 2>/dev/null || true)
  [[ -n "$t" ]] || return 1
  printf '%s' "$t" | put jwt.new || return 1
  in_pod mv /tmp/jwt.new /tmp/jwt >/dev/null 2>&1
}
fresh_token() { fresh_token_try "$1" || fail "no token for $1"; }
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
prepare_mcp_try() {
  local sid
  fresh_token_try user01 || return 1
  sid=$(mcp_session)
  [[ -n "$sid" ]] || return 1
  SID=$sid
  return 0
}

[[ $(one "$LLM_GW" key llm.json) == *'"choices"'* ]] || fail "the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
# shellcheck disable=SC2016
wait_for 30 '[[ $(one "$LLM_GW" key llm.json) == *"\"choices\""* ]]' || fail "the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
mcp_run_session
r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID")
[[ "$r" == *'<EMAIL>'* && "$r" != *minsu.kim@example.com* ]] || fail "the guard did not mask the crm result: ${r:0:300}"

# --- load control in the sender pod: the load tool stops on SIGTERM and writes its result line, stats JSON and the
# session hashes of the requests it dispatched.
ACTIVE_TAGS=()
SEEN_STOP_TAGS=("quiet=quiet")
seen_stop_tag() { # tag: sets SEEN_STOP_TAG_OWNER and returns 0 when tag is already used by a stop of this run
  local e
  for e in "${SEEN_STOP_TAGS[@]}"; do
    if [[ "${e%%=*}" == "$1" ]]; then SEEN_STOP_TAG_OWNER=${e#*=}; return 0; fi
  done
  return 1
}
# ACTIVE_TAGS holds cleaned tags (start_load_tag), so a raw stop id is cleaned here before the comparison.
tag_active() { local t want; want=$(ap9_load_tag "$1"); for t in ${ACTIVE_TAGS[@]+"${ACTIVE_TAGS[@]}"}; do [[ "$t" == "$want" ]] && return 0; done; return 1; }
tag_remove() { local -a n=(); local t; for t in ${ACTIVE_TAGS[@]+"${ACTIVE_TAGS[@]}"}; do [[ "$t" == "$1" ]] || n+=("$t"); done; ACTIVE_TAGS=(${n[@]+"${n[@]}"}); }
start_load() { # path tag runid [sid]
  local path=$1 tag=$2 runid=$3 sid=${4:-}
  local out="/tmp/out-$tag" err="/tmp/err-$tag" stats="/tmp/stats-$tag.json" pidf="/tmp/pid-$tag" hashes="/tmp/hashes-$tag"
  local session_prefix; session_prefix=$(ap9_load_tag "${runid}-${tag}")
  local -a a
  if [[ "$path" == llm ]]; then
    a=(-url "$LLM_GW" -rate "$RATE" -duration 1h -warmup 0s -token-file /tmp/key -body-file /tmp/llm.json
      -session-header x-claude-code-session-id -session-prefix "$session_prefix" -sessions-file "$hashes"
      -timeout "$REQUEST_TIMEOUT" -max-in-flight "$MAX_IN_FLIGHT" -stats-file "$stats")
  else
    a=(-url "$MCP_GW" -rate "$RATE" -duration 1h -warmup 0s -token-file /tmp/jwt -body-file /tmp/mcp.json -mcp
      -header "$ACCEPT" -header "Mcp-Session-Id: $sid" -session-header x-claude-code-session-id -session-prefix "$session_prefix"
      -sessions-file "$hashes" -timeout "$REQUEST_TIMEOUT" -max-in-flight "$MAX_IN_FLIGHT" -stats-file "$stats")
  fi
  # shellcheck disable=SC2016
  exec_pod sh -c 'out=$1; err=$2; stats=$3; pidf=$4; hashes=$5; shift 5; rm -f "$out" "$err" "$stats" "$pidf" "$hashes"; nohup /tmp/load "$@" >"$out" 2>"$err" </dev/null & echo $! >"$pidf"' \
    sh "$out" "$err" "$stats" "$pidf" "$hashes" "${a[@]}" >/dev/null
}
start_load_tag() { # path tag runid [sid]
  local path=$1 raw=$2 tag
  shift 2
  tag=$(ap9_load_tag "$raw")
  if start_load "$path" "$tag" "$@"; then ACTIVE_TAGS+=("$tag"); return 0; fi
  return 1
}
# stop_load TAG DEST-without-extension: sends SIGTERM, waits for the result line and stats JSON, copies the stats,
# result and session hashes out of the pod. Returns 1 with a message when the load did not stop or its stats cannot
# be read; never exits the script, so the caller can record the stop error and write the JSON.
stop_load() { # tag dest-without-json
  local tag=$1 dest=$2
  local out="/tmp/out-$tag" err="/tmp/err-$tag" stats="/tmp/stats-$tag.json" pidf="/tmp/pid-$tag" hashes="/tmp/hashes-$tag"
  local msg="" end finished=0 got=0
  # shellcheck disable=SC2016
  exec_pod sh -c 'kill -TERM "$(cat "$1")" 2>/dev/null || true' sh "$pidf" >/dev/null 2>&1 || true
  end=$((SECONDS + 60))
  while (( SECONDS < end )); do
    # shellcheck disable=SC2016
    if exec_pod sh -c 'test -s "$1" && grep -q "errors=" "$2"' sh "$stats" "$out" >/dev/null 2>&1; then finished=1; break; fi
    sleep 1
  done
  if [[ $finished != 1 ]]; then
    msg="load $tag did not stop within 60 s after SIGTERM"
    # shellcheck disable=SC2016
    exec_pod sh -c 'kill -KILL "$(cat "$1")" 2>/dev/null || true' sh "$pidf" >/dev/null 2>&1 || true
  fi
  sleep 1
  for _ in 1 2 3 4 5; do
    if exec_pod cat "$stats" > "$dest.json" 2>/dev/null && python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$dest.json" >/dev/null 2>&1; then got=1; break; fi
    sleep 1
  done
  if [[ $got != 1 ]]; then
    rm -f "$dest.json"
    msg="${msg:+$msg; }could not read the stats of load $tag"
  fi
  exec_pod cat "$out" > "$dest.out" 2>/dev/null || true
  exec_pod cat "$err" > "$dest.err" 2>/dev/null || true
  exec_pod cat "$hashes" > "$dest.hashes" 2>/dev/null || rm -f "$dest.hashes"
  if [[ $finished == 1 && $got == 1 ]] && ! grep -q 'p50=' "$dest.out"; then
    msg="${msg:+$msg; }load $tag wrote no result line: $(head -c 300 "$dest.err" 2>/dev/null)"
  fi
  if [[ -n "$msg" ]]; then printf '%s\n' "$msg"; return 1; fi
  return 0
}
# stop_pair WID PHASE PREFIX: stops every running load of PREFIX (llm and mcp), appends the stats.tsv rows for those
# that were started (even when their stats are incomplete: the writer reports load_errors) and prints a summary.
# Returns 1 when a load did not stop or its stats could not be read.
stop_pair() { # wid phase prefix
  local wid=$1 phase=$2 prefix
  prefix=$(ap9_load_tag "$3")
  local -a errs=()
  local path tag msg l
  mkdir -p "$RAW/stats"
  for path in llm mcp; do
    tag="$prefix-$path"
    if tag_active "$tag"; then
      if msg=$(stop_load "$tag" "$RAW/stats/$tag"); then :; else errs+=("$msg"); fi
      tag_remove "$tag"
      if [[ "$path" == llm ]]; then printf '%s\t%s\tllm-key\t%s\n' "$wid" "$phase" "$RAW/stats/$tag.json" >> "$RAW/stats.tsv"
      else printf '%s\t%s\tmcp-mask\t%s\n' "$wid" "$phase" "$RAW/stats/$tag.json" >> "$RAW/stats.tsv"; fi
    fi
  done
  for path in llm mcp; do
    tag="$prefix-$path"
    if [[ -f "$RAW/stats/$tag.json" ]] && python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$RAW/stats/$tag.json" >/dev/null 2>&1; then
      l=$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("offered=%d skipped=%d errors=%d" % (d["offered"], d.get("skipped", 0), d["errors"]))' "$RAW/stats/$tag.json")
    elif [[ -f "$RAW/stats/$tag.out" ]]; then
      l="stats missing"
    elif tag_active "$tag"; then
      l="still running"
    else
      l="not started"
    fi
    echo "  $wid $phase: $path $l" | tee -a "$RAW/summary.log"
  done
  if (( ${#errs[@]} )); then printf '%s\n' "${errs[*]}"; return 1; fi
  return 0
}
ap9_time_sql() { python3 -c 'import datetime; print(datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M:%S.%f"))'; }
# collect_window_hashes WID: concatenate the session hash files of the window's started loads (from stats.tsv) into
# $RAW/hashes-WID.txt. The hashes are the ones of the requests actually dispatched by the load tool.
collect_window_hashes() {
  local wid=$1 out sf hf
  out="$RAW/hashes-$(ap9_load_tag "$1").txt"
  : > "$out"
  while IFS= read -r sf; do
    [[ -n "$sf" ]] || continue
    hf="${sf%.json}.hashes"
    [[ -s "$hf" ]] && cat "$hf" >> "$out"
  done < <(awk -F'\t' -v w="$wid" '$1==w {print $4}' "$RAW/stats.tsv")
}
# write_incomplete_counts WID: a counts row marked incomplete (used when the stop itself failed and no drained count
# is meaningful); the writer reports the stop error and incomplete_counts with pass false.
write_incomplete_counts() {
  local wid=$1 hfile cnt=0
  hfile="$RAW/hashes-$(ap9_load_tag "$1").txt"
  [[ -s "$hfile" ]] && cnt=$(wc -l < "$hfile" | tr -d ' ')
  printf '%s\t%s\t\t\t\t\t\tfalse\tfalse\t0\t0\n' "$wid" "$cnt" >> "$RAW/counts.tsv"
  echo "  $wid: audit count incomplete (the stop failed)"
}
# update_stop_row ID METHOD COMP RUNID STOP_STARTED READY_AFTER READY_POD WINDOW_STARTED WINDOW_ENDED ERROR
#   [CONTAINER_ENDED] [AWAY_SECONDS] [CONSOLE_SENT] [CONSOLE_ANSWERED] [CONSOLE_BEFORE] [CONSOLE_AFTER]:
# writes (or updates) the stop row of the manifest. Called with empty ready/error before the disruptive action, so
# the stop is recorded even if the script or a later step fails, and again at finalization.
update_stop_row() {
  python3 - "$RAW/manifest.tsv" "$@" <<'PY'
import sys
path = sys.argv[1]
vals = [x.replace("\t", " ").replace("\n", " ") for x in sys.argv[2:]]
vals = (vals + [""] * 17)[:17]
wid, method, comp, runid, ss, ra, pod, ws, we, err, ce, away, cs, ca, cb, caf, cr = vals
try:
    lines = [x for x in open(path).read().splitlines() if x.strip()]
except OSError:
    lines = []
out = []
done = False
for line in lines:
    cols = line.split("\t")
    if len(cols) >= 2 and cols[0] == wid and cols[1] == "stop":
        cols = (cols + [""] * 18)[:18]
        cols[2:18] = [method, comp, runid, ss, ra, pod, ws, we, err, ce, away, cs, ca, cb, caf, cr]
        out.append("\t".join(cols))
        done = True
    else:
        out.append(line)
if not done:
    out.append("\t".join([wid, "stop", method, comp, runid, ss, ra, pod, ws, we, err, ce, away, cs, ca, cb, caf, cr]))
open(path, "w").write("\n".join(out) + "\n")
PY
}
# start_console_load FILE / stop_console_load: the small console load of a planned console stop (issue 394). On the host,
# one GET /api/keys without a session every CONSOLE_INTERVAL seconds; the console answers 401 and writes one refusal
# record for it. Each attempt appends its HTTP code to FILE. The interval stays above the refusal recorder's limit (5
# at once, then one every 10 s), so the load does not suppress records.
start_console_load() {
  local f=$1
  : > "$f"
  (
    while :; do
      at=$(ap9_time_sql)
      code=$(command curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$BASE/api/keys" 2>/dev/null)
      [[ -n "$code" ]] || code=000
      printf '%s\t%s\n' "$at" "$code" >> "$f"
      sleep "$CONSOLE_INTERVAL"
    done
  ) &
  CONSOLE_PID=$!
}
stop_console_load() {
  if [[ -n "${CONSOLE_PID:-}" ]]; then
    kill "$CONSOLE_PID" 2>/dev/null || true
    wait "$CONSOLE_PID" 2>/dev/null || true
    CONSOLE_PID=""
  fi
}
# ap9_wait_rollout TIMEOUT RESOURCE...: waits until each resource rolled out and is ready again.
ap9_wait_rollout() {
  local timeout=$1 r
  shift
  for r in "$@"; do
    kubectl -n "$NS" rollout status "$r" --timeout="${timeout}s" >/dev/null 2>&1 || return 1
  done
  return 0
}
# ap9_collector_metrics: the internal Prometheus metrics of every Running collector pod, read from the sender pod through
# the pod IP (the NetworkPolicy leaves port 8888 open) and printed one after the other. Returns 1 when no collector pod
# answers. With two collectors, a drained count needs every one of them to have an empty queue and no send in flight.
# shellcheck disable=SC2329
ap9_collector_metrics() {
  local pods pod ip out
  pods=$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --field-selector=status.phase=Running -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  [[ -n "$pods" ]] || return 1
  for pod in $pods; do
    ip=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.status.podIP}' 2>/dev/null || true)
    [[ -n "$ip" ]] || return 1
    out=$(exec_pod curl -fsS --max-time 5 "http://$ip:8888/metrics" 2>/dev/null) || return 1
    printf '%s\n' "$out"
  done
}

# --- quiet run: the same count with no pod stopped must lose 0 records and have no duplicates
: > "$RAW/manifest.tsv"; : > "$RAW/stats.tsv"; : > "$RAW/counts.tsv"; : > "$RAW/summary.log"
: > "$RAW/gaps.tsv"; : > "$RAW/matched.tsv"; : > "$RAW/console.tsv"; : > "$RAW/settle.tsv"
# The stress suite before can end with the gateway still being killed: its records must not fall into this suite.
ap9_wait_stable_pods || fail "the Ambit pods are not stable before the quiet run"
runid="${PREFIX}-quiet"
echo "=== quiet run (${QUIET}s, no pod stopped)"
quiet_error=""
window_started=""; window_ended=""; SID=""
if ! prepare_mcp_try; then quiet_error="no MCP session through the gateway before the quiet run"; fi
if [[ -z "$quiet_error" ]]; then window_started=$(ap9_time_sql); fi
if [[ -z "$quiet_error" ]]; then
  if ! start_load_tag llm quiet-base-llm "$runid"; then quiet_error="could not start the quiet llm load"; fi
fi
if [[ -z "$quiet_error" ]]; then
  if ! start_load_tag mcp quiet-base-mcp "$runid" "$SID"; then quiet_error="could not start the quiet mcp load"; fi
fi
if [[ -z "$quiet_error" ]]; then sleep "$QUIET"; fi
if ! stop_pair quiet base quiet-base > "$W/quiet-pair.out" 2>&1; then
  quiet_error="${quiet_error:+$quiet_error; }$(tail -n 1 "$W/quiet-pair.out")"
fi
[[ -n "$window_ended" ]] || window_ended=$(ap9_time_sql)
[[ -n "$window_started" ]] || window_started=$(ap9_time_sql)
printf 'quiet\tquiet\tnone\t\t%s\t\t\t\t%s\t%s\t%s\t\t\t\t\t\t\n' "$runid" "$window_started" "$window_ended" "$quiet_error" >> "$RAW/manifest.tsv"
collect_window_hashes quiet
if [[ -z "$quiet_error" ]]; then
  ap9_wait_records quiet "$RAW/hashes-quiet.txt" "$window_started" "$window_ended"
  if declare -F ap9_wait_extras >/dev/null 2>&1; then
    ap9_wait_extras quiet "$window_started" "$window_ended" false
  fi
else
  echo "  quiet: STOP FAILED: $quiet_error" | tee -a "$RAW/summary.log"
  write_incomplete_counts quiet
fi

# --- stops: one pod or container at a time. Every failure during a stop is recorded as that stop's error, its load
# is finalized, and the report is written with pass false; the script exits 0.
if [[ -z "$quiet_error" ]]; then
  set +e
  for spec in $STOPS; do
    id=""; method=""; comp=""; away_seconds_spec=""
    STOP_ERROR=""
    case "$spec" in
      kill:*)
        comp=${spec#kill:}
        id="container-$comp"; method=crictl-kill
        case "$comp" in gateway | guard | collector | clickhouse | console | controller) ;; *)
          STOP_ERROR="STOPS names kill:gateway, kill:collector or another of gateway, guard, collector, clickhouse, console, controller, not '$spec'" ;;
        esac ;;
      collector+clickhouse)
        comp="collector+clickhouse"; id="collector+clickhouse"; method=rollout ;;
      clickhouse:*m)
        away_raw=${spec#clickhouse:}; away_min=${away_raw%m}
        if [[ "$away_raw" =~ ^[0-9]+m$ ]] && [[ "$away_min" =~ ^[0-9]+$ ]] && (( 10#$away_min > 0 )); then
          comp=clickhouse; id="$spec"; method=scale; away_seconds_spec=$(( 10#$away_min * 60 ))
        else
          comp=clickhouse; id="$spec"; method=scale
          STOP_ERROR="STOPS names clickhouse:<minutes>m such as clickhouse:12m, not '$spec'"
        fi ;;
      gateway | guard | collector | clickhouse | console | controller)
        comp=$spec; id="$comp"; method=delete-pod ;;
      *)
        comp=$spec; id="$spec"; method=delete-pod; away_seconds_spec=""
        STOP_ERROR="STOPS names gateway, guard, collector, clickhouse, clickhouse:<minutes>m, collector+clickhouse, console, controller or kill:<component>, not '$spec'" ;;
    esac
    is_kill=false; [[ "$method" == crictl-kill ]] && is_kill=true
    measure_console=false
    if [[ "$comp" == console && "$method" == delete-pod ]]; then measure_console=true; fi
    stop_tag=$(ap9_load_tag "$id")
    if [[ -z "$STOP_ERROR" ]]; then
      if seen_stop_tag "$stop_tag"; then
        STOP_ERROR="stop $id: two stops of this run get the same load tag $stop_tag (already used by stop $SEEN_STOP_TAG_OWNER)"
      else
        SEEN_STOP_TAGS+=("$stop_tag=$id")
      fi
    fi
    runid="${PREFIX}-${stop_tag}"
    echo "=== stop $id ($method on $comp)"
    window_started=""; stop_started=""; ready_after=""; ready_pod=""; pod=""; old_uid=""; old_uids=""; old_restarts=0
    container_ended=""; container_ready=""; stop_away=""; console_sent=""; console_answered=""; console_before=""; console_after=""
    console_started=false; stop_started_sql=""; ready_sql=""
    if [[ -z "$STOP_ERROR" ]]; then
      if ! prepare_mcp_try; then STOP_ERROR="no MCP session through the gateway before the stop"; fi
    fi
    if [[ -z "$STOP_ERROR" && "$comp" != "collector+clickhouse" ]]; then
      pod=$(ap9_pod_for "$comp" || true)
      if [[ -z "$pod" ]]; then
        echo "  pods in $NS: $(kubectl -n "$NS" get pods -o name 2>&1 | tr '\n' ' ')" >&2
        STOP_ERROR="no Running pod found for $comp"
      fi
    elif [[ "$comp" == "collector+clickhouse" ]]; then
      pod="collector+clickhouse"
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      if [[ "$comp" != "collector+clickhouse" ]]; then
        old_uid=$(ap9_pod_uid "$pod" || true)
        old_uids=$(ap9_pod_uids "$comp" | tr '\n' ' ' || true)
        [[ -n "${old_uids// /}" ]] || old_uids=$old_uid
        [[ "$method" == crictl-kill ]] && old_restarts=$(ap9_restarts "$pod" || echo 0)
      fi
      window_started=$(ap9_time_sql)
      if $measure_console; then start_console_load "$RAW/console-load-$stop_tag.txt"; console_started=true; fi
      if ! start_load_tag llm "$id-during-llm" "$runid"; then STOP_ERROR="could not start the during load for $id ($comp)"; fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      if ! start_load_tag mcp "$id-during-mcp" "$runid" "$SID"; then STOP_ERROR="could not start the during mcp load for $id ($comp)"; fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      sleep "$BEFORE"
      stop_started=$(ap9_now)
      stop_started_sql=$(ap9_time_sql)
      t0=$(ap9_epoch)
      # Record the stop before the disruptive action.
      update_stop_row "$id" "$method" "$comp" "$runid" "$stop_started" "" "" "$window_started" "" ""
      if [[ "$method" == delete-pod ]]; then
        if ! kubectl -n "$NS" delete pod "$pod" --wait=false >/dev/null 2>"$W/stop-err"; then
          STOP_ERROR="deleting pod $pod failed: $(head -c 180 "$W/stop-err" | tr '\n\t' '  ')"
        elif ap9_wait_new_pod "$comp" "$pod" "$old_uids" "$READY_TIMEOUT"; then
          ready_pod=$AP9_READY_POD
        else
          STOP_ERROR="pod did not become Ready within ${READY_TIMEOUT}s"
        fi
      elif [[ "$method" == crictl-kill ]]; then
        if ! ap9_crictl_kill "$pod"; then
          STOP_ERROR="crictl kill on $pod failed"
        elif ap9_wait_restarted "$pod" "$old_restarts" "$READY_TIMEOUT"; then
          ready_pod=$pod
          container_ready=$(ap9_time_sql) # the new container: a lost call later than this is not from the kill
          container_ended=$(ap9_container_ended "$pod" || true)
          [[ -n "$container_ended" ]] || STOP_ERROR="container end time of $pod was not recorded after the kill"
        else
          STOP_ERROR="container did not restart and become Ready within ${READY_TIMEOUT}s"
        fi
      elif [[ "$method" == rollout ]]; then
        # Both rollout restarts start at the same time (as a chart upgrade that changes both).
        rc1=0; rc2=0; p1=""; p2=""
        kubectl -n "$NS" rollout restart deployment/ambit-otel-collector >/dev/null 2>"$W/stop-err" &
        p1=$!
        kubectl -n "$NS" rollout restart statefulset/ambit-clickhouse >/dev/null 2>>"$W/stop-err" &
        p2=$!
        wait "$p1" || rc1=$?
        wait "$p2" || rc2=$?
        if [[ "$rc1" != 0 || "$rc2" != 0 ]]; then
          STOP_ERROR="rollout restart of collector and ClickHouse failed: $(head -c 180 "$W/stop-err" | tr '\n\t' '  ')"
        elif ap9_wait_rollout "$READY_TIMEOUT" deployment/ambit-otel-collector statefulset/ambit-clickhouse; then
          ready_pod="collector+clickhouse"
        else
          STOP_ERROR="collector and ClickHouse did not become Ready within ${READY_TIMEOUT}s"
        fi
      elif [[ "$method" == scale ]]; then
        if ! kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=0 >/dev/null 2>"$W/stop-err"; then
          STOP_ERROR="scaling ClickHouse to 0 failed: $(head -c 180 "$W/stop-err" | tr '\n\t' '  ')"
        elif ! ap9_wait_pod_gone "$pod" "$READY_TIMEOUT"; then
          STOP_ERROR="ClickHouse pod did not go away after scaling to 0 within ${READY_TIMEOUT}s${AP9_POD_GONE_ERROR:+: $AP9_POD_GONE_ERROR}"
        else
          away_started=$(ap9_epoch)
          # One extra second: the loop wakes on whole seconds, and the reported duration in fractions must not be short.
          away_end=$((SECONDS + away_seconds_spec + 1))
          while (( SECONDS < away_end )); do
            remaining=$((away_end - SECONDS))
            step=$(( remaining < JWT_REFRESH_SECONDS ? remaining : JWT_REFRESH_SECONDS ))
            sleep "$step"
            if (( SECONDS < away_end )); then
              if ! fresh_token_try user01; then
                echo "  $id: could not refresh the MCP token during the ClickHouse outage; trying again at the next interval" >&2
              fi
            fi
          done
          away_ended=$(ap9_epoch)
          stop_away=$(python3 -c 'import sys; print(round(float(sys.argv[2]) - float(sys.argv[1]), 2))' "$away_started" "$away_ended")
          if ! kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=1 >/dev/null 2>"$W/stop-err"; then
            STOP_ERROR="scaling ClickHouse back to 1 failed: $(head -c 180 "$W/stop-err" | tr '\n\t' '  ')"
          elif ap9_wait_new_pod clickhouse "$pod" "$old_uid" "$READY_TIMEOUT"; then
            ready_pod=$AP9_READY_POD
          else
            STOP_ERROR="ClickHouse did not become Ready within ${READY_TIMEOUT}s after scaling back"
          fi
        fi
      fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      t1=$(ap9_epoch)
      ready_sql=$(ap9_time_sql)
      ready_after=$(python3 -c 'import sys; print(round(float(sys.argv[2]) - float(sys.argv[1]), 2))' "$t0" "$t1")
      echo "  $id: ready after ${ready_after}s ($ready_pod)"
      sleep "$SETTLE"
      if ! stop_pair "$id" during "$id-during" > "$W/pair.out" 2>&1; then
        STOP_ERROR="finalizing the during load failed: $(tail -n 1 "$W/pair.out")"
      fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      if ! prepare_mcp_try; then
        STOP_ERROR="no MCP session through the gateway after the pod became Ready"
      fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      if ! start_load_tag llm "$id-after-llm" "$runid"; then STOP_ERROR="could not start the after load for $id ($comp)"; fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      if ! start_load_tag mcp "$id-after-mcp" "$runid" "$SID"; then STOP_ERROR="could not start the after mcp load for $id ($comp)"; fi
    fi
    if [[ -z "$STOP_ERROR" ]]; then
      sleep "$AFTER"
      if ! stop_pair "$id" after "$id-after" > "$W/pair.out" 2>&1; then
        STOP_ERROR="finalizing the after load failed: $(tail -n 1 "$W/pair.out")"
      fi
    fi
    # Any load still running (a failure before or during its phase) is finalized and recorded as incomplete.
    if tag_active "$id-during-llm" || tag_active "$id-during-mcp"; then
      if ! stop_pair "$id" during "$id-during" > "$W/pair.out" 2>&1; then
        STOP_ERROR="${STOP_ERROR:+$STOP_ERROR; }finalizing the during load failed: $(tail -n 1 "$W/pair.out")"
      fi
    fi
    if tag_active "$id-after-llm" || tag_active "$id-after-mcp"; then
      if ! stop_pair "$id" after "$id-after" > "$W/pair.out" 2>&1; then
        STOP_ERROR="${STOP_ERROR:+$STOP_ERROR; }finalizing the after load failed: $(tail -n 1 "$W/pair.out")"
      fi
    fi
    if $console_started; then
      stop_console_load
      if [[ -f "$RAW/console-load-$stop_tag.txt" ]]; then
        console_sent=$(wc -l < "$RAW/console-load-$stop_tag.txt" | tr -d ' ')
        console_answered=$(awk -F'\t' '$2=="401"{n++} END{print n+0}' "$RAW/console-load-$stop_tag.txt")
        if [[ -n "$stop_started_sql" ]]; then
          console_before=$(awk -F'\t' -v s="$stop_started_sql" '$2=="401" && $1 < s {n++} END{print n+0}' "$RAW/console-load-$stop_tag.txt")
        else
          console_before=0
        fi
        if [[ -n "$ready_sql" ]]; then
          console_after=$(awk -F'\t' -v r="$ready_sql" '$2=="401" && $1 >= r {n++} END{print n+0}' "$RAW/console-load-$stop_tag.txt")
        else
          console_after=0
        fi
      else
        console_sent=0; console_answered=0; console_before=0; console_after=0
      fi
    fi
    window_ended=$(ap9_time_sql)
    [[ -n "$window_started" ]] || window_started=$window_ended
    update_stop_row "$id" "$method" "$comp" "$runid" "$stop_started" "$ready_after" "$ready_pod" "$window_started" "$window_ended" "$STOP_ERROR" "$container_ended" "$stop_away" "$console_sent" "$console_answered" "$console_before" "$console_after" "$container_ready"
    collect_window_hashes "$id"
    if [[ -n "$STOP_ERROR" ]]; then
      echo "  $id: STOP FAILED: $STOP_ERROR" | tee -a "$RAW/summary.log"
      write_incomplete_counts "$id"
      break
    fi
    ap9_wait_records "$id" "$RAW/hashes-$stop_tag.txt" "$window_started" "$window_ended"
    if declare -F ap9_wait_extras >/dev/null 2>&1; then
      ap9_wait_extras "$id" "$window_started" "$window_ended" "$console_started"
    fi
  done
  set -e
fi

FINISHED_AT=$(ap9_now)
CANDIDATE_JSON=$(ap9_candidate_json "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE")
python3 test/ap9_report.py meta --suite restarts --started "$STARTED" --finished "$FINISHED_AT" --previous null --candidate "$CANDIDATE_JSON" \
  --set rate_per_path="$RATE" --set before_seconds="$BEFORE" --set after_seconds="$AFTER" --set settle_seconds="$SETTLE" \
  --set quiet_seconds="$QUIET" --set drain_timeout_seconds="$DRAIN_TIMEOUT" --set drain_stable_seconds="$DRAIN_STABLE" \
  --set ready_timeout_seconds="$READY_TIMEOUT" --set request_timeout="$REQUEST_TIMEOUT" --set max_in_flight="$MAX_IN_FLIGHT" --set stops="$STOPS" \
  --set allow_duplicates="$ALLOW_DUPLICATES" --set console_interval_seconds="$CONSOLE_INTERVAL" \
  --set jwt_refresh_seconds="$JWT_REFRESH_SECONDS" --set match_window_pad_seconds="$MATCH_WINDOW_PAD_SECONDS" \
  --set extras_stable_seconds="$EXTRAS_STABLE" --set extras_timeout_seconds="$EXTRAS_TIMEOUT" \
  --set format_version=2 \
  --set candidate_image="$CANDIDATE_IMAGE" --set candidate_version="$CANDIDATE_VERSION" \
  --set audit="on (chart default)" --set out="$OUT" --out "$RAW/meta.json"
python3 test/ap9_report.py restarts --manifest "$RAW/manifest.tsv" --stats "$RAW/stats.tsv" --counts "$RAW/counts.tsv" \
  --gaps "$RAW/gaps.tsv" --matched "$RAW/matched.tsv" --console "$RAW/console.tsv" --settle "$RAW/settle.tsv" \
  --meta "$RAW/meta.json" --out "$OUT/restarts.json"
python3 - "$OUT/restarts.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
print(f"restarts: pass={d['pass']} allow_duplicates={d.get('allow_duplicates')} reason={d['reason']!r}")
q = d.get("quiet") or {}
print(f"  quiet: sent={q.get('calls_sent')} skipped={q.get('calls_skipped')} rows={q.get('records_stored')} distinct={q.get('records_distinct')} missing={q.get('missing_records')} duplicate={q.get('duplicate_records')} confirmed={q.get('count_confirmed')}")
for s in d.get("stops", []):
    print(f"  {s['id']}: planned={s.get('planned')} sent={s['calls_sent']} skipped={s['calls_skipped']} rows={s['records_stored']} distinct={s['records_distinct']} missing={s['missing_records']} lost={s['lost_records']} not_connected={s.get('not_connected_requests')} duplicate={s['duplicate_records']} statuses={s['statuses']} ready={s['ready_after_seconds']}s confirmed={s['count_confirmed']} gap_ok={s.get('gap_ok')} console_lost={s.get('console_records_lost')} error={s.get('error')}")
PY
# shellcheck disable=SC2034
FINISHED=1
exit 0
