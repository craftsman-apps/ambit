#!/usr/bin/env python3
"""Gate Kubescape JSON reports against security/kubescape-exceptions.json.

Each report must be a valid Kubescape JSON report with both the NSA and MITRE frameworks and
must cover every expected rendered resource when --expected-dir is given (the directory holds
kubescape-expected-<render>.json for kubescape-<render>.json). A failed control on a resource
must be covered by an exception for every framework that reports the control; a framework-scoped
exception covers only that framework. Every exception must name literal kind, name and namespace,
one specific control, the binding and role for RBAC controls, the flagged paths for C-0012, and
give a one-line reason.

Usage: kubescape-gate.py --exceptions security/kubescape-exceptions.json [--expected-dir DIR] <kubescape.json>...
"""

from __future__ import annotations

import argparse
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import scanlib  # noqa: E402


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exceptions", required=True)
    parser.add_argument("--expected-dir")
    parser.add_argument("reports", nargs="+")
    args = parser.parse_args(argv)

    try:
        exceptions = scanlib.load_json(args.exceptions)
    except Exception as err:  # noqa: BLE001
        print(f"FAIL kubescape-gate: cannot read {args.exceptions}: {err}")
        return 1
    problems = scanlib.validate_kubescape_exceptions(exceptions)
    for problem in problems:
        print(f"FAIL kubescape-gate: {args.exceptions}: {problem}")
    if problems:
        return 1

    errors = []
    explained = 0
    checked = 0
    for path in args.reports:
        try:
            doc = scanlib.load_json(path)
        except Exception as err:  # noqa: BLE001
            errors.append(f"{path}: cannot read JSON: {err}")
            continue
        expected = None
        if args.expected_dir:
            base = os.path.basename(path)
            render = base[len("kubescape-") : -len(".json")] if base.startswith("kubescape-") and base.endswith(".json") else base
            expected_path = os.path.join(args.expected_dir, f"kubescape-expected-{render}.json")
            if not os.path.exists(expected_path):
                errors.append(f"{expected_path}: missing")
                continue
            try:
                expected = scanlib.load_json(expected_path)
            except Exception as err:  # noqa: BLE001
                errors.append(f"{expected_path}: cannot read JSON: {err}")
                continue
        problems = scanlib.validate_kubescape_report(doc, expected_resources=expected)
        if problems:
            errors.append(f"{path}: invalid Kubescape report: {'; '.join(problems)}")
            continue
        failures = scanlib.kubescape_report(doc)
        for failure in failures:
            checked += 1
            resource = "/".join(x for x in (failure["namespace"], failure["kind"], failure["name"]) if x)
            label = f"{path}: {failure['controlID']} {failure['controlName']} on {resource}"
            missing, matched = scanlib.kubescape_framework_coverage(exceptions, failure)
            if missing:
                errors.append(f"{label}: no exception in {args.exceptions} for framework {', '.join(missing)}")
            else:
                explained += 1

    for error in errors:
        print(f"FAIL kubescape-gate: {error}")
    print(f"kubescape-gate: {checked} failed control(s), {explained} excepted, {len(errors)} error(s)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
