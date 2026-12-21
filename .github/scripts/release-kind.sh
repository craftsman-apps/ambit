#!/usr/bin/env bash
# The kind of a release tag (release.yml job `kind`). Ambit Proven (the release run on a kind cluster, the attack tests and the
# measurements, and the Ambit Proven report) runs only for a minor or major release; a patch release does not run it.
#   .github/scripts/release-kind.sh <tag> <full commit ID of the tag>     (what the workflow runs; needs git and gh)
#   .github/scripts/release-kind.sh <tag> --tag-only                      (the name of the tag only; for tests)
# prints these lines, to be appended to $GITHUB_OUTPUT:
#   patch=true|false   true only for a patch release that may skip Ambit Proven (see below)
#   proven_tag=vX.Y.0  the tag whose Ambit Proven report applies to this release (the one of its own minor line)
#   notes=...          the first lines of the release notes of a patch release (empty when patch=false)
# A tag whose patch number is not 0 (v0.9.1, v0.9.1-rc.1) is a patch release by its name. It skips Ambit Proven (patch=true) only when
# BOTH hold, and otherwise patch=false, so it runs the full release run like a minor release:
#   1. the tagged commit is on main (git merge-base --is-ancestor <commit> origin/main). main passes the merge queue and its required checks; the
#      release-X.Y branches have no required check, so a commit that is only on a release branch has no other proof of its tests;
#   2. the release vX.Y.0 is published (not a draft), is immutable, was created by github-actions[bot] (the release workflow, not a person
#      with write access) and has the asset ambit-proven-X.Y.0.json: the report that the notes point to exists and was not put there by hand.
# When git or gh cannot answer, the answer is patch=false (the stricter path), with the reason on stderr.
# A tag that is not vX.Y.Z or vX.Y.Z-<prerelease> (numbers without leading zeros) is refused with exit 2: the caller fails, so
# nothing is built. The decision is only here; no workflow job decides it with its own pattern.
set -euo pipefail
tag=${1:-}
arg=${2:-}
usage="usage: release-kind.sh <release tag> <full commit ID | --tag-only>"
num='0|[1-9][0-9]*'
[[ $tag =~ ^v($num)\.($num)\.($num)(-[0-9A-Za-z.-]+)?$ ]] || { echo "release-kind: $usage; not a release tag (vX.Y.Z or vX.Y.Z-..., numbers without leading zeros): '$tag'" >&2; exit 2; }
major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}
[[ $arg == --tag-only || $arg =~ ^[0-9a-f]{40}$ ]] || { echo "release-kind: $usage; not a full commit ID: '$arg'" >&2; exit 2; }
proven_tag="v$major.$minor.0"

patch_release=false
if [ "$patch" != 0 ]; then
  patch_release=true
  if [ "$arg" != --tag-only ]; then
    if ! git merge-base --is-ancestor "$arg" origin/main 2> /dev/null; then
      echo "release-kind: $tag is a patch tag, but commit $arg is not on main: the full release run is needed" >&2
      patch_release=false
    else
      want="ambit-proven-${proven_tag#v}.json"
      info=$(gh release view "$proven_tag" --json isDraft,isImmutable,author,assets --jq '[.isDraft, .isImmutable, .author.login, ([.assets[].name] | index("'"$want"'") != null)] | @tsv' 2> /dev/null) || info=""
      if [ "$info" != $'false\ttrue\tgithub-actions[bot]\ttrue' ]; then
        echo "release-kind: $tag is a patch tag, but $proven_tag is not a published, immutable release of github-actions[bot] with the asset $want (answer: '${info:-none}'): the full release run is needed" >&2
        patch_release=false
      fi
    fi
  fi
fi
if [ "$patch_release" = true ]; then
  echo "patch=true"
  echo "proven_tag=$proven_tag"
  echo "notes=Ambit Proven report: $proven_tag (this patch release adds no new Proven run): https://ambitproject.dev/proven/$proven_tag"
else
  echo "patch=false"
  echo "proven_tag=$proven_tag"
  echo "notes="
fi
