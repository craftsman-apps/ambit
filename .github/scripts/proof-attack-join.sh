#!/usr/bin/env bash
# The join of the attack tests in the release run (release-proof.yml, job attack-join; design/ap5.md section 4.4):
# the attack-*.jsonl records of every job of the call of ci.yml, the records of the contracts run on the upgraded cluster (C8, C9, C14),
# and the Go tests (hack/attack-go.sh) become ambit-proven/attack-results.json (hack/attack-report.py).
#   .github/scripts/proof-attack-join.sh <records directory> <output directory>
# The records directory holds the downloaded artifacts: one folder per artifact (attack-<job>/<job>.jsonl). The two scripts of
# package AP7 are called as the two marked lines below; when their interface differs, change only those lines.
set -euo pipefail
records=${1:?usage: proof-attack-join.sh <records directory> <output directory>}
out=${2:?usage: proof-attack-join.sh <records directory> <output directory>}
[[ -x hack/attack-go.sh && -f hack/attack-report.py ]] || { echo "::error::hack/attack-go.sh or hack/attack-report.py is missing (package AP7)"; exit 1; }
mkdir -p "$records" "$out"
# One folder of records for the scripts: every *.jsonl of every artifact, and the Go records beside them.
flat=$(mktemp -d); trap 'rm -rf "$flat"' EXIT
n=0
while IFS= read -r f; do
  cp "$f" "$flat/$(printf '%03d' "$n")-$(basename "$f")"; n=$((n + 1))
done < <(find "$records" -type f -name '*.jsonl' | sort)
echo "$n record file(s) from the jobs"
[[ "$n" -gt 0 ]] || { echo "::error::no attack-*.jsonl record of any job: the call of ci.yml wrote none"; exit 1; }
# The contracts run is one artifact; the jobs of the call of ci.yml upload their own (package AP6 adds that upload). Records of the contracts
# run alone mean that the call uploaded nothing.
folders=$(find "$records" -type f -name '*.jsonl' -exec dirname {} \; | sort -u | wc -l | tr -d ' ')
[[ "$folders" -gt 1 ]] || { echo "::error::only one artifact has attack records: the jobs of the call of ci.yml uploaded none (attack-<job> artifacts with <job>.jsonl)"; exit 1; }
AMBIT_ATTACK_DIR="$flat" hack/attack-go.sh                                      # <- the interface of hack/attack-go.sh (AP7)
python3 -I hack/attack-report.py --records "$flat" --out "$out/attack-results.json"   # <- the interface of hack/attack-report.py (AP7)
[[ -s "$out/attack-results.json" ]] || { echo "::error::hack/attack-report.py wrote no attack-results.json"; exit 1; }
echo "wrote $out/attack-results.json"
