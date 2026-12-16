#!/usr/bin/env bash
# Tests for ci-failures.sh with a fake `gh` that prints recorded JSON (no network). The clock is 2026-12-16 12:00 UTC.
set -uo pipefail
cd "$(dirname "$0")" || exit 1
fails=0
bin=$(mktemp -d) || exit 1; trap 'rm -rf "$bin"' EXIT
cat >"$bin/gh" <<'GH'
#!/usr/bin/env bash
case "$*" in
  "run list"*)
    echo '[
      {"databaseId":101,"status":"completed","conclusion":"failure","createdAt":"2026-12-15T06:24:58Z"},
      {"databaseId":102,"status":"completed","conclusion":"failure","createdAt":"2026-12-14T15:29:35Z"},
      {"databaseId":103,"status":"completed","conclusion":"success","createdAt":"2026-12-14T07:54:49Z"},
      {"databaseId":104,"status":"completed","conclusion":"cancelled","createdAt":"2026-12-13T11:00:00Z"},
      {"databaseId":105,"status":"completed","conclusion":"failure","createdAt":"2026-12-01T00:00:00Z"},
      {"databaseId":106,"status":"in_progress","conclusion":null,"createdAt":"2026-12-16T11:00:00Z"}]' ;;
  # run 101: e2e (a) failed in step 1, the macOS job never got a runner, merge-gate failed because of both
  "api repos/o/r/actions/runs/101/jobs"*) echo '{"jobs":[
    {"name":"e2e (a)","conclusion":"failure","steps":[{"name":"Set up job","conclusion":"success"},{"name":"Acceptance tests (part a)","conclusion":"failure"},{"name":"Diagnostics on failure","conclusion":"success"}]},
    {"name":"cli-unit (macos-latest)","conclusion":"cancelled","steps":[]},
    {"name":"e2e (d)","conclusion":"success","steps":[{"name":"Acceptance tests (part d)","conclusion":"success"},{"name":"Flaky retry (a step of this part passed only on its second run; the job summary names it)","conclusion":"success"}]},
    {"name":"merge-gate","conclusion":"failure","steps":[{"name":"Every job that must run ran and passed","conclusion":"failure"}]}]}' ;;
  # run 102: e2e (a) failed in the same step again, image failed in its build step, e2e (c) was cancelled while it ran
  "api repos/o/r/actions/runs/102/jobs"*) echo '{"jobs":[
    {"name":"e2e (a)","conclusion":"failure","steps":[{"name":"Acceptance tests (part a)","conclusion":"failure"}]},
    {"name":"image","conclusion":"failure","steps":[{"name":"Build the Ambit image for the e2e and cli jobs","conclusion":"failure"}]},
    {"name":"e2e (c)","conclusion":"cancelled","steps":[{"name":"Set up job","conclusion":"success"},{"name":"Acceptance tests (part c)","conclusion":"cancelled"},{"name":"Post job","conclusion":"skipped"}]},
    {"name":"merge-gate","conclusion":"failure","steps":[]}]}' ;;
  # run 103: passed, one flaky retry in e2e (d), and a step named Flaky retry that did not run (skipped) in e2e (a)
  "api repos/o/r/actions/runs/103/jobs"*) echo '{"jobs":[
    {"name":"e2e (d)","conclusion":"success","steps":[{"name":"Flaky retry (a step of this part passed only on its second run; the job summary names it)","conclusion":"success"}]},
    {"name":"e2e (a)","conclusion":"success","steps":[{"name":"Flaky retry (a step of this part passed only on its second run; the job summary names it)","conclusion":"skipped"}]}]}' ;;
  # run 104: the macOS job never got a runner; e2e (b) had a recovered step and then failed on another one
  "api repos/o/r/actions/runs/104/jobs"*) echo '{"jobs":[{"name":"cli-unit (macos-latest)","conclusion":"cancelled","steps":[]},
    {"name":"e2e (b)","conclusion":"failure","steps":[{"name":"Acceptance tests (part b)","conclusion":"failure"},{"name":"Flaky retry (a step of this part passed only on its second run; the job summary names it)","conclusion":"success"}]}]}' ;;
  *) echo "unexpected gh call: $*" >&2; exit 1 ;;
esac
GH
chmod +x "$bin/gh"
export GITHUB_REPOSITORY=o/r CI_FAILURES_NOW=1797422400   # 2026-12-16T12:00:00Z

out=$(PATH="$bin:$PATH" ./ci-failures.sh --days 7 2>&1); rc=$?
has() { # has <name> <regex on one line>
  if grep -Eq -- "$2" <<<"$out"; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi
}
lacks() {
  if grep -Eq -- "$2" <<<"$out"; then echo "FAIL $1"; fails=$((fails + 1)); else echo "ok   $1"; fi
}
[ "$rc" = 0 ] && echo "ok   exit 0" || { echo "FAIL exit $rc: $out"; fails=$((fails + 1)); }
has "runs: 4 in 7 days, 1 passed, 2 failed, 1 cancelled" 'last 7 days: 4 \(1 passed, 2 failed, 1 cancelled\)'
has "the same step failed in two runs" '^2 +2 +e2e \(a\) +Acceptance tests \(part a\) +102$'
has "image failed once, in its build step" '^1 +1 +image +Build the Ambit image for the e2e and cli jobs +102$'
lacks "merge-gate is left out" '^[0-9]+ +[0-9]+ +merge-gate'
lacks "a cancelled job is not a failed job" '^[0-9]+ +[0-9]+ +e2e \(c\) +Acceptance tests'
has "a job that never started a step: no runner, two runs" '^2 +2 +cli-unit \(macos-latest\) +no runner +104$'
has "a job cancelled while it ran" '^1 +1 +e2e \(c\) +while it ran +102$'
has "flaky retries: e2e (d) in two runs" '^2 +2 +e2e \(d\) +103$'
has "a recovered step counts although the job failed later on another step" '^1 +1 +e2e \(b\) +104$'
has "and that job is a failure too" '^1 +1 +e2e \(b\) +Acceptance tests \(part b\) +104$'
lacks "a skipped Flaky retry step is not a retry" 'e2e \(a\) +10[0-9]$'
lacks "the run before the window is not counted" '105'
lacks "a run that is still going is not counted" '106'

# --days 20 takes the run of 2026-12-01 too (it has no recorded jobs: the fake gh refuses an unknown call)
out=$(PATH="$bin:$PATH" ./ci-failures.sh --days 20 2>&1); rc=$?
[ "$rc" != 0 ] && echo "ok   --days 20 asks for the jobs of run 105" || { echo "FAIL --days 20 did not look at run 105"; fails=$((fails + 1)); }

# usage errors
for bad in "--days" "--days 0" "--days x" "--days 91" "--bogus"; do
  # shellcheck disable=SC2086
  PATH="$bin:$PATH" ./ci-failures.sh $bad >/dev/null 2>&1; rc=$?
  [ "$rc" = 1 ] && echo "ok   usage: $bad" || { echo "FAIL usage: $bad gave $rc"; fails=$((fails + 1)); }
done

# no failures at all: the tables say none
cat >"$bin/gh" <<'GH'
#!/usr/bin/env bash
case "$*" in
  "run list"*) echo '[{"databaseId":1,"status":"completed","conclusion":"success","createdAt":"2026-12-16T01:00:00Z"}]' ;;
  *) echo '{"jobs":[{"name":"build","conclusion":"success","steps":[{"name":"Go tests","conclusion":"success"}]}]}' ;;
esac
GH
out=$(PATH="$bin:$PATH" ./ci-failures.sh 2>&1)
[ "$(grep -c '^none$' <<<"$out")" = 3 ] && echo "ok   a week without a failure: three tables say none" || { echo "FAIL none: $out"; fails=$((fails + 1)); }
has "a week without a failure: 1 run, 1 passed" 'last 7 days: 1 \(1 passed, 0 failed, 0 cancelled\)'

[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
