#!/usr/bin/env python3
"""Gate the Trivy JSON reports against the reviewed OpenVEX file.

Every Critical or High finding in a valid Trivy report (remaining findings and findings Trivy
filtered with --vex --show-suppressed) must have a matching VEX statement:
  - no statement: fail in every run
  - not_affected or fixed: pass; not_affected needs an allowed OpenVEX justification and a
    non-empty impact_statement
  - under_investigation: fail in a release (--release), pass in a pull request with a warning
  - affected: always fails a release; in a pull request passes with a warning only when its
    action_statement names the tracking issue (an issue URL in craftsman-apps/ambit or #N),
    otherwise fails

A statement's product must be an OCI PURL with the exact image digest and repository_url
qualifier, and any other qualifier (arch) must match the scanned image.

Usage: trivy-vex-gate.py --vex security/ambit.openvex.json [--release] <trivy.json>...
"""

from __future__ import annotations

import argparse
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vex", required=True)
    parser.add_argument("--release", action="store_true", help="a release run: under_investigation and affected fail")
    parser.add_argument("reports", nargs="+")
    args = parser.parse_args(argv)

    try:
        vex = scanlib.load_vex(args.vex)
    except Exception as err:  # noqa: BLE001
        print(f"FAIL vex-gate: cannot read {args.vex}: {err}")
        return 1
    statements = vex.get("statements") or []
    if not isinstance(statements, list):
        print(f"FAIL vex-gate: {args.vex}: statements must be a list")
        return 1

    errors = []
    warnings = []
    checked = 0
    for path in args.reports:
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        problems = scanlib.validate_trivy_report(doc)
        if problems:
            errors.append(f"{path}: invalid Trivy report: {'; '.join(problems)}")
            continue
        image = doc["Metadata"]["RepoDigests"][0]
        config = doc["Metadata"]["ImageConfig"]
        platform = f"{config.get('os')}/{config.get('architecture')}"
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
            label = (
                f"{image} ({platform}) {finding['vulnerability']} "
                f"({finding['package']} {finding['installed']})"
            )
            result, message = scanlib.classify_vex_statement(stmt, args.release)
            if result == "error":
                errors.append(f"{label}: {message}")
            elif result == "warn":
                warnings.append(f"{label}: {message}")

    for warning in warnings:
        print(f"WARN vex-gate: {warning}")
    for error in errors:
        print(f"FAIL vex-gate: {error}")
    print(
        f"vex-gate: {checked} Critical/High finding(s) checked, "
        f"{len(errors)} error(s), {len(warnings)} warning(s)"
    )
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
