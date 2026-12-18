#!/usr/bin/env bash
# Tests for workflow-pipes.py: a run step that pipes into tee, grep or head needs `shell: bash` or `set -o pipefail`.
set -uo pipefail
cd "$(dirname "$0")"
tool=$PWD/workflow-pipes.py
fails=0
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
P='|'  # so that this file does not hold the text it tests for

# case <name> <flagged lines, space separated; empty = none>  (the workflow is on standard input)
case_() {
  local name=$1 want=$2 got
  cat >"$W/w.yml"
  got=$(python3 -I "$tool" "$W/w.yml" | sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p' | tr '\n' ' ' | sed 's/ $//')
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want lines '$want', got '$got'"; fails=$((fails + 1)); fi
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
got=$(python3 -I "$tool" --since "$base" .github/workflows/w.yml | sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p' | tr '\n' ' ' | sed 's/ $//')
if [ "$got" = "8" ]; then echo "ok   --since: only the step with an added line is reported"; else echo "FAIL --since: want '8', got '$got'"; fails=$((fails + 1)); fi
got=$(python3 -I "$tool" .github/workflows/w.yml | sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p' | tr '\n' ' ' | sed 's/ $//')
if [ "$got" = "6 8" ]; then echo "ok   without --since: every step is reported"; else echo "FAIL without --since: want '6 8', got '$got'"; fails=$((fails + 1)); fi
cat >.github/workflows/new.yml <<YML
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: make n $P tee n.txt
YML
got=$(python3 -I "$tool" --since "$base" .github/workflows/new.yml | sed -n 's/^[^:]*:\([0-9]*\):.*/\1/p')
if [ "$got" = "5" ]; then echo "ok   --since: a file git does not know is read whole"; else echo "FAIL --since new file: want '5', got '$got'"; fails=$((fails + 1)); fi

rc=0; python3 -I "$tool" "$W/w.yml" >/dev/null 2>&1 || rc=$?
[ "$rc" = 1 ] && echo "ok   exit code 1 when a step is reported" || { echo "FAIL exit code $rc"; fails=$((fails + 1)); }
rc=0; python3 -I "$tool" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && echo "ok   no file: usage error (exit 2)" || { echo "FAIL no file exit code $rc"; fails=$((fails + 1)); }

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
