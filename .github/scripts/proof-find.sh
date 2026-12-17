#!/usr/bin/env bash
# The successful release-proof.yml run for a commit (release.yml, job `proof`). Prints its run ID, or fails with the
# reason on stderr: a release needs one successful release run on a GitHub-hosted runner for the commit it tags.
#   .github/scripts/proof-find.sh "$GITHUB_SHA"
# The run is a workflow_dispatch run: GitHub gives it the commit of the branch it was started on, not the release
# candidate that its `ref` input names, so `gh run list --commit` cannot find it. The workflow names every run
# "release-proof <ref>" (run-name), and the ref input must be the full 40-character commit ID; this script looks for
# that title among the successful runs. A run fails when any suite fails, so a successful run is a passed one.
# Only a run that was started on main or on a release branch (release-*) counts: those branches take changes through pull requests
# and a ruleset, and a run of the workflow file of any other branch (a copy with the suites switched off) must not open a release.
set -euo pipefail
sha=${1:?usage: proof-find.sh <full commit sha>}
[[ $sha =~ ^[0-9a-f]{40}$ ]] || { echo "proof-find: not a full commit ID: $sha" >&2; exit 2; }
runs=$(gh run list --workflow release-proof.yml --status success --limit 100 --json databaseId,displayTitle,createdAt,headBranch) ||
  { echo "proof-find: gh run list failed" >&2; exit 1; }
id=$(printf '%s' "$runs" | python3 -c '
import json, sys
title = "release-proof " + sys.argv[1]
branch = lambda r: r.get("headBranch", "")
runs = [r for r in json.load(sys.stdin) if r.get("displayTitle") == title and (branch(r) == "main" or branch(r).startswith("release-"))]
runs.sort(key=lambda r: r.get("createdAt", ""), reverse=True)
print(runs[0]["databaseId"] if runs else "")' "$sha")
if [[ -z "$id" ]]; then
  echo "proof-find: no successful run of release-proof.yml for $sha. Run it first: gh workflow run release-proof.yml -f ref=$sha" >&2
  echo "::error::No successful release-proof.yml run for commit $sha (started on main or a release branch). Run: gh workflow run release-proof.yml -f ref=$sha, wait for it to pass, then re-run this failed release workflow (docs/maintainers/release-checklist.md)."
  exit 1
fi
echo "$id"
