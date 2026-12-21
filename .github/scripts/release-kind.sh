#!/usr/bin/env bash
# The kind of a release tag (release.yml job `kind`, scan.yml). Ambit Proven (the release run on a kind cluster, the attack tests and
# the measurements, and the Ambit Proven report) runs only for a minor or major release; a patch release does not run it.
#   .github/scripts/release-kind.sh v0.10.0
# prints these lines, to be appended to $GITHUB_OUTPUT:
#   patch=true|false   true when the patch number is not 0 (v0.9.1, v0.9.1-rc.1); false for v0.10.0, v1.0.0 and their -rc.N tags
#   proven_tag=vX.Y.0  the tag whose Ambit Proven report applies to this release (the one of its own minor line)
#   notes=...          the first lines of the release notes of a patch release (empty for a minor or major release)
# A tag that is not vX.Y.Z or vX.Y.Z-<prerelease> (numbers without leading zeros) is refused with exit 2: the caller fails, so
# nothing is built. The decision is only here; no workflow job decides it with its own pattern.
set -euo pipefail
tag=${1:-}
num='0|[1-9][0-9]*'
[[ $tag =~ ^v($num)\.($num)\.($num)(-[0-9A-Za-z.-]+)?$ ]] || { echo "release-kind: usage: release-kind.sh <release tag>; not a release tag (vX.Y.Z or vX.Y.Z-..., numbers without leading zeros): '$tag'" >&2; exit 2; }
major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}
proven_tag="v$major.$minor.0"
if [ "$patch" = 0 ]; then
  echo "patch=false"
  echo "proven_tag=$proven_tag"
  echo "notes="
else
  echo "patch=true"
  echo "proven_tag=$proven_tag"
  echo "notes=Ambit Proven report: $proven_tag (this patch release adds no new Proven run): https://ambitproject.dev/proven/$proven_tag"
fi
