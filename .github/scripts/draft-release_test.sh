#!/usr/bin/env bash
# Tests of draft-release.sh with a stub `gh api`. The stub serves the list of releases as JSON ($RELEASES), the assets of the draft
# (as many as $NASSETS, named f1, f2, ...; the content of a file is "content of <id>") and records every call.
# Nothing touches a network.
set -uo pipefail
cd "$(dirname "$0")/../.."
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT
mkdir "$W/bin"
export W GITHUB_REPOSITORY=craftsman-apps/ambit
cat > "$W/bin/gh" <<'EOF2'
#!/bin/bash
echo "$*" >> "$W/calls"
case "$*" in
  *"--paginate"*) echo "${RELEASES:-[]}" ;;
  *"-X PATCH"*) echo "published" ;;
  *"octet-stream"*) last=${*: -1}; echo "content of ${last##*/}" ;;
  *".assets[]"*)
    n=$(cat "$W/lists" 2> /dev/null || echo 0); echo $((n + 1)) > "$W/lists"
    for i in $(seq 1 "${NASSETS:-36}"); do
      # CHANGE_AFTER=1: the second listing has one asset under another name.
      if [ -n "${CHANGE_AFTER:-}" ] && [ "$n" -ge 1 ] && [ "$i" = 3 ]; then echo "$i renamed"; else echo "$i f$i"; fi
    done ;;
esac
EOF2
chmod +x "$W/bin/gh"
run() { : > "$W/calls"; rm -f "$W/lists"; PATH="$W/bin:$PATH" .github/scripts/draft-release.sh "$@" > "$W/out" 2>&1; }
want() { local rc=$?; [ "$rc" = "$2" ] && echo "ok   $1" || { echo "FAIL $1: exit $rc, want $2"; cat "$W/out"; fails=$((fails + 1)); }; }
rel() { printf '{"id":%s,"draft":%s,"tag_name":"%s"}' "$1" "$2" "$3"; }
DRAFT="[$(rel 7 true v0.9.0),$(rel 3 false v0.8.2)]"

# The expected hash: the files that the stub serves, written to a folder and hashed by the script itself.
mkdir "$W/want"; for i in $(seq 1 36); do echo "content of $i" > "$W/want/f$i"; done
HASH=$(.github/scripts/draft-release.sh hash "$W/want")
[[ $HASH =~ ^[0-9a-f]{64}$ ]] && echo "ok   hash of a folder" || { echo "FAIL hash of a folder: '$HASH'"; fails=$((fails + 1)); }
echo changed > "$W/want/f1"; [ "$(.github/scripts/draft-release.sh hash "$W/want")" != "$HASH" ] && echo "ok   the hash changes with a file" || { echo "FAIL hash did not change"; fails=$((fails + 1)); }

RELEASES="$DRAFT" run download v0.9.0 "$W/rel"; want "the assets of the draft are downloaded" 0
[ "$(.github/scripts/draft-release.sh hash "$W/rel")" = "$HASH" ] || { echo "FAIL the downloaded files differ"; fails=$((fails + 1)); }
RELEASES="$DRAFT" run download v0.8.2 "$W/rel2"; want "a published release is not downloaded as a draft" 1
RELEASES="$DRAFT" run download v0.9.1 "$W/rel3"; want "no release for the tag fails" 1
RELEASES="[$(rel 7 true v0.9.0),$(rel 8 true v0.9.0)]" run download v0.9.0 "$W/rel4"; want "two releases of one tag fail" 1
RELEASES='[{"id":9,"draft":true,"tag_name":"v0.9.0\" or true"}]' run download 'v0.9.0" or true' "$W/rel5"; want "a tag with a quote is data, not program text" 0
RELEASES="$DRAFT" run download 'v0.9.0" or true' "$W/rel6"; want "a tag with a quote does not select another release" 1

RELEASES="$DRAFT" run publish v0.9.0 true "$HASH"; want "a stable highest tag is published as the latest" 0
grep -q "make_latest=true" "$W/calls" && grep -q "draft=false" "$W/calls" || { echo "FAIL publish: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="$DRAFT" run publish v0.9.0 false "$HASH"; want "a stable tag that is not the highest is published, not latest" 0
grep -q "make_latest=false" "$W/calls" || { echo "FAIL not-highest must not be latest: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="[$(rel 7 true v0.9.0-rc.1)]" run publish v0.9.0-rc.1 true "$HASH"; want "a prerelease is never the latest" 0
grep -q "make_latest=false" "$W/calls" || { echo "FAIL a prerelease must not be latest: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="$DRAFT" NASSETS=35 run publish v0.9.0 true "$HASH"; want "a draft with a missing file is not published" 1
grep -q "PATCH" "$W/calls" && { echo "FAIL the incomplete draft was published"; fails=$((fails + 1)); }
RELEASES="$DRAFT" run publish v0.9.0 true "$(printf 'e%.0s' {1..64})"; want "a draft that changed after the check is not published" 1
grep -q "PATCH" "$W/calls" && { echo "FAIL the changed draft was published"; fails=$((fails + 1)); }
RELEASES="$DRAFT" CHANGE_AFTER=1 run publish v0.9.0 true "$HASH"; want "an asset renamed during the check stops the publication" 1
grep -q "PATCH" "$W/calls" && { echo "FAIL the changed draft was published"; fails=$((fails + 1)); }
RELEASES="$DRAFT" run publish v0.9.0 true; want "publish without the verified hash fails" 1
RELEASES="$DRAFT" run publish v0.8.2 true "$HASH"; want "a published release is not published again" 1
RELEASES="$DRAFT" run bogus v0.9.0; want "an unknown command fails" 1
[[ $fails == 0 ]] && echo "PASS draft-release_test" || exit 1
