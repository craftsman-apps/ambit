#!/usr/bin/env bash
# Script-level tests of the restarts audit count and failure path, with stubs (no cluster is touched):
#   1. ap9_wait_records joins ClickHouse rows to the hashes of dispatched requests (unrelated traffic is ignored),
#      does not confirm a late record or a late duplicate early, counts unrelated rows separately, and marks a
#      deadline result incomplete when the collector exporter is not drained.
#   2. test/restarts.sh itself, run in a temporary root with stubbed kubectl/helm/kind/go: a pod deletion error, a
#      failure to reopen MCP after readiness and a failed sender finalization all write restarts.json with pass false,
#      record the stop error, finalize the load and exit 0; an early validation failure removes an old report.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
ROOT=$PWD
fails=0
checks=0
check() { checks=$((checks + 1)); [[ "$2" == "$3" ]] || { echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); }; }
check_contains() { checks=$((checks + 1)); [[ "$2" == *"$3"* ]] || { echo "FAIL $1: '$2' lacks '$3'"; fails=$((fails + 1)); }; }
check_exists() { checks=$((checks + 1)); [[ -e "$2" ]] || { echo "FAIL $1: $2 does not exist"; fails=$((fails + 1)); }; }

# --- part 1: ap9_wait_records (real test/lib-ap9.sh) with stubbed ClickHouse and collector metrics
fail() { echo "FAIL $*" >&2; exit 1; }
# shellcheck disable=SC1091
source test/lib-ap9.sh
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

# Load tags: every tag made from the default stops has only allowed characters (the gateway records a session only
# then), no two stops get the same tag, and the special stop ids are sanitized. The default stop list stays in one
# place in lib-ap9.sh and the stop ids are manifest.tsv ids (kill:PART has the id container-PART).
default_stops=${AP9_RESTARTS_DEFAULT_STOPS:-}
check "tags: default stops are defined" "$([[ -n $default_stops ]] && echo yes || echo no)" yes
seen_tags=""; tag_count=0
for spec in $default_stops; do
  case "$spec" in kill:*) sid="container-${spec#kill:}" ;; *) sid=$spec ;; esac
  tag=$(ap9_load_tag "$sid" 2>/dev/null || true)
  tag_count=$((tag_count + 1))
  check "tags: tag for $spec matches allowed characters" "$([[ "$tag" =~ ^[A-Za-z0-9_-]+$ ]] && echo yes || echo no)" yes
  seen_tags+="$tag"$'\n'
done
check "tags: every default stop was checked" "$tag_count" 10
check "tags: no two stops share a tag" "$(printf '%s' "$seen_tags" | sort | uniq -d | wc -l | tr -d ' ')" 0
check "tags: clickhouse:12m sanitized" "$(ap9_load_tag 'clickhouse:12m' 2>/dev/null || true)" "clickhouse-12m"
check "tags: collector+clickhouse sanitized" "$(ap9_load_tag 'collector+clickhouse' 2>/dev/null || true)" "collector-clickhouse"
# shellcheck disable=SC2034
W=$TMP
# shellcheck disable=SC2034
DRAIN_TIMEOUT=30
# shellcheck disable=SC2034
DRAIN_STABLE=2
AP9_WAIT_POLL=1
export AP9_WAIT_POLL
HASHES=$TMP/dispatched.hashes
printf 'aaaaaaaaaaaaaaaa\nbbbbbbbbbbbbbbbb\n' > "$HASHES"
SQL_FILE=$TMP/sql.txt
POLLS_FILE=$TMP/polls
CH_ROWS=$TMP/ch-rows
METRICS_FILE=$TMP/metrics
# ap9_ch stub: prints the next line of CH_ROWS per call (the last line repeats); records the SQL it was given.
ap9_ch() {
  printf '%s\n' "$1" > "$SQL_FILE"
  local n; n=$(cat "$POLLS_FILE" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$POLLS_FILE"
  local total; total=$(wc -l < "$CH_ROWS" | tr -d ' ')
  if (( n > total )); then n=$total; fi
  sed -n "${n}p" "$CH_ROWS"
}
ap9_ch_stdin() {
  cat > "$SQL_FILE"
  local n; n=$(cat "$POLLS_FILE" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$POLLS_FILE"
  local total; total=$(wc -l < "$CH_ROWS" | tr -d ' ')
  if (( n > total )); then n=$total; fi
  sed -n "${n}p" "$CH_ROWS"
}
ap9_collector_metrics() { cat "$METRICS_FILE"; }
metrics_drained() {
  cat > "$METRICS_FILE" <<'METRICS'
# HELP otelcol_exporter_queue_size Current size of the retry queue
otelcol_exporter_queue_size{exporter="clickhouse",service_instance_id="collector-1"} 0
otelcol_exporter_in_flight_requests{exporter="clickhouse",service_instance_id="collector-1"} 0
METRICS
}
metrics_blocked() {
  cat > "$METRICS_FILE" <<'METRICS'
otelcol_exporter_queue_size{exporter="clickhouse",service_instance_id="collector-1"} 1
otelcol_exporter_in_flight_requests{exporter="clickhouse",service_instance_id="collector-1"} 1
METRICS
}
start_counts() { RAW=$TMP/raw-$1; mkdir -p "$RAW"; : > "$RAW/counts.tsv"; : > "$POLLS_FILE"; metrics_drained; }

# Late record: the first poll has one of two dispatched hashes, the next has both. The count must wait DRAIN_STABLE
# after the final change (not confirm at the first full sighting); another dispatched hash is unrelated traffic
# (cccc...) and never in the join query.
start_counts late
printf '1\t1\t0\t0\t0\n2\t2\t0\t0\t0\n' > "$CH_ROWS"
ap9_wait_records late "$HASHES" '2026-12-16 00:00:00.000000' '2026-12-16 00:00:20.000000' >/dev/null
row=$(cat "$RAW/counts.tsv")
check "late: confirmed row" "$(printf '%s' "$row" | awk -F'\t' '{print $1" "$2" "$3" "$4" "$8" "$9}')" "late 2 2 2 true true"
check "late: polled until stable after the late record arrived" "$([[ $(cat "$POLLS_FILE") -ge 4 ]] && echo yes || echo no)" yes
check_contains "late: SQL joins the dispatched hashes" "$(cat "$SQL_FILE")" "'aaaaaaaaaaaaaaaa','bbbbbbbbbbbbbbbb'"
check "late: unrelated hash not in the join" "$(grep -c cccccccccccccccc "$SQL_FILE")" 0
check_contains "late: SQL counts unrelated rows separately" "$(cat "$SQL_FILE")" "SELECT 'total'"

# Late duplicate: counts look complete for two polls, then a duplicate row arrives before the stability window ends;
# stability resets and the confirmed count reports the duplicate (it cannot be hidden).
start_counts dup
printf '2\t2\t0\t0\t0\n2\t2\t0\t0\t0\n2\t2\t0\t0\t0\n3\t2\t1\t1\t0\n' > "$CH_ROWS"
DRAIN_STABLE=3 ap9_wait_records dup "$HASHES" '2026-12-16 00:00:00.000000' '2026-12-16 00:00:20.000000' >/dev/null
row=$(cat "$RAW/counts.tsv")
check "dup: confirmed with the late duplicate" "$(printf '%s' "$row" | awk -F'\t' '{print $2" "$3" "$4" "$5" "$8}')" "2 3 2 1 true"
check "dup: polled past the late duplicate" "$([[ $(cat "$POLLS_FILE") -ge 6 ]] && echo yes || echo no)" yes

# The time each window needed to settle is printed and stored.
start_counts settle
printf '2\t2\t0\t0\t0\n' > "$CH_ROWS"
: > "$RAW/settle.tsv"
out=$(DRAIN_STABLE=2 ap9_wait_records settle "$HASHES" '2026-12-16 00:00:00.000000' '2026-12-16 00:00:20.000000')
check "settle: seconds and confirmed are stored" "$(awk -F'\t' '$1=="settle" && $2 ~ /^[0-9]+$/ && $2>=2 && $3=="true"' "$RAW/settle.tsv" | wc -l | tr -d ' ')" 1
check_contains "settle: the time is printed" "$out" "settled_after="

# The stable-pod wait before the suite: every ambit pod ready, no restart and no new pod for STABLE_PODS_SECONDS.
pod_json() { # name restarts ready
  printf '{"metadata":{"name":"%s","uid":"u-%s"},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"%s"}],"containerStatuses":[{"restartCount":%s}]}}' "$1" "$1" "$3" "$2"
}
# kubectl stub: the n-th call prints $TMP/pods.n, then the last file again.
kubectl() {
  local n; n=$(cat "$TMP/pod-calls" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$TMP/pod-calls"
  while [[ ! -f "$TMP/pods.$n" ]] && (( n > 1 )); do n=$((n - 1)); done
  cat "$TMP/pods.$n"
}
pods() { # call, restarts of the gateway, ready of the gateway
  printf '{"items":[%s,%s,{"metadata":{"name":"ambit-backup-1","uid":"j"},"status":{"phase":"Succeeded"}},%s]}' \
    "$(pod_json ambit-5b4-x "$2" "$3")" "$(pod_json ambit-console-1 0 True)" "$(pod_json crm-1 0 False)" > "$TMP/pods.$1"
}
stable_wait() { # sets rc, out and took
  local start=$SECONDS
  echo 0 > "$TMP/pod-calls"; rc=0
  out=$(NS=ambit-system STABLE_PODS_SECONDS=2 STABLE_PODS_TIMEOUT=6 ap9_wait_stable_pods 2>&1) || rc=$?
  took=$((SECONDS - start))
}
rm -f "$TMP"/pods.*; pods 1 0 True; stable_wait
check "stable: ready pods pass (a fixture pod and a finished job do not count)" "$rc" 0
check "stable: not before the stable time" "$([[ $took -ge 2 ]] && echo yes || echo no)" yes
rm -f "$TMP"/pods.*; pods 1 0 True; pods 2 1 True; stable_wait
check "stable: a restart starts the time again, then it passes" "$rc" 0
rm -f "$TMP"/pods.*; pods 1 3 False; stable_wait
check "stable: a pod that is not ready fails at the limit" "$rc" 1
check_contains "stable: the failure names the pod" "$out" "ambit-5b4-x"
rm -f "$TMP"/pods.*; for i in 1 2 3 4 5 6 7 8 9 10 11 12; do pods "$i" "$i" True; done; stable_wait
check "stable: a pod that keeps restarting fails at the limit" "$rc" 1
check_contains "stable: the failure names the restarting pod" "$out" "ambit-5b4-x"
unset -f kubectl

# Unrelated traffic rows in the window are counted separately and never counted as our records.
start_counts unrelated
printf '2\t2\t0\t0\t5\n' > "$CH_ROWS"
DRAIN_STABLE=1 ap9_wait_records unrelated "$HASHES" '2026-12-16 00:00:00.000000' '2026-12-16 00:00:20.000000' >/dev/null
row=$(cat "$RAW/counts.tsv")
check "unrelated: matched counts and unrelated count" "$(printf '%s' "$row" | awk -F'\t' '{print $3" "$4" "$5" "$7" "$8}')" "2 2 0 5 true"

# Deadline: the collector exporter never drains, so the count is not confirmed even though all rows are present.
start_counts deadline
DRAIN_TIMEOUT=2 DRAIN_STABLE=1 metrics_blocked
printf '2\t2\t0\t0\t0\n' > "$CH_ROWS"
ap9_wait_records deadline "$HASHES" '2026-12-16 00:00:00.000000' '2026-12-16 00:00:20.000000' >/dev/null
row=$(cat "$RAW/counts.tsv")
check "deadline: incomplete when the exporter is not drained" "$(printf '%s' "$row" | awk -F'\t' '{print $8" "$9}')" "false false"

# 36,000 hashes (720 s at 50/s): the query script goes through stdin in blocks, no hash in an argument, and the
# block rows add up.
BIG_HASHES=$TMP/big.hashes
python3 - "$BIG_HASHES" <<'PYBIG'
import sys
with open(sys.argv[1], "w", encoding="utf-8") as f:
    for i in range(36000):
        f.write("%016x\t2026-12-23T10:00:05.000Z\t200\n" % (i + 1))
PYBIG
start_counts big
ap9_ch_stdin() {
  cat > "$TMP/big.sql"
  local i
  for i in $(seq 1 9); do printf 'block\t4000\t4000\t0\t0\t0\n'; done
  printf 'total\t0\t0\t0\t0\t36000\n'
}
DRAIN_STABLE=0
ap9_wait_records big "$BIG_HASHES" '2026-12-23 10:00:00.000000' '2026-12-23 10:00:40.000000' >/dev/null
row=$(cat "$RAW/counts.tsv")
check "36k: count confirmed and summed from blocks" "$(printf '%s' "$row" | awk -F'\t' '{print $1" "$2" "$3" "$4" "$8}')" "big 36000 36000 36000 true"
check "36k: script on stdin is large and has no hash in arguments" "$([[ $(wc -c < "$TMP/big.sql" | tr -d ' ') -gt 600000 ]] && echo yes || echo no)" yes
check "36k: every statement below 128 KiB" "$(python3 -c 'import sys; s=open(sys.argv[1],encoding="utf-8").read(); print("yes" if max(len(x.encode()) for x in s.split(";\n")) < 128*1024 else "no")' "$TMP/big.sql")" yes
unset -f ap9_ch_stdin

# --- part 1b: ap9_wait_extras writes ok/gap/hash/console rows and error rows, never a zero on a failed query.
# It waits until the results are stable (EXTRAS_STABLE); the test uses 0 so one successful poll is enough.
RAW=$TMP/raw-extras
mkdir -p "$RAW"
: > "$RAW/gaps.tsv"; : > "$RAW/matched.tsv"; : > "$RAW/console.tsv"
printf 'k1\t1\t1\t1\t0\t0\t0\ttrue\ttrue\t0\t0\n' > "$RAW/counts.tsv"
printf 'aaaaaaaaaaaaaaaa\t2026-12-23T10:00:08.100Z\t200\n' > "$RAW/hashes-k1.txt"
EXTRAS_STABLE=0 EXTRAS_POLL=0 EXTRAS_TIMEOUT=2
export EXTRAS_STABLE EXTRAS_POLL EXTRAS_TIMEOUT
ap9_ch() {
  case "$1" in
    *"audit-gap"*) printf 'gap-1\tgateway\tunclean-stop\t2026-12-23T10:00:08Z\t2026-12-23T10:00:10Z\t2026-12-23 10:00:10.000000000\n' ;;
    *"count() AS records"*) printf '4\t0\n' ;;
    *) return 1 ;;
  esac
}
ap9_ch_stdin() {
  local sql; sql=$(cat)
  case "$sql" in
    *"ifNull(sum(c)"*) printf 'block\t1\t1\t0\t0\t0\ntotal\t0\t0\t0\t0\t0\n' ;;
    *) printf 'block\taaaaaaaaaaaaaaaa\ndone\t\n' ;;
  esac
}
ap9_wait_extras k1 '2026-12-23 10:00:00.000000' '2026-12-23 10:00:40.000000' true >/dev/null
check "extras: gaps ok and gap row" "$(cat "$RAW/gaps.tsv" | tr '\n' '|')" "k1	ok|k1	gap	gap-1	gateway	unclean-stop	2026-12-23T10:00:08Z	2026-12-23T10:00:10Z	2026-12-23 10:00:10.000000000|"
check "extras: matched ok and hash row" "$(cat "$RAW/matched.tsv" | tr '\n' '|')" "k1	ok|k1	hash	aaaaaaaaaaaaaaaa|"
check "extras: console ok row" "$(cat "$RAW/console.tsv")" "k1	ok	4	0"
check "extras: refreshed counts row is written" "$(cat "$RAW/counts.tsv")" "k1	1	1	1	0	0	0	true	true	0	0"
printf 'bbbbbbbbbbbbbbbb\t2026-12-23T10:01:08.100Z\t200\n' > "$RAW/hashes-k2.txt"
ap9_ch() { return 1; }
ap9_ch_stdin() { cat > /dev/null; return 1; }
ap9_wait_extras k2 '2026-12-23 10:01:00.000000' '2026-12-23 10:01:40.000000' true >/dev/null
check_contains "extras: failed gap query is an error row" "$(cat "$RAW/gaps.tsv")" "k2	error	"
check_contains "extras: failed gap query names the gap query" "$(cat "$RAW/gaps.tsv")" "the audit-gap query failed"
check_contains "extras: failed matched query names the matched query" "$(cat "$RAW/matched.tsv")" "the matched hash query failed"
check_contains "extras: failed console query names the console query" "$(cat "$RAW/console.tsv")" "the console record query failed"

# A result that arrives on a later poll is seen: the first poll has no gap, the second has one; with stability the
# helper polls again instead of reading once.
RAW=$TMP/raw-late; mkdir -p "$RAW"; : > "$RAW/gaps.tsv"; : > "$RAW/matched.tsv"; : > "$RAW/console.tsv"
printf 'cccccccccccccccc\t2026-12-23T10:00:08.100Z\t200\n' > "$RAW/hashes-k3.txt"
: > "$TMP/late.calls"
EXTRAS_STABLE=1 EXTRAS_POLL=1 EXTRAS_TIMEOUT=6
ap9_ch() {
  local n; n=$(( $(cat "$TMP/late.calls" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$TMP/late.calls"
  case "$1" in
    *"audit-gap"*) if (( n >= 2 )); then printf 'gap-late\tgateway\tunclean-stop\t2026-12-23T10:00:08Z\t2026-12-23T10:00:10Z\t2026-12-23 10:00:10.000000000\n'; fi ;;
    *"count() AS records"*) printf '0\t0\n' ;;
    *) return 1 ;;
  esac
}
ap9_ch_stdin() {
  local sql; sql=$(cat)
  case "$sql" in
    *"ifNull(sum(c)"*) printf 'block\t1\t1\t0\t0\t0\ntotal\t0\t0\t0\t0\t0\n' ;;
    *) printf 'done\t\n' ;;
  esac
}
ap9_wait_extras k3 '2026-12-23 10:00:00.000000' '2026-12-23 10:00:40.000000' false >/dev/null
check_contains "extras: a late gap result is seen after another poll" "$(cat "$RAW/gaps.tsv")" "k3	gap	gap-late	gateway	unclean-stop"
check "extras: polled more than once" "$([[ $(cat "$TMP/late.calls") -ge 2 ]] && echo yes || echo no)" yes

# A late duplicate or a late record during the extra wait is read again and replaces the window's counts row.
for case_name in dup record; do
  RAW=$TMP/raw-late-$case_name; mkdir -p "$RAW"
  : > "$RAW/gaps.tsv"; : > "$RAW/matched.tsv"; : > "$RAW/console.tsv"; : > "$RAW/counts.tsv"
  printf 'k-%s\t2\t2\t2\t0\t0\t0\ttrue\ttrue\t0\t0\n' "$case_name" > "$RAW/counts.tsv"
  printf 'aaaaaaaaaaaaaaaa\t2026-12-23T10:00:08.100Z\t200\nbbbbbbbbbbbbbbbb\t2026-12-23T10:00:08.200Z\t200\n' > "$RAW/hashes-k-$case_name.txt"
  : > "$TMP/late-$case_name.calls"
  EXTRAS_STABLE=1 EXTRAS_POLL=1 EXTRAS_TIMEOUT=8
  ap9_ch() { printf '0\t0\n'; }
  ap9_ch_stdin() {
    local sql n; sql=$(cat)
    case "$sql" in
      *"ifNull(sum(c)"*)
        n=$(( $(cat "$TMP/late-$case_name.calls" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$TMP/late-$case_name.calls"
        if [[ "$case_name" == dup ]] && (( n >= 2 )); then printf 'block\t3\t2\t1\t1\t0\ntotal\t0\t0\t0\t0\t0\n'
        elif [[ "$case_name" == record ]] && (( n >= 2 )); then printf 'block\t2\t2\t0\t0\t0\ntotal\t0\t0\t0\t0\t0\n'
        else printf 'block\t%s\t%s\t0\t0\t0\ntotal\t0\t0\t0\t0\t0\n' "$([[ $case_name == dup ]] && echo 2 || echo 1)" "$([[ $case_name == dup ]] && echo 2 || echo 1)"; fi ;;
      *) printf 'block\taaaaaaaaaaaaaaaa\nblock\tbbbbbbbbbbbbbbbb\ndone\t\n' ;;
    esac
  }
  ap9_wait_extras "k-$case_name" '2026-12-23 10:00:00.000000' '2026-12-23 10:00:40.000000' false >/dev/null
  if [[ "$case_name" == dup ]]; then
    check "extras: a late duplicate is read again in the settled counts" "$(awk -F'\t' '{print $3" "$4" "$5}' "$RAW/counts.tsv")" "3 2 1"
  else
    check "extras: a late record is read again in the settled counts" "$(awk -F'\t' '{print $3" "$4" "$5}' "$RAW/counts.tsv")" "2 2 0"
  fi
  check "extras: late $case_name polled more than once" "$([[ $(cat "$TMP/late-$case_name.calls") -ge 2 ]] && echo yes || echo no)" yes
done

# Point 5: refreshed counts keep the confirmed, drained and error values of ap9_wait_records, never fixed true.
RAW=$TMP/raw-keep; mkdir -p "$RAW"; : > "$RAW/gaps.tsv"; : > "$RAW/matched.tsv"; : > "$RAW/console.tsv"
printf 'kstate\t2\t1\t1\t0\t0\t0\tfalse\tfalse\t3\t2\n' > "$RAW/counts.tsv"
printf 'aaaaaaaaaaaaaaaa\t2026-12-23T10:00:08.100Z\t200\nbbbbbbbbbbbbbbbb\t2026-12-23T10:00:08.200Z\t200\n' > "$RAW/hashes-kstate.txt"
EXTRAS_STABLE=0 EXTRAS_POLL=0 EXTRAS_TIMEOUT=2
ap9_ch() { printf '0\t0\n'; }
ap9_ch_stdin() {
  local sql; sql=$(cat)
  case "$sql" in
    *"ifNull(sum(c)"*) printf 'block\t2\t2\t0\t0\t0\ntotal\t0\t0\t0\t0\t0\n' ;;
    *) printf 'block\taaaaaaaaaaaaaaaa\nblock\tbbbbbbbbbbbbbbbb\ndone\t\n' ;;
  esac
}
ap9_wait_extras kstate '2026-12-23 10:00:00.000000' '2026-12-23 10:00:40.000000' false >/dev/null
check "extras: refreshed counts keep the original confirmed, drained and error values" "$(cat "$RAW/counts.tsv")" "kstate	2	2	2	0	0	0	false	false	3	2"

# --- part 1c: ap9_wait_pod_gone only takes NotFound as gone, not any kubectl error
# 2 seconds, not 1: with 1, a second that changes right after the deadline is set leaves no loop pass at all.
NS=ambit-system
kubectl() { echo "The connection to the server was refused" >&2; return 1; }
if ap9_wait_pod_gone gone-pod 2; then check "pod-gone: kubectl error is not gone" no yes; else check "pod-gone: kubectl error is not gone" yes yes; fi
check_contains "pod-gone: the kubectl error is kept" "$AP9_POD_GONE_ERROR" "connection to the server was refused"
kubectl() { echo 'Error from server (NotFound): deployments.apps "gone-pod" not found' >&2; return 1; }
if ap9_wait_pod_gone gone-pod 2; then check "pod-gone: another NotFound object is not gone" no yes; else check "pod-gone: another NotFound object is not gone" yes yes; fi
kubectl() { echo 'Error from server (NotFound): pods "other-pod" not found' >&2; return 1; }
if ap9_wait_pod_gone gone-pod 2; then check "pod-gone: another pod NotFound is not gone" no yes; else check "pod-gone: another pod NotFound is not gone" yes yes; fi
kubectl() { echo 'Error from server (NotFound): pods "gone-pod" not found' >&2; return 1; }
if ap9_wait_pod_gone gone-pod 2; then check "pod-gone: exact NotFound is gone" yes yes; else check "pod-gone: exact NotFound is gone" no yes; fi

# --- part 2: test/restarts.sh flow with stubs
STUB=$(mktemp -d)
trap 'rm -rf "$TMP" "$STUB"' EXIT
mkdir -p "$STUB/test" "$STUB/charts/ambit" "$STUB/out" "$STUB/bin" "$STUB/state/fs"
ln -s "$ROOT/test/restarts.sh" "$STUB/test/restarts.sh"
ln -s "$ROOT/test/ap9_report.py" "$STUB/test/ap9_report.py"
echo 'version: 0.0.1' > "$STUB/charts/ambit/Chart.yaml"
printf 'apiVersion: v1\nkind: Config\n' > "$STUB/kubeconfig"
cat > "$STUB/test/lib.sh" <<'LIB'
#!/usr/bin/env bash
NS=${NS:-ambit-system}
BASE=${BASE:-http://console.localtest.me:19090}
HOST_PORT=19090
W=$(mktemp -d)
FINISHED=
fail() { echo "FAIL $*" >&2; exit 1; }
on_exit() { rc=$1; rm -rf "$W"; exit "$rc"; }
trap 'on_exit $?' EXIT
wait_for() { return 0; }
ensure_llm_setup() { :; }
sign_in() { :; }
mkkey() { KEY=stubkey; }
token() { echo stub-token; }
LIB
cat > "$STUB/test/lib-ap9.sh" <<'LIBAP9'
#!/usr/bin/env bash
AP9_RESTARTS_DEFAULT_STOPS="gateway guard collector clickhouse clickhouse:12m collector+clickhouse console controller kill:gateway kill:collector"
ap9_load_tag() { local t=$1; LC_ALL=C; printf '%s' "${t//[^A-Za-z0-9_-]/-}"; }
ap9_require_kind_cluster() { :; }
ap9_wait_stable_pods() { echo stable-wait >> "$STUB_STATE/kubectl.calls"; [[ -z "${STUB_PODS_UNSTABLE:-}" ]]; }
ap9_chart_version() { echo 0.0.1; }
ap9_check_chart_deps() { :; }
ap9_candidate_commit() { echo stubcommit; }
ap9_candidate_json() { python3 -c 'import json,sys; print(json.dumps({"chart_version": sys.argv[1], "commit": "stubcommit", "image": sys.argv[2]}))' "$1" "$2"; }
ap9_image_values() { echo "console: {}" > "$1"; }
ap9_out_init() {
  OUT=${OUT:-$PWD/results}; mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd); rm -f "$OUT/$1.json"
  RAW=$OUT/raw/$1; rm -rf "$RAW"; mkdir -p "$RAW"
}
ap9_now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
ap9_epoch() { date +%s; }
ap9_pod_for() { echo "stub-$1-pod"; }
ap9_pod_uid() { echo old-uid; }
ap9_pod_uids() { echo old-uid; }
ap9_restarts() { echo 0; }
ap9_wait_new_pod() { AP9_READY_POD="stub-$1-pod-new"; return 0; }
ap9_wait_restarted() { return 0; }
ap9_crictl_kill() { return 0; }
ap9_container_ended() {
  local end
  end=$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc)+datetime.timedelta(seconds=3)).strftime("%Y-%m-%dT%H:%M:%S.000Z"))')
  printf '%s' "$end" > "$STUB_STATE/container-ended"
  printf '%s\n' "$end"
}
ap9_ch() { echo otel_logs; }
ap9_wait_records() { # wid hashes_file ws we: every started request is stored
  local wid=$1 hf=$2 n=0
  [[ -s "$hf" ]] && n=$(wc -l < "$hf" | tr -d ' ')
  printf '%s\t%s\t%s\t%s\t0\t0\t0\ttrue\ttrue\t0\t0\n' "$wid" "$n" "$n" "$n" >> "$RAW/counts.tsv"
}
ap9_wait_extras() { # wid ws we console(true|false): current-format complete measurements
  local wid=$1 hf; hf="$RAW/hashes-$(ap9_load_tag "$1").txt"
  case "$wid" in
    container-gateway)
      local end from
      end=$(cat "$STUB_STATE/container-ended")
      from=$(python3 -c 'import datetime,sys; t=datetime.datetime.fromisoformat(sys.argv[1].replace("Z","+00:00"))-datetime.timedelta(seconds=2); print(t.strftime("%Y-%m-%dT%H:%M:%SZ"))' "$end")
      printf '%s\tok\n' "$wid" >> "$RAW/gaps.tsv"
      printf '%s\tgap\tgap-1\tgateway\tunclean-stop\t%s\t%s\t%s\n' "$wid" "$from" "$end" "$end" >> "$RAW/gaps.tsv" ;;
    *)
      printf '%s\tok\n' "$wid" >> "$RAW/gaps.tsv" ;;
  esac
  printf '%s\tok\n' "$wid" >> "$RAW/matched.tsv"
  if [[ -s "$hf" ]]; then
    awk -v w="$wid" '{print w "\thash\t" $1}' "$hf" >> "$RAW/matched.tsv"
  fi
  if [[ "${4:-false}" == true ]]; then
    printf '%s\tok\t0\t0\n' "$wid" >> "$RAW/console.tsv"
  fi
}
LIBAP9
cat > "$STUB/bin/go" <<'GO'
#!/bin/sh
while [ $# -gt 0 ]; do
  if [ "$1" = "-o" ]; then mkdir -p "$(dirname "$2")"; : > "$2"; exit 0; fi
  shift
done
exit 0
GO
cat > "$STUB/bin/helm" <<'HELM'
#!/bin/sh
exit 0
HELM
cat > "$STUB/bin/sleep" <<'SLEEP'
#!/bin/sh
exit 0
SLEEP
cat > "$STUB/bin/kind" <<'KIND'
#!/bin/sh
echo "kind v0.33.0"
KIND
cat > "$STUB/bin/kubectl" <<'KUBECTL'
#!/bin/sh
STATE=${STUB_STATE:?}
mkdir -p "$STATE/fs"
echo "$*" >> "$STATE/kubectl.calls"
case "$*" in
  "config current-context"*) echo kind-ambit; exit 0 ;;
esac
case "$*" in
  *" delete pod "*) case "$*" in *"ap9-restarts-load"*) exit 0 ;; esac
    if [ "${STUB_DELETE_POD_FAIL:-0}" = 1 ]; then echo "simulated delete pod failure" >&2; exit 1; fi
    exit 0 ;;
esac
case "$*" in
  *" rollout restart "*)
    if [ "${STUB_ROLLOUT_FAIL:-0}" = 1 ]; then echo "simulated rollout restart failure" >&2; exit 1; fi ;;
esac
case "$*" in
  *" exec -i "ap9-restarts-load*|*" exec -i "*)
    case "$*" in
      *"cat > /tmp/"*)
        name=$(printf '%s' "$*" | sed -n 's/.*cat > \/tmp\/\([^ ]*\).*/\1/p')
        cat > "$STATE/fs/$name"; exit 0 ;;
      *"wc -c < /tmp/"*)
        name=$(printf '%s' "$*" | sed -n 's/.*wc -c < \/tmp\/\([^ "]*\).*/\1/p')
        wc -c < "$STATE/fs/$name" 2>/dev/null | tr -d ' '; echo; exit 0 ;;
      *initialize*)
        if [ -n "${STUB_INIT_FAIL_FROM:-}" ]; then
          n=$(cat "$STATE/init.count" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$STATE/init.count"
          if [ "$n" -ge "$STUB_INIT_FAIL_FROM" ]; then exit 0; fi
        fi
        printf 'HTTP/1.1 200 OK\r\nMcp-Session-Id: stub-session-id\r\n\r\n'; exit 0 ;;
      *mcp.json*) echo '{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"<EMAIL>"}]}}'; exit 0 ;;
      *llm.json*) echo '{"choices":[{"message":{"content":"ok"}}]}'; exit 0 ;;
      *) exit 0 ;;
    esac ;;
  *" exec "ap9-restarts-load*)
    case "$*" in
      *"nohup /tmp/load"*)
        printf '%s\n' "$*" >> "$STATE/load-calls.log"
        out=""; err=""; stats=""; pidf=""; hashes=""
        for a in "$@"; do
          case "$a" in
            /tmp/out-*) out=$a ;;
            /tmp/err-*) err=$a ;;
            /tmp/stats-*.json) stats=$a ;;
            /tmp/pid-*) pidf=$a ;;
            /tmp/hashes-*) hashes=$a ;;
          esac
        done
        if [ -n "$stats" ]; then
          tag=$(basename "$stats" .json); tag=${tag#stats-}
          printf '{"offered":2,"skipped":0,"completed":2,"errors":0,"p50_ms":5.0,"p95_ms":6.0,"p99_ms":7.0,"statuses":{"200":2},"sender":{"planned":2,"offered":2,"skipped":0,"dispatched":2,"achieved_rate":25,"max_lag_ms":1,"p99_lag_ms":1,"sustained":true}}\n' > "$STATE/fs/${stats#/tmp/}"
          printf 'p50=5.0ms p95=6.0ms p99=7.0ms offered=2 completed=2 errors=0\n' > "$STATE/fs/${out#/tmp/}"
          : > "$STATE/fs/${err#/tmp/}"
          echo 12345 > "$STATE/fs/${pidf#/tmp/}"
          python3 -c 'import hashlib,sys; t=sys.argv[1].encode(); print("\n".join(hashlib.sha256(t+b"-%d"%i).hexdigest()[:16] + "\t2026-12-23T10:00:05.000Z\t200" for i in range(2)))' "$tag" > "$STATE/fs/${hashes#/tmp/}"
        fi
        exit 0 ;;
      *"test -s "*|*"kill -TERM"*|*"kill -KILL"*) exit 0 ;;
      *"cat /tmp/"*)
        name=$(printf '%s' "$*" | sed -n 's/.*cat \/tmp\/\([^ ]*\).*/\1/p')
        if [ -n "${STUB_STATS_READ_FAIL_MATCH:-}" ]; then
          case "$name" in *"$STUB_STATS_READ_FAIL_MATCH"*) exit 1 ;; esac
        fi
        cat "$STATE/fs/$name" 2>/dev/null || exit 1; exit 0 ;;
      *curl*) exit 0 ;;
      *) exit 0 ;;
    esac ;;
esac
case "$*" in
  *" get nodes "*) echo arm64; exit 0 ;;
esac
exit 0
KUBECTL
chmod +x "$STUB/bin/go" "$STUB/bin/helm" "$STUB/bin/sleep" "$STUB/bin/kind" "$STUB/bin/kubectl"

run_restarts() { # name env...
  local name=$1; shift
  local out="$STUB/out-$name" state="$STUB/state-$name"
  mkdir -p "$state/fs"
  printf '{"pass": true, "stale": true}\n' > "$STUB/out-stale.json"
  (cd "$STUB" && env PATH="$STUB/bin:$PATH" STUB_STATE="$state" OUT="$out" KUBECONFIG="$STUB/kubeconfig" \
    BASE=http://console.localtest.me:19090 QUIET=0 BEFORE=0 AFTER=0 SETTLE=0 READY_TIMEOUT=1 DRAIN_TIMEOUT=1 \
    DRAIN_STABLE=0 RATE=10 STOPS=gateway CANDIDATE_IMAGE=ambit-console:ap9 CANDIDATE_VERSION=0.0.1 \
    OPENROUTER_KEY_FILE=/nonexistent "$@" test/restarts.sh >"$STUB/$name.log" 2>&1)
}
json_field() { python3 -c 'import json,sys
d=json.load(open(sys.argv[1]))
for k in sys.argv[2].split("."):
    if isinstance(d, dict):
        d=d.get(k)
    elif isinstance(d, list) and k.isdigit() and int(k) < len(d):
        d=d[int(k)]
    else:
        d=None
print("" if d is None else d)' "$1" "$2" 2>/dev/null; }

# Early validation failure: the old restarts.json is removed before the settings validation exits non-zero.
run_restarts envbad RATE=0 || true
check_exists "early: OUT directory" "$STUB/out-envbad"
check "early: old verdict removed" "$([[ -e "$STUB/out-envbad/restarts.json" ]] && echo exists || echo gone)" gone

# Pod deletion failure: the stop is recorded before the delete, the during load is finalized, restarts.json is
# written with pass false and the script exits 0.
rc=0
run_restarts deletefail STUB_DELETE_POD_FAIL=1 || rc=$?
check "deletefail: exit code 0" "$rc" 0
check_exists "deletefail: restarts.json written" "$STUB/out-deletefail/restarts.json"
check "deletefail: pass false" "$(json_field "$STUB/out-deletefail/restarts.json" pass)" False
check_contains "deletefail: reason names the stop error" "$(json_field "$STUB/out-deletefail/restarts.json" reason)" "stop gateway: deleting pod stub-gateway-pod failed"
check "deletefail: quiet passed" "$(json_field "$STUB/out-deletefail/restarts.json" quiet.passed)" True
check_contains "deletefail: stop error recorded" "$(json_field "$STUB/out-deletefail/restarts.json" stops.0.error)" "deleting pod stub-gateway-pod failed: simulated delete pod failure"
check "deletefail: stop count incomplete" "$(json_field "$STUB/out-deletefail/restarts.json" stops.0.incomplete_count)" True
check "deletefail: during calls counted" "$(json_field "$STUB/out-deletefail/restarts.json" stops.0.calls_sent)" 4
[[ -s "$STUB/out-deletefail/restarts.json" ]] || true

# MCP reopen failure after the pod is Ready: recorded as the stop error, loads finalized, JSON pass false, exit 0.
rc=0
run_restarts mcpfail STUB_INIT_FAIL_FROM=4 || rc=$?
check "mcpfail: exit code 0" "$rc" 0
check "mcpfail: pass false" "$(json_field "$STUB/out-mcpfail/restarts.json" pass)" False
check_contains "mcpfail: reason names the reopen failure" "$(json_field "$STUB/out-mcpfail/restarts.json" reason)" "no MCP session through the gateway after the pod became Ready"
check "mcpfail: ready time recorded" "$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("yes" if d["stops"][0]["ready_after_seconds"] is not None else "no")' "$STUB/out-mcpfail/restarts.json")" yes

# A successful planned stop: pass true, planned true, allow_duplicates recorded, and old missing extras say not measured.
rc=0
run_restarts ok || rc=$?
check "ok: exit code 0" "$rc" 0
check "ok: pass true" "$(json_field "$STUB/out-ok/restarts.json" pass)" True
check "ok: planned true" "$(json_field "$STUB/out-ok/restarts.json" stops.0.planned)" True
check "ok: allow_duplicates true" "$(json_field "$STUB/out-ok/restarts.json" allow_duplicates)" True
check "ok: gap measured and console not measured is reported" "$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print("yes" if d["stops"][0]["gap_ok"] is True and any("console records: not measured" in x for x in d["not_measured"]) else "no")' "$STUB/out-ok/restarts.json")" yes

# The wait for stable pods comes before the first load; a failure stops the suite before any load.
first_line() { grep -n -m1 -- "$1" "$STUB/state-ok/kubectl.calls" | cut -d: -f1; }
waited=$(first_line stable-wait); loaded=$(first_line nohup)
check "ok: the stable-pod wait comes before the first load" "$([[ -n $waited && -n $loaded ]] && (( waited < loaded )) && echo yes || echo no)" yes
rc=0
run_restarts unstable STUB_PODS_UNSTABLE=1 || rc=$?
check "unstable: the suite fails" "$([[ $rc != 0 ]] && echo yes || echo no)" yes
check "unstable: no load was started" "$(grep -c nohup "$STUB/state-unstable/kubectl.calls" 2>/dev/null)" 0
check "unstable: no verdict" "$([[ -e "$STUB/out-unstable/restarts.json" ]] && echo exists || echo gone)" gone

# The default limit for a count to settle is 300 s.
rc=0
run_restarts draindefault DRAIN_TIMEOUT= || rc=$?
check "draindefault: exit code 0" "$rc" 0
check "draindefault: drain timeout 300" "$(json_field "$STUB/out-draindefault/restarts.json" settings.drain_timeout_seconds)" 300

# A successful kill: planned false and the container end time recorded.
rc=0
run_restarts killok STOPS=kill:gateway || rc=$?
check "killok: exit code 0" "$rc" 0
check "killok: pass true" "$(json_field "$STUB/out-killok/restarts.json" pass)" True
check "killok: planned false" "$(json_field "$STUB/out-killok/restarts.json" stops.0.planned)" False
check "killok: container end recorded" "$(json_field "$STUB/out-killok/restarts.json" stops.0.container_ended)" "$(cat "$STUB/state-killok/container-ended")"
check "killok: the time the new container was ready is recorded" "$(json_field "$STUB/out-killok/restarts.json" stops.0.container_ready | grep -c '^[0-9]\{4\}-[0-9-]* [0-9:.]*$')" 1

# A stop id with a character the gateway does not accept puts only allowed characters in the session prefix and the
# load file names; collect_window_hashes still finds the hash file through stats.tsv.
rc=0
run_restarts plustag STOPS=collector+clickhouse || rc=$?
check "plustag: exit code 0" "$rc" 0
check "plustag: pass true" "$(json_field "$STUB/out-plustag/restarts.json" pass)" True
prefixes=$(grep -o -- '-session-prefix [^ ]*' "$STUB/state-plustag/load-calls.log" 2>/dev/null | awk '{print $2}' | sort -u)
check "plustag: six session prefixes recorded (quiet, during, after)" "$(printf '%s\n' "$prefixes" | grep -c . )" 6
check "plustag: session prefixes have only allowed characters" \
  "$([[ -n "$prefixes" && -z "$(printf '%s\n' "$prefixes" | grep -vE '^[A-Za-z0-9_.-]+$')" ]] && echo yes || echo no)" yes
check "plustag: session prefixes use the sanitized stop tag" "$(printf '%s\n' "$prefixes" | grep -c -- '-collector-clickhouse-' )" 4
check "plustag: load file names have no plus" \
  "$([[ -z "$(grep -E '/tmp/(out|err|stats|pid|hashes)-[^ ]*\+' "$STUB/state-plustag/load-calls.log" 2>/dev/null)" ]] && echo yes || echo no)" yes
check "plustag: stop id in restarts.json is unchanged" "$(json_field "$STUB/out-plustag/restarts.json" stops.0.id)" "collector+clickhouse"

# Every file under OUT goes into a workflow artifact, and the upload refuses names with " : < > | * ? CR LF. A stop
# id with a colon (the default clickhouse:12m) must not reach a file name; here an invalid one, which needs no wait.
rc=0
run_restarts colon STOPS=clickhouse:xm || rc=$?
check "colon: exit code 0" "$rc" 0
check "colon: stop id in restarts.json is unchanged" "$(json_field "$STUB/out-colon/restarts.json" stops.0.id)" "clickhouse:xm"
check_exists "colon: hash file of the stop" "$STUB/out-colon/raw/restarts/hashes-clickhouse-xm.txt"
check "colon: no file name the artifact upload refuses" \
  "$(find "$STUB/out-colon" -name $'*[":<>|*?\r\n]*' | wc -l | tr -d ' ')" 0

# A failed stop whose id has such a character: the running during load is still ended and its calls are counted.
rc=0
run_restarts plusfail STOPS=collector+clickhouse STUB_ROLLOUT_FAIL=1 || rc=$?
check "plusfail: exit code 0" "$rc" 0
check_contains "plusfail: reason names the stop error" "$(json_field "$STUB/out-plusfail/restarts.json" reason)" "rollout restart of collector and ClickHouse failed"
for p in llm mcp; do
  check_contains "plusfail: the during $p load got SIGTERM" "$(grep -F 'kill -TERM' "$STUB/state-plusfail/kubectl.calls")" "/tmp/pid-collector-clickhouse-during-$p"
done
check "plusfail: during calls counted" "$(json_field "$STUB/out-plusfail/restarts.json" stops.0.calls_sent)" 4

# Two stops of one run cannot get the same load tag: the second stop fails with a tag collision.
rc=0
run_restarts duptag STOPS='gateway gateway' || rc=$?
check "duptag: exit code 0" "$rc" 0
check "duptag: pass false" "$(json_field "$STUB/out-duptag/restarts.json" pass)" False
check_contains "duptag: reason names the same load tag" "$(json_field "$STUB/out-duptag/restarts.json" reason)" "same load tag"

# Failed sender finalization during the stop: stats cannot be read; the stop error is recorded, JSON pass false, exit 0.
rc=0
run_restarts statsfail STUB_STATS_READ_FAIL_MATCH=gateway-during || rc=$?
check "statsfail: exit code 0" "$rc" 0
check "statsfail: pass false" "$(json_field "$STUB/out-statsfail/restarts.json" pass)" False
check_contains "statsfail: reason names the finalization failure" "$(json_field "$STUB/out-statsfail/restarts.json" reason)" "finalizing the during load failed"
check_contains "statsfail: load errors recorded" "$(json_field "$STUB/out-statsfail/restarts.json" stops.0.load_errors.0)" "unreadable"

if [[ $fails == 0 ]]; then echo "PASS ap9_restarts_flow_test ($checks checks)"; else echo "FAIL ap9_restarts_flow_test: $fails of $checks checks failed"; exit 1; fi
