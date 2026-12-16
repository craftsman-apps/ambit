#!/usr/bin/env python3
"""Gate the govulncheck JSON stream.

Fails when a finding has a call trace into Ambit's own code (the main module). Findings whose
vulnerable code is only a required module or an imported package (no call trace into Ambit)
are listed, not failed; Dependabot moves those modules.

Usage: govulncheck-gate.py [--module github.com/craftsman-apps/ambit] govulncheck.json
"""

from __future__ import annotations

import argparse
import json
import re
import sys


def load_stream(path):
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
    return objects


def main_module_from_go_mod(path="go.mod"):
    with open(path, encoding="utf-8") as f:
        for line in f:
            match = re.match(r"\s*module\s+(\S+)", line)
            if match:
                return match.group(1)
    return ""


def classify(finding, main_module):
    frames = finding.get("trace") or []
    first = frames[0] if frames else {}
    has_symbol = bool(first.get("function"))
    reaches_main = any(
        frame.get("module") == main_module and bool(frame.get("function"))
        for frame in frames
    )
    if has_symbol and reaches_main:
        return "reachable"
    if first.get("package") or first.get("function"):
        return "package"
    return "module"


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--module", default="")
    parser.add_argument("report", nargs="?")
    args = parser.parse_args(argv)
    report = args.report or "govulncheck.json"
    module = args.module or main_module_from_go_mod()
    if not module:
        print("FAIL govulncheck-gate: cannot determine the main module (go.mod)")
        return 1
    try:
        objects = load_stream(report)
    except Exception as err:  # noqa: BLE001
        print(f"FAIL govulncheck-gate: cannot read {report}: {err}")
        return 1

    findings = [obj["finding"] for obj in objects if isinstance(obj, dict) and "finding" in obj]
    reachable = []
    module_level = set()
    package_level = set()
    for finding in findings:
        kind = classify(finding, module)
        osv = finding.get("osv") or ""
        if kind == "reachable":
            reachable.append(finding)
        elif kind == "package":
            package_level.add(osv)
        else:
            module_level.add(osv)
    # An OSV with a reachable call is not listed as merely module-level.
    reachable_ids = {f.get("osv") for f in reachable}
    for osv in sorted(module_level - reachable_ids):
        print(f"govulncheck: module-only finding (not failed): {osv}")
    for osv in sorted(package_level - reachable_ids - module_level):
        print(f"govulncheck: package-only finding (not failed): {osv}")
    for finding in reachable:
        trace = finding.get("trace") or []
        first = trace[0] if trace else {}
        symbol = ".".join(x for x in (first.get("package"), first.get("function")) if x)
        print(
            f"FAIL govulncheck: reachable finding {finding.get('osv')} "
            f"({symbol} called from {module})"
        )
        for frame in trace:
            package = frame.get("package") or ""
            function = frame.get("function") or ""
            print(
                f"  {frame.get('module', '')}@{frame.get('version', '')} "
                f"{package}.{function}".rstrip(".")
            )
    print(
        f"govulncheck-gate: {len(findings)} finding(s), {len(reachable)} reachable, "
        f"{len(module_level - reachable_ids)} module-only, "
        f"{len(package_level - reachable_ids - module_level)} package-only"
    )
    return 1 if reachable else 0


if __name__ == "__main__":
    sys.exit(main())
