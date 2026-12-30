#!/usr/bin/env bash
# Local checks before you push: only what the changed files need (make precheck).
#
#   hack/precheck.sh [--base REF] [--plan] [--files FILE|-] [--added FILE]
#
# It reads the files changed against REF (default origin/main: `git diff REF...HEAD`, the uncommitted changes and the new
# files), runs the checks those paths need, one after the other, and ends with one summary block: each check, PASS, FAIL
# or SKIP, its minutes, and the e2e parts the change touches with the command that runs them on GitHub. Exit code: 1 when a
# check failed, 0 otherwise. A SKIP (a tool or a service that is not there) is not a pass: start it or run the check by hand.
# The full output of a failed check stays in a log file; the summary names it.
#
#   --plan          print the checks and the e2e parts (name TAB command), run nothing (the test uses it)
#   --files FILE    take the changed files from FILE (one per line, "-" is standard input) instead of git
#   --added FILE    with --files: the files among them that are new
#   PRECHECK_RUNNER the command that runs one check, default "bash -c" (the test replaces it with a fake)
#   PRECHECK_ROOT   the tree to check, default this repository (the test uses a small fake tree)
#
# What it cannot do: run an e2e part. Run the parts it names on GitHub (docs/maintainers/merging.md).
set -uo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/.." && pwd)
SCRIPTS=$REPO/.github/scripts
SELF=$HERE/precheck.sh
ROOT=${PRECHECK_ROOT:-$REPO}
RUNNER=${PRECHECK_RUNNER:-bash -c}
cd "$ROOT" || exit 1
# How the checks that run this script or a CI script again are written (short in the repository, so the log is readable).
SELFCMD=$SELF; WFPIPES=$SCRIPTS/workflow-pipes.py
if [ "$ROOT" = "$REPO" ]; then SELFCMD=hack/precheck.sh; WFPIPES=.github/scripts/workflow-pipes.py; fi

die() { echo "precheck: $*" >&2; exit 2; }

# ---- the checks that are more than one command: this script runs them again as `precheck.sh --internal NAME ARGS` ----

# A script that starts with #! must be executable in git (a file that is not fails in CI with "permission denied").
int_modes() {
  local f mode bad=0
  for f in "$@"; do
    [ "$(head -c 2 "$f")" = '#!' ] || continue
    mode=$(git ls-files -s -- "$f" 2>/dev/null | cut -c1-6)
    if [ -z "$mode" ]; then mode=100644; [ ! -x "$f" ] || mode=100755; fi
    # The mode in git (what CI checks out) and the mode on disk (what you run now) must both be executable.
    { [ "$mode" = 100755 ] && [ -x "$f" ]; } || { echo "not executable: $f (run: chmod +x $f; git update-index --chmod=+x $f)"; bad=1; }
  done
  return $bad
}

int_syntax() {
  local f bad=0
  for f in "$@"; do bash -n "$f" || bad=1; done
  return $bad
}

# security/*.json must be JSON; the release exceptions must pass the gate's own validator (dates YYYY-MM-DD, review_by not before approved).
int_security() {
  local f bad=0
  for f in "$@"; do
    python3 -m json.tool "$f" >/dev/null || { echo "$f: not valid JSON"; bad=1; }
    if [ "$f" = security/release-exceptions.json ]; then
      python3 -I -c 'import sys; sys.path.insert(0, sys.argv[1]); import scanlib; scanlib.load_release_exceptions(sys.argv[2])' "$SCRIPTS" "$f" || bad=1
    fi
  done
  return $bad
}

# Each of the given test scripts.
int_hacktests() {
  local t bad=0
  for t in "$@"; do
    echo "== $t"
    "./$t" || bad=1
  done
  return $bad
}

# go test with the API server binaries of the integration tests (envtest). Without them those tests skip and pass, so a
# failed setup is a failed check.
int_gotest() {
  local assets
  assets=$(make -s envtest-assets) && [ -n "$assets" ] || { echo "make envtest-assets failed: the integration tests would be skipped (it downloads the binaries the first time)"; return 1; }
  # The ClickHouse tests have their own check (they need their databases): leave the address out of the ordinary run.
  env -u AMBIT_TEST_CLICKHOUSE_ADDR "KUBEBUILDER_ASSETS=$assets" go test "$@"
}

# go vet (it compiles the tests too) of the packages that import a changed package: an API change that breaks a caller.
int_dependents() {
  local mod pat="" p list
  mod=$(go list -m) || return 1
  for p in "$@"; do pat="$pat|${mod}/${p#./}"; done
  # The console embeds web/dist: without it a package list fails and the console cannot be vetted.
  [ -d web/dist ] || make web || return 1
  list=$(go list -e -f '{{.ImportPath}} {{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}' ./... \
    | awk -v pat="${pat#|}" 'BEGIN { n = split(pat, w, "|"); for (i = 1; i <= n; i++) want[w[i]] = 1 }
        { for (i = 2; i <= NF; i++) if ($i in want && !($1 in want)) { print $1; break } }') || return 1
  [ -n "$list" ] || { echo "no other package imports these"; return 0; }
  echo "$list"
  # shellcheck disable=SC2086
  go vet $list
}

# make generate must change nothing: compare the content of the generated paths before and after.
int_generate() {
  local paths="api charts/ambit-crds internal/validate/crds" before after
  before=$(find $paths -type f -print0 | sort -z | xargs -0 shasum | shasum) || return 1
  make generate || return 1
  after=$(find $paths -type f -print0 | sort -z | xargs -0 shasum | shasum) || return 1
  [ "$before" = "$after" ] || { echo "make generate changed files; commit them:"; git status --short -- $paths; return 1; }
}

# The chart renders twice to the same text (the build job's "Helm lint and deterministic render").
int_render() {
  local a b rc
  ls charts/ambit/charts/*.tgz >/dev/null 2>&1 || make deps || return 1
  make lint DEPS= || return 1
  a=$(mktemp) && b=$(mktemp) || return 1
  helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml >"$a" &&
    helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml >"$b" &&
    cmp "$a" "$b"
  rc=$?
  rm -f "$a" "$b"
  return $rc
}

# The Go tests on a real ClickHouse of the build job: the tests named in ci.yml must report PASS (a skipped test passes
# without testing anything). Needs a ClickHouse as in ci.yml (AMBIT_TEST_CLICKHOUSE_ADDR); without one the check is a SKIP.
int_clickhouse() {
  local tests t log
  if [ -z "${AMBIT_TEST_CLICKHOUSE_ADDR:-}" ]; then
    echo "SKIP: AMBIT_TEST_CLICKHOUSE_ADDR is not set. Start the ClickHouse of the build job in ci.yml (its image and port) and set it; these tests are skipped in go-test."
    return 77
  fi
  tests=$(sed -n 's/^ *tests="\(Test[^"]*\)"$/\1/p' .github/workflows/ci.yml)
  [ -n "$tests" ] || { echo "no ClickHouse test list in .github/workflows/ci.yml"; return 1; }
  # The databases that the build job creates before the tests.
  for t in capture_counters_test steps_test tool_health; do
    curl -sSf "http://${AMBIT_TEST_CLICKHOUSE_ADDR}/" --data-binary "CREATE DATABASE IF NOT EXISTS $t" >/dev/null || { echo "cannot reach the ClickHouse at $AMBIT_TEST_CLICKHOUSE_ADDR"; return 1; }
  done
  log=$(mktemp) || return 1
  AMBIT_TEST_CLICKHOUSE_USER=${AMBIT_TEST_CLICKHOUSE_USER:-default} AMBIT_TEST_OTEL_LOGS_DDL=$PWD/internal/console/testdata/otel_logs.sql \
    go test -count=1 -v -run "^($(echo "$tests" | tr ' ' '|'))\$" ./internal/console >"$log" 2>&1 || { cat "$log"; rm -f "$log"; return 1; }
  for t in $tests; do
    grep -q -- "--- PASS: $t " "$log" || { echo "$t did not run or did not pass"; rm -f "$log"; return 1; }
  done
  rm -f "$log"
}

if [ "${1:-}" = --internal ]; then fn=$2; shift 2; "int_$fn" "$@"; exit $?; fi

# ---- arguments ----
BASE=origin/main; PLAN=false; FILES_FROM=""; ADDED_FROM=""
while [ $# -gt 0 ]; do
  case $1 in
    --base) BASE=${2:-}; shift 2 || die "--base needs a value" ;;
    --plan) PLAN=true; shift ;;
    --files) FILES_FROM=${2:-}; shift 2 || die "--files needs a value" ;;
    --added) ADDED_FROM=${2:-}; shift 2 || die "--added needs a value" ;;
    -h | --help) sed -n '2,18p' "$0"; exit 0 ;;
    *) die "unknown argument $1 (see --help)" ;;
  esac
done
[ -n "$BASE" ] || die "--base needs a value"

# ---- the changed files (a failed git call is an error, never an empty list) ----
if [ -n "$FILES_FROM" ]; then
  changed=$(cat "$FILES_FROM") || die "cannot read $FILES_FROM"
  added=""; [ -z "$ADDED_FROM" ] || added=$(cat "$ADDED_FROM") || die "cannot read $ADDED_FROM"
  PRECHECK_MERGE_BASE=""
else
  git rev-parse --verify -q "$BASE^{commit}" >/dev/null || die "the base $BASE does not exist here (run: git fetch origin)"
  PRECHECK_MERGE_BASE=$(git merge-base "$BASE" HEAD) || die "no merge base of $BASE and HEAD"
  g() { git -c core.quotepath=off "$@"; }
  c1=$(g diff --name-only --no-renames "$BASE...HEAD") || die "git diff $BASE...HEAD failed"
  c2=$(g diff --name-only --no-renames HEAD) || die "git diff HEAD failed"
  c3=$(g ls-files --others --exclude-standard) || die "git ls-files failed"
  changed=$(printf '%s\n%s\n%s\n' "$c1" "$c2" "$c3")
  a1=$(g diff --name-only --diff-filter=A --no-renames "$BASE...HEAD") || die "git diff $BASE...HEAD failed"
  a2=$(g diff --name-only --diff-filter=A --no-renames HEAD) || die "git diff HEAD failed"
  added=$(printf '%s\n%s\n%s\n' "$a1" "$a2" "$c3")
fi
export PRECHECK_MERGE_BASE
changed=$(printf '%s\n' "$changed" | sed '/^$/d' | sort -u)
added=$(printf '%s\n' "$added" | sed '/^$/d' | sort -u)

# ---- helpers over the file lists ----
# filter LIST GLOB...: the lines of LIST that match a glob (case patterns, so * also matches a /).
filter() {
  local list=$1 f p; shift
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    for p in "$@"; do case $f in $p) echo "$f"; break ;; esac; done
  done <<<"$list"
}
has() { [ -n "$(filter "$changed" "$@")" ]; }
existing() { local f; while IFS= read -r f; do [ -z "$f" ] || [ ! -f "$ROOT/$f" ] || echo "$f"; done; }
# The lines on standard input as arguments of a shell command, each one quoted.
qjoin() { local f out=""; while IFS= read -r f; do [ -z "$f" ] || out="$out$(printf '%q' "$f") "; done; printf '%s' "${out% }"; }
oneline() { tr '\n' ' ' | sed 's/ *$//'; }

CHECKS=""
add() { CHECKS="$CHECKS$1	$2
"; }

# ---- the plan: which checks the changed paths need (cheap checks first) ----
sh_changed=$(filter "$changed" '*.sh' | existing)
[ -z "$sh_changed" ] || add script-modes "$SELFCMD --internal modes $(qjoin <<<"$sh_changed")"
[ -z "$sh_changed" ] || add script-syntax "$SELFCMD --internal syntax $(qjoin <<<"$sh_changed")"
# A pipeline that ends in grep -q, grep -m or head fails at random under `set -o pipefail` (the writer gets SIGPIPE): the lines added to a
# script that turns pipefail on. Workflow steps are read by the next check.
[ -z "$sh_changed" ] || add pipe-patterns "python3 -I $WFPIPES --scripts${PRECHECK_MERGE_BASE:+ --since $PRECHECK_MERGE_BASE} $(qjoin <<<"$sh_changed")"

wf=$(filter "$changed" '.github/workflows/*.yml' '.github/workflows/*.yaml' | existing)
if [ -n "$wf" ]; then
  # A run step that pipes into tee, grep or head needs `shell: bash` or `set -o pipefail` (a step without shell: runs bash -e, no pipefail).
  add workflow-pipes "python3 -I $WFPIPES${PRECHECK_MERGE_BASE:+ --since $PRECHECK_MERGE_BASE} $(qjoin <<<"$wf")"
  # Publishing uses trusted publishing: no workflow may name an npm token (the changes-test job). The brackets keep this line from matching itself.
  add npm-token-guard "! grep -rnE '[N]PM_TOKEN|[N]ODE_AUTH_TOKEN' .github/workflows"
  wf_other=$(grep -vx '.github/workflows/ci.yml' <<<"$wf" | qjoin)
  # As in the changes-test job: ci.yml has older shellcheck notes that are not part of the check.
  cmd="command -v actionlint >/dev/null || { echo 'actionlint is not installed (brew install actionlint)'; exit 77; }; rc=0"
  if grep -qx '.github/workflows/ci.yml' <<<"$wf"; then cmd="$cmd; actionlint -ignore 'shellcheck reported issue' .github/workflows/ci.yml || rc=1"; fi
  [ -z "$wf_other" ] || cmd="$cmd; actionlint $wf_other || rc=1"
  add actionlint "$cmd; exit \$rc"
fi

sec=$(filter "$changed" 'security/*.json' | existing)
[ -z "$sec" ] || add security-json "$SELFCMD --internal security $(qjoin <<<"$sec")"

# charts/ too: chart-images_test.sh renders and packages the chart.
if has '.github/scripts/*' 'test/*' 'security/*' 'charts/*'; then
  add ci-scripts-test "make ci-scripts-test"
  add attack-registry "python3 -I hack/attack-report.py --validate-registry"
fi
if has 'test/attack/*' 'test/lib-attack*' 'hack/attack-*'; then
  add attack-tests "python3 test/attack/results_test.py && python3 test/attack/registry_test.py && python3 test/attack/registry_validator_test.py && python3 -I hack/attack-report_test.py && python3 -I hack/attack-count_test.py"
fi
# A Python script and its test: python3 X_test.py for each changed X.py or X_test.py that has one (the attack tests above run on their own).
py_tests=""
while IFS= read -r f; do
  [ -n "$f" ] || continue
  case $f in test/attack/* | hack/attack-*) continue ;; esac
  t=${f%.py}; t=${t%_test}_test.py
  [ -f "$ROOT/$t" ] || continue
  case "
$py_tests" in *"
$t
"*) ;; *) py_tests="$py_tests$t
" ;; esac
done <<<"$(filter "$changed" '*.py')"
[ -z "$py_tests" ] || add python-tests "$(while IFS= read -r t; do [ -z "$t" ] || printf 'python3 %q && ' "$t"; done <<<"$py_tests" | sed 's/ && $//')"
if has 'charts/*' 'hack/versions.py' 'hack/versions_test.py' 'hack/testdata/versions/*'; then
  add versions-test "python3 hack/versions_test.py"
fi
has 'hack/agent-guard.*' '.claude/settings.json' && add agent-guard-test "test/agent-guard_test.sh"

hack_tests=""
while IFS= read -r f; do
  [ -n "$f" ] || continue
  t=${f%.sh}; t=${t%_test}_test.sh
  [ -f "$ROOT/$t" ] || continue
  case "
$hack_tests" in *"
$t
"*) ;; *) hack_tests="$hack_tests$t
" ;; esac
done <<<"$(filter "$changed" 'hack/*.sh')"
[ -z "$hack_tests" ] || add hack-tests "$SELFCMD --internal hacktests $(qjoin <<<"$hack_tests")"

# make generate: the API types, the generator's version or its helper script.
gen=false
has 'api/*' 'hack/keep_crds.py' && gen=true
# A change of CONTROLLER_GEN_VERSION in the Makefile (only git can tell).
if [ -n "$PRECHECK_MERGE_BASE" ] && has 'Makefile'; then
  d=$(git diff -U0 "$PRECHECK_MERGE_BASE" -- Makefile) || die "git diff Makefile failed"
  case $d in *CONTROLLER_GEN_VERSION*) gen=true ;; esac
fi
$gen && add generate "$SELFCMD --internal generate"
has 'api/*' 'deploy/crds/*' 'Makefile' 'charts/ambit-crds/*' 'hack/keep_crds.py' && add crd-versions ".github/scripts/crd-versions.sh"
has 'internal/presets/*' && add preset-versions "go run ./cmd/presetcheck lockcheck --base $BASE"
if has 'charts/*'; then
  add helm-render "$SELFCMD --internal render"
  add chart-rules "test/chart.sh"
fi
# Docker is needed for the alert rules (promtool) and the collector tests (the pinned collector image, or OTELCOL).
nodocker="docker info >/dev/null 2>&1 || { echo 'SKIP: Docker is not running (start it yourself; this script never does)'; exit 77; }"
has 'test/alerts.sh' 'test/alerts/*' 'charts/ambit/templates/alerts/*' 'charts/ambit/values*.yaml' 'test/frontdoor/values.yaml' 'test/oauth/values.yaml' && add alert-rules "$nodocker; test/alerts.sh"
if has 'test/collector*' 'charts/ambit/files/otel-*' 'charts/ambit/templates/evidence/*' 'charts/ambit/values*.yaml'; then
  # The session test also runs with OTELCOL (a collector binary) when Docker is not running; the export test needs Docker.
  add collector-session "[ -n \"\${OTELCOL:-}\" ] || { $nodocker; }; test/collector-session.sh"
  add collector-export "$nodocker; test/collector-export.sh"
  add collector-dedup "$nodocker; test/collector-dedup.sh"
fi
# The test files are named, not the folders: Node 25 does not take a folder for `node --test` (Node 26 does).
has 'scripts/*' && add node-scripts "node --test \$(find scripts/npm scripts/homebrew scripts/scoop scripts/winget -name '*.test.mjs' | sort)"
if has 'web/*'; then
  if has 'web/package.json' 'web/package-lock.json'; then ci='npm ci --no-fund --no-audit'; else ci='{ [ -d node_modules ] || npm ci --no-fund --no-audit; }'; fi
  add front-end "cd web && $ci && npm run build && node --test \$(find scripts -name '*.test.mjs' | sort)"
fi

# Go: the packages of the changed Go files; the package that embeds or tests with a changed data file (the nearest folder
# above it that has Go files); the packages whose tests read a file as changes.sh says.
gopk=""; standalone=""; tagged=""
addpk() { local d=$1; case " $gopk " in *" ./$d "*) ;; *) gopk="$gopk ./$d" ;; esac; }
has_go() { ls "$ROOT/$1"/*.go >/dev/null 2>&1; }
all_go=false
has 'go.mod' 'go.sum' 'go.work' && all_go=true
while IFS= read -r f; do
  [ -n "$f" ] || continue
  d=$(dirname "$f")
  case $f in
    *.go)
      case $d in */testdata | */testdata/* | testdata/* | _* | */_*) continue ;; esac
      constraint=""
      [ ! -f "$ROOT/$f" ] || constraint=$(sed -n 's|^//go:build[[:space:]]*||p' "$f" | sed -n '1p')
      if [ "$constraint" = ignore ]; then standalone="$standalone $f"; continue; fi  # a program that go build ./... leaves out
      # The custom tags of the constraint (not the ones after !, and not the systems and architectures): a file with
      # `dev && !windows` is built with -tags dev.
      tags=$(printf '%s\n' "$constraint" | grep -oE '!?[A-Za-z0-9_.]+' | grep -vE '^!|^(linux|darwin|windows|freebsd|openbsd|netbsd|amd64|arm64|arm|386|unix|cgo|gc|gccgo|ignore|go1\.[0-9]+)$' | sort -u | tr '\n' ',' | sed 's/,$//')
      [ -z "$tags" ] || tagged="$tagged $tags:$d"
      [ "$d" != . ] || continue
      has_go "$d" && addpk "$d" ;;
    *)
      case $f in cmd/* | internal/* | api/* | deploy/* | kind/*) ;; *) continue ;; esac
      p=$d
      while [ "$p" != . ] && ! has_go "$p"; do p=$(dirname "$p"); done
      [ "$p" = . ] || addpk "$p" ;;
  esac
done <<<"$changed"
has 'docs/presets.md' && addpk internal/presets
has 'site/static/install.sh' 'site/static/install.ps1' && addpk internal/installscript
has 'web/src/lib/tool-setup.ts' && addpk internal/cli/connect
has 'test/llm/objects.yaml' 'test/mcp/objects.yaml' && addpk internal/validate
has 'charts/*' && addpk internal/cli/checks
has '.github/workflows/ci.yml' && addpk cmd/presetcheck  # ciwiring_test.go reads the workflow
gopk=$(for p in $gopk; do [ -d "$ROOT/$p" ] && echo "$p"; done | sort -u | oneline)
if $all_go; then gopk="./..."; fi
if [ -n "$gopk" ]; then
  # web/embed.go embeds web/dist, so the console package does not compile before the front end is built.
  case " $gopk " in *" ./cmd/ambit-console "* | *" ./web "* | *" ./... "*)
    [ -d "$ROOT/web/dist" ] || add web-build "make web" ;;
  esac
  add go-vet "go vet $gopk"
  add go-test "$SELFCMD --internal gotest -count=1 $gopk"
  [ "$gopk" = "./..." ] || add go-dependents "$SELFCMD --internal dependents $gopk"
  # New tests run five times: a test that fails for the same commit shows up here and not in CI.
  new_tests=$(filter "$added" '*_test.go' | existing)
  if [ -n "$new_tests" ]; then
    names=$(while IFS= read -r f; do sed -n 's/^func \(Test[A-Za-z0-9_]*\).*/\1/p' "$f"; done <<<"$new_tests" | sort -u | tr '\n' '|' | sed 's/|$//')
    new_pk=$(while IFS= read -r f; do echo "./$(dirname "$f")"; done <<<"$new_tests" | sort -u | oneline)
    [ -z "$names" ] || add go-test-new "$SELFCMD --internal gotest -count=5 -run '^($names)\$' $new_pk"
  fi
  case " $gopk " in *" ./internal/console "* | *" ./... "*)
    add clickhouse-tests "$SELFCMD --internal clickhouse" ;;
  esac
fi
# A file with a build tag is not in the package list of `go vet ./pkg`: compile it with its tag, and run its tests for the tags CI runs.
for tp in $(printf '%s\n' $tagged | sort -u); do
  tag=${tp%%:*}; pk=./${tp#*:}
  case $tag in
    tokencheck | dev) add "go-tag-$tag" "go vet -tags $tag $pk && $SELFCMD --internal gotest -count=1 -tags $tag $pk" ;;
    *) add "go-tag-${tag//,/-}" "go vet -tags $tag $pk" ;;
  esac
done
[ -z "$standalone" ] || add go-standalone "go vet$standalone"

# ---- the e2e parts the change touches (information only: the parts run on GitHub) ----
parts_json=$("$SCRIPTS/e2e-parts.sh") || die "e2e-parts.sh failed"
parts_of_step() {
  jq -r --arg s "$1" '.[] | select((.steps | split(" ")) as $st
    | if $s == "oauth" then ($st | map(select(test("^oauth[0-9]+$"))) | length) > 0 else ($st | index($s)) != null end) | .name' <<<"$parts_json"
}
parts_of_file() {
  local f=$1 x s
  case $f in
    test/*_test.sh | test/*_test.py) return 0 ;;
    test/step*.sh) x=${f#test/step}; parts_of_step "${x%.sh}" ;;
    web/*) jq -r '.[] | select(.ui) | .name' <<<"$parts_json" ;;
    test/*)
      # A helper or data file: the parts of the step scripts that name it.
      for s in $(grep -lF -- "${f#test/}" test/step*.sh 2>/dev/null); do x=${s#test/step}; parts_of_step "${x%.sh}"; done ;;
  esac
}
parts=""; unmapped=""
while IFS= read -r f; do
  [ -n "$f" ] || continue
  case $f in test/*_test.sh | test/*_test.py) continue ;; esac
  p=$(parts_of_file "$f" | sort -u | oneline)
  need=$("$SCRIPTS/changes.sh" <<<"$f" | sed -n 's/^e2e=//p')
  if [ -n "$p" ]; then parts="$parts $p"
  elif [ "$need" = true ]; then unmapped="$unmapped $f"; fi
done <<<"$changed"
parts=$(for p in $parts; do echo "$p"; done | sort -u | oneline)
# In the order of the matrix.
if [ -n "$parts" ]; then parts=$(jq -r --arg w "$parts" '.[] | select(.name as $n | ($w | split(" ") | index($n)) != null) | .name' <<<"$parts_json" | oneline); fi
all_parts=$(jq -r '[.[].name] | join(" ")' <<<"$parts_json")
branch=${PRECHECK_BRANCH:-$(git rev-parse --abbrev-ref HEAD 2>/dev/null)}; { [ -n "$branch" ] && [ "$branch" != HEAD ]; } || branch='<branch>'

if $PLAN; then
  printf '%s' "$CHECKS"
  printf 'e2e-parts\t%s\n' "$parts"
  printf 'e2e-unmapped\t%s\n' "${unmapped# }"
  exit 0
fi

# ---- run ----
nfiles=$(printf '%s\n' "$changed" | sed '/^$/d' | wc -l | tr -d ' ')
echo "precheck: $nfiles changed file(s) against $BASE"
logdir=$(mktemp -d) || die "mktemp failed"
# The front end build rewrites web/tsconfig.tsbuildinfo, a file that git tracks: put it back at the end unless it had changes of its own.
ts_clean=false; git diff --quiet -- web/tsconfig.tsbuildinfo 2>/dev/null && ts_clean=true
results=""; failed=0; total=0
n=$(printf '%s' "$CHECKS" | sed '/^$/d' | wc -l | tr -d ' '); i=0
while IFS=$'\t' read -r name cmd; do
  [ -n "$name" ] || continue
  i=$((i + 1)); echo "[$i/$n] $name: $cmd"
  log=$logdir/$i-$name.log
  start=$(date +%s)
  # shellcheck disable=SC2086
  $RUNNER "$cmd" </dev/null >"$log" 2>&1; rc=$?
  secs=$(($(date +%s) - start)); total=$((total + secs))
  mins=$(awk -v s="$secs" 'BEGIN { printf "%.1f", s / 60 }')
  case $rc in
    0) status=PASS; rm -f "$log" ;;
    77) status=SKIP; tail -n 3 "$log"; rm -f "$log" ;;
    *) status=FAIL; failed=$((failed + 1)); echo "--- last 40 lines of $name (exit $rc); the whole output is in $log"; tail -n 40 "$log"; echo "---" ;;
  esac
  results="$results$(printf '%-5s %5s min  %s' "$status" "$mins" "$name")
"
done <<<"$CHECKS"
rmdir "$logdir" 2>/dev/null
if $ts_clean; then
  git diff --quiet -- web/tsconfig.tsbuildinfo 2>/dev/null; [ $? != 1 ] || git checkout -- web/tsconfig.tsbuildinfo 2>/dev/null ||
    echo "precheck: could not put web/tsconfig.tsbuildinfo back (git checkout -- web/tsconfig.tsbuildinfo)"
fi

echo
echo "==== precheck summary ===="
if [ -z "$results" ]; then echo "no check needed for these files"; else printf '%s' "$results"; fi
total_min=$(awk -v s="$total" 'BEGIN { printf "%.1f", s / 60 }')
if [ "$failed" -gt 0 ]; then echo "total $total_min min, $failed FAILED (logs of the failed checks: $logdir)"; else echo "total $total_min min, none failed"; fi
if [ -z "$parts" ] && [ -z "$unmapped" ]; then
  echo "e2e: no e2e part is touched (the path filter .github/scripts/changes.sh skips e2e for these files)"
else
  if [ -n "$parts" ]; then
    echo "e2e parts this change touches: $parts"
    echo "  push the branch, then run them on GitHub:"
    echo "  gh workflow run e2e-parts.yml --ref $branch -f parts=\"$parts\""
  fi
  if [ -n "$unmapped" ]; then
    echo "e2e: these files can affect any part (no step script names them):${unmapped}"
    echo "  choose the parts of the steps that use them (parts: $all_parts), or run all of them:"
    echo "  gh workflow run e2e-parts.yml --ref $branch -f parts=all"
  fi
fi
[ "$failed" -eq 0 ]
