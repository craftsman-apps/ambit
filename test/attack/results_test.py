#!/usr/bin/env python3
"""Test of test/attack/results.py: one JSONL record per case ID in $AMBIT_ATTACK_DIR/<job>.jsonl, nothing without it."""
import json
import os
import sys
import tempfile

here = os.path.dirname(os.path.abspath(__file__))
root = os.path.dirname(os.path.dirname(here))
sys.path.insert(0, here)
import results  # noqa: E402

old_argv, old_dir, old_job = sys.argv[:], os.environ.get("AMBIT_ATTACK_DIR"), os.environ.get("AMBIT_ATTACK_JOB")
try:
    sys.argv[0] = os.path.join(root, "test", "oauthtest", "flow.py")
    with tempfile.TemporaryDirectory() as d:
        os.environ["AMBIT_ATTACK_DIR"] = d
        os.environ["AMBIT_ATTACK_JOB"] = "e2e-g1"
        results.record(["AT-GHSA-m77f-q8g2-c6gx", "AT-SIGNIN-05"], "6b", True)
        results.record(["AT-SIGNIN-05"], "7", False)
        rows = [json.loads(line) for line in open(os.path.join(d, "e2e-g1.jsonl"), encoding="utf-8")]
        want = [
            {"id": "AT-GHSA-m77f-q8g2-c6gx", "where": "test/oauthtest/flow.py#6b", "result": "pass", "job": "e2e-g1"},
            {"id": "AT-SIGNIN-05", "where": "test/oauthtest/flow.py#6b", "result": "pass", "job": "e2e-g1"},
            {"id": "AT-SIGNIN-05", "where": "test/oauthtest/flow.py#7", "result": "fail", "job": "e2e-g1"},
        ]
        assert rows == want, rows
        # gateway.py: the file in where is the script that ran.
        sys.argv[0] = os.path.join(root, "test", "oauthtest", "gateway.py")
        del os.environ["AMBIT_ATTACK_JOB"]
        results.record(["AT-SCOPE-05"], "2", True)
        row = json.loads(open(os.path.join(d, "local.jsonl"), encoding="utf-8").readline())
        assert row == {"id": "AT-SCOPE-05", "where": "test/oauthtest/gateway.py#2", "result": "pass", "job": "local"}, row
        # Without AMBIT_ATTACK_DIR nothing is written; empty ids write nothing.
        os.environ.pop("AMBIT_ATTACK_DIR")
        results.record(["AT-SCOPE-05"], "2", True)
        os.environ["AMBIT_ATTACK_DIR"] = d
        results.record([], "2", True)
        assert sorted(os.listdir(d)) == ["e2e-g1.jsonl", "local.jsonl"], os.listdir(d)
        # A job name that is not one file name component is refused and writes nothing.
        for bad in ("../escape", "a/b", "../../tmp/x", ".hidden", "a b", "e2e-g1\n", "e2e-g1\n../x"):
            os.environ["AMBIT_ATTACK_JOB"] = bad
            try:
                results.record(["AT-SCOPE-05"], "2", True)
            except ValueError:
                pass
            else:
                raise AssertionError(f"a bad job name {bad!r} was accepted")
        assert sorted(os.listdir(d)) == ["e2e-g1.jsonl", "local.jsonl"], os.listdir(d)
        assert not os.path.exists(os.path.join(os.path.dirname(d), "escape.jsonl"))
finally:
    sys.argv[:] = old_argv
    for k, v in (("AMBIT_ATTACK_DIR", old_dir), ("AMBIT_ATTACK_JOB", old_job)):
        if v is None:
            os.environ.pop(k, None)
        else:
            os.environ[k] = v
print("PASS results_test")
