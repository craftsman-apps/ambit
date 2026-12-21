#!/usr/bin/env python3
"""The CodeQL release gate: fail when the repository has an open CodeQL alert of Critical, High or Medium severity, when the
list of alerts cannot be read, or when CodeQL has not analysed this release recently.

  python3 -I .github/scripts/codeql-gate.py codeql-alerts.json codeql-analyses.json <full commit ID> [--now 2026-12-21T00:00:00Z]

An empty list of alerts means "clean" only when CodeQL ran: if the CodeQL workflow is broken, the list stays empty and a gate that read
only the alerts would pass. So the gate also needs, for each category (/language:go and /language:javascript-typescript), one CodeQL
analysis (from the code-scanning analyses API, no `error`) that is either of the tagged commit itself (any ref) or of the branch main and
not older than 7 days. If Go failed and only JavaScript/TypeScript is good, the gate fails.

The alert rule is the one of the Ambit Proven report (hack/proven-report.py, codeql_check); this script calls that function, so the two
cannot drift apart. release.yml runs it for every release: a patch release has no Ambit Proven report job, and that job was the only place
where open alerts stopped a release. Exit 0: pass. Exit 1: a blocking alert, no readable list, or no recent analysis. Exit 2: usage.
"""

import datetime
import importlib.util
import json
import os
import re
import sys

MAX_AGE = datetime.timedelta(days=7)
# The two CodeQL categories of .github/workflows/codeql.yml (one per language): each needs its own good analysis.
CATEGORIES = ("/language:go", "/language:javascript-typescript")


def parse_time(text):
    return datetime.datetime.strptime(text, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)


def recent_analysis(path, commit, now):
    """(True, description) when each CodeQL category has a good analysis of the commit, or of main within 7 days; else (False, reason)."""
    try:
        with open(path, encoding="utf-8") as f:
            analyses = json.load(f)
    except (OSError, ValueError) as err:
        return False, f"the list of CodeQL analyses cannot be read: {err}"
    if not isinstance(analyses, list):
        return False, "the list of CodeQL analyses is not a JSON list"
    found = []
    for category in CATEGORIES:
        for a in analyses:
            if not isinstance(a, dict) or ((a.get("tool") or {}).get("name") != "CodeQL") or a.get("error"):
                continue
            if a.get("category") != category:
                continue
            try:
                created = parse_time(a.get("created_at", ""))
            except ValueError:
                continue
            if a.get("commit_sha") == commit:
                found.append(f"{category}: an analysis of the tagged commit ({a['created_at']}, {a.get('ref')})")
                break
            if a.get("ref") == "refs/heads/main" and now - MAX_AGE <= created <= now + datetime.timedelta(minutes=5):
                found.append(f"{category}: an analysis of main from {a['created_at']}")
                break
        else:
            return False, (f"no CodeQL analysis of the category {category} without an error, of commit {commit} or of main within the "
                           "last 7 days, exists")
    return True, "; ".join(found)


def main(argv):
    args = [a for a in argv[1:]]
    now = datetime.datetime.now(datetime.timezone.utc)
    if "--now" in args:
        i = args.index("--now")
        try:
            now = parse_time(args[i + 1])
        except (IndexError, ValueError):
            print("usage: --now needs a time like 2026-12-21T00:00:00Z", file=sys.stderr)
            return 2
        del args[i:i + 2]
    if len(args) != 3 or not re.fullmatch(r"[0-9a-f]{40}", args[2]):
        print("usage: codeql-gate.py <codeql-alerts.json> <codeql-analyses.json> <full commit ID> [--now TIME]", file=sys.stderr)
        return 2
    alerts_path, analyses_path, commit = args
    here = os.path.dirname(os.path.abspath(__file__))
    spec = importlib.util.spec_from_file_location("proven_report", os.path.join(here, "..", "..", "hack", "proven-report.py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    # Every alert of the code-scanning API is an object with a `rule` object. A list with anything else is not trusted (fail closed):
    # codeql_check would count such an entry as an alert of unknown severity, which only warns.
    try:
        with open(alerts_path, encoding="utf-8") as f:
            alerts = json.load(f)
    except (OSError, ValueError):
        alerts = None  # codeql_check reports it as not run
    if isinstance(alerts, list) and not all(isinstance(a, dict) and isinstance(a.get("rule"), dict) for a in alerts):
        print("::error::the list of CodeQL alerts has an entry that is not an alert (an object with a rule): the release stops.")
        return 1
    result = module.codeql_check(alerts_path, module.Raw("0.0.0", "v0.0.0", module.REPO, None))
    status = result["status"]
    print(f"CodeQL alerts: {status}: {result.get('value') or ''} {result.get('reason') or ''}".rstrip())
    if status in ("fail", "not_run"):
        print("::error::CodeQL has an open alert of Critical, High or Medium severity, or its alerts cannot be read: the release stops.")
        return 1
    ok, why = recent_analysis(analyses_path, commit, now)
    print(f"CodeQL analysis: {'found' if ok else 'MISSING'}: {why}")
    if not ok:
        print("::error::No recent CodeQL analysis: an empty list of alerts does not show that the code was analysed. The release stops.")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
