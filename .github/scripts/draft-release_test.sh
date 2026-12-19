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
  *"-X POST"*|*"-X DELETE"*) echo "ok" ;;
  *"octet-stream"*) last=${*: -1}; echo "content of ${last##*/}" ;;
  *".assets[]"*)
    n=$(cat "$W/lists" 2> /dev/null || echo 0); echo $((n + 1)) > "$W/lists"
    # PROVEN=2: the draft also holds two ambit-proven-* files (ids 101 and 102), uploaded by the proven-report job.
    for ((i = 1; i <= ${PROVEN:-0}; i++)); do echo "$((100 + i)) ambit-proven-0.9.0-r$i.json"; done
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
RELEASES="$DRAFT" PROVEN=2 run download v0.9.0 "$W/relp"; want "the report files are not downloaded with the release files" 0
[ "$(.github/scripts/draft-release.sh hash "$W/relp")" = "$HASH" ] && [ -z "$(ls "$W/relp" | grep ambit-proven)" ] || { echo "FAIL the report files were downloaded"; fails=$((fails + 1)); }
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
# The report files: counted and hashed apart from the 36 release files.
mkdir "$W/proven"; for i in 1 2; do echo "content of $((100 + i))" > "$W/proven/ambit-proven-0.9.0-r$i.json"; done
PHASH=$(.github/scripts/draft-release.sh hash "$W/proven")
RELEASES="$DRAFT" PROVEN=2 run publish v0.9.0 true "$HASH" "$PHASH"; want "a draft with its 36 files and the uploaded report files is published" 0
grep -q "make_latest=true" "$W/calls" || { echo "FAIL publish with report files: $(cat "$W/calls")"; fails=$((fails + 1)); }
RELEASES="$DRAFT" PROVEN=2 run publish v0.9.0 true "$HASH"; want "report files that nobody uploaded stop the publication" 1
RELEASES="$DRAFT" run publish v0.9.0 true "$HASH" "$PHASH"; want "report files that are gone stop the publication" 1
RELEASES="$DRAFT" PROVEN=2 run publish v0.9.0 true "$HASH" "$(printf 'e%.0s' {1..64})"; want "report files that changed stop the publication" 1
grep -q "PATCH" "$W/calls" && { echo "FAIL the changed report files were published"; fails=$((fails + 1)); }
RELEASES="$DRAFT" run publish v0.9.0 true; want "publish without the verified hash fails" 1

# upload: each file is posted as an asset of the draft; a file of an earlier attempt is deleted first.
mkdir "$W/up"; echo one > "$W/up/ambit-proven-0.9.0.json"; echo two > "$W/up/ambit-proven-0.9.0-runner.json"
RELEASES="$DRAFT" run upload v0.9.0 "$W/up"; want "the report files are uploaded to the draft" 0
[ "$(grep -c -- '-X POST https://uploads.github.com/repos/craftsman-apps/ambit/releases/7/assets?name=ambit-proven-' "$W/calls")" = 2 ] || { echo "FAIL upload calls: $(cat "$W/calls")"; fails=$((fails + 1)); }
grep -q -- "-X DELETE" "$W/calls" && { echo "FAIL a first upload deleted something"; fails=$((fails + 1)); }
mkdir "$W/up2"; echo again > "$W/up2/ambit-proven-0.9.0-r1.json"
RELEASES="$DRAFT" PROVEN=2 run upload v0.9.0 "$W/up2"; want "a re-run uploads again" 0
# A re-run deletes every earlier ambit-proven-* file (101 is replaced, 102 is no longer written) and no release file.
{ grep -q -- "-X DELETE repos/craftsman-apps/ambit/releases/assets/101" "$W/calls" && grep -q -- "-X DELETE repos/craftsman-apps/ambit/releases/assets/102" "$W/calls" \
  && [ "$(grep -c -- '-X DELETE' "$W/calls")" = 2 ]; } || { echo "FAIL a re-run deletes the earlier ambit-proven-* files and nothing else: $(cat "$W/calls")"; fails=$((fails + 1)); }
echo x > "$W/up/checksums.txt"
RELEASES="$DRAFT" run upload v0.9.0 "$W/up"; want "a file that is not ambit-proven-* is refused" 1
mkdir "$W/empty"; RELEASES="$DRAFT" run upload v0.9.0 "$W/empty"; want "an empty folder is refused" 1
RELEASES="$DRAFT" run upload v0.8.2 "$W/up"; want "a published release gets no upload" 1
RELEASES="$DRAFT" run publish v0.8.2 true "$HASH"; want "a published release is not published again" 1
RELEASES="$DRAFT" run bogus v0.9.0; want "an unknown command fails" 1
[[ $fails == 0 ]] && echo "PASS draft-release_test" || exit 1
