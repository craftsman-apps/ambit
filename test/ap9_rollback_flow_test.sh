#!/usr/bin/env bash
# Script-level tests of the Helm rollback retry flow (helm_rollback_try in test/lib-ap9.sh) with a stub helm and
# kubectl: plain success, Helm 4 field conflict then a successful --force-conflicts retry, Helm 4 field conflict
# whose forced retry also fails, Helm 4 controller-policy conflict handled with the documented controller steps
# (no force), Helm 3 (no force), the documented Helm 3 "invalid ownership metadata" error on the controller-written
# access-log policy (controller steps then plain retry, no force), and failed controller steps (no delete, no retry).
# No cluster is touched.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
ROOT=$PWD
# shellcheck disable=SC1091
source test/lib-ap9.sh
stub=$(mktemp -d); trap 'rm -rf "$stub"' EXIT
cat > "$stub/helm" <<'HELM'
#!/bin/sh
echo "$*" >> "$CALLS"
case "${STUB_MODE:-plain-ok}" in
  plain-ok) echo "Rollback was a success! Happy Helming!"; exit 0 ;;
  conflict-force-ok)
    case " $* " in *" --force-conflicts "*) echo "Rollback was a success! Happy Helming!"; exit 0 ;; esac
    cat "$CONFLICT_LOG"; exit 1 ;;
  conflict-force-fail) cat "$CONFLICT_LOG"; exit 1 ;;
  controller-then-ok)
    if [ ! -f "$MARKER" ]; then touch "$MARKER"; cat "$CONFLICT_LOG"; exit 1; fi
    echo "Rollback was a success! Happy Helming!"; exit 0 ;;
  *) exit 1 ;;
esac
HELM
cat > "$stub/kubectl" <<'KUBECTL'
#!/bin/sh
echo "$*" >> "$KUBE_CALLS"
if [ -n "${STUB_KUBE_FAIL:-}" ]; then
  case "$*" in
    *"$STUB_KUBE_FAIL"*) echo "stub kubectl failure on: $*" >&2; exit 1 ;;
  esac
fi
case "$*" in
  *"-o json"*) echo '{"items":[]}' ;;
esac
exit 0
KUBECTL
chmod +x "$stub/helm" "$stub/kubectl"
export PATH=$stub:$PATH

fails=0
check() { [[ "$2" == "$3" ]] || { echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); }; }
check_contains() { [[ "$2" == *"$3"* ]] || { echo "FAIL $1: '$2' lacks '$3'"; fails=$((fails + 1)); }; }
check_exists() { [[ -e "$2" ]] || { echo "FAIL $1: $2 does not exist"; fails=$((fails + 1)); }; }
check_missing() { [[ ! -e "$2" ]] || { echo "FAIL $1: $2 exists"; fails=$((fails + 1)); }; }

setup() { # scenario mode conflict_log
  local dir="$stub/$1"
  mkdir -p "$dir/logs"
  RAW="$dir" NS=ambit-system HELM_MAJOR=${HELM_MAJOR:-4} HELM_TIMEOUT=10s
  export RAW NS HELM_MAJOR HELM_TIMEOUT
  export CALLS="$dir/helm.calls" KUBE_CALLS="$dir/kube.calls"
  export STUB_MODE=$2 CONFLICT_LOG=${3:-$ROOT/test/ap9/helm-conflict-release.log} STUB_KUBE_FAIL=${4:-}
  export MARKER="$dir/marker"
  : > "$CALLS"; : > "$KUBE_CALLS"
}

# 1 · plain success: no conflict, no forced attempt
setup plain plain-ok
helm_rollback_try ambit 1 || true
check "plain: final rc" "$RO_FINAL_RC" 0
check "plain: plain rc" "$RO_PLAIN_RC" 0
check "plain: forced attempted" "$RO_FORCED_ATTEMPTED" false
check_missing "plain: forced log" "$RAW/logs/helm-rollback-ambit-forced.log"
check_contains "plain: no --force-conflicts in helm calls" "$(cat "$CALLS")" "rollback ambit 1 -n ambit-system --wait --timeout 10s"
check "plain: forced flag not used" "$(grep -c -- --force-conflicts "$CALLS")" 0

# 2 · release-owned field conflict then successful --force-conflicts retry
setup retry-ok conflict-force-ok
helm_rollback_try ambit 1 || true
check "retry-ok: final rc" "$RO_FINAL_RC" 0
check "retry-ok: plain rc" "$RO_PLAIN_RC" 1
check "retry-ok: forced attempted" "$RO_FORCED_ATTEMPTED" true
check "retry-ok: forced rc" "$RO_FORCED_RC" 0
check "retry-ok: force used once" "$(grep -c -- --force-conflicts "$CALLS")" 1
check_exists "retry-ok: forced log" "$RAW/logs/helm-rollback-ambit-forced.log"
check_exists "retry-ok: plain conflict classification" "$RAW/logs/helm-rollback-ambit-plain-conflicts.json"
check_exists "retry-ok: snapshot before plain" "$RAW/controller-fields-before-plain-ambit.json"
check_exists "retry-ok: snapshot after plain" "$RAW/controller-fields-after-plain-ambit.json"
check_exists "retry-ok: snapshot before forced" "$RAW/controller-fields-before-forced-ambit.json"
check "retry-ok: release_owned_only" "$(python3 -c 'import json,sys; print(str(json.load(open(sys.argv[1]))["release_owned_only"]).lower())' "$RAW/logs/helm-rollback-ambit-plain-conflicts.json")" true

# 3 · release-owned field conflict whose forced retry also fails: attempted but failed
setup retry-fail conflict-force-fail
helm_rollback_try ambit 1 || true
check "retry-fail: final rc" "$RO_FINAL_RC" 1
check "retry-fail: plain rc" "$RO_PLAIN_RC" 1
check "retry-fail: forced attempted" "$RO_FORCED_ATTEMPTED" true
check "retry-fail: forced rc" "$RO_FORCED_RC" 1
check "retry-fail: force used once" "$(grep -c -- --force-conflicts "$CALLS")" 1

# 4 · controller-policy conflict: documented controller steps, then plain retry succeeds; no force
setup controller controller-then-ok "$ROOT/test/ap9/helm-conflict-controller.log"
helm_rollback_try ambit 1 || true
check "controller: final rc" "$RO_FINAL_RC" 0
check "controller: plain rc" "$RO_PLAIN_RC" 1
check "controller: steps run" "$RO_CONTROLLER_STEPS" true
check "controller: plain retry rc" "$RO_PLAIN2_RC" 0
check "controller: forced attempted" "$RO_FORCED_ATTEMPTED" false
check "controller: no force used" "$(grep -c -- --force-conflicts "$CALLS")" 0
check_contains "controller: scale controller to 0" "$(cat "$KUBE_CALLS")" "scale deployment/ambit-controller --replicas=0"
check_contains "controller: wait pod deleted" "$(cat "$KUBE_CALLS")" "wait pod -l app.kubernetes.io/name=ambit-controller --for=delete"
check_contains "controller: delete access-log policy" "$(cat "$KUBE_CALLS")" "delete agentgatewaypolicy ambit-access-log"
check_exists "controller: steps log" "$RAW/logs/helm-rollback-ambit-controller-steps.log"
check_exists "controller: plain retry log" "$RAW/logs/helm-rollback-ambit-plain2.log"
check "controller: two plain helm calls" "$(grep -c '^rollback ' "$CALLS")" 2

# 5 · Helm 3 with a conflict is not forced
setup helm3 conflict-force-ok
HELM_MAJOR=3 helm_rollback_try ambit 1 || true
check "helm3: final rc" "$RO_FINAL_RC" 1
check "helm3: forced attempted" "$RO_FORCED_ATTEMPTED" false
check "helm3: no force used" "$(grep -c -- --force-conflicts "$CALLS")" 0

# 6 · conflict with an unhandled manager/object is not forced
setup unhandled conflict-force-ok "$ROOT/test/ap9/helm-conflict-other.log"
helm_rollback_try ambit 1 || true
check "unhandled: final rc" "$RO_FINAL_RC" 1
check "unhandled: forced attempted" "$RO_FORCED_ATTEMPTED" false
check "unhandled: no force used" "$(grep -c -- --force-conflicts "$CALLS")" 0

# 7 · controller steps: a failed scale aborts before wait, delete or retry
setup ctrl-scale-fail controller-then-ok "$ROOT/test/ap9/helm-conflict-controller.log" "scale deployment/ambit-controller"
helm_rollback_try ambit 1 || true
check "ctrl-scale-fail: final rc" "$RO_FINAL_RC" 1
check "ctrl-scale-fail: steps recorded as attempted" "$RO_CONTROLLER_STEPS" true
check_contains "ctrl-scale-fail: scale tried" "$(cat "$KUBE_CALLS")" "scale deployment/ambit-controller --replicas=0"
check "ctrl-scale-fail: wait not called" "$(grep -c 'wait pod' "$KUBE_CALLS")" 0
check "ctrl-scale-fail: delete not called" "$(grep -c 'delete agentgatewaypolicy' "$KUBE_CALLS")" 0
check "ctrl-scale-fail: no retry" "$(grep -c '^rollback ' "$CALLS")" 1
check "ctrl-scale-fail: forced not attempted" "$RO_FORCED_ATTEMPTED" false
check_contains "ctrl-scale-fail: reason names steps" "$RO_FAIL_REASON" "controller steps failed"

# 8 · controller steps: a failed wait aborts before delete or retry
setup ctrl-wait-fail controller-then-ok "$ROOT/test/ap9/helm-conflict-controller.log" "wait pod -l"
helm_rollback_try ambit 1 || true
check "ctrl-wait-fail: final rc" "$RO_FINAL_RC" 1
check_contains "ctrl-wait-fail: scale tried" "$(cat "$KUBE_CALLS")" "scale deployment/ambit-controller --replicas=0"
check_contains "ctrl-wait-fail: wait tried" "$(cat "$KUBE_CALLS")" "wait pod -l"
check "ctrl-wait-fail: delete not called" "$(grep -c 'delete agentgatewaypolicy' "$KUBE_CALLS")" 0
check "ctrl-wait-fail: no retry" "$(grep -c '^rollback ' "$CALLS")" 1

# 9 · controller steps: a failed delete aborts before retry
setup ctrl-delete-fail controller-then-ok "$ROOT/test/ap9/helm-conflict-controller.log" "delete agentgatewaypolicy"
helm_rollback_try ambit 1 || true
check "ctrl-delete-fail: final rc" "$RO_FINAL_RC" 1
check "ctrl-delete-fail: no retry" "$(grep -c '^rollback ' "$CALLS")" 1
check "ctrl-delete-fail: forced not attempted" "$RO_FORCED_ATTEMPTED" false

# 10 · Helm 3 "invalid ownership metadata" on the controller-written access-log policy: documented controller steps,
# then plain retry succeeds; no --force-conflicts
setup helm3-own controller-then-ok "$ROOT/test/ap9/helm-ownership.log"
HELM_MAJOR=3 helm_rollback_try ambit 1 || true
check "helm3-own: final rc" "$RO_FINAL_RC" 0
check "helm3-own: plain rc" "$RO_PLAIN_RC" 1
check "helm3-own: steps run" "$RO_CONTROLLER_STEPS" true
check "helm3-own: plain retry rc" "$RO_PLAIN2_RC" 0
check "helm3-own: forced attempted" "$RO_FORCED_ATTEMPTED" false
check "helm3-own: no force used" "$(grep -c -- --force-conflicts "$CALLS")" 0
check_contains "helm3-own: scale controller to 0" "$(cat "$KUBE_CALLS")" "scale deployment/ambit-controller --replicas=0"
check_contains "helm3-own: wait pod deleted" "$(cat "$KUBE_CALLS")" "wait pod -l app.kubernetes.io/name=ambit-controller --for=delete"
check_contains "helm3-own: delete access-log policy" "$(cat "$KUBE_CALLS")" "delete agentgatewaypolicy ambit-access-log"
check "helm3-own: two plain helm calls" "$(grep -c '^rollback ' "$CALLS")" 2

# 11 · Helm 3 ownership error whose controller steps fail: no delete, no retry, no force
setup helm3-own-fail controller-then-ok "$ROOT/test/ap9/helm-ownership.log" "scale deployment/ambit-controller"
HELM_MAJOR=3 helm_rollback_try ambit 1 || true
check "helm3-own-fail: final rc" "$RO_FINAL_RC" 1
check "helm3-own-fail: steps attempted" "$RO_CONTROLLER_STEPS" true
check "helm3-own-fail: delete not called" "$(grep -c 'delete agentgatewaypolicy' "$KUBE_CALLS")" 0
check "helm3-own-fail: no retry" "$(grep -c '^rollback ' "$CALLS")" 1
check "helm3-own-fail: no force used" "$(grep -c -- --force-conflicts "$CALLS")" 0

if [[ $fails == 0 ]]; then echo "PASS ap9_rollback_flow_test"; else echo "FAIL ap9_rollback_flow_test: $fails checks failed"; exit 1; fi
