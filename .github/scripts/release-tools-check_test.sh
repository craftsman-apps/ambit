#!/usr/bin/env bash
# release-tools-check.py: every tool version that a release workflow pins is resolved by a step of the job changes-test, and nothing else is.
set -uo pipefail
cd "$(dirname "$0")"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fails=0
chk=./release-tools-check.sh
SHA=0123456789abcdef0123456789abcdef01234567
REAL=(../workflows/ci.yml changes-test ../workflows/release-build.yml ../workflows/release.yml)

ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }

# the real workflows
out=$($chk "${REAL[@]}" 2>&1) && ok "the pins of release-build.yml and release.yml are all resolved in changes-test: $out" || bad "the real workflows: $out"

# the real files with a bumped version of every tool: each bump is named in the failure
for key in version syft-version cosign-release node-version; do
  sed -E "s/(^|[ {,])[\"']?$key[\"']?: *[^ ,}]+/\1$key: 99.99.99/" ../workflows/release-build.yml > "$tmp/rb.yml"
  sed -E "s/(^|[ {,])[\"']?$key[\"']?: *[^ ,}]+/\1$key: 99.99.99/" ../workflows/release.yml > "$tmp/r.yml"
  out=$($chk ../workflows/ci.yml changes-test "$tmp/rb.yml" "$tmp/r.yml" 2>&1); rc=$?
  if [ "$rc" = 1 ] && grep -qF "$key: 99.99.99" <<<"$out"; then ok "a release workflow with $key 99.99.99 fails and names it"; else bad "bump of $key: exit $rc: $out"; fi
done

ci() { # ci STEP_LINES...: a ci.yml with the job changes-test (the lines are its steps) and a second job that pins oras 9.9.9
  { printf 'jobs:\n  changes-test:\n    runs-on: ubuntu-latest\n    steps:\n'; printf '%s\n' "$@"
    printf '  "build":\n    steps:\n      - uses: oras-project/setup-oras@%s\n        with: { version: 9.9.9 }\n' "$SHA"; } > "$tmp/ci.yml"
}
rel() { { printf 'jobs:\n  a:\n    steps:\n'; printf '%s\n' "$@"; } > "$tmp/rel.yml"; }
want() { # want NAME EXIT [TEXT]
  local name=$1 code=$2 text=${3:-} out rc=0
  out=$($chk "$tmp/ci.yml" changes-test "$tmp/rel.yml" 2>&1) || rc=$?
  if [ "$rc" != "$code" ]; then bad "$name: exit $rc, want $code: $out"; return; fi
  if [ -n "$text" ] && ! grep -qF -- "$text" <<<"$out"; then bad "$name: no '$text' in: $out"; return; fi
  ok "$name"
}
ORAS="      - uses: oras-project/setup-oras@$SHA"
ci "$ORAS" "        with: { version: 1.4.0 }"

rel "$ORAS" "        with: { version: 1.4.0 }"
want "same action, same version" 0 "1 pinned"
rel "$ORAS" "        with: { version: 1.5.0 }"
want "a new version that no step of changes-test resolves" 1 "version: 1.5.0"
rel "$ORAS" "        with: { version: 1.4.0 }" "      - uses: sigstore/cosign-installer@$SHA" "        with: { cosign-release: v3.1.3 }"
want "a tool that changes-test does not install" 1 "cosign-release: v3.1.3"
rel "      - uses: oras-project/setup-oras@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" "        with: { version: 1.4.0 }"
want "the same version with another action commit" 1 "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
# YAML forms that a line scan would miss
rel "      - name: tool" "        with:" "          version: 1.5.0" "        uses: oras-project/setup-oras@$SHA"
want "with before uses" 1 "version: 1.5.0"
rel "      - uses: oras-project/setup-oras@$SHA" "        with:" "          \"version\": '1.5.0'"
want "quoted key and value in a block" 1 "version: 1.5.0"
rel "      - uses: oras-project/setup-oras@$SHA" "        with: {" "          version: 1.5.0," "        }"
want "a flow mapping over several lines" 1 "version: 1.5.0"
rel "      # a comment at the indent of the step" "      - uses: oras-project/setup-oras@$SHA" "        with: { version: 1.5.0 }"
want "a comment before the step" 1 "version: 1.5.0"
rel "      - uses: oras-project/setup-oras@$SHA" "        with: { version: \"\${{ matrix.v }}\" }"
want "an expression is compared whole" 1 'version: ${{ matrix.v }}'
# the same expression on both sides could still mean two versions (env set differently in the two files)
ci "      - uses: oras-project/setup-oras@$SHA" "        with: { version: \"\${{ env.ORAS }}\" }"
rel "      - uses: oras-project/setup-oras@$SHA" "        with: { version: \"\${{ env.ORAS }}\" }"
want "the same expression in both files is refused" 1 "is an expression"
ci "$ORAS" "        with: { version: 1.4.0 }"
# a release step of a tool action without a version input installs the default of the action
rel "$ORAS" "        with: { version: 1.4.0 }" "      - uses: oras-project/setup-oras@$SHA"
want "a step of a tool action without a version input" 1 "has no version input"
rel "$ORAS" "        with: { version: 1.4.0 }" "      - uses: oras-project/setup-oras@$SHA" "        with: { token: x }"
want "a step of a tool action with other inputs only" 1 "has no version input"
rel "$ORAS" "        with: { version: 1.4.0 }" "      - uses: actions/checkout@$SHA"
want "an action that is not a tool action needs no version" 0
rel "      - uses: oras-project/setup-oras@$SHA" "        with: { version: 1.4.0 }" "      - uses: actions/setup-go@$SHA" "        with: { go-version: 1.27.0 }"
want "go-version is a pin" 1 "go-version: 1.27.0"
rel "      - uses: actions/setup-go@$SHA" "        with: { go-version-file: go.mod, cache: false }" "      - run: echo hi" "        env: { VERSION: 5.5.5 }"
want "go-version-file and env VERSION are not pins; no pin at all is an error" 2 "nothing to check"
rel "      - uses: oras-project/setup-oras@$SHA" "        with: { version: 9.9.9 }"
want "a step of another job of ci.yml does not resolve a pin" 1 "version: 9.9.9"
# a step of changes-test that no release workflow pins
ci "$ORAS" "        with: { version: 1.4.0 }" "      - uses: azure/setup-helm@$SHA" "        with: { version: v4.3.3 }"
rel "$ORAS" "        with: { version: 1.4.0 }"
want "a step of changes-test whose pin is gone" 1 "which no release workflow pins"
# a step that can pass without installing
ci "$ORAS" "        if: false" "        with: { version: 1.4.0 }"
want "a matching step with if:" 1 "has an if: or continue-on-error:"
ci "$ORAS" "        continue-on-error: true" "        with: { version: 1.4.0 }"
want "a matching step with continue-on-error" 1 "has an if: or continue-on-error:"
# the one allowed form of if: and continue-on-error: two tries of the same pin, the second one only when the first failed
FIRST=("$ORAS" "        id: t1" "        continue-on-error: true" "        with: { version: 1.4.0 }")
SECOND=("$ORAS" "        if: steps.t1.outcome == 'failure'" "        with: { version: 1.4.0 }")
ci "${FIRST[@]}" "${SECOND[@]}"
want "two tries of one pin" 0 "1 pinned"
ci "${FIRST[@]}"
want "a first try without a second one" 1 "has an if: or continue-on-error:"
ci "${FIRST[@]}" "${SECOND[@]}" "        continue-on-error: true"
want "a second try that may fail" 1 "has an if: or continue-on-error:"
ci "${FIRST[@]}" "$ORAS" "        if: steps.other.outcome == 'failure'" "        with: { version: 1.4.0 }"
want "a second try with another condition" 1 "has an if: or continue-on-error:"
ci "${FIRST[@]}" "$ORAS" "        if: steps.t1.outcome == 'failure'" "        with: { version: 1.5.0 }"
want "a second try with another version" 1 "has an if: or continue-on-error:"
ci "${FIRST[@]}" "$ORAS" "        if: steps.t1.outcome == 'failure'" "        with: { version: 1.4.0, skip: true }"
want "a second try with another input" 1 "has an if: or continue-on-error:"
ci "$ORAS" "        with: { version: 1.4.0 }"
sed -i.bak 's/^    runs-on: ubuntu-latest$/    runs-on: ubuntu-latest\n    if: false/' "$tmp/ci.yml"
want "a job with if:" 1 "job changes-test has an if:"
# the one allowed job condition: the small manual run (e2e-parts.yml) skips the whole job; every other run has no e2e_only
jobif() { ci "$ORAS" "        with: { version: 1.4.0 }"; sed -i.bak "s/^    runs-on: ubuntu-latest\$/    if: $1\n    runs-on: ubuntu-latest/" "$tmp/ci.yml"; }
jobif '${{ !inputs.e2e_only }}'
want "a job that only the small manual run skips" 0 "1 pinned"
jobif '${{ !inputs.e2e_only \&\& false }}'
want "a job with more than the small-run condition" 1 "job changes-test has an if:"
# usage and read errors
ci "$ORAS" "        with: { version: 1.4.0 }"
rc=0; $chk "$tmp/ci.yml" no-such-job "$tmp/rel.yml" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "an unknown job is an error (exit 2)" || bad "unknown job: exit $rc"
rc=0; $chk "$tmp/ci.yml" changes-test "$tmp/none.yml" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "a missing release file is an error (exit 2)" || bad "missing file: exit $rc"
printf 'jobs: [unclosed\n' > "$tmp/broken.yml"
rc=0; $chk "$tmp/ci.yml" changes-test "$tmp/broken.yml" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "a file that is not YAML is an error (exit 2)" || bad "broken yaml: exit $rc"
rc=0; $chk "$tmp/ci.yml" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "too few arguments is a usage error (exit 2)" || bad "usage: exit $rc"

[ "$fails" = 0 ] && echo "PASS release-tools-check_test" || { echo "$fails failed"; exit 1; }
