#!/usr/bin/env bash
# The MCP traffic that test/upgrade.sh keeps running during an upgrade (issue 1229). Source it; it needs token (test/lib.sh),
# curl, python3 and uuidgen. A session is opened with initialize and notifications/initialized; each round then sends tools/list
# and one tool call in it. An answer is good only when it is a complete JSON-RPC result for that request id (as
# test/contracts.sh reads answers). Every request carries its own session-ID header (the one that agents send; the gateway logs
# it as ambit.session.client, the first 16 characters of its SHA-256): the audit check finds the record of each answer by it.

# traffic_body METHOD ID: the request body. ID has 9 digits, so each method has one body length (ambit.request_bytes), by
# which the audit check counts the requests that did not answer 200.
traffic_body() {
  case $1 in
    initialize) printf '{"jsonrpc":"2.0","id":%s,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"upgrade-traffic-for-the-audit-check","version":"1"}}}' "$2" ;;
    tools/list) printf '{"jsonrpc":"2.0","id":%s,"method":"tools/list"}' "$2" ;;
    tools/call) printf '{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":"time_get_current_time","arguments":{"timezone":"UTC"}}}' "$2" ;;
  esac
}
traffic_body_lengths() { local m out=""; for m in initialize tools/list tools/call; do local b; b=$(traffic_body "$m" 100000000); out+="${out:+,}'${#b}'"; done; echo "$out"; }

# traffic_kind METHOD ID HTTP BODYFILE: prints ok, no-answer, http-<status>, rpc-error or wrong-result (no result for this id, a
# cut-off body, a tool list without a tool of each server of test/mcp/objects.yaml, or a tool call that says isError).
traffic_kind() {
  case $3 in
    200) ;;
    000) echo no-answer; return ;;
    *) echo "http-$3"; return ;;
  esac
  python3 - "$1" "$2" "$4" <<'PY'
import json, sys
method, want, path = sys.argv[1], int(sys.argv[2]), sys.argv[3]
try:
    text = open(path, encoding="utf-8", errors="replace").read()
except OSError:
    text = ""
# A plain JSON body, or server-sent events with one message per data line.
docs = [line[5:].strip() for line in text.splitlines() if line.startswith("data:")] or [text]
kind = "wrong-result"
for doc in docs:
    try:
        msg = json.loads(doc)
    except ValueError:
        continue
    if not isinstance(msg, dict) or msg.get("jsonrpc") != "2.0" or msg.get("id") != want:
        continue
    result = msg.get("result")
    tools = result.get("tools") if isinstance(result, dict) else None
    names = {t.get("name") for t in tools if isinstance(t, dict)} if isinstance(tools, list) else set()
    if "error" in msg:
        kind = "rpc-error"
    elif isinstance(result, dict) and (
            (method == "initialize" and result.get("protocolVersion"))
            or (method == "tools/list" and {"time_get_current_time", "everything_echo"} <= names)
            or (method == "tools/call" and result.get("content") and not result.get("isError"))):
        kind = "ok"
    break
print(kind)
PY
}

# _traffic_post BODY: one request in the session of _sid (none when empty). Sets _code (000: no whole answer) and _sess.
_traffic_post() {
  _sess=$(uuidgen | tr '[:upper:]' '[:lower:]'); : > "$_dir/h"; : > "$_dir/b"
  _code=$(command curl -s -D "$_dir/h" -o "$_dir/b" -w '%{http_code}' --max-time 10 -H "Authorization: Bearer $_tok" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "x-claude-code-session-id: $_sess" \
    ${_sid:+-H "Mcp-Session-Id: $_sid"} -d "$1" "$_url") || _code=000
}

# _traffic_request METHOD: sends it, counts the answer, and opens or drops the session.
_traffic_request() {
  local kind new="" began
  began=$(date -u +%s)
  _id=$((_id + 1)); _traffic_post "$(traffic_body "$1" "$_id")"
  kind=$(traffic_kind "$1" "$_id" "$_code" "$_dir/b")
  if [[ "$1" == initialize && "$kind" == ok ]]; then
    new=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$_dir/h" | tr -d '\r')
    [[ -n "$new" ]] || kind=wrong-result
  fi
  [[ "$_code" != 200 ]] || printf %s "$_sess" | shasum -a 256 | cut -c1-16 >> "$_dir/sent"
  if [[ "$kind" == ok ]]; then
    _good=$((_good + 1))
    (( SECONDS - _last <= _gap )) || _gap=$((SECONDS - _last))
    _last=$SECONDS
  else
    _bad=$((_bad + 1)); echo "$(date -u +%s) $kind $began" >> "$_dir/bad"
    # The answer says that the session is gone, whatever its status: the next round opens a new one.
    if [[ -n "$_sid" ]] && grep -qiE 'session (id )?(not found|expired|terminated)|unknown session' "$_dir/b"; then _sid=""; _reopened=$((_reopened + 1)); fi
  fi
  if [[ -n "$new" ]]; then
    _sid=$new; _traffic_post '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  fi
}

# traffic_loop DIR URL USER: sends until the file DIR/stop exists. A session is also opened again after three rounds in a row
# with a failure (a stdio server can lose it without saying so). Writes DIR/bad ("<unix time of the answer> <kind> <unix time
# of the request>" for each failed request),
# DIR/sent (the session-ID hash of each request that answered HTTP 200, good or not) and, at the end, DIR/traffic:
# "<good answers> <failed> <sessions opened again> <longest time without a good answer, s>".
traffic_loop() {
  local _dir=$1 _url=$2 _user=$3 _tok _sid="" _id=100000000 _good=0 _bad=0 _reopened=0 _gap=0 _last=$SECONDS _code _sess renewed=$SECONDS new before rounds=0
  : > "$_dir/bad"; : > "$_dir/sent"
  _tok=$(token "$_user") || _tok=
  while [[ ! -f "$_dir/stop" ]]; do
    # A token that cannot be renewed stays: the requests then fail with 401 and are counted, the traffic does not end.
    (( SECONDS - renewed > 60 )) && { new=$(token "$_user") && _tok=$new; renewed=$SECONDS; }
    before=$_bad
    [[ -n "$_sid" ]] || _traffic_request initialize
    if [[ -n "$_sid" ]]; then
      _traffic_request tools/list
      [[ -z "$_sid" ]] || _traffic_request tools/call
    fi
    if (( _bad > before )) && [[ -n "$_sid" ]]; then rounds=$((rounds + 1)); else rounds=0; fi
    if (( rounds >= 3 )); then _sid=""; _reopened=$((_reopened + 1)); rounds=0; fi
    sleep "${TRAFFIC_PAUSE:-0.3}"
  done
  (( SECONDS - _last <= _gap )) || _gap=$((SECONDS - _last))
  echo "$_good $_bad $_reopened $_gap" > "$_dir/traffic"
}
