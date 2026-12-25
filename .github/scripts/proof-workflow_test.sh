#!/usr/bin/env bash
# The shape of release-proof.yml (the comparison of two releases is fair, three jobs) and the steps that fail its jobs: see
# proof-workflow_test.py.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
python3 -I .github/scripts/proof-workflow_test.py .github/workflows/release-proof.yml
# The test must fail on the old order: the candidate measured on a second cluster after the contracts.
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
python3 -I - .github/workflows/release-proof.yml "$tmp/old.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
# swap the candidate bench and contracts steps: the candidate is measured after the contracts
a = t.index('      - name: "Candidate: test/bench.sh"'); b = t.index("      - name: Pod Security restricted")
bench = t[a:b]
t = t[:a] + t[b:]
c = t.index("      - name: The attack records of the contracts run")
t = t[:c] + bench + t[c:]
open(sys.argv[2], "w").write(t)
PY
if python3 -I .github/scripts/proof-workflow_test.py "$tmp/old.yml" 2>"$tmp/err"; then echo "FAIL: a candidate bench after the contracts must fail the test"; exit 1; fi
grep -q "not in this order" "$tmp/err" || { echo "FAIL: the order problem is not named"; cat "$tmp/err"; exit 1; }
echo "ok   a candidate bench that comes after the contracts is refused"
python3 -I - .github/workflows/release-proof.yml "$tmp/nosettle.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
i = t.rindex("          SETTLE: ${{ env.BENCH_SETTLE }}\n")
open(sys.argv[2], "w").write(t[:i] + t[i + len("          SETTLE: ${{ env.BENCH_SETTLE }}\n"):])
PY
if python3 -I .github/scripts/proof-workflow_test.py "$tmp/nosettle.yml" 2>"$tmp/err"; then echo "FAIL: a bench without SETTLE must fail the test"; exit 1; fi
grep -q "must set SETTLE" "$tmp/err" || { echo "FAIL: the missing SETTLE is not named"; cat "$tmp/err"; exit 1; }
echo "ok   a candidate bench without the same SETTLE is refused"
# The gate must be required: without it, a full run does not check the preset gate; with a failure swallowed, it cannot fail the run.
python3 -I - .github/workflows/release-proof.yml "$tmp/nogate.yml" "$tmp/swallow.yml" "$tmp/always.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
a = t.index("      - uses: actions/setup-go@"); b = t.index("  measure:\n")
open(sys.argv[2], "w").write(t[:a] + "\n" + t[b:])
open(sys.argv[3], "w").write(t.replace('          exit "$status"\n', "          exit 0\n", 1).replace("        id: preset_gate\n", "        id: preset_gate\n        continue-on-error: true\n", 1))
open(sys.argv[4], "w").write(t.replace("        id: preset_gate\n        if: ${{ !inputs.measure_only }}\n", "        id: preset_gate\n", 1))
PY
for v in nogate:"preset_gate" swallow:"failed gate fails its step" always:"skipped in a measure-only run"; do
  f=${v%%:*}; msg=${v#*:}
  if python3 -I .github/scripts/proof-workflow_test.py "$tmp/$f.yml" 2>"$tmp/err"; then echo "FAIL: $f must fail the test"; exit 1; fi
  grep -q "$msg" "$tmp/err" || { echo "FAIL: $f: '$msg' is not named"; cat "$tmp/err"; exit 1; }
  echo "ok   $f is refused"
done
python3 -I - .github/workflows/release-proof.yml "$tmp/status0.yml" "$tmp/shallow.yml" "$tmp/mAlways.yml" "$tmp/join.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
open(sys.argv[2], "w").write(t.replace("status=$?\n", "status=0\n", 1))
open(sys.argv[3], "w").write(t.replace("fetch-depth: 0, persist", "fetch-depth: 1, persist", 1))
open(sys.argv[4], "w").write(t.replace("  measure:\n    needs: plan\n", "  measure:\n    needs: plan\n    if: ${{ !cancelled() }}\n", 1))
open(sys.argv[5], "w").write(t.replace("!cancelled() && needs.plan.result == 'success' && needs.plan.outputs.attack == 'true' && !inputs.measure_only", "!cancelled() && needs.plan.outputs.attack == 'true' && !inputs.measure_only", 1))
PY
for v in status0:"keeps the exit status" shallow:"full history" mAlways:"a failed gate stops it" join:"attack-join"; do
  f=${v%%:*}; msg=${v#*:}
  if python3 -I .github/scripts/proof-workflow_test.py "$tmp/$f.yml" 2>"$tmp/err"; then echo "FAIL: $f must fail the test"; exit 1; fi
  grep -q "$msg" "$tmp/err" || { echo "FAIL: $f: '$msg' is not named"; cat "$tmp/err"; exit 1; }
  echo "ok   $f is refused"
done
# The artifact upload refuses some characters in file names: the step after restarts.sh must fail on such a name.
python3 -I - .github/workflows/release-proof.yml "$tmp/names.sh" <<'PY'
import sys, textwrap
t = open(sys.argv[1]).read()
name = "      - name: The restarts verdict and the result file names\n"
if name not in t: sys.exit("FAIL: the step that checks the result file names is missing")
a = t.index(name)
if not t.index("        run: test/restarts.sh\n") < a < t.index('      - name: "Diagnostics (a failed setup or suite)"'):
    sys.exit("FAIL: the file name check must come right after test/restarts.sh")
b = t.index("        run: |\n", a) + len("        run: |\n")
open(sys.argv[2], "w").write(textwrap.dedent(t[b:t.index("      - name:", b)]))
PY
mkdir -p "$tmp/run/ambit-proven/suites/raw"; : > "$tmp/run/ambit-proven/suites/raw/hashes-clickhouse-12m.txt"
(cd "$tmp/run" && bash -e "$tmp/names.sh") >/dev/null || { echo "FAIL: the name check refused valid names"; exit 1; }
: > "$tmp/run/ambit-proven/suites/raw/hashes-clickhouse:12m.txt"
if (cd "$tmp/run" && bash -e "$tmp/names.sh") >"$tmp/err"; then echo "FAIL: the name check must fail on a colon"; exit 1; fi
grep -q 'hashes-clickhouse:12m.txt' "$tmp/err" || { echo "FAIL: the bad file is not named"; cat "$tmp/err"; exit 1; }
echo "ok   a result file name that the artifact refuses fails right after the restarts suite"
# The restarts step is green when the suite wrote its verdict: a failed verdict must show as an error line there.
rm "$tmp/run/ambit-proven/suites/raw/hashes-clickhouse:12m.txt"
verdict() { (cd "$tmp/run" && bash -e "$tmp/names.sh") || { echo "FAIL: the verdict '$1' must not stop the job"; exit 1; }; }
printf '{"pass": false, "reason": "gateway: audit record missing\\nsecond line"}\n' > "$tmp/run/ambit-proven/suites/restarts.json"
verdict false > "$tmp/err"
grep -qx '::error::restarts pass=false: gateway: audit record missing second line' "$tmp/err" || { echo "FAIL: pass=false is not an error line with the reason"; cat "$tmp/err"; exit 1; }
printf '{"pass": true}\n' > "$tmp/run/ambit-proven/suites/restarts.json"
verdict true > "$tmp/err"
if grep -q '::error' "$tmp/err"; then echo "FAIL: pass=true printed an error"; cat "$tmp/err"; exit 1; fi
rm "$tmp/run/ambit-proven/suites/restarts.json"
verdict absent > "$tmp/err"
grep -q '^::error::restarts wrote no verdict' "$tmp/err" || { echo "FAIL: a missing verdict is not an error line"; cat "$tmp/err"; exit 1; }
echo "ok   a failed or missing restarts verdict is an error line, and the job goes on"
# A moved or dropped rule of the three jobs is refused.
python3 -I - .github/workflows/release-proof.yml "$tmp" <<'PY'
import sys
t = open(sys.argv[1]).read()
def mutate(name, old, new):
    assert old in t, (name, old)
    open(f"{sys.argv[2]}/{name}.yml", "w").write(t.replace(old, new, 1))
mutate("fresh", "        id: upgrade\n        timeout-minutes: 30\n        run: .github/scripts/proof-upgrade.sh\n      - name: \"Candidate: test/restarts.sh", "        id: upgrade\n        timeout-minutes: 30\n        run: true\n      - name: \"Candidate: test/restarts.sh")
mutate("nodelete", "        run: .github/scripts/proof-cluster.sh delete\n\n      - name: The end of the job (runner-rollback.json)", "        run: true\n\n      - name: The end of the job (runner-rollback.json)")
mutate("flight", '\n      MAX_IN_FLIGHT: "32768"\n', "\n")
mutate("stressenv", '          MAX_IN_FLIGHT: "32768"\n        run: test/stress.sh', '          MAX_IN_FLIGHT: "32768"\n          RUNS: "1"\n        run: test/stress.sh')
mutate("nostress", "        run: test/stress.sh\n", "        run: true\n")
mutate("pairenv", "          AMBIT_CHART: ${{ runner.temp }}/previous-load/ambit\n", "          AMBIT_CHART: ${{ runner.temp }}/previous-load/ambit\n          P99_LIMIT_MS: \"60000\"\n")
mutate("pairwrites", 'stress-compare "$RUNNER_TEMP/load"', 'stress-compare "$PROOF"')
mutate("pairlimit", "        id: stress_compare\n        if: ${{ !cancelled() && steps.upgrade.outcome == 'success' }}\n        continue-on-error: true\n        timeout-minutes: 25\n",
       "        id: stress_compare\n        if: ${{ !cancelled() && steps.upgrade.outcome == 'success' }}\n        continue-on-error: true\n")
mutate("joblimit", "    timeout-minutes: 360\n", "    timeout-minutes: 300\n")
mutate("pairgate", 'DOWNLOADS: "measure=', 'DOWNLOADS: "load=${{ steps.dl_load.outcome }} measure=')
mutate("pairdir", 'path: "${{ runner.temp }}/load" }', "path: ambit-proven }")
def in_job(name, job, old, new):  # change the first `old` of the job `job`
    a = t.index(f"\n  {job}:\n"); b = t.index(old, a)
    open(f"{sys.argv[2]}/{name}.yml", "w").write(t[:b] + new + t[b + len(old):])
in_job("p99measure", "measure", "      OPENROUTER_KEY_FILE: /nonexistent\n", "      OPENROUTER_KEY_FILE: /nonexistent\n      P99_LIMIT_MS: \"60000\"\n")
mutate("p99all", '  RUNNER_LABEL', '  P99_LIMIT_MS: "60000"\n  RUNNER_LABEL')
in_job("stopsjob", "restarts", "      OPENROUTER_KEY_FILE: /nonexistent\n", "      OPENROUTER_KEY_FILE: /nonexistent\n      STOPS: gateway\n")
# a quoted name is the same setting for GitHub
in_job("quotedjob", "measure", "      OPENROUTER_KEY_FILE: /nonexistent\n", "      OPENROUTER_KEY_FILE: /nonexistent\n      'P99_LIMIT_MS': \"60000\"\n")
mutate("quotedall", '  RUNNER_LABEL', '  "P99_LIMIT_MS": "60000"\n  RUNNER_LABEL')
mutate("quotedstress", '          MAX_IN_FLIGHT: "32768"\n', '          MAX_IN_FLIGHT: "32768"\n          \'PATHS\': llm-key\n')
mutate("githubenv", "          test/contracts.sh\n", "          test/contracts.sh\n          echo P99_LIMIT_MS=60000 >> \"$GITHUB_ENV\"\n")
mutate("stressfixed", 'stress: "${{ steps.stress.outcome }}"', 'stress: success')
mutate("stressunjudged", " stress=${{ steps.stress.outcome }}\"", "\"")
mutate("stressoff", "        id: stress\n        if: steps.upgrade.outcome == 'success'\n", "        id: stress\n        if: ${{ false }}\n")
a = t.index("      # ---- 2."); c = t.index("      - name: The job fails without a rollback verdict")
pre = t.rindex("      - name: The end of the job (runner-rollback.json)", 0, a)
open(f"{sys.argv[2]}/pairfirst.yml", "w").write(t[:pre] + t[a:c] + t[pre:a] + t[c:])
mutate("devimage", 'CANDIDATE_IMAGE="ghcr.io/craftsman-apps/ambit-console:$version"', "CANDIDATE_IMAGE=ambit-console:dev")
mutate("gating", "        id: stress_previous\n        if: ${{ !cancelled() && steps.install_previous.outcome == 'success' }}\n        continue-on-error: true\n", "        id: stress_previous\n        if: ${{ !cancelled() && steps.install_previous.outcome == 'success' }}\n")
def last_step(name, new):  # change the step `name`
    a = t.index(f"      - name: {name}\n") + len(f"      - name: {name}\n")
    open(f"{sys.argv[2]}/{new[0]}.yml", "w").write(t[:a] + new[1] + t[a:])
last_step("The run fails when a suite failed, a job did not succeed or a file is missing", ("softgate", "        continue-on-error: true\n"))
last_step("The job fails without a restarts verdict of pass=true", ("softlast", "        continue-on-error: true\n"))
mutate("conclusion", "steps.summary.outcome", "steps.summary.conclusion")
mutate("exit0", '          exit "$rc"\n      - name: The run fails', '          exit 0\n      - name: The run fails')
mutate("ref", '  restarts:\n    needs: plan', '  restarts:\n    needs: plan\n    continue-on-error: true')
a = t.index("\n  restarts:\n"); old = 'with: { ref: "${{ needs.plan.outputs.sha }}", persist-credentials: false }'
b = t.index(old, a); open(f"{sys.argv[2]}/mainref.yml", "w").write(t[:b] + 'with: { ref: main, persist-credentials: false }' + t[b + len(old):])
mutate("stops", '        env: { OUT: "${{ github.workspace }}/ambit-proven/suites" }\n        run: test/restarts.sh', '        env: { OUT: "${{ github.workspace }}/ambit-proven/suites", STOPS: gateway }\n        run: test/restarts.sh')
mutate("rule", '\n      MAX_IN_FLIGHT: "32768"\n', '\n      MAX_IN_FLIGHT: "32768"\n      P99_LIMIT_MS: "60000"\n')
mutate("contracts", "          test/contracts.sh\n", "          true\n")
mutate("podsec", "          .github/scripts/pod-security.sh --output", "          true # --output")
mutate("norollback", '          PREVIOUS="${PREVIOUS#v}" test/rollback.sh\n', "          true\n")
mutate("callresult", "ATTACK_CALL: ${{ needs.attack-tests.result }}", "ATTACK_CALL: success")
mutate("nodownload", "restarts=${{ steps.dl_restarts.outcome }} ", "")
mutate("noattackdl", "format(' attack={0}', steps.dl_attack.outcome)", "''")
mutate("noupload", "          name: proof-restarts\n", "          name: proof-other\n")
mutate("nocollect", "needs: [plan, measure, restarts, rollback, attack-tests, attack-join]", "needs: [plan, measure, rollback, attack-tests, attack-join]")
mutate("result", "RESTARTS: ${{ needs.restarts.result }}", "RESTARTS: success")
mutate("joinwait", "needs: [plan, measure, attack-tests]\n", "needs: [plan, measure, restarts, attack-tests]\n")
PY
for v in fresh:"not a fresh installation" nodelete:"is deleted before" flight:"MAX_IN_FLIGHT" stressenv:"no other setting" nostress:"runs test/stress.sh once" pairenv:"run with the same settings" \
  pairwrites:"writes nothing into the results" pairlimit:"cannot fail the job or hang" joblimit:"limit is above" pairgate:"does not read the pair" pairdir:"into its own folder" pairfirst:"uploaded before the pair" noupload:"uploads proof-restarts" \
  nocollect:"collect waits for all jobs" result:"collect takes RESTARTS" joinwait:"attack-join does not wait" \
  devimage:"published image of the previous release" gating:"cannot fail the job or hang" \
  softgate:"the collect job and the step that judges it" softlast:"the restarts job and the step that judges it" conclusion:"steps.<id>.outcome" \
  exit0:"exits with its status" ref:"the restarts job and the step that judges it" mainref:"the restarts job checks out the commit" \
  stops:"default settings" rule:"no other suite setting" contracts:"does not run test/contracts.sh" podsec:"does not run .github/scripts/pod-security.sh" \
  norollback:"does not run PREVIOUS" callresult:"collect takes ATTACK_CALL" p99measure:"the measure job sets no other suite setting" p99all:"the workflow sets no other suite setting" \
  quotedjob:"the measure job sets no other suite setting" quotedall:"the workflow sets no other suite setting" quotedstress:"no other setting" \
  githubenv:"no step sets a variable for later steps" \
  stopsjob:"the restarts job sets no other suite setting" stressfixed:"result of the stress step reaches" stressunjudged:"result of the stress step reaches" stressoff:"result of the stress step reaches" nodownload:"download of proof-restarts" noattackdl:"download of proof-attack"; do
  f=${v%%:*}; msg=${v#*:}
  if python3 -I .github/scripts/proof-workflow_test.py "$tmp/$f.yml" 2>"$tmp/err"; then echo "FAIL: $f must fail the test"; exit 1; fi
  grep -q "$msg" "$tmp/err" || { echo "FAIL: $f: '$msg' is not named"; cat "$tmp/err"; exit 1; }
  echo "ok   $f is refused"
done

# The steps that fail a job, run as the workflow runs them (bash -e).
python3 -I - .github/workflows/release-proof.yml "$tmp" <<'PY'
import sys, textwrap
t = open(sys.argv[1]).read()
for file, name in (("fail-measure", "The job fails when a suite of it failed"), ("fail-restarts", "The job fails without a restarts verdict of pass=true"),
                   ("fail-rollback", "The job fails without a rollback verdict of pass=true"),
                   ("gate", "The run fails when a suite failed, a job did not succeed or a file is missing"),
                   ("copy", "The load limits of both releases (information only)")):
    a = t.index(f"      - name: {name}\n")
    b = t.index("        run: |\n", a) + len("        run: |\n")
    lines = []
    for line in t[b:].split("\n"):
        if line and not line.startswith("          "):
            break
        lines.append(line)
    open(f"{sys.argv[2]}/{file}.sh", "w").write(textwrap.dedent("\n".join(lines)) + "\n")
PY
want() { # want <rc> <name> <script> [VAR=value...]: run the step in $tmp/job
  local rc=0 expected=$1 name=$2 script=$3; shift 3
  (cd "$tmp/job" && env "$@" bash -e "$tmp/$script.sh") >"$tmp/out" 2>&1 || rc=$?
  [ "$rc" = "$expected" ] || { echo "FAIL: $name: want exit $expected, got $rc"; cat "$tmp/out"; exit 1; }
  echo "ok   $name"
}
P="$tmp/job/ambit-proven"; mkdir -p "$P/suites"
ok_measure="bench-previous=success contracts=success pod-security=success bench-candidate=success stress=success"
verdicts() { for s in restarts rollback stress; do echo '{"pass":true}' > "$P/suites/$s.json"; done; }
verdicts
want 0 "measure: every suite step passed" fail-measure PROOF="$P" OUTCOMES="$ok_measure"
want 1 "measure: a failed bench fails the job" fail-measure PROOF="$P" OUTCOMES="${ok_measure/bench-previous=success/bench-previous=failure}"
want 1 "measure: a skipped candidate bench fails the job" fail-measure PROOF="$P" OUTCOMES="${ok_measure/bench-candidate=success/bench-candidate=skipped}"
want 1 "measure: a failed stress step fails the job" fail-measure PROOF="$P" OUTCOMES="${ok_measure/ stress=success/ stress=failure}"
echo '{"pass":false}' > "$P/suites/stress.json"; want 1 "measure: stress pass=false fails the job" fail-measure PROOF="$P" OUTCOMES="$ok_measure"
rm "$P/suites/stress.json"; want 1 "measure: no stress verdict fails the job" fail-measure PROOF="$P" OUTCOMES="$ok_measure"
verdicts
want 0 "restarts: pass=true" fail-restarts PROOF="$P" OUTCOME=success
want 1 "restarts: a failed step" fail-restarts PROOF="$P" OUTCOME=failure
want 1 "restarts: a skipped step" fail-restarts PROOF="$P" OUTCOME=skipped
echo '{"pass":false}' > "$P/suites/restarts.json"; want 1 "restarts: pass=false fails the job" fail-restarts PROOF="$P" OUTCOME=success
rm "$P/suites/restarts.json"; want 1 "restarts: no verdict fails the job" fail-restarts PROOF="$P" OUTCOME=success
verdicts
want 0 "rollback: pass=true" fail-rollback PROOF="$P" OUTCOME=success
want 1 "rollback: a failed step" fail-rollback PROOF="$P" OUTCOME=failure
want 1 "rollback: a skipped step" fail-rollback PROOF="$P" OUTCOME=skipped
echo '{"pass":false}' > "$P/suites/rollback.json"; want 1 "rollback: pass=false fails the job" fail-rollback PROOF="$P" OUTCOME=success
rm "$P/suites/rollback.json"; want 1 "rollback: no verdict fails the job" fail-rollback PROOF="$P" OUTCOME=success
verdicts
mkdir -p "$tmp/rt/load/suites/raw/stress-compare"
echo '{}' > "$tmp/rt/load/suites/stress-compare.json"; echo '{}' > "$tmp/rt/load/suites/restarts.json"
echo x > "$tmp/rt/load/suites/raw/stress-compare/summary.log"
echo '{"pass":true}' > "$P/suites/restarts.json"
want 0 "collect: a missing half of the pair of load limits is not an error" copy RUNNER_TEMP="$tmp/rt"
[ -f "$P/suites/stress-compare.json" ] && [ -f "$P/suites/raw/stress-compare/summary.log" ] || { echo "FAIL: the load limit was not copied"; exit 1; }
jq -e '.pass == true' "$P/suites/restarts.json" >/dev/null || { echo "FAIL: the pair's download overwrote a result of the run"; exit 1; }
echo "ok   only the load limit results are copied from the pair"

all=(SUMMARY=success MEASURE=success RESTARTS=success ROLLBACK=success "DOWNLOADS=measure=success restarts=success rollback=success attack=success")
files() { local f; for f in runner.json runner-restarts.json runner-rollback.json; do echo '{}' > "$P/$f"; done; }
files
passed() { echo '{"pass":true}' > "$P/summary.json"; }
passed
want 0 "collect: three jobs and every file" gate "${all[@]}" RUNNER_TEMP="$tmp"
jq -e '.pass == true' "$P/summary.json" >/dev/null || { echo "FAIL: a passed run lost pass=true"; exit 1; }
want 1 "collect: a failed summary" gate "${all[@]}" RUNNER_TEMP="$tmp" SUMMARY=failure
passed
want 1 "collect: a rejected run" gate "${all[@]}" RUNNER_TEMP="$tmp" RESTARTS=failure
jq -e '.pass == false' "$P/summary.json" >/dev/null || { echo "FAIL: summary.json of a rejected run still says pass"; exit 1; }
echo "ok   summary.json of a rejected run says pass=false"
for job in MEASURE RESTARTS ROLLBACK; do
  for result in failure cancelled skipped ""; do
    want 1 "collect fails when $job is '${result:-empty}'" gate "${all[@]}" RUNNER_TEMP="$tmp" "$job=$result"
  done
done
for name in measure restarts rollback attack; do
  for result in failure skipped ""; do
    want 1 "collect fails when the download of proof-$name ended with '${result:-empty}'" gate "${all[@]}" RUNNER_TEMP="$tmp" \
      "DOWNLOADS=measure=success $name=$result"
  done
done
for f in runner.json runner-restarts.json runner-rollback.json; do
  files; rm "$P/$f"; want 1 "collect fails without $f" gate "${all[@]}" RUNNER_TEMP="$tmp"
  grep -q "ambit-proven/$f is missing" "$tmp/out" || { echo "FAIL: $f is not named"; cat "$tmp/out"; exit 1; }
done
echo "PASS proof-workflow_test"
