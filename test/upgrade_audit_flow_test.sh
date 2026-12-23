#!/usr/bin/env bash
# Script-level test of the upgrade audit helpers of test/lib-ap9.sh with stubs (no cluster is touched): a fake load
# tool, fake token/curl, stubbed ClickHouse queries and collector metrics. The real ap9_report.py upgrade-audit reads
# the files written by the helpers and writes the measured upgrade_audit object; a not-measured path writes measured
# false with a reason.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
ROOT=$PWD
fails=0; checks=0
check() { checks=$((checks + 1)); [[ "$2" == "$3" ]] || { echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); }; }
check_contains() { checks=$((checks + 1)); [[ "$2" == *"$3"* ]] || { echo "FAIL $1: '$2' lacks '$3'"; fails=$((fails + 1)); }; }

TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
STUB=$TMP/bin; mkdir -p "$STUB" "$TMP/raw" "$TMP/work"
BASE=http://console.localtest.me:19090
MODEL_GW=http://llm.localtest.me:19090/v1/chat/completions
MCP=http://mcp.localtest.me:19090/mcp
ACCEPT='Accept: application/json, text/event-stream'
MODEL_KEY=stub-model-key
NS=ambit-system
RAW=$TMP/raw; W=$TMP/work
PREVIOUS=0.9.0; CANDIDATE_VERSION=0.10.0
ALLOW_DUPLICATES=1; UPGRADE_RATE=25; CONSOLE_INTERVAL=10; JWT_REFRESH_SECONDS=60
DRAIN_TIMEOUT=5; DRAIN_STABLE=0; EXTRAS_STABLE=0; EXTRAS_TIMEOUT=5; MATCH_WINDOW_PAD_SECONDS=600
AP9_WAIT_POLL=1; EXTRAS_POLL=0
export BASE MODEL_GW MCP ACCEPT MODEL_KEY NS RAW W PREVIOUS CANDIDATE_VERSION ALLOW_DUPLICATES UPGRADE_RATE CONSOLE_INTERVAL
export JWT_REFRESH_SECONDS DRAIN_TIMEOUT DRAIN_STABLE EXTRAS_STABLE EXTRAS_TIMEOUT MATCH_WINDOW_PAD_SECONDS AP9_WAIT_POLL EXTRAS_POLL

# shellcheck disable=SC1091
source test/lib-ap9.sh
token() { echo stub-token; }
cat > "$STUB/curl" <<'CURL'
#!/bin/sh
# initialize: write header file with a session id and print 200; GET /api/keys prints 401.
out=""; url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -D) shift; [ $# -gt 0 ] && printf 'HTTP/1.1 200 OK\r\nMcp-Session-Id: stub-sid-%s\r\n\r\n' "$(date +%s%N)" > "$1" ;;
    -o) shift ;;
    -w) shift ;;
    --max-time) shift ;;
    -H) shift ;;
    -d) shift ;;
    -*) ;;
    *) url=$1 ;;
  esac
  shift
done
case "$url" in
  */api/keys) printf '401' ;;
  *) printf '200' ;;
esac
CURL
chmod +x "$STUB/curl"
export PATH="$STUB:$PATH"

# A fake load tool: it writes its stats, sessions and result line at start and exits on SIGTERM.
cat > "$W/load" <<'LOAD'
#!/bin/sh
trap 'exit 0' TERM
stats=""; sessions=""; prefix=""
while [ $# -gt 0 ]; do
  case "$1" in
    -stats-file) shift; stats=$1 ;;
    -sessions-file) shift; sessions=$1 ;;
    -session-prefix) shift; prefix=$1 ;;
  esac
  shift
done
h=$(printf %s "$prefix" | shasum -a 256 | cut -c1-16)
printf '{"offered":1,"skipped":0,"completed":1,"errors":0,"p50_ms":1,"p95_ms":1,"p99_ms":1,"statuses":{"200":1},"sender":{"planned":1,"offered":1,"skipped":0,"dispatched":1,"achieved_rate":25,"max_lag_ms":1,"p99_lag_ms":1,"sustained":true}}\n' > "$stats"
printf '%s\t2026-12-23T10:00:00.000Z\t200\n' "$h" > "$sessions"
printf 'p50=1.0ms p95=1.0ms p99=1.0ms offered=1 completed=1 errors=0\n'
while :; do sleep 1; done
LOAD
chmod +x "$W/load"

# Stubs for ClickHouse and collector metrics used by ap9_wait_records and ap9_wait_extras.
ap9_collector_metrics() {
  printf 'otelcol_exporter_queue_size{exporter="clickhouse"} 0\notelcol_exporter_in_flight_requests{exporter="clickhouse"} 0\n'
}
ap9_ch() {
  case "$1" in
    *"audit-gap"*) : ;;
    *"count() AS records"*) printf '1\t0\n' ;;
    *"toUnixTimestamp64Milli"*) awk -F'\t' '{print "row\t" $1 "\t0"}' "$RAW/upgrade-console.tsv"; printf 'done\t0\t0\n' ;;
    *"LogAttributes['ambit.call_id'] AS id"*) if [[ -s "$W/upgrade-gw-id" ]]; then printf 'row\t%s\t1\ndone\t\t0\n' "$(cat "$W/upgrade-gw-id")"; else printf 'done\t\t0\n'; fi ;;
    *) return 1 ;;
  esac
}
ap9_ch_stdin() {
  local sql h n
  sql=$(cat)
  printf '%s' "$sql" > "$W/last-match.sql"
  case "$sql" in
    *"SELECT 'total'"*)
      printf 'block\t1\t1\t0\t0\t0\nblock\t1\t1\t0\t0\t0\n'
      printf 'total\t0\t0\t0\t0\t2\n' ;;
    *"LogAttributes['ambit.call_id'] AS cid"*)
      h=$(printf '%s' "$sql" | sed -n "s/.*IN ('\\([0-9a-f]\\{16\\}\\)').*/\\1/p" | head -1)
      cid="call-${h:0:12}"
      printf '%s' "$cid" > "$W/upgrade-gw-id"
      printf 'block\t%s\t%s\t1\ndone\t\t\t0\n' "$h" "$cid" ;;
    *"SELECT 'block', LogAttributes"*)
      while IFS= read -r line; do h=${line%%[[:space:]]*}; [[ -n "$h" ]] && printf 'block\t%s\n' "$h"; done < "$RAW/hashes-upgrade.txt"
      printf 'done\t\n' ;;
    *) return 1 ;;
  esac
}

# Part snapshot helper reads pod UID, container start, ready and deleting for the five parts.
kubectl() {
  cat <<'JSON'
{"items":[
 {"metadata":{"name":"gw-1","uid":"u-gw","labels":{"gateway.networking.k8s.io/gateway-name":"ambit"}},"status":{"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"c","state":{"running":{"startedAt":"2026-12-23T09:00:00Z"}}}]}},
 {"metadata":{"name":"guard-1","uid":"u-gu","labels":{"app.kubernetes.io/name":"ambit-guard"}},"status":{"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"c","state":{"running":{"startedAt":"2026-12-23T09:00:00Z"}}}]}},
 {"metadata":{"name":"col-1","uid":"u-co","labels":{"app.kubernetes.io/name":"ambit-otel-collector"}},"status":{"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"c","state":{"running":{"startedAt":"2026-12-23T09:00:00Z"}}}]}},
 {"metadata":{"name":"con-1","uid":"u-cn","labels":{"app.kubernetes.io/name":"ambit-console"}},"status":{"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"c","state":{"running":{"startedAt":"2026-12-23T09:00:00Z"}}}]}},
 {"metadata":{"name":"ambit-clickhouse-0","uid":"u-ch","labels":{}},"status":{"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"c","state":{"running":{"startedAt":"2026-12-23T09:00:00Z"}}}]}}
]}
JSON
}
rm -f "$TMP/parts-snap.tsv"; upgrade_parts_snapshot "$TMP/parts-snap.tsv"
check "flow: part snapshot records five parts" "$(awk -F'\t' 'NF==7{print $2}' "$TMP/parts-snap.tsv" | sort | tr '\n' ' ')" "clickhouse collector console gateway guard "
check "flow: part snapshot records UID and container start" "$(awk -F'\t' '$2=="gateway"{print $4" "$5" "$7}' "$TMP/parts-snap.tsv")" "u-gw 1 c=2026-12-23T09:00:00Z"
unset -f kubectl

# Point 1: upgrade_wait_until sleeps until the target epoch and returns at once for a past time.
t0=$(python3 -c 'import time; print(time.time())')
upgrade_wait_until "$(python3 -c 'import sys; print(float(sys.argv[1]) + 0.4)' "$t0")" || { echo "FAIL flow: upgrade_wait_until failed"; exit 1; }
el=$(python3 -c 'import sys,time; print(round(time.time() - float(sys.argv[1]), 2))' "$t0")
check "flow: upgrade_wait_until waits until the target" "$(python3 -c 'import sys; print("yes" if float(sys.argv[1]) >= 0.3 else "no")' "$el")" yes
t1=$(python3 -c 'import time; print(time.time() - 5)')
upgrade_wait_until "$t1" || check "flow: upgrade_wait_until past target" no yes

UPGRADE_AUDIT_STARTED=2026-12-23T09:59:00Z
UPGRADE_AUDIT_STARTED_SQL=$(upgrade_time_sql)
UPGRADE_STARTED_AT=2026-12-23T10:00:00Z
UPGRADE_READY_AT=2026-12-23T10:01:00Z
upgrade_load_start "rb-test-upgrade" || { echo "FAIL flow: upgrade_load_start failed"; exit 1; }
for _ in $(seq 1 50); do
  [[ -s "$RAW/upgrade-llm.json" && -s "$RAW/upgrade-mcp.json" ]] && break
  sleep 0.1
done
upgrade_load_stop || { echo "FAIL flow: upgrade_load_stop failed"; exit 1; }
: > "$RAW/upgrade-parts-before.tsv"; : > "$RAW/upgrade-parts-after.tsv"; : > "$RAW/upgrade-parts-samples.tsv"
for part in gateway guard collector console clickhouse; do
  printf '1000\t%s\t%s-pod\t%s-uid\t1\t0\tc=2026-12-23T09:00:00Z\n' "$part" "$part" "$part" >> "$RAW/upgrade-parts-before.tsv"
  printf '1000\t%s\t%s-pod\t%s-uid\t1\t0\tc=2026-12-23T09:00:00Z\n' "$part" "$part" "$part" >> "$RAW/upgrade-parts-after.tsv"
done
upgrade_audit_collect 1
python3 - "$RAW/upgrade-audit.json" <<'PY' || exit 1
import json, sys
d = json.load(open(sys.argv[1]))
assert d["measured"] is True, d
assert d["pass"] is True and d["reason"] == "", d
assert d["calls_sent"] == 2 and d["answered"] == 2 and d["records_stored"] == 2, d
assert d["lost_records"] == 0 and d["lost_by_part"] == {"gateway": 0, "guard": 0, "console": 0}, d
assert d["parts"]["guard"]["stored_distinct"] == 1 and d["parts"]["console"]["lost"] == 0, d
assert d["previous_version"] == "0.9.0" and d["candidate_version"] == "0.10.0", d
assert d["started"] == "2026-12-23T09:59:00Z" and d["ended"], d
PY
check "flow: measured upgrade audit passes" "$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["pass"])' "$RAW/upgrade-audit.json")" True
check "flow: load used the MCP session file flag" "$(grep -c 'mcp-session-file' "$RAW/upgrade-mcp.err" 2>/dev/null || true)" 0
check_contains "flow: MCP session file was written" "$(cat "$W/upgrade-mcp-sid")" "stub-sid-"
check_contains "flow: console actions recorded" "$(cat "$RAW/upgrade-console.tsv")" "401"

# A load that did not write stats is measured=false and fails the audit.
rm -f "$RAW/upgrade-audit.json"
upgrade_audit_collect 0
check "flow: missing load stats is not measured" "$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(str(d["measured"])+" "+str(d["pass"]))' "$RAW/upgrade-audit.json")" "False False"
check_contains "flow: missing load stats reason" "$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["reason"])' "$RAW/upgrade-audit.json")" "not measured"

if [[ $fails == 0 ]]; then echo "PASS upgrade_audit_flow_test ($checks checks)"; else echo "FAIL upgrade_audit_flow_test: $fails of $checks checks failed"; exit 1; fi
