#!/usr/bin/env bash
# Step 7 acceptance: evidence (journey A5 "every call User01 made, including denied ones"; A3 usage).
# Gateway access logs -> OpenTelemetry Collector -> ClickHouse (one-year TTL) -> console Audit and Usage.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
NEMO=nvidia/nemotron-3-super-120b-a12b:free
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)"; }
llm_code() { command curl -s -o "$W/llm" -w '%{http_code}' --max-time 120 -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
  -d "{\"model\":\"$2\",\"max_tokens\":8,\"messages\":[{\"role\":\"user\",\"content\":\"Reply with: pong\"}]}" "$LLM"; }
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- clickhouse-client --user ambit --password "$(kubectl -n "$NS" get secret ambit-clickhouse -o jsonpath='{.data.password}' | base64 -d)" -q "$1"; }

ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=180s >/dev/null
kubectl -n "$NS" wait "servers.ambitproject.dev" --all --for=condition=Ready --timeout=300s >/dev/null

# 0 · traffic: user01 (eng) one allowed and one refused tool call, one refused model, one unknown model;
#     user09 one model call
start=$(date -u +%Y-%m-%dT%H:%M:%S)
A=$(token user01); M=$(token user09)
tools "$A"
ok=$(call time_get_current_time '{"timezone":"UTC"}'); refused=$(call time_convert_time '{"source_timezone":"UTC","time":"12:00","target_timezone":"UTC"}')
[[ "$ok" == ok* && "$refused" == error* ]] || fail "0 tool calls: $ok / $refused"
[[ $(llm_code "$A" "$NEMO") == 403 ]] || fail "0 user01 was not refused nemotron"
[[ $(llm_code "$A" step7/no-such-model) == 404 ]] || fail "0 user01's unknown model was not answered 404: $(head -c 200 "$W/llm")"
[[ $(command curl -s -o "$W/models" -w '%{http_code}' -H "Authorization: Bearer $A" "${LLM%/chat/completions}/models") == 200 ]] || fail "0 user01's model list: $(head -c 200 "$W/models")"
[[ $(llm_code ambit_step7step7step7step7step7step7step7step7 mock/unpriced) == 403 ]] || fail "0 an invalid key was not refused: $(head -c 200 "$W/llm")"
user09_llm=$(llm_code "$M" "$NEMO")
pass "0 user01: 1 allowed call, 1 refused tool, 1 refused model, 1 unknown model, 1 model list; 1 invalid key; user09's model call returned $user09_llm"

# 1 · A5: the audit search returns user01's calls, refused ones included, and nobody else's
sign_in keycloak user10 user10-test-pass
# The statuses of user01's model calls answered 403 or 404 since this step started.
refusals() { field '" ".join(sorted({c["status"] for c in d["calls"] if c["route"].endswith("ambit-llm") and c["time"] >= "'"$start"'" and c["status"] in ("403", "404")}))'; }
day=$(date -u +%Y-%m-%d); next=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d tomorrow +%Y-%m-%d)
for _ in $(seq 1 60); do
  [[ $(api GET "/api/audit?email=user01@example.com&from=$day&to=$next") == 200 ]] &&
    [[ $(refusals) == "403 404" && $(field 'len([c for c in d["calls"] if c["tool"]=="convert_time"])') -ge 1 ]] && break
  sleep 2
done
got=$(uv run --no-project python - "$W/api" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
rows = {"%s:%s:%s:%s" % (c["method"] or "llm", c["server"] or c["model"], c["tool"], c["status"])
        for c in d["calls"] if c["method"] in ("tools/call", "")}
print("|".join(sorted(rows)))
PY
)
emails=$(field '",".join(sorted({c["email"] for c in d["calls"]}))')
[[ "$got" == *"tools/call:time:get_current_time:200"* ]] || fail "1 allowed call missing: $got"
[[ "$got" == *"tools/call:time:convert_time:400"* ]] || fail "1 refused tool call missing: $got"
# Issue #87: a model refusal answered by the gateway itself (403 denied, 404 unknown) carries the caller since
# agentgateway v1.7.0, so user01's search finds both. The model name of these rows is still empty (issue #117).
[[ "$(refusals)" == "403 404" ]] || fail "1 user01's refused (403) and unknown (404) model calls are not both in their audit: '$(refusals)'"
# Issue #117: the refused rows name the model asked for, and the model list call is there with its path.
since() { echo '[c for c in d["calls"] if c["time"] >= "'"$start"'"]'; }
[[ $(field "sorted({c['model'] for c in $(since) if c['status'] in ('403', '404') and c['route'].endswith('ambit-llm')})") == "['$NEMO', 'step7/no-such-model']" ]] ||
  fail "1 the refused model rows do not name their models: $(field "[(c['status'], c['model']) for c in $(since) if c['status'] in ('403', '404')]")"
[[ $(field "len([c for c in $(since) if c.get('path') == '/v1/models'])") -ge 1 ]] || fail "1 user01's model list call is not in their audit"
[[ "$emails" == user01@example.com ]] || fail "1 other users' calls in user01's audit: $emails"
reason=$(field '[c["error"] for c in d["calls"] if c["tool"]=="convert_time"][0]')
pass "1 user01's audit: $got; refused tool reason: '$reason'; only user01's calls"

# 1b · issue #117: the request with an invalid key is in the invalid-key search, with no person and only six fields
for _ in $(seq 1 30); do
  [[ $(api GET "/api/audit?invalidKey=true&from=$day&to=$next") == 200 ]] &&
    [[ $(field "len([c for c in $(since) if c['path'] == '/v1/chat/completions' and c['status'] == '403'])") -ge 1 ]] && break; sleep 2
done
row=$(field "[c for c in $(since) if c['path'] == '/v1/chat/completions' and c['status'] == '403'][:1]")
[[ "$row" != "[]" ]] || fail "1b no invalid-key request: $(head -c 300 "$W/api")"
extra=$(field "sorted({k for c in $(since) for k, v in c.items() if v not in ('', 0, None) and k not in ('time', 'route', 'path', 'status', 'error', 'clientAddress', 'identity')})")
[[ "$extra" == "[]" ]] || fail "1b the invalid-key rows carry more fields: $extra"
[[ $(api GET "/api/audit?invalidKey=true&email=user01@example.com") == 400 ]] || fail "1b email and invalidKey together were accepted"
pass "1b invalid-key search: the 403 on /v1/chat/completions, no person, only time, route, path, status, error and client address"

# 1c · A5: a search needs no email; filters, the total and the pages (#480)
[[ $(api GET "/api/audit?from=$day&to=$next&limit=2") == 200 && $(field 'len(d["calls"]) == 2 and d["total"] >= 2 and d["limit"] == 2 and d["limited"]') == True ]] || fail "1c a search without an email must list all calls, 2 to a page: $(head -c 300 "$W/api")"
[[ $(api GET "/api/audit?server=time&tool=convert_time&from=$day&to=$next") == 200 && $(field 'len(d["calls"]) >= 1 and d["total"] == len(d["calls"]) and all(c["server"] == "time" and c["tool"] == "convert_time" for c in d["calls"])') == True ]] || fail "1c the server and tool filters: $(head -c 300 "$W/api")"
[[ $(api GET "/api/audit?model=no-such-model&from=$day&to=$next") == 200 && $(field 'd["calls"] == [] and d["total"] == 0') == True ]] || fail "1c an unknown model must give an empty answer, not an error: $(head -c 300 "$W/api")"
# The pages are of the time server's calls of this run (since $start): all made in step 0, and every one of them is in the
# store by now (step 1 saw the last of them, convert_time), so nothing can be inserted between the two queries. The test's
# own console requests are records too (on another route); with them the pages shifted by one (issue #561).
since=${start}Z; one='d["calls"][i]["time"] + "|" + d["calls"][i]["method"] + "|" + d["calls"][i]["tool"] + "|" + d["calls"][i]["status"]'
[[ $(api GET "/api/audit?server=time&from=$since&to=$next&limit=2&offset=0") == 200 && $(field 'len(d["calls"]) == 2') == True ]] || fail "1c the first page of the time server's calls: $(head -c 300 "$W/api")"
second=$(field "(lambda i: $one)(1)")
[[ $(api GET "/api/audit?server=time&from=$since&to=$next&limit=1&offset=1") == 200 && $(field 'len(d["calls"]) == 1 and d["offset"] == 1') == True && "$(field "(lambda i: $one)(0)")" == "$second" ]] || fail "1c the second page must start at the second call ($second): $(head -c 300 "$W/api")"
[[ $(api GET "/api/audit?outcome=refused&email=user01@example.com&from=$day&to=$next") == 200 && $(field 'len(d["calls"]) >= 1 and all(c["status"] in ("401", "403", "404", "429") or c["error"] or (c.get("refusal") and int(c["status"] or 0) >= 400) for c in d["calls"])') == True ]] || fail "1c the outcome filter: $(head -c 300 "$W/api")"
[[ $(api GET "/api/audit?identity=service-account&from=$day&to=$next") == 200 && $(field 'all(c["identity"] == "service account" for c in d["calls"])') == True ]] || fail "1c the service account filter"
[[ $(api GET "/api/audit?outcome=bogus") == 400 && $(api GET "/api/audit?key=ambit_$(printf 'A%.0s' $(seq 43))") == 400 ]] || fail "1c a bad outcome or a key value was accepted"
pass "1c audit search without an email: all calls in pages with the total, server and tool filters, an unknown model gives no calls, a key value is refused"

at_case_where 1d AT-GHSA-mj8f-242h-54r4 AT-GHSA-7mrw-8675-rpcj
# 1d · session fields of the call record: ambit.session.client (the agent's own session header), ambit.session.mcp (the MCP
#      session) and ambit.request_bytes (Content-Length). The collector stores only the first 16 hex characters of SHA-256 of each
#      session ID; no attribute, key or body of any record holds the raw text. Each model call has its own body length, so the
#      record of each case is found by its ambit.request_bytes.
h16() { printf %s "$1" | shasum -a 256 | cut -c1-16; }
since1d=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
M2=$(token user09); A2=$(token user01)
body() { printf '{"model":"mock/echo","max_tokens":8,"messages":[{"role":"user","content":"ping%s"}]}' "$(printf 'p%.0s' $(seq 1 "$1"))"; }
# model_call PAD [HEADER...]: one mock/echo call of user09 with extra request headers; the body is chunked when CHUNKED is set.
model_call() {
  local pad=$1 hdr=() h; shift
  for h in "$@"; do hdr+=(-H "$h"); done
  if [[ -n "${CHUNKED:-}" ]]; then
    body "$pad" | command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $M2" -H 'Content-Type: application/json' -H 'Transfer-Encoding: chunked' ${hdr[@]+"${hdr[@]}"} -d @- "$LLM"
  else
    command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $M2" -H 'Content-Type: application/json' ${hdr[@]+"${hdr[@]}"} -d "$(body "$pad")" "$LLM"
  fi
}
len() { body "$1" | wc -c | tr -d ' '; }
S1=$(uuidgen | tr A-Z a-z); S2a="first-$(uuidgen | tr A-Z a-z)"; S2b="second-$(uuidgen | tr A-Z a-z)"; S3=$(uuidgen | tr A-Z a-z)
SLONG="long-$(printf 'a%.0s' $(seq 1 8000))"; HDR=x-claude-code-session-id
# pad = 310 + case number: one body length per case
for c in "310 $HDR: $S1" "311" "312 $HDR: abc" "313 $HDR: not a valid id 123" "314 $HDR: $S2a|$HDR: $S2b" "315 $HDR: $SLONG"; do
  pad=${c%% *}; rest=${c#"$pad"}; rest=${rest# }; hs=()
  if [[ -n "$rest" ]]; then IFS='|' read -ra hs <<<"$rest"; fi
  [[ $(model_call "$pad" ${hs[@]+"${hs[@]}"}) == 200 ]] || fail "1d the model call with $pad padding was not answered 200: $(head -c 200 "$W/llm")"
done
CHUNKED=1 model_call 316 "$HDR: $S3" | grep -x 200 >/dev/null || fail "1d the chunked model call was not answered 200: $(head -c 200 "$W/llm")"
# The client program (ambit.session.program): a fixed word that the chart chooses, from the header that carried the detected ID.
#   pad 317 opencode (x-opencode-session-id), 318 opencode (x-session-id), 319 and 320 Codex (session-id, thread-id, with Codex's
#   User-Agent), 321 session-id without Codex's User-Agent (the gateway ignores it: no client session, no program), 322 another
#   x-<name>-session-id (a client session, no program word), 323 the User-Agent of Codex with a Claude Code header (the Claude Code word).
PO1=$(uuidgen | tr A-Z a-z); PO2=$(uuidgen | tr A-Z a-z); PC1=$(uuidgen | tr A-Z a-z); PC2=$(uuidgen | tr A-Z a-z); PC3=$(uuidgen | tr A-Z a-z); PF1=$(uuidgen | tr A-Z a-z); PC4=$(uuidgen | tr A-Z a-z)
CODEX_UA='User-Agent: codex_cli_rs/0.50.0'
for c in "317|x-opencode-session-id: $PO1" "318|x-session-id: $PO2" "319|session-id: $PC1|$CODEX_UA" "320|thread-id: $PC2|$CODEX_UA" "321|session-id: $PC3" "322|x-foo-session-id: $PF1" "323|x-claude-code-session-id: $PC4|$CODEX_UA"; do
  IFS='|' read -ra hs <<<"$c"; pad=${hs[0]}; hs=("${hs[@]:1}")
  [[ $(model_call "$pad" "${hs[@]}") == 200 ]] || fail "1d the model call with $pad padding was not answered 200: $(head -c 200 "$W/llm")"
done
# The MCP session: two calls in one session, one in a second, and a call that carries both an agent header and its MCP session.
S4=$(uuidgen | tr A-Z a-z)
mcp_open "$A2"; MS1=$SID
for _ in 1 2; do [[ $(call time_get_current_time '{"timezone":"UTC"}') == ok* ]] || fail "1d tool call in the first MCP session"; done
mcp_open "$A2"; MS2=$SID
[[ $(call time_get_current_time '{"timezone":"UTC"}') == ok* ]] || fail "1d tool call in the second MCP session"
[[ "$MS1" != "$MS2" ]] || fail "1d the two MCP sessions have one ID"
[[ $(command curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOK" -H "Mcp-Session-Id: $SID" -H "$HDR: $S4" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"time_get_current_time","arguments":{"timezone":"UTC"}}}' "$MCP") == 200 ]] || fail "1d the tool call with an agent header and an MCP session was not answered 200"
# look WHERE: "<records>\t<client session>\t<mcp session>\t<request bytes>" of the records that match, from this step's start.
look() { ch "SELECT count(), any(LogAttributes['ambit.session.client']), any(LogAttributes['ambit.session.mcp']), any(LogAttributes['ambit.request_bytes']) FROM otel.otel_logs WHERE Timestamp >= '$since1d' AND $1"; }
tab=$'\t'
wait_n() { local got=""; for _ in $(seq 1 45); do got=$(ch "SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since1d' AND $1"); [[ "$got" == "$2" ]] && return 0; sleep 2; done; fail "1d $3: $got records, want $2"; }
wait_look() { local want=$2 got=""; for _ in $(seq 1 45); do got=$(look "$1"); [[ "$got" == "$want" ]] && return 0; sleep 2; done; fail "1d $3: got '$got', want '$want'"; }
# Records of the model calls (one each), found by their body length.
wait_look "LogAttributes['ambit.request_bytes'] = '$(len 310)'" "1$tab$(h16 "$S1")$tab$tab$(len 310)" "a client session header becomes the 16-hex hash"
wait_look "LogAttributes['ambit.request_bytes'] = '$(len 311)'" "1$tab$tab$tab$(len 311)" "a call with no session header has no client session (not the hash of an empty text)"
wait_n "LogAttributes['ambit.request_bytes'] = '$(len 311)' AND NOT mapContains(LogAttributes, 'ambit.session.client')" 1 "a call with no session header has no client session (not the hash of an empty text): the attribute must be missing, not empty"
wait_look "LogAttributes['ambit.request_bytes'] = '$(len 312)'" "1$tab$tab$tab$(len 312)" "an ID shorter than 8 characters is ignored by the gateway"
wait_n "LogAttributes['ambit.request_bytes'] = '$(len 312)' AND NOT mapContains(LogAttributes, 'ambit.session.client')" 1 "an ID shorter than 8 characters is ignored by the gateway: the attribute must be missing, not empty"
wait_look "LogAttributes['ambit.request_bytes'] = '$(len 313)'" "1$tab$tab$tab$(len 313)" "an ID with characters other than letters, digits, - and _ is ignored by the gateway"
wait_n "LogAttributes['ambit.request_bytes'] = '$(len 313)' AND NOT mapContains(LogAttributes, 'ambit.session.client')" 1 "an ID with characters other than letters, digits, - and _ is ignored by the gateway: the attribute must be missing, not empty"
wait_look "LogAttributes['ambit.request_bytes'] = '$(len 315)'" "1$tab$(h16 "$SLONG")$tab$tab$(len 315)" "a header of 8005 characters is hashed like any other"
wait_look "LogAttributes['ambit.request_bytes'] = '$(len 314)'" "1$tab$(h16 "$S2a")$tab$tab$(len 314)" "a header sent twice gives the hash of its first value"
wait_look "LogAttributes['ambit.session.client'] = '$(h16 "$S3")'" "1$tab$(h16 "$S3")$tab$tab" "a chunked request has an empty ambit.request_bytes, not 0"
# The program word: only the three fixed words, each from the header that carried the ID; none when there is no client session.
prog() { ch "SELECT any(LogAttributes['ambit.session.client']), any(LogAttributes['ambit.session.program']) FROM otel.otel_logs WHERE Timestamp >= '$since1d' AND LogAttributes['ambit.request_bytes'] = '$(len "$1")'"; }
wait_prog() { local want=$2 got=""; for _ in $(seq 1 45); do got=$(prog "$1"); [[ "$got" == "$want" ]] && return 0; sleep 2; done; fail "1d $3: got '$got', want '$want'"; }
wait_prog 310 "$(h16 "$S1")${tab}claude-code" "x-claude-code-session-id gives the program claude-code"
wait_prog 311 "$tab" "a call with no session header has no program"
wait_prog 312 "$tab" "a session ID that is too short has no program"
wait_prog 313 "$tab" "a session ID with other characters has no program"
wait_prog 317 "$(h16 "$PO1")${tab}opencode" "x-opencode-session-id gives the program opencode"
wait_prog 318 "$(h16 "$PO2")${tab}opencode" "x-session-id gives the program opencode"
wait_prog 319 "$(h16 "$PC1")${tab}codex" "session-id with the User-Agent of Codex gives the program codex"
wait_prog 320 "$(h16 "$PC2")${tab}codex" "thread-id with the User-Agent of Codex gives the program codex"
wait_prog 321 "$tab" "session-id without the User-Agent of Codex is not a session ID, so no program"
wait_prog 322 "$(h16 "$PF1")${tab}" "another x-<name>-session-id is a client session, with no program word"
wait_prog 323 "$(h16 "$PC4")${tab}claude-code" "the program follows the header that carried the ID, not the User-Agent"
n=$(ch "SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since1d' AND LogAttributes['ambit.session.program'] NOT IN ('', 'claude-code', 'opencode', 'codex')")
[[ "$n" == 0 ]] || fail "1d $n record(s) have a program word outside the fixed list"
# MCP: the same hash in one session, another in the next; the call with both IDs stores both.
tool="LogAttributes['gen_ai.tool.name'] = 'get_current_time'"
wait_n "LogAttributes['ambit.session.mcp'] = '$(h16 "$MS1")' AND $tool" 2 "two calls in one MCP session must have the same ambit.session.mcp"
[[ "$(h16 "$MS1")" != "$(h16 "$MS2")" ]] || fail "1d two MCP sessions have one hash"
wait_n "LogAttributes['ambit.session.mcp'] = '$(h16 "$MS2")' AND $tool AND LogAttributes['ambit.session.client'] = ''" 1 "the second MCP session must have its own hash and, with no agent header, no client session"
wait_n "LogAttributes['ambit.session.client'] = '$(h16 "$S4")' AND LogAttributes['ambit.session.mcp'] = '$(h16 "$MS2")' AND $tool" 1 "a call with an agent header and an MCP session must store both hashes"
# No raw session text anywhere in a record of this step: not in the body, a key or a value of any attribute map.
for raw in "$S1" "$S2a" "$S2b" "$S3" "$S4" "$SLONG" "$MS1" "$MS2" "$PO1" "$PO2" "$PC1" "$PC2" "$PC3" "$PC4" "$PF1" "not a valid id 123"; do
  n=$(ch "SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since1d' AND position(concat(toString(Body), toString(ResourceAttributes), toString(ScopeAttributes), toString(LogAttributes), ServiceName, SeverityText, TraceId, SpanId), '$raw') > 0")
  [[ "$n" == 0 ]] || fail "1d the raw session text '${raw:0:40}' is in $n record(s)"
done
# No record is lost: the 4 tool calls and the 6 model calls with a Content-Length are each recorded once (the chunked call was found above).
[[ $(ch "SELECT countIf(LogAttributes['gen_ai.tool.name'] = 'get_current_time') FROM otel.otel_logs WHERE Timestamp >= '$since1d'") -ge 4 ]] || fail "1d records of the tool calls are missing"
[[ $(ch "SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since1d' AND LogAttributes['ambit.request_bytes'] IN ('$(len 310)','$(len 311)','$(len 312)','$(len 313)','$(len 314)','$(len 315)')") == 6 ]] || fail "1d a model call of this step has no record, or more than one"
# The gateway's own log line (its pod log) holds the same 16-hex hashes and none of the raw session text. The line is written when
# the request ends, so the lines of the calls above are there; the gateway keeps no raw ID in a field of its own (mcp.session.id).
gwlog() { kubectl -n "$NS" logs -l gateway.networking.k8s.io/gateway-name=ambit --tail=-1 --max-log-requests=10 2>&1; }
for _ in $(seq 1 20); do gwlog > "$W/gwlog"; grep -qF "ambit.session.mcp=\"$(h16 "$MS2")\"" "$W/gwlog" && grep -qF "ambit.session.client=\"$(h16 "$S4")\"" "$W/gwlog" && break; sleep 2; done
grep -qF "ambit.session.mcp=\"$(h16 "$MS1")\"" "$W/gwlog" && grep -qF "ambit.session.mcp=\"$(h16 "$MS2")\"" "$W/gwlog" && grep -qF "ambit.session.client=\"$(h16 "$S4")\"" "$W/gwlog" ||
  fail "1d the gateway's pod log has not the hashes of the MCP sessions and of the agent header: $(grep -c 'ambit.session' "$W/gwlog") lines with a session field"
for raw in "$S1" "$S2a" "$S2b" "$S3" "$S4" "$SLONG" "$MS1" "$MS2" "$PO1" "$PO2" "$PC1" "$PC2" "$PC3" "$PC4" "$PF1"; do
  n=$(grep -cF -- "$raw" "$W/gwlog" || true); [[ "$n" == 0 ]] || fail "1d the raw session text '${raw:0:12}' is in $n line(s) of the gateway's pod log"
done
[[ -z "$(grep -F 'mcp.session.id=' "$W/gwlog" | grep -F "ambit.session.mcp=" || true)" ]] || fail "1d a line of the gateway's pod log has the raw mcp.session.id field beside the hash"
pass "1d session fields: 16-hex hashes of the client session and of the MCP session (same in one session, different in two, both when both are sent), none for a call without an ID, a short ID or one with other characters; a header sent twice gave the hash of its first value; a chunked request has no ambit.request_bytes; no raw text in any record or in the gateway's pod log, which has the hashes of the two MCP sessions and the agent header"

# 2 · the period filter works; only admins may search
[[ $(api GET "/api/audit?email=user01@example.com&from=2026-03-01&to=2026-04-01") == 200 && $(field 'len(d["calls"])') == 0 ]] || fail "2 March should be empty"
sign_in keycloak user01 user01-test-pass
[[ $(api GET "/api/audit?email=user01@example.com") == 403 ]] || fail "2 a viewer could read the audit log"
pass "2 period filter respected (March: 0 calls); user01 (viewer) gets 403"

# 3 · one-year retention on the table, and only the collector and the console reach ClickHouse
ttl=$(ch "SELECT engine_full FROM system.tables WHERE database='otel' AND name='otel_logs'")
[[ "$ttl" == *"TTL"*"8760"* || "$ttl" == *"TTL"*"toIntervalHour(8760)"* || "$ttl" == *"TTL"*"365"* ]] || fail "3 no one-year TTL: $ttl"
out=$(kubectl -n "$NS" run ch-probe --rm -i --restart=Never --quiet --image="$CURL_IMAGE" --command -- curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://ambit-clickhouse:8123/ping 2>/dev/null || true)
[[ "${out:0:3}" != 200 ]] || fail "3 a random pod reached ClickHouse"
pass "3 otel_logs has TTL $(grep -o 'TTL[^S]*' <<<"$ttl" | cut -c1-60); other pods cannot reach ClickHouse"

# 4 · A3 and requirement 17: LLM requests, tokens and cost per group per day. user09 calls the priced test
#     model twice (once streamed); each answer carries 12 input and 3 output tokens. The check measures the
#     increase from these two requests, not totals that earlier requests could already fill.
sign_in keycloak user10 user10-test-pass
mr='[u for u in d["usage"] if u["group"]=="ml-research"]'
totals() { [[ $(api GET /api/usage) == 200 ]] && field "f\"{sum(u['inputTokens'] for u in $mr)} {sum(u['outputTokens'] for u in $mr)} {sum(u.get('cost') or 0 for u in $mr):.9f}\""; }
read -r in0 out0 cost0 <<<"$(totals)"
for s in false true; do
  code=$(command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
    -d "{\"model\":\"mock/echo\",\"stream\":$s,\"messages\":[{\"role\":\"user\",\"content\":\"ping\"}]}" http://llm.localtest.me:$HOST_PORT/v1/chat/completions)
  [[ "$code" == 200 ]] || fail "4 mock model call (stream $s) answered $code: $(head -c 200 "$W/llm")"
done
for _ in $(seq 1 30); do
  read -r in1 out1 cost1 <<<"$(totals)"
  (( in1 - in0 >= 24 && out1 - out0 >= 6 )) && break; sleep 2
done
(( in1 - in0 >= 24 && out1 - out0 >= 6 )) || fail "4 usage did not grow by both answers' tokens: input $in0 -> $in1, output $out0 -> $out1"
uv run --no-project python -c "import sys; sys.exit(0 if float(sys.argv[2]) - float(sys.argv[1]) >= 0.000048 - 1e-12 else 1)" "$cost0" "$cost1" || fail "4 cost did not grow by the priced answers: $cost0 -> $cost1"
pass "4 usage: two answers (one streamed) added $((in1 - in0)) input and $((out1 - out0)) output tokens and \$$(uv run --no-project python -c "import sys; print(f'{float(sys.argv[2]) - float(sys.argv[1]):.6f}')" "$cost0" "$cost1") to ml-research's cost"

# 5 · issue #89: access snapshots. The controller records the AccessRules in force with the published rules version;
#     a new AccessRule is recorded once its rules are active. Format of a row: "<rulesVersion> <mode> <rules> <has step7-snapshot>"
snap() { ch "SELECT concat(LogAttributes['ambit.rulesVersion'], ' ', LogAttributes['ambit.snapshot.accessMode'], ' ', toString(length(JSONExtractArrayRaw(Body))), ' ', toString(position(Body, '\"step7-snapshot\"') > 0)) FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = 'access-snapshot' ORDER BY Timestamp DESC LIMIT 1"; }
published() { kubectl -n "$NS" get configmap ambit-access-mode -o jsonpath='{.data.rulesVersion} {.data.mode}'; }
nrules() { kubectl -n "$NS" get accessrules -o name | wc -l | tr -d ' '; }
for _ in $(seq 1 30); do [[ "$(snap)" == "$(published) $(nrules) 0" ]] && break; sleep 2; done
[[ "$(snap)" == "$(published) $(nrules) 0" ]] || fail "5 newest access snapshot '$(snap)' is not the rules in force '$(published) $(nrules) 0'"
before=$(published)
kubectl -n "$NS" apply -f - >/dev/null <<'YAML'
apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata: { name: step7-snapshot }
spec:
  groups: [step7-snapshot]
  servers: [{ name: time, tools: [get_current_time] }]
YAML
for _ in $(seq 1 60); do [[ "$(published)" != "$before" && "$(snap)" == "$(published) $(nrules) 1" ]] && break; sleep 2; done
[[ "$(snap)" == "$(published) $(nrules) 1" && "$(published)" != "$before" ]] || fail "5 a new AccessRule wrote no snapshot: '$(snap)', published '$(published)' (before '$before')"
after=$(snap)
kubectl -n "$NS" delete accessrule step7-snapshot --wait >/dev/null
for _ in $(seq 1 60); do [[ "$(published)" == "$before" ]] && break; sleep 2; done
pass "5 access snapshots: the rules in force ($before) were recorded; a new AccessRule wrote '$after'"
done_step 7
