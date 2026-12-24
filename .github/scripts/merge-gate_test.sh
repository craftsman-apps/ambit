#!/usr/bin/env bash
# Tests for merge-gate.sh: which job results let a merge pass.
set -euo pipefail
cd "$(dirname "$0")"
fails=0

# all_ok: every job succeeded and every job is needed
run() { # run <want rc> <name> [VAR=value...]   (starts from "everything succeeded and is needed")
  local want=$1 name=$2; shift 2
  local rc=0
  env R_CHANGES=success R_CHANGES_TEST=success R_BUILD=success R_SCAN=success R_IMAGE=success R_INTEROP=success R_CLI_UNIT=success R_CLI_UNIT_MACOS=success \
    R_CLI_LOCAL=success R_CLI_INSTALL=success R_WORKLOAD_ACCOUNTS=success R_CLI_GITOPS=success R_CLI_K3S=success R_CLI_PARTIAL=success \
    R_CLI_SNAPSHOT=success R_QUICKSTART=success R_E2E=success \
    W_BUILD=true W_SCAN=true W_INTEROP=true W_CLI_KIND=true W_SNAPSHOT=true W_QUICKSTART=true W_E2E=true DRAFT=false \
    "$@" ./merge-gate.sh >/dev/null || rc=$?
  if [ "$rc" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want exit $want, got $rc"; fails=$((fails + 1)); fi
}

run 0 "everything passed"
run 1 "e2e failed" R_E2E=failure
run 1 "e2e cancelled" R_E2E=cancelled
run 1 "e2e skipped although changes.sh says it is needed" R_E2E=skipped
run 1 "scan failed" R_SCAN=failure
run 1 "scan skipped although changes.sh says it is needed" R_SCAN=skipped
run 0 "scan skipped on purpose (documentation only)" R_SCAN=skipped W_SCAN=false
run 1 "quickstart skipped although needed" R_QUICKSTART=skipped
run 0 "e2e skipped on purpose (documentation only)" R_E2E=skipped W_E2E=false
run 0 "a documentation-only change skips everything" R_BUILD=skipped W_BUILD=false R_SCAN=skipped W_SCAN=false R_IMAGE=skipped R_INTEROP=skipped W_INTEROP=false \
  R_CLI_LOCAL=skipped R_CLI_INSTALL=skipped R_WORKLOAD_ACCOUNTS=skipped R_CLI_GITOPS=skipped R_CLI_K3S=skipped R_CLI_PARTIAL=skipped W_CLI_KIND=false \
  R_CLI_SNAPSHOT=skipped W_SNAPSHOT=false R_QUICKSTART=skipped W_QUICKSTART=false R_E2E=skipped W_E2E=false
run 0 "draft pull request: quickstart and e2e skipped" DRAFT=true R_QUICKSTART=skipped R_E2E=skipped
run 1 "draft pull request: build still has to pass" DRAFT=true R_BUILD=failure
run 1 "draft pull request: scan still has to pass" DRAFT=true R_SCAN=failure
run 1 "draft pull request: cli-local may not be skipped when needed" DRAFT=true R_CLI_LOCAL=skipped
run 1 "build skipped although needed" R_BUILD=skipped
run 1 "image failed" R_IMAGE=failure
run 1 "cli-unit skipped (it always runs)" R_CLI_UNIT=skipped
run 1 "the macOS leg of cli-unit failed (both tries)" R_CLI_UNIT_MACOS=failure
run 1 "the macOS leg of cli-unit was cancelled" R_CLI_UNIT_MACOS=cancelled
run 1 "the macOS leg of cli-unit skipped (it always runs)" R_CLI_UNIT_MACOS=skipped
run 1 "the macOS leg of cli-unit has no result" R_CLI_UNIT_MACOS=
run 1 "changes failed" R_CHANGES=failure
run 1 "changes-test skipped" R_CHANGES_TEST=skipped
run 1 "a result that is missing" R_CLI_PARTIAL=
# workload-accounts was a step of cli-install; as its own job the gate requires it exactly as it requires cli-install
run 1 "workload-accounts failed" R_WORKLOAD_ACCOUNTS=failure
run 1 "workload-accounts cancelled" R_WORKLOAD_ACCOUNTS=cancelled
run 1 "workload-accounts skipped although changes.sh says it is needed" R_WORKLOAD_ACCOUNTS=skipped
run 1 "workload-accounts has no result" R_WORKLOAD_ACCOUNTS=
run 1 "workload-accounts timed out (a job result the gate does not know)" R_WORKLOAD_ACCOUNTS=timed_out
run 0 "workload-accounts skipped on purpose (cli_kind false)" R_WORKLOAD_ACCOUNTS=skipped R_CLI_INSTALL=skipped W_CLI_KIND=false R_CLI_LOCAL=skipped R_CLI_GITOPS=skipped R_CLI_K3S=skipped R_CLI_PARTIAL=skipped
run 1 "workload-accounts skipped while cli-install ran (cli_kind true)" R_WORKLOAD_ACCOUNTS=skipped R_CLI_INSTALL=success
run 1 "cli-install failed although workload-accounts passed" R_CLI_INSTALL=failure
run 1 "cli-install skipped although needed" R_CLI_INSTALL=skipped
run 0 "a draft pull request: both jobs ran and passed" DRAFT=true
run 1 "a draft pull request: workload-accounts may not be skipped when needed" DRAFT=true R_WORKLOAD_ACCOUNTS=skipped
run 1 "an unknown wanted value counts as needed" R_E2E=skipped W_E2E=

# The full e2e runs in the merge queue (MERGE_QUEUE is "true"): a pull request may skip it, nothing else may.
run 0 "pull request, queue on: e2e not run there" EVENT=pull_request QUEUE=true R_E2E=skipped
run 1 "pull request, queue off: e2e skipped by mistake" EVENT=pull_request QUEUE= R_E2E=skipped
run 1 "pull request, QUEUE=false: e2e skipped by mistake" EVENT=pull_request QUEUE=false R_E2E=skipped
run 1 "merge queue run: e2e skipped although needed" EVENT=merge_group QUEUE=true R_E2E=skipped
run 1 "manual run: e2e skipped although needed" EVENT=workflow_dispatch QUEUE=true R_E2E=skipped
run 0 "merge queue run: everything ran" EVENT=merge_group QUEUE=true
run 1 "merge queue run: e2e failed" EVENT=merge_group QUEUE=true R_E2E=failure
run 1 "pull request, queue on: quickstart may not be skipped by mistake" EVENT=pull_request QUEUE=true R_QUICKSTART=skipped
run 1 "pull request, queue on: e2e failure still fails" EVENT=pull_request QUEUE=true R_E2E=failure
run 0 "merge queue run: documentation only skips e2e on purpose" EVENT=merge_group QUEUE=true R_E2E=skipped W_E2E=false
run 0 "pull request, QUEUE=TRUE (Actions ignores case): e2e not run there" EVENT=pull_request QUEUE=TRUE R_E2E=skipped
run 1 "a draft flag on a merge queue run does not excuse a skipped e2e" EVENT=merge_group DRAFT=true R_E2E=skipped
run 1 "a draft flag on a manual run does not excuse a skipped quickstart" EVENT=workflow_dispatch DRAFT=true R_QUICKSTART=skipped
# ci.yml: workload-accounts is a job with the condition of cli-install, the gate needs it and gets its result, and cli-install no longer runs the script
wa_if=$(awk '/^  workload-accounts:/{f=1;next} f&&/^  [a-z]/{exit} f&&/^    if:/{print;exit}' ../workflows/ci.yml)
ci_if=$(awk '/^  cli-install:/{f=1;next} f&&/^  [a-z]/{exit} f&&/^    if:/{print;exit}' ../workflows/ci.yml)
[ -n "$wa_if" ] && [ "$wa_if" = "$ci_if" ] && echo "ok   ci.yml: workload-accounts has the condition of cli-install" || { echo "FAIL ci.yml: workload-accounts if '$wa_if' vs cli-install '$ci_if'"; fails=$((fails + 1)); }
wa_needs=$(awk '/^  workload-accounts:/{f=1;next} f&&/^  [a-z]/{exit} f&&/^    needs:/{print;exit}' ../workflows/ci.yml)
ci_needs=$(awk '/^  cli-install:/{f=1;next} f&&/^  [a-z]/{exit} f&&/^    needs:/{print;exit}' ../workflows/ci.yml)
[ -n "$wa_needs" ] && [ "$wa_needs" = "$ci_needs" ] && echo "ok   ci.yml: workload-accounts needs what cli-install needs" || { echo "FAIL ci.yml: workload-accounts needs '$wa_needs' vs '$ci_needs'"; fails=$((fails + 1)); }
awk '/^  merge-gate:/{f=1;next} f&&/^  [a-z]/{f=0} f&&/^    needs: .*workload-accounts,/{n=1} f&&/R_WORKLOAD_ACCOUNTS: \$\{\{ needs.workload-accounts.result \}\}/{r=1} END{exit !(n&&r)}' ../workflows/ci.yml && echo "ok   ci.yml: the gate needs workload-accounts and gets its result" || { echo "FAIL ci.yml: the gate does not get workload-accounts"; fails=$((fails + 1)); }
awk '/^  workload-accounts:/{f=1;next} f&&/^  [a-z]/{f=0} f&&/run: test\/workload-accounts.sh/{found=1} END{exit !found}' ../workflows/ci.yml && echo "ok   ci.yml: the job workload-accounts runs test/workload-accounts.sh" || { echo "FAIL ci.yml: workload-accounts does not run its script"; fails=$((fails + 1)); }
[ "$(grep -c 'run: test/workload-accounts.sh' ../workflows/ci.yml)" = 1 ] && echo "ok   ci.yml: test/workload-accounts.sh runs in one job only" || { echo "FAIL ci.yml: test/workload-accounts.sh runs in $(grep -c 'run: test/workload-accounts.sh' ../workflows/ci.yml) steps"; fails=$((fails + 1)); }
awk '/^  cli-install:/{f=1;next} f&&/^  [a-z]/{f=0} f&&/test\/cli-install.sh/{found=1} END{exit !found}' ../workflows/ci.yml && echo "ok   ci.yml: cli-install still runs test/cli-install.sh" || { echo "FAIL ci.yml: cli-install lost its script"; fails=$((fails + 1)); }
# The attack records: each job that writes them uploads attack-<AMBIT_ATTACK_JOB>, the release run collects "attack-*", and nothing is named attack-cli-install
for j in workload-accounts cli-partial; do
  awk -v j="$j" '$0 == "  " j ":"{f=1;next} f&&/^  [a-z]/{f=0} f&&$0 ~ "AMBIT_ATTACK_JOB: " j "$"{a=1} f&&$0 ~ "name: attack-" j ","{u=1} END{exit !(a&&u)}' ../workflows/ci.yml && echo "ok   ci.yml: $j writes its records as AMBIT_ATTACK_JOB $j and uploads attack-$j" || { echo "FAIL ci.yml: $j job name and attack artifact do not match"; fails=$((fails + 1)); }
done
grep -q 'pattern: "attack-\*"' ../workflows/release-proof.yml && ! grep -q 'attack-cli-install' ../workflows/ci.yml ../workflows/release-proof.yml && echo "ok   release-proof.yml collects attack-*; no attack-cli-install is expected" || { echo "FAIL release-proof.yml attack-* collection or a stale attack-cli-install"; fails=$((fails + 1)); }
# ci.yml: the gate always runs, even when a job it needs failed or was skipped
awk '/^  merge-gate:/{f=1} f&&/^    if: always\(\)/{found=1} END{exit !found}' ../workflows/ci.yml && echo "ok   ci.yml: merge-gate runs always()" || { echo "FAIL merge-gate has no if: always()"; fails=$((fails + 1)); }
# ci.yml: e2e leaves the pull request only when MERGE_QUEUE is "true", and the gate gets the event and the variable
grep -q "github.event_name != 'pull_request' || vars.MERGE_QUEUE != 'true'" ../workflows/ci.yml && echo "ok   ci.yml: e2e runs on a pull request only without MERGE_QUEUE" || { echo "FAIL ci.yml e2e condition"; fails=$((fails + 1)); }
grep -q 'EVENT: ${{ github.event_name }}' ../workflows/ci.yml && grep -q 'QUEUE: ${{ vars.MERGE_QUEUE }}' ../workflows/ci.yml && echo "ok   ci.yml: the gate gets EVENT and QUEUE" || { echo "FAIL ci.yml gate env"; fails=$((fails + 1)); }
grep -q '^  workflow_dispatch:' ../workflows/ci.yml && echo "ok   ci.yml: a manual run is possible" || { echo "FAIL no workflow_dispatch"; fails=$((fails + 1)); }

# Matrix legs: a matrix that reports success is checked leg by leg (GitHub has reported success for a cancelled leg).
JOBS=$(mktemp); trap 'rm -f "$JOBS"' EXIT
all_legs() { printf '%s\n' "cli-unit (ubuntu-latest)|success" "cli-unit (macos-latest)|success" "cli-unit (windows-latest)|success"
  ./e2e-parts.sh | jq -r '.[].name | "e2e (\(.))|success"'; }
all_legs > "$JOBS";                                                     run 0 "every leg succeeded" JOBS_FILE="$JOBS"
all_legs | grep -v "e2e (c)" > "$JOBS";                                  run 1 "a leg of e2e is missing although e2e reports success" JOBS_FILE="$JOBS"
all_legs | sed 's/e2e (e)|success/e2e (e)|cancelled/' > "$JOBS";         run 1 "a leg of e2e was cancelled" JOBS_FILE="$JOBS"
all_legs | grep -v "windows" > "$JOBS";                                  run 1 "a leg of cli-unit is missing" JOBS_FILE="$JOBS"
all_legs | grep -v "macos" > "$JOBS";                                    run 1 "the macOS leg of cli-unit is missing" JOBS_FILE="$JOBS"
all_legs | sed 's/cli-unit (macos-latest)|success/cli-unit (macos-latest)|cancelled/' > "$JOBS"; run 1 "the macOS leg of cli-unit was cancelled although the job reports success" JOBS_FILE="$JOBS"
all_legs | grep -v "e2e" > "$JOBS";                                      run 0 "e2e skipped on purpose: its legs are not looked for" JOBS_FILE="$JOBS" R_E2E=skipped W_E2E=false
# a manual run limited to some parts: only those legs are expected
{ all_legs | grep -v "e2e"; echo "e2e (f)|success"; } > "$JOBS";                             run 0 "a manual run of part f: only leg f is expected" JOBS_FILE="$JOBS" E2E_PARTS=f
{ all_legs | grep -v "e2e"; echo "e2e (f)|cancelled"; } > "$JOBS";                              run 1 "a manual run of part f: leg f cancelled" JOBS_FILE="$JOBS" E2E_PARTS=f
all_legs > "$JOBS";                                                     run 0 "E2E_PARTS with only spaces: every leg" JOBS_FILE="$JOBS" E2E_PARTS="  "
all_legs | grep -v "e2e (f)" > "$JOBS";                                  run 1 "leg f is missing (a part the old gate did not know)" JOBS_FILE="$JOBS"
all_legs | sed 's/e2e (g2)|success/e2e (g2)|failure/' > "$JOBS";         run 1 "leg g2 failed although e2e reports success" JOBS_FILE="$JOBS"
{ all_legs | grep -v "e2e (g"; echo "e2e (g)|success"; } > "$JOBS";          run 1 "the old leg g does not stand for g1 to g3" JOBS_FILE="$JOBS"
run 1 "the list of jobs cannot be read" JOBS_FILE=/nonexistent
# every part of the matrix is a leg the gate requires: with any one leg of the matrix missing, the gate fails
for part in $(./e2e-parts.sh | jq -r '.[].name'); do
  all_legs | grep -vxF "e2e ($part)|success" > "$JOBS"; run 1 "the gate requires leg $part of the matrix" JOBS_FILE="$JOBS"
done
# the refusal part carries the attack step too (its steps are in e2e-parts.sh, one list for both the job and the gate)
steps=$(./e2e-parts.sh refusal | jq -r '.[0].steps')
if [ "$steps" = "refusal attack1 attack2 evidence" ]; then echo "ok   the refusal part runs refusal, attack1, attack2 and evidence"; else echo "FAIL the refusal part steps: want 'refusal attack1 attack2 evidence', got '$steps'"; fails=$((fails + 1)); fi
# ci.yml takes its matrix from e2e-parts.sh (the one list)
grep -q 'part: ${{ fromJSON(needs.changes.outputs.e2e_parts) }}' ../workflows/ci.yml && echo "ok   ci.yml: the e2e matrix comes from e2e-parts.sh" || { echo "FAIL ci.yml e2e matrix is not from e2e-parts.sh"; fails=$((fails + 1)); }
# ci.yml: the check "cli-unit (macos-latest)" comes from the job cli-unit-macos (two tries), not from the cli-unit matrix, and the gate waits for it
awk '/^  cli-unit-macos:/{f=1} f&&/^    name: cli-unit \(macos-latest\)/{n=1} f&&/^    if: always\(\)/{a=1} END{exit !(n&&a)}' ../workflows/ci.yml && echo "ok   ci.yml: cli-unit-macos is named cli-unit (macos-latest) and always runs" || { echo "FAIL ci.yml cli-unit-macos name or if: always()"; fails=$((fails + 1)); }
grep -q 'matrix: { os: \[ubuntu-latest, windows-latest\] }' ../workflows/ci.yml && echo "ok   ci.yml: the cli-unit matrix has no macOS leg (cli-unit-macos is that leg)" || { echo "FAIL ci.yml cli-unit matrix"; fails=$((fails + 1)); }
grep -q 'R_CLI_UNIT_MACOS: ${{ needs.cli-unit-macos.result }}' ../workflows/ci.yml && grep -qE '^    needs: \[.*cli-unit, cli-unit-macos,' ../workflows/ci.yml && echo "ok   ci.yml: the gate needs cli-unit-macos and gets its result" || { echo "FAIL ci.yml gate does not use cli-unit-macos"; fails=$((fails + 1)); }
# ci.yml: the scan runs as a reusable workflow on pull requests and merge groups, and the gate waits for it
grep -q 'uses: ./.github/workflows/scan.yml' ../workflows/ci.yml && echo "ok   ci.yml: the scan job calls the reusable scan workflow" || { echo "FAIL ci.yml scan job"; fails=$((fails + 1)); }
grep -q 'R_SCAN: ${{ needs.scan.result }}' ../workflows/ci.yml && awk '/^  merge-gate:/{f=1} f&&/^    needs: .*scan,/{found=1} END{exit !found}' ../workflows/ci.yml && echo "ok   ci.yml: the gate needs scan and gets its result" || { echo "FAIL ci.yml gate does not use scan"; fails=$((fails + 1)); }
# ci.yml: called as a reusable workflow, the caller prefix is stripped from job names at every level of nesting
filter=$(grep -F -- '--jq' ../workflows/ci.yml | grep -F 'jobs.txt' | sed -E "s/.*--jq '([^']*)'.*/\1/")
if [ -z "$filter" ]; then echo "FAIL: ci.yml gate jq filter not found"; fails=$((fails + 1)); fi
recorded=$(printf '%s\n' '{"jobs":[{"name":"proof / attack-tests / e2e (a)","conclusion":"success"},{"name":"ci-call / cli-unit (ubuntu-latest)","conclusion":"success"},{"name":"merge-gate","conclusion":"success"}]}' | CALLED=true jq -r "$filter")
want=$(printf '%s\n' 'e2e (a)|success' 'cli-unit (ubuntu-latest)|success' 'merge-gate|success')
[ "$recorded" = "$want" ] && echo "ok   ci.yml: called by another workflow, job names lose every caller prefix (nested calls too)" || { echo "FAIL: prefixes: $recorded"; fails=$((fails + 1)); }
recorded=$(printf '%s\n' '{"jobs":[{"name":"e2e (a)","conclusion":"success"}]}' | CALLED= jq -r "$filter")
[ "$recorded" = 'e2e (a)|success' ] && echo "ok   ci.yml: not called, job names stay as they are" || { echo "FAIL: direct names: $recorded"; fails=$((fails + 1)); }

# The release run (release-proof.yml, job collect) judges the call of ci.yml by the same rule when macOS gave no runner:
# proof-attack-result.sh, on the jobs of the run.
CALL=$(mktemp); trap 'rm -f "$JOBS" "$CALL"' EXIT
call_jobs() { # the jobs of a release run in which the first macOS try lost its runner and the second one passed
  printf '%s\t%s\t%s\n' "attack-tests / cli-unit macos, first try" cancelled 0 "attack-tests / cli-unit macos, second try" success 9 \
    "attack-tests / cli-unit (macos-latest)" success 4 "attack-tests / merge-gate" success 6 "attack-tests / e2e (a)" success 30 \
    "attack-tests / quickstart" skipped 0 "restarts" failure 20
}
result() { # result <want> <name> <result of the call> [sed expression on the jobs]
  call_jobs | sed "${4:-b}" > "$CALL"
  local got; got=$(./proof-attack-result.sh "$3" "$CALL" 2>/dev/null)
  if [ "$got" = "$1" ]; then echo "ok   $2"; else echo "FAIL $2: want $1, got $got"; fails=$((fails + 1)); fi
}
tab=$(printf '\t')
result success "a lost first try and a passed second try count as passed" abandoned
result success "the same when the call ends cancelled" cancelled
result success "the call passed: the jobs are not looked at" success d
result skipped "a skipped call stays skipped" skipped
result failure "a failed call stays a failure, also when no job of the list failed" failure
result success "a caller of release-proof.yml adds its job name in front" abandoned "s/^attack-tests/proof \/ attack-tests/"
result failure "a first try that ran and failed stays a failure" failure "s/first try${tab}cancelled${tab}0/first try${tab}failure${tab}9/"
result abandoned "a first try that started a step (time limit) stays a failure" abandoned "s/first try${tab}cancelled${tab}0/first try${tab}cancelled${tab}5/"
result abandoned "a failed second try" abandoned "s/second try${tab}success/second try${tab}failure/"
result abandoned "no second try" abandoned "/second try/d"
result abandoned "a failed macOS check" abandoned "s/(macos-latest)${tab}success/(macos-latest)${tab}failure/"
result failure "another failed job of the call" failure "s/e2e (a)${tab}success/e2e (a)${tab}failure/"
result abandoned "another lost job of the call" abandoned "s/e2e (a)${tab}success${tab}30/e2e (a)${tab}cancelled${tab}0/"
result failure "a failed merge gate" failure "s/merge-gate${tab}success/merge-gate${tab}failure/"
result abandoned "no jobs" abandoned d
for n in "cli-unit macos, first try" "cli-unit macos, second try" "cli-unit (macos-latest)"; do
  grep -qF "    name: $n" ../workflows/ci.yml && echo "ok   ci.yml: the job '$n' that proof-attack-result.sh names exists" || { echo "FAIL ci.yml has no job named '$n'"; fails=$((fails + 1)); }
done
grep -q 'proof-attack-result.sh "$ATTACK_CALL"' ../workflows/release-proof.yml && echo "ok   release-proof.yml: collect uses proof-attack-result.sh" || { echo "FAIL release-proof.yml does not use proof-attack-result.sh"; fails=$((fails + 1)); }

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
