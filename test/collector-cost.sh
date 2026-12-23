#!/usr/bin/env bash
# Cost of the duplicate audit record handling (PR 1250): CPU of ClickHouse and of the collectors, and the length of the
# collectors' ClickHouse export queue, under steady audit load at RATES records a second. Runs against an installed
# cluster (like test/bench.sh) with the chart defaults (audit on, two collector pods, evidence.enabled true). A model
# request through the gateway with a personal key writes one audit call record, so the request rate of test/load is the
# record rate; the script also reports the rows stored per second (difference of otel_logs count over the measured part).
#
# Compare two installs on one computer and one cluster: without the synchronous-insert change (the merge of PR 1251
# into main, commit 84cc488d) and with this pull request, each installed from its own worktree. The chart/source of the
# worktree that runs the script is the one ensure_llm_setup keeps installed.
#
# Limit (owner decision, 2026-12-23): at most 20 % more CPU at 50 records a second, and no growing collector queue at
# 500 records a second; if it is worse, the pull request is dropped. Pass BASELINE=<file> to have the second run print
# the limits of the two JSON results.
#
# Settings: NS (ambit-system), RATES ("50 500"), RUNS (1), DURATION (60s, measured part), WARMUP (10s),
#   SAMPLE_SECONDS (2), DRAIN_TIMEOUT (120 s), LABEL (current), OUT ($PWD/results/collector-cost-$LABEL),
#   BASELINE (optional path of the collector-cost.json of the install without the change).
# Results: $OUT/collector-cost.json and raw samples in $OUT/raw/.
# Run as one locked unit (CLAUDE.md), on a quiet machine:
#   lockf -k /tmp/ambit-heavy.lock sh -c 'make kind-up image install && test/collector-cost.sh'
# (with a cluster of your own: set KUBECONFIG, BASE, and KIND_CLUSTER as docs/maintainers/step-tests.md says).
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
source test/lib-ap9.sh
ap9_require_kind_cluster
[[ "$NS" == ambit-system ]] || fail "collector-cost.sh needs namespace ambit-system (the test manifests name it), not $NS"
export OPENROUTER_KEY_FILE=/nonexistent
G=ambitproject.dev
RATES=${RATES:-"50 500"}
RUNS=${RUNS:-1}
DURATION=${DURATION:-60s}
WARMUP=${WARMUP:-10s}
SAMPLE_SECONDS=${SAMPLE_SECONDS:-2}
DRAIN_TIMEOUT=${DRAIN_TIMEOUT:-120}
LABEL=${LABEL:-current}
OUT=${OUT:-$PWD/results/collector-cost-$LABEL}
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
RAW=$OUT/raw
rm -rf "$RAW"
mkdir -p "$RAW"
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
POD=cost-load
[[ $DURATION =~ ^[0-9]+s$ && $WARMUP =~ ^[0-9]+s$ ]] || fail "DURATION and WARMUP must be seconds such as 60s and 10s"
[[ $SAMPLE_SECONDS =~ ^[0-9]+$ ]] && (( SAMPLE_SECONDS > 0 )) || fail "SAMPLE_SECONDS must be a positive whole number"
[[ $DRAIN_TIMEOUT =~ ^[0-9]+$ ]] && (( DRAIN_TIMEOUT > 0 )) || fail "DRAIN_TIMEOUT must be a positive whole number of seconds"
[[ $RUNS =~ ^[0-9]+$ ]] && (( RUNS > 0 )) || fail "RUNS must be a positive whole number"
for rate in $RATES; do
  [[ "$rate" =~ ^[0-9]+$ ]] && (( rate > 0 )) || fail "RATES entries must be positive whole numbers, not '$rate'"
done
DUR_SECS=${DURATION%s}
WARM_SECS=${WARMUP%s}
LOAD_DURATION="$((DUR_SECS + WARM_SECS))s"

KEYIDS=()
SPID=""
cleanup() {
  set +e
  if [[ -n "$SPID" ]]; then kill "$SPID" 2>/dev/null; wait "$SPID" 2>/dev/null; SPID=""; fi
  kubectl -n "$NS" delete pod "$POD" --ignore-not-found --wait=false >/dev/null 2>&1
  kubectl -n "$NS" delete "budgets.$G" cost --ignore-not-found >/dev/null 2>&1
  for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/keys/$id" >/dev/null 2>&1 || true; done
}
# shellcheck disable=SC2154
trap 'rc=$?; cleanup; on_exit $rc' EXIT

helm status ambit -n "$NS" >/dev/null 2>&1 || fail "Ambit is not installed in namespace $NS; install the candidate first"
[[ "$(ap9_ch "SHOW TABLES FROM otel LIKE 'otel_logs'")" == otel_logs ]] || fail "the audit trail is off: evidence.enabled must be true and otel_logs must exist"
if ! kubectl -n "$NS" top pods --no-headers >/dev/null 2>&1; then
  fail "kubectl top pods does not answer: metrics-server is needed for the CPU samples (run make metrics-server)"
fi

# --- setup: test IdP, mock model, Budget, personal key, sender pod (the subset of test/bench.sh the llm-key path needs)
ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: cost }
spec: { group: ml-research, userRequestsPerDay: 100000000, groupRequestsPerDay: 100000000 }
YAML
kubectl -n "$NS" wait "budgets.$G" cost --for=condition=Ready --timeout=60s >/dev/null || fail "budget cost not Ready"
sign_in keycloak user09 user09-test-pass || fail "sign in as user09"
mkkey cost llm

kubectl -n "$NS" delete pod "$POD" --ignore-not-found >/dev/null
kubectl -n "$NS" run "$POD" --image="$CURL_IMAGE" --restart=Never --command -- sleep 86400 >/dev/null
kubectl -n "$NS" wait pod "$POD" --for=condition=Ready --timeout=120s >/dev/null
arch=$(kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$W/load" ./test/load || fail "build the load tool"
kubectl -n "$NS" cp "$W/load" "$POD:/tmp/load" >/dev/null
in_pod() { kubectl -n "$NS" exec -i "$POD" -- "$@"; }
exec_pod() { kubectl -n "$NS" exec "$POD" -- "$@"; }
# put NAME: a file in the sender pod; kubectl exec -i can deliver an empty file rarely (#274), so the size is checked.
put() {
  cat > "$W/put.$1"
  local want; want=$(wc -c < "$W/put.$1" | tr -d ' ')
  local try
  for try in 1 2 3 4 5; do
    if in_pod sh -c "cat > /tmp/$1" < "$W/put.$1" && [[ $(in_pod sh -c "wc -c < /tmp/$1" </dev/null | tr -d ' ') == "$want" ]]; then return 0; fi
    echo "  copy of $1 into the sender pod arrived with the wrong size (try $try of 5); copying again" >&2
  done
  fail "could not copy $1 (${want} bytes) into the sender pod"
}
echo '{"model":"mock/echo","messages":[{"role":"user","content":"Summarize the build log in one line."}]}' | put llm.json
printf '%s' "$KEY" | put key
LLM_GW=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
# shellcheck disable=SC2016
one() { in_pod sh -c 'curl -s -H "Authorization: Bearer $(cat /tmp/key)" -H "Content-Type: application/json" -d @/tmp/llm.json "$0"' "$LLM_GW"; }
ok=0
for _ in $(seq 1 15); do
  r=$(one)
  [[ "$r" == *'"choices"'* ]] && { ok=1; break; }
  sleep 2
done
[[ $ok == 1 ]] || fail "the gateway refused the personal key: ${r:0:300}"

collector_pods() {
  kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --field-selector=status.phase=Running -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true
}
# collector_metrics FILE: the internal Prometheus metrics of every Running collector pod, read from the sender pod
# through the pod IP (the NetworkPolicy leaves port 8888 open), one after the other.
collector_metrics() {
  local out=$1 pods pod ip m
  pods=$(collector_pods)
  [[ -n "$pods" ]] || return 1
  : > "$out"
  for pod in $pods; do
    ip=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.status.podIP}' 2>/dev/null || true)
    [[ -n "$ip" ]] || return 1
    m=$(exec_pod curl -fsS --max-time 5 "http://$ip:8888/metrics" 2>/dev/null) || return 1
    printf '%s\n' "$m" >> "$out"
  done
}
# wait_drain TIMEOUT: waits until every collector pod's ClickHouse exporter queue and in-flight requests are 0.
wait_drain() {
  local end=$((SECONDS + $1)) mf="$W/drain.metrics" dj
  while (( SECONDS < end )); do
    if collector_metrics "$mf" && [[ -s "$mf" ]]; then
      dj=$(python3 test/ap9_report.py collector-drain --file "$mf" 2>/dev/null || true)
      case "$dj" in *'"drained": true'*) return 0 ;; esac
    fi
    sleep 2
  done
  return 1
}
rows_count() { ap9_ch "SELECT count() FROM otel.otel_logs" | tr -d '[:space:]'; }

# sample_loop TOP QUEUE STOP: every SAMPLE_SECONDS writes the kubectl top lines ("epoch pod cpu memory") and the
# ClickHouse exporter queue_size, queue_capacity and in_flight_requests of every collector pod until STOP exists.
sample_loop() {
  local top=$1 queue=$2 stop=$3 ts pod ip out
  while [[ ! -f "$stop" ]]; do
    ts=$(date +%s)
    kubectl -n "$NS" top pods --no-headers 2>/dev/null | awk -v ts="$ts" '{print ts "\t" $1 "\t" $2 "\t" $3}' >> "$top" || true
    for pod in $(collector_pods); do
      ip=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.status.podIP}' 2>/dev/null || true)
      [[ -n "$ip" ]] || continue
      out=$(exec_pod curl -fsS --max-time 5 "http://$ip:8888/metrics" 2>/dev/null) || out=""
      [[ -z "$out" ]] || printf '%s\n' "$out" | awk -v ts="$ts" -v pod="$pod" \
        '/^otelcol_exporter_(queue_size|queue_capacity|in_flight_requests)\{/ && /exporter="clickhouse"/ {
           split($1, a, "{"); print ts "\t" pod "\t" a[1] "\t" $NF }' >> "$queue"
    done
    sleep "$SAMPLE_SECONDS"
  done
}

STARTED=$(ap9_now)
: > "$RAW/cells.jsonl"
echo "collector-cost: label $LABEL, rates [$RATES] records/s, $RUNS run(s), $DURATION measured after $WARMUP warm-up"
for run in $(seq 1 "$RUNS"); do
  for rate in $RATES; do
    id="$LABEL-$rate-run$run"
    wait_drain "$DRAIN_TIMEOUT" || fail "the collector queue did not drain before $rate records/s (run $run)"
    sleep 2
    rows_before=$(rows_count)
    [[ "$rows_before" =~ ^[0-9]+$ ]] || fail "cannot count otel_logs before $rate records/s: '$rows_before'"
    top="$RAW/$id-top.tsv"; queue="$RAW/$id-queue.tsv"; : > "$top"; : > "$queue"
    stop="$W/stop-$id"; rm -f "$stop"
    t0=$(date +%s)
    sample_loop "$top" "$queue" "$stop" &
    SPID=$!
    stats="/tmp/stats-$id.json"
    : > "$W/load.err"
    line=$(in_pod /tmp/load -url "$LLM_GW" -rate "$rate" -duration "$LOAD_DURATION" -warmup "$WARMUP" -token-file /tmp/key \
      -body-file /tmp/llm.json -timeout 10s -max-in-flight 2048 -short-close -stats-file "$stats" 2>"$W/load.err") || {
        touch "$stop"; wait "$SPID" 2>/dev/null || true; SPID=""
        fail "load tool failed at $rate records/s: $(head -c 300 "$W/load.err")"; }
    t1=$(date +%s)
    touch "$stop"; wait "$SPID" 2>/dev/null || true; SPID=""
    in_pod cat "$stats" > "$RAW/$id-load.json" 2>/dev/null || true
    [[ "$line" =~ ^p50=[0-9.]+ms\ p95=[0-9.]+ms\ p99=[0-9.]+ms\ offered=[0-9]+\ completed=[0-9]+\ errors=[0-9]+$ ]] ||
      fail "unexpected output of test/load at $rate records/s (run $run): $line"
    drain_start=$(date +%s)
    wait_drain "$DRAIN_TIMEOUT" || fail "the collector queue did not drain after $rate records/s (run $run)"
    drain_secs=$(( $(date +%s) - drain_start ))
    rows_after=$(rows_count)
    [[ "$rows_after" =~ ^[0-9]+$ ]] || fail "cannot count otel_logs after $rate records/s: '$rows_after'"
    echo "$id: $line; rows $rows_before -> $rows_after; drain ${drain_secs}s"
    python3 - "$id" "$rate" "$run" "$top" "$queue" "$t0" "$WARM_SECS" "$t1" "$rows_before" "$rows_after" "$line" "$drain_secs" "$RAW/cells.jsonl" <<'PY'
import json, sys

(cid, rate, run, top, queue, t0, warm, t1, rows_before, rows_after, line, drain_secs, cells_path) = sys.argv[1:14]
rate, run = int(rate), int(run)
t0, warm, t1 = int(t0), int(warm), int(t1)
rows_before, rows_after = int(rows_before), int(rows_after)
meas_start = t0 + warm
measured = max(1, t1 - meas_start)

def cpu_m(s):
    s = s.strip()
    try:
        if s.endswith("m"):
            return float(s[:-1])
        if s.endswith("n"):
            return float(s[:-1]) / 1e6
        return float(s) * 1000.0
    except ValueError:
        return None

ch, col_pod = [], []
col_by_ts = {}
for raw in open(top, encoding="utf-8"):
    p = raw.split()
    if len(p) < 4:
        continue
    try:
        ts = int(p[0])
    except ValueError:
        continue
    if ts < meas_start or ts > t1:
        continue
    c = cpu_m(p[2])
    if c is None:
        continue
    if p[1].startswith("ambit-clickhouse"):
        ch.append(c)
    elif p[1].startswith("ambit-otel-collector"):
        col_pod.append(c)
        col_by_ts[ts] = col_by_ts.get(ts, 0.0) + c

def avg(v):
    return round(sum(v) / len(v), 3) if v else None

def mx(v):
    return round(max(v), 3) if v else None

col = list(col_by_ts.values())

# The collector queue: total queue_size of the collector pods at each sample time.
q_by_ts = {}
for raw in open(queue, encoding="utf-8"):
    p = raw.split()
    if len(p) < 4:
        continue
    try:
        ts = int(p[0]); val = float(p[3])
    except ValueError:
        continue
    metric = p[2]
    if metric.startswith("otelcol_exporter_"):
        metric = metric[len("otelcol_exporter_"):]
    q = q_by_ts.setdefault(ts, {"queue_size": 0.0, "queue_capacity": 0.0, "in_flight_requests": 0.0})
    if metric in q:
        q[metric] += val
qpts = sorted((ts, v["queue_size"], v["queue_capacity"], v["in_flight_requests"])
              for ts, v in q_by_ts.items() if meas_start <= ts <= t1)
queue_first = queue_last = queue_max = queue_capacity = queue_inflight_max = None
queue_slope = 0.0
queue_growing = False
if qpts:
    queue_first = qpts[0][1]
    queue_last = qpts[-1][1]
    queue_max = max(x[1] for x in qpts)
    queue_capacity = max(x[2] for x in qpts)
    queue_inflight_max = max(x[3] for x in qpts)
    if len(qpts) >= 3:
        xs = [x[0] - qpts[0][0] for x in qpts]
        ys = [x[1] for x in qpts]
        mx_x = sum(xs) / len(xs); my_y = sum(ys) / len(ys)
        den = sum((x - mx_x) ** 2 for x in xs)
        if den > 0:
            queue_slope = round(sum((x - mx_x) * (y - my_y) for x, y in zip(xs, ys)) / den, 3)
    queue_growing = bool(queue_max and queue_max > 0 and queue_last > queue_first and queue_slope > 0)

import re
m = re.search(r"offered=(\d+) completed=(\d+) errors=(\d+)", line)
offered, completed, errors = (int(m.group(1)), int(m.group(2)), int(m.group(3))) if m else (None, None, None)
stored = rows_after - rows_before
cell = {
    "id": cid, "rate": rate, "run": run, "measured_seconds": measured,
    "offered": offered, "completed": completed, "errors": errors,
    "stored_records": stored, "stored_records_per_s": round(stored / measured, 1),
    "clickhouse_cpu_m_avg": avg(ch), "clickhouse_cpu_m_max": mx(ch), "clickhouse_samples": len(ch),
    "collectors_cpu_m_avg": avg(col), "collectors_cpu_m_max": mx(col), "collector_samples": len(col_by_ts),
    "collectors_pod_cpu_m_avg": avg(col_pod),
    "queue_samples": len(qpts), "queue_size_first": queue_first, "queue_size_last": queue_last,
    "queue_size_max": queue_max, "queue_capacity": queue_capacity, "queue_in_flight_max": queue_inflight_max,
    "queue_slope_per_s": queue_slope, "queue_growing": queue_growing, "drain_seconds": int(drain_secs),
}
with open(cells_path, "a", encoding="utf-8") as f:
    f.write(json.dumps(cell) + "\n")
PY
    if (( $(python3 -c 'import json,sys; d=json.loads(open(sys.argv[1]).read().splitlines()[-1]); c=d["completed"] or 0; e=d["errors"] or 0; r=d["rate"]; print(1 if e*100 > c+e or d["offered"] is None or d["offered"]*100 < r*int(sys.argv[2])*95 else 0)' "$RAW/cells.jsonl" "$DUR_SECS") )); then
      fail "load at $rate records/s had more than 1 % errors or offered less than 95 % of the rate (run $run)"
    fi
  done
done
FINISHED_AT=$(ap9_now)

rc=0
python3 - "$RAW/cells.jsonl" "$OUT/collector-cost.json" "$LABEL" "$RATES" "$RUNS" "$DURATION" "$WARMUP" "$SAMPLE_SECONDS" "$STARTED" "$FINISHED_AT" "${BASELINE:-}" <<'PY' || rc=$?
import json, sys

cells_path, out_path, label, rates, runs, duration, warmup, sample_seconds, started, finished, baseline = sys.argv[1:12]
cells = [json.loads(l) for l in open(cells_path, encoding="utf-8") if l.strip()]
for c in cells:
    c["label"] = label
doc = {
    "suite": "collector-cost", "label": label, "started": started, "finished": finished,
    "settings": {"rates": [int(x) for x in rates.split()], "runs": int(runs), "duration": duration,
                 "warmup": warmup, "sample_seconds": int(sample_seconds)},
    "cells": cells,
}
print()
print("label rate run records/s stored/s ClickHouse CPU m (avg/max) collectors CPU m (avg/max) queue max (first/last) growing drain s")
for c in cells:
    print(f"{label} {c['rate']} {c['run']} {c['offered']}/{c['completed']} {c['stored_records_per_s']} "
          f"{c['clickhouse_cpu_m_avg']}/{c['clickhouse_cpu_m_max']} {c['collectors_cpu_m_avg']}/{c['collectors_cpu_m_max']} "
          f"{c['queue_size_max']} ({c['queue_size_first']}/{c['queue_size_last']}) {c['queue_growing']} {c['drain_seconds']}")

if baseline:
    base = json.load(open(baseline, encoding="utf-8"))
    def mean(cs, rate, key):
        v = [c[key] for c in cs if c["rate"] == rate and c.get(key) is not None]
        return sum(v) / len(v) if v else None
    def pct(new, old):
        if new is None or old is None or old == 0:
            return None
        return round((new - old) / old * 100.0, 1)
    checks = []
    for key, name in (("clickhouse_cpu_m_avg", "ClickHouse CPU"), ("collectors_cpu_m_avg", "collectors CPU")):
        b50, n50 = mean(base.get("cells", []), 50, key), mean(cells, 50, key)
        if b50 is not None and n50 is not None:
            d = pct(n50, b50)
            ok = d is not None and d <= 20.0
            checks.append({"check": name + " at 50 records/s", "baseline_m": round(b50, 3), "current_m": round(n50, 3),
                           "change_pct": d, "limit": "<= +20 %", "pass": ok})
            print(f"LIMIT {'pass' if ok else 'FAIL'}: {name} at 50 records/s {b50:.1f} -> {n50:.1f} m ({d:+.1f} %; limit +20 %)")
    n500 = [c for c in cells if c["rate"] == 500]
    if n500:
        growing = any(c["queue_growing"] for c in n500)
        maxq = max((c["queue_size_max"] or 0) for c in n500)
        ok = not growing
        checks.append({"check": "collector queue at 500 records/s", "queue_max": maxq, "growing": growing,
                       "queue_capacity": max((c["queue_capacity"] or 0) for c in n500),
                       "limit": "not growing", "pass": ok})
        print(f"LIMIT {'pass' if ok else 'FAIL'}: collector queue at 500 records/s {'grew' if growing else 'did not grow'} "
              f"(max {maxq}, capacity {max((c['queue_capacity'] or 0) for c in n500)})")
    doc["limits"] = {"baseline": baseline, "checks": checks, "pass": all(c["pass"] for c in checks)}
    print(f"LIMIT verdict: {'pass' if doc['limits']['pass'] else 'FAIL'}")

json.dump(doc, open(out_path, "w", encoding="utf-8"), indent=2)
print(f"wrote {out_path}")
if baseline and not doc.get("limits", {}).get("pass", True):
    sys.exit(1)
PY
FINISHED=1
exit "$rc"
