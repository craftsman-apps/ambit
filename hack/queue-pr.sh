#!/usr/bin/env bash
# Queue a pull request for the merge, and requeue it once when the queue run failed for a known infrastructure reason.
# Needs gh and jq. Run it after the coordinator accepted a head commit:
#
#   hack/queue-pr.sh NUMBER --head SHA [--timeout 3h] [--interval 60]
#
# It refuses to queue (exit 2, nothing is queued) when
#   - the head of the pull request is not SHA (--head is required: the commit that was accepted), or
#   - the pull request is not open, or is a draft, or
#   - its own checks are not all green (hack/wait-pr.sh NUMBER --checks says why: running, failed, none yet).
# Then it runs `gh pr merge NUMBER --merge --auto --match-head-commit SHA` and waits with hack/wait-pr.sh.
# When the pull request leaves the queue, it looks at the queue runs (event merge_group) of this pull request that started after
# the queue entry, takes the job that failed FIRST (of all those runs), and reads the first error line of its log (the first
# `##[error]` line; for a runner that was lost: the first annotation of the job). It requeues ONCE, and only when
#   - that line is one of the known infrastructure lines: the runner was lost (lost communication, shutdown signal), a Docker
#     429 (toomanyrequests), curl exit 56, connection reset by peer, etcdserver: request timed out (a line that starts with
#     FAIL, or that talks about what a test expected or asserted, never counts); and
#   - the log could be read (a failed read stops), and the head of the pull request is still SHA.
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

# The known infrastructure lines (extended regular expressions, matched without regard to case) in the first error line of the log.
infra='lost communication with the server|received a shutdown signal|toomanyrequests|429 Too Many Requests|curl: \(56\)|connection reset by peer|etcdserver: request timed out'

# current_head: "STATE DRAFT BASE SHA" of the pull request now
current_head() { gh pr view "$number" --json state,isDraft,baseRefName,headRefOid -q '[.state, (.isDraft | tostring), .baseRefName, .headRefOid] | join(" ")' 2>/dev/null; }

# refuse_unless_ready: exit 2 unless the pull request is open, not a draft, its head is the accepted one and its checks are green.
refuse_unless_ready() {
  local cur state draft sha line rc
  cur=$(current_head) || { echo "ERROR #$number: gh pr view failed" >&2; exit 1; }
  read -r state draft base sha <<<"$cur"
  [ "$state" = OPEN ] || { echo "REFUSED #$number: the pull request is $state, not open"; exit 2; }
  [ "$draft" = false ] || { echo "REFUSED #$number: the pull request is a draft"; exit 2; }
  [ "$sha" = "$head" ] || { echo "REFUSED #$number: the head is $sha, not the accepted $head"; exit 2; }
  line=$("$wait_script" "$number" --checks --timeout 1 --interval 1); rc=$?
  [ "$rc" = 0 ] || { echo "REFUSED #$number: the checks are not green: $line"; exit 2; }
}

# queued_since: when GitHub added the pull request to the queue the last time (the timeline's time, not this computer's clock)
queued_since() {
  gh api --paginate "repos/{owner}/{repo}/issues/$number/timeline" 2>/dev/null |
    jq -rs '[.[][] | select(.event == "added_to_merge_queue")] | last | .created_at // empty'
}

# first_error: sets err_job and err_line to the job that failed first in the queue runs of this pull request since it was queued,
# and the first error line of that job's log. Both are empty when nothing can be said (no run, no failed job, a log that cannot be read).
first_error() {
  local since runs run jobs job jid log line esc
  err_job=; err_line=
  since=$(queued_since) || return 0
  [ -n "$since" ] || return 0
  # Every queue run of this pull request created after the entry (the API's own date filter, all pages), and of each run the jobs of
  # ALL attempts (a rerun must not hide the failure of the first attempt).
  runs=$(gh api --paginate "repos/{owner}/{repo}/actions/runs?event=merge_group&per_page=100&created=%3E$since" \
    --jq ".workflow_runs[] | select(.head_branch | startswith(\"gh-readonly-queue/$base/pr-$number-\")) | .id" 2>/dev/null) || return 0
  jobs=
  for run in $runs; do
    jobs+=$(gh api --paginate "repos/{owner}/{repo}/actions/runs/$run/jobs?filter=all&per_page=100" \
      --jq '.jobs[] | select(.conclusion == "failure" or .conclusion == "timed_out") | {id, name, completed_at}' 2>/dev/null) || return 0
    jobs+=$'\n'
  done
  job=$(jq -sc 'sort_by([.completed_at, .id]) | first // empty' <<<"$jobs") || return 0
  [ -n "$job" ] || return 0
  jid=$(jq -r .id <<<"$job")
  esc=$(printf '\033')
  # The log of the job: the first ##[error] line, without the time stamp and the colour codes. A log that cannot be read stops here.
  # (--allow-escape-sequences is needed by newer gh versions, which refuse a log with colour codes without it; older ones do not know it)
  log=$(gh api --allow-escape-sequences "repos/{owner}/{repo}/actions/jobs/$jid/logs" 2>/dev/null) ||
    log=$(gh api "repos/{owner}/{repo}/actions/jobs/$jid/logs" 2>/dev/null) || return 0
  line=$(sed -e "s/${esc}\[[0-9;]*m//g" -e 's/^[0-9T:.Z-]* //' <<<"$log" | awk '/^##\[error\]/ { sub(/^##\[error\]/, ""); print; exit }')
  if [ -z "$line" ]; then # a lost runner leaves no log line: its message is the annotation of the job
    line=$(gh api "repos/{owner}/{repo}/check-runs/$jid/annotations" --jq '[.[] | select(.annotation_level == "failure")] | first | .message // empty' 2>/dev/null) || return 0
  fi
  err_job=$(jq -r .name <<<"$job"); err_line=${line%%$'\n'*}
}

queue() {
  local out
  # With the merge queue on, gh prints a note ("the merge strategy is set by the merge queue") and exits 0 once the pull request is queued.
  out=$(gh pr merge "$number" --merge --auto --match-head-commit "$head" 2>&1) || { echo "ERROR #$number: gh pr merge failed: $out"; exit 1; }
  echo "QUEUED #$number at $head"
}

base=main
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
  first_error
  if [ "$requeued" = true ]; then
    echo "STOPPED #$number: it left the queue again after the requeue${err_line:+; the first error: $err_job: $err_line}"; exit 4
  fi
  [ -n "$err_line" ] || { echo "NOT REQUEUED #$number: no error line found in the queue run"; exit 3; }
  echo "FIRST ERROR #$number: $err_job: $err_line"
  # A test result is not infrastructure, whatever words it contains: FAIL lines and lines that say what a test expected.
  if grep -qiE '^[[:space:]]*(--- )?FAIL|expected|assert|received HTTP' <<<"$err_line" || ! grep -qiE "$infra" <<<"$err_line"; then echo "NOT REQUEUED #$number: not a known infrastructure line"; exit 3; fi
  cur=$(current_head) || { echo "ERROR #$number: gh pr view failed"; exit 1; }
  [ "${cur##* }" = "$head" ] || { echo "NOT REQUEUED #$number: the head changed to ${cur##* }"; exit 3; }
  requeued=true
  echo "REQUEUE #$number once: an infrastructure line"
  refuse_unless_ready
  queue
done
