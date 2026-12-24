#!/usr/bin/env bash
# The times in which audit records can be missing (issue 1136), on an installed candidate cluster of this test with the
# audit trail on (values-kind defaults): clean restarts give no record, a killed gateway gives one, a killed collector
# gives one, and a restart of the console gives no second one.
# Run as one locked unit on your own cluster:
#   lockf /tmp/ambit-kind.lock sh -c 'make image install && test/audit-gaps.sh'
# KUBECONFIG names the kubeconfig file of the cluster. Settings: ROUNDS (10 clean restarts of each part), SETTLE (45 s
# to wait for a record that must not come).
set -euo pipefail
cd "$(dirname "$0")/.."
NS=${1:-ambit-system}
[[ -s "${KUBECONFIG:-}" ]] || { echo "FAIL audit-gaps.sh: KUBECONFIG must name the kubeconfig file of the cluster under test" >&2; exit 2; }
AMBIT_ALLOW_DEFAULT_PORT=1 # no request goes to a host port: everything is read with kubectl
# shellcheck disable=SC1091
source test/lib.sh
# shellcheck disable=SC1091
source test/lib-ap9.sh
ap9_require_kind_cluster
export OPENROUTER_KEY_FILE=/nonexistent
ROUNDS=${ROUNDS:-10}
SETTLE=${SETTLE:-45}

since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
# records PART: "part reason" of each record written since the start, one line for each record id.
records() {
  ap9_ch "SELECT concat(any(LogAttributes['ambit.gap.part']), ' ', any(LogAttributes['ambit.gap.reason'])) FROM otel.otel_logs
    WHERE LogAttributes['ambit.kind'] = 'audit-gap' AND Timestamp >= parseDateTime64BestEffort('$since', 9) GROUP BY LogAttributes['ambit.gap.id'] ORDER BY min(Timestamp)"
}
# waiting: how many records the console holds that no collector has taken yet.
waiting() {
  kubectl -n "$NS" get configmap ambit-audit-gaps -o jsonpath='{.data.state\.json}' |
    python3 -c 'import json, sys; s = json.load(sys.stdin); print(sum(not g.get("sent") for g in s.get("gaps", [])) + ("down" in s))'
}
expect() { # check, expected lines
  sleep "$SETTLE"
  local got held
  got=$(records) || fail "$1: ClickHouse did not answer"
  held=$(waiting) || fail "$1: the ConfigMap ambit-audit-gaps cannot be read"
  [[ "$got" == "$2" && "$held" == 0 ]] || fail "$1: records [$got] (want [$2]), waiting in the console: $held"
}
rollout() {
  kubectl -n "$NS" rollout status "$1" --timeout=300s >/dev/null || fail "$2: $1 did not become ready"
  # rollout status returns while the old pods still end, and the next step restarts ClickHouse at once
  wait_for 120 "[[ -z \"\$(kubectl -n $NS get pods -o jsonpath='{.items[*].metadata.deletionTimestamp}')\" ]]" || fail "$2: old pods of $1 did not end"
  sleep 3 # a collector that ended at most 2 s before ClickHouse goes away counts as store-away
}
exists() { kubectl -n "$NS" get "$1" >/dev/null 2>&1; }

parts=()
for w in deploy/ambit deploy/ambit-public deploy/ambit-guard deploy/ambit-controller deploy/ambit-auth deploy/ambit-otel-collector statefulset/ambit-clickhouse deploy/ambit-console; do
  if exists "$w"; then parts+=("$w"); rollout "$w" 0; fi
done
for w in deploy/ambit deploy/ambit-otel-collector deploy/ambit-console; do
  exists "$w" || fail "0: $w is missing: this test needs an install with the audit trail on"
done
echo "parts: ${parts[*]}"
wait_for 90 "kubectl -n $NS get configmap ambit-audit-gaps" || fail "0: the console did not write the ConfigMap ambit-audit-gaps"

for i in $(seq 1 "$ROUNDS"); do
  for w in "${parts[@]}"; do
    kubectl -n "$NS" rollout restart "$w" >/dev/null || fail "1: restart of $w"
    rollout "$w" 1
    # a collector that stops up to 45 s after ClickHouse is ready again gives a store-away record
    [[ "$w" != statefulset/* ]] || sleep 45
  done
  echo "clean restart $i of $ROUNDS done"
done
expect "1: $ROUNDS clean restarts of each part must give no record" ""
pass "1 $ROUNDS clean restarts of each part gave no record"

kill_part() { # component, check
  local pod old
  pod=$(ap9_pod_for "$1")
  [[ -n "$pod" ]] || fail "$2: no running pod of the $1"
  old=$(ap9_restarts "$pod")
  ap9_crictl_kill "$pod" || fail "$2: crictl kill on $pod failed"
  ap9_wait_restarted "$pod" "$old" 120 || fail "$2: $pod did not restart"
}

kill_part gateway 2
expect "2: a killed gateway must give one record" "gateway unclean-stop"
pass "2 a killed gateway gave one record"

kill_part collector 3
expect "3: a killed collector must give one record" "gateway unclean-stop
collector unclean-stop"
pass "3 a killed collector gave one record"

kubectl -n "$NS" rollout restart deploy/ambit-console >/dev/null
rollout deploy/ambit-console 4
expect "4: a restart of the console must give no second record" "gateway unclean-stop
collector unclean-stop"
pass "4 a restart of the console gave no second record"

done_step audit-gaps
