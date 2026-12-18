#!/usr/bin/env bash
# The join of the attack tests in the release run (release-proof.yml, job attack-join; design/ap5.md section 4.4):
# the attack-*.jsonl records of every job of the call of ci.yml, the records of the contracts run on the upgraded cluster (C8, C9, C14),
# and the Go tests (hack/attack-go.sh) become ambit-proven/attack-results.json (hack/attack-report.py).
#   .github/scripts/proof-attack-join.sh <records directory> <output directory> <candidate commit> <candidate version> [owner-approved not_run reason]
# The records directory holds whatever artifacts were downloaded; missing producers are normal after a failed or incomplete
# run. The report is always written first from the evidence that exists (including the Go records the runner writes now).
# The gate then fails on failed checks, and on not_run checks unless the owner gave a written approval reason.
set -euo pipefail
[[ $# -ge 4 && $# -le 5 ]] || { echo "usage: proof-attack-join.sh <records directory> <output directory> <candidate commit> <candidate version> [owner-approved not_run reason]" >&2; exit 2; }
records=$1 out=$2 commit=$3 version=$4 approved=${5:-}
[[ $commit =~ ^[0-9a-f]{40}$ ]] || { echo "::error::the candidate commit '$commit' is not a full 40-character commit ID" >&2; exit 2; }
[[ -n $version ]] || { echo "::error::the candidate version is empty" >&2; exit 2; }
[[ -x hack/attack-go.sh && -f hack/attack-report.py && -f test/attack/cases.json ]] || { echo "::error::hack/attack-go.sh, hack/attack-report.py or test/attack/cases.json is missing (packages AP6 and AP7)"; exit 1; }
mkdir -p "$records" "$out"
records=$(cd "$records" && pwd)
# One folder of records for the scripts: every *.jsonl of every artifact, and the Go records beside them.
flat=$(mktemp -d); trap 'rm -rf "$flat"' EXIT
n=0
while IFS= read -r f; do
  cp "$f" "$flat/$(printf '%03d' "$n")-$(basename "$f")"; n=$((n + 1))
done < <(find "$records" -type f -name '*.jsonl' | sort)
contracts=0
if [ -d "$records/attack-release-contracts" ]; then contracts=$(find "$records/attack-release-contracts" -type f -name '*.jsonl' | wc -l | tr -d ' '); fi
others=$(find "$records" -path "$records/attack-release-contracts" -prune -o -type f -name '*.jsonl' -print | wc -l | tr -d ' ')
echo "$n record file(s) from the jobs before the Go tests: $contracts from the contracts run, $others from the call of ci.yml"
# The Go runner exits 1 when a named test was not run or an infrastructure failure happened; its records (or missing
# records) are what the report reads, so continue to the report writer and let the gate classify them.
go_rc=0
AMBIT_ATTACK_DIR="$flat" hack/attack-go.sh || go_rc=$?
[[ $go_rc -eq 0 ]] || echo "the Go attack runner exited $go_rc; the report classifies its records as pass, fail or not run"
extra=(--commit "$commit" --version "$version")
[[ -z $approved ]] || extra+=(--not-run-approved "$approved")
report_rc=0
python3 -I hack/attack-report.py --records "$flat" --out "$out/attack-results.json" "${extra[@]}" || report_rc=$?
if [[ -s "$out/attack-results.json" ]]; then
  echo "wrote $out/attack-results.json"
else
  echo "::error::hack/attack-report.py wrote no attack-results.json (exit $report_rc)" >&2
  exit 1
fi
gate_rc=0
python3 -I - "$out/attack-results.json" <<'PY' || gate_rc=$?
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
if doc.get("schema") != "ambit.attack-results/v1" or not isinstance(doc.get("cases"), list) or not doc["cases"] or not isinstance(doc.get("items"), list) or not doc["items"]:
    print("::error::attack-results.json is malformed: schema, cases or items are missing")
    sys.exit(1)
failed, unapproved, approved = [], [], []
for c in doc.get("cases", []):
    if c.get("result") == "fail":
        failed.append(c.get("id", "?"))
    elif c.get("result") == "not_run":
        reason = c.get("ownerApprovedNotRun", "")
        (approved if isinstance(reason, str) and reason else unapproved).append(c.get("id", "?"))
for it in doc.get("items", []):
    if it.get("status") == "failed":
        failed.append(it.get("list", "") + "/" + it.get("id", "?"))
    elif it.get("status") == "not_run":
        reason = it.get("ownerApprovedNotRun", "")
        (approved if isinstance(reason, str) and reason else unapproved).append(it.get("list", "") + "/" + it.get("id", "?"))
if failed:
    print("::error::attack checks failed: " + ", ".join(failed[:12]) + (" ..." if len(failed) > 12 else ""))
    sys.exit(1)
if unapproved:
    print("::error::attack checks not run without an owner-approved not_run reason: " + ", ".join(unapproved[:12]) + (" ..." if len(unapproved) > 12 else ""))
    sys.exit(1)
if approved:
    reasons = sorted({c.get("ownerApprovedNotRun", "") for c in doc.get("cases", []) if c.get("result") == "not_run"} |
                     {i.get("ownerApprovedNotRun", "") for i in doc.get("items", []) if i.get("status") == "not_run"})
    print("::notice::attack checks not run with the owner's approval: " + ", ".join(approved[:12]) + " (" + "; ".join(reasons) + ")")
PY
[[ $gate_rc -eq 0 ]] || exit "$gate_rc"
[[ $report_rc -eq 0 ]] || exit "$report_rc"
