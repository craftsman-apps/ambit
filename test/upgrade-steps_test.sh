#!/usr/bin/env bash
# Test of test/upgrade.sh (#925): it refuses the steps audit, oauth1, oauth2, oauth3 and capture with a message that says why,
# before it makes any cluster call. A fake kubectl and helm in PATH record every call; nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
stub=$(mktemp -d); trap 'rm -rf "$stub"' EXIT
for t in kubectl helm docker; do printf '#!/bin/sh\necho "%s $*" >> "%s/calls"\nexit 1\n' "$t" "$stub" > "$stub/$t"; chmod +x "$stub/$t"; done
export PATH=$stub:$PATH KUBECONFIG=$stub/none BASE=http://console.localtest.me:38080 UPGRADE_REPORT=$stub/report

refused() { # label steps want-text
  rm -f "$stub/calls"
  out=$(test/upgrade.sh clickhouse any "$2" 2>&1); rc=$?
  [[ $rc != 0 ]] || { echo "FAIL $1: exit code 0"; fails=$((fails + 1)); }
  [[ "$out" == *"cannot run the step '$3'"* && "$out" == *"$4"* ]] || { echo "FAIL $1: message '$out'"; fails=$((fails + 1)); }
  [[ ! -e "$stub/calls" ]] || { echo "FAIL $1: a cluster tool was called: $(cat "$stub/calls")"; fails=$((fails + 1)); }
}
refused "audit" audit audit "reinstalls Ambit"
refused "oauth1" oauth1 oauth1 "argocd-controller"
refused "oauth2" oauth2 oauth2 "argocd-controller"
refused "oauth3" oauth3 oauth3 "argocd-controller"
refused "capture" capture capture "keeps state between runs"
refused "one of several" "5 oauth2 12" oauth2 "argocd-controller"

[[ $fails == 0 ]] && echo "PASS upgrade-steps_test" || exit 1
