#!/usr/bin/env bash
# Tests the Kubescape exceptions gate with recorded JSON (security/testdata): a failed control
# not in the exceptions file fails; a matching exception with a one-line reason passes.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/kubescape-gate.py
report=security/testdata/kubescape-failed.json
exc=security/testdata/kubescape-exception.json

run() { python3 "$gate" "$@" > "$tmp/out" 2>&1; }
want() { # label expected-exit
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

printf '[]\n' > "$tmp/empty.json"
run --exceptions "$tmp/empty.json" "$report"; want "a failed control not in the file fails" 1
run --exceptions "$exc" "$report"; want "a matching exception with a reason passes" 0

python3 - "$tmp" <<'PY'
import json,sys
base=json.load(open('security/testdata/kubescape-exception.json'))
def write(name, mutate):
    d=json.loads(json.dumps(base)); mutate(d[0]); json.dump(d,open(sys.argv[1]+'/'+name,'w'))
write('another-resource.json', lambda e: e['resources'][0]['attributes'].__setitem__('name','ambit-controller'))
write('another-control.json', lambda e: e['posturePolicies'][0].__setitem__('controlID','C-0013'))
write('no-reason.json', lambda e: e.pop('reason'))
write('multiline-reason.json', lambda e: e.__setitem__('reason','line one\nline two'))
write('alert-only.json', lambda e: e.__setitem__('actions',['alertOnly']))
write('wrong-framework.json', lambda e: e['posturePolicies'][0].__setitem__('frameworkName','CIS'))
write('regex-resource.json', lambda e: e['resources'][0]['attributes'].__setitem__('name','ambit-.*'))
write('framework-match.json', lambda e: e['posturePolicies'][0].__setitem__('frameworkName','NSA'))
write('namespace-match.json', lambda e: e['resources'][0]['attributes'].__setitem__('namespace','ambit-system'))
PY
run --exceptions "$tmp/another-resource.json" "$report"; want "an exception for another resource does not cover the failure" 1
run --exceptions "$tmp/another-control.json" "$report"; want "an exception for another control does not cover the failure" 1
run --exceptions "$tmp/no-reason.json" "$report"; want "an exception without a reason fails" 1
run --exceptions "$tmp/multiline-reason.json" "$report"; want "a reason must be one line" 1
run --exceptions "$tmp/alert-only.json" "$report"; want "alertOnly does not accept the finding" 1
run --exceptions "$tmp/wrong-framework.json" "$report"; want "a framework that does not have the control does not match" 1
run --exceptions "$tmp/regex-resource.json" "$report"; want "a regex resource selector matches" 0
run --exceptions "$tmp/framework-match.json" "$report"; want "a matching framework selector matches" 0
run --exceptions "$tmp/namespace-match.json" "$report"; want "an empty namespace does not match ambit-system" 1

[[ $fails == 0 ]] && echo "PASS kubescape-gate_test" || exit 1
