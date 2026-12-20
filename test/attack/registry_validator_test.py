#!/usr/bin/env python3
"""Negative tests of test/attack/registry_test.py: a misspelled Go test name, a bogus where location and missing
case fields are refused with a message that says what is wrong."""
import copy
import json
import os
import subprocess
import sys
import tempfile

here = os.path.dirname(os.path.abspath(__file__))
root = os.path.dirname(os.path.dirname(here))
cases = json.load(open(os.path.join(here, "cases.json"), encoding="utf-8"))
lists = os.path.join(here, "lists.json")


def run(mutate):
    data = copy.deepcopy(cases)
    mutate(data)
    with tempfile.TemporaryDirectory() as d:
        p = os.path.join(d, "cases.json")
        json.dump(data, open(p, "w", encoding="utf-8"))
        r = subprocess.run([sys.executable, os.path.join(here, "registry_test.py"), p, lists, root], capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr


def typo(data):
    for case in data["cases"]:
        for i, w in enumerate(case["where"]):
            if ".go:" in w:
                f, t = w.split(":", 1)
                case["where"][i] = f + ":" + t + "X"
                return
    raise AssertionError("no Go test where entry to misspell")


def bogus(data):
    data["cases"][0]["where"] = ["bogus"]


def missing(data):
    del data["cases"][0]["advisories"]
    del data["cases"][0]["after"]


for label, mutate, want in (
    ("misspelled Go test", typo, "not declared"),
    ("bogus where", bogus, "malformed where"),
    ("missing case fields", missing, "lacks advisories"),
):
    rc, out = run(mutate)
    if rc == 0 or want not in out:
        print(f"FAIL {label}: rc={rc}, output lacks {want!r}: {out}")
        sys.exit(1)
print("PASS registry_validator_test: misspelled Go test, bogus where and missing fields are refused")
