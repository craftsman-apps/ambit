#!/usr/bin/env python3
"""The CodeQL release gate: fail when the repository has an open CodeQL alert of Critical, High or Medium severity, or when the
list of alerts cannot be read.

  python3 -I .github/scripts/codeql-gate.py codeql-alerts.json

The rule is the one of the Ambit Proven report (hack/proven-report.py, codeql_check); this script calls that function, so the two cannot
drift apart. release.yml runs it for every release: a patch release has no Ambit Proven report job, and that job was the only place
where open alerts stopped a release. Exit 0: no blocking alert. Exit 1: a blocking alert, or no readable list. Exit 2: usage.
"""

import importlib.util
import os
import sys


def main(argv):
    if len(argv) != 2:
        print("usage: codeql-gate.py <codeql-alerts.json>", file=sys.stderr)
        return 2
    here = os.path.dirname(os.path.abspath(__file__))
    spec = importlib.util.spec_from_file_location("proven_report", os.path.join(here, "..", "..", "hack", "proven-report.py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    result = module.codeql_check(argv[1], module.Raw("0.0.0", "v0.0.0", module.REPO, None))
    status = result["status"]
    print(f"CodeQL: {status}: {result.get('value') or ''} {result.get('reason') or ''}".rstrip())
    if status in ("fail", "not_run"):
        print("::error::CodeQL has an open alert of Critical, High or Medium severity, or its alerts cannot be read: the release stops.")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
