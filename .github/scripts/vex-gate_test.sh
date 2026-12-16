#!/usr/bin/env bash
# Tests the Trivy/OpenVEX gate with recorded JSON (security/testdata): a Critical finding
# without a VEX statement fails; not_affected passes; under_investigation passes a pull request
# and fails a release; a statement for another product does not cover the finding.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/vex-gate.py
critical=security/testdata/trivy-critical.json
filtered=security/testdata/trivy-critical-not-affected.json

run() { python3 "$gate" "$@" > "$tmp/out" 2>&1; }
want() { # label expected-exit
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

run --vex security/testdata/vex-empty.json "$critical"; want "a Critical without a statement fails" 1
run --vex security/testdata/vex-not-affected.json "$filtered"; want "a not_affected statement (filtered by Trivy) passes" 0
run --vex security/testdata/vex-under-investigation.json "$critical"; want "under_investigation passes a pull request" 0
grep -q "under_investigation" "$tmp/out" || { echo "FAIL an under_investigation warning was not printed"; fails=$((fails + 1)); }
run --vex security/testdata/vex-under-investigation.json --release "$critical"; want "under_investigation fails a release" 1
run --vex security/testdata/vex-not-affected.json "$critical"; want "a not_affected statement passes even if Trivy left the finding" 0

# The same statement with another repository_url is another product.
python3 - "$tmp" <<'PY'
import json,sys
d=json.load(open('security/testdata/vex-not-affected.json'))
d['statements'][0]['products'][0]['@id']=d['statements'][0]['products'][0]['@id'].replace('ghcr.io/example/test','ghcr.io/example/other')
json.dump(d,open(sys.argv[1]+'/other-product.json','w'))
d=json.load(open('security/testdata/vex-under-investigation.json'))
d['statements'][0]['status']='affected'
d['statements'][0]['action_statement']='Fixed by the upstream update tracked in https://github.com/craftsman-apps/ambit/issues/1234.'
json.dump(d,open(sys.argv[1]+'/affected-issue.json','w'))
d=json.load(open('security/testdata/vex-under-investigation.json'))
d['statements'][0]['status']='affected'
json.dump(d,open(sys.argv[1]+'/affected.json','w'))
d=json.load(open('security/testdata/vex-under-investigation.json'))
d['statements'][0]['status']='fixed'
json.dump(d,open(sys.argv[1]+'/fixed.json','w'))
PY
run --vex "$tmp/other-product.json" "$critical"; want "a statement for another product does not cover the finding" 1
run --vex "$tmp/affected.json" "$critical"; want "affected without a tracking issue fails a pull request" 1
run --vex "$tmp/affected.json" --release "$critical"; want "affected without a tracking issue fails a release" 1
run --vex "$tmp/affected-issue.json" "$critical"; want "affected with a tracking issue passes a pull request with a warning" 0
grep -q "tracks an issue" "$tmp/out" || { echo "FAIL the affected warning was not printed"; fails=$((fails + 1)); }
run --vex "$tmp/affected-issue.json" --release "$critical"; want "affected with a tracking issue fails a release" 1
run --vex "$tmp/fixed.json" "$filtered"; want "a fixed statement passes" 0

[[ $fails == 0 ]] && echo "PASS vex-gate_test" || exit 1
