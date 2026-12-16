#!/usr/bin/env python3
"""Gate the govulncheck JSON stream.

Fails when a valid govulncheck JSON stream has a finding with a call trace into Ambit's own
code (the main module). Findings whose vulnerable code is only a required module or an
imported package (no call trace into Ambit) are listed, not failed; Dependabot moves those
modules. A missing or malformed stream (no valid config/SBOM) fails.

Usage: govulncheck-gate.py [--module github.com/craftsman-apps/ambit] govulncheck.json
"""

from __future__ import annotations

import argparse
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--module", default="")
    parser.add_argument("report", nargs="?")
    args = parser.parse_args(argv)
    report = args.report or "govulncheck.json"
    module = args.module or scanlib.MAIN_MODULE
    try:
        data = scanlib.govulncheck_report(report, module)
    except Exception as err:  # noqa: BLE001
        print(f"FAIL govulncheck-gate: {report}: {err}")
        return 1

    for osv in data["moduleOnly"]:
        print(f"govulncheck: module-only finding (not failed): {osv}")
    for osv in data["packageOnly"]:
        print(f"govulncheck: package-only finding (not failed): {osv}")
    for finding in data["reachable"]:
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
        f"govulncheck-gate: {data['findings']} finding(s), {data['reachableCount']} reachable, "
        f"{len(data['moduleOnly'])} module-only, {len(data['packageOnly'])} package-only"
    )
    return 1 if data["reachableCount"] else 0


if __name__ == "__main__":
    sys.exit(main())
