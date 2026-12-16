#!/usr/bin/env python3
"""Validate that a scan-results directory is complete and every report is usable.

Checks the schema and scan identity of each report, and that there is exactly one Trivy and
one Grype report for every image and platform target (scanned by the verified child manifest
digest), both Kubescape renders cover every expected rendered resource and have NSA and MITRE,
and a valid govulncheck stream is present. Empty or malformed reports fail.

Usage: scan-results-check.py --results-dir scan-results --targets-file scan-results/targets.txt \
         --images-file scan-results/images.txt
"""

from __future__ import annotations

import argparse
import glob
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--results-dir", required=True)
    parser.add_argument("--targets-file", required=True)
    parser.add_argument("--images-file", required=True)
    args = parser.parse_args(argv)
    errors = []

    images = []
    if not os.path.exists(args.images_file):
        errors.append(f"{args.images_file}: missing")
    else:
        for line in open(args.images_file, encoding="utf-8"):
            image = line.strip()
            if not image:
                continue
            if not scanlib.IMAGE_REF_RE.fullmatch(image):
                errors.append(f"{args.images_file}: invalid image reference {image!r}")
            images.append(image)
        if not images:
            errors.append(f"{args.images_file}: no images")

    targets = []
    if not os.path.exists(args.targets_file):
        errors.append(f"{args.targets_file}: missing")
    else:
        try:
            targets = scanlib.load_scan_targets(args.targets_file)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{args.targets_file}: {err}")
        if not targets:
            errors.append(f"{args.targets_file}: no targets")
        for target in targets:
            if images and target["image"] not in images:
                errors.append(f"{args.targets_file}: target image not in images.txt: {target['image']}")
        image_set = set(images)
        for image in image_set:
            if not any(t["image"] == image for t in targets) and os.path.exists(args.targets_file):
                errors.append(f"image has no scan target platform: {image}")
        target_keys = [(t["child_ref"], t["platform"]) for t in targets]
        if len(set(target_keys)) != len(target_keys):
            errors.append(f"{args.targets_file}: duplicate image/platform target")
        # The same parent image/platform may not appear twice with different child digests.
        parent_keys = [(t["image"], t["platform"]) for t in targets]
        if len(set(parent_keys)) != len(parent_keys):
            errors.append(f"{args.targets_file}: duplicate image/platform target")

    target_keys = {(t["child_ref"], t["platform"]) for t in targets}
    dir_path = args.results_dir

    gov = os.path.join(dir_path, "govulncheck.json")
    if not os.path.exists(gov):
        errors.append("govulncheck.json: missing")
    else:
        try:
            scanlib.govulncheck_report(gov)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{gov}: {err}")

    def check_reports(subdir, validator, identity, kind):
        seen = {}
        files = sorted(glob.glob(os.path.join(dir_path, subdir, "*.json")))
        if not files:
            errors.append(f"{subdir}: no {kind} reports")
        for path in files:
            try:
                doc = scanlib.load_json(path)
            except Exception as err:  # noqa: BLE001
                errors.append(f"{path}: cannot read JSON: {err}")
                continue
            problems = validator(doc)
            if problems:
                errors.append(f"{path}: invalid {kind} report: {'; '.join(problems)}")
                continue
            key = identity(doc)
            if not isinstance(key, tuple) or len(key) != 2 or not all(isinstance(x, str) for x in key):
                errors.append(f"{path}: cannot determine image/platform identity")
                continue
            if key in seen:
                errors.append(f"{path}: duplicate {kind} report for {key} (also {seen[key]})")
            seen[key] = path
        if targets:
            missing = sorted(target_keys - set(seen))
            extra = sorted(set(seen) - target_keys)
            if missing:
                errors.append(f"{subdir}: missing {kind} reports for {missing}")
            if extra:
                errors.append(f"{subdir}: {kind} reports for unknown targets {extra}")

    check_reports(
        "trivy",
        scanlib.validate_trivy_report,
        lambda d: (
            d["Metadata"]["RepoDigests"][0],
            f"{d['Metadata']['ImageConfig']['os']}/{d['Metadata']['ImageConfig']['architecture']}",
        ),
        "Trivy",
    )
    check_reports(
        "grype",
        scanlib.validate_grype_report,
        lambda d: (
            d["source"]["target"].get("userInput")
            if scanlib.IMAGE_REF_RE.fullmatch(str(d["source"]["target"].get("userInput") or ""))
            else (d["source"]["target"].get("repoDigests") or [""])[0],
            f"{d['source']['target']['os']}/{d['source']['target']['architecture']}",
        ),
        "Grype",
    )

    for render in ("default", "all"):
        path = os.path.join(dir_path, f"kubescape-{render}.json")
        expected_path = os.path.join(dir_path, f"kubescape-expected-{render}.json")
        expected = None
        if not os.path.exists(expected_path):
            errors.append(f"{expected_path}: missing")
        else:
            try:
                expected = scanlib.load_json(expected_path)
            except Exception as err:  # noqa: BLE001
                errors.append(f"{expected_path}: cannot read JSON: {err}")
        if not os.path.exists(path):
            errors.append(f"{path}: missing")
            continue
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        problems = scanlib.validate_kubescape_report(doc, expected_resources=expected)
        if problems:
            errors.append(f"{path}: invalid Kubescape report: {'; '.join(problems)}")

    for error in errors:
        print(f"FAIL scan-results-check: {error}")
    print(f"scan-results-check: {len(targets)} image-platform target(s), {len(errors)} error(s)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
