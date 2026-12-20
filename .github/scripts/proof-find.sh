#!/usr/bin/env bash
# The successful release-proof.yml run for a commit (release.yml, job `proof`). Prints its run ID, or fails with the
# reason on stderr: a release needs one successful release run on a GitHub-hosted runner for the commit it tags.
#   .github/scripts/proof-find.sh "$GITHUB_SHA" "$GITHUB_REF_NAME"
# The run is a workflow_dispatch run: GitHub gives it the commit of the branch it was started on, not the release
# candidate that its `ref` input names, so `gh run list --commit` cannot find it. The workflow names every run
# "release-proof <ref>" (run-name), and the ref input must be the full 40-character commit ID; this script looks for
# that title among the successful runs. A run fails when any suite fails, so a successful run is a passed one.
# Only a run started on main or on the release branch of the tag's own line (release-<major>.<minor>, the same line
# release-build.yml accepts) counts, and only when the run's workflow file (.github/workflows/release-proof.yml at the
# run's head commit) is the one the tagged commit ships: a branch named release-* that runs a changed workflow file
# (with the suites switched off, for example) must not open a release.
set -euo pipefail
sha=${1:?usage: proof-find.sh <full commit sha> <release tag>}
tag=${2:?usage: proof-find.sh <full commit sha> <release tag>}
[[ $sha =~ ^[0-9a-f]{40}$ ]] || { echo "proof-find: not a full commit ID: $sha" >&2; exit 2; }
[[ $tag =~ ^v([0-9]+)\.([0-9]+)\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || { echo "proof-find: not a release tag (vX.Y.Z or vX.Y.Z-...): $tag" >&2; exit 2; }
line="release-${BASH_REMATCH[1]}.${BASH_REMATCH[2]}"
repo=${GITHUB_REPOSITORY:-${GH_REPO:-}}
[[ -n "$repo" ]] || { echo "proof-find: GITHUB_REPOSITORY is not set" >&2; exit 2; }
runs=$(gh run list --workflow release-proof.yml --status success --limit 100 --json databaseId,displayTitle,createdAt,headBranch,headSha) ||
  { echo "proof-find: gh run list failed" >&2; exit 1; }
candidates=$(printf '%s' "$runs" | python3 -c '
import json, sys
title = "release-proof " + sys.argv[1]
allowed = {"main", sys.argv[2]}
runs = [r for r in json.load(sys.stdin)
        if r.get("displayTitle") == title and r.get("headBranch") in allowed and r.get("headSha")]
runs.sort(key=lambda r: r.get("createdAt", ""), reverse=True)
for r in runs:
    print(r["databaseId"], r["headSha"], r["headBranch"])' "$sha" "$line")
want=$(git hash-object .github/workflows/release-proof.yml)
id=""
mismatch=""
while read -r rid rsha rbranch; do
  [ -n "$rid" ] || continue
  got=$(gh api "repos/$repo/contents/.github/workflows/release-proof.yml?ref=$rsha" --jq .sha 2>/dev/null) || got=""
  if [ "$got" = "$want" ]; then id=$rid; break; fi
  mismatch="${mismatch:+$mismatch, }$rid ($rbranch at $rsha)"
done <<< "$candidates"
if [ -z "$id" ]; then
  if [ -n "$mismatch" ]; then
    echo "proof-find: the successful release-proof.yml runs for $sha were started with another .github/workflows/release-proof.yml than the one commit $sha ships: $mismatch" >&2
    echo "::error::No trusted release-proof.yml run for commit $sha: a run started on $line with a changed workflow file does not count. Run release-proof.yml from main or from $line at the release commit (docs/maintainers/release-checklist.md)."
  else
    echo "proof-find: no successful run of release-proof.yml for $sha (started on main or $line)" >&2
    echo "::error::No successful release-proof.yml run for commit $sha (started on main or $line). Run: gh workflow run release-proof.yml -f ref=$sha, wait for it to pass, then re-run this failed release workflow (docs/maintainers/release-checklist.md)."
  fi
  exit 1
fi
echo "$id"
