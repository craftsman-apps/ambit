#!/usr/bin/env bash
# The result of the call of ci.yml in the release run (release-proof.yml, job collect). GitHub gives the whole call the result
# "abandoned" or "cancelled" when "cli-unit macos, first try" got no runner, also when the second try passed and every check
# of ci.yml is green. Prints "success" for exactly that case, and the given result for every other one.
#   .github/scripts/proof-attack-result.sh <result of the call> <jobs file>
# The jobs file has one line for each job of the run: name <tab> conclusion <tab> number of steps.
set -euo pipefail
result=${1:-} jobs=${2:?usage: proof-attack-result.sh <result of the call> <jobs file>}
# "failure" stays: a call can fail without a failed job in the list.
case "$result" in abandoned | cancelled) ;; *) echo "$result"; exit 0 ;; esac
if awk -F'\t' '
  # a caller of release-proof.yml adds its own job names in front: "proof / attack-tests / e2e (a)"
  !match($1, /(^| \/ )attack-tests \/ /) { next }
  { name = substr($1, RSTART + RLENGTH) }
  # a first try that never started a step lost its runner; one that started a step ran and failed or hit its time limit
  name == "cli-unit macos, first try" && ($2 == "cancelled" || $2 == "abandoned") && $3 == "0" { lost = 1; next }
  name == "cli-unit macos, second try" && $2 == "success" { second = 1; next }
  name == "cli-unit (macos-latest)" && $2 == "success" { macos = 1; next }
  name == "merge-gate" && $2 == "success" { gate = 1; next }
  $2 != "success" && $2 != "skipped" { bad = 1 }
  END { exit !(lost && second && macos && gate && !bad) }' "$jobs"; then
  echo "::notice::cli-unit macos, first try had no runner and the second try passed: the attack tests count as passed" >&2
  echo success
else
  echo "$result"
fi
