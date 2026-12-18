#!/usr/bin/env python3
"""Find `run:` steps of GitHub workflows that pipe a command into tee, grep or head and have no pipefail.

A `run:` step without `shell:` runs as `bash -e {0}`: no pipefail, so `check | tee file` passes when `check` fails.
`shell: bash` runs `bash --noprofile --norc -eo pipefail {0}`. A pipe is fine when the shell of its step is bash (the
step's own, or the `defaults.run.shell` of its job or workflow), or when `set -o pipefail` (also `set -eo pipefail`, `set
-euo pipefail`) comes before it in the script. Steps that run in pwsh, powershell, cmd or python are left out, and so are
steps without a shell of a job that runs only on Windows. A step that holds the word `precheck-ok` is left out (use it when the
first command of the pipe cannot fail, or its failure is checked another way, and say why in a comment).

The parser reads the YAML by lines, with the standard library only (it runs in CI and on a laptop). It understands block
scalars (`run: |`), plain scalars on more than one line, and a step written as a flow mapping (`- {name: x, run: "a | b"}`).

With --scripts it reads shell scripts instead: it reports a line that ends a pipeline in `grep -q`, `grep -m` or `head`, in a
script that turns pipefail on (the writer of the pipe gets SIGPIPE, and the pipeline fails at random). Quoted text and
comments are not read, `||` is not a pipe, and a line that holds `precheck-ok` is left out. Only the lines added since
COMMIT are read (with --since).

Usage: workflow-pipes.py [--scripts] [--since COMMIT] FILE...
  --since COMMIT  report only steps that were not reported in the file as it was at COMMIT (the text of the script decides,
                  so a step whose `shell: bash` was removed is reported); a file git does not know is read whole.
Exit code: 1 when something is reported, 0 otherwise, 2 on wrong usage.
"""
import re
import subprocess
import sys

PIPE = re.compile(r"(?:^|[^|])\|\s*(?:tee|grep|head)\b")  # a pipe into one of the three, not ||
SET_ON = re.compile(r"\bset\s+(?:-[A-Za-z]+\s+)*-[A-Za-z]*o\s+pipefail\b")
SET_OFF = re.compile(r"\bset\s+\+[A-Za-z]*o\s+pipefail\b")
RUN_KEY = re.compile(r"^(\s*)(- )?run:\s*(.*)$")
FLOW_STEP = re.compile(r"^(\s*)- \{(.*)\}\s*(?:#.*)?$")
SHELL_KEY = re.compile(r"^\s*(?:- )?shell:\s*(.+?)\s*$")
JOB_KEY = re.compile(r"^ {2}[A-Za-z0-9_-]+:\s*(#.*)?$")
MARKER = "precheck-ok"


def indent(line):
    return len(line) - len(line.lstrip(" "))


def unquote(value):
    value = re.sub(r"\s+#.*$", "", value.strip()).strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "'\"":
        return value[1:-1]
    return value


SHELL_ANY = re.compile(r"\bshell:\s*(\"[^\"]*\"|'[^']*'|[^,}\s#][^,}#]*)")


def default_shell(lines, lo, hi, col):
    """The `defaults.run.shell` written at indent `col` between lines lo and hi (any YAML style), or None."""
    for n in range(lo, hi):
        m = re.match(r"^ {%d}defaults:\s*(.*)$" % col, lines[n])
        if not m:
            continue
        sm = SHELL_ANY.search(m.group(1))
        if sm:  # a flow mapping on the line
            return unquote(sm.group(1))
        for k in range(n + 1, hi):
            if lines[k].strip() and indent(lines[k]) <= col:
                break
            sm = SHELL_ANY.search(strip_comment(lines[k]))
            if sm:
                return unquote(sm.group(1))
    return None


def job_bounds(lines, i):
    """The first and last line of the job (a key at indent 2) that holds line i."""
    start = i
    while start > 0 and not JOB_KEY.match(lines[start]):
        start -= 1
    end = i + 1
    while end < len(lines) and not JOB_KEY.match(lines[end]):
        end += 1
    return start, end


def runner_text(lines, js, je):
    """The text that names the runners of a job: its runs-on (also over several lines) and, for a matrix, the os lists."""
    out = []
    for n in range(js, je):
        m = re.match(r"^ {4}runs-on:\s*(.*)$", lines[n])
        if m:
            out.append(m.group(1))
            k = n + 1
            while k < je and lines[k].strip() and indent(lines[k]) > 4:
                out.append(lines[k])
                k += 1
    if "matrix" in " ".join(out):
        for n in range(js, je):
            if re.match(r"^\s+(os|runner|runs-on|runs_on|platform|image)\s*:", lines[n]):
                out.append(lines[n])
                k = n + 1
                while k < je and re.match(r"^\s+- ", lines[k]):
                    out.append(lines[k])
                    k += 1
    return " ".join(out).lower()


def windows_only(text):
    return "windows" in text and not any(w in text for w in ("ubuntu", "linux", "macos"))


def strip_comment(line):
    return re.sub(r"(^|\s)#.*$", "", line)


def strip_quoted(line):
    """The line without quoted text (it is not a command), read from left to right. A command substitution $(...) is code
    also inside double quotes, and quotes inside it start again."""
    out = []
    stack = []  # "dq" (inside double quotes), "sub" (inside $( ) ) or "paren" (a ( ) inside a substitution)
    i, n = 0, len(line)
    while i < n:
        c = line[i]
        top = stack[-1] if stack else "code"
        if top == "dq":
            if c == "\\":
                i += 2
            elif c == '"':
                stack.pop()
                i += 1
            elif c == "$" and line[i + 1 : i + 2] == "(":
                stack.append("sub")
                out.append("(")
                i += 2
            else:
                i += 1
            continue
        if c == "'":
            j = line.find("'", i + 1)
            i = n if j < 0 else j + 1
        elif c == '"':
            stack.append("dq")
            i += 1
        elif c == "$" and line[i + 1 : i + 2] == "(":
            stack.append("sub")
            out.append("(")
            i += 2
        elif top in ("sub", "paren") and c == "(":
            stack.append("paren")
            out.append(c)
            i += 1
        elif top in ("sub", "paren") and c == ")":
            stack.pop()
            out.append(c)
            i += 1
        else:
            out.append(c)
            i += 1
    return "".join(out)


def unsafe_pipe(body, shell_pipefail):
    """True when a pipe into tee, grep or head runs while pipefail is off."""
    # Without comments, and a pipe at the end of a line joined with the command on the next line.
    text = "\n".join(strip_quoted(strip_comment(l)) for l in body.split("\n"))
    text = re.sub(r"\|[ \t]*\n\s*", "| ", text)
    on = shell_pipefail
    for line in text.split("\n"):
        events = [(m.start(), "on") for m in SET_ON.finditer(line)] + [(m.start(), "off") for m in SET_OFF.finditer(line)]
        events += [(m.start(), "pipe") for m in PIPE.finditer(line)]
        for _, kind in sorted(events):
            if kind == "on":
                on = True
            elif kind == "off":
                on = False
            elif not on:
                return True
    return False


def analyze(text):
    """The unsafe run steps of a workflow: a list of (line number, fingerprint of the script)."""
    lines = text.split("\n")
    top = default_shell(lines, 0, len(lines), 0)
    found = []
    i = 0
    while i < len(lines):
        line = lines[i]
        flow = FLOW_STEP.match(line)
        m = RUN_KEY.match(line)
        if flow:
            rm = re.search(r"\brun:\s*(\"(?:[^\"\\]|\\.)*\"|'[^']*'|[^,}]+)", flow.group(2))
            sm = re.search(r"\bshell:\s*(\"[^\"]*\"|'[^']*'|[^,}]+)", flow.group(2))
            if not rm:
                i += 1
                continue
            body, shell, s, e, j = unquote(rm.group(1)), (unquote(sm.group(1)) if sm else None), i, i + 1, i + 1
            line_no = i
        elif m:
            key_col = len(m.group(1)) + (2 if m.group(2) else 0)
            step_col = key_col - 2
            value = m.group(3)
            j = i + 1
            if value[:1] in ("|", ">"):
                while j < len(lines) and (lines[j].strip() == "" or indent(lines[j]) > key_col):
                    j += 1
                body = "\n".join(lines[i + 1 : j])
            else:
                while j < len(lines) and lines[j].strip() != "" and indent(lines[j]) > key_col:  # a plain scalar goes on
                    j += 1
                body = "\n".join([value] + [l.strip() for l in lines[i + 1 : j]])
            s = i
            if not m.group(2):
                while s > 0 and not re.match(r"^ {%d}- " % step_col, lines[s]):
                    s -= 1
            e = j
            while e < len(lines) and (lines[e].strip() == "" or lines[e].lstrip().startswith("#") or indent(lines[e]) > step_col):
                e += 1
            shell = None
            for n in range(s, e):
                if i <= n < j:
                    continue  # the script itself
                sm = SHELL_KEY.match(lines[n])
                if sm and indent(lines[n]) in (key_col, step_col):
                    shell = unquote(sm.group(1))
            line_no = i
        else:
            i += 1
            continue
        js, je = job_bounds(lines, s)
        runners = runner_text(lines, js, je)
        if shell is None:
            shell = default_shell(lines, js, je, 4) or top
        step_text = "\n".join(lines[s:e])
        if shell is not None and re.match(r"(pwsh|powershell|cmd|python)", shell):
            skip = True
        elif shell is None and windows_only(runners):
            skip = True
        else:
            pipefail_shell = shell is not None and (shell == "bash" or "pipefail" in shell)
            skip = MARKER in step_text or not unsafe_pipe(body, pipefail_shell)
        if not skip:
            found.append((line_no + 1, re.sub(r"\s+", " ", body).strip()))
        i = max(j, i + 1)
    return found


PIPE_END = re.compile(r"(?:^|[^|])\|\s*(?:grep(?:\s+-\S*)*\s+(?:-[A-Za-z]*[qm]\S*|--quiet|--max-count\S*)|head(?:\s|$))")


def added_lines(path, since):
    """The lines of a file that a change adds (the whole file when git does not know it or there is no commit)."""
    with open(path, encoding="utf-8") as f:
        text = f.read()
    if not since or subprocess.run(["git", "ls-files", "--error-unmatch", "--", path], capture_output=True).returncode != 0:
        return text.split("\n")
    r = subprocess.run(["git", "diff", "-U0", "--no-renames", since, "--", path], capture_output=True, text=True)
    if r.returncode != 0:
        raise SystemExit(f"{path}: git diff failed: {r.stderr.strip()}")
    return [l[1:] for l in r.stdout.split("\n") if l.startswith("+") and not l.startswith("+++")]


def check_script(path, since):
    with open(path, encoding="utf-8") as f:
        if "pipefail" not in f.read():
            return []
    out = []
    for line in added_lines(path, since):
        if MARKER in line:
            continue
        if PIPE_END.search(strip_quoted(strip_comment(line))):
            out.append(f"{path}: a pipeline ends in grep -q, grep -m or head under pipefail (capture the output in a variable first,"
                       f" or add 'precheck-ok' to the line): {line.strip()}")
    return out


def base_text(path, since):
    if not since:
        return ""
    r = subprocess.run(["git", "show", f"{since}:{path}"], capture_output=True, text=True)
    return r.stdout if r.returncode == 0 else ""


def check_file(path, since):
    with open(path, encoding="utf-8") as f:
        found = analyze(f.read())
    old = [fp for _, fp in analyze(base_text(path, since))]
    out = []
    for line_no, fp in found:
        if fp in old:  # a step that was unsafe before this change too
            old.remove(fp)
            continue
        out.append(f"{path}:{line_no}: this run step pipes into tee, grep or head, with no 'shell: bash' and no 'set -o pipefail':"
                   " a failing first command is hidden (add 'shell: bash')")
    return out


def main(argv):
    since = ""
    scripts = False
    files = []
    args = list(argv)
    while args:
        a = args.pop(0)
        if a == "--since":
            since = args.pop(0) if args else ""
        elif a == "--scripts":
            scripts = True
        elif a in ("-h", "--help"):
            print(__doc__)
            return 0
        else:
            files.append(a)
    if not files:
        print("usage: workflow-pipes.py [--scripts] [--since COMMIT] FILE...", file=sys.stderr)
        return 2
    problems = []
    for path in files:
        problems += check_script(path, since) if scripts else check_file(path, since)
    for p in problems:
        print(p)
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
