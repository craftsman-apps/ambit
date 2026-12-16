#!/usr/bin/env python3
"""Gate the Trivy JSON reports against the reviewed OpenVEX file.

Every Critical or High finding in a valid Trivy report (remaining findings and findings Trivy
filtered with --vex --show-suppressed) must have a matching VEX statement:
  - no statement: fail in every run
  - not_affected or fixed: pass; not_affected needs an allowed OpenVEX justification and a
    non-empty impact_statement
  - under_investigation: fail in a release (--release), pass in a pull request with a warning
  - affected: always fails a release unless security/release-exceptions.json carries an exact,
    in-date exception for the vulnerability and product; in a pull request passes with a warning
    only when its action_statement names the tracking issue URL, otherwise fails

Matching uses the statement timestamp (the document timestamp when a statement has none); the
newest matching statement wins, and conflicting statements with the same timestamp fail.
A statement's product must be an OCI PURL with the exact image digest and repository_url
qualifier, and any other qualifier (arch) must match the scanned platform. With --targets-file,
reports scanned by child-manifest digest are bound to the verified parent image and platform.

Usage: vex-gate.py --vex security/ambit.openvex.json [--release] [--release-exceptions FILE]
         [--targets-file scan-results/targets.txt] <trivy.json>...
"""

from __future__ import annotations

import argparse
import datetime
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vex", required=True)
    parser.add_argument("--release", action="store_true", help="a release run: under_investigation and affected fail unless excepted")
    parser.add_argument("--release-exceptions", default="security/release-exceptions.json")
    parser.add_argument("--targets-file")
    parser.add_argument("reports", nargs="+")
    args = parser.parse_args(argv)

    errors = []
    warnings = []
    try:
        vex = scanlib.load_vex(args.vex)
    except Exception as err:  # noqa: BLE001
        print(f"FAIL vex-gate: cannot read {args.vex}: {err}")
        return 1
    statements = vex.get("statements") or []
    if not isinstance(statements, list):
        print(f"FAIL vex-gate: {args.vex}: statements must be a list")
        return 1
    document_timestamp = vex.get("timestamp")

    release_exceptions = []
    try:
        if os.path.exists(args.release_exceptions):
            release_exceptions = scanlib.load_release_exceptions(args.release_exceptions)
        elif args.release:
            raise ValueError(f"{args.release_exceptions}: missing")
        elif args.release_exceptions != "security/release-exceptions.json":
            raise ValueError(f"{args.release_exceptions}: missing")
    except Exception as err:  # noqa: BLE001
        print(f"FAIL vex-gate: {err}")
        return 1

    targets = None
    if args.targets_file:
        try:
            targets = scanlib.load_scan_targets(args.targets_file)
        except Exception as err:  # noqa: BLE001
            print(f"FAIL vex-gate: cannot read targets {args.targets_file}: {err}")
            return 1

    today = datetime.datetime.now(datetime.timezone.utc).date()
    used_exceptions = set()
    checked = 0
    report_count = 0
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
        report_image = doc["Metadata"]["RepoDigests"][0]
        config = doc["Metadata"]["ImageConfig"]
        platform = f"{config.get('os')}/{config.get('architecture')}"
        if targets is not None:
            target = scanlib.target_for_report(targets, report_image, platform)
            if target is None:
                errors.append(f"{path}: report {report_image} ({platform}) is not a verified scan target")
                continue
            image_for_vex = target["image"]
            product = scanlib.release_product_for_target(target)
            image_purl = scanlib.image_purl_from_reference(image_for_vex, target["arch"])
        else:
            image_for_vex = report_image
            parsed = scanlib.parse_image_repo_digest(report_image)
            product = {
                "repository": parsed[0] if parsed else "",
                "digest": parsed[1] if parsed else "",
                "arch": config.get("architecture") or "",
            }
            image_purl = scanlib.image_purl_from_trivy(doc)
        if image_purl is None:
            errors.append(f"{path}: cannot determine the image PURL")
            continue
        report_count += 1
        remaining, explained = scanlib.trivy_report(doc)
        for finding in remaining + explained:
            if finding["severity"] not in ("CRITICAL", "HIGH"):
                continue
            checked += 1
            pkg_purl = scanlib.parse_purl(finding["purl"])
            label = (
                f"{image_for_vex} ({platform}) {finding['vulnerability']} "
                f"({finding['package']} {finding['installed']})"
            )
            try:
                stmt = scanlib.match_vex_statements(
                    statements,
                    finding["vulnerability"],
                    image_purl,
                    pkg_purl,
                    document_timestamp=document_timestamp,
                )
            except ValueError as err:
                errors.append(f"{label}: {err}")
                continue
            if stmt is not None and stmt.get("status") == "affected":
                used = scanlib.release_exception_for_statement(release_exceptions, stmt, product)
                if used is not None:
                    used_exceptions.add(id(used))
            result, message = scanlib.classify_vex_statement(
                stmt,
                args.release,
                release_exceptions=release_exceptions,
                product=product,
                today=today,
            )
            if result == "error":
                errors.append(f"{label}: {message}")
            elif result == "warn":
                warnings.append(f"{label}: {message}")

    for entry in release_exceptions:
        if id(entry) not in used_exceptions:
            product = entry.get("product") or {}
            warnings.append(
                f"stale release exception: {entry.get('vulnerability')} "
                f"{product.get('repository')}@{product.get('digest')} ({product.get('arch')}) matches no affected statement"
            )

    for warning in warnings:
        print(f"WARN vex-gate: {warning}")
    for error in errors:
        print(f"FAIL vex-gate: {error}")
    print(
        f"vex-gate: {checked} Critical/High finding(s) checked in {report_count} report(s), "
        f"{len(errors)} error(s), {len(warnings)} warning(s)"
    )
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
