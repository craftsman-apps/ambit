#!/usr/bin/env python3
"""Apply security/pod-security-exceptions.json to a Pod Security result JSON.

A finding (pod, rule) that no exception matches fails the gate. Every exception must give a
one-line reason. The result JSON is rewritten with allowed/reason fields for the release report.

Usage: pod-security-gate.py --result pod-security.json --exceptions security/pod-security-exceptions.json [--output pod-security.json]
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys


def one_line(value):
    return isinstance(value, str) and bool(value.strip()) and "\n" not in value and "\r" not in value


def fullmatch(pattern, value):
    try:
        return re.fullmatch(str(pattern), str(value)) is not None
    except re.error:
        return False


def validate_exceptions(doc):
    problems = []
    if not isinstance(doc, dict):
        return ["exceptions file must be a JSON object"]
    if doc.get("profile") != "restricted":
        problems.append("profile must be restricted")
    exceptions = doc.get("exceptions")
    if not isinstance(exceptions, list):
        return problems + ["exceptions must be a JSON array"]
    for index, entry in enumerate(exceptions):
        where = f"exception[{index}]"
        if not isinstance(entry, dict):
            problems.append(f"{where}: not an object")
            continue
        name = entry.get("pod") or where
        if not isinstance(entry.get("pod"), str) or not entry["pod"].strip():
            problems.append(f"{name}: pod is required")
        if "namespace" in entry and (not isinstance(entry["namespace"], str) or not entry["namespace"].strip()):
            problems.append(f"{name}: namespace must be a non-empty string when set")
        if not isinstance(entry.get("rule"), str) or not entry["rule"].strip():
            problems.append(f"{name}: rule is required")
        if not one_line(entry.get("reason")):
            problems.append(f"{name}: reason must be a one-line string")
    return problems


def match(entry, finding):
    if not fullmatch(entry.get("namespace", ".*"), finding.get("namespace", "")):
        return False
    if not fullmatch(entry["pod"], finding.get("pod", "")):
        return False
    return entry["rule"] == finding.get("rule", "")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--result", required=True)
    parser.add_argument("--exceptions", required=True)
    parser.add_argument("--output")
    args = parser.parse_args(argv)

    try:
        result = json.load(open(args.result, encoding="utf-8"))
        exceptions_doc = json.load(open(args.exceptions, encoding="utf-8"))
    except Exception as err:  # noqa: BLE001
        print(f"FAIL pod-security-gate: cannot read JSON: {err}")
        return 1
    problems = validate_exceptions(exceptions_doc)
    if problems:
        for problem in problems:
            print(f"FAIL pod-security-gate: {args.exceptions}: {problem}")
        return 1
    if result.get("profile") != "restricted":
        print(f"FAIL pod-security-gate: {args.result}: profile must be restricted")
        return 1

    coverage = result.get("coverage")
    if not isinstance(coverage, dict) or coverage.get("complete") is not True:
        detail = "; ".join((coverage or {}).get("problems") or []) if isinstance(coverage, dict) else ""
        print(f"FAIL pod-security-gate: {args.result}: Pod Security coverage is incomplete: {detail}")
        return 1
    exceptions = exceptions_doc["exceptions"]
    errors = []
    findings = result.get("findings")
    if not isinstance(findings, list):
        print(f"FAIL pod-security-gate: {args.result}: findings must be an array")
        return 1
    for finding in findings:
        matched = None
        for entry in exceptions:
            if match(entry, finding):
                matched = entry
                break
        if matched is None:
            finding["allowed"] = False
            finding.pop("reason", None)
            errors.append(
                f"{finding.get('namespace', '')}/{finding.get('pod', '')}: rule {finding.get('rule', '')}"
            )
        else:
            finding["allowed"] = True
            finding["reason"] = matched["reason"]
    output = args.output or args.result
    with open(output, "w", encoding="utf-8") as f:
        json.dump(result, f, indent=2, sort_keys=True)
        f.write("\n")
    for error in errors:
        print(f"FAIL pod-security-gate: {error}: not in {args.exceptions}")
    print(
        f"pod-security-gate: {len(findings)} finding(s), "
        f"{len(findings) - len(errors)} excepted, {len(errors)} error(s)"
    )
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
