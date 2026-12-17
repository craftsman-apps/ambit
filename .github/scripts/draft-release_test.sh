#!/usr/bin/env bash
# Tests of draft-release.sh with a stub `gh api` that answers what the jq filters of the script would print.
# Nothing touches a network.
set -uo pipefail
cd "$(dirname "$0")/../.."
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT
mkdir "$W/bin"
export W GITHUB_REPOSITORY=craftsman-apps/ambit
# $RELEASES: the lines "<id> <draft>" of the releases of the tag; $NASSETS: how many files the draft holds.
cat > "$W/bin/gh" <<'EOF2'
#!/bin/bash
echo "$*" >> "$W/calls"
case "$*" in
  *"--paginate"*) [ -z "${RELEASES:-}" ] || printf '%s\n' "$RELEASES" ;;
  *"-X PATCH"*) echo "published" ;;
  *"octet-stream"*) echo "content of ${@: -1}" ;;
  *"| length"*) echo "${NASSETS:-36}" ;;
  *".assets[]"*) echo "11 a.txt"; echo "12 a.txt.sigstore.json" ;;
esac
EOF2
chmod +x "$W/bin/gh"
run() { : > "$W/calls"; PATH="$W/bin:$PATH" .github/scripts/draft-release.sh "$@" > "$W/out" 2>&1; }
want() { local rc=$?; [ "$rc" = "$2" ] && echo "ok   $1" || { echo "FAIL $1: exit $rc, want $2"; cat "$W/out"; fails=$((fails + 1)); }; }

RELEASES="7 true" run download v0.9.0 "$W/rel"; want "the assets of the draft are downloaded" 0
[ -s "$W/rel/a.txt" ] && [ -s "$W/rel/a.txt.sigstore.json" ] || { echo "FAIL the files were not written"; fails=$((fails + 1)); }
RELEASES="7 false" run download v0.9.0 "$W/rel2"; want "a published release is not downloaded as a draft" 1
RELEASES="" run download v0.9.0 "$W/rel3"; want "no release at all fails" 1
RELEASES=$'7 true\n8 true' run download v0.9.0 "$W/rel4"; want "two drafts fail" 1

RELEASES="7 true" run publish v0.9.0 true; want "a stable highest tag is published as the latest" 0
grep -q "make_latest=true" "$W/calls" && grep -q "draft=false" "$W/calls" || { echo "FAIL publish: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="7 true" run publish v0.9.0 false; want "a stable tag that is not the highest is published, not latest" 0
grep -q "make_latest=false" "$W/calls" || { echo "FAIL not-highest must not be latest: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="7 true" run publish v0.9.0-rc.1 true; want "a prerelease is never the latest" 0
grep -q "make_latest=false" "$W/calls" || { echo "FAIL a prerelease must not be latest: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="7 true" NASSETS=35 run publish v0.9.0 true; want "a draft with a missing file is not published" 1
grep -q "PATCH" "$W/calls" && { echo "FAIL the incomplete draft was published"; fails=$((fails + 1)); }
RELEASES="7 false" run publish v0.9.0 true; want "a published release is not published again" 1
RELEASES="7 true" run bogus v0.9.0; want "an unknown command fails" 1
[[ $fails == 0 ]] && echo "PASS draft-release_test" || exit 1
