#!/usr/bin/env python3
"""Test the shape of release-proof.yml: a fair comparison of two releases (package BF), in three jobs at the same time.

The previous release and the candidate are measured on ONE cluster, one right after the other, with the same bench and the
same settle step (test/bench.sh SETTLE: every pod Ready, then a fixed wait). Before, the previous release ran first on a fresh
cluster and the candidate second, on another cluster, after the upgrade and test/contracts.sh; the candidate looked slower
because of that order (the direct baselines, which do not pass Ambit, were 2.4 to 4 times slower at the 99th percentile too).
This test checks:
  - the job measure: install previous -> bench previous -> ambit upgrade -> bench candidate -> Pod Security, fixtures,
    contracts, test/stress.sh, on one cluster; the previous release is installed once; nothing runs between the two benches
    except `ambit upgrade`; both benches get the same RATES, RUNS, DURATION, WARMUP and SETTLE, from the same env values of
    the workflow, and only the previous one keeps the previous chart (AMBIT_CHART, AMBIT_EXTRA_VALUES); its stress.json is
    the check of the breaking point;
  - the job restarts: its own cluster, the previous release, `ambit upgrade`, then test/restarts.sh;
  - the job rollback: test/rollback.sh on its own cluster, and its verdict is uploaded; after the upload, the pair of load
    limits for information: the candidate (upgraded) and the previous release, each on its own cluster, with the same
    settings; no step of the pair can fail the job, and it writes nothing into the results of the run;
  - each of the three jobs uploads its results before the step that fails it, and collect takes all three;
  - the preset gate (#961) is a step of the plan job, after proof-plan.sh, with no secret, skipped in a measure-only run, and a
    failed gate fails the step; the three jobs and the attack jobs wait for the plan job, so no cluster starts after a failed gate;
  - measure_only is a dispatch input that is off by default, names the run differently, and skips the attack jobs.
"""

from __future__ import annotations

import re
import sys


def block(text, start, end):
    """The text from the line `start` up to the line `end` (both whole lines, exact)."""
    lines = text.splitlines()
    i = lines.index(start)
    j = lines.index(end, i + 1) if end else len(lines)
    return lines[i + 1:j]


def steps_of(lines):
    steps, current = [], None
    for line in lines:
        if line.startswith("      - "):
            current = [line]
            steps.append(current)
        elif current is not None:
            current.append(line)
    return ["\n".join(s) for s in steps]


def step_id(step):
    m = re.search(r"^        id: (\S+)", step, re.M)
    return m.group(1) if m else None


def step_name(step):
    m = re.match(r"      - name: (.+)", step)
    return m.group(1).strip().strip('"') if m else ""


def env_of(step):
    """The env mapping of a step (block style, two more spaces) as {name: value}."""
    m = re.search(r"^        env:[ \t]*(.*)$", step, re.M)
    if not m:
        return {}
    if m.group(1).startswith("{"):
        return {k.strip(): v.strip().strip('"') for k, v in re.findall(r"""([A-Z0-9_]+)["']?:\s*([^,}]+)""", m.group(1))}
    out = {}
    for line in step[m.end():].splitlines()[1:]:
        if line.startswith("          #"):
            continue
        e = re.match(r"""^          ["']?([A-Za-z0-9_]+)["']?: (.*)$""", line)
        if not e:
            break
        out[e.group(1)] = e.group(2).strip().strip('"')
    return out


def main():
    path = sys.argv[1] if len(sys.argv) > 1 else ".github/workflows/release-proof.yml"
    text = open(path, encoding="utf-8").read()
    problems = []

    def check(condition, message):
        if not condition:
            problems.append(message)

    lines = text.splitlines()
    measure = block(text, "  measure:", "  restarts:")
    steps = steps_of(measure[measure.index("    steps:") + 1:])
    names = [step_name(s) for s in steps]
    ids = [step_id(s) for s in steps]
    by_id = {i: s for i, s in zip(ids, steps) if i}
    pos = {i: n for n, i in enumerate(ids) if i}

    order = ["cluster1", "install_previous", "bench_previous", "upgrade", "bench_candidate", "podsec", "fixtures", "contracts", "stress"]
    for i in order:
        check(i in pos, f"the measure job has no step with id {i}")
    if all(i in pos for i in order):
        check([pos[i] for i in order] == sorted(pos[i] for i in order),
              "the steps are not in this order: " + " -> ".join(order))
        # nothing between the two benches but the upgrade: the same cluster, the same state, no other work
        between = [names[n] for n in range(pos["bench_previous"] + 1, pos["bench_candidate"])]
        check(between == [names[pos["upgrade"]]], f"between the two benches only `ambit upgrade` may run, found: {between}")
        check(pos["bench_previous"] == pos["install_previous"] + 1, "the previous release must be measured right after its installation")

    # the preset gate (#961): before any cluster, in a full run only
    plan = steps_of(block(text, "  plan:", "  measure:")[block(text, "  plan:", "  measure:").index("    steps:") + 1:])
    gate = next((s for s in plan if step_id(s) == "preset_gate"), "")
    check(gate != "", "the plan job has no step with id preset_gate (go run ./cmd/presetcheck gate)")
    if gate:
        check([step_id(s) for s in plan].index("preset_gate") > [step_id(s) for s in plan].index("plan"), "the preset gate runs after the plan step")
        check("go run ./cmd/presetcheck gate > " in gate, "the gate step runs go run ./cmd/presetcheck gate")
        check("if: ${{ !inputs.measure_only }}" in gate, "the gate is skipped in a measure-only run")
        check('exit "$status"' in gate and "set +e" in gate and "continue-on-error" not in gate, "a failed gate fails its step (the exit status of the gate is the status of the step)")
        check("GITHUB_STEP_SUMMARY" in gate, "the gate's own message goes to the step summary")
        check("secrets." not in gate and "KEY" not in gate and "TOKEN" not in gate, "the gate step gets no secret")
    plan_text = "\n".join(block(text, "  plan:", "  measure:"))
    check("go-version-file: go.mod" in plan_text and plan_text.count("if: ${{ !inputs.measure_only }}") == 2, "setup-go and the gate are both skipped in a measure-only run")
    check(len(re.findall(r"^    needs: plan$", text, re.M)) == 4 and "    needs: [plan, measure, attack-tests]\n" in text,
          "measure, restarts, rollback and attack-tests wait for the plan job only (a failed gate stops them), and attack-join does not wait for restarts or rollback")
    check("fetch-depth: 0" in plan_text, "the plan job checks out the full history (the gate refuses a shallow clone)")
    check(re.search(r"^\s*status=\$\?$", gate, re.M) is not None, "the gate step keeps the exit status of the gate")
    for job in ("measure", "restarts", "rollback", "attack-tests"):
        jt = "\n".join(block(text, f"  {job}:", None))[:600]
        check(re.search(r"^    if: .*(cancelled|always|failure)", jt.split("    steps:")[0], re.M) is None, f"{job} has no always() or !cancelled() condition: a failed gate stops it")
    check("needs.plan.result == 'success'" in "\n".join(block(text, "  attack-join:", "  collect:")), "attack-join (which runs after failures) still needs a successful plan job")
    check("continue-on-error" not in plan_text, "no step of the plan job may continue on error")

    # clusters and jobs
    def job(name, end):
        lines_ = block(text, f"  {name}:", end)
        steps_ = steps_of(lines_[lines_.index("    steps:") + 1:])
        return steps_, {step_id(s): n for n, s in enumerate(steps_) if step_id(s)}, "\n".join(lines_)

    def in_order(name, position, want):
        missing = [i for i in want if i not in position]
        check(not missing, f"the {name} job has no step with id {', '.join(missing)}")
        if not missing:
            check([position[i] for i in want] == sorted(position[i] for i in want), f"the {name} job: the steps are not in this order: " + " -> ".join(want))

    def count(steps_, pattern):
        return len(re.findall(pattern, "\n".join(steps_)))

    check(count(steps, r"proof-cluster\.sh create") == 1 and count(steps, r"proof-cluster\.sh delete") == 1, "the measure job has one kind cluster")
    check(count(steps, r"proof-previous\.sh install") == 1,
          "the previous release is installed once (proof-previous.sh install): the candidate is reached by `ambit upgrade` on the same cluster")
    check(count(steps, r"run: test/stress\.sh\b") == 1 and count(steps, r"run: test/(restarts|rollback)\.sh") == 0,
          "the measure job runs test/stress.sh once, and no restarts or rollback suite")
    stress = by_id.get("stress", "")
    check("        run: test/stress.sh" in stress and "timeout-minutes: 45" in stress
          and env_of(stress) == {"OUT": "${{ github.workspace }}/ambit-proven/suites", "MAX_IN_FLIGHT": "32768"},
          "the candidate's breaking point (the check of the release) is measured with OUT and MAX_IN_FLIGHT 32768 and no other setting")
    check("run: .github/scripts/proof-upgrade.sh" in by_id.get("upgrade", ""), "the measure job upgrades with proof-upgrade.sh (ambit upgrade)")

    restarts, rpos, _ = job("restarts", "  rollback:")
    in_order("restarts", rpos, ["cluster", "install_previous", "upgrade", "restarts"])
    if "upgrade" in rpos:
        check("run: .github/scripts/proof-upgrade.sh" in restarts[rpos["upgrade"]], "restarts.sh runs on an upgraded candidate (proof-upgrade.sh), not a fresh installation")
    if "restarts" in rpos:
        r = restarts[rpos["restarts"]]
        check("run: test/restarts.sh" in r and "timeout-minutes: 90" in r, "the restarts step runs test/restarts.sh with a 90 minute limit")
    check(count(restarts, r"proof-cluster\.sh create") == 1 and count(restarts, r"proof-previous\.sh install") == 1, "the restarts job has one cluster and one previous release")

    rollback, bpos, bjob = job("rollback", "  # ci.yml on the release candidate through workflow_call (design/ap5.md section 4.4, decided A): every e2e part, workload-accounts and")
    order_b = ["cluster_rollback", "rollback", "cluster_candidate", "upgrade", "stress_compare", "cluster_previous", "install_previous", "stress_previous"]
    in_order("rollback", bpos, order_b)
    check(count(rollback, r"proof-cluster\.sh create") == 3 and count(rollback, r"proof-cluster\.sh delete") == 3, "the rollback job has three clusters, each deleted")

    def uploads(steps_, artifact):
        return next((n for n, s in enumerate(steps_) if f"name: {artifact}\n" in s + "\n" and "upload-artifact" in s), -1)

    verdict_at, pair_at = uploads(rollback, "proof-rollback"), uploads(rollback, "proof-load-limit")
    if all(i in bpos for i in order_b):
        for first, second in (("rollback", "cluster_candidate"), ("stress_compare", "cluster_previous")):
            check(count(rollback[bpos[first]:bpos[second]], r"proof-cluster\.sh delete") == 1, f"the cluster of {first} is deleted before {second}")
        check(bpos["rollback"] < verdict_at < bpos["cluster_candidate"], "the verdict of rollback is uploaded before the pair of load limits starts")
        check(bpos["stress_previous"] < pair_at, "the pair uploads proof-load-limit after both load limits")
        pair = rollback[verdict_at + 1:-1]
        for s in pair:
            what = step_id(s) or step_name(s) or s.splitlines()[0].strip()
            check("        continue-on-error: true\n" in s + "\n" and "        timeout-minutes: " in s and "!cancelled()" in s,
                  f"a step of the pair cannot fail the job or hang (continue-on-error, a time limit, !cancelled()): {what}")
            check("$PROOF" not in s and "ambit-proven" not in s, f"the pair writes nothing into the results of the run: {what}")
        compare, previous = rollback[bpos["stress_compare"]], rollback[bpos["stress_previous"]]
        check(env_of(compare) == {} and set(env_of(previous)) == {"AMBIT_CHART"},
              f"both load limits of the pair run with the same settings (the job's env): candidate {sorted(env_of(compare))}, previous {sorted(env_of(previous))}")
        check('        run: .github/scripts/proof-load.py stress-compare "$RUNNER_TEMP/load"' in compare
              and '.github/scripts/proof-load.py stress-previous "$RUNNER_TEMP/load"' in previous,
              "the pair is measured by proof-load.py: stress-compare.json and stress-previous.json")
        check("proof-upgrade.sh" in rollback[bpos["upgrade"]], "the candidate's load limit of the pair is measured on an upgraded candidate")
        check('CANDIDATE_IMAGE="ghcr.io/craftsman-apps/ambit-console:$version" CANDIDATE_VERSION="$version" COMMIT="$PREVIOUS_TAG"' in previous,
              "the previous load limit runs the published image of the previous release")
    check(re.search(r'^      MAX_IN_FLIGHT: "32768"$', bjob, re.M) is not None, "MAX_IN_FLIGHT is set once, for both load limits of the pair")

    # the limits: a step that hangs ends at its own limit, before the limit of the job
    for name, steps_ in (("measure", steps), ("restarts", restarts), ("rollback", rollback)):
        limit = re.search(r"^    timeout-minutes: (\d+)$", "\n".join(block(text, f"  {name}:", None)).split("    steps:")[0], re.M)
        total = sum(int(m) for s in steps_ for m in re.findall(r"^        timeout-minutes: (\d+)$", s, re.M))
        check(limit is not None and total < int(limit.group(1)) <= 360, f"the {name} job's limit is above the sum of its step limits ({total}) and at most 360")

    # each job: the upload, then the step that fails the job
    for name, steps_, artifact, fails in (("measure", steps, "proof-measure", "The job fails when a suite of it failed"),
                                          ("restarts", restarts, "proof-restarts", "The job fails without a restarts verdict of pass=true"),
                                          ("rollback", rollback, "proof-rollback", "The job fails without a rollback verdict of pass=true")):
        upload = uploads(steps_, artifact)
        # in rollback the pair of load limits stands between the two: none of its steps can fail the job (checked above)
        check(upload != -1 and (upload == len(steps_) - 2 or name == "rollback") and step_name(steps_[-1]) == fails and "if: ${{ !cancelled() }}" in steps_[-1],
              f"the {name} job uploads {artifact} and then has the step `{fails}`")
    collect_job = "\n".join(block(text, "  collect:", None))
    check("needs: [plan, measure, restarts, rollback, attack-tests, attack-join]" in collect_job
          and "if: ${{ !cancelled() && needs.plan.result == 'success' }}\n" in collect_job,
          "collect waits for all jobs and runs also after a failed or skipped one")
    for artifact in ("proof-measure", "proof-restarts", "proof-rollback"):
        check(f"with: {{ name: {artifact}, path: ambit-proven }}" in collect_job, f"collect downloads {artifact} into ambit-proven")
    for key, value in (("M_STRESS", "needs.measure.outputs.stress"), ("M_RESTARTS", "needs.restarts.outputs.restarts"), ("M_ROLLBACK", "needs.rollback.outputs.rollback"),
                       ("MEASURE", "needs.measure.result"), ("RESTARTS", "needs.restarts.result"), ("ROLLBACK", "needs.rollback.result")):
        check(f"{key}: ${{{{ {value} }}}}\n" in collect_job, f"collect takes {key} from {value}")

    # the pair of load limits is information only: its own folder, then only its two results are copied, and no gate reads it
    load = next((s for s in steps_of(collect_job.splitlines()) if "proof-load-limit" in s), "")
    copy = next((s for s in steps_of(collect_job.splitlines()) if step_name(s).startswith("The load limits of both releases")), "")
    check("continue-on-error: true" in load and 'path: "${{ runner.temp }}/load" }' in load, "collect downloads proof-load-limit into its own folder and may miss it")
    check("continue-on-error: true" in copy and "for name in stress-compare stress-previous; do" in copy,
          "collect copies only stress-compare and stress-previous from the pair, and cannot fail on it")
    check("dl_load" not in collect_job.split("      - name: The run fails")[-1], "the gate of collect does not read the pair of load limits")

    # A step or job that judges must not swallow its own failure, and every job tests the planned commit with the suites as they are.
    check("GITHUB_ENV" not in text, "no step sets a variable for later steps: it would change a suite setting")
    check(".conclusion }}" not in text, "a result is read from steps.<id>.outcome: with continue-on-error the conclusion is always success")
    gate_step = next((s for s in steps_of(collect_job.splitlines()) if step_name(s).startswith("The run fails when")), "")
    for name, last in (("measure", steps[-1]), ("restarts", restarts[-1]), ("rollback", rollback[-1]), ("collect", gate_step)):
        header = "\n".join(block(text, f"  {name}:", None)).split("    steps:")[0]
        check("continue-on-error" not in header + last and "        if: ${{ !cancelled() }}\n" in last, f"the {name} job and the step that judges it cannot swallow a failure")
    for name, steps_ in (("measure", steps), ("restarts", restarts), ("rollback", rollback)):
        check('ref: "${{ needs.plan.outputs.sha }}"' in steps_[0], f"the {name} job checks out the commit of the plan job")
    for where, run in ((by_id.get("contracts", ""), "          test/contracts.sh"), (by_id.get("podsec", ""), "          .github/scripts/pod-security.sh --output"),
                       (rollback[bpos["rollback"]], '          PREVIOUS="${PREVIOUS#v}" test/rollback.sh')):
        check(re.search("^" + re.escape(run), where, re.M) is not None, f"a suite step does not run {run.strip()}")
    check(set(env_of(restarts[rpos["restarts"]])) == {"OUT"} and set(env_of(rollback[bpos["rollback"]])) == {"PREVIOUS", "CANDIDATE_IMAGE", "AMBIT_BIN", "OUT"},
          "the restarts and rollback suites run with their default settings")
    for name, more in (("measure", []), ("restarts", []), ("rollback", ["MAX_IN_FLIGHT"])):
        header = "\n".join(block(text, f"  {name}:", None)).split("    steps:")[0]
        env = re.split(r"\n {0,4}\S", header.partition("\n    env:\n")[2])[0]  # every name, also a quoted one
        check(re.findall(r"^      ([^\s#][^:]*):", env, re.M) == ["PROOF", "RUNNER_JSON", "PREVIOUS_TAG", "OPENROUTER_KEY_FILE"] + more, f"the {name} job sets no other suite setting")
    check(re.findall(r"^  ([^\s#][^:]*):", text.split("\nenv:\n")[1].split("\njobs:")[0], re.M)
          == ["BENCH_RATES", "BENCH_RUNS", "BENCH_DURATION", "BENCH_WARMUP", "BENCH_SETTLE", "RUNNER_LABEL"], "the workflow sets no other suite setting")
    check('stress: "${{ steps.stress.outcome }}"' in "\n".join(block(text, "  measure:", None)) and "stress=${{ steps.stress.outcome }}" in steps[-1]
          and "        if: steps.upgrade.outcome == 'success'\n" in stress, "the result of the stress step reaches the job's verdict and collect")
    for key, value in (("M_CONTRACTS", "measure.outputs.contracts"), ("M_PODSEC", "measure.outputs.pod-security"), ("M_BENCH_PREVIOUS", "measure.outputs.bench-previous"),
                       ("M_BENCH_CANDIDATE", "measure.outputs.bench-candidate"), ("ATTACK_CALL", "attack-tests.result")):
        check(f"{key}: ${{{{ needs.{value} }}}}\n" in collect_job, f"collect takes {key} from {value}")
    check('          exit "$rc"\n      - name: The run fails' in collect_job,
          "the summary step uses the result of the attack call and exits with its status")
    for name in ("measure", "restarts", "rollback", "attack"):
        check(f"{name}={{0}}', steps.dl_{name}.outcome" in gate_step or f"{name}=${{{{ steps.dl_{name}.outcome }}}}" in gate_step,
              f"collect fails when the download of proof-{name} failed")

    # the same bench for both releases
    prev, cand = env_of(by_id.get("bench_previous", "")), env_of(by_id.get("bench_candidate", ""))
    for key, want in (("RATES", "${{ env.BENCH_RATES }}"), ("RUNS", "${{ env.BENCH_RUNS }}"), ("DURATION", "${{ env.BENCH_DURATION }}"),
                      ("WARMUP", "${{ env.BENCH_WARMUP }}"), ("SETTLE", "${{ env.BENCH_SETTLE }}")):
        check(prev.get(key) == want and cand.get(key) == want, f"both benches must set {key}: {want} (previous {prev.get(key)!r}, candidate {cand.get(key)!r})")
    check(set(prev) - set(cand) == {"AMBIT_CHART", "AMBIT_EXTRA_VALUES"} and not set(cand) - set(prev) - {"OUT"},
          f"the benches differ only in AMBIT_CHART and AMBIT_EXTRA_VALUES (previous only) and OUT: previous {sorted(prev)}, candidate {sorted(cand)}")
    check(prev.get("OUT", "").endswith("/bench/previous") and cand.get("OUT", "").endswith("/bench/candidate"), "each bench writes its own folder")
    for i in ("bench_previous", "bench_candidate"):
        check("run: test/bench.sh" in by_id.get(i, ""), f"{i} runs test/bench.sh")
        check("timeout-minutes: 90" in by_id.get(i, ""), f"{i} keeps its 90 minute bound")
    check(re.search(r'^  BENCH_SETTLE: "[1-9][0-9]*"$', text, re.M) is not None, "BENCH_SETTLE is a positive number of seconds in the workflow env")

    # measure_only
    inputs = block(text, "  workflow_dispatch:", "  workflow_call:")
    joined = "\n".join(inputs)
    check(re.search(r"      measure_only:\n(?:        .+\n)*?        default: false\n(?:        .+\n)*?        type: boolean", joined + "\n") is not None,
          "workflow_dispatch needs a boolean input measure_only that is off by default")
    check("run-name: release-proof${{ inputs.measure_only && ' measure-only' || '' }} ${{ inputs.ref }}" in text,
          "a measure-only run is named `release-proof measure-only <ref>`, which release.yml (proof-find.sh) does not accept as the release run")
    check('MEASURE_ONLY: "${{ inputs.measure_only }}"' in text, "the plan job passes measure_only to proof-plan.sh, which turns the attack tests off")
    check("if: ${{ needs.plan.outputs.attack == 'true' && !inputs.measure_only }}" in text
          and "if: ${{ !cancelled() && needs.plan.result == 'success' && needs.plan.outputs.attack == 'true' && !inputs.measure_only }}" in text,
          "the attack jobs run only when the plan says so and the run is not measure-only")
    collect = "\n".join(block(text, "  collect:", None))
    check(collect.find('if [ "$ATTACK_PLAN" = true ]') != -1 and collect.find('if [ "$MEASURE_ONLY" = true ]') > collect.find('if [ "$ATTACK_PLAN" = true ]'),
          "in collect, the measure-only skip of the attack suite comes after the plan's attack outcome: a plan script that does not know measure_only cannot override it")
    check("SETTLE=$BENCH_SETTLE" in collect, "summary.json records the SETTLE of the benches")

    for p in problems:
        print(f"FAIL: {p}", file=sys.stderr)
    if problems:
        return 1
    print("ok   release-proof.yml: previous release and candidate on one cluster, back to back, with the same bench and settle step")
    return 0


if __name__ == "__main__":
    sys.exit(main())
