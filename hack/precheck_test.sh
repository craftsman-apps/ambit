#!/usr/bin/env bash
# Tests for precheck.sh: which checks a list of changed files needs (--plan), the summary and exit code of a run with a
# fake runner, the discovery of changed files in a git repository, and the small checks it runs itself. No go test, no
# helm, no cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
REPO=$PWD
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT

ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }

# A small tree to check: the files exist, so the script can see packages, step scripts and test files.
T=$W/tree
for d in internal/guard internal/cli/checks internal/cli internal/presets internal/console/testdata cmd/ambit-console cmd/presetcheck kind deploy test/oauth test/gitops hack \
  .github/workflows .github/scripts security web/src; do mkdir -p "$T/$d"; done
for f in internal/guard/guard.go internal/guard/guard_test.go internal/cli/checks/checks.go internal/presets/presets.go cmd/ambit-console/main.go cmd/presetcheck/main.go \
  internal/console/console.go internal/console/testdata/names.json kind/embed.go kind/cluster.yaml deploy/embed.go deploy/quickstart.yaml \
  test/step5.sh test/stepoauth.sh test/stepoauth1.sh test/lib.sh test/oauth/helper.py test/lib-key_test.sh test/ap9_report.py test/ap9_report_test.py \
  hack/wait-pr.sh hack/wait-pr_test.sh hack/other.sh hack/agent-guard.py hack/keep_crds.py "hack/my script.sh" "hack/my script_test.sh" \
  .github/scripts/merge-gate.sh .github/workflows/ci.yml .github/workflows/scan.yml security/release-exceptions.json web/src/App.tsx; do : >"$T/$f"; done
printf 'source "$(dirname "$0")/lib.sh"\npython3 test/oauth/helper.py\n' >"$T/test/stepoauth.sh"
printf 'func TestAlpha(t *testing.T) {}\nfunc TestBeta_two(t *testing.T) {}\nfunc helper() {}\n' >"$T/internal/guard/new_test.go"
printf '//go:build dev\n\npackage cli\n' >"$T/internal/cli/devflags_dev.go"
printf '//go:build tokencheck\n\npackage guard\n' >"$T/internal/guard/compress_tokens_test.go"
printf '//go:build ignore\n\npackage main\n' >"$T/test/gitops/gitserve.go"
printf '//go:build !windows\n\npackage guard\n' >"$T/internal/guard/unix.go"
printf '//go:build interop\n\npackage cli\n' >"$T/internal/cli/interop_test.go"
printf '//go:build dev && !windows\n\npackage cli\n' >"$T/internal/cli/devunix.go"

plan() { PRECHECK_ROOT=$T PRECHECK_BRANCH=feature "$REPO/hack/precheck.sh" --plan --base origin/main --files - "$@"; }
names() { cut -f1 | tr '\n' ' ' | sed 's/ $//'; }

# want <case> <wanted check names, in order> <changed files...>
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

# ---- Go ----
want "a Go file: vet, test, and the packages that import it" "go-vet go-test go-dependents" internal/guard/guard.go
cmdhas "a Go file: the package is the directory of the file" go-test "gotest -count=1 ./internal/guard" internal/guard/guard.go
cmdhas "a Go file: the packages that import it get a go vet" go-dependents "dependents ./internal/guard" internal/guard/guard.go
cmdhas "two files of one package: one package" go-vet "go vet ./internal/guard" internal/guard/guard.go internal/guard/guard_test.go
cmdhas "files of two packages: both" go-vet "go vet ./internal/guard ./internal/presets" internal/guard/guard.go internal/presets/presets.go
want "a Go file that no longer exists in a directory without Go files: nothing to test" "" internal/gone/old.go
want "go.mod: every package (and the front end, which the console package embeds)" "web-build go-vet go-test clickhouse-tests" go.mod
cmdhas "go.mod: ./..." go-vet "go vet ./..." go.mod
want "the console package needs the front end first (no web/dist)" "web-build go-vet go-test go-dependents" cmd/ambit-console/main.go
mkdir -p "$T/web/dist"
want "the console package with web/dist built: no front end build" "go-vet go-test go-dependents" cmd/ambit-console/main.go
rmdir "$T/web/dist"
want "internal/console: also the ClickHouse tests of the build job" "go-vet go-test go-dependents clickhouse-tests" internal/console/console.go
got=$(printf '%s\n' internal/guard/new_test.go | PRECHECK_ROOT=$T "$REPO/hack/precheck.sh" --plan --files - --added <(printf 'internal/guard/new_test.go\n') | awk -F'\t' '$1 == "go-test-new" { print $2 }')
case $got in *"gotest -count=5 -run '^(TestAlpha|TestBeta_two)\$' ./internal/guard"*) ok "a new test file: its tests run five times, by name" ;; *) bad "new test file: '$got'" ;; esac
want "a changed (not new) test file: no five-times run" "go-vet go-test go-dependents" internal/guard/new_test.go
want "a data file under testdata: the package of its tests" "go-vet go-test go-dependents clickhouse-tests" internal/console/testdata/names.json
cmdhas "a data file that a Go package embeds (kind/)" go-vet "go vet ./kind" kind/cluster.yaml
cmdhas "a data file that a Go package embeds (deploy/)" go-vet "go vet ./deploy" deploy/quickstart.yaml
cmdhas "the CI workflow is read by a Go test of presetcheck" go-test "./cmd/presetcheck" .github/workflows/ci.yml
cmdhas "a file with the build tag dev: compiled and tested with it" go-tag-dev "go vet -tags dev ./internal/cli && " internal/cli/devflags_dev.go
cmdhas "a file with the build tag tokencheck: tested with it" go-tag-tokencheck "gotest -count=1 -tags tokencheck ./internal/guard" internal/guard/compress_tokens_test.go
cmdhas "a file with another tag (interop): compiled with it only" go-tag-interop "go vet -tags interop ./internal/cli" internal/cli/interop_test.go
cmdhas "a file with dev && !windows: built with the tag dev" go-tag-dev "go vet -tags dev ./internal/cli" internal/cli/devunix.go
want "a file with a build expression (!windows) is a normal file" "go-vet go-test go-dependents" internal/guard/unix.go
want "a standalone program (go:build ignore): vetted by file name, not in a package" "ci-scripts-test attack-registry go-standalone" test/gitops/gitserve.go
cmdhas "a standalone program: go vet of the file" go-standalone "go vet test/gitops/gitserve.go" test/gitops/gitserve.go
cmdhas "the data file of a Go test: that package" go-test "./internal/presets" docs/presets.md

# ---- scripts, workflows, data ----
want "docs only: no check" "" docs/guide.md README.md changelog/unreleased/x.md
want "a CI script: mode, syntax, pipeline text, script tests, attack registry" "script-modes script-syntax pipe-patterns ci-scripts-test attack-registry" .github/scripts/merge-gate.sh
want "a script under test/: script tests and attack registry" "ci-scripts-test attack-registry" test/oauth/helper.py
want "a chart file: script tests, versions, render, chart rules, alert rules, collector tests, the checks package" "ci-scripts-test attack-registry versions-test helm-render chart-rules alert-rules collector-session collector-export collector-dedup go-vet go-test go-dependents" charts/ambit/values.yaml
cmdhas "a chart file: the Go tests that read the chart" go-test "./internal/cli/checks" charts/ambit/values.yaml
cmdhas "alert rules need Docker and skip without it (exit 77)" alert-rules "docker info" test/alerts/tests.yaml
want "a collector config: the three collector tests, each with its own Docker check" "ci-scripts-test attack-registry versions-test helm-render chart-rules collector-session collector-export collector-dedup go-vet go-test go-dependents" charts/ambit/files/otel-collector.yaml
want "values-kind.yaml feeds the alert and the collector tests" "ci-scripts-test attack-registry versions-test helm-render chart-rules alert-rules collector-session collector-export collector-dedup go-vet go-test go-dependents" charts/ambit/values-kind.yaml
cmdhas "the collector session test also runs with OTELCOL (no Docker)" collector-session 'OTELCOL' charts/ambit/files/otel-collector.yaml
cmdhas "the collector export test needs Docker" collector-export 'docker info' charts/ambit/files/otel-collector.yaml
want "a version script: versions test" "versions-test" hack/versions.py
want "a hack script with a test: its test" "script-modes script-syntax pipe-patterns hack-tests" hack/wait-pr.sh
cmdhas "a hack script with a test: the test file" hack-tests "hack/wait-pr_test.sh" hack/wait-pr.sh
want "a hack script and its test: the test once" "script-modes script-syntax pipe-patterns hack-tests" hack/wait-pr.sh hack/wait-pr_test.sh
want "a hack script without a test: mode, syntax and pipeline text only" "script-modes script-syntax pipe-patterns" hack/other.sh
cmdhas "a file name with a space is quoted" script-syntax 'hack/my\ script.sh' "hack/my script.sh"
cmdhas "a test file name with a space is quoted" hack-tests 'hack/my\ script_test.sh' "hack/my script.sh"
cmdhas "a script is read for pipes by the finder, only added lines since the merge base" pipe-patterns "workflow-pipes.py --scripts" hack/other.sh
want "the agent guard script: its test" "agent-guard-test" hack/agent-guard.py
want "a Python script with a test next to it: that test" "ci-scripts-test attack-registry python-tests" test/ap9_report.py
cmdhas "a Python script: python3 of its test" python-tests "python3 test/ap9_report_test.py" test/ap9_report.py
want "the CI workflow: pipefail of piped steps, npm token guard, actionlint" "workflow-pipes npm-token-guard actionlint go-vet go-test go-dependents" .github/workflows/ci.yml
cmdhas "ci.yml: actionlint ignores the old shellcheck notes, as the changes-test job does" actionlint "actionlint -ignore 'shellcheck reported issue' .github/workflows/ci.yml" .github/workflows/ci.yml
cmdhas "another workflow: actionlint without the ignore" actionlint "actionlint .github/workflows/scan.yml" .github/workflows/scan.yml
cmdhas "a workflow: the pipefail check reads the workflow file" workflow-pipes "workflow-pipes.py .github/workflows/scan.yml" .github/workflows/scan.yml
want "the release exceptions: JSON and date check and script tests" "security-json ci-scripts-test attack-registry" security/release-exceptions.json
want "api/: generate, then the CRD versions" "generate crd-versions" api/v1alpha1/model_types.go
want "the generator's helper script: generate, then the CRD versions" "generate crd-versions" hack/keep_crds.py
want "the preset catalog: the lock check against the base, and the package that embeds it" "preset-versions go-vet go-test go-dependents" internal/presets/presets.yaml
cmdhas "the preset catalog: the base is the one given" preset-versions "presetcheck lockcheck --base origin/main" internal/presets/presets.yaml
want "web/: the front end build and tests" "front-end" web/src/App.tsx
cmdhas "web/: npm ci is skipped when node_modules exists" front-end "[ -d node_modules ] ||" web/src/App.tsx
cmdhas "a changed lock file: npm ci always" front-end "cd web && npm ci" web/package-lock.json
want "scripts/: node tests of the packaging scripts" "node-scripts" scripts/npm/index.js
cmdhas "scripts/: the test files are named (Node 25 takes no folder)" node-scripts "find scripts/npm scripts/homebrew scripts/scoop scripts/winget -name '*.test.mjs'" scripts/npm/index.js
cmdhas "web/: the test files are named, not the folder (Node 25)" front-end "node --test \$(find scripts -name '*.test.mjs'" web/src/App.tsx

# ---- the e2e parts ----
e2e "a step script: its part" "e" "" test/step5.sh
e2e "the OAuth script: its three parts" "g1 g2 g3" "" test/stepoauth.sh
e2e "one OAuth part script: that part" "g1" "" test/stepoauth1.sh
e2e "a helper that a step names: that step's parts" "g1 g2 g3" "" test/oauth/helper.py
e2e "web/: the two parts with Playwright (its shards)" "a ui" "" web/src/App.tsx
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
case $out in *'gh workflow run e2e-parts.yml --ref feature -f parts="a ui"'*) ok "the summary has the exact command for the e2e parts" ;; *) bad "e2e command: $out" ;; esac
case $out in *"total 0.0 min, none failed"*) ok "the summary has the total" ;; *) bad "total: $out" ;; esac
runs=$(wc -l <"$RUNLOG" | tr -d ' ')
[ "$runs" = 4 ] && ok "only the checks of the plan run (4 for this change)" || bad "ran $runs checks: $(cat "$RUNLOG")"

# Fail checks: the package name holds FAILME, so go vet and go test (and the dependents) fail.
mkdir -p "$T/internal/FAILME" && : >"$T/internal/FAILME/x.go"
FILES=$(printf '%s\n' internal/guard/guard.go internal/FAILME/x.go)
out=$(run); rc=$?
[ "$rc" != 0 ] && ok "a failed check makes the exit code non-zero" || bad "failed run exit code $rc"
case $out in *"FAIL    0.0 min  go-vet"*"FAIL    0.0 min  go-test"*"FAIL    0.0 min  go-dependents"*"3 FAILED"*) ok "the failed checks are in the summary with the count" ;; *) bad "fail summary: $out" ;; esac
case $out in *"boom: first error line"*) ok "the output of a failed check is shown" ;; *) bad "no failure output: $out" ;; esac
case $out in *"the whole output is in "*.log*) ok "the failure names the file with the whole output" ;; *) bad "no log path: $out" ;; esac
runs=$(wc -l <"$RUNLOG" | tr -d ' ')
[ "$runs" = 3 ] && ok "a failed check does not stop the other checks" || bad "ran $runs checks"
rm -rf "$T/internal/FAILME"

FILES=internal/guard/guard.go
out=$(run)
case $out in *'run all of them:'*'gh workflow run e2e-parts.yml --ref feature -f parts=all'*) ok "a file no step script names: all parts, with the small run" ;; *) bad "unmapped command: $out" ;; esac

FILES=docs/guide.md
out=$(run); rc=$?
[ "$rc" = 0 ] && ok "docs only: exit 0" || bad "docs run exit $rc"
case $out in *"no check needed"*"no e2e part is touched"*) ok "docs only: says that no check and no e2e part is needed" ;; *) bad "docs summary: $out" ;; esac

FILES=.github/workflows/ci.yml
out=$(PRECHECK_ROOT=$T PRECHECK_RUNNER="$W/runner" "$REPO/hack/precheck.sh" --files - <<<"$FILES"); rc=$?
case $out in *"--ref <branch>"*) ok "outside a branch the command says <branch>" ;; *) bad "default branch: $out" ;; esac
# A runner that exits 77 is a SKIP and not a failure; the exit code stays 0.
cat >"$W/runner77" <<'RUN'
#!/usr/bin/env bash
exit 77
RUN
chmod +x "$W/runner77"
out=$(PRECHECK_ROOT=$T PRECHECK_RUNNER="$W/runner77" "$REPO/hack/precheck.sh" --files - <<<"$FILES"); rc=$?
case $out in *"SKIP"*) [ "$rc" = 0 ] && ok "exit 77 of a check is SKIP, not a failure" || bad "skip run exit $rc" ;; *) bad "skip: $out" ;; esac

# ---- changed files from git: committed, staged, not staged and new files ----
G=$W/repo; mkdir -p "$G" && cd "$G" || exit 1
git init -q -b main . && git config user.email t@example.com && git config user.name t
for p in a b c d e; do mkdir -p internal/$p; done
printf 'package a\n' >internal/a/a.go; printf 'package e\n' >internal/e/e.go
git add -A && git commit -qm base
git checkout -q -b feature
printf 'package b\n' >internal/b/b.go && git add -A && git commit -qm committed        # committed on the branch
printf 'package c\n' >internal/c/c.go && git add internal/c/c.go                        # staged
printf 'package a // changed\n' >internal/a/a.go                                         # not staged
printf 'package d\n' >internal/d/d.go                                                    # new, not added
git rm -q internal/e/e.go                                                                # deleted (the directory is empty then)
got=$(PRECHECK_ROOT=$G "$REPO/hack/precheck.sh" --plan --base main | awk -F'\t' '$1 == "go-vet" { print $2 }')
[ "$got" = "go vet ./internal/a ./internal/b ./internal/c ./internal/d" ] && ok "git: committed, staged, not staged and new files are all found; a removed package is not tested" || bad "git discovery: '$got'"
got=$(PRECHECK_ROOT=$G "$REPO/hack/precheck.sh" --plan --base main --files /dev/null | awk -F'\t' '$1 == "go-vet" { print $2 }')
[ -z "$got" ] && ok "git: --files replaces the discovery" || bad "--files /dev/null: '$got'"
rc=0; PRECHECK_ROOT=$G "$REPO/hack/precheck.sh" --plan --base nobranch >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "git: a base that does not exist is an error, not an empty plan" || bad "missing base exit code $rc"
# The front end build rewrites the tracked web/tsconfig.tsbuildinfo: precheck puts it back, unless the file had changes of its own.
mkdir -p web && echo committed >web/tsconfig.tsbuildinfo && git add -A && git commit -qm tsbuildinfo
printf '#!/usr/bin/env bash\necho rewritten >>web/tsconfig.tsbuildinfo\n' >"$W/tsrunner"; chmod +x "$W/tsrunner"
printf 'internal/a/a.go\n' | PRECHECK_ROOT=$G PRECHECK_RUNNER="$W/tsrunner" "$REPO/hack/precheck.sh" --files - >/dev/null 2>&1
[ "$(cat web/tsconfig.tsbuildinfo)" = committed ] && ok "tsbuildinfo: rewritten by a check, put back at the end" || bad "tsbuildinfo after the run: $(cat web/tsconfig.tsbuildinfo)"
echo "my own edit" >>web/tsconfig.tsbuildinfo
printf 'internal/a/a.go\n' | PRECHECK_ROOT=$G PRECHECK_RUNNER="$W/tsrunner" "$REPO/hack/precheck.sh" --files - >/dev/null 2>&1
grep -q "my own edit" web/tsconfig.tsbuildinfo && ok "tsbuildinfo: a file with changes of its own is left alone" || bad "tsbuildinfo: the edit of the user was lost"
git checkout -q -- web/tsconfig.tsbuildinfo
mkdir -p "$W/nogit"
rc=0; PRECHECK_ROOT=$W/nogit "$REPO/hack/precheck.sh" --plan >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "outside a git repository: an error, not an empty plan" || bad "no git exit code $rc"
cd "$REPO" || exit 1

# ---- the checks that precheck.sh runs itself ----
S=$W/internal; mkdir -p "$S"; cd "$S" || exit 1
internal() { PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal "$@" >/dev/null 2>&1; }

printf '#!/usr/bin/env bash\n' >plain.sh; chmod 644 plain.sh
printf '#!/usr/bin/env bash\n' >exec.sh; chmod 755 exec.sh
printf '# sourced, no shebang\n' >lib.sh; chmod 644 lib.sh
internal modes plain.sh && bad "modes: a script with #! that is not executable passed" || ok "modes: a script with #! that is not executable fails"
internal modes exec.sh && ok "modes: an executable script passes" || bad "modes: an executable script failed"
internal modes lib.sh && ok "modes: a file without #! (sourced) may stay not executable" || bad "modes: a sourced file failed"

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

# go test needs the API server binaries: a failed setup is a failed check (the tests would skip and pass).
mkdir -p fakebin
printf '#!/usr/bin/env bash\nexit 1\n' >fakebin/make; chmod +x fakebin/make
printf '#!/usr/bin/env bash\necho "go $*" >>"$RUNLOG"\n' >fakebin/go; chmod +x fakebin/go
out=$(PATH=$S/fakebin:$PATH PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal gotest -count=1 ./x 2>&1); rc=$?
if [ "$rc" = 1 ]; then case $out in *"make envtest-assets failed"*) ok "gotest: a failed envtest setup fails the check and says why" ;; *) bad "gotest message: $out" ;; esac; else bad "gotest: failed setup gave exit $rc"; fi
printf '#!/usr/bin/env bash\necho /some/assets\n' >fakebin/make
: >"$RUNLOG"; PATH=$S/fakebin:$PATH PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal gotest -count=1 ./x >/dev/null 2>&1; rc=$?
[ "$rc" = 0 ] && [ "$(cat "$RUNLOG")" = "go test -count=1 ./x" ] && ok "gotest: with the binaries it runs go test with the arguments" || bad "gotest: exit $rc, ran '$(cat "$RUNLOG")'"

# The ordinary go test run leaves the ClickHouse address out (those tests have their own check, which prepares the databases).
printf '#!/usr/bin/env bash\necho "addr=${AMBIT_TEST_CLICKHOUSE_ADDR-unset}" >>"$RUNLOG"\n' >fakebin/go; chmod +x fakebin/go
# An assets path with a space (a Mac keeps them under "Application Support") stays one argument.
printf '#!/usr/bin/env bash\necho "/some dir/assets"\n' >fakebin/make
printf '#!/usr/bin/env bash\necho "assets=$KUBEBUILDER_ASSETS" >>"$RUNLOG"\n' >fakebin/go
: >"$RUNLOG"; PATH=$S/fakebin:$PATH PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal gotest ./x >/dev/null 2>&1
[ "$(cat "$RUNLOG")" = "assets=/some dir/assets" ] && ok "gotest: an assets path with a space is passed whole" || bad "gotest: the run saw '$(cat "$RUNLOG")'"
printf '#!/usr/bin/env bash\necho "addr=${AMBIT_TEST_CLICKHOUSE_ADDR-unset}" >>"$RUNLOG"\n' >fakebin/go
: >"$RUNLOG"; AMBIT_TEST_CLICKHOUSE_ADDR=127.0.0.1:8123 PATH=$S/fakebin:$PATH PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal gotest -count=1 ./x >/dev/null 2>&1
[ "$(cat "$RUNLOG")" = "addr=unset" ] && ok "gotest: the ClickHouse address is not passed to the ordinary run" || bad "gotest: the run saw '$(cat "$RUNLOG")'"

# The ClickHouse check is a SKIP (exit 77) without a ClickHouse.
rc=0; env -u AMBIT_TEST_CLICKHOUSE_ADDR PRECHECK_ROOT=$S "$REPO/hack/precheck.sh" --internal clickhouse >/dev/null 2>&1 || rc=$?
[ "$rc" = 77 ] && ok "clickhouse: without AMBIT_TEST_CLICKHOUSE_ADDR the check is a SKIP" || bad "clickhouse without an address: exit $rc"

# The packages that import a changed package are vetted (go list must give their imports).
if command -v go >/dev/null 2>&1; then
  M=$W/mod; mkdir -p "$M/a" "$M/b" "$M/c" "$M/web/dist"
  printf 'module example.test/m\n\ngo 1.21\n' >"$M/go.mod"
  printf 'package a\n\nfunc A() int { return 1 }\n' >"$M/a/a.go"
  printf 'package b\n\nimport "example.test/m/a"\n\nfunc B() int { return a.A() }\n' >"$M/b/b.go"
  printf 'package c\n\nfunc C() int { return 3 }\n' >"$M/c/c.go"
  out=$(cd "$M" && PRECHECK_ROOT=$M GOFLAGS=-mod=mod "$REPO/hack/precheck.sh" --internal dependents ./a 2>&1); rc=$?
  case $out in *"example.test/m/b"*) [ "$rc" = 0 ] && ok "dependents: the package that imports a changed package is found and vetted" || bad "dependents: exit $rc: $out" ;; *) bad "dependents: b was not found: $out" ;; esac
  out=$(cd "$M" && PRECHECK_ROOT=$M "$REPO/hack/precheck.sh" --internal dependents ./c 2>&1)
  case $out in *"no other package imports these"*) ok "dependents: a package that nobody imports has no dependents" ;; *) bad "dependents of c: $out" ;; esac
  printf 'package a\n\nfunc A() string { return "" }\n' >"$M/a/a.go"
  rc=0; (cd "$M" && PRECHECK_ROOT=$M "$REPO/hack/precheck.sh" --internal dependents ./a >/dev/null 2>&1) || rc=$?
  [ "$rc" != 0 ] && ok "dependents: a changed API that breaks its caller fails the check" || bad "dependents: a broken caller passed"
else
  echo "skip dependents: go is not installed"
fi

# The mode check reads the mode on disk too: a script that lost its x bit and was not staged fails.
G2=$W/modes; mkdir -p "$G2" && cd "$G2" || exit 1
git init -q -b main . && git config user.email t@example.com && git config user.name t
printf '#!/usr/bin/env bash\n' >s.sh; chmod 755 s.sh; git add -A && git commit -qm base
PRECHECK_ROOT=$G2 "$REPO/hack/precheck.sh" --internal modes s.sh >/dev/null 2>&1 && ok "modes: a committed executable script passes" || bad "modes: a committed executable script failed"
chmod 644 s.sh
PRECHECK_ROOT=$G2 "$REPO/hack/precheck.sh" --internal modes s.sh >/dev/null 2>&1 && bad "modes: a script that lost its x bit (not staged) passed" || ok "modes: a script that lost its x bit on disk fails although git still says 100755"
cd "$REPO" || exit 1

# ---- Usage ----
cd "$REPO" || exit 1
rc=0; hack/precheck.sh --nonsense >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] && ok "an unknown argument is a usage error (exit 2)" || bad "unknown argument exit code $rc"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
