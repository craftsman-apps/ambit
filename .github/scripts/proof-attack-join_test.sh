#!/usr/bin/env bash
# Tests proof-attack-join.sh with stand-ins for hack/attack-go.sh and hack/attack-report.py (the real ones are package AP7):
# records that exist after a successful, failed or incomplete run are collected, the Go tests run, the report is written,
# and the gate fails separately on failed checks and on not_run checks unless the owner gave an explicit reason.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/hack" "$tmp/test/attack" "$tmp/.github/scripts" "$tmp/rec/attack-e2e-a" "$tmp/rec/attack-release-contracts" "$tmp/rec/attack-workload-accounts"
echo '{"cases":[]}' > "$tmp/test/attack/cases.json"
cp "$root/.github/scripts/proof-attack-join.sh" "$tmp/.github/scripts/"
cat > "$tmp/hack/attack-go.sh" <<'X'
#!/usr/bin/env bash
echo "go" >> "$ORDER_LOG"
if [ "${GO_MODE:-pass}" = fail ]; then
  echo '{"id":"AT-GO","where":"x/x_test.go:TestGo","result":"fail","job":"go"}' > "$AMBIT_ATTACK_DIR/go.jsonl"
  exit 1
fi
echo '{"id":"AT-GO","where":"x/x_test.go:TestGo","result":"pass","job":"go"}' > "$AMBIT_ATTACK_DIR/go.jsonl"
X
cat > "$tmp/hack/attack-report.py" <<'X'
import argparse, glob, json, os
p = argparse.ArgumentParser()
p.add_argument("--records", required=True); p.add_argument("--out", required=True)
p.add_argument("--commit", required=True); p.add_argument("--version", required=True)
p.add_argument("--not-run-approved", default="")
a = p.parse_args()
open(os.environ["ORDER_LOG"], "a").write("report\n")
n = sum(1 for f in glob.glob(a.records + "/*.jsonl") for _ in open(f))
mode = os.environ.get("REPORT_MODE", "pass")
approval = {"ownerApprovedNotRun": a.not_run_approved} if a.not_run_approved else {}
if mode == "fail":
    cases = [{"id": "AT-A", "result": "fail"}]; items = [{"list": "owasp-agentic", "id": "A1", "status": "failed"}]
    summary = {"owasp-agentic": {"tested": 0, "out_of_scope": 0, "failed": 1, "not_run": 0, "total": 1}}
elif mode == "not_run":
    cases = [{"id": "AT-A", "result": "not_run", **approval}]; items = [{"list": "owasp-agentic", "id": "A1", "status": "not_run", **approval}]
    summary = {"owasp-agentic": {"tested": 0, "out_of_scope": 0, "failed": 0, "not_run": 1, "total": 1}}
else:
    cases = [{"id": "AT-A", "result": "pass"}]; items = [{"list": "owasp-agentic", "id": "A1", "status": "tested"}]
    summary = {"owasp-agentic": {"tested": 1, "out_of_scope": 0, "failed": 0, "not_run": 0, "total": 1}}
report = {"schema": "ambit.attack-results/v1", "records": n, "ambit": {"commit": a.commit, "version": a.version},
          "cases": cases, "items": items, "summary": summary}
json.dump(report, open(a.out, "w"))
X
chmod +x "$tmp/hack/attack-go.sh"
echo '{"id":"AT-A","result":"pass"}' > "$tmp/rec/attack-e2e-a/e2e-a.jsonl"
echo '{"id":"AT-C8","result":"pass"}' > "$tmp/rec/attack-release-contracts/contracts.jsonl"
echo '{"id":"AT-I","result":"pass"}' > "$tmp/rec/attack-workload-accounts/workload-accounts.jsonl"
# the same file name in two artifacts must not overwrite each other
echo '{"id":"AT-B","result":"pass"}' > "$tmp/rec/attack-workload-accounts/e2e-a.jsonl"
CAND=0123456789abcdef0123456789abcdef01234567
WORKFLOW=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
run_join() { # run_join REC OUT COMMIT VERSION [APPROVAL]
  local rec=$1 out=$2 commit=$3 version=$4 approval=${5:-} rc=0
  if [ $# -ge 5 ]; then
    (cd "$tmp" && GITHUB_SHA="$WORKFLOW" ORDER_LOG="$tmp/order.log" .github/scripts/proof-attack-join.sh "$rec" "$out" "$commit" "$version" "$approval") > "$tmp/join.out" 2>&1 || rc=$?
  else
    (cd "$tmp" && GITHUB_SHA="$WORKFLOW" ORDER_LOG="$tmp/order.log" .github/scripts/proof-attack-join.sh "$rec" "$out" "$commit" "$version") > "$tmp/join.out" 2>&1 || rc=$?
  fi
  return "$rc"
}
: > "$tmp/order.log"
run_join rec out "$CAND" 0.9.0
python3 -I - "$tmp/out/attack-results.json" "$CAND" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d == {"schema": "ambit.attack-results/v1", "records": 5, "ambit": {"commit": sys.argv[2], "version": "0.9.0"},
             "cases": [{"id": "AT-A", "result": "pass"}], "items": [{"list": "owasp-agentic", "id": "A1", "status": "tested"}],
             "summary": {"owasp-agentic": {"tested": 1, "out_of_scope": 0, "failed": 0, "not_run": 0, "total": 1}}}, d
PY
[[ "$(tr '\n' ' ' < "$tmp/order.log")" == "go report " ]] || { echo "FAIL: order: $(cat "$tmp/order.log")"; exit 1; }
echo "ok   the records, the Go tests and the report are joined in order; the report names the candidate commit, not GITHUB_SHA, and the explicit version"

# Failed attack run: the Go runner exits nonzero and the report records the failure; the report is still written and the gate fails.
: > "$tmp/order.log"
if GO_MODE=fail REPORT_MODE=fail run_join rec out "$CAND" 0.9.0; then echo "FAIL: a failed attack check must fail the join"; exit 1; fi
[[ -s "$tmp/out/attack-results.json" ]] || { echo "FAIL: the failed run did not write attack-results.json"; exit 1; }
grep -q "attack checks failed" "$tmp/join.out" || { echo "FAIL: failed gate message: $(cat "$tmp/join.out")"; exit 1; }
echo "ok   a failed attack run still writes the report, including the Go failure, and the gate fails on failed checks"

# Incomplete attack run: missing records still produce the report; without approval the gate fails on not_run.
rm -rf "$tmp/rec/attack-e2e-a" "$tmp/rec/attack-workload-accounts" "$tmp/out"
if REPORT_MODE=not_run run_join rec out "$CAND" 0.9.0; then echo "FAIL: missing checks without approval must fail the join"; exit 1; fi
[[ -s "$tmp/out/attack-results.json" ]] || { echo "FAIL: the incomplete run did not write attack-results.json"; exit 1; }
grep -q "not run without an owner-approved not_run reason" "$tmp/join.out" || { echo "FAIL: unapproved missing message: $(cat "$tmp/join.out")"; exit 1; }
echo "ok   an incomplete attack run (only the contracts record exists) writes the report and fails on not_run without approval"

# No record artifact at all: the Go tests still run and the report is written, then the gate fails on not_run.
rm -rf "$tmp/rec" "$tmp/out"; mkdir -p "$tmp/rec"
if REPORT_MODE=not_run run_join rec out "$CAND" 0.9.0; then echo "FAIL: no attack records must fail without approval"; exit 1; fi
[[ -s "$tmp/out/attack-results.json" ]] || { echo "FAIL: no records did not write attack-results.json"; exit 1; }
grep -q "not run without an owner-approved not_run reason" "$tmp/join.out" || { echo "FAIL: no records message: $(cat "$tmp/join.out")"; exit 1; }
echo "ok   no downloaded record still writes the report from the Go runner and fails the unapproved not_run gate"

# Owner-approved not_run: separately, the missing check is accepted with the written reason and the join passes.
rm -rf "$tmp/out"
REPORT_MODE=not_run run_join rec out "$CAND" 0.9.0 "owner accepted: e2e runner unavailable"
grep -q "not run with the owner's approval" "$tmp/join.out" || { echo "FAIL: approved message: $(cat "$tmp/join.out")"; exit 1; }
python3 -I - "$tmp/out/attack-results.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d["cases"][0]["ownerApprovedNotRun"] == "owner accepted: e2e runner unavailable", d
assert d["items"][0]["ownerApprovedNotRun"] == "owner accepted: e2e runner unavailable", d
PY
echo "ok   owner-approved not_run cases and items pass the gate after the report records the written reason"

# A failure is never excused by the owner-approved not_run reason.
if GO_MODE=fail REPORT_MODE=fail run_join rec out "$CAND" 0.9.0 "owner accepted missing only"; then echo "FAIL: approval must not excuse a failed check"; exit 1; fi
grep -q "attack checks failed" "$tmp/join.out" || { echo "FAIL: failure gate message: $(cat "$tmp/join.out")"; exit 1; }
echo "ok   an owner-approved not_run reason never excuses a failed check"

# Missing report script or case registry cannot produce a report: fail.
rm -f "$tmp/hack/attack-report.py"
if run_join rec out "$CAND" 0.9.0; then echo "FAIL: a missing report script must fail the join"; exit 1; fi
echo "ok   a missing hack/attack-report.py fails the join"
rm -f "$tmp/test/attack/cases.json"
printf 'pass\n' > "$tmp/hack/attack-report.py"
if run_join rec out "$CAND" 0.9.0; then echo "FAIL: a missing case registry must fail the join"; exit 1; fi
echo "ok   a missing test/attack/cases.json fails the join"
echo "PASS proof-attack-join_test"
