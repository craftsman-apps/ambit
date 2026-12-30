#!/usr/bin/env bash
# Tests for e2e-parts.sh: which parts of the e2e matrix a run gets.
set -uo pipefail
cd "$(dirname "$0")"
fails=0
names() { jq -r '[.[].name] | join(" ")' ; }
check() { # check <name> <want names> <parts argument...>
  local name=$1 want=$2; shift 2
  local got; got=$(./e2e-parts.sh "$@" 2>/dev/null | names)
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want '$want', got '$got'"; fails=$((fails + 1)); fi
}
check "no argument: every part" "a ui b c f d e g1 g2 g3 refusal capture"
check "all: every part" "a ui b c f d e g1 g2 g3 refusal capture" all
check "empty value (a pull request): every part" "a ui b c f d e g1 g2 g3 refusal capture" ""
check "one part" "f" f
check "two parts, in matrix order" "a e" "e a"
check "a repeated part runs once" "f" "f f"
check "the three parts of the OAuth step" "g1 g2 g3" "g3 g1 g2"
# The Playwright specs run as shards (web/e2e, `playwright test --shard=N/M`): every part with "ui":true has one shard, and the shards of
# all of them are exactly 1/M to M/M, so no spec stops running (a missing shard would skip its share of the specs).
shards=$(./e2e-parts.sh | jq -r '[.[] | select(.ui) | .shard // "none"] | sort | join(" ")')
if [ "$shards" = "1/2 2/2" ]; then echo "ok   the UI parts carry the shards 1/2 and 2/2"; else echo "FAIL the shards of the UI parts: want '1/2 2/2', got '$shards'"; fails=$((fails + 1)); fi
if ./e2e-parts.sh | jq -e '[.[] | select(.ui | not) | has("shard")] | any | not' >/dev/null; then echo "ok   only the UI parts carry a shard"; else echo "FAIL a part without UI tests has a shard"; fails=$((fails + 1)); fi
if ./e2e-parts.sh | jq -e '[.[] | select(.ui) | .shard | split("/") | {n: (.[0] | tonumber), m: (.[1] | tonumber)}] | (map(.m) | unique | length) == 1 and ([.[].n] | sort) == [range(1; (.[0].m) + 1)]' >/dev/null; then echo "ok   the shards are 1/M to M/M of one M"; else echo "FAIL the shards are not 1/M to M/M of one M"; fails=$((fails + 1)); fi
if [ "$(./e2e-parts.sh ui | jq -r '.[0].shard')" = "1/2" ] && [ "$(./e2e-parts.sh a | jq -r '.[0].shard')" = "2/2" ]; then echo "ok   part ui is shard 1/2 and part a is shard 2/2"; else echo "FAIL the shard of part ui or a changed"; fails=$((fails + 1)); fi
# the shard of the part reaches Playwright: ci.yml passes it to make test-ui, and the Makefile gives UI_ARGS to playwright test
if grep -q 'make test-ui UI_ARGS="--shard=$PW_SHARD"' ../workflows/ci.yml && grep -q 'PW_SHARD: "${{ matrix.part.shard }}"' ../workflows/ci.yml && grep -q 'npx playwright test \$(UI_ARGS)' ../../Makefile && grep -q 'test/adminpw.sh ambit-system kind-ambit)" \]' ../workflows/ci.yml; then echo "ok   ci.yml gives the shard of the part to playwright test through make test-ui"; else echo "FAIL the shard does not reach playwright test"; fails=$((fails + 1)); fi
# the part "ui" has the step the specs expect (args applies test/mcp/objects.yaml), and part a keeps all of its steps
want_ui=$(./e2e-parts.sh ui | jq -r '.[0].steps'); want_a=$(./e2e-parts.sh a | jq -r '.[0].steps')
if [ "$want_ui" = args ] && [ "$want_a" = "0 1 2 3 3b 3c args" ]; then echo "ok   part ui runs step args; part a keeps its steps"; else echo "FAIL steps of ui '$want_ui' and a '$want_a'"; fails=$((fails + 1)); fi
# No step is lost or runs twice: every step of the default of `make test` (Makefile STEPS; oauth is oauth1 to oauth3) is in a part, no
# step is in two parts except args (the part ui needs it for the specs, and part a keeps it), and the only step in a part that the
# Makefile does not list is c8. Moving a step from one part to another keeps this true; dropping one fails here.
make_steps=$(sed -n 's/^STEPS ?= //p' ../../Makefile | tr ' ' '\n' | sed 's/^oauth$/oauth1\noauth2\noauth3/' | sort -u)
part_steps=$(./e2e-parts.sh | jq -r '.[].steps' | tr ' ' '\n' | grep . | sort)
lost=$(comm -23 <(printf '%s\n' "$make_steps") <(printf '%s\n' "$part_steps" | sort -u) | tr '\n' ' ')
extra=$(comm -13 <(printf '%s\n' "$make_steps") <(printf '%s\n' "$part_steps" | sort -u) | tr '\n' ' ')
twice=$(printf '%s\n' "$part_steps" | uniq -d | tr '\n' ' ')
if [ -z "$lost" ]; then echo "ok   every step of make test is in a part"; else echo "FAIL steps in no part: $lost"; fails=$((fails + 1)); fi
if [ "$extra" = "c8 " ]; then echo "ok   the only part step that make test does not list is c8"; else echo "FAIL steps that make test does not list: '$extra'"; fails=$((fails + 1)); fi
if [ "$twice" = "args " ]; then echo "ok   only args is in two parts"; else echo "FAIL steps in two parts: '$twice'"; fails=$((fails + 1)); fi
# no part is much longer than the rest: the steps measured as the longest (12 5.6, savings 6.1, collectorcreds 5.6, 8 12.7, oauth 18.6, capture 14.1, 10 and 9 7.0,
# evidence 8.3, agents 7.5, fd 6.3) sum to at most 22.6 minutes in any one part (setup adds 3; the target is at most about 25 for the job)
weights='12=5.6 ext=1.8 savings=6.1 guardrec=0.8 evidence=8.3 collectorcreds=5.6 8=12.7 fallback=0.8 10=7.0 keys=4.3 9=7.0 c8=0.8 compress=0.8 sa=1.6 agents=7.5 agentconn=0.5 stderr=0.7 4a=2.0 4b=0.8 4d=0.5 5=2.7 6=0.6 7=1.1 guard=2.2 fd=6.3 platforms=1.0 rotate=1.0 oauth1=18.6 oauth2=13.5 oauth3=11.5 refusal=2.6 attack1=0.7 attack2=1.4 capture=14.1 0=0.0 1=1.2 2=0.9 3=1.3 3b=0.4 3c=0.7 args=1.0'
worst=$(./e2e-parts.sh | jq -r '.[] | "\(.name) \(.steps)"' | while read -r name stps; do
  for s in $stps; do w=$(tr ' ' '\n' <<<"$weights" | awk -F= -v s="$s" '$1 == s { print $2; exit }'); echo "$name ${w:-0}"; done; done \
  | awk '{t[$1]+=$2} END {m=0; for (k in t) if (t[k]>m) {m=t[k]; n=k}; printf "%s %.1f", n, m}')
if awk -v w="${worst#* }" 'BEGIN {exit !(w <= 22.6)}'; then echo "ok   no part has more than 22.6 minutes of measured steps (the longest: $worst)"; else echo "FAIL the longest part by measured steps: $worst"; fails=$((fails + 1)); fi
steps=$(./e2e-parts.sh refusal | jq -r '.[0].steps')
if [ "$steps" = "refusal attack1 attack2 evidence" ]; then echo "ok   the refusal part runs refusal, attack1, attack2 and evidence"; else echo "FAIL the refusal part steps: want 'refusal attack1 attack2 evidence', got '$steps'"; fails=$((fails + 1)); fi
rc=0; ./e2e-parts.sh "z" >/dev/null 2>&1 || rc=$?
if [ "$rc" != 0 ]; then echo "ok   an unknown part is an error"; else echo "FAIL an unknown part gave exit 0"; fails=$((fails + 1)); fi
rc=0; ./e2e-parts.sh "g" >/dev/null 2>&1 || rc=$?
if [ "$rc" != 0 ]; then echo "ok   g is not a part any more (it is g1 to g3)"; else echo "FAIL g gave exit 0"; fails=$((fails + 1)); fi
rc=0; ./e2e-parts.sh "f z" >/dev/null 2>&1 || rc=$?
if [ "$rc" != 0 ]; then echo "ok   one unknown part among known ones is an error"; else echo "FAIL f z gave exit 0"; fails=$((fails + 1)); fi
# ci.yml: step oauth1 runs once (a retry on the same cluster timed out in the Helm upgrade in every failed run, 6 of 6);
# every other e2e step keeps the one retry.
loop=$(sed -n '/for s in \${{ matrix.part.steps }}; do/,/^          done$/p' ../workflows/ci.yml)
if [[ $loop == *'if [ "$s" = oauth1 ]; then'*'make test STEPS="$s" || exit 1'*'else'*'.github/scripts/retry-once.sh "e2e part'* ]]; then
  echo "ok   ci.yml: oauth1 runs without retry-once and the other e2e steps keep it"
else
  echo "FAIL ci.yml: oauth1 retry or the retry of the other e2e steps is missing"; fails=$((fails + 1))
fi
# The small manual run (.github/workflows/e2e-parts.yml calls ci.yml with e2e_only): it runs `changes`, `image` and the named e2e
# parts, and nothing else. Every other event runs the same jobs as without it. The `needs`, `if` and expressions are read from
# the workflows; the job outputs come from changes.sh.
python3 -I - <<'PY' || fails=$((fails + 1))
import glob, os, re, subprocess, sys, tempfile

ci = open("../workflows/ci.yml").read()
fails = 0
def check(name, cond, detail=""):
    global fails
    print(("ok   " if cond else "FAIL ") + name + ("" if cond else "  " + str(detail)))
    fails += 0 if cond else 1

jobs = {}
for job, body in re.findall(r"(?ms)^  ([A-Za-z0-9_-]+):\n(.*?)(?=^  [A-Za-z0-9_-]+:\n|^  #|\Z)", ci.split("\njobs:\n", 1)[1]):
    needs = re.search(r"(?m)^    needs: \[?([^\]\n]*)\]?", body)
    cond = re.search(r"(?m)^    if: (.*)$", body)
    jobs[job] = ([n.strip() for n in needs.group(1).split(",")] if needs else [], cond.group(1) if cond else "")

def evaluate(expr, ctx):
    """The part of the expression language that these expressions use; && and || give the deciding operand, as in GitHub."""
    expr = re.sub(r"^\$\{\{(.*)\}\}$", r"\1", expr.strip().strip('"')).strip()
    words = {"&&": " and ", "||": " or ", "!": " not ", "always()": "True", "cancelled()": "False"}
    def word(m):
        t = m.group(0)
        if t in words: return words[t]
        if t[0].isalpha(): return "ctx.get(%r)" % t
        return t
    return eval(re.sub(r"'[^']*'|always\(\)|cancelled\(\)|[A-Za-z_][A-Za-z0-9_.\-]*|!=|==|&&|\|\||!", word, expr).strip(), {"ctx": ctx})

def outputs(only, files):
    env = dict(os.environ, E2E_ONLY=only or "")
    out = subprocess.run(["./changes.sh"], input="\n".join(files), capture_output=True, text=True, env=env, check=True).stdout
    return {"needs.changes.outputs." + k: v for k, v in (l.split("=") for l in out.split())}

def ran(ctx, only=None, files=()):
    ctx = dict(ctx, **outputs(only, files), **{"inputs.e2e_only": only})
    done = {}
    def runs(j):
        if j not in done:
            needs, cond = jobs[j]
            ok = [runs(n) for n in needs]
            status = "always()" in cond or "cancelled()" in cond
            done[j] = (status or all(ok)) and (not cond or bool(evaluate(cond, ctx)))
        return done[j]
    return {j for j in jobs if runs(j)}

every = set(jobs) - {"cli-unit-macos-try2"}  # the second try runs only after a lost macOS runner
dispatch = {"github.event_name": "workflow_dispatch"}
pr = {"github.event_name": "pull_request", "vars.MERGE_QUEUE": "true"}
check("small run: only changes, image and e2e", ran(dispatch, only="e") == {"changes", "image", "e2e"}, sorted(ran(dispatch, only="e")))
check("small run: the file list of the branch does not add jobs", ran(dispatch, only="e", files=["go.mod"]) == {"changes", "image", "e2e"})
check("manual run of ci.yml: every job", ran(dispatch) == every, sorted(every ^ ran(dispatch)))
check("release test (a call without e2e_only): every job", ran(dict(dispatch, **{"inputs.ref": "0123abcd"})) == every)
check("merge queue run: every job", ran({"github.event_name": "merge_group"}, files=["go.mod"]) == every)
check("pull request with the queue on: every job but e2e", ran(pr, files=["go.mod"]) == every - {"e2e"}, sorted(every ^ ran(pr, files=["go.mod"])))
draft = dict(pr, **{"github.event.pull_request.draft": True})
check("draft pull request: every job but e2e and quickstart", ran(draft, files=["go.mod"]) == every - {"e2e", "quickstart"})

# The step that reads the part names, run as ci.yml runs it.
step = re.search(r"(?ms)^      - name: Which e2e parts\?\n(.*?)(?=^\n|^  [a-z#])", ci).group(1)
env_exprs = dict(re.findall(r'(?m)^          ([A-Z]+): "(.*)"$', step))
script = "\n".join(l[10:] for l in step.split("        run: |\n", 1)[1].splitlines())
def parts_step(ctx):
    env = {k: evaluate(v, ctx) or "" for k, v in env_exprs.items()}
    with tempfile.NamedTemporaryFile("r+") as out:
        rc = subprocess.run(["bash", "-e", "-c", script], cwd="../..", capture_output=True, env=dict(os.environ, GITHUB_OUTPUT=out.name, **env)).returncode
        return rc, re.findall(r'"name":"([^"]+)"', out.read())
small = lambda v: parts_step(dict(dispatch, **{"inputs.e2e_only": v}))
check("small run: the matrix has the named parts", small("e b") == (0, ["b", "e"]), small("e b"))
for bad in (" ", "  ", "zz", "e zz", "\n"):
    check("small run: %r stops the run" % bad, small(bad)[0] != 0, small(bad))
check("manual run with parts=e: the matrix has e", parts_step(dict(dispatch, **{"inputs.parts": "e"})) == (0, ["e"]))
check("release test: every part", len(parts_step(dict(dispatch, **{"inputs.ref": "0123abcd"}))[1]) == 12)
check("merge queue run: every part", len(parts_step({"github.event_name": "merge_group"})[1]) == 12)

# Only e2e-parts.yml switches the small form on, and only a person (or worker) starts it.
caller = open("../workflows/e2e-parts.yml").read() if os.path.exists("../workflows/e2e-parts.yml") else ""
on = re.search(r"(?ms)^on:\n(.*?)^(?=\S)", caller)
check("e2e-parts.yml starts by hand only", on is not None and re.findall(r"(?m)^  (\w+):", on.group(1)) == ["workflow_dispatch"])
check("e2e-parts.yml calls ci.yml", "uses: ./.github/workflows/ci.yml" in caller)
only = re.search(r'(?m)^      e2e_only: "(.*)"$', caller)
value = lambda v: evaluate(only.group(1), {"inputs.parts": v}) if only else None
check("e2e-parts.yml passes the parts, and a blank for an empty value (never the empty value of a full run)", value("a e") == "a e" and value("") == " " and value(None) == " ", (value("a e"), value("")))
users = {os.path.basename(f): n for f in glob.glob("../workflows/*.y*ml") for n in [len(re.findall(r"\be2e_only:", open(f).read()))] if n}
check("only e2e-parts.yml passes e2e_only, and ci.yml declares it once", users == {"ci.yml": 1, "e2e-parts.yml": 1}, users)
check("e2e_only is an input of a call only, empty by default", re.search(r'(?m)^      e2e_only:\n        description: .*\n        required: false\n        default: ""\n', ci.split("\n  workflow_call:\n", 1)[1]) is not None)
sys.exit(1 if fails else 0)
PY
[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
