#!/usr/bin/env python3
"""Every tool version that the release workflows pin through a setup action is also resolved by a pull request.

The release workflows (release-build.yml, release.yml) install tools with setup actions that take a version
(azure/setup-helm, anchore/sbom-action/download-syft, goreleaser/goreleaser-action, sigstore/cosign-installer,
oras-project/setup-oras, actions/setup-node). An action knows only some versions (setup-oras v2.0.4 knows ORAS 1.4.0, not 1.5.0),
so a version that the action cannot install fails the release run, long after the pull request that pinned it.

The job changes-test of ci.yml runs the same action at the same commit with the same version, without publishing anything: a version
that the action cannot install fails the pull request. This script keeps the two lists equal, in both directions:
  - every `with:` version input of a step of the release workflows (version, syft-version, node-version, cosign-release, ...) must
    appear in a step of the job changes-test with the same action@commit, the same input and the same value;
  - every step of changes-test that has a version input must be a pin of a release workflow (no step outlives its pin);
  - such a step has no `if:` and no `continue-on-error:`, and neither has the job, so it cannot pass without installing the tool.
    The job may have the one condition SMALL_RUN: the manual run of e2e-parts.yml skips the whole job (that run has no merge gate),
    and no pull request, queue or release run sets e2e_only.
    The one exception is a retry: two steps with the same pin, the first with an `id` and `continue-on-error: true`, the second
    with `if: steps.<id>.outcome == 'failure'`, and otherwise the same step;
  - a pinned value is a literal: an expression (${{ ... }}) could mean one version in ci.yml and another in a release workflow;
  - a release step that uses a tool action without any version input would install the action's default version: it is refused.

  release-tools-check.py CI_YML JOB RELEASE_WORKFLOW...      (needs PyYAML; release-tools-check.sh finds one)

Exit 0 when the lists match; 1 and one line per difference; 2 on a usage error, an unreadable file or no pin at all.
"""

from __future__ import annotations

import re
import sys

import yaml

# a with: input that names a version: version, syft-version, node-version, cosign-release (not go-version-file)
INPUT = re.compile(r"^(?:[a-z]+-)?version$|^cosign-release$")
SMALL_RUN = "${{ !inputs.e2e_only }}"


def load(path: str) -> dict:
    try:
        with open(path) as f:
            doc = yaml.safe_load(f)
    except (OSError, yaml.YAMLError) as e:
        print(f"release-tools-check: {path}: {e}", file=sys.stderr)
        sys.exit(2)
    if not isinstance(doc, dict) or not isinstance(doc.get("jobs"), dict):
        print(f"release-tools-check: {path}: no jobs", file=sys.stderr)
        sys.exit(2)
    return doc


def pins(job: dict) -> dict[tuple[str, str, str], list[dict]]:
    """{(action@commit, input, value): steps} for every step of the job that has a version input."""
    found = {}
    for step in job.get("steps") or []:
        uses, w = step.get("uses"), step.get("with")
        if not isinstance(uses, str) or not isinstance(w, dict):
            continue
        for key, value in w.items():
            if INPUT.match(str(key)):
                found.setdefault((uses, str(key), str(value)), []).append(step)
    return found


def must_install(steps: list[dict]) -> bool:
    """True when the job cannot pass without one of these steps of one pin installing the tool."""
    if all("if" not in s and not s.get("continue-on-error") for s in steps):
        return True
    if len(steps) != 2:
        return False
    first, second = steps
    # apart from these keys the two tries are the same step: another input could make the second one install nothing
    same = [{k: v for k, v in s.items() if k not in ("name", "id", "if", "continue-on-error")} for s in steps]
    return (same[0] == same[1] and "if" not in first and first.get("continue-on-error") is True and bool(first.get("id"))
            and second.get("if") == f"steps.{first.get('id')}.outcome == 'failure'" and not second.get("continue-on-error"))


def unpinned(job: dict, tool_actions: set[str]) -> list[str]:
    """The `uses` of the steps of the job that use a tool action (one that is pinned somewhere) without a version input."""
    found = []
    for step in job.get("steps") or []:
        uses = step.get("uses")
        if isinstance(uses, str) and uses.split("@")[0] in tool_actions:
            w = step.get("with") if isinstance(step.get("with"), dict) else {}
            if not any(INPUT.match(str(k)) for k in w):
                found.append(uses)
    return found


def main(argv: list[str]) -> int:
    if len(argv) < 4:
        print(__doc__, file=sys.stderr)
        return 2
    ci = load(argv[1])
    if argv[2] not in ci["jobs"]:
        print(f"release-tools-check: no job {argv[2]} in {argv[1]}", file=sys.stderr)
        return 2
    job = ci["jobs"][argv[2]]
    have = pins(job)
    wanted: dict[tuple[str, str, str], set[str]] = {}
    release_jobs = []
    for path in argv[3:]:
        for name, release_job in load(path)["jobs"].items():
            release_jobs.append((path, name, release_job))
            for pin in pins(release_job):
                wanted.setdefault(pin, set()).add(f"{path} job {name}")
    if not wanted:
        print("release-tools-check: the release workflows pin no tool version: nothing to check", file=sys.stderr)
        return 2
    problems = []
    if job.get("if", SMALL_RUN) != SMALL_RUN or job.get("continue-on-error"):
        problems.append(f"FAIL job {argv[2]} has an if: or continue-on-error: ; its tool steps could pass without installing anything")
    for (action, key, value), where in sorted(wanted.items()):
        if (action, key, value) not in have:
            problems.append(f"FAIL {'; '.join(sorted(where))} pins {action} {key}: {value}; job {argv[2]} of {argv[1]} does not resolve it")
    tool_actions = {pin[0].split("@")[0] for pin in wanted}
    for path, name, release_job in release_jobs:
        for uses in unpinned(release_job, tool_actions):
            problems.append(f"FAIL {path} job {name}: {uses} has no version input, so it installs the default version of the action (pin one, and add the step to job {argv[2]})")
    for pin in sorted(set(wanted) | set(have)):
        if "${{" in pin[2]:
            problems.append(f"FAIL {pin[0]} {pin[1]}: {pin[2]} is an expression; a pinned tool version must be a literal, so that ci.yml and the release workflow cannot differ")
    for (action, key, value), steps in sorted(have.items()):
        if (action, key, value) not in wanted:
            problems.append(f"FAIL job {argv[2]} resolves {action} {key}: {value}, which no release workflow pins (remove the step or pin it)")
        if not must_install(steps):
            problems.append(f"FAIL job {argv[2]}: the step for {action} {key}: {value} has an if: or continue-on-error:, so it can pass without installing the tool")
    for p in problems:
        print(p)
    if problems:
        return 1
    print(f"ok   {len(wanted)} pinned tool versions of the release workflows are resolved by job {argv[2]}, and nothing else is")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
