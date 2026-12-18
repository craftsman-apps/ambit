#!/usr/bin/env python3
"""Find `run:` steps of GitHub workflows that pipe a command into tee, grep or head and have no pipefail.

A `run:` step without `shell:` runs as `bash -e {0}`: no pipefail, so `check | tee file` passes when `check` fails.
`shell: bash` runs `bash --noprofile --norc -eo pipefail {0}`. A step is fine when its shell is bash (the step's, or the
`defaults.run.shell` of its job or workflow), or when its script says `set -o pipefail` (or `set -euo pipefail`). Steps
that run in pwsh, powershell, cmd or python are left out, and so are steps of a job that runs on Windows. A step that holds
the word `precheck-ok` is left out (use it when the first command of the pipe cannot fail, or its failure is checked
another way, and say why in a comment).

Usage: workflow-pipes.py [--since COMMIT] FILE...
  --since COMMIT  report only steps that have a line added since COMMIT (git diff); a file git does not know is read whole.
Exit code: 1 when a step is reported, 0 otherwise. Only the standard library: it runs in CI and on a laptop.
"""
import re
import subprocess
import sys

PIPE = re.compile(r"(^|[^|])\|\s*(tee|grep|head)\b")  # a pipe, not ||
PIPEFAIL = re.compile(r"\bset\b[^\n]*\bpipefail\b")
RUN_KEY = re.compile(r"^(\s*)(- )?run:\s*(.*)$")
SHELL_KEY = re.compile(r"^\s*(?:- )?shell:\s*([^#\n]+?)\s*(?:#.*)?$")
MARKER = "precheck-ok"


def indent(line):
    return len(line) - len(line.lstrip(" "))


def added_lines(path, since):
    """The 1-based line numbers added since a commit; None means every line."""
    if not since:
        return None
    if subprocess.run(["git", "ls-files", "--error-unmatch", "--", path], capture_output=True).returncode != 0:
        return None
    diff = subprocess.run(["git", "diff", "-U0", "--no-renames", since, "--", path], capture_output=True, text=True).stdout
    lines = set()
    for m in re.finditer(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@", diff, re.M):
        start = int(m.group(1))
        lines.update(range(start, start + (int(m.group(2)) if m.group(2) is not None else 1)))
    return lines


def default_shell(text):
    m = re.search(r"defaults:[\s\S]{0,80}?shell:\s*([A-Za-z]+)", text)
    return m.group(1) if m else None


def job_bounds(lines, i):
    """The first and last line of the job (a key at indent 2) that holds line i."""
    start = i
    while start > 0 and not re.match(r"^ {2}[A-Za-z0-9_-]+:\s*(#.*)?$", lines[start]):
        start -= 1
    end = i + 1
    while end < len(lines) and not re.match(r"^ {2}[A-Za-z0-9_-]+:\s*(#.*)?$", lines[end]):
        end += 1
    return start, end


def check_file(path, since):
    with open(path, encoding="utf-8") as f:
        lines = f.read().split("\n")
    added = added_lines(path, since)
    top = default_shell("\n".join(lines[: next((n for n, l in enumerate(lines) if l.startswith("jobs:")), len(lines))]))
    found = []
    i = 0
    while i < len(lines):
        m = RUN_KEY.match(lines[i])
        if not m:
            i += 1
            continue
        key_col = len(m.group(1)) + (2 if m.group(2) else 0)
        step_col = key_col - 2
        value = m.group(3)
        if value[:1] in ("|", ">"):
            j = i + 1
            while j < len(lines) and (lines[j].strip() == "" or indent(lines[j]) > key_col):
                j += 1
            body = "\n".join(lines[i + 1 : j])
        else:
            j = i + 1
            body = value
        # The step: from its "- " line to the next line at its own indent or less (comment lines do not end it).
        s = i
        if not m.group(2):
            while s > 0 and not re.match(r"^ {%d}- " % step_col, lines[s]):
                s -= 1
        e = j
        while e < len(lines) and (lines[e].strip() == "" or lines[e].lstrip().startswith("#") or indent(lines[e]) > step_col):
            e += 1
        shell = None
        for n in range(s, e):
            if s <= n < j and n >= i:
                continue  # the script itself
            sm = SHELL_KEY.match(lines[n])
            if sm and indent(lines[n]) in (key_col, step_col):
                shell = sm.group(1).strip("'\"")
        js, je = job_bounds(lines, s)
        job_text = "\n".join(lines[js:je])
        runs_on = re.search(r"^ {4}runs-on:\s*(.*)$", job_text, re.M)
        if shell is None:
            shell = default_shell(job_text) or top
        step_text = "\n".join(lines[s:e])
        skip = (
            (runs_on is not None and "windows" in runs_on.group(1).lower())
            or (shell is not None and re.match(r"(pwsh|powershell|cmd|python)", shell))
            or (shell is not None and (shell == "bash" or "pipefail" in shell))
            or MARKER in step_text
            or PIPEFAIL.search(body)
            or not PIPE.search(body)
        )
        touched = added is None or any(n + 1 in added for n in range(s, e))
        if not skip and touched:
            found.append(f"{path}:{i + 1}: this run step pipes into tee, grep or head, with no 'shell: bash' and no 'set -o pipefail':"
                         " a failing first command is hidden (add 'shell: bash')")
        i = max(j, i + 1)
    return found


def main(argv):
    since = ""
    files = []
    args = list(argv)
    while args:
        a = args.pop(0)
        if a == "--since":
            since = args.pop(0) if args else ""
        elif a in ("-h", "--help"):
            print(__doc__)
            return 0
        else:
            files.append(a)
    if not files:
        print("usage: workflow-pipes.py [--since COMMIT] FILE...", file=sys.stderr)
        return 2
    problems = []
    for path in files:
        problems += check_file(path, since)
    for p in problems:
        print(p)
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
