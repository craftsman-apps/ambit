#!/usr/bin/env bash
# Tests for proof-release-gate.py (release.yml, job proof): the attack suite must be pass and attack-results.json present
# when the tagged commit has test/attack/cases.json; the release boundary revalidates the summary commit and the report
# schema, commit and summary counts; the step summary prints the attack status, reason and the ownerApprovedNotRun IDs;
# an approved not_run passes, an unapproved one and failed checks fail.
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
  python3 -I - "$d/summary.json" "$1" "$2" "$commit" <<'PY'
import json, sys
doc = {"schema": "ambit.release-proof/v1", "pass": True, "commit": sys.argv[4], "label": "measured on a GitHub-hosted runner",
       "suites": {"attack": {"status": sys.argv[2], "reason": sys.argv[3]}}}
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
counts = {s: 0 for s in ("tested", "out_of_scope", "failed", "not_run")}
counts[item_status] = 1
counts["total"] = 1
doc = {"schema": "ambit.attack-results/v1", "ambit": {"commit": commit}, "cases": [case], "items": [item],
       "summary": {"owasp-mcp": counts}}
json.dump(doc, open(path, "w"))
PY
}
mutate() { # mutate FILE PYTHON-STATEMENT
  python3 -I - "$d/$1" "$2" <<'PY'
import json, sys
path, statement = sys.argv[1:3]
doc = json.load(open(path))
exec(statement)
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
if run_gate --attack-cases-present; then
  grep -qF "**Attack suite:** pass — not run with the owner's approval" "$work/out" && grep -qF "AT-A" "$work/out" && grep -qF "owasp-mcp/MCP01" "$work/out" \
    && ok "an owner-approved not_run passes and the status, reason and case IDs are printed" || bad "approved output: $(cat "$work/out")"
else bad "an owner-approved not_run failed: $(cat "$work/err")"; fi

summary pass "not run without an owner-approved not_run reason: AT-A"
report not_run not_run
if run_gate --attack-cases-present; then bad "not_run without ownerApprovedNotRun must fail"; else
  grep -qF "AT-A" "$work/out" && grep -qF "without ownerApprovedNotRun" "$work/err" \
    && ok "not_run entries without ownerApprovedNotRun fail and the summary names them" || bad "no approval reason: $(cat "$work/out") / $(cat "$work/err")"
fi

summary pass ""
report pass tested
mutate attack-results.json 'doc["ambit"]["commit"] = "b" * 40'
if run_gate --attack-cases-present; then bad "an attack report for another commit must fail"; else
  grep -qF "is for commit" "$work/err" && ok "the release boundary rejects an attack report for another commit" || bad "report commit reason: $(cat "$work/err")"
fi
report pass tested
mutate attack-results.json 'doc["schema"] = "other"'
if run_gate --attack-cases-present; then bad "an attack report with another schema must fail"; else
  grep -qF "has schema" "$work/err" && ok "the release boundary rejects an attack report with another schema" || bad "schema reason: $(cat "$work/err")"
fi
report pass tested
mutate attack-results.json 'doc["summary"]["owasp-mcp"]["total"] = 2'
if run_gate --attack-cases-present; then bad "an attack report with summary counts that do not add up must fail"; else
  grep -qF "do not add up to total" "$work/err" && ok "the release boundary rejects summary counts that do not add up" || bad "count reason: $(cat "$work/err")"
fi
report pass tested
mutate summary.json 'doc["commit"] = "c" * 40'
if run_gate --attack-cases-present; then bad "a summary.json for another commit must fail"; else
  grep -qF "summary.json of the release-proof artifact is not a pass" "$work/err" && ok "the release boundary rejects a summary.json for another commit" || bad "summary commit reason: $(cat "$work/err")"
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
