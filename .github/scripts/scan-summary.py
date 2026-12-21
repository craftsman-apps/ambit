#!/usr/bin/env python3
"""Build scan-summary.json for the release report (package AP10).

Reads the JSON files kept in a scan-results directory:
  govulncheck.json                 govulncheck -format json (optional)
  trivy/*.json                     Trivy image reports scanned with --vex --show-suppressed
  grype/*.json                     Grype image reports (second opinion)
  kubescape-<render>.json          Kubescape reports (default, all)
  kubescape-expected-<render>.json expected rendered resources for each Kubescape render
  pod-security.json                Pod Security restricted result (written by the release run on a kind cluster,
                                   release-proof.yml, package AP8). Optional on a pull request and on main (recorded as
                                   "not run"); with --release a missing file, an incomplete coverage or a finding that no
                                   exception explains is an error, so the release fails. A patch release has no release run
                                   (release-kind.sh): with --release --no-release-proof a missing file is "not run", not an error;
                                   a file that is there is checked as before.

Invalid or malformed reports are not counted as clean: they are listed under errors, the
summary is still written, and the script exits non-zero. Step outcomes from the workflow
(SCAN_OUTCOME_* environment variables) are recorded under toolFailures. Grype Critical/High
findings that Trivy did not report for the same image and platform are listed under warnings
(they do not fail the summary). With --targets-file, reports scanned by child manifest digest are
bound to the verified parent image and platform.

Usage: scan-summary.py --results-dir scan-results --vex security/ambit.openvex.json \
         --exceptions security/kubescape-exceptions.json \
         --release-exceptions security/release-exceptions.json \
         [--targets-file scan-results/targets.txt] [--release [--no-release-proof]] [--out scan-results/scan-summary.json]
"""

from __future__ import annotations

import argparse
import collections
import datetime
import glob
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402


def collect_failures():
    failures = []
    for key, value in sorted(os.environ.items()):
        if not key.startswith("SCAN_OUTCOME_"):
            continue
        outcome = (value or "").strip().lower()
        if outcome in ("failure", "cancelled", "timed_out", "startup_failure"):
            failures.append({"check": key[len("SCAN_OUTCOME_") :].lower(), "outcome": outcome})
    return failures


def govulncheck_section(path, errors):
    try:
        data = scanlib.govulncheck_report(path)
    except Exception as err:  # noqa: BLE001
        errors.append(f"{path}: invalid govulncheck JSON: {err}")
        return None
    return {
        "findings": data["findings"],
        "reachable": data["reachableCount"],
        "moduleOnly": len(data["moduleOnly"]),
        "packageOnly": len(data["packageOnly"]),
        "moduleOnlyFindings": data["moduleOnly"],
        "packageOnlyFindings": data["packageOnly"],
    }


def target_for(results_targets, report_ref, platform):
    if results_targets is None:
        return None
    return scanlib.target_for_report(results_targets, report_ref, platform)


def report_image_identity(doc, targets, path, errors):
    report_image = doc["Metadata"]["RepoDigests"][0]
    config = doc["Metadata"]["ImageConfig"]
    platform = f"{config.get('os')}/{config.get('architecture')}"
    if targets is not None:
        target = target_for(targets, report_image, platform)
        if target is None:
            errors.append(f"{path}: report {report_image} ({platform}) is not a verified scan target")
            return None
        return target["image"], platform, target["arch"]
    return report_image, platform, config.get("architecture") or ""


def trivy_section(files, statements, document_timestamp, release, release_exceptions, today, targets, errors, used_exceptions):
    platforms = []
    counts = {s: 0 for s in ("critical", "high", "medium", "low", "unknown")}
    remaining_ch = 0
    trivy_keys = set()
    explained = collections.Counter()
    valid_files = 0
    for path in sorted(files):
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        problems = scanlib.validate_trivy_report(doc)
        if problems:
            errors.append(f"{path}: invalid Trivy report: {'; '.join(problems)}")
            continue
        identity = report_image_identity(doc, targets, path, errors)
        if identity is None:
            continue
        valid_files += 1
        image, platform, arch = identity
        platforms.append({"image": image, "platform": platform})
        if targets is None:
            report_image = doc["Metadata"]["RepoDigests"][0]
            image_purl = scanlib.image_purl_from_trivy(doc)
            parsed = scanlib.parse_image_repo_digest(report_image)
            product = {"repository": parsed[0] if parsed else "", "digest": parsed[1] if parsed else "", "arch": arch}
        else:
            target = target_for(targets, doc["Metadata"]["RepoDigests"][0], platform)
            image_purl = scanlib.image_purl_from_reference(target["image"], target["arch"])
            product = scanlib.release_product_for_target(target)
        remaining, modified = scanlib.trivy_report(doc)
        for finding in remaining + modified:
            sev = finding["severity"]
            counts[sev.lower() if sev.lower() in counts else "unknown"] += 1
            if sev in ("CRITICAL", "HIGH"):
                trivy_keys.add((image, platform, finding["vulnerability"]))
            stmt = None
            if image_purl is not None:
                try:
                    stmt = scanlib.match_vex_statements(
                        statements,
                        finding["vulnerability"],
                        image_purl,
                        scanlib.parse_purl(finding["purl"]),
                        document_timestamp=document_timestamp,
                    )
                except ValueError as err:
                    errors.append(
                        f"{path}: {image} ({platform}) {finding['vulnerability']}: {err}"
                    )
            status = (stmt or {}).get("status") if stmt is not None else None
            result, _message = scanlib.classify_vex_statement(
                stmt,
                release=release,
                release_exceptions=release_exceptions,
                product=product,
                today=today,
            )
            if result == "pass" and status in ("not_affected", "fixed", "affected"):
                key = (
                    image,
                    platform,
                    finding["vulnerability"],
                    sev,
                    status,
                    (stmt or {}).get("justification", ""),
                )
                explained[key] += 1
                if status == "affected":
                    entry = scanlib.release_exception_for_statement(release_exceptions, stmt, product)
                    if entry is not None:
                        used_exceptions.add(id(entry))
            elif sev in ("CRITICAL", "HIGH"):
                remaining_ch += 1
    explained_list = []
    for key, count in sorted(explained.items()):
        image, platform, vuln, sev, status, justification = key
        explained_list.append(
            {
                "image": image,
                "platform": platform,
                "vulnerability": vuln,
                "severity": sev,
                "status": status,
                "justification": justification,
                "findings": count,
            }
        )
    section = {
        "images": valid_files,
        "platforms": [
            {"image": image, "platform": platform}
            for image, platform in sorted({(item["image"], item["platform"]) for item in platforms})
        ],
        "counts": counts,
        "remainingCriticalHigh": remaining_ch,
        "explained": explained_list,
    }
    return section, sorted({p["image"] for p in platforms}), trivy_keys


def grype_section(files, targets, trivy_keys, errors, warnings):
    counts = {s: 0 for s in ("critical", "high", "medium", "low", "negligible", "unknown")}
    platforms = set()
    version = ""
    valid_files = 0
    warnings_seen = set()
    for path in sorted(files):
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        problems = scanlib.validate_grype_report(doc)
        if problems:
            errors.append(f"{path}: invalid Grype report: {'; '.join(problems)}")
            continue
        target = doc["source"]["target"]
        report_image = (
            target.get("userInput")
            if scanlib.IMAGE_REF_RE.fullmatch(str(target.get("userInput") or ""))
            else (target.get("repoDigests") or [""])[0]
        )
        platform = f"{target.get('os')}/{target.get('architecture')}"
        if targets is not None:
            matched_target = target_for(targets, report_image, platform)
            if matched_target is None:
                errors.append(f"{path}: Grype report {report_image} ({platform}) is not a verified scan target")
                continue
            image = matched_target["image"]
        else:
            image = report_image
        valid_files += 1
        platforms.add((image, platform))
        version = (doc.get("descriptor") or {}).get("version") or version
        for match in doc.get("matches") or []:
            vulnerability = (match or {}).get("vulnerability") or {}
            sev = str(vulnerability.get("severity") or "Unknown").lower()
            counts[sev if sev in counts else "unknown"] += 1
            if sev in ("critical", "high"):
                vuln_id = vulnerability.get("id") or ""
                if (image, platform, vuln_id) not in trivy_keys:
                    key = (image, platform, vuln_id)
                    if key not in warnings_seen:
                        warnings_seen.add(key)
                        warnings.append(
                            {
                                "source": "grype",
                                "image": image,
                                "platform": platform,
                                "vulnerability": vuln_id,
                                "severity": sev.upper(),
                            }
                        )
    section = {
        "images": valid_files,
        "platforms": [{"image": i, "platform": p} for i, p in sorted(platforms)],
        "counts": counts,
    }
    if version:
        section["version"] = version
    return section


def kubescape_section(files, expected_dir, exceptions_path, errors):
    try:
        exceptions = scanlib.load_json(exceptions_path)
    except Exception as err:  # noqa: BLE001
        errors.append(f"{exceptions_path}: cannot read exceptions: {err}")
        return None
    problems = scanlib.validate_kubescape_exceptions(exceptions)
    if problems:
        errors.append(f"{exceptions_path}: {'; '.join(problems)}")
        return None
    by_render = {}
    explained = []
    for path in sorted(files):
        stem = os.path.splitext(os.path.basename(path))[0]
        render = stem[len("kubescape-") :] if stem.startswith("kubescape-") else stem
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        expected_path = os.path.join(expected_dir, f"kubescape-expected-{render}.json")
        expected = None
        if not os.path.exists(expected_path):
            errors.append(f"{expected_path}: missing")
        else:
            try:
                expected = scanlib.load_json(expected_path)
            except Exception as err:  # noqa: BLE001
                errors.append(f"{expected_path}: cannot read JSON: {err}")
        problems = scanlib.validate_kubescape_report(doc, expected_resources=expected)
        if problems:
            errors.append(f"{path}: invalid Kubescape report: {'; '.join(problems)}")
            continue
        failures = scanlib.kubescape_report(doc)
        unique = {}
        for failure in failures:
            key = (
                failure["controlID"],
                failure["resourceID"],
                failure["binding"],
                failure["role"],
                tuple(failure.get("paths") or []),
            )
            unique.setdefault(key, failure)
        excepted = 0
        for key, failure in sorted(unique.items()):
            missing, matched = scanlib.kubescape_framework_coverage(exceptions, failure)
            if not missing:
                excepted += 1
                reasons = sorted({exc.get("reason", "") for _fw, exc in matched})
                explained.append(
                    {
                        "render": render,
                        "controlID": failure["controlID"],
                        "controlName": failure["controlName"],
                        "severity": failure["severity"],
                        "resource": "/".join(
                            x for x in (failure["namespace"], failure["kind"], failure["name"]) if x
                        ),
                        "reason": " / ".join(reasons),
                    }
                )
        by_render[render] = {
            "scores": scanlib.summarize_kubescape_scores(doc),
            "failed": len(unique),
            "excepted": excepted,
            "unexplained": len(unique) - excepted,
        }
    return {"renders": by_render, "explained": explained}


def pod_security_section(path, errors, release=False, release_proof=True):
    if not os.path.exists(path):
        # A patch release has no release run (release-kind.sh): the file does not exist, and Pod Security is "not run".
        if release and release_proof:
            errors.append(f"{path}: the Pod Security result of the release run (release-proof.yml) is missing")
        return {"status": "not run"}
    try:
        doc = scanlib.load_json(path)
    except Exception as err:  # noqa: BLE001
        errors.append(f"{path}: cannot read JSON: {err}")
        return None
    if not isinstance(doc, dict) or doc.get("profile") != "restricted" or not isinstance(doc.get("findings"), list):
        errors.append(f"{path}: invalid Pod Security result")
        return None
    coverage = doc.get("coverage")
    if not isinstance(coverage, dict) or coverage.get("complete") is not True:
        errors.append(f"{path}: Pod Security coverage is incomplete")
    findings = doc["findings"]
    explained = []
    unexplained = 0
    for finding in findings:
        if not isinstance(finding, dict) or not finding.get("pod") or not finding.get("rule"):
            errors.append(f"{path}: malformed finding")
            continue
        if finding.get("allowed") is True and finding.get("reason"):
            explained.append(
                {
                    "namespace": finding.get("namespace", ""),
                    "pod": finding.get("pod", ""),
                    "rule": finding.get("rule", ""),
                    "reason": finding["reason"],
                }
            )
        else:
            unexplained += 1
    if release and unexplained:
        errors.append(f"{path}: {unexplained} Pod Security finding(s) that no exception explains")
    return {
        "status": "ran",
        "profile": doc.get("profile", "restricted"),
        "namespaces": doc.get("namespaces") or [],
        "findings": len(findings),
        "excepted": len(explained),
        "unexplained": unexplained,
        "explained": explained,
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--results-dir", required=True)
    parser.add_argument("--vex", default="security/ambit.openvex.json")
    parser.add_argument("--exceptions", default="security/kubescape-exceptions.json")
    parser.add_argument("--release-exceptions", default="security/release-exceptions.json")
    parser.add_argument("--targets-file")
    parser.add_argument("--release", action="store_true")
    parser.add_argument("--no-release-proof", action="store_true",
                        help="the release is a patch release, which has no release run (release-kind.sh): a missing pod-security.json is not an error")
    parser.add_argument("--out")
    args = parser.parse_args(argv)
    results = args.results_dir
    out = args.out or os.path.join(results, "scan-summary.json")
    errors = []
    warnings = []
    tools = {}
    images = []
    today = datetime.datetime.now(datetime.timezone.utc).date()

    targets = None
    if args.targets_file:
        try:
            targets = scanlib.load_scan_targets(args.targets_file)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{args.targets_file}: {err}")
            targets = None

    release_exceptions = []
    try:
        if os.path.exists(args.release_exceptions):
            release_exceptions = scanlib.load_release_exceptions(args.release_exceptions)
        elif args.release:
            errors.append(f"{args.release_exceptions}: missing")
    except Exception as err:  # noqa: BLE001
        errors.append(str(err))

    gov = os.path.join(results, "govulncheck.json")
    if os.path.exists(gov):
        section = govulncheck_section(gov, errors)
        if section is not None:
            tools["govulncheck"] = section
    else:
        tools["govulncheck"] = {"status": "not run"}

    trivy_files = sorted(glob.glob(os.path.join(results, "trivy", "*.json")))
    trivy_keys = set()
    used_exceptions = set()
    if trivy_files:
        try:
            vex = scanlib.load_vex(args.vex)
            statements = vex.get("statements") or []
            if not isinstance(statements, list):
                raise ValueError("statements must be a list")
            document_timestamp = vex.get("timestamp")
        except Exception as err:  # noqa: BLE001
            errors.append(f"{args.vex}: cannot read VEX: {err}")
            statements = []
            document_timestamp = None
        tools["trivy"], images, trivy_keys = trivy_section(
            trivy_files,
            statements,
            document_timestamp,
            args.release,
            release_exceptions,
            today,
            targets,
            errors,
            used_exceptions,
        )
    else:
        tools["trivy"] = {"status": "not run"}
    images_file = os.path.join(results, "images.txt")
    listed_images = []
    if os.path.exists(images_file):
        listed_images = [line.strip() for line in open(images_file, encoding="utf-8") if line.strip()]
    images = sorted(set(images) | set(listed_images))

    grype_files = sorted(glob.glob(os.path.join(results, "grype", "*.json")))
    if grype_files:
        tools["grype"] = grype_section(grype_files, targets, trivy_keys, errors, warnings)
    else:
        tools["grype"] = {"status": "not run"}

    kubescape_files = sorted(
        path
        for path in glob.glob(os.path.join(results, "kubescape-*.json"))
        if not os.path.basename(path).startswith("kubescape-expected-")
    )
    if kubescape_files:
        section = kubescape_section(kubescape_files, results, args.exceptions, errors)
        if section is not None:
            tools["kubescape"] = section
    else:
        tools["kubescape"] = {"status": "not run"}

    pod_section = pod_security_section(os.path.join(results, "pod-security.json"), errors, args.release, not args.no_release_proof)
    if pod_section is not None:
        tools["podSecurity"] = pod_section

    release_exceptions_used = []
    for entry in release_exceptions:
        if id(entry) in used_exceptions:
            product = entry.get("product") or {}
            release_exceptions_used.append(
                {
                    "vulnerability": entry.get("vulnerability", ""),
                    "product": {
                        "repository": product.get("repository", ""),
                        "digest": product.get("digest", ""),
                        "arch": product.get("arch", ""),
                    },
                    "issue": entry.get("issue", ""),
                    "reason": entry.get("reason", ""),
                    "review_by": entry.get("review_by", ""),
                }
            )
        elif args.release:
            product = entry.get("product") or {}
            warnings.append(
                {
                    "source": "release-exceptions",
                    "vulnerability": entry.get("vulnerability", ""),
                    "product": product,
                    "issue": entry.get("issue", ""),
                    "message": "stale release exception: matches no affected statement",
                }
            )
    release_exceptions_used.sort(key=lambda e: (e["vulnerability"], e["product"]["digest"], e["product"]["arch"]))
    warnings.sort(key=lambda w: json.dumps(w, sort_keys=True))

    tool_failures = collect_failures()
    summary = {
        "schemaVersion": 1,
        "createdAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "commit": os.environ.get("GITHUB_SHA", ""),
        "release": args.release,
        "images": images,
        "errors": errors,
        "warnings": warnings,
        "releaseExceptions": release_exceptions_used,
        "toolFailures": tool_failures,
        "tools": tools,
    }
    os.makedirs(os.path.dirname(os.path.abspath(out)), exist_ok=True)
    with open(out, "w", encoding="utf-8") as f:
        json.dump(summary, f, indent=2, sort_keys=True)
        f.write("\n")
    for error in errors:
        print(f"scan-summary: {error}", file=sys.stderr)
    print(f"wrote {out}: tools {', '.join(sorted(tools))}, {len(errors)} error(s)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
