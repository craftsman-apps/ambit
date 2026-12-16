#!/usr/bin/env python3
"""Build scan-summary.json for the release report (package AP10).

Reads the JSON files kept in a scan-results directory:
  govulncheck.json                 govulncheck -format json (optional)
  trivy/*.json                     Trivy image reports scanned with --vex --show-suppressed
  grype/*.json                     Grype image reports (second opinion)
  kubescape-<render>.json          Kubescape reports (default, all)
  pod-security.json                Pod Security restricted result (optional; written by the
                                   release run, package AP8)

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


def govulncheck_section(path):
    with open(path, encoding="utf-8") as f:
        text = f.read()
    decoder = json.JSONDecoder()
    objects = []
    index = 0
    while True:
        while index < len(text) and text[index].isspace():
            index += 1
        if index >= len(text):
            break
        obj, index = decoder.raw_decode(text, index)
        objects.append(obj)
    findings = [o["finding"] for o in objects if isinstance(o, dict) and "finding" in o]
    main_module = "github.com/craftsman-apps/ambit"
    reachable = 0
    module_only = set()
    package_only = set()
    for finding in findings:
        frames = finding.get("trace") or []
        first = frames[0] if frames else {}
        if first.get("function") and any(
            frame.get("module") == main_module and frame.get("function") for frame in frames
        ):
            reachable += 1
        elif first.get("package") or first.get("function"):
            package_only.add(finding.get("osv") or "")
        else:
            module_only.add(finding.get("osv") or "")
    return {
        "findings": len(findings),
        "reachable": reachable,
        "moduleOnly": len(module_only),
        "packageOnly": len(package_only),
        "moduleOnlyFindings": sorted(module_only),
        "packageOnlyFindings": sorted(package_only - module_only),
    }


def trivy_section(files, statements):
    images = []
    counts = {s: 0 for s in ("critical", "high", "medium", "low", "unknown")}
    remaining_ch = 0
    explained = collections.Counter()
    for path in sorted(files):
        doc = scanlib.load_json(path)
        image = ((doc.get("Metadata") or {}).get("RepoDigests") or [doc.get("ArtifactName", path)])[0]
        images.append(image)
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
            if status in ("not_affected", "fixed"):
                key = (
                    image,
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
        image, vuln, sev, status, justification = key
        explained_list.append(
            {
                "image": image,
                "vulnerability": vuln,
                "severity": sev,
                "status": status,
                "justification": justification,
                "findings": count,
            }
        )
    return {
        "images": len(images),
        "counts": counts,
        "remainingCriticalHigh": remaining_ch,
        "explained": explained_list,
    }, images


def grype_section(files):
    counts = {s: 0 for s in ("critical", "high", "medium", "low", "negligible", "unknown")}
    images = []
    version = ""
    for path in sorted(files):
        doc = scanlib.load_json(path)
        target = ((doc.get("source") or {}).get("target") or {}).get("userInput") or ""
        if target:
            images.append(target)
        version = (doc.get("descriptor") or {}).get("version") or version
        for match in doc.get("matches") or []:
            sev = ((match.get("vulnerability") or {}).get("severity") or "Unknown").lower()
            counts[sev if sev in counts else "unknown"] += 1
    section = {"images": len(images), "counts": counts}
    if version:
        section["version"] = version
    return section


def kubescape_section(files, exceptions_path):
    exceptions = scanlib.load_json(exceptions_path)
    problems = scanlib.validate_kubescape_exceptions(exceptions)
    if problems:
        raise ValueError("; ".join(problems))
    by_render = {}
    explained = []
    for path in sorted(files):
        stem = os.path.splitext(os.path.basename(path))[0]
        render = stem[len("kubescape-") :] if stem.startswith("kubescape-") else stem
        doc = scanlib.load_json(path)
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
            match = None
            for exception in exceptions:
                if scanlib.kubescape_exception_match(exception, failure, failure.get("frameworks") or []):
                    match = exception
                    break
            if match is not None:
                excepted += 1
                explained.append(
                    {
                        "render": render,
                        "controlID": failure["controlID"],
                        "controlName": failure["controlName"],
                        "severity": failure["severity"],
                        "resource": "/".join(
                            x for x in (failure["namespace"], failure["kind"], failure["name"]) if x
                        ),
                        "reason": match["reason"],
                    }
                )
        by_render[render] = {
            "scores": scanlib.summarize_kubescape_scores(doc),
            "failed": len(unique),
            "excepted": excepted,
            "unexplained": len(unique) - excepted,
        }
    return {"renders": by_render, "explained": explained}


def pod_security_section(path):
    doc = scanlib.load_json(path)
    findings = doc.get("findings") or []
    explained = []
    unexplained = 0
    for finding in findings:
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

    tools = {}
    images = []
    gov = os.path.join(results, "govulncheck.json")
    if os.path.exists(gov):
        tools["govulncheck"] = govulncheck_section(gov)
    trivy_files = sorted(glob.glob(os.path.join(results, "trivy", "*.json")))
    if trivy_files:
        statements = scanlib.load_vex(args.vex).get("statements") or []
        tools["trivy"], images = trivy_section(trivy_files, statements)
    images_file = os.path.join(results, "images.txt")
    if not images and os.path.exists(images_file):
        images = [line.strip() for line in open(images_file, encoding="utf-8") if line.strip()]
    grype_files = sorted(glob.glob(os.path.join(results, "grype", "*.json")))
    if grype_files:
        tools["grype"] = grype_section(grype_files)
    kubescape_files = sorted(glob.glob(os.path.join(results, "kubescape-*.json")))
    if kubescape_files:
        tools["kubescape"] = kubescape_section(kubescape_files, args.exceptions)
    pod_security = os.path.join(results, "pod-security.json")
    if os.path.exists(pod_security):
        tools["podSecurity"] = pod_security_section(pod_security)

    summary = {
        "schemaVersion": 1,
        "createdAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "commit": os.environ.get("GITHUB_SHA", ""),
        "release": args.release,
        "images": images,
        "tools": tools,
    }
    os.makedirs(os.path.dirname(os.path.abspath(out)), exist_ok=True)
    with open(out, "w", encoding="utf-8") as f:
        json.dump(summary, f, indent=2, sort_keys=True)
        f.write("\n")
    print(f"wrote {out}: tools {', '.join(sorted(tools))}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
