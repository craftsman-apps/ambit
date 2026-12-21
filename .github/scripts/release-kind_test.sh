#!/usr/bin/env bash
# Tests release-kind.sh: patch tags (and their release candidates) are patch=true with the report of their own minor line, minor and
# major tags (and their release candidates) are patch=false, and a value that is not a release tag is refused with exit 2.
set -euo pipefail
cd "$(dirname "$0")/../.."
fail() { echo "FAIL: $*"; exit 1; }

# expect <tag> <patch> <proven_tag>: the three output lines, in order
expect() {
  local out want
  out=$(.github/scripts/release-kind.sh "$1") || fail "$1 was refused"
  want="patch=$2"$'\n'"proven_tag=$3"
  [[ "$out" == "$want"$'\n'notes=* ]] || fail "$1: got $(printf '%s' "$out" | tr '\n' '|'), want $want|notes=..."
}

expect v0.9.0 false v0.9.0
expect v0.9.0-rc.1 false v0.9.0
expect v0.10.0 false v0.10.0
expect v0.10.0-rc.4 false v0.10.0
expect v1.0.0 false v1.0.0
expect v1.0.0-rc.1 false v1.0.0
expect v1.2.0 false v1.2.0
expect v0.9.1 true v0.9.0
expect v0.9.1-rc.1 true v0.9.0
expect v0.10.2 true v0.10.0
expect v1.0.1 true v1.0.0
expect v1.2.10 true v1.2.0
expect v10.20.30 true v10.20.0
echo "ok   minor and major tags run Ambit Proven; patch tags and their release candidates do not"

# the notes: only a patch release has them, with the report of its own minor line and its link
[[ "$(.github/scripts/release-kind.sh v0.9.2 | sed -n 3p)" == "notes=Ambit Proven report: v0.9.0 (this patch release adds no new Proven run): https://ambitproject.dev/proven/v0.9.0" ]] \
  || fail "the notes of v0.9.2"
[[ "$(.github/scripts/release-kind.sh v0.10.0 | sed -n 3p)" == "notes=" ]] || fail "a minor release has no notes line text"
[[ "$(.github/scripts/release-kind.sh v0.10.0 | wc -l | tr -d ' ')" == 3 ]] || fail "three output lines expected"
echo "ok   the release notes of a patch release name the report of vX.Y.0 and its link"

# refused: not a release tag, leading zeros, no number, extra text, empty, and no argument
for bad in main v0.9 0.9.0 v0.9.0.1 v0.09.0 v0.9.01 v00.9.0 va.b.c "v0.9.1 " "v0.9.0;x" "v0.9.0-" "v0.9.0+build" "" "refs/tags/v0.9.0" $'v0.9.1\nv0.9.0'; do
  rc=0; .github/scripts/release-kind.sh "$bad" >/dev/null 2>&1 || rc=$?
  [ "$rc" = 2 ] || fail "'$bad' must be refused with exit 2, got $rc"
done
rc=0; .github/scripts/release-kind.sh >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] || fail "the tag argument is required (exit 2), got $rc"
echo "ok   a value that is not a release tag is refused (exit 2), so the release fails and nothing is built"

# the lines go into $GITHUB_OUTPUT as they are: every line is key=value
out=$(.github/scripts/release-kind.sh v0.9.1)
! printf '%s\n' "$out" | grep -qvE '^[a-z_]+=' || fail "every output line must be key=value"
echo "PASS release-kind_test"
