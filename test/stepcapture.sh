#!/usr/bin/env bash
# Content capture end to end (0.8.0, 5d), on the real P6 start route, the real gateway, the receiver and ClickHouse. Mock models and
# fake data only. Each section is one check group; CAPTURE_ONLY="1 3" runs only those (for a local cluster of your own).
#   1 the first window on a fresh cluster stores content (the TLS policy of the receiver is attached by the filter itself); the
#     policy ambit-capture-tls is Accepted; the window page says "capturing"
#   2 a model call of the person is stored masked and sealed (no plain text in the rows; the email is a mark when the admin reads it);
#     a call of another person is not stored and not marked; the view is recorded in the capture audit table
#   3 an MCP call (a server scope) is stored with its arguments and its result, masked: a credentials file and an .env file arrive
#     as marks (the regression of the masking of tool results)
#   4 window boundaries [start, end): a call before the start and one after the end are not stored, one inside is
#   5 a person who is erased: later calls are not stored (an erasure is for good: run this section once on a cluster; a second run on
#     the same cluster is refused at the start of the window, because the person cannot be put in a scope again)
#   6 the network and the rights: a pod that is not the gateway cannot reach the receiver, and a pod with the gateway's label but no client certificate is refused; the receiver's ClickHouse user can only
#     insert; its account cannot read Secrets
#   7 expiry (the window's times are moved into the past, the only way to reach the expiry in a test): the key Secret is gone,
#     the rows are gone, rows-deleted is recorded once with 0 rows after, the window is Deleted, a second pass changes nothing
#   8 capture turned off: the windows stop, the tracing block is gone, the receiver is gone
#   9 traceparent and sampling: the gateway sends its own sampled traceparent upstream for every caller
#  10 a field is cut at 256 KB: a 10 MB prompt is stored cut, and the calls sent with it are stored
#  11 the kinds of scope (person, group, agent, server, model), with the same six calls
#  12 a call that starts before the end of the window and ends after it is stored
#  13 a prompt of 150,000 Chinese and Japanese characters is answered, and stored cut at a character boundary and marked as cut; an email in it is masked
#  14 failures: a receiver that is down loses calls and the loss is counted; ClickHouse down; the receiver with no writable disk
#  15 the status and the spec of a window can be written by the console only; a scope too long for the gateway's filter is refused
#  16 the admin who started a window is offboarded: the window stops by itself
#  17 the TLS policy of the receiver without its name (sni): the window says "not capturing" and no tracing block exists
#  18 the front door is on (#889): the TLS policy of the receiver is attached to both Gateways (ambit, ambit-public), and a window captures
#     one call through each Gateway; the access-log record of each says which Gateway it came through
# The script sets console.url and gateway.port to the port of its own cluster (test/lib.sh) and refuses 8080 and 8443 outside CI.
# Run as one locked unit (CLAUDE.md), on a cluster of your own (BASE=http://console.localtest.me:<its port>):
#   lockf -k /tmp/ambit-kind.lock sh -c 'make image install && test/stepcapture.sh'
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
CH_POD=ambit-clickhouse-0
G=ambitproject.dev
ONLY=${CAPTURE_ONLY:-}
VALUES=(-f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml)
WINS=()   # every window this run made
want() { [[ -z "$ONLY" || " $ONLY " == *" $1 "* ]]; }
ch() { kubectl -n "$NS" exec "$CH_POD" -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
jqf() { jq -r "$1" "$W/api"; }
t_in() { # t_in SECONDS: the UTC time that far from now, negative for the past (GNU date, or BSD date on a laptop)
  local n=$1; [[ "$n" == -* ]] || n="+$n"
  if date -u -d '+0 seconds' >/dev/null 2>&1; then date -u -d "$n seconds" +%Y-%m-%dT%H:%M:%SZ; else date -u -v"${n}"S +%Y-%m-%dT%H:%M:%SZ; fi
}
# restore_fence: puts the admission binding of the capture windows back (section 7 takes it away for a moment)
# It writes as the field manager "helm", so that a later helm upgrade owns the binding again (no conflict).
restore_fence() { [[ -s "$W/binding.json" ]] && kubectl apply --server-side --force-conflicts --field-manager=helm -f "$W/binding.json" >/dev/null 2>&1 && rm -f "$W/binding.json" || true; }
# fd_off: section 18 turned the front door on; this puts the cluster back (the server time and its rule go, the helm release has no front door)
fd_off() {
  declare -F stop_forwards >/dev/null && stop_forwards
  kubectl -n "$NS" patch "servers.$G" time --type json -p '[{"op":"remove","path":"/spec/frontDoor"}]' >/dev/null 2>&1 || true
  helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" --set capture.enabled=true --wait --timeout 8m >/dev/null 2>&1 || return 1
  kubectl -n "$NS" delete "servers.$G" time "accessrules.$G" capture-fd-time --ignore-not-found >/dev/null 2>&1 || true
  FD_ON=   # only when the helm upgrade worked: the cleanup tries again otherwise
}
cleanup() {
  restore_fence
  [[ -n "${FD_ON:-}" ]] && { fd_off || true; }
  [[ -n "${SNI_FIX:-}" ]] && kubectl -n "$NS" patch agentgatewaypolicy ambit-capture-tls --type=merge -p "{\"spec\":{\"backend\":{\"tls\":{\"sni\":\"$SNI_FIX\"}}}}" >/dev/null 2>&1 || true
  [[ -n "${REPL:-}" ]] && kubectl -n "$NS" scale deploy/ambit-capture --replicas="$REPL" >/dev/null 2>&1 || true
  [[ -n "${CHREPL:-}" ]] && kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas="$CHREPL" >/dev/null 2>&1 || true
  kubectl -n "$NS" delete configmap ambit-offboarded --ignore-not-found >/dev/null 2>&1 || true
  [[ -n "${WINS[*]:-}" ]] && { admin >/dev/null 2>&1 && for w in "${WINS[@]}"; do api POST "/api/capture/windows/$w/stop" '{"reason":"e2e cleanup"}' >/dev/null 2>&1 || true; done; } || true
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

admin() { sign_in keycloak user10 user10-test-pass; }   # a sign-in just now: the fresh sign-in of the last 5 minutes
# start_window SCOPE_JSON END_SECONDS [START_SECONDS]: starts a window as an admin; sets WIN.
start_window() {
  admin || fail "$SECTION admin sign-in"
  local body code
  body=$(jq -nc --argjson s "$1" --arg e "$(t_in "$2")" --arg st "${3:+$(t_in "$3")}" --arg r "e2e capture $SECTION" \
    '{scope:$s,end:$e,reason:$r} + (if $st == "" then {} else {start:$st} end)')
  code=$(api POST /api/capture/windows "$body")
  [[ "$code" == 201 ]] || fail "$SECTION start window ${1:0:120}: HTTP $code $(head -c 600 "$W/api")"
  WIN=$(jqf .name); WINS+=("$WIN")
}
window_field() { api GET "/api/capture/windows/$1" >/dev/null; jqf "$2"; }
wait_capturing() { # wait_capturing WINDOW SECONDS: the console says the gateway runs the window's filter
  CW=$1; wait_for "$2" '[[ "$(window_field "$CW" .capturing)" == true ]]'
}
llm() { # llm USER MODEL TEXT: the HTTP status; the answer is in $W/llm
  local body; body=$(jq -nc --arg m "$2" --arg t "$3" '{model:$m,messages:[{role:"user",content:$t}]}')
  command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $(token "$1")" -H 'Content-Type: application/json' -d "$body" "$LLM"
}
rows() { ch "SELECT count() FROM otel.ambit_capture_v1 WHERE window = '$1'${2:+ AND $2}"; }
steps_of() { ch "SELECT count(DISTINCT step_id) FROM otel.ambit_capture_v1 WHERE window = '$1'"; }
# the access-log records of calls of one person for one model since a time (the gateway's records have jwt.email), oldest first: the mark of each
marks() { ch "SELECT LogAttributes['ambit.capture'] FROM otel.otel_logs WHERE LogAttributes['jwt.email'] = '$1' AND LogAttributes['gen_ai.request.model'] = '$2' AND Timestamp >= parseDateTime64BestEffort('$3') ORDER BY Timestamp FORMAT TSV"; }
spans_of() { ch "SELECT SpanId FROM otel.otel_logs WHERE LogAttributes['ambit.capture'] = '$1' AND SpanId != '' ORDER BY Timestamp FORMAT TSV"; }
read_step() { # read_step WINDOW STEP: the text of one step as the admin reads it (body in $W/api)
  admin || fail "$SECTION admin sign-in"
  api POST "/api/capture/windows/$1/steps/$2/content" '{"case":"e2e case reference"}'
}
part_text() { jq -r --arg p "$1" '[.step.parts[] | select(.part == $p) | .text] | join("\n")' "$W/api"; }
now_ts() { date -u +%Y-%m-%dT%H:%M:%SZ; }
rows_ge() { [[ "$(rows "$1" "${3:-}")" -ge "$2" ]]; }                        # rows_ge WINDOW N [CONDITION]
marks_are() { [[ "$(marks "$1" "$2" "$3" | tr -d '\n')" == "$4" ]]; }         # marks_are EMAIL MODEL SINCE EXPECTED
records_ge() { [[ "$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['jwt.email'] = '$1' AND Timestamp >= parseDateTime64BestEffort('$2')")" -ge "$3" ]]; }
have_spans() { [[ -n "$(spans_of "$1")" ]]; }
SECTION=0

# 0 · setup: capture on (the policy of the receiver is made new, so that the first window starts from the state of a fresh install)
ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
if kubectl -n "$NS" get agentgatewaypolicy ambit-capture-tls >/dev/null 2>&1; then
  helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" --set capture.enabled=false --wait --timeout 8m >/dev/null || fail "0 helm upgrade with capture off"
  kubectl -n "$NS" delete capturewindows --all --ignore-not-found >/dev/null
fi
helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" --set capture.enabled=true --wait --timeout 8m >/dev/null || fail "0 helm upgrade with capture.enabled"
for d in ambit-capture ambit-console ambit-controller; do kubectl -n "$NS" rollout status "deploy/$d" --timeout=300s >/dev/null || fail "0 $d is not ready"; done
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
kubectl -n "$NS" wait "servers.$G" --all --for=condition=Ready --timeout=300s >/dev/null || fail "0 MCP servers not Ready"
for _ in $(seq 1 30); do admin && api GET /api/capture >/dev/null && [[ "$(jqf .enabled)" == true ]] && break; sleep 3; done
[[ "$(jqf .enabled)" == true ]] || fail "0 the console says capture is off"
[[ -z "$(kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o jsonpath='{.spec.frontend.tracing}')" ]] || fail "0 a tracing block exists with no window"
[[ "$(llm user01 mock/unpriced 'ECHO no window')" == 200 && -z "$(jq -r .x_seen.traceparent "$W/llm")" ]] || fail "0 with no window the model received a traceparent: $(jq -c .x_seen "$W/llm")"
# The console makes the two capture tables in the background (RunCapture retries until ClickHouse answers; the ALTER that adds `detail`
# comes last, then erase_id). A window started before that is answered 503 capture-starting (it was a 500 "Table otel.ambit_capture_audit_v1 does not
# exist": CI runs 49330410214, 49426652101); the script waits for both columns first, so that no section meets the 503.
wait_for 180 '[[ "$(ch "SELECT count() FROM system.columns WHERE database = '"'"'otel'"'"' AND table = '"'"'ambit_capture_audit_v1'"'"' AND name IN ('"'"'detail'"'"', '"'"'erase_id'"'"')")" == 2 ]]' || fail "0 the console did not make the capture tables (otel.ambit_capture_audit_v1 with its detail and erase_id columns) in 180 s"
pass "0 capture on (chart capture.enabled, evidence on), no window, no tracing block, and the model gets no traceparent from the gateway"

# 1 · the first window on a fresh cluster
if want 1; then SECTION=1
  start_window '{"people":["user09@example.com"]}' 3600
  WA=$WIN; T0=$SECONDS
  wait_capturing "$WA" 90 || fail "1 the first window never started capturing ($(window_field "$WA" .stateWhy)); controller: $(kubectl -n "$NS" logs deploy/ambit-controller --since=3m | grep 'no tracing block' | tail -1 | cut -c1-300)"
  [[ -n "$(kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o jsonpath='{.spec.frontend.tracing.backendRef.name}')" ]] || fail "1 the window captures but the tracing block is missing"
  acc=$(kubectl -n "$NS" get agentgatewaypolicy ambit-capture-tls -o jsonpath='{.status.ancestors[?(@.controllerName=="agentgateway.dev/agentgateway")].conditions[?(@.type=="Accepted")].status}')
  att=$(kubectl -n "$NS" get agentgatewaypolicy ambit-capture-tls -o jsonpath='{.status.ancestors[?(@.controllerName=="agentgateway.dev/agentgateway")].conditions[?(@.type=="Attached")].status}')
  [[ "$acc" == True && "$att" == True ]] || fail "1 ambit-capture-tls is Accepted=[$acc] Attached=[$att]"
  pass "1 the first window captures $((SECONDS - T0)) s after its start; ambit-capture-tls is Accepted and Attached by the filter itself"
fi

# 2 · a model call of the person: stored masked and sealed; another person's call is not
if want 2; then SECTION=2
  [[ -n "${WA:-}" ]] || fail "2 needs section 1 (the window of user09)"
  T=$(now_ts)
  [[ "$(llm user09 mock/echo 'ECHO please mail jo.e2e@example.com about marker-A1')" == 200 ]] || fail "2 the call of user09 failed: $(cat "$W/llm")"
  wait_for 120 'rows_ge "$WA" 2' || fail "2 no prompt and answer rows for the call of user09 (rows: $(ch "SELECT part, count() FROM otel.ambit_capture_v1 GROUP BY part FORMAT TSV" | tr '\t\n' ': '))"
  plain=$(ch "SELECT countIf(position(sealed, 'marker-A1') > 0 OR position(sealed, 'jo.e2e') > 0 OR position(sealed, 'please mail') > 0) FROM otel.ambit_capture_v1 WHERE window = '$WA'")
  [[ "$plain" == 0 ]] || fail "2 $plain rows hold plain text: the rows must be sealed"
  wait_for 90 'marks_are user09@example.com mock/echo "$T" "$WA"' || fail "2 the access-log record of the call has no mark of the window: [$(marks user09@example.com mock/echo "$T")]"
  before=$(rows "$WA")
  [[ "$(llm user01 mock/unpriced 'ECHO marker-OOS from another person')" == 200 ]] || fail "2 the call of user01 failed: $(cat "$W/llm")"
  wait_for 90 'records_ge user01@example.com "$T" 1' || fail "2 no access-log record of the call of user01"
  sleep 12   # what the receiver would have stored has been stored by now
  [[ "$(marks user01@example.com mock/unpriced "$T" | tr -d '\n')" == "" ]] || fail "2 the call of another person is marked: $(marks user01@example.com mock/unpriced "$T")"
  [[ "$(rows "$WA")" == "$before" ]] || fail "2 the call of another person added rows to the window ($before -> $(rows "$WA"))"
  step=$(spans_of "$WA" | head -1); [[ -n "$step" ]] || fail "2 no span id in the access-log record"
  [[ "$(read_step "$WA" "$step")" == 200 ]] || fail "2 reading the step: HTTP $(cat "$W/api")"
  prompt=$(part_text prompt-message); answer=$(part_text answer)
  [[ "$prompt" == *marker-A1* && "$prompt" != *jo.e2e* && "$prompt" == *EMAIL* ]] || fail "2 the stored prompt is not masked as expected: $prompt"
  [[ "$answer" == *pong* ]] || fail "2 the stored answer is wrong: $answer"
  [[ "$(ch "SELECT count() FROM otel.ambit_capture_audit_v1 WHERE action = 'view' AND window = '$WA' AND actor = 'user10@example.com'")" -ge 1 ]] || fail "2 the view is not in the capture audit table"
  pass "2 stored: prompt and answer rows, sealed, the email is a mark (EMAIL) for the admin; a call of another person is neither marked nor stored; the view is recorded"
fi

# 3 · an MCP call: arguments and result stored; a credentials file and an .env file arrive masked
if want 3; then SECTION=3
  start_window '{"servers":["crm"]}' 1200; WB=$WIN
  wait_capturing "$WB" 90 || fail "3 the server window never started capturing"
  creds=$'[default]\naws_access_key_id = AKIAIOSFODNN7EXAMPLE\naws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\n'
  envf=$'DATABASE_URL=postgres://app:s3cretPassw0rd@db.internal:5432/app\nAPI_TOKEN=ghp_0123456789abcdefghijklmnopqrstuvwxyz\n'
  mcp_open "$(token user01)"
  out=$(call crm_say "$(jq -nc --arg t "tool-marker-B1 $creds $envf" '{text:$t}')")
  [[ "$out" == ok* ]] || fail "3 the tool call failed: $out"
  wait_for 120 'rows_ge "$WB" 2' || fail "3 no rows for the tool call (rows: $(rows "$WB"))"
  wait_for 90 'have_spans "$WB"' || fail "3 no access-log record with the mark of the server window"
  step=$(spans_of "$WB" | head -1)
  [[ "$(read_step "$WB" "$step")" == 200 ]] || fail "3 reading the step: $(cat "$W/api")"
  args=$(part_text arguments); res=$(part_text result)
  [[ "$args" == *tool-marker-B1* ]] || fail "3 the stored arguments are wrong: $args"
  for secret in AKIAIOSFODNN7EXAMPLE wJalrXUtnFEMI s3cretPassw0rd ghp_0123456789abcdefghijklmnopqrstuvwxyz; do
    [[ "$args" != *"$secret"* && "$res" != *"$secret"* ]] || fail "3 a secret ($secret) was stored in plain text in the arguments or the result"
  done
  [[ "$(ch "SELECT sum(masked_places) FROM otel.ambit_capture_v1 WHERE window = '$WB'")" -ge 2 ]] || fail "3 the rows say nothing was masked"
  pass "3 an MCP call: arguments and result stored; the keys of a credentials file and the password and token of an .env file are masked in both"
fi

# 4 · the boundaries [start, end): the window starts 15 s and ends 40 s after the request
if want 4; then SECTION=4
  start_window '{"people":["user01@example.com"]}' 40 15; WC=$WIN; S0=$SECONDS
  T=$(now_ts)
  [[ "$(llm user01 mock/unpriced 'ECHO before the start')" == 200 ]] || fail "4 call before the start failed"
  until (( SECONDS - S0 >= 17 )); do sleep 1; done
  wait_capturing "$WC" 60 || fail "4 the window did not capture after its start"
  [[ "$(llm user01 mock/unpriced 'ECHO inside the window')" == 200 ]] || fail "4 call inside failed"
  until (( SECONDS - S0 >= 43 )); do sleep 1; done
  [[ "$(llm user01 mock/unpriced 'ECHO after the end')" == 200 ]] || fail "4 call after the end failed"
  wait_for 90 '[[ "$(marks user01@example.com mock/unpriced "$T" | wc -l | tr -d " ")" -ge 3 ]]' || fail "4 fewer than 3 access-log records"
  got=$(marks user01@example.com mock/unpriced "$T" | tr '\n' ',')
  [[ "$got" == ",$WC,," ]] || fail "4 the marks of the three calls (before, inside, after) are [$got], want [,$WC,,]"
  wait_for 60 '[[ "$(steps_of "$WC")" == 1 ]]' || fail "4 the window stored $(steps_of "$WC") calls, want 1"
  pass "4 [start, end): the call before the start and the call after the end are not stored; the call inside is"
fi

# 9 · traceparent and sampling: with a window in force the gateway sends its own traceparent upstream (sampled, -01) for every caller, and every
# call of the window is exported whatever the caller's traceparent says
if want 9; then SECTION=9
  [[ -n "${WA:-}" ]] || fail "9 needs section 1 (the window of user09)"
  T=$(now_ts)
  for flag in 00 01; do
    tp="00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-$flag"
    body=$(jq -nc '{model:"mock/echo",messages:[{role:"user",content:"ECHO traceparent flag '"$flag"'"}]}')
    [[ "$(command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $(token user09)" -H "traceparent: $tp" -H 'Content-Type: application/json' -d "$body" "$LLM")" == 200 ]] || fail "9 call with traceparent -$flag failed"
    up=$(jq -r .x_seen.traceparent "$W/llm")
    [[ "$up" == 00-*-01 ]] || fail "9 the caller sent -$flag and the model received [$up], want a traceparent ending -01"
  done
  wait_for 120 '[[ "$(ch "SELECT count(DISTINCT step_id) FROM otel.ambit_capture_v1 WHERE window = '"'$WA'"' AND ts >= parseDateTime64BestEffort('"'$T'"')")" == 2 ]]' || fail "9 the two calls (traceparent -00 and -01) are not both stored"
  wait_for 90 '[[ "$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['"'"'ambit.capture'"'"'] = '"'$WA'"' AND SpanId != '"''"' AND Timestamp >= parseDateTime64BestEffort('"'$T'"')")" == 2 ]]' || fail "9 the audit records of the two calls do not both have a span id"
  # another person's call, not in scope: the model still receives the gateway's traceparent
  [[ "$(llm user01 mock/unpriced 'ECHO out of scope')" == 200 && "$(jq -r .x_seen.traceparent "$W/llm")" == 00-*-01 ]] || fail "9 a caller out of scope: the model received [$(jq -r .x_seen.traceparent "$W/llm")]"
  render=$(kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o jsonpath='{.spec.frontend.tracing.randomSampling}/{.spec.frontend.tracing.parentNotSampled}/{.spec.frontend.tracing.clientSampling}')
  [[ "$render" == true/true/true ]] || fail "9 the rendered sampling is [$render], want true/true/true"
  pass "9 a caller's traceparent -00 and -01 and none: every call of the window is stored; the model receives a gateway traceparent ending -01, for the caller out of scope too; the audit record has the span id"
fi

# 10 · a field is cut at 256 KB: a 10 MB prompt is stored cut, and the 9 other calls sent with it are stored
if want 10; then SECTION=10
  [[ -n "${WA:-}" ]] || fail "10 needs section 1 (the window of user09)"
  T=$(now_ts)
  head -c 10000000 /dev/zero | tr '\0' 'a' > "$W/big.txt"
  jq -nc --rawfile t "$W/big.txt" '{model:"mock/unpriced",messages:[{role:"user",content:$t}]}' > "$W/big.json"
  tk=$(token user09)
  for i in $(seq 1 9); do
    ( command curl -s -o "$W/small$i" -H "Authorization: Bearer $tk" -H 'Content-Type: application/json' -d "{\"model\":\"mock/unpriced\",\"messages\":[{\"role\":\"user\",\"content\":\"small call $i\"}]}" "$LLM" ) &
  done
  code=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 120 -H "Authorization: Bearer $tk" -H 'Content-Type: application/json' --data-binary @"$W/big.json" "$LLM"); wait
  [[ "$code" == 200 ]] || fail "10 the 10 MB call failed: HTTP $code $(head -c 200 "$W/llm")"
  wait_for 180 '[[ "$(ch "SELECT count(DISTINCT step_id) FROM otel.ambit_capture_v1 WHERE window = '"'$WA'"' AND ts >= parseDateTime64BestEffort('"'$T'"')")" == 10 ]]' || fail "10 $(ch "SELECT count(DISTINCT step_id) FROM otel.ambit_capture_v1 WHERE window = '$WA' AND ts >= parseDateTime64BestEffort('$T')") of the 10 calls are stored"
  cutrow=$(ch "SELECT step_id, plain_bytes, cut FROM otel.ambit_capture_v1 WHERE window = '$WA' AND ts >= parseDateTime64BestEffort('$T') AND cut = 1 AND part = 'prompt-message' LIMIT 1 FORMAT TSV")
  [[ -n "$cutrow" ]] || fail "10 no row is marked cut"
  step=${cutrow%%$'\t'*}; size=$(cut -f2 <<<"$cutrow")
  (( size <= 262144 && size > 200000 )) || fail "10 the cut text has $size bytes, want about 256 KB"
  [[ "$(read_step "$WA" "$step")" == 200 ]] || fail "10 reading the cut step: $(cat "$W/api" | head -c 300)"
  [[ "$(jq -r '[.step.parts[] | select(.part == "prompt-message")] | map(.cut) | any' "$W/api")" == true ]] || fail "10 the step is not marked cut for the admin"
  pass "10 a 10 MB prompt is stored cut at $size bytes (marked cut), and the 9 other calls sent with it are stored: 10 steps"
fi

# 11 · the kinds of scope, with the same six calls: a person (and the agents of the person), a group, an agent, a server, a model that
# answers directly, and a model that answers after a fallback. Each window stores the calls that fit it and no other.
if want 11; then SECTION=11
  [[ -n "${WA:-}" ]] || fail "11 needs section 1 (the window of user09, a person scope)"
  kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null && mcp_ready "$NS"  # the servers time and everything (ml-research and eng may use time)
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Model
metadata: { name: cap-backup }
spec: { provider: OpenAI, model: mock/backup, baseURL: http://mock-llm.$NS.svc.cluster.local:8080/v1, credentialsRef: { name: ambit-llm-mock } }
---
apiVersion: $G/v1alpha1
kind: Model
metadata: { name: cap-primary }
spec: { provider: OpenAI, model: mock/fail500, baseURL: http://mock-llm.$NS.svc.cluster.local:8080/v1, credentialsRef: { name: ambit-llm-mock }, fallback: [cap-backup] }
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: cap-ml }
spec: { groups: [ml-research], models: [cap-backup, cap-primary] }
YAML
  kubectl -n "$NS" wait "models.$G/cap-backup" "models.$G/cap-primary" --for=condition=Ready --timeout=120s >/dev/null || fail "11 the fallback Models are not Ready"
  # an agent of user09 (acts for the person) with a key
  sign_in keycloak user09 user09-test-pass || fail "11 user09 sign-in"
  c=$(api POST /api/agents '{"displayName":"Capture agent","platform":"grok","scope":["time/get_current_time"]}'); [[ "$c" == 201 ]] || fail "11 create agent: HTTP $c $(cat "$W/api")"
  AGENT=$(jqf .name); c=$(api POST "/api/agents/$AGENT/keys" '{"name":"capture","days":30,"sourceRanges":[]}'); [[ "$c" == 201 ]] || fail "11 agent key: HTTP $c $(cat "$W/api")"
  AKEY=$(jqf .key)
  start_window '{"groups":["ml-research"]}' 1200; WG=$WIN
  start_window "{\"agents\":[\"$AGENT\"]}" 1200; WAG=$WIN
  start_window '{"servers":["time"]}' 1200; WS=$WIN
  start_window '{"models":["mock-echo"]}' 1200; WM=$WIN
  start_window '{"models":["cap-backup"]}' 1200; WF=$WIN
  for w in $WG $WAG $WS $WM $WF; do wait_capturing "$w" 90 || fail "11 window $w never started capturing"; done
  T=$(now_ts)
  [[ "$(llm user09 mock/echo 'ECHO scope call 1')" == 200 ]] || fail "11 call 1 (user09, model mock/echo)"
  [[ "$(llm user01 mock/unpriced 'ECHO scope call 2')" == 200 ]] || fail "11 call 2 (user01)"
  mcp_open "$AKEY"; [[ "$(call time_get_current_time '{"timezone":"UTC"}')" == ok* ]] || fail "11 call 3 (the agent, time)"
  mcp_open "$(token user09)"; [[ "$(call time_get_current_time '{"timezone":"UTC"}')" == ok* ]] || fail "11 call 4 (user09, time)"
  mcp_open "$(token user01)"; [[ "$(call crm_say '{"text":"scope call 5"}')" == ok* ]] || fail "11 call 5 (user01, crm)"
  [[ "$(llm user09 mock/fail500 'ECHO scope call 6')" == 200 ]] || fail "11 call 6 (user09, fallback): $(head -c 200 "$W/llm")"
  steps_since() { ch "SELECT count(DISTINCT step_id) FROM otel.ambit_capture_v1 WHERE window = '$1' AND ts >= parseDateTime64BestEffort('$T')"; }
  want_steps() { [[ "$(steps_since "$1")" == "$2" ]]; }
  # person user09: calls 1, 3 (the agent acts for the person), 4, 6; group ml-research: the same; agent: 3; server time: 3 and 4; model mock-echo: 1; fallback model: 6
  wait_for 150 'want_steps "$WA" 4 && want_steps "$WG" 4 && want_steps "$WAG" 1 && want_steps "$WS" 2 && want_steps "$WM" 1 && want_steps "$WF" 1' \
    || fail "11 steps stored since the six calls: person $(steps_since "$WA") (want 4), group $(steps_since "$WG") (4), agent $(steps_since "$WAG") (1), server $(steps_since "$WS") (2), model $(steps_since "$WM") (1), fallback model $(steps_since "$WF") (1)"
  sleep 10
  wait_for 5 'want_steps "$WA" 4 && want_steps "$WG" 4 && want_steps "$WAG" 1 && want_steps "$WS" 2 && want_steps "$WM" 1 && want_steps "$WF" 1' || fail "11 a window stored a call that does not fit it"
  kubectl -n "$NS" delete "models.$G/cap-primary" "models.$G/cap-backup" "accessrules.$G/cap-ml" --ignore-not-found >/dev/null
  pass "11 six calls, six windows: person 4 (its agent's call included), group 4, agent 1, server 2, model 1, model after a fallback 1; user01's calls are in none"
fi

# 5 · a person erased from capture: their rows are gone, later calls are not stored, they cannot be put in a scope again
if want 5; then SECTION=5
  start_window '{"people":["keytest@example.com"]}' 1200; WE=$WIN
  wait_capturing "$WE" 90 || fail "5 the window never started capturing"
  # The console says "capturing" when the controller has written the filter; the gateway takes it a moment later, and a call in
  # between has no mark and is never stored. So the call is sent again until a row is stored (a CI run lost the first call).
  for try in 1 2 3 4 5 6; do
    [[ "$(llm keytest mock/unpriced 'ECHO erasure marker-E1')" == 200 ]] || fail "5 the call of keytest failed: $(head -c 200 "$W/llm")"
    wait_for 20 'rows_ge "$WE" 2' && break
    (( try < 6 )) || fail "5 no rows for the call of keytest after $try calls"
  done
  admin || fail "5 admin sign-in"
  code=$(api POST /api/capture/erase '{"email":"keytest@example.com","reason":"e2e erasure"}'); [[ "$code" == 200 ]] || fail "5 erase: HTTP $code $(cat "$W/api")"
  [[ "$(rows "$WE")" == 0 ]] || fail "5 rows of the erased person are still there: $(rows "$WE")"
  [[ "$(llm keytest mock/unpriced 'ECHO erasure marker-E2')" == 200 ]] || fail "5 the call after the erasure failed"
  sleep 15
  [[ "$(rows "$WE")" == 0 ]] || fail "5 a call after the erasure was stored"
  [[ "$(ch "SELECT count() FROM otel.ambit_capture_audit_v1 WHERE action = 'erase-started'")" -ge 1 && "$(ch "SELECT count() FROM otel.ambit_capture_audit_v1 WHERE action = 'erased'")" -ge 1 ]] || fail "5 the erasure is not in the capture audit table"
  admin; code=$(api POST /api/capture/windows "$(jq -nc --arg e "$(t_in 600)" '{scope:{people:["keytest@example.com"]},end:$e,reason:"again"}')")
  [[ "$code" == 400 && "$(jqf .error)" == *erased* ]] || fail "5 a new window for the erased person: HTTP $code $(cat "$W/api")"
  pass "5 erasure: the rows of the person are gone, a later call is not stored, the erasure is in the audit table, a new window for them is refused"
fi

# 12 · M2: a call that starts 2 s before the end of the window and ends 23 s after it is stored; the window is out of the filter after its end
if want 12; then SECTION=12
  E0=$(date -u +%s)
  start_window '{"people":["user01@example.com"]}' 50; WM2=$WIN
  wait_capturing "$WM2" 40 || fail "12 the window never started capturing"
  left=$(( E0 + 48 - $(date -u +%s) )); (( left > 0 )) && sleep "$left"
  body=$(jq -nc '{model:"mock/unpriced",stream:true,messages:[{role:"user",content:"SLOW"}]}')
  command curl -s -N -o "$W/slow.out" --max-time 90 -H "Authorization: Bearer $(token user01)" -H 'Content-Type: application/json' -d "$body" "$LLM" || fail "12 the long call failed"
  [[ "$(window_field "$WM2" .state)" == Ended ]] || fail "12 the window is [$(window_field "$WM2" .state)] after the long call, want Ended"
  wait_for 120 'rows_ge "$WM2" 1' || fail "12 the call that started before the end and ended after it is not stored (rows: $(rows "$WM2"))"
  wait_for 60 '[[ "$(kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o json | grep -c "\"$WM2\"")" == 0 ]]' || fail "12 the ended window is still in the gateway's filter"
  pass "12 a call that started 2 s before the end and ended about 23 s after it is stored ($(rows "$WM2") rows); the ended window is out of the gateway's filter"
fi

# 13 · a prompt of 150,000 Chinese and Japanese characters (450 KB) is stored cut at a character boundary, and an email in it is masked
if want 13; then SECTION=13
  [[ -n "${WA:-}" ]] || fail "13 needs section 1 (the window of user09)"
  T=$(now_ts)
  python3 - "$W/cjk.txt" <<'PY'
import sys
unit = "連絡先 jo.cjk@example.com 漢字とかな交じりの長い文章です。"
head = unit + "日本語中文한국어"
t = head * (150000 // len(head) + 1)
open(sys.argv[1], "w", encoding="utf-8").write("ECHO " + t[:150000])
PY
  jq -nc --rawfile t "$W/cjk.txt" '{model:"mock/unpriced",messages:[{role:"user",content:$t}]}' > "$W/cjk.json"
  code=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 120 -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' --data-binary @"$W/cjk.json" "$LLM")
  [[ "$code" == 200 ]] || fail "13 the call failed: HTTP $code $(head -c 200 "$W/llm")"
  wait_for 120 '[[ -n "$(ch "SELECT step_id FROM otel.ambit_capture_v1 WHERE window = '"'$WA'"' AND ts >= parseDateTime64BestEffort('"'$T'"') AND part = '"'prompt-message'"' LIMIT 1")" ]]' || fail "13 the prompt is not stored"
  row=$(ch "SELECT step_id, plain_bytes, cut FROM otel.ambit_capture_v1 WHERE window = '$WA' AND ts >= parseDateTime64BestEffort('$T') AND part = 'prompt-message' LIMIT 1 FORMAT TSV")
  step=${row%%$'\t'*}; size=$(cut -f2 <<<"$row"); was_cut=$(cut -f3 <<<"$row")
  (( size <= 262144 )) || fail "13 the stored text has $size bytes, more than 256 KB"
  # The call was answered (200 above) and the text is stored, and it is cut: the gateway's cut (substring) did not fail on multibyte text, and the whole request was not refused (#785)
  [[ "$was_cut" == 1 ]] || fail "13 a 450 KB prompt is stored but not marked as cut (cut = $was_cut)"
  [[ "$(read_step "$WA" "$step")" == 200 ]] || fail "13 reading the step: $(head -c 300 "$W/api")"
  text=$(part_text prompt-message)
  printf '%s' "$text" > "$W/stored.txt"   # in a file: one argument of a command line may have 128 KB at most on Linux
  python3 - "$W/stored.txt" <<'PY' || fail "13 the stored text is not valid or has a cut character"
import sys
t = open(sys.argv[1], encoding="utf-8").read()
assert "�" not in t, "replacement character"
assert t.encode("utf-8").decode("utf-8") == t
assert "漢字とかな交じり" in t, "the text is gone"
assert "jo.cjk@example.com" not in t, "the email is not masked"
PY
  [[ "$text" == *EMAIL* ]] || fail "13 the email of the prompt is not a mark"
  pass "13 a 150,000-character prompt in Chinese and Japanese is stored as valid text of $size bytes (cut: $(jq -r '[.step.parts[] | select(.part == "prompt-message") | .cut] | any' "$W/api")), the email in it is a mark"
fi

# 14 · failures: a receiver that is down loses calls and the loss is counted (the call is not slowed, the audit record exists); ClickHouse down does not
# slow a call; a restart of the receiver keeps no text on a disk and storing goes on after it
if want 14; then SECTION=14
  REPL=$(kubectl -n "$NS" get deploy ambit-capture -o jsonpath='{.spec.replicas}'); CHREPL=$(kubectl -n "$NS" get statefulset ambit-clickhouse -o jsonpath='{.spec.replicas}')
  sel=$(kubectl -n "$NS" get deploy ambit-capture -o json | jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")')
  lost_of() { local pod; pod=$(kubectl -n "$NS" get pod -l app.kubernetes.io/name=ambit-console -o jsonpath='{.items[0].metadata.name}')
    kubectl get --raw "/api/v1/namespaces/$NS/pods/$pod:8084/proxy/metrics" | awk -v w="$1" -F' ' '$1 == "ambit_capture_lost_calls{window=\"" w "\"}" {print $2}'; }
  [[ -n "${WA:-}" ]] || fail "14 needs section 1 (the first window of user09: the gateway's mark names the oldest window that fits a call, so the loss is counted there)"
  start_window '{"people":["user09@example.com"]}' 1800; WL=$WIN
  wait_capturing "$WL" 90 || fail "14 the window never started capturing"
  LOST0=$(lost_of "$WA"); LOST0=${LOST0:-0}
  # 14a the receiver is down
  kubectl -n "$NS" scale deploy/ambit-capture --replicas=0 >/dev/null; kubectl -n "$NS" wait pod -l "$sel" --for=delete --timeout=120s >/dev/null 2>&1 || true
  body=$(jq -nc '{model:"mock/echo",messages:[{role:"user",content:"ECHO lost call marker-L1"}]}')
  out=$(command curl -s -o "$W/llm" -w '%{http_code} %{time_total}' -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' -d "$body" "$LLM")
  [[ "${out%% *}" == 200 && "$(awk -v t="${out##* }" 'BEGIN{print (t < 10)}')" == 1 ]] || fail "14 with the receiver down the call answered [$out], want 200 in under 10 s"
  [[ "$(llm user01 mock/unpriced 'ECHO out of scope while the receiver is down')" == 200 ]] || fail "14 the call of another person failed"
  sleep 10   # the gateway tries to export, and the export fails
  kubectl -n "$NS" scale deploy/ambit-capture --replicas="$REPL" >/dev/null; kubectl -n "$NS" rollout status deploy/ambit-capture --timeout=180s >/dev/null || fail "14 the receiver does not come back"
  # the mark of the audit record names the oldest window that fits the call (WA), so the loss is counted for it
  wait_for 240 '[[ "$(lost_of "$WA")" == "$((LOST0 + 1))" ]]' || fail "14 ambit_capture_lost_calls for $WA is [$(lost_of "$WA")], want $((LOST0 + 1)) (the call of user09 only, not the call out of scope)"
  [[ "$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.capture'] = '$WA' AND LogAttributes['jwt.email'] = 'user09@example.com' AND LogAttributes['span.id'] != '' AND Timestamp > now() - INTERVAL 15 MINUTE")" -ge 1 ]] || fail "14 the audit record of the lost call is missing"
  [[ "$(rows "$WL")" == 0 ]] || fail "14 rows exist for a call made while the receiver was down"
  # 14b ClickHouse is down
  AUD=$(ch "SELECT count() FROM otel.ambit_capture_audit_v1")
  kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=0 >/dev/null; kubectl -n "$NS" wait pod/"$CH_POD" --for=delete --timeout=180s >/dev/null 2>&1 || true
  out=$(command curl -s -o "$W/llm" -w '%{http_code} %{time_total}' -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' -d "$(jq -nc '{model:"mock/echo",messages:[{role:"user",content:"ECHO clickhouse down marker-L2"}]}')" "$LLM")
  [[ "${out%% *}" == 200 && "$(awk -v t="${out##* }" 'BEGIN{print (t < 10)}')" == 1 ]] || fail "14 with ClickHouse down the call answered [$out], want 200 in under 10 s"
  kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas="$CHREPL" >/dev/null; kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null || fail "14 ClickHouse does not come back"
  wait_for 120 '[[ -n "$(ch "SELECT 1" 2>/dev/null)" ]]' || fail "14 ClickHouse does not answer"
  [[ "$(ch "SELECT count() FROM otel.ambit_capture_audit_v1")" == "$AUD" ]] || fail "14 the capture audit table changed while ClickHouse was down"
  # 14c the receiver restarts: nothing on a disk, and it stores again
  vols=$(kubectl -n "$NS" get deploy ambit-capture -o json | jq '[.spec.template.spec.volumes[]? | select(.emptyDir or .hostPath or .persistentVolumeClaim)] | length')
  ro=$(kubectl -n "$NS" get deploy ambit-capture -o jsonpath='{.spec.template.spec.containers[0].securityContext.readOnlyRootFilesystem}')
  [[ "$vols" == 0 && "$ro" == true ]] || fail "14 the receiver can write to a disk (writable volumes: $vols, readOnlyRootFilesystem: $ro)"
  kubectl -n "$NS" delete pod -l "$sel" --wait=false >/dev/null; sleep 2; kubectl -n "$NS" rollout status deploy/ambit-capture --timeout=180s >/dev/null || fail "14 the receiver does not come back after its pod was deleted"
  wait_for 60 '[[ "$(window_field "$WL" .capturing)" == true ]]' || fail "14 the window does not capture after the restart"
  T=$(now_ts)
  wait_for 90 '[[ "$(llm user09 mock/echo "ECHO after restart marker-L3 jo.after@example.com")" == 200 ]] && rows_ge "$WL" 2'
  [[ "$(rows "$WL")" -ge 2 ]] || fail "14 nothing is stored after the restart of the receiver"
  [[ "$(ch "SELECT countIf(position(sealed, 'marker-L3') > 0 OR position(sealed, 'jo.after') > 0) FROM otel.ambit_capture_v1 WHERE window = '$WL'")" == 0 ]] || fail "14 plain text in the rows"
  pass "14 receiver down: the call answered in time, its audit record exists, ambit_capture_lost_calls counts it (1; the call out of scope is not); ClickHouse down: the call answered in time and the capture audit table did not change; the receiver has no writable disk, restarts, and stores again, masked"
fi

# 15 · the status and the spec of a window can be written by the console only; a scope too long for the gateway's filter says so
if want 15; then SECTION=15
  [[ -n "${WA:-}" ]] || fail "15 needs section 1 (a window)"
  out=$(kubectl -n "$NS" patch "capturewindows.$G/$WA" --subresource=status --type=merge -p '{"status":{"state":"Ended"}}' 2>&1) && fail "15 a cluster admin could write the status of a window" || true
  [[ "$out" == *denied* || "$out" == *forbidden* || "$out" == *Forbidden* ]] || fail "15 the status write was refused with an unexpected answer: $out"
  out=$(kubectl -n "$NS" patch "capturewindows.$G/$WA" --type=merge -p '{"spec":{"reason":"changed"}}' 2>&1) && fail "15 the spec of a window could be changed" || true
  [[ "$(window_field "$WA" .state)" == Active ]] || fail "15 the window is no longer Active"
  # Each person takes up to 200 characters in the gateway's filter and a window up to 20 people, so a few windows do not fit in 16384
  # characters. The console refuses a start that does not fit (400, with the reason), and nothing is made. The other windows are stopped
  # first, so that the limit of active windows (capture.maxActiveWindows) is not what refuses.
  admin; for w in ${WINS[@]+"${WINS[@]}"}; do [[ "$w" == "$WA" ]] || api POST "/api/capture/windows/$w/stop" '{"reason":"e2e"}' >/dev/null 2>&1 || true; done
  long=$(python3 -c "print('x' * 170)"); refused=0; LONGS_MADE=""
  for k in 1 2 3 4 5 6 7 8; do
    list=$(python3 - "$long" "$k" <<'PY'
import json, sys
k = int(sys.argv[2])
print(json.dumps([f"{sys.argv[1]}{k:02d}{i:02d}@example.com" for i in range(20)]))
PY
)
    admin || fail "15 admin sign-in"
    body=$(jq -nc --argjson p "$list" --arg e "$(t_in 600)" '{scope:{people:$p},end:$e,reason:"e2e capture 15"}')
    code=$(api POST /api/capture/windows "$body")
    if [[ "$code" == 201 ]]; then WIN=$(jqf .name); WINS+=("$WIN"); LONGS_MADE="$LONGS_MADE $WIN"; continue; fi
    [[ "$code" == 400 && "$(jqf .error)" == *"longer than 16384"* ]] || fail "15 window $k: HTTP $code $(head -c 400 "$W/api")"
    refused=$k; break
  done
  (( refused >= 2 )) || fail "15 no window was refused for the length of the filter (refused at: $refused)"
  [[ "$(window_field "$WA" .capturing)" == true ]] || fail "15 an older window lost its place in the filter"
  admin; for w in $LONGS_MADE; do api POST "/api/capture/windows/$w/stop" '{"reason":"e2e"}' >/dev/null; done
  why="the console refused window $refused: the filter would be longer than 16384 characters"
  pass "15 the status and the spec of a window are refused to a cluster admin; a window that does not fit the gateway filter is refused with the reason ($why), nothing is made, and the older window keeps capturing"
fi

# 16 · the admin who started a window is offboarded: the window stops by itself
if want 16; then SECTION=16
  start_window '{"people":["user09@example.com"]}' 900; WO=$WIN
  wait_capturing "$WO" 90 || fail "16 the window never started capturing"
  kubectl -n "$NS" create configmap ambit-offboarded --from-literal=emails='["user10@example.com"]' >/dev/null 2>&1 || kubectl -n "$NS" patch configmap ambit-offboarded --type=merge -p '{"data":{"emails":"[\"user10@example.com\"]"}}' >/dev/null || fail "16 cannot write ambit-offboarded"
  wait_for 120 '[[ "$(kubectl -n "$NS" get "capturewindows.$G/$WO" -o jsonpath="{.status.state}")" == Stopped ]]'
  state=$(kubectl -n "$NS" get "capturewindows.$G/$WO" -o jsonpath='{.status.state} {.status.stopped.why}')
  kubectl -n "$NS" delete configmap ambit-offboarded --ignore-not-found >/dev/null
  [[ "$state" == "Stopped the admin who started the window was offboarded or is held" ]] || fail "16 the window is [$state]"
  pass "16 the admin who started the window was offboarded (or is held): the window is Stopped with that reason"
fi

# 17 · TLS: the receiver takes TLS only and the gateway checks its name. With the TLS name (sni) of the policy removed, no block is written and the
# window says so; with it back, capture goes on
if want 17; then SECTION=17
  # a window of its own: the first one may have ended by now (a whole run takes longer than a window of 20 minutes)
  start_window '{"people":["user09@example.com"]}' 900; W17=$WIN
  wait_capturing "$W17" 90 || fail "17 the window never started capturing"
  SNI=$(kubectl -n "$NS" get agentgatewaypolicy ambit-capture-tls -o jsonpath='{.spec.backend.tls.sni}'); [[ -n "$SNI" ]] || fail "17 the policy has no sni"
  SNI_FIX=$SNI
  kubectl -n "$NS" patch agentgatewaypolicy ambit-capture-tls --type=json -p '[{"op":"remove","path":"/spec/backend/tls/sni"}]' >/dev/null || fail "17 cannot remove the sni"
  wait_for 120 '[[ "$(window_field "$W17" .capturing)" == false ]]' || fail "17 the window still says it captures without the sni"
  why=$(window_field "$W17" .stateWhy); [[ "$why" == *sni* ]] || fail "17 the reason does not name the sni: $why"
  [[ -z "$(kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o jsonpath='{.spec.frontend.tracing}')" ]] || fail "17 a tracing block exists without the sni"
  kubectl -n "$NS" patch agentgatewaypolicy ambit-capture-tls --type=merge -p "{\"spec\":{\"backend\":{\"tls\":{\"sni\":\"$SNI\"}}}}" >/dev/null || fail "17 cannot put the sni back"
  SNI_FIX=
  wait_capturing "$W17" 240 || fail "17 the window does not capture after the sni is back: $(window_field "$W17" .stateWhy)"
  T=$(now_ts); [[ "$(llm user09 mock/echo 'ECHO after sni marker-S1')" == 200 ]] || fail "17 the call failed"
  wait_for 180 '[[ "$(ch "SELECT count() FROM otel.ambit_capture_v1 WHERE window = '"'$W17'"' AND ts >= parseDateTime64BestEffort('"'$T'"')")" -ge 2 ]]' || fail "17 nothing is stored after the sni is back"
  pass "17 without the sni of the TLS policy the window says \"not capturing\" and no tracing block exists; with it back, capture goes on and the call is stored"
fi

# 18 · the front door is on (#889): the second Gateway, ambit-public, gets the same tracing block, and the TLS policy of the receiver is attached to
# both Gateways. One window of the server `time` captures one call through each Gateway. The calls differ in their argument (a time zone), so that the
# stored text says which call it is; the access-log record says which Gateway the call came through (ambit.ingress). The front door is turned off again
# at the end of the section (and by the cleanup, when the section fails). It makes its own self-signed certificate Secret for the public host
# (as test/stepfd.sh does), reaches the public pod with a local port-forward, and needs the guard (protection.enabled).
if want 18; then SECTION=18
  source test/frontdoor/lib.sh
  PUB=mcp-public.localtest.me
  fd_values=(--set capture.enabled=true --set frontDoor.enabled=true --set frontDoor.host="$PUB" --set frontDoor.tls.certificateSecret=ambit-public-tls
    --set frontDoor.replicas=1 --set frontDoor.service.type=ClusterIP --set limits.enabled=true --set evidence.enabled=true
    --set protection.enabled=true --set protection.toolsRefresh=20s --set apiKeys.enabled=true)
  FD_ON=1
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=$PUB" -addext "subjectAltName=DNS:$PUB" -keyout "$W/tls.key" -out "$W/ca.pem" >/dev/null 2>&1
  kubectl -n "$NS" create secret tls ambit-public-tls --cert="$W/ca.pem" --key="$W/tls.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  rm -f "$W/tls.key"
  helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" "${fd_values[@]}" --wait --timeout 8m >/dev/null || fail "18 helm upgrade with the front door on"
  kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null || fail "18 the public Gateway is not running"
  for d in ambit-capture ambit-console ambit-controller ambit-guard; do kubectl -n "$NS" rollout status "deploy/$d" --timeout=300s >/dev/null || fail "18 $d is not ready"; done
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: time }
spec:
  displayName: Time
  image: ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949
  transport: stdio
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: capture-fd-time }
spec: { allSignedIn: true, servers: [{ name: time }] }
YAML
  kubectl -n "$NS" wait "servers.$G" time --for=condition=Ready --timeout=300s >/dev/null || fail "18 the server time is not Ready"
  kubectl -n "$NS" wait "servers.$G" time --for=condition=ToolsPinned --timeout=300s >/dev/null || fail "18 the tools of the server time are not pinned"
  kubectl -n "$NS" patch "servers.$G" time --type merge -p '{"spec":{"frontDoor":{"enabled":true,"acceptUnmaskedServerMessages":true}}}' >/dev/null
  wait_for 120 "kubectl -n '$NS' get agentgatewaybackend ambit-mcp-public >/dev/null 2>&1 && kubectl -n '$NS' get agentgatewaypolicy ambit-mcp-public-access >/dev/null 2>&1" || fail "18 no public backend for the front-door server"
  wait_server_settled time
  # the access-log policy of each Gateway has the tracing block, and the TLS policy of the receiver is attached to both Gateways
  admin || fail "18 admin sign-in"
  mkkey capture-fd-mcp mcp; FDK=$KEY
  start_window '{"servers":["time"]}' 1200; WF=$WIN
  wait_capturing "$WF" 240 || fail "18 the window never started capturing with the front door on: $(window_field "$WF" .stateWhy)"
  att=$(kubectl -n "$NS" get agentgatewaypolicy ambit-capture-tls -o json | jq -r '[.status.ancestors[] | select(.controllerName == "agentgateway.dev/agentgateway") | select(.conditions[] | select(.type == "Attached" and .status == "True")) | .ancestorRef.name] | unique | join(",")')
  [[ "$att" == ambit,ambit-public ]] || fail "18 ambit-capture-tls is attached to [$att], want [ambit,ambit-public]"
  tracing=$(kubectl -n "$NS" get agentgatewaypolicies -o json | jq -r '[.items[] | select(.spec.frontend.tracing != null) | .spec.targetRefs[].name] | unique | join(",")')
  [[ "$tracing" == ambit,ambit-public ]] || fail "18 the tracing block is on the Gateways [$tracing], want [ambit,ambit-public]"
  # the private call, then the public one (the key is accepted within seconds on the public Gateway)
  T=$(now_ts)
  mcp_open "$FDK"
  out=$(call time_get_current_time '{"timezone":"Asia/Tokyo"}')
  [[ "$out" == ok* ]] || fail "18 the call through the private Gateway failed: $out"
  public_pods
  [[ ${#PODS[@]} -eq 1 ]] || fail "18 want 1 public gateway pod, have: ${PODS[*]}"
  PA=$(forward "${PODS[0]}")
  public_call() { # a call to the tool of the server time through the front door
    pinit "$PA" -H "x-api-key: $FDK"; [[ "$PCODE" == 200 && -n "$PSID" ]] || return 1
    psend "$PA" '{"jsonrpc":"2.0","method":"notifications/initialized"}' -H "x-api-key: $FDK" >/dev/null
    [[ "$(psend "$PA" '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"time_get_current_time","arguments":{"timezone":"Europe/Berlin"}}}' -H "x-api-key: $FDK")" == 200 ]] &&
      ! jq -e '.error or .result.isError' "$W/pubj" >/dev/null
  }
  wait_for 120 public_call || fail "18 the call through the front door failed: status $PCODE $(head -c 300 "$W/pubj")"
  # the stored step of each call: the access-log record of the Gateway has the mark of the window and the step (span) ID
  ingress_step() { ch "SELECT SpanId FROM otel.otel_logs WHERE LogAttributes['ambit.capture'] = '$WF' AND LogAttributes['ambit.ingress'] = '$1' AND SpanId != '' AND Timestamp >= parseDateTime64BestEffort('$T') ORDER BY Timestamp LIMIT 1"; }
  for ing in private public; do
    wait_for 180 '[[ -n "$(ingress_step '"$ing"')" ]]' || fail "18 no access-log record with the mark of the window for a call through the $ing Gateway (ingress values: $(ch "SELECT DISTINCT LogAttributes['ambit.ingress'] FROM otel.otel_logs WHERE LogAttributes['ambit.capture'] = '$WF'" | tr '\n' ' '))"
  done
  for pair in private:Asia/Tokyo public:Europe/Berlin; do
    ing=${pair%%:*}; zone=${pair#*:}; step=$(ingress_step "$ing")
    wait_for 120 '[[ "$(ch "SELECT count() FROM otel.ambit_capture_v1 WHERE window = '"'$WF'"' AND step_id = '"'$step'"'")" -ge 1 ]]' || fail "18 nothing is stored for the call through the $ing Gateway (step $step)"
    [[ "$(read_step "$WF" "$step")" == 200 ]] || fail "18 reading the step of the $ing call: $(cat "$W/api")"
    [[ "$(part_text arguments)" == *"$zone"* ]] || fail "18 the stored arguments of the $ing call are wrong (want $zone): $(part_text arguments)"
  done
  fd_off || fail "18 the helm upgrade that turns the front door off again failed"   # the later sections run with it off, as before this one
  pass "18 front door on: ambit-capture-tls is attached to both Gateways, both have the tracing block, and the window stored one call through each (private: Asia/Tokyo, public: Europe/Berlin)"
fi

# 6 · the network and the rights
if want 6; then SECTION=6
  [[ "$(pod_curl app=outsider "https://ambit-capture.$NS.svc.cluster.local:4317" -k)" == 000 ]] || fail "6 a pod that is not the gateway reached the receiver on 4317"
  # A pod with the label of the gateway may connect (the NetworkPolicy lets it), but without the gateway's client certificate the handshake fails (#787).
  [[ "$(pod_curl gateway.networking.k8s.io/gateway-name=ambit "https://ambit-capture.$NS.svc.cluster.local:4317" -k)" == 000 ]] || fail "6 a pod with the gateway's label but no client certificate got an answer from the receiver on 4317"
  # the password of the receiver's ClickHouse user is in the environment of the ClickHouse pod (chart: clickhouse-capture-user.xml)
  chc() { kubectl -n "$NS" exec "$CH_POD" -- sh -c 'clickhouse-client --user ambit_capture --password "$AMBIT_CAPTURE_CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
  [[ "$(chc "CHECK GRANT INSERT ON otel.ambit_capture_v1")" == 1 ]] || fail "6 the receiver's ClickHouse user cannot insert into ambit_capture_v1"
  for t in ambit_capture_v1 ambit_capture_audit_v1; do
    [[ "$(chc "CHECK GRANT SELECT ON otel.$t")" == 0 ]] || fail "6 the receiver's ClickHouse user may read $t"
    ! chc "SELECT count() FROM otel.$t" >/dev/null 2>&1 || fail "6 the receiver's ClickHouse user read $t"
  done
  [[ "$(chc "CHECK GRANT ALTER ON otel.ambit_capture_v1")" == 0 && "$(chc "CHECK GRANT DROP ON otel.ambit_capture_v1")" == 0 ]] || fail "6 the receiver's ClickHouse user may alter or drop"
  [[ "$(kubectl -n "$NS" auth can-i get secrets --as "system:serviceaccount:$NS:ambit-capture")" == no ]] || fail "6 the account of the receiver can read Secrets"
  [[ "$(kubectl -n "$NS" auth can-i create capturewindows."$G" --as "system:serviceaccount:$NS:ambit-capture")" == no ]] || fail "6 the account of the receiver can create windows"
  pass "6 a pod outside the gateway cannot connect to 4317, and one with its label but no client certificate cannot finish the handshake; the receiver's ClickHouse user has INSERT only; its account cannot read Secrets or write windows"
fi

# 7 · expiry. TEST ONLY: it takes a security control away for a few seconds, so it runs on a kind cluster of the test and nowhere else.
# The windows are immutable and the shortest retention is 1 h, so the test makes the window old: with the admission binding
# of the capture windows taken away for a moment (and put back), it writes the same window again with its times 3 h in the past, the
# shortest retention and the state Ended. Everything after that is the console's own expiry: the keys, the rows, the proofs, the state.
if want 7; then SECTION=7
  [[ "$(kubectl config current-context)" == kind-* ]] || fail "7 this section takes the admission binding of the capture windows away for a moment; it runs only on a kind cluster (context $(kubectl config current-context))"
  start_window '{"people":["user01@example.com"]}' 20; WD=$WIN
  wait_capturing "$WD" 60 || fail "7 the window never started capturing"
  [[ "$(llm user01 mock/unpriced 'ECHO expiry marker-D1')" == 200 ]] || fail "7 the call failed"
  wait_for 120 'rows_ge "$WD" 2' || fail "7 no rows for the call"
  kubectl -n "$NS" get "secret/ambit-capture-keys-$WD" -o name >/dev/null || fail "7 the key of the window has no Secret"
  wait_for 120 '[[ "$(window_field "$WD" .state)" == Ended ]]' || fail "7 the window did not end at its end time ($(window_field "$WD" .state))"
  rows0=$(rows "$WD")
  kubectl get validatingadmissionpolicybinding ambit-capture-writer -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields,.metadata.generation,.metadata.annotations)' > "$W/binding.json"
  kubectl -n "$NS" get "capturewindows.$G/$WD" -o json > "$W/win.json"
  kubectl delete validatingadmissionpolicybinding ambit-capture-writer >/dev/null
  sleep 5   # the API server takes a moment to see that the binding is gone
  kubectl -n "$NS" delete "capturewindows.$G/$WD" >/dev/null || { restore_fence; fail "7 cannot move the window (the fence is back)"; }
  jq --arg s "$(t_in -12600)" --arg e "$(t_in -10800)" '{apiVersion,kind,metadata:{name:.metadata.name,namespace:.metadata.namespace,labels:.metadata.labels},spec:(.spec + {start:$s,end:$e,retention:"1h0m0s"})}' "$W/win.json" | kubectl create -f - >/dev/null || { restore_fence; fail "7 cannot write the old window"; }
  kubectl -n "$NS" patch "capturewindows.$G/$WD" --subresource=status --type=merge -p '{"status":{"state":"Ended"}}' >/dev/null || { restore_fence; fail "7 cannot set the state of the old window"; }
  restore_fence
  wait_for 240 '[[ "$(window_field "$WD" .state)" == Deleted ]]' || fail "7 the window is $(window_field "$WD" .state) after 4 minutes, not Deleted; console: $(kubectl -n "$NS" logs deploy/ambit-console --since=6m | grep -i 'capture expiry' | tail -2 | cut -c1-300)"
  ! kubectl -n "$NS" get "secret/ambit-capture-keys-$WD" >/dev/null 2>&1 || fail "7 the key Secret of the window is still there"
  [[ "$(ch "SELECT count() FROM system.parts WHERE database = 'otel' AND \`table\` = 'ambit_capture_v1' AND active AND startsWith(partition, '(\\'$WD\\',')")" == 0 ]] || fail "7 a partition of the window is still there"
  [[ "$(rows "$WD")" == 0 ]] || fail "7 rows of the window are still there"
  proofs=$(ch "SELECT action, count(), max(rows_before), max(rows_after) FROM otel.ambit_capture_audit_v1 WHERE window = '$WD' AND action IN ('keys-destroyed','rows-deleted') GROUP BY action ORDER BY action FORMAT TSV" | tr '\t\n' ' ')
  [[ "$proofs" == "keys-destroyed 1 0 0 rows-deleted 1 $rows0 0 " ]] || fail "7 the proof records are [$proofs], want [keys-destroyed 1 0 0 rows-deleted 1 $rows0 0 ]"
  [[ "$(window_field "$WD" .rowsAfterDeletion)" == 0 && "$(window_field "$WD" .keysDestroyedAt)" != "" ]] || fail "7 the window page does not say rows after deletion 0 and the time of the key destruction: $(cat "$W/api" | head -c 300)"
  sleep 75   # a second expiry pass changes nothing
  [[ "$(ch "SELECT count() FROM otel.ambit_capture_audit_v1 WHERE window = '$WD' AND action IN ('keys-destroyed','rows-deleted')")" == 2 ]] || fail "7 a second pass wrote another proof record"
  pass "7 expiry: the key Secret and the partitions are gone, rows-deleted is recorded once ($rows0 rows before, 0 after), the window is Deleted, a second pass changes nothing"
fi

# 8 · capture off
if want 8; then SECTION=8
  helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" --set capture.enabled=false --wait --timeout 8m >/dev/null || fail "8 helm upgrade with capture off"
  wait_for 90 '[[ -z "$(kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o jsonpath="{.spec.frontend.tracing}")" ]]' || fail "8 the tracing block stayed with capture off"
  wait_for 60 '! kubectl -n "$NS" get deploy ambit-capture' || fail "8 the receiver still runs with capture off"
  pass "8 capture off: the tracing block and the receiver are gone"
fi
done_step capture
