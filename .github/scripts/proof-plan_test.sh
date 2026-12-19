#!/usr/bin/env bash
# Tests proof-plan.sh in a temporary git repository with recorded `gh release view` answers: the candidate commit must be
# on main, a release branch or the workflow's branch; the previous release is the highest stable tag (of the release
# branch's own line) with a published release, not the candidate itself; the attack tests are switched on only when the
# candidate has their files and ci.yml at the workflow revision uploads their records.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
[[ "$1 $2" == "release view" ]] || { echo "unexpected gh call: $*" >&2; exit 9; }
tag=$3
if grep -qx "$tag published" "$GH_RELEASES"; then echo false
elif grep -qx "$tag draft" "$GH_RELEASES"; then echo true
else exit 1; fi
GH
chmod +x "$tmp/bin/gh"
export PATH="$tmp/bin:$PATH"
export GH_RELEASES="$tmp/releases"
repo="$tmp/repo"; mkdir -p "$repo/.github/workflows" "$repo/.github/scripts" "$repo/test" "$repo/hack"
cd "$repo"
git init -q -b main; git config user.email test@example.com; git config user.name test
cp "$root/.github/scripts/highest-tag.sh" "$root/.github/scripts/proof-plan.sh" .github/scripts/
cat > .github/workflows/ci.yml <<'YAML'
name: ci
jobs:
  build:
    steps:
      - uses: actions/upload-artifact@0000000000000000000000000000000000000000
        with:
          name: images
          path: images.tar
YAML
printf 'W=tmp\n' > test/lib.sh
commit() { git add -A; git commit -qm "$1"; git rev-parse HEAD; }
echo 0 > f0; c0=$(commit c0); git tag v0.8.2 "$c0"
echo 1 > f1; c1=$(commit c1); git tag v0.8.3 "$c1"
echo 2 > f2; c2=$(commit c2); git tag v0.9.0 "$c2"; git tag v0.9.5 "$c2"
echo 3 > f3; c3=$(commit c3); git tag v1.0.0 "$c3"
git checkout -q -b rel08 "$c1"; echo r > rel.txt; b1=$(commit b1); git tag v0.8.4 "$b1"
git checkout -q main; echo 4 > f4; echo '{"cases":[]}' > cases.tmp; mkdir -p test/attack
mv cases.tmp test/attack/cases.json; printf '#!/bin/sh\n' > hack/attack-go.sh; chmod +x hack/attack-go.sh; printf 'pass\n' > hack/attack-report.py
# The real AP7 layout: the recorder lives in test/lib-attack.sh, and test/lib.sh sources it.
printf 'W=tmp\nsource "$(dirname "$0")/lib-attack.sh"\n' > test/lib.sh
printf 'export AMBIT_ATTACK_DIR=tmp\n' > test/lib-attack.sh
c4=$(commit c4)
cat >> .github/workflows/ci.yml <<'YAML'
      - uses: actions/upload-artifact@0000000000000000000000000000000000000000
        with:
          name: attack-e2e
          path: ${{ env.AMBIT_ATTACK_DIR }}
YAML
c5=$(commit c5)
# Report tools present but the recorder not sourced by test/lib.sh: the plan must fail, not skip the suite.
printf 'W=tmp\n' > test/lib.sh
c_bad=$(commit inconsistent-recorder)
c_bad_main=$c_bad
git update-ref refs/remotes/origin/main "$c5"
git checkout -q main
git reset -q --hard "$c5"
git checkout -q -b other "$c0"; echo o > other.txt; co=$(commit other)
git update-ref refs/remotes/origin/main "$c5"
git update-ref refs/remotes/origin/release-0.8 "$b1"
git update-ref refs/remotes/origin/pueding/branch "$co"
cat > "$GH_RELEASES" <<'X'
v0.8.2 published
v0.8.3 published
v0.8.4 published
v0.9.0 published
v1.0.0 published
X
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
run() { # run <want rc> <label> <sha> [VAR=value...]
  local want=$1 label=$2 sha=$3; shift 3
  git checkout -q "$sha" 2>/dev/null || true
  local rc=0
  : > "$tmp/out"; : > "$tmp/summary"
  env GITHUB_OUTPUT="$tmp/out" GITHUB_STEP_SUMMARY="$tmp/summary" REF="$sha" "$@" .github/scripts/proof-plan.sh > "$tmp/stdout" 2>&1 || rc=$?
  if [ "$rc" != "$want" ]; then cat "$tmp/stdout"; bad "$label: want exit $want, got $rc"; return 1; fi
  return 0
}
val() { sed -n "s/^$1=//p" "$tmp/out"; }
has() { grep -qF "$1" "$tmp/stdout"; }

# candidate c3 on main: tags not on it; v0.9.5 has no published release; v1.0.0 is on the candidate itself
if run 0 "candidate on main" "$c3" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c3"; then
  [[ "$(val sha)" == "$c3" && "$(val previous)" == "v0.9.0" && "$(val attack)" == false ]] || bad "candidate on main: outputs $(cat "$tmp/out")"
  has "v0.9.5 has no published release" && has "attack tests: false" || bad "candidate on main: notices"
  grep -q "previous release v0.9.0" "$tmp/summary" || bad "candidate on main: step summary"
  ok "candidate on main: the highest published stable tag that is not on it is the previous release; the attack tests are off without their files"
fi
# explicit previous release must exist, be published, not be the candidate itself
for p in "v9.9.9:does not exist" "v1.0.0:is the candidate commit itself" "v0.9.5:no published GitHub release"; do
  tag=${p%%:*}
  run 1 "explicit" "$c3" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c3" PREVIOUS="$tag" || true
  has "${p#*:}" || bad "explicit previous $tag: reason"
done
ok "an explicit previous release that does not exist, has no published release or is the candidate itself fails"
if run 0 "explicit ok" "$c3" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c3" PREVIOUS=v0.8.3; then
  [[ "$(val previous)" == "v0.8.3" ]] || bad "explicit previous v0.8.3: $(cat "$tmp/out")"
  ok "an explicit published previous release passes"
fi
# on a release-0.8 branch the previous release is of that line, not a newer release of another line
if run 0 "release branch" "$b1" GITHUB_REF=refs/heads/release-0.8 WORKFLOW_SHA="$b1"; then
  [[ "$(val previous)" == "v0.8.3" ]] || bad "release branch: previous $(val previous), want v0.8.3"
  ok "on release-0.8 the previous release is the highest published tag of the 0.8 line (not v0.9.0 or v1.0.0)"
fi
run 0 "release line explicit" "$b1" GITHUB_REF=refs/heads/release-0.8 WORKFLOW_SHA="$b1" PREVIOUS=v0.8.3 || bad "release line explicit ok"
run 1 "release line wrong" "$b1" GITHUB_REF=refs/heads/release-0.8 WORKFLOW_SHA="$b1" PREVIOUS=v0.9.0 || true
has "own line" || bad "release line wrong: reason"
ok "an explicit previous release of another line on a release branch fails"
# a commit of a branch that is neither main, a release branch nor the workflow's branch does not pass the plan
run 1 "other branch on main" "$co" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$co" || true
has "is not a commit of main" || bad "other branch: reason"
if run 0 "own branch" "$co" GITHUB_REF=refs/heads/pueding/branch WORKFLOW_SHA="$co"; then
  [[ "$(val previous)" == "v1.0.0" ]] || bad "own branch: previous $(val previous)"
  ok "a commit outside main and release branches passes only on the branch the workflow runs from"
fi
# attack tests: files in the candidate, and the record upload in ci.yml at the workflow revision
run 1 "attack without upload" "$c4" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c4" || true
has "no step that uploads their records" || bad "attack without upload: reason"
if run 0 "attack with upload" "$c5" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c5"; then
  [[ "$(val attack)" == true ]] || bad "attack with upload: $(val attack)"
  ok "attack tests run only when the candidate has their files, test/lib-attack.sh sourced by test/lib.sh, and ci.yml at the workflow revision uploads their records"
fi
# a measure-only dispatch switches the attack tests off, whatever the candidate has
if run 0 "measure only" "$c5" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c5" MEASURE_ONLY=true; then
  [[ "$(val attack)" == false ]] || bad "measure only: attack $(val attack)"
  has "this is a measure-only run" || bad "measure only: notice"
  ok "measure_only turns the attack tests off even when the candidate has them"
fi
# inconsistent recorder layout: report tools in the candidate but test/lib.sh does not source test/lib-attack.sh
git update-ref refs/remotes/origin/main "$c_bad"
run 1 "inconsistent recorder" "$c_bad" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c_bad" || true
has "does not source it" || bad "inconsistent recorder: reason: $(cat "$tmp/stdout")"
ok "attack report tools without the sourced recorder fail the plan instead of skipping the attack suite"
# partial attack-file states fail the plan instead of silently skipping the suite
git reset -q --hard "$c5"
chmod -x hack/attack-go.sh
c_noexec=$(commit "attack-go not executable")
git update-ref refs/remotes/origin/main "$c_noexec"
run 1 "attack-go not executable" "$c_noexec" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c5" || true
has "hack/attack-go.sh is not executable" || bad "attack-go not executable: reason: $(cat "$tmp/stdout")"
ok "a non-executable hack/attack-go.sh fails the plan instead of skipping the attack suite"
git reset -q --hard "$c5"
rm hack/attack-go.sh && mkdir hack/attack-go.sh && echo x > hack/attack-go.sh/x
c_dir=$(commit "attack-go is a directory")
git update-ref refs/remotes/origin/main "$c_dir"
run 1 "attack-go directory" "$c_dir" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c5" || true
has "hack/attack-go.sh is not a regular file" || bad "attack-go directory: reason: $(cat "$tmp/stdout")"
ok "a directory named hack/attack-go.sh fails the plan instead of skipping the attack suite"
git reset -q --hard "$c5"
rm hack/attack-report.py
c_missing=$(commit "attack report missing")
git update-ref refs/remotes/origin/main "$c_missing"
run 1 "one attack file missing" "$c_missing" GITHUB_REF=refs/heads/main WORKFLOW_SHA="$c5" || true
has "partial attack test files" && has "hack/attack-report.py is missing" || bad "one attack file missing: reason: $(cat "$tmp/stdout")"
ok "a partial attack-file set fails the plan instead of skipping the attack suite"
git reset -q --hard "$c5"
git update-ref refs/remotes/origin/main "$c5"
# bad inputs
run 1 "short ref" "abc" GITHUB_REF=refs/heads/main || true
has "full 40-character commit ID" || bad "short ref: reason"
ok "a value that is not a full commit ID is refused"
if run 1 "wrong checkout" "$c3" GITHUB_REF=refs/heads/main REF="$c5"; then :; fi
has "the checkout is not" || bad "wrong checkout: reason"
ok "a REF that is not the checked-out commit is refused"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "PASS proof-plan_test"
