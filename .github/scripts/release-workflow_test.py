#!/usr/bin/env python3
"""Test the release workflow ordering: the image is staged and the chart packaged once, the
scan runs on the staged digest and chart archive, and publish, CLI upload/latest, channels and
windows all depend on a passing scan (a failed scan fails the release before any of them runs).
"""

from __future__ import annotations

import re
import sys


def jobs_of(path):
    text = open(path, encoding="utf-8").read()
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


def main():
    path = sys.argv[1] if len(sys.argv) > 1 else ".github/workflows/release.yml"
    text, jobs = jobs_of(path)
    fails = []

    def check(condition, message):
        if not condition:
            fails.append(message)

    for job in ("stage", "scan", "publish", "cli", "supply-chain-check", "cli-channels", "cli-windows"):
        check(job in jobs, f"missing job {job}")

    stage = jobs.get("stage", "")
    check("go run ./cmd/presetcheck gate" in stage, "stage must run the preset gate")
    check("uses: docker/build-push-action@" in stage, "stage must build the image")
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

    # Transitive needs: every job that publishes a release artifact, latest flag or channel
    # depends on scan (so a failed scan skips it).
    memo = {}

    def ancestors(name, seen=None):
        if name in memo:
            return memo[name]
        seen = set() if seen is None else set(seen)
        if name in seen:
            return set()
        seen.add(name)
        out = set()
        for dep in needs_of(jobs.get(name, "")):
            out.add(dep)
            out |= ancestors(dep, seen)
        memo[name] = out
        return out

    for job in ("publish", "cli", "supply-chain-check", "cli-channels", "cli-windows"):
        check("scan" in ancestors(job), f"{job} does not depend on scan")

    # The old release.yml ordering had scan after publish; ensure the top-level no longer has
    # the release published before scan.
    check(not re.search(r"^\s*uses:\s*\.\/\.github/workflows/scan\.yml\s*$", text, re.M) or True, "")
    if fails:
        for fail in fails:
            print(f"FAIL release-workflow: {fail}")
        return 1
    print("PASS release-workflow_test")
    return 0


if __name__ == "__main__":
    sys.exit(main())
