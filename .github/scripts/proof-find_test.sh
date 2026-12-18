#!/usr/bin/env bash
# Tests proof-find.sh with recorded `gh run list` output and recorded workflow file blob IDs (a fake gh in PATH): no matching
# run stops the release with a message, a matching run passes, the newest matching run wins, a title of another commit does
# not match, only main or the release branch of the tag's own line counts, and a run whose workflow file differs from the one
# the tagged commit ships does not count.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
repo=$(git rev-parse --show-toplevel)
want_sha=$(git hash-object .github/workflows/release-proof.yml)
mkdir "$tmp/bin"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
if [[ "$1 $2" == "run list" ]]; then
  [[ "$*" == "run list --workflow release-proof.yml --status success --limit 100 --json databaseId,displayTitle,createdAt,headBranch,headSha" ]] || { echo "unexpected gh call: $*" >&2; exit 9; }
  cat "$GH_RECORDED"
elif [[ "$1 $2" == "api repos/craftsman-apps/ambit/contents/.github/workflows/release-proof.yml?ref="* ]]; then
  ref=${2##*?ref=}
  if [[ " ${GH_GOOD_SHAS:-} " == *" $ref "* ]]; then echo "$GH_WANT_SHA"; else echo "0000000000000000000000000000000000000000"; fi
else
  echo "unexpected gh call: $*" >&2; exit 9
fi
GH
chmod +x "$tmp/bin/gh"
export PATH="$tmp/bin:$PATH"
export GITHUB_REPOSITORY=craftsman-apps/ambit GH_WANT_SHA="$want_sha"
A=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
B=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
C=cccccccccccccccccccccccccccccccccccccccc
export GH_RECORDED="$tmp/runs.json"
export GH_GOOD_SHAS="$A $B $C"
TAG=v0.9.0

echo '[]' > "$GH_RECORDED"
if out=$(.github/scripts/proof-find.sh "$A" "$TAG" 2>&1); then echo "FAIL: no run must stop the release"; exit 1; fi
[[ "$out" == *"no successful run of release-proof.yml for $A"* && "$out" == *"gh workflow run release-proof.yml -f ref=$A"* ]] || { echo "FAIL: message: $out"; exit 1; }
echo "ok   no run: the release stops, and the message says how to start one"

cat > "$GH_RECORDED" <<JSON
[{"databaseId":101,"displayTitle":"release-proof $B","createdAt":"2026-12-17T01:00:00Z","headBranch":"main","headSha":"$B"},
 {"databaseId":102,"displayTitle":"release-proof ${A:0:12}","createdAt":"2026-12-17T02:00:00Z","headBranch":"main","headSha":"$A"},
 {"databaseId":103,"displayTitle":"Some other workflow run","createdAt":"2026-12-17T03:00:00Z","headBranch":"main","headSha":"$A"}]
JSON
if .github/scripts/proof-find.sh "$A" "$TAG" >/dev/null 2>&1; then echo "FAIL: a run of another commit or a short ID must not match"; exit 1; fi
echo "ok   runs of another commit, a short ID or another title do not match"

cat > "$GH_RECORDED" <<JSON
[{"databaseId":101,"displayTitle":"release-proof $B","createdAt":"2026-12-17T01:00:00Z","headBranch":"main","headSha":"$B"},
 {"databaseId":104,"displayTitle":"release-proof $A","createdAt":"2026-12-17T02:00:00Z","headBranch":"main","headSha":"$A"},
 {"databaseId":105,"displayTitle":"release-proof $A","createdAt":"2026-12-17T05:00:00Z","headBranch":"main","headSha":"$A"}]
JSON
[[ "$(.github/scripts/proof-find.sh "$A" "$TAG")" == 105 ]] || { echo "FAIL: the newest matching run must win"; exit 1; }
[[ "$(.github/scripts/proof-find.sh "$B" "$TAG")" == 101 ]] || { echo "FAIL: the run of the other commit"; exit 1; }
echo "ok   a matching run passes; the newest one wins"

# only main and the release branch of the tag's own line count
cat > "$GH_RECORDED" <<JSON
[{"databaseId":201,"displayTitle":"release-proof $A","createdAt":"2026-12-17T06:00:00Z","headBranch":"pueding/some-branch","headSha":"$A"},
 {"databaseId":202,"displayTitle":"release-proof $A","createdAt":"2026-12-17T07:00:00Z","headBranch":"release-0.8","headSha":"$A"}]
JSON
if .github/scripts/proof-find.sh "$A" "$TAG" >/dev/null 2>&1; then echo "FAIL: a run started on another branch or on release-0.8 for v0.9.0 must not open the release"; exit 1; fi
sed -i.bak 's|release-0.8|release-0.9|' "$GH_RECORDED"
[[ "$(.github/scripts/proof-find.sh "$A" "$TAG")" == 202 ]] || { echo "FAIL: a run started on release-0.9 must count for v0.9.0"; exit 1; }
[[ "$(.github/scripts/proof-find.sh "$A" "v0.9.0-rc.1")" == 202 ]] || { echo "FAIL: a prerelease tag v0.9.0-rc.1 accepts release-0.9"; exit 1; }
if .github/scripts/proof-find.sh "$A" "v0.8.4" >/dev/null 2>&1; then echo "FAIL: release-0.9 must not count for v0.8.4"; exit 1; fi
echo "ok   only a run started on main or on the release branch of the tag's own line counts (prereleases included)"

# the run's workflow file must be the one the tagged commit ships
export GH_GOOD_SHAS="$B"
cat > "$GH_RECORDED" <<JSON
[{"databaseId":301,"displayTitle":"release-proof $A","createdAt":"2026-12-17T08:00:00Z","headBranch":"release-0.9","headSha":"$A"}]
JSON
if out=$(.github/scripts/proof-find.sh "$A" "$TAG" 2>&1); then echo "FAIL: a run with another workflow file must not count"; exit 1; fi
[[ "$out" == *"changed workflow file does not count"* && "$out" == *"301 (release-0.9 at $A)"* ]] || { echo "FAIL: mismatch message: $out"; exit 1; }
echo "ok   a run whose workflow file differs from the tagged commit's does not count"
cat > "$GH_RECORDED" <<JSON
[{"databaseId":301,"displayTitle":"release-proof $A","createdAt":"2026-12-17T08:00:00Z","headBranch":"release-0.9","headSha":"$A"},
 {"databaseId":302,"displayTitle":"release-proof $A","createdAt":"2026-12-17T07:00:00Z","headBranch":"main","headSha":"$B"}]
JSON
[[ "$(.github/scripts/proof-find.sh "$A" "$TAG")" == 302 ]] || { echo "FAIL: an older run with the tagged commit's workflow file counts when the newest one does not"; exit 1; }
echo "ok   the newest run with the tagged commit's workflow file is taken"

if .github/scripts/proof-find.sh "main" "$TAG" >/dev/null 2>&1; then echo "FAIL: a branch name is not a commit ID"; exit 1; fi
if .github/scripts/proof-find.sh "$A" "main" >/dev/null 2>&1; then echo "FAIL: a branch name is not a release tag"; exit 1; fi
if .github/scripts/proof-find.sh "$A" >/dev/null 2>&1; then echo "FAIL: the release tag argument is required"; exit 1; fi
echo "ok   a value that is not a full commit ID or not a release tag is refused, and the release tag is required"
echo "PASS proof-find_test"
