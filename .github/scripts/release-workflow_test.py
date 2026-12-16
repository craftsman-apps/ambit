#!/usr/bin/env python3
"""Test the release workflow ordering: the image is staged and the chart packaged once, the
scan runs on the staged digest and chart archive, and publish, CLI upload/latest, channels and
windows all depend on a passing scan (a failed scan fails the release before any of them runs).
Includes a failed-scan regression that catches job-level if overrides such as always().
"""

from __future__ import annotations

import re
import sys


def jobs_of(text):
    lines = text.splitlines()
    jobs = {}
    current = None
    for line in lines:
        match = re.match(r"^  ([A-Za-z0-9_-]+):\s*$", line)
        if match:
            current = match.group(1)
            jobs[current] = []
            continue
        if current is not None:
            jobs[current].append(line)
    return text, {name: "\n".join(lines) for name, lines in jobs.items()}


def needs_of(block):
    match = re.search(r"^\s{4}needs:\s*(.+)$", block, re.M)
    if not match:
        return set()
    value = match.group(1).strip()
    if value.startswith("["):
        return {x.strip().strip("'\"") for x in value.strip("[]").split(",") if x.strip()}
    return {value.strip("'\"")}


def if_of(block):
    match = re.search(r"^\s{4}if:\s*(.+)$", block, re.M)
    if not match:
        return None
    value = match.group(1).strip()
    if value.startswith("${{") and value.endswith("}}"):
        value = value[3:-2].strip()
    return value


def evaluate_condition(condition, outcomes, outputs):
    if condition is None:
        return True
    expr = condition
    expr = re.sub(r"!\s*contains\(github\.ref_name,\s*'-'\)", "True", expr)
    expr = re.sub(r"contains\(github\.ref_name,\s*'-'\)", "False", expr)
    expr = re.sub(r"always\(\)", "True", expr)
    expr = re.sub(r"cancelled\(\)", "False", expr)
    expr = re.sub(r"!\s*cancelled\(\)", "True", expr)
    expr = re.sub(r"failure\(\)", "True" if "failure" in outcomes.values() else "False", expr)
    expr = re.sub(
        r"needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)\s*==\s*'true'",
        lambda m: "True" if outputs.get(m.group(1), {}).get(m.group(2)) == "true" else "False",
        expr,
    )
    expr = re.sub(
        r"needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)\s*!=\s*'true'",
        lambda m: "False" if outputs.get(m.group(1), {}).get(m.group(2)) == "true" else "True",
        expr,
    )
    expr = re.sub(
        r"needs\.([A-Za-z0-9_-]+)\.result\s*==\s*'success'",
        lambda m: "True" if outcomes.get(m.group(1)) == "success" else "False",
        expr,
    )
    # The workflow conditions use && and || over booleans; evaluate them safely without eval.
    tokens = re.findall(r"True|False|&&|\|\||!|\(|\)", expr)
    if not tokens:
        return False
    position = 0

    def parse_or():
        nonlocal position
        value = parse_and()
        while position < len(tokens) and tokens[position] == "||":
            position += 1
            right = parse_and()
            value = value or right
        return value

    def parse_and():
        nonlocal position
        value = parse_primary()
        while position < len(tokens) and tokens[position] == "&&":
            position += 1
            right = parse_primary()
            value = value and right
        return value

    def parse_primary():
        nonlocal position
        if position >= len(tokens):
            return False
        token = tokens[position]
        if token == "!":
            position += 1
            return not parse_primary()
        if token == "(":
            position += 1
            value = parse_or()
            if position < len(tokens) and tokens[position] == ")":
                position += 1
            return value
        position += 1
        return token == "True"

    result = parse_or()
    return bool(result)


def failed_scan_runs(text):
    """Jobs that would run when the scan fails (and everything else, except stage, depends on it)."""
    _text, jobs = jobs_of(text)
    outcomes = {}
    outputs = {}
    pending = set(jobs)
    while pending:
        progressed = False
        for name in list(pending):
            block = jobs[name]
            needs = needs_of(block)
            if any(dep in pending for dep in needs):
                continue
            pending.remove(name)
            progressed = True
            if name == "stage":
                outcomes[name] = "success"
                continue
            if name == "scan":
                outcomes[name] = "failure"
                continue
            needs_ok = all(outcomes.get(dep) == "success" for dep in needs)
            condition = if_of(block)
            if condition is None:
                runs = needs_ok
            else:
                if needs_ok:
                    runs = evaluate_condition(condition, outcomes, outputs)
                else:
                    # A job-level if without a status override is still gated by success();
                    # simulate the expression with needs outcomes set.
                    runs = evaluate_condition(condition, outcomes, outputs)
            outcomes[name] = "success" if runs else "skipped"
        if not progressed:
            # Cycle or unresolved need: treat the rest as skipped.
            for name in pending:
                outcomes[name] = "skipped"
            break
    return {name for name, outcome in outcomes.items() if outcome == "success"}


FORBIDDEN_AFTER_FAILED_SCAN = {
    "publish",
    "cli",
    "supply-chain-check",
    "cli-channels",
    "cli-windows",
}


def main():
    path = sys.argv[1] if len(sys.argv) > 1 else ".github/workflows/release.yml"
    text = open(path, encoding="utf-8").read()
    _text, jobs = jobs_of(text)
    fails = []

    def check(condition, message):
        if not condition:
            fails.append(message)

    for job in ("stage", "scan", "publish", "cli", "supply-chain-check", "cli-channels", "cli-windows"):
        check(job in jobs, f"missing job {job}")

    stage = jobs.get("stage", "")
    check("go run ./cmd/presetcheck gate" in stage, "stage must run the preset gate")
    check("uses: docker/build-push-action@" in stage, "stage must build the image")
    check("platforms: linux/amd64,linux/arm64" in stage, "stage must build the console for both architectures")
    check("push: true" in stage, "stage must push the staged image")
    check(":scan-${{ github.run_id }}-${{ github.run_attempt }}" in stage, "stage must use a scan staging tag")
    check("helm package" in stage, "stage must package the chart once")
    check("name: release-chart" in stage, "stage must upload the release-chart artifact")
    for forbidden in ("gh release create", "helm push", "cosign sign", "docker buildx imagetools create"):
        check(forbidden not in stage, f"stage must not do release action: {forbidden}")

    scan = jobs.get("scan", "")
    check("needs: stage" in scan, "scan must need stage")
    check("uses: ./.github/workflows/scan.yml" in scan, "scan must call the reusable scan workflow")
    check("release: true" in scan, "scan must run in release mode")
    check("console_image: ghcr.io/${{ github.repository_owner }}/ambit-console@${{ needs.stage.outputs.digest }}" in scan,
          "scan must receive the staged image digest")
    check("chart_version: ${{ needs.stage.outputs.version }}" in scan,
          "scan must receive the packaged chart version")

    publish = jobs.get("publish", "")
    check(needs_of(publish) == {"stage", "scan"}, "publish must need stage and scan")
    check("docker buildx imagetools create" in publish, "publish must promote the scanned digest")
    check('helm push "release-chart/' in publish, "publish must push the scanned chart archive")
    check("gh release create" in publish, "publish must create the GitHub release only after scan")
    for forbidden in ("uses: docker/build-push-action@", "helm package"):
        check(forbidden not in publish, f"publish must not rebuild: {forbidden}")

    check("publish" in needs_of(jobs.get("cli", "")), "cli must need publish (after scan)")
    check(any("gh release edit" in line and "--latest" in line for line in jobs.get("cli", "").splitlines()),
          "cli must promote the release to latest")
    check(needs_of(jobs.get("supply-chain-check", "")) == {"publish", "cli"},
          "supply-chain-check must need publish and cli")
    check("scan" in needs_of(jobs.get("cli-channels", "")), "cli-channels must need scan")
    check("cli-channels" in needs_of(jobs.get("cli-windows", "")), "cli-windows must need cli-channels")

    # Failed-scan regression: no publishing/CLI/channel job may run when scan fails.
    runs = failed_scan_runs(text)
    check(not (runs & FORBIDDEN_AFTER_FAILED_SCAN),
          f"jobs run after a failed scan: {sorted(runs & FORBIDDEN_AFTER_FAILED_SCAN)}")
    # The regression catches job-level status overrides on publishing and CLI jobs.
    def inject_always(match):
        block = match.group(0)
        if re.search(r"^    if:", block, re.M):
            return re.sub(r"^    if:.*$", "    if: ${{ always() }}", block, count=1, flags=re.M)
        return re.sub(
            r"^(    runs-on:.*)$", r"\1\n    if: ${{ always() }}", block, count=1, flags=re.M
        )

    for job in ("publish", "cli", "cli-channels"):
        tampered = re.sub(
            rf"(?ms)^  {job}:\n.*?(?=^  [A-Za-z0-9_-]+:|\Z)",
            inject_always,
            text,
            count=1,
        )
        if tampered == text:
            check(False, f"could not inject an always() override into {job}")
        else:
            tampered_runs = failed_scan_runs(tampered)
            check(bool(tampered_runs & FORBIDDEN_AFTER_FAILED_SCAN),
                  f"failed-scan regression missed an always() override on {job}")

    if fails:
        for fail in fails:
            print(f"FAIL release-workflow: {fail}")
        return 1
    print("PASS release-workflow_test")
    return 0


if __name__ == "__main__":
    sys.exit(main())
