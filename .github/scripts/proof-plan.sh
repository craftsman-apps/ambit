#!/usr/bin/env bash
# The plan job of release-proof.yml: checks the release candidate commit, picks the previous release tag and says whether the
# attack tests of packages AP6 and AP7 exist in the commit. Writes sha, previous and attack to $GITHUB_OUTPUT.
#   REF=<full commit sha> PREVIOUS=<tag or empty> GH_TOKEN=... .github/scripts/proof-plan.sh
# The candidate must be a commit of main, of a release branch (release-*) or of the branch this workflow runs from (GITHUB_REF):
# a dispatch on main must not build and test an unmerged commit with the caches and token of main.
# On a release-X.Y branch the previous release is a tag of that line (vX.Y.z): a maintenance release must not be compared with
# a newer release of another line. The previous release must not be the candidate commit itself, must exist as a tag and must
# have a published GitHub release.
# MEASURE_ONLY=true (a measure-only dispatch) turns the attack tests off whatever the candidate has.
# The attack tests run when the candidate has their files (test/attack/cases.json, hack/attack-go.sh, hack/attack-report.py and
# the recorder in test/lib-attack.sh, sourced by test/lib.sh) AND ci.yml at the workflow revision (WORKFLOW_SHA: the commit
# whose ci.yml the call runs) uploads their records (a step of package AP6). A candidate with the files but without that
# upload or with an inconsistent recorder layout fails here, so the run cannot pass with no attack evidence.
set -euo pipefail
ref=${REF:?REF is not set}
previous=${PREVIOUS:-}
branch_ref=${GITHUB_REF:-}
workflow_sha=${WORKFLOW_SHA:-$ref}
out=${GITHUB_OUTPUT:-/dev/null}
summary_file=${GITHUB_STEP_SUMMARY:-}
die() { echo "::error::$*" >&2; exit 1; }
note() { echo "::notice::$*"; }

[[ $ref =~ ^[0-9a-f]{40}$ ]] || die "ref must be the full 40-character commit ID of the release candidate, not '$ref' (release.yml finds this run by that ID)"
[ "$(git rev-parse HEAD)" = "$ref" ] || die "the checkout is not $ref"

# --- the candidate is a commit of main, of a release branch, or of the branch this workflow runs from
branch=""
case "$branch_ref" in refs/heads/*) branch=${branch_ref#refs/heads/} ;; esac
on_branch=""
if [ -n "$branch" ] && git rev-parse --verify --quiet "refs/remotes/origin/$branch" >/dev/null; then on_branch="refs/remotes/origin/$branch"; fi
found=""
while IFS= read -r base; do
  [ -n "$base" ] || continue
  if git merge-base --is-ancestor HEAD "$base" 2>/dev/null; then found=$base; break; fi
done < <(printf '%s\n' refs/remotes/origin/main "$on_branch"; git for-each-ref --format='%(refname)' 'refs/remotes/origin/release-*')
[ -n "$found" ] || die "ref $ref is not a commit of main, of a release branch (release-*), or of the branch this workflow runs from (${branch:-none}); push it to one of those first"

# --- release line of a release-X.Y branch
line=""
if [[ $branch =~ ^release-([0-9]+\.[0-9]+)$ ]]; then line=${BASH_REMATCH[1]}; fi

# --- previous release: highest stable tag not on the candidate (on a release branch: of its line) that has a published release
published() { [ "$(gh release view "$1" --json isDraft --jq .isDraft 2>/dev/null)" = false ]; }
if [ -z "$previous" ]; then
  tags=$(for t in $(git tag -l 'v*'); do [ "$(git rev-list -n 1 "$t")" = "$ref" ] || echo "$t"; done)
  if [ -n "$line" ]; then tags=$(printf '%s\n' "$tags" | grep -E "^v${line//./\\.}\." || true); fi
  while previous=$(printf '%s\n' "$tags" | .github/scripts/highest-tag.sh --latest) && [ -n "$previous" ]; do
    if published "$previous"; then break; fi
    note "$previous has no published release; looking for an earlier one"
    tags=$(printf '%s\n' "$tags" | grep -vxF "$previous" || true)
  done
fi
[[ $previous =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "no previous release: '$previous' is not a stable release tag (vX.Y.Z)${line:+ of the release-$line line}"
git rev-parse -q --verify "refs/tags/$previous^{commit}" >/dev/null || die "previous release tag $previous does not exist in the repository"
[ "$(git rev-list -n 1 "refs/tags/$previous")" != "$ref" ] || die "previous release $previous is the candidate commit itself; name the release before it"
if [ -n "$line" ] && [[ $previous != "v$line".* ]]; then die "release branch release-$line needs a previous release of its own line (v$line.x), not $previous"; fi
published "$previous" || die "previous release $previous has no published GitHub release"

# --- attack tests (packages AP6 and AP7): the files in the candidate and the record upload in ci.yml at the workflow revision
attack=false
if [ "${MEASURE_ONLY:-}" = true ]; then
  # A measure-only dispatch (release-proof.yml, input measure_only) measures only; the attack jobs are skipped.
  note "Attack tests skipped: this is a measure-only run."
elif [ -e test/attack/cases.json ] || [ -e hack/attack-go.sh ] || [ -e hack/attack-report.py ] || [ -e test/lib-attack.sh ]; then
  # A partial set of the attack files must never switch the suite off silently: any one of them present requires all of them.
  missing=""
  add_missing() { missing="${missing:+$missing; }$1"; }
  [ -f test/attack/cases.json ] || add_missing "test/attack/cases.json is missing"
  if [ ! -e hack/attack-go.sh ]; then add_missing "hack/attack-go.sh is missing"
  elif [ ! -f hack/attack-go.sh ]; then add_missing "hack/attack-go.sh is not a regular file"
  elif [ ! -x hack/attack-go.sh ]; then add_missing "hack/attack-go.sh is not executable"; fi
  [ -f hack/attack-report.py ] || add_missing "hack/attack-report.py is missing"
  [ -f test/lib-attack.sh ] || add_missing "test/lib-attack.sh is missing"
  if [ -n "$missing" ]; then
    die "partial attack test files: $missing. The attack tests need test/attack/cases.json, an executable hack/attack-go.sh, hack/attack-report.py and test/lib-attack.sh (packages AP6 and AP7)."
  fi
  # The recorder of the attack results is in test/lib-attack.sh, which test/lib.sh sources; AP7 moved it out of test/lib.sh.
  # A report tool without the recorder would run with AMBIT_ATTACK_DIR never read and report nothing: fail the plan.
  if ! grep -q 'AMBIT_ATTACK_DIR' test/lib-attack.sh ||
     ! grep -Eq '^[[:space:]]*(source|\.)[[:space:]]+.*lib-attack\.sh' test/lib.sh; then
    die "the candidate has the attack report tools (test/attack/cases.json, hack/attack-go.sh, hack/attack-report.py), but test/lib-attack.sh does not define AMBIT_ATTACK_DIR or test/lib.sh does not source it"
  fi
  # ci.yml is loaded from the revision of this workflow (the caller's commit), not from the candidate checkout: both must have it.
  if git show "$workflow_sha:.github/workflows/ci.yml" 2>/dev/null | awk '
      /^  [A-Za-z0-9_-]+:/ { in_step = 0 }
      /^      - / { in_step = 0 }
      /actions\/upload-artifact/ { in_step = 1 }
      in_step && tolower($0) ~ /attack/ { found = 1 }
      END { exit(found ? 0 : 1) }'; then
    attack=true
  else
    die "the candidate has the attack tests (test/attack/cases.json), but ci.yml at the workflow commit $workflow_sha has no step that uploads their records (package AP6)"
  fi
else
  note "Attack tests skipped: this commit has no test/attack/cases.json, hack/attack-go.sh or hack/attack-report.py (packages AP6 and AP7 are not merged)."
fi

echo "sha=$ref" >> "$out"
echo "previous=$previous" >> "$out"
echo "attack=$attack" >> "$out"
line_out="Release candidate $ref; previous release $previous; runner label ${RUNNER_LABEL:-ubuntu-latest}; attack tests: $attack"
echo "$line_out"
if [ -n "$summary_file" ]; then echo "$line_out" >> "$summary_file"; fi
