#!/usr/bin/env python3
"""Test the order of the measure job of release-proof.yml (package BF: a fair comparison of two releases).

The previous release and the candidate are measured on ONE cluster, one right after the other, with the same bench and the
same settle step (test/bench.sh SETTLE: every pod Ready, then a fixed wait). Before, the previous release ran first on a fresh
cluster and the candidate second, on another cluster, after the upgrade and test/contracts.sh; the candidate looked slower
because of that order (the direct baselines, which do not pass Ambit, were 2.4 to 4 times slower at the 99th percentile too).
This test checks:
  - the step order: install previous -> bench previous -> ambit upgrade -> bench candidate -> the other candidate suites;
  - one kind cluster for all of it, a second one for the rollback suite only, and the previous release is installed once;
  - nothing runs between the two benches except `ambit upgrade`;
  - both benches get the same RATES, RUNS, DURATION, WARMUP and SETTLE, from the same env values of the workflow, and only the
    previous one keeps the previous chart (AMBIT_CHART, AMBIT_EXTRA_VALUES);
  - the preset gate (#961) is a step of the plan job, after proof-plan.sh, with no secret, skipped in a measure-only run, and a failed
    gate fails the step; the measure job and the attack jobs wait for the plan job, so no cluster starts after a failed gate;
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
        return {k.strip(): v.strip().strip('"') for k, v in re.findall(r"([A-Z_]+):\s*([^,}]+)", m.group(1))}
    out = {}
    for line in step[m.end():].splitlines()[1:]:
        e = re.match(r"^          ([A-Za-z_]+): (.*)$", line)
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
    measure = block(text, "  measure:", "  # ci.yml on the release candidate through workflow_call (design/ap5.md section 4.4, decided A): every e2e part, workload-accounts and")
    steps = steps_of(measure[measure.index("    steps:") + 1:])
    names = [step_name(s) for s in steps]
    ids = [step_id(s) for s in steps]
    by_id = {i: s for i, s in zip(ids, steps) if i}
    pos = {i: n for n, i in enumerate(ids) if i}

    order = ["cluster1", "install_previous", "bench_previous", "upgrade", "bench_candidate", "podsec", "fixtures", "contracts",
             "stress", "restarts", "cluster2", "rollback"]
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
    check(len(re.findall(r"^    needs: plan$", text, re.M)) >= 2 and "    needs: [plan, measure, attack-tests]" in text,
          "measure and the attack jobs wait for the plan job, so a failed gate stops them before any cluster starts")
    check("fetch-depth: 0" in plan_text, "the plan job checks out the full history (the gate refuses a shallow clone)")
    check(re.search(r"^\s*status=\$\?$", gate, re.M) is not None, "the gate step keeps the exit status of the gate")
    for job in ("measure", "attack-tests"):
        jt = "\n".join(block(text, f"  {job}:", None))[:600]
        check(re.search(r"^    if: .*(cancelled|always|failure)", jt.split("    steps:")[0], re.M) is None, f"{job} has no always() or !cancelled() condition: a failed gate stops it")
    check("needs.plan.result == 'success'" in "\n".join(block(text, "  attack-join:", "  collect:")), "attack-join (which runs after failures) still needs a successful plan job")
    check("continue-on-error" not in plan_text, "no step of the plan job may continue on error")

    # clusters
    creates = len(re.findall(r"proof-cluster\.sh create", "\n".join(steps)))
    deletes = len(re.findall(r"proof-cluster\.sh delete", "\n".join(steps)))
    check(creates == 2 and deletes == 2, f"want 2 kind clusters (the benches and the suites; the rollback), found {creates} created and {deletes} deleted")
    check(len(re.findall(r"proof-previous\.sh install", "\n".join(steps))) == 1,
          "the previous release is installed once (proof-previous.sh install): the candidate is reached by `ambit upgrade` on the same cluster")
    check("install_previous2" not in text and "cluster3" not in text, "the second install of the previous release and the third cluster are gone")
    if "cluster2" in pos and "cluster1" in pos:
        for i in ("install_previous", "bench_previous", "upgrade", "bench_candidate", "contracts", "stress", "restarts"):
            check(i in pos and pos[i] < pos["cluster2"], f"{i} runs on the first cluster, before the rollback cluster")
        check(pos["rollback"] > pos["cluster2"], "the rollback suite runs after its own cluster is created")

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
