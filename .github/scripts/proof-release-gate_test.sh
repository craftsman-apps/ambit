#!/usr/bin/env bash
# Tests for proof-release-gate.py (release.yml, job proof): the attack suite must be pass and attack-results.json present
# when the tagged commit has test/attack/cases.json; the step summary prints the attack status, reason and the
# ownerApprovedNotRun IDs; not_run checks need the same reason again as the release.yml input; failed checks fail.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
d="$work/release-proof"
mkdir -p "$d"
gate=.github/scripts/proof-release-gate.py
commit=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
summary() { # summary STATUS REASON
  python3 -I - "$d/summary.json" "$1" "$2" <<'PY'
import json, sys
doc = {"schema": "ambit.release-proof/v1", "pass": True, "suites": {"attack": {"status": sys.argv[2], "reason": sys.argv[3]}}}
json.dump(doc, open(sys.argv[1], "w"))
PY
}
report() { # report CASE-RESULT ITEM-STATUS [APPROVAL]
  python3 -I - "$d/attack-results.json" "$1" "$2" "${3:-}" "$commit" <<'PY'
import json, sys
path, case_result, item_status, approval, commit = sys.argv[1:6]
case = {"id": "AT-A", "result": case_result}
item = {"list": "owasp-mcp", "id": "MCP01", "status": item_status}
if approval:
    case["ownerApprovedNotRun"] = approval
    item["ownerApprovedNotRun"] = approval
doc = {"schema": "ambit.attack-results/v1", "ambit": {"commit": commit}, "cases": [case], "items": [item], "summary": {}}
json.dump(doc, open(path, "w"))
PY
}
run_gate() { # run_gate [ARG...]
  local rc=0
  python3 -I "$gate" --dir "$d" --commit "$commit" "$@" > "$work/out" 2> "$work/err" || rc=$?
  return "$rc"
}

summary pass ""
report pass tested
if run_gate --attack-cases-present; then
  grep -qF "**Attack suite:** pass" "$work/out" && grep -qF "**Owner-approved not_run cases:** none" "$work/out" \
    || bad "passing attack summary: $(cat "$work/out")"
  ok "a passing attack suite with attack-results.json passes and prints the attack status"
else bad "a passing attack suite failed: $(cat "$work/err")"; fi

summary skipped "AP6 and AP7 are not in this commit"
rm -f "$d/attack-results.json"
if run_gate --attack-cases-present; then bad "a skipped attack suite with attack cases present must fail"; else
  grep -qF "attack suite is skipped" "$work/err" && ok "attack cases present require suites.attack = pass" || bad "skipped reason: $(cat "$work/err")"
fi

summary pass ""
if run_gate --attack-cases-present; then bad "a missing attack-results.json must fail"; else
  grep -qF "attack-results.json is missing" "$work/err" && ok "attack cases present require attack-results.json in the artifact" || bad "missing report reason: $(cat "$work/err")"
fi

summary pass "not run with the owner's approval: AT-A, owasp-mcp/MCP01"
report not_run not_run "owner accepted: runner unavailable"
if run_gate --attack-cases-present; then bad "not_run checks without the release.yml approval input must fail"; else
  grep -qF "AT-A" "$work/out" && grep -qF "owasp-mcp/MCP01" "$work/out" && grep -qF "attack_not_run_approved" "$work/err" \
    && ok "not_run checks fail without the approval input and the summary names them" || bad "not_run without input: $(cat "$work/out") / $(cat "$work/err")"
fi
if run_gate --attack-cases-present --approved "owner accepted: runner unavailable"; then
  grep -qF "**Attack suite:** pass — not run with the owner's approval" "$work/out" && grep -qF "AT-A" "$work/out" \
    && ok "the same owner reason given again as the release.yml input passes and is printed" || bad "approved output: $(cat "$work/out")"
else bad "a matching approval reason failed: $(cat "$work/err")"; fi
if run_gate --attack-cases-present --approved "owner accepted: another reason"; then bad "a different approval reason must fail"; else
  grep -qF "does not match" "$work/err" && ok "a different release.yml input fails" || bad "mismatch reason: $(cat "$work/err")"
fi

report not_run not_run
summary pass "not run without an owner-approved not_run reason: AT-A"
if run_gate --attack-cases-present --approved "owner accepted: runner unavailable"; then bad "not_run without ownerApprovedNotRun must fail"; else
  grep -qF "without ownerApprovedNotRun" "$work/err" && ok "not_run entries without ownerApprovedNotRun fail" || bad "no approval reason: $(cat "$work/err")"
fi

summary pass ""
report fail tested
if run_gate --attack-cases-present; then bad "a failed attack check must fail"; else
  grep -qF "has failed checks: AT-A" "$work/err" && ok "a failed attack check fails the tag gate" || bad "failed check reason: $(cat "$work/err")"
fi

summary skipped "packages AP6 and AP7 are not in this commit"
rm -f "$d/attack-results.json"
if run_gate; then
  grep -qF "**Attack suite:** skipped — packages AP6 and AP7 are not in this commit" "$work/out" \
    && ok "without attack cases a skipped attack suite passes and is printed" || bad "skipped output: $(cat "$work/out")"
else bad "a commit without attack cases must pass the gate: $(cat "$work/err")"; fi

[[ "$fails" = 0 ]] || exit 1
echo "PASS proof-release-gate_test"
