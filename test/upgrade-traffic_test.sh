#!/usr/bin/env bash
# Test of test/upgrade-traffic.sh (issue 1229): which recorded answers count as good, and what the loop counts and writes. A fake
# curl in PATH answers from a list; nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
source test/upgrade-traffic.sh
fails=0
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
check() { [[ "$2" == "$3" ]] || { echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); }; }

kind() { # label want method id status body
  printf %s "$6" > "$W/body"; check "$1" "$(traffic_kind "$3" "$4" "$5" "$W/body")" "$2"
}
list='{"jsonrpc":"2.0","id":7,"result":{"tools":[{"name":"time_get_current_time"},{"name":"everything_echo"}]}}'
kind "plain JSON" ok tools/list 7 200 "$list"
kind "server-sent events" ok tools/list 7 200 "$(printf 'event: message\ndata: %s\n\n' "$list")"
kind "a notification before the result" ok tools/list 7 200 "$(printf 'data: {"jsonrpc":"2.0","method":"notifications/message"}\n\ndata: %s\n' "$list")"
kind "initialize" ok initialize 7 200 '{"jsonrpc":"2.0","id":7,"result":{"protocolVersion":"2025-11-25"}}'
kind "tool call" ok tools/call 7 200 '{"jsonrpc":"2.0","id":7,"result":{"content":[{"type":"text","text":"12:00"}]}}'
kind "another id" wrong-result tools/list 8 200 "$list"
kind "the id as a string" wrong-result tools/list 7 200 '{"jsonrpc":"2.0","id":"7","result":{"tools":[{"name":"a"}]}}'
kind "cut-off body" wrong-result tools/list 7 200 '{"jsonrpc":"2.0","id":7,"result":{"tools":[{"na'
kind "empty body" wrong-result tools/list 7 200 ''
kind "one server missing" wrong-result tools/list 7 200 '{"jsonrpc":"2.0","id":7,"result":{"tools":[{"name":"time_get_current_time"},{"name":"time_convert_time"}]}}'
kind "the other server missing" wrong-result tools/list 7 200 '{"jsonrpc":"2.0","id":7,"result":{"tools":[{"name":"everything_echo"}]}}'
kind "no tools" wrong-result tools/list 7 200 '{"jsonrpc":"2.0","id":7,"result":{"tools":[]}}'
kind "no result" wrong-result tools/call 7 200 '{"jsonrpc":"2.0","id":7}'
kind "a tool call that failed" wrong-result tools/call 7 200 '{"jsonrpc":"2.0","id":7,"result":{"isError":true,"content":[{"type":"text","text":"down"}]}}'
kind "JSON-RPC error" rpc-error tools/call 7 200 '{"jsonrpc":"2.0","id":7,"error":{"code":-32602,"message":"unknown resource"}}'
kind "HTTP 500" http-500 tools/list 7 500 'upstream closed'
kind "no answer" no-answer tools/list 7 000 ''

# The request bodies: one length for each method, whatever the number, and three different lengths.
check "body lengths" "$(traffic_body_lengths | tr -d "'" | tr , '\n' | sort -u | wc -l | tr -d ' ')" 3
a=$(traffic_body tools/call 100000001); b=$(traffic_body tools/call 999999999); check "one length per method" "${#a}" "${#b}"

# The loop. Each line of $W/answers is one answer: "<status> <seconds it takes> <body>"; ID stands for the request's id, SID
# makes the fake send a session ID, a status 000 is a request that gets no answer. notifications/initialized takes no line.
mkdir -p "$W/bin" "$W/run"
cat > "$W/bin/curl" <<'SH'
#!/usr/bin/env bash
while (( $# )); do
  case $1 in -D) h=$2; shift ;; -o) o=$2; shift ;; -d) d=$2; shift ;; -H) [[ $2 != Mcp-Session-Id:* ]] || sid=${2#*: }; shift ;; esac
  shift
done
if [[ $d == *notifications/initialized* ]]; then echo "initialized ${sid:-}" >> "$W/sent-log"; printf 202; exit 0; fi
id=$(sed 's/.*"id":\([0-9]*\).*/\1/' <<<"$d"); method=$(sed 's/.*"method":"\([^"]*\)".*/\1/' <<<"$d")
echo "$method ${sid:-}" >> "$W/sent-log"
line=$(head -n 1 "$W/answers"); sed -i.bak 1d "$W/answers"
[[ -s "$W/answers" ]] || touch "$W/run/stop"
read -r status secs body <<<"$line"
sleep "$secs"
if [[ $body == SID* ]]; then echo "Mcp-Session-Id: ${body%% *}" > "$h"; body=${body#* }; fi
printf %s "${body//ID/$id}" > "$o"
[[ $status == 000 ]] && exit 28
printf %s "$status"
SH
chmod +x "$W/bin/curl"
init='{"jsonrpc":"2.0","id":ID,"result":{"protocolVersion":"2025-11-25"}}'
tools='data: {"jsonrpc":"2.0","id":ID,"result":{"tools":[{"name":"time_get_current_time"},{"name":"everything_echo"}]}}'
called='{"jsonrpc":"2.0","id":ID,"result":{"content":[{"type":"text","text":"12:00"}]}}'
cat > "$W/answers" <<EOF
200 0 SID1 $init
200 0 $tools
200 0 $called
500 0 upstream closed
200 0 {"jsonrpc":"2.0","id":ID,"error":{"code":-32603,"message":"backend"}}
000 2 -
200 0 {"jsonrpc":"2.0","id":1,"result":{}}
404 0 session not found
500 0 upstream closed
200 0 SID2 $init
200 0 $tools
200 0 $called
EOF
token() { echo test-token; }
export W
( set +e; PATH=$W/bin:$PATH TRAFFIC_PAUSE=0 traffic_loop "$W/run" http://mcp.invalid/mcp user09 )
read -r good bad reopened gap < "$W/run/traffic"
check "good answers" "$good" 6
check "failed requests" "$bad" 6
check "sessions opened again" "$reopened" 1
(( gap >= 2 && gap < 60 )) || { echo "FAIL longest gap: $gap"; fails=$((fails + 1)); }
check "kinds, in order" "$(cut -d' ' -f2 "$W/run/bad" | tr '\n' ' ')" "http-500 rpc-error no-answer wrong-result http-404 http-500 "
check "every failure has its time" "$(grep -cE '^[0-9]{10} ' "$W/run/bad")" 6
check "answers with HTTP 200 have their ID hash" "$(grep -cE '^[0-9a-f]{16}$' "$W/run/sent")" 8
# The first session stays through other failures; only "session not found" opens a second one, whose first initialize failed.
check "requests and their sessions" "$(tr '\n' ';' < "$W/sent-log")" \
  "initialize ;initialized SID1;tools/list SID1;tools/call SID1;tools/list SID1;tools/call SID1;tools/list SID1;tools/call SID1;tools/list SID1;initialize ;initialize ;initialized SID2;tools/list SID2;tools/call SID2;"

check "a failed line has the time of its request" "$(awk 'NF == 3 && $3 <= $1' "$W/run/bad" | wc -l | tr -d ' ')" 6

# A session is opened again after any answer that says it is gone (here HTTP 200 with a JSON-RPC error), and after three rounds
# in a row with a failure.
rm -f "$W/run/stop" "$W/sent-log"
error='{"jsonrpc":"2.0","id":ID,"error":{"code":-32603,"message":"backend"}}'
cat > "$W/answers" <<EOF
200 0 SID1 $init
200 0 {"jsonrpc":"2.0","id":ID,"error":{"code":-32001,"message":"Session not found"}}
200 0 SID2 $init
200 0 $tools
200 0 $error
200 0 $tools
200 0 $error
200 0 $tools
200 0 $error
200 0 SID3 $init
200 0 $tools
200 0 $called
EOF
( set +e; PATH=$W/bin:$PATH TRAFFIC_PAUSE=0 traffic_loop "$W/run" http://mcp.invalid/mcp user09 )
read -r good bad reopened gap < "$W/run/traffic"
check "lost sessions: good and failed" "$good $bad" "8 4"
check "lost sessions: opened again" "$reopened" 2
check "lost sessions: requests" "$(tr '\n' ';' < "$W/sent-log")" \
  "initialize ;initialized SID1;tools/list SID1;initialize ;initialized SID2;tools/list SID2;tools/call SID2;tools/list SID2;tools/call SID2;tools/list SID2;tools/call SID2;initialize ;initialized SID3;tools/list SID3;tools/call SID3;"

# Failed seconds, not requests: many failures in one second count once, a request that hangs counts each second.
printf '100 http-500 100\n100 http-500 100\n100 rpc-error 100\n111 no-answer 101\n200 http-500 200\n' > "$W/seconds"
# test/lib.sh has its own $W, so the file's name is taken before it is sourced.
# shellcheck disable=SC1091,SC2034
got=$(export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; f=$W/seconds; source test/lib.sh; FINISHED=1; upgrade_bad_counts "$f" 100 150)
check "failed seconds" "$got" "12 1"

[[ $fails == 0 ]] && echo "PASS upgrade-traffic_test" || exit 1
