#!/usr/bin/env python3
"""The attack gate of the release tag job (release.yml, job proof).

Reads the release-proof artifact (release-proof/summary.json and release-proof/attack-results.json) and:
  - validates summary.json and attack-results.json again at the release boundary (pass, commit, schema, cases, items and
    summary counts);
  - prints the attack suite status and reason and the owner-approved not_run case and item IDs, for $GITHUB_STEP_SUMMARY;
  - when the tagged commit has test/attack/cases.json (--attack-cases-present), fails unless the attack suite is pass
    and attack-results.json is in the artifact;
  - fails when attack-results.json has failed checks, or any not_run case or item without its ownerApprovedNotRun
    reason from the release-proof run (the release.yml tag job has no input of its own; releases stay push-only).
Only the standard library.
"""

from __future__ import annotations

import argparse
import json
import os
import sys

LABEL = "measured on a GitHub-hosted runner"
STATUSES = ("tested", "out_of_scope", "failed", "not_run")


def load_json(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f), None
    except FileNotFoundError:
        return None, f"{path} is missing"
    except (OSError, ValueError) as err:
        return None, f"cannot read {path}: {err}"


def fail(message):
    print(f"::error::{message}", file=sys.stderr)
    return 1


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--dir", required=True, help="the extracted release-proof artifact directory")
    parser.add_argument("--commit", required=True, help="the tagged commit SHA")
    parser.add_argument("--attack-cases-present", action="store_true", help="the tagged commit has test/attack/cases.json")
    args = parser.parse_args(argv)

    summary, problem = load_json(os.path.join(args.dir, "summary.json"))
    if summary is None:
        return fail(f"release-proof summary: {problem}")
    if not isinstance(summary, dict) or summary.get("pass") is not True or summary.get("commit") != args.commit \
            or summary.get("label") != LABEL:
        return fail(f"summary.json of the release-proof artifact is not a pass for {args.commit}")
    attack = (summary.get("suites") or {}).get("attack")
    if not isinstance(attack, dict):
        return fail("summary.json has no suites.attack")
    status = attack.get("status") or "missing"
    reason = attack.get("reason") or ""
    print(f"- **Attack suite:** {status}" + (f" — {reason}" if reason else ""))
    if args.attack_cases_present and status != "pass":
        return fail(f"the tagged commit has test/attack/cases.json, but the attack suite is {status}" + (f": {reason}" if reason else ""))

    report, problem = load_json(os.path.join(args.dir, "attack-results.json"))
    if report is None:
        if args.attack_cases_present:
            return fail(f"attack-results.json is missing from the release-proof artifact: {problem}")
        print("- **Owner-approved not_run cases:** none")
        print("- **Owner-approved not_run items:** none")
        return 0
    if not isinstance(report, dict):
        return fail("attack-results.json is not a JSON object")
    if report.get("schema") != "ambit.attack-results/v1":
        return fail(f"attack-results.json has schema {report.get('schema')!r}, not 'ambit.attack-results/v1'")
    ambit = report.get("ambit")
    report_commit = ambit.get("commit") if isinstance(ambit, dict) else None
    if report_commit != args.commit:
        return fail(f"attack-results.json is for commit {report_commit!r}, not {args.commit!r}")
    cases = report.get("cases")
    items = report.get("items")
    summary_counts = report.get("summary")
    if not isinstance(cases, list) or not cases:
        return fail("attack-results.json has no cases")
    if not isinstance(items, list) or not items:
        return fail("attack-results.json has no items")
    if not isinstance(summary_counts, dict) or not summary_counts:
        return fail("attack-results.json has no summary")

    failed, not_run, approved_cases, approved_items = [], [], [], []
    for case in cases:
        if not isinstance(case, dict) or not isinstance(case.get("id"), str) or not case["id"] or case.get("result") not in ("pass", "fail", "not_run"):
            return fail("attack-results.json has a malformed case")
        if case["result"] == "fail":
            failed.append(case["id"])
        elif case["result"] == "not_run":
            approval = case.get("ownerApprovedNotRun")
            not_run.append((case["id"], approval if isinstance(approval, str) else ""))
            if isinstance(approval, str) and approval.strip():
                approved_cases.append(case["id"])
    by_status = {s: 0 for s in STATUSES}
    for item in items:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str) or not item["id"] or not isinstance(item.get("list"), str) or not item["list"] \
                or item.get("status") not in ("tested", "out_of_scope", "failed", "not_run"):
            return fail("attack-results.json has a malformed item")
        label = f"{item['list']}/{item['id']}"
        by_status[item["status"]] += 1
        if item["status"] == "failed":
            failed.append(label)
        elif item["status"] == "not_run":
            approval = item.get("ownerApprovedNotRun")
            not_run.append((label, approval if isinstance(approval, str) else ""))
            if isinstance(approval, str) and approval.strip():
                approved_items.append(label)
    counted = {s: 0 for s in STATUSES}
    for name, counts in summary_counts.items():
        if not isinstance(counts, dict) or any(not isinstance(counts.get(k), int) or isinstance(counts.get(k), bool)
                                               for k in ("tested", "out_of_scope", "failed", "not_run", "total")):
            return fail("attack-results.json summary lacks tested, out_of_scope, failed, not_run and total")
        if counts["total"] != sum(counts[k] for k in STATUSES):
            return fail(f"attack-results.json summary.{name}: the counts do not add up to total")
        for s in STATUSES:
            counted[s] += counts[s]
    if counted != by_status:
        return fail(f"attack-results.json summary counts {counted} do not match its items {by_status}")

    print("- **Owner-approved not_run cases:** " + (", ".join(approved_cases) if approved_cases else "none"))
    print("- **Owner-approved not_run items:** " + (", ".join(approved_items) if approved_items else "none"))
    if failed:
        return fail("attack-results.json has failed checks: " + ", ".join(failed))
    missing = [name for name, approval in not_run if not approval.strip()]
    if missing:
        return fail("attack-results.json has not_run checks without ownerApprovedNotRun: " + ", ".join(missing))
    if not_run:
        print("- **not_run checks:** " + ", ".join(name for name, _ in not_run))
    return 0


if __name__ == "__main__":
    sys.exit(main())
