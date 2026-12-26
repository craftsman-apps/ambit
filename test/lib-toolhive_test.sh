#!/usr/bin/env bash
# Test of toolhive_settled and upgrade_bad_counts in test/lib.sh (issue #1045). After a ToolHive upgrade the operator restarts the
# proxy of every image MCP server about 20 s after Helm has returned; toolhive_settled waits for that restart, with a bound.
# A stub kubectl answers from files: the operator's runner image, then one JSON list of Deployments and StatefulSets per call
# (the last one repeats). Nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
stub=$(mktemp -d); trap 'rm -rf "$stub"' EXIT
cat > "$stub/kubectl" <<'EOF'
#!/bin/sh
# What each call of toolhive_settled gets (all calls carry --request-timeout):
#   get deploy -l ...toolhive-operator -o jsonpath  -> the operator's name ($FAKE/operator; empty: no operator)
#   get deploy NAME -o jsonpath ...RUNNER_IMAGE     -> the operator's TOOLHIVE_RUNNER_IMAGE ($FAKE/runner)
#   get servers.ambitproject.dev                    -> the names of the Servers that have an image ($FAKE/servers)
#   get deploy,statefulset -o json                  -> the next fixture ($FAKE/list.N, the last one when there is no more)
# $FAKE/fail holds a word: a call whose arguments contain it exits 1 (kubectl cannot reach the API server).
[ -f "$FAKE/fail" ] && case "$*" in *"$(cat "$FAKE/fail")"*) exit 1 ;; esac
case "$*" in
  *servers.ambitproject.dev*) cat "$FAKE/servers" ;;
  *TOOLHIVE_RUNNER_IMAGE*) cat "$FAKE/runner" ;;
  *toolhive-operator*) cat "$FAKE/operator" ;;
  *"-o json"*)
    n=$(cat "$FAKE/n" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$FAKE/n"
    f="$FAKE/list.$n"; [ -f "$f" ] || f=$(ls "$FAKE"/list.* | sort -t. -k2 -n | tail -1)
    cat "$f" ;;
esac
EOF
chmod +x "$stub/kubectl"
export PATH=$stub:$PATH FAKE=$stub/fake NS=ambit-system KUBECONFIG=$stub/none

NEW=ghcr.io/stacklok/toolhive/proxyrunner:v0.82.0
OLD=ghcr.io/stacklok/toolhive/proxyrunner:v0.79.1
# deploy NAME IMAGE REPLICAS UPDATED AVAILABLE OWNER [GENERATION OBSERVED] -> one Deployment as JSON
deploy() {
  printf '{"kind":"Deployment","metadata":{"name":"%s","generation":%s,"ownerReferences":[{"kind":"%s"}]},"spec":{"replicas":%s,"template":{"spec":{"containers":[{"image":"%s"}]}}},"status":{"observedGeneration":%s,"replicas":%s,"updatedReplicas":%s,"availableReplicas":%s}}' \
    "$1" "${7:-1}" "$6" "$3" "$2" "${8:-1}" "$3" "$4" "$5"
}
# statefulset NAME CURRENT UPDATE READY -> one StatefulSet (1 replica) owned by an MCPServer
statefulset() {
  printf '{"kind":"StatefulSet","metadata":{"name":"%s","generation":1,"ownerReferences":[{"kind":"MCPServer"}]},"spec":{"replicas":1},"status":{"observedGeneration":1,"currentRevision":"%s","updateRevision":"%s","readyReplicas":%s}}' "$1" "$2" "$3" "$4"
}
# pod NAME [terminating] -> one Pod
pod() { printf '{"kind":"Pod","metadata":{"name":"%s"%s,"ownerReferences":[{"kind":"ReplicaSet"}]},"spec":{},"status":{}}' "$1" "${2:+,\"deletionTimestamp\":\"2026-12-17T00:00:00Z\"}"; }
list() { # list N ITEM... -> fixture N
  local n=$1; shift; local IFS=,; printf '{"items":[%s]}' "$*" > "$FAKE/list.$n"
}
# run SECS -> rc and stderr of toolhive_settled (sleep shortened: the bound is SECS seconds of the shell's clock)
run() {
  rm -f "$FAKE/n"
  ( export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1
    sleep() { command sleep 0.2; }
    toolhive_settled "$NS" "$1"; r=$?; echo "$TOOLHIVE_RESTART_FROM" > "$stub/from"; exit $r ) >"$stub/out" 2>"$stub/err"
  rc=$?; err=$(cat "$stub/err")
}
# reset [RUNNER IMAGE [OPERATOR NAME [SERVERS WITH AN IMAGE]]]: an empty argument is empty
reset() { rm -rf "$FAKE"; mkdir -p "$FAKE"; printf %s "${1-$NEW}" > "$FAKE/runner"; printf %s "${2-toolhive-operator}" > "$FAKE/operator"; printf %s "${3-}" > "$FAKE/servers"; }
want_rc() { [[ "$rc" == "$2" ]] || { echo "FAIL $1: exit $rc, want $2 ($err)"; fails=$((fails + 1)); }; }
want_err() { [[ "$err" == *"$2"* ]] || { echo "FAIL $1: stderr '$err' lacks '$2'"; fails=$((fails + 1)); }; }

# 1 · no ToolHive operator (mcp.enabled false): nothing to wait for; an operator that does not name its runner image: never a silent pass
reset "" ""; list 1 "$(deploy time "$OLD" 1 1 1 MCPServer)"; run 5; want_rc "no operator" 0
reset ""; list 1 "$(deploy time "$OLD" 1 1 1 MCPServer)"; run 5; want_rc "operator without TOOLHIVE_RUNNER_IMAGE" 1; want_err "operator without TOOLHIVE_RUNNER_IMAGE" "TOOLHIVE_RUNNER_IMAGE"

# 2 · every proxy runs the new image and is rolled out; a StatefulSet that is rolled out; an Ambit Deployment that is still
#     rolling out (not owned by an MCPServer) does not count
reset; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)" "$(deploy everything "$NEW" 1 1 1 MCPServer)" "$(statefulset time-0 r1 r1 1)" "$(deploy ambit-console "$OLD" 2 1 1 "")"
run 5; want_rc "settled" 0

# 3 · the operator has not started yet (the proxies still run the old image): wait, then settle on the 3rd look
reset; list 1 "$(deploy time "$OLD" 1 1 1 MCPServer)"; list 2 "$(deploy time "$OLD" 1 1 1 MCPServer)"; list 3 "$(deploy time "$NEW" 1 1 1 MCPServer)"
run 20; want_rc "old image, then new" 0
[[ $(cat "$FAKE/n") == 3 ]] || { echo "FAIL old image, then new: kubectl was asked $(cat "$FAKE/n") times, want 3"; fails=$((fails + 1)); }

# 4 · the new image but the new pod is not available yet: wait, then settle
reset; list 1 "$(deploy time "$NEW" 1 1 0 MCPServer)"; list 2 "$(deploy time "$NEW" 2 1 1 MCPServer)"; list 3 "$(deploy time "$NEW" 1 1 1 MCPServer)"
run 20; want_rc "rolling out" 0
[[ $(cat "$FAKE/n") == 3 ]] || { echo "FAIL rolling out: kubectl was asked $(cat "$FAKE/n") times, want 3"; fails=$((fails + 1)); }

# 5 · the Deployment's controller has not seen its new spec yet (generation 2, observed 1): not settled
reset; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer 2 1)"; run 1; want_rc "generation not observed" 1; want_err "generation not observed" "time"

# 6 · a server StatefulSet that is replaced (current and update revision differ) or not ready
reset; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)" "$(statefulset time-0 r1 r2 1)"; run 1; want_rc "statefulset revisions" 1; want_err "statefulset revisions" "time-0"
reset; list 1 "$(statefulset time-0 r1 r1 0)"; run 1; want_rc "statefulset not ready" 1; want_err "statefulset not ready" "time-0"

# 6b · a Server with an image whose proxy Deployment does not exist yet is not settled (an empty list must not pass)
reset "$NEW" toolhive-operator "time everything"; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)"; run 1; want_rc "proxy missing" 1; want_err "proxy missing" "everything(no proxy yet)"
reset "$NEW" toolhive-operator "time"; list 1; run 1; want_rc "empty inventory" 1; want_err "empty inventory" "time(no proxy yet)"
reset "$NEW" toolhive-operator "time everything"; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)"; list 2 "$(deploy time "$NEW" 1 1 1 MCPServer)" "$(deploy everything "$NEW" 1 1 1 MCPServer)"
run 20; want_rc "proxy appears" 0

# 6c · kubectl cannot be read: an error at once, never "no operator"
reset; echo toolhive-operator > "$FAKE/fail"; list 1; run 5; want_rc "operator lookup fails" 1; want_err "operator lookup fails" "cannot list"

# 6d · an old proxy pod that is still terminating (the Deployment already counts only the new pod) is not settled; an unrelated pod is ignored
reset; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)" "$(pod time-56b74dd9d4-abcde terminating)" "$(pod ambit-console-1 terminating)"; list 2 "$(deploy time "$NEW" 1 1 1 MCPServer)" "$(pod time-7b455dccc9-xyz12)"
run 20; want_rc "terminating pod" 0
[[ $(cat "$FAKE/n") == 2 ]] || { echo "FAIL terminating pod: kubectl was asked $(cat "$FAKE/n") times, want 2"; fails=$((fails + 1)); }
reset; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)" "$(pod time-56b74dd9d4-abcde terminating)"; run 1; want_rc "terminating pod stays" 1; want_err "terminating pod stays" "time-56b74dd9d4-abcde(terminating)"

# 6e · the list of Servers cannot be read: not settled, with a message that says so (never an empty list)
reset; echo servers.ambitproject.dev > "$FAKE/fail"; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)"; run 1; want_rc "servers lookup fails" 1; want_err "servers lookup fails" "Servers could not be read"

# 6f · TOOLHIVE_RESTART_FROM: set when a later poll first sees the new image; empty when the first poll already sees it
reset; list 1 "$(deploy time "$OLD" 1 1 1 MCPServer)"; list 2 "$(deploy time "$OLD" 1 1 1 MCPServer)"; list 3 "$(deploy time "$NEW" 1 1 0 MCPServer)"; list 4 "$(deploy time "$NEW" 1 1 1 MCPServer)"
t0=$(date -u +%s); run 30; want_rc "restart seen" 0
from=$(cat "$stub/from")
[[ "$from" =~ ^[0-9]+$ && "$from" -ge "$t0" && "$from" -le $(date -u +%s) ]] || { echo "FAIL restart seen: TOOLHIVE_RESTART_FROM is '$from', want a time from $t0 to now"; fails=$((fails + 1)); }
reset; list 1 "$(deploy time "$NEW" 1 1 1 MCPServer)"; run 5; want_rc "restart over before the first poll" 0
[[ -z "$(cat "$stub/from")" ]] || { echo "FAIL restart over before the first poll: TOOLHIVE_RESTART_FROM is '$(cat "$stub/from")', want empty"; fails=$((fails + 1)); }

# 7 · the bound: a proxy that never gets the new image fails after SECS seconds and names it
reset; list 1 "$(deploy time "$OLD" 1 1 1 MCPServer)" "$(deploy everything "$NEW" 1 1 1 MCPServer)"
start=$SECONDS; run 2; want_rc "bound" 1; want_err "bound" "after 2 s: time"
(( SECONDS - start <= 6 )) || { echo "FAIL bound: it waited $((SECONDS - start)) s for a bound of 2 s"; fails=$((fails + 1)); }

# 8 · kubectl returns nothing usable: not settled, never a false pass
reset; echo "not json" > "$FAKE/list.1"; run 1; want_rc "kubectl failed" 1; want_err "kubectl failed" "kubectl-failed"

# 9 · upgrade_bad_counts: failures from FROM to TO, and the others
printf '100 500\n105 500\n120 404\n99 500\n' > "$stub/bad"
got=$(export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; upgrade_bad_counts "$stub/bad" 100 110)
[[ "$got" == "2 2" ]] || { echo "FAIL upgrade_bad_counts: '$got', want '2 2'"; fails=$((fails + 1)); }
got=$(export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; upgrade_bad_counts "$stub/missing" 100 110)
[[ "$got" == "0 0" ]] || { echo "FAIL upgrade_bad_counts without a file: '$got', want '0 0'"; fails=$((fails + 1)); }

# 10 · toolhive_candidate_values: the three images of the candidate chart (a chart tgz with a values.yaml, as helm packs it)
chart=$stub/chart; mkdir -p "$chart/toolhive-operator"
cat > "$chart/toolhive-operator/values.yaml" <<'EOF'
# -- Container image for the operator.
operator:
  # -- Number of replicas
  replicaCount: 1
  image: ghcr.io/stacklok/toolhive/operator:v0.82.0
  imagePullPolicy: IfNotPresent
  # -- Container image for ToolHive proxy runners created by the operator.
  toolhiveRunnerImage: ghcr.io/stacklok/toolhive/proxyrunner:v0.82.0 # the runner
  vmcpImage: ghcr.io/stacklok/toolhive/vmcp:v0.82.0
registryAPI:
  image: ghcr.io/stacklok/thv-registry-api:v1.10.0
EOF
tar -czf "$stub/th.tgz" -C "$chart" toolhive-operator
got=$(export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; toolhive_candidate_values "$stub/th.tgz")
want=$'toolhive-operator:\n  operator:\n    image: ghcr.io/stacklok/toolhive/operator:v0.82.0\n    toolhiveRunnerImage: ghcr.io/stacklok/toolhive/proxyrunner:v0.82.0\n    vmcpImage: ghcr.io/stacklok/toolhive/vmcp:v0.82.0\n  registryAPI:\n    image: ghcr.io/stacklok/thv-registry-api:v1.10.0'
[[ "$got" == "$want" ]] || { echo "FAIL toolhive_candidate_values: got '$got'"; fails=$((fails + 1)); }
sed -i.bak '/vmcpImage/d' "$chart/toolhive-operator/values.yaml"; tar -czf "$stub/th2.tgz" -C "$chart" toolhive-operator
got=$(export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; toolhive_candidate_values "$stub/th2.tgz" 2>&1 >/dev/null)
[[ "$got" == *vmcpImage* ]] || { echo "FAIL toolhive_candidate_values without vmcpImage: '$got'"; fails=$((fails + 1)); }
got=$(export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; toolhive_candidate_values "$stub/th2.tgz" >/dev/null 2>&1; echo "$?")
[[ "$got" == 1 ]] || { echo "FAIL toolhive_candidate_values without vmcpImage: exit $got, want 1"; fails=$((fails + 1)); }

[[ $fails == 0 ]] && echo "PASS lib-toolhive_test" || exit 1
