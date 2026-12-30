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
# job NAME STATUS CONCLUSION [RUN]: one check of the ci workflow
job() { printf '{"name":"%s","workflowName":"ci","status":"%s","conclusion":"%s","detailsUrl":"https://github.com/o/r/actions/runs/%s/job/1"}' "$1" "$2" "$3" "${4:-1}"; }
pr() { local IFS=,; echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[$*]}"; }
small() { printf '{"name":"%s","workflowName":"e2e-parts","status":"%s","conclusion":"%s","detailsUrl":"https://github.com/o/r/actions/runs/9/job/1"}' "$1" "$2" "$3"; }
gate=$(job merge-gate COMPLETED SUCCESS)
codeql='{"name":"analyze (go)","workflowName":"CodeQL","status":"COMPLETED","conclusion":"SUCCESS","detailsUrl":"https://github.com/o/r/actions/runs/3/job/1"}'
first=$(job 'cli-unit macos, first try' COMPLETED CANCELLED)
second=$(job 'cli-unit macos, second try' COMPLETED SUCCESS)
macos=$(job 'cli-unit (macos-latest)' COMPLETED SUCCESS)
case $CASE in
  codeql_only) pr "$codeql" ;;
  gate_pending) pr "$codeql" "$(job merge-gate QUEUED '')" ;;
  gate_skipped) pr "$codeql" "$(job merge-gate COMPLETED SKIPPED)" ;;
  gate_neutral) pr "$codeql" "$(job merge-gate COMPLETED NEUTRAL)" ;;
  gate_green) pr "$codeql" "$gate" ;;
  try2_pending) pr "$first" "$(job 'cli-unit macos, second try' IN_PROGRESS '')" "$gate" ;;
  try2_absent) pr "$first" "$gate" ;;
  try2_green) pr "$first" "$second" "$macos" "$gate" ;;
  try2_green_other_run) pr "$first" "$(job 'cli-unit macos, second try' COMPLETED SUCCESS 2)" "$(job 'cli-unit (macos-latest)' COMPLETED SUCCESS 2)" "$(job merge-gate COMPLETED SUCCESS 2)" "$(job 'cli-unit macos, first try' COMPLETED CANCELLED 2)" ;;
  try2_failed) pr "$first" "$(job 'cli-unit macos, second try' COMPLETED FAILURE)" "$gate" ;;
  try2_cancelled) pr "$first" "$(job 'cli-unit macos, second try' COMPLETED CANCELLED)" "$gate" ;;
  macos_pending) pr "$first" "$second" "$(job 'cli-unit (macos-latest)' QUEUED '')" "$gate" ;;
  try1_failed) pr "$(job 'cli-unit macos, first try' COMPLETED FAILURE)" "$second" "$macos" "$gate" ;;
  other_cancelled) pr "$first" "$second" "$macos" "$(job build COMPLETED CANCELLED)" "$gate" ;;
  merged|mergedqerr) echo '{"state":"MERGED","mergedAt":"2026-11-26T00:00:00Z","statusCheckRollup":[]}' ;;
  closed) echo '{"state":"CLOSED","mergedAt":null,"statusCheckRollup":[]}' ;;
  removed|norequest|emptyalways) echo '{"state":"OPEN","mergedAt":null,"autoMergeRequest":null,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","statusCheckRollup":[]}' ;;
  conflict) echo '{"state":"OPEN","mergedAt":null,"autoMergeRequest":{},"mergeable":"CONFLICTING","mergeStateStatus":"DIRTY","statusCheckRollup":[]}' ;;
  failed) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[$(printf "$run" FAILURE)]}" ;;
  pending) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[{\"name\":\"build\",\"status\":\"IN_PROGRESS\",\"conclusion\":\"\"}]}" ;;
  action_required) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[$(printf "$run" ACTION_REQUIRED)]}" ;;
  expected) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[{\"context\":\"ci\",\"state\":\"EXPECTED\"}]}" ;;
  superseded) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[{\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/1/job/9\"},{\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/2/job/9\"},$(job merge-gate COMPLETED SUCCESS 2)]}" ;;
  # PR 1144: the first run of the head (3 s before the second) was cancelled when the PR was marked ready; the second run is green. The
  # cancelled run has a job (cli-unit) that the second run does not have, and the other workflow (CodeQL) has its own single run.
  cancelled_then_green) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[
      {\"name\":\"changes\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/155637423841\"},
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/155637424002\"},
      {\"name\":\"cli-unit\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/155637407550\"},
      {\"name\":\"changes\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/155637380307\"},
      {\"name\":\"analyze (go)\",\"workflowName\":\"CodeQL\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120100/job/155637400000\"},$(job merge-gate COMPLETED SUCCESS 50441127600)]}" ;;
  # the newest run is the cancelled one (an older run of the same head was green): that is a failure, the old green run does not count
  newest_cancelled) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"SUCCESS\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/1\"},
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/2\"}]}" ;;
  # an older run was cancelled and the newer run has not finished: not green yet, and not failed
  cancelled_then_running) echo "{\"state\":\"OPEN\",\"mergedAt\":null,$q,\"statusCheckRollup\":[
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"COMPLETED\",\"conclusion\":\"CANCELLED\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441120326/job/1\"},
      {\"name\":\"build\",\"workflowName\":\"ci\",\"status\":\"IN_PROGRESS\",\"conclusion\":\"\",\"detailsUrl\":\"https://github.com/o/r/actions/runs/50441127600/job/2\"}]}" ;;
  green) pr "$(printf "$run" SUCCESS)" "$gate" ;;
  # The small manual run (workflow e2e-parts, run 9, newer than the ci run) is not the pull request's CI.
  small_red) pr "$gate" "$(small 'parts / changes' COMPLETED SUCCESS)" "$(small 'parts / e2e (e)' COMPLETED FAILURE)" "$(small 'parts / merge-gate' COMPLETED SKIPPED)" ;;
  small_cancelled) pr "$gate" "$(small 'parts / e2e (e)' COMPLETED CANCELLED)" ;;
  small_running) pr "$gate" "$(small 'parts / e2e (e)' IN_PROGRESS '')" ;;
  small_only) pr "$codeql" "$(small 'parts / e2e (e)' COMPLETED SUCCESS)" ;;
  full_running) pr "$(job merge-gate IN_PROGRESS '')" "$(small 'parts / e2e (e)' COMPLETED SUCCESS)" ;;
  full_red) pr "$(job build COMPLETED FAILURE)" "$(job merge-gate COMPLETED FAILURE)" "$(small 'parts / e2e (e)' COMPLETED SUCCESS)" ;;
  small_red_queued)
    if [ "$n" -ge 3 ]; then echo '{"state":"MERGED","mergedAt":"2026-12-30T00:00:00Z","statusCheckRollup":[]}'
    else echo "{\"state\":\"OPEN\",\"mergedAt\":null,\"autoMergeRequest\":{},\"mergeable\":\"MERGEABLE\",\"mergeStateStatus\":\"CLEAN\",\"statusCheckRollup\":[$(small 'parts / e2e (e)' COMPLETED FAILURE)]}"; fi ;;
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
check 0 "CHECKS GREEN #7 (4 checks)" cancelled_then_green --checks --timeout 5s  # PR 1144: a cancelled run, then a green run of the same head; the 4 checks are changes, build, merge-gate (newest run) and CodeQL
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
# merge-gate must be there and green
check 6 "merge-gate is missing" codeql_only --checks --timeout 2s
check 6 "TIMEOUT #7" gate_pending --checks --timeout 2s
check 5 "merge-gate (ci) is SKIPPED" gate_skipped --checks --timeout 5s
check 5 "merge-gate (ci) is NEUTRAL" gate_neutral --checks --timeout 5s
check 0 "CHECKS GREEN #7" gate_green --checks --timeout 5s
# a cancelled first macOS try that the second try replaced
check 6 "TIMEOUT #7" try2_pending --checks --timeout 2s
check 6 "TIMEOUT #7" try2_absent --checks --timeout 2s
check 6 "TIMEOUT #7" macos_pending --checks --timeout 2s
check 0 "CHECKS GREEN #7" try2_green --checks --timeout 5s
check 6 "TIMEOUT #7" try2_green --timeout 2s                # waiting for the merge: not a failed check either
check 0 "CHECKS GREEN #7" try2_green_other_run --checks --timeout 5s # only the newest run counts, and it replaced its own try
check 5 "CHECK FAILED #7" try2_failed --checks --timeout 5s
check 5 "CHECK FAILED #7" try2_cancelled --checks --timeout 5s
check 5 "CHECK FAILED #7: cli-unit macos, first try" try1_failed --checks --timeout 5s
check 5 "CHECK FAILED #7: build" other_cancelled --checks --timeout 5s
# A small run (e2e-parts.yml) never counts: not for green, not as a failure, and it does not hide the full run
check 0 "CHECKS GREEN #7 (1 checks)" small_red --checks --timeout 5s
check 0 "CHECKS GREEN #7" small_cancelled --checks --timeout 5s
check 0 "CHECKS GREEN #7" small_running --checks --timeout 5s
check 0 "MERGED #7" small_red_queued --timeout 30s
check 6 "merge-gate is missing" small_only --checks --timeout 2s
check 6 "TIMEOUT #7" full_running --checks --timeout 2s
check 5 "CHECK FAILED #7: build (ci)" full_red --checks --timeout 5s
[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
