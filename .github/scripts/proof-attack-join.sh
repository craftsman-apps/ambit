#!/usr/bin/env bash
# The join of the attack tests in the release run (release-proof.yml, job attack-join; design/ap5.md section 4.4):
# the attack-*.jsonl records of every job of the call of ci.yml, the records of the contracts run on the upgraded cluster (C8, C9, C14),
# and the Go tests (hack/attack-go.sh) become ambit-proven/attack-results.json (hack/attack-report.py).
#   .github/scripts/proof-attack-join.sh <records directory> <output directory>
# The records directory holds the downloaded artifacts: one folder per artifact (attack-<job>/<job>.jsonl). The two scripts of
# package AP7 are called as the two marked lines below; when their interface differs, change only those lines.
# Both producers must have written records: the contracts run (artifact attack-release-contracts) and the jobs of the call of
# ci.yml (package AP6 adds their upload steps). A join without one of them would let an incomplete run pass as complete.
set -euo pipefail
records=${1:?usage: proof-attack-join.sh <records directory> <output directory>}
out=${2:?usage: proof-attack-join.sh <records directory> <output directory>}
[[ -x hack/attack-go.sh && -f hack/attack-report.py && -f test/attack/cases.json ]] || { echo "::error::hack/attack-go.sh, hack/attack-report.py or test/attack/cases.json is missing (packages AP6 and AP7)"; exit 1; }
mkdir -p "$records" "$out"
records=$(cd "$records" && pwd)
# One folder of records for the scripts: every *.jsonl of every artifact, and the Go records beside them.
flat=$(mktemp -d); trap 'rm -rf "$flat"' EXIT
n=0
while IFS= read -r f; do
  cp "$f" "$flat/$(printf '%03d' "$n")-$(basename "$f")"; n=$((n + 1))
done < <(find "$records" -type f -name '*.jsonl' | sort)
[[ "$n" -gt 0 ]] || { echo "::error::no attack-*.jsonl record of any job: the contracts run and the call of ci.yml wrote none"; exit 1; }
contracts=0
if [ -d "$records/attack-release-contracts" ]; then contracts=$(find "$records/attack-release-contracts" -type f -name '*.jsonl' | wc -l | tr -d ' '); fi
[[ "$contracts" -gt 0 ]] || { echo "::error::the contracts run on the upgraded cluster wrote no attack-*.jsonl record (artifact attack-release-contracts is missing or empty)"; exit 1; }
others=$(find "$records" -path "$records/attack-release-contracts" -prune -o -type f -name '*.jsonl' -print | wc -l | tr -d ' ')
[[ "$others" -gt 0 ]] || { echo "::error::the call of ci.yml wrote no attack-*.jsonl record (the attack-<job> artifacts of packages AP6 and AP7 are missing or empty)"; exit 1; }
echo "$n record file(s) from the jobs: $contracts from the contracts run, $others from the call of ci.yml"
AMBIT_ATTACK_DIR="$flat" hack/attack-go.sh                                      # <- the interface of hack/attack-go.sh (AP7)
python3 -I hack/attack-report.py --records "$flat" --out "$out/attack-results.json"   # <- the interface of hack/attack-report.py (AP7)
[[ -s "$out/attack-results.json" ]] || { echo "::error::hack/attack-report.py wrote no attack-results.json"; exit 1; }
echo "wrote $out/attack-results.json"
