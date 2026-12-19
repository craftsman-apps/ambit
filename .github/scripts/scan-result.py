#!/usr/bin/env python3
"""Final gate of the scan workflow: fail when any collection or policy step failed or was
skipped, when a required result file is missing, or when scan-summary.json records errors.

Step outcomes come from SCAN_OUTCOME_* environment variables (success/failure/skipped/...).

Usage: scan-result.py --results-dir scan-results [--image-only]

With --image-only (the daily scheduled image scan) only the image collection, Trivy, the
VEX gate and the summary are required; the other scanners and the report check are skipped.
"""

from __future__ import annotations

import argparse
import glob
import json
import os
import sys

REQUIRED_OUTCOMES = (
    "console",
    "chart",
    "govulncheck",
    "images",
    "targets",
    "trivy",
    "grype",
    "kubescape",
    "govulncheck_gate",
    "vex_gate",
    "kubescape_gate",
    "reports",
    "summary",
)
IMAGE_ONLY_OUTCOMES = (
    "chart",
    "console",
    "images",
    "targets",
    "trivy",
    "vex_gate",
    "summary",
)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--results-dir", required=True)
    parser.add_argument("--image-only", action="store_true", help="the daily scheduled image scan")
    args = parser.parse_args(argv)
    results = args.results_dir
    failures = []

    outcomes = IMAGE_ONLY_OUTCOMES if args.image_only else REQUIRED_OUTCOMES
    for name in outcomes:
        key = "SCAN_OUTCOME_" + name.upper()
        outcome = os.environ.get(key, "").strip().lower()
        if outcome != "success":
            failures.append(f"step {name}: outcome '{outcome or 'missing'}'")

    required_files = ["images.txt", "targets.txt", "scan-summary.json"]
    if not args.image_only:
        required_files = [
            "images.txt",
            "targets.txt",
            "govulncheck.json",
            "kubescape-default.json",
            "kubescape-all.json",
            "scan-summary.json",
        ]
    for name in required_files:
        path = os.path.join(results, name)
        if not os.path.isfile(path) or os.path.getsize(path) == 0:
            failures.append(f"missing or empty result file: {name}")
    if not glob.glob(os.path.join(results, "trivy", "*.json")):
        failures.append("no Trivy reports")
    if not args.image_only and not glob.glob(os.path.join(results, "grype", "*.json")):
        failures.append("no Grype reports")

    summary_path = os.path.join(results, "scan-summary.json")
    if os.path.exists(summary_path):
        try:
            summary = json.load(open(summary_path, encoding="utf-8"))
            for error in summary.get("errors") or []:
                failures.append(f"summary error: {error}")
            for failure in summary.get("toolFailures") or []:
                failures.append(f"tool failure: {failure}")
        except Exception as err:  # noqa: BLE001
            failures.append(f"cannot read scan-summary.json: {err}")
    for failure in failures:
        print(f"FAIL scan-result: {failure}")
    print(f"scan-result: {len(failures)} failure(s)")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
