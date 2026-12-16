#!/usr/bin/env python3
"""Build scan-summary.json for the release report (package AP10).

Reads the JSON files kept in a scan-results directory:
  govulncheck.json                 govulncheck -format json (optional)
  trivy/*.json                     Trivy image reports scanned with --vex --show-suppressed
  grype/*.json                     Grype image reports (second opinion)
  kubescape-<render>.json          Kubescape reports (default, all)
  pod-security.json                Pod Security restricted result (optional; written by the
                                   release run, package AP8; until then recorded as "not run")

Invalid or malformed reports are not counted as clean: they are listed under errors, the
summary is still written, and the script exits non-zero. Step outcomes from the workflow
(SCAN_OUTCOME_* environment variables) are recorded under toolFailures.

Usage: scan-summary.py --results-dir scan-results --vex security/ambit.openvex.json \
         --exceptions security/kubescape-exceptions.json [--release] [--out scan-results/scan-summary.json]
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


def trivy_section(files, statements, errors):
    platforms = []
    counts = {s: 0 for s in ("critical", "high", "medium", "low", "unknown")}
    remaining_ch = 0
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
        valid_files += 1
        image = doc["Metadata"]["RepoDigests"][0]
        config = doc["Metadata"]["ImageConfig"]
        platform = f"{config['os']}/{config['architecture']}"
        platforms.append({"image": image, "platform": platform})
        image_purl = scanlib.image_purl_from_trivy(doc)
        remaining, modified = scanlib.trivy_report(doc)
        for finding in remaining + modified:
            sev = finding["severity"]
            counts[sev.lower() if sev.lower() in counts else "unknown"] += 1
            stmt = None
            if image_purl is not None:
                stmt = scanlib.match_vex_statements(
                    statements,
                    finding["vulnerability"],
                    image_purl,
                    scanlib.parse_purl(finding["purl"]),
                )
            status = (stmt or {}).get("status") if stmt is not None else None
            result, _message = scanlib.classify_vex_statement(stmt, release=False)
            if status in ("not_affected", "fixed") and result == "pass":
                key = (
                    image,
                    platform,
                    finding["vulnerability"],
                    sev,
                    status,
                    (stmt or {}).get("justification", ""),
                )
                explained[key] += 1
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
    return {
        "images": valid_files,
        "platforms": sorted(platforms, key=lambda p: (p["image"], p["platform"])),
        "counts": counts,
        "remainingCriticalHigh": remaining_ch,
        "explained": explained_list,
    }, sorted({p["image"] for p in platforms})


def grype_section(files, errors):
    counts = {s: 0 for s in ("critical", "high", "medium", "low", "negligible", "unknown")}
    platforms = []
    version = ""
    valid_files = 0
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
        valid_files += 1
        target = doc["source"]["target"]
        image = target.get("userInput") or (target.get("repoDigests") or [""])[0]
        platform = f"{target.get('os')}/{target.get('architecture')}"
        platforms.append({"image": image, "platform": platform})
        version = (doc.get("descriptor") or {}).get("version") or version
        for match in doc.get("matches") or []:
            sev = ((match or {}).get("vulnerability") or {}).get("severity") or "Unknown"
            sev = str(sev).lower()
            counts[sev if sev in counts else "unknown"] += 1
    section = {"images": valid_files, "platforms": sorted(platforms, key=lambda p: (p["image"], p["platform"])), "counts": counts}
    if version:
        section["version"] = version
    return section


def kubescape_section(files, exceptions_path, errors):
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
        problems = scanlib.validate_kubescape_report(doc)
        if problems:
            errors.append(f"{path}: invalid Kubescape report: {'; '.join(problems)}")
            continue
        failures = scanlib.kubescape_report(doc)
        unique = {}
        for failure in failures:
            key = (
                failure["controlID"],
                failure["kind"],
                failure["name"],
                failure["namespace"],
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


def pod_security_section(path, errors):
    if not os.path.exists(path):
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
    parser.add_argument("--release", action="store_true")
    parser.add_argument("--out")
    args = parser.parse_args(argv)
    results = args.results_dir
    out = args.out or os.path.join(results, "scan-summary.json")
    errors = []
    tools = {}
    images = []

    gov = os.path.join(results, "govulncheck.json")
    if os.path.exists(gov):
        section = govulncheck_section(gov, errors)
        if section is not None:
            tools["govulncheck"] = section
    else:
        tools["govulncheck"] = {"status": "not run"}

    trivy_files = sorted(glob.glob(os.path.join(results, "trivy", "*.json")))
    if trivy_files:
        try:
            statements = scanlib.load_vex(args.vex).get("statements") or []
        except Exception as err:  # noqa: BLE001
            errors.append(f"{args.vex}: cannot read VEX: {err}")
            statements = []
        tools["trivy"], images = trivy_section(trivy_files, statements, errors)
    else:
        tools["trivy"] = {"status": "not run"}
    images_file = os.path.join(results, "images.txt")
    if not images and os.path.exists(images_file):
        images = [line.strip() for line in open(images_file, encoding="utf-8") if line.strip()]
    elif images and os.path.exists(images_file):
        listed = [line.strip() for line in open(images_file, encoding="utf-8") if line.strip()]
        images = sorted(set(images) | set(listed))

    grype_files = sorted(glob.glob(os.path.join(results, "grype", "*.json")))
    if grype_files:
        tools["grype"] = grype_section(grype_files, errors)
    else:
        tools["grype"] = {"status": "not run"}

    kubescape_files = sorted(glob.glob(os.path.join(results, "kubescape-*.json")))
    if kubescape_files:
        section = kubescape_section(kubescape_files, args.exceptions, errors)
        if section is not None:
            tools["kubescape"] = section
    else:
        tools["kubescape"] = {"status": "not run"}

    pod_section = pod_security_section(os.path.join(results, "pod-security.json"), errors)
    if pod_section is not None:
        tools["podSecurity"] = pod_section

    tool_failures = collect_failures()
    summary = {
        "schemaVersion": 1,
        "createdAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "commit": os.environ.get("GITHUB_SHA", ""),
        "release": args.release,
        "images": images,
        "errors": errors,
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
