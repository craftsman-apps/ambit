#!/usr/bin/env python3
"""Tests for hack/proven-report.py with recorded inputs (hack/testdata/proven/, trimmed from release-proof run 50300586887,
a real Scorecard answer, a real CodeQL alert list and a real run of hack/versions.py). No cluster and no network."""
import contextlib
import copy
import importlib.util
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import atexit

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = os.path.join(HERE, "testdata", "proven")
SCRIPT = os.path.join(HERE, "proven-report.py")
COMMIT = "9c1689a55fd4ef78398d9b9104443a8867385efe"

spec = importlib.util.spec_from_file_location("proven_report", SCRIPT)
pr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pr)


def args(**over):
    """Every input present (the clean copy of the recorded run, a passing badge, no CodeQL alert, a full release folder); a test overrides one."""
    base = dict(version="0.9.0", commit=COMMIT, date="2027-01-20", repo="craftsman-apps/ambit", proof_dir=os.path.join(DATA, "proof"),
                scan_summary=os.path.join(CLEAN, "scan", "scan-summary.json"), scan_dir=os.path.join(CLEAN, "scan"),
                versions=os.path.join(DATA, "versions.json"), release_dir=os.path.join(CLEAN, "rel"), supply_chain_result="success",
                image_digest="sha256:" + "a" * 64, chart_digest=["ambit=sha256:" + "b" * 64, "ambit-crds=sha256:" + "c" * 64],
                scorecard=os.path.join(DATA, "scorecard.json"), best_practices=os.path.join(CLEAN, "bp.json"), codeql=os.path.join(CLEAN, "cq.json"),
                allow_not_run=None, raw_dir=None, out=None)
    base.update(over)
    return type("A", (), base)()


def release_dir(root, with_charts_bundles=True):
    d = os.path.join(root, "rel")
    os.makedirs(d)
    for a in ("ambit_linux_amd64.tar.gz", "ambit_linux_arm64.tar.gz", "ambit_darwin_amd64.tar.gz", "ambit_darwin_arm64.tar.gz", "ambit_windows_amd64.zip", "ambit_windows_arm64.zip"):
        for n in (a, a + ".sbom.json", a + ".sigstore.json", a + ".sbom.json.sigstore.json"):
            open(os.path.join(d, n), "w").close()
    for n in ("checksums.txt", "ambit-console_0.9.0_linux_amd64.sbom.json", "ambit-console_0.9.0_linux_arm64.sbom.json", "crds.yaml", "quickstart.yaml", "kind-cluster.yaml"):
        open(os.path.join(d, n), "w").close()
        open(os.path.join(d, n + ".sigstore.json"), "w").close()
    return d


def write(path, doc):
    with open(path, "w", encoding="utf-8") as f:
        json.dump(doc, f)


def load(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def make_clean():
    """The recorded inputs in one folder: the scan summary of the release run of v0.9.0-rc.2 (made with --release, 0 hits without a statement,
    46 hits of 34 "affected" statements accepted by approved release exceptions), a passing badge, no CodeQL alert, a full release folder."""
    root = tempfile.mkdtemp()
    atexit.register(shutil.rmtree, root, True)
    shutil.copytree(os.path.join(DATA, "scan"), os.path.join(root, "scan"))
    write(os.path.join(root, "bp.json"), [{"badge_level": "passing", "baseline_badge_level": "baseline-1", "badge_percentage_0": 100, "url": "https://www.bestpractices.dev/projects/1"}])
    write(os.path.join(root, "cq.json"), [])
    release_dir(root)
    return root


CLEAN = make_clean()


class Full(unittest.TestCase):
    """Every input present: every section has a value, and the strip has the eight marks of round 5."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        self.report = pr.build(args())
        self.by = {c["id"]: c for c in self.report["checks"]}

    def test_every_check_has_a_value_and_none_is_not_run(self):
        self.assertEqual([c["id"] for c in self.report["checks"] if c["status"] == "not_run"], [])
        for c in self.report["checks"]:
            self.assertTrue(c["value"], c["id"])
            self.assertIn(c["group"], ("secure", "measured", "reliable", "current"))
        self.assertEqual(len(self.report["checks"]), 16)

    def test_the_release_fields_and_the_runner(self):
        r = self.report
        self.assertEqual((r["schema"], r["version"], r["tag"], r["commit"], r["date"]), ("ambit.proven-report/v1", "0.9.0", "v0.9.0", COMMIT, "2027-01-20"))
        self.assertEqual(r["result"], "passed with warnings")  # a part behind its line (ClickHouse) and lost audit records while pods were stopped
        self.assertEqual(r["blocking"], [])
        m = r["measuredOn"]
        self.assertEqual(m["label"], "measured on a GitHub-hosted runner")
        self.assertEqual((m["memoryGiB"], m["kubernetes"]), (16, "v1.37.0"))
        self.assertIn("AMD EPYC 7763", m["cpu"])
        self.assertTrue(m["run"].endswith("/50300586887"))

    def test_an_old_rollback_report_says_the_upgrade_audit_was_not_measured(self):
        c = self.by["rollback"]
        self.assertFalse(c["detail"]["upgradeAudit"]["measured"])
        self.assertIn("Upgrade audit: not measured in this report", c["summary"])
        self.assertIn("upgrade audit: not measured", c["detail"]["notMeasured"])
        self.assertEqual(c["status"], "warn")

    def test_the_strip_has_the_eight_marks_in_order_with_the_launch_wording(self):
        got = [(m["id"], m["value"]) for m in self.report["marks"]]
        self.assertEqual(got, [("scorecard", "Score 6.6 / 10"), ("bestpractices", "Passing, Baseline 1"), ("slsa", "Build L3"),
                               ("sigstore", "Image, CLI, charts"), ("trivy", "Ambit's own image: 0 Critical, 0 High"),
                               ("govulncheck", "0 reachable"), ("kubescape", "Score 89 %"), ("owasp-agentic", "8 of 10 tested")])
        self.assertLessEqual(len(self.report["marks"]), 8)
        for m in self.report["marks"]:
            self.assertEqual(set(m), {"id", "label", "value", "detail", "href"})
            self.assertTrue(m["href"].startswith("/proven#"))
        self.assertEqual(self.report["marks"][-1]["href"], "/proven#ai")

    def test_added_time_is_the_candidate_minus_the_direct_baseline(self):
        rows = {(r["case"], r["rate"]): r for r in self.by["added"]["detail"]["added"]}
        self.assertEqual(rows[("llm-key", 10)]["p50_ms"], 1.5)  # 6.0 - 4.5 (bench/candidate/summary.md of the run)
        self.assertEqual(rows[("mcp-mask", 50)]["p50_ms"], 4.5)
        self.assertEqual(self.by["added"]["value"], "1.4 ms added to a model call (median)")

    def test_the_recorded_run_is_not_comparable_because_its_direct_baselines_moved(self):
        """Release-proof run 50300586887 measured the previous release on cluster 1 and the candidate on cluster 2. The direct baselines
        (no Ambit in the path) went from 2.3 to 8.6 ms at the 99th percentile (mcp-direct at 50 requests per second) and from 3.2 to 4.5 ms at
        the median (llm-direct at 10), so no row of the comparison is shown, and each says why with the direct numbers."""
        c = self.report["comparison"]
        self.assertEqual((c["previous"], c["rows"]), ("0.8.3", []))
        got = {(n["baseline"], n["rate"]): n for n in c["notComparable"]}
        self.assertEqual(sorted(got), [("llm-direct", 10), ("llm-direct", 50), ("mcp-direct", 10), ("mcp-direct", 50)])
        n = got[("mcp-direct", 50)]
        self.assertEqual((n["previous"], n["candidate"]), ({"p50_ms": 1.5, "p99_ms": 2.3}, {"p50_ms": 1.8, "p99_ms": 8.6}))
        self.assertEqual(n["cases"], ["mcp-mask", "mcp-compress"])
        self.assertIn("mcp-direct (the same requests without Ambit)", n["reason"])
        self.assertIn("99th percentile 2.3 ms against 8.6 ms", n["reason"])
        self.assertIn("Ambit is not in that path", n["reason"])
        self.assertEqual(got[("llm-direct", 10)]["cases"], ["llm-jwt", "llm-key"])
        self.assertEqual(self.by["added"]["status"], "pass")  # the added time of this release is its own measurement; only the comparison is withheld

    def test_a_99th_percentile_needs_the_recorded_lateness_of_the_sender(self):
        """The recorded run has no sender lag (it is from before the bench recorded it): the median is shown, the 99th percentile is not."""
        row = next(r for r in self.by["added"]["detail"]["added"] if r["case"] == "mcp-mask" and r["rate"] == 50)
        self.assertEqual(row["p50_ms"], 4.5)
        self.assertIsNone(row["p99_ms"])
        self.assertIn("was not recorded", row["p99Reason"])

    def test_each_part_is_listed_once_and_ambits_own_parts_are_left_out(self):
        names = [v["name"] for v in self.report["versions"]]
        self.assertEqual(len(names), len(set(names)))
        self.assertEqual(names.count("ToolHive operator"), 1)
        self.assertEqual(names.count("ToolHive registry API"), 1)
        self.assertNotIn("Ambit console", names)
        self.assertEqual(len(names), 21)  # 24 recorded rows: 2 listed twice, 1 of Ambit
        self.assertEqual(self.by["versions"]["value"], "18 of 19 checked parts on the newest patch of their line")
        self.assertEqual((self.by["versions"]["detail"]["ownPartsLeftOut"], self.by["versions"]["detail"]["notChecked"]), (1, 2))

    def test_attack_counts_and_the_link_to_the_docs(self):
        a = self.report["attack"]
        self.assertEqual(a["docs"], "/docs/attack-tests")
        got = {x["id"]: (x["tested"], x["total"]) for x in a["lists"]}
        self.assertEqual(got["owasp-agentic"], (8, 10))
        self.assertEqual(got["mitre-atlas"], (30, 47))

    def test_reliable_and_measured_rows(self):
        self.assertEqual(self.by["stress"]["value"], "200 requests per second")
        self.assertEqual(len(self.by["restarts"]["detail"]["stops"]), 7)
        self.assertEqual(self.by["rollback"]["detail"]["phases"], {"after_rollback": True, "after_upgrade": True, "before_upgrade": True})

    def test_not_covered_names_gateway_api_next_and_the_audit_later(self):
        got = [(n["title"], n["when"]) for n in self.report["notCovered"]]
        self.assertEqual(got, [("Gateway API conformance", "Next"), ("Independent security audit", "Later")])

    def test_the_trivy_card_says_what_each_number_counts(self):
        d = self.by["trivy"]["detail"]
        self.assertEqual((d["hits"], d["reports"], d["explainedFindings"], d["remainingCriticalHigh"], d["acceptedAffected"]), (350, 26, 350, 0, 46))
        self.assertEqual(d["explainedDistinct"], 89)

    def test_the_restarts_check_warns_for_lost_records_and_shows_its_pass_rule(self):
        c = self.by["restarts"]
        self.assertEqual(c["status"], "warn")
        self.assertEqual(c["reason"], "150 audit records lost while collector was stopped; 32 audit records lost while container-gateway was stopped")
        self.assertEqual(c["detail"]["lost"], [{"stop": "collector", "records": 150}, {"stop": "container-gateway", "records": 32}])
        self.assertEqual(c["detail"]["failedCalls"], [{"stop": "guard", "calls": 39}, {"stop": "container-gateway", "calls": 25}])
        self.assertIn("does not fail for failed calls or lost audit records", c["detail"]["passRule"])
        self.assertEqual(c["value"], "7 stops under load")

    def test_scorecard_and_best_practices_have_no_gate(self):
        for cid in ("scorecard", "bestpractices"):
            self.assertEqual((self.by[cid]["status"], self.by[cid]["gate"]), ("info", False))


class Fair(unittest.TestCase):
    """The comparison with the previous release (package BF): shown only for baselines that agree, and a 99th percentile only from
    a sender that was on time. The recorded summary is changed per test: both releases get the same direct baselines, and a sender lag."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        shutil.copytree(os.path.join(DATA, "proof"), os.path.join(self.tmp, "proof"))
        self.proof = os.path.join(self.tmp, "proof")
        self.path = os.path.join(self.proof, "summary.json")
        doc = load(self.path)
        bench = doc["bench"]
        for key, cell in bench["candidate"].items():  # the candidate ran on the same cluster: the same direct baselines as the previous release
            if key.endswith("direct@10") or key.endswith("direct@50"):
                cell.update({m: bench["previous"][key][m] for m in ("p50_ms", "p95_ms", "p99_ms")})
        for which in ("previous", "candidate"):
            for cell in bench[which].values():
                cell.update(lag_p50_ms=0.6, lag_p99_ms=1.1, node_cpu_mean_pct=40, node_cpu_max_pct=60)
        self.doc = doc

    def build(self):
        write(self.path, self.doc)
        r = pr.build(args(proof_dir=self.proof))
        return r, {c["id"]: c for c in r["checks"]}

    def test_agreeing_baselines_and_an_on_time_sender_show_every_row_with_its_99th_percentile(self):
        r, by = self.build()
        c = r["comparison"]
        self.assertEqual(c["notComparable"], [])
        self.assertEqual(len(c["rows"]), 8)  # 4 cases x 2 rates
        row = next(x for x in c["rows"] if x["case"] == "mcp-mask" and x["rate"] == 50)
        self.assertEqual((row["previous"]["p99_ms"], row["candidate"]["p99_ms"]), (5.0, 41.9))  # 7.3 - 2.3 and 44.2 - 2.3: the same direct baseline
        self.assertNotIn("p99Reason", row)
        self.assertIn("late by at most 2.0 ms", c["rule"])
        self.assertTrue(all(x["p99_ms"] is not None for x in by["added"]["detail"]["added"]))
        self.assertEqual(by["added"]["detail"]["noise"]["senderLagP99Ms"]["candidate"]["llm-key@10"], 1.1)

    def test_baselines_inside_the_limits_agree(self):
        """Just inside: a median 10 % apart and a 99th percentile 25 % apart; and the floors: 0.2 ms at the median, 0.5 ms at the 99th percentile."""
        cand, prev = self.doc["bench"]["candidate"], self.doc["bench"]["previous"]
        cand["llm-direct@10"].update(p50_ms=round(prev["llm-direct@10"]["p50_ms"] * 1.10, 2), p99_ms=round(prev["llm-direct@10"]["p99_ms"] * 1.25, 2))  # 3.2 -> 3.52, 4.9 -> 6.12
        cand["mcp-direct@10"].update(p50_ms=prev["mcp-direct@10"]["p50_ms"] + 0.2, p99_ms=prev["mcp-direct@10"]["p99_ms"] + 0.5)  # 1.6 -> 1.8, 2.4 -> 2.9: 12 % and 21 %
        r, _ = self.build()
        self.assertEqual([n for n in r["comparison"]["notComparable"] if n["rate"] == 10], [])

    def test_a_baseline_just_outside_the_limits_is_not_comparable_and_names_the_direct_numbers(self):
        cand, prev = self.doc["bench"]["candidate"], self.doc["bench"]["previous"]
        cand["llm-direct@50"].update(p99_ms=5.9)  # 4.5 -> 5.9 (+1.4 ms, 31 %)
        r, _ = self.build()
        c = r["comparison"]
        self.assertEqual([(n["baseline"], n["rate"]) for n in c["notComparable"]], [("llm-direct", 50)])
        self.assertEqual({(x["case"], x["rate"]) for x in c["rows"]}, {(case, rate) for case in ("llm-jwt", "llm-key", "mcp-mask", "mcp-compress") for rate in (10, 50)} - {("llm-jwt", 50), ("llm-key", 50)})
        n = c["notComparable"][0]
        self.assertEqual((n["previous"]["p99_ms"], n["candidate"]["p99_ms"]), (4.5, 5.9))
        self.assertIn("99th percentile 4.5 ms against 5.9 ms (more than 25 % apart)", n["reason"])
        self.assertNotIn("median", n["reason"])

    def test_a_median_that_moved_makes_the_baseline_not_comparable_even_when_the_tail_agrees(self):
        self.doc["bench"]["candidate"]["mcp-direct@10"]["p50_ms"] = 2.0  # 1.6 -> 2.0: 25 % and 0.4 ms
        r, _ = self.build()
        n = r["comparison"]["notComparable"][0]
        self.assertEqual((n["baseline"], n["rate"], n["cases"]), ("mcp-direct", 10, ["mcp-mask", "mcp-compress"]))
        self.assertIn("median 1.6 ms against 2.0 ms (more than 10 % apart)", n["reason"])
        self.assertNotIn("99th percentile", n["reason"])

    def test_a_late_sender_hides_the_99th_percentile_of_its_cells_and_keeps_the_median(self):
        self.doc["bench"]["candidate"]["mcp-mask@50"]["lag_p99_ms"] = 2.5
        r, by = self.build()
        row = next(x for x in r["comparison"]["rows"] if x["case"] == "mcp-mask" and x["rate"] == 50)
        self.assertEqual((row["previous"]["p99_ms"], row["candidate"]["p99_ms"]), (None, None))
        self.assertIsNotNone(row["candidate"]["p50_ms"])
        self.assertIn("late by 2.5 ms at the 99th percentile in mcp-mask@50", row["p99Reason"])
        added = next(x for x in by["added"]["detail"]["added"] if x["case"] == "mcp-mask" and x["rate"] == 50)
        self.assertIsNone(added["p99_ms"])
        self.assertIsNotNone(added["p50_ms"])
        other = next(x for x in r["comparison"]["rows"] if x["case"] == "mcp-compress" and x["rate"] == 50)
        self.assertIsNotNone(other["candidate"]["p99_ms"])

    def test_a_late_sender_of_the_direct_baseline_hides_the_99th_percentile_of_every_case_that_uses_it(self):
        self.doc["bench"]["previous"]["llm-direct@10"]["lag_p99_ms"] = 2.5
        r, _ = self.build()
        rows = {(x["case"], x["rate"]): x for x in r["comparison"]["rows"]}
        self.assertIsNone(rows[("llm-jwt", 10)]["candidate"]["p99_ms"])
        self.assertIsNone(rows[("llm-key", 10)]["previous"]["p99_ms"])
        self.assertIsNotNone(rows[("llm-key", 50)]["candidate"]["p99_ms"])

    def test_the_lag_limit_itself_is_allowed(self):
        self.doc["bench"]["candidate"]["llm-key@10"]["lag_p99_ms"] = 2.0
        r, _ = self.build()
        self.assertIsNotNone(next(x for x in r["comparison"]["rows"] if x["case"] == "llm-key" and x["rate"] == 10)["candidate"]["p99_ms"])


class Missing(unittest.TestCase):
    """A check whose input is missing is not run, with the reason, and never has a value."""

    def test_nothing_given_every_check_is_not_run_without_a_value(self):
        r = pr.build(args(proof_dir=None, scan_summary=None, scan_dir=None, versions=None, scorecard=None, supply_chain_result=None, image_digest=None,
                          chart_digest=[], release_dir=None, best_practices=None, codeql=None))
        self.assertEqual(r["marks"], [])
        self.assertIsNone(r["measuredOn"])
        self.assertIsNone(r["comparison"])
        self.assertIsNone(r["attack"])
        for c in r["checks"]:
            self.assertEqual(c["status"], "not_run", c["id"])
            self.assertIsNone(c["value"], c["id"])
            self.assertTrue(c["reason"], c["id"])
        self.assertEqual(r["summary"]["notRun"], 16)
        self.assertEqual((r["result"], len(r["blocking"])), ("failed", 16))

    def test_one_missing_file_removes_only_its_checks_and_its_mark(self):
        with tempfile.TemporaryDirectory() as d:
            shutil.copytree(os.path.join(DATA, "proof"), os.path.join(d, "proof"))
            os.remove(os.path.join(d, "proof", "suites", "restarts.json"))
            r = pr.build(args(proof_dir=os.path.join(d, "proof")))
        by = {c["id"]: c for c in r["checks"]}
        self.assertEqual(by["restarts"]["status"], "not_run")
        self.assertIn("restarts.json is missing", by["restarts"]["reason"])
        self.assertIsNone(by["restarts"]["value"])
        self.assertEqual(by["rollback"]["status"], "warn")

    def test_an_unreadable_file_is_not_run_with_the_error(self):
        with tempfile.TemporaryDirectory() as d:
            bad = os.path.join(d, "scorecard.json")
            with open(bad, "w") as f:
                f.write("{not json")
            r = pr.build(args(scorecard=bad))
        c = next(c for c in r["checks"] if c["id"] == "scorecard")
        self.assertEqual((c["status"], c["value"]), ("not_run", None))
        self.assertIn("cannot be read", c["reason"])
        self.assertNotIn("scorecard", [m["id"] for m in r["marks"]])

    def test_a_best_practices_project_that_does_not_exist_is_not_run_and_has_no_mark(self):
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "bp.json")
            write(p, [])
            r = pr.build(args(best_practices=p))
        c = next(c for c in r["checks"] if c["id"] == "bestpractices")
        self.assertEqual((c["status"], c["value"]), ("not_run", None))
        self.assertNotIn("bestpractices", [m["id"] for m in r["marks"]])

    def test_best_practices_in_progress_has_no_mark(self):
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "bp.json")
            write(p, [{"badge_level": "in_progress", "badge_percentage_0": 61}])
            r = pr.build(args(best_practices=p))
        c = next(c for c in r["checks"] if c["id"] == "bestpractices")
        self.assertEqual(c["value"], "No badge yet")
        self.assertNotIn("bestpractices", [m["id"] for m in r["marks"]])

    def test_a_failed_supply_chain_check_job_is_not_run_without_the_files(self):
        r = pr.build(args(release_dir=None))
        self.assertEqual([c["status"] for c in r["checks"] if c["id"] in ("slsa", "sigstore", "sbom")], ["not_run"] * 3)


class Failed(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        shutil.copytree(os.path.join(DATA, "proof"), os.path.join(self.tmp, "proof"))
        shutil.copytree(os.path.join(CLEAN, "scan"), os.path.join(self.tmp, "scan"))
        self.proof, self.scan = os.path.join(self.tmp, "proof"), os.path.join(self.tmp, "scan")

    def build(self, **over):
        r = pr.build(args(proof_dir=self.proof, scan_summary=os.path.join(self.scan, "scan-summary.json"), scan_dir=self.scan, **over))
        return r, {c["id"]: c for c in r["checks"]}

    def edit(self, path, fn):
        doc = load(path)
        fn(doc)
        write(path, doc)

    def test_a_reachable_vulnerability_fails_the_check_and_removes_its_mark(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["govulncheck"].update(reachable=2))
        r, by = self.build()
        self.assertEqual(by["govulncheck"]["status"], "fail")
        self.assertEqual(by["govulncheck"]["value"], "2 reachable")
        self.assertEqual(r["result"], "failed")
        self.assertEqual(r["summary"]["failed"], 1)
        self.assertNotIn("govulncheck", [m["id"] for m in r["marks"]])

    def test_a_failed_suite_fails_its_check(self):
        self.edit(os.path.join(self.proof, "suites", "rollback.json"), lambda d: d.update({"pass": False, "reason": "after_rollback: model_call failed"}))
        r, by = self.build()
        self.assertEqual((by["rollback"]["status"], by["rollback"]["reason"]), ("fail", "after_rollback: model_call failed"))
        self.assertEqual(r["result"], "failed")

    def test_a_failed_bench_suite_fails_the_added_time(self):
        self.edit(os.path.join(self.proof, "summary.json"), lambda d: d["suites"]["bench-previous"].update(status="fail", reason="llm-key@50 has 2 of 3 runs"))
        _, by = self.build()
        self.assertEqual(by["added"]["status"], "fail")
        self.assertIn("llm-key@50 has 2 of 3 runs", by["added"]["reason"])

    def test_a_failed_attack_test_fails_and_hides_the_agentic_mark(self):
        def f(d):
            d["summary"]["owasp-agentic"].update(tested=7, failed=1)
        self.edit(os.path.join(self.proof, "attack-results.json"), f)
        r, by = self.build()
        self.assertEqual(by["ai"]["status"], "fail")
        self.assertNotIn("owasp-agentic", [m["id"] for m in r["marks"]])

    def test_a_not_run_attack_item_warns_and_hides_the_agentic_mark(self):
        self.edit(os.path.join(self.proof, "attack-results.json"), lambda d: d["summary"]["owasp-mcp"].update(tested=9, not_run=1))
        r, by = self.build()
        self.assertEqual(by["ai"]["status"], "warn")
        self.assertEqual(r["result"], "passed with warnings")
        self.assertIn("owasp-agentic", [m["id"] for m in r["marks"]])  # the agentic list itself is complete

    def test_hits_only_in_upstream_images_warn_with_the_count_and_the_mark_falls_back_to_the_own_image(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=46))
        r, by = self.build()
        self.assertEqual(by["trivy"]["status"], "warn")
        self.assertTrue(by["trivy"]["reason"].startswith("46 Critical and High hits in upstream images have no statement that a release accepts yet"), by["trivy"]["reason"])
        self.assertEqual(by["trivy"]["detail"]["remainingCriticalHigh"], 46)
        self.assertEqual(by["trivy"]["detail"]["ownImage"], {"critical": 0, "high": 0})
        mark = next(m for m in r["marks"] if m["id"] == "trivy")
        self.assertEqual(mark["value"], "Ambit's own image: 0 Critical, 0 High")
        self.assertNotIn("trivy", [b["id"] for b in r["blocking"]])

    def test_a_hit_in_the_image_that_ambit_builds_fails_blocks_and_has_no_mark(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=1))
        write(os.path.join(self.scan, "trivy", "09-ambit-console-e2944d9a8e20c575cb3a2a39fe31be91ee52313c45275319a14d598cb4c70f88-linux-amd64.json"),
              {"Results": [{"Vulnerabilities": [{"Severity": "HIGH", "VulnerabilityID": "CVE-2026-0001"}, {"Severity": "LOW"}]}]})
        r, by = self.build()
        self.assertEqual(by["trivy"]["status"], "fail")
        self.assertEqual(by["trivy"]["detail"]["ownImage"], {"critical": 0, "high": 1})
        self.assertIn("Ambit's own image has 1 Critical or High hit without a statement", by["trivy"]["reason"])
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])
        self.assertEqual([b["id"] for b in r["blocking"]], ["trivy"])

    def test_hits_without_a_report_of_the_own_image_count_as_its_own_and_fail(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=3))
        for name in os.listdir(os.path.join(self.scan, "trivy")):
            os.remove(os.path.join(self.scan, "trivy", name))
        r, by = self.build()
        self.assertEqual(by["trivy"]["status"], "fail")
        self.assertIn("has no Trivy report", by["trivy"]["reason"])
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])

    def test_a_missing_report_of_one_platform_of_the_own_image_fails_and_has_no_fallback_mark(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=5))
        for name in os.listdir(os.path.join(self.scan, "trivy")):  # the summary lists amd64 and arm64 of the console image, only the amd64 report is left
            if name.endswith("arm64.json"):
                os.remove(os.path.join(self.scan, "trivy", name))
        r, by = self.build()
        self.assertEqual((by["trivy"]["status"], by["trivy"]["detail"]["ownImage"]), ("fail", None))
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])

    def test_hits_accepted_only_through_dated_exceptions_warn_name_the_end_date_and_keep_the_fallback_mark(self):
        r, by = self.build()
        t = by["trivy"]
        self.assertEqual((t["status"], t["value"]), ("warn", "Ambit's own image: 0 Critical, 0 High"))
        self.assertEqual(t["reason"], "46 Critical and High hits in upstream images are accepted until 2027-01-31, each with a dated exception")
        self.assertEqual(t["detail"]["acceptedAffected"], 46)
        self.assertEqual(sum(row["hits"] for row in t["detail"]["accepted"]), 46)
        row = next(x for x in t["detail"]["accepted"] if x["image"] == "ghcr.io/dexidp/dex" and x["vulnerability"] == "CVE-2026-116587")
        self.assertEqual((row["until"], row["issue"], row["platforms"]), ("2027-01-31", "https://github.com/craftsman-apps/ambit/issues/1054", ["linux/amd64", "linux/arm64"]))
        self.assertEqual({m["id"]: m["value"] for m in r["marks"]}["trivy"], "Ambit's own image: 0 Critical, 0 High")
        self.assertEqual(r["blocking"], [])

    def test_an_accepted_hit_in_the_image_that_ambit_builds_is_still_a_warning_but_has_no_mark(self):
        def f(d):
            d["tools"]["trivy"]["explained"].append({"findings": 2, "image": "localhost:5000/ambit-console@sha256:" + "1" * 64, "platform": "linux/amd64", "severity": "HIGH",
                                                      "status": "affected", "vulnerability": "CVE-2026-0002", "justification": ""})
        self.edit(os.path.join(self.scan, "scan-summary.json"), f)
        r, by = self.build()
        t = by["trivy"]
        self.assertEqual((t["status"], t["value"], t["detail"]["ownClean"]), ("warn", "48 Critical or High hits not fixed, with a statement", False))
        self.assertIn("48 Critical and High hits in images are accepted until 2027-01-31", t["reason"])
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])
        self.assertEqual(r["blocking"], [])

    def test_with_no_affected_statement_the_value_is_the_launch_wording(self):
        def f(d):
            for e in d["tools"]["trivy"]["explained"]:
                e["status"] = "not_affected"
        self.edit(os.path.join(self.scan, "scan-summary.json"), f)
        r, by = self.build()
        self.assertEqual((by["trivy"]["status"], by["trivy"]["value"]), ("pass", "0 that affect Ambit"))

    def test_a_scan_summary_that_was_not_made_in_release_mode_says_nothing_about_the_gate(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d.update(release=False))
        r, by = self.build()
        self.assertEqual((by["trivy"]["status"], by["trivy"]["value"]), ("not_run", None))
        self.assertIn("not made in release mode", by["trivy"]["reason"])
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])

    def test_only_critical_and_high_statements_are_counted_with_the_critical_and_high_hits(self):
        def f(d):
            d["tools"]["trivy"]["explained"].append({"findings": 9, "image": "x@sha256:" + "1" * 64, "platform": "linux/amd64", "severity": "LOW",
                                                      "status": "not_affected", "vulnerability": "CVE-2026-0003"})
        before = self.build()[1]["trivy"]["detail"]
        self.edit(os.path.join(self.scan, "scan-summary.json"), f)
        after = self.build()[1]["trivy"]["detail"]
        self.assertEqual((after["explainedFindings"], after["explainedDistinct"], after["explainedStatements"]), (before["explainedFindings"], before["explainedDistinct"], before["explainedStatements"]))

    def test_a_draft_without_any_sbom_file_fails_the_sbom_check(self):
        with tempfile.TemporaryDirectory() as d:
            rel = release_dir(d)
            for n in os.listdir(rel):
                if ".sbom.json" in n:
                    os.remove(os.path.join(rel, n))
            _, by = self.build(release_dir=rel)
        self.assertEqual((by["sbom"]["status"], by["sbom"]["value"], by["sbom"]["reason"]), ("fail", "0 SBOM files", "the draft has no SBOM file"))

    def test_answers_that_are_not_the_expected_kind_of_json_are_not_run_and_do_not_crash(self):
        for name, text, check in (("null", "null", "scorecard"), ("empty list", "[]", "scorecard"), ("object", "{}", "codeql"), ("string", '"x"', "bestpractices")):
            path = os.path.join(self.tmp, "x.json")
            with open(path, "w") as f:
                f.write(text)
            key = {"scorecard": "scorecard", "codeql": "codeql", "bestpractices": "best_practices"}[check]
            _, by = self.build(**{key: path})
            self.assertEqual((by[check]["status"], by[check]["value"]), ("not_run", None), name)
            self.assertIn("is not a JSON", by[check]["reason"], name)

    def test_a_versions_file_without_parts_is_not_run(self):
        path = os.path.join(self.tmp, "versions.json")
        write(path, {"parts": []})
        _, by = self.build(versions=path)
        self.assertEqual((by["versions"]["status"], by["versions"]["reason"]), ("not_run", "versions.json has no parts"))

    def test_a_moving_tag_is_behind_when_its_image_is_older_than_the_newest_patch_of_its_line(self):
        doc = load(os.path.join(DATA, "versions.json"))
        node = next(p for p in doc["parts"] if p["id"] == "base-image:docker.io/library/node")
        node["pinned_date"] = "2026-12-01"  # the digest behind 26-alpine was built before 26.15.1 (2026-12-17)
        path = os.path.join(self.tmp, "versions.json")
        write(path, doc)
        _, by = self.build(versions=path)
        self.assertEqual(by["versions"]["status"], "warn")
        self.assertIn("Node.js base image", by["versions"]["reason"])

    def test_the_best_practices_mark_does_not_claim_a_baseline_that_the_badge_lacks(self):
        path = os.path.join(self.tmp, "bp.json")
        write(path, [{"badge_level": "passing", "badge_percentage_0": 100}])
        r, by = self.build(best_practices=path)
        self.assertEqual(by["bestpractices"]["value"], "Passing")
        mark = next(m for m in r["marks"] if m["id"] == "bestpractices")
        self.assertEqual(mark["value"], "Passing")
        self.assertNotIn("Baseline", mark["detail"])

    def test_a_scan_with_errors_fails_the_trivy_check_even_without_hits(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d.update(errors=["trivy could not read an image"]))
        r, by = self.build()
        self.assertEqual((by["trivy"]["status"], by["trivy"]["reason"]), ("fail", "the scan reported errors"))
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])

    def test_a_failed_control_without_a_reason_fails_kubescape(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["kubescape"]["renders"]["all"].update(unexplained=2))
        r, by = self.build()
        self.assertEqual(by["kubescape"]["status"], "fail")
        self.assertNotIn("kubescape", [m["id"] for m in r["marks"]])

    def codeql(self, *levels):
        path = os.path.join(self.tmp, "cq-%s.json" % "-".join(levels))
        write(path, [{"rule": {"security_severity_level": lv, "severity": "warning"}} for lv in levels])
        return self.build(codeql=path)

    def test_an_open_codeql_alert_of_critical_high_or_medium_severity_fails_and_blocks(self):
        for level in ("critical", "high", "medium"):
            r, by = self.codeql(level)
            self.assertEqual(by["codeql"]["status"], "fail", level)
            self.assertIn("stops the release", by["codeql"]["reason"])
            self.assertIn("dismiss a false positive in GitHub with a reason", by["codeql"]["reason"])
            self.assertEqual([b["id"] for b in r["blocking"]], ["codeql"], level)

    def test_open_low_codeql_alerts_only_warn_and_do_not_block(self):
        r, by = self.codeql("low", "low")
        self.assertEqual((by["codeql"]["status"], by["codeql"]["value"]), ("warn", "2 open alerts"))
        self.assertEqual(by["codeql"]["reason"], "2 open alerts of Low severity; they do not stop the release")
        self.assertEqual((r["blocking"], r["result"]), ([], "passed with warnings"))
        _, by = self.codeql("low")
        self.assertEqual((by["codeql"]["value"], by["codeql"]["reason"]), ("1 open alert", "1 open alert of Low severity; they do not stop the release"))

    def test_the_recorded_codeql_alerts_of_the_repository_fail(self):
        recorded = os.path.join(DATA, "codeql-alerts.json")  # the real list of 2026-12-15, with the alerts of Scorecard in it
        self.assertTrue(all(a["state"] == "open" for a in load(recorded)))
        r, by = self.build(codeql=recorded)
        self.assertEqual(by["codeql"]["status"], "fail")
        self.assertEqual(r["result"], "failed")

    def test_scorecard_alerts_in_the_list_are_not_codeql_alerts(self):
        recorded = os.path.join(DATA, "codeql-alerts.json")  # 1 CodeQL alert (Medium) and 4 Scorecard alerts (3 High, 1 Low), as the API lists them
        doc = load(recorded)
        only_scorecard = os.path.join(self.tmp, "scorecard-only.json")
        write(only_scorecard, [a for a in doc if a["tool"]["name"] == "Scorecard"])
        r, by = self.build(codeql=only_scorecard)
        self.assertEqual((by["codeql"]["status"], by["codeql"]["value"], by["codeql"]["detail"]["open"]), ("pass", "0 open alerts", 0))
        self.assertEqual(r["blocking"], [])
        _, by = self.build(codeql=recorded)
        self.assertEqual((by["codeql"]["status"], by["codeql"]["detail"]["bySeverity"]["medium"], by["codeql"]["detail"]["open"]), ("fail", 1, 1))

    def test_an_allow_listed_check_that_failed_still_blocks(self):
        allow = os.path.join(self.tmp, "allow.json")
        write(allow, {"rollback": "The rollback suite is flaky."})
        self.edit(os.path.join(self.proof, "suites", "rollback.json"), lambda d: d.update({"pass": False, "reason": "after_rollback: model_call failed"}))
        r, by = self.build(allow_not_run=allow)
        self.assertEqual([b["id"] for b in r["blocking"]], ["rollback"])
        self.assertNotIn("allowedReason", by["rollback"])

    def test_a_failed_attack_test_hides_the_agentic_mark_even_when_the_agentic_list_is_clean(self):
        self.edit(os.path.join(self.proof, "attack-results.json"), lambda d: d["summary"]["owasp-mcp"].update(tested=8, failed=1))
        r, by = self.build()
        self.assertEqual(by["ai"]["status"], "fail")
        self.assertNotIn("owasp-agentic", [m["id"] for m in r["marks"]])

    def test_a_versions_file_where_no_part_can_be_compared_is_not_run(self):
        path = os.path.join(self.tmp, "versions.json")
        write(path, {"parts": [{"id": "image:x/y", "name": "Y", "kind": "image", "pinned": "abc", "pinned_version": None, "same_line": None, "newest": None, "advisories": []}]})
        _, by = self.build(versions=path)
        self.assertEqual((by["versions"]["status"], by["versions"]["reason"]), ("not_run", "no part could be compared with its upstream release"))

    def test_a_failed_check_blocks_with_its_reason(self):
        self.edit(os.path.join(self.proof, "suites", "rollback.json"), lambda d: d.update({"pass": False, "reason": "after_rollback: model_call failed"}))
        r, _ = self.build()
        self.assertEqual(r["blocking"], [{"id": "rollback", "title": "Rollback to the previous release", "kind": "failed", "reason": "after_rollback: model_call failed"}])

    def test_a_check_that_did_not_run_blocks_unless_it_is_on_the_allow_list(self):
        r, _ = self.build(best_practices=None)
        self.assertEqual([(b["id"], b["kind"]) for b in r["blocking"]], [("bestpractices", "not_run")])
        self.assertIn("no Best Practices answer was available", r["blocking"][0]["reason"])
        self.assertEqual(r["result"], "failed")
        allow = os.path.join(self.tmp, "allow.json")
        write(allow, {"bestpractices": "The form is not submitted yet."})
        r, by = self.build(best_practices=None, allow_not_run=allow)
        self.assertEqual((r["blocking"], r["result"]), ([], "passed with warnings"))
        self.assertEqual((by["bestpractices"]["status"], by["bestpractices"]["allowedReason"]), ("not_run", "The form is not submitted yet."))
        self.assertIsNone(by["bestpractices"]["value"])
        self.assertNotIn("bestpractices", [m["id"] for m in r["marks"]])

    def test_the_allow_list_does_not_hide_a_check_that_failed_or_a_different_check(self):
        allow = os.path.join(self.tmp, "allow.json")
        write(allow, {"bestpractices": "The form is not submitted yet."})
        r, by = self.build(best_practices=None, codeql=None, allow_not_run=allow)
        self.assertEqual([b["id"] for b in r["blocking"]], ["codeql"])
        self.assertNotIn("allowedReason", by["codeql"])

    def test_an_allowed_check_that_ran_has_no_allowed_reason(self):
        allow = os.path.join(self.tmp, "allow.json")
        write(allow, {"scorecard": "The Scorecard service is down."})
        _, by = self.build(allow_not_run=allow)
        self.assertNotIn("allowedReason", by["scorecard"])

    def test_a_bad_allow_list_is_an_error(self):
        for doc, text in (({"bestpractices": ""}, "no written reason for: bestpractices"), ({"nosuchcheck": "x"}, "do not exist: nosuchcheck"), (["bestpractices"], "not a JSON object")):
            allow = os.path.join(self.tmp, "allow.json")
            write(allow, doc)
            with self.assertRaisesRegex(ValueError, text):
                self.build(allow_not_run=allow)

    def test_the_summary_lists_each_blocking_check_with_its_reason(self):
        r, _ = self.build(best_practices=None, codeql=os.path.join(DATA, "codeql-alerts.json"))
        md = pr.summary_markdown(r)
        self.assertIn("2 checks stop the release", md)
        self.assertIn("- **CodeQL** (failed):", md)
        self.assertIn("- **OpenSSF Best Practices badge** (did not run): no Best Practices answer was available", md)

    def test_the_recorded_allow_list_of_the_repository_names_real_checks_with_a_reason(self):
        allowed = pr.read_allowed(os.path.join(HERE, "proven-allowed-not-run.json"))
        self.assertEqual(list(allowed), ["bestpractices"])
        self.assertTrue(allowed["bestpractices"].strip())
        _, by = self.build(best_practices=None, allow_not_run=os.path.join(HERE, "proven-allowed-not-run.json"))
        self.assertIn("allowedReason", by["bestpractices"])

    def test_a_measured_upgrade_audit_is_shown_in_the_rollback_check(self):
        def f(d):
            d["upgrade_audit"] = {"measured": True, "pass": True, "reason": "", "previous_version": "0.9.0",
                                  "candidate_version": "0.10.0", "started": "2026-12-23T10:00:00Z", "ended": "2026-12-23T10:05:00Z",
                                  "calls_sent": 4, "answered": 4, "records_stored": 4, "lost_records": 0,
                                  "lost_by_part": {"gateway": 0, "guard": 0, "console": 0}, "duplicate_records": 0,
                                  "not_connected_requests": 0, "unanswered_requests": 0, "unanswered_without_record": 0,
                                  "audit_gap_ok": True, "store_away_gap_records": 1, "not_restarted": ["gateway", "clickhouse"],
                                  "audit_gap_records": [{"part": "collector", "reason": "store-away"}]}
        self.edit(os.path.join(self.proof, "suites", "rollback.json"), f)
        _, by = self.build()
        ua = by["rollback"]["detail"]["upgradeAudit"]
        self.assertTrue(ua["measured"] and ua["pass"])
        self.assertEqual(ua["lostByPart"], {"gateway": 0, "guard": 0, "console": 0})
        self.assertEqual((ua["notConnected"], ua["unanswered"]), (0, 0))
        self.assertIn("Upgrade audit: 4 requests sent, 4 answered, 4 records stored, lost: gateway 0, guard 0, console 0", by["rollback"]["summary"])
        self.assertIn("Upgrade audit passed.", by["rollback"]["summary"])
        self.assertIn("Not restarted by this upgrade: gateway, clickhouse.", by["rollback"]["summary"])
        self.assertEqual(ua["notRestarted"], ["gateway", "clickhouse"])
        self.assertEqual(by["rollback"]["status"], "pass")
        self.assertIn("1 store-away", by["rollback"]["summary"])

    def test_lost_records_warn_and_a_failed_restart_suite_fails(self):
        r, by = self.build()
        self.assertEqual(by["restarts"]["status"], "warn")
        self.edit(os.path.join(self.proof, "suites", "restarts.json"), lambda d: d.update({"pass": False, "reason": "the quiet run lost 3 records"}))
        r, by = self.build()
        self.assertEqual((by["restarts"]["status"], by["restarts"]["reason"]), ("fail", "the quiet run lost 3 records"))
        self.assertIn("restarts", [b["id"] for b in r["blocking"]])

    def test_no_lost_record_in_any_stop_passes(self):
        def f(d):
            for s in d["stops"]:
                s["lost_records"] = 0
        self.edit(os.path.join(self.proof, "suites", "restarts.json"), f)
        _, by = self.build()
        self.assertEqual((by["restarts"]["status"], by["restarts"]["reason"]), ("pass", ""))

    def test_one_lost_record_is_singular(self):
        def f(d):
            for s in d["stops"]:
                s["lost_records"] = 1 if s["id"] == "guard" else 0
        self.edit(os.path.join(self.proof, "suites", "restarts.json"), f)
        _, by = self.build()
        self.assertEqual(by["restarts"]["reason"], "1 audit record lost while guard was stopped")

    def test_an_old_restart_report_says_not_measured_and_a_new_one_allows_a_kill_loss(self):
        _, by = self.build()
        self.assertTrue(by["restarts"]["detail"]["notMeasured"])
        self.assertIn("Not measured in this report", by["restarts"]["summary"])

        def f(d):
            d.update({"pass": True, "reason": "", "allow_duplicates": True,
                      "duplicate_rule": "duplicates allowed (ALLOW_DUPLICATES=1)", "kill_window_seconds": 2.0,
                      "console_audit_loss_measured": True, "not_measured": [],
                      "stops": [{"id": "gateway", "planned": True, "method": "delete-pod", "ready_after_seconds": 2.0,
                                 "errors": 0, "lost_records": 0, "not_answered": 0},
                                {"id": "container-gateway", "planned": False, "method": "crictl-kill",
                                 "ready_after_seconds": 1.0, "errors": 0, "lost_records": 12, "not_answered": 0}]})
        self.edit(os.path.join(self.proof, "suites", "restarts.json"), f)
        _, by = self.build()
        self.assertEqual((by["restarts"]["status"], by["restarts"]["reason"]), ("pass", ""))
        self.assertEqual(by["restarts"]["detail"]["notMeasured"], [])
        self.assertTrue(by["restarts"]["detail"]["allowDuplicates"])
        self.assertFalse(by["restarts"]["detail"]["stops"][1]["planned"])
        self.assertEqual(len(by["restarts"]["detail"]["lost"]), 1)
        rule = by["restarts"]["detail"]["passRule"]
        self.assertIn("except collector+clickhouse, where store-away records are allowed and counted", rule)
        self.assertIn("within 2 s before the container ended (1 s tolerance for whole-second times)", rule)
        self.assertIn("including one written with no HTTP answer", rule)

        def g(d):
            d["stops"][0]["lost_records"] = 2
        self.edit(os.path.join(self.proof, "suites", "restarts.json"), g)
        _, by = self.build()
        self.assertEqual((by["restarts"]["status"], by["restarts"]["reason"]),
                         ("warn", "2 audit records lost while gateway was stopped"))

    def test_unexplained_trivy_hits_say_how_many_hits_are_left(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=1))
        _, by = self.build()
        self.assertEqual(by["trivy"]["status"], "warn")
        self.assertTrue(by["trivy"]["reason"].startswith("1 Critical and High hit in upstream images has no statement that a release accepts yet"), by["trivy"]["reason"])

    def test_a_failed_supply_chain_check_fails_all_three_and_hides_their_marks(self):
        rel = release_dir(self.tmp)
        r, by = self.build(release_dir=rel, supply_chain_result="failure")
        for cid in ("slsa", "sigstore", "sbom"):
            self.assertEqual(by[cid]["status"], "fail")
            self.assertIn("ended with failure", by[cid]["reason"])
        self.assertFalse({"slsa", "sigstore"} & {m["id"] for m in r["marks"]})


class Real(unittest.TestCase):
    """The scan summary of the release run of v0.9.0-rc.2 as recorded (release mode): every Critical and High hit has a statement that a
    release accepts, 46 of them an "affected" one with an approved release exception. The card says what each number counts."""

    def setUp(self):
        self.report = pr.build(args(scan_summary=os.path.join(DATA, "scan", "scan-summary.json"), scan_dir=os.path.join(DATA, "scan")))
        self.by = {c["id"]: c for c in self.report["checks"]}

    def test_the_hits_add_up(self):
        d = self.by["trivy"]["detail"]
        self.assertEqual((d["counts"]["critical"], d["counts"]["high"], d["hits"]), (8, 342, 350))
        self.assertEqual((d["reports"], d["explainedStatements"], d["explainedFindings"], d["explainedDistinct"], d["remainingCriticalHigh"]), (26, 260, 350, 89, 0))
        self.assertEqual(d["explainedFindings"] + d["remainingCriticalHigh"], d["hits"])
        self.assertEqual(d["acceptedAffected"], 46)

    def test_it_warns_and_does_not_claim_that_nothing_affects_ambit(self):
        self.assertEqual((self.by["trivy"]["status"], self.by["trivy"]["value"]), ("warn", "Ambit's own image: 0 Critical, 0 High"))
        self.assertEqual([m["value"] for m in self.report["marks"] if m["id"] == "trivy"], ["Ambit's own image: 0 Critical, 0 High"])
        self.assertEqual(self.report["blocking"], [])


class Gate(unittest.TestCase):
    """The report and the release gate use the same rule and the same input: the same Trivy reports go through vex-gate.py --release and
    scan-summary.py --release, and the summary goes into the generator. The gate fails exactly when hits remain without a statement that a
    release accepts; then the Trivy check is not "pass" either. When the gate passes, no hit remains, and the check passes or, for hits
    accepted through dated exceptions, warns."""

    REPO = os.path.dirname(HERE)
    SCRIPTS = os.path.join(REPO, ".github", "scripts")
    TD = os.path.join(REPO, "security", "testdata")
    DIGEST = "sha256:" + "a" * 64
    AFFECTED = {"@context": "https://openvex.dev/ns/v0.2.0", "@id": "https://example.invalid/vex", "author": "test", "timestamp": "2026-12-16T00:00:00Z", "version": 1,
                "statements": [{"vulnerability": {"name": "CVE-2026-0001"}, "products": [{"@id": f"pkg:oci/test@{DIGEST}?repository_url=ghcr.io/example/test&arch=amd64"}],
                                "status": "affected", "action_statement": "Tracked in https://github.com/craftsman-apps/ambit/issues/1056."}]}
    EXCEPTION = [{"vulnerability": "CVE-2026-0001", "product": {"repository": "ghcr.io/example/test", "digest": DIGEST, "arch": "amd64"},
                  "issue": "https://github.com/craftsman-apps/ambit/issues/1056", "reason": "No upstream fix is available yet; the owner approved this release.",
                  "approved": "2026-12-16", "review_by": "2099-01-01"}]

    def run_both(self, report, vex, exceptions):
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        os.makedirs(os.path.join(tmp, "trivy"))
        shutil.copyfile(os.path.join(self.TD, report), os.path.join(tmp, "trivy", "a.json"))
        vex_path, exc_path = os.path.join(tmp, "vex.json"), os.path.join(tmp, "exceptions.json")
        write(vex_path, vex if isinstance(vex, dict) else load(os.path.join(self.TD, vex)))
        write(exc_path, exceptions)
        with open(os.path.join(self.TD, "pod-security-findings.json"), encoding="utf-8") as f:
            pod = json.load(f)
        for finding in pod["findings"]:
            finding.update(allowed=True, reason="Test exception for the recorded Pod Security finding.")
        write(os.path.join(tmp, "pod-security.json"), pod)
        gate = subprocess.run([sys.executable, "-I", os.path.join(self.SCRIPTS, "vex-gate.py"), "--vex", vex_path, "--release", "--release-exceptions", exc_path,
                               os.path.join(tmp, "trivy", "a.json")], capture_output=True, text=True, cwd=self.REPO)
        summary = subprocess.run([sys.executable, "-I", os.path.join(self.SCRIPTS, "scan-summary.py"), "--results-dir", tmp, "--vex", vex_path, "--release", "--release-exceptions", exc_path,
                                  "--exceptions", os.path.join(self.TD, "kubescape-exception.json"), "--out", os.path.join(tmp, "scan-summary.json")],
                                 capture_output=True, text=True, cwd=self.REPO)
        self.assertEqual(summary.returncode, 0, summary.stdout + summary.stderr)
        report_ = pr.build(args(scan_summary=os.path.join(tmp, "scan-summary.json"), scan_dir=tmp))
        return gate.returncode, {c["id"]: c for c in report_["checks"]}["trivy"], report_

    def test_a_hit_without_a_statement_fails_the_gate_and_does_not_pass_the_report(self):
        rc, trivy, _ = self.run_both("trivy-critical.json", "vex-empty.json", [])
        self.assertEqual(rc, 1)
        self.assertNotEqual(trivy["status"], "pass")
        self.assertEqual(trivy["detail"]["remainingCriticalHigh"], 1)

    def test_an_affected_statement_without_an_approved_exception_fails_the_gate_and_does_not_pass_the_report(self):
        rc, trivy, _ = self.run_both("trivy-critical.json", self.AFFECTED, [])
        self.assertEqual(rc, 1)
        self.assertNotEqual(trivy["status"], "pass")

    def test_an_affected_statement_with_an_approved_exception_passes_both_and_is_named_as_accepted(self):
        rc, trivy, _ = self.run_both("trivy-critical.json", self.AFFECTED, self.EXCEPTION)
        self.assertEqual(rc, 0)
        self.assertEqual((trivy["status"], trivy["detail"]["acceptedAffected"], trivy["detail"]["remainingCriticalHigh"]), ("warn", 1, 0))
        self.assertEqual(trivy["detail"]["accepted"][0]["until"], "2099-01-01")
        self.assertEqual(trivy["reason"], "1 Critical and High hit in upstream images is accepted until 2099-01-01, each with a dated exception")

    def test_a_not_affected_statement_passes_both(self):
        rc, trivy, _ = self.run_both("trivy-critical-not-affected.json", "vex-not-affected.json", [])
        self.assertEqual(rc, 0)
        self.assertEqual((trivy["status"], trivy["value"]), ("pass", "0 that affect Ambit"))


class SlsaFallback(unittest.TestCase):
    """Owner's launch fallback: Build L3 for some file kinds is a warning that names them; no kind, or a failed verification, fails."""

    def slsa(self, **over):
        r = pr.build(args(**over))
        return r, {c["id"]: c for c in r["checks"]}

    def test_the_slsa_mark_names_the_kinds_that_have_level_3_and_the_check_warns(self):
        r, by = self.slsa(chart_digest=[])
        self.assertEqual((by["slsa"]["status"], by["slsa"]["value"]), ("warn", "Build L3: CLI files and image"))
        self.assertEqual(by["slsa"]["reason"], "Build L3 is verified for CLI files and image, not yet for charts")
        marks = {m["id"]: m["value"] for m in r["marks"]}
        self.assertEqual(marks["slsa"], "Build L3: CLI files and image")
        self.assertEqual(marks["sigstore"], "Image, CLI")
        self.assertEqual(by["sigstore"]["status"], "pass")
        self.assertEqual(r["blocking"], [])

    def test_a_cli_file_without_its_bundle_drops_the_cli_kind(self):
        with tempfile.TemporaryDirectory() as d:
            rel = release_dir(d)
            os.remove(os.path.join(rel, "ambit_linux_amd64.tar.gz.sigstore.json"))
            r, by = self.slsa(release_dir=rel)
        self.assertEqual({m["id"]: m["value"] for m in r["marks"]}["slsa"], "Build L3: image and charts")
        self.assertEqual(by["slsa"]["status"], "warn")

    def test_every_kind_passes(self):
        _, by = self.slsa()
        self.assertEqual((by["slsa"]["status"], by["slsa"]["value"], by["slsa"]["reason"]), ("pass", "Build L3", ""))

    def test_no_kind_with_verified_provenance_fails_blocks_and_has_no_mark(self):
        with tempfile.TemporaryDirectory() as d:
            rel = os.path.join(d, "rel")
            os.makedirs(rel)  # no CLI archive, and no image or chart digest
            r, by = self.slsa(release_dir=rel, image_digest=None, chart_digest=[])
        self.assertEqual((by["slsa"]["status"], by["slsa"]["value"]), ("fail", "None"))
        self.assertEqual(by["slsa"]["reason"], "no file kind has verified build provenance or signature")
        self.assertEqual(by["sigstore"]["status"], "fail")
        self.assertFalse({"slsa", "sigstore"} & {m["id"] for m in r["marks"]})
        self.assertIn("slsa", [b["id"] for b in r["blocking"]])


class Versions(unittest.TestCase):
    def test_a_part_behind_its_line_warns_and_is_named(self):
        doc = load(os.path.join(DATA, "versions.json"))
        part = next(p for p in doc["parts"] if p.get("same_line") and p.get("pinned_version"))
        part["same_line"]["version"] = "999.0.0"
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "versions.json")
            write(p, doc)
            r = pr.build(args(versions=p))
        c = next(c for c in r["checks"] if c["id"] == "versions")
        self.assertEqual(c["status"], "warn")
        self.assertIn(part["name"], c["reason"])
        self.assertEqual(next(x for x in r["versions"] if x["name"] == part["name"])["status"], "behind")


    def _part_status(self, edit):
        doc = load(os.path.join(DATA, "versions.json"))
        part = next(p for p in doc["parts"] if p.get("same_line") and p.get("pinned_version"))
        part["same_line"]["version"] = part["pinned_version"]  # on the newest version of its line
        part["advisories"] = []
        edit(part)
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "versions.json")
            write(p, doc)
            r = pr.build(args(versions=p))
        c = next(c for c in r["checks"] if c["id"] == "versions")
        return part, c, next(x for x in r["versions"] if x["name"] == part["name"])["status"]

    def test_a_part_on_the_newest_version_without_advisory_is_current(self):
        part, c, status = self._part_status(lambda p: None)
        self.assertEqual(status, "current")
        self.assertNotIn(part["name"], c["reason"])

    def test_a_part_on_the_newest_version_with_an_unfixed_advisory_waits_on_upstream(self):
        part, c, status = self._part_status(lambda p: p.update(advisories=[{"id": "GHSA-x", "severity": "high", "fixed_version": None}]))
        self.assertEqual(status, "waiting_on_upstream")
        self.assertEqual(c["status"], "warn")  # the gate outcome is the same as for "behind"
        self.assertIn(f"waiting on an upstream fix: {part['name']}", c["reason"])
        self.assertNotIn(f"behind: {part['name']}", c["reason"])
        self.assertNotIn(f", {part['name']}", c["reason"].split("waiting on")[0])

    def test_a_part_with_a_fixed_version_it_does_not_have_is_behind(self):
        part, c, status = self._part_status(lambda p: p.update(advisories=[{"id": "GHSA-x", "severity": "high", "fixed_version": "999.0.1"}]))
        self.assertEqual(status, "behind")
        self.assertEqual(c["status"], "warn")
        self.assertIn(f"behind: {part['name']}", c["reason"])

    def test_a_tag_that_names_only_a_line_is_current(self):
        with tempfile.TemporaryDirectory() as d:
            r = pr.build(args(versions=os.path.join(DATA, "versions.json")))
        node = next(x for x in r["versions"] if x["name"] == "Node.js base image")  # pinned 26-alpine, newest on the line 26.15.1
        self.assertEqual(node["status"], "current")


class Processor(unittest.TestCase):
    """The load, restart and rollback results come from their own runners: each names its processor, and the two other runner
    files of the release run are files of the release."""

    def build(self, machines, runner_files):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        proof = os.path.join(d, "proof")
        shutil.copytree(os.path.join(DATA, "proof"), proof)
        for suite, machine in machines.items():
            path = os.path.join(proof, "suites", suite + ".json")
            doc = load(path)
            doc["machine"] = machine
            write(path, doc)
        for name in runner_files:
            write(os.path.join(proof, name), {"label": "ubuntu-latest"})
        raw = os.path.join(d, "raw")
        report = pr.build(args(proof_dir=proof, raw_dir=raw))
        return {c["id"]: c for c in report["checks"]}, sorted(os.listdir(raw))

    def test_each_result_names_the_processor_it_was_measured_on(self):
        by, files = self.build({"stress": {"cpu_model": "AMD EPYC 9V45", "cpu_cores": 4}, "restarts": {"cpu_model": "Intel Xeon 6975P-C", "cpu_cores": 4},
                                "rollback": {"cpu_model": "AMD EPYC 7763"}}, ["runner-restarts.json", "runner-rollback.json"])
        self.assertTrue(by["stress"]["summary"].endswith(" Processor of this result: AMD EPYC 9V45, 4 vCPU."), by["stress"]["summary"])
        self.assertTrue(by["restarts"]["summary"].endswith(" Processor of this result: Intel Xeon 6975P-C, 4 vCPU."), by["restarts"]["summary"])
        self.assertTrue(by["rollback"]["summary"].endswith(" Processor of this result: AMD EPYC 7763."), by["rollback"]["summary"])
        self.assertIn("ambit-proven-0.9.0-runner-restarts.json", files)
        self.assertIn("ambit-proven-0.9.0-runner-rollback.json", files)

    def test_a_result_without_a_machine_and_a_run_without_the_runner_files(self):
        for machine in (None, "x", {}, {"cpu_model": ""}):
            by, files = self.build({"stress": machine, "restarts": machine, "rollback": machine}, [])
            for suite in ("stress", "restarts", "rollback"):
                self.assertNotIn("Processor of this result", by[suite]["summary"], (suite, machine))
            self.assertEqual([f for f in files if "runner-" in f], [])


class Command(unittest.TestCase):
    def test_the_command_writes_the_report_and_copies_the_raw_files(self):
        with tempfile.TemporaryDirectory() as d:
            out, raw = os.path.join(d, "o", "ambit-proven-0.9.0.json"), os.path.join(d, "raw")
            rc = subprocess.run([sys.executable, "-I", SCRIPT, "--version", "v0.9.0", "--commit", COMMIT, "--date", "2027-01-20", "--proof-dir", os.path.join(DATA, "proof"),
                                 "--scan-summary", os.path.join(DATA, "scan", "scan-summary.json"), "--scorecard", os.path.join(DATA, "scorecard.json"),
                                 "--raw-dir", raw, "--out", out], capture_output=True, text=True)
            self.assertEqual(rc.returncode, 0, rc.stderr)
            doc = load(out)
            self.assertEqual(doc["tag"], "v0.9.0")
            files = sorted(os.listdir(raw))
            self.assertIn("ambit-proven-0.9.0-scan-summary.json", files)
            self.assertIn("ambit-proven-0.9.0-stress.json", files)
            stress = next(c for c in doc["checks"] if c["id"] == "stress")
            self.assertEqual(stress["raw"], {"file": "ambit-proven-0.9.0-stress.json", "url": "https://github.com/craftsman-apps/ambit/releases/download/v0.9.0/ambit-proven-0.9.0-stress.json"})
            for c in doc["checks"]:
                if c["raw"]:
                    self.assertIn(c["raw"]["file"], files)
            self.assertIn("not_run: codeql: no list of CodeQL alerts was available", rc.stdout)

    def run_script(self, d, *extra):
        out = os.path.join(d, "ambit-proven-0.9.0.json")
        rc = subprocess.run([sys.executable, "-I", SCRIPT, "--version", "0.9.0", "--commit", COMMIT, "--date", "2027-01-20", "--proof-dir", os.path.join(DATA, "proof"),
                             "--scan-summary", os.path.join(CLEAN, "scan", "scan-summary.json"), "--scorecard", os.path.join(DATA, "scorecard.json"),
                             "--best-practices", os.path.join(CLEAN, "bp.json"), "--codeql", os.path.join(CLEAN, "cq.json"), "--versions", os.path.join(DATA, "versions.json"),
                             "--release-dir", os.path.join(CLEAN, "rel"), "--supply-chain-result", "success", "--image-digest", "sha256:" + "a" * 64,
                             "--chart-digest", "ambit=sha256:" + "b" * 64, "--chart-digest", "ambit-crds=sha256:" + "c" * 64, "--out", out, *extra], capture_output=True, text=True)
        return rc, out

    def test_fail_on_blocking_exits_1_after_the_report_is_written_and_the_job_summary_names_the_checks(self):
        with tempfile.TemporaryDirectory() as d:
            md = os.path.join(d, "summary.md")
            rc, out = self.run_script(d, "--fail-on-blocking", "--summary-md", md, "--allow-not-run", os.devnull, "--codeql", os.path.join(DATA, "codeql-alerts.json"))
            self.assertEqual(rc.returncode, 1, rc.stderr)
            self.assertEqual([b["id"] for b in load(out)["blocking"]], ["codeql"])
            self.assertIn("1 check stops the release", rc.stderr)
            with open(md, encoding="utf-8") as f:
                self.assertIn("- **CodeQL** (failed):", f.read())

    def test_fail_on_blocking_exits_0_when_nothing_blocks_and_without_the_flag_a_blocked_release_still_writes_the_report(self):
        with tempfile.TemporaryDirectory() as d:
            rc, out = self.run_script(d, "--fail-on-blocking")
            self.assertEqual(rc.returncode, 0, rc.stderr)
            self.assertEqual(load(out)["blocking"], [])
        with tempfile.TemporaryDirectory() as d:
            rc, out = self.run_script(d, "--codeql", os.path.join(DATA, "codeql-alerts.json"))
            self.assertEqual(rc.returncode, 0)
            self.assertEqual(load(out)["result"], "failed")

    def test_a_bad_allow_list_exits_2(self):
        with tempfile.TemporaryDirectory() as d:
            bad = os.path.join(d, "allow.json")
            write(bad, {"bestpractices": " "})
            rc, _ = self.run_script(d, "--allow-not-run", bad)
            self.assertEqual(rc.returncode, 2)
            self.assertIn("no written reason for: bestpractices", rc.stderr)

    def test_a_short_commit_or_a_bad_date_is_refused(self):
        for bad in (["--commit", "9c1689a"], ["--date", "20 Jan 2027"], ["--version", "latest"]):
            base = ["--version", "0.9.0", "--commit", COMMIT, "--date", "2027-01-20", "--out", os.devnull]
            i = base.index(bad[0])
            base[i + 1] = bad[1]
            rc = subprocess.run([sys.executable, "-I", SCRIPT, *base], capture_output=True, text=True)
            self.assertEqual(rc.returncode, 2, bad)


if __name__ == "__main__":
    unittest.main()
