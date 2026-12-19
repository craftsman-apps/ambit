#!/usr/bin/env bash
# The draft GitHub release of a tag (release.yml: supply-chain-check and publish-release). GitHub shows a draft only to
# a token with write access, and not by tag name, so the draft is found in the list of releases.
#   draft-release.sh download <tag> <dir>              the release files of the draft into <dir> (not the ambit-proven-* files)
#   draft-release.sh upload <tag> <dir>                every file in <dir> (ambit-proven-*, the Ambit Proven report) to the draft
#   draft-release.sh hash <dir>                        the SHA-256 of the list of the files in <dir> (names and SHA-256 sums)
#   draft-release.sh publish <tag> <highest> <hash> [<proven-hash>]
#                                                      publish the draft if its 36 release files have the hash that was verified
#                                                      and its ambit-proven-* files have <proven-hash> (none when it is empty); it is
#                                                      the latest release only when <highest> is "true" and the tag has no '-'
# The ambit-proven-* files (the report and its raw results, made after supply-chain-check) are not release files: they have no
# .sigstore.json and no attestation, so they are counted and hashed apart from the 36.
# Needs GH_TOKEN and GITHUB_REPOSITORY. A published release of the tag, or more than one release, is an error.
set -euo pipefail
cmd=${1:?usage: draft-release.sh download <tag> <dir> | upload <tag> <dir> | hash <dir> | publish <tag> <highest> <hash> [<proven-hash>]}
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
only_release_files() { grep -v ' ambit-proven-' || true; } # a listing without the report files

case "$cmd" in
download) listing=$(list_assets | only_release_files); download "${3:?the folder}" "$listing" ;;
upload)
  dir=${3:?the folder}
  [ -n "$(ls -A "$dir" 2> /dev/null)" ] || { echo "::error::no files in $dir"; exit 1; }
  for f in "$dir"/*; do
    name=$(basename "$f")
    # Only ambit-proven-* files and plain names: the name goes into a URL.
    [[ $name =~ ^ambit-proven-[A-Za-z0-9._-]+$ ]] || { echo "::error::$name is not an ambit-proven-* file name"; exit 1; }
  done
  # A re-run of the job replaces the files of the earlier attempt: every ambit-proven-* file of the draft is deleted first, also one
  # that this attempt does not write (a raw file of a check that ran the first time only), or publish would find a stale file.
  while read -r aid aname; do
    case $aname in ambit-proven-*) gh api -X DELETE "repos/$repo/releases/assets/$aid" ;; esac
  done <<< "$(list_assets)"
  for f in "$dir"/*; do
    name=$(basename "$f")
    gh api -X POST "https://uploads.github.com/repos/$repo/releases/$id/assets?name=$name" -H "Content-Type: application/octet-stream" --input "$f" > /dev/null
    echo "uploaded $name"
  done
  ;;
publish)
  highest=${3:-}
  want=${4:?the hash of the verified files}
  want_proven=${5:-}
  tmp=$(mktemp -d); ptmp=$(mktemp -d); trap 'rm -rf "$tmp" "$ptmp"' EXIT
  before=$(list_assets)
  download "$tmp" "$before"
  mv "$tmp"/ambit-proven-* "$ptmp"/ 2> /dev/null || true
  n=$(find "$tmp" -type f | wc -l)
  [ "$n" -eq "$expected_assets" ] || { echo "::error::the draft $tag has $n of $expected_assets files; not publishing it"; exit 1; }
  got=$(hash_dir "$tmp")
  [ "$got" = "$want" ] || { echo "::error::the files of the draft $tag changed after they were verified ($got, verified $want); not publishing it"; exit 1; }
  # The Ambit Proven report files: exactly the ones that the proven-report job uploaded (none when no hash is given).
  if [ -n "$(ls -A "$ptmp")" ]; then got_proven=$(hash_dir "$ptmp"); else got_proven=; fi
  [ "$got_proven" = "$want_proven" ] || { echo "::error::the ambit-proven-* files of the draft $tag are not the ones that were uploaded ('${got_proven:-none}', uploaded '${want_proven:-none}'); not publishing it"; exit 1; }
  # No asset was added, renamed or replaced while the files were downloaded and hashed.
  [ "$(list_assets)" = "$before" ] || { echo "::error::the assets of the draft $tag changed while they were checked; not publishing it"; exit 1; }
  latest=false
  case "$tag" in *-*) ;; *) [ "$highest" = true ] && latest=true ;; esac
  gh api -X PATCH "repos/$repo/releases/$id" -F draft=false -f make_latest="$latest" --jq '"published " + .html_url'
  ;;
*) echo "unknown command $cmd"; exit 1 ;;
esac
