#!/usr/bin/env bash
# Tests for precheck.sh: which checks a list of changed files needs (--plan), the summary and exit code of a run with a
# fake runner, and the small checks it runs itself. No go test, no helm, no cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
REPO=$PWD
fails=0
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT

ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }

# A small tree to check: the files exist, so the script can see packages, step scripts and test files.
T=$W/tree
mkdir -p "$T/internal/guard" "$T/internal/cli/checks" "$T/internal/presets" "$T/cmd/ambit-console" "$T/test/oauth" "$T/hack" "$T/.github/workflows" "$T/.github/scripts" "$T/security" "$T/web/src"
for f in internal/guard/guard.go internal/guard/guard_test.go internal/cli/checks/checks.go internal/presets/presets.go cmd/ambit-console/main.go \
  test/step5.sh test/stepoauth.sh test/stepoauth1.sh test/lib.sh test/oauth/helper.py test/lib-key_test.sh hack/wait-pr.sh hack/wait-pr_test.sh hack/other.sh \
  .github/scripts/merge-gate.sh .github/workflows/ci.yml .github/workflows/scan.yml security/release-exceptions.json web/src/App.tsx; do : >"$T/$f"; done
printf 'source "$(dirname "$0")/lib.sh"\npython3 test/oauth/helper.py\n' >"$T/test/stepoauth.sh"
printf 'func TestAlpha(t *testing.T) {}\nfunc TestBeta_two(t *testing.T) {}\nfunc helper() {}\n' >"$T/internal/guard/new_test.go"

plan() { PRECHECK_ROOT=$T PRECHECK_BRANCH=feature "$REPO/hack/precheck.sh" --plan --base origin/main --files - "$@"; }
names() { cut -f1 | tr '\n' ' ' | sed 's/ $//'; }

# want <case> <wanted check names, in order> <changed files...>   ("-" as the list: nothing changed)
want() {
  local name=$1 wanted=$2 got; shift 2
  got=$(printf '%s\n' "$@" | plan | grep -v '^e2e-' | names)
  if [ "$got" = "$wanted" ]; then ok "$name"; else bad "$name: want '$wanted', got '$got'"; fi
}
# cmdhas <case> <check> <text> <changed files...>: the command of a check holds a text
cmdhas() {
  local name=$1 check=$2 text=$3 got; shift 3
  got=$(printf '%s\n' "$@" | plan | awk -F'\t' -v c="$check" '$1 == c { print $2 }')
  case $got in *"$text"*) ok "$name" ;; *) bad "$name: the command of $check is '$got', it should hold '$text'" ;; esac
}
e2e() { # e2e <case> <parts line> <unmapped line> <changed files...>
  local name=$1 p=$2 u=$3 got; shift 3
  got=$(printf '%s\n' "$@" | plan | awk -F'\t' '$1 == "e2e-parts" { p = $2 } $1 == "e2e-unmapped" { u = $2 } END { print p "|" u }')
  if [ "$got" = "$p|$u" ]; then ok "$name"; else bad "$name: want '$p|$u', got '$got'"; fi
}

# ---- the path to check mapping ----
want "a Go file: vet and test of its package only" "go-vet go-test" internal/guard/guard.go
cmdhas "a Go file: the package is the directory of the file" go-test "go test -count=1 ./internal/guard" internal/guard/guard.go
cmdhas "a Go file: the API server binaries of the integration tests" go-test 'KUBEBUILDER_ASSETS="$(make -s envtest-assets)"' internal/guard/guard.go
cmdhas "two files of one package: one package" go-vet "go vet ./internal/guard" internal/guard/guard.go internal/guard/guard_test.go
cmdhas "files of two packages: both" go-vet "go vet ./internal/guard ./internal/presets" internal/guard/guard.go internal/presets/presets.go
want "a Go file that no longer exists in a directory without Go files: nothing to test" "" internal/gone/old.go
want "go.mod: every package (and the front end, which the console package embeds)" "web-build go-vet go-test" go.mod
cmdhas "go.mod: ./..." go-vet "go vet ./..." go.mod
want "the console package needs the front end first (no web/dist)" "web-build go-vet go-test" cmd/ambit-console/main.go
mkdir -p "$T/web/dist"
want "the console package with web/dist built: no front end build" "go-vet go-test" cmd/ambit-console/main.go
rmdir "$T/web/dist"
# A new test file: its tests run five times, by name.
got=$(printf '%s\n' internal/guard/new_test.go | PRECHECK_ROOT=$T "$REPO/hack/precheck.sh" --plan --files - --added <(printf 'internal/guard/new_test.go\n') | awk -F'\t' '$1 == "go-test-new" { print $2 }')
case $got in *"go test -count=5 -run '^(TestAlpha|TestBeta_two)\$' ./internal/guard"*) ok "a new test file: its tests run five times, by name" ;; *) bad "new test file: '$got'" ;; esac
want "a changed (not new) test file: no five-times run" "go-vet go-test" internal/guard/new_test.go

want "docs only: no check" "" docs/guide.md README.md changelog/unreleased/x.md
want "a CI script: syntax, pipeline text, script tests, attack registry" "script-syntax pipe-patterns ci-scripts-test attack-registry" .github/scripts/merge-gate.sh
want "a script under test/: the same" "ci-scripts-test attack-registry" test/oauth/helper.py
want "a chart file: render, chart rules, versions, script tests, the checks package" "ci-scripts-test attack-registry versions-test helm-render chart-rules go-vet go-test" charts/ambit/values.yaml
cmdhas "a chart file: the Go tests that read the chart" go-test "./internal/cli/checks" charts/ambit/values.yaml
want "a version script: versions test" "versions-test" hack/versions.py
want "a hack script with a test: its test" "script-syntax pipe-patterns hack-tests" hack/wait-pr.sh
cmdhas "a hack script with a test: the test file" hack-tests "hack/wait-pr_test.sh" hack/wait-pr.sh
want "a hack script and its test: the test once" "script-syntax pipe-patterns hack-tests" hack/wait-pr.sh hack/wait-pr_test.sh
want "a hack script without a test: syntax and pipeline text only" "script-syntax pipe-patterns" hack/other.sh
printf 'hack/other.sh\n' >"$W/added"
got=$(printf '%s\n' hack/other.sh | PRECHECK_ROOT=$T "$REPO/hack/precheck.sh" --plan --files - --added "$W/added" | grep -v '^e2e-' | names)
[ "$got" = "script-modes script-syntax pipe-patterns" ] && ok "an added .sh file gets the mode check" || bad "added .sh: '$got'"
want "the CI workflow: pipeline text, pipefail of piped steps, actionlint" "pipe-patterns workflow-pipes actionlint" .github/workflows/ci.yml
cmdhas "a workflow: the pipefail check reads the workflow file" workflow-pipes "workflow-pipes.py .github/workflows/scan.yml" .github/workflows/scan.yml
cmdhas "ci.yml: actionlint ignores the old shellcheck notes, as the changes-test job does" actionlint "actionlint -ignore 'shellcheck reported issue' .github/workflows/ci.yml" .github/workflows/ci.yml
cmdhas "another workflow: actionlint without the ignore" actionlint "actionlint .github/workflows/scan.yml" .github/workflows/scan.yml
want "the release exceptions: JSON and date check and script tests" "security-json ci-scripts-test attack-registry" security/release-exceptions.json
want "api/: CRD versions and generated files up to date" "crd-versions generate" api/v1alpha1/model_types.go
want "the preset catalog: the lock check against the base" "preset-versions" internal/presets/presets.yaml
cmdhas "the preset catalog: the base is the one given" preset-versions "presetcheck lockcheck --base origin/main" internal/presets/presets.yaml
want "web/: the front end build and tests" "front-end" web/src/App.tsx
want "scripts/: node tests of the packaging scripts" "node-scripts" scripts/npm/index.js
want "the data file of a Go test: that package" "go-vet go-test" docs/presets.md
cmdhas "docs/presets.md is read by the presets test" go-test "./internal/presets" docs/presets.md

# ---- the e2e parts ----
e2e "a step script: its part" "e" "" test/step5.sh
e2e "the OAuth script: its three parts" "g1 g2 g3" "" test/stepoauth.sh
e2e "one OAuth part script: that part" "g1" "" test/stepoauth1.sh
e2e "a helper that a step names: that step's parts" "g1 g2 g3" "" test/oauth/helper.py
e2e "web/: the part with Playwright" "a" "" web/src/App.tsx
e2e "two step scripts: both parts, in matrix order" "a e" "" test/step5.sh test/step0.sh
e2e "docs only: none" "" "" docs/guide.md
e2e "a unit test script of test/: not an e2e input" "" "" test/lib-key_test.sh
e2e "a Go file: no step script names it, so any part" "" "internal/guard/guard.go" internal/guard/guard.go
e2e "a step script and a Go file: the part, and the Go file as unmapped" "e" "internal/guard/guard.go" test/step5.sh internal/guard/guard.go

# ---- a run with a fake runner ----
cat >"$W/runner" <<'RUN'
#!/usr/bin/env bash
# The fake runner: records the command; a command with FAILME fails, one with SKIPME exits 77.
echo "$1" >>"$RUNLOG"
case $1 in *FAILME*) echo "boom: first error line"; echo "second line"; exit 1 ;; *SKIPME*) echo "tool missing"; exit 77 ;; esac
echo "all fine"
RUN
chmod +x "$W/runner"
export RUNLOG=$W/runlog
run() { : >"$RUNLOG"; PRECHECK_ROOT=$T PRECHECK_RUNNER="$W/runner" PRECHECK_BRANCH=feature "$REPO/hack/precheck.sh" --files - "$@" <<<"$FILES"; }

FILES=$(printf '%s\n' internal/guard/guard.go web/src/App.tsx)
out=$(run); rc=$?
[ "$rc" = 0 ] && ok "a run where every check passes exits 0" || bad "pass run exit code $rc"
case $out in *"PASS    0.0 min  go-vet"*"PASS    0.0 min  go-test"*) ok "the summary has PASS, the minutes and the name of each check" ;; *) bad "summary lines: $out" ;; esac
case $out in *'gh workflow run ci.yml --ref feature -f parts="a"'*) ok "the summary has the exact command for the e2e parts" ;; *) bad "e2e command: $out" ;; esac
case $out in *"total 0.0 min, none failed"*) ok "the summary has the total" ;; *) bad "total: $out" ;; esac
runs=$(wc -l <"$RUNLOG" | tr -d ' ')
[ "$runs" = 3 ] && ok "only the checks of the plan run (3 for this change)" || bad "ran $runs checks: $(cat "$RUNLOG")"

# Fail the second check: the package name of the test run holds FAILME.
mkdir -p "$T/internal/FAILME" && : >"$T/internal/FAILME/x.go"
FILES=$(printf '%s\n' internal/guard/guard.go internal/FAILME/x.go)
out=$(run); rc=$?
[ "$rc" != 0 ] && ok "a failed check makes the exit code non-zero" || bad "failed run exit code $rc"
case $out in *"FAIL    0.0 min  go-vet"*"FAIL    0.0 min  go-test"*"2 FAILED"*) ok "both failed checks are in the summary with the count" ;; *) bad "fail summary: $out" ;; esac
case $out in *"boom: first error line"*) ok "the output of a failed check is shown" ;; *) bad "no failure output: $out" ;; esac
runs=$(wc -l <"$RUNLOG" | tr -d ' ')
[ "$runs" = 2 ] && ok "a failed check does not stop the other checks" || bad "ran $runs checks"
rm -rf "$T/internal/FAILME"

FILES=docs/guide.md
out=$(run); rc=$?
[ "$rc" = 0 ] && ok "docs only: exit 0" || bad "docs run exit $rc"
case $out in *"no check needed"*"no e2e part is touched"*) ok "docs only: says that no check and no e2e part is needed" ;; *) bad "docs summary: $out" ;; esac

FILES=.github/workflows/ci.yml
mkdir -p "$W/skipbin"
out=$(PRECHECK_ROOT=$T PRECHECK_RUNNER="$W/runner" "$REPO/hack/precheck.sh" --files - <<<"$FILES"); rc=$?
case $out in *"PASS"*) ok "a run with the default branch name works" ;; *) bad "default branch: $out" ;; esac
# A runner that exits 77 is a SKIP and not a failure; the exit code stays 0.
cat >"$W/runner77" <<'RUN'
#!/usr/bin/env bash
exit 77
RUN
chmod +x "$W/runner77"
out=$(PRECHECK_ROOT=$T PRECHECK_RUNNER="$W/runner77" "$REPO/hack/precheck.sh" --files - <<<"$FILES"); rc=$?
case $out in *"SKIP"*) [ "$rc" = 0 ] && ok "exit 77 of a check is SKIP, not a failure" || bad "skip run exit $rc" ;; *) bad "skip: $out" ;; esac

# ---- the checks that precheck.sh runs itself ----
S=$W/internal; mkdir -p "$S"; cd "$S" || exit 1
internal() { PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal "$@" >/dev/null 2>&1; }

printf '#!/usr/bin/env bash\n' >plain.sh; chmod 644 plain.sh
printf '#!/usr/bin/env bash\n' >exec.sh; chmod 755 exec.sh
internal modes plain.sh && bad "modes: a file that is not executable passed" || ok "modes: a new .sh file that is not executable fails"
internal modes exec.sh && ok "modes: an executable file passes" || bad "modes: an executable file failed"

pipe() { printf 'set -o pipefail\n%s\n' "$1" >p.sh; internal pipes p.sh; }
pipe 'x=$(foo | grep -q bar)' && bad "pipes: | grep -q passed" || ok "pipes: | grep -q fails"  # precheck-ok
pipe 'foo | grep -E -q bar' && bad "pipes: | grep -E -q passed" || ok "pipes: | grep -E -q fails"  # precheck-ok
pipe 'foo | grep -m1 bar' && bad "pipes: | grep -m1 passed" || ok "pipes: | grep -m1 fails"  # precheck-ok
pipe 'foo | head -n 1' && bad "pipes: | head passed" || ok "pipes: | head fails"  # precheck-ok
pipe 'foo | head' && bad "pipes: | head at the end of a line passed" || ok "pipes: | head at the end of a line fails"  # precheck-ok
pipe 'foo | grep -q bar # precheck-ok' && ok "pipes: a line with precheck-ok is left out" || bad "pipes: precheck-ok did not help"  # precheck-ok
pipe 'grep -q bar file' && ok "pipes: grep -q without a pipe passes" || bad "pipes: grep -q without a pipe failed"  # precheck-ok
pipe 'foo | grep -v bar | sort' && ok "pipes: grep -v in a pipeline passes" || bad "pipes: grep -v failed"  # precheck-ok
printf 'foo %s head -n 1\n' '|' >nopf.sh
internal pipes nopf.sh && ok "pipes: a script without pipefail is left out (the status of a pipeline is its last command)" || bad "pipes: a script without pipefail was flagged"
printf 'jobs:\n  a:\n    steps:\n      - shell: bash\n        run: foo %s head -n 1\n' '|' >wf.yml
internal pipes wf.yml && bad "pipes: a workflow step with shell: bash passed" || ok "pipes: a workflow with shell: bash is searched"
pipe 'foo | headline' && ok "pipes: a command that only starts with head passes" || bad "pipes: headline failed"  # precheck-ok

printf '#!/usr/bin/env bash\nif [ x\n' >syn.sh
internal syntax syn.sh && bad "syntax: a broken script passed" || ok "syntax: a broken script fails (bash -n)"
internal syntax exec.sh && ok "syntax: a good script passes" || bad "syntax: a good script failed"

mkdir -p security
printf '{broken' >security/bad.json
internal security security/bad.json && bad "security: broken JSON passed" || ok "security: JSON that does not parse fails"
echo '[]' >security/release-exceptions.json
internal security security/release-exceptions.json && ok "security: no exceptions pass" || bad "security: empty exceptions failed"
cat >security/release-exceptions.json <<'JSON'
[{"vulnerability": "CVE-2026-0001", "product": {"repository": "ghcr.io/x/y", "digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "arch": "amd64"},
  "issue": "https://github.com/craftsman-apps/ambit/issues/1", "reason": "no fix yet", "approved": "2026-12-18", "review_by": "2027-01-31"}]
JSON
internal security security/release-exceptions.json && ok "security: an exception with valid dates passes" || bad "security: a valid exception failed"
sed -i.bak 's/2027-01-31/31-01-2027/' security/release-exceptions.json
internal security security/release-exceptions.json && bad "security: a date that is not YYYY-MM-DD passed" || ok "security: a date that is not YYYY-MM-DD fails"

mkdir -p hack; printf '#!/usr/bin/env bash\nexit 0\n' >hack/a_test.sh; printf '#!/usr/bin/env bash\nexit 1\n' >hack/b_test.sh; chmod +x hack/*_test.sh
internal hacktests hack/a_test.sh && ok "hack tests: passing tests pass" || bad "hack tests: a passing test failed"
internal hacktests hack/a_test.sh hack/b_test.sh && bad "hack tests: a failing test passed" || ok "hack tests: one failing test fails the check"

# ---- Usage ----
cd "$REPO" || exit 1
rc=0; hack/precheck.sh --nonsense >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "an unknown argument is a usage error (exit 2)" || bad "unknown argument exit code $rc"
rc=0; hack/precheck.sh --base no-such-ref-here >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "a base that does not exist is an error, not a pass" || bad "missing base exit code $rc"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
