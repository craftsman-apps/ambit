#!/usr/bin/env python3
"""Validate that a scan-results directory is complete and every report is usable.

Checks the schema and scan identity of each report, and that there is exactly one Trivy and
one Grype report for every image and platform target, both Kubescape renders with NSA and
MITRE, and a valid govulncheck stream. Empty or malformed reports fail.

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

    targets = set()
    if not os.path.exists(args.targets_file):
        errors.append(f"{args.targets_file}: missing")
    else:
        for line in open(args.targets_file, encoding="utf-8"):
            line = line.strip()
            if not line:
                continue
            parts = line.split("\t")
            if len(parts) != 2:
                errors.append(f"{args.targets_file}: expected image<TAB>platform, got {line!r}")
                continue
            image, platform = parts
            if not scanlib.IMAGE_REF_RE.fullmatch(image):
                errors.append(f"{args.targets_file}: invalid image reference {image!r}")
            if platform not in ("linux/amd64", "linux/arm64"):
                errors.append(f"{args.targets_file}: unsupported platform {platform!r}")
            if images and image not in images:
                errors.append(f"{args.targets_file}: target image not in images.txt: {image}")
            targets.add((image, platform))
        if not targets:
            errors.append(f"{args.targets_file}: no targets")
    for image in images:
        if not any(t[0] == image for t in targets) and os.path.exists(args.targets_file):
            errors.append(f"image has no scan target platform: {image}")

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
            if key in seen:
                errors.append(f"{path}: duplicate {kind} report for {key} (also {seen[key]})")
            seen[key] = path
        if targets and set(seen) != targets:
            missing = sorted(targets - set(seen))
            extra = sorted(set(seen) - targets)
            if missing:
                errors.append(f"{subdir}: missing {kind} reports for {missing}")
            if extra:
                errors.append(f"{subdir}: {kind} reports for unknown targets {extra}")

    check_reports(
        "trivy",
        scanlib.validate_trivy_report,
        lambda d: (d["Metadata"]["RepoDigests"][0], f"{d['Metadata']['ImageConfig']['os']}/{d['Metadata']['ImageConfig']['architecture']}"),
        "Trivy",
    )
    check_reports(
        "grype",
        scanlib.validate_grype_report,
        lambda d: (
            d["source"]["target"].get("userInput") or d["source"]["target"]["repoDigests"][0],
            f"{d['source']['target']['os']}/{d['source']['target']['architecture']}",
        ),
        "Grype",
    )

    for render in ("default", "all"):
        path = os.path.join(dir_path, f"kubescape-{render}.json")
        if not os.path.exists(path):
            errors.append(f"{path}: missing")
            continue
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        problems = scanlib.validate_kubescape_report(doc)
        if problems:
            errors.append(f"{path}: invalid Kubescape report: {'; '.join(problems)}")

    for error in errors:
        print(f"FAIL scan-results-check: {error}")
    print(f"scan-results-check: {len(targets)} image-platform target(s), {len(errors)} error(s)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
