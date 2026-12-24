#!/usr/bin/env python3
"""Write summary.json of the release run (release-proof.yml): pass or fail per suite, and the bench medians of both versions.

  proof-summary.py --dir ambit-proven --commit SHA --previous 0.8.3 --candidate 0.9.0 \
      --outcome contracts=success --outcome pod-security=success --outcome stress=success ... \
      --skipped attack="AP6 and AP7 are not merged" --bench-settings "RATES=10 50 RUNS=3 DURATION=40s WARMUP=10s"

The directory holds what the run collected:
  runner.json                    proof-runner.py
  bench/previous/runs.tsv        test/bench.sh OUT of the previous release   (case rate run p50 p95 p99 completed errors
                                 sender_lag_p50 sender_lag_p99 node_cpu_mean node_cpu_max; the last four are missing in older runs,
                                 and the cpu columns are "-" when no sample fell in the run)
  bench/candidate/runs.tsv       the same for the candidate
  suites/stress.json restarts.json rollback.json     test/stress.sh, restarts.sh, rollback.sh (field `pass`)
  suites/stress-compare.json     the pair of load limits (proof-load.py): test/stress.sh of the candidate and of the previous
  suites/stress-previous.json    release on one machine; shown under load_limit, never a check
  suites/pod-security.json       .github/scripts/pod-security.sh (the findings that no exception explains)
  attack-results.json            hack/attack-report.py (optional until AP6 and AP7 are merged)

--outcome NAME=VALUE is the outcome of the workflow step of a suite (success, failure, cancelled, skipped); a suite that
has a JSON file with a `pass` field also needs that field to be true. --rates, --runs and --bench-cases (default: the six cases of test/bench.sh) say which cells each version must have, with how many runs: a version
with a missing cell or fewer runs fails its bench suite. --skipped NAME=REASON records a suite that is a
placeholder (its package is not merged) and is not counted as a failure. The script exits 1 when any suite failed.
Only the standard library.
"""

from __future__ import annotations

import argparse
import collections
import json
import os
import statistics
import sys

LABEL = "measured on a GitHub-hosted runner"
SUITE_FILES = {
    "stress": "suites/stress.json",
    "restarts": "suites/restarts.json",
    "rollback": "suites/rollback.json",
    "pod-security": "suites/pod-security.json",
}


def read_json(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f), None
    except FileNotFoundError:
        return None, "no result file"
    except (OSError, ValueError) as err:
        return None, f"cannot read the result file: {err}"


def bench_medians(path):
    """{ "case@rate": {p50, p95, p99, runs, errors, ...} }: the median of the runs of each cell, from runs.tsv. A cell whose runs
    all have the sender lag also has lag_p50_ms and lag_p99_ms (the median of the runs), and one whose runs all have a CPU sample
    has node_cpu_mean_pct (the median of the means) and node_cpu_max_pct (the highest of the runs). A cell without them is shown
    by the report as "not recorded"."""
    cells = collections.defaultdict(list)
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                parts = line.split()
                if len(parts) not in (8, 10, 12):
                    continue
                case, rate, _run, p50, p95, p99, done, err = parts[:8]
                lag = (float(parts[8]), float(parts[9])) if len(parts) >= 10 else None
                cpu = (float(parts[10]), float(parts[11])) if len(parts) == 12 and "-" not in parts[10:] else None
                cells[(case, int(rate))].append((float(p50), float(p95), float(p99), int(done), int(err), lag, cpu))
    except (OSError, ValueError):
        return None
    out = {}
    for (case, rate), rows in sorted(cells.items()):
        out[f"{case}@{rate}"] = {
            "p50_ms": round(statistics.median(r[0] for r in rows), 2),
            "p95_ms": round(statistics.median(r[1] for r in rows), 2),
            "p99_ms": round(statistics.median(r[2] for r in rows), 2),
            "runs": len(rows),
            "errors": sum(r[4] for r in rows),
        }
        if all(r[5] for r in rows):
            out[f"{case}@{rate}"]["lag_p50_ms"] = round(statistics.median(r[5][0] for r in rows), 3)
            out[f"{case}@{rate}"]["lag_p99_ms"] = round(statistics.median(r[5][1] for r in rows), 3)
        if all(r[6] for r in rows):
            out[f"{case}@{rate}"]["node_cpu_mean_pct"] = round(statistics.median(r[6][0] for r in rows))
            out[f"{case}@{rate}"]["node_cpu_max_pct"] = round(max(r[6][1] for r in rows))
    return out or None


BENCH_CASES = "llm-direct llm-jwt llm-key mcp-direct mcp-mask mcp-compress"


def bench_problems(medians, cases, rates, runs):
    """The cells of test/bench.sh that a version must have (every case at every rate, RUNS runs each) and has not."""
    if not rates or not runs:
        return []
    got = medians or {}
    return [
        f"{case}@{rate} has {got.get(f'{case}@{rate}', {}).get('runs', 0)} of {runs} runs"
        for case in cases
        for rate in rates
        if got.get(f"{case}@{rate}", {}).get("runs", 0) != runs
    ]


def suite_from_file(name, directory, rel):
    doc, problem = read_json(os.path.join(directory, rel))
    if doc is None:
        return {"status": "fail", "reason": problem}
    if name == "pod-security":
        findings = [x for x in doc.get("findings", []) if not (isinstance(x, dict) and x.get("allowed") is True and x.get("reason"))]
        complete = isinstance(doc.get("coverage"), dict) and doc["coverage"].get("complete") is True
        if findings or not complete:
            return {"status": "fail", "reason": f"{len(findings)} finding(s) no exception explains" if complete else "the coverage is incomplete"}
        return {"status": "pass", "reason": ""}
    if doc.get("pass") is True:
        return {"status": "pass", "reason": ""}
    return {"status": "fail", "reason": str(doc.get("reason") or "pass is not true")}


def load_limit(directory, name, version):
    """One release of the pair of load limits (proof-load.py): the breaking point of each path and the processor it was
    measured on, or "not measured" and why. Information only: the suite "stress" judges the candidate. Never raises."""
    path = os.path.join(directory, "suites", name)
    missing = {"version": version, "status": "not measured"}
    if not os.path.exists(path):
        return {**missing, "reason": "no result file: the steps of this load limit did not run or did not end"}
    doc, _ = read_json(path)
    try:
        if "not_measured" in doc:
            return {**missing, "reason": str(doc["not_measured"])}
        points = {path_: p.get("breaking_point") or {} for path_, p in doc["paths"].items()}
        entry = {
            "version": version,
            "status": "measured",
            "cpu_model": str((doc.get("machine") or {}).get("cpu_model") or "processor not recorded"),
            "pass": doc.get("pass") is True,
            "paths": {path_: {k: b.get(k) for k in ("last_passed_rate", "first_failed_rate")} for path_, b in points.items()},
        }
        if not entry["pass"]:
            entry["reason"] = str(doc.get("reason") or "")
        return entry
    except (AttributeError, KeyError, TypeError):
        return {**missing, "reason": "the result file has an unexpected shape"}


def attack_status(directory, commit):
    """The attack results (hack/attack-report.py, schema ambit.attack-results/v1): no case or item may be failed; a
    not_run case or item needs the owner's written approval in the results file (ownerApprovedNotRun). The report must
    name the commit the summary is for; the per-list counts must add up; not_run counts stay in the summary, so the
    homepage line is not shown."""
    doc, problem = read_json(os.path.join(directory, "attack-results.json"))
    if doc is None:
        return {"status": "fail", "reason": problem}
    if doc.get("schema") != "ambit.attack-results/v1":
        return {"status": "fail", "reason": f"attack-results.json has schema {doc.get('schema')!r}, not 'ambit.attack-results/v1'"}
    ambit = doc.get("ambit")
    report_commit = ambit.get("commit") if isinstance(ambit, dict) else None
    if report_commit != commit:
        return {"status": "fail", "reason": f"attack-results.json is for commit {report_commit!r}, not {commit!r}"}
    cases = doc.get("cases")
    if not isinstance(cases, list) or not cases:
        return {"status": "fail", "reason": "attack-results.json has no cases"}
    failed, unapproved, approved = [], [], []
    for case in cases:
        if not isinstance(case, dict) or not isinstance(case.get("id"), str) or not case["id"] or case.get("result") not in ("pass", "fail", "not_run"):
            return {"status": "fail", "reason": "attack-results.json has a malformed case"}
        if case["result"] == "fail":
            failed.append(case["id"])
        elif case["result"] == "not_run":
            reason = case.get("ownerApprovedNotRun")
            (approved if isinstance(reason, str) and reason else unapproved).append(case["id"])
    items = doc.get("items")
    if not isinstance(items, list) or not items:
        return {"status": "fail", "reason": "attack-results.json has no items"}
    for item in items:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str) or not item["id"] or item.get("status") not in ("tested", "out_of_scope", "failed", "not_run"):
            return {"status": "fail", "reason": "attack-results.json has a malformed item"}
        if item["status"] == "failed":
            failed.append(item["id"])
        elif item["status"] == "not_run":
            reason = item.get("ownerApprovedNotRun")
            (approved if isinstance(reason, str) and reason else unapproved).append(item["id"])
    summary = doc.get("summary")
    if not isinstance(summary, dict) or not summary:
        return {"status": "fail", "reason": "attack-results.json has no summary"}
    by_status = {s: 0 for s in ("tested", "out_of_scope", "failed", "not_run")}
    for item in items:
        by_status[item["status"]] += 1
    summary_counts = {s: 0 for s in by_status}
    for name, counts in summary.items():
        if not isinstance(counts, dict) or any(not isinstance(counts.get(k), int) or isinstance(counts.get(k), bool)
                                               for k in ("tested", "out_of_scope", "failed", "not_run", "total")):
            return {"status": "fail", "reason": f"attack-results.json summary.{name} lacks tested, out_of_scope, failed, not_run and total"}
        if counts["total"] != counts["tested"] + counts["out_of_scope"] + counts["failed"] + counts["not_run"]:
            return {"status": "fail", "reason": f"attack-results.json summary.{name}: the counts do not add up to total"}
        for s in summary_counts:
            summary_counts[s] += counts[s]
        if counts["failed"]:
            failed.append(f"{name} (failed {counts['failed']})")
    if summary_counts != by_status:
        return {"status": "fail", "reason": f"attack-results.json summary counts {summary_counts} do not match its items {by_status}"}
    if failed:
        return {"status": "fail", "reason": "failed: " + ", ".join(failed)}
    if unapproved:
        return {"status": "fail", "reason": "not run without an owner-approved not_run reason: " + ", ".join(unapproved)}
    if approved:
        return {"status": "pass", "reason": "not run with the owner's approval: " + ", ".join(approved)}
    return {"status": "pass", "reason": ""}

def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--dir", required=True)
    parser.add_argument("--commit", default="")
    parser.add_argument("--previous", default="")
    parser.add_argument("--candidate", default="")
    parser.add_argument("--outcome", action="append", default=[])
    parser.add_argument("--skipped", action="append", default=[])
    parser.add_argument("--bench-settings", default="")
    parser.add_argument("--rates", default="")
    parser.add_argument("--runs", type=int, default=0)
    parser.add_argument("--bench-cases", default=BENCH_CASES)
    parser.add_argument("--out")
    args = parser.parse_args(argv)

    outcomes = dict(x.split("=", 1) for x in args.outcome)
    skipped = dict(x.split("=", 1) for x in args.skipped)
    suites = {}
    for name in ("contracts", "pod-security", "stress", "restarts", "rollback", "attack", "bench-previous", "bench-candidate"):
        if name in skipped:
            suites[name] = {"status": "skipped", "reason": skipped[name]}
            continue
        outcome = outcomes.get(name)
        if outcome != "success":
            suites[name] = {"status": "fail", "reason": f"the step ended with: {outcome or 'no result'}"}
            continue
        if name in SUITE_FILES:
            suites[name] = suite_from_file(name, args.dir, SUITE_FILES[name])
        elif name == "attack":
            suites[name] = attack_status(args.dir, args.commit)
        else:
            suites[name] = {"status": "pass", "reason": ""}

    bench = {"settings": args.bench_settings, "previous": None, "candidate": None, "delta_p50_ms": {}}
    for which in ("previous", "candidate"):
        bench[which] = bench_medians(os.path.join(args.dir, "bench", which, "runs.tsv"))
    for key in ("bench-previous", "bench-candidate"):
        which = key.split("-", 1)[1]
        if suites[key]["status"] != "pass":
            continue
        if bench[which] is None:
            suites[key] = {"status": "fail", "reason": "bench/%s/runs.tsv has no result" % which}
            continue
        missing = bench_problems(bench[which], args.bench_cases.split(), [int(r) for r in args.rates.split()], args.runs)
        if missing:
            suites[key] = {"status": "fail", "reason": "bench/%s/runs.tsv is incomplete: %s" % (which, "; ".join(missing[:6]))}
    if bench["previous"] and bench["candidate"]:
        for cell, new in sorted(bench["candidate"].items()):
            old = bench["previous"].get(cell)
            if old:
                bench["delta_p50_ms"][cell] = round(new["p50_ms"] - old["p50_ms"], 2)

    failed = sorted(name for name, s in suites.items() if s["status"] == "fail")
    summary = {
        "schema": "ambit.release-proof/v1",
        "label": LABEL,
        "commit": args.commit,
        "previous": args.previous,
        "candidate": args.candidate,
        "pass": not failed,
        "failed": failed,
        "suites": suites,
        "bench": bench,
        "load_limit": {"previous": load_limit(args.dir, "stress-previous.json", args.previous),
                       "candidate": load_limit(args.dir, "stress-compare.json", args.candidate)},
    }
    out = args.out or os.path.join(args.dir, "summary.json")
    os.makedirs(os.path.dirname(os.path.abspath(out)), exist_ok=True)
    with open(out, "w", encoding="utf-8") as f:
        json.dump(summary, f, indent=2, sort_keys=True)
        f.write("\n")
    for name in failed:
        print(f"proof-summary: {name} failed: {suites[name]['reason']}", file=sys.stderr)
    print(f"wrote {out}: {'pass' if not failed else 'FAIL ' + ', '.join(failed)}; {LABEL}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
