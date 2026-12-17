"""Attack case result records for the Python checks (test/oauthtest/flow.py and gateway.py).

record(ids, check, ok) appends one JSON-Lines record per case ID to $AMBIT_ATTACK_DIR/<AMBIT_ATTACK_JOB or local>.jsonl:
  {"id":"AT-...","where":"test/oauthtest/flow.py#7","result":"pass","job":"e2e-g1"}
Without AMBIT_ATTACK_DIR nothing is written. The shape is the one at_case in test/lib.sh writes; the join in
hack/attack-report.py (AP7) reads both.
"""
import json
import os
import re
import sys

JOB_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*$")


def record(ids, check, ok):
    d = os.environ.get("AMBIT_ATTACK_DIR", "")
    if not d or not ids:
        return
    job = os.environ.get("AMBIT_ATTACK_JOB") or "local"
    if not JOB_RE.fullmatch(job):
        raise ValueError(f"invalid AMBIT_ATTACK_JOB {job!r}: want a file name component (letters, digits, . _ -)")
    root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    script = os.path.abspath(sys.argv[0])
    try:
        rel = os.path.relpath(script, root).replace(os.sep, "/")
    except ValueError:
        rel = ""
    if not rel.startswith("test/"):
        rel = "test/oauthtest/" + os.path.basename(script)
    where = f"{rel}#{check}"
    os.makedirs(d, exist_ok=True)
    with open(os.path.join(d, job + ".jsonl"), "a", encoding="utf-8") as f:
        for case_id in ids:
            f.write(json.dumps({"id": case_id, "where": where, "result": "pass" if ok else "fail", "job": job},
                               separators=(",", ":")) + "\n")
