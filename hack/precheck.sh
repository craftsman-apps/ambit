#!/usr/bin/env bash
# Local checks before you push: only what the changed files need (make precheck).
#
#   hack/precheck.sh [--base REF] [--plan] [--files FILE|-] [--added FILE]
#
# It reads the files changed against REF (default origin/main: `git diff REF...HEAD`, the uncommitted changes and the new
# files), runs the checks those paths need, one after the other, and ends with one summary block: each check, PASS, FAIL
# or SKIP, its minutes, and the e2e parts the change touches with the command that runs them on GitHub. Exit code: 1 when a
# check failed, 0 otherwise. A SKIP (a tool that is not installed) is not a pass: install the tool or run the check by hand.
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
# How the checks that run this script again are written (short in the repository, so the log is readable).
SELFCMD=$SELF; [ "$ROOT" != "$REPO" ] || SELFCMD=hack/precheck.sh

die() { echo "precheck: $*" >&2; exit 2; }

# ---- the checks that are more than one command: this script runs them again as `precheck.sh --internal NAME FILES` ----

# A new .sh file must be executable in git (a file that is not fails in CI with "permission denied").
int_modes() {
  local f mode bad=0
  for f in "$@"; do
    mode=$(git ls-files -s -- "$f" 2>/dev/null | cut -c1-6)
    if [ -z "$mode" ]; then if [ -x "$f" ]; then mode=100755; else mode=100644; fi; fi
    [ "$mode" = 100755 ] || { echo "not executable: $f (run: chmod +x $f; git update-index --chmod=+x $f)"; bad=1; }
  done
  return $bad
}

int_syntax() {
  local f bad=0
  for f in "$@"; do bash -n "$f" || bad=1; done
  return $bad
}

# The lines a change adds to a file: the diff lines against the merge base, or the whole file (new, or no git).
added_lines() {
  if [ -n "${PRECHECK_MERGE_BASE:-}" ] && git ls-files --error-unmatch -- "$1" >/dev/null 2>&1; then
    git diff -U0 --no-renames "$PRECHECK_MERGE_BASE" -- "$1" | sed -n '/^+++/!s/^+//p'
  else
    cat -- "$1"
  fi
}

# A pipeline that ends in grep -q, grep -m or head fails at random under `set -o pipefail` (the writer gets SIGPIPE).
# Only added lines are searched, and only in a file that turns pipefail on (a script that says pipefail, a workflow with
# `shell: bash`): without pipefail the status of a pipeline is that of its last command. A line that holds precheck-ok is left out.
PIPE_RE='\|[[:space:]]*(grep([[:space:]]+-[^[:space:]]*)*[[:space:]]+(-[A-Za-z]*[qm][^[:space:]]*|--quiet|--max-count[^[:space:]]*)|head([[:space:]]|$))'
int_pipes() {
  local f hits bad=0
  for f in "$@"; do
    grep -qE 'pipefail|shell:[[:space:]]*bash' "$f" || continue
    hits=$(added_lines "$f" | grep -nE -e "$PIPE_RE" | grep -v 'precheck-ok')
    [ -z "$hits" ] || { echo "$f: a pipeline ends in grep -q, grep -m or head (capture the output in a variable first, or add 'precheck-ok' to the line):"; echo "$hits"; bad=1; }
  done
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

# hack/NAME_test.sh for each changed hack/NAME.sh or hack/NAME_test.sh.
int_hacktests() {
  local f t bad=0
  for t in "$@"; do
    echo "== $t"
    "./$t" || bad=1
  done
  return $bad
}

# make generate must change nothing: compare the state of the generated paths before and after.
int_generate() {
  local paths="api charts/ambit-crds internal/validate/crds" before after
  before=$( { git status --porcelain -- $paths; git diff -- $paths; } | shasum)
  make generate || return 1
  after=$( { git status --porcelain -- $paths; git diff -- $paths; } | shasum)
  [ "$before" = "$after" ] || { echo "make generate changed files; commit them:"; git status --short -- $paths; return 1; }
}

# The chart renders twice to the same text (the build job's "Helm lint and deterministic render").
int_render() {
  local a b
  ls charts/ambit/charts/*.tgz >/dev/null 2>&1 || make deps || return 1
  make lint DEPS= || return 1
  a=$(mktemp) && b=$(mktemp) || return 1
  helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml >"$a" &&
    helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml >"$b" &&
    cmp "$a" "$b"
  local rc=$?
  rm -f "$a" "$b"
  return $rc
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
    -h | --help) sed -n '2,17p' "$0"; exit 0 ;;
    *) die "unknown argument $1 (see --help)" ;;
  esac
done
[ -n "$BASE" ] || die "--base needs a value"

git_lines() { local out; out=$(git "$@") || die "git $* failed"; [ -z "$out" ] || printf '%s\n' "$out"; }
if [ -n "$FILES_FROM" ]; then
  changed=$(cat "$FILES_FROM") || die "cannot read $FILES_FROM"
  added=""; [ -z "$ADDED_FROM" ] || added=$(cat "$ADDED_FROM") || die "cannot read $ADDED_FROM"
  PRECHECK_MERGE_BASE=""
else
  git rev-parse --verify -q "$BASE^{commit}" >/dev/null || die "the base $BASE does not exist here (run: git fetch origin)"
  PRECHECK_MERGE_BASE=$(git merge-base "$BASE" HEAD) || die "no merge base of $BASE and HEAD"
  changed=$( { git_lines diff --name-only --no-renames "$BASE...HEAD"; git_lines diff --name-only --no-renames HEAD; git_lines ls-files --others --exclude-standard; } | sort -u)
  added=$( { git_lines diff --name-only --diff-filter=A --no-renames "$BASE...HEAD"; git_lines diff --name-only --diff-filter=A --no-renames HEAD; git_lines ls-files --others --exclude-standard; } | sort -u)
fi
export PRECHECK_MERGE_BASE
changed=$(printf '%s\n' "$changed" | sed '/^$/d')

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
oneline() { tr '\n' ' ' | sed 's/ *$//'; }

CHECKS=""
add() { CHECKS="$CHECKS$1	$2
"; }

# ---- the plan: which checks the changed paths need (cheap checks first) ----
sh_added=$(filter "$added" '*.sh' | existing)
[ -z "$sh_added" ] || add script-modes "$SELFCMD --internal modes $(oneline <<<"$sh_added")"

sh_changed=$(filter "$changed" '*.sh' | existing)
[ -z "$sh_changed" ] || add script-syntax "$SELFCMD --internal syntax $(oneline <<<"$sh_changed")"

wf=$(filter "$changed" '.github/workflows/*.yml' '.github/workflows/*.yaml' | existing)
WFPIPES=$SCRIPTS/workflow-pipes.py; [ "$ROOT" != "$REPO" ] || WFPIPES=.github/scripts/workflow-pipes.py
pipe_files=$(filter "$changed" '*.sh' '.github/workflows/*.yml' '.github/workflows/*.yaml' | existing)
[ -z "$pipe_files" ] || add pipe-patterns "$SELFCMD --internal pipes $(oneline <<<"$pipe_files")"

if [ -n "$wf" ]; then
  # A run step that pipes into tee, grep or head needs `shell: bash` or `set -o pipefail` (a step without shell: runs bash -e, no pipefail).
  add workflow-pipes "python3 -I $WFPIPES${PRECHECK_MERGE_BASE:+ --since $PRECHECK_MERGE_BASE} $(oneline <<<"$wf")"
  wf_other=$(grep -vx '.github/workflows/ci.yml' <<<"$wf" | oneline)
  # As in the changes-test job: ci.yml has older shellcheck notes that are not part of the check.
  cmd="command -v actionlint >/dev/null || { echo 'actionlint is not installed (brew install actionlint)'; exit 77; }; rc=0"
  if grep -qx '.github/workflows/ci.yml' <<<"$wf"; then cmd="$cmd; actionlint -ignore 'shellcheck reported issue' .github/workflows/ci.yml || rc=1"; fi
  [ -z "$wf_other" ] || cmd="$cmd; actionlint $wf_other || rc=1"
  add actionlint "$cmd; exit \$rc"
fi

sec=$(filter "$changed" 'security/*.json' | existing)
[ -z "$sec" ] || add security-json "$SELFCMD --internal security $(oneline <<<"$sec")"

# charts/ too: chart-images_test.sh renders and packages the chart.
if has '.github/scripts/*' 'test/*' 'security/*' 'charts/*'; then
  add ci-scripts-test "make ci-scripts-test"
  add attack-registry "python3 -I hack/attack-report.py --validate-registry"
fi
if has 'test/attack/*' 'test/lib-attack*' 'hack/attack-*'; then
  add attack-tests "python3 test/attack/results_test.py && python3 test/attack/registry_test.py && python3 test/attack/registry_validator_test.py && python3 -I hack/attack-report_test.py && python3 -I hack/attack-count_test.py"
fi
if has 'charts/*' 'hack/versions.py' 'hack/versions_test.py' 'hack/testdata/versions/*'; then
  add versions-test "python3 hack/versions_test.py"
fi

hack_tests=""
for f in $(filter "$changed" 'hack/*.sh'); do
  t=${f%.sh}; t=${t%_test}_test.sh
  [ -f "$ROOT/$t" ] || continue
  case " $hack_tests " in *" $t "*) ;; *) hack_tests="$hack_tests $t" ;; esac
done
[ -z "$hack_tests" ] || add hack-tests "$SELFCMD --internal hacktests$hack_tests"

has 'api/*' 'deploy/crds/*' 'Makefile' 'charts/ambit-crds/*' && add crd-versions ".github/scripts/crd-versions.sh"
has 'internal/presets/*' && add preset-versions "go run ./cmd/presetcheck lockcheck --base $BASE"
if has 'charts/*'; then
  add helm-render "$SELFCMD --internal render"
  add chart-rules "test/chart.sh"
fi
has 'scripts/*' && add node-scripts "node --test scripts/npm/ scripts/homebrew/ scripts/scoop/ scripts/winget/"
has 'web/*' && add front-end "cd web && { [ -d node_modules ] || npm ci --no-fund --no-audit; } && npm run build && npm test"
has 'api/*' && add generate "$SELFCMD --internal generate"

# Go: the packages of the changed Go files, and the packages whose tests read a changed data file (as in changes.sh).
gopk=""
addpk() { local d=$1; [ -d "$ROOT/$d" ] || return 0; case " $gopk " in *" ./$d "*) ;; *) gopk="$gopk ./$d" ;; esac; }
all_go=false
has 'go.mod' 'go.sum' 'go.work' && all_go=true
for f in $(filter "$changed" '*.go'); do
  d=$(dirname "$f")
  case $d in */testdata | */testdata/* | testdata/* | */_* | _*) continue ;; esac
  [ "$d" = . ] && { gopk="$gopk ."; continue; }
  ls "$ROOT/$d"/*.go >/dev/null 2>&1 && addpk "$d"
done
has 'docs/presets.md' && addpk internal/presets
has 'site/static/install.sh' 'site/static/install.ps1' && addpk internal/installscript
has 'web/src/lib/tool-setup.ts' && addpk internal/cli/connect
has 'test/llm/objects.yaml' 'test/mcp/objects.yaml' && addpk internal/validate
has 'charts/*' && addpk internal/cli/checks
if $all_go; then gopk=" ./..."; fi
gopk=${gopk# }
if [ -n "$gopk" ]; then
  # web/embed.go embeds web/dist, so the console package does not compile before the front end is built.
  case " $gopk " in *" ./cmd/ambit-console "* | *" ./web "* | *" ./... "*)
    [ -d "$ROOT/web/dist" ] || add web-build "make web" ;;
  esac
  add go-vet "go vet $gopk"
  add go-test "KUBEBUILDER_ASSETS=\"\$(make -s envtest-assets)\" go test -count=1 $gopk"
  # New tests run five times: a test that fails for the same commit shows up here and not in CI.
  new_tests=$(filter "$added" '*_test.go' | existing)
  if [ -n "$new_tests" ]; then
    names=$(echo "$new_tests" | while IFS= read -r f; do sed -n 's/^func \(Test[A-Za-z0-9_]*\).*/\1/p' "$f"; done | sort -u | tr '\n' '|' | sed 's/|$//')
    new_pk=""
    for f in $new_tests; do case " $new_pk " in *" ./$(dirname "$f") "*) ;; *) new_pk="$new_pk ./$(dirname "$f")" ;; esac; done
    [ -z "$names" ] || add go-test-new "KUBEBUILDER_ASSETS=\"\$(make -s envtest-assets)\" go test -count=5 -run '^($names)\$'${new_pk}"
  fi
fi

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
log=$(mktemp) || die "mktemp failed"; trap 'rm -f "$log"' EXIT
results=""; failed=0; total=0
n=$(printf '%s' "$CHECKS" | sed '/^$/d' | wc -l | tr -d ' '); i=0
while IFS=$'\t' read -r name cmd; do
  [ -n "$name" ] || continue
  i=$((i + 1)); echo "[$i/$n] $name: $cmd"
  start=$(date +%s)
  # shellcheck disable=SC2086
  $RUNNER "$cmd" </dev/null >"$log" 2>&1; rc=$?
  secs=$(($(date +%s) - start)); total=$((total + secs))
  mins=$(awk -v s="$secs" 'BEGIN { printf "%.1f", s / 60 }')
  case $rc in
    0) status=PASS ;;
    77) status=SKIP; tail -n 3 "$log" ;;
    *) status=FAIL; failed=$((failed + 1)); echo "--- last 40 lines of $name (exit $rc)"; tail -n 40 "$log"; echo "---" ;;
  esac
  results="$results$(printf '%-5s %5s min  %s' "$status" "$mins" "$name")
"
done <<<"$CHECKS"

echo
echo "==== precheck summary ===="
if [ -z "$results" ]; then echo "no check needed for these files"; else printf '%s' "$results"; fi
total_min=$(awk -v s="$total" 'BEGIN { printf "%.1f", s / 60 }')
if [ "$failed" -gt 0 ]; then echo "total $total_min min, $failed FAILED"; else echo "total $total_min min, none failed"; fi
if [ -z "$parts" ] && [ -z "$unmapped" ]; then
  echo "e2e: no e2e part is touched (the path filter .github/scripts/changes.sh skips e2e for these files)"
else
  if [ -n "$parts" ]; then
    echo "e2e parts this change touches: $parts"
    echo "  push the branch, then run them on GitHub:"
    echo "  gh workflow run ci.yml --ref $branch -f parts=\"$parts\""
  fi
  if [ -n "$unmapped" ]; then
    echo "e2e: these files can affect any part (no step script names them):${unmapped}"
    echo "  choose the parts of the steps that use them (parts: $all_parts), or run all of them:"
    echo "  gh workflow run ci.yml --ref $branch -f parts=all"
  fi
fi
[ "$failed" -eq 0 ]
