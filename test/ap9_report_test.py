#!/usr/bin/env python3
"""Tests of the AP9 JSON writers, parsers and of the stop rule of the stress suite, with recorded inputs in test/ap9/."""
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
    # The sender could not sustain the requested rate: a failed step with the sender reason.
    stats = load(f"{FIX}/load-pass.json")
    stats["sender"] = {"planned": 1000, "offered": 600, "achieved_rate": 60.0, "max_lag_ms": 1500.0, "p99_lag_ms": 1200.0, "sustained": False}
    f = os.path.join(tmp, "load-sender-unsustained.json")
    with open(f, "w", encoding="utf-8") as fh:
        json.dump(stats, fh)
    out = run("stress-verdict", "--stats", f)
    check(out.startswith("fail:") and "sender could not sustain" in out, f"unsustained sender fails: {out}")
    stats["sender"] = {"planned": 1000, "offered": 1000, "achieved_rate": 50.0, "max_lag_ms": 10.0, "p99_lag_ms": 5.0, "sustained": True}
    with open(f, "w", encoding="utf-8") as fh:
        json.dump(stats, fh)
    check(run("stress-verdict", "--stats", f) == "pass", "sustained sender passes")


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

    # A step whose sender did not sustain the rate fails with the sender reason and the sender stats are kept.
    bad = load(f"{FIX}/load-pass.json")
    bad["sender"] = {"planned": 1000, "offered": 700, "achieved_rate": 35.0, "max_lag_ms": 1200.0, "p99_lag_ms": 900.0, "sustained": False}
    badf = os.path.join(tmp, "load-sender-bad.json")
    with open(badf, "w", encoding="utf-8") as fh:
        json.dump(bad, fh)
    manifest = os.path.join(tmp, "stress-sender.tsv")
    with open(manifest, "w", encoding="utf-8") as f:
        f.write(f"llm-key\t50\t{badf}\t{FIX}/pods-ok.json\t20\n")
    out2 = os.path.join(tmp, "stress-sender.json")
    run("stress", "--manifest", manifest, "--meta", f"{FIX}/meta-stress.json", "--out", out2)
    d2 = load(out2)
    check(d2["paths"]["llm-key"]["steps"][0]["passed"] is False
          and any("sender could not sustain" in r for r in d2["paths"]["llm-key"]["steps"][0]["fail_reasons"])
          and d2["paths"]["llm-key"]["steps"][0]["sender"]["sustained"] is False, "unsustained sender step fails")
    check(d2["paths"]["llm-key"]["last_passed_rate"] is None and d2["paths"]["llm-key"]["first_failed_rate"] == 50,
          "unsustained sender at first rate gives breaking point at 50")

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
    check(s["calls_sent"] == 2000 and s["records_stored"] == 990 and s["records_distinct"] == 970
          and s["missing_records"] == 1030 and s["duplicate_records"] == 20 and s["lost_records"] == 1030
          and s["extra_distinct_records"] == 0 and s["lost_answered_records"] == 1025,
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
          and d4["quiet"]["query_errors"] == 3, f"unconfirmed count: {d4['quiet']}")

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
    if fails:
        print(f"FAIL ap9_report_test: {fails} of {checks} checks failed")
        sys.exit(1)
    print(f"PASS ap9_report_test ({checks} checks)")


if __name__ == "__main__":
    main()
