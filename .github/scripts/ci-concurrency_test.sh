#!/usr/bin/env bash
# Test for the concurrency group of ci.yml: the merge queue's builds of one pull request share a group (so a new build cancels the old
# run), different pull requests do not, and a pull request, a manual run and a call from another workflow keep the group they had.
# The expression is read from ci.yml and evaluated by a small evaluator (==, &&, ||, format(), property paths, strings). && and || short-circuit as
# in GitHub's evaluator: an operand that is not needed is not evaluated, and the test lists the properties that were read.
set -uo pipefail
cd "$(dirname "$0")/../.."
python3 -I - <<'PY'
import re, sys

text = open(".github/workflows/ci.yml").read()
m = re.search(r"(?m)^concurrency:\n  group: \$\{\{ (.+) \}\}\n  cancel-in-progress: (\w+)\n", text)
fails = 0
def check(name, cond, detail=""):
    global fails
    print(("ok   " if cond else "FAIL ") + name + ("" if cond else "  " + str(detail)))
    fails += 0 if cond else 1
check("ci.yml has a concurrency group with an expression and cancel-in-progress", m is not None)
if m is None:
    sys.exit(1)
expr, cancel = m.group(1), m.group(2)
check("cancel-in-progress is true", cancel == "true", cancel)

# --- a small evaluator of the expression language that the group uses
TOKEN = r"'(?:[^']|'')*'|[A-Za-z_][A-Za-z0-9_.\-]*|==|!=|&&|\|\||[(),]"
tok = re.findall(TOKEN, expr)
check("the expression has nothing the evaluator does not know", re.sub(TOKEN, "", expr).strip() == "", re.sub(TOKEN, "", expr))
pos = 0
ROOTS = ("github", "inputs")  # the only contexts of the group; true, false and null are not supported by this evaluator
def peek(): return tok[pos] if pos < len(tok) else None
def take(t=None):
    global pos
    v = tok[pos]; pos += 1
    if t is not None and v != t: raise SystemExit("expected %s, got %s in %s" % (t, v, expr))
    return v
def truthy(v): return v not in ("", None)
reads = []  # the properties that were really read (an operand that is skipped by && or || reads nothing)
# live=False parses an operand without evaluating it: the tokens are consumed, no property is read.
def p_or(ctx, live=True):
    v = p_and(ctx, live)
    while peek() == "||":
        take(); r = p_and(ctx, live and not truthy(v)); v = v if truthy(v) else r
    return v
def p_and(ctx, live=True):
    v = p_eq(ctx, live)
    while peek() == "&&":
        take(); r = p_eq(ctx, live and truthy(v)); v = r if truthy(v) else v
    return v
def p_eq(ctx, live=True):
    v = p_primary(ctx, live)
    while peek() in ("==", "!="):
        op = take(); r = p_primary(ctx, live)
        v = "true" if ((str(v).lower() == str(r).lower()) == (op == "==")) else ""
    return v
def p_primary(ctx, live=True):
    t = take()
    if t.startswith("'"): return t[1:-1].replace("''", "'")
    if peek() == "(":
        take("("); args = []
        while peek() != ")":
            args.append(p_or(ctx, live))
            if peek() == ",": take()
        take(")")
        if t == "format": return re.sub(r"\{(\d+)\}", lambda k: str(args[1 + int(k.group(1))]), args[0]) if live else ""
        raise SystemExit("unknown function " + t)
    if t.split(".")[0] not in ROOTS: raise SystemExit("unsupported name or literal in the expression: " + t)
    if not live: return ""
    reads.append(t)
    v = ctx
    for part in t.split("."):
        v = v.get(part, "") if isinstance(v, dict) else ""
    return v
def evaluate(expression, ctx):
    global pos, tok
    tok, pos = re.findall(TOKEN, expression), 0
    del reads[:]
    v = p_or(ctx)
    if pos != len(tok): raise SystemExit("the evaluator stopped at token %d of %d in %s" % (pos, len(tok), expression))
    return v
group = lambda ctx: evaluate(expr, ctx)

def nest(flat):  # {"github.event_name": "x"} -> {"github": {"event_name": "x"}}
    out = {}
    for k, v in flat.items():
        d = out
        parts = k.split(".")
        for q in parts[:-1]: d = d.setdefault(q, {})
        d[parts[-1]] = v
    return out

# the evaluator on small expressions: operands that are not needed are not read, also on the right of ==
probe = nest({"github.ref": "r", "inputs.ref": "i"})
evaluate("'selected' || '' == github.ref", probe)
check("the evaluator skips the right side of || and its == operand", reads == [], reads)
evaluate("'' && inputs.ref == github.ref || inputs.ref", probe)
check("the evaluator skips the right side of && and reads only what the || needs", reads == ["inputs.ref"], reads)
check("the evaluator gives the value of the operand that decides", evaluate("'' || inputs.ref", probe) == "i" and evaluate("inputs.ref && github.ref", probe) == "r", "")
try:
    evaluate("true || github.ref", probe); check("the evaluator refuses a literal it does not support (true)", False)
except SystemExit as e:
    check("the evaluator refuses a literal it does not support (true)", "unsupported" in str(e), e)
tok, pos = re.findall(TOKEN, expr), 0

msg = lambda n: "Merge pull request #%d from craftsman-apps/pueding/branch-%d\n\nA title" % (n, n)
queue = lambda n, sha: nest({"github.event_name": "merge_group", "github.ref": "refs/heads/gh-readonly-queue/main/pr-%d-%s" % (n, sha), "github.event.merge_group.head_commit.message": msg(n)})
g1 = group(queue(1132, "aaaa")); g2 = group(queue(1132, "bbbb")); g3 = group(queue(1129, "cccc"))
# GitHub compares concurrency groups without regard to case
same = lambda a, b: a.lower() == b.lower()
check("two builds of the queue for one pull request share a group (the new run cancels the old)", same(g1, g2), (g1, g2))
check("the queue runs of two pull requests do not share a group", not same(g1, g3), (g1, g3))
check("a queue group does not look like the group of a branch", g1.startswith("ci-queue-") and "refs/heads" not in g1, g1)
nomsg = nest({"github.event_name": "merge_group", "github.event.merge_group.head_ref": "refs/heads/gh-readonly-queue/main/pr-1-aaaa", "github.event.merge_group.head_commit.message": ""})
check("a queue commit without a message falls back to its branch (no group shared by every pull request)", group(nomsg) == "ci-queue-refs/heads/gh-readonly-queue/main/pr-1-aaaa", group(nomsg))
pr = nest({"github.event_name": "pull_request", "github.ref": "refs/pull/1132/merge"})
check("a pull request keeps its group, ci-<ref>", group(pr) == "ci-refs/pull/1132/merge", group(pr))
dispatch = nest({"github.event_name": "workflow_dispatch", "github.ref": "refs/heads/pueding/x"})
check("a manual run keeps its group, ci-<ref>", group(dispatch) == "ci-refs/heads/pueding/x", group(dispatch))
# in a called workflow github.event_name is the event of the caller (here a tag push), not "workflow_call"
call = nest({"github.event_name": "push", "github.ref": "refs/tags/v1.0.0", "inputs.ref": "0123abcd"})
check("a call from another workflow keeps its group, the commit it tests", group(call) == "ci-0123abcd", group(call))
check("a call does not read github.ref when it has inputs.ref", "github.ref" not in reads and "inputs.ref" in reads, reads)
# the small run (e2e-parts.yml): its own group per branch, so it cancels only an older small run of that branch
small = group(nest({"github.event_name": "workflow_dispatch", "github.ref": "refs/heads/pueding/x", "inputs.ref": "0123abcd", "inputs.e2e_only": "e"}))
check("a small run has the group of its branch", small == "ci-parts-refs/heads/pueding/x", small)
check("a small run does not cancel a manual run or a pull request run", not same(small, group(dispatch)) and not same(small, group(pr)), small)
check("a small run does not cancel the release test of the same commit", not same(small, group(call)), (small, group(call)))
# short-circuit: only what the chosen branch needs is read
group(pr)
check("a pull request does not read any merge_group property", not any("merge_group" in r for r in reads), reads)
group(queue(1132, "aaaa"))
check("a queue run reads the commit message and does not read the pull-request group's properties", "github.event.merge_group.head_commit.message" in reads and "inputs.ref" not in reads and "github.ref" not in reads, reads)
group(nest({"github.event_name": "merge_group", "github.event.merge_group.head_commit.message": "m"}))
check("the head_ref fallback is not read when the message is there", "github.event.merge_group.head_ref" not in reads, reads)
# a pull request title that is edited between two builds changes the commit message: the entry has another group, and the old run is not
# cancelled (known limit: the group is cut from the message by an expression, which cannot take only the first line).
edited = queue(1132, "aaaa"); edited["github"]["event"]["merge_group"]["head_commit"]["message"] += " (edited)"
check("known limit: an edited title gives the entry another group", not same(group(edited), g1), (group(edited), g1))
sys.exit(1 if fails else 0)
PY
rc=$?
[ "$rc" -eq 0 ] && echo "all passed"
exit "$rc"
