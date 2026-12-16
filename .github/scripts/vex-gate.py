#!/usr/bin/env python3
"""Gate the Trivy JSON reports against the reviewed OpenVEX file.

Every Critical or High finding in a Trivy report (remaining findings and findings Trivy
filtered with --vex --show-suppressed) must have a matching VEX statement:
  - no statement: fail in every run
  - not_affected or fixed: pass (the finding is explained)
  - under_investigation: fail in a release (--release), pass in a pull request with a warning
  - affected: always fails a release; in a pull request passes with a warning only when its
    action_statement names the tracking issue (an issue URL in craftsman-apps/ambit or #N),
    otherwise fails

Matching follows Trivy/OpenVEX: the statement's product PURL must match the image PURL
(or the vulnerable package PURL), with the statement's qualifiers present in the image PURL.

Usage: trivy-vex-gate.py --vex security/ambit.openvex.json [--release] <trivy.json>...
"""

from __future__ import annotations

import argparse
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402

ISSUE_RE = re.compile(r"github\.com/craftsman-apps/ambit/issues/[0-9]+|(?<![A-Za-z0-9])#[0-9]+")


def names_tracking_issue(stmt):
    action = stmt.get("action_statement")
    return isinstance(action, str) and bool(ISSUE_RE.search(action))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vex", required=True)
    parser.add_argument("--release", action="store_true", help="a release run: under_investigation fails")
    parser.add_argument("reports", nargs="+")
    args = parser.parse_args(argv)

    try:
        vex = scanlib.load_vex(args.vex)
    except Exception as err:  # noqa: BLE001
        print(f"FAIL vex-gate: cannot read {args.vex}: {err}")
        return 1
    statements = vex.get("statements") or []

    errors = []
    warnings = []
    checked = 0
    for path in args.reports:
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        image = ((doc.get("Metadata") or {}).get("RepoDigests") or [doc.get("ArtifactName", path)])[0]
        image_purl = scanlib.image_purl_from_trivy(doc)
        if image_purl is None:
            errors.append(f"{path}: cannot determine the image PURL")
            continue
        remaining, explained = scanlib.trivy_report(doc)
        for finding in remaining + explained:
            if finding["severity"] not in ("CRITICAL", "HIGH"):
                continue
            checked += 1
            pkg_purl = scanlib.parse_purl(finding["purl"])
            stmt = scanlib.match_vex_statements(statements, finding["vulnerability"], image_purl, pkg_purl)
            label = f"{image} {finding['vulnerability']} ({finding['package']} {finding['installed']})"
            if stmt is None:
                errors.append(f"{label}: no statement in {args.vex}")
                continue
            status = stmt.get("status")
            if status in ("not_affected", "fixed"):
                continue
            if status == "under_investigation":
                if args.release:
                    errors.append(f"{label}: statement is under_investigation in a release")
                else:
                    warnings.append(f"{label}: statement is under_investigation (a release fails on this)")
            elif status == "affected":
                if args.release:
                    errors.append(f"{label}: statement is affected in a release")
                elif names_tracking_issue(stmt):
                    warnings.append(
                        f"{label}: statement is affected and tracks an issue (a release fails on this)"
                    )
                else:
                    errors.append(
                        f"{label}: affected statement does not name its tracking issue in action_statement"
                    )
            else:
                errors.append(f"{label}: unknown VEX status {status!r}")

    for warning in warnings:
        print(f"WARN vex-gate: {warning}")
    for error in errors:
        print(f"FAIL vex-gate: {error}")
    print(
        f"vex-gate: {checked} Critical/High finding(s) checked, "
        f"{len(errors)} error(s), {len(warnings)} under investigation"
    )
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
