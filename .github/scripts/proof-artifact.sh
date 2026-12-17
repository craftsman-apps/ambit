#!/usr/bin/env bash
# Download one artifact of a workflow run into a directory (release.yml, job proof). A workflow run that was re-run has an
# artifact of each attempt under the same name; the newest one (the latest attempt) is taken so that an older attempt's
# files can never be read as the successful run's result. Expired artifacts are ignored.
#   .github/scripts/proof-artifact.sh <run id> <artifact name> <directory>
set -euo pipefail
run=${1:?usage: proof-artifact.sh <run id> <artifact name> <directory>}
name=${2:?usage: proof-artifact.sh <run id> <artifact name> <directory>}
dir=${3:?usage: proof-artifact.sh <run id> <artifact name> <directory>}
repo=${GITHUB_REPOSITORY:-${GH_REPO:-}}
[[ -n "$repo" ]] || { echo "proof-artifact: GITHUB_REPOSITORY is not set" >&2; exit 2; }
newest=$(ARTIFACT="$name" gh api "repos/$repo/actions/runs/$run/artifacts?per_page=100" --paginate \
  --jq '.artifacts[] | select(.name == env.ARTIFACT and .expired == false) | [.created_at, (.id | tostring)] | @tsv' |
  sort | tail -n 1)
if [ -z "$newest" ]; then
  echo "proof-artifact: run $run has no artifact named $name" >&2
  echo "::error::release-proof run $run has no artifact named $name"
  exit 1
fi
created=$(printf '%s\n' "$newest" | cut -f1)
id=$(printf '%s\n' "$newest" | cut -f2)
zip=$(mktemp); trap 'rm -f "$zip"' EXIT
gh api "repos/$repo/actions/artifacts/$id/zip" > "$zip"
mkdir -p "$dir"
unzip -q -o "$zip" -d "$dir"
echo "artifact $name of run $run: id $id, created $created, extracted into $dir"
