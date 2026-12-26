#!/usr/bin/env python3
"""Tests of the AP9 JSON writers, parsers and of the stop rule of the stress suite, with recorded inputs in test/ap9/."""
import copy
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
TOOL = os.path.join(ROOT, "test", "ap9_report.py")
FIX = os.path.join(ROOT, "test", "ap9")
sys.path.insert(0, os.path.join(ROOT, "test"))
import ap9_report  # noqa: E402

fails = 0
checks = 0


def check(cond, msg):
    global fails, checks
    checks += 1
    if not cond:
        fails += 1
        print("FAIL " + msg)


def run(*args):
    p = subprocess.run([sys.executable, TOOL, *args], capture_output=True, text=True)
    if p.returncode != 0:
        raise AssertionError(f"ap9_report.py {' '.join(args)} failed ({p.returncode}): {p.stderr}")
    return p.stdout.strip()


def run_raw(*args):
    return subprocess.run([sys.executable, TOOL, *args], capture_output=True, text=True)


def load(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def common(doc, suite):
    for k in ("suite", "pass", "reason", "previous", "candidate", "settings", "machine", "started", "finished"):
        check(k in doc, f"{suite}.json has top-level field {k}")
    check(doc["suite"] == suite, f"{suite}.json suite field")
    check(isinstance(doc["reason"], str), f"{suite}.json reason is a string")
    if not doc["pass"]:
        check(len(doc["reason"]) > 0 and "\n" not in doc["reason"], f"{suite}.json reason is one line when pass is false")


def test_stop_rule(tmp):
    check(run("stress-verdict", "--stats", f"{FIX}/load-pass.json") == "pass", "passing step gives pass")
    check(run("stress-verdict", "--stats", f"{FIX}/load-ok-boundary.json") == "pass", "1 % and 1000 ms exactly pass")
    out = run("stress-verdict", "--stats", f"{FIX}/load-fail-error.json")
    check(out.startswith("fail:") and "error rate 2.50% is over 1%" in out and "p99" not in out, f"error-rate step fails: {out}")
    out = run("stress-verdict", "--stats", f"{FIX}/load-fail-p99.json")
    check(out.startswith("fail:") and "p99 1500.0 ms is over 1000 ms" in out and "error rate" not in out, f"p99 step fails: {out}")
    out = run("stress-verdict", "--stats", f"{FIX}/load-fail-both.json")
    check(out.startswith("fail:") and "error rate 10.00%" in out and "p99 1200.0 ms" in out, f"both rules fail: {out}")
    # The sender could not sustain the requested rate: an invalid measurement (not a breaking point), retried by
    # the script; a sustained sender with the same thresholds passes.
    stats = load(f"{FIX}/load-pass.json")
    stats["sender"] = {"planned": 1000, "offered": 1000, "skipped": 400, "dispatched": 600, "achieved_rate": 60.0,
                       "max_lag_ms": 1500.0, "p99_lag_ms": 1200.0, "sustained": False}
    f = os.path.join(tmp, "load-sender-unsustained.json")
    with open(f, "w", encoding="utf-8") as fh:
        json.dump(stats, fh)
    out = run("stress-verdict", "--stats", f)
    check(out.startswith("invalid:") and "sender could not sustain" in out and not out.startswith("fail:"),
          f"unsustained sender is an invalid measurement: {out}")
    stats["sender"] = {"planned": 1000, "offered": 1000, "skipped": 0, "dispatched": 1000, "achieved_rate": 50.0,
                       "max_lag_ms": 10.0, "p99_lag_ms": 5.0, "sustained": True}
    with open(f, "w", encoding="utf-8") as fh:
        json.dump(stats, fh)
    check(run("stress-verdict", "--stats", f) == "pass", "sustained sender passes")
    del stats["sender"]
    with open(f, "w", encoding="utf-8") as fh:
        json.dump(stats, fh)
    out = run("stress-verdict", "--stats", f)
    check(out.startswith("invalid:") and "sender stats are missing" in out, f"missing sender stats are invalid: {out}")


def test_stress_writer(tmp):
    out = os.path.join(tmp, "stress.json")
    run("stress", "--manifest", f"{FIX}/stress-manifest.tsv", "--meta", f"{FIX}/meta-stress.json", "--out", out)
    d = load(out)
    common(d, "stress")
    check(d["pass"] is True and d["reason"] == "", "stress pass true")
    llm = d["paths"]["llm-key"]
    check(llm["last_passed_rate"] == 100 and llm["first_failed_rate"] == 200,
          f"llm-key breaking point: last {llm['last_passed_rate']}, first {llm['first_failed_rate']}")
    bp = llm["breaking_point"]
    check(bp["last_passed_rate"] == 100 and bp["first_failed_rate"] == 200, "llm-key breaking_point object")
    check(bp["limiting_pod"]["component"] == "gateway" and bp["limiting_pod"]["reason"] == "cpu"
          and bp["limiting_pod"]["pod"] == "ambit-agentgateway-a", f"llm-key limiter: {bp['limiting_pod']}")
    mcp = d["paths"]["mcp-mask"]
    check(mcp["last_passed_rate"] == 50 and mcp["first_failed_rate"] == 100, "mcp-mask breaking point")
    check(mcp["breaking_point"]["limiting_pod"]["component"] == "guard"
          and mcp["breaking_point"]["limiting_pod"]["reason"] == "memory", f"mcp-mask limiter: {mcp['breaking_point']['limiting_pod']}")
    check(len(mcp["steps"]) == 2 and mcp["steps"][1]["statuses"] == {"200": 975, "500": 25}, "status counts kept")
    check(llm["steps"][1]["passed"] is True and llm["steps"][1]["p99_ms"] == 1000.0, "boundary step recorded as passed")
    check(llm["steps"][2]["passed"] is False and any("p99" in r for r in llm["steps"][2]["fail_reasons"]), "failing step reason")
    check(d["rule"]["max_error_rate_pct"] == 1.0 and d["rule"]["max_p99_ms"] == 1000.0, "rule recorded")

    # A step whose sender did not sustain the rate is an invalid measurement: it is not passed, has no service
    # fail_reasons and no limiting pod, leaves the breaking point unknown and makes pass false.
    bad = load(f"{FIX}/load-pass.json")
    bad["offered"] = 700
    bad["sender"] = {"planned": 1000, "offered": 1000, "skipped": 300, "dispatched": 700, "achieved_rate": 35.0,
                     "max_lag_ms": 1200.0, "p99_lag_ms": 900.0, "sustained": False}
    badf = os.path.join(tmp, "load-sender-bad.json")
    with open(badf, "w", encoding="utf-8") as fh:
        json.dump(bad, fh)
    manifest = os.path.join(tmp, "stress-sender.tsv")
    with open(manifest, "w", encoding="utf-8") as f:
        f.write(f"llm-key\t50\t{badf}\t{FIX}/pods-ok.json\t20\t1\n")
        f.write(f"mcp-mask\t50\t{FIX}/load-fail-error.json\t{FIX}/pods-ok.json\t20\t1\n")
    out2 = os.path.join(tmp, "stress-sender.json")
    run("stress", "--manifest", manifest, "--meta", f"{FIX}/meta-stress.json", "--out", out2)
    d2 = load(out2)
    st = d2["paths"]["llm-key"]["steps"][0]
    check(st["passed"] is False and st["outcome"] == "invalid" and st["valid_measurement"] is False
          and st["fail_reasons"] == [] and any("sender could not sustain" in r for r in st["invalid_reasons"])
          and st["limiting_pod"] is None, f"unsustained sender step is invalid: {st}")
    check(d2["pass"] is False and "llm-key: measurement invalid at rate 50" in d2["reason"],
          f"invalid sender measurement fails the suite: {d2['reason']}")
    check(d2["paths"]["llm-key"]["last_passed_rate"] is None and d2["paths"]["llm-key"]["first_failed_rate"] is None
          and d2["paths"]["llm-key"]["measurement_valid"] is False
          and d2["paths"]["llm-key"]["breaking_point"]["known"] is False
          and d2["paths"]["llm-key"]["breaking_point"]["limiting_pod"] is None,
          "unsustained sender leaves the breaking point unknown")
    check(d2["paths"]["mcp-mask"]["first_failed_rate"] == 50 and d2["paths"]["mcp-mask"]["measurement_valid"] is True,
          "the other path still has its valid breaking point")

    # A rate retried after an invalid attempt: the invalid attempt stays in the steps, a later valid pass and fail
    # give a valid breaking point and the suite can pass when both paths have a valid failed step.
    manifest = os.path.join(tmp, "stress-retry.tsv")
    with open(manifest, "w", encoding="utf-8") as f:
        f.write(f"llm-key\t50\t{badf}\t{FIX}/pods-ok.json\t20\t1\n")
        f.write(f"llm-key\t50\t{FIX}/load-pass.json\t{FIX}/pods-ok.json\t20\t2\n")
        f.write(f"llm-key\t100\t{FIX}/load-fail-p99.json\t{FIX}/pods-fail-cpu.json\t20\t1\n")
        f.write(f"mcp-mask\t50\t{FIX}/load-fail-error.json\t{FIX}/pods-fail-memory.json\t20\t1\n")
    out2 = os.path.join(tmp, "stress-retry.json")
    run("stress", "--manifest", manifest, "--meta", f"{FIX}/meta-stress.json", "--out", out2)
    d2 = load(out2)
    llm = d2["paths"]["llm-key"]
    check(d2["pass"] is True and d2["reason"] == "", f"retry then valid failure passes: {d2['pass']} {d2['reason']}")
    check([x["outcome"] for x in llm["steps"]] == ["invalid", "passed", "failed"]
          and [x["attempt"] for x in llm["steps"]] == [1, 2, 1], f"attempts and outcomes kept: {llm['steps']}")
    check(llm["last_passed_rate"] == 50 and llm["first_failed_rate"] == 100 and llm["measurement_valid"] is True
          and llm["invalid_steps"] == 1 and llm["breaking_point"]["known"] is True,
          f"retried rate breaking point: {llm['breaking_point']}")

    # A sequence where all steps pass: pass is false ("no breaking point") and reason is one line.
    manifest = os.path.join(tmp, "stress-all-pass.tsv")
    with open(manifest, "w", encoding="utf-8") as f:
        f.write(f"llm-key\t50\t{FIX}/load-pass.json\t{FIX}/pods-ok.json\t20\n")
        f.write(f"llm-key\t100\t{FIX}/load-pass.json\t{FIX}/pods-ok.json\t20\n")
    out2 = os.path.join(tmp, "stress-allpass.json")
    run("stress", "--manifest", manifest, "--meta", f"{FIX}/meta-stress.json", "--out", out2)
    d2 = load(out2)
    common(d2, "stress")
    check(d2["pass"] is False and "passed every step up to rate 100" in d2["reason"], f"all-pass stress: {d2['pass']} {d2['reason']}")
    check(d2["paths"]["llm-key"]["first_failed_rate"] is None and d2["paths"]["llm-key"]["last_passed_rate"] == 100,
          "all-pass breaking point has no failed rate")

    # A step that fails at the first rate: last_passed_rate is null.
    manifest = os.path.join(tmp, "stress-first-fail.tsv")
    with open(manifest, "w", encoding="utf-8") as f:
        f.write(f"mcp-mask\t50\t{FIX}/load-fail-error.json\t{FIX}/pods-fail-oom.json\t20\n")
    out3 = os.path.join(tmp, "stress-firstfail.json")
    run("stress", "--manifest", manifest, "--meta", f"{FIX}/meta-stress.json", "--out", out3)
    d3 = load(out3)
    check(d3["paths"]["mcp-mask"]["last_passed_rate"] is None and d3["paths"]["mcp-mask"]["first_failed_rate"] == 50,
          "first step failure has last_passed_rate null")
    lim = d3["paths"]["mcp-mask"]["breaking_point"]["limiting_pod"]
    check(lim["component"] == "collector" and lim["reason"] == "oom_killed" and lim["restarts_delta"] == 2,
          f"OOMKilled pod wins as limiter: {lim}")


def test_pods_aggregate(tmp):
    top = os.path.join(tmp, "top.tsv")
    with open(top, "w", encoding="utf-8") as f:
        f.write("1700000000\tambit-agentgateway-a\t120m\t90Mi\n")
        f.write("1700000000\tambit-guard-a\t10m\t60Mi\n")
        f.write("1700000000\tambit-clickhouse-0\t80m\t200Mi\n")
        f.write("1700000000\tmock-llm-a\t5m\t20Mi\n")
        f.write("1700000015\tambit-agentgateway-a\t150m\t100Mi\n")
        f.write("1700000015\tambit-guard-a\t12m\t64Mi\n")
    out = os.path.join(tmp, "pods.json")
    run("pods-aggregate", "--top", top, "--pods-start", f"{FIX}/pods-start.json", "--pods-end", f"{FIX}/pods-end.json",
        "--started-at", "2026-12-16T00:00:00Z", "--ended-at", "2026-12-16T00:00:20Z", "--out", out)
    d = load(out)
    comps = d["components"]
    check(set(comps) == {"gateway", "guard", "collector", "clickhouse", "console", "controller"},
          f"six watched components: {sorted(comps)}")
    check("mock-llm-a" not in json.dumps(comps), "other pods are not watched")
    gw = comps["gateway"]["pods"]["ambit-agentgateway-a"]
    check(gw["cpu_millicores_max"] == 150.0 and gw["memory_bytes_max"] == 100 * 1024 * 1024
          and gw["memory_limit_bytes"] == 512 * 1024 * 1024, f"gateway stats: {gw}")
    guard = comps["guard"]["pods"]["ambit-guard-a"]
    check(guard["restarts_delta"] == 1 and guard["oom_killed_delta"] == 1, f"guard restart/OOM: {guard}")
    ch = comps["clickhouse"]["pods"]["ambit-clickhouse-0"]
    check(ch["cpu_millicores_max"] == 80.0 and ch["memory_limit_bytes"] == 2048 * 1024 * 1024, f"clickhouse stats: {ch}")


def test_restarts_writer(tmp):
    out = os.path.join(tmp, "restarts.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts.tsv", "--hashes", f"{FIX}/restarts-hashes.tsv",
        "--meta", f"{FIX}/meta-restarts.json", "--out", out)
    d = load(out)
    common(d, "restarts")
    # This fixture is an old report's raw input: its planned stop lost 1030 records, which the new rule fails, and
    # the new fields (ALLOW_DUPLICATES, audit-gap records, kill window, console records) are marked not measured.
    check(d["pass"] is False and "stop ambit-gateway lost 1030 audit records (a planned stop must lose none)" in d["reason"],
          f"old planned stop lost records fails under the new rule: {d['reason']}")
    check(d["allow_duplicates"] is None and "not measured" in d["duplicate_rule"]
          and "not measured" in d["stops"][0]["gap_problem"]
          and any("not measured" in x for x in d["not_measured"]),
          f"an old report without the new fields says not measured: {d.get('not_measured')}")
    q = d["quiet"]
    check(q["calls_sent"] == 200 and q["records_stored"] == 200 and q["records_distinct"] == 200
          and q["missing_records"] == 0 and q["duplicate_records"] == 0 and q["lost_records"] == 0
          and q["count_confirmed"] is True and q["passed"] is True, f"quiet run: {q}")
    check(d["totals"]["lost_records"] == 1030 and d["totals"]["duplicate_records"] == 20
          and d["totals"]["calls_sent"] == 2000, f"stop totals: {d['totals']}")
    s = d["stops"][0]
    check(s["calls_sent"] == 2000 and s["calls_skipped"] == 0 and s["dispatched_session_hashes"] == 2000
          and s["records_stored"] == 990 and s["records_distinct"] == 970
          and s["missing_records"] == 1030 and s["duplicate_records"] == 20 and s["duplicate_hashes"] == 20
          and s["lost_records"] == 1030 and s["extra_distinct_records"] == 0 and s["lost_answered_records"] == 1025
          and s["unrelated_session_rows"] == 0 and s["exporter_drained"] is True and s["metrics_errors"] == 0,
          f"stop counts: {s}")
    check(s["answered"] == 1995 and s["not_answered"] == 5, f"answered/not answered: {s['answered']} {s['not_answered']}")
    check(s["statuses"] == {"0": 5, "200": 1990, "502": 5}, f"status counts: {s['statuses']}")
    check(s["run_id_hash"] == "fedcba9876543210" and s["ready_after_seconds"] == 8.5, "run hash and ready time")
    check(s["by_path"]["llm-key"]["calls_sent"] == 1500 and s["by_path"]["mcp-mask"]["calls_sent"] == 500, "by path counts")
    note = d["explanations"]["console_shutdown_issue_394"]
    check("NOT MEASURED" in note and "#394" in note and "AmbitConsoleAuditSendFailed" in note
          and d["console_audit_loss_measured"] is False, "console loss is reported as not measured, #394 explained")

    # A missing record in the quiet run makes pass false.
    out2 = os.path.join(tmp, "restarts-bad.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts-bad.tsv", "--meta", f"{FIX}/meta-restarts.json", "--out", out2)
    d2 = load(out2)
    common(d2, "restarts")
    check(d2["pass"] is False and "quiet run is missing 1 of 200 audit records" in d2["reason"],
          f"a quiet run with a missing record is pass false: {d2['reason']}")

    # A duplicate record in the quiet run cannot hide the count: it is reported and pass false.
    out3 = os.path.join(tmp, "restarts-dup.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts-duplicate.tsv", "--meta", f"{FIX}/meta-restarts.json", "--out", out3)
    d3 = load(out3)
    check(d3["pass"] is False and "quiet run has 1 duplicate audit records" in d3["reason"]
          and d3["quiet"]["duplicate_records"] == 1 and d3["quiet"]["missing_records"] == 0,
          f"duplicate in quiet run: {d3['reason']}")

    # A query error is not a zero count: an unconfirmed count is reported and pass is false.
    out4 = os.path.join(tmp, "restarts-unconfirmed.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts-unconfirmed.tsv", "--meta", f"{FIX}/meta-restarts.json", "--out", out4)
    d4 = load(out4)
    common(d4, "restarts")
    check(d4["pass"] is False and "quiet: audit record count was not confirmed" in d4["reason"]
          and d4["quiet"]["count_confirmed"] is False and d4["quiet"]["incomplete_count"] is True
          and d4["quiet"]["query_errors"] == 3 and d4["quiet"]["metrics_errors"] == 2
          and d4["quiet"]["exporter_drained"] is False, f"unconfirmed count: {d4['quiet']}")

    # Unrelated session rows in the window are reported separately and never counted as our records; they cannot
    # hide a missing dispatched record.
    out4b = os.path.join(tmp, "restarts-unrelated.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts-unrelated.tsv", "--meta", f"{FIX}/meta-restarts.json", "--out", out4b)
    d4b = load(out4b)
    common(d4b, "restarts")
    check(d4b["pass"] is False and "quiet run is missing 1 of 200 audit records" in d4b["reason"]
          and d4b["quiet"]["unrelated_session_rows"] == 100 and d4b["quiet"]["records_distinct"] == 199
          and d4b["quiet"]["missing_records"] == 1
          and d4b["stops"][0]["unrelated_session_rows"] == 7, f"unrelated traffic is ignored, missing stays: {d4b['reason']}")

    # Skipped ticks are reported separately and are not calls_sent or missing audit records: sent is the dispatched
    # requests whose hashes are in the sessions files.
    sk = load(f"{FIX}/load-quiet-llm.json")
    sk["offered"] = 99
    sk["skipped"] = 1
    sk["sender"]["skipped"] = 1
    sk["sender"]["dispatched"] = 99
    sk_json = os.path.join(tmp, "quiet-llm-skipped.json")
    open(sk_json, "w", encoding="utf-8").write(json.dumps(sk))
    lines = open(f"{FIX}/load-quiet-llm.hashes", encoding="utf-8").read().splitlines()[:99]
    open(os.path.join(tmp, "quiet-llm-skipped.hashes"), "w", encoding="utf-8").write("\n".join(lines) + "\n")
    # the mcp stats and its hashes (100 requests)
    import shutil
    mcp_json = os.path.join(tmp, "quiet-mcp-ok.json")
    shutil.copy(f"{FIX}/load-quiet-mcp.json", mcp_json)
    shutil.copy(f"{FIX}/load-quiet-mcp.hashes", os.path.join(tmp, "quiet-mcp-ok.hashes"))
    stats_tsv = os.path.join(tmp, "restarts-skipped-stats.tsv")
    open(stats_tsv, "w", encoding="utf-8").write(
        f"quiet\tbase\tllm-key\t{sk_json}\nquiet\tbase\tmcp-mask\t{mcp_json}\n")
    counts_sk = os.path.join(tmp, "restarts-skipped-counts.tsv")
    open(counts_sk, "w", encoding="utf-8").write("quiet\t199\t199\t199\t0\t0\t0\ttrue\ttrue\t0\t0\n")
    out_sk = os.path.join(tmp, "restarts-skipped.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", stats_tsv,
        "--counts", counts_sk, "--meta", f"{FIX}/meta-restarts.json", "--out", out_sk)
    dsk = load(out_sk)
    check(dsk["quiet"]["calls_sent"] == 199 and dsk["quiet"]["calls_skipped"] == 1
          and dsk["quiet"]["dispatched_session_hashes"] == 199 and dsk["quiet"]["missing_records"] == 0
          and dsk["quiet"]["count_confirmed"] is True and dsk["quiet"]["passed"] is True,
          f"skipped ticks are not sent or missing records: {dsk['quiet']}")
    check(dsk["pass"] is False, f"no confirmed stop count fails the suite: {dsk['reason']}")

    # A pod that never became Ready is recorded as a stop error and pass false (not a setup exit).
    out5 = os.path.join(tmp, "restarts-error.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest-error.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts.tsv", "--meta", f"{FIX}/meta-restarts.json", "--out", out5)
    d5 = load(out5)
    common(d5, "restarts")
    check(d5["pass"] is False and "stop ambit-gateway: pod did not become Ready within 1s" in d5["reason"]
          and d5["stops"][0]["error"] == "pod did not become Ready within 1s"
          and d5["stops"][0]["ready_after_seconds"] is None, f"never Ready stop: {d5['reason']}")


def h16(i):
    return "%016x" % i


def restarts_case(tmp, name, *, method="delete-pod", target="gateway", stop_id=None, dispatched=2,
                  matched_rows=2, matched_distinct=2, confirmed=True, container_ended="",
                  times=None, results="default", matched_hashes="default", gaps="default",
                  console_sent=None, console_answered=None, console_stored=None, console_suppressed=0,
                  console_before=None, console_after=None, allow_duplicates="1", away_seconds="",
                  current=True, llm_statuses=None, mcp_statuses=None, llm_completed=None, mcp_completed=None,
                  empty_numbers_confirmed=False, omit_times=False, container_ready=""):
    """Build the raw inputs of a two-window run (one quiet run and one stop) in tmp/name. Current-format reports
    carry format_version 2 and complete measurements by default (both paths, dispatch times and results, matched
    hashes, audit-gap result); pass None for individual measurements to test that a missing one fails. gaps=[] /
    matched_hashes=[] mean the query ran and found none; None means no result was recorded (not measured)."""
    sid = stop_id or ("container-" + target if method == "crictl-kill" else target)
    d = os.path.join(tmp, name)
    os.makedirs(d, exist_ok=True)
    ws, we = "2026-12-23 10:00:00.000000", "2026-12-23 10:00:40.000000"

    def value_for(spec, hashes, default):
        if spec == "default":
            return {h: default for h in hashes}
        if isinstance(spec, dict):
            return {h: spec.get(h, default) for h in hashes}
        if isinstance(spec, (list, tuple)):
            return {h: spec[i] if i < len(spec) else default for i, h in enumerate(hashes)}
        return {h: spec for h in hashes}

    def stats_file(tag, path, hashes, ts, res, statuses=None, completed=None):
        n = len(hashes)
        pj = os.path.join(d, "%s-%s.json" % (tag, path))
        st = {"offered": n, "skipped": 0, "completed": n if completed is None else completed,
              "errors": 0 if completed is None else max(0, n - completed), "p50_ms": 5.0, "p95_ms": 6.0,
              "p99_ms": 7.0, "statuses": statuses if statuses is not None else ({"200": n} if n else {}),
              "sender": {"planned": n, "offered": n, "skipped": 0, "dispatched": n, "achieved_rate": 1,
                         "max_lag_ms": 1, "p99_lag_ms": 1, "sustained": True}}
        with open(pj, "w", encoding="utf-8") as f:
            json.dump(st, f)
        with open(os.path.join(d, "%s-%s.hashes" % (tag, path)), "w", encoding="utf-8") as f:
            for hsh in hashes:
                parts = [hsh]
                t = ts.get(hsh)
                r = res.get(hsh) if res is not None else None
                if t is not None:
                    parts.append(t)
                    if r is not None:
                        parts.append(str(r))
                elif r is not None and not omit_times:
                    parts.append("")
                    parts.append(str(r))
                f.write("\t".join(x for x in parts if x != "") + "\n")
        return pj

    # Quiet run: one request on each path.
    qh_llm, qh_mcp = h16(2001), h16(2002)
    qtimes = {qh_llm: "2026-12-23T09:59:05.000Z", qh_mcp: "2026-12-23T09:59:06.000Z"}
    if omit_times:
        qtimes = {}
    qres = value_for(results, [qh_llm, qh_mcp], 200) if results is not None else None
    quiet_llm = stats_file("quiet", "llm", [qh_llm], qtimes, qres)
    quiet_mcp = stats_file("quiet", "mcp", [qh_mcp], qtimes, qres)

    stop_hashes = [h16(i + 1) for i in range(dispatched)]
    stop_times_map = value_for(times if times is not None else "default", stop_hashes, "2026-12-23T10:00:05.000Z")
    if omit_times:
        stop_times_map = {h: None for h in stop_hashes}
    stop_res_map = value_for(results, stop_hashes, 200) if results is not None else None
    llm_n = max(1, dispatched // 2)
    if dispatched < 2:
        raise AssertionError("restarts_case needs at least 2 dispatched requests so both paths have a call")
    llm_hashes = stop_hashes[:llm_n]
    mcp_hashes = stop_hashes[llm_n:]
    stop_llm = stats_file("stop", "llm", llm_hashes, stop_times_map, stop_res_map,
                          llm_statuses, llm_completed)
    stop_mcp = stats_file("stop", "mcp", mcp_hashes, stop_times_map, stop_res_map,
                          mcp_statuses, mcp_completed)
    stats = os.path.join(d, "stats.tsv")
    with open(stats, "w", encoding="utf-8") as f:
        f.write("quiet\tbase\tllm-key\t%s\n" % quiet_llm)
        f.write("quiet\tbase\tmcp-mask\t%s\n" % quiet_mcp)
        f.write("%s\tduring\tllm-key\t%s\n" % (sid, stop_llm))
        f.write("%s\tduring\tmcp-mask\t%s\n" % (sid, stop_mcp))
    counts = os.path.join(d, "counts.tsv")
    dup_rows = max(0, matched_rows - matched_distinct) if confirmed else ""
    dup_hashes = (1 if matched_rows > matched_distinct else 0) if confirmed else ""
    with open(counts, "w", encoding="utf-8") as f:
        f.write("quiet\t2\t2\t2\t0\t0\t0\ttrue\ttrue\t0\t0\n")
        if confirmed:
            f.write("%s\t%d\t%d\t%d\t%s\t%s\t0\ttrue\ttrue\t0\t0\n" % (
                sid, dispatched, matched_rows, matched_distinct, dup_rows, dup_hashes))
        elif empty_numbers_confirmed:
            f.write("%s\t%d\t\t\t\t\t\ttrue\ttrue\t0\t0\n" % (sid, dispatched))
        else:
            f.write("%s\t%d\t\t\t\t\t\tfalse\tfalse\t0\t0\n" % (sid, dispatched))
    manifest = os.path.join(d, "manifest.tsv")
    c_sent = c_ans = c_before = c_after = ""
    if console_answered is not None:
        c_sent = str(console_sent if console_sent is not None else console_answered)
        c_ans = str(console_answered)
        if console_answered > 0:
            c_before = str(console_before if console_before is not None else max(1, console_answered // 2))
            c_after = str(console_after if console_after is not None else console_answered - int(c_before))
        else:
            c_before = str(console_before if console_before is not None else 0)
            c_after = str(console_after if console_after is not None else 0)
    elif console_before is not None or console_after is not None:
        c_before = str(console_before or 0)
        c_after = str(console_after or 0)
    with open(manifest, "w", encoding="utf-8") as f:
        f.write("\t".join(["quiet", "quiet", "none", "", "quietrun", "", "", "",
                           "2026-12-23 09:59:00.000000", "2026-12-23 09:59:10.000000", "", "", "", "", "", "", ""]) + "\n")
        f.write("\t".join([sid, "stop", method, target, "stoprun", "2026-12-23T10:00:15Z", "3.0", "pod", ws, we,
                           "", container_ended, away_seconds, c_sent, c_ans, c_before, c_after, container_ready]) + "\n")
    meta = load(f"{FIX}/meta-restarts.json")
    meta["settings"] = {"recorded": True}
    if current:
        meta["settings"]["format_version"] = 2
    if allow_duplicates is not None:
        meta["settings"]["allow_duplicates"] = allow_duplicates
    meta_path = os.path.join(d, "meta.json")
    with open(meta_path, "w", encoding="utf-8") as f:
        json.dump(meta, f)
    args = ["restarts", "--manifest", manifest, "--stats", stats, "--counts", counts, "--meta", meta_path]

    # Matched hashes: quiet always needs its two hashes in a current report; the stop needs its matched hashes.
    if current or matched_hashes is not None:
        mp = os.path.join(d, "matched.tsv")
        with open(mp, "w", encoding="utf-8") as f:
            f.write("quiet\tok\n")
            for hsh in (qh_llm, qh_mcp):
                f.write("quiet\thash\t%s\n" % hsh)
            if matched_hashes is None:
                pass
            elif matched_hashes == "default":
                mh = stop_hashes[:matched_distinct]
                f.write("%s\tok\n" % sid)
                for hsh in mh:
                    f.write("%s\thash\t%s\n" % (sid, hsh))
            elif isinstance(matched_hashes, str):
                f.write("%s\terror\t%s\n" % (sid, matched_hashes))
            else:
                if isinstance(matched_hashes, dict):
                    mh = [h for h, ok in matched_hashes.items() if ok]
                else:
                    mh = list(matched_hashes)
                f.write("%s\tok\n" % sid)
                for hsh in mh:
                    f.write("%s\thash\t%s\n" % (sid, hsh))
        args += ["--matched", mp]
    # Audit-gap records: quiet ok; stop ok with rows (or error). None means no gap result (not measured).
    if gaps is not None:
        gp = os.path.join(d, "gaps.tsv")
        with open(gp, "w", encoding="utf-8") as f:
            f.write("quiet\tok\n")
            if isinstance(gaps, str):
                f.write("%s\terror\t%s\n" % (sid, gaps))
            else:
                f.write("%s\tok\n" % sid)
                rows = [] if gaps == "default" else gaps
                for i, g in enumerate(rows):
                    if isinstance(g, dict):
                        gid, part, reason, gf, gt = (g.get("id", "gap-%d" % i), g.get("part"), g.get("reason"),
                                                     g.get("from"), g.get("to"))
                    else:
                        gid, part, reason, gf, gt = g
                    f.write("%s\tgap\t%s\t%s\t%s\t%s\t%s\t2026-12-23 10:00:10.000000\n" % (sid, gid, part, reason, gf, gt))
        args += ["--gaps", gp]
    if console_answered is not None:
        cp = os.path.join(d, "console.tsv")
        with open(cp, "w", encoding="utf-8") as f:
            if console_stored is not None and console_stored < 0:
                f.write("%s\terror\tthe console record query failed\n" % sid)
            else:
                stored = console_answered if console_stored is None else console_stored
                f.write("%s\tok\t%d\t%d\n" % (sid, stored, console_suppressed))
        args += ["--console", cp]
    out = os.path.join(d, "restarts.json")
    args += ["--out", out]
    run(*args)
    return load(out), os.path.join(d, "restarts.json")


def test_restarts_rules(tmp):
    # Rule 1: a planned stop must lose 0 records (pass and fail), and an unconfirmed count fails.
    d, _ = restarts_case(tmp, "planned-pass", dispatched=2, matched_rows=2, matched_distinct=2, gaps=[])
    check(d["pass"] is True and d["reason"] == "" and d["stops"][0]["planned"] is True
          and d["stops"][0]["lost_records"] == 0 and d["stops"][0]["gap_ok"] is True,
          f"planned stop with 0 lost records passes: {d['reason']}")
    d, _ = restarts_case(tmp, "planned-lost", dispatched=2, matched_rows=1, matched_distinct=1, gaps=[])
    check(d["pass"] is False and "stop gateway lost 1 audit records (a planned stop must lose none)" in d["reason"]
          and d["totals"]["planned_lost_records"] == 1, f"planned stop with a lost record fails: {d['reason']}")
    d, _ = restarts_case(tmp, "planned-unconfirmed", confirmed=False, gaps=[])
    check(d["pass"] is False and "gateway: audit record count was not confirmed" in d["reason"]
          and d["stops"][0]["count_confirmed"] is False and d["stops"][0]["incomplete_count"] is True,
          f"planned stop with an unconfirmed count fails: {d['reason']}")
    # Point 16: a confirmed count with empty numbers is not a number; it fails as unconfirmed.
    d, _ = restarts_case(tmp, "empty-numbers", confirmed=False, empty_numbers_confirmed=True, gaps=[])
    check(d["pass"] is False and "audit record count was not confirmed" in d["reason"]
          and d["stops"][0]["count_confirmed"] is False,
          f"a confirmed count with no numbers fails: {d['reason']} {d['stops'][0].get('count_error')}")

    # Rule 2: duplicates in a planned stop with both settings (ALLOW_DUPLICATES=1 allows, 0 fails), recorded in JSON.
    d, _ = restarts_case(tmp, "dup-allowed", dispatched=2, matched_rows=3, matched_distinct=2,
                         allow_duplicates="1", gaps=[])
    s = d["stops"][0]
    check(d["pass"] is True and s["duplicate_records"] == 1 and s["duplicate_ok"] is True
          and d["allow_duplicates"] is True and "ALLOW_DUPLICATES=1" in d["duplicate_rule"],
          f"duplicate allowed with ALLOW_DUPLICATES=1: {d['reason']}")
    d, _ = restarts_case(tmp, "dup-fail", dispatched=2, matched_rows=3, matched_distinct=2,
                         allow_duplicates="0", gaps=[])
    s = d["stops"][0]
    check(d["pass"] is False and s["duplicate_records"] == 1 and s["duplicate_ok"] is False
          and "gateway stored 1 duplicate audit records with ALLOW_DUPLICATES=0" in d["reason"]
          and d["allow_duplicates"] is False and "ALLOW_DUPLICATES=0" in d["duplicate_rule"],
          f"duplicate fails with ALLOW_DUPLICATES=0: {d['reason']}")

    # Point 3: a request that got no HTTP answer (result 0) is not a lost record; a result 200 is.
    d, _ = restarts_case(tmp, "not-connected", dispatched=2, matched_rows=1, matched_distinct=1,
                         matched_hashes=[h16(1)], results={h16(1): 200, h16(2): 0}, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is True and s["not_connected_requests"] == 1 and s["not_connected_without_record"] == 1
          and s["lost_records"] == 0 and s["missing_records"] == 1,
          f"a request with no connection is not a lost record: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "not-connected-200", dispatched=2, matched_rows=1, matched_distinct=1,
                         matched_hashes=[h16(1)], results={h16(1): 200, h16(2): 200}, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is False and s["lost_records"] == 1 and "stop gateway lost 1 audit records" in d["reason"],
          f"a missing record with HTTP 200 is still lost: {d['reason']} {s}")
    # H1: a request written with no HTTP answer (result -1) without a record counts as lost in its own column; a
    # planned stop fails on it. Only result 0 (nothing written) is not a lost record.
    d, _ = restarts_case(tmp, "unanswered-lost", dispatched=2, matched_rows=1, matched_distinct=1,
                         matched_hashes=[h16(1)], results={h16(1): 200, h16(2): -1}, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is False and s["unanswered_requests"] == 1 and s["unanswered_without_record"] == 1
          and s["not_connected_requests"] == 0 and s["not_connected_without_record"] == 0
          and s["lost_records"] == 1 and "stop gateway lost 1 audit records" in d["reason"],
          f"a result -1 request without a record is lost: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "unanswered-vs-not-connected", dispatched=4, matched_rows=1, matched_distinct=1,
                         matched_hashes=[h16(1)],
                         results={h16(1): 200, h16(2): 200, h16(3): -1, h16(4): 0}, gaps=[])
    s = d["stops"][0]
    check(s["unanswered_requests"] == 1 and s["unanswered_without_record"] == 1
          and s["not_connected_requests"] == 1 and s["not_connected_without_record"] == 1
          and s["lost_records"] == 2 and s["lost_answered_records"] == 1
          and d["totals"]["unanswered_without_record"] == 1,
          f"lost answered records are counted by hash: {s}")
    # A result -1 request lost in a kill lies inside the kill window like every other lost record.
    end = "2026-12-23T10:00:10.000Z"
    gap_ok = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
               "from": "2026-12-23T10:00:08Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "kill-unanswered-in", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         results={h16(1): 200, h16(2): -1},
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:08.100Z"},
                         gaps=gap_ok)
    s = d["stops"][0]
    check(d["pass"] is True and s["unanswered_without_record"] == 1 and s["lost_records"] == 1
          and s["kill_recency_measured"] is True and s["lost_records_within_kill_window"] == 1,
          f"result -1 lost inside the kill window passes: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "kill-unanswered-out", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         results={h16(1): 200, h16(2): -1},
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:06.000Z"},
                         gaps=gap_ok)
    s = d["stops"][0]
    check(d["pass"] is False and s["unanswered_without_record"] == 1
          and s["lost_records_outside_kill_window"] == 1
          and "more than 2 s before the container ended" in d["reason"],
          f"result -1 lost outside the kill window fails: {d['reason']} {s}")

    # Rule 3 / point 2: kill window with 1 s tolerance on both sides for whole-second finishedAt.
    end = "2026-12-23T10:00:10.000Z"
    gap_ok = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
               "from": "2026-12-23T10:00:08Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "kill-19", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:08.100Z"},
                         gaps=gap_ok)
    s = d["stops"][0]
    check(d["pass"] is True and s["planned"] is False and s["kill_recency_measured"] is True
          and s["kill_recency_ok"] is True and s["lost_records_within_kill_window"] == 1
          and s["lost_records_outside_kill_window"] == 0 and s["gap_ok"] is True
          and s["gap_covers_lost_records"] is True and s["container_ended"] == end,
          f"lost record 1.9 s before the kill passes: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "kill-104", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:10.400Z"},
                         gaps=gap_ok)
    s = d["stops"][0]
    check(d["pass"] is True and s["kill_recency_ok"] is True and s["lost_records_within_kill_window"] == 1,
          f"lost record 0.4 s after finishedAt passes with the 1 s tolerance: {d['reason']} {s}")
    gap_wide = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
                 "from": "2026-12-23T10:00:07Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "kill-21", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:07.900Z"},
                         gaps=gap_wide)
    s = d["stops"][0]
    check(d["pass"] is True and s["kill_recency_ok"] is True, f"lost record 2.1 s before passes with tolerance: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "kill-31", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:06.900Z"},
                         gaps=gap_ok)
    s = d["stops"][0]
    check(d["pass"] is False and s["kill_recency_measured"] is True and s["kill_recency_ok"] is False
          and s["lost_records_outside_kill_window"] == 1
          and "more than 2 s before the container ended" in d["reason"],
          f"lost record 3.1 s before the kill fails: {d['reason']} {s}")

    # Rule 3 / point 7: the audit-gap record must cover every lost record and have a valid range near the end.
    gap_miss = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
                 "from": "2026-12-23T10:00:08Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "gap-miss", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:07.500Z"},
                         gaps=gap_miss)
    s = d["stops"][0]
    check(d["pass"] is False and s["gap_ok"] is False and s["gap_covers_lost_records"] is False
          and s["gap_uncovered_lost_records"] == 1 and "does not cover 1 lost record(s)" in d["reason"],
          f"an audit-gap record that misses a lost record fails: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "kill-no-gap", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:08.100Z"},
                         gaps=[])
    check(d["pass"] is False and "a kill stop gave 0 audit-gap record(s), want exactly 1 for part 'gateway'"
          in d["reason"], f"a kill without an audit-gap record fails: {d['reason']}")
    reversed_gap = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
                     "from": "2026-12-23T10:00:10Z", "to": "2026-12-23T10:00:08Z"}]
    d, _ = restarts_case(tmp, "gap-reversed", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=2, matched_distinct=2, gaps=reversed_gap)
    s = d["stops"][0]
    check(d["pass"] is False and s["gap_ok"] is False and s["gap_range_ok"] is False,
          f"a reversed audit-gap range fails even with 0 lost records: {d['reason']} {s}")
    far_gap = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
                "from": "2026-12-23T10:00:05Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "gap-far", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=2, matched_distinct=2, gaps=far_gap)
    s = d["stops"][0]
    check(d["pass"] is False and s["gap_ok"] is False and s["gap_range_ok"] is False,
          f"an audit-gap range far from the expected start fails: {d['reason']} {s}")

    # The console starts a record 3 s before the end (internal/console, gapBefore); 1 s tolerance on both sides.
    for name, start, ok in (("gap-3s", "07", True), ("gap-4s", "06", True), ("gap-2s", "08", True),
                            ("gap-5s", "05", False), ("gap-1s", "09", False)):
        rec = [{"id": "gap-1", "part": "gateway", "reason": "unclean-stop",
                "from": f"2026-12-23T10:00:{start}Z", "to": "2026-12-23T10:00:10Z"}]
        d, _ = restarts_case(tmp, name, method="crictl-kill", target="gateway", container_ended=end,
                             dispatched=2, matched_rows=2, matched_distinct=2, gaps=rec)
        s = d["stops"][0]
        check(s["gap_range_ok"] is ok, f"a record from 10:00:{start} for an end at 10:00:10: range_ok {ok}: {d['reason']}")

    # A killed collector: what is sent before its replacement is ready is lost too. Allowed up to the measured ready
    # time only, and the record must cover it. The window before the end stays as it is.
    ready = "2026-12-23 10:00:13.500000"
    for name, lost, to, rdy, target, want in (
            ("coll-after-ready", "13.090", "14", ready, "collector", None),
            ("coll-late-call", "13.900", "14", ready, "collector", "outside the kill window"),
            ("coll-uncovered", "12.100", "10", ready, "collector", "does not cover 1 lost record(s)"),
            ("coll-to-limit", "13.090", "16", ready, "collector", None),
            ("coll-to-far", "13.090", "18", ready, "collector", "which is not within"),
            ("coll-before", "06.900", "14", ready, "collector", "more than 2 s before the container ended"),
            ("coll-no-ready", "13.090", "14", "", "collector", "outside the kill window"),
            ("gw-after-ready", "13.090", "10", ready, "gateway", "outside the kill window")):
        rec = [{"id": "gap-1", "part": target, "reason": "unclean-stop",
                "from": "2026-12-23T10:00:07Z", "to": f"2026-12-23T10:00:{to}Z"}]
        d, _ = restarts_case(tmp, name, method="crictl-kill", target=target, container_ended=end, container_ready=rdy,
                             dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                             times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): f"2026-12-23T10:00:{lost}Z"}, gaps=rec)
        check(d["pass"] is (want is None) and (want is None or want in d["reason"])
              and d["stops"][0]["container_ready"] == (rdy or None),
              f"{name}: lost at 10:00:{lost}, record to 10:00:{to}: want {want!r}: {d['reason']}")

    # Rule 3: two audit-gap records for one kill stop fail.
    two = [gap_ok[0], {"id": "gap-2", "part": "gateway", "reason": "unclean-stop",
                       "from": "2026-12-23T10:00:08Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "two-gaps", method="crictl-kill", target="gateway", container_ended=end,
                         dispatched=2, matched_rows=1, matched_distinct=1, matched_hashes=[h16(1)],
                         times={h16(1): "2026-12-23T10:00:05.000Z", h16(2): "2026-12-23T10:00:08.100Z"},
                         gaps=two)
    s = d["stops"][0]
    check(d["pass"] is False and s["gap_ok"] is False and s["gap_records_count"] == 2
          and "gave 2 audit-gap record(s), want exactly 1" in d["reason"],
          f"two audit-gap records fail: {d['reason']} {s}")

    # Rule 3/1: an audit-gap record at a planned stop fails, except store-away at collector+clickhouse (point 9).
    d, _ = restarts_case(tmp, "planned-gap", dispatched=2, matched_rows=2, matched_distinct=2, gaps=gap_ok)
    s = d["stops"][0]
    check(d["pass"] is False and s["gap_ok"] is False and s["gap_expected"] is False
          and "a planned stop gave 1 audit-gap record(s) (gateway/unclean-stop)" in d["reason"],
          f"an audit-gap record at a planned stop fails: {d['reason']} {s}")
    store_away = [{"id": "gap-sa", "part": "collector", "reason": "store-away",
                   "from": "2026-12-23T10:00:09Z", "to": "2026-12-23T10:00:10Z"}]
    d, _ = restarts_case(tmp, "co-store-away", method="rollout", target="collector+clickhouse",
                         stop_id="collector+clickhouse", dispatched=2, matched_rows=2, matched_distinct=2,
                         gaps=store_away)
    s = d["stops"][0]
    check(d["pass"] is True and s["gap_ok"] is True and s["store_away_gap_records"] == 1
          and d["totals"]["store_away_gap_records"] == 1,
          f"store-away at collector+clickhouse is allowed and counted: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "co-store-away-lost", method="rollout", target="collector+clickhouse",
                         stop_id="collector+clickhouse", dispatched=2, matched_rows=1, matched_distinct=1,
                         gaps=store_away)
    check(d["pass"] is False and "stop collector+clickhouse lost 1 audit records" in d["reason"],
          f"store-away does not allow a lost record at collector+clickhouse: {d['reason']}")
    d, _ = restarts_case(tmp, "co-other-gap", method="rollout", target="collector+clickhouse",
                         stop_id="collector+clickhouse", dispatched=2, matched_rows=2, matched_distinct=2,
                         gaps=gap_ok)
    check(d["pass"] is False and "collector+clickhouse" in d["reason"] and "gateway/unclean-stop" in d["reason"],
          f"another gap reason at collector+clickhouse fails: {d['reason']}")
    d, _ = restarts_case(tmp, "gw-store-away", dispatched=2, matched_rows=2, matched_distinct=2, gaps=store_away)
    check(d["pass"] is False and "a planned stop gave 1 audit-gap record(s) (collector/store-away)" in d["reason"],
          f"store-away at another planned stop fails: {d['reason']}")

    # Rule 5 / point 5: console stop needs answered requests before and after the stop, else not measured and fail.
    d, _ = restarts_case(tmp, "console-ok", target="console", dispatched=2, matched_rows=2, matched_distinct=2,
                         console_answered=5, console_stored=5, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is True and s["console_measured"] is True and s["console_records_lost"] == 0
          and s["console_records_stored"] == 5 and s["console_actions_before_answered"] == 2
          and s["console_actions_after_answered"] == 3 and d["console_audit_loss_measured"] is True
          and "MEASURED" in d["explanations"]["console_shutdown_issue_394"],
          f"console stop with all records passes: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "console-lost", target="console", dispatched=2, matched_rows=2, matched_distinct=2,
                         console_answered=5, console_stored=4, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is False and s["console_measured"] is True and s["console_records_lost"] == 1
          and "lost 1 console audit record(s)" in d["reason"],
          f"a lost console record fails and is said: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "console-no-before", target="console", dispatched=2, matched_rows=2,
                         matched_distinct=2, console_answered=5, console_stored=5, console_before=0,
                         console_after=5, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is False and s["console_measured"] is False
          and "no console request was answered before and after the stop" in d["reason"],
          f"console stop without answered requests before the stop is not measured and fails: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "console-none", target="console", dispatched=2, matched_rows=2,
                         matched_distinct=2, console_answered=0, console_stored=0, gaps=[])
    s = d["stops"][0]
    check(d["pass"] is False and s["console_measured"] is False and "console" in d["reason"],
          f"console stop with no answered requests is not measured and fails: {d['reason']} {s}")

    # Point 6: current-format reports need every applicable measurement; old reports keep not measured.
    d, _ = restarts_case(tmp, "current-no-gaps", dispatched=2, matched_rows=2, matched_distinct=2, gaps=None)
    check(d["pass"] is False and "not measured" in d["reason"] and "audit-gap" in d["reason"],
          f"current report without a gap result fails: {d['reason']}")
    d, _ = restarts_case(tmp, "current-no-matched", dispatched=2, matched_rows=1, matched_distinct=1,
                         matched_hashes=None, gaps=[])
    check(d["pass"] is False and "matched" in d["reason"],
          f"current report without matched hashes fails: {d['reason']}")
    d, _ = restarts_case(tmp, "current-no-console", target="console", dispatched=2, matched_rows=2,
                         matched_distinct=2, console_answered=None, gaps=[])
    check(d["pass"] is False and "not measured" in d["reason"] and "console" in d["reason"],
          f"current report without a console result fails: {d['reason']}")
    d, _ = restarts_case(tmp, "current-no-times", omit_times=True, dispatched=2, matched_rows=2,
                         matched_distinct=2, gaps=[])
    check(d["pass"] is False and "dispatch time" in d["reason"],
          f"current report without dispatch times fails: {d['reason']}")
    d, _ = restarts_case(tmp, "current-no-results", results=None, dispatched=2, matched_rows=2,
                         matched_distinct=2, gaps=[])
    check(d["pass"] is False and "result" in d["reason"],
          f"current report without request results fails: {d['reason']}")
    d, _ = restarts_case(tmp, "old-no-gaps", current=False, dispatched=2, matched_rows=2,
                         matched_distinct=2, gaps=None)
    check(d["pass"] is False or d["pass"] is True, "old report still reads")
    check(any("not measured" in x for x in d["not_measured"]), f"old report says not measured: {d['not_measured']}")

    # Point 10: both paths need successful calls and no 401.
    d, _ = restarts_case(tmp, "path-ok", dispatched=2, matched_rows=2, matched_distinct=2, gaps=[])
    check(d["pass"] is True, f"both paths successful passes: {d['reason']}")
    d, _ = restarts_case(tmp, "path-401", dispatched=2, matched_rows=2, matched_distinct=2, gaps=[],
                         mcp_statuses={"401": 1}, mcp_completed=0)
    check(d["pass"] is False and "401" in d["reason"],
          f"a path with 401 (expired token) fails: {d['reason']}")
    d, _ = restarts_case(tmp, "path-none", dispatched=2, matched_rows=2, matched_distinct=2, gaps=[],
                         llm_completed=0, llm_statuses={"0": 1})
    check(d["pass"] is False and "no successful calls on path llm-key" in d["reason"],
          f"a path without a successful call fails: {d['reason']}")

    # Point 15: clickhouse:12m records its away time and the report requires at least the asked duration.
    d, _ = restarts_case(tmp, "away-ok", method="scale", target="clickhouse", stop_id="clickhouse:12m",
                         dispatched=2, matched_rows=2, matched_distinct=2, away_seconds="720.0", gaps=[])
    s = d["stops"][0]
    check(d["pass"] is True and s["away_seconds"] == 720.0 and s["away_seconds_expected"] == 720,
          f"clickhouse:12m with 720 s away passes: {d['reason']} {s}")
    d, _ = restarts_case(tmp, "away-short", method="scale", target="clickhouse", stop_id="clickhouse:12m",
                         dispatched=2, matched_rows=2, matched_distinct=2, away_seconds="719.0", gaps=[])
    check(d["pass"] is False and "away 719.0 s" in d["reason"] and "720" in d["reason"],
          f"clickhouse:12m away too short fails: {d['reason']}")
    d, _ = restarts_case(tmp, "away-missing", method="scale", target="clickhouse", stop_id="clickhouse:12m",
                         dispatched=2, matched_rows=2, matched_distinct=2, gaps=[])
    check(d["pass"] is False and "away" in d["reason"], f"clickhouse:12m without away time fails: {d['reason']}")

    # Audit-gap and console query errors are failures, not zero counts.
    d, _ = restarts_case(tmp, "gap-error", dispatched=2, matched_rows=2, matched_distinct=2, gaps="ClickHouse did not answer")
    check(d["pass"] is False and "the audit-gap query failed: ClickHouse did not answer" in d["reason"]
          and d["stops"][0]["gap_measured"] is False, f"a gap query error fails: {d['reason']}")
    d, _ = restarts_case(tmp, "console-error", target="console", dispatched=2, matched_rows=2, matched_distinct=2,
                         console_answered=3, console_stored=-1, gaps=[])
    check(d["pass"] is False and "the console record query failed" in d["reason"],
          f"a console query error fails: {d['reason']}")



def restarts_stops_case(tmp, name, stops, quiet_window=("2026-12-23 15:59:00.000000", "2026-12-23 15:59:10.000000"),
                        quiet_gaps=(), settle=None):
    """Build a quiet run and several stops in tmp/name for the audit-gap ownership tests."""
    d = os.path.join(tmp, name)
    os.makedirs(d, exist_ok=True)

    def stats_file(tag, path, hashes, ts):
        st = {"offered": len(hashes), "skipped": 0, "completed": len(hashes), "errors": 0,
              "p50_ms": 5.0, "p95_ms": 6.0, "p99_ms": 7.0, "statuses": {"200": len(hashes)},
              "sender": {"planned": len(hashes), "offered": len(hashes), "skipped": 0,
                         "dispatched": len(hashes), "achieved_rate": 1, "max_lag_ms": 1,
                         "p99_lag_ms": 1, "sustained": True}}
        pj = os.path.join(d, "%s-%s.json" % (tag, path))
        with open(pj, "w", encoding="utf-8") as f:
            json.dump(st, f)
        with open(os.path.join(d, "%s-%s.hashes" % (tag, path)), "w", encoding="utf-8") as f:
            for h in hashes:
                f.write("%s\t%s\t200\n" % (h, ts))
        return pj

    qh = [h16(9001), h16(9002)]
    qllm = stats_file("quiet", "llm", [qh[0]], "2026-12-23T15:59:05.000Z")
    qmcp = stats_file("quiet", "mcp", [qh[1]], "2026-12-23T15:59:06.000Z")
    stats = os.path.join(d, "stats.tsv")
    with open(stats, "w", encoding="utf-8") as f:
        f.write("quiet\tbase\tllm-key\t%s\n" % qllm)
        f.write("quiet\tbase\tmcp-mask\t%s\n" % qmcp)
    counts = os.path.join(d, "counts.tsv")
    matched = os.path.join(d, "matched.tsv")
    gaps = os.path.join(d, "gaps.tsv")
    console = os.path.join(d, "console.tsv")
    manifest = os.path.join(d, "manifest.tsv")
    with open(counts, "w", encoding="utf-8") as f:
        f.write("quiet\t2\t2\t2\t0\t0\t0\ttrue\ttrue\t0\t0\n")
    with open(matched, "w", encoding="utf-8") as f:
        f.write("quiet\tok\n")
        for h in qh:
            f.write("quiet\thash\t%s\n" % h)
    with open(gaps, "w", encoding="utf-8") as f:
        f.write("quiet\tok\n")
        for g in quiet_gaps:
            f.write("quiet\tgap\t%s\t%s\t%s\t%s\t%s\t2026-12-23 10:00:00.000000\n" % (
                g["id"], g["part"], g["reason"], g["from"], g["to"]))
    open(console, "w", encoding="utf-8").close()
    with open(manifest, "w", encoding="utf-8") as f:
        f.write("\t".join(["quiet", "quiet", "none", "", "quietrun", "", "", "",
                           quiet_window[0], quiet_window[1], "", "", "", "", "", "", ""]) + "\n")
    with open(stats, "a", encoding="utf-8") as fs, open(counts, "a", encoding="utf-8") as fc, \
            open(matched, "a", encoding="utf-8") as fm, open(gaps, "a", encoding="utf-8") as fg, \
            open(console, "a", encoding="utf-8") as fco, open(manifest, "a", encoding="utf-8") as fman:
        for i, sp in enumerate(stops):
            wid = sp["id"]
            hs = [h16(10000 + i * 10 + 1), h16(10000 + i * 10 + 2)]
            ts = sp.get("dispatch_time", "2026-12-23T16:00:05.000Z")
            safe = wid.replace(":", "-").replace("+", "-")
            llm = stats_file(safe, "llm", [hs[0]], ts)
            mcp = stats_file(safe, "mcp", [hs[1]], ts)
            fs.write("%s\tduring\tllm-key\t%s\n" % (wid, llm))
            fs.write("%s\tduring\tmcp-mask\t%s\n" % (wid, mcp))
            fc.write("%s\t2\t2\t2\t0\t0\t0\ttrue\ttrue\t0\t0\n" % wid)
            fm.write("%s\tok\n" % wid)
            for h in hs:
                fm.write("%s\thash\t%s\n" % (wid, h))
            fg.write("%s\tok\n" % wid)
            for g in sp.get("gaps", []):
                fg.write("%s\tgap\t%s\t%s\t%s\t%s\t%s\t%s\n" % (
                    wid, g["id"], g["part"], g["reason"], g["from"], g["to"],
                    sp.get("written", "2026-12-23 16:38:00.000000")))
            ca = sp.get("console_answered")
            if ca is not None:
                c_sent, c_ans, c_before, c_after = str(ca), str(ca), "1", str(ca - 1)
                fco.write("%s\tok\t%d\t0\n" % (wid, ca))
            else:
                c_sent = c_ans = c_before = c_after = ""
            vals = [wid, "stop", sp["method"], sp["target"], "run-" + safe,
                    sp.get("stop_started", "2026-12-23T16:00:10Z"), "3.0", "pod", sp["ws"], sp["we"], "",
                    sp.get("container_ended", ""), sp.get("away_seconds", ""),
                    c_sent, c_ans, c_before, c_after]
            fman.write("\t".join(vals) + "\n")
    meta = load(f"{FIX}/meta-restarts.json")
    meta["settings"] = {"recorded": True, "format_version": 2, "allow_duplicates": "1"}
    meta_path = os.path.join(d, "meta.json")
    with open(meta_path, "w", encoding="utf-8") as f:
        json.dump(meta, f)
    out = os.path.join(d, "restarts.json")
    extra = []
    if settle is not None:
        sp_path = os.path.join(d, "settle.tsv")
        with open(sp_path, "w", encoding="utf-8") as f:
            f.write(settle)
        extra = ["--settle", sp_path]
    printed = run("restarts", "--manifest", manifest, "--stats", stats, "--counts", counts, "--matched", matched,
                  "--gaps", gaps, "--console", console, "--meta", meta_path, "--out", out, *extra)
    return load(out), printed


def test_restarts_gaps_before_the_suite(tmp):
    # Run 51463197007: the stress suite before ended with the gateway OOM-killed; its three records ended before the
    # quiet time of the restart suite started (00:33:45.7) and were in the query window of quiet, gateway and guard.
    def rec(n, frm, to):
        return {"id": "48efb0d8-f31f-45b5-8476-52f424395ebd/agentgateway/%d" % n, "part": "gateway",
                "reason": "unclean-stop", "from": frm, "to": to}
    old = [rec(1798072368, "2026-12-24T00:32:45Z", "2026-12-24T00:32:48Z"),
           rec(1798072375, "2026-12-24T00:32:52Z", "2026-12-24T00:32:55Z"),
           rec(1798072391, "2026-12-24T00:33:08Z", "2026-12-24T00:33:11Z")]
    quiet = ("2026-12-24 00:33:45.728917", "2026-12-24 00:34:19.290492")

    def stops(extra=()):
        return [{"id": "gateway", "method": "delete-pod", "target": "gateway", "ws": "2026-12-24 00:36:53.000000",
                 "we": "2026-12-24 00:37:50.000000", "stop_started": "2026-12-24T00:37:09Z", "gaps": old + list(extra)},
                {"id": "guard", "method": "delete-pod", "target": "guard", "ws": "2026-12-24 00:40:31.000000",
                 "we": "2026-12-24 00:41:20.000000", "stop_started": "2026-12-24T00:40:46Z", "gaps": old + list(extra)}]

    d, printed = restarts_stops_case(tmp, "gap-before", stops(), quiet_window=quiet, quiet_gaps=old)
    info = d.get("audit_gap_records_before_suite") or {}
    check(d["pass"] is True, f"records from before the quiet time do not fail the suite: {d['reason']}")
    check(info.get("count") == 3 and [r["from"] for r in info.get("records", [])] == [g["from"] for g in old]
          and info["records"][0] == old[0], f"the records before the suite are in the result: {info}")
    check(d["totals"]["audit_gap_records"] == 0 and all(s["gap_records_count"] == 0 for s in d["stops"]),
          "they are counted at no stop")
    check(all(g["from"] in printed and g["to"] in printed for g in old) and "gateway/unclean-stop" in printed,
          f"the records before the suite are printed: {printed}")

    # A record that ends after the quiet time started and belongs to no stop still fails, also when it began before
    # it, and also when it ends in the same second (record times have whole seconds).
    for name, to in (("gap-across", "2026-12-24T00:33:46Z"), ("gap-same-second", "2026-12-24T00:33:45Z")):
        late = rec(1798072400, "2026-12-24T00:33:40Z", to)
        d, _ = restarts_stops_case(tmp, name, stops([late]), quiet_window=quiet, quiet_gaps=old + [late])
        check(d["pass"] is False and "1798072400" in d["reason"] and "belongs to no stop" in d["reason"]
              and "1798072391" not in d["reason"] and d["audit_gap_records_before_suite"]["count"] == 3,
              f"{name}: a record that ends after the start still fails: {d['reason']}")

    # The settle time of every window is stored.
    d, _ = restarts_stops_case(tmp, "settle", stops(), quiet_window=quiet, quiet_gaps=old,
                               settle="quiet\t41\ttrue\ngateway\t97\ttrue\nguard\t300\tfalse\n")
    check(d["quiet"].get("settle_seconds") == 41
          and [s.get("settle_seconds") for s in d["stops"]] == [97, 300],
          f"settle seconds are stored: {d['quiet'].get('settle_seconds')} {[s.get('settle_seconds') for s in d['stops']]}")
    check(d["audit_gap_records_before_suite"]["count"] == 3, "count is in the result")


def test_restarts_gap_ownership(tmp):
    # A store-away record of collector+clickhouse is in the widened query window of the following stops; it must be
    # counted only at the stop it belongs to (the record began before console/controller started).
    store_key = "ef83374d-fc20-48b5-81d2-4df38e8ac86b/collector/1798043854"
    store_away = {"id": store_key, "part": "collector", "reason": "store-away",
                  "from": "2026-12-23T16:37:33Z", "to": "2026-12-23T16:37:35Z"}
    d, _ = restarts_stops_case(tmp, "gap-ownership-store-away", [
        {"id": "collector+clickhouse", "method": "rollout", "target": "collector+clickhouse",
         "ws": "2026-12-23 16:37:20.000000", "we": "2026-12-23 16:38:10.000000",
         "stop_started": "2026-12-23T16:37:31Z", "gaps": [store_away]},
        {"id": "console", "method": "delete-pod", "target": "console",
         "ws": "2026-12-23 16:39:00.000000", "we": "2026-12-23 16:39:45.000000",
         "stop_started": "2026-12-23T16:39:15Z", "console_answered": 3, "gaps": [store_away]},
        {"id": "controller", "method": "delete-pod", "target": "controller",
         "ws": "2026-12-23 16:40:30.000000", "we": "2026-12-23 16:41:10.000000",
         "stop_started": "2026-12-23T16:40:45Z", "gaps": [store_away]},
    ])
    by_id = {s["id"]: s for s in d["stops"]}
    check(d["pass"] is True, f"store-away record only at its own stop passes: {d['reason']}")
    check(by_id["collector+clickhouse"]["gap_records_count"] == 1
          and by_id["collector+clickhouse"]["store_away_gap_records"] == 1
          and by_id["collector+clickhouse"]["gap_records"][0]["id"] == store_key
          and by_id["console"]["gap_records_count"] == 0
          and by_id["controller"]["gap_records_count"] == 0
          and d["totals"]["audit_gap_records"] == 1 and d["totals"]["store_away_gap_records"] == 1,
          f"the store-away record is counted once: {[(s['id'], s['gap_records']) for s in d['stops']]}")

    # A gateway kill record listed at the collector kill too belongs only to the gateway kill.
    gw_key = "839cd513-2284-43bd-ab32-3ebff77c3dbf/agentgateway/1798044487"
    gw_gap = {"id": gw_key, "part": "gateway", "reason": "unclean-stop",
              "from": "2026-12-23T16:48:05Z", "to": "2026-12-23T16:48:07Z"}
    col_gap = {"id": "gap-collector-kill", "part": "collector", "reason": "unclean-stop",
               "from": "2026-12-23T16:49:33Z", "to": "2026-12-23T16:49:35Z"}
    d, _ = restarts_stops_case(tmp, "gap-ownership-kill", [
        {"id": "container-gateway", "method": "crictl-kill", "target": "gateway",
         "ws": "2026-12-23 16:47:50.000000", "we": "2026-12-23 16:48:40.000000",
         "stop_started": "2026-12-23T16:48:04Z", "container_ended": "2026-12-23T16:48:07.000Z",
         "gaps": [gw_gap]},
        {"id": "container-collector", "method": "crictl-kill", "target": "collector",
         "ws": "2026-12-23 16:49:20.000000", "we": "2026-12-23 16:50:05.000000",
         "stop_started": "2026-12-23T16:49:32Z", "container_ended": "2026-12-23T16:49:35.000Z",
         "gaps": [col_gap, gw_gap]},
    ])
    by_id = {s["id"]: s for s in d["stops"]}
    check(d["pass"] is True, f"kill records are owned by their stop: {d['reason']}")
    check([g["id"] for g in by_id["container-gateway"]["gap_records"]] == [gw_key]
          and [g["id"] for g in by_id["container-collector"]["gap_records"]] == ["gap-collector-kill"]
          and d["totals"]["audit_gap_records"] == 2,
          f"the gateway kill record is not counted at the collector kill: {[(s['id'], [g['id'] for g in s['gap_records']]) for s in d['stops']]}")

    # A record that began before every stop that lists it, and ended after the quiet time started, belongs to no stop:
    # it is not lost silently, the run fails.
    orphan = {"id": "gap-orphan", "part": "gateway", "reason": "unclean-stop",
              "from": "2026-12-23T09:58:00Z", "to": "2026-12-23T10:00:02Z"}
    d, _ = restarts_case(tmp, "gap-orphan", dispatched=2, matched_rows=2, matched_distinct=2, gaps=[orphan])
    check(d["pass"] is False and "gap-orphan" in d["reason"] and "belongs to no stop" in d["reason"]
          and d["stops"][0]["gap_records_count"] == 0,
          f"a gap record that belongs to no stop fails: {d['reason']} {d['stops'][0].get('gap_records')}")


def upgrade_audit_case(tmp, name, *, matched_hashes="all", results="default", confirmed=True,
                       matched_rows=None, matched_distinct=None, gaps=None, masking=(2, 2),
                       gateway_calls=None, masking_ids=None,
                       console_actions=None, console_records=None,
                       allow_duplicates="1", session_times=None, restarts=None, skipped=0, mcp_sessions=None,
                       per_path=3, mcp_completed=None, llm_completed=None, not_measured=None, claim_failed="",
                       ok=None, clock=(0, 100), parts_missing=(), changed=("guard", "collector", "console"),
                       templates_missing=(), not_ready_after=(), more_pods_after=()):
    """Build the raw files of one upgrade audit and run ap9_report.py upgrade-audit. Six requests by default
    (3 llm-key h16(1-3), 3 mcp-mask h16(4-6)), all matched and stored once, one masking record per successful MCP
    call. guard, collector and console restart (stop +2 s, ready +5 s) with calls before, during and after; the
    console actions are (start_ms, end_ms, code), relative to the base time. changed: the parts whose pod template is
    another one after the upgrade; templates_missing: (part, "before" or "after") without a template."""
    d = os.path.join(tmp, name)
    os.makedirs(d, exist_ok=True)
    llm = [h16(1 + i) for i in range(per_path)]
    mcp = [h16(1 + per_path + i) for i in range(per_path)]
    all_hashes = llm + mcp
    if llm_completed is None:
        llm_completed = per_path
    if mcp_completed is None:
        mcp_completed = per_path

    def stats_file(path, hs, completed):
        n = len(hs)
        p = os.path.join(d, path + ".json")
        st = {"offered": n, "skipped": skipped, "completed": completed, "errors": n - completed, "p50_ms": 5.0,
              "p95_ms": 6.0, "p99_ms": 7.0,
              "statuses": {"200": completed, **({"0": n - completed} if n - completed > 0 else {})},
              "sender": {"planned": n, "offered": n, "skipped": skipped, "dispatched": n, "achieved_rate": 25,
                         "max_lag_ms": 1, "p99_lag_ms": 1, "sustained": True}}
        with open(p, "w", encoding="utf-8") as f:
            json.dump(st, f)
        return p

    stats = os.path.join(d, "stats.tsv")
    with open(stats, "w", encoding="utf-8") as f:
        f.write("llm-key\t%s\n" % stats_file("llm", llm, llm_completed))
        f.write("mcp-mask\t%s\n" % stats_file("mcp", mcp, mcp_completed))
    sessions = os.path.join(d, "sessions.txt")
    if results == "default":
        res = {h: 200 for h in all_hashes}
    elif isinstance(results, dict):
        res = {h: results.get(h, 200) for h in all_hashes}
    else:
        res = results
    path_sessions = os.path.join(d, "path-sessions.tsv")
    import datetime
    base_ms = int(datetime.datetime(2026, 12, 23, 10, 0, 0, tzinfo=datetime.timezone.utc).timestamp() * 1000)
    default_offsets = [1000, 3000, 7000] if per_path == 3 else [i * 1000 for i in range(per_path)]
    times_ms = session_times if session_times is not None else (
        [base_ms + t for t in default_offsets] + [base_ms + t + 200 for t in default_offsets])
    okd = {h: (1 if (res[h] if isinstance(res, dict) else 200) == 200 else 0) for h in all_hashes}
    okd.update(ok or {})
    def rfc(ms):
        return datetime.datetime.fromtimestamp(ms / 1000, tz=datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.") + "%03dZ" % (ms % 1000)
    with open(sessions, "w", encoding="utf-8") as f:
        for i, h in enumerate(all_hashes):
            f.write("%s\t%s\t%d\t%d\n" % (h, rfc(times_ms[i]), res[h] if isinstance(res, dict) else 200, okd[h]))
    with open(path_sessions, "w", encoding="utf-8") as f:
        for i, h in enumerate(all_hashes):
            f.write("%s\t%s\t%s\t%d\t%d\n" % (
                "llm-key" if h in llm else "mcp-mask", h, rfc(times_ms[i]), res[h] if isinstance(res, dict) else 200,
                okd[h]))
    # Part snapshots before, after and samples: every part has one stable pod unless restarts says otherwise.
    def part_row(part, ms, uid, start, ready=1, deleting=0):
        return "%d\t%s\t%s-pod\t%s\t%d\t%d\tc=%s\n" % (ms, part, part, uid, ready, deleting, start)
    parts = {"gateway": "gw", "guard": "gu", "collector": "co", "console": "cn", "clickhouse": "ch"}
    window = {"stop_ms": base_ms + 2000, "ready_ms": base_ms + 5000}
    given = restarts or {}
    restarts = {part: given.get(part, window) for part in ("guard", "collector", "console")}
    restarts.update({k: v for k, v in given.items() if v})
    restarts = {k: v for k, v in restarts.items() if v}
    parts = {k: v for k, v in parts.items() if k not in parts_missing}
    before_f = os.path.join(d, "parts-before.tsv")
    after_f = os.path.join(d, "parts-after.tsv")
    samples_f = os.path.join(d, "parts-samples.tsv")
    with open(before_f, "w", encoding="utf-8") as f:
        for part, uid in parts.items():
            f.write(part_row(part, base_ms - 1000, uid + "-old", "2026-12-23T09:00:00Z"))
    with open(after_f, "w", encoding="utf-8") as f:
        for part, uid in parts.items():
            r = restarts.get(part)
            f.write(part_row(part, (r["ready_ms"] if r else base_ms + 5000), (uid + "-new") if r else (uid + "-old"),
                             "2026-12-23T10:00:02Z" if r else "2026-12-23T09:00:00Z",
                             ready=0 if part in not_ready_after or (r and r.get("never_ready")) else 1))
            if part in more_pods_after:
                f.write(part_row(part, base_ms + 5000, uid + "-second", "2026-12-23T09:00:00Z"))
    with open(samples_f, "w", encoding="utf-8") as f:
        for part, uid in parts.items():
            r = restarts.get(part)
            if not r:
                continue
            stop_ms, ready_ms = r["stop_ms"], r["ready_ms"]
            f.write(part_row(part, stop_ms - 500, uid + "-old", "2026-12-23T09:00:00Z"))
            f.write(part_row(part, stop_ms, uid + "-old", "2026-12-23T09:00:00Z", ready=0, deleting=1))
            f.write(part_row(part, ready_ms - 500, uid + "-new", "2026-12-23T10:00:02Z", ready=0))
            f.write(part_row(part, ready_ms, uid + "-new", "2026-12-23T10:00:02Z", ready=0 if r.get("never_ready") else 1))
    template_args = []
    for when in ("before", "after"):
        path = os.path.join(d, "templates-%s.tsv" % when)
        with open(path, "w", encoding="utf-8") as f:
            for part in ("gateway", "guard", "collector", "console", "clickhouse"):
                if (part, when) not in templates_missing:
                    f.write("%s\tDeployment/%s\t%s\n" % (part, part, "new" if when == "after" and part in changed else "old"))
        template_args += ["--templates-" + when, path]
    sess_f = os.path.join(d, "mcp-sessions.tsv")
    with open(sess_f, "w", encoding="utf-8") as f:
        for ms in (mcp_sessions if mcp_sessions is not None else [base_ms - 2000]):
            f.write("%d\tok\n" % ms)
    part_args = ["--parts-before", before_f, "--parts-after", after_f, "--part-samples", samples_f,
                 "--mcp-sessions", sess_f, *template_args]
    gc = {h: ("call-" + h[-2:]) for h in mcp} if gateway_calls is None else gateway_calls
    gw_f = os.path.join(d, "gateway-calls.txt")
    with open(gw_f, "w", encoding="utf-8") as f:
        for h, cid in gc.items():
            f.write("block\t%s\t%s\t1\n" % (h, cid))
        f.write("done\t\t\t0\n")
    mi = {("call-" + h[-2:]): 1 for h in mcp} if masking_ids is None else masking_ids
    mi_f = os.path.join(d, "masking-ids.txt")
    with open(mi_f, "w", encoding="utf-8") as f:
        for cid, n in mi.items():
            f.write("row\t%s\t%d\n" % (cid, n))
        f.write("done\t\t0\n")
    mh = all_hashes if matched_hashes == "all" else list(matched_hashes)
    if matched_rows is None:
        matched_rows = len(all_hashes)
    if matched_distinct is None:
        matched_distinct = len(mh)
    counts = os.path.join(d, "counts.tsv")
    with open(counts, "w", encoding="utf-8") as f:
        if confirmed:
            f.write("upgrade\t%d\t%d\t%d\t%d\t0\t0\ttrue\ttrue\t0\t0\n" % (
                len(all_hashes), matched_rows, matched_distinct, max(0, matched_rows - matched_distinct)))
        else:
            f.write("upgrade\t%d\t\t\t\t\t\tfalse\tfalse\t1\t0\n" % len(all_hashes))
    matched = os.path.join(d, "matched.tsv")
    with open(matched, "w", encoding="utf-8") as f:
        f.write("upgrade\tok\n")
        for h in mh:
            f.write("upgrade\thash\t%s\n" % h)
    gaps_f = os.path.join(d, "gaps.tsv")
    with open(gaps_f, "w", encoding="utf-8") as f:
        f.write("upgrade\tok\n")
        for i, g in enumerate(gaps or []):
            f.write("upgrade\tgap\t%s\t%s\t%s\t%s\t%s\t2026-12-23 10:01:00.000000\n" % (
                g.get("id", "gap-%d" % i), g.get("part"), g.get("reason"), g.get("from"), g.get("to")))
    masking_f = os.path.join(d, "masking.txt")
    with open(masking_f, "w", encoding="utf-8") as f:
        f.write("%d\t%d\n" % masking if masking is not None else "error\n")
    actions = os.path.join(d, "console-actions.tsv")
    acts = console_actions if console_actions is not None else (
        [(500, 600, 401), (3000, 3100, 503), (8000, 8100, 401)])
    with open(actions, "w", encoding="utf-8") as f:
        for start, end, code in acts:
            f.write("%d\t%d\t%s\n" % (base_ms + start, base_ms + end, code))
    rec = os.path.join(d, "console-records.tsv")
    times = console_records if console_records is not None else [start + 50 for start, _, code in acts if code == 401]
    with open(rec, "w", encoding="utf-8") as f:
        for ms in times:
            f.write("row\t%d\t0\n" % (base_ms + ms + (clock[0] if clock else 0)))
        f.write("done\t\t0\n")
    clock_f = os.path.join(d, "clock.tsv")
    if clock is not None:
        with open(clock_f, "w", encoding="utf-8") as f:
            f.write("%d\t%d\n" % clock)
    out = os.path.join(d, "upgrade-audit.json")
    args = ["upgrade-audit", "--stats", stats, "--sessions", sessions, "--path-sessions", path_sessions,
            "--counts", counts, "--matched", matched, "--gaps", gaps_f, "--masking", masking_f,
            "--gateway-calls", gw_f, "--masking-ids", mi_f, "--console-actions", actions,
            "--console-records", rec, "--clock", clock_f, "--allow-duplicates", str(allow_duplicates), *part_args,
            "--previous-version", "0.9.0", "--candidate-version", "0.10.0",
            "--started", "2026-12-23T10:00:00Z", "--ended", "2026-12-23T10:05:00Z",
            "--out", out]
    if claim_failed:
        args += ["--claim-failed", claim_failed]
    if not_measured is not None:
        args = ["upgrade-audit", "--not-measured", not_measured, "--previous-version", "0.9.0",
                "--candidate-version", "0.10.0", "--started", "2026-12-23T10:00:00Z",
                "--ended", "2026-12-23T10:05:00Z", "--out", out]
    run(*args)
    return load(out), stats, out


def test_upgrade_audit(tmp):
    # 0 lost: all good, measured, versions and times present.
    d, _, _ = upgrade_audit_case(tmp, "ua-ok")
    check(d["measured"] is True and d["pass"] is True and d["reason"] == "", f"upgrade audit 0 lost passes: {d['reason']}")
    check(d["previous_version"] == "0.9.0" and d["candidate_version"] == "0.10.0"
          and d["started"] == "2026-12-23T10:00:00Z" and d["ended"] == "2026-12-23T10:05:00Z",
          "upgrade audit records versions and start/end")
    check(d["calls_sent"] == 6 and d["answered"] == 6 and d["records_stored"] == 6 and d["lost_records"] == 0
          and d["duplicate_records"] == 0 and d["lost_by_part"] == {"gateway": 0, "guard": 0, "console": 0},
          f"upgrade audit counts: {d.get('lost_by_part')}")
    # 1 lost gateway record fails with a clear reason naming gateway.
    d, _, _ = upgrade_audit_case(tmp, "ua-lost", matched_hashes=[h16(i) for i in (1, 2, 3, 4, 5)],
                                 matched_rows=5, matched_distinct=5)
    check(d["pass"] is False and d["lost_records"] == 1 and d["lost_by_part"]["gateway"] == 1
          and "1 gateway audit record(s) lost during the upgrade" in d["reason"],
          f"upgrade audit 1 lost record fails: {d['reason']}")
    # A failed upgrade still writes the measured counts, with measured=false for the claim.
    d, _, _ = upgrade_audit_case(tmp, "ua-claim-failed", claim_failed="ambit upgrade exited 1")
    check(d["measured"] is False and d["pass"] is False and d["calls_sent"] == 6 and d["records_stored"] == 6
          and d["lost_records"] == 0 and "not measured: ambit upgrade exited 1" in d["reason"],
          f"a failed upgrade still carries the counts: {d}")
    # Guard records are matched per call by ambit.call_id; another call's record cannot cover a lost one.
    d, _, _ = upgrade_audit_case(tmp, "ua-guard-missing-id", masking_ids={"call-04": 1, "call-05": 1})
    check(d["pass"] is False and d["lost_by_part"]["guard"] == 1 and "1 guard audit record(s) lost" in d["reason"],
          f"missing masking record for a call ID fails: {d['reason']} {d['parts']['guard']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-guard-other-call", masking_ids={"call-04": 2, "call-05": 1})
    check(d["pass"] is False and d["lost_by_part"]["guard"] == 1 and d["parts"]["guard"]["duplicate_records"] == 1,
          f"another call's masking record does not cover a lost call: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-guard-empty-id",
                                 gateway_calls={h16(4): "call-04", h16(5): "", h16(6): "call-06"})
    check(d["pass"] is False and d["lost_by_part"]["guard"] == 1 and "empty" in d["reason"], f"an empty ambit.call_id fails: {d['reason']}")
    dup = {"call-04": 2, "call-05": 1, "call-06": 1}
    d, _, _ = upgrade_audit_case(tmp, "ua-guard-dup-ok", masking_ids=dup, allow_duplicates="1")
    check(d["pass"] is True and d["duplicate_ok"] is True and d["parts"]["guard"]["duplicate_records"] == 1,
          f"guard duplicate allowed with ALLOW_DUPLICATES=1: {d['reason']} {d['parts']['guard']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-guard-dup-fail", masking_ids=dup, allow_duplicates="0")
    check(d["pass"] is False and "duplicate" in d["reason"], f"guard duplicate fails with ALLOW_DUPLICATES=0: {d['reason']}")
    # A 200 that is an MCP error (success 0) asks for no masking record and proves no coverage.
    d, _, _ = upgrade_audit_case(tmp, "ua-mcp-error", ok={h16(6): 0}, masking_ids={"call-04": 1, "call-05": 1})
    check(d["parts"]["guard"]["expected"] == 2 and d["lost_by_part"]["guard"] == 0
          and d["parts"]["guard"]["phases"]["mcp-mask"]["after"] == 0 and d["pass"] is False
          and "no successful mcp-mask call after" in d["reason"],
          f"a 200 with an MCP error is not a successful call: {d['reason']} {d['parts']['guard']}")
    # No answer (result 0) is counted and shown, not a lost record. (h16(3) is the llm call after the restart, so a
    # fourth call keeps the coverage: use an llm call that is not the only one of its phase.)
    five = [h16(i) for i in (1, 2, 3, 4, 5, 6, 7)]
    times4 = [1798020000000 + t for t in (1000, 3000, 7000, 7500, 1200, 3200, 7200, 7700)]
    d, _, _ = upgrade_audit_case(tmp, "ua-noanswer", per_path=4, session_times=times4,
                                 matched_hashes=five, matched_rows=7, matched_distinct=7, results={h16(8): 0})
    check(d["pass"] is True and d["lost_records"] == 0 and d["missing_records"] == 1
          and d["not_connected_requests"] == 1 and d["not_connected_without_record"] == 1,
          f"requests without an HTTP answer are shown and not lost: {d['reason']} {d}")
    # A request written with no HTTP answer (result -1) without a record is counted in its own column and lost.
    d, _, _ = upgrade_audit_case(tmp, "ua-written-no-answer", per_path=4, session_times=times4,
                                 matched_hashes=five, matched_rows=7, matched_distinct=7, results={h16(8): -1})
    check(d["pass"] is False and d["lost_records"] == 1 and d["lost_by_part"]["gateway"] == 1
          and d["unanswered_requests"] == 1 and d["unanswered_without_record"] == 1
          and d["not_connected_requests"] == 0 and d["not_connected_without_record"] == 0
          and "1 gateway audit record(s) lost during the upgrade" in d["reason"],
          f"a result -1 request without a record is lost in the upgrade audit: {d['reason']} {d}")
    # A cut MCP call (-1) with a gateway record and no masking record is not verified; it fails in a guard restart.
    d, _, _ = upgrade_audit_case(tmp, "ua-cut-outside", per_path=4, results={h16(8): -1}, session_times=[
        1798020000000 + t for t in (1000, 3000, 7000, 7500, 1200, 3200, 7200, 30000)],
        masking_ids={"call-05": 1, "call-06": 1, "call-07": 1})
    check(d["pass"] is True and [c["hash"] for c in d["parts"]["guard"]["not_verified"]] == [h16(8)],
          f"a cut MCP call outside a guard restart is listed as not verified: {d['reason']} {d['parts']['guard']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-cut-inside", per_path=4, results={h16(8): -1}, session_times=[
        1798020000000 + t for t in (1000, 3000, 7000, 7500, 1200, 3200, 7200, 4000)],
        masking_ids={"call-05": 1, "call-06": 1, "call-07": 1})
    check(d["pass"] is False and "not verified" in d["reason"],
          f"a cut MCP call in a guard restart fails: {d['reason']}")
    # No measurement fails with not measured.
    d, _, _ = upgrade_audit_case(tmp, "ua-not-measured", not_measured="ambit upgrade exited 1")
    check(d["measured"] is False and d["pass"] is False and "not measured: ambit upgrade exited 1" in d["reason"]
          and "not measured" in d["reason"], f"upgrade audit not measured: {d['reason']}")
    # Unconfirmed count fails.
    d, _, _ = upgrade_audit_case(tmp, "ua-unconfirmed", confirmed=False)
    check(d["pass"] is False and d["count_confirmed"] is False and "count was not confirmed" in d["reason"],
          f"upgrade audit unconfirmed count fails: {d['reason']}")
    # Audit-gap record: unclean-stop is shown with part and reason and fails; store-away is allowed and counted.
    bad_gap = [{"part": "gateway", "reason": "unclean-stop", "from": "2026-12-23T10:00:00Z", "to": "2026-12-23T10:00:02Z"}]
    d, _, _ = upgrade_audit_case(tmp, "ua-gap-bad", gaps=bad_gap)
    check(d["pass"] is False and d["audit_gap_ok"] is False and len(d["audit_gap_records"]) == 1
          and d["audit_gap_records"][0]["part"] == "gateway" and d["audit_gap_records"][0]["reason"] == "unclean-stop"
          and "part=gateway reason=unclean-stop" in d["reason"],
          f"an audit-gap record during the upgrade fails and shows part/reason: {d['reason']}")
    sa_gap = [{"part": "collector", "reason": "store-away", "from": "2026-12-23T10:00:00Z", "to": "2026-12-23T10:00:02Z"}]
    d, _, _ = upgrade_audit_case(tmp, "ua-gap-store-away", gaps=sa_gap)
    check(d["pass"] is True and d["audit_gap_ok"] is True and d["store_away_gap_records"] == 1
          and len(d["audit_gap_records"]) == 1, f"store-away gap during the upgrade is allowed and shown: {d['reason']}")
    # Duplicates with ALLOW_DUPLICATES 1 and 0.
    d, _, _ = upgrade_audit_case(tmp, "ua-dup-allowed", matched_rows=7, matched_distinct=6, allow_duplicates="1")
    check(d["pass"] is True and d["duplicate_records"] == 1 and d["duplicate_ok"] is True
          and d["allow_duplicates"] is True and "ALLOW_DUPLICATES=1" in d["duplicate_rule"],
          f"upgrade audit duplicate allowed with 1: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-dup-fail", matched_rows=7, matched_distinct=6, allow_duplicates="0")
    check(d["pass"] is False and d["duplicate_ok"] is False
          and "1 duplicate audit record(s) during the upgrade with ALLOW_DUPLICATES=0" in d["reason"],
          f"upgrade audit duplicate fails with 0: {d['reason']}")
    # Console: only a 401 asks for a record; 502, 503 and 000 are listed as no console answer.
    d, _, _ = upgrade_audit_case(tmp, "ua-console-noanswer", console_actions=[
        (500, 600, 401), (2500, 2600, 502), (3000, 3100, 503), (4000, 4100, "000"), (8000, 8100, 401)])
    con = d["parts"]["console"]
    check(d["pass"] is True and [a["code"] for a in con["not_answered"]] == ["502", "503", "000"] and con["lost"] == 0,
          f"502, 503 and 000 ask for no record: {d['reason']} {con}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-cut-record", console_actions=[
        (500, 600, 401), (3000, 8000, "000"), (10000, 10100, 401)], console_records=[550, 3500, 10050])
    check(d["pass"] is True, f"the record of a cut request belongs to that request: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-lost", console_records=[550])
    check(d["pass"] is False and d["lost_by_part"]["console"] == 1 and "1 console audit record(s) lost" in d["reason"],
          f"console record loss is shown by part and fails: {d['reason']}")
    # A record of another moment does not cover a lost one: it is left over and the 401 stays without a record.
    d, _, _ = upgrade_audit_case(tmp, "ua-console-elsewhere", console_records=[550, 20000])
    con = d["parts"]["console"]
    check(d["pass"] is False and con["lost"] == 1 and con["extra"] == 1, f"a left-over record covers nothing: {con}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-double", console_records=[550, 560, 8050])
    check(d["pass"] is False and d["parts"]["console"]["extra"] == 1, f"a second record of a request fails: {d['reason']}")
    # One record delivered twice (all columns equal) is a duplicate, allowed by default: not an extra record.
    d, _, _ = upgrade_audit_case(tmp, "ua-console-dup-delivery", console_records=[550, 550, 8050])
    con = d["parts"]["console"]
    check(d["pass"] is True and con["stored"] == 2 and con["extra"] == 0 and con["lost"] == 0 and con["duplicate_records"] == 1,
          f"a delivered-twice console record is counted once: {d['reason']} {con}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-dup-fail", console_records=[550, 550, 8050], allow_duplicates="0")
    check(d["pass"] is False and "1 console duplicate audit record(s) during the upgrade with ALLOW_DUPLICATES=0" in d["reason"],
          f"a console duplicate fails with ALLOW_DUPLICATES=0: {d['reason']}")
    # The measured clock difference moves the records; the tolerance is the only slack.
    d, _, _ = upgrade_audit_case(tmp, "ua-console-clock", clock=(-90000, 100))
    check(d["pass"] is True and d["parts"]["console"]["clock"] == {"offset_ms": -90000, "tolerance_ms": 100},
          f"records are matched with the measured clock difference: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-outside-tolerance", console_records=[750, 8050])
    check(d["pass"] is False and d["parts"]["console"]["lost"] == 1, f"150 ms after the request is outside 100 ms: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-ambiguous", clock=(0, 1500))
    check(d["pass"] is False and "not measured" in d["reason"] and "clock" in d["reason"],
          f"a tolerance wider than the request spacing is not measured: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-noclock", clock=None)
    check(d["pass"] is False and "clock" in d["reason"], f"no clock measurement fails: {d['reason']}")
    # The console needs a 401 before and after its replacement and an attempt during it.
    d, _, _ = upgrade_audit_case(tmp, "ua-console-no-attempt", console_actions=[(500, 600, 401), (8000, 8100, 401)])
    check(d["pass"] is False and "console" in d["reason"] and "during" in d["reason"], f"no attempt during: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-console-no-after", console_actions=[(500, 600, 401), (3000, 3100, 503)])
    check(d["pass"] is False and "after" in d["reason"], f"no 401 after: {d['reason']}")
    # Parts: a part whose pod template changed must restart; a part whose template did not change must not restart, and
    # that counts as passed; a part whose template could not be read before and after is not measured.
    every = ("gateway", "guard", "collector", "console", "clickhouse")
    d, _, _ = upgrade_audit_case(tmp, "ua-parts-ok")
    check(d["pass"] is True and d["not_restarted"] == ["gateway", "clickhouse"]
          and d["parts"]["gateway"]["pod_template_changed"] is False and d["parts"]["guard"]["pod_template_changed"] is True,
          f"parts that did not restart are named: {d['reason']} {d.get('not_restarted')}")
    for part in ("collector",):
        d, _, _ = upgrade_audit_case(tmp, "ua-unchanged-" + part, restarts={part: False},
                                     changed=tuple(p for p in ("guard", "collector", "console") if p != part))
        check(d["pass"] is True and part in d["not_restarted"] and d["parts"][part]["measured"] is True
              and d["parts"][part]["status"] == "not restarted: its pod template did not change",
              f"{part} with an unchanged template and no restart passes: {d['reason']} {d['parts'][part].get('status')}")
    # The guard and the console run the image of the release: an unchanged template means the old release still runs.
    for part in ("guard", "console"):
        d, _, _ = upgrade_audit_case(tmp, "ua-not-upgraded-" + part, restarts={part: False},
                                     changed=tuple(p for p in ("guard", "collector", "console") if p != part))
        check(d["pass"] is False and d["parts"][part]["measured"] is False
              and f"not measured: part {part}: its pod template did not change, so it still runs the previous release" in d["reason"],
              f"{part} runs the image of the release: an unchanged template fails: {d['reason']}")
    # A part that is not ready at the second snapshot: a first crash exactly then keeps the old start time.
    for part in ("gateway", "collector"):
        d, _, _ = upgrade_audit_case(tmp, "ua-notready-" + part, restarts={"collector": False}, changed=("guard", "console"),
                                     not_ready_after=(part,))
        check(d["pass"] is False and d["parts"][part]["measured"] is False
              and f"not measured: part {part} was not ready when it was read after the upgrade" in d["reason"],
              f"{part} not ready after the upgrade fails: {d['reason']}")
    # Another number of pods with the same template is not a restart, and the text must not say so.
    d, _, _ = upgrade_audit_case(tmp, "ua-replicas", restarts={"collector": False}, changed=("guard", "console"),
                                 more_pods_after=("collector",))
    check(d["pass"] is False and d["parts"]["collector"]["measured"] is False
          and "not measured: part collector had 1 pod(s) before the upgrade and 2 after it, although its pod template did not change" in d["reason"]
          and "collector restarted" not in d["reason"], f"a changed number of pods fails and says so: {d['reason']}")
    for part in every:
        d, _, _ = upgrade_audit_case(tmp, "ua-norestart-" + part, restarts={part: False},
                                     changed=every if part in ("gateway", "clickhouse") else ("guard", "collector", "console"))
        check(d["pass"] is False and d["parts"][part]["measured"] is False
              and f"not measured: part {part} did not restart in this upgrade, although its pod template changed" in d["reason"],
              f"{part} with a changed template and no restart fails: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-unchanged-restarted", changed=("guard", "console"))
    check(d["pass"] is False and d["parts"]["collector"]["measured"] is False
          and "not measured: part collector restarted, although its pod template did not change" in d["reason"],
          f"a restart without a template change fails: {d['reason']}")
    for part, when in (("collector", "before"), ("collector", "after"), ("gateway", "after"), ("console", "before")):
        for restarted in (True, False):
            d, _, _ = upgrade_audit_case(tmp, f"ua-notemplate-{part}-{when}-{restarted}", templates_missing=((part, when),),
                                         restarts={} if restarted else {part: False})
            check(d["pass"] is False and d["parts"][part]["pod_template_changed"] is None and d["parts"][part]["measured"] is False
                  and f"not measured: part {part}: its pod template was not read before and after the upgrade" in d["reason"],
                  f"{part} without a template {when} the upgrade fails (restart {restarted}): {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-notemplates", templates_missing=tuple((p, w) for p in every for w in ("before", "after")))
    check(d["pass"] is False and d["reason"].count("its pod template was not read") == 5, f"no templates at all fails every part: {d['reason']}")
    for part in ("gateway", "clickhouse", "guard"):
        d, _, _ = upgrade_audit_case(tmp, "ua-missing-" + part, parts_missing=(part,))
        check(d["pass"] is False and f"part {part} was not found" in d["reason"], f"missing {part} fails: {d['reason']}")
    base = 1798020000000
    changed = ("gateway", "guard", "collector", "console")
    d, _, _ = upgrade_audit_case(tmp, "ua-restart-gateway", restarts={"gateway": {"stop_ms": base + 2000, "ready_ms": base + 5000}}, changed=changed)
    check(d["pass"] is True and d["not_restarted"] == ["clickhouse"]
          and d["parts"]["gateway"]["phases"]["llm-key"] == {"before": 1, "during": 1, "after": 1},
          f"restarted parts with load in all phases pass: {d['reason']} {d['parts']['gateway']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-restart-missing-phase",
                                 restarts={"gateway": {"stop_ms": base + 1000, "ready_ms": base + 9000}}, changed=changed)
    check(d["pass"] is False and d["parts"]["gateway"]["phases"]["llm-key"]["after"] == 0
          and "not measured" in d["reason"], f"a restarted part with no call after ready fails: {d['reason']}")
    d, _, _ = upgrade_audit_case(tmp, "ua-restart-skipped", skipped=1)
    check(d["pass"] is False and "skipped" in d["reason"], f"skipped requests fail the limit: {d['reason']}")
    # Each lost record lists its part, path, dispatch time and the part that restarted then.
    d, _, _ = upgrade_audit_case(tmp, "ua-lost-detail", matched_hashes=[h16(i) for i in (1, 2, 3, 4, 6)],
                                 matched_rows=5, matched_distinct=5, masking_ids={"call-04": 1, "call-05": 1, "call-06": 1},
                                 restarts={"gateway": {"stop_ms": base + 2000, "ready_ms": base + 5000}})
    entries = d["lost_records_list"]
    check(len(entries) == 1 and entries[0]["part"] == "gateway" and entries[0]["path"] == "mcp-mask"
          and entries[0]["time"] == "2026-12-23T10:00:03.200Z" and "gateway" in entries[0]["restarted_part"],
          f"a lost record lists part, path, time and restarted part: {entries}")
    # A part whose ready time was not recorded must not stop the report from being written.
    d, _, _ = upgrade_audit_case(tmp, "ua-lost-no-ready", matched_hashes=[h16(i) for i in (1, 2, 3, 4, 6)],
                                 matched_rows=5, matched_distinct=5,
                                 restarts={"gateway": {"stop_ms": base + 2000, "ready_ms": base + 5000, "never_ready": True}})
    check(d["pass"] is False and d["lost_records_list"][0]["restarted_part"] is not None
          and "stop/ready time was not recorded" in d["reason"], f"a missing ready time still writes the report: {d['reason']}")


def test_rollback_writer(tmp):
    out = os.path.join(tmp, "rollback.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-ok.tsv", "--meta", f"{FIX}/meta-rollback.json",
        "--extra", f"{FIX}/rollback-extra.json", "--out", out)
    d = load(out)
    common(d, "rollback")
    check(d["pass"] is True and d["reason"] == "", "rollback pass true")
    check(d["previous"]["chart_version"] == "0.8.2", "previous version recorded")
    check(d["rollback"]["order"] == ["ambit", "ambit-crds"] and d["rollback"]["crd_changes_detected"] is False, "rollback order recorded")
    check(len(d["checks"]) == 32 and d["phases"]["after_upgrade"]["passed"] is True, f"checks and phases: {len(d['checks'])}")
    check(d["rollback"]["one_way_change"] is None, "no one-way change when checks pass")

    out2 = os.path.join(tmp, "rollback-fail.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-fail.tsv", "--meta", f"{FIX}/meta-rollback.json", "--out", out2)
    d2 = load(out2)
    common(d2, "rollback")
    check(d2["pass"] is False and "after_rollback: approved_tools_unchanged" in d2["reason"],
          f"rollback failure reason: {d2['reason']}")
    check(d2["reason"] == "after_rollback: approved_tools_unchanged", f"failed phase and check named: {d2['reason']}")

    # Mandatory checks of every phase: a fixture without rollback_ambit, controller_fields_restored,
    # dependency_crds_compatible_with_previous or audit_store_readable must not pass.
    out3 = os.path.join(tmp, "rollback-short.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-short.tsv", "--meta", f"{FIX}/meta-rollback.json", "--out", out3)
    d3 = load(out3)
    check(d3["pass"] is False and "after_rollback: missing check(s)" in d3["reason"]
          and "rollback_ambit" in d3["reason"] and "controller_fields_restored" in d3["reason"]
          and "rollback_ambit_crds" in d3["reason"], f"mandatory checks required: {d3['reason']}")

    # A missing phase is named.
    missing = os.path.join(tmp, "checks-missing.tsv")
    with open(missing, "w", encoding="utf-8") as f:
        f.write("before_upgrade\tmodel_call\ttrue\tok\n")
    out4 = os.path.join(tmp, "rollback-missing.json")
    run("rollback", "--checks", missing, "--meta", f"{FIX}/meta-rollback.json", "--out", out4)
    d4 = load(out4)
    check(d4["pass"] is False and "phase after_upgrade did not run" in d4["reason"]
          and "phase after_rollback did not run" in d4["reason"], f"missing phases named: {d4['reason']}")

    # one_way_change comes only from a specific incompatibility check that failed, not from a failed Helm rollback.
    rows = [l for l in open(f"{FIX}/rollback-checks-ok.tsv").read().splitlines() if l.strip()]
    changed = [r.replace("dependency_crds_compatible_with_previous\ttrue\tlive CRDs are compatible with the previous release (46 CRDs)",
                         "dependency_crds_compatible_with_previous\tfalse\tCRDs are incompatible with the previous release: structural changes=a.example.dev")
               if "dependency_crds_compatible_with_previous" in r else r for r in rows]
    checks_f = os.path.join(tmp, "rollback-oneway.tsv")
    open(checks_f, "w", encoding="utf-8").write("\n".join(changed) + "\n")
    out5 = os.path.join(tmp, "rollback-oneway.json")
    run("rollback", "--checks", checks_f, "--meta", f"{FIX}/meta-rollback.json", "--extra", f"{FIX}/rollback-extra.json", "--out", out5)
    d5 = load(out5)
    check(d5["pass"] is False and "dependency_crds_compatible_with_previous" in d5["rollback"]["one_way_change"]
          and "structural changes=a.example.dev" in d5["rollback"]["one_way_change"], f"one_way_change from CRD check: {d5['rollback']['one_way_change']}")

    # A skipped rollback (the upgrade failed) and an inconclusive check (a temporary query failure) are recorded
    # explicitly and are not a one-way change.
    out5b = os.path.join(tmp, "rollback-skipped.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-skipped.tsv", "--meta", f"{FIX}/meta-rollback.json",
        "--extra", f"{FIX}/rollback-extra.json", "--out", out5b)
    d5b = load(out5b)
    common(d5b, "rollback")
    check(d5b["pass"] is False and "after_upgrade skipped:" in d5b["reason"]
          and "after_rollback skipped:" in d5b["reason"]
          and d5b["rollback"]["one_way_change"] is None
          and d5b["phases"]["after_rollback"]["skipped_checks"]
          and d5b["phases"]["after_rollback"]["failed_checks"] == [], f"skipped rollback: {d5b['reason']} {d5b['rollback']['one_way_change']}")
    check(any(c["result"] == "skipped" for c in d5b["checks"]), "skipped result kept on the check")
    out5c = os.path.join(tmp, "rollback-inconclusive.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-inconclusive.tsv", "--meta", f"{FIX}/meta-rollback.json",
        "--extra", f"{FIX}/rollback-extra.json", "--out", out5c)
    d5c = load(out5c)
    check(d5c["pass"] is False and "after_rollback inconclusive: audit_store_readable" in d5c["reason"]
          and d5c["rollback"]["one_way_change"] is None
          and d5c["phases"]["after_rollback"]["inconclusive_checks"] == ["audit_store_readable"],
          f"temporary query failure is inconclusive, not one-way: {d5c['reason']} {d5c['rollback']['one_way_change']}")
    out5d = os.path.join(tmp, "rollback-table-missing.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-table-missing.tsv", "--meta", f"{FIX}/meta-rollback.json",
        "--extra", f"{FIX}/rollback-extra.json", "--out", out5d)
    d5d = load(out5d)
    check(d5d["pass"] is False and "table/column error" in d5d["rollback"]["one_way_change"]
          and "audit_store_readable" in d5d["rollback"]["one_way_change"],
          f"confirmed table error is a one-way change: {d5d['rollback']['one_way_change']}")

    # Forced retry that failed is recorded as an attempt with outcome failed and force_conflicts_needed false.
    extra = load(f"{FIX}/rollback-extra.json")
    extra["rollback"]["helm"] = {
        "version": "v4.3.0", "major": 4,
        "plain": {"ambit": {"exit_code": 1, "field_conflicts": True, "managers": ["ambit"], "fields": [".spec.x"]}},
        "forced_retry": {"ambit": {"attempted": True, "exit_code": 1, "outcome": "failed"}},
        "force_conflicts_attempted": True, "force_conflicts_needed": False,
    }
    exf = os.path.join(tmp, "extra-forced-fail.json")
    open(exf, "w", encoding="utf-8").write(json.dumps(extra))
    out6 = os.path.join(tmp, "rollback-forced-fail.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-fail.tsv", "--meta", f"{FIX}/meta-rollback.json", "--extra", exf, "--out", out6)
    d6 = load(out6)
    check(d6["rollback"]["helm"]["force_conflicts_attempted"] is True
          and d6["rollback"]["helm"]["force_conflicts_needed"] is False
          and d6["rollback"]["helm"]["forced_retry"]["ambit"]["outcome"] == "failed"
          and d6["pass"] is False, "failed forced retry recorded as attempted, not needed")

    # The upgrade audit of the extra fields fails the rollback suite with its reason; not measured fails too.
    for tag, ua, want in (
            ("ua-fail", {"measured": True, "pass": False, "reason": "1 gateway audit record(s) lost during the upgrade"},
             "upgrade_audit: 1 gateway audit record(s) lost during the upgrade"),
            ("ua-none", {"measured": False, "pass": False, "reason": "not measured: ambit upgrade exited 1"},
             "upgrade_audit: not measured: ambit upgrade exited 1")):
        ex = load(f"{FIX}/rollback-extra.json")
        ex["upgrade_audit"] = ua
        exf = os.path.join(tmp, "extra-%s.json" % tag)
        open(exf, "w", encoding="utf-8").write(json.dumps(ex))
        out = os.path.join(tmp, "rollback-%s.json" % tag)
        run("rollback", "--checks", f"{FIX}/rollback-checks-ok.tsv", "--meta", f"{FIX}/meta-rollback.json",
            "--extra", exf, "--out", out)
        dd = load(out)
        check(dd["pass"] is False and want in dd["reason"], f"rollback fails on upgrade audit ({tag}): {dd['reason']}")


def test_controller_fields(tmp):
    out = os.path.join(tmp, "ctrl-ok.json")
    run("controller-fields-check", "--before", f"{FIX}/controller-before.json", "--after", f"{FIX}/controller-after-ok.json", "--out", out)
    d = load(out)
    check(d["restored"] is True and d["recorded_objects"] == 3 and d["missing"] == [], f"controller fields restored: {d}")
    out2 = os.path.join(tmp, "ctrl-missing.json")
    run("controller-fields-check", "--before", f"{FIX}/controller-before.json", "--after", f"{FIX}/controller-after-missing.json", "--out", out2)
    d2 = load(out2)
    check(d2["restored"] is False and len(d2["missing"]) == 2
          and any("ambit-mcp-access" in m for m in d2["missing"])
          and any("field path" in m for m in d2["missing"]), f"controller fields missing reported: {d2}")
    # Missing required access-log policy in a snapshot is a failure.
    before = load(f"{FIX}/controller-before.json")
    before["snapshot"] = [e for e in before["snapshot"] if e["name"] != "ambit-access-log"]
    bf = os.path.join(tmp, "ctrl-no-accesslog.json")
    open(bf, "w", encoding="utf-8").write(json.dumps(before))
    out3 = os.path.join(tmp, "ctrl-required.json")
    run("controller-fields-check", "--before", bf, "--after", f"{FIX}/controller-after-ok.json", "--out", out3)
    d3 = load(out3)
    check(d3["restored"] is False and any("required object AgentgatewayPolicy/ambit-access-log" in m for m in d3["missing"]),
          f"required access-log object: {d3}")
    # Kubernetes can keep two entries for one object and manager (Apply and Update): their fields are joined.
    out4 = os.path.join(tmp, "ctrl-two.json")
    run("controller-fields-check", "--before", f"{FIX}/controller-before-two-entries.json",
        "--after", f"{FIX}/controller-after-two-entries.json", "--out", out4)
    d4 = load(out4)
    check(d4["restored"] is True and d4["recorded_objects"] == 2 and d4["missing"] == [], f"two entries are joined: {d4}")
    # A recorded field that is in neither entry is still lost.
    after = load(f"{FIX}/controller-after-two-entries.json")
    for e in after["snapshot"]:
        e["fields"] = [f for f in e["fields"] if f != "spec.image"]
    af = os.path.join(tmp, "ctrl-two-lost.json")
    open(af, "w", encoding="utf-8").write(json.dumps(after))
    out5 = os.path.join(tmp, "ctrl-two-lost-check.json")
    run("controller-fields-check", "--before", f"{FIX}/controller-before-two-entries.json", "--after", af, "--out", out5)
    d5 = load(out5)
    check(d5["restored"] is False and d5["missing"] == [
        "MCPServer/everything: 1 field path(s) no longer owned by ambit-controller: spec.image"],
          f"a field in neither entry is lost: {d5}")
    # Keyed list entries keep their selector in the path: two selectors do not collapse into one path.
    fields = {"f:spec": {"f:rules": {
        "k:{\"key\":\"tier\",\"operator\":\"In\",\"values\":[\"gold\"]}": {"f:expression": {}},
        "k:{\"key\":\"tier\",\"operator\":\"In\",\"values\":[\"silver\"]}": {"f:expression": {}},
    }}}
    paths = ap9_report.managed_field_paths(fields)
    check(len(paths) == 2 and len(set(paths)) == 2
          and any("gold" in p for p in paths) and any("silver" in p for p in paths), f"keyed selector paths: {paths}")


def test_parsers_and_crds(tmp):
    # MCP response parsing: result ok; isError refusal and JSON-RPC error fail; SSE result ok.
    for name, rc, want in (("mcp-ok.json", 0, "result"), ("mcp-refusal.json", 1, "tool result isError: refused"),
                           ("mcp-rpc-error.json", 1, "JSON-RPC error: unknown tool")):
        p = run_raw("mcp-check", "--file", f"{FIX}/{name}")
        check(p.returncode == rc and want in p.stdout, f"mcp-check {name}: rc={p.returncode} out={p.stdout!r}")
    sse = os.path.join(tmp, "mcp-sse.txt")
    open(sse, "w", encoding="utf-8").write("event: message\ndata: " + open(f"{FIX}/mcp-ok.json").read().strip() + "\n\n")
    p = run_raw("mcp-check", "--file", sse)
    check(p.returncode == 0, f"mcp-check SSE: rc={p.returncode} out={p.stdout!r}")

    # Helm rollback conflict classification: release-owned, controller policy, mixed, unhandled.
    out = os.path.join(tmp, "hc-release.json")
    run("helm-conflicts", "--log", f"{FIX}/helm-conflict-release.log", "--out", out)
    d = load(out)
    check(d["release_owned_only"] is True and d["managers"] == ["ambit"]
          and ".spec.template.spec.containers[name=\"console\"].image" in d["fields"]
          and d["controller_policy_objects"] == [] and d["unhandled_managers"] == [], f"release conflict: {d}")
    out2 = os.path.join(tmp, "hc-controller.json")
    run("helm-conflicts", "--log", f"{FIX}/helm-conflict-controller.log", "--out", out2)
    d2 = load(out2)
    check(d2["release_owned_only"] is False and d2["controller_policy_objects"] == ["ambit-access-log"]
          and d2["unhandled_managers"] == [] and d2["managers"] == ["ambit-controller"], f"controller conflict: {d2}")
    out3 = os.path.join(tmp, "hc-mixed.json")
    run("helm-conflicts", "--log", f"{FIX}/helm-conflict-mixed.log", "--out", out3)
    d3 = load(out3)
    check(d3["controller_policy_objects"] == ["ambit-access-log"] and "ambit" in d3["managers"]
          and d3["release_owned_only"] is False, f"mixed conflict: {d3}")
    out4 = os.path.join(tmp, "hc-other.json")
    run("helm-conflicts", "--log", f"{FIX}/helm-conflict-other.log", "--out", out4)
    d4 = load(out4)
    check(d4["release_owned_only"] is False and d4["unhandled_managers"] == ["ambit-controller"]
          and d4["controller_policy_objects"] == [], f"unhandled controller conflict: {d4}")

    # CRD snapshots: equal, or changed/missing/extra named.
    out5 = os.path.join(tmp, "crds-ok.json")
    run("crds-check", "--before", f"{FIX}/crds-before.json", "--after", f"{FIX}/crds-after-ok.json", "--out", out5)
    d5 = load(out5)
    check(d5["match"] is True and d5["compatible"] is True and d5["changed"] == [] and d5["missing"] == [] and d5["extra"] == [], f"crds match: {d5}")
    out6 = os.path.join(tmp, "crds-changed.json")
    run("crds-check", "--before", f"{FIX}/crds-before.json", "--after", f"{FIX}/crds-after-changed.json", "--out", out6)
    d6 = load(out6)
    check(d6["match"] is False and d6["changed"] == ["a.example.dev"] and d6["structural_changes"] == ["a.example.dev"] and d6["missing"] == []
          and d6["extra"] == ["c.example.dev"], f"crds changed: {d6}")


def test_stress_sender(tmp):
    """test/stress.sh makes its sender pod with its own memory limit: the chart's LimitRange would give it 512Mi, which the
    load tool passes at 1600 requests per second (#1301). A failed load says how often the sender ran out of memory."""
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "stress.sh"), encoding="utf-8") as f:
        text = f.read()
    command = re.search(r'^kubectl -n "\$NS" run "\$POD" (?:.*\\\n)*.*$', text, re.M)
    function = re.search(r"^sender_memory\(\) \{.*?^\}$", text, re.M | re.S)
    check(command is not None and function is not None, "stress.sh runs the sender pod and has sender_memory")
    if not (command and function):
        return
    script = 'NS=ambit-system POD=ap9-stress-load CURL_IMAGE=curl\nkubectl() { printf "%s\\n" "$@"; }\n' + command.group(0).replace(" >/dev/null", "")
    args = subprocess.run(["bash", "-c", script], capture_output=True, text=True).stdout.splitlines()
    overrides = next((x.split("=", 1)[1] for x in args if x.startswith("--overrides=")), "{}")
    container = (json.loads(overrides).get("spec") or {}).get("containers", [{}])[0]
    check("--override-type=strategic" in args and container.get("name") == "ap9-stress-load"
          and container.get("resources") == {"requests": {"memory": "64Mi"}, "limits": {"memory": "4Gi"}},
          f"the sender has its own memory request and limit: {args}")
    check(args[-3:] == ["--", "sleep", "86400"], f"the sender still sleeps: {args[-3:]}")
    # (the reason in the pod status, the command in the pod): the kubelet ends the whole container at the limit, and then
    # only the status knows why.
    for reason, stub, want in (("", 'echo "oom_kill 2"', "oom_kill 2"), ("OOMKilled", "return 1", "the sender container ended: OOMKilled"),
                               ("", "return 1", "not readable")):
        script = (f"set -euo pipefail; NS=n POD=p; sleep() {{ :; }}; kubectl() {{ printf '%s' '{reason}'; }}\n"
                  f"in_pod() {{ {stub}; }}\n{function.group(0)}\nsender_memory")
        got = subprocess.run(["bash", "-c", script], capture_output=True, text=True).stdout.strip()
        check(got == want, f"sender_memory with status {reason!r} and {stub}: {got!r}")
    check(text.count("(sender memory events: $(sender_memory))") == 2, "both load steps report the sender's out-of-memory count when they fail")


def test_shell_helpers(tmp):
    # A pod that never becomes Ready returns a timeout from ap9_wait_new_pod (used by restarts.sh to record a stop
    # error and write JSON with pass false instead of exiting before the JSON).
    stub = os.path.join(tmp, "stub")
    os.makedirs(stub)
    k = os.path.join(stub, "kubectl")
    open(k, "w", encoding="utf-8").write("#!/bin/sh\ncase \"$*\" in *\"-o json\"*) echo '{\"items\":[]}' ;; esac\nexit 0\n")
    os.chmod(k, 0o755)
    env = dict(os.environ, PATH=stub + os.pathsep + os.environ["PATH"], NS="ambit-system", OUT=os.path.join(tmp, "out"))
    old = os.path.join(tmp, "out", "stress.json")
    os.makedirs(os.path.dirname(old), exist_ok=True)
    open(old, "w", encoding="utf-8").write('{"pass": true, "stale": true}\n')
    script = ("set -euo pipefail; source test/lib-ap9.sh; ap9_out_init stress; "
              "if ap9_wait_new_pod gateway old uid 1; then echo ready; exit 1; else echo timeout; fi")
    p = subprocess.run(["bash", "-c", script], cwd=ROOT, env=env, capture_output=True, text=True)
    check(p.returncode == 0 and "timeout" in p.stdout, f"ap9_wait_new_pod timeout: rc={p.returncode} out={p.stdout!r} err={p.stderr!r}")
    # With two collector pods, a surviving Ready pod that was there before the stop must not pass for the replacement:
    # OLD_UIDS is the output of ap9_pod_uids with two pods (one UID per line), so its newline-separated list must be read
    # as ids; the wait does not end at once and times out with no Ready pod set.
    stub2 = os.path.join(tmp, "stub2")
    os.makedirs(stub2)
    k2 = os.path.join(stub2, "kubectl")
    open(k2, "w", encoding="utf-8").write("""#!/bin/sh
case "$*" in
  *"get pods -l"*) echo '{"items":[
    {"metadata":{"name":"collector-survivor","uid":"u-survivor","creationTimestamp":"2026-01-02T00:00:00Z"},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}},
    {"metadata":{"name":"collector-deleted","uid":"u-deleted","creationTimestamp":"2026-01-01T00:00:00Z"},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}]}' ;;
  *"get pod collector-survivor"*"metadata.uid"*) echo u-survivor ;;
  *"get pod collector-survivor"*) echo True ;;
  *"get pod collector-deleted"*"metadata.uid"*) echo u-deleted ;;
  *"get pod collector-deleted"*) echo True ;;
esac
exit 0
""")
    os.chmod(k2, 0o755)
    env2 = dict(os.environ, PATH=stub2 + os.pathsep + os.environ["PATH"], NS="ambit-system", OUT=os.path.join(tmp, "out"))
    script = ("set -euo pipefail; source test/lib-ap9.sh; old_uids=$(ap9_pod_uids collector); "
              "[[ $(printf '%s\\n' \"$old_uids\" | wc -l | tr -d ' ') == 2 ]] || { echo bad-uids; exit 2; }; "
              "if ap9_wait_new_pod collector collector-deleted \"$old_uids\" 1; then echo ready:$AP9_READY_POD; exit 1; else echo timeout:${AP9_READY_POD:-none}; fi")
    p = subprocess.run(["bash", "-c", script], cwd=ROOT, env=env2, capture_output=True, text=True)
    check(p.returncode == 0 and "timeout:none" in p.stdout, f"ap9_wait_new_pod skips a surviving pod: rc={p.returncode} out={p.stdout!r} err={p.stderr!r}")
    check(not os.path.exists(old), "ap9_out_init removes an old suite JSON before the run")
    check(os.path.isdir(os.path.join(tmp, "out", "raw", "stress")), "ap9_out_init creates the raw directory")
    # A kubeconfig context that is not a local kind cluster is refused before any change.
    bad = os.path.join(tmp, "badstub")
    os.makedirs(bad)
    kb = os.path.join(bad, "kubectl")
    open(kb, "w", encoding="utf-8").write(
        "#!/bin/sh\ncase \"$*\" in *\"config current-context\"*) echo production ;; *\"config view\"*) echo https://prod.example.com:6443 ;; esac\nexit 0\n")
    os.chmod(kb, 0o755)
    kd = os.path.join(bad, "kind")
    open(kd, "w", encoding="utf-8").write("#!/bin/sh\necho production\n")
    os.chmod(kd, 0o755)
    env2 = dict(os.environ, PATH=bad + os.pathsep + os.environ["PATH"], KUBECONFIG="/dev/null")
    script2 = ("set -euo pipefail; fail() { echo \"FAIL $*\" >&2; exit 1; }; source test/lib-ap9.sh; ap9_require_kind_cluster; echo accepted")
    p2 = subprocess.run(["bash", "-c", script2], cwd=ROOT, env=env2, capture_output=True, text=True)
    check(p2.returncode != 0 and "kind cluster" in (p2.stdout + p2.stderr) and "accepted" not in p2.stdout,
          f"non-kind context refused: rc={p2.returncode} out={p2.stdout!r} err={p2.stderr!r}")


def test_mcp_probe_cases(tmp):
    cases = [
        ("wrong-id", '{"jsonrpc":"2.0","id":4,"result":{"content":[{"type":"text","text":"ok"}]}}',
         "does not match request id 3"),
        ("null-result", '{"jsonrpc":"2.0","id":3,"result":null}', "tool result is null"),
        ("truncated", '{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"ok"', "not JSON or SSE data"),
        ("empty-content", '{"jsonrpc":"2.0","id":3,"result":{"content":[]}}', "incomplete tool result"),
        ("wrong-version", '{"jsonrpc":"1.0","id":3,"result":{"content":[{"type":"text","text":"ok"}]}}', "JSON-RPC 2.0"),
    ]
    for name, body, want in cases:
        f = os.path.join(tmp, f"mcp-{name}.json")
        open(f, "w", encoding="utf-8").write(body)
        p = run_raw("mcp-check", "--file", f, "--id", "3")
        check(p.returncode == 1 and want in p.stdout, f"mcp-check {name}: rc={p.returncode} out={p.stdout!r}")
    # The wrong-ID case under SSE data lines does not fall through to another object either.
    f = os.path.join(tmp, "mcp-sse-wrong-id.txt")
    open(f, "w", encoding="utf-8").write('event: message\ndata: {"jsonrpc":"2.0","id":9,"result":{"content":[{"type":"text","text":"ok"}]}}\n\n')
    p = run_raw("mcp-check", "--file", f, "--id", "3")
    check(p.returncode == 1 and "does not match request id 3" in p.stdout, f"mcp-check SSE wrong id: {p.stdout!r}")


def test_crds_strict(tmp):
    # A failed or unreadable snapshot is invalid, never an empty baseline that accepts a populated cluster.
    failed = os.path.join(tmp, "crds-failed.json")
    open(failed, "w", encoding="utf-8").write(json.dumps({"crds": {}, "error": "kubectl get crd failed"}))
    d = ap9_report.crds_check(json.load(open(failed)), load(f"{FIX}/crds-after-ok.json"))
    check(d["valid"] is False and d["compatible"] is False and d["match"] is False
          and any("snapshot failed" in e or "has no CRDs" in e for e in d["errors"]), f"failed baseline invalid: {d}")
    out = os.path.join(tmp, "crds-failed-check.json")
    run("crds-check", "--before", failed, "--after", f"{FIX}/crds-after-ok.json", "--out", out)
    d = load(out)
    check(d["valid"] is False and d["compatible"] is False, "crds-check CLI refuses a failed baseline")
    out = os.path.join(tmp, "crds-unreadable-check.json")
    run("crds-check", "--before", os.path.join(tmp, "missing.json"), "--after", f"{FIX}/crds-after-ok.json", "--out", out)
    d = load(out)
    check(d["valid"] is False and d["compatible"] is False and any("cannot read" in e for e in d["errors"]),
          f"crds-check CLI refuses an unreadable baseline: {d}")
    # Expected CRDs: both snapshots must contain them.
    exp = os.path.join(tmp, "expected-crds.txt")
    open(exp, "w", encoding="utf-8").write("a.example.dev\nb.example.dev\nmissing.example.dev\n")
    out = os.path.join(tmp, "crds-expected-check.json")
    run("crds-check", "--before", f"{FIX}/crds-before.json", "--after", f"{FIX}/crds-after-ok.json",
        "--expected", exp, "--out", out)
    d = load(out)
    check(d["valid"] is False and d["compatible"] is False
          and any("missing expected CRD missing.example.dev" in e for e in d["errors"]),
          f"missing expected CRD fails: {d}")
    # Documentation text changes are compatible; a schema type change under properties.description is not.
    spec = {"versions": [{"name": "v1", "schema": {"openAPIV3Schema": {
        "type": "object", "description": "documentation one",
        "properties": {
            "description": {"type": "string", "description": "the field description text"},
            "name": {"type": "string", "description": "name docs"},
        }}}}]}

    def snap(s):
        raw = json.dumps(s, sort_keys=True, separators=(",", ":")).encode()
        struct = json.dumps(ap9_report.strip_crd_docs(s), sort_keys=True, separators=(",", ":")).encode()
        return {"crds": {"x.example.dev": {"spec_sha256": hashlib.sha256(raw).hexdigest(),
                                           "structure_sha256": hashlib.sha256(struct).hexdigest()}}}

    docs_only = copy.deepcopy(spec)
    docs_only["versions"][0]["schema"]["openAPIV3Schema"]["description"] = "documentation two"
    docs_only["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["description"]["description"] = "new field docs"
    d = ap9_report.crds_check(snap(spec), snap(docs_only))
    check(d["valid"] is True and d["compatible"] is True and d["changed"] == ["x.example.dev"]
          and d["structural_changes"] == [], f"description text changes only are compatible: {d}")
    type_changed = copy.deepcopy(spec)
    type_changed["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["description"]["type"] = "integer"
    d = ap9_report.crds_check(snap(spec), snap(type_changed))
    check(d["valid"] is True and d["compatible"] is False and d["structural_changes"] == ["x.example.dev"],
          f"a type change under properties.description is structural: {d}")
    props = ap9_report.strip_crd_docs(spec)["versions"][0]["schema"]["openAPIV3Schema"]["properties"]
    check("description" in props and "description" not in props["description"] and props["description"]["type"] == "string",
          f"properties.description schema kept without its doc text: {props}")


def test_crds_optional_field(tmp):
    # An added optional field is compatible; a removed field, a new required field, a changed type or a stricter
    # validation rule is not.
    cases = [
        ("crds-after-optional-added.json", True, []),
        ("crds-after-optional-removed.json", False, ["x.example.dev"]),
        ("crds-after-optional-required.json", False, ["x.example.dev"]),
        ("crds-after-optional-type-changed.json", False, ["x.example.dev"]),
        ("crds-after-optional-stricter-rule.json", False, ["x.example.dev"]),
    ]
    for fixture, ok, structural in cases:
        out = os.path.join(tmp, "crds-" + fixture)
        run("crds-check", "--before", f"{FIX}/crds-before-optional.json", "--after", f"{FIX}/{fixture}", "--out", out)
        d = load(out)
        check(d["valid"] is True and d["compatible"] is ok and d["structural_changes"] == structural,
              f"{fixture}: {d}")
        if ok:
            check(d["match"] is True and d["optional_additions"] == ["x.example.dev"]
                  and d["optional_fields"]["x.example.dev"]
                  and all(p.endswith("/properties/scopeAuthorization") for p in d["optional_fields"]["x.example.dev"]),
                  f"added optional field recorded: {d}")
        else:
            check(d["match"] is False and bool(d["structural_reasons"].get("x.example.dev")), f"refusal reason: {d}")


def test_crds_toolhive_vmcp(tmp):
    name = "virtualmcpservers.toolhive.stacklok.dev"
    out = os.path.join(tmp, "crds-toolhive-vmcp.json")
    run("crds-check", "--before", f"{FIX}/crds-toolhive-vmcp-0.80.0.json",
        "--after", f"{FIX}/crds-toolhive-vmcp-0.81.0.json", "--out", out)
    d = load(out)
    check(d["valid"] is True and d["compatible"] is True and d["match"] is True
          and d["structural_changes"] == [] and d["optional_additions"] == [name],
          f"real ToolHive 0.80.0 -> 0.81.0 VirtualMCPServer CRD is compatible: {d}")
    fields = d["optional_fields"].get(name, [])
    want = {
        "versions[0]/schema/openAPIV3Schema/properties/spec/properties/incomingAuth/properties/scopeAuthorization",
        "versions[0]/schema/openAPIV3Schema/properties/spec/properties/config/properties/incomingAuth/properties/scopeAuthorization",
        "versions[1]/schema/openAPIV3Schema/properties/spec/properties/incomingAuth/properties/scopeAuthorization",
        "versions[1]/schema/openAPIV3Schema/properties/spec/properties/config/properties/incomingAuth/properties/scopeAuthorization",
    }
    check(set(fields) == want, f"scopeAuthorization additions of the real CRD reported: {fields}")


def test_crds_validation_rules(tmp):
    # The added CEL rules of ToolHive 0.81.0 pass for every old object; an added rule with other forms, a rule on
    # an old or defaulted field, or a changed or removed old rule is refused.
    old_props = {
        "count": {"type": "integer"},
        "name": {"type": "string"},
        "parent": {"type": "object", "properties": {"old": {"type": "string"}}},
    }

    def spec(properties, required, rules=None):
        s = {"type": "object", "properties": properties}
        if required is not None:
            s["required"] = required
        if rules is not None:
            s["x-kubernetes-validations"] = rules
        return s

    def crd(spec_schema):
        return {
            "group": "x.example.dev",
            "names": {"kind": "X", "plural": "xs", "singular": "x"},
            "scope": "Namespaced",
            "versions": [{"name": "v1", "served": True, "storage": True, "schema": {"openAPIV3Schema": {
                "type": "object",
                "properties": {
                    "spec": spec_schema,
                    "status": {"type": "object", "properties": {"ready": {"type": "boolean"}}},
                }}}}]}

    def snap(structure):
        h = hashlib.sha256(json.dumps(structure, sort_keys=True, separators=(",", ":")).encode()).hexdigest()
        return {"crds": {"x.example.dev": {"spec_sha256": h, "structure_sha256": h, "structure": structure}}}

    def rule(text):
        return [{"rule": text, "message": "test rule"}]

    def old_schema(rules=None, required=("name",)):
        return spec(copy.deepcopy(old_props), list(required), rules)

    def new_field_schema(rule_text, new_field=None, required=("name",)):
        props = copy.deepcopy(old_props)
        props["new"] = new_field or {"type": "string"}
        return spec(props, list(required), rule(rule_text))

    def check_case(label, old_spec, new_spec, want):
        d = ap9_report.crds_check(snap(crd(old_spec)), snap(crd(new_spec)))
        check(d["valid"] is True and d["compatible"] is want, f"{label}: {d}")
        if want:
            check(d["optional_additions"] == ["x.example.dev"]
                  and d["optional_fields"]["x.example.dev"], f"{label}: added optional field recorded: {d}")
        else:
            check(d["structural_changes"] == ["x.example.dev"]
                  and bool(d["structural_reasons"].get("x.example.dev")), f"{label}: refusal reason: {d}")

    check(ap9_report.rule_parts("a || b || c") == ["a", "b", "c"], "rule_parts splits top-level alternatives")
    check(ap9_report.rule_parts("a || (b || c)") == ["a", "(b || c)"], "rule_parts keeps bracketed || together")
    check(ap9_report.rule_parts("a || 'x || y'") == ["a", "'x || y'"], "rule_parts keeps quoted || together")
    check(ap9_report.rule_parts("!has(self.new) || a ? b : c") == [], "rule_parts refuses a top-level ternary")

    # Accepted: the guard of a new optional field is the whole first alternative.
    check_case("new optional field guarded by !has(self.new)", old_schema(),
               new_field_schema("!has(self.new) || self.count >= 0"), True)
    parent_new = copy.deepcopy(old_props)
    parent_new["parent"]["properties"]["new"] = {"type": "string"}
    check_case("new optional child guarded by !has(self.parent) and !has(self.parent.new)", old_schema(),
               spec(parent_new, ["name"],
                    rule("!has(self.parent) || !has(self.parent.new) || self.parent.new == 'x'")), True)
    check_case("new optional child of a required parent needs no !has(self.parent)", old_schema(required=("name", "parent")),
               spec(parent_new, ["name", "parent"], rule("!has(self.parent.new) || self.parent.new == 'x'")), True)

    # Refused: a rule that can refuse an old object or lacks the guarded new-field form.
    check_case("new rule without a !has(...) part", old_schema(),
               new_field_schema("self.new == 'x'"), False)
    check_case("new rule guarding an old field", old_schema(),
               new_field_schema("!has(self.count) || self.new == 'x'"), False)
    check_case("new rule with && instead of ||", old_schema(),
               new_field_schema("!has(self.new) && self.count > 0"), False)
    check_case("new rule with a ternary after ||", old_schema(),
               new_field_schema("!has(self.new) || self.count > 0 ? true : false"), False)
    parent_optional = copy.deepcopy(old_props)
    parent_optional["parent"]["properties"]["new"] = {"type": "string"}
    check_case("new child of an optional parent without !has(self.parent)", old_schema(),
               spec(parent_optional, ["name"], rule("!has(self.parent.new) || self.parent.new == 'x'")), False)
    check_case("new field with a default and a !has(self.new) rule", old_schema(),
               new_field_schema("!has(self.new) || self.new == 'x'", {"type": "string", "default": "x"}), False)
    check_case("old rule changed", old_schema(rule("self.count >= 0")),
               spec(copy.deepcopy(old_props), ["name"], rule("self.count >= 1")), False)
    check_case("old rule changed to a guarded new-field rule", old_schema(rule("self.count >= 0")),
               new_field_schema("!has(self.new) || self.count >= 0"), False)
    check_case("old rule removed", old_schema(rule("self.count >= 0") + rule("self.name != ''")),
               old_schema(rule("self.count >= 0")), False)


def test_restarts_helpers(tmp):
    sql = ap9_report.restarts_match_sql(["aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"],
                                        "2026-12-16 00:00:00.000000", "2026-12-16 00:00:20.000000")
    check("'aaaaaaaaaaaaaaaa','bbbbbbbbbbbbbbbb'" in sql and "SELECT 'block'" in sql and "SELECT 'total'" in sql
          and "cccccccccccccccc" not in sql and "GROUP BY h" in sql,
          f"match SQL joins only the dispatched hashes in block and total statements: {sql[:300]}")
    try:
        ap9_report.restarts_match_sql(["not-a-hash"], "2026-12-16 00:00:00.000000", "2026-12-16 00:00:20.000000")
        check(False, "invalid hash accepted in match SQL")
    except ValueError:
        check(True, "invalid hash rejected in match SQL")
    parsed = ap9_report.parse_match_line("3\t2\t1\t1\t4\n")
    check(parsed == {"matched_rows": 3, "matched_distinct": 2, "duplicate_rows": 1, "duplicate_hashes": 1,
                     "unrelated_rows": 4}, f"old single match row parsed: {parsed}")
    parsed = ap9_report.parse_match_rows("block\t2\t2\t0\t0\t0\nblock\t1\t1\t0\t0\t0\ntotal\t0\t0\t0\t0\t7\n")
    check(parsed["matched_rows"] == 3 and parsed["matched_distinct"] == 3 and parsed["unrelated_rows"] == 4
          and parsed["total_nonempty_rows"] == 7 and parsed["blocks"] == 2, f"block/total rows aggregated: {parsed}")
    try:
        ap9_report.parse_match_rows("block\t1\t1\t0\t0\t0\n")
        check(False, "match rows without total accepted")
    except ValueError:
        check(True, "match rows without total rejected")
    # Point 1: 36,000 hashes (720 s at 50/s) produce blocks below the 128 KiB argument limit and the query-size limit,
    # and the block/total rows add up. No hash is in a command argument: the script goes to stdin.
    big = ["%016x" % (i + 1) for i in range(36000)]
    big_sql = ap9_report.restarts_match_sql(big, "2026-12-16 00:00:00.000000", "2026-12-16 00:00:20.000000", pad=600)
    blocks = [x for x in big_sql.split(";\n") if x.startswith("SELECT 'block'")]
    check(len(blocks) == 9 and len(big_sql) > 600000
          and max(len(x.encode()) for x in big_sql.split(";\n")) < 128 * 1024,
          f"36,000 hashes split into {len(blocks)} blocks below 128 KiB, script {len(big_sql)} bytes")
    check("INTERVAL 600 SECOND" in big_sql, "match SQL widens the window by the pad on both sides")
    try:
        ap9_report.restarts_match_sql(big[:10], "2026-12-16 00:00:00.000000", "2026-12-16 00:00:20.000000", pad=-1)
        check(False, "negative pad accepted")
    except ValueError:
        check(True, "negative pad rejected")
    big_out = "".join("block\t4000\t4000\t0\t0\t0\n" for _ in blocks) + "total\t0\t0\t0\t0\t36000\n"
    agg = ap9_report.parse_match_rows(big_out)
    check(agg["matched_rows"] == 36000 and agg["matched_distinct"] == 36000 and agg["unrelated_rows"] == 0
          and agg["blocks"] == 9, f"36,000-hash block rows add up: {agg}")
    big_matched = ap9_report.restarts_matched_sql(big, "2026-12-16 00:00:00.000000", "2026-12-16 00:00:20.000000", pad=600)
    mblocks = [x for x in big_matched.split(";\n") if x.startswith("SELECT 'block'")]
    check(len(mblocks) == 9 and max(len(x.encode()) for x in big_matched.split(";\n")) < 128 * 1024
          and "SELECT 'done', ''" in big_matched, "36,000 hashes in matched SQL are blocked and end with done")
    metrics = 'otelcol_exporter_queue_size{exporter="clickhouse"} 0\notelcol_exporter_in_flight_requests{exporter="clickhouse"} 0\n'
    d = ap9_report.collector_drained(metrics)
    check(d["available"] is True and d["drained"] is True, f"drained metrics: {d}")
    d = ap9_report.collector_drained('otelcol_exporter_queue_size{exporter="clickhouse"} 1\notelcol_exporter_in_flight_requests{exporter="clickhouse"} 0\n')
    check(d["available"] is True and d["drained"] is False, f"queue not empty: {d}")
    d = ap9_report.collector_drained('otelcol_exporter_queue_size{exporter="otlp"} 0\notelcol_exporter_in_flight_requests{exporter="otlp"} 0\n')
    check(d["available"] is False and d["drained"] is False, f"other exporter does not drain clickhouse: {d}")
    # The new queries validate their inputs and stay readable; the dispatch time next to a hash does not reach the IN list.
    ws, we = "2026-12-23 10:00:00.000000", "2026-12-23 10:00:40.000000"
    gaps_sql = ap9_report.restarts_gaps_sql(ws, we)
    check("ambit.kind'] = 'audit-gap'" in gaps_sql and "ambit.gap.id" in gaps_sql and "GROUP BY" in gaps_sql,
          f"gaps SQL reads audit-gap records: {gaps_sql[:200]}")
    console_sql = ap9_report.restarts_console_sql(ws, we)
    check("ambit.refusal.route'] = 'GET /api/keys'" in console_sql and "count()" in console_sql,
          f"console SQL counts our refusal records: {console_sql[:200]}")
    gaps_pad = ap9_report.restarts_gaps_sql(ws, we, pad=600)
    console_pad = ap9_report.restarts_console_sql(ws, we, pad=600)
    check("INTERVAL 600 SECOND" in gaps_pad and gaps_pad.count("INTERVAL 600 SECOND") == 2,
          "gap SQL widens the window by the pad on both sides")
    check("INTERVAL 600 SECOND" in console_pad and console_pad.count("INTERVAL 600 SECOND") == 2,
          "console SQL widens the window by the pad on both sides")
    for fn in (ap9_report.restarts_gaps_sql, ap9_report.restarts_console_sql):
        try:
            fn(ws, we, pad=-1)
            check(False, "negative pad accepted for gap/console SQL")
        except ValueError:
            check(True, "negative pad rejected for gap/console SQL")
    matched_sql = ap9_report.restarts_matched_sql(["aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"], ws, we)
    check("SELECT 'block'" in matched_sql and "IN ('aaaaaaaaaaaaaaaa','bbbbbbbbbbbbbbbb')" in matched_sql
          and "GROUP BY h" in matched_sql and "SELECT 'done'" in matched_sql,
          f"matched SQL returns the distinct hashes of the dispatched set: {matched_sql[:200]}")
    open(os.path.join(tmp, "dispatched-times.txt"), "w", encoding="utf-8").write(
        "aaaaaaaaaaaaaaaa\t2026-12-23T10:00:08.100Z\nbbbbbbbbbbbbbbbb 2026-12-23T10:00:09.000Z\n")
    check(ap9_report.read_dispatched(os.path.join(tmp, "dispatched-times.txt")) == ["aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"],
          "a sessions file with dispatch times gives the hashes to the match queries")
    gaps = ap9_report.parse_gaps_output("g1\tgateway\tunclean-stop\t2026-12-23T10:00:08Z\t2026-12-23T10:00:10Z\t2026-12-23 10:00:10.000000000\n")
    check(len(gaps) == 1 and gaps[0]["id"] == "g1" and gaps[0]["part"] == "gateway"
          and gaps[0]["reason"] == "unclean-stop", f"gap row parsed: {gaps}")
    check(ap9_report.parse_matched_output("block\taaaaaaaaaaaaaaaa\nblock\tbbbbbbbbbbbbbbbb\ndone\t\n") == ["aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"],
          "matched hash block/done lines parsed")
    try:
        ap9_report.parse_matched_output("block\taaaaaaaaaaaaaaaa\n")
        check(False, "matched rows without done accepted")
    except ValueError:
        check(True, "matched rows without done rejected")
    check(ap9_report.parse_console_output("5\t1\n") == {"records": 5, "suppressed": 1}, "console row parsed")
    try:
        ap9_report.parse_matched_output("not-a-hash\n")
        check(False, "invalid matched hash accepted")
    except ValueError:
        check(True, "invalid matched hash rejected")
    # Two collector pods: every pod must be drained; the one with the work decides (in any order).
    two = ('otelcol_exporter_queue_size{exporter="clickhouse",pod="a"} 0\n'
           'otelcol_exporter_in_flight_requests{exporter="clickhouse",pod="a"} 0\n'
           'otelcol_exporter_queue_size{exporter="clickhouse",pod="b"} 0\n'
           'otelcol_exporter_in_flight_requests{exporter="clickhouse",pod="b"} 0\n')
    d = ap9_report.collector_drained(two)
    check(d["available"] is True and d["drained"] is True and d["queue_size"] == 0, f"two drained collectors: {d}")
    one_busy = ('otelcol_exporter_queue_size{exporter="clickhouse",pod="a"} 0\n'
                'otelcol_exporter_in_flight_requests{exporter="clickhouse",pod="a"} 0\n'
                'otelcol_exporter_queue_size{exporter="clickhouse",pod="b"} 2\n'
                'otelcol_exporter_in_flight_requests{exporter="clickhouse",pod="b"} 1\n')
    d = ap9_report.collector_drained(one_busy)
    check(d["available"] is True and d["drained"] is False and d["queue_size"] == 2 and d["in_flight_requests"] == 1,
          f"one busy collector keeps the count unconfirmed: {d}")


def test_cluster_guard(tmp):
    stub = os.path.join(tmp, "guardstub")
    os.makedirs(stub)
    kubectl = os.path.join(stub, "kubectl")
    open(kubectl, "w", encoding="utf-8").write(
        "#!/bin/sh\n"
        "case \"$*\" in\n"
        "  \"config current-context\"*) echo \"${STUB_CTX:-kind-ambit}\"; exit 0 ;;\n"
        "  *\"config view\"*)\n"
        "    case \"$*\" in *ap9-kind-*) kind=1 ;; *) kind=0 ;; esac\n"
        "    case \"$*\" in\n"
        "      *\"cluster.server\"*) if [ \"$kind\" = 1 ]; then echo \"$STUB_KIND_SERVER\"; else echo \"$STUB_SEL_SERVER\"; fi ;;\n"
        "      *\"certificate-authority-data\"*) if [ \"$kind\" = 1 ]; then echo \"$STUB_KIND_CA\"; else echo \"$STUB_SEL_CA\"; fi ;;\n"
        "      *\"certificate-authority}\") echo ;;\n"
        "      *) echo \"apiVersion: v1\"; echo \"kind: Config\"; echo \"pinned: ${STUB_PIN:-yes}\" ;;\n"
        "    esac; exit 0 ;;\n"
        "esac\n"
        "exit 0\n")
    os.chmod(kubectl, 0o755)
    kind = os.path.join(stub, "kind")
    open(kind, "w", encoding="utf-8").write(
        "#!/bin/sh\n"
        "case \"$*\" in *\"get clusters\"*) echo \"${STUB_CLUSTERS:-ambit}\" ;;"
        " *\"get kubeconfig\"*) echo \"apiVersion: v1\" ;; esac\nexit 0\n")
    os.chmod(kind, 0o755)
    kb = os.path.join(tmp, "selected.kubeconfig")
    open(kb, "w", encoding="utf-8").write("apiVersion: v1\nkind: Config\n")
    wdir = os.path.join(tmp, "guardW")
    os.makedirs(wdir)
    base_env = dict(os.environ, PATH=stub + os.pathsep + os.environ["PATH"], KUBECONFIG=kb, W=wdir,
                    STUB_SEL_SERVER="https://127.0.0.1:1111", STUB_KIND_SERVER="https://127.0.0.1:1111",
                    STUB_SEL_CA="ca-one", STUB_KIND_CA="ca-one", STUB_PIN="pinned-yes")
    script = ("set -euo pipefail; fail() { echo \"FAIL $*\" >&2; exit 1; }; source test/lib-ap9.sh; "
              "ap9_require_kind_cluster; echo \"accepted ctx=$AP9_KUBECONTEXT cluster=$AP9_KIND_CLUSTER kubeconfig=$KUBECONFIG\"")

    def run_guard(env_extra):
        env = dict(base_env, **env_extra)
        return subprocess.run(["bash", "-c", script], cwd=ROOT, env=env, capture_output=True, text=True)

    p = run_guard({})
    check(p.returncode == 0 and "accepted ctx=kind-ambit cluster=ambit" in p.stdout, f"valid kind kubeconfig accepted: {p.stdout!r} {p.stderr!r}")
    pinned = [x for x in p.stdout.split() if x.startswith("kubeconfig=")]
    check(len(pinned) == 1 and "ap9-pinned-" in pinned[0] and os.path.exists(pinned[0].split("=", 1)[1]),
          f"the validated context is pinned in a private kubeconfig: {p.stdout!r}")
    if len(pinned) == 1:
        check("pinned-yes" in open(pinned[0].split("=", 1)[1], encoding="utf-8").read(), "pinned kubeconfig is the validated context")
    p = run_guard({"STUB_KIND_SERVER": "https://127.0.0.1:2222"})
    check(p.returncode != 0 and "does not match the kind cluster 'ambit'" in (p.stdout + p.stderr) and "accepted" not in p.stdout,
          f"context name with another kind endpoint is refused: {p.stdout!r} {p.stderr!r}")
    p = run_guard({"STUB_KIND_CA": "ca-two"})
    check(p.returncode != 0 and "CA of context kind-ambit does not match" in (p.stdout + p.stderr) and "accepted" not in p.stdout,
          f"mismatched CA is refused: {p.stdout!r} {p.stderr!r}")
    p = run_guard({"STUB_CTX": "production", "STUB_SEL_SERVER": "https://prod.example.com:6443", "STUB_SEL_CA": "ca-prod"})
    check(p.returncode != 0 and "context must be a kind cluster of this test" in (p.stdout + p.stderr) and "accepted" not in p.stdout,
          f"a non-kind context is refused after the nonempty file check: {p.stdout!r} {p.stderr!r}")

    # crictl kill: the selected pod's node must belong to the Kubernetes cluster and carry this kind cluster's label.
    cstub = os.path.join(tmp, "crictlstub")
    os.makedirs(cstub)
    open(os.path.join(cstub, "kubectl"), "w", encoding="utf-8").write(
        "#!/bin/sh\n"
        "case \"$*\" in\n"
        "  *\"containerStatuses[0].containerID\"*) echo \"containerd://abc123\" ;;\n"
        "  *\".spec.nodeName\"*) echo \"guard-node-1\" ;;\n"
        "  *\"get node guard-node-1\"*) exit 0 ;;\n"
        "  *\"get node other-node\"*) exit 1 ;;\n"
        "esac\nexit 0\n")
    os.chmod(os.path.join(cstub, "kubectl"), 0o755)
    docker_log = os.path.join(tmp, "docker.calls")
    open(os.path.join(cstub, "docker"), "w", encoding="utf-8").write(
        "#!/bin/sh\n"
        "echo \"$*\" >> \"$DOCKER_LOG\"\n"
        "if [ \"$1\" = inspect ] && [ \"$2\" = -f ]; then echo \"${STUB_NODE_LABEL:-ambit}\"; exit 0; fi\n"
        "exit 0\n")
    os.chmod(os.path.join(cstub, "docker"), 0o755)
    cscript = ("set -euo pipefail; fail() { echo \"FAIL $*\" >&2; exit 1; }; source test/lib-ap9.sh; "
               "NS=ambit-system; AP9_KIND_CLUSTER=ambit; ap9_crictl_kill pod-1")
    cenv = dict(os.environ, PATH=cstub + os.pathsep + os.environ["PATH"], DOCKER_LOG=docker_log)
    p = subprocess.run(["bash", "-c", cscript], cwd=ROOT, env=dict(cenv, STUB_NODE_LABEL="other"), capture_output=True, text=True)
    calls = open(docker_log, encoding="utf-8").read() if os.path.exists(docker_log) else ""
    check(p.returncode != 0 and "exec " not in calls, f"a node of another cluster is refused before docker exec: rc={p.returncode} calls={calls!r}")
    os.unlink(docker_log)
    p = subprocess.run(["bash", "-c", cscript], cwd=ROOT, env=dict(cenv, STUB_NODE_LABEL="ambit"), capture_output=True, text=True)
    calls = open(docker_log, encoding="utf-8").read() if os.path.exists(docker_log) else ""
    check(p.returncode == 0 and "exec guard-node-1" in calls,
          f"the node of the pod in this cluster: rc={p.returncode} calls={calls!r}")


def test_upgrade_templates(tmp):
    def workload(kind, name, labels, image="a:1", replicas=1, note="x"):
        return {"kind": kind, "metadata": {"name": name, "annotations": {"note": note}},
                "spec": {"replicas": replicas, "template": {"metadata": {"labels": labels},
                                                            "spec": {"containers": [{"name": "c", "image": image}]}}}}

    def lines(items, name="t"):
        out = os.path.join(tmp, name + ".tsv")
        p = subprocess.run([sys.executable, TOOL, "upgrade-templates", "--out", out], input=json.dumps({"items": items}),
                           capture_output=True, text=True)
        check(p.returncode == 0, f"upgrade-templates runs: {p.stderr}")
        with open(out, encoding="utf-8") as f:
            return [line.split("\t") for line in f.read().splitlines()]

    parts = [workload("Deployment", "ambit", {"gateway.networking.k8s.io/gateway-name": "ambit"}),
             workload("Deployment", "ambit-guard", {"app.kubernetes.io/name": "ambit-guard"}),
             workload("Deployment", "ambit-otel-collector", {"app.kubernetes.io/name": "ambit-otel-collector"}),
             workload("Deployment", "ambit-console", {"app.kubernetes.io/name": "ambit-console"}),
             workload("StatefulSet", "ambit-clickhouse", {"app": "clickhouse"}),
             workload("Deployment", "ambit-dex", {"app.kubernetes.io/name": "ambit-dex"})]
    got = lines(parts)
    check([(x[0], x[1]) for x in got] == [("clickhouse", "StatefulSet/ambit-clickhouse"), ("collector", "Deployment/ambit-otel-collector"),
                                          ("console", "Deployment/ambit-console"), ("gateway", "Deployment/ambit"),
                                          ("guard", "Deployment/ambit-guard")], f"one line per workload of a part: {got}")
    base = {x[0]: x[2] for x in got}
    outside = [workload("Deployment", "ambit-console", {"app.kubernetes.io/name": "ambit-console"}, replicas=3, note="y")]
    check(lines(outside)[0][2] == base["console"], "a change outside the pod template does not change the hash")
    image = [workload("Deployment", "ambit-console", {"app.kubernetes.io/name": "ambit-console"}, image="a:2")]
    check(lines(image)[0][2] != base["console"], "another image changes the hash")
    for what, change in (("an environment variable", lambda tpl: tpl["spec"]["containers"][0].update(env=[{"name": "A", "value": "1"}])),
                         ("a checksum annotation", lambda tpl: tpl["metadata"].update(annotations={"checksum/config": "abc"}))):
        other = workload("Deployment", "ambit-console", {"app.kubernetes.io/name": "ambit-console"})
        change(other["spec"]["template"])
        check(lines([other])[0][2] != base["console"], what + " changes the hash")
    reordered = json.loads(json.dumps(outside[0], sort_keys=True))
    reordered["spec"]["template"] = dict(reversed(list(reordered["spec"]["template"].items())))
    check(lines([reordered])[0][2] == base["console"], "the order of the keys does not change the hash")
    for bad in ("", "not json", "{}", '{"items": "x"}'):
        out = os.path.join(tmp, "bad.tsv")
        p = subprocess.run([sys.executable, TOOL, "upgrade-templates", "--out", out], input=bad, capture_output=True, text=True)
        check(p.returncode != 0 and not os.path.exists(out), f"upgrade-templates fails and writes no file on {bad!r}: {p.returncode}")


def main():
    with tempfile.TemporaryDirectory() as tmp:
        test_upgrade_templates(tmp)
        test_stress_sender(tmp)
        test_stop_rule(tmp)
        test_stress_writer(tmp)
        test_pods_aggregate(tmp)
        test_restarts_writer(tmp)
        test_restarts_rules(tmp)
        test_restarts_gap_ownership(tmp)
        test_restarts_gaps_before_the_suite(tmp)
        test_rollback_writer(tmp)
        test_upgrade_audit(tmp)
        test_controller_fields(tmp)
        test_parsers_and_crds(tmp)
        test_shell_helpers(tmp)
        test_mcp_probe_cases(tmp)
        test_crds_strict(tmp)
        test_crds_optional_field(tmp)
        test_crds_toolhive_vmcp(tmp)
        test_crds_validation_rules(tmp)
        test_restarts_helpers(tmp)
        test_cluster_guard(tmp)
    if fails:
        print(f"FAIL ap9_report_test: {fails} of {checks} checks failed")
        sys.exit(1)
    print(f"PASS ap9_report_test ({checks} checks)")


if __name__ == "__main__":
    main()
