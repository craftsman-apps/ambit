#!/usr/bin/env bash
# Wait for a pull request and say, in one line, why the wait ended. Needs gh and jq.
#
#   hack/wait-pr.sh NUMBER [--timeout 3h] [--interval 60] [--checks]
#
# Default: wait until the pull request is merged. Use it after `gh pr merge --auto`.
# --checks: wait only until the pull request's own checks have all finished (green or failed). Green also needs the check
#   merge-gate of the workflow ci with conclusion SUCCESS: until that check exists and has finished, the wait goes on.
# The checks of the small manual run (workflow e2e-parts) do not count at all: it is not the pull request's CI. Read its result yourself.
# A cancelled "cli-unit macos, first try" does not count as failed when, in the same run, the second try and
# "cli-unit (macos-latest)" are green; while one of those two has not finished, it counts as not finished.
#
# Exit codes (the first event that happens ends the wait):
#   0 merged (with --checks: every check is green)   2 closed without a merge
#   3 removed from the merge queue (or never queued; seen on two polls in a row) 4 merge conflict
#   5 a check failed (the check name and run link are printed)
#   6 timeout                                        1 wrong usage or gh keeps failing
set -uo pipefail

usage() { echo "usage: $0 NUMBER [--timeout 3h] [--interval 60] [--checks]" >&2; exit 1; }
secs() { # 3h, 90m, 45s or plain seconds -> seconds
  case $1 in
    *h) echo $((10#${1%h} * 3600)) ;; *m) echo $((10#${1%m} * 60)) ;; *s) echo $((10#${1%s})) ;; *) echo $((10#$1)) ;;
  esac
}

[ $# -ge 1 ] || usage
number=$1; shift
timeout=3h; interval=60; checks_only=false
while [ $# -gt 0 ]; do
  case $1 in
    --timeout) timeout=${2:-}; shift 2 || usage ;;
    --interval) interval=${2:-}; shift 2 || usage ;;
    --checks) checks_only=true; shift ;;
    *) usage ;;
  esac
done
[[ $number =~ ^[0-9]+$ ]] || usage
num='^[0-9]+[hms]?$'
[[ $timeout =~ $num && $interval =~ $num ]] || usage
timeout_s=$(secs "$timeout"); interval_s=$(secs "$interval")

# Why the queue dropped the pull request: the last timeline event that says so (best effort).
removal_reason() {
  gh api --paginate "repos/{owner}/{repo}/issues/$number/timeline" 2>/dev/null |
    jq -rs '[.[][] | select(.event | test("removed_from_merge_queue|auto_merge_disabled|head_ref_force_pushed|head_ref_deleted"))]
            | last // empty | "\(.event)" + (if .reason then ": \(.reason)" else "" end)' 2>/dev/null
}

fields=state,mergedAt,mergeable,mergeStateStatus,autoMergeRequest,statusCheckRollup,url
# `gh pr view --json` has no merge queue field; GraphQL has. A queued pull request has autoMergeRequest null and a
# mergeQueueEntry (QUEUED, AWAITING_CHECKS, MERGEABLE, UNMERGEABLE or LOCKED); isInMergeQueue alone was false during
# a queue run (#726). An empty or failed answer is an error (return 1), never "not queued".
in_queue() {
  local out
  out=$(gh api graphql -F owner='{owner}' -F repo='{repo}' -F number="$number" -f query='
    query($owner: String!, $repo: String!, $number: Int!) {
      repository(owner: $owner, name: $repo) { pullRequest(number: $number) { isInMergeQueue mergeQueueEntry { position state } } } }' \
    --jq '.data.repository.pullRequest | if . == null then empty else ((.mergeQueueEntry != null) or (.isInMergeQueue == true)) end' 2>/dev/null) || return 1
  [ "$out" = true ] || [ "$out" = false ] || return 1
  echo "$out"
}
errfile=$(mktemp) || { echo "ERROR: mktemp failed"; exit 1; }; trap 'rm -f "$errfile"' EXIT
start=$SECONDS; errors=0; qerrors=0; unqueued=0; note=
while :; do
  # gh prints hints (a new release, a login notice) on stderr: keep stderr out of the JSON that jq reads.
  if ! pr=$(gh pr view "$number" --json "$fields" 2>"$errfile") || ! jq -e . >/dev/null 2>&1 <<<"$pr"; then
    errors=$((errors + 1)); unqueued=0
    [ "$errors" -lt 5 ] || { echo "ERROR #$number: gh failed 5 times in a row: $(cat "$errfile") $pr"; exit 1; }
  else
    errors=0
    # The rollup keeps the jobs of old runs (a run cancelled by a newer push, or by "ready for review"): of each
    # workflow only the newest run counts (the run id is in the job link).
    pr=$(jq 'def run: ((.detailsUrl // "") | capture("/runs/(?<id>[0-9]+)").id | tonumber? ) // 0;
        .statusCheckRollup |= (map(select(.workflowName != "e2e-parts")) | (map({w: (.workflowName // ""), r: run}) | group_by(.w)
          | map({key: .[0].w, value: (map(.r) | max)}) | from_entries) as $newest
          | map(select(run == $newest[.workflowName // ""])))
        # No macOS runner: the first try is cancelled and the second try replaces it. Judge the first try by the second one
        # and by cli-unit (macos-latest) of the same run.
        | .statusCheckRollup |= (. as $all | map(
            if .workflowName == "ci" and .name == "cli-unit macos, first try" and .conclusion == "CANCELLED" then
              run as $r
              | [("cli-unit macos, second try", "cli-unit (macos-latest)") as $n
                 | first($all[] | select(.workflowName == "ci" and .name == $n and run == $r)) // {}] as $next
              | if all($next[]; .conclusion == "SUCCESS") then .conclusion = "SUCCESS"
                elif all($next[]; .conclusion == "SUCCESS" or .status != "COMPLETED") then .status = "WAITING" | .conclusion = ""
                else . end
            else . end))' <<<"$pr")
    state=$(jq -r .state <<<"$pr")
    if [ "$state" = MERGED ] || [ "$(jq -r '.mergedAt // ""' <<<"$pr")" != "" ]; then
      [ "$checks_only" = true ] || { echo "MERGED #$number"; exit 0; }
    fi
    [ "$state" != CLOSED ] || { echo "CLOSED #$number without a merge"; exit 2; }

    # A failed check: ended with failure, timeout, cancel or startup failure (check run), or failure or error (status).
    failed=$(jq -r '[.statusCheckRollup[]? | select((.conclusion // "") as $c | (.state // "") as $s
        | ($c | IN("FAILURE","TIMED_OUT","CANCELLED","STARTUP_FAILURE","ACTION_REQUIRED","STALE")) or ($s | IN("FAILURE","ERROR")))]
        | first // empty | "\(.name // .context)" + (if .workflowName then " (\(.workflowName))" else "" end)
        + " " + (.detailsUrl // .targetUrl // "no link")' <<<"$pr")
    if [ -n "$failed" ]; then echo "CHECK FAILED #$number: $failed"; exit 5; fi

    if [ "$checks_only" = true ]; then
      pending=$(jq '[.statusCheckRollup[]? | select((.status // "COMPLETED") != "COMPLETED" or ((.state // "") | IN("PENDING","EXPECTED")))] | length' <<<"$pr")
      total=$(jq '.statusCheckRollup | length' <<<"$pr")
      # merge-gate proves the whole ci run. It is created last, so a list without it is not a finished one.
      gate=$(jq -r '[.statusCheckRollup[]? | select(.workflowName == "ci" and .name == "merge-gate")]
        | if length == 0 then "missing" elif any(.[]; .status != "COMPLETED") then "running"
          else (map(.conclusion | select(. != "SUCCESS")) | first) // "SUCCESS" end' <<<"$pr")
      note=
      case $gate in
        missing) note=": merge-gate is missing" ;;
        running) ;;
        SUCCESS) if [ "$pending" = 0 ]; then echo "CHECKS GREEN #$number ($total checks)"; exit 0; fi ;;
        *) echo "CHECK FAILED #$number: merge-gate (ci) is $gate"; exit 5 ;;
      esac
    else
      if [ "$(jq -r '.mergeable' <<<"$pr")" = CONFLICTING ] || [ "$(jq -r '.mergeStateStatus' <<<"$pr")" = DIRTY ]; then
        echo "CONFLICT #$number: the branch conflicts with its base; update from main and resolve"; exit 4
      fi
      # The queue is asked only when there is no auto-merge request. A failed answer is an error and ends the "not
      # queued" streak; it does not hide the pull request's own state above.
      if [ "$(jq -r '.autoMergeRequest != null' <<<"$pr")" = true ]; then
        unqueued=0
      elif ! queued=$(in_queue); then
        qerrors=$((qerrors + 1)); unqueued=0
        [ "$qerrors" -lt 5 ] || { echo "ERROR #$number: the merge queue answer failed 5 times in a row"; exit 1; }
      elif qerrors=0; [ "$queued" = true ]; then
        unqueued=0
      else
        # Two polls in a row: the hand-over from the auto-merge request to the queue entry is not one atomic step.
        unqueued=$((unqueued + 1))
        if [ "$unqueued" -ge 2 ]; then
          reason=$(removal_reason)
          echo "REMOVED FROM QUEUE #$number: no auto-merge request and not in the queue (${reason:-reason not found in the timeline})"; exit 3
        fi
      fi
    fi
  fi
  left=$((timeout_s - (SECONDS - start)))
  [ "$left" -gt 0 ] || { echo "TIMEOUT #$number after $timeout$note"; exit 6; }
  sleep $((interval_s < left ? interval_s : left))
done
