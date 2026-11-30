#!/usr/bin/env bash
# Where does the CI fail, and how long does it take? Looks at the last N runs of ci.yml in the merge queue and on main
# (default 30; GitHub keeps logs for 90 days) and prints three tables. Needs gh (logged in) and jq.
#
#   .github/scripts/e2e-failures.sh [N]
#
# 1. Failures by step and check: one row per (step, check) with the number of failed jobs, the runs, and the last run.
#    A failed e2e job counts once, by the FIRST line `E2E-FAIL step=<step> check=<id>` of its log (test/lib.sh, fail(); a
#    step script stops at its first failure). A job from before that line existed is counted by its first `FAIL` line, with
#    the step shown as `(part <name>)`. Any other failed job (build, cli-*, ...) is counted by its name and failed step.
#    The job merge-gate is left out: it fails whenever another job failed.
# 2. The e2e parts: the running time of each part in the runs that passed (median and longest, minutes). Every attempt of a
#    job is looked at (a re-run does not hide the first failure).
# 3. The queue: minutes from joining the merge queue to the merge, for the last N merged pull requests that went through
#    the queue (taken from the 100 pull requests that GitHub changed last).
# Rule (docs/maintainers/merging.md): a step that fails twice gets an issue and a fix. Do not re-run it blindly.
set -uo pipefail
N=${1:-30}
[[ $N =~ ^[0-9]+$ && $N -ge 1 && $N -le 100 ]] || { echo "usage: $0 [N from 1 to 100]" >&2; exit 1; }
repo=${GITHUB_REPOSITORY:-$(gh repo view --json nameWithOwner -q .nameWithOwner)} || exit 1

runs=$(gh run list --repo "$repo" --workflow ci.yml --limit 300 --json databaseId,event,headBranch,conclusion \
  | jq -c --argjson n "$N" '[.[] | select(.event == "merge_group" or (.event == "push" and .headBranch == "main"))
      | select(.conclusion == "success" or .conclusion == "failure")] | .[:$n]') || exit 1
total=$(jq length <<<"$runs"); failed_runs=$(jq '[.[] | select(.conclusion == "failure")] | length' <<<"$runs")

rows=$(mktemp); jobs_all=$(mktemp); trap 'rm -f "$rows" "$jobs_all"' EXIT
for id in $(jq -r '.[].databaseId' <<<"$runs"); do
  gh api "repos/$repo/actions/runs/$id/jobs?per_page=100&filter=all" | jq -c --arg run "$id" '.jobs[] | . + {run: $run}' >> "$jobs_all" || exit 1
done
# the failed jobs: run, job id, job name, the first failed step of the job
while IFS=$'\t' read -r run job name stepname; do
  step=$name check=$stepname
  if [[ $name == e2e* ]]; then
    log=$(gh api "repos/$repo/actions/jobs/$job/logs") || log=
    line=$(grep -oE 'Z E2E-FAIL step=[^ ]+ check=[^ ]+' <<<"$log" | head -1 | tr -d '\r'); line=${line#Z }
    if [[ -n $line ]]; then
      step=${line#E2E-FAIL step=}; step=${step%% *}; check=${line##* check=}
    else  # a log from before the E2E-FAIL line, or a failure outside the step scripts (kind, the install)
      first=$(grep -m1 -oE ' FAIL [^ :]+' <<<"$log" | tr -d '\r')
      step="(part ${name#e2e (}"; step=${step%)}")"; check=${first#* FAIL }; [[ -n $first ]] || check=$stepname
    fi
  fi
  printf '%s\t%s\t%s\n' "$run" "${step// /_}" "${check// /_}" >> "$rows"
done < <(jq -r 'select(.conclusion == "failure" and .name != "merge-gate") | [.run, .id, .name, ([.steps[]? | select(.conclusion == "failure") | .name] | first // "-")] | @tsv' "$jobs_all")

echo "Runs looked at: $total in the merge queue and on main, $failed_runs failed."
echo; echo "Failures by step and check"
{ printf 'FAILURES\tRUNS\tSTEP\tCHECK\tLAST_RUN\n'
  # sort by count, then by name; one row per (step, check)
  sort -t$'\t' -k2,3 "$rows" | awk -F'\t' '
    { k = $2 "\t" $3; n[k]++; if (!((k SUBSEP $1) in seen)) { seen[k, $1] = 1; r[k]++ } if ($1 + 0 > last[k] + 0) last[k] = $1 }
    END { for (k in n) printf "%d\t%d\t%s\t%s\n", n[k], r[k], k, last[k] }' | sort -t$'\t' -k1,1nr -k3,3 -k4,4
} | { [[ -s $rows ]] && column -t -s$'\t' || echo "none"; }

echo; echo "e2e parts in the runs that passed (minutes)"
jq -s -r --argjson ok "$(jq -c '[.[] | select(.conclusion == "success") | .databaseId | tostring]' <<<"$runs")" '[.[] | select(.name | startswith("e2e (")) | select(.conclusion == "success") | select(.run | IN($ok[]))
    | {part: .name, min: (((.completed_at | fromdate) - (.started_at | fromdate)) / 60)}]
  | group_by(.part)[] | (map(.min) | sort) as $m
  | "\(.[0].part)\t\($m | length)\t\(($m | if length % 2 == 1 then .[(length - 1) / 2] else (.[length / 2 - 1] + .[length / 2]) / 2 end) | . * 10 | round / 10)\t\($m | max | . * 10 | round / 10)"' "$jobs_all" \
  | { printf 'PART\tRUNS\tMEDIAN\tLONGEST\n'; cat; } | column -t -s$'\t'

echo; echo "Joining the merge queue to the merge (the last $N merged pull requests of the last 100 that changed)"
# shellcheck disable=SC2016
gh api graphql -f query='query { repository(owner: "'"${repo%/*}"'", name: "'"${repo#*/}"'") {
    pullRequests(states: MERGED, last: 100, orderBy: {field: UPDATED_AT, direction: ASC}) {
      nodes { mergedAt timelineItems(last: 1, itemTypes: [ADDED_TO_MERGE_QUEUE_EVENT]) { nodes { ... on AddedToMergeQueueEvent { createdAt } } } } } } }' \
  | jq -r --argjson n "$N" '[.data.repository.pullRequests.nodes[] | select(.timelineItems.nodes | length > 0)
      | {at: .mergedAt, min: (((.mergedAt | fromdate) - (.timelineItems.nodes[0].createdAt | fromdate)) / 60)} | select(.min > 0)]
    | sort_by(.at) | .[-$n:] | map(.min) | sort
    | if length == 0 then "no pull request went through the queue" else
      "pull requests: \(length), median \((if length % 2 == 1 then .[(length - 1) / 2] else (.[length / 2 - 1] + .[length / 2]) / 2 end) | . * 10 | round / 10) min, longest \(max | . * 10 | round / 10) min" end'
