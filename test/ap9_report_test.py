#!/usr/bin/env python3
"""Tests of the AP9 JSON writers and of the stop rule of the stress suite, with recorded inputs in test/ap9/."""
import json
import os
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
TOOL = os.path.join(ROOT, "test", "ap9_report.py")
FIX = os.path.join(ROOT, "test", "ap9")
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


def test_stop_rule():
    check(run("stress-verdict", "--stats", f"{FIX}/load-pass.json") == "pass", "passing step gives pass")
    check(run("stress-verdict", "--stats", f"{FIX}/load-ok-boundary.json") == "pass", "1 % and 1000 ms exactly pass")
    out = run("stress-verdict", "--stats", f"{FIX}/load-fail-error.json")
    check(out.startswith("fail:") and "error rate 2.50% is over 1%" in out and "p99" not in out, f"error-rate step fails: {out}")
    out = run("stress-verdict", "--stats", f"{FIX}/load-fail-p99.json")
    check(out.startswith("fail:") and "p99 1500.0 ms is over 1000 ms" in out and "error rate" not in out, f"p99 step fails: {out}")
    out = run("stress-verdict", "--stats", f"{FIX}/load-fail-both.json")
    check(out.startswith("fail:") and "error rate 10.00%" in out and "p99 1200.0 ms" in out, f"both rules fail: {out}")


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
    check(q["calls_sent"] == 200 and q["records_stored"] == 200 and q["lost_records"] == 0 and q["passed"] is True,
          f"quiet run: {q}")
    check(d["totals"]["lost_records"] == 1020 and d["totals"]["calls_sent"] == 2000,
          f"stop totals: {d['totals']}")
    s = d["stops"][0]
    check(s["calls_sent"] == 2000 and s["records_stored"] == 980 and s["lost_records"] == 1020
          and s["extra_records"] == 0 and s["lost_answered_records"] == 1015,
          f"stop counts: {s}")
    check(s["answered"] == 1995 and s["not_answered"] == 5, f"answered/not answered: {s['answered']} {s['not_answered']}")
    check(s["statuses"] == {"0": 5, "200": 1990, "502": 5}, f"status counts: {s['statuses']}")
    check(s["run_id_hash"] == "fedcba9876543210" and s["ready_after_seconds"] == 8.5, "run hash and ready time")
    check(s["by_path"]["llm-key"]["calls_sent"] == 1500 and s["by_path"]["mcp-mask"]["calls_sent"] == 500, "by path counts")
    check("#394" in d["explanations"]["console_shutdown_issue_394"]
          and "AmbitConsoleAuditSendFailed" in d["explanations"]["console_shutdown_issue_394"],
          "console shutdown behaviour #394 is explained")

    out2 = os.path.join(tmp, "restarts-bad.json")
    run("restarts", "--manifest", f"{FIX}/restarts-manifest.tsv", "--stats", f"{FIX}/restarts-stats.tsv",
        "--counts", f"{FIX}/restarts-counts-bad.tsv", "--meta", f"{FIX}/meta-restarts.json", "--out", out2)
    d2 = load(out2)
    common(d2, "restarts")
    check(d2["pass"] is False and "quiet run lost 1 of 200 audit records" in d2["reason"],
          f"a quiet run with lost records is pass false: {d2['reason']}")


def test_rollback_writer(tmp):
    out = os.path.join(tmp, "rollback.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-ok.tsv", "--meta", f"{FIX}/meta-rollback.json",
        "--extra", f"{FIX}/rollback-extra.json", "--out", out)
    d = load(out)
    common(d, "rollback")
    check(d["pass"] is True and d["reason"] == "", "rollback pass true")
    check(d["previous"]["chart_version"] == "0.8.2", "previous version recorded")
    check(d["rollback"]["order"] == ["ambit", "ambit-crds"] and d["rollback"]["crds_revision"] == 1, "rollback order recorded")
    check(len(d["checks"]) == 12 and d["phases"]["after_upgrade"]["passed"] is True, "checks and phases")
    out2 = os.path.join(tmp, "rollback-fail.json")
    run("rollback", "--checks", f"{FIX}/rollback-checks-fail.tsv", "--meta", f"{FIX}/meta-rollback.json", "--out", out2)
    d2 = load(out2)
    common(d2, "rollback")
    check(d2["pass"] is False and "after_rollback: approved_tools_unchanged" in d2["reason"],
          f"rollback failure reason: {d2['reason']}")
    check(d2["reason"] == "after_rollback: approved_tools_unchanged", f"failed phase and check named: {d2['reason']}")
    out3 = os.path.join(tmp, "rollback-missing.json")
    missing = os.path.join(tmp, "checks-missing.tsv")
    with open(missing, "w", encoding="utf-8") as f:
        f.write("before_upgrade\tmodel_call\ttrue\tok\n")
    run("rollback", "--checks", missing, "--meta", f"{FIX}/meta-rollback.json", "--out", out3)
    d3 = load(out3)
    check(d3["pass"] is False and "phase after_upgrade did not run" in d3["reason"]
          and "phase after_rollback did not run" in d3["reason"], f"missing phases named: {d3['reason']}")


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


def main():
    with tempfile.TemporaryDirectory() as tmp:
        test_stop_rule()
        test_stress_writer(tmp)
        test_pods_aggregate(tmp)
        test_restarts_writer(tmp)
        test_rollback_writer(tmp)
        test_controller_fields(tmp)
    if fails:
        print(f"FAIL ap9_report_test: {fails} of {checks} checks failed")
        sys.exit(1)
    print(f"PASS ap9_report_test ({checks} checks)")


if __name__ == "__main__":
    main()
