#!/usr/bin/env python3
"""Tests for hack/attack-report.py: the join rules, the item statuses (a Go-only item is never tested), N for the
four lists, the file's metadata and every registry error (exit 1). Uses small made-up registries in temporary
directories, no cluster and no network."""
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "attack-report.py")


def write_json(path, obj):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(obj, f, indent=2)


def list_entry(iid, title, **kw):
    d = {"id": iid, "title": title}
    d.update(kw)
    return d


def base_lists():
    return {
        "schema": "ambit.attack-lists/v1",
        "lists": {
            "owasp-agentic": {
                "name": "OWASP Top 10 for Agentic Applications", "version": "2026", "date": "2025-12-09",
                "source": "https://example.test/agentic",
                "items": [
                    list_entry("A1", "Tested One", in_reach="one", not_in_reach="not one"),
                    list_entry("A2", "Out Of Scope Two", reason="outside a gateway"),
                    list_entry("A3", "Tested Three", in_reach="three", not_in_reach="not three"),
                    list_entry("A4", "Tested Four", in_reach="four", not_in_reach="not four"),
                    list_entry("A5", "Go Only Five", in_reach="five", not_in_reach="not five"),
                ],
            },
            "owasp-mcp": {
                "name": "OWASP MCP Top 10", "version": "v0.1 (2025, beta)", "date": "2026-07-29",
                "commit": "165fe0f78ef104459237b4a8e0f6e78db9b02391", "source": "https://example.test/mcp",
                "items": [list_entry("M1", "MCP One", in_reach="m", not_in_reach="not m")],
            },
            "owasp-llm": {
                "name": "OWASP Top 10 for LLM Applications", "version": "2026", "date": "2026-10-27",
                "source": "https://example.test/llm",
                "items": [list_entry("L1", "LLM One", in_reach="l", not_in_reach="not l")],
            },
            "mitre-atlas": {
                "name": "MITRE ATLAS", "version": "v2026.11", "date": "2026-11-27",
                "commit": "1d789c03d4a76db50bad63c0cd7a1a7e79e23e0e", "source": "https://example.test/atlas",
                "items": [
                    list_entry("AML.T0001", "Atlas One", in_reach="a", not_in_reach="not a"),
                    list_entry("AML.T0002", "Atlas Two", reason="outside a gateway too"),
                ],
            },
        },
        "gaps": {"owasp-agentic": {"A1": ["#333"]}, "owasp-mcp": {"M1": ["FX14"]}},
    }


def base_cases():
    return {
        "schema": "ambit.attack-cases/v1",
        "cases": [
            {"id": "AT-A1", "title": "A one", "lists": ["A1", "M1"], "atlas": ["AML.T0001"], "kind": "tag",
             "where": ["test/stepa.sh#1"], "package": "AP7", "advisories": [], "after": None},
            {"id": "AT-A3", "title": "A three", "lists": ["A3"], "atlas": [], "kind": "new",
             "where": ["test/stepa.sh#2"], "package": "AP7", "advisories": [], "after": None},
            {"id": "AT-A4", "title": "A four", "lists": ["A4"], "atlas": [], "kind": "tag",
             "where": ["test/stepa.sh#3"], "package": "AP7", "advisories": [], "after": None},
            {"id": "AT-GO", "title": "Go only", "lists": ["A5"], "atlas": [], "kind": "go",
             "where": ["internal/x/x_test.go:TestGo"], "package": "AP7", "advisories": [], "after": None},
            {"id": "AT-GHSA-aaaa-bbbb-cccc", "title": "Advisory case", "lists": ["L1"], "atlas": [], "kind": "tag",
             "where": ["test/stepa.sh#4"], "package": "AP7", "advisories": ["GHSA-aaaa-bbbb-cccc"], "after": None},
        ],
    }


def base_advisories():
    return {"schema": "ambit.attack-advisories/v1", "advisories": ["GHSA-aaaa-bbbb-cccc"]}


def base_stepa():
    return """#!/usr/bin/env bash
at_case AT-A1
pass "1 one"
at_case AT-A3
pass "2 two"
at_case AT-A4
pass "3 three"
at_case AT-GHSA-aaaa-bbbb-cccc
pass "4 four"
"""


def base_go():
    return "package x\n\nfunc TestGo(t *testing.T) {}\n"


class Fixture:
    def __init__(self):
        self.dir = tempfile.mkdtemp(prefix="attack-report-test-")
        self.cases = base_cases()
        self.lists = base_lists()
        self.advisories = base_advisories()
        self.stepa = base_stepa()
        self.go = base_go()
        self.helper = ""
        self.records = []

    def close(self):
        shutil.rmtree(self.dir, ignore_errors=True)

    def write(self):
        root = os.path.join(self.dir, "repo")
        files = [("test/stepa.sh", self.stepa), ("internal/x/x_test.go", self.go)]
        if self.helper:
            files.append(("test/stephelper.sh", self.helper))
        for rel, text in files:
            path = os.path.join(root, rel)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w", encoding="utf-8") as f:
                f.write(text)
        write_json(os.path.join(root, "test/attack/cases.json"), self.cases)
        write_json(os.path.join(root, "test/attack/lists.json"), self.lists)
        write_json(os.path.join(root, "test/attack/advisories.json"), self.advisories)
        rdir = os.path.join(self.dir, "records")
        shutil.rmtree(rdir, ignore_errors=True)
        os.makedirs(rdir)
        by_job = {}
        for rec in self.records:
            by_job.setdefault(rec.get("job", "e2e-a"), []).append(rec)
        for job, recs in by_job.items():
            with open(os.path.join(rdir, job + ".jsonl"), "w", encoding="utf-8") as f:
                for r in recs:
                    f.write(json.dumps({"id": r["id"], "where": r["where"], "result": r["result"], "job": r.get("job", "e2e-a")}) + "\n")
        self.paths = {
            "root": root,
            "records": rdir,
            "out": os.path.join(self.dir, "out/attack-results.json"),
        }
        return self.paths

    def command(self, p, extra_args=None, env=None, include_records=True):
        cmd = [sys.executable, "-I", SCRIPT,
               "--cases", os.path.join(p["root"], "test/attack/cases.json"),
               "--lists", os.path.join(p["root"], "test/attack/lists.json"),
               "--advisories", os.path.join(p["root"], "test/attack/advisories.json"),
               "--test-root", p["root"]]
        if include_records:
            cmd += ["--records", p["records"], "--out", p["out"]]
        cmd += ["--version", "0.9.0", "--commit", "0123456789abcdef0123456789abcdef01234567",
                "--run-id", "42", "--run-url", "https://example.test/runs/42",
                "--started", "2027-01-10T08:00:00Z", "--finished", "2027-01-10T08:41:00Z", "--runner", "test runner"]
        if extra_args:
            cmd = cmd[:5] + list(extra_args) + cmd[5:]
        e = dict(os.environ)
        if env:
            e.update(env)
        return subprocess.run(cmd, capture_output=True, text=True, env=e)

    def run(self, extra_args=None, env=None):
        p = self.write()
        r = self.command(p, extra_args=extra_args, env=env)
        doc = None
        if r.returncode == 0 and os.path.exists(p["out"]):
            doc = json.load(open(p["out"], encoding="utf-8"))
        return r, doc

    def add_passing_records(self, skip=()):
        for cid, where in (("AT-A1", "test/stepa.sh#1"), ("AT-A3", "test/stepa.sh#2"),
                           ("AT-A4", "test/stepa.sh#3"), ("AT-GO", "internal/x/x_test.go:TestGo"),
                           ("AT-GHSA-aaaa-bbbb-cccc", "test/stepa.sh#4")):
            if cid in skip:
                continue
            job = "go" if cid == "AT-GO" else "e2e-a"
            self.records.append({"id": cid, "where": where, "result": "pass", "job": job})


def item(doc, lid, iid):
    for it in doc["items"]:
        if it["list"] == lid and it["id"] == iid:
            return it
    raise AssertionError(f"item {lid}/{iid} missing")


def case(doc, cid):
    for c in doc["cases"]:
        if c["id"] == cid:
            return c
    raise AssertionError(f"case {cid} missing")


def check_all_pass():
    f = Fixture()
    try:
        f.add_passing_records()
        r, doc = f.run()
        assert r.returncode == 0, r.stderr
        assert doc["schema"] == "ambit.attack-results/v1", doc["schema"]
        assert doc["ambit"] == {"version": "0.9.0", "commit": "0123456789abcdef0123456789abcdef01234567"}
        assert doc["run"]["id"] == "42" and doc["run"]["runner"] == "test runner" and doc["run"]["url"] == "https://example.test/runs/42"
        assert doc["lists"]["owasp-agentic"]["version"] == "2026" and doc["lists"]["owasp-agentic"]["date"] == "2025-12-09"
        assert doc["lists"]["owasp-mcp"]["commit"] == "165fe0f78ef104459237b4a8e0f6e78db9b02391"
        assert all(c["result"] == "pass" for c in doc["cases"]), doc["cases"]
        assert case(doc, "AT-A1")["checks"] == [{"where": "test/stepa.sh#1", "result": "pass", "job": "e2e-a"}]
        assert item(doc, "owasp-agentic", "A1")["status"] == "tested"
        assert item(doc, "owasp-agentic", "A1")["gaps"] == ["#333"]
        assert item(doc, "owasp-mcp", "M1")["gaps"] == ["FX14"]
        assert item(doc, "owasp-agentic", "A2")["status"] == "out_of_scope"
        assert item(doc, "owasp-agentic", "A2")["reason"] == "outside a gateway"
        assert item(doc, "owasp-agentic", "A2")["cases"] == []
        # A Go-only item is never tested, even when its Go test passed.
        assert item(doc, "owasp-agentic", "A5")["status"] == "not_run", item(doc, "owasp-agentic", "A5")
        assert item(doc, "owasp-agentic", "A5")["status"] != "tested"
        assert item(doc, "owasp-mcp", "M1")["status"] == "tested"
        assert item(doc, "owasp-llm", "L1")["status"] == "tested"
        assert item(doc, "mitre-atlas", "AML.T0001")["status"] == "tested"
        assert item(doc, "mitre-atlas", "AML.T0002")["status"] == "out_of_scope"
        assert doc["summary"] == {
            "owasp-agentic": {"tested": 3, "out_of_scope": 1, "failed": 0, "not_run": 1, "total": 5},
            "owasp-mcp": {"tested": 1, "out_of_scope": 0, "failed": 0, "not_run": 0, "total": 1},
            "owasp-llm": {"tested": 1, "out_of_scope": 0, "failed": 0, "not_run": 0, "total": 1},
            "mitre-atlas": {"tested": 1, "out_of_scope": 1, "failed": 0, "not_run": 0, "total": 2},
        }, doc["summary"]
        assert "3/5" in r.stdout, r.stdout
    finally:
        f.close()


def check_one_fail():
    f = Fixture()
    try:
        f.add_passing_records()
        f.records.append({"id": "AT-A3", "where": "test/stepa.sh#2", "result": "fail", "job": "e2e-a"})
        r, doc = f.run()
        assert r.returncode == 0, r.stderr
        assert case(doc, "AT-A3")["result"] == "fail", case(doc, "AT-A3")
        assert item(doc, "owasp-agentic", "A3")["status"] == "failed"
        assert item(doc, "owasp-agentic", "A1")["status"] == "tested"
        assert doc["summary"]["owasp-agentic"] == {"tested": 2, "out_of_scope": 1, "failed": 1, "not_run": 1, "total": 5}, doc["summary"]
    finally:
        f.close()


def check_missing_record():
    f = Fixture()
    try:
        f.add_passing_records(skip=("AT-A4",))
        r, doc = f.run()
        assert r.returncode == 0, r.stderr
        c = case(doc, "AT-A4")
        assert c["result"] == "not_run" and "test/stepa.sh#3" in c.get("reason", ""), c
        assert c["checks"] == []
        assert item(doc, "owasp-agentic", "A4")["status"] == "not_run"
        assert item(doc, "owasp-agentic", "A1")["status"] == "tested"
        assert doc["summary"]["owasp-agentic"]["not_run"] == 2, doc["summary"]
        # Also when another check of the same case did run and passed.
        f2 = Fixture()
        try:
            # Give AT-A1 a second where check in the same file and leave its record out.
            f2.cases["cases"][0]["where"] = ["test/stepa.sh#1", "test/stepa.sh#5"]
            f2.stepa += 'at_case AT-A1\npass "5 five"\n'
            f2.add_passing_records()
            r2, doc2 = f2.run()
            assert r2.returncode == 0, r2.stderr
            c2 = case(doc2, "AT-A1")
            assert c2["result"] == "not_run" and "test/stepa.sh#5" in c2.get("reason", ""), c2
            assert c2["checks"] == [{"where": "test/stepa.sh#1", "result": "pass", "job": "e2e-a"}], c2["checks"]
        finally:
            f2.close()
    finally:
        f.close()


def expect_error(name, mutate, want):
    f = Fixture()
    try:
        f.add_passing_records()
        mutate(f)
        r, doc = f.run()
        assert r.returncode == 1, f"{name}: exit {r.returncode}, want 1; stdout={r.stdout}"
        assert doc is None, f"{name}: wrote a result file"
        out = r.stderr + r.stdout
        assert "registry error" in out and want in out, f"{name}: output lacks {want!r}: {out}"
        print(f"ok   {name} refused: {out.strip().splitlines()[0]}")
    finally:
        f.close()


def check_helper_failure():
    f = Fixture()
    try:
        f.cases["cases"].append({"id": "AT-HELP-FAIL", "title": "helper failure", "lists": [], "atlas": [], "kind": "new",
                                 "where": ["test/stephelper.sh#1b"], "package": "AP7", "advisories": [], "after": None})
        f.helper = ('#!/usr/bin/env bash\nset -uo pipefail\n'
                    'source "' + os.path.join(ROOT, "test", "lib.sh") + '"\n'
                    'hfail() { fail "no MCP session: helper failed"; }\n'
                    'at_case_where 1b AT-HELP-FAIL\nhfail\n')
        f.add_passing_records()
        p = f.write()
        # Run the real test recorder (test/lib.sh + at_case_where) and let the helper fail; it exits 1 and writes one
        # fail record at the explicit registered location test/stephelper.sh#1b.
        env = dict(os.environ, NS="ambit-system", KUBECONFIG=os.path.join(f.dir, "none"),
                   BASE="http://console.localtest.me:38080", AMBIT_ALLOW_DEFAULT_PORT="1",
                   AMBIT_ATTACK_DIR=p["records"], AMBIT_ATTACK_JOB="e2e-a")
        env.pop("CI", None)
        r_run = subprocess.run(["bash", "test/stephelper.sh"], cwd=p["root"], capture_output=True, text=True, env=env)
        assert r_run.returncode == 1 and "AT-HELP-FAIL" in r_run.stdout, (r_run.returncode, r_run.stdout, r_run.stderr)
        lines = [json.loads(l) for l in open(os.path.join(p["records"], "e2e-a.jsonl"))]
        helper_rec = [x for x in lines if x["id"] == "AT-HELP-FAIL"]
        assert len(helper_rec) == 1 and helper_rec[0]["where"] == "test/stephelper.sh#1b" and helper_rec[0]["result"] == "fail", helper_rec
        r = f.command(p)
        assert r.returncode == 0, r.stderr
        doc = json.load(open(p["out"], encoding="utf-8"))
        c = case(doc, "AT-HELP-FAIL")
        assert c["result"] == "fail" and c["checks"] == [{"where": "test/stephelper.sh#1b", "result": "fail", "job": "e2e-a"}], c
        assert item(doc, "owasp-agentic", "A5")["status"] == "not_run"
        print("ok   a real helper failure through test/lib.sh at_case_where records at its registered check and joins as fail")
    finally:
        f.close()


def check_not_run_approval():
    f = Fixture()
    try:
        f.add_passing_records(skip=("AT-A4",))
        r, doc = f.run()
        assert r.returncode == 0, r.stderr
        c = case(doc, "AT-A4")
        assert c["result"] == "not_run" and "ownerApprovedNotRun" not in c, c
        assert "ownerApprovedNotRun" not in item(doc, "owasp-agentic", "A4"), item(doc, "owasp-agentic", "A4")
        r, doc = f.run(extra_args=["--not-run-approved", "owner accepted: cluster unavailable"])
        assert r.returncode == 0, r.stderr
        assert case(doc, "AT-A4")["ownerApprovedNotRun"] == "owner accepted: cluster unavailable", case(doc, "AT-A4")
        a4 = item(doc, "owasp-agentic", "A4")
        assert a4["ownerApprovedNotRun"] == "owner accepted: cluster unavailable", a4
        # Every not_run item carries the owner's reason (including the Go-only item that is never tested).
        assert item(doc, "owasp-agentic", "A5")["ownerApprovedNotRun"] == "owner accepted: cluster unavailable"
        # A case that passed never gets the approval field.
        assert "ownerApprovedNotRun" not in case(doc, "AT-A1")
        r, doc = f.run(extra_args=["--not-run-approved", "owner accepted: cluster unavailable"], env={})
        assert r.returncode == 0, r.stderr
        print("ok   --not-run-approved writes ownerApprovedNotRun on not_run cases and items only")
    finally:
        f.close()


def check_metadata_priority():
    f = Fixture()
    try:
        f.add_passing_records()
        workflow = "a" * 40
        candidate = "0123456789abcdef0123456789abcdef01234567"
        r, doc = f.run(env={"GITHUB_SHA": workflow, "AMBIT_VERSION": "9.9.9"})
        assert r.returncode == 0, r.stderr
        assert doc["ambit"]["commit"] == candidate and doc["ambit"]["version"] == "0.9.0", doc["ambit"]
        r, doc = f.run(env={"GITHUB_SHA": workflow})
        assert r.returncode == 0, r.stderr
        assert doc["ambit"]["commit"] == candidate and doc["ambit"]["version"] == "0.9.0", doc["ambit"]
        # Without --commit the checked-out HEAD wins over GITHUB_SHA (the workflow dispatch revision).
        p = f.write()
        head = subprocess.run(["git", "-C", ROOT, "rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip()
        base = [sys.executable, "-I", SCRIPT, "--records", p["records"], "--out", p["out"],
                "--cases", os.path.join(p["root"], "test/attack/cases.json"),
                "--lists", os.path.join(p["root"], "test/attack/lists.json"),
                "--advisories", os.path.join(p["root"], "test/attack/advisories.json"),
                "--test-root", p["root"], "--version", "0.9.0"]
        env = dict(os.environ, GITHUB_SHA=workflow, AMBIT_VERSION="9.9.9")
        r2 = subprocess.run(base + ["--commit", candidate], capture_output=True, text=True, env=env)
        assert r2.returncode == 0, r2.stderr
        assert json.load(open(p["out"]))["ambit"]["commit"] == candidate
        r3 = subprocess.run(base, capture_output=True, text=True, env=env)
        assert r3.returncode == 0, r3.stderr
        got = json.load(open(p["out"]))["ambit"]
        assert head and got["commit"] == head and got["commit"] != workflow, got
        assert got["version"] == "0.9.0", got
        # Without --version, AMBIT_VERSION is the fallback.
        base_no_version = [a for a in base if a not in ("--version", "0.9.0")]
        r4 = subprocess.run(base_no_version, capture_output=True, text=True, env=env)
        assert r4.returncode == 0, r4.stderr
        assert json.load(open(p["out"]))["ambit"]["version"] == "9.9.9"
        print("ok   explicit --commit/--version win; otherwise checked-out HEAD and GITHUB_SHA are the fallbacks")
    finally:
        f.close()


def check_validate_registry():
    f = Fixture()
    try:
        p = f.write()
        r = f.command(p, extra_args=["--validate-registry"], include_records=False)
        assert r.returncode == 0, r.stderr
        assert "registry valid:" in r.stdout, r.stdout
        # Registry validation needs no records or output file and fails on an invalid registry.
        bad = Fixture()
        try:
            bad.write()
            bad.cases["cases"][0]["where"] = ["test/stepa.sh#7"]
            p2 = bad.write()
            r2 = bad.command(p2, extra_args=["--validate-registry"], include_records=False)
            assert r2.returncode == 1, r2.returncode
            assert "registry error" in r2.stderr, r2.stderr
        finally:
            bad.close()
        print("ok   --validate-registry accepts a valid registry and refuses an invalid one without records")
    finally:
        f.close()


def check_registry_errors():
    def item_no_cases_or_reason(f):
        f.lists["lists"]["owasp-agentic"]["items"].append(
            list_entry("A9", "Nothing", in_reach="x", not_in_reach="y"))

    def out_of_scope_with_cases(f):
        f.cases["cases"][3]["list"] = None  # unchanged; modify the next case to list the out-of-scope item
        f.cases["cases"][0]["lists"].append("A2")

    def case_no_check(f):
        f.cases["cases"].append({"id": "AT-ORPHAN", "title": "Orphan", "lists": [], "atlas": [], "kind": "new",
                                 "where": ["test/stepa.sh#9"], "package": "AP7", "advisories": [], "after": None})

    def wrong_suffix(f):
        f.cases["cases"][0]["where"] = ["test/stepa.sh#7"]

    def quoted_mention_only(f):
        f.stepa += 'echo "AT-MENTION"\n'
        f.cases["cases"].append({"id": "AT-MENTION", "title": "Mention only", "lists": [], "atlas": [], "kind": "new",
                                 "where": ["test/stepa.sh#8"], "package": "AP7", "advisories": [], "after": None})

    def unknown_list_item(f):
        f.cases["cases"][0]["lists"].append("Z99")

    def unknown_atlas_item(f):
        f.cases["cases"][0]["atlas"].append("AML.T9999")

    def advisory_without_case(f):
        f.cases["cases"][4]["advisories"] = []
        f.cases["cases"][4]["id"] = "AT-AREA-01"

    def tagged_not_in_cases(f):
        f.stepa += 'at_case AT-UNKNOWN\npass "8 eight"\n'

    def record_unknown_case(f):
        f.records.append({"id": "AT-NO-SUCH", "where": "test/stepa.sh#1", "result": "pass", "job": "e2e-a"})

    def record_unknown_where(f):
        f.records.append({"id": "AT-A1", "where": "test/stepa.sh#77", "result": "pass", "job": "e2e-a"})

    def out_of_scope_item_with_cases(f):
        f.lists["lists"]["owasp-agentic"]["items"][1]["reason"] = "outside"
        f.cases["cases"][0]["lists"].append("A2")

    def advisory_without_case_clean(f):
        f.advisories["advisories"].append("GHSA-dddd-eeee-ffff")
        # the case still exists for aaaa; the new advisory has no case

    for name, mutate, want in (
        ("item with neither cases nor a reason", item_no_cases_or_reason, "has neither cases nor a reason"),
        ("out-of-scope item with cases", out_of_scope_item_with_cases, "out-of-scope item"),
        ("case ID with no check in any test file", case_no_check, "has no check in any test file"),
        ("case where the correct file tags it at another check", wrong_suffix, "has no check in any test file"),
        ("case that is only mentioned in a quoted string", quoted_mention_only, "has no check in any test file"),
        ("case with an unknown list item", unknown_list_item, "does not exist"),
        ("case with an unknown ATLAS technique", unknown_atlas_item, "does not exist"),
        ("published advisory without a case", advisory_without_case_clean, "published advisory GHSA-dddd-eeee-ffff has no case"),
        ("case ID tagged in a test file but not in cases.json", tagged_not_in_cases, "is tagged in"),
        ("record for an unknown case ID", record_unknown_case, "unknown case ID"),
        ("record for an unknown where", record_unknown_where, "not in its where list"),
    ):
        expect_error(name, mutate, want)


def main():
    check_all_pass()
    print("ok   all records pass: N and the item statuses are computed; a Go-only item is never tested")
    check_one_fail()
    print("ok   a failing check makes the case and its item fail and lowers N")
    check_missing_record()
    print("ok   a missing record gives not_run with the missing check in reason")
    check_helper_failure()
    check_not_run_approval()
    check_metadata_priority()
    check_validate_registry()
    check_registry_errors()
    print("PASS attack-report_test")


if __name__ == "__main__":
    main()
