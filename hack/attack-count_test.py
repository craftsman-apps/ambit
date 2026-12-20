#!/usr/bin/env python3
"""Tests for hack/attack-count.py with recorded result files: all pass, one fail and one item out of scope give the
right N and decide whether the homepage line is shown. No cluster and no network."""
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "attack-count.py")
REGISTERED = {
    name: [it["id"] for it in doc["items"]]
    for name, doc in json.load(open(os.path.join(ROOT, "test", "attack", "lists.json"), encoding="utf-8"))["lists"].items()
}


def make_file(agentic, mcp, llm):
    items, summary = [], {}
    for name, statuses in (("owasp-agentic", agentic), ("owasp-mcp", mcp), ("owasp-llm", llm)):
        counts = {k: 0 for k in ("tested", "out_of_scope", "failed", "not_run")}
        for i, st in enumerate(statuses):
            counts[st] += 1
            it = {"list": name, "id": REGISTERED[name][i], "title": "Item", "status": st, "cases": []}
            if st == "out_of_scope":
                it["reason"] = "outside a gateway"
            else:
                it["in_reach"] = "x"
                it["not_in_reach"] = "y"
                it["gaps"] = []
            items.append(it)
        counts["total"] = len(statuses)
        summary[name] = counts
    return {"schema": "ambit.attack-results/v1", "items": items, "summary": summary}


def run(doc):
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "attack-results.json")
        json.dump(doc, open(p, "w"))
        r = subprocess.run([sys.executable, "-I", SCRIPT, "--results", p], capture_output=True, text=True)
        if r.returncode != 0:
            raise AssertionError(r.stderr)
        return json.loads(r.stdout)


def check_all_pass():
    doc = make_file(["tested"] * 8 + ["out_of_scope"] * 2, ["tested"] * 10, ["tested"] * 5 + ["out_of_scope"] * 5)
    got = run(doc)
    assert got["owasp-agentic"]["tested"] == 8 and got["owasp-agentic"]["total"] == 10 and got["owasp-agentic"]["shown"], got
    assert got["owasp-mcp"]["tested"] == 10 and got["owasp-llm"]["tested"] == 5, got
    assert got["owasp-agentic"]["line"] == "8 of 10 OWASP Agentic risks tested at the gateway. 2 are outside a gateway's reach: why."
    assert got["owasp-mcp"]["line"] == "10 of 10 OWASP MCP risks tested at the gateway."
    assert got["owasp-llm"]["line"] == "5 of 10 OWASP LLM risks tested at the gateway. 5 are outside a gateway's reach: why."


def check_one_fail():
    doc = make_file(["tested"] * 7 + ["failed", "out_of_scope", "out_of_scope"], ["tested"] * 10,
                    ["tested"] * 5 + ["out_of_scope"] * 5)
    got = run(doc)
    assert got["owasp-agentic"]["tested"] == 7 and got["owasp-agentic"]["failed"] == 1, got
    assert got["owasp-agentic"]["shown"] is False, got
    assert got["owasp-mcp"]["shown"] is True and got["owasp-llm"]["shown"] is True, got


def check_one_out_of_scope():
    # One more item moved to out of scope: N drops by one, and the out of scope count rises.
    doc = make_file(["tested"] * 7 + ["out_of_scope"] * 3, ["tested"] * 10, ["tested"] * 5 + ["out_of_scope"] * 5)
    got = run(doc)
    assert got["owasp-agentic"]["tested"] == 7 and got["owasp-agentic"]["out_of_scope"] == 3, got
    assert "7 of 10 OWASP Agentic risks tested at the gateway. 3 are outside a gateway's reach: why." == got["owasp-agentic"]["line"]


def check_inconsistent_file():
    doc = make_file(["tested"] * 8 + ["out_of_scope"] * 2, ["tested"] * 10, ["tested"] * 5 + ["out_of_scope"] * 5)
    doc["summary"]["owasp-agentic"]["tested"] = 7
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "attack-results.json")
        json.dump(doc, open(p, "w"))
        r = subprocess.run([sys.executable, "-I", SCRIPT, "--results", p], capture_output=True, text=True)
        assert r.returncode == 1 and "does not match its items" in r.stderr, (r.returncode, r.stderr)


def check_incomplete():
    doc = make_file(["tested"] * 8 + ["out_of_scope"] * 2, ["tested"] * 10, ["tested"] * 5 + ["out_of_scope"] * 5)
    doc["items"] = [i for i in doc["items"] if not (i["list"] == "owasp-agentic" and i["id"] == REGISTERED["owasp-agentic"][-1])]
    doc["summary"]["owasp-agentic"] = {"tested": 8, "out_of_scope": 1, "failed": 0, "not_run": 0, "total": 9}
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "attack-results.json")
        json.dump(doc, open(p, "w"))
        r = subprocess.run([sys.executable, "-I", SCRIPT, "--results", p], capture_output=True, text=True)
        assert r.returncode == 1 and "want 10" in r.stderr, (r.returncode, r.stderr)
    empty = {"schema": "ambit.attack-results/v1", "items": [], "summary": {
        n: {"tested": 0, "out_of_scope": 0, "failed": 0, "not_run": 0, "total": 0} for n, _ in
        (("owasp-agentic", "a"), ("owasp-mcp", "m"), ("owasp-llm", "l"))}}
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "attack-results.json")
        json.dump(empty, open(p, "w"))
        r = subprocess.run([sys.executable, "-I", SCRIPT, "--results", p], capture_output=True, text=True)
        assert r.returncode == 1 and "want 10" in r.stderr, (r.returncode, r.stderr)


def check_duplicate_id():
    doc = make_file(["tested"] * 8 + ["out_of_scope"] * 2, ["tested"] * 10, ["tested"] * 5 + ["out_of_scope"] * 5)
    mcp = [i for i in doc["items"] if i["list"] == "owasp-mcp"]
    mcp[0]["id"] = mcp[1]["id"]
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "attack-results.json")
        json.dump(doc, open(p, "w"))
        r = subprocess.run([sys.executable, "-I", SCRIPT, "--results", p], capture_output=True, text=True)
        assert r.returncode == 1 and "twice" in r.stderr, (r.returncode, r.stderr)


def check_replacement_id():
    doc = make_file(["tested"] * 8 + ["out_of_scope"] * 2, ["tested"] * 10, ["tested"] * 5 + ["out_of_scope"] * 5)
    doc["items"][-1]["id"] = "NOT-A-REGISTERED-ITEM"
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "attack-results.json")
        json.dump(doc, open(p, "w"))
        r = subprocess.run([sys.executable, "-I", SCRIPT, "--results", p], capture_output=True, text=True)
        assert r.returncode == 1 and "do not match the registered items" in r.stderr, (r.returncode, r.stderr)


def check_one_not_run():
    statuses = ["tested"] * 9 + ["not_run"]
    doc = make_file(["tested"] * 8 + ["out_of_scope"] * 2, statuses, ["tested"] * 5 + ["out_of_scope"] * 5)
    got = run(doc)
    assert got["owasp-mcp"]["tested"] == 9 and got["owasp-mcp"]["not_run"] == 1 and got["owasp-mcp"]["total"] == 10, got
    assert got["owasp-mcp"]["shown"] is False, got
    assert got["owasp-agentic"]["shown"] is True and got["owasp-llm"]["shown"] is True, got


if __name__ == "__main__":
    check_all_pass()
    check_one_fail()
    check_one_out_of_scope()
    check_incomplete()
    check_duplicate_id()
    check_replacement_id()
    check_one_not_run()
    check_inconsistent_file()
    print("PASS attack-count_test")
