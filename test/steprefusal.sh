#!/usr/bin/env bash
# Refusal reasons (#564): every refused request is recorded with why. The gateway writes ambit.refusal (a code), a Budget
# 429 writes ambit.limit and ambit.limit_group, and a request with a key that is not valid writes ambit.key_prefix; Audit
# reads them back (GET /api/audit: refusal, limit, limitGroup, keyPrefix, keyAgent). Needs evidence.enabled and limits.enabled
# (test/keycloak/values-sso.yaml). Run after `make install`.
#   AMBIT_E2E_CURL_HOME  a directory with a .curlrc, for a cluster whose ports are not the default 8080 (see the kind config)
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
CONNECT=${AMBIT_E2E_CONNECT:-127.0.0.1:$HOST_PORT}
field() { uv run --no-project python -c "import json,sys;d=json.load(open(sys.argv[1]));print($1)" "$W/api"; }
ag() { local c; for _ in $(seq 1 15); do c=$(api "$@"); [[ "$c" == 503 ]] || break; sleep 2; done; echo "$c"; }
START=$(date -u -v-5S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '5 seconds ago' +%Y-%m-%dT%H:%M:%SZ)
NEXT=$(date -u -v+2d +%Y-%m-%d 2>/dev/null || date -u -d '+2 days' +%Y-%m-%d)
AGENTS=(); KEYIDS=()
cleanup() {
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "budgets.$G" refusal-eng refusal-ml --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "accessrules.$G" refusal-everyone-mock --ignore-not-found >/dev/null 2>&1 || true
  local pw; pw=$(admin_pw 2>/dev/null) || true
  if sign_in local admin@ambit.local "$pw" >/dev/null 2>&1; then
    for n in ${AGENTS[@]+"${AGENTS[@]}"}; do api DELETE "/api/agents/$n" >/dev/null 2>&1 || true; done
    for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/admin/keys/$id" >/dev/null 2>&1 || true; done
  fi
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT

# ask MODEL [curl args]: one chat request; prints the HTTP status, the body is in $W/llm and the headers in $W/h
ask() {
  local m=$1; shift
  command curl -s -D "$W/h" -o "$W/llm" -w '%{http_code}' --max-time 60 -X POST "$LLM" -H 'Content-Type: application/json' "$@" \
    -d "{\"model\":\"$m\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}"
}
# calls QUERY: the Audit API as the signed-in admin, for the calls since this script began; body in $W/api
calls() { api GET "/api/audit?$1&from=$START&to=$NEXT&limit=200&protocol=false"; }
# has_calls QUERY COUNT PYTHON-CONDITION: exactly COUNT Audit calls of the query match (c is the call); each request has one row
has_calls() { [[ $(calls "$1") == 200 && $(field "sum(1 for c in d['calls'] if $3)") == "$2" ]]; }
has_call() { has_calls "$1" 1 "$2"; }
as_admin() { sign_in local admin@ambit.local "$PW" || fail "admin sign-in"; }

ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null && mcp_ready "$NS"
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: refusal-everyone-mock }
spec: { allSignedIn: true, models: [mock-echo] }
YAML
kubectl -n "$NS" rollout status deploy/ambit-ratelimit deploy/ambit-valkey --timeout=180s >/dev/null
PW=$(admin_pw)
as_admin
[[ $(api POST /api/test/keys/reset-limits '{}') == 204 ]] || fail "0 reset-limits hook: $(cat "$W/api")"
A=$(token user01); M=$(token user09)   # user01: group eng; user09: group ml-research

at_case_where 1 AT-AUDIT-02
# 1 · no key and no token: no-credentials
[[ $(ask mock/echo) == 403 ]] || fail "1 a request with no credentials: $(head -c 300 "$W/llm")"
as_admin
wait_for 120 'has_call "refusal=no-credentials" "True"' || fail "1 no record with refusal=no-credentials: $(head -c 600 "$W/api")"
[[ $(field 'sum(1 for c in d["calls"] if c["refusal"]=="no-credentials" and c["status"]=="403")') -ge 1 ]] || fail "1 the record: $(head -c 600 "$W/api")"
pass "1 a request with no key and no token: 403, recorded as no-credentials"

at_case_where 2 AT-AUDIT-02
# 2 · a key that is not valid: invalid-key, and the record keeps the first 10 characters of the key, never more
RND=$(openssl rand -hex 22); FAKE="ambit_${RND:0:43}"; PFX=${FAKE:0:10}   # 49 characters, as a real key
[[ $(ask mock/echo -H "x-api-key: $FAKE") =~ ^40[13]$ ]] || fail "2 a made-up key: $(head -c 300 "$W/llm")"
as_admin
wait_for 120 'has_call "refusal=invalid-key" "c.get(\"keyPrefix\")==\"$PFX\" and c[\"identity\"]==\"invalid key\" and not c.get(\"email\")"' ||
  fail "2 no invalid-key record with the prefix $PFX: $(head -c 800 "$W/api")"
! grep -q "${FAKE:10}" "$W/api" || fail "2 the rest of the key is in the Audit answer"
# the same record, by its reason alone, through the filter; and the CSV carries the new columns
[[ $(calls "refusal=any") == 200 && $(field 'sum(1 for c in d["calls"] if not c.get("refusal"))') == 0 ]] || fail "2 refusal=any lists a call with no reason"
pass "2 a made-up key: refused, recorded as invalid-key with key_prefix $PFX (and none of the rest of the key)"
# 2b · #940: the reason is chosen by the host name that the Gateway looked the route up with (destination.hostname: lower case, no port), not by the
# spelling of the Host header: the same host in capital letters and with its port gets the same reason and the same record. If agentgateway did not set
# the name, the expression would not know the host and the call would have no reason ("denied" is not counted: the check wants invalid-key).
RND2=$(openssl rand -hex 22); FAKE2="ambit_${RND2:0:43}"; PFX2=${FAKE2:0:10}
[[ $(ask mock/echo -H "Host: LLM.LocalTest.ME:$HOST_PORT" -H "x-api-key: $FAKE2") =~ ^40[13]$ ]] || fail "2b a made-up key to the host in capital letters and with its port: $(head -c 300 "$W/llm")"
as_admin
wait_for 120 'has_call "refusal=invalid-key" "c.get(\"keyPrefix\")==\"$PFX2\""' || fail "2b no invalid-key record for the host written in capital letters with its port (destination.hostname is not set, or is not normalized?): $(head -c 800 "$W/api")"
pass "2b the same host written in capital letters and with its port: the same reason (invalid-key) and record"

# 3 · an access rule is missing: no-rule, for a JWT and for a key (the gateway removes the key headers after it checks the key)
at_case_where 3 AT-SCOPE-01
[[ $(ask "nvidia/nemotron-3-super-120b-a12b:free" -H "Authorization: Bearer $A") == 403 ]] || fail "3 user01 with a token asks a model of ml-research only: $(head -c 300 "$W/llm")"
sign_in keycloak user01 user01-test-pass || fail "3 user01 sign-in"
mkkey refusal-key llm; K1=$KEY; K1ID=$KID
wait_for 90 '[[ $(ask mock/echo -H "Authorization: Bearer $K1") == 200 ]]' || fail "3 the new key is not accepted: $(head -c 300 "$W/llm")"
[[ $(ask "nvidia/nemotron-3-super-120b-a12b:free" -H "x-api-key: $K1") == 403 ]] || fail "3 user01's key asks a model of ml-research only: $(head -c 300 "$W/llm")"
as_admin
wait_for 120 'has_call "refusal=no-rule&email=user01@example.com" "c[\"identity\"]==\"jwt\"" && has_call "refusal=no-rule&key=$K1ID" "c[\"identity\"]==\"key\""' ||
  fail "3 no-rule records (jwt, key): $(head -c 800 "$W/api")"
wait_for 120 'has_calls "refusal=no-rule&email=user01@example.com&outcome=refused" 2 "True"' || fail "3 the two no-rule calls (token, key) are not each counted once as refused: $(head -c 800 "$W/api")"
pass "3 user01 asks a model no rule gives her: 403, no-rule for her token and for her key (a valid key is never logged as no-credentials)"

# 4 · an unpriced model under a dollar limit: unpriced-model (user09's group has a dollar Budget; user01's has none)
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: refusal-ml }
spec: { group: ml-research, groupDollarsPerDay: "100" }
YAML
kubectl -n "$NS" wait "budgets.$G" refusal-ml --for=condition=Ready --timeout=60s >/dev/null || fail "4 budget not enforced"
wait_for 120 '[[ $(ask mock/unpriced -H "Authorization: Bearer $M") == 403 ]]' || fail "4 an unpriced model under a dollar limit is not refused: $(head -c 300 "$W/llm")"
[[ $(ask mock/unpriced -H "Authorization: Bearer $A") == 200 ]] || fail "4 user01 (no dollar limit) is refused the unpriced model: $(head -c 300 "$W/llm")"
as_admin
wait_for 120 'has_call "refusal=unpriced-model&email=user09@example.com" "c[\"model\"]==\"mock/unpriced\""' || fail "4 no unpriced-model record: $(head -c 800 "$W/api")"
pass "4 an unpriced model under a dollar limit: 403, recorded as unpriced-model; the group with no dollar limit is served"

# 5 · a Budget 429 says which limit: a request limit of the person (eng: 2 a day)
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: refusal-eng }
spec: { group: eng, userRequestsPerDay: 2, groupRequestsPerDay: 1000 }
YAML
kubectl -n "$NS" wait "budgets.$G" refusal-eng --for=condition=Ready --timeout=60s >/dev/null || fail "5 budget not enforced"
wait_rl "$NS" "ambit-llm.group_eng.user: unit=DAY requests_per_unit=1,"
valkey_sh "valkey-cli --scan --pattern 'ambit-llm*' | xargs -r valkey-cli del" >/dev/null 2>&1 || true
hold_for_midnight 120
c1=$(ask mock/echo -H "Authorization: Bearer $A"); sleep 2; c2=$(ask mock/echo -H "Authorization: Bearer $A"); sleep 2; c3=$(ask mock/echo -H "Authorization: Bearer $A")
[[ "$c1" == 200 && "$c2" == 200 && "$c3" == 429 ]] || fail "5 user01's three requests: $c1 $c2 $c3 (want 200 200 429)"
as_admin
wait_for 120 'has_call "email=user01@example.com&outcome=refused" "c[\"status\"]==\"429\" and c.get(\"limit\")==\"user:requests:day\" and c.get(\"limitGroup\")==\"eng\""' ||
  fail "5 the 429 does not say which limit: $(head -c 1200 "$W/api")"
[[ $(field 'sum(1 for c in d["calls"] if c["status"]=="200" and c.get("limit"))') == 0 ]] || fail "5 a served call has a limit"
pass "5 user01's third request of the day: 429, recorded with limit user:requests:day and group eng; served calls have none"

# 6 · the agent of a deleted key (G5): a stop deletes the agent's keys; a call with one is an invalid key, named by its prefix
sign_in keycloak user09 user09-test-pass || fail "6 user09 sign-in"
c=$(ag POST /api/agents '{"displayName":"refusal bot","scope":["time"]}'); [[ "$c" == 201 ]] || fail "6 create agent: HTTP $c $(cat "$W/api")"
AGENT=$(field 'd["name"]'); AGENTS+=("$AGENT")
c=$(ag POST "/api/agents/$AGENT/keys" '{"name":"probe","days":30,"sourceRanges":[]}'); [[ "$c" == 201 ]] || fail "6 agent key: HTTP $c $(cat "$W/api")"
AK=$(field 'd["key"]'); AKID=$(field 'd["view"]["id"]'); KEYIDS+=("$AKID"); APFX=${AK:0:10}
init() { command curl -s -o "$W/init" -w '%{http_code}' -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"steprefusal","version":"1"}}}' "$MCP"; }
wait_for 90 '[[ $(init "$AK") == 200 ]]' || fail "6 the agent's key is not accepted: $(cat "$W/init")"
[[ $(ag POST "/api/agents/$AGENT/stop" '{}') == 202 ]] || fail "6 stop: $(cat "$W/api")"
wait_for 180 '[[ $(ag GET "/api/agents/$AGENT") == 200 && $(field "d[\"state\"]") == stopped ]]' || fail "6 the agent is not stopped: $(cat "$W/api")"
# The stop deleted the key; one call with it is an invalid key (one record below).
[[ $(init "$AK") =~ ^40[13]$ ]] || fail "6 a stopped agent's key still works"
as_admin
wait_for 120 'has_call "refusal=invalid-key" "c.get(\"keyPrefix\")==\"$APFX\" and c.get(\"keyAgent\")==\"$AGENT\" and not c.get(\"agent\")"' ||
  fail "6 no record of the deleted key names the agent $AGENT (prefix $APFX): $(head -c 1000 "$W/api")"
pass "6 after the stop deleted its key, a call with it is an invalid key (prefix $APFX), and Audit names the agent $AGENT (ambit.agent stays empty)"

# 7 · an agent key whose scope does not list the tool: agent-scope (MCP: the answer is a JSON-RPC error, not a 401)
at_case_where 7 AT-SCOPE-02
sign_in keycloak user09 user09-test-pass || fail "7 user09 sign-in"   # user09 (ml-research) may use every tool: the scope is what takes tools away
c=$(ag POST /api/agents '{"displayName":"scope bot","scope":["time/get_current_time"]}'); [[ "$c" == 201 ]] || fail "7 create agent: HTTP $c"
SAGENT=$(field 'd["name"]'); AGENTS+=("$SAGENT")
c=$(ag POST "/api/agents/$SAGENT/keys" '{"name":"scope","days":30,"sourceRanges":[]}'); [[ "$c" == 201 ]] || fail "7 agent key: HTTP $c"
SK=$(field 'd["key"]'); KEYIDS+=("$(field 'd["view"]["id"]')")
wait_for 90 'try_tools "$SK"; [[ "$TOOLS" == "time_get_current_time" ]]' || fail "7 the agent sees: $TOOLS"
tools "$SK"
r=$(call time_convert_time '{"source_timezone":"UTC","time":"12:00","target_timezone":"Asia/Seoul"}'); [[ "$r" == error* ]] || fail "7 a tool outside the scope was served: $r"
as_admin
wait_for 120 'has_call "refusal=agent-scope&agent=$SAGENT" "c.get(\"tool\")==\"time_convert_time\" or c.get(\"tool\")==\"convert_time\""' || fail "7 no agent-scope record: $(head -c 1000 "$W/api")"
# the reason and a failed answer make it a refusal in Audit (outcome=refused): an MCP refusal is an error inside a 200
wait_for 120 'has_call "refusal=agent-scope&agent=$SAGENT&outcome=refused" "True"' || fail "7 the agent-scope call is not counted as refused: $(head -c 1000 "$W/api")"
pass "7 a tool outside the agent's scope: refused, recorded as agent-scope"

# 8 · the call of an allowed tool is not a refusal
r=$(call time_get_current_time '{"timezone":"UTC"}'); [[ "$r" == ok* ]] || fail "8 the allowed tool: $r"
as_admin
wait_for 120 'has_call "agent=$SAGENT&outcome=allowed" "c.get(\"tool\") and not c.get(\"refusal\")"' || fail "8 the allowed call is not recorded as allowed with no reason: $(head -c 1000 "$W/api")"
pass "8 the allowed tool call has no refusal reason"

# 9 · a key used from an address outside its source ranges: source-range (a valid key; the gateway answers 403)
at_case_where 9 AT-SCOPE-02
sign_in keycloak user09 user09-test-pass || fail "9 user09 sign-in"
c=$(ag POST "/api/agents/$SAGENT/keys" '{"name":"range","days":30,"sourceRanges":["192.0.2.0/24"]}'); [[ "$c" == 201 ]] || fail "9 key with a source range: HTTP $c"
RK=$(field 'd["key"]'); KEYIDS+=("$(field 'd["view"]["id"]')")
code() { command curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $RK" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"steprefusal","version":"1"}}}' "$MCP"; }
wait_for 90 '[[ $(code) == 403 ]]' || fail "9 a key used outside its source range is not refused: HTTP $(code)"
as_admin
wait_for 120 'has_call "refusal=source-range&agent=$SAGENT" "True"' || fail "9 no source-range record: $(head -c 1000 "$W/api")"
pass "9 a key used from outside its source ranges: 403, recorded as source-range"

# 10 · unknown MCP names (#949): an unknown server (the chart's response transformation) and an unknown tool of an
#      allowed server (the guard defers it to the access check with unknownTool=1) are refused with the denied-tool
#      answer and recorded as unknown-name, in the Audit API with their server and tool fields and counted as refused.
#      A denied tool on a configured server stays no-rule and names its server and tool. A changed tool on a server
#      user09 may not use is deferred by the guard with unknownTool=rule (#1088): it gets the same answer and is
#      recorded as no-rule for the real tool, not unknown-name.
kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" rollout status deploy/crm --timeout=180s >/dev/null
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null ||
  fail "10 the crm fixture is not pinned: $(kubectl -n "$NS" get "servers.$G" crm -o yaml)"
set_crm_description() { # the crm fixture's test-only admin endpoint, through a port-forward
  kubectl -n "$NS" port-forward deploy/crm 18091:8080 >/dev/null 2>&1 & local pf=$!
  for _ in $(seq 1 20); do command curl -s -o /dev/null localhost:18091/mcp 2>/dev/null && break; sleep 0.5; done
  command curl -s -o /dev/null -w '%{http_code}' -X POST --data "$1" localhost:18091/admin/description
  kill $pf 2>/dev/null || true
}
[[ $(set_crm_description "Look up a customer by id. Changed for the refusal check.") == 204 ]] || fail "10 could not change the crm description"
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned=false --timeout=120s >/dev/null ||
  fail "10 the changed crm tool was not flagged: $(kubectl -n "$NS" get "servers.$G" crm -o yaml)"
tools "$A"
r=$(call nosuchserver_x '{}'); [[ "$r" == "error unknown resource" ]] || fail "10 an unknown server is not answered 'error unknown resource': $r"
r=$(call time_convert_time '{"source_timezone":"UTC","time":"12:00","target_timezone":"UTC"}')
[[ "$r" == "error unknown resource" ]] || fail "10 a denied tool is not answered 'error unknown resource': $r"
tools "$M"
r=$(call time_nosuch '{}'); [[ "$r" == "error unknown resource" ]] || fail "10 an unknown tool of an allowed server is not answered 'error unknown resource': $r"
r=$(call crm_get_customer '{"id":"42"}')
[[ "$r" == "error unknown resource" ]] || fail "10 a changed tool of a server the person may not use is not answered 'error unknown resource': $r"
as_admin
wait_for 120 'has_call "refusal=unknown-name&email=user01@example.com&outcome=refused" "c.get(\"status\")==\"400\" and not c.get(\"server\") and not c.get(\"tool\")"' ||
  fail "10 no unknown-name refused record of the unknown server (HTTP 400, empty server and tool): $(head -c 1000 "$W/api")"
wait_for 120 'has_call "refusal=unknown-name&email=user09@example.com&outcome=refused" "c.get(\"status\")==\"400\" and c.get(\"server\")==\"time\" and c.get(\"tool\")==\"nosuch\""' ||
  fail "10 no unknown-name refused record of the unknown tool (server time, tool nosuch): $(head -c 1000 "$W/api")"
wait_for 120 'has_call "refusal=no-rule&email=user01@example.com&outcome=refused" "c.get(\"status\")==\"400\" and c.get(\"server\")==\"time\" and c.get(\"tool\")==\"convert_time\""' ||
  fail "10 no no-rule refused record of the denied tool (server time, tool convert_time): $(head -c 1000 "$W/api")"
wait_for 120 'has_call "refusal=no-rule&email=user09@example.com&outcome=refused" "c.get(\"status\")==\"400\" and c.get(\"server\")==\"crm\" and c.get(\"tool\")==\"get_customer\""' ||
  fail "10 no no-rule refused record of the deferred pin failure (server crm, tool get_customer): $(head -c 1000 "$W/api")"
pass "10 an unknown server and an unknown tool of an allowed server: refused as 'unknown resource', recorded as unknown-name with empty server/tool and time/nosuch; the denied tool stays no-rule with time/convert_time; the changed tool of a server user09 may not use is also refused as 'unknown resource' and recorded as no-rule with crm/get_customer"

# 11 · one MCP version and no event stream (docs/mcp-gateway.md, "MCP versions"): the gateway's own answers carry their reason
c=$(command curl -s -o /dev/null -w '%{http_code}' --max-time 10 -H "Authorization: Bearer $A" -H 'Accept: text/event-stream' "$MCP")
[[ "$c" == 405 ]] || fail "11 a GET on the MCP path: HTTP $c, want 405"
c=$(command curl -s -o "$W/v" -w '%{http_code}' -H "Authorization: Bearer $A" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2026-07-28' -d '{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{}}' "$MCP")
[[ "$c" == 400 ]] && grep -q -- '-32022' "$W/v" || fail "11 the newest version: HTTP $c, want 400 -32022: $(head -c 300 "$W/v")"
as_admin
wait_for 120 'has_call "refusal=event-stream&email=user01@example.com&outcome=refused" "c.get(\"status\")==\"405\""' || fail "11 no event-stream record: $(head -c 1000 "$W/api")"
wait_for 120 'has_call "refusal=mcp-version&email=user01@example.com&outcome=refused" "c.get(\"status\")==\"400\""' || fail "11 no mcp-version record: $(head -c 1000 "$W/api")"
pass "11 a GET and a request in the newest version are refused and recorded as event-stream and mcp-version, with the caller"

done_step refusal
