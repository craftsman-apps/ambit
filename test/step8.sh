#!/usr/bin/env bash
# Step 8 acceptance: budgets (journey A3) and dependency failures (S4). A Budget caps eng at 2 LLM requests
# per person per day, counted in Valkey by envoy's ratelimit service. S4: what happens when the ratelimit
# service, ClickHouse or the identity provider is down — each tested by stopping it.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
GEMMA=google/gemma-4-31b-it:free
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)"; }
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
# outcome TOKEN: "blocked" when the gateway refused on budget, otherwise "passed:<status>".
outcome() {
  local code; code=$(command curl -s -D "$W/h" -o "$W/llm" -w '%{http_code}' --max-time 120 -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"model\":\"$GEMMA\",\"max_tokens\":4,\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}" "$LLM")
  if [[ "$code" == 429 ]] && grep -q '"code":"budget_exceeded"' "$W/llm" && ! grep -q 'Provider returned error' "$W/llm"; then echo blocked; else echo "passed:$code"; fi
}
# idp down|up: the identity provider becomes unreachable (its Service selects no pod) or reachable.
# Keycloak is not stopped: in dev mode a restart creates new signing keys, which a real IdP does not
# do, and the gateway would refuse new tokens until its JWKS cache (5 minutes at least) refreshes.
idp() {
  local sel=keycloak; [[ "$1" == down ]] && sel=nothing
  kubectl -n "$NS" patch svc keycloak -p "{\"spec\":{\"selector\":{\"app.kubernetes.io/name\":\"$sel\"}}}" >/dev/null 2>&1 || true
}
flush() { valkey_sh "valkey-cli --scan --pattern 'ambit-llm*' | xargs -r valkey-cli del" >/dev/null 2>&1 || true; }
# store_away / store_back: the counter store without a pod, and back with its volume.
store_away() {
  kubectl -n "$NS" scale statefulset/ambit-valkey --replicas=0 >/dev/null
  kubectl -n "$NS" wait pod ambit-valkey-0 --for=delete --timeout=120s >/dev/null 2>&1 || true
}
store_back() {
  kubectl -n "$NS" scale statefulset/ambit-valkey --replicas=1 >/dev/null &&
    kubectl -n "$NS" rollout status statefulset/ambit-valkey --timeout=180s >/dev/null
}
# quick TOKEN WANT [BAD]: 12 calls in a row, each answered within 5 s with an outcome that matches WANT and not the regex BAD. 12 are more than the
# ratelimit service's 10 connections, so some of them find none. Says which call did not.
quick() {
  local i t o bad=${3:-^$}
  for i in $(seq 1 12); do
    t=$SECONDS; o=$(outcome "$1")
    # shellcheck disable=SC2053 # WANT is a pattern
    [[ "$o" == $2 && ! "$o" =~ $bad ]] && (( SECONDS - t <= 5 )) || { echo "call $i: $o after $((SECONDS - t)) s"; return 1; }
  done
}
restore() {
  kubectl -n "$NS" scale deploy/ambit-ratelimit statefulset/ambit-clickhouse statefulset/ambit-valkey --replicas=1 >/dev/null 2>&1 || true
  idp up
  kubectl -n "$NS" delete "budgets.$G" eng --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "budgets.$G" ml --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" patch "models.$G" mock-echo --type=merge -p '{"spec":{"price":{"inputPerMillionTokens":"1.00","outputPerMillionTokens":"4.00","cachedInputPerMillionTokens":null,"cacheWriteInputPerMillionTokens":null}}}' >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "models.$G" mock-native --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete accessrules.$G ml-research-mock-native ml-research-native --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete modelrouters.ambitproject.dev native --ignore-not-found >/dev/null 2>&1 || true
  flush
}
trap 'rc=$?; restore; on_exit $rc' EXIT

ensure_llm_setup "$NS"
kubectl -n "$NS" rollout status deploy/ambit-ratelimit statefulset/ambit-valkey --timeout=180s >/dev/null
# 0 · the bundled Valkey requires a password: a client without it gets NOAUTH.
out=$(kubectl -n "$NS" exec statefulset/ambit-valkey -- sh -c 'unset REDISCLI_AUTH; valkey-cli PING' 2>&1 || true)
[[ "$out" == *NOAUTH* ]] || fail "0 a Valkey client without the password was not refused: $out"
pass "0 the bundled Valkey requires a password: valkey-cli without REDISCLI_AUTH gets NOAUTH"
flush
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: eng }
spec: { group: eng, userRequestsPerDay: 2, groupRequestsPerDay: 100 }
YAML
kubectl -n "$NS" wait "budgets.$G" eng --for=condition=Ready --timeout=60s >/dev/null || fail "0 budget not enforced: $(kubectl -n "$NS" get "budgets.$G" eng -o yaml)"
# The ConfigMap reaches the ratelimit pod on the kubelet's next sync (up to about two minutes). The loaded number
# is the Budget's minus one: the check before a request refuses only above it, and the answer adds 1 afterwards.
wait_rl "$NS" "ambit-llm.group_eng.user: unit=DAY requests_per_unit=1,"
hold_for_midnight 120   # the checks below read counters by the UTC day (#427)
A=$(token user01); M=$(token user09)
day=$(( $(date -u +%s) / 86400 * 86400 ))
# wait_used N: user01's request counter reaches N (an answer is counted a moment after it arrives)
wait_used() { local v; for _ in $(seq 1 30); do v=$(valkey_cli GET "ambit-llm_group_eng_user_user01@example.com_$day" 2>/dev/null | tr -d '\r'); [[ "$v" == "$1" ]] && return 0; sleep 1; done; fail "$2: user01's count $v, want $1"; }

at_case_where 1 AT-LIMIT-01
# 1 · A3: user01's third request of the day is refused by the gateway; user09 (not in eng) is not counted
r1=$(outcome "$A"); wait_used 1 "1 first answer"; r2=$(outcome "$A"); wait_used 2 "1 second answer"
since_lim1=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1; r3=$(outcome "$A")
[[ "$r1" == passed* && "$r2" == passed* && "$r3" == blocked ]] || fail "1 user01: $r1, $r2, $r3 (want passed, passed, blocked)"
qlim1="SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since_lim1' AND LogAttributes['ambit.limit'] = 'user:requests:day' AND LogAttributes['ambit.limit_group'] = 'eng' AND LogAttributes['jwt.email'] = 'user01@example.com' AND (LogAttributes['http.status'] = '429' OR LogAttributes['http.response.status_code'] = '429')"
wait_for 120 '[[ $(ch "$qlim1") == 1 ]]' || fail "1 the daily request refusal is not recorded exactly once with limit user:requests:day and group eng: $(ch "$qlim1")"
# The refusal says why in the API's error format, has Retry-After, and no x-ratelimit-* numbers (they are the
# ratelimit service's numbers, not the Budget's).
grep -qi '^retry-after: [0-9]' "$W/h" && grep -qi '^content-type: application/json' "$W/h" && ! grep -qi '^x-ratelimit-' "$W/h" ||
  fail "1 refusal headers: $(tr -d '\r' <"$W/h" | tr '\n' ' ')"
grep -q '"type":"insufficient_quota"' "$W/llm" && grep -q 'A Budget limit was reached' "$W/llm" && grep -Eq 'Try again in (about [0-9]+ (minutes|hours|days) \([0-9]+ seconds\)|[0-9]+ seconds?)\.' "$W/llm" || fail "1 refusal body: $(cat "$W/llm")"
m=$(outcome "$M")
[[ "$m" == passed* ]] || fail "1 user09 was counted against eng: $m"
pass "1 user01: $r1, $r2, then blocked with 429 (limit 2/day), an error body, Retry-After and no x-ratelimit-*; user09 unaffected ($m)"

# 2 · the console shows today's use
sign_in keycloak user10 user10-test-pass
[[ $(api GET /api/budgets) == 200 ]] || fail "2 budgets api: $(cat "$W/api")"
used=$(field '[(b["groupUsed"], [(u["email"], u["used"]) for u in b["users"]]) for b in d if b["group"]=="eng"][0]')
[[ "$used" == "(2, [('user01@example.com', 2)])" ]] || fail "2 budget view: $used"
pass "2 console Budgets: eng used 2 today; user01 2 (the refused third request is not counted)"

# 2b · a refusal on the Anthropic API (/v1/messages) has Anthropic's error format
c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
  -d "{\"model\":\"$GEMMA\",\"max_tokens\":4,\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}" http://llm.localtest.me:$HOST_PORT/v1/messages)
[[ "$c" == 429 ]] && grep -q '"type":"error"' "$W/llm" && grep -q '"type":"rate_limit_error"' "$W/llm" || fail "2b /v1/messages refusal: $c $(cat "$W/llm")"
pass "2b /v1/messages refusal: 429 with an Anthropic-format error body"
# 2c · the transformation keeps the status and Retry-After on the other LLM endpoints too
for ep in responses embeddings; do
  c=$(command curl -s -D "$W/h" -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
    -d "{\"model\":\"$GEMMA\",\"input\":\"hi\"}" "http://llm.localtest.me:$HOST_PORT/v1/$ep")
  [[ "$c" == 429 ]] && grep -qi '^retry-after: [0-9]' "$W/h" && grep -q '"code":"budget_exceeded"' "$W/llm" && ! grep -qi '^x-ratelimit-' "$W/h" ||
    fail "2c /v1/$ep refusal: $c $(tr -d '\r' <"$W/h" | tr '\n' ' ') $(cat "$W/llm")"
done
pass "2c /v1/responses and /v1/embeddings refusals: 429, Retry-After and the OpenAI-format error body"

# 3 · S4, FailOpen (default): with the ratelimit service down, requests pass uncounted; back up, the count holds
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=0 >/dev/null
kubectl -n "$NS" wait pod -l app.kubernetes.io/name=ambit-ratelimit --for=delete --timeout=120s >/dev/null 2>&1 || true
down=$(outcome "$A")
[[ "$down" == passed* ]] || fail "3 FailOpen: user01 was refused while the ratelimit service was down ($down)"
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=1 >/dev/null && kubectl -n "$NS" rollout status deploy/ambit-ratelimit --timeout=120s >/dev/null
for _ in $(seq 1 20); do [[ $(outcome "$A") == blocked ]] && break; sleep 2; done
[[ $(outcome "$A") == blocked ]] || fail "3 user01 not blocked again after the ratelimit service came back"
pass "3 FailOpen: ratelimit down -> user01 passes ($down); back up -> blocked again (counts kept in Valkey)"
# 3b · #1268: the counter store away. A call of a person with a Budget is answered at once, not after a wait for a
#      connection; the count goes on when the store is back. Any status of the upstream counts as answered (401 without
#      a provider key), as in checks 1 to 3; 429, 500 and no answer (000) fail.
store_away
slow=$(quick "$A" 'passed:[1-5]??' ':(429|500)$') || fail "3b FailOpen, store away: $slow (want 12 answers within 5 s, none 429 or 500)"
store_back
for _ in $(seq 1 20); do [[ $(outcome "$A") == blocked ]] && break; sleep 2; done
[[ $(outcome "$A") == blocked ]] || fail "3b user01 not blocked again after the store came back"
pass "3b FailOpen: store away -> 12 calls of user01 pass, each within 5 s; back -> blocked again"

# 4 · S4, FailClosed: the same outage refuses requests
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set limits.failureMode=FailClosed --wait --timeout 5m >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-controller --timeout=120s >/dev/null
for _ in $(seq 1 30); do
  [[ $(kubectl -n "$NS" get agentgatewaypolicy ambit-llm-budgets -o jsonpath='{.spec.traffic.rateLimit.global.failureMode}') == FailClosed ]] && break; sleep 2
done
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=0 >/dev/null
kubectl -n "$NS" wait pod -l app.kubernetes.io/name=ambit-ratelimit --for=delete --timeout=120s >/dev/null 2>&1 || true
closed=$(outcome "$M")
[[ "$closed" == passed:5* ]] || fail "4 FailClosed: user09's request with the ratelimit service down: $closed (want a 5xx refusal)"
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=1 >/dev/null && kubectl -n "$NS" rollout status deploy/ambit-ratelimit --timeout=120s >/dev/null
store_away
slow=$(quick "$A" 'passed:5*') || fail "4 FailClosed, store away: $slow (want 12 refusals, each within 5 s)"
store_back
pass "4 FailClosed: store away -> 12 calls of user01 are refused, each within 5 s"
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 5m >/dev/null
pass "4 FailClosed: ratelimit down -> refused ($closed); FailOpen restored"

# 5 · S4, other dependencies: ClickHouse down does not affect traffic; the identity provider down does not
#     affect tokens already issued (the gateway keeps the signing keys)
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
mcp_ready "$NS"
kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=0 >/dev/null
kubectl -n "$NS" wait pod ambit-clickhouse-0 --for=delete --timeout=120s >/dev/null 2>&1 || true
tools "$A"
[[ -n "$TOOLS" ]] || fail "5 MCP failed with ClickHouse down"
kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=1 >/dev/null
idp down
for _ in $(seq 1 30); do # the gateway sees the empty endpoints after a few seconds
  [[ $(command curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://keycloak.localtest.me:$HOST_PORT/realms/acme/.well-known/openid-configuration) != 200 ]] && break
  sleep 2
done
[[ $(command curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://keycloak.localtest.me:$HOST_PORT/realms/acme/.well-known/openid-configuration) != 200 ]] ||
  fail "5 the identity provider is still reachable after 60 seconds"
tools "$A"
[[ -n "$TOOLS" ]] || fail "5 user01's existing token stopped working with the identity provider down"
idp up
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
pass "5 ClickHouse down: MCP still works (logs are not on the request path); identity provider down: existing tokens still work"
# 6-11 · dollar budgets (ml-research, user09) with the priced mock model: each answer costs 3 units
#        (12 input and 3 output tokens at $1 / $4 per million = $0.000024, rounded up). 1 unit = $0.00001.
MOCK=http://llm.localtest.me:$HOST_PORT/v1
ask() { # ask TOKEN MODEL [CONTENT] [STREAM] [PATH]: prints the HTTP status; the body is in $W/llm
  command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"model\":\"$2\",\"stream\":${4:-false},\"input\":\"x\",\"messages\":[{\"role\":\"user\",\"content\":\"${3:-hi}\"}]}" "$MOCK${5:-/chat/completions}"
}
hold_for_midnight 120
day=$(( $(date -u +%s) / 86400 * 86400 ))
vget() { valkey_cli GET "$1" 2>/dev/null | tr -d '\r'; }
spent() { vget "ambit-llm_spend_group_ml-research_$day"; }
user_spent() { vget "ambit-llm_spend_group_ml-research_spend_user_user09@example.com_$day"; }
wait_spent() { for _ in $(seq 1 30); do [[ "$(spent)" == "$1" ]] && return 0; sleep 1; done; fail "$2: spend $(spent), want $1"; }
# set_ml SPEC LOADED: change ml-research's Budget, then wait until envoy ratelimit has loaded LOADED (a line of
# its /rlconfig, e.g. "spend_group_ml-research: unit=DAY requests_per_unit=5,") and the gateway policy is accepted.
set_ml() {
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: ml }
spec: $1
YAML
  wait_rl "$NS" "ambit-llm.$2"
  wait_policy
  flush
  fresh
}
# fresh: new tokens for user01 and user09 (the waits in these checks outlast a Keycloak access token), and the UTC day
# of the counters: a check must not run across midnight, or its charge lands under the next day's key (#427)
fresh() { hold_for_midnight 150; day=$(( $(date -u +%s) / 86400 * 86400 )); A=$(token user01); M=$(token user09); }
# wait_policy [TEXT]: the budget policy is accepted by agentgateway at its current generation (and its cost
# expression contains TEXT)
wait_policy() {
  for _ in $(seq 1 60); do
    local y cost; y=$(kubectl -n "$NS" get agentgatewaypolicy ambit-llm-budgets -o json 2>/dev/null)
    cost=$(kubectl -n "$NS" get agentgatewaypolicy ambit-llm-budgets -o jsonpath='{.spec.traffic.rateLimit.global.descriptors[*].cost}' 2>/dev/null)
    if [[ -n "$y" && ( -z "${1:-}" || "$cost" == *"$1"* ) ]] && uv run --no-project python -c '
import json,sys; o=json.load(sys.stdin); g=o["metadata"]["generation"]
c=[c for a in o.get("status",{}).get("ancestors",[]) for c in a.get("conditions",[]) if c["type"]=="Accepted"]
sys.exit(0 if c and all(x["status"]=="True" and x.get("observedGeneration",g)==g for x in c) else 1)' <<<"$y"; then
      sleep 3; return 0   # accepted; give the gateway pods a moment to apply it
    fi
    sleep 2
  done
  fail "budget policy not accepted${1:+ with $1}"
}
set_price() { # set_price IN OUT: the mock model's price, and wait for the cost expression to use it
  kubectl -n "$NS" patch "models.$G" mock-echo --type=merge -p "{\"spec\":{\"price\":{\"inputPerMillionTokens\":\"$1\",\"outputPerMillionTokens\":\"$2\"}}}" >/dev/null
}
# 6 · group cap $0.00005 (5 units): totals 3, then 6; the third request is refused
at_case_where 6 AT-LIMIT-01
set_ml '{ group: ml-research, groupDollarsPerDay: "0.00005" }' 'spend_group_ml-research: unit=DAY requests_per_unit=5,'
c1=$(ask "$M" mock/echo); wait_spent 3 "6 first answer"
c2=$(ask "$M" mock/echo); wait_spent 6 "6 second answer"
since_lim6=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1; c3=$(ask "$M" mock/echo)
[[ "$c1" == 200 && "$c2" == 200 && "$c3" == 429 ]] || fail "6 dollar cap: $c1 $c2 $c3 (want 200 200 429)"
qlim6="SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since_lim6' AND LogAttributes['ambit.limit'] = 'group:dollars:day' AND LogAttributes['ambit.limit_group'] = 'ml-research' AND LogAttributes['jwt.email'] = 'user09@example.com' AND (LogAttributes['http.status'] = '429' OR LogAttributes['http.response.status_code'] = '429')"
wait_for 120 '[[ $(ch "$qlim6") == 1 ]]' || fail "6 the dollar refusal is not recorded exactly once with limit group:dollars:day and group ml-research: $(ch "$qlim6")"
pass "6 group cap \$0.00005: two answers (3 units each, total 6) pass, the third is refused with 429 and recorded with limit group:dollars:day, group ml-research"

# 7 · exactly at the cap still passes: cap 6 units, after two answers the total is 6 (not above)
set_ml '{ group: ml-research, groupDollarsPerDay: "0.00006" }' 'spend_group_ml-research: unit=DAY requests_per_unit=6,'
ask "$M" mock/echo >/dev/null; wait_spent 3 "7 first"; ask "$M" mock/echo >/dev/null; wait_spent 6 "7 second"
c=$(ask "$M" mock/echo)
[[ "$c" == 200 ]] || fail "7 a request at exactly the cap answered $c (want 200: only above the cap is refused)"
pass "7 at exactly the cap (6 of 6 units) a request still passes; it is refused only above the cap"

# 8 · per-person cap: user09 $0.00005; the group cap is high
set_ml '{ group: ml-research, groupDollarsPerDay: "100", userDollarsPerDay: "0.00005" }' 'spend_group_ml-research.spend_user: unit=DAY requests_per_unit=5,'
p1=$(ask "$M" mock/echo); p2=$(ask "$M" mock/echo)
for _ in $(seq 1 30); do [[ "$(user_spent)" == 6 ]] && break; sleep 1; done
p3=$(ask "$M" mock/echo)
[[ "$p1" == 200 && "$p2" == 200 && "$p3" == 429 && "$(user_spent)" == 6 ]] || fail "8 per-person cap: $p1 $p2 $p3, person spend $(user_spent)"
pass "8 per-person cap \$0.00005: user09's third request refused (her spend 6 units)"

# 9 · request and dollar limits together: whichever runs out first. 1 request a day per person, high dollar cap.
set_ml '{ group: ml-research, groupDollarsPerDay: "100", userRequestsPerDay: 1 }' 'group_ml-research.user: unit=DAY requests_per_unit=0,'
r1=$(ask "$M" mock/echo); wait_spent 3 "9 first answer"; r2=$(ask "$M" mock/echo)
[[ "$r1" == 200 && "$r2" == 429 ]] || fail "9 request limit with a dollar cap: $r1 $r2 (want 200 429)"
pass "9 request and dollar limits in one Budget: the request limit (1/day) stops user09 first"

# 9b · the smallest request limit, alone: a Budget of 1 request a day lets the first request through and refuses the
#      second (the limit loaded is 0: the check refuses above it, and the answer adds 1)
set_ml '{ group: ml-research, userRequestsPerDay: 1 }' 'group_ml-research.user: unit=DAY requests_per_unit=0,'
used_user09() { vget "ambit-llm_group_ml-research_user_user09@example.com_$day"; }
q1=$(ask "$M" mock/echo)
for _ in $(seq 1 30); do [[ "$(used_user09)" == 1 ]] && break; sleep 1; done
q2=$(ask "$M" mock/echo)
[[ "$q1" == 200 && "$q2" == 429 && "$(used_user09)" == 1 ]] || fail "9b Budget of 1 request: $q1 $q2, count $(used_user09) (want 200 429, count 1)"
pass "9b Budget of 1 request a day: the first request passes, the second is refused and not counted"

# 9c · embeddings count against a request limit after the answer, like other requests: a refused one does not count
#      (docs/budgets.md, issue #261)
set_ml '{ group: ml-research, userRequestsPerDay: 2 }' 'group_ml-research.user: unit=DAY requests_per_unit=1,'
wait_used09() { for _ in $(seq 1 30); do [[ "$(used_user09)" == "$1" ]] && break; sleep 1; done; used_user09; }
e1=$(ask "$M" mock/echo hi false /embeddings); n1=$(wait_used09 1)
e2=$(ask "$M" mock/echo hi false /embeddings); n2=$(wait_used09 2)
e3=$(ask "$M" mock/echo hi false /embeddings); sleep 3; n3=$(used_user09)
c3=$(ask "$M" mock/echo)
[[ "$e1/$n1 $e2/$n2 $e3/$n3 $c3" == "200/1 200/2 429/2 429" ]] || fail "9c embeddings against 2 requests a day: $e1/$n1 $e2/$n2 $e3/$n3, then chat $c3 (want 200/1 200/2 429/2 429)"
pass "9c embeddings: two pass (count 1, 2), the third is refused and not counted (count 2), then chat is refused too"

# 9d · week and month limits: the week counts in units of $0.00001 from Monday, the month in units of $0.0001 from the
#      1st, so one answer ($0.000024) counts 3 and 1. A month limit refuses; Retry-After is the time to the next 1st.
#      The cap $0.0001 is 1 unit, but eng's 1 request a day per person already has the number 1: the month cap is loaded
#      as 2 units (docs/budgets.md), so one more answer passes and the fourth request is refused.
set_ml '{ group: ml-research, groupDollarsPerWeek: "100", groupDollarsPerMonth: "0.0001" }' 'spend_month_group_ml-research: unit=MONTH requests_per_unit=2,'
read -r month_start month_end <<<"$(uv run --no-project python -c '
import datetime as d
s = d.datetime.now(d.timezone.utc).replace(day=1, hour=0, minute=0, second=0, microsecond=0)
print(int(s.timestamp()), int((s + d.timedelta(days=32)).replace(day=1).timestamp()))')"
week_start=$(( (day / 86400 - (day / 86400 + 3) % 7) * 86400 ))   # 1970-01-01 was a Thursday
mk="ambit-llm_spend_month_group_ml-research_$month_start"; wk="ambit-llm_spend_week_group_ml-research_$week_start"
wait_key() { for _ in $(seq 1 30); do [[ "$(vget "$1")" == "$2" ]] && return 0; sleep 1; done; fail "$3: $1 is $(vget "$1"), want $2"; }
w1=$(ask "$M" mock/echo); wait_key "$mk" 1 "9d month, first answer"; wait_key "$wk" 3 "9d week, first answer"
w2=$(ask "$M" mock/echo); wait_key "$mk" 2 "9d month, second answer"; wait_key "$wk" 6 "9d week, second answer"
w3=$(ask "$M" mock/echo); wait_key "$mk" 3 "9d month, third answer"; wait_key "$wk" 9 "9d week, third answer"
since_lim9d=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
w4=$(command curl -s -D "$W/h" -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"hi"}]}' "$MOCK/chat/completions")
[[ "$w1 $w2 $w3 $w4" == "200 200 200 429" ]] || fail "9d month cap: $w1 $w2 $w3 $w4 (want 200 200 200 429)"
grep -q 'per minute, day, week or month' "$W/llm" || fail "9d refusal body: $(cat "$W/llm")"
ra=$(tr -d '\r' <"$W/h" | awk 'tolower($1)=="retry-after:"{print $2}'); left=$(( month_end - $(date -u +%s) ))
(( ra >= left - 5 && ra <= left + 5 )) || fail "9d Retry-After $ra, want about $left (the end of the month)"
qlim9d="SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since_lim9d' AND LogAttributes['ambit.limit'] = 'group:dollars:month' AND LogAttributes['ambit.limit_group'] = 'ml-research' AND LogAttributes['jwt.email'] = 'user09@example.com' AND (LogAttributes['http.status'] = '429' OR LogAttributes['http.response.status_code'] = '429')"
wait_for 120 '[[ $(ch "$qlim9d") == 1 ]]' || fail "9d the month refusal is not recorded exactly once with limit group:dollars:month and group ml-research: $(ch "$qlim9d")"
pass "9d a month limit counts 1 unit of \$0.0001 for each answer (the week 3 of \$0.00001), refuses the fourth request (the cap of 1 unit is loaded as 2: the number 1 is taken) with Retry-After $ra s to the next month, and is recorded as group:dollars:month"

# 10 · models: unpriced refused to the capped group, allowed to others; a model priced 0 is allowed and costs 0
set_ml '{ group: ml-research, groupDollarsPerDay: "1" }' 'spend_group_ml-research: unit=DAY requests_per_unit=100000,'
u_m=$(ask "$M" mock/unpriced); u_a=$(ask "$A" mock/unpriced); f=$(ask "$M" mock/free)
sleep 3
[[ "$u_m" == 403 && "$u_a" == 200 && "$f" == 200 && "$(spent)" =~ ^0?$ ]] || fail "10 models: unpriced user09 $u_m (403), user01 $u_a (200); free $f (200), spend '$(spent)' (none)"
pass "10 unpriced model refused to the capped group (403), allowed to others; a model priced 0 allowed and not charged"

fresh
# 11 · not charged: an answer without token counts that is not streamed, and embeddings (documented); a normal one is
n1=$(ask "$M" mock/echo NO-USAGE); e=$(ask "$M" mock/echo hi false /embeddings)
[[ "$n1" == 200 && "$e" == 200 ]] || fail "11 uncounted calls failed: no-usage $n1, embeddings $e"
sleep 5
[[ "$(spent)" =~ ^0?$ ]] || fail "11 uncounted calls were charged: $(spent)"   # the check before each answer adds 0, so 0 or no key
ask "$M" mock/echo >/dev/null; wait_spent 3 "11 a normal answer after them"
pass "11 not charged: a buffered answer without token counts, embeddings (documented); a normal answer is (3 units)"

# 11b · a streamed answer that ends without both token counts and a finish reason is charged an estimate: the input from
#       the request's Content-Length / 4 (131072 tokens without one), the output from the request's maximum.
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Model
metadata: { name: mock-native }
spec:
  displayName: Test model (messages and responses passed through, priced)
  provider: OpenAI
  model: mock/native
  formats: [Completions, Messages, Responses]
  baseURL: http://mock-llm.$NS.svc.cluster.local:8080/v1
  credentialsRef: { name: ambit-llm-mock }
  price: { inputPerMillionTokens: "1.00", outputPerMillionTokens: "4.00" }
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: ml-research-mock-native }
spec: { groups: [ml-research], models: [mock-native] }
YAML
kubectl -n "$NS" wait "models.$G" mock-native --for=condition=Ready --timeout=120s >/dev/null
kubectl -n "$NS" apply -f test/llm/router.yaml >/dev/null
kubectl -n "$NS" wait modelrouters.ambitproject.dev/auto --for=condition=Ready --timeout=120s >/dev/null
wait_policy '"mock/native": [1000000u, 4000000u]'
fresh
# est LENGTH OUT: the units of an estimate for a request of LENGTH bytes and OUT output tokens at $1 / $4 per million
est() { echo $(( ($1 / 4 * 1000000 + $2 * 4000000 + 9999999) / 10000000 )); }
chat() { printf '{"model":"%s","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"%s"}]}' "$1" "$2"; }
# cut_check NAME PATH BODY WANT [curl options]: one streamed request; the spend grows by exactly WANT units
cut_check() {
  local name=$1 path=$2 body=$3 want=$4 s0 c d; shift 4
  s0=$(spent)
  c=$(command curl -s -o "$W/cut" -w '%{http_code}' --max-time "${MAXT:-60}" -H "Authorization: Bearer $M" -H 'Content-Type: application/json' "$@" --data-binary "$body" "$MOCK$path" || true)
  for _ in $(seq 1 30); do [[ "$(spent)" != "$s0" ]] && break; sleep 1; done
  sleep 2   # a second charge would be there by now
  d=$(( $(spent) - ${s0:-0} ))
  [[ "$c" == 200 && "$d" == "$want" ]] || fail "$name: status $c, charged $d units (want 200, $want)"
}
since_cut=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
b=$(chat mock/echo CUT); cut_check "11b chat completions, ends before any count" /chat/completions "$b" "$(est ${#b} 100)"
b=$(chat mock/echo CUTFIN); cut_check "11b finish chunk sent, usage chunk not" /chat/completions "$b" "$(est ${#b} 100)"
b=$(chat mock/echo STALL); MAXT=4 cut_check "11b the client leaves mid-answer" /chat/completions "$b" "$(est ${#b} 100)"
b=$(chat mock/echo STALLFIN); MAXT=4 cut_check "11b the client leaves after the finish chunk, before the usage chunk" /chat/completions "$b" "$(est ${#b} 100)"
b=$(chat mock/echo CUT); cut_check "11b Anthropic messages to an OpenAI-format provider" /messages "$b" "$(est ${#b} 100)"
b=$(chat mock/echo CUTFIN); cut_check "11b Anthropic messages translated, finish chunk without usage" /messages "$b" "$(est ${#b} 100)"
b='{"model":"mock/echo","stream":true,"max_output_tokens":100,"input":"CUT"}'; cut_check "11b responses" /responses "$b" "$(est ${#b} 100)"
# A provider that speaks the format itself. Anthropic messages sends the input count first: that count is used (12
# tokens), the output is the estimate.
b=$(chat mock/native CUT); cut_check "11b messages passed through, ends after message_start" /messages "$b" "$(est 48 100)"
b='{"model":"mock/native","stream":true,"max_output_tokens":100,"input":"CUT"}'; cut_check "11b responses passed through" /responses "$b" "$(est ${#b} 100)"
b=$(chat auto "python CUT"); cut_check "11b a router name (auto → mock-echo)" /chat/completions "$b" "$(est ${#b} 100)"
# A client cannot set the length: not with a header of the metadata's name, not with the body's metadata field.
b='{"model":"mock/echo","stream":true,"max_tokens":100,"metadata":{"ambit_content_length":"1"},"messages":[{"role":"user","content":"CUT"}]}'
cut_check "11b a client's own length is not read (chat)" /chat/completions "$b" "$(est ${#b} 100)" -H 'ambit_content_length: 1'
cut_check "11b a client's own length is not read (messages)" /messages "$b" "$(est ${#b} 100)" -H 'ambit_content_length: 1'
b=$(chat mock/echo CUT); cut_check "11b chunked upload: no length" /chat/completions "$b" "$(est 524288 100)" -H 'Transfer-Encoding: chunked'
printf '%s' "$b" | gzip -c >"$W/cut.gz"; cut_check "11b compressed body" /chat/completions "@$W/cut.gz" "$(est 524288 100)" -H 'Content-Encoding: gzip'
# Audit: each of those 14 calls is marked, and the kept length is in no record.
q="SELECT countIf(LogAttributes['ambit.counts_unknown'] = 'true'), countIf(mapContains(LogAttributes, 'ambit_content_length')) FROM otel.otel_logs WHERE Timestamp >= '$since_cut' AND LogAttributes['jwt.email'] = 'user09@example.com'"
wait_for 120 '[[ $(ch "$q") == 14$'"'"'\t'"'"'0 ]]' || fail "11b marked records and records with the length: $(ch "$q") (want 14 0)"
pass "11b a streamed answer without counts is charged an estimate: chat completions, messages, responses and a router name; marked in Audit"
# A complete streamed answer is charged once, by its counts, direct and by a router name.
s0=$(spent); ask "$M" mock/echo hi true >/dev/null; wait_spent $(( s0 + 3 )) "11c a complete stream"
s0=$(spent); ask "$M" auto python true >/dev/null; wait_spent $(( s0 + 3 )) "11c a complete routed stream"; sleep 2
[[ "$(spent)" == $(( s0 + 3 )) ]] || fail "11c a complete routed stream was charged twice: $(spent) after $s0"
pass "11c a complete streamed answer is charged once by its counts (3 units), direct and routed"
# 11d · the model gets stream_options as include_usage alone, so the counts come once, at the end (3 units).
s0=$(spent)
c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","stream":true,"stream_options":{"continuous_usage_stats":true,"include_usage":false},"messages":[{"role":"user","content":"hi"}]}' "$MOCK/chat/completions")
[[ "$c" == 200 ]] || fail "11d status $c: $(cat "$W/llm")"
wait_spent $(( s0 + 3 )) "11d a complete stream with the client's own stream_options"; sleep 2
[[ "$(spent)" == $(( s0 + 3 )) ]] || fail "11d charged twice: $(spent) after $s0"
pass "11d a client's stream_options are replaced: the answer is charged once by the real counts (3 units)"
# 11e · the estimate reads the request's Content-Length, so the gateway must accept a request only when the length matches
#       the body: HTTP/1.1 answers 400, HTTP/2 resets the stream. Nothing is charged.
# h1_status TOKEN BODY OFF: the status line for an HTTP/1.1 request whose Content-Length is OFF bytes from the body's
h1_status() {
  uv run --no-project python -I - "$HOST_PORT" "$@" <<'PY'
import socket, sys
port, token, body, off = sys.argv[1], sys.argv[2], sys.argv[3].encode(), int(sys.argv[4])
s = socket.create_connection(("127.0.0.1", int(port)), timeout=20)
s.sendall((f"POST /v1/chat/completions HTTP/1.1\r\nHost: llm.localtest.me:{port}\r\nAuthorization: Bearer {token}\r\n"
           f"Content-Type: application/json\r\nContent-Length: {len(body) + off}\r\nConnection: close\r\n\r\n").encode() + body)
if off > 0:
    s.shutdown(socket.SHUT_WR)  # the body ends before the declared length
print(s.recv(4096).split(b"\r\n")[0].decode(errors="replace"))
PY
}
s0=$(spent); b=$(chat mock/echo CUT)
h2() { command curl -s -o /dev/null -w '%{http_code}' --max-time 20 --http2-prior-knowledge -H "Authorization: Bearer $M" \
  -H 'Content-Type: application/json' -H "Content-Length: $1" --data-binary "$b" "$MOCK/chat/completions"; }
for off in -10 10; do
  r=$(h1_status "$M" "$b" "$off") || r="no answer"
  [[ "$r" == "HTTP/1.1 400"* ]] || fail "11e HTTP/1.1, length off by $off: $r"
  rc=0; c=$(h2 $(( ${#b} + off ))) || rc=$?
  [[ "$c" == 000 && $rc != 0 && $rc != 28 ]] || fail "11e HTTP/2, length off by $off: status $c, curl exit $rc (want a reset stream)"
done
sleep 5
[[ "$(spent)" == "$s0" ]] || fail "11e a refused request was charged: $(spent) after $s0"
pass "11e a Content-Length that does not match the body is refused (HTTP/1.1 and HTTP/2), nothing charged"
# 11f · a Responses stream of a provider that speaks the format: response.completed is charged once by its counts.
#       response.incomplete carries counts that the gateway does not keep; the answer reached its maximum, so the estimate
#       takes that maximum (20000 tokens here, above the usual 8192).
b='{"model":"mock/native","stream":true,"max_output_tokens":20000,"input":"INCOMPLETE"}'
cut_check "11f responses, ends with response.incomplete" /responses "$b" "$(est ${#b} 20000)"
b='{"model":"mock/native","stream":true,"max_output_tokens":20000,"input":"hi"}'
cut_check "11f responses, ends with response.completed" /responses "$b" 3
pass "11f a passed-through Responses stream: completed is charged by its counts, incomplete by the request's maximum"
# 11g · request fields in the estimate: n answers count together, the larger of the two maximum fields counts, and a
#       request that refers to stored input is counted with at least 131072 input tokens. A client cannot set any of them.
b='{"model":"mock/echo","stream":true,"n":3,"max_tokens":100,"messages":[{"role":"user","content":"CUT"}]}'
cut_check "11g n = 3" /chat/completions "$b" "$(est ${#b} 300)"
b='{"model":"auto","stream":true,"n":2,"max_tokens":100,"messages":[{"role":"user","content":"python CUT"}]}'
cut_check "11g n = 2 by a router name" /chat/completions "$b" "$(est ${#b} 200)"
b='{"model":"mock/echo","stream":true,"max_completion_tokens":1,"max_tokens":500,"messages":[{"role":"user","content":"CUT"}]}'
cut_check "11g two maximum fields" /chat/completions "$b" "$(est ${#b} 500)"
b='{"model":"mock/native","stream":true,"max_output_tokens":100,"previous_response_id":"r0","input":"CUT"}'
cut_check "11g an earlier response as input" /responses "$b" "$(est 524288 100)"
b='{"model":"mock/echo","stream":true,"max_tokens":100,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}},{"type":"text","text":"CUT"}]}]}'
cut_check "11g an image by address" /chat/completions "$b" "$(est 524288 100)"
b='{"model":"mock/echo","stream":true,"max_tokens":100,"metadata":{"ambit_n":"100","ambit_max_tokens":"8000","ambit_stored_input":"1"},"messages":[{"role":"user","content":"CUT"}]}'
cut_check "11g a client's own fields are not read" /chat/completions "$b" "$(est ${#b} 100)" -H 'ambit_n: 100' -H 'ambit_stored_input: 1'
pass "11g the estimate counts n, the larger maximum and stored input; a client cannot set them"
# 11h · a Responses request is answered directly (background is not supported), by the model or a router name.
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: ModelRouter
metadata: { name: native }
spec:
  default: mock-native
  classifier: { type: Rules }
  routes: [{ model: mock-native, keywords: [native-only] }]
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: ml-research-native }
spec: { groups: [ml-research], models: [native] }
YAML
kubectl -n "$NS" wait modelrouters.ambitproject.dev/native --for=condition=Ready --timeout=120s >/dev/null
for _ in $(seq 1 30); do [[ $(command curl -s -o /dev/null -w '%{http_code}' --max-time 30 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
  -d '{"model":"native","input":"hi"}' "$MOCK/responses") == 200 ]] && break; sleep 2; done
sleep 3
for body in '{"model":"mock/native","background":true,"input":"hi"}' '{"model":"mock/native","background":false,"input":"hi"}' \
  '{"model":"mock/native","input":"hi"}' '{"model":"native","background":true,"input":"hi"}'; do
  s0=$(spent)
  c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' -d "$body" "$MOCK/responses")
  [[ "$c" == 200 ]] && grep -q '"completed"' "$W/llm" || fail "11h $body: $c $(cat "$W/llm")"
  wait_spent $(( s0 + 3 )) "11h $body"
done
kubectl -n "$NS" delete modelrouters.ambitproject.dev native >/dev/null
kubectl -n "$NS" delete accessrules.$G ml-research-native >/dev/null
pass "11h a background request is answered directly and charged by its counts, by the model and by a router name"
kubectl -n "$NS" delete -f test/llm/router.yaml >/dev/null
kubectl -n "$NS" delete "models.$G" mock-native >/dev/null
kubectl -n "$NS" delete accessrules.$G ml-research-mock-native >/dev/null

fresh
# 12 · a price change applies to new answers only (10 / 40 per million: 12 + 12 = 24 units an answer)
s0=$(spent)   # 3 from check 11, or none when fresh moved to a new UTC day (#427)
set_price 10 40; wait_policy '"mock/echo": [10000000u'
ask "$M" mock/echo >/dev/null; wait_spent $(( ${s0:-0} + 24 )) "12 answer at the new price (earlier spend ${s0:-0} + 24)"
set_price 1.00 4.00; wait_policy '"mock/echo": [1000000u'
pass "12 price change: earlier spend kept (${s0:-0}), the next answer charged at the new price (24)"

# 12b · cache prices (issue 1193): of 1000 input tokens 600 are cache reads and 300 cache writes. At $1 input, $0.10
#       read, $1.25 write and $4 output: 100 x 0.1 + 600 x 0.01 + 300 x 0.125 + 3 x 0.4 units, rounded up = 55.
cache_prices() { kubectl -n "$NS" patch "models.$G" mock-echo --type=merge -p "{\"spec\":{\"price\":{\"cachedInputPerMillionTokens\":$1,\"cacheWriteInputPerMillionTokens\":$2}}}" >/dev/null; }
cache_prices '"0.10"' '"1.25"'; wait_policy '"mock/echo": [1000000u, 4000000u, 100000u, 1250000u]'
s0=$(spent)
ask "$M" mock/echo CACHED >/dev/null; wait_spent $(( ${s0:-0} + 55 )) "12b answer with cache reads and writes (earlier spend ${s0:-0} + 55)"
# The same counts in a streamed answer and in Anthropic messages, buffered and streamed.
for how in "true /chat/completions" "false /messages" "true /messages"; do
  read -r stream path <<<"$how"
  s0=$(spent)   # max_tokens: Anthropic messages requires it
  c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
    -d "{\"model\":\"mock/echo\",\"stream\":$stream,\"max_tokens\":100,\"messages\":[{\"role\":\"user\",\"content\":\"CACHED\"}]}" "$MOCK$path")
  [[ "$c" == 200 ]] || fail "12b stream $stream $path: status $c, $(cat "$W/llm")"
  wait_spent $(( s0 + 55 )) "12b cache counts, stream $stream $path"
done
cache_prices null null; wait_policy '"mock/echo": [1000000u, 4000000u]'
s0=$(spent)
ask "$M" mock/echo CACHED >/dev/null; wait_spent $(( s0 + 102 )) "12b the same answer without cache prices: every input token at the input price"
pass "12b cache prices: 55 units with them (chat completions and messages, buffered and streamed), 102 without"

fresh
# 14 · the price changes while a streamed answer is still running (its usage arrives 25 s after it starts):
#      it is charged at the price when it started (3 units), not the new one (24)
s0=$(spent)
( ask "$M" mock/echo SLOW true >"$W/slow" ) &
slow=$!
sleep 2
set_price 10 40; wait_policy '"mock/echo": [10000000u'
wait $slow
for _ in $(seq 1 30); do [[ "$(spent)" != "$s0" ]] && break; sleep 1; done
d=$(( $(spent) - ${s0:-0} ))
set_price 1.00 4.00; wait_policy '"mock/echo": [1000000u'
[[ "$(cat "$W/slow")" == 200 && "$d" == 3 ]] || fail "14 price change during a stream: status $(cat "$W/slow"), charged $d units (want 3)"
pass "14 price changed while a streamed answer ran: charged 3 units, the price when it started"

fresh
# 15 · a stream that turns usage reporting off is still charged for a dollar-capped group (user09, ml-research):
#      agentgateway v1.7.0 turns usage reporting on for every stream, so user01's stream (no dollar cap) reports
#      usage too. Ambit has no rewrite of its own since issue #261.
no_usage() { command curl -s -o "$W/$2" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
  -d "{\"model\":\"$3\",\"stream\":true,\"stream_options\":{\"include_usage\":false},\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}" "$MOCK/chat/completions"; }
s0=$(spent)
cm=$(no_usage "$M" nu-m mock/echo); ca=$(no_usage "$A" nu-a mock/unpriced)
for _ in $(seq 1 30); do [[ "$(spent)" != "$s0" ]] && break; sleep 1; done
d=$(( $(spent) - ${s0:-0} ))
[[ "$cm" == 200 && "$ca" == 200 && "$d" == 3 ]] && grep -q '"usage"' "$W/nu-m" && grep -q '"usage"' "$W/nu-a" ||
  fail "15 include_usage false: user09 $cm charged $d units (want 200, 3, usage in her stream); user01 $ca, usage in hers: $(grep -c '"usage"' "$W/nu-a")"
pass "15 include_usage false: user09's stream reported usage and was charged 3 units; user01's reported usage too"

kubectl -n "$NS" apply -f test/llm/router.yaml >/dev/null
kubectl -n "$NS" wait modelrouters.ambitproject.dev/auto --for=condition=Ready --timeout=120s >/dev/null
fresh   # after the wait above, which can take minutes: the UTC day of checks 16 and 17 is read here
route_ask() { command curl -s -o "$W/$2" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$MOCK/chat/completions"; }
# 16 · a routed answer is charged at the answering model's price (mock-echo: 3 units)
s0=$(spent)
c=$(route_ask "$M" r16 '{"model":"auto","messages":[{"role":"user","content":"python"}]}')
for _ in $(seq 1 30); do [[ "$(spent)" != "$s0" ]] && break; sleep 1; done
d=$(( $(spent) - ${s0:-0} ))
[[ "$c" == 200 && "$d" == 3 ]] && grep -q '"model": *"mock/echo"' "$W/r16" || fail "16 routed answer: status $c, charged $d units (want 3, by mock/echo)"
pass "16 a routed answer (auto → mock-echo) is charged at mock-echo's price (3 units)"
# 17 · a routed stream with include_usage false is charged (agentgateway turns usage on for the routed model too)
s0=$(spent)
c=$(route_ask "$M" r17 '{"model":"auto","stream":true,"stream_options":{"include_usage":false},"messages":[{"role":"user","content":"python"}]}')
for _ in $(seq 1 30); do [[ "$(spent)" != "$s0" ]] && break; sleep 1; done
d=$(( $(spent) - ${s0:-0} ))
[[ "$c" == 200 && "$d" == 3 ]] || fail "17 routed stream without usage: status $c, charged $d (want 3)"
pass "17 a routed stream with include_usage false is charged (3 units)"
at_case_where 19 AT-GHSA-xc9f-qph6-mm88
# 19 · while a dollar cap exists (its route policy has a transformation), a client's x-ambit-route is still removed
#      ("python" routes to the priced mock-echo; the default, mock-unpriced, is refused to the capped group)
c=$(command curl -s -o "$W/r19" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' -H 'x-ambit-route: coding' \
  -d '{"model":"auto","messages":[{"role":"user","content":"python"}]}' "$MOCK/chat/completions")
[[ "$c" == 200 ]] && ! grep -q 'x-ambit-route=' "$W/r19" || fail "19 with a dollar cap, a client's x-ambit-route reached the provider: $(cat "$W/r19")"
pass "19 with a dollar cap active, a client-sent x-ambit-route is still removed (PreRouting)"
kubectl -n "$NS" delete -f test/llm/router.yaml >/dev/null

# 13 · parallel requests started under the cap may all finish (documented); once spend is above it, refused
set_ml '{ group: ml-research, groupDollarsPerDay: "0.00005" }' 'spend_group_ml-research: unit=DAY requests_per_unit=5,'
for i in 1 2 3 4 5 6; do ( c=$(ask "$M" mock/echo); echo "$c" >"$W/par$i" ) & done; wait
ok=$(cat "$W"/par* | grep -c '^200$' || true)
for _ in $(seq 1 30); do [[ "$(spent)" -gt 5 ]] 2>/dev/null && break; sleep 1; done
next=$(ask "$M" mock/echo)
[[ "$ok" -ge 1 && "$(spent)" -gt 5 && "$next" == 429 ]] || fail "13 parallel: $ok answered, spend $(spent), next $next"
pass "13 six parallel requests: $ok finished (spend $(spent) units of 5, the documented overshoot); the next is refused"
kubectl -n "$NS" delete "budgets.$G" ml >/dev/null
# 20 · issue #85: per-minute limits count a request when it arrives (refused ones included), per clock minute (UTC).
#      Each case uses a Budget with only the limits under test; the minute counters in Valkey show which limit acted.
MOCK_LLM=${LLM%/chat/completions}
minute() { echo $(( $(date -u +%s) / 60 * 60 )); }
# new_minute: wait for second 5 of the next minute, so a case neither crosses a minute boundary nor starts at one.
# Observed once on kind (2026-11-10, not explained): a request sent in the first two seconds of a minute was refused
# after the previous minute's limit was reached; started at second 5 it passed in every run.
new_minute() { sleep $(( 65 - $(date -u +%s) % 60 )); }
rpm_used() { valkey_cli GET "ambit-llm_rpm_group_$1_rpm_user_$2_$3" 2>/dev/null | tr -d '\r'; }
# ask_m TOKEN MODEL [NAME]: status of one chat request; headers and body in $W/m-NAME.h and $W/m-NAME
ask_m() { command curl -s -D "$W/m-${3:-x}.h" -o "$W/m-${3:-x}" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $1" \
  -H 'Content-Type: application/json' -d "{\"model\":\"$2\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}" "$MOCK_LLM/chat/completions"; }
retry_after() { awk 'tolower($1)=="retry-after:"{print $2+0}' "$W/m-$1.h"; }
budget_ml() { kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: ml }
spec: { group: ml-research, $1 }
YAML
}
at_case_where 20 AT-LIMIT-01
kubectl -n "$NS" delete "budgets.$G" eng ml --ignore-not-found >/dev/null; flush
budget_ml "userRequestsPerMinute: 3"
wait_rl "$NS" "ambit-llm.rpm_group_ml-research.rpm_user: unit=MINUTE requests_per_unit=3,"
M=$(token user09); A=$(token user01)
# a) sequential: 3 pass, the next 3 are refused, all 6 counted; Retry-After is the rest of the minute
since_rpm=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
new_minute; m=$(minute); codes=""
for i in 1 2 3 4 5 6; do codes+="$(ask_m "$M" mock/echo "a$i") "; done
ra=$(retry_after a4); used=$(rpm_used ml-research user09@example.com "$m"); left=$(( m + 60 - $(date -u +%s) + 1 ))
[[ "$codes" == "200 200 200 429 429 429 " && "$used" == 6 ]] || fail "20a per minute 3: $codes counter $used (want 3 x 200, 3 x 429, 6)"
grep -q '"code":"budget_exceeded"' "$W/m-a4" && grep -q 'per minute, day, week or month' "$W/m-a4" || fail "20a refusal body: $(cat "$W/m-a4")"
(( ra >= 1 && ra <= 60 && ra <= left + 3 )) || fail "20a Retry-After $ra, want 1..60 and at most the $left s left in the minute"
qlim20="SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since_rpm' AND LogAttributes['ambit.limit'] = 'user:requests:minute' AND LogAttributes['ambit.limit_group'] = 'ml-research' AND LogAttributes['jwt.email'] = 'user09@example.com' AND (LogAttributes['http.status'] = '429' OR LogAttributes['http.response.status_code'] = '429')"
wait_for 120 '[[ $(ch "$qlim20") == 3 ]]' || fail "20a the three minute refusals are not recorded exactly once each with limit user:requests:minute and group ml-research: $(ch "$qlim20")"
# b) /v1/models and a person outside the group do not count
command curl -s -o /dev/null -H "Authorization: Bearer $M" "$MOCK_LLM/models"; ask_m "$A" mock/unpriced b >/dev/null
[[ $(rpm_used ml-research user09@example.com "$m") == 6 ]] || fail "20b /v1/models or another group changed user09's minute counter"
echo "PASS 20a-b per minute 3: $codes(counter 6, refusals counted), Retry-After ${ra} s; /v1/models and user01 not counted"
# c) the next minute starts empty
new_minute; [[ $(ask_m "$M" mock/echo c) == 200 ]] || fail "20c the next minute was refused: $(cat "$W/m-c")"
# d) a burst: 6 requests sent at once get exactly 3 answers and 3 refusals (counted when they arrive)
new_minute; m=$(minute)
pids=(); for i in 1 2 3 4 5 6; do ( echo "$(ask_m "$M" mock/echo "d$i")" > "$W/d$i.code" ) & pids+=($!); done; wait "${pids[@]}"
codes=$(cat "$W"/d?.code | sort | uniq -c | tr -s ' ' | tr '\n' ' ')
[[ $(cat "$W"/d?.code | grep -c '^200$') == 3 && $(cat "$W"/d?.code | grep -c '^429$') == 3 && $(rpm_used ml-research user09@example.com "$m") == 6 ]] ||
  fail "20d burst of 6: $codes counter $(rpm_used ml-research user09@example.com "$m") (want 3 x 200, 3 x 429, 6)"
echo "PASS 20c-d the next minute starts empty; a burst of 6 sent at once: $codes"
# e) a group limit is shared: eng gets 4 a minute, user01 and keytest together
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: eng }
spec: { group: eng, groupRequestsPerMinute: 4 }
YAML
wait_rl "$NS" "ambit-llm.rpm_group_eng: unit=MINUTE requests_per_unit=4,"
A=$(token user01); K=$(command curl -s -d grant_type=password -d client_id=ambit-cli-test -d username=keytest -d password=keytest-test-pass \
  "${KEYCLOAK:-http://keycloak.localtest.me:$HOST_PORT}/realms/acme/protocol/openid-connect/token" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
new_minute; codes=""
for t in "$A" "$K" "$A" "$K" "$A" "$K"; do codes+="$(ask_m "$t" mock/unpriced e) "; done
[[ "$codes" == "200 200 200 200 429 429 " ]] || fail "20e group per minute 4, two people: $codes"
kubectl -n "$NS" delete "budgets.$G" eng --ignore-not-found >/dev/null
echo "PASS 20e the group's 4 a minute are shared by two people: $codes"
# f) a daily and a minute limit both used up: the minute limit is checked first (when the request arrives), so its
#    refusal says the rest of the minute; in the next minute the daily limit refuses with the time to midnight UTC
budget_ml "userRequestsPerDay: 1, userRequestsPerMinute: 1"
wait_rl "$NS" "ambit-llm.rpm_group_ml-research.rpm_user: unit=MINUTE requests_per_unit=1,"
wait_rl "$NS" "ambit-llm.group_ml-research.user: unit=DAY requests_per_unit=0,"
hold_for_midnight 300   # two waits for a new minute below (up to 65 s each); f3 must run more than 60 s before midnight, or its Retry-After is the day's end (#427)
new_minute; M=$(token user09); f1=$(ask_m "$M" mock/echo f1); sleep 3; f2=$(ask_m "$M" mock/echo f2); ra=$(retry_after f2)
new_minute; f3=$(ask_m "$M" mock/echo f3); rb=$(retry_after f3)
[[ "$f1/$f2/$f3" == "200/429/429" ]] && (( ra <= 60 && rb > 60 )) ||
  fail "20f day and minute both used up: $f1/$f2/$f3, Retry-After $ra then $rb (want 200/429/429, at most 60, then over 60)"
echo "PASS 20f day and minute limits both used up: Retry-After $ra s (the minute), then $rb s in the next minute (the day)"
# g) the counters are on a volume: a restart keeps the day's count (docs/budgets.md, limits.valkey.persistence). A day
#    limit, so that the end of a minute cannot change the result.
flush; budget_ml "userRequestsPerDay: 1"
wait_rl "$NS" "ambit-llm.group_ml-research.user: unit=DAY requests_per_unit=0,"   # the Budget's 1, minus one (as above)
hold_for_midnight 300
day=$(( $(date -u +%s) / 86400 * 86400 ))
gkey="ambit-llm_group_ml-research_user_user09@example.com_$day"
g1=$(ask_m "$M" mock/echo g1); g2=$(ask_m "$M" mock/echo g2)
[[ "$g1/$g2" == "200/429" ]] || fail "20g day limit 1: $g1/$g2 (want 200/429)"
before=$(valkey_cli GET "$gkey" 2>/dev/null | tr -d '\r')
[[ -n "$before" && "$before" != 0 ]] || fail "20g the day counter in Valkey is '$before' before the restart"
kubectl -n "$NS" rollout restart statefulset/ambit-valkey >/dev/null; kubectl -n "$NS" rollout status statefulset/ambit-valkey --timeout=120s >/dev/null
after=$(valkey_cli GET "$gkey" 2>/dev/null | tr -d '\r')
[[ "$after" == "$before" ]] || fail "20g the day counter after the Valkey restart is '$after', was '$before'"
g3=""; for _ in $(seq 1 20); do g3=$(ask_m "$M" mock/echo g3); [[ "$g3" == 429 ]] && break; sleep 2; done
[[ "$g3" == 429 ]] || fail "20g a call after the Valkey restart with the day limit used up got $g3 (want 429; calls pass until the ratelimit service connects again)"
kubectl -n "$NS" delete "budgets.$G" ml --ignore-not-found >/dev/null
pass "20g a Valkey restart keeps the day's count: $g1, $g2, the counter is $before before and $after after the restart, then $g3"

done_step 8
