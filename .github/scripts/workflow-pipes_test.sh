#!/usr/bin/env bash
# Tests for workflow-pipes.py: a run step that pipes into tee, grep or head needs `shell: bash` or `set -o pipefail`.
set -uo pipefail
cd "$(dirname "$0")"
tool=$PWD/workflow-pipes.py
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT
P='|'  # so that this file does not hold the text it tests for

# case_ <name> <flagged lines, space separated; empty = none>  (the workflow is on standard input)
# The finder must exit 1 when it reports and 0 when it does not; a crash (exit 2 or a traceback) fails the case.
case_() {
  local name=$1 want=$2 out rc got
  cat >"$W/w.yml"
  out=$(python3 -I "$tool" "$W/w.yml" 2>&1); rc=$?
  got=$(sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p' <<<"$out" | tr '\n' ' ' | sed 's/ $//')
  local want_rc=0; [ -z "$want" ] || want_rc=1
  if [ "$got" = "$want" ] && [ "$rc" = "$want_rc" ]; then echo "ok   $name"; else echo "FAIL $name: want lines '$want' exit $want_rc, got '$got' exit $rc: $out"; fails=$((fails + 1)); fi
}
# since_ <name> <flagged lines> <commit>: the finder run with --since in the repository of the test
since_() {
  local name=$1 want=$2 base=$3 file=$4 out rc got want_rc=0
  [ -z "$want" ] || want_rc=1
  out=$(python3 -I "$tool" --since "$base" "$file" 2>&1); rc=$?
  got=$(sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p' <<<"$out" | tr '\n' ' ' | sed 's/ $//')
  if [ "$got" = "$want" ] && [ "$rc" = "$want_rc" ]; then echo "ok   $name"; else echo "FAIL $name: want '$want' exit $want_rc, got '$got' exit $rc: $out"; fails=$((fails + 1)); fi
}

case_ "tee without shell: flagged" "7" <<YML
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - name: Check
        run: make check $P tee out.txt
YML
case_ "shell: bash: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - name: Check
        shell: bash
        run: make check $P tee out.txt
YML
case_ "shell: bash after the run key: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P tee out.txt
        shell: bash
YML
case_ "set -o pipefail in the script: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          set -o pipefail
          make check $P tee out.txt
YML
case_ "set -euo pipefail in the script: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          set -euo pipefail
          make check $P tee out.txt
YML
case_ "a block script that pipes into grep: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          make check $P grep -v noise
YML
case_ "a block script that pipes into head: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          make list $P head -n 3
YML
case_ "a pipe on the next line: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          make check $P
            tee out.txt
YML
case_ "|| is not a pipe" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check || grep x file
YML
case_ "a pipe into another command (sort): not in the rule" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make list $P sort
YML
case_ "no pipe: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check
YML
case_ "shell: sh is not bash with pipefail: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P tee out.txt
        shell: sh
YML
case_ "shell: pwsh: left out" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P tee out.txt
        shell: pwsh
YML
case_ "a Windows job: left out" "" <<YML
jobs:
  a:
    runs-on: windows-latest
    steps:
      - run: make check $P tee out.txt
YML
case_ "defaults.run.shell: pwsh of the job: left out" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    defaults: { run: { shell: pwsh } }
    steps:
      - run: make check $P tee out.txt
YML
case_ "defaults.run.shell: bash of the job: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    defaults:
      run:
        shell: bash
    steps:
      - run: make check $P tee out.txt
YML
case_ "defaults.run.shell: bash of the workflow: fine" "" <<YML
defaults:
  run:
    shell: bash
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P tee out.txt
YML
case_ "the default shell of another job does not help this job" "10" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    defaults: { run: { shell: bash } }
    steps:
      - run: make check
  b:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P tee out.txt
YML
case_ "the word shell: in the script is not a shell setting" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo "shell: bash" $P tee out.txt
YML
case_ "precheck-ok in the step: left out" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo hi $P tee out.txt  # precheck-ok: echo cannot fail
YML
case_ "two steps: only the one that pipes is flagged, with its own line" "11" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - name: First
        run: make build
      - name: Second
        shell: bash
        run: make a $P tee a.txt
      - name: Third
        run: make b $P tee b.txt
YML
case_ "a step with other keys before and after run" "7" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - name: Check
        if: always()
        run: make check $P tee out.txt
        env: { A: b }
YML

case_ "a step written as a flow mapping: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - {name: Check, run: "make check $P tee out.txt"}
YML
case_ "a step written as a flow mapping with shell: bash: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - {name: Check, shell: bash, run: "make check $P tee out.txt"}
YML
case_ "a plain scalar on two lines: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P
          tee out.txt
YML
case_ "set -o pipefail in a comment does not count" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          # set -o pipefail
          make check $P tee out.txt
YML
case_ "set +o pipefail before the pipe: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          set -o pipefail
          set +o pipefail
          make check $P tee out.txt
YML
case_ "pipefail set after the pipe: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          make check $P tee out.txt
          set -o pipefail
YML
case_ "set -o pipefail before the pipe on the same line: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: set -o pipefail; make check $P tee out.txt
YML
case_ "set -e -o pipefail: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          set -e -o pipefail
          make check $P tee out.txt
YML
case_ "defaults.run.shell: \"bash\" in quotes: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    defaults:
      run:
        # the shell of every step
        shell: "bash"
    steps:
      - run: make check $P tee out.txt
YML
case_ "defaults.run.shell: bash -e {0} has no pipefail: flagged" "8" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    defaults:
      run:
        shell: bash -e {0}
    steps:
      - run: make check $P tee out.txt
YML
case_ "a Windows job with shell: bash -e {0}: flagged" "5" <<YML
jobs:
  a:
    runs-on: windows-latest
    steps:
      - run: make check $P tee out.txt
        shell: bash -e {0}
YML
case_ "a Windows job with shell: bash: fine" "" <<YML
jobs:
  a:
    runs-on: windows-latest
    steps:
      - run: make check $P tee out.txt
        shell: bash
YML
case_ "a matrix with Linux and Windows legs and no shell: flagged" "8" <<YML
jobs:
  a:
    runs-on: \${{ matrix.os }}
    strategy:
      matrix:
        os: [ubuntu-latest, windows-latest]
    steps:
      - run: make check $P tee out.txt
YML
case_ "a matrix with Windows legs only: left out" "" <<YML
jobs:
  a:
    runs-on: \${{ matrix.os }}
    strategy:
      matrix:
        os: [windows-latest, windows-2022]
    steps:
      - run: make check $P tee out.txt
YML
case_ "a pipe into tee in a comment of the script: left out" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          make check  # not make check $P tee out.txt
YML

case_ "a flow mapping step followed by a comment: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - {run: "make check $P tee out.txt"} # check
YML
case_ "set -o pipefail inside quotes does not count" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo "set -o pipefail"; make check $P tee out.txt
YML
case_ "a pipe inside quotes is not a pipe" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo "make check $P tee out.txt"
YML
case_ "a pipe inside a command substitution inside quotes: flagged" "5" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          x="\$(make list $P head -n 1)"
YML
case_ "defaults as a block with an inline run mapping: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    defaults:
      run: { shell: bash }
    steps:
      - run: make check $P tee out.txt
YML
case_ "defaults of the workflow written after jobs: fine" "" <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make check $P tee out.txt
defaults:
  run:
    shell: bash
YML
case_ "a Windows job with a step named Linux compatibility: still left out" "" <<YML
jobs:
  a:
    runs-on: windows-latest
    steps:
      - name: Linux compatibility
        run: make check $P tee out.txt
YML
case_ "runs-on as a list with Linux: flagged" "7" <<YML
jobs:
  a:
    runs-on:
      - self-hosted
      - linux
    steps:
      - run: make check $P tee out.txt
YML

# --scripts: a pipeline that ends in grep -q, grep -m or head, in a script that turns pipefail on
pipe() { # pipe <name> <flagged: yes|no> <line>
  local name=$1 want=$2 out rc
  printf 'set -o pipefail\n%s\n' "$3" >"$W/p.sh"
  out=$(python3 -I "$tool" --scripts "$W/p.sh" 2>&1); rc=$?
  if [ "$want" = yes ] && [ "$rc" = 1 ]; then echo "ok   $name"; elif [ "$want" = no ] && [ "$rc" = 0 ]; then echo "ok   $name"; else echo "FAIL $name: want $want, exit $rc: $out"; fails=$((fails + 1)); fi
}
pipe "scripts: | grep -q is reported" yes 'x=$(foo | grep -q bar)'  # precheck-ok
pipe "scripts: | grep -E -q is reported" yes 'foo | grep -E -q bar'  # precheck-ok
pipe "scripts: | grep -m1 is reported" yes 'foo | grep -m1 bar'  # precheck-ok
pipe "scripts: | head -n 1 is reported" yes 'foo | head -n 1'  # precheck-ok
pipe "scripts: | head at the end of a line is reported" yes 'foo | head'  # precheck-ok
pipe "scripts: a pipe inside a command substitution inside quotes is reported" yes 'x="$(generate | head -n 1)"'  # precheck-ok
pipe "scripts: nested quotes in a command substitution: reported" yes 'x="$(find "$d" -type f -name k | head -1)" y'  # precheck-ok
pipe "scripts: a line with precheck-ok is left out" no 'foo | grep -q bar # precheck-ok'  # precheck-ok
pipe "scripts: grep -q without a pipe passes" no 'grep -q bar file'  # precheck-ok
pipe "scripts: | grep -v passes" no 'foo | grep -v bar | sort'  # precheck-ok
pipe "scripts: a command that only starts with head passes" no 'foo | headline'  # precheck-ok
pipe "scripts: || is not a pipe" no 'check || head error.log'  # precheck-ok
pipe "scripts: text in quotes is not a pipe" no 'echo "example | head"'  # precheck-ok
pipe "scripts: a comment is left out" no '# foo | head -n 1'  # precheck-ok
pipe "scripts: a pipe after a quoted word is still a pipe" yes 'echo "$a" | head -1'  # precheck-ok
printf 'foo %s head -n 1\n' '|' >"$W/nopf.sh"
rc=0; python3 -I "$tool" --scripts "$W/nopf.sh" >/dev/null 2>&1 || rc=$?
[ "$rc" = 0 ] && echo "ok   scripts: a script without pipefail is left out (the status of a pipeline is its last command)" || { echo "FAIL scripts without pipefail: exit $rc"; fails=$((fails + 1)); }

# --since: only a step with an added line is reported (a git repository of its own)
G=$W/repo; mkdir -p "$G/.github/workflows" && cd "$G" || exit 1
git init -q . && git config user.email t@example.com && git config user.name t
cat >.github/workflows/w.yml <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - name: Old
        run: make old $P tee old.txt
YML
git add -A && git commit -qm base
base=$(git rev-parse HEAD)
cat >>.github/workflows/w.yml <<YML
      - name: New
        run: make new $P tee new.txt
YML
since_ "--since: only the step that is new is reported" "8" "$base" .github/workflows/w.yml
got=$(python3 -I "$tool" .github/workflows/w.yml | sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p' | tr '\n' ' ' | sed 's/ $//')
if [ "$got" = "6 8" ]; then echo "ok   without --since: every step is reported"; else echo "FAIL without --since: want '6 8', got '$got'"; fails=$((fails + 1)); fi
cat >.github/workflows/new.yml <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make n $P tee n.txt
YML
since_ "--since: a file git does not know is read whole" "5" "$base" .github/workflows/new.yml
# A step that was safe because of shell: bash and lost it: no added line holds the pipe, but the step is new in the report.
cat >.github/workflows/s.yml <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - name: Check
        shell: bash
        run: make check $P tee out.txt
YML
git add -A && git commit -qm second && base2=$(git rev-parse HEAD)
sed -i.bak '/shell: bash/d' .github/workflows/s.yml && rm -f .github/workflows/s.yml.bak
since_ "--since: removing shell: bash from a step is reported" "6" "$base2" .github/workflows/s.yml
since_ "--since: steps that were unsafe before and are unchanged are not reported" "" "$base2" .github/workflows/w.yml
rc=0; python3 -I "$tool" .github/workflows/s.yml >/dev/null 2>&1 || rc=$?
[ "$rc" = 1 ] && echo "ok   exit code 1 when a step is reported" || { echo "FAIL exit code $rc"; fails=$((fails + 1)); }
rc=0; python3 -I "$tool" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && echo "ok   no file: usage error (exit 2)" || { echo "FAIL no file exit code $rc"; fails=$((fails + 1)); }

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
