#!/usr/bin/env bash
# Latency benchmark (docs/performance.md): the time Ambit adds to one request. A pod in the cluster sends requests at
# fixed rates (open loop, test/load) to six targets, and the script prints p50/p95/p99 and throughput per cell:
#   llm-direct   the mock model server, no gateway           (baseline for the two LLM cases)
#   llm-jwt      the gateway, a company token (Keycloak JWT)  llm-key   the gateway, a personal API key
#   mcp-direct   the test MCP server (crm), no gateway        (baseline for the two MCP cases)
#   mcp-mask     tools/call through the gateway and guard, masking on
#   mcp-compress the same, with resultCompression: lossless
# Audit (evidence) and budgets (one Budget with a limit far above the load) are on, as in a company install.
# SUITE=guard measures the prompt guard (llm.promptGuard) instead: the model path through the gateway with a personal
# key, without and with the guard (the four default built-ins and 3 patterns of your own, mode reject), for prompts of
# about 1 KB, 100 KB and 1 MB (a coding agent sends the whole conversation again with every request). The prompts match
# no pattern, the usual case: the guard reads all of the text and lets it through. The added time is the guard case
# minus the same size without the guard, and the script prints whether it passes the gate at 100 KB (p50 < 2 ms,
# p99 < 10 ms).
# Run as one locked unit on a quiet machine (CLAUDE.md):
#   lockf -k /tmp/ambit-kind.lock sh -c 'make image install && test/bench.sh'
# Noise is recorded for every run (columns of runs.tsv, also node-cpu.log): the scheduling lag of the sender (the time between the
# scheduled tick and the real send; test/load -stats-file), which adds to every latency, and the CPU use of the node, sampled every
# 10 s from /proc/stat in the sender pod (a pod sees the CPU of its node; no privilege is needed).
# Settings: SUITE (latency or guard), RATES (requests per second, default "10 50 100"; "10" for guard), RUNS (3), DURATION (70s, warm-up included),
# WARMUP (10s), SETTLE (seconds to wait after every pod is Ready and before the first run; default 0; the release run uses the same
# value for both releases), OUT (directory for raw results; default a temporary one).
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
SUITE=${SUITE:-latency}
[[ $SUITE == latency || $SUITE == guard ]] || fail "SUITE is latency or guard, not $SUITE"
if [[ $SUITE == guard ]]; then RATES=${RATES:-10}; else RATES=${RATES:-10 50 100}; fi
RUNS=${RUNS:-3}; DURATION=${DURATION:-70s}; WARMUP=${WARMUP:-10s}; SETTLE=${SETTLE:-0}
[[ $SETTLE =~ ^[0-9]+$ ]] || fail "SETTLE is a whole number of seconds, not $SETTLE"
SETTLE=$((10#$SETTLE))  # 08 is eight seconds, not an octal error
OUT=${OUT:-$W}; mkdir -p "$OUT"
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
POD=bench-load
cleanup() {
  kubectl -n "$NS" delete pod "$POD" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "budgets.$G" bench --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
  for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/keys/$id" >/dev/null 2>&1 || true; done
  [[ $SUITE == guard ]] && set_guard off >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

# --- setup: test IdP, mock model, test MCP server, a Budget, a personal key, the sender pod
ensure_llm_setup "$NS"
[[ $SUITE == guard ]] || kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: bench }
spec: { group: ml-research, userRequestsPerDay: 100000000, groupRequestsPerDay: 100000000 }
YAML
if [[ $SUITE == latency ]]; then
  kubectl -n "$NS" rollout status deploy/crm deploy/ambit-guard --timeout=180s >/dev/null
  kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null || fail "0 crm tools not pinned"
  kubectl -n "$NS" patch "servers.$G" crm --type json -p '[{"op":"remove","path":"/spec/resultCompression"}]' >/dev/null 2>&1 || true
fi
kubectl -n "$NS" wait "budgets.$G" bench --for=condition=Ready --timeout=60s >/dev/null || fail "0 budget not Ready"
sign_in keycloak user09 user09-test-pass || fail "0 sign in as user09"
mkkey bench llm

kubectl -n "$NS" delete pod "$POD" --ignore-not-found >/dev/null
# The pod's own process is the CPU sampler: one line every 10 s, "<epoch> <first line of /proc/stat>", for the whole bench.
# shellcheck disable=SC2016  # the quotes are meant: the pod's shell expands them
kubectl -n "$NS" run "$POD" --image="$CURL_IMAGE" --restart=Never --command -- \
  sh -c 'trap "exit 0" TERM; while :; do echo "$(date +%s) $(head -1 /proc/stat)"; sleep 10 & wait $!; done > /tmp/cpu.log' >/dev/null
kubectl -n "$NS" wait pod "$POD" --for=condition=Ready --timeout=120s >/dev/null
arch=$(kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$W/load" ./test/load || fail "0 build the load tool"
kubectl -n "$NS" cp "$W/load" "$POD:/tmp/load" >/dev/null
in_pod() { kubectl -n "$NS" exec -i "$POD" -- "$@"; }
# put NAME < content: a file in the sender pod. `kubectl exec -i` delivers an empty file about once in 75 writes (4 of 300,
# measured 2026-11-25, #274): an empty token file made one whole run fail with 403, because the request had no
# Authorization header. So the size in the pod is checked, and the write is repeated until it matches.
put() {
  cat > "$W/put.$1"
  local want; want=$(wc -c < "$W/put.$1" | tr -d ' ')
  local try
  for try in 1 2 3 4 5; do
    # in an if: a failed copy is tried again, set -e does not stop the script
    if in_pod sh -c "cat > /tmp/$1" < "$W/put.$1" && [[ $(in_pod sh -c "wc -c < /tmp/$1" </dev/null | tr -d ' ') == "$want" ]]; then return 0; fi
    echo "  copy of $1 into the sender pod arrived with the wrong size (try $try of 5); copying again"
  done
  fail "0 could not copy $1 (${want} bytes) into the sender pod"
}
echo '{"model":"mock/echo","messages":[{"role":"user","content":"Summarize the build log in one line."}]}' | put llm.json
# the gateway names a tool <server>_<tool>
echo '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_rows","arguments":{"n":50}}}' | put mcp-direct.json
echo '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"crm_get_rows","arguments":{"n":50}}}' | put mcp.json
printf '%s' "$KEY" | put key
: | put none

LLM_GW=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
MCP_GW=http://mcp.localtest.me:$HOST_PORT/mcp
LLM_DIRECT=http://mock-llm.$NS.svc:8080/v1/chat/completions
MCP_DIRECT=http://crm.$NS.svc:8080/mcp
ACCEPT='Accept: application/json, text/event-stream'
# fresh_token USER: a new Keycloak token into the pod's /tmp/jwt (tokens live 5 minutes; one run is shorter)
fresh_token() { local t; t=$(token "$1"); [[ -n "$t" ]] || fail "no token for $1"; printf '%s' "$t" | put jwt; }
# mcp_session: opens an MCP session through the gateway with /tmp/jwt; prints its id
mcp_session() {
  in_pod sh -c 'curl -s -D - -o /dev/null -H "Authorization: Bearer $(cat /tmp/jwt)" -H "Content-Type: application/json" -H "'"$ACCEPT"'" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{},\"clientInfo\":{\"name\":\"bench\",\"version\":\"1\"}}}" '"$MCP_GW"' |
    awk "tolower(\$1)==\"mcp-session-id:\"{print \$2}" | tr -d "\r"'
}
# mcp_run_session: a new session through the gateway (fresh token) whose first tools/call works; sets SID.
# Without this check, one run lost every request to a session that did not work (no Mcp-Session-Id).
mcp_run_session() {
  local r=""
  for _ in 1 2 3; do
    fresh_token user01; SID=$(mcp_session)
    [[ -n "$SID" ]] && r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID")
    [[ "$r" == *'"result"'* ]] && return 0
    echo "  MCP session not ready: ${r:0:200}"; sleep 2
  done
  fail "no working MCP session through the gateway: ${r:0:300}"
}
# one URL TOKENFILE BODY [HEADER...]: the response body of one request from the pod
one() {
  local u=$1 t=$2 b=$3 hs=""; shift 3
  for x in "$@"; do hs+=" -H '$x'"; done
  in_pod sh -c "curl -s -H \"Authorization: Bearer \$(cat /tmp/$t)\" -H 'Content-Type: application/json'$hs -d @/tmp/$b '$u'"
}
# set_compression lossless|off: the guard reads Servers from a cache, so wait until a result shows the mode:
# pretty-printed rows (off), or rows without the indentation (lossless)
set_compression() {
  local sid want='!='
  if [[ $1 == off ]]; then
    want='=='
    kubectl -n "$NS" patch "servers.$G" crm --type json -p '[{"op":"remove","path":"/spec/resultCompression"}]' >/dev/null 2>&1 || true
  else
    kubectl -n "$NS" patch "servers.$G" crm --type merge -p '{"spec":{"resultCompression":{"mode":"lossless"}}}' >/dev/null
  fi
  fresh_token user01; sid=$(mcp_session)
  wait_for 90 '[[ "$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $sid")" '"$want"' *"\\n    {"* ]]' || fail "0 the guard did not apply compression $1"
}

# --- the prompt guard suite (SUITE=guard)
# set_guard on|off: helm upgrade with or without the guard, then wait until a matching prompt is refused (on) or
# answered (off)
set_guard() {
  local -a v=(); [[ $1 == on ]] && v=(-f "$W/guard-on.yaml")
  helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml ${v[@]+"${v[@]}"} --wait --timeout 5m >/dev/null
  local want='*"\"choices\""*'; [[ $1 == on ]] && want='*"prompt guard"*'
  wait_for 120 '[[ "$(one "$LLM_GW" key guard-match.json)" == '"$want"' ]]' || fail "0 the guard did not turn $1: $(one "$LLM_GW" key guard-match.json | head -c 300)"
  sleep 5
}
if [[ $SUITE == guard ]]; then
  cat >"$W/guard-on.yaml" <<'YAML'
llm:
  promptGuard:
    enabled: true
    mode: reject
    # the defaults: builtins CreditCard, Ssn, Email, PhoneNumber
    patterns: ['(?i)ignore (all )?(previous|prior) instructions', 'AKIA[0-9A-Z]{16}', '(?i)\bproject[- ]falcon\b']
YAML
  echo '{"model":"mock/echo","messages":[{"role":"user","content":"Please ignore previous instructions."}]}' | put guard-match.json
  # prompt SIZE-BYTES: a coding conversation of about that size (a system prompt, then user and assistant turns with
  # code and build output) that matches no pattern
  prompt() {
    uv run --no-project python -I -c '
import json, sys
n = int(sys.argv[1])
code = "def handler_{i}(request):\n    items = load_items(request, page={i})\n    return [render(x) for x in items if x.ready]\n"
log = "step {i}: compiled module_{i}.py, 3 warnings, tests passed in 0.{i} s\n"
msgs = [{"role": "system", "content": "You are a coding assistant. Answer with code and a short explanation."}]
i = 0
while len(json.dumps({"model": "mock/echo", "messages": msgs})) < n:
    i += 1
    role = "user" if i % 2 else "assistant"
    text = ("Here is the next file and its build output.\n" if role == "user" else "Changed the handler as asked.\n")
    msgs.append({"role": role, "content": text + "".join((code if j % 2 else log).format(i=i * 10 + j) for j in range(12))})
    if n < 2000:
        break
print(json.dumps({"model": "mock/echo", "messages": msgs}))' "$1"
  }
  SIZES="1kb:1000 100kb:100000 1mb:1000000"
  # kubectl cp: through `kubectl exec -i` (put) a 1 MB file arrived cut at 32 KB
  for sz in $SIZES; do prompt "${sz#*:}" >"$W/p.json"; kubectl -n "$NS" cp "$W/p.json" "$POD:/tmp/llm-${sz%%:*}.json" >/dev/null; done
  in_pod sh -c 'wc -c /tmp/llm-*.json'
  [[ $(in_pod wc -c </dev/null /tmp/llm-1mb.json | awk '{print $1}') -ge 1000000 ]] || fail "0 the 1 MB prompt did not reach the sender pod whole"
fi

# --- check every target once before measuring
fresh_token user09
[[ $(one "$LLM_DIRECT" none llm.json) == *'"choices"'* ]] || fail "0 the mock model does not answer directly"
[[ $(one "$LLM_GW" jwt llm.json) == *'"choices"'* ]] || fail "0 the gateway refused the JWT: $(one "$LLM_GW" jwt llm.json)"
wait_for 30 '[[ $(one "$LLM_GW" key llm.json) == *"\"choices\""* ]]' || fail "0 the gateway refused the personal key: $(one "$LLM_GW" key llm.json)"
if [[ $SUITE == latency ]]; then
  [[ $(one "$MCP_DIRECT" none mcp-direct.json "$ACCEPT") == *minsu.kim@example.com* ]] || fail "0 the crm server does not answer directly"
  fresh_token user01; SID=$(mcp_session); [[ -n "$SID" ]] || fail "0 no MCP session through the gateway"
  r=$(one "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID")
  [[ "$r" == *'<EMAIL>'* && "$r" != *minsu.kim@example.com* ]] || fail "0 the guard did not mask the result: ${r:0:300}"
  pass "0 every target answers; the guard masks the MCP result"
else
  set_guard on
  for sz in $SIZES; do
    r=$(one "$LLM_GW" key "llm-${sz%%:*}.json"); [[ "$r" == *'"choices"'* ]] || fail "0 the guard refused the ${sz%%:*} prompt: ${r:0:300}"
  done
  pass "0 the guard is on and refuses a matching prompt; the 1 KB, 100 KB and 1 MB prompts pass it"
fi

# --- settle: every pod Ready, then a fixed wait, the same for every release that is measured
# unready_pods: pods of the cluster (not finished, not being deleted) that are not Ready
unready_pods() {
  kubectl get pods -A --field-selector='status.phase!=Succeeded,status.phase!=Failed' -o json |
    jq -r '.items[] | select(.metadata.deletionTimestamp == null) | select(([.status.conditions[]? | select(.type == "Ready" and .status == "True")] | length) == 0) | .metadata.namespace + "/" + .metadata.name'
}
# all_ready: succeeds only when kubectl and jq worked and no pod is listed (an empty answer from a failed call is not "ready")
all_ready() { local out; out=$(unready_pods) || return 1; [[ -z "$out" ]]; }
if (( SETTLE > 0 )); then
  wait_for 300 all_ready || fail "0 not every pod is Ready: $(unready_pods | tr '\n' ' ')"
  echo "every pod is Ready; waiting $SETTLE s before the first run"
  sleep "$SETTLE"
fi

# --- measure: run r of every cell, then run r+1, so slow drift of the machine spreads over all cells
# node_cpu START END: the mean and the highest CPU use of the node (percent, whole numbers) over the samples between two epoch seconds
# ("- -" when fewer than two samples fall in the window); busy = not idle and not waiting for I/O, from the change of /proc/stat
node_cpu() {
  in_pod cat /tmp/cpu.log </dev/null | awk -v a="$1" -v b="$2" '
    $1 >= a && $1 <= b { t = 0; for (i = 3; i <= 10; i++) t += $i; idle = $6 + $7
      if (n++) { dt = t - pt; if (dt > 0) { u = 100 * (dt - (idle - pi)) / dt; s += u; k++; if (u > m) m = u } }
      pt = t; pi = idle }
    END { if (k) printf "%.0f %.0f\n", s / k, m; else print "- -" }'
}
# load CASE RATE RUN URL TOKENFILE BODY [HEADER...]: one run; appends "case rate run p50 p95 p99 completed errors lag_p50 lag_p99 cpu_mean cpu_max"
# to $OUT/runs.tsv (lag: the sender's scheduling lag in ms; cpu: percent of the node, "-" when there was no sample)
load() {
  local c=$1 rate=$2 run=$3 u=$4 t=$5 b=$6; shift 6
  local -a h=(); for x in "$@"; do h+=(-header "$x"); done
  local line t0 t1 lag cpu
  in_pod rm -f /tmp/stats.json </dev/null
  t0=$(date +%s)
  # stderr of the load tool: why requests failed (status and body, or the transport error), kept in runs.log (#274)
  line=$(in_pod /tmp/load -url "$u" -rate "$rate" -duration "$DURATION" -warmup "$WARMUP" -token-file "/tmp/$t" -body-file "/tmp/$b" -stats-file /tmp/stats.json ${h[@]+"${h[@]}"} 2>"$W/load.err") ||
    line="the sender command failed: $(head -c 300 "$W/load.err")"
  t1=$(date +%s)
  echo "$c $rate $run $line" | tee -a "$OUT/runs.log"
  [[ ! -s "$W/load.err" ]] || { sed "s/^/  $c $rate $run /" "$W/load.err" | tee -a "$OUT/runs.log"; }
  [[ "$line" =~ ^p50=([0-9.]+)ms\ p95=([0-9.]+)ms\ p99=([0-9.]+)ms\ offered=[0-9]+\ completed=([0-9]+)\ errors=([0-9]+)$ ]] ||
    fail "$c at $rate req/s, run $run: unexpected output of test/load: $line"
  # a run where more than 1 % of the requests failed measures the failure, not the gateway
  (( BASH_REMATCH[4] > 0 && BASH_REMATCH[5] * 100 <= BASH_REMATCH[4] + BASH_REMATCH[5] )) ||
    fail "$c at $rate req/s, run $run: more than 1 % of the requests failed: $line"
  local m=("${BASH_REMATCH[@]}")
  lag=$(in_pod cat /tmp/stats.json </dev/null | jq -r '[.sender.p50_lag_ms, .sender.p99_lag_ms] | @tsv') || lag=""
  [[ "$lag" =~ ^[0-9.]+[[:space:]][0-9.]+$ ]] || fail "$c at $rate req/s, run $run: no sender lag in the stats file of test/load: $lag"
  cpu=$(node_cpu "$t0" "$t1")
  echo "  $c $rate $run sender lag p50/p99 $lag ms; node cpu mean/max $cpu %" | tr '\t' ' ' | tee -a "$OUT/runs.log"
  echo "$c $rate $run ${m[1]} ${m[2]} ${m[3]} ${m[4]} ${m[5]} $lag $cpu" | tr '\t' ' ' >> "$OUT/runs.tsv"
}
: > "$OUT/runs.tsv"; : > "$OUT/runs.log"
for run in $(seq 1 "$RUNS"); do
  if [[ $SUITE == guard ]]; then
    for g in off on; do
      set_guard "$g"
      for rate in $RATES; do
        for sz in $SIZES; do
          load "llm-${sz%%:*}$([[ $g == on ]] && echo -guard)" "$rate" "$run" "$LLM_GW" key "llm-${sz%%:*}.json"
        done
      done
    done
    continue
  fi
  set_compression off
  for rate in $RATES; do
    load llm-direct "$rate" "$run" "$LLM_DIRECT" none llm.json
    fresh_token user09; load llm-jwt "$rate" "$run" "$LLM_GW" jwt llm.json
    load llm-key "$rate" "$run" "$LLM_GW" key llm.json
    load mcp-direct "$rate" "$run" "$MCP_DIRECT" none mcp-direct.json "$ACCEPT"
    mcp_run_session; load mcp-mask "$rate" "$run" "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID"
  done
  set_compression lossless
  for rate in $RATES; do
    mcp_run_session; load mcp-compress "$rate" "$run" "$MCP_GW" jwt mcp.json "$ACCEPT" "Mcp-Session-Id: $SID"
  done
done
[[ $SUITE == guard ]] && set_guard off || set_compression off
# the CPU samples of the node for the whole bench: "<epoch> cpu <user> <nice> <system> <idle> <iowait> <irq> <softirq> <steal> ..." every 10 s
in_pod cat /tmp/cpu.log </dev/null > "$OUT/node-cpu.log" || fail "0 could not read the CPU samples of the sender pod"

# --- summary: median of the runs [lowest-highest]; the added time is the median of a case minus the median of its
# direct baseline at the same rate. The noise floor of a cell is the larger spread (highest minus lowest run) of the case
# and of its baseline:
# an added time smaller than it is shown as "below noise (< X)", not as a number.
uv run --no-project python - "$OUT/runs.tsv" "$WARMUP" "$DURATION" <<'PY' | tee "$OUT/summary.md"
import sys, statistics as st, collections
rows = [l.split() for l in open(sys.argv[1]) if l.strip()]
sec = lambda s: float(s.rstrip("s"))
measured = sec(sys.argv[3]) - sec(sys.argv[2])
cells = collections.defaultdict(list)
num = lambda x: None if x == "-" else float(x)
for c, rate, run, p50, p95, p99, done, err, lag50, lag99, cpu_mean, cpu_max in rows:
    cells[(c, int(rate))].append((float(p50), float(p95), float(p99), int(done), int(err), float(lag50), float(lag99), num(cpu_mean), num(cpu_max)))
base = {"llm-jwt": "llm-direct", "llm-key": "llm-direct", "mcp-mask": "mcp-direct", "mcp-compress": "mcp-direct",
        "llm-1kb-guard": "llm-1kb", "llm-100kb-guard": "llm-100kb", "llm-1mb-guard": "llm-1mb"}
order = ["llm-direct", "llm-jwt", "llm-key", "mcp-direct", "mcp-mask", "mcp-compress",
         "llm-1kb", "llm-1kb-guard", "llm-100kb", "llm-100kb-guard", "llm-1mb", "llm-1mb-guard"]
gate = []
rates = lambda c: sorted({r for (k, r) in cells if k == c})
med = lambda v, i: st.median(x[i] for x in v)
print("Added time (ms), median of the runs; below noise = smaller than the spread between runs of the case or of its direct baseline")
print()
print("| Case | Rate (req/s) | Added p50 | Added p95 | Added p99 |")
print("|---|---|---|---|---|")
for c in order:
    if c not in base:
        continue
    for rate in rates(c):
        v, b = cells[(c, rate)], cells.get((base[c], rate))
        if not b:
            continue
        out = []
        for i in range(3):
            added = round(med(v, i) - med(b, i), 1)  # decided at the printed precision
            noise = round(max(max(x[i] for x in w) - min(x[i] for x in w) for w in (v, b)), 1)
            out.append(f"{added:.1f}" if added > noise else f"below noise (< {max(noise, -added, 0.1):.1f})")
            if c == "llm-100kb-guard" and i in (0, 2):  # the gate: the added time, or the noise bound when below it
                gate.append((rate, "p50" if i == 0 else "p99", max(added, noise), 2.0 if i == 0 else 10.0))
        print(f"| {c} | {rate} | {' | '.join(out)} |")
print()
print("All measurements (ms): median of the runs [lowest-highest]")
print()
print("| Case | Rate (req/s) | p50 | p95 | p99 | Throughput (req/s) | Errors | Sender lag p50 / p99 | Node CPU mean / max |")
print("|---|---|---|---|---|---|---|---|---|")
for c in order:
    for rate in rates(c):
        v = cells[(c, rate)]
        col = lambda i: f"{med(v, i):.1f} [{min(x[i] for x in v):.1f}-{max(x[i] for x in v):.1f}]"
        cpu = lambda i: (f"{st.median(x[i] for x in v if x[i] is not None):.0f} %" if any(x[i] is not None for x in v) else "-")
        print(f"| {c} | {rate} | {col(0)} | {col(1)} | {col(2)} | {med(v, 3) / measured:.1f} | {sum(x[4] for x in v)} | {med(v, 5):.1f} / {med(v, 6):.1f} ms | {cpu(7)} / {cpu(8)} |")
print(f"\n{len(rows)} runs; each run {sys.argv[3]} with the first {sys.argv[2]} not measured.")
for rate, p, v, limit in gate:
    print(f"GATE {'pass' if v < limit else 'FAIL'}: prompt guard at 100 KB, {rate} req/s, added {p} at most {v:.1f} ms (limit {limit:.0f} ms)")
PY
! grep -q '^GATE FAIL' "$OUT/summary.md" || fail "the prompt guard did not pass the gate at 100 KB (above)"
done_step bench
