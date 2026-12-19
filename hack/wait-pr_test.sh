#!/usr/bin/env bash
# Tests for wait-pr.sh with a fake `gh` that prints canned JSON (the case is in $CASE).
set -uo pipefail
cd "$(dirname "$0")"
fails=0
bin=$(mktemp -d); trap 'rm -rf "$bin"' EXIT
export COUNT=$bin/count
cat >"$bin/gh" <<'GH'
#!/usr/bin/env bash
if [ "$1" = api ] && [ "$2" = graphql ]; then
  n=$(cat "$COUNT" 2>/dev/null || echo 0)   # polls so far: gh pr view runs first in each poll
  # The answer GitHub gives, through the script's own --jq filter. The query must ask for mergeQueueEntry.
  case " $* " in *mergeQueueEntry*) ;; *) exit 1 ;; esac
  filter=; prev=; for a in "$@"; do [ "$prev" = --jq ] && filter=$a; prev=$a; done
  in_queue='{"data":{"repository":{"pullRequest":{"isInMergeQueue":false,"mergeQueueEntry":{"position":1,"state":"AWAITING_CHECKS"}}}}}'
  not_queued='{"data":{"repository":{"pullRequest":{"isInMergeQueue":false,"mergeQueueEntry":null}}}}'
  case $CASE in
    error|mergedqerr) exit 1 ;;
    removed|conflict|norequest) answer=$not_queued ;;
    # the first answer is empty or an error, the next ones are fine
    emptyonce) [ "$n" = 1 ] && exit 0; answer=$in_queue ;;
    erroronce) [ "$n" = 1 ] && exit 1; answer=$in_queue ;;
    emptyalways) exit 0 ;;
    # the PR is not queued for one poll only (hand-over from auto-merge to the queue entry)
    blip) [ "$n" = 1 ] && answer=$not_queued || answer=$in_queue ;;
    # not queued, an error, not queued: not two answers in a row
    gap) case $n in 1|3) answer=$not_queued ;; 2) exit 1 ;; *) answer=$in_queue ;; esac ;;
    *) answer=$in_queue ;; # queued, stale and the rest
  esac
  jq -r "$filter" <<<"$answer"
  exit 0
fi
if [ "$1" = api ]; then
  if [ "$CASE" = stale ]; then # an old removal, then a newer queue entry
    echo '[{"event":"removed_from_merge_queue","reason":"FAILED_CHECKS"},{"event":"added_to_merge_queue"}]'
  else
    echo '[{"event":"removed_from_merge_queue","reason":"FAILED_CHECKS"}]'
  fi
  exit 0
fi
n=$(( $(cat "$COUNT" 2>/dev/null || echo 0) + 1 )); echo $n >"$COUNT"
case $CASE in queued|stale|emptyonce|erroronce|blip|gap)
  if [ "$n" -ge 4 ]; then echo '{"state":"MERGED","mergedAt":"2026-12-08T00:00:00Z","statusCheckRollup":[]}'; exit 0; fi
  echo '{"state":"OPEN","mergedAt":null,"autoMergeRequest":null,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","statusCheckRollup":[]}'; exit 0 ;;
esac
q='"autoMergeRequest":null,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN"'
run='{"name":"e2e (f)","workflowName":"ci","status":"COMPLETED","conclusion":"%s","detailsUrl":"https://github.com/o/r/actions/runs/1"}'
case $CASE in
  merged|mergedqerr) echo '{"state":"MERGED","mergedAt":"2026-11-26T00:00:00Z","statusCheckRollup":[]}' ;;
  closed) echo '{"state":"CLOSED","mergedAt":null,"statusCheckRollup":[]}' ;;
  removed|norequest|emptyalways) echo '{"state":"OPEN","mergedAt":null,"autoMergeRequest":null,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","statusCheckRollup":[]}' ;;
  conflict) echo '{"state":"OPEN","mergedAt":null,"autoMergeRequest":{},"mergeable":"CONFLICTING","mergeStateStatus":"DIRTY","statusCheckRollup":[]}' ;;
  failed) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[$(printf "$run" FAILURE)]}" ;;
  pending) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[{\"name\":\"build\",\"status\":\"IN_PROGRESS\",\"conclusion\":\"\"}]}" ;;
  action_required) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[$(printf "$run" ACTION_REQUIRED)]}" ;;
  expected) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[{\"context\":\"ci\",\"state\":\"EXPECTED\"}]}" ;;
  superseded) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[{\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/1/job/9\"},{\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/2/job/9\"}]}" ;;
  # PR 1144: the first run of the head (3 s before the second) was cancelled when the PR was marked ready; the second run is green. The
  # cancelled run has a job (cli-unit) that the second run does not have, and the other workflow (CodeQL) has its own single run.
  cancelled_then_green) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[
      {\"name\":\"changes\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/155637423841\"},
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/155637424002\"},
      {\"name\":\"cli-unit\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/155637407550\"},
      {\"name\":\"changes\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/155637380307\"},
      {\"name\":\"analyze (go)\",\"workflowName\":\"CodeQL\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120100/job/155637400000\"}]}" ;;
  # the newest run is the cancelled one (an older run of the same head was green): that is a failure, the old green run does not count
  newest_cancelled) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/1\"},
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/2\"}]}" ;;
  # an older run was cancelled and the newer run has not finished: not green yet, and not failed
  cancelled_then_running) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/1\"},
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"IN_PROGRESS\",\"conclusion\":\"\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/2\"}]}" ;;
  green) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[$(printf "$run" SUCCESS)]}" ;;
  error) echo "boom" >&2; exit 1 ;;
esac
GH
chmod +x "$bin/gh"

check() { # check <want rc> <want text> <case> [wait-pr args]
  local want=$1 text=$2 case=$3; shift 3
  local out rc=0
  rm -f "$COUNT"
  out=$(CASE=$case PATH="$bin:$PATH" ./wait-pr.sh 7 --interval 1 "$@" 2>&1) || rc=$?
  if [ "$rc" = "$want" ] && [[ $out == *"$text"* ]]; then echo "ok   $case $*"; else echo "FAIL $case $*: want $want '$text', got $rc '$out'"; fails=$((fails + 1)); fi
}

check 0 "MERGED #7" merged --timeout 5s
check 2 "CLOSED #7" closed --timeout 5s
check 3 "removed_from_merge_queue: FAILED_CHECKS" removed --timeout 5s
check 4 "CONFLICT #7" conflict --timeout 5s
check 5 "e2e (f) (ci) https://github.com/o/r/actions/runs/1" failed --timeout 5s
check 6 "TIMEOUT #7" pending --timeout 2s
check 6 "TIMEOUT #7" green --timeout 2s
check 0 "CHECKS GREEN #7" green --checks --timeout 5s
check 5 "CHECK FAILED #7" failed --checks --timeout 5s
check 6 "TIMEOUT #7" pending --checks --timeout 2s
check 1 "gh failed 5 times" error --timeout 20s
check 1 "usage" merged --bogus
check 1 "usage" merged --interval 5x
check 6 "TIMEOUT #7" pending --timeout 1s --interval 60   # a short timeout is not stretched by a long interval
check 6 "TIMEOUT #7" pending --timeout 2s --interval 08   # a leading zero is decimal
check 0 "CHECKS GREEN #7" superseded --checks --timeout 5s # a job of an older, cancelled run is not a failure
check 0 "CHECKS GREEN #7 (3 checks)" cancelled_then_green --checks --timeout 5s  # PR 1144: a cancelled run, then a green run of the same head; the 3 checks are changes, build (newest run, listed first) and CodeQL
check 5 "CHECK FAILED #7" newest_cancelled --checks --timeout 5s         # the newest run cancelled is red even if an older run was green
check 6 "TIMEOUT #7" cancelled_then_running --checks --timeout 2s        # the older cancelled run is not a failure; the newer one is not done
check 5 "CHECK FAILED #7" action_required --timeout 5s
check 6 "TIMEOUT #7" expected --checks --timeout 2s       # a status that is still expected is not green
# #726: a queued pull request (no auto-merge request, queue entry present) keeps the wait going until the merge
check 0 "MERGED #7" queued --timeout 30s
check 0 "MERGED #7" stale --timeout 30s          # an old removed_from_merge_queue event is history
check 0 "MERGED #7" emptyonce --timeout 30s      # an empty answer is an error to retry, not "removed"
check 0 "MERGED #7" erroronce --timeout 30s
check 0 "MERGED #7" blip --timeout 30s           # one poll without a queue entry is not a removal
check 0 "MERGED #7" gap --timeout 30s            # a failed answer between two "not queued" answers breaks the streak
check 1 "merge queue answer failed 5 times" emptyalways --timeout 30s
check 0 "MERGED #7" mergedqerr --timeout 5s       # a failed queue answer does not hide a merged pull request
[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
