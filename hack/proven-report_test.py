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

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = os.path.join(HERE, "testdata", "proven")
SCRIPT = os.path.join(HERE, "proven-report.py")
COMMIT = "9c1689a55fd4ef78398d9b9104443a8867385efe"

spec = importlib.util.spec_from_file_location("proven_report", SCRIPT)
pr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pr)


def args(**over):
    base = dict(version="0.9.0", commit=COMMIT, date="2027-01-20", repo="craftsman-apps/ambit", proof_dir=os.path.join(DATA, "proof"),
                scan_summary=os.path.join(DATA, "scan", "scan-summary.json"), scan_dir=os.path.join(DATA, "scan"),
                versions=os.path.join(DATA, "versions.json"), release_dir=None, supply_chain_result="success",
                image_digest="sha256:" + "a" * 64, chart_digest=["ambit=sha256:" + "b" * 64, "ambit-crds=sha256:" + "c" * 64],
                scorecard=os.path.join(DATA, "scorecard.json"), best_practices=None, codeql=None, raw_dir=None, out=None)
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


class Full(unittest.TestCase):
    """Every input present: every section has a value, and the strip has the eight marks of round 5."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        self.bp = os.path.join(self.tmp, "bp.json")
        write(self.bp, [{"badge_level": "passing", "baseline_badge_level": "baseline-1", "badge_percentage_0": 100, "url": "https://www.bestpractices.dev/projects/1"}])
        self.cq = os.path.join(self.tmp, "cq.json")
        write(self.cq, [])
        self.rel = release_dir(self.tmp)
        self.report = pr.build(args(release_dir=self.rel, best_practices=self.bp, codeql=self.cq))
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
        self.assertEqual(r["result"], "passed with warnings")  # the recorded versions file has one part behind its line (ClickHouse)
        m = r["measuredOn"]
        self.assertEqual(m["label"], "measured on a GitHub-hosted runner")
        self.assertEqual((m["memoryGiB"], m["kubernetes"]), (16, "v1.37.0"))
        self.assertIn("AMD EPYC 7763", m["cpu"])
        self.assertTrue(m["run"].endswith("/50300586887"))

    def test_the_strip_has_the_eight_marks_in_order_with_the_launch_wording(self):
        got = [(m["id"], m["value"]) for m in self.report["marks"]]
        self.assertEqual(got, [("scorecard", "Score 6.6 / 10"), ("bestpractices", "Passing, Baseline 1"), ("slsa", "Build L3"),
                               ("sigstore", "Image, CLI, charts"), ("trivy", "0 that affect Ambit"),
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

    def test_the_comparison_has_both_releases(self):
        c = self.report["comparison"]
        self.assertEqual(c["previous"], "0.8.3")
        row = next(r for r in c["rows"] if r["case"] == "llm-direct" and r["rate"] == 10)
        self.assertEqual(row["candidate"]["p50_ms"], 4.5)
        self.assertIn("p50_ms", row["previous"])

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

    def test_scorecard_and_best_practices_have_no_gate(self):
        for cid in ("scorecard", "bestpractices"):
            self.assertEqual((self.by[cid]["status"], self.by[cid]["gate"]), ("info", False))


class Missing(unittest.TestCase):
    """A check whose input is missing is not run, with the reason, and never has a value."""

    def test_nothing_given_every_check_is_not_run_without_a_value(self):
        r = pr.build(args(proof_dir=None, scan_summary=None, scan_dir=None, versions=None, scorecard=None, supply_chain_result=None, image_digest=None, chart_digest=[]))
        self.assertEqual(r["marks"], [])
        self.assertIsNone(r["measuredOn"])
        self.assertIsNone(r["comparison"])
        self.assertIsNone(r["attack"])
        for c in r["checks"]:
            self.assertEqual(c["status"], "not_run", c["id"])
            self.assertIsNone(c["value"], c["id"])
            self.assertTrue(c["reason"], c["id"])
        self.assertEqual(r["summary"]["notRun"], 16)

    def test_one_missing_file_removes_only_its_checks_and_its_mark(self):
        with tempfile.TemporaryDirectory() as d:
            shutil.copytree(os.path.join(DATA, "proof"), os.path.join(d, "proof"))
            os.remove(os.path.join(d, "proof", "suites", "restarts.json"))
            r = pr.build(args(proof_dir=os.path.join(d, "proof")))
        by = {c["id"]: c for c in r["checks"]}
        self.assertEqual(by["restarts"]["status"], "not_run")
        self.assertIn("restarts.json is missing", by["restarts"]["reason"])
        self.assertIsNone(by["restarts"]["value"])
        self.assertEqual(by["rollback"]["status"], "pass")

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
        shutil.copytree(os.path.join(DATA, "scan"), os.path.join(self.tmp, "scan"))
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

    def test_unexplained_trivy_findings_fail_and_the_mark_falls_back_to_the_own_image(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=46))
        r, by = self.build()
        self.assertEqual(by["trivy"]["status"], "fail")
        self.assertEqual(by["trivy"]["detail"]["remainingCriticalHigh"], 46)
        self.assertEqual(by["trivy"]["detail"]["ownImage"], {"critical": 0, "high": 0})
        mark = next(m for m in r["marks"] if m["id"] == "trivy")
        self.assertEqual(mark["value"], "Ambit's own image: 0 Critical, 0 High")

    def test_trivy_has_no_mark_when_the_own_image_has_a_high_finding(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["trivy"].update(remainingCriticalHigh=1))
        write(os.path.join(self.scan, "trivy", "01-ambit-console-e5527a45-linux-amd64.json"),
              {"Results": [{"Vulnerabilities": [{"Severity": "HIGH", "VulnerabilityID": "CVE-2026-0001"}, {"Severity": "LOW"}]}]})
        r, by = self.build()
        self.assertEqual(by["trivy"]["detail"]["ownImage"], {"critical": 0, "high": 1})
        self.assertNotIn("trivy", [m["id"] for m in r["marks"]])

    def test_a_failed_control_without_a_reason_fails_kubescape(self):
        self.edit(os.path.join(self.scan, "scan-summary.json"), lambda d: d["tools"]["kubescape"]["renders"]["all"].update(unexplained=2))
        r, by = self.build()
        self.assertEqual(by["kubescape"]["status"], "fail")
        self.assertNotIn("kubescape", [m["id"] for m in r["marks"]])

    def test_a_high_codeql_alert_fails_and_a_medium_one_warns(self):
        high = os.path.join(self.tmp, "high.json")
        write(high, [{"rule": {"security_severity_level": "high", "severity": "error"}}])
        _, by = self.build(codeql=high)
        self.assertEqual(by["codeql"]["status"], "fail")
        medium = os.path.join(self.tmp, "medium.json")
        write(medium, [{"rule": {"security_severity_level": "medium", "severity": "warning"}}])
        _, by = self.build(codeql=medium)
        self.assertEqual(by["codeql"]["detail"]["open"], 1)
        recorded = load(os.path.join(DATA, "codeql-alerts.json"))  # the real list: 2 High and 1 Medium alerts of 2026-12-15, now 5 open
        self.assertTrue(all(a["state"] == "open" for a in recorded))
        self.assertEqual(by["codeql"]["status"], "warn")
        self.assertIn("each needs a written reason", by["codeql"]["reason"])

    def test_a_failed_supply_chain_check_fails_all_three_and_hides_their_marks(self):
        rel = release_dir(self.tmp)
        r, by = self.build(release_dir=rel, supply_chain_result="failure")
        for cid in ("slsa", "sigstore", "sbom"):
            self.assertEqual(by[cid]["status"], "fail")
            self.assertIn("ended with failure", by[cid]["reason"])
        self.assertFalse({"slsa", "sigstore"} & {m["id"] for m in r["marks"]})


class SlsaFallback(unittest.TestCase):
    def test_the_slsa_mark_names_the_kinds_that_have_level_3(self):
        with tempfile.TemporaryDirectory() as d:
            rel = release_dir(d)
            r = pr.build(args(release_dir=rel, chart_digest=[]))
        marks = {m["id"]: m["value"] for m in r["marks"]}
        self.assertEqual(marks["slsa"], "Build L3: CLI files and image")
        self.assertEqual(marks["sigstore"], "Image, CLI")

    def test_a_cli_file_without_its_bundle_drops_the_cli_kind(self):
        with tempfile.TemporaryDirectory() as d:
            rel = release_dir(d)
            os.remove(os.path.join(rel, "ambit_linux_amd64.tar.gz.sigstore.json"))
            r = pr.build(args(release_dir=rel))
        self.assertEqual({m["id"]: m["value"] for m in r["marks"]}["slsa"], "Build L3: image and charts")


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


    def test_a_tag_that_names_only_a_line_is_current(self):
        with tempfile.TemporaryDirectory() as d:
            r = pr.build(args(versions=os.path.join(DATA, "versions.json")))
        node = next(x for x in r["versions"] if x["name"] == "Node.js base image")  # pinned 26-alpine, newest on the line 26.15.1
        self.assertEqual(node["status"], "current")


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

    def test_a_short_commit_or_a_bad_date_is_refused(self):
        for bad in (["--commit", "9c1689a"], ["--date", "20 Jan 2027"], ["--version", "latest"]):
            base = ["--version", "0.9.0", "--commit", COMMIT, "--date", "2027-01-20", "--out", os.devnull]
            i = base.index(bad[0])
            base[i + 1] = bad[1]
            rc = subprocess.run([sys.executable, "-I", SCRIPT, *base], capture_output=True, text=True)
            self.assertEqual(rc.returncode, 2, bad)


if __name__ == "__main__":
    unittest.main()
