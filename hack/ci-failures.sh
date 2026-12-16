#!/usr/bin/env bash
# How often does each job and step of the merge queue fail? Looks at the merge-queue runs of the workflow `ci` of the last
# N days (default 7) and prints four tables. Needs gh (logged in) and jq.
#
#   hack/ci-failures.sh [--days N]
#
# 1. The runs: how many passed, failed and were cancelled.
# 2. Failed jobs by job and step: one row per (job, first failed step), with the number of jobs and runs and the last run.
#    The job `merge-gate` is left out: it fails whenever another job failed. A step that passed on its retry is not a
#    failure here (see 4); a step that failed on its retry too is.
# 3. Cancelled jobs by job. "no runner" is a job that never started a step: GitHub could not give it a runner, or the queue
#    cancelled it before it began. Any other row is a job that the queue cancelled while it ran (a run ahead failed).
# 4. Flaky retries: jobs where a step failed and passed on its one retry (.github/scripts/retry-once.sh; the job has a step
#    "Flaky retry ..." and its summary names each such step, the failing check and the first error). The number is jobs, not
#    steps (two recovered steps in one job count once); the job itself may have passed or failed later. The macOS leg
#    counts when its first try had no runner. For the check inside an e2e part that failed, see .github/scripts/e2e-failures.sh.
# This is step 5 of the CI plan: a step that fails twice (a row with a count of 2 or more in table 2, or in table 4) gets an
# issue and a fix (docs/maintainers/merging.md). CI_FAILURES_NOW (epoch seconds) replaces the clock, for the test.
set -uo pipefail
days=7
while [ $# -gt 0 ]; do
  case $1 in
    --days) [[ ${2:-} =~ ^[0-9]+$ && $2 -ge 1 && $2 -le 90 ]] || { echo "usage: $0 [--days N from 1 to 90]" >&2; exit 1; }; days=$2; shift 2 ;;
    *) echo "usage: $0 [--days N from 1 to 90]" >&2; exit 1 ;;
  esac
done
repo=${GITHUB_REPOSITORY:-$(gh repo view --json nameWithOwner -q .nameWithOwner)} || exit 1
now=${CI_FAILURES_NOW:-$(date +%s)}

# GitHub keeps logs for 90 days and the list of runs for longer; 500 is far more than 7 days of the queue.
runs=$(gh run list --repo "$repo" --workflow ci.yml --event merge_group --limit 500 --json databaseId,status,conclusion,createdAt) || exit 1
[ "$(jq length <<<"$runs")" -lt 500 ] || echo "warning: gh listed 500 runs, the most it is asked for; older runs of the window may be missing" >&2
runs=$(jq -c --argjson now "$now" --argjson d "$days" \
  '[.[] | select(.status == "completed") | select((.createdAt | fromdate) >= $now - $d * 86400)]' <<<"$runs") || exit 1
total=$(jq length <<<"$runs")
count() { jq --arg c "$1" '[.[] | select(.conclusion == $c)] | length' <<<"$runs"; }

# one JSON line per job of every run; every attempt of a job (filter=all: a re-run does not hide the first failure)
jobs_all=$(mktemp) || exit 1; trap 'rm -f "$jobs_all"' EXIT
for id in $(jq -r '.[].databaseId' <<<"$runs"); do
  gh api "repos/$repo/actions/runs/$id/jobs?per_page=100&filter=all" --paginate | jq -c --arg run "$id" '.jobs[] | . + {run: $run}' >> "$jobs_all" || exit 1
done

echo "Merge-queue runs of ci in the last $days days: $total ($(count success) passed, $(count failure) failed, $(count cancelled) cancelled)."

# table <header> <rows file>: rows are tab separated; sort by count (first column), then by the rest
table() {
  { printf '%s\n' "$1"; sort -t$'\t' -k1,1nr -k2 "$2"; } | column -t -s$'\t' || exit 1
}
rows=$(mktemp) || exit 1; trap 'rm -f "$jobs_all" "$rows"' EXIT

echo; echo "Failed jobs by job and step (merge-gate left out)"
# job, first failed step ("-" when no step failed), run
jq -r 'select(.conclusion == "failure" and .name != "merge-gate") | [.name, ([.steps[]? | select(.conclusion == "failure") | .name] | first // "-"), .run] | @tsv' "$jobs_all" |
  awk -F'\t' '{ k = $1 "\t" $2; n[k]++; if (!((k SUBSEP $3) in seen)) { seen[k, $3] = 1; r[k]++ } if ($3 + 0 > last[k] + 0) last[k] = $3 }
    END { for (k in n) printf "%d\t%d\t%s\t%s\n", n[k], r[k], k, last[k] }' > "$rows" || exit 1
if [ -s "$rows" ]; then table $'JOBS\tRUNS\tJOB\tSTEP\tLAST_RUN' "$rows" || exit 1; else echo "none"; fi

echo; echo "Cancelled jobs by job"
jq -r 'select(.conclusion == "cancelled") | [.name, (if ([.steps[]? | select(.conclusion != null and .conclusion != "skipped")] | length) == 0 then "no runner" else "while it ran" end), .run] | @tsv' "$jobs_all" |
  awk -F'\t' '{ k = $1 "\t" $2; n[k]++; if (!((k SUBSEP $3) in seen)) { seen[k, $3] = 1; r[k]++ } if ($3 + 0 > last[k] + 0) last[k] = $3 }
    END { for (k in n) printf "%d\t%d\t%s\t%s\n", n[k], r[k], k, last[k] }' > "$rows" || exit 1
if [ -s "$rows" ]; then table $'JOBS\tRUNS\tJOB\tSTATE\tLAST_RUN' "$rows" || exit 1; else echo "none"; fi

echo; echo "Flaky retries (a step failed and passed on its one retry)"
jq -r 'select([.steps[]? | select((.name | startswith("Flaky retry")) and .conclusion == "success")] | length > 0) | [.name, .run] | @tsv' "$jobs_all" |
  awk -F'\t' '{ k = $1; n[k]++; if (!((k SUBSEP $2) in seen)) { seen[k, $2] = 1; r[k]++ } if ($2 + 0 > last[k] + 0) last[k] = $2 }
    END { for (k in n) printf "%d\t%d\t%s\t%s\n", n[k], r[k], k, last[k] }' > "$rows" || exit 1
if [ -s "$rows" ]; then table $'JOBS\tRUNS\tJOB\tLAST_RUN' "$rows" || exit 1; else echo "none"; fi
