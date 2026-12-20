#!/usr/bin/env bash
# Test of kind_node and kind_context in test/kindnode.sh (#953): the node comes from KIND_NODE, then KIND_CLUSTER, then the
# current kubectl context (kind-<name>), and never from a default cluster name. A fake kubectl in PATH answers
# `config current-context`; nothing touches a cluster. Also: no script under test/ names the cluster "ambit" as a default.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
stub=$(mktemp -d); trap 'rm -rf "$stub"' EXIT
printf '#!/bin/sh\n[ "$1 $2" = "config current-context" ] && [ -n "$FAKE_CTX" ] && { echo "$FAKE_CTX"; exit 0; }\nexit 1\n' > "$stub/kubectl"; chmod +x "$stub/kubectl"
export PATH=$stub:$PATH

# run FUNCTION CONTEXT [VAR=value...] -> stdout of the function (stderr after "|"); the exit code goes to $rc
run() {
  local fn=$1 ctx=$2; shift 2
  out=$(env -u KIND_NODE -u KIND_CLUSTER -u CI FAKE_CTX="$ctx" "$@" bash -c "source test/kindnode.sh; $fn" 2>"$stub/err"); rc=$?
  err=$(cat "$stub/err")
}
want() { # label want-out want-rc
  [[ "$out" == "$2" && "$rc" == "$3" ]] || { echo "FAIL $1: got '$out' (exit $rc), want '$2' (exit $3)"; fails=$((fails + 1)); }
}

run kind_node kind-w1;                                      want "context kind-w1" w1-control-plane 0
run kind_node kind-w1 KIND_NODE=my-node KIND_CLUSTER=other; want "KIND_NODE wins" my-node 0
run kind_node kind-w1 KIND_CLUSTER=other;                   want "KIND_CLUSTER wins over the context" other-control-plane 0
run kind_node docker-desktop;                               want "context that is not kind-*" "" 1
[[ "$err" == *KIND_NODE* && "$err" == *KIND_CLUSTER* ]] || { echo "FAIL the message does not name KIND_NODE and KIND_CLUSTER: '$err'"; fails=$((fails + 1)); }
run kind_node "";                                           want "no context" "" 1
run kind_node docker-desktop CI=true;                       want "CI without a kind context" ambit-control-plane 0
run kind_node kind-;                                        want "empty cluster name" "" 1

run kind_context kind-w1;                                   want "kind_context from the context" kind-w1 0
run kind_context kind-w1 KIND_CLUSTER=other;                want "kind_context: KIND_CLUSTER wins" kind-other 0
run kind_context docker-desktop;                            want "kind_context outside kind" "" 1

# No test script falls back to the cluster "ambit". The CI default lives in test/kindnode.sh as a variable, not as a node name.
# test/agent-guard_test.sh keeps the names as test data, and this file names them to search for them.
bad=$(grep -rnE 'ambit-control-plane|KIND_CLUSTER:-ambit' test hack/ci-kind-mirror.sh 2>/dev/null | grep -v -e '^test/agent-guard_test.sh:' -e '^test/lib-kindnode_test.sh:' || true)
[[ -z "$bad" ]] || { echo "FAIL a default cluster name is in a test script:"; echo "$bad"; fails=$((fails + 1)); }

[[ $fails == 0 ]] && echo "PASS lib-kindnode_test" || exit 1
