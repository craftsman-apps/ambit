#!/usr/bin/env python3
"""Write runner.json of the release run (release-proof.yml): the machine the numbers were measured on.

  proof-runner.py begin  FILE --label ubuntu-latest      write the runner, image, CPU and memory, and the start time
  proof-runner.py set    FILE KEY=VALUE [KEY=VALUE ...]  add fields (kind_version, kubernetes_version, comparison, ...)
  proof-runner.py end    FILE                            add the end time

The runner comes from the environment that GitHub sets on every hosted runner (RUNNER_OS, RUNNER_ARCH, RUNNER_NAME,
RUNNER_ENVIRONMENT, ImageOS, ImageVersion). The CPU comes from /proc/cpuinfo and nproc, the memory from /proc/meminfo;
PROOF_CPUINFO and PROOF_MEMINFO name other files for the test. Only the standard library.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import sys


def now():
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def cpu_model(path):
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                if line.lower().startswith("model name"):
                    return line.split(":", 1)[1].strip()
    except OSError:
        pass
    return ""


def memory_kib(path):
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                if line.startswith("MemTotal:"):
                    return int(line.split()[1])
    except (OSError, ValueError, IndexError):
        pass
    return 0


def load(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def save(path, doc):
    os.makedirs(os.path.dirname(os.path.abspath(path)), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(doc, f, indent=2, sort_keys=True)
        f.write("\n")


def begin(args):
    env = os.environ
    cpus = os.cpu_count() or 0
    doc = {
        "schema": "ambit.release-proof-runner/v1",
        "measured_on": "a GitHub-hosted runner",
        "label": args.label,
        "runner": {
            "os": env.get("RUNNER_OS", ""),
            "arch": env.get("RUNNER_ARCH", ""),
            "name": env.get("RUNNER_NAME", ""),
            "environment": env.get("RUNNER_ENVIRONMENT", ""),
        },
        "image": {"os": env.get("ImageOS", ""), "version": env.get("ImageVersion", "")},
        "cpu": {"model": cpu_model(env.get("PROOF_CPUINFO", "/proc/cpuinfo")), "count": cpus},
        "memory_kib": memory_kib(env.get("PROOF_MEMINFO", "/proc/meminfo")),
        "kind_version": "",
        "kubernetes_version": "",
        "comparison": "the previous release and the candidate were measured one after the other in the same job, on the same runner",
        "run": {
            "id": env.get("GITHUB_RUN_ID", ""),
            "attempt": env.get("GITHUB_RUN_ATTEMPT", ""),
            "url": "{}/{}/actions/runs/{}".format(env.get("GITHUB_SERVER_URL", ""), env.get("GITHUB_REPOSITORY", ""), env.get("GITHUB_RUN_ID", ""))
            if env.get("GITHUB_RUN_ID")
            else "",
        },
        "started": now(),
        "finished": "",
    }
    if "PROOF_NPROC" in env:  # the test sets the count; on a runner nproc and os.cpu_count agree
        doc["cpu"]["count"] = int(env["PROOF_NPROC"])
    save(args.file, doc)
    return 0


def set_fields(args):
    doc = load(args.file)
    for pair in args.pairs:
        key, sep, value = pair.partition("=")
        if not sep or not key:
            print(f"proof-runner: not KEY=VALUE: {pair}", file=sys.stderr)
            return 2
        doc[key] = value
    save(args.file, doc)
    return 0


def end(args):
    doc = load(args.file)
    doc["finished"] = now()
    save(args.file, doc)
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    b = sub.add_parser("begin")
    b.add_argument("file")
    b.add_argument("--label", required=True)
    b.set_defaults(fn=begin)
    s = sub.add_parser("set")
    s.add_argument("file")
    s.add_argument("pairs", nargs="+")
    s.set_defaults(fn=set_fields)
    e = sub.add_parser("end")
    e.add_argument("file")
    e.set_defaults(fn=end)
    args = parser.parse_args(argv)
    return args.fn(args)


if __name__ == "__main__":
    sys.exit(main())
