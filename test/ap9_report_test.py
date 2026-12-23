#!/usr/bin/env python3
"""Tests of the AP9 JSON writers, parsers and of the stop rule of the stress suite, with recorded inputs in test/ap9/."""
import copy
import hashlib
import json
import os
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
    check(d["pass"] is True and d["reason"] == "", "restarts pass true")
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
    check("'aaaaaaaaaaaaaaaa','bbbbbbbbbbbbbbbb'" in sql and "unrelated_rows" in sql
          and "duplicate_hashes" in sql and "cccccccccccccccc" not in sql and "GROUP BY h" in sql,
          f"match SQL joins only the dispatched hashes: {sql[:300]}")
    try:
        ap9_report.restarts_match_sql(["not-a-hash"], "2026-12-16 00:00:00.000000", "2026-12-16 00:00:20.000000")
        check(False, "invalid hash accepted in match SQL")
    except ValueError:
        check(True, "invalid hash rejected in match SQL")
    parsed = ap9_report.parse_match_line("3\t2\t1\t1\t4\n")
    check(parsed == {"matched_rows": 3, "matched_distinct": 2, "duplicate_rows": 1, "duplicate_hashes": 1,
                     "unrelated_rows": 4}, f"match row parsed: {parsed}")
    metrics = 'otelcol_exporter_queue_size{exporter="clickhouse"} 0\notelcol_exporter_in_flight_requests{exporter="clickhouse"} 0\n'
    d = ap9_report.collector_drained(metrics)
    check(d["available"] is True and d["drained"] is True, f"drained metrics: {d}")
    d = ap9_report.collector_drained('otelcol_exporter_queue_size{exporter="clickhouse"} 1\notelcol_exporter_in_flight_requests{exporter="clickhouse"} 0\n')
    check(d["available"] is True and d["drained"] is False, f"queue not empty: {d}")
    d = ap9_report.collector_drained('otelcol_exporter_queue_size{exporter="otlp"} 0\notelcol_exporter_in_flight_requests{exporter="otlp"} 0\n')
    check(d["available"] is False and d["drained"] is False, f"other exporter does not drain clickhouse: {d}")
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


def main():
    with tempfile.TemporaryDirectory() as tmp:
        test_stop_rule(tmp)
        test_stress_writer(tmp)
        test_pods_aggregate(tmp)
        test_restarts_writer(tmp)
        test_rollback_writer(tmp)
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
