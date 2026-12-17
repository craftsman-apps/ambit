#!/usr/bin/env bash
# Tests proof-find.sh with recorded `gh run list` output (a fake gh in PATH): no matching run stops the release with a
# message, a matching run passes, the newest of two matching runs wins, a title of another commit does not match.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
# recorded: gh run list --workflow release-proof.yml --status success --limit 100 --json databaseId,displayTitle,createdAt,headBranch
[[ "$*" == "run list --workflow release-proof.yml --status success --limit 100 --json databaseId,displayTitle,createdAt,headBranch" ]] || { echo "unexpected gh call: $*" >&2; exit 9; }
cat "$GH_RECORDED"
GH
chmod +x "$tmp/bin/gh"
export PATH="$tmp/bin:$PATH"
A=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
B=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
export GH_RECORDED="$tmp/runs.json"

echo '[]' > "$GH_RECORDED"
if out=$(.github/scripts/proof-find.sh "$A" 2>&1); then echo "FAIL: no run must stop the release"; exit 1; fi
[[ "$out" == *"no successful run of release-proof.yml for $A"* && "$out" == *"gh workflow run release-proof.yml -f ref=$A"* ]] || { echo "FAIL: message: $out"; exit 1; }
echo "ok   no run: the release stops, and the message says how to start one"

cat > "$GH_RECORDED" <<JSON
[{"databaseId":101,"displayTitle":"release-proof $B","createdAt":"2026-12-17T01:00:00Z","headBranch":"main"},
 {"databaseId":102,"displayTitle":"release-proof ${A:0:12}","createdAt":"2026-12-17T02:00:00Z","headBranch":"main"},
 {"databaseId":103,"displayTitle":"Some other workflow run","createdAt":"2026-12-17T03:00:00Z","headBranch":"main"}]
JSON
if .github/scripts/proof-find.sh "$A" >/dev/null 2>&1; then echo "FAIL: a run of another commit or a short ID must not match"; exit 1; fi
echo "ok   runs of another commit, a short ID or another title do not match"

cat > "$GH_RECORDED" <<JSON
[{"databaseId":101,"displayTitle":"release-proof $B","createdAt":"2026-12-17T01:00:00Z","headBranch":"main"},
 {"databaseId":104,"displayTitle":"release-proof $A","createdAt":"2026-12-17T02:00:00Z","headBranch":"main"},
 {"databaseId":105,"displayTitle":"release-proof $A","createdAt":"2026-12-17T05:00:00Z","headBranch":"main"}]
JSON
[[ "$(.github/scripts/proof-find.sh "$A")" == 105 ]] || { echo "FAIL: the newest matching run must win"; exit 1; }
[[ "$(.github/scripts/proof-find.sh "$B")" == 101 ]] || { echo "FAIL: the run of the other commit"; exit 1; }
echo "ok   a matching run passes; the newest one wins"

# a run of the workflow file of another branch does not count, however it is named; a release branch does
cat > "$GH_RECORDED" <<JSON
[{"databaseId":201,"displayTitle":"release-proof $A","createdAt":"2026-12-17T06:00:00Z","headBranch":"pueding/some-branch"}]
JSON
if .github/scripts/proof-find.sh "$A" >/dev/null 2>&1; then echo "FAIL: a run started on another branch must not open a release"; exit 1; fi
sed -i.bak 's|pueding/some-branch|release-0.9|' "$GH_RECORDED"
[[ "$(.github/scripts/proof-find.sh "$A")" == 201 ]] || { echo "FAIL: a run started on a release branch must count"; exit 1; }
echo "ok   only a run started on main or on a release branch counts"

if .github/scripts/proof-find.sh "main" >/dev/null 2>&1; then echo "FAIL: a branch name is not a commit ID"; exit 1; fi
echo "ok   a value that is not a full commit ID is refused"
echo "PASS proof-find_test"
