#!/usr/bin/env python3
"""One half of the pair of load limits (release-proof.yml, job rollback), for information only: it is never a check.

  proof-load.py NAME DIR

Runs test/stress.sh (STRESS) against the cluster of the job and writes DIR/suites/NAME.json: the result of the suite, or
{"not_measured": "<reason>"}; the raw files go to DIR/suites/raw/NAME. A suite that runs longer than LOAD_LIMIT seconds
(default 1200) is killed. COMMIT replaces candidate.commit in the result (the suite records the commit of the checkout, which
is not the previous release). Always exits 0. Only the standard library.
"""

import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import threading


def run(suite, out, limit):
    """The result of one run of the suite; raises with the reason when there is none."""
    p = subprocess.Popen([suite], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env={**os.environ, "OUT": out},
                         start_new_session=True)
    failure = [""]

    def copy():
        for line in p.stdout:
            sys.stdout.buffer.write(line)
            sys.stdout.flush()
            if line.startswith(b"FAIL "):
                failure[0] = line.decode(errors="replace").strip()

    reader = threading.Thread(target=copy, daemon=True)
    reader.start()
    try:
        rc = p.wait(timeout=limit)
    except subprocess.TimeoutExpired:
        rc = None
    # the whole group: a child that the suite left running (or the suite itself, after the limit) holds the output open
    try:
        os.killpg(p.pid, signal.SIGKILL)
    except OSError:  # nothing left in the group
        pass
    reader.join(10)
    if rc is None:
        raise RuntimeError("test/stress.sh did not finish within %g seconds" % limit)
    if rc != 0:
        raise RuntimeError(failure[0] or "test/stress.sh ended with exit code %d and wrote no result" % rc)
    try:
        with open(os.path.join(out, "stress.json"), encoding="utf-8") as f:
            result = json.load(f)
        if os.environ.get("COMMIT"):
            result["candidate"]["commit"] = os.environ["COMMIT"]
    except (OSError, ValueError, KeyError, TypeError) as e:
        raise RuntimeError("test/stress.sh wrote no readable result: %s" % e) from e
    return result


def main():
    name, dest = sys.argv[1:3]
    raw = os.path.join(dest, "suites", "raw")
    os.makedirs(raw, exist_ok=True)
    out = tempfile.mkdtemp()
    try:
        result = run(os.environ.get("STRESS", "test/stress.sh"), out, float(os.environ.get("LOAD_LIMIT", "1200")))
    except (OSError, RuntimeError) as e:
        result = {"not_measured": str(e)}
        print("::warning::%s: the load limit was not measured (it is information, not a check): %s" % (name, e))
    with open(os.path.join(dest, "suites", name + ".json"), "w", encoding="utf-8") as f:
        json.dump(result, f)
    if os.path.isdir(os.path.join(out, "raw", "stress")):
        shutil.copytree(os.path.join(out, "raw", "stress"), os.path.join(raw, name), dirs_exist_ok=True)


if __name__ == "__main__":
    main()
