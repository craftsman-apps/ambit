#!/usr/bin/env python3
"""The attack gate of the release tag job (release.yml, job proof).

Reads the release-proof artifact (release-proof/summary.json and release-proof/attack-results.json) and:
  - prints the attack suite status and reason and the owner-approved not_run case and item IDs, for $GITHUB_STEP_SUMMARY;
  - when the tagged commit has test/attack/cases.json (--attack-cases-present), fails unless the attack suite is pass
    and attack-results.json is in the artifact;
  - fails when attack-results.json has failed checks, or not_run checks without an ownerApprovedNotRun reason, or
    not_run checks unless the same reason is given again as --approved (the attack_not_run_approved input of release.yml).
Only the standard library.
"""

from __future__ import annotations

import argparse
import json
import os
import sys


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
    parser.add_argument("--approved", default="", help="the owner's reason given again as the release.yml input")
    parser.add_argument("--attack-cases-present", action="store_true", help="the tagged commit has test/attack/cases.json")
    args = parser.parse_args(argv)

    summary, problem = load_json(os.path.join(args.dir, "summary.json"))
    if summary is None:
        return fail(f"release-proof summary: {problem}")
    attack = (summary.get("suites") or {}).get("attack") if isinstance(summary, dict) else None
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
    cases = report.get("cases")
    items = report.get("items")
    if not isinstance(cases, list) or not isinstance(items, list):
        return fail("attack-results.json has no cases or items lists")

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
    for item in items:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str) or not item["id"] or not isinstance(item.get("list"), str) or not item["list"] \
                or item.get("status") not in ("tested", "out_of_scope", "failed", "not_run"):
            return fail("attack-results.json has a malformed item")
        label = f"{item['list']}/{item['id']}"
        if item["status"] == "failed":
            failed.append(label)
        elif item["status"] == "not_run":
            approval = item.get("ownerApprovedNotRun")
            not_run.append((label, approval if isinstance(approval, str) else ""))
            if isinstance(approval, str) and approval.strip():
                approved_items.append(label)

    print("- **Owner-approved not_run cases:** " + (", ".join(approved_cases) if approved_cases else "none"))
    print("- **Owner-approved not_run items:** " + (", ".join(approved_items) if approved_items else "none"))
    if failed:
        return fail("attack-results.json has failed checks: " + ", ".join(failed))
    missing = [name for name, approval in not_run if not approval.strip()]
    if missing:
        return fail("attack-results.json has not_run checks without ownerApprovedNotRun: " + ", ".join(missing))
    if not_run:
        print("- **not_run checks:** " + ", ".join(name for name, _ in not_run))
        reasons = sorted({approval for _, approval in not_run})
        if not args.approved:
            return fail("the attack results have not_run checks (" + ", ".join(name for name, _ in not_run) +
                        "); the owner's reason must be given again as the attack_not_run_approved input of release.yml")
        if reasons != [args.approved]:
            return fail("the attack_not_run_approved input of release.yml does not match the owner's reason in attack-results.json")
    return 0


if __name__ == "__main__":
    sys.exit(main())
