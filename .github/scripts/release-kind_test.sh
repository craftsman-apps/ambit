#!/usr/bin/env bash
# Tests release-kind.sh. By its name a tag with a patch number that is not 0 is a patch release; it skips Ambit Proven (patch=true) only
# when its commit is on main AND the release vX.Y.0 is published, immutable, made by github-actions[bot] and has the asset
# ambit-proven-X.Y.0.json. Otherwise patch=false.
# A value that is not a release tag is refused with exit 2. Git and gh are real git (a temporary repository) and a fake gh.
set -euo pipefail
cd "$(dirname "$0")/../.."
script=$PWD/.github/scripts/release-kind.sh
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*"; exit 1; }

# ---- the name of the tag (--tag-only): expect <tag> <patch> <proven_tag>
expect() {
  local out want
  out=$("$script" "$1" --tag-only) || fail "$1 was refused"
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
echo "ok   by name: minor and major tags run Ambit Proven; patch tags and their release candidates do not"

[[ "$("$script" v0.9.2 --tag-only | sed -n 3p)" == "notes=Ambit Proven report: v0.9.0 (this patch release adds no new Proven run): https://ambitproject.dev/proven/v0.9.0" ]] || fail "the notes of v0.9.2"
[[ "$("$script" v0.10.0 --tag-only | sed -n 3p)" == "notes=" ]] || fail "a minor release has no notes text"
[[ "$("$script" v0.10.0 --tag-only | wc -l | tr -d ' ')" == 3 ]] || fail "three output lines expected"
echo "ok   the release notes of a patch release name the report of vX.Y.0 and its link"

for bad in main v0.9 0.9.0 v0.9.0.1 v0.09.0 v0.9.01 v00.9.0 va.b.c "v0.9.1 " "v0.9.0;x" "v0.9.0-" "v0.9.0+build" "" "refs/tags/v0.9.0" $'v0.9.1\nv0.9.0'; do
  rc=0; "$script" "$bad" --tag-only >/dev/null 2>&1 || rc=$?
  [ "$rc" = 2 ] || fail "'$bad' must be refused with exit 2, got $rc"
done
for badarg in "" main abc 0123456789012345678901234567890123456789x A123456789012345678901234567890123456789; do
  rc=0; "$script" v0.9.1 "$badarg" >/dev/null 2>&1 || rc=$?
  [ "$rc" = 2 ] || fail "the second argument '$badarg' must be refused with exit 2, got $rc"
done
rc=0; "$script" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] || fail "no argument is a usage error (exit 2), got $rc"
echo "ok   a value that is not a release tag, or a second argument that is not a full commit ID or --tag-only, is refused (exit 2)"

# ---- the commit and the release (a temporary repository and a fake gh)
repo=$tmp/repo; git init -q "$repo"; cd "$repo"
git config user.email t@example.invalid; git config user.name t
git commit -q --allow-empty -m one; on_main=$(git rev-parse HEAD)
git commit -q --allow-empty -m two; tip=$(git rev-parse HEAD)
git update-ref refs/remotes/origin/main "$on_main"          # main knows commit one only
git checkout -q -b release-0.9; git commit -q --allow-empty -m backport; only_branch=$(git rev-parse HEAD)
mkdir "$tmp/bin"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
# fake: gh release view <tag> --json isDraft,isImmutable,author,assets --jq <expr>
# (the answer is chosen by GH_RELEASE: published, draft, noasset, mutable, person, none, broken)
[[ "$1 $2 $4" == "release view --json" ]] || { echo "unexpected gh call: $*" >&2; exit 9; }
bot='{"login":"github-actions[bot]"}'
case "${GH_RELEASE:-none}" in
  published) json='{"isDraft":false,"isImmutable":true,"author":'"$bot"',"assets":[{"name":"ambit-proven-0.9.0.json"},{"name":"ambit-proven-0.9.0-scan-summary.json"}]}' ;;
  draft)     json='{"isDraft":true,"isImmutable":false,"author":'"$bot"',"assets":[{"name":"ambit-proven-0.9.0.json"}]}' ;;
  noasset)   json='{"isDraft":false,"isImmutable":true,"author":'"$bot"',"assets":[{"name":"ambit-proven-0.9.0-runner.json"},{"name":"checksums.txt"}]}' ;;
  mutable)   json='{"isDraft":false,"isImmutable":false,"author":'"$bot"',"assets":[{"name":"ambit-proven-0.9.0.json"}]}' ;;
  person)    json='{"isDraft":false,"isImmutable":true,"author":{"login":"some-maintainer"},"assets":[{"name":"ambit-proven-0.9.0.json"}]}' ;;
  noauthor)  json='{"isDraft":false,"isImmutable":true,"author":null,"assets":[{"name":"ambit-proven-0.9.0.json"}]}' ;;
  none)      echo "release not found" >&2; exit 1 ;;
  broken)    echo "HTTP 502" >&2; exit 1 ;;
esac
[[ "$5 $6" == "isDraft,isImmutable,author,assets --jq" ]] || { echo "unexpected gh arguments: $*" >&2; exit 9; }
printf '%s' "$json" | jq -r "$7"
GH
chmod +x "$tmp/bin/gh"
export PATH="$tmp/bin:$PATH"

kind() { "$script" "$@" 2>"$tmp/err"; }   # stdout; stderr (the reason) in $tmp/err
patch_of() { kind "$@" | sed -n 1p; }

GH_RELEASE=published; export GH_RELEASE
[[ "$(patch_of v0.9.1 "$on_main")" == patch=true ]] || fail "a patch tag on main, with the published report, must be patch=true"
[[ "$(patch_of v0.9.1-rc.1 "$on_main")" == patch=true ]] || fail "a patch release candidate on main must be patch=true"
[[ "$(kind v0.9.1 "$on_main" | sed -n 3p)" == notes=Ambit\ Proven\ report:\ v0.9.0* ]] || fail "the notes of a patch release"
echo "ok   a patch tag on main with the published report of vX.Y.0: patch=true"

[[ "$(patch_of v0.9.1 "$only_branch")" == patch=false ]] || fail "a patch tag on a release branch only must run the full proof"
grep -q "is not on main" "$tmp/err" || fail "the reason (not on main) must be on stderr: $(cat "$tmp/err")"
[[ "$(kind v0.9.1 "$only_branch" | sed -n 3p)" == notes= ]] || fail "patch=false has no notes"
[[ "$(patch_of v0.9.1 "$tip")" == patch=false ]] || fail "a commit that main does not contain must run the full proof"
echo "ok   a patch tag whose commit is not on main: patch=false (the full release run)"

for state in draft noasset mutable person noauthor none broken; do
  GH_RELEASE=$state
  [[ "$(patch_of v0.9.1 "$on_main")" == patch=false ]] || fail "a patch tag with the release vX.Y.0 in state '$state' must be patch=false"
  grep -q "not a published, immutable release of github-actions\[bot\] with the asset ambit-proven-0.9.0.json" "$tmp/err" || fail "the reason ($state): $(cat "$tmp/err")"
done
GH_RELEASE=published
echo "ok   a patch tag without a published, immutable vX.Y.0 of github-actions[bot] that has ambit-proven-X.Y.0.json (draft, no asset, not immutable, other author, no author, no release, gh error): patch=false"

# the line of the tag decides which release is asked for: v0.10.1 asks for v0.10.0 (the fake only knows v0.9.0's asset name)
[[ "$(patch_of v0.10.1 "$on_main")" == patch=false ]] || fail "v0.10.1 needs the asset ambit-proven-0.10.0.json, not the one of 0.9.0"
echo "ok   the asset of the tag's own minor line is the one that counts"

# a minor or major tag never skips Ambit Proven, whatever main and the release say
for t in v0.10.0 v1.0.0 v0.9.0-rc.2; do
  [[ "$(patch_of "$t" "$on_main")" == patch=false ]] || fail "$t must be patch=false"
done
echo "ok   minor and major tags: patch=false"
echo "PASS release-kind_test"
