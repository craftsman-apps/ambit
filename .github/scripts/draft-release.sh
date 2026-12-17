#!/usr/bin/env bash
# The draft GitHub release of a tag (release.yml: supply-chain-check and publish-release). GitHub shows a draft only to
# a token with write access, and not by tag name, so the draft is found in the list of releases.
#   draft-release.sh download <tag> <dir>   every asset of the draft into <dir>
#   draft-release.sh publish <tag> <highest> publish the draft; it is the latest release only when <highest> is "true"
#                                            and the tag has no '-'
# Needs GH_TOKEN and GITHUB_REPOSITORY. A published release of the tag, or more than one draft, is an error.
set -euo pipefail
cmd=${1:?usage: draft-release.sh download <tag> <dir> | publish <tag> <highest>}
tag=${2:?the tag}
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
expected_assets=36  # 18 release files and 18 .sigstore.json files (release-build.yml, draft job)

ids=$(gh api --paginate "repos/$repo/releases" --jq ".[] | select(.tag_name == \"$tag\") | \"\(.id) \(.draft)\"")
if [ -z "$ids" ]; then echo "::error::no release (draft or published) for $tag"; exit 1; fi
if [ "$(printf '%s\n' "$ids" | wc -l)" -ne 1 ]; then echo "::error::more than one release for $tag: $ids"; exit 1; fi
read -r id draft <<< "$ids"
if [ "$draft" != true ]; then echo "::error::the release $tag is already published"; exit 1; fi

case "$cmd" in
download)
  dir=${3:?the folder}
  mkdir -p "$dir"
  gh api "repos/$repo/releases/$id" --jq '.assets[] | select(.state == "uploaded") | "\(.id) \(.name)"' | while read -r aid name; do
    gh api -H "Accept: application/octet-stream" "repos/$repo/releases/assets/$aid" > "$dir/$name"
  done
  ;;
publish)
  highest=${3:-}
  n=$(gh api "repos/$repo/releases/$id" --jq '[.assets[] | select(.state == "uploaded")] | length')
  [ "$n" -eq "$expected_assets" ] || { echo "::error::the draft $tag has $n of $expected_assets files; not publishing it"; exit 1; }
  latest=false
  case "$tag" in *-*) ;; *) [ "$highest" = true ] && latest=true ;; esac
  gh api -X PATCH "repos/$repo/releases/$id" -F draft=false -f make_latest="$latest" --jq '"published " + .html_url'
  ;;
*) echo "unknown command $cmd"; exit 1 ;;
esac
