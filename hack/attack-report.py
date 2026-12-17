#!/usr/bin/env python3
"""Join the attack-test result records with the registry and write ambit-proven/attack-results.json.

    python3 -I hack/attack-report.py --records DIR --out FILE [options]

Inputs (all under the repository root unless an option says otherwise):
  --records DIR       JSON Lines files written by test/lib.sh at_case, test/attack/results.py, hack/attack-go.sh
                      and the release contracts run: {"id","where","result","job"} per line
  --cases FILE        the case registry (test/attack/cases.json)
  --lists FILE        the four outside lists (test/attack/lists.json)
  --advisories FILE   published GHSA IDs that each need a case (test/attack/advisories.json)
  --test-root DIR     root of the test files that the registry is checked against (default: repository root)
  --out FILE          output file (schema ambit.attack-results/v1)
  --version, --commit, --run-id, --run-url, --started, --finished, --runner
                      optional values for the file's ambit and run fields (defaults: environment, git, local)
  --not-run-approved REASON
                      the owner's written reason accepting not_run cases and items (empty: no approval; the
                      reason is written on every not_run case and item as ownerApprovedNotRun)
  --validate-registry
                      check the registry only (no records needed) and exit 0 when it is valid

Rules (design ap5 section 5):
  1. A case is fail if any of its records is fail, not_run if a check of its where list has no record (reason names
     the missing checks), else pass.
  2. An item is out_of_scope if lists.json gives a reason; else failed if any mapped case failed, not_run if any
     mapped case did not run or no mapped case is a cluster case, tested if every mapped case passed and at least
     one of them is a cluster case (tag, new or new+go; a Go-only case never makes an item tested).
  3. Registry errors stop the script with exit 1: an item with neither cases nor a reason; an out-of-scope item with
     cases; a case ID with no check in any test file; a case with a list item that does not exist; a published
     advisory without a case; a case ID tagged in a test file that is not in cases.json; a record for an unknown
     case or an unknown where.

Only the standard library; runs under python3 -I.
"""

import argparse
import datetime
import json
import os
import re
import shlex
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
LIST_NAMES = ("owasp-agentic", "owasp-mcp", "owasp-llm", "mitre-atlas")
OWASP_NAMES = ("owasp-agentic", "owasp-mcp", "owasp-llm")
CLUSTER_KINDS = ("tag", "new", "new+go")
CASE_ID_RE = re.compile(r"^AT-[A-Za-z0-9-]+$")
GHSA_RE = re.compile(r"^GHSA-[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}$")
AT_STRING_RE = re.compile(r"[\"'](AT-[A-Za-z0-9-]+)[\"']")


class RegistryError(Exception):
    pass


def fail(msg):
    raise RegistryError(msg)


def load_json(path, what):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except OSError as err:
        fail(f"cannot read {what} {path}: {err}")
    except ValueError as err:
        fail(f"{what} {path} is not valid JSON: {err}")


def read_text(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        return f.read()


def _at_check_of(message):
    """The check name that test/lib-attack.sh derives from a pass/fail message, or that a record names explicitly."""
    m = re.match(r"\s*([^ :]*)", message)
    c = m.group(1) if m else ""
    c = re.sub(r"[^A-Za-z0-9._/-]", "_", c)
    return c or "unknown"


def _shell_declarations(text):
    """[(case_id, check)] for at_case / at_case_where followed by its pass or fail line, or with an explicit check."""
    lines = text.splitlines()
    out = []
    for i, line in enumerate(lines):
        m = re.match(r"^[ \t]*(at_case_where|at_case)\b(.*)$", line)
        if not m:
            continue
        try:
            args = shlex.split(m.group(2), comments=True)
        except ValueError:
            continue
        if m.group(1) == "at_case_where":
            if not args:
                continue
            explicit, ids = args[0], args[1:]
        else:
            explicit, ids = None, args
        if not ids:
            continue
        check = explicit
        if check is None:
            for later in lines[i + 1:]:
                m2 = re.match(r"^[ \t]*(pass|fail)\b(.*)$", later)
                if not m2:
                    continue
                try:
                    args2 = shlex.split(m2.group(2), comments=True)
                except ValueError:
                    args2 = []
                if args2:
                    check = _at_check_of(args2[0])
                break
        if check is None:
            continue
        for cid in ids:
            if CASE_ID_RE.match(cid):
                out.append((cid, check))
    return out


def case_declares_check(text, path, case_id, check):
    """Whether text declares case_id at this check: a shell at_case / at_case_where with this check, or a Python record()."""
    if path.endswith(".py"):
        for m in re.finditer(r"record\(\s*\[([^\]]*)\]\s*,\s*[\"']([^\"']+)[\"']", text):
            ids = re.findall(r"[\"'](AT-[A-Za-z0-9-]+)[\"']", m.group(1))
            if case_id in ids and m.group(2) == check:
                return True
        return False
    return any(cid == case_id and declared == check for cid, declared in _shell_declarations(text))


def go_test_in_file(text, test_name):
    return re.search(r"(?m)^func " + re.escape(test_name) + r"\(", text) is not None


def scan_tagged_ids(test_root):
    """{case_id: [relative file, ...]} for every case ID tagged in a test file (at_case, at_case_where or Python literal)."""
    found = {}
    skip = {
        os.path.normpath("test/lib-attack_test.sh"),
    }
    scan_roots = [("test", (".sh",)), ("test/oauthtest", (".py",))]
    for sub, exts in scan_roots:
        base = os.path.join(test_root, sub)
        if not os.path.isdir(base):
            continue
        for dirpath, dirnames, filenames in os.walk(base):
            dirnames[:] = sorted(d for d in dirnames if d not in (".git", "node_modules"))
            for name in sorted(filenames):
                path = os.path.join(dirpath, name)
                rel = os.path.relpath(path, test_root).replace(os.sep, "/")
                if os.path.normpath(rel) in skip or rel.startswith("test/attack/"):
                    continue
                if not name.endswith(exts):
                    continue
                text = read_text(path)
                if name.endswith(".sh"):
                    ids = set()
                    for m in re.finditer(r"(?m)^[ \t]*(?:at_case_where|at_case)\b(?:[ \t]+([^\n#]*))?", text):
                        for tok in (m.group(1) or "").split():
                            if CASE_ID_RE.match(tok):
                                ids.add(tok)
                else:
                    ids = set(AT_STRING_RE.findall(text))
                for cid in sorted(ids):
                    found.setdefault(cid, []).append(rel)
    return found


def load_registry(cases_path, lists_path, advisories_path, test_root):
    cases_doc = load_json(cases_path, "cases registry")
    lists_doc = load_json(lists_path, "lists registry")
    adv_doc = load_json(advisories_path, "advisories list")

    cases = cases_doc.get("cases") if isinstance(cases_doc, dict) else None
    if not isinstance(cases, list) or not cases:
        fail(f"{cases_path} has no cases array")
    lists = lists_doc.get("lists") if isinstance(lists_doc, dict) else None
    if not isinstance(lists, dict):
        fail(f"{lists_path} has no lists object")
    for name in LIST_NAMES:
        if not isinstance(lists.get(name), dict) or not isinstance(lists[name].get("items"), list):
            fail(f"lists.json lacks list {name} with an items array")
    if isinstance(adv_doc, dict):
        advisories = adv_doc.get("advisories")
    else:
        advisories = adv_doc
    if not isinstance(advisories, list):
        fail(f"{advisories_path} has no advisories array")
    published = []
    for a in advisories:
        if not isinstance(a, str) or not GHSA_RE.match(a):
            fail(f"advisories list has a malformed GHSA ID {a!r}")
        if a in published:
            fail(f"advisories list names {a} twice")
        published.append(a)

    # items by list, and item id lookup for OWASP lists and ATLAS
    items_by_list = {}
    for name in LIST_NAMES:
        items = {}
        for it in lists[name]["items"]:
            if not isinstance(it, dict):
                fail(f"lists.json list {name} has a non-object item")
            iid = it.get("id")
            if not isinstance(iid, str) or not iid or iid in items:
                fail(f"lists.json list {name} has a missing or duplicate item ID {iid!r}")
            if not isinstance(it.get("title"), str) or not it["title"]:
                fail(f"item {name}/{iid} lacks a title")
            if it.get("reason"):
                if "in_reach" in it or "not_in_reach" in it:
                    fail(f"out-of-scope item {name}/{iid} also has in_reach or not_in_reach")
            elif not it.get("in_reach") or not it.get("not_in_reach"):
                fail(f"item {name}/{iid} has neither a reason nor in_reach and not_in_reach")
            items[iid] = it
        items_by_list[name] = items
    owasp_ids = set()
    for name in OWASP_NAMES:
        owasp_ids |= set(items_by_list[name])
    atlas_ids = set(items_by_list["mitre-atlas"])
    all_ids = owasp_ids | atlas_ids

    seen = set()
    by_id = {}
    for c in cases:
        if not isinstance(c, dict):
            fail("cases.json has a non-object case")
        cid = c.get("id")
        if not isinstance(cid, str) or not cid or cid in seen:
            fail(f"case ID missing or duplicate: {cid!r}")
        seen.add(cid)
        by_id[cid] = c
        for k in ("title", "lists", "atlas", "kind", "where", "advisories"):
            if k not in c:
                fail(f"case {cid} lacks {k}")
        if c.get("kind") not in ("tag", "new", "go", "new+go"):
            fail(f"case {cid} has an unknown kind {c.get('kind')!r}")
        if not isinstance(c.get("title"), str) or not c["title"]:
            fail(f"case {cid} has no title")
        for k in ("lists", "atlas", "where", "advisories"):
            if not isinstance(c.get(k), list):
                fail(f"case {cid} field {k} is not a list")
        if not c["where"]:
            fail(f"case {cid} has no where entries")
        for item in c["lists"]:
            if item not in owasp_ids:
                fail(f"case {cid} names a list item {item!r} that does not exist")
        for tech in c["atlas"]:
            if tech not in atlas_ids:
                fail(f"case {cid} names a list item {tech!r} that does not exist")
        for adv in c["advisories"]:
            if not isinstance(adv, str) or not GHSA_RE.match(adv):
                fail(f"case {cid} has a malformed advisory {adv!r}")
            if adv not in published:
                fail(f"case {cid} names advisory {adv} which is not in the published advisories list")
            if not (cid == "AT-" + adv or cid.startswith("AT-" + adv + "-")):
                fail(f"case {cid} names advisory {adv} but its ID is not AT-{adv}[-N]")
        if cid.startswith("AT-GHSA-") and not c["advisories"]:
            fail(f"case {cid} has a GHSA ID but no advisory")
        if not cid.startswith("AT-GHSA-") and c["advisories"]:
            fail(f"case {cid} has an advisory but no GHSA ID")

    # Every case ID has a real check in a test file, and every check in its where list is a real check or Go test.
    for cid, c in by_id.items():
        any_check = False
        for w in c["where"]:
            if not isinstance(w, str):
                fail(f"case {cid} has a malformed where entry {w!r}")
            if w.count("#") == 1 and ":" not in w:
                f, check = w.split("#", 1)
                if not f or not check:
                    fail(f"case {cid} has a malformed where entry {w!r}")
                path = os.path.join(test_root, f)
                if not os.path.isfile(path):
                    fail(f"case {cid} has no check in any test file: {w} (file does not exist)")
                if not case_declares_check(read_text(path), f, cid, check):
                    fail(f"case {cid} has no check in any test file: {f} has no at_case or record for {cid} at #{check}")
                any_check = True
            elif w.count(":") == 1 and "#" not in w:
                f, test = w.split(":", 1)
                if not f.endswith("_test.go") or not test.startswith("Test"):
                    fail(f"case {cid} has a malformed where entry {w!r}")
                path = os.path.join(test_root, f)
                if not os.path.isfile(path):
                    fail(f"case {cid} has no check in any test file: {w} (file does not exist)")
                if not go_test_in_file(read_text(path), test):
                    fail(f"case {cid} has no check in any test file: {test} is not declared in {f}")
                any_check = True
            else:
                fail(f"case {cid} has a malformed where entry {w!r}")
        if not any_check:
            fail(f"case {cid} has no check in any test file")

    # Every case ID tagged in a test file is in cases.json (the check in the other direction).
    tagged = scan_tagged_ids(test_root)
    for cid, files in sorted(tagged.items()):
        if cid not in by_id:
            fail(f"case ID {cid} is tagged in {files[0]} but is not in cases.json")

    # Every published advisory has a case.
    for adv in published:
        if not any(adv in c["advisories"] for c in by_id.values()):
            fail(f"published advisory {adv} has no case")

    # Every item has cases or a reason; an out-of-scope item has no cases.
    mapped_cases = {}
    for name in LIST_NAMES:
        field = "atlas" if name == "mitre-atlas" else "lists"
        for iid, it in items_by_list[name].items():
            mapped = [cid for cid, c in by_id.items() if iid in c[field]]
            mapped_cases[(name, iid)] = mapped
            if it.get("reason"):
                if mapped:
                    fail(f"out-of-scope item {name}/{iid} has cases: {', '.join(mapped)}")
            elif not mapped:
                fail(f"item {name}/{iid} has neither cases nor a reason")

    gaps = lists_doc.get("gaps") if isinstance(lists_doc, dict) else None
    if gaps is None:
        gaps = {}
    if not isinstance(gaps, dict):
        fail("lists.json gaps must be an object")
    return cases, lists_doc, by_id, items_by_list, mapped_cases, gaps, published


def read_records(records_dir, by_id):
    if not os.path.isdir(records_dir):
        fail(f"records directory {records_dir} does not exist")
    records = []
    for name in sorted(os.listdir(records_dir)):
        if not name.endswith(".jsonl"):
            continue
        path = os.path.join(records_dir, name)
        if not os.path.isfile(path):
            continue
        line_no = 0
        with open(path, encoding="utf-8") as f:
            for line in f:
                line_no += 1
                if not line.strip():
                    continue
                try:
                    rec = json.loads(line)
                except ValueError as err:
                    fail(f"{name}:{line_no} is not a JSON record: {err}")
                if not isinstance(rec, dict):
                    fail(f"{name}:{line_no} is not a JSON object")
                cid, where, result, job = rec.get("id"), rec.get("where"), rec.get("result"), rec.get("job")
                if not isinstance(cid, str) or not cid or cid not in by_id:
                    fail(f"{name}:{line_no} is a record for an unknown case ID {cid!r}")
                if not isinstance(where, str) or where not in by_id[cid]["where"]:
                    fail(f"{name}:{line_no}: record for case {cid} names where {where!r}, not in its where list")
                if result not in ("pass", "fail"):
                    fail(f"{name}:{line_no}: record for case {cid} has result {result!r} (want pass or fail)")
                if not isinstance(job, str) or not job:
                    fail(f"{name}:{line_no}: record for case {cid} has no job")
                records.append({"id": cid, "where": where, "result": result, "job": job})
    return records


def metadata(args, lists_doc):
    def env(name):
        return os.environ.get(name, "")

    version = args.version or env("AMBIT_VERSION") or "dev"
    # An explicit candidate commit wins; without one, use the checked-out commit before GITHUB_SHA (which is the
    # workflow dispatch revision, not necessarily the checked-out release candidate).
    commit = args.commit
    if not commit:
        try:
            commit = subprocess.run(["git", "-C", ROOT, "rev-parse", "HEAD"], capture_output=True, text=True, timeout=10).stdout.strip()
        except (OSError, subprocess.SubprocessError):
            commit = ""
    if not commit:
        commit = env("GITHUB_SHA")
    run_id = args.run_id or env("GITHUB_RUN_ID") or "local"
    run_url = args.run_url
    if not run_url and env("GITHUB_SERVER_URL") and env("GITHUB_REPOSITORY") and env("GITHUB_RUN_ID"):
        run_url = f"{env('GITHUB_SERVER_URL')}/{env('GITHUB_REPOSITORY')}/actions/runs/{env('GITHUB_RUN_ID')}"
    finished = args.finished or datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    started = args.started or env("GITHUB_RUN_STARTED") or finished
    runner = args.runner or ("GitHub-hosted ubuntu-latest, kind" if env("GITHUB_ACTIONS") else "local, kind")
    lists = {}
    for name in LIST_NAMES:
        src = lists_doc["lists"][name]
        entry = {"name": src["name"], "version": src["version"]}
        if src.get("date"):
            entry["date"] = src["date"]
        if src.get("commit"):
            entry["commit"] = src["commit"]
        entry["source"] = src["source"]
        lists[name] = entry
    return {
        "schema": "ambit.attack-results/v1",
        "ambit": {"version": version, "commit": commit},
        "run": {"id": run_id, "url": run_url, "started": started, "finished": finished, "runner": runner},
        "lists": lists,
    }


def build_report(args):
    cases, lists_doc, by_id, items_by_list, mapped_cases, gaps, _published = load_registry(
        args.cases, args.lists, args.advisories, args.test_root)
    records = read_records(args.records, by_id)
    by_case_where = {}
    for r in records:
        by_case_where.setdefault(r["id"], {}).setdefault(r["where"], []).append(r)

    case_out = []
    results = {}
    checks_out = {}
    for c in cases:
        cid = c["id"]
        recs_by_where = by_case_where.get(cid, {})
        checks = []
        missing = []
        any_fail = False
        for where in c["where"]:
            rs = recs_by_where.get(where)
            if not rs:
                missing.append(where)
                continue
            result = "fail" if any(r["result"] == "fail" for r in rs) else "pass"
            if result == "fail":
                any_fail = True
            jobs = sorted({r["job"] for r in rs})
            checks.append({"where": where, "result": result, "job": ",".join(jobs)})
        if any_fail:
            result = "fail"
        elif missing:
            result = "not_run"
        else:
            result = "pass"
        results[cid] = result
        checks_out[cid] = checks
        entry = {
            "id": cid,
            "title": c["title"],
            "lists": list(c["lists"]),
            "atlas": list(c["atlas"]),
            "kind": c["kind"],
            "checks": checks,
            "result": result,
            "advisories": list(c["advisories"]),
        }
        if result == "not_run":
            entry["reason"] = "no record for: " + ", ".join(missing)
            if args.not_run_approved:
                entry["ownerApprovedNotRun"] = args.not_run_approved
        case_out.append(entry)

    items_out = []
    summary = {}
    for name in LIST_NAMES:
        counts = {"tested": 0, "out_of_scope": 0, "failed": 0, "not_run": 0, "total": 0}
        for iid, it in items_by_list[name].items():
            counts["total"] += 1
            mapped = mapped_cases[(name, iid)]
            if it.get("reason"):
                status = "out_of_scope"
                entry = {"list": name, "id": iid, "title": it["title"], "status": status,
                         "cases": [], "reason": it["reason"]}
            else:
                mapped_results = [results[cid] for cid in mapped]
                cluster = any(by_id[cid]["kind"] in CLUSTER_KINDS for cid in mapped)
                if any(r == "fail" for r in mapped_results):
                    status = "failed"
                elif any(r == "not_run" for r in mapped_results):
                    status = "not_run"
                elif cluster:
                    status = "tested"
                else:
                    # Every mapped case passed, but only Go tests cover this item: it is never tested at the gateway.
                    status = "not_run"
                entry = {"list": name, "id": iid, "title": it["title"], "status": status,
                         "cases": list(mapped), "in_reach": it["in_reach"], "not_in_reach": it["not_in_reach"],
                         "gaps": list(gaps.get(name, {}).get(iid, []))}
                if status == "not_run" and args.not_run_approved:
                    entry["ownerApprovedNotRun"] = args.not_run_approved
            counts[status] += 1
            items_out.append(entry)
        summary[name] = counts

    report = metadata(args, lists_doc)
    report.update({
        "cases": case_out,
        "items": items_out,
        "summary": summary,
    })
    return report


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--records", default="")
    p.add_argument("--out", default="")
    p.add_argument("--cases", default=os.path.join(ROOT, "test", "attack", "cases.json"))
    p.add_argument("--lists", default=os.path.join(ROOT, "test", "attack", "lists.json"))
    p.add_argument("--advisories", default=os.path.join(ROOT, "test", "attack", "advisories.json"))
    p.add_argument("--test-root", default=ROOT)
    p.add_argument("--version", default="")
    p.add_argument("--commit", default="")
    p.add_argument("--run-id", default="")
    p.add_argument("--run-url", default="")
    p.add_argument("--started", default="")
    p.add_argument("--finished", default="")
    p.add_argument("--runner", default="")
    p.add_argument("--not-run-approved", default="")
    p.add_argument("--validate-registry", action="store_true")
    args = p.parse_args(argv)
    try:
        if args.validate_registry:
            cases, lists_doc, _by_id, _items_by_list, _mapped, _gaps, published = load_registry(
                args.cases, args.lists, args.advisories, args.test_root)
            print(f"attack-report: registry valid: {len(cases)} cases, {len(published)} published advisories, "
                  f"{sum(len(lists_doc['lists'][n]['items']) for n in LIST_NAMES)} list items")
            return 0
        if not args.records or not args.out:
            p.error("--records and --out are required unless --validate-registry is given")
        report = build_report(args)
    except RegistryError as err:
        print(f"attack-report: registry error: {err}", file=sys.stderr)
        return 1
    out_dir = os.path.dirname(os.path.abspath(args.out))
    os.makedirs(out_dir, exist_ok=True)
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2)
        f.write("\n")
    s = report["summary"]
    print(f"wrote {args.out}: agentic {s['owasp-agentic']['tested']}/{s['owasp-agentic']['total']}, "
          f"mcp {s['owasp-mcp']['tested']}/{s['owasp-mcp']['total']}, "
          f"llm {s['owasp-llm']['tested']}/{s['owasp-llm']['total']}, "
          f"atlas {s['mitre-atlas']['tested']} tested ({s['mitre-atlas']['out_of_scope']} out of scope)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
