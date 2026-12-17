#!/usr/bin/env bash
# The draft GitHub release of a tag (release.yml: supply-chain-check and publish-release). GitHub shows a draft only to
# a token with write access, and not by tag name, so the draft is found in the list of releases.
#   draft-release.sh download <tag> <dir>              every asset of the draft into <dir>
#   draft-release.sh hash <dir>                        the SHA-256 of the list of the files in <dir> (names and SHA-256 sums)
#   draft-release.sh publish <tag> <highest> <hash>    publish the draft if its files have the hash that was verified; it is
#                                                      the latest release only when <highest> is "true" and the tag has no '-'
# Needs GH_TOKEN and GITHUB_REPOSITORY. A published release of the tag, or more than one release, is an error.
set -euo pipefail
cmd=${1:?usage: draft-release.sh download <tag> <dir> | hash <dir> | publish <tag> <highest> <hash>}
expected_assets=36  # 18 release files and 18 .sigstore.json files (release-build.yml, draft job)

sum256() { if command -v sha256sum > /dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
hash_dir() { (cd "$1" && sum256 -- * | LC_ALL=C sort -k2 | sum256 | cut -d' ' -f1); }

if [ "$cmd" = hash ]; then hash_dir "${2:?the folder}"; exit 0; fi

tag=${2:?the tag}
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
# The tag is passed to jq as data, never as program text. A failed listing stops the script.
listing=$(gh api --paginate "repos/$repo/releases")
ids=$(printf '%s\n' "$listing" | jq -r --arg tag "$tag" '.[] | select(.tag_name == $tag) | "\(.id) \(.draft)"')
if [ -z "$ids" ]; then echo "::error::no release (draft or published) for $tag"; exit 1; fi
if [ "$(printf '%s\n' "$ids" | wc -l)" -ne 1 ]; then echo "::error::more than one release for $tag: $ids"; exit 1; fi
read -r id draft <<< "$ids"
if [ "$draft" != true ]; then echo "::error::the release $tag is already published"; exit 1; fi

# The assets of the draft as "<id> <name>" lines.
list_assets() { gh api "repos/$repo/releases/$id" --jq '.assets[] | select(.state == "uploaded") | "\(.id) \(.name)"'; }
download() { # <dir> <listing>
  mkdir -p "$1"
  while read -r aid name; do
    gh api -H "Accept: application/octet-stream" "repos/$repo/releases/assets/$aid" > "$1/$name"
  done <<< "$2"
}

case "$cmd" in
download) listing=$(list_assets); download "${3:?the folder}" "$listing" ;;
publish)
  highest=${3:-}
  want=${4:?the hash of the verified files}
  tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
  before=$(list_assets)
  download "$tmp" "$before"
  n=$(find "$tmp" -type f | wc -l)
  [ "$n" -eq "$expected_assets" ] || { echo "::error::the draft $tag has $n of $expected_assets files; not publishing it"; exit 1; }
  got=$(hash_dir "$tmp")
  [ "$got" = "$want" ] || { echo "::error::the files of the draft $tag changed after they were verified ($got, verified $want); not publishing it"; exit 1; }
  # No asset was added, renamed or replaced while the files were downloaded and hashed.
  [ "$(list_assets)" = "$before" ] || { echo "::error::the assets of the draft $tag changed while they were checked; not publishing it"; exit 1; }
  latest=false
  case "$tag" in *-*) ;; *) [ "$highest" = true ] && latest=true ;; esac
  gh api -X PATCH "repos/$repo/releases/$id" -F draft=false -f make_latest="$latest" --jq '"published " + .html_url'
  ;;
*) echo "unknown command $cmd"; exit 1 ;;
esac
