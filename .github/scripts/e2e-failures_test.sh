#!/usr/bin/env bash
# Tests for e2e-failures.sh with a fake `gh` that prints canned JSON and logs, and for the E2E-FAIL line of test/lib.sh.
set -uo pipefail
cd "$(dirname "$0")"
export AMBIT_ALLOW_DEFAULT_PORT=1  # this test sources test/lib.sh only for fail(); it makes no cluster call
fails=0
ok() { # ok <name> <condition result: 0 is good>
  if [ "$2" = 0 ]; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi
}
bin=$(mktemp -d); trap 'rm -rf "$bin"' EXIT
cat >"$bin/gh" <<'GH'
#!/usr/bin/env bash
args="$*"
case $args in
  "run list"*) echo '[{"databaseId":1,"event":"merge_group","headBranch":"gh-readonly-queue/main/pr-1","conclusion":"failure"},
    {"databaseId":2,"event":"merge_group","headBranch":"x","conclusion":"failure"},
    {"databaseId":3,"event":"merge_group","headBranch":"x","conclusion":"success"},
    {"databaseId":4,"event":"pull_request","headBranch":"x","conclusion":"failure"},
    {"databaseId":5,"event":"push","headBranch":"main","conclusion":"failure"},
    {"databaseId":6,"event":"merge_group","headBranch":"x","conclusion":"success"}]' ;;
  "api repos/o/r/actions/runs/1/jobs"*) echo '{"jobs":[
    {"id":11,"name":"e2e (g2)","conclusion":"failure","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:15:00Z","steps":[{"name":"Acceptance tests (part g2)","conclusion":"failure"}]},
    {"id":12,"name":"e2e (a)","conclusion":"success","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:10:00Z","steps":[]},
    {"id":13,"name":"merge-gate","conclusion":"failure","started_at":"2026-11-30T00:20:00Z","completed_at":"2026-11-30T00:21:00Z","steps":[{"name":"Gate","conclusion":"failure"}]}]}' ;;
  "api repos/o/r/actions/runs/2/jobs"*) echo '{"jobs":[
    {"id":21,"name":"e2e (g2)","conclusion":"failure","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:15:00Z","steps":[]},
    {"id":22,"name":"build","conclusion":"failure","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:05:00Z","steps":[{"name":"Go tests","conclusion":"failure"}]}]}' ;;
  "api repos/o/r/actions/runs/3/jobs"*) echo '{"jobs":[{"id":31,"name":"e2e (a)","conclusion":"success","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:12:00Z","steps":[]}]}' ;;
  "api repos/o/r/actions/runs/6/jobs"*) echo '{"jobs":[{"id":61,"name":"e2e (a)","conclusion":"success","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:10:00Z","steps":[]}]}' ;;
  "api repos/o/r/actions/runs/5/jobs"*) echo '{"jobs":[{"id":51,"name":"e2e (c)","conclusion":"failure","started_at":"2026-11-30T00:00:00Z","completed_at":"2026-11-30T00:15:00Z","steps":[{"name":"Acceptance tests (part c)","conclusion":"failure"}]}]}' ;;
  # the log of job 11: the line is printed twice (stdout and stderr), a later line names another check
  "api repos/o/r/actions/jobs/11/logs") printf '%s\n' '2026-11-30T00:10:00.1Z FAIL 15 the key rotation' '2026-11-30T00:10:00.2Z E2E-FAIL step=oauth check=rotate:J2' '2026-11-30T00:10:00.3Z E2E-FAIL step=oauth check=rotate:J2' '2026-11-30T00:10:01.0Z E2E-FAIL step=oauth check=15' ;;
  # job 21: the kind cluster did not start, no E2E-FAIL line and no FAIL line
  "api repos/o/r/actions/jobs/21/logs") echo '2026-11-30T00:01:00.0Z kind: error' ;;
  # job 51: an old log with a FAIL line only
  "api repos/o/r/actions/jobs/51/logs") printf '%s\n' '2026-11-30T00:10:00.1Z PASS 3 x' '2026-11-30T00:10:00.2Z FAIL 13 the offboarding broke: x' ;;
  "api graphql"*) echo '{"data":{"repository":{"pullRequests":{"nodes":[
    {"mergedAt":"2026-11-30T01:00:00Z","timelineItems":{"nodes":[{"createdAt":"2026-11-30T00:30:00Z"}]}},
    {"mergedAt":"2026-11-30T02:00:00Z","timelineItems":{"nodes":[{"createdAt":"2026-11-30T01:00:00Z"}]}},
    {"mergedAt":"2026-11-30T03:00:00Z","timelineItems":{"nodes":[{"createdAt":"2026-11-30T02:50:00Z"}]}},
    {"mergedAt":"2026-11-30T04:00:00Z","timelineItems":{"nodes":[]}}]}}}}' ;;
  *) echo "fake gh: unexpected: $args" >&2; exit 1 ;;
esac
GH
chmod +x "$bin/gh"
out=$(GITHUB_REPOSITORY=o/r PATH="$bin:$PATH" ./e2e-failures.sh 10 2>&1)
has() { grep -Eq "$1" <<<"$out"; }
has '^Runs looked at: 5 .*3 failed'; ok "counts the runs: merge queue and main only, no pull request run" $?
has 'rotate:J2 +1 +1 |oauth +rotate:J2'; ok "an e2e job is counted by the first E2E-FAIL line, once, not by the later 15" $?
! has 'oauth +15 '; ok "the later E2E-FAIL line of the same job is not a second failure" $?
has '\(part_g2\) +kind: error|\(part_g2\) +Acceptance_tests|\(part_g2\) +-'; ok "a job without any line shows its failed step or -" $?
has '\(part_c\) +13 '; ok "an old log is counted by its first FAIL line, as the part" $?
has 'build +Go_tests'; ok "another failed job is counted by its name and failed step" $?
! has 'merge-gate'; ok "merge-gate is not a row" $?
has 'e2e \(a\) +2 +11 +12'; ok "part times: the median of 10 and 12 minutes is 11; the job of a failed run is not counted" $?
has 'median 30 min, longest 60 min'; ok "the queue: 30, 60 and 10 minutes; a pull request that never queued is left out" $?
out2=$(GITHUB_REPOSITORY=o/r PATH="$bin:$PATH" ./e2e-failures.sh 2 2>&1); grep -q 'median 35 min, longest 60 min' <<<"$out2"; ok "N=2 takes the last two merged (60 and 10 minutes): median 35" $?
GITHUB_REPOSITORY=o/r PATH="$bin:$PATH" ./e2e-failures.sh 0 >/dev/null 2>&1; [ $? -ne 0 ]; ok "N=0 is refused" $?
# the E2E-FAIL line of test/lib.sh
t=$(mktemp -d); trap 'rm -rf "$bin" "$t"' EXIT
lib=$(cd ../../test && pwd)/lib.sh
run() { printf '#!/usr/bin/env bash\nset -euo pipefail\nsource %s\n%s\n' "$lib" "$1" > "$t/stepdemo.sh"; bash "$t/stepdemo.sh" 2>/dev/null </dev/null; }
r=$(run 'fail "12 the sign-in broke: x"'); grep -qx 'E2E-FAIL step=demo check=12' <<<"$r"; ok "fail() prints the step and the first word of the message" $?
r=$(run 'fail "ratelimit: did not load"'); grep -qx 'E2E-FAIL step=demo check=ratelimit' <<<"$r"; ok "a name ends at the colon" $?
r=$(run 'false'); grep -qx 'E2E-FAIL step=demo check=stopped' <<<"$r"; ok "a command that fails under set -e is check=stopped" $?
r=$(run 'done_step demo'); ! grep -q 'E2E-FAIL' <<<"$r"; ok "a step that passes prints no E2E-FAIL line" $?
[ "$fails" -eq 0 ] || { echo "$out"; echo "$fails failed"; exit 1; }
echo "all passed"
