#!/usr/bin/env bash
# Queue a pull request for the merge, and requeue it once when the queue run failed for a known infrastructure reason.
# Needs gh and jq. Run it after the coordinator accepted a head commit:
#
#   hack/queue-pr.sh NUMBER --head SHA [--timeout 3h] [--interval 60]
#
# It refuses to queue (exit 2, nothing is queued) when
#   - the head of the pull request is not SHA (--head is required: the commit that was accepted), or
#   - the pull request is not open, or
#   - its own checks are not all green (hack/wait-pr.sh NUMBER --checks says why: running, failed, none yet).
# Then it runs `gh pr merge NUMBER --merge --auto --match-head-commit SHA` and waits with hack/wait-pr.sh.
# When the pull request leaves the queue, it reads the log of the first failed job of the queue run and takes the first error
# line of it (the first `##[error]` line; for a runner that was lost: the first annotation). It requeues ONCE, and only when
#   - that line is one of the known infrastructure lines: the runner was lost (lost communication, shutdown signal), a Docker
#     429 (toomanyrequests), curl exit 56, connection reset, etcdserver: request timed out; and
#   - the head of the pull request is still SHA.
# Any other failure prints the first error line and stops (exit 3). A second failure, whatever it is, stops (exit 4).
#
# Exit codes: 0 merged   1 wrong usage or gh failed   2 refused, nothing queued
#             3 left the queue and was not requeued (the first error line is printed)
#             4 left the queue again after the requeue   5 the wait ended for another reason (closed, conflict, timeout)
# Environment (tests only): QUEUE_PR_WAIT is the wait script (default: hack/wait-pr.sh next to this file).
set -uo pipefail

usage() { echo "usage: $0 NUMBER --head SHA [--timeout 3h] [--interval 60]" >&2; exit 1; }
[ $# -ge 1 ] || usage
number=$1; shift
head=; timeout=3h; interval=60
while [ $# -gt 0 ]; do
  case $1 in
    --head) head=${2:-}; shift 2 || usage ;;
    --timeout) timeout=${2:-}; shift 2 || usage ;;
    --interval) interval=${2:-}; shift 2 || usage ;;
    *) usage ;;
  esac
done
[[ $number =~ ^[0-9]+$ ]] || usage
[[ $head =~ ^[0-9a-f]{40}$ ]] || { echo "ERROR: --head must be the full 40-character commit the coordinator accepted" >&2; usage; }
wait_script=${QUEUE_PR_WAIT:-$(dirname "$0")/wait-pr.sh}

# The known infrastructure lines (extended regular expressions, matched without regard to case).
infra='lost communication with the server|received a shutdown signal|runner .*(lost|shut down)|toomanyrequests|429 Too Many Requests|curl: \(56\)|curl 56|exit code 56|connection reset|etcdserver: request timed out'

current_head() { gh pr view "$number" --json headRefOid,state -q '.state + " " + .headRefOid' 2>/dev/null; }

# refuse_unless_ready: exit 2 unless the head is the accepted one and the checks are green.
refuse_unless_ready() {
  local cur state sha line
  cur=$(current_head) || { echo "ERROR #$number: gh pr view failed" >&2; exit 1; }
  state=${cur%% *}; sha=${cur#* }
  [ "$state" = OPEN ] || { echo "REFUSED #$number: the pull request is $state, not open"; exit 2; }
  [ "$sha" = "$head" ] || { echo "REFUSED #$number: the head is $sha, not the accepted $head"; exit 2; }
  line=$("$wait_script" "$number" --checks --timeout 1 --interval 1); rc=$?
  [ "$rc" = 0 ] || { echo "REFUSED #$number: the checks are not green: $line"; exit 2; }
}

# first_error_line: the first error line of the first failed job of the newest queue run of the pull request ("" when none is found).
first_error_line() {
  local run job jid line
  run=$(gh run list --event merge_group --limit 50 --json databaseId,headBranch,createdAt 2>/dev/null |
    jq -r --arg p "gh-readonly-queue/main/pr-$number-" '[.[] | select(.headBranch | startswith($p))] | sort_by(.createdAt) | last | .databaseId // empty') || return 0
  [ -n "$run" ] || return 0
  job=$(gh run view "$run" --json jobs 2>/dev/null |
    jq -c '[.jobs[] | select(.conclusion == "failure" or .conclusion == "timed_out")] | sort_by(.completedAt) | first // empty') || return 0
  [ -n "$job" ] || return 0
  jid=$(jq -r .databaseId <<<"$job")
  # The log of the job: the first ##[error] line, without the time stamp and the colour codes.
  line=$(gh api --allow-escape-sequences "repos/{owner}/{repo}/actions/jobs/$jid/logs" 2>/dev/null |
    sed -e 's/\x1b\[[0-9;]*m//g' -e 's/^[0-9T:.Z-]* //' | awk '/^##\[error\]/ { sub(/^##\[error\]/, ""); print; exit }')
  if [ -z "$line" ]; then # a lost runner leaves no log line: its message is the annotation of the job
    line=$(gh api "repos/{owner}/{repo}/check-runs/$jid/annotations" --jq '[.[] | select(.annotation_level == "failure")] | first | .message // empty' 2>/dev/null)
  fi
  [ -z "$line" ] || echo "$(jq -r .name <<<"$job"): ${line%%$'\n'*}"
}

queue() {
  local out
  # With the merge queue on, gh prints a note ("the merge strategy is set by the merge queue") and exits 0 once the pull request is queued.
  out=$(gh pr merge "$number" --merge --auto --match-head-commit "$head" 2>&1) || { echo "ERROR #$number: gh pr merge failed: $out"; exit 1; }
  echo "QUEUED #$number at $head"
}

refuse_unless_ready
queue
requeued=false
while :; do
  line=$("$wait_script" "$number" --timeout "$timeout" --interval "$interval"); rc=$?
  echo "$line"
  case $rc in
    0) exit 0 ;;
    3) ;; # left the queue: see why below
    *) exit 5 ;;
  esac
  err=$(first_error_line)
  [ -n "$err" ] || { echo "NOT REQUEUED #$number: no error line found in the queue run"; exit 3; }
  echo "FIRST ERROR #$number: $err"
  if [ "$requeued" = true ]; then echo "STOPPED #$number: it left the queue again after the requeue"; exit 4; fi
  if ! grep -qiE "$infra" <<<"$err"; then echo "NOT REQUEUED #$number: not a known infrastructure line"; exit 3; fi
  cur=$(current_head) || { echo "ERROR #$number: gh pr view failed"; exit 1; }
  [ "${cur#* }" = "$head" ] || { echo "NOT REQUEUED #$number: the head changed to ${cur#* }"; exit 3; }
  requeued=true
  echo "REQUEUE #$number once: an infrastructure line"
  refuse_unless_ready
  queue
done
